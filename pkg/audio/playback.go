// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This file is part of Zaparoo Core.
//
// Zaparoo Core is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// Zaparoo Core is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.

package audio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/radio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/trackmeta"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/cdrom"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/gopxl/beep/v2"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

const (
	// ringBufferFrames is the streaming ring buffer size (4 s × 48 kHz = 192 000 frames,
	// ~3 MB per slot). This bounds memory use regardless of track length.
	//
	// If streaming still stutters under heavy load on low-power devices, the
	// remaining untried options are: raising this to 8 s (~6 MB per slot),
	// boosting the prefetch goroutine's thread priority (runtime.LockOSThread
	// plus per-thread setpriority), and prioritizing decode file reads over
	// database queries with ioprio_set.
	ringBufferFrames = 4 * targetSampleRate
	// decodeChunkFrames is the number of frames decoded per prefetch iteration (100 ms).
	decodeChunkFrames = 100 * targetSampleRate / 1000
	// defaultPrefetchTick is how often the prefetch goroutine wakes to look for
	// ring space when nothing else has woken it.
	defaultPrefetchTick = 100 * time.Millisecond
)

// PlaybackOptions configures a long-form Play call.
type PlaybackOptions struct {
	// Context ends when the play is no longer wanted. It only applies until
	// the track is open; nil never ends.
	Context context.Context //nolint:containedctx // scoped to one Play call
	// Stream is an already probed stream URL, so playing it does not
	// connect twice. nil probes http(s) paths itself.
	Stream *radio.Probe
	// Volume is the playback gain (0.0-2.0); 0 is silent.
	Volume float64
	// StartAt is how far into the track playback starts; 0 is the start.
	StartAt time.Duration
	// StartAtDuration is how long the track was when StartAt was recorded.
	// A track of another length is a different recording at the same path,
	// so it plays from the start. 0 skips the check.
	StartAtDuration time.Duration
}

// PlaybackState describes the current state of a slot.
type PlaybackState struct {
	// Meta is the track's tag metadata, nil until it has been read or when
	// the file has none. It never holds picture bytes.
	Meta     *trackmeta.Meta
	Path     string
	Position time.Duration
	Duration time.Duration
	Playing  bool
	Paused   bool
	// Live is set for a stream that plays in real time and cannot seek.
	Live bool
	// MultiTrack is set for a source that plays several tracks back to back,
	// which SkipTrack moves between.
	MultiTrack bool
}

// PlaybackManager is the interface for managing long-form audio slots.
type PlaybackManager interface {
	Play(slot, path string, opts PlaybackOptions) error
	Stop(slot string) error
	Pause(slot string) error
	Resume(slot string) error
	TogglePause(slot string) error
	Seek(slot string, offset time.Duration) error
	// SetVolume changes the gain (0.0-2.0) of whatever is playing in slot,
	// taking effect within one output buffer. It does nothing when the slot
	// is empty.
	SetVolume(slot string, volume float64) error
	// SkipTrack moves delta tracks within a source that plays several
	// tracks back to back. It returns ErrSingleTrack for any other source.
	SkipTrack(slot string, delta int) error
	State(slot string) PlaybackState
}

// defaultTrackMetaMaxBytes bounds the tag data read for a track's metadata
// when no limit has been set.
const defaultTrackMetaMaxBytes = 2 << 20

// LongformPlaybackManager manages primary and background long-form audio slots.
// Each slot streams audio through the shared global output device via a ring-buffer
// prefetch goroutine — no full-file decode into RAM.
type LongformPlaybackManager struct {
	primary        *streamingSource
	background     *streamingSource
	drainCallbacks map[string]func(natural bool)
	// failureCallbacks hear of a slot's track failing to decode.
	failureCallbacks map[string]func()
	onChange         atomic.Pointer[func(slot string)]
	readMeta         func(path string, maxBytes int64) (*trackmeta.Meta, error)
	// openDrive opens an optical drive for cdaudio:// paths; nil is the
	// real drive. Tests replace it.
	openDrive func(path string) (cdrom.Drive, error)
	// levelClock drives level measurement; nil is the real clock. Tests
	// replace it.
	levelClock clockwork.Clock
	// levelStop and levelDone run the level analyzer while a listener is
	// set; both are guarded by levelMu.
	levelStop chan struct{}
	levelDone chan struct{}
	// metaPending is the newest tag request of each slot, metaReaders how
	// many workers are reading them; both are guarded by metaMu.
	metaPending   map[string]*streamingSource
	midiSoundFont atomic.Pointer[func() string]
	normalize     atomic.Pointer[func() bool]
	fileResolver  atomic.Pointer[FileResolver]
	// opening is the play still opening in each slot, held under mu.
	opening         map[string]*pendingPlay
	resampleQuality int
	metaMaxBytes    atomic.Int64
	// levelRuns counts level measurements, for tests.
	levelRuns   atomic.Uint64
	metaReaders int
	mu          syncutil.Mutex
	metaMu      syncutil.Mutex
	levelMu     syncutil.Mutex
	// levelsOn makes sources record what they play for level measurement.
	levelsOn atomic.Bool
	lowPower bool
}

// NewLongformPlaybackManager creates a new LongformPlaybackManager. lowPowerAudio
// selects a cheaper resampler for streaming decode on CPU-constrained platforms.
func NewLongformPlaybackManager(lowPowerAudio bool) *LongformPlaybackManager {
	quality := resampleQuality
	if lowPowerAudio {
		quality = lowPowerResampleQuality
	}
	m := &LongformPlaybackManager{
		drainCallbacks:   make(map[string]func(natural bool)),
		failureCallbacks: make(map[string]func()),
		opening:          make(map[string]*pendingPlay),
		readMeta:         trackmeta.Read,
		resampleQuality:  quality,
		lowPower:         lowPowerAudio,
	}
	m.metaMaxBytes.Store(defaultTrackMetaMaxBytes)
	return m
}

// SetTrackMetaLimit sets how many bytes of tag data a track may declare
// before its metadata is not read at all. It is not part of the
// PlaybackManager interface and is called at service startup.
func (m *LongformPlaybackManager) SetTrackMetaLimit(maxBytes int64) {
	if maxBytes > 0 {
		m.metaMaxBytes.Store(maxBytes)
	}
}

// SetMidiSoundFontSource registers fn to name the SoundFont each MIDI file
// plays through when it starts; "" plays it through the built-in FM
// synthesizer. It is not part of the PlaybackManager interface and is called
// at service startup.
func (m *LongformPlaybackManager) SetMidiSoundFontSource(fn func() string) {
	if fn == nil {
		m.midiSoundFont.Store(nil)
		return
	}
	m.midiSoundFont.Store(&fn)
}

// SetNormalizeSource registers fn to say whether playback is levelled to a
// common loudness. Each playing source asks it as it decodes, so a change
// applies to what is playing. It is not part of the PlaybackManager
// interface and is called at service startup.
func (m *LongformPlaybackManager) SetNormalizeSource(fn func() bool) {
	if fn == nil {
		m.normalize.Store(nil)
		return
	}
	m.normalize.Store(&fn)
}

// FileResolver returns a local file the decoders can open for path, and a
// release to call once it is no longer read. A path it does not handle, such
// as a local file, comes back unchanged with a release that does nothing. ctx
// is canceled when the track is no longer wanted.
type FileResolver func(ctx context.Context, path string) (local string, release func(), err error)

// pendingPlay is a play that has not installed its source yet.
type pendingPlay struct {
	cancel context.CancelFunc
}

// beginPlay makes a new play the one opening in slot key, in place of any
// other still opening there.
func (m *LongformPlaybackManager) beginPlay(
	parent context.Context, key string,
) (context.Context, *pendingPlay) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	play := &pendingPlay{cancel: cancel}
	m.mu.Lock()
	m.cancelPlayLocked(key)
	m.opening[key] = play
	m.mu.Unlock()
	return ctx, play
}

// endPlay forgets play once it has installed its source or failed.
func (m *LongformPlaybackManager) endPlay(key string, play *pendingPlay) {
	play.cancel()
	m.mu.Lock()
	if m.opening[key] == play {
		delete(m.opening, key)
	}
	m.mu.Unlock()
}

func (m *LongformPlaybackManager) cancelPlayLocked(key string) {
	if play := m.opening[key]; play != nil {
		play.cancel()
		delete(m.opening, key)
	}
}

// SetFileResolver registers fn to turn a track path into a local file before
// it is opened, for media a platform keeps somewhere the decoders cannot open
// by path. It is not part of the PlaybackManager interface and is called at
// service startup.
func (m *LongformPlaybackManager) SetFileResolver(fn FileResolver) {
	if fn == nil {
		m.fileResolver.Store(nil)
		return
	}
	m.fileResolver.Store(&fn)
}

// resolveFile returns the local file to open for path. A single track of a
// multi-track file, <file>/<n>, resolves its file and keeps the track.
func (m *LongformPlaybackManager) resolveFile(
	ctx context.Context, path string,
) (local string, release func(), err error) {
	fn := m.fileResolver.Load()
	if fn == nil || IsStreamURL(path) {
		return path, func() {}, nil
	}
	file, track := path, ""
	if _, _, ok := SplitTrackPath(path); ok {
		// Split as written: filepath.Dir would also fold the "//" of a
		// scheme.
		cut := strings.LastIndexAny(path, `/\`)
		file, track = path[:cut], path[cut:]
	}
	local, release, err = (*fn)(ctx, file)
	if err != nil {
		return "", nil, fmt.Errorf("resolve track file: %w", err)
	}
	return local + track, release, nil
}

func (m *LongformPlaybackManager) midiSoundFontPath() string {
	if fn := m.midiSoundFont.Load(); fn != nil {
		return (*fn)()
	}
	return ""
}

// SetDrainCallback registers fn to be called when a slot drains.
// natural is true when the track reached EOF on its own; false when stopped or replaced.
// This is not part of the PlaybackManager interface and is called at service startup.
func (m *LongformPlaybackManager) SetDrainCallback(slot string, fn func(natural bool)) {
	key, err := m.slotKey(slot)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.drainCallbacks[key] = fn
	m.mu.Unlock()
}

// SetDecodeFailureCallback registers fn to be called when the track on a slot
// stops because it failed to decode, after the drain callback has reported it
// as not natural. A track that was stopped or replaced first does not count.
func (m *LongformPlaybackManager) SetDecodeFailureCallback(slot string, fn func()) {
	key, err := m.slotKey(slot)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.failureCallbacks[key] = fn
	m.mu.Unlock()
}

// SetChangeCallback registers fn to be called with the normalized slot each
// time what a client sees of that slot's playback changes: a track starts
// playing, pauses, resumes or seeks, or its tags finish reading. It is not
// called for position progress or when a slot stops or drains. fn runs on the
// goroutine that made the change, never on the audio thread and never with a
// manager lock held, but it can run on an API request or a launch, so it must
// only hand the event on. This is not part of the PlaybackManager interface
// and is called at service startup.
func (m *LongformPlaybackManager) SetChangeCallback(fn func(slot string)) {
	if fn == nil {
		m.onChange.Store(nil)
		return
	}
	m.onChange.Store(&fn)
}

func (m *LongformPlaybackManager) notifyChange(key string) {
	if fn := m.onChange.Load(); fn != nil {
		(*fn)(key)
	}
}

func (m *LongformPlaybackManager) Play(slot, path string, opts PlaybackOptions) error {
	key, err := m.slotKey(slot)
	if err != nil {
		return err
	}

	// Opening can take a while: a track may be copied first, or a stream
	// answer slowly. A stop, a newer play or a newer scan in the meantime
	// wins.
	ctx, play := m.beginPlay(opts.Context, key)
	defer m.endPlay(key, play)

	// A live stream's title changes as it plays. The source is not known
	// until it opens, so the callback looks it up, and a title that arrives
	// while it is still opening is held for it.
	var (
		metaMu      syncutil.Mutex
		srcRef      *streamingSource
		pendingMeta *trackmeta.Meta
	)
	onMeta := func(meta *trackmeta.Meta) {
		if nonEmptyMeta(meta) == nil {
			return
		}
		metaMu.Lock()
		live := srcRef
		if live == nil {
			pendingMeta = meta
			metaMu.Unlock()
			return
		}
		metaMu.Unlock()
		live.meta.Store(meta)
		m.mu.Lock()
		current := m.getSourceLocked(key) == live
		m.mu.Unlock()
		if current {
			m.notifyChange(key)
		}
	}
	local, release := path, func() {}
	if opts.Stream == nil {
		local, release, err = m.resolveFile(ctx, path)
		if err != nil {
			return err
		}
	}
	src, err := newStreamingSource(local, opts.Volume, m.resampleQuality, decodeOptions{
		radio:         opts.Stream,
		onMeta:        onMeta,
		midiSoundFont: m.midiSoundFontPath(),
		lowPower:      m.lowPower,
		openDrive:     m.openDrive,
	})
	if err != nil {
		release()
		return fmt.Errorf("open streaming source: %w", err)
	}
	// The source is known by the path it was asked for, and reads its local
	// file until the prefetch goroutine releases it.
	src.path, src.localPath, src.release = path, local, release
	metaMu.Lock()
	srcRef = src
	if pendingMeta != nil {
		src.meta.Store(pendingMeta)
	}
	metaMu.Unlock()
	if fn := m.normalize.Load(); fn != nil {
		src.normalize = *fn
	}
	src.levelsOn = &m.levelsOn

	m.mu.Lock()
	if m.opening[key] != play || ctx.Err() != nil {
		m.mu.Unlock()
		src.close()
		return fmt.Errorf("play %s: stopped or replaced while opening: %w", path, context.Canceled)
	}
	old := m.getSourceLocked(key)
	m.setSourceLocked(key, src)
	m.mu.Unlock()

	// Wire the drain callback on the source before registering with the device,
	// so the callback is in place before the source could possibly drain.
	src.onDrain = func(natural bool) {
		m.mu.Lock()
		// A source that was replaced or stopped can still drain late, and its
		// reader may have hit EOF just before that. It must not be reported as
		// the slot's track finishing, or it would end the track that replaced it.
		current := m.getSourceLocked(key) == src
		if current {
			m.setSourceLocked(key, nil)
		}
		cb := m.drainCallbacks[key]
		failed := m.failureCallbacks[key]
		m.mu.Unlock()
		if cb != nil {
			cb(natural && current)
		}
		if failed != nil && current && src.decodeFailed.Load() {
			failed()
		}
	}

	src.startAt(opts.StartAt, opts.StartAtDuration)

	// Start decoding before touching the current source or opening ALSA. Device
	// startup and previous-source cleanup then provide time to build a cushion,
	// so the first callback does not race an empty ring.
	src.startPrefetch()
	if old != nil {
		old.stopAndDeregister()
	}

	globalDevice.register(src)
	m.notifyChange(key)

	// Tags are read once per track, off the playback path and through a
	// file handle of their own, so a slow or broken tag never delays sound.
	// Formats whose decoder reports its own tags, and streams, skip it.
	if !src.ownMeta {
		m.queueMeta(key, src)
	}
	return nil
}

// maxMetaReaders bounds how many tag reads run at once, whatever the
// playback does meanwhile.
const maxMetaReaders = 2

// queueMeta asks for the tags of the track src plays in slot key. Requests
// never wait on one another or on playback: each slot keeps only its newest
// request, so one for a track that has been replaced is dropped before it
// reads anything, and at most maxMetaReaders workers read at a time.
func (m *LongformPlaybackManager) queueMeta(key string, src *streamingSource) {
	if m.readMeta == nil {
		return
	}
	m.metaMu.Lock()
	if m.metaPending == nil {
		m.metaPending = make(map[string]*streamingSource)
	}
	m.metaPending[key] = src
	start := m.metaReaders < maxMetaReaders
	if start {
		m.metaReaders++
	}
	m.metaMu.Unlock()
	if start {
		go m.metaWorker()
	}
}

// metaWorker reads queued tags until none are left.
func (m *LongformPlaybackManager) metaWorker() {
	for {
		m.metaMu.Lock()
		var (
			key string
			src *streamingSource
		)
		for k, v := range m.metaPending {
			key, src = k, v
			delete(m.metaPending, k)
			break
		}
		if src == nil {
			m.metaReaders--
			m.metaMu.Unlock()
			return
		}
		m.metaMu.Unlock()
		m.loadMeta(key, src)
	}
}

// loadMeta reads the tags of the track src plays in slot key and attaches
// them to it. A track that is no longer the slot's is skipped.
func (m *LongformPlaybackManager) loadMeta(key string, src *streamingSource) {
	readMeta := m.readMeta
	if readMeta == nil {
		return
	}
	m.mu.Lock()
	current := m.getSourceLocked(key) == src
	m.mu.Unlock()
	if !current {
		return
	}
	meta, err := readMeta(src.openPath(), m.metaMaxBytes.Load())
	if err != nil {
		log.Debug().Err(err).Str("path", src.path).Msg("no track metadata")
		return
	}
	if meta == nil {
		return
	}
	src.meta.Store(meta)
	m.mu.Lock()
	current = m.getSourceLocked(key) == src
	m.mu.Unlock()
	// Tags of a track that has since been replaced or stopped change nothing
	// a client can see.
	if current {
		m.notifyChange(key)
	}
}

func (m *LongformPlaybackManager) SetVolume(slot string, volume float64) error {
	src, err := m.readSource(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	src.setVolume(volume)
	return nil
}

func (m *LongformPlaybackManager) Stop(slot string) error {
	key, err := m.slotKey(slot)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.cancelPlayLocked(key)
	src := m.getSourceLocked(key)
	m.setSourceLocked(key, nil)
	m.mu.Unlock()
	if src != nil {
		src.stopAndDeregister()
	}
	return nil
}

func (m *LongformPlaybackManager) Pause(slot string) error {
	key, src, err := m.readSourceKey(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	changed := src.setPaused(true)
	if changed {
		src.suspendLive()
	}
	globalDevice.releaseIfAllPaused()
	if changed {
		m.notifyChange(key)
	}
	return nil
}

func (m *LongformPlaybackManager) Resume(slot string) error {
	key, src, err := m.readSourceKey(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	if src.paused.Load() {
		src.resumeLive()
	}
	changed := src.setPaused(false)
	globalDevice.openIfNeeded()
	if changed {
		m.notifyChange(key)
	}
	return nil
}

func (m *LongformPlaybackManager) TogglePause(slot string) error {
	key, src, err := m.readSourceKey(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	if src.live != nil && src.paused.Load() {
		src.resumeLive()
	}
	nowPaused := src.togglePause()
	if nowPaused {
		src.suspendLive()
		globalDevice.releaseIfAllPaused()
	} else {
		globalDevice.openIfNeeded()
	}
	m.notifyChange(key)
	return nil
}

func (m *LongformPlaybackManager) Seek(slot string, offset time.Duration) error {
	key, src, err := m.readSourceKey(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	if src.live != nil {
		return fmt.Errorf("seek: %w", ErrLiveStream)
	}
	src.seek(offset)
	m.notifyChange(key)
	return nil
}

func (m *LongformPlaybackManager) SkipTrack(slot string, delta int) error {
	key, src, err := m.readSourceKey(slot)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	if err := src.skipTrack(delta); err != nil {
		return err
	}
	m.notifyChange(key)
	return nil
}

func (m *LongformPlaybackManager) State(slot string) PlaybackState {
	src, err := m.readSource(slot)
	if err != nil || src == nil {
		return PlaybackState{}
	}
	return src.state()
}

// readSource returns the current source for slot without holding the lock long.
func (m *LongformPlaybackManager) readSource(slot string) (*streamingSource, error) {
	_, s, err := m.readSourceKey(slot)
	return s, err
}

// readSourceKey is readSource that also returns the normalized slot key.
func (m *LongformPlaybackManager) readSourceKey(slot string) (string, *streamingSource, error) {
	key, err := m.slotKey(slot)
	if err != nil {
		return "", nil, err
	}
	m.mu.Lock()
	s := m.getSourceLocked(key)
	m.mu.Unlock()
	return key, s, nil
}

// getSourceLocked and setSourceLocked take a normalized slot key from slotKey,
// never a raw slot string (aliases like "bg" would silently miss otherwise).
func (m *LongformPlaybackManager) getSourceLocked(key string) *streamingSource {
	switch key {
	case mediaslot.Primary:
		return m.primary
	case mediaslot.Background:
		return m.background
	}
	return nil
}

func (m *LongformPlaybackManager) setSourceLocked(key string, src *streamingSource) {
	switch key {
	case mediaslot.Primary:
		m.primary = src
	case mediaslot.Background:
		m.background = src
	}
}

func (*LongformPlaybackManager) slotKey(slot string) (string, error) {
	key, err := mediaslot.Normalize(slot)
	if err != nil {
		return "", fmt.Errorf("normalize slot: %w", err)
	}
	return key, nil
}

// streamingSource is a long-form audio source backed by a ring buffer prefilled by a
// background goroutine. This bounds memory use to ringBufferFrames regardless of
// file length and keeps decoding off the malgo audio thread.
type streamingSource struct {
	streamer beep.Streamer
	decoder  beep.StreamSeekCloser
	live     liveDecoder
	tracks   trackDecoder
	onDrain  func(natural bool)
	// normalize says whether the source is levelled; nil never levels it.
	// norm is owned by the prefetch goroutine.
	normalize func() bool
	norm      *normalizer
	// levelsOn, when set and true, has mixAdd record what it plays in
	// levelTap.
	levelsOn *atomic.Bool
	file     *os.File
	wakeCh   chan struct{}
	doneCh   chan struct{}
	cancelFn context.CancelFunc
	meta     atomic.Pointer[trackmeta.Meta]
	path     string
	// localPath is the file the source reads when it is not path itself,
	// and release frees it once the decoder is closed.
	localPath string
	release   func()
	ring      [][2]float64
	chunk     [][2]float64
	// appliedVolume is the gain the last mixAdd ended on. Only mixAdd reads
	// or writes it, on the audio thread.
	appliedVolume float64
	totalFrames   int64
	// tickInterval is how often the prefetch goroutine wakes on its own; zero
	// means defaultPrefetchTick. Tests lengthen it so that a full ring can only
	// be the result of a burst fill, never of one chunk per wake-up.
	tickInterval time.Duration
	sourceRate   int
	quality      int
	mu           syncutil.Mutex
	seekMu       syncutil.Mutex
	// volumeBits is the target gain as math.Float64bits, set from any
	// goroutine and read once per mixAdd.
	volumeBits     atomic.Uint64
	readPos        atomic.Uint64
	writePos       atomic.Uint64
	played         atomic.Int64
	seekSrcFrame   atomic.Int64
	underruns      atomic.Uint64
	levelTap       levelTap
	seekPending    atomic.Bool
	consumerActive atomic.Bool
	underrunActive atomic.Bool
	eof            atomic.Bool
	decodeFailed   atomic.Bool
	stopped        atomic.Bool
	paused         atomic.Bool
	// ownMeta is set when the decoder supplied the track's tags at open.
	ownMeta bool
}

// openPath is the file the source reads.
func (s *streamingSource) openPath() string {
	if s.localPath != "" {
		return s.localPath
	}
	return s.path
}

func streamerAtTargetSampleRate(source beep.Streamer, sourceRate beep.SampleRate, quality int) beep.Streamer {
	if sourceRate == beep.SampleRate(targetSampleRate) {
		return source
	}
	return beep.Resample(quality, sourceRate, beep.SampleRate(targetSampleRate), source)
}

// newStreamingSource opens path for streaming decode and returns a ready source.
// The prefetch goroutine is not started yet; start it before device registration.
func newStreamingSource(path string, volume float64, quality int, opts decodeOptions) (*streamingSource, error) {
	od, err := openDecoder(path, opts)
	if err != nil {
		return nil, err
	}
	return sourceFromDecoder(path, od, volume, quality), nil
}

// sourceFromDecoder wraps an opened decoder in a ready source.
func sourceFromDecoder(path string, od *openedDecoder, volume float64, quality int) *streamingSource {
	totalFrames := int64(-1)
	if n := od.decoder.Len(); n >= 0 && od.live == nil {
		totalFrames = int64(float64(n) * float64(targetSampleRate) / float64(od.rate))
	}

	s := &streamingSource{
		ring:          make([][2]float64, ringBufferFrames),
		path:          path,
		appliedVolume: clampVolume(volume),
		totalFrames:   totalFrames,
		tickInterval:  defaultPrefetchTick,
		sourceRate:    int(od.rate),
		quality:       quality,
		wakeCh:        make(chan struct{}, 1),
		decoder:       od.decoder,
		live:          od.live,
		tracks:        od.tracks,
		file:          od.file,
		streamer:      streamerAtTargetSampleRate(od.decoder, od.rate, quality),
		chunk:         make([][2]float64, decodeChunkFrames),
		ownMeta:       od.meta != nil || od.live != nil,
	}
	if meta := nonEmptyMeta(od.meta); meta != nil {
		s.meta.Store(meta)
	}
	s.setVolume(volume)
	return s
}

// liveResampleSlack is how many source frames beyond the ones it turns into
// output the resampler can read ahead: one 512-frame buffer plus its
// interpolation window.
const liveResampleSlack = 512 + 64

// liveChunk bounds a pull of n output frames from a live source to what it
// has buffered, because the resampler takes any short read for the end of
// the stream. It returns 0 when nothing can be pulled yet. A stream that has
// ended is pulled in full so its end is seen.
func (s *streamingSource) liveChunk(n int) int {
	if s.live == nil || s.decoder.Err() != nil {
		return n
	}
	buffered := s.live.Buffered()
	if s.sourceRate == targetSampleRate {
		return min(n, buffered)
	}
	usable := buffered - liveResampleSlack
	if usable <= 0 {
		return 0
	}
	return min(n, int(int64(usable)*targetSampleRate/int64(s.sourceRate)))
}

// suspendLive drops a live stream's connection while it is paused.
func (s *streamingSource) suspendLive() {
	if s.live != nil {
		s.live.Suspend()
	}
}

// resumeLive reconnects a paused live stream at the live point, dropping
// the audio buffered before the pause.
func (s *streamingSource) resumeLive() {
	if s.live == nil {
		return
	}
	s.live.Resume()
	s.seek(0)
}

// trackAt returns the index of the track holding output frame played.
func trackAt(starts []int, played int64, sourceRate int) int {
	src := played * int64(sourceRate) / targetSampleRate
	idx := 0
	for i, start := range starts {
		if int64(start) <= src {
			idx = i
		}
	}
	return idx
}

// skipTrack moves delta tracks from the one playing. Going back from more
// than a few seconds into a track restarts it.
func (s *streamingSource) skipTrack(delta int) error {
	if s.tracks == nil {
		return ErrSingleTrack
	}
	starts := s.tracks.TrackStarts()
	if len(starts) == 0 {
		return ErrSingleTrack
	}
	played := s.played.Load()
	cur := trackAt(starts, played, s.sourceRate)
	target := cur + delta
	if delta < 0 {
		into := played - int64(starts[cur])*targetSampleRate/int64(s.sourceRate)
		if into > restartTrackFrames {
			target++
		}
	}
	if target >= len(starts) {
		return fmt.Errorf("no track after %d", cur+1)
	}
	target = max(target, 0)
	// Round up, so the source frame the seek lands on is the track's first
	// and not the last of the track before it.
	frame := (int64(starts[target])*targetSampleRate + int64(s.sourceRate) - 1) / int64(s.sourceRate)
	s.seekTo(frame)
	return nil
}

// restartTrackFrames is how far into a track going back restarts it rather
// than going to the one before.
const restartTrackFrames = 3 * targetSampleRate

// maxPlaybackVolume is the highest gain a source plays at.
const maxPlaybackVolume = 2.0

func clampVolume(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	return min(v, maxPlaybackVolume)
}

// setVolume sets the gain mixAdd moves to, from any goroutine.
func (s *streamingSource) setVolume(v float64) {
	s.volumeBits.Store(math.Float64bits(clampVolume(v)))
}

// volume returns the gain mixAdd moves to.
func (s *streamingSource) volume() float64 {
	return math.Float64frombits(s.volumeBits.Load())
}

// startPrefetch launches the background goroutine that fills the ring buffer.
// Call before device registration so playback starts with buffered audio.
func (s *streamingSource) startPrefetch() {
	ctx, cancelFn := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.mu.Lock()
	s.cancelFn = cancelFn
	s.doneCh = done
	s.mu.Unlock()
	go s.prefetch(ctx, done)
}

// close closes the decoder and its file, and releases a resolved copy. Once
// startPrefetch has run, only the prefetch goroutine calls it.
func (s *streamingSource) close() {
	if err := s.decoder.Close(); err != nil {
		log.Warn().Err(err).Str("path", s.path).Msg("close audio decoder")
	}
	if s.file != nil {
		if err := s.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			log.Warn().Err(err).Str("path", s.path).Msg("close audio file")
		}
	}
	if s.release != nil {
		s.release()
	}
}

// prefetch runs in a background goroutine, filling the single-producer,
// single-consumer ring buffer from the decoder.
func (s *streamingSource) prefetch(ctx context.Context, done chan struct{}) {
	defer close(done)
	defer s.close()

	interval := s.tickInterval
	if interval <= 0 {
		interval = defaultPrefetchTick
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var reportedUnderruns uint64
	// pending frames are decoded into the ring past writePos but not yet
	// published, while the normalizer measures the start of the track.
	pending := 0

prefetchLoop:
	for {
		if s.stopped.Load() {
			return
		}

		if s.seekPending.Load() {
			s.seekMu.Lock()
			seekFrame := s.seekSrcFrame.Load()
			// An int is 32 bits on ARM32; a frame beyond it cannot be in a
			// file whose length the decoder reported.
			// A live stream only drops what it had buffered.
			if s.live == nil {
				if err := s.decoder.Seek(int(min(seekFrame, int64(math.MaxInt)))); err != nil {
					log.Warn().Err(err).Str("path", s.path).Msg("seek audio decoder")
				}
			}
			s.streamer = streamerAtTargetSampleRate(s.decoder, beep.SampleRate(s.sourceRate), s.quality)
			s.readPos.Store(0)
			s.writePos.Store(0)
			s.eof.Store(false)
			s.underrunActive.Store(false)
			s.seekPending.Store(false)
			s.seekMu.Unlock()
			pending = 0
		}

		if count := s.underruns.Load(); count > reportedUnderruns {
			log.Warn().
				Str("path", s.path).
				Uint64("underruns", count).
				Int("bufferedFrames", s.bufferedFrames()).
				Msg("audio stream buffer underrun")
			reportedUnderruns = count
		}

		// Fill all available ring space before sleeping. The producer writes frame
		// data before publishing writePos; the callback consumes published frames
		// and advances readPos. Neither side takes a mutex.
		for !s.paused.Load() && !s.eof.Load() && !s.stopped.Load() {
			if s.seekPending.Load() {
				continue prefetchLoop
			}
			readPos := s.readPos.Load()
			writePos := s.writePos.Load()
			buffered := writePos - readPos + uint64(pending)
			if buffered >= uint64(len(s.ring)) {
				pending = s.publishPending(pending)
				break
			}

			space := len(s.ring) - boundedFrameCount(buffered, len(s.ring))
			n := s.liveChunk(min(space, len(s.chunk)))
			if n == 0 {
				// A live stream that has run dry for now keeps holding
				// what the normalizer is still measuring, so its gain is
				// not settled on a fraction of a second of audio.
				if !s.normWarming() {
					pending = s.publishPending(pending)
				}
				break
			}
			written, ok := s.streamer.Stream(s.chunk[:n])
			if s.seekPending.Load() {
				continue prefetchLoop
			}
			if written > 0 {
				frames := s.chunk[:written]
				warming := s.levelChunk(frames)
				start := writePos + uint64(pending)
				for i := range written {
					s.ring[(start+uint64(i))%uint64(len(s.ring))] = frames[i]
				}
				pending += written
				if !warming || pending >= normWarmupFrames {
					pending = s.publishPending(pending)
				}
			}
			if ok && written == 0 {
				// Nothing ready yet; wait for the next wake-up rather than spin.
				if !s.normWarming() {
					pending = s.publishPending(pending)
				}
				break
			}
			if !ok {
				pending = s.publishPending(pending)
				if err := s.decoder.Err(); err != nil {
					// A failed decode is not the track finishing: it drains
					// as a stop, so the slot does not move on as if it had
					// played to the end.
					s.decodeFailed.Store(true)
					log.Error().Err(err).Str("path", s.path).Msg("audio decode error")
				}
				// Publish EOF only after final frames. Loading EOF before writePos
				// lets the consumer observe every frame before reporting drained.
				s.eof.Store(true)
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
		case <-ticker.C:
		}
	}
}

// levelChunk runs the normalizer over freshly decoded frames. While the
// start of the track is still being measured it only measures them and
// reports true; the frames are levelled when publishPending settles it.
func (s *streamingSource) levelChunk(frames [][2]float64) bool {
	enabled := s.normalize != nil && s.normalize()
	if s.norm == nil {
		if !enabled {
			return false
		}
		s.norm = newNormalizer()
	}
	if meta := s.meta.Load(); meta != nil && meta.HasReplayGain {
		s.norm.setReplayGain(meta.ReplayGainDB)
	}
	if !s.norm.settled {
		if !enabled {
			s.norm.settled = true
			return false
		}
		s.norm.observe(frames)
		return true
	}
	if !enabled {
		if !s.norm.bypassed() {
			s.norm.apply(frames, false)
		}
		return false
	}
	s.norm.observe(frames)
	s.norm.apply(frames, true)
	return false
}

// normWarming reports whether the normalizer is still measuring the start
// of the track, holding the frames decoded so far.
func (s *streamingSource) normWarming() bool {
	return s.norm != nil && !s.norm.settled
}

// publishPending levels the frames held back while the normalizer
// measured the start of the track and hands them to the audio thread. It
// returns the new pending count, zero.
func (s *streamingSource) publishPending(pending int) int {
	if pending == 0 {
		return 0
	}
	writePos := s.writePos.Load()
	if s.norm != nil && !s.norm.settled {
		s.norm.settle()
		size := uint64(len(s.ring))
		first := int(writePos % size) //nolint:gosec // bounded by the ring length.
		head := min(pending, len(s.ring)-first)
		s.norm.apply(s.ring[first:first+head], true)
		s.norm.apply(s.ring[:pending-head], true)
	}
	s.writePos.Store(writePos + uint64(pending)) //nolint:gosec // pending counts frames written, never negative.
	return 0
}

func boundedFrameCount(frames uint64, limit int) int {
	if limit <= 0 || frames == 0 {
		return 0
	}
	if frames >= uint64(limit) {
		return limit
	}
	return int(frames) //nolint:gosec // frames is proven positive and below the platform-sized limit.
}

func (s *streamingSource) bufferedFrames() int {
	if s.seekPending.Load() {
		return 0
	}
	readPos := s.readPos.Load()
	writePos := s.writePos.Load()
	if writePos <= readPos {
		return 0
	}
	buffered := writePos - readPos
	return boundedFrameCount(buffered, len(s.ring))
}

func (s *streamingSource) wakePrefetch() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// mixAdd implements mixSource. Called on the malgo realtime thread; this is the
// single ring consumer and performs no blocking synchronization or allocation.
func (s *streamingSource) mixAdd(buf [][2]float64, n int) (int, bool) {
	if s.stopped.Load() {
		return 0, true
	}
	if s.paused.Load() || s.seekPending.Load() {
		return 0, false
	}

	s.consumerActive.Store(true)
	if s.seekPending.Load() {
		s.consumerActive.Store(false)
		return 0, false
	}

	// Load EOF before writePos. When EOF is true, the producer's final writePos
	// publication is guaranteed to be visible before deciding the source drained.
	eof := s.eof.Load()
	readPos := s.readPos.Load()
	writePos := s.writePos.Load()
	available := writePos - readPos
	written := boundedFrameCount(available, n)
	// A volume change ramps across this buffer rather than stepping, which
	// would click.
	from, target := s.appliedVolume, s.volume()
	step := 0.0
	if written > 0 && from != target {
		step = (target - from) / float64(written)
	}
	gain := from
	for i := range written {
		gain += step
		sample := s.ring[(readPos+uint64(i))%uint64(len(s.ring))]
		buf[i][0] += sample[0] * gain
		buf[i][1] += sample[1] * gain
	}
	if written > 0 {
		s.appliedVolume = target
		if s.levelsOn != nil && s.levelsOn.Load() {
			s.levelTap.add(s.ring, readPos, written)
		}
	}
	if written > 0 {
		readPos += uint64(written)
		s.readPos.Store(readPos)
		s.played.Add(int64(written))
		s.underrunActive.Store(false)
	}

	// The ring is empty until the first frames after a start or a seek are
	// published; that wait is not an underrun.
	if written < n && !eof && writePos > 0 && s.underrunActive.CompareAndSwap(false, true) {
		s.underruns.Add(1)
	}

	if !eof {
		s.consumerActive.Store(false)
		return written, false
	}
	// Re-read writePos after EOF so final producer frames cannot be skipped.
	drained := s.writePos.Load() == readPos
	if s.seekPending.Load() {
		drained = false
	}
	s.consumerActive.Store(false)
	return written, drained
}

// isActive returns false when paused (contributing silence) so the device can be
// released when all sources are idle.
func (s *streamingSource) isActive() bool {
	return !s.paused.Load() && !s.stopped.Load()
}

// fail cancels the prefetch goroutine and fires the drain callback, used when the
// device fails to open. Does not block waiting for the goroutine to exit.
func (s *streamingSource) fail() {
	s.stopped.Store(true)
	s.mu.Lock()
	cancelFn := s.cancelFn
	s.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	s.onDrained()
}

// onDrained is called by the device manager goroutine when this source drains.
// It determines whether the drain was natural (track reached EOF) or not
// (Stop/replace, or a decode failure), then cancels the prefetch goroutine, which parks at EOF while
// the ring tail plays out and would otherwise leak.
func (s *streamingSource) onDrained() {
	natural := !s.stopped.Swap(true) && !s.decodeFailed.Load()
	s.mu.Lock()
	cancelFn := s.cancelFn
	s.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if s.onDrain != nil {
		s.onDrain(natural)
	}
}

// setPaused sets the paused flag and reports whether it changed.
func (s *streamingSource) setPaused(paused bool) bool {
	was := s.paused.Swap(paused)
	// Wake the prefetch goroutine on resume so it can refill the ring.
	if !paused {
		s.wakePrefetch()
	}
	return was != paused
}

// togglePause flips the paused state and returns the new value.
func (s *streamingSource) togglePause() bool {
	for {
		wasPaused := s.paused.Load()
		nowPaused := !wasPaused
		if !s.paused.CompareAndSwap(wasPaused, nowPaused) {
			continue
		}
		if !nowPaused {
			s.wakePrefetch()
		}
		return nowPaused
	}
}

// seek schedules a seek to the given offset from the current position.
// The ring buffer is flushed atomically; a brief silence occurs during the re-fill.
func (s *streamingSource) seek(offset time.Duration) {
	s.seekWith(func(played int64) int64 {
		return played + int64(offset.Seconds()*targetSampleRate)
	})
}

// seekTo moves playback to output frame frame.
func (s *streamingSource) seekTo(frame int64) {
	s.seekWith(func(int64) int64 { return frame })
}

// seekWith moves playback to the output frame target returns for the
// frame playing once the audio callback is held off.
func (s *streamingSource) seekWith(target func(played int64) int64) {
	s.seekMu.Lock()
	defer s.seekMu.Unlock()

	// Gate new callback reads, then wait for any callback already consuming the
	// ring to finish before replacing playback position and decoder state.
	s.seekPending.Store(true)
	deadline := time.Now().Add(3 * time.Second)
	for s.consumerActive.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.consumerActive.Load() {
		log.Warn().Str("path", s.path).Msg("timeout waiting for audio consumer before seek")
	}

	newPlayed := target(s.played.Load())
	if newPlayed < 0 {
		newPlayed = 0
	}
	if s.totalFrames > 0 && newPlayed > s.totalFrames {
		newPlayed = s.totalFrames
	}
	srcFrame := newPlayed * int64(s.sourceRate) / targetSampleRate
	s.seekSrcFrame.Store(srcFrame)
	s.played.Store(newPlayed)
	s.eof.Store(false)
	s.wakePrefetch()
}

// startAt positions a source that has not started playing offset into the
// track. An offset outside the track, or a track that is not the expected
// length, starts from the beginning.
func (s *streamingSource) startAt(offset, expected time.Duration) {
	if offset <= 0 || s.live != nil {
		return
	}
	if s.totalFrames > 0 {
		length := sampleDuration(s.totalFrames)
		if offset >= length {
			return
		}
		if expected > 0 && (length-expected > startAtLengthTolerance || expected-length > startAtLengthTolerance) {
			return
		}
	}
	s.seek(offset)
}

// startAtLengthTolerance absorbs the rounding between how a track's length
// was measured when its position was saved and now.
const startAtLengthTolerance = time.Second

// stopAndDeregister cancels the prefetch goroutine and removes this source from
// the shared device. Blocks until the prefetch goroutine exits.
func (s *streamingSource) stopAndDeregister() {
	s.stopped.Store(true)
	s.mu.Lock()
	cancelFn := s.cancelFn
	doneCh := s.doneCh
	s.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
			log.Warn().Str("path", s.path).Msg("timeout waiting for audio prefetch cleanup")
		}
	}

	globalDevice.deregister(s)
}

// state returns a snapshot of the current playback state.
func (s *streamingSource) state() PlaybackState {
	paused := s.paused.Load()
	stopped := s.stopped.Load()
	eof := s.eof.Load()
	played := s.played.Load()
	return PlaybackState{
		Meta:       s.trackMeta(played),
		Path:       s.path,
		Position:   sampleDuration(played),
		Duration:   sampleDuration(s.totalFrames),
		Playing:    !paused && !stopped && (!eof || s.bufferedFrames() != 0),
		Paused:     paused,
		Live:       s.live != nil,
		MultiTrack: s.tracks != nil && len(s.tracks.TrackStarts()) > 1,
	}
}

// trackMeta is the source's tags, numbered with the track playing when the
// source plays several back to back, at output frame played.
func (s *streamingSource) trackMeta(played int64) *trackmeta.Meta {
	meta := s.meta.Load()
	if s.tracks == nil {
		return meta
	}
	starts := s.tracks.TrackStarts()
	if len(starts) < 2 {
		return meta
	}
	idx := trackAt(starts, played, s.sourceRate)
	if per, ok := s.tracks.(trackMetaDecoder); ok {
		if m := per.TrackMeta(idx); m != nil {
			return m
		}
	}
	numbered := trackmeta.Meta{}
	if meta != nil {
		numbered = *meta
	}
	numbered.TrackNumber = idx + 1
	numbered.TrackTotal = len(starts)
	return &numbered
}

func sampleDuration(samples int64) time.Duration {
	if samples <= 0 {
		return 0
	}
	return time.Duration(samples) * time.Second / targetSampleRate
}

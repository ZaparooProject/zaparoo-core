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
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/gen2brain/malgo"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// mixSource is implemented by all audio sources that contribute to the shared output device.
// All methods may be called on the malgo audio thread and must not block or allocate.
type mixSource interface {
	// mixAdd sums up to n stereo frames into buf[0:n] (adding to, not replacing, existing values).
	// Returns frames added and whether the source is permanently exhausted.
	mixAdd(buf [][2]float64, n int) (written int, drained bool)
	// isActive returns false when the source will produce no more audio (e.g. paused).
	// A paused source is still registered; it returns (0, false) from mixAdd.
	isActive() bool
}

type mixSourceEntry struct {
	source  mixSource
	drained atomic.Bool
}

type mixSourceList []*mixSourceEntry

// sharedDevice is a single on-demand malgo output device shared by all audio sources.
// It opens when the first source registers, mixes all sources in the audio callback,
// and releases when no source is active, whether finished, paused or closed.
// This prevents concurrent ALSA device opens, which crash miniaudio on MiSTer.
//
// Control paths serialize mutations with devMu, then publish an immutable source
// snapshot. The realtime callback only reads that snapshot and never takes devMu.
type sharedDevice struct {
	initContext  func([]malgo.Backend, malgo.ContextConfig, malgo.LogProc) (*malgo.AllocatedContext, error)
	startDevice  func(malgo.Context, malgo.DeviceConfig, malgo.DeviceCallbacks) (*malgo.Device, error)
	fs           afero.Fs
	malgoCtx     *malgo.AllocatedContext
	device       *malgo.Device
	cancelFn     context.CancelFunc
	devDone      chan struct{}
	prevDone     <-chan struct{}
	sourceView   atomic.Pointer[mixSourceList]
	outputDevice atomic.Pointer[func() string]
	sources      []*mixSourceEntry
	mixBuf       [][2]float64
	devMu        syncutil.Mutex
	drainPending atomic.Bool
	opening      bool
	// playingOut is set while the last sound's queued samples still play.
	playingOut bool
}

func newSharedDevice() *sharedDevice {
	d := &sharedDevice{}
	d.publishSourcesLocked()
	return d
}

// publishSourcesLocked replaces the callback's immutable source snapshot.
// Caller must hold devMu unless the device has not yet been published.
func (d *sharedDevice) publishSourcesLocked() {
	view := make(mixSourceList, len(d.sources))
	copy(view, d.sources)
	d.sourceView.Store(&view)
}

// globalDevice is the process-wide audio output device shared by all players.
var globalDevice = newSharedDevice()

// UseSilentOutput sends all playback to miniaudio's null backend, which runs
// the same decode, mix and device callback path without opening a sound card.
// It is for the desktop simulation harness, which must not make sound on the
// host. Call it before anything plays.
func UseSilentOutput() {
	globalDevice.devMu.Lock()
	defer globalDevice.devMu.Unlock()
	globalDevice.initContext = func(
		_ []malgo.Backend, cfg malgo.ContextConfig, logProc malgo.LogProc,
	) (*malgo.AllocatedContext, error) {
		ctx, err := malgo.InitContext([]malgo.Backend{malgo.BackendNull}, cfg, logProc)
		if err != nil {
			return nil, fmt.Errorf("init null audio backend: %w", err)
		}
		return ctx, nil
	}
}

// register adds src and opens the device if not already open.
// Safe to call concurrently.
func (d *sharedDevice) register(src mixSource) {
	d.devMu.Lock()
	d.sources = append(d.sources, &mixSourceEntry{source: src})
	d.publishSourcesLocked()
	needOpen := src.isActive() && !d.opening && d.device == nil
	if needOpen {
		d.opening = true
	}
	d.devMu.Unlock()

	if needOpen {
		go d.open()
	}
}

// deregister removes src and closes the device when no active source remains.
// While the last sound still plays out, paused sources leave the closing to
// manage, so stopping one of them does not cut that sound.
func (d *sharedDevice) deregister(src mixSource) {
	d.devMu.Lock()
	removed := d.removeSourceLocked(src)
	idle := len(d.sources) == 0 || (!hasActiveSource(d.sources) && !d.playingOut)
	d.devMu.Unlock()

	if removed && idle {
		d.closeDevice()
	}
}

func (d *sharedDevice) removeSourceLocked(src mixSource) bool {
	for i, candidate := range d.sources {
		if candidate.source == src {
			d.sources = append(d.sources[:i], d.sources[i+1:]...)
			d.publishSourcesLocked()
			return true
		}
	}
	return false
}

// releaseIfAllPaused closes the device when no source is currently active.
// Call after pausing a source so ALSA is freed when the user pauses background music.
func (d *sharedDevice) releaseIfAllPaused() {
	d.devMu.Lock()
	inUse := d.device != nil || d.opening
	idle := !hasActiveSource(d.sources)
	d.devMu.Unlock()
	if inUse && idle {
		d.closeDevice()
	}
}

func hasActiveSource(sources []*mixSourceEntry) bool {
	for _, entry := range sources {
		if entry.source.isActive() {
			return true
		}
	}
	return false
}

// openIfNeeded re-opens the device when a paused source is resumed.
func (d *sharedDevice) openIfNeeded() {
	d.devMu.Lock()
	needOpen := hasActiveSource(d.sources) && !d.opening && d.device == nil
	if needOpen {
		d.opening = true
	}
	d.devMu.Unlock()

	if needOpen {
		go d.open()
	}
}

// closeDevice cancels the current device context and waits for full release.
func (d *sharedDevice) closeDevice() {
	d.devMu.Lock()
	cancelFn := d.cancelFn
	prevDone := d.devDone
	d.cancelFn = nil
	d.devMu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if prevDone != nil {
		select {
		case <-prevDone:
		case <-time.After(3 * time.Second):
			log.Warn().Msg("timeout waiting for audio device release")
		}
	}
}

// failAllSources snapshots all registered sources, clears the list, clears opening,
// and fires fail() on each in a goroutine. Called when the device fails to open so
// prefetch goroutines exit and media state is cleared instead of leaking silently.
func (d *sharedDevice) failAllSources() {
	d.devMu.Lock()
	srcs := make([]mixSource, len(d.sources))
	for i, entry := range d.sources {
		srcs[i] = entry.source
	}
	d.sources = d.sources[:0]
	d.publishSourcesLocked()
	d.opening = false
	d.devMu.Unlock()

	for _, src := range srcs {
		if f, ok := src.(interface{ fail() }); ok {
			go f.fail()
		}
	}
}

// open initialises the malgo context and device, then runs the manager goroutine.
// Runs in its own goroutine; waits for prevDone before opening to serialise ALSA access.
func (d *sharedDevice) open() {
	// Recover from any panic so audio issues never crash the service.
	defer func() {
		if rec := recover(); rec != nil {
			log.Error().Any("panic", rec).Msg("recovered panic in audio device open")
			d.failAllSources()
		}
	}()

	// Serialise: wait for the previous malgo device to fully release ALSA.
	d.devMu.Lock()
	prevDone := d.prevDone
	d.devMu.Unlock()

	if prevDone != nil {
		select {
		case <-prevDone:
		case <-time.After(3 * time.Second):
			log.Warn().Msg("timeout waiting for previous audio device release")
		}
	}

	// If all sources disappeared while we were waiting, bail out.
	d.devMu.Lock()
	if len(d.sources) == 0 {
		d.opening = false
		d.devMu.Unlock()
		return
	}
	d.devMu.Unlock()

	// Realtime priority puts the audio callback thread on SCHED_FIFO (Linux),
	// so playback keeps running when the rest of the process is busy (e.g.
	// heavy API queries on a CPU-constrained device). The default "highest"
	// priority is a no-op under SCHED_OTHER, which has no priority levels.
	// miniaudio falls back to a normal thread if realtime is not permitted.
	ctxConfig := malgo.ContextConfig{ThreadPriority: malgo.ThreadPriorityRealtime}
	d.devMu.Lock()
	initContext := d.initContext
	d.devMu.Unlock()
	if initContext == nil {
		initContext = malgo.InitContext
	}
	malgoCtx, err := initContext(nil, ctxConfig, nil)
	if err != nil {
		log.Warn().Err(err).Msg("failed to initialize audio context")
		d.failAllSources()
		return
	}
	if malgoCtx == nil {
		log.Warn().Msg("malgo context is nil after initialization")
		d.failAllSources()
		return
	}

	// Pre-allocate scratch mix buffer — one period's worth of frames.
	// Avoids alloc in the realtime callback.
	maxFrames := periodSizeInMilliseconds * targetSampleRate / 1000
	mixBuf := make([][2]float64, maxFrames)

	ctx, cancelFn := context.WithCancel(context.Background()) //nolint:gocritic
	done := make(chan struct{})

	d.devMu.Lock()
	d.malgoCtx = malgoCtx
	d.cancelFn = cancelFn
	d.devDone = done
	d.prevDone = done // next open waits for this one
	d.mixBuf = mixBuf
	d.devMu.Unlock()

	// F32 format, stereo, fixed sample rate with MiSTer-tuned period settings.
	cfg := malgo.DefaultDeviceConfig(malgo.Playback)
	cfg.Playback.Format = malgo.FormatF32
	cfg.Playback.Channels = 2
	cfg.SampleRate = targetSampleRate
	cfg.Alsa.NoMMap = 1
	cfg.PeriodSizeInMilliseconds = periodSizeInMilliseconds
	cfg.Periods = periodCount
	cfg.Playback.DeviceID = d.choosePlaybackDevice(malgoCtx)

	callbacks := malgo.DeviceCallbacks{Data: d.onSamples}
	d.devMu.Lock()
	startDevice := d.startDevice
	d.devMu.Unlock()
	if startDevice == nil {
		startDevice = startPlaybackDevice
	}
	start := func() (*malgo.Device, error) {
		device, startErr := startDevice(malgoCtx.Context, cfg, callbacks)
		// ALSA's default output reports being busy as failing to open.
		if cfg.Playback.DeviceID == nil && errors.Is(startErr, malgo.ErrFailedToOpenBackendDevice) {
			startErr = fmt.Errorf("%w: %w", malgo.ErrBusy, startErr)
		}
		return device, startErr
	}
	deadline := time.Now().Add(busyWait)
	device, err := d.startWhenFree(ctx, deadline, start)
	if err != nil && !errors.Is(err, errNotWanted) && cfg.Playback.DeviceID != nil {
		log.Warn().Err(err).Msg("failed to start chosen audio device, using system default")
		cfg.Playback.DeviceID = nil
		device, err = d.startWhenFree(ctx, deadline, start)
	}
	if errors.Is(err, errNotWanted) {
		cancelFn()
		d.cleanup(done, malgoCtx, nil)
		d.abandonOpen()
		return
	}
	if err != nil {
		log.Warn().Err(err).Msg("failed to start audio device")
		d.failAllSources()
		cancelFn()
		go d.cleanup(done, malgoCtx, nil)
		return
	}

	// Clear opening and publish the device pointer atomically so no concurrent
	// register/openIfNeeded can observe opening==false && device==nil.
	d.devMu.Lock()
	d.device = device
	d.opening = false
	d.devMu.Unlock()

	go d.manage(ctx, device, malgoCtx, done)
}

const (
	// busyWait is how long to wait for an output another program is holding.
	// Outputs without a mixer, such as HDMI on the Raspberry Pi, stay busy for
	// a moment after a game has ended.
	busyWait  = 3 * time.Second
	busyRetry = 50 * time.Millisecond
)

var errNotWanted = errors.New("nothing needs the audio device any more")

// startWhenFree starts a device, waiting until deadline for an output that
// another program holds. It gives up with errNotWanted once ctx is cancelled
// or no source needs the device.
func (d *sharedDevice) startWhenFree(
	ctx context.Context,
	deadline time.Time,
	start func() (*malgo.Device, error),
) (*malgo.Device, error) {
	for {
		if ctx.Err() != nil || !d.wanted() {
			return nil, errNotWanted
		}
		device, err := start()
		if !errors.Is(err, malgo.ErrBusy) || !time.Now().Before(deadline) {
			return device, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(busyRetry):
		}
	}
}

// abandonOpen ends an open that nothing needed any more. Paused sources stay
// registered to resume later. One that became active meanwhile saw the open
// still running and left it to that, so it is opened for here.
func (d *sharedDevice) abandonOpen() {
	d.devMu.Lock()
	d.opening = hasActiveSource(d.sources)
	reopen := d.opening
	d.devMu.Unlock()

	if reopen {
		go d.open()
	}
}

// wanted reports whether any source still needs the device.
func (d *sharedDevice) wanted() bool {
	d.devMu.Lock()
	defer d.devMu.Unlock()
	return hasActiveSource(d.sources)
}

// startPlaybackDevice initialises and starts a playback device, releasing it
// again if it initialises but fails to start.
func startPlaybackDevice(
	malgoCtx malgo.Context,
	cfg malgo.DeviceConfig, //nolint:gocritic // matches malgo.InitDevice
	callbacks malgo.DeviceCallbacks,
) (*malgo.Device, error) {
	device, err := malgo.InitDevice(malgoCtx, cfg, callbacks)
	if err != nil {
		return nil, fmt.Errorf("init audio device: %w", err)
	}
	if err := device.Start(); err != nil {
		device.Uninit()
		return nil, fmt.Errorf("start audio device: %w", err)
	}
	return device, nil
}

// choosePlaybackDevice resolves the output device setting against the devices
// the context lists. It returns nil for the system default, including when the
// setting matches nothing, so a missing speaker never silences playback.
func (d *sharedDevice) choosePlaybackDevice(malgoCtx *malgo.AllocatedContext) unsafe.Pointer {
	setting := d.outputDeviceSetting()
	if setting == "" {
		return nil
	}
	infos, err := malgoCtx.Devices(malgo.Playback)
	if err != nil {
		log.Warn().Err(err).Str("device", setting).
			Msg("failed to list audio devices, using system default")
		return nil
	}
	devices := playbackCandidates(infos)
	var usbCards []int
	if strings.EqualFold(setting, OutputDeviceAuto) {
		fs := d.fs
		if fs == nil {
			fs = afero.NewOsFs()
		}
		usbCards = usbSoundCards(fs)
	}
	id, reason := selectPlaybackDevice(setting, devices, usbCards)
	if id == nil && reason == "" {
		log.Warn().Str("device", setting).Strs("available", candidateNames(devices)).
			Msg("audio device not found, using system default")
		return nil
	}
	log.Debug().Str("device", setting).Strs("available", candidateNames(devices)).
		Msgf("audio output: %s", reason)
	if id == nil {
		return nil
	}
	// malgo takes the ID as a pointer and copies it during InitDevice.
	return unsafe.Pointer(id) //nolint:gosec // points at a Go-owned malgo.DeviceID
}

// queuedAudio is how much sound the device can still hold when the callback
// hands over a source's last samples: the buffer it was asked for, and one
// period more for what the output itself holds.
const queuedAudio = (periodCount + 1) * periodSizeInMilliseconds * time.Millisecond

// manage runs while the device is open. It removes sources marked drained by
// the callback and shuts down the device when no active source is left or ctx is
// cancelled. Paused sources stay registered. Stopping a device drops what it has
// queued, so after the last source it stays open until that has played.
func (d *sharedDevice) manage(
	ctx context.Context,
	device *malgo.Device,
	malgoCtx *malgo.AllocatedContext,
	done chan struct{},
) {
	defer d.cleanup(done, malgoCtx, device)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	var played <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-played:
			played = nil
			d.devMu.Lock()
			idle := !hasActiveSource(d.sources)
			d.playingOut = false
			// Another sound that has just drained still has its own queue to play.
			if idle && d.drainPending.Load() {
				d.playingOut = true
				played = time.After(queuedAudio)
				idle = false
			}
			d.devMu.Unlock()
			if idle {
				return
			}
		case <-ticker.C:
			if !d.drainPending.Swap(false) {
				continue
			}
			d.devMu.Lock()
			drained := make([]mixSource, 0, len(d.sources))
			remaining := d.sources[:0]
			for _, entry := range d.sources {
				if entry.drained.Load() {
					drained = append(drained, entry.source)
					continue
				}
				remaining = append(remaining, entry)
			}
			if len(drained) > 0 {
				d.sources = remaining
				d.publishSourcesLocked()
			}
			// Paused music stays registered but needs no device: a game that
			// paused it may be waiting for the output.
			playOut := len(drained) > 0 && !hasActiveSource(d.sources)
			if playOut {
				d.playingOut = true
			}
			d.devMu.Unlock()

			for _, src := range drained {
				// Notify asynchronously because source cleanup may block on decoder I/O.
				go func(drainedSrc mixSource) {
					if cb, ok := drainedSrc.(interface{ onDrained() }); ok {
						cb.onDrained()
					}
				}(src)
			}

			if playOut {
				played = time.After(queuedAudio)
			}
		}
	}
}

// cleanup stops and uninitialises the device and context.
func (d *sharedDevice) cleanup(
	done chan struct{},
	malgoCtx *malgo.AllocatedContext,
	device *malgo.Device,
) {
	defer close(done)

	if device != nil {
		if err := device.Stop(); err != nil {
			log.Warn().Err(err).Msg("failed to stop audio device")
		}
		device.Uninit()
	}
	if malgoCtx != nil {
		if err := malgoCtx.Uninit(); err != nil {
			log.Warn().Err(err).Msg("failed to uninit malgo context")
		}
		malgoCtx.Free()
	}

	d.devMu.Lock()
	d.device = nil
	d.malgoCtx = nil
	d.playingOut = false
	// A source may have registered while a real device was tearing down (register saw
	// device!=nil and skipped open). Re-trigger open so active playback isn't silently orphaned.
	// Guard on device!=nil: init-failure paths call cleanup with device==nil (nothing ran).
	needOpen := device != nil && hasActiveSource(d.sources) && !d.opening
	if needOpen {
		d.opening = true
	}
	d.devMu.Unlock()

	if needOpen {
		go d.open()
	}
}

// onSamples is the malgo audio callback. It mixes all registered sources into the output
// buffer. Called on the malgo audio thread — must not block, allocate, or make syscalls.
func (d *sharedDevice) onSamples(output, _ []byte, frameCount uint32) {
	n := int(frameCount)
	if n > len(d.mixBuf) {
		n = len(d.mixBuf)
	}

	// Zero the scratch buffer before mixing.
	for i := range d.mixBuf[:n] {
		d.mixBuf[i] = [2]float64{}
	}

	if view := d.sourceView.Load(); view != nil {
		for _, entry := range *view {
			_, drained := entry.source.mixAdd(d.mixBuf, n)
			if drained {
				entry.drained.Store(true)
				d.drainPending.Store(true)
			}
		}
	}

	// Convert float64 mix buffer to F32 output bytes, clamping to [-1, 1].
	offset := 0
	for i := range n {
		l := float32(clampF64(d.mixBuf[i][0], -1, 1))
		r := float32(clampF64(d.mixBuf[i][1], -1, 1))
		binary.LittleEndian.PutUint32(output[offset:], math.Float32bits(l))
		offset += 4
		binary.LittleEndian.PutUint32(output[offset:], math.Float32bits(r))
		offset += 4
	}

	// Zero any trailing output bytes we didn't fill.
	for i := offset; i < len(output); i++ {
		output[i] = 0
	}
}

func clampF64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

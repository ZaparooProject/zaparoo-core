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

// Package zapdisplay drives a Zaparoo display accessory over USB serial.
//
// The accessory is display-only: it never produces scans. On every media change
// it is sent the title, system name and cover art that Core already holds, so
// unlike a picture-pack display it works for any scraped media without shipping
// per-system artwork of its own.
package zapdisplay

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"go.bug.st/serial"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

const (
	driverID = "zapdisplay"

	// artworkMaxSize is the longest edge asked of Core's artwork pipeline. It is
	// the tier above the cover slot's 180px, so the image never needs upscaling
	// and the decode stays cheap on constrained devices.
	artworkMaxSize = 256

	// launchingDelay is how long a media change may run before the display puts
	// up a launching frame. Below this the work finishes fast enough that the
	// extra frame reads as a flash rather than as feedback.
	launchingDelay = 200 * time.Millisecond

	// espressifVID is the USB vendor ID the display enumerates under. The
	// firmware uses the ESP32-S3's native USB peripheral, which reports
	// Espressif's stock ID and no product string, so this is the only thing
	// that can be checked before opening a port.
	//
	// Probing writes a line to whatever is on the other end, and /dev/ttyACM*
	// is also where 3D printers, Arduino-class boards and CNC controllers
	// appear. Narrowing to this vendor keeps the handshake away from them.
	espressifVID = "303a"

	// refreshInterval re-sends the current scene so the firmware's uptime-based
	// anti-retention offset advances during a long session. It never re-uploads
	// the cover.
	refreshInterval = 2 * time.Minute
)

var (
	_ readers.Reader          = (*Reader)(nil)
	_ readers.ArtworkConsumer = (*Reader)(nil)
	_ readers.NoticeConsumer  = (*Reader)(nil)
)

// vendorLookup reports the USB vendor and product IDs behind a serial device,
// or ok=false when they cannot be determined. It is a field on the reader, like
// the port factory and the clock, so a test can exercise the vendor filter
// without a real device attached.
type vendorLookup func(path string) (vid, pid string, ok bool)

// maxPendingNotices is how many messages can wait for the display. More than a
// few would only be read long after they mattered.
const maxPendingNotices = 4

// notice is a message shown over the current scene for a while.
type notice struct {
	text     string
	duration time.Duration
}

// interfaceLookup reports the USB interface name behind a serial device, or an
// empty string when it is unknown.
type interfaceLookup func(path string) string

// Reader is a Zaparoo display accessory.
type Reader struct {
	cfg          *config.Instance
	portFactory  serialPortFactory
	clock        clockwork.Clock
	vendorIDs    vendorLookup
	interfaces   interfaceLookup
	listPorts    func() ([]string, error)
	artwork      readers.ArtworkSource
	session      *session
	workerCtx    context.Context
	workerCancel context.CancelFunc
	// desired is what the display should be showing; nil means idle. wake
	// carries a single coalescing signal, so any burst of media changes
	// collapses into one render of the newest state.
	desired   *models.ActiveMedia
	wake      chan struct{}
	notices   chan notice
	applied   sceneIdentity
	cachedKey string
	cachedID  string
	path      string
	info      string
	// The cover the device was last sent, kept in case it loses it. Its size also
	// has to be restated each time the cover is selected.
	cached encodedCover
	mu     syncutil.RWMutex
	wg     sync.WaitGroup
	// artworkGen counts the sources SetArtworkSource has been given.
	artworkGen     int
	connected      atomic.Bool
	defaultEnabled bool
	// recentSent records that this device has been given the covers of what was
	// played before it was connected. Only the worker touches it after Open.
	recentSent bool
}

// NewReader allocates a driver instance. It performs no I/O and starts no
// goroutines: auto-detection builds the full reader list every second and
// discards the instances it does not use.
func NewReader(cfg *config.Instance) *Reader {
	return NewReaderWithDefaults(cfg, false)
}

// NewReaderWithDefaults allocates a driver instance whose enabled-by-default
// state is chosen by the platform. Platforms that ship the display as a
// first-party accessory enable it so it is plug and play; elsewhere it stays
// opt-in, because detection has to write to a serial port to identify it.
func NewReaderWithDefaults(cfg *config.Instance, defaultEnabled bool) *Reader {
	return &Reader{
		cfg:            cfg,
		portFactory:    openSerialPort,
		clock:          clockwork.NewRealClock(),
		vendorIDs:      helpers.SerialDeviceVIDPID,
		interfaces:     helpers.SerialDeviceInterface,
		listPorts:      helpers.GetUSBCDCDeviceList,
		wake:           make(chan struct{}, 1),
		notices:        make(chan notice, maxPendingNotices),
		defaultEnabled: defaultEnabled,
	}
}

func (r *Reader) Metadata() readers.DriverMetadata {
	return readers.DriverMetadata{
		ID:                driverID,
		DefaultEnabled:    r.defaultEnabled,
		DefaultAutoDetect: true,
		PathKind:          readers.PathKindSerial,
		CanAutoDetect:     true,
		Description:       "Zaparoo display accessory",
	}
}

func (*Reader) IDs() []string {
	return []string{driverID}
}

func (*Reader) Capabilities() []readers.Capability {
	return []readers.Capability{readers.CapabilityDisplay}
}

// SetArtworkSource implements readers.ArtworkConsumer. Core calls it when the
// reader is registered; the driver renders title and system only until then.
func (r *Reader) SetArtworkSource(source readers.ArtworkSource) {
	r.mu.Lock()
	r.artwork = source
	r.artworkGen++
	r.mu.Unlock()
	// What is showing may have been drawn without a source, and the idle screen
	// has covers to be sent.
	r.wakeWorker()
}

func (r *Reader) Path() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.path
}

func (r *Reader) Connected() bool {
	return r.connected.Load()
}

func (r *Reader) Info() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.connected.Load() {
		return driverID + " (disconnected)"
	}
	if r.info != "" {
		return r.info
	}
	return driverID + " (" + r.path + ")"
}

func (r *Reader) ReaderID() string {
	path := r.Path()
	stablePath := helpers.GetUSBTopologyPath(path)
	if stablePath == "" {
		stablePath = path
	}
	return readers.GenerateReaderID(driverID, stablePath)
}

func (*Reader) Write(string) (*tokens.Token, error) {
	return nil, errors.New("writing not supported on display-only reader")
}

func (*Reader) CancelWrite() {
	// No-op: this reader cannot write tokens.
}

// Detect looks for a display on a serial port no reader has open. That includes
// one of its own: Core runs as root on MiSTer, where nothing stops a port being
// opened twice, and a handshake in the middle of an upload ruins both.
func (r *Reader) Detect(ignorePaths []string) string {
	ports, err := r.listPorts()
	if err != nil {
		log.Warn().Err(err).Msg("zapdisplay: failed to list serial ports")
		return ""
	}

	refreshFailedProbes()
	now := r.clock.Now()

	for _, path := range ports {
		if helpers.Contains(ignorePaths, path) {
			continue
		}
		if probeFailedRecently(path, now) {
			continue
		}
		if !r.couldBeDisplay(path) {
			continue
		}
		if r.probe(path) {
			clearFailedProbe(path)
			return driverID + ":" + path
		}
		recordFailedProbe(path, now)
	}
	return ""
}

// couldBeDisplay reports whether a port is worth opening at all.
//
// Auto-detect runs every second, so without this the driver would write its
// handshake to every unrelated serial device on the machine, repeatedly. When
// the vendor cannot be determined the port is still probed: that is the case
// everywhere but Linux, where refusing would make the display undetectable.
//
// A display with an NFC reader wired to it has a second port that leads straight
// to the reader. It belongs to the reader's driver, so the handshake stays off it.
func (r *Reader) couldBeDisplay(path string) bool {
	vid, _, ok := r.vendorIDs(path)
	if !ok {
		return true
	}
	return vid == espressifVID && r.interfaces(path) != helpers.DisplayReaderPortInterface
}

// probe opens a port and runs the handshake, then closes it again. Open
// re-opens the winner, matching how auto-detection drives every other driver.
func (r *Reader) probe(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	defer cancel()

	sess, err := r.dial(path)
	if err != nil {
		log.Trace().Err(err).Str("port", path).Msg("zapdisplay: port not usable")
		return false
	}
	defer func() {
		if closeErr := sess.close(); closeErr != nil {
			log.Trace().Err(closeErr).Str("port", path).Msg("zapdisplay: error closing probe port")
		}
	}()

	if err := sess.claim(ctx); err != nil {
		log.Trace().Err(err).Str("port", path).Msg("zapdisplay: handshake failed")
		return false
	}
	return true
}

func (r *Reader) dial(path string) (*session, error) {
	port, err := r.portFactory(path, &serial.Mode{
		BaudRate: baudRate,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		return nil, fmt.Errorf("open serial port %s: %w", path, err)
	}
	if err := port.SetReadTimeout(readTimeout); err != nil {
		if closeErr := port.Close(); closeErr != nil {
			log.Trace().Err(closeErr).Msg("zapdisplay: error closing port after timeout failure")
		}
		return nil, fmt.Errorf("set read timeout on %s: %w", path, err)
	}
	return newSession(port), nil
}

// Open claims a display and starts the render worker.
func (r *Reader) Open(
	device config.ReadersConnect, //nolint:gocritic // hugeParam: fixed by the Reader interface
	_ chan<- readers.Scan,
	opts readers.OpenOpts,
) error {
	if !readers.MatchesDriverID(r.IDs(), device.Driver) {
		return fmt.Errorf("wrong driver for zapdisplay reader: %s", device.Driver)
	}

	logFailure := func(err error, msg string) {
		if opts.Probing {
			log.Trace().Err(err).Str("port", device.Path).Msg(msg)
			return
		}
		log.Error().Err(err).Str("port", device.Path).Msg(msg)
	}

	sess, err := r.dial(device.Path)
	if err != nil {
		logFailure(err, "zapdisplay: failed to open display")
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout*3)
	claimErr := sess.claim(ctx)
	cancel()
	if claimErr != nil {
		if closeErr := sess.close(); closeErr != nil {
			log.Trace().Err(closeErr).Msg("zapdisplay: error closing port after failed handshake")
		}
		logFailure(claimErr, "zapdisplay: handshake failed")
		return claimErr
	}

	r.mu.Lock()
	r.path = device.Path
	r.session = sess
	r.info = sess.info
	// A reconnect must not inherit the previous device's cover state: the new
	// device holds nothing.
	r.applied = sceneIdentity{}
	r.cachedKey = ""
	r.cachedID = ""
	r.cached = encodedCover{}
	r.recentSent = false
	// Always a fresh context so re-opening after Close works.
	r.workerCtx, r.workerCancel = context.WithCancel(context.Background())
	r.mu.Unlock()

	r.connected.Store(true)

	// Before the first frame, so a rotated panel never shows one upside down
	// and then flips.
	r.applyRotation(r.workerCtx, sess)

	if err := r.renderIdle(r.workerCtx, sess); err != nil {
		var protoErr *protocolError
		if !errors.As(err, &protoErr) {
			// The link is already gone. Nothing would notice until the next game,
			// so say so now and let the service try again.
			logFailure(err, "zapdisplay: display stopped answering while connecting")
			if closeErr := r.Close(); closeErr != nil {
				log.Trace().Err(closeErr).Msg("zapdisplay: error closing port after failed connect")
			}
			return err
		}
		log.Warn().Err(err).Msg("zapdisplay: failed to render idle scene")
	}

	r.wg.Add(1)
	go r.worker()

	log.Info().Str("port", device.Path).Str("info", sess.info).Msg("zapdisplay display connected")
	return nil
}

// applyRotation turns the panel to match the configured rotation.
//
// A rotation this panel cannot do is reported and ignored rather than failing
// the connect: a display that is the wrong way up is still a working display,
// and refusing to come up at all would be a worse answer to a config typo.
func (r *Reader) applyRotation(ctx context.Context, sess *session) {
	degrees := r.cfg.DriverRotation(driverID)
	if degrees != config.RotationNone && degrees != config.RotationHalf {
		log.Warn().
			Int("rotation", degrees).
			Msg("zapdisplay: display supports 0 and 180 only, leaving it unrotated")
		degrees = config.RotationNone
	}

	// Zero is sent rather than skipped: the device keeps its rotation across
	// power cycles, so a panel may still be holding one the user has since
	// turned off.
	if err := sess.setRotation(ctx, degrees); err != nil {
		log.Warn().Err(err).Int("rotation", degrees).Msg("zapdisplay: could not set display rotation")
	}
}

// Close stops the worker and releases the port. It is safe to call on a reader
// that was never opened, and safe to call twice.
func (r *Reader) Close() error {
	r.connected.Store(false)

	r.mu.Lock()
	cancel := r.workerCancel
	r.workerCancel = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// Wait outside the lock: the worker takes it while rendering.
	r.wg.Wait()

	r.mu.Lock()
	sess := r.session
	r.session = nil
	path := r.path
	r.mu.Unlock()

	if sess != nil {
		if err := sess.close(); err != nil {
			log.Debug().Err(err).Str("port", path).Msg("zapdisplay: error closing port")
		}
		log.Info().Str("port", path).Msg("zapdisplay display disconnected")
	}
	return nil
}

// OnMediaChange records the new state and wakes the worker.
//
// This runs on the media publish path while state locks are held, so it must
// not touch the serial port: a full cover upload takes on the order of a
// second and would stall every other media consumer.
func (r *Reader) OnMediaChange(media *models.ActiveMedia) error {
	if !r.connected.Load() {
		return errors.New("display is not connected")
	}

	r.mu.Lock()
	r.desired = media
	r.mu.Unlock()

	r.wakeWorker()
	return nil
}

func (r *Reader) wakeWorker() {
	select {
	case r.wake <- struct{}{}:
	default:
		// A wake is already pending and the worker re-reads desired, so the
		// newest state is what gets rendered either way.
	}
}

func (r *Reader) worker() {
	defer r.wg.Done()

	r.mu.RLock()
	ctx := r.workerCtx
	r.mu.RUnlock()

	ticker := r.clock.NewTicker(refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
			r.guard("apply", func() {
				r.applyDesired(ctx)
				r.sendRecentCovers(ctx)
			})
		case n := <-r.notices:
			r.guard("notice", func() { r.sendNotice(ctx, n) })
		case <-ticker.Chan():
			r.guard("refresh", func() { r.refreshScene(ctx) })
		}
	}
}

// guard runs one render step with panic recovery.
//
// The render path decodes PNG, JPEG and WebP from files Core scraped, which is
// the one input here that a malformed file could crash. Without this a bad
// cover would take the whole daemon down rather than one display.
//
// The link is dropped rather than retried: a panic part way through a scene
// leaves the device stream desynced, with a command possibly written and its
// response never read. The service prunes a disconnected reader and reconnects,
// which resynchronises through a fresh handshake.
func (r *Reader) guard(step string, run func()) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		log.Error().
			Str("step", step).
			Str("port", r.Path()).
			Interface("panic", recovered).
			Bytes("stack", debug.Stack()).
			Msg("zapdisplay: render panicked, dropping the link")
		r.connected.Store(false)
	}()
	run()
}

// applyDesired renders whatever media is currently wanted.
func (r *Reader) applyDesired(ctx context.Context) {
	r.mu.RLock()
	media := r.desired
	sess := r.session
	applied := r.applied
	wanted := identifyScene(media, r.artworkGen)
	r.mu.RUnlock()

	if sess == nil || wanted == applied {
		return
	}

	var err error
	switch media {
	case nil:
		err = r.renderIdle(ctx, sess)
	default:
		// The launching frame is decided during the render, once enough time
		// has actually passed to be worth acknowledging, rather than guessed
		// at up front.
		err = r.renderPlaying(ctx, sess, media, r.clock.Now())
	}
	if err != nil {
		r.handleRenderError(err)
		return
	}

	r.mu.Lock()
	r.applied = wanted
	r.mu.Unlock()
}

// refreshScene re-sends the current scene without re-uploading artwork, so the
// firmware's image-retention offset advances during long sessions.
func (r *Reader) refreshScene(ctx context.Context) {
	r.mu.RLock()
	sess := r.session
	applied := r.applied
	r.mu.RUnlock()

	if sess == nil || applied.media == "" {
		return
	}
	if _, err := sess.command(ctx, "SHOW", commandTimeout, "OK"); err != nil {
		r.handleRenderError(err)
	}
}

// handleRenderError decides whether a failure means the device has gone away.
// A protocol-level ERR is the device answering, so the link is fine; anything
// else is treated as a disconnect and lets the service prune the reader.
func (r *Reader) handleRenderError(err error) {
	var protoErr *protocolError
	if errors.As(err, &protoErr) {
		log.Warn().Err(err).Msg("zapdisplay: device rejected a command")
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	log.Warn().Err(err).Msg("zapdisplay: display link failed, marking disconnected")
	r.connected.Store(false)
}

func (*Reader) renderIdle(ctx context.Context, sess *session) error {
	if _, err := sess.command(ctx, "CLEAR", commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "SCENE idle", commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "STATUS Ready", commandTimeout, "OK"); err != nil {
		return err
	}
	// The device knows nothing about the time of day, so give it one. It has no
	// RTC and forgets this on reset, which is why it is re-sent whenever the
	// scene is rebuilt rather than only at connect.
	sess.pushClock(ctx)
	_, err := sess.command(ctx, "SHOW", commandTimeout, "OK")
	return err
}

// renderLaunching puts something on screen while the cover is still being
// fetched, scaled and pushed. That takes seconds on a fresh title, and a panel
// that sits on the previous game for the whole of it looks broken.
func (*Reader) renderLaunching(ctx context.Context, sess *session, media *models.ActiveMedia) error {
	if _, err := sess.command(ctx, "CLEAR", commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "SCENE launching", commandTimeout, "OK"); err != nil {
		return err
	}
	title := displayField(media.Name, maxTitleLen, "Untitled")
	if _, err := sess.command(ctx, "TITLE "+title, commandTimeout, "OK"); err != nil {
		return err
	}
	system := displayField(systemLabel(media), maxSystemLen, "Unknown system")
	if _, err := sess.command(ctx, "SYSTEM "+system, commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "STATUS Starting", commandTimeout, "OK"); err != nil {
		return err
	}
	_, err := sess.command(ctx, "SHOW", commandTimeout, "OK")
	return err
}

// playingStatus reports what the launcher is actually doing. A display
// insisting "Playing" over a paused game is simply wrong, and it is the kind of
// wrong a glanceable panel gets blamed for.
func playingStatus(media *models.ActiveMedia, hasCover bool) string {
	switch media.PlaybackState {
	case models.MediaPlaybackStatePaused:
		return "Paused"
	case models.MediaPlaybackStateStopped:
		return "Stopped"
	case models.MediaPlaybackStatePlaying:
	}
	if !hasCover {
		return "Playing - no cover"
	}
	return "Playing"
}

func (r *Reader) renderPlaying(
	ctx context.Context, sess *session, media *models.ActiveMedia, started time.Time,
) error {
	if _, err := sess.command(ctx, "CLEAR", commandTimeout, "OK"); err != nil {
		return err
	}

	hasCover := r.applyCover(ctx, sess, media, started)

	title := displayField(media.Name, maxTitleLen, "Untitled")
	system := displayField(systemLabel(media), maxSystemLen, "Unknown system")
	status := playingStatus(media, hasCover)

	if _, err := sess.command(ctx, "SCENE playing", commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "TITLE "+title, commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "SYSTEM "+system, commandTimeout, "OK"); err != nil {
		return err
	}
	if _, err := sess.command(ctx, "STATUS "+status, commandTimeout, "OK"); err != nil {
		return err
	}
	if err := r.sendDetails(ctx, sess, media); err != nil {
		return err
	}
	if err := r.sendPlayStats(ctx, sess, media); err != nil {
		return err
	}
	// Core knows when the session began, so the device is told once and counts
	// on from there. Sending a duration every minute would be the only reason
	// left to talk to it during a long session.
	if sess.features["clock"] && !media.Started.IsZero() {
		elapsed := int(time.Since(media.Started).Seconds())
		if elapsed >= 0 {
			text := fmt.Sprintf("ELAPSED %d", elapsed)
			if _, err := sess.command(ctx, text, commandTimeout, "OK"); err != nil {
				return err
			}
		}
	}
	_, err := sess.command(ctx, "SHOW", commandTimeout, "OK")
	return err
}

// sendDetails adds the catalogue rows the device shows in its details layout. A
// game with nothing known about it is shown without them.
func (r *Reader) sendDetails(ctx context.Context, sess *session, media *models.ActiveMedia) error {
	r.mu.RLock()
	source := r.artwork
	r.mu.RUnlock()
	if source == nil || !sess.features["meta"] {
		return nil
	}

	details, err := source.Details(ctx, media.SystemID, media.Path)
	if err != nil {
		log.Debug().Err(err).Str("media", media.Name).Msg("zapdisplay: could not resolve details")
		return nil
	}
	for _, field := range []struct {
		command string
		value   string
		maxLen  int
	}{
		{command: "YEAR", value: details.Year, maxLen: maxYearLen},
		{command: "DEVELOPER", value: details.Developer, maxLen: maxDeveloperLen},
		{command: "GENRE", value: details.Genre, maxLen: maxGenreLen},
		{command: "PLAYERS", value: details.Players, maxLen: maxPlayersLen},
	} {
		text := displayField(field.value, field.maxLen, "")
		if text == "" {
			continue
		}
		if _, err := sess.command(ctx, field.command+" "+text, commandTimeout, "OK"); err != nil {
			return err
		}
	}
	return nil
}

// sendPlayStats adds the player's own numbers, which the device keeps score with.
func (r *Reader) sendPlayStats(ctx context.Context, sess *session, media *models.ActiveMedia) error {
	r.mu.RLock()
	source := r.artwork
	r.mu.RUnlock()
	if source == nil || !sess.features["stats"] {
		return nil
	}

	stats, err := source.PlayStats(ctx, media.SystemID, media.Path, media.Started)
	if err != nil {
		log.Debug().Err(err).Str("media", media.Name).Msg("zapdisplay: could not resolve play stats")
		return nil
	}
	commands := make([]string, 0, 3)
	if player := displayField(stats.Player, maxPlayerLen, ""); player != "" {
		commands = append(commands, "PLAYER "+player)
	}
	if stats.PlayCount > 0 {
		commands = append(commands, fmt.Sprintf("PLAYED %d", stats.PlayCount))
	}
	if stats.Today != nil {
		commands = append(commands, fmt.Sprintf("TODAY %d", int(stats.Today.Seconds())))
	}
	for _, text := range commands {
		if _, err := sess.command(ctx, text, commandTimeout, "OK"); err != nil {
			return err
		}
	}
	return nil
}

// sendRecentCovers gives a newly connected device the covers of what was played
// last. It adds every cover it shows after that by itself, so this runs once per
// connection, while nothing is playing. A game starting takes over between two
// covers, and the whole set is sent again when it ends: the device recognizes
// the ones it has and puts them back in order.
func (r *Reader) sendRecentCovers(ctx context.Context) {
	r.mu.RLock()
	source := r.artwork
	sess := r.session
	r.mu.RUnlock()
	if source == nil || sess == nil || r.recentSent || !r.connected.Load() || !r.wantsIdle() {
		return
	}
	if !sess.features["recent"] {
		r.recentSent = true
		return
	}

	// Some of what was played has no artwork, so look further back than the
	// device has room for.
	played, err := source.RecentMedia(ctx, maxRecentCovers*2)
	if err != nil {
		log.Debug().Err(err).Msg("zapdisplay: could not resolve recent media")
	}
	type recentCover struct {
		id      string
		encoded encodedCover
	}
	covers := make([]recentCover, 0, maxRecentCovers)
	for _, media := range played {
		if len(covers) == maxRecentCovers {
			break
		}
		if !r.wantsIdle() || ctx.Err() != nil {
			return
		}
		art, artErr := source.Artwork(ctx, media.SystemID, media.Path, artworkMaxSize)
		if artErr != nil {
			continue
		}
		encoded, encodeErr := encodeRecentCover(art.Data, art.ContentType, sess.wantsJPEG())
		if encodeErr != nil {
			log.Debug().Err(encodeErr).Str("path", media.Path).Msg("zapdisplay: could not encode recent cover")
			continue
		}
		covers = append(covers, recentCover{id: coverAssetID(media.SystemID, media.Path, art.Data), encoded: encoded})
	}

	// Oldest first, because the device treats the last one it gets as the newest.
	for i := len(covers) - 1; i >= 0; i-- {
		if !r.wantsIdle() {
			return
		}
		cover := covers[i]
		if err := sess.uploadCover(ctx, cover.id, cover.encoded); err != nil {
			r.handleRenderError(err)
			return
		}
		if err := sess.addRecentCover(ctx, cover.id, cover.encoded.width, cover.encoded.height); err != nil {
			r.handleRenderError(err)
			return
		}
	}
	r.recentSent = true
	if len(covers) == 0 {
		return
	}
	if _, err := sess.command(ctx, "SHOW", commandTimeout, "OK"); err != nil {
		r.handleRenderError(err)
	}
}

// wantsIdle reports whether nothing is meant to be playing.
func (r *Reader) wantsIdle() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.desired == nil
}

// ShowNotice implements readers.NoticeConsumer. The message is handed to the
// worker, which owns the port, and dropped if too many are waiting already.
func (r *Reader) ShowNotice(text string, duration time.Duration) {
	select {
	case r.notices <- notice{text: text, duration: duration}:
	default:
		log.Debug().Msg("zapdisplay: too many notices waiting, dropping one")
	}
}

func (r *Reader) sendNotice(ctx context.Context, n notice) {
	r.mu.RLock()
	sess := r.session
	r.mu.RUnlock()

	text := displayField(n.text, maxNoticeLen, "")
	if sess == nil || !sess.features["toast"] || text == "" {
		return
	}
	seconds := max(1, int(n.duration.Seconds()))
	if _, err := sess.command(ctx, fmt.Sprintf("TOAST %d %s", seconds, text), commandTimeout, "OK"); err != nil {
		r.handleRenderError(err)
	}
}

// applyCover gets the cover onto the device and selects it, reporting whether
// the playing scene will have artwork. A missing or unreadable cover is an
// ordinary outcome: the scene still renders, just without one.
func (r *Reader) applyCover(
	ctx context.Context, sess *session, media *models.ActiveMedia, started time.Time,
) bool {
	key := mediaKey(media)

	r.mu.RLock()
	source := r.artwork
	cachedKey := r.cachedKey
	assetID := r.cachedID
	cover := r.cached
	r.mu.RUnlock()

	if cachedKey != key || assetID == "" {
		if source == nil {
			return false
		}
		art, err := source.Artwork(ctx, media.SystemID, media.Path, artworkMaxSize)
		if err != nil {
			if !errors.Is(err, readers.ErrNoArtwork) {
				log.Debug().Err(err).Str("media", media.Name).Msg("zapdisplay: could not resolve cover")
			}
			return false
		}
		cover, err = encodeCover(art.Data, art.ContentType, sess.wantsJPEG())
		if err != nil {
			log.Debug().Err(err).Str("media", media.Name).Msg("zapdisplay: could not encode cover")
			return false
		}
		assetID = coverAssetID(media.SystemID, media.Path, art.Data)

		// Resolving artwork is the variable part of a media change: a database
		// miss or a large image decode is what makes one slow. Once that has
		// already cost more than launchingDelay, put a frame up before the
		// upload so the display is not left on the previous game.
		if r.clock.Since(started) >= launchingDelay {
			if launchErr := r.renderLaunching(ctx, sess, media); launchErr != nil {
				// Not fatal: the playing frame below is the one that matters.
				log.Debug().Err(launchErr).Msg("zapdisplay: could not show launching frame")
			}
		}

		if err := sess.uploadCover(ctx, assetID, cover); err != nil {
			log.Debug().Err(err).Msg("zapdisplay: cover upload failed")
			return false
		}
		r.mu.Lock()
		r.cachedKey = key
		r.cachedID = assetID
		r.cached = cover
		r.mu.Unlock()
	}

	err := sess.useCover(ctx, assetID, cover.width, cover.height)
	if err == nil {
		return true
	}
	if !isAssetMissing(err) {
		log.Debug().Err(err).Msg("zapdisplay: could not select cover")
		return false
	}

	// The device lost the asset, which normally means it rebooted. Send it once
	// more before giving up on artwork for this scene.
	if err := sess.uploadCover(ctx, assetID, cover); err != nil {
		log.Debug().Err(err).Msg("zapdisplay: cover re-upload failed")
		return false
	}
	if err := sess.useCover(ctx, assetID, cover.width, cover.height); err != nil {
		log.Debug().Err(err).Msg("zapdisplay: could not select cover after re-upload")
		return false
	}
	return true
}

// sceneIdentity is everything that calls for the scene to be drawn again when it
// changes. The zero value is the idle screen.
type sceneIdentity struct {
	media string
	// started tells a game apart from the same game played again.
	started int64
	// artworkGen counts the artwork sources the reader has been given.
	artworkGen int
}

func identifyScene(media *models.ActiveMedia, artworkGen int) sceneIdentity {
	if media == nil {
		return sceneIdentity{}
	}
	return sceneIdentity{media: mediaKey(media), started: media.Started.UnixNano(), artworkGen: artworkGen}
}

// mediaKey identifies a media item, whichever time it is being played. Empty means
// none.
func mediaKey(media *models.ActiveMedia) string {
	if media == nil {
		return ""
	}
	return media.SystemID + "\x00" + media.Path
}

func systemLabel(media *models.ActiveMedia) string {
	if media.SystemName != "" {
		return media.SystemName
	}
	return media.SystemID
}

// newASCIIFolder folds accents down to their base letters so titles such as
// "Pokémon" render as "Pokemon" rather than losing characters: the device's
// bundled font only covers printable ASCII.
//
// A fresh chain per call is deliberate. transform.Chain carries internal
// buffers and is not safe to share, and this runs a handful of times per media
// change.
func newASCIIFolder() transform.Transformer {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
}

// displayField prepares text for a protocol field: folded to ASCII, stripped of
// anything the device cannot render, and truncated to the device's buffer.
func displayField(value string, maxLen int, fallback string) string {
	folded, _, err := transform.String(newASCIIFolder(), value)
	if err != nil {
		folded = value
	}

	var b strings.Builder
	for _, r := range folded {
		switch {
		case r >= ' ' && r <= '~':
			_, _ = b.WriteRune(r)
		case unicode.IsSpace(r):
			_ = b.WriteByte(' ')
		default:
			// Unrenderable. Dropping is better than a run of '?' glyphs.
		}
	}

	out := strings.Join(strings.Fields(b.String()), " ")
	if out == "" {
		return fallback
	}
	if len(out) > maxLen {
		out = strings.TrimSpace(out[:maxLen])
	}
	return out
}

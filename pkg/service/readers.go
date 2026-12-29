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

package service

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

// ErrNoStagedToken is returned when a confirm request is received but no
// token is currently staged by the launch guard.
var ErrNoStagedToken = errors.New("no staged token to confirm")

type toConnectDevice struct {
	connectionString string
	device           config.ReadersConnect
}

// manualReaders holds the readers connectReaders opened from a
// readers.connect entry, keyed by the entry's path, so that removing or
// disabling the entry closes the reader instead of leaving it holding the
// device until Core restarts.
type manualReaders map[string]readers.Reader

const maxPendingHoldRemovals = 32

type holdTokenKey struct {
	uid      string
	text     string
	pathRoot string
}

type pendingRemovalHook struct {
	cancel     context.CancelFunc
	token      tokens.Token
	generation uint64
}

type removalHookResult struct {
	err        error
	token      tokens.Token
	generation uint64
}

func newHoldTokenKey(token *tokens.Token) holdTokenKey {
	return holdTokenKey{
		uid:      token.UID,
		text:     token.Text,
		pathRoot: token.PathRoot,
	}
}

func recordPendingHoldRemoval(pending map[holdTokenKey]tokens.Token, token *tokens.Token) {
	if len(pending) >= maxPendingHoldRemovals {
		for key := range pending {
			delete(pending, key)
			break
		}
	}
	pending[newHoldTokenKey(token)] = *token
}

// hookHasDelayCommand reports whether a hook script can wait. An include can
// hold a delay, and reading its file here would put disk reads on the reader
// loop, so any include counts.
func hookHasDelayCommand(scriptText string) bool {
	parser := gozapscript.NewParser(scriptText)
	script, err := parser.ParseScript()
	if err != nil {
		return false
	}
	for _, cmd := range script.Cmds {
		if cmd.Name == gozapscript.ZapScriptCmdDelay || cmd.Name == gozapscript.ZapScriptCmdInclude {
			return true
		}
	}
	return false
}

func startDelayedRemovalHook(
	ctx context.Context,
	svc *ServiceContext,
	script string,
	token *tokens.Token,
	generation uint64,
	results chan<- removalHookResult,
) *pendingRemovalHook {
	tokenCopy := *token
	cancelReady := make(chan context.CancelFunc, 1)
	go func() {
		hookCtx, hookCancel := context.WithCancel(ctx)
		defer hookCancel()
		cancelReady <- hookCancel

		err := runHookWithContext(hookCtx, svc, "on_remove", script, nil, nil)
		select {
		case results <- removalHookResult{
			err:        err,
			token:      tokenCopy,
			generation: generation,
		}:
		case <-ctx.Done():
		}
	}()

	return &pendingRemovalHook{
		cancel:     <-cancelReady,
		token:      tokenCopy,
		generation: generation,
	}
}

// readerTracksOnly reports whether readerID is connected in track scan mode.
func readerTracksOnly(svc *ServiceContext, readerID string) bool {
	return methods.ReaderTracksOnly(svc.Config, svc.State, readerID)
}

// handleTrackedScan records a scan or removal from a track reader. The card
// resting on the reader is kept in state, which reports it through
// readers.tokens and the tokens and readers methods. A next-card write still
// reaches a card placed on it, and a card written in place is recorded with
// its new contents, so a cartridge can be programmed in its slot.
func handleTrackedScan(
	svc *ServiceContext,
	proc *scanPreprocessor,
	readerID string,
	scan *tokens.Token,
	readerError bool,
	writtenTagRemoved bool,
	player audio.Player,
) {
	if writtenTagRemoved {
		svc.State.MarkWrittenTagRemoved(readerID)
		svc.State.ReleaseReaderToken(readerID, time.Now(), false)
		proc.Forget(readerID)
		return
	}
	if scan != nil && svc.State.ReaderWriteActive(readerID) {
		log.Info().Str("readerID", readerID).Msg("suppressing token scan during reader write")
		return
	}
	if processScan(svc.State, proc, readerID, scan, readerError) != scanNewToken {
		return
	}
	log.Info().Str("readerID", readerID).Str("uid", scan.UID).Msg("card placed on track reader")
	if err := zapscript.ValidateScriptLength(scan.Text); err != nil {
		// Still on the reader, so still reported; anything that runs it
		// later is bounded again then.
		log.Warn().Err(err).Str("readerID", readerID).Msg("tracked card script exceeds maximum length")
	}
	svc.State.SetWroteTokenForReader(readerID, nil)
	handlePendingWrite(svc, scan, player)
}

// connectedReaderIDs lists the IDs of the readers currently in state.
func connectedReaderIDs(st *state.State) []string {
	rs := st.ListReaders()
	ids := make([]string, 0, len(rs))
	for _, r := range rs {
		if r != nil {
			ids = append(ids, r.ReaderID())
		}
	}
	return ids
}

// readerSnapshots collects reader IDs taken on one goroutine for the reader
// manager to apply later. Snapshots taken before the manager reads them are
// merged, and ready signals that one is waiting.
type readerSnapshots struct {
	ready chan struct{}
	ids   map[string]struct{}
	mu    syncutil.Mutex
}

func newReaderSnapshots() *readerSnapshots {
	return &readerSnapshots{ready: make(chan struct{}, 1), ids: make(map[string]struct{})}
}

func (s *readerSnapshots) add(ids []string) {
	s.mu.Lock()
	for _, id := range ids {
		s.ids[id] = struct{}{}
	}
	s.mu.Unlock()
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

// take returns and clears the IDs collected since the last take.
func (s *readerSnapshots) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.ids))
	for id := range s.ids {
		ids = append(ids, id)
	}
	clear(s.ids)
	return ids
}

// isPathConnected checks if any connected reader is using the given path.
func isPathConnected(rs []readers.Reader, path string) bool {
	for _, r := range rs {
		if r != nil && r.Path() == path {
			return true
		}
	}
	return false
}

func connectReaders(
	pl platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	iq chan<- readers.Scan,
	autoDetector *AutoDetector,
	opened manualReaders,
) error {
	closeRemovedManualReaders(cfg, st, iq, opened)
	closeDisabledDriverReaders(cfg, st, iq, opened)

	rs := st.ListReaders()
	var toConnect []toConnectDevice
	toConnectStrs := func() []string {
		tc := make([]string, 0, len(toConnect))
		for _, device := range toConnect {
			tc = append(tc, device.connectionString)
		}
		return tc
	}

	for _, device := range cfg.Readers().Connect {
		if !device.IsEnabled() {
			log.Debug().Msgf("config device disabled, skipping: %s", device.ConnectionString())
			continue
		}
		if !isPathConnected(rs, device.Path) &&
			!helpers.Contains(toConnectStrs(), device.ConnectionString()) {
			log.Debug().Msgf("config device not connected, adding: %s", device.ConnectionString())
			toConnect = append(toConnect, toConnectDevice{
				connectionString: device.ConnectionString(),
				device:           device,
			})
		}
	}

	// Detect duplicate device paths in config
	pathSeen := make(map[string]string) // path -> connection string
	validToConnect := make([]toConnectDevice, 0, len(toConnect))

	for _, device := range toConnect {
		if firstConn, exists := pathSeen[device.device.Path]; exists {
			log.Warn().Msgf(
				"device path %s configured for multiple readers (%s and %s) - ignoring %s",
				device.device.Path, firstConn, device.connectionString, device.connectionString,
			)
			st.SetReaderConnectError(device.connectionString, "path already used by "+firstConn)
			continue
		}
		pathSeen[device.device.Path] = device.connectionString
		validToConnect = append(validToConnect, device)
	}

	// user defined readers
	for _, device := range validToConnect {
		if isPathConnected(st.ListReaders(), device.device.Path) {
			continue
		}
		rt := readers.NormalizeDriverID(device.device.Driver)
		// SupportedReaders creates new instances; close every reader we don't keep.
		connected := false
		// Why the entry did not open, kept for the readers API. It stays
		// "driver not available" unless a matching driver is found.
		failure := "driver not available"
		for _, r := range pl.SupportedReaders(cfg) {
			if connected {
				if closeErr := r.Close(); closeErr != nil {
					log.Debug().Err(closeErr).Msg("error closing unused reader")
				}
				continue
			}

			metadata := r.Metadata()
			driver := config.DriverInfo{
				ID:                metadata.ID,
				DefaultEnabled:    metadata.DefaultEnabled,
				DefaultAutoDetect: metadata.DefaultAutoDetect,
			}

			// Normalize IDs for comparison
			ids := r.IDs()
			normalizedIDs := make([]string, len(ids))
			for i, id := range ids {
				normalizedIDs[i] = readers.NormalizeDriverID(id)
			}
			if !helpers.Contains(normalizedIDs, rt) {
				if closeErr := r.Close(); closeErr != nil {
					log.Debug().Err(closeErr).Msg("error closing unused reader")
				}
				continue
			}

			if !cfg.IsReaderEnabled(driver, config.ReaderEnableContextManualConnect) {
				failure = "driver disabled"
				if closeErr := r.Close(); closeErr != nil {
					log.Debug().Err(closeErr).Msg("error closing unused reader")
				}
				continue
			}

			log.Debug().Msgf("connecting to reader: %s", device.connectionString)
			err := r.Open(device.device, iq, readers.OpenOpts{})
			if err != nil {
				log.Warn().Msgf("error opening reader: %s", err)
				failure = err.Error()
				if closeErr := r.Close(); closeErr != nil {
					log.Debug().Err(closeErr).Msg("error closing reader after failed open")
				}
				continue
			}
			st.SetReader(r)
			if opened != nil {
				opened[device.device.Path] = r
			}
			log.Info().Msgf("opened reader: %s", device.connectionString)
			connected = true
		}
		if connected {
			failure = ""
		}
		st.SetReaderConnectError(device.connectionString, failure)
	}

	// auto-detect readers
	if cfg.AutoDetect() && autoDetector != nil && autoDetector.Due() {
		if err := autoDetector.DetectReaders(pl, cfg, st, iq); err != nil {
			return fmt.Errorf("auto-detect failed: %w", err)
		}
	}

	return nil
}

// closeRemovedManualReaders closes each reader in opened whose readers.connect
// entry is gone or disabled, and reports it on iq as a reader error, the
// signal an unplugged reader sends, so the scan state kept for it is reset
// the same way. Readers that are no longer registered, because they were
// pruned or replaced, are forgotten without being touched.
func closeRemovedManualReaders(
	cfg *config.Instance,
	st *state.State,
	iq chan<- readers.Scan,
	opened manualReaders,
) {
	if len(opened) == 0 {
		return
	}
	wanted := make(map[string]struct{})
	for _, device := range cfg.Readers().Connect {
		if device.IsEnabled() {
			wanted[device.Path] = struct{}{}
		}
	}
	for path, r := range opened {
		readerID := r.ReaderID()
		if current, ok := st.GetReader(readerID); !ok || current != r {
			delete(opened, path)
			continue
		}
		if _, ok := wanted[path]; ok {
			continue
		}
		log.Info().
			Str("readerID", readerID).
			Str("path", path).
			Msg("closing reader removed from readers.connect")
		st.RemoveReader(readerID)
		delete(opened, path)
		select {
		case iq <- readers.Scan{Source: tokens.SourceReader, ReaderID: readerID, ReaderError: true}:
		case <-st.GetContext().Done():
		}
	}
}

// closeDisabledDriverReaders closes every connected reader whose driver is
// now turned off in readers.drivers, however it was connected, and reports it
// on iq the way closeRemovedManualReaders does.
func closeDisabledDriverReaders(
	cfg *config.Instance,
	st *state.State,
	iq chan<- readers.Scan,
	opened manualReaders,
) {
	for _, r := range st.ListReaders() {
		if r == nil {
			continue
		}
		driverID := r.Metadata().ID
		if driverID == "" {
			continue
		}
		if cfg.IsReaderEnabled(config.DriverInfo{ID: driverID}, config.ReaderEnableContextManualConnect) {
			continue
		}
		readerID := r.ReaderID()
		log.Info().
			Str("readerID", readerID).
			Str("driver", driverID).
			Msg("closing reader of disabled driver")
		st.RemoveReader(readerID)
		for path, openedReader := range opened {
			if openedReader == r {
				delete(opened, path)
			}
		}
		select {
		case iq <- readers.Scan{Source: tokens.SourceReader, ReaderID: readerID, ReaderError: true}:
		case <-st.GetContext().Done():
		}
	}
}

// resolveAutoDetector keeps the detector in step with readers.auto_detect,
// which the API can change at any time.
//
// The detector used to be built once, before the loop started, and only if
// auto-detect happened to be on then. Turning the setting off still took effect
// immediately, but turning it on did nothing until Core was restarted — so a
// user who found the toggle in the app saw it do nothing at all. Dropping the
// detector when the setting goes off also means re-enabling starts from clean
// connected and failed state rather than from whatever the last run left.
func resolveAutoDetector(
	cfg *config.Instance,
	current *AutoDetector,
	clock clockwork.Clock,
) *AutoDetector {
	switch enabled := cfg.AutoDetect(); {
	case enabled && current == nil:
		log.Info().Msg("reader auto-detect enabled")
		return NewAutoDetector(clock)
	case !enabled && current != nil:
		log.Info().Msg("reader auto-detect disabled")
		return nil
	default:
		return current
	}
}

func cancelTimedExit(exitTimer clockwork.Timer, exitGeneration *atomic.Uint64) bool {
	exitGeneration.Add(1)
	return exitTimer != nil && exitTimer.Stop()
}

func timedExit(
	svc *ServiceContext,
	clock clockwork.Clock,
	exitTimer clockwork.Timer,
	exitGeneration *atomic.Uint64,
	owner *tokens.Token,
	ownerGeneration uint64,
) clockwork.Timer {
	// Every path that does not arm a timer returns nil rather than the timer
	// it was handed: that one was just cancelled, and a caller keeping it
	// would go on believing an exit was pending for the rest of the session.
	if cancelTimedExit(exitTimer, exitGeneration) {
		log.Debug().Msg("cancelling previous exit timer")
	}

	if !holdModeForToken(svc, owner) {
		log.Debug().Msg("hold mode not enabled, skipping exit timer")
		return nil
	}

	if owner.Source != tokens.SourceReader {
		log.Debug().Str("source", owner.Source).Msg("skipping exit timer for non-reader source")
		return nil
	}

	// Only hardware readers that report removal can own hold-mode media.
	r, ok := svc.State.GetReader(owner.ReaderID)
	if !ok {
		log.Debug().Str("readerID", owner.ReaderID).Msg("reader not found in state, skipping exit timer")
		return nil
	}
	if !readers.HasCapability(r, readers.CapabilityRemovable) {
		log.Debug().Str("readerID", owner.ReaderID).Msg("reader lacks removable capability, skipping exit timer")
		return nil
	}

	ownerCopy := *owner
	timerLen := time.Duration(float64(svc.Config.ReadersScan().ExitDelay) * float64(time.Second))
	log.Debug().Msgf("exit timer set to: %s seconds", timerLen)
	exitTimer = clock.NewTimer(timerLen)
	timer := exitTimer
	generation := exitGeneration.Add(1)

	// Shutdown closes the queues this sends on once the background group is
	// done, so the send must be finished by then.
	if svc.BackgroundWG != nil {
		svc.BackgroundWG.Add(1)
	}
	go func() {
		if svc.BackgroundWG != nil {
			defer svc.BackgroundWG.Done()
		}
		select {
		case <-timer.Chan():
		case <-svc.State.GetContext().Done():
			return
		}

		if exitGeneration.Load() != generation {
			log.Debug().Msg("stale exit timer expired, cancelling exit")
			return
		}
		if !holdModeForTokenAfterRemoval(svc, &ownerCopy) {
			log.Debug().Msg("exit timer expired, but hold mode disabled")
			return
		}

		softwareToken := svc.State.GetSoftwareToken()
		if !helpers.TokensEqual(&ownerCopy, softwareToken) {
			log.Debug().Msg("hold owner changed, cancelling exit")
			return
		}
		activeCard := svc.State.GetActiveCard()
		if helpers.TokensEqual(&ownerCopy, &activeCard) {
			log.Debug().Msg("hold owner reinserted, cancelling exit")
			return
		}

		activeMedia := svc.State.ActiveMedia()
		if activeMedia == nil {
			log.Debug().Msg("no active media, cancelling exit")
			return
		}
		if svc.Config.IsHoldModeIgnoredSystem(activeMedia.SystemID) {
			log.Debug().Msg("active system ignored in config, cancelling exit")
			return
		}

		if exitGeneration.Load() != generation {
			return
		}
		outgoingGen, hadMedia := svc.State.ActiveMediaReadyGeneration()
		svc.State.RunBeforeExitHook()

		softwareToken = svc.State.GetSoftwareToken()
		if exitGeneration.Load() != generation || !helpers.TokensEqual(&ownerCopy, softwareToken) {
			log.Debug().Msg("hold owner changed during before_exit, cancelling exit")
			return
		}
		// Hook-launched media carries no reader ID, so it never moves the hold
		// owner checked above. Without this the exit would stop it.
		if svc.State.ActiveMediaReplacedSince(outgoingGen, hadMedia) {
			log.Info().Msg("before_exit replaced the outgoing media, cancelling exit")
			return
		}

		log.Info().Msg("exiting media")
		if !stopMediaForExit(svc) {
			// The media is still running, so do not tell the rest of the
			// service it ended; active media stays as it is.
			return
		}

		if svc.PlaylistQueue != nil {
			select {
			case svc.PlaylistQueue <- nil:
			case <-svc.State.GetContext().Done():
				return
			}
		}
		select {
		case svc.LaunchSoftwareQueue <- softwareTokenUpdate{
			ownerGeneration: ownerGeneration,
			exitGeneration:  generation,
		}:
		case <-svc.State.GetContext().Done():
			return
		}
	}()

	return exitTimer
}

// readerManager is the main service loop to manage active reader hardware
// connections and dispatch token scans from those readers to the token
// input queue.
//
// When a user scans or removes a token with a reader, the reader instance
// forwards it to the "scan queue" which is consumed by this manager.
// The manager will then, if necessary, dispatch the token object to the
// "token input queue" where it may be run.
// This manager also handles the logic of what to do when a token is removed
// from the reader.
func readerManager(
	svc *ServiceContext,
	itq chan<- *tokens.Token,
	scanQueue chan readers.Scan,
	player audio.Player,
	clock clockwork.Clock,
) {
	if clock == nil {
		clock = clockwork.NewRealClock()
	}

	var lastError time.Time

	proc := &scanPreprocessor{prevTokens: make(map[string]*tokens.Token)}
	connectScanSeen := make(map[string]bool)
	// Readers whose resting card was placed in track mode. The card's removal
	// follows the mode it was placed in: a reader can leave state or
	// readers.connect before the removal it reports gets here.
	trackedCards := make(map[string]struct{})
	// Readers already connected when ignore_on_connect is turned on are past
	// their connect scan, so their next scan is a person's and must count.
	// They are read when the setting changes: a reader connecting before the
	// manager gets to the change still has its connect scan ignored.
	connectedAtEnable := newReaderSnapshots()
	svc.Config.OnChange(config.ChangeIgnoreOnConnect, func() {
		connectedAtEnable.add(connectedReaderIDs(svc.State))
	})
	ignoreOnConnectEnabled := connectedAtEnable.ready
	markConnectedReadersSeen := func() {
		for _, id := range connectedAtEnable.take() {
			connectScanSeen[id] = true
		}
	}
	pendingRemovals := make(map[holdTokenKey]tokens.Token)
	removalHookResults := make(chan removalHookResult, 1)
	var exitTimer clockwork.Timer
	var exitGeneration atomic.Uint64
	var ownerGeneration uint64
	var ownerLaunchSeq uint64
	var removalHookGeneration uint64
	var activeRemovalHook *pendingRemovalHook

	scheduleHoldRemoval := func(removedToken *tokens.Token) {
		key := newHoldTokenKey(removedToken)
		recordPendingHoldRemoval(pendingRemovals, removedToken)
		stopLiftedCardRun(svc, clock, removedToken)
		softwareToken := svc.State.GetSoftwareToken()
		if !helpers.TokensEqual(removedToken, softwareToken) {
			log.Debug().Msg("removed token does not own active media, skipping exit timer")
			return
		}
		delete(pendingRemovals, key)
		owner := withHoldOwnerTraits(svc.State, removedToken)
		exitTimer = timedExit(svc, clock, exitTimer, &exitGeneration, &owner, ownerGeneration)
	}

	var stagedToken *tokens.Token
	var guardUI *uievents.Handle
	var guardResults <-chan uievents.Result
	var guardDelay <-chan time.Time
	var guardContextDone <-chan struct{}
	var stagedLaunch *resolvedLaunchConfirmation
	var guardGeneration uint64
	var delayExpired bool

	resetGuardState := func() {
		stagedToken = nil
		guardUI = nil
		guardResults = nil
		guardDelay = nil
		guardContextDone = nil
		stagedLaunch = nil
		delayExpired = false
	}
	completeGuard := func(outcome models.UIOutcome) error {
		var err error
		if guardUI != nil {
			err = guardUI.Complete(outcome)
		}
		if stagedLaunch != nil {
			stagedLaunch.result <- err == nil && outcome == models.UIOutcomeConfirmed
		}
		resetGuardState()
		if err != nil {
			return fmt.Errorf("complete launch guard UI event: %w", err)
		}
		return nil
	}
	cancelGuard := func() {
		if err := completeGuard(models.UIOutcomeCancelled); err != nil {
			log.Debug().Err(err).Msg("launch guard: cancellation lost resolution race")
		}
	}
	applyGuardResult := func(result uievents.Result) error {
		staged := stagedToken
		continuation := stagedLaunch
		resetGuardState()
		if continuation != nil {
			confirmed := result.Resolution.Outcome == models.UIOutcomeConfirmed &&
				svc.State.ActiveMedia() != nil
			if confirmed && staged != nil {
				svc.State.SetActiveCard(*staged)
			}
			continuation.result <- confirmed
			return nil
		}
		if result.Resolution.Outcome != models.UIOutcomeConfirmed {
			log.Info().Str("outcome", string(result.Resolution.Outcome)).
				Msg("launch guard: staged token resolved without launch")
			return nil
		}
		if staged == nil || svc.State.ActiveMedia() == nil {
			log.Info().Msg("launch guard: ignoring confirmation after media stopped")
			return nil
		}
		confirmed := *staged
		svc.State.SetActiveCard(confirmed)
		select {
		case itq <- &confirmed:
			return nil
		case <-svc.State.GetContext().Done():
			return svc.State.GetContext().Err()
		}
	}

	stageToken := func(scan *tokens.Token, continuation *resolvedLaunchConfirmation) {
		cancelGuard()
		stagedToken = scan
		stagedLaunch = continuation
		if continuation != nil {
			guardContextDone = continuation.ctx.Done()
		}
		notifications.TokensStaged(svc.State.Notifications, models.TokenResponse{
			Type: scan.Type, UID: scan.UID, Text: scan.Text, Data: scan.Data, ScanTime: scan.ScanTime,
			Traits: scan.ReaderTraits,
		})
		path, enabled := svc.Config.PendingSoundPath(helpers.DataDir(svc.Platform))
		helpers.PlayConfiguredSound(player, path, enabled, assets.PendingSound, "pending")
		message := scan.Text
		if message == "" {
			message = scan.UID
		}
		if svc.UI == nil {
			log.Error().Msg("launch guard: UI event service unavailable")
		} else {
			timeout := time.Duration(svc.Config.LaunchGuardTimeout() * float32(time.Second))
			handle, openErr := svc.UI.Open(svc.State.GetContext(), &uievents.Request{
				Kind: models.UIEventKindConfirm, Title: "Change game?", TitleKey: models.UIKeyChangeGameTitle,
				Message: message,
				Timeout: timeout, Dismissible: true, SkipHostRenderer: true,
			})
			if openErr != nil {
				log.Error().Err(openErr).Msg("launch guard: failed to open UI event")
			} else {
				guardUI = handle
				guardResults = handle.Results
			}
		}
		if delay := svc.Config.LaunchGuardDelay(); delay > 0 {
			guardDelay = clock.After(time.Duration(delay * float32(time.Second)))
		} else {
			delayExpired = true
		}
	}

	var autoDetector *AutoDetector

	readerTicker := time.NewTicker(1 * time.Second)

	playFail := func() {
		if time.Since(lastError) > 1*time.Second {
			path, enabled := svc.Config.FailSoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.FailSound, "fail")
		}
	}

	// manage reader connections
	if svc.BackgroundWG != nil {
		svc.BackgroundWG.Add(1)
	}
	go func() {
		if svc.BackgroundWG != nil {
			defer svc.BackgroundWG.Done()
		}
		log.Info().Msgf("reader manager started, auto-detect=%v", svc.Config.AutoDetect())
		sleepMonitor := helpers.NewSleepWakeMonitor(5 * time.Second)
		readerConnectAttempts := 0
		opened := manualReaders{}
		lastReaderCount := 0
		// One pass of connection management: wake handling, pruning and
		// connecting. The first pass runs straight away rather than a tick
		// later, so a reader present at startup is open a second sooner.
		managePass := func() {
			// Check for wake from sleep and reconnect all readers if detected
			if sleepMonitor.Check() {
				log.Info().Msg("detected wake from sleep, reconnecting all readers")
				for _, r := range svc.State.ListReaders() {
					if r != nil {
						svc.State.RemoveReader(r.ReaderID())
					}
				}
				lastReaderCount = 0
				if autoDetector != nil {
					autoDetector.Wake()
				}
			}

			if next := resolveAutoDetector(svc.Config, autoDetector, clock); next != autoDetector {
				if next != nil {
					next.hotplug = readerHotplugSource(svc.Platform)
				}
				autoDetector = next
			}

			readerConnectAttempts++
			rs := svc.State.ListReaders()

			if len(rs) != lastReaderCount {
				// A reader that went away may be plugged straight back in.
				if len(rs) < lastReaderCount && autoDetector != nil {
					autoDetector.Wake()
				}
				if len(rs) == 0 {
					log.Info().Msg("all readers disconnected")
				} else {
					log.Info().Msgf("reader count changed: %d connected", len(rs))
				}
				lastReaderCount = len(rs)
			} else if readerConnectAttempts%120 == 1 && countScanCapableReaders(rs) == 0 {
				// Only log if no readers for 2 minutes. Counted by what can
				// produce a scan, not by list length: a display-only reader
				// is connected hardware but leaves the user with no way to
				// scan a token, which is what this is here to point at.
				log.Debug().
					Int("attempts", readerConnectAttempts).
					Int("connected", len(rs)).
					Bool("autoDetect", svc.Config.AutoDetect()).
					Msg("no scan-capable readers connected")
			}

			for _, r := range rs {
				if r != nil && !r.Connected() {
					readerID := r.ReaderID()
					log.Info().
						Str("readerID", readerID).
						Str("path", r.Path()).
						Str("info", r.Info()).
						Msg("pruning disconnected reader")
					svc.State.RemoveReader(readerID)
					if autoDetector != nil {
						autoDetector.ClearPath(r.Path())
						autoDetector.ClearFailedPath(r.Path())
						autoDetector.Wake()
					}
				}
			}

			connectErr := connectReaders(
				svc.Platform, svc.Config, svc.State, scanQueue, autoDetector, opened,
			)
			if connectErr != nil {
				log.Warn().Msgf("error connecting rs: %s", connectErr)
			}
			// Reset monitor after potentially blocking operations to avoid
			// counting USB enumeration/connection time as sleep
			sleepMonitor.Reset()
		}
		if svc.State.GetContext().Err() == nil {
			managePass()
		}
		for {
			select {
			case <-svc.State.GetContext().Done():
				log.Info().Msg("reader manager shutting down via context cancellation")
				return
			case <-readerTicker.C:
				managePass()
			}
		}
	}()

	// token pre-processing loop
preprocessing:
	for {
		var scan *tokens.Token
		var readerError bool
		var scanSource string
		var scanReaderID string
		var scanProperties []readers.ScanProperty
		var reinsertedDuringRemovalHook bool
		var writtenTagRemoved bool
		var trackOnly bool

		select {
		case <-svc.State.GetContext().Done():
			log.Debug().Msg("closing reader manager via context cancellation")
			break preprocessing
		case request := <-svc.ResolvedLaunchGuard:
			switch {
			case request.ctx.Err() != nil || request.token.LaunchGuardGeneration != guardGeneration:
				request.result <- false
			case svc.State.ActiveMedia() == nil:
				request.result <- false
			case !svc.Config.LaunchGuardEnabled():
				request.result <- true
			default:
				stageToken(&request.token, request)
			}
			continue preprocessing
		case <-guardContextDone:
			cancelGuard()
			continue preprocessing
		case <-ignoreOnConnectEnabled:
			markConnectedReadersSeen()
			continue preprocessing
		case t := <-scanQueue:
			// a reader has sent a token for pre-processing
			log.Debug().Msgf("pre-processing token: %v", t)
			if t.Error != nil {
				log.Warn().Err(t.Error).Msg("error reading card")
				playFail()
				lastError = time.Now()
				continue preprocessing
			}
			scan = t.Token
			readerError = t.ReaderError
			scanSource = t.Source
			scanReaderID = t.ReaderID
			if scan != nil && scan.ReaderID != "" {
				scanReaderID = scan.ReaderID
			}
			// Scans are tracked per reader, so an unlabelled one has to be
			// attributed before anything reads or updates that state.
			scanReaderID = proc.ResolveReaderID(scanReaderID)
			scanProperties = t.Properties
			writtenTagRemoved = t.WrittenTagRemoved
			_, placedTracked := trackedCards[scanReaderID]
			trackOnly = readerTracksOnly(svc, scanReaderID) || (scan == nil && placedTracked)
			if !trackOnly {
				delete(trackedCards, scanReaderID)
			}
			// A scan or a removal is a person at the device. A card going on or
			// off a track reader is a cartridge being swapped, not play.
			if !trackOnly {
				svc.AutoAdvance.NoteUserActivity()
			}
		case hookResult := <-removalHookResults:
			if activeRemovalHook == nil || hookResult.generation != activeRemovalHook.generation {
				continue preprocessing
			}
			activeRemovalHook.cancel()
			activeRemovalHook = nil
			switch {
			case !hookErrorBlocks(hookResult.err):
				scheduleHoldRemoval(&hookResult.token)
			case errors.Is(hookResult.err, context.Canceled):
				log.Debug().Msg("on_remove hook cancelled")
			default:
				log.Warn().Err(hookResult.err).Msg("on_remove hook blocked exit, media will keep running")
			}
			continue preprocessing
		case update := <-svc.LaunchSoftwareQueue:
			stoken := update.token
			if stoken == nil && !update.release && (update.ownerGeneration != ownerGeneration ||
				update.exitGeneration != exitGeneration.Load()) {
				log.Debug().Msg("ignoring stale hold-owner clear")
				continue preprocessing
			}
			if update.replaces != nil && !helpers.TokensEqual(update.replaces, svc.State.GetSoftwareToken()) {
				log.Debug().Msg("ignoring hold-owner text update for a replaced owner")
				continue preprocessing
			}
			if update.launchSeq != 0 {
				if update.launchSeq < ownerLaunchSeq {
					log.Debug().Msg("ignoring hold-owner update from an older launch")
					continue preprocessing
				}
				ownerLaunchSeq = update.launchSeq
			}
			// A token has launched primary software and now owns hold-mode exit,
			// or the primary media is no longer owned by any token.
			log.Debug().Msgf("new software token: %v", stoken)
			if activeRemovalHook != nil && !helpers.TokensEqual(stoken, &activeRemovalHook.token) {
				activeRemovalHook.cancel()
				activeRemovalHook = nil
				removalHookGeneration++
				log.Debug().Msg("software token changed, cancelling delayed on_remove hook")
			}
			currentSoftwareToken := svc.State.GetSoftwareToken()
			if stoken == nil || !helpers.TokensEqual(stoken, currentSoftwareToken) {
				if cancelTimedExit(exitTimer, &exitGeneration) {
					log.Info().Msg("software token changed, cancelling exit")
				}
			}
			// Even equal tokens can be distinct launches. Timer cancellation alone
			// cannot distinguish an old exit from a same-card relaunch.
			ownerGeneration++
			svc.State.SetSoftwareToken(stoken)
			if stoken != nil {
				key := newHoldTokenKey(stoken)
				if removedToken, ok := pendingRemovals[key]; ok && helpers.TokensEqual(stoken, &removedToken) {
					delete(pendingRemovals, key)
					exitTimer = timedExit(svc, clock, exitTimer, &exitGeneration, stoken, ownerGeneration)
				}
			}
			continue preprocessing
		case result := <-svc.ConfirmQueue:
			// Legacy API confirm remains launch-guard-specific and bypasses delay.
			if stagedToken == nil || svc.State.ActiveMedia() == nil {
				if stagedToken != nil {
					cancelGuard()
				}
				result <- ErrNoStagedToken
				continue preprocessing
			}
			log.Info().Msgf("launch guard: API confirmed staged token: %v", stagedToken)
			confirmed := *stagedToken
			resuming := stagedLaunch != nil
			if err := completeGuard(models.UIOutcomeConfirmed); err != nil {
				result <- ErrNoStagedToken
				continue preprocessing
			}
			svc.State.SetActiveCard(confirmed)
			if resuming {
				result <- nil
				continue preprocessing
			}
			select {
			case itq <- &confirmed:
			case <-svc.State.GetContext().Done():
				result <- svc.State.GetContext().Err()
				break preprocessing
			}
			result <- nil
			continue preprocessing
		case uiResult, ok := <-guardResults:
			if !ok {
				guardResults = nil
				continue preprocessing
			}
			if err := applyGuardResult(uiResult); err != nil {
				break preprocessing
			}
			continue preprocessing
		case <-svc.LaunchGuardCancel:
			guardGeneration++
			if stagedToken != nil {
				log.Info().Msg("launch guard: media stopped, cancelling staged token")
				cancelGuard()
			}
			continue preprocessing
		case <-guardDelay:
			// Delay period expired — token is now ready for re-tap confirmation.
			if stagedToken == nil {
				guardDelay = nil
				continue preprocessing
			}
			log.Info().Msg("launch guard: delay expired, ready for confirmation")
			delayExpired = true
			guardDelay = nil
			notifications.TokensStagedReady(svc.State.Notifications, models.TokenResponse{
				Type:     stagedToken.Type,
				UID:      stagedToken.UID,
				Text:     stagedToken.Text,
				Data:     stagedToken.Data,
				ScanTime: stagedToken.ScanTime,
				Traits:   stagedToken.ReaderTraits,
			})
			path, enabled := svc.Config.ReadySoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.ReadySound, "ready")
			continue preprocessing
		}

		// A track reader's cards are recorded and reported and nothing else:
		// they never run, never become the active card and never start or
		// stop a hold.
		if trackOnly {
			if scan != nil {
				trackedCards[scanReaderID] = struct{}{}
			} else {
				delete(trackedCards, scanReaderID)
			}
			handleTrackedScan(svc, proc, scanReaderID, scan, readerError, writtenTagRemoved, player)
			continue preprocessing
		}

		// A card whose memory its own run wrote back can be the hold owner,
		// or be about to become it, and lifting it has to stop its media like
		// any other removal.
		var writtenOwner *tokens.Token
		if writtenTagRemoved {
			written := svc.State.GetWroteToken(scanReaderID)
			svc.State.MarkWrittenTagRemoved(scanReaderID)
			owner := svc.State.GetSoftwareToken()
			previous := proc.PrevToken(scanReaderID)
			var removed *tokens.Token
			switch {
			case written == nil || written.UID == "" || previous == nil:
			case owner != nil && helpers.TokensEqual(written, owner):
				ownerCopy := *owner
				removed = &ownerCopy
			case svc.cards.wrote(written.UID, written.Text):
				// The write came before the card's launch, so the removal is
				// recorded for when the card becomes the owner.
				early := *previous
				early.Text = written.Text
				policy := withHoldOwnerTraits(svc.State, &early)
				if holdModeForToken(svc, &policy) {
					removed = &early
				}
			}
			if removed == nil {
				log.Info().Str("readerID", scanReaderID).Msg("written tag removed, allowing next scan to launch")
				svc.State.ClearActiveCardFrom(scanReaderID)
				svc.State.ReleaseReaderToken(scanReaderID, time.Now(), false)
				proc.Forget(scanReaderID)
				continue preprocessing
			}
			log.Info().Str("readerID", scanReaderID).Msg("written hold card removed")
			writtenOwner = removed
		}

		// A reader may report the tag while its write operation is reading or
		// verifying NDEF. Never mutate scan or hold state for that callback.
		if scan != nil && svc.State.ReaderWriteActive(scanReaderID) {
			log.Info().Str("readerID", scanReaderID).Msg("suppressing token scan during reader write")
			continue preprocessing
		}

		if scan != nil && activeRemovalHook != nil &&
			helpers.TokensEqual(scan, &activeRemovalHook.token) {
			activeRemovalHook.cancel()
			activeRemovalHook = nil
			removalHookGeneration++
			reinsertedDuringRemovalHook = true
			log.Info().Msg("removed token reinserted, cancelling delayed on_remove hook")
		}

		// If a scan races a terminal UI result, process resolution first. This
		// prevents a re-tap from confirming a token whose Core timeout won.
		if stagedToken != nil && guardResults != nil {
			select {
			case uiResult, ok := <-guardResults:
				if !ok {
					guardResults = nil
					continue preprocessing
				}
				if err := applyGuardResult(uiResult); err != nil {
					break preprocessing
				}
				continue preprocessing
			default:
			}
		}

		// Clear stale staged token if media stopped before cancellation arrived.
		if stagedToken != nil && svc.State.ActiveMedia() == nil {
			log.Info().Msg("launch guard: media stopped, clearing stale staged token")
			cancelGuard()
		}

		// Launch guard confirmation: check BEFORE the preprocessor so that
		// a re-scan of the staged token is not eaten as a duplicate. This is
		// needed for barcode scanners which don't send removal events between
		// scans — the preprocessor would see the re-scan as a duplicate.
		// A scan a client is waiting for is never a confirmation: it goes
		// through the usual checks below and to that client instead.
		if scan != nil && !reinsertedDuringRemovalHook && stagedToken != nil &&
			svc.Config.LaunchGuardEnabled() && !svc.Config.LaunchGuardRequireConfirm() &&
			!svc.State.HasScanClaims() {
			if helpers.TokensEqual(scan, stagedToken) && svc.State.ActiveMedia() != nil {
				if !delayExpired {
					// Re-tap during delay period — reset both timers as punishment.
					log.Info().Msg("launch guard: re-tap during delay, resetting timers")
					timeout := time.Duration(svc.Config.LaunchGuardTimeout() * float32(time.Second))
					delay := svc.Config.LaunchGuardDelay()
					if guardUI != nil {
						if err := guardUI.Update(uievents.Update{Timeout: &timeout}); err != nil {
							log.Warn().Err(err).Msg("launch guard: failed to reset UI expiry")
						}
					}
					if delay > 0 {
						guardDelay = clock.After(time.Duration(delay * float32(time.Second)))
					}
					processScan(svc.State, proc, scanReaderID, scan, readerError)
					continue preprocessing
				}
				log.Info().Msg("launch guard: re-tap confirmed, launching staged token")
				confirmed := *stagedToken
				resuming := stagedLaunch != nil
				if err := completeGuard(models.UIOutcomeConfirmed); err != nil {
					log.Info().Err(err).Msg("launch guard: re-tap lost resolution race")
					processScan(svc.State, proc, scanReaderID, scan, readerError)
					continue preprocessing
				}
				// Let the preprocessor know what's on the reader now.
				processScan(svc.State, proc, scanReaderID, scan, readerError)
				svc.State.SetActiveCard(confirmed)
				if resuming {
					continue preprocessing
				}
				select {
				case itq <- &confirmed:
				case <-svc.State.GetContext().Done():
					break preprocessing
				}
				continue preprocessing
			}
		}

		// The removal is the removal of whatever was on the reader that
		// reported it, not of whatever was scanned last anywhere.
		var removedToken *tokens.Token
		if scan == nil && !readerError {
			if previous := proc.PrevToken(scanReaderID); previous != nil {
				previousCopy := *previous
				removedToken = &previousCopy
			}
			// The reader last reported the card as it was before the write.
			if writtenOwner != nil {
				removedToken = writtenOwner
			}
		}

		if proc.Tracked() > scanPreprocessorPruneThreshold {
			// The reporting reader is kept whatever state says, so a scan that
			// races its reader being pruned is still judged against what that
			// reader last reported rather than looking like a duplicate.
			proc.Retain(append(connectedReaderIDs(svc.State), scanReaderID))
		}

		switch processScan(svc.State, proc, scanReaderID, scan, readerError) {
		case scanSkipDuplicate:
			log.Debug().
				Str("source", scanSource).
				Str("readerID", scanReaderID).
				Bool("readerError", readerError).
				Msg("ignoring duplicate scan")
			continue preprocessing

		case scanNewToken:
			// A reader's text is bounded here rather than only at the token
			// queue, because the scan is logged in full, and parsed by the
			// launch guard, before it ever gets there. Deduplication has
			// already run, so a rejected tag left sitting on the reader is
			// reported once rather than on every poll.
			if lenErr := zapscript.ValidateScriptLength(scan.Text); lenErr != nil {
				log.Warn().Err(lenErr).
					Str("readerID", scanReaderID).
					Int("length", len(scan.Text)).
					Msg("ignoring scan, script exceeds maximum length")
				playFail()
				reportRunFailure(svc, scan, lenErr, nil)
				continue preprocessing
			}

			delete(pendingRemovals, newHoldTokenKey(scan))
			// The card is back, so a stop pending from lifting it is off.
			svc.runs.stopLift(scan)

			select {
			case <-ignoreOnConnectEnabled:
				markConnectedReadersSeen()
			default:
			}
			// Suppress the first scan from each newly-connected reader when ignore_on_connect is enabled
			if svc.Config.ScanIgnoreOnConnect() && scan.ReaderID != "" && !connectScanSeen[scan.ReaderID] {
				connectScanSeen[scan.ReaderID] = true
				log.Info().
					Str("readerID", scan.ReaderID).
					Msg("suppressing initial detection from reader (ignore_on_connect enabled)")
				continue preprocessing
			}
			if svc.Config.ScanIgnoreOnConnect() && scan.ReaderID != "" {
				connectScanSeen[scan.ReaderID] = true
			}

			// A profile or extension card carries a bearer credential in its
			// text, so it is redacted here for the same reason it is on the
			// worker: the log is downloadable and this line is at info level.
			log.Info().Msgf("new token scanned: %v", tokenForLog(scan))

			// Run on_scan hook before SetActiveCard so last_scanned refers to previous token
			if onScanScript := svc.Config.ReadersScan().OnScan; onScanScript != "" {
				scanned := &gozapscript.ExprEnvScanned{
					ID:     scan.UID,
					Value:  scan.Text,
					Data:   scan.Data,
					Traits: scan.ReaderTraits,
				}
				if err := runHook(svc, "on_scan", onScanScript, scanned, nil); hookErrorBlocks(err) {
					log.Warn().Err(err).Msg("on_scan hook blocked token processing")
					continue preprocessing
				}
			}

			svc.State.SetActiveCard(*scan)

			if reinsertedDuringRemovalHook {
				continue preprocessing
			}

			// A client waiting for a card, such as profiles.verify with
			// scan, takes this token instead of it running.
			if svc.State.DeliverScanToClaims(*scan) {
				log.Info().Str("readerID", scanReaderID).Msg("scan claimed by an API request, not running it")
				continue preprocessing
			}

			// Putting the hold owner's token back during its countdown cancels
			// the exit and must not relaunch. Only an exit that is still
			// pending counts: Stop reports false once the timer has fired or
			// been cancelled, and the token stays recorded as the hold owner
			// long after that — through an exit the timer decided against, or
			// media stopped some other way — so treating a dead timer as a
			// reinsertion swallowed an ordinary scan with nothing logged.
			if exitTimer != nil && helpers.TokensEqual(scan, svc.State.GetSoftwareToken()) {
				pending := cancelTimedExit(exitTimer, &exitGeneration)
				exitTimer = nil
				if pending {
					log.Info().Msg("hold owner reinserted, cancelling exit")
					continue preprocessing
				}
				log.Debug().Msg("scan matches the hold owner but no exit is pending, launching")
			}

			// avoid launching a token that was just written by a reader
			// NOTE: This check requires both UID and Text to match (see helpers.TokensEqual).
			wt := svc.State.GetWroteToken(scanReaderID)
			if wt != nil && helpers.TokensEqual(scan, wt) {
				log.Info().Str("readerID", scanReaderID).Msg("skipping launching just written token")
				svc.State.SetWroteTokenForReader(scanReaderID, nil)
				continue preprocessing
			}
			svc.State.SetWroteTokenForReader(scanReaderID, nil)

			if handlePendingWrite(svc, scan, player) {
				continue preprocessing
			}

			if handleArcadeCardScan(svc, scan, player) {
				continue preprocessing
			}

			resolveTokenProperties(svc.State.GetContext(), svc, scan, scanProperties)
			scan.LaunchGuardGeneration = 0

			// Launch guard: when enabled and media is playing, stage tokens that
			// would disrupt the current media (launches, playlist changes, stop).
			// Utility commands (coin, keyboard, execute, etc.) pass through.
			if !reinsertedDuringRemovalHook && svc.Config.LaunchGuardEnabled() && svc.State.ActiveMedia() != nil {
				mappedValue, hasMapping := getMapping(svc.Config, svc.DB, svc.Platform, *scan)
				scriptText := scan.Text
				if hasMapping {
					scriptText = mappedValue
				}
				// The scan was bounded above, but a mapping override was not,
				// and the queue rejects the token either way. Skip the parse
				// so an over-long override cannot be expensive here.
				parseErr := zapscript.ValidateScriptLength(scriptText)
				var script gozapscript.Script
				if parseErr == nil {
					script, parseErr = gozapscript.NewParser(scriptText).ParseScript()
				}

				// A single concrete launch can be resolved once by the worker,
				// then confirmed only if it would actually replace the game.
				deferGuard := false
				if parseErr == nil && len(script.Cmds) == 1 && svc.ResolvedLaunchGuard != nil &&
					canDeferGuardCommand(script.Cmds[0]) {
					policyToken := *scan
					policyToken.Traits = tokens.ResolveTokenTraits(scan.ReaderTraits, script.Traits)
					deferGuard = suppressTapRelaunch(svc, &policyToken, false)
				}
				var expanded *gozapscript.Script
				if parseErr == nil && !deferGuard {
					expanded = &gozapscript.Script{Cmds: zapscript.ExpandIncludes(svc.Platform, script.Cmds)}
				}
				if deferGuard {
					cancelGuard()
					guardGeneration++
					scan.LaunchGuardGeneration = guardGeneration
				} else if parseErr != nil || scriptHasMediaDisruptingCommand(expanded) ||
					scriptHasUnreadInclude(expanded) {
					guardGeneration++
					log.Info().Msgf("launch guard: staging token: %v", tokenForLog(scan))
					stageToken(scan, nil)
					continue preprocessing
				}
			}

			log.Info().Msgf("sending token to queue: %v", tokenForLog(scan))
			queued := *scan
			select {
			case itq <- &queued:
			case <-svc.State.GetContext().Done():
				break preprocessing
			}

		case scanReaderErrorRemoval:
			log.Warn().
				Str("source", scanSource).
				Str("readerID", scanReaderID).
				Bool("prevTokenSet", proc.PrevToken(scanReaderID) != nil).
				Msg("token removal due to reader error, keeping media running")
			// Clear acknowledged state so reconnection triggers a fresh suppression
			if pt := proc.PrevToken(scanReaderID); pt != nil && pt.ReaderID != "" {
				delete(connectScanSeen, pt.ReaderID)
			}
			if activeRemovalHook != nil {
				activeRemovalHook.cancel()
				activeRemovalHook = nil
				removalHookGeneration++
				log.Debug().Msg("cancelled delayed on_remove hook due to reader error")
			}
			if cancelTimedExit(exitTimer, &exitGeneration) {
				log.Debug().Msg("cancelled exit timer due to reader error")
			}
			svc.State.ClearActiveCardFrom(scanReaderID)

		case scanNormalRemoval:
			log.Info().Msg("token was removed")

			// Clear ActiveCard before hook to prevent blocked removals from affecting new scans.
			svc.State.ClearActiveCardFrom(scanReaderID)

			// Run on_remove hook for every normal removal. Delayed hooks run outside
			// the reader loop so reinserting the removed token can cancel them.
			onRemoveScript := svc.Config.ReadersScan().OnRemove
			removalPolicyToken := withHoldOwnerTraits(svc.State, removedToken)
			if holdModeForToken(svc, &removalPolicyToken) && onRemoveScript != "" {
				if removedToken != nil && hookHasDelayCommand(onRemoveScript) {
					if activeRemovalHook != nil {
						activeRemovalHook.cancel()
					}
					removalHookGeneration++
					activeRemovalHook = startDelayedRemovalHook(
						svc.State.GetContext(),
						svc,
						onRemoveScript,
						removedToken,
						removalHookGeneration,
						removalHookResults,
					)
					continue preprocessing
				}
				if err := runHook(svc, "on_remove", onRemoveScript, nil, nil); hookErrorBlocks(err) {
					log.Warn().Err(err).Msg("on_remove hook blocked exit, media will keep running")
					continue preprocessing
				}
			}

			if removedToken != nil {
				scheduleHoldRemoval(removedToken)
			}
		}
	}

	if activeRemovalHook != nil {
		activeRemovalHook.cancel()
		activeRemovalHook = nil
		log.Debug().Msg("cancelled delayed on_remove hook during reader manager shutdown")
	}

	cancelGuard()

	// daemon shutdown
	rs := svc.State.ListReaders()
	for _, r := range rs {
		if r != nil {
			err := r.Close()
			if err != nil {
				log.Warn().Msg("error closing reader")
			}
		}
	}
}

// stopMediaForExit stops the media a released hold card owned. The stop is
// recorded first so the clear that follows is not taken for the game quitting,
// and withdrawn when it did not take effect. It reports false when the media is
// known to still be running.
func stopMediaForExit(svc *ServiceContext) bool {
	cancelStop := svc.State.RecordMediaStop(models.MediaStopReasonStopped)
	err := svc.Platform.StopActiveLauncher(platforms.StopForMenu)
	if err == nil {
		return true
	}
	cancelStop()
	log.Warn().Msgf("error killing launcher: %s", err)
	return !errors.Is(err, platforms.ErrStopFailed)
}

// countScanCapableReaders counts readers that can actually produce a scan.
//
// Display accessories are readers in every structural sense but never emit a
// token, so counting them would silence the "nothing to scan with" diagnostic
// for a user who has a panel connected and no reader.
func countScanCapableReaders(rs []readers.Reader) int {
	n := 0
	for _, r := range rs {
		if r == nil || readers.HasCapability(r, readers.CapabilityDisplay) {
			continue
		}
		n++
	}
	return n
}

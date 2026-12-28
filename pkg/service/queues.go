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
	"slices"
	"strings"
	"sync/atomic"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/installer"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/autoadvance"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/runfailure"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/google/uuid"
	"github.com/mackerelio/go-osstat/uptime"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const maxLoggedPlaylistItems = 10

// errSkipCommand drops a command its before_exit hook made pointless.
var errSkipCommand = errors.New("command skipped")

type playlistLogEntry struct {
	ID            string                   `json:"id"`
	Name          string                   `json:"name"`
	Slot          string                   `json:"slot"`
	Items         []playlists.PlaylistItem `json:"items"`
	Total         int                      `json:"total"`
	Showing       int                      `json:"showing"`
	Truncated     int                      `json:"truncated,omitempty"`
	Index         int                      `json:"index"`
	Clear         bool                     `json:"clear,omitempty"`
	Loop          bool                     `json:"loop,omitempty"`
	LoopOne       bool                     `json:"loopOne,omitempty"`
	ForceRelaunch bool                     `json:"forceRelaunch,omitempty"`
	Unsafe        bool                     `json:"unsafe,omitempty"`
	Playing       bool                     `json:"playing"`
}

func playlistForLog(pls *playlists.Playlist) any {
	if pls == nil {
		return nil
	}
	showing := min(len(pls.Items), maxLoggedPlaylistItems)
	return playlistLogEntry{
		ID:            pls.ID,
		Name:          pls.Name,
		Slot:          pls.Slot,
		Index:         pls.Index,
		Playing:       pls.Playing,
		Clear:         pls.Clear,
		Loop:          pls.Loop,
		LoopOne:       pls.LoopOne,
		ForceRelaunch: pls.ForceRelaunch,
		Unsafe:        pls.Unsafe,
		Total:         len(pls.Items),
		Showing:       showing,
		Truncated:     len(pls.Items) - showing,
		Items:         pls.Items[:showing],
	}
}

// reportRunFailure tells every client that a run ended in failure. pls is the
// playlist the run was an item of, or nil. A disabled setting is the silent
// no-op it has always been, not a failure, and a run cut short by shutdown
// failed only because the service is going away, so neither is reported.
func reportRunFailure(svc *ServiceContext, t *tokens.Token, err error, pls *playlists.Playlist) {
	if err == nil || errors.Is(err, state.ErrRunZapScriptDisabled) || svc.State.GetContext().Err() != nil {
		return
	}
	runfailure.Notify(svc.State.Notifications, t, err, pls)
}

func runTokenZapScript(
	svc *ServiceContext,
	token tokens.Token, //nolint:gocritic // single-use parameter in service function
	plsc playlists.PlaylistController,
	exprEnv *gozapscript.ArgExprEnv,
	inHookContext bool,
) error {
	return runTokenZapScriptWithContext(
		svc.State.GetContext(),
		svc,
		token,
		plsc,
		exprEnv,
		inHookContext,
	)
}

// runTokenZapScriptWithContext runs a token's ZapScript and reports a failed
// run to clients. Every top-level run passes through here — queued tokens,
// playlist items, service hooks and remote operations — so this is the one
// place run.failed is sent for them. A script run inside another one, such as
// before_media_start, is not reported: its failure fails the run around it,
// which is. Neither is a run its caller stopped by cancelling its context.
func runTokenZapScriptWithContext(
	runCtx context.Context,
	svc *ServiceContext,
	token tokens.Token, //nolint:gocritic // single-use parameter in service function
	plsc playlists.PlaylistController,
	exprEnv *gozapscript.ArgExprEnv,
	inHookContext bool,
) error {
	err := executeTokenZapScript(runCtx, svc, token, plsc, exprEnv, inHookContext)
	// A run whose own context ended was stopped by its caller, not failed.
	if err != nil && !inHookContext && runCtx.Err() == nil {
		var pls *playlists.Playlist
		if token.Source == tokens.SourcePlaylist {
			pls = plsc.Current
		}
		reportRunFailure(svc, &token, err, pls)
	}
	return err
}

func executeTokenZapScript(
	runCtx context.Context,
	svc *ServiceContext,
	token tokens.Token, //nolint:gocritic // single-use parameter in service function
	plsc playlists.PlaylistController,
	exprEnv *gozapscript.ArgExprEnv,
	inHookContext bool,
) error {
	if err := runCtx.Err(); err != nil {
		return err
	}
	if !svc.State.RunZapScriptEnabled() {
		log.Warn().Msg("ignoring ZapScript, run ZapScript is disabled")
		return state.ErrRunZapScriptDisabled
	}

	originToken := token
	cmds := token.Commands
	// Places the arcade card the run's card holds before its launch.
	var prepareCard func(*platforms.Launcher, string) (func(), error)
	// The memory of the card the run was scanned from. A run given its
	// commands directly has no card text to hold memory in, so it has none.
	var mem *cardmemory.Memory
	if len(cmds) == 0 {
		mappedValue, hasMapping := getMapping(svc.Config, svc.DB, svc.Platform, token)
		if hasMapping {
			// An override replaces the text whose length was already checked,
			// and a config or platform mapping never passed through the API's
			// check at all, so the substituted script is bounded here too.
			if lenErr := zapscript.ValidateScriptLength(mappedValue); lenErr != nil {
				return fmt.Errorf("mapping override rejected: %w", lenErr)
			}
			redacted, _ := zapscript.RedactToken(mappedValue, "")
			log.Info().Msgf("found mapping: %s", redacted)
			token.Text = mappedValue
		}

		reader := gozapscript.NewParser(token.Text)
		script, err := reader.ParseScript()
		if err != nil {
			return fmt.Errorf("failed to parse script: %w: %w", zapscript.ErrInvalidScript, err)
		}
		cmds = script.Cmds
		locked := cardMemoryLock(svc, &token, hasMapping, inHookContext)
		mem = cardmemory.New(token.Text, script.Memory, locked)
		if !hasMapping && !inHookContext {
			prepareCard = prepareArcadeCard(runCtx, svc, &originToken, mem, locked)
		}
		if locked == nil {
			release := svc.cards.claim(token.UID, token.ScanTime, mem)
			defer release()
		}
		// script.Traits is deliberately dropped here. Traits are resolved once,
		// where the token entered the system, so running a script cannot change
		// the traits of the token running it. Tokens that reach here without
		// going through that step, such as playlist tracks and hook scripts,
		// inherit from the token they came from instead.
	}

	log.Info().Msgf("running script (%d cmds)", len(cmds))

	currentPrimary := plsc.Active
	currentBackground := plsc.Background
	currentPlaylist := plsc.Current
	if currentPlaylist == nil {
		currentPlaylist = currentPrimary
	}

	switch {
	case originToken.ReaderID != "":
		plsc.HoldToken = &originToken
	case token.Source == tokens.SourcePlaylist && currentPrimary != nil:
		plsc.HoldToken = currentPrimary.HoldToken
	default:
		plsc.HoldToken = nil
	}

	// A stop command holds the media stop gate while it runs. If a command
	// panics and the caller recovers, the gate still has to open, or every
	// later launch waits on it forever.
	var heldStopGate func()
	defer func() {
		if heldStopGate != nil {
			heldStopGate()
		}
	}()

	// A primary launch that panics still has to end, or every later stop
	// and menu return holds the music it paused.
	var heldPrimaryLaunch func()
	defer func() {
		if heldPrimaryLaunch != nil {
			heldPrimaryLaunch()
		}
	}()

	// Includes and ZapLinks anywhere in this run share one budget, so a
	// script that expands into itself stops instead of running forever.
	expansions := &zapscript.ExpansionBudget{}

	// The last hold owner this run published, so a later write of card
	// memory can publish the card again with the text it now holds.
	var published *softwareTokenUpdate
	writeMemory := func() error {
		text, writeErr := writeCardMemory(runCtx, svc, mem, originToken.ReaderID, originToken.UID)
		if writeErr != nil {
			return writeErr
		}
		originToken.Text = text
		token.Text = text
		if published != nil {
			owner := originToken
			update := softwareTokenUpdate{token: &owner, launchSeq: published.launchSeq}
			select {
			case svc.LaunchSoftwareQueue <- update:
				published = &update
			case <-runCtx.Done():
				return runCtx.Err()
			case <-svc.State.GetContext().Done():
				return errors.New("service shutting down")
			}
		}
		heldScanSoundFrom(runCtx).Play()
		return nil
	}

	// launched is set once a command in this run has changed media, so the
	// commands after it wait for that media to settle where the platform
	// asks for it.
	launched := false
	for i := 0; i < len(cmds); i++ {
		if err := runCtx.Err(); err != nil {
			return err
		}
		cmd := cmds[i]
		if launched {
			if settler, ok := svc.Platform.(platforms.LaunchSettler); ok {
				if err := settler.WaitForLaunchSettle(runCtx); err != nil {
					return fmt.Errorf("waiting for launched media to settle: %w", err)
				}
			}
		}

		// Memory changed by earlier commands is on the card before anything
		// with an effect runs, so no effect happens that the card has not
		// paid for.
		if mem.Pending() && !zapscript.IsMemoryCommand(cmd.Name) {
			if writeErr := writeMemory(); writeErr != nil {
				return &runfailure.CommandError{Name: cmd.Name, Err: writeErr}
			}
		}

		// A locked kiosk defers too. Whether a launch is allowed is only
		// known once its target is resolved, and the before_media_start hook
		// and the stop of whatever is playing must not happen for a launch
		// the lock then refuses.
		deferLaunch := (suppressTapRelaunch(svc, &originToken, inHookContext) ||
			originToken.LaunchGuardGeneration != 0 || svc.State.Kiosk().Locked()) &&
			zapscript.HasResolvedLaunchTarget(cmd.Name)
		beforeMediaStart := func() error {
			beforeMediaStartScript := svc.Config.LaunchersBeforeMediaStart()
			if !shouldRunBeforeMediaStartHook(inHookContext, beforeMediaStartScript, cmd.Name) {
				return nil
			}
			log.Info().Msgf("running before_media_start hook: %s", beforeMediaStartScript)
			hookPlsc := playlists.PlaylistController{
				Active:     currentPrimary,
				Background: currentBackground,
				Current:    currentPlaylist,
				Queue:      plsc.Queue,
			}
			hookToken := tokens.Token{
				ScanTime: time.Now(),
				Text:     beforeMediaStartScript,
			}
			launching := buildLaunchingContext(cmd)
			hookEnv := zapscript.GetExprEnv(svc.Platform, svc.Config, svc.State, nil, launching)
			hookErr := runTokenZapScriptWithContext(runCtx, svc, hookToken, hookPlsc, &hookEnv, true)
			if hookErrorBlocks(hookErr) {
				return fmt.Errorf("%w: %w", state.ErrLaunchBlockedByHook, hookErr)
			}
			return nil
		}
		mediaReadyGen, hadMedia := svc.State.ActiveMediaReadyGeneration()
		awaitMedia := !hadMedia && launchedEarlier(cmds[:i])

		// The outgoing media's before_exit hook for commands that stop media
		// outright. After before_media_start so a hook that blocks the launch
		// also suppresses the exit, and before any lock on the launch path is
		// taken so the script is free to run its own ZapScript. Launch commands
		// run it from the launch path instead, once the launch is known to be
		// going ahead. Failures never abort the launch or stop.
		runHooks := func() error {
			if !deferLaunch {
				if hookErr := beforeMediaStart(); hookErr != nil {
					return hookErr
				}
			}
			if shouldRunBeforeExitHook(inHookContext, cmd) {
				outgoingGen, hadOutgoing := svc.State.ActiveMediaReadyGeneration()
				svc.State.RunBeforeExitHook()
				// A before_exit script can launch media of its own. Running
				// the stop now would kill what the hook just started instead
				// of what the token asked to stop, so skip the command
				// entirely.
				if (commandStopsPrimaryMedia(cmd) || launchesMenu(cmd)) &&
					svc.State.ActiveMediaReplacedSince(outgoingGen, hadOutgoing) {
					log.Info().Str("command", cmd.Name).
						Msg("before_exit replaced the outgoing media, skipping stop")
					return errSkipCommand
				}
			}
			mediaReadyGen, hadMedia = svc.State.ActiveMediaReadyGeneration()
			awaitMedia = !hadMedia && launchedEarlier(cmds[:i])
			return nil
		}
		// A command marked ?credits does none of this until the card has
		// paid, so its hooks and stops wait for RunCommand to take the credit.
		paysFirst := zapscript.HasCredits(&cmd)
		if !paysFirst {
			if hookErr := runHooks(); hookErr != nil {
				if errors.Is(hookErr, errSkipCommand) {
					continue
				}
				if errors.Is(hookErr, zapscript.ErrDelaySuperseded) && !inHookContext {
					log.Info().Int("command", i+1).Int("of", len(cmds)).
						Msg("a newer scan cut the hook's delay short, the rest of the script is skipped")
					return nil
				}
				return hookErr
			}
		}

		var cmdEnv gozapscript.ArgExprEnv
		if exprEnv != nil {
			cmdEnv = *exprEnv
		} else {
			cmdEnv = zapscript.GetExprEnv(svc.Platform, svc.Config, svc.State, nil, nil)
		}
		if mem != nil {
			cmdEnv.Memory = mem.Map()
		}

		if shouldApplyLaunchOverride(&token, inHookContext, cmd.Name) {
			modifiers, expired := svc.State.TakeLaunchModifiers(time.Now())
			for i := range expired {
				log.Warn().Interface("args", expired[i].Args).Msg("discarding expired one-shot launch modifier")
			}
			if len(modifiers) > 0 {
				cmd.AdvArgs = applyLaunchModifiers(cmd.AdvArgs, modifiers)
				log.Info().Interface("args", cmd.AdvArgs.Raw()).Int("modifiers", len(modifiers)).
					Msg("applying launch modifiers")
			}
		}

		preparePlayback := func() error {
			if stopErr := stopNativePlaybackBeforePrimaryCommand(svc, cmd, currentPlaylist); stopErr != nil {
				return stopErr
			}
			return pauseBackgroundForPrimaryLaunch(svc, cmd, currentPlaylist)
		}
		var skipLaunch func(platforms.ResolvedLaunch) bool
		var prepareLaunch func(platforms.ResolvedLaunch) (bool, error)
		if deferLaunch {
			skipLaunch = func(target platforms.ResolvedLaunch) bool {
				return suppressTapRelaunch(svc, &originToken, inHookContext) &&
					launchMatchesActive(svc.State.ActiveMedia(), target)
			}
			prepareLaunch = func(target platforms.ResolvedLaunch) (bool, error) {
				if originToken.LaunchGuardGeneration != 0 {
					proceed, guardErr := confirmResolvedLaunch(runCtx, svc, &originToken)
					if guardErr != nil || !proceed {
						return false, guardErr
					}
					if admissionErr := recheckConfirmedLaunch(svc, cmd.Name); admissionErr != nil {
						return false, admissionErr
					}
				}
				if skipLaunch(target) {
					return false, nil
				}
				if hookErr := beforeMediaStart(); hookErr != nil {
					return false, hookErr
				}
				if skipLaunch(target) {
					return false, nil
				}
				return true, preparePlayback()
			}
		} else if !paysFirst {
			if prepareErr := preparePlayback(); prepareErr != nil {
				return prepareErr
			}
		}

		if current := plsc.Current; token.Source == tokens.SourcePlaylist && current != nil &&
			(current.EngineStarted || current.StopStamped) {
			// Checked again as the launch is about to take the launch gate,
			// the last point it can be called off without touching media.
			inner := skipLaunch
			skipLaunch = func(target platforms.ResolvedLaunch) bool {
				if launchOvertaken(svc, current) {
					log.Debug().Str("playlist", current.ID).Msg("automatic launch dropped, it was overtaken")
					return true
				}
				return inner != nil && inner(target)
			}
		}
		// The target the launch settled on, for whether its media may still
		// come once the launch has returned.
		var launchTarget platforms.ResolvedLaunch
		if svc.launchIndicator != nil {
			inner := skipLaunch
			skipLaunch = func(target platforms.ResolvedLaunch) bool {
				launchTarget = target
				return inner != nil && inner(target)
			}
		}
		if note := plsc.LaunchResolved; note != nil {
			// The launcher is known by the time the launch asks whether to go
			// ahead, which is the earliest the playlist worker can learn how
			// its media will be published.
			inner := skipLaunch
			skipLaunch = func(target platforms.ResolvedLaunch) bool {
				note(launcherPublishesLater(target.Launcher))
				return inner != nil && inner(target)
			}
		}

		acquireLaunch := svc.State.AcquireMediaLaunch
		if current := plsc.Current; token.Source == tokens.SourcePlaylist && current != nil &&
			(current.EngineStarted || current.StopStamped) {
			// Checked once more with the launch gate held: a stop that held it
			// has finished by now, and a launch decided or issued before it
			// is called off rather than started under it.
			acquireLaunch = func() (platforms.MediaLaunchAccess, error) {
				access, err := svc.State.AcquireMediaLaunch()
				if err != nil {
					return access, fmt.Errorf("acquire media launch: %w", err)
				}
				if launchOvertaken(svc, current) {
					access.Release()
					log.Debug().Str("playlist", current.ID).Msg("launch dropped, a stop came before it began")
					return platforms.MediaLaunchAccess{}, zapscript.ErrMediaLaunchSkipped
				}
				return access, nil
			}
		}
		// The launch's place in launch order, taken with the gate held, so
		// the hold owner it publishes cannot be overwritten by an update
		// from a launch that began before it.
		var launchSeq atomic.Uint64
		gatedAcquire := acquireLaunch
		acquireLaunch = func() (platforms.MediaLaunchAccess, error) {
			access, err := gatedAcquire()
			if err == nil {
				launchSeq.Store(svc.launchSeq.Add(1))
			}
			return access, err
		}
		releaseStopGate := func() {}
		takeStopGate := func() error {
			if inHookContext || !commandStopsPrimaryNow(cmd) {
				return nil
			}
			// A stop waits for a launch in flight, the way the stop API does,
			// so it ends the media that launch publishes. Hook scripts run
			// from inside launches and stops, and never take the gate. Like
			// the stop API, it first calls off a launch that is still settling.
			svc.State.LauncherManager().NewContext()
			release, gateErr := svc.State.AcquireMediaStop(runCtx)
			if gateErr != nil {
				return fmt.Errorf("wait for in-flight media launch: %w", gateErr)
			}
			released := false
			releaseStopGate = func() {
				if !released {
					released = true
					release()
				}
			}
			heldStopGate = releaseStopGate
			return nil
		}

		var beforeCommand func() error
		// Set when a hook or a playback stop fails inside RunCommand, which
		// fails the run as it does outside it, not as the command's failure.
		var beforeErr error
		if paysFirst {
			beforeCommand = func() error {
				beforeErr = runHooks()
				if beforeErr == nil && !deferLaunch {
					beforeErr = preparePlayback()
				}
				if beforeErr != nil {
					return beforeErr
				}
				return takeStopGate()
			}
		} else if gateErr := takeStopGate(); gateErr != nil {
			return &runfailure.CommandError{Name: cmd.Name, Err: gateErr}
		}

		// Stopping the media this launch replaces must not resume music
		// paused for it: the new media takes its place.
		primaryLaunch := launchesPrimaryMedia(cmd, currentPlaylist)
		endPrimaryLaunch := func() {}
		releaseIndicator := func() {}
		if primaryLaunch {
			endPrimaryLaunch = svc.State.BeginPrimaryLaunch()
			releaseIndicator = svc.launchIndicator.begin()
			heldPrimaryLaunch = func() {
				endPrimaryLaunch()
				releaseIndicator()
				resumeBackgroundIfNoMedia(svc)
			}
		}
		indicatorGen, indicatorHad := svc.State.ActiveMediaReadyGeneration()
		result, err := zapscript.RunCommand(
			runCtx,
			svc.Platform, svc.Config,
			playlists.PlaylistController{
				Active:     currentPrimary,
				Background: currentBackground,
				Current:    currentPlaylist,
				HoldToken:  plsc.HoldToken,
				Queue:      plsc.Queue,
			},
			token,
			cmd,
			len(cmds),
			i,
			svc.DB,
			&zapscript.RunCommandOptions{
				LauncherManager:    svc.State.LauncherManager(),
				AcquireMediaLaunch: acquireLaunch,
				RecordMediaStop:    svc.State.RecordMediaStop,
				StopSeq:            svc.State.UserStopSeq,
				SkipMediaLaunch:    skipLaunch,
				AdmitLaunch: func(target platforms.ResolvedLaunch, final bool) error {
					return admitKioskLaunch(runCtx, svc, target, final)
				},
				AdmitMediaInstall: func() error {
					return admitKioskMediaInstall(svc, &token)
				},
				SystemPermitted:    kioskSystemPermitted(svc),
				GuardPermits:       svc.State.Kiosk().CommandPermitted,
				PrepareMediaLaunch: prepareLaunch,
				BeforeExit:         beforeExitCallback(svc, inHookContext),
				WaitForMediaReady: func(ctx context.Context) error {
					return waitForMediaReady(ctx, svc, mediaReadyGen, awaitMedia)
				},
				PlaybackManager:   svc.PlaybackManager,
				UI:                svc.UI,
				RefreshOwnedDeck:  svc.State.RefreshLibraryDeck,
				BackgroundMedia:   svc.State.BackgroundMedia,
				ActiveMedia:       svc.State.ActiveMedia,
				ReaderCardText:    readerCardText(svc),
				Library:           zapScriptLibrary(svc),
				PlaylistMemory:    playlistMemoryFor(svc),
				ScanCtx:           scanContextFrom(runCtx),
				InstallCtx:        installContextFrom(runCtx),
				Expansions:        expansions,
				CardMemory:        mem,
				WriteCardMemory:   writeMemory,
				PrepareArcadeCard: prepareCard,
				BeforeCommand:     beforeCommand,
				CheckPlaytimeGrant: func(req *platforms.PlaytimeExtensionRequest) error {
					return checkPlaytimeExtension(svc, req, &originToken)
				},
			},
			&cmdEnv,
		)
		endPrimaryLaunch()
		heldPrimaryLaunch = nil
		if primaryLaunch && (err != nil || beforeErr != nil || !result.MediaChanged || launchesMenu(cmd)) {
			releaseIndicator()
			// Nothing took the place of media stopped during the launch.
			resumeBackgroundIfNoMedia(svc)
		} else if primaryLaunch {
			later := svc.launchIndicator != nil && targetPublishesLater(&launchTarget,
				func(path string) (platforms.Launcher, error) {
					return helpers.FindLauncher(svc.Config, svc.Platform, path)
				})
			holdLaunchIndicator(svc, releaseIndicator, indicatorGen, indicatorHad, later)
		}
		releaseStopGate()
		if errors.Is(beforeErr, errSkipCommand) {
			continue
		}
		// A hook's own delay cut short ends the run the hook belongs to, so
		// it is passed up rather than swallowed here.
		if errors.Is(err, zapscript.ErrDelaySuperseded) && !inHookContext {
			log.Info().Int("command", i+1).Int("of", len(cmds)).
				Msg("a newer scan cut the delay short, the rest of the script is skipped")
			return nil
		}
		if errors.Is(err, state.ErrLaunchSuperseded) && !inHookContext {
			log.Info().Int("command", i+1).Int("of", len(cmds)).
				Msg("a newer scan took over before the launch, the rest of the script is skipped")
			return nil
		}
		// A download called off by a newer scan, a lifted card, a dismissed
		// loader or a stop was replaced or abandoned, not failed. What it
		// fetched is kept for the next tap.
		if errors.Is(err, installer.ErrCancelled) && !inHookContext {
			log.Info().Int("command", i+1).Int("of", len(cmds)).
				Msg("download stopped, the rest of the script is skipped")
			return nil
		}
		if beforeErr != nil {
			return beforeErr
		}
		if err != nil {
			return &runfailure.CommandError{Name: cmd.Name, Err: err, Logged: true}
		}

		// Background slot commands don't disturb primary media, so they must not
		// clear the primary playlist or replace the hold-mode software token.
		primaryMediaChanged := result.MediaChanged && !commandTargetsBackgroundSlot(cmd)
		launched = launched || primaryMediaChanged

		if primaryMediaChanged && token.Source != tokens.SourcePlaylist {
			log.Debug().Any("token", token).Msg("cmd launch: clearing current playlist")
			select {
			case plsc.Queue <- nil:
			case <-runCtx.Done():
				select {
				case <-svc.State.GetContext().Done():
					return errors.New("service shutting down")
				default:
					return runCtx.Err()
				}
			case <-svc.State.GetContext().Done():
				return errors.New("service shutting down")
			}
		}

		if primaryMediaChanged {
			holdToken := &originToken
			if token.Source == tokens.SourcePlaylist {
				holdToken = plsc.HoldToken
			}
			var update softwareTokenUpdate
			publish := false
			if holdToken != nil && holdToken.ReaderID != "" {
				r, ok := svc.State.GetReader(holdToken.ReaderID)
				if ok && readers.HasCapability(r, readers.CapabilityRemovable) {
					softwareToken := *holdToken
					log.Debug().Msg("media changed, updating hold owner")
					update = softwareTokenUpdate{token: &softwareToken}
					publish = true
				}
			}
			// Media launched from the API or a tap-only reader replaces
			// whatever a held token was running, so that token no longer owns
			// it and removing it must not stop it. Hooks run inside another
			// token's run and leave ownership to it.
			if !publish && !inHookContext {
				log.Debug().Msg("media changed, releasing hold owner")
				update = softwareTokenUpdate{release: true}
				publish = true
			}
			if publish {
				update.launchSeq = launchSeq.Load()
				if update.launchSeq == 0 {
					// The media changed without taking the launch gate.
					update.launchSeq = svc.launchSeq.Add(1)
				}
				select {
				case svc.LaunchSoftwareQueue <- update:
					if holdToken == &originToken && update.token != nil {
						published = &update
					} else {
						published = nil
					}
				case <-runCtx.Done():
					select {
					case <-svc.State.GetContext().Done():
						return errors.New("service shutting down")
					default:
						return runCtx.Err()
					}
				case <-svc.State.GetContext().Done():
					return errors.New("service shutting down")
				}
			}
		}

		if result.PlaylistChanged {
			resultSlot := mediaslot.Primary
			if result.Playlist != nil && result.Playlist.Slot != "" {
				var slotErr error
				resultSlot, slotErr = mediaslot.Normalize(result.Playlist.Slot)
				if slotErr != nil {
					return fmt.Errorf("normalize playlist slot: %w", slotErr)
				}
			}
			// A clear names its slot but leaves the slot with no playlist.
			next := result.Playlist
			if next != nil && next.Clear {
				next = nil
			}
			if resultSlot == mediaslot.Background {
				currentBackground = next
			} else {
				currentPrimary = next
			}
			if currentPlaylist == nil || currentPlaylist.Slot == resultSlot {
				currentPlaylist = next
			}
		}

		if result.ProfileSwitch != nil {
			if profileErr := applyProfileSwitch(svc, result.ProfileSwitch); profileErr != nil {
				return profileErr
			}
		}

		if result.PlaytimeExtension != nil {
			if extendErr := applyPlaytimeExtension(svc, result.PlaytimeExtension, &originToken); extendErr != nil {
				return extendErr
			}
		}

		if result.Unsafe {
			log.Warn().Msg("token has been flagged as unsafe")
			token.Unsafe = true
		}

		// if a command results in additional commands to run (like from a
		// remote query) inject them to be run immediately after this command
		if len(result.NewCommands) > 0 {
			if admitErr := admitIncludedLaunch(svc, cmd, result.NewCommands, inHookContext); admitErr != nil {
				return &runfailure.CommandError{Name: cmd.Name, Err: admitErr}
			}
			log.Info().Msgf("injecting %d new commands", len(result.NewCommands))
			cmds = injectCommands(cmds, i, result.NewCommands)
		}

		if result.EndRun {
			break
		}
	}

	if mem.Pending() {
		if writeErr := writeMemory(); writeErr != nil {
			return writeErr
		}
	}
	return nil
}

// admitIncludedLaunch checks a launch an include adds against the device's
// launch policies. The scan was checked before the run with its includes
// expanded, but the file can change after that, or its name can come from an
// expression, so the commands the run actually got are checked again. Hooks
// are left alone, as their own launches are.
func admitIncludedLaunch(
	svc *ServiceContext,
	cmd gozapscript.Command, //nolint:gocritic // read-only command value
	added []gozapscript.Command,
	inHookContext bool,
) error {
	if inHookContext || cmd.Name != gozapscript.ZapScriptCmdInclude {
		return nil
	}
	// A nested include runs before what follows it, so a profile it
	// switches to counts as it does in the check before the run.
	included := &gozapscript.Script{Cmds: zapscript.ExpandIncludes(svc.Platform, added)}
	if !scriptHasMediaLaunchingCommand(included) {
		return nil
	}
	if _, err := launchAdmission(svc, scriptActivatesProfileBeforeLaunch(included)); err != nil {
		return fmt.Errorf("included launch blocked: %w", err)
	}
	return nil
}

// applyProfileSwitch applies a profile switch requested by a ZapScript
// command. This is the physical-scan path, so activation bypasses any
// profile PIN — possession of the card is the authorization.
func applyProfileSwitch(svc *ServiceContext, req *platforms.ProfileSwitchRequest) error {
	if svc.Profiles == nil {
		return errors.New("profiles service not available")
	}
	if req.Clear {
		if err := svc.Profiles.Deactivate(); err != nil {
			return fmt.Errorf("failed to clear active profile: %w", err)
		}
		return nil
	}
	if _, err := svc.Profiles.ActivateBySwitchID(req.SwitchID); err != nil {
		return fmt.Errorf("failed to switch profile: %w", err)
	}
	return nil
}

// tokenForLog returns a copy of a token with any bearer credential removed,
// for log lines that print the whole token.
func tokenForLog(t *tokens.Token) tokens.Token {
	safe := *t
	safe.Text, safe.Data = zapscript.RedactToken(t.Text, t.Data)
	// The completion is a channel handle, not token content: printing it
	// only puts a heap address in the log.
	safe.Completion = nil
	return safe
}

// cardGrantIdempotencyWindow is how long one scanned extension card counts
// as the same grant. It absorbs reader bounce without turning a deliberate
// second tap minutes later into a no-op.
const cardGrantIdempotencyWindow = 10 * time.Second

// playtimeGrantFromCard turns a scanned card's extension request into a
// grant. The switch ID on the card is a bearer credential, exactly like a
// profile card: resolving it is the authorization. The difference is that a
// grant weakens somebody's limits, so it additionally requires the
// credential to belong to an administrator profile — a member card grants
// nothing.
//
// The recipient is never named on the card. It is whichever profile is
// governing playtime when the card is scanned, so a card cannot be aimed at
// a different person's session.
func playtimeGrantFromCard(
	svc *ServiceContext,
	req *platforms.PlaytimeExtensionRequest,
	token *tokens.Token,
) (*playtime.GrantRequest, error) {
	if svc.Profiles == nil {
		return nil, errors.New("profiles service not available")
	}
	if svc.LimitsManager == nil {
		return nil, errors.New("playtime limits not available")
	}

	profile, err := svc.Profiles.VerifyBySwitchID(req.AuthorizerSwitchID)
	if err != nil {
		return nil, fmt.Errorf("unknown profile switch ID: %w", err)
	}
	if profile.Role != profiles.ProfileRoleAdmin {
		return nil, fmt.Errorf("profile %s is not an administrator", profile.ProfileID)
	}

	grant := &playtime.GrantRequest{
		Source:              "reader",
		AuthorizerProfileID: profile.ProfileID,
		Duration:            req.Duration,
		Launches:            req.Launches,
		Paid:                req.Paid,
	}
	// A tap is one grant. Reader bounce and a token briefly re-seating both
	// re-fire within a second or two, so a short window collapses them,
	// while a deliberate second tap later still grants again (up to the
	// cumulative caps). The key is built from the card's identity and what
	// it asked for, never from the credential it carries. Without a UID
	// there is nothing to tell two cards apart, so dedup is skipped rather
	// than risk collapsing distinct cards into one grant. A card that pays
	// with a credit is never collapsed: each tap that pays is a grant, and
	// card memory already keeps a bounce from running the card twice.
	if token != nil && token.UID != "" && !req.Paid {
		grant.IdempotencyKey = fmt.Sprintf("%s|%s|%s|%d", token.UID, req.Mode, req.Duration, req.Launches)
		grant.IdempotencyWindow = cardGrantIdempotencyWindow
	}
	switch req.Mode {
	case models.PlaytimeExtendModeDuration:
		grant.Mode = playtime.GrantModeDuration
	case models.PlaytimeExtendModeToday:
		grant.Mode = playtime.GrantModeToday
	case models.PlaytimeExtendModeLaunches:
		grant.Mode = playtime.GrantModeLaunches
	default:
		return nil, fmt.Errorf("%w: %q", playtime.ErrGrantModeInvalid, req.Mode)
	}
	return grant, nil
}

// checkPlaytimeExtension reports whether a scanned card's extension would
// be granted right now, without granting it.
func checkPlaytimeExtension(
	svc *ServiceContext,
	req *platforms.PlaytimeExtensionRequest,
	token *tokens.Token,
) error {
	grant, err := playtimeGrantFromCard(svc, req, token)
	if err != nil {
		return err
	}
	if err := svc.LimitsManager.CheckGrant(grant); err != nil {
		return fmt.Errorf("failed to extend playtime: %w", err)
	}
	return nil
}

// applyPlaytimeExtension grants extra playtime from a scanned card.
func applyPlaytimeExtension(
	svc *ServiceContext,
	req *platforms.PlaytimeExtensionRequest,
	token *tokens.Token,
) error {
	grant, err := playtimeGrantFromCard(svc, req, token)
	if err != nil {
		return err
	}

	result, err := svc.LimitsManager.Grant(grant)
	if err != nil {
		return fmt.Errorf("failed to extend playtime: %w", err)
	}

	if result.Replayed {
		return nil
	}

	notifications.PlaytimeExtended(svc.State.Notifications, result.ExtendedParams())

	return nil
}

func stopNativePlaybackBeforePrimaryCommand(
	svc *ServiceContext,
	cmd gozapscript.Command,
	activePlaylist *playlists.Playlist,
) error {
	if svc.PlaybackManager == nil {
		return nil
	}
	stopsPrimaryMedia := cmd.Name == gozapscript.ZapScriptCmdStop ||
		cmd.Name == gozapscript.ZapScriptCmdPlaylistStop
	if !zapscript.IsMediaLaunchingCommand(cmd.Name) && !stopsPrimaryMedia {
		return nil
	}

	normalizedSlot, err := commandMediaSlot(cmd, activePlaylist)
	if err != nil {
		return err
	}
	if normalizedSlot != mediaslot.Primary {
		return nil
	}

	media := svc.State.ActiveMedia()
	if media == nil || media.LauncherID != platforms.NativeAudioLauncherID {
		return nil
	}
	reason := models.MediaStopReasonReplaced
	if stopsPrimaryMedia {
		reason = models.MediaStopReasonStopped
	}
	cancelStop := svc.State.RecordMediaStop(reason)
	if err := svc.PlaybackManager.Stop(mediaslot.Primary); err != nil {
		cancelStop()
		return fmt.Errorf("stop native audio before primary command: %w", err)
	}
	svc.State.SetActiveMedia(nil)
	return nil
}

// commandMediaSlot returns the media slot cmd plays into: its own slot
// argument, else the slot of the playlist it belongs to, else primary.
func commandMediaSlot(cmd gozapscript.Command, activePlaylist *playlists.Playlist) (string, error) {
	slot := cmd.AdvArgs.Get(gozapscript.KeySlot)
	if slot == "" && activePlaylist != nil && activePlaylist.Slot != "" {
		slot = activePlaylist.Slot
	}
	normalizedSlot, err := mediaslot.Normalize(slot)
	if err != nil {
		return "", fmt.Errorf("normalize media slot: %w", err)
	}
	return normalizedSlot, nil
}

// launchesPrimaryMedia reports whether cmd launches media into the primary
// slot, replacing any game or primary audio running there.
// launchesMenu reports whether cmd returns to the platform's menu, which
// stops the running media and starts none of its own.
func launchesMenu(cmd gozapscript.Command) bool {
	return cmd.Name == gozapscript.ZapScriptCmdLaunchSystem && len(cmd.Args) == 1 &&
		strings.EqualFold(cmd.Args[0], platforms.SystemMenu)
}

func launchesPrimaryMedia(cmd gozapscript.Command, activePlaylist *playlists.Playlist) bool {
	if !zapscript.IsMediaLaunchingCommand(cmd.Name) {
		return false
	}
	slot, err := commandMediaSlot(cmd, activePlaylist)
	return err == nil && slot == mediaslot.Primary
}

func pauseBackgroundForPrimaryLaunch(
	svc *ServiceContext,
	cmd gozapscript.Command,
	activePlaylist *playlists.Playlist,
) error {
	if svc.PlaybackManager == nil {
		return nil
	}
	if !svc.Config.AudioPauseOnLaunch() {
		return nil
	}
	if !zapscript.IsMediaLaunchingCommand(cmd.Name) {
		return nil
	}

	normalizedSlot, err := commandMediaSlot(cmd, activePlaylist)
	if err != nil {
		return err
	}
	if normalizedSlot != mediaslot.Primary {
		return nil
	}

	if !svc.PlaybackManager.State(mediaslot.Background).Playing {
		return nil
	}

	if err := svc.PlaybackManager.Pause(mediaslot.Background); err != nil {
		return fmt.Errorf("pause background audio before primary launch: %w", err)
	}
	svc.State.SetBackgroundAutoPaused(true)
	return nil
}

// runPlaylistLaunch launches the playlist's current item, ends the launch
// reservation, and only then queues the move past an item that failed: the
// move reserves a launch of its own, which the one still held would refuse.
func runPlaylistLaunch(svc *ServiceContext, pls *playlists.Playlist, player audio.Player) {
	var skip *playlists.Playlist
	func() {
		defer svc.State.LauncherManager().EndPlaylistLaunch()
		skip = launchPlaylistMedia(svc, pls, player)
	}()
	if skip == nil {
		return
	}
	select {
	case svc.PlaylistQueue <- skip:
	case <-svc.State.GetContext().Done():
	}
}

// admitPlaylistItem applies the launch policies to a playlist item that
// plays in the primary slot. A playlist item is not a scanned token, so it
// never passes the check a scan gets: without this, a playlist could start
// game after game past a playtime limit or a profile requirement. A refused
// item fails like any other, which pauses the playlist.
func admitPlaylistItem(svc *ServiceContext, pls *playlists.Playlist, player audio.Player) error {
	if pls.Slot == mediaslot.Background {
		return nil
	}
	reason, err := launchAdmission(svc, false)
	if err == nil {
		return nil
	}
	if reason != "" {
		log.Warn().Err(err).Msg("playtime: playlist item blocked by limit")
		notifications.PlaytimeLimitReached(svc.State.Notifications, models.PlaytimeLimitReachedParams{
			Reason: reason,
		})
		path, enabled := svc.Config.LimitSoundPath(helpers.DataDir(svc.Platform))
		helpers.PlayConfiguredSound(player, path, enabled, assets.LimitSound, "limit")
	}
	return fmt.Errorf("playlist item not admitted: %w", err)
}

// launchPlaylistMedia launches the item and returns the move to queue past it
// when it failed in the background slot, where music should carry on rather
// than stop for one missing file; nil otherwise.
func launchPlaylistMedia(
	svc *ServiceContext,
	pls *playlists.Playlist,
	player audio.Player,
) *playlists.Playlist {
	t := tokens.Token{
		Text:     pls.Current().ZapScript,
		ScanTime: time.Now(),
		Source:   tokens.SourcePlaylist,
		Unsafe:   pls.Unsafe,
		// The bound travels with the item the way trust does. The source is
		// rewritten here, so anything keyed on it would be lost; the policy
		// the token carries is what survives into the item.
		AllowedCommands: pls.AllowedCommands,
	}
	plsc := playlists.PlaylistController{
		Active:     svc.State.GetActivePlaylist(),
		Background: svc.State.GetBackgroundPlaylist(),
		Current:    pls,
		HoldToken:  pls.HoldToken,
		Queue:      svc.PlaylistQueue,
	}
	if pls.Slot == mediaslot.Background {
		plsc.Background = pls
	} else {
		plsc.Active = pls
	}

	mediaGen, hadMedia := svc.State.ActiveMediaReadyGeneration()
	backgroundBefore := svc.State.BackgroundMedia()
	// Media this launch publishes belongs to the item; the engine binds it.
	if launchOvertaken(svc, pls) {
		// A stop or another update came after the engine decided on this move
		// and before its launch began, and wins.
		log.Debug().Str("playlist", pls.ID).Int("index", pls.Index).
			Msg("automatic playlist launch dropped, it was overtaken")
		return nil
	}
	var publishesLater atomic.Bool
	plsc.LaunchResolved = publishesLater.Store
	svc.AutoAdvance.ItemLaunching(pls)
	err := admitPlaylistItem(svc, pls, player)
	if err == nil {
		err = runTokenZapScript(svc, t, plsc, nil, false)
	}
	svc.AutoAdvance.ItemLaunched(pls, err, publishesLater.Load())
	// ErrRunZapScriptDisabled already logged its own Warn inside
	// runTokenZapScriptWithContext; treat it as the prior silent-no-op
	// success, not a launch failure, so a disabled setting doesn't play a
	// fail sound or record a failed history entry.
	disabled := errors.Is(err, state.ErrRunZapScriptDisabled)
	if err != nil && !disabled {
		logRunFailure(err, "error launching token")
		// A limit refusal already played the limit sound.
		if !errors.Is(err, playtime.ErrLimitReached) {
			path, enabled := svc.Config.FailSoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.FailSound, "fail")
		}
		// The playlist was stored as playing before this item was tried.
		// Nothing is playing, so leave it paused: clients read the truth,
		// playing it again retries this item, and next still moves on.
		if pausesAfterFailedItem(svc, pls, err, mediaGen, hadMedia, backgroundBefore) {
			if pls.Slot == mediaslot.Background && !launchOvertaken(svc, pls) {
				// Music carries on past a track that cannot play, such as
				// a file deleted since the index was built.
				if next, ok := playlists.SkipFailed(*pls); ok {
					log.Info().Str("playlist", pls.ID).Int("index", pls.Index).
						Msg("playlist item failed to launch, skipping it")
					return next
				}
			}
			if svc.State.PausePlaylistIfCurrent(pls.Slot, pls) {
				log.Info().Str("playlist", pls.ID).Int("index", pls.Index).
					Msg("playlist item failed to launch, playlist paused")
				svc.AutoAdvance.PlaylistChanged(pls.Slot)
			}
		}
	}

	if pls.Slot == mediaslot.Background {
		return nil
	}

	he := newTokenHistoryEntry(svc, &t)
	setHistoryOutcome(&he, err)
	err = svc.DB.UserDB.AddHistory(&he)
	if err != nil {
		log.WithLevel(historyFailureLevel(err)).Err(err).Msg("error adding history")
	}
	return nil
}

// reservePlaylistLaunch reserves the launch an update is about to start, and
// refuses the update when another launch is already under way. A refused
// update is not installed: the playlist would otherwise move to an item whose
// launch the guard then refuses, and claim it while the earlier media plays.
// The command that queued it normally refused it already; this is the one
// place the check and the reservation cannot race another launch.
func reservePlaylistLaunch(svc *ServiceContext, pls *playlists.Playlist) bool {
	if svc.State.LauncherManager().TryBeginPlaylistLaunch(pls.FromPlaylistItem) {
		return true
	}
	log.Info().Str("playlist", pls.ID).Int("index", pls.Index).
		Msg("another launch is in progress, playlist update refused")
	if pls.EngineStarted {
		svc.AutoAdvance.ItemRefused(pls)
	}
	return false
}

// pausesAfterFailedItem reports whether a playlist item that ended in err left
// nothing playing, so the playlist should be paused. A busy refusal means
// another launch, often of this same item, is still in flight and owns the
// outcome. An item whose media started before a later command in it failed
// did launch: pausing would leave the playlist paused over its own game, and
// playing it again would relaunch what is already running.
func pausesAfterFailedItem(
	svc *ServiceContext, pls *playlists.Playlist, err error,
	mediaGen uint64, hadMedia bool, backgroundBefore *models.ActiveMedia,
) bool {
	if category, _ := runfailure.Classify(err); category == models.ErrorCategoryBusy {
		return false
	}
	if pls.Slot == mediaslot.Background {
		// Each background start publishes new media, so a value that is
		// still active and not the one from before the item ran is audio the
		// item started. A relaunch of the very track already playing keeps
		// the stored value and so still pauses; that needs an item that
		// restarts its own track and then fails a later command.
		after := svc.State.BackgroundMedia()
		return after == nil || after == backgroundBefore
	}
	gen, hasMedia := svc.State.ActiveMediaReadyGeneration()
	return !hasMedia || (hadMedia && gen == mediaGen)
}

// clearPlaylistSlot closes the playlist in one slot, stopping background
// playback with it.
func clearPlaylistSlot(svc *ServiceContext, slot string) {
	if slot == mediaslot.Background {
		if svc.PlaybackManager != nil {
			if err := svc.PlaybackManager.Stop(mediaslot.Background); err != nil {
				log.Warn().Err(err).Msg("failed to stop background playlist playback")
			}
		}
		svc.State.SetBackgroundPlaylist(nil)
		svc.State.SetBackgroundMedia(nil)
	} else {
		svc.State.SetActivePlaylist(nil)
	}
	svc.AutoAdvance.PlaylistChanged(slot)
}

// launchOvertaken reports whether a playlist update that launches something
// has been overtaken before its launch began: a stop came after the update was
// issued, or, for a move of the auto-advance engine, another update of its
// playlist did. The state the stop itself left, or the other update, stands.
func launchOvertaken(svc *ServiceContext, pls *playlists.Playlist) bool {
	if pls == nil || !pls.Playing {
		return false
	}
	if pls.EngineStarted {
		return svc.State.StopEpoch() > pls.StopSeq || !sameMove(openPlaylist(svc, pls.Slot), pls)
	}
	return pls.StopStamped && svc.State.UserStopSeq() > pls.StopSeq
}

// sameMove reports whether open is the playlist the move of pls stored, or a
// copy of it that only changed shuffle, repeat or rotation settings in place.
func sameMove(open, pls *playlists.Playlist) bool {
	return open == pls || (open != nil && pls.Move != 0 && open.Move == pls.Move)
}

// playlistMoveSeq numbers the moves that store a playlist.
var playlistMoveSeq atomic.Uint64

// commandStopsPrimaryNow reports whether cmd stops the running primary media
// itself, as opposed to queueing something that does later. Such a command
// has to wait for a launch in flight, or it finds nothing to stop and the
// launch then goes on to start what it was meant to end.
func commandStopsPrimaryNow(cmd gozapscript.Command) bool {
	if commandTargetsBackgroundSlot(cmd) {
		return false
	}
	switch cmd.Name {
	case gozapscript.ZapScriptCmdStop, gozapscript.ZapScriptCmdPlaylistStop, gozapscript.ZapScriptCmdPlaylistPause:
		return true
	case gozapscript.ZapScriptCmdLaunchSystem:
		return len(cmd.Args) == 1 && strings.EqualFold(cmd.Args[0], platforms.SystemMenu)
	default:
		return false
	}
}

func openPlaylist(svc *ServiceContext, slot string) *playlists.Playlist {
	if slot == mediaslot.Background {
		return svc.State.GetBackgroundPlaylist()
	}
	return svc.State.GetActivePlaylist()
}

// retargetReadersMove points an automatic move decided before the cards of
// a readers playlist changed at the playlist as it is now. The move holds the
// items it was decided from, so launched as it is it could start a card that
// was pulled, or put a pulled card back in the list. The item it moves from
// and the item it moves to are found again by script; a pulled source counts
// as the item the refresh moved on to, and a pulled target gives way to the
// next card still placed after it. It returns nil when no card is left.
func retargetReadersMove(active, move *playlists.Playlist) *playlists.Playlist {
	if active == nil || move == nil || !move.EngineStarted || move.Clear ||
		len(active.Readers) == 0 || active.ID != move.ID || sameScripts(move.Items, active.Items) {
		return move
	}
	if len(active.Items) == 0 || move.Index < 0 || move.Index >= len(move.Items) {
		return nil
	}
	next := *move
	next.Items = active.Items
	next.Original = active.Original
	next.EngineFromIndex = active.Index
	if from := move.EngineFromIndex; from >= 0 && from < len(move.Items) {
		if idx := playlists.LocateItem(active.Items, move.Items[from].ZapScript, -1); idx >= 0 {
			next.EngineFromIndex = idx
		}
	}
	next.Index = -1
	for i := range move.Items {
		target := move.Items[(move.Index+i)%len(move.Items)]
		if idx := playlists.LocateItem(active.Items, target.ZapScript, -1); idx >= 0 {
			next.Index = idx
			break
		}
	}
	if next.Index < 0 {
		next.Index = min(max(active.Index, 0), len(active.Items)-1)
	}
	return &next
}

func sameScripts(a, b []playlists.PlaylistItem) bool {
	return slices.EqualFunc(a, b, func(x, y playlists.PlaylistItem) bool {
		return x.ZapScript == y.ZapScript
	})
}

// engineMoveStillWanted reports whether a move the auto-advance engine decided
// on still applies to the playlist now open: the same playlist, on the same
// item, in the same state it was decided from, and with no stop of the media
// requested since.
func engineMoveStillWanted(svc *ServiceContext, move, active *playlists.Playlist) bool {
	if active == nil || active.ID != move.ID || active.Index != move.EngineFromIndex {
		return false
	}
	if move.EngineFromArmed {
		if !active.Armed {
			return false
		}
	} else if !active.Playing || active.PausedByFailure {
		return false
	}
	return svc.State.StopEpoch() <= move.StopSeq
}

// playlistMemoryFor returns the playlist memory commands use, nil when
// nothing is remembered, so a missing memory never reaches them as a typed nil.
func playlistMemoryFor(svc *ServiceContext) platforms.PlaylistMemory {
	if svc.PlaylistMemory == nil {
		return nil
	}
	return svc.PlaylistMemory
}

// storePlaylist makes pls the playlist of its slot as a new move, and tells
// the auto-advance engine, which drops any countdown that belonged to the one
// it replaced.
func storePlaylist(svc *ServiceContext, slot string, pls *playlists.Playlist) {
	pls.Move = playlistMoveSeq.Add(1)
	storePlaylistInPlace(svc, slot, pls)
}

// storePlaylistInPlace stores pls as a change to the playlist open now, one
// that launches nothing, so a launch begun for the open playlist is still the
// one wanted.
func storePlaylistInPlace(svc *ServiceContext, slot string, pls *playlists.Playlist) {
	if slot == mediaslot.Background {
		svc.State.SetBackgroundPlaylist(pls)
	} else {
		svc.State.SetActivePlaylist(pls)
	}
	svc.AutoAdvance.PlaylistChanged(slot)
}

func handlePlaylist(
	svc *ServiceContext,
	pls *playlists.Playlist,
	player audio.Player,
) {
	slot := mediaslot.Primary
	if pls != nil && pls.Slot != "" {
		var err error
		slot, err = mediaslot.Normalize(pls.Slot)
		if err != nil {
			log.Warn().Err(err).Str("slot", pls.Slot).Msg("ignoring playlist update with invalid slot")
			return
		}
	}
	activePlaylist := svc.State.GetActivePlaylist()
	if slot == mediaslot.Background {
		activePlaylist = svc.State.GetBackgroundPlaylist()
	}
	autoplay := svc.musicAutoplay.Load()
	fromAutoplay := autoplay.claim(pls)

	if pls != nil && pls.Intent != playlists.IntentNone {
		// A play or pause meets the playlist as it is now, so it cannot undo
		// a move, shuffle or repeat change that got here first.
		if pls = playlists.ApplyIntent(activePlaylist, pls); pls == nil {
			return
		}
	}

	if pls != nil && pls.EngineStarted {
		if pls = retargetReadersMove(activePlaylist, pls); pls == nil {
			log.Debug().Str("slot", slot).Msg("automatic playlist move dropped, no card is left on its readers")
			return
		}
	}

	if pls != nil && pls.EngineStarted && !engineMoveStillWanted(svc, pls, activePlaylist) {
		// The engine decided on this move from a playlist, or before a stop,
		// that has since changed, so the person who changed it got there first.
		log.Debug().Str("id", pls.ID).Str("slot", slot).Msg("automatic playlist move dropped, it was overtaken")
		return
	}

	if pls != nil && pls.EngineStarted {
		// Shuffle or repeat may have changed since the engine decided; the
		// move it makes is the one the playlist as it is now calls for.
		pls = autoadvance.ReconcileMove(activePlaylist, pls)
	}

	if pls != nil && !pls.EngineStarted && pls.Playing && pls.StopStamped && svc.State.UserStopSeq() > pls.StopSeq {
		// A stop came after this was issued and before its launch began. The
		// state the stop leaves, whether cleared, paused or re-armed, stands.
		log.Debug().Str("id", pls.ID).Str("slot", slot).Msg("playlist update dropped, a stop came after it")
		return
	}

	if pls != nil && pls.Playing && len(pls.Items) == 0 && len(pls.Readers) > 0 {
		// A readers playlist with no card placed has nothing to launch. It
		// waits instead: armed when it rotates on idle, paused otherwise, and
		// the first card placed fills it.
		if pls.Idle > 0 {
			pls = playlists.Rearm(*pls)
		} else {
			pls = playlists.Pause(*pls)
		}
	}

	switch {
	case pls == nil && slot == mediaslot.Primary && activePlaylist != nil && activePlaylist.Idle > 0:
		// A nil update means primary media was changed by something that is
		// not the playlist: a card or an app launched a game, or a held card
		// was taken away. That closes an ordinary playlist, but an idle
		// playlist exists to wait for the device to go quiet, so it goes back
		// to waiting with its items and position instead of disappearing.
		// Only an explicit Clear, such as playlist.stop, or another playlist
		// replacing it ends it.
		rearmed := playlists.Rearm(*activePlaylist)
		log.Info().Any("pls", playlistForLog(rearmed)).Msg("idle playlist re-armed after outside launch")
		storePlaylist(svc, slot, rearmed)
		return
	case pls == nil || pls.Clear:
		// request to clear playlist
		if activePlaylist != nil {
			log.Info().Str("slot", slot).Msg("clearing playlist")
			if pls != nil && pls.Completed {
				// It played to its end, so it starts over next time.
				svc.PlaylistMemory.Forget(activePlaylist)
			}
		}
		clearPlaylistSlot(svc, slot)
		return
	case pls.Reconfigure:
		// Only the rotation settings changed, such as the user choosing to stop
		// rotating: nothing is launched and the position and playback stay.
		if activePlaylist == nil || activePlaylist.ID != pls.ID || activePlaylist.DeckID != pls.DeckID {
			log.Debug().Str("id", pls.ID).Msg("playlist reconfiguration ignored; it is not the active playlist")
			return
		}
		reconfigured := *activePlaylist
		reconfigured.Advance = pls.Advance
		reconfigured.Idle = pls.Idle
		reconfigured.Countdown = pls.Countdown
		reconfigured.CountdownSet = pls.CountdownSet
		reconfigured.Armed = pls.Armed
		log.Info().Any("pls", playlistForLog(&reconfigured)).Msg("reconfiguring playlist in place")
		storePlaylistInPlace(svc, slot, &reconfigured)
		return
	case pls.Refresh:
		// The content of the active playlist changed underneath it, such as a
		// deck edited elsewhere: swap the items in and keep the position and
		// playback as they are.
		if activePlaylist == nil || activePlaylist.ID != pls.ID || activePlaylist.DeckID != pls.DeckID ||
			!slices.Equal(activePlaylist.Readers, pls.Readers) {
			log.Debug().Str("id", pls.ID).Msg("playlist refresh ignored; it is not the active playlist")
			return
		}
		if len(pls.Items) == 0 && len(activePlaylist.Readers) > 0 {
			// Every card was lifted from the readers the playlist follows. It
			// stays open, empty, so the next card placed fills it again; the
			// media running keeps running.
			emptied := *activePlaylist
			emptied.Name = pls.Name
			emptied.Items = nil
			emptied.Original = nil
			emptied.Index = 0
			log.Info().Any("pls", playlistForLog(&emptied)).Msg("refreshing readers playlist; no cards present")
			if len(activePlaylist.Items) > 0 {
				svc.AutoAdvance.ItemRemoved(slot, activePlaylist.ID, activePlaylist.Index)
			}
			storePlaylistInPlace(svc, slot, &emptied)
			return
		}
		if len(pls.Items) == 0 {
			// Everything was taken out of the deck elsewhere. Keeping an
			// empty playlist open would let a loop advance into an item
			// that is not there, so it closes instead.
			log.Info().Str("id", pls.ID).Str("slot", slot).Msg("clearing playlist; its deck is now empty")
			clearPlaylistSlot(svc, slot)
			return
		}
		refreshed, currentKept := refreshedPlaylist(activePlaylist, pls)
		log.Info().Any("pls", playlistForLog(refreshed)).Msg("refreshing playlist in place")
		if activePlaylist.Shuffled || len(activePlaylist.Readers) > 0 {
			if currentKept {
				svc.AutoAdvance.ItemMoved(slot, activePlaylist.ID, activePlaylist.Index, refreshed.Index)
			} else {
				// The item is gone and the index now names another one, so
				// nothing bound to the old item may follow it there.
				svc.AutoAdvance.ItemRemoved(slot, activePlaylist.ID, activePlaylist.Index)
			}
		}
		storePlaylistInPlace(svc, slot, refreshed)
		return
	case pls.ModeChange:
		// Shuffle or repeat changed on the playlist open now: nothing is
		// launched and the current item and playback stay.
		if activePlaylist == nil {
			log.Debug().Str("slot", slot).Msg("playlist mode change ignored; no playlist is open")
			return
		}
		changed, err := modeChangedPlaylist(activePlaylist, pls)
		if err != nil {
			log.Warn().Err(err).Str("slot", slot).Msg("playlist mode change ignored")
			return
		}
		log.Info().Any("pls", playlistForLog(changed)).Msg("changing playlist shuffle and repeat")
		svc.AutoAdvance.ItemMoved(slot, activePlaylist.ID, activePlaylist.Index, changed.Index)
		storePlaylistInPlace(svc, slot, changed)
		return
	case activePlaylist == nil:
		// new playlist loaded
		if pls.Playing && !reservePlaylistLaunch(svc, pls) {
			if fromAutoplay {
				autoplay.refused()
			}
			return
		}
		if pls.Slot == "" {
			pls.Slot = slot
		}
		storePlaylist(svc, slot, pls)
		if pls.Playing {
			log.Info().Any("pls", playlistForLog(pls)).Msg("setting new playlist, launching token")
			if slot == mediaslot.Background {
				svc.State.SetBackgroundAutoPaused(false)
			}
			if svc.BackgroundWG != nil {
				svc.BackgroundWG.Add(1)
			}
			go func() {
				if svc.BackgroundWG != nil {
					defer svc.BackgroundWG.Done()
				}
				runPlaylistLaunch(svc, pls, player)
			}()
		} else {
			log.Info().Any("pls", playlistForLog(pls)).Msg("setting new playlist")
		}
		return
	default:
		// active playlist updated
		if !pls.ForceRelaunch && !playlistNeedsUpdate(pls, activePlaylist) {
			if pls.ID != activePlaylist.ID {
				// A different playlist that opens on the item already playing
				// still has to take the slot, or every later playlist command
				// acts on the one it replaced. Nothing is launched: the media
				// it wants is the media running.
				if pls.Slot == "" {
					pls.Slot = slot
				}
				storePlaylist(svc, slot, pls)
				log.Info().Any("pls", playlistForLog(pls)).
					Msg("switching playlist, its current item is already playing")
				return
			}
			log.Debug().Msg("playlist current token unchanged, skipping")
			return
		}

		// A playlist paused by a failed launch never loaded its current item,
		// so whatever the playback manager holds is an earlier track; playing
		// it again retries the item instead.
		resumesPlayback := pls.Playing && !activePlaylist.Playing && !activePlaylist.PausedByFailure &&
			pls.Current() == activePlaylist.Current() &&
			svc.PlaybackManager != nil && svc.PlaybackManager.State(slot).Path != ""
		if pls.Playing && !resumesPlayback && !reservePlaylistLaunch(svc, pls) {
			if fromAutoplay {
				autoplay.refused()
			}
			return
		}
		if pls.Slot == "" {
			pls.Slot = slot
		}
		storePlaylist(svc, slot, pls)
		if pls.Playing {
			if resumesPlayback {
				log.Info().Any("pls", playlistForLog(pls)).Str("slot", slot).Msg("resuming playlist playback")
				if slot == mediaslot.Background {
					svc.State.SetBackgroundAutoPaused(false)
				}
				if err := svc.PlaybackManager.Resume(slot); err != nil {
					log.Warn().Err(err).Str("slot", slot).Msg("failed to resume playlist playback")
				}
				return
			}
			log.Info().Any("pls", playlistForLog(pls)).Msg("updating playlist, launching token")
			if slot == mediaslot.Background {
				svc.State.SetBackgroundAutoPaused(false)
			}
			if svc.BackgroundWG != nil {
				svc.BackgroundWG.Add(1)
			}
			go func() {
				if svc.BackgroundWG != nil {
					defer svc.BackgroundWG.Done()
				}
				runPlaylistLaunch(svc, pls, player)
			}()
		} else {
			if svc.PlaybackManager != nil && svc.PlaybackManager.State(slot).Path != "" {
				if err := svc.PlaybackManager.Pause(slot); err != nil {
					log.Warn().Err(err).Str("slot", slot).Msg("failed to pause playlist playback")
				}
			}
			log.Info().Any("pls", playlistForLog(pls)).Msg("updating playlist")
		}
		return
	}
}

// refreshedPlaylist returns active with the items and name of the refresh
// update, keeping its position, playback and repeat. A shuffled playlist takes
// the new items as its load order and shuffles them again, keeping its
// current item current. For a shuffled playlist it reports whether the
// current item is still in it; when it is not, the index is kept in range and
// names another item.
func refreshedPlaylist(active, update *playlists.Playlist) (refreshed *playlists.Playlist, currentKept bool) {
	next := *active
	next.Name = update.Name
	next.Items = update.Items
	if len(active.Items) == 0 {
		// An emptied readers playlist has no current item to keep; it starts
		// again from the first card.
		next.Index = 0
		if active.Shuffled {
			next.Shuffled = false
			next.Original = nil
			return playlists.SetShuffle(&next, true), false
		}
		return &next, false
	}
	if !active.Shuffled && len(active.Readers) > 0 {
		// Cards come and go from any slot, so the current item is followed by
		// what it is rather than where it sat. When its card was lifted, the
		// playlist moves to the first card after it that is still placed.
		current := active.Current()
		idx := playlists.LocateItem(update.Items, current.ZapScript, -1)
		if idx >= 0 {
			next.Index = idx
			return &next, true
		}
		for _, after := range active.Items[min(max(active.Index+1, 0), len(active.Items)):] {
			if idx = playlists.LocateItem(update.Items, after.ZapScript, -1); idx >= 0 {
				next.Index = idx
				return &next, false
			}
		}
		next.Index = min(max(active.Index, 0), len(next.Items)-1)
		return &next, false
	}
	if !active.Shuffled {
		next.Index = min(max(next.Index, 0), len(next.Items)-1)
		return &next, true
	}
	current := active.Current()
	idx := playlists.LocateItem(update.Items, current.ZapScript, -1)
	if idx < 0 {
		idx = slices.Index(update.Items, current)
	}
	next.Shuffled = false
	next.Original = nil
	next.Index = max(idx, 0)
	reshuffled := playlists.SetShuffle(&next, true)
	if idx < 0 {
		// The current item is gone; keep the position rather than jump to
		// whatever shuffled to the front.
		reshuffled.Index = min(max(active.Index, 0), len(reshuffled.Items)-1)
	}
	return reshuffled, idx >= 0
}

// modeChangedPlaylist returns active with the shuffle and repeat settings of
// a ModeChange update applied.
func modeChangedPlaylist(active, update *playlists.Playlist) (*playlists.Playlist, error) {
	changed := active
	if update.ShuffleSet {
		changed = playlists.SetShuffle(changed, update.Shuffle)
	}
	if update.Repeat != nil {
		var err error
		changed, err = playlists.SetRepeat(changed, *update.Repeat)
		if err != nil {
			return nil, fmt.Errorf("set playlist repeat: %w", err)
		}
	}
	if changed == active {
		// Nothing asked for; store a copy so the update is still a new value.
		copied := *active
		changed = &copied
	}
	return changed, nil
}

var (
	errEmptyToken     = errors.New("empty token")
	errLaunchPanicked = errors.New("token launch panicked")
)

// rejectOversizedToken drops a token whose script exceeds the length bound.
//
// This is the one point every source converges on — readers, the API, REST and
// the GMC proxy all reach the worker through the same channel — so bounding
// here covers the sources that have no validation of their own. It runs before
// the token is logged, redacted or stored, because each of those parses the
// text. Nothing is written to history: an over-long script is rejected, not
// recorded, matching the empty-token case above it.
func rejectOversizedToken(svc *ServiceContext, t *tokens.Token, err error) {
	log.Warn().Err(err).
		Str("source", t.Source).
		Int("length", len(t.Text)).
		Msg("rejecting token, script exceeds maximum length")
	t.Completion.Complete(err)
	reportRunFailure(svc, t, err, nil)
}

func processTokenQueue(
	svc *ServiceContext,
	itq <-chan *tokens.Token,
	player audio.Player,
) {
	for {
		select {
		case pls := <-svc.PlaylistQueue:
			handlePlaylist(svc, pls, player)
		case t := <-itq:
			if t == nil {
				log.Warn().Msg("ignoring nil token from token queue")
				continue
			}
			handleQueuedToken(svc, *t, player)
		case <-svc.State.GetContext().Done():
			log.Debug().Msg("exiting service worker via context cancellation")
			return
		}
	}
}

// handleQueuedToken runs preflight for one queued token and either rejects it
// or hands it to a launch goroutine. Every path completes t.Completion exactly
// once: preflight rejections complete here, everything else completes in
// launchQueuedToken. The worker itself never waits on execution.
func handleQueuedToken(
	svc *ServiceContext,
	t tokens.Token, //nolint:gocritic // single-use parameter in service function
	player audio.Player,
) {
	if t.ScanTime.IsZero() {
		// ignore empty tokens
		t.Completion.Complete(errEmptyToken)
		return
	}

	if lenErr := zapscript.ValidateScriptLength(t.Text); lenErr != nil {
		rejectOversizedToken(svc, &t, lenErr)
		return
	}

	log.Info().Msgf("processing token: %v", tokenForLog(&t))

	if t.Source == tokens.SourceAPI || t.Source == tokens.SourceGMC || t.Source == tokens.SourceRemote {
		// An app or a remote asking for something is a person at the device.
		svc.AutoAdvance.NoteUserActivity()
	}

	if err := svc.Platform.ScanHook(&t); err != nil {
		log.Error().Err(err).Msgf("error writing tmp scan result")
	}

	he := newTokenHistoryEntry(svc, &t)

	mappedValue, hasMapping := getMapping(svc.Config, svc.DB, svc.Platform, t)
	guardScannedToken(svc, &t, hasMapping)
	scriptText := t.Text
	if hasMapping {
		// The token's own text was bounded above, but the override that
		// replaces it was not: a config or platform mapping never reaches the
		// API's check. Reject before the parse below, and before history is
		// written, exactly as an over-long token is.
		if lenErr := zapscript.ValidateScriptLength(mappedValue); lenErr != nil {
			rejectOversizedToken(svc, &t, lenErr)
			return
		}
		scriptText = mappedValue
	}

	reader := gozapscript.NewParser(scriptText)
	script, parseErr := reader.ParseScript()
	if parseErr != nil {
		log.Debug().Err(parseErr).Msg("failed to parse script for playtime check")
		// Continue anyway - the error will be caught in runTokenZapScript
	}
	// The checks below decide what the run is allowed to do from what it
	// will run, so they see an included file's commands in its place.
	policy := script
	if parseErr == nil {
		policy.Cmds = zapscript.ExpandIncludes(svc.Platform, script.Cmds)
	}

	// The one place a token's traits are settled. Every token carrying script
	// text passes through here, and everything downstream reads this set
	// rather than deriving its own, so a token's traits cannot change once it
	// starts running.
	if parseErr == nil {
		t.Traits = tokens.ResolveTokenTraits(t.ReaderTraits, script.Traits)
		if !t.Traits.IsEmpty() {
			log.Info().Strs("traits", t.Traits.Names()).Msg("token declares traits")
		}
	}

	// A physical scan gets its feedback the instant the tag is read, before
	// the launch, so a tap feels immediate; a fail sound cuts it short if the
	// run fails quickly. A run request has no tag to acknowledge and its
	// caller is waiting on the result, so its success sound is held until the
	// script has actually succeeded.
	//
	// A script that changes the card's memory is not done with the tag until
	// the memory is written back, so its sound waits for that write.
	successSound := parseErr != nil || shouldPlayScanSuccessSound(&policy)
	var heldSound *heldScanSound
	if successSound && t.Source != tokens.SourceAPI {
		playSuccess := func() {
			path, enabled := svc.Config.SuccessSoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.SuccessSound, "success")
		}
		if parseErr == nil && scriptUsesCardMemory(&policy) {
			heldSound = newHeldScanSound(svc, playSuccess)
		} else {
			playSuccess()
		}
	}

	if parseErr == nil {
		switch preflight := handleNextActionPreflight(svc, &t, &script); preflight {
		case nextActionArmed:
			setHistoryOutcome(&he, nil)
			if histErr := svc.DB.UserDB.AddHistory(&he); histErr != nil {
				log.WithLevel(historyFailureLevel(histErr)).Err(histErr).Msg("error adding history")
			}
			// Arming the next action is this token's whole job, so it has
			// succeeded and a run request gets the sound it was held for.
			t.Completion.Complete(nil)
			heldSound.Play()
			if successSound && t.Source == tokens.SourceAPI {
				path, enabled := svc.Config.SuccessSoundPath(helpers.DataDir(svc.Platform))
				helpers.PlayConfiguredSound(player, path, enabled, assets.SuccessSound, "success")
			}
			return
		case nextActionInvalid, nextActionBlocked:
			preflightErr := state.ErrInvalidNextAction
			if preflight == nextActionBlocked {
				preflightErr = fmt.Errorf("%w: %s", zapscript.ErrCommandBlocked, script.Cmds[0].Name)
			}
			setHistoryOutcome(&he, preflightErr)
			if histErr := svc.DB.UserDB.AddHistory(&he); histErr != nil {
				log.WithLevel(historyFailureLevel(histErr)).Err(histErr).Msg("error adding history")
			}
			path, enabled := svc.Config.FailSoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.FailSound, "fail")
			t.Completion.Complete(preflightErr)
			reportRunFailure(svc, &t, preflightErr, nil)
			return
		case nextActionNone:
		}
	}

	// Check if any command in the script launches media
	hasMediaLaunchCmd := parseErr == nil && scriptHasMediaLaunchingCommand(&policy)

	// Media launches are gated on the device's own policies. Profile switch
	// commands still run while a profile is required — scanning a profile
	// card is how the device gets unparked — and a combo card that switches
	// profile before launching passes, because the switch activates a profile
	// before the launch command runs, or fails and aborts the whole script.
	if hasMediaLaunchCmd {
		limitReason, admitErr := launchAdmission(svc, scriptActivatesProfileBeforeLaunch(&policy))
		if admitErr != nil {
			if errors.Is(admitErr, state.ErrLaunchRequiresProfile) {
				log.Warn().Msg("profiles: launch blocked, no active profile and require_for_launch is set")

				path, enabled := svc.Config.FailSoundPath(helpers.DataDir(svc.Platform))
				helpers.PlayConfiguredSound(player, path, enabled, assets.FailSound, "fail")
			} else {
				log.Warn().Err(admitErr).Msg("playtime: launch blocked by limit")

				if limitReason != "" {
					notifications.PlaytimeLimitReached(svc.State.Notifications, models.PlaytimeLimitReachedParams{
						Reason: limitReason,
					})

					path, enabled := svc.Config.LimitSoundPath(helpers.DataDir(svc.Platform))
					helpers.PlayConfiguredSound(player, path, enabled, assets.LimitSound, "limit")
				}
			}

			// The refusal is the outcome; recording it cannot change it.
			t.Completion.Complete(admitErr)
			setHistoryOutcome(&he, admitErr)
			if histErr := svc.DB.UserDB.AddHistory(&he); histErr != nil {
				log.WithLevel(historyFailureLevel(histErr)).Err(histErr).Msg("error adding history")
			}
			reportRunFailure(svc, &t, admitErr, nil)
			return
		}
	} else {
		log.Debug().Msg("script contains no media-launching commands, bypassing playtime limit check")
	}

	// launch tokens in a separate thread
	runCtx := svc.State.GetContext()
	var scanCtx context.Context
	if t.Source != tokens.SourcePlaylist && parseErr == nil && scriptSupersedesEarlierScans(&policy) {
		scanCtx = svc.scans.supersede(runCtx)
	} else {
		scanCtx = svc.scans.current(runCtx)
	}

	if svc.BackgroundWG != nil {
		svc.BackgroundWG.Add(1)
	}
	go launchQueuedToken(withHeldScanSound(withScanContext(runCtx, scanCtx), heldSound), svc, t, &he, player,
		successSound && t.Source == tokens.SourceAPI)
}

// launchQueuedToken executes a token's ZapScript and records the outcome. The
// completion is delivered as soon as execution finishes so a waiting caller
// is not held behind sound playback or the history write.
func launchQueuedToken(
	runCtx context.Context,
	svc *ServiceContext,
	t tokens.Token, //nolint:gocritic // single-use parameter in service function
	he *database.HistoryEntry,
	player audio.Player,
	successSoundOnCompletion bool,
) {
	if svc.BackgroundWG != nil {
		defer svc.BackgroundWG.Done()
	}
	defer func() {
		// Execution panics are already turned into errors; this only guards
		// the bookkeeping that follows so it cannot take the process down.
		if r := recover(); r != nil {
			log.Error().Any("panic", r).Msg("recovered panic in token launch")
		}
	}()

	plsc := playlists.PlaylistController{
		Active:     svc.State.GetActivePlaylist(),
		Background: svc.State.GetBackgroundPlaylist(),
		Queue:      svc.PlaylistQueue,
	}

	installParent := scanContextFrom(runCtx)
	if installParent == nil {
		installParent = runCtx
	}
	installCtx, endRun := svc.runs.start(installParent, &t, liftStopsRun(svc, &t))
	err := runTokenZapScriptRecovering(withInstallContext(runCtx, installCtx), svc, t, plsc)
	endRun()

	// ErrRunZapScriptDisabled already logged its own Warn inside
	// runTokenZapScriptWithContext; treat it as the prior
	// silent-no-op success, not a launch failure, so a disabled
	// setting doesn't play a fail sound or record a failed
	// history entry.
	disabled := errors.Is(err, state.ErrRunZapScriptDisabled)
	failed := err != nil && !disabled
	if failed {
		logRunFailure(err, "error launching token")
	}

	setHistoryOutcome(he, err)

	// The script's result is the launch outcome, and it is final here: any
	// launch-side records that must precede it (such as a host's pending
	// session row) were written while the script ran. Reply now. The token
	// history entry only records that outcome and cannot change it, so it is
	// written afterwards on its own worker, and a failed write is logged
	// rather than reported; a caller that reads tokens.history straight after
	// the reply may briefly not see this run yet. The fail sound also follows
	// the reply, so the caller never waits on audio or the history write.
	t.Completion.Complete(err)
	recordTokenHistory(svc, he)

	if held := heldScanSoundFrom(runCtx); held != nil {
		if failed {
			held.Cancel()
		} else {
			held.Play()
		}
	}

	switch {
	case failed:
		path, enabled := svc.Config.FailSoundPath(helpers.DataDir(svc.Platform))
		helpers.PlayConfiguredSound(player, path, enabled, assets.FailSound, "fail")
		// Every other failure was reported where the script ran; a panic
		// never got back there.
		if errors.Is(err, errLaunchPanicked) {
			reportRunFailure(svc, &t, err, nil)
		}
	case err == nil && successSoundOnCompletion && !gameHasSound(svc):
		path, enabled := svc.Config.SuccessSoundPath(helpers.DataDir(svc.Platform))
		helpers.PlayConfiguredSound(player, path, enabled, assets.SuccessSound, "success")
	}
}

// gameHasSound reports whether a game is running that a sound from Core could
// leave silent. Core's own music shares its output with the sounds.
func gameHasSound(svc *ServiceContext) bool {
	if !platforms.HasExclusiveAudio(svc.Platform) {
		return false
	}
	media := svc.State.ActiveMedia()
	return media != nil && media.LauncherID != platforms.NativeAudioLauncherID
}

// newTokenHistoryEntry starts the history entry for a run of t; its outcome is
// filled in by setHistoryOutcome once the run is decided.
func newTokenHistoryEntry(svc *ServiceContext, t *tokens.Token) database.HistoryEntry {
	now := time.Now()
	systemUptime, uptimeErr := uptime.Get()
	if uptimeErr != nil {
		log.Warn().Err(uptimeErr).Msg("failed to get system uptime for history entry, using 0")
		systemUptime = 0
	}

	// Never store a bearer credential: history is readable by every client.
	historyText, historyData := zapscript.RedactToken(t.Text, t.Data)

	return database.HistoryEntry{
		ID:             uuid.New().String(),
		Time:           t.ScanTime,
		Type:           t.Type,
		TokenID:        t.UID,
		TokenValue:     historyText,
		TokenData:      historyData,
		Source:         t.Source,
		ReaderID:       t.ReaderID,
		ClockReliable:  helpers.IsClockReliable(now),
		BootUUID:       svc.State.BootUUID(),
		MonotonicStart: int64(systemUptime.Seconds()),
		CreatedAt:      now,
	}
}

// setHistoryOutcome records how the run ended. A failure stores the same
// client-safe category and message run.failed reports, so history never
// carries a path or token contents from the raw error. A run refused because
// ZapScript execution is disabled has always been recorded as a success.
func setHistoryOutcome(he *database.HistoryEntry, err error) {
	if err == nil || errors.Is(err, state.ErrRunZapScriptDisabled) {
		he.Success = true
		he.FailureCategory, he.FailureMessage = "", ""
		return
	}
	he.Success = false
	he.FailureCategory, he.FailureMessage = runfailure.Classify(err)
}

// recordTokenHistory writes a token's history entry after its outcome has
// been reported. Shutdown waits for it through BackgroundWG so the write lands
// before the database closes.
func recordTokenHistory(svc *ServiceContext, he *database.HistoryEntry) {
	if svc.BackgroundWG != nil {
		svc.BackgroundWG.Add(1)
	}
	go func() {
		if svc.BackgroundWG != nil {
			defer svc.BackgroundWG.Done()
		}
		ctx := context.Background()
		if svc.State != nil {
			ctx = svc.State.GetContext()
		}
		if histErr := writeTokenHistory(
			ctx, svc.DB.UserDB, he, tokenHistoryRetryDelays, sleepContext,
		); histErr != nil {
			log.WithLevel(historyFailureLevel(histErr)).Err(histErr).Msg("error adding history")
		}
	}()
}

// tokenHistoryRetryDelays are the waits before each retry of a token history
// write that lost the user database's write lock. Every attempt has already
// waited out SQLite's busy timeout, so a long maintenance write is the usual
// cause, and a short pause lets it finish.
var tokenHistoryRetryDelays = []time.Duration{250 * time.Millisecond, time.Second}

// writeTokenHistory adds a token history entry, retrying when another write
// held the lock past the busy timeout. Nothing waits on it, so retrying costs
// no caller anything. Retries stop once ctx is done, but the first attempt
// always runs so a write queued at shutdown still lands.
func writeTokenHistory(
	ctx context.Context,
	userDB database.UserDBI,
	he *database.HistoryEntry,
	retryDelays []time.Duration,
	sleep func(context.Context, time.Duration) error,
) error {
	started := time.Now()
	var inFlight []string
	for attempt := 0; ; attempt++ {
		err := userDB.AddHistory(he)
		sqliteErr, contended := database.LockContention(err)
		if !contended {
			return err //nolint:wrapcheck // the caller logs it as the history write failure
		}
		// Read while the holder is most likely still in there.
		if attempt == 0 {
			inFlight = database.UserDBCallsInFlight()
		}
		var sleepErr error
		if attempt < len(retryDelays) {
			sleepErr = sleep(ctx, retryDelays[attempt])
		}
		if attempt >= len(retryDelays) || sleepErr != nil {
			// A shutdown that ends the wait stays in the chain, so the
			// write is logged as cut off rather than as a lock failure.
			return fmt.Errorf("token history write [sqlite_code=%d sqlite_extended_code=%d "+
				"attempts=%d elapsed_ms=%d userdb_calls=%v]: %w",
				int(sqliteErr.Code), int(sqliteErr.ExtendedCode), attempt+1,
				time.Since(started).Milliseconds(), inFlight, errors.Join(err, sleepErr))
		}
	}
}

// sleepContext waits for d, returning ctx's error if it ends first.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // bare ctx.Err is the contract
	case <-timer.C:
		return nil
	}
}

// runTokenZapScriptRecovering runs the token's ZapScript and converts a panic
// into an error, so the token is still completed and recorded in history and
// the worker keeps serving the queue.
func runTokenZapScriptRecovering(
	runCtx context.Context,
	svc *ServiceContext,
	t tokens.Token, //nolint:gocritic // single-use parameter in service function
	plsc playlists.PlaylistController,
) error {
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error().Any("panic", r).Msg("recovered panic in token launch")
				err = fmt.Errorf("%w: %v", errLaunchPanicked, r)
			}
		}()
		err = runTokenZapScriptWithContext(runCtx, svc, t, plsc, nil, false)
	}()
	return err
}

// logRunFailure logs the failure a token or hook run ended with. A cancelled
// run is not a failure worth a warning. A command failure the command runner
// already logged, and an expected condition, stay at Warn so one fault is
// reported once rather than once per layer.
func logRunFailure(err error, msg string) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		log.Debug().Err(err).Msg(msg)
		return
	}
	if cmdErr, ok := errors.AsType[*runfailure.CommandError](err); ok && cmdErr.Logged {
		log.Warn().Err(err).Msg(msg)
		return
	}
	if zapscript.IsExpectedRunError(err) || zapscript.IsLoggedRunError(err) {
		log.Warn().Err(err).Msg(msg)
		return
	}
	log.Error().Err(err).Msg(msg)
}

// historyFailureLevel is the level a failed history write logs at. A write
// cut off by Core shutting down is expected, and a failing disk is a storage
// condition rather than a Core fault.
func historyFailureLevel(err error) zerolog.Level {
	if errors.Is(err, context.Canceled) {
		return zerolog.DebugLevel
	}
	return database.StorageFailureLevel(err)
}

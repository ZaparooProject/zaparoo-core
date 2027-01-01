/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/internal/crashdump"
	"github.com/ZaparooProject/zaparoo-core/v2/internal/telemetry"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/bluetooth"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/groovyproxy"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/memrelease"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/romm"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/artwork"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/decks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/discovery"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/memtune"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playheartbeat"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlistmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/remote"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/google/uuid"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	backupShutdownWarningAfter  = 30 * time.Second
	backupShutdownHardDeadline  = 2 * time.Minute
	startupMediaIdleQuietWindow = 5 * time.Second
	startupMediaIdleMaximumWait = 300 * time.Second
	// updateConfirmDelay is how long an updated version has to stay up before its
	// update is committed. Long enough to catch a build that starts and then dies
	// on its first real work, short enough that recovery files do not fill storage.
	updateConfirmDelay = 30 * time.Second
)

// StartResult holds the return values from Start.
type StartResult struct {
	Stop             func() error
	StopContext      func(context.Context) error
	Done             <-chan struct{}
	RestartRequested func() bool
	// Launching reports whether a launch holds the launch lock or a playlist
	// item launch has not finished.
	Launching func() bool
	// Err reports a terminal service error after Done closes; nil while running.
	Err func() error
}

// uiRendererFor picks who draws global UI events. An embedded start uses only
// the host's renderer, never one the platform happens to implement: the host
// owns the screen, and a nil host renderer leaves drawing to API clients.
func uiRendererFor(pl platforms.Platform, opts *EmbeddedOptions) uievents.Renderer {
	if opts != nil {
		return opts.Renderer
	}
	if renderer, ok := pl.(uievents.Renderer); ok {
		return renderer
	}
	return nil
}

// hostLocalizer returns the language the host renderer draws events in: the
// language picked in the TUI config in configDir, or English when glyphs says
// the renderer's font cannot draw it. It is read for every event, so a
// language picked in the TUI applies without a restart.
func hostLocalizer(configDir string, glyphs func() i18n.CanDraw) func() *i18n.Localizer {
	return func() *i18n.Localizer {
		tag := config.ReadTUILanguage(configDir)
		if tag == "" {
			return nil
		}
		if glyphs != nil {
			tag = i18n.DrawableLanguage(tag, glyphs())
		}
		return i18n.LoadOrEnglish(tag)
	}
}

func resumeAndScheduleStartupMediaWork(
	ctx context.Context,
	scheduler *idle.Scheduler,
	db *database.Database,
	resumeIndexing func() bool,
	runDeferred func(context.Context, bool),
) {
	// Interrupted indexing is recovery work. Resume it synchronously; API
	// activity must not postpone visible database progress.
	resumeStarted := resumeIndexing()
	scheduler.Schedule(
		ctx,
		"startup-media-work",
		startupMediaIdleQuietWindow,
		startupMediaIdleMaximumWait,
		func(taskCtx context.Context) {
			if db == nil || db.MediaDB == nil {
				log.Warn().Msg("skipping deferred startup media work: media database is nil")
				return
			}
			runDeferred(taskCtx, resumeStarted)
		},
	)
}

func waitForBackupShutdown(
	coordinator *backupsvc.Coordinator,
	warningAfter time.Duration,
	hardDeadline time.Duration,
) error {
	hardCtx, cancelHard := context.WithTimeout(context.Background(), hardDeadline)
	defer cancelHard()
	warningCtx, cancelWarning := context.WithTimeout(hardCtx, warningAfter)
	err := coordinator.Shutdown(warningCtx)
	cancelWarning()
	if err == nil {
		return nil
	}
	log.Warn().Err(err).Msg("backup operation still stopping; delaying service teardown")
	if waitErr := coordinator.Shutdown(hardCtx); waitErr != nil {
		return fmt.Errorf("waiting for backup operation before teardown: %w", waitErr)
	}
	return nil
}

// recoverInterruptedMediaDBRecreate repairs the 2.16 failure state where a
// recreated database lost its reindex intent before indexing persisted a status.
// A non-empty persisted slug cache plus a blank, never-generated, empty database
// is durable evidence that an indexed database existed before it was replaced.
func recoverInterruptedMediaDBRecreate(mediaDB database.MediaDBI, slugCacheLoaded bool) bool {
	if mediaDB == nil || !slugCacheLoaded {
		return false
	}

	status, err := mediaDB.GetIndexingStatus()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check indexing status for interrupted database recreation")
		return false
	}
	if status != "" {
		return false
	}

	lastGenerated, err := mediaDB.GetLastGenerated()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check generation time for interrupted database recreation")
		return false
	}
	if !lastGenerated.IsZero() {
		return false
	}

	hasMedia, err := mediaDB.HasAnyMedia()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check media rows for interrupted database recreation")
		return false
	}
	if hasMedia {
		return false
	}

	mediaDB.TrackBackgroundOperation()
	defer mediaDB.BackgroundOperationDone()

	if err := mediaDB.SetIndexingStatus(mediadb.IndexingStatusPending); err != nil {
		log.Error().Err(err).Msg("failed to restore reindex intent for empty recreated media database")
		return false
	}

	log.Warn().Msg("detected empty media database with stale search cache; resuming interrupted rebuild")
	if err := mediaDB.RebuildSlugSearchCache(); err != nil {
		log.Warn().Err(err).Msg("failed to clear stale slug search cache after interrupted rebuild")
	} else if err := mediaDB.PersistSlugSearchCache(); err != nil {
		log.Warn().Err(err).Msg("failed to remove stale persisted slug search cache after interrupted rebuild")
	}
	return true
}

func rebuildStartupSlugSearchCache(mediaDB database.MediaDBI, slugCacheLoaded bool) {
	if mediaDB == nil || slugCacheLoaded {
		return
	}
	indexingStatus, statusErr := mediaDB.GetIndexingStatus()
	if statusErr != nil {
		log.Warn().Err(statusErr).Msg("failed to get indexing status before slug cache rebuild")
		return
	}
	if indexingStatus == mediadb.IndexingStatusRunning || indexingStatus == mediadb.IndexingStatusPending {
		log.Debug().Str("status", indexingStatus).Msg("skipping slug search cache rebuild during indexing")
		return
	}

	mediaDB.TrackBackgroundOperation()
	defer mediaDB.BackgroundOperationDone()
	if cacheErr := mediaDB.RebuildSlugSearchCache(); cacheErr != nil {
		log.Warn().Err(cacheErr).Msg("failed to build slug search cache")
		return
	}
	if persistErr := mediaDB.PersistSlugSearchCache(); persistErr != nil {
		log.Warn().Err(persistErr).
			Msg("failed to persist slug search cache after startup rebuild")
	}
}

type drainCallbackRegistrar interface {
	SetDrainCallback(slot string, fn func(natural bool))
	SetDecodeFailureCallback(slot string, fn func())
}

func ownedByNativeAudio(media *models.ActiveMedia) bool {
	return media != nil && media.LauncherID == platforms.NativeAudioLauncherID
}

// clearNativeAudioPrimaryMedia clears active media once native audio has stopped
// on the primary slot. Another launcher may have taken over active media while the
// track was still playing (e.g. a game started outside Zaparoo); only clear it if
// native audio still owns it. The ownership check and the clear are one atomic
// step, so a lifecycle tracker publishing another launcher's media in between
// is left alone.
func clearNativeAudioPrimaryMedia(svc *ServiceContext) {
	svc.State.ClearActiveMediaIf(ownedByNativeAudio)
}

// finishNativeAudioPrimaryMedia reports the natural end of a primary track to
// state, under the same ownership rule as clearNativeAudioPrimaryMedia.
func finishNativeAudioPrimaryMedia(svc *ServiceContext) {
	svc.State.FinishActiveMediaIf(ownedByNativeAudio)
}

// stopNativeAudioPrimaryMedia runs an explicit stop of native audio on the
// primary slot and clears the active media it owned. Native audio has no OS
// process, so no platform tracker notices the stop, and the drain callback only
// fires for tracks that end on their own. The media stop gate is held across
// both steps: launches publish active media under the read side of that gate,
// so a track launched while this runs cannot have its state wiped by a stop
// that was meant for its predecessor.
func stopNativeAudioPrimaryMedia(ctx context.Context, svc *ServiceContext, stop func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := svc.State.AcquireMediaStop(ctx)
	if err != nil {
		return fmt.Errorf("wait for in-flight media launch: %w", err)
	}
	defer release()

	// Only native audio's own media is stopped here; recording against a game
	// that happens to be active would mislabel the game's later exit.
	cancelStop := func() {}
	if ownedByNativeAudio(svc.State.ActiveMedia()) {
		cancelStop = svc.State.RecordMediaStop(models.MediaStopReasonStopped)
	}
	if err := stop(); err != nil {
		cancelStop()
		return err
	}
	clearNativeAudioPrimaryMedia(svc)
	return nil
}

// stopAbandonedNativeAudio stops native-audio playback that a launch started
// before a stop overtook it. The launch published no media, so the stop paths
// that look for published media never reach the playback.
func stopAbandonedNativeAudio(svc *ServiceContext, media *models.ActiveMedia) {
	if media.LauncherID != platforms.NativeAudioLauncherID || svc.PlaybackManager == nil {
		return
	}
	if err := svc.PlaybackManager.Stop(mediaslot.Primary); err != nil {
		log.Warn().Err(err).Msg("failed to stop native audio that a stop overtook")
	}
}

func wireNativeAudioDrainCallbacks(pm drainCallbackRegistrar, svc *ServiceContext) {
	pm.SetDrainCallback(mediaslot.Primary, func(natural bool) {
		if !natural {
			return
		}
		if media := svc.State.ActiveMedia(); ownedByNativeAudio(media) {
			svc.Positions.Finished(media.Path)
		}
		finishNativeAudioPrimaryMedia(svc)
	})
	pm.SetDrainCallback(mediaslot.Background, func(natural bool) {
		if !natural {
			return
		}
		// The engine sees this as the end of the bound track and moves the
		// background playlist on.
		// A drain that arrives after other media took the slot must not clear
		// that media, or the engine would move on from a track still playing.
		svc.State.ClearBackgroundMediaIf(ownedByNativeAudio, models.MediaStopReasonFinished)
	})
	pm.SetDecodeFailureCallback(mediaslot.Background, func() {
		skipUndecodableBackgroundTrack(svc)
	})
}

// skipUndecodableBackgroundTrack carries music on past a track that stopped
// because it failed to decode: the slot is cleared, and the playlist moves to
// the next item the way it does for a track that cannot launch. It pauses
// the playlist instead when there is nowhere to go.
func skipUndecodableBackgroundTrack(svc *ServiceContext) {
	pls := svc.State.GetBackgroundPlaylist()
	svc.State.ClearBackgroundMediaIf(ownedByNativeAudio, models.MediaStopReasonStopped)
	if pls == nil || !pls.Playing {
		return
	}
	next, ok := playlists.SkipFailed(*pls)
	if !ok {
		if svc.State.PausePlaylistIfCurrent(mediaslot.Background, pls) {
			log.Info().Str("playlist", pls.ID).Msg("background track failed to decode, playlist paused")
			svc.AutoAdvance.PlaylistChanged(mediaslot.Background)
		}
		return
	}
	log.Info().Str("playlist", pls.ID).Int("index", pls.Index).
		Msg("background track failed to decode, skipping it")
	go func() {
		select {
		case svc.PlaylistQueue <- next:
		case <-svc.State.GetContext().Done():
		}
	}()
}

// wirePlaybackNotifier has the notifier hear of every native-audio playback
// change and of every media start, so media.playback follows both.
func wirePlaybackNotifier(pm playbackChangeRegistrar, st *state.State, notifier *playbackNotifier) {
	pm.SetChangeCallback(notifier.Signal)
	st.AddMediaObserver(notifier)
}

// resumeBackgroundAfterMediaStop resumes auto-paused background music when primary
// media stops. Runs synchronously from the media-stop hook so that launch-path code
// running after a SetActiveMedia(nil) observes the resumed state.
func resumeBackgroundAfterMediaStop(svc *ServiceContext) {
	// Music that was to start on boot while a game ran starts now instead.
	svc.musicAutoplay.Load().mediaStopped()
	if svc.State.ReplacingForLaunch() {
		// The media was stopped to make way for a launch, whose media keeps
		// the music paused. The launch resumes it if nothing replaces it.
		return
	}
	resumeAutoPausedBackground(svc)
}

// resumeBackgroundIfNoMedia resumes auto-paused background music when no
// primary media is active, for a launch that stopped the media before it and
// then put nothing in its place.
func resumeBackgroundIfNoMedia(svc *ServiceContext) {
	if svc.State.ActiveMedia() != nil {
		return
	}
	resumeAutoPausedBackground(svc)
}

// resumeBackgroundAtMenu resumes auto-paused background music when the
// platform is back at its menu with nothing running. A core opened without a
// game publishes no media, so leaving it never stops any.
func resumeBackgroundAtMenu(svc *ServiceContext) {
	if svc.State.ReplacingForLaunch() {
		// The menu showed between one core and the next a launch is loading.
		return
	}
	svc.musicAutoplay.Load().mediaStopped()
	resumeBackgroundIfNoMedia(svc)
}

// resumeAutoPausedBackground resumes background music if it was paused for
// primary media rather than by the user.
func resumeAutoPausedBackground(svc *ServiceContext) {
	if svc.PlaybackManager == nil || !svc.State.BackgroundAutoPaused() {
		return
	}
	if resumeErr := svc.PlaybackManager.Resume(mediaslot.Background); resumeErr != nil {
		log.Warn().Err(resumeErr).Msg("failed to resume background audio after game stop")
		return
	}
	svc.State.SetBackgroundAutoPaused(false)
}

// Start brings the service up and resolves any update still waiting on this
// boot to prove itself.
//
// The wrapper around startService exists for the failure path. Most of the platforms
// this runs on have no supervisor, so a version that cannot start is not
// restarted by anything: the device is simply gone until someone reflashes it.
// Routing every way startService can fail through one deferred hook puts the previous
// version back and reports ErrRolledBack, and the caller re-execs into it
// rather than exiting.
func Start(
	pl platforms.Platform,
	cfg *config.Instance,
) (res *StartResult, err error) {
	return startWith(
		pl,
		cfg,
		updater.RunStartupWatchdog,
		startService,
	)
}

func startWith(
	pl platforms.Platform,
	cfg *config.Instance,
	runWatchdog func(context.Context, string, string) error,
	initialize func(platforms.Platform, *config.Instance) (*StartResult, error),
) (res *StartResult, err error) {
	log.Info().Msgf("version: %s", config.AppVersion)
	useragent.SetPlatform(pl.ID())

	// A host that replaces the executable itself has no pending update to
	// resolve or roll back. A failed start is still released or reported below.
	selfUpdate := !pl.Settings().DisableSelfUpdate
	dataDir := helpers.DataDir(pl)

	// Deliberately before config, databases and network are touched: the
	// failure this exists to catch is a binary that cannot reach any of them.
	// It has its own context because st.GetContext does not exist yet.
	if selfUpdate {
		if watchdogErr := runWatchdog(context.Background(), dataDir, config.AppVersion); watchdogErr != nil {
			if errors.Is(watchdogErr, updater.ErrRolledBack) ||
				errors.Is(watchdogErr, updater.ErrRollbackStateUncertain) {
				return nil, fmt.Errorf("resolving a pending update: %w", watchdogErr)
			}
			log.Error().Err(watchdogErr).Msg("could not resolve a pending update, continuing startup")
		}
	}

	res, err = initialize(pl, cfg)
	if err == nil {
		return res, nil
	}

	if selfUpdate {
		// The updater gets first refusal on a failed start. Check before rolling
		// back, because a rollback restores the previous binary and this process
		// then has to exit so that binary runs — staying up would leave Core
		// serving in front of a binary that is no longer installed.
		updatePending := updater.HasUnresolvedUpdate(dataDir, config.AppVersion)

		// Only does anything when this boot is the first one after an update.
		if rollbackErr := updater.RollBackFailedStart(
			context.Background(), dataDir, config.AppVersion,
		); rollbackErr != nil {
			return nil, fmt.Errorf("%w: %w", rollbackErr, err)
		}
		if updatePending {
			return nil, err
		}
	}

	// The listener is already bound, so Core can stay alive and explain
	// itself — but only where that is better than exiting. Where a restart is
	// the recovery, exiting is what lets the supervisor perform it.
	var failure *startupFailureError
	if errors.As(err, &failure) {
		if failure.startingAgainCanHelp() {
			failure.release()
			return nil, err
		}
		return failure.enter()
	}

	return nil, err
}

func startService(
	pl platforms.Platform,
	cfg *config.Instance,
) (*StartResult, error) {
	return startServiceWithOptions(pl, cfg, nil)
}

func startServiceWithOptions(
	pl platforms.Platform,
	cfg *config.Instance,
	opts *EmbeddedOptions,
) (*StartResult, error) {
	// Embedded hosts own process-wide crash output and telemetry.
	if opts == nil {
		previousCrash, crashErr := crashdump.Start(helpers.DataDir(pl), config.AppVersion)
		if crashErr != nil {
			log.Warn().Err(crashErr).Msg("could not initialize persistent crash capture")
		}
		telemetry.ReportCrash(previousCrash)
	}

	// A config file created outside Core can lack a device ID. The service
	// daemon owns device identity (TUI/CLI processes only read it), so
	// mint and persist one before anything reads it. Save generates a
	// UUID whenever the ID is empty.
	if cfg.DeviceID() == "" {
		if err := cfg.Save(); err != nil {
			log.Error().Err(err).Msg("failed to persist generated device id")
		}
	}

	// Generate boot UUID for this session (for timestamp healing on MiSTer)
	bootUUID := uuid.New().String()
	log.Info().Msgf("boot session UUID: %s", bootUUID)

	var player audio.Player
	if opts != nil {
		player = opts.Audio
	} else {
		player = audio.NewMalgoPlayer()
	}
	player.SetVolume(float64(cfg.AudioVolume()) / 100.0)
	audio.SetOutputDeviceSource(cfg.AudioDevice)
	platformSettings := pl.Settings()
	playbackManager := audio.NewLongformPlaybackManager(platformSettings.ResourceConstrained)
	playbackManager.SetTrackMetaLimit(methods.MediaImageMaxBytes(pl))
	playbackManager.SetMidiSoundFontSource(func() string {
		return cfg.MidiSoundFontPath(helpers.DataDir(pl))
	})
	playbackManager.SetNormalizeSource(cfg.AudioNormalize)

	ns := make(chan models.Notification, state.NotificationQueueSize) // notification queue (source)
	st := state.NewStateWithNotifications(pl, bootUUID, ns)           // global state
	st.SetTokenRedactor(zapscript.RedactToken)
	if copier, ok := pl.(platforms.SourceFileCopier); ok {
		playbackManager.SetFileResolver(sourceTrackResolver(
			st.GetContext(), copier, filepath.Join(platformSettings.TempDir, sourceTracksDir),
		))
	}
	if opts != nil {
		stopParentWatch := context.AfterFunc(opts.Context, st.StopService)
		go func() {
			<-st.GetContext().Done()
			stopParentWatch()
		}()
	}

	// Create and start notification broker to broadcast to all consumers.
	// Coalesceable methods collapse bursts to latest state for slow consumers.
	// UI state publishes directly to broker so source-queue pressure cannot drop it.
	notifBroker := broker.NewBroker(
		st.GetContext(), ns,
		models.NotificationMediaIndexing,
		models.NotificationUIChanged,
		models.NotificationUIUpdated,
		models.NotificationDeviceChanged,
		models.NotificationDeviceBluetooth,
		models.NotificationPlaylistsChanged,
		// Merged per slot through the notification's coalesce key, so one
		// slot's latest playback never replaces the other's.
		models.NotificationMediaPlayback,
	)
	notifBroker.Start()

	// The Bluetooth manager only touches the adapter while the BLE
	// transport is enabled. It is built here so the device monitor can
	// pause its advertising while the user scans for or pairs a
	// controller, and started below so the API can register for it.
	bleManager := bluetooth.NewManager(cfg)
	if pl.Settings().DisableBluetooth {
		bleManager = bluetooth.NewDisabledManager(cfg)
	}

	deviceMonitor := newDeviceMonitor(pl, cfg, notifBroker.Publish, bleManager.SetAdvertisingPaused)
	st.SetDeviceMonitor(deviceMonitor)

	uiRenderer := uiRendererFor(pl, opts)
	uiEvents := uievents.New(clockwork.NewRealClock(), uiRenderer, func(payload models.UIStateResponse) {
		notifications.UIChanged(notifBroker.Publish, payload)
	})
	uiEvents.SetUpdatePublisher(func(event *models.UIEvent) {
		notifications.UIUpdated(notifBroker.Publish, event)
	})
	uiEvents.SetHostLocalizer(hostLocalizer(helpers.ConfigDir(pl), uievents.RendererGlyphs(uiRenderer)))
	st.SetUIEvents(uiEvents)
	cleanupOwned := false
	preStarted := false
	defer func() {
		if !cleanupOwned {
			st.StopService()
			if preStarted {
				if stopErr := pl.Stop(); stopErr != nil {
					log.Warn().Err(stopErr).Msg("platform cleanup after startup failure")
				}
			}
			uiEvents.Shutdown()
			notifBroker.Stop()
		}
	}()

	// Bind the API listener before anything that can fail slowly or fatally.
	// Every channel Core normally uses to reach a user sits behind the
	// databases being open or the API listening, and database work happens
	// before both, so without this a slow migration or a refused database has
	// nowhere to be reported.
	// An embedding host supplies its own listener and reports startup itself,
	// so no startup server runs there; its methods accept a nil receiver.
	var startupServer *api.StartupServer
	if opts == nil {
		var startupErr error
		startupServer, startupErr = api.NewStartupServer(st.GetContext(), cfg)
		if startupErr != nil {
			// No listener means no page to explain anything on, so there is
			// nothing to stay alive for.
			api.LogBindFailure(startupErr)
			st.StopService()
			return nil, fmt.Errorf("api startup failed: %w", startupErr)
		}
	}
	// A standalone startup failure carries the bound listener and the live
	// service state to startWith, which releases them or stays up to report.
	// An embedding host gets the plain error and the deferred cleanup instead.
	startupFailure := func(stopPlatform bool, headline, detail string, cause error) error {
		if opts != nil {
			return cause
		}
		cleanupOwned = true
		return newStartupFailure(pl, st, startupServer, stopPlatform, headline, detail, cause)
	}

	itq := make(chan *tokens.Token)       // input token queue
	lsq := make(chan softwareTokenUpdate) // launch software queue
	plq := make(chan *playlists.Playlist) // playlist event queue
	cfq := make(chan chan error)          // launch guard confirm queue
	lgcq := make(chan struct{}, 1)        // launch guard cancellation queue
	backgroundWG := &sync.WaitGroup{}

	setupStarted := time.Now()
	startupServer.SetStartingDetail("Preparing folders and configuration.")
	err := setupEnvironment(pl)
	if err != nil {
		log.Error().Err(err).Msg("error setting up environment")
		return nil, startupFailure(
			false,
			"Zaparoo could not start",
			"Zaparoo could not set up its folders. Check that its storage is present and writable.",
			err,
		)
	}
	log.Debug().Dur("duration", time.Since(setupStarted)).Msg("setup environment completed")

	log.Info().Msg("running platform pre start")
	preStartStarted := time.Now()
	startupServer.SetStartingDetail("Starting platform support.")
	err = pl.StartPre(cfg)
	if err != nil {
		log.Error().Err(err).Msg("platform start pre error")
		// Not stopping the platform: StartPre failed partway, so its
		// counterpart has nothing well-defined to undo. preStarted stays
		// false for the same reason, so the cleanup deferred above leaves the
		// platform alone too.
		return nil, startupFailure(
			false,
			"Zaparoo could not start",
			"Zaparoo could not start platform support for this device.",
			fmt.Errorf("platform start pre failed: %w", err),
		)
	}
	preStarted = true
	log.Debug().Dur("duration", time.Since(preStartStarted)).Msg("platform pre start completed")

	log.Info().Msg("opening databases")
	databaseStarted := time.Now()
	startupServer.SetStartingDetail("Opening databases.")
	// Opening a database is fast. Upgrading one is not: a media database
	// migration on a 229k-item library took 2m14s (#1372), and saying so up
	// front would tell every ordinary start, which finishes in about a second,
	// to expect minutes. Say it only once a migration is actually running.
	restoreReporter := database.SetMigrationReporter(migrationStartupReporter(startupServer, func() {
		opts.phase("migrating")
	}))
	db, mediaDBReset, err := makeDatabase(st.GetContext(), pl)
	restoreReporter()
	if err != nil {
		log.WithLevel(database.StartupFailureLevel(err)).Err(err).Msg("error opening databases")
		headline, detail := describeDatabaseStartupFailure(pl, err)
		return nil, startupFailure(true, headline, detail, err)
	}
	log.Debug().Dur("duration", time.Since(databaseStarted)).Msg("databases opened")
	if finisher, ok := pl.(platforms.StartPreFinisher); ok {
		finishStarted := time.Now()
		if finishErr := finisher.FinishStartPre(); finishErr != nil {
			log.Error().Err(finishErr).Msg("platform start pre error")
			closeDatabase(db)
			return nil, startupFailure(
				true,
				"Zaparoo could not start",
				"Zaparoo could not start platform support for this device.",
				fmt.Errorf("platform start pre failed: %w", finishErr),
			)
		}
		log.Debug().Dur("duration", time.Since(finishStarted)).Msg("platform pre start finished")
	}
	backupManager := backupsvc.NewManager(cfg, pl, db).WithCoordinator(st.BackupCoordinator())
	if recoveryErr := backupManager.RecoverRestore(st.GetContext()); recoveryErr != nil {
		closeDatabase(db)
		return nil, startupFailure(
			true,
			"Zaparoo could not start",
			"Zaparoo could not finish restoring a backup that was interrupted.",
			fmt.Errorf("recovering interrupted backup restore: %w", recoveryErr),
		)
	}
	playHeartbeatPath := filepath.Join(helpers.DataDir(pl), playheartbeat.FileName)
	closeHangingMediaHistoryOnStartup(db, afero.NewOsFs(), playHeartbeatPath)
	// Before the API starts, so no request reads an image mid-move and the
	// thumbnail cache opens in its new folder.
	migrateImageStorage(st.GetContext(), afero.NewOsFs(), helpers.DataDir(pl),
		cfg.ImageDir(helpers.DataDir(pl)), db.MediaDB)
	deckTagger := decks.NewTagger(&decks.ResolveDeps{
		MediaDB: db.MediaDB,
		UserDB:  db.UserDB,
		Cfg:     cfg,
		LaunchersForSystem: func(systemID string) []platforms.Launcher {
			return helpers.GlobalLauncherCache.GetLaunchersBySystem(systemID)
		},
	}, func(deckID string) {
		notifications.DecksChanged(st.Notifications, models.DecksChangedNotification{
			DeckID: deckID, Action: models.DecksChangedUpdated,
		})
	})
	db.DeckTags = deckTagger
	db.OnMediaUserFlagsChanged = func(systemID, path string, data *database.MediaUserData) {
		notifications.MediaTagsChanged(st.Notifications, models.MediaTagsChangedNotification{
			System: systemID, Path: path, Tags: data.UserTags(),
		})
	}
	db.UserImages = methods.NewUserImages(pl)
	mediaUserReconcile := newMediaUserReconciler(db)
	db.MediaUserData = mediaUserReconcile

	// Initialize inbox service for system notifications
	log.Info().Msg("initializing inbox service")
	st.SetInbox(inbox.NewService(db.UserDB, st.Notifications))
	methods.SetIndexingInbox(st.Inbox())

	// Display readers render cover art from Core's own media metadata, so give
	// them a way to reach it now the database is open.
	st.SetArtworkSource(artwork.New(pl, cfg, db, st.ActiveProfile))

	if mediaDBReset != nil {
		notifyMediaDBSchemaReset(st, mediaDBReset.userDataLost, mediaDBReset.corrupt)
	}
	notifyUserDBRecovery(st, db.UserDBRecovery)

	// Initialize profiles and restore the persisted active profile before
	// the limits manager starts, so limit checks see the right profile.
	log.Info().Msg("initializing profiles service")
	profilesSvc := profiles.NewService(db, st)
	if restoreErr := profilesSvc.RestoreOnBoot(); restoreErr != nil {
		log.Error().Err(restoreErr).Msg("error restoring active profile")
	}

	// The kiosk lock is loaded once the active profile is known, and before
	// anything that serves requests or reads cards is started.
	kioskLock := setupKiosk(st, db, pl, profilesSvc)

	// Initialize playtime limits system (always create for runtime enable/disable)
	log.Info().Msg("initializing playtime limits")
	limitsManager := playtime.NewLimitsManager(db, pl, cfg, clockwork.NewRealClock(), player)
	limitsResolver := profiles.NewLimitsResolver(cfg, st)
	limitsResolver.SetProfileLookup(db.UserDB.GetProfile)
	limitsManager.SetLimitsProvider(limitsResolver)
	limitsManager.SetBeforeExitHook(st.RunBeforeExitHook)
	limitsManager.SetMediaStopRecorder(st.RecordMediaStop)
	limitsManager.Start(notifBroker, st.Notifications)
	// Restore session state from history so session limits survive restarts within
	// the cooldown window. Must run after CloseHangingMediaHistory (called above)
	// and after the active profile is restored, so the session is judged
	// against the right profile's limits.
	limitsManager.RestoreSessionFromHistory(time.Now())
	// Restore granted extensions after the session, so a session-scoped
	// grant is only reinstated when the session it belongs to came back.
	limitsManager.RestoreExtensions(time.Now())
	// Take any play finished before the restart, such as a game closed
	// above after a crash, off the time banks. After the extensions, so
	// play under a day waiver is still free.
	limitsManager.FoldBanks()
	if limitsResolver.PlaytimeLimitsEnabled() {
		limitsManager.SetEnabled(true)
	}

	// Data swapping: on platforms with the capability, profile switches
	// also swap profile-scoped data (saves, save states). The boot
	// reconcile runs after profile and session restore so a game already
	// running across a service restart defers the swap until it stops.
	var dataSwapper platforms.ProfileDataSwapper
	if swapper, ok := pl.(platforms.ProfileDataSwapper); ok {
		dataSwapper = swapper
	}
	dataSwap := profiles.NewDataSwapCoordinator(cfg, st, dataSwapper)
	dataSwap.Start(notifBroker, st.Notifications)
	profilesSvc.SetDataSwap(dataSwap)
	dataSwap.Reconcile()
	if watcher, ok := pl.(platforms.ProfileDataWatcher); ok && dataSwapper != nil {
		watcher.WatchProfileData(st.GetContext(), dataSwap.Reconcile)
	}

	// LauncherCache is the pointer to the shared cache, assigned before the
	// background Initialize below fills it. Readers wait for that to finish.
	svc := &ServiceContext{
		Platform:            pl,
		Config:              cfg,
		LauncherCache:       helpers.GlobalLauncherCache,
		State:               st,
		DB:                  db,
		Profiles:            profilesSvc,
		LimitsManager:       limitsManager,
		PlaybackManager:     playbackManager,
		UI:                  uiEvents,
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       plq,
		ConfirmQueue:        cfq,
		LaunchGuardCancel:   lgcq,
		ResolvedLaunchGuard: make(chan *resolvedLaunchConfirmation),
		BackgroundWG:        backgroundWG,
	}
	svc.launchIndicator = newLaunchIndicator(pl, clockwork.NewRealClock())
	if store, ok := db.UserDB.(database.PlaylistMemoryStore); ok {
		svc.PlaylistMemory = playlistmemory.New(store, func() string {
			if profile := st.ActiveProfile(); profile != nil {
				return profile.ProfileID
			}
			return ""
		})
		svc.PlaylistMemory.Start()
		svc.Positions = playlistmemory.NewPositionTracker(svc.PlaylistMemory, playbackManager, st.ActiveMedia, nil)
		svc.Positions.Start()
	}
	svc.ArcadeCards = newArcadeCards(svc, afero.NewOsFs(), clockwork.NewRealClock(), backupManager, player)
	if arcadeErr := svc.ArcadeCards.Start(); arcadeErr != nil {
		log.Error().Err(arcadeErr).Msg("error restoring arcade card files left by the last session")
	}
	st.AddMediaObserver(svc.ArcadeCards)
	playlistNotify := newPlaylistNotifier(st, notifBroker.Publish)
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		playlistNotify.run(st.GetContext())
	}()
	// Every stored playlist reaches the memory, when there is one, and the
	// notifier. Both only queue work, so neither holds up the state lock.
	st.SetPlaylistObserver(func(slot string, pls *playlists.Playlist) {
		svc.PlaylistMemory.PlaylistChanged(slot, pls)
		playlistNotify.Signal()
	})
	// The queue worker is the only writer of the playlists, so an API
	// request to change one is handed to it.
	st.SetPlaylistRequester(func(ctx context.Context, pls *playlists.Playlist) error {
		select {
		case plq <- pls:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("queue playlist update: %w", ctx.Err())
		case <-st.GetContext().Done():
			return fmt.Errorf("queue playlist update: %w", st.GetContext().Err())
		}
	})
	wireNativeAudioDrainCallbacks(playbackManager, svc)
	playbackNotify := newPlaybackNotifier(func(slot string) *models.ActiveMediaResponse {
		env := requests.RequestEnv{
			Context:         st.GetContext(),
			Platform:        pl,
			Config:          cfg,
			State:           st,
			Database:        db,
			LauncherCache:   helpers.GlobalLauncherCache,
			PlaybackManager: playbackManager,
		}
		return methods.ActiveMediaEntry(&env, slot)
	}, playbackManager, queueNotification(st.GetContext(), st.Notifications))
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		playbackNotify.run(st.GetContext())
	}()
	wirePlaybackNotifier(playbackManager, st, playbackNotify)
	svc.AutoAdvance = startAutoAdvance(svc, rendersPickers(pl, opts))

	// Set up media readiness and the OnMediaStart hook.
	st.SetOnMediaStartHook(func(media *models.ActiveMedia, gen uint64) {
		startMediaReadyProbe(svc, media, gen)
		if script := cfg.LaunchersOnMediaStart(); script != "" {
			if hookErr := runHook(svc, "on_media_start", script, nil, nil); hookErr != nil {
				logHookError(hookErr, "on_media_start")
			}
		}
	})

	st.SetBeforeExitHook(func() {
		runBeforeExitHook(svc)
	})

	// Resume background music when a game quits, but only if we auto-paused it.
	st.SetOnLaunchAbandoned(func(media *models.ActiveMedia) {
		stopAbandonedNativeAudio(svc, media)
	})

	st.SetOnMediaStopHook(func() {
		resumeBackgroundAfterMediaStop(svc)
		select {
		case svc.LaunchGuardCancel <- struct{}{}:
		default:
		}
	})

	log.Info().Msg("loading mapping files")
	mappingsStarted := time.Now()
	err = cfg.LoadMappings(filepath.Join(helpers.DataDir(pl), config.MappingsDir))
	if err != nil {
		log.Error().Err(err).Msgf("error loading mapping files")
	}
	log.Debug().Dur("duration", time.Since(mappingsStarted)).Msg("mapping files loaded")

	log.Info().Msg("loading custom launchers")
	launchersStarted := time.Now()
	err = cfg.LoadCustomLaunchers(filepath.Join(helpers.DataDir(pl), config.LaunchersDir))
	if err != nil {
		if errors.Is(err, config.ErrCustomLauncherUnknownFields) || errors.Is(err, config.ErrCustomLauncherInvalid) {
			log.Warn().Err(err).Msg("error loading custom launchers")
		} else {
			log.Error().Err(err).Msg("error loading custom launchers")
		}
	}
	log.Debug().Dur("duration", time.Since(launchersStarted)).Msg("custom launchers loaded")

	// Launcher probing can be slow (a host may inspect installed apps and
	// emulator cores), so it runs beside the API rather than ahead of it.
	// Readers of the cache wait for it to finish instead of seeing it empty.
	log.Info().Msg("initializing launcher cache")
	launcherCache := helpers.GlobalLauncherCache
	launcherCache.BeginInitialize()
	nativeAudioLauncher := platforms.NativeAudioLauncher(
		playbackManager,
		st.SetBackgroundMedia,
		func(ctx context.Context, stop func() error) error {
			return stopNativeAudioPrimaryMedia(ctx, svc, stop)
		},
		func(path string) (time.Duration, time.Duration) {
			return svc.PlaylistMemory.ResumeAt(systemdefs.SystemAudio, path)
		},
	)
	launcherCacheDone := make(chan struct{})
	go func() {
		defer close(launcherCacheDone)
		launcherCacheStarted := time.Now()
		launcherCache.Initialize(pl, cfg, nativeAudioLauncher, romm.NewLauncher(pl))
		log.Debug().Dur("duration", time.Since(launcherCacheStarted)).Msg("launcher cache initialized")
	}()

	// Resource-constrained platforms, and hosts that ask for it, pace indexing
	// and scraping so UI, API, reader, and audio work gets regular CPU time.
	// Active media can impose the stronger light/heavy throttle or full pause
	// through these same pausers.
	indexPauser := syncutil.NewPauser()
	scrapePauser := syncutil.NewPauser()
	if backgroundThrottled(platformSettings) {
		indexPauser.SetBaselineThrottle(syncutil.ThrottleBackground)
		scrapePauser.SetBaselineThrottle(syncutil.ThrottleBackground)
	}
	backupPauser := syncutil.NewPauser()

	discoveryService := discovery.New(cfg)

	bleManager.Start()

	// Set up the idle scheduler before API startup so the in-flight
	// counter is wired through the very first request.
	idleSched := idle.New()

	log.Info().Msg("starting API service")
	apiReady := make(chan error, 1)
	apiDone := make(chan error, 1)
	// Queues runs from here, but only works them after StartPost.
	clientHookRunner := newClientHooks(svc)
	go func() {
		listenerOptions := api.ListenerOptions{Bluetooth: bleManager, ClientEvents: clientHookRunner}
		if opts != nil {
			listenerOptions.Listener = opts.Listener
			listenerOptions.APIKeys = opts.APIKeys
			listenerOptions.Network = opts.Network
			if opts.OnNetwork != nil {
				listenerOptions.OnNetwork = func(port int) {
					opts.OnNetwork(port, discovery.ResolveInstanceName(cfg))
				}
			}
		}
		apiDone <- api.StartWithListener(
			listenerOptions, pl, cfg, st, itq, cfq, db, limitsManager, profilesSvc,
			notifBroker, player, playbackManager, indexPauser, scrapePauser,
			backupPauser, idleSched, apiReady, startupServer,
		)
	}()

	apiReadyStarted := time.Now()
	if apiErr := <-apiReady; apiErr != nil {
		discoveryService.Stop()
		bleManager.Stop()
		// Launcher probing uses the platform; let it finish before stopping it.
		<-launcherCacheDone
		if stopErr := pl.Stop(); stopErr != nil {
			log.Warn().Msgf("error stopping platform after API startup failure: %s", stopErr)
		}
		preStarted = false
		if apiDoneErr := <-apiDone; apiDoneErr != nil {
			log.Debug().Err(apiDoneErr).Msg("API service returned after startup failure")
		}
		limitsManager.Stop()
		svc.AutoAdvance.Stop()
		svc.Positions.Stop()
		svc.PlaylistMemory.Stop()
		svc.ArcadeCards.Stop()
		dataSwap.Stop()
		closeDatabase(db)
		return nil, fmt.Errorf("api startup failed: %w", apiErr)
	}
	log.Debug().Dur("duration", time.Since(apiReadyStarted)).Msg("API service reported ready")
	// The tag tables are built on first use, so the launcher process and
	// startup up to here skip them. Build them as soon as the API is up, so
	// a scan that arrives during the rest of startup finds them ready.
	backgroundWG.Go(tags.Prewarm)

	if opts == nil {
		log.Info().Msg("starting mDNS discovery service")
		if discoveryErr := discoveryService.Start(); discoveryErr != nil {
			log.Warn().Err(discoveryErr).Msg("mDNS discovery initialization failed")
		}
		cfg.OnChange(config.ChangeDiscovery, func() {
			if reconfigureErr := discoveryService.Reconfigure(); reconfigureErr != nil {
				log.Warn().Err(reconfigureErr).Msg("mDNS discovery reconfiguration failed")
			}
		})
	}

	// Recover before resuming persisted media work. A running status may be stale after
	// a crash, while the sidecar marker remains authoritative and must win.
	checkAndRecoverCorruptMediaDB(pl, cfg, db, st, indexPauser)
	methods.RestoreQueuedMediaWork(db)
	checkAndResumeScraping(pl, cfg, db, st, scrapePauser)

	// Active gameplay pauses indexing through indexPauser independently of the
	// API-idle scheduler used for lower-priority startup maintenance.
	resumeAndScheduleStartupMediaWork(
		st.GetContext(),
		idleSched,
		db,
		func() bool {
			if db == nil || db.MediaDB == nil {
				log.Warn().Msg("skipping startup index resume: database is nil")
				return false
			}
			return checkAndResumeIndexing(pl, cfg, db, st, indexPauser)
		},
		func(_ context.Context, resumeStarted bool) {
			if db == nil || db.MediaDB == nil {
				log.Warn().Msg("skipping startup media work: media database is nil")
				return
			}

			// Recover a corrupt media database before any other startup work reads it,
			// so cache loads and resume checks operate on the fresh DB.
			checkAndRecoverCorruptMediaDB(pl, cfg, db, st, indexPauser)

			var tagCacheLoaded, slugCacheLoaded bool
			if db.MediaDB != nil {
				tagCacheStarted := time.Now()
				loaded, loadErr := db.MediaDB.LoadCachedTagCache()
				if loadErr != nil {
					log.Warn().Err(loadErr).Msg("failed to load cached tag cache from disk")
				}
				log.Debug().
					Bool("loaded", loaded).
					Dur("duration", time.Since(tagCacheStarted)).
					Msg("cached tag cache load completed")
				tagCacheLoaded = loaded

				slugCacheStarted := time.Now()
				loaded, loadErr = db.MediaDB.LoadCachedSlugSearchCache()
				if loadErr != nil {
					log.Warn().Err(loadErr).Msg("failed to load cached slug search cache from disk")
				}
				log.Debug().
					Bool("loaded", loaded).
					Dur("duration", time.Since(slugCacheStarted)).
					Msg("cached slug search cache load completed")
				slugCacheLoaded = loaded
			}

			if recoverInterruptedMediaDBRecreate(db.MediaDB, slugCacheLoaded) {
				slugCacheLoaded = false
				if inboxSvc := st.Inbox(); inboxSvc != nil {
					if inboxErr := inboxSvc.Add("Media database rebuild resumed",
						inbox.WithBody("A previous media database rebuild was interrupted. Full media indexing "+
							"will resume automatically; keep the device powered until it completes."),
						inbox.WithSeverity(inbox.SeverityWarning),
						inbox.WithCategory(inbox.CategoryMediaDBInterruptedRebuild),
					); inboxErr != nil {
						log.Warn().Err(inboxErr).Msg("failed to add inbox message about resumed media database rebuild")
					}
				}
				// This legacy recovery path depends on loading the persisted slug cache,
				// so it cannot be detected by the immediate startup check above.
				resumeStarted = checkAndResumeIndexing(pl, cfg, db, st, indexPauser)
			}

			runMediaDBStartupMaintenance(st.GetContext(), db.MediaDB, indexPauser, tagCacheLoaded)
			if resumeStarted {
				deferMediaWriteRetry(mediaWriteRetryOptimization)
			} else if checkAndResumeOptimization(db, st.Notifications, indexPauser) {
				// A failed optimization revealed a corrupt database; rebuild it now
				// rather than waiting for the next startup.
				checkAndRecoverCorruptMediaDB(pl, cfg, db, st, indexPauser)
			}

			// Rebuild the slug search cache (synchronous) before kicking off the
			// browse-cache self-heal. Both are heavy DB readers; running them
			// concurrently on a large library saturates the 2-connection pool and
			// starves foreground browse (observed as 30 s browse timeouts on wake).
			// Serializing them keeps a connection free for browsing throughout.
			rebuildStartupSlugSearchCache(db.MediaDB, slugCacheLoaded)
			// Loading and rebuilding the caches leaves their build
			// garbage and SQLite's read buffers behind.
			memrelease.Release("startup media caches")

			// Recover a stale/absent browse cache so large libraries stay browsable
			// without waiting for a full reindex to finish. Runs after the resume
			// checks so it can see whether indexing was actually (re)started, and
			// after the slug rebuild so the two don't contend for the connection pool.
			checkAndHealBrowseCache(st.GetContext(), db, st.Notifications, indexPauser)
		},
	)

	// Defer non-critical "run eventually" work to the idle scheduler so it
	// doesn't compete with the launcher's first request for the single
	// ARM core, the SQLite file lock, or the network. Each of these has a
	// 300 s hard cap so they still run on a saturated system.
	//
	// These all write to the user database, so they run one after another in a
	// single task: started together they queued on its one write lock along
	// with token history, and the losers failed with "database is locked".
	// The backup goes first so it is taken before retention prunes anything.
	// Pre-warming goes last because it first waits on the network.
	//
	// Retention then repeats daily so devices that stay up for weeks don't
	// grow their history and inbox tables until the next restart.
	idleSched.Schedule(
		st.GetContext(), "userdb-maintenance",
		userDBMaintenanceQuietWindow, userDBMaintenanceMaxWait,
		func(ctx context.Context) {
			runInSequence(ctx,
				func(context.Context) {
					ensureUserDBBackup(db)
				},
				func(ctx context.Context) {
					runUserDBRetention(ctx, cfg, pl, db)
				},
				func(ctx context.Context) {
					zapscript.PreWarmZapLinkHostsContext(ctx, db, helpers.WaitForInternetContext)
				},
			)
		},
	)
	startUserDBRetentionScheduler(st.GetContext(), cfg, pl, db, idleSched, backgroundWG)
	playSyncRequests := make(chan struct{}, 1)
	requestPlaySync := func() {
		select {
		case playSyncRequests <- struct{}{}:
		default:
		}
	}
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		deckTagger.Run(st.GetContext())
	}()
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		mediaUserReconcile.Run(st.GetContext())
	}()
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		watchMediaHistoryBackfill(st.GetContext(), notifBroker, cfg, db, indexPauser, requestPlaySync)
	}()
	backupMediaStopped := make(chan struct{}, 1)
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		watchMediaStoppedForBackup(st.GetContext(), notifBroker, backupMediaStopped)
	}()
	startRemoteBackupScheduler(
		st.GetContext(), cfg, pl, db, st, idleSched, backupPauser, playSyncRequests, backupMediaStopped,
		backgroundWG,
	)
	startLibrarySyncScheduler(
		st.GetContext(), cfg, pl, db, st, idleSched, backupPauser, notifBroker, backgroundWG,
	)
	startUpdaterScheduler(st.GetContext(), cfg, pl, db, st, idleSched, backgroundWG)
	startDeviceMonitor(st.GetContext(), deviceMonitor, backgroundWG)
	go watchGameForIndexPause(st.GetContext(), notifBroker, st, cfg, st.Notifications, db.MediaDB, indexPauser)
	go watchDecksForPlaylistRefresh(st.GetContext(), notifBroker, svc)
	go watchDisplayNotices(st.GetContext(), notifBroker, st.ListReaders)
	// Joined before plq closes: a refresh in flight sends on it.
	backgroundWG.Go(func() { watchReadersForPlaylistRefresh(st.GetContext(), notifBroker, svc) })
	go watchGameForScrapePause(st.GetContext(), notifBroker, st, cfg, st.Notifications, scrapePauser)
	go watchGameForBackupPause(st.GetContext(), notifBroker, st, cfg, st.Notifications, backupPauser)
	go watchForCorruptMediaDBRecovery(
		st.GetContext(), notifBroker, pl, cfg, db, st, indexPauser, scrapePauser,
	)

	log.Info().Msg("starting publishers")
	publisherNotifications, _ := notifBroker.Subscribe(100)
	activePublishers, cancelPublisherFanOut, publisherFanOutDone := startPublishers(st, cfg, publisherNotifications)
	cfg.OnChange(config.ChangePublishers, activePublishers.rebuild)

	kioskHost := newKioskHostSync(kioskLock, pl, clockwork.NewRealClock(), db)
	kioskMediaStarted, _ := notifBroker.Subscribe(8, models.NotificationStarted)
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		kioskHost.run(st.GetContext(), kioskMediaStarted)
	}()
	kioskIdle := newKioskIdleReset(kioskLock, pl, clockwork.NewRealClock(),
		func() bool { return st.ActiveMedia() != nil },
		func() bool { return kioskIdleStop(svc) })
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		kioskIdle.run(st.GetContext())
	}()

	// Start media history tracking
	log.Info().Msg("starting media history listener")
	playHeartbeat := playheartbeat.NewWriter(afero.NewOsFs(), playHeartbeatPath)
	historyTracker := &mediaHistoryTracker{
		st:              st,
		cfg:             cfg,
		db:              db,
		clock:           clockwork.NewRealClock(),
		heartbeat:       playHeartbeat,
		requestPlaySync: requestPlaySync,
		historyFinished: limitsManager.FoldBanks,
	}
	if recorder, ok := pl.(platforms.MediaHistoryRecorder); ok {
		historyTracker.recordedElsewhere = recorder.RecordsHistory
	}
	historyNotifications, _ := notifBroker.Subscribe(100, models.NotificationStarted, models.NotificationStopped)
	historyListenDone := make(chan struct{})
	go func() {
		defer close(historyListenDone)
		historyTracker.listen(historyNotifications)
	}()
	log.Info().Msg("starting media history PlayTime updater")
	historyUpdateDone := make(chan struct{})
	go func() {
		defer close(historyUpdateDone)
		historyTracker.updatePlayTime(st.GetContext())
	}()

	// MiSTer shares its ARM side with other programs; see memtune.
	if pl.ID() == ids.Mister && db != nil && db.MediaDB != nil {
		memtune.Start(st.GetContext(), func() bool {
			return activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone ||
				db.MediaDB.IsOptimizing()
		})
	}

	// Start clock reliability monitor for timestamp healing (MiSTer NTP sync)
	log.Info().Msg("starting clock reliability monitor")
	clockMonitorDone := make(chan struct{})
	go func() {
		defer close(clockMonitorDone)
		monitorClockAndHealTimestamps(st.GetContext(), db, bootUUID)
	}()

	if cfg.GmcProxyEnabled() {
		log.Info().Msg("starting GroovyMiSTer GMC Proxy service")
		backgroundWG.Add(1)
		go func() {
			defer backgroundWG.Done()
			groovyproxy.Start(cfg, st, itq)
		}()
	}

	log.Info().Msg("starting reader manager")
	readerManagerDone := make(chan struct{})
	go func() {
		defer close(readerManagerDone)
		readerManager(svc, itq, make(chan readers.Scan), player, nil)
	}()

	restoreOpenPlaylists(svc, player)

	log.Info().Msg("starting input token queue manager")
	processTokenQueueDone := make(chan struct{})
	go func() {
		defer close(processTokenQueueDone)
		processTokenQueue(svc, itq, player)
	}()

	doneCh := make(chan struct{})
	startupFinished := make(chan struct{})
	var terminalErr error
	cleanupOwned = true
	go func() {
		<-st.GetContext().Done()
		<-startupFinished
		log.Info().Msg("service context cancelled, running cleanup")
		if !platformSettings.DisableSelfUpdate {
			if shutdownErr := updater.RecordCleanShutdown(helpers.DataDir(pl), config.AppVersion); shutdownErr != nil {
				log.Warn().Err(shutdownErr).Msg("could not record clean shutdown during update confirmation")
			}
		}
		if backupErr := waitForBackupShutdown(
			st.BackupCoordinator(), backupShutdownWarningAfter, backupShutdownHardDeadline,
		); backupErr != nil {
			log.Error().Err(backupErr).Msg("backup operation did not stop cleanly")
		}
		uiEvents.Shutdown()
		indexPauser.Resume()
		scrapePauser.Resume()

		// Where a long track got is saved before its playback goes away.
		svc.Positions.Stop()
		if stopErr := playbackManager.Stop(mediaslot.Primary); stopErr != nil {
			log.Warn().Err(stopErr).Msg("error stopping primary playback during cleanup")
		}
		if stopErr := playbackManager.Stop(mediaslot.Background); stopErr != nil {
			log.Warn().Err(stopErr).Msg("error stopping background playback during cleanup")
		}

		discoveryService.Stop()
		cancelPublisherFanOut()
		<-publisherFanOutDone
		activePublishers.stop()
		<-launcherCacheDone
		if stopErr := pl.Stop(); stopErr != nil {
			log.Warn().Msgf("error stopping platform: %s", stopErr)
		}
		if apiErr := <-apiDone; apiErr != nil {
			terminalErr = fmt.Errorf("API service stopped: %w", apiErr)
			log.Error().Err(apiErr).Msg("API service stopped with error")
		}
		bleManager.Stop()
		limitsManager.Stop()
		svc.AutoAdvance.Stop()
		dataSwap.Stop()
		notifBroker.Stop()
		<-historyListenDone
		<-historyUpdateDone
		if closeErr := playHeartbeat.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("error closing play heartbeat")
		}
		<-clockMonitorDone
		<-processTokenQueueDone
		<-readerManagerDone
		backgroundWG.Wait()
		svc.PlaylistMemory.Stop()
		svc.ArcadeCards.Stop()
		// Wait for idle-scheduled tasks (history retention, zaplink prune,
		// etc.) before closing the database so an in-flight task can't
		// race with closeDatabase.
		idleSched.Wait()
		close(plq)
		close(lsq)
		close(itq)
		close(cfq)
		closeDatabase(db)

		// On platforms that log to a tmpfs so routine logging does not hit
		// storage during gameplay, this is the last chance to put the log
		// somewhere it survives a reboot.
		helpers.PersistLog(pl)

		log.Info().Msg("service cleanup completed")
		close(doneCh)
	}()

	if recorder, ok := pl.(platforms.MediaHistoryRecorder); ok {
		recorder.SetMediaHistoryHooks(platforms.MediaHistoryHooks{
			ActiveProfileID: func() string {
				if profile := st.ActiveProfile(); profile != nil {
					return profile.ProfileID
				}
				return ""
			},
			Changed: func() {
				notifications.MediaHistoryChanged(st.Notifications)
				requestPlaySync()
			},
		})
	}

	if notifier, ok := pl.(platforms.MenuReporter); ok {
		notifier.SetOnReturnToMenu(func() { resumeBackgroundAtMenu(svc) })
	}

	if reporter, ok := pl.(platforms.SleepReporter); ok {
		reporter.SetOnSleepChanged(newSleepPause(svc).changed)
	}

	log.Info().Msg("running platform post start")
	err = pl.StartPost(st.GetContext(), cfg, st.LauncherManager(), st.ActiveMedia, st.SetActiveMedia, db, idleSched)
	if err != nil {
		close(startupFinished)
		log.Error().Err(err).Msg("platform post start error")
		st.StopService()
		<-doneCh
		return nil, fmt.Errorf("platform start post failed: %w", err)
	}
	if err = st.GetContext().Err(); err != nil {
		close(startupFinished)
		<-doneCh
		return nil, fmt.Errorf("service stopped during startup: %w", err)
	}
	log.Info().Msg("platform post start completed, service fully initialized")
	// StartPost sets platform fields that commands reach into, and the API
	// takes clients before it, so no client hook may run until it returns.
	backgroundWG.Go(func() { clientHookRunner.run(st.GetContext()) })
	if pl.ID() == ids.Mister {
		backgroundWG.Go(func() { importScreenshotArtwork(st.GetContext(), pl, db.MediaDB) })
	}

	// A separate MethodMap instance from the one api.StartWithReady builds
	// internally: remote's allowlist (pkg/service/remote/allowlist.go) never
	// references the pairing methods api.Start registers on its own map
	// after construction, so the two registries can't diverge in a way that
	// matters here. Deliberately after StartPost: StartPost sets platform
	// fields (e.g. p.ctx, p.setActiveMedia on MiSTer) that a dispatched
	// launch or non-hidden mister.script operation reaches into, so the
	// remote poller must not be able to dispatch anything before they exist.
	remote.Start(st.GetContext(), &remote.Deps{
		Platform: svc.Platform, Config: svc.Config, State: svc.State, DB: svc.DB,
		Profiles: svc.Profiles, PlaybackManager: svc.PlaybackManager, UI: svc.UI,
		ConfirmQueue: svc.ConfirmQueue, PlaylistQueue: svc.PlaylistQueue,
		IndexPauser: indexPauser, ScrapePauser: scrapePauser, BackupPauser: backupPauser,
		Methods:     api.NewMethodMap(),
		LibraryHint: svc.State.NotifyLibraryHint, PipeState: svc.State.SetLibraryPipeState,
		LaunchAdmission: func() error { return remoteLaunchAdmission(svc) },
		RunZapScript: func(
			runCtx context.Context, token tokens.Token, plsc playlists.PlaylistController,
			exprEnv *gozapscript.ArgExprEnv, inHookContext bool,
		) error {
			// A remote operation is card text to a locked device.
			svc.State.Kiosk().GuardToken(&token)
			return runTokenZapScriptWithContext(runCtx, svc, token, plsc, exprEnv, inHookContext)
		},
	}, backgroundWG)

	// A rollback finishes before there is a database to post to and then
	// re-execs, so this is the first point at which the user can be told about
	// one. It is deliberately after StartPost: a boot that still fails after
	// here rolls back and restores the database, which would take the message
	// with it.
	if !platformSettings.DisableSelfUpdate {
		updater.ReportLastUpdate(helpers.DataDir(pl), st.Inbox())

		backgroundWG.Add(1)
		go func() {
			defer backgroundWG.Done()
			confirmPendingUpdate(st, helpers.DataDir(pl))
		}()
	}

	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		// Every start records itself, whatever is configured, so a later
		// start in the same boot is not mistaken for the first. The answer
		// is taken once and shared by everything that asks.
		firstBootStart, bootErr := isFirstServiceStartForBoot(svc.Platform)
		if cfg.AudioMusicAutoplay() {
			switch {
			case bootErr != nil:
				log.Warn().Err(bootErr).Msg("skipping music autoplay: failed to detect boot state")
			case !firstBootStart:
				log.Debug().Msg("skipping music autoplay: Core already started during this boot")
			default:
				autoplay := newMusicAutoplay(svc, func(ctx context.Context) {
					select {
					case <-launcherCacheDone:
					case <-ctx.Done():
						return
					}
					waitForServiceReady(svc)
				})
				svc.musicAutoplay.Store(autoplay)
				backgroundWG.Add(1)
				go func() {
					defer backgroundWG.Done()
					autoplay.run(st.GetContext())
				}()
			}
		}
		runConfiguredServiceHooks(svc, firstBootStart, bootErr)
	}()

	stopContext := func(ctx context.Context) error {
		st.StopService()
		select {
		case <-doneCh:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	close(startupFinished)
	return &StartResult{
		Stop:             func() error { return stopContext(context.Background()) },
		StopContext:      stopContext,
		Done:             doneCh,
		RestartRequested: st.RestartRequested,
		Launching:        st.LauncherManager().Launching,
		Err: func() error {
			select {
			case <-doneCh:
				return terminalErr
			default:
				return nil
			}
		},
	}, nil
}

// confirmPendingUpdate commits an update once the version it installed has run
// for a while without falling over. Shutting down before then proves nothing, so
// the marker stays and the next boot starts the wait again.
func confirmPendingUpdate(st *state.State, dataDir string) {
	select {
	case <-time.After(updateConfirmDelay):
	case <-st.GetContext().Done():
		return
	}

	version, err := updater.Confirm(st.GetContext(), dataDir, config.AppVersion)
	if err != nil {
		log.Error().Err(err).Msg("could not confirm the installed update")
		return
	}
	if version == "" {
		return
	}
	updater.ReportLastUpdate(dataDir, st.Inbox())
}

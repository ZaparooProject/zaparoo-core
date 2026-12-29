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
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/memrelease"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	inboxservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// maxIndexNoProgressResumeAttempts bounds automatic resumes only when the
// durable indexing checkpoint stops moving. Normal power-offs during a long
// background index can resume forever as long as each completed system advances
// the checkpoint.
const maxIndexNoProgressResumeAttempts = 5

// indexResumeSkipAfterAttempts is how many resumes in a row may leave the
// checkpoint where it was before auto-resume skips the system the run keeps
// stopping in. A system that cannot finish within one power-on otherwise holds
// back every system after it until maxIndexNoProgressResumeAttempts pauses
// indexing altogether.
const indexResumeSkipAfterAttempts = 2

const indexResumeCheckpointPrefix = "last_indexed_system="

const mediaDBRecoveryPollInterval = 5 * time.Second

// durableJobDiscoveryInterval is the longest the recovery watcher goes
// without reading the stored scrape job from the media database. It reads
// it straight away after a media indexing notification or once it has seen
// a write operation running, which is when a queued job can appear, and
// otherwise only this often, rather than on every poll.
const durableJobDiscoveryInterval = time.Minute

// maxMediaDBRecoveryAttempts bounds rebuild loops within one process lifetime. A restart
// permits another attempt, while repeated failures in one session strongly indicate bad
// storage that automatic rebuilds would only keep rewriting.
const maxMediaDBRecoveryAttempts = 3

// mediaDBRecovering serializes media database recovery so the startup check and the
// runtime watcher can never run a close/reopen rebuild concurrently.
var mediaDBRecovering atomic.Bool

var mediaDBRecoveryAttempts atomic.Int32

var mediaDBRecoveryLimitReported atomic.Bool

const (
	mediaWriteRetryIndexing uint32 = 1 << iota
	mediaWriteRetryScraping
	mediaWriteRetryOptimization
	mediaWriteRetryMaintenance
	mediaWriteRetryBrowseCacheHeal
)

var pendingMediaWriteRetries atomic.Uint32

func deferMediaWriteRetry(operations uint32) {
	for {
		pending := pendingMediaWriteRetries.Load()
		if pendingMediaWriteRetries.CompareAndSwap(pending, pending|operations) {
			return
		}
	}
}

func claimMediaWriteRetries() uint32 {
	return pendingMediaWriteRetries.Swap(0)
}

func claimMediaDBRecoveryAttempt() (int32, bool) {
	for {
		attempts := mediaDBRecoveryAttempts.Load()
		if attempts >= maxMediaDBRecoveryAttempts {
			return attempts, false
		}
		if mediaDBRecoveryAttempts.CompareAndSwap(attempts, attempts+1) {
			return attempts + 1, true
		}
	}
}

func currentIndexResumeCheckpoint(mediaDB database.MediaDBI) (string, error) {
	lastIndexedSystem, err := mediaDB.GetLastIndexedSystem()
	if err != nil {
		return "", fmt.Errorf("failed to get last indexed system: %w", err)
	}
	return indexResumeCheckpointPrefix + lastIndexedSystem, nil
}

func recordIndexResumeCheckpoint(mediaDB database.MediaDBI) (attempts int, stalled bool, err error) {
	currentCheckpoint, err := currentIndexResumeCheckpoint(mediaDB)
	if err != nil {
		return 0, false, err
	}
	previousCheckpoint, err := mediaDB.GetIndexResumeCheckpoint()
	if err != nil {
		return 0, false, fmt.Errorf("failed to get index resume checkpoint: %w", err)
	}
	if previousCheckpoint != currentCheckpoint {
		if resetErr := mediaDB.ResetIndexResumeAttempts(); resetErr != nil {
			return 0, false, fmt.Errorf("failed to reset index resume attempts: %w", resetErr)
		}
		if setErr := mediaDB.SetIndexResumeCheckpoint(currentCheckpoint); setErr != nil {
			return 0, false, fmt.Errorf("failed to set index resume checkpoint: %w", setErr)
		}
		return 0, false, nil
	}

	attempts, err = mediaDB.IncrementIndexResumeAttempts()
	if err != nil {
		return 0, false, fmt.Errorf("failed to increment index resume attempts: %w", err)
	}
	return attempts, attempts >= maxIndexNoProgressResumeAttempts, nil
}

// skipStuckIndexSystem adds the system the interrupted run was working on to
// the systems resumed runs leave out, and tells the user which it was. It
// reports false, changing nothing, when there is no such system or it was
// already skipped, so the stall limit still applies.
func skipStuckIndexSystem(mediaDB database.MediaDBI, st *state.State) bool {
	current, err := mediaDB.GetIndexingCurrentSystem()
	if err != nil {
		log.Warn().Err(err).Msg("failed to read the system indexing stopped in")
		return false
	}
	if current == "" {
		return false
	}
	skipped, err := mediaDB.GetIndexingSkippedSystems()
	if err != nil {
		log.Warn().Err(err).Msg("failed to read systems skipped by indexing resume")
		return false
	}
	if slices.Contains(skipped, current) {
		return false
	}
	skipped = append(skipped, current)
	if err := mediaDB.SetIndexingSkippedSystems(skipped); err != nil {
		log.Warn().Err(err).Str("system", current).Msg("failed to skip the system indexing keeps stopping in")
		return false
	}
	if err := mediaDB.ResetIndexResumeAttempts(); err != nil {
		log.Warn().Err(err).Msg("failed to reset index resume attempts after skipping a system")
	}
	log.Warn().Str("system", current).Strs("skipped", skipped).
		Msg("media indexing kept stopping in the same system; skipping it so the rest can finish")

	if inbox := st.Inbox(); inbox != nil {
		names := make([]string, 0, len(skipped))
		for _, id := range skipped {
			names = append(names, systemDisplayName(id))
		}
		if inboxErr := inbox.Add("Media indexing skipped a system",
			inboxservice.WithBody("Media indexing restarted several times without getting past these "+
				"systems, so they were skipped to let the rest of your library finish:\n"+
				strings.Join(names, "\n")+"\n\n"+
				"Their games stay as they were before. To index them again, start indexing from "+
				"Settings while the device can stay on until it finishes. If a folder should not be "+
				"indexed, put an empty file named .zaparooignore in it."),
			inboxservice.WithSeverity(inboxservice.SeverityWarning),
			inboxservice.WithCategory(inboxservice.CategoryMediaIndexSystemSkipped),
		); inboxErr != nil {
			log.Warn().Err(inboxErr).Msg("failed to add inbox message about a skipped system")
		}
	}
	return true
}

// systemDisplayName returns a system's name as users see it, or its ID.
func systemDisplayName(systemID string) string {
	if md, err := assets.GetSystemMetadata(systemID); err == nil && md.Name != "" {
		return md.Name
	}
	return systemID
}

func indexingStatusNeedsResume(status string, mediaDB database.MediaDBI) (bool, error) {
	switch status {
	case mediadb.IndexingStatusRunning, mediadb.IndexingStatusPending:
		return true, nil
	case mediadb.IndexingStatusFailed:
		hasMedia, err := mediaDB.HasAnyMedia()
		if err != nil {
			return false, fmt.Errorf("failed to check media after indexing failure: %w", err)
		}
		return !hasMedia, nil
	default:
		return false, nil
	}
}

// checkAndResumeIndexing checks if media indexing was interrupted and automatically resumes it.
// It also retries a failed index when the database has no usable media, which prevents a
// failed corruption-recovery reindex from permanently stranding a fresh empty database.
// It returns true when an index resume was started so callers can defer lower-priority
// media maintenance until indexing reaches a terminal state.
func checkAndResumeIndexing(
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
) bool {
	// Check if indexing was interrupted
	indexingStatus, err := db.MediaDB.GetIndexingStatus()
	if err != nil {
		log.Debug().Err(err).Msg("failed to get indexing status during startup check")
		return false
	}

	resumeNeeded, resumeErr := indexingStatusNeedsResume(indexingStatus, db.MediaDB)
	if resumeErr != nil {
		log.Warn().Err(resumeErr).Str("status", indexingStatus).
			Msg("failed to determine whether media indexing needs auto-resume")
		return false
	}
	if !resumeNeeded {
		log.Debug().Msgf("indexing status is '%s', no auto-resume needed", indexingStatus)
		// A clean state means the previous index either completed or was never
		// interrupted; give any future interruption a fresh resume budget.
		if resetErr := db.MediaDB.ResetIndexResumeAttempts(); resetErr != nil {
			log.Warn().Err(resetErr).Msg("failed to reset index resume attempt counter")
		}
		return false
	}
	if indexingStatus == mediadb.IndexingStatusFailed {
		log.Warn().Msg("media indexing failed with an empty database; retrying automatically")
	}
	if activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone {
		deferMediaWriteRetry(mediaWriteRetryIndexing)
		return false
	}

	// Bound only stalled resumes. A full reindex on a large library can span many
	// user power cycles; those should resume indefinitely as long as completed
	// systems move the durable checkpoint. If the same checkpoint is retried too
	// many times, stop looping and mark the index cancelled so browse-cache repair
	// and user-initiated indexing can recover.
	noProgressAttempts, stalled, err := recordIndexResumeCheckpoint(db.MediaDB)
	if err != nil {
		// The persisted checkpoint/counter is the only thing bounding stalled
		// automatic resumes. If it can't be updated, fail closed and keep cached
		// library data browsable rather than risk an unbounded resume loop.
		log.Warn().Err(err).Msg("failed to record index resume checkpoint; skipping auto-resume")
		return false
	}
	if noProgressAttempts >= indexResumeSkipAfterAttempts && skipStuckIndexSystem(db.MediaDB, st) {
		noProgressAttempts, stalled = 0, false
	}
	if stalled {
		log.Warn().Int("noProgressAttempts", noProgressAttempts).
			Int("limit", maxIndexNoProgressResumeAttempts).
			Msg("media indexing made no durable progress across repeated resumes; leaving library browsable")
		if setErr := db.MediaDB.SetIndexingStatus(mediadb.IndexingStatusCancelled); setErr != nil {
			log.Warn().Err(setErr).Msg("failed to mark stalled indexing as cancelled")
		}
		if inbox := st.Inbox(); inbox != nil {
			if inboxErr := inbox.Add("Media indexing paused after repeated stalls",
				inboxservice.WithBody("Media indexing resumed several times without completing another system, "+
					"so it has been paused to keep your library browsable. Start indexing again from "+
					"Settings when your device can stay on long enough to make progress."),
				inboxservice.WithSeverity(inboxservice.SeverityWarning),
				inboxservice.WithCategory(inboxservice.CategoryMediaIndexResumeLimit),
			); inboxErr != nil {
				log.Warn().Err(inboxErr).Msg("failed to add inbox message about paused media indexing")
			}
		}
		return false
	}

	log.Info().Int("noProgressAttempts", noProgressAttempts).Int("limit", maxIndexNoProgressResumeAttempts).
		Msg("detected interrupted media indexing, automatically resuming")

	// Get the systems that were being indexed from the database
	// If not available, fall back to all systems
	var systems []systemdefs.System
	storedSystemIDs, err := db.MediaDB.GetIndexingSystems()
	if err != nil || len(storedSystemIDs) == 0 {
		log.Debug().Msgf("no stored systems found (err=%v, len=%d), defaulting to all systems",
			err, len(storedSystemIDs))
		systems = systemdefs.AllSystems()
	} else {
		// Convert system IDs to System objects
		systems = make([]systemdefs.System, 0, len(storedSystemIDs))
		for _, systemID := range storedSystemIDs {
			if system, exists := systemdefs.Systems[systemID]; exists {
				systems = append(systems, system)
			} else {
				log.Warn().Msgf("stored system ID '%s' not found in system definitions, skipping", systemID)
			}
		}
		// If we couldn't resolve any systems, fall back to all systems
		if len(systems) == 0 {
			log.Warn().Msg("could not resolve any stored systems, falling back to all systems")
			systems = systemdefs.AllSystems()
		}
	}

	// Resume using the proper function with full notification support
	// GenerateMediaDB spawns its own goroutine and returns immediately
	err = methods.GenerateMediaDB(st.GetContext(), pl, cfg, st.Notifications, systems, db, pauser)
	if err != nil {
		if errors.Is(err, database.ErrMediaWriteConflict) {
			deferMediaWriteRetry(mediaWriteRetryIndexing)
		}
		// An expected operational state (e.g. indexing/scraping already running)
		// means auto-resume isn't needed — not a failure worth reporting.
		var clientErr *models.ClientError
		if errors.As(err, &clientErr) {
			log.Warn().Err(err).Msg("skipping auto-resume of media indexing")
		} else {
			log.Error().Err(err).Msg("failed to start auto-resume of media indexing")
		}
		return false
	}
	return true
}

type mediaDBGenerateFunc func(
	context.Context,
	platforms.Platform,
	*config.Instance,
	chan<- models.Notification,
	[]systemdefs.System,
	*database.Database,
	*syncutil.Pauser,
	*database.MediaWriteLease,
) error

// checkAndRecoverCorruptMediaDB rebuilds the media database from scratch when corruption
// has been detected. MediaDB is a disposable, rebuildable cache (user-owned data lives in
// UserDB), so recovery discards the corrupt file rather than attempting an unreliable
// in-process repair, then triggers a full reindex. The durable sidecar marker is the
// authoritative signal because the in-DB status write can itself fail on a malformed file.
//
// This entry point also trusts a persisted corrupt indexing status when the marker is
// absent, covering a marker that could not be written or was removed. Every writer of
// that status writes the marker first, and the status write is followed by a
// media-indexing notification, a direct call here, or at worst the next startup check,
// so those triggers use this form. The periodic poll uses
// checkAndRecoverMarkedCorruptMediaDB instead.
func checkAndRecoverCorruptMediaDB(
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
) {
	checkAndRecoverCorruptMediaDBWithGenerator(pl, cfg, db, st, pauser, methods.GenerateMediaDBWithLease, true)
}

// checkAndRecoverMarkedCorruptMediaDB is the cheap form used by the periodic poll. It keys
// on the sidecar marker alone, a single stat when the database is healthy, and never
// queries the persisted indexing status.
func checkAndRecoverMarkedCorruptMediaDB(
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
) {
	checkAndRecoverCorruptMediaDBWithGenerator(pl, cfg, db, st, pauser, methods.GenerateMediaDBWithLease, false)
}

// mediaDBFlaggedCorrupt reports whether recovery should run. The sidecar marker is the
// authoritative signal because every corruption detection writes it. trustPersistedStatus
// also accepts a persisted corrupt indexing status, which covers a marker that could not
// be written or was removed.
func mediaDBFlaggedCorrupt(mediaDB database.MediaDBI, trustPersistedStatus bool) bool {
	if mediaDB.IsMarkedCorrupt() {
		return true
	}
	if !trustPersistedStatus {
		return false
	}
	status, err := mediaDB.GetIndexingStatus()
	return err == nil && status == mediadb.IndexingStatusCorrupt
}

func checkAndRecoverCorruptMediaDBWithGenerator(
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
	generate mediaDBGenerateFunc,
	trustPersistedStatus bool,
) {
	if db == nil || db.MediaDB == nil {
		return
	}

	// Only one recovery at a time: the startup check and the runtime watcher both call
	// this, and a concurrent close/reopen rebuild would race.
	if !mediaDBRecovering.CompareAndSwap(false, true) {
		return
	}
	defer mediaDBRecovering.Store(false)

	if !mediaDBFlaggedCorrupt(db.MediaDB, trustPersistedStatus) {
		return
	}

	// Persisted running statuses survive process crashes. Only treat them as proof of
	// in-flight work when this process also owns a tracked background operation; otherwise
	// an authoritative corrupt marker could be blocked forever by stale status.
	if mediaDBCorruptionRecoveryBlocked(db.MediaDB) {
		log.Warn().Msg("media database flagged corrupt but background work is in flight; deferring recovery")
		return
	}

	coordinator, err := database.GetMediaDBWriteCoordinator(db.MediaDB)
	if err != nil {
		log.Error().Err(err).Msg("media database recovery cannot get write coordinator")
		return
	}
	lease, err := coordinator.AcquireMediaWrite(database.MediaWriteOperationRecovery)
	if err != nil {
		log.Warn().Err(err).Msg("media database flagged corrupt but write operation owns database; deferring recovery")
		return
	}
	leaseTransferred := false
	defer func() {
		if !leaseTransferred {
			lease.Release()
		}
	}()

	if st != nil {
		st.SetMediaDBRecoveryActive(true)
		defer st.SetMediaDBRecoveryActive(false)
	}

	// Close the race between the active-work check and Recreate: once this gate is
	// held, new tracked work waits until the replacement database is ready. Release
	// it before starting the reindex: GenerateMediaDB registers that work through
	// TrackBackgroundOperation, which needs the gate's read lock.
	db.MediaDB.BeginRecovery()
	recoveryGateHeld := true
	defer func() {
		if recoveryGateHeld {
			db.MediaDB.EndRecovery()
		}
	}()

	attempt, allowed := claimMediaDBRecoveryAttempt()
	if !allowed {
		if mediaDBRecoveryLimitReported.CompareAndSwap(false, true) {
			log.Error().Int32("attempts", attempt).Int("limit", maxMediaDBRecoveryAttempts).
				Msg("media database automatic recovery limit reached; check storage")
			addMediaDBRecoveryFailureInbox(st, "Automatic recovery was stopped after repeated corruption. "+
				"Safely shut down, check free space, and replace or reimage the storage device before trying again.",
				inboxservice.CategoryMediaDBCorruptionRecoveryLimit)
		}
		finishMediaDBRecoveryNotification(st, db.MediaDB)
		return
	}

	log.Error().Int32("recovery_attempt", attempt).Strs("integrity", db.MediaDB.IntegrityReport()).
		Msg("media database is corrupt; rebuilding from scratch")
	if st != nil {
		display := "Recovering media database"
		notifications.MediaIndexing(st.Notifications, &models.IndexingStatusResponse{
			Exists:             false,
			Indexing:           true,
			CurrentStepDisplay: &display,
		})
	}

	if err := db.MediaDB.Recreate(config.IsDevelopmentVersion()); err != nil {
		log.Error().Err(err).Int32("recovery_attempt", attempt).Str("recovery_outcome", "recreate_failed").
			Msg("failed to recreate media database after corruption")
		addMediaDBRecoveryFailureInbox(st, "Automatic media database recovery failed. Safely shut down, "+
			"check free space, and inspect or replace the storage device before trying again.",
			inboxservice.CategoryMediaDBCorruptionRecoveryFailure)
		finishMediaDBRecoveryNotification(st, db.MediaDB)
		return
	}
	log.Info().Int32("recovery_attempt", attempt).Str("recovery_outcome", "verified_recreate").
		Msg("media database recreated and verified after corruption; starting full reindex")

	db.MediaDB.EndRecovery()
	recoveryGateHeld = false

	// Tell the user persistently: the rebuild discards scraped metadata (it lived in the
	// corrupt cache), so artwork returns only after a re-scrape. The inbox lives in UserDB,
	// which is unaffected by the media database corruption. Category dedups repeat events.
	if st != nil {
		if inbox := st.Inbox(); inbox != nil {
			if inboxErr := inbox.Add("Media database was corrupted and rebuilt",
				inboxservice.WithBody("Your media database was corrupted (likely a storage write "+
					"error) and has been rebuilt automatically. Re-scrape your library to restore "+
					"box art and metadata."),
				inboxservice.WithSeverity(inboxservice.SeverityWarning),
				inboxservice.WithCategory(inboxservice.CategoryMediaDBCorruptionRecovery),
			); inboxErr != nil {
				log.Warn().Err(inboxErr).Msg("failed to add inbox message about media database recovery")
			}
		}
	}

	if st == nil {
		log.Error().Int32("recovery_attempt", attempt).Str("recovery_outcome", "reindex_unavailable").
			Msg("media database recreated but service state is unavailable for reindex")
		return
	}
	if handoffErr := lease.Handoff(database.MediaWriteOperationIndexing); handoffErr != nil {
		log.Error().Err(handoffErr).Msg("failed to hand off media database recovery to reindex")
		finishMediaDBRecoveryNotification(st, db.MediaDB)
		return
	}
	if err := generate(st.GetContext(), pl, cfg, st.Notifications,
		systemdefs.AllSystems(), db, pauser, lease); err != nil {
		var clientErr *models.ClientError
		if errors.As(err, &clientErr) {
			log.Warn().Err(err).Int32("recovery_attempt", attempt).Str("recovery_outcome", "reindex_skipped").
				Msg("skipping reindex after media database recovery")
		} else {
			log.Error().Err(err).Int32("recovery_attempt", attempt).Str("recovery_outcome", "reindex_failed").
				Msg("failed to start reindex after media database recovery")
		}
		addMediaDBRecoveryFailureInbox(st, "Media database was rebuilt, but reindexing could not start. "+
			"Restart Zaparoo after checking available storage space.",
			inboxservice.CategoryMediaDBCorruptionRecoveryFailure)
		finishMediaDBRecoveryNotification(st, db.MediaDB)
		return
	}
	leaseTransferred = true
}

func finishMediaDBRecoveryNotification(st *state.State, mediaDB database.MediaDBI) {
	if st == nil {
		return
	}
	exists := false
	if mediaDB != nil {
		if lastGenerated, err := mediaDB.GetLastGenerated(); err == nil && !lastGenerated.IsZero() {
			exists = true
		} else if hasMedia, hasErr := mediaDB.HasAnyMedia(); hasErr == nil {
			exists = hasMedia
		}
	}
	notifications.MediaIndexing(st.Notifications, methods.WithMediaCounts(&models.IndexingStatusResponse{
		Exists:   exists,
		Indexing: false,
	}, mediaDB))
}

func addMediaDBRecoveryFailureInbox(st *state.State, body, category string) {
	if st == nil || st.Inbox() == nil {
		return
	}
	if err := st.Inbox().Add("Media database recovery needs attention",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityError),
		inboxservice.WithCategory(category),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about media database recovery failure")
	}
}

func activeMediaWriteOperation(mediaDB database.MediaDBI) database.MediaWriteOperation {
	coordinator, err := database.GetMediaDBWriteCoordinator(mediaDB)
	if err != nil {
		return database.MediaWriteOperationNone
	}
	return coordinator.ActiveMediaWriteOperation()
}

func mediaDBCorruptionRecoveryBlocked(mediaDB database.MediaDBI) bool {
	if activeMediaWriteOperation(mediaDB) != database.MediaWriteOperationNone {
		return true
	}
	if !mediaDB.HasBackgroundOperations() {
		return false
	}
	if status, err := mediaDB.GetIndexingStatus(); err == nil &&
		(status == mediadb.IndexingStatusRunning || status == mediadb.IndexingStatusPending) {
		return true
	}
	if status, err := mediaDB.GetScrapingStatus(); err == nil && status == mediadb.IndexingStatusRunning {
		return true
	}
	return false
}

// watchForCorruptMediaDBRecovery triggers recovery at runtime once an indexing or
// optimization operation completes. It also polls the durable marker so corruption first
// observed by a foreground query self-heals without requiring an unrelated indexing event
// or service restart. The poll is a single stat when no corruption is present. The
// persisted corrupt status is a fallback for a marker that could not be written, consulted
// only at startup and on media-indexing notifications; every writer of that status writes
// the marker first, so the timer never needs to query the database.
func watchForCorruptMediaDBRecovery(
	ctx context.Context,
	b *broker.Broker,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
) {
	watchForCorruptMediaDBRecoveryAtInterval(
		ctx, b, pl, cfg, db, st, indexPauser, scrapePauser, mediaDBRecoveryPollInterval,
	)
}

func watchForCorruptMediaDBRecoveryAtInterval(
	ctx context.Context,
	b *broker.Broker,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	pollInterval time.Duration,
) {
	watchMediaDBRecovery(
		ctx, b, pl, cfg, db, st, indexPauser, scrapePauser, pollInterval, durableJobDiscoveryInterval,
	)
}

func watchMediaDBRecovery(
	ctx context.Context,
	b *broker.Broker,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	pollInterval time.Duration,
	discoveryInterval time.Duration,
) {
	notifChan, subID := b.Subscribe(32, models.NotificationMediaIndexing)
	defer b.Unsubscribe(subID)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// discover stays set until a retry pass has actually read the stored
	// job, which it cannot do while a write operation holds the database.
	discover := true
	var lastDiscovery time.Time
	retry := func(notified bool) {
		if notified || (db != nil && db.MediaDB != nil &&
			activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone) {
			discover = true
		}
		want := discover || time.Since(lastDiscovery) >= discoveryInterval
		if retryDurableMediaWriteOperationsWith(ctx, pl, cfg, db, st, indexPauser, scrapePauser, want) && want {
			discover = false
			lastDiscovery = time.Now()
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-notifChan:
			if !ok {
				return
			}
			checkAndRecoverCorruptMediaDB(pl, cfg, db, st, indexPauser)
			retry(true)
		case <-methods.MediaWorkQueued():
			retry(true)
		case <-ticker.C:
			checkAndRecoverMarkedCorruptMediaDB(pl, cfg, db, st, indexPauser)
			retry(false)
		}
	}
}

// retryDurableMediaWriteOperations retries persisted work explicitly deferred by
// a process-local lease conflict. Persisted statuses remain restart state, never locks.
func retryDurableMediaWriteOperations(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
) {
	retryDurableMediaWriteOperationsWith(ctx, pl, cfg, db, st, indexPauser, scrapePauser, true)
}

// retryDurableMediaWriteOperationsWith is retryDurableMediaWriteOperations,
// reading the stored scrape job only when discover is set. It reports whether
// discovery is done: the pass got past the checks that stop it while the
// database is busy, the stored job could be read, and a resumable job it
// found was started. Otherwise the caller asks for discovery again on the
// next poll, as it did on every poll before discovery was rationed.
func retryDurableMediaWriteOperationsWith(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	discover bool,
) bool {
	if db == nil || db.MediaDB == nil {
		return false
	}

	if ctx.Err() != nil || pl == nil || st == nil ||
		activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone {
		return false
	}
	pending := claimMediaWriteRetries()
	discovered := true
	foundQueued := false
	// Indexing can accept versioned jobs while optimization owns the next
	// phase. Discover that ordinary work here without a separate auto worker.
	if discover {
		operation, found, err := db.MediaDB.GetScrapingOperation()
		switch {
		case err != nil:
			discovered = false
		case found && operation.Version == 1 && operation.IsResumable(""):
			pending |= mediaWriteRetryScraping
			foundQueued = true
		}
	}
	if pending&mediaWriteRetryIndexing != 0 {
		if checkAndResumeIndexing(pl, cfg, db, st, indexPauser) {
			deferMediaWriteRetry(pending &^ mediaWriteRetryIndexing)
			// The queued job is looked for again once indexing ends.
			return discovered && !foundQueued
		}
	}
	// Work a client queued while the database was busy. An index goes ahead of
	// every scrape: a scrape stepped aside for it, or would have to.
	//
	// An index a restart interrupted is finished first. The queued one would
	// otherwise be taken for its remainder and skip the systems it had passed,
	// which are the ones a folder may have been added to since.
	if methods.IsIndexQueued() {
		interrupted, err := indexInterrupted(db.MediaDB)
		if err == nil && interrupted {
			if checkAndResumeIndexing(pl, cfg, db, st, indexPauser) {
				deferMediaWriteRetry(pending &^ mediaWriteRetryIndexing)
				return discovered && !foundQueued
			}
			// Giving up on the interrupted one ends it too.
			interrupted, err = indexInterrupted(db.MediaDB)
		}
		if err != nil || interrupted {
			log.Warn().Err(err).Msg("queued media indexing waits: the interrupted one could not be resumed")
			deferMediaWriteRetry(pending)
			return false
		}
	}
	indexStarted, scrapesQueued := methods.StartQueuedMediaWork(&requests.RequestEnv{
		Context: st.GetContext(), Platform: pl, Config: cfg, State: st, Database: db,
		IndexPauser: indexPauser, ScrapePauser: scrapePauser,
	})
	if indexStarted {
		deferMediaWriteRetry(pending &^ mediaWriteRetryIndexing)
		return discovered && !foundQueued
	}
	if scrapesQueued {
		pending |= mediaWriteRetryScraping
		foundQueued = true
	}
	if pending&mediaWriteRetryScraping != 0 {
		checkAndResumeScraping(pl, cfg, db, st, scrapePauser)
		if activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone {
			deferMediaWriteRetry(pending &^ (mediaWriteRetryIndexing | mediaWriteRetryScraping))
			return discovered
		}
		// A queued job was found but did not start, for example because
		// reading it again failed: look for it again on the next poll.
		if foundQueued {
			discovered = false
		}
	}
	if pending&mediaWriteRetryOptimization != 0 {
		db.MediaDB.TrackBackgroundOperation()
		go func() {
			corrupt := checkAndResumeOptimization(db, st.Notifications, indexPauser)
			db.MediaDB.BackgroundOperationDone()
			if corrupt {
				checkAndRecoverCorruptMediaDB(pl, cfg, db, st, indexPauser)
			}
		}()
	}
	if pending&mediaWriteRetryMaintenance != 0 {
		db.MediaDB.TrackBackgroundOperation()
		go func() {
			defer db.MediaDB.BackgroundOperationDone()
			runMediaDBStartupMaintenanceWork(ctx, db.MediaDB, indexPauser, true)
		}()
	}
	if pending&mediaWriteRetryBrowseCacheHeal != 0 {
		checkAndHealBrowseCache(ctx, db, st.Notifications, indexPauser)
	}
	return discovered
}

// checkAndHealBrowseCache rebuilds the browse cache in the background when it is
// stale or absent but media is present, without waiting for a full media reindex.
//
// A stale/absent browse cache is what makes large libraries time out on
// media.browse: the fallback scans up to ~1M media rows per system root on a cold
// SD card and blows past the request timeout. The cache is normally only rebuilt
// as a late step of a completed reindex, so an interrupted 4.5 h reindex leaves the
// cache permanently stale and browse permanently broken. Rebuilding the cache is
// cheap (a single ordered scan of Media, seconds to a couple of minutes) and does
// not require the media index to finish, so we do it here directly.
//
// Skips while indexing is actually in flight this process (the reindex owns the
// cache and rebuilds it on completion; a stale-but-present cache is served in the
// meantime) and while optimization is running (its browse_cache step handles it).
func checkAndHealBrowseCache(
	ctx context.Context,
	db *database.Database,
	ns chan<- models.Notification,
	pauser *syncutil.Pauser,
) {
	if db == nil || db.MediaDB == nil {
		return
	}

	// An active reindex owns the cache. IsIndexing is the process-local truth set
	// synchronously by GenerateMediaDB, unlike the persisted status which can be a
	// wedged "running" left by an interrupted index.
	if methods.IsIndexing() {
		return
	}
	if status, err := db.MediaDB.GetOptimizationStatus(); err == nil && status == mediadb.IndexingStatusRunning {
		return
	}

	mediaCount, err := db.MediaDB.GetTotalMediaCount()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check media count before browse cache self-heal")
		return
	}
	if mediaCount == 0 {
		// Nothing to browse yet; the first index builds the cache normally.
		return
	}

	needsRebuild, err := db.MediaDB.BrowseCacheNeedsRebuild(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("failed to check browse cache status during startup self-heal")
		return
	}
	if !needsRebuild {
		return
	}

	log.Info().Int("mediaCount", mediaCount).Msg("browse cache stale or absent; rebuilding in background")
	db.MediaDB.TrackBackgroundOperation()
	go func() {
		defer db.MediaDB.BackgroundOperationDone()
		if waitErr := pauser.Wait(ctx); waitErr != nil {
			log.Debug().Err(waitErr).Msg("browse cache self-heal cancelled while paused")
			return
		}
		// State can change while paused: a reindex or optimization may have started
		// and now owns the cache. Re-check the same guards as above before rebuilding
		// so the self-heal never runs concurrently with — and clobbers — a fresh
		// index or optimization that began during the wait.
		if methods.IsIndexing() {
			log.Debug().Msg("skipping browse cache self-heal; indexing started while paused")
			return
		}
		if status, err := db.MediaDB.GetOptimizationStatus(); err == nil && status == mediadb.IndexingStatusRunning {
			log.Debug().Msg("skipping browse cache self-heal; optimization started while paused")
			return
		}
		coordinator, coordinatorErr := database.GetMediaDBWriteCoordinator(db.MediaDB)
		if coordinatorErr != nil {
			log.Error().Err(coordinatorErr).Msg("browse cache self-heal cannot get media database write coordinator")
			return
		}
		lease, acquireErr := coordinator.AcquireMediaWrite(database.MediaWriteOperationOptimization)
		if acquireErr != nil {
			if errors.Is(acquireErr, database.ErrMediaWriteConflict) {
				deferMediaWriteRetry(mediaWriteRetryBrowseCacheHeal)
				log.Debug().Err(acquireErr).
					Msg("deferring browse cache self-heal; media database write operation active")
				return
			}
			log.Error().Err(acquireErr).Msg("failed to acquire browse cache self-heal lease")
			return
		}
		defer lease.Release()

		// Surface the rebuild as an optimizing operation so the client can show a
		// "preparing library" indicator instead of the user staring at slow or
		// empty browse results. The push updates clients already connected; the
		// queryable IsOptimizing flag lets a client that connects mid-rebuild see it
		// too via the media status query. Both cleared on completion or failure below.
		db.MediaDB.BeginBrowseCacheRebuild()
		notifications.MediaIndexing(ns, methods.WithMediaCounts(&models.IndexingStatusResponse{
			Exists:     true,
			Indexing:   false,
			Optimizing: true,
		}, db.MediaDB))
		defer func() {
			db.MediaDB.EndBrowseCacheRebuild()
			notifications.MediaIndexing(ns, methods.WithMediaCounts(&models.IndexingStatusResponse{
				Exists:     true,
				Indexing:   false,
				Optimizing: false,
			}, db.MediaDB))
		}()
		if rebuildErr := db.MediaDB.PopulateBrowseCache(ctx); rebuildErr != nil {
			log.Error().Err(rebuildErr).Msg("failed to rebuild browse cache during startup self-heal")
			return
		}
		log.Info().Msg("browse cache self-heal completed")
		memrelease.Release("browse cache self-heal")
	}()
}

// checkAndResumeOptimization checks if optimization was interrupted and automatically resumes it
func invalidateInterruptedScrapeThumbnails(systems []string) {
	if len(systems) == 0 {
		methods.InvalidateMediaThumbMemo()
		return
	}
	methods.InvalidateMediaThumbMemoSystems(systems)
}

// markInterruptedScrapeTags flags the tag cache of an interrupted scrape's
// systems as stale, since its writes committed before the restart lost track of
// them. A resumed run refreshes them when it ends; refresh does it now for a run
// that will not resume. An empty system list covers every system.
func markInterruptedScrapeTags(ctx context.Context, mediaDB database.MediaDBI, systems []string, refresh bool) {
	mediaDB.MarkScrapeTagCacheStale(systems)
	if !refresh {
		return
	}
	if err := mediaDB.RefreshScrapeTagCache(ctx); err != nil {
		log.Warn().Err(err).Msg("failed to refresh tag cache after interrupted scrape")
	}
}

// indexInterrupted reports whether an index was left unfinished.
func indexInterrupted(mediaDB database.MediaDBI) (bool, error) {
	status, err := mediaDB.GetIndexingStatus()
	if err != nil {
		return false, fmt.Errorf("read indexing status: %w", err)
	}
	return status == mediadb.IndexingStatusRunning || status == mediadb.IndexingStatusPending, nil
}

func checkAndResumeScraping(
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
) {
	status, err := db.MediaDB.GetScrapingStatus()
	if err != nil {
		log.Debug().Err(err).Msg("failed to get scraping status during startup check")
		return
	}
	// A queued index goes first; the watcher starts both in that order.
	if activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone || methods.IsIndexQueued() {
		deferMediaWriteRetry(mediaWriteRetryScraping)
		return
	}

	operation, found, err := db.MediaDB.GetScrapingOperation()
	if err != nil {
		log.Warn().Err(err).Msg("failed to get scraping operation during startup check")
		return
	}
	if !found || operation.ScraperID == "" {
		if status != mediadb.IndexingStatusRunning && status != mediadb.IndexingStatusPending {
			return
		}
		log.Warn().Msg("scraping marked incomplete but no scraping operation was stored")
		invalidateInterruptedScrapeThumbnails(nil)
		markInterruptedScrapeTags(st.GetContext(), db.MediaDB, nil, true)
		if setErr := db.MediaDB.SetScrapingStatus(mediadb.IndexingStatusFailed); setErr != nil {
			log.Warn().Err(setErr).Msg("failed to mark incomplete scraping as failed")
		}
		return
	}

	if !operation.IsResumable(status) {
		return
	}
	if operation.Version == 1 {
		optimization, statusErr := db.MediaDB.GetOptimizationStatus()
		if statusErr != nil {
			log.Warn().Err(statusErr).Msg("cannot check optimization before queued scraping")
			return
		}
		if optimization == mediadb.IndexingStatusPending || optimization == mediadb.IndexingStatusRunning {
			deferMediaWriteRetry(mediaWriteRetryScraping | mediaWriteRetryOptimization)
			return
		}
	}

	if _, ok := pl.Scrapers(cfg)[operation.ScraperID]; !ok && len(operation.Pending) == 0 && operation.Version == 0 {
		log.Warn().Str("scraper", operation.ScraperID).Msg("stored scraper not available; marking scrape failed")
		invalidateInterruptedScrapeThumbnails(operation.Systems)
		markInterruptedScrapeTags(st.GetContext(), db.MediaDB, operation.Systems, true)
		if setErr := db.MediaDB.SetScrapingStatus(mediadb.IndexingStatusFailed); setErr != nil {
			log.Warn().Err(setErr).Msg("failed to mark unavailable scraper as failed")
		}
		return
	}

	// Writes commit incrementally, so artwork may have changed before the
	// interruption even though no terminal invalidation ran. A job this
	// process queued after an index has not run, so it wrote nothing: marking
	// its systems stale made the first scraper after every index rebuild the
	// tag cache of every system it covers, 26 to 40 s on the MiSTer test
	// device.
	if !methods.ScrapeRunQueuedHere(operation.RunID) {
		invalidateInterruptedScrapeThumbnails(operation.Systems)
		markInterruptedScrapeTags(st.GetContext(), db.MediaDB, operation.Systems, false)
	}
	// A scrape queued behind an index waits here as pending and has not run
	// yet; only one that was running when Core stopped was interrupted.
	if operation.Version == 1 && operation.Status == mediadb.IndexingStatusPending {
		log.Info().Str("scraper", operation.ScraperID).Msg("starting queued media scraping")
	} else {
		log.Info().Str("scraper", operation.ScraperID).
			Msg("detected interrupted media scraping, automatically resuming")
	}
	env := requests.RequestEnv{
		Context:      st.GetContext(),
		Platform:     pl,
		Config:       cfg,
		State:        st,
		Database:     db,
		ScrapePauser: pauser,
	}
	err = methods.ResumeMediaScrape(&env, operation)
	if err != nil {
		if errors.Is(err, database.ErrMediaWriteConflict) {
			deferMediaWriteRetry(mediaWriteRetryScraping)
			log.Info().Err(err).Str("scraper", operation.ScraperID).
				Msg("media scraping auto-resume deferred; media database write operation active")
			return
		}
		// No run started, so nothing else will refresh the scope marked stale
		// above, and a failed operation is not resumed on the next boot.
		if refreshErr := db.MediaDB.RefreshScrapeTagCache(st.GetContext()); refreshErr != nil {
			log.Warn().Err(refreshErr).Msg("failed to refresh tag cache after failed scrape resume")
		}
		// The starter owns persistence while holding the write lease. A failed
		// recovery attempt must not delete jobs accepted after that lease ended.
		log.WithLevel(scrapeResumeFailureLevel(err)).Err(err).Str("scraper", operation.ScraperID).
			Msg("failed to start auto-resume of media scraping")
	}
}

// scrapeResumeFailureLevel is the level to log a scrape auto-resume that did
// not start at. A job cancelled or replaced since it was stored, or a resume
// cut short by shutdown, left nothing to resume; neither is a failure.
func scrapeResumeFailureLevel(err error) zerolog.Level {
	if methods.IsScrapeJobRetired(err) || errors.Is(err, context.Canceled) {
		return zerolog.InfoLevel
	}
	return database.StorageFailureLevel(err)
}

// checkAndResumeOptimization resumes an interrupted optimization, or flags the database
// corrupt when a failed optimization turns out to be a malformed file. It returns true
// when it marked the database corrupt, so the caller can trigger recovery immediately
// rather than waiting for the next startup.
func checkAndResumeOptimization(db *database.Database, ns chan<- models.Notification, pauser *syncutil.Pauser) bool {
	status, err := db.MediaDB.GetOptimizationStatus()
	if err != nil {
		log.Debug().Err(err).Msg("failed to get optimization status during startup check")
		return false
	}

	// Resume if optimization was interrupted or failed
	if status == mediadb.IndexingStatusPending ||
		status == mediadb.IndexingStatusRunning ||
		status == mediadb.IndexingStatusFailed {
		if activeMediaWriteOperation(db.MediaDB) != database.MediaWriteOperationNone {
			deferMediaWriteRetry(mediaWriteRetryOptimization)
			return false
		}
		// A failed optimization is often the symptom of a corrupt database — e.g. a
		// PRAGMA optimize that hit a malformed page. Resuming would just fail again
		// on every boot, so confirm integrity first and route confirmed corruption
		// to the rebuild flow (IndexingStatusCorrupt) instead of looping.
		if status == mediadb.IndexingStatusFailed {
			switch ok, checkErr := db.MediaDB.QuickCheck(); {
			case checkErr != nil:
				log.Warn().Err(checkErr).Msg("failed to run quick_check before resuming optimization")
			case !ok:
				// Warn: the rebuild this leads to reports the corruption itself.
				log.Warn().Strs("integrity", db.MediaDB.IntegrityReport()).
					Msg("media database failed integrity check; marking corrupt, skipping optimization resume")
				db.MediaDB.MarkCorrupt("quick_check failed before optimization resume")
				if setErr := db.MediaDB.SetIndexingStatus(mediadb.IndexingStatusCorrupt); setErr != nil {
					log.Error().Err(setErr).Msg("failed to mark media database as corrupt")
				}
				return true
			}
		}
		coordinator, coordinatorErr := database.GetMediaDBWriteCoordinator(db.MediaDB)
		if coordinatorErr != nil {
			log.Error().Err(coordinatorErr).Msg("optimization auto-resume cannot get write coordinator")
			return false
		}
		lease, acquireErr := coordinator.AcquireMediaWrite(database.MediaWriteOperationOptimization)
		if acquireErr != nil {
			if errors.Is(acquireErr, database.ErrMediaWriteConflict) {
				deferMediaWriteRetry(mediaWriteRetryOptimization)
				log.Info().Err(acquireErr).Msg("optimization auto-resume deferred; media database write active")
				return false
			}
			log.Error().Err(acquireErr).Msg("failed to acquire optimization auto-resume lease")
			return false
		}

		log.Info().Msgf("detected incomplete optimization (status: %s), automatically resuming", status)
		runErr := coordinator.RunBackgroundOptimizationWithLease(func(optimizing bool) {
			notifications.MediaIndexing(ns, methods.WithMediaCounts(&models.IndexingStatusResponse{
				Exists:     true,
				Indexing:   false,
				Optimizing: optimizing,
			}, db.MediaDB))
		}, pauser, lease)
		if runErr != nil {
			if database.IsOptimizationCanceled(runErr) {
				log.Debug().Err(runErr).Msg("optimization auto-resume canceled")
			} else {
				log.WithLevel(optimizationFailureLevel(runErr)).Err(runErr).Msg("optimization auto-resume failed")
			}
		}
		memrelease.Release("optimization auto-resume")
	} else {
		log.Debug().Msgf("optimization status is '%s', no auto-resume needed", status)
	}
	return false
}

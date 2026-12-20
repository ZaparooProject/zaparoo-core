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
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/rs/zerolog/log"
)

type playSyncConfiguration struct {
	bearer  string
	enabled bool
}

const (
	remoteBackupSchedulerCheckInterval = 1 * time.Minute
	remoteBackupIdleQuietWindow        = 5 * time.Second
	remoteBackupIdleMaxWait            = 300 * time.Second
	// remoteBackupFailureRetryInterval is how soon a failed scheduled run is
	// retried, instead of waiting out the full daily/weekly interval.
	remoteBackupFailureRetryInterval = 1 * time.Hour
	// remoteHeartbeatInterval paces liveness reports to the remote API. A
	// heartbeat is also sent when the service starts, and whenever the
	// capability document changes, so a consent the user just turned off
	// does not keep being advertised until tomorrow. Heartbeats run for any
	// linked device, independent of whether remote backup is enabled.
	remoteHeartbeatInterval       = 24 * time.Hour
	remoteHeartbeatInitialBackoff = 1 * time.Minute
	remoteHeartbeatMaxBackoff     = 1 * time.Hour
	// playSyncInterval paces play-history uploads to the remote API. Like
	// heartbeats, sync runs for any linked device (it is not gated on
	// remote backup being enabled or available); a pass with no new
	// sessions is one GET and one empty local query. Failures back off on
	// the shared heartbeat backoff schedule.
	playSyncInterval = 1 * time.Hour
	// remoteBackupStaleAfter is how long scheduling may go without a
	// successful run before the user is told via the inbox. The inbox
	// message wording assumes roughly a week.
	remoteBackupStaleAfter = 7 * 24 * time.Hour
	// remoteBackupStaleNoticeInterval paces re-posting the (category-
	// deduplicated) stale notice while the condition persists.
	remoteBackupStaleNoticeInterval = 24 * time.Hour
	// remoteAutoBackupSettle is how long Auto-Backup waits after a game
	// stops before backing up. Measured on MiSTer, a core's save file is
	// closed under a second after the game is reported stopped; the margin
	// covers slower emulators and lets quick game switches end in one backup.
	remoteAutoBackupSettle = 10 * time.Second
	// remoteAutoBackupRetry is how soon an Auto-Backup run that found another
	// run queued, running or paused tries again.
	remoteAutoBackupRetry = 1 * time.Minute
)

type staleNoticeState struct {
	notifiedAt time.Time
}

// shouldNotify reports whether the stale notice should be posted now. It
// re-arms as soon as staleness clears, so a later stale episode notifies
// again.
func (s *staleNoticeState) shouldNotify(now time.Time, stale bool) bool {
	if !stale {
		s.notifiedAt = time.Time{}
		return false
	}
	if !s.notifiedAt.IsZero() && now.Sub(s.notifiedAt) < remoteBackupStaleNoticeInterval {
		return false
	}
	s.notifiedAt = now
	return true
}

// capabilityFingerprint renders the heartbeat capability document in a
// comparable form, so a pass can tell a consent the user just changed from a
// repeat of what the account already knows. fmt sorts map keys, so the same
// document always renders the same way.
func capabilityFingerprint(cfg *config.Instance) string {
	return fmt.Sprintf("%v", backupsvc.HeartbeatCapabilities(cfg))
}

// onlineFailureRequiresWarning separates expected inactivity (disabled,
// unlinked, or shutdown) from failures support logs must retain.
func onlineFailureRequiresWarning(err error, expected bool) bool {
	return err != nil && !expected && !errors.Is(err, context.Canceled)
}

// recordPlaySyncError applies retry backoff only to real failures. Disabled or
// unlinked sync is an idle state, not a failure; retaining its backoff would
// delay the first upload after the user enables sync or links the device.
func currentPlaySyncConfiguration(cfg *config.Instance) playSyncConfiguration {
	configuration := playSyncConfiguration{enabled: cfg.PlaytimeSyncEnabled()}
	lookupURL := config.RemoteAuthLookupURL(cfg.OnlineBaseURL())
	entry := config.LookupAuth(config.GetAuthCfg(), lookupURL)
	if entry != nil {
		configuration.bearer = entry.Bearer
	}
	return configuration
}

func (c playSyncConfiguration) eligible() bool {
	return c.enabled && c.bearer != ""
}

func recordPlaySyncError(retryState *intervalState, now time.Time, err error) bool {
	expected := backupsvc.IsRemoteUnlinkedError(err) || backupsvc.IsPlaySyncDisabledError(err)
	if expected {
		retryState.idle = true
		retryState.nextAttempt = time.Time{}
		retryState.backoff = remoteHeartbeatInitialBackoff
		return true
	}
	retryState.recordFailure(now, remoteHeartbeatInitialBackoff, remoteHeartbeatMaxBackoff)
	return false
}

func startRemoteBackupScheduler(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
	st *state.State,
	idleSched *idle.Scheduler,
	pauser *syncutil.Pauser,
	playSyncRequests <-chan struct{},
	mediaStopped <-chan struct{},
	wg *sync.WaitGroup,
) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		remoteBackupSchedulerLoop(
			ctx, cfg, pl, db, st, idleSched, pauser, playSyncRequests,
			autoBackupTiming{settle: remoteAutoBackupSettle, retry: remoteAutoBackupRetry},
			mediaStopped, time.NewTicker,
		)
	}()
}

// watchMediaStoppedForBackup tells the remote backup scheduler each time a
// game on the primary slot stops, for Auto-Backup. Requests coalesce: the scheduler only needs
// to know that play ended, not how many times.
func watchMediaStoppedForBackup(ctx context.Context, b *broker.Broker, requests chan<- struct{}) {
	notifChan, subID := b.Subscribe(8, models.NotificationStopped)
	defer b.Unsubscribe(subID)
	forwardMediaStopped(ctx, notifChan, requests)
}

func forwardMediaStopped(ctx context.Context, notifChan <-chan models.Notification, requests chan<- struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case notif, ok := <-notifChan:
			if !ok {
				return
			}
			if !notifications.IsPrimarySlot(notif) {
				continue
			}
			select {
			case requests <- struct{}{}:
			default:
			}
		}
	}
}

// autoBackupTiming sets how long Auto-Backup waits after a game stops, and
// how soon it retries when another run is in the way.
type autoBackupTiming struct {
	settle time.Duration
	retry  time.Duration
}

// autoBackupActive reports whether a stopped game should queue a cloud
// backup. A manual schedule means the user wants no automatic runs, so it
// pauses Auto-Backup without changing the setting.
func autoBackupActive(cfg *config.Instance) bool {
	return cfg.BackupRemoteEnabled() && cfg.BackupRemoteAutoBackup() &&
		cfg.BackupRemoteSchedule() != config.BackupRemoteScheduleManual
}

func remoteBackupSchedulerLoop(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
	st *state.State,
	idleSched *idle.Scheduler,
	pauser *syncutil.Pauser,
	playSyncRequests <-chan struct{},
	autoBackup autoBackupTiming,
	mediaStopped <-chan struct{},
	newTicker func(time.Duration) *time.Ticker,
) {
	// A run interrupted by power loss or a hard shutdown left "running" in
	// the status file; record it as failed so it retries on the short
	// failure interval instead of waiting out the full schedule cadence.
	// The shared coordinator lets recovery skip a run that started between
	// the API coming up and this pass.
	recoveryMgr := backupsvc.NewManager(cfg, pl, db)
	if st != nil {
		recoveryMgr.WithCoordinator(st.BackupCoordinator())
	}
	recoveryMgr.RecoverInterruptedRuns()

	// Play-history sync reuses the heartbeat pacing state: interval on
	// success, exponential backoff on failure. Session starts, active-session
	// heartbeats, and completed sessions request immediate passes through this
	// same serialized path. Requests coalesce, remain pending across failures,
	// and never bypass retry backoff. A backup run takes a pass first, so the
	// history it marks as synced is already in the snapshot it uploads.
	playSync := newPlaySyncRunner(cfg, pl, db, st)
	beforeRemoteBackup := func(runCtx context.Context) {
		playSync.run(runCtx, drainPlaySyncRequest(playSyncRequests))
	}
	if st != nil {
		coordinator := st.BackupCoordinator()
		coordinator.SetBeforeRemoteBackup(beforeRemoteBackup)
		defer coordinator.SetBeforeRemoteBackup(nil)
	}
	tryPlaySync := func() { playSync.run(ctx, false) }

	var scheduled atomic.Bool
	queueRun := func(auto bool) {
		scheduled.Store(true)
		idleSched.Schedule(
			ctx,
			"remote-backup",
			remoteBackupIdleQuietWindow,
			remoteBackupIdleMaxWait,
			func(taskCtx context.Context) {
				defer scheduled.Store(false)
				beforeRemoteBackup(taskCtx)
				runRemoteBackup(taskCtx, cfg, pl, db, st, pauser, auto)
			},
		)
	}
	trySchedule := func() {
		// While a pause-tier core (CD-based) is running, don't start at all:
		// a run would immediately block on the pauser while holding the
		// backup coordinator lease. The next tick retries; throttled states
		// still run and make slow progress.
		if scheduled.Load() || pauser.IsPaused() || !scheduledRemoteBackupDue(time.Now(), cfg, pl, db) {
			return
		}
		queueRun(false)
	}

	// A stopped game arms the Auto-Backup timer; each further stop restarts
	// it, so the backup runs once play has been over for the settle delay.
	// A run already queued or running may have read the save files before
	// the game wrote them, so the timer waits for it to finish instead of
	// counting it.
	autoBackupTimer := time.NewTimer(autoBackup.settle)
	autoBackupTimer.Stop()
	defer autoBackupTimer.Stop()
	armAutoBackup := func() {
		if autoBackupActive(cfg) {
			autoBackupTimer.Reset(autoBackup.settle)
		}
	}
	tryAutoBackup := func() {
		if !autoBackupActive(cfg) {
			return
		}
		if scheduled.Load() || pauser.IsPaused() {
			autoBackupTimer.Reset(autoBackup.retry)
			return
		}
		queueRun(true)
	}

	heartbeatState := intervalState{backoff: remoteHeartbeatInitialBackoff}
	reportedCapabilities := ""
	tryHeartbeat := func() {
		now := time.Now()
		capabilities := capabilityFingerprint(cfg)
		// A consent switch the user just flipped is worth a heartbeat now:
		// the account otherwise keeps showing the old state until tomorrow.
		// A zero interval clears the success check while keeping the failure
		// backoff, so a changed document cannot retry faster than a failure
		// is allowed to.
		mgr := backupsvc.NewManager(cfg, pl, db).WithCoordinator(st.BackupCoordinator())
		interval := remoteHeartbeatInterval
		// A failed or skipped scheduled backup is reported straight away
		// for the same reason, under the same failure backoff.
		if capabilities != reportedCapabilities || mgr.HasPendingAttempt() {
			interval = 0
		}
		if !heartbeatState.due(now, interval) {
			return
		}
		if err := mgr.SendHeartbeat(ctx); err != nil {
			heartbeatState.recordFailure(now, remoteHeartbeatInitialBackoff, remoteHeartbeatMaxBackoff)
			expected := backupsvc.IsRemoteUnlinkedError(err)
			if onlineFailureRequiresWarning(err, expected) {
				log.Warn().Err(err).
					Dur("retry_in", heartbeatState.nextAttempt.Sub(now)).
					Msg("remote heartbeat not sent")
			} else {
				log.Debug().Err(err).Msg("remote heartbeat not sent")
			}
			return
		}
		heartbeatState.recordSuccess(now, remoteHeartbeatInitialBackoff)
		reportedCapabilities = capabilities
	}

	staleState := staleNoticeState{}
	tryStaleNotice := func() {
		now := time.Now()
		active := cfg.BackupRemoteEnabled() && cfg.BackupRemoteSchedule() != config.BackupRemoteScheduleManual
		mgr := backupsvc.NewManager(cfg, pl, db).
			WithCoordinator(st.BackupCoordinator()).WithInbox(st.Inbox())
		if staleState.shouldNotify(now, mgr.TrackScheduleStale(now, active, remoteBackupStaleAfter)) {
			mgr.NotifyScheduleStale()
		}
	}

	tryHeartbeat()
	trySchedule()
	tryStaleNotice()
	tryPlaySync()
	ticker := newTicker(remoteBackupSchedulerCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			tryHeartbeat()
			trySchedule()
			tryStaleNotice()
			tryPlaySync()
		case <-playSyncRequests:
			playSync.run(ctx, true)
		case <-mediaStopped:
			armAutoBackup()
		case <-autoBackupTimer.C:
			tryAutoBackup()
		case <-ctx.Done():
			return
		}
	}
}

// drainPlaySyncRequest takes a queued play-sync request, if any, without
// waiting, and reports whether there was one.
func drainPlaySyncRequest(requests <-chan struct{}) bool {
	select {
	case <-requests:
		return true
	default:
		return false
	}
}

// playSyncRunner runs play-history sync passes for the scheduler loop and
// for backup runs. Passes are serialized by gate, a one-slot semaphore that
// a waiter can give up on, so a backup run never uploads a snapshot while a
// pass is still marking history as synced. mu guards the pacing state and
// is never held across the network call.
type playSyncRunner struct {
	cfg               *config.Instance
	pl                platforms.Platform
	db                *database.Database
	st                *state.State
	refusedSessions   *backupsvc.RefusedSessions
	gate              chan struct{}
	state             intervalState
	idleConfiguration playSyncConfiguration
	// requested counts immediate-pass requests and served the requests a
	// successful pass covered: one is pending while requested > served. A
	// request that arrives during a pass stays pending after it.
	requested uint64
	served    uint64
	mu        syncutil.Mutex
}

func newPlaySyncRunner(
	cfg *config.Instance, pl platforms.Platform, db *database.Database, st *state.State,
) *playSyncRunner {
	return &playSyncRunner{
		cfg:             cfg,
		pl:              pl,
		db:              db,
		st:              st,
		refusedSessions: backupsvc.NewRefusedSessions(),
		gate:            make(chan struct{}, 1),
		state:           intervalState{backoff: remoteHeartbeatInitialBackoff},
	}
}

// run takes one play-history sync pass when one is due. request marks an
// immediate pass as wanted, which skips the success interval but not the
// failure backoff. Errors are logged; a backup run that calls this goes
// ahead whatever the outcome.
func (p *playSyncRunner) run(ctx context.Context, request bool) {
	if request {
		p.mu.Lock()
		p.requested++
		p.mu.Unlock()
	}
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-p.gate }()

	now := time.Now()
	configuration := currentPlaySyncConfiguration(p.cfg)
	covered, due := p.begin(now, configuration)
	if !due {
		return
	}
	mgr := backupsvc.NewManager(p.cfg, p.pl, p.db).WithRefusedSessions(p.refusedSessions)
	if p.st != nil {
		mgr.WithCoordinator(p.st.BackupCoordinator()).WithInbox(p.st.Inbox())
	}
	info, err := mgr.SyncPlayHistory(ctx)
	p.finish(now, configuration, covered, err)
	if err != nil {
		return
	}
	if info.Uploaded > 0 {
		log.Info().Int("sessions", info.Uploaded).Msg("play history sync completed")
	}
}

// begin reports whether a pass should run now, updating the idle state, and
// the request count the pass covers.
func (p *playSyncRunner) begin(now time.Time, configuration playSyncConfiguration) (covered uint64, due bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !configuration.eligible() {
		p.state.idle = true
		p.state.nextAttempt = time.Time{}
		p.state.backoff = remoteHeartbeatInitialBackoff
		p.idleConfiguration = configuration
		return 0, false
	}
	if p.state.idle && configuration == p.idleConfiguration {
		return 0, false
	}
	p.state.idle = false
	return p.requested, playSyncDue(&p.state, now, p.requested > p.served)
}

// finish records the outcome of a pass started at now that covered the
// requests counted up to covered.
func (p *playSyncRunner) finish(
	now time.Time, configuration playSyncConfiguration, covered uint64, err error,
) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.state.recordSuccess(now, remoteHeartbeatInitialBackoff)
		p.idleConfiguration = playSyncConfiguration{}
		p.served = max(p.served, covered)
		return
	}
	expected := recordPlaySyncError(&p.state, now, err)
	if expected {
		p.idleConfiguration = configuration
	}
	if onlineFailureRequiresWarning(err, expected) {
		event := log.Warn().Err(err).
			Dur("retry_in", p.state.nextAttempt.Sub(now))
		// A validation refusal names the fields it refused. Without
		// them the log says only "Request validation failed", and a
		// single unacceptable row stops the whole device's sync with
		// nothing to act on.
		if apiErr, ok := backupsvc.AsAPIError(err); ok && len(apiErr.Fields) > 0 {
			event = event.Interface("rejected_fields", apiErr.Fields)
		}
		event.Msg("play history sync failed")
	} else {
		log.Debug().Err(err).Msg("play history sync not run")
	}
}

// playSyncDue reports whether a play-history sync pass should run now.
// A session lifecycle or active-heartbeat request bypasses the normal success
// interval, but never the failure backoff.
func playSyncDue(s *intervalState, now time.Time, pending bool) bool {
	if s.idle {
		return false
	}
	if !pending && !s.lastSuccess.IsZero() && now.Sub(s.lastSuccess) < playSyncInterval {
		return false
	}
	return s.nextAttempt.IsZero() || !now.Before(s.nextAttempt)
}

func scheduledRemoteBackupDue(
	now time.Time,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
) bool {
	if !cfg.BackupRemoteEnabled() {
		return false
	}
	schedule := cfg.BackupRemoteSchedule()
	if schedule == config.BackupRemoteScheduleManual {
		return false
	}
	status := backupsvc.NewManager(cfg, pl, db).Status()
	if !remoteAvailabilityAllowsRun(now, &status.Remote) {
		return false
	}
	return remoteBackupDue(now, &status.Remote, schedule)
}

// autoRemoteBackupDue is scheduledRemoteBackupDue for an Auto-Backup run: the
// schedule's interval does not apply, everything else does.
func autoRemoteBackupDue(
	now time.Time,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
) bool {
	if !autoBackupActive(cfg) || !helpers.IsClockReliable(now) {
		return false
	}
	status := backupsvc.NewManager(cfg, pl, db).Status()
	return remoteAvailabilityAllowsRun(now, &status.Remote)
}

// remoteAvailabilityAllowsRun reports whether the last eligibility check
// allows a run, or is old enough that a run should refresh it.
func remoteAvailabilityAllowsRun(now time.Time, remote *models.BackupStatusEntry) bool {
	return remote.Availability == backupsvc.RemoteAvailabilityAvailable ||
		backupsvc.RemoteAvailabilityNeedsRefresh(now, remote)
}

func runScheduledRemoteBackup(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
) {
	runRemoteBackup(ctx, cfg, pl, db, st, pauser, false)
}

// runRemoteBackup runs one automatic cloud backup. auto marks an Auto-Backup
// run, queued by a stopped game, which skips the schedule's interval check.
func runRemoteBackup(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
	st *state.State,
	pauser *syncutil.Pauser,
	auto bool,
) {
	if pauser.IsPaused() {
		return
	}
	due := scheduledRemoteBackupDue
	trigger := "schedule"
	if auto {
		due = autoRemoteBackupDue
		trigger = "auto backup"
	}
	if !due(time.Now(), cfg, pl, db) {
		return
	}
	log.Info().Str("schedule", cfg.BackupRemoteSchedule()).Str("trigger", trigger).
		Msg("running scheduled remote backup")
	mgr := backupsvc.NewManager(cfg, pl, db).WithPauser(pauser)
	if st != nil {
		if _, _, active := st.BackupCoordinator().Active(); active {
			log.Debug().Msg("skipping scheduled remote backup while backup service is busy")
			mgr.RecordScheduledAttempt(backupsvc.AttemptStatusSkipped, backupsvc.AttemptReasonBusy, time.Now())
			return
		}
		mgr.WithCoordinator(st.BackupCoordinator()).WithInbox(st.Inbox())
	}
	availability, refreshErr := mgr.RefreshRemoteAvailability(ctx)
	if refreshErr != nil {
		if onlineFailureRequiresWarning(refreshErr, false) {
			log.Warn().Err(refreshErr).Msg("scheduled remote backup eligibility refresh failed")
		} else {
			log.Debug().Err(refreshErr).Msg("scheduled remote backup eligibility refresh stopped")
		}
		if !errors.Is(refreshErr, context.Canceled) && !backupsvc.IsRemoteUnlinkedError(refreshErr) {
			mgr.RecordScheduledAttempt(backupsvc.AttemptStatusSkipped, backupsvc.AttemptReasonOffline, time.Now())
		}
		return
	}
	if availability != backupsvc.RemoteAvailabilityAvailable {
		log.Info().Str("availability", availability).Msg("skipping scheduled remote backup")
		mgr.RecordScheduledAttempt(backupsvc.AttemptStatusSkipped, backupsvc.AttemptReasonNotAvailable, time.Now())
		return
	}
	info, err := mgr.RunRemote(ctx, backupsvc.RemoteBackupTypeScheduled)
	if err != nil {
		log.Warn().Err(err).Msg("scheduled remote backup failed")
		if status, reason, ok := backupsvc.RemoteFailureAttempt(err); ok {
			mgr.RecordScheduledAttempt(status, reason, time.Now())
		}
		return
	}
	log.Info().
		Int("uploadedFiles", info.UploadedFiles).
		Int("dedupedFiles", info.DedupedFiles).
		Int64("uploadedBytes", info.UploadedBytes).
		Bool("noChanges", info.NoChanges).
		Str("backupID", info.Backup.ID).
		Time("snapshotCreatedAt", info.Backup.CreatedAt).
		Msg("scheduled remote backup completed")
}

func remoteBackupDue(now time.Time, status *models.BackupStatusEntry, schedule string) bool {
	if !helpers.IsClockReliable(now) {
		return false
	}
	interval, ok := remoteBackupScheduleInterval(schedule)
	if !ok {
		return false
	}
	// A failed run retries sooner than the normal cadence; success resets
	// to the full interval.
	if status != nil && status.LastStatus == backupsvc.StatusFailed &&
		remoteBackupFailureRetryInterval < interval {
		interval = remoteBackupFailureRetryInterval
	}
	lastRun, lastRunOK := reliableStatusTime(statusLastRunAt(status))
	lastSuccess, lastSuccessOK := reliableStatusTime(statusLastSuccessAt(status))
	switch {
	case lastRunOK && lastSuccessOK:
		if lastSuccess.After(lastRun) {
			return !now.Before(lastSuccess.Add(interval))
		}
		return !now.Before(lastRun.Add(interval))
	case lastRunOK:
		return !now.Before(lastRun.Add(interval))
	case lastSuccessOK:
		return !now.Before(lastSuccess.Add(interval))
	default:
		return true
	}
}

func statusLastRunAt(status *models.BackupStatusEntry) *string {
	if status == nil {
		return nil
	}
	return status.LastRunAt
}

func statusLastSuccessAt(status *models.BackupStatusEntry) *string {
	if status == nil {
		return nil
	}
	return status.LastSuccessAt
}

func reliableStatusTime(raw *string) (time.Time, bool) {
	if raw == nil || *raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil || !helpers.IsClockReliable(parsed) {
		return time.Time{}, false
	}
	return parsed, true
}

func remoteBackupScheduleInterval(schedule string) (time.Duration, bool) {
	switch schedule {
	case config.BackupRemoteScheduleDaily:
		return 24 * time.Hour, true
	case config.BackupRemoteScheduleWeekly:
		return 7 * 24 * time.Hour, true
	default:
		return 0, false
	}
}

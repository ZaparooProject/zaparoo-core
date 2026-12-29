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
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playheartbeat"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/google/uuid"
	"github.com/jonboulle/clockwork"
	"github.com/mackerelio/go-osstat/uptime"
	"github.com/rs/zerolog/log"
)

// historyMediaName is the name a history row records for active media. An
// indexed title can be empty - a directory whose files all begin with a number
// has that prefix stripped, and a title that is only a number is left with
// nothing - and a blank name is not merely cosmetic: the row cannot be
// uploaded to an account, which stops play-history sync for the whole device.
// Fall back to the filename the way a launch already does for its display
// name, so a row is never written without one.
func historyMediaName(active *models.ActiveMedia) string {
	if active.Name != "" {
		return active.Name
	}
	if active.Path == "" {
		return ""
	}
	mediaType := slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(active.SystemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}
	return filetitle.Parse(helpers.GetPathName(active.Path), false, mediaType)
}

const (
	mediaHistoryUpdateInterval = time.Minute
	activePlaySyncInterval     = 5 * time.Minute
	mediaIdentityLookupTimeout = 2 * time.Second
)

var mediaIdentityRetryDelays = []time.Duration{250 * time.Millisecond, time.Second}

type mediaIdentityLookupFunc func(
	context.Context, database.MediaDBI, string, string,
) (database.MediaIdentity, bool, error)

// playHeartbeatWriter records the running session's play time between the
// row's insert and close. It is satisfied by *playheartbeat.Writer.
type playHeartbeatWriter interface {
	Write(r playheartbeat.Record) error
}

// mediaHistoryTracker encapsulates the state and logic for tracking media history.
// It coordinates between the notification listener and the periodic PlayTime updater.
type mediaHistoryTracker struct {
	clock                     clockwork.Clock
	heartbeat                 playHeartbeatWriter
	currentMediaStartTime     time.Time
	currentMediaStartTimeMono time.Time
	lastPlaySyncRequestAt     time.Time
	st                        *state.State
	cfg                       *config.Instance
	db                        *database.Database
	requestPlaySync           func()
	// historyFinished is called after a row is closed, so the play it holds
	// comes off any time bank as the game ends. Nil does nothing.
	historyFinished func()
	// recordedElsewhere reports media whose history the platform writes. Nil
	// means there is none.
	recordedElsewhere  func(*models.ActiveMedia) bool
	currentHistoryID   string
	currentHistoryDBID int64
	closingHistoryDBID int64
	mu                 syncutil.RWMutex
}

// listen processes media start/stop notifications and records them in the database.
func (t *mediaHistoryTracker) listen(notificationChan <-chan models.Notification) {
	for notif := range notificationChan {
		// Background audio plays in its own slot and is not a session of
		// the active media. Recording it would close the running game's row
		// early and open a second row for the same game.
		if !notifications.IsPrimarySlot(notif) {
			continue
		}
		switch notif.Method {
		case models.NotificationStarted:
			// If a previous session is still open (e.g., a stop notification was
			// dropped), close it now before creating the new entry. This prevents orphaned
			// rows with no EndTime from accumulating in MediaHistory.
			t.mu.RLock()
			prevDBID := t.currentHistoryDBID
			prevStartTime := t.currentMediaStartTime
			prevStartTimeMono := t.currentMediaStartTimeMono
			t.mu.RUnlock()

			if prevDBID != 0 {
				log.Warn().Int64("dbid", prevDBID).
					Msg("media history: closing orphaned entry before new session starts")
				endTime := t.clock.Now()
				var playTime int
				if !prevStartTimeMono.IsZero() {
					playTime = int(time.Since(prevStartTimeMono).Seconds())
				} else if !prevStartTime.IsZero() {
					playTime = int(endTime.Sub(prevStartTime).Seconds())
				}
				if closeErr := t.db.UserDB.CloseMediaHistory(prevDBID, endTime, playTime); closeErr != nil {
					log.Error().Err(closeErr).Int64("dbid", prevDBID).
						Msg("media history: failed to close orphaned entry")
				} else {
					if t.requestPlaySync != nil {
						t.requestPlaySync()
					}
					if t.historyFinished != nil {
						t.historyFinished()
					}
				}
				t.mu.Lock()
				if t.currentHistoryDBID == prevDBID {
					t.currentHistoryDBID = 0
					t.currentHistoryID = ""
					t.currentMediaStartTime = time.Time{}
					t.currentMediaStartTimeMono = time.Time{}
					t.lastPlaySyncRequestAt = time.Time{}
				}
				t.mu.Unlock()
			}

			// Media started - create new history entry
			activeMedia := t.st.ActiveMedia()
			if activeMedia != nil && t.recordedElsewhere != nil && t.recordedElsewhere(activeMedia) {
				continue
			}
			if activeMedia != nil {
				now := t.clock.Now()
				nowMono := time.Now() // Monotonic clock for duration calculation

				// Calculate system uptime for timestamp healing on MiSTer
				systemUptime, uptimeErr := uptime.Get()
				if uptimeErr != nil {
					log.Warn().Err(uptimeErr).Msg("failed to get system uptime, using 0")
					systemUptime = 0
				}
				monotonicStart := int64(systemUptime.Seconds())

				// Determine clock reliability and source
				clockReliable := helpers.IsClockReliable(now)
				var clockSource string
				if clockReliable {
					clockSource = helpers.ClockSourceSystem
				} else {
					clockSource = helpers.ClockSourceEpoch
				}

				entry := &database.MediaHistoryEntry{
					ID:             uuid.New().String(),
					StartTime:      activeMedia.Started,
					SystemID:       activeMedia.SystemID,
					SystemName:     activeMedia.SystemName,
					MediaPath:      activeMedia.Path,
					MediaName:      historyMediaName(activeMedia),
					LauncherID:     activeMedia.LauncherID,
					PlayTime:       0,
					BootUUID:       t.st.BootUUID(),
					MonotonicStart: monotonicStart,
					DurationSec:    0,
					WallDuration:   0,
					TimeSkewFlag:   false,
					ClockReliable:  clockReliable,
					ClockSource:    clockSource,
					CreatedAt:      now,
					UpdatedAt:      now,
				}
				// Attribution is fixed at launch time: the row keeps this
				// profile even if the active profile switches mid-game.
				if activeProfile := t.st.ActiveProfile(); activeProfile != nil {
					profileID := activeProfile.ProfileID
					entry.ProfileID = &profileID
				}
				dbid, addErr := t.db.UserDB.AddMediaHistory(entry)
				if addErr != nil {
					log.Error().Err(addErr).Msg("failed to add media history entry")
				} else {
					t.mu.Lock()
					t.currentHistoryDBID = dbid
					t.currentHistoryID = entry.ID
					t.currentMediaStartTime = activeMedia.Started
					t.currentMediaStartTimeMono = nowMono
					t.mu.Unlock()
					log.Debug().Int64("dbid", dbid).Msg("created media history entry")
					t.requestActivePlaySyncIfDue(dbid, now, true)

					// MediaDB lookup may block behind indexing. Capture lookup keys now,
					// then enrich the durable history row off the notification path.
					systemID, mediaPath := entry.SystemID, entry.MediaPath
					go t.snapshotMediaHistoryIdentity(dbid, systemID, mediaPath)
				}
			}

		case models.NotificationStopped:
			// Media stopped - close history entry
			t.mu.Lock()
			dbid := t.currentHistoryDBID
			startTime := t.currentMediaStartTime
			startTimeMono := t.currentMediaStartTimeMono
			if dbid != 0 {
				t.closingHistoryDBID = dbid
			}
			t.mu.Unlock()

			if dbid != 0 {
				endTime := t.clock.Now()

				// Calculate duration - prefer monotonic if available, fall back to wall-clock
				var playTime int
				if !startTimeMono.IsZero() {
					// Use monotonic clock (more accurate, handles sleep)
					endTimeMono := time.Now()
					playTime = int(endTimeMono.Sub(startTimeMono).Seconds())
				} else {
					// Fall back to wall-clock (for tests or if mono not initialized)
					playTime = int(endTime.Sub(startTime).Seconds())
				}

				closeErr := t.db.UserDB.CloseMediaHistory(dbid, endTime, playTime)
				if closeErr != nil {
					log.WithLevel(database.StorageFailureLevel(closeErr)).Err(closeErr).Int64("dbid", dbid).
						Msg("failed to close media history entry")
					t.mu.Lock()
					if t.closingHistoryDBID == dbid {
						t.closingHistoryDBID = 0
					}
					t.mu.Unlock()
				} else {
					t.mu.Lock()
					if t.currentHistoryDBID == dbid {
						t.currentHistoryDBID = 0
						t.currentHistoryID = ""
						t.currentMediaStartTime = time.Time{}
						t.currentMediaStartTimeMono = time.Time{}
						t.lastPlaySyncRequestAt = time.Time{}
					}
					if t.closingHistoryDBID == dbid {
						t.closingHistoryDBID = 0
					}
					t.mu.Unlock()
					log.Debug().Int64("dbid", dbid).Int("playTime", playTime).Msg("closed media history entry")
					if t.requestPlaySync != nil {
						t.requestPlaySync()
					}
					if t.historyFinished != nil {
						t.historyFinished()
					}
				}
			}
		}
	}
}

// lookupMediaIdentityWithRetry distinguishes a definitive unindexed path from
// transient MediaDB failures. retryDelays bounds attempts to len(delays)+1.
func lookupMediaIdentityWithRetry(
	ctx context.Context,
	mediaDB database.MediaDBI,
	systemID string,
	path string,
	attemptTimeout time.Duration,
	retryDelays []time.Duration,
	lookup mediaIdentityLookupFunc,
) (database.MediaIdentity, bool, error) {
	if lookup == nil {
		lookup = database.LookupMediaIdentity
	}

	var lastErr error
	for attempt := 0; attempt <= len(retryDelays); attempt++ {
		if err := ctx.Err(); err != nil {
			return database.MediaIdentity{}, false, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		identity, found, err := lookup(attemptCtx, mediaDB, systemID, path)
		cancel()
		if err == nil {
			return identity, found, nil
		}
		lastErr = err
		if attempt == len(retryDelays) {
			break
		}

		timer := time.NewTimer(retryDelays[attempt])
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return database.MediaIdentity{}, false, ctx.Err()
		}
	}
	return database.MediaIdentity{}, false, lastErr
}

// lookupMediaIdentity snapshots scanner-derived identity for launched media.
// A file launched from outside the index gets the identity the indexer would
// give it, but only while MediaDB is settled: mid-index, a library game may
// just not be indexed yet, so it is left for the sweep to resolve from its
// indexed row. Transient failures retry within a small bound without
// blocking notifications.
func (t *mediaHistoryTracker) lookupMediaIdentity(
	ctx context.Context, systemID, path string,
) (database.MediaIdentity, bool, error) {
	identity, found, err := lookupMediaIdentityWithRetry(
		ctx,
		t.db.MediaDB,
		systemID,
		path,
		mediaIdentityLookupTimeout,
		mediaIdentityRetryDelays,
		database.LookupMediaIdentity,
	)
	if err != nil || found || t.db.MediaDB == nil {
		return identity, found, err
	}
	identity, found = mediascanner.FallbackMediaIdentity(t.cfg, systemID, path)
	if !found || !mediascanner.MediaDBSettled(t.db.MediaDB) {
		return database.MediaIdentity{}, false, nil
	}
	return identity, true, nil
}

// snapshotMediaHistoryIdentity enriches a persisted entry without blocking notifications.
func (t *mediaHistoryTracker) snapshotMediaHistoryIdentity(dbid int64, systemID, path string) {
	ctx := context.Background()
	if t.st != nil {
		ctx = t.st.GetContext()
	}
	identity, found, lookupErr := t.lookupMediaIdentity(ctx, systemID, path)
	if lookupErr != nil {
		if ctx.Err() == nil {
			log.Warn().Err(lookupErr).Int64("dbid", dbid).Msg("failed to resolve media history identity")
		}
		return
	}
	if !found {
		return
	}
	updated, err := t.db.UserDB.UpdateMediaHistoryIdentity(dbid, &identity)
	if err != nil {
		log.Warn().Err(err).Int64("dbid", dbid).Msg("failed to store media history identity")
		return
	}
	if updated && t.requestPlaySync != nil {
		t.requestPlaySync()
	}
}

// requestActivePlaySyncIfDue requests an immediate now-playing upload at
// session start, then no more than once per activePlaySyncInterval. The DBID
// check prevents a late updater tick from requesting a session already closing.
func (t *mediaHistoryTracker) requestActivePlaySyncIfDue(dbid int64, now time.Time, force bool) {
	if t.requestPlaySync == nil {
		return
	}

	t.mu.Lock()
	if t.currentHistoryDBID != dbid || t.closingHistoryDBID == dbid {
		t.mu.Unlock()
		return
	}
	if !force && !t.lastPlaySyncRequestAt.IsZero() &&
		now.Before(t.lastPlaySyncRequestAt.Add(activePlaySyncInterval)) {
		t.mu.Unlock()
		return
	}
	t.lastPlaySyncRequestAt = now
	requestPlaySync := t.requestPlaySync
	t.mu.Unlock()

	requestPlaySync()
}

// activePlaySyncDue reports whether the open session is due a now-playing
// upload: play sync is on, the session is still current and not closing,
// and activePlaySyncInterval has passed since the last request.
func (t *mediaHistoryTracker) activePlaySyncDue(dbid int64, now time.Time) bool {
	if t.requestPlaySync == nil || t.cfg == nil || !t.cfg.PlaytimeSyncEnabled() {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.currentHistoryDBID != dbid || t.closingHistoryDBID == dbid {
		return false
	}
	return t.lastPlaySyncRequestAt.IsZero() ||
		!now.Before(t.lastPlaySyncRequestAt.Add(activePlaySyncInterval))
}

// updatePlayTime records the running session's play time every interval,
// limiting what a crash or power-off loses to one interval. MiSTer sessions
// usually end by switching the console off, so this bounds how far they
// undercount; limits enforcement does not depend on it because it tracks the
// running session in memory.
//
// Each tick goes to the play heartbeat file, an in-place write of one small
// block, and boot recovery reads it back. The history row itself is only
// updated when play sync is due to upload it, so a running game does not
// commit to the user database every minute.
func (t *mediaHistoryTracker) updatePlayTime(ctx context.Context) {
	ticker := t.clock.NewTicker(mediaHistoryUpdateInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.Chan():
			t.mu.RLock()
			dbid := t.currentHistoryDBID
			id := t.currentHistoryID
			closingDBID := t.closingHistoryDBID
			startTime := t.currentMediaStartTime
			startTimeMono := t.currentMediaStartTimeMono
			t.mu.RUnlock()

			if dbid == 0 || dbid == closingDBID {
				continue
			}
			// Calculate duration - prefer monotonic if available, fall back to wall-clock
			var playTime int
			switch {
			case !startTimeMono.IsZero():
				// Use monotonic clock (more accurate, handles sleep/hibernate)
				playTime = int(time.Since(startTimeMono).Seconds())
			case !startTime.IsZero():
				// Fall back to wall-clock (for tests or if mono not initialized)
				playTime = int(t.clock.Since(startTime).Seconds())
			default:
				// No valid start time - skip update
				continue
			}

			// Sampled with the play time, so a slow heartbeat write cannot
			// push the sync-due check onto a later tick's time.
			now := t.clock.Now()
			if t.heartbeat != nil && id != "" {
				hbErr := t.heartbeat.Write(playheartbeat.Record{SessionID: id, DBID: dbid, PlayTime: playTime})
				if hbErr != nil {
					log.Warn().Err(hbErr).Msg("failed to write play heartbeat")
				}
			}

			if !t.activePlaySyncDue(dbid, now) {
				continue
			}
			if updateErr := t.db.UserDB.UpdateMediaHistoryTime(dbid, playTime); updateErr != nil {
				log.Warn().Err(updateErr).Msg("failed to update media history play time")
				continue
			}
			log.Debug().Int64("dbid", dbid).Int("playTime", playTime).Msg("updated media history play time")
			t.requestActivePlaySyncIfDue(dbid, now, false)
		case <-ctx.Done():
			return
		}
	}
}

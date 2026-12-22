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

package userdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/rs/zerolog/log"
)

// AddMediaHistory adds a new media history entry and returns the DBID.
func (db *UserDB) AddMediaHistory(entry *database.MediaHistoryEntry) (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlAddMediaHistory(db.ctx, db.sql.Load(), entry)
}

// UpdateMediaHistoryTime updates only the PlayTime for currently playing media.
func (db *UserDB) UpdateMediaHistoryTime(dbid int64, playTime int) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	return sqlUpdateMediaHistoryTime(db.ctx, db.sql.Load(), dbid, playTime)
}

// CloseHangingMediaHistoryWithHeartbeat is CloseHangingMediaHistory after
// raising the heartbeat's session to the play time it recorded, in one
// transaction: a session is never closed with its heartbeat unapplied. It
// reports whether the heartbeat changed the session.
func (db *UserDB) CloseHangingMediaHistoryWithHeartbeat(hb database.MediaHistoryHeartbeat) (bool, error) {
	if db.sql.Load() == nil {
		return false, ErrNullSQL
	}
	return sqlCloseHangingMediaHistoryWithHeartbeat(db.ctx, db.sql.Load(), hb)
}

// UpdateMediaHistoryIdentity stores a complete scanner identity snapshot and
// reports whether this policy version changed the history row.
func (db *UserDB) UpdateMediaHistoryIdentity(dbid int64, identity *database.MediaIdentity) (bool, error) {
	if db.sql.Load() == nil {
		return false, ErrNullSQL
	}
	return sqlUpdateMediaHistoryIdentity(db.ctx, db.sql.Load(), dbid, identity)
}

// UpdateMediaHistoryIdentityAndPath is UpdateMediaHistoryIdentity plus a
// MediaPath correction, for backfilling legacy rows recorded under a
// non-path external identifier (e.g. a MiSTer arcade set name).
func (db *UserDB) UpdateMediaHistoryIdentityAndPath(
	dbid int64, path string, identity *database.MediaIdentity,
) (bool, error) {
	if db.sql.Load() == nil {
		return false, ErrNullSQL
	}
	return sqlUpdateMediaHistoryIdentityAndPath(db.ctx, db.sql.Load(), dbid, path, identity)
}

// CloseMediaHistory finalizes a media history entry with end time and final play time.
func (db *UserDB) CloseMediaHistory(dbid int64, endTime time.Time, playTime int) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	err := sqlCloseMediaHistory(db.ctx, db.sql.Load(), dbid, endTime, playTime)
	if database.IsCorruptionError(err) {
		db.NoteCorruption(err)
	}
	return err
}

// GetMediaHistory retrieves media history entries with pagination and optional system filtering.
func (db *UserDB) GetMediaHistory(systemIDs []string, lastID int64, limit int) ([]database.MediaHistoryEntry, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	return sqlGetMediaHistory(db.ctx, db.sql.Load(), systemIDs, nil, lastID, limit)
}

// GetDistinctMediaHistory returns the newest lean history row for each
// (system, media path) identity, ordered for stable cursor pagination.
func (db *UserDB) GetDistinctMediaHistory(
	ctx context.Context, systemIDs []string, lastID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	return sqlGetDistinctMediaHistory(ctx, db.sql.Load(), systemIDs, lastID, limit)
}

// GetLatestMediaHistory retrieves the most recent media history entry with no enrichment.
func (db *UserDB) GetLatestMediaHistory() (database.MediaHistoryEntry, bool, error) {
	if db.sql.Load() == nil {
		return database.MediaHistoryEntry{}, false, ErrNullSQL
	}
	entry, found, err := sqlGetLatestMediaHistory(db.ctx, db.sql.Load())
	if database.IsCorruptionError(err) {
		db.NoteCorruption(err)
	}
	return entry, found, err
}

// GetMediaHistoryTop returns aggregated media history grouped by SystemID+MediaName,
// sorted by total play time descending.
func (db *UserDB) GetMediaHistoryTop(
	systemIDs []string, since *time.Time, limit int, live *database.LiveMediaSession,
) ([]database.MediaHistoryTopEntry, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	return sqlGetMediaHistoryTop(db.ctx, db.sql.Load(), systemIDs, since, limit, live)
}

// mediaPlayTotalsSQL adds up each path's sessions. The path's identity is the
// one its most recent session recorded.
const mediaPlayTotalsSQL = `
	SELECT sub.SystemID, sub.MediaPath, sub.TotalPlayTime, sub.SessionCount,
		sub.LastPlayedAt, mh2.MediaIdentity
	FROM (
		SELECT SystemID, MediaPath,
			SUM(PlayTime) AS TotalPlayTime,
			COUNT(*) AS SessionCount,
			MAX(StartTime) AS LastPlayedAt,
			MAX(DBID) AS LatestDBID
		FROM MediaHistory
		WHERE ` + notDeleted + ` AND PlayTime >= ? AND StartTime >= ? AND %s
		GROUP BY SystemID, MediaPath
	) sub
	INNER JOIN MediaHistory mh2 ON mh2.DBID = sub.LatestDBID
	ORDER BY sub.LastPlayedAt DESC, sub.LatestDBID DESC
	LIMIT ?`

// GetMediaPlayTotals adds up the play of each media path for one profile.
func (db *UserDB) GetMediaPlayTotals(
	ctx context.Context, profileID string, since time.Time, minSessionSecs, limit int,
) ([]database.MediaPlayTotal, error) {
	conn := db.sql.Load()
	if conn == nil {
		return nil, ErrNullSQL
	}
	args := []any{minSessionSecs, since.Unix()}
	profileCondition := "ProfileID IS NULL"
	if profileID != "" {
		profileCondition = "ProfileID = ?"
		args = append(args, profileID)
	}
	args = append(args, limit)

	//nolint:gosec // Safe: the condition is one of two fixed strings
	rows, err := conn.QueryContext(ctx, fmt.Sprintf(mediaPlayTotalsSQL, profileCondition), args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query media play totals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var totals []database.MediaPlayTotal
	for rows.Next() {
		var total database.MediaPlayTotal
		var lastPlayedUnix int64
		var rawIdentity sql.NullString
		if err := rows.Scan(
			&total.SystemID, &total.MediaPath, &total.PlayTime, &total.SessionCount,
			&lastPlayedUnix, &rawIdentity,
		); err != nil {
			return nil, fmt.Errorf("failed to scan media play total: %w", err)
		}
		total.MediaIdentity = database.DecodeMediaIdentity(rawIdentity.String)
		total.LastPlayedAt = time.Unix(lastPlayedUnix, 0)
		totals = append(totals, total)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating media play totals: %w", err)
	}
	return totals, nil
}

// MediaHistoryVersion changes when a session starts or ends. A running
// session rewrites its play time every minute, which must not count as a
// change, so the newest row and the number of open rows stand for the table.
func (db *UserDB) MediaHistoryVersion(ctx context.Context) (string, error) {
	conn := db.sql.Load()
	if conn == nil {
		return "", ErrNullSQL
	}
	var newest, open int64
	err := conn.QueryRowContext(ctx, `SELECT
		(SELECT COALESCE(MAX(DBID), 0) FROM MediaHistory),
		(SELECT COUNT(*) FROM MediaHistory WHERE EndTime IS NULL)`).Scan(&newest, &open)
	if err != nil {
		return "", fmt.Errorf("failed to read media history version: %w", err)
	}
	return fmt.Sprintf("%d.%d", newest, open), nil
}

// CloseHangingMediaHistory closes any media history entries left open from unclean shutdowns.
// It sets EndTime = StartTime + PlayTime for entries where EndTime is NULL.
func (db *UserDB) CloseHangingMediaHistory() error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	return sqlCloseHangingMediaHistory(db.ctx, db.sql.Load())
}

// CleanupMediaHistory removes media history older than the retention period.
// When requireSynced is true, only server-acknowledged versions are removed.
func (db *UserDB) CleanupMediaHistory(retentionDays int, requireSynced bool) (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlCleanupMediaHistory(db.ctx, db.sql.Load(), retentionDays, requireSynced)
}

// HealTimestamps corrects timestamps for records created with unreliable clocks (MiSTer boot without NTP).
// When NTP syncs, this reconstructs correct timestamps using: TrueStartTime = TrueBootTime + MonotonicStart
func (db *UserDB) HealTimestamps(bootUUID string, trueBootTime time.Time) (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlHealTimestamps(db.ctx, db.sql.Load(), bootUUID, trueBootTime)
}

// SumMediaPlayTimeForDay returns the total seconds of completed play-time that
// overlaps with the day starting at dayStart. Sessions that span midnight are
// pro-rated: only the portion after dayStart is counted. The currently-active
// session (EndTime IS NULL) is excluded; callers add it separately.
func (db *UserDB) SumMediaPlayTimeForDay(dayStart time.Time) (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlSumMediaPlayTimeForDay(db.ctx, db.sql.Load(), dayStart, nil)
}

// SumMediaPlayTimeForDayByProfile is SumMediaPlayTimeForDay scoped to
// history attributed to a single profile. History with no profile (the
// shared profile) is counted by SumMediaPlayTimeForDay, which sums all
// rows: shared limits are device-level, so deactivating a profile must not
// grant a fresh daily allowance.
func (db *UserDB) SumMediaPlayTimeForDayByProfile(dayStart time.Time, profileID string) (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlSumMediaPlayTimeForDay(db.ctx, db.sql.Load(), dayStart, &profileID)
}

/*
 * Internal SQL functions
 */

// historyExecer is satisfied by both *sql.DB and *sql.Tx, so a session
// reconciliation can write a MediaHistory row in the same transaction as the
// external-session state it derives from.
type historyExecer interface {
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

func sqlAddMediaHistory(ctx context.Context, db historyExecer, entry *database.MediaHistoryEntry) (int64, error) {
	stmt, err := db.PrepareContext(ctx, `
		INSERT INTO MediaHistory(
			ID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID, PlayTime,
			BootUUID, MonotonicStart, DurationSec, WallDuration, TimeSkewFlag,
			ClockReliable, ClockSource, CreatedAt, UpdatedAt, DeviceID, ProfileID, Tags,
			MediaIdentity, MediaIdentityPolicyVersion, SessionSource, SessionConfidence
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare media history insert statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var deviceID any
	if entry.DeviceID != nil {
		deviceID = *entry.DeviceID
	}
	var profileID any
	if entry.ProfileID != nil {
		profileID = *entry.ProfileID
	}
	identityPolicyVersion := 0
	if entry.MediaIdentity != nil {
		identityPolicyVersion = entry.MediaIdentity.PolicyVersion
	}
	sessionSource := entry.SessionSource
	if sessionSource == "" {
		sessionSource = "active_media"
	}
	sessionConfidence := entry.SessionConfidence
	if sessionConfidence == "" {
		sessionConfidence = "unspecified"
	}

	result, err := stmt.ExecContext(ctx,
		entry.ID,
		entry.StartTime.Unix(),
		entry.SystemID,
		entry.SystemName,
		entry.MediaPath,
		entry.MediaName,
		entry.LauncherID,
		entry.PlayTime,
		entry.BootUUID,
		entry.MonotonicStart,
		entry.DurationSec,
		entry.WallDuration,
		entry.TimeSkewFlag,
		entry.ClockReliable,
		entry.ClockSource,
		entry.CreatedAt.Unix(),
		entry.UpdatedAt.Unix(),
		deviceID,
		profileID,
		database.EncodeTagStrings(entry.Tags),
		database.EncodeMediaIdentity(entry.MediaIdentity),
		identityPolicyVersion,
		sessionSource,
		sessionConfidence,
	)
	if err != nil {
		return 0, fmt.Errorf("failed to execute media history insert: %w", err)
	}

	dbid, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("failed to get last insert ID: %w", err)
	}

	return dbid, nil
}

func sqlUpdateMediaHistoryTime(ctx context.Context, db *sql.DB, dbid int64, playTime int) error {
	stmt, err := db.PrepareContext(ctx, `
		UPDATE MediaHistory
		SET PlayTime = ?, DurationSec = ?, UpdatedAt = MAX(?, UpdatedAt + 1), SyncedAt = NULL
		WHERE DBID = ?;
	`)
	if err != nil {
		return fmt.Errorf("failed to prepare media history time update statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	_, err = stmt.ExecContext(ctx, playTime, playTime, time.Now().Unix(), dbid)
	if err != nil {
		return fmt.Errorf("failed to execute media history time update: %w", err)
	}

	return nil
}

func sqlCloseHangingMediaHistoryWithHeartbeat(
	ctx context.Context, db *sql.DB, hb database.MediaHistoryHeartbeat,
) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin hanging media history close: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// DBIDs can be reused after a row is deleted, so the row's ID must match
	// too. Only a forward move is applied; UpdatedAt and SyncedAt are set by
	// the close that follows.
	result, err := tx.ExecContext(ctx, `
		UPDATE MediaHistory
		SET PlayTime = ?, DurationSec = ?
		WHERE DBID = ? AND ID = ? AND EndTime IS NULL
		  AND SessionSource = 'active_media' AND PlayTime < ?;
	`, hb.PlayTime, hb.PlayTime, hb.DBID, hb.SessionID, hb.PlayTime)
	if err != nil {
		return false, fmt.Errorf("failed to apply media history heartbeat: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to read media history heartbeat result: %w", err)
	}
	closed, err := tx.ExecContext(ctx, closeHangingMediaHistorySQL)
	if err != nil {
		return false, fmt.Errorf("failed to close hanging media entries: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit hanging media history close: %w", err)
	}
	if closedRows, _ := closed.RowsAffected(); closedRows > 0 {
		log.Info().Msgf("closed %d hanging media history entries", closedRows)
	}
	return rows > 0, nil
}

// historyIdentityName is the MediaName an identity snapshot writes, or nil to
// keep the row's own. A media database indexed before empty titles fell back
// to the unstripped name can still resolve a blank display name, and writing
// it would undo the fallback the row was recorded with: the account refuses a
// session without a name.
func historyIdentityName(identity *database.MediaIdentity) any {
	if strings.TrimSpace(identity.DisplayName) == "" {
		return nil
	}
	return identity.DisplayName
}

func sqlUpdateMediaHistoryIdentity(
	ctx context.Context, db *sql.DB, dbid int64, identity *database.MediaIdentity,
) (bool, error) {
	if identity == nil {
		return false, errors.New("media history identity is required")
	}
	result, err := db.ExecContext(ctx, `
		UPDATE MediaHistory
		SET MediaName = COALESCE(?, MediaName), Tags = ?, MediaIdentity = ?, MediaIdentityPolicyVersion = ?,
		    UpdatedAt = MAX(?, UpdatedAt + 1), SyncedAt = NULL
		WHERE DBID = ?
		  AND (
		    MediaIdentityPolicyVersion < ? OR
		    (MediaIdentityPolicyVersion = ? AND MediaIdentity = '')
		  );
	`,
		historyIdentityName(identity),
		database.EncodeTagStrings(identity.LegacyTags()),
		database.EncodeMediaIdentity(identity),
		identity.PolicyVersion,
		time.Now().Unix(),
		dbid,
		identity.PolicyVersion,
		identity.PolicyVersion,
	)
	if err != nil {
		return false, fmt.Errorf("failed to execute media history identity update: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to count media history identity update: %w", err)
	}
	return rows > 0, nil
}

// sqlUpdateMediaHistoryIdentityAndPath is sqlUpdateMediaHistoryIdentity plus
// a MediaPath correction. DBID, ID (session UUID), StartTime/EndTime,
// PlayTime, and ProfileID are untouched.
func sqlUpdateMediaHistoryIdentityAndPath(
	ctx context.Context, db *sql.DB, dbid int64, path string, identity *database.MediaIdentity,
) (bool, error) {
	if identity == nil {
		return false, errors.New("media history identity is required")
	}
	if path == "" {
		return false, errors.New("media history path is required")
	}
	result, err := db.ExecContext(ctx, `
		UPDATE MediaHistory
		SET MediaPath = ?, MediaName = COALESCE(?, MediaName), Tags = ?, MediaIdentity = ?,
		    MediaIdentityPolicyVersion = ?,
		    UpdatedAt = MAX(?, UpdatedAt + 1), SyncedAt = NULL
		WHERE DBID = ?
		  AND (
		    MediaIdentityPolicyVersion < ? OR
		    (MediaIdentityPolicyVersion = ? AND MediaIdentity = '') OR
		    MediaPath <> ?
		  );
	`,
		path,
		historyIdentityName(identity),
		database.EncodeTagStrings(identity.LegacyTags()),
		database.EncodeMediaIdentity(identity),
		identity.PolicyVersion,
		time.Now().Unix(),
		dbid,
		identity.PolicyVersion,
		identity.PolicyVersion,
		path,
	)
	if err != nil {
		return false, fmt.Errorf("failed to execute media history identity and path update: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to count media history identity and path update: %w", err)
	}
	return rows > 0, nil
}

func sqlCloseMediaHistory(ctx context.Context, db *sql.DB, dbid int64, endTime time.Time, playTime int) error {
	stmt, err := db.PrepareContext(ctx, `
		UPDATE MediaHistory
		SET EndTime = ?, PlayTime = ?, DurationSec = ?, UpdatedAt = MAX(?, UpdatedAt + 1),
		    WallDuration = (? - StartTime), SyncedAt = NULL
		WHERE DBID = ?;
	`)
	if err != nil {
		return fmt.Errorf("failed to prepare media history close statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	// Use endTime as the wall-clock candidate. SQL advances UpdatedAt by at
	// least one second so concurrent sync acknowledgements can compare exact
	// local versions even when two changes happen in the same second.
	endUnix := endTime.Unix()
	_, err = stmt.ExecContext(ctx, endUnix, playTime, playTime, endUnix, endUnix, dbid)
	if err != nil {
		return fmt.Errorf("failed to execute media history close: %w", err)
	}

	return nil
}

func sqlGetMediaHistory(
	ctx context.Context, db *sql.DB, systemIDs []string, profileID *string, lastID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}

	list := make([]database.MediaHistoryEntry, 0, limit)

	// Use token-based pagination (similar to history)
	if lastID == 0 {
		lastID = math.MaxInt64
	}

	// Withdrawn rows (a provisional session never confirmed) stay in the
	// table only so a sync can report the withdrawal; they are not history.
	conditions := []string{"DBID < ?", notDeleted}
	args := make([]any, 0, len(systemIDs)+3)
	args = append(args, lastID)

	if len(systemIDs) == 1 {
		conditions = append(conditions, "SystemID = ?")
		args = append(args, systemIDs[0])
	} else if len(systemIDs) > 1 {
		placeholders := make([]string, len(systemIDs))
		for i, id := range systemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		conditions = append(conditions, "SystemID IN ("+strings.Join(placeholders, ", ")+")")
	}

	if profileID != nil {
		conditions = append(conditions, "ProfileID = ?")
		args = append(args, *profileID)
	}

	where := strings.Join(conditions, " AND ")
	args = append(args, limit)
	queryStarted := time.Now()

	//nolint:gosec // where clause uses only hardcoded column names, not user input
	query := fmt.Sprintf(`
		SELECT
			DBID, ID, StartTime, EndTime, SystemID, SystemName,
			MediaPath, MediaName, LauncherID, PlayTime,
			BootUUID, MonotonicStart, DurationSec, WallDuration, TimeSkewFlag,
			ClockReliable, ClockSource, CreatedAt, UpdatedAt, DeviceID, ProfileID, Tags,
			MediaIdentity, SessionSource, SessionConfidence
		FROM MediaHistory
		WHERE %s
		ORDER BY DBID DESC
		LIMIT ?;
	`, where)

	q, err := db.PrepareContext(ctx, query)
	if err != nil {
		return list, fmt.Errorf("failed to prepare media history query statement: %w", err)
	}
	defer func() {
		if closeErr := q.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := q.QueryContext(ctx, args...)
	if err != nil {
		return list, fmt.Errorf("failed to query media history: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	for rows.Next() {
		var entry database.MediaHistoryEntry
		var startTimeUnix int64
		var endTimeUnix sql.NullInt64
		var createdAtUnix, updatedAtUnix int64
		var id, clockSource sql.NullString
		var deviceID, rowProfileID sql.NullString
		var rawTags, rawIdentity string

		err = rows.Scan(
			&entry.DBID,
			&id,
			&startTimeUnix,
			&endTimeUnix,
			&entry.SystemID,
			&entry.SystemName,
			&entry.MediaPath,
			&entry.MediaName,
			&entry.LauncherID,
			&entry.PlayTime,
			&entry.BootUUID,
			&entry.MonotonicStart,
			&entry.DurationSec,
			&entry.WallDuration,
			&entry.TimeSkewFlag,
			&entry.ClockReliable,
			&clockSource,
			&createdAtUnix,
			&updatedAtUnix,
			&deviceID,
			&rowProfileID,
			&rawTags,
			&rawIdentity,
			&entry.SessionSource,
			&entry.SessionConfidence,
		)
		if err != nil {
			return list, fmt.Errorf("failed to scan media history row: %w", err)
		}

		if id.Valid {
			entry.ID = id.String
		}
		if clockSource.Valid {
			entry.ClockSource = clockSource.String
		}
		if deviceID.Valid {
			deviceStr := deviceID.String
			entry.DeviceID = &deviceStr
		}
		if rowProfileID.Valid {
			profileStr := rowProfileID.String
			entry.ProfileID = &profileStr
		}
		entry.Tags = database.DecodeTagStrings(rawTags)
		entry.MediaIdentity = database.DecodeMediaIdentity(rawIdentity)

		entry.StartTime = time.Unix(startTimeUnix, 0)
		if endTimeUnix.Valid {
			endTime := time.Unix(endTimeUnix.Int64, 0)
			entry.EndTime = &endTime
		}
		entry.CreatedAt = time.Unix(createdAtUnix, 0)
		entry.UpdatedAt = time.Unix(updatedAtUnix, 0)

		list = append(list, entry)
	}

	if err = rows.Err(); err != nil {
		return list, fmt.Errorf("error iterating media history rows: %w", err)
	}

	log.Debug().
		Int("systems", len(systemIDs)).
		Int("rows", len(list)).
		Dur("queryDuration", time.Since(queryStarted)).
		Msg("media history query timing")

	return list, nil
}

// notDeleted keeps a withdrawn row out of every local read. It stays in the
// table only so a play-history sync can report the withdrawal.
const notDeleted = "COALESCE(IsDeleted, 0) = 0"

func sqlGetDistinctMediaHistory(
	ctx context.Context, db *sql.DB, systemIDs []string, lastID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if lastID == 0 {
		lastID = math.MaxInt64
	}

	args := make([]any, 0, len(systemIDs)+2)
	args = append(args, lastID)
	systemFilter := ""
	switch len(systemIDs) {
	case 0:
	case 1:
		systemFilter = " AND history.SystemID = ?"
		args = append(args, systemIDs[0])
	default:
		placeholders := make([]string, len(systemIDs))
		for i, systemID := range systemIDs {
			placeholders[i] = "?"
			args = append(args, systemID)
		}
		systemFilter = " AND history.SystemID IN (" + strings.Join(placeholders, ", ") + ")"
	}
	args = append(args, limit)

	// A row is listed only when no newer live session exists for the same
	// media, so an older session never reappears on a later page. Withdrawn
	// rows are skipped on both sides: one is never listed, and one never
	// hides that media's real latest session. Walking DBID downwards and
	// probing idx_media_history_media per row reads about a page of history
	// instead of grouping every row ever recorded.
	//nolint:gosec // systemFilter contains only fixed SQL and placeholders.
	query := fmt.Sprintf(`
		SELECT
			history.DBID, history.StartTime, history.EndTime,
			history.SystemID, history.SystemName, history.MediaPath,
			history.MediaName, history.LauncherID, history.PlayTime,
			history.SessionSource, history.SessionConfidence, history.MediaIdentity
		FROM MediaHistory AS history
		WHERE history.DBID < ?
		  AND COALESCE(history.IsDeleted, 0) = 0%s
		  AND NOT EXISTS (
			SELECT 1 FROM MediaHistory AS newer
			WHERE newer.SystemID = history.SystemID
			  AND newer.MediaPath = history.MediaPath
			  AND newer.DBID > history.DBID
			  AND COALESCE(newer.IsDeleted, 0) = 0
		  )
		ORDER BY history.DBID DESC
		LIMIT ?;
	`, systemFilter)

	list := make([]database.MediaHistoryEntry, 0, limit)
	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return list, fmt.Errorf("failed to query distinct media history: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close distinct media history rows")
		}
	}()

	for rows.Next() {
		var entry database.MediaHistoryEntry
		var startTimeUnix int64
		var endTimeUnix sql.NullInt64
		var rawIdentity string
		if scanErr := rows.Scan(
			&entry.DBID,
			&startTimeUnix,
			&endTimeUnix,
			&entry.SystemID,
			&entry.SystemName,
			&entry.MediaPath,
			&entry.MediaName,
			&entry.LauncherID,
			&entry.PlayTime,
			&entry.SessionSource,
			&entry.SessionConfidence,
			&rawIdentity,
		); scanErr != nil {
			return list, fmt.Errorf("failed to scan distinct media history row: %w", scanErr)
		}
		entry.MediaIdentity = database.DecodeMediaIdentity(rawIdentity)
		entry.StartTime = time.Unix(startTimeUnix, 0)
		if endTimeUnix.Valid {
			endTime := time.Unix(endTimeUnix.Int64, 0)
			entry.EndTime = &endTime
		}
		list = append(list, entry)
	}
	if err = rows.Err(); err != nil {
		return list, fmt.Errorf("error iterating distinct media history rows: %w", err)
	}

	log.Debug().
		Int("systems", len(systemIDs)).
		Int("rows", len(list)).
		Dur("queryDuration", time.Since(queryStarted)).
		Msg("distinct media history query timing")
	return list, nil
}

func sqlGetLatestMediaHistory(ctx context.Context, db *sql.DB) (database.MediaHistoryEntry, bool, error) {
	stmt, err := db.PrepareContext(ctx, `
		SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID
		FROM MediaHistory
		WHERE `+notDeleted+`
		ORDER BY DBID DESC
		LIMIT 1;
	`)
	if err != nil {
		return database.MediaHistoryEntry{}, false,
			fmt.Errorf("failed to prepare latest media history query statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var entry database.MediaHistoryEntry
	var startTimeUnix int64
	err = stmt.QueryRowContext(ctx).Scan(
		&entry.DBID,
		&startTimeUnix,
		&entry.SystemID,
		&entry.SystemName,
		&entry.MediaPath,
		&entry.MediaName,
		&entry.LauncherID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return database.MediaHistoryEntry{}, false, nil
		}
		return database.MediaHistoryEntry{}, false, fmt.Errorf("failed to scan latest media history row: %w", err)
	}

	entry.StartTime = time.Unix(startTimeUnix, 0)
	return entry, true, nil
}

// closeHangingMediaHistorySQL closes entries where EndTime is NULL, with
// EndTime = StartTime + PlayTime seconds. Only Core's own tracker
// (active_media) ever left a row hanging like this; an externally-timed row's
// own platform reconciles or stales it, with its ExternalSessions state kept
// consistent, which this blind sweep cannot do.
const closeHangingMediaHistorySQL = `
	UPDATE MediaHistory
	SET EndTime = StartTime + PlayTime,
	    DurationSec = PlayTime,
	    WallDuration = PlayTime,
	    UpdatedAt = MAX(unixepoch(), UpdatedAt + 1),
	    SyncedAt = NULL
	WHERE EndTime IS NULL AND SessionSource = 'active_media';
`

func sqlCloseHangingMediaHistory(ctx context.Context, db *sql.DB) error {
	stmt, err := db.PrepareContext(ctx, closeHangingMediaHistorySQL)
	if err != nil {
		return fmt.Errorf("failed to prepare close hanging media statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	result, err := stmt.ExecContext(ctx)
	if err != nil {
		return fmt.Errorf("failed to close hanging media entries: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows > 0 {
		log.Info().Msgf("closed %d hanging media history entries", rows)
	}

	return nil
}

func sqlCleanupMediaHistory(
	ctx context.Context, db *sql.DB, retentionDays int, requireSynced bool,
) (int64, error) {
	cutoffTime := time.Now().AddDate(0, 0, -retentionDays).Unix()

	query := `DELETE FROM MediaHistory WHERE StartTime < ?;`
	if requireSynced {
		// An approximate row is never included in a sync batch, so its
		// SyncedAt can never be set: requiring one would protect it forever
		// instead of just until it syncs.
		query = `DELETE FROM MediaHistory WHERE StartTime < ?
			AND (SyncedAt IS NOT NULL OR SessionConfidence = 'approximate');`
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin media history cleanup: %w", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			log.Warn().Err(rollbackErr).Msg("failed to rollback media history cleanup")
		}
	}()

	result, err := tx.ExecContext(ctx, query, cutoffTime)
	if err != nil {
		return 0, fmt.Errorf("failed to execute media history cleanup: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to get rows affected: %w", err)
	}

	// Row IDs are reused once the newest rows are gone, as when cleanup
	// empties the table. A time bank's checkpoint above every remaining row
	// would then skip the new rows that take those IDs, so it comes down to
	// the newest remaining row it had already covered. This runs in the
	// same transaction, before any new row can take a freed ID.
	if rowsAffected > 0 {
		_, err = tx.ExecContext(ctx, `
			UPDATE PlaytimeBanks SET CheckpointDBID = (
				SELECT COALESCE(MAX(DBID), 0) FROM MediaHistory
				WHERE DBID <= PlaytimeBanks.CheckpointDBID
			);
		`)
		if err != nil {
			return 0, fmt.Errorf("failed to move time bank checkpoints after cleanup: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit media history cleanup: %w", err)
	}

	externalRows, err := sqlCleanupExternalSessions(ctx, db, cutoffTime)
	if err != nil {
		return rowsAffected, err
	}

	return rowsAffected + externalRows, nil
}

// sqlCleanupExternalSessions deletes terminal sessions requested before
// cutoffUnix. ExternalSessions has no soft foreign key back to MediaHistory
// worth relying on for this: nothing enforces it, so a row this never
// touches would otherwise accumulate forever. A session still in flight is
// never deleted here regardless of age - only a platform's own
// reconciliation retires one, and this must never race ahead of it.
func sqlCleanupExternalSessions(ctx context.Context, db *sql.DB, cutoffUnix int64) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin external session cleanup: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	cutoffMs := cutoffUnix * 1000
	// ExternalSessionSegments and ExternalSessionEvidence's foreign keys are
	// declarative only: nothing enforces them, so their rows must be deleted
	// here explicitly or they are orphaned forever once their parent goes.
	const terminal = `LaunchID IN (SELECT LaunchID FROM ExternalSessions
		WHERE Status IN ('closed', 'abandoned', 'stale') AND RequestedMs < ?)`
	if _, err = tx.ExecContext(ctx, `DELETE FROM ExternalSessionSegments WHERE `+terminal, cutoffMs); err != nil {
		return 0, fmt.Errorf("failed to execute external session segment cleanup: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM ExternalSessionEvidence WHERE `+terminal, cutoffMs); err != nil {
		return 0, fmt.Errorf("failed to execute external session evidence cleanup: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		DELETE FROM ExternalSessions
		WHERE Status IN ('closed', 'abandoned', 'stale') AND RequestedMs < ?;`,
		cutoffMs)
	if err != nil {
		return 0, fmt.Errorf("failed to execute external session cleanup: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to get external session cleanup rows affected: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit external session cleanup: %w", err)
	}
	return rowsAffected, nil
}

func sqlSumMediaPlayTimeForDay(ctx context.Context, db *sql.DB, dayStart time.Time, profileID *string) (int64, error) {
	dayStartUnix := dayStart.Unix()

	// Sum completed sessions that overlap [dayStart, ∞).
	// Sessions spanning midnight are pro-rated: only the portion after dayStart
	// counts, and never more than the session's play time, so a wall clock
	// moved forward mid-session cannot count more than was played.
	// The active session (EndTime IS NULL) is excluded; callers add it separately.
	query := `
		SELECT COALESCE(SUM(
		    CASE
		        WHEN StartTime < ? THEN MIN(EndTime - ?, PlayTime)
		        ELSE PlayTime
		    END
		), 0)
		FROM MediaHistory
		WHERE EndTime IS NOT NULL
		  AND EndTime > ?
		  AND ` + notDeleted
	args := []any{dayStartUnix, dayStartUnix, dayStartUnix}
	if profileID != nil {
		query += `
		  AND ProfileID = ?`
		args = append(args, *profileID)
	}
	query += ";"

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare daily play time sum statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var total int64
	if scanErr := stmt.QueryRowContext(ctx, args...).Scan(&total); scanErr != nil {
		return 0, fmt.Errorf("failed to scan daily play time sum: %w", scanErr)
	}

	return total, nil
}

func sqlHealTimestamps(ctx context.Context, db *sql.DB, bootUUID string, trueBootTime time.Time) (int64, error) {
	trueBootUnix := trueBootTime.Unix()

	// Heal MediaHistory timestamps.
	// Rows with MonotonicStart = 0 are skipped: they cannot be accurately healed
	// (uptime was unavailable when the row was written), so we leave them as-is.
	mediaStmt, err := db.PrepareContext(ctx, `
		UPDATE MediaHistory
		SET StartTime = ? + MonotonicStart,
		    EndTime = CASE
		        WHEN EndTime IS NOT NULL THEN ? + (MonotonicStart + DurationSec)
		        ELSE NULL
		    END,
		    ClockReliable = 1,
		    ClockSource = 'healed',
		    UpdatedAt = MAX(unixepoch(), UpdatedAt + 1),
		    SyncedAt = NULL
		WHERE BootUUID = ? AND ClockReliable = 0 AND MonotonicStart > 0;
	`)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare media history heal statement: %w", err)
	}
	defer func() {
		if closeErr := mediaStmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	mediaResult, err := mediaStmt.ExecContext(ctx, trueBootUnix, trueBootUnix, bootUUID)
	if err != nil {
		return 0, fmt.Errorf("failed to heal media history timestamps: %w", err)
	}

	mediaRows, _ := mediaResult.RowsAffected()

	// Heal History timestamps
	historyStmt, err := db.PrepareContext(ctx, `
		UPDATE History
		SET Time = ? + MonotonicStart,
		    ClockReliable = 1,
		    CreatedAt = ? + MonotonicStart
		WHERE BootUUID = ? AND ClockReliable = 0;
	`)
	if err != nil {
		return mediaRows, fmt.Errorf("failed to prepare history heal statement: %w", err)
	}
	defer func() {
		if closeErr := historyStmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	historyResult, err := historyStmt.ExecContext(ctx, trueBootUnix, trueBootUnix, bootUUID)
	if err != nil {
		return mediaRows, fmt.Errorf("failed to heal history timestamps: %w", err)
	}

	historyRows, _ := historyResult.RowsAffected()
	totalRows := mediaRows + historyRows

	if totalRows > 0 {
		log.Info().
			Int64("media_healed", mediaRows).
			Int64("history_healed", historyRows).
			Str("boot_uuid", bootUUID).
			Msg("healed timestamps for records created with unreliable clock")
	}

	return totalRows, nil
}

func sqlGetMediaHistoryTop(
	ctx context.Context, db *sql.DB, systemIDs []string, since *time.Time, limit int,
	live *database.LiveMediaSession,
) ([]database.MediaHistoryTopEntry, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}

	args := make([]any, 0, len(systemIDs)+5)
	// The live session's values bind first: the CTE holding them comes
	// first in the query. Without one they are NULL and match nothing.
	if live != nil {
		args = append(args, live.SystemID, live.MediaPath, live.PlayTime)
	} else {
		args = append(args, nil, nil, nil)
	}

	conditions := []string{notDeleted}
	if len(systemIDs) == 1 {
		conditions = append(conditions, "SystemID = ?")
		args = append(args, systemIDs[0])
	} else if len(systemIDs) > 1 {
		placeholders := make([]string, len(systemIDs))
		for i, id := range systemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		conditions = append(conditions, "SystemID IN ("+strings.Join(placeholders, ", ")+")")
	}
	if since != nil {
		conditions = append(conditions, "StartTime >= ?")
		args = append(args, since.Unix())
	}

	where := "WHERE " + strings.Join(conditions, " AND ")

	//nolint:gosec // where clause uses only hardcoded column names, not user input
	//
	// The running session is the newest open active_media row; its stored
	// PlayTime lags until it stops, so the live value is counted instead.
	query := fmt.Sprintf(`
		WITH live(LiveSystemID, LiveMediaPath, LivePlayTime) AS (SELECT ?, ?, ?),
		running(RunningDBID) AS (
			SELECT MAX(DBID) FROM MediaHistory
			WHERE EndTime IS NULL AND SessionSource = 'active_media'
		)
		SELECT
			sub.SystemID, sub.MediaName, sub.TotalPlayTime,
			sub.SessionCount, sub.LastPlayedAt,
			mh2.SystemName, mh2.MediaPath, mh2.MediaIdentity
		FROM (
			SELECT SystemID, MediaName,
				SUM(CASE
					WHEN DBID = (SELECT RunningDBID FROM running)
						AND SystemID = (SELECT LiveSystemID FROM live)
						AND MediaPath = (SELECT LiveMediaPath FROM live)
					THEN MAX(PlayTime, (SELECT LivePlayTime FROM live))
					ELSE PlayTime
				END) as TotalPlayTime,
				COUNT(*) as SessionCount,
				MAX(StartTime) as LastPlayedAt,
				MAX(DBID) as LatestDBID
			FROM MediaHistory
			%s
			GROUP BY SystemID, MediaName
			HAVING TotalPlayTime > 0
		) sub
		INNER JOIN MediaHistory mh2 ON mh2.DBID = sub.LatestDBID
		ORDER BY sub.TotalPlayTime DESC
		LIMIT ?;
	`, where)

	args = append(args, limit)

	list := make([]database.MediaHistoryTopEntry, 0, limit)
	queryStarted := time.Now()

	q, err := db.PrepareContext(ctx, query)
	if err != nil {
		return list, fmt.Errorf("failed to prepare media history top query: %w", err)
	}
	defer func() {
		if closeErr := q.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := q.QueryContext(ctx, args...)
	if err != nil {
		return list, fmt.Errorf("failed to query media history top: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	for rows.Next() {
		var entry database.MediaHistoryTopEntry
		var lastPlayedUnix int64
		var rawIdentity string

		err = rows.Scan(
			&entry.SystemID,
			&entry.MediaName,
			&entry.TotalPlayTime,
			&entry.SessionCount,
			&lastPlayedUnix,
			&entry.SystemName,
			&entry.MediaPath,
			&rawIdentity,
		)
		if err != nil {
			return list, fmt.Errorf("failed to scan media history top row: %w", err)
		}
		entry.MediaIdentity = database.DecodeMediaIdentity(rawIdentity)

		entry.LastPlayedAt = time.Unix(lastPlayedUnix, 0)
		list = append(list, entry)
	}

	if err = rows.Err(); err != nil {
		return list, fmt.Errorf("error iterating media history top rows: %w", err)
	}

	log.Debug().
		Int("systems", len(systemIDs)).
		Int("rows", len(list)).
		Dur("queryDuration", time.Since(queryStarted)).
		Msg("media history top query timing")

	return list, nil
}

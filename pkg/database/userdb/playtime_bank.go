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
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/rs/zerolog/log"
)

// sessionSourceActiveMedia marks a MediaHistory row of media Core tracked as
// its own active media, as opposed to a session pieced together from another
// program's events.
const sessionSourceActiveMedia = "active_media"

// CountMediaLaunchesForDay counts the games started since dayStart. Only
// media Core tracked as active counts, and a game started again straight
// after itself, such as a restart after a crash, counts once.
func (db *UserDB) CountMediaLaunchesForDay(dayStart time.Time, profileID *string) (int, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	return sqlCountMediaLaunchesForDay(db.ctx, db.sql.Load(), dayStart, profileID)
}

// SumMediaPlayTimeAfter sums the play time of finished rows after afterDBID,
// up to the first row still being played, so a caller that moves its
// checkpoint to the returned row never skips play that has yet to finish.
func (db *UserDB) SumMediaPlayTimeAfter(afterDBID int64, profileID *string) (playSec, lastDBID int64, err error) {
	if db.sql.Load() == nil {
		return 0, afterDBID, ErrNullSQL
	}
	return sqlSumMediaPlayTimeAfter(db.ctx, db.sql.Load(), afterDBID, profileID)
}

// LastFinishedMediaHistoryDBID returns the newest finished MediaHistory
// row, or 0 for none. A row still being played is left out, so a bank that
// starts from here still has that game's play to take off.
func (db *UserDB) LastFinishedMediaHistoryDBID() (int64, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}
	var dbid int64
	err := db.sql.Load().QueryRowContext(db.ctx,
		`SELECT COALESCE(MAX(DBID), 0) FROM MediaHistory WHERE EndTime IS NOT NULL;`).Scan(&dbid)
	if err != nil {
		return 0, fmt.Errorf("failed to query newest finished media history row: %w", err)
	}
	return dbid, nil
}

// GetPlaytimeBank returns a profile's time bank and whether it exists.
func (db *UserDB) GetPlaytimeBank(profileID string) (database.PlaytimeBank, bool, error) {
	if db.sql.Load() == nil {
		return database.PlaytimeBank{}, false, ErrNullSQL
	}
	row := db.sql.Load().QueryRowContext(db.ctx, `
		SELECT ProfileID, BalanceSec, CheckpointDBID, LastDepositDay, UpdatedAt
		FROM PlaytimeBanks
		WHERE ProfileID = ?;
	`, profileID)
	bank, err := scanPlaytimeBank(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return database.PlaytimeBank{}, false, nil
		}
		return database.PlaytimeBank{}, false, fmt.Errorf("failed to query playtime bank: %w", err)
	}
	return bank, true, nil
}

// ListPlaytimeBanks returns every profile's time bank.
func (db *UserDB) ListPlaytimeBanks() ([]database.PlaytimeBank, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	rows, err := db.sql.Load().QueryContext(db.ctx, `
		SELECT ProfileID, BalanceSec, CheckpointDBID, LastDepositDay, UpdatedAt
		FROM PlaytimeBanks
		ORDER BY ProfileID;
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query playtime banks: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()

	banks := make([]database.PlaytimeBank, 0)
	for rows.Next() {
		bank, scanErr := scanPlaytimeBank(rows.Scan)
		if scanErr != nil {
			return nil, fmt.Errorf("failed to scan playtime bank row: %w", scanErr)
		}
		banks = append(banks, bank)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating playtime bank rows: %w", err)
	}
	return banks, nil
}

// SavePlaytimeBank stores a profile's time bank, creating it if needed.
func (db *UserDB) SavePlaytimeBank(bank *database.PlaytimeBank) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	_, err := db.sql.Load().ExecContext(db.ctx, `
		INSERT INTO PlaytimeBanks (ProfileID, BalanceSec, CheckpointDBID, LastDepositDay, UpdatedAt)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(ProfileID) DO UPDATE SET
			BalanceSec = excluded.BalanceSec,
			CheckpointDBID = excluded.CheckpointDBID,
			LastDepositDay = excluded.LastDepositDay,
			UpdatedAt = excluded.UpdatedAt;
	`, bank.ProfileID, bank.BalanceSec, bank.CheckpointDBID, bank.LastDepositDay, bank.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to save playtime bank: %w", err)
	}
	return nil
}

func scanPlaytimeBank(scan func(dest ...any) error) (database.PlaytimeBank, error) {
	var bank database.PlaytimeBank
	err := scan(&bank.ProfileID, &bank.BalanceSec, &bank.CheckpointDBID, &bank.LastDepositDay, &bank.UpdatedAt)
	if err != nil {
		return database.PlaytimeBank{}, err //nolint:wrapcheck // callers wrap with query context
	}
	return bank, nil
}

func sqlCountMediaLaunchesForDay(
	ctx context.Context,
	db *sql.DB,
	dayStart time.Time,
	profileID *string,
) (int, error) {
	// LAG compares each row with the one before it among today's rows, so a
	// game started again straight after itself is not counted twice.
	query := `
		SELECT COUNT(*) FROM (
			SELECT MediaPath, SystemID,
			       LAG(MediaPath) OVER (ORDER BY DBID) AS PrevPath,
			       LAG(SystemID) OVER (ORDER BY DBID) AS PrevSystem
			FROM MediaHistory
			WHERE StartTime >= ?
			  AND SessionSource = ?
			  AND ` + notDeleted
	args := []any{dayStart.Unix(), sessionSourceActiveMedia}
	if profileID != nil {
		query += `
			  AND ProfileID = ?`
		args = append(args, *profileID)
	}
	query += `
		)
		WHERE PrevPath IS NULL OR PrevPath <> MediaPath OR PrevSystem <> SystemID;`

	var count int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count media launches: %w", err)
	}
	return count, nil
}

func sqlSumMediaPlayTimeAfter(
	ctx context.Context,
	db *sql.DB,
	afterDBID int64,
	profileID *string,
) (playSec, lastDBID int64, err error) {
	scope := ""
	scopeArgs := []any{}
	if profileID != nil {
		scope = " AND ProfileID = ?"
		scopeArgs = append(scopeArgs, *profileID)
	}

	// The first row in scope still being played bounds the sum: its play time
	// is not final, and rows after it must wait so the checkpoint never moves
	// past it.
	//nolint:gosec // scope is a fixed clause, its value is bound
	query := `
		SELECT COALESCE(SUM(CASE WHEN ` + notDeleted + ` THEN PlayTime ELSE 0 END), 0),
		       COALESCE(MAX(DBID), ?)
		FROM MediaHistory
		WHERE DBID > ?
		  AND EndTime IS NOT NULL` + scope + `
		  AND DBID < COALESCE((
		      SELECT MIN(DBID) FROM MediaHistory
		      WHERE DBID > ? AND EndTime IS NULL AND ` + notDeleted + scope + `
		  ), 9223372036854775807);`
	args := make([]any, 0, 3+2*len(scopeArgs))
	args = append(args, afterDBID, afterDBID)
	args = append(args, scopeArgs...)
	args = append(args, afterDBID)
	args = append(args, scopeArgs...)

	if err := db.QueryRowContext(ctx, query, args...).Scan(&playSec, &lastDBID); err != nil {
		return 0, afterDBID, fmt.Errorf("failed to sum media play time: %w", err)
	}
	return playSec, lastDBID, nil
}

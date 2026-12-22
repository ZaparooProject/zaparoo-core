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

// SumBankPlayAfter sums the play of finished rows after afterDBID, up to the
// first row still being played, so a caller that moves its checkpoint to the
// returned row never skips play that has yet to finish. Play inside the free
// window is left out.
func (db *UserDB) SumBankPlayAfter(
	afterDBID int64, profileID *string, freeFrom, freeUntil int64,
) (database.BankPlay, error) {
	if db.sql.Load() == nil {
		return database.BankPlay{LastDBID: afterDBID}, ErrNullSQL
	}
	return sqlSumBankPlayAfter(db.ctx, db.sql.Load(), afterDBID, profileID, freeFrom, freeUntil)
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
		SELECT `+playtimeBankColumns+`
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
		SELECT `+playtimeBankColumns+`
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

// SavePlaytimeBank stores a profile's time bank, creating it if needed. A
// profile's bank is only stored while the profile exists: a save that loses
// a race with the profile's deletion must not bring the bank back.
func (db *UserDB) SavePlaytimeBank(bank *database.PlaytimeBank) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	return sqlSavePlaytimeBank(db.ctx, db.sql.Load(), bank)
}

// SavePlaytimeGrant stores a time bank and a DeviceState value together.
func (db *UserDB) SavePlaytimeGrant(bank *database.PlaytimeBank, key string, value *string) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	tx, err := db.sql.Load().BeginTx(db.ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin playtime grant transaction: %w", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			log.Warn().Err(rollbackErr).Msg("failed to rollback playtime grant transaction")
		}
	}()

	if saveErr := sqlSavePlaytimeBank(db.ctx, tx, bank); saveErr != nil {
		return saveErr
	}
	if value == nil {
		_, err = tx.ExecContext(db.ctx, `DELETE FROM DeviceState WHERE Key = ?;`, key)
	} else {
		_, err = tx.ExecContext(db.ctx, `
			INSERT INTO DeviceState (Key, Value, UpdatedAt)
			VALUES (?, ?, ?)
			ON CONFLICT(Key) DO UPDATE SET Value = excluded.Value, UpdatedAt = excluded.UpdatedAt;
		`, key, *value, time.Now().Unix())
	}
	if err != nil {
		return fmt.Errorf("failed to store playtime grant state: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit playtime grant: %w", err)
	}
	return nil
}

const playtimeBankColumns = `ProfileID, BalanceSec, CheckpointDBID, LastDepositDay,
	FreeFrom, FreeUntil, UpdatedAt`

type bankExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func sqlSavePlaytimeBank(ctx context.Context, db bankExecer, bank *database.PlaytimeBank) error {
	// The WHERE makes this a no-op for a profile that no longer exists.
	_, err := db.ExecContext(ctx, `
		INSERT INTO PlaytimeBanks (`+playtimeBankColumns+`)
		SELECT ?, ?, ?, ?, ?, ?, ?
		WHERE ? = '' OR EXISTS (SELECT 1 FROM Profiles WHERE ProfileID = ?)
		ON CONFLICT(ProfileID) DO UPDATE SET
			BalanceSec = excluded.BalanceSec,
			CheckpointDBID = excluded.CheckpointDBID,
			LastDepositDay = excluded.LastDepositDay,
			FreeFrom = excluded.FreeFrom,
			FreeUntil = excluded.FreeUntil,
			UpdatedAt = excluded.UpdatedAt;
	`, bank.ProfileID, bank.BalanceSec, bank.CheckpointDBID, bank.LastDepositDay,
		bank.FreeFrom, bank.FreeUntil, bank.UpdatedAt, bank.ProfileID, bank.ProfileID)
	if err != nil {
		return fmt.Errorf("failed to save playtime bank: %w", err)
	}
	return nil
}

func scanPlaytimeBank(scan func(dest ...any) error) (database.PlaytimeBank, error) {
	var bank database.PlaytimeBank
	err := scan(&bank.ProfileID, &bank.BalanceSec, &bank.CheckpointDBID, &bank.LastDepositDay,
		&bank.FreeFrom, &bank.FreeUntil, &bank.UpdatedAt)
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
	// LAG compares each row with the one before it on the device, so a game
	// started again straight after itself is not counted twice. It runs
	// before the profile filter: another profile's game in between means
	// the next one is a new launch, not a restart.
	query := `
		SELECT COUNT(*) FROM (
			SELECT MediaPath, SystemID, ProfileID,
			       LAG(MediaPath) OVER (ORDER BY DBID) AS PrevPath,
			       LAG(SystemID) OVER (ORDER BY DBID) AS PrevSystem
			FROM MediaHistory
			WHERE StartTime >= ?
			  AND SessionSource = ?
			  AND ` + notDeleted + `
		)
		WHERE (PrevPath IS NULL OR PrevPath <> MediaPath OR PrevSystem <> SystemID)`
	args := []any{dayStart.Unix(), sessionSourceActiveMedia}
	if profileID != nil {
		query += `
		  AND ProfileID = ?`
		args = append(args, *profileID)
	}
	query += ";"

	var count int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count media launches: %w", err)
	}
	return count, nil
}

func sqlSumBankPlayAfter(
	ctx context.Context,
	db *sql.DB,
	afterDBID int64,
	profileID *string,
	freeFrom, freeUntil int64,
) (database.BankPlay, error) {
	scope := ""
	scopeArgs := []any{}
	if profileID != nil {
		scope = " AND ProfileID = ?"
		scopeArgs = append(scopeArgs, *profileID)
	}

	// The first row in scope still being played bounds the sum: its play time
	// is not final, and rows after it must wait so the checkpoint never moves
	// past it. Each row's play inside the free window comes off its play
	// time; with no window both bounds are 0 and nothing does.
	//nolint:gosec // scope is a fixed clause, its value is bound
	query := `
		WITH bound AS (
			SELECT MIN(DBID) AS OpenDBID FROM MediaHistory
			WHERE DBID > ? AND EndTime IS NULL AND ` + notDeleted + scope + `
		)
		SELECT COALESCE(SUM(CASE WHEN ` + notDeleted + `
		           THEN MAX(0, PlayTime - MAX(0, MIN(EndTime, ?) - MAX(StartTime, ?)))
		           ELSE 0 END), 0),
		       COALESCE(MAX(DBID), ?),
		       (SELECT OpenDBID FROM bound) IS NOT NULL
		FROM MediaHistory
		WHERE DBID > ?
		  AND EndTime IS NOT NULL` + scope + `
		  AND DBID < COALESCE((SELECT OpenDBID FROM bound), 9223372036854775807);`
	args := make([]any, 0, 5+2*len(scopeArgs))
	args = append(args, afterDBID)
	args = append(args, scopeArgs...)
	args = append(args, freeUntil, freeFrom, afterDBID, afterDBID)
	args = append(args, scopeArgs...)

	play := database.BankPlay{LastDBID: afterDBID}
	if err := db.QueryRowContext(ctx, query, args...).Scan(&play.PlaySec, &play.LastDBID, &play.Open); err != nil {
		return database.BankPlay{LastDBID: afterDBID}, fmt.Errorf("failed to sum media play time: %w", err)
	}
	return play, nil
}

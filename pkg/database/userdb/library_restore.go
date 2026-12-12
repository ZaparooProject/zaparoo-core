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
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
)

// ReplaceLibrarySyncBookkeeping swaps every Library sync base row and the
// DeviceState entries that go with them for the given set. It is one
// transaction, so a restore never leaves rows from one database beside a
// cursor from another.
func (db *UserDB) ReplaceLibrarySyncBookkeeping(bookkeeping *database.LibrarySyncBookkeeping) error {
	defer db.noteLibraryStateChange()
	conn := db.sql.Load()
	if conn == nil {
		return ErrNullSQL
	}
	tx, err := conn.BeginTx(db.ctx, nil)
	if err != nil {
		return fmt.Errorf("begin library sync bookkeeping replace: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()

	if _, err := tx.ExecContext(db.ctx, `delete from LibraryStateSync`); err != nil {
		return fmt.Errorf("clear library state sync rows: %w", err)
	}
	for i := range bookkeeping.StateRows {
		row := &bookkeeping.StateRows[i]
		if _, err := tx.ExecContext(db.ctx,
			`insert into LibraryStateSync (`+libraryStateSyncColumns+`)
			values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.IdentityKey, row.MediaType, row.SystemID, row.CoreSlug, encodeTagList(row.VariantTags),
			row.Title, row.Favorite, row.Intent, row.Reaction, encodeTagList(row.PreferredTags),
			encodeTagList(row.SentPreferredTags),
			row.Revision, row.Deleted, row.Unmatched, row.RejectedCode, row.RejectedHash, now,
		); err != nil {
			return fmt.Errorf("insert library state sync row: %w", err)
		}
	}

	if _, err := tx.ExecContext(db.ctx, `delete from DeckSync`); err != nil {
		return fmt.Errorf("clear deck sync rows: %w", err)
	}
	for i := range bookkeeping.DeckRows {
		row := &bookkeeping.DeckRows[i]
		rejectedItems, encodeErr := encodeDeckSyncItemErrors(row.RejectedItems)
		if encodeErr != nil {
			return encodeErr
		}
		if _, err := tx.ExecContext(db.ctx, `insert into DeckSync (`+deckSyncColumns+`)
			values (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.DeckID, row.Snapshot, row.Revision, row.Locked, row.Conflicts,
			row.RejectedCode, row.RejectedHash, rejectedItems, now,
		); err != nil {
			return fmt.Errorf("insert deck sync row: %w", err)
		}
	}

	for key, value := range bookkeeping.DeviceState {
		if value == "" {
			if _, err := tx.ExecContext(db.ctx, `delete from DeviceState where Key = ?`, key); err != nil {
				return fmt.Errorf("clear device state %s: %w", key, err)
			}
			continue
		}
		if _, err := tx.ExecContext(db.ctx, `
			insert into DeviceState (Key, Value, UpdatedAt) values (?, ?, ?)
			on conflict(Key) do update set Value = excluded.Value, UpdatedAt = excluded.UpdatedAt`,
			key, value, now,
		); err != nil {
			return fmt.Errorf("set device state %s: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit library sync bookkeeping replace: %w", err)
	}
	return nil
}

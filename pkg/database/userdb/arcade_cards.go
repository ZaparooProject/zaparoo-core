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
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
)

// GetArcadeCard returns the device copy recorded for an arcade card, if any.
func (db *UserDB) GetArcadeCard(key string) (database.ArcadeCard, bool, error) {
	conn := db.sql.Load()
	if conn == nil {
		return database.ArcadeCard{}, false, ErrNullSQL
	}
	card := database.ArcadeCard{Key: key}
	var revision, updatedAt int64
	err := conn.QueryRowContext(db.ctx,
		`select Family, Hash, Size, Revision, UpdatedAt from ArcadeCards where CardKey = ?`, key,
	).Scan(&card.Family, &card.Hash, &card.Size, &revision, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return database.ArcadeCard{}, false, nil
	}
	if err != nil {
		return database.ArcadeCard{}, false, fmt.Errorf("get arcade card: %w", err)
	}
	if revision < 0 {
		return database.ArcadeCard{}, false, fmt.Errorf("arcade card %s has negative revision", key)
	}
	card.Revision = uint64(revision)
	card.UpdatedAt = time.UnixMilli(updatedAt).UTC()
	return card, true, nil
}

// SetArcadeCard records the device copy of an arcade card's latest data,
// replacing any earlier record for the same card. A zero UpdatedAt is
// stamped with the current time.
func (db *UserDB) SetArcadeCard(card *database.ArcadeCard) error {
	if card.Key == "" {
		return errors.New("set arcade card: empty key")
	}
	if !validArcadeCardHash(card.Hash) {
		return fmt.Errorf("set arcade card: invalid hash %q", card.Hash)
	}
	if card.Size <= 0 {
		return fmt.Errorf("set arcade card: invalid size %d", card.Size)
	}
	if card.Revision > math.MaxInt64 {
		return fmt.Errorf("set arcade card: revision %d out of range", card.Revision)
	}
	conn := db.sql.Load()
	if conn == nil {
		return ErrNullSQL
	}
	updatedAt := card.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	if _, err := conn.ExecContext(db.ctx, `insert into ArcadeCards
		(CardKey, Family, Hash, Size, Revision, UpdatedAt)
		values (?, ?, ?, ?, ?, ?)
		on conflict (CardKey) do update set
			Family = excluded.Family, Hash = excluded.Hash, Size = excluded.Size,
			Revision = excluded.Revision, UpdatedAt = excluded.UpdatedAt`,
		card.Key, card.Family, card.Hash, card.Size, int64(card.Revision), updatedAt.UnixMilli(),
	); err != nil {
		return fmt.Errorf("set arcade card: %w", err)
	}
	return nil
}

// ArcadeCardHashInUse reports whether any arcade card still references a
// content hash, so its device file must be kept.
func (db *UserDB) ArcadeCardHashInUse(hash string) (bool, error) {
	conn := db.sql.Load()
	if conn == nil {
		return false, ErrNullSQL
	}
	var inUse bool
	if err := conn.QueryRowContext(db.ctx,
		`select exists(select 1 from ArcadeCards where Hash = ?)`, hash,
	).Scan(&inUse); err != nil {
		return false, fmt.Errorf("check arcade card hash: %w", err)
	}
	return inUse, nil
}

// validArcadeCardHash reports whether hash is a lowercase hex sha256 digest,
// the form the device file names use.
func validArcadeCardHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(hash)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == hash
}

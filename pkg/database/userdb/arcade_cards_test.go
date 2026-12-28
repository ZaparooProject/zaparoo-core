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
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArcadeCardUpsertAndGet(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	t.Cleanup(cleanup)

	_, found, err := db.GetArcadeCard("04aabbcc:triforce")
	require.NoError(t, err)
	assert.False(t, found)

	first := database.ArcadeCard{
		UpdatedAt: time.UnixMilli(1_700_000_000_123).UTC(),
		Key:       "04aabbcc:triforce", Family: "triforce",
		Hash: strings.Repeat("a", 64), Size: 207, Revision: 1,
	}
	require.NoError(t, db.SetArcadeCard(&first))
	got, found, err := db.GetArcadeCard(first.Key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, first, got)

	// A later write replaces the record for the same card.
	second := first
	second.Hash = strings.Repeat("b", 64)
	second.Size = 300
	second.Revision = 2
	second.UpdatedAt = time.Time{}
	before := time.Now().Add(-time.Second)
	require.NoError(t, db.SetArcadeCard(&second))
	got, found, err = db.GetArcadeCard(first.Key)
	require.NoError(t, err)
	require.True(t, found)
	assert.True(t, got.UpdatedAt.After(before), "a zero UpdatedAt is stamped with now")
	got.UpdatedAt = time.Time{}
	assert.Equal(t, second, got)
}

func TestArcadeCardHashInUse(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	t.Cleanup(cleanup)

	oldHash := strings.Repeat("1", 64)
	newHash := strings.Repeat("2", 64)
	inUse, err := db.ArcadeCardHashInUse(oldHash)
	require.NoError(t, err)
	assert.False(t, inUse)

	for _, key := range []string{"card-a", "card-b"} {
		require.NoError(t, db.SetArcadeCard(&database.ArcadeCard{
			Key: key, Family: "triforce", Hash: oldHash, Size: 10, Revision: 1,
		}))
	}
	require.NoError(t, db.SetArcadeCard(&database.ArcadeCard{
		Key: "card-a", Family: "triforce", Hash: newHash, Size: 10, Revision: 2,
	}))
	inUse, err = db.ArcadeCardHashInUse(oldHash)
	require.NoError(t, err)
	assert.True(t, inUse, "card-b still references the old hash")

	require.NoError(t, db.SetArcadeCard(&database.ArcadeCard{
		Key: "card-b", Family: "triforce", Hash: newHash, Size: 10, Revision: 2,
	}))
	inUse, err = db.ArcadeCardHashInUse(oldHash)
	require.NoError(t, err)
	assert.False(t, inUse)
	inUse, err = db.ArcadeCardHashInUse(newHash)
	require.NoError(t, err)
	assert.True(t, inUse)
}

func TestSetArcadeCardRejectsInvalidRecords(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	t.Cleanup(cleanup)

	valid := database.ArcadeCard{Key: "card", Family: "triforce", Hash: strings.Repeat("c", 64), Size: 1}
	for name, mutate := range map[string]func(*database.ArcadeCard){
		"empty key":          func(c *database.ArcadeCard) { c.Key = "" },
		"uppercase hash":     func(c *database.ArcadeCard) { c.Hash = strings.Repeat("C", 64) },
		"short hash":         func(c *database.ArcadeCard) { c.Hash = "abc" },
		"zero size":          func(c *database.ArcadeCard) { c.Size = 0 },
		"revision too large": func(c *database.ArcadeCard) { c.Revision = 1 << 63 },
	} {
		card := valid
		mutate(&card)
		require.Error(t, db.SetArcadeCard(&card), name)
	}
	_, found, err := db.GetArcadeCard("card")
	require.NoError(t, err)
	assert.False(t, found)
}

// TestArcadeCardsSurviveProfileDelete pins that arcade cards are device
// state: deleting a profile clears its playlist state but not the cards.
func TestArcadeCardsSurviveProfileDelete(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	t.Cleanup(cleanup)

	require.NoError(t, db.SetArcadeCard(&database.ArcadeCard{
		Key: "card", Family: "triforce", Hash: strings.Repeat("d", 64), Size: 1, Revision: 1,
	}))
	require.NoError(t, db.CreateProfile(newTestProfile("admin", "a-b-c")))
	require.NoError(t, db.CreateProfile(newTestProfile("kid", "d-e-f")))
	require.NoError(t, db.DeleteProfile("kid"))

	_, found, err := db.GetArcadeCard("card")
	require.NoError(t, err)
	assert.True(t, found)
}

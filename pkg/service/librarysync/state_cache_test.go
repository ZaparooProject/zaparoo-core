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

package librarysync_test

import (
	"sync/atomic"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingUserDB counts the full reads a state pass makes.
type countingUserDB struct {
	database.UserDBI
	userData atomic.Int32
	bases    atomic.Int32
}

func (c *countingUserDB) ListMediaUserData() ([]database.MediaUserData, error) {
	c.userData.Add(1)
	return c.UserDBI.ListMediaUserData() //nolint:wrapcheck // passthrough
}

func (c *countingUserDB) ListLibraryStateSync() ([]database.LibraryStateSyncRow, error) {
	c.bases.Add(1)
	return c.UserDBI.ListLibraryStateSync() //nolint:wrapcheck // passthrough
}

func (c *countingUserDB) reads() int32 {
	return c.userData.Load() + c.bases.Load()
}

// newCachingFixture returns a fixture whose state passes are counted, with
// favorites on Metroid and Zelda already agreed with the account and kept by
// a clean pass.
func newCachingFixture(t *testing.T) (*syncFixture, *countingUserDB) {
	t.Helper()
	f := newSyncFixture(t, metroidUSA, zelda)
	counting := &countingUserDB{UserDBI: f.db.UserDB}
	f.db.UserDB = counting
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.setLocalFlag(t, zelda, database.MediaUserFlagFavorite, true)
	require.Equal(t, 2, f.syncState(t).Pushed)
	// The push wrote bookkeeping, so this pass reads again and keeps it.
	f.syncState(t)
	f.online.resetCalls()
	return f, counting
}

// A pass with nothing changed on either side must not read every user data
// row and base again: that is about a second of CPU on a MiSTer.
func TestSyncState_UnchangedPassReusesWhatItRead(t *testing.T) {
	f, counting := newCachingFixture(t)

	before := counting.reads()
	result := f.syncState(t)
	assert.Zero(t, result.Pushed)
	assert.Zero(t, result.Pulled)
	assert.Equal(t, before, counting.reads(), "an unchanged pass reads nothing again")
	assert.Zero(t, f.online.count(postState))
	assert.Equal(t, 1, f.online.count(getState), "the pull still runs")
}

func TestSyncState_LocalEditAfterCachedPassPushes(t *testing.T) {
	f, counting := newCachingFixture(t)
	f.syncState(t)

	f.setLocalFlag(t, zelda, database.MediaUserFlagPlayLater, true)
	before := counting.reads()
	result := f.syncState(t)
	assert.Greater(t, counting.reads(), before, "an edit makes the pass read again")
	assert.Equal(t, 1, result.Pushed)
	row := f.online.stateRow("Game", "NES", "zelda")
	require.NotNil(t, row)
	assert.Equal(t, "play_later", row.Intent)
}

func TestSyncState_DeletedRowAfterCachedPassPushesTheClear(t *testing.T) {
	f, _ := newCachingFixture(t)
	f.syncState(t)

	require.NoError(t, f.db.UserDB.DeleteMediaUserData("NES", metroidUSA))
	result := f.syncState(t)
	assert.Equal(t, 1, result.Pushed)
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.True(t, row.Deleted, "a deleted row clears the game on the account")
	assert.False(t, row.Favorite)
}

// An edit from the account is written to this device by the pass itself.
// The pass after it must see the device as the edit left it, not as the
// kept view had it.
func TestSyncState_SyncedEditAfterCachedPassIsNotUndone(t *testing.T) {
	f, counting := newCachingFixture(t)
	f.syncState(t)

	f.online.putStateRow(&fakeStateRow{
		MediaType: "Game", SystemID: "NES", CoreSlug: "metroid", Title: "Metroid",
	})
	result := f.syncState(t)
	assert.Equal(t, 1, result.Pulled)
	assert.False(t, f.localRow(t, metroidUSA).IsFavorite, "the account's clear lands here")

	f.online.resetCalls()
	before := counting.reads()
	result = f.syncState(t)
	assert.Greater(t, counting.reads(), before, "the pass that applied the edit kept nothing")
	assert.Zero(t, result.Pushed, "the applied edit is not pushed back")
	assert.Zero(t, f.online.count(postState))
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.False(t, row.Favorite)

	// And the view kept now reflects it: an idle pass changes nothing.
	f.online.resetCalls()
	before = counting.reads()
	f.syncState(t)
	assert.Equal(t, before, counting.reads())
	assert.Zero(t, f.online.count(postState))
	assert.False(t, f.localRow(t, metroidUSA).IsFavorite)
}

// Bookkeeping replaced from outside a pass, as a restore does, is read again.
func TestSyncState_ReplacedBookkeepingIsReadAgain(t *testing.T) {
	f, counting := newCachingFixture(t)
	f.syncState(t)

	bookkeeping, err := f.db.UserDB.ListLibraryStateSync()
	require.NoError(t, err)
	require.NoError(t, f.db.UserDB.ReplaceLibrarySyncBookkeeping(&database.LibrarySyncBookkeeping{
		StateRows: bookkeeping,
	}))
	before := counting.reads()
	f.syncState(t)
	assert.Greater(t, counting.reads(), before)
}

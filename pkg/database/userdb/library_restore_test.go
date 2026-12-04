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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceLibrarySyncBookkeeping(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	// What a restored database holds before the swap is finished.
	require.NoError(t, db.UpsertLibraryStateSync([]database.LibraryStateSyncRow{
		{IdentityKey: "old", MediaType: "Game", SystemID: "NES", CoreSlug: "old", Revision: 3},
	}))
	require.NoError(t, db.UpsertDeckSync([]database.DeckSyncRow{{DeckID: "olddeck00000", Revision: 4}}))
	require.NoError(t, db.SetDeviceState("library_state_since", "3"))
	require.NoError(t, db.SetDeviceState("library_decks_link", "stale"))
	require.NoError(t, db.SetDeviceState("unrelated", "kept"))

	require.NoError(t, db.ReplaceLibrarySyncBookkeeping(&database.LibrarySyncBookkeeping{
		StateRows: []database.LibraryStateSyncRow{{
			IdentityKey: "new", MediaType: "Game", SystemID: "NES", CoreSlug: "new", Revision: 9,
			Favorite: true, VariantTags: []string{"unlicensed:hack"}, PreferredTags: []string{"region:us"},
		}},
		DeckRows: []database.DeckSyncRow{{
			DeckID: "newdeck00000", Snapshot: "{}", Revision: 11, Locked: true, RejectedCode: "unknown_card",
			RejectedHash: "h", RejectedItems: []database.DeckSyncItemError{{ItemID: 2, Code: "unknown_card"}},
		}},
		DeviceState: map[string]string{"library_state_since": "9", "library_decks_link": ""},
	}))

	states, err := db.ListLibraryStateSync()
	require.NoError(t, err)
	require.Len(t, states, 1, "the rows are replaced, not added to")
	assert.Equal(t, "new", states[0].IdentityKey)
	assert.True(t, states[0].Favorite)
	assert.Equal(t, []string{"unlicensed:hack"}, states[0].VariantTags)
	assert.Equal(t, []string{"region:us"}, states[0].PreferredTags)

	decks, err := db.ListDeckSync()
	require.NoError(t, err)
	require.Len(t, decks, 1)
	assert.Equal(t, "newdeck00000", decks[0].DeckID)
	assert.True(t, decks[0].Locked)
	assert.Equal(t, []database.DeckSyncItemError{{ItemID: 2, Code: "unknown_card"}}, decks[0].RejectedItems)

	since, found, err := db.GetDeviceState("library_state_since")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "9", since)
	_, found, err = db.GetDeviceState("library_decks_link")
	require.NoError(t, err)
	assert.False(t, found, "an empty value removes the entry")
	other, _, err := db.GetDeviceState("unrelated")
	require.NoError(t, err)
	assert.Equal(t, "kept", other, "entries that are not named are left alone")
}

func TestReplaceLibrarySyncBookkeeping_ClosedDatabase(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	cleanup()
	require.Error(t, db.ReplaceLibrarySyncBookkeeping(&database.LibrarySyncBookkeeping{}))
}

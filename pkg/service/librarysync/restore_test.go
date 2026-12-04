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
	"context"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/librarysync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A restore leaves the backup's local data beside the bookkeeping the device
// held before it, with a record saying which side wins. These tests put the
// local data back by hand, the way the user database swap does, and mark the
// restore unsettled.

type restoreOpt func(*database.LibraryRestorePending)

// backupNeverSynced marks the backup as taken while Library sync was not
// running under this link.
func backupNeverSynced(pending *database.LibraryRestorePending) {
	pending.BackupSyncedState, pending.BackupSyncedDecks = false, false
	pending.BackupDeckIDs = nil
}

func backupDecks(deckIDs ...string) restoreOpt {
	return func(pending *database.LibraryRestorePending) { pending.BackupDeckIDs = deckIDs }
}

func (f *syncFixture) pendRestore(t *testing.T, mode string, opts ...restoreOpt) {
	t.Helper()
	pending := database.LibraryRestorePending{Mode: mode, BackupSyncedState: true, BackupSyncedDecks: true}
	for _, opt := range opts {
		opt(&pending)
	}
	require.NoError(t, database.StoreLibraryRestorePending(f.db.UserDB, &pending))
}

func (f *syncFixture) restorePending(t *testing.T) (database.LibraryRestorePending, bool) {
	t.Helper()
	pending, found, err := database.LoadLibraryRestorePending(f.db.UserDB)
	require.NoError(t, err)
	return pending, found
}

// settleBoth runs the state and deck halves, as the scheduler does.
func (f *syncFixture) settleBoth(t *testing.T) {
	t.Helper()
	f.syncState(t)
	f.syncDecks(t)
}

func (f *syncFixture) restoreInboxMessages(t *testing.T) []database.InboxMessage {
	t.Helper()
	all, err := f.db.UserDB.GetInboxMessages()
	require.NoError(t, err)
	out := make([]database.InboxMessage, 0)
	for i := range all {
		if all[i].Category == inbox.CategoryRestoreLibrarySyncAuthoritative {
			out = append(out, all[i])
		}
	}
	return out
}

// stateAThenB leaves the account and the bookkeeping at favorite+play-later
// (state B) and the local copy back at favorite+liked (state A), which is
// the divergence the issue measured on a MiSTer.
func stateAThenB(t *testing.T, f *syncFixture) {
	t.Helper()
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagLiked, true)
	f.syncState(t)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagLiked, false)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagPlayLater, true)
	f.syncState(t)
	// The restore puts state A back.
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagLiked, true)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagPlayLater, false)
	f.online.resetCalls()
}

func TestSettleRestore_AccountReplacesRestoredState(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	stateAThenB(t, f)
	f.pendRestore(t, database.LibraryRestoreModeAccount)

	f.syncState(t)

	local := f.localRow(t, metroidUSA)
	assert.True(t, local.IsFavorite)
	assert.True(t, local.IsPlayLater, "the account's play later comes back")
	assert.False(t, local.IsLiked, "the like the backup held is gone")
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.Equal(t, "play_later", row.Intent)
	assert.Equal(t, "none", row.Reaction)
	assert.Zero(t, f.online.count(postState), "choosing the account sends nothing")

	pending, found := f.restorePending(t)
	require.True(t, found, "decks are still to settle")
	assert.True(t, pending.StateDone)
	assert.Equal(t, 1, pending.Outcome.Games)
}

func TestSettleRestore_BackupReplacesAccountState(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	stateAThenB(t, f)
	f.pendRestore(t, database.LibraryRestoreModeBackup)

	f.syncState(t)

	local := f.localRow(t, metroidUSA)
	assert.True(t, local.IsFavorite)
	assert.True(t, local.IsLiked, "the backup's copy stays on the device")
	assert.False(t, local.IsPlayLater)
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.True(t, row.Favorite)
	assert.Equal(t, "liked", row.Reaction, "and reaches the account")
	assert.Equal(t, "none", row.Intent)

	// Settled: an ordinary pass finds nothing left to say.
	f.online.resetCalls()
	f.syncDecks(t)
	f.syncState(t)
	assert.Zero(t, f.online.count(postState))
}

func TestSettleRestore_BackupClearsWhatWasSetAfterIt(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.syncState(t)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	// The backup predates the favorite.
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, false)
	f.pendRestore(t, database.LibraryRestoreModeBackup)

	f.syncState(t)

	assert.False(t, f.localRow(t, metroidUSA).IsFavorite)
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.False(t, row.Favorite, "the account follows the backup")
}

func TestSettleRestore_BackupThatNeverSyncedOnlyAdds(t *testing.T) {
	f := newSyncFixture(t, metroidUSA, zelda)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	// The backup holds a like on Zelda and nothing for Metroid, but it was
	// never syncing: Metroid missing from it is not Metroid unfavorited.
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, false)
	f.setLocalFlag(t, zelda, database.MediaUserFlagLiked, true)
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupNeverSynced)

	f.syncState(t)
	f.syncDecks(t)
	f.syncState(t)

	assert.True(t, f.localRow(t, metroidUSA).IsFavorite, "the account's favorite is kept and comes back")
	metroid := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, metroid)
	assert.True(t, metroid.Favorite)
	zeldaRow := f.online.stateRow("Game", "NES", "zelda")
	require.NotNil(t, zeldaRow, "what the backup adds still reaches the account")
	assert.Equal(t, "liked", zeldaRow.Reaction)
}

func TestSettleRestore_AccountWinsOverChangesItMadeSinceTheLastPull(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	// Another device dislikes the game; this one has not pulled that yet.
	f.online.putStateRow(&fakeStateRow{MediaType: "Game", SystemID: "NES", CoreSlug: "metroid", Reaction: "disliked"})
	f.pendRestore(t, database.LibraryRestoreModeAccount)
	f.online.resetCalls()

	f.syncState(t)

	local := f.localRow(t, metroidUSA)
	assert.False(t, local.IsFavorite)
	assert.True(t, local.IsDisliked)
	assert.Zero(t, f.online.count(postState))
}

func TestSettleRestore_BackupWinsOverChangesTheAccountMadeSinceTheLastPull(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	f.online.putStateRow(&fakeStateRow{MediaType: "Game", SystemID: "NES", CoreSlug: "metroid", Reaction: "disliked"})
	f.pendRestore(t, database.LibraryRestoreModeBackup)

	f.syncState(t)

	assert.True(t, f.localRow(t, metroidUSA).IsFavorite)
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.True(t, row.Favorite, "the backup's favorite replaces the dislike made elsewhere")
	assert.Equal(t, "none", row.Reaction)
}

func TestSettleRestore_BackupKeepsItsFieldsThroughAPushConflict(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	stateAThenB(t, f)
	// The account moves on where the pull cannot see it, so only the push
	// finds out.
	f.online.putStateRow(&fakeStateRow{
		MediaType: "Game", SystemID: "NES", CoreSlug: "metroid", Favorite: true, Intent: "play_later",
		Reaction: "disliked",
	})
	require.NoError(t, f.db.UserDB.SetDeviceState(librarysync.DeviceStateKeyStateSince, "999"))
	f.pendRestore(t, database.LibraryRestoreModeBackup)

	result := f.syncState(t)

	assert.Equal(t, 1, result.Conflicts)
	row := f.online.stateRow("Game", "NES", "metroid")
	require.NotNil(t, row)
	assert.True(t, row.Favorite)
	assert.Equal(t, "liked", row.Reaction, "the backup's value, not a merge with the account's")
	assert.Equal(t, "none", row.Intent)
	local := f.localRow(t, metroidUSA)
	assert.True(t, local.IsLiked)
	assert.False(t, local.IsDisliked, "the conflict must not apply the account's copy here")
	assert.False(t, local.IsPlayLater)
}

func TestSettleRestore_GameNeverOnTheAccountIsLeftForTheNextPass(t *testing.T) {
	f := newSyncFixture(t, metroidUSA, zelda)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	// The backup also holds a favorite the account never saw.
	f.setLocalFlag(t, zelda, database.MediaUserFlagFavorite, true)
	f.pendRestore(t, database.LibraryRestoreModeAccount)

	f.syncState(t)
	assert.True(t, f.localRow(t, zelda).IsFavorite, "there is no account copy to replace it with")
	assert.Nil(t, f.online.stateRow("Game", "NES", "zelda"))

	f.syncDecks(t)
	f.syncState(t)
	assert.NotNil(t, f.online.stateRow("Game", "NES", "zelda"), "the ordinary pass offers it as new")
}

func TestSettleRestore_OfflineKeepsTheRestoreUnsettled(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	stateAThenB(t, f)
	f.pendRestore(t, database.LibraryRestoreModeBackup)
	f.online.failWithBadGateway(getState, 50)

	_, err := f.svc.SyncState(f.ctx)
	require.Error(t, err)
	pending, found := f.restorePending(t)
	require.True(t, found)
	assert.False(t, pending.StateDone)
	assert.True(t, f.localRow(t, metroidUSA).IsLiked, "nothing moves until the account can be read")
	assert.Zero(t, f.online.count(postState))

	f.online.failWithBadGateway(getState, 0)
	f.syncState(t)
	pending, _ = f.restorePending(t)
	assert.True(t, pending.StateDone)
}

func TestSettleRestore_TellsTheUserOnceBothHalvesAreSettled(t *testing.T) {
	f := newSyncFixtureWithInbox(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a"), scriptDeckItem("B", "**b")}
	})
	f.syncDecks(t)
	// The backup holds the deck before item B.
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a")}
	})
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))

	f.syncState(t)
	assert.Empty(t, f.restoreInboxMessages(t), "nothing is reported with a half still to settle")
	f.syncDecks(t)

	_, found := f.restorePending(t)
	assert.False(t, found)
	messages := f.restoreInboxMessages(t)
	require.Len(t, messages, 1)
	assert.Equal(t, "Restore kept your account's library", messages[0].Title)
	assert.Contains(t, messages[0].Body, "1 deck")
	assert.Equal(t, inbox.SeverityInfo, messages[0].Severity)
}

func TestSettleRestore_SaysNothingWhenTheBackupAndAccountAgree(t *testing.T) {
	f := newSyncFixtureWithInbox(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))
	f.online.resetCalls()

	f.settleBoth(t)

	_, found := f.restorePending(t)
	assert.False(t, found)
	assert.Empty(t, f.restoreInboxMessages(t))
	assert.Zero(t, f.online.count(postState))
	assert.Zero(t, f.online.count(postDecks))
}

func TestSettleRestore_AccountReplacesARestoredDeck(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a"), scriptDeckItem("B", "**b")}
	})
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a")}
	})
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))
	f.online.resetCalls()

	f.syncDecks(t)

	assert.Equal(t, []string{"**a", "**b"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.Equal(t, []string{"**a", "**b"}, fakeItemScripts(f.online.deck("0123456789ab")))
	assert.Zero(t, f.online.count(postDecks), "choosing the account sends nothing")
}

func TestSettleRestore_AccountBringsBackADeckMadeAfterTheBackup(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Newer", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	// The backup predates the deck.
	_, err := f.db.UserDB.DeleteDeck("0123456789ab")
	require.NoError(t, err)
	f.pendRestore(t, database.LibraryRestoreModeAccount)
	f.online.resetCalls()

	f.syncDecks(t)

	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.False(t, f.online.deck("0123456789ab").Deleted)
	assert.Zero(t, f.online.count(postDecks))
}

func TestSettleRestore_AccountRemovesADeckItDeletedAfterTheBackup(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	// Deleted everywhere after the backup: the tombstone is pulled, the
	// local deck and its row go.
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	_, found, err := f.deckSyncRowLookup(t, "0123456789ab")
	require.NoError(t, err)
	require.False(t, found)
	// The restore puts the deck back.
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))
	f.online.resetCalls()

	f.syncDecks(t)

	_, err = f.db.UserDB.GetDeck("0123456789ab")
	require.ErrorIs(t, err, database.ErrDeckNotFound, "the deck the account deleted does not come back")
	assert.True(t, f.online.deck("0123456789ab").Deleted)
	assert.Zero(t, f.online.count(postDecks))
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.DecksDeleted)
}

func TestSettleRestore_DeckNeverOnTheAccountIsKept(t *testing.T) {
	f := newSyncFixture(t)
	f.syncDecks(t)
	f.createDeck(t, "0123456789ab", "Local only", scriptDeckItem("A", "**a"))
	f.pendRestore(t, database.LibraryRestoreModeAccount)

	f.syncDecks(t)
	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.Nil(t, f.online.deck("0123456789ab"))

	f.syncState(t)
	f.syncDecks(t)
	assert.NotNil(t, f.online.deck("0123456789ab"), "the ordinary pass offers it as new")
}

func TestSettleRestore_BackupReplacesAnAccountDeck(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a"), scriptDeckItem("B", "**b")}
	})
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a")}
	})
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.Equal(t, []string{"**a"}, fakeItemScripts(f.online.deck("0123456789ab")),
		"the account takes the backup's deck whole, item B included in what goes")
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.Decks)
}

func TestSettleRestore_BackupDeletesAnAccountDeckMadeAfterIt(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Newer", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	_, err := f.db.UserDB.DeleteDeck("0123456789ab")
	require.NoError(t, err)
	f.pendRestore(t, database.LibraryRestoreModeBackup)

	f.syncDecks(t)

	assert.True(t, f.online.deck("0123456789ab").Deleted)
	_, err = f.db.UserDB.GetDeck("0123456789ab")
	require.ErrorIs(t, err, database.ErrDeckNotFound)
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.DecksDeleted)
}

func TestSettleRestore_BackupThatNeverSyncedKeepsAccountDecks(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Account deck", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	_, err := f.db.UserDB.DeleteDeck("0123456789ab")
	require.NoError(t, err)
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupNeverSynced)
	f.online.resetCalls()

	f.syncDecks(t)

	assert.False(t, f.online.deck("0123456789ab").Deleted,
		"a backup that never saw the account's decks cannot have deleted one")
	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.Zero(t, f.online.count(postDecks))
}

func TestSettleRestore_BackupBringsBackADeckTheAccountDeleted(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	revived := f.online.deck("0123456789ab")
	require.NotNil(t, revived)
	assert.False(t, revived.Deleted, "the deck comes back under its own ID")
	assert.Equal(t, []string{"**a"}, fakeItemScripts(revived))
	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")))
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.DecksRevived)

	f.online.resetCalls()
	f.syncState(t)
	f.syncDecks(t)
	assert.Zero(t, f.online.count(postDecks))
}

func TestSettleRestore_RevivedDeckSendsItsCoverAgain(t *testing.T) {
	f := newSyncFixture(t)
	covers := withDeckCovers(t, f)
	f.createDeck(t, "0123456789ab", "Covered", scriptDeckItem("A", "**a"))
	name, _ := f.setCover(t, covers, "0123456789ab")
	f.syncDecks(t)
	f.syncDecks(t)
	require.NotNil(t, f.online.deck("0123456789ab").ImageURL)
	// The deck is deleted on the account, and with it the image.
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	// The restore puts the deck back, cover file included.
	_, err := covers.Save("0123456789ab", coverPNG(t))
	require.NoError(t, err)
	require.NoError(t, f.db.UserDB.CreateDeck(&database.Deck{
		DeckID: "0123456789ab", Name: "Covered", Owned: true, CoverFile: name,
		Items: []database.DeckItem{scriptDeckItem("A", "**a")},
	}))
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	revived := f.online.deck("0123456789ab")
	require.NotNil(t, revived)
	assert.False(t, revived.Deleted)
	require.NotNil(t, revived.ImageURL, "the cover file the backup held is sent again")
	local := f.localDeck(t, "0123456789ab")
	assert.Empty(t, local.CoverPending)
	pending, _ := f.restorePending(t)
	assert.Zero(t, pending.Outcome.DecksWithoutImage)
}

func TestSettleRestore_RevivedDeckWithoutACoverFileIsCounted(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	// The backup's deck names an image only the account ever held.
	require.NoError(t, f.db.UserDB.CreateDeck(&database.Deck{
		DeckID: "0123456789ab", Name: "Old", Owned: true, ImageURL: "https://img.test/old.png",
		Items: []database.DeckItem{scriptDeckItem("A", "**a")},
	}))
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	assert.False(t, f.online.deck("0123456789ab").Deleted)
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.DecksWithoutImage)
}

func TestSettleRestore_LockedDeckKeepsTheAccountsCopy(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a"), scriptDeckItem("B", "**b")}
	})
	f.syncDecks(t)
	f.online.lockDeck("0123456789ab")
	// UpdateDeck refuses a locked deck only once the lock is known here, so
	// the restored copy can still differ.
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = []database.DeckItem{scriptDeckItem("A", "**a")}
	})
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))
	f.online.resetCalls()

	f.syncDecks(t)

	assert.Equal(t, []string{"**a", "**b"}, itemScripts(f.localDeck(t, "0123456789ab")))
	assert.Equal(t, []string{"**a", "**b"}, fakeItemScripts(f.online.deck("0123456789ab")))
	assert.Zero(t, f.online.count(postDecks))
	pending, _ := f.restorePending(t)
	assert.Equal(t, 1, pending.Outcome.KeptAccount)
}

func TestSettleRestore_PullForAClientWaitsForTheRestore(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	moved := f.online.deck("0123456789ab")
	moved.Name = "Renamed elsewhere"
	f.online.putDeck(moved)
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))
	f.online.resetCalls()

	require.NoError(t, f.svc.PullDecks(f.ctx))

	assert.Equal(t, "Mine", f.localDeck(t, "0123456789ab").Name,
		"a pull must not hand the deck to the account before the choice is applied")
	assert.Zero(t, f.online.count(getDecks))
}

func TestSettleRestore_GateRefusalIsIdle(t *testing.T) {
	f := newSyncFixture(t)
	gated := librarysync.New(&librarysync.Options{
		Config: f.cfg, DB: f.db, NewClient: f.newClient,
		Gate: func(context.Context) (context.Context, func(), error) {
			return nil, nil, assert.AnError
		},
	})

	_, err := gated.SyncState(f.ctx)
	require.ErrorIs(t, err, librarysync.ErrRestoring)
	assert.True(t, librarysync.IsIdleError(err), "waiting out a restore is not a failure to back off from")
	_, err = gated.SyncDecks(f.ctx)
	require.ErrorIs(t, err, librarysync.ErrRestoring)
	require.ErrorIs(t, gated.PullDecks(f.ctx), librarysync.ErrRestoring)
	_, err = gated.SyncInventory(f.ctx, false)
	require.ErrorIs(t, err, librarysync.ErrRestoring)
	assert.Zero(t, f.online.count(getState))
}

// A device that has only ever pushed still reads decks from the start, and a
// read from the start lists no deleted decks: the deletion is known only by
// the deck's absence, without its revision.
func deckDeletedWithoutATombstoneSeen(t *testing.T, f *syncFixture) {
	t.Helper()
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
}

func TestSettleRestore_BackupRevivesADeckWhoseDeletionWasNeverPulled(t *testing.T) {
	f := newSyncFixture(t)
	deckDeletedWithoutATombstoneSeen(t, f)
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	revived := f.online.deck("0123456789ab")
	require.NotNil(t, revived)
	assert.False(t, revived.Deleted)
	assert.Equal(t, []string{"**a"}, fakeItemScripts(revived))
	assert.Equal(t, []string{"**a"}, itemScripts(f.localDeck(t, "0123456789ab")),
		"a stale row must not pass the deck off as agreed and delete it here")
}

func TestSettleRestore_AccountRemovesADeckWhoseDeletionWasNeverPulled(t *testing.T) {
	f := newSyncFixture(t)
	deckDeletedWithoutATombstoneSeen(t, f)
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))

	f.syncDecks(t)

	_, err := f.db.UserDB.GetDeck("0123456789ab")
	require.ErrorIs(t, err, database.ErrDeckNotFound)
	assert.True(t, f.online.deck("0123456789ab").Deleted)
}

// A deck the account had already refused differs from the account's copy
// without the restore having made the difference. Choosing the account must
// not take it as something the restore put back and replace it.
func TestSettleRestore_DeckTheAccountHadAlreadyRefusedIsLeftAlone(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = append(deck.Items, database.DeckItem{Kind: database.DeckItemKindCard, CardID: "NOSUCHCARD00"})
	})
	f.syncDecks(t)
	require.NotEmpty(t, f.deckSyncRow(t, "0123456789ab").RejectedHash, "the account refuses the unknown card")
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))
	f.online.resetCalls()

	f.syncDecks(t)

	assert.Len(t, f.localDeck(t, "0123456789ab").Items, 2, "the deck keeps the edit the account turned down")
	assert.NotEmpty(t, f.deckSyncRow(t, "0123456789ab").RejectedCode, "and still shows as not synced")
	pending, _ := f.restorePending(t)
	assert.Zero(t, pending.Outcome.Decks)
}

func TestSettleRestore_GameTheAccountHadAlreadyRefusedIsLeftAlone(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.online.setRejectState("invalid_identity")
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	f.online.setRejectState("")
	f.pendRestore(t, database.LibraryRestoreModeAccount)
	f.online.resetCalls()

	f.syncState(t)

	assert.True(t, f.localRow(t, metroidUSA).IsFavorite, "a favorite the account refused is still the user's")
	pending, _ := f.restorePending(t)
	assert.Zero(t, pending.Outcome.Games)
}

// A deck the account deleted, kept here for its edits and then refused when
// it was pushed back, sits on the device marked as not synced. That was so
// before the restore, so choosing the account must not delete it.
func TestSettleRestore_RefusedDeckTheAccountDeletedIsLeftAlone(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = append(deck.Items, database.DeckItem{Kind: database.DeckItemKindCard, CardID: "NOSUCHCARD00"})
	})
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	row := f.deckSyncRow(t, "0123456789ab")
	require.NotEmpty(t, row.RejectedHash, "the account refuses to bring the deck back with an unknown card")
	require.Positive(t, row.Revision)
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))

	f.syncDecks(t)

	assert.Len(t, f.localDeck(t, "0123456789ab").Items, 2, "the deck is still here")
	pending, _ := f.restorePending(t)
	assert.Zero(t, pending.Outcome.DecksDeleted)
}

func TestSettleRestore_ARefusedReviveIsNotCountedAsBroughtBack(t *testing.T) {
	f := newSyncFixtureWithInbox(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	// The backup's deck names a card the account does not know.
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"),
		database.DeckItem{Kind: database.DeckItemKindCard, CardID: "NOSUCHCARD00"})
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.settleBoth(t)

	assert.True(t, f.online.deck("0123456789ab").Deleted, "the account did not take the deck back")
	assert.Len(t, f.localDeck(t, "0123456789ab").Items, 2, "it stays on the device")
	messages := f.restoreInboxMessages(t)
	require.Len(t, messages, 1)
	assert.NotContains(t, messages[0].Body, "brought back")
	assert.Contains(t, messages[0].Body, "did not take 1 item; kept on this device only")
}

// With one half settled and the other not, nothing ordinary syncs: the
// library is only half decided.
func TestSettleRestore_OrdinarySyncWaitsForBothHalves(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	f.pendRestore(t, database.LibraryRestoreModeAccount)
	f.syncState(t)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagLiked, true)
	f.online.resetCalls()

	_, err := f.svc.SyncState(f.ctx)

	require.ErrorIs(t, err, librarysync.ErrRestoreUnsettled)
	assert.True(t, librarysync.IsDeferredError(err), "the pass is asked again, not counted as done")
	assert.Zero(t, f.online.count(postState))

	f.syncDecks(t)
	f.syncState(t)
	row := f.online.stateRow("Game", "NES", "metroid")
	assert.Equal(t, "liked", row.Reaction, "the edit goes once both are settled")
}

func TestSettleRestore_AccountKeepsItsImageOverARestoredCoverChange(t *testing.T) {
	f := newSyncFixture(t)
	covers := withDeckCovers(t, f)
	f.createDeck(t, "0123456789ab", "Covered", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	// The backup holds a cover change that never reached the account.
	f.setCover(t, covers, "0123456789ab")
	f.pendRestore(t, database.LibraryRestoreModeAccount, backupDecks("0123456789ab"))

	f.settleBoth(t)
	f.syncDecks(t)

	assert.Empty(t, f.localDeck(t, "0123456789ab").CoverPending)
	assert.Nil(t, f.online.deck("0123456789ab").ImageURL, "choosing the account sends no cover either")
}

func TestSettleRestore_ARefusedDeckIsNotCountedAsSent(t *testing.T) {
	f := newSyncFixtureWithInbox(t)
	f.createDeck(t, "0123456789ab", "Mine", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.editDeck(t, "0123456789ab", func(deck *database.Deck) {
		deck.Items = append(deck.Items, database.DeckItem{Kind: database.DeckItemKindCard, CardID: "NOSUCHCARD00"})
	})
	// Marked unsettled before any pass sees the edit, as a restore leaves it.
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.settleBoth(t)

	messages := f.restoreInboxMessages(t)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0].Body, "Nothing from the backup changed your Zaparoo account.")
	assert.Contains(t, messages[0].Body, "did not take 1 item")
	assert.NotContains(t, messages[0].Body, "other devices will follow")
}

// A newer row from the account must not wipe the note that the account had
// refused what this device offered for the game.
func TestSettleRestore_ANewerAccountRowKeepsTheRefusal(t *testing.T) {
	f := newSyncFixture(t, metroidUSA)
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagFavorite, true)
	f.syncState(t)
	f.online.setRejectState("invalid_state")
	f.setLocalFlag(t, metroidUSA, database.MediaUserFlagPlayLater, true)
	f.syncState(t)
	f.online.setRejectState("")
	// The account's row moves on elsewhere, without touching play later.
	f.online.putStateRow(&fakeStateRow{
		MediaType: "Game", SystemID: "NES", CoreSlug: "metroid", Favorite: true, Reaction: "liked",
	})
	f.pendRestore(t, database.LibraryRestoreModeAccount)

	f.syncState(t)

	local := f.localRow(t, metroidUSA)
	assert.True(t, local.IsPlayLater, "the refused edit is still the user's")
	assert.True(t, local.IsLiked, "and the account's change arrives as it would on any pass")
}

func TestRestorePending(t *testing.T) {
	f := newSyncFixture(t)
	assert.False(t, f.svc.RestorePending())
	f.pendRestore(t, database.LibraryRestoreModeAccount)
	assert.True(t, f.svc.RestorePending(), "the scheduler settles a restore without its startup delay")
}

// A deck the account locked and then deleted cannot be brought back, and
// there is no copy of it to take either.
func TestSettleRestore_LockedDeckTheAccountDeletedIsNotBroughtBack(t *testing.T) {
	f := newSyncFixture(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.syncDecks(t)
	f.syncDecks(t)
	remote := f.online.deck("0123456789ab")
	remote.Deleted = true
	remote.IsLocked = true
	remote.Items = nil
	f.online.putDeck(remote)
	f.syncDecks(t)
	f.createDeck(t, "0123456789ab", "Old", scriptDeckItem("A", "**a"))
	f.pendRestore(t, database.LibraryRestoreModeBackup, backupDecks("0123456789ab"))

	f.syncDecks(t)

	assert.True(t, f.online.deck("0123456789ab").Deleted)
	_, err := f.db.UserDB.GetDeck("0123456789ab")
	require.ErrorIs(t, err, database.ErrDeckNotFound)
	pending, _ := f.restorePending(t)
	assert.Zero(t, pending.Outcome.DecksRevived)
	assert.Equal(t, 1, pending.Outcome.Refused)
}

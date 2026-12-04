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

package backup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	testinghelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	testifymock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const testLibraryLink = "https://online.test#abcd1234"

// seedLibrarySync makes db look like a device that has synced under link up
// to the given cursors.
func seedLibrarySync(t *testing.T, db database.UserDBI, link, stateSince, decksSince string) {
	t.Helper()
	require.NoError(t, db.SetDeviceState(database.DeviceStateKeyLibraryStateLink, link))
	require.NoError(t, db.SetDeviceState(database.DeviceStateKeyLibraryDecksLink, link))
	require.NoError(t, db.SetDeviceState(database.DeviceStateKeyLibraryStateSince, stateSince))
	require.NoError(t, db.SetDeviceState(database.DeviceStateKeyLibraryDecksSince, decksSince))
	require.NoError(t, db.SetDeviceState(database.DeviceStateKeyLibrarySyncEnabledSeen, "1"))
}

func stateBase(key string, revision int64, favorite bool) database.LibraryStateSyncRow {
	return database.LibraryStateSyncRow{
		IdentityKey: key, MediaType: "game", SystemID: "NES", CoreSlug: key,
		Intent: database.LibraryIntentNone, Reaction: database.LibraryReactionNone,
		Favorite: favorite, Revision: revision,
	}
}

// TestCarryLibrarySync_LiveBookkeepingReplacesTheBackups is the heart of the
// restore fix: the device's standing with the account survives the swap, so
// the restored data can be told apart from what the account holds now.
func TestCarryLibrarySync_LiveBookkeepingReplacesTheBackups(t *testing.T) {
	t.Parallel()
	live, cleanupLive := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupLive()
	restored, cleanupRestored := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupRestored()

	seedLibrarySync(t, live, testLibraryLink, "1084", "40")
	require.NoError(t, live.UpsertLibraryStateSync([]database.LibraryStateSyncRow{stateBase("mario", 1084, false)}))
	require.NoError(t, live.UpsertDeckSync([]database.DeckSyncRow{{
		DeckID: "AAAAAAAAAAAA", Snapshot: `{"name":"live"}`, Revision: 40,
		RejectedCode: "invalid_script", RejectedHash: "h",
		RejectedItems: []database.DeckSyncItemError{{ItemID: 7, Code: "invalid_script"}},
	}}))

	seedLibrarySync(t, restored, testLibraryLink, "1082", "31")
	require.NoError(t, restored.UpsertLibraryStateSync([]database.LibraryStateSyncRow{
		stateBase("mario", 1082, true), stateBase("zelda", 900, true),
	}))
	require.NoError(t, restored.UpsertDeckSync([]database.DeckSyncRow{
		{DeckID: "AAAAAAAAAAAA", Snapshot: `{"name":"old"}`, Revision: 31},
		{DeckID: "BBBBBBBBBBBB", Snapshot: `{"name":"gone since"}`, Revision: 12},
		{DeckID: "CCCCCCCCCCCC", Revision: 0},
	}))

	mgr := &Manager{database: &database.Database{UserDB: live}}
	mgr.WithLibraryRestoreMode(database.LibraryRestoreModeBackup)
	snapshot, err := mgr.snapshotLibrarySync()
	require.NoError(t, err)
	require.NotNil(t, snapshot)

	mgr.database.UserDB = restored
	require.NoError(t, mgr.carryLibrarySync(snapshot))

	states, err := restored.ListLibraryStateSync()
	require.NoError(t, err)
	require.Len(t, states, 1, "the backup's bases are replaced, not merged")
	assert.Equal(t, int64(1084), states[0].Revision)
	assert.False(t, states[0].Favorite)

	decks, err := restored.ListDeckSync()
	require.NoError(t, err)
	require.Len(t, decks, 1)
	assert.Equal(t, int64(40), decks[0].Revision)
	assert.Equal(t, "invalid_script", decks[0].RejectedCode, "the refusal itself is kept")
	assert.Equal(t, "h", decks[0].RejectedHash)
	assert.Empty(t, decks[0].RejectedItems, "but it names item rows of the replaced database")

	since, _, err := restored.GetDeviceState(database.DeviceStateKeyLibraryStateSince)
	require.NoError(t, err)
	assert.Equal(t, "1084", since)
	since, _, err = restored.GetDeviceState(database.DeviceStateKeyLibraryDecksSince)
	require.NoError(t, err)
	assert.Equal(t, "40", since)

	pending, found, err := database.LoadLibraryRestorePending(restored)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, database.LibraryRestoreModeBackup, pending.Mode)
	assert.True(t, pending.BackupSyncedState)
	assert.True(t, pending.BackupSyncedDecks)
	assert.ElementsMatch(t, []string{"AAAAAAAAAAAA", "BBBBBBBBBBBB"}, pending.BackupDeckIDs,
		"only decks the backup had agreed with the account can have been deleted there since")
	assert.False(t, pending.StateDone)
	assert.False(t, pending.DecksDone)
}

func TestCarryLibrarySync_BackupFromAnotherLinkNeverKnewTheAccount(t *testing.T) {
	t.Parallel()
	live, cleanupLive := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupLive()
	restored, cleanupRestored := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupRestored()

	seedLibrarySync(t, live, testLibraryLink, "50", "50")
	seedLibrarySync(t, restored, "https://online.test#ffffffff", "900", "900")
	require.NoError(t, restored.UpsertDeckSync([]database.DeckSyncRow{{DeckID: "AAAAAAAAAAAA", Revision: 9}}))

	mgr := &Manager{database: &database.Database{UserDB: live}}
	snapshot, err := mgr.snapshotLibrarySync()
	require.NoError(t, err)
	mgr.database.UserDB = restored
	require.NoError(t, mgr.carryLibrarySync(snapshot))

	pending, found, err := database.LoadLibraryRestorePending(restored)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, database.LibraryRestoreModeAccount, pending.Mode, "the account is the default")
	assert.False(t, pending.BackupSyncedState)
	assert.False(t, pending.BackupSyncedDecks)
	assert.Empty(t, pending.BackupDeckIDs)
	link, _, err := restored.GetDeviceState(database.DeviceStateKeyLibraryStateLink)
	require.NoError(t, err)
	assert.Equal(t, testLibraryLink, link)
}

// A device that has only ever pushed still reads the account from the start,
// so its cursor is zero while its rows show the account agreed with it.
func TestCarryLibrarySync_BackupThatOnlyPushedWasStillSyncing(t *testing.T) {
	t.Parallel()
	live, cleanupLive := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupLive()
	restored, cleanupRestored := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupRestored()

	seedLibrarySync(t, live, testLibraryLink, "0", "0")
	seedLibrarySync(t, restored, testLibraryLink, "0", "0")
	require.NoError(t, restored.UpsertLibraryStateSync([]database.LibraryStateSyncRow{stateBase("mario", 1, true)}))
	require.NoError(t, restored.UpsertDeckSync([]database.DeckSyncRow{{DeckID: "aaaaaaaaaaaa", Revision: 4}}))

	mgr := &Manager{database: &database.Database{UserDB: live}}
	snapshot, err := mgr.snapshotLibrarySync()
	require.NoError(t, err)
	mgr.database.UserDB = restored
	require.NoError(t, mgr.carryLibrarySync(snapshot))

	pending, found, err := database.LoadLibraryRestorePending(restored)
	require.NoError(t, err)
	require.True(t, found)
	assert.True(t, pending.BackupSyncedState)
	assert.True(t, pending.BackupSyncedDecks)
	assert.Equal(t, []string{"aaaaaaaaaaaa"}, pending.BackupDeckIDs)
}

// The link is written before the first pull, so on its own it does not show
// that the backup ever read the account.
func TestCarryLibrarySync_LinkWithoutAnythingReadIsNotSyncing(t *testing.T) {
	t.Parallel()
	live, cleanupLive := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupLive()
	restored, cleanupRestored := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupRestored()

	seedLibrarySync(t, live, testLibraryLink, "50", "50")
	seedLibrarySync(t, restored, testLibraryLink, "0", "0")
	require.NoError(t, restored.UpsertDeckSync([]database.DeckSyncRow{{DeckID: "aaaaaaaaaaaa", Revision: 0}}))

	mgr := &Manager{database: &database.Database{UserDB: live}}
	snapshot, err := mgr.snapshotLibrarySync()
	require.NoError(t, err)
	mgr.database.UserDB = restored
	require.NoError(t, mgr.carryLibrarySync(snapshot))

	pending, found, err := database.LoadLibraryRestorePending(restored)
	require.NoError(t, err)
	require.True(t, found)
	assert.False(t, pending.BackupSyncedState)
	assert.False(t, pending.BackupSyncedDecks)
	assert.Empty(t, pending.BackupDeckIDs)
}

func TestCarryLibrarySync_NeverSyncedLeavesNothingToSettle(t *testing.T) {
	t.Parallel()
	live, cleanupLive := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupLive()
	restored, cleanupRestored := testinghelpers.NewInMemoryUserDB(t)
	defer cleanupRestored()

	// The backup was itself taken mid-restore and carries that record.
	stale := database.LibraryRestorePending{Mode: database.LibraryRestoreModeBackup}
	require.NoError(t, database.StoreLibraryRestorePending(restored, &stale))
	seedLibrarySync(t, restored, testLibraryLink, "10", "10")
	require.NoError(t, restored.UpsertLibraryStateSync([]database.LibraryStateSyncRow{stateBase("mario", 9, true)}))
	require.NoError(t, restored.UpsertDeckSync([]database.DeckSyncRow{{DeckID: "aaaaaaaaaaaa", Revision: 4}}))

	mgr := &Manager{database: &database.Database{UserDB: live}}
	snapshot, err := mgr.snapshotLibrarySync()
	require.NoError(t, err)
	assert.Nil(t, snapshot)
	mgr.database.UserDB = restored
	require.NoError(t, mgr.carryLibrarySync(snapshot))

	_, found, err := database.LoadLibraryRestorePending(restored)
	require.NoError(t, err)
	assert.False(t, found, "a record from some other restore must not settle this one")
	// Bookkeeping the backup carried is rolled-back state. Trusted, it would
	// have the first pass lay the account's copy over the restored one.
	_, found, err = restored.GetDeviceState(database.DeviceStateKeyLibraryStateSince)
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = restored.GetDeviceState(database.DeviceStateKeyLibraryDecksLink)
	require.NoError(t, err)
	assert.False(t, found)
	states, err := restored.ListLibraryStateSync()
	require.NoError(t, err)
	assert.Empty(t, states)
	decks, err := restored.ListDeckSync()
	require.NoError(t, err)
	assert.Empty(t, decks)
}

// withLibrarySyncMocks replaces the test env's never-synced defaults with a
// device that holds bookkeeping.
func withLibrarySyncMocks(env *backupTestEnv, replaceErr error) {
	kept := env.UserDB.ExpectedCalls[:0]
	for _, call := range env.UserDB.ExpectedCalls {
		if call.Method != "GetDeviceState" && call.Method != "ReplaceLibrarySyncBookkeeping" {
			kept = append(kept, call)
		}
	}
	env.UserDB.ExpectedCalls = kept
	env.UserDB.On("GetDeviceState", database.DeviceStateKeyLibraryStateLink).Return(testLibraryLink, true, nil)
	env.UserDB.On("GetDeviceState", database.DeviceStateKeyLibraryStateSince).Return("7", true, nil)
	env.UserDB.On("GetDeviceState", testifymock.AnythingOfType("string")).Return("", false, nil)
	env.UserDB.On("ListLibraryStateSync").Return([]database.LibraryStateSyncRow{stateBase("mario", 7, true)}, nil)
	env.UserDB.On("ListDeckSync").Return([]database.DeckSyncRow{}, nil)
	env.UserDB.On("ReplaceLibrarySyncBookkeeping", testifymock.Anything).Return(replaceErr)
}

func TestManagerRestoreCarriesLibrarySyncBookkeeping(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	withLibrarySyncMocks(&env, nil)
	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)

	restored, err := env.Manager.WithLibraryRestoreMode(database.LibraryRestoreModeBackup).
		Restore(context.Background(), info.Name)
	require.NoError(t, err)
	assert.Equal(t, database.LibraryRestoreModeBackup, restored.LibrarySync)
	env.UserDB.AssertCalled(t, "ReplaceLibrarySyncBookkeeping", testifymock.MatchedBy(
		func(bookkeeping *database.LibrarySyncBookkeeping) bool {
			pending := database.DecodeLibraryRestorePending(
				bookkeeping.DeviceState[database.DeviceStateKeyLibraryRestorePending])
			return len(bookkeeping.StateRows) == 1 && bookkeeping.StateRows[0].Revision == 7 &&
				bookkeeping.DeviceState[database.DeviceStateKeyLibraryStateSince] == "7" &&
				pending.Mode == database.LibraryRestoreModeBackup
		}))
}

func TestManagerRestoreReportsTheAccountByDefault(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)

	restored, err := env.Manager.Restore(context.Background(), info.Name)
	require.NoError(t, err)
	assert.Equal(t, database.LibraryRestoreModeAccount, restored.LibrarySync)
	// A device that never synced has nothing to settle, and trusts no
	// bookkeeping the backup carried.
	env.UserDB.AssertNumberOfCalls(t, "ReplaceLibrarySyncBookkeeping", 1)
}

func TestManagerRestoreFailsWhenBookkeepingCannotBeCarried(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	withLibrarySyncMocks(&env, errors.New("disk full"))
	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)

	_, err = env.Manager.Restore(context.Background(), info.Name)
	require.ErrorContains(t, err, "preserving library sync bookkeeping after restore")
}

func TestManagerRestoreKeepsTheDevicesLibrarySyncSetting(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	// Backup taken with Library sync off; the device turns it on afterwards.
	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)
	env.Manager.cfg.SetLibrarySync(true)

	_, err = env.Manager.Restore(context.Background(), info.Name)
	require.NoError(t, err)
	assert.True(t, readRestoredConfig(t, &env).LibrarySyncEnabled(),
		"a restore must not withdraw this device's consent to Library sync")
}

func readRestoredConfig(t *testing.T, env *backupTestEnv) *config.Instance {
	t.Helper()
	// #nosec G304 -- the path is under a test-owned temporary root.
	data, err := os.ReadFile(filepath.Join(env.ConfigDir, config.CfgFile))
	require.NoError(t, err)
	restored := &config.Instance{}
	require.NoError(t, restored.LoadTOML(string(data)))
	return restored
}

func TestLibrarySyncPosition(t *testing.T) {
	t.Parallel()
	userDB, cleanup := testinghelpers.NewInMemoryUserDB(t)
	defer cleanup()
	mgr := &Manager{database: &database.Database{UserDB: userDB}}

	assert.Nil(t, mgr.librarySyncPosition(), "a device that never synced records nothing")

	seedLibrarySync(t, userDB, testLibraryLink, "1084", "0")
	position := mgr.librarySyncPosition()
	require.NotNil(t, position)
	assert.Equal(t, testLibraryLink, position.Link)
	require.NotNil(t, position.StateSince)
	assert.Equal(t, int64(1084), *position.StateSince)
	assert.Nil(t, position.DecksSince, "a half that has read nothing has no position")

	// Decks last synced under another link: that cursor describes some
	// other account and is left out.
	require.NoError(t, userDB.SetDeviceState(database.DeviceStateKeyLibraryDecksSince, "40"))
	require.NoError(t, userDB.SetDeviceState(database.DeviceStateKeyLibraryDecksLink, "https://other.test#00"))
	position = mgr.librarySyncPosition()
	require.NotNil(t, position)
	assert.Nil(t, position.DecksSince)
}

func TestManagerCreateRecordsTheLibraryPosition(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	withLibrarySyncMocks(&env, nil)
	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)

	staged := stageTestZip(t, info.Path)
	require.NotNil(t, staged.Manifest.LibrarySync)
	require.NotNil(t, staged.Manifest.LibrarySync.StateSince)
	assert.Equal(t, int64(7), *staged.Manifest.LibrarySync.StateSince)
	assert.Equal(t, testLibraryLink, staged.Manifest.LibrarySync.Link)
}

func TestManagerBackupCarriesDeckCovers(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	cover := filepath.Join(env.DataDir, "decks", "covers", "0123456789ab-0011223344556677.png")
	writeTestFile(t, cover, "cover-bytes")
	stray := filepath.Join(env.DataDir, "decks", "covers", "notes.txt")
	writeTestFile(t, stray, "not a cover")

	info, err := env.Manager.Create(context.Background())
	require.NoError(t, err)
	require.NoError(t, os.Remove(cover))
	require.NoError(t, os.Remove(stray))

	_, err = env.Manager.Restore(context.Background(), info.Name)
	require.NoError(t, err)
	// #nosec G304 -- the path is under a test-owned temporary root.
	restored, err := os.ReadFile(cover)
	require.NoError(t, err, "a deck brought back from a backup needs its cover file")
	assert.Equal(t, "cover-bytes", string(restored))
	assert.NoFileExists(t, stray, "only image files belong to the cover store")
}

// previewServer answers the change count a preview asks for.
func previewServer(t *testing.T, status int, body string, seen *url.Values) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != pathLibraryChanges {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if seen != nil {
			*seen = r.URL.Query()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func previewManager(t *testing.T, baseURL string) *Manager {
	t.Helper()
	env := newBackupTestEnv(t, platformids.Mister)
	require.NoError(t, env.Manager.cfg.SetOnlineBaseURL(baseURL))
	env.Manager.cfg.SetLibrarySync(true)
	configureOnlineTestAuth(t, baseURL)
	return env.Manager.WithRateLimitWaits(time.Millisecond, time.Millisecond, 5*time.Millisecond)
}

func int64Ptr(v int64) *int64 { return &v }

func TestPreviewLibrarySync_CountsWhatTheAccountChanged(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	var query url.Values
	baseURL := previewServer(t, http.StatusOK,
		`{"state_changed":3,"state_reset":false,"decks_changed":2,"decks_deleted":1}`, &query)
	mgr := previewManager(t, baseURL)
	client, err := mgr.NewOnlineClient(baseURL)
	require.NoError(t, err)

	preview := mgr.countLibraryChanges(context.Background(), &LibrarySyncPosition{
		StateSince: int64Ptr(1082), DecksSince: int64Ptr(31), Link: client.LibraryLink(),
	})

	require.True(t, preview.Available)
	assert.Equal(t, 3, preview.GamesChanged)
	assert.Equal(t, 2, preview.DecksChanged)
	assert.Equal(t, 1, preview.DecksDeleted)
	assert.Equal(t, "1082", query.Get("state_since"))
	assert.Equal(t, "31", query.Get("decks_since"))
}

func TestPreviewLibrarySync_OnlyCountsTheHalvesTheBackupRecorded(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	var query url.Values
	baseURL := previewServer(t, http.StatusOK,
		`{"state_changed":3,"state_reset":false,"decks_changed":9,"decks_deleted":0}`, &query)
	mgr := previewManager(t, baseURL)

	preview := mgr.countLibraryChanges(context.Background(), &LibrarySyncPosition{StateSince: int64Ptr(5)})

	require.True(t, preview.Available)
	assert.Equal(t, 3, preview.GamesChanged)
	assert.Zero(t, preview.DecksChanged, "decks counted from the start would be every deck the account holds")
	assert.False(t, query.Has("decks_since"))
}

func TestPreviewLibrarySync_Unavailable(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	position := func() *LibrarySyncPosition { return &LibrarySyncPosition{StateSince: int64Ptr(5)} }

	t.Run("sync off", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusOK, `{}`, nil))
		mgr.cfg.SetLibrarySync(false)
		assert.Equal(t, PreviewReasonSyncOff, mgr.countLibraryChanges(context.Background(), position()).Reason)
	})
	t.Run("backup recorded no position", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusOK, `{}`, nil))
		preview := mgr.countLibraryChanges(context.Background(), nil)
		assert.False(t, preview.Available)
		assert.Equal(t, PreviewReasonNotRecorded, preview.Reason)
	})
	t.Run("position from another link", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusOK, `{}`, nil))
		other := position()
		other.Link = "https://other.test#00"
		assert.Equal(t, PreviewReasonOtherLink, mgr.countLibraryChanges(context.Background(), other).Reason)
	})
	t.Run("not linked", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusOK, `{}`, nil))
		config.SetAuthCfgForTesting(map[string]config.CredentialEntry{})
		assert.Equal(t, PreviewReasonUnlinked, mgr.countLibraryChanges(context.Background(), position()).Reason)
	})
	t.Run("endpoint cannot count", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusNotFound,
			`{"error":{"code":"not_found","message":"no such route"}}`, nil))
		assert.Equal(t, PreviewReasonUnsupported, mgr.countLibraryChanges(context.Background(), position()).Reason)
	})
	t.Run("account erased its library", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusOK, `{"state_changed":40,"state_reset":true}`, nil))
		assert.Equal(t, PreviewReasonAccountReset, mgr.countLibraryChanges(context.Background(), position()).Reason)
	})
	t.Run("account unreachable", func(t *testing.T) {
		mgr := previewManager(t, previewServer(t, http.StatusInternalServerError,
			`{"error":{"code":"internal_error","message":"boom"}}`, nil))
		assert.Equal(t, PreviewReasonUnreachable, mgr.countLibraryChanges(context.Background(), position()).Reason)
	})
}

func TestInspectRemote_PreviewsFromThePositionTheAccountKept(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	var query url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/device/backups/backup-1":
			_, _ = w.Write([]byte(`{"id":"backup-1","backup_type":"manual","schema_version":1,` +
				`"manifest_hash":"h","manifest":{"format":"cas-v1","categories":{}},"categories":{},` +
				`"created_at":"2026-09-14T12:00:00Z","library_state_since":1082,"library_decks_since":31}`))
		case "/v1/device/backups/backup-old":
			_, _ = w.Write([]byte(`{"id":"backup-old","backup_type":"manual","schema_version":1,` +
				`"manifest_hash":"h","categories":{},"created_at":"2026-09-14T12:00:00Z"}`))
		case pathLibraryChanges:
			query = r.URL.Query()
			_, _ = w.Write([]byte(`{"state_changed":4,"decks_changed":1,"decks_deleted":2}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer server.Close()
	mgr := previewManager(t, server.URL)

	info, err := mgr.InspectRemote(context.Background(), "backup-1")
	require.NoError(t, err)
	assert.Equal(t, "backup-1", info.ID)
	assert.Empty(t, info.Manifest, "a preview does not carry the file list")
	require.NotNil(t, info.LibrarySync)
	assert.True(t, info.LibrarySync.Available)
	assert.Equal(t, 4, info.LibrarySync.GamesChanged)
	assert.Equal(t, 2, info.LibrarySync.DecksDeleted)
	assert.Equal(t, "1082", query.Get("state_since"))

	old, err := mgr.InspectRemote(context.Background(), "backup-old")
	require.NoError(t, err)
	require.NotNil(t, old.LibrarySync)
	assert.Equal(t, PreviewReasonNotRecorded, old.LibrarySync.Reason,
		"a snapshot taken before positions were recorded has nothing to compare from")
}

func TestRemoteLibrarySyncPosition_OnlyUnderTheCommittingLink(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	userDB, cleanup := testinghelpers.NewInMemoryUserDB(t)
	defer cleanup()
	baseURL := "https://online.test"
	mgr := previewManager(t, baseURL)
	mgr.database = &database.Database{UserDB: userDB}
	client, err := mgr.newAuthenticatedRemoteClient(baseURL, nil)
	require.NoError(t, err)

	seedLibrarySync(t, userDB, "https://online.test#someoneelse", "10", "20")
	state, decks := remoteLibrarySyncPosition(client, mgr.librarySyncPosition())
	assert.Nil(t, state, "cursors read under another link mean nothing to this account")
	assert.Nil(t, decks)

	seedLibrarySync(t, userDB, client.libraryLink(), "10", "20")
	state, decks = remoteLibrarySyncPosition(client, mgr.librarySyncPosition())
	require.NotNil(t, state)
	require.NotNil(t, decks)
	assert.Equal(t, int64(10), *state)
	assert.Equal(t, int64(20), *decks)
}

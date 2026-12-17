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
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addSyncTestEntry inserts one closed session with the given UUID (may be
// empty to simulate legacy rows) and UpdatedAt.
func addSyncTestEntry(t *testing.T, db *UserDB, id, mediaName string, updatedAt time.Time) int64 {
	t.Helper()
	startTime := updatedAt.Add(-30 * time.Minute)
	endTime := updatedAt
	dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
		ID:            id,
		StartTime:     startTime,
		SystemID:      "snes",
		SystemName:    "Super Nintendo",
		MediaPath:     filepath.Join("games", mediaName+".sfc"),
		MediaName:     mediaName,
		LauncherID:    "test",
		PlayTime:      1800,
		BootUUID:      "boot-1",
		ClockReliable: true,
		ClockSource:   "system",
		Tags:          []string{"region:us", "rev:1"},
		CreatedAt:     startTime,
		UpdatedAt:     updatedAt.Add(-time.Second),
	})
	require.NoError(t, err)
	require.NoError(t, db.CloseMediaHistory(dbid, endTime, 1800))
	return dbid
}

func mediaHistoryIdentityFixture(name string, policyVersion int) *database.MediaIdentity {
	return &database.MediaIdentity{
		MediaType:              "Game",
		CanonicalSystemID:      "SNES",
		DisplayName:            name,
		CoreSlug:               "game",
		ObservationFingerprint: "sha256:fixture",
		Tags: []database.MediaIdentityTag{
			{Type: "extension", Value: "sfc", Role: database.MediaIdentityTagRoleContext},
			{Type: "region", Value: "us", Role: database.MediaIdentityTagRoleIdentity},
		},
		PolicyVersion: policyVersion,
	}
}

func addIdentitySyncTestEntry(
	t *testing.T,
	db *UserDB,
	id string,
	mediaName string,
	updatedAt time.Time,
	identity *database.MediaIdentity,
) int64 {
	t.Helper()
	startTime := updatedAt.Add(-30 * time.Minute)
	endTime := updatedAt
	entry := &database.MediaHistoryEntry{
		ID: id, StartTime: startTime, SystemID: "SNES", SystemName: "Super Nintendo",
		MediaPath: filepath.Join("games", mediaName+".sfc"), MediaName: mediaName,
		LauncherID: "test", PlayTime: 1800, BootUUID: "boot-1", ClockReliable: true,
		ClockSource: "system", CreatedAt: startTime, UpdatedAt: updatedAt.Add(-time.Second),
		MediaIdentity: identity,
	}
	if identity != nil {
		entry.Tags = identity.LegacyTags()
	}
	dbid, err := db.AddMediaHistory(entry)
	require.NoError(t, err)
	require.NoError(t, db.CloseMediaHistory(dbid, endTime, 1800))
	return dbid
}

func TestBackfillMediaHistoryUUIDs_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	legacyID := addSyncTestEntry(t, userDB, "", "Legacy Game", base)
	addSyncTestEntry(t, userDB, "11111111-1111-4111-8111-111111111111", "Modern Game", base.Add(time.Hour))

	backfilled, err := userDB.BackfillMediaHistoryUUIDs()
	require.NoError(t, err)
	assert.Equal(t, int64(1), backfilled, "only the legacy row needs a UUID")

	// Idempotent
	backfilled, err = userDB.BackfillMediaHistoryUUIDs()
	require.NoError(t, err)
	assert.Zero(t, backfilled)

	// The legacy row now appears in sync batches with a UUID
	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 2)
	for _, entry := range batch {
		assert.NotEmpty(t, entry.ID)
		if entry.DBID == legacyID {
			assert.NotEmpty(t, entry.ID)
		}
	}
}

func TestMediaHistoryIdentityBackfillBatch_SelectsOnlyMissingOrOlderPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	missingDBID := addIdentitySyncTestEntry(
		t, userDB, "11111111-1111-4111-8111-111111111111", "Missing", base, nil,
	)
	olderDBID := addIdentitySyncTestEntry(
		t, userDB, "22222222-2222-4222-8222-222222222222", "Older", base.Add(time.Minute),
		mediaHistoryIdentityFixture("Older", 0),
	)
	addIdentitySyncTestEntry(
		t, userDB, "33333333-3333-4333-8333-333333333333", "Current", base.Add(2*time.Minute),
		mediaHistoryIdentityFixture("Current", database.CurrentMediaIdentityPolicyVersion),
	)
	futureDBID := addIdentitySyncTestEntry(
		t, userDB, "44444444-4444-4444-8444-444444444444", "Future", base.Add(3*time.Minute),
		mediaHistoryIdentityFixture("Future", database.CurrentMediaIdentityPolicyVersion+1),
	)

	batch, err := userDB.GetMediaHistoryIdentityBackfillBatch(
		0, database.CurrentMediaIdentityPolicyVersion, 100,
	)
	require.NoError(t, err)
	require.Len(t, batch, 2)
	assert.Equal(t, missingDBID, batch[0].DBID)
	assert.Equal(t, olderDBID, batch[1].DBID)

	updated, err := userDB.UpdateMediaHistoryIdentity(
		futureDBID, mediaHistoryIdentityFixture("Downgrade", database.CurrentMediaIdentityPolicyVersion),
	)
	require.NoError(t, err)
	assert.False(t, updated, "current Core must never overwrite a future-policy snapshot")
}

// An empty batch is how the sweep learns it is finished, so a caller that
// asks for a non-positive limit must get the default page rather than a false
// "nothing left" that stamps the marker and skips every remaining row.
func TestMediaHistoryIdentityBackfillBatch_ClampsNonPositiveLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	addIdentitySyncTestEntry(
		t, userDB, "11111111-1111-4111-8111-111111111111", "First", base, nil,
	)
	addIdentitySyncTestEntry(
		t, userDB, "22222222-2222-4222-8222-222222222222", "Second", base.Add(time.Minute), nil,
	)

	for _, limit := range []int{0, -1} {
		batch, err := userDB.GetMediaHistoryIdentityBackfillBatch(
			0, database.CurrentMediaIdentityPolicyVersion, limit,
		)
		require.NoError(t, err)
		assert.Len(t, batch, 2, "limit %d must fall back to the default page size", limit)
	}
}

func TestMediaHistoryIdentityMutation_RequeuesAfterStaleSyncAcknowledgement(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	dbid := addIdentitySyncTestEntry(
		t, userDB, "11111111-1111-4111-8111-111111111111", "Fallback Name", base, nil,
	)
	initial, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, initial, 1)
	staleRef := database.MediaHistorySyncRef{DBID: dbid, UpdatedAt: initial[0].UpdatedAt}
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{staleRef}, time.Now().Truncate(time.Second),
	))

	identity := mediaHistoryIdentityFixture("Indexed Name", database.CurrentMediaIdentityPolicyVersion)
	updated, err := userDB.UpdateMediaHistoryIdentity(dbid, identity)
	require.NoError(t, err)
	require.True(t, updated)
	// A sync response for the pre-enrichment row can arrive after the update.
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{staleRef}, time.Now().Truncate(time.Second),
	))

	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, "Indexed Name", batch[0].MediaName)
	assert.Equal(t, identity.LegacyTags(), batch[0].Tags)
	assert.Equal(t, identity, batch[0].MediaIdentity)
	assert.Nil(t, batch[0].SyncedAt)
	assert.True(t, batch[0].UpdatedAt.After(staleRef.UpdatedAt))

	updated, err = userDB.UpdateMediaHistoryIdentity(dbid, identity)
	require.NoError(t, err)
	assert.False(t, updated, "same-policy live/backfill races must be idempotent")
}

// A media database indexed before titles fell back to the unstripped name
// still holds empty titles, so the identity snapshot can carry an empty
// display name. It must not blank the name the row was written with: the
// account refuses a session without one.
func TestMediaHistoryIdentityMutation_KeepsNameWhenIndexedTitleIsEmpty(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	for i, displayName := range []string{"", "   "} {
		dbid := addIdentitySyncTestEntry(
			t, userDB, fmt.Sprintf("5555555%d-5555-4555-8555-555555555555", i), "1942", base, nil,
		)
		identity := mediaHistoryIdentityFixture(displayName, database.CurrentMediaIdentityPolicyVersion)
		updated, err := userDB.UpdateMediaHistoryIdentity(dbid, identity)
		require.NoError(t, err)
		require.True(t, updated)

		dbid = addIdentitySyncTestEntry(
			t, userDB, fmt.Sprintf("6666666%d-6666-4666-8666-666666666666", i), "1942", base, nil,
		)
		updated, err = userDB.UpdateMediaHistoryIdentityAndPath(
			dbid, filepath.Join("_Arcade", "1942 (W, Rev B).mra"), identity,
		)
		require.NoError(t, err)
		require.True(t, updated)
	}

	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 4)
	for i := range batch {
		assert.Equal(t, "1942", batch[i].MediaName, "session %s", batch[i].ID)
		assert.Equal(t, database.CurrentMediaIdentityPolicyVersion, batch[i].MediaIdentity.PolicyVersion)
	}
}

// A backfilled arcade set-name row (recorded under a bare set name like
// "pooyan" because the launch wasn't Zaparoo-initiated) must resync under
// its original session UUID with the corrected canonical path, not as a
// second session - the server upserts by session_uuid, so this is what
// keeps the enrichment from creating a duplicate remote session.
func TestMediaHistoryIdentityAndPathMutation_RequeuesWithSameUUIDAndCanonicalPath(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	sessionUUID := "22222222-2222-4222-8222-222222222222"
	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	startTime := base.Add(-30 * time.Minute)
	dbid, err := userDB.AddMediaHistory(&database.MediaHistoryEntry{
		ID: sessionUUID, StartTime: startTime, SystemID: "Arcade", SystemName: "Arcade",
		MediaPath: "pooyan", MediaName: "Arcade", LauncherID: "", PlayTime: 1800,
		BootUUID: "boot-1", ClockReliable: true, ClockSource: "system",
		CreatedAt: startTime, UpdatedAt: base.Add(-time.Second),
	})
	require.NoError(t, err)
	require.NoError(t, userDB.CloseMediaHistory(dbid, base, 1800))

	initial, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, initial, 1)
	require.Equal(t, sessionUUID, initial[0].ID)
	staleRef := database.MediaHistorySyncRef{DBID: dbid, UpdatedAt: initial[0].UpdatedAt}
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{staleRef}, time.Now().Truncate(time.Second),
	))

	canonicalPath := filepath.Join("_Arcade", "Pooyan.mra")
	identity := mediaHistoryIdentityFixture("Pooyan", database.CurrentMediaIdentityPolicyVersion)
	updated, err := userDB.UpdateMediaHistoryIdentityAndPath(dbid, canonicalPath, identity)
	require.NoError(t, err)
	require.True(t, updated)

	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1, "the correction must requeue the existing row, not add a second one")
	assert.Equal(t, sessionUUID, batch[0].ID, "resync must upsert the original session, not create a duplicate")
	assert.Equal(t, canonicalPath, batch[0].MediaPath)
	assert.Equal(t, identity, batch[0].MediaIdentity)
	assert.Nil(t, batch[0].SyncedAt)
	assert.True(t, batch[0].UpdatedAt.After(staleRef.UpdatedAt))
}

func TestMediaHistoryIdentityAndPathMutation_CorrectsPathWithCurrentIdentity(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Now().Truncate(time.Second)
	dbid, err := userDB.AddMediaHistory(&database.MediaHistoryEntry{
		ID: "33333333-3333-4333-8333-333333333333", StartTime: now.Add(-time.Minute),
		SystemID: "Arcade", SystemName: "Arcade", MediaPath: "pooyan", MediaName: "Pooyan",
		BootUUID: "boot-1", ClockReliable: true, ClockSource: "system",
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Second),
	})
	require.NoError(t, err)

	identity := mediaHistoryIdentityFixture("Pooyan", database.CurrentMediaIdentityPolicyVersion)
	updated, err := userDB.UpdateMediaHistoryIdentity(dbid, identity)
	require.NoError(t, err)
	require.True(t, updated)

	canonicalPath := filepath.Join("_Arcade", "Pooyan.mra")
	updated, err = userDB.UpdateMediaHistoryIdentityAndPath(dbid, canonicalPath, identity)
	require.NoError(t, err)
	require.True(t, updated, "canonical path correction must not be blocked by a current identity")

	history, err := userDB.GetMediaHistory([]string{"Arcade"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, canonicalPath, history[0].MediaPath)
	assert.Equal(t, identity, history[0].MediaIdentity)
}

func TestMediaHistoryCloseAndIdentityEnrichment_PreserveBothUpdates(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Now().Truncate(time.Second)
	dbid, err := userDB.AddMediaHistory(&database.MediaHistoryEntry{
		ID: "11111111-1111-4111-8111-111111111111", StartTime: now.Add(-time.Minute),
		SystemID: "SNES", SystemName: "Super Nintendo", MediaPath: filepath.Join("games", "Game.sfc"),
		MediaName: "Fallback", LauncherID: "test", BootUUID: "boot-1", ClockReliable: true,
		ClockSource: "system", CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Second),
	})
	require.NoError(t, err)
	identity := mediaHistoryIdentityFixture("Indexed", database.CurrentMediaIdentityPolicyVersion)

	errCh := make(chan error, 2)
	go func() {
		_, updateErr := userDB.UpdateMediaHistoryIdentity(dbid, identity)
		errCh <- updateErr
	}()
	go func() {
		errCh <- userDB.CloseMediaHistory(dbid, now, 60)
	}()
	require.NoError(t, <-errCh)
	require.NoError(t, <-errCh)

	entries, err := userDB.GetMediaHistory(nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, identity, entries[0].MediaIdentity)
	assert.Equal(t, "Indexed", entries[0].MediaName)
	require.NotNil(t, entries[0].EndTime)
	assert.Equal(t, now, *entries[0].EndTime)
	assert.Equal(t, 60, entries[0].PlayTime)
}

func TestGetMediaHistorySyncBatch_CursorWalk_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	addSyncTestEntry(t, userDB, "11111111-1111-4111-8111-111111111111", "Game A", base)
	addSyncTestEntry(t, userDB, "22222222-2222-4222-8222-222222222222", "Game B", base.Add(time.Hour))
	// Same UpdatedAt as Game B: DBID breaks the tie
	addSyncTestEntry(t, userDB, "33333333-3333-4333-8333-333333333333", "Game C", base.Add(time.Hour))
	// A row without a UUID never syncs
	addSyncTestEntry(t, userDB, "", "No UUID", base.Add(2*time.Hour))

	// Full walk from zero, one row at a time, ordered (UpdatedAt, DBID)
	var seen []string
	cursor, cursorDBID := time.Time{}, int64(0)
	for {
		batch, err := userDB.GetMediaHistorySyncBatch(cursor, cursorDBID, 1)
		require.NoError(t, err)
		if len(batch) == 0 {
			break
		}
		seen = append(seen, batch[0].MediaName)
		cursor = batch[0].UpdatedAt
		cursorDBID = batch[0].DBID
	}
	assert.Equal(t, []string{"Game A", "Game B", "Game C"}, seen)

	// Resuming from a mid-tie cursor returns only rows after it
	batch, err := userDB.GetMediaHistorySyncBatch(base.Add(time.Hour), 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 2, "both rows sharing the cursor timestamp re-send")
	assert.Equal(t, "Game B", batch[0].MediaName)
	assert.Equal(t, "Game C", batch[1].MediaName)
	assert.Equal(t, []string{"region:us", "rev:1"}, batch[0].Tags,
		"snapshotted tags round-trip through the sync batch")
}

func TestSyncedWatermarkRows_RequeueOnlyAfterMutation_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	updatedAt := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	dbid := addSyncTestEntry(
		t, userDB, "11111111-1111-4111-8111-111111111111", "Game A", updatedAt,
	)
	ref := database.MediaHistorySyncRef{DBID: dbid, UpdatedAt: updatedAt}
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{ref}, time.Now().Truncate(time.Second),
	))

	batch, err := userDB.GetMediaHistorySyncBatch(updatedAt, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, batch, "acknowledged rows at the server watermark must not repeat")

	// A same-second update advances UpdatedAt and clears SyncedAt. A stale
	// acknowledgement arriving afterward must not mark the newer version.
	require.NoError(t, userDB.CloseMediaHistory(dbid, updatedAt, 1900))
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{ref}, time.Now().Truncate(time.Second),
	))
	batch, err = userDB.GetMediaHistorySyncBatch(updatedAt, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, dbid, batch[0].DBID)
	assert.Equal(t, 1900, batch[0].PlayTime)
	assert.True(t, batch[0].UpdatedAt.After(updatedAt))
	assert.Nil(t, batch[0].SyncedAt)
}

func TestGetMediaHistorySyncBatch_IncludesUnsyncedBeforeServerWatermark_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	unreliableTime := time.Unix(60, 0)
	dbid := addSyncTestEntry(
		t, userDB, "11111111-1111-4111-8111-111111111111", "Epoch Game", unreliableTime,
	)
	serverWatermark := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, userDB.ResetMediaHistorySyncAfter(&serverWatermark))

	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, dbid, batch[0].DBID)
	assert.True(t, batch[0].UpdatedAt.Before(serverWatermark))
}

func TestResetMediaHistorySyncAfter_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	dbidA := addSyncTestEntry(t, userDB, "11111111-1111-4111-8111-111111111111", "Game A", base)
	dbidB := addSyncTestEntry(
		t, userDB, "22222222-2222-4222-8222-222222222222", "Game B", base.Add(time.Hour),
	)
	refs := []database.MediaHistorySyncRef{
		{DBID: dbidA, UpdatedAt: base},
		{DBID: dbidB, UpdatedAt: base.Add(time.Hour)},
	}
	require.NoError(t, userDB.MarkMediaHistorySynced(refs, time.Now().Truncate(time.Second)))

	watermark := base
	require.NoError(t, userDB.ResetMediaHistorySyncAfter(&watermark))
	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, dbidB, batch[0].DBID, "rows newer than server state must requeue")

	require.NoError(t, userDB.ResetMediaHistorySyncAfter(nil))
	batch, err = userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 2, "nil server watermark must requeue every local row")
}

func TestResetMediaHistorySyncAfter_SkipsUnsyncedRows(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	dbidA := addSyncTestEntry(t, userDB, "11111111-1111-4111-8111-111111111111", "Game A", base)
	addSyncTestEntry(t, userDB, "22222222-2222-4222-8222-222222222222", "Game B", base.Add(time.Hour))
	require.NoError(t, userDB.MarkMediaHistorySynced(
		[]database.MediaHistorySyncRef{{DBID: dbidA, UpdatedAt: base}}, time.Now().Truncate(time.Second),
	))

	// Count every row the reset rewrites. Game B is already unsynced, so
	// only Game A may be touched.
	sqlDB := userDB.sql.Load()
	_, err := sqlDB.ExecContext(context.Background(), `
		CREATE TABLE ResetRewrites (DBID INTEGER);
		CREATE TRIGGER count_reset_rewrites AFTER UPDATE OF SyncedAt ON MediaHistory
		BEGIN INSERT INTO ResetRewrites (DBID) VALUES (NEW.DBID); END;
	`)
	require.NoError(t, err)

	watermark := base.Add(-time.Hour)
	require.NoError(t, userDB.ResetMediaHistorySyncAfter(&watermark))
	require.NoError(t, userDB.ResetMediaHistorySyncAfter(nil))

	var rewritten []int64
	rows, err := sqlDB.QueryContext(context.Background(), `SELECT DBID FROM ResetRewrites ORDER BY rowid`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	for rows.Next() {
		var dbid int64
		require.NoError(t, rows.Scan(&dbid))
		rewritten = append(rewritten, dbid)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []int64{dbidA}, rewritten)
}

func TestMarkMediaHistorySynced_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	dbidA := addSyncTestEntry(t, userDB, "11111111-1111-4111-8111-111111111111", "Game A", base)
	addSyncTestEntry(t, userDB, "22222222-2222-4222-8222-222222222222", "Game B", base.Add(time.Hour))

	// No-op on empty input
	require.NoError(t, userDB.MarkMediaHistorySynced(nil, time.Now()))

	syncedAt := time.Now().Truncate(time.Second)
	require.NoError(t, userDB.MarkMediaHistorySynced([]database.MediaHistorySyncRef{
		{DBID: dbidA, UpdatedAt: base},
	}, syncedAt))

	batch, err := userDB.GetMediaHistorySyncBatch(time.Time{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, "Game B", batch[0].MediaName)
	assert.NotEqual(t, dbidA, batch[0].DBID, "acknowledged exact version must be excluded")
}

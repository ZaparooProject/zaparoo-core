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
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/dbtemplate"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTempUserDB(t *testing.T) (db *UserDB, cleanup func()) {
	tempDir, err := os.MkdirTemp("", "zaparoo-test-userdb-*")
	require.NoError(t, err)
	dbtemplate.Seed(t, "userdb-internal", tempDir, func(dir string) error {
		tplDB, openErr := openTempUserDB(dir)
		if openErr != nil {
			return openErr
		}
		return tplDB.Close()
	})

	db, err = openTempUserDB(tempDir)
	require.NoError(t, err)

	cleanup = func() {
		if db != nil {
			_ = db.Close()
		}
		_ = os.RemoveAll(tempDir)
	}

	return db, cleanup
}

func openTempUserDB(dataDir string) (*UserDB, error) {
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: dataDir,
	})
	return OpenUserDB(context.Background(), mockPlatform)
}

func TestUserDB_OpenClose_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Database should be functional - test with a simple operation
	// Try truncating (which should work if DB is open)
	err := userDB.Truncate()
	require.NoError(t, err)

	// Should be able to close cleanly
	err = userDB.Close()
	require.NoError(t, err)

	// After close, operations should fail with database closed error
	err = userDB.Truncate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database is closed")
}

func TestUserDB_GetDBPath_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	dbPath := userDB.GetDBPath()

	// Path should not be empty
	assert.NotEmpty(t, dbPath)

	// Path should end with the correct database filename
	assert.Contains(t, dbPath, "user.db")

	// Database file should exist
	_, err := os.Stat(dbPath)
	assert.NoError(t, err, "Database file should exist at the returned path")
}

func TestMappingCRUD_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Create a test mapping
	mapping := database.Mapping{
		Added:    time.Now().Unix(),
		Label:    "Integration Test Mapping",
		Enabled:  true,
		Type:     "id", // Valid mapping type
		Match:    "exact",
		Pattern:  "test-pattern-123",
		Override: "test-override",
	}

	// Test AddMapping
	err := userDB.AddMapping(&mapping)
	require.NoError(t, err, "Should be able to add mapping")

	// Test GetAllMappings to find our mapping
	allMappings, err := userDB.GetAllMappings()
	require.NoError(t, err, "Should be able to get all mappings")
	assert.Len(t, allMappings, 1, "Should have exactly 1 mapping")

	createdMapping := allMappings[0]
	assert.Equal(t, mapping.Label, createdMapping.Label)
	assert.Equal(t, mapping.Type, createdMapping.Type)
	assert.Equal(t, mapping.Pattern, createdMapping.Pattern)
	assert.Positive(t, createdMapping.DBID, "Should have assigned a DBID")

	// Test GetMapping by ID
	retrievedMapping, err := userDB.GetMapping(createdMapping.DBID)
	require.NoError(t, err, "Should be able to get mapping by ID")
	assert.Equal(t, createdMapping.DBID, retrievedMapping.DBID)
	assert.Equal(t, mapping.Label, retrievedMapping.Label)

	// Test UpdateMapping
	updatedMapping := retrievedMapping
	updatedMapping.Label = "Updated Integration Test Mapping"
	updatedMapping.Enabled = false

	err = userDB.UpdateMapping(updatedMapping.DBID, &updatedMapping)
	require.NoError(t, err, "Should be able to update mapping")

	// Verify update worked
	verifyMapping, err := userDB.GetMapping(updatedMapping.DBID)
	require.NoError(t, err, "Should be able to get updated mapping")
	assert.Equal(t, updatedMapping.Label, verifyMapping.Label)
	assert.False(t, verifyMapping.Enabled, "Should be disabled after update")

	// Test DeleteMapping
	err = userDB.DeleteMapping(updatedMapping.DBID)
	require.NoError(t, err, "Should be able to delete mapping")

	// Confirm deletion - GetMapping should fail
	_, err = userDB.GetMapping(updatedMapping.DBID)
	require.Error(t, err, "Getting deleted mapping should fail")

	// Confirm deletion - GetAllMappings should return empty
	finalMappings, err := userDB.GetAllMappings()
	require.NoError(t, err, "Should be able to get all mappings after deletion")
	assert.Empty(t, finalMappings, "Should have 0 mappings after deletion")
}

func TestUserDB_CleanupHistory_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Add test history entries with different timestamps
	now := time.Now()
	oldEntry := database.HistoryEntry{
		Time:       now.AddDate(0, 0, -60), // 60 days old
		Type:       "nfc",
		TokenID:    "old-token",
		TokenValue: "old-value",
		TokenData:  "old-data",
		Success:    true,
	}
	recentEntry := database.HistoryEntry{
		Time:       now.AddDate(0, 0, -10), // 10 days old
		Type:       "nfc",
		TokenID:    "recent-token",
		TokenValue: "recent-value",
		TokenData:  "recent-data",
		Success:    true,
	}
	veryRecentEntry := database.HistoryEntry{
		Time:       now,
		Type:       "nfc",
		TokenID:    "very-recent-token",
		TokenValue: "very-recent-value",
		TokenData:  "very-recent-data",
		Success:    true,
	}

	// Add all entries
	err := userDB.AddHistory(&oldEntry)
	require.NoError(t, err)
	err = userDB.AddHistory(&recentEntry)
	require.NoError(t, err)
	err = userDB.AddHistory(&veryRecentEntry)
	require.NoError(t, err)

	// Verify all 3 entries exist
	allHistory, err := userDB.GetHistory(0)
	require.NoError(t, err)
	assert.Len(t, allHistory, 3, "Should have 3 history entries before cleanup")

	// Run cleanup with 30-day retention
	rowsDeleted, err := userDB.CleanupHistory(30)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rowsDeleted, "Should delete 1 old entry (60 days old)")

	// Verify only 2 entries remain
	remainingHistory, err := userDB.GetHistory(0)
	require.NoError(t, err)
	assert.Len(t, remainingHistory, 2, "Should have 2 history entries after cleanup")

	// Verify the old entry was deleted (remaining entries should be recent and very recent)
	for _, entry := range remainingHistory {
		assert.NotEqual(t, "old-token", entry.TokenID, "Old entry should have been deleted")
	}

	// Run cleanup again - should delete nothing
	rowsDeleted, err = userDB.CleanupHistory(30)
	require.NoError(t, err)
	assert.Equal(t, int64(0), rowsDeleted, "Should delete 0 entries on second run")

	// Verify still 2 entries
	finalHistory, err := userDB.GetHistory(0)
	require.NoError(t, err)
	assert.Len(t, finalHistory, 2, "Should still have 2 history entries")
}

func TestUserDB_CleanupHistory_ZeroRetention_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Add old test entry
	oldEntry := database.HistoryEntry{
		Time:       time.Now().AddDate(0, 0, -90),
		Type:       "nfc",
		TokenID:    "test-token",
		TokenValue: "test-value",
		TokenData:  "test-data",
		Success:    true,
	}
	err := userDB.AddHistory(&oldEntry)
	require.NoError(t, err)

	// Run cleanup with 0 retention (unlimited) - should delete old entries
	rowsDeleted, err := userDB.CleanupHistory(0)
	require.NoError(t, err)

	// With 0 days retention, it should delete everything older than "now"
	// Since our entry is from the past, it should be deleted
	assert.Positive(t, rowsDeleted, "Should delete entry with 0 retention")
}

func TestInboxCRUD_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Test empty inbox
	messages, err := userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Empty(t, messages, "Inbox should be empty initially")

	// Test AddInboxMessage
	now := time.Now()
	msg1 := database.InboxMessage{
		Title:     "Test Notification",
		Body:      "This is the body",
		Severity:  1,
		CreatedAt: now,
	}
	inserted1, err := userDB.AddInboxMessage(&msg1)
	require.NoError(t, err, "Should be able to add inbox message")
	require.NotNil(t, inserted1)
	assert.Positive(t, inserted1.DBID, "Returned message should have DBID")
	assert.Equal(t, "Test Notification", inserted1.Title)
	assert.Equal(t, 1, inserted1.Severity)
	assert.False(t, inserted1.CreatedAt.IsZero(), "Returned message should have CreatedAt")

	msg2 := database.InboxMessage{
		Title:     "Second Notification",
		Body:      "",
		Severity:  2,
		CreatedAt: now.Add(time.Second), // Different timestamp for ordering test
	}
	inserted2, err := userDB.AddInboxMessage(&msg2)
	require.NoError(t, err, "Should be able to add second inbox message")
	require.NotNil(t, inserted2)

	// Test GetInboxMessages
	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 2, "Should have 2 inbox messages")

	// Messages should be ordered by CreatedAt DESC (newest first)
	assert.Equal(t, "Second Notification", messages[0].Title, "Newest message should be first")
	assert.Equal(t, "Test Notification", messages[1].Title, "Older message should be second")
	assert.Equal(t, "This is the body", messages[1].Body)
	assert.Empty(t, messages[0].Body, "Empty body should remain empty")

	// Verify DBID was assigned
	assert.Positive(t, messages[0].DBID, "Should have assigned a DBID")
	assert.Positive(t, messages[1].DBID, "Should have assigned a DBID")

	// Verify CreatedAt was set
	assert.False(t, messages[0].CreatedAt.IsZero(), "CreatedAt should be set")
	assert.False(t, messages[1].CreatedAt.IsZero(), "CreatedAt should be set")

	// Test DeleteInboxMessage
	err = userDB.DeleteInboxMessage(messages[1].DBID)
	require.NoError(t, err, "Should be able to delete inbox message")

	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 1, "Should have 1 inbox message after deletion")
	assert.Equal(t, "Second Notification", messages[0].Title)

	// Test DeleteInboxMessage on non-existent ID (should error)
	err = userDB.DeleteInboxMessage(99999)
	require.Error(t, err, "Deleting non-existent message should error")
	assert.Contains(t, err.Error(), "inbox message not found")

	// Test DeleteAllInboxMessages
	// Add another message first
	msg3 := database.InboxMessage{Title: "Third", CreatedAt: time.Now()}
	_, err = userDB.AddInboxMessage(&msg3)
	require.NoError(t, err)

	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 2, "Should have 2 messages before clear")

	rowsDeleted, err := userDB.DeleteAllInboxMessages()
	require.NoError(t, err, "Should be able to clear inbox")
	assert.Equal(t, int64(2), rowsDeleted, "Should report 2 rows deleted")

	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Empty(t, messages, "Inbox should be empty after clear")
}

func TestInbox_Limit_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Add more than 100 messages to test the LIMIT
	now := time.Now()
	for i := range 110 {
		msg := database.InboxMessage{
			Title:     "Message",
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}
		_, err := userDB.AddInboxMessage(&msg)
		require.NoError(t, err)
	}

	// GetInboxMessages should return at most 100
	messages, err := userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 100, "Should return at most 100 messages due to LIMIT")
}

func TestInbox_Prune_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Now()
	for i := range 5 {
		_, err := userDB.AddInboxMessage(&database.InboxMessage{
			Title:     "Stale",
			CreatedAt: now.Add(-100*24*time.Hour - time.Duration(i)*time.Minute),
		})
		require.NoError(t, err)
	}
	for i := range 12 {
		_, err := userDB.AddInboxMessage(&database.InboxMessage{
			Title:     fmt.Sprintf("Recent %02d", i),
			CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		})
		require.NoError(t, err)
	}
	// A categorized message refreshed today survives even though it was
	// first raised long ago.
	_, err := userDB.AddInboxMessage(&database.InboxMessage{
		Title: "Ongoing", Category: "ongoing", CreatedAt: now.Add(-200 * 24 * time.Hour),
	})
	require.NoError(t, err)
	_, err = userDB.AddInboxMessage(&database.InboxMessage{
		Title: "Ongoing", Category: "ongoing", CreatedAt: now,
	})
	require.NoError(t, err)

	// Raised before NTP set the clock: its age is unknown, so only the count
	// limit may remove it.
	_, err = userDB.AddInboxMessage(&database.InboxMessage{
		Title: "Before clock set", CreatedAt: time.Unix(3600, 0),
	})
	require.NoError(t, err)

	deleted, err := userDB.PruneInboxMessages(90*24*time.Hour, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(5), deleted, "only the stale messages are past the age limit")
	assert.ElementsMatch(t, append(recentTitles(12), "Ongoing", "Before clock set"), inboxTitles(t, userDB))

	deleted, err = userDB.PruneInboxMessages(90*24*time.Hour, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(4), deleted, "the cap removes the oldest, including the unknown-age message")
	assert.ElementsMatch(t, append(recentTitles(9), "Ongoing"), inboxTitles(t, userDB))

	deleted, err = userDB.PruneInboxMessages(90*24*time.Hour, 10)
	require.NoError(t, err)
	assert.Zero(t, deleted)
}

func recentTitles(n int) []string {
	titles := make([]string, 0, n)
	for i := range n {
		titles = append(titles, fmt.Sprintf("Recent %02d", i))
	}
	return titles
}

func inboxTitles(t *testing.T, userDB *UserDB) []string {
	t.Helper()
	messages, err := userDB.GetInboxMessages()
	require.NoError(t, err)
	titles := make([]string, 0, len(messages))
	for _, m := range messages {
		titles = append(titles, m.Title)
	}
	return titles
}

func TestInbox_CategoryUpsert_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Now()

	// Add a message with category
	msg1 := database.InboxMessage{
		Title:     "First Version",
		Body:      "Original body",
		Severity:  0,
		Category:  "update-check",
		ProfileID: 0,
		CreatedAt: now,
	}
	inserted1, err := userDB.AddInboxMessage(&msg1)
	require.NoError(t, err)
	originalDBID := inserted1.DBID

	// Add another message with same category - should update
	msg2 := database.InboxMessage{
		Title:     "Updated Version",
		Body:      "New body",
		Severity:  1,
		Category:  "update-check",
		ProfileID: 0,
		CreatedAt: now.Add(time.Second),
	}
	inserted2, err := userDB.AddInboxMessage(&msg2)
	require.NoError(t, err)

	// Should have same DBID (upsert updated existing)
	assert.Equal(t, originalDBID, inserted2.DBID, "UPSERT should return same DBID")

	// Verify only one message exists
	messages, err := userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 1, "Should have only 1 message after upsert")
	assert.Equal(t, "Updated Version", messages[0].Title)
	assert.Equal(t, "New body", messages[0].Body)
	assert.Equal(t, 1, messages[0].Severity)

	// Add message without category - should always create new
	msg3 := database.InboxMessage{
		Title:     "No Category",
		CreatedAt: now.Add(2 * time.Second),
	}
	_, err = userDB.AddInboxMessage(&msg3)
	require.NoError(t, err)

	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 2, "Should have 2 messages (1 with category, 1 without)")

	// Different profile with same category - should create separate
	msg4 := database.InboxMessage{
		Title:     "Profile Specific",
		Category:  "update-check",
		ProfileID: 1,
		CreatedAt: now.Add(3 * time.Second),
	}
	_, err = userDB.AddInboxMessage(&msg4)
	require.NoError(t, err)

	messages, err = userDB.GetInboxMessages()
	require.NoError(t, err)
	assert.Len(t, messages, 3, "Should have 3 messages (category is per-profile)")
}

func TestInbox_CategoryUpsertConcurrent_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	const writers = 32
	start := make(chan struct{})
	errs := make(chan error, writers)
	ids := make(chan int64, writers)
	var writersDone sync.WaitGroup
	writersDone.Add(writers)
	for i := range writers {
		go func() {
			defer writersDone.Done()
			<-start
			msg := database.InboxMessage{
				Title:     "Concurrent update",
				Body:      "writer",
				Category:  "concurrent-category",
				ProfileID: 7,
				CreatedAt: time.Now().Add(time.Duration(i) * time.Millisecond),
			}
			inserted, err := userDB.AddInboxMessage(&msg)
			if err != nil {
				errs <- err
				return
			}
			ids <- inserted.DBID
		}()
	}
	close(start)
	writersDone.Wait()
	close(errs)
	close(ids)

	for err := range errs {
		require.NoError(t, err)
	}
	var dbid int64
	for id := range ids {
		if dbid == 0 {
			dbid = id
		}
		assert.Equal(t, dbid, id)
	}
	assert.Positive(t, dbid)
	messages, err := userDB.GetInboxMessages()
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, dbid, messages[0].DBID)
}

func TestClientCRUD_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Empty list initially
	clients, err := userDB.ListClients()
	require.NoError(t, err)
	assert.Empty(t, clients, "Clients should be empty initially")

	count, err := userDB.CountClients()
	require.NoError(t, err)
	assert.Equal(t, 0, count, "Client count should be 0 initially")

	// Create two clients
	c1 := database.Client{
		ClientID:   "client-1",
		ClientName: "First App",
		AuthToken:  "token-1",
		PairingKey: []byte("key-1-key-1-key-1-key-1-key-1-12"),
		CreatedAt:  1700000000,
		LastSeenAt: 1700000000,
	}
	err = userDB.CreateClient(&c1)
	require.NoError(t, err, "Should be able to create first client")
	assert.Positive(t, c1.DBID, "Should have assigned a DBID")

	c2 := database.Client{
		ClientID:   "client-2",
		ClientName: "Second App",
		AuthToken:  "token-2",
		PairingKey: []byte("key-2-key-2-key-2-key-2-key-2-12"),
		CreatedAt:  1700001000,
		LastSeenAt: 1700001000,
	}
	err = userDB.CreateClient(&c2)
	require.NoError(t, err, "Should be able to create second client")

	// Count
	count, err = userDB.CountClients()
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// List — ordered by CreatedAt DESC, so c2 first
	clients, err = userDB.ListClients()
	require.NoError(t, err)
	require.Len(t, clients, 2)
	assert.Equal(t, "client-2", clients[0].ClientID)
	assert.Equal(t, "client-1", clients[1].ClientID)

	// Get by token
	got, err := userDB.GetClientByToken("token-1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "client-1", got.ClientID)
	assert.Equal(t, "First App", got.ClientName)
	assert.Equal(t, c1.PairingKey, got.PairingKey)

	// Get by missing token
	_, err = userDB.GetClientByToken("nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client not found")

	// Update last seen
	err = userDB.UpdateClientLastSeen("token-1", 1700009999)
	require.NoError(t, err)

	got, err = userDB.GetClientByToken("token-1")
	require.NoError(t, err)
	assert.Equal(t, int64(1700009999), got.LastSeenAt)

	// Delete one
	err = userDB.DeleteClient("client-1")
	require.NoError(t, err)

	count, err = userDB.CountClients()
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// Delete missing
	err = userDB.DeleteClient("nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client not found")

	// Unique constraints — duplicate ClientID rejected
	dupID := database.Client{
		ClientID:   "client-2",
		ClientName: "dup",
		AuthToken:  "token-3",
		PairingKey: []byte("key-3-key-3-key-3-key-3-key-3-12"),
		CreatedAt:  1700002000,
		LastSeenAt: 1700002000,
	}
	err = userDB.CreateClient(&dupID)
	require.Error(t, err, "Duplicate ClientID should be rejected")

	// Unique constraints — duplicate AuthToken rejected
	dupTok := database.Client{
		ClientID:   "client-3",
		ClientName: "dup",
		AuthToken:  "token-2",
		PairingKey: []byte("key-3-key-3-key-3-key-3-key-3-12"),
		CreatedAt:  1700002000,
		LastSeenAt: 1700002000,
	}
	err = userDB.CreateClient(&dupTok)
	require.Error(t, err, "Duplicate AuthToken should be rejected")
}

// TestClientAuthTokenColonCheckConstraint_Integration pins the SQL CHECK
// constraint that forbids `:` in AuthToken at the schema level. The Go-side
// check in sqlCreateClient is exercised by clients_test.go; this test
// bypasses the Go check via raw SQL so a regression that removed only the
// schema constraint would still be caught.
func TestClientAuthTokenColonCheckConstraint_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	// Bypass sqlCreateClient by inserting directly into the underlying
	// *sql.DB. The Clients table CHECK clause must reject the colon-bearing
	// token without any Go-level validation involved.
	pairingKey := []byte("key-x-key-x-key-x-key-x-key-x-ab")
	_, err := userDB.sql.Load().ExecContext(context.Background(), `
		INSERT INTO Clients (ClientID, ClientName, AuthToken, PairingKey, CreatedAt, LastSeenAt)
		VALUES (?, ?, ?, ?, ?, ?);
	`, "raw-id", "Raw App", "evil:token", pairingKey, int64(1700000000), int64(1700000000))
	require.Error(t, err, "SQL CHECK constraint must reject AuthToken containing ':'")
	assert.Contains(t, err.Error(), "CHECK",
		"the failure should originate from a CHECK constraint, not a different error path")
}

// TestSumMediaPlayTimeForDay_Integration verifies sqlSumMediaPlayTimeForDay against
// real SQLite data, covering cross-midnight pro-rating, active-session exclusion,
// pre-day exclusion, and multi-session summation.
func TestSumMediaPlayTimeForDay_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	dayStart := time.Date(2025, 6, 13, 0, 0, 0, 0, time.UTC)

	t.Run("no sessions returns zero", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
	})

	t.Run("session entirely within today uses PlayTime", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		startTime := time.Date(2025, 6, 13, 10, 0, 0, 0, time.UTC)
		endTime := time.Date(2025, 6, 13, 11, 0, 0, 0, time.UTC)

		dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-a",
			StartTime: startTime,
			CreatedAt: startTime,
			UpdatedAt: startTime,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid, endTime, 3600))

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(3600), total)
	})

	t.Run("cross-midnight session pro-rates to today only", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		// Started yesterday 23:00, ended today 00:30 — 5400s total, 1800s after midnight.
		startTime := time.Date(2025, 6, 12, 23, 0, 0, 0, time.UTC)
		endTime := time.Date(2025, 6, 13, 0, 30, 0, 0, time.UTC)

		dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-b",
			StartTime: startTime,
			CreatedAt: startTime,
			UpdatedAt: startTime,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid, endTime, 5400))

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		// SQL pro-rates: endTime - dayStart = 1800s (30 minutes after midnight)
		assert.Equal(t, int64(1800), total)
	})

	t.Run("cross-midnight session counts no more than its play time", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		// Started yesterday 23:50; the clock was moved a day forward mid-play,
		// so the wall-clock end is tomorrow 00:11 after 21 minutes of play.
		startTime := time.Date(2025, 6, 12, 23, 50, 0, 0, time.UTC)
		endTime := time.Date(2025, 6, 14, 0, 11, 0, 0, time.UTC)

		dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-jump",
			StartTime: startTime,
			CreatedAt: startTime,
			UpdatedAt: startTime,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid, endTime, 21*60))

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(21*60), total)
	})

	t.Run("session entirely before today is excluded", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		startTime := time.Date(2025, 6, 12, 8, 0, 0, 0, time.UTC)
		endTime := time.Date(2025, 6, 12, 9, 0, 0, 0, time.UTC)

		dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-c",
			StartTime: startTime,
			CreatedAt: startTime,
			UpdatedAt: startTime,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid, endTime, 3600))

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total) // WHERE EndTime > dayStart excludes yesterday-only sessions
	})

	t.Run("active session without EndTime is excluded", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		startTime := time.Date(2025, 6, 13, 12, 0, 0, 0, time.UTC)

		_, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-d",
			StartTime: startTime,
			CreatedAt: startTime,
			UpdatedAt: startTime,
			PlayTime:  600,
		})
		require.NoError(t, err)
		// No CloseMediaHistory call — EndTime remains NULL.

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
	})

	t.Run("multiple sessions sum correctly", func(t *testing.T) {
		t.Parallel()
		db, cleanup := setupTempUserDB(t)
		defer cleanup()

		// Session 1: today 10:00–11:00 (PlayTime = 3600)
		start1 := time.Date(2025, 6, 13, 10, 0, 0, 0, time.UTC)
		end1 := time.Date(2025, 6, 13, 11, 0, 0, 0, time.UTC)
		dbid1, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-e1",
			StartTime: start1,
			CreatedAt: start1,
			UpdatedAt: start1,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid1, end1, 3600))

		// Session 2: cross-midnight (yesterday 23:00 → today 00:30), 1800s today
		start2 := time.Date(2025, 6, 12, 23, 0, 0, 0, time.UTC)
		end2 := time.Date(2025, 6, 13, 0, 30, 0, 0, time.UTC)
		dbid2, err := db.AddMediaHistory(&database.MediaHistoryEntry{
			ID:        "test-uuid-e2",
			StartTime: start2,
			CreatedAt: start2,
			UpdatedAt: start2,
		})
		require.NoError(t, err)
		require.NoError(t, db.CloseMediaHistory(dbid2, end2, 5400))

		total, err := db.SumMediaPlayTimeForDay(dayStart)
		require.NoError(t, err)
		assert.Equal(t, int64(5400), total) // 3600 + 1800
	})
}

func TestUserDB_HistorySourceAndFailure_Integration(t *testing.T) {
	t.Parallel()
	userDB, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Unix(1765454400, 0)
	// A row as an older Core wrote it, naming only the columns it knew.
	_, err := userDB.sql.Load().ExecContext(context.Background(), `
		insert into History(ID, Time, Type, TokenID, TokenValue, TokenData, Success, CreatedAt)
		values ('legacy', ?, 'nfc', 'legacy-uid', '**launch.random:snes', '', 1, ?)
	`, now.Unix(), now.Unix())
	require.NoError(t, err)

	scanned := database.HistoryEntry{ //nolint:gosec // G101: token history fixture, not a credential
		ID:              "scanned",
		Time:            now.Add(time.Second),
		CreatedAt:       now.Add(time.Second),
		Type:            "nfc",
		TokenID:         "scanned-uid",
		TokenValue:      "@SNES/Missing Game",
		Source:          "Reader",
		ReaderID:        "pn532-1",
		FailureCategory: "media_not_found",
		FailureMessage:  "no matching game found",
	}
	require.NoError(t, userDB.AddHistory(&scanned))

	entries, err := userDB.GetHistory(0)
	require.NoError(t, err)
	require.Len(t, entries, 2)

	got := entries[0]
	assert.Equal(t, "scanned", got.ID)
	assert.False(t, got.Success)
	assert.Equal(t, "Reader", got.Source)
	assert.Equal(t, "pn532-1", got.ReaderID)
	assert.Equal(t, "media_not_found", got.FailureCategory)
	assert.Equal(t, "no matching game found", got.FailureMessage)

	legacy := entries[1]
	assert.Equal(t, "legacy", legacy.ID)
	assert.True(t, legacy.Success)
	assert.Empty(t, legacy.Source)
	assert.Empty(t, legacy.ReaderID)
	assert.Empty(t, legacy.FailureCategory)
	assert.Empty(t, legacy.FailureMessage)
}

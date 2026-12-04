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
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const transferTestPageSize = 4096

// transferCopyBytes makes a transfer copy and returns its content, removing
// the copy again.
func transferCopyBytes(t *testing.T, userDB *UserDB) []byte {
	t.Helper()
	portable, cleanup, err := userDB.BackupForTransfer(context.Background(), "test-transfer")
	require.NoError(t, err)
	defer func() { require.NoError(t, cleanup()) }()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_, statErr := os.Stat(portable.Path + suffix)
		require.ErrorIs(t, statErr, os.ErrNotExist, "transfer copy must not leave %s beside it", suffix)
	}
	data, err := os.ReadFile(portable.Path)
	require.NoError(t, err)
	return data
}

// openInsecureConn opens a second connection to the live database with
// secure_delete off, so deleted rows stay in the file's free space.
func openInsecureConn(t *testing.T, userDB *UserDB) *sql.DB {
	t.Helper()
	insecure, err := sql.Open("sqlite3",
		userDB.GetDBPath()+"?_journal_mode=WAL&_busy_timeout=5000&_secure_delete=off")
	require.NoError(t, err)
	t.Cleanup(func() { _ = insecure.Close() })
	return insecure
}

// checkpoint moves every WAL frame into the main database file, so the file
// on disk holds what the pages hold.
func checkpoint(t *testing.T, conn *sql.DB) {
	t.Helper()
	_, err := conn.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
}

// assertNoResidue fails when token appears anywhere in data, without
// printing data.
func assertNoResidue(t *testing.T, data []byte, token string) {
	t.Helper()
	assert.False(t, bytes.Contains(data, []byte(token)), "found %q", token)
}

func createTestClient(t *testing.T, userDB *UserDB, clientID, token string) {
	t.Helper()
	require.NoError(t, userDB.CreateClient(&database.Client{
		ClientID:   clientID,
		ClientName: "Paired",
		AuthToken:  token,
		PairingKey: []byte(strings.Repeat("k", 32)),
		Role:       "admin",
		CreatedAt:  time.Now().Unix(),
	}))
}

func TestUserDBTransferCopyIsPageForPage(t *testing.T) {
	t.Parallel()
	userDB, closeDB := setupTempUserDB(t)
	defer closeDB()
	addHistory := func(i int) {
		require.NoError(t, userDB.AddHistory(&database.HistoryEntry{
			Time:       time.Unix(int64(1_700_000_000+i), 0),
			Type:       "nfc",
			TokenID:    fmt.Sprintf("token-%06d", i),
			TokenValue: strings.Repeat("v", 120),
			TokenData:  fmt.Sprintf("data-%06d", i),
			Success:    true,
		}))
	}
	for i := range 600 {
		addHistory(i)
	}

	before := transferCopyBytes(t, userDB)
	addHistory(600)
	after := transferCopyBytes(t, userDB)

	// The copy is in the rollback journal mode: header bytes 18 and 19 are
	// 1 for a rollback journal and 2 for WAL.
	assert.Equal(t, []byte{1, 1}, after[18:20])
	require.Greater(t, len(before)/transferTestPageSize, 40)
	changed := 0
	for offset := 0; offset < min(len(before), len(after)); offset += transferTestPageSize {
		end := min(offset+transferTestPageSize, len(before), len(after))
		if !bytes.Equal(before[offset:end], after[offset:end]) {
			changed++
		}
	}
	changed += abs(len(after)-len(before)) / transferTestPageSize
	assert.LessOrEqual(t, changed, 8, "one new row must change only a few pages of the copy")
}

// A live file that is mostly free space is rebuilt compact, not copied page
// for page with all that space carried along.
func TestUserDBTransferCopyRebuildsMostlyFreeFile(t *testing.T) {
	t.Parallel()
	userDB, closeDB := setupTempUserDB(t)
	defer closeDB()
	insecure := openInsecureConn(t, userDB)
	ctx := context.Background()
	for _, stmt := range []string{
		"CREATE TABLE Junk (b BLOB)",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12) " +
			"INSERT INTO Junk SELECT randomblob(1048576) FROM n",
		"DROP TABLE Junk",
	} {
		_, err := insecure.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	checkpoint(t, insecure)
	live, err := os.Stat(userDB.GetDBPath())
	require.NoError(t, err)
	require.Greater(t, live.Size(), int64(pageCopyMaxFreeBytes), "the fixture must leave its free pages in the file")

	require.ErrorIs(t, userDB.buildPageCopy(ctx, filepath.Join(t.TempDir(), "user.db")), errPageCopyMostlyFree)
	copied := transferCopyBytes(t, userDB)
	assert.Less(t, len(copied), 1<<20, "the rebuild drops the free space")
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestUserDBTransferCopyNeverCarriesDeletedRows(t *testing.T) {
	t.Parallel()
	userDB, closeDB := setupTempUserDB(t)
	defer closeDB()
	insecure := openInsecureConn(t, userDB)

	// Enough clients to span several pages, so deleting them frees whole
	// pages to the free list, where clearing the table in the copy does not
	// reach them.
	const oldToken = "deleted-client-token-"
	for i := range 80 {
		createTestClient(t, userDB, fmt.Sprintf("old-client-%03d", i),
			fmt.Sprintf("%s%03d-%s", oldToken, i, strings.Repeat("x", 100)))
	}
	// Deleted history rows leave their bytes inside pages that stay in use.
	const oldHistory = "deleted-history-value-"
	for i := range 200 {
		require.NoError(t, userDB.AddHistory(&database.HistoryEntry{
			Time:       time.Unix(int64(1_700_000_000+i), 0),
			Type:       "nfc",
			TokenID:    fmt.Sprintf("token-%06d", i),
			TokenValue: fmt.Sprintf("%s%03d-%s", oldHistory, i, strings.Repeat("h", 60)),
			TokenData:  "data",
			Success:    true,
		}))
	}
	_, err := insecure.ExecContext(context.Background(), "DELETE FROM Clients")
	require.NoError(t, err)
	_, err = insecure.ExecContext(context.Background(),
		"DELETE FROM History WHERE rowid % 3 = 0")
	require.NoError(t, err)
	checkpoint(t, insecure)
	liveBytes, err := os.ReadFile(userDB.GetDBPath())
	require.NoError(t, err)
	require.True(t, bytes.Contains(liveBytes, []byte(oldToken)), "deleted clients must be left in free space")
	// Row 3 (fixture index 2) was deleted.
	require.True(t, bytes.Contains(liveBytes, []byte(fmt.Sprintf("%s%03d-", oldHistory, 2))),
		"deleted history must be left in free space")

	// A paired client still present is removed from the copy without a trace.
	const pairedToken = "still-paired-when-copied-0123456789"
	createTestClient(t, userDB, "paired-client", pairedToken)

	copied := transferCopyBytes(t, userDB)

	assertNoResidue(t, copied, oldToken)
	assertNoResidue(t, copied, pairedToken)
	// The live history rows are all still in the copy; only deleted ones go.
	for i := range 200 {
		value := fmt.Sprintf("%s%03d-", oldHistory, i)
		assert.Equal(t, (i+1)%3 != 0, bytes.Contains(copied, []byte(value)), "history row %d", i)
	}
}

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scrubFixture builds a closed rollback-journal database at a temp path with
// small, overflowing and indexed rows, then deletes some of each with
// secure_delete off so their bytes stay in the file.
func scrubFixture(t testing.TB, pragmas ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scrub.db")
	conn, err := sql.Open("sqlite3", path+"?_journal_mode=DELETE&_secure_delete=off")
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	ctx := context.Background()
	for _, pragma := range pragmas {
		_, err = conn.ExecContext(ctx, pragma)
		require.NoError(t, err)
	}
	for _, stmt := range []string{
		"CREATE TABLE small (id INTEGER PRIMARY KEY, v TEXT)",
		"CREATE TABLE big (id INTEGER PRIMARY KEY, v TEXT)",
		"CREATE INDEX big_v ON big (v)",
		"CREATE TABLE keyed (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID",
	} {
		_, err = conn.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	for i := range 300 {
		_, err = conn.ExecContext(ctx, "INSERT INTO small (v) VALUES (?)",
			fmt.Sprintf("small-%03d-%s", i, strings.Repeat("s", 50)))
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "INSERT INTO keyed (k, v) VALUES (?, ?)",
			fmt.Sprintf("keyed-%03d", i), strings.Repeat("k", 40))
		require.NoError(t, err)
	}
	for i := range 20 {
		// Past the local payload limit of both the table and its index.
		_, err = conn.ExecContext(ctx, "INSERT INTO big (v) VALUES (?)",
			fmt.Sprintf("big-%03d-%s", i, strings.Repeat("b", 9000)))
		require.NoError(t, err)
	}
	for _, stmt := range []string{
		"DELETE FROM small WHERE id % 2 = 0",
		"DELETE FROM big WHERE id % 2 = 0",
		"DELETE FROM keyed WHERE k >= 'keyed-150'",
	} {
		_, err = conn.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	return path
}

func scrubFixtureRoots(t testing.TB, path string) []uint32 {
	t.Helper()
	roots, err := withTransferDB(context.Background(), path, func(db *sql.DB) ([]uint32, error) {
		return schemaRoots(context.Background(), db)
	})
	require.NoError(t, err)
	return roots
}

func integrityCheck(t *testing.T, path string) string {
	t.Helper()
	var result string
	_, err := withTransferDB(context.Background(), path, func(db *sql.DB) ([]uint32, error) {
		return nil, db.QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&result)
	})
	require.NoError(t, err)
	return result
}

func TestScrubFreeSpaceRemovesDeletedRowsOnly(t *testing.T) {
	t.Parallel()
	path := scrubFixture(t)
	before, err := os.ReadFile(path) //nolint:gosec // test temp path
	require.NoError(t, err)
	require.True(t, bytes.Contains(before, []byte("small-000-")), "fixture must leave deleted rows in the file")
	require.True(t, bytes.Contains(before, []byte("big-001-")), "fixture must leave deleted rows in the file")

	require.NoError(t, scrubFreeSpace(context.Background(), path, scrubFixtureRoots(t, path)))

	assert.Equal(t, "ok", integrityCheck(t, path))
	after, err := os.ReadFile(path) //nolint:gosec // test temp path
	require.NoError(t, err)
	assert.Len(t, after, len(before), "the scrub must not move or resize pages")
	for i := range 300 {
		assert.Equal(t, i%2 == 0, bytes.Contains(after, []byte(fmt.Sprintf("small-%03d-", i))), "small row %d", i+1)
		assert.Equal(t, i < 150, bytes.Contains(after, []byte(fmt.Sprintf("keyed-%03d", i))), "keyed row %d", i)
	}
	// Deleted overflow rows sit in pages freed to the free list.
	for i := range 20 {
		assert.Equal(t, i%2 == 0, bytes.Contains(after, []byte(fmt.Sprintf("big-%03d-", i))), "big row %d", i+1)
	}

	// An unchanged file scrubs to the same bytes.
	require.NoError(t, scrubFreeSpace(context.Background(), path, scrubFixtureRoots(t, path)))
	again, err := os.ReadFile(path) //nolint:gosec // test temp path
	require.NoError(t, err)
	assert.Equal(t, after, again)
}

func TestScrubFreeSpaceRefusesUnsupportedFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		wantIs error
		build  func(t *testing.T) (string, []uint32)
		name   string
	}{
		{
			name: "auto-vacuum",
			build: func(t *testing.T) (string, []uint32) {
				path := scrubFixture(t, "PRAGMA auto_vacuum=FULL")
				return path, scrubFixtureRoots(t, path)
			},
			wantIs: errScrubUnsupported,
		},
		{
			name: "size differs from header",
			build: func(t *testing.T) (string, []uint32) {
				path := scrubFixture(t)
				roots := scrubFixtureRoots(t, path)
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec // test temp path
				require.NoError(t, err)
				_, err = f.Write(make([]byte, 4096))
				require.NoError(t, err)
				require.NoError(t, f.Close())
				return path, roots
			},
			wantIs: errScrubUnsupported,
		},
		{
			name: "missing root leaves pages unreached",
			build: func(t *testing.T) (string, []uint32) {
				path := scrubFixture(t)
				roots := scrubFixtureRoots(t, path)
				return path, roots[1:]
			},
			wantIs: errScrubUnsupported,
		},
		{
			name: "root listed twice",
			build: func(t *testing.T) (string, []uint32) {
				path := scrubFixture(t)
				roots := scrubFixtureRoots(t, path)
				return path, append(roots, roots[0])
			},
			wantIs: errScrubUnsupported,
		},
		{
			name: "bad page type",
			build: func(t *testing.T) (string, []uint32) {
				path := scrubFixture(t)
				roots := scrubFixtureRoots(t, path)
				f, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // test temp path
				require.NoError(t, err)
				_, err = f.WriteAt([]byte{0x07}, int64(roots[0]-1)*4096)
				require.NoError(t, err)
				require.NoError(t, f.Close())
				return path, roots
			},
			wantIs: errScrubUnsupported,
		},
		{
			name: "not SQLite",
			build: func(t *testing.T) (string, []uint32) {
				path := filepath.Join(t.TempDir(), "junk.db")
				require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("junk"), 1024), 0o600))
				return path, nil
			},
			wantIs: errScrubUnsupported,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path, roots := tt.build(t)
			require.ErrorIs(t, scrubFreeSpace(context.Background(), path, roots), tt.wantIs)
		})
	}
}

func TestReadSQLiteVarint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in    []byte
		value uint64
		n     int
	}{
		{in: []byte{0x00}, value: 0, n: 1},
		{in: []byte{0x7f}, value: 127, n: 1},
		{in: []byte{0x81, 0x00}, value: 128, n: 2},
		{in: []byte{0x81, 0x80}, n: 0},
		{in: append(bytes.Repeat([]byte{0xff}, 8), 0xff), value: ^uint64(0), n: 9},
		{in: bytes.Repeat([]byte{0xff}, 8), n: 0},
		{in: nil, n: 0},
	}
	for _, tt := range tests {
		value, n := readSQLiteVarint(tt.in)
		assert.Equal(t, tt.n, n, "%x", tt.in)
		assert.Equal(t, tt.value, value, "%x", tt.in)
	}
}

// A live database the scrub cannot handle still gets a clean transfer copy,
// rebuilt the old way.
func TestUserDBTransferCopyFallsBackToRebuild(t *testing.T) {
	t.Parallel()
	userDB, closeDB := setupTempUserDB(t)
	defer closeDB()
	live := userDB.sql.Load()
	ctx := context.Background()
	_, err := live.ExecContext(ctx, "PRAGMA auto_vacuum=FULL")
	require.NoError(t, err)
	_, err = live.ExecContext(ctx, "VACUUM")
	require.NoError(t, err)
	var autoVacuum int
	require.NoError(t, live.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVacuum))
	require.Equal(t, 1, autoVacuum)

	const pairedToken = "still-paired-in-fallback-0123456789"
	createTestClient(t, userDB, "paired-client", pairedToken)

	// The page copy refuses this layout, so the copy below is the rebuild.
	require.ErrorIs(t, userDB.buildPageCopy(ctx, filepath.Join(t.TempDir(), "user.db")), errScrubUnsupported)

	copied := transferCopyBytes(t, userDB)

	assertNoResidue(t, copied, pairedToken)
}

func TestScrubFreeSpaceStopsWhenCanceled(t *testing.T) {
	t.Parallel()
	path := scrubFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, scrubFreeSpace(ctx, path, scrubFixtureRoots(t, path)), context.Canceled)
}

// The live user database takes the page-copy path, not the rebuild.
func TestUserDBBuildPageCopySucceeds(t *testing.T) {
	t.Parallel()
	userDB, closeDB := setupTempUserDB(t)
	defer closeDB()
	createTestClient(t, userDB, "paired-client", "paired-token-for-page-copy")

	path := filepath.Join(t.TempDir(), "user.db")
	require.NoError(t, userDB.buildPageCopy(context.Background(), path))
	assert.Equal(t, "ok", integrityCheck(t, path))
}

// A damaged file must make the scrub fail, never panic: the live database
// it copies can be corrupt.
func FuzzScrubFreeSpace(f *testing.F) {
	fixture := scrubFixture(f)
	roots := scrubFixtureRoots(f, fixture)
	pristine, err := os.ReadFile(fixture) //nolint:gosec // test temp path
	require.NoError(f, err)
	f.Add(uint32(100), []byte{0x07})
	f.Add(uint32(4096+3), []byte{0xff, 0xff})
	f.Add(uint32(32), []byte{0, 0, 0, 9})
	f.Add(uint32(4096*2+8), []byte{0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, offset uint32, patch []byte) {
		dir := t.TempDir()
		path := filepath.Join(dir, "scrub.db")
		data := bytes.Clone(pristine)
		start := int(offset % uint32(len(data))) //nolint:gosec // fixture is small
		copy(data[start:], patch)
		require.NoError(t, os.WriteFile(path, data, 0o600)) //nolint:gosec // test temp path
		_ = scrubFreeSpace(context.Background(), path, roots)
	})
}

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

package database

import (
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/migrations/*.sql
var testMigrationFiles embed.FS

func TestLatestEmbeddedVersion(t *testing.T) {
	t.Parallel()

	version, err := latestEmbeddedVersion(testMigrationFiles, "testdata/migrations")
	require.NoError(t, err)
	assert.Equal(t, int64(20250702000000), version)
}

func TestLatestEmbeddedVersion_InvalidDir(t *testing.T) {
	t.Parallel()

	_, err := latestEmbeddedVersion(embed.FS{}, "nonexistent")
	assert.Error(t, err)
}

func TestCheckSchemaVersion_FreshDB(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	// Fresh DB with no goose table — should pass.
	require.NoError(t, goose.SetDialect("sqlite"))
	err = CheckSchemaVersion(db, testMigrationFiles, "testdata/migrations")
	require.NoError(t, err)
}

func TestCheckSchemaVersion_CurrentVersion(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	// Apply all test migrations so DB is at the latest version.
	require.NoError(t, MigrateUp(db, testMigrationFiles, "testdata/migrations", ""))

	// Version matches — should pass.
	require.NoError(t, goose.SetDialect("sqlite"))
	err = CheckSchemaVersion(db, testMigrationFiles, "testdata/migrations")
	require.NoError(t, err)
}

func TestCheckSchemaVersion_SchemaAhead(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	// Apply migrations then manually bump the version beyond what we know.
	require.NoError(t, MigrateUp(db, testMigrationFiles, "testdata/migrations", ""))

	require.NoError(t, goose.SetDialect("sqlite"))
	// Insert a fake future migration record.
	_, err = db.ExecContext(t.Context(),
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (99990101000000, 1)",
	)
	require.NoError(t, err)

	err = CheckSchemaVersion(db, testMigrationFiles, "testdata/migrations")
	require.ErrorIs(t, err, ErrSchemaAhead)
	assert.Contains(t, err.Error(), "99990101000000")
	assert.Contains(t, err.Error(), "20250702000000")
}

const (
	testMigrationDir     = "testdata/migrations"
	testFirstMigration   = int64(20250605000000)
	testNewestMigration  = int64(20250702000000)
	testFutureMigration  = int64(99990101000000)
	gooseVersionTableSQL = "goose_db_version"
)

// openTestDB opens an on-disk SQLite database the test cleanup closes.
func openTestDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// gooseVersionRows returns goose's version table as version:is_applied
// pairs in insert order, or nil when the table does not exist.
func gooseVersionRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", gooseVersionTableSQL).Scan(&n))
	if n == 0 {
		return nil
	}
	rows, err := db.QueryContext(t.Context(),
		"SELECT version_id, is_applied FROM "+gooseVersionTableSQL+" ORDER BY id")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var version int64
		var applied bool
		require.NoError(t, rows.Scan(&version, &applied))
		out = append(out, fmt.Sprintf("%d:%t", version, applied))
	}
	require.NoError(t, rows.Err())
	return out
}

// testTableHasEmail reports whether the newest fixture migration's column
// exists, which is how the tests see that goose applied it.
func testTableHasEmail(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM pragma_table_info('TestTable') WHERE name='Email'").Scan(&n))
	return n == 1
}

func TestGooseTableNameIsTheDefault(t *testing.T) {
	t.Parallel()
	// The tests read the version table by name; the fast path asks goose.
	assert.Equal(t, gooseVersionTableSQL, goose.TableName())
}

// An up-to-date database must skip goose, which is the point of the check:
// goose's metadata queries cost tens of milliseconds per database on a MiSTer.
func TestMigrateUp_UpToDateSkipsGoose(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))
	before := gooseVersionRows(t, db)

	assert.True(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))

	// Running goose takes the migration lock. Holding it here means a
	// MigrateUp that reached goose would block until the test times out;
	// one that skips goose returns at once.
	migrationMutex.Lock()
	done := make(chan error, 1)
	go func() { done <- MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath) }()
	select {
	case err := <-done:
		migrationMutex.Unlock()
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		migrationMutex.Unlock()
		require.NoError(t, <-done)
		t.Fatal("MigrateUp ran goose on an up-to-date database")
	}
	assert.Equal(t, before, gooseVersionRows(t, db), "an up-to-date start must not write")
}

func TestMigrateUp_FreshDatabaseRunsEveryMigration(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))

	assert.True(t, testTableHasEmail(t, db))
	assert.Equal(t, []string{
		"0:true",
		fmt.Sprintf("%d:true", testFirstMigration),
		fmt.Sprintf("%d:true", testNewestMigration),
	}, gooseVersionRows(t, db))
}

// A database one migration behind, such as after an update or a restored
// backup from an older build, runs the missing newest migration.
func TestMigrateUp_MissingNewestMigrationRunsIt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))
	require.NoError(t, MigrateDownTo(db, testMigrationFiles, testMigrationDir, testFirstMigration))
	require.False(t, testTableHasEmail(t, db))

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))

	assert.True(t, testTableHasEmail(t, db))
	assert.True(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
}

// A restored backup is a different file at whatever version it was taken
// at. Reopened, it is judged by its own version table alone.
func TestMigrateUp_RestoredOlderBackupMigrates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	backupPath := filepath.Join(dir, "backup.db")

	backup := openTestDB(t, backupPath)
	require.NoError(t, MigrateUp(backup, testMigrationFiles, testMigrationDir, backupPath))
	require.NoError(t, MigrateDownTo(backup, testMigrationFiles, testMigrationDir, testFirstMigration))
	require.NoError(t, backup.Close())

	live := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(live, testMigrationFiles, testMigrationDir, dbPath))
	require.NoError(t, live.Close())

	// Restore: the backup replaces the live file.
	data, err := os.ReadFile(backupPath) //nolint:gosec // path is from t.TempDir
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dbPath, data, 0o600)) //nolint:gosec // path is from t.TempDir

	restored := openTestDB(t, dbPath)
	require.False(t, testTableHasEmail(t, restored))
	require.NoError(t, MigrateUp(restored, testMigrationFiles, testMigrationDir, dbPath))
	assert.True(t, testTableHasEmail(t, restored))
	assert.True(t, migrationsUpToDate(restored, testMigrationFiles, testMigrationDir))
}

// A migration missing below the newest applied one is what an out-of-order
// merge leaves. The fast path must not hide it: goose reports it, exactly as
// it did before the fast path existed.
func TestMigrateUp_MissingOlderMigrationFallsThroughToGoose(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))
	_, err := db.ExecContext(t.Context(),
		"DELETE FROM "+gooseVersionTableSQL+" WHERE version_id = ?", testFirstMigration)
	require.NoError(t, err)

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
	err = MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing migrations before current version")
}

// A database written by a newer build records a version this binary does not
// ship. It must still be refused with ErrSchemaAhead.
func TestMigrateUp_NewerDatabaseOnOlderBinaryIsRefused(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))
	_, err := db.ExecContext(t.Context(),
		"INSERT INTO "+gooseVersionTableSQL+" (version_id, is_applied) VALUES (?, 1)", testFutureMigration)
	require.NoError(t, err)

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
	err = MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath)
	require.ErrorIs(t, err, ErrSchemaAhead)
}

// Older goose versions recorded a rollback as a row with is_applied unset
// instead of deleting the row. Any such record sends the start to goose.
func TestMigrationsUpToDate_RolledBackRecordFallsThrough(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))
	_, err := db.ExecContext(t.Context(),
		"INSERT INTO "+gooseVersionTableSQL+" (version_id, is_applied) VALUES (?, 0)", testNewestMigration)
	require.NoError(t, err)

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
}

func TestMigrationsUpToDate_UnreadableTableFallsThrough(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	_, err := db.ExecContext(t.Context(),
		"CREATE TABLE "+gooseVersionTableSQL+" (id INTEGER PRIMARY KEY, version_id TEXT, is_applied TEXT)")
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(),
		"INSERT INTO "+gooseVersionTableSQL+" (version_id, is_applied) VALUES ('x', 'maybe')")
	require.NoError(t, err)

	assert.False(t, migrationsUpToDate(db, testMigrationFiles, testMigrationDir))
}

func TestMigrationsUpToDate_NoEmbeddedMigrationsFallsThrough(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db := openTestDB(t, dbPath)
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, dbPath))

	assert.False(t, migrationsUpToDate(db, embed.FS{}, testMigrationDir))
	assert.False(t, migrationsUpToDate(db, testMigrationFiles, "nonexistent"))
}

func TestMigrateUp_InMemoryDatabase(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, ""))
	assert.True(t, testTableHasEmail(t, db))
	require.NoError(t, MigrateUp(db, testMigrationFiles, testMigrationDir, ""))
}

// A sidecar left by an older build is never trusted and is removed.
func TestRemoveLegacySchemaVersionSidecar(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sidecar := filepath.Join(dir, "cache", "test.db.schema_version.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sidecar), 0o750))
	require.NoError(t, os.WriteFile(sidecar,
		[]byte(`{"schemaVersion":20250702000000,"dbMtimeUnixNs":1,"dbSizeBytes":1}`), 0o600))

	RemoveLegacySchemaVersionSidecar(sidecar)
	_, err := os.Stat(sidecar)
	require.ErrorIs(t, err, os.ErrNotExist)

	// Absent and empty paths are fine.
	RemoveLegacySchemaVersionSidecar(sidecar)
	RemoveLegacySchemaVersionSidecar("")
}

// The reporter is what lets startup say a database is being upgraded while
// that is actually happening. Saying it unconditionally told every ordinary
// start, which opens its databases in about a second, to expect minutes.
func TestReportMigrations_OnlyFiresWhenThereIsWorkToDo(t *testing.T) {
	var gotLabel string
	var gotPending int
	var calls int
	restore := SetMigrationReporter(func(dbLabel string, pending int) {
		calls++
		gotLabel, gotPending = dbLabel, pending
	})

	reportMigrations("/data/zaparoo/media.db", 0)
	assert.Zero(t, calls, "a database with nothing pending must say nothing")

	reportMigrations("/data/zaparoo/media.db", 3)
	assert.Equal(t, 1, calls)
	assert.Equal(t, "media.db", gotLabel, "the label names the database, not its whole path")
	assert.Equal(t, 3, gotPending)

	restore()
	reportMigrations("/data/zaparoo/media.db", 3)
	assert.Equal(t, 1, calls, "a restored reporter must not keep receiving reports")
}

// Startup installs a reporter for the length of one startup. Nothing may be
// left behind for the next one, which would report into a server that has
// moved on.
func TestSetMigrationReporter_RestoresWhatItReplaced(t *testing.T) {
	var outer int
	restoreOuter := SetMigrationReporter(func(string, int) { outer++ })
	defer restoreOuter()

	var inner int
	restoreInner := SetMigrationReporter(func(string, int) { inner++ })
	reportMigrations("/data/zaparoo/user.db", 1)
	assert.Equal(t, 1, inner)
	assert.Zero(t, outer)

	restoreInner()
	reportMigrations("/data/zaparoo/user.db", 1)
	assert.Equal(t, 1, outer, "the replaced reporter comes back")
	assert.Equal(t, 1, inner)
}

// The unit tests above drive reportMigrations directly, which would keep
// passing if MigrateUp stopped calling it — and MigrateUp only reaches it when
// migrations are genuinely pending, the one path the startup page exists for.
// This runs the real thing.
func TestMigrateUp_ReportsPendingWorkBeforeApplyingIt(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "media.db")
	db, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	type report struct {
		label   string
		pending int
	}
	var reports []report
	restore := SetMigrationReporter(func(dbLabel string, pending int) {
		reports = append(reports, report{dbLabel, pending})
	})
	defer restore()

	require.NoError(t, MigrateUp(db, testMigrationFiles, "testdata/migrations", dbPath))
	require.Len(t, reports, 1, "a fresh database has its whole chain to apply and must say so")
	assert.Equal(t, "media.db", reports[0].label)
	assert.Equal(t, 2, reports[0].pending, "both fixture migrations are pending on a fresh database")

	// Migrating an already-current database must stay silent: this is what
	// every ordinary start does, and it is what used to claim minutes.
	reports = nil
	require.NoError(t, MigrateUp(db, testMigrationFiles, "testdata/migrations", dbPath))
	assert.Empty(t, reports, "a database with nothing to apply must report nothing")
}

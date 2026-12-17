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
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/pressly/goose/v3"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var migrationMutex syncutil.Mutex

// gooseZerologAdapter implements goose.Logger interface to redirect
// goose output to zerolog instead of stdout
type gooseZerologAdapter struct{}

func (*gooseZerologAdapter) Printf(format string, v ...any) {
	log.Info().Msgf(format, v...)
}

func (*gooseZerologAdapter) Fatalf(format string, v ...any) {
	log.Fatal().Msgf(format, v...)
}

// MigrateUp provides thread-safe database migration using goose.
// It locks access to goose's global state to prevent race conditions
// between multiple databases setting their migration filesystems.
//
// When goose's version table already records exactly the embedded
// migrations as applied, goose has nothing to do and is skipped: on a MiSTer
// its metadata queries cost tens of milliseconds per database on every start.
// Any other state, including a table that cannot be read, takes the full
// goose path. dbPath only labels the database in logs and reports.
func MigrateUp(db *sql.DB, migrationFiles embed.FS, migrationDir, dbPath string) error {
	checkStart := time.Now()
	if migrationsUpToDate(db, migrationFiles, migrationDir) {
		log.Debug().Str("db", databaseLabel(dbPath)).
			Int64("duration_ms", time.Since(checkStart).Milliseconds()).
			Msg("database schema is current, skipping goose")
		return nil
	}

	log.Debug().Msg("waiting for migration mutex")
	migrationMutex.Lock()
	log.Debug().Msg("migration mutex acquired")
	defer func() {
		migrationMutex.Unlock()
		log.Debug().Msg("migration mutex released")
	}()

	log.Debug().Msg("setting up goose logger")
	// Set custom logger to redirect goose output to zerolog
	goose.SetLogger(&gooseZerologAdapter{})

	log.Debug().Msg("setting goose base filesystem")
	goose.SetBaseFS(migrationFiles)

	log.Debug().Msg("setting goose dialect to sqlite")
	dialectStart := time.Now()
	if err := goose.SetDialect("sqlite"); err != nil {
		return fmt.Errorf("error setting goose dialect: %w", err)
	}
	log.Debug().Int64("duration_ms", time.Since(dialectStart).Milliseconds()).
		Msg("goose dialect set")

	// Check if the database schema is ahead of this binary. This happens
	// when switching from a newer binary (e.g. beta) to an older one.
	checkStart = time.Now()
	if err := CheckSchemaVersion(db, migrationFiles, migrationDir); err != nil {
		return err
	}
	log.Debug().Int64("duration_ms", time.Since(checkStart).Milliseconds()).
		Msg("schema version checked")

	log.Debug().Str("migration_dir", migrationDir).Msg("running goose up migrations")
	pending := logPendingMigrations(db, migrationDir, dbPath)
	reportMigrations(dbPath, len(pending))
	upStart := time.Now()
	if err := goose.Up(db, migrationDir); err != nil {
		return fmt.Errorf("error running migrations up: %w", err)
	}
	if len(pending) > 0 {
		log.Info().
			Str("db", databaseLabel(dbPath)).
			Int("count", len(pending)).
			Dur("duration", time.Since(upStart)).
			Msg("database migrations applied")
	}
	log.Debug().Int64("duration_ms", time.Since(upStart).Milliseconds()).
		Msg("goose up migrations finished")

	return nil
}

// MigrateDownTo rolls a database back to the given schema version, running
// every later migration's Down step in reverse order. It holds the same lock
// as MigrateUp because goose keeps its filesystem and dialect in global state.
// It exists for tests that exercise an upgrade from an older schema; a bare
// single-step Down would revert whichever migration happens to be newest and
// stop testing the one intended once another migration lands.
func MigrateDownTo(db *sql.DB, migrationFiles embed.FS, migrationDir string, version int64) error {
	migrationMutex.Lock()
	defer migrationMutex.Unlock()

	goose.SetLogger(&gooseZerologAdapter{})
	goose.SetBaseFS(migrationFiles)
	if err := goose.SetDialect("sqlite"); err != nil {
		return fmt.Errorf("error setting goose dialect: %w", err)
	}
	if err := goose.DownTo(db, migrationDir, version); err != nil {
		return fmt.Errorf("error running migrations down to %d: %w", version, err)
	}
	return nil
}

// ErrSchemaAhead is returned when the database schema version is newer than
// the binary supports. This happens when switching from a newer binary
// (e.g. beta) to an older one (e.g. stable).
var ErrSchemaAhead = errors.New("database schema is newer than this binary supports")

// StartupFailureLevel is the level to log a failed start at. ErrSchemaAhead
// is Warn: it follows a user installing an older build, startup explains the
// refusal to them, and no fix in this binary could change the outcome.
func StartupFailureLevel(err error) zerolog.Level {
	if errors.Is(err, ErrSchemaAhead) {
		return zerolog.WarnLevel
	}
	return zerolog.ErrorLevel
}

// CheckSchemaVersion compares the database's migration version against the
// latest migration embedded in the current binary. Returns ErrSchemaAhead
// if the database is ahead, preventing the older binary from running against
// an incompatible schema.
func CheckSchemaVersion(db *sql.DB, migrationFiles embed.FS, migrationDir string) error {
	getVersionStart := time.Now()
	dbVersion, err := goose.GetDBVersion(db)
	if err != nil {
		log.Warn().Err(err).
			Int64("duration_ms", time.Since(getVersionStart).Milliseconds()).
			Msg("goose.GetDBVersion failed")
		return fmt.Errorf("checking database schema version: %w", err)
	}
	log.Debug().Int64("duration_ms", time.Since(getVersionStart).Milliseconds()).
		Int64("db_version", dbVersion).
		Msg("goose.GetDBVersion finished")
	if dbVersion == 0 {
		return nil
	}

	latestStart := time.Now()
	latest, err := latestEmbeddedVersion(migrationFiles, migrationDir)
	if err != nil {
		log.Warn().Err(err).
			Int64("duration_ms", time.Since(latestStart).Milliseconds()).
			Msg("latestEmbeddedVersion failed")
		return fmt.Errorf("reading embedded migrations: %w", err)
	}
	log.Debug().Int64("duration_ms", time.Since(latestStart).Milliseconds()).
		Int64("latest", latest).
		Msg("latestEmbeddedVersion finished")

	if dbVersion > latest {
		return fmt.Errorf(
			"%w: database is at version %d but this binary only supports up to %d, "+
				"update to a newer version or reinstall the previous version",
			ErrSchemaAhead, dbVersion, latest,
		)
	}

	return nil
}

// databaseLabel names a database in logs by its file name, so a line says
// which of the two is being worked on without the caller passing a label down.
// MigrationReporter is told that a database is about to have migrations
// applied, and how many. It is called before the work starts, on the goroutine
// running it.
type MigrationReporter func(dbLabel string, pending int)

var migrationReporter atomic.Pointer[MigrationReporter]

// SetMigrationReporter installs fn for the duration of a startup and returns a
// function that removes it again. It exists so startup can say that a database
// is being upgraded while that is actually happening, without threading a
// parameter through the two databases' MigrateUp interface methods and every
// mock that implements them.
//
// The returned restore function must be called — a reporter that outlives the
// startup it belongs to would report into a server that has moved on.
func SetMigrationReporter(fn MigrationReporter) (restore func()) {
	previous := migrationReporter.Swap(&fn)
	return func() {
		if previous == nil {
			migrationReporter.Store(nil)
			return
		}
		migrationReporter.Store(previous)
	}
}

// reportMigrations tells the installed reporter, if any, what is about to run.
func reportMigrations(dbPath string, pending int) {
	if pending <= 0 {
		return
	}
	if fn := migrationReporter.Load(); fn != nil && *fn != nil {
		(*fn)(databaseLabel(dbPath), pending)
	}
}

func databaseLabel(dbPath string) string {
	if dbPath == "" {
		return "unknown"
	}
	return filepath.Base(dbPath)
}

// logPendingMigrations names the work at Info before it starts, and returns
// what it named.
//
// Everything else in this file logs at Debug, which is off by default, and
// goose's own line only arrives once the work is finished. That left a
// migration on a large library looking exactly like a hang: on a MiSTer with
// 229k items the service was unavailable for over two minutes with nothing
// between "opening databases" and the completion line. The point of naming
// them first is that the log says what is being waited on while the wait is
// happening.
func logPendingMigrations(db *sql.DB, migrationDir, dbPath string) []string {
	dbVersion, err := goose.GetDBVersion(db)
	if err != nil {
		log.Debug().Err(err).Msg("could not read schema version to list pending migrations")
		return nil
	}

	pending, err := goose.CollectMigrations(migrationDir, dbVersion, math.MaxInt64)
	if err != nil {
		// A fresh database has no migrations applied and goose reports that as
		// an error rather than an empty set, so this is not worth a warning.
		log.Debug().Err(err).Msg("could not collect pending migrations")
		return nil
	}
	if len(pending) == 0 {
		return nil
	}

	names := make([]string, 0, len(pending))
	for _, migration := range pending {
		names = append(names, filepath.Base(migration.Source))
	}

	log.Info().
		Str("db", databaseLabel(dbPath)).
		Int64("from_version", dbVersion).
		Int("count", len(names)).
		Strs("migrations", names).
		Msg("applying database migrations")

	return names
}

// latestEmbeddedVersion returns the highest goose version number from the
// embedded migration filenames (e.g. 20250605021915_init.sql).
func latestEmbeddedVersion(migrationFiles embed.FS, migrationDir string) (int64, error) {
	entries, err := fs.ReadDir(migrationFiles, migrationDir)
	if err != nil {
		return 0, fmt.Errorf("reading embedded migrations: %w", err)
	}

	var maxVersion int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}

		parts := strings.SplitN(entry.Name(), "_", 2)
		if len(parts) == 0 {
			continue
		}

		version, parseErr := strconv.ParseInt(parts[0], 10, 64)
		if parseErr != nil {
			continue
		}

		if version > maxVersion {
			maxVersion = version
		}
	}

	if maxVersion == 0 {
		return 0, errors.New("no valid migration versions found in embedded files")
	}

	return maxVersion, nil
}

// migrationsUpToDate reports whether goose's version table records exactly
// the embedded migrations as applied. That is the one state in which
// goose.Up applies nothing and CheckSchemaVersion refuses nothing, so the
// caller may skip both.
//
// Goose's own reading of the table decides what counts: up inserts a row
// with is_applied set, down deletes the row, and the table starts with a row
// for version 0. Every row must be applied, and the set of versions other
// than 0 must equal the embedded set. A missing table, an unreadable row, a
// rolled-back record, a version this binary does not ship (a newer database
// on an older binary) and a shipped version the table lacks (a fresh
// database, a pending migration, or one missing below the newest applied)
// all answer false, and goose then handles them as it always has.
func migrationsUpToDate(db *sql.DB, migrationFiles embed.FS, migrationDir string) bool {
	embedded, err := embeddedVersions(migrationFiles, migrationDir)
	if err != nil {
		log.Debug().Err(err).Msg("could not list embedded migrations, running goose")
		return false
	}

	ctx := context.Background()
	//nolint:gosec // goose's table name is a package constant, not input
	rows, err := db.QueryContext(ctx, "SELECT version_id, is_applied FROM "+goose.TableName())
	if err != nil {
		// A fresh database has no version table yet.
		return false
	}
	defer func() { _ = rows.Close() }()

	applied := make(map[int64]struct{}, len(embedded))
	for rows.Next() {
		var version int64
		var isApplied bool
		if scanErr := rows.Scan(&version, &isApplied); scanErr != nil {
			log.Debug().Err(scanErr).Msg("unreadable migration record, running goose")
			return false
		}
		if !isApplied {
			return false
		}
		if version == 0 {
			continue
		}
		if _, known := embedded[version]; !known {
			return false
		}
		applied[version] = struct{}{}
	}
	if rows.Err() != nil {
		return false
	}
	return len(applied) == len(embedded)
}

// embeddedVersions returns the version of every embedded SQL migration,
// parsed the way goose parses them. A name goose would reject, or two files
// with one version, is an error, so goose reports it.
func embeddedVersions(migrationFiles embed.FS, migrationDir string) (map[int64]struct{}, error) {
	files, err := fs.Glob(migrationFiles, path.Join(migrationDir, "*.sql"))
	if err != nil {
		return nil, fmt.Errorf("listing embedded migrations: %w", err)
	}
	if len(files) == 0 {
		return nil, errors.New("no embedded migrations")
	}
	versions := make(map[int64]struct{}, len(files))
	for _, file := range files {
		version, parseErr := goose.NumericComponent(file)
		if parseErr != nil {
			return nil, fmt.Errorf("parsing migration %s: %w", file, parseErr)
		}
		if _, dup := versions[version]; dup {
			return nil, fmt.Errorf("duplicate migration version %d", version)
		}
		versions[version] = struct{}{}
	}
	return versions, nil
}

// RemoveLegacySchemaVersionSidecar deletes the schema version file older
// builds kept next to a database to skip goose. Nothing reads it any more, and
// it is never trusted: an older build that finds it after a downgrade only
// compares it with the database file it describes.
func RemoveLegacySchemaVersionSidecar(sidecarPath string) {
	if sidecarPath == "" {
		return
	}
	err := os.Remove(sidecarPath)
	switch {
	case err == nil:
		log.Debug().Str("path", sidecarPath).Msg("removed legacy schema version sidecar")
	case !errors.Is(err, os.ErrNotExist):
		log.Debug().Err(err).Str("path", sidecarPath).Msg("failed to remove legacy schema version sidecar")
	}
}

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

// Package mediadb_test drives the scan-staging/reconcile pipeline
// (sqlReconcileStagedSystem, sqlSeedCanonicalTags, and their MediaDB
// wrappers) through MediaDB's public API. It exists as an external test
// package specifically so its coverage is attributed to package mediadb: the
// same pipeline is already exercised end-to-end, scenario by scenario, in
// pkg/database/mediascanner's test suite, but per-package coverage (what CI
// and codecov measure) never credits mediadb for tests that live in
// mediascanner. These tests pin the contract at the mediadb boundary rather
// than re-deriving every mediascanner behavioral case.
package mediadb_test

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mediaDBIDsBySystem(t *testing.T, db *mediadb.MediaDB, systemID string) map[string]database.MediaWithFullPath {
	t.Helper()
	rows, err := db.GetMediaBySystemID(systemID)
	require.NoError(t, err)
	byPath := make(map[string]database.MediaWithFullPath, len(rows))
	for _, row := range rows {
		byPath[row.Path] = row
	}
	return byPath
}

func canonicalWorldTagDBID(t *testing.T, mediaDB *mediadb.MediaDB) int64 {
	t.Helper()
	var tagDBID int64
	err := mediaDB.UnsafeGetSQLDb().QueryRowContext(context.Background(), `
		SELECT t.DBID
		FROM Tags t
		JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE tt.Type = 'region' AND t.Tag = 'world'
	`).Scan(&tagDBID)
	require.NoError(t, err)
	return tagDBID
}

func attachCanonicalWorldTagToMedia(t *testing.T, mediaDB *mediadb.MediaDB, tagDBID int64, missing bool) {
	t.Helper()
	missingValue := 0
	if missing {
		missingValue = 1
	}
	mediaPath := filepath.ToSlash(filepath.Join("roms", "cleanup", "game.rom"))
	_, err := mediaDB.UnsafeGetSQLDb().ExecContext(context.Background(), `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'Cleanup', 'Cleanup');
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (1, 1, 'game', 'Game');
		INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, IsMissing) VALUES (1, 1, 1, ?, ?);
		INSERT INTO MediaTags (MediaDBID, TagDBID) VALUES (1, ?);
	`, mediaPath, missingValue, tagDBID)
	require.NoError(t, err)
}

func assertCanonicalWorldRestoredAfterCleanup(t *testing.T, mediaDB *mediadb.MediaDB) {
	t.Helper()
	ctx := context.Background()
	conn := mediaDB.UnsafeGetSQLDb()

	var worldCount int
	err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM Tags t
		JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE tt.Type = 'region' AND t.Tag = 'world'
	`).Scan(&worldCount)
	require.NoError(t, err)
	require.Zero(t, worldCount, "cleanup path must delete the canonical tag")

	var stampCount int
	err = conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM DBConfig WHERE Name = ?", mediadb.DBConfigCanonicalTagVocabHash,
	).Scan(&stampCount)
	require.NoError(t, err)
	require.Zero(t, stampCount, "cleanup path must invalidate the vocabulary stamp")

	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))
	err = conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM Tags t
		JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE tt.Type = 'region' AND t.Tag = 'world'
	`).Scan(&worldCount)
	require.NoError(t, err)
	assert.Equal(t, 1, worldCount)
}

func TestReconcileStagedSystem_FullScanInsertsTitlesMediaAndTags(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	gamePath := filepath.ToSlash(filepath.Join(
		string(filepath.Separator), "roms", "SNES", "Super Game (USA) (Rev 2).sfc",
	))
	stats := scantest.IndexMediaPaths(t, mediaDB, "SNES", gamePath)

	assert.True(t, stats.SystemKnown)
	assert.Positive(t, stats.SystemDBID)
	assert.Equal(t, int64(1), stats.TitlesInserted)
	assert.Equal(t, int64(1), stats.MediaUpserted)
	assert.Equal(t, int64(0), stats.MediaMissing)

	total, err := mediaDB.GetTotalMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 1, total)

	byPath := mediaDBIDsBySystem(t, mediaDB, "SNES")
	require.Contains(t, byPath, gamePath)
	assert.False(t, byPath[gamePath].IsMissing)
}

// TestReconcileStagedSystem_FreshSystemMatchesFullPath is the correctness gate
// for #1279's fresh-system fast path. Indexing an empty database skips the steps
// that reconcile against pre-existing rows, on the argument that they are
// provably no-ops there. This proves it by outcome: index a set of paths into a
// fresh database, then index the identical set into a database that already
// holds them (so every step runs), and require the resulting media, titles,
// missing flags and tag links to be identical. A skip that was not actually a
// no-op would show up as a difference here.
func TestReconcileStagedSystem_FreshSystemMatchesFullPath(t *testing.T) {
	t.Parallel()

	paths := []string{
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Super Game (USA) (Rev 2).sfc")),
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Super Game (Japan).sfc")),
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Other Game (Europe) [!].sfc")),
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Solo Title (World).sfc")),
	}

	// Keyed by path, not DBID: DBIDs legitimately differ between the two
	// databases, the media and tags they describe must not.
	snapshot := func(t *testing.T, db *mediadb.MediaDB) (map[string]bool, map[string][]string) {
		t.Helper()
		media := map[string]bool{}
		tagsByPath := map[string][]string{}
		for path, row := range mediaDBIDsBySystem(t, db, "SNES") {
			media[path] = row.IsMissing
			tagList, err := db.GetMediaTagsByMediaDBID(context.Background(), row.DBID)
			require.NoError(t, err)
			names := make([]string, 0, len(tagList))
			for _, tag := range tagList {
				names = append(names, tag.Type+":"+tag.Tag)
			}
			sort.Strings(names)
			tagsByPath[path] = names
		}
		return media, tagsByPath
	}

	freshDB, freshCleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(freshCleanup)
	freshStats := scantest.IndexMediaPaths(t, freshDB, "SNES", paths...)
	freshMedia, freshTags := snapshot(t, freshDB)

	fullDB, fullCleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(fullCleanup)
	// Seed first so the second pass finds an existing Systems row and therefore
	// runs every step, including the ones the fresh path skips.
	scantest.IndexMediaPaths(t, fullDB, "SNES", paths...)
	fullStats := scantest.IndexMediaPaths(t, fullDB, "SNES", paths...)
	fullMedia, fullTags := snapshot(t, fullDB)

	assert.Equal(t, freshMedia, fullMedia, "media rows and missing flags must match")
	assert.Equal(t, freshTags, fullTags, "tag links must match")

	// The skipped steps are exactly the ones that report pre-existing-state
	// changes, so both runs must report none of them.
	assert.Equal(t, int64(0), freshStats.MediaMissing)
	assert.Equal(t, int64(0), freshStats.TitlesRenamed)
	assert.Equal(t, int64(0), freshStats.TagLinksDeleted)
	assert.Equal(t, int64(0), fullStats.MediaMissing)
	assert.Equal(t, int64(0), fullStats.TitlesRenamed)
	assert.Equal(t, int64(0), fullStats.TagLinksDeleted)
}

func TestReconcileStagedSystem_IdempotentRescanIsNoOp(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	gamePath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "Genesis", "Game.md"))
	scantest.IndexMediaPaths(t, mediaDB, "Genesis", gamePath)

	stats := scantest.IndexMediaPaths(t, mediaDB, "Genesis", gamePath)
	assert.Equal(t, int64(0), stats.TitlesInserted)
	assert.Equal(t, int64(0), stats.MediaUpserted)
	assert.Equal(t, int64(0), stats.MediaMissing)
	assert.Equal(t, int64(0), stats.TouchedTitles)
}

// TestReconcileStagedSystem_YieldsBetweenSQLSteps checks reconcile paces between
// its set-based SQL steps. It counts a fresh system and a re-index separately
// because #1279 made a fresh system skip the steps that reconcile against
// pre-existing rows, which necessarily removes their yields too. Fewer yields on
// a fresh reconcile is the intended consequence, not a pacing regression: there
// are fewer statements to pace between. The re-index count is the one that must
// stay high, since that is the long path.
func TestReconcileStagedSystem_YieldsBetweenSQLSteps(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	gamePath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game.sfc"))

	freshYields := 0
	scantest.IndexMediaPathsWithOpts(t, mediaDB, "SNES", database.ScanReconcileOpts{
		Yield: func() error {
			freshYields++
			return nil
		},
	}, gamePath)

	rescanYields := 0
	scantest.IndexMediaPathsWithOpts(t, mediaDB, "SNES", database.ScanReconcileOpts{
		Yield: func() error {
			rescanYields++
			return nil
		},
	}, gamePath)

	assert.GreaterOrEqual(t, freshYields, 5,
		"a fresh reconcile should still pace between the steps it does run")
	assert.GreaterOrEqual(t, rescanYields, 10,
		"a re-index runs every step and should pace between them")
	assert.Greater(t, rescanYields, freshYields,
		"a fresh system skips pre-existing-state steps, so it should yield fewer times")
}

func TestReconcileStagedSystem_PropagatesYieldError(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	require.NoError(t, mediascanner.SeedCanonicalTags(ctx, mediaDB))
	require.NoError(t, mediaDB.BeginTransaction(true))
	t.Cleanup(func() { _ = mediaDB.RollbackTransaction() })
	require.NoError(t, mediaDB.ClearScanStage())
	gamePath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game.sfc"))
	require.NoError(t, mediascanner.StageMediaPath(&mediascanner.StageMediaPathParams{
		DB:       mediaDB,
		SystemID: "SNES",
		Path:     gamePath,
	}))

	yieldErr := errors.New("pacing stopped")
	_, err := mediaDB.ReconcileStagedSystem(ctx, "SNES", database.ScanReconcileOpts{
		Yield: func() error { return yieldErr },
	})
	require.ErrorIs(t, err, yieldErr)
	assert.Contains(t, err.Error(), "scan reconcile pacing after insert titles failed")
}

// TestReconcileStagedSystem_IncompleteScanPreservesMissingState pins
// ScanReconcileOpts.IncompleteScan: a scan known to have only partially
// collected a system's files must not flag the unstaged remainder missing,
// unlike an ordinary full scan of the same reduced set.
func TestReconcileStagedSystem_IncompleteScanPreservesMissingState(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	fileA := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game A.sfc"))
	fileB := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game B.sfc"))
	scantest.IndexMediaPaths(t, mediaDB, "SNES", fileA, fileB)

	stats := scantest.IndexMediaPathsWithOpts(
		t, mediaDB, "SNES", database.ScanReconcileOpts{IncompleteScan: true}, fileA,
	)
	assert.Equal(t, int64(0), stats.MediaMissing, "incomplete scan must not flag the omitted file missing")

	missing, err := mediaDB.GetMissingMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 0, missing, "fileB must remain present after a known-incomplete scan omitted it")

	// A full (non-incomplete) rescan of the same reduced set does flag the
	// omitted file missing, confirming the difference is IncompleteScan and
	// not some other property of the reduced staged set.
	stats = scantest.IndexMediaPaths(t, mediaDB, "SNES", fileA)
	assert.Equal(t, int64(1), stats.MediaMissing)
	missing, err = mediaDB.GetMissingMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 1, missing)
}

// TestReconcileStagedSystem_UnknownSystemNoStagedIsNoop pins
// sqlResolveScanSystem's early-out: reconciling a system with no existing
// Systems row and nothing staged for it must not create one.
func TestReconcileStagedSystem_UnknownSystemNoStagedIsNoop(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	require.NoError(t, mediaDB.BeginTransaction(true))
	stats, err := mediaDB.ReconcileStagedSystem(context.Background(), "NeverSeen", database.ScanReconcileOpts{})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	assert.False(t, stats.SystemKnown)
	assert.Zero(t, stats.SystemDBID)

	systems, err := mediaDB.GetAllSystems()
	require.NoError(t, err)
	assert.Empty(t, systems)
}

// TestReconcileStagedSystem_RequiresOpenTransaction pins the guard that
// reconcile must run inside the scanner's open batch transaction.
func TestReconcileStagedSystem_RequiresOpenTransaction(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	_, err := mediaDB.ReconcileStagedSystem(context.Background(), "SNES", database.ScanReconcileOpts{})
	require.ErrorIs(t, err, mediadb.ErrTransactionRequired)
}

// TestSeedCanonicalTagDefinitions_IdempotentNoDuplicates pins the anti-join
// dedup in sqlSeedCanonicalTags: seeding twice must not create duplicate
// TagTypes or Tags rows.
func TestSeedCanonicalTagDefinitions_IdempotentNoDuplicates(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))

	var typesAfterFirst, tagsAfterFirst int
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM TagTypes").Scan(&typesAfterFirst))
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM Tags").Scan(&tagsAfterFirst))
	require.Positive(t, typesAfterFirst)
	require.Positive(t, tagsAfterFirst)

	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))

	var typesAfterSecond, tagsAfterSecond int
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM TagTypes").Scan(&typesAfterSecond))
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM Tags").Scan(&tagsAfterSecond))
	assert.Equal(t, typesAfterFirst, typesAfterSecond)
	assert.Equal(t, tagsAfterFirst, tagsAfterSecond)
}

// TestSeedCanonicalTagDefinitions_VocabStampSkipsReseed pins the DBConfig
// vocabulary stamp: a matching stamp skips the seeding statements entirely,
// and a stale stamp reruns them.
func TestSeedCanonicalTagDefinitions_VocabStampSkipsReseed(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	conn := mediaDB.UnsafeGetSQLDb()
	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))

	var stamp string
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?", mediadb.DBConfigCanonicalTagVocabHash).Scan(&stamp))
	assert.Len(t, stamp, 64, "stamp is a hex sha256 of the vocabulary")

	// Remove a seeded row, then seed again with the stamp current: the pass
	// must be skipped, so the row stays gone.
	res, err := conn.ExecContext(ctx, "DELETE FROM Tags WHERE Tag = 'world'")
	require.NoError(t, err)
	deleted, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))
	var worldCount int
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM Tags WHERE Tag = 'world'").Scan(&worldCount))
	assert.Zero(t, worldCount, "matching stamp must skip the seeding statements")

	// A stale stamp (vocabulary changed in a newer build) forces a re-seed
	// which restores the row and rewrites the stamp.
	_, err = conn.ExecContext(ctx,
		"UPDATE DBConfig SET Value = 'stale' WHERE Name = ?", mediadb.DBConfigCanonicalTagVocabHash)
	require.NoError(t, err)
	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM Tags WHERE Tag = 'world'").Scan(&worldCount))
	assert.Equal(t, 1, worldCount)
	var restamped string
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?", mediadb.DBConfigCanonicalTagVocabHash).Scan(&restamped))
	assert.Equal(t, stamp, restamped)

	cleanupPaths := []struct {
		run  func(*testing.T, *mediadb.MediaDB, int64)
		name string
	}{
		{
			name: "sqlTruncateSystems",
			run: func(t *testing.T, mediaDB *mediadb.MediaDB, tagDBID int64) {
				attachCanonicalWorldTagToMedia(t, mediaDB, tagDBID, false)
				require.NoError(t, mediaDB.TruncateSystems([]string{"Cleanup"}))
			},
		},
		{
			name: "sqlCleanMediaOrphans",
			run: func(t *testing.T, mediaDB *mediadb.MediaDB, tagDBID int64) {
				attachCanonicalWorldTagToMedia(t, mediaDB, tagDBID, true)
				deleted, cleanupErr := mediaDB.CleanMediaOrphans(context.Background())
				require.NoError(t, cleanupErr)
				require.EqualValues(t, 1, deleted)
			},
		},
		{
			name: "clearMediaTagsForTagDBIDs",
			run: func(t *testing.T, mediaDB *mediadb.MediaDB, tagDBID int64) {
				ctx := context.Background()
				conn := mediaDB.UnsafeGetSQLDb()
				_, cleanupErr := conn.ExecContext(ctx,
					"INSERT INTO TagTypes (Type, IsExclusive) VALUES ('scraper-run.cleanup', 0)")
				require.NoError(t, cleanupErr)
				_, cleanupErr = conn.ExecContext(ctx, `
					UPDATE Tags
					SET TypeDBID = (SELECT DBID FROM TagTypes WHERE Type = 'scraper-run.cleanup')
					WHERE DBID = ?
				`, tagDBID)
				require.NoError(t, cleanupErr)
				attachCanonicalWorldTagToMedia(t, mediaDB, tagDBID, false)
				require.NoError(t, mediaDB.ClearScrapeRunMarkers(ctx, "cleanup", "world"))
			},
		},
	}
	for _, cleanupPath := range cleanupPaths {
		t.Run(cleanupPath.name, func(t *testing.T) {
			cleanupDB, cleanup := helpers.NewInMemoryMediaDB(t)
			t.Cleanup(cleanup)
			require.NoError(t, cleanupDB.SeedCanonicalTagDefinitions(context.Background()))
			tagDBID := canonicalWorldTagDBID(t, cleanupDB)

			cleanupPath.run(t, cleanupDB, tagDBID)
			assertCanonicalWorldRestoredAfterCleanup(t, cleanupDB)
		})
	}
}

func TestSeedCanonicalTagDefinitions_RestoresCanonicalTypeExclusivity(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	conn := mediaDB.UnsafeGetSQLDb()
	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))

	typeName := string(tags.TagTypeExtension)
	expectedExclusive := tags.IsExclusiveType(tags.TagTypeExtension)
	var typeDBID int64
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT DBID FROM TagTypes WHERE Type = ?", typeName).Scan(&typeDBID))
	_, err := conn.ExecContext(ctx,
		"UPDATE TagTypes SET IsExclusive = ? WHERE DBID = ?", !expectedExclusive, typeDBID)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		"DELETE FROM DBConfig WHERE Name = ?", mediadb.DBConfigCanonicalTagVocabHash)
	require.NoError(t, err)

	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))
	var restoredDBID int64
	var restoredExclusive bool
	require.NoError(t, conn.QueryRowContext(ctx,
		"SELECT DBID, IsExclusive FROM TagTypes WHERE Type = ?", typeName,
	).Scan(&restoredDBID, &restoredExclusive))
	assert.Equal(t, typeDBID, restoredDBID, "upsert must preserve the existing type row")
	assert.Equal(t, expectedExclusive, restoredExclusive)
}

// stageVariantTestMedia reconciles one staged file per entry for systemID,
// with explicit tags, so a test can change a file's tags without renaming it.
func stageVariantTestMedia(
	t *testing.T, mediaDB *mediadb.MediaDB, systemID string, files map[string][]database.ScanStagedTag,
) database.ScanReconcileStats {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, mediaDB.SeedCanonicalTagDefinitions(ctx))
	require.NoError(t, mediaDB.BeginTransaction(true))
	require.NoError(t, mediaDB.ClearScanStage())
	for slug, stagedTags := range files {
		path := "/roms/" + systemID + "/" + slug + ".bin"
		require.NoError(t, mediaDB.StageScannedMedia(&database.ScanStagedMedia{
			Path:          path,
			ParentDir:     mediadb.ParentDirForMediaPath(path),
			Slug:          slug,
			TitleName:     slug,
			SortName:      slug,
			SlugLength:    len(slug),
			SlugWordCount: 1,
			Tags:          stagedTags,
		}))
	}
	stats, err := mediaDB.ReconcileStagedSystem(ctx, systemID, database.ScanReconcileOpts{})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
	return stats
}

// zapScriptTagsForVariantTestMedia returns the "type:value" tags a title launch
// for the file staged under slug would carry.
func zapScriptTagsForVariantTestMedia(t *testing.T, mediaDB *mediadb.MediaDB, systemID, slug string) []string {
	t.Helper()
	tagList, err := mediaDB.GetZapScriptTagsBySystemAndPath(
		context.Background(), systemID, "/roms/"+systemID+"/"+slug+".bin")
	require.NoError(t, err)
	out := make([]string, 0, len(tagList))
	for _, tag := range tagList {
		out = append(out, tag.Type+":"+tag.Tag)
	}
	return out
}

var (
	variantTestHack = database.ScanStagedTag{
		Type: string(tags.TagTypeUnlicensed), Value: string(tags.TagUnlicensedHack),
	}
	variantTestTranslation = database.ScanStagedTag{
		Type: string(tags.TagTypeUnlicensed), Value: string(tags.TagUnlicensedTranslation),
	}
	variantTestHomebrew = database.ScanStagedTag{
		Type: string(tags.TagTypeRelease), Value: string(tags.TagReleaseHomebrew),
	}
	variantTestRegion = database.ScanStagedTag{Type: string(tags.TagTypeRegion), Value: "us"}
)

// A rescan that changes nothing must not refresh single-file variant titles:
// with two or more touched titles the refresh covers the whole system, which
// costs tens of seconds per system on MiSTer storage.
func TestReconcileStagedSystem_LibraryRevisionMovesOnlyWhenRowsDo(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	defer cleanup()
	ctx := context.Background()
	revision := func(systemID string) int64 {
		t.Helper()
		value, err := mediaDB.LibraryRevision(ctx, systemID)
		require.NoError(t, err)
		return value
	}
	files := map[string][]database.ScanStagedTag{"alpha": nil, "beta": nil}

	stageVariantTestMedia(t, mediaDB, "SNES", files)
	first := revision("SNES")
	assert.Positive(t, first, "the first index added rows")
	assert.Zero(t, revision("NES"), "another system was not touched")

	// Indexing the same files again changes nothing, so a scraper that has
	// already considered this system has nothing new to look at.
	stageVariantTestMedia(t, mediaDB, "SNES", files)
	assert.Equal(t, first, revision("SNES"))

	files["gamma"] = nil
	stageVariantTestMedia(t, mediaDB, "SNES", files)
	added := revision("SNES")
	assert.Greater(t, added, first, "a new game")

	delete(files, "alpha")
	stageVariantTestMedia(t, mediaDB, "SNES", files)
	removed := revision("SNES")
	assert.Greater(t, removed, added, "a game gone missing")

	files["beta"] = []database.ScanStagedTag{variantTestHack}
	stageVariantTestMedia(t, mediaDB, "SNES", files)
	assert.Greater(t, revision("SNES"), removed, "a changed tag")
}

func TestReconcileStagedSystem_UnchangedLoneVariantsTouchNothing(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	files := map[string][]database.ScanStagedTag{
		"hackone":  {variantTestHack, variantTestRegion},
		"hacktwo":  {variantTestHack},
		"homebrew": {variantTestHomebrew},
		"plain":    {variantTestRegion},
	}
	first := stageVariantTestMedia(t, mediaDB, "NES", files)
	assert.Equal(t, int64(3), first.TouchedTitles, "a fresh system refreshes its new variant titles")
	assert.Equal(t, []string{"unlicensed:hack"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "hackone"))
	assert.Equal(t, []string{"release:homebrew"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "homebrew"))
	assert.Empty(t, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "plain"))

	again := stageVariantTestMedia(t, mediaDB, "NES", files)
	assert.Equal(t, int64(0), again.TouchedTitles)
	assert.Equal(t, []string{"unlicensed:hack"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "hackone"))
}

// A new single-file hack in an already indexed system is refreshed on its own
// and emits its variant tag.
func TestReconcileStagedSystem_NewLoneVariantOnExistingSystem(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	files := map[string][]database.ScanStagedTag{"plain": {variantTestRegion}}
	stageVariantTestMedia(t, mediaDB, "NES", files)

	files["newhack"] = []database.ScanStagedTag{variantTestHack}
	stats := stageVariantTestMedia(t, mediaDB, "NES", files)
	assert.Equal(t, int64(1), stats.TouchedTitles)
	assert.Equal(t, []string{"unlicensed:hack"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "newhack"))
	assert.Empty(t, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "plain"))
}

// An existing single file whose staged tags gain a variant value (a parser
// change, since the path is the file's identity) is refreshed.
func TestReconcileStagedSystem_ExistingLoneFileGainsVariantTag(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{
		"game": {variantTestRegion}, "other": {variantTestRegion},
	})
	assert.Empty(t, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "game"))

	stats := stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{
		"game": {variantTestRegion, variantTestHack}, "other": {variantTestRegion},
	})
	assert.Equal(t, int64(1), stats.TouchedTitles)
	assert.Equal(t, []string{"unlicensed:hack"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "game"))
}

// An existing single file that loses its variant value is refreshed too, or
// its title keeps the stale type and emits whatever other value of that type
// the file still carries.
func TestReconcileStagedSystem_ExistingLoneFileLosesVariantTag(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{
		"game": {variantTestHack}, "other": {variantTestRegion},
	})
	require.Equal(t, []string{"unlicensed:hack"}, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "game"))

	stats := stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{
		"game": {variantTestTranslation}, "other": {variantTestRegion},
	})
	assert.Equal(t, int64(1), stats.TagLinksDeleted)
	assert.Equal(t, int64(1), stats.TouchedTitles)
	assert.Empty(t, zapScriptTagsForVariantTestMedia(t, mediaDB, "NES", "game"))
}

// A scraper may put a tag on a media row whose type the scanner also writes,
// such as a romset's region. The scanner cannot derive that tag from the
// filename, but it did not write the link either, so a reindex that changes
// nothing must leave it alone and leave the library revision where it was.
func TestReconcileStagedSystem_ScraperMediaTagsSurviveReindex(t *testing.T) {
	t.Parallel()

	sentinel := database.TagInfo{Type: string(tags.ScraperType("test")), Tag: "scraped"}
	scrapedRegion := database.TagInfo{Type: string(tags.TagTypeRegion), Tag: "jp"}
	writes := map[string]database.ScrapeWrite{
		"replace":      {Sentinel: sentinel, MediaTags: []database.TagInfo{scrapedRegion}},
		"fill missing": {Sentinel: sentinel, MediaTags: []database.TagInfo{scrapedRegion}, FillMissing: true},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
			t.Cleanup(cleanup)
			ctx := context.Background()
			files := map[string][]database.ScanStagedTag{"alpha": nil, "beta": {variantTestRegion}}
			stageVariantTestMedia(t, mediaDB, "Arcade", files)

			var mediaID, titleID int64
			require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
				"SELECT DBID, MediaTitleDBID FROM Media WHERE Path = ?", "/roms/Arcade/alpha.bin",
			).Scan(&mediaID, &titleID))
			require.NoError(t, mediaDB.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{{
				MediaDBID: mediaID, MediaTitleDBID: titleID, Write: &write,
			}}))
			regions := func() []string {
				t.Helper()
				rows, err := mediaDB.UnsafeGetSQLDb().QueryContext(ctx, `
					SELECT t.Tag FROM MediaTags mt
					JOIN Tags t ON t.DBID = mt.TagDBID
					JOIN TagTypes tt ON tt.DBID = t.TypeDBID
					WHERE mt.MediaDBID = ? AND tt.Type = ? ORDER BY t.Tag`, mediaID, string(tags.TagTypeRegion))
				require.NoError(t, err)
				defer func() { require.NoError(t, rows.Close()) }()
				var found []string
				for rows.Next() {
					var tag string
					require.NoError(t, rows.Scan(&tag))
					found = append(found, tag)
				}
				require.NoError(t, rows.Err())
				return found
			}
			require.Equal(t, []string{"jp"}, regions())
			before, err := mediaDB.LibraryRevision(ctx, "Arcade")
			require.NoError(t, err)

			stats := stageVariantTestMedia(t, mediaDB, "Arcade", files)

			assert.Equal(t, []string{"jp"}, regions(), "the scraper's tag is not the scanner's to delete")
			assert.Zero(t, stats.TagLinksDeleted)
			after, err := mediaDB.LibraryRevision(ctx, "Arcade")
			require.NoError(t, err)
			assert.Equal(t, before, after, "an index that changed nothing must not move the revision")

			// A tag the scanner wrote and no longer derives is still stale.
			files["beta"] = nil
			stats = stageVariantTestMedia(t, mediaDB, "Arcade", files)
			assert.Equal(t, int64(1), stats.TagLinksDeleted)
			assert.Equal(t, []string{"jp"}, regions())
		})
	}
}

// A scraper may write a tag before the scanner learns to derive it, such as
// after a filename parser change. Once the scanner derives it the link is the
// scanner's, so the scraper dropping the value later does not delete it.
func TestReconcileStagedSystem_ScannerAdoptsScrapedLink(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{"game": nil, "other": nil})

	var mediaID, titleID int64
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT DBID, MediaTitleDBID FROM Media WHERE Path = ?", "/roms/NES/game.bin",
	).Scan(&mediaID, &titleID))
	scrape := func(media ...database.TagInfo) {
		t.Helper()
		require.NoError(t, mediaDB.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{{
			MediaDBID: mediaID, MediaTitleDBID: titleID, Write: &database.ScrapeWrite{
				Sentinel:  database.TagInfo{Type: string(tags.ScraperType("test")), Tag: "scraped"},
				TagSource: "test",
				MediaTags: media,
			},
		}}))
	}
	scrape(database.TagInfo{Type: string(tags.TagTypeRegion), Tag: "us"})

	stageVariantTestMedia(t, mediaDB, "NES", map[string][]database.ScanStagedTag{
		"game": {variantTestRegion}, "other": nil,
	})
	scrape()

	var scraped int
	require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx, `
		SELECT mt.Scraped FROM MediaTags mt
		JOIN Tags t ON t.DBID = mt.TagDBID
		JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE mt.MediaDBID = ? AND tt.Type = 'region' AND t.Tag = 'us'`, mediaID,
	).Scan(&scraped))
	assert.Equal(t, 0, scraped, "the scanner owns the link and the scrape left it")
}

// producerScan is one staged path and the sources that reported it.
type producerScan struct {
	source    *platforms.MediaSource
	path      string
	producers []string
}

func indexWithProducers(
	t *testing.T, db *mediadb.MediaDB, systemID string, failed []string, scans ...producerScan,
) database.ScanReconcileStats {
	t.Helper()
	return indexWithProducersOpts(t, db, systemID, database.ScanReconcileOpts{FailedProducers: failed}, scans...)
}

func indexWithProducersOpts(
	t *testing.T, db *mediadb.MediaDB, systemID string, opts database.ScanReconcileOpts, scans ...producerScan,
) database.ScanReconcileStats {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, mediascanner.SeedCanonicalTags(ctx, db))
	require.NoError(t, db.BeginTransaction(true))
	require.NoError(t, db.ClearScanStage())
	for _, scan := range scans {
		require.NoError(t, mediascanner.StageMediaPath(&mediascanner.StageMediaPathParams{
			DB: db, SystemID: systemID, Path: scan.path, Producers: scan.producers,
			Source: scan.source, NoExt: strings.Contains(scan.path, "://"),
		}))
	}
	stats, err := db.ReconcileStagedSystem(ctx, systemID, opts)
	require.NoError(t, err)
	require.NoError(t, db.CommitTransaction())
	return stats
}

func countMediaProducers(t *testing.T, db *mediadb.MediaDB) int {
	t.Helper()
	var count int
	require.NoError(t, db.UnsafeGetSQLDb().QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM MediaProducers").Scan(&count))
	return count
}

const (
	testWalk     = "core:filesystem"
	testPlaynite = "Playnite"
	testRetroBat = "RetroBat"
)

// TestReconcileStagedSystem_FailedProducerProtectsOnlyItsMedia is the #1815
// regression: a scanner that fails must keep only the media it reported, so a
// file the walk no longer finds is still flagged missing.
func TestReconcileStagedSystem_FailedProducerProtectsOnlyItsMedia(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	kept := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "NES", "Kept.nes"))
	deleted := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "NES", "Deleted.nes"))
	frontend := "playnite://1234/Frontend Game"
	indexWithProducers(t, mediaDB, "NES", nil,
		producerScan{path: kept, producers: []string{testWalk}},
		producerScan{path: deleted, producers: []string{testWalk}},
		producerScan{path: frontend, producers: []string{testPlaynite}},
	)
	assert.Equal(t, 3, countMediaProducers(t, mediaDB))

	stats := indexWithProducers(t, mediaDB, "NES", []string{testPlaynite},
		producerScan{path: kept, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(1), stats.MediaMissing)
	byPath := mediaDBIDsBySystem(t, mediaDB, "NES")
	assert.False(t, byPath[kept].IsMissing)
	assert.True(t, byPath[deleted].IsMissing, "the walk succeeded, so its absent file is gone")
	assert.False(t, byPath[frontend].IsMissing, "the failed scanner's media must keep its state")

	// Once the scanner works again and no longer reports it, it is gone.
	stats = indexWithProducers(t, mediaDB, "NES", nil,
		producerScan{path: kept, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(1), stats.MediaMissing)
	assert.True(t, mediaDBIDsBySystem(t, mediaDB, "NES")[frontend].IsMissing)
}

// TestReconcileStagedSystem_SharedMediaProtectedByAnyFailedProducer covers a
// file two sources report, such as a ROM both the walk and RetroBat's
// gamelist list. Either one failing means its absence proves nothing.
func TestReconcileStagedSystem_SharedMediaProtectedByAnyFailedProducer(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	other := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Other.sfc"))
	shared := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Shared.sfc"))
	indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: other, producers: []string{testWalk}},
		producerScan{path: shared, producers: []string{testWalk, testRetroBat}},
	)

	stats := indexWithProducers(t, mediaDB, "SNES", []string{testRetroBat},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(0), stats.MediaMissing)
	assert.False(t, mediaDBIDsBySystem(t, mediaDB, "SNES")[shared].IsMissing)

	stats = indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(1), stats.MediaMissing)
}

// TestReconcileStagedSystem_UntrackedMediaProtectedWhileAProducerFails covers
// media indexed before producers were recorded. Nothing says which source it
// came from, so any failure keeps it, as every failure did before.
func TestReconcileStagedSystem_UntrackedMediaProtectedWhileAProducerFails(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	fileA := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game A.sfc"))
	fileB := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game B.sfc"))
	scantest.IndexMediaPaths(t, mediaDB, "SNES", fileA, fileB)
	require.Zero(t, countMediaProducers(t, mediaDB))

	stats := indexWithProducers(t, mediaDB, "SNES", []string{testPlaynite},
		producerScan{path: fileA, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(0), stats.MediaMissing)
	assert.False(t, mediaDBIDsBySystem(t, mediaDB, "SNES")[fileB].IsMissing)

	stats = indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: fileA, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(1), stats.MediaMissing)
}

// TestReconcileStagedSystem_RescanReplacesProducers checks a row's producers
// follow the latest scan that staged it, so a source that stopped reporting a
// file no longer protects it.
func TestReconcileStagedSystem_RescanReplacesProducers(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	game := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game.sfc"))
	other := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Other.sfc"))
	indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: game, producers: []string{testWalk, testRetroBat}},
		producerScan{path: other, producers: []string{testWalk}},
	)
	indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: game, producers: []string{testWalk}},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, 2, countMediaProducers(t, mediaDB))

	stats := indexWithProducers(t, mediaDB, "SNES", []string{testRetroBat},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(1), stats.MediaMissing)
	assert.True(t, mediaDBIDsBySystem(t, mediaDB, "SNES")[game].IsMissing)
}

// TestReconcileStagedSystem_FailedProducerKeepsLinkOnSharedPath covers a file
// two sources report while one of them is failing. The working source still
// stages it, but the failed one reported nothing this scan, so its link must
// survive. Otherwise a later scan where the working source loses the file
// would flag it missing while the failed source may still report it.
func TestReconcileStagedSystem_FailedProducerKeepsLinkOnSharedPath(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	shared := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Shared.sfc"))
	other := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Other.sfc"))
	indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: shared, producers: []string{testWalk, testRetroBat}},
		producerScan{path: other, producers: []string{testWalk}},
	)
	indexWithProducers(t, mediaDB, "SNES", []string{testRetroBat},
		producerScan{path: shared, producers: []string{testWalk}},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, 3, countMediaProducers(t, mediaDB))

	stats := indexWithProducers(t, mediaDB, "SNES", []string{testRetroBat},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(0), stats.MediaMissing)
	assert.False(t, mediaDBIDsBySystem(t, mediaDB, "SNES")[shared].IsMissing)
}

// TestReconcileStagedSystem_IncompleteScanKeepsProducers checks an incremental
// scan, which stages only part of what its sources report, adds producers but
// removes none.
func TestReconcileStagedSystem_IncompleteScanKeepsProducers(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	game := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Game.sfc"))
	other := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "SNES", "Other.sfc"))
	indexWithProducers(t, mediaDB, "SNES", nil,
		producerScan{path: game, producers: []string{testWalk, testRetroBat}},
		producerScan{path: other, producers: []string{testWalk}},
	)
	indexWithProducersOpts(t, mediaDB, "SNES", database.ScanReconcileOpts{IncompleteScan: true},
		producerScan{path: game, producers: []string{testWalk}},
	)
	assert.Equal(t, 3, countMediaProducers(t, mediaDB))

	stats := indexWithProducers(t, mediaDB, "SNES", []string{testRetroBat},
		producerScan{path: other, producers: []string{testWalk}},
	)
	assert.Equal(t, int64(0), stats.MediaMissing)
	assert.False(t, mediaDBIDsBySystem(t, mediaDB, "SNES")[game].IsMissing)
}

// TestReconcileStagedSystem_FailedProducerKeepsMediaSources checks source
// provenance follows the same rule as the missing flag: the failed scanner's
// rows keep theirs until a working scan drops them.
func TestReconcileStagedSystem_FailedProducerKeepsMediaSources(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "games")
	frontend := "playnite://1234/Frontend Game"
	source := &platforms.MediaSource{
		Path: filepath.Join(root, "Frontend Game"), Root: root, Kind: platforms.MediaSourceDirectory,
	}
	walked := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "PC", "Walked.exe"))
	indexWithProducers(t, mediaDB, "PC", nil,
		producerScan{path: walked, producers: []string{testWalk}},
		producerScan{path: frontend, producers: []string{testPlaynite}, source: source},
	)
	rows, err := mediaDB.GetMediaSourcesForScrape(ctx, "PC", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	indexWithProducers(t, mediaDB, "PC", []string{testPlaynite},
		producerScan{path: walked, producers: []string{testWalk}},
	)
	rows, err = mediaDB.GetMediaSourcesForScrape(ctx, "PC", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the failed scanner's media keeps its source provenance")

	indexWithProducers(t, mediaDB, "PC", nil,
		producerScan{path: walked, producers: []string{testWalk}},
	)
	rows, err = mediaDB.GetMediaSourcesForScrape(ctx, "PC", nil)
	require.NoError(t, err)
	require.Empty(t, rows)
}

// TestMediaProducers_RemovedWithTheirMedia checks producer rows do not outlive
// their media through orphan cleanup or truncation, since media DBIDs are
// reused.
func TestMediaProducers_RemovedWithTheirMedia(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	kept := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "NES", "Kept.nes"))
	gone := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "NES", "Gone.nes"))
	indexWithProducers(t, mediaDB, "NES", nil,
		producerScan{path: kept, producers: []string{testWalk}},
		producerScan{path: gone, producers: []string{testWalk, testRetroBat}},
	)
	indexWithProducers(t, mediaDB, "NES", nil,
		producerScan{path: kept, producers: []string{testWalk}},
	)
	require.Equal(t, 3, countMediaProducers(t, mediaDB))

	_, err := mediaDB.CleanMediaOrphans(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, countMediaProducers(t, mediaDB))

	require.NoError(t, mediaDB.Truncate())
	assert.Zero(t, countMediaProducers(t, mediaDB))
}

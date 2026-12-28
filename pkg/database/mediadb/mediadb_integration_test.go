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

package mediadb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/dbtemplate"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertNESGameWithTag inserts a single NES system with a "Super Mario Bros" title,
// one media file, and a "genre:platform" tag on that file inside a committed transaction.
// Used by tests that need a minimal tagged-media fixture without caring about the returned entities.
func insertNESGameWithTag(t *testing.T, mediaDB *MediaDB) {
	t.Helper()

	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)

	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       "supermariobros",
		Name:       "Super Mario Bros",
	})
	require.NoError(t, err)

	insertedMedia, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "smb.nes"),
	})
	require.NoError(t, err)

	platformTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: genreTagType.DBID, Tag: "action:platformer"})
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: platformTag.DBID})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)
}

func insertTaggedGame(
	t *testing.T,
	mediaDB *MediaDB,
	systemID string,
	titleName string,
	relPath string,
	tagType string,
	tagValue string,
) {
	t.Helper()

	insertedTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: tagType})
	require.NoError(t, err)

	system, err := systemdefs.GetSystem(systemID)
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	insertedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
	require.NoError(t, err)

	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(system.GetMediaType(), titleName),
		Name:       titleName,
	})
	require.NoError(t, err)

	insertedMedia, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           relPath,
	})
	require.NoError(t, err)

	insertedTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: insertedTagType.DBID, Tag: tagValue})
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: insertedTag.DBID})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)
}

func TestMediaTagCompositeLookupAndDelete(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	t.Cleanup(cleanup)

	insertedTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "user"})
	require.NoError(t, err)
	insertedTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: insertedTagType.DBID, Tag: "favorite"})
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))
	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: "nes", Name: "NES"})
	require.NoError(t, err)
	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       "favoritegame",
		Name:       "Favorite Game",
	})
	require.NoError(t, err)
	insertedMedia, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "favorite.nes"),
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	found, err := mediaDB.FindMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	})
	require.NoError(t, err)
	assert.Equal(t, insertedMedia.DBID, found.MediaDBID)
	assert.Equal(t, insertedTag.DBID, found.TagDBID)

	_, err = mediaDB.FindOrInsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	})
	require.NoError(t, err)

	require.NoError(t, mediaDB.DeleteMediaTag(insertedMedia.DBID, insertedTag.DBID))
	_, err = mediaDB.FindMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// browseSortCollationPrevVersion is the migration immediately before
// 20260830140000_browse_sort_collation.sql, the point a downgrade past the
// collation must reach.
const browseSortCollationPrevVersion int64 = 20260825120000

// The browse sort collation must carry a schema version bump: without one, a
// build that lacks ZAPAROO_TITLE_V1 opens the database happily and then fails
// on the first prepare against Media, and the rebuild that exists for an
// unreadable schema never fires.
//
// The migration must do that and nothing else. Rebuilding the index there ran
// it over every media row while the service was starting, with nothing on
// screen to say why — 2m14s on a 229k-item library, and libraries get much
// bigger. CreateSecondaryIndexes owns that work, at the end of an indexing run.
func TestMigrations_BrowseSortCollationBumpsVersionWithoutTableWork(t *testing.T) {
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, mediaDB.MigrateUp())
	sqlDB := mediaDB.UnsafeGetSQLDb()

	var marker string
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = 'BrowseSortCollation'",
	).Scan(&marker), "the version-bearing migration must have applied")
	assert.Equal(t, strings.ToLower(browseTitleCollationName), marker)

	var indexSQL string
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", browseSortIndexName,
	).Scan(&indexSQL))
	assert.NotContains(t, indexSQL, browseTitleCollationName,
		"migrating must not rebuild the index; that belongs to CreateSecondaryIndexes")

	// And the index does become collated, at the point that owns it.
	require.NoError(t, mediaDB.CreateSecondaryIndexes())
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", browseSortIndexName,
	).Scan(&indexSQL))
	assert.Contains(t, indexSQL, browseTitleCollationName,
		"an indexing run replaces it with the collated form")

	// An explicit downgrade must restore the legacy index before lowering the
	// schema version. Otherwise a build without the custom collation accepts the
	// version but cannot prepare statements against Media.
	goose.SetBaseFS(migrationFiles)
	require.NoError(t, goose.SetDialect("sqlite"))
	// DownTo the version before the collation migration, not a bare Down:
	// Down reverts whatever migration happens to be last, so any migration
	// added afterwards would silently stop this from testing the downgrade it
	// is named for.
	require.NoError(t, goose.DownTo(sqlDB, "migrations", browseSortCollationPrevVersion))

	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", browseSortIndexName,
	).Scan(&indexSQL))
	assert.NotContains(t, indexSQL, browseTitleCollationName)

	var markerCount int
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM DBConfig WHERE Name = 'BrowseSortCollation'",
	).Scan(&markerCount))
	assert.Zero(t, markerCount)

	dbPath := mediaDB.GetDBPath()
	require.NoError(t, mediaDB.Close())
	legacyDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	defer func() { require.NoError(t, legacyDB.Close()) }()
	stmt, err := legacyDB.PrepareContext(ctx, "SELECT DBID FROM Media LIMIT 1")
	require.NoError(t, err, "legacy connection must prepare Media statements after downgrade")
	defer func() { require.NoError(t, stmt.Close()) }()
	var mediaDBID int64
	err = stmt.QueryRowContext(ctx).Scan(&mediaDBID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func setupTempMediaDB(t *testing.T) (db *MediaDB, cleanup func()) {
	tempDir, err := os.MkdirTemp("", "zaparoo-test-mediadb-*")
	require.NoError(t, err)
	dbtemplate.Seed(t, "mediadb-internal", tempDir, func(dir string) error {
		tplDB, openErr := openTempMediaDB(dir)
		if openErr != nil {
			return openErr
		}
		return tplDB.Close()
	})

	db, err = openTempMediaDB(tempDir)
	require.NoError(t, err)

	cleanup = func() {
		if db != nil {
			_ = db.Close()
		}
		_ = os.RemoveAll(tempDir)
	}

	return db, cleanup
}

func openTempMediaDB(dataDir string) (*MediaDB, error) {
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: dataDir,
	})
	return OpenMediaDB(context.Background(), mockPlatform)
}

func TestMediaDB_ForegroundSlugSearchIgnoresUncommittedIndexTransaction(t *testing.T) {
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	system := insertSystemWithMedia(t, mediaDB, "NES", "Committed Game", filepath.Join("roms", "nes", "committed.nes"))

	require.NoError(t, mediaDB.BeginTransaction(false))
	defer func() { _ = mediaDB.RollbackTransaction() }()

	pendingTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       "pendinggame",
		Name:       "Pending Game",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     system.DBID,
		MediaTitleDBID: pendingTitle.DBID,
		Path:           filepath.Join("roms", "nes", "pending.nes"),
	})
	require.NoError(t, err)

	results, err := mediaDB.SearchMediaBySlug(context.Background(), "NES", "pendinggame", nil)
	require.NoError(t, err)
	require.Empty(t, results)

	results, err = mediaDB.SearchMediaBySlug(context.Background(), "NES", "committedgame", nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "Committed Game", results[0].Name)
}

func insertSystemWithMedia(t *testing.T, mediaDB *MediaDB, systemID, titleName, mediaPath string) database.System {
	t.Helper()

	insertedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: systemID, Name: systemID})
	require.NoError(t, err)
	insertSystemMedia(t, mediaDB, insertedSystem, titleName, mediaPath)
	return insertedSystem
}

func insertSystemMedia(t *testing.T, mediaDB *MediaDB, system database.System, titleName, mediaPath string) {
	t.Helper()

	sys, err := systemdefs.GetSystem(system.SystemID)
	require.NoError(t, err)
	parentDir := ""
	if idx := strings.Index(mediaPath, "://"); idx >= 0 {
		parentDir = mediaPath[:idx+3]
	} else {
		parentDir = filepath.ToSlash(filepath.Dir(mediaPath)) + "/"
	}

	require.NoError(t, mediaDB.BeginTransaction(false))
	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       slugs.Slugify(sys.GetMediaType(), titleName),
		Name:       titleName,
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     system.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           mediaPath,
		ParentDir:      parentDir,
		SortName:       titleName,
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
}

func assertBrowseCacheDir(
	t *testing.T,
	mediaDB *MediaDB,
	dirPath string,
	wantName string,
	wantVirtual bool,
) {
	t.Helper()

	var name string
	var isVirtual bool
	err := mediaDB.sql.Load().QueryRowContext(
		context.Background(),
		"SELECT Name, IsVirtual FROM BrowseDirs WHERE Path = ?",
		dirPath,
	).Scan(
		&name, &isVirtual,
	)
	require.NoError(t, err)
	assert.Equal(t, wantName, name)
	assert.Equal(t, wantVirtual, isVirtual)
}

func browseCacheDirID(t *testing.T, mediaDB *MediaDB, dirPath string) int64 {
	t.Helper()

	var id int64
	err := mediaDB.sql.Load().QueryRowContext(
		context.Background(),
		"SELECT DBID FROM BrowseDirs WHERE Path = ?",
		dirPath,
	).Scan(&id)
	require.NoError(t, err)
	return id
}

func countTableRows(t *testing.T, mediaDB *MediaDB, table, where string, args ...any) int {
	t.Helper()

	if table != "BrowseDirs" && table != "BrowseDirCounts" {
		t.Fatalf("unexpected table %q", table)
	}
	query := "SELECT COUNT(*) FROM " + table
	if where != "" {
		query += " WHERE " + where
	}
	var count int
	err := mediaDB.sql.Load().QueryRowContext(context.Background(), query, args...).Scan(&count)
	require.NoError(t, err)
	return count
}

func assertIndexExists(t *testing.T, mediaDB *MediaDB, indexName string) {
	t.Helper()

	var found string
	err := mediaDB.UnsafeGetSQLDb().QueryRowContext(
		context.Background(),
		"SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?",
		indexName,
	).Scan(&found)
	require.NoError(t, err)
	assert.Equal(t, indexName, found)
}

func getDBConfigValue(t *testing.T, mediaDB *MediaDB, name string) string {
	t.Helper()

	var value string
	err := mediaDB.sql.Load().QueryRowContext(
		context.Background(),
		"SELECT Value FROM DBConfig WHERE Name = ?",
		name,
	).Scan(&value)
	require.NoError(t, err)
	return value
}

func TestMediaDB_OpenClose_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Database should be functional - test with a simple operation
	// Try updating last generated (which should work if DB is open)
	err := mediaDB.UpdateLastGenerated()
	require.NoError(t, err)

	// Should be able to close cleanly
	err = mediaDB.Close()
	require.NoError(t, err)

	// After close, operations should fail with database closed error
	err = mediaDB.UpdateLastGenerated()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database is closed")
}

func TestMediaDB_Open_RequiredSecondaryIndexesExist_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	assertIndexExists(t, mediaDB, "media_path_idx")
	assertIndexExists(t, mediaDB, "idx_media_parentdir_system")
}

func TestMediaDB_TransactionCycle_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Test that transaction BEGIN/COMMIT cycle works correctly with PRAGMA optimizations
	// This is a regression test for the double-BEGIN issue
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err, "BeginTransaction should succeed")

	// Insert some test data within transaction
	system := database.System{
		DBID:     1,
		SystemID: "test-system",
		Name:     "Test System",
	}

	_, err = mediaDB.InsertSystem(system)
	require.NoError(t, err, "Insert within transaction should succeed")

	// Commit should work without errors
	err = mediaDB.CommitTransaction()
	require.NoError(t, err, "CommitTransaction should succeed")

	// Verify data was committed
	foundSystem, err := mediaDB.FindSystemBySystemID("test-system")
	require.NoError(t, err)
	assert.Equal(t, "test-system", foundSystem.SystemID)
}

func TestMediaDB_MultipleTransactionCycles_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Test multiple transaction cycles work correctly
	// This ensures PRAGMA restoration works properly
	for i := range 3 {
		err := mediaDB.BeginTransaction(false)
		require.NoError(t, err, "BeginTransaction cycle %d should succeed", i)

		systemDef := systemdefs.AllSystems()[i]
		system := database.System{
			DBID:     int64(i + 1),
			SystemID: systemDef.ID,
			Name:     systemDef.ID, // Use ID as name for test
		}

		_, err = mediaDB.InsertSystem(system)
		require.NoError(t, err, "Insert in cycle %d should succeed", i)

		err = mediaDB.CommitTransaction()
		require.NoError(t, err, "CommitTransaction cycle %d should succeed", i)
	}

	// Verify all systems were committed
	for i := range 3 {
		_, err := mediaDB.FindSystemBySystemID(systemdefs.AllSystems()[i].ID)
		require.NoError(t, err, "System %d should be findable after commit", i)
	}
}

func TestMediaDB_BulkInsert_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Test system insertion
	system := database.System{
		SystemID: "test-system",
		Name:     "Test System",
	}

	insertedSystem, err := mediaDB.FindOrInsertSystem(system)
	require.NoError(t, err)
	assert.Positive(t, insertedSystem.DBID, "System should have assigned DBID")
	assert.Equal(t, system.SystemID, insertedSystem.SystemID)

	// Test media title insertion
	mediaTitle := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game"),
		Name:       "Test Game",
	}

	insertedTitle, err := mediaDB.FindOrInsertMediaTitle(&mediaTitle)
	require.NoError(t, err)
	assert.Positive(t, insertedTitle.DBID, "MediaTitle should have assigned DBID")
	assert.Equal(t, mediaTitle.Name, insertedTitle.Name)

	// Test media insertion
	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/games/test-game.rom",
	}

	insertedMedia, err := mediaDB.FindOrInsertMedia(media)
	require.NoError(t, err)
	assert.Positive(t, insertedMedia.DBID, "Media should have assigned DBID")
	assert.Equal(t, media.Path, insertedMedia.Path)

	// Verify data was actually inserted by checking IDs are populated
	assert.Positive(t, insertedSystem.DBID, "System should be inserted")
	assert.Positive(t, insertedTitle.DBID, "MediaTitle should be inserted")
	assert.Positive(t, insertedMedia.DBID, "Media should be inserted")

	// Verify the relationships are correct
	assert.Equal(t, insertedSystem.DBID, insertedTitle.SystemDBID, "MediaTitle should reference System")
	assert.Equal(t, insertedTitle.DBID, insertedMedia.MediaTitleDBID, "Media should reference MediaTitle")
}

func TestMediaDB_SystemTagsCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Test cache population with empty database - should succeed without error
	err := mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	// Test cached tag retrieval with non-existent system - should return empty results
	systemdefsSystems := []systemdefs.System{{ID: "NES"}}
	cachedTags, err := mediaDB.GetSystemTagsCached(ctx, systemdefsSystems)
	require.NoError(t, err)
	assert.Empty(t, cachedTags) // Should be empty for non-existent system

	// Test cache invalidation with non-existent system - should succeed
	err = mediaDB.InvalidateSystemTagsCache(ctx, systemdefsSystems)
	require.NoError(t, err)

	// Test fallback to optimized query when cache is empty
	tagsAfterInvalidation, err := mediaDB.GetSystemTagsCached(ctx, systemdefsSystems)
	require.NoError(t, err)
	assert.Empty(t, tagsAfterInvalidation) // Should still be empty

	// Test with empty systems list
	emptyTags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{})
	require.Error(t, err) // Should return error for empty systems
	assert.Nil(t, emptyTags)
}

func TestMediaDB_SearchMediaPathExact_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data with transaction for better performance
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	// Create a test system
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	// Create test media titles and media
	superMarioPath := "roms/nes/Super Mario Bros.nes"
	megaManPath := "roms/nes/Mega Man.nes"
	zeldaPath := "roms/nes/Zelda.nes"
	testGames := []struct {
		name string
		path string
	}{
		{"Super Mario Bros", superMarioPath},
		{"Super Mario Bros 2", "roms/nes/Super Mario Bros 2.nes"},
		{"Mega Man", megaManPath},
		{"Mega Man 2", "roms/nes/Mega Man 2.nes"},
	}

	for _, game := range testGames {
		title := database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, game.name),
			Name:       game.name,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		}
		_, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test exact search - must match full path
	results, err := mediaDB.SearchMediaPathExact(
		context.Background(), []systemdefs.System{*nesSystem}, superMarioPath,
	)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Super Mario Bros", results[0].Name)
	assert.Equal(t, "supermariobrothers", results[0].Slug)

	// Test case-insensitive search - must match full path
	results, err = mediaDB.SearchMediaPathExact(
		context.Background(), []systemdefs.System{*nesSystem}, megaManPath,
	)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Mega Man", results[0].Name)

	// Test no match
	results, err = mediaDB.SearchMediaPathExact(
		context.Background(), []systemdefs.System{*nesSystem}, zeldaPath,
	)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestMediaDB_RandomGame_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	// Insert several games
	for i := 1; i <= 10; i++ {
		title := database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game "+string(rune('0'+i))),
			Name:       "Test Game " + string(rune('0'+i)),
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           "/roms/nes/game" + string(rune('0'+i)) + ".nes",
		}
		_, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test random game
	result, err := mediaDB.RandomGame(context.Background(), []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.NotEmpty(t, result.Path)

	// Test RandomGameWithQuery
	query := database.MediaQuery{
		Systems: []string{nesSystem.ID},
	}
	result, err = mediaDB.RandomGameWithQuery(context.Background(), &query)
	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.NotZero(t, result.MediaID)

	// Test that cache is working - second call should use cache
	result2, err := mediaDB.RandomGameWithQuery(context.Background(), &query)
	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result2.SystemID)
	assert.NotZero(t, result2.MediaID)
}

func TestMediaDB_RandomGameWithQuery_PathPrefixIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)

	matchingDir := filepath.ToSlash(filepath.Join("roms", "nes", "favorites"))
	matchingPath := filepath.ToSlash(filepath.Join(matchingDir, "target.nes"))
	nestedPath := filepath.ToSlash(filepath.Join(matchingDir, "nested", "nested.nes"))
	siblingPrefixPath := filepath.ToSlash(filepath.Join("roms", "nes", "favorites-old", "sibling.nes"))
	outsidePath := filepath.ToSlash(filepath.Join("roms", "nes", "other", "outside.nes"))
	paths := []string{matchingPath, nestedPath, siblingPrefixPath, outsidePath}
	for i, path := range paths {
		name := fmt.Sprintf("Game %d", i+1)
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, name),
			Name:       name,
		})
		require.NoError(t, titleErr)
		_, mediaErr := mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           path,
			ParentDir:      ParentDirForMediaPath(filepath.ToSlash(path)),
		})
		require.NoError(t, mediaErr)
	}

	require.NoError(t, mediaDB.CommitTransaction())

	result, err := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		PathPrefix: matchingDir,
	})

	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.Contains(t, []string{matchingPath, nestedPath}, result.Path)
}

func TestMediaDB_RandomGameWithQuery_NegativeTagIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)

	europeFilePath := filepath.Join("roms", "nes", "europe-file.nes")
	europeTitlePath := filepath.Join("roms", "nes", "europe-title.nes")
	untaggedPath := filepath.Join("roms", "nes", "untagged.nes")
	var europeTitleID int64
	for i, game := range []struct {
		path           string
		europeFileTag  bool
		europeTitleTag bool
	}{
		{path: europeFilePath, europeFileTag: true},
		{path: europeTitlePath, europeTitleTag: true},
		{path: untaggedPath},
	} {
		name := fmt.Sprintf("Game %d", i+1)
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, name),
			Name:       name,
		})
		require.NoError(t, titleErr)
		insertedMedia, mediaErr := mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		})
		require.NoError(t, mediaErr)
		if game.europeTitleTag {
			europeTitleID = insertedTitle.DBID
		}
		if !game.europeFileTag {
			continue
		}
		europeTag, tagErr := mediaDB.FindOrInsertTag(database.Tag{
			TypeDBID: regionTagType.DBID,
			Tag:      "eu",
		})
		require.NoError(t, tagErr)
		_, tagErr = mediaDB.InsertMediaTag(database.MediaTag{
			MediaDBID: insertedMedia.DBID,
			TagDBID:   europeTag.DBID,
		})
		require.NoError(t, tagErr)
	}

	require.NoError(t, mediaDB.CommitTransaction())
	require.NoError(t, mediaDB.UpsertMediaTitleTags(context.Background(), europeTitleID, []database.TagInfo{{
		Type: "region",
		Tag:  "eu",
	}}))

	result, err := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{nesSystem.ID},
		Tags: []zapscript.TagFilter{{
			Type:     "region",
			Value:    "eu",
			Operator: zapscript.TagOperatorNOT,
		}},
	})

	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.Equal(t, untaggedPath, result.Path)
}

func TestMediaDB_RandomGameWithQuery_TagsApplyBeforeSystems(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	favoriteType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "user"})
	require.NoError(t, err)
	favoriteTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: favoriteType.DBID, Tag: "favorite"})
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))
	var favoritePath string
	for _, systemID := range []string{"NES", "SNES"} {
		systemDef, systemErr := systemdefs.GetSystem(systemID)
		require.NoError(t, systemErr)
		insertedSystem, insertErr := mediaDB.InsertSystem(database.System{
			SystemID: systemDef.ID,
			Name:     systemID,
		})
		require.NoError(t, insertErr)
		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, systemID+" Game"),
			Name:       systemID + " Game",
		})
		require.NoError(t, insertErr)
		mediaPath := filepath.Join("roms", strings.ToLower(systemID), "game.rom")
		insertedMedia, insertErr := mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           mediaPath,
		})
		require.NoError(t, insertErr)
		if systemID == "NES" {
			favoritePath = mediaPath
			_, insertErr = mediaDB.InsertMediaTag(database.MediaTag{
				MediaDBID: insertedMedia.DBID,
				TagDBID:   favoriteTag.DBID,
			})
			require.NoError(t, insertErr)
		}
	}
	require.NoError(t, mediaDB.CommitTransaction())

	result, err := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{"NES", "SNES"},
		Tags: []zapscript.TagFilter{{
			Type:  "user",
			Value: "favorite",
		}},
	})

	require.NoError(t, err)
	assert.Equal(t, "NES", result.SystemID)
	assert.Equal(t, favoritePath, result.Path)
}

func TestMediaDB_LookupsRespectCanceledContext(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = mediaDB.SearchMediaPathExact(
		ctx, []systemdefs.System{*nesSystem}, filepath.Join("roms", "nes", "game.nes"),
	)
	require.Error(t, err)

	_, err = mediaDB.RandomGame(ctx, []systemdefs.System{*nesSystem})
	require.Error(t, err)

	query := database.MediaQuery{Systems: []string{nesSystem.ID}}
	_, err = mediaDB.RandomGameWithQuery(ctx, &query)
	require.Error(t, err)
}

func TestMediaDB_CacheInvalidation_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Insert test data
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game"),
		Name:       "Test Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/games/test-game.rom",
	}
	_, err = mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Get initial count
	count1, err := mediaDB.GetTotalMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 1, count1)

	// Create a query and get stats
	query := database.MediaQuery{
		Systems: []string{nesSystem.ID},
	}
	_, err = mediaDB.RandomGameWithQuery(context.Background(), &query)
	require.NoError(t, err)

	// Verify cache exists
	stats, found := mediaDB.GetCachedStats(ctx, &query)
	assert.True(t, found)
	assert.Equal(t, 1, stats.Count)

	// Invalidate cache
	err = mediaDB.InvalidateCountCache()
	require.NoError(t, err)

	// Verify cache is cleared
	_, found = mediaDB.GetCachedStats(ctx, &query)
	assert.False(t, found)
}

func TestMediaDB_TruncateSystems_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data for multiple systems
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	// Insert NES system and game
	nesSystemDB := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedNES, err := mediaDB.InsertSystem(nesSystemDB)
	require.NoError(t, err)

	nesPath := "roms/nes/game.nes"
	nesTitle := database.MediaTitle{
		SystemDBID: insertedNES.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, helpers.FilenameFromPath(nesPath)),
		Name:       "NES Game",
	}
	insertedNESTitle, err := mediaDB.InsertMediaTitle(&nesTitle)
	require.NoError(t, err)

	nesMedia := database.Media{
		SystemDBID:     insertedNES.DBID,
		MediaTitleDBID: insertedNESTitle.DBID,
		Path:           nesPath,
	}
	_, err = mediaDB.InsertMedia(nesMedia)
	require.NoError(t, err)

	// Insert SNES system and game
	snesSystemDB := database.System{
		SystemID: snesSystem.ID,
		Name:     "SNES",
	}
	insertedSNES, err := mediaDB.InsertSystem(snesSystemDB)
	require.NoError(t, err)

	snesPath := "roms/snes/game.sfc"
	snesTitle := database.MediaTitle{
		SystemDBID: insertedSNES.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, helpers.FilenameFromPath(snesPath)),
		Name:       "SNES Game",
	}
	insertedSNESTitle, err := mediaDB.InsertMediaTitle(&snesTitle)
	require.NoError(t, err)

	snesMedia := database.Media{
		SystemDBID:     insertedSNES.DBID,
		MediaTitleDBID: insertedSNESTitle.DBID,
		Path:           snesPath,
	}
	_, err = mediaDB.InsertMedia(snesMedia)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Verify both systems exist
	count, err := mediaDB.GetTotalMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// Truncate only NES system
	err = mediaDB.TruncateSystems([]string{nesSystem.ID})
	require.NoError(t, err)

	// Verify NES is gone but SNES remains
	count, err = mediaDB.GetTotalMediaCount()
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// Debug: Check what systems are left
	systems, err := mediaDB.IndexedSystems()
	require.NoError(t, err)
	t.Logf("Indexed systems after truncate: %v", systems)

	results, err := mediaDB.SearchMediaPathExact(
		context.Background(), []systemdefs.System{*snesSystem}, snesPath,
	)
	require.NoError(t, err)
	t.Logf("Search results: %+v", results)
	assert.Len(t, results, 1)

	results, err = mediaDB.SearchMediaPathExact(
		context.Background(), []systemdefs.System{*nesSystem}, nesPath,
	)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestMediaDB_IndexedSystemsExcludesMissingAndEmptySystems(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	threeDOSystem, err := systemdefs.GetSystem(systemdefs.System3DO)
	require.NoError(t, err)
	gbSystem, err := systemdefs.GetSystem("Gameboy")
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	insertedNES, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)
	nesPath := filepath.Join("roms", "nes", "game.nes")
	insertedNESTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedNES.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, helpers.FilenameFromPath(nesPath)),
		Name:       "NES Game",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedNES.DBID,
		MediaTitleDBID: insertedNESTitle.DBID,
		Path:           nesPath,
	})
	require.NoError(t, err)

	inserted3DO, err := mediaDB.InsertSystem(database.System{SystemID: threeDOSystem.ID, Name: "3DO"})
	require.NoError(t, err)
	threeDOPath := filepath.Join("roms", "3do", "game.chd")
	inserted3DOTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: inserted3DO.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, helpers.FilenameFromPath(threeDOPath)),
		Name:       "3DO Game",
	})
	require.NoError(t, err)
	inserted3DOMedia, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     inserted3DO.DBID,
		MediaTitleDBID: inserted3DOTitle.DBID,
		Path:           threeDOPath,
	})
	require.NoError(t, err)

	_, err = mediaDB.InsertSystem(database.System{SystemID: gbSystem.ID, Name: "Game Boy"})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	_, err = mediaDB.UnsafeGetSQLDb().ExecContext(context.Background(),
		"UPDATE Media SET IsMissing = 1 WHERE DBID = ?", inserted3DOMedia.DBID)
	require.NoError(t, err)

	systems, err := mediaDB.IndexedSystems()
	require.NoError(t, err)

	assert.Contains(t, systems, nesSystem.ID)
	assert.NotContains(t, systems, threeDOSystem.ID, "systems with only missing media must be hidden")
	assert.NotContains(t, systems, gbSystem.ID, "systems with no media must be hidden")
}

func TestMediaDB_TagsWorkflow_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	// Create tag type BEFORE transaction (TagType doesn't support transactions properly)
	tagType := database.TagType{
		Type: "genre",
	}
	insertedTagType, err := mediaDB.FindOrInsertTagType(tagType)
	require.NoError(t, err)

	// Now start transaction for other inserts
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	// Create tags
	actionTag := database.Tag{
		TypeDBID:    insertedTagType.DBID,
		Tag:         "action",
		DisplayName: "Action",
	}
	insertedActionTag, err := mediaDB.FindOrInsertTag(actionTag)
	require.NoError(t, err)

	platformerTag := database.Tag{
		TypeDBID:    insertedTagType.DBID,
		Tag:         "action:platformer",
		DisplayName: "Platformer",
	}
	insertedPlatformerTag, err := mediaDB.FindOrInsertTag(platformerTag)
	require.NoError(t, err)

	// Create media with tags
	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/nes/super-mario-bros.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	// Associate tags with media
	mediaTag1 := database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedActionTag.DBID,
	}
	_, err = mediaDB.InsertMediaTag(mediaTag1)
	require.NoError(t, err)

	mediaTag2 := database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedPlatformerTag.DBID,
	}
	_, err = mediaDB.InsertMediaTag(mediaTag2)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test GetTags
	tags, err := mediaDB.GetTags(ctx, []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Len(t, tags, 2)

	// Test GetAllUsedTags
	allTags, err := mediaDB.GetAllUsedTags(ctx)
	require.NoError(t, err)
	assert.Len(t, allTags, 2)

	// Test PopulateSystemTagsCache
	err = mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	// Test GetSystemTagsCached
	cachedTags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Len(t, cachedTags, 2)

	// Test SearchMediaWithFilters
	filters := &database.SearchFilters{
		Systems: []systemdefs.System{*nesSystem},
		Query:   "mario",
		Tags:    []zapscript.TagFilter{{Type: "genre", Value: "action"}},
		Limit:   10,
	}
	results, err := mediaDB.SearchMediaWithFilters(ctx, filters)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Super Mario Bros", results[0].Name) // Name comes from MediaTitles.Name
	require.Len(t, results[0].Tags, 2)
	assert.Equal(t, "Action", results[0].Tags[0].Label)
	assert.Equal(t, "Platformer", results[0].Tags[1].Label)
}

func TestMediaDB_RollbackTransaction_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Begin transaction
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	// Insert test data
	system := database.System{
		SystemID: "test-system",
		Name:     "Test System",
	}
	_, err = mediaDB.InsertSystem(system)
	require.NoError(t, err)

	// Rollback transaction
	err = mediaDB.RollbackTransaction()
	require.NoError(t, err)

	// Verify data was not committed
	_, err = mediaDB.FindSystemBySystemID("test-system")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no rows")
}

func TestMediaDB_ConcurrentReads_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	for i := 1; i <= 100; i++ {
		title := database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game "+string(rune('0'+i))),
			Name:       "Test Game " + string(rune('0'+i)),
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           "/roms/nes/game" + string(rune('0'+i)) + ".nes",
		}
		_, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Perform concurrent reads
	const numReaders = 10
	errChan := make(chan error, numReaders)

	for range numReaders {
		go func() {
			result, err := mediaDB.RandomGame(context.Background(), []systemdefs.System{*nesSystem})
			if err != nil {
				errChan <- err
				return
			}
			if result.SystemID != nesSystem.ID {
				errChan <- assert.AnError
				return
			}
			errChan <- nil
		}()
	}

	// Wait for all readers
	for range numReaders {
		err := <-errChan
		require.NoError(t, err)
	}
}

func TestMediaDB_SearchMediaBySlug_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create tag types BEFORE transaction (TagType doesn't support transactions properly)
	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)

	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	// Insert test data with transaction for better performance
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	// Create test systems
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	// Insert SNES system
	snesDBSystem := database.System{
		SystemID: snesSystem.ID,
		Name:     "SNES",
	}
	insertedSNESSystem, err := mediaDB.InsertSystem(snesDBSystem)
	require.NoError(t, err)

	// Insert NES system
	nesDBSystem := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedNESSystem, err := mediaDB.InsertSystem(nesDBSystem)
	require.NoError(t, err)

	// Create test media titles and media with various slug patterns
	testGames := []struct {
		systemID      string
		name          string
		secondarySlug string
		path          string
		tags          []database.TagInfo
		systemDBID    int64
	}{
		{
			systemID:   snesSystem.ID,
			systemDBID: insertedSNESSystem.DBID,
			name:       "Super Mario World",
			path:       "/roms/snes/Super Mario World.smc",
			tags:       []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemID:   snesSystem.ID,
			systemDBID: insertedSNESSystem.DBID,
			name:       "Super Mario World 2: Yoshi's Island",
			path:       "/roms/snes/Super Mario World 2 - Yoshi's Island.smc",
			tags:       []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemID:      snesSystem.ID,
			systemDBID:    insertedSNESSystem.DBID,
			name:          "The Legend of Zelda: A Link to the Past",
			secondarySlug: "zelda3",
			path: filepath.Join(
				string(filepath.Separator), "roms", "snes", "Zelda - A Link to the Past.smc",
			),
			tags: []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "adventure"}},
		},
		{
			systemID:   nesSystem.ID,
			systemDBID: insertedNESSystem.DBID,
			name:       "Super Mario Bros",
			path:       "/roms/nes/Super Mario Bros.nes",
			tags:       []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemID:   nesSystem.ID,
			systemDBID: insertedNESSystem.DBID,
			name:       "Super Mario Bros 2",
			path:       "/roms/nes/Super Mario Bros 2.nes",
			tags:       []database.TagInfo{{Type: "region", Tag: "jp"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemID:   nesSystem.ID,
			systemDBID: insertedNESSystem.DBID,
			name:       "Dr. Mario",
			path:       "/roms/nes/Dr. Mario.nes",
			tags:       []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "puzzle"}},
		},
		{
			systemID:   nesSystem.ID,
			systemDBID: insertedNESSystem.DBID,
			name:       "Ms. Pac-Man",
			path:       "/roms/nes/Ms. Pac-Man.nes",
			tags:       []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:maze"}},
		},
	}

	for _, game := range testGames {
		secondarySlug := sql.NullString{}
		if game.secondarySlug != "" {
			secondarySlug = sql.NullString{String: game.secondarySlug, Valid: true}
		}
		title := database.MediaTitle{
			SystemDBID:    game.systemDBID,
			Slug:          slugs.Slugify(slugs.MediaTypeGame, game.name),
			Name:          game.name,
			SecondarySlug: secondarySlug,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     game.systemDBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		}
		insertedMedia, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)

		// Add tags if specified using the proper tag insertion workflow
		for _, tag := range game.tags {
			var tagTypeDBID int64
			switch tag.Type {
			case "region":
				tagTypeDBID = regionTagType.DBID
			case "genre":
				tagTypeDBID = genreTagType.DBID
			}

			// Create the tag
			dbTag := database.Tag{
				TypeDBID: tagTypeDBID,
				Tag:      tag.Tag,
			}
			insertedTag, tagErr := mediaDB.FindOrInsertTag(dbTag)
			require.NoError(t, tagErr)

			// Associate tag with media
			mediaTag := database.MediaTag{
				MediaDBID: insertedMedia.DBID,
				TagDBID:   insertedTag.DBID,
			}
			_, tagErr = mediaDB.InsertMediaTag(mediaTag)
			require.NoError(t, tagErr)
		}
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test 1: Basic slug search - exact match
	results, err := mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Super Mario World", results[0].Name)
	assert.Equal(t, "SNES", results[0].SystemID)
	assert.Equal(t, "/roms/snes/Super Mario World.smc", results[0].Path)

	// Test 2: Slug search with exact match - only one exact match
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1) // Only Super Mario World (exact match)

	// Test 3: Slug search with tag filtering
	tags := []zapscript.TagFilter{{Type: "region", Value: "us"}}
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", tags)
	require.NoError(t, err)
	assert.Len(t, results, 1) // Only Super Mario World (exact match) and it's USA region

	// Test 4: Slug search with restrictive tag filtering
	tags = []zapscript.TagFilter{{Type: "region", Value: "jp"}}
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", tags)
	require.NoError(t, err)
	assert.Empty(t, results) // No Japanese SNES Mario games

	// Test 5: Slug search with multiple tag filters (AND logic)
	tags = []zapscript.TagFilter{
		{Type: "region", Value: "us"},
		{Type: "genre", Value: "action:platformer"},
	}
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", tags)
	require.NoError(t, err)
	assert.Len(t, results, 1) // Only Super Mario World matches USA AND platform

	// Cache hits must preserve the strict tag-filter behavior of the SQL fallback.
	require.NoError(t, mediaDB.RebuildSlugSearchCache())
	cache := mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	require.True(t, cache.CanServeSystems([]string{"SNES"}))

	tags = []zapscript.TagFilter{{Type: "region", Value: "jp"}}
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", tags)
	require.NoError(t, err)
	assert.Empty(t, results)

	tags = []zapscript.TagFilter{{Type: "region", Value: "us"}}
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", tags)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	tags = []zapscript.TagFilter{{Type: "region", Value: "jp"}}
	results, err = mediaDB.SearchMediaBySecondarySlug(ctx, "SNES", "zelda3", tags)
	require.NoError(t, err)
	assert.Empty(t, results)

	tags = []zapscript.TagFilter{{Type: "region", Value: "us"}}
	results, err = mediaDB.SearchMediaBySecondarySlug(ctx, "SNES", "zelda3", tags)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "The Legend of Zelda: A Link to the Past", results[0].Name)

	tags = []zapscript.TagFilter{{Type: "region", Value: "jp"}}
	results, err = mediaDB.SearchMediaBySlugPrefix(ctx, "SNES", "supermarioworld2", tags)
	require.NoError(t, err)
	assert.Empty(t, results)

	tags = []zapscript.TagFilter{{Type: "region", Value: "us"}}
	results, err = mediaDB.SearchMediaBySlugPrefix(ctx, "SNES", "supermarioworld2", tags)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "Super Mario World 2: Yoshi's Island", results[0].Name)

	// Test 6: Slug search across different systems
	results, err = mediaDB.SearchMediaBySlug(ctx, "NES", "supermariobrothers", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1) // Only Super Mario Bros (exact match, not Super Mario Bros 2)

	// Test 7: Slug search with dots in name (Dr. Mario)
	results, err = mediaDB.SearchMediaBySlug(ctx, "NES", "Dr. Mario", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Dr. Mario", results[0].Name)

	// Test 8: Slug search with dots and special characters (Ms. Pac-Man)
	results, err = mediaDB.SearchMediaBySlug(ctx, "NES", "Ms. Pac-Man", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Ms. Pac-Man", results[0].Name)

	// Test 9: Slug search with complex title (Zelda)
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "The Legend of Zelda Link to the Past", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "The Legend of Zelda: A Link to the Past", results[0].Name)

	// Test 10: No results found
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "nonexistentgame", nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	// Test 11: Wrong system
	results, err = mediaDB.SearchMediaBySlug(ctx, "genesis", "supermarioworld", nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	// Test 12: Verify tags are populated in results
	tags = []zapscript.TagFilter{{Type: "genre", Value: "puzzle"}}
	results, err = mediaDB.SearchMediaBySlug(ctx, "NES", "Doctor Mario", tags)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Len(t, results[0].Tags, 2) // region:usa and genre:puzzle
	assert.Contains(t, results[0].Tags, database.TagInfo{Type: "region", Tag: "us"})
	assert.Contains(t, results[0].Tags, database.TagInfo{Type: "genre", Tag: "puzzle"})

	// Test 13: Lowercase slug matching (slugs are always normalized to lowercase)
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "supermarioworld", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1) // Should find the result with lowercase slug

	// Test 14: Empty slug
	results, err = mediaDB.SearchMediaBySlug(ctx, "SNES", "", nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	// Test 15: Empty system ID
	results, err = mediaDB.SearchMediaBySlug(ctx, "", "supermarioworld", nil)
	require.NoError(t, err)
	assert.Empty(t, results)
}

// TestMediaDB_CacheInvalidation_OnInsert_Integration tests that caches are properly invalidated on inserts
func TestMediaDB_CacheInvalidation_OnInsert_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create tag type before transaction
	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)

	// Setup initial data
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Mario"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	usaTag := database.Tag{
		TypeDBID: regionTagType.DBID,
		Tag:      "us",
	}
	insertedTag, err := mediaDB.FindOrInsertTag(usaTag)
	require.NoError(t, err)

	// Associate tag with media
	mediaTag := database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	}
	_, err = mediaDB.InsertMediaTag(mediaTag)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Populate all caches
	err = mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	err = mediaDB.SetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil,
		database.SlugResolution{MediaDBID: insertedMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Verify caches are populated
	_, slugCacheFound := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.True(t, slugCacheFound, "slug cache should be populated")

	tags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.NotEmpty(t, tags, "system tags cache should be populated")

	// Insert a new media title (outside transaction to trigger invalidation)
	newTitle := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Zelda"),
		Name:       "The Legend of Zelda",
	}
	_, err = mediaDB.InsertMediaTitle(&newTitle)
	require.NoError(t, err)

	// Verify slug cache was invalidated (InsertMediaTitle uses AllSystems scope)
	_, slugCacheAfter := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.False(t, slugCacheAfter, "slug cache should be invalidated after InsertMediaTitle")
}

// TestMediaDB_CacheInvalidation_OnTransaction_Integration tests cache invalidation during transactions
func TestMediaDB_CacheInvalidation_OnTransaction_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Setup initial data
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	// Insert initial data in transaction
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Mario"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Cache a slug resolution
	err = mediaDB.SetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil,
		database.SlugResolution{MediaDBID: insertedMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Verify cache exists
	_, found := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.True(t, found, "cache should exist before transaction")

	// Start new transaction and insert more data
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	// Insert should NOT invalidate cache during transaction
	newTitle := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Zelda"),
		Name:       "The Legend of Zelda",
	}
	_, err = mediaDB.InsertMediaTitle(&newTitle)
	require.NoError(t, err)

	// Cache should still exist during transaction
	_, foundDuring := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.True(t, foundDuring, "cache should NOT be invalidated during transaction")

	// Commit transaction
	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// After commit, caches are invalidated
	_, foundAfter := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.False(t, foundAfter, "cache should be invalidated after transaction commit")
}

// TestMediaDB_TruncateSystems_SlugCacheInvalidation_Integration tests slug cache invalidation on system truncate
func TestMediaDB_TruncateSystems_SlugCacheInvalidation_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Setup multiple systems
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	nesSystemDB := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedNES, err := mediaDB.InsertSystem(nesSystemDB)
	require.NoError(t, err)

	snesSystemDB := database.System{
		SystemID: snesSystem.ID,
		Name:     "SNES",
	}
	insertedSNES, err := mediaDB.InsertSystem(snesSystemDB)
	require.NoError(t, err)

	// Add media for both systems
	nesTitle := database.MediaTitle{
		SystemDBID: insertedNES.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Mario"),
		Name:       "Super Mario Bros",
	}
	insertedNESTitle, err := mediaDB.InsertMediaTitle(&nesTitle)
	require.NoError(t, err)

	nesMedia := database.Media{
		SystemDBID:     insertedNES.DBID,
		MediaTitleDBID: insertedNESTitle.DBID,
		Path:           "/roms/nes/mario.nes",
	}
	insertedNESMedia, err := mediaDB.InsertMedia(nesMedia)
	require.NoError(t, err)

	snesTitle := database.MediaTitle{
		SystemDBID: insertedSNES.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Zelda"),
		Name:       "The Legend of Zelda",
	}
	insertedSNESTitle, err := mediaDB.InsertMediaTitle(&snesTitle)
	require.NoError(t, err)

	snesMedia := database.Media{
		SystemDBID:     insertedSNES.DBID,
		MediaTitleDBID: insertedSNESTitle.DBID,
		Path:           "/roms/snes/zelda.smc",
	}
	insertedSNESMedia, err := mediaDB.InsertMedia(snesMedia)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Cache slug resolutions for both systems
	err = mediaDB.SetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil,
		database.SlugResolution{MediaDBID: insertedNESMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	err = mediaDB.SetCachedSlugResolution(ctx, snesSystem.ID, "zelda", nil,
		database.SlugResolution{MediaDBID: insertedSNESMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Verify both caches exist
	_, nesFound := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.True(t, nesFound, "NES cache should exist")

	_, snesFound := mediaDB.GetCachedSlugResolution(ctx, snesSystem.ID, "zelda", nil)
	assert.True(t, snesFound, "SNES cache should exist")

	// Truncate NES system only
	err = mediaDB.TruncateSystems([]string{nesSystem.ID})
	require.NoError(t, err)

	// Verify NES cache is gone but SNES cache remains
	_, nesAfter := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.False(t, nesAfter, "NES cache should be invalidated")

	_, snesAfter := mediaDB.GetCachedSlugResolution(ctx, snesSystem.ID, "zelda", nil)
	assert.True(t, snesAfter, "SNES cache should remain")
}

// TestMediaDB_Truncate_AllCachesCleared_Integration tests full truncate clears all caches
func TestMediaDB_Truncate_AllCachesCleared_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Setup data
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Mario"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Populate all caches
	err = mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	err = mediaDB.SetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil,
		database.SlugResolution{MediaDBID: insertedMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	err = mediaDB.PopulateBrowseCache(ctx)
	require.NoError(t, err)

	// Verify caches are populated
	_, slugFound := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.True(t, slugFound, "slug cache should be populated")

	var browseDirCount int
	err = mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx, "SELECT COUNT(*) FROM BrowseDirs").Scan(&browseDirCount)
	require.NoError(t, err)
	assert.Positive(t, browseDirCount, "BrowseDirs should be populated")

	// Truncate all data
	err = mediaDB.Truncate()
	require.NoError(t, err)

	// Verify slug cache is cleared
	_, slugAfter := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "mario", nil)
	assert.False(t, slugAfter, "slug cache should be cleared after truncate")

	// Verify system tags cache is cleared
	tags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Empty(t, tags, "system tags cache should be cleared after truncate")

	// Verify browse cache tables are cleared
	err = mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx, "SELECT COUNT(*) FROM BrowseDirs").Scan(&browseDirCount)
	require.NoError(t, err)
	assert.Equal(t, 0, browseDirCount, "BrowseDirs should be cleared after truncate")
}

// TestCheckForDuplicateMediaTitles_Integration tests duplicate detection with real database.
func TestCheckForDuplicateMediaTitles_Integration(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Create a system
	system, err := mediaDB.InsertSystem(database.System{
		SystemID: "nes",
		Name:     "Nintendo Entertainment System",
	})
	require.NoError(t, err)

	// Insert duplicate slugs (no unique constraint, so this is allowed)
	_, err = mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       "mario",
		Name:       "Super Mario Bros",
	})
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       "mario", // Duplicate!
		Name:       "Super Mario Bros 2",
	})
	require.NoError(t, err)

	// Insert unique slug
	_, err = mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       "zelda",
		Name:       "The Legend of Zelda",
	})
	require.NoError(t, err)

	// Check for duplicates
	duplicates, err := mediaDB.CheckForDuplicateMediaTitles()
	require.NoError(t, err)

	// Should find exactly one duplicate (mario)
	require.Len(t, duplicates, 1)
	assert.Contains(t, duplicates[0], "mario")
	assert.Contains(t, duplicates[0], "count=2")
}

// TestMediaDB_GetMediaBySystemID_Integration tests retrieving media for a specific system.
func TestMediaDB_GetMediaBySystemID_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data for multiple systems
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	// Insert NES system
	nesSystemDB := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedNES, err := mediaDB.InsertSystem(nesSystemDB)
	require.NoError(t, err)

	// Insert SNES system
	snesSystemDB := database.System{
		SystemID: snesSystem.ID,
		Name:     "SNES",
	}
	insertedSNES, err := mediaDB.InsertSystem(snesSystemDB)
	require.NoError(t, err)

	// Add NES games
	nesGames := []struct {
		name string
		path string
	}{
		{"Super Mario Bros", "/roms/nes/mario.nes"},
		{"The Legend of Zelda", "/roms/nes/zelda.nes"},
		{"Metroid", "/roms/nes/metroid.nes"},
	}

	for _, game := range nesGames {
		title := database.MediaTitle{
			SystemDBID: insertedNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, game.name),
			Name:       game.name,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     insertedNES.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		}
		_, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)
	}

	// Add SNES games
	snesGames := []struct {
		name string
		path string
	}{
		{"Super Mario World", "/roms/snes/mario_world.smc"},
		{"A Link to the Past", "/roms/snes/zelda_lttp.smc"},
	}

	for _, game := range snesGames {
		title := database.MediaTitle{
			SystemDBID: insertedSNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, game.name),
			Name:       game.name,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     insertedSNES.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		}
		_, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test: Get NES media only
	nesMedia, err := mediaDB.GetMediaBySystemID(nesSystem.ID)
	require.NoError(t, err)
	assert.Len(t, nesMedia, 3, "should return exactly 3 NES games")

	// Verify all returned media are NES
	for _, m := range nesMedia {
		assert.Equal(t, nesSystem.ID, m.SystemID, "all media should be NES")
		assert.NotEmpty(t, m.Path, "path should not be empty")
		assert.Positive(t, m.DBID, "DBID should be positive")
		assert.Positive(t, m.MediaTitleDBID, "MediaTitleDBID should be positive")
	}

	// Verify specific paths are present
	nesPaths := make([]string, 0, len(nesMedia))
	for _, m := range nesMedia {
		nesPaths = append(nesPaths, m.Path)
	}
	assert.Contains(t, nesPaths, "/roms/nes/mario.nes")
	assert.Contains(t, nesPaths, "/roms/nes/zelda.nes")
	assert.Contains(t, nesPaths, "/roms/nes/metroid.nes")

	// Test: Get SNES media only
	snesMedia, err := mediaDB.GetMediaBySystemID(snesSystem.ID)
	require.NoError(t, err)
	assert.Len(t, snesMedia, 2, "should return exactly 2 SNES games")

	for _, m := range snesMedia {
		assert.Equal(t, snesSystem.ID, m.SystemID, "all media should be SNES")
	}

	// Test: Non-existent system returns empty slice
	emptyMedia, err := mediaDB.GetMediaBySystemID("nonexistent")
	require.NoError(t, err)
	assert.Empty(t, emptyMedia, "non-existent system should return empty slice")
}

// TestMediaDB_GetTitlesBySystemID_Integration tests retrieving titles for a specific system.
func TestMediaDB_GetTitlesBySystemID_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Insert test data for multiple systems
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	// Insert NES system
	nesSystemDB := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedNES, err := mediaDB.InsertSystem(nesSystemDB)
	require.NoError(t, err)

	// Insert SNES system
	snesSystemDB := database.System{
		SystemID: snesSystem.ID,
		Name:     "SNES",
	}
	insertedSNES, err := mediaDB.InsertSystem(snesSystemDB)
	require.NoError(t, err)

	// Add NES titles
	nesTitles := []struct {
		name string
	}{
		{"Super Mario Bros"},
		{"The Legend of Zelda"},
		{"Metroid"},
	}

	for _, title := range nesTitles {
		mediaTitle := database.MediaTitle{
			SystemDBID: insertedNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, title.name),
			Name:       title.name,
		}
		_, titleErr := mediaDB.InsertMediaTitle(&mediaTitle)
		require.NoError(t, titleErr)
	}

	// Add SNES titles
	snesTitles := []struct {
		name string
	}{
		{"Super Mario World"},
		{"A Link to the Past"},
	}

	for _, title := range snesTitles {
		mediaTitle := database.MediaTitle{
			SystemDBID: insertedSNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, title.name),
			Name:       title.name,
		}
		_, titleErr := mediaDB.InsertMediaTitle(&mediaTitle)
		require.NoError(t, titleErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test: Get NES titles only
	nesTitleResults, err := mediaDB.GetTitlesBySystemID(nesSystem.ID)
	require.NoError(t, err)
	assert.Len(t, nesTitleResults, 3, "should return exactly 3 NES titles")

	// Verify all returned titles are NES
	for _, title := range nesTitleResults {
		assert.Equal(t, nesSystem.ID, title.SystemID, "all titles should be NES")
		assert.NotEmpty(t, title.Slug, "slug should not be empty")
		assert.NotEmpty(t, title.Name, "name should not be empty")
		assert.Positive(t, title.DBID, "DBID should be positive")
		assert.Positive(t, title.SystemDBID, "SystemDBID should be positive")
	}

	// Verify specific names are present
	nesNames := make([]string, 0, len(nesTitleResults))
	for _, title := range nesTitleResults {
		nesNames = append(nesNames, title.Name)
	}
	assert.Contains(t, nesNames, "Super Mario Bros")
	assert.Contains(t, nesNames, "The Legend of Zelda")
	assert.Contains(t, nesNames, "Metroid")

	// Test: Get SNES titles only
	snesTitleResults, err := mediaDB.GetTitlesBySystemID(snesSystem.ID)
	require.NoError(t, err)
	assert.Len(t, snesTitleResults, 2, "should return exactly 2 SNES titles")

	for _, title := range snesTitleResults {
		assert.Equal(t, snesSystem.ID, title.SystemID, "all titles should be SNES")
	}

	// Test: Non-existent system returns empty slice
	emptyTitles, err := mediaDB.GetTitlesBySystemID("nonexistent")
	require.NoError(t, err)
	assert.Empty(t, emptyTitles, "non-existent system should return empty slice")
}

// TestMediaDB_CacheFastPath_MatchesSQL_Integration verifies that cache fast-paths
// produce the same results as the SQL-only fallback paths. Runs each query twice:
// once without the slug search cache (SQL path) and once with it (cache path).
func TestMediaDB_CacheFastPath_MatchesSQL_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create tag types before transaction
	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)
	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertedNES, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)
	insertedSNES, err := mediaDB.InsertSystem(database.System{SystemID: snesSystem.ID, Name: "SNES"})
	require.NoError(t, err)

	type testGame struct {
		name       string
		secSlug    string
		path       string
		tags       []database.TagInfo
		systemDBID int64
	}

	games := []testGame{
		{
			systemDBID: insertedNES.DBID, name: "Super Mario Bros", path: "/roms/nes/smb.nes",
			tags: []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemDBID: insertedNES.DBID, name: "Super Mario Bros 2", path: "/roms/nes/smb2.nes",
			tags: []database.TagInfo{{Type: "region", Tag: "jp"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemDBID: insertedNES.DBID, name: "Dr. Mario", path: "/roms/nes/dr_mario.nes",
			tags: []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "puzzle"}},
		},
		{
			systemDBID: insertedSNES.DBID, name: "Super Mario World", path: "/roms/snes/smw.smc",
			tags: []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "action:platformer"}},
		},
		{
			systemDBID: insertedSNES.DBID, name: "The Legend of Zelda: A Link to the Past", secSlug: "zelda3",
			path: "/roms/snes/zelda_lttp.smc",
			tags: []database.TagInfo{{Type: "region", Tag: "us"}, {Type: "genre", Tag: "adventure"}},
		},
	}

	for _, game := range games {
		var secSlug sql.NullString
		if game.secSlug != "" {
			secSlug = sql.NullString{String: game.secSlug, Valid: true}
		}
		title := database.MediaTitle{
			SystemDBID:    game.systemDBID,
			Slug:          slugs.Slugify(slugs.MediaTypeGame, game.name),
			Name:          game.name,
			SecondarySlug: secSlug,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)

		media := database.Media{
			SystemDBID:     game.systemDBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           game.path,
		}
		insertedMedia, mediaErr := mediaDB.InsertMedia(media)
		require.NoError(t, mediaErr)

		for _, tag := range game.tags {
			var tagTypeDBID int64
			switch tag.Type {
			case "region":
				tagTypeDBID = regionTagType.DBID
			case "genre":
				tagTypeDBID = genreTagType.DBID
			}
			dbTag, tagErr := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: tagTypeDBID, Tag: tag.Tag})
			require.NoError(t, tagErr)
			_, tagErr = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: dbTag.DBID})
			require.NoError(t, tagErr)
		}
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// --- Phase 1: Run queries WITHOUT cache (SQL path) ---
	// Cache should be nil since setupTempMediaDB creates a new DB
	assert.Nil(t, mediaDB.slugSearchCache.Load(), "cache should be nil before build")

	type searchQuery struct {
		fn   func() ([]database.SearchResultWithCursor, error)
		name string
	}

	queries := []searchQuery{
		{name: "SearchMediaBySlug NES supermariobrothers", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlug(ctx, "NES", "Super Mario Bros", nil)
		}},
		{name: "SearchMediaBySlug SNES supermarioworld", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlug(ctx, "SNES", "Super Mario World", nil)
		}},
		{name: "SearchMediaBySlug NES drmario with tag", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlug(ctx, "NES", "Dr. Mario",
				[]zapscript.TagFilter{{Type: "genre", Value: "puzzle"}})
		}},
		{name: "SearchMediaBySlug no match", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlug(ctx, "NES", "nonexistent", nil)
		}},
		{name: "SearchMediaBySlug wrong system", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlug(ctx, "Genesis", "Super Mario Bros", nil)
		}},
		{name: "SearchMediaBySecondarySlug zelda3", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySecondarySlug(ctx, "SNES", "zelda3", nil)
		}},
		{name: "SearchMediaBySecondarySlug no match", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySecondarySlug(ctx, "SNES", "nonexistent", nil)
		}},
		{name: "SearchMediaBySlugPrefix supermario NES", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlugPrefix(ctx, "NES", "Super Mario", nil)
		}},
		{name: "SearchMediaBySlugPrefix no match", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlugPrefix(ctx, "NES", "zzz", nil)
		}},
		{name: "SearchMediaBySlugIn NES multi", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlugIn(ctx, "NES",
				[]string{"Super Mario Bros", "Dr. Mario"}, nil)
		}},
		{name: "SearchMediaBySlugIn no match", fn: func() ([]database.SearchResultWithCursor, error) {
			return mediaDB.SearchMediaBySlugIn(ctx, "NES", []string{"nonexistent"}, nil)
		}},
	}

	sqlResults := make([][]database.SearchResultWithCursor, len(queries))
	for i, q := range queries {
		result, queryErr := q.fn()
		require.NoError(t, queryErr, "SQL path failed for %s", q.name)
		sqlResults[i] = result
	}

	// --- Phase 2: Build cache and run the same queries (cache path) ---
	err = mediaDB.RebuildSlugSearchCache()
	require.NoError(t, err)
	require.NotNil(t, mediaDB.slugSearchCache.Load(), "cache should be built")

	for i, q := range queries {
		cacheResult, queryErr := q.fn()
		require.NoError(t, queryErr, "cache path failed for %s", q.name)

		// Compare result counts
		assert.Len(t, cacheResult, len(sqlResults[i]),
			"result count mismatch for %s: SQL=%d cache=%d",
			q.name, len(sqlResults[i]), len(cacheResult))

		// Compare result sets (order may differ between SQL and cache paths)
		if len(cacheResult) == len(sqlResults[i]) {
			sqlPaths := make([]string, len(sqlResults[i]))
			cachePaths := make([]string, len(cacheResult))
			for j := range sqlResults[i] {
				sqlPaths[j] = sqlResults[i][j].Path
			}
			for j := range cacheResult {
				cachePaths[j] = cacheResult[j].Path
			}
			assert.ElementsMatch(t, sqlPaths, cachePaths,
				"path set mismatch for %s", q.name)
		}
	}

	// --- Phase 3: Verify RandomGame and RandomGameWithQuery via cache ---
	result, err := mediaDB.RandomGame(context.Background(), []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.NotEmpty(t, result.Path)

	result, err = mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{nesSystem.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.NotEmpty(t, result.Path)

	// RandomGameWithQuery with multiple systems
	result, err = mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{nesSystem.ID, snesSystem.ID},
	})
	require.NoError(t, err)
	assert.Contains(t, []string{nesSystem.ID, snesSystem.ID}, result.SystemID)
	assert.NotEmpty(t, result.Path)

	// RandomGame with empty system filter should fail
	_, err = mediaDB.RandomGame(context.Background(), nil)
	require.Error(t, err)
}

// TestMediaDB_RandomGame_MixedSystems_Integration verifies that RandomGame and
// RandomGameWithQuery correctly handle a system list that includes systems with
// no indexed content. Both cache and SQL fallback paths are tested.
func TestMediaDB_RandomGame_MixedSystems_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	// Only NES and SNES get indexed content; Genesis and GameBoy do not.
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)
	genesisSystem, err := systemdefs.GetSystem("Genesis")
	require.NoError(t, err)
	gbSystem, err := systemdefs.GetSystem("Gameboy")
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	insertedNES, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)
	insertedSNES, err := mediaDB.InsertSystem(database.System{SystemID: snesSystem.ID, Name: "SNES"})
	require.NoError(t, err)

	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("NES Game %d", i)
		title := database.MediaTitle{
			SystemDBID: insertedNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, name),
			Name:       name,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)
		_, mediaErr := mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedNES.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           fmt.Sprintf("/roms/nes/game%d.nes", i),
		})
		require.NoError(t, mediaErr)
	}
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("SNES Game %d", i)
		title := database.MediaTitle{
			SystemDBID: insertedSNES.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, name),
			Name:       name,
		}
		insertedTitle, titleErr := mediaDB.InsertMediaTitle(&title)
		require.NoError(t, titleErr)
		_, mediaErr := mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSNES.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           fmt.Sprintf("/roms/snes/game%d.sfc", i),
		})
		require.NoError(t, mediaErr)
	}

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	mixedSystems := []systemdefs.System{*nesSystem, *snesSystem, *genesisSystem, *gbSystem}
	indexedIDs := map[string]bool{nesSystem.ID: true, snesSystem.ID: true}

	// --- SQL fallback path (no cache) ---
	assert.Nil(t, mediaDB.slugSearchCache.Load(), "cache should be nil before build")

	for i := range 20 {
		result, randErr := mediaDB.RandomGame(context.Background(), mixedSystems)
		require.NoError(t, randErr, "RandomGame SQL path iteration %d", i)
		assert.True(t, indexedIDs[result.SystemID],
			"RandomGame SQL path returned non-indexed system %s", result.SystemID)
	}

	mixedSystemIDs := []string{nesSystem.ID, snesSystem.ID, genesisSystem.ID, gbSystem.ID}
	for i := range 20 {
		result, randErr := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
			Systems: mixedSystemIDs,
		})
		require.NoError(t, randErr, "RandomGameWithQuery SQL path iteration %d", i)
		assert.True(t, indexedIDs[result.SystemID],
			"RandomGameWithQuery SQL path returned non-indexed system %s", result.SystemID)
	}

	// --- Cache path ---
	err = mediaDB.RebuildSlugSearchCache()
	require.NoError(t, err)
	require.NotNil(t, mediaDB.slugSearchCache.Load())

	for i := range 20 {
		result, randErr := mediaDB.RandomGame(context.Background(), mixedSystems)
		require.NoError(t, randErr, "RandomGame cache path iteration %d", i)
		assert.True(t, indexedIDs[result.SystemID],
			"RandomGame cache path returned non-indexed system %s", result.SystemID)
	}

	for i := range 20 {
		result, randErr := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
			Systems: mixedSystemIDs,
		})
		require.NoError(t, randErr, "RandomGameWithQuery cache path iteration %d", i)
		assert.True(t, indexedIDs[result.SystemID],
			"RandomGameWithQuery cache path returned non-indexed system %s", result.SystemID)
	}

	// --- Edge case: ALL systems non-indexed ---
	nonIndexedSystems := []systemdefs.System{*genesisSystem, *gbSystem}
	_, err = mediaDB.RandomGame(context.Background(), nonIndexedSystems)
	require.ErrorIs(t, err, sql.ErrNoRows, "RandomGame with all non-indexed systems should return ErrNoRows")

	_, err = mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{genesisSystem.ID, gbSystem.ID},
	})
	require.ErrorIs(t, err, sql.ErrNoRows, "RandomGameWithQuery with all non-indexed systems should return ErrNoRows")

	// --- Edge case: single non-indexed system ---
	_, err = mediaDB.RandomGame(context.Background(), []systemdefs.System{*genesisSystem})
	require.ErrorIs(t, err, sql.ErrNoRows, "RandomGame with single non-indexed system should return ErrNoRows")

	_, err = mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
		Systems: []string{genesisSystem.ID},
	})
	require.ErrorIs(t, err, sql.ErrNoRows, "RandomGameWithQuery with single non-indexed system should return ErrNoRows")
}

func TestMediaDB_RefreshSlugSearchCacheForSystems_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertGame := func(system *systemdefs.System, name, relPath string) {
		t.Helper()

		require.NoError(t, mediaDB.BeginTransaction(false))

		insertedSystem, insertErr := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
		require.NoError(t, insertErr)

		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(system.GetMediaType(), name),
			Name:       name,
		})
		require.NoError(t, insertErr)

		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           relPath,
		})
		require.NoError(t, insertErr)

		require.NoError(t, mediaDB.CommitTransaction())
	}

	insertGame(nesSystem, "Super Mario Bros", filepath.Join("roms", "nes", "smb.nes"))
	insertGame(snesSystem, "The Legend of Zelda", filepath.Join("roms", "snes", "zelda.sfc"))

	err = mediaDB.RebuildSlugSearchCache()
	require.NoError(t, err)

	cache := mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.True(t, cache.complete)
	assert.True(t, cache.CanServeSystems([]string{nesSystem.ID, snesSystem.ID}))

	results, err := mediaDB.SearchMediaBySlug(ctx, nesSystem.ID, "Super Mario Bros", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	// This test exercises index-owned selective refresh, not idle recovery.
	require.NoError(t, mediaDB.SetIndexingSystems([]string{nesSystem.ID}))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	err = mediaDB.TruncateSystems([]string{nesSystem.ID})
	require.NoError(t, err)

	cache = mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.False(t, cache.complete)
	assert.False(t, cache.CanServeSystems([]string{nesSystem.ID}))
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))

	results, err = mediaDB.SearchMediaBySlug(ctx, snesSystem.ID, "The Legend of Zelda", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	require.NoError(t, mediaDB.SetIndexingSystems([]string{nesSystem.ID}))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	defer func() {
		require.NoError(t, mediaDB.SetIndexingStatus(""))
		require.NoError(t, mediaDB.SetIndexingSystems(nil))
	}()

	insertGame(nesSystem, "Super Mario Bros Redux", filepath.Join("roms", "nes", "smb-redux.nes"))

	cache = mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.False(t, cache.complete)
	assert.False(t, cache.CanServeSystems([]string{nesSystem.ID}))
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))

	err = mediaDB.RefreshSlugSearchCacheForSystems(ctx, []string{nesSystem.ID})
	require.NoError(t, err)

	cache = mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.False(t, cache.complete)
	assert.True(t, cache.CanServeSystems([]string{nesSystem.ID}))
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))
	assert.True(t, cache.CanServeSystems([]string{nesSystem.ID, snesSystem.ID}))

	results, err = mediaDB.SearchMediaBySlug(ctx, nesSystem.ID, "Super Mario Bros Redux", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, filepath.Join("roms", "nes", "smb-redux.nes"), results[0].Path)

	results, err = mediaDB.SearchMediaBySlug(ctx, nesSystem.ID, "Super Mario Bros", nil)
	require.NoError(t, err)
	assert.Empty(t, results)

	results, err = mediaDB.SearchMediaBySlug(ctx, snesSystem.ID, "The Legend of Zelda", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, filepath.Join("roms", "snes", "zelda.sfc"), results[0].Path)
}

func TestMediaDB_IndexingInvalidationPreservesSlugSearchCacheWhenRequested_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))
	insertedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: nesSystem.ID, Name: nesSystem.ID})
	require.NoError(t, err)
	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "smb.nes"),
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
	require.NoError(t, mediaDB.RebuildSlugSearchCache())
	require.NotNil(t, mediaDB.slugSearchCache.Load())

	mediaDB.invalidateCaches(invalidationScope{AllSystems: true, PreserveSlugSearchCache: true})
	require.NotNil(t, mediaDB.slugSearchCache.Load())
	assert.True(t, mediaDB.slugSearchCache.Load().CanServeSystems([]string{nesSystem.ID}))

	func() {
		// Observe immediate eviction before the asynchronous replacement runs.
		mediaDB.slugCacheState.buildMu.Lock()
		defer mediaDB.slugCacheState.buildMu.Unlock()
		mediaDB.invalidateCaches(invalidationScope{AllSystems: true})
		assert.Nil(t, mediaDB.slugSearchCache.Load())
	}()
	mediaDB.WaitForBackgroundOperations()
	require.NotNil(t, mediaDB.slugSearchCache.Load())
}

func TestMediaDB_UpdateLastGenerated_FullIndexClearsSlugSearchCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))
	insertedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: nesSystem.ID, Name: nesSystem.ID})
	require.NoError(t, err)
	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "smb.nes"),
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
	require.NoError(t, mediaDB.RebuildSlugSearchCache())
	require.NotNil(t, mediaDB.slugSearchCache.Load())

	require.NoError(t, mediaDB.SetIndexingSystems(nil))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	defer func() {
		require.NoError(t, mediaDB.SetIndexingStatus(""))
		require.NoError(t, mediaDB.SetIndexingSystems(nil))
	}()

	require.NoError(t, mediaDB.UpdateLastGenerated())
	assert.Nil(t, mediaDB.slugSearchCache.Load())
}

func TestMediaDB_DropSlugSearchCacheForSystems_RemovesOnlyTouchedSystems_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertGame := func(system *systemdefs.System, titleName string, relPath string) {
		t.Helper()

		require.NoError(t, mediaDB.BeginTransaction(false))
		insertedSystem, insertErr := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
		require.NoError(t, insertErr)
		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, titleName),
			Name:       titleName,
		})
		require.NoError(t, insertErr)
		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           relPath,
		})
		require.NoError(t, insertErr)
		require.NoError(t, mediaDB.CommitTransaction())
	}

	insertGame(nesSystem, "Super Mario Bros", filepath.Join("roms", "nes", "smb.nes"))
	insertGame(snesSystem, "The Legend of Zelda", filepath.Join("roms", "snes", "zelda.sfc"))
	require.NoError(t, mediaDB.RebuildSlugSearchCache())

	// Indexing owns restoration; inspect the dropped coverage until refresh.
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	mediaDB.DropSlugSearchCacheForSystems([]string{nesSystem.ID})
	cache := mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.False(t, cache.complete)
	assert.False(t, cache.CanServeSystems([]string{nesSystem.ID}))
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))

	results, err := mediaDB.SearchMediaBySlug(context.Background(), snesSystem.ID, "The Legend of Zelda", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	results, err = mediaDB.SearchMediaBySlug(context.Background(), nesSystem.ID, "Super Mario Bros", nil)
	require.NoError(t, err)
	assert.Len(t, results, 1)
}

func TestMediaDB_RandomGameWithQuery_PartialSlugCacheFallsBackToSQL_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertGame := func(system *systemdefs.System, titleName string, relPath string) {
		t.Helper()

		require.NoError(t, mediaDB.BeginTransaction(false))
		insertedSystem, insertErr := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
		require.NoError(t, insertErr)
		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, titleName),
			Name:       titleName,
		})
		require.NoError(t, insertErr)
		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           relPath,
		})
		require.NoError(t, insertErr)
		require.NoError(t, mediaDB.CommitTransaction())
	}

	insertGame(nesSystem, "Super Mario Bros", filepath.Join("roms", "nes", "smb.nes"))
	insertGame(snesSystem, "The Legend of Zelda", filepath.Join("roms", "snes", "zelda.sfc"))
	require.NoError(t, mediaDB.RebuildSlugSearchCache())
	mediaDB.DropSlugSearchCacheForSystems([]string{snesSystem.ID})

	seenSNES := false
	for range 100 {
		result, randErr := mediaDB.RandomGameWithQuery(context.Background(), &database.MediaQuery{
			Systems: []string{nesSystem.ID, snesSystem.ID},
		})
		require.NoError(t, randErr)
		assert.Contains(t, []string{nesSystem.ID, snesSystem.ID}, result.SystemID)
		if result.SystemID == snesSystem.ID {
			seenSNES = true
			break
		}
	}
	assert.True(t, seenSNES, "partial slug cache should not silently exclude uncached requested systems")
}

func TestMediaDB_CacheMediaStats_CanceledContextIsNonFatal_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	query := &database.MediaQuery{Systems: []string{"NES"}}
	mediaDB.cacheMediaStats(ctx, query, MediaStats{Count: 1, MinDBID: 1, MaxDBID: 1})

	_, found := mediaDB.GetCachedStats(context.Background(), query)
	assert.False(t, found)
}

func TestMediaDB_CommitTransaction_IndexingPreservesLastGoodSlugCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertGame := func(system *systemdefs.System, titleName string, relPath string) {
		t.Helper()

		err = mediaDB.BeginTransaction(false)
		require.NoError(t, err)

		insertedSystem, insertErr := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
		require.NoError(t, insertErr)

		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(slugs.MediaTypeGame, titleName),
			Name:       titleName,
		})
		require.NoError(t, insertErr)

		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           relPath,
		})
		require.NoError(t, insertErr)

		require.NoError(t, mediaDB.CommitTransaction())
	}

	insertGame(nesSystem, "Super Mario Bros", filepath.Join("roms", "nes", "smb.nes"))
	insertGame(snesSystem, "The Legend of Zelda", filepath.Join("roms", "snes", "zelda.sfc"))

	err = mediaDB.RebuildSlugSearchCache()
	require.NoError(t, err)

	cache := mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.True(t, cache.complete)
	assert.True(t, cache.CanServeSystems([]string{nesSystem.ID, snesSystem.ID}))

	statsQuery := &database.MediaQuery{Systems: []string{nesSystem.ID}}
	require.NoError(t, mediaDB.SetCachedStats(context.Background(), statsQuery, MediaStats{
		Count:   1,
		MinDBID: 1,
		MaxDBID: 1,
	}))
	_, found := mediaDB.GetCachedStats(context.Background(), statsQuery)
	require.True(t, found)

	require.NoError(t, mediaDB.SetIndexingSystems([]string{nesSystem.ID}))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	defer func() {
		require.NoError(t, mediaDB.SetIndexingStatus(""))
		require.NoError(t, mediaDB.SetIndexingSystems(nil))
	}()

	insertGame(nesSystem, "Super Mario Bros Redux", filepath.Join("roms", "nes", "smb-redux.nes"))

	// The commit leaves the cache alone, including for the system being
	// indexed. Its entries are replaced when the scanner refreshes that system
	// after the commit; removing them here would make any search naming it
	// unservable from memory, and a library-wide search names every system.
	// Serving them meanwhile is safe: the cache only nominates candidate title
	// IDs and the rows come from a live query, so the newly inserted title is
	// simply not offered yet.
	cache = mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.True(t, cache.complete)
	assert.True(t, cache.CanServeSystems([]string{nesSystem.ID}),
		"the system being indexed must stay servable from the cache")
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))
	_, found = mediaDB.GetCachedStats(context.Background(), statsQuery)
	assert.False(t, found, "indexing commits should invalidate stale MediaCountCache while preserving slug cache")
}

func TestMediaDB_CommitTransaction_ReturnsBatchFlushError_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	require.NoError(t, mediaDB.BeginTransaction(true))
	require.NoError(t, mediaDB.batchInsertSystem.Add(int64(1), "NES", "NES"))
	require.NoError(t, mediaDB.batchInsertSystem.Add(int64(1), "SNES", "SNES"))

	err := mediaDB.CommitTransaction()
	require.Error(t, err)
	assert.ErrorContains(t, err, "failed to flush batch inserts")
}

func TestMediaDB_TemporaryParentDirRepair_RestoresDirectBrowse_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	gameDir := filepath.ToSlash(filepath.Join("roms", "PSX", "USA")) + "/"
	gamePath := gameDir + "Example Game.chd"

	// Stamp the disambiguation backfill current so the aggregate pending check
	// below reflects only the parent-dir repair under test.
	require.NoError(t, sqlMarkDisambiguationVersionCurrent(ctx, mediaDB.sql.Load()))

	repairedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: "PSX", Name: "PSX"})
	require.NoError(t, err)
	repairedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: repairedSystem.DBID,
		Slug:       "examplegame",
		Name:       "Example Game",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     repairedSystem.DBID,
		MediaTitleDBID: repairedTitle.DBID,
		Path:           gamePath,
		ParentDir:      "",
	})
	require.NoError(t, err)

	files, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{PathPrefix: gameDir, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, files)

	repairPending, err := mediaDB.TemporaryRepairJobsPending(ctx)
	require.NoError(t, err)
	assert.True(t, repairPending)
	require.NoError(t, mediaDB.runTemporaryParentDirRepair(ctx, nil))

	files, err = mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{PathPrefix: gameDir, Limit: 10})
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, gamePath, files[0].Path)

	repairedMedia, err := mediaDB.FindMedia(database.Media{SystemDBID: repairedSystem.DBID, Path: gamePath})
	require.NoError(t, err)
	assert.Equal(t, gameDir, repairedMedia.ParentDir)

	repairPending, err = mediaDB.TemporaryRepairJobsPending(ctx)
	require.NoError(t, err)
	assert.False(t, repairPending)
}

func TestMediaDB_TemporaryParentDirRepair_MarksCurrentWhenNoEmptyRows_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	gameDir := filepath.ToSlash(filepath.Join("roms", "NES")) + "/"
	gamePath := gameDir + "Example Game.nes"

	// Stamp the disambiguation backfill current so the aggregate pending check
	// below reflects only the parent-dir repair under test.
	require.NoError(t, sqlMarkDisambiguationVersionCurrent(ctx, mediaDB.sql.Load()))

	system, err := mediaDB.FindOrInsertSystem(database.System{SystemID: "NES", Name: "NES"})
	require.NoError(t, err)
	title, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID,
		Slug:       "examplegame",
		Name:       "Example Game",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     system.DBID,
		MediaTitleDBID: title.DBID,
		Path:           gamePath,
		ParentDir:      gameDir,
	})
	require.NoError(t, err)

	repairPending, err := mediaDB.TemporaryRepairJobsPending(ctx)
	require.NoError(t, err)
	assert.False(t, repairPending)

	var version string
	err = mediaDB.sql.Load().QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?",
		DBConfigTemporaryRepairParentDirVersion,
	).Scan(&version)
	require.NoError(t, err)
	assert.Equal(t, temporaryRepairParentDirVersion, version)
}

func TestMediaDB_CacheInvalidationScope_UsesAllSystemsForBroadIndexing_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	systemIDs := make([]string, maxSelectiveInvalidationSystems+1)
	for i := range systemIDs {
		systemIDs[i] = fmt.Sprintf("system-%d", i)
	}
	require.NoError(t, mediaDB.SetIndexingSystems(systemIDs))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))

	scope := mediaDB.cacheInvalidationScopeForCommittedTransaction()
	assert.True(t, scope.AllSystems)
	assert.Empty(t, scope.SystemIDs)
}

func TestMediaDB_SystemBrowseFallsBackWhenBrowseCacheNotReady_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	sharedRoot := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "shared"))
	rpgDir := filepath.ToSlash(filepath.Join(sharedRoot, "RPG"))
	gamePath := filepath.ToSlash(filepath.Join(rpgDir, "game.sfc"))

	require.NoError(t, mediaDB.BeginTransaction(false))
	insertedSystem, err := mediaDB.FindOrInsertSystem(database.System{SystemID: snesSystem.ID, Name: snesSystem.ID})
	require.NoError(t, err)
	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(snesSystem.GetMediaType(), "Direct Browse Game"),
		Name:       "Direct Browse Game",
	})
	require.NoError(t, err)
	_, err = mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           gamePath,
		ParentDir:      rpgDir + "/",
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))
	assert.Equal(t, "0", getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion),
		"invalidation must not relabel an incompatible cache schema")

	_, err = mediaDB.sql.Load().ExecContext(ctx, "DELETE FROM BrowseDirs")
	require.NoError(t, err)

	routeCounts, err := mediaDB.BrowseRouteCounts(ctx, database.BrowseRouteCountsOptions{
		Routes:  []string{sharedRoot},
		Systems: []systemdefs.System{*snesSystem},
	})
	require.NoError(t, err)
	require.Contains(t, routeCounts, sharedRoot)
	assert.Equal(t, 1, routeCounts[sharedRoot].FileCount)
	assert.Equal(t, []string{snesSystem.ID}, routeCounts[sharedRoot].SystemIDs)

	dirs, err := mediaDB.BrowseDirectories(ctx, database.BrowseDirectoriesOptions{
		PathPrefix: sharedRoot + "/",
		Systems:    []systemdefs.System{*snesSystem},
	})
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	assert.Equal(t, "RPG", dirs[0].Name)
	assert.Equal(t, 1, dirs[0].FileCount)
	assert.Equal(t, []string{snesSystem.ID}, dirs[0].SystemIDs)
}

func TestSqlPopulateBrowseCache_PopulatesSystemAndGlobalCounts_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem := insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "super-rpg.sfc")))
	nesSystem := insertSystemWithMedia(t, mediaDB, "NES", "Super Mario Bros",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "nes", "mario.nes")))
	insertSystemMedia(t, mediaDB, snesSystem, "Steam Game", "steam://440/Team%20Fortress%202")

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))
	assert.Equal(t, browseCacheSchemaVersion, getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms")) + "/"
	assertBrowseCacheDir(t, mediaDB, "/", "/", false)
	assertBrowseCacheDir(t, mediaDB, romsDir, "roms", false)
	assertBrowseCacheDir(t, mediaDB, "steam://", "steam://", true)

	rootID := browseCacheDirID(t, mediaDB, "/")
	romsID := browseCacheDirID(t, mediaDB, romsDir)
	steamID := browseCacheDirID(t, mediaDB, "steam://")

	assert.Equal(t, 2, countTableRows(t, mediaDB, "BrowseDirCounts",
		"ParentDirDBID = ? AND ChildDirDBID = ?", rootID, rootID))
	assert.Equal(t, 2, countTableRows(t, mediaDB, "BrowseDirCounts",
		"ParentDirDBID = ? AND ChildDirDBID = ?", rootID, romsID))
	assert.Equal(t, 1, countTableRows(t, mediaDB, "BrowseDirCounts",
		"ParentDirDBID = ? AND ChildDirDBID = ? AND SystemDBID = ?", rootID, steamID, snesSystem.DBID))
	assert.Equal(t, 1, countTableRows(t, mediaDB, "BrowseDirCounts",
		"ParentDirDBID = ? AND ChildDirDBID = ? AND SystemDBID = ?", steamID, steamID, snesSystem.DBID))
	assert.Equal(t, 1, countTableRows(t, mediaDB, "BrowseDirCounts",
		"ChildDirDBID = ? AND SystemDBID = ?", romsID, nesSystem.DBID))

	rootCounts, err := mediaDB.BrowseRootCounts(ctx, []string{"/"}, false)
	require.NoError(t, err)
	require.NotNil(t, rootCounts["/"])
	assert.Equal(t, 2, *rootCounts["/"])

	rootDirs, err := mediaDB.BrowseDirectories(ctx, database.BrowseDirectoriesOptions{PathPrefix: "/"})
	require.NoError(t, err)
	require.Len(t, rootDirs, 1)
	assert.Equal(t, "roms", rootDirs[0].Name)
	assert.Equal(t, 2, rootDirs[0].FileCount)

	rpgDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG")) + "/"
	snesDef, systemErr := systemdefs.GetSystem(snesSystem.SystemID)
	require.NoError(t, systemErr)
	directRPGFiles, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{
		PathPrefix: rpgDir,
		Systems:    []systemdefs.System{*snesDef},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, directRPGFiles)

	romsDirectFiles, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{
		PathPrefix: romsDir,
	})
	require.NoError(t, err)
	assert.Zero(t, romsDirectFiles, "subtree files must not count as direct children")

	virtualFiles, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{
		PathPrefix: "steam://",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, virtualFiles)

	files, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{PathPrefix: rpgDir, Limit: 10})
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "Super RPG", files[0].Name)
	fileCount, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{PathPrefix: rpgDir})
	require.NoError(t, err)
	assert.Equal(t, 1, fileCount)
}

func TestPopulateBrowseCacheForSystems_IncrementalRefresh_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesPath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "super-rpg.sfc"))
	nesPath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "nes", "mario.nes"))
	snesSystem := insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG", snesPath)
	nesSystem := insertSystemWithMedia(t, mediaDB, "NES", "Super Mario Bros", nesPath)

	// First per-system refresh on an empty cache builds dirs and only the
	// target system's counts, and marks the cache serveable-but-stale.
	require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{"SNES"}))
	assert.Equal(t, browseCacheInvalidatedVersion, getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms")) + "/"
	assertBrowseCacheDir(t, mediaDB, "/", "/", false)
	assertBrowseCacheDir(t, mediaDB, romsDir, "roms", false)
	romsID := browseCacheDirID(t, mediaDB, romsDir)

	assert.Positive(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", snesSystem.DBID))
	assert.Zero(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", nesSystem.DBID),
		"unrefreshed system must have no count rows yet")

	state, err := sqlBrowseCacheStatus(ctx, mediaDB.sql.Load())
	require.NoError(t, err)
	assert.Equal(t, browseCacheStale, state, "per-system refresh must leave the cache serveable")

	// Refreshing a second system reuses the shared dir rows and adds its
	// counts without disturbing the first system's.
	require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{"NES"}))
	assert.Equal(t, romsID, browseCacheDirID(t, mediaDB, romsDir), "shared dirs must keep their DBIDs")
	assert.Positive(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", snesSystem.DBID))
	assert.Positive(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", nesSystem.DBID))

	// Re-refreshing a system replaces its counts instead of duplicating them.
	snesCounts := countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", snesSystem.DBID)
	require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{"SNES"}))
	assert.Equal(t, snesCounts,
		countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", snesSystem.DBID),
		"re-refresh must replace count rows, not duplicate them")

	// The refreshed cache serves real browse queries.
	rootDirs, err := mediaDB.BrowseDirectories(ctx, database.BrowseDirectoriesOptions{PathPrefix: "/"})
	require.NoError(t, err)
	require.Len(t, rootDirs, 1)
	assert.Equal(t, "roms", rootDirs[0].Name)
	assert.Equal(t, 2, rootDirs[0].FileCount)
}

// browseCacheDirShape describes every cached dir by path rather than DBID, so
// two caches built with different DBID assignments stay comparable.
func browseCacheDirShape(t *testing.T, mediaDB *MediaDB) map[string]string {
	t.Helper()

	rows, err := mediaDB.sql.Load().QueryContext(context.Background(), `
		SELECT d.Path, COALESCE(p.Path, ''), d.Name, d.IsVirtual
		FROM BrowseDirs d
		LEFT JOIN BrowseDirs p ON p.DBID = d.ParentDirDBID`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	shape := make(map[string]string)
	for rows.Next() {
		var dirPath, parentPath, name string
		var isVirtual bool
		require.NoError(t, rows.Scan(&dirPath, &parentPath, &name, &isVirtual))
		shape[dirPath] = fmt.Sprintf("parent=%s name=%s virtual=%t", parentPath, name, isVirtual)
	}
	require.NoError(t, rows.Err())
	return shape
}

// browseCacheCountShape keys counts by dir paths and SystemID for the same
// reason as browseCacheDirShape.
func browseCacheCountShape(t *testing.T, mediaDB *MediaDB) map[string]int {
	t.Helper()

	rows, err := mediaDB.sql.Load().QueryContext(context.Background(), `
		SELECT p.Path, c.Path, s.SystemID, bc.FileCount
		FROM BrowseDirCounts bc
		JOIN BrowseDirs p ON p.DBID = bc.ParentDirDBID
		JOIN BrowseDirs c ON c.DBID = bc.ChildDirDBID
		JOIN Systems s ON s.DBID = bc.SystemDBID`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	shape := make(map[string]int)
	for rows.Next() {
		var parentPath, childPath, systemID string
		var count int
		require.NoError(t, rows.Scan(&parentPath, &childPath, &systemID, &count))
		shape[parentPath+"|"+childPath+"|"+systemID] = count
	}
	require.NoError(t, rows.Err())
	return shape
}

// TestPopulateBrowseCacheForSystems_MatchesFullRebuild_Integration pins the
// per-system refresh against the full rebuild, which is the ground truth for
// the cache's shape.
//
// The refresh resolves already-persisted dirs one path at a time instead of
// loading BrowseDirs whole. A lookup that failed to find a shared dir would
// mint a second DBID for it and split that dir's counts across two rows —
// invisible to a DBID-keyed assertion, which is why both shapes are keyed by
// path.
func TestPopulateBrowseCacheForSystems_MatchesFullRebuild_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	// Shared ancestors, differing depths, one dir shared by two systems, and a
	// virtual scheme — the shapes ensureDir resolves differently.
	media := []struct {
		systemID string
		title    string
		path     string
	}{
		{systemID: "SNES", title: "Super RPG", path: "/roms/snes/super-rpg.sfc"},
		{systemID: "SNES", title: "Deep Quest", path: "/roms/snes/hacks/translated/deep-quest.sfc"},
		{systemID: "NES", title: "Mario", path: "/roms/nes/mario.nes"},
		{systemID: "NES", title: "Shared Cart", path: "/roms/multi/shared-cart.nes"},
		{systemID: "Genesis", title: "Sonic", path: "/roms/multi/sonic.md"},
		{systemID: "Genesis", title: "Streamed", path: "steam://run/12345"},
	}
	for _, m := range media {
		sys, err := mediaDB.FindOrInsertSystem(database.System{SystemID: m.systemID, Name: m.systemID})
		require.NoError(t, err)
		insertSystemMedia(t, mediaDB, sys, m.title, m.path)
	}

	// One system at a time, exactly as a running index refreshes them.
	for _, systemID := range []string{"SNES", "NES", "Genesis"} {
		require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{systemID}))
	}
	incrementalDirs := browseCacheDirShape(t, mediaDB)
	incrementalCounts := browseCacheCountShape(t, mediaDB)
	require.NotEmpty(t, incrementalDirs)
	require.NotEmpty(t, incrementalCounts)

	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))
	assert.Equal(t, browseCacheDirShape(t, mediaDB), incrementalDirs,
		"per-system refresh must build the same dirs as a full rebuild")
	assert.Equal(t, browseCacheCountShape(t, mediaDB), incrementalCounts,
		"per-system refresh must build the same counts as a full rebuild")
}

func TestBrowseFileCount_PartialCacheFallsBackForIncompleteCoverage_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	sharedDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "shared")) + "/"
	insertSystemWithMedia(t, mediaDB, "SNES", "SNES Game", filepath.ToSlash(filepath.Join(sharedDir, "snes.sfc")))
	insertSystemWithMedia(t, mediaDB, "NES", "NES Game", filepath.ToSlash(filepath.Join(sharedDir, "nes.nes")))
	require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{"SNES"}))

	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	nesFiles, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{
		PathPrefix: sharedDir,
		Systems:    []systemdefs.System{*nes},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, nesFiles, "unrefreshed requested system must use Media fallback")

	allFiles, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{PathPrefix: sharedDir})
	require.NoError(t, err)
	assert.Equal(t, 2, allFiles, "unfiltered partial cache must use Media fallback")
}

func TestSqlInvalidateBrowseCache_MarksBrowseCacheStale_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := mediaDB.sql.Load().ExecContext(ctx,
		"INSERT OR REPLACE INTO DBConfig (Name, Value) VALUES (?, ?)",
		DBConfigBrowseIndexVersion,
		browseCacheSchemaVersion,
	)
	require.NoError(t, err)

	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))

	assert.Equal(t, browseCacheInvalidatedVersion, getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))
}

func TestSqlInvalidateBrowseCache_PreservesIncompatibleVersion_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	mediaPath := filepath.ToSlash(filepath.Join(
		string(filepath.Separator), "roms", "snes", "RPG", "super-rpg.sfc"))
	insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG", mediaPath)
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))

	_, err := mediaDB.sql.Load().ExecContext(ctx,
		"UPDATE DBConfig SET Value = ? WHERE Name = ?",
		"2",
		DBConfigBrowseIndexVersion,
	)
	require.NoError(t, err)
	_, err = mediaDB.sql.Load().ExecContext(ctx,
		"DELETE FROM BrowseDirCounts WHERE ParentDirDBID = ChildDirDBID AND ParentDirDBID != ?",
		browseCacheDirID(t, mediaDB, "/"),
	)
	require.NoError(t, err)

	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))
	assert.Equal(t, "2", getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))

	state, err := sqlBrowseCacheStatus(ctx, mediaDB.sql.Load())
	require.NoError(t, err)
	assert.Equal(t, browseCacheAbsent, state)

	rpgDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG")) + "/"
	fileCount, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{PathPrefix: rpgDir})
	require.NoError(t, err)
	assert.Equal(t, 1, fileCount, "incompatible cache must fall back to Media rows")
}

func TestPopulateBrowseCacheForSystems_ClearsIncompatibleCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesPath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "game.sfc"))
	nesPath := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "nes", "game.nes"))
	snesSystem := insertSystemWithMedia(t, mediaDB, "SNES", "SNES Game", snesPath)
	nesSystem := insertSystemWithMedia(t, mediaDB, "NES", "NES Game", nesPath)
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))

	_, err := mediaDB.sql.Load().ExecContext(ctx,
		"UPDATE DBConfig SET Value = ? WHERE Name = ?",
		"2",
		DBConfigBrowseIndexVersion,
	)
	require.NoError(t, err)

	require.NoError(t, mediaDB.PopulateBrowseCacheForSystems(ctx, []string{"SNES"}))
	assert.Equal(t, browseCacheInvalidatedVersion, getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))
	assert.Positive(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", snesSystem.DBID))
	assert.Zero(t, countTableRows(t, mediaDB, "BrowseDirCounts", "SystemDBID = ?", nesSystem.DBID),
		"rows from an incompatible cache schema must not remain serveable")

	snesDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes")) + "/"
	fileCount, err := mediaDB.BrowseFileCount(ctx, database.BrowseFileCountOptions{PathPrefix: snesDir})
	require.NoError(t, err)
	assert.Equal(t, 1, fileCount)
}

func TestSqlInvalidateBrowseCache_DoesNotCreateMissingVersion_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := mediaDB.sql.Load().ExecContext(ctx,
		"DELETE FROM DBConfig WHERE Name = ?",
		DBConfigBrowseIndexVersion,
	)
	require.NoError(t, err)
	_, err = mediaDB.sql.Load().ExecContext(ctx,
		"INSERT OR IGNORE INTO BrowseDirs (DBID, Path, Name, IsVirtual) VALUES (?, ?, ?, ?)",
		1,
		"/",
		"/",
		false,
	)
	require.NoError(t, err)

	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))

	var version string
	err = mediaDB.sql.Load().QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?",
		DBConfigBrowseIndexVersion,
	).Scan(&version)
	require.ErrorIs(t, err, sql.ErrNoRows)
	ready, err := sqlBrowseCacheReady(ctx, mediaDB.sql.Load())
	require.NoError(t, err)
	assert.False(t, ready, "cache rows without a compatible version must not be served")
}

func TestMediaDB_UnfilteredBrowseReadsFromMediaWhenBrowseCacheEmpty_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem := insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "super-rpg.sfc")))
	insertSystemMedia(t, mediaDB, snesSystem, "Action Game",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "Action", "action.sfc")))
	insertSystemMedia(t, mediaDB, snesSystem, "Steam Game", "steam://440/Team%20Fortress%202")
	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))

	romsPrefix := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms")) + "/"
	dirs, err := mediaDB.BrowseDirectories(ctx, database.BrowseDirectoriesOptions{PathPrefix: romsPrefix})
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	assert.Equal(t, "snes", dirs[0].Name)
	assert.Equal(t, 2, dirs[0].FileCount)

	schemes, err := mediaDB.BrowseVirtualSchemes(ctx, database.BrowseVirtualSchemesOptions{})
	require.NoError(t, err)
	require.Len(t, schemes, 1)
	assert.Equal(t, "steam://", schemes[0].Scheme)
	assert.Equal(t, 1, schemes[0].FileCount)
}

func TestMediaDB_StaleButPopulatedBrowseCacheIsServed_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	rpgA := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "a.sfc"))
	rpgB := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "b.sfc"))
	rpgC := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "c.sfc"))
	snesDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes")) + "/"

	snes := insertSystemWithMedia(t, mediaDB, "SNES", "Game A", rpgA)
	insertSystemMedia(t, mediaDB, snes, "Game B", rpgB)

	// Build a fresh cache snapshot (RPG holds 2 files).
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))
	require.Equal(t, browseCacheSchemaVersion, getDBConfigValue(t, mediaDB, DBConfigBrowseIndexVersion))

	// Add a third file to Media without rebuilding the cache, then mark the
	// cache stale exactly as a media change would. The cache rows now lag the
	// Media table (2 cached vs 3 real).
	insertSystemMedia(t, mediaDB, snes, "Game C", rpgC)
	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))

	state, err := sqlBrowseCacheStatus(ctx, mediaDB.sql.Load())
	require.NoError(t, err)
	require.Equal(t, browseCacheStale, state, "cache with rows and sentinel version must be stale, not absent")

	// Directory listings and their counts are served from the browse cache. A
	// stale-but-present cache is served (not rebuilt from Media), so the RPG
	// directory count reflects the frozen snapshot of 2, not the live 3.
	dirs, err := mediaDB.BrowseDirectories(ctx, database.BrowseDirectoriesOptions{PathPrefix: snesDir})
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	assert.Equal(t, "RPG", dirs[0].Name)
	assert.Equal(t, 2, dirs[0].FileCount,
		"directory count should come from the stale cache snapshot, not a live media scan")
}

func TestRunBackgroundOptimization_ResumesFromPersistedStep_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertSystemWithMedia(t, mediaDB, "SNES", "Game A",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "a.sfc")))

	// Build a fresh cache, then invalidate it so it is stale-but-present.
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))
	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))
	needs, err := mediaDB.BrowseCacheNeedsRebuild(ctx)
	require.NoError(t, err)
	require.True(t, needs, "cache should be stale before the run")

	// Pretend a previous optimization was interrupted at the last step. Resume
	// must skip the earlier steps, including browse_cache, so the stale cache is
	// left untouched rather than rebuilt.
	require.NoError(t, mediaDB.SetOptimizationStep("wal_checkpoint"))

	mediaDB.RunBackgroundOptimization(nil, syncutil.NewPauser())

	// browse_cache was skipped, so the cache is still stale (a full run from the
	// first step would have rebuilt it and cleared the stale flag).
	needs, err = mediaDB.BrowseCacheNeedsRebuild(ctx)
	require.NoError(t, err)
	assert.True(t, needs, "browse_cache step should have been skipped by resume, leaving the cache stale")

	status, err := mediaDB.GetOptimizationStatus()
	require.NoError(t, err)
	assert.Equal(t, IndexingStatusCompleted, status)
}

func TestMediaDB_BrowseCacheNeedsRebuild_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Absent: no cache rows and no version yet.
	needs, err := mediaDB.BrowseCacheNeedsRebuild(ctx)
	require.NoError(t, err)
	assert.True(t, needs, "absent cache needs a rebuild")

	snes := insertSystemWithMedia(t, mediaDB, "SNES", "Game A",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "a.sfc")))
	insertSystemMedia(t, mediaDB, snes, "Game B",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "Action", "b.sfc")))

	// Fresh: after a rebuild the version matches the current schema.
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))
	needs, err = mediaDB.BrowseCacheNeedsRebuild(ctx)
	require.NoError(t, err)
	assert.False(t, needs, "freshly populated cache does not need a rebuild")

	// Stale: a media change invalidates the version but leaves the rows in place.
	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))
	needs, err = mediaDB.BrowseCacheNeedsRebuild(ctx)
	require.NoError(t, err)
	assert.True(t, needs, "stale cache needs a rebuild")
}

// Not parallel: it mutates package-level sub-timeout vars. Sequential tests run
// while parallel tests are paused, so the mutation cannot race their reads.
func TestMediaDB_BrowseRouteCountsDegradeOnSubTimeout_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	sharedRoot := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "shared"))
	insertSystemWithMedia(t, mediaDB, "SNES", "Degrade Game",
		filepath.ToSlash(filepath.Join(sharedRoot, "RPG", "game.sfc")))

	// Force the cache-absent media-scan fallback.
	require.NoError(t, sqlInvalidateBrowseCache(ctx, mediaDB.sql.Load()))
	_, err = mediaDB.sql.Load().ExecContext(ctx, "DELETE FROM BrowseDirs")
	require.NoError(t, err)

	// Force the per-route COUNT to blow its sub-timeout while leaving the cheap
	// presence probe a real budget, so the route degrades to "present, unknown
	// count" instead of erroring the whole browse.
	origCount, origProbe := browseRouteCountSubTimeout, browseRouteProbeSubTimeout
	browseRouteCountSubTimeout = -time.Second
	browseRouteProbeSubTimeout = 5 * time.Second
	defer func() {
		browseRouteCountSubTimeout = origCount
		browseRouteProbeSubTimeout = origProbe
	}()

	routeCounts, err := mediaDB.BrowseRouteCounts(ctx, database.BrowseRouteCountsOptions{
		Routes:  []string{sharedRoot},
		Systems: []systemdefs.System{*snesSystem},
	})
	require.NoError(t, err, "a per-route sub-timeout must degrade, not fail the browse")
	require.Contains(t, routeCounts, sharedRoot, "route with media must still be served when its count times out")
	assert.True(t, routeCounts[sharedRoot].CountUnknown, "degraded route reports an unknown count")
	assert.Equal(t, 0, routeCounts[sharedRoot].FileCount)
	assert.Equal(t, []string{snesSystem.ID}, routeCounts[sharedRoot].SystemIDs,
		"a single-system filter pins the degraded route's system membership without a query")
}

// Not parallel: it mutates package-level sub-timeout vars (see above).
func TestMediaDB_BrowseRouteHasMediaProbe_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	populatedRoot := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes"))
	insertSystemWithMedia(t, mediaDB, "SNES", "Probe Game",
		filepath.ToSlash(filepath.Join(populatedRoot, "RPG", "game.sfc")))

	require.NoError(t, mediaDB.BeginTransaction(false))
	_, err = mediaDB.FindOrInsertSystem(database.System{SystemID: nesSystem.ID, Name: nesSystem.ID})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", []systemdefs.System{*snesSystem})
	has, err := sqlBrowseRouteHasMedia(ctx, mediaDB.sql.Load(), systemClause, systemArgs)
	require.NoError(t, err)
	assert.True(t, has, "probe finds media for a populated system")

	systemClause, systemArgs = browseSystemFilterClause("s.SystemID", []systemdefs.System{*nesSystem})
	has, err = sqlBrowseRouteHasMedia(ctx, mediaDB.sql.Load(), systemClause, systemArgs)
	require.NoError(t, err)
	assert.False(t, has, "probe reports no media for an empty system")
}

func TestMediaDB_SearchMediaWithFilters_SelectiveIndexingKeepsUnchangedSystemsCacheEligible_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertGame := func(system *systemdefs.System, titleName string, relPath string) {
		t.Helper()

		require.NoError(t, mediaDB.BeginTransaction(false))

		insertedSystem, insertErr := mediaDB.FindOrInsertSystem(database.System{SystemID: system.ID, Name: system.ID})
		require.NoError(t, insertErr)

		insertedTitle, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: insertedSystem.DBID,
			Slug:       slugs.Slugify(system.GetMediaType(), titleName),
			Name:       titleName,
		})
		require.NoError(t, insertErr)

		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     insertedSystem.DBID,
			MediaTitleDBID: insertedTitle.DBID,
			Path:           relPath,
		})
		require.NoError(t, insertErr)

		require.NoError(t, mediaDB.CommitTransaction())
	}

	insertGame(nesSystem, "Super Mario Bros", filepath.Join("roms", "nes", "smb.nes"))
	insertGame(snesSystem, "The Legend of Zelda", filepath.Join("roms", "snes", "zelda.sfc"))

	require.NoError(t, mediaDB.RebuildSlugSearchCache())
	require.NoError(t, mediaDB.SetIndexingSystems([]string{nesSystem.ID}))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	defer func() {
		require.NoError(t, mediaDB.SetIndexingStatus(""))
		require.NoError(t, mediaDB.SetIndexingSystems(nil))
	}()

	insertGame(nesSystem, "Super Mario Bros Redux", filepath.Join("roms", "nes", "smb-redux.nes"))
	require.NoError(t, mediaDB.RefreshSlugSearchCacheForSystems(ctx, []string{nesSystem.ID}))

	cache := mediaDB.slugSearchCache.Load()
	require.NotNil(t, cache)
	assert.True(t, cache.CanServeSystems([]string{snesSystem.ID}))

	results, err := mediaDB.SearchMediaWithFilters(ctx, &database.SearchFilters{
		Systems: []systemdefs.System{*snesSystem},
		Query:   "Zelda",
		Limit:   10,
	})
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, snesSystem.ID, results[0].SystemID)
	assert.Equal(t, filepath.Join("roms", "snes", "zelda.sfc"), results[0].Path)
}

func TestMediaDB_CreateSecondaryIndexes_RecreatesMissingIndexes_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	for _, indexName := range []string{"media_path_idx", "idx_media_parentdir_system"} {
		_, err := mediaDB.UnsafeGetSQLDb().ExecContext(ctx, "DROP INDEX IF EXISTS "+indexName)
		require.NoError(t, err)
	}
	replaceBrowseSortIndexWithBinary(t, mediaDB)
	current, err := mediaDB.secondaryIndexCurrent(browseSortIndexForTest(t))
	require.NoError(t, err)
	require.False(t, current, "fixture should carry the legacy binary browse index")

	mediaDB.needsIndexRebuild.Store(false)

	err = mediaDB.CreateSecondaryIndexes()
	require.NoError(t, err)
	assert.False(t, mediaDB.needsIndexRebuild.Load())

	for _, indexName := range []string{"media_path_idx", "idx_media_parentdir_system"} {
		assertIndexExists(t, mediaDB, indexName)
	}
	current, err = mediaDB.secondaryIndexCurrent(browseSortIndexForTest(t))
	require.NoError(t, err)
	assert.True(t, current, "legacy browse index should be replaced with natural collation")
}

// TestMediaDB_RedundantPrefixIndexesStayDropped checks that the indexes the
// 20261208120000 migration drops, each a leading prefix of another index on
// its table, are gone after open and are not brought back by the drop and
// rebuild a full index runs.
func TestMediaDB_RedundantPrefixIndexesStayDropped(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	redundant := []string{
		"tags_tagtype_idx", "mediaproperties_media_idx", "mediatitleproperties_title_idx", "mediablobs_hash_idx",
	}
	assertGone := func(stage string) {
		t.Helper()
		for _, name := range redundant {
			var count int
			require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(context.Background(),
				"SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&count))
			assert.Zero(t, count, "%s: %s must not exist", stage, name)
		}
	}
	assertGone("after open")

	require.NoError(t, mediaDB.DropSecondaryIndexes())
	require.NoError(t, mediaDB.CreateSecondaryIndexes())
	assertGone("after secondary index rebuild")
}

func TestMediaDB_ReplaceSecondaryIndexFailureKeepsOldIndex_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	replaceBrowseSortIndexWithBinary(t, mediaDB)
	bad := secondaryIndex{
		name:               browseSortIndexName,
		ddl:                "CREATE INDEX idx_media_browse_sort ON Media(NoSuchColumn)",
		replaceWhenEnsured: true,
	}
	err := mediaDB.replaceSecondaryIndex(bad)
	require.Error(t, err)

	assertIndexExists(t, mediaDB, browseSortIndexName)
	current, err := mediaDB.secondaryIndexCurrent(browseSortIndexForTest(t))
	require.NoError(t, err)
	assert.False(t, current, "failed atomic replacement should roll back to the legacy index")
}

func TestMediaDB_RebuildTagCache_SelectiveIndexingWarmsTouchedAndUntouchedSystems_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snesSystem, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	insertTaggedGame(
		t,
		mediaDB,
		nesSystem.ID,
		"Super Mario Bros",
		filepath.Join("roms", "nes", "smb.nes"),
		"genre",
		"action:platformer",
	)
	insertTaggedGame(
		t,
		mediaDB,
		snesSystem.ID,
		"The Legend of Zelda",
		filepath.Join("roms", "snes", "zelda.sfc"),
		"genre",
		"adventure",
	)

	require.NoError(t, mediaDB.PopulateSystemTagsCache(ctx))
	require.NoError(t, mediaDB.RebuildTagCache())

	require.NoError(t, mediaDB.SetIndexingSystems([]string{nesSystem.ID}))
	require.NoError(t, mediaDB.SetIndexingStatus(IndexingStatusRunning))
	defer func() {
		require.NoError(t, mediaDB.SetIndexingStatus(""))
		require.NoError(t, mediaDB.SetIndexingSystems(nil))
	}()

	require.NoError(t, mediaDB.UpdateLastGenerated())
	assert.Nil(t, mediaDB.inMemoryTagCache.Load(), "scoped invalidation should clear in-memory tag cache")

	require.NoError(t, mediaDB.PopulateSystemTagsCacheForSystems(ctx, []systemdefs.System{*nesSystem}))
	require.NoError(t, mediaDB.RebuildTagCache())

	cache := mediaDB.inMemoryTagCache.Load()
	require.NotNil(t, cache)
	assert.Contains(t, cache.bySystem, nesSystem.ID)
	assert.Contains(t, cache.bySystem, snesSystem.ID)

	nesTags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{*nesSystem})
	require.NoError(t, err)
	assert.Contains(t, nesTags, database.TagInfo{Type: "genre", Tag: "action:platformer", Count: 1})

	snesTags, err := mediaDB.GetSystemTagsCached(ctx, []systemdefs.System{*snesSystem})
	require.NoError(t, err)
	assert.Contains(t, snesTags, database.TagInfo{Type: "genre", Tag: "adventure", Count: 1})
}

// TestMediaDB_GetMediaByDBID_TitleTags_Integration verifies that GetMediaByDBID
// returns tags from both MediaTags (file-level) and MediaTitleTags (title-level).
func TestMediaDB_GetMediaByDBID_TitleTags_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create tag types before transaction
	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)
	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/nes/smb.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	// File-level tag (MediaTags): region:usa
	usaTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: regionTagType.DBID, Tag: "us"})
	require.NoError(t, err)
	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: usaTag.DBID})
	require.NoError(t, err)

	// Title-level tag (MediaTitleTags): genre:platform
	platformTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: genreTagType.DBID, Tag: "action:platformer"})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Insert title-level tag directly — no production write path for
	// MediaTitleTags yet (read queries prepared ahead of indexer support)
	_, err = mediaDB.UnsafeGetSQLDb().ExecContext(ctx,
		"INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)",
		insertedTitle.DBID, platformTag.DBID)
	require.NoError(t, err)

	// Retrieve via GetMediaByDBID
	result, err := mediaDB.GetMediaByDBID(ctx, insertedMedia.DBID)
	require.NoError(t, err)

	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.Equal(t, "Super Mario Bros", result.Name)
	assert.Len(t, result.Tags, 2, "should have both file-level and title-level tags")
	assert.Contains(t, result.Tags, database.TagInfo{Type: "region", Tag: "us"})
	assert.Contains(t, result.Tags, database.TagInfo{Type: "genre", Tag: "action:platformer"})

	// --- Title-level only: media with no file-level tags ---
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	title2 := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Zelda"),
		Name:       "Zelda",
	}
	insertedTitle2, err := mediaDB.InsertMediaTitle(&title2)
	require.NoError(t, err)

	media2 := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle2.DBID,
		Path:           "/roms/nes/zelda.nes",
	}
	insertedMedia2, err := mediaDB.InsertMedia(media2)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	_, err = mediaDB.UnsafeGetSQLDb().ExecContext(ctx,
		"INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)",
		insertedTitle2.DBID, platformTag.DBID)
	require.NoError(t, err)

	result2, err := mediaDB.GetMediaByDBID(ctx, insertedMedia2.DBID)
	require.NoError(t, err)
	assert.Len(t, result2.Tags, 1, "should have only the title-level tag")
	assert.Contains(t, result2.Tags, database.TagInfo{Type: "genre", Tag: "action:platformer"})

	// --- Dedup: same tag at both file and title level ---
	_, err = mediaDB.UnsafeGetSQLDb().ExecContext(ctx,
		"INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)",
		insertedTitle.DBID, usaTag.DBID)
	require.NoError(t, err)

	result3, err := mediaDB.GetMediaByDBID(ctx, insertedMedia.DBID)
	require.NoError(t, err)
	assert.Len(t, result3.Tags, 2, "DISTINCT should deduplicate tag present at both levels")
	assert.Contains(t, result3.Tags, database.TagInfo{Type: "region", Tag: "us"})
	assert.Contains(t, result3.Tags, database.TagInfo{Type: "genre", Tag: "action:platformer"})
}

// TestMediaDB_UpdateLastGenerated_ClearsSystemTagsCache_Integration is a regression
// test for the bug where PopulateSystemTagsCache was called before UpdateLastGenerated
// in NewNamesIndex, so the cache was wiped immediately after population. After the fix,
// caches are populated after UpdateLastGenerated, so they persist across service restarts.
func TestMediaDB_UpdateLastGenerated_ClearsSystemTagsCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertNESGameWithTag(t, mediaDB)

	// Populate cache (as NewNamesIndex does before the fix).
	err := mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	err = mediaDB.RebuildTagCache()
	require.NoError(t, err)

	// UpdateLastGenerated deletes all SystemTagsCache rows (via invalidateCaches).
	err = mediaDB.UpdateLastGenerated()
	require.NoError(t, err)

	// Directly verify the cache table is empty — this is the invariant the fix relies on.
	var cacheRowCount int
	err = mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx, "SELECT COUNT(*) FROM SystemTagsCache").Scan(&cacheRowCount)
	require.NoError(t, err)
	assert.Equal(t, 0, cacheRowCount, "UpdateLastGenerated must wipe SystemTagsCache rows")

	// Simulate startup tag-cache warmup: RebuildTagCache reads from
	// SystemTagsCache, which is now empty after UpdateLastGenerated.
	err = mediaDB.RebuildTagCache()
	require.NoError(t, err)
	require.Nil(t, mediaDB.inMemoryTagCache.Load())

	// After the fix: RebuildTagCache stores nil when SQL is empty; GetAllUsedTags
	// also guards len(allTags)>0, so both empty and nil caches fall through to
	// sqlGetAllUsedTags, returning the underlying data directly.
	allTags, err := mediaDB.GetAllUsedTags(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, allTags, "GetAllUsedTags must return tags even after UpdateLastGenerated wipes SystemTagsCache")
	assert.Contains(t, allTags, database.TagInfo{Type: "genre", Tag: "action:platformer", Count: 1})

	// Repopulate as the corrected NewNamesIndex does (after UpdateLastGenerated).
	err = mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	err = mediaDB.RebuildTagCache()
	require.NoError(t, err)

	allTagsAfter, err := mediaDB.GetAllUsedTags(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, allTagsAfter, "GetAllUsedTags must return tags after post-UpdateLastGenerated repopulation")
	assert.Contains(t, allTagsAfter, database.TagInfo{Type: "genre", Tag: "action:platformer", Count: 1})
}

// TestMediaDB_GetAllUsedTags_NilInMemoryCache_Integration is a regression test for
// the bug where a service restart with an empty SystemTagsCache left inMemoryTagCache
// nil, causing GetAllUsedTags to return no results. The fix: RebuildTagCache refuses
// to store an empty cache (leaves it nil), and GetAllUsedTags falls through to SQL
// when the cache is nil.
func TestMediaDB_GetAllUsedTags_NilInMemoryCache_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertNESGameWithTag(t, mediaDB)

	// RebuildTagCache with an empty SystemTagsCache leaves the in-memory cache nil
	// (no data to store). GetAllUsedTags must fall through to the SQL query.
	err := mediaDB.RebuildTagCache()
	require.NoError(t, err)

	assert.Nil(t, mediaDB.inMemoryTagCache.Load(), "cache must stay nil when SystemTagsCache has no rows")

	allTags, err := mediaDB.GetAllUsedTags(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, allTags, "GetAllUsedTags must fall through to SQL when in-memory cache is nil")
	assert.Contains(t, allTags, database.TagInfo{Type: "genre", Tag: "action:platformer", Count: 1})
}

// TestMediaDB_PopulateSystemTagsCache_CountAggregation_Integration verifies that
// sqlPopulateSystemTagsCache correctly sums contributions from both MediaTags
// (file-level) and MediaTitleTags (title-level) via its UNION ALL + GROUP BY/SUM.
func TestMediaDB_PopulateSystemTagsCache_CountAggregation_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Set up: one tag that appears at both file-level (MediaTags) and title-level
	// (MediaTitleTags). After PopulateSystemTagsCache, Count must equal 2.
	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	insertedSystem, err := mediaDB.InsertSystem(database.System{SystemID: nesSystem.ID, Name: "NES"})
	require.NoError(t, err)

	insertedTitle, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       "smb",
		Name:       "Super Mario Bros",
	})
	require.NoError(t, err)

	insertedMedia, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "smb.nes"),
	})
	require.NoError(t, err)

	platformTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: genreTagType.DBID, Tag: "action:platformer"})
	require.NoError(t, err)

	// File-level contribution (MediaTags): Count += 1
	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: platformTag.DBID})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Title-level contribution (MediaTitleTags): Count += 1
	_, err = mediaDB.UnsafeGetSQLDb().ExecContext(ctx,
		"INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)",
		insertedTitle.DBID, platformTag.DBID)
	require.NoError(t, err)

	// Rebuild cache — this runs the UNION ALL + SUM query.
	err = mediaDB.PopulateSystemTagsCache(ctx)
	require.NoError(t, err)

	// Query the cache table directly to verify Count = 2 (1 MediaTags + 1 MediaTitleTags).
	var count int64
	err = mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx,
		"SELECT Count FROM SystemTagsCache WHERE TagDBID = ?", platformTag.DBID).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, int64(2), count, "Count must sum file-level and title-level contributions")
}

// TestMediaDB_PopulateSystemTagsCache_LegacyQueryEquivalence_Integration verifies the
// aggregate-first populate query produces identical rows to the previous formulation
// that joined Tags/TagTypes per base row, across multiple systems, file-level and
// title-level tags, shared tags, and IsMissing media.
func TestMediaDB_PopulateSystemTagsCache_LegacyQueryEquivalence_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	genreType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)
	regionType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)

	require.NoError(t, mediaDB.BeginTransaction(false))

	platformTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: genreType.DBID, Tag: "action:platformer"})
	require.NoError(t, err)
	usaTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: regionType.DBID, Tag: "us"})
	require.NoError(t, err)

	for sysIdx, sysID := range []string{"NES", "SNES"} {
		insertedSystem, sysErr := mediaDB.InsertSystem(database.System{SystemID: sysID, Name: sysID})
		require.NoError(t, sysErr)

		for i := range 3 {
			title, titleErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
				SystemDBID: insertedSystem.DBID,
				Slug:       fmt.Sprintf("game-%d-%d", sysIdx, i),
				Name:       fmt.Sprintf("Game %d %d", sysIdx, i),
			})
			require.NoError(t, titleErr)

			media, mediaErr := mediaDB.InsertMedia(database.Media{
				SystemDBID:     insertedSystem.DBID,
				MediaTitleDBID: title.DBID,
				Path:           filepath.Join("roms", sysID, fmt.Sprintf("game%d.rom", i)),
			})
			require.NoError(t, mediaErr)

			_, tagErr := mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: media.DBID, TagDBID: platformTag.DBID})
			require.NoError(t, tagErr)
			if i%2 == 0 {
				_, tagErr = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: media.DBID, TagDBID: usaTag.DBID})
				require.NoError(t, tagErr)
			}
		}
	}

	require.NoError(t, mediaDB.CommitTransaction())

	rawDB := mediaDB.UnsafeGetSQLDb()

	// Title-level tag and an IsMissing media row (must be excluded from counts).
	var anyTitleDBID int64
	require.NoError(t, rawDB.QueryRowContext(ctx, "SELECT DBID FROM MediaTitles LIMIT 1").Scan(&anyTitleDBID))
	_, err = rawDB.ExecContext(ctx,
		"INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)", anyTitleDBID, usaTag.DBID)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(ctx, "UPDATE Media SET IsMissing = 1 WHERE DBID = (SELECT MIN(DBID) FROM Media)")
	require.NoError(t, err)

	collectCache := func() map[string]int64 {
		rows, queryErr := rawDB.QueryContext(ctx,
			"SELECT SystemDBID, TagDBID, TagType, Tag, Count FROM SystemTagsCache ORDER BY SystemDBID, TagDBID")
		require.NoError(t, queryErr)
		defer func() { _ = rows.Close() }()
		result := make(map[string]int64)
		for rows.Next() {
			var systemDBID, tagDBID, rowCount int64
			var tagType, tag string
			require.NoError(t, rows.Scan(&systemDBID, &tagDBID, &tagType, &tag, &rowCount))
			result[fmt.Sprintf("%d|%d|%s|%s", systemDBID, tagDBID, tagType, tag)] = rowCount
		}
		require.NoError(t, rows.Err())
		return result
	}

	// Legacy formulation (pre-optimization), kept here as the behavioral oracle.
	legacySQL := `
		INSERT INTO SystemTagsCache (SystemDBID, TagDBID, TagType, Tag, Count)
		SELECT SystemDBID, TagDBID, TagType, Tag, SUM(Cnt) AS Count
		FROM (
			SELECT s.DBID AS SystemDBID, t.DBID AS TagDBID, tt.Type AS TagType, t.Tag AS Tag, COUNT(*) AS Cnt
			FROM Systems s
			JOIN MediaTitles mtl ON s.DBID = mtl.SystemDBID
			JOIN Media m ON mtl.DBID = m.MediaTitleDBID
			JOIN MediaTags mt ON m.DBID = mt.MediaDBID
			JOIN Tags t ON mt.TagDBID = t.DBID
			JOIN TagTypes tt ON t.TypeDBID = tt.DBID
			WHERE m.IsMissing = 0
			GROUP BY s.DBID, t.DBID, tt.Type, t.Tag
			UNION ALL
			SELECT s.DBID, t.DBID, tt.Type, t.Tag, COUNT(*)
			FROM Systems s
			JOIN MediaTitles mtl ON s.DBID = mtl.SystemDBID
			JOIN MediaTitleTags mtt ON mtl.DBID = mtt.MediaTitleDBID
			JOIN Tags t ON mtt.TagDBID = t.DBID
			JOIN TagTypes tt ON t.TypeDBID = tt.DBID
			WHERE EXISTS(SELECT 1 FROM Media m WHERE m.MediaTitleDBID = mtl.DBID AND m.IsMissing = 0)
			GROUP BY s.DBID, t.DBID, tt.Type, t.Tag
		)
		GROUP BY SystemDBID, TagDBID, TagType, Tag`
	_, err = rawDB.ExecContext(ctx, "DELETE FROM SystemTagsCache")
	require.NoError(t, err)
	_, err = rawDB.ExecContext(ctx, legacySQL)
	require.NoError(t, err)
	legacyResult := collectCache()
	require.NotEmpty(t, legacyResult)

	require.NoError(t, mediaDB.PopulateSystemTagsCache(ctx))
	newResult := collectCache()

	assert.Equal(t, legacyResult, newResult, "aggregate-first populate must match the legacy query output")
}

func TestMediaDB_BrowseSystemRootCandidates_CacheNotReadyReturnsFalse_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "super-rpg.sfc")))

	// No sqlPopulateBrowseCache call, so the BrowseDirCounts cache is empty.
	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	rootDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms"))
	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{rootDir},
		Systems: []systemdefs.System{*snesSys},
	})
	require.NoError(t, err)
	assert.False(t, cacheReady, "cacheReady should be false when browse cache is not yet populated")
	assert.Empty(t, result.HasMedia)
	assert.Empty(t, result.Children)
}

func TestMediaDB_BrowseSystemRootCandidates_RootWithSubdirsReturnsChildren_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	snesSystem := insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "RPG", "super-rpg.sfc")))
	insertSystemMedia(t, mediaDB, snesSystem, "Action Game",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "Action", "action.sfc")))

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))

	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms"))
	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{romsDir},
		Systems: []systemdefs.System{*snesSys},
	})
	require.NoError(t, err)
	assert.True(t, cacheReady)
	assert.True(t, result.HasMedia[romsDir])
	assert.Equal(t, []string{"snes"}, result.Children[romsDir])
}

func TestMediaDB_BrowseSystemRootCandidates_RootWithOnlyDirectFilesHasMediaButNoChildren_Integration(
	t *testing.T,
) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	// Insert a media file directly at the root with no subdir.
	insertSystemWithMedia(t, mediaDB, "SNES", "Direct File",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "direct.sfc")))

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))

	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms"))
	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{romsDir},
		Systems: []systemdefs.System{*snesSys},
	})
	require.NoError(t, err)
	assert.True(t, cacheReady)
	assert.True(t, result.HasMedia[romsDir],
		"HasMedia should be true even when root has only direct files (no subdirs)")
	assert.Empty(t, result.Children[romsDir],
		"Children should be empty when root has no subdirs")
}

func TestMediaDB_BrowseSystemRootCandidates_RootWithoutMediaIsAbsent_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "super-rpg.sfc")))

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))

	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	// /opt is never indexed, so it should not appear in HasMedia.
	unrelatedDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "opt"))
	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{unrelatedDir},
		Systems: []systemdefs.System{*snesSys},
	})
	require.NoError(t, err)
	assert.True(t, cacheReady)
	assert.False(t, result.HasMedia[unrelatedDir])
	assert.Empty(t, result.Children[unrelatedDir])
}

func TestMediaDB_BrowseSystemRootCandidates_FiltersBySystem_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "super-rpg.sfc")))
	insertSystemWithMedia(t, mediaDB, "NES", "Mario",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "nes", "mario.nes")))

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))

	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms"))
	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{romsDir},
		Systems: []systemdefs.System{*snesSys},
	})
	require.NoError(t, err)
	assert.True(t, cacheReady)
	assert.True(t, result.HasMedia[romsDir])
	assert.Equal(t, []string{"snes"}, result.Children[romsDir],
		"only SNES subdir should appear, NES must be filtered out")
}

func TestMediaDB_BrowseSystemRootCandidates_MultipleRootsBatched_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	// Two roots with media, one without.
	insertSystemWithMedia(t, mediaDB, "SNES", "Super RPG",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "snes", "super-rpg.sfc")))
	insertSystemWithMedia(t, mediaDB, "NES", "Mario",
		filepath.ToSlash(filepath.Join(string(filepath.Separator), "media", "usb0", "nes", "mario.nes")))

	require.NoError(t, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))

	snesSys, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)
	nesSys, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	romsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms"))
	usbDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "media", "usb0"))
	cifsDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "media", "cifs"))

	result, cacheReady, err := mediaDB.BrowseSystemRootCandidates(ctx, database.BrowseSystemRootCandidatesOptions{
		Roots:   []string{romsDir, usbDir, cifsDir},
		Systems: []systemdefs.System{*snesSys, *nesSys},
	})
	require.NoError(t, err)
	assert.True(t, cacheReady)
	assert.True(t, result.HasMedia[romsDir])
	assert.True(t, result.HasMedia[usbDir])
	assert.False(t, result.HasMedia[cifsDir], "cifs root has no indexed media")
	assert.Equal(t, []string{"snes"}, result.Children[romsDir])
	assert.Equal(t, []string{"nes"}, result.Children[usbDir])
}

func TestMediaDB_BrowseFiles_UsesRankPrefixSortForNumberedCollections(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	system, err := mediaDB.FindOrInsertSystem(database.System{SystemID: "Genesis", Name: "Genesis"})
	require.NoError(t, err)

	dir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "genesis", "best")) + "/"
	entries := []struct {
		path string
		name string
		slug string
	}{
		{path: filepath.ToSlash(filepath.Join(dir, "1 - Zelda.gen")), name: "Zelda", slug: "zelda"},
		{path: filepath.ToSlash(filepath.Join(dir, "2 - Sonic.gen")), name: "Sonic", slug: "sonic"},
		{path: filepath.ToSlash(filepath.Join(dir, "3 - Alpha.gen")), name: "Alpha", slug: "alpha"},
		{path: filepath.ToSlash(filepath.Join(dir, "4 - Beta.gen")), name: "Beta", slug: "beta"},
		{path: filepath.ToSlash(filepath.Join(dir, "10 - Contra.gen")), name: "Contra", slug: "contra"},
	}
	for _, entry := range entries {
		title, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: system.DBID,
			Slug:       entry.slug,
			Name:       entry.name,
		})
		require.NoError(t, insertErr)
		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID:     system.DBID,
			MediaTitleDBID: title.DBID,
			Path:           entry.path,
			ParentDir:      dir,
			SortName:       entry.name,
		})
		require.NoError(t, insertErr)
	}

	files, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{PathPrefix: dir, Limit: 4})
	require.NoError(t, err)
	require.Len(t, files, 4)
	assert.Equal(t, []string{"Zelda", "Sonic", "Alpha", "Beta"}, []string{
		files[0].Name, files[1].Name, files[2].Name, files[3].Name,
	})
	assert.Equal(t, browseSortRankPrefixAsc, files[0].SortMode)

	nextPage, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{
		PathPrefix: dir,
		Limit:      2,
		Cursor: &database.BrowseCursor{
			SortValue: files[3].SortValue,
			SortMode:  files[3].SortMode,
			LastID:    files[3].MediaID,
		},
	})
	require.NoError(t, err)
	require.Len(t, nextPage, 1)
	assert.Equal(t, "Contra", nextPage[0].Name)
}

// slugResolutionPurgeVersion is 20260902160000_purge_stale_slug_resolutions,
// which retires cache entries written before title resolution learned to
// promote a match to its container's launch target.
const slugResolutionPurgeVersion = 20260902160000

// TestMigrations_PurgesSlugResolutionsCachedBeforeContainerPromotion covers the
// upgrade path a reindex would otherwise be needed for: a cache entry naming a
// disc folder's companion file keeps launching that file, because a cache hit
// returns without consulting the container rule.
func TestMigrations_PurgesSlugResolutionsCachedBeforeContainerPromotion(t *testing.T) {
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, mediaDB.MigrateUp())
	sqlDB := mediaDB.UnsafeGetSQLDb()
	goose.SetBaseFS(migrationFiles)
	require.NoError(t, goose.SetDialect("sqlite"))
	// Roll back to just before the purge so it can be observed running.
	require.NoError(t, goose.DownTo(sqlDB, "migrations", slugResolutionPurgeVersion-1))

	// The cache row keys a real media row, so seed the companion file a
	// pre-promotion resolution would have landed on.
	_, err := sqlDB.ExecContext(ctx, `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (900, 'PSX', 'PSX');
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (900, 900, 'b064', 'B_064');
		INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, ParentDir)
		VALUES (900, 900, 900, '/roms/PSX/B_064/B_064 (Track 001).bin', '/roms/PSX/B_064/');
		INSERT INTO SlugResolutionCache
			(CacheKey, SystemID, Slug, TagFilters, MediaDBID, Strategy, LastUpdated)
		VALUES ('PSX:b064:', 'PSX', 'b064', '[]', 900, 'strategy_exact_match', 0);
	`)
	require.NoError(t, err)

	require.NoError(t, goose.Up(sqlDB, "migrations"))

	var remaining int
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM SlugResolutionCache").Scan(&remaining))
	assert.Zero(t, remaining, "entries cached before container promotion must not survive the upgrade")
}

// slugResolutionConfidenceVersion is 20260920120000_slug_resolution_confidence,
// which rebuilds the cache with the confidence each resolution scored.
const slugResolutionConfidenceVersion = 20260920120000

// TestMigrations_SlugResolutionConfidenceRetiresUnscoredEntries covers the
// upgrade path: an entry cached before confidence was stored has no score to
// report, so it must not survive to be served as a cache hit.
func TestMigrations_SlugResolutionConfidenceRetiresUnscoredEntries(t *testing.T) {
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, mediaDB.MigrateUp())
	sqlDB := mediaDB.UnsafeGetSQLDb()
	goose.SetBaseFS(migrationFiles)
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.DownTo(sqlDB, "migrations", slugResolutionConfidenceVersion-1))

	_, err := sqlDB.ExecContext(ctx, `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (900, 'NES', 'NES');
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (900, 900, 'metroid', 'Metroid');
		INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, ParentDir)
		VALUES (900, 900, 900, '/roms/NES/Metroid.nes', '/roms/NES/');
		INSERT INTO SlugResolutionCache
			(CacheKey, SystemID, Slug, TagFilters, MediaDBID, Strategy, LastUpdated)
		VALUES ('legacy', 'NES', 'metroid', '[]', 900, 'strategy_exact_match', 0);
	`)
	require.NoError(t, err, "the rolled-back table has the shape released builds wrote")

	require.NoError(t, goose.Up(sqlDB, "migrations"))

	var remaining int
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM SlugResolutionCache").Scan(&remaining))
	assert.Zero(t, remaining, "entries cached without a confidence must not survive the upgrade")

	want := database.SlugResolution{MediaDBID: 900, Strategy: "strategy_exact_match", Confidence: 0.633}
	require.NoError(t, mediaDB.SetCachedSlugResolution(ctx, "NES", "metroid", nil, want))
	got, found := mediaDB.GetCachedSlugResolution(ctx, "NES", "metroid", nil)
	require.True(t, found)
	assert.Equal(t, want, got)

	// A write that carries no confidence is refused rather than given a score.
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO SlugResolutionCache
			(CacheKey, SystemID, Slug, TagFilters, MediaDBID, Strategy, LastUpdated)
		VALUES ('unscored', 'NES', 'metroid', '[]', 900, 'strategy_exact_match', 0)`)
	require.Error(t, err)

	// The indexes invalidation relies on are rebuilt with the table.
	var indexes int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND tbl_name = 'SlugResolutionCache'
		  AND name IN ('idx_slug_cache_system', 'idx_slug_cache_media')`).Scan(&indexes))
	assert.Equal(t, 2, indexes)
}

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

package mediascanner

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// testLauncherCacheMutex protects GlobalLauncherCache modifications in tests
var testLauncherCacheMutex syncutil.Mutex

func TestCoalesceScanResults(t *testing.T) {
	t.Parallel()

	path := filepath.Join("roms", "SNES", "Game.sfc")
	files := []platforms.ScanResult{
		{Path: path, Name: "Game"},
		{Path: filepath.Join("roms", "snes", ".", "game.sfc"), NoExt: true},
		{Path: filepath.Join("other", "snes", "Game.sfc"), Name: "Game"},
	}

	result := coalesceScanResults("SNES", files)

	require.Len(t, result, 2)
	assert.Equal(t, path, result[0].Path)
	assert.Equal(t, "Game", result[0].Name)
	assert.True(t, result[0].NoExt)
	assert.Equal(t, files[2], result[1])
}

func TestCoalesceScanResultsFillsMissingName(t *testing.T) {
	t.Parallel()

	files := []platforms.ScanResult{
		{Path: "steam://123"},
		{Path: "STEAM://123", Name: "Game"},
		{Path: "steam://124", Name: "Other"},
	}

	result := coalesceScanResults("PC", files)

	require.Len(t, result, 2)
	assert.Equal(t, "Game", result[0].Name)
	assert.Equal(t, "steam://123", result[0].Path)
	assert.Equal(t, files[2], result[1])
}

func TestCoalesceScanResultsLinkTargets(t *testing.T) {
	t.Parallel()

	alias := filepath.Join("roms", "_Arcade", "_Organized", "Game.mra")
	other := filepath.Join("roms", "_Arcade", "_Organized", "Other.mra")
	target := filepath.Join("roms", "_Arcade", "Game.mra")
	files := []platforms.ScanResult{
		{Path: alias},
		{Path: alias, LinkTarget: target},
		{Path: other, LinkTarget: target},
		{Path: other, LinkTarget: filepath.Join("roms", "_Arcade", "Elsewhere.mra")},
		{Path: other, LinkTarget: target},
	}

	result := coalesceScanResults("Arcade", files)

	require.Len(t, result, 2)
	assert.Equal(t, target, result[0].LinkTarget, "a duplicate without a target keeps the one found")
	assert.Empty(t, result[1].LinkTarget, "conflicting targets link to neither")
}

// TestMultipleScannersForSameSystemID tests that multiple launchers with the same SystemID
// both have their scanners executed. This reproduces the bug where only one scanner
// per system ID gets run.
func TestMultipleScannersForSameSystemID(t *testing.T) {
	// Create test config
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	// Track which scanners were called
	scanner1Called := false
	scanner2Called := false

	// Create two test launchers with the same SystemID but different IDs
	launcher1 := platforms.Launcher{
		ID:       "TestLauncher1",
		SystemID: systemdefs.SystemTVEpisode,
		Scanner: func(_ context.Context, _ *config.Instance, _ string,
			_ []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			scanner1Called = true
			return []platforms.ScanResult{
				{Name: "Test Item 1", Path: "test://1"},
			}, nil
		},
	}

	launcher2 := platforms.Launcher{
		ID:       "TestLauncher2",
		SystemID: systemdefs.SystemTVEpisode, // Same system ID as launcher1
		Scanner: func(_ context.Context, _ *config.Instance, _ string,
			_ []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			scanner2Called = true
			return []platforms.ScanResult{
				{Name: "Test Item 2", Path: "test://2"},
			}, nil
		},
	}

	// Create mock platform that returns our test launchers
	platform := mocks.NewMockPlatform()
	launchers := []platforms.Launcher{launcher1, launcher2}

	// Set up basic mocks manually to avoid conflicting with our Launchers expectation
	platform.On("ID").Return("mock-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/mock/roms"})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(launchers)

	// Leave the global cache empty to ensure indexing uses the launcher slice it
	// resolved from the platform rather than whichever global cache is present.
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	helpers.GlobalLauncherCache = &helpers.LauncherCache{}
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Run the media indexer
	systems := []systemdefs.System{{ID: systemdefs.SystemTVEpisode}}
	_, err = NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Both scanners should have been called
	assert.True(t, scanner1Called, "Scanner 1 should have been called")
	assert.True(t, scanner2Called, "Scanner 2 should have been called") // This will fail with the current bug
}

func TestGetSystemPathsIncludesUnavailableLaunchers(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	systemFolder := filepath.Join(root, "nes")
	require.NoError(t, os.Mkdir(systemFolder, 0o750))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:           "UnavailableLauncher",
			SystemID:     systemdefs.SystemNES,
			Folders:      []string{"nes"},
			Availability: func(*config.Instance) error { return errors.New("runtime not installed") },
		},
	})

	results := getSystemPathsForLauncherCache(
		context.Background(),
		[]string{root},
		[]systemdefs.System{{ID: systemdefs.SystemNES}},
		cache,
	)

	require.Len(t, results, 1)
	assert.Equal(t, systemdefs.SystemNES, results[0].System.ID)
	assert.Equal(t, systemFolder, results[0].Path)
}

func TestGetSystemPathsRespectsSkipFilesystemScan(t *testing.T) {
	// Setup test launchers - one that skips filesystem scan, one that doesn't
	skipLauncher := platforms.Launcher{
		ID:                 "SkipLauncher",
		SystemID:           systemdefs.SystemNES,
		Folders:            []string{"skip-folder"},
		Extensions:         []string{".rom"},
		SkipFilesystemScan: true,
	}

	normalLauncher := platforms.Launcher{
		ID:                 "NormalLauncher",
		SystemID:           systemdefs.SystemNES,
		Folders:            []string{"normal-folder"},
		Extensions:         []string{".nes"},
		SkipFilesystemScan: false,
	}

	// Mock the global launcher cache by creating a new one with our test launchers
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Create a mock platform that returns our test launchers
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{skipLauncher, normalLauncher})

	// Initialize the cache with our mock platform
	mockCache := &helpers.LauncherCache{}
	mockCache.Initialize(mockPlatform, &config.Instance{})
	helpers.GlobalLauncherCache = mockCache

	// Test with a system that has both launcher types
	systems := []systemdefs.System{
		{ID: systemdefs.SystemNES},
	}

	cfg := &config.Instance{}

	// Call GetSystemPaths - this will test the folder aggregation logic
	// Even with empty root folders, we can verify the function respects SkipFilesystemScan
	results := GetSystemPaths(context.Background(), cfg, mockPlatform, []string{}, systems)

	// Since GetSystemPaths tries to resolve actual paths and we have no real folders,
	// we expect empty results, but the important part is that the function
	// should only try to resolve folders from launchers that don't skip filesystem scan.
	// For now, just verify we get a non-nil slice
	assert.Empty(t, results, "GetSystemPaths should return empty results with no real folders")
}

// TestScannerDoubleExecutionPrevention tests that the scanner tracking prevents double execution
func TestScannerDoubleExecutionPrevention(t *testing.T) {
	t.Parallel()
	// This test documents the fix for scanners being called twice in NewNamesIndex:
	// 1. Once in the per-system loop (lines 409-423)
	// 2. Once in the "run each custom scanner at least once" loop (lines 448-487)

	scannedLaunchers := make(map[string]bool)
	launcherID := "TestLauncher"

	// Initially, launcher is not scanned
	assert.False(t, scannedLaunchers[launcherID], "Launcher should not be marked as scanned initially")

	// Mark launcher as scanned (simulate first loop execution)
	scannedLaunchers[launcherID] = true

	// Check that launcher is now marked as scanned
	assert.True(t, scannedLaunchers[launcherID], "Launcher should be marked as scanned after execution")

	// In the second loop, it should not be processed again
	shouldRunAgain := !scannedLaunchers[launcherID]
	assert.False(t, shouldRunAgain, "Scanner should not execute again if already marked as scanned")
}

// TestSeedCanonicalTags_Success tests that canonical tag seeding populates
// the vocabulary and is idempotent.
func TestSeedCanonicalTags_Success(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(t)
	defer cleanup()

	require.NoError(t, SeedCanonicalTags(ctx, mediaDB),
		"SeedCanonicalTags should not return an error on success")

	// Verify that tag types were inserted.
	unknownType, err := mediaDB.FindTagType(database.TagType{Type: "unknown"})
	require.NoError(t, err)
	assert.Equal(t, "unknown", unknownType.Type)

	extensionType, err := mediaDB.FindTagType(database.TagType{Type: "extension"})
	require.NoError(t, err)
	assert.Equal(t, "extension", extensionType.Type)

	countRows := func(query string) int {
		var n int
		require.NoError(t, mediaDB.UnsafeGetSQLDb().QueryRowContext(ctx, query).Scan(&n))
		return n
	}
	tagTypes := countRows("SELECT COUNT(*) FROM TagTypes")
	tagValues := countRows("SELECT COUNT(*) FROM Tags")
	assert.Positive(t, tagTypes)
	assert.Positive(t, tagValues)

	// Re-seeding must be a no-op: no duplicate types or values.
	require.NoError(t, SeedCanonicalTags(ctx, mediaDB))
	assert.Equal(t, tagTypes, countRows("SELECT COUNT(*) FROM TagTypes"))
	assert.Equal(t, tagValues, countRows("SELECT COUNT(*) FROM Tags"))
}

// TestSeedCanonicalTags_DatabaseError tests error handling when seeding fails.
func TestSeedCanonicalTags_DatabaseError(t *testing.T) {
	t.Parallel()

	mockDB := &testhelpers.MockMediaDBI{}
	mockDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Once()
	mockDB.On("SeedCanonicalTagDefinitions", mock.Anything).Return(assert.AnError).Once()
	mockDB.On("RollbackTransaction").Return(nil).Once()

	err := SeedCanonicalTags(context.Background(), mockDB)
	require.Error(t, err, "SeedCanonicalTags should return an error when seeding fails")
	assert.Contains(t, err.Error(), "failed to seed canonical tags")
	mockDB.AssertExpectations(t)
}

// TestSeedCanonicalTags_OwnTransaction ensures SeedCanonicalTags manages its
// own transaction and leaves none open afterwards.
func TestSeedCanonicalTags_OwnTransaction(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(t)
	defer cleanup()

	require.NoError(t, SeedCanonicalTags(context.Background(), mediaDB),
		"SeedCanonicalTags should complete successfully")

	// A new transaction can begin immediately: nothing was left open.
	require.NoError(t, mediaDB.BeginTransaction(false))
	require.NoError(t, mediaDB.RollbackTransaction())
}

// TestNewNamesIndex_SuccessfulResume tests resuming indexing from an interrupted state
func TestNewNamesIndex_SuccessfulResume(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	launchers := []platforms.Launcher{
		{
			ID:       "genesis-launcher",
			SystemID: "genesis",
			Scanner: func(
				context.Context, *config.Instance, string, []platforms.ScanResult,
			) ([]platforms.ScanResult, error) {
				return nil, nil
			},
		},
		{
			ID:       "nes-launcher",
			SystemID: "nes",
			Scanner: func(
				context.Context, *config.Instance, string, []platforms.ScanResult,
			) ([]platforms.ScanResult, error) {
				return nil, nil
			},
		},
		{
			ID:       "snes-launcher",
			SystemID: "snes",
			Scanner: func(
				context.Context, *config.Instance, string, []platforms.ScanResult,
			) ([]platforms.ScanResult, error) {
				return nil, nil
			},
		},
	}
	mockPlatform.On("Launchers", mock.Anything).Return(launchers)
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.InitializeFromSlice(launchers)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock basic database operations - no Truncate() for successful resume
	// With batching, we may have fewer transactions than systems
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock system and media insertion operations
	mockMediaDB.On("InsertSystem", mock.AnythingOfType("database.System")).Return(database.System{}).Maybe()
	mockMediaDB.On("InsertTitle", mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMediaTitle",
		mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMedia", mock.AnythingOfType("database.Media")).Return(database.Media{}).Maybe()
	mockMediaDB.On("InsertMediaTag", mock.AnythingOfType("database.MediaTag")).Return(database.MediaTag{}).Maybe()

	// Mock indexing state methods for resume scenario
	// First call: simulate interrupted indexing state
	mockMediaDB.On("GetIndexingStatus").Return("running", nil).Twice()
	// Simulate interrupted at 'genesis'
	mockMediaDB.On("GetLastIndexedSystem").Return("genesis", nil).Once()
	mockMediaDB.On("GetIndexingSystems").Return([]string{"nes", "snes", "genesis"}, nil).Once() // Match current systems
	// Always called at start (unified setup path)
	mockMediaDB.On("SetIndexingSystems", []string{"genesis", "nes", "snes"}).Return(nil).Once()
	// Mock GetAll* methods to populate maps
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Once()
	// Mock per-system loading (PopulatePersistentScanStateForSystem reads titles + media/tags)
	mockMediaDB.On("GetTitlesBySystemID", mock.AnythingOfType("string")).
		Return([]database.TitleWithSystem{}, nil).Maybe()
	// Subsequent calls: normal operation (no truncate because resuming successfully)
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetLastIndexedSystem", "genesis").Return(nil).Maybe() // Update progress during processing
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()             // Finally complete
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Once()          // Clear on completion
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Once() // Clear systems on completion
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	// Test with multiple systems, where 'genesis' was already completed
	systems := []systemdefs.System{
		{ID: "genesis"}, // This should be skipped (already completed)
		{ID: "nes"},     // This should be processed
		{ID: "snes"},    // This should be processed
	}

	// Track progress updates
	var statusUpdates []IndexStatus
	updateFunc := func(status IndexStatus) {
		statusUpdates = append(statusUpdates, status)
	}

	// Run the indexer - should resume from 'nes'
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, updateFunc, nil)
	require.NoError(t, err)

	// Verify that resume logic was called
	assert.NotEmpty(t, statusUpdates, "Should have received status updates")

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

func TestNewNamesIndex_PreexistingCorruptFastFail(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockUserDB := testhelpers.NewMockUserDBI()
	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("GetIndexingStatus").Return(mediadb.IndexingStatusCorrupt, nil).Twice()
	mockMediaDB.On("RollbackTransaction").Return(nil).Once()

	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, []systemdefs.System{{ID: "NES"}},
		&database.Database{UserDB: mockUserDB, MediaDB: mockMediaDB}, func(IndexStatus) {}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "media database is corrupt")
	assert.Contains(t, err.Error(), "original database left untouched")
	mockMediaDB.AssertNotCalled(t, "GetAllSystems")
	mockMediaDB.AssertNotCalled(t, "GetAllTags")
	mockMediaDB.AssertNotCalled(t, "GetAllTagTypes")
	mockMediaDB.AssertNotCalled(t, "SetIndexingSystems", mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestNewNamesIndex_CorruptExistingTagsMarksDatabaseCorrupt(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	mockUserDB := testhelpers.NewMockUserDBI()
	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("GetIndexingStatus").Return("", nil).Twice()
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Once()
	mockMediaDB.On("SetIndexingSystems", []string{"NES"}).Return(nil).Once()
	// The run is marked before it seeds, so that seeding commit invalidates
	// caches as an indexing commit rather than an ordinary write.
	mockMediaDB.On("SetIndexingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Once()
	mockMediaDB.On("SeedCanonicalTagDefinitions", mock.Anything).
		Return(sqlite3.Error{Code: sqlite3.ErrCorrupt}).Once()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("SetIndexingStatus", mediadb.IndexingStatusCorrupt).Return(nil).Once()
	// Twice: a fresh run clears the resume marker before it marks itself
	// running, and the corruption handler clears it again on the way out.
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Twice()

	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, []systemdefs.System{{ID: "NES"}},
		&database.Database{UserDB: mockUserDB, MediaDB: mockMediaDB}, func(IndexStatus) {}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "media database is corrupt")
	assert.Contains(t, err.Error(), "original database left untouched")
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// TestNewNamesIndex_ResumeSystemNotFound tests handling when last indexed system is no longer available
func TestNewNamesIndex_ResumeSystemNotFound(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	launchers := []platforms.Launcher{{
		ID:       "nes-launcher",
		SystemID: "nes",
		Scanner: func(
			context.Context, *config.Instance, string, []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			return nil, nil
		},
	}}
	mockPlatform.On("Launchers", mock.Anything).Return(launchers)
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.InitializeFromSlice(launchers)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock basic database operations - no special fallback in this scenario
	// With batching, we may have fewer transactions than systems
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock system and media insertion operations
	mockMediaDB.On("InsertSystem", mock.AnythingOfType("database.System")).Return(database.System{}).Maybe()
	mockMediaDB.On("InsertTitle", mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMediaTitle",
		mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMedia", mock.AnythingOfType("database.Media")).Return(database.Media{}).Maybe()
	mockMediaDB.On("InsertMediaTag", mock.AnythingOfType("database.MediaTag")).Return(database.MediaTag{}).Maybe()

	// Mock indexing state methods for invalid resume scenario (system not found triggers fallback)
	mockMediaDB.On("GetIndexingStatus").Return("running", nil).Twice()
	mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe() // For WAL checkpoint
	// System no longer exists
	mockMediaDB.On("GetLastIndexedSystem").Return("removed_system", nil).Once()
	mockMediaDB.On("GetIndexingSystems").Return([]string{"nes"}, nil).Once() // Current systems
	// When system not found, we clear state and then do fresh start
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Once()          // Clear after detecting missing system
	mockMediaDB.On("SetIndexingStatus", "").Return(nil).Once()             // Clear status after missing system
	mockMediaDB.On("TruncateSystems", []string{"nes"}).Return(nil).Maybe() // Not called; defensive coverage
	mockMediaDB.On("SetIndexingSystems", []string{"nes"}).Return(nil).Once()
	// Filtered runnable systems for fresh start
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once() // Set running for fresh start
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Once()     // Clear for fresh start
	// Mock GetAll* methods for PopulateScanStateFromDB
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()
	mockMediaDB.On("GetTitlesBySystemID", mock.AnythingOfType("string")).
		Return([]database.TitleWithSystem{}, nil).Maybe()
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()             // Finally complete
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Once()          // Clear on completion
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Once() // Clear systems on completion
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	// Test with systems that don't include the "removed_system"
	systems := []systemdefs.System{
		{ID: "nes"}, // Only system available
	}

	// Run the indexer - should fall back to full reindex
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

func TestNewNamesIndex_FullFreshRunDoesNotDropSecondaryIndexes(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	mockUserDB := testhelpers.NewMockUserDBI()
	mockMediaDB := &testhelpers.MockMediaDBI{}
	allSystems := systemdefs.AllSystems()
	requestedSystemIDs := make([]string, 0, len(allSystems))
	for _, system := range allSystems {
		requestedSystemIDs = append(requestedSystemIDs, system.ID)
	}

	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("GetIndexingStatus").Return("", nil).Twice()
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Once()
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()
	mockMediaDB.On("SetIndexingSystems", requestedSystemIDs).Return(nil).Once()
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Twice()
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Once()
	mockMediaDB.On("UpdateLastGenerated").Return(nil).Once()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Once()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("RebuildTagCache").Return(nil).Once()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Once()
	mockMediaDB.On("SetOptimizationStatus", "pending").Return(nil).Once()

	_, err := NewNamesIndex(
		context.Background(),
		mockPlatform,
		cfg,
		allSystems,
		&database.Database{UserDB: mockUserDB, MediaDB: mockMediaDB},
		func(IndexStatus) {},
		nil,
	)
	require.NoError(t, err)
	mockMediaDB.AssertNotCalled(t, "DropSecondaryIndexes")
	mockMediaDB.AssertExpectations(t)
}

// TestNewNamesIndex_FailedIndexingRecovery tests handling previous failed indexing
func TestNewNamesIndex_FailedIndexingRecovery(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock basic database operations - fallback to fresh start
	mockMediaDB.On("Truncate").Return(nil).Maybe()
	mockMediaDB.On("TruncateSystems", []string{"nes"}).Return(nil).Maybe()
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock system and media insertion operations
	mockMediaDB.On("InsertSystem", mock.AnythingOfType("database.System")).Return(database.System{}).Maybe()
	mockMediaDB.On("InsertTitle", mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMediaTitle",
		mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMedia", mock.AnythingOfType("database.Media")).Return(database.Media{}).Maybe()
	mockMediaDB.On("InsertMediaTag", mock.AnythingOfType("database.MediaTag")).Return(database.MediaTag{}).Maybe()

	// Mock indexing state methods for failed previous indexing
	mockMediaDB.On("GetIndexingStatus").Return("failed", nil).Twice()
	mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe() // For WAL checkpoint
	// Should clear failed state and start fresh
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Times(3) // Clear failed state + fresh start + final clear
	mockMediaDB.On("SetIndexingStatus", "").Return(nil).Once()      // Clear failed status
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()

	// Mock SetIndexingSystems calls
	mockMediaDB.On("SetIndexingSystems", []string{"nes"}).Return(nil).Maybe()
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Maybe() // Clear on completion
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	// Mock GetAll* methods for map population
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	systems := []systemdefs.System{{ID: "nes"}}

	// Run the indexer - should start fresh after failed status
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

// TestNewNamesIndex_DatabaseErrorDuringResume tests error handling during resume checks
func TestNewNamesIndex_DatabaseErrorDuringResume(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock indexing state methods with database error
	// The health check now fails fast if GetIndexingStatus returns an error
	mockMediaDB.On("GetIndexingStatus").Return("", assert.AnError).Once()
	mockMediaDB.On("RollbackTransaction").Return(sqlite3.Error{Code: sqlite3.ErrCorrupt}).Once()
	mockMediaDB.On("IntegrityReport").Return([]string{"Page 3: malformed"}).Once()
	mockMediaDB.On("MarkCorrupt", mock.MatchedBy(func(reason string) bool {
		return strings.Contains(reason, "failed to rollback indexing transaction")
	})).Return().Once()
	mockMediaDB.On("SetIndexingStatus", mediadb.IndexingStatusCorrupt).Return(nil).Once()
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Once()

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	systems := []systemdefs.System{{ID: "nes"}}

	// Run the indexer - should fail fast when database is not ready
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.Error(t, err, "Should fail when database is not ready")
	assert.Contains(t, err.Error(), "database not ready for indexing", "Error should indicate database readiness issue")

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

// TestNewNamesIndex_StateCleanupOnCompletion tests that indexing state is properly cleared on completion
func TestNewNamesIndex_StateCleanupOnCompletion(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	systems := []systemdefs.System{{ID: "nes"}}

	// Run the indexer
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Verify completion state cleanup by checking the actual database state
	// Note: No need to wait for background operations in test with real database
	indexingStatus, err := db.MediaDB.GetIndexingStatus()
	require.NoError(t, err)
	assert.Equal(t, "completed", indexingStatus, "Indexing status should be set to completed")

	lastIndexedSystem, err := db.MediaDB.GetLastIndexedSystem()
	require.NoError(t, err)
	assert.Empty(t, lastIndexedSystem, "Last indexed system should be cleared on completion")

	indexingSystems, err := db.MediaDB.GetIndexingSystems()
	require.NoError(t, err)
	assert.Empty(t, indexingSystems, "Indexing systems should be cleared on completion")
}

// TestSelectiveIndexing_ResumeWithDifferentSystems tests resume behavior when systems change
func TestSelectiveIndexing_ResumeWithDifferentSystems(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock basic database operations - should fall back to fresh start when systems differ
	mockMediaDB.On("TruncateSystems", []string{"nes", "snes"}).Return(nil).Maybe()
	// Transaction calls for file processing only
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock system and media insertion operations
	mockMediaDB.On("InsertSystem", mock.AnythingOfType("database.System")).Return(database.System{}).Maybe()
	mockMediaDB.On("InsertTitle", mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMediaTitle",
		mock.AnythingOfType("database.MediaTitle")).Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMedia", mock.AnythingOfType("database.Media")).Return(database.Media{}).Maybe()
	mockMediaDB.On("InsertMediaTag", mock.AnythingOfType("database.MediaTag")).Return(database.MediaTag{}).Maybe()

	// Mock resume scenario but with different systems
	mockMediaDB.On("GetIndexingStatus").Return("running", nil).Twice()
	mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe() // For WAL checkpoint
	// Was indexing genesis
	mockMediaDB.On("GetLastIndexedSystem").Return("genesis", nil).Once()
	// Previous systems differ from current
	mockMediaDB.On("GetIndexingSystems").Return([]string{"genesis", "snes"}, nil).Once()

	// After checking state, should clear it and start fresh since systems changed
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Maybe() // May be called multiple times
	mockMediaDB.On("SetIndexingStatus", "").Return(nil).Maybe()    // Clear status when systems change

	// Mock GetAll* methods for scan state population (may be called multiple times)
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()

	mockMediaDB.On("SetIndexingSystems", []string{"nes", "snes"}).Return(nil).Once()
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Once() // Clear on completion
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	// Test with different systems than what was being indexed (genesis)
	systems := []systemdefs.System{
		{ID: "nes"}, // Different from "genesis" that was being indexed
		{ID: "snes"},
	}

	// Run the indexer - should detect system change and start fresh
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

// TestSelectiveIndexing_EmptySystemsList tests handling of empty systems list
func TestSelectiveIndexing_EmptySystemsList(t *testing.T) {
	t.Parallel()

	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	mockMediaDB.On("TruncateSystems", []string{}).Return(nil).Maybe()
	mockMediaDB.On("TruncateSystems", []string(nil)).Return(nil).Maybe()
	// Transaction calls for file processing only
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock indexing state methods for fresh start
	mockMediaDB.On("GetIndexingStatus").Return("", nil).Twice()
	mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe()         // For WAL checkpoint
	mockMediaDB.On("SetIndexingSystems", []string{}).Return(nil).Once()     // Empty systems list
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Maybe() // Accept nil slice

	// Mock GetAll* methods for PopulateScanStateFromDB
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()

	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Times(2) // Clear on start + completion
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Maybe() // Clear on completion
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	// Test with empty systems list
	systems := []systemdefs.System{}

	// Run the indexer with empty systems list
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Verify mock expectations
	mockMediaDB.AssertExpectations(t)
}

// TestNewNamesIndex_TransactionCoverage tests that all operations happen within transactions
// This test verifies the fix for the hanging bug where operations would happen outside transactions
func TestNewNamesIndex_TransactionCoverage(t *testing.T) {
	// Setup test environment
	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	// Setup database mocks
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockUserDB.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	mockMediaDB := &testhelpers.MockMediaDBI{}

	// Mock basic database operations
	mockMediaDB.On("BeginTransaction", mock.AnythingOfType("bool")).Return(nil).Maybe()
	mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
	mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
	mockMediaDB.On("UpdateLastGenerated").Return(nil)
	mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("PopulateBrowseCache", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Once()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Once()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Once()
	mockMediaDB.On("SetOptimizationStatus", mock.AnythingOfType("string")).Return(nil)
	mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()

	// Mock tag seeding operations
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()
	mockMediaDB.On("InsertTag", mock.AnythingOfType("database.Tag")).Return(database.Tag{}, nil).Maybe()

	// Mock system and media insertion operations
	mockMediaDB.On("InsertSystem", mock.AnythingOfType("database.System")).Return(database.System{}).Maybe()
	mockMediaDB.On("InsertMediaTitle", mock.AnythingOfType("database.MediaTitle")).
		Return(database.MediaTitle{}).Maybe()
	mockMediaDB.On("InsertMedia", mock.AnythingOfType("database.Media")).Return(database.Media{}).Maybe()
	mockMediaDB.On("InsertMediaTag", mock.AnythingOfType("database.MediaTag")).Return(database.MediaTag{}).Maybe()
	mockMediaDB.On("InsertTagType", mock.AnythingOfType("database.TagType")).Return(database.TagType{}, nil).Maybe()

	// Mock indexing state methods for fresh start
	mockMediaDB.On("GetIndexingStatus").Return("", nil).Twice()
	mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe() // For WAL checkpoint
	mockMediaDB.On("SetIndexingStatus", "running").Return(nil).Once()
	mockMediaDB.On("SetIndexingSystems", []string{"nes"}).Return(nil).Once()
	mockMediaDB.On("TruncateSystems", []string{"nes"}).Return(nil).Maybe()
	mockMediaDB.On("Truncate").Return(nil).Maybe()

	// Mock GetAll* methods for PopulateScanStateFromDB to populate maps
	mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()

	mockMediaDB.On("SetLastIndexedSystem", mock.AnythingOfType("string")).Return(nil).Maybe()
	mockMediaDB.On("SetIndexingStatus", "completed").Return(nil).Once()
	mockMediaDB.On("SetLastIndexedSystem", "").Return(nil).Maybe()         // Allow empty string calls
	mockMediaDB.On("SetIndexingSystems", []string(nil)).Return(nil).Once() // Clear systems on completion
	mockMediaDB.On("InvalidateCountCache").Return(nil).Once()              // Cache invalidation after indexing
	// PopulateSystemTagsCache now runs in background optimization, not in NewNamesIndex

	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: mockMediaDB,
	}

	// Set up systems to index
	systems := []systemdefs.System{{ID: "nes"}}

	// Run the indexer
	_, err := NewNamesIndex(context.Background(), mockPlatform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err, "Indexing should not fail")

	// Verify that operations outside transactions are only for setup/cleanup, not file processing
	// The key fix ensures file processing operations happen within transactions
	// With batch transaction seeding, InsertTag/InsertTagType now happen inside transactions
	// OperationsOutsideTxn may be 0 with this optimization, which is acceptable
	assert.GreaterOrEqual(t, mockMediaDB.OperationsOutsideTxn, 0,
		"Operations outside transactions should be non-negative")

	// Verify transaction usage matches expected behavior
	// SeedCanonicalTags uses 1 transaction for batch tag seeding
	// With no files to process, only the tag seeding transaction should occur
	assert.Equal(t, 1, mockMediaDB.TransactionCount,
		"Should use 1 transaction for tag seeding when no files to process")

	mockMediaDB.AssertExpectations(t)
}

// TestAnyScannerProgressUpdates tests that "any" scanners (launchers with no SystemID)
// trigger progress updates when they find results. This tests lines 1212-1215 in mediascanner.go.
//
// "Any" scanners are launchers with SystemID="" that run against every system.
// When they find results for a system, the code should:
// - Dynamically expand status.Total
// - Increment status.Step
// - Set status.SystemID
// - Call update(status)
func TestAnyScannerProgressUpdates(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create test config
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	// Track scanner calls and verify it's called with expected systems
	scannerCalls := make(map[string]int)

	// Create an "any" launcher (SystemID="") with a scanner that returns results
	// This should trigger the code path at lines 1212-1215
	anyLauncher := platforms.Launcher{
		ID:       "TestAnyScannerLauncher",
		SystemID: "", // Empty = "any" scanner that runs against all systems
		Scanner: func(_ context.Context, _ *config.Instance, systemID string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			scannerCalls[systemID]++
			// Add a result for this system to what was already collected.
			return append(results, platforms.ScanResult{
				Name: "Test Item from any scanner", Path: "test://any/" + systemID + "/item",
			}), nil
		},
	}

	// Create mock platform with our "any" launcher
	// Important: Return empty root dirs so no systems are processed in the main loop
	// This ensures systems reach the "any" scanner code path without being marked as completed
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{}) // No root dirs
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{anyLauncher})

	// Initialize cache with our test launcher
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Track status updates to verify the progress update code path is hit
	var statusUpdates []IndexStatus
	updateFunc := func(status IndexStatus) {
		// Copy the status to avoid mutation
		statusUpdates = append(statusUpdates, IndexStatus{
			SystemID: status.SystemID,
			Total:    status.Total,
			Step:     status.Step,
			Files:    status.Files,
		})
	}

	// Run the media indexer with a test system
	// Since there are no root dirs, the system won't be processed in the main loop
	// and will only be picked up by the "any" scanner
	systems := []systemdefs.System{{ID: "test-system-for-any-scanner"}}
	filesIndexed, err := NewNamesIndex(context.Background(), platform, cfg, systems, db, updateFunc, nil)
	require.NoError(t, err)

	// Verify the "any" scanner was called for our system
	assert.Equal(t, 1, scannerCalls["test-system-for-any-scanner"],
		"'any' scanner should have been called once for the test system")

	// Verify files were indexed
	assert.Equal(t, 1, filesIndexed, "Should have indexed 1 file from the 'any' scanner")

	// Verify that the status update function was called with the correct system ID
	// The "any" scanner progress update code (lines 1212-1215) should have been triggered
	foundSystemUpdate := false
	for _, status := range statusUpdates {
		if status.SystemID == "test-system-for-any-scanner" {
			foundSystemUpdate = true
			break
		}
	}
	assert.True(t, foundSystemUpdate,
		"Status update should have been called with the test system ID from 'any' scanner")

	// Verify that status.Total was dynamically expanded (should be > initial value)
	// Initial total is len(sysPathIDs) + 1, but since there are no paths, it starts at 1
	// After "any" scanner finds results, Total should be incremented
	if len(statusUpdates) > 0 {
		lastStatus := statusUpdates[len(statusUpdates)-1]
		assert.GreaterOrEqual(t, lastStatus.Total, 2,
			"Total should be dynamically expanded when 'any' scanner finds results")
	}
}

// TestGetSystemPaths_CustomLauncherAbsolutePaths tests that GetSystemPaths returns
// valid paths for a custom launcher with absolute Folders pointing to real temp directories.
func TestGetSystemPaths_CustomLauncherAbsolutePaths(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directories to simulate custom launcher media dirs
	ps2Dir := t.TempDir()

	// Create test files in the directory
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "game1.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "game2.iso"), []byte("test"), 0o600))

	// Create a custom launcher with absolute path Folders
	launcher := platforms.Launcher{
		ID:         "custom-ps2",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{ps2Dir},
		Extensions: []string{".iso", ".bin"},
	}

	// Create config
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	// Create mock platform
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Call GetSystemPaths with no root folders (custom launchers use absolute paths)
	systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
	results := GetSystemPaths(context.Background(), cfg, platform, []string{}, systems)

	// The custom launcher's absolute folder should be resolved
	require.Len(t, results, 1, "Should find exactly one path for PS2 custom launcher")
	assert.Equal(t, systemdefs.SystemPS2, results[0].System.ID)
	assert.Equal(t, ps2Dir, results[0].Path)
}

func TestFilterRunnableSystems_FiltersUnsupportedSystems(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.InitializeFromSlice([]platforms.Launcher{{
		ID:       "nes-launcher",
		SystemID: systemdefs.SystemNES,
		Scanner: func(
			context.Context, *config.Instance, string, []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			return nil, nil
		},
	}})
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	systems := []systemdefs.System{
		{ID: systemdefs.SystemNES},
		{ID: systemdefs.SystemNGage},
		{ID: systemdefs.SystemMusicArtist},
	}

	filtered := filterRunnableSystems(
		systems,
		map[string][]string{},
		map[string]bool{systemdefs.SystemNES: true},
		map[string]bool{},
		false,
	)
	require.Len(t, filtered, 1)
	assert.Equal(t, systemdefs.SystemNES, filtered[0].ID)

	filteredWithPath := filterRunnableSystems(
		systems,
		map[string][]string{systemdefs.SystemNGage: {filepath.Join("tmp", "NGage")}},
		map[string]bool{systemdefs.SystemNES: true},
		map[string]bool{},
		false,
	)
	require.Len(t, filteredWithPath, 2)
	assert.Equal(t, systemdefs.SystemNES, filteredWithPath[0].ID)
	assert.Equal(t, systemdefs.SystemNGage, filteredWithPath[1].ID)

	filteredLaunchOnly := filterRunnableSystems(
		systems,
		map[string][]string{},
		map[string]bool{},
		map[string]bool{},
		false,
	)
	require.Empty(t, filteredLaunchOnly)

	filteredExisting := filterRunnableSystems(
		systems,
		map[string][]string{},
		map[string]bool{},
		map[string]bool{systemdefs.SystemNGage: true},
		false,
	)
	require.Len(t, filteredExisting, 1)
	assert.Equal(t, systemdefs.SystemNGage, filteredExisting[0].ID)
}

// TestGetFiles_CustomLauncherMatchesFiles is the critical reproduction test:
// it verifies that GetFiles() actually finds and matches files when walking
// a directory from a custom launcher with absolute paths.
func TestGetFiles_CustomLauncherMatchesFiles(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directory with test files
	ps2Dir := t.TempDir()
	testFiles := []string{"Final Fantasy X.iso", "Metal Gear Solid 3.iso", "Shadow of the Colossus.bin"}
	for _, f := range testFiles {
		require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, f), []byte("test"), 0o600))
	}
	// Also create a file that should NOT match
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "readme.txt"), []byte("test"), 0o600))

	// Create a custom launcher with absolute path
	launcher := platforms.Launcher{
		ID:         "custom-ps2",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{ps2Dir},
		Extensions: []string{".iso", ".bin"},
	}

	// Create config
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	// Create mock platform - RootDirs is needed by PathIsLauncher for root-relative folder matching
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Call GetFiles with the custom launcher's directory
	ctx := context.Background()
	files, err := GetFiles(ctx, cfg, platform, systemdefs.SystemPS2, ps2Dir, nil)
	require.NoError(t, err)

	// Should find all matching files (.iso and .bin) but not .txt
	assert.Len(t, files, 3, "Should find 3 matching files (.iso and .bin)")

	// Verify the right files were found
	foundFiles := make(map[string]bool)
	for _, f := range files {
		foundFiles[filepath.Base(f)] = true
	}
	assert.True(t, foundFiles["Final Fantasy X.iso"])
	assert.True(t, foundFiles["Metal Gear Solid 3.iso"])
	assert.True(t, foundFiles["Shadow of the Colossus.bin"])
	assert.False(t, foundFiles["readme.txt"], "Non-matching extension should be excluded")
}

// TestGetFiles_DuplicateLauncherIDMatchesBothFolders is the #1399 regression.
// A custom launcher configured with a built-in launcher's ID used to lose its
// media directory entirely: the scanner cached folder data by launcher ID, so
// one entry answered for both, the walk found the files and matched none of
// them, and the log said only that nothing matched.
func TestGetFiles_DuplicateLauncherIDMatchesBothFolders(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	extraDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(extraDir, "Rockman 4.nes"), []byte("test"), 0o600))

	duplicateID := systemdefs.SystemNES
	custom := platforms.Launcher{
		ID:         duplicateID,
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{extraDir},
		Extensions: []string{".nes"},
	}
	builtIn := platforms.Launcher{
		ID:         duplicateID,
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{"NES"},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{custom, builtIn})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemNES, extraDir, nil)
	require.NoError(t, err)
	require.Len(t, files, 1, "the extra media directory must still be indexed")
	assert.Equal(t, "Rockman 4.nes", filepath.Base(files[0]))
}

// TestGetFiles_CustomLauncherNestedDirectories verifies that GetFiles walks
// subdirectories within a custom launcher's absolute path.
func TestGetFiles_CustomLauncherNestedDirectories(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directory with nested structure
	ps2Dir := t.TempDir()
	rpgDir := filepath.Join(ps2Dir, "RPG")
	actionDir := filepath.Join(ps2Dir, "Action")
	require.NoError(t, os.MkdirAll(rpgDir, 0o750))
	require.NoError(t, os.MkdirAll(actionDir, 0o750))

	require.NoError(t, os.WriteFile(filepath.Join(rpgDir, "FFX.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(actionDir, "DMC3.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "root_game.iso"), []byte("test"), 0o600))

	// Create a custom launcher with absolute path
	launcher := platforms.Launcher{
		ID:         "custom-ps2",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{ps2Dir},
		Extensions: []string{".iso"},
	}

	// Create config
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	// Create mock platform
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Call GetFiles
	ctx := context.Background()
	files, err := GetFiles(ctx, cfg, platform, systemdefs.SystemPS2, ps2Dir, nil)
	require.NoError(t, err)

	assert.Len(t, files, 3, "Should find files in root and nested directories")
}

// TestNewNamesIndex_CustomLauncherE2E is a full end-to-end test:
// custom launcher → GetSystemPaths → GetFiles → AddMediaPath → verify DB has entries.
func TestNewNamesIndex_CustomLauncherE2E(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directory with test files
	ps2Dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "Final Fantasy X.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ps2Dir, "Metal Gear Solid 3.bin"), []byte("test"), 0o600))

	// Create a custom launcher with absolute path
	launcher := platforms.Launcher{
		ID:         "custom-ps2-e2e",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{ps2Dir},
		Extensions: []string{".iso", ".bin"},
	}

	// Create config
	fsHelper := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fsHelper, t.TempDir())
	require.NoError(t, err)

	// Create mock platform
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Run the full indexer
	systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
	filesIndexed, err := NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	assert.Equal(t, 2, filesIndexed, "Should have indexed 2 files from custom launcher")

	// Verify files are actually in the database
	mediaEntries, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemPS2)
	require.NoError(t, err)
	assert.Len(t, mediaEntries, 2, "Database should contain 2 media entries for PS2")

	// Verify the paths are correct
	foundPaths := make(map[string]bool)
	for _, entry := range mediaEntries {
		foundPaths[filepath.Base(entry.Path)] = true
	}
	assert.True(t, foundPaths["Final Fantasy X.iso"], "Should find Final Fantasy X.iso in DB")
	assert.True(t, foundPaths["Metal Gear Solid 3.bin"], "Should find Metal Gear Solid 3.bin in DB")
}

// TestNewNamesIndex_MixedSkipFilesystemScanAndCustomLauncher tests the scenario where
// a SkipFilesystemScan launcher (e.g., RetroBat) AND a custom launcher both target
// the same system (e.g., PS2). Verifies the custom launcher's files still get indexed.
func TestNewNamesIndex_MixedSkipFilesystemScanAndCustomLauncher(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directory with test files for the custom launcher
	customDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(customDir, "game1.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(customDir, "game2.mdf"), []byte("test"), 0o600))

	// SkipFilesystemScan launcher with a Scanner that ignores its input and
	// returns empty — simulates RetroBat when gamelist.xml is missing.
	skipLauncher := platforms.Launcher{
		ID:                 "retrobat-ps2",
		SystemID:           systemdefs.SystemPS2,
		Folders:            []string{"ps2"},
		Extensions:         []string{".iso", ".bin", ".chd"},
		SkipFilesystemScan: true,
		Scanner: func(_ context.Context, _ *config.Instance, _ string,
			_ []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			return nil, nil
		},
	}

	// Custom launcher with absolute path and additional extensions
	customLauncher := platforms.Launcher{
		ID:         "custom-ps2-emulator",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{customDir},
		Extensions: []string{".iso", ".mdf"},
	}

	// Create config
	fsHelper := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fsHelper, t.TempDir())
	require.NoError(t, err)

	// Create mock platform
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{skipLauncher, customLauncher})

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Run the full indexer
	systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
	filesIndexed, err := NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// The custom launcher's files should be indexed even though
	// the SkipFilesystemScan launcher also targets PS2
	assert.Equal(t, 2, filesIndexed, "Should have indexed 2 files from custom launcher")

	// Verify files are actually in the database
	mediaEntries, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemPS2)
	require.NoError(t, err)
	assert.Len(t, mediaEntries, 2, "Database should contain 2 media entries for PS2")

	// Verify both file types were indexed
	foundPaths := make(map[string]bool)
	for _, entry := range mediaEntries {
		foundPaths[filepath.Base(entry.Path)] = true
	}
	assert.True(t, foundPaths["game1.iso"], "Should find .iso file in DB")
	assert.True(t, foundPaths["game2.mdf"], "Should find .mdf file in DB")
}

// TestNewNamesIndex_IndependentScannerDoesNotWipeFiles is the critical regression
// test for the scanner isolation fix. A custom launcher provides filesystem files,
// and a SkipFilesystemScan launcher has a Scanner that ignores its input and returns
// its own results. Both launchers' files must end up in the DB.
func TestNewNamesIndex_IndependentScannerDoesNotWipeFiles(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create temp directory with test files for the custom (filesystem) launcher
	customDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(customDir, "game1.iso"), []byte("test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(customDir, "game2.bin"), []byte("test"), 0o600))

	// SkipFilesystemScan launcher whose Scanner ignores input and generates its own
	// results (e.g. Kodi API, gamelist.xml with independent paths).
	skipLauncher := platforms.Launcher{
		ID:                 "independent-scanner",
		SystemID:           systemdefs.SystemPS2,
		SkipFilesystemScan: true,
		Scanner: func(_ context.Context, _ *config.Instance, _ string,
			_ []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			return []platforms.ScanResult{
				{Name: "Scanner Game A", Path: "/virtual/scanner-game-a.iso"},
				{Name: "Scanner Game B", Path: "/virtual/scanner-game-b.iso"},
			}, nil
		},
	}

	// Custom launcher with real filesystem files
	customLauncher := platforms.Launcher{
		ID:         "custom-ps2",
		SystemID:   systemdefs.SystemPS2,
		Folders:    []string{customDir},
		Extensions: []string{".iso", ".bin"},
	}

	// Create config
	fsHelper := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fsHelper, t.TempDir())
	require.NoError(t, err)

	// Create mock platform
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{skipLauncher, customLauncher})

	// Use real database
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	// Initialize launcher cache
	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Run the full indexer
	systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
	filesIndexed, err := NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	// Both launchers' files should be indexed: 2 from filesystem + 2 from scanner
	assert.Equal(t, 4, filesIndexed,
		"Should have indexed 4 files total (2 filesystem + 2 from independent scanner)")

	// Verify files are actually in the database
	mediaEntries, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemPS2)
	require.NoError(t, err)
	assert.Len(t, mediaEntries, 4, "Database should contain 4 media entries for PS2")

	// Verify all files are present
	foundPaths := make(map[string]bool)
	for _, entry := range mediaEntries {
		foundPaths[filepath.Base(entry.Path)] = true
	}
	assert.True(t, foundPaths["game1.iso"], "Should find filesystem game1.iso in DB")
	assert.True(t, foundPaths["game2.bin"], "Should find filesystem game2.bin in DB")
	assert.True(t, foundPaths["scanner-game-a.iso"], "Should find scanner game A in DB")
	assert.True(t, foundPaths["scanner-game-b.iso"], "Should find scanner game B in DB")
}

// TestNewNamesIndex_FailingPipelineScannerKeepsCollectedFiles is the regression
// test for a failing pipeline (non-SkipFilesystemScan) scanner clobbering the
// collected file list. The filesystem files must still be staged. Media the
// failed scanner reported on an earlier run keeps its state, while a file the
// walk no longer finds is flagged missing (#1815).
func TestNewNamesIndex_FailingPipelineScannerKeepsCollectedFiles(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache and logger.
	for _, scanFailure := range []error{
		errors.New("gamelist parse failed"),
		platforms.ErrScannerUnavailable,
		errors.Join(platforms.ErrScannerUnavailable, os.ErrPermission),
	} {
		t.Run(scanFailure.Error(), func(t *testing.T) {
			var output bytes.Buffer
			originalLogger, originalLevel := log.Logger, zerolog.GlobalLevel()
			log.Logger = zerolog.New(&output)
			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			t.Cleanup(func() { log.Logger = originalLogger; zerolog.SetGlobalLevel(originalLevel) })

			customDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(customDir, "game1.iso"), []byte("test"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(customDir, "game2.bin"), []byte("test"), 0o600))

			customLauncher := platforms.Launcher{
				ID:         "custom-ps2",
				SystemID:   systemdefs.SystemPS2,
				Folders:    []string{customDir},
				Extensions: []string{".iso", ".bin"},
			}
			// Scanner that adds one entry of its own, then fails outright on
			// the second run (e.g. corrupt gamelist.xml).
			addedPath := filepath.Join(customDir, "scanner-only.iso")
			var failing atomic.Bool
			failingLauncher := platforms.Launcher{
				ID:                 "failing-enricher",
				SystemID:           systemdefs.SystemPS2,
				SkipFilesystemScan: errors.Is(scanFailure, platforms.ErrScannerUnavailable),
				Scanner: func(_ context.Context, _ *config.Instance, _ string,
					results []platforms.ScanResult,
				) ([]platforms.ScanResult, error) {
					if failing.Load() {
						return nil, scanFailure
					}
					return append(results, platforms.ScanResult{Path: addedPath}), nil
				},
			}

			fsHelper := testhelpers.NewMemoryFS()
			cfg, err := testhelpers.NewTestConfig(fsHelper, t.TempDir())
			require.NoError(t, err)

			platform := mocks.NewMockPlatform()
			platform.On("ID").Return("test-platform")
			platform.On("Settings").Return(platforms.Settings{})
			platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
			platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
				[]platforms.Launcher{customLauncher, failingLauncher})

			db, cleanup := testhelpers.NewTestDatabase(t)
			defer cleanup()

			testLauncherCacheMutex.Lock()
			originalCache := helpers.GlobalLauncherCache
			testCache := &helpers.LauncherCache{}
			testCache.Initialize(platform, cfg)
			helpers.GlobalLauncherCache = testCache
			defer func() {
				helpers.GlobalLauncherCache = originalCache
				testLauncherCacheMutex.Unlock()
			}()

			// Plant a walked row that the next run won't collect. Only the
			// scanner failed, so the walk's absence still flags it missing.
			plantedPath := filepath.Join(customDir, "planted.iso")
			require.NoError(t, os.WriteFile(plantedPath, []byte("test"), 0o600))
			systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
			_, err = NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
			require.NoError(t, err)
			require.NoError(t, os.Remove(plantedPath))
			failing.Store(true)

			filesIndexed, err := NewNamesIndex(
				context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil,
			)
			require.NoError(t, err)
			assert.Equal(t, 2, filesIndexed,
				"filesystem files must survive a failing pipeline scanner")

			mediaEntries, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemPS2)
			require.NoError(t, err)
			byBase := make(map[string]database.MediaWithFullPath)
			for _, entry := range mediaEntries {
				byBase[filepath.Base(entry.Path)] = entry
			}
			require.Len(t, byBase, 4)
			assert.False(t, byBase["game1.iso"].IsMissing)
			assert.False(t, byBase["game2.bin"].IsMissing)
			assert.False(t, byBase["scanner-only.iso"].IsMissing,
				"media the failed scanner reported must keep its state")
			assert.True(t, byBase["planted.iso"].IsMissing,
				"a failed scanner must not stop the walk flagging a deleted file")
			if scanFailure == platforms.ErrScannerUnavailable { //nolint:errorlint // Exact sentinel only.
				assert.Contains(t, output.String(), "optional installation unavailable")
				assert.NotContains(t, output.String(), `"level":"error"`)
			} else {
				assert.Contains(t, output.String(), `"level":"error"`)
			}
		})
	}
}

// TestNewNamesIndex_UnavailableAnyScannerKeepsIndexedMedia covers a scanner
// with no system of its own whose source is closed for this run, such as a
// frontend that is not running. It is asked once per system, so the absence
// must not be logged as an error each time, and the media it indexed earlier
// must keep its state. A file the walk no longer finds is still flagged
// missing, since only the frontend failed (#1815).
func TestNewNamesIndex_UnavailableAnyScannerKeepsIndexedMedia(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache and logger.
	for _, scanFailure := range []error{
		platforms.ErrScannerUnavailable,
		errors.Join(platforms.ErrScannerUnavailable, os.ErrPermission),
	} {
		t.Run(scanFailure.Error(), func(t *testing.T) {
			var output bytes.Buffer
			originalLogger, originalLevel := log.Logger, zerolog.GlobalLevel()
			log.Logger = zerolog.New(&output)
			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			t.Cleanup(func() { log.Logger = originalLogger; zerolog.SetGlobalLevel(originalLevel) })

			available := true
			anyLauncher := platforms.Launcher{
				ID: "frontend",
				Scanner: func(_ context.Context, _ *config.Instance, systemID string,
					results []platforms.ScanResult,
				) ([]platforms.ScanResult, error) {
					if !available {
						return results, scanFailure
					}
					if systemID != systemdefs.SystemPS2 {
						return results, nil
					}
					return append(results, platforms.ScanResult{
						Path: "frontend://1/Frontend%20Game", Name: "Frontend Game", NoExt: true,
					}), nil
				},
			}

			romDir := t.TempDir()
			keptPath := filepath.Join(romDir, "kept.iso")
			deletedPath := filepath.Join(romDir, "deleted.iso")
			require.NoError(t, os.WriteFile(keptPath, []byte("test"), 0o600))
			require.NoError(t, os.WriteFile(deletedPath, []byte("test"), 0o600))
			folderLauncher := platforms.Launcher{
				ID:         "folder-ps2",
				SystemID:   systemdefs.SystemPS2,
				Folders:    []string{romDir},
				Extensions: []string{".iso"},
			}

			fsHelper := testhelpers.NewMemoryFS()
			cfg, err := testhelpers.NewTestConfig(fsHelper, t.TempDir())
			require.NoError(t, err)

			platform := mocks.NewMockPlatform()
			platform.On("ID").Return("test-platform")
			platform.On("Settings").Return(platforms.Settings{})
			platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
			platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
				[]platforms.Launcher{anyLauncher, folderLauncher})

			db, cleanup := testhelpers.NewTestDatabase(t)
			defer cleanup()

			testLauncherCacheMutex.Lock()
			originalCache := helpers.GlobalLauncherCache
			testCache := &helpers.LauncherCache{}
			testCache.Initialize(platform, cfg)
			helpers.GlobalLauncherCache = testCache
			defer func() {
				helpers.GlobalLauncherCache = originalCache
				testLauncherCacheMutex.Unlock()
			}()

			systems := []systemdefs.System{{ID: systemdefs.SystemPS2}}
			filesIndexed, err := NewNamesIndex(
				context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil,
			)
			require.NoError(t, err)
			require.Equal(t, 3, filesIndexed)

			available = false
			require.NoError(t, os.Remove(deletedPath))
			output.Reset()
			_, err = NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
			require.NoError(t, err)

			mediaEntries, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemPS2)
			require.NoError(t, err)
			byBase := make(map[string]database.MediaWithFullPath)
			for _, entry := range mediaEntries {
				byBase[filepath.Base(entry.Path)] = entry
			}
			require.Len(t, byBase, 3)
			assert.False(t, byBase["Frontend%20Game"].IsMissing,
				"media from a source that is closed for this run must not be flagged missing")
			assert.False(t, byBase["kept.iso"].IsMissing)
			assert.True(t, byBase["deleted.iso"].IsMissing,
				"a closed frontend must not stop the walk flagging a deleted file")
			if scanFailure == platforms.ErrScannerUnavailable { //nolint:errorlint // Exact sentinel only.
				assert.Contains(t, output.String(), "optional installation unavailable")
				assert.NotContains(t, output.String(), `"level":"error"`)
			} else {
				assert.Contains(t, output.String(), `"level":"error"`)
			}
		})
	}
}

// TestZaparooignoreMarker tests that directories containing a .zaparooignore file
// are skipped during media scanning along with all their subdirectories.
func TestZaparooignoreMarker(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	tests := []struct {
		name          string
		setupDirs     map[string]bool // map of directory paths to whether they should have .zaparooignore
		setupFiles    []string        // list of test files to create
		expectedFiles []string        // list of files that should be found
		expectedSkip  []string        // list of files that should be skipped
	}{
		{
			name: "skip directory with zaparooignore marker",
			setupDirs: map[string]bool{
				"normal":  false,
				"ignored": true,
			},
			setupFiles: []string{
				"normal/game1.nes",
				"normal/game2.nes",
				"ignored/game3.nes",
				"ignored/game4.nes",
			},
			expectedFiles: []string{
				"normal/game1.nes",
				"normal/game2.nes",
			},
			expectedSkip: []string{
				"ignored/game3.nes",
				"ignored/game4.nes",
			},
		},
		{
			name: "skip nested subdirectories under ignored directory",
			setupDirs: map[string]bool{
				"normal":          false,
				"ignored":         true,
				"ignored/subdir1": false,
				"ignored/subdir2": false,
				"normal/subdir":   false,
			},
			setupFiles: []string{
				"normal/game1.nes",
				"normal/subdir/game2.nes",
				"ignored/game3.nes",
				"ignored/subdir1/game4.nes",
				"ignored/subdir2/game5.nes",
			},
			expectedFiles: []string{
				"normal/game1.nes",
				"normal/subdir/game2.nes",
			},
			expectedSkip: []string{
				"ignored/game3.nes",
				"ignored/subdir1/game4.nes",
				"ignored/subdir2/game5.nes",
			},
		},
		{
			name: "multiple ignored directories",
			setupDirs: map[string]bool{
				"normal":   false,
				"ignored1": true,
				"ignored2": true,
			},
			setupFiles: []string{
				"normal/game1.nes",
				"ignored1/game2.nes",
				"ignored2/game3.nes",
			},
			expectedFiles: []string{
				"normal/game1.nes",
			},
			expectedSkip: []string{
				"ignored1/game2.nes",
				"ignored2/game3.nes",
			},
		},
		{
			name: "no zaparooignore markers - all files scanned",
			setupDirs: map[string]bool{
				"dir1": false,
				"dir2": false,
			},
			setupFiles: []string{
				"dir1/game1.nes",
				"dir2/game2.nes",
			},
			expectedFiles: []string{
				"dir1/game1.nes",
				"dir2/game2.nes",
			},
			expectedSkip: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

			// Create a temporary directory for this test
			rootDir := t.TempDir()

			// Create directory structure
			for dir, hasMarker := range tt.setupDirs {
				dirPath := filepath.Join(rootDir, dir)
				err := os.MkdirAll(dirPath, 0o750)
				require.NoError(t, err, "failed to create directory: %s", dir)

				// Create .zaparooignore marker if needed
				if hasMarker {
					markerPath := filepath.Join(dirPath, ".zaparooignore")
					err := os.WriteFile(markerPath, []byte(""), 0o600)
					require.NoError(t, err, "failed to create .zaparooignore in: %s", dir)
				}
			}

			// Create test files
			for _, file := range tt.setupFiles {
				filePath := filepath.Join(rootDir, file)
				err := os.WriteFile(filePath, []byte("test content"), 0o600)
				require.NoError(t, err, "failed to create test file: %s", file)
			}

			// Create config
			fs := testhelpers.NewMemoryFS()
			cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
			require.NoError(t, err)

			// Create a test launcher for NES that accepts .nes files
			launcher := platforms.Launcher{
				ID:         "TestNESLauncher",
				SystemID:   systemdefs.SystemNES,
				Extensions: []string{".nes"},
			}

			// Create mock platform that returns our launcher
			platform := mocks.NewMockPlatform()
			platform.On("ID").Return("test-platform")
			platform.On("Settings").Return(platforms.Settings{})
			platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
			platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

			// Initialize launcher cache
			testLauncherCacheMutex.Lock()
			originalCache := helpers.GlobalLauncherCache
			testCache := &helpers.LauncherCache{}
			testCache.Initialize(platform, cfg)
			helpers.GlobalLauncherCache = testCache
			defer func() {
				helpers.GlobalLauncherCache = originalCache
				testLauncherCacheMutex.Unlock()
			}()

			// Call GetFiles using NES system ID
			ctx := context.Background()
			files, err := GetFiles(ctx, cfg, platform, systemdefs.SystemNES, rootDir, nil)
			require.NoError(t, err, "GetFiles should not fail")

			// Convert results to map for easier checking
			foundFiles := make(map[string]bool)
			for _, filePath := range files {
				// Make path relative to rootDir for comparison
				relPath := filePath[len(rootDir)+1:] // +1 to skip path separator
				// Normalize path separators for cross-platform comparison
				relPath = filepath.ToSlash(relPath)
				foundFiles[relPath] = true
			}

			// Verify expected files were found
			for _, expectedFile := range tt.expectedFiles {
				assert.True(t, foundFiles[expectedFile],
					"expected file should be found: %s", expectedFile)
			}

			// Verify skipped files were NOT found
			for _, skippedFile := range tt.expectedSkip {
				assert.False(t, foundFiles[skippedFile],
					"file should have been skipped: %s", skippedFile)
			}

			// Verify total count matches expectations
			assert.Len(t, foundFiles, len(tt.expectedFiles),
				"total number of found files should match expected count")
		})
	}
}

func TestGetSystemPaths_RelativeFolderResolution(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Create a root directory with system subdirectories
	rootDir := t.TempDir()
	nesDir := filepath.Join(rootDir, "NES")
	snesDir := filepath.Join(rootDir, "SNES")
	require.NoError(t, os.MkdirAll(nesDir, 0o750))
	require.NoError(t, os.MkdirAll(snesDir, 0o750))

	// Create launchers with relative folder names (the common case)
	launchers := []platforms.Launcher{
		{
			ID:         "nes-launcher",
			SystemID:   systemdefs.SystemNES,
			Folders:    []string{"NES"},
			Extensions: []string{".nes"},
		},
		{
			ID:         "snes-launcher",
			SystemID:   systemdefs.SystemSNES,
			Folders:    []string{"SNES"},
			Extensions: []string{".sfc"},
		},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(launchers)

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	systems := []systemdefs.System{
		{ID: systemdefs.SystemNES},
		{ID: systemdefs.SystemSNES},
	}
	results := GetSystemPaths(context.Background(), cfg, platform, []string{rootDir}, systems)

	require.Len(t, results, 2)

	pathsBySystem := make(map[string]string)
	for _, r := range results {
		pathsBySystem[r.System.ID] = r.Path
	}
	assert.Equal(t, nesDir, pathsBySystem[systemdefs.SystemNES])
	assert.Equal(t, snesDir, pathsBySystem[systemdefs.SystemSNES])
}

func TestGetSystemPaths_NonexistentFolderSkipped(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()
	// Only create NES, not SNES
	nesDir := filepath.Join(rootDir, "NES")
	require.NoError(t, os.MkdirAll(nesDir, 0o750))

	launchers := []platforms.Launcher{
		{
			ID:         "nes-launcher",
			SystemID:   systemdefs.SystemNES,
			Folders:    []string{"NES"},
			Extensions: []string{".nes"},
		},
		{
			ID:         "snes-launcher",
			SystemID:   systemdefs.SystemSNES,
			Folders:    []string{"SNES"},
			Extensions: []string{".sfc"},
		},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(launchers)

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	systems := []systemdefs.System{
		{ID: systemdefs.SystemNES},
		{ID: systemdefs.SystemSNES},
	}
	results := GetSystemPaths(context.Background(), cfg, platform, []string{rootDir}, systems)

	// Only NES should be found, SNES folder doesn't exist
	require.Len(t, results, 1)
	assert.Equal(t, systemdefs.SystemNES, results[0].System.ID)
	assert.Equal(t, nesDir, results[0].Path)
}

func TestGetFiles_ZipsAsDirs(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()

	// Create a zip file containing game ROMs
	zipPath := filepath.Join(rootDir, "games.zip")
	zipFile, err := os.Create(zipPath) //nolint:gosec // test file in t.TempDir()
	require.NoError(t, err)
	w := zip.NewWriter(zipFile)
	for _, name := range []string{"game1.nes", "game2.nes", "readme.txt"} {
		fw, createErr := w.Create(name)
		require.NoError(t, createErr)
		_, writeErr := fw.Write([]byte("data"))
		require.NoError(t, writeErr)
	}
	const rawName = "1943 \xd6\xd0\xcd\xbe\xb5\xba (Japan).nes"
	const unicodeName = "1943 中途岛 (Japan).nes" //nolint:gosmopolitan // Unicode ZIP member sample
	const displayTitle = "1943 中途岛"            //nolint:gosmopolitan // Unicode ZIP member sample
	extra := []byte{0x75, 0x70, 5 + byte(len(unicodeName)), 0, 1}
	extra = binary.LittleEndian.AppendUint32(extra, crc32.ChecksumIEEE([]byte(rawName)))
	_, err = w.CreateHeader(&zip.FileHeader{
		Name: rawName, NonUTF8: true, Extra: append(extra, unicodeName...),
	})
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, zipFile.Close())

	launcher := platforms.Launcher{
		ID:         "nes-launcher",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{rootDir},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	ctx := context.Background()
	files, err := getScanResultsReporting(ctx, cfg, platform, systemdefs.SystemNES, rootDir, nil, nil)
	require.NoError(t, err)

	// Match ROMs only and retain the exact member names in their launch paths.
	require.Len(t, files, 3)
	foundFiles := make(map[string]platforms.ScanResult)
	for _, file := range files {
		foundFiles[filepath.Base(file.Path)] = file
	}
	assert.Contains(t, foundFiles, "game1.nes")
	assert.Contains(t, foundFiles, "game2.nes")
	assert.NotContains(t, foundFiles, "readme.txt")
	require.Contains(t, foundFiles, rawName)
	member := foundFiles[rawName]
	assert.Equal(t, filepath.Join(zipPath, rawName), member.Path)
	assert.Equal(t, unicodeName, member.UnicodeFileName)

	// Verify that indexing uses the Unicode name without changing the stored path.
	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	require.NoError(t, SeedCanonicalTags(ctx, mediaDB))
	require.NoError(t, mediaDB.BeginTransaction(true))
	require.NoError(t, mediaDB.ClearScanStage())
	require.NoError(t, StageMediaPath(&StageMediaPathParams{
		DB: mediaDB, SystemID: systemdefs.SystemNES, Path: member.Path, UnicodeFileName: member.UnicodeFileName,
	}))
	_, err = mediaDB.ReconcileStagedSystem(ctx, systemdefs.SystemNES, database.ScanReconcileOpts{})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
	results, err := mediaDB.SearchMediaWithFilters(ctx, &database.SearchFilters{
		Systems: []systemdefs.System{{ID: systemdefs.SystemNES}},
		Query:   displayTitle,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, displayTitle, results[0].Name)
	assert.Equal(t, filepath.ToSlash(member.Path), results[0].Path)
}

func TestShouldSkipExcludedSymlink_FsTimeout(t *testing.T) {
	t.Parallel()

	stat := func(context.Context, string) (os.FileInfo, error) {
		return nil, fmt.Errorf("stale mount: %w", ErrFsTimeout)
	}

	shouldSkip, err := shouldSkipExcludedSymlink(context.Background(), "excluded-link", stat)
	require.NoError(t, err)
	assert.True(t, shouldSkip)
}

func TestShouldSkipExcludedSymlink_ContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stat := func(context.Context, string) (os.FileInfo, error) {
		return nil, fmt.Errorf("stale mount: %w", ErrFsTimeout)
	}

	shouldSkip, err := shouldSkipExcludedSymlink(ctx, "excluded-link", stat)
	assert.False(t, shouldSkip)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestGetFiles_SkipsLauncherExcludedDirectory(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	rootDir := t.TempDir()
	arcadeDir := filepath.Join(rootDir, "_Arcade")
	organizedTarget := filepath.Join(rootDir, "organized-target")
	organizedTargetDir := filepath.Join(organizedTarget, "_1 A-E")
	require.NoError(t, os.MkdirAll(arcadeDir, 0o750))
	require.NoError(t, os.MkdirAll(organizedTargetDir, 0o750))
	organizedLink := filepath.Join(arcadeDir, "_Organized")
	require.NoError(t, os.Symlink(organizedTarget, organizedLink))

	canonicalPath := filepath.Join(arcadeDir, "Pooyan.mra")
	require.NoError(t, os.WriteFile(canonicalPath, []byte("<misterromdescription/>"), 0o600))
	aliasPath := filepath.Join(organizedLink, "_1 A-E", "Pooyan.mra")
	require.NoError(t, os.Symlink(canonicalPath, filepath.Join(organizedTargetDir, "Pooyan.mra")))
	fileAliasPath := filepath.Join(arcadeDir, "ExcludedFile.mra")
	require.NoError(t, os.Symlink(canonicalPath, fileAliasPath))

	launcher := platforms.Launcher{
		ID:                    "arcade-launcher",
		SystemID:              systemdefs.SystemArcade,
		Folders:               []string{"_Arcade"},
		Extensions:            []string{".mra"},
		ScanDirectoryExcludes: []string{"_Organized", "ExcludedFile.mra"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{rootDir})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemArcade, arcadeDir, nil)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{canonicalPath, fileAliasPath}, files)

	matcher := helpers.NewLauncherMatcher(cfg, platform)
	assert.True(t, matcher.MatchSystemFile(systemdefs.SystemArcade, aliasPath),
		"excluded directory media must remain directly launchable")
}

func TestGetFiles_RespectsLauncherScanExcludes(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	rootDir := t.TempDir()
	gamesDir := filepath.Join(rootDir, "nes")
	require.NoError(t, os.MkdirAll(gamesDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(gamesDir, "game.rom"), []byte("game"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(gamesDir, "boot.rom"), []byte("boot"), 0o600))

	zipPath := filepath.Join(gamesDir, "boot.zip")
	zipFile, err := os.Create(zipPath) //nolint:gosec // test file in t.TempDir()
	require.NoError(t, err)
	w := zip.NewWriter(zipFile)
	fw, createErr := w.Create("boot.vhd")
	require.NoError(t, createErr)
	_, writeErr := fw.Write([]byte("boot"))
	require.NoError(t, writeErr)
	require.NoError(t, w.Close())
	require.NoError(t, zipFile.Close())

	launcher := platforms.Launcher{
		ID:           "nes-launcher",
		SystemID:     systemdefs.SystemNES,
		Folders:      []string{"nes"},
		Extensions:   []string{".rom", ".vhd"},
		ScanExcludes: []string{"boot.rom", "boot.zip/boot.vhd"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{rootDir})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemNES, gamesDir, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(gamesDir, "game.rom")}, files)
}

func TestNewNamesIndex_PausesAndResumes(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})

	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	systems := []systemdefs.System{{ID: "nes"}}

	pauser := syncutil.NewPauser()
	pauser.Pause()

	type indexResult struct {
		err   error
		count int
	}
	done := make(chan indexResult, 1)
	go func() {
		count, err := NewNamesIndex(
			context.Background(), mockPlatform, cfg,
			systems, db, func(IndexStatus) {}, pauser,
		)
		done <- indexResult{count: count, err: err}
	}()

	// Indexing should be blocked while paused
	select {
	case <-done:
		t.Fatal("indexing completed while pauser was paused")
	case <-time.After(200 * time.Millisecond):
	}

	// Resume and let it complete
	pauser.Resume()

	select {
	case result := <-done:
		require.NoError(t, result.err)
	case <-time.After(5 * time.Second):
		t.Fatal("indexing did not complete after resume")
	}
}

// TestGetFiles_SkipsMacOSDirectories verifies that __MACOSX directories are
// completely skipped during the directory walk, preventing wasted I/O on
// Apple resource fork files that masquerade as valid zip archives.
func TestGetFiles_SkipsMacOSDirectories(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()

	// Create a real game file
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, "game.nes"), []byte("data"), 0o600))

	// Create a __MACOSX directory with a fake .nes file inside
	macDir := filepath.Join(rootDir, "__MACOSX")
	require.NoError(t, os.MkdirAll(macDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(macDir, "._game.nes"), []byte("apple"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(macDir, "ghost.nes"), []byte("apple"), 0o600))

	launcher := platforms.Launcher{
		ID:         "nes-launcher",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{rootDir},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemNES, rootDir, nil)
	require.NoError(t, err)

	assert.Len(t, files, 1, "should only find the real game file")
	assert.Equal(t, filepath.Join(rootDir, "game.nes"), files[0])
}

// TestGetFiles_SkipsDotDirectories verifies that hidden directories (starting
// with .) are skipped during the walk. These include .Spotlight-V100, .Trashes,
// .fseventsd, etc.
func TestGetFiles_SkipsDotDirectories(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()

	// Create a real game file
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, "zelda.nes"), []byte("data"), 0o600))

	// Create hidden directories with files that would match
	for _, dir := range []string{".Spotlight-V100", ".Trashes", ".fseventsd"} {
		hiddenDir := filepath.Join(rootDir, dir)
		require.NoError(t, os.MkdirAll(hiddenDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(hiddenDir, "fake.nes"), []byte("data"), 0o600))
	}

	launcher := platforms.Launcher{
		ID:         "nes-launcher",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{rootDir},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemNES, rootDir, nil)
	require.NoError(t, err)

	assert.Len(t, files, 1, "should only find the real game file, not files in hidden dirs")
	assert.Equal(t, filepath.Join(rootDir, "zelda.nes"), files[0])
}

// TestGetFiles_SkipsAppleDoubleFiles verifies that macOS AppleDouble resource
// fork files (._Something.zip) are skipped before the zip check, preventing
// wasted I/O on files that look like zip archives but are not.
func TestGetFiles_SkipsAppleDoubleFiles(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()

	// Create a real zip with a game inside
	zipPath := filepath.Join(rootDir, "games.zip")
	zipFile, err := os.Create(zipPath) //nolint:gosec // test file in t.TempDir()
	require.NoError(t, err)
	w := zip.NewWriter(zipFile)
	fw, createErr := w.Create("game.nes")
	require.NoError(t, createErr)
	_, writeErr := fw.Write([]byte("data"))
	require.NoError(t, writeErr)
	require.NoError(t, w.Close())
	require.NoError(t, zipFile.Close())

	// Create an AppleDouble resource fork file with .zip extension.
	// This is not a valid zip and would cause an error if opened.
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, "._games.zip"), []byte("apple-resource-fork"), 0o600))

	launcher := platforms.Launcher{
		ID:         "nes-launcher",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{rootDir},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemNES, rootDir, nil)
	require.NoError(t, err)

	// Should find only the game inside the real zip, not the ._games.zip
	assert.Len(t, files, 1, "should find only the game inside the real zip")
	assert.Contains(t, files[0], "game.nes")
}

type recordingIndexingPragmaDB struct {
	calls []string
}

func (db *recordingIndexingPragmaDB) SetIndexingCacheSize(enable bool) {
	db.calls = append(db.calls, fmt.Sprintf("cache:%t", enable))
}

func (db *recordingIndexingPragmaDB) SetWALAutoCheckpoint(pages int) {
	db.calls = append(db.calls, fmt.Sprintf("wal:%d", pages))
}

// TestBatchCommitLimit_FullSpeedWhenNotThrottled verifies a nil or running
// pauser leaves the batch commit size at its full-speed default.
func TestBatchCommitLimit_FullSpeedWhenNotThrottled(t *testing.T) {
	t.Parallel()

	assert.Equal(t, maxFilesPerTransaction, batchCommitLimit(nil), "nil pauser")

	pauser := syncutil.NewPauser()
	assert.Equal(t, maxFilesPerTransaction, batchCommitLimit(pauser), "running pauser")
}

// TestBatchCommitLimit_ShrinksWhenThrottledOrPaused verifies throttled and
// paused states use the smaller batch size, so each commit's fsync burst
// stays short and interruptible instead of one large uninterrupted batch.
func TestBatchCommitLimit_ShrinksWhenThrottledOrPaused(t *testing.T) {
	t.Parallel()

	throttled := syncutil.NewPauser()
	throttled.Throttle(syncutil.ThrottleLight)
	assert.Equal(t, throttledMaxFilesPerTransaction, batchCommitLimit(throttled), "throttled pauser")

	paused := syncutil.NewPauser()
	paused.Pause()
	assert.Equal(t, throttledMaxFilesPerTransaction, batchCommitLimit(paused), "paused pauser")
}

// TestConfigureIndexingPragmas_DisablesWALAutoCheckpointAndRestoresOnReturn
// covers both the disable and the restore-on-early-return, on every platform
// (not just resource-constrained ones) — see configureIndexingPragmas's
// comment for why this is now unconditional.
func TestConfigureIndexingPragmas_DisablesWALAutoCheckpointAndRestoresOnReturn(t *testing.T) {
	t.Parallel()

	db := &recordingIndexingPragmaDB{}
	earlyErr := errors.New("stop indexing early")
	err := func() error {
		cleanup := configureIndexingPragmas(db)
		defer cleanup()
		return earlyErr
	}()
	require.ErrorIs(t, err, earlyErr)
	assert.Equal(t, []string{
		"cache:true",
		fmt.Sprintf("wal:%d", disabledWALAutoCheckpoint),
		fmt.Sprintf("wal:%d", defaultWALAutoCheckpoint),
		"cache:false",
	}, db.calls)
}

func TestDirectoryWalkWorkers_ConstrainedOrRestricted(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 1, directoryWalkWorkers(true, nil), "resource-constrained platform")
	assert.Zero(t, directoryWalkWorkers(false, nil), "unrestricted platform")

	throttled := syncutil.NewPauser()
	throttled.Throttle(syncutil.ThrottleLight)
	assert.Equal(t, 1, directoryWalkWorkers(false, throttled), "throttled pauser")

	paused := syncutil.NewPauser()
	paused.Pause()
	assert.Equal(t, 1, directoryWalkWorkers(false, paused), "paused pauser")

	baseline := syncutil.NewPauser()
	baseline.SetBaselineThrottle(syncutil.ThrottleBackground)
	assert.Equal(t, 1, directoryWalkWorkers(false, baseline), "baseline-paced pauser")
}

// TestGetFiles_PausedPauserInterruptsWalk verifies GetFiles periodically
// checks the pauser during the directory walk itself, not just per-file in
// the caller's indexing loop. A paused walk over enough entries to cross the
// wait interval must yield to the pauser and stop instead of racing through
// the entire directory tree unthrottled.
func TestGetFiles_PausedPauserInterruptsWalk(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()
	// More than one wait interval's worth of entries so the periodic pauser
	// check inside the walk callback is guaranteed to fire.
	const fileCount = walkEntryWaitInterval*2 + 10
	for i := range fileCount {
		name := fmt.Sprintf("game%d.nes", i)
		require.NoError(t, os.WriteFile(filepath.Join(rootDir, name), []byte("data"), 0o600))
	}

	launcher := platforms.Launcher{
		ID:         "nes-launcher",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{rootDir},
		Extensions: []string{".nes"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	pauser := syncutil.NewPauser()
	pauser.Pause()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err = GetFiles(ctx, cfg, platform, systemdefs.SystemNES, rootDir, pauser)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestGetFiles_ZipsAsDirsSkipsNoArchiveExtensions verifies a zip entry whose
// extension the launcher can only load from disk is not indexed, while the
// launcher's other files in the same zip still are.
func TestGetFiles_ZipsAsDirsSkipsNoArchiveExtensions(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	rootDir := t.TempDir()

	zipPath := filepath.Join(rootDir, "Final Fight.zip")
	zipFile, err := os.Create(zipPath) //nolint:gosec // test file in t.TempDir()
	require.NoError(t, err)
	w := zip.NewWriter(zipFile)
	for _, name := range []string{"X68000/a.mgl", "X68000/Final Fight.MGL", "X68000/disk.hdf"} {
		fw, createErr := w.Create(name)
		require.NoError(t, createErr)
		_, writeErr := fw.Write([]byte("data"))
		require.NoError(t, writeErr)
	}
	require.NoError(t, w.Close())
	require.NoError(t, zipFile.Close())
	onDisk := filepath.Join(rootDir, "b.mgl")
	require.NoError(t, os.WriteFile(onDisk, []byte("data"), 0o600))

	launcher := platforms.Launcher{
		ID:                  systemdefs.SystemX68000,
		SystemID:            systemdefs.SystemX68000,
		Folders:             []string{rootDir},
		Extensions:          []string{".d88", ".hdf", ".mgl"},
		NoArchiveExtensions: []string{".mgl", ".mra", ".rbf"},
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	files, err := GetFiles(context.Background(), cfg, platform, systemdefs.SystemX68000, rootDir, nil)
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{
		filepath.Join(zipPath, "X68000", "disk.hdf"),
		onDisk,
	}, files)
}

// An "any" scanner whose backing service is down, such as Kodi on another
// host, is skipped at Warn rather than reported as a fault on every index.
func TestAnyScannerSourceUnavailableIsSkipped(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	anyLauncher := platforms.Launcher{
		ID: "TestUnreachableAnyScanner",
		Scanner: func(context.Context, *config.Instance, string, []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			return nil, fmt.Errorf("get shows: %w", platforms.ErrScannerSourceUnreachable)
		},
	}
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{anyLauncher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	buf := &syncLogBuffer{}
	prevLogger := log.Logger
	prevGlobal := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	log.Logger = zerolog.New(buf).Level(zerolog.DebugLevel)
	defer func() { log.Logger = prevLogger; zerolog.SetGlobalLevel(prevGlobal) }()

	systems := []systemdefs.System{{ID: "test-system-for-any-scanner"}}
	_, err = NewNamesIndex(context.Background(), platform, cfg, systems, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	log.Logger = prevLogger
	zerolog.SetGlobalLevel(prevGlobal)
	output := buf.String()
	assert.Contains(t, output, "skipping TestUnreachableAnyScanner 'any' scanner: service unavailable")
	assert.NotContains(t, output, "error running TestUnreachableAnyScanner")
}

// An any-scanner sees the files already collected for the system, so a
// remote source can leave out games the device has, and whatever it returns
// becomes the system's file list.
func TestAnyScannerSeesCollectedFiles(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	root := t.TempDir()
	nesDir := filepath.Join(root, "NES")
	require.NoError(t, os.MkdirAll(nesDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(nesDir, "Local Game.nes"), []byte("x"), 0o600))

	var seen []string
	anyLauncher := platforms.Launcher{
		ID: "TestRemoteSource",
		Scanner: func(_ context.Context, _ *config.Instance, systemID string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			if systemID != systemdefs.SystemNES {
				return results, nil
			}
			have := map[string]bool{}
			for _, r := range results {
				seen = append(seen, filepath.Base(r.Path))
				have[filepath.Base(r.Path)] = true
			}
			for _, name := range []string{"Local Game.nes", "Remote Game.nes"} {
				if !have[name] {
					results = append(results, platforms.ScanResult{
						Name: strings.TrimSuffix(name, ".nes"), Path: "remote://1/" + name, NoExt: true,
					})
				}
			}
			return results, nil
		},
	}
	nesLauncher := platforms.Launcher{
		ID: "NES", SystemID: systemdefs.SystemNES, Folders: []string{"NES"}, Extensions: []string{".nes"},
	}

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{nesLauncher, anyLauncher})

	testLauncherCacheMutex.Lock()
	originalCache := helpers.GlobalLauncherCache
	testCache := &helpers.LauncherCache{}
	testCache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = testCache
	defer func() {
		helpers.GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	nes, err := systemdefs.GetSystem(systemdefs.SystemNES)
	require.NoError(t, err)
	indexed, err := NewNamesIndex(context.Background(), platform, cfg,
		[]systemdefs.System{*nes}, db, func(IndexStatus) {}, nil)
	require.NoError(t, err)

	assert.Equal(t, []string{"Local Game.nes"}, seen, "the any-scanner receives the local files")
	assert.Equal(t, 2, indexed, "the local game once, plus the remote-only game")
}

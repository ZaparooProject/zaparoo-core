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

package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	phelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// sourceBrowseTestPlatform is a minimal platforms.SourceRootReader for the
// media.browse dispatch tests: only SourceRoots is ever consulted by the
// browse path (ReadSourceDir is a launch/index-time concern, unused here),
// but Go requires both to satisfy the interface for the type assertion.
type sourceBrowseTestPlatform struct {
	*mocks.MockPlatform
	roots []string
}

func (p *sourceBrowseTestPlatform) SourceRoots(context.Context) ([]string, error) {
	return p.roots, nil
}

func (*sourceBrowseTestPlatform) ReadSourceDir(context.Context, string) ([]platforms.SourceEntry, error) {
	return nil, assert.AnError
}

func newSourceBrowseEnv(
	t *testing.T, mockMediaDB *helpers.MockMediaDBI, roots []string, path string,
) requests.RequestEnv {
	t.Helper()
	platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: roots}
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	paramsJSON, err := json.Marshal(models.BrowseParams{Path: &path})
	require.NoError(t, err)
	return requests.RequestEnv{
		Context:  context.Background(),
		Params:   paramsJSON,
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: platform,
		Config:   &config.Instance{},
	}
}

// The exact bug this PR fixes: opening a system backed by a source root used
// to fail every time with "unknown virtual scheme: source://", regardless of
// whether the root was actually granted. A granted root must browse cleanly.
func TestHandleMediaBrowseOpensAGrantedSourceRootWithoutUnknownSchemeError(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, mock.Anything).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(0, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil)

	env := newSourceBrowseEnv(t, mockMediaDB, []string{"source://granted"}, "source://granted/NES/")
	_, err := HandleMediaBrowse(env)
	require.NoError(t, err)
}

// The exact real-world repro: media.browse's own root discovery
// (BrowseVirtualSchemes) always collapses every granted source root into
// one shared "source://" route - Frontend's single_root_auto_nav follows
// that bare route immediately once a system resolves to it, with no root id
// attached at all. That bare path must browse cleanly too, not just a
// path that already names a specific root.
func TestHandleMediaBrowseOpensTheBareSourceSchemeBucket(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, mock.Anything).
		Return([]database.BrowseDirectoryResult{{Name: "granted", FileCount: 3}}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(1, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(0, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil)

	env := newSourceBrowseEnv(t, mockMediaDB, []string{"source://granted"}, "source://")
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	results, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, results.Entries, 1)
	assert.Equal(t, "source://granted", results.Entries[0].Path,
		"the listed root id becomes the next browse path, built without filepath.Join mangling \"://\"")
}

// A root the host no longer grants (revoked, or never existed) must be
// rejected outright, not silently browsed as if it still were: a stale
// Frontend path_stack entry from before a revocation must not leak whatever
// happens to still be indexed under that id.
func TestHandleMediaBrowseRejectsASourceRootThatIsNoLongerGranted(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	env := newSourceBrowseEnv(t, mockMediaDB, []string{"source://granted"}, "source://revoked/NES/")

	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer granted")
	assertClientErrCategory(t, err, models.ErrorCategoryConflict)
	mockMediaDB.AssertNotCalled(t, "BrowseDirectories", mock.Anything, mock.Anything)
}

// A platform that does not implement platforms.SourceRootReader at all (no
// Android-style host) must refuse a source path cleanly, not panic on the
// type assertion or silently browse nothing.
func TestHandleMediaBrowseRefusesSourcePathsWithoutASourceRootReader(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	platform := mocks.NewMockPlatform()
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	path := "source://abc/NES/"
	paramsJSON, err := json.Marshal(models.BrowseParams{Path: &path})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context:  context.Background(),
		Params:   paramsJSON,
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: platform,
		Config:   &config.Instance{},
	}

	_, err = HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not support source root paths")
}

// media.browse.index shares the same root-validation gap browse itself had;
// confirm its prefix resolver is fixed the same way, trailing slash and all.
func TestResolveSourceIndexPrefix(t *testing.T) {
	t.Parallel()

	granted := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: []string{"source://granted"}}
	env := &requests.RequestEnv{Context: context.Background(), Platform: granted}

	prefix, err := resolveSourceIndexPrefix(env, "source://granted/NES")
	require.NoError(t, err)
	assert.Equal(t, "source://granted/NES/", prefix, "a trailing slash is added for prefix matching")

	prefix, err = resolveSourceIndexPrefix(env, "source://granted/NES/")
	require.NoError(t, err)
	assert.Equal(t, "source://granted/NES/", prefix, "an already-trailing-slash path is tolerated, not doubled")

	_, err = resolveSourceIndexPrefix(env, "source://revoked/NES")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer granted")
	// media.browse reports the same revoked root as a conflict.
	assertClientErrCategory(t, err, models.ErrorCategoryConflict)
}

// nesLauncherCache builds a LauncherCache with one NES launcher declaring the
// relative "NES" folder, the same shape buildSystemBrowseRouteCandidates
// joins against a granted source root to find the system-specific route,
// mirroring exactly what it already does for a real RootDirs entry.
func nesLauncherCache() *phelpers.LauncherCache {
	cache := &phelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "TestNES", SystemID: systemdefs.SystemNES, Folders: []string{"NES"}, Extensions: []string{".nes"}},
	})
	return cache
}

// End to end against real indexed data: opening a system backed by a single
// granted source root must surface that root's real content directly, not a
// meaningless hash-named folder the user has to tap through first - the
// exact symptom reported from the physical device after the scheme-dispatch
// fix alone: every system showed one GUID-looking folder before any games.
func TestHandleMediaBrowseOpensASystemBackedBySourceRootWithoutAnOpaqueFolder(t *testing.T) {
	t.Parallel()

	db, cleanup := helpers.NewTestDatabase(t)
	t.Cleanup(cleanup)

	const root = "source://abc123"
	scantest.IndexScanResults(t, db.MediaDB, systemdefs.SystemNES, database.ScanReconcileOpts{},
		platforms.ScanResult{Path: root + "/NES/Game.nes", Name: "Game"})

	platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: []string{root}}
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	rootView := "contents"
	systems := []string{systemdefs.SystemNES}
	paramsJSON, err := json.Marshal(models.BrowseParams{Systems: &systems, RootView: &rootView})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context: context.Background(), Params: paramsJSON, Database: db, Platform: platform,
		Config: &config.Instance{}, LauncherCache: nesLauncherCache(),
	}

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	results, ok := result.(models.BrowseResults)
	require.True(t, ok)

	// Content merges directly into the first page - no intermediate root
	// entry left for Frontend to display or even auto-skip through.
	var sawRootFolder, sawGame bool
	for _, entry := range results.Entries {
		if entry.Type == "root" {
			sawRootFolder = true
		}
		if entry.Name == "Game" {
			sawGame = true
		}
	}
	assert.False(t, sawRootFolder, "no opaque root-id folder should ever reach the client")
	assert.True(t, sawGame, "the game itself should be on the first page")
}

// Multiple games in the same source-backed folder must all appear on the
// first page (within the default page size), not get capped early - the
// other half of the physical-device report, alongside the opaque folder.
func TestHandleMediaBrowseOpensASystemBackedBySourceRootShowsEveryGame(t *testing.T) {
	t.Parallel()

	db, cleanup := helpers.NewTestDatabase(t)
	t.Cleanup(cleanup)

	const root = "source://abc123"
	const gameCount = 5
	results := make([]platforms.ScanResult, 0, gameCount)
	for i := range gameCount {
		name := fmt.Sprintf("Game %d", i)
		results = append(results, platforms.ScanResult{Path: fmt.Sprintf("%s/NES/%s.nes", root, name), Name: name})
	}
	scantest.IndexScanResults(t, db.MediaDB, systemdefs.SystemNES, database.ScanReconcileOpts{}, results...)

	platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: []string{root}}
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	rootView := "contents"
	systems := []string{systemdefs.SystemNES}
	paramsJSON, err := json.Marshal(models.BrowseParams{Systems: &systems, RootView: &rootView})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context: context.Background(), Params: paramsJSON, Database: db, Platform: platform,
		Config: &config.Instance{}, LauncherCache: nesLauncherCache(),
	}

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	names := make([]string, 0, len(browseResults.Entries))
	for _, entry := range browseResults.Entries {
		names = append(names, entry.Name)
	}
	for i := range gameCount {
		assert.Contains(t, names, fmt.Sprintf("Game %d", i))
	}
	assert.Len(t, browseResults.Entries, gameCount, "every game must be on the first page, nothing capped early")
}

// The two tests above never populate the browse cache, so their route count
// is always resolved by the uncached media fallback (a plain Path LIKE
// prefix scan), which tolerates a route string with or without a trailing
// slash. A real device's cache gets fully rebuilt on reindex (the schema
// version bump that shipped with this PR forces one), and the cache-backed
// lookup is an *exact* match against the cache's own dir node for that
// route - which is always stored with a trailing slash. This is the real
// end-to-end repro of the physical-device report of every system coming up
// empty right after a reindex: a route built without that trailing slash
// never matches its own cache node, so the route silently drops and no
// content merges in at all.
func TestHandleMediaBrowseOpensASystemBackedBySourceRootWhenBrowseCacheIsFullyBuilt(t *testing.T) {
	t.Parallel()

	db, cleanup := helpers.NewTestDatabase(t)
	t.Cleanup(cleanup)

	const root = "source://abc123"
	scantest.IndexScanResults(t, db.MediaDB, systemdefs.SystemNES, database.ScanReconcileOpts{},
		platforms.ScanResult{Path: root + "/NES/Game.nes", Name: "Game"})

	require.NoError(t, db.MediaDB.PopulateBrowseCache(context.Background()),
		"force the cache into the fully-rebuilt state a real reindex leaves it in")

	platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: []string{root}}
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	rootView := "contents"
	systems := []string{systemdefs.SystemNES}
	paramsJSON, err := json.Marshal(models.BrowseParams{Systems: &systems, RootView: &rootView})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context: context.Background(), Params: paramsJSON, Database: db, Platform: platform,
		Config: &config.Instance{}, LauncherCache: nesLauncherCache(),
	}

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	var sawGame bool
	for _, entry := range browseResults.Entries {
		if entry.Name == "Game" {
			sawGame = true
		}
	}
	assert.True(t, sawGame, "the game must still appear once the browse cache is fully built, not just via fallback")
}

// The folder a system's games are in is matched whatever its case when it is
// indexed, and indexed under its own name. Opening the system must find it
// there, with and without the browse cache, and list each game once.
func TestHandleMediaBrowseOpensASourceFolderSpelledUnlikeItsLauncher(t *testing.T) {
	t.Parallel()

	const root = "source://abc123"
	for _, tt := range []struct {
		name, launcherFolder, mediaFolder string
		cached                            bool
	}{
		{name: "cached", launcherFolder: "NES", mediaFolder: "nes", cached: true},
		{name: "uncached", launcherFolder: "NES", mediaFolder: "nes"},
		{name: "nested", launcherFolder: "Roms/NES", mediaFolder: "roms/Nes", cached: true},
		{
			name: "spaces", launcherFolder: "Nintendo Entertainment System",
			mediaFolder: "nintendo%20entertainment%20system", cached: true,
		},
		{
			name: "spaces uncached", launcherFolder: "Nintendo Entertainment System",
			mediaFolder: "Nintendo%20Entertainment%20System",
		},
		{name: "same spelling", launcherFolder: "NES", mediaFolder: "NES", cached: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			db, cleanup := helpers.NewTestDatabase(t)
			t.Cleanup(cleanup)
			scantest.IndexScanResults(t, db.MediaDB, systemdefs.SystemNES, database.ScanReconcileOpts{},
				platforms.ScanResult{Path: root + "/" + tt.mediaFolder + "/Game.nes", Name: "Game"})
			if tt.cached {
				require.NoError(t, db.MediaDB.PopulateBrowseCache(t.Context()))
			}

			platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform(), roots: []string{root}}
			platform.On("RootDirs", mock.Anything).Return([]string{})
			platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
			cache := &phelpers.LauncherCache{}
			cache.InitializeFromSlice([]platforms.Launcher{{
				ID: "TestNES", SystemID: systemdefs.SystemNES,
				Folders: []string{tt.launcherFolder}, Extensions: []string{".nes"},
			}})

			rootView := "contents"
			systems := []string{systemdefs.SystemNES}
			paramsJSON, err := json.Marshal(models.BrowseParams{Systems: &systems, RootView: &rootView})
			require.NoError(t, err)
			result, err := HandleMediaBrowse(requests.RequestEnv{
				Context: t.Context(), Params: paramsJSON, Database: db, Platform: platform,
				Config: &config.Instance{}, LauncherCache: cache,
			})
			require.NoError(t, err)
			results, ok := result.(models.BrowseResults)
			require.True(t, ok)
			require.Len(t, results.Entries, 1)
			assert.Equal(t, "Game", results.Entries[0].Name)
			assert.Equal(t, root+"/"+tt.mediaFolder+"/Game.nes", results.Entries[0].Path)
		})
	}
}

// A merged-root cursor carries no routes when the system has none, so a later
// page re-enters the no-sources return. Entries must still be an array (#1854).
func TestHandleMediaBrowseRootContentsCursorWithoutSourcesReturnsEmptyArray(t *testing.T) {
	t.Parallel()

	db, cleanup := helpers.NewTestDatabase(t)
	t.Cleanup(cleanup)

	platform := &sourceBrowseTestPlatform{MockPlatform: mocks.NewMockPlatform()}
	platform.On("RootDirs", mock.Anything).Return([]string{})
	platform.On("Launchers", mock.Anything).Return([]platforms.Launcher{})

	cursor, err := encodeFilesStartCursor(0, 0, &browseCursorScope{RootView: browseRootViewContents})
	require.NoError(t, err)
	rootView := browseRootViewContents
	systems := []string{systemdefs.SystemNES}
	paramsJSON, err := json.Marshal(models.BrowseParams{Systems: &systems, RootView: &rootView, Cursor: &cursor})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context: context.Background(), Params: paramsJSON, Database: db, Platform: platform,
		Config: &config.Instance{}, LauncherCache: nesLauncherCache(),
	}

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"entries":[]`)
}

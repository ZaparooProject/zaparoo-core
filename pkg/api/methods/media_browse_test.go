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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	phelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newBrowseEnv(
	t *testing.T,
	mockMediaDB *helpers.MockMediaDBI,
	mockPlatform *mocks.MockPlatform,
	params any,
) requests.RequestEnv {
	t.Helper()

	var paramsJSON json.RawMessage
	if params != nil {
		var err error
		paramsJSON, err = json.Marshal(params)
		require.NoError(t, err)
	}

	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice(mockPlatform.Launchers(&config.Instance{}))

	return requests.RequestEnv{
		Context: context.Background(),
		Params:  paramsJSON,
		Database: &database.Database{
			MediaDB: mockMediaDB,
		},
		Platform:      mockPlatform,
		Config:        &config.Instance{},
		LauncherCache: launcherCache,
	}
}

func browseDirectoriesOpts(pathPrefix string) any {
	return mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 0
	})
}

func browseDirectoriesAfterOpts(pathPrefix, afterName string, limit int) any {
	return mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.PathPrefix == pathPrefix && opts.AfterName == afterName &&
			opts.Limit == limit && len(opts.Systems) == 0
	})
}

func browseFileCountOpts(pathPrefix string, letter *string) any {
	return mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		if opts.PathPrefix != pathPrefix || len(opts.Systems) != 0 {
			return false
		}
		if letter == nil {
			return opts.Letter == nil
		}
		return opts.Letter != nil && *opts.Letter == *letter
	})
}

func browseDirectoriesSystemOpts(pathPrefix, systemID string) any {
	return mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 1 && opts.Systems[0].ID == systemID
	})
}

func browseFilesSystemOpts(pathPrefix, systemID string) any {
	return mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 1 && opts.Systems[0].ID == systemID
	})
}

func browseFileCountSystemOpts(pathPrefix, systemID string) any {
	return mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 1 && opts.Systems[0].ID == systemID
	})
}

func browseDirCountOpts(pathPrefix string) any {
	return mock.MatchedBy(func(opts database.BrowseDirCountOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 0
	})
}

func browseDirCountSystemOpts(pathPrefix, systemID string) any {
	return mock.MatchedBy(func(opts database.BrowseDirCountOptions) bool {
		return opts.PathPrefix == pathPrefix && len(opts.Systems) == 1 && opts.Systems[0].ID == systemID
	})
}

func browseVirtualSchemesSystemOpts(t *testing.T, systemID string) any {
	t.Helper()
	return mock.MatchedBy(func(opts database.BrowseVirtualSchemesOptions) bool {
		return len(opts.Systems) == 1 && opts.Systems[0].ID == systemID
	})
}

// mockSystemRootCandidatesNotReady wires BrowseSystemRootCandidates to
// report cacheReady=false so callers fall back to the per-root
// BrowseFileCount / BrowseDirectories fan-out that these tests assert on.
func mockSystemRootCandidatesNotReady(mockMediaDB *helpers.MockMediaDBI) {
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, false, nil)
}

// stubNoSingletonAliases lets a browse test whose fixture holds directories with
// media reach the alias resolver without asserting anything about it. Every
// directory carrying media for the system in scope is a candidate, so a test
// about pagination or overlays still walks this path.
func stubNoSingletonAliases(mockMediaDB *helpers.MockMediaDBI, systemID string) {
	mockMediaDB.On("FindSystemBySystemID", systemID).
		Return(database.System{DBID: 1, SystemID: systemID}, nil).Maybe()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SingletonContainerAlias(nil), nil).Maybe()
}

func browseTestAbsPath(parts ...string) string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	root := filepath.VolumeName(wd) + string(filepath.Separator)
	return filepath.Join(append([]string{root}, parts...)...)
}

func TestHandleMediaBrowse_RootLevel(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseRootCounts", mock.Anything, mock.Anything).
		Return(map[string]*int{romsRoot: intPtr(500)}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, database.BrowseVirtualSchemesOptions{ExcludeHidden: true}).
		Return([]database.BrowseVirtualScheme{
			{Scheme: "steam://", FileCount: 42},
		}, nil)

	env := newBrowseEnv(t, mockMediaDB, mockPlatform, nil)
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)

	// Filesystem root
	assert.Equal(t, "root", browseResults.Entries[0].Type)
	assert.Equal(t, "roms", browseResults.Entries[0].Name)
	assert.Equal(t, romsRoot, browseResults.Entries[0].Path)
	require.NotNil(t, browseResults.Entries[0].FileCount)
	assert.Equal(t, 500, *browseResults.Entries[0].FileCount)

	// Virtual root with group
	assert.Equal(t, "root", browseResults.Entries[1].Type)
	assert.Equal(t, "Steam", browseResults.Entries[1].Name)
	assert.Equal(t, "steam://", browseResults.Entries[1].Path)
	require.NotNil(t, browseResults.Entries[1].Group)
	assert.Equal(t, "Steam", *browseResults.Entries[1].Group)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_RootContentsRequiresOneSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{})
	mockMediaDB := helpers.NewMockMediaDBI()

	env := newBrowseEnv(t, mockMediaDB, mockPlatform, map[string]any{"rootView": "contents"})
	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires exactly one system")
}

func TestHandleMediaBrowse_RejectsRootContentsCursorOutsideContentsView(t *testing.T) {
	t.Parallel()

	cursor, err := encodeDirCursor("RPGs", 10, 2, &browseCursorScope{RootView: browseRootViewContents})
	require.NoError(t, err)

	tests := []struct {
		params map[string]any
		name   string
	}{
		{
			name: "pathless default routes",
			params: map[string]any{
				"cursor":  cursor,
				"systems": []string{"SNES"},
			},
		},
		{
			name: "filesystem path",
			params: map[string]any{
				"cursor": cursor,
				"path":   browseTestAbsPath("roms", "SNES"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{})
			env := newBrowseEnv(t, helpers.NewMockMediaDBI(), mockPlatform, tt.params)

			_, browseErr := HandleMediaBrowse(env)
			require.Error(t, browseErr)
			assert.Contains(t, browseErr.Error(), "cursor does not match")
		})
	}
}

func TestHandleMediaBrowse_RootContentsUsesOrderedPhysicalSources(t *testing.T) {
	t.Parallel()

	root1 := browseTestAbsPath("configured")
	root2 := browseTestAbsPath("default")
	route1 := filepath.ToSlash(filepath.Join(root1, "SNES"))
	route2 := filepath.ToSlash(filepath.Join(root2, "SNES"))
	prefix1 := route1 + "/"
	prefix2 := route2 + "/"

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root1, root2})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
	})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, true, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything, mock.Anything).
		Return(map[string]database.BrowseRouteCount{
			route1: {Path: route1, FileCount: 2, SystemIDs: []string{"SNES"}},
			route2: {Path: route2, FileCount: 2, SystemIDs: []string{"SNES"}},
		}, nil)

	wantSources := []database.BrowseSource{
		{PathPrefix: prefix1, IncludeDirs: true},
		{PathPrefix: prefix2, IncludeDirs: true},
	}
	directoryOpts := mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources) &&
			opts.Limit == defaultMaxResults+1
	})
	mockMediaDB.On("BrowseDirectories", mock.Anything, directoryOpts).Return([]database.BrowseDirectoryResult{{
		Name: "RPGs", Path: route1 + "/RPGs", FileCount: 100, SystemIDs: []string{"SNES"},
	}}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseDirCountOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return(1, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return(1, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return([]database.SearchResultWithCursor{{
		MediaID: 7, SystemID: "SNES", Name: "Game", Path: route2 + "/Game.sfc",
	}}, nil)
	stubNoSingletonAliases(mockMediaDB, "SNES")

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Systems:  &systems,
		RootView: stringPtr(browseRootViewContents),
	})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, route1+"/RPGs", browseResults.Entries[0].Path)
	assert.Equal(t, route2+"/Game.sfc", browseResults.Entries[1].Path)
	assert.Equal(t, 1, browseResults.TotalDirs)
	assert.Equal(t, 1, browseResults.TotalFiles)
	mockMediaDB.AssertExpectations(t)
}

// TestHandleMediaBrowse_RootContentsListsLaunchableMediaInline pins that a
// system's merged contents list its zaparoo:// virtual media (MiSTer's Paprium
// under Genesis) among its own files, not behind a "Zaparoo" folder sorted
// ahead of everything else (#1683). App catalogue schemes keep their folder.
func TestHandleMediaBrowse_RootContentsListsLaunchableMediaInline(t *testing.T) {
	t.Parallel()

	root := browseTestAbsPath("games")
	route := filepath.ToSlash(filepath.Join(root, "Genesis"))
	launchableRoute := launchables.Scheme + "://"
	paprium := launchables.VirtualMedia{ID: launchables.MisterGenesisPaprium, Name: "Paprium"}
	papriumPath := paprium.ZapScript()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "Genesis", SystemID: "Genesis", Folders: []string{"Genesis"}},
	})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, true, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "Genesis")).
		Return([]database.BrowseVirtualScheme{
			{Scheme: launchableRoute, FileCount: 1, SystemIDs: []string{"Genesis"}},
			{Scheme: "steam://", FileCount: 2, SystemIDs: []string{"Genesis"}},
		}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything, mock.Anything).
		Return(map[string]database.BrowseRouteCount{
			route:           {Path: route, FileCount: 2, SystemIDs: []string{"Genesis"}},
			launchableRoute: {Path: launchableRoute, FileCount: 1, SystemIDs: []string{"Genesis"}},
			"steam://":      {Path: "steam://", FileCount: 2, SystemIDs: []string{"Genesis"}},
		}, nil)

	wantSources := []database.BrowseSource{
		{PathPrefix: route + "/", IncludeDirs: true},
		{PathPrefix: launchableRoute, IncludeDirs: false},
	}
	directoryOpts := mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})
	mockMediaDB.On("BrowseDirectories", mock.Anything, directoryOpts).Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseDirCountOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return(3, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, wantSources, opts.Overlay.Sources)
	})).Return([]database.SearchResultWithCursor{
		{MediaID: 1, SystemID: "Genesis", Name: "Comix Zone", Path: route + "/Comix Zone.md"},
		{MediaID: 2, SystemID: "Genesis", Name: "Paprium", Path: papriumPath},
		{MediaID: 3, SystemID: "Genesis", Name: "Sonic", Path: route + "/Sonic.md"},
	}, nil)
	stubNoSingletonAliases(mockMediaDB, "Genesis")

	systems := []string{"Genesis"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Systems:  &systems,
		RootView: stringPtr(browseRootViewContents),
	})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	paths := make([]string, 0, len(browseResults.Entries))
	for i := range browseResults.Entries {
		paths = append(paths, browseResults.Entries[i].Path)
	}
	assert.Equal(t, []string{"steam://", route + "/Comix Zone.md", papriumPath, route + "/Sonic.md"}, paths)
	assert.Equal(t, 3, browseResults.TotalFiles)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_RootContentsPaginatesDirectories(t *testing.T) {
	t.Parallel()

	root := browseTestAbsPath("roms")
	route := filepath.ToSlash(filepath.Join(root, "SNES"))
	source := database.BrowseSource{PathPrefix: route + "/", IncludeDirs: true}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
	})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, true, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything, mock.Anything).
		Return(map[string]database.BrowseRouteCount{
			route: {Path: route, FileCount: 3, SystemIDs: []string{"SNES"}},
		}, nil)
	directoryOpts := mock.MatchedBy(func(opts database.BrowseDirectoriesOptions) bool {
		return opts.Overlay != nil && assert.Equal(t, []database.BrowseSource{source}, opts.Overlay.Sources) &&
			opts.Limit == 2
	})
	mockMediaDB.On("BrowseDirectories", mock.Anything, directoryOpts).Return([]database.BrowseDirectoryResult{
		{Name: "Action", Path: route + "/Action", FileCount: 100, SystemIDs: []string{"SNES"}},
		{Name: "RPG", Path: route + "/RPG", FileCount: 100, SystemIDs: []string{"SNES"}},
	}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(2, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(1, nil)
	stubNoSingletonAliases(mockMediaDB, "SNES")

	systems := []string{"SNES"}
	maxResults := 1
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Systems:    &systems,
		RootView:   stringPtr(browseRootViewContents),
		MaxResults: &maxResults,
	})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)
	res, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, res.Entries, 1)
	require.NotNil(t, res.Pagination)
	assert.True(t, res.Pagination.HasNextPage)
	require.NotNil(t, res.Pagination.NextCursor)

	cursor, err := decodeBrowseCursor(*res.Pagination.NextCursor)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, browsePhaseDirs, cursor.Phase)
	assert.Equal(t, "Action", cursor.DirName)
	assert.Equal(t, browseRootViewContents, cursor.RootView)
	assert.Equal(t, 2, cursor.TotalDirs)
	assert.Equal(t, 1, cursor.TotalFiles)
	mockMediaDB.AssertExpectations(t)
}

// TestHandleMediaBrowse_RootContentsCursorPageSkipsScopeResolution pins that a
// merged system root resolves its routes once per listing, not once per page.
//
// Resolving means discovering every route the system could live under and
// counting each to drop the empty ones. On the MiSTer that is 21 candidate
// routes for NES holding three with media, measured at 79ms of a 115ms page
// when it ran on every page (#1460). The scope cannot change between pages of
// one listing, so the first page hands it to the rest through the cursor.
//
// The second page runs against a mock with no route-resolution stubs at all: if
// the handler asks for them, the call fails rather than quietly costing a
// device 79ms a page again.
// Cursors are unsigned client input, and every source becomes another branch of
// the overlay statement while holding one of three browseSem slots.
func TestDecodeBrowseCursor_RejectsOversizedSourceList(t *testing.T) {
	t.Parallel()

	build := func(n int) string {
		sources := make([]browseCursorSource, n)
		for i := range sources {
			sources[i] = browseCursorSource{Path: "/roms/SNES/", IncludeDirs: true}
		}
		encoded, err := encodeCursorData(&browseCursorData{
			Phase: browsePhaseFiles, Sources: sources,
		})
		require.NoError(t, err)
		return encoded
	}

	atLimit, err := decodeBrowseCursor(build(maxBrowseCursorSources))
	require.NoError(t, err)
	require.NotNil(t, atLimit)
	assert.Len(t, atLimit.Sources, maxBrowseCursorSources)

	_, err = decodeBrowseCursor(build(maxBrowseCursorSources + 1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many sources")
}

func TestHandleMediaBrowse_RootContentsCursorPageSkipsScopeResolution(t *testing.T) {
	t.Parallel()

	root := browseTestAbsPath("roms")
	route := filepath.ToSlash(filepath.Join(root, "SNES"))

	newPlatform := func() *mocks.MockPlatform {
		p := mocks.NewMockPlatform()
		p.On("SupportedReaders", mock.Anything).Return(nil)
		p.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
		p.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
			{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
		})
		return p
	}

	firstDB := helpers.NewMockMediaDBI()
	firstDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, true, nil)
	firstDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	firstDB.On("BrowseRouteCounts", mock.Anything, mock.Anything).
		Return(map[string]database.BrowseRouteCount{
			route: {Path: route, FileCount: 4, SystemIDs: []string{"SNES"}},
		}, nil)
	firstDB.On("BrowseDirectories", mock.Anything, mock.Anything).
		Return([]database.BrowseDirectoryResult(nil), nil)
	firstDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(0, nil)
	firstDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(4, nil)
	firstDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{MediaID: 1, SystemID: "SNES", Name: "A", Path: route + "/a.sfc"},
			{MediaID: 2, SystemID: "SNES", Name: "B", Path: route + "/b.sfc"},
		}, nil)
	stubNoSingletonAliases(firstDB, "SNES")

	systems := []string{"SNES"}
	maxResults := 1
	result, err := HandleMediaBrowse(newBrowseEnv(t, firstDB, newPlatform(), models.BrowseParams{
		Systems:    &systems,
		RootView:   stringPtr(browseRootViewContents),
		MaxResults: &maxResults,
	}))
	require.NoError(t, err)
	first, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.NotNil(t, first.Pagination)
	require.NotNil(t, first.Pagination.NextCursor)

	decoded, err := decodeBrowseCursor(*first.Pagination.NextCursor)
	require.NoError(t, err)
	require.NotNil(t, decoded)
	require.Len(t, decoded.Sources, 1,
		"the first page must carry the routes it resolved forward in its cursor")
	assert.Equal(t, route+"/", decoded.Sources[0].PathPrefix)

	secondDB := helpers.NewMockMediaDBI()
	// Match on the options so the cursor's resolved scope is what actually
	// reaches the query, not merely that some BrowseFiles call happened.
	secondDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts != nil && opts.Overlay != nil && len(opts.Overlay.Sources) == 1 &&
			opts.Overlay.Sources[0].PathPrefix == route+"/" &&
			opts.Cursor != nil && len(opts.Cursor.Sources) == 1
	})).
		Return([]database.SearchResultWithCursor{
			{MediaID: 3, SystemID: "SNES", Name: "C", Path: route + "/c.sfc"},
		}, nil).Once()
	stubNoSingletonAliases(secondDB, "SNES")

	secondResult, err := HandleMediaBrowse(newBrowseEnv(t, secondDB, newPlatform(), models.BrowseParams{
		Systems:    &systems,
		RootView:   stringPtr(browseRootViewContents),
		MaxResults: &maxResults,
		Cursor:     first.Pagination.NextCursor,
	}))
	require.NoError(t, err)
	second, ok := secondResult.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, second.Entries, 1, "the cursor page must return the next row, not an empty page")
	assert.Equal(t, "C", second.Entries[0].Name)
	secondDB.AssertExpectations(t)

	secondDB.AssertNotCalled(t, "BrowseSystemRootCandidates", mock.Anything, mock.Anything)
	secondDB.AssertNotCalled(t, "BrowseRouteCounts", mock.Anything, mock.Anything)
	secondDB.AssertNotCalled(t, "BrowseVirtualSchemes", mock.Anything, mock.Anything)
}

func TestHandleMediaBrowse_RootContentsTransitionsFromDirectoriesToFiles(t *testing.T) {
	t.Parallel()

	root := browseTestAbsPath("roms")
	route := filepath.ToSlash(filepath.Join(root, "SNES"))

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
	})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{}, true, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything, mock.Anything).
		Return(map[string]database.BrowseRouteCount{
			route: {Path: route, FileCount: 2, SystemIDs: []string{"SNES"}},
		}, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, mock.Anything).
		Return([]database.BrowseDirectoryResult{
			{Name: "Action", Path: route + "/Action", FileCount: 100, SystemIDs: []string{"SNES"}},
		}, nil).Once()
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(1, nil).Once()
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(1, nil).Once()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.Cursor == nil && opts.Limit == 2 && opts.Overlay != nil
	})).Return([]database.SearchResultWithCursor{
		{MediaID: 9, SystemID: "SNES", Name: "Game", Path: route + "/Game.sfc"},
	}, nil).Once()
	stubNoSingletonAliases(mockMediaDB, "SNES")

	systems := []string{"SNES"}
	maxResults := 1
	firstEnv := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Systems:    &systems,
		RootView:   stringPtr(browseRootViewContents),
		MaxResults: &maxResults,
	})
	firstResult, err := HandleMediaBrowse(firstEnv)
	require.NoError(t, err)
	firstPage, ok := firstResult.(models.BrowseResults)
	require.True(t, ok)
	require.NotNil(t, firstPage.Pagination)
	require.NotNil(t, firstPage.Pagination.NextCursor)

	transitionCursor, err := decodeBrowseCursor(*firstPage.Pagination.NextCursor)
	require.NoError(t, err)
	require.NotNil(t, transitionCursor)
	assert.Equal(t, browsePhaseFiles, transitionCursor.Phase)
	assert.Zero(t, transitionCursor.LastID)
	assert.Equal(t, browseRootViewContents, transitionCursor.RootView)

	secondEnv := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Systems:    &systems,
		RootView:   stringPtr(browseRootViewContents),
		MaxResults: &maxResults,
		Cursor:     firstPage.Pagination.NextCursor,
	})
	secondResult, err := HandleMediaBrowse(secondEnv)
	require.NoError(t, err)
	secondPage, ok := secondResult.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, secondPage.Entries, 1)
	assert.Equal(t, "Game", secondPage.Entries[0].Name)
	assert.Equal(t, 1, secondPage.TotalDirs)
	assert.Equal(t, 1, secondPage.TotalFiles)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_SystemRootRoutes(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	snesPath := filepath.Join(romsRoot, "SNES")
	sharedPath := filepath.Join(romsRoot, "shared")
	snesAPIPath := filepath.ToSlash(snesPath)
	sharedAPIPath := filepath.ToSlash(sharedPath)
	outsidePath := browseTestAbsPath("tmp", "outside")
	outsideAPIPath := filepath.ToSlash(outsidePath)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
			{ID: "SharedSNES", SystemID: "SNES", Folders: []string{"shared"}},
			{ID: "OutsideSNES", SystemID: "SNES", Folders: []string{outsidePath}},
			{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockSystemRootCandidatesNotReady(mockMediaDB)
	romsPrefix := filepath.ToSlash(romsRoot) + "/"
	outsidePrefix := outsideAPIPath + "/"
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(romsPrefix, "SNES")).
		Return(0, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(romsPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(outsidePrefix, "SNES")).
		Return(3, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(outsidePrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{snesAPIPath, sharedAPIPath, outsideAPIPath}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		snesAPIPath:    {Path: snesAPIPath, FileCount: 12, SystemIDs: []string{"SNES"}},
		outsideAPIPath: {Path: outsideAPIPath, FileCount: 3, SystemIDs: []string{"SNES"}},
	}, nil)

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)

	byPath := make(map[string]models.BrowseEntry, len(browseResults.Entries))
	for _, e := range browseResults.Entries {
		byPath[e.Path] = e
	}

	entry, ok := byPath[snesAPIPath]
	require.True(t, ok)
	assert.Equal(t, "root", entry.Type)
	assert.Equal(t, "SNES", entry.Name)
	assert.Equal(t, []string{"SNES"}, entry.SystemIDs)
	require.NotNil(t, entry.SystemID)
	assert.Equal(t, "SNES", *entry.SystemID)
	require.NotNil(t, entry.FileCount)
	assert.Equal(t, 12, *entry.FileCount)
	require.NotNil(t, entry.RelPath)
	assert.Equal(t, "SNES", *entry.RelPath)

	// A launcher's own media dir is browsable even though it sits outside
	// every platform root: the user authorised the path by configuring it.
	outside, ok := byPath[outsideAPIPath]
	require.True(t, ok)
	assert.Equal(t, "root", outside.Type)
	require.NotNil(t, outside.FileCount)
	assert.Equal(t, 3, *outside.FileCount)
	// Every launcher folder of a system is that system's relative root.
	require.NotNil(t, outside.RelPath)
	assert.Equal(t, "SNES", *outside.RelPath)

	mockMediaDB.AssertExpectations(t)
}

// TestHandleMediaBrowse_SystemRootRoutesDegradedCountUnknown covers the degrade
// path of the route-count fallback: a route whose exact count timed out is
// returned with CountUnknown set and must still be listed (with no file count),
// while a route with a known zero count is empty and must be skipped.
func TestHandleMediaBrowse_SystemRootRoutesDegradedCountUnknown(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	snesPath := filepath.Join(romsRoot, "SNES")
	sharedPath := filepath.Join(romsRoot, "shared")
	snesAPIPath := filepath.ToSlash(snesPath)
	sharedAPIPath := filepath.ToSlash(sharedPath)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}},
			{ID: "SharedSNES", SystemID: "SNES", Folders: []string{"shared"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockSystemRootCandidatesNotReady(mockMediaDB)
	romsPrefix := filepath.ToSlash(romsRoot) + "/"
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(romsPrefix, "SNES")).
		Return(0, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(romsPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{snesAPIPath, sharedAPIPath}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		// Exact count timed out but the route is known to contain media.
		snesAPIPath: {Path: snesAPIPath, CountUnknown: true, SystemIDs: []string{"SNES"}},
		// Known-empty route: must be skipped entirely.
		sharedAPIPath: {Path: sharedAPIPath, FileCount: 0, SystemIDs: []string{"SNES"}},
	}, nil)

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "root", entry.Type)
	assert.Equal(t, snesAPIPath, entry.Path)
	assert.Equal(t, []string{"SNES"}, entry.SystemIDs)
	// Degraded route: listed but with no file count.
	assert.Nil(t, entry.FileCount)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_SystemRootRoutesIncludesIndexedDirectories(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	customPath := filepath.Join(romsRoot, "custom")
	customAPIPath := filepath.ToSlash(customPath)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockSystemRootCandidatesNotReady(mockMediaDB)
	romsPrefix := filepath.ToSlash(romsRoot) + "/"
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(romsPrefix, "SNES")).
		Return(0, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(romsPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{{Name: "custom", FileCount: 3, SystemIDs: []string{"SNES"}}}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{{Scheme: "steam://", FileCount: 2, SystemIDs: []string{"SNES"}}}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{customAPIPath, "steam://"}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		customAPIPath: {Path: customAPIPath, FileCount: 3, SystemIDs: []string{"SNES"}},
		"steam://":    {Path: "steam://", FileCount: 2, SystemIDs: []string{"SNES"}},
	}, nil)

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, customAPIPath, browseResults.Entries[0].Path)
	assert.Equal(t, "steam://", browseResults.Entries[1].Path)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_SystemRootRoutesDedupesCoveredParent(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	nesPath := filepath.Join(romsRoot, "NES")
	romsAPIPath := filepath.ToSlash(romsRoot)
	nesAPIPath := filepath.ToSlash(nesPath)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "NES", SystemID: "NES", Folders: []string{"NES"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockSystemRootCandidatesNotReady(mockMediaDB)
	romsPrefix := filepath.ToSlash(romsRoot) + "/"
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(romsPrefix, "NES")).
		Return(10, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(romsPrefix, "NES")).
		Return([]database.BrowseDirectoryResult{{Name: "NES", FileCount: 10, SystemIDs: []string{"NES"}}}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "NES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "NES" &&
				assert.ElementsMatch(t, []string{nesAPIPath, romsAPIPath}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		romsAPIPath: {Path: romsAPIPath, FileCount: 10, SystemIDs: []string{"NES"}},
		nesAPIPath:  {Path: nesAPIPath, FileCount: 10, SystemIDs: []string{"NES"}},
	}, nil)

	systems := []string{"NES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, nesAPIPath, browseResults.Entries[0].Path)
	require.NotNil(t, browseResults.Entries[0].FileCount)
	assert.Equal(t, 10, *browseResults.Entries[0].FileCount)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_SystemRootRoutesIncludesRootMedia(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	romsAPIPath := filepath.ToSlash(romsRoot)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockSystemRootCandidatesNotReady(mockMediaDB)
	romsPrefix := filepath.ToSlash(romsRoot) + "/"
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(romsPrefix, "SNES")).
		Return(1, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(romsPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{romsAPIPath}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		romsAPIPath: {Path: romsAPIPath, FileCount: 1, SystemIDs: []string{"SNES"}},
	}, nil)

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "root", entry.Type)
	assert.Equal(t, "roms", entry.Name)
	assert.Equal(t, romsAPIPath, entry.Path)
	require.NotNil(t, entry.FileCount)
	assert.Equal(t, 1, *entry.FileCount)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_SystemRootRoutesUsesCachedCandidates(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	romsAPIPath := filepath.ToSlash(romsRoot)
	snesPath := filepath.Join(romsRoot, "SNES")
	snesAPIPath := filepath.ToSlash(snesPath)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseSystemRootCandidatesOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{romsRoot}, opts.Roots)
		}),
	).Return(database.BrowseSystemRootCandidates{
		HasMedia: map[string]bool{romsRoot: true},
		Children: map[string][]string{romsRoot: {"SNES"}},
	}, true, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, browseVirtualSchemesSystemOpts(t, "SNES")).
		Return([]database.BrowseVirtualScheme{}, nil)
	mockMediaDB.On("BrowseRouteCounts", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseRouteCountsOptions) bool {
			return len(opts.Systems) == 1 && opts.Systems[0].ID == "SNES" &&
				assert.ElementsMatch(t, []string{romsAPIPath, snesAPIPath}, opts.Routes)
		}),
	).Return(map[string]database.BrowseRouteCount{
		snesAPIPath: {Path: snesAPIPath, FileCount: 12, SystemIDs: []string{"SNES"}},
	}, nil)

	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Systems: &systems})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, snesAPIPath, browseResults.Entries[0].Path)

	// BrowseFileCount and BrowseDirectories must NOT be called when the
	// candidates cache is ready — that's the whole point of the shortcut.
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertNotCalled(t, "BrowseDirectories", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestBuildMediaEntry_RelativePathSemantics(t *testing.T) {
	t.Parallel()

	root1 := browseTestAbsPath("root1")
	root2 := browseTestAbsPath("root2")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{root1, root2}).Times(3)
	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice([]platforms.Launcher{
		{ID: "primary", SystemID: "SNES", Folders: []string{"SNES"}},
		{ID: "alternate", SystemID: "SNES", Folders: []string{"AltSNES"}},
	})
	baseEnv := &requests.RequestEnv{
		Platform:      mockPlatform,
		Config:        &config.Instance{},
		LauncherCache: launcherCache,
	}

	tests := []struct {
		env     *requests.RequestEnv
		wantRel *string
		name    string
		path    string
	}{
		{
			name:    "second root and launcher folder converts",
			env:     baseEnv,
			path:    filepath.Join(root2, "AltSNES", "Game.sfc"),
			wantRel: stringPtr("SNES/Game.sfc"),
		},
		{name: "unmatched absolute path omitted", env: baseEnv, path: browseTestAbsPath("other", "Game.sfc")},
		{name: "virtual URI omitted", env: baseEnv, path: "steam://123"},
		{
			name: "missing platform omitted",
			env:  &requests.RequestEnv{LauncherCache: launcherCache},
			path: filepath.Join(root1, "SNES", "Game.sfc"),
		},
		{
			name: "missing launcher cache omitted",
			env:  &requests.RequestEnv{Platform: mockPlatform, Config: &config.Instance{}},
			path: filepath.Join(root1, "SNES", "Game.sfc"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := database.SearchResultWithCursor{
				MediaID: 1, SystemID: "SNES", Name: "Game", Path: tt.path,
			}
			entry := buildMediaEntry(&result, tt.env)
			assert.Equal(t, tt.path, entry.Path)
			require.NotNil(t, entry.ZapScript)
			if tt.wantRel == nil {
				assert.Nil(t, entry.RelPath)
			} else {
				require.NotNil(t, entry.RelPath)
				assert.Equal(t, *tt.wantRel, *entry.RelPath)
			}
		})
	}
	mockPlatform.AssertExpectations(t)
}

func TestBuildBrowseResponse_SingletonAnnotation_WhenZipsAsDirsEnabled(t *testing.T) {
	t.Parallel()

	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	systems := []systemdefs.System{{ID: "NES"}}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))
	dirName := "Game.zip"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Game.nes")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: nesSystem,
	}
	tags := []database.TagInfo{{Type: "favorite", Tag: "true", Label: "Favorite"}}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          tags,
		ZapScriptTags: []database.TagInfo{},
		HasCover:      true,
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"roms"})
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 1}}).
		Return(alias, nil).Once()

	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice([]platforms.Launcher{{
		ID: "NES", SystemID: "NES", Folders: []string{"NES"},
	}})
	env := &requests.RequestEnv{
		Context:       context.Background(),
		Database:      &database.Database{MediaDB: mockMediaDB},
		Platform:      mockPlatform,
		Config:        &config.Instance{},
		LauncherCache: launcherCache,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: dirName, FileCount: 1, SystemIDs: []string{"NES"}}},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Equal(t, row.DBID, entry.MediaID)
	require.NotNil(t, entry.SystemID)
	assert.Equal(t, "NES", *entry.SystemID)
	require.NotNil(t, entry.ZapScript)
	assert.NotEmpty(t, *entry.ZapScript)
	require.NotNil(t, entry.RelPath)
	assert.Equal(t, "NES/Game.zip/Game.nes", *entry.RelPath)
	assert.Equal(t, tags, entry.Tags)
	assert.True(t, entry.HasCover)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestBuildBrowseResponse_SingletonAnnotation_UsesMediaDisplayNameFallbacks(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))

	tests := []struct {
		name      string
		dirName   string
		mediaPath string
		sortName  string
		titleName string
		wantName  string
	}{
		{
			name:      "sort name",
			dirName:   "D (USA)",
			mediaPath: filepath.ToSlash(filepath.Join("roms", "PSX", "D (USA)", "D (USA) (Disc 1).chd")),
			sortName:  "D (Disc 1)",
			titleName: "D",
			wantName:  "D",
		},
		{
			name:      "path basename",
			dirName:   "D (USA)",
			mediaPath: filepath.ToSlash(filepath.Join("roms", "PSX", "D (USA)", "D (USA) (Disc 2).chd")),
			titleName: "D",
			wantName:  "D (USA) (Disc 2)",
		},
		{
			name:      "title name",
			dirName:   "Title Fallback",
			titleName: "Title Fallback",
			wantName:  "Title Fallback",
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dirPath := filepath.ToSlash(filepath.Join(path, tt.dirName))
			row := database.MediaFullRow{
				Media: database.Media{
					DBID:      int64(20 + i),
					Path:      tt.mediaPath,
					ParentDir: dirPath + "/",
					SortName:  tt.sortName,
				},
				Title: database.MediaTitle{
					DBID: int64(30 + i),
					Name: tt.titleName,
					Slug: slugs.Slugify(slugs.MediaTypeGame, tt.titleName),
				},
				System: psxSystem,
			}
			alias := []database.SingletonContainerAlias{{
				ChildDir:      dirPath + "/",
				Row:           row,
				Tags:          []database.TagInfo{},
				ZapScriptTags: []database.TagInfo{},
			}}

			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
			mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
			mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
				[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 1}}).
				Return(alias, nil).Once()

			env := &requests.RequestEnv{
				Context:  context.Background(),
				Database: &database.Database{MediaDB: mockMediaDB},
				Platform: mockPlatform,
			}
			result, err := buildBrowseResponse(env, path,
				[]database.BrowseDirectoryResult{{Name: tt.dirName, FileCount: 1, SystemIDs: []string{"PSX"}}},
				nil, defaultMaxResults, 0, 0, nil, false, systems)
			require.NoError(t, err)
			browseResults, ok := result.(models.BrowseResults)
			require.True(t, ok)
			require.Len(t, browseResults.Entries, 1)
			entry := browseResults.Entries[0]
			assert.Equal(t, "directory", entry.Type)
			assert.Equal(t, tt.wantName, entry.Name)
			assert.Equal(t, dirPath, entry.Path)
			assert.Equal(t, row.DBID, entry.MediaID)
			require.NotNil(t, entry.SystemID)
			assert.Equal(t, "PSX", *entry.SystemID)
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestBuildBrowseResponse_SingletonAnnotation_InferredFromDirSystemIDs(t *testing.T) {
	t.Parallel()

	// systems filter is empty — system must be inferred from dir.SystemIDs.
	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))
	dirName := "Game.zip"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Game.nes")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: nesSystem,
	}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 1}}).
		Return(alias, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	// No systems filter passed — inferred from dir.SystemIDs.
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: dirName, FileCount: 1, SystemIDs: []string{"NES"}}},
		nil, defaultMaxResults, 0, 0, nil, false, nil)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Equal(t, row.DBID, entry.MediaID)
	require.NotNil(t, entry.SystemID)
	assert.Equal(t, "NES", *entry.SystemID)
	require.NotNil(t, entry.ZapScript)
	assert.NotEmpty(t, *entry.ZapScript)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// An unfiltered page spanning several systems resolves nothing, on purpose.
// Browsing a media root lists one directory per installed system, each with a
// recursive file count in the hundreds, and that page is indistinguishable here
// from this one. A client wanting aliases across systems names the systems.
func TestBuildBrowseResponse_SingletonAnnotation_SkipsUnfilteredMultiSystemPage(t *testing.T) {
	t.Parallel()

	path := filepath.ToSlash(filepath.Join("roms", "shared"))
	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "NES", FileCount: 1, SystemIDs: []string{"NES"}},
			{Name: "SNES", FileCount: 1, SystemIDs: []string{"SNES"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false, nil)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	for _, entry := range browseResults.Entries {
		assert.Zero(t, entry.MediaID)
		assert.Nil(t, entry.ZapScript)
	}
	mockPlatform.AssertNotCalled(t, "Settings")
	mockMediaDB.AssertNotCalled(t, "FindSystemBySystemID", mock.Anything)
	mockMediaDB.AssertNotCalled(t, "ResolveSingletonContainerAliases", mock.Anything, mock.Anything, mock.Anything)
}

// A disc folder collapses on ordinary platforms too, not only where zips browse
// as directories. This is the shape issue #1263 reports: one cue sheet and its
// bin tracks in a folder named after the game.
func TestBuildBrowseResponse_SingletonAnnotation_WhenZipsAsDirsDisabled(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirName := "Cool Game"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Cool Game.cue")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Cool Game"},
		System: psxSystem,
	}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
		HasCover:      true,
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false}).Maybe()
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"roms"})
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 3}}).
		Return(alias, nil).Once()

	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice([]platforms.Launcher{{
		ID: "PSX", SystemID: "PSX", Folders: []string{"PSX"},
	}})
	env := &requests.RequestEnv{
		Context:       context.Background(),
		Database:      &database.Database{MediaDB: mockMediaDB},
		Platform:      mockPlatform,
		Config:        &config.Instance{},
		LauncherCache: launcherCache,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: dirName, FileCount: 3, SystemIDs: []string{"PSX"}}},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Equal(t, row.DBID, entry.MediaID)
	assert.Equal(t, "Cool Game", entry.Name)
	require.NotNil(t, entry.ZapScript)
	assert.NotEmpty(t, *entry.ZapScript)
	assert.True(t, entry.HasCover)
	mockMediaDB.AssertExpectations(t)
}

func TestBuildBrowseResponse_AnnotatesLogicalBinCueDirectory(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Game"))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Game.cue")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: psxSystem,
	}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
		HasCover:      true,
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 2}}).
		Return(alias, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Game", FileCount: 2, SystemIDs: []string{"PSX"}}},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Equal(t, row.DBID, entry.MediaID)
	require.NotNil(t, entry.ZapScript)
	assert.NotEmpty(t, *entry.ZapScript)
	assert.True(t, entry.HasCover)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestBuildBrowseResponse_NestedOnlyDirectoryRemainsPlain(t *testing.T) {
	t.Parallel()

	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	systems := []systemdefs.System{{ID: "NES"}}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	// ResolveSingletonContainerAliases returns nil — no alias for the nested dir.
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: path + "/Collection/", FileCount: 1}}).
		Return([]database.SingletonContainerAlias(nil), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Collection", FileCount: 1, SystemIDs: []string{"NES"}}},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Zero(t, entry.MediaID)
	assert.Nil(t, entry.ZapScript)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestBuildBrowseResponse_SingletonAnnotation_MultiSystemDirSkipsLookup(t *testing.T) {
	t.Parallel()

	// MiSTer's _Arcade/_alternatives tree holds media for a dozen systems at
	// once, which is what keeps it out of alias resolution — no Settings,
	// system lookup, or resolver calls at all. Its size has nothing to do with
	// it: a directory of any size collapses or not by the container rule alone.
	systems := []systemdefs.System{{ID: "Arcade"}}
	path := filepath.ToSlash(filepath.Join("media", "fat", "_Arcade"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{
			Name:      "_alternatives",
			FileCount: 5000,
			SystemIDs: []string{"Arcade", "CPS1", "CPS2", "IremM72", "SegaSystem16"},
		}},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	entry := browseResults.Entries[0]
	assert.Zero(t, entry.MediaID)
	assert.Nil(t, entry.ZapScript)
	mockMediaDB.AssertNotCalled(t, "FindSystemBySystemID", mock.Anything)
	mockMediaDB.AssertNotCalled(t, "ResolveSingletonContainerAliases", mock.Anything)
	mockPlatform.AssertNotCalled(t, "Settings")
}

func TestBuildBrowseResponse_SingletonAnnotation_LargeDirIsOfferedToResolver(t *testing.T) {
	t.Parallel()

	// A large directory is a candidate like any other. It stays a plain
	// directory because the resolver returns no alias for it, not because
	// browse refused to ask — that refusal is what made browse disagree with
	// media.meta and the scrapers about the same folder.
	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	systems := []systemdefs.System{{ID: "NES"}}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Game"))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Game.nes")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: nesSystem,
	}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
	collectionPath := filepath.ToSlash(filepath.Join(path, "Collection"))
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
		[]database.SingletonAliasCandidate{
			{ChildDir: dirPath + "/", FileCount: 1},
			{ChildDir: collectionPath + "/", FileCount: 500},
		}).
		Return(alias, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "Game", FileCount: 1, SystemIDs: []string{"NES"}},
			{Name: "Collection", FileCount: 500, SystemIDs: []string{"NES"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, row.DBID, browseResults.Entries[0].MediaID)
	assert.Zero(t, browseResults.Entries[1].MediaID)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// TestBuildBrowseResponse_SingletonAnnotation_ManyTrackDiscFolderPromoted is
// the case from #1378: a PSX folder holding one cue sheet and 70 bin tracks.
// media.meta resolved it to the cue and the scrapers wrote folder-named artwork
// to that row, while browse returned it as a plain directory because a file
// count above 64 kept it away from the resolver.
func TestBuildBrowseResponse_SingletonAnnotation_ManyTrackDiscFolderPromoted(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 2, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("media", "fat", "games", "ZapDisc"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Yankee"))
	cuePath := filepath.ToSlash(filepath.Join(dirPath, "Yankee.cue"))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      cuePath,
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Yankee"},
		System: psxSystem,
	}
	alias := []database.SingletonContainerAlias{{
		ChildDir:      dirPath + "/",
		Row:           row,
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
		HasCover:      true,
	}}

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 71}}).
		Return(alias, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "Yankee", FileCount: 71, SystemIDs: []string{"PSX"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false, systems)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)

	entry := browseResults.Entries[0]
	assert.Equal(t, "directory", entry.Type)
	assert.Equal(t, dirPath, entry.Path)
	assert.Equal(t, row.DBID, entry.MediaID)
	assert.Equal(t, "Yankee", entry.Name)
	require.NotNil(t, entry.ZapScript)
	assert.True(t, entry.HasCover)
	require.NotNil(t, entry.FileCount)
	assert.Equal(t, 71, *entry.FileCount)
	mockMediaDB.AssertExpectations(t)
}

func TestBuildBrowseResponse_SingletonAnnotation_HasCoverPropagated(t *testing.T) {
	t.Parallel()

	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	systems := []systemdefs.System{{ID: "NES"}}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))
	dirName := "Game.zip"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Game.nes")),
			ParentDir: dirPath + "/",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: nesSystem,
	}

	tests := []struct {
		name              string
		aliasHasCover     bool
		directoryHasCover bool
	}{
		{name: "alias cover propagates", aliasHasCover: true},
		{name: "no cover stays false"},
		{name: "directory cover survives alias enrichment", directoryHasCover: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			alias := []database.SingletonContainerAlias{{
				ChildDir:      dirPath + "/",
				Row:           row,
				Tags:          []database.TagInfo{},
				ZapScriptTags: []database.TagInfo{},
				HasCover:      tt.aliasHasCover,
			}}

			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
			mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
			mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
				[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 1}}).
				Return(alias, nil).Once()

			env := &requests.RequestEnv{
				Context:  context.Background(),
				Database: &database.Database{MediaDB: mockMediaDB},
				Platform: mockPlatform,
			}
			result, err := buildBrowseResponse(env, path,
				[]database.BrowseDirectoryResult{{
					Name: dirName, FileCount: 1, SystemIDs: []string{"NES"}, HasCover: tt.directoryHasCover,
				}}, nil, defaultMaxResults, 0, 0, nil, false, systems)
			require.NoError(t, err)
			browseResults, ok := result.(models.BrowseResults)
			require.True(t, ok)
			require.Len(t, browseResults.Entries, 1)
			entry := browseResults.Entries[0]
			assert.Equal(t, "directory", entry.Type)
			assert.Equal(t, row.DBID, entry.MediaID)
			assert.Equal(t, tt.aliasHasCover || tt.directoryHasCover, entry.HasCover)
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestBuildBrowseResponse_MultiDiscDirectory(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirName := "Chrono Cross (USA)"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	row := database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join(dirPath, "Chrono Cross (USA) (Disc 1).cue")),
			ParentDir: dirPath + "/",
			SortName:  "Chrono Cross (Disc 1)",
		},
		Title:  database.MediaTitle{DBID: 30, Name: "Chrono Cross"},
		System: psxSystem,
	}
	discTag := database.TagInfo{Type: "disc", Tag: "1"}
	regionTag := database.TagInfo{Type: "region", Tag: "us"}

	tests := []struct {
		name              string
		wantScript        string
		wantColor         string
		wantTags          []database.TagInfo
		multiDisc         bool
		directoryHasCover bool
	}{
		{
			name:       "disc set drops the disc tag but still launches disc one",
			multiDisc:  true,
			wantTags:   []database.TagInfo{regionTag},
			wantScript: "@PSX/Chrono Cross (disc:1) (region:us)",
			wantColor:  "#112233",
		},
		{
			name:       "single launch target keeps its disc tag",
			wantTags:   []database.TagInfo{discTag, regionTag},
			wantScript: "@PSX/Chrono Cross (disc:1) (region:us)",
			wantColor:  "#112233",
		},
		{
			name:              "folder artwork is not given the disc's cover colour",
			multiDisc:         true,
			directoryHasCover: true,
			wantTags:          []database.TagInfo{regionTag},
			wantScript:        "@PSX/Chrono Cross (disc:1) (region:us)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			alias := []database.SingletonContainerAlias{{
				ChildDir:      dirPath + "/",
				Row:           row,
				Tags:          []database.TagInfo{discTag, regionTag},
				ZapScriptTags: []database.TagInfo{discTag, regionTag},
				HasCover:      true,
				MultiDisc:     tt.multiDisc,
			}}

			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
			mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
			mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
				[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 2}}).
				Return(alias, nil).Once()
			mockMediaDB.On("GetMediaCoverColors", mock.Anything, []int64{row.DBID}).
				Return(map[int64]uint32{row.DBID: 0x112233}, nil).Once()

			env := &requests.RequestEnv{
				Context:  context.Background(),
				Database: &database.Database{MediaDB: mockMediaDB},
				Platform: mockPlatform,
			}
			result, err := buildBrowseResponse(env, path,
				[]database.BrowseDirectoryResult{{
					Name: dirName, FileCount: 2, SystemIDs: []string{"PSX"}, HasCover: tt.directoryHasCover,
				}}, nil, defaultMaxResults, 0, 0, nil, false, systems)
			require.NoError(t, err)
			browseResults, ok := result.(models.BrowseResults)
			require.True(t, ok)
			require.Len(t, browseResults.Entries, 1)
			entry := browseResults.Entries[0]
			assert.Equal(t, "directory", entry.Type)
			assert.Equal(t, dirPath, entry.Path)
			assert.Equal(t, "Chrono Cross", entry.Name)
			assert.Equal(t, row.DBID, entry.MediaID)
			assert.Equal(t, tt.multiDisc, entry.MultiDisc)
			assert.Equal(t, tt.wantTags, entry.DisambiguatingTags)
			assert.Equal(t, []database.TagInfo{discTag, regionTag}, entry.Tags)
			require.NotNil(t, entry.ZapScript)
			assert.Equal(t, tt.wantScript, *entry.ZapScript)
			assert.Equal(t, tt.wantColor, entry.CoverColor)
			assert.True(t, entry.HasCover)
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestBuildBrowseResponse_MultiDiscDirectoryLaunchesLastPlayedDisc(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	systems := []systemdefs.System{{ID: "PSX"}}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirName := "Chrono Cross (USA)"
	dirPath := filepath.ToSlash(filepath.Join(path, dirName))
	discRow := func(dbid int64, disc string) database.MediaFullRow {
		return database.MediaFullRow{
			Media: database.Media{
				DBID:      dbid,
				Path:      filepath.ToSlash(filepath.Join(dirPath, "Chrono Cross (USA) (Disc "+disc+").cue")),
				ParentDir: dirPath + "/",
				SortName:  "Chrono Cross (Disc " + disc + ")",
			},
			Title:  database.MediaTitle{DBID: 30, Name: "Chrono Cross"},
			System: psxSystem,
		}
	}
	discAlias := func(row database.MediaFullRow, disc string) []database.SingletonContainerAlias {
		tags := []database.TagInfo{{Type: "disc", Tag: disc}}
		return []database.SingletonContainerAlias{{
			ChildDir: dirPath + "/", Row: row, Tags: tags, ZapScriptTags: tags, HasCover: true, MultiDisc: true,
		}}
	}
	disc1, disc2 := discRow(20, "1"), discRow(21, "2")
	otherGame := filepath.ToSlash(filepath.Join(path, "Other", "Other.chd"))

	tests := []struct {
		historyErr error
		name       string
		wantScript string
		history    []database.MediaHistoryEntry
		wantID     int64
		reresolved bool
	}{
		{
			name: "the disc played last wins over an older one",
			history: []database.MediaHistoryEntry{
				{SystemID: "PSX", MediaPath: otherGame},
				{SystemID: "PSX", MediaPath: disc2.Path},
				{SystemID: "PSX", MediaPath: disc1.Path},
			},
			reresolved: true,
			wantID:     disc2.DBID,
			wantScript: "@PSX/Chrono Cross (disc:2)",
		},
		{
			name:       "the first disc played last needs no second resolution",
			history:    []database.MediaHistoryEntry{{SystemID: "PSX", MediaPath: disc1.Path}},
			wantID:     disc1.DBID,
			wantScript: "@PSX/Chrono Cross (disc:1)",
		},
		{
			name:       "an unplayed folder launches the first disc",
			history:    []database.MediaHistoryEntry{{SystemID: "PSX", MediaPath: otherGame}},
			wantID:     disc1.DBID,
			wantScript: "@PSX/Chrono Cross (disc:1)",
		},
		{
			name:       "a history failure leaves the first disc",
			historyErr: errors.New("history unavailable"),
			wantID:     disc1.DBID,
			wantScript: "@PSX/Chrono Cross (disc:1)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockMediaDB := helpers.NewMockMediaDBI()
			mockUserDB := helpers.NewMockUserDBI()
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
			mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
			mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
				[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 2}}).
				Return(discAlias(disc1, "1"), nil).Once()
			mockUserDB.On("GetDistinctMediaHistory", mock.Anything, []string{"PSX"}, int64(0),
				lastPlayedDiscHistoryLimit).Return(tt.history, tt.historyErr).Once()
			if tt.reresolved {
				mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
					[]database.SingletonAliasCandidate{{
						ChildDir: dirPath + "/", FileCount: 2, PreferredPath: disc2.Path,
					}}).Return(discAlias(disc2, "2"), nil).Once()
			}
			mockMediaDB.On("GetMediaCoverColors", mock.Anything, []int64{tt.wantID}).
				Return(map[int64]uint32{}, nil).Once()

			env := &requests.RequestEnv{
				Context:  context.Background(),
				Database: &database.Database{MediaDB: mockMediaDB, UserDB: mockUserDB},
				Platform: mockPlatform,
			}
			result, err := buildBrowseResponse(env, path,
				[]database.BrowseDirectoryResult{{Name: dirName, FileCount: 2, SystemIDs: []string{"PSX"}}},
				nil, defaultMaxResults, 0, 0, nil, false, systems)
			require.NoError(t, err)
			browseResults, ok := result.(models.BrowseResults)
			require.True(t, ok)
			require.Len(t, browseResults.Entries, 1)
			entry := browseResults.Entries[0]
			assert.True(t, entry.MultiDisc)
			assert.Equal(t, tt.wantID, entry.MediaID)
			require.NotNil(t, entry.ZapScript)
			assert.Equal(t, tt.wantScript, *entry.ZapScript)
			assert.Empty(t, entry.DisambiguatingTags)
			mockMediaDB.AssertExpectations(t)
			mockUserDB.AssertExpectations(t)
		})
	}
}

// Artwork is often stored against one disc only. A folder whose last played
// disc has none still has the cover media.image serves for the folder's path,
// so the entry must keep saying it has one.
func TestBuildBrowseResponse_MultiDiscDirectoryKeepsCoverOfAnotherDisc(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Final Fantasy VII (USA)"))
	alias := func(dbid int64, disc string, hasCover bool) []database.SingletonContainerAlias {
		tags := []database.TagInfo{{Type: "disc", Tag: disc}}
		return []database.SingletonContainerAlias{{
			ChildDir: dirPath + "/",
			Row: database.MediaFullRow{
				Media: database.Media{
					DBID:      dbid,
					Path:      dirPath + "/Final Fantasy VII (USA) (Disc " + disc + ").cue",
					ParentDir: dirPath + "/",
				},
				Title:  database.MediaTitle{DBID: 30, Name: "Final Fantasy VII"},
				System: psxSystem,
			},
			Tags: tags, ZapScriptTags: tags, HasCover: hasCover, MultiDisc: true,
		}}
	}
	disc1, disc2 := alias(20, "1", true), alias(21, "2", false)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockUserDB := helpers.NewMockUserDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 2}}).Return(disc1, nil).Once()
	mockUserDB.On("GetDistinctMediaHistory", mock.Anything, []string{"PSX"}, int64(0), lastPlayedDiscHistoryLimit).
		Return([]database.MediaHistoryEntry{{SystemID: "PSX", MediaPath: disc2[0].Row.Path}}, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{
			ChildDir: dirPath + "/", FileCount: 2, PreferredPath: disc2[0].Row.Path,
		}}).Return(disc2, nil).Once()
	mockMediaDB.On("GetMediaCoverColors", mock.Anything, mock.Anything).Return(map[int64]uint32{}, nil).Maybe()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB, UserDB: mockUserDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Final Fantasy VII (USA)", FileCount: 2, SystemIDs: []string{"PSX"}}},
		nil, defaultMaxResults, 0, 0, nil, false, []systemdefs.System{{ID: "PSX"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, int64(21), browseResults.Entries[0].MediaID, "the last played disc is the launch target")
	assert.True(t, browseResults.Entries[0].HasCover)
}

func TestBuildBrowseResponse_SingleLaunchTargetReadsNoHistory(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 1, SystemID: "PSX"}
	path := filepath.ToSlash(filepath.Join("roms", "PSX"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Game"))
	row := database.MediaFullRow{
		Media:  database.Media{DBID: 20, Path: dirPath + "/Game.cue", ParentDir: dirPath + "/"},
		Title:  database.MediaTitle{DBID: 30, Name: "Game"},
		System: psxSystem,
	}
	mockMediaDB := helpers.NewMockMediaDBI()
	// Any history read fails the test: the mock has no expectation for one.
	mockUserDB := helpers.NewMockUserDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 2}}).
		Return([]database.SingletonContainerAlias{{ChildDir: dirPath + "/", Row: row}}, nil).Once()
	mockMediaDB.On("GetMediaCoverColors", mock.Anything, []int64{row.DBID}).
		Return(map[int64]uint32{}, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB, UserDB: mockUserDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Game", FileCount: 2, SystemIDs: []string{"PSX"}}},
		nil, defaultMaxResults, 0, 0, nil, false, []systemdefs.System{{ID: "PSX"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, row.DBID, browseResults.Entries[0].MediaID)
	mockMediaDB.AssertExpectations(t)
}

func TestBuildBrowseResponse_FileNamesDropSetMarkers(t *testing.T) {
	t.Parallel()

	path := filepath.ToSlash(filepath.Join("roms", "PSX", "Chrono Cross (USA)"))
	discTag := func(n string) []database.TagInfo { return []database.TagInfo{{Type: "disc", Tag: n}} }
	files := []database.SearchResultWithCursor{
		{
			MediaID: 1, SystemID: "PSX", Name: "Chrono Cross (Disc 1)",
			Path: path + "/Chrono Cross (USA) (Disc 1).cue", ZapScriptTags: discTag("1"),
		},
		{
			MediaID: 2, SystemID: "PSX", Name: "Chrono Cross (Disc 2)",
			Path: path + "/Chrono Cross (USA) (Disc 2).cue", ZapScriptTags: discTag("2"),
		},
		{MediaID: 3, SystemID: "PSX", Name: "Readme (Final)", Path: path + "/Readme (Final).cue"},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: helpers.NewMockMediaDBI()},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path, nil, files, defaultMaxResults, 0, 0, nil, false, nil)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 3)

	assert.Equal(t, "Chrono Cross", browseResults.Entries[0].Name)
	assert.Equal(t, discTag("1"), browseResults.Entries[0].DisambiguatingTags)
	require.NotNil(t, browseResults.Entries[0].ZapScript)
	assert.Equal(t, "@PSX/Chrono Cross (disc:1)", *browseResults.Entries[0].ZapScript)
	assert.False(t, browseResults.Entries[0].MultiDisc)

	assert.Equal(t, "Chrono Cross", browseResults.Entries[1].Name)
	assert.Equal(t, discTag("2"), browseResults.Entries[1].DisambiguatingTags)
	require.NotNil(t, browseResults.Entries[1].ZapScript)
	assert.Equal(t, "@PSX/Chrono Cross (disc:2)", *browseResults.Entries[1].ZapScript)

	assert.Equal(t, "Readme (Final)", browseResults.Entries[2].Name)
}

func TestDedupeSystemRootEntries(t *testing.T) {
	t.Parallel()

	count := func(v int) *int { return &v }
	path := func(parts ...string) string {
		return filepath.Join(append([]string{string(filepath.Separator)}, parts...)...)
	}

	tests := []struct {
		name    string
		entries []models.BrowseEntry
		want    []string
	}{
		{
			name: "single child absorbs parent",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: count(10)},
				{Path: path("media", "fat", "games", "NES"), FileCount: count(10)},
			},
			want: []string{path("media", "fat", "games", "NES")},
		},
		{
			name: "children absorb parent with aggregate count",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: count(15)},
				{Path: path("media", "fat", "games", "NES"), FileCount: count(10)},
				{Path: path("media", "fat", "games", "NES Hacks"), FileCount: count(5)},
			},
			want: []string{path("media", "fat", "games", "NES"), path("media", "fat", "games", "NES Hacks")},
		},
		{
			name: "grandparent absorbed by deeper descendants",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games", "MegaDrive"), FileCount: count(3)},
				{Path: path("media", "fat", "games", "Genesis"), FileCount: count(8387)},
				{Path: path("media", "fat", "games"), FileCount: count(8390)},
				{Path: path("media", "fat"), FileCount: count(8390)},
			},
			want: []string{
				path("media", "fat", "games", "MegaDrive"),
				path("media", "fat", "games", "Genesis"),
			},
		},
		{
			name: "parent retained when descendants do not cover count",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: count(20)},
				{Path: path("media", "fat", "games", "NES"), FileCount: count(10)},
				{Path: path("media", "fat", "games", "NES Hacks"), FileCount: count(5)},
			},
			want: []string{
				path("media", "fat", "games"),
				path("media", "fat", "games", "NES"),
				path("media", "fat", "games", "NES Hacks"),
			},
		},
		{
			name: "unknown descendant count retains parent",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: count(20)},
				{Path: path("media", "fat", "games", "NES"), FileCount: nil},
			},
			want: []string{
				path("media", "fat", "games"),
				path("media", "fat", "games", "NES"),
			},
		},
		{
			name: "sibling equal counts are unrelated",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games", "NES"), FileCount: count(10)},
				{Path: path("media", "fat", "alt", "NES"), FileCount: count(10)},
			},
			want: []string{path("media", "fat", "games", "NES"), path("media", "fat", "alt", "NES")},
		},
		{
			name: "nil counts are not deduped",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: nil},
				{Path: path("media", "fat", "games", "NES"), FileCount: count(10)},
				{Path: path("media", "fat", "games", "SNES"), FileCount: nil},
			},
			want: []string{
				path("media", "fat", "games"),
				path("media", "fat", "games", "NES"),
				path("media", "fat", "games", "SNES"),
			},
		},
		{
			name: "string prefix is not ancestry",
			entries: []models.BrowseEntry{
				{Path: path("media", "fat", "games"), FileCount: count(10)},
				{Path: path("media", "fat", "games-extra"), FileCount: count(10)},
			},
			want: []string{path("media", "fat", "games"), path("media", "fat", "games-extra")},
		},
		{
			name: "virtual schemes are ignored",
			entries: []models.BrowseEntry{
				{Path: "box://", FileCount: count(10)},
				{Path: "box://NES", FileCount: count(10)},
			},
			want: []string{"box://", "box://NES"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := dedupeSystemRootEntries(tt.entries)
			gotPaths := make([]string, 0, len(got))
			for _, entry := range got {
				gotPaths = append(gotPaths, entry.Path)
			}

			assert.Equal(t, tt.want, gotPaths)
		})
	}
}

func TestHandleMediaBrowse_FilesystemDirectory(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	romsAPIPath := filepath.ToSlash(romsRoot)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts(romsAPIPath+"/")).
		Return([]database.BrowseDirectoryResult{
			{Name: "NES", FileCount: 100},
			{Name: "SNES", FileCount: 200},
		}, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil)

	path := romsAPIPath
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, romsAPIPath, browseResults.Path)
	require.Len(t, browseResults.Entries, 2)

	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	assert.Equal(t, "NES", browseResults.Entries[0].Name)
	assert.Equal(t, romsAPIPath+"/NES", browseResults.Entries[0].Path)
	require.NotNil(t, browseResults.Entries[0].FileCount)
	assert.Equal(t, 100, *browseResults.Entries[0].FileCount)

	assert.Equal(t, "SNES", browseResults.Entries[1].Name)
	mockMediaDB.AssertExpectations(t)
	// A complete page already holds every entry, so no count query runs.
	mockMediaDB.AssertNotCalled(t, "BrowseDirCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
}

// TestHandleMediaBrowse_LauncherMediaDirOutsideRoots covers a custom launcher
// pointed at a directory that is not under any scan root. Its media indexes and
// launches, so refusing to open the directory that holds it left the library
// half visible.
func TestHandleMediaBrowse_LauncherMediaDirOutsideRoots(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	mediaDir := browseTestAbsPath("tmp", "famicom")
	mediaAPIPath := filepath.ToSlash(mediaDir)
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Famicom", SystemID: "NES", Folders: []string{mediaDir}, Extensions: []string{".nes"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts(mediaAPIPath+"/")).
		Return([]database.BrowseDirectoryResult{{Name: "Japan", FileCount: 4}}, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil)

	path := mediaAPIPath
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, mediaAPIPath, browseResults.Path)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "Japan", browseResults.Entries[0].Name)
	mockMediaDB.AssertExpectations(t)
	mockMediaDB.AssertNotCalled(t, "BrowseDirCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
}

func TestHandleMediaBrowse_FilesystemWithFiles(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{
				SystemID: "snes", Name: "Super Mario World",
				Path: "/roms/SNES/Super Mario World.sfc", MediaID: 1,
			},
			{
				SystemID: "snes", Name: "Zelda",
				Path: "/roms/SNES/Zelda.sfc", MediaID: 2,
			},
		}, nil)

	path := "/roms/SNES"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, 2, browseResults.TotalFiles)
	mockMediaDB.AssertNotCalled(t, "BrowseDirCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	assert.Equal(t, "media", browseResults.Entries[0].Type)
	assert.Equal(t, "Super Mario World", browseResults.Entries[0].Name)
	require.NotNil(t, browseResults.Entries[0].SystemID)
	assert.Equal(t, "snes", *browseResults.Entries[0].SystemID)
	require.NotNil(t, browseResults.Entries[0].ZapScript)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_FilesystemFiltersFilesByTags(t *testing.T) {
	t.Parallel()

	romsRoot := filepath.Join(browseTestAbsPath(), "roms")
	snesPath := filepath.Join(romsRoot, "SNES")
	dbSNESPrefix := filepath.ToSlash(snesPath) + "/"

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	tagMatcher := func(tags []zapscript.TagFilter) bool {
		return len(tags) == 1 && tags[0].Type == "user" && tags[0].Value == "favorite"
	}
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts(dbSNESPrefix)).
		Return([]database.BrowseDirectoryResult{{Name: "RPG", FileCount: 99}}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts(dbSNESPrefix)).
		Return(1, nil).Maybe()
	mockMediaDB.On("BrowseFiles", mock.Anything,
		mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
			return opts.PathPrefix == dbSNESPrefix && tagMatcher(opts.Tags)
		})).Return([]database.SearchResultWithCursor{{
		SystemID: "SNES",
		Name:     "Chrono Trigger",
		Path:     filepath.ToSlash(filepath.Join(snesPath, "Chrono Trigger.sfc")),
		MediaID:  7,
	}}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
			return opts.PathPrefix == dbSNESPrefix && tagMatcher(opts.Tags)
		})).Return(1, nil).Maybe()

	path := snesPath
	tags := []string{"user:favorite"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
		Tags: &tags,
	})
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 1, browseResults.TotalDirs)
	assert.Equal(t, 1, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	assert.Equal(t, 99, *browseResults.Entries[0].FileCount)
	assert.Zero(t, browseResults.Entries[0].MediaID, "tagged directories must not be promoted to media aliases")
	assert.Equal(t, "media", browseResults.Entries[1].Type)
	mockMediaDB.AssertNotCalled(t, "ResolveSingletonContainerAliases", mock.Anything, mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_FilesystemFiltersBySystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	sharedPath := filepath.Join(romsRoot, "shared")
	sharedPrefix := filepath.ToSlash(sharedPath) + "/"
	chronoPath := filepath.ToSlash(filepath.Join(sharedPath, "Chrono Trigger.sfc"))
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(sharedPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{
			{Name: "RPG", FileCount: 3, SystemIDs: []string{"SNES"}},
		}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(sharedPrefix, "SNES")).
		Return(1, nil).Maybe()
	mockMediaDB.On("BrowseFiles", mock.Anything, browseFilesSystemOpts(sharedPrefix, "SNES")).
		Return([]database.SearchResultWithCursor{
			{
				SystemID: "snes", Name: "Chrono Trigger",
				Path: chronoPath, MediaID: 7,
			},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(sharedPrefix, "SNES")).
		Return(1, nil).Maybe()
	stubNoSingletonAliases(mockMediaDB, "SNES")

	path := filepath.ToSlash(sharedPath)
	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:    &path,
		Systems: &systems,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 1, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	assert.Equal(t, []string{"SNES"}, browseResults.Entries[0].SystemIDs)
	assert.Equal(t, "media", browseResults.Entries[1].Type)
	require.NotNil(t, browseResults.Entries[1].SystemID)
	assert.Equal(t, "snes", *browseResults.Entries[1].SystemID)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_Pagination(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// Return 3 results when limit is maxResults+1=3 (maxResults=2),
	// triggering hasNextPage=true.
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts("/roms/SNES/")).
		Return(0, nil).Maybe()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{SystemID: "snes", Name: "Alpha", Path: "/roms/SNES/Alpha.sfc", MediaID: 1, SortValue: "Alpha"},
			{SystemID: "snes", Name: "Beta", Path: "/roms/SNES/Beta.sfc", MediaID: 2, SortValue: "Beta"},
			{SystemID: "snes", Name: "Gamma", Path: "/roms/SNES/Gamma.sfc", MediaID: 3, SortValue: "Gamma"},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(5, nil).Maybe()

	path := "/roms/SNES"
	maxResults := 2
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	// Only maxResults entries returned (3rd truncated)
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "Alpha", browseResults.Entries[0].Name)
	assert.Equal(t, "Beta", browseResults.Entries[1].Name)
	assert.Equal(t, 5, browseResults.TotalFiles)

	// Pagination present with next cursor
	require.NotNil(t, browseResults.Pagination)
	assert.True(t, browseResults.Pagination.HasNextPage)
	assert.Equal(t, 2, browseResults.Pagination.PageSize)
	require.NotNil(t, browseResults.Pagination.NextCursor)

	// Decode cursor and verify it encodes last result's sort value + DBID
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, int64(2), cursor.LastID)
	assert.Equal(t, "Beta", cursor.SortValue)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_DirPaginationPureDirPage(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// maxResults=2 but 3 dirs are returned (limit maxResults+1=3), so more
	// directories remain and the page is directory-only.
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{
			{Name: "Alpha", FileCount: 1},
			{Name: "Beta", FileCount: 1},
			{Name: "Gamma", FileCount: 1},
		}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts("/roms/SNES/")).
		Return(10, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(5, nil)

	path := "/roms/SNES"
	maxResults := 2
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	// Only the directory page (2 dirs) is returned; files are not fetched yet.
	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	assert.Equal(t, "Alpha", browseResults.Entries[0].Name)
	assert.Equal(t, "directory", browseResults.Entries[1].Type)
	assert.Equal(t, "Beta", browseResults.Entries[1].Name)
	assert.Equal(t, 10, browseResults.TotalDirs)
	assert.Equal(t, 5, browseResults.TotalFiles)

	require.NotNil(t, browseResults.Pagination)
	assert.True(t, browseResults.Pagination.HasNextPage)
	require.NotNil(t, browseResults.Pagination.NextCursor)

	// The cursor resumes the directory stream after the last returned dir.
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, browsePhaseDirs, cursor.Phase)
	assert.Equal(t, "Beta", cursor.DirName)
	assert.Equal(t, 10, cursor.TotalDirs)
	assert.Equal(t, 5, cursor.TotalFiles)

	// Files are not queried while directories remain.
	mockMediaDB.AssertNotCalled(t, "BrowseFiles", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_DirPaginationCursorAdvance(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// A dirs-phase cursor positioned after "Beta" carrying the first-page counts.
	cursorStr, err := encodeDirCursor("Beta", 5, 10, nil)
	require.NoError(t, err)

	path := "/roms/SNES"
	maxResults := 2

	mockMediaDB := helpers.NewMockMediaDBI()
	// The next page is fetched with AfterName="Beta" and the overfetch limit
	// (maxResults+1) to detect whether more dirs remain.
	mockMediaDB.On("BrowseDirectories", mock.Anything,
		browseDirectoriesAfterOpts("/roms/SNES/", "Beta", maxResults+1)).
		Return([]database.BrowseDirectoryResult{
			{Name: "Delta", FileCount: 1},
			{Name: "Epsilon", FileCount: 1},
			{Name: "Zeta", FileCount: 1},
		}, nil)
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
		Cursor:     &cursorStr,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "Delta", browseResults.Entries[0].Name)
	assert.Equal(t, "Epsilon", browseResults.Entries[1].Name)
	// Counts are carried forward from the cursor, not recomputed.
	assert.Equal(t, 10, browseResults.TotalDirs)
	assert.Equal(t, 5, browseResults.TotalFiles)

	require.NotNil(t, browseResults.Pagination)
	assert.True(t, browseResults.Pagination.HasNextPage)
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, browsePhaseDirs, cursor.Phase)
	assert.Equal(t, "Epsilon", cursor.DirName)

	// Cursor pages do not rerun the count queries.
	mockMediaDB.AssertNotCalled(t, "BrowseDirCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_DirToFileTransition(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// Exactly maxResults dirs are returned (no extra row), so directories are
	// exhausted but fill the whole page, leaving no room for files this page.
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{
			{Name: "Alpha", FileCount: 1},
			{Name: "Beta", FileCount: 1},
		}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts("/roms/SNES/")).
		Return(2, nil).Maybe()
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(5, nil).Maybe()

	path := "/roms/SNES"
	maxResults := 2
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	require.Len(t, browseResults.Entries, 2)
	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	assert.Equal(t, "directory", browseResults.Entries[1].Type)
	assert.Equal(t, 2, browseResults.TotalDirs)
	assert.Equal(t, 5, browseResults.TotalFiles)

	// More files remain, so the next cursor switches to the files phase from
	// the beginning (no keyset).
	require.NotNil(t, browseResults.Pagination)
	assert.True(t, browseResults.Pagination.HasNextPage)
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, browsePhaseFiles, cursor.Phase)
	assert.Equal(t, int64(0), cursor.LastID)
	assert.Equal(t, 5, cursor.TotalFiles)
	assert.Equal(t, 2, cursor.TotalDirs)

	// Files are not fetched on the boundary page (the page is full of dirs).
	mockMediaDB.AssertNotCalled(t, "BrowseFiles", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_CursorRoundTrip(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// Encode a cursor as if page 1 ended at MediaID=5, SortValue="Mario"
	cursorStr, err := encodeBrowseCursor(5, "Mario")
	require.NoError(t, err)

	mockMediaDB := helpers.NewMockMediaDBI()
	// BrowseDirectories is skipped when a cursor is present (page 2+).
	// Verify the decoded cursor is passed through to BrowseFiles.
	mockMediaDB.On("BrowseFiles", mock.Anything,
		mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
			return opts.Cursor != nil &&
				opts.Cursor.LastID == 5 &&
				opts.Cursor.SortValue == "Mario" &&
				opts.PathPrefix == "/roms/SNES/"
		}),
	).Return([]database.SearchResultWithCursor{
		{SystemID: "snes", Name: "Zelda", Path: "/roms/SNES/Zelda.sfc", MediaID: 8},
	}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(10, nil)

	path := "/roms/SNES"
	maxResults := 5
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
		Cursor:     &cursorStr,
	})

	result, browseErr := HandleMediaBrowse(env)
	require.NoError(t, browseErr)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "Zelda", browseResults.Entries[0].Name)
	// Only 1 result returned (< maxResults), so no next page
	require.NotNil(t, browseResults.Pagination)
	assert.False(t, browseResults.Pagination.HasNextPage)

	mockMediaDB.AssertExpectations(t)
}

func TestDecodeBrowseCursor_RejectsInvalidPhase(t *testing.T) {
	t.Parallel()

	bogus, err := encodeCursorData(&browseCursorData{Phase: "bogus"})
	require.NoError(t, err)

	cursor, decErr := decodeBrowseCursor(bogus)
	require.Error(t, decErr)
	assert.Nil(t, cursor)
	var clientErr *models.ClientError
	require.ErrorAs(t, decErr, &clientErr, "expected a client error for an invalid phase")
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestDecodeBrowseCursor_AcceptsValidPhases(t *testing.T) {
	t.Parallel()

	for _, phase := range []string{"", browsePhaseDirs, browsePhaseFiles} {
		encoded, err := encodeCursorData(&browseCursorData{Phase: phase})
		require.NoError(t, err)

		cursor, decErr := decodeBrowseCursor(encoded)
		require.NoError(t, decErr)
		require.NotNil(t, cursor)
		assert.Equal(t, phase, cursor.Phase)
	}
}

func TestHandleMediaBrowse_CursorTotalFilesSkipsCountQuery(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	snesPath := filepath.Join(romsRoot, "SNES")
	snesAPIPath := filepath.ToSlash(snesPath)
	snesPrefix := snesAPIPath + "/"
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	cursorStr, err := encodeBrowseCursor(5, "Mario", 10)
	require.NoError(t, err)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything,
		mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
			return opts.Cursor != nil && opts.Cursor.TotalFiles == 10 && opts.PathPrefix == snesPrefix
		}),
	).Return([]database.SearchResultWithCursor{
		{SystemID: "snes", Name: "Zelda", Path: filepath.ToSlash(filepath.Join(snesPath, "Zelda.sfc")), MediaID: 8},
	}, nil)

	maxResults := 5
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &snesAPIPath,
		MaxResults: &maxResults,
		Cursor:     &cursorStr,
	})

	result, browseErr := HandleMediaBrowse(env)
	require.NoError(t, browseErr)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 10, browseResults.TotalFiles)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_VirtualCursorTotalFilesSkipsCountQuery(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{browseTestAbsPath("roms")})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}}})

	cursorStr, err := encodeBrowseCursor(5, "Mario", 10)
	require.NoError(t, err)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything,
		mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
			return opts.Cursor != nil && opts.Cursor.TotalFiles == 10 && opts.PathPrefix == "steam://"
		}),
	).Return([]database.SearchResultWithCursor{
		{SystemID: "pc", Name: "Portal", Path: "steam://620", MediaID: 8},
	}, nil)

	path := "steam://"
	maxResults := 5
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
		Cursor:     &cursorStr,
	})

	result, browseErr := HandleMediaBrowse(env)
	require.NoError(t, browseErr)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 10, browseResults.TotalFiles)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_FilenameSortCursor(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts("/roms/SNES/")).
		Return(0, nil).Maybe()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{SystemID: "snes", Name: "Alpha", Path: "/roms/SNES/alpha.sfc", MediaID: 1, SortValue: "alpha.sfc"},
			{SystemID: "snes", Name: "Beta", Path: "/roms/SNES/beta.sfc", MediaID: 2, SortValue: "beta.sfc"},
			{SystemID: "snes", Name: "Gamma", Path: "/roms/SNES/gamma.sfc", MediaID: 3, SortValue: "gamma.sfc"},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(5, nil).Maybe()

	path := "/roms/SNES"
	maxResults := 2
	sort := "filename-asc"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
		Sort:       &sort,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	require.Len(t, browseResults.Entries, 2)
	require.NotNil(t, browseResults.Pagination)
	require.NotNil(t, browseResults.Pagination.NextCursor)

	// Filename sort cursor carries the row's filename keyset, not its Name
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, int64(2), cursor.LastID)
	assert.Equal(t, "beta.sfc", cursor.SortValue)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_NameDescSort(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts("/roms/SNES/")).
		Return(0, nil).Maybe()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{SystemID: "snes", Name: "Zelda", Path: "/roms/SNES/Zelda.sfc", MediaID: 3, SortValue: "Zelda"},
			{SystemID: "snes", Name: "Mario", Path: "/roms/SNES/Mario.sfc", MediaID: 2, SortValue: "Mario"},
			{SystemID: "snes", Name: "Alpha", Path: "/roms/SNES/Alpha.sfc", MediaID: 1, SortValue: "Alpha"},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", nil)).
		Return(5, nil).Maybe()

	path := "/roms/SNES"
	maxResults := 2
	sort := "name-desc"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		MaxResults: &maxResults,
		Sort:       &sort,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	require.Len(t, browseResults.Entries, 2)
	require.NotNil(t, browseResults.Pagination)
	require.NotNil(t, browseResults.Pagination.NextCursor)

	// Name-desc sort cursor should encode the title sort value (not Path)
	cursor, decErr := decodeBrowseCursor(*browseResults.Pagination.NextCursor)
	require.NoError(t, decErr)
	require.NotNil(t, cursor)
	assert.Equal(t, int64(2), cursor.LastID)
	assert.Equal(t, "Mario", cursor.SortValue)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_VirtualScheme(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{
				SystemID: "pc", Name: "Team Fortress 2",
				Path: "steam://440/Team%20Fortress%202", MediaID: 10,
			},
		}, nil)

	path := "steam://"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, "steam://", browseResults.Path)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, 1, browseResults.TotalFiles)
	assert.Equal(t, "media", browseResults.Entries[0].Type)
	assert.Equal(t, "Team Fortress 2", browseResults.Entries[0].Name)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_VirtualFiltersFilesByTags(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{browseTestAbsPath("roms")})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Steam", SystemID: "Windows", Schemes: []string{"steam"}},
		})

	tagMatcher := func(tags []zapscript.TagFilter) bool {
		return len(tags) == 1 &&
			tags[0].Type == "user" &&
			tags[0].Value == "favorite" &&
			tags[0].Operator == zapscript.TagOperatorAND
	}
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything,
		mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
			return opts.PathPrefix == "steam://" && tagMatcher(opts.Tags)
		})).Return([]database.SearchResultWithCursor{{
		SystemID: "Windows",
		Name:     "Favorite Game",
		Path:     "steam://440/favorite-game",
		MediaID:  10,
	}}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything,
		mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
			return opts.PathPrefix == "steam://" && tagMatcher(opts.Tags)
		})).Return(1, nil).Maybe()

	path := "steam://"
	tags := []string{"user:favorite"}
	result, err := HandleMediaBrowse(newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
		Tags: &tags,
	}))
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 1, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "Favorite Game", browseResults.Entries[0].Name)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_VirtualFiltersBySystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{browseTestAbsPath("roms")})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Steam", SystemID: "Windows", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything, browseFilesSystemOpts("steam://", "Windows")).
		Return([]database.SearchResultWithCursor{
			{
				SystemID: "Windows", Name: "Team Fortress 2",
				Path: "steam://440/Team%20Fortress%202", MediaID: 10,
			},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts("steam://", "Windows")).
		Return(1, nil).Maybe()

	path := "steam://"
	systems := []string{"Windows"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:    &path,
		Systems: &systems,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, "steam://", browseResults.Path)
	assert.Equal(t, 1, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "media", browseResults.Entries[0].Type)
	require.NotNil(t, browseResults.Entries[0].SystemID)
	assert.Equal(t, "Windows", *browseResults.Entries[0].SystemID)

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_PathTraversalRejected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		errMatch string
	}{
		{
			name:     "outside root",
			path:     "/etc/passwd",
			errMatch: "not within an allowed root directory",
		},
		{
			name:     "dotdot traversal",
			path:     "/roms/../etc/passwd",
			errMatch: "contains disallowed components",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
			mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
				Return([]string{"/roms"})
			mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
				Return([]platforms.Launcher{})

			mockMediaDB := helpers.NewMockMediaDBI()

			path := tt.path
			env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
				Path: &path,
			})

			_, err := HandleMediaBrowse(env)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMatch)

			var clientErr *models.ClientError
			require.ErrorAs(t, err, &clientErr)
		})
	}
}

func TestHandleMediaBrowse_UnknownVirtualScheme(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()

	path := "evil://"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown virtual scheme")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleMediaBrowse_VirtualGrouping(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{
				ID: "KodiMovie", SystemID: "movie",
				Schemes: []string{"kodi-movie"}, Groups: []string{"Kodi"},
			},
			{
				ID: "KodiEpisode", SystemID: "tv.episode",
				Schemes: []string{"kodi-episode"},
				Groups:  []string{"Kodi", "KodiTV"},
			},
			{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseRootCounts", mock.Anything, []string{}).
		Return(map[string]*int{}, nil)
	mockMediaDB.On("BrowseVirtualSchemes", mock.Anything, database.BrowseVirtualSchemesOptions{ExcludeHidden: true}).
		Return([]database.BrowseVirtualScheme{
			{Scheme: "kodi-episode://", FileCount: 200},
			{Scheme: "kodi-movie://", FileCount: 80},
			{Scheme: "steam://", FileCount: 150},
		}, nil)

	env := newBrowseEnv(t, mockMediaDB, mockPlatform, nil)
	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 3)

	for _, entry := range browseResults.Entries {
		if entry.Path == "kodi-movie://" || entry.Path == "kodi-episode://" {
			require.NotNil(t, entry.Group)
			assert.Equal(t, "Kodi", *entry.Group)
		}
		if entry.Path == "steam://" {
			require.NotNil(t, entry.Group)
			assert.Equal(t, "Steam", *entry.Group)
		}
	}

	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_WithLetterFilter(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	letterM := "M"
	mockMediaDB := helpers.NewMockMediaDBI()
	// A letter filter browses files only — the directory phase is skipped,
	// so BrowseDirectories/BrowseDirCount are never called.
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{
				SystemID: "snes", Name: "Mega Man X",
				Path: "/roms/SNES/Mega Man X.sfc", MediaID: 5,
			},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", &letterM)).
		Return(15, nil).Maybe()

	path := "/roms/SNES"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:   &path,
		Letter: &letterM,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	// The page holds every match, so it is the count: no count query runs.
	assert.Equal(t, 1, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "Mega Man X", browseResults.Entries[0].Name)
	mockMediaDB.AssertNotCalled(t, "BrowseFileCount", mock.Anything, mock.Anything)
}

// A first page that is full has more to page through: only then does the
// count query run, and its total is the one reported.
func TestHandleMediaBrowse_FullFirstPageCountsTheRest(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	letterM := "M"
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{
			{SystemID: "snes", Name: "Mega Man X", Path: "/roms/SNES/Mega Man X.sfc", MediaID: 5},
			{SystemID: "snes", Name: "Metroid", Path: "/roms/SNES/Metroid.sfc", MediaID: 6},
		}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountOpts("/roms/SNES/", &letterM)).
		Return(15, nil).Once()

	path := "/roms/SNES"
	one := 1
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path:       &path,
		Letter:     &letterM,
		MaxResults: &one,
	})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, 15, browseResults.TotalFiles)
	require.Len(t, browseResults.Entries, 1)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaBrowse_RootError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseRootCounts", mock.Anything, mock.Anything).
		Return(map[string]*int(nil), errors.New("db connection lost"))

	env := newBrowseEnv(t, mockMediaDB, mockPlatform, nil)
	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "root counts")
}

func TestHandleMediaBrowse_FilesystemError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts("/roms/SNES/")).
		Return([]database.BrowseDirectoryResult(nil), errors.New("disk io error"))

	path := "/roms/SNES"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "browsing directories")
}

func TestHandleMediaBrowse_VirtualError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{
			{ID: "Steam", SystemID: "pc", Schemes: []string{"steam"}},
		})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor(nil), errors.New("query timeout"))

	path := "steam://"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{
		Path: &path,
	})

	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "browsing virtual media")
}

func TestSchemeDisplayName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		scheme   string
		expected string
	}{
		{"steam://", "Steam"},
		{"kodi-movie://", "Kodi Movie"},
		{"kodi-episode://", "Kodi Episode"},
		{"gog://", "Gog"},
	}

	for _, tt := range tests {
		t.Run(tt.scheme, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, schemeDisplayName(tt.scheme))
		})
	}
}

// TestHandleMediaBrowseCancelledIsQuiet verifies that a browse request cancelled
// by the client is returned as a QuietClientError (logged at Debug, kept out of
// Sentry) rather than a plain error (logged at Error).
func TestHandleMediaBrowseCancelledIsQuiet(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
		Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{})

	// A DB query that fails because the request context was cancelled mid-browse
	// (client navigated away) is the real-world source of these events.
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseRootCounts", mock.Anything, mock.Anything).
		Return(map[string]*int(nil), context.Canceled)

	env := newBrowseEnv(t, mockMediaDB, mockPlatform, nil)

	result, err := HandleMediaBrowse(env)
	assert.Nil(t, result)
	require.Error(t, err)

	// Cancellation is returned as a QuietClientError (logged at Debug, out of
	// Sentry) and still unwraps to context.Canceled for the JSON-RPC response.
	var quietErr *models.QuietClientError
	require.ErrorAs(t, err, &quietErr)
	assert.Equal(t, models.ErrorCategoryCancelled, quietErr.Category)
	assert.ErrorIs(t, err, context.Canceled)
}

// aliasFor builds a resolved alias for a directory holding one media file.
func aliasFor(dirPath string, system database.System, mediaDBID int64, name string,
) []database.SingletonContainerAlias {
	return []database.SingletonContainerAlias{{
		ChildDir: dirPath + "/",
		Row: database.MediaFullRow{
			Media: database.Media{
				DBID:      mediaDBID,
				Path:      filepath.ToSlash(filepath.Join(dirPath, name+".cue")),
				ParentDir: dirPath + "/",
			},
			Title:  database.MediaTitle{DBID: mediaDBID + 100, Name: name},
			System: system,
		},
		Tags:          []database.TagInfo{},
		ZapScriptTags: []database.TagInfo{},
	}}
}

// TestBuildBrowseResponse_SingletonAnnotation_MixedDirDoesNotBlockSiblings is
// the bug measured on the test device: a page of 14 PSX disc folders promoted
// nothing because one folder also held a Genesis file. A directory that cannot
// be resolved must be skipped on its own, not decide the page.
func TestBuildBrowseResponse_SingletonAnnotation_MixedDirDoesNotBlockSiblings(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 2, SystemID: "PSX"}
	path := filepath.ToSlash(filepath.Join("games", "ZapDisc"))
	discPath := filepath.ToSlash(filepath.Join(path, "B_004"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: discPath + "/", FileCount: 4}}).
		Return(aliasFor(discPath, psxSystem, 20, "B_004"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "B_004", FileCount: 4, SystemIDs: []string{"PSX"}},
			{Name: "B_MULTI", FileCount: 5, SystemIDs: []string{"Genesis", "PSX"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false, nil)
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)

	byName := map[string]models.BrowseEntry{}
	for _, entry := range browseResults.Entries {
		byName[entry.Name] = entry
	}
	promoted, ok := byName["B_004"]
	require.True(t, ok)
	assert.Equal(t, int64(20), promoted.MediaID)
	require.NotNil(t, promoted.ZapScript)

	mixed, ok := byName["B_MULTI"]
	require.True(t, ok)
	assert.Zero(t, mixed.MediaID)
	assert.Nil(t, mixed.ZapScript)
	mockMediaDB.AssertExpectations(t)
}

// TestBuildBrowseResponse_SingletonAnnotation_ResolvesEachRequestedSystem pins
// behaviour nothing covered before: a filter naming two systems resolved
// nothing at all, because the page elected a single system or gave up.
func TestBuildBrowseResponse_SingletonAnnotation_ResolvesEachRequestedSystem(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 2, SystemID: "PSX"}
	genesisSystem := database.System{DBID: 3, SystemID: "Genesis"}
	path := filepath.ToSlash(filepath.Join("games", "shared"))
	psxPath := filepath.ToSlash(filepath.Join(path, "PsxGame"))
	genesisPath := filepath.ToSlash(filepath.Join(path, "GenGame"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("FindSystemBySystemID", "Genesis").Return(genesisSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: psxPath + "/", FileCount: 4}}).
		Return(aliasFor(psxPath, psxSystem, 20, "PsxGame"), nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, genesisSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: genesisPath + "/", FileCount: 1}}).
		Return(aliasFor(genesisPath, genesisSystem, 21, "GenGame"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "PsxGame", FileCount: 4, SystemIDs: []string{"PSX"}},
			{Name: "GenGame", FileCount: 1, SystemIDs: []string{"Genesis"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false,
		[]systemdefs.System{{ID: "PSX"}, {ID: "Genesis"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 2)
	for _, entry := range browseResults.Entries {
		assert.NotZero(t, entry.MediaID, entry.Name)
		require.NotNil(t, entry.ZapScript, entry.Name)
	}
	mockMediaDB.AssertExpectations(t)
}

// TestBuildBrowseResponse_SingletonAnnotation_OneSystemErrorKeepsOthers: a
// resolver failure used to blank the whole page. It now costs only its own
// system's directories.
func TestBuildBrowseResponse_SingletonAnnotation_OneSystemErrorKeepsOthers(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 2, SystemID: "PSX"}
	genesisSystem := database.System{DBID: 3, SystemID: "Genesis"}
	path := filepath.ToSlash(filepath.Join("games", "shared"))
	genesisPath := filepath.ToSlash(filepath.Join(path, "GenGame"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("FindSystemBySystemID", "Genesis").Return(genesisSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID, mock.Anything).
		Return([]database.SingletonContainerAlias(nil), errors.New("database is busy")).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, genesisSystem.DBID, mock.Anything).
		Return(aliasFor(genesisPath, genesisSystem, 21, "GenGame"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "PsxGame", FileCount: 4, SystemIDs: []string{"PSX"}},
			{Name: "GenGame", FileCount: 1, SystemIDs: []string{"Genesis"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false,
		[]systemdefs.System{{ID: "PSX"}, {ID: "Genesis"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	byName := map[string]models.BrowseEntry{}
	for _, entry := range browseResults.Entries {
		byName[entry.Name] = entry
	}
	assert.Zero(t, byName["PsxGame"].MediaID)
	assert.NotZero(t, byName["GenGame"].MediaID)
	mockMediaDB.AssertExpectations(t)
}

// TestBuildBrowseResponse_SingletonAnnotation_UnattributedDirsUseRequestedSystem
// covers the media fallback query, which reports no systems per directory at
// all. A single-system request is the only thing that can attribute those.
func TestBuildBrowseResponse_SingletonAnnotation_UnattributedDirsUseRequestedSystem(t *testing.T) {
	t.Parallel()

	nesSystem := database.System{DBID: 1, SystemID: "NES"}
	path := filepath.ToSlash(filepath.Join("roms", "NES"))
	dirPath := filepath.ToSlash(filepath.Join(path, "Game"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(nesSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, nesSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: dirPath + "/", FileCount: 1}}).
		Return(aliasFor(dirPath, nesSystem, 22, "Game"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Game", FileCount: 1}},
		nil, defaultMaxResults, 0, 0, nil, false, []systemdefs.System{{ID: "NES"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, int64(22), browseResults.Entries[0].MediaID)
	mockMediaDB.AssertExpectations(t)
}

// TestBuildBrowseResponse_SingletonAnnotation_SystemLookupErrorKeepsOthers
// covers the other per-system failure: the system row itself cannot be read.
// It must cost that system's directories only, not the page.
func TestBuildBrowseResponse_SingletonAnnotation_SystemLookupErrorKeepsOthers(t *testing.T) {
	t.Parallel()

	genesisSystem := database.System{DBID: 3, SystemID: "Genesis"}
	path := filepath.ToSlash(filepath.Join("games", "shared"))
	genesisPath := filepath.ToSlash(filepath.Join(path, "GenGame"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").
		Return(database.System{}, errors.New("system row unreadable")).Once()
	mockMediaDB.On("FindSystemBySystemID", "Genesis").Return(genesisSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, genesisSystem.DBID, mock.Anything).
		Return(aliasFor(genesisPath, genesisSystem, 21, "GenGame"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "PsxGame", FileCount: 4, SystemIDs: []string{"PSX"}},
			{Name: "GenGame", FileCount: 1, SystemIDs: []string{"Genesis"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false,
		[]systemdefs.System{{ID: "PSX"}, {ID: "Genesis"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	byName := map[string]models.BrowseEntry{}
	for _, entry := range browseResults.Entries {
		byName[entry.Name] = entry
	}
	assert.Zero(t, byName["PsxGame"].MediaID)
	assert.NotZero(t, byName["GenGame"].MediaID)
	mockMediaDB.AssertExpectations(t)
	// The system that failed lookup must never reach the resolver.
	mockMediaDB.AssertNotCalled(t, "ResolveSingletonContainerAliases",
		mock.Anything, int64(0), mock.Anything)
}

// TestBuildBrowseResponse_SingletonAnnotation_EmptyDirsAreNotCandidates: a
// directory with no media has nothing to collapse to, and the resolver keys its
// nested-media test on a non-zero count.
func TestBuildBrowseResponse_SingletonAnnotation_EmptyDirsAreNotCandidates(t *testing.T) {
	t.Parallel()

	path := filepath.ToSlash(filepath.Join("games", "ZapDisc"))
	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{{Name: "Empty", FileCount: 0, SystemIDs: []string{"PSX"}}},
		nil, defaultMaxResults, 0, 0, nil, false, []systemdefs.System{{ID: "PSX"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Zero(t, browseResults.Entries[0].MediaID)
	mockMediaDB.AssertNotCalled(t, "FindSystemBySystemID", mock.Anything)
	mockMediaDB.AssertNotCalled(t, "ResolveSingletonContainerAliases",
		mock.Anything, mock.Anything, mock.Anything)
}

// TestBuildBrowseResponse_SingletonAnnotation_UnrequestedSystemIsSkipped: a
// filtered browse must never resolve a system the client did not ask for. The
// directory queries already narrow SystemIDs, so this guards the grouping
// itself rather than the query.
func TestBuildBrowseResponse_SingletonAnnotation_UnrequestedSystemIsSkipped(t *testing.T) {
	t.Parallel()

	psxSystem := database.System{DBID: 2, SystemID: "PSX"}
	path := filepath.ToSlash(filepath.Join("games", "shared"))
	psxPath := filepath.ToSlash(filepath.Join(path, "PsxGame"))

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PSX").Return(psxSystem, nil).Once()
	mockMediaDB.On("ResolveSingletonContainerAliases", mock.Anything, psxSystem.DBID,
		[]database.SingletonAliasCandidate{{ChildDir: psxPath + "/", FileCount: 4}}).
		Return(aliasFor(psxPath, psxSystem, 20, "PsxGame"), nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Platform: mockPlatform,
	}
	result, err := buildBrowseResponse(env, path,
		[]database.BrowseDirectoryResult{
			{Name: "PsxGame", FileCount: 4, SystemIDs: []string{"PSX"}},
			{Name: "SnesGame", FileCount: 1, SystemIDs: []string{"SNES"}},
		},
		nil, defaultMaxResults, 0, 0, nil, false, []systemdefs.System{{ID: "PSX"}})
	require.NoError(t, err)
	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)

	byName := map[string]models.BrowseEntry{}
	for _, entry := range browseResults.Entries {
		byName[entry.Name] = entry
	}
	assert.NotZero(t, byName["PsxGame"].MediaID)
	assert.Zero(t, byName["SnesGame"].MediaID)
	mockMediaDB.AssertExpectations(t)
	mockMediaDB.AssertNotCalled(t, "FindSystemBySystemID", "SNES")
}

func TestBrowseDirRelativePath(t *testing.T) {
	t.Parallel()

	root1 := browseTestAbsPath("root1")
	root2 := browseTestAbsPath("root2")
	outside := browseTestAbsPath("outside", "MegaDrive")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root1, root2})
	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice([]platforms.Launcher{
		{ID: "snes", SystemID: "SNES", Folders: []string{"SNES"}},
		{ID: "genesis", SystemID: "Genesis", Folders: []string{outside}},
	})
	env := &requests.RequestEnv{
		Platform:      mockPlatform,
		Config:        &config.Instance{},
		LauncherCache: launcherCache,
	}
	snes := []systemdefs.System{{ID: "SNES"}}

	tests := []struct {
		wantRel      *string
		name         string
		dirPath      string
		dirSystemIDs []string
		systems      []systemdefs.System
	}{
		{
			name:         "folder below the launcher folder",
			dirPath:      filepath.Join(root2, "SNES", "USA", "RPG"),
			dirSystemIDs: []string{"SNES"},
			wantRel:      stringPtr("SNES/USA/RPG"),
		},
		{
			name:         "the launcher folder itself",
			dirPath:      filepath.Join(root1, "SNES"),
			dirSystemIDs: []string{"SNES"},
			wantRel:      stringPtr("SNES"),
		},
		{
			name:         "an absolute launcher folder itself",
			dirPath:      outside,
			dirSystemIDs: []string{"Genesis"},
			wantRel:      stringPtr("Genesis"),
		},
		{
			name:    "system taken from a single-system request",
			dirPath: filepath.Join(root1, "SNES", "USA"),
			systems: snes,
			wantRel: stringPtr("SNES/USA"),
		},
		{
			name:         "folder shared by two systems",
			dirPath:      filepath.Join(root1, "SNES", "USA"),
			dirSystemIDs: []string{"SNES", "Genesis"},
			systems:      snes,
		},
		{
			name:    "no system to attribute",
			dirPath: filepath.Join(root1, "SNES", "USA"),
		},
		{
			name:         "outside the system's launcher folders",
			dirPath:      filepath.Join(root1, "shared", "USA"),
			dirSystemIDs: []string{"SNES"},
		},
		{
			name:         "virtual path",
			dirPath:      "steam://",
			dirSystemIDs: []string{"SNES"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := browseDirRelativePath(env, tt.dirPath, tt.dirSystemIDs, tt.systems)
			if tt.wantRel == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, *tt.wantRel, *got)
		})
	}
}

func TestHandleMediaBrowse_DirectoryEntriesCarryRelativePath(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	snesPath := filepath.Join(romsRoot, "SNES")
	snesPrefix := filepath.ToSlash(snesPath) + "/"
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}}})
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesSystemOpts(snesPrefix, "SNES")).
		Return([]database.BrowseDirectoryResult{
			{Name: "USA", FileCount: 3, SystemIDs: []string{"SNES"}},
		}, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(snesPrefix, "SNES")).Return(1, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, browseFilesSystemOpts(snesPrefix, "SNES")).
		Return([]database.SearchResultWithCursor{}, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(snesPrefix, "SNES")).Return(0, nil)
	stubNoSingletonAliases(mockMediaDB, "SNES")

	path := filepath.ToSlash(snesPath)
	systems := []string{"SNES"}
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path, Systems: &systems})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	require.Len(t, browseResults.Entries, 1)
	assert.Equal(t, "directory", browseResults.Entries[0].Type)
	require.NotNil(t, browseResults.Entries[0].RelPath)
	assert.Equal(t, "SNES/USA", *browseResults.Entries[0].RelPath)
	// The browsed folder reports its own relative path too: here it is
	// the system's launcher folder.
	require.NotNil(t, browseResults.RelPath)
	assert.Equal(t, "SNES", *browseResults.RelPath)
}

func TestHandleMediaBrowse_RelativePathResolvesToFirstRootWithContent(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	root1 := browseTestAbsPath("root1")
	root2 := browseTestAbsPath("root2")
	emptyPrefix := filepath.ToSlash(filepath.Join(root1, "SNES", "USA")) + "/"
	foundPath := filepath.ToSlash(filepath.Join(root2, "SNES", "USA"))
	foundPrefix := foundPath + "/"
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root1, root2})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}}})
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(emptyPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(emptyPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(foundPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(foundPrefix, "SNES")).Return(1, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts(foundPrefix)).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		return opts.PathPrefix == foundPrefix && len(opts.Systems) == 0
	})).Return(1, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts(foundPrefix)).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.PathPrefix == foundPrefix && len(opts.Systems) == 0
	})).Return([]database.SearchResultWithCursor{
		{SystemID: "SNES", Name: "Chrono Trigger", Path: foundPath + "/Chrono Trigger.sfc", MediaID: 7},
	}, nil)

	// No systems filter: the path's own system narrows the probe, and the
	// listing itself stays unfiltered, as it would for the absolute path.
	path := "SNES/USA"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, foundPath, browseResults.Path)
	assert.Nil(t, browseResults.RelPath, "no single system was requested to attribute the folder to")
	require.Len(t, browseResults.Entries, 1)
	require.NotNil(t, browseResults.Entries[0].RelPath)
	assert.Equal(t, "SNES/USA/Chrono Trigger.sfc", *browseResults.Entries[0].RelPath)
}

func TestHandleMediaBrowse_RelativePathNotFound(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}}})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirCount", mock.Anything, mock.Anything).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.Anything).Return(0, nil)
	mockSystemRootCandidatesNotReady(mockMediaDB)

	path := "SNES/Gone"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path})

	_, err := HandleMediaBrowse(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "relative path not found: SNES/Gone")
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryNotFound, clientErr.Category)
	mockMediaDB.AssertNotCalled(t, "BrowseDirectories", mock.Anything, mock.Anything)
}

func TestHandleMediaBrowse_RelativePathShapeIsStrict(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		errMatch string
	}{
		{
			name:     "first segment is not a system",
			path:     "notasystem/USA",
			errMatch: "not within an allowed root directory",
		},
		{
			name:     "traversal out of the launcher folder",
			path:     "SNES/../../etc",
			errMatch: "contains disallowed components",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
			mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).
				Return([]string{browseTestAbsPath("roms")})
			mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
				Return([]platforms.Launcher{{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}}})

			mockMediaDB := helpers.NewMockMediaDBI()
			path := tt.path
			env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path})

			_, err := HandleMediaBrowse(env)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMatch)
			mockMediaDB.AssertNotCalled(t, "BrowseDirCount", mock.Anything, mock.Anything)
		})
	}
}

// A scan matches a launcher folder to a directory whatever its case and
// indexes the directory's own spelling, so the relative path a browse reports
// has to resolve to that directory, not to the launcher's spelling of it.
func TestHandleMediaBrowse_RelativePathFollowsIndexedFolderCase(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	romsRoot := browseTestAbsPath("roms")
	literalPrefix := filepath.ToSlash(filepath.Join(romsRoot, "snes", "USA")) + "/"
	foundPath := filepath.ToSlash(filepath.Join(romsRoot, "SNES", "USA"))
	foundPrefix := foundPath + "/"
	mockPlatform.On("SupportedReaders", mock.Anything).Return(nil)
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{romsRoot})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return([]platforms.Launcher{{ID: "SNES", SystemID: "SNES", Folders: []string{"snes"}}})
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(literalPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(literalPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseSystemRootCandidates", mock.Anything, mock.Anything).
		Return(database.BrowseSystemRootCandidates{
			Children: map[string][]string{romsRoot: {"SNES", "Other"}},
			HasMedia: map[string]bool{romsRoot: true},
		}, true, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountSystemOpts(foundPrefix, "SNES")).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, browseFileCountSystemOpts(foundPrefix, "SNES")).Return(1, nil)
	mockMediaDB.On("BrowseDirCount", mock.Anything, browseDirCountOpts(foundPrefix)).Return(0, nil)
	mockMediaDB.On("BrowseFileCount", mock.Anything, mock.MatchedBy(func(opts database.BrowseFileCountOptions) bool {
		return opts.PathPrefix == foundPrefix && len(opts.Systems) == 0
	})).Return(1, nil)
	mockMediaDB.On("BrowseDirectories", mock.Anything, browseDirectoriesOpts(foundPrefix)).
		Return([]database.BrowseDirectoryResult{}, nil)
	mockMediaDB.On("BrowseFiles", mock.Anything, mock.MatchedBy(func(opts *database.BrowseFilesOptions) bool {
		return opts.PathPrefix == foundPrefix
	})).Return([]database.SearchResultWithCursor{
		{SystemID: "SNES", Name: "Chrono Trigger", Path: foundPath + "/Chrono Trigger.sfc", MediaID: 7},
	}, nil)

	path := "SNES/USA"
	env := newBrowseEnv(t, mockMediaDB, mockPlatform, models.BrowseParams{Path: &path})

	result, err := HandleMediaBrowse(env)
	require.NoError(t, err)

	browseResults, ok := result.(models.BrowseResults)
	require.True(t, ok)
	assert.Equal(t, foundPath, browseResults.Path)
}

func TestDecodeBrowseCursor_RejectsMalformedCursor(t *testing.T) {
	t.Parallel()

	for _, cursor := range []string{"not base64!", "bm90IGpzb24="} {
		decoded, err := decodeBrowseCursor(cursor)
		assert.Nil(t, decoded)
		assertClientErrCategory(t, err, models.ErrorCategoryInvalidParams)
	}
}

func TestBrowseSourcePath_RejectsUnsupportedPlatformAndBadPath(t *testing.T) {
	t.Parallel()

	env := &requests.RequestEnv{Context: context.Background(), Platform: mocks.NewMockPlatform()}
	browse := func(path string) error {
		_, err := browseSourcePath(env, path, nil, 10, nil, "", nil, nil, nil)
		return err
	}

	assertClientErrCategory(t, browse(platforms.SourceScheme+"://"), models.ErrorCategoryUnsupported)
	assertClientErrCategory(t, browse(platforms.SourceScheme+"://root/a?b"), models.ErrorCategoryInvalidParams)
	assertClientErrCategory(t, browse(platforms.SourceScheme+"://root"), models.ErrorCategoryUnsupported)
}

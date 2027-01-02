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
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// recursiveFiles are the files of newRecursiveFixture, by root.
var recursiveFiles = [][]string{
	{
		"USA/Action/Halo (USA).chd",
		"USA/Action/Duke 10 (USA).chd",
		"USA/Action/Duke 2 (USA).chd",
		"USA/Racing/007 Racing (USA).chd",
		"Europe/Halo (Europe).chd",
		"Europe/Wario (Europe).chd",
		"Sets/Saga/Saga (USA) (Disc 1).chd",
		"Sets/Saga/Saga (USA) (Disc 2).chd",
		"Zed (USA).chd",
	},
	{"Import/Alundra (Japan).chd", "beta (USA).chd"},
}

// newRecursiveFixture indexes a PSX library sorted into nested folders over
// two roots: regional versions of one game in different folders, a folder of
// two discs, and loose files at the top.
func newRecursiveFixture(t *testing.T) *dirIndexFixture {
	t.Helper()
	return newDirIndexFixture(t, [][]string{nil, nil}, recursiveFiles)
}

// rescanWithout indexes the library again as if the files of the games named
// were deleted.
func rescanWithout(t *testing.T, f *dirIndexFixture, gone ...string) {
	t.Helper()
	var paths []string
	for i, files := range recursiveFiles {
		for _, file := range files {
			name, _, _ := strings.Cut(filepath.Base(file), " (")
			if !slices.Contains(gone, name) {
				paths = append(paths, filepath.Join(f.roots[i], "PSX", file))
			}
		}
	}
	scantest.IndexMediaPaths(t, f.env.Database.MediaDB, "PSX", paths...)
	require.NoError(t, f.env.Database.MediaDB.PopulateBrowseCache(context.Background()))
}

func recursiveRoot(extra map[string]any) map[string]any {
	return mergeParams(map[string]any{
		"systems": []string{"PSX"}, "rootView": browseRootViewContents, "recursive": true,
	}, extra)
}

func entryNames(entries []models.BrowseEntry) []string {
	names := make([]string, len(entries))
	for i := range entries {
		names[i] = entries[i].Name
	}
	return names
}

func tagByPath(t *testing.T, f *dirIndexFixture, path string, tags ...string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"system": "PSX", "path": filepath.ToSlash(path), "add": tags})
	require.NoError(t, err)
	_, err = HandleMediaTagsUpdate(withParams(&f.env, string(raw)))
	require.NoError(t, err)
}

func TestBrowseRecursive_ListsEveryGameBelowTheScopeOnce(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)

	got := f.browse(t, recursiveRoot(nil), nil)
	assert.Equal(t, []string{
		"007 Racing", "Alundra", "beta", "Duke 2", "Duke 10", "Halo", "Saga", "Wario", "Zed",
	}, entryNames(got.Entries))
	assert.Equal(t, 9, got.TotalFiles)
	assert.Zero(t, got.TotalDirs)
	assert.Empty(t, got.Path)
	require.NotNil(t, got.Pagination)
	assert.False(t, got.Pagination.HasNextPage)
	for i := range got.Entries {
		assert.Equal(t, "media", got.Entries[i].Type)
		assert.NotEmpty(t, got.Entries[i].ZapScript)
		assert.Equal(t, got.Entries[i].Name == "Saga", got.Entries[i].MultiDisc, got.Entries[i].Name)
	}

	folder := filepath.Join(f.roots[0], "PSX", "USA")
	below := f.browse(t, map[string]any{"path": folder, "systems": []string{"PSX"}, "recursive": true}, nil)
	assert.Equal(t, filepath.ToSlash(folder), below.Path)
	assert.Equal(t, []string{"007 Racing", "Duke 2", "Duke 10", "Halo"}, entryNames(below.Entries))

	relative := f.browse(t, map[string]any{"path": "PSX/Europe", "systems": []string{"PSX"}, "recursive": true}, nil)
	assert.Equal(t, []string{"Halo", "Wario"}, entryNames(relative.Entries))
	assert.Equal(t, filepath.ToSlash(filepath.Join(f.roots[0], "PSX", "Europe")), relative.Path)
}

// The version a title shows is one that matches, not the one it would show
// unfiltered.
func TestBrowseRecursive_ShowsAMatchingVersion(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)

	got := f.browse(t, recursiveRoot(map[string]any{"tags": []string{"region:eu"}}), nil)
	require.Equal(t, []string{"Halo", "Wario"}, entryNames(got.Entries))
	assert.Equal(t, "Halo (Europe).chd", filepath.Base(got.Entries[0].Path))
	assert.Equal(t, 2, got.TotalFiles)

	got = f.browse(t, recursiveRoot(map[string]any{"tags": []string{"~region:eu", "~region:jp"}}), nil)
	assert.Equal(t, []string{"Alundra", "Halo", "Wario"}, entryNames(got.Entries))

	got = f.browse(t, recursiveRoot(map[string]any{"tags": []string{"-region:us"}}), nil)
	assert.Equal(t, []string{"Alundra", "Halo", "Wario"}, entryNames(got.Entries))

	empty := f.browse(t, recursiveRoot(map[string]any{"tags": []string{"region:us", "region:jp"}}), nil)
	assert.NotNil(t, empty.Entries)
	assert.Empty(t, empty.Entries)
	require.NotNil(t, empty.Pagination)
	assert.Equal(t, 0, *empty.Pagination.Offset)
}

func TestBrowseRecursive_CombinesADeckTagWithOtherTags(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	for _, file := range []string{"Zed (USA).chd", "Europe/Wario (Europe).chd", "USA/Action/Duke 2 (USA).chd"} {
		tagByPath(t, f, filepath.Join(f.roots[0], "PSX", file), "user:favorite")
	}

	got := f.browse(t, recursiveRoot(map[string]any{"tags": []string{"user:favorite", "region:us"}}), nil)
	assert.Equal(t, []string{"Duke 2", "Zed"}, entryNames(got.Entries))

	// A tag edit is seen by the next request.
	tagByPath(t, f, filepath.Join(f.roots[1], "PSX", "beta (USA).chd"), "user:favorite")
	got = f.browse(t, recursiveRoot(map[string]any{"tags": []string{"user:favorite", "region:us"}}), nil)
	assert.Equal(t, []string{"beta", "Duke 2", "Zed"}, entryNames(got.Entries))
}

func TestBrowseRecursive_EveryWayToPageAgrees(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)

	for _, sortOrder := range []string{"name-asc", "name-desc"} {
		scope := recursiveRoot(map[string]any{"sort": sortOrder})
		flat := flattenPages(walkPages(t, f, scope, 100))
		require.Len(t, flat, 9)
		for _, size := range []int{1, 2, 4} {
			assertOffsetsMatchWalk(t, f, scope, size)
			assertAnchorsFindEveryEntry(t, f, scope, flat, size)
			assert.Equal(t, flat, flattenPages(walkPages(t, f, scope, size)), "cursor walk at size %d", size)
		}

		index := f.index(t, scope)
		assert.Equal(t, "latin", index.Scheme)
		assert.Equal(t, models.BrowseIndexEntryTypeMedia, index.EntryType)
		assert.Equal(t, len(flat), index.TotalFiles)
		position := 0
		for _, group := range index.Groups {
			require.Equal(t, position, group.Offset, group.Key)
			extra := map[string]any{"maxResults": 2}
			if group.Cursor != "" {
				extra["cursor"] = group.Cursor
			}
			assert.Equal(t, flat[group.Offset:min(group.Offset+2, len(flat))], f.browse(t, scope, extra).Entries)

			letter := f.browse(t, scope, map[string]any{"letter": group.Key})
			assert.Equal(t, flat[group.Offset:group.Offset+group.Count], letter.Entries, group.Key)
			assert.Equal(t, group.Count, letter.TotalFiles)
			assert.Nil(t, letter.Pagination.Offset)
			position += group.Count
		}
		assert.Equal(t, len(flat), position)

		assert.Empty(t, f.browse(t, scope, map[string]any{"letter": "Q"}).Entries)
		past := f.browse(t, scope, map[string]any{"offset": 500})
		assert.Empty(t, past.Entries)
		assert.Equal(t, len(flat), past.TotalFiles)
		assert.Equal(t, 500, *past.Pagination.Offset)
	}
}

func TestBrowseRecursive_LetterPagesStayInTheirBucket(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	scope := recursiveRoot(map[string]any{"letter": "D"})
	assert.Equal(t, []string{"Duke 2", "Duke 10"}, entryNames(flattenPages(walkPages(t, f, scope, 1))))
}

func TestBrowseRecursive_AnchorFindsAGameByAnyOfItsFiles(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	for _, file := range []string{"USA/Action/Halo (USA).chd", "Europe/Halo (Europe).chd"} {
		got := f.browse(t, recursiveRoot(nil), map[string]any{
			"maxResults": 4, "anchorPath": filepath.Join(f.roots[0], "PSX", file),
		})
		require.NotNil(t, got.Pagination.AnchorIndex, file)
		assert.Equal(t, 5, *got.Pagination.AnchorIndex, file)
		assert.Equal(t, 4, *got.Pagination.Offset, file)
	}
	missing := f.browse(t, recursiveRoot(nil), map[string]any{"maxResults": 4, "anchorPath": "/nowhere/Halo.chd"})
	assert.Nil(t, missing.Pagination.AnchorIndex)
	assert.Equal(t, 0, *missing.Pagination.Offset)
}

func TestBrowseRecursive_LeavesOutHiddenGamesAndFolders(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	tagByPath(t, f, filepath.Join(f.roots[0], "PSX", "Zed (USA).chd"), "user:hidden")
	tagByPath(t, f, filepath.Join(f.roots[0], "PSX", "USA"), "user:hidden")

	got := f.browse(t, recursiveRoot(nil), nil)
	assert.Equal(t, []string{"Alundra", "beta", "Halo", "Saga", "Wario"}, entryNames(got.Entries))
	assert.Equal(t, "Halo (Europe).chd", filepath.Base(got.Entries[2].Path), "the visible version shows")

	shown := recursiveRoot(map[string]any{"includeHidden": true})
	assert.Equal(t, 9, f.browse(t, shown, nil).TotalFiles)

	// A locked device never sees them, whatever it asks for.
	lock := newKioskFixture(t)
	lock.lockOpen(t)
	f.env.Database = &database.Database{MediaDB: f.env.Database.MediaDB, UserDB: lock.db.UserDB}
	f.env.State, f.env.Profiles, f.env.Kiosk, f.env.IsLocal = lock.st, lock.profs, lock.lock, true
	assert.Equal(t, 5, f.browse(t, shown, nil).TotalFiles)
	assert.Equal(t, 5, f.index(t, shown).TotalFiles)
}

func TestBrowseRecursive_ListingIsReadOnceUntilTheLibraryChanges(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	scope := recursiveRoot(nil)
	cache := f.env.Database.MediaDB.BrowseListingCache()
	first := f.browse(t, scope, map[string]any{"maxResults": 3})
	f.index(t, scope)
	f.browse(t, scope, map[string]any{"maxResults": 3, "offset": 3})
	require.Equal(t, 1, cache.Len())

	added := filepath.Join(f.roots[0], "PSX", "New", "Crash (USA).chd")
	scantest.IndexMediaPathsWithOpts(t, f.env.Database.MediaDB, "PSX",
		database.ScanReconcileOpts{IncompleteScan: true}, added)
	require.NoError(t, f.env.Database.MediaDB.PopulateBrowseCache(context.Background()))
	require.Zero(t, cache.Len())

	// The page after a cursor follows its game, though the new one moved it.
	next := f.browse(t, scope, map[string]any{"maxResults": 3, "cursor": *first.Pagination.NextCursor})
	assert.Equal(t, []string{"Crash", "Duke 2", "Duke 10"}, entryNames(next.Entries))
	assert.Equal(t, first.TotalFiles+1, next.TotalFiles)
}

func TestRecursiveCursorStart(t *testing.T) {
	t.Parallel()
	listing := &database.BrowseTitleListing{TitleDBIDs: []int64{1, 5, 3, 9, 7, 2}}
	for name, tc := range map[string]struct {
		cursor   database.BrowseCursor
		position int
		found    bool
		want     int
	}{
		"unchanged listing":     {cursor: database.BrowseCursor{Offset: 2, LastID: 3}, want: 2},
		"title moved":           {cursor: database.BrowseCursor{Offset: 1, LastID: 9}, want: 3},
		"no title":              {cursor: database.BrowseCursor{Offset: 3}, want: 3},
		"title and name gone":   {cursor: database.BrowseCursor{Offset: 2, LastID: 99}, want: 2},
		"past the end":          {cursor: database.BrowseCursor{Offset: 50, LastID: 99}, want: 4},
		"invented negative one": {cursor: database.BrowseCursor{Offset: -4, LastID: 99}, want: 0},
		"title gone": {
			cursor: database.BrowseCursor{Offset: 2, LastID: 99, SortValue: "Gone"}, position: 2, found: true, want: 1,
		},
		"its place is before the letter": {
			cursor: database.BrowseCursor{Offset: 2, LastID: 99, SortValue: "Gone"}, position: 0, found: true, want: 0,
		},
		"its place is after the letter": {
			cursor: database.BrowseCursor{Offset: 2, LastID: 99, SortValue: "Gone"}, position: 6, found: true, want: 4,
		},
		"its place is unknown": {
			cursor: database.BrowseCursor{Offset: 2, LastID: 99, SortValue: "Gone"}, position: 5, want: 2,
		},
	} {
		mediaDB := helpers.NewMockMediaDBI()
		mediaDB.On("BrowseTitlePosition", mock.Anything, listing, "Gone", int64(99)).
			Return(tc.position, tc.found, nil).Maybe()
		env := requests.RequestEnv{Context: context.Background(), Database: &database.Database{MediaDB: mediaDB}}
		got, err := recursiveCursorStart(&env, listing, 1, 5, &tc.cursor)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}

// When a scan removes the last game of a page, the next page must not skip the
// one that moved into its place.
func TestBrowseRecursive_CursorContinuesAfterARemovedGame(t *testing.T) {
	t.Parallel()
	for _, sort := range []string{"name-asc", "name-desc"} {
		f := newRecursiveFixture(t)
		scope := recursiveRoot(map[string]any{"sort": sort})
		want := entryNames(f.browse(t, scope, nil).Entries)
		first := f.browse(t, scope, map[string]any{"maxResults": 4})
		groups := f.index(t, scope).Groups
		letter := groups[len(groups)-2]

		// The same holds for a letter, when the game before it is gone.
		rescanWithout(t, f, want[3], want[letter.Offset-1])
		next := f.browse(t, scope, map[string]any{"maxResults": 1, "cursor": *first.Pagination.NextCursor})
		assert.Equal(t, want[4:5], entryNames(next.Entries), sort)
		jump := f.browse(t, scope, map[string]any{"maxResults": 1, "cursor": letter.Cursor})
		assert.Equal(t, want[letter.Offset:letter.Offset+1], entryNames(jump.Entries), sort)
	}
}

// goneTitlesDB answers as if every title of a page was removed after the
// listing was read.
type goneTitlesDB struct{ database.MediaDBI }

func (goneTitlesDB) BrowseTitleGroups(
	context.Context, *database.BrowseTitleListing, int, int,
) ([]database.SearchTitleGroup, error) {
	return []database.SearchTitleGroup{}, nil
}

func TestBrowseRecursive_EmptyPageKeepsItsNextCursor(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	scope := recursiveRoot(nil)
	first := f.browse(t, scope, map[string]any{"maxResults": 2})
	library := f.env.Database
	f.env.Database = &database.Database{MediaDB: goneTitlesDB{library.MediaDB}, UserDB: library.UserDB}
	empty := f.browse(t, scope, map[string]any{"maxResults": 2, "cursor": *first.Pagination.NextCursor})
	require.Empty(t, empty.Entries)
	require.NotNil(t, empty.Pagination)
	require.NotNil(t, empty.Pagination.NextCursor)
	assert.True(t, empty.Pagination.HasNextPage)

	f.env.Database = library
	third := f.browse(t, scope, map[string]any{"maxResults": 2, "cursor": *empty.Pagination.NextCursor})
	assert.Equal(t, []string{"Duke 10", "Halo"}, entryNames(third.Entries))
}

func TestBrowseRecursive_RejectedCombinations(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	path := filepath.Join(f.roots[0], "PSX")
	folderCursor := *f.browse(t, map[string]any{"path": path}, map[string]any{"maxResults": 1}).Pagination.NextCursor
	recursiveCursor := *f.browse(t, recursiveRoot(nil), map[string]any{"maxResults": 1}).Pagination.NextCursor

	for name, params := range map[string]map[string]any{
		"live":                          {"path": path, "recursive": true, "live": true},
		"filename sort":                 {"path": path, "recursive": true, "sort": "filename-asc"},
		"route listing":                 {"recursive": true, "systems": []string{"PSX"}},
		"no system":                     {"recursive": true, "rootView": browseRootViewContents},
		"outside the roots":             {"path": "/etc", "recursive": true},
		"path traversal":                {"path": path + "/../..", "recursive": true},
		"cursor of a folder":            {"path": path, "recursive": true, "cursor": folderCursor},
		"recursive cursor for a folder": {"path": path, "cursor": recursiveCursor},
	} {
		raw, err := json.Marshal(params)
		require.NoError(t, err)
		_, err = HandleMediaBrowse(withParams(&f.env, string(raw)))
		var clientErr *models.ClientError
		if assert.ErrorAsf(t, err, &clientErr, "%s: %v", name, err) {
			assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category, name)
		}
	}
	for _, name := range []string{"filename sort", "route listing", "outside the roots"} {
		params := map[string]map[string]any{
			"filename sort":     {"path": path, "recursive": true, "sort": "filename-desc"},
			"route listing":     {"recursive": true, "systems": []string{"PSX"}},
			"outside the roots": {"path": "/etc", "recursive": true},
		}[name]
		raw, err := json.Marshal(params)
		require.NoError(t, err)
		_, err = HandleMediaBrowseIndex(withParams(&f.env, string(raw)))
		require.Error(t, err, name)
	}
}

func TestBrowseRecursive_VirtualScheme(t *testing.T) {
	t.Parallel()
	f := newRecursiveFixture(t)
	scheme := addVirtualRoute(t, f, "steam://1/Yoshi", "steam://2/Crash")
	got := f.browse(t, map[string]any{"path": scheme, "recursive": true}, nil)
	assert.Equal(t, scheme, got.Path)
	assert.Equal(t, []string{"Crash", "Yoshi"}, entryNames(got.Entries))
}

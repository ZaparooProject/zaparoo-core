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
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

func TestBrowseTitleOrderKeyMatchesTitleOrder(t *testing.T) {
	t.Parallel()
	title := rapid.OneOf(
		rapid.StringMatching(`[0-9a-cA-C .:!'(-]{0,10}`),
		//nolint:gosmopolitan // Titles come in every script.
		rapid.StringOf(rapid.SampledFrom([]rune("aAbBzéÉßΣσςİıı①Ⅳ鉄拳0019٣ -_/\u0301"))),
		rapid.String(),
	)
	rapid.Check(t, func(t *rapid.T) {
		left, right := title.Draw(t, "left"), title.Draw(t, "right")
		got := bytes.Compare(appendBrowseTitleOrderKey(nil, left), appendBrowseTitleOrderKey(nil, right))
		if want := cmp.Compare(compareBrowseTitles(left, right), 0); got != want {
			t.Fatalf("key order of %q and %q is %d, title order is %d", left, right, got, want)
		}
	})
}

// recursiveFixture holds titles over nested folders, tagged on files and on
// titles, on two systems.
func recursiveFixture(t *testing.T) (mediaDB *MediaDB, ids map[string]int64) {
	t.Helper()
	mediaDB, cleanup := setupTempMediaDB(t)
	t.Cleanup(cleanup)
	nes, err := mediaDB.FindOrInsertSystem(database.System{SystemID: "NES", Name: "NES"})
	require.NoError(t, err)
	snes, err := mediaDB.FindOrInsertSystem(database.System{SystemID: "SNES", Name: "SNES"})
	require.NoError(t, err)

	ids = map[string]int64{}
	add := func(system database.System, name string, files ...groupedTestFile) {
		ids[system.SystemID+"/"+name] = insertGroupedTitle(t, mediaDB, system, name, files...)
	}
	add(nes, "Mario 2",
		groupedTestFile{path: "/roms/NES/A/Mario 2 (USA).nes", region: "us"},
		groupedTestFile{path: "/roms/NES/B/Deep/Mario 2 (Japan).nes", region: "jp"})
	add(nes, "Mario 10", groupedTestFile{path: "/roms/NES/A/Mario 10 (USA).nes", region: "us"})
	add(nes, "mario", groupedTestFile{path: "/roms/NES/mario (Europe).nes", region: "eu"})
	add(nes, "1942", groupedTestFile{path: "/roms/NES/B/1942 (USA).nes", region: "us"})
	add(nes, "Zelda", groupedTestFile{path: "/roms/NES/AB/Zelda.nes"})
	add(snes, "Mario 2", groupedTestFile{path: "/roms/SNES/A/Mario 2 (USA).sfc", region: "us"})

	ctx := context.Background()
	for title, tags := range map[string][]database.TagInfo{
		"NES/Mario 2":  {{Type: "genre", Tag: "action:platformer"}, {Type: "developer", Tag: "nintendo"}},
		"NES/Mario 10": {{Type: "genre", Tag: "action:platformer"}, {Type: "publisher", Tag: "nintendo"}},
		"NES/1942":     {{Type: "genre", Tag: "shmup"}},
		"SNES/Mario 2": {{Type: "genre", Tag: "action:platformer"}},
	} {
		require.NoError(t, mediaDB.UpsertMediaTitleTags(ctx, ids[title], tags))
	}
	return mediaDB, ids
}

func recursiveSystems(t *testing.T, ids ...string) []systemdefs.System {
	t.Helper()
	systems := make([]systemdefs.System, 0, len(ids))
	for _, id := range ids {
		system, err := systemdefs.GetSystem(id)
		require.NoError(t, err)
		systems = append(systems, *system)
	}
	return systems
}

func TestBrowseTitles_OrdersAndBucketsEveryTitleBelowTheScope(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	nes := recursiveSystems(t, "NES")

	listing, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{Systems: nes})
	require.NoError(t, err)
	want := []int64{ids["NES/1942"], ids["NES/mario"], ids["NES/Mario 2"], ids["NES/Mario 10"], ids["NES/Zelda"]}
	assert.Equal(t, want, listing.TitleDBIDs, "numbers inside titles sort by value, case is ignored")
	assert.Equal(t, 5, listing.Index.TotalFiles)
	assert.Equal(t, []database.BrowseIndexBucket{
		{Key: "0-9", Count: 1, AtStart: true},
		{Key: "M", Count: 3, Offset: 1, LastID: ids["NES/1942"], SortValue: "1942"},
		{Key: "Z", Count: 1, Offset: 4, LastID: ids["NES/Mario 10"], SortValue: "Mario 10"},
	}, listing.Index.Buckets)

	descending, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{Systems: nes, Sort: "name-desc"})
	require.NoError(t, err)
	slices.Reverse(want)
	assert.Equal(t, want, descending.TitleDBIDs)

	// /roms/NES/A is not a prefix of /roms/NES/AB's titles.
	folder, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{PathPrefix: "/roms/NES/A/", Systems: nes})
	require.NoError(t, err)
	assert.Equal(t, []int64{ids["NES/Mario 2"], ids["NES/Mario 10"]}, folder.TitleDBIDs)

	everything, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{PathPrefix: "/roms/"})
	require.NoError(t, err)
	assert.Len(t, everything.TitleDBIDs, 6, "the same name on two systems is two titles")
}

// The first listing of most of a system ranks its titles, and the listings
// after it read the ranks. They have to agree with listings that read names.
func TestBrowseTitles_RankedListingsMatchNamedOnes(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	nes := recursiveSystems(t, "NES")
	opts := []*database.BrowseTitlesOptions{
		{Systems: nes},
		{Systems: nes, Sort: "name-desc"},
		{Systems: nes, Tags: []zapscript.TagFilter{{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND}}},
		{Systems: nes, Tags: []zapscript.TagFilter{{Type: "region", Value: "eu", Operator: zapscript.TagOperatorAND}}},
		{Systems: nes, PathPrefix: "/roms/NES/B/", Sort: "name-desc"},
	}
	named := make([]*database.BrowseTitleListing, len(opts))
	for i := range opts {
		// Another system keeps a listing from using ranks, and adds nothing here.
		both := *opts[i]
		both.Systems = append(slices.Clone(nes), recursiveSystems(t, "Genesis")...)
		var err error
		named[i], err = mediaDB.BrowseTitles(ctx, &both)
		require.NoError(t, err)
		require.NotEmpty(t, named[i].TitleDBIDs)
	}
	system, err := mediaDB.FindSystemBySystemID("NES")
	require.NoError(t, err)
	rows := mediaDB.browseTitleRows.get(system.DBID, mediaDB.browseTitleRows.generation())
	require.Nil(t, rows.ranks.Load())
	for i := range opts {
		ranked, rankedErr := mediaDB.BrowseTitles(ctx, opts[i])
		require.NoError(t, rankedErr)
		require.NotNil(t, rows.ranks.Load())
		assert.Equal(t, named[i], ranked, "%+v", opts[i])
	}

	// A title removed behind the cache's back is left out either way.
	rows.ranks.Store(nil)
	conn := mediaDB.sql.Load()
	_, err = conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF")
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "DELETE FROM MediaTitles WHERE DBID = ?", ids["NES/Zelda"])
	require.NoError(t, err)
	for range 2 {
		listing, listErr := mediaDB.BrowseTitles(ctx, opts[0])
		require.NoError(t, listErr)
		assert.Len(t, listing.TitleDBIDs, 4)
		assert.NotContains(t, listing.TitleDBIDs, ids["NES/Zelda"])
	}
}

func TestBrowseTitles_RejectsUnsupportedScopes(t *testing.T) {
	t.Parallel()
	mediaDB, _ := recursiveFixture(t)
	_, err := mediaDB.BrowseTitles(context.Background(), &database.BrowseTitlesOptions{})
	require.ErrorContains(t, err, "needs a path or a system")
	_, err = mediaDB.BrowseTitles(context.Background(), &database.BrowseTitlesOptions{
		PathPrefix: "/roms/", Sort: "filename-asc",
	})
	require.ErrorContains(t, err, "does not support sort")
}

// The listing resolves its tags its own way, so it is held to the titles the
// grouped search finds for the same filters.
func TestBrowseTitles_MatchesGroupedSearchForEveryOperator(t *testing.T) {
	t.Parallel()
	mediaDB, _ := recursiveFixture(t)
	ctx := context.Background()
	filter := func(raw string) zapscript.TagFilter {
		operator := zapscript.TagOperatorAND
		switch raw[0] {
		case '-':
			operator, raw = zapscript.TagOperatorNOT, raw[1:]
		case '~':
			operator, raw = zapscript.TagOperatorOR, raw[1:]
		}
		tagType, value, _ := strings.Cut(raw, ":")
		return zapscript.TagFilter{Type: tagType, Value: value, Operator: operator}
	}

	matched := 0
	for _, raw := range [][]string{
		{"region:us"},
		{"genre:action:platformer"},
		{"genre:action:platformer", "region:jp"},
		{"-region:us"},
		{"-genre:action:platformer"},
		{"-genre:action:platformer", "-region:eu"},
		{"~region:eu", "~region:jp"},
		{"~genre:action:platformer", "~genre:shmup", "region:us"},
		{"~genre:action:platformer", "~region:us", "~region:jp"},
		{"credit:nintendo"},
		{"-credit:nintendo"},
		{"~credit:nintendo", "~genre:shmup"},
		{"genre:missing"},
		{"-genre:missing"},
		{"~genre:missing", "~region:us"},
		{"-" + filters.UntaggedFilterType + ":region"},
		{"genre:action:platformer", "-" + filters.UntaggedFilterType + ":region"},
		{"-" + filters.UntaggedFilterType + ":missing"},
	} {
		tags := make([]zapscript.TagFilter, 0, len(raw))
		for _, tag := range raw {
			tags = append(tags, filter(tag))
		}
		for _, prefix := range []string{"", "/roms/NES/A/"} {
			systems := recursiveSystems(t, "NES")
			groups, err := mediaDB.SearchMediaTitleGroups(ctx, &database.SearchFilters{
				Systems: systems, Tags: tags, PathPrefix: prefix, Limit: 100,
			})
			require.NoError(t, err)
			opts := &database.BrowseTitlesOptions{Systems: systems, Tags: tags, PathPrefix: prefix}
			// Once from nothing, where a narrow filter reads only its own
			// titles, and once from the system's rows.
			mediaDB.browseTitleRows.clear()
			listing, err := mediaDB.BrowseTitles(ctx, opts)
			require.NoError(t, err)
			assert.ElementsMatch(t, groupTitleIDs(groups), listing.TitleDBIDs, "%v under %q", raw, prefix)
			_, err = mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{Systems: systems})
			require.NoError(t, err)
			fromAll, err := mediaDB.BrowseTitles(ctx, opts)
			require.NoError(t, err)
			assert.Equal(t, listing, fromAll, "%v under %q", raw, prefix)
			matched += len(groups)

			rows, err := mediaDB.BrowseTitleGroups(ctx, listing, 0, len(listing.TitleDBIDs))
			require.NoError(t, err)
			assert.Equal(t, listing.TitleDBIDs, groupTitleIDs(rows), "rows keep the listing's order")
			byTitle := make(map[int64][]string)
			for i := range groups {
				byTitle[groups[i].TitleDBID] = groupPaths(&groups[i])
			}
			for i := range rows {
				assert.ElementsMatch(t, byTitle[rows[i].TitleDBID], groupPaths(&rows[i]), "%v under %q", raw, prefix)
			}
		}
	}
	assert.Positive(t, matched)
}

func groupPaths(group *database.SearchTitleGroup) []string {
	paths := make([]string, 0, len(group.Rows))
	for i := range group.Rows {
		paths = append(paths, group.Rows[i].Path)
	}
	return paths
}

func TestBrowseTitleGroups_ReadsPartOfAListing(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	listing, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{
		Systems: recursiveSystems(t, "NES"),
		Tags:    []zapscript.TagFilter{{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND}},
	})
	require.NoError(t, err)
	require.Equal(t, []int64{ids["NES/1942"], ids["NES/Mario 2"], ids["NES/Mario 10"]}, listing.TitleDBIDs)

	groups, err := mediaDB.BrowseTitleGroups(ctx, listing, 1, 3)
	require.NoError(t, err)
	require.Equal(t, []int64{ids["NES/Mario 2"], ids["NES/Mario 10"]}, groupTitleIDs(groups))
	assert.Equal(t, []string{"/roms/NES/A/Mario 2 (USA).nes"}, groupPaths(&groups[0]), "only matching files")
	require.NoError(t, mediaDB.AttachSearchTags(ctx, groups[0].Rows))
	row := groups[0].Rows[0]
	assert.Equal(t, "NES", row.SystemID)
	assert.Equal(t, "Mario 2", row.Name)
	assert.Equal(t, []string{"developer:nintendo", "genre:action:platformer", "region:us"}, tagStrings(row.Tags))

	none, err := mediaDB.BrowseTitleGroups(ctx, listing, 2, 2)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestBrowseTitleGroups_BoundsTheFilesOfATitle(t *testing.T) {
	t.Parallel()
	mediaDB, _ := recursiveFixture(t)
	ctx := context.Background()
	nes, err := mediaDB.FindSystemBySystemID("NES")
	require.NoError(t, err)
	files := make([]groupedTestFile, database.SlugSearchLimit+5)
	for i := range files {
		files[i].path = fmt.Sprintf("/roms/NES/A/Aaa %03d.nes", i)
	}
	title := insertGroupedTitle(t, mediaDB, nes, "Aaa", files...)
	listing, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{PathPrefix: "/roms/NES/A/"})
	require.NoError(t, err)
	require.Equal(t, title, listing.TitleDBIDs[0])

	groups, err := mediaDB.BrowseTitleGroups(ctx, listing, 0, 2)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.Len(t, groups[0].Rows, database.SlugSearchLimit)
	assert.Len(t, groups[1].Rows, 1, "the next title still gets its own files")
}

func tagStrings(tags []database.TagInfo) []string {
	values := make([]string, 0, len(tags))
	for _, tag := range tags {
		values = append(values, tag.Type+":"+tag.Tag)
	}
	return values
}

func TestBrowseTitleGroups_LeavesOutTitlesWithoutRows(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	listing, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{Systems: recursiveSystems(t, "NES")})
	require.NoError(t, err)
	_, err = mediaDB.sql.Load().ExecContext(ctx,
		"UPDATE Media SET IsMissing = 1 WHERE MediaTitleDBID = ?", ids["NES/Zelda"])
	require.NoError(t, err)

	groups, err := mediaDB.BrowseTitleGroups(ctx, listing, 3, 5)
	require.NoError(t, err)
	assert.Equal(t, []int64{ids["NES/Mario 10"]}, groupTitleIDs(groups))
}

// A listing read before the library changed keeps no file or title of its own
// past the change, whether or not the system's titles are one run of IDs.
func TestBrowseTitles_FollowsLibraryChanges(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	opts := &database.BrowseTitlesOptions{Systems: recursiveSystems(t, "NES", "NES")}
	before, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)
	require.Len(t, before.TitleDBIDs, 5, "a system named twice is listed once")

	nes, err := mediaDB.FindSystemBySystemID("NES")
	require.NoError(t, err)
	added := insertGroupedTitle(t, mediaDB, nes, "Contra", groupedTestFile{path: "/roms/NES/Contra (USA).nes"})
	after, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, []int64{
		ids["NES/1942"], added, ids["NES/mario"], ids["NES/Mario 2"], ids["NES/Mario 10"], ids["NES/Zelda"],
	}, after.TitleDBIDs)
}

func TestBrowseTitles_LeavesOutHiddenFolders(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	hidden := zapscript.TagFilter{
		Type: hiddenDirFilterType, Value: "NES\x00/roms/NES/B/", Operator: zapscript.TagOperatorNOT,
	}
	for _, opts := range []*database.BrowseTitlesOptions{
		{Systems: recursiveSystems(t, "NES"), Tags: []zapscript.TagFilter{hidden}},
		{PathPrefix: "/roms/NES/", Tags: []zapscript.TagFilter{hidden}},
	} {
		listing, err := mediaDB.BrowseTitles(ctx, opts)
		require.NoError(t, err)
		assert.Equal(t,
			[]int64{ids["NES/mario"], ids["NES/Mario 2"], ids["NES/Mario 10"], ids["NES/Zelda"]}, listing.TitleDBIDs)
		assert.Len(t, listing.MediaDBIDs, 4, "Mario 2 keeps only the file outside the hidden folder")
	}
}

func TestBrowseTitleRowsCache(t *testing.T) {
	t.Parallel()
	var cache browseTitleRowsCache
	rows := func(size int) *browseTitleRows { return &browseTitleRows{media: make([]int64, size/8)} }
	gen := cache.generation()
	cache.put(1, rows(browseTitleRowsLimit/2), gen)
	cache.put(2, rows(browseTitleRowsLimit/2), gen)
	require.NotNil(t, cache.get(1, gen))
	require.NotNil(t, cache.get(2, gen))
	cache.put(3, rows(browseTitleRowsLimit+8), gen)
	assert.Nil(t, cache.get(3, gen), "a system over the limit is not kept")
	cache.put(4, rows(8), gen)
	assert.Nil(t, cache.get(1, gen), "the older systems make room")

	cache.clear()
	cache.put(5, rows(8), gen)
	changed := cache.generation()
	assert.Nil(t, cache.get(5, changed), "rows read before the change are not kept")
	cache.put(5, rows(8), changed)
	assert.NotNil(t, cache.get(5, changed))
	assert.Nil(t, cache.get(5, gen), "a listing that began before the change does not get newer rows")
}

// A title added after another system was indexed puts that system's titles
// between the first and last of its own.
func TestBrowseTitles_FewTaggedTitlesStayInTheirSystem(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	nes, err := mediaDB.FindSystemBySystemID("NES")
	require.NoError(t, err)
	added := insertGroupedTitle(t, mediaDB, nes, "Contra", groupedTestFile{path: "/roms/NES/Contra (USA).nes"})
	genre := database.TagInfo{Type: "genre", Tag: "action:platformer"}
	require.NoError(t, mediaDB.UpsertMediaTitleTags(ctx, added, []database.TagInfo{genre}))

	listing, err := mediaDB.BrowseTitles(ctx, &database.BrowseTitlesOptions{
		Systems: recursiveSystems(t, "NES"),
		Tags:    []zapscript.TagFilter{{Type: genre.Type, Value: genre.Tag, Operator: zapscript.TagOperatorAND}},
	})
	require.NoError(t, err)
	assert.Equal(t, []int64{added, ids["NES/Mario 2"], ids["NES/Mario 10"]}, listing.TitleDBIDs)
}

func TestBrowseTitles_FollowsARename(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	opts := &database.BrowseTitlesOptions{Systems: recursiveSystems(t, "NES")}
	_, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)

	name := "Zzz Rename"
	result, err := mediaDB.SyncMediaUserFields(ctx, &database.MediaUserTitleFields{
		TitleDBID: ids["NES/Mario 2"], Name: &name,
	})
	require.NoError(t, err)
	require.True(t, result.NameChanged)
	listing, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, []int64{
		ids["NES/1942"], ids["NES/mario"], ids["NES/Mario 10"], ids["NES/Zelda"], ids["NES/Mario 2"],
	}, listing.TitleDBIDs)
	last := listing.Index.Buckets[len(listing.Index.Buckets)-1]
	assert.Equal(t, "Z", last.Key)
	assert.Equal(t, 2, last.Count)
}

func TestInReadSnapshot_SeesOneStateAndFreesItsConnection(t *testing.T) {
	t.Parallel()
	mediaDB, _ := recursiveFixture(t)
	pool := mediaDB.sql.Load()
	count := func(ctx context.Context, conn *sql.Conn) int {
		var titles int
		require.NoError(t, conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM MediaTitles`).Scan(&titles))
		return titles
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	failure := errors.New("read failed")
	err = inReadSnapshot(ctx, conn, func() error {
		before := count(ctx, conn)
		_, execErr := pool.ExecContext(ctx, `DELETE FROM MediaTitles WHERE Name = 'Zelda'`)
		require.NoError(t, execErr)
		assert.Equal(t, before, count(ctx, conn), "a change made meanwhile is not seen")
		cancel()
		return failure
	})
	require.ErrorIs(t, err, failure)
	// The transaction ended although its request was canceled.
	assert.Equal(t, 5, count(context.Background(), conn))
}

func TestBrowseTitlePosition(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	opts := &database.BrowseTitlesOptions{Systems: recursiveSystems(t, "NES")}
	ascending, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)
	opts.Sort = "name-desc"
	descending, err := mediaDB.BrowseTitles(ctx, opts)
	require.NoError(t, err)

	// 1942, mario, Mario 2, Mario 10, Zelda
	for _, tc := range []struct {
		name      string
		id        int64
		up, downs int
	}{
		{"000", 999, 0, 5},
		{"Mario 3", 999, 3, 2},
		{"Mario 2", ids["NES/Mario 2"], 3, 3},
		{"Mario 2", 0, 2, 3},
		{"Zzz", 999, 5, 0},
	} {
		got, found, posErr := mediaDB.BrowseTitlePosition(ctx, ascending, tc.name, tc.id)
		require.NoError(t, posErr)
		assert.True(t, found)
		assert.Equal(t, tc.up, got, tc.name)
		got, found, posErr = mediaDB.BrowseTitlePosition(ctx, descending, tc.name, tc.id)
		require.NoError(t, posErr)
		assert.True(t, found)
		assert.Equal(t, tc.downs, got, "%s descending", tc.name)
	}

	_, found, err := mediaDB.BrowseTitlePosition(
		ctx, &database.BrowseTitleListing{TitleDBIDs: []int64{999}}, "Mario", 1)
	require.NoError(t, err)
	assert.False(t, found, "a listed title that is gone leaves the place unknown")
}

func TestBrowseTitlesAtPath(t *testing.T) {
	t.Parallel()
	mediaDB, ids := recursiveFixture(t)
	ctx := context.Background()
	path := "/roms/NES/B/Deep/Mario 2 (Japan).nes"

	found, err := mediaDB.BrowseTitlesAtPath(ctx, recursiveSystems(t, "NES"), path)
	require.NoError(t, err)
	assert.Equal(t, []int64{ids["NES/Mario 2"]}, found)
	found, err = mediaDB.BrowseTitlesAtPath(ctx, nil, path)
	require.NoError(t, err)
	assert.Equal(t, []int64{ids["NES/Mario 2"]}, found)
	found, err = mediaDB.BrowseTitlesAtPath(ctx, recursiveSystems(t, "SNES"), path)
	require.NoError(t, err)
	assert.Empty(t, found)
	found, err = mediaDB.BrowseTitlesAtPath(ctx, nil, "/roms/NES/B/Deep")
	require.NoError(t, err)
	assert.Empty(t, found)
}

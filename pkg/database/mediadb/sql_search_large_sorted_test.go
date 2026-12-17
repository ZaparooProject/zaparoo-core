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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const largeSortedTitles = 3000

// seedLargeSortedLibrary writes titles whose names repeat and differ only in
// case, so a name sort has ties the media DBID has to break. Every seventh
// title has a second file, and every eleventh title's file is missing.
func seedLargeSortedLibrary(t *testing.T, mediaDB *MediaDB) {
	t.Helper()
	ctx := context.Background()
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'NES', 'NES')`)
	require.NoError(t, err)
	words := []string{"alpha", "Alpha", "bravo", "Charlie", "charlie", "delta", "Echo"}
	mediaID := int64(0)
	for i := 1; i <= largeSortedTitles; i++ {
		name := fmt.Sprintf("%s %d", words[i%len(words)], i%97)
		_, err = tx.ExecContext(ctx,
			`INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (?, 1, ?, ?)`,
			i, fmt.Sprintf("slug-%d", i), name)
		require.NoError(t, err)
		files := 1
		if i%7 == 0 {
			files = 2
		}
		for f := range files {
			mediaID++
			missing := 0
			if i%11 == 0 && f == 0 {
				missing = 1
			}
			path := fmt.Sprintf("/roms/nes/%s-%d-%d.nes", name, i, f)
			_, err = tx.ExecContext(ctx, `INSERT INTO Media
				(DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, SortName, IsMissing)
				VALUES (?, ?, 1, ?, '/roms/nes/', ?, ?)`,
				mediaID, i, path, name, missing)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tx.Commit())
}

// expectedSortedCandidates is the answer worked out the slow way: every
// present row in the sort order, keeping candidate titles.
func expectedSortedCandidates(
	t *testing.T, mediaDB *MediaDB, candidates []int64, filters *database.SearchFilters,
) []int64 {
	t.Helper()
	rows, err := mediaDB.sql.Load().QueryContext(context.Background(), `
		SELECT Media.DBID, MediaTitles.DBID, `+searchSortExpr(filters.Sort)+`
		FROM Media JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE Media.IsMissing = 0`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	set := make(map[int64]bool, len(candidates))
	for _, id := range candidates {
		set[id] = true
	}
	var all []database.SearchResultWithCursor
	for rows.Next() {
		var r database.SearchResultWithCursor
		require.NoError(t, rows.Scan(&r.MediaID, &r.MediaTitleID, &r.SortValue))
		if set[r.MediaTitleID] {
			all = append(all, r)
		}
	}
	require.NoError(t, rows.Err())
	slices.SortFunc(all, func(a, b database.SearchResultWithCursor) int {
		return CompareSearchResults(&a, &b, filters.Sort)
	})
	if c := filters.SortCursor; c != nil {
		after := database.SearchResultWithCursor{SortValue: c.SortValue, MediaID: c.LastID}
		i := slices.IndexFunc(all, func(r database.SearchResultWithCursor) bool {
			return CompareSearchResults(&r, &after, filters.Sort) > 0
		})
		if i < 0 {
			return nil
		}
		all = all[i:]
	}
	ids := make([]int64, 0, filters.Limit)
	for i := range all[:min(len(all), filters.Limit)] {
		ids = append(ids, all[i].MediaID)
	}
	return ids
}

func mediaIDs(results []database.SearchResultWithCursor) []int64 {
	ids := make([]int64, len(results))
	for i := range results {
		ids[i] = results[i].MediaID
	}
	return ids
}

// Every way of answering a large sorted candidate set must return the rows
// one IN-list query would: the walk, the chunks, and a walk that gives up
// part way and hands over to the chunks.
func TestSearchLargeCandidatesSorted_MatchesFullSort(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)
	ctx := context.Background()
	db := mediaDB.sql.Load()

	var dense, sparse []int64
	for i := int64(1); i <= largeSortedTitles; i++ {
		if i%5 != 0 {
			dense = append(dense, i)
		}
		if i%3 == 0 {
			sparse = append(sparse, i)
		}
	}
	require.Greater(t, len(sparse), sqliteMaxParams, "the sparse set must not fit one statement")

	for _, sortOrder := range []string{"name-asc", "name-desc", "filename-asc", "filename-desc"} {
		for _, tc := range []struct {
			name       string
			candidates []int64
		}{{"dense", dense}, {"sparse", sparse}} {
			t.Run(sortOrder+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				filters := &database.SearchFilters{Sort: sortOrder, Limit: 40}
				want := expectedSortedCandidates(t, mediaDB, tc.candidates, filters)
				require.Len(t, want, 40)

				got, err := searchLargeCandidatesSorted(ctx, db, tc.candidates, largeSortedTitles, nil, filters)
				require.NoError(t, err)
				assert.Equal(t, want, mediaIDs(got), "chosen strategy")

				walked, err := sqlWalkSortedCandidates(ctx, db, tc.candidates, filters, 1_000_000)
				require.NoError(t, err)
				assert.Equal(t, want, mediaIDs(walked), "walk")

				chunked, err := sqlSortedCandidateChunks(ctx, db, tc.candidates, filters)
				require.NoError(t, err)
				assert.Equal(t, want, mediaIDs(chunked), "chunks")

				_, err = sqlWalkSortedCandidates(ctx, db, tc.candidates, filters, 5)
				require.ErrorIs(t, err, errSearchCandidateSetTooSparse)

				// The next page continues from the last row's sort cursor.
				last := got[len(got)-1]
				next := &database.SearchFilters{Sort: sortOrder, Limit: 40, SortCursor: &database.SearchCursor{
					Sort: sortOrder, SortValue: last.SortValue, LastID: last.MediaID,
				}}
				wantNext := expectedSortedCandidates(t, mediaDB, tc.candidates, next)
				gotNext, err := searchLargeCandidatesSorted(ctx, db, tc.candidates, largeSortedTitles, nil, next)
				require.NoError(t, err)
				assert.Equal(t, wantNext, mediaIDs(gotNext), "second page")
				for _, r := range gotNext {
					assert.Equal(t, sortOrder, r.SortMode)
				}
			})
		}
	}
}

// A walk that reaches the end of the listing before filling the page has
// every row there is, which is not the same as being too sparse.
func TestSQLWalkSortedCandidates_ShortLastPage(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	defer cleanup()
	seedLargeSortedLibrary(t, mediaDB)
	candidates := []int64{1, 2, 3}
	filters := &database.SearchFilters{Sort: "name-asc", Limit: 40}
	got, err := sqlWalkSortedCandidates(context.Background(), mediaDB.sql.Load(), candidates,
		filters, 1_000_000)
	require.NoError(t, err)
	assert.Equal(t, expectedSortedCandidates(t, mediaDB, candidates, filters), mediaIDs(got))
}

// The walk has to read the sort order from an index and stop when the page is
// full. With real statistics the planner otherwise starts from Systems or
// media_missing_idx and sorts every present row before the first one comes
// back: 105 ms against 0.5 ms for a page on a 250,000-title library.
func TestSortedCandidateWalkQuery_RidesSortIndex(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)
	_, err := mediaDB.sql.Load().ExecContext(context.Background(), "ANALYZE")
	require.NoError(t, err)

	for sortOrder, index := range map[string]string{
		"name-asc":      "mediatitles_name_sort_idx",
		"name-desc":     "mediatitles_name_sort_idx",
		"filename-asc":  "media_path_idx",
		"filename-desc": "media_path_idx",
	} {
		for _, cursor := range []*database.SearchCursor{
			nil, {Sort: sortOrder, SortValue: "charlie 5", LastID: 100},
		} {
			filters := &database.SearchFilters{Sort: sortOrder, Limit: 100, SortCursor: cursor}
			query, args, err := sortedCandidateWalkQuery(filters, 10_000)
			require.NoError(t, err)
			plan := explainPlan(t, mediaDB, query, args...)
			first, _, _ := strings.Cut(plan, "\n")
			assert.Contains(t, first, index, "%s must start from its sort index:\n%s", sortOrder, plan)
			assert.NotContains(t, plan, "USE TEMP B-TREE FOR ORDER BY",
				"%s must not sort every row:\n%s", sortOrder, plan)
		}
	}
}

func buildTestTitleOrder(t *testing.T, mediaDB *MediaDB) *titleNameOrder {
	t.Helper()
	cache := &SlugSearchCache{}
	mediaDB.slugSearchCache.Store(cache)
	require.NoError(t, mediaDB.buildTitleOrder(context.Background(), cache, mediaDB.titleOrderEpoch.Load()))
	order := mediaDB.titleOrder.Load()
	require.NotNil(t, order)
	return order
}

// The ranked read must return exactly the page the full sort does, ties
// between names that differ only in case included, for both directions and
// on a page that continues from a cursor.
func TestSQLRankedSortedCandidates_MatchesFullSort(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)
	ctx := context.Background()
	db := mediaDB.sql.Load()
	order := buildTestTitleOrder(t, mediaDB)
	assert.Equal(t, largeSortedTitles, order.titles)

	var dense, sparse []int64
	for i := int64(1); i <= largeSortedTitles; i++ {
		if i%5 != 0 {
			dense = append(dense, i)
		}
		if i%3 == 0 {
			sparse = append(sparse, i)
		}
	}
	letter := "C"
	for _, sortOrder := range []string{"name-asc", "name-desc"} {
		for _, tc := range []struct {
			letter     *string
			name       string
			candidates []int64
		}{
			{name: "dense", candidates: dense},
			{name: "sparse", candidates: sparse},
			{name: "letter", candidates: dense, letter: &letter},
		} {
			t.Run(sortOrder+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				filters := &database.SearchFilters{Sort: sortOrder, Limit: 40, Letter: tc.letter}
				var want []int64
				if tc.letter == nil {
					want = expectedSortedCandidates(t, mediaDB, tc.candidates, filters)
				} else {
					chunked, err := sqlSortedCandidateChunks(ctx, db, tc.candidates, filters)
					require.NoError(t, err)
					want = mediaIDs(chunked)
				}
				require.NotEmpty(t, want)

				got, ok, err := sqlRankedSortedCandidates(ctx, db, order, tc.candidates, filters)
				require.NoError(t, err)
				require.True(t, ok)
				assert.Equal(t, want, mediaIDs(got))

				viaEntry, err := searchLargeCandidatesSorted(ctx, db, tc.candidates, largeSortedTitles, order, filters)
				require.NoError(t, err)
				assert.Equal(t, want, mediaIDs(viaEntry))

				// Walk every page by cursor and compare with the chunks.
				page := got
				for range 5 {
					last := page[len(page)-1]
					next := &database.SearchFilters{
						Sort: sortOrder, Limit: 40, Letter: tc.letter,
						SortCursor: &database.SearchCursor{
							Sort: sortOrder, SortValue: last.SortValue, LastID: last.MediaID,
						},
					}
					wantNext, err := sqlSortedCandidateChunks(ctx, db, tc.candidates, next)
					require.NoError(t, err)
					page, ok, err = sqlRankedSortedCandidates(ctx, db, order, tc.candidates, next)
					require.NoError(t, err)
					require.True(t, ok)
					require.Equal(t, mediaIDs(wantNext), mediaIDs(page))
					if len(page) == 0 {
						break
					}
				}
			})
		}
	}
}

// A candidate the order has never seen, such as a title added after it was
// built, sends the search the slower way rather than misplacing it.
func TestSQLRankedSortedCandidates_UnknownTitleDeclines(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)
	order := buildTestTitleOrder(t, mediaDB)

	_, ok, err := sqlRankedSortedCandidates(context.Background(), mediaDB.sql.Load(), order,
		[]int64{1, 2, largeSortedTitles + 50}, &database.SearchFilters{Sort: "name-asc", Limit: 10})
	require.NoError(t, err)
	assert.False(t, ok)

	_, ok, err = sqlRankedSortedCandidates(context.Background(), mediaDB.sql.Load(), order,
		[]int64{1, 2}, &database.SearchFilters{Sort: "filename-asc", Limit: 10})
	require.NoError(t, err)
	assert.False(t, ok, "only name sorts follow the title order")
}

// The order belongs to one published cache and one rename epoch: a new cache
// or a rename makes it stale until it is rebuilt.
func TestTitleOrderFor_StaleAfterNewCacheOrRename(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)
	order := buildTestTitleOrder(t, mediaDB)
	cache := order.cache

	waitBuilt := func() {
		t.Helper()
		require.Eventually(t, func() bool { return !mediaDB.titleOrderBuilding.Load() },
			10*time.Second, time.Millisecond)
	}

	assert.Same(t, order, mediaDB.titleOrderFor(cache))

	mediaDB.invalidateTitleOrder()
	assert.Nil(t, mediaDB.titleOrderFor(cache), "a rename makes the order stale")
	waitBuilt()
	rebuilt := mediaDB.titleOrderFor(cache)
	require.NotNil(t, rebuilt, "the stale order is rebuilt in the background")
	assert.NotSame(t, order, rebuilt)

	next := &SlugSearchCache{}
	mediaDB.slugSearchCache.Store(next)
	assert.Nil(t, mediaDB.titleOrderFor(next), "a new cache needs its own order")
	waitBuilt()
	assert.NotNil(t, mediaDB.titleOrderFor(next))
	assert.Nil(t, mediaDB.titleOrderFor(nil))
}

// seedWalkLibrary writes titles over two systems whose slugs follow their
// names, so short queries match many of them.
func seedWalkLibrary(t *testing.T, mediaDB *MediaDB) {
	t.Helper()
	ctx := context.Background()
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'NES', 'NES'), (2, 'SNES', 'SNES')`)
	require.NoError(t, err)
	words := []string{"alpha", "Alpha", "bravo", "Charlie", "charlie", "delta", "Echo", "acme"}
	mediaID := int64(0)
	for i := 1; i <= 2*largeSortedTitles; i++ {
		word := words[i%len(words)]
		name := fmt.Sprintf("%s %d", word, i%97)
		slug := strings.ToLower(word) + strconv.Itoa(i%97)
		system := 1 + i%2
		_, err = tx.ExecContext(ctx,
			`INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (?, ?, ?, ?)`, i, system, slug, name)
		require.NoError(t, err)
		files := 1 + i%3/2
		for f := range files {
			mediaID++
			missing := 0
			if i%13 == 0 && f == 0 {
				missing = 1
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO Media
				(DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, SortName, IsMissing)
				VALUES (?, ?, ?, ?, '/roms/', ?, ?)`,
				mediaID, i, system, fmt.Sprintf("/roms/%s-%d-%d.rom", name, i, f), name, missing)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tx.Commit())
}

// Walking the name order must return the pages the candidate path returns,
// for queries the trigram index cannot narrow, on every page of a cursor.
func TestSearchByNameOrderWalk_MatchesCandidatePath(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedWalkLibrary(t, mediaDB)
	ctx := context.Background()
	db := mediaDB.sql.Load()
	cache, err := buildSlugSearchCache(ctx, db)
	require.NoError(t, err)
	mediaDB.slugSearchCache.Store(cache)
	require.NoError(t, mediaDB.buildTitleOrder(ctx, cache, mediaDB.titleOrderEpoch.Load()))
	order := mediaDB.titleOrder.Load()
	require.NotNil(t, order)

	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snes, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)

	for _, query := range []string{"a", "al", "c", "e", "1", "z"} {
		for _, systems := range [][]systemdefs.System{{*nes, *snes}, {*snes}} {
			for _, sortOrder := range []string{"name-asc", "name-desc"} {
				groups := buildMediaSearchTypeGroups(systems, []string{query})
				require.False(t, mediaSearchGroupsNarrowable(cache, groups), "query %q", query)
				candidates := searchMediaTypeGroupsInCache(cache, groups)

				filters := &database.SearchFilters{Sort: sortOrder, Limit: 25}
				for page := range 4 {
					got, ok, err := searchByNameOrderWalk(ctx, db, cache, order, groups, filters)
					require.NoError(t, err)
					require.True(t, ok)
					want, err := sqlSortedCandidateChunks(ctx, db, candidates, filters)
					require.NoError(t, err)
					require.Equal(t, mediaIDs(want), mediaIDs(got),
						"query %q systems %d %s page %d", query, len(systems), sortOrder, page)
					if len(got) < filters.Limit {
						break
					}
					last := got[len(got)-1]
					filters = &database.SearchFilters{Sort: sortOrder, Limit: 25, SortCursor: &database.SearchCursor{
						Sort: sortOrder, SortValue: last.SortValue, LastID: last.MediaID,
					}}
				}
			}
		}
	}
}

// Publishing a complete cache starts building its name order, a closing
// database starts none, and opening it again allows them.
func TestPrepareTitleOrder_StartsForCompleteCache(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedLargeSortedLibrary(t, mediaDB)

	partial := &SlugSearchCache{}
	mediaDB.slugSearchCache.Store(partial)
	mediaDB.prepareTitleOrder(partial)
	assert.False(t, mediaDB.titleOrderBuilding.Load(), "a partial cache builds nothing")

	complete := &SlugSearchCache{complete: true}
	mediaDB.slugSearchCache.Store(complete)
	mediaDB.prepareTitleOrder(complete)
	mediaDB.titleOrderBuilds.Wait()
	order := mediaDB.titleOrder.Load()
	require.NotNil(t, order)
	assert.Same(t, complete, order.cache)

	mediaDB.titleOrderClosing.Store(true)
	next := &SlugSearchCache{complete: true}
	mediaDB.slugSearchCache.Store(next)
	assert.Nil(t, mediaDB.titleOrderFor(next))
	assert.False(t, mediaDB.titleOrderBuilding.Load(), "a closing database starts no build")
	mediaDB.titleOrderClosing.Store(false)
}

// Through SearchMediaWithFilters, a short query walks the name order and a
// longer one with thousands of candidates reads them by rank, and both return
// the page the candidates give.
func TestSearchMediaWithFilters_NameSortedLargeQueries(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedWalkLibrary(t, mediaDB)
	ctx := context.Background()
	db := mediaDB.sql.Load()
	cache, err := buildSlugSearchCache(ctx, db)
	require.NoError(t, err)
	cache.complete = true
	mediaDB.slugSearchCache.Store(cache)
	mediaDB.prepareTitleOrder(cache)
	mediaDB.titleOrderBuilds.Wait()
	require.NotNil(t, mediaDB.titleOrderFor(cache))

	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snes, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)
	systems := []systemdefs.System{*nes, *snes}

	for _, query := range []string{"a", "alpha"} {
		groups := buildMediaSearchTypeGroups(systems, []string{query})
		candidates := searchMediaTypeGroupsInCache(cache, groups)
		require.Greater(t, len(candidates), sqliteMaxParams, "query %q must not fit one statement", query)
		for _, sortOrder := range []string{"name-asc", "name-desc"} {
			filters := &database.SearchFilters{Systems: systems, Query: query, Sort: sortOrder, Limit: 30}
			got, err := mediaDB.SearchMediaWithFilters(ctx, filters)
			require.NoError(t, err)
			want, err := sqlSortedCandidateChunks(ctx, db, candidates, filters)
			require.NoError(t, err)
			assert.Equal(t, mediaIDs(want), mediaIDs(got), "%q %s", query, sortOrder)
			require.Len(t, got, 30)
		}
	}
}

// A title renamed after a page was read keeps the next page where the cursor
// left it: the ranked read and the walk decline rather than continue from the
// renamed title's new place in the order.
func TestRankedReadsDeclineCursorOfRenamedTitle(t *testing.T) {
	t.Parallel()

	mediaDB, cleanup := setupBrowsePlanTestDB(t)
	t.Cleanup(cleanup)
	seedWalkLibrary(t, mediaDB)
	ctx := context.Background()
	db := mediaDB.sql.Load()
	cache, err := buildSlugSearchCache(ctx, db)
	require.NoError(t, err)
	cache.complete = true
	mediaDB.slugSearchCache.Store(cache)
	require.NoError(t, mediaDB.buildTitleOrder(ctx, cache, mediaDB.titleOrderEpoch.Load()))
	order := mediaDB.titleOrder.Load()
	require.NotNil(t, order)

	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	snes, err := systemdefs.GetSystem("SNES")
	require.NoError(t, err)
	groups := buildMediaSearchTypeGroups([]systemdefs.System{*nes, *snes}, []string{"a"})
	candidates := searchMediaTypeGroupsInCache(cache, groups)

	first := &database.SearchFilters{Sort: "name-asc", Limit: 25}
	page, ok, err := sqlRankedSortedCandidates(ctx, db, order, candidates, first)
	require.NoError(t, err)
	require.True(t, ok)
	last := page[len(page)-1]
	cursor := &database.SearchCursor{Sort: "name-asc", SortValue: last.SortValue, LastID: last.MediaID}

	// Unrenamed, the cursor is placed by its rank.
	_, ok, err = cursorTitleRank(ctx, db, order, cursor)
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = db.ExecContext(ctx, `UPDATE MediaTitles SET Name = 'zzz renamed' WHERE DBID = ?`, last.MediaTitleID)
	require.NoError(t, err)
	require.NoError(t, mediaDB.buildTitleOrder(ctx, cache, mediaDB.titleOrderEpoch.Load()))
	order = mediaDB.titleOrder.Load()

	next := &database.SearchFilters{Sort: "name-asc", Limit: 25, SortCursor: cursor}
	_, ok, err = sqlRankedSortedCandidates(ctx, db, order, candidates, next)
	require.NoError(t, err)
	assert.False(t, ok, "the ranked read declines a renamed cursor title")
	_, ok, err = searchByNameOrderWalk(ctx, db, cache, order, groups, next)
	require.NoError(t, err)
	assert.False(t, ok, "the walk declines it too")

	want, err := sqlSortedCandidateChunks(ctx, db, candidates, next)
	require.NoError(t, err)
	got, err := searchLargeCandidatesSorted(ctx, db, candidates, len(order.byRank), order, next)
	require.NoError(t, err)
	assert.Equal(t, mediaIDs(want), mediaIDs(got), "the next page continues from the stored name")
}

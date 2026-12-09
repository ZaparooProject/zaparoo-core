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
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/rs/zerolog/log"
)

// canNarrow reports whether the trigram index can narrow a query: some word
// has only variants long and rare enough to index.
func (c *SlugSearchCache) canNarrow(variantGroups [][][]byte) bool {
	if len(c.trigramPostings) == 0 {
		return false
	}
	for _, group := range variantGroups {
		narrowable := len(group) > 0
		for _, variant := range group {
			uncapped := false
			for _, t := range extractQueryTrigrams(variant) {
				if !c.trigramCapped[t] {
					uncapped = true
					break
				}
			}
			if !uncapped {
				narrowable = false
				break
			}
		}
		if narrowable {
			return true
		}
	}
	return false
}

// searchByNameOrderWalk answers a name-sorted search the index cannot narrow,
// such as the first letter or two typed into a search box, by walking titles
// in name order and checking each against its slug cache entry until the
// page is full. Such a query matches most of the library; finding every
// match and then sorting them all took more than a second on a MiSTer for a
// page that needs a hundred.
//
// A title matches exactly when SlugSearchCache.Search would nominate it, and
// the rows are read as sqlRankedSortedCandidates reads them, so the page is
// the one that path returns. It reports false when the order cannot place
// the cursor.
func searchByNameOrderWalk(
	ctx context.Context,
	db sqlQueryable,
	cache *SlugSearchCache,
	order *titleNameOrder,
	groups []mediaSearchTypeGroup,
	filters *database.SearchFilters,
) ([]database.SearchResultWithCursor, bool, error) {
	desc := false
	switch filters.Sort {
	case "name-asc":
	case "name-desc":
		desc = true
	default:
		return nil, false, nil
	}
	budget := sqliteMaxParams - titleDBIDQueryParamCount(0, filters)
	if budget <= 0 || filters.Limit <= 0 {
		return nil, false, nil
	}
	started := time.Now()

	groupOf := make(map[int64]int)
	byteGroups := make([][][][]byte, len(groups))
	for gi := range groups {
		ids := make([]string, len(groups[gi].systems))
		for j := range groups[gi].systems {
			ids[j] = groups[gi].systems[j].ID
		}
		for _, sysDBID := range cache.ResolveSystemDBIDs(ids) {
			groupOf[sysDBID] = gi
		}
		byteGroups[gi] = make([][][]byte, len(groups[gi].variantGroups))
		for w, variants := range groups[gi].variantGroups {
			byteGroups[gi][w] = make([][]byte, len(variants))
			for v, variant := range variants {
				byteGroups[gi][w][v] = []byte(variant)
			}
		}
	}

	// Find where the walk starts: the first title of the cursor's name.
	n := len(order.byRank)
	pos, step := 0, 1
	if desc {
		pos, step = n-1, -1
	}
	if c := filters.SortCursor; c != nil {
		r, ok, err := cursorTitleRank(ctx, db, order, c)
		if err != nil || !ok {
			return nil, false, err
		}
		rankAt := func(i int) uint32 { rr, _ := order.rank(order.byRank[i]); return rr }
		if desc {
			pos = sort.Search(n, func(i int) bool { return rankAt(i) > r }) - 1
		} else {
			pos = sort.Search(n, func(i int) bool { return rankAt(i) >= r })
		}
	}

	results := make([]database.SearchResultWithCursor, 0, min(filters.Limit, 100))
	batch := make([]int64, 0, budget)
	batchSize := max(filters.Limit, 1)
	walked := 0
	var lastRank uint32
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		rows, err := sqlSearchMediaRowsByTitleDBIDs(ctx, db, batch, filters.PathPrefix, filters.Tags,
			filters.Letter, nil, filters.SortCursor, filters.Sort, filters.Limit-len(results), false)
		if err != nil {
			return err
		}
		results = append(results, rows...)
		batch = batch[:0]
		batchSize = min(batchSize*2, budget)
		return nil
	}
	for ; pos >= 0 && pos < n && len(results) < filters.Limit; pos += step {
		id := order.byRank[pos]
		r, _ := order.rank(id)
		// A batch ends between names, never inside one.
		if len(batch) >= batchSize && r != lastRank {
			if err := flush(); err != nil {
				return nil, false, err
			}
			if len(results) >= filters.Limit {
				break
			}
		}
		walked++
		idx, ok := order.entry(id)
		if !ok || cache.entryDropped(idx) {
			continue
		}
		gi, ok := groupOf[cache.systemDBIDs[idx]]
		if !ok || !cache.matchesVariantGroups(idx, byteGroups[gi]) {
			continue
		}
		if len(batch) == budget {
			// One name shared by more matching titles than a statement can
			// bind: let the candidate path answer.
			return nil, false, nil
		}
		batch = append(batch, id)
		lastRank = r
	}
	if len(results) < filters.Limit {
		if err := flush(); err != nil {
			return nil, false, err
		}
	}
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return nil, false, err
	}
	log.Debug().
		Str("sort", filters.Sort).
		Int("walked", walked).
		Int("rows", len(results)).
		Dur("duration", time.Since(started)).
		Msg("media search walked name order")
	return results, true, nil
}

// cursorTitleRank is the name rank of the title a search cursor stopped at,
// the point a ranked read continues from. It reports false when the order
// cannot say: the row or its title is gone, the order has not seen the
// title, or the title has been renamed since the page was read. A rename
// moves the title's rank away from the name the cursor holds, and titles
// between the two would be skipped; the SQL cursor paths still continue
// from the stored name.
func cursorTitleRank(
	ctx context.Context, db sqlQueryable, order *titleNameOrder, c *database.SearchCursor,
) (rank uint32, ok bool, err error) {
	var titleDBID int64
	var name string
	err = db.QueryRowContext(ctx, `
		SELECT Media.MediaTitleDBID, MediaTitles.Name
		FROM Media JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE Media.DBID = ?`, c.LastID).Scan(&titleDBID, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("search cursor title: %w", err)
	}
	if sqliteNoCaseCompare(name, c.SortValue) != 0 {
		return 0, false, nil
	}
	rank, ok = order.rank(titleDBID)
	return rank, ok, nil
}

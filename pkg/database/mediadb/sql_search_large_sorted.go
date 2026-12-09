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
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/rs/zerolog/log"
)

// searchLargeCandidatesSorted answers a sorted search whose in-memory title
// candidates are too many to bind in one IN list. Both clients' search boxes
// sort by name, and a one- or two-letter prefix matches thousands of titles,
// so without this every early keystroke fell back to the grouped LIKE query
// and read the whole title table.
//
// With the titles' name order in memory, a name sort reads only the titles
// that lead the page (sqlRankedSortedCandidates). Otherwise which read is
// cheaper depends on how dense the candidates are. Walking the
// sort order and keeping the candidates costs about limit*titles/candidates
// rows and stops when the page is full; looking the candidates up in chunks
// costs one row per candidate. It takes whichever reads fewer rows, and a walk
// that turns out sparser than estimated finishes with the chunks.
//
// The rows are the ones sqlSearchMediaByTitleDBIDsSorted would return if the
// candidates fit in one statement, in the same order.
func searchLargeCandidatesSorted(
	ctx context.Context,
	db sqlQueryable,
	candidateIDs []int64,
	totalTitles int,
	order *titleNameOrder,
	filters *database.SearchFilters,
) ([]database.SearchResultWithCursor, error) {
	if filters.Sort == "" {
		return nil, errors.New("sorted candidate search needs a sort")
	}
	if len(candidateIDs) == 0 || filters.Limit <= 0 {
		return []database.SearchResultWithCursor{}, nil
	}
	started := time.Now()
	strategy := "chunks"
	var results []database.SearchResultWithCursor
	var err error
	ranked := false
	if order != nil {
		results, ranked, err = sqlRankedSortedCandidates(ctx, db, order, candidateIDs, filters)
		if err != nil {
			return nil, err
		}
		if ranked {
			strategy = "ranked"
		}
	}
	expectedWalk := filters.Limit * max(totalTitles, len(candidateIDs)) / len(candidateIDs)
	switch {
	case ranked:
	case expectedWalk*2 < len(candidateIDs):
		strategy = "walk"
		walkLimit := max(largeCandidateScanFloor, expectedWalk*4)
		results, err = sqlWalkSortedCandidates(ctx, db, candidateIDs, filters, walkLimit)
		if errors.Is(err, errSearchCandidateSetTooSparse) {
			strategy = "walk-then-chunks"
			results, err = sqlSortedCandidateChunks(ctx, db, candidateIDs, filters)
		}
	default:
		results, err = sqlSortedCandidateChunks(ctx, db, candidateIDs, filters)
	}
	if err != nil {
		return nil, err
	}
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return nil, err
	}
	log.Debug().
		Str("strategy", strategy).
		Str("sort", filters.Sort).
		Int("candidates", len(candidateIDs)).
		Int("titles", totalTitles).
		Int("rows", len(results)).
		Dur("duration", time.Since(started)).
		Msg("media search sorted large candidate set")
	return results, nil
}

// sqlWalkSortedCandidates reads present media in the requested order and
// keeps the rows whose title is a candidate, stopping when the page is full.
// It gives up with errSearchCandidateSetTooSparse after walkLimit rows.
func sqlWalkSortedCandidates(
	ctx context.Context,
	db sqlQueryable,
	candidateIDs []int64,
	filters *database.SearchFilters,
	walkLimit int,
) ([]database.SearchResultWithCursor, error) {
	candidates := make(map[int64]struct{}, len(candidateIDs))
	for _, id := range candidateIDs {
		candidates[id] = struct{}{}
	}

	query, args, err := sortedCandidateWalkQuery(filters, walkLimit)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to walk sorted search candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]database.SearchResultWithCursor, 0, min(filters.Limit, 100))
	walked := 0
	for rows.Next() {
		walked++
		var r database.SearchResultWithCursor
		if err := rows.Scan(&r.SystemID, &r.Name, &r.Path, &r.MediaID, &r.MediaTitleID,
			&r.DisambiguationTypes, &r.SortValue); err != nil {
			return nil, fmt.Errorf("failed to scan sorted search candidate: %w", err)
		}
		if _, ok := candidates[r.MediaTitleID]; !ok {
			continue
		}
		r.SortMode = filters.Sort
		results = append(results, r)
		if len(results) == filters.Limit {
			return results, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sorted search candidate rows error: %w", err)
	}
	if walked == walkLimit {
		return nil, errSearchCandidateSetTooSparse
	}
	// The walk reached the end of the listing: these are all the rows.
	return results, nil
}

// sortedCandidateWalkQuery reads present media in sort order. The CROSS JOINs
// fix the join order so the outer table is the one whose index holds the
// order: MediaTitles through mediatitles_name_sort_idx for a name sort, Media
// through media_path_idx for a filename sort. Left to itself, with real
// statistics the planner starts from Systems and sorts every title before
// returning the first row.
//
// There is no system filter: the candidates were already scoped to the
// request's systems, and a filter here would only hand the planner that
// other starting point again.
func sortedCandidateWalkQuery(
	filters *database.SearchFilters, walkLimit int,
) (query string, args []any, err error) {
	var from string
	switch filters.Sort {
	case "name-asc", "name-desc":
		from = `FROM MediaTitles
			CROSS JOIN Media ON Media.MediaTitleDBID = MediaTitles.DBID
			CROSS JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID`
	case "filename-asc", "filename-desc":
		from = `FROM Media
			CROSS JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
			CROSS JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID`
	default:
		return "", nil, fmt.Errorf("unsupported search sort %q", filters.Sort)
	}

	// The unary plus keeps the planner off media_missing_idx, which matches
	// nearly every row and would turn the ordered walk back into a sort.
	conditions := []string{"+Media.IsMissing = 0"}
	if c := filters.SortCursor; c != nil {
		if c.Sort != filters.Sort {
			return "", nil, errors.New("search cursor sort does not match request")
		}
		conditions = append(conditions, searchCursorPredicate(filters.Sort))
		args = append(args, searchCursorArgs(c.SortValue, c.LastID)...)
	} else if floor, floorArgs := searchSortFloorCondition(filters.Sort); floor != "" {
		conditions = append(conditions, strings.TrimPrefix(strings.TrimSpace(floor), "AND "))
		args = append(args, floorArgs...)
	}
	if filters.PathPrefix != "" {
		clause, pathArgs := browsePathPrefixCondition("Media.Path", mediaRecursivePathPrefix(filters.PathPrefix))
		conditions = append(conditions, clause)
		args = append(args, pathArgs...)
	}
	tagClauses, tagArgs := buildCandidateTagFilterSQL(filters.Tags)
	conditions = append(conditions, tagClauses...)
	args = append(args, tagArgs...)
	letterClauses, letterArgs := BuildLetterFilterSQL(filters.Letter, "MediaTitles.Name")
	conditions = append(conditions, letterClauses...)
	args = append(args, letterArgs...)
	args = append(args, walkLimit)

	//nolint:gosec // Safe: built from fixed fragments; values are bound
	query = `
		SELECT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID,
			MediaTitles.DBID,
			MediaTitles.DisambiguationTypes,
			` + searchSortExpr(filters.Sort) + ` AS SortValue
		` + from + `
		WHERE ` + strings.Join(conditions, " AND ") + `
		ORDER BY ` + searchSortClause(filters.Sort) + `
		LIMIT ?`
	return query, args, nil
}

// sqlRankedSortedCandidates answers a name sort from the titles' name order:
// it sorts the candidates by rank in memory and reads the leading titles'
// rows in batches until the page is full. Every title sharing a rank goes in
// the same batch, so a batch's rows all sort before the next batch's and the
// page is the batches' rows in turn. A batch starts at a page of titles and
// doubles, so filters that drop rows cost a few more queries, not a scan.
//
// It reports false, having read nothing but the cursor's title, when the
// order cannot place every candidate or the cursor.
func sqlRankedSortedCandidates(
	ctx context.Context,
	db sqlQueryable,
	order *titleNameOrder,
	candidateIDs []int64,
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
	if budget <= 0 {
		return nil, false, nil
	}

	var floor uint32
	if c := filters.SortCursor; c != nil {
		var titleDBID int64
		err := db.QueryRowContext(ctx, `SELECT MediaTitleDBID FROM Media WHERE DBID = ?`, c.LastID).Scan(&titleDBID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("search cursor title: %w", err)
		}
		r, ok := order.rank(titleDBID)
		if !ok {
			return nil, false, nil
		}
		floor = r
	}

	// Rank in the high half and the DBID in the low half, so one integer
	// sort orders the candidates. A descending sort inverts the rank.
	keys := make([]uint64, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		r, ok := order.rank(id)
		if !ok || id <= 0 || id > math.MaxUint32 {
			return nil, false, nil
		}
		if filters.SortCursor != nil && ((!desc && r < floor) || (desc && r > floor)) {
			continue
		}
		if desc {
			r = math.MaxUint32 - r
		}
		keys = append(keys, uint64(r)<<32|uint64(id))
	}
	slices.Sort(keys)

	results := make([]database.SearchResultWithCursor, 0, min(filters.Limit, 100))
	batchSize := max(filters.Limit, 1)
	ids := make([]int64, 0, budget)
	for start := 0; start < len(keys) && len(results) < filters.Limit; {
		end := min(start+batchSize, len(keys))
		for end < len(keys) && keys[end]>>32 == keys[end-1]>>32 {
			end++
		}
		if end-start > budget {
			// Back off to the last whole name that fits one statement.
			end = start + budget
			for end > start && keys[end]>>32 == keys[end-1]>>32 {
				end--
			}
			if end == start {
				// One name shared by more titles than a statement can bind.
				return nil, false, nil
			}
		}
		ids = ids[:0]
		for _, k := range keys[start:end] {
			ids = append(ids, int64(k&math.MaxUint32)) //nolint:gosec // the low half holds a DBID that fit when packed
		}
		rows, err := sqlSearchMediaRowsByTitleDBIDs(ctx, db, ids, filters.PathPrefix, filters.Tags,
			filters.Letter, nil, filters.SortCursor, filters.Sort, filters.Limit-len(results), false)
		if err != nil {
			return nil, false, err
		}
		results = append(results, rows...)
		start = end
		batchSize = min(batchSize*2, budget)
	}
	return results, true, nil
}

// sqlSortedCandidateChunks reads the candidates in chunks that fit SQLite's
// bind limit, takes each chunk's first page in the requested order and merges
// them. Titles are split across chunks whole, so no row appears twice.
func sqlSortedCandidateChunks(
	ctx context.Context,
	db sqlQueryable,
	candidateIDs []int64,
	filters *database.SearchFilters,
) ([]database.SearchResultWithCursor, error) {
	chunkSize := sqliteMaxParams - titleDBIDQueryParamCount(0, filters)
	if chunkSize <= 0 {
		return nil, errors.New("search filters leave no room for candidates")
	}
	var merged []database.SearchResultWithCursor
	for chunk := range slices.Chunk(candidateIDs, chunkSize) {
		rows, err := sqlSearchMediaRowsByTitleDBIDs(ctx, db, chunk, filters.PathPrefix, filters.Tags,
			filters.Letter, nil, filters.SortCursor, filters.Sort, filters.Limit, false)
		if err != nil {
			return nil, err
		}
		merged = append(merged, rows...)
	}
	slices.SortFunc(merged, func(a, b database.SearchResultWithCursor) int {
		return CompareSearchResults(&a, &b, filters.Sort)
	})
	if len(merged) > filters.Limit {
		merged = merged[:filters.Limit]
	}
	return merged, nil
}

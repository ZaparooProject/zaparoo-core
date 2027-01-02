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
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/require"
)

const browseBenchRows = 1000

func BenchmarkBrowseSortIndexCreate_239k(b *testing.B) {
	const rows = 239_000

	for _, tc := range []struct {
		name string
		ddl  string
	}{
		{
			name: "binary",
			ddl:  "CREATE INDEX idx_media_browse_sort ON Media(ParentDir, IsMissing, SortName, DBID)",
		},
		{
			name: "natural",
			ddl: "CREATE INDEX idx_media_browse_sort ON Media(ParentDir, IsMissing, SortName COLLATE " +
				browseTitleCollationName + ", DBID)",
		},
	} {
		b.Run(tc.name, func(b *testing.B) {
			mediaDB, cleanup := setupBrowseBenchMediaDB(b)
			defer cleanup()
			require.NoError(b, dropBrowseSortIndex(mediaDB))
			seedBrowseSortIndexBenchmark(b, mediaDB, rows)
			b.ReportMetric(rows, "rows")
			b.ResetTimer()

			for b.Loop() {
				b.StopTimer()
				require.NoError(b, dropBrowseSortIndex(mediaDB))
				b.StartTimer()
				_, err := mediaDB.sql.Load().ExecContext(context.Background(), tc.ddl)
				require.NoError(b, err)
			}
		})
	}
}

func dropBrowseSortIndex(mediaDB *MediaDB) error {
	_, err := mediaDB.sql.Load().ExecContext(context.Background(), "DROP INDEX IF EXISTS idx_media_browse_sort")
	if err != nil {
		return fmt.Errorf("drop browse sort benchmark index: %w", err)
	}
	return nil
}

func seedBrowseSortIndexBenchmark(b *testing.B, mediaDB *MediaDB, rows int) {
	b.Helper()
	ctx := context.Background()
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(b, err)
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'Bench', 'Bench');
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (1, 1, 'bench', 'Bench');
	`)
	require.NoError(b, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO Media (MediaTitleDBID, SystemDBID, Path, ParentDir, SortName)
		VALUES (1, 1, ?, ?, ?)
	`)
	require.NoError(b, err)
	defer func() { require.NoError(b, stmt.Close()) }()

	for i := range rows {
		shuffled := (i * 104729) % rows
		parentDir := fmt.Sprintf("/roms/system-%03d/", i%96)
		name := fmt.Sprintf("Game: Variant %d! Disc %d", shuffled, i%12)
		path := fmt.Sprintf("%sgame-%06d.rom", parentDir, i)
		_, err = stmt.ExecContext(ctx, path, parentDir, name)
		require.NoError(b, err)
	}
	require.NoError(b, tx.Commit())
}

func BenchmarkBrowseFiles_TagAttach_100(b *testing.B) {
	benchBrowseFilesTagAttach(b, "no-tags", false)
	benchBrowseFilesTagAttach(b, "with-tags", true)
}

func benchBrowseFilesTagAttach(b *testing.B, name string, withTags bool) {
	b.Helper()
	b.Run(name, func(b *testing.B) {
		b.ReportAllocs()
		ctx := context.Background()
		mediaDB, cleanup := setupBrowseBenchMediaDB(b)
		defer cleanup()
		parentDir := seedBenchBrowseDB(b, mediaDB, browseBenchRows, withTags)

		opts := &database.BrowseFilesOptions{PathPrefix: parentDir, Limit: 100}
		b.ResetTimer()
		for b.Loop() {
			results, err := mediaDB.BrowseFiles(ctx, opts)
			if err != nil {
				b.Fatal(err)
			}
			if len(results) != 100 {
				b.Fatalf("expected 100 results, got %d", len(results))
			}
		}
	})
}

// BenchmarkCoverFlags_Attach measures fetchAndAttachCoverFlags for a browse page
// whose covers are title-scoped (the common case: scrapers store artwork at the
// title level). Results carry MediaTitleID as the production callers populate it,
// so this measures the cover query itself rather than the backfill fallback.
func BenchmarkCoverFlags_Attach(b *testing.B) {
	for _, page := range []int{100, 500} {
		b.Run(fmt.Sprintf("title-scope-%d", page), func(b *testing.B) {
			b.ReportAllocs()
			ctx := context.Background()
			mediaDB, cleanup := setupBrowseBenchMediaDB(b)
			defer cleanup()
			mediaIDs := seedBenchCoverFlagsDB(b, mediaDB, page)

			results := make([]database.SearchResultWithCursor, len(mediaIDs))
			for i, id := range mediaIDs {
				// One media per title in the seeder, so titleID == mediaID.
				results[i] = database.SearchResultWithCursor{MediaID: id, MediaTitleID: id}
			}
			// Warm the per-handle image property tag cache so the benchmark
			// measures the cover query, not the one-off tag lookup.
			require.NoError(b, fetchAndAttachCoverFlags(ctx, mediaDB.sql.Load(), results))

			b.ResetTimer()
			for b.Loop() {
				if err := fetchAndAttachCoverFlags(ctx, mediaDB.sql.Load(), results); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// seedBenchCoverFlagsDB inserts `rows` titles, one media each, and a title-scope
// image-boxart property per title. Returns the media DBIDs in insertion order.
func seedBenchCoverFlagsDB(b *testing.B, mediaDB *MediaDB, rows int) []int64 {
	b.Helper()
	ctx := context.Background()
	parentDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "cover")) + "/"
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(b, err)
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'Bench', 'Bench');
		INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES (900, 'property', 0);
		INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES (901, 900, 'image-boxart');
	`)
	require.NoError(b, err)

	titleStmt, err := tx.PrepareContext(ctx,
		`INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (?, 1, ?, ?)`)
	require.NoError(b, err)
	defer func() { require.NoError(b, titleStmt.Close()) }()

	mediaStmt, err := tx.PrepareContext(ctx,
		`INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, SortName) VALUES (?, ?, 1, ?, ?, ?)`)
	require.NoError(b, err)
	defer func() { require.NoError(b, mediaStmt.Close()) }()

	propStmt, err := tx.PrepareContext(ctx,
		`INSERT INTO MediaTitleProperties (MediaTitleDBID, TypeTagDBID, Text) VALUES (?, 901, ?)`)
	require.NoError(b, err)
	defer func() { require.NoError(b, propStmt.Close()) }()

	mediaIDs := make([]int64, 0, rows)
	for i := 1; i <= rows; i++ {
		id := int64(i)
		slug := fmt.Sprintf("cover-game-%05d", i)
		name := fmt.Sprintf("Cover Game %05d", i)
		path := filepath.ToSlash(filepath.Join(parentDir, fmt.Sprintf("cover-game-%05d", i), "game.chd"))
		_, err = titleStmt.ExecContext(ctx, id, slug, name)
		require.NoError(b, err)
		_, err = mediaStmt.ExecContext(ctx, id, id, path, parentDir, name)
		require.NoError(b, err)
		_, err = propStmt.ExecContext(ctx, id, fmt.Sprintf("art/%05d.png", i))
		require.NoError(b, err)
		mediaIDs = append(mediaIDs, id)
	}

	require.NoError(b, tx.Commit())
	return mediaIDs
}

// BenchmarkBrowseFilesDeepPage measures the cost of a page late in a large flat
// folder against a page at its start.
//
// This is the #1460 shape: a system folder holding thousands of files directly,
// paged a visual page at a time. If the keyset predicate is not something the
// planner can turn into an index range, a page starts at the top of the folder
// and filters forward, so the deep page costs proportionally more than the
// first one and walking the folder is quadratic in its size. The two sub-cases
// are the same statement over the same data, differing only in how far in the
// cursor sits, so the ratio between them is the thing to watch.
func BenchmarkBrowseFilesDeepPage(b *testing.B) {
	const (
		rows     = 7000
		pageSize = 6
	)

	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	parentDir := seedBenchBrowseDB(b, mediaDB, rows, false)
	require.NoError(b, sqlAnalyze(ctx, mediaDB.sql.Load()))

	// The cursor a client holds at each depth, taken from a real page walk so
	// the values are the ones production would carry.
	cursorAt := func(offset int) *database.BrowseCursor {
		var cursor *database.BrowseCursor
		for read := 0; read < offset; read += pageSize {
			page, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{
				PathPrefix: parentDir,
				Cursor:     cursor,
				Limit:      pageSize,
				Sort:       "name-asc",
			})
			require.NoError(b, err)
			require.NotEmpty(b, page)
			last := page[len(page)-1]
			cursor = &database.BrowseCursor{
				SortValue: last.SortValue,
				SortMode:  last.SortMode,
				LastID:    last.MediaID,
			}
		}
		return cursor
	}

	for _, tc := range []struct {
		name   string
		offset int
	}{
		{"page_2", pageSize},
		{"page_1000", rows - 2*pageSize},
	} {
		cursor := cursorAt(tc.offset)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ReportMetric(float64(rows), "folder_files")
			for b.Loop() {
				page, err := mediaDB.BrowseFiles(ctx, &database.BrowseFilesOptions{
					PathPrefix: parentDir,
					Cursor:     cursor,
					Limit:      pageSize,
					Sort:       "name-asc",
				})
				require.NoError(b, err)
				require.Len(b, page, pageSize)
			}
		})
	}
}

// BenchmarkBrowseOverlayFileCount_LargeRoute measures what #1398 paid to count
// the files in a system's root.
//
// "merge" is the statement a one-route overlay used to run: rank every direct
// file in the route by filename, probe higher-priority routes per candidate, and
// re-join Media to re-check IsMissing. "collapsed" is what a one-route overlay
// runs now, a summed BrowseDirCounts self row. Both are measured against the
// same seeded route so the difference is the statement and not the data.
func BenchmarkBrowseOverlayFileCount_LargeRoute(b *testing.B) {
	const rows = 20_000

	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	parentDir := seedBenchBrowseDB(b, mediaDB, rows, false)
	require.NoError(b, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))
	sqlDB := mediaDB.sql.Load()

	overlay := &database.BrowseOverlay{Sources: []database.BrowseSource{
		{PathPrefix: parentDir, IncludeDirs: true},
	}}
	opts := database.BrowseFileCountOptions{Overlay: overlay}

	b.Run("merge", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "route_files")
		for b.Loop() {
			count, err := sqlBrowseOverlayFileCount(ctx, sqlDB, opts)
			require.NoError(b, err)
			require.Equal(b, rows, count)
		}
	})

	b.Run("collapsed", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "route_files")
		for b.Loop() {
			count, err := sqlBrowseFileCount(ctx, sqlDB, opts)
			require.NoError(b, err)
			require.Equal(b, rows, count)
		}
	})
}

// BenchmarkBrowseOverlayMerge_TwoRoutes measures the merged root a one-route
// collapse cannot help: a system whose media sits under two roots still has to
// resolve one row per filename across them.
//
// The large route is second, which is the order MiSTer produces when the library
// is on the SD card and a few games are on USB, and the order that makes the
// merge pay a probe for every row it reads.
func BenchmarkBrowseOverlayMerge_TwoRoutes(b *testing.B) {
	const rows = 20_000

	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	parentDir := seedBenchBrowseDB(b, mediaDB, rows, false)
	small := seedBenchSecondRoute(b, mediaDB, 3)
	require.NoError(b, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))
	sqlDB := mediaDB.sql.Load()

	overlay := &database.BrowseOverlay{Sources: []database.BrowseSource{
		{PathPrefix: small, IncludeDirs: true},
		{PathPrefix: parentDir, IncludeDirs: true},
	}}

	b.Run("count", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "route_files")
		for b.Loop() {
			count, err := sqlBrowseFileCount(ctx, sqlDB,
				database.BrowseFileCountOptions{Overlay: overlay})
			require.NoError(b, err)
			require.Equal(b, rows+3, count)
		}
	})

	b.Run("files", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "route_files")
		for b.Loop() {
			files, err := sqlBrowseFiles(ctx, sqlDB,
				&database.BrowseFilesOptions{Overlay: overlay, Limit: 26})
			require.NoError(b, err)
			require.Len(b, files, 26)
		}
	})
}

// BenchmarkBrowseOverlayDeepPage is BenchmarkBrowseFilesDeepPage for a merged
// system root, which is the view a frontend opens a system into and the one
// #1460 was reported against. Each route seeks separately, so a keyset the
// planner cannot use as an index range costs the deep page every row of every
// route before it.
func BenchmarkBrowseOverlayDeepPage(b *testing.B) {
	const (
		rows     = 7000
		pageSize = 6
	)

	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	large := seedBenchBrowseDB(b, mediaDB, rows, false)
	small := seedBenchSecondRoute(b, mediaDB, 3)
	require.NoError(b, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))
	require.NoError(b, sqlAnalyze(ctx, mediaDB.sql.Load()))
	sqlDB := mediaDB.sql.Load()

	overlay := &database.BrowseOverlay{Sources: []database.BrowseSource{
		{PathPrefix: small, IncludeDirs: true},
		{PathPrefix: large, IncludeDirs: true},
	}}

	cursorAt := func(offset int) *database.BrowseCursor {
		var cursor *database.BrowseCursor
		for read := 0; read < offset; read += pageSize {
			page, err := sqlBrowseFiles(ctx, sqlDB, &database.BrowseFilesOptions{
				Overlay: overlay,
				Cursor:  cursor,
				Limit:   pageSize,
			})
			require.NoError(b, err)
			require.NotEmpty(b, page)
			last := page[len(page)-1]
			cursor = &database.BrowseCursor{
				SortValue: last.SortValue,
				SortMode:  last.SortMode,
				LastID:    last.MediaID,
			}
		}
		return cursor
	}

	for _, tc := range []struct {
		name   string
		offset int
	}{
		{"page_2", pageSize},
		{"page_1000", rows - 2*pageSize},
	} {
		cursor := cursorAt(tc.offset)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ReportMetric(float64(rows), "route_files")
			for b.Loop() {
				page, err := sqlBrowseFiles(ctx, sqlDB, &database.BrowseFilesOptions{
					Overlay: overlay,
					Cursor:  cursor,
					Limit:   pageSize,
				})
				require.NoError(b, err)
				require.Len(b, page, pageSize)
			}
		})
	}
}

// BenchmarkBrowsePositionLastPage measures what a position request costs at the
// far end of a folder, where both a row OFFSET and an anchor's count are at their
// most expensive: the OFFSET read of the last page, and the lookup of the listing's
// last row. It covers one route and a two-route merge.
func BenchmarkBrowsePositionLastPage(b *testing.B) {
	const pageSize = 50

	ctx := context.Background()
	for _, rows := range []int{7000, 50000} {
		mediaDB, cleanup := setupBrowseBenchMediaDB(b)
		large := seedBenchBrowseDB(b, mediaDB, rows, false)
		small := seedBenchSecondRoute(b, mediaDB, 3)
		require.NoError(b, sqlPopulateBrowseCache(ctx, mediaDB.sql.Load()))
		require.NoError(b, sqlAnalyze(ctx, mediaDB.sql.Load()))
		sqlDB := mediaDB.sql.Load()

		overlay := &database.BrowseOverlay{Sources: []database.BrowseSource{
			{PathPrefix: small, IncludeDirs: true},
			{PathPrefix: large, IncludeDirs: true},
		}}

		for _, tc := range []struct {
			overlay *database.BrowseOverlay
			name    string
			prefix  string
			total   int
		}{
			{name: "single", prefix: large, total: rows},
			{name: "merged", overlay: overlay, total: rows + 3},
		} {
			fileOpts := func() *database.BrowseFilesOptions {
				return &database.BrowseFilesOptions{
					Overlay:    tc.overlay,
					PathPrefix: tc.prefix,
					Limit:      pageSize,
					Offset:     tc.total - pageSize,
				}
			}
			lastPage, err := sqlBrowseFiles(ctx, sqlDB, fileOpts())
			require.NoError(b, err)
			require.Len(b, lastPage, pageSize)
			anchor := &database.BrowseAnchorOptions{
				Overlay:    tc.overlay,
				PathPrefix: tc.prefix,
				Path:       lastPage[pageSize-1].Path,
			}

			b.Run(fmt.Sprintf("%s/files_%d/offset", tc.name, rows), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					page, pageErr := sqlBrowseFiles(ctx, sqlDB, fileOpts())
					require.NoError(b, pageErr)
					require.Len(b, page, pageSize)
				}
			})
			b.Run(fmt.Sprintf("%s/files_%d/anchor", tc.name, rows), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					result, anchorErr := sqlBrowseAnchorPosition(ctx, sqlDB, anchor)
					require.NoError(b, anchorErr)
					require.True(b, result.Found)
					require.Equal(b, tc.total-1, result.Position)
				}
			})
		}
		cleanup()
	}
}

// seedBenchSecondRoute adds a small second route for the same system, so the
// merge has something to resolve names against.
func seedBenchSecondRoute(b *testing.B, mediaDB *MediaDB, rows int) string {
	b.Helper()
	ctx := context.Background()
	parentDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "bench2")) + "/"
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(b, err)
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO Media (MediaTitleDBID, SystemDBID, Path, ParentDir, SortName)
		VALUES (1, 1, ?, ?, ?)
	`)
	require.NoError(b, err)
	defer func() { require.NoError(b, stmt.Close()) }()

	for i := range rows {
		name := fmt.Sprintf("second-%04d", i)
		_, err = stmt.ExecContext(ctx, parentDir+name+".rom", parentDir, name)
		require.NoError(b, err)
	}
	require.NoError(b, tx.Commit())
	return parentDir
}

func setupBrowseBenchMediaDB(b *testing.B) (mediaDB *MediaDB, cleanup func()) {
	b.Helper()
	tempDir, err := os.MkdirTemp("", "zaparoo-browse-bench-mediadb-*")
	require.NoError(b, err)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: tempDir})

	mediaDB, err = OpenMediaDB(context.Background(), mockPlatform)
	require.NoError(b, err)
	// Browse benchmarks model a database after media update has run the
	// secondary-index creation phase.
	require.NoError(b, mediaDB.CreateSecondaryIndexes())
	cleanup = func() {
		if mediaDB != nil {
			_ = mediaDB.Close()
		}
		_ = os.RemoveAll(tempDir)
	}
	return mediaDB, cleanup
}

func seedBenchBrowseDB(b *testing.B, mediaDB *MediaDB, rows int, withTags bool) string {
	b.Helper()
	ctx := context.Background()
	parentDir := filepath.ToSlash(filepath.Join(string(filepath.Separator), "roms", "bench")) + "/"
	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(b, err)
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'Bench', 'Bench');
		INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES
			(1, 'user', 0),
			(2, 'genre', 0),
			(3, 'year', 1),
			(4, 'developer', 1);
		INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES
			(1, 1, 'favorite'),
			(2, 2, 'action'),
			(3, 2, 'arcade'),
			(4, 3, '1990'),
			(5, 3, '1991'),
			(6, 4, 'bench-dev');
	`)
	require.NoError(b, err)

	titleStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (?, 1, ?, ?)
	`)
	require.NoError(b, err)
	defer func() { require.NoError(b, titleStmt.Close()) }()

	mediaStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, SortName) VALUES (?, ?, 1, ?, ?, ?)
	`)
	require.NoError(b, err)
	defer func() { require.NoError(b, mediaStmt.Close()) }()

	mediaTagStmt, err := tx.PrepareContext(ctx, `INSERT INTO MediaTags (MediaDBID, TagDBID) VALUES (?, ?)`)
	require.NoError(b, err)
	defer func() { require.NoError(b, mediaTagStmt.Close()) }()

	titleTagStmt, err := tx.PrepareContext(ctx, `INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)`)
	require.NoError(b, err)
	defer func() { require.NoError(b, titleTagStmt.Close()) }()

	for i := 1; i <= rows; i++ {
		mediaID := int64(i)
		slug := fmt.Sprintf("browse-game-%05d", i)
		name := fmt.Sprintf("Browse Game %05d", i)
		path := filepath.ToSlash(filepath.Join(parentDir, fmt.Sprintf("browse-game-%05d.zip", i)))
		_, err = titleStmt.ExecContext(ctx, mediaID, slug, name)
		require.NoError(b, err)
		_, err = mediaStmt.ExecContext(ctx, mediaID, mediaID, path, parentDir, name)
		require.NoError(b, err)
		if !withTags {
			continue
		}
		if i%10 == 0 {
			_, err = mediaTagStmt.ExecContext(ctx, mediaID, int64(1))
			require.NoError(b, err)
		}
		_, err = mediaTagStmt.ExecContext(ctx, mediaID, int64(2+i%2))
		require.NoError(b, err)
		_, err = titleTagStmt.ExecContext(ctx, mediaID, int64(4+i%2))
		require.NoError(b, err)
		_, err = titleTagStmt.ExecContext(ctx, mediaID, int64(6))
		require.NoError(b, err)
	}

	require.NoError(b, tx.Commit())
	return parentDir
}

// BenchmarkBrowseTitles reads a whole recursive listing, which is what the
// first page of a flat tag-filtered list costs, and then one page of its rows.
func BenchmarkBrowseTitles(b *testing.B) {
	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	parentDir := seedBenchBrowseDB(b, mediaDB, 30_000, true)
	system := []systemdefs.System{{ID: "Bench"}}
	tag := func(tagType, value string, operator zapscript.TagOperator) []zapscript.TagFilter {
		return []zapscript.TagFilter{{Type: tagType, Value: value, Operator: operator}}
	}
	for _, bench := range []struct {
		name string
		opts database.BrowseTitlesOptions
	}{
		{"system/file-tag", database.BrowseTitlesOptions{
			Systems: system, Tags: tag("user", "favorite", zapscript.TagOperatorAND),
		}},
		{"system/title-tag", database.BrowseTitlesOptions{
			Systems: system, Tags: tag("year", "1990", zapscript.TagOperatorAND),
		}},
		{"system/excluded", database.BrowseTitlesOptions{
			Systems: system, Tags: tag("user", "favorite", zapscript.TagOperatorNOT),
		}},
		{"folder/file-tag", database.BrowseTitlesOptions{
			Systems: system, PathPrefix: parentDir, Tags: tag("user", "favorite", zapscript.TagOperatorAND),
		}},
	} {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				listing, err := mediaDB.BrowseTitles(ctx, &bench.opts)
				if err != nil || len(listing.TitleDBIDs) == 0 {
					b.Fatalf("listing: %v", err)
				}
			}
		})
	}
	b.Run("page", func(b *testing.B) {
		opts := &database.BrowseTitlesOptions{Systems: system, Tags: tag("year", "1990", zapscript.TagOperatorAND)}
		listing, err := mediaDB.BrowseTitles(ctx, opts)
		require.NoError(b, err)
		middle := len(listing.TitleDBIDs) / 2
		b.ReportAllocs()
		for b.Loop() {
			groups, pageErr := mediaDB.BrowseTitleGroups(ctx, listing, middle, middle+100)
			if pageErr != nil || len(groups) != 100 {
				b.Fatalf("page: %v", pageErr)
			}
		}
	})
}

// BenchmarkBrowseCacheRefresh_GrowingTable reproduces the mid-scan refresh
// pattern of a long index: each system is refreshed once, in order, against a
// BrowseDirs table that already holds every earlier system's dirs. The reported
// time is the whole sweep, so a refresh whose cost tracks total table size shows
// up as super-linear growth in systems rather than a constant per-system cost.
func BenchmarkBrowseCacheRefresh_GrowingTable(b *testing.B) {
	for _, systems := range []int{32, 128} {
		b.Run(fmt.Sprintf("systems-%d", systems), func(b *testing.B) {
			b.ReportAllocs()
			ctx := context.Background()
			for b.Loop() {
				b.StopTimer()
				mediaDB, cleanup := setupBrowseBenchMediaDB(b)
				systemIDs := seedBenchBrowseCacheSystems(b, mediaDB, systems)
				b.StartTimer()

				for _, systemID := range systemIDs {
					if err := mediaDB.PopulateBrowseCacheForSystems(ctx, []string{systemID}); err != nil {
						b.Fatal(err)
					}
				}

				b.StopTimer()
				cleanup()
				b.StartTimer()
			}
		})
	}
}

// seedBenchBrowseCacheSystems gives each system its own dir subtree under a
// shared ancestor, so every refresh both reuses existing dirs and adds new ones.
func seedBenchBrowseCacheSystems(b *testing.B, mediaDB *MediaDB, systems int) []string {
	b.Helper()
	ctx := context.Background()
	const dirsPerSystem = 20
	const filesPerDir = 5

	tx, err := mediaDB.sql.Load().BeginTx(ctx, nil)
	require.NoError(b, err)
	defer func() { _ = tx.Rollback() }()

	systemIDs := make([]string, 0, systems)
	for s := 1; s <= systems; s++ {
		systemID := fmt.Sprintf("BenchSys%03d", s)
		systemIDs = append(systemIDs, systemID)
		_, err = tx.ExecContext(ctx,
			"INSERT INTO Systems (DBID, SystemID, Name) VALUES (?, ?, ?)", s, systemID, systemID)
		require.NoError(b, err)
		_, err = tx.ExecContext(ctx,
			"INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name) VALUES (?, ?, ?, ?)",
			s, s, fmt.Sprintf("bench-title-%03d", s), systemID)
		require.NoError(b, err)

		for d := range dirsPerSystem {
			dir := fmt.Sprintf("/roms/shared/sys%03d/dir%02d/", s, d)
			for f := range filesPerDir {
				_, err = tx.ExecContext(ctx, `
					INSERT INTO Media (SystemDBID, MediaTitleDBID, Path, ParentDir, SortName, IsMissing)
					VALUES (?, ?, ?, ?, ?, 0)`,
					s, s, fmt.Sprintf("%sgame%02d.rom", dir, f), dir, fmt.Sprintf("game%02d", f))
				require.NoError(b, err)
			}
		}
	}
	require.NoError(b, tx.Commit())
	return systemIDs
}

// BenchmarkBrowseIndexFacet measures the letter rail on a large flat folder,
// the shape #1460 reported. The facet reads the whole partition by design, so
// it is the one browse statement that cannot be made page-sized; what it can
// avoid is doing that read three times over.
func BenchmarkBrowseIndexFacet(b *testing.B) {
	const rows = 7000

	ctx := context.Background()
	mediaDB, cleanup := setupBrowseBenchMediaDB(b)
	defer cleanup()
	parentDir := seedBenchBrowseDB(b, mediaDB, rows, false)
	require.NoError(b, sqlAnalyze(ctx, mediaDB.sql.Load()))
	sqlDB := mediaDB.sql.Load()

	b.Run("single_directory", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "folder_files")
		for b.Loop() {
			result, err := sqlBrowseIndex(ctx, sqlDB, &database.BrowseIndexOptions{
				PathPrefix: parentDir,
			})
			require.NoError(b, err)
			require.NotEmpty(b, result.Buckets)
		}
	})

	small := seedBenchSecondRoute(b, mediaDB, 3)
	require.NoError(b, sqlPopulateBrowseCache(ctx, sqlDB))
	overlay := &database.BrowseOverlay{Sources: []database.BrowseSource{
		{PathPrefix: small, IncludeDirs: true},
		{PathPrefix: parentDir, IncludeDirs: true},
	}}

	b.Run("merged_root", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(rows, "route_files")
		for b.Loop() {
			result, err := sqlBrowseIndex(ctx, sqlDB, &database.BrowseIndexOptions{
				Overlay: overlay,
			})
			require.NoError(b, err)
			require.NotEmpty(b, result.Buckets)
		}
	})
}

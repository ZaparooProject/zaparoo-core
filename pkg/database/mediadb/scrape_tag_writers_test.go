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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type scrapeApplyFunc func(ctx context.Context, db *MediaDB, target database.ScrapeWriteTarget) error

// scrapeApplyPaths runs a test through the single and the batch write path,
// which claim tags through different tag writers.
var scrapeApplyPaths = map[string]scrapeApplyFunc{
	"single": func(ctx context.Context, db *MediaDB, target database.ScrapeWriteTarget) error {
		return db.ApplyScrapeResult(ctx, target.MediaDBID, target.MediaTitleDBID, target.Write)
	},
	"batch": func(ctx context.Context, db *MediaDB, target database.ScrapeWriteTarget) error {
		return db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{target})
	},
}

func region(value string) database.TagInfo { return database.TagInfo{Type: "region", Tag: value} }

func genre(value string) database.TagInfo { return database.TagInfo{Type: "genre", Tag: value} }

func claimTarget(
	mediaID, titleID int64, source string, mediaTags, titleTags []database.TagInfo,
) database.ScrapeWriteTarget {
	return database.ScrapeWriteTarget{
		MediaDBID: mediaID, MediaTitleDBID: titleID,
		Write: &database.ScrapeWrite{
			Sentinel:  database.TagInfo{Type: "scraper." + source, Tag: "scraped"},
			TagSource: source,
			MediaTags: mediaTags,
			TitleTags: titleTags,
		},
	}
}

func linkedMediaTags(t *testing.T, db *MediaDB, mediaID int64) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT tt.Type || ':' || t.Tag FROM MediaTags mt
		JOIN Tags t ON t.DBID = mt.TagDBID JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE mt.MediaDBID = ? AND tt.Type NOT LIKE 'scraper%' ORDER BY 1`, mediaID)
}

func linkedTitleTags(t *testing.T, db *MediaDB, titleID int64) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT tt.Type || ':' || t.Tag FROM MediaTitleTags x
		JOIN Tags t ON t.DBID = x.TagDBID JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE x.MediaTitleDBID = ? ORDER BY 1`, titleID)
}

func queryStrings(t *testing.T, db *MediaDB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.sql.Load().QueryContext(context.Background(), query, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestScrapeTagClaims_WithdrawsWhatTheSourceNoLongerReports(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test",
				[]database.TagInfo{region("us"), region("eu")},
				[]database.TagInfo{genre("puzzle"), genre("action")})))
			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test",
				[]database.TagInfo{region("us")},
				[]database.TagInfo{genre("puzzle")})))

			assert.Equal(t, []string{"region:us"}, linkedMediaTags(t, db, 1))
			assert.Equal(t, []string{"genre:puzzle"}, linkedTitleTags(t, db, 1))
			assert.Equal(t, 1, countRows(t, db, "MediaTagWriters"), "the sentinel is never claimed")
			assert.Equal(t, 1, countRows(t, db, "MediaTitleTagWriters"))
		})
	}
}

func TestScrapeTagClaims_KeepsTypesTheWriteDidNotLookAt(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test",
				[]database.TagInfo{region("jp"), genre("action")}, nil)))
			later := claimTarget(1, 1, "test", nil, nil)
			later.Write.KeepMediaTagTypes = []string{"region"}
			require.NoError(t, apply(ctx, db, later))
			assert.Equal(t, []string{"region:jp"}, linkedMediaTags(t, db, 1))

			// The claim survived, so a later write that does look still
			// withdraws it.
			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test", nil, nil)))
			assert.Empty(t, linkedMediaTags(t, db, 1))
		})
	}
}

func TestScrapeTagClaims_KeepRestoresOnlyTheSourcesOwnClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "other", []database.TagInfo{region("jp")}, nil),
	}))
	keeper := claimTarget(1, 1, "test", nil, nil)
	keeper.Write.KeepMediaTagTypes = []string{"region"}
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{keeper}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "other", nil, nil),
	}))
	assert.Empty(t, linkedMediaTags(t, db, 1), "keeping never claims another source's tag")
}

func TestScrapeTagClaims_SameExclusiveValueKeepsEveryClaim(t *testing.T) {
	t.Parallel()
	year := []database.TagInfo{{Type: "year", Tag: "1990"}}
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()
			_, err := db.sql.Load().ExecContext(ctx,
				`INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES (20, 'year', 1)`)
			require.NoError(t, err)

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "first", nil, year)))
			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "second", nil, year)))
			assert.Equal(t, 2, countRows(t, db, "MediaTitleTagWriters"))

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "second", nil, nil)))
			assert.Equal(t, []string{"year:1990"}, linkedTitleTags(t, db, 1),
				"the first source still reports the year")

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "first", nil, nil)))
			assert.Empty(t, linkedTitleTags(t, db, 1))
		})
	}
}

func TestScrapeTagClaims_KeepsTagsAnotherSourceClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	both := []database.TagInfo{region("us"), region("eu")}
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "first", both, []database.TagInfo{genre("action")}),
		claimTarget(1, 1, "second", both, []database.TagInfo{genre("action")}),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "first", []database.TagInfo{region("us")}, nil),
	}))
	assert.Equal(t, []string{"region:eu", "region:us"}, linkedMediaTags(t, db, 1))
	assert.Equal(t, []string{"genre:action"}, linkedTitleTags(t, db, 1))

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "second", []database.TagInfo{region("us")}, nil),
	}))
	assert.Equal(t, []string{"region:us"}, linkedMediaTags(t, db, 1))
	assert.Empty(t, linkedTitleTags(t, db, 1))
}

func TestScrapeTagClaims_NeverWithdrawsUnclaimedLinks(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// A scanner link, a scrape from before claims were recorded and a title
	// tag from elsewhere.
	_, err := db.sql.Load().ExecContext(ctx, `
		INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES (10, 'region', 0), (11, 'genre', 0);
		INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES (10, 10, 'jp'), (11, 10, 'eu'), (12, 11, 'sports');
		INSERT INTO MediaTags (MediaDBID, TagDBID, Scraped) VALUES (1, 10, 0), (1, 11, 1);
		INSERT INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (1, 12);`)
	require.NoError(t, err)

	all := []database.TagInfo{region("jp"), region("eu"), region("us")}
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "test", all, []database.TagInfo{genre("sports")}),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "test", nil, nil),
	}))

	assert.Equal(t, []string{"region:eu", "region:jp"}, linkedMediaTags(t, db, 1))
	assert.Equal(t, []string{"genre:sports"}, linkedTitleTags(t, db, 1))
}

func TestScrapeTagClaims_NeverWithdrawsAnUnclaimedExclusiveValue(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			// The scanner's link for a one-value type, which the exclusive
			// write replaces with the same value.
			_, err := db.sql.Load().ExecContext(ctx, `
				INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES (10, 'region', 1);
				INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES (10, 10, 'jp');
				INSERT INTO MediaTags (MediaDBID, TagDBID, Scraped) VALUES (1, 10, 0);`)
			require.NoError(t, err)

			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test", []database.TagInfo{region("jp")}, nil)))
			require.NoError(t, apply(ctx, db, claimTarget(1, 1, "test", nil, nil)))

			assert.Equal(t, []string{"region:jp"}, linkedMediaTags(t, db, 1))
		})
	}
}

func TestScrapeTagClaims_TitleClaimsAreKeptPerMediaRow(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// Title 2 has media rows 2 and 3; the source describes it from both.
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(2, 2, "test", nil, []database.TagInfo{genre("action")}),
		claimTarget(3, 2, "test", nil, []database.TagInfo{genre("action")}),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(2, 2, "test", nil, nil),
	}))
	assert.Equal(t, []string{"genre:action"}, linkedTitleTags(t, db, 2), "media row 3 still claims it")

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(3, 2, "test", nil, nil),
	}))
	assert.Empty(t, linkedTitleTags(t, db, 2))
}

func TestScrapeTagClaims_UnclaimedWritesWithdrawNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "test", []database.TagInfo{region("eu")}, []database.TagInfo{genre("action")}),
	}))
	unclaimed := claimTarget(1, 1, "test", nil, nil)
	unclaimed.Write.TagSource = ""
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{unclaimed}))
	fill := claimTarget(1, 1, "test", nil, nil)
	fill.Write.FillMissing = true
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{fill}))

	assert.Equal(t, []string{"region:eu"}, linkedMediaTags(t, db, 1))
	assert.Equal(t, []string{"genre:action"}, linkedTitleTags(t, db, 1))
}

func TestScrapeTagClaims_ManualEditTakesTheTagFromTheSource(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(2, 2, "test", []database.TagInfo{region("eu")}, nil),
		claimTarget(3, 2, "test", []database.TagInfo{region("eu")}, nil),
	}))
	require.NoError(t, db.UpdateMediaTags(ctx, 2, nil, []database.MediaTagRef{{Type: "region", Tag: "eu"}}))
	_, err := db.SetMediaTagMembership(ctx, database.MediaTagRef{Type: "region", Tag: "eu"}, []int64{2, 3})
	require.NoError(t, err)

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(2, 2, "test", nil, nil),
		claimTarget(3, 2, "test", nil, nil),
	}))
	assert.Equal(t, []string{"region:eu"}, linkedMediaTags(t, db, 2))
	assert.Equal(t, []string{"region:eu"}, linkedMediaTags(t, db, 3))
}

func TestScrapeTagClaims_UserFieldTakesTheTypeFromTheSource(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "test", nil, []database.TagInfo{genre("action"), genre("puzzle")}),
	}))
	_, err := db.SyncMediaUserFields(ctx, &database.MediaUserTitleFields{
		TitleDBID: 1,
		Tags:      map[string][]database.MediaUserTagValue{"genre": {{Tag: "action"}}},
	})
	require.NoError(t, err)
	assert.Zero(t, countRows(t, db, "MediaTitleTagWriters"))

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(1, 1, "test", nil, nil),
	}))
	assert.Equal(t, []string{"genre:action"}, linkedTitleTags(t, db, 1))
}

func TestScrapeTagClaims_UnchangedUserFieldStillReleasesClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	userGenre := &database.MediaUserTitleFields{
		TitleDBID: 1,
		Tags:      map[string][]database.MediaUserTagValue{"genre": {{Tag: "action"}}},
	}
	_, err := db.SyncMediaUserFields(ctx, userGenre)
	require.NoError(t, err)
	// A claim on the user's value, with the values and marker already in
	// line, leaves the claim release as the sync's only change.
	_, err = db.sql.Load().ExecContext(ctx, `
		INSERT INTO ScrapeSources (SourceID) VALUES ('test');
		INSERT INTO MediaTitleTagWriters (MediaTitleDBID, TagDBID, SourceDBID, MediaDBID)
		SELECT x.MediaTitleDBID, x.TagDBID, s.DBID, 1
		FROM MediaTitleTags x, ScrapeSources s WHERE x.MediaTitleDBID = 1 AND s.SourceID = 'test'`)
	require.NoError(t, err)
	require.Equal(t, 1, countRows(t, db, "MediaTitleTagWriters"))

	_, err = db.SyncMediaUserFields(ctx, userGenre)
	require.NoError(t, err)
	assert.Zero(t, countRows(t, db, "MediaTitleTagWriters"))
}

func TestScrapeTagClaims_ReplacedLinkDropsItsClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	year := func(v string) []database.TagInfo { return []database.TagInfo{{Type: "year", Tag: v}} }
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(4, 3, "test", year("1990"), year("1990")),
	}))
	// An exclusive type replaces the link; its claim goes with it.
	unclaimed := claimTarget(4, 3, "other", year("1991"), year("1991"))
	unclaimed.Write.TagSource = ""
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{unclaimed}))
	assert.Zero(t, countRows(t, db, "MediaTagWriters"))
	assert.Zero(t, countRows(t, db, "MediaTitleTagWriters"))

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(4, 3, "test", nil, nil),
	}))
	assert.Equal(t, []string{"region:us", "year:1991"}, linkedMediaTags(t, db, 4))
	assert.Equal(t, []string{"year:1991"}, linkedTitleTags(t, db, 3))
}

func TestScrapeTagClaims_WithdrawnRegionRecomputesDisambiguation(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(3, 2, "test", []database.TagInfo{region("eu")}, nil),
	}))
	require.Equal(t, "region", titleDisambiguationTypes(t, db, 2))

	require.NoError(t, db.ApplyScrapeResult(ctx, 3, 2, claimTarget(3, 2, "test", nil, nil).Write))
	assert.Empty(t, titleDisambiguationTypes(t, db, 2))
}

func TestScrapeTagClaims_MaintenanceRemovesClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		claimTarget(2, 2, "test", []database.TagInfo{region("eu")}, []database.TagInfo{genre("action")}),
		claimTarget(3, 2, "test", []database.TagInfo{region("eu")}, []database.TagInfo{genre("action")}),
	}))
	_, err := db.sql.Load().ExecContext(ctx, `UPDATE Media SET IsMissing = 1 WHERE DBID = 3`)
	require.NoError(t, err)
	_, err = sqlCleanMediaOrphans(ctx, db.sql.Load())
	require.NoError(t, err)
	assert.Equal(t, []string{"2"}, queryStrings(t, db, `SELECT DISTINCT MediaDBID FROM MediaTagWriters`))
	assert.Equal(t, []string{"2"}, queryStrings(t, db, `SELECT DISTINCT MediaDBID FROM MediaTitleTagWriters`))

	require.NoError(t, sqlTruncateSystems(ctx, db.sql.Load(), []string{"NES"}))
	assert.Zero(t, countRows(t, db, "MediaTagWriters"))
	assert.Zero(t, countRows(t, db, "MediaTitleTagWriters"))

	var violations int
	require.NoError(t, db.sql.Load().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations))
	assert.Zero(t, violations)
}

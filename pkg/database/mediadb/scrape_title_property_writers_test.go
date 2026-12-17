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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// propTarget is a source-tagged write of title properties, given as
// property value then text.
func propTarget(mediaID, titleID int64, source string, props ...string) database.ScrapeWriteTarget {
	target := claimTarget(mediaID, titleID, source, nil, nil)
	for i := 0; i+1 < len(props); i += 2 {
		target.Write.TitleProps = append(target.Write.TitleProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(tags.TagValue(props[i])), Text: props[i+1],
		})
	}
	return target
}

func titlePropertyTexts(t *testing.T, db *MediaDB, titleID int64) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT t.Tag || '=' || p.Text FROM MediaTitleProperties p
		JOIN Tags t ON t.DBID = p.TypeTagDBID
		WHERE p.MediaTitleDBID = ? AND t.Tag <> ? ORDER BY 1`, titleID, string(tags.TagPropertyUserFields))
}

func TestTitlePropClaims_WithdrawsWhatTheSourceNoLongerReports(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, propTarget(1, 1, "test",
				"trailer", "https://example.com/t", "original-title", "Mario Orig")))
			require.NoError(t, apply(ctx, db, propTarget(1, 1, "test", "trailer", "https://example.com/t")))

			assert.Equal(t, []string{"trailer=https://example.com/t"}, titlePropertyTexts(t, db, 1))
			assert.Equal(t, 1, countRows(t, db, "MediaTitlePropertyWriters"))
		})
	}
}

func TestTitlePropClaims_NeverWithdrawsUnclaimedValues(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScrapeBulkTestDB(t)
			defer cleanup()
			ctx := context.Background()

			// Title 3's description came from before claims were recorded.
			require.NoError(t, apply(ctx, db, propTarget(4, 3, "test", "description", "Stored")))
			require.NoError(t, apply(ctx, db, propTarget(4, 3, "test")))
			assert.Equal(t, []string{"description=Stored"}, titlePropertyTexts(t, db, 3),
				"writing the same value again does not make it the source's")

			require.NoError(t, apply(ctx, db, propTarget(4, 3, "test", "description", "Rewritten")))
			require.NoError(t, apply(ctx, db, propTarget(4, 3, "test")))
			assert.Empty(t, titlePropertyTexts(t, db, 3), "a value the source changed is its own")
		})
	}
}

func TestTitlePropClaims_KeepsWhatAnotherSourceClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(1, 1, "plex", "trailer", "https://example.com/plex"),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(1, 1, "jellyfin", "trailer", "https://example.com/jellyfin"),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(1, 1, "plex")}))
	assert.Equal(t, []string{"trailer=https://example.com/jellyfin"}, titlePropertyTexts(t, db, 1))

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(1, 1, "jellyfin")}))
	assert.Empty(t, titlePropertyTexts(t, db, 1))
}

func TestTitlePropClaims_ClaimsAreKeptPerMediaRow(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(2, 2, "test", "trailer", "https://example.com/z"),
		propTarget(3, 2, "test", "trailer", "https://example.com/z"),
	}))
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(2, 2, "test")}))
	assert.Equal(t, []string{"trailer=https://example.com/z"}, titlePropertyTexts(t, db, 2),
		"the title's other file still reports it")

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(3, 2, "test")}))
	assert.Empty(t, titlePropertyTexts(t, db, 2))
}

func TestTitlePropClaims_FillMissingWithdrawsNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(1, 1, "test", "trailer", "https://example.com/t"),
	}))
	fill := propTarget(1, 1, "test")
	fill.Write.FillMissing = true
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{fill}))
	assert.Equal(t, []string{"trailer=https://example.com/t"}, titlePropertyTexts(t, db, 1))
}

func TestTitlePropClaims_ArtIsNotClaimed(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(1, 1, "test", "image-boxart", "box.png"),
	}))
	assert.Zero(t, countRows(t, db, "MediaTitlePropertyWriters"))
}

func TestTitlePropClaims_UserDescriptionIsNeverWithdrawn(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(1, 1, "test", "description", "Scraped"),
	}))
	edited := "Mine"
	_, err := db.SyncMediaUserFields(ctx, &database.MediaUserTitleFields{TitleDBID: 1, Description: &edited})
	require.NoError(t, err)
	assert.Zero(t, countRows(t, db, "MediaTitlePropertyWriters"), "the edit takes the field from the source")

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(1, 1, "test")}))
	assert.Equal(t, []string{"description=Mine"}, titlePropertyTexts(t, db, 1))
}

func TestTitlePropClaims_MaintenanceRemovesClaims(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(2, 2, "test", "trailer", "https://example.com/z"),
		propTarget(3, 2, "test", "trailer", "https://example.com/z"),
	}))
	_, err := db.sql.Load().ExecContext(ctx, `UPDATE Media SET IsMissing = 1 WHERE DBID = 3`)
	require.NoError(t, err)
	_, err = sqlCleanMediaOrphans(ctx, db.sql.Load())
	require.NoError(t, err)
	assert.Equal(t, []string{"2"}, queryStrings(t, db, `SELECT DISTINCT MediaDBID FROM MediaTitlePropertyWriters`))

	require.NoError(t, sqlTruncateSystems(ctx, db.sql.Load(), []string{"NES"}))
	assert.Zero(t, countRows(t, db, "MediaTitlePropertyWriters"))

	var violations int
	require.NoError(t, db.sql.Load().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations))
	assert.Zero(t, violations)
}

func TestTitlePropClaims_OverriddenSiblingWriteClaimsNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// Title 2's trailer came from before claims were recorded.
	_, err := db.sql.Load().ExecContext(ctx, `
		INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES (20, 3, 'trailer');
		INSERT INTO MediaTitleProperties (MediaTitleDBID, TypeTagDBID, Text) VALUES (2, 20, 'https://example.com/x');`)
	require.NoError(t, err)

	// The batch's last write puts the legacy value back, so the batch
	// changed nothing and the earlier sibling's write was overridden.
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(2, 2, "test", "trailer", "https://example.com/y"),
		propTarget(3, 2, "test", "trailer", "https://example.com/x"),
	}))
	assert.Equal(t, []string{"trailer=https://example.com/x"}, titlePropertyTexts(t, db, 2))
	assert.Zero(t, countRows(t, db, "MediaTitlePropertyWriters"))

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{propTarget(2, 2, "test")}))
	assert.Equal(t, []string{"trailer=https://example.com/x"}, titlePropertyTexts(t, db, 2),
		"the legacy value stays unowned")

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propTarget(2, 2, "test", "trailer", "https://example.com/y"),
		propTarget(3, 2, "test", "trailer", "https://example.com/z"),
	}))
	assert.Equal(t, []string{"3"}, queryStrings(t, db, `SELECT MediaDBID FROM MediaTitlePropertyWriters`),
		"only the write that set the stored value claims it")
}

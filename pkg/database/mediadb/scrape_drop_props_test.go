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

var (
	raID     = tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsID)
	raCount  = tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsCount)
	raPoints = tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsPoints)
	descProp = tags.PropertyTypeTag(tags.TagPropertyDescription)
)

func mediaPropTexts(t *testing.T, db *MediaDB, mediaID int64) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT tt.Type || ':' || TRIM(t.Tag) || '=' || mp.Text FROM MediaProperties mp
		JOIN Tags t ON t.DBID = mp.TypeTagDBID JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE mp.MediaDBID = ? ORDER BY 1`, mediaID)
}

func propsTarget(mediaID int64, props ...database.MediaProperty) database.ScrapeWriteTarget {
	return database.ScrapeWriteTarget{
		MediaDBID: mediaID, MediaTitleDBID: 1,
		Write: &database.ScrapeWrite{MediaProps: props},
	}
}

func TestScrapeDropMediaProps_WithdrawsWhatTheWriteNoLongerCarries(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, propsTarget(1,
				database.MediaProperty{TypeTag: raID, Text: "7"},
				database.MediaProperty{TypeTag: raCount, Text: "64"},
				database.MediaProperty{TypeTag: raPoints, Text: "500"},
				database.MediaProperty{TypeTag: descProp, Text: "kept"},
			)))

			again := propsTarget(1, database.MediaProperty{TypeTag: raID, Text: "8"})
			again.Write.DropMediaProps = []string{raID, raCount, raPoints}
			require.NoError(t, apply(ctx, db, again))

			assert.Equal(t, []string{
				"property:description=kept",
				"property:retroachievements-id=8",
			}, mediaPropTexts(t, db, 1), "a carried property is written, the rest are withdrawn")
		})
	}
}

func TestScrapeDropMediaProps_FillMissingWithdrawsNothing(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, propsTarget(1,
				database.MediaProperty{TypeTag: raCount, Text: "64"})))

			fill := propsTarget(1)
			fill.Write.FillMissing = true
			fill.Write.DropMediaProps = []string{raCount}
			require.NoError(t, apply(ctx, db, fill))

			assert.Equal(t, []string{"property:retroachievements-count=64"}, mediaPropTexts(t, db, 1))
		})
	}
}

func TestScrapeDropMediaProps_OnlyTouchesItsOwnRow(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propsTarget(2, database.MediaProperty{TypeTag: raCount, Text: "10"}),
		propsTarget(3, database.MediaProperty{TypeTag: raCount, Text: "20"}),
	}))
	drop := propsTarget(2)
	drop.Write.DropMediaProps = []string{raCount}
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{drop}))

	assert.NotContains(t, mediaPropTexts(t, db, 2), "property:retroachievements-count=10")
	assert.Contains(t, mediaPropTexts(t, db, 3), "property:retroachievements-count=20")
}

func TestScrapeDropMediaProps_UnknownTypeIsNothingToDrop(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()

			drop := propsTarget(1)
			drop.Write.DropMediaProps = []string{"property:never-seeded"}
			require.NoError(t, apply(context.Background(), db, drop))
		})
	}
}

func TestScrapeDropMediaProps_RejectsArt(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()

			drop := propsTarget(1)
			drop.Write.DropMediaProps = []string{tags.PropertyTypeTag(tags.TagPropertyImageBoxart)}
			require.ErrorContains(t, apply(context.Background(), db, drop), "cannot drop art property")
		})
	}
}

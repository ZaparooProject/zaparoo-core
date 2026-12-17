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

var (
	boxartProp = tags.PropertyTypeTag(tags.TagPropertyImageBoxart)
	wheelProp  = tags.PropertyTypeTag(tags.TagPropertyImageWheel)
	fanartProp = tags.PropertyTypeTag(tags.TagPropertyImageFanart)
	posterProp = tags.PropertyTypeTag(tags.TagPropertyImagePoster)
)

func TestScrapeDropOwnArt_LeavesOtherSourcesAndCarriedArt(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, propsTarget(1,
				database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb/A/1/grid.png"},
				database.MediaProperty{TypeTag: wheelProp, Text: "images://steamgriddb/A/1/logo.png"},
				database.MediaProperty{TypeTag: fanartProp, Text: "images://launchbox/A/fanart.png"},
				database.MediaProperty{TypeTag: descProp, Text: "images://steamgriddb/not-art"},
				database.MediaProperty{TypeTag: posterProp, Text: "images://steamgriddb/A/1/poster.png"},
			)))

			again := propsTarget(1,
				database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb/A/2/grid.png"})
			again.Write.DropOwnArt = "images://steamgriddb/"
			again.Write.DropOwnArtTypes = []string{boxartProp, wheelProp, fanartProp}
			require.NoError(t, apply(ctx, db, again))

			assert.Equal(t, []string{
				"property:description=images://steamgriddb/not-art",
				"property:image-boxart=images://steamgriddb/A/2/grid.png",
				"property:image-fanart=images://launchbox/A/fanart.png",
				"property:image-poster=images://steamgriddb/A/1/poster.png",
			}, mediaPropTexts(t, db, 1),
				"own art of a checked type not carried is dropped; other art, unchecked types and non-art stay")
		})
	}
}

func TestScrapeDropOwnArt_PrefixIsAWholeFolder(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, scrapeApplyPaths["single"](ctx, db, propsTarget(1,
		database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb2/A/grid.png"},
		database.MediaProperty{TypeTag: wheelProp, Text: "/home/user/steamgriddb/logo.png"},
	)))
	drop := propsTarget(1)
	drop.Write.DropOwnArt = "images://steamgriddb/"
	drop.Write.DropOwnArtTypes = []string{boxartProp, wheelProp}
	require.NoError(t, scrapeApplyPaths["single"](ctx, db, drop))

	assert.Len(t, mediaPropTexts(t, db, 1), 2, "a folder sharing the name's start and user art stay")
}

func TestScrapeDropOwnArt_FillMissingAndSkipImagesDropNothing(t *testing.T) {
	t.Parallel()
	for name, apply := range scrapeApplyPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			ctx := context.Background()

			require.NoError(t, apply(ctx, db, propsTarget(1,
				database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb/A/grid.png"})))

			fill := propsTarget(1)
			fill.Write.FillMissing = true
			fill.Write.DropOwnArt = "images://steamgriddb/"
			fill.Write.DropOwnArtTypes = []string{boxartProp}
			require.NoError(t, apply(ctx, db, fill))
			skip := propsTarget(1)
			skip.Write.SkipImages = true
			skip.Write.DropOwnArt = "images://steamgriddb/"
			skip.Write.DropOwnArtTypes = []string{boxartProp}
			require.NoError(t, apply(ctx, db, skip))

			assert.Equal(t, []string{"property:image-boxart=images://steamgriddb/A/grid.png"},
				mediaPropTexts(t, db, 1))
		})
	}
}

func TestScrapeDropOwnArt_OnlyTouchesItsOwnRowAndClearsItsCover(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScrapeBulkTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{
		propsTarget(2, database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb/A/2.png"}),
		propsTarget(3, database.MediaProperty{TypeTag: boxartProp, Text: "images://steamgriddb/A/3.png"}),
	}))
	_, err := db.sql.Load().ExecContext(ctx, `INSERT INTO MediaCoverThumbs (MediaDBID, TypeTag, Color)
		VALUES (2, 'property:image-boxart', 1), (3, 'property:image-boxart', 1)`)
	require.NoError(t, err)

	drop := propsTarget(2)
	drop.Write.DropOwnArt = "images://steamgriddb/"
	drop.Write.DropOwnArtTypes = []string{boxartProp}
	require.NoError(t, db.ApplyScrapeResults(ctx, []database.ScrapeWriteTarget{drop}))

	assert.Empty(t, mediaPropTexts(t, db, 2))
	assert.Equal(t, []string{"property:image-boxart=images://steamgriddb/A/3.png"}, mediaPropTexts(t, db, 3))
	_, found, err := db.GetMediaCoverThumb(ctx, 2)
	require.NoError(t, err)
	assert.False(t, found, "the dropped cover's thumbnail record goes with it")
	_, found, err = db.GetMediaCoverThumb(ctx, 3)
	require.NoError(t, err)
	assert.True(t, found)
}

func TestScrapeDropOwnArt_RejectsAnythingButOneFolder(t *testing.T) {
	t.Parallel()
	for _, folder := range []string{
		"images://", "images:///", "images://steamgriddb", "images://a/b/", "images://../",
		"/media/fat/", "steamgriddb/", "images://st eam/",
	} {
		t.Run(folder, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()

			drop := propsTarget(1)
			drop.Write.DropOwnArt = folder
			err := scrapeApplyPaths["single"](context.Background(), db, drop)
			require.ErrorContains(t, err, "is not images://<name>/")
		})
	}
}

func TestScrapeDropOwnArt_RejectsNonArtTypes(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()

	drop := propsTarget(1)
	drop.Write.DropOwnArt = "images://steamgriddb/"
	drop.Write.DropOwnArtTypes = []string{descProp}
	err := scrapeApplyPaths["single"](context.Background(), db, drop)
	require.ErrorContains(t, err, "is not an art property")
}

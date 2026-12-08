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

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertCachedLaunchMedia adds one NES media row and caches a resolution of
// slug to it, returning the media's DBID.
func insertCachedLaunchMedia(
	t *testing.T, mediaDB *MediaDB, slug string, tags []zapscript.TagFilter,
) int64 {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, mediaDB.BeginTransaction(false))
	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	system, err := mediaDB.InsertSystem(database.System{SystemID: nes.ID, Name: "NES"})
	require.NoError(t, err)
	title, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: system.DBID, Slug: slug, Name: "Super Mario Bros",
	})
	require.NoError(t, err)
	media, err := mediaDB.InsertMedia(database.Media{
		SystemDBID: system.DBID, MediaTitleDBID: title.DBID, Path: "/roms/mario.nes",
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())
	require.NoError(t, mediaDB.SetCachedSlugResolution(ctx, nes.ID, slug, tags, database.SlugResolution{
		MediaDBID: media.DBID, Strategy: "exact_match", Confidence: 0.75,
	}))
	return media.DBID
}

func TestGetCachedSlugResolutionMedia_Hit(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()
	tags := []zapscript.TagFilter{{Type: "region", Value: "us"}}
	dbid := insertCachedLaunchMedia(t, mediaDB, "supermariobros", tags)

	res, media, found := mediaDB.GetCachedSlugResolutionMedia(ctx, "NES", "supermariobros", tags)
	require.True(t, found)
	assert.Equal(t, database.SlugResolution{MediaDBID: dbid, Strategy: "exact_match", Confidence: 0.75}, res)
	assert.Equal(t, dbid, media.MediaID)
	assert.Equal(t, "NES", media.SystemID)
	assert.Equal(t, "Super Mario Bros", media.Name)
	assert.Equal(t, "/roms/mario.nes", media.Path)

	// It names the same media the full read does.
	full, fullFound := mediaDB.GetCachedSlugResolution(ctx, "NES", "supermariobros", tags)
	require.True(t, fullFound)
	assert.Equal(t, full, res)
}

func TestGetCachedSlugResolutionMedia_Miss(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	insertCachedLaunchMedia(t, mediaDB, "supermariobros", nil)

	_, _, found := mediaDB.GetCachedSlugResolutionMedia(context.Background(), "NES", "zelda", nil)
	assert.False(t, found)
	_, _, found = mediaDB.GetCachedSlugResolutionMedia(context.Background(), "NES", "supermariobros",
		[]zapscript.TagFilter{{Type: "region", Value: "jp"}})
	assert.False(t, found, "different tag filters are a different cache entry")
}

func TestGetCachedSlugResolutionMedia_MissingMediaIsNotAHit(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()
	dbid := insertCachedLaunchMedia(t, mediaDB, "supermariobros", nil)

	_, err := mediaDB.sql.Load().ExecContext(ctx, "UPDATE Media SET IsMissing = 1 WHERE DBID = ?", dbid)
	require.NoError(t, err)

	_, _, found := mediaDB.GetCachedSlugResolutionMedia(ctx, "NES", "supermariobros", nil)
	assert.False(t, found)
}

func TestGetCachedSlugResolutionMedia_ClosedDatabase(t *testing.T) {
	t.Parallel()
	_, _, found := (&MediaDB{}).GetCachedSlugResolutionMedia(context.Background(), "NES", "supermariobros", nil)
	assert.False(t, found)
}

func TestGetCachedSlugResolutionMedia_QueryError(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()
	ctx := context.Background()
	insertCachedLaunchMedia(t, mediaDB, "supermariobros", nil)

	_, err := mediaDB.sql.Load().ExecContext(ctx, "DROP TABLE SlugResolutionCache")
	require.NoError(t, err)

	_, _, found := mediaDB.GetCachedSlugResolutionMedia(ctx, "NES", "supermariobros", nil)
	assert.False(t, found)
}

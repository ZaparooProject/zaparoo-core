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
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createTestMedia is a helper that creates a test media record and returns its DBID
func createTestMedia(t *testing.T, mediaDB *MediaDB, systemID, slug, name, path string) int64 {
	t.Helper()

	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	system, err := systemdefs.GetSystem(systemID)
	require.NoError(t, err)

	systemDB := database.System{
		SystemID: system.ID,
		Name:     system.ID,
	}
	// Use FindOrInsertSystem to avoid UNIQUE constraint violations when creating multiple media for same system
	insertedSystem, err := mediaDB.FindOrInsertSystem(systemDB)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slug,
		Name:       name,
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           path,
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	return insertedMedia.DBID
}

// TestGenerateSlugCacheKey_ConsistentHashing verifies that the same inputs always produce the same hash
func TestGenerateSlugCacheKey_ConsistentHashing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		systemID   string
		slug       string
		tagFilters []zapscript.TagFilter
	}{
		{
			name:       "simple case",
			systemID:   "NES",
			slug:       "supermario",
			tagFilters: nil,
		},
		{
			name:     "with single tag",
			systemID: "SNES",
			slug:     "zelda",
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us"},
			},
		},
		{
			name:     "with multiple tags",
			systemID: "Genesis",
			slug:     "sonic",
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us"},
				{Type: "genre", Value: "action:platformer"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key1, err1 := generateSlugCacheKey(tt.systemID, tt.slug, tt.tagFilters)
			require.NoError(t, err1)

			key2, err2 := generateSlugCacheKey(tt.systemID, tt.slug, tt.tagFilters)
			require.NoError(t, err2)

			assert.Equal(t, key1, key2, "same inputs should produce same hash")
			assert.NotEmpty(t, key1, "hash should not be empty")
			assert.Len(t, key1, 64, "SHA256 hash should be 64 hex characters")
		})
	}
}

// TestGenerateSlugCacheKey_TagOrderIndependence verifies that tag order doesn't affect the hash
func TestGenerateSlugCacheKey_TagOrderIndependence(t *testing.T) {
	t.Parallel()

	tags1 := []zapscript.TagFilter{
		{Type: "region", Value: "us"},
		{Type: "genre", Value: "action:platformer"},
		{Type: "lang", Value: "en"},
	}

	tags2 := []zapscript.TagFilter{
		{Type: "lang", Value: "en"},
		{Type: "region", Value: "us"},
		{Type: "genre", Value: "action:platformer"},
	}

	key1, err1 := generateSlugCacheKey("NES", "mario", tags1)
	require.NoError(t, err1)

	key2, err2 := generateSlugCacheKey("NES", "mario", tags2)
	require.NoError(t, err2)

	assert.Equal(t, key1, key2, "different tag order should produce same hash due to sorting")
}

// TestGenerateSlugCacheKey_CaseNormalization verifies case-insensitive hashing
func TestGenerateSlugCacheKey_CaseNormalization(t *testing.T) {
	t.Parallel()

	key1, err1 := generateSlugCacheKey("NES", "SuperMario", nil)
	require.NoError(t, err1)

	key2, err2 := generateSlugCacheKey("nes", "supermario", nil)
	require.NoError(t, err2)

	assert.Equal(t, key1, key2, "case should be normalized (lowercased)")
}

// TestGenerateSlugCacheKey_WhitespaceNormalization verifies whitespace is trimmed
func TestGenerateSlugCacheKey_WhitespaceNormalization(t *testing.T) {
	t.Parallel()

	key1, err1 := generateSlugCacheKey("  NES  ", "  mario  ", nil)
	require.NoError(t, err1)

	key2, err2 := generateSlugCacheKey("NES", "mario", nil)
	require.NoError(t, err2)

	assert.Equal(t, key1, key2, "whitespace should be trimmed")
}

// TestGenerateSlugCacheKey_EmptyTags verifies handling of nil and empty tag slices
func TestGenerateSlugCacheKey_EmptyTags(t *testing.T) {
	t.Parallel()

	keyNil, errNil := generateSlugCacheKey("NES", "mario", nil)
	require.NoError(t, errNil)

	keyEmpty, errEmpty := generateSlugCacheKey("NES", "mario", []zapscript.TagFilter{})
	require.NoError(t, errEmpty)

	assert.Equal(t, keyNil, keyEmpty, "nil and empty tag slices should produce same hash")
}

// TestSlugCache_SetAndGet_Integration tests the full cache set/get cycle
func TestSlugCache_SetAndGet_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create actual media record for FK constraint
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       "supermariobros",
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test basic set and get
	systemID := nesSystem.ID
	slug := "supermariobros"
	// A score below 1.0 proves the stored confidence comes back, not a constant.
	want := database.SlugResolution{MediaDBID: insertedMedia.DBID, Strategy: "exact_match", Confidence: 0.633}

	err = mediaDB.SetCachedSlugResolution(ctx, systemID, slug, nil, want)
	require.NoError(t, err)

	// Verify we can retrieve it
	got, found := mediaDB.GetCachedSlugResolution(ctx, systemID, slug, nil)
	assert.True(t, found, "cache entry should be found")
	assert.Equal(t, want, got)
}

// TestSlugCache_RefusesUnscoredResolution_Integration covers a caller that fills in the
// media and strategy but leaves the score behind. The row must not be written:
// a stored zero is indistinguishable from a real score on the way back out, and
// would be reported as a 0.00 confidence match on every later resolution.
func TestSlugCache_RefusesUnscoredResolution_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()
	mediaDBID := createTestMedia(t, mediaDB, "NES", "metroid", "Metroid", "/roms/NES/Metroid.nes")

	for _, confidence := range []float64{0, -0.5, 1.5, math.NaN()} {
		err := mediaDB.SetCachedSlugResolution(ctx, "NES", "metroid", nil, database.SlugResolution{
			MediaDBID: mediaDBID, Strategy: "exact_match", Confidence: confidence,
		})
		require.ErrorIs(t, err, ErrUnscoredSlugResolution, "confidence %v must be refused", confidence)

		_, found := mediaDB.GetCachedSlugResolution(ctx, "NES", "metroid", nil)
		assert.False(t, found, "nothing is cached for confidence %v", confidence)
	}

	require.NoError(t, mediaDB.SetCachedSlugResolution(ctx, "NES", "metroid", nil, database.SlugResolution{
		MediaDBID: mediaDBID, Strategy: "exact_match", Confidence: 0.633,
	}))
	got, found := mediaDB.GetCachedSlugResolution(ctx, "NES", "metroid", nil)
	require.True(t, found)
	assert.InDelta(t, 0.633, got.Confidence, 1e-9)
}

// TestSlugCache_CacheMiss verifies cache miss behavior
func TestSlugCache_CacheMiss(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Try to get non-existent cache entry
	got, found := mediaDB.GetCachedSlugResolution(ctx, "NES", "nonexistent", nil)
	assert.False(t, found, "cache entry should not be found")
	assert.Equal(t, database.SlugResolution{}, got)
}

// TestSlugCache_MultipleEntries verifies multiple cache entries can coexist
func TestSlugCache_MultipleEntries_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create test media records
	nesMarDBID := createTestMedia(t, mediaDB, "NES", "mario", "Super Mario Bros", "/roms/nes/mario.nes")
	nesZeldaDBID := createTestMedia(t, mediaDB, "NES", "zelda", "The Legend of Zelda", "/roms/nes/zelda.nes")
	snesMarDBID := createTestMedia(t, mediaDB, "SNES", "mario", "Super Mario World", "/roms/snes/mario.smc")
	genesisSonicDBID := createTestMedia(t, mediaDB, "Genesis", "sonic", "Sonic the Hedgehog", "/roms/genesis/sonic.bin")

	// Set multiple entries
	entries := []struct {
		systemID   string
		slug       string
		strategy   string
		mediaDBID  int64
		confidence float64
	}{
		{systemID: "NES", slug: "mario", mediaDBID: nesMarDBID, strategy: "exact", confidence: 1.0},
		{systemID: "NES", slug: "zelda", mediaDBID: nesZeldaDBID, strategy: "exact", confidence: 0.95},
		{systemID: "SNES", slug: "mario", mediaDBID: snesMarDBID, strategy: "exact", confidence: 0.8},
		{systemID: "Genesis", slug: "sonic", mediaDBID: genesisSonicDBID, strategy: "fuzzy", confidence: 0.61},
	}

	for _, entry := range entries {
		err := mediaDB.SetCachedSlugResolution(ctx, entry.systemID, entry.slug, nil, database.SlugResolution{
			MediaDBID: entry.mediaDBID, Strategy: entry.strategy, Confidence: entry.confidence,
		})
		require.NoError(t, err)
	}

	// Verify all entries can be retrieved
	for _, entry := range entries {
		got, found := mediaDB.GetCachedSlugResolution(ctx, entry.systemID, entry.slug, nil)
		assert.True(t, found, "cache entry should be found for %s/%s", entry.systemID, entry.slug)
		assert.Equal(t, database.SlugResolution{
			MediaDBID: entry.mediaDBID, Strategy: entry.strategy, Confidence: entry.confidence,
		}, got)
	}
}

// TestSlugCache_WithTagFilters verifies caching works with tag filters
func TestSlugCache_WithTagFilters_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	systemID := "NES"
	slug := "mario"

	// Create test media records
	media1DBID := createTestMedia(t, mediaDB, systemID, slug, "Super Mario Bros", "/roms/mario1.nes")
	media2DBID := createTestMedia(
		t, mediaDB, systemID, slug+"_usa", "Super Mario Bros (USA)", "/roms/mario_usa.nes")
	media3DBID := createTestMedia(
		t, mediaDB, systemID, slug+"_multi", "Super Mario Bros (USA) (Platform)", "/roms/mario_multi.nes")

	// Set entry with no tags
	err := mediaDB.SetCachedSlugResolution(ctx, systemID, slug, nil,
		database.SlugResolution{MediaDBID: media1DBID, Strategy: "no_tags", Confidence: 1.0})
	require.NoError(t, err)

	// Set entry with USA region tag
	usaTags := []zapscript.TagFilter{{Type: "region", Value: "us"}}
	err = mediaDB.SetCachedSlugResolution(ctx, systemID, slug, usaTags,
		database.SlugResolution{MediaDBID: media2DBID, Strategy: "usa_region", Confidence: 1.0})
	require.NoError(t, err)

	// Set entry with multiple tags
	multiTags := []zapscript.TagFilter{
		{Type: "region", Value: "us"},
		{Type: "genre", Value: "action:platformer"},
	}
	err = mediaDB.SetCachedSlugResolution(ctx, systemID, slug, multiTags,
		database.SlugResolution{MediaDBID: media3DBID, Strategy: "multi_tag", Confidence: 1.0})
	require.NoError(t, err)

	// Verify each entry is separate
	got1, found1 := mediaDB.GetCachedSlugResolution(ctx, systemID, slug, nil)
	assert.True(t, found1)
	assert.Equal(t, media1DBID, got1.MediaDBID)
	assert.Equal(t, "no_tags", got1.Strategy)

	got2, found2 := mediaDB.GetCachedSlugResolution(ctx, systemID, slug, usaTags)
	assert.True(t, found2)
	assert.Equal(t, media2DBID, got2.MediaDBID)
	assert.Equal(t, "usa_region", got2.Strategy)

	got3, found3 := mediaDB.GetCachedSlugResolution(ctx, systemID, slug, multiTags)
	assert.True(t, found3)
	assert.Equal(t, media3DBID, got3.MediaDBID)
	assert.Equal(t, "multi_tag", got3.Strategy)
}

// TestSlugCache_OverwriteExisting verifies INSERT OR REPLACE behavior
func TestSlugCache_OverwriteExisting_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	systemID := "NES"
	slug := "mario"

	// Create test media records
	media1DBID := createTestMedia(
		t, mediaDB, systemID, slug+"_first", "Super Mario Bros (First)", "/roms/mario_first.nes")
	media2DBID := createTestMedia(
		t, mediaDB, systemID, slug+"_second", "Super Mario Bros (Second)", "/roms/mario_second.nes")

	// Set initial entry
	err := mediaDB.SetCachedSlugResolution(ctx, systemID, slug, nil,
		database.SlugResolution{MediaDBID: media1DBID, Strategy: "first", Confidence: 1.0})
	require.NoError(t, err)

	// Overwrite with new values
	err = mediaDB.SetCachedSlugResolution(ctx, systemID, slug, nil,
		database.SlugResolution{MediaDBID: media2DBID, Strategy: "second", Confidence: 0.7})
	require.NoError(t, err)

	// Verify the new value is returned
	got, found := mediaDB.GetCachedSlugResolution(ctx, systemID, slug, nil)
	assert.True(t, found)
	assert.Equal(t, media2DBID, got.MediaDBID, "should return updated value")
	assert.Equal(t, "second", got.Strategy, "should return updated strategy")
	assert.InDelta(t, 0.7, got.Confidence, 1e-9, "should return updated confidence")
}

// TestSlugCache_InvalidateFull clears the entire cache
func TestSlugCache_InvalidateFull_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create test media records
	nesMedia := createTestMedia(t, mediaDB, "NES", "mario", "Super Mario Bros", "/roms/nes/mario.nes")
	snesMedia := createTestMedia(t, mediaDB, "SNES", "zelda", "The Legend of Zelda", "/roms/snes/zelda.smc")
	genesisMedia := createTestMedia(t, mediaDB, "Genesis", "sonic", "Sonic the Hedgehog", "/roms/genesis/sonic.bin")

	// Populate cache with multiple entries
	err := mediaDB.SetCachedSlugResolution(ctx, "NES", "mario", nil,
		database.SlugResolution{MediaDBID: nesMedia, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "SNES", "zelda", nil,
		database.SlugResolution{MediaDBID: snesMedia, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "Genesis", "sonic", nil,
		database.SlugResolution{MediaDBID: genesisMedia, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Invalidate entire cache
	err = mediaDB.InvalidateSlugCache(ctx)
	require.NoError(t, err)

	// Verify all entries are gone
	_, found1 := mediaDB.GetCachedSlugResolution(ctx, "NES", "mario", nil)
	assert.False(t, found1, "NES entry should be cleared")

	_, found2 := mediaDB.GetCachedSlugResolution(ctx, "SNES", "zelda", nil)
	assert.False(t, found2, "SNES entry should be cleared")

	_, found3 := mediaDB.GetCachedSlugResolution(ctx, "Genesis", "sonic", nil)
	assert.False(t, found3, "Genesis entry should be cleared")
}

// TestSlugCache_InvalidateBySystem verifies per-system invalidation
func TestSlugCache_InvalidateBySystem_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create test media records
	nesMario := createTestMedia(t, mediaDB, "NES", "mario", "Super Mario Bros", "/roms/nes/mario.nes")
	nesZelda := createTestMedia(t, mediaDB, "NES", "zelda", "The Legend of Zelda", "/roms/nes/zelda.nes")
	snesKart := createTestMedia(t, mediaDB, "SNES", "mariokart", "Super Mario Kart", "/roms/snes/kart.smc")
	genesisSonic := createTestMedia(t, mediaDB, "Genesis", "sonic", "Sonic the Hedgehog", "/roms/genesis/sonic.bin")

	// Populate cache for multiple systems
	err := mediaDB.SetCachedSlugResolution(ctx, "NES", "mario", nil,
		database.SlugResolution{MediaDBID: nesMario, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "NES", "zelda", nil,
		database.SlugResolution{MediaDBID: nesZelda, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "SNES", "mariokart", nil,
		database.SlugResolution{MediaDBID: snesKart, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "Genesis", "sonic", nil,
		database.SlugResolution{MediaDBID: genesisSonic, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Invalidate only NES system
	err = mediaDB.InvalidateSlugCacheForSystems(ctx, []string{"NES"})
	require.NoError(t, err)

	// Verify NES entries are gone
	_, found1 := mediaDB.GetCachedSlugResolution(ctx, "NES", "mario", nil)
	assert.False(t, found1, "NES mario should be cleared")

	_, found2 := mediaDB.GetCachedSlugResolution(ctx, "NES", "zelda", nil)
	assert.False(t, found2, "NES zelda should be cleared")

	// Verify other systems remain
	_, found3 := mediaDB.GetCachedSlugResolution(ctx, "SNES", "mariokart", nil)
	assert.True(t, found3, "SNES entry should remain")

	_, found4 := mediaDB.GetCachedSlugResolution(ctx, "Genesis", "sonic", nil)
	assert.True(t, found4, "Genesis entry should remain")
}

// TestSlugCache_InvalidateMultipleSystems verifies multiple systems can be invalidated at once
func TestSlugCache_InvalidateMultipleSystems_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create test media records
	nesMario := createTestMedia(t, mediaDB, "NES", "mario", "Super Mario Bros", "/roms/nes/mario.nes")
	snesZelda := createTestMedia(t, mediaDB, "SNES", "zelda", "The Legend of Zelda", "/roms/snes/zelda.smc")
	genesisSonic := createTestMedia(t, mediaDB, "Genesis", "sonic", "Sonic the Hedgehog", "/roms/genesis/sonic.bin")

	// Populate cache for multiple systems
	err := mediaDB.SetCachedSlugResolution(ctx, "NES", "mario", nil,
		database.SlugResolution{MediaDBID: nesMario, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "SNES", "zelda", nil,
		database.SlugResolution{MediaDBID: snesZelda, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)
	err = mediaDB.SetCachedSlugResolution(ctx, "Genesis", "sonic", nil,
		database.SlugResolution{MediaDBID: genesisSonic, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Invalidate NES and SNES
	err = mediaDB.InvalidateSlugCacheForSystems(ctx, []string{"NES", "SNES"})
	require.NoError(t, err)

	// Verify NES and SNES entries are gone
	_, found1 := mediaDB.GetCachedSlugResolution(ctx, "NES", "mario", nil)
	assert.False(t, found1, "NES entry should be cleared")

	_, found2 := mediaDB.GetCachedSlugResolution(ctx, "SNES", "zelda", nil)
	assert.False(t, found2, "SNES entry should be cleared")

	// Verify Genesis remains
	_, found3 := mediaDB.GetCachedSlugResolution(ctx, "Genesis", "sonic", nil)
	assert.True(t, found3, "Genesis entry should remain")
}

// TestSlugCache_InvalidateEmptyList verifies empty system list is a no-op
func TestSlugCache_InvalidateEmptyList_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create test media record
	nesMario := createTestMedia(t, mediaDB, "NES", "mario", "Super Mario Bros", "/roms/nes/mario.nes")

	// Populate cache
	err := mediaDB.SetCachedSlugResolution(ctx, "NES", "mario", nil,
		database.SlugResolution{MediaDBID: nesMario, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Invalidate with empty list - should be no-op
	err = mediaDB.InvalidateSlugCacheForSystems(ctx, []string{})
	require.NoError(t, err)

	// Verify entry still exists
	_, found := mediaDB.GetCachedSlugResolution(ctx, "NES", "mario", nil)
	assert.True(t, found, "entry should still exist after empty invalidation")
}

// TestSlugCache_InvalidateNonExistentSystem verifies invalidating non-existent system doesn't error
func TestSlugCache_InvalidateNonExistentSystem_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Try to invalidate cache for system that doesn't exist
	err := mediaDB.InvalidateSlugCacheForSystems(ctx, []string{"NonExistentSystem"})
	require.NoError(t, err, "invalidating non-existent system should not error")
}

// TestGetMediaByDBID_Integration verifies media retrieval by DBID
func TestGetMediaByDBID_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create tag types BEFORE transaction
	regionTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "region"})
	require.NoError(t, err)

	genreTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "genre"})
	require.NoError(t, err)

	// Insert test data
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/nes/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	// Add tags
	usaTag := database.Tag{
		TypeDBID: regionTagType.DBID,
		Tag:      "us",
	}
	insertedUSATag, err := mediaDB.FindOrInsertTag(usaTag)
	require.NoError(t, err)

	platformTag := database.Tag{
		TypeDBID: genreTagType.DBID,
		Tag:      "action:platformer",
	}
	insertedPlatformTag, err := mediaDB.FindOrInsertTag(platformTag)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedUSATag.DBID,
	})
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedPlatformTag.DBID,
	})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test GetMediaByDBID
	result, err := mediaDB.GetMediaByDBID(ctx, insertedMedia.DBID)
	require.NoError(t, err)

	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.Equal(t, "Super Mario Bros", result.Name)
	assert.Equal(t, "/roms/nes/mario.nes", result.Path)
	assert.Equal(t, insertedMedia.DBID, result.MediaID)
	assert.Len(t, result.Tags, 2)

	// Verify tags are correctly populated
	tagMap := make(map[string]string)
	for _, tag := range result.Tags {
		tagMap[tag.Type] = tag.Tag
	}
	assert.Equal(t, "us", tagMap["region"])
	assert.Equal(t, "action:platformer", tagMap["genre"])
}

func TestGetMediaByDBID_UnpadsNumericTags_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	playersTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "players"})
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{SystemID: nesSystem.ID, Name: "NES"}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Numeric Tag Game"),
		Name:       "Numeric Tag Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           filepath.Join("roms", "nes", "numeric.nes"),
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	playersTag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: playersTagType.DBID, Tag: "2"})
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: playersTag.DBID})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	result, err := mediaDB.GetMediaByDBID(ctx, insertedMedia.DBID)
	require.NoError(t, err)
	require.Len(t, result.Tags, 1)
	assert.Equal(t, "players", result.Tags[0].Type)
	assert.Equal(t, "2", result.Tags[0].Tag)
}

// TestGetMediaByDBID_NoTags verifies media with no tags
func TestGetMediaByDBID_NoTags_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Insert test data without tags
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game"),
		Name:       "Test Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/test.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test GetMediaByDBID
	result, err := mediaDB.GetMediaByDBID(ctx, insertedMedia.DBID)
	require.NoError(t, err)

	assert.Equal(t, nesSystem.ID, result.SystemID)
	assert.Equal(t, "Test Game", result.Name)
	assert.Equal(t, "/roms/test.nes", result.Path)
	assert.Empty(t, result.Tags, "should have no tags")
}

// TestGetMediaByDBID_InvalidID verifies error handling for invalid DBID
func TestGetMediaByDBID_InvalidID_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Try to get media with non-existent DBID
	_, err := mediaDB.GetMediaByDBID(ctx, 99999)
	require.Error(t, err, "should error for non-existent DBID")
	assert.Contains(t, err.Error(), "failed to get media by DBID")
}

// TestSlugCache_CascadeDelete verifies cache entries are deleted when media is deleted
func TestSlugCache_CascadeDelete_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Insert test data
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game"),
		Name:       "Test Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/test.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Cache the slug resolution
	err = mediaDB.SetCachedSlugResolution(ctx, nesSystem.ID, "testgame", nil,
		database.SlugResolution{MediaDBID: insertedMedia.DBID, Strategy: "exact", Confidence: 1.0})
	require.NoError(t, err)

	// Verify cache entry exists
	_, found := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "testgame", nil)
	assert.True(t, found, "cache entry should exist before delete")

	// Delete the media (using Truncate as a simple way to delete)
	err = mediaDB.Truncate()
	require.NoError(t, err)

	// Verify cache entry is gone (due to FK CASCADE)
	_, foundAfter := mediaDB.GetCachedSlugResolution(ctx, nesSystem.ID, "testgame", nil)
	assert.False(t, foundAfter, "cache entry should be deleted via CASCADE when media is deleted")
}

// TestGetZapScriptTagsBySystemAndPath_WithYear verifies tag retrieval when media has a year tag
func TestGetZapScriptTagsBySystemAndPath_WithYear_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create year tag type BEFORE transaction
	yearTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "year"})
	require.NoError(t, err)

	// Insert test data
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Super Mario Bros"),
		Name:       "Super Mario Bros",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/nes/mario.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	// Add year tag "1985" to first media
	yearTag1985 := database.Tag{
		TypeDBID: yearTagType.DBID,
		Tag:      "1985",
	}
	insertedYearTag, err := mediaDB.FindOrInsertTag(yearTag1985)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedYearTag.DBID,
	})
	require.NoError(t, err)

	// Add a sibling variant with a different year to trigger disambiguation
	siblingMedia := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/nes/mario-alt.nes",
	}
	insertedSibling, err := mediaDB.InsertMedia(siblingMedia)
	require.NoError(t, err)

	yearTag1986 := database.Tag{
		TypeDBID: yearTagType.DBID,
		Tag:      "1986",
	}
	insertedYearTag2, err := mediaDB.FindOrInsertTag(yearTag1986)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedSibling.DBID,
		TagDBID:   insertedYearTag2.DBID,
	})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Disambiguating types are precomputed per title at index time; replicate that here.
	require.NoError(t, mediaDB.RecomputeSystemDisambiguation(ctx, []int64{insertedSystem.DBID}))

	// Test GetZapScriptTagsBySystemAndPath - should return year since siblings differ
	tags, err := mediaDB.GetZapScriptTagsBySystemAndPath(ctx, nesSystem.ID, "/roms/nes/mario.nes")
	require.NoError(t, err)
	require.Len(t, tags, 1)
	assert.Equal(t, "year", tags[0].Type)
	assert.Equal(t, "1985", tags[0].Tag)
}

func TestGetZapScriptTagsBySystemAndPath_UnpadsNumericTags_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	playersTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "players"})
	require.NoError(t, err)

	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{SystemID: nesSystem.ID, Name: "NES"}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Players Variant Game"),
		Name:       "Players Variant Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "roms/nes/players2.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	players2Tag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: playersTagType.DBID, Tag: "2"})
	require.NoError(t, err)
	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedMedia.DBID, TagDBID: players2Tag.DBID})
	require.NoError(t, err)

	siblingMedia := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "roms/nes/players4.nes",
	}
	insertedSibling, err := mediaDB.InsertMedia(siblingMedia)
	require.NoError(t, err)

	players4Tag, err := mediaDB.FindOrInsertTag(database.Tag{TypeDBID: playersTagType.DBID, Tag: "4"})
	require.NoError(t, err)
	_, err = mediaDB.InsertMediaTag(database.MediaTag{MediaDBID: insertedSibling.DBID, TagDBID: players4Tag.DBID})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Disambiguating types are precomputed per title at index time; replicate that here.
	require.NoError(t, mediaDB.RecomputeSystemDisambiguation(ctx, []int64{insertedSystem.DBID}))

	resultTags, err := mediaDB.GetZapScriptTagsBySystemAndPath(
		ctx,
		nesSystem.ID,
		"roms/nes/players2.nes",
	)
	require.NoError(t, err)
	require.Len(t, resultTags, 1)
	assert.Equal(t, "players", resultTags[0].Type)
	assert.Equal(t, "2", resultTags[0].Tag)
}

// TestGetZapScriptTagsBySystemAndPath_NoTags verifies empty slice returned when media has no relevant tags
func TestGetZapScriptTagsBySystemAndPath_NoTags_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Insert test data without year tag
	err := mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Test Game"),
		Name:       "Test Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/test.nes",
	}
	_, err = mediaDB.InsertMedia(media)
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Test GetZapScriptTagsBySystemAndPath - should return empty slice
	tags, err := mediaDB.GetZapScriptTagsBySystemAndPath(ctx, nesSystem.ID, "/roms/test.nes")
	require.NoError(t, err)
	assert.Empty(t, tags, "should return empty slice when no relevant tags exist")
}

// TestGetZapScriptTagsBySystemAndPath_MediaNotFound verifies empty slice returned for non-existent media
func TestGetZapScriptTagsBySystemAndPath_MediaNotFound_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Test with non-existent media
	tags, err := mediaDB.GetZapScriptTagsBySystemAndPath(ctx, "NES", "/nonexistent/path.nes")
	require.NoError(t, err)
	assert.Empty(t, tags, "should return empty slice for non-existent media")
}

// TestGetZapScriptTagsBySystemAndPath_SingleVariant verifies no tags returned when only one variant exists
func TestGetZapScriptTagsBySystemAndPath_SingleVariant_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create year tag type
	yearTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "year"})
	require.NoError(t, err)

	// Insert test data
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "Single Game"),
		Name:       "Single Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/single.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	// Add year tag - but since there's only one variant, it shouldn't be disambiguating
	yearTag := database.Tag{
		TypeDBID: yearTagType.DBID,
		Tag:      "1985",
	}
	insertedTag, err := mediaDB.FindOrInsertTag(yearTag)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedTag.DBID,
	})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Single variant — no disambiguation needed, should return empty
	tags, err := mediaDB.GetZapScriptTagsBySystemAndPath(ctx, nesSystem.ID, "/roms/single.nes")
	require.NoError(t, err)
	assert.Empty(t, tags, "single variant should not produce disambiguating tags")
}

// TestGetZapScriptTagsBySystemAndPath_WrongSystem verifies empty slice for correct path but wrong system
func TestGetZapScriptTagsBySystemAndPath_WrongSystem_Integration(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	ctx := context.Background()

	// Create year tag type
	yearTagType, err := mediaDB.FindOrInsertTagType(database.TagType{Type: "year"})
	require.NoError(t, err)

	// Insert test data for NES
	err = mediaDB.BeginTransaction(false)
	require.NoError(t, err)

	nesSystem, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)

	system := database.System{
		SystemID: nesSystem.ID,
		Name:     "NES",
	}
	insertedSystem, err := mediaDB.InsertSystem(system)
	require.NoError(t, err)

	title := database.MediaTitle{
		SystemDBID: insertedSystem.DBID,
		Slug:       slugs.Slugify(slugs.MediaTypeGame, "NES Game"),
		Name:       "NES Game",
	}
	insertedTitle, err := mediaDB.InsertMediaTitle(&title)
	require.NoError(t, err)

	media := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/game.nes",
	}
	insertedMedia, err := mediaDB.InsertMedia(media)
	require.NoError(t, err)

	yearTag := database.Tag{
		TypeDBID: yearTagType.DBID,
		Tag:      "1990",
	}
	insertedYearTag, err := mediaDB.FindOrInsertTag(yearTag)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedMedia.DBID,
		TagDBID:   insertedYearTag.DBID,
	})
	require.NoError(t, err)

	// Add a sibling with a different year to trigger disambiguation
	siblingMedia := database.Media{
		SystemDBID:     insertedSystem.DBID,
		MediaTitleDBID: insertedTitle.DBID,
		Path:           "/roms/game-alt.nes",
	}
	insertedSibling, err := mediaDB.InsertMedia(siblingMedia)
	require.NoError(t, err)

	altYearTag := database.Tag{
		TypeDBID: yearTagType.DBID,
		Tag:      "1991",
	}
	insertedAltYearTag, err := mediaDB.FindOrInsertTag(altYearTag)
	require.NoError(t, err)

	_, err = mediaDB.InsertMediaTag(database.MediaTag{
		MediaDBID: insertedSibling.DBID,
		TagDBID:   insertedAltYearTag.DBID,
	})
	require.NoError(t, err)

	err = mediaDB.CommitTransaction()
	require.NoError(t, err)

	// Query with SNES instead of NES - should not find media even with disambiguating data
	tags, err := mediaDB.GetZapScriptTagsBySystemAndPath(ctx, "SNES", "/roms/game.nes")
	require.NoError(t, err)
	assert.Empty(t, tags, "should return empty for wrong system")
}

// TestSlugCache_CloseWaitsForDetachedWrite covers the cache write title
// resolution runs detached from the request. database/sql's Close does not
// wait for a query in flight, so without the wait the write carried on past
// Close and could reopen the database files under a caller removing them.
func TestSlugCache_CloseWaitsForDetachedWrite(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	defer cleanup()

	require.NoError(t, mediaDB.BeginTransaction(false))
	nes, err := mediaDB.InsertSystem(database.System{SystemID: "NES", Name: "NES"})
	require.NoError(t, err)
	title, err := mediaDB.InsertMediaTitle(&database.MediaTitle{
		SystemDBID: nes.DBID, Slug: "supermariobros", Name: "Super Mario Bros",
	})
	require.NoError(t, err)
	media, err := mediaDB.InsertMedia(database.Media{
		SystemDBID: nes.DBID, MediaTitleDBID: title.DBID, Path: "/roms/mario.nes",
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	// An open write transaction holds SQLite's writer lock, so the cache
	// write blocks in flight until Close rolls the transaction back.
	require.NoError(t, mediaDB.BeginTransaction(false))
	_, err = mediaDB.InsertSystem(database.System{SystemID: "SNES", Name: "SNES"})
	require.NoError(t, err)

	var order []string
	var orderMu syncutil.Mutex
	record := func(step string) {
		orderMu.Lock()
		order = append(order, step)
		orderMu.Unlock()
	}

	writeErr := make(chan error, 1)
	go func() {
		setErr := mediaDB.SetCachedSlugResolution(context.Background(), "NES", "supermariobros", nil,
			database.SlugResolution{MediaDBID: media.DBID, Strategy: "exact_match", Confidence: 1})
		record("write")
		writeErr <- setErr
	}()
	require.Eventually(t, func() bool {
		s := &mediaDB.slugCacheState
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.writing == 1
	}, 5*time.Second, time.Millisecond)

	require.NoError(t, mediaDB.Close())
	record("close")

	require.NoError(t, <-writeErr)
	assert.Equal(t, []string{"write", "close"}, order)

	err = mediaDB.SetCachedSlugResolution(context.Background(), "NES", "supermariobros", nil,
		database.SlugResolution{MediaDBID: media.DBID, Strategy: "exact_match", Confidence: 1})
	require.ErrorIs(t, err, ErrNullSQL, "a write after Close must not reach the database")
}

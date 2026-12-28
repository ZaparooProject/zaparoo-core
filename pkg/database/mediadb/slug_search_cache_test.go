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
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	testsqlmock "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildTestCache(entries []struct {
	slug       string
	secSlug    string
	titleDBID  int64
	systemDBID int64
}, systems map[int64]string,
) *SlugSearchCache {
	cache := &SlugSearchCache{
		slugData:       make([]byte, 0),
		slugOffsets:    make([]uint32, 0),
		secSlugData:    make([]byte, 0),
		secSlugOffsets: make([]uint32, 0),
		titleDBIDs:     make([]int64, 0),
		systemDBIDs:    make([]int64, 0),
		systemDBIDToID: systems,
		systemIDToDBID: make(map[string]int64),
	}
	for dbid, id := range systems {
		cache.systemIDToDBID[id] = dbid
	}
	for _, e := range entries {
		//nolint:gosec // Safe: test data won't overflow uint32
		cache.slugOffsets = append(cache.slugOffsets, uint32(len(cache.slugData)))
		cache.slugData = append(cache.slugData, e.slug...)
		cache.slugData = append(cache.slugData, 0)

		//nolint:gosec // Safe: test data won't overflow uint32
		cache.secSlugOffsets = append(cache.secSlugOffsets, uint32(len(cache.secSlugData)))
		if e.secSlug != "" {
			cache.secSlugData = append(cache.secSlugData, e.secSlug...)
			cache.secSlugData = append(cache.secSlugData, 0)
		}

		cache.titleDBIDs = append(cache.titleDBIDs, e.titleDBID)
		cache.systemDBIDs = append(cache.systemDBIDs, e.systemDBID)
	}
	// Sentinel offsets
	//nolint:gosec // Safe: test data won't overflow uint32
	cache.slugOffsets = append(cache.slugOffsets, uint32(len(cache.slugData)))
	//nolint:gosec // Safe: test data won't overflow uint32
	cache.secSlugOffsets = append(cache.secSlugOffsets, uint32(len(cache.secSlugData)))
	cache.entryCount = len(entries)

	finalizeCache(cache)
	return cache
}

func TestBuildSlugSearchCache(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	systemRows := sqlmock.NewRows([]string{"DBID", "SystemID"}).
		AddRow(1, "NES").
		AddRow(2, "SNES")
	mock.ExpectQuery("SELECT DBID, SystemID FROM Systems").WillReturnRows(systemRows)

	titleRows := sqlmock.NewRows([]string{"DBID", "SystemDBID", "Slug", "SecondarySlug"}).
		AddRow(10, 1, "super-mario-bros", nil).
		AddRow(20, 2, "zelda-link-to-the-past", "zelda-3")
	mock.ExpectQuery("SELECT DBID, SystemDBID, Slug, SecondarySlug FROM MediaTitles").
		WillReturnRows(titleRows)

	cache, err := buildSlugSearchCache(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, 2, cache.entryCount)
	assert.Equal(t, "NES", cache.systemDBIDToID[1])
	assert.Equal(t, "SNES", cache.systemDBIDToID[2])
	assert.Equal(t, int64(1), cache.systemIDToDBID["NES"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildSlugSearchCache_EmptyDB(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery("SELECT DBID, SystemID FROM Systems").
		WillReturnRows(sqlmock.NewRows([]string{"DBID", "SystemID"}))
	mock.ExpectQuery("SELECT DBID, SystemDBID, Slug, SecondarySlug FROM MediaTitles").
		WillReturnRows(sqlmock.NewRows([]string{"DBID", "SystemDBID", "Slug", "SecondarySlug"}))

	cache, err := buildSlugSearchCache(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, 0, cache.entryCount)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildSlugSearchCache_ContextCancelled(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery("SELECT DBID, SystemID FROM Systems").
		WillReturnRows(sqlmock.NewRows([]string{"DBID", "SystemID"}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	// The cancelled context should cause the title query to fail
	mock.ExpectQuery("SELECT DBID, SystemDBID, Slug, SecondarySlug FROM MediaTitles").
		WillReturnError(context.Canceled)

	_, err = buildSlugSearchCache(ctx, db)
	require.Error(t, err)
}

func TestSlugSearchCache_Search_SingleWord(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"super-mario-bros-3", "", 2, 1},
		{"metroid", "", 3, 1},
	}, map[int64]string{1: "NES"})

	results := cache.Search(nil, [][][]byte{{[]byte("mario")}})
	assert.Equal(t, []int64{1, 2}, results)
}

func TestSlugSearchCache_Search_MultiWord(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"super-mario-bros-3", "", 2, 1},
		{"mario-kart", "", 3, 1},
	}, map[int64]string{1: "NES"})

	// AND: must contain both "mario" and "bros"
	results := cache.Search(nil, [][][]byte{
		{[]byte("mario")},
		{[]byte("bros")},
	})
	assert.Equal(t, []int64{1, 2}, results)
}

func TestSlugSearchCache_Search_VariantOR(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"castlevania", "", 1, 1},
		{"castlevania-ii", "", 2, 1},
		{"metroid", "", 3, 1},
	}, map[int64]string{1: "NES"})

	// OR within group: "castle" OR "castel"
	results := cache.Search(nil, [][][]byte{
		{[]byte("castle"), []byte("castel")},
	})
	assert.Equal(t, []int64{1, 2}, results)
}

func TestSlugSearchCache_Search_SystemFiltering(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"super-mario-world", "", 2, 2},
		{"zelda", "", 3, 1},
	}, map[int64]string{1: "NES", 2: "SNES"})

	results := cache.Search([]int64{2}, [][][]byte{{[]byte("mario")}})
	assert.Equal(t, []int64{2}, results)
}

func TestSlugSearchCache_Search_SecondarySlugFallback(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"zelda-link-to-the-past", "zelda-3", 1, 1},
		{"zelda-ocarina-of-time", "", 2, 1},
	}, map[int64]string{1: "NES"})

	// "3" only appears in the secondary slug of entry 1
	results := cache.Search(nil, [][][]byte{
		{[]byte("zelda")},
		{[]byte("3")},
	})
	assert.Equal(t, []int64{1}, results)
}

func TestSlugSearchCache_Search_EmptyVariantGroups(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"zelda", "", 2, 1},
		{"metroid", "", 3, 2},
	}, map[int64]string{1: "NES", 2: "SNES"})

	// Empty variantGroups = browse all
	results := cache.Search(nil, nil)
	assert.Equal(t, []int64{1, 2, 3}, results)

	// With system filter: returns all entries for that system
	results = cache.Search([]int64{1}, nil)
	assert.Equal(t, []int64{1, 2}, results)
}

func TestSlugSearchCache_Search_NoMatches(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
	}, map[int64]string{1: "NES"})

	results := cache.Search(nil, [][][]byte{{[]byte("nonexistent")}})
	assert.Empty(t, results)
}

func TestSlugSearchCache_Search_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	results := cache.Search(nil, [][][]byte{{[]byte("test")}})
	assert.Nil(t, results)
}

func TestSlugSearchCache_ResolveSystemDBIDs(t *testing.T) {
	t.Parallel()
	cache := buildTestCache(nil, map[int64]string{1: "NES", 2: "SNES", 3: "Genesis"})

	result := cache.ResolveSystemDBIDs([]string{"NES", "Genesis"})
	assert.ElementsMatch(t, []int64{1, 3}, result)
}

func TestSlugSearchCache_ResolveSystemDBIDs_Unknown(t *testing.T) {
	t.Parallel()
	cache := buildTestCache(nil, map[int64]string{1: "NES"})

	result := cache.ResolveSystemDBIDs([]string{"NES", "UNKNOWN"})
	assert.Equal(t, []int64{1}, result)
}

func TestSlugSearchCache_ResolveSystemDBIDs_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	result := cache.ResolveSystemDBIDs([]string{"NES"})
	assert.Nil(t, result)
}

// buildSyntheticCache creates a cache with n entries for benchmarking.
// Each entry gets a ~25 byte slug and ~20% have a secondary slug.
func buildSyntheticCache(n int) *SlugSearchCache {
	systems := map[int64]string{
		1: "NES", 2: "SNES", 3: "Genesis", 4: "PSX", 5: "N64",
	}
	cache := &SlugSearchCache{
		slugData:       make([]byte, 0, n*26),
		slugOffsets:    make([]uint32, 0, n+1),
		secSlugData:    make([]byte, 0, n*6),
		secSlugOffsets: make([]uint32, 0, n+1),
		titleDBIDs:     make([]int64, 0, n),
		systemDBIDs:    make([]int64, 0, n),
		systemDBIDToID: systems,
		systemIDToDBID: make(map[string]int64, len(systems)),
		entryCount:     n,
	}
	for dbid, id := range systems {
		cache.systemIDToDBID[id] = dbid
	}

	// Deterministic pseudo-random using simple LCG
	seed := uint32(42)
	nextRand := func() uint32 {
		seed = seed*1103515245 + 12345
		return seed >> 16
	}

	words := []string{
		"super", "mario", "zelda", "sonic", "metroid", "castlevania",
		"mega", "man", "final", "fantasy", "dragon", "quest", "street",
		"fighter", "mortal", "kombat", "donkey", "kong", "kirby", "star",
		"fox", "fire", "emblem", "pokemon", "contra", "ninja", "gaiden",
	}

	numWords := uint32(len(words)) //nolint:gosec // Safe: word list is small
	for i := range n {
		// Build slug from 2-4 random words
		wordCount := 2 + int(nextRand()%3)
		//nolint:gosec // Safe: benchmark data won't overflow uint32
		cache.slugOffsets = append(cache.slugOffsets, uint32(len(cache.slugData)))
		for w := range wordCount {
			if w > 0 {
				cache.slugData = append(cache.slugData, '-')
			}
			word := words[nextRand()%numWords]
			cache.slugData = append(cache.slugData, word...)
		}
		// Append unique suffix to avoid too many duplicates
		suffix := fmt.Sprintf("-%d", i)
		cache.slugData = append(cache.slugData, suffix...)
		cache.slugData = append(cache.slugData, 0)

		// 20% have secondary slugs
		//nolint:gosec // Safe: benchmark data won't overflow uint32
		cache.secSlugOffsets = append(cache.secSlugOffsets, uint32(len(cache.secSlugData)))
		if nextRand()%5 == 0 {
			word := words[nextRand()%numWords]
			cache.secSlugData = append(cache.secSlugData, word...)
			cache.secSlugData = append(cache.secSlugData, fmt.Sprintf("-%d", i)...)
			cache.secSlugData = append(cache.secSlugData, 0)
		}

		cache.titleDBIDs = append(cache.titleDBIDs, int64(i+1))
		cache.systemDBIDs = append(cache.systemDBIDs, int64(1+nextRand()%5))
	}

	// Sentinel offsets
	//nolint:gosec // Safe: test data won't overflow uint32
	cache.slugOffsets = append(cache.slugOffsets, uint32(len(cache.slugData)))
	//nolint:gosec // Safe: test data won't overflow uint32
	cache.secSlugOffsets = append(cache.secSlugOffsets, uint32(len(cache.secSlugData)))

	finalizeCache(cache)
	return cache
}

func BenchmarkSlugSearchCacheSearch_50k(b *testing.B) {
	cache := buildSyntheticCache(50_000)
	query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}
	b.ResetTimer()
	for b.Loop() {
		cache.Search(nil, query)
	}
}

func BenchmarkSlugSearchCacheSearch_250k(b *testing.B) {
	cache := buildSyntheticCache(250_000)
	query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}
	b.ResetTimer()
	for b.Loop() {
		cache.Search(nil, query)
	}
}

// --- ExactSlugMatch tests ---

func TestSlugSearchCache_ExactSlugMatch(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"super-mario-bros-3", "", 2, 1},
		{"metroid", "", 3, 2},
	}, map[int64]string{1: "NES", 2: "SNES"})

	// Exact match
	results := cache.ExactSlugMatch(nil, []byte("super-mario-bros"))
	assert.Equal(t, []int64{1}, results)

	// No match
	results = cache.ExactSlugMatch(nil, []byte("super-mario"))
	assert.Nil(t, results)

	// System filter
	results = cache.ExactSlugMatch([]int64{2}, []byte("metroid"))
	assert.Equal(t, []int64{3}, results)

	// System filter excludes match
	results = cache.ExactSlugMatch([]int64{2}, []byte("super-mario-bros"))
	assert.Nil(t, results)
}

func TestSlugSearchCache_ExactSlugMatch_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	results := cache.ExactSlugMatch(nil, []byte("test"))
	assert.Nil(t, results)
}

// --- ExactSecondarySlugMatch tests ---

func TestSlugSearchCache_ExactSecondarySlugMatch(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"zelda-link-to-the-past", "zelda-3", 1, 1},
		{"zelda-ocarina-of-time", "zelda-5", 2, 1},
		{"metroid", "", 3, 1},
	}, map[int64]string{1: "NES"})

	// Exact secondary slug match
	results := cache.ExactSecondarySlugMatch(nil, []byte("zelda-3"))
	assert.Equal(t, []int64{1}, results)

	// No match (entry has no secondary slug)
	results = cache.ExactSecondarySlugMatch(nil, []byte("metroid"))
	assert.Nil(t, results)

	// Partial match should not work
	results = cache.ExactSecondarySlugMatch(nil, []byte("zelda"))
	assert.Nil(t, results)

	// System filter
	results = cache.ExactSecondarySlugMatch([]int64{1}, []byte("zelda-5"))
	assert.Equal(t, []int64{2}, results)
}

func TestSlugSearchCache_ExactSecondarySlugMatch_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	results := cache.ExactSecondarySlugMatch(nil, []byte("test"))
	assert.Nil(t, results)
}

// --- PrefixSlugMatch tests ---

func TestSlugSearchCache_PrefixSlugMatch(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"super-mario-bros-3", "", 2, 1},
		{"metroid", "", 3, 2},
	}, map[int64]string{1: "NES", 2: "SNES"})

	// Prefix match
	results := cache.PrefixSlugMatch(nil, []byte("super-mario-bros"))
	assert.Equal(t, []int64{1, 2}, results)

	// Shorter prefix
	results = cache.PrefixSlugMatch(nil, []byte("super"))
	assert.Equal(t, []int64{1, 2}, results)

	// No match
	results = cache.PrefixSlugMatch(nil, []byte("zelda"))
	assert.Nil(t, results)

	// System filter
	results = cache.PrefixSlugMatch([]int64{2}, []byte("met"))
	assert.Equal(t, []int64{3}, results)
}

func TestSlugSearchCache_PrefixSlugMatch_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	results := cache.PrefixSlugMatch(nil, []byte("test"))
	assert.Nil(t, results)
}

// --- ExactSlugMatchAny tests ---

func TestSlugSearchCache_ExactSlugMatchAny(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"metroid", "", 2, 1},
		{"zelda", "", 3, 2},
	}, map[int64]string{1: "NES", 2: "SNES"})

	// Multi-slug match
	results := cache.ExactSlugMatchAny(nil, [][]byte{
		[]byte("super-mario-bros"),
		[]byte("zelda"),
	})
	assert.Equal(t, []int64{1, 3}, results)

	// Single match
	results = cache.ExactSlugMatchAny(nil, [][]byte{[]byte("metroid")})
	assert.Equal(t, []int64{2}, results)

	// No match
	results = cache.ExactSlugMatchAny(nil, [][]byte{[]byte("nonexistent")})
	assert.Nil(t, results)

	// Empty slug list
	results = cache.ExactSlugMatchAny(nil, nil)
	assert.Nil(t, results)

	// System filter
	results = cache.ExactSlugMatchAny([]int64{1}, [][]byte{
		[]byte("super-mario-bros"),
		[]byte("zelda"),
	})
	assert.Equal(t, []int64{1}, results)
}

func TestSlugSearchCache_ExactSlugMatchAny_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	results := cache.ExactSlugMatchAny(nil, [][]byte{[]byte("test")})
	assert.Nil(t, results)
}

// --- RandomEntry tests ---

func TestSlugSearchCache_RandomEntry(t *testing.T) {
	t.Parallel()
	cache := buildTestCache([]struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}{
		{"super-mario-bros", "", 1, 1},
		{"metroid", "", 2, 1},
		{"zelda", "", 3, 2},
	}, map[int64]string{1: "NES", 2: "SNES"})

	// Random from all entries
	titleDBID, ok := cache.RandomEntry(nil)
	assert.True(t, ok)
	assert.Contains(t, []int64{1, 2, 3}, titleDBID)

	// Random with system filter
	titleDBID, ok = cache.RandomEntry([]int64{2})
	assert.True(t, ok)
	assert.Equal(t, int64(3), titleDBID)

	// Empty result
	_, ok = cache.RandomEntry([]int64{99})
	assert.False(t, ok)
}

func TestSlugSearchCache_RandomEntry_EmptyCache(t *testing.T) {
	t.Parallel()
	cache := buildTestCache(nil, map[int64]string{1: "NES"})
	_, ok := cache.RandomEntry(nil)
	assert.False(t, ok)
}

func TestSlugSearchCache_RandomEntry_NilCache(t *testing.T) {
	t.Parallel()
	var cache *SlugSearchCache
	_, ok := cache.RandomEntry(nil)
	assert.False(t, ok)
}

func BenchmarkSlugSearchCacheBuild(b *testing.B) {
	b.ReportAllocs()
	// Benchmark cache struct population speed (excludes SQL)
	for b.Loop() {
		buildSyntheticCache(250_000)
	}
}

func BenchmarkSlugSearchCacheMemory(b *testing.B) {
	cache := buildSyntheticCache(250_000)
	b.ReportMetric(float64(cache.Size())/(1024*1024), "MB")
}

func BenchmarkSlugSearchCacheSearch_500k(b *testing.B) {
	b.ReportAllocs()
	cache := buildSyntheticCache(500_000)
	query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}
	b.ResetTimer()
	for b.Loop() {
		cache.Search(nil, query)
	}
}

func BenchmarkSlugSearchCacheBuild_500k(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		buildSyntheticCache(500_000)
	}
}

func BenchmarkSlugSearchCacheMemory_500k(b *testing.B) {
	cache := buildSyntheticCache(500_000)
	b.ReportMetric(float64(cache.Size())/(1024*1024), "MB")
}

func BenchmarkSlugSearchCacheSearch_QueryComplexity(b *testing.B) {
	cache := buildSyntheticCache(500_000)

	b.Run("SingleWord", func(b *testing.B) {
		b.ReportAllocs()
		query := [][][]byte{{[]byte("mario")}}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(nil, query)
		}
	})

	b.Run("TwoWords", func(b *testing.B) {
		b.ReportAllocs()
		query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(nil, query)
		}
	})

	b.Run("ThreeWords", func(b *testing.B) {
		b.ReportAllocs()
		query := [][][]byte{{[]byte("mario")}, {[]byte("super")}, {[]byte("3")}}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(nil, query)
		}
	})

	b.Run("CommonSubstring", func(b *testing.B) {
		b.ReportAllocs()
		query := [][][]byte{{[]byte("the")}}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(nil, query)
		}
	})
}

func BenchmarkSlugSearchCacheSearch_SystemFiltered_500k(b *testing.B) {
	cache := buildSyntheticCache(500_000)
	query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}

	b.Run("NoFilter", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			cache.Search(nil, query)
		}
	})

	b.Run("SingleSystem", func(b *testing.B) {
		b.ReportAllocs()
		systemFilter := []int64{1}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(systemFilter, query)
		}
	})

	b.Run("ThreeSystems", func(b *testing.B) {
		b.ReportAllocs()
		systemFilter := []int64{1, 2, 3}
		b.ResetTimer()
		for b.Loop() {
			cache.Search(systemFilter, query)
		}
	})
}

func BenchmarkSlugSearchCacheSearch_NoMatch_500k(b *testing.B) {
	b.ReportAllocs()
	cache := buildSyntheticCache(500_000)
	query := [][][]byte{{[]byte("zzzznotarealentry")}}
	b.ResetTimer()
	for b.Loop() {
		cache.Search(nil, query)
	}
}

func BenchmarkSlugSearchCacheSearch_Concurrent_500k(b *testing.B) {
	b.ReportAllocs()
	cache := buildSyntheticCache(500_000)
	query := [][][]byte{{[]byte("mario")}, {[]byte("super")}}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			cache.Search(nil, query)
		}
	})
}

// populateBenchTitles inserts systems and titles into a raw *sql.DB for cache
// build benchmarks. Uses batch inserters with the production schema.
func populateBenchTitles(ctx context.Context, b *testing.B, sqlDB *sql.DB, n int) {
	b.Helper()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}

	// Insert 5 systems
	systems := []struct {
		code string
		name string
		id   int64
	}{
		{id: 1, code: "nes", name: "NES"},
		{id: 2, code: "snes", name: "SNES"},
		{id: 3, code: "genesis", name: "Genesis"},
		{id: 4, code: "psx", name: "PSX"},
		{id: 5, code: "n64", name: "N64"},
	}
	for _, sys := range systems {
		if _, execErr := tx.ExecContext(ctx,
			"INSERT INTO Systems (DBID, SystemID, Name) VALUES (?, ?, ?)",
			sys.id, sys.code, sys.name); execErr != nil {
			b.Fatal(execErr)
		}
	}

	// Insert titles via batch inserter
	bi, err := NewBatchInserterWithOptions(
		ctx, tx, "MediaTitles", titleCols, 5000, false)
	if err != nil {
		b.Fatal(err)
	}

	words := []string{
		"super", "mario", "zelda", "sonic", "metroid", "castlevania",
		"mega", "man", "final", "fantasy", "dragon", "quest",
		"street", "fighter", "mortal", "kombat", "donkey", "kong",
	}

	for i := range n {
		id := int64(i + 1)
		sysDBID := int64((i % 5) + 1)
		// Build slug from word combos + unique suffix
		w1 := words[i%len(words)]
		w2 := words[(i*7)%len(words)]
		slug := fmt.Sprintf("%s-%s-%d", w1, w2, i)
		wordCount := 3
		var secSlug any
		if i%5 == 0 {
			secSlug = fmt.Sprintf("%s-%d", w1, i)
		}
		if err := bi.Add(id, sysDBID, slug, slug, len(slug), wordCount, secSlug); err != nil {
			b.Fatal(err)
		}
	}

	if err := bi.Close(); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkSlugSearchCacheBuild_FromDB(b *testing.B) {
	sizes := []struct {
		name string
		n    int
	}{
		{name: "10k", n: 10_000},
		{name: "50k", n: 50_000},
	}

	for _, sz := range sizes {
		b.Run(sz.name, func(b *testing.B) {
			b.ReportAllocs()
			sqlDB, cleanup := newBenchSQLite(b)
			ctx := context.Background()
			populateBenchTitles(ctx, b, sqlDB, sz.n)
			b.ResetTimer()
			for b.Loop() {
				_, err := buildSlugSearchCache(ctx, sqlDB)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			cleanup()
		})
	}
}

// TestCompactTrigramDeltas_PreservesSearchResults is the correctness gate for
// folding delta layers into the CSR index. Compaction rebuilds the trigram
// index over a cache that also carries tombstoned entries from earlier
// refreshes, and it recomputes the frequency cap against the current entry
// count rather than the count the original CSR was built with — either could
// silently change which entries a query returns.
func TestCompactTrigramDeltas_PreservesSearchResults(t *testing.T) {
	t.Parallel()

	type entry = struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}

	systems := map[int64]string{1: "SNES", 2: "NES", 3: "Genesis"}
	base := buildTestCache([]entry{
		{slug: "super-mario-world", secSlug: "mario-world", titleDBID: 10, systemDBID: 1},
		{slug: "super-metroid", titleDBID: 11, systemDBID: 1},
		{slug: "super-mario-bros", secSlug: "mario-bros", titleDBID: 20, systemDBID: 2},
		{slug: "the-legend-of-zelda", titleDBID: 21, systemDBID: 2},
	}, systems)
	base.complete = true

	// Refresh two systems so the cache carries both tombstoned base entries and
	// several delta layers, then a third that was never in the base.
	cache := base
	for _, refresh := range []struct {
		systemID   string
		entries    []entry
		systemDBID int64
	}{
		{systemID: "SNES", systemDBID: 1, entries: []entry{
			{slug: "super-mario-world", secSlug: "mario-world", titleDBID: 10, systemDBID: 1},
			{slug: "super-mario-kart", titleDBID: 12, systemDBID: 1},
		}},
		{systemID: "NES", systemDBID: 2, entries: []entry{
			{slug: "super-mario-bros", secSlug: "mario-bros", titleDBID: 20, systemDBID: 2},
		}},
		{systemID: "Genesis", systemDBID: 3, entries: []entry{
			{slug: "sonic-the-hedgehog", titleDBID: 30, systemDBID: 3},
			{slug: "super-hang-on", titleDBID: 31, systemDBID: 3},
		}},
	} {
		fragment := buildTestCache(refresh.entries, map[int64]string{refresh.systemDBID: refresh.systemID})
		fragment.coveredSystems = map[string]struct{}{refresh.systemID: {}}
		cache = cache.withoutSystems([]string{refresh.systemID})
		cache = mergeSlugSearchCaches(cache, fragment)
	}
	require.NotEmpty(t, cache.trigramDeltas, "setup must leave delta layers to compact")

	queries := map[string][][][]byte{
		"matches across systems": {{[]byte("super")}},
		"matches one title":      {{[]byte("metroid")}},
		"matches secondary slug": {{[]byte("mario-world")}},
		"matches replaced entry": {{[]byte("mario-kart")}},
		"matches nothing":        {{[]byte("castlevania")}},
		"two required fragments": {{[]byte("super")}, {[]byte("mario")}},
		"system never in base":   {{[]byte("hedgehog")}},
	}
	scopes := map[string][]int64{
		"all systems": nil,
		"SNES only":   {1},
		"NES+Genesis": {2, 3},
	}

	before := make(map[string][]int64)
	for queryName, query := range queries {
		for scopeName, scope := range scopes {
			got := cache.Search(scope, query)
			sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
			before[queryName+"/"+scopeName] = got
		}
	}

	compactTrigramDeltas(cache)
	require.Empty(t, cache.trigramDeltas, "compaction must clear delta layers")

	for queryName, query := range queries {
		for scopeName, scope := range scopes {
			got := cache.Search(scope, query)
			sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
			assert.Equal(t, before[queryName+"/"+scopeName], got,
				"compaction changed results for %s / %s", queryName, scopeName)
		}
	}

	// Guard against the whole comparison passing vacuously on empty results.
	assert.NotEmpty(t, cache.Search(nil, [][][]byte{{[]byte("super")}}),
		"query fixture must actually match entries")
}

// TestMergeIntoEmptyBaseBuildsTrigramIndex covers the case where a refresh
// fragment is merged into a cache that exists but holds no entries — a cache
// built before any system was indexed, or one whose entries have all been
// tombstoned by withoutSystems.
//
// Search's unfiltered path keys off trigramPostings, so if the merge only
// records a delta layer the whole cache stays on linearSearch until enough
// further refreshes accumulate to trigger compaction. Assert the index exists,
// not just that results are correct: results are correct either way, which is
// exactly what makes the regression invisible without this.
func TestMergeIntoEmptyBaseBuildsTrigramIndex(t *testing.T) {
	t.Parallel()

	type entry = struct {
		slug       string
		secSlug    string
		titleDBID  int64
		systemDBID int64
	}

	base := buildTestCache([]entry{}, map[int64]string{})
	base.coveredSystems = map[string]struct{}{}
	require.Zero(t, base.entryCount, "base must be a real but empty cache, not nil")

	fragment := buildTestCache([]entry{
		{slug: "super-mario-world", secSlug: "mario-world", titleDBID: 10, systemDBID: 1},
		{slug: "super-metroid", titleDBID: 11, systemDBID: 1},
	}, map[int64]string{1: "SNES"})
	fragment.coveredSystems = map[string]struct{}{"SNES": {}}

	merged := mergeSlugSearchCaches(base, fragment)

	require.Equal(t, 2, merged.entryCount)
	assert.NotEmpty(t, merged.trigramPostings,
		"an empty base leaves nothing to layer a delta on, so the merge must build the CSR index; "+
			"without it Search takes the linear path over every entry")
	assert.Empty(t, merged.trigramDeltas,
		"the index covers every entry, so there should be no delta layer left to compact")

	assert.ElementsMatch(t, []int64{10, 11}, merged.Search(nil, [][][]byte{{[]byte("super")}}))
	assert.ElementsMatch(t, []int64{10}, merged.Search(nil, [][][]byte{{[]byte("mario-world")}}))
	assert.Empty(t, merged.Search(nil, [][][]byte{{[]byte("castlevania")}}))
}

// searchSystemsLinear is the system-filtered search as it was before it used
// the trigram index: every entry in the systems' ranges, checked in turn.
func searchSystemsLinear(c *SlugSearchCache, systemDBIDs []int64, variantGroups [][][]byte) []int64 {
	var out []int64
	for _, sysID := range systemDBIDs {
		r, ok := c.systemRanges[sysID]
		if !ok {
			continue
		}
		for i := r[0]; i < r[1]; i++ {
			if c.matchesVariantGroups(i, variantGroups) {
				out = append(out, c.titleDBIDs[i])
			}
		}
	}
	slices.Sort(out)
	return out
}

// A system-filtered search must find exactly what scanning the systems'
// ranges finds, whether or not the trigram index can narrow the query.
func TestSlugSearchCache_SystemFilteredSearchMatchesLinearScan(t *testing.T) {
	t.Parallel()
	cache := buildSyntheticCache(20_000)
	queries := [][][][]byte{
		{{[]byte("mario")}},
		{{[]byte("mario")}, {[]byte("super")}},
		{{[]byte("zelda"), []byte("metroid")}},
		{{[]byte("kong")}, {[]byte("1")}},
		{{[]byte("ma")}},
		{{[]byte("s")}},
		{{[]byte("ninja-gaiden")}},
		{{[]byte("zzznotthere")}},
		{{[]byte("fox"), []byte("x")}},
	}
	filters := [][]int64{{1, 2, 3, 4, 5}, {1}, {2, 4}, {5, 3, 1}, {9}}
	for _, q := range queries {
		for _, systems := range filters {
			got := cache.Search(systems, q)
			slices.Sort(got)
			want := searchSystemsLinear(cache, systems, q)
			assert.ElementsMatch(t, want, got, "query %q systems %v", q, systems)
		}
	}
}

func BenchmarkSlugSearchCacheSearch_AllSystemsFilter_500k(b *testing.B) {
	cache := buildSyntheticCache(500_000)
	all := []int64{1, 2, 3, 4, 5}
	for _, tc := range []struct {
		name  string
		query [][][]byte
	}{
		{"TwoWords", [][][]byte{{[]byte("mario")}, {[]byte("super")}}},
		{"OneWord", [][][]byte{{[]byte("metroid")}}},
		{"Short", [][][]byte{{[]byte("ma")}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				cache.Search(all, tc.query)
			}
		})
	}
}

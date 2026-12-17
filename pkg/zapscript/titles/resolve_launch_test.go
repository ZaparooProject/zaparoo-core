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

package titles

import (
	"context"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A launch reads a cached answer in one query without the media's tags; it
// starts the same media a full read of the cached answer names.
func TestResolveTitle_ForLaunchCacheHitNamesTheSameMedia(t *testing.T) {
	t.Parallel()
	db, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	scantest.IndexMediaPaths(t, db, "NES",
		"/games/NES/Super Mario Bros (USA).nes",
		"/games/NES/Zelda (USA).nes",
	)
	ctx := context.Background()

	params := ResolveParams{MediaDB: db, SystemID: "NES", GameName: "Super Mario Bros", MediaType: slugs.MediaTypeGame}
	full, err := ResolveTitle(ctx, &params)
	require.NoError(t, err)
	// The first resolution caches itself in the background; store it here
	// so the next reads are hits.
	require.NoError(t, db.SetCachedSlugResolution(ctx, "NES", "supermariobrothers", nil, database.SlugResolution{
		MediaDBID: full.Result.MediaID, Strategy: full.Strategy, Confidence: full.Confidence,
	}))

	cached, err := ResolveTitle(ctx, &params)
	require.NoError(t, err)
	launchParams := params
	launchParams.ForLaunch = true
	forLaunch, err := ResolveTitle(ctx, &launchParams)
	require.NoError(t, err)

	assert.Equal(t, cached.Strategy, forLaunch.Strategy)
	assert.InDelta(t, cached.Confidence, forLaunch.Confidence, 0)
	assert.Equal(t, cached.Result.MediaID, forLaunch.Result.MediaID)
	assert.Equal(t, cached.Result.SystemID, forLaunch.Result.SystemID)
	assert.Equal(t, cached.Result.Path, forLaunch.Result.Path)
	assert.Equal(t, cached.Result.Name, forLaunch.Result.Name)
	assert.Equal(t, "/games/NES/Super Mario Bros (USA).nes", forLaunch.Result.Path)
}

// A cached answer naming media that has since gone missing is not used: the
// title is resolved again, as it is when the cached answer is read in full.
func TestResolveTitle_ForLaunchIgnoresCachedMissingMedia(t *testing.T) {
	t.Parallel()
	db, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	scantest.IndexMediaPaths(t, db, "NES", "/games/NES/Super Mario Bros (USA).nes")
	ctx := context.Background()

	params := ResolveParams{
		MediaDB: db, SystemID: "NES", GameName: "Super Mario Bros", MediaType: slugs.MediaTypeGame, ForLaunch: true,
	}
	first, err := ResolveTitle(ctx, &params)
	require.NoError(t, err)

	// The game moved: the old row is left missing and a new one holds the
	// title. A cached answer still naming the old row is stale.
	scantest.IndexMediaPaths(t, db, "NES", "/games/NES/Moved/Super Mario Bros (USA).nes")
	_, err = db.GetMediaByDBID(ctx, first.Result.MediaID)
	require.Error(t, err, "the old row should be missing")
	require.NoError(t, db.SetCachedSlugResolution(ctx, "NES", "supermariobrothers", nil, database.SlugResolution{
		MediaDBID: first.Result.MediaID, Strategy: first.Strategy, Confidence: first.Confidence,
	}))

	again, err := ResolveTitle(ctx, &params)
	require.NoError(t, err)
	assert.Equal(t, "/games/NES/Moved/Super Mario Bros (USA).nes", again.Result.Path)
}

// A resolution made for a launch is cached only when the caller says the
// launch is done, so the write does not compete with the launch.
func TestResolveTitle_ForLaunchCachesOnlyOnWriteCache(t *testing.T) {
	t.Parallel()
	db, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	scantest.IndexMediaPaths(t, db, "NES", "/games/NES/Super Mario Bros (USA).nes")
	ctx := context.Background()

	result, err := ResolveTitle(ctx, &ResolveParams{
		MediaDB: db, SystemID: "NES", GameName: "Super Mario Bros", MediaType: slugs.MediaTypeGame, ForLaunch: true,
	})
	require.NoError(t, err)
	_, cached := db.GetCachedSlugResolution(ctx, "NES", "supermariobrothers", nil)
	assert.False(t, cached, "cached before the launch was done")

	result.WriteCache()
	require.Eventually(t, func() bool {
		_, cached := db.GetCachedSlugResolution(ctx, "NES", "supermariobrothers", nil)
		return cached
	}, 5*time.Second, 10*time.Millisecond)
	result.WriteCache() // a second call has nothing left to write
}

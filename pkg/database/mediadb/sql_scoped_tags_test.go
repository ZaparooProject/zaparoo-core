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
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scopedTagsFixture is a small favorites list:
//   - NES Alpha: favorite, publisher capcom on the file, genre action on the
//     file and the title, genre action:platformer on the title;
//   - NES Alpha (Rev A): Alpha's title, not a favorite;
//   - SNES Beta: favorite, genre rpg, no publisher;
//   - SNES Gamma: favorite and hidden, publisher capcom, no genre;
//   - SNES Delta: not a favorite, publisher konami.
type scopedTagsFixture struct {
	mediaDB *MediaDB
	nes     database.System
}

func newScopedTagsFixture(t *testing.T) *scopedTagsFixture {
	t.Helper()
	mediaDB, cleanup := setupTempMediaDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	find := func(system database.System, path string) database.Media {
		t.Helper()
		media, err := mediaDB.FindMedia(database.Media{SystemDBID: system.DBID, Path: path})
		require.NoError(t, err)
		return media
	}
	tagMedia := func(media database.Media, refs ...database.MediaTagRef) {
		t.Helper()
		require.NoError(t, mediaDB.UpdateMediaTags(ctx, media.DBID, nil, refs))
	}
	favorite := database.MediaTagRef{Type: "user", Tag: "favorite"}

	alphaPath := filepath.Join("roms", "nes", "alpha.nes")
	nes := insertSystemWithMedia(t, mediaDB, "NES", "Alpha", alphaPath)
	alpha := find(nes, alphaPath)
	revPath := filepath.Join("roms", "nes", "alpha-rev-a.nes")
	require.NoError(t, mediaDB.BeginTransaction(false))
	_, err := mediaDB.InsertMedia(database.Media{
		SystemDBID:     nes.DBID,
		MediaTitleDBID: alpha.MediaTitleDBID,
		Path:           revPath,
		ParentDir:      filepath.ToSlash(filepath.Dir(revPath)) + "/",
		SortName:       "Alpha",
	})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	betaPath := filepath.Join("roms", "snes", "beta.sfc")
	snes := insertSystemWithMedia(t, mediaDB, "SNES", "Beta", betaPath)
	gammaPath := filepath.Join("roms", "snes", "gamma.sfc")
	insertSystemMedia(t, mediaDB, snes, "Gamma", gammaPath)
	deltaPath := filepath.Join("roms", "snes", "delta.sfc")
	insertSystemMedia(t, mediaDB, snes, "Delta", deltaPath)
	beta := find(snes, betaPath)
	gamma := find(snes, gammaPath)
	delta := find(snes, deltaPath)

	tagMedia(alpha, favorite,
		database.MediaTagRef{Type: "publisher", Tag: "capcom"},
		database.MediaTagRef{Type: "genre", Tag: "action"})
	require.NoError(t, mediaDB.UpsertMediaTitleTags(ctx, alpha.MediaTitleDBID, []database.TagInfo{
		{Type: "genre", Tag: "action"},
		{Type: "genre", Tag: "action:platformer"},
	}))
	tagMedia(beta, favorite)
	require.NoError(t, mediaDB.UpsertMediaTitleTags(ctx, beta.MediaTitleDBID, []database.TagInfo{
		{Type: "genre", Tag: "rpg"},
	}))
	tagMedia(gamma, favorite,
		database.MediaTagRef{Type: "user", Tag: "hidden"},
		database.MediaTagRef{Type: "publisher", Tag: "capcom"})
	tagMedia(delta, database.MediaTagRef{Type: "publisher", Tag: "konami"})

	return &scopedTagsFixture{mediaDB: mediaDB, nes: nes}
}

func favoriteFilter() []zapscript.TagFilter {
	return []zapscript.TagFilter{{Type: "user", Value: "favorite", Operator: zapscript.TagOperatorAND}}
}

// tagCounts maps "type:tag" to its count.
func tagCounts(infos []database.TagInfo) map[string]int64 {
	out := make(map[string]int64, len(infos))
	for _, info := range infos {
		out[info.Type+":"+info.Tag] = info.Count
	}
	return out
}

func TestScopedTagCounts_CountsEachMediaOncePerTag(t *testing.T) {
	t.Parallel()
	f := newScopedTagsFixture(t)

	result, err := f.mediaDB.ScopedTagCounts(context.Background(), &database.ScopedTagsQuery{
		Tags:  favoriteFilter(),
		Types: []string{"publisher", "genre"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{
		"genre:action":            1,
		"genre:action:platformer": 1,
		"genre:rpg":               1,
		"publisher:capcom":        2,
	}, tagCounts(result.Tags))
	assert.Equal(t, map[string]int{"publisher": 1, "genre": 1}, result.Untagged)
}

func TestScopedTagCounts_ExcludesHidden(t *testing.T) {
	t.Parallel()
	f := newScopedTagsFixture(t)

	result, err := f.mediaDB.ScopedTagCounts(context.Background(), &database.ScopedTagsQuery{
		Tags:          favoriteFilter(),
		Types:         []string{"publisher"},
		ExcludeHidden: true,
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"publisher:capcom": 1}, tagCounts(result.Tags))
	assert.Equal(t, map[string]int{"publisher": 1}, result.Untagged)
}

func TestScopedTagCounts_RollupCountsOncePerParent(t *testing.T) {
	t.Parallel()
	f := newScopedTagsFixture(t)

	result, err := f.mediaDB.ScopedTagCounts(context.Background(), &database.ScopedTagsQuery{
		Tags:   favoriteFilter(),
		Types:  []string{"genre"},
		Rollup: true,
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"genre:action": 1, "genre:rpg": 1}, tagCounts(result.Tags))
	assert.Equal(t, map[string]int{"genre": 1}, result.Untagged)
}

func TestScopedTagCounts_SystemsAndUntaggedScope(t *testing.T) {
	t.Parallel()
	f := newScopedTagsFixture(t)
	ctx := context.Background()

	nes, err := systemdefs.GetSystem("NES")
	require.NoError(t, err)
	onNES, err := f.mediaDB.ScopedTagCounts(ctx, &database.ScopedTagsQuery{
		Systems: []systemdefs.System{*nes},
		Tags:    favoriteFilter(),
		Types:   []string{"publisher"},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"publisher:capcom": 1}, tagCounts(onNES.Tags))
	assert.Equal(t, map[string]int{"publisher": 0}, onNES.Untagged)

	noPublisher, err := f.mediaDB.ScopedTagCounts(ctx, &database.ScopedTagsQuery{
		Tags: append(favoriteFilter(), filters.Untagged("publisher")),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"genre:rpg": 1, "user:favorite": 1}, tagCounts(noPublisher.Tags))
	assert.Nil(t, noPublisher.Untagged)
}

func TestUntaggedFilter_SearchAndSystemCounts(t *testing.T) {
	t.Parallel()
	f := newScopedTagsFixture(t)
	ctx := context.Background()

	search := func(tagFilters []zapscript.TagFilter) []string {
		t.Helper()
		results, err := f.mediaDB.SearchMediaWithFilters(ctx, &database.SearchFilters{
			Systems: systemdefs.AllSystems(),
			Tags:    tagFilters,
			Sort:    "name-asc",
			Limit:   100,
		})
		require.NoError(t, err)
		names := make([]string, 0, len(results))
		for i := range results {
			names = append(names, results[i].Name)
		}
		return names
	}

	assert.Equal(t, []string{"Beta"}, search(append(favoriteFilter(), filters.Untagged("publisher"))))
	assert.Equal(t, []string{"Gamma"}, search(append(favoriteFilter(), filters.Untagged("genre"))))
	// A title-level tag counts: the untagged revision shares Alpha's genre.
	assert.Equal(t, []string{"Delta", "Gamma"}, search([]zapscript.TagFilter{filters.Untagged("genre")}))

	counts, err := f.mediaDB.SystemMediaCounts(ctx, append(favoriteFilter(), filters.Untagged("publisher")), false)
	require.NoError(t, err)
	assert.Equal(t, []database.SystemMediaCount{{SystemID: "SNES", Count: 1}}, counts)

	// Negative only: Alpha's revision, Beta.
	counts, err = f.mediaDB.SystemMediaCounts(ctx, []zapscript.TagFilter{filters.Untagged("publisher")}, false)
	require.NoError(t, err)
	assert.Equal(t, []database.SystemMediaCount{
		{SystemID: "NES", Count: 1},
		{SystemID: "SNES", Count: 1},
	}, counts)
}

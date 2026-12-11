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

package retroachievements

import (
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplitTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in     string
		title  string
		labels []string
	}{
		{"Super Mario Bros.", "Super Mario Bros.", nil},
		{"~Hack~ Super Mario Bros. 3: Mix", "Super Mario Bros. 3: Mix", []string{"hack"}},
		{"~Homebrew~ ~Prototype~ Thing", "Thing", []string{"homebrew", "prototype"}},
		{"Pok&eacute;mon Red ~Hack~", "Pokémon Red", []string{"hack"}},
		{"  Spaced  ", "Spaced", nil},
	} {
		title, labels := splitTitle(tc.in)
		assert.Equal(t, tc.title, title, tc.in)
		assert.Equal(t, tc.labels, labels, tc.in)
	}
}

func TestIsSubset(t *testing.T) {
	t.Parallel()
	assert.True(t, isSubset("Super Mario Bros. [Subset - Bonus]"))
	assert.True(t, isSubset("Zelda [subset-Speedrun]"))
	assert.False(t, isSubset("Super Mario Bros."))
	assert.False(t, isSubset("Subset Wars"))
}

func TestListIndexByTitle(t *testing.T) {
	t.Parallel()
	list := []listEntry{
		{ID: 1, Title: "Contra"},
		{ID: 2, Title: "~Hack~ Contra"},
		{ID: 3, Title: "~Hack~ Rockman Hack"},
		{ID: 4, Title: "Twin"},
		{ID: 5, Title: "Twin"},
		{ID: 6, Title: "Bonus [Subset - Bonus]"},
		{ID: 7, Title: "~Hack~ Two Hacks"},
		{ID: 8, Title: "~Homebrew~ Two Hacks"},
	}
	idx := newListIndex(list, slugs.MediaTypeGame)

	require.NotNil(t, idx.byTitle(slugOf("Contra")))
	assert.Equal(t, flexInt(1), idx.byTitle(slugOf("Contra")).ID, "a plain title wins over a labelled one")
	require.NotNil(t, idx.byTitle(slugOf("Rockman Hack")))
	assert.Equal(t, flexInt(3), idx.byTitle(slugOf("Rockman Hack")).ID,
		"a labelled title matches when it is the only one")
	assert.Nil(t, idx.byTitle(slugOf("Twin")), "two games with one title match neither")
	assert.Nil(t, idx.byTitle(slugOf("Two Hacks")), "two labelled games with one title match neither")
	assert.Nil(t, idx.byTitle(slugOf("Bonus")), "a subset is never matched by title")
	assert.Nil(t, idx.byTitle(""))
}

func TestBuildMetadata(t *testing.T) {
	t.Parallel()
	r := &run{unmapped: &scraper.UnmappedValues{}}
	entry := &listEntry{ID: 99, Title: "~Hack~ ~Test Kit~ Mario", NumAchievements: 12, Points: 150}
	game := &gameDetails{
		Title: "~Hack~ Mario", Publisher: "Nintendo", Developer: "Nintendo EAD, Someone Else",
		Genre: "Platforming, Horror, Interpretive Dance", Released: "June 2, 1992",
	}
	w := r.buildMetadata(entry, game)

	props := map[string]string{}
	for _, p := range w.MediaProps {
		props[p.TypeTag] = p.Text
	}
	assert.Equal(t, "99", props[tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsID)])
	assert.Equal(t, "12", props[tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsCount)])
	assert.Equal(t, "150", props[tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsPoints)])

	media := tagStrings(w.MediaTags)
	assert.Contains(t, media, string(tags.TagTypeAchievements)+":"+string(tags.TagAchievementsRetroAchievements))
	assert.Contains(t, media, string(tags.TagTypeUnlicensed)+":"+string(tags.TagUnlicensedHack))

	title := tagStrings(w.TitleTags)
	assert.Contains(t, title, "year:1992")
	assert.Contains(t, title, string(tags.TagTypePublisher)+":"+string(tags.NormalizeCompanyName("Nintendo")))
	assert.Contains(t, title, string(tags.TagTypeGenre)+":"+string(tags.TagGameGenreActionPlatformer))
	assert.Contains(t, title, string(tags.TagTypeTheme)+":horror")
	assert.Contains(t, title, string(tags.TagTypeGenre)+":"+string(tags.TagGameGenreNotAGame))
	assert.Contains(t, title, string(tags.TagTypeGenre)+":"+string(tags.TagGameGenreNotAGameTest))
	assert.Zero(t, r.unmapped.Count(tags.TagTypeRelease), "~Test Kit~ is mapped")
	for _, tg := range append(append([]database.TagInfo(nil), w.TitleTags...), w.MediaTags...) {
		assert.True(t, tags.IsValidTagValue(tags.TagType(tg.Type), tg.Tag), tg.Type+":"+tg.Tag)
	}
}

func TestBuildMetadataDimensionalPlatforming(t *testing.T) {
	t.Parallel()
	r := &run{unmapped: &scraper.UnmappedValues{}}
	// The genre text the server gives Super Boss Gaiden (SNES).
	w := r.buildMetadata(&listEntry{ID: 8475, Title: "~Homebrew~ Super Boss Gaiden"},
		&gameDetails{Genre: "2D Platforming, Beat 'em Up"})
	assert.Contains(t, tagStrings(w.TitleTags), string(tags.TagTypeGenre)+":"+string(tags.TagGameGenreActionPlatformer))
}

func TestBuildMetadataNoSetNoAchievementsTag(t *testing.T) {
	t.Parallel()
	r := &run{unmapped: &scraper.UnmappedValues{}}
	w := r.buildMetadata(&listEntry{ID: 5, Title: "Quiet"}, nil)
	assert.Empty(t, w.MediaTags)
	assert.Empty(t, w.TitleTags)
	require.Len(t, w.MediaProps, 1)
	assert.Equal(t, tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsID), w.MediaProps[0].TypeTag)
}

func TestBuildMetadataRetiredPageAndHomebrewConsoles(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	r := &run{unmapped: unmapped}
	w := r.buildMetadata(&listEntry{ID: 9, Title: "~Z~ Old Page"}, nil)
	assert.Empty(t, w.MediaTags)
	assert.Zero(t, unmapped.Count(tags.TagTypeRelease), "~Z~ is not an unmapped label")

	w = r.buildMetadata(&listEntry{ID: 10, Title: "Cart", ConsoleID: 72}, nil)
	assert.Contains(t, tagStrings(w.MediaTags), string(tags.TagTypeRelease)+":"+string(tags.TagReleaseHomebrew),
		"every WASM-4 game is homebrew")
}

func TestListIndexMatchesRetiredPagesByHashOnly(t *testing.T) {
	t.Parallel()
	idx := newListIndex([]listEntry{
		{ID: 1, Title: "~Z~ Mario", Hashes: []string{"0123456789abcdef0123456789abcdef"}},
	}, "")
	assert.Nil(t, idx.byTitle("mario"), "a retired page never wins a title match")
	assert.NotNil(t, idx.byHash["0123456789abcdef0123456789abcdef"])

	other := newListIndex([]listEntry{{ID: 2, Title: "~Hack~ Mario"}}, "")
	assert.NotNil(t, other.byTitle("mario"), "another labelled page still matches by title")
}

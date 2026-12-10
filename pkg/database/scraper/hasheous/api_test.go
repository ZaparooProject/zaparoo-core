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

package hasheous

import (
	"encoding/json"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLookupReply(t *testing.T) {
	t.Parallel()
	var r lookupReply
	require.NoError(t, json.Unmarshal([]byte(lookupFixture), &r))
	assert.Equal(t, flexInt(4242), r.ID)
	require.Len(t, r.Signatures["NoIntros"], 1)
	assert.Equal(t, map[string]string{"en": "English"}, r.Signatures["NoIntros"][0].Game.languages())
	assert.Equal(t, "Japan", r.Signatures["TOSEC"][0].Game.countries()["JP"])
	require.Len(t, r.Metadata, 8)
	assert.True(t, r.Metadata[0].mapped())
	assert.False(t, r.Metadata[3].mapped(), "NotMapped with no ID")
	require.Len(t, r.Attributes, 4)
	require.NotNil(t, r.Attributes[3].Link)

	// Without returnAllSources the best match comes alone, and IDs may be
	// numbers.
	var single lookupReply
	require.NoError(t, json.Unmarshal([]byte(`{"id": "17", "signature": {"game": {"year": "1990"}},
		"metadata": [{"id": 358, "status": "Mapped", "source": "IGDB"}]}`), &single))
	assert.Equal(t, flexInt(17), single.ID)
	require.NotNil(t, single.Signature)
	assert.Equal(t, "1990", single.Signature.Game.Year)
	assert.Equal(t, flexString("358"), single.Metadata[0].ID)
}

func TestParseIGDBGame(t *testing.T) {
	t.Parallel()
	var g igdbGame
	require.NoError(t, json.Unmarshal([]byte(gameFixture), &g))
	assert.Equal(t, flexInt(358), g.ID)
	assert.Equal(t, "1985", g.FirstReleaseDate.year())
	assert.Equal(t, []int64{8, 31, 33}, g.Genres.ids())
	assert.Equal(t, []int64{11, 12}, g.Screenshots.ids(), "an expanded list keeps its order")
	assert.Equal(t, []int64{21}, g.Artworks.ids())
	assert.Equal(t, int64(31), g.Franchise.id)
	assert.True(t, g.Cover.set())
	var cover igdbImage
	require.True(t, g.Cover.decode(&cover))
	assert.Equal(t, "co1abc", cover.ImageID)
	assert.False(t, g.Franchise.decode(&igdbNamed{}), "a bare ID has nothing to decode")
	require.NotNil(t, g.AggregatedRating)
	assert.InDelta(t, 90.2, *g.AggregatedRating, 0.001)
}

func TestFlexDate(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`"1985-09-13T00:00:00+00:00"`: "1985",
		`"1985-09-13T00:00:00"`:       "1985",
		`"1991-02-03"`:                "1991",
		`495331200`:                   "1985",
		`-1`:                          "1969",
		`null`:                        "",
		`"soon"`:                      "",
		`0`:                           "",
		`{}`:                          "",
	} {
		var d flexDate
		require.NoError(t, d.UnmarshalJSON([]byte(in)), in)
		assert.Equal(t, want, d.year(), in)
	}
}

func TestRefListForms(t *testing.T) {
	t.Parallel()
	var l refList
	require.NoError(t, json.Unmarshal([]byte(`[3, "4", {"id": 5}, null]`), &l))
	assert.Equal(t, []int64{3, 4, 5}, l.ids())
	require.NoError(t, json.Unmarshal([]byte(`{"9": {"name": "x"}, "8": {"id": 8}}`), &l))
	assert.Equal(t, []int64{9, 8}, l.ids(), "the key fills a missing ID")
	require.NoError(t, json.Unmarshal([]byte(`null`), &l))
	assert.Empty(t, l)
	require.Error(t, json.Unmarshal([]byte(`"text"`), &l))
	require.Error(t, json.Unmarshal([]byte(`[true]`), &l))
}

func TestFlexIntForms(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]flexInt{`12`: 12, `"12"`: 12, `12.0`: 12, `""`: 0, `null`: 0} {
		var f flexInt
		require.NoError(t, f.UnmarshalJSON([]byte(in)), in)
		assert.Equal(t, want, f, in)
	}
	for _, in := range []string{`1.5`, `"x"`, `1e300`} {
		var f flexInt
		require.Error(t, f.UnmarshalJSON([]byte(in)), in)
	}
}

func TestValidID(t *testing.T) {
	t.Parallel()
	assert.True(t, validID("IGDB", "358"))
	assert.True(t, validID("SteamGridDb", "a-b_c.d:e"))
	assert.False(t, validID("IGDB", ""))
	assert.False(t, validID("IGDB", "has space"))
	assert.False(t, validID("IGDB", "https://x"))
	assert.True(t, validID("Wikipedia", "https://en.wikipedia.org/wiki/Super_Mario_Bros."))
	assert.False(t, validID("Wikipedia", "http://en.wikipedia.org/wiki/X"))
	assert.False(t, validID("Wikipedia", "https://user:pw@en.wikipedia.org/wiki/X"))
	assert.False(t, validID("Wikipedia", "https://wikipedia.org.evil.example/wiki/X"))
}

func TestDATRegion(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ code, name, want string }{
		{"AS", "Asia", "asia"},
		{"World", "Worldwide", "world"},
		{"US", "United States", "us"},
		{"JP", "Japan", "jp"},
		{"EU", "Europe", "eu"},
	} {
		v, ok := datRegion(c.code, c.name)
		require.True(t, ok, c.code)
		assert.Equal(t, tags.TagValue(c.want), v, c.code)
	}
	_, ok := datRegion("ZZ", "Nowhere")
	assert.False(t, ok)
}

func TestMappingTablesHoldValidValues(t *testing.T) {
	t.Parallel()
	for id, values := range genreTags {
		for _, v := range values {
			assert.True(t, tags.IsValidTagValue(tags.TagTypeGenre, string(v)), "genre %d: %s", id, v)
		}
	}
	for id, values := range themeGenres {
		for _, v := range values {
			assert.True(t, tags.IsValidTagValue(tags.TagTypeGenre, string(v)), "theme %d: %s", id, v)
		}
	}
	for id, pairs := range modeTags {
		for _, p := range pairs {
			assert.True(t, tags.IsValidTagValue(p.Type, string(p.Value)), "mode %d: %s", id, p.Value)
		}
	}
	for id, p := range perspectiveTags {
		assert.True(t, tags.IsValidTagValue(p.Type, string(p.Value)), "perspective %d: %s", id, p.Value)
	}
	for id, name := range themeNames {
		_, ok := tags.LookupTheme(name)
		assert.True(t, ok, "theme %d: %s", id, name)
		assert.NotContains(t, themeGenres, id, "theme %d is in both tables", id)
	}
	for id := range genreTags {
		assert.NotContains(t, genreNames, id, "genre %d is mapped and listed as unmapped", id)
	}
	for source, v := range idProperties {
		assert.Contains(t, tags.PropertyTypeTag(v), "property:", source)
	}
}

func TestGenreContextTags(t *testing.T) {
	t.Parallel()
	refs := func(ids ...int64) refList {
		out := make(refList, 0, len(ids))
		for _, id := range ids {
			out = append(out, ref{id: id})
		}
		return out
	}
	genre := func(values ...tags.TagValue) []tagPair {
		out := make([]tagPair, 0, len(values))
		for _, v := range values {
			out = append(out, tagPair{Type: tags.TagTypeGenre, Value: v})
		}
		return out
	}
	for _, c := range []struct {
		name   string
		want   []tagPair
		game   igdbGame
		id     int64
		wantOK bool
	}{
		{
			name:   "side view beat 'em up is a brawler",
			id:     igdbGenreBeatEmUp,
			game:   igdbGame{Genres: refs(igdbGenreBeatEmUp), PlayerPerspectives: refs(igdbPerspectiveSide)},
			want:   genre(tags.TagGameGenreBrawler),
			wantOK: true,
		},
		{
			name:   "side view wins over third person",
			id:     igdbGenreBeatEmUp,
			game:   igdbGame{PlayerPerspectives: refs(igdbPerspective3rd, igdbPerspectiveSide)},
			want:   genre(tags.TagGameGenreBrawler),
			wantOK: true,
		},
		{
			name:   "third person beat 'em up is a hack and slash",
			id:     igdbGenreBeatEmUp,
			game:   igdbGame{PlayerPerspectives: refs(igdbPerspective3rd)},
			want:   genre(tags.TagGameGenreAction, tags.TagGameGenreActionHackAndSlash),
			wantOK: true,
		},
		{
			name:   "isometric beat 'em up is a hack and slash",
			id:     igdbGenreBeatEmUp,
			game:   igdbGame{PlayerPerspectives: refs(igdbPerspectiveIso)},
			want:   genre(tags.TagGameGenreAction, tags.TagGameGenreActionHackAndSlash),
			wantOK: true,
		},
		{
			name:   "beat 'em up without a perspective is action",
			id:     igdbGenreBeatEmUp,
			want:   genre(tags.TagGameGenreAction),
			wantOK: true,
		},
		{
			name:   "tactical RPG",
			id:     igdbGenreTactical,
			game:   igdbGame{Genres: refs(igdbGenreRPG, igdbGenreTactical)},
			want:   genre(tags.TagGameGenreRPG, tags.TagGameGenreRPGStrategy),
			wantOK: true,
		},
		{
			name: "tactical without RPG is unmapped",
			id:   igdbGenreTactical,
			game: igdbGame{Genres: refs(15, igdbGenreTactical)},
		},
		{
			name:   "indie is a release",
			id:     igdbGenreIndie,
			want:   []tagPair{{Type: tags.TagTypeRelease, Value: tags.TagReleaseIndie}},
			wantOK: true,
		},
	} {
		got, ok := genreContextTags(&c.game, c.id)
		assert.Equal(t, c.wantOK, ok, c.name)
		assert.Equal(t, c.want, got, c.name)
		for _, p := range got {
			assert.True(t, tags.IsValidTagValue(p.Type, string(p.Value)), "%s: %s", c.name, p.Value)
		}
	}
}

func TestMOBAIsStrategy(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []tags.TagValue{tags.TagGameGenreSim, tags.TagGameGenreSimStrategy}, genreTags[36])
	assert.NotContains(t, genreNames, int64(36))
}

func TestAgeRatingTags(t *testing.T) {
	t.Parallel()
	r := &run{unmapped: &scraper.UnmappedValues{}}
	var title tagSet
	r.ageRatingTags([]ageRating{
		{org: "ESRB", rating: "RP"},
		{org: "ESRB", rating: "T"},
		{org: "ESRB", rating: "E"},
		{org: "CLASS_IND", rating: "12"},
		{org: "PEGI", rating: "Testing"},
		{org: "Nobody", rating: "9"},
	}, &title)
	got := make([]string, 0, len(title.list))
	for _, ti := range title.list {
		got = append(got, ti.Type+":"+ti.Tag)
	}
	assert.Equal(t, []string{"agerating:esrb:e", "agerating:classind:12"}, got,
		"a later rating replaces one from the same board; pending ones are skipped")
}

func FuzzLookupReply(f *testing.F) {
	f.Add([]byte(lookupFixture))
	f.Add([]byte(`{"signature": null, "signatures": {"x": [{}]}, "metadata": [{"id": 1.5}]}`))
	f.Fuzz(func(_ *testing.T, b []byte) {
		var r lookupReply
		if json.Unmarshal(b, &r) != nil {
			return
		}
		for i := range r.Metadata {
			if r.Metadata[i].mapped() {
				_ = validID(r.Metadata[i].Source, string(r.Metadata[i].ID))
			}
		}
		_ = images(&r, nil)
	})
}

func FuzzIGDBGame(f *testing.F) {
	f.Add([]byte(gameFixture))
	f.Add([]byte(`{"genres": {"1": 2}, "cover": "x", "first_release_date": -1}`))
	f.Fuzz(func(_ *testing.T, b []byte) {
		var g igdbGame
		if json.Unmarshal(b, &g) != nil {
			return
		}
		_ = g.FirstReleaseDate.year()
		_ = g.Genres.ids()
		var img igdbImage
		_ = g.Cover.decode(&img)
	})
}

func TestAddExpandedReadsCollectionsAndReleases(t *testing.T) {
	t.Parallel()
	var g igdbGame
	require.NoError(t, json.Unmarshal([]byte(`{
		"collections": {"9": {"id": 9, "name": "Raiden"}, "10": 10},
		"release_dates": {"1": {"id": 1, "platform": 18, "region": 5, "y": 1985}, "2": 2}
	}`), &g))
	d := &igdbDetails{game: g, franchises: []string{"Raiden"}}
	addExpanded(d)
	assert.Equal(t, []string{"Raiden"}, d.franchises, "a collection named like a franchise is kept once")
	assert.Equal(t, []igdbRelease{{Platform: 18, Region: 5, Year: 1985}}, d.releases,
		"a reference the reply did not expand is skipped")
}

func TestReleaseYear(t *testing.T) {
	t.Parallel()
	d := &igdbDetails{platform: 18, releases: []igdbRelease{
		{Platform: 18, Region: 5, Year: 1985},
		{Platform: 18, Region: 2, Year: 1987},
		{Platform: 99, Region: 2, Year: 1984},
	}}
	us := []database.TagInfo{{Type: string(tags.TagTypeRegion), Tag: string(tags.TagRegionUS)}}
	assert.Equal(t, "1987", releaseYear(d, us, "1983"), "the release in the file's region on its platform")
	assert.Equal(t, "1985", releaseYear(d, nil, "1983"), "else the earliest on its platform")
	assert.Equal(t, "1983", releaseYear(&igdbDetails{platform: 18}, us, "1983"), "else IGDB's first release")
}

func TestStorylineStandsInForMissingSummary(t *testing.T) {
	t.Parallel()
	r := &run{unmapped: &scraper.UnmappedValues{}}
	w := r.buildMetadata(nil, &igdbDetails{game: igdbGame{ID: 1, Storyline: "The plot."}})
	require.Len(t, w.TitleProps, 1)
	assert.Equal(t, "The plot.", w.TitleProps[0].Text)

	w = r.buildMetadata(nil, &igdbDetails{game: igdbGame{ID: 1, Summary: "Summary.", Storyline: "The plot."}})
	require.Len(t, w.TitleProps, 1)
	assert.Equal(t, "Summary.", w.TitleProps[0].Text, "the summary comes first")
}

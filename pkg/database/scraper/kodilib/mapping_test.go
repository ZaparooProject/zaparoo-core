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

package kodilib

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtRefsFirstKeyWins(t *testing.T) {
	t.Parallel()
	refs := artRefs(map[string]string{"album.thumb": "image://album/", "thumb": " ", "fanart": "image://f/"}, songArt)
	require.Len(t, refs, 2)
	assert.Equal(t, artRef{config.ScraperMediaBoxart, tags.TagPropertyImageBoxart, "image://album/"}, refs[0],
		"a blank key falls through to the next one for the same property")
	assert.Equal(t, tags.TagPropertyImageFanart, refs[1].property)

	refs = artRefs(map[string]string{"album.thumb": "image://album/", "thumb": "image://own/"}, songArt)
	require.Len(t, refs, 1)
	assert.Equal(t, "image://own/", refs[0].ref)
}

func TestRatingsPreferAudienceThenDefault(t *testing.T) {
	t.Parallel()
	b := newBuilder(&scraper.UnmappedValues{})
	b.ratings(0, map[string]kodi.Rating{
		"themoviedb":            {Rating: 6.04},
		"imdb":                  {Rating: 8.0, Default: true},
		"tomatometertopcritics": {Rating: 9.0},
		"tomatometerallcritics": {Rating: 0},
	})
	assert.Equal(t, []string{"80"}, titleTags(b.write, tags.TagTypeRating), "the default source fills a missing rating")
	assert.Equal(t, []string{"90"}, titleTags(b.write, tags.TagTypeCriticRating),
		"a zero critic score is skipped for the next source")

	b = newBuilder(&scraper.UnmappedValues{})
	b.ratings(11, nil)
	assert.Empty(t, b.write.TitleTags, "a score out of range is dropped")
}

func TestCastCapAndProperty(t *testing.T) {
	t.Parallel()
	members := make([]kodi.CastMember, 0, 34)
	members = append(members,
		kodi.CastMember{Name: "B", Order: 1}, kodi.CastMember{Name: "A", Order: 0},
		kodi.CastMember{Name: "A", Order: 2}, kodi.CastMember{Name: " "})
	for i := range 30 {
		members = append(members, kodi.CastMember{Name: "Extra " + strings.Repeat("x", i+1), Order: 10 + i})
	}
	b := newBuilder(&scraper.UnmappedValues{})
	b.cast(members)
	castTags := titleTags(b.write, tags.TagTypeCast)
	require.Len(t, castTags, maxCastTags)
	assert.Equal(t, []string{"a", "b"}, castTags[:2])
	lines := strings.Split(propText(b.write.TitleProps, tags.TagPropertyCast), "\n")
	assert.Len(t, lines, 32, "every distinct billed name, without blanks")
	assert.Equal(t, "A", lines[0])

	long := make([]kodi.CastMember, 0, 2000)
	for i := range 2000 {
		long = append(long, kodi.CastMember{Name: "Somebody Name", Order: i})
	}
	b = newBuilder(&scraper.UnmappedValues{})
	b.cast(long)
	assert.Len(t, titleTags(b.write, tags.TagTypeCast), 1, "one name, however often it is billed")

	for i := range long {
		long[i].Name = "Person " + strings.Repeat("n", i%50) + string(rune('a'+i%26)) + string(rune('A'+i/26%26))
	}
	b = newBuilder(&scraper.UnmappedValues{})
	b.cast(long)
	prop := propText(b.write.TitleProps, tags.TagPropertyCast)
	assert.LessOrEqual(t, len(prop), maxCastPropertyLength)
	assert.NotEmpty(t, prop)
}

func TestTruncate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "short", truncate("short", 10))
	got := truncate("aé", 2)
	assert.Equal(t, "a", got, "never splits a character")
	assert.True(t, utf8.ValidString(truncate(strings.Repeat("é€", 3000), maxDescriptionLength)))
	assert.Equal(t, "one\ntwo", truncateLines([]string{"one", "two", "three"}, 9))
}

func TestIDValidation(t *testing.T) {
	t.Parallel()
	assert.True(t, isMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.False(t, isMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eag"))
	assert.False(t, isMusicBrainzID("9fdaa16ba-6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.True(t, isDigits("603"))
	assert.False(t, isDigits(""))
	assert.False(t, isDigits("12a"))
	assert.False(t, isDigits(strings.Repeat("1", 21)))

	b := newBuilder(&scraper.UnmappedValues{})
	b.ids(map[string]string{"imdb": "tt", "tmdb": "-1", "tvdb": "81189"})
	assert.Empty(t, propText(b.write.TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, propText(b.write.TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "81189", propText(b.write.TitleProps, tags.TagPropertyTVDBID))
}

func TestStreamsDropUnknownValues(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := newBuilder(unmapped)
	b.streams(&kodi.StreamDetails{
		Video:    []kodi.VideoStream{{Width: 1920, Height: 1080, HDRType: "hdr-future"}, {Width: 640, Height: 480}},
		Audio:    []kodi.AudioStream{{Channels: 2, Language: "und"}, {Channels: 2, Language: "klingon"}},
		Subtitle: []kodi.SubtitleStream{{Language: ""}},
	})
	assert.Equal(t, []string{"1080p"}, mediaTags(b.write, tags.TagTypeResolution), "the first picture only")
	assert.Empty(t, mediaTags(b.write, tags.TagTypeHDR))
	assert.Equal(t, []string{"2-0"}, mediaTags(b.write, tags.TagTypeAudioChannels), "one value per layout")
	assert.Empty(t, mediaTags(b.write, tags.TagTypeAudioLang))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeHDR))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioLang), "und is not a language to report")
}

func TestEpisodeWithoutShow(t *testing.T) {
	t.Parallel()
	w, art := episodeWrite(&kodi.EpisodeDetails{
		Title: "Ep", FirstAired: "not a date", Art: map[string]string{"thumb": "image://t/"},
	}, nil, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Empty(t, titleTags(w, tags.TagTypeYear))
	require.Len(t, art, 1)
	assert.Equal(t, tags.TagPropertyImageThumbnail, art[0].property)
}

func TestTVShowWrite(t *testing.T) {
	t.Parallel()
	w, art := tvShowWrite(&kodi.TVShowDetails{
		Title: "Show", Plot: "About.", Premiered: "1999-01-10", MPAA: "TV-14",
		Genre: kodi.StringList{"Sci-Fi & Fantasy"},
		Art:   map[string]string{"poster": "image://p/", "banner": "image://b/"},
	}, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"1999"}, titleTags(w, tags.TagTypeYear))
	assert.Equal(t, []string{"science-fiction", "fantasy"}, titleTags(w, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"ustv:14"}, titleTags(w, tags.TagTypeAgeRating))
	assert.Len(t, art, 2)
}

// FuzzItemWrites feeds library items from an untrusted server through every
// item mapping; each must give a write the database accepts.
func FuzzItemWrites(f *testing.F) {
	movie, err := json.Marshal(richMovie())
	require.NoError(f, err)
	f.Add(movie)
	f.Add([]byte(`{"title":"x","genre":"Rock / Pop","cast":[{"name":"\n","order":-1}],"runtime":-5,"year":99999}`))
	f.Add([]byte(`{"rating":1e308,"ratings":{"metacritic":{"rating":-1}},"firstaired":"2024","premiered":"0000"}`))
	f.Add([]byte(`{"streamdetails":{"video":[{"width":-1,"height":99999999}],"audio":[{"channels":-3}]}}`))
	f.Add([]byte(`{"musicbrainzartistid":["","x"],"mood":["` + strings.Repeat("a", 300) + `"]}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		unmapped := &scraper.UnmappedValues{}
		var m kodi.MovieDetails
		if json.Unmarshal(body, &m) == nil {
			w, _ := movieWrite(&m, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var s kodi.TVShowDetails
		if json.Unmarshal(body, &s) == nil {
			w, _ := tvShowWrite(&s, unmapped)
			scrapertest.RequireValidWrite(t, w)
			var e kodi.EpisodeDetails
			if json.Unmarshal(body, &e) == nil {
				w, _ = episodeWrite(&e, &s, unmapped)
				scrapertest.RequireValidWrite(t, w)
			}
		}
		var song kodi.SongDetails
		if json.Unmarshal(body, &song) == nil {
			w, _ := songWrite(&song, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var album kodi.AlbumDetails
		if json.Unmarshal(body, &album) == nil {
			w, _ := albumWrite(&album, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var artist kodi.ArtistDetails
		if json.Unmarshal(body, &artist) == nil {
			w, _ := artistWrite(&artist, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
	})
}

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

package libraryserver

import (
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
)

func TestTruncate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "short", Truncate("short", 10))
	got := Truncate("aé", 2)
	assert.Equal(t, "a", got, "never splits a character")
	assert.True(t, utf8.ValidString(Truncate(strings.Repeat("é€", 3000), MaxDescriptionLength)))
	assert.Equal(t, "one\ntwo", TruncateLines([]string{"one", "two", "three"}, 9))
}

func TestIDValidation(t *testing.T) {
	t.Parallel()
	assert.True(t, IsMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.False(t, IsMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eag"))
	assert.False(t, IsMusicBrainzID("9fdaa16ba-6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.True(t, IsDigits("603"))
	assert.False(t, IsDigits(""))
	assert.False(t, IsDigits("12a"))
	assert.False(t, IsDigits(strings.Repeat("1", 21)))

	b := NewBuilder("test", &scraper.UnmappedValues{})
	b.IDs(map[string]string{"imdb": "tt", "tmdb": "-1", "tvdb": "81189"})
	assert.Empty(t, scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "81189", scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyTVDBID))

	b = NewBuilder("test", &scraper.UnmappedValues{})
	b.IDs(map[string]string{"anidb": "69", "tvmaze": "83", "tvrage": "3628"})
	assert.Equal(t, "69", scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyAniDBID))
	assert.Equal(t, "83", scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyTVmazeID))
	assert.Len(t, b.Write().TitleProps, 2, "TVRage IDs are not stored")

	b = NewBuilder("test", &scraper.UnmappedValues{})
	b.IDs(map[string]string{"anidb": "a1", "tvmaze": ""})
	assert.Empty(t, b.Write().TitleProps)
}

func TestBuilderNamesAndCompanies(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.Names(tags.TagTypeDirector, []string{" Ridley Scott ", "", "Ridley Scott", "!!!"})
	b.Company("Warner Bros.")
	b.Company(" ")
	b.Company("!!!")
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"ridley-scott"}, scrapertest.TitleTags(w, tags.TagTypeDirector),
		"one tag per name; blanks dropped")
	assert.Equal(t, "Ridley Scott", w.TitleTags[0].Label, "the source's spelling is the label")
	assert.Len(t, scrapertest.TitleTags(w, tags.TagTypeCredit), 1)
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeDirector))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeCredit))
}

func TestBuilderDatesAndScores(t *testing.T) {
	t.Parallel()
	b := NewBuilder("test", &scraper.UnmappedValues{})
	assert.True(t, b.DateYear("1999-03-31"))
	assert.False(t, b.DateYear("99"))
	assert.False(t, b.DateYear("abcd-01-01"))
	assert.False(t, b.DateYear("0000-01-01"))
	assert.False(t, b.Year(0))
	assert.False(t, b.Year(1939), "a year the tag rules reject")
	assert.False(t, b.DateYear("2100-01-01"))
	b.Runtime(8160)
	b.Runtime(-1)
	assert.True(t, b.Score(tags.TagTypeRating, 7.25))
	assert.False(t, b.Score(tags.TagTypeCriticRating, 0))
	assert.False(t, b.Score(tags.TagTypeCriticRating, 10.5))
	assert.False(t, b.Score(tags.TagTypeCriticRating, math.NaN()))
	assert.False(t, b.Score(tags.TagTypeCriticRating, math.Inf(1)))
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"1999"}, scrapertest.TitleTags(w, tags.TagTypeYear))
	assert.Equal(t, "136", scrapertest.PropText(w.TitleProps, tags.TagPropertyRuntime))
	assert.Equal(t, []string{"73"}, scrapertest.TitleTags(w, tags.TagTypeRating))
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeCriticRating))
	v, ok := Percent(10)
	assert.True(t, ok)
	assert.Equal(t, tags.TagValue("100"), v)
}

func TestBuilderClosedLists(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.FilmGenres([]string{"Sci-Fi & Fantasy", "Nonsense Genre"})
	b.MusicGenres([]string{"Hip-Hop", "Shoegaze"})
	b.MusicMoods([]string{"Laid-Back/Mellow", "Not A Mood"})
	b.MusicThemes([]string{"Road Trip", "Not A Theme"})
	b.Certification("Rated PG-13")
	b.Certification("not a rating")
	b.Certification(" ")
	b.Countries([]string{"United States", "Atlantis"})
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"science-fiction", "fantasy"}, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"rap"}, scrapertest.TitleTags(w, tags.TagTypeMusicGenre))
	assert.Equal(t, []string{"shoegaze"}, scrapertest.TitleTags(w, tags.TagTypeMusicStyle),
		"a genre outside AllMusic's list is a style")
	assert.Equal(t, []string{"laid-back-mellow"}, scrapertest.TitleTags(w, tags.TagTypeMusicMood))
	assert.Equal(t, []string{"road-trip"}, scrapertest.TitleTags(w, tags.TagTypeMusicTheme))
	assert.Equal(t, []string{"mpa:pg-13"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating))
	assert.Equal(t, []string{"us"}, scrapertest.TitleTags(w, tags.TagTypeCountry))
	for _, tagType := range []tags.TagType{
		tags.TagTypeFilmGenre, tags.TagTypeMusicMood, tags.TagTypeMusicTheme,
		tags.TagTypeAgeRating, tags.TagTypeCountry,
	} {
		assert.Equal(t, 1, unmapped.Count(tagType), tagType)
	}
}

func TestBuilderCastAndIDs(t *testing.T) {
	t.Parallel()
	b := NewBuilder("test", &scraper.UnmappedValues{})
	b.Cast([]string{"Sigourney\nWeaver", " ", "Tom Skerritt", "Sigourney Weaver"})
	b.MusicBrainz("9FDAA16B-A6C4-4831-B87C-BC9CA8CE7EAA")
	b.IDs(map[string]string{"imdb": "tt0078748", "tmdb": "348"})
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"sigourney-weaver", "tom-skerritt"}, scrapertest.TitleTags(w, tags.TagTypeCast))
	assert.Equal(t, "Sigourney Weaver\nTom Skerritt", scrapertest.PropText(w.TitleProps, tags.TagPropertyCast))
	assert.Equal(t, "9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa",
		scrapertest.PropText(w.TitleProps, tags.TagPropertyMusicBrainzID))
	assert.Equal(t, "tt0078748", scrapertest.PropText(w.TitleProps, tags.TagPropertyIMDBID))
	assert.Equal(t, "348", scrapertest.PropText(w.TitleProps, tags.TagPropertyTMDBID))

	b = NewBuilder("test", &scraper.UnmappedValues{})
	b.Cast([]string{" ", ""})
	b.MusicBrainz("not-an-id")
	assert.Empty(t, b.Write().TitleProps)
}

func TestBuilderStreams(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.Streams(&Streams{
		Width: 3840, Height: 2160, HDR: []string{"HDR10", " ", "Dolby Vision", "hdr-future"},
		Audio: []AudioStream{
			{Channels: 6, Language: "eng"}, {Channels: 3, Language: "und"}, {Language: "klingon"},
		},
		Subtitles: []string{"fre", "", "mul"},
	})
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Empty(t, w.TitleTags, "streams describe the file")
	assert.Equal(t, []string{"4k"}, scrapertest.MediaTags(w, tags.TagTypeResolution))
	assert.Equal(t, []string{"hdr10", "dolbyvision"}, scrapertest.MediaTags(w, tags.TagTypeHDR))
	assert.Equal(t, []string{"5-1"}, scrapertest.MediaTags(w, tags.TagTypeAudioChannels))
	assert.Equal(t, []string{"en"}, scrapertest.MediaTags(w, tags.TagTypeAudioLang))
	assert.Equal(t, []string{"fr"}, scrapertest.MediaTags(w, tags.TagTypeSubtitle))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeHDR))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioChannels), "a count with no common layout")
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioLang), "und is skipped, an unknown language noted")
	assert.Zero(t, unmapped.Count(tags.TagTypeSubtitle))
}

func TestBuilderStreamsCodecsAndLayouts(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.Streams(&Streams{
		VideoCodec: "HEVC",
		Audio: []AudioStream{
			{Codec: "truehd", Layout: "7.1", Channels: 8},
			{Codec: "ac3", Layout: "2.1", Channels: 3},
			{Codec: "dca", Channels: 3},
			{Codec: "wmapro", Layout: "downmix", Channels: 2},
		},
	})
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"hevc"}, scrapertest.MediaTags(w, tags.TagTypeVideoCodec))
	assert.Equal(t, []string{"truehd", "ac3", "dts"}, scrapertest.MediaTags(w, tags.TagTypeAudioCodec))
	assert.Equal(t, []string{"7-1", "2-1", "2-0"}, scrapertest.MediaTags(w, tags.TagTypeAudioChannels),
		"a layout name tells 2.1 from 3.0; an unknown name falls back to the count")
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioChannels), "3 channels with no layout name")
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioCodec))
}

func TestBuilderStreamsDTSHDProfile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		codec, profile, want string
	}{
		{"dts", "DTS-HD MA", "dtshd"},  // Jellyfin
		{"dts", "DTS-HD HRA", "dtshd"}, // Jellyfin
		{"dts", "DTS-HD MA + DTS:X", "dtshd"},
		{"dca", "ma", "dtshd"},  // Plex
		{"dca", "hra", "dtshd"}, // Plex
		{"dts", "DTS", "dts"},
		{"dca", "", "dts"},
		{"eac3", "ma", "eac3"},
	} {
		b := NewBuilder("test", &scraper.UnmappedValues{})
		b.Streams(&Streams{Audio: []AudioStream{{Codec: tc.codec, Profile: tc.profile}}})
		assert.Equal(t, []string{tc.want}, scrapertest.MediaTags(b.Write(), tags.TagTypeAudioCodec),
			"%s %q", tc.codec, tc.profile)
	}
}

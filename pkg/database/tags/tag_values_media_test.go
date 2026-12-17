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

package tags

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSourceListSlug(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"Laid-Back/Mellow":   "laid-back-mellow",
		"Cool & Cocky":       "cool-and-cocky",
		"Children's":         "childrens",
		"At the Beach":       "at-the-beach",
		"5.1":                "5-1",
		"HDR10+":             "hdr10-plus",
		"  Talk  Show ":      "talk-show",
		"Action & Adventure": "action-and-adventure",
	}
	for in, want := range cases {
		assert.Equal(t, want, SourceListSlug(in), in)
	}
}

func TestLookupFilmGenre(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want []TagValue
	}{
		{"Science Fiction", []TagValue{"science-fiction"}},
		{"Sci-Fi", []TagValue{"science-fiction"}},
		{"Action & Adventure", []TagValue{"action", "adventure"}},
		{"Sci-Fi & Fantasy", []TagValue{"science-fiction", "fantasy"}},
		{"War & Politics", []TagValue{"war", "politics"}},
		{"Kids", []TagValue{"children"}},
		{"Talk", []TagValue{"talk-show"}},
		{"TV Movie", []TagValue{"tv-movie"}},
		{"Home and Garden", []TagValue{"home-and-garden"}},
	}
	for _, c := range cases {
		got, ok := LookupFilmGenre(c.raw)
		assert.True(t, ok, c.raw)
		assert.Equal(t, c.want, got, c.raw)
		for _, v := range got {
			assert.True(t, IsCanonicalValue(TagTypeFilmGenre, v), v)
		}
	}
	_, ok := LookupFilmGenre("Space Opera")
	assert.False(t, ok, "an unlisted genre is dropped")
}

func TestLookupMusicGenre(t *testing.T) {
	t.Parallel()
	cases := map[string]TagValue{
		"Rock":           "pop-rock",
		"Pop/Rock":       "pop-rock",
		"Hip-Hop":        "rap",
		"R&B":            "r-and-b",
		"Soundtrack":     "stage-and-screen",
		"Children's":     "childrens",
		"Comedy/Spoken":  "comedy-spoken",
		"Easy Listening": "easy-listening",
		"Stage & Screen": "stage-and-screen",
	}
	for raw, want := range cases {
		got, ok := LookupMusicGenre(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
	}
	_, ok := LookupMusicGenre("Shoegaze")
	assert.False(t, ok, "a style outside AllMusic's genres is a musicstyle")
}

func TestMusicThemeAndMood(t *testing.T) {
	t.Parallel()
	assert.Len(t, musicThemeValues, 204)
	assert.Len(t, musicMoodValues, 306)
	v, ok := LookupMusicMood("Laid-Back/Mellow")
	assert.True(t, ok)
	assert.Equal(t, TagValue("laid-back-mellow"), v)
	v, ok = LookupMusicMood("In Love")
	assert.True(t, ok)
	assert.Equal(t, TagValue("in-love"), v)
	v, ok = LookupMusicTheme("Myths & Legends")
	assert.True(t, ok)
	assert.Equal(t, TagValue("myths-and-legends"), v)
	_, ok = LookupMusicMood("Chill Vibes")
	assert.False(t, ok, "an unlisted mood is dropped")
}

func TestResolutionFor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		want TagValue
		w, h int
	}{
		{TagResolutionSD, 720, 480},
		{TagResolution720p, 1280, 720},
		{TagResolution1080p, 1920, 800},
		{TagResolution1080p, 1440, 1080},
		{TagResolution4K, 3840, 1600},
		{TagResolution8K, 7680, 4320},
	}
	for _, c := range cases {
		got, ok := ResolutionFor(c.w, c.h)
		assert.True(t, ok)
		assert.Equal(t, c.want, got, "%dx%d", c.w, c.h)
	}
	_, ok := ResolutionFor(0, 0)
	assert.False(t, ok)
}

func TestLookupHDRAndChannels(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"hdr10": TagHDR10, "HDR10+": TagHDR10Plus, "hdr10plus": TagHDR10Plus,
		"dolbyvision": TagHDRDolbyVision, "Dolby Vision": TagHDRDolbyVision, "hlg": TagHDRHLG,
	} {
		got, ok := LookupHDR(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
	}
	_, found := LookupHDR("")
	assert.False(t, found)

	for n, want := range map[int]TagValue{1: "1-0", 2: "2-0", 6: "5-1", 7: "6-1", 8: "7-1"} {
		got, ok := AudioChannelsFor(n)
		assert.True(t, ok)
		assert.Equal(t, want, got)
		assert.True(t, IsCanonicalValue(TagTypeAudioChannels, got))
	}
	for _, n := range []int{3, 4, 5} {
		_, found = AudioChannelsFor(n)
		assert.False(t, found, "an ambiguous count is dropped: %d", n)
	}
}

func TestLookupLanguageCode(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"eng": TagLangEN, "ger": TagLangDE, "deu": TagLangDE, "fre": TagLangFR, "jpn": TagLangJA,
		"en": TagLangEN, "English": TagLangEN, "pob": TagLangPTBR,
	} {
		got, ok := LookupLanguageCode(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
		assert.True(t, IsCanonicalValue(TagTypeSubtitle, got), raw)
		assert.True(t, IsCanonicalValue(TagTypeAudioLang, got), raw)
	}
	for _, raw := range []string{"und", "zxx", ""} {
		_, ok := LookupLanguageCode(raw)
		assert.False(t, ok, raw)
	}
}

func TestLookupCountry(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"United States of America": "us", "USA": "us", "United Kingdom": "gb", "UK": "gb",
		"Germany": "de", "South Korea": "kr", "Korea, Republic of": "kr", "Côte d'Ivoire": "ci",
		"Czech Republic": "cz", "GB": "gb", "jp": "jp", "Bosnia and Herzegovina": "ba",
		"Soviet Union": "suhh", "USSR": "suhh", "Yugoslavia": "yucs", "Czechoslovakia": "cshh",
		"East Germany": "ddde", "German Democratic Republic": "ddde", "Serbia and Montenegro": "csxx",
		"West Germany": "de",
	} {
		got, ok := LookupCountry(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
		assert.True(t, IsValidTagValue(TagTypeCountry, string(got)), raw)
	}
	assert.Len(t, countryValues(), 254, "249 ISO 3166-1 countries and 5 former ones")
	_, ok := LookupCountry("CS")
	assert.False(t, ok, "an ambiguous retired two-letter code resolves to nothing")
}

func TestNormalizePersonName(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"The Who":            "the-who",
		"Beyoncé":            "beyonce",
		"AC/DC":              "ac-dc",
		"Guns N' Roses":      "guns-n-roses",
		"Earth, Wind & Fire": "earth-wind-and-fire",
		"Dr. Dre":            "dr-dre",
		"坂本龍一":               "坂本龍一", //nolint:gosmopolitan // non-Latin name sample
		"   ":                "",
	} {
		assert.Equal(t, want, NormalizePersonName(raw), raw)
	}
}

func TestParseCertification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want []TagValue
	}{
		{"Rated PG-13", []TagValue{"mpa:pg-13"}},
		{"PG-13", []TagValue{"mpa:pg-13"}},
		{"rated r", []TagValue{"mpa:r"}},
		{"TV-MA", []TagValue{"ustv:ma"}},
		{"TV-14-DLV", []TagValue{"ustv:14"}},
		{"TV-Y7-FV", []TagValue{"ustv:y7-fv"}},
		{"FSK 12", []TagValue{"fsk:12"}},
		{"Germany:12", []TagValue{"fsk:12"}},
		{"UK:12A", []TagValue{"bbfc:12a"}},
		{"Australia:MA15+", []TagValue{"acb:ma15plus"}},
		{"US:PG-13 / DE:16", []TagValue{"mpa:pg-13", "fsk:16"}},
		{"France:-12", []TagValue{"fr:12"}},
		{"Spain:A/i", []TagValue{"es:ai"}},
		{"Taiwan:輔12級", []TagValue{"tw:12"}}, //nolint:gosmopolitan // Taiwanese rating sample
		{"AU-M", []TagValue{"acb:m"}},
		{"AU-MA 15+", []TagValue{"acb:ma15plus"}},
		{"AU-R18+", []TagValue{"acb:r18plus"}},
		{"GB-15", []TagValue{"bbfc:15"}},
		{"de-12", []TagValue{"fsk:12"}},
		{"NC-17", []TagValue{"mpa:nc-17"}},
		{"TV-PG", []TagValue{"ustv:pg"}},
		{"XX-12", nil},
		{"USA-R", nil},
		{"Rated 12", nil},
		{"Not Rated", nil},
		{"", nil},
	}
	for _, c := range cases {
		got := ParseCertification(c.raw)
		assert.Equal(t, c.want, got, c.raw)
		for _, v := range got {
			assert.True(t, IsCanonicalValue(TagTypeAgeRating, v), v)
		}
	}
}

func TestFilmRatingsAreAgeRatings(t *testing.T) {
	t.Parallel()
	for _, v := range filmRatings().values {
		assert.True(t, IsCanonicalValue(TagTypeAgeRating, v), v)
	}
	// Boards shared with games keep their game levels.
	assert.True(t, IsCanonicalValue(TagTypeAgeRating, "bbfc:15"))
	assert.True(t, IsCanonicalValue(TagTypeAgeRating, "acb:ma15plus"))
}

func TestLookupAudioChannelLayout(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"mono": "1-0", "stereo": "2-0", "2.1": "2-1", "3.0": "3-0", "3.0(back)": "3-0", "3.1": "3-1",
		"quad": "4-0", "quad(side)": "4-0", "4.0": "4-0", "4.1": "4-1", "5.0(side)": "5-0",
		"5.1": "5-1", "5.1(side)": "5-1", "6.1": "6-1", "7.1": "7-1", "7.1(wide)": "7-1",
	} {
		got, ok := LookupAudioChannelLayout(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", "downmix", "22.2", "hexagonal", "5.1.2"} {
		_, ok := LookupAudioChannelLayout(raw)
		assert.False(t, ok, raw)
	}
}

func TestLookupCodecs(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"h264": TagVideoCodecH264, "AVC": TagVideoCodecH264, "HEVC": TagVideoCodecHEVC, "h265": TagVideoCodecHEVC,
		"av1": TagVideoCodecAV1, "vp9": TagVideoCodecVP9, "mpeg2video": TagVideoCodecMPEG2,
		"MPEG-4": TagVideoCodecMPEG4, "xvid": TagVideoCodecMPEG4, "VC-1": TagVideoCodecVC1,
	} {
		got, ok := LookupVideoCodec(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
		assert.True(t, IsValidTagValue(TagTypeVideoCodec, string(got)), raw)
	}
	for raw, want := range map[string]TagValue{
		"aac": TagAudioCodecAAC, "AC3": TagAudioCodecAC3, "E-AC-3": TagAudioCodecEAC3, "eac3": TagAudioCodecEAC3,
		"dca": TagAudioCodecDTS, "DTS": TagAudioCodecDTS, "dtshd_ma": TagAudioCodecDTSHD, "dca-ma": TagAudioCodecDTSHD,
		"truehd": TagAudioCodecTrueHD, "flac": TagAudioCodecFLAC, "mp3": TagAudioCodecMP3,
		"pcm_s24le": TagAudioCodecPCM, "pcm_bluray": TagAudioCodecPCM, "opus": TagAudioCodecOpus,
	} {
		got, ok := LookupAudioCodec(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
		assert.True(t, IsValidTagValue(TagTypeAudioCodec, string(got)), raw)
	}
	_, ok := LookupVideoCodec("cinepak")
	assert.False(t, ok)
	_, ok = LookupAudioCodec("wmapro")
	assert.False(t, ok)
}

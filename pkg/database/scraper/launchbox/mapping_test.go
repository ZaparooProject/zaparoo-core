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

package launchbox

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func build(t *testing.T, rec *gameRec, m *mameRec, archive bool) *database.ScrapeWrite {
	t.Helper()
	w := buildMetadata(&game{id: 7, rec: *rec}, setOf(m), m, archive, nil)
	scrapertest.RequireValidWrite(t, w)
	return w
}

func setOf(m *mameRec) string {
	if m == nil {
		return ""
	}
	return m.FileName
}

func tagsOf(list []database.TagInfo, tagType tags.TagType) []string {
	var out []string
	for _, ti := range list {
		if ti.Type == string(tagType) {
			out = append(out, ti.Tag)
		}
	}
	return out
}

func TestRating(t *testing.T) {
	t.Parallel()
	tests := []struct {
		raw, count string
		want       int
		ok         bool
	}{
		{"4.52", "120", 90, true},
		{"5", "1", 100, true},
		{"0.001", "1", 1, true},
		{"4", "0", 0, false},
		{"4", "", 0, false},
		{"0", "3", 0, false},
		{"5.5", "3", 0, false},
		{"NaN", "3", 0, false},
		{"x", "3", 0, false},
	}
	for _, tt := range tests {
		got, ok := rating(tt.raw, tt.count)
		assert.Equal(t, tt.ok, ok, "%s/%s", tt.raw, tt.count)
		assert.Equal(t, tt.want, got, "%s/%s", tt.raw, tt.count)
	}
}

func TestAgeRating(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"E - Everyone":            "esrb:e",
		"T - Teen":                "esrb:t",
		"M - Mature":              "esrb:m",
		"K-A - Kids to Adults":    "esrb:e",
		"Not Rated":               "",
		"RP - Rating Pending":     "",
		"":                        "",
		"Q - Something Else Here": "",
	} {
		w := build(t, &gameRec{ESRB: raw}, nil, false)
		got := tagsOf(w.TitleTags, tags.TagTypeAgeRating)
		if want == "" {
			assert.Empty(t, got, raw)
			continue
		}
		assert.Equal(t, []string{want}, got, raw)
	}
}

func TestReleaseYear(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "1985", releaseYear(&gameRec{ReleaseDate: "1985-09-13T00:00:00-07:00", ReleaseYear: "1990"}))
	assert.Equal(t, "1990", releaseYear(&gameRec{ReleaseYear: "1990"}))
	assert.Empty(t, releaseYear(&gameRec{ReleaseYear: "90"}))
	assert.Empty(t, releaseYear(&gameRec{ReleaseDate: "soon"}))
}

func TestValidWikipedia(t *testing.T) {
	t.Parallel()
	assert.True(t, validWikipedia("https://en.wikipedia.org/wiki/Tetris"))
	assert.True(t, validWikipedia("https://wikipedia.org/wiki/Tetris"))
	for _, bad := range []string{
		"", "http://en.wikipedia.org/wiki/Tetris", "https://evilwikipedia.org/x",
		"https://user:pw@en.wikipedia.org/wiki/x", "javascript:alert(1)",
		"https://en.wikipedia.org/" + string(make([]byte, maxWikipediaLength)),
	} {
		assert.False(t, validWikipedia(bad), bad)
	}
}

func TestGameTags(t *testing.T) {
	t.Parallel()
	w := build(t, &gameRec{
		MaxPlayers:  "4",
		Cooperative: "true",
		Genres:      "Platform; Horror; Compilation; MMO; Interpretive Dance",
		Developer:   "Unknown",
		Publisher:   "Konami",
		SteamAppID:  "1234",
		Overview:    "Text",
	}, nil, false)
	assert.ElementsMatch(t, []string{"4", "coop", "mmo"}, tagsOf(w.TitleTags, tags.TagTypePlayers))
	assert.ElementsMatch(t, []string{
		string(tags.TagGameGenreAction), string(tags.TagGameGenreActionPlatformer),
	}, tagsOf(w.TitleTags, tags.TagTypeGenre))
	assert.Contains(t, tagsOf(w.TitleTags, tags.TagTypeTheme), "horror")
	assert.Equal(t, []string{string(tags.TagMultigameCompilation)}, tagsOf(w.TitleTags, tags.TagTypeMultigame))
	assert.Empty(t, tagsOf(w.TitleTags, tags.TagTypeDeveloper), "an unknown company names none")
	assert.Equal(t, []string{string(tags.NormalizeCompanyName("Konami"))}, tagsOf(w.TitleTags, tags.TagTypePublisher))
	steam, ok := prop(w.TitleProps, tags.TagPropertySteamID)
	require.True(t, ok)
	assert.Equal(t, "1234", steam)
}

func TestReleaseTypes(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]tags.CanonicalTag{
		"Homebrew":     {Type: tags.TagTypeRelease, Value: tags.TagReleaseHomebrew},
		"ROM Hack":     {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensedHack},
		"Unlicensed":   {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensed},
		"Unreleased":   {Type: tags.TagTypeRelease, Value: tags.TagReleaseUnreleased},
		"DLC":          {Type: tags.TagTypeSupplement, Value: tags.TagSupplementDLC},
		"Early Access": {Type: tags.TagTypeRelease, Value: tags.TagReleaseEarlyAccess},
	} {
		w := build(t, &gameRec{ReleaseType: raw}, nil, false)
		assert.True(t, hasTag(w.TitleTags, want.Type, want.Value), raw)
	}
	w := build(t, &gameRec{ReleaseType: "Released"}, nil, false)
	assert.Empty(t, w.TitleTags)
}

func TestMameFillsOnlyWhatGameLeftOut(t *testing.T) {
	t.Parallel()
	m := &mameRec{
		FileName: "sf2", Genre: "Fighter / Versus", PlayMode: "2P sim", Year: "1991",
		Developer: "Capcom", Publisher: "Capcom",
	}
	full := build(t, &gameRec{
		Genres: "Sports", MaxPlayers: "1", ReleaseYear: "1990", Developer: "Other", Publisher: "Other",
	}, m, true)
	assert.Equal(t, []string{string(tags.TagGameGenreSports)}, tagsOf(full.TitleTags, tags.TagTypeGenre))
	assert.Equal(t, []string{"1"}, tagsOf(full.TitleTags, tags.TagTypePlayers))
	assert.Equal(t, []string{"1990"}, tagsOf(full.TitleTags, tags.TagTypeYear))
	assert.Equal(t, []string{"other"}, tagsOf(full.TitleTags, tags.TagTypeDeveloper))

	empty := build(t, &gameRec{}, m, true)
	assert.Contains(t, tagsOf(empty.TitleTags, tags.TagTypeGenre), string(tags.TagGameGenreFighting))
	assert.NotEmpty(t, tagsOf(empty.TitleTags, tags.TagTypePlayers))
	assert.Equal(t, []string{"1991"}, tagsOf(empty.TitleTags, tags.TagTypeYear))
	assert.Equal(t, []string{"capcom"}, tagsOf(empty.TitleTags, tags.TagTypeDeveloper))
}

func TestMatureSetWritesEroticTheme(t *testing.T) {
	t.Parallel()
	w := build(t, &gameRec{}, &mameRec{FileName: "x", IsMature: "true"}, true)
	assert.Contains(t, tagsOf(w.TitleTags, tags.TagTypeTheme), string(themeErotic))
	w = build(t, &gameRec{}, &mameRec{FileName: "x", IsMature: "false"}, true)
	assert.NotContains(t, tagsOf(w.TitleTags, tags.TagTypeTheme), string(themeErotic))
}

func TestMameSetTags(t *testing.T) {
	t.Parallel()
	m := &mameRec{
		FileName: "sf2ua", CloneOf: "SF2", Language: "English, Japanese",
		IsBootleg: "true", IsHack: "true", Status: "Imperfect",
	}
	w := build(t, &gameRec{}, m, true)
	assert.Equal(t, []string{"sf2"}, tagsOf(w.MediaTags, tags.TagTypeMameParent))
	assert.ElementsMatch(t, []string{"en", "ja"}, tagsOf(w.MediaTags, tags.TagTypeLang))
	assert.ElementsMatch(t, []string{
		string(tags.TagUnlicensedBootleg), string(tags.TagUnlicensedHack),
	}, tagsOf(w.MediaTags, tags.TagTypeUnlicensed))
	assert.Equal(t, []string{string(tags.TagMameStatusImperfect)}, tagsOf(w.MediaTags, tags.TagTypeMameStatus))
	set, _ := prop(w.MediaProps, tags.TagPropertyMAMESetName)
	assert.Equal(t, "sf2ua", set)

	descriptor := build(t, &gameRec{}, m, false)
	assert.Empty(t, tagsOf(descriptor.MediaTags, tags.TagTypeMameStatus), "a descriptor's status means nothing")

	self := build(t, &gameRec{}, &mameRec{FileName: "sf2", CloneOf: "sf2"}, true)
	assert.Empty(t, tagsOf(self.MediaTags, tags.TagTypeMameParent))

	hack := build(t, &gameRec{ReleaseType: "ROM Hack"}, &mameRec{FileName: "sf2h", IsHack: "true"}, true)
	want := []string{string(tags.TagUnlicensedHack)}
	assert.Equal(t, want, tagsOf(hack.TitleTags, tags.TagTypeUnlicensed))
	assert.Equal(t, want, tagsOf(hack.MediaTags, tags.TagTypeUnlicensed), "a title tag does not hide the set's own")
}

func TestMameControllers(t *testing.T) {
	t.Parallel()
	w := build(t, &gameRec{}, &mameRec{
		FileName: "x", controllers: []string{
			"Double 8-Way Joysticks", "Generic Trackball", "Generic Mouse", "Half 4-Way Joystick",
		},
	}, true)
	assert.ElementsMatch(t, []string{
		string(tags.TagInputJoystickDouble), string(tags.TagInputJoystick8), string(tags.TagInputTrackball),
		string(tags.TagInputMouse), string(tags.TagInputJoystick3),
	}, tagsOf(w.TitleTags, tags.TagTypeInput))

	w = build(t, &gameRec{}, &mameRec{
		FileName: "x", controllers: []string{
			"Triple 16-Way Joysticks", "Half 8-Way Joystick", "Generic Flight Stick", "Generic Keypad",
		},
	}, true)
	assert.ElementsMatch(t, []string{
		string(tags.TagInputJoystickTriple), string(tags.TagInputJoystick16), string(tags.TagInputJoystick5),
		string(tags.TagInputStick), string(tags.TagInputKeypad),
	}, tagsOf(w.TitleTags, tags.TagTypeInput))
}

func TestRegionOfContinents(t *testing.T) {
	t.Parallel()
	assert.Equal(t, tags.TagRegionAU, regionOf("Oceania"))
	assert.Equal(t, tags.TagRegionBR, regionOf("South America"))
}

func TestMameUnknownSeriesWritesNothing(t *testing.T) {
	t.Parallel()
	w := build(t, &gameRec{}, &mameRec{FileName: "x", Series: "Not A Real Series Name"}, true)
	assert.Empty(t, tagsOf(w.TitleTags, tags.TagTypeSearch))
}

func TestDescriptionIsTruncated(t *testing.T) {
	t.Parallel()
	c := newCatalog()
	long := make([]rune, maxDescriptionLength+10)
	for i := range long {
		long[i] = 'é'
	}
	c.keep(1, &gameRec{Overview: string(long)})
	assert.Len(t, []rune(c.games[1].rec.Overview), maxDescriptionLength)
}

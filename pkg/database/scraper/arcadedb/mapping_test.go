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

package arcadedb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture reads a saved reply from testdata.
func fixture(t testing.TB, setName string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", setName+".json")) //nolint:gosec // test fixture
	require.NoError(t, err)
	return body
}

// sample reads a reply the service sent, its history text replaced.
func sample(t testing.TB, setName string) *game {
	t.Helper()
	body := fixture(t, setName)
	g, err := parseReply(body, setName)
	require.NoError(t, err)
	return g
}

func tagStrings(infos []database.TagInfo) []string {
	out := make([]string, 0, len(infos))
	for _, ti := range infos {
		out = append(out, ti.Type+":"+ti.Tag)
	}
	return out
}

func tag(tagType tags.TagType, value tags.TagValue) string {
	return string(tagType) + ":" + string(value)
}

func propMap(props []database.MediaProperty) map[string]string {
	out := map[string]string{}
	for _, p := range props {
		out[p.TypeTag] = p.Text
	}
	return out
}

func pt(v tags.TagValue) string { return tags.PropertyTypeTag(v) }

func TestBuildMetadataSamples(t *testing.T) {
	t.Parallel()
	tests := []struct {
		set   string
		title []string
		media []string
	}{
		{
			set: "1942",
			title: []string{
				"year:1984", "developer:capcom",
				tag(tags.TagTypeGenre, tags.TagGameGenreShmupVertical), tag(tags.TagTypeGenre, tags.TagGameGenreShmup),
				"players:2", tag(tags.TagTypePlayers, tags.TagPlayersAlt),
				tag(tags.TagTypeInput, tags.TagInputJoystick8), "input:buttons:2",
				tag(tags.TagTypeSearch, tags.TagSearchTateCCW), "rating:100",
				tag(tags.TagTypeSearch, tags.TagSearchFranchise19XX),
			},
			media: []string{tag(tags.TagTypeLang, tags.TagLangEN), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood)},
		},
		{
			set: "arkanoid",
			title: []string{
				"year:1986", "developer:taito",
				tag(tags.TagTypeGenre, tags.TagGameGenreActionBlockbreaker),
				tag(tags.TagTypeGenre, tags.TagGameGenreAction),
				tag(tags.TagTypeSearch, tags.TagSearchFranchiseArkanoid),
				"players:2", tag(tags.TagTypePlayers, tags.TagPlayersAlt),
				tag(tags.TagTypeInput, tags.TagInputDial), "input:buttons:1",
				tag(tags.TagTypeSearch, tags.TagSearchTateCW), "rating:100",
			},
			media: []string{tag(tags.TagTypeLang, tags.TagLangEN), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood)},
		},
		{
			// "Williams / Vid Kidz" is Williams; no buttons writes none.
			set: "robotron",
			title: []string{
				"year:1982", "developer:williams",
				tag(tags.TagTypeGenre, tags.TagGameGenreShmup),
				tag(tags.TagTypeSearch, tags.TagSearchFranchiseRobotron),
				"players:2", tag(tags.TagTypePlayers, tags.TagPlayersAlt),
				tag(tags.TagTypeInput, tags.TagInputJoystickDouble), tag(tags.TagTypeInput, tags.TagInputJoystick8),
				"rating:90",
			},
			media: []string{tag(tags.TagTypeLang, tags.TagLangEN), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood)},
		},
		{
			// A rate of 0 is unrated.
			set: "lghost",
			title: []string{
				"year:1990", "developer:sega",
				tag(tags.TagTypeGenre, tags.TagGameGenreShooting),
				"players:3", tag(tags.TagTypePlayers, tags.TagPlayersSimultaneous),
				tag(tags.TagTypeInput, tags.TagInputLightgun), "input:buttons:2",
			},
			media: []string{tag(tags.TagTypeLang, tags.TagLangEN), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.set, func(t *testing.T) {
			t.Parallel()
			unmapped := &scraper.UnmappedValues{}
			w := buildMetadata(sample(t, tt.set), tt.set, true, unmapped)
			scrapertest.RequireValidWrite(t, w)
			assert.ElementsMatch(t, tt.title, tagStrings(w.TitleTags))
			assert.ElementsMatch(t, tt.media, tagStrings(w.MediaTags))
			assert.Equal(t, ScraperID, w.TagSource)
			assert.Equal(t, tt.set, propMap(w.MediaProps)[pt(tags.TagPropertyMAMESetName)])
			desc := propMap(w.TitleProps)[pt(tags.TagPropertyDescription)]
			assert.True(t, strings.HasSuffix(desc, "\n\n(C) arcade-history.com"), desc)
			assert.NotContains(t, desc, "published", "the stale age line is dropped")
			assert.NotContains(t, desc, "\r")
			assert.Zero(t, unmapped.Count(tags.TagTypeGenre))
		})
	}
}

// A series the franchise list lacks is reported, not written.
func TestBuildMetadataUnknownSeriesNoted(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	g := sample(t, "1942")
	g.Serie = "Not A Real Series"
	w := buildMetadata(g, "1942", true, unmapped)
	for _, s := range tagStrings(w.TitleTags) {
		assert.NotContains(t, s, "franchise:")
	}
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeSearch))
}

// A MiSTer descriptor names the set its core recreates, so MAME's driver
// status says nothing about it.
func TestBuildMetadataDescriptorHasNoStatus(t *testing.T) {
	t.Parallel()
	w := buildMetadata(sample(t, "sf2"), "sf2", false, nil)
	assert.NotContains(t, tagStrings(w.MediaTags), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood))
	assert.Contains(t, tagStrings(w.TitleTags), tag(tags.TagTypeSearch, tags.TagSearchFranchiseStreetFighter))
	assert.Contains(t, tagStrings(w.TitleTags), "input:buttons:6")
}

func TestBuildMetadataSetFields(t *testing.T) {
	t.Parallel()
	g := &game{
		GameName: "sf2ce", CloneOf: "SF2", Manufacturer: "Capcom (Romstar license)",
		Year: "199?", Genre: "Fighter / Versus * Mature *", Status: "preliminary",
		Languages: "English, Brazilian Portuguese, Klingon",
	}
	unmapped := &scraper.UnmappedValues{}
	w := buildMetadata(g, "sf2ce", true, unmapped)
	scrapertest.RequireValidWrite(t, w)
	assert.ElementsMatch(t, []string{
		"developer:capcom", tag(tags.TagTypeGenre, tags.TagGameGenreFighting),
		tag(tags.TagTypeTheme, themeErotic),
	}, tagStrings(w.TitleTags), "an unknown year writes nothing")
	assert.ElementsMatch(t, []string{
		"mameparent:sf2", tag(tags.TagTypeLang, tags.TagLangEN), tag(tags.TagTypeLang, tags.TagLangPTBR),
		"mamestatus:preliminary",
	}, tagStrings(w.MediaTags))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeLang))
	assert.Empty(t, w.TitleProps, "no history writes no description")
}

func TestBuildMetadataSkipsUnknownMaker(t *testing.T) {
	t.Parallel()
	for _, maker := range []string{"bootleg", "<unknown>", "Unknown (Sega license)", ""} {
		w := buildMetadata(&game{Manufacturer: maker}, "x", true, nil)
		for _, s := range tagStrings(w.TitleTags) {
			assert.NotContains(t, s, "developer:", maker)
		}
	}
}

func TestPlayerTags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		raw     string
		want    []tags.TagValue
		players int
		ok      bool
	}{
		{"2P sim", []tags.TagValue{"2", tags.TagPlayersSimultaneous}, 0, true},
		{"4P alt / 2P sim", []tags.TagValue{"4", tags.TagPlayersAlt, "2", tags.TagPlayersSimultaneous}, 4, true},
		{"1P", []tags.TagValue{"1"}, 1, true},
		{"", []tags.TagValue{"3"}, 3, true},
		{"???", []tags.TagValue{"2"}, 2, true},
		{"Pinball", nil, 0, true},
		{"2P tag", []tags.TagValue{"2"}, 2, false},
		{"99P sim", nil, 0, false},
	}
	for _, tt := range tests {
		got, ok := playerTags(tt.raw, tt.players)
		assert.Equal(t, tt.want, got, tt.raw)
		assert.Equal(t, tt.ok, ok, tt.raw)
	}
}

func TestControlTags(t *testing.T) {
	t.Parallel()
	got, unknown := controlTags("Joystick (4-way), double joystick (2-way), trackball, only buttons, keyboard, jetpack")
	assert.Equal(t, []tags.TagValue{
		tags.TagInputJoystick4, tags.TagInputJoystickDouble, tags.TagInputJoystick2H, tags.TagInputTrackball,
		tags.TagInputKeyboard,
	}, got)
	assert.Equal(t, []string{"jetpack"}, unknown)

	got, unknown = controlTags("joystick (16-way), joystick (vertical2), stick, pedal, positional, mahjong")
	assert.Equal(t, []tags.TagValue{
		tags.TagInputJoystick16, tags.TagInputJoystick2V, tags.TagInputStick, tags.TagInputPedals1,
		tags.TagInputPositional, tags.TagInputKeyboardMahjong,
	}, got)
	assert.Empty(t, unknown)

	got, unknown = controlTags(
		"joystick (5 (half8)), joystick (1-way), joystick (strange2), mouse, keypad, hanafuda, gambling")
	assert.Equal(t, []tags.TagValue{
		tags.TagInputJoystick5, tags.TagInputJoystick, tags.TagInputMouse, tags.TagInputKeypad,
		tags.TagInputKeyboardHanafuda, tags.TagInputKeyboardGambling,
	}, got, "1-way writes no joystick; strange2 writes a plain one")
	assert.Empty(t, unknown)
}

func TestTateValue(t *testing.T) {
	t.Parallel()
	assert.Equal(t, tags.TagSearchTateCW, tateValue("256x224px @59.18Hz R90"))
	assert.Equal(t, tags.TagSearchTateCCW, tateValue("256x224px @59.63Hz R270"))
	assert.Empty(t, tateValue("256x224px @59.63Hz R180"))
	assert.Empty(t, tateValue("320x224px @57.23Hz"))
	assert.Empty(t, tateValue("R2700"))
}

func TestDescription(t *testing.T) {
	t.Parallel()
	assert.Empty(t, description(&game{History: "Arcade Video game published 40 years ago:"}))
	assert.Equal(t, "Body.\n\nLine two.", description(&game{
		History: "Arcade Video game published 40 years ago:\r\n\r\nBody.\r\n\r\nLine two.\r\n",
	}))
	assert.Equal(t, "Kept first line.", description(&game{History: "Kept first line."}))
	assert.Equal(t, "Alien vs. Predator (c) 1994 Capcom.", description(&game{
		History: "Capcom CPS-II cart. published 32 years ago:\n\nAlien vs. Predator (c) 1994 Capcom.",
	}), "the lead names the hardware, not only \"Arcade Video game\"")
	assert.Equal(t, "It was published 3 years ago: a sequel.", description(&game{
		History: "It was published 3 years ago: a sequel.",
	}), "only a whole lead line is dropped")
	long := description(&game{History: strings.Repeat("é", maxDescriptionLength+50), HistoryCopyrightShort: "(C) x"})
	assert.Equal(t, maxDescriptionLength+len("\n\n(C) x"), utf8.RuneCountInString(long))
	assert.True(t, utf8.ValidString(description(&game{History: "bad \xff byte"})))
}

func TestDescription_DropsContributeSection(t *testing.T) {
	t.Parallel()
	got := description(&game{
		History: "Game (c) 1991 Capcom.\n\n- TECHNICAL -\n\nB-Board #: 90629B-3\n\n" +
			"- CONTRIBUTE -\n\nEdit this entry: https://www.arcade-history.com/game/1/\n\n" +
			"- TRIVIA -\n\nReleased in 1991.",
		HistoryCopyrightShort: "(C) arcade-history.com",
	})
	assert.Equal(t, "Game (c) 1991 Capcom.\n\n- TECHNICAL -\n\nB-Board #: 90629B-3\n\n"+
		"- TRIVIA -\n\nReleased in 1991.\n\n(C) arcade-history.com", got)
	assert.Equal(t, "Body.", description(&game{
		History: "Body.\n\n- CONTRIBUTE -\n\nEdit this entry: https://example.com/",
	}), "a closing contribute section leaves no trailing heading")
}

func TestDescription_CutsAtBoundary(t *testing.T) {
	t.Parallel()
	para := strings.Repeat("word ", 300) + "end."
	got := description(&game{History: para + "\n\n" + para + "\n\n" + para})
	assert.LessOrEqual(t, utf8.RuneCountInString(got), maxDescriptionLength)
	assert.True(t, strings.HasSuffix(got, "end."), "cut at the last paragraph break")

	words := strings.Repeat("word ", maxDescriptionLength)
	got = description(&game{History: words})
	assert.LessOrEqual(t, utf8.RuneCountInString(got), maxDescriptionLength)
	assert.True(t, strings.HasSuffix(got, "word"), "cut at a space, not mid-word")
}

func TestBuildMetadataDressUpIsFashion(t *testing.T) {
	t.Parallel()
	g := sample(t, "1942")
	g.Genre = "Handheld / Plug n' Play TV Game / Dressing"
	w := buildMetadata(g, "1942", true, &scraper.UnmappedValues{})
	theme, ok := tags.LookupTheme("fashion")
	require.True(t, ok)
	assert.Contains(t, tagStrings(w.TitleTags), string(tags.TagTypeTheme)+":"+string(theme))
}

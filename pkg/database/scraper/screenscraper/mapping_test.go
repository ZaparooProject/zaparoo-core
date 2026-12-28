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

package screenscraper

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newUnmapped() *scraper.UnmappedValues { return &scraper.UnmappedValues{} }

func cat(en string) apiCategory {
	return apiCategory{ID: "1", Noms: []apiText{{Langue: "fr", Text: "ignoré"}, {Langue: "en", Text: en}}}
}

func tagStrings(list []database.TagInfo) []string {
	out := make([]string, 0, len(list))
	for _, t := range list {
		out = append(out, t.Type+":"+t.Tag)
	}
	return out
}

func propMap(list []database.MediaProperty) map[string]string {
	out := map[string]string{}
	for _, p := range list {
		out[p.TypeTag] = p.Text
	}
	return out
}

func TestBuildMetadata(t *testing.T) {
	t.Parallel()
	g := &apiGame{
		ID:          "1234",
		Rom:         &apiRom{Regions: "us, ss,zz", Langues: "en,fr"},
		Developpeur: apiIDText{Text: "Sonic Team"},
		Editeur:     apiIDText{Text: "SEGA"},
		Joueurs:     apiIDText{Text: "1-2"},
		Note:        apiIDText{Text: "16"},
		Rotation:    "270",
		Dates:       []apiText{{Region: "jp", Text: "1991-07-26"}, {Region: "us", Text: "1991-06-23"}, {Text: "19"}},
		Synopsis: []apiText{
			{Langue: "fr", Text: "Le hérisson"},
			{Langue: "en", Text: "The hedgehog &amp; friends"},
		},
		Genres: []apiCategory{cat("Platform"), cat("Horror")},
		Styles: []apiCategory{cat("Zombies"), cat("Not A Real Style")},
		Modes: []apiCategory{
			cat("Co-Op Multiplayer"), cat("Competitive Multiplayer"),
			cat("Split-screen Multiplayer"), cat("Single-player"), cat("Hotseat"),
		},
		Familles: []apiCategory{cat("Sonic the Hedgehog"), cat("Unknown Family")},
		Classifications: []apiClassification{
			{Type: "PEGI", Text: "7"}, {Type: "PEGI", Text: "3"}, {Type: "ESRB", Text: "E"}, {Type: "SS", Text: "07"},
		},
	}
	r := &run{unmapped: newUnmapped(), mediaType: slugs.MediaTypeGame}
	p := prefs{regions: []string{"us"}, langs: []string{"en"}}
	write := r.buildMetadata(matched{game: g, byFile: true}, &p)
	scrapertest.RequireValidWrite(t, write)

	title := tagStrings(write.TitleTags)
	for _, want := range []string{
		"year:1991",
		"developer:" + string(tags.NormalizeCompanyName("Sonic Team")),
		"publisher:" + string(tags.NormalizeCompanyName("SEGA")),
		"genre:action", "genre:action:platformer",
		"theme:horror", "theme:horror:zombies",
		"players:2", "players:coop", "players:vs", "players:splitscreen",
		"rating:80",
		"agerating:pegi:3", "agerating:esrb:e",
		"search:" + string(tags.TagSearchFranchiseSonic),
		"search:" + string(tags.TagSearchTateCCW),
	} {
		assert.Contains(t, title, want)
	}
	assert.NotContains(t, title, "agerating:pegi:7", "a later rating from a board replaces the earlier")
	assert.Equal(t, []string{"region:us", "lang:en", "lang:fr"}, tagStrings(write.MediaTags))

	props := propMap(write.MediaProps)
	assert.Equal(t, "1234", props[tags.PropertyTypeTag(tags.TagPropertyScreenScraperID)])
	desc := propMap(write.TitleProps)[tags.PropertyTypeTag(tags.TagPropertyDescription)]
	assert.Equal(t, "The hedgehog & friends", desc)
}

func TestBuildMetadataCompoundGenreKeepsTheme(t *testing.T) {
	t.Parallel()
	g := &apiGame{ID: "1", Genres: []apiCategory{cat("Action / Horror"), cat("Action / Adventure")}}
	r := &run{unmapped: newUnmapped()}
	p := prefs{langs: []string{"en"}}
	title := tagStrings(r.buildMetadata(matched{game: g}, &p).TitleTags)
	assert.Contains(t, title, "genre:action")
	assert.Contains(t, title, "theme:horror")
	for _, tag := range title {
		assert.NotEqual(t, "theme:exploration", tag, "a genre piece is never read as a theme")
	}
}

func TestBuildMetadataMapsGenresOutsideTheGenreVocabulary(t *testing.T) {
	t.Parallel()
	g := &apiGame{ID: "1", NotGame: "true", Genres: []apiCategory{cat("MMO"), cat("Compilation"), cat("Family")}}
	unmapped := newUnmapped()
	r := &run{unmapped: unmapped}
	p := prefs{langs: []string{"en"}}
	title := tagStrings(r.buildMetadata(matched{game: g}, &p).TitleTags)
	assert.Contains(t, title, "players:mmo")
	assert.Contains(t, title, "multigame:compilation")
	assert.Contains(t, title, "genre:notagame")
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeGenre), "only Family is unmapped")
}

func TestBuildMetadataPlayableGameIsNotTaggedNotAGame(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"", "false", "0"} {
		r := &run{unmapped: newUnmapped()}
		p := prefs{langs: []string{"en"}}
		title := tagStrings(r.buildMetadata(matched{game: &apiGame{ID: "1", NotGame: v}}, &p).TitleTags)
		assert.NotContains(t, title, "genre:notagame", v)
	}
}

func TestBuildMetadataFileFieldsOnlyFromFileMatch(t *testing.T) {
	t.Parallel()
	g := &apiGame{ID: "1", Rom: &apiRom{Regions: "us", Langues: "en"}, Rotation: "90"}
	r := &run{unmapped: newUnmapped()}
	p := prefs{langs: []string{"en"}}
	write := r.buildMetadata(matched{game: g}, &p)
	assert.Empty(t, write.MediaTags, "a title match says nothing about the file's region")
	assert.Equal(t, []string{"search:" + string(tags.TagSearchTateCW)}, tagStrings(write.TitleTags))
}

func TestBuildMetadataRomFlags(t *testing.T) {
	t.Parallel()
	var g apiGame
	require.NoError(t, json.Unmarshal([]byte(`{"id":"1","rom":{"romregions":"us","beta":"0","proto":"1",`+
		`"trad":1,"hack":"1","unl":"0","demo":"","retroachievement":"1"}}`), &g))
	r := &run{unmapped: newUnmapped()}
	p := prefs{langs: []string{"en"}}

	media := tagStrings(r.buildMetadata(matched{game: &g, byFile: true}, &p).MediaTags)
	assert.ElementsMatch(t, []string{
		"region:us", "unfinished:proto", "unlicensed:translation", "unlicensed:hack",
		"achievements:" + string(tags.TagAchievementsRetroAchievements),
	}, media)

	byTitle := r.buildMetadata(matched{game: &g}, &p)
	assert.Empty(t, byTitle.MediaTags, "a title match says nothing about the file")
	assert.Subset(t, byTitle.KeepMediaTagTypes, []string{
		string(tags.TagTypeUnfinished), string(tags.TagTypeUnlicensed), string(tags.TagTypeAchievements),
	}, "a title match keeps the flags an earlier file match found")
}

func TestBuildMetadataBounds(t *testing.T) {
	t.Parallel()
	g := &apiGame{
		ID:       "not-a-number",
		Note:     apiIDText{Text: "25"},
		Joueurs:  apiIDText{Text: "1-99"},
		Synopsis: []apiText{{Langue: "en", Text: strings.Repeat("é", maxDescriptionLength+50)}},
	}
	r := &run{unmapped: newUnmapped()}
	p := prefs{langs: []string{"en"}}
	write := r.buildMetadata(matched{game: g}, &p)
	scrapertest.RequireValidWrite(t, write)
	assert.Empty(t, write.TitleTags, "out-of-range scores and player counts are dropped")
	assert.Empty(t, write.MediaProps, "a non-numeric ID is not stored")
	desc := propMap(write.TitleProps)[tags.PropertyTypeTag(tags.TagPropertyDescription)]
	assert.Len(t, []rune(desc), maxDescriptionLength)
}

func TestPrefsFor(t *testing.T) {
	t.Parallel()
	r := &run{defaultRegions: []string{"eu", "world"}, defaultLangs: []string{"DE"}}
	p := r.prefsFor(&database.MediaWithFullPath{Path: "/roms/NES/Game (Japan) (Fr).nes"})
	// The file name's own codes come first, then the defaults, then the
	// server's world and default entries.
	assert.Equal(t, []string{"jp", "fr", "eu", "wor", "ss", "us"}, p.regions)
	assert.Equal(t, []string{"ja", "fr", "de", "en"}, p.langs)
}

func TestPickText(t *testing.T) {
	t.Parallel()
	list := []apiText{{Region: "jp", Text: "J"}, {Region: "us", Text: " "}, {Region: "eu", Text: "E"}}
	assert.Equal(t, "E", pickText(list, []string{"us", "eu"}, false), "empty text is skipped")
	assert.Equal(t, "J", pickText(list, []string{"br"}, false), "unlisted regions fall back to the first")
	assert.Empty(t, pickText(nil, nil, false))
}

func TestBuildMetadata_IDMatchKeepsFileTags(t *testing.T) {
	t.Parallel()
	g := &apiGame{ID: "1234", Rom: &apiRom{Regions: "jp", Langues: "ja"}}
	r := &run{unmapped: newUnmapped(), mediaType: slugs.MediaTypeGame}
	p := prefs{regions: []string{"us"}, langs: []string{"en"}}

	byFile := r.buildMetadata(matched{game: g, byFile: true}, &p)
	assert.Contains(t, tagStrings(byFile.MediaTags), "region:jp")
	assert.Empty(t, byFile.KeepMediaTagTypes)

	byID := r.buildMetadata(matched{game: g}, &p)
	assert.Empty(t, byID.MediaTags)
	assert.ElementsMatch(t, []string{
		string(tags.TagTypeRegion), string(tags.TagTypeLang), string(tags.TagTypeUnfinished),
		string(tags.TagTypeUnlicensed), string(tags.TagTypeAchievements),
	}, byID.KeepMediaTagTypes)

	noLangs := r.buildMetadata(matched{game: &apiGame{ID: "1234", Rom: &apiRom{Regions: "jp"}}, byFile: true}, &p)
	assert.Contains(t, tagStrings(noLangs.MediaTags), "region:jp")
	assert.Equal(t, []string{string(tags.TagTypeLang)}, noLangs.KeepMediaTagTypes,
		"a blank language field keeps the languages an earlier match found")
}

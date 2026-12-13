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

package vps

import (
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testRun() *run {
	return &run{unmapped: &scraper.UnmappedValues{}}
}

func gameOf(t *testing.T, raw string) *game {
	t.Helper()
	games, err := parseGames(strings.NewReader("[" + raw + "]"))
	require.NoError(t, err)
	require.Len(t, games, 1)
	g := cleanGame(&games[0])
	require.NotNil(t, g)
	return g
}

func TestBuildMetadata(t *testing.T) {
	t.Parallel()
	r := testRun()
	w := r.buildMetadata(gameOf(t, afmJSON))
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, ScraperID, w.TagSource)
	assert.Equal(t, idProps, w.DropMediaProps)
	assert.Equal(t, map[string]string{vpsIDProperty: "afm1", ipdbIDProperty: "3781"}, propMap(w.MediaProps))

	developer := tags.NormalizeCompanyName("Bally")
	designer := tags.NormalizePersonName("Brian Eddy")
	for _, want := range []struct {
		t tags.TagType
		v tags.TagValue
	}{
		{tags.TagTypeYear, "1995"},
		{tags.TagTypePlayers, "4"},
		{tags.TagTypeDeveloper, developer},
		{tags.TagTypeGenre, tags.TagGameGenreParlorPinball},
		{tags.TagTypeGenre, tags.TagGameGenreParlor},
		{tags.TagTypePinball, tags.TagPinballSolidState},
		{tags.TagTypeArcadeBoard, tags.TagArcadeBoardWilliamsWPC95},
		{tags.TagTypeDesigner, designer},
		{tags.TagTypeBased, tags.TagBasedMovie},
	} {
		assert.True(t, hasTag(w.TitleTags, want.t, want.v), "%s:%s", want.t, want.v)
	}
	for _, name := range []string{"Las Vegas", "Gambling"} {
		v, ok := tags.LookupTheme(name)
		require.True(t, ok, name)
		assert.True(t, hasTag(w.TitleTags, tags.TagTypeTheme, v), name)
	}
	for _, info := range w.TitleTags {
		if info.Type == string(tags.TagTypeDeveloper) {
			assert.Equal(t, "Bally", info.Label, "the raw name is the label")
		}
		assert.NotEqual(t, "pinball", strings.ToLower(info.Tag), "the Pinball theme is dropped")
	}
	assert.Empty(t, w.MediaTags)
	assert.Zero(t, r.unmapped.Count(tags.TagTypeTheme))
}

func TestBuildMetadataOriginalTable(t *testing.T) {
	t.Parallel()
	r := testRun()
	w := r.buildMetadata(gameOf(t,
		`{"id":"o1","name":"My Table","manufacturer":"Original","year":2021,"players":50,"type":"XX",`+
			`"MPU":"Intel Celeron","theme":["Harry Mabs","Testing","Not A Theme"],`+
			`"ipdbUrl":"https://u:p@www.ipdb.org/x.cgi?id=1"}`))
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, map[string]string{vpsIDProperty: "o1"}, propMap(w.MediaProps), "a bad IPDB link stores nothing")
	assert.True(t, hasTag(w.MediaTags, tags.TagTypeRelease, tags.TagReleaseHomebrew))
	for _, info := range w.TitleTags {
		assert.NotEqual(t, string(tags.TagTypeDeveloper), info.Type, "Original is not a developer")
		assert.NotEqual(t, string(tags.TagTypePlayers), info.Type)
		assert.NotEqual(t, string(tags.TagTypeArcadeBoard), info.Type)
		assert.NotEqual(t, string(tags.TagTypePinball), info.Type)
	}
	assert.True(t, hasTag(w.TitleTags, tags.TagTypeDesigner, tags.NormalizePersonName("Harry Mabs")))
	assert.True(t, hasTag(w.TitleTags, tags.TagTypeGenre, tags.TagGameGenreNotAGameTest))
	assert.Equal(t, 1, r.unmapped.Count(tags.TagTypePlayers))
	assert.Equal(t, 1, r.unmapped.Count(tags.TagTypePinball))
	assert.Equal(t, 1, r.unmapped.Count(tags.TagTypeArcadeBoard))
	assert.Equal(t, 1, r.unmapped.Count(tags.TagTypeTheme))
}

func TestIPDBID(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://www.ipdb.org/machine.cgi?id=4032":        "4032",
		"http://ipdb.org/machine.cgi?gid=1&id=7":          "7",
		"https://www.ipdb.org/machine.cgi?id=0":           "",
		"https://www.ipdb.org/machine.cgi?id=12a":         "",
		"https://www.ipdb.org/search.pl?id=12":            "",
		"https://user:pass@www.ipdb.org/machine.cgi?id=1": "",
		"https://IPDB.org/machine.cgi?id=9":               "9",
		"https://example.org/machine.cgi?id=4032":         "",
		"https://ipdb.org.example/machine.cgi?id=1":       "",
		"ftp://www.ipdb.org/machine.cgi?id=1":             "",
		"/machine.cgi?id=1":                               "",
		"//www.ipdb.org/machine.cgi?id=1":                 "",
		"":                                                "",
		"::":                                              "",
	} {
		assert.Equal(t, want, ipdbID(in), in)
	}
}

// TestBoardsCoverVPS checks every MPU name the database uses maps onto a
// valid board.
func TestBoardsCoverVPS(t *testing.T) {
	t.Parallel()
	for _, mpu := range []string{
		"Atari Generation/System 1", "Atari Generation/System 2", "Atari Generation/System 3",
		"Bally MPU A084-91786-AH06 (6803)", "Bally MPU AS-2518-133", "Bally MPU AS-2518-17",
		"Bally MPU AS-2518-35", "Capcom A0015405", "DataEast/Sega Version 1", "DataEast/Sega Version 2",
		"DataEast/Sega Version 3", "DataEast/Sega Version 3b", "Game Plan MPU-2", "Gottlieb System 1",
		"Gottlieb System 3", "Gottlieb System 80", "Gottlieb System 80A", "Gottlieb System 80B",
		"Gottlieb System 80a", "Multimorphic P3-Roc", "PinHeck System", "Playmatic MPU 4", "Playmatic MPU 5",
		"Recel System III", "Sega/Stern Whitestar", "Stern M-100 MPU", "Stern M-200 MPU",
		"Stern S.A.M. Board System", "Stern SPIKE 2 System", "Stern SPIKE System", "Stern Spike 2 System",
		"Stern Spike System", "Stern Whitestar (modified)", "Williams System 11", "Williams System 11A",
		"Williams System 11B", "Williams System 11C", "Williams System 3", "Williams System 4",
		"Williams System 6", "Williams System 6A", "Williams System 7", "Williams System 8", "Williams System 9",
		"Williams WPC (Alpha Numeric)", "Williams WPC (DCS)", "Williams WPC (Dot Matrix)",
		"Williams WPC (Fliptronics 1)", "Williams WPC (Fliptronics 2)", "Williams WPC Security (WPC-S)",
		"Williams WPC-95", "Zaccaria Generation 1", "Zaccaria Generation 2",
	} {
		_, ok := boards()[boardKey(mpu)]
		assert.True(t, ok, mpu)
	}
	for key, v := range boards() {
		assert.Equal(t, key, boardKey(key), "keys are folded")
		assert.True(t, tags.IsValidTagValue(tags.TagTypeArcadeBoard, string(v)), key)
	}
}

func TestMappingTablesAreValid(t *testing.T) {
	t.Parallel()
	for key, v := range pinballTypes {
		assert.True(t, tags.IsValidTagValue(tags.TagTypePinball, string(v)), key)
	}
	for key, values := range themeTags() {
		assert.Equal(t, key, lookupKey(key), "keys are folded")
		for _, tv := range values {
			assert.True(t, tags.IsValidTagValue(tv.t, string(tv.v)), "%s: %s:%s", key, tv.t, tv.v)
		}
	}
	for key, names := range themeNames {
		assert.Equal(t, key, lookupKey(key), "keys are folded")
		for _, name := range names {
			_, ok := tags.LookupTheme(name)
			assert.True(t, ok, "%s: %s", key, name)
		}
	}
	for key := range themeDesigners {
		assert.Equal(t, key, lookupKey(key), "keys are folded")
	}
}

func TestTagSetKeepsFirstExclusiveValue(t *testing.T) {
	t.Parallel()
	var s tagSet
	s.add(tags.TagTypeYear, "1995", "")
	s.add(tags.TagTypeYear, "1996", "")
	s.add(tags.TagTypeGenre, tags.TagGameGenreParlor, "")
	s.add(tags.TagTypeGenre, tags.TagGameGenreParlor, "")
	s.add(tags.TagTypeGenre, "", "")
	s.add(tags.TagTypeGenre, "not a genre at all", "")
	assert.Equal(t, []database.TagInfo{
		{Type: string(tags.TagTypeYear), Tag: "1995"},
		{Type: string(tags.TagTypeGenre), Tag: string(tags.TagGameGenreParlor)},
	}, s.list)
}

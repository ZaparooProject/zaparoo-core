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

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testAmiibo = `{
	"amiibos": {"0x0000000000000002": {"name": "Mario"}},
	"amiibo_series": {"0x00": "Super Smash Bros."},
	"characters": {"0x0000": "Mario"},
	"game_series": {"0x000": "Super Mario"},
	"types": {"0x00": "Figure"}
}`
	testSkylander = `const std::map<const std::pair<const u16, const u16>, SkyData> list_skylanders = {
    {{0, 0x1C02}, {"Whirlwind (Polar)", Game::Giants, Element::Air, Type::Skylander}},
    {{3426, 0x4503},
     {"Astroblast (Legendary)", Game::Superchargers, Element::Light, Type::Skylander}},
    {{3503, 0x4000}, {"Kaos Trophy", Game::Superchargers, Element::Other, Type::Trophy}},
};`
	testInfinity = `const std::array<std::pair<const char*, const u32>, 2> list_infinity_figures = {
    {{"The Incredibles - Mr. Incredible", 0x0F4241},
     {"Cars Play Set", 0x1E8483}}};`
	testDimensions = `const std::map<const uint32, const char*> s_listMinis = {
		{0, "Blank Tag"},
		{1, "Batman"},
		{1126, "Unknown"},
		{1000, "Police Car"}};`
)

func writeInputs(t *testing.T, files map[string]string) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, 0, len(files))
	for _, name := range []string{"amiibo.json", "Skylander.cpp", "Infinity.cpp", "Dimensions.cpp"} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(files[name]), 0o600))
		paths = append(paths, path)
	}
	return append(paths, filepath.Join(dir, "toys.tsv.zst"))
}

func TestRunBuildsTable(t *testing.T) {
	t.Parallel()
	paths := writeInputs(t, map[string]string{
		"amiibo.json": testAmiibo, "Skylander.cpp": testSkylander,
		"Infinity.cpp": testInfinity, "Dimensions.cpp": testDimensions,
	})
	require.NoError(t, run(paths[0], paths[1], paths[2], paths[3], paths[4]))

	packed, err := os.ReadFile(paths[4])
	require.NoError(t, err)
	dec, err := zstdembed.NewReader(bytes.NewReader(packed))
	require.NoError(t, err)
	defer func() { _ = dec.Close() }()
	data, err := io.ReadAll(dec)
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"amiibo\t0000000000000002\tMario",
		"amiibo_character\t0000\tMario",
		"amiibo_game_series\t000\tSuper Mario",
		"amiibo_series\t00\tSuper Smash Bros.",
		"amiibo_type\t00\tFigure",
		"dimensions\t1\tBatman",
		"dimensions\t1000\tPolice Car",
		"infinity\t1000001\tThe Incredibles - Mr. Incredible",
		"infinity\t2000003\tCars Play Set",
		"skylander\t0:1c02\tWhirlwind (Polar)\tGiants\tAir\tSkylander",
		"skylander\t3426:4503\tAstroblast (Legendary)\tSuperChargers\tLight\tSkylander",
		"skylander\t3503:4000\tKaos Trophy\tSuperChargers\t\tTrophy",
	}, "\n")+"\n", string(data))
}

func TestRunRejectsUnknownSkylandersEnum(t *testing.T) {
	t.Parallel()
	paths := writeInputs(t, map[string]string{
		"amiibo.json":    testAmiibo,
		"Skylander.cpp":  `{{1, 0x0000}, {"New", Game::Future, Element::Air, Type::Skylander}}`,
		"Infinity.cpp":   testInfinity,
		"Dimensions.cpp": testDimensions,
	})
	err := run(paths[0], paths[1], paths[2], paths[3], paths[4])
	require.ErrorContains(t, err, `unknown Skylanders game "Future"`)
}

func TestRunRejectsEmptySource(t *testing.T) {
	t.Parallel()
	paths := writeInputs(t, map[string]string{
		"amiibo.json": testAmiibo, "Skylander.cpp": testSkylander,
		"Infinity.cpp": "no table here", "Dimensions.cpp": testDimensions,
	})
	err := run(paths[0], paths[1], paths[2], paths[3], paths[4])
	require.ErrorContains(t, err, "no Disney Infinity entries")
}

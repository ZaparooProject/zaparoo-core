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

package assets

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Console, handheld, computer and arcade systems that have no release date:
// entries covering many products with no single release, systems that were
// never sold, and ones whose date sources disagree on or do not confirm.
var systemsWithoutReleaseDate = map[string]bool{
	// Many products.
	"Arcade": true, "DAPHNE": true, "DICE": true, "Gaelco": true, "Pinball": true, "Singe": true,
	"HandheldElectronicLCD": true, "LegacyComputer": true, "LegacyMobileDevice": true,
	"PC": true, "PC50XFamily": true, "ScummVM": true,
	// Never sold.
	"IntellivisionAmico": true, "PanasonicJungle": true, "PanasonicM2": true,
	// Hobbyist projects and enhancements with no release as such.
	"GenesisMSU": true, "GenesisPlus": true, "MultiComp": true, "SBC7": true, "SGBMSU1": true,
	// Sources disagree, or none confirms one.
	"1292APVS": true, "GameTank": true, "ND120": true,
}

// Console, handheld, computer and arcade systems that have no manufacturer:
// many makers, a hobbyist design, or none known.
var systemsWithoutManufacturer = map[string]bool{
	"Arcade": true, "DAPHNE": true, "DICE": true, "Pinball": true, "Singe": true,
	"HandheldElectronicLCD": true, "LegacyComputer": true, "LegacyMobileDevice": true,
	"PC": true, "PC50XFamily": true, "ScummVM": true,
	"GenesisMSU": true, "GenesisPlus": true, "MultiComp": true, "SBC7": true,
	"Linux": true, "Specialist": true, "Vector06C": true,
}

// Clients sort systems by these values, so a new console, handheld,
// computer or arcade system needs both, or a place on a list above that says
// why it has none. Other categories may leave them empty.
func TestSystemReleaseDatesAndManufacturers(t *testing.T) {
	t.Parallel()

	files, err := fs.Glob(Systems, "systems/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	hardware := map[string]bool{"Console": true, "Handheld": true, "Computer": true, "Arcade": true}
	placeholders := map[string]bool{
		"n/a": true, "none": true, "unknown": true, "various": true, "community": true, "open source": true,
	}
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		data, err := fs.ReadFile(Systems, file)
		require.NoError(t, err)
		var metadata SystemMetadata
		require.NoError(t, json.Unmarshal(data, &metadata), file)
		system := strings.TrimSuffix(path.Base(file), ".json")
		seen[system] = true

		if metadata.ReleaseDate != "" {
			_, err := time.Parse(time.DateOnly, metadata.ReleaseDate)
			require.NoError(t, err, "%s needs its release date as YYYY-MM-DD", system)
		}
		assert.False(t, placeholders[strings.ToLower(metadata.Manufacturer)],
			"%s names no real manufacturer; leave it empty", system)
		if !hardware[metadata.Category] {
			continue
		}
		assert.Equal(t, systemsWithoutReleaseDate[system], metadata.ReleaseDate == "",
			"%s: release date %q does not match systemsWithoutReleaseDate", system, metadata.ReleaseDate)
		assert.Equal(t, systemsWithoutManufacturer[system], metadata.Manufacturer == "",
			"%s: manufacturer %q does not match systemsWithoutManufacturer", system, metadata.Manufacturer)
	}
	for system := range systemsWithoutReleaseDate {
		assert.True(t, seen[system], "systemsWithoutReleaseDate has %s, which is not a built-in system", system)
	}
	for system := range systemsWithoutManufacturer {
		assert.True(t, seen[system], "systemsWithoutManufacturer has %s, which is not a built-in system", system)
	}
}

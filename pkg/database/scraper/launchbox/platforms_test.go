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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemPlatformsAreUniqueAndKnown(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for systemID, platform := range SystemPlatforms() {
		_, err := systemdefs.GetSystem(systemID)
		require.NoError(t, err, systemID)
		require.NotEmpty(t, platform, systemID)
		if prev, dup := seen[platform]; dup {
			assert.Failf(t, "platform listed twice", "%q: %s and %s", platform, prev, systemID)
		}
		seen[platform] = systemID
	}
	for systemID, extra := range extraPlatforms() {
		_, err := systemdefs.GetSystem(systemID)
		require.NoError(t, err, systemID)
		assert.NotEmpty(t, extra, systemID)
	}
}

func TestPlatformsFor(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"Nintendo 64", "Nintendo 64DD"}, platformsFor(systemdefs.SystemNintendo64))
	assert.Equal(t, []string{"Arcade", "Sega System 32", "ZiNc"}, platformsFor(systemdefs.SystemArcade))
	assert.Equal(t, []string{"Super Nintendo Entertainment System", "Nintendo Satellaview"},
		platformsFor(systemdefs.SystemSNES))
	assert.Equal(t, []string{"Sega SG-1000", "Sega SC-3000"}, platformsFor(systemdefs.SystemSG1000))
	assert.Equal(t, []string{"Windows", "Windows 3.X"}, platformsFor(systemdefs.SystemWindows))
	assert.Equal(t, []string{"Commodore 64", "Commodore MAX Machine"}, platformsFor(systemdefs.SystemC64))
	assert.Equal(t, []string{"Game Wave Family Entertainment System", "GameWave"},
		platformsFor(systemdefs.SystemGameWave))
	assert.Equal(t, []string{"WoW Action Max"}, platformsFor(systemdefs.SystemSinge))
	assert.Equal(t, []string{"XaviXPORT"}, platformsFor(systemdefs.SystemPlugNPlay))
	for systemID, platform := range map[string]string{
		systemdefs.SystemAPF: "APF Imagination Machine", systemdefs.SystemAamberPegasus: "Aamber Pegasus",
		systemdefs.SystemExidySorcerer: "Exidy Sorcerer", systemdefs.SystemHector: "Hector HRX",
		systemdefs.SystemMemotechMTX: "Memotech MTX512", systemdefs.SystemMUGEN: "MUGEN",
		systemdefs.SystemMZ2500: "Sharp MZ-2500", systemdefs.SystemTaitoTypeX: "Taito Type X",
		systemdefs.SystemWASM4: "WASM-4",
	} {
		assert.Equal(t, []string{platform}, platformsFor(systemID), systemID)
	}
	assert.Empty(t, platformsFor("NotASystem"))
}

func TestSystemPlatformsIsACopy(t *testing.T) {
	t.Parallel()
	m := SystemPlatforms()
	m[systemdefs.SystemNES] = "changed"
	assert.NotEqual(t, "changed", SystemPlatforms()[systemdefs.SystemNES])
}

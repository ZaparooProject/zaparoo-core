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
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemIDsAreValid(t *testing.T) {
	t.Parallel()
	for coreID, ssID := range systemIDs {
		_, err := systemdefs.GetSystem(coreID)
		require.NoError(t, err, "unknown Core system %q", coreID)
		assert.Positive(t, ssID, "system %q", coreID)
	}
}

func TestSystemSupportedSystems(t *testing.T) {
	t.Parallel()
	got := SupportedSystems()
	assert.True(t, slices.IsSorted(got))
	require.Len(t, got, len(systemIDs))
	for _, id := range got {
		assert.Contains(t, systemIDs, id)
	}
}

func TestSystemSSSystemID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		coreID string
		want   int
	}{
		{systemdefs.SystemGenesis, 1},
		{systemdefs.SystemNES, 3},
		{systemdefs.SystemSNES, 4},
		{systemdefs.SystemPSX, 57},
		{systemdefs.SystemArcade, 75},
		{systemdefs.SystemCPS2, 7},
		{systemdefs.SystemNeoGeoMVS, 68},
		{systemdefs.SystemSuperGameboy, 9},
		{systemdefs.SystemGenesisPlus, 1},
		{systemdefs.SystemAmiga1200, 64},
		{systemdefs.SystemDoom, 135},
		{systemdefs.SystemPGM2, 75},
		{systemdefs.SystemTaitoF2, 75},
		{systemdefs.SystemPC, 138},
		{systemdefs.SystemPCXT, 135},
		{systemdefs.SystemMZ2200, 314},
		{systemdefs.SystemMZ2500, 314},
		{systemdefs.SystemAamberPegasus, 83},
		{systemdefs.SystemTaitoTypeX, 112},
		{systemdefs.SystemSinge, 170},
		{systemdefs.SystemPinball, 198},
		{systemdefs.SystemWASM4, 262},
	}
	for _, tt := range tests {
		t.Run(tt.coreID, func(t *testing.T) {
			t.Parallel()
			got, ok := ssSystemID(tt.coreID)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	_, ok := ssSystemID("NotASystem")
	assert.False(t, ok)
}

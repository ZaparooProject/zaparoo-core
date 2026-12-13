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

package hasheous

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformIDsAreValid(t *testing.T) {
	t.Parallel()
	for coreID, igdbID := range platformIDs() {
		_, err := systemdefs.GetSystem(coreID)
		require.NoError(t, err, "unknown Core system %q", coreID)
		assert.Positive(t, igdbID, "system %q", coreID)
	}
}

func TestPlatformID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		coreID string
		want   int
	}{
		{systemdefs.SystemNES, 18},
		{systemdefs.SystemSNES, 19},
		{systemdefs.SystemGenesis, 29},
		{systemdefs.SystemGenesisMSU, 29},
		{systemdefs.SystemGameboy2P, 33},
		{systemdefs.SystemPSX, 7},
		{systemdefs.SystemArcade, 52},
		{systemdefs.SystemCPS2, 52},
		{systemdefs.SystemNeoGeoMVS, 80},
		{systemdefs.SystemNeoGeo, 80},
		{systemdefs.SystemDOS, 13},
		{systemdefs.SystemPC, 6},
		{systemdefs.SystemPCXT, 13},
		{systemdefs.SystemSufami, 58},
		{systemdefs.SystemThomson, 156},
		{systemdefs.SystemJ2ME, 55},
		{systemdefs.SystemExidySorcerer, 236},
		{systemdefs.SystemTaitoTypeX, 52},
	}
	for _, tt := range tests {
		t.Run(tt.coreID, func(t *testing.T) {
			t.Parallel()
			got, ok := platformID(tt.coreID)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	_, ok := platformID("NotASystem")
	assert.False(t, ok)
}

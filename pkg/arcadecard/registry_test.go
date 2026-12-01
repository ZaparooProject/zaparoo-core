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

package arcadecard

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLookup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		system string
		key    string
		want   string
	}{
		{system: systemdefs.SystemNAOMI, key: "initdexp", want: "initiald"},
		{system: systemdefs.SystemNAOMI2, key: "INITDV3E", want: "initiald3"},
		{system: systemdefs.SystemTriforce, key: "gg", want: "fzero-ax"},
		{system: systemdefs.SystemLindbergh, key: "initiad4exp", want: "initiald4-export"},
		{system: systemdefs.SystemLindbergh, key: "initiad4c", want: "initiald4"},
		{system: systemdefs.SystemLindbergh, key: "initiad5ex", want: "initiald5-export"},
		{system: systemdefs.SystemPGM2, key: "kov3_102", want: "kov3"},
		{system: systemdefs.SystemArcade, key: "orleg2_10xcn", want: "orleg2"},
		{system: systemdefs.SystemNeoGeo, key: "mslug", want: "neogeo"},
		{system: systemdefs.SystemNeoGeoCD, key: "anything", want: "neogeo"},
	}
	for _, tt := range tests {
		f, ok := Lookup(tt.system, tt.key)
		require.True(t, ok, "%s/%s", tt.system, tt.key)
		assert.Equal(t, tt.want, f.ID, "%s/%s", tt.system, tt.key)
	}
}

func TestLookupMisses(t *testing.T) {
	t.Parallel()
	_, ok := Lookup(systemdefs.SystemNAOMI, "gg")
	assert.False(t, ok, "a key needs the family's system")
	_, ok = Lookup(systemdefs.SystemTriforce, "initdexp")
	assert.False(t, ok)
	_, ok = Lookup(systemdefs.SystemNAOMI, "initd2")
	assert.False(t, ok, "a key without a trailing * must match exactly")
	_, ok = Lookup(systemdefs.SystemGenesis, "initd")
	assert.False(t, ok)
}

func TestRegistryIDsAreUniqueAndValid(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, f := range Families() {
		require.NoError(t, validFamilyID(f.ID), f.ID)
		assert.False(t, seen[f.ID], "duplicate family %s", f.ID)
		seen[f.ID] = true
		assert.True(t, f.Type.Known(), f.ID)
		assert.NotEmpty(t, f.Systems, f.ID)
		got, ok := FamilyByID(f.ID)
		require.True(t, ok)
		assert.Same(t, f, got)
	}
	_, ok := FamilyByID("nope")
	assert.False(t, ok)
}

func TestRomsetKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "initdexp", RomsetKey("roms/naomi2/initdexp.zip"))
	assert.Equal(t, "initdexp", RomsetKey(`C:\Roms\NAOMI\InitDExp.ZIP`))
	assert.Equal(t, "initiad4", RomsetKey("/userdata/roms/lindbergh/initiad4.game"))
	assert.Equal(t, "mslug", RomsetKey("games/NEOGEO/mslug"))
}

func TestValidDataAndMaxSize(t *testing.T) {
	t.Parallel()
	initd := mustFamily(t, "initiald")
	assert.True(t, initd.ValidData(make([]byte, MagneticSize)))
	assert.False(t, initd.ValidData(make([]byte, TrackSize)))
	assert.False(t, initd.ValidData(nil))
	assert.Equal(t, MagneticSize, initd.MaxSize())

	fzero := mustFamily(t, "fzero-ax")
	for _, n := range []int{TrackSize, 2 * TrackSize, MagneticSize} {
		assert.True(t, fzero.ValidData(make([]byte, n)), n)
	}
	assert.False(t, fzero.ValidData(make([]byte, 4*TrackSize)))
	assert.Equal(t, MagneticSize, fzero.MaxSize())

	id4 := mustFamily(t, "initiald4")
	assert.True(t, id4.ValidData(make([]byte, 1828)))
	assert.Equal(t, 1828, id4.MaxSize())

	open := &Family{ID: "x"}
	assert.True(t, open.ValidData(make([]byte, 10)))
	assert.False(t, open.ValidData(make([]byte, MaxDataSize+1)))
	assert.Equal(t, MaxDataSize, open.MaxSize())
}

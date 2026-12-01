//go:build linux && !android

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
package mister

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNeoGeoCardTarget(t *testing.T) {
	t.Parallel()
	root := filepath.Join("media", "fat")
	for _, system := range []string{
		systemdefs.SystemNeoGeo, systemdefs.SystemNeoGeoMVS, systemdefs.SystemNeoGeoAES,
	} {
		target, ok, err := neoGeoCardTarget(root, &platforms.Launcher{SystemID: system},
			"/media/fat/games/NEOGEO/mslug.neo")
		require.NoError(t, err, system)
		require.True(t, ok, system)
		assert.Equal(t, "neogeo", target.Family.ID)
		assert.Equal(t, neoGeoInsertHint, target.InsertHint)
		require.Len(t, target.Files, 1)
		assert.Equal(t, filepath.Join(root, "saves", "NEOGEO", "mslug.sav"), target.Files[0].Path)
		assert.Equal(t, &arcadecard.Region{
			Offset: 0x10000, Size: 0x2000, FileSize: 0x12000,
		}, target.Files[0].Region)
	}
}

func TestNeoGeoCardTargetUnsupported(t *testing.T) {
	t.Parallel()
	_, ok, err := neoGeoCardTarget("root", &platforms.Launcher{SystemID: systemdefs.SystemNeoGeoCD}, "game.chd")
	require.NoError(t, err)
	assert.False(t, ok, "Neo Geo CD")

	_, ok, err = neoGeoCardTarget("root", &platforms.Launcher{SystemID: systemdefs.SystemSNES}, "game.sfc")
	require.NoError(t, err)
	assert.False(t, ok)

	_, ok, err = neoGeoCardTarget("root", nil, "game.neo")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestNeoGeoSaveName(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "mslug.sav", neoGeoSaveName("/media/fat/games/NEOGEO/mslug.neo"))
	assert.Equal(t, "Metal Slug (1996).sav", neoGeoSaveName("games/NEOGEO/Metal Slug (1996).zip"))
	assert.Equal(t, "mslug.sav", neoGeoSaveName("/media/fat/games/NEOGEO/mslug/"))
	assert.Equal(t, "kof98.v2.sav", neoGeoSaveName("kof98.v2.zip"))
	assert.Empty(t, neoGeoSaveName("/"))
}

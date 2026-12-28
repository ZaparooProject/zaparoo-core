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
package esbase

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cardPaths(target platforms.ArcadeCardTarget) []string {
	out := make([]string, 0, len(target.Files))
	for _, f := range target.Files {
		out = append(out, f.Path)
	}
	return out
}

func TestBatoceraArcadeCardsFlycast(t *testing.T) {
	t.Parallel()
	userdata := filepath.Join("data", "userdata")
	romRoot := filepath.Join(userdata, "roms")
	launcher := &platforms.Launcher{SystemID: systemdefs.SystemNAOMI}

	target, ok, err := BatoceraArcadeCards(userdata, romRoot, launcher,
		filepath.Join(romRoot, "naomi", "initd.zip"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "initiald", target.Family.ID)
	assert.Equal(t, flycastInsertHint, target.InsertHint)
	assert.Equal(t, []string{
		filepath.Join(userdata, "saves", "dreamcast", "initd.zip.card"),
		filepath.Join(userdata, "saves", "naomi", "reicast", "initd.zip.card"),
	}, cardPaths(target))
}

func TestBatoceraArcadeCardsFlycastSeats(t *testing.T) {
	t.Parallel()
	userdata := filepath.Join("data", "userdata")
	romRoot := filepath.Join(userdata, "roms")
	launcher := &platforms.Launcher{SystemID: systemdefs.SystemNAOMI}

	target, ok, err := BatoceraArcadeCards(userdata, romRoot, launcher,
		filepath.Join(romRoot, "naomi", "vf4.zip"))
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, target.Files, 4)
	standalone := filepath.Join(userdata, "saves", "dreamcast", "vf4.zip")
	assert.Equal(t, platforms.ArcadeCardFile{Path: standalone + "-p1.card", Seat: 0}, target.Files[0])
	assert.Equal(t, platforms.ArcadeCardFile{Path: standalone + "-p2.card", Seat: 1}, target.Files[1])
}

func TestBatoceraArcadeCardsUnsupported(t *testing.T) {
	t.Parallel()
	userdata := filepath.Join("data", "userdata")
	romRoot := filepath.Join(userdata, "roms")

	_, ok, err := BatoceraArcadeCards(userdata, romRoot,
		&platforms.Launcher{SystemID: systemdefs.SystemNAOMI}, filepath.Join(romRoot, "naomi", "ikaruga.zip"))
	require.NoError(t, err)
	assert.False(t, ok, "a NAOMI game with no card")

	_, ok, err = BatoceraArcadeCards(userdata, romRoot,
		&platforms.Launcher{SystemID: systemdefs.SystemSNES}, filepath.Join(romRoot, "snes", "initd.zip"))
	require.NoError(t, err)
	assert.False(t, ok, "another system")

	_, ok, err = BatoceraArcadeCards(userdata, romRoot, nil, "initd.zip")
	require.NoError(t, err)
	assert.False(t, ok, "no launcher")
}

func TestRomSystemFolderOutsideRoot(t *testing.T) {
	t.Parallel()
	romRoot := filepath.Join("data", "roms")
	assert.Equal(t, "naomi", romSystemFolder(romRoot, filepath.Join(romRoot, "naomi", "sub", "initd.zip")))
	assert.Equal(t, "games", romSystemFolder(romRoot, filepath.Join("media", "games", "initd.zip")))
}

func TestBatoceraArcadeCardsTriforceNotAnImage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	game := filepath.Join(dir, "roms", "triforce", "mkgp.iso")
	require.NoError(t, os.MkdirAll(filepath.Dir(game), 0o750))
	require.NoError(t, os.WriteFile(game, []byte("not a disc"), 0o600))

	_, ok, err := BatoceraArcadeCards(dir, filepath.Join(dir, "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemTriforce}, game)
	require.NoError(t, err)
	assert.False(t, ok)

	_, _, err = BatoceraArcadeCards(dir, filepath.Join(dir, "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemTriforce}, filepath.Join(dir, "missing.iso"))
	require.Error(t, err)
}

func TestBatoceraArcadeCardsLindberghInitialD(t *testing.T) {
	t.Parallel()
	userdata := t.TempDir()
	cardDir := filepath.Join(userdata, "saves", "lindbergh")
	require.NoError(t, os.MkdirAll(cardDir, 0o750))
	for _, name := range []string{"InidCrd000.crd", "InidCard03.crd", "other.crd", "InidCrd001.bak"} {
		require.NoError(t, os.WriteFile(filepath.Join(cardDir, name), []byte{1}, 0o600))
	}
	require.NoError(t, os.Mkdir(filepath.Join(cardDir, "InidCrd999.crd"), 0o750))

	game := filepath.Join(userdata, "roms", "lindbergh", "initiad4.game")
	target, ok, err := BatoceraArcadeCards(userdata, filepath.Join(userdata, "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemLindbergh}, game)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "initiald4", target.Family.ID)
	assert.Equal(t, []string{
		filepath.Join(cardDir, "InidCrd000.crd"),
		filepath.Join(cardDir, "InidCard00.crd"),
	}, cardPaths(target))
	assert.ElementsMatch(t, []string{
		filepath.Join(cardDir, "InidCrd000.crd"),
		filepath.Join(cardDir, "InidCard03.crd"),
	}, target.MoveAside)
}

func TestBatoceraArcadeCardsLindberghNoCardFolder(t *testing.T) {
	t.Parallel()
	userdata := t.TempDir()
	target, ok, err := BatoceraArcadeCards(userdata, filepath.Join(userdata, "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemLindbergh},
		filepath.Join(userdata, "roms", "lindbergh", "initiad5.game"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, target.MoveAside)
}

func TestBatoceraArcadeCardsLindberghSeats(t *testing.T) {
	t.Parallel()
	gameDir := filepath.Join("data", "roms", "lindbergh", "vtennis3")
	target, ok, err := BatoceraArcadeCards("data", filepath.Join("data", "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemLindbergh}, filepath.Join(gameDir, "vtennis3.game"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(gameDir, "Card_01.crd"), Seat: 0},
		{Path: filepath.Join(gameDir, "Card_02.crd"), Seat: 1},
	}, target.Files)

	target, ok, err = BatoceraArcadeCards("data", filepath.Join("data", "roms"),
		&platforms.Launcher{SystemID: systemdefs.SystemLindbergh}, filepath.Join(gameDir, "rtuned.game"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{{Path: filepath.Join(gameDir, "Card_02.crd")}}, target.Files)
}

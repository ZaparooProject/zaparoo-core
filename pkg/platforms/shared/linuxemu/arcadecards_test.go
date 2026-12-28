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

package linuxemu

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cardLaunchers(t *testing.T, home, cardsDir string, flatpak bool) map[string]platforms.Launcher {
	t.Helper()
	options := NewOptions(home, sharedretroarch.Options{})
	options.IncludeRetroArch = false
	options.IncludeProviderDecks = false
	options.CardsDir = cardsDir
	options.Getenv = func(string) string { return "" }
	options.LookPath = func(name string) (string, error) {
		if flatpak {
			return "", errors.New("missing")
		}
		switch name {
		case "flycast", "dolphin-emu", "mame":
			return filepath.Join(home, "bin", name), nil
		default:
			return "", errors.New("missing")
		}
	}
	options.IsFlatpakInstalled = func(id string) bool {
		return flatpak && (id == standalone.FlycastFlatpakID || id == standalone.DolphinFlatpakID ||
			id == "org.mamedev.MAME")
	}
	launchers := Launchers(nil, options, nil)
	byID := make(map[string]platforms.Launcher, len(launchers))
	for i := range launchers {
		byID[launchers[i].ID] = launchers[i]
	}
	return byID
}

func TestNativeStandaloneArcadeCards(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cardsDir := filepath.Join(t.TempDir(), "cards")
	byID := cardLaunchers(t, home, cardsDir, false)

	flycast, ok := byID["FlycastNaomi"]
	require.True(t, ok)
	require.NotNil(t, flycast.ArcadeCards)
	target, found, err := flycast.ArcadeCards(nil, "roms/naomi/initd.zip")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(home, ".local", "share", "flycast", "initd.zip.card")},
	}, target.Files)

	triforce, ok := byID["DolphinTriforce"]
	require.True(t, ok)
	require.NotNil(t, triforce.ArcadeCards)
	assert.Contains(t, triforce.Extensions, ".gcm")
	assert.Contains(t, triforce.Extensions, ".rvz")
	_, found, err = triforce.ArcadeCards(nil, filepath.Join(home, "roms", "triforce", "game.rvz"))
	require.NoError(t, err)
	assert.False(t, found, "compressed images are not read")

	mame, ok := byID["MAME"]
	require.True(t, ok)
	require.NotNil(t, mame.ArcadeCards)
	target, found, err = mame.ArcadeCards(nil, "roms/arcade/orleg2.zip")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(cardsDir, "mame", "orleg2-p1.pg2")},
	}, target.Files)

	byID = cardLaunchers(t, home, "", false)
	assert.Nil(t, byID["MAME"].ArcadeCards, "no card folder")
}

func TestFlatpakStandaloneArcadeCards(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	byID := cardLaunchers(t, home, filepath.Join(t.TempDir(), "cards"), true)

	flycast, ok := byID["FlycastNaomi"]
	require.True(t, ok)
	target, found, err := flycast.ArcadeCards(nil, "roms/naomi/vf4.zip")
	require.NoError(t, err)
	require.True(t, found)
	data := filepath.Join(home, ".var", "app", standalone.FlycastFlatpakID, "data", "flycast")
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(data, "vf4.zip-p1.card"), Seat: 0},
		{Path: filepath.Join(data, "vf4.zip-p2.card"), Seat: 1},
	}, target.Files)
	_, ok = byID["DolphinTriforce"]
	assert.True(t, ok)
}

func TestFlatpakMAMEGetsWritableCardFolder(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cardsDir := filepath.Join(t.TempDir(), "cards")
	game := filepath.Join(home, "arcade", "orleg2.zip")
	require.NoError(t, os.MkdirAll(filepath.Dir(game), 0o750))
	require.NoError(t, os.WriteFile(game, []byte("zip"), 0o600))
	var def *standaloneDef
	for i := range nativeStandaloneDefs {
		if nativeStandaloneDefs[i].id == "MAME" {
			def = &nativeStandaloneDefs[i]
		}
	}
	require.NotNil(t, def)
	options := NewOptions(home, sharedretroarch.Options{})
	options.CardsDir = cardsDir
	options.MAMEShowConfig = func(*platforms.LaunchCommand) ([]byte, error) {
		return []byte("rompath roms\n"), nil
	}

	command, err := buildStandaloneLaunchCommandForInstallation(&options, def, standaloneInstallation{
		executable: "flatpak", flatpakID: "org.mamedev.MAME",
	}, game)
	require.NoError(t, err)
	card := filepath.Join(cardsDir, "mame", "orleg2-p1.pg2")
	assert.Equal(t, []string{
		"run", "--filesystem=" + filepath.Dir(game) + ":ro", "--filesystem=" + filepath.Dir(card),
		"--die-with-parent", "org.mamedev.MAME",
		"-rompath", filepath.Dir(game) + ";roms", "-memc1", card, "orleg2",
	}, command.Args)

	_, err = flatpakRunArgsWithCommand("example.App", "", game, nil, "relative")
	require.Error(t, err, "unsafe writable folder")
}

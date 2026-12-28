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

package helpers

import (
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
)

// BenchmarkMatchScanFile_MiSTerArchive matches the entries of a large ROM
// archive, as an index walk does for every member of every zip, against a
// MiSTer-shaped launcher: its games folder under MiSTer's roots and the
// default scan excludes every MiSTer launcher carries.
func BenchmarkMatchScanFile_MiSTerArchive(b *testing.B) {
	roots := []string{
		"/media/fat/_Homebrew",
		"/media/usb0/games", "/media/usb0", "/media/usb1/games", "/media/usb1",
		"/media/fat/cifs/games", "/media/fat/cifs", "/media/fat/games", "/media/fat",
	}
	pl := &rootsPlatform{MockPlatform: mocks.NewMockPlatform(), roots: roots}
	pl.On("RootDirs", mock.Anything).Return(roots).Maybe()
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{{
		ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"},
		Extensions: []string{".sfc", ".smc", ".bin", ".bs", ".spc"},
		ScanExcludes: []string{
			"boot.rom", "boot[0-9].rom", "boot.vhd", "boot[0-3].vhd", "boot.zip/boot.vhd",
			"blank.vhd", "blank.zip/blank.vhd", "empty_hdd.zip/boot.vhd", "sid_data.bin",
		},
	}}).Maybe()
	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	previous := GlobalLauncherCache
	cache := &LauncherCache{}
	cache.Initialize(pl, cfg)
	GlobalLauncherCache = cache
	b.Cleanup(func() {
		GlobalLauncherCache = previous
		testLauncherCacheMutex.Unlock()
	})
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	matcher := NewLauncherMatcher(cfg, pl)
	entries := make([]string, 1000)
	for i := range entries {
		entries[i] = fmt.Sprintf(
			"/media/fat/games/SNES/@SNES - EverDrive Pack.zip/%c/Game Title %d (USA) (Rev %d).sfc", 'A'+i%26, i, i%3)
	}

	b.ReportAllocs()
	for b.Loop() {
		for _, entry := range entries {
			if !matcher.MatchSystemArchiveEntryForScan("SNES", entry) {
				b.Fatal("entry not matched")
			}
		}
	}
}

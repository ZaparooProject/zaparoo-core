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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
)

// rootsPlatform answers RootDirs and Settings directly, so the benchmark
// measures matching rather than the mock.
type rootsPlatform struct {
	*mocks.MockPlatform
	roots []string
}

func (p *rootsPlatform) RootDirs(*config.Instance) []string { return p.roots }

func (*rootsPlatform) Settings() platforms.Settings { return platforms.Settings{} }

// BenchmarkPathIsLauncher_MiSTerShape asks every launcher of a MiSTer-sized
// set about one game, over MiSTer's 19 games folders, as choosing a launcher
// for a launch does several times.
func BenchmarkPathIsLauncher_MiSTerShape(b *testing.B) {
	roots := []string{
		"/media/fat/_Homebrew",
		"/media/usb0/games", "/media/usb0", "/media/usb1/games", "/media/usb1",
		"/media/usb2/games", "/media/usb2", "/media/usb3/games", "/media/usb3",
		"/media/usb4/games", "/media/usb4", "/media/usb5/games", "/media/usb5",
		"/media/network/games", "/media/network", "/media/fat/cifs/games", "/media/fat/cifs",
		"/media/fat/games", "/media/fat",
	}
	pl := &rootsPlatform{MockPlatform: mocks.NewMockPlatform(), roots: roots}
	pl.On("RootDirs", mock.Anything).Return(roots).Maybe()
	systems := systemdefs.AllSystems()
	launchers := make([]platforms.Launcher, 0, len(systems))
	for i, system := range systems {
		launchers = append(launchers, platforms.Launcher{
			ID: system.ID, SystemID: system.ID, Folders: []string{system.ID},
			Extensions: []string{fmt.Sprintf(".x%03d", i)},
		})
	}
	cfg := &config.Instance{}
	path := "/media/fat/games/NES/Super Mario Bros (USA).nes"
	// Core logs at info unless debug logging is on, so trace lines cost
	// nothing there.
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	b.ReportAllocs()
	for b.Loop() {
		for i := range launchers {
			_ = PathIsLauncher(cfg, pl, &launchers[i], path)
		}
	}
}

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

package linux

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/spf13/afero"
)

// BackupDefinitions lists the arcade card folders of the native and Flatpak
// Flycast and Dolphin installs.
func (*Platform) BackupDefinitions() []platforms.BackupDefinition {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return linuxCardBackupDefinitions(afero.NewOsFs(), home, os.Getenv, exec.LookPath)
}

// BackupPlan backs up the same card folders it restores to.
func (p *Platform) BackupPlan() platforms.BackupPlan {
	return platforms.BackupPlan{Definitions: p.BackupDefinitions()}
}

func linuxCardBackupDefinitions(
	fs afero.Fs, home string, getenv func(string) string, lookPath func(string) (string, error),
) []platforms.BackupDefinition {
	if !filepath.IsAbs(home) {
		return nil
	}
	var roots []standalone.CardBackupRoot
	for _, flycast := range []struct {
		name string
		dirs standalone.FlycastDirs
	}{
		{name: "flycast", dirs: standalone.FlycastXDGDirs(home, getenv)},
		{name: "flycast-flatpak", dirs: standalone.FlycastFlatpakDirs(home)},
	} {
		if dir, err := standalone.FlycastCardRoot(fs, flycast.dirs); err == nil {
			roots = append(roots, standalone.FlycastCardBackupRoot(flycast.name, dir))
		}
	}
	// A portable Dolphin keeps its user folder beside the executable, so
	// the one on PATH decides it.
	exeDir := ""
	if exe, err := lookPath("dolphin-emu"); err == nil {
		exeDir = filepath.Dir(exe)
	}
	roots = append(roots,
		standalone.DolphinCardBackupRoot("dolphin", standalone.DolphinLinuxUserDir(fs, exeDir, home, getenv)),
		standalone.DolphinCardBackupRoot("dolphin-flatpak", standalone.DolphinFlatpakUserDir(home)),
	)
	return standalone.CardBackupDefinitions(fs, roots)
}

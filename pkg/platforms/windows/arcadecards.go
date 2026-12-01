//go:build windows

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

package windows

import (
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/spf13/afero"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	flycastEmulatorName = "Flycast"
	dolphinEmulatorName = "Dolphin"
	dolphinRegistryKey  = `Software\Dolphin Emulator`
)

// dolphinUserDir returns the user directory of the Dolphin install, read
// from the same registry values and folders Dolphin itself checks.
func dolphinUserDir(install standalone.WindowsInstall) (string, bool) {
	env := &standalone.DolphinWindowsEnv{FS: afero.NewOsFs(), ExeDir: install.Dir}
	if key, err := registry.OpenKey(registry.CURRENT_USER, dolphinRegistryKey, registry.QUERY_VALUE); err == nil {
		if local, _, err := key.GetIntegerValue("LocalUserConfig"); err == nil {
			env.LocalUserConfig = local != 0
		}
		if path, _, err := key.GetStringValue("UserConfigPath"); err == nil {
			env.UserConfigPath = path
		}
		_ = key.Close()
	}
	if docs, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0); err == nil {
		env.Documents = docs
	}
	if appData, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0); err == nil {
		env.AppData = appData
	}
	return standalone.DolphinWindowsUserDir(env), true
}

// BackupDefinitions lists the arcade card folders of the Flycast and
// Dolphin installs on this PC.
func (p *Platform) BackupDefinitions() []platforms.BackupDefinition {
	return standalone.CardBackupDefinitions(afero.NewOsFs(), p.cardBackupRoots())
}

// BackupPlan backs up the same card folders it restores to.
func (p *Platform) BackupPlan() platforms.BackupPlan {
	return platforms.BackupPlan{Definitions: p.BackupDefinitions()}
}

func (p *Platform) cardBackupRoots() []standalone.CardBackupRoot {
	installs := p.cardEmulatorInstalls()
	fs := afero.NewOsFs()
	var roots []standalone.CardBackupRoot
	if install, ok := installs[flycastEmulatorName]; ok {
		if dir, err := standalone.FlycastCardRoot(fs, standalone.FlycastWindowsDirs(install.Exe)); err == nil {
			roots = append(roots, standalone.FlycastCardBackupRoot("flycast", dir))
		}
	}
	if install, ok := installs[dolphinEmulatorName]; ok {
		if dir, found := dolphinUserDir(install); found {
			roots = append(roots, standalone.DolphinCardBackupRoot("dolphin", dir))
		}
	}
	return roots
}

// cardEmulatorInstalls looks for Flycast and Dolphin now, so a backup finds
// an emulator installed since launchers were last built. Installs the last
// launcher build found win, since they include paths set in the config.
func (p *Platform) cardEmulatorInstalls() map[string]standalone.WindowsInstall {
	var emulators []standalone.WindowsEmulator
	for _, emu := range standalone.WindowsEmulators() {
		if emu.Name == flycastEmulatorName || emu.Name == dolphinEmulatorName {
			emulators = append(emulators, emu)
		}
	}
	installs := standalone.DiscoverWindows(windowsStandaloneEnv(nil), emulators)
	p.standaloneInstallsMu.Lock()
	defer p.standaloneInstallsMu.Unlock()
	for _, emu := range emulators {
		if install, ok := p.standaloneInstalls[emu.Name]; ok {
			installs[emu.Name] = install
		}
	}
	return installs
}

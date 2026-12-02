//go:build !windows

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

// These tests write macOS paths with forward slashes; the discovery they
// cover only runs on macOS.

package standalone

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const infoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDocumentTypes</key>
	<array><dict><key>CFBundleExecutable</key><string>Nested</string></dict></array>
	<key>CFBundleExecutable</key>
	<string>%s</string>
</dict>
</plist>`

func writeApp(t *testing.T, fs afero.Fs, app, exe string, plist bool) {
	t.Helper()
	macOS := filepath.Join(app, "Contents", "MacOS")
	require.NoError(t, fs.MkdirAll(macOS, 0o755))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(macOS, exe), []byte("bin"), 0o755))
	if plist {
		data := []byte(infoPlistFor(exe))
		require.NoError(t, afero.WriteFile(fs, filepath.Join(app, "Contents", "Info.plist"), data, 0o644))
	}
}

func infoPlistFor(exe string) string {
	return fmt.Sprintf(infoPlist, exe)
}

func TestParseBundleExecutable(t *testing.T) {
	t.Parallel()

	name, err := parseBundleExecutable([]byte(infoPlistFor("DuckStation")))
	require.NoError(t, err)
	assert.Equal(t, "DuckStation", name)

	_, err = parseBundleExecutable([]byte("bplist00..."))
	require.Error(t, err)

	_, err = parseBundleExecutable([]byte(`<plist><dict><key>Other</key><string>x</string></dict></plist>`))
	require.ErrorIs(t, err, errNoBundleExecutable)

	_, err = parseBundleExecutable([]byte(`<plist><dict><key>CFBundleExecutable</key><array/></dict></plist>`))
	require.ErrorIs(t, err, errNoBundleExecutable)
}

func TestBundleExecutable(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()

	writeApp(t, fs, "/Applications/Dolphin.app", "Dolphin", true)
	assert.Equal(t, "/Applications/Dolphin.app/Contents/MacOS/Dolphin",
		BundleExecutable(fs, "/Applications/Dolphin.app"))

	// No plist: the only executable is used.
	writeApp(t, fs, "/Applications/mGBA.app", "mGBA", false)
	assert.Equal(t, "/Applications/mGBA.app/Contents/MacOS/mGBA", BundleExecutable(fs, "/Applications/mGBA.app"))

	// No plist and two executables: ambiguous.
	writeApp(t, fs, "/Applications/Two.app", "a", false)
	writeApp(t, fs, "/Applications/Two.app", "b", false)
	assert.Empty(t, BundleExecutable(fs, "/Applications/Two.app"))

	// A plist naming a path outside Contents/MacOS is refused.
	writeApp(t, fs, "/Applications/Evil.app", "Evil", false)
	require.NoError(t, afero.WriteFile(fs, "/Applications/Evil.app/Contents/Info.plist",
		[]byte(infoPlistFor("../../../../bin/sh")), 0o644))
	assert.Empty(t, BundleExecutable(fs, "/Applications/Evil.app"))
}

func TestDiscoverMac(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeApp(t, fs, "/Applications/PCSX2-v2.2.0.app", "PCSX2-qt", true)
	writeApp(t, fs, "/Users/player/Applications/DuckStation.app", "DuckStation", true)
	writeApp(t, fs, "/Applications/Not An Emulator.app", "x", true)
	writeApp(t, fs, "/Volumes/Games/Emus/Dolphin.app", "Dolphin", true)
	require.NoError(t, afero.WriteFile(fs, "/opt/homebrew/bin/mame", []byte("bin"), 0o755))
	// Present but not executable.
	require.NoError(t, afero.WriteFile(fs, "/opt/homebrew/bin/mednafen", []byte("bin"), 0o644))

	emulators := MacEmulators()
	systems := MacEmulatorSystems(emulators)
	env := &MacEnv{
		FS:      fs,
		AppDirs: MacAppDirs("/Users/player"),
		BinDirs: MacBinDirs(),
		Configured: func(id string) string {
			if id == "DolphinWii" {
				return "/Volumes/Games/Emus"
			}
			return ""
		},
	}
	installs := DiscoverMac(env, emulators, systems)

	assert.Equal(t, MacInstall{
		Exe: "/Applications/PCSX2-v2.2.0.app/Contents/MacOS/PCSX2-qt", App: "/Applications/PCSX2-v2.2.0.app",
		Source: "applications",
	}, installs["PCSX2"])
	assert.Equal(t, "/Users/player/Applications/DuckStation.app/Contents/MacOS/DuckStation",
		installs["DuckStation"].Exe)
	assert.Equal(t, MacInstall{
		Exe: "/Volumes/Games/Emus/Dolphin.app/Contents/MacOS/Dolphin", App: "/Volumes/Games/Emus/Dolphin.app",
		Source: "install_dir",
	}, installs["Dolphin"])
	assert.Equal(t, MacInstall{Exe: "/opt/homebrew/bin/mame", Source: "path"}, installs["MAME"])
	assert.NotContains(t, installs, "Mednafen")
	assert.Len(t, installs, 4)

	launchers := MacLaunchers(emulators, systems, installs, func(id string) bool { return id == "DolphinWii" })
	ids := make([]string, 0, len(launchers))
	for i := range launchers {
		ids = append(ids, launchers[i].ID)
	}
	assert.Contains(t, ids, "DolphinGameCube")
	assert.NotContains(t, ids, "DolphinWii")
	assert.Contains(t, ids, "PCSX2")
	assert.Contains(t, ids, "MAME")
}

func TestMacEmulatorsAllHaveLaunchers(t *testing.T) {
	t.Parallel()
	emulators := MacEmulators()
	systems := MacEmulatorSystems(emulators)
	for _, emu := range emulators {
		win, ok := systems[emu.Name]
		require.True(t, ok, "%s has no Windows table entry", emu.Name)
		assert.NotEmpty(t, win.Systems, emu.Name)
		assert.False(t, win.WorkDirInstall, emu.Name)
		assert.True(t, len(emu.Bundles) > 0 || len(emu.Bins) > 0, emu.Name)
	}
}

func TestMacLauncherCommand(t *testing.T) {
	t.Parallel()
	fs := afero.NewOsFs()
	dir := t.TempDir()
	rom := filepath.Join(dir, "game.iso")
	require.NoError(t, afero.WriteFile(fs, rom, []byte("iso"), 0o644))

	emulators := []MacEmulator{{Name: "Dolphin", Bundles: []string{"Dolphin*"}}}
	systems := MacEmulatorSystems(emulators)
	installs := map[string]MacInstall{"Dolphin": {
		Exe: "/Applications/Dolphin.app/Contents/MacOS/Dolphin", App: "/Applications/Dolphin.app",
	}}
	launchers := MacLaunchers(emulators, systems, installs, nil)
	require.NotEmpty(t, launchers)
	cmd, err := launchers[0].BuildLaunchCommand(nil, rom, nil)
	require.NoError(t, err)
	assert.Equal(t, "/Applications/Dolphin.app/Contents/MacOS/Dolphin", cmd.Executable)
	assert.Equal(t, []string{"-b", "-e", rom}, cmd.Args)
	assert.Empty(t, cmd.Dir)
}

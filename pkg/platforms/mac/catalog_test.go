//go:build unix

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

package mac

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testHome = "/Users/player"

func writeTestApp(t *testing.T, fs afero.Fs, app, exe string) {
	t.Helper()
	macOS := filepath.Join(app, "Contents", "MacOS")
	require.NoError(t, fs.MkdirAll(macOS, 0o755))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(macOS, exe), []byte("bin"), 0o755))
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
		`<key>CFBundleExecutable</key><string>` + exe + `</string></dict></plist>`
	require.NoError(t, afero.WriteFile(fs, filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644))
}

func launcherIDs(launchers []platforms.Launcher) []string {
	ids := make([]string, 0, len(launchers))
	for i := range launchers {
		ids = append(ids, launchers[i].ID)
	}
	return ids
}

func findLauncher(t *testing.T, launchers []platforms.Launcher, id string) *platforms.Launcher {
	t.Helper()
	for i := range launchers {
		if launchers[i].ID == id {
			return &launchers[i]
		}
	}
	require.Failf(t, "launcher not found", "%s", id)
	return nil
}

func firstIndex(ids []string, match func(string) bool) int {
	for i, id := range ids {
		if match(id) {
			return i
		}
	}
	return -1
}

func lastIndex(ids []string, match func(string) bool) int {
	for i := len(ids) - 1; i >= 0; i-- {
		if match(ids[i]) {
			return i
		}
	}
	return -1
}

func isRetroArch(id string) bool { return strings.HasPrefix(id, "RetroArch") }
func isOpenEmu(id string) bool   { return strings.HasPrefix(id, openEmuName) }

func newTestCatalogEnv(fs afero.Fs) *catalogEnv {
	return &catalogEnv{
		fs:      fs,
		home:    testHome,
		dataDir: "/data",
		roots:   []string{testHome + "/ROMs"},
	}
}

func TestInstalledLaunchersOrder(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/Dolphin.app", "Dolphin")
	writeTestApp(t, fs, "/Applications/RetroArch.app", "RetroArch")
	writeTestApp(t, fs, "/Applications/OpenEmu.app", "OpenEmu")
	writeTestApp(t, fs, "/Applications/Heroic.app", "Heroic")
	writeTestApp(t, fs, testHome+"/Applications/Moonlight.app", "Moonlight")

	ids := launcherIDs(installedLaunchers(newTestCatalogEnv(fs)))

	dolphin := firstIndex(ids, func(id string) bool { return strings.HasPrefix(id, "Dolphin") })
	firstRetroArch, lastRetroArch := firstIndex(ids, isRetroArch), lastIndex(ids, isRetroArch)
	firstOpenEmu, lastOpenEmu := firstIndex(ids, isOpenEmu), lastIndex(ids, isOpenEmu)
	heroic := firstIndex(ids, func(id string) bool { return id == heroicName })
	moonlight := firstIndex(ids, func(id string) bool { return id == moonlightName })

	require.NotEqual(t, -1, dolphin)
	require.NotEqual(t, -1, firstRetroArch)
	require.NotEqual(t, -1, firstOpenEmu)
	// On equal specificity the first launcher wins, so the order decides
	// which app runs a file several could open.
	assert.Less(t, dolphin, firstRetroArch)
	assert.Less(t, lastRetroArch, firstOpenEmu)
	assert.Less(t, lastOpenEmu, heroic)
	assert.Less(t, heroic, moonlight)
}

func TestInstalledLaunchersNothingInstalled(t *testing.T) {
	t.Parallel()
	assert.Empty(t, installedLaunchers(newTestCatalogEnv(afero.NewMemMapFs())))
}

func TestInstalledLaunchersSkipsTakenIDs(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/OpenEmu.app", "OpenEmu")
	writeTestApp(t, fs, "/Applications/Heroic.app", "Heroic")
	env := newTestCatalogEnv(fs)
	env.taken = customIDTaken([]platforms.Launcher{{ID: "openemuSNES"}, {ID: "HEROIC"}})

	ids := launcherIDs(installedLaunchers(env))
	assert.NotContains(t, ids, openEmuName+systemdefs.SystemSNES)
	assert.NotContains(t, ids, heroicName)
	assert.Contains(t, ids, openEmuName+systemdefs.SystemNES)
}

func TestRetroArchLauncherUsesDylibCores(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/RetroArch.app", "RetroArch")

	var snes *sharedretroarch.CoreLaunch
	for _, core := range sharedretroarch.CoreLaunches(sharedretroarch.ProfileDesktop) {
		if core.SystemID == systemdefs.SystemSNES {
			snes = &core
			break
		}
	}
	require.NotNil(t, snes)
	dylib := strings.TrimSuffix(snes.Core, ".so") + ".dylib"
	cores := retroArchCoresDir(testHome)
	require.NoError(t, fs.MkdirAll(cores, 0o755))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(cores, dylib), []byte("core"), 0o644))

	launchers := installedLaunchers(newTestCatalogEnv(fs))
	launcher := findLauncher(t, launchers, snes.ID)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	assert.NotNil(t, launcher.Kill, "RetroArch is stopped over its network command port")

	cfg, err := testhelpers.NewTestConfig(testhelpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	cmd, err := launcher.BuildLaunchCommand(cfg, "/Users/player/ROMs/snes/game.sfc", nil)
	require.NoError(t, err)
	assert.Equal(t, "/Applications/RetroArch.app/Contents/MacOS/RetroArch", cmd.Executable)
	assert.Contains(t, cmd.Args, filepath.Join(cores, dylib))
	assert.Contains(t, cmd.Args, "--fullscreen")
	assert.Contains(t, strings.Join(cmd.Args, " "), "/data/"+retroArchNetworkConfig)
}

func TestOpenEmuLaunchers(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/OpenEmu.app", "OpenEmu")

	var started [][]string
	var quit []string
	env := newTestCatalogEnv(fs)
	env.start = func(cmd *exec.Cmd) error {
		started = append(started, cmd.Args)
		return nil
	}
	env.quit = func(app string) error {
		quit = append(quit, app)
		return nil
	}

	launchers := installedLaunchers(env)
	require.Len(t, launchers, len(openEmuSystems()), "every OpenEmu system has a RetroArch desktop core to borrow from")

	snes := findLauncher(t, launchers, openEmuName+systemdefs.SystemSNES)
	assert.Equal(t, systemdefs.SystemSNES, snes.SystemID)
	assert.Equal(t, platforms.LifecycleFireAndForget, snes.Lifecycle)
	assert.NotEmpty(t, snes.Folders)
	assert.Contains(t, snes.Extensions, ".sfc")

	proc, err := snes.Launch(&config.Instance{}, "/Users/player/ROMs/snes/-game.sfc", nil)
	require.NoError(t, err)
	assert.Nil(t, proc)
	assert.Equal(t, [][]string{{"open", "-a", "/Applications/OpenEmu.app", "--", "/Users/player/ROMs/snes/-game.sfc"}},
		started)

	require.NoError(t, snes.Kill(&config.Instance{}))
	assert.Equal(t, []string{"/Applications/OpenEmu.app"}, quit)

	env.start = func(*exec.Cmd) error { return errors.New("no open") }
	launchers = installedLaunchers(env)
	_, err = findLauncher(t, launchers, openEmuName+systemdefs.SystemSNES).
		Launch(&config.Instance{}, "/x.sfc", nil)
	require.Error(t, err)
}

func TestHeroicLauncherCommand(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/Heroic.app", "Heroic")

	heroic := findLauncher(t, installedLaunchers(newTestCatalogEnv(fs)), heroicName)
	assert.Equal(t, platforms.LifecycleBlocking, heroic.Lifecycle)
	assert.NotNil(t, heroic.Scanner)

	cmd, err := heroic.BuildLaunchCommand(nil, "heroic://legendary:Fortnite", nil)
	require.NoError(t, err)
	assert.Equal(t, "/Applications/Heroic.app/Contents/MacOS/Heroic", cmd.Executable)
	require.Len(t, cmd.Args, 2)
	assert.Equal(t, "--no-gui", cmd.Args[0])
	assert.Contains(t, cmd.Args[1], "appName=Fortnite")
	assert.Contains(t, cmd.Args[1], "runner=legendary")

	_, err = heroic.BuildLaunchCommand(nil, "heroic://", nil)
	require.Error(t, err)
}

func TestMoonlightLauncherCommand(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/Moonlight.app", "Moonlight")

	moonlight := findLauncher(t, installedLaunchers(newTestCatalogEnv(fs)), moonlightName)
	assert.True(t, moonlight.AllowListOnly)

	target := filepath.Join(t.TempDir(), "Desktop.moonlight")
	require.NoError(t, afero.WriteFile(afero.NewOsFs(), target, []byte(`{"host":"pc.local","app":"Desktop"}`), 0o600))
	cmd, err := moonlight.BuildLaunchCommand(nil, target, nil)
	require.NoError(t, err)
	assert.Equal(t, "/Applications/Moonlight.app/Contents/MacOS/Moonlight", cmd.Executable)
	assert.Equal(t, []string{"stream", "pc.local", "Desktop"}, cmd.Args)
}

func TestInstalledLaunchersAttachESDEGamelists(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeTestApp(t, fs, "/Applications/OpenEmu.app", "OpenEmu")

	launchers := installedLaunchers(newTestCatalogEnv(fs))
	assert.Nil(t, findLauncher(t, launchers, openEmuName+systemdefs.SystemSNES).Scanner,
		"no gamelist scanner without an ES-DE gamelists folder")

	require.NoError(t, fs.MkdirAll(filepath.Join(testHome, "ES-DE", "gamelists"), 0o755))
	launchers = installedLaunchers(newTestCatalogEnv(fs))
	assert.NotNil(t, findLauncher(t, launchers, openEmuName+systemdefs.SystemSNES).Scanner)
}

func TestRootDirs(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"/Volumes/Games", testHome + "/ROMs"},
		rootDirs([]string{"/Volumes/Games", "", "/Volumes/Games/"}, testHome))
	assert.Equal(t, []string{testHome + "/ROMs"}, rootDirs([]string{testHome + "/ROMs"}, testHome))
	assert.Equal(t, []string{"/Volumes/Games"}, rootDirs([]string{"/Volumes/Games"}, ""))
}

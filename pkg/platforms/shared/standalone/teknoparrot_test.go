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

package standalone

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func teknoParrotInstall(t *testing.T, fs afero.Fs) WindowsInstall {
	t.Helper()
	dir := filepath.Join(cardTestRoot(t), "TeknoParrot")
	exe := filepath.Join(dir, "TeknoParrotUi.exe")
	require.NoError(t, afero.WriteFile(fs, exe, []byte("exe"), 0o600))
	return WindowsInstall{Exe: exe, Dir: dir, Source: "test"}
}

func writeTeknoParrotProfile(t *testing.T, fs afero.Fs, dir, folder, name, content string) {
	t.Helper()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dir, folder, name), []byte(content), 0o600))
}

func TestScanTeknoParrotProfiles(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	install := teknoParrotInstall(t, fs)

	results, err := ScanTeknoParrotProfiles(fs, install.Dir)
	require.NoError(t, err)
	assert.Empty(t, results, "no profile folder yet")

	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "SR3.xml",
		"\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?>\n"+
			"<GameProfile><GameName>Sega Rally 3</GameName>"+
			"<GamePath>D:\\Games\\SR3\\Rally.exe</GamePath></GameProfile>")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "ID6.xml",
		"<GameProfile><GamePath>D:\\Games\\ID6\\id6.exe</GamePath></GameProfile>")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "NoPath.xml",
		"<GameProfile><GameName>Not set up</GameName><GamePath>  </GamePath></GameProfile>")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "Broken.xml", "<GameProfile><GamePath>")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "-bad.xml",
		"<GameProfile><GamePath>D:\\x.exe</GamePath></GameProfile>")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "notes.txt", "hello")
	writeTeknoParrotProfile(t, fs, install.Dir, "UserProfiles", "NoGame.xml",
		"<GameProfile><GamePath>D:\\Games\\x.exe</GamePath></GameProfile>")
	for _, name := range []string{"SR3.xml", "ID6.xml", "NoPath.xml", "Broken.xml", "-bad.xml"} {
		writeTeknoParrotProfile(t, fs, install.Dir, "GameProfiles", name, "<GameProfile/>")
	}
	require.NoError(t, fs.MkdirAll(filepath.Join(install.Dir, "GameProfiles", "NoGame.xml"), 0o750),
		"a folder is not a game profile")

	results, err = ScanTeknoParrotProfiles(fs, install.Dir)
	require.NoError(t, err)
	assert.Equal(t, []platforms.ScanResult{
		{
			Name:  "ID6",
			Path:  virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, "ID6", "ID6"),
			NoExt: true,
		},
		{
			Name:  "Sega Rally 3",
			Path:  virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, "SR3", "Sega Rally 3"),
			NoExt: true,
		},
	}, results)
}

func TestTeknoParrotLauncherBuildsProfileCommand(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	install := teknoParrotInstall(t, fs)
	writeTeknoParrotProfile(t, fs, install.Dir, "GameProfiles", "SR3.xml", "<GameProfile/>")
	launcher := NewTeknoParrotLauncher(fs, install, nil)

	assert.Equal(t, "TeknoParrot", launcher.ID)
	assert.Equal(t, systemdefs.SystemArcade, launcher.SystemID)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	require.NoError(t, launcher.Availability(nil))

	path := virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, "SR3", "Sega Rally 3")
	assert.True(t, launcher.Test(nil, path))
	command, err := launcher.BuildLaunchCommand(nil, path, nil)
	require.NoError(t, err)
	assert.Equal(t, &platforms.LaunchCommand{
		Executable: install.Exe,
		Args:       []string{"--profile=SR3.xml"},
		Dir:        install.Dir,
	}, command)

	require.NoError(t, launcher.Preflight(nil, path, nil))

	missing := virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, "ID6", "ID6")
	_, err = launcher.BuildLaunchCommand(nil, missing, nil)
	require.Error(t, err, "no game profile")
	require.Error(t, launcher.Preflight(nil, missing, nil), "refused before the running game stops")

	for _, name := range []string{"..", "-x", "a/b", `a\b`, "C:x", ".hidden"} {
		bad := virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, name, "x")
		_, err = launcher.BuildLaunchCommand(nil, bad, nil)
		require.Error(t, err, name)
		require.Error(t, launcher.Preflight(nil, bad, nil), name)
	}
}

func TestTeknoParrotLauncherTestRejectsOtherPaths(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	launcher := NewTeknoParrotLauncher(fs, teknoParrotInstall(t, fs), nil)
	for _, path := range []string{"teknoparrot://", "teknoparrot:///Game", "/not/a/uri", "steam://123/Game"} {
		assert.False(t, launcher.Test(nil, path), path)
	}
}

func TestTeknoParrotLauncherUnavailableWhenExeGone(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	install := teknoParrotInstall(t, fs)
	launcher := NewTeknoParrotLauncher(fs, install, nil)
	require.NoError(t, fs.Remove(install.Exe))
	require.Error(t, launcher.Availability(nil))
}

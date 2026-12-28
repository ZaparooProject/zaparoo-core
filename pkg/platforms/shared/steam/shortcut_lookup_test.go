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

package steam

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fixtures"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeShortcutsFS(t *testing.T, fs afero.Fs, steamDir, userID string, shortcuts []fixtures.TestShortcut) string {
	t.Helper()
	path := filepath.Join(steamDir, "userdata", userID, "config", "shortcuts.vdf")
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, afero.WriteFile(fs, path, fixtures.BuildShortcutsVDF(shortcuts), 0o600))
	return path
}

func TestShortcutLookupMatchesScannerPath(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	steamDir := filepath.Join(string(filepath.Separator), "steam")
	writeShortcutsFS(t, fs, steamDir, "111", []fixtures.TestShortcut{
		{AppID: 10, AppName: "Other", Exe: `"/missing/other"`},
	})
	writeShortcutsFS(t, fs, steamDir, "222", []fixtures.TestShortcut{
		{AppID: 3873367041, AppName: "Shortcut: A Game", Exe: `"/missing/game"`},
	})

	scanned, err := scanSteamShortcutsFiltered(fs, steamDir, nil)
	require.NoError(t, err)
	var want string
	for _, result := range scanned {
		if result.Name == "Shortcut: A Game" {
			want = result.Path
		}
	}
	require.NotEmpty(t, want)

	name, path, found := NewShortcutLookup(fs).Lookup(steamDir, 3873367041)
	require.True(t, found)
	assert.Equal(t, "Shortcut: A Game", name)
	assert.Equal(t, want, path)
}

func TestShortcutLookupNotFound(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	steamDir := filepath.Join(string(filepath.Separator), "steam")
	writeShortcutsFS(t, fs, steamDir, "111", []fixtures.TestShortcut{
		{AppID: 10, AppName: "Other"},
		{AppID: 20, AppName: ""},
	})
	lookup := NewShortcutLookup(fs)

	for _, appID := range []int{20, 30, -1} {
		_, _, found := lookup.Lookup(steamDir, appID)
		assert.False(t, found, appID)
	}
	_, _, found := lookup.Lookup("", 10)
	assert.False(t, found)
	_, _, found = lookup.Lookup(filepath.Join(string(filepath.Separator), "missing"), 10)
	assert.False(t, found)
}

func TestShortcutLookupSkipsMalformedFile(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	steamDir := filepath.Join(string(filepath.Separator), "steam")
	bad := filepath.Join(steamDir, "userdata", "111", "config", "shortcuts.vdf")
	require.NoError(t, fs.MkdirAll(filepath.Dir(bad), 0o750))
	require.NoError(t, afero.WriteFile(fs, bad, []byte("invalid binary"), 0o600))
	writeShortcutsFS(t, fs, steamDir, "222", []fixtures.TestShortcut{{AppID: 10, AppName: "Game"}})

	name, _, found := NewShortcutLookup(fs).Lookup(steamDir, 10)
	require.True(t, found)
	assert.Equal(t, "Game", name)
}

func TestShortcutLookupReparsesOnlyChangedFiles(t *testing.T) {
	t.Parallel()

	mem := afero.NewMemMapFs()
	steamDir := filepath.Join(string(filepath.Separator), "steam")
	path := writeShortcutsFS(t, mem, steamDir, "111", []fixtures.TestShortcut{{AppID: 10, AppName: "Game"}})
	failPaths := make(map[string]error)
	lookup := NewShortcutLookup(failOpenFS{Fs: mem, failPaths: failPaths})

	name, _, found := lookup.Lookup(steamDir, 10)
	require.True(t, found)
	assert.Equal(t, "Game", name)

	// An unchanged file is answered from the cache without reading it.
	failPaths[filepath.Clean(path)] = errTestFSAccess
	name, _, found = lookup.Lookup(steamDir, 10)
	require.True(t, found)
	assert.Equal(t, "Game", name)

	delete(failPaths, filepath.Clean(path))
	writeShortcutsFS(t, mem, steamDir, "111", []fixtures.TestShortcut{{AppID: 10, AppName: "Renamed Game"}})
	name, _, found = lookup.Lookup(steamDir, 10)
	require.True(t, found)
	assert.Equal(t, "Renamed Game", name)

	require.NoError(t, mem.Remove(path))
	_, _, found = lookup.Lookup(steamDir, 10)
	assert.False(t, found)
}

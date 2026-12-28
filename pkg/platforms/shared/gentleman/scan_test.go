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

package gentleman

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func launcher(system, path string) LauncherInfo {
	return LauncherInfo{Name: path, Path: path, System: system, LauncherType: "standalone"}
}

func recordingFetch(items map[string][]GameEntry, calls *[]string) GamesFetcher {
	return func(system string) ([]GameEntry, error) {
		*calls = append(*calls, system)
		return items[system], nil
	}
}

func TestScanTwoLaunchersSameGame(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{
		"NES": {
			{Name: "Mario.nes", Type: "game", Launcher: "NES - Mesen.json", Path: "Mario.nes"},
			{Name: "Mario.nes", Type: "game", Launcher: "Nintendo/NES - RetroArch.json", Path: "Mario.nes"},
		},
	}, &calls)

	results, err := ScanResults("NES", []LauncherInfo{
		launcher("NES", "NES - Mesen.json"),
		launcher("NES", "Nintendo/NES - RetroArch.json"),
	}, fetch)
	require.NoError(t, err)
	require.Len(t, results, 2)

	seen := map[string]string{} // path -> launcher
	for _, r := range results {
		target, perr := ParseGamePath(r.Path)
		require.NoError(t, perr)
		seen[r.Path] = target.Launcher
	}
	assert.Equal(t, "NES - Mesen.json", seen["gentleman://NES%20-%20Mesen.json/Mario.nes"])
	assert.Equal(t, "Nintendo/NES - RetroArch.json",
		seen["gentleman://Nintendo%2FNES%20-%20RetroArch.json/Mario.nes"])
}

func TestScanIgnoresOtherSystem(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{}, &calls)

	_, err := ScanResults("NES", []LauncherInfo{
		launcher("NES", "NES.json"),
		launcher("SNES", "SNES.json"),
	}, fetch)
	require.NoError(t, err)
	assert.Equal(t, []string{"NES"}, calls)
}

func TestScanDedupesSystems(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{}, &calls)

	_, err := ScanResults("NES", []LauncherInfo{
		launcher("NES", "A.json"),
		launcher("nes", "B.json"),
	}, fetch)
	require.NoError(t, err)
	assert.Equal(t, []string{"NES"}, calls)
}

func TestScanSkipsInvalidItems(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{
		"NES": {
			{Name: "Orphan.nes", Type: "game", Launcher: "notlisted.json", Path: "Orphan.nes"},
			{Name: "Evil.nes", Type: "game", Launcher: "NES.json", Path: "../evil.nes"},
			{Name: "Empty", Type: "game", Launcher: "NES.json", Path: ""},
			{Name: "Folder", Type: "folder", Launcher: "NES.json", Path: "x"},
			{Name: "bad\x01", Type: "game", Launcher: "NES.json", Path: "x.nes"},
			{Name: "", Type: "game", Launcher: "NES.json", Path: "y.nes"},
		},
	}, &calls)

	results, err := ScanResults("NES", []LauncherInfo{launcher("NES", "NES.json")}, fetch)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestScanApplication(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{
		"Application": {
			{Name: "Notepad++ 8.6", Type: "application", Launcher: "Apps/Fake.json", Path: ""},
		},
	}, &calls)

	results, err := ScanResults("PC", []LauncherInfo{launcher("Application", "Apps/Fake.json")}, fetch)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "Notepad++ 8.6", results[0].Name)
	target, perr := ParseGamePath(results[0].Path)
	require.NoError(t, perr)
	assert.Equal(t, "Apps/Fake.json", target.Launcher)
	assert.Equal(t, []string{"Notepad++ 8.6"}, target.Segments)
	assert.Equal(t, []string{"Application"}, calls)
}

func TestScanDisplayNames(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{
		"NES": {
			{Name: "Donkey Kong (US, Set 1)", Type: "game", Launcher: "NES.json", Path: "dkong.zip"},
			{
				Name: "Super Mario Bros (USA).nes", Type: "game",
				Launcher: "NES.json", Path: "Super Mario Bros (USA).nes",
			},
		},
	}, &calls)

	results, err := ScanResults("NES", []LauncherInfo{launcher("NES", "NES.json")}, fetch)
	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, "Donkey Kong (US, Set 1)", results[0].Name)
	assert.Equal(t, "Super Mario Bros (USA)", results[1].Name)
}

func TestScanDedupesDuplicates(t *testing.T) {
	t.Parallel()

	var calls []string
	dup := GameEntry{Name: "Mario.nes", Type: "game", Launcher: "NES.json", Path: "Mario.nes"}
	fetch := recordingFetch(map[string][]GameEntry{
		"NES": {dup, dup},
	}, &calls)

	results, err := ScanResults("NES", []LauncherInfo{launcher("NES", "NES.json")}, fetch)
	require.NoError(t, err)
	assert.Len(t, results, 1)
}

func TestScanFetchError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("fetch failed")
	fetch := func(string) ([]GameEntry, error) { return nil, sentinel }

	_, err := ScanResults("NES", []LauncherInfo{launcher("NES", "NES.json")}, fetch)
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinel)
}

func TestScanNoLaunchers(t *testing.T) {
	t.Parallel()

	var calls []string
	fetch := recordingFetch(map[string][]GameEntry{}, &calls)

	results, err := ScanResults("NES", []LauncherInfo{launcher("SNES", "SNES.json")}, fetch)
	require.NoError(t, err)
	assert.Nil(t, results)
	assert.Empty(t, calls)
}

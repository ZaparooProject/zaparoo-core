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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

type shellOpenCall struct {
	target string
	dir    string
	show   int32
}

func shellOpenTestPlatform(t *testing.T) (*Platform, *config.Instance, *[]shellOpenCall) {
	t.Helper()
	cfg, err := helpers.NewTestConfig(helpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	var calls []shellOpenCall
	p := &Platform{shellOpen: func(target, dir string, show int32) error {
		calls = append(calls, shellOpenCall{target: target, dir: dir, show: show})
		return nil
	}}
	return p, cfg, &calls
}

func launcherByID(t *testing.T, p *Platform, cfg *config.Instance, id string) platforms.Launcher {
	t.Helper()
	launchers := p.Launchers(cfg)
	for i := range launchers {
		if launchers[i].ID == id {
			return launchers[i]
		}
	}
	require.Failf(t, "launcher not found", "%s", id)
	return platforms.Launcher{}
}

// A URL from a token used to reach "cmd /c start", where & | ^ < > are command
// syntax: "https://x/?a&calc" also ran calc. It must reach the shell verbatim.
func TestWebBrowserOpensURLVerbatim(t *testing.T) {
	t.Parallel()
	p, cfg, calls := shellOpenTestPlatform(t)
	url := "https://example.com/?a=1&b=2|calc^x<y>z"

	_, err := launcherByID(t, p, cfg, "WebBrowser").Launch(cfg, url, nil)

	require.NoError(t, err)
	require.Len(t, *calls, 1)
	assert.Equal(t, shellOpenCall{target: url, show: windows.SW_SHOWNORMAL}, (*calls)[0])
}

func TestGenericScriptOpensPathVerbatim(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path string
		show int32
	}{
		{path: `C:\Games\Tom & Jerry.bat`, show: windows.SW_HIDE},
		{path: `C:\Games\Run|Me.CMD`, show: windows.SW_HIDE},
		{path: `C:\Games\Tom & Jerry.lnk`, show: windows.SW_SHOWNORMAL},
		{path: `C:\Games\macro.ahk`, show: windows.SW_SHOWNORMAL},
		{path: `C:\Games\macro.a3x`, show: windows.SW_SHOWNORMAL},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			p, cfg, calls := shellOpenTestPlatform(t)

			_, err := launcherByID(t, p, cfg, "GenericScript").Launch(cfg, tt.path, nil)

			require.NoError(t, err)
			require.Len(t, *calls, 1)
			assert.Equal(t, shellOpenCall{target: tt.path, show: tt.show}, (*calls)[0])
		})
	}
}

func TestFlashpointRejectsUnsafeID(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"flashpoint://abc&calc",
		"flashpoint://abc%26calc",
		"flashpoint://run/abc%7Ccalc",
		"flashpoint://abc%5Ex",
		"flashpoint://abc%3Fq%3D1",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			p, cfg, calls := shellOpenTestPlatform(t)

			_, err := launcherByID(t, p, cfg, "Flashpoint").Launch(cfg, path, nil)

			require.ErrorIs(t, err, errFlashpointBadID)
			assert.Empty(t, *calls)
		})
	}
}

// The launcher is chosen before the running game is stopped, so a path whose
// ID Flashpoint must not be asked to run is refused while choosing it.
func TestFlashpointTestRejectsUnsafeIDBeforeSelection(t *testing.T) {
	t.Parallel()
	p, cfg, _ := shellOpenTestPlatform(t)
	test := launcherByID(t, p, cfg, "Flashpoint").Test
	require.NotNil(t, test)

	for _, path := range []string{
		"flashpoint://6f0c3a4e-8f1b-4c4f-9d47-2b1f5e7a9c10/Game",
		"flashpoint://789",
		"flashpoint://run/789",
	} {
		assert.True(t, test(cfg, path), path)
	}
	for _, path := range []string{
		"flashpoint://abc&calc",
		"flashpoint://abc%26calc",
		"flashpoint://run/abc%7Ccalc",
		"flashpoint://abc%5Ex",
		"flashpoint://",
	} {
		assert.False(t, test(cfg, path), path)
	}
}

func TestValidFlashpointID(t *testing.T) {
	t.Parallel()
	valid := []string{"6f0c3a4e-8f1b-4c4f-9d47-2b1f5e7a9c10", "789", "abc"}
	for _, id := range valid {
		assert.True(t, validFlashpointID(id), id)
	}
	invalid := []string{"", "abc&calc", "a b", "a/b", "a?b", `a"b`, "a%b", "a^b", "é"}
	for _, id := range invalid {
		assert.False(t, validFlashpointID(id), id)
	}
}

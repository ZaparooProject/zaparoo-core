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

package macapp

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBundlePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		exe    string
		bundle string
		ok     bool
	}{
		{
			exe:    "/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core",
			bundle: "/Applications/Zaparoo Core.app",
			ok:     true,
		},
		{
			exe:    "/Users/a/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core",
			bundle: "/Users/a/Applications/Zaparoo Core.app",
			ok:     true,
		},
		{
			exe:    "/Volumes/Zaparoo Core/Zaparoo Core.app/Contents/MacOS/Zaparoo Core",
			bundle: "/Volumes/Zaparoo Core/Zaparoo Core.app",
			ok:     true,
		},
		{exe: "/usr/local/bin/zaparoo"},
		{exe: "/Applications/Zaparoo Core.app/Contents/Resources/zaparoo"},
		{exe: "/Applications/Zaparoo Core/Contents/MacOS/Zaparoo Core"},
		{exe: "/.app/Contents/MacOS/zaparoo"},
		{exe: "MacOS/zaparoo"},
		{exe: ""},
	}
	for _, tt := range tests {
		t.Run(tt.exe, func(t *testing.T) {
			t.Parallel()
			bundle, ok := BundlePath(tt.exe)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, filepath.FromSlash(tt.bundle), bundle)
		})
	}
}

func TestIsInstalled(t *testing.T) {
	t.Parallel()

	const home = "/Users/a"
	assert.True(t, IsInstalled("/Applications/Zaparoo Core.app", home))
	assert.True(t, IsInstalled("/Users/a/Applications/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("/Applications/Utilities/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("/Volumes/Zaparoo Core/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("/Users/a/Downloads/Zaparoo Core.app", home))
	assert.False(t, IsInstalled(
		"/private/var/folders/xy/T/AppTranslocation/1234/d/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("/Applications/../Applications2/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("/Users/b/Applications/Zaparoo Core.app", home))
	assert.False(t, IsInstalled("Applications/Zaparoo Core.app", ""))
}

func TestUserArgs(t *testing.T) {
	t.Parallel()

	assert.Empty(t, UserArgs(nil))
	assert.Empty(t, UserArgs([]string{"-psn_0_12345"}))
	assert.Equal(t, []string{"-gui"}, UserArgs([]string{"-psn_0_1", "-gui"}))
	assert.Equal(t, []string{"-daemon", "x"}, UserArgs([]string{"-daemon", "x"}))
}

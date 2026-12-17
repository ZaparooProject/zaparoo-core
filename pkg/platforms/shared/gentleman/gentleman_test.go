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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidLauncherPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path     string
		expected bool
	}{
		{path: "NES.json", expected: true},
		{path: "Nintendo/NES - Mesen.json", expected: true},
		{path: "a/B.JSON", expected: true},

		{path: "", expected: false},
		{path: "../x.json", expected: false},
		{path: "a/../x.json", expected: false},
		{path: "/abs.json", expected: false},
		{path: "C:/x.json", expected: false},
		{path: "a\\b.json", expected: false},
		{path: "x.txt", expected: false},
		{path: "a//b.json", expected: false},
		{path: "bad\x01name.json", expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, ValidLauncherPath(tt.path))
		})
	}
}

func TestGamePathRoundTrip(t *testing.T) {
	t.Parallel()

	const launcher = "Nintendo/NES - Mesen.json"

	cases := []struct {
		name     string
		segments []string
	}{
		{name: "nested game", segments: []string{"Mario", "Super Mario Bros (USA).nes"}},
		{name: "percent hash query and spaces", segments: []string{"A 100% #2 ?x", "Rom 4 ??.nes"}},
		{name: "unicode", segments: []string{"Roms", "Grim Fängarna 1997.nes"}},
		{name: "application", segments: []string{"Fake App"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			path, err := GamePath(launcher, c.segments)
			require.NoError(t, err)

			target, err := ParseGamePath(path)
			require.NoError(t, err)
			assert.Equal(t, launcher, target.Launcher)
			assert.Equal(t, strings.Join(c.segments, "/"), target.Game)
			assert.Equal(t, c.segments, target.Segments)
		})
	}
}

func TestParseGamePathRejects(t *testing.T) {
	t.Parallel()

	valid, err := GamePath("Nintendo/NES - Mesen.json", []string{"Mario", "Rom (USA).nes"})
	require.NoError(t, err)

	// Non-canonical escape: a lowercase hex digit where the canonical form
	// uses uppercase.
	nonCanonical := strings.Replace(valid, "%2F", "%2f", 1)

	tests := []string{
		"playnite://1234/Game",
		nonCanonical,
		strings.TrimPrefix(valid, "gentleman://") + "?x=1",
		"gentleman://..%2Fx.json",
		"gentleman://NES.json",
	}

	for _, p := range tests {
		t.Run(p, func(t *testing.T) {
			t.Parallel()
			_, err := ParseGamePath(p)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidPath)
			assert.NotContains(t, err.Error(), "%!", "the message must not wrap a nil error")
		})
	}
}

func TestMapSystem(t *testing.T) {
	t.Parallel()

	tests := []struct {
		system string
		wantID string
		wantOK bool
	}{
		{system: "NES", wantID: "NES", wantOK: true},
		{system: "nes", wantID: "NES", wantOK: true},
		{system: "Application", wantID: "PC", wantOK: true},
		{system: "application", wantID: "PC", wantOK: true},
		{system: "Super Nintendo Entertainment System", wantID: "SNES", wantOK: true},
		{system: "", wantOK: false},
		{system: "Custom thing", wantOK: false},
		{system: strings.Repeat("a", 200), wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.system, func(t *testing.T) {
			t.Parallel()
			id, ok := MapSystem(tt.system)
			assert.Equal(t, tt.wantOK, ok)
			if tt.wantOK {
				assert.Equal(t, tt.wantID, id)
			}
		})
	}
}

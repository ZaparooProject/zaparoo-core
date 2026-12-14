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
)

func FuzzParseGamePath(f *testing.F) {
	launcher := "Nintendo/NES - Mesen.json"
	seeds := []struct {
		segments []string
	}{
		{segments: []string{"Mario", "Super Mario Bros (USA).nes"}},
		{segments: []string{"A 100% #2 ?x", "Rom 4 ??.nes"}},
		{segments: []string{"Roms", "Grim Fängarna 1997.nes"}},
		{segments: []string{"Fake App"}},
	}
	for _, s := range seeds {
		if path, err := GamePath(launcher, s.segments); err == nil {
			f.Add(path)
		}
	}
	f.Add("playnite://1234/Game")
	f.Add("gentleman://NES.json")

	f.Fuzz(func(t *testing.T, s string) {
		target, err := ParseGamePath(s)
		if err != nil {
			return
		}
		if !ValidLauncherPath(target.Launcher) {
			t.Fatalf("parsed a launcher path that is not valid: %q", target.Launcher)
		}
		produced, err := GamePath(target.Launcher, target.Segments)
		if err != nil {
			t.Fatalf("GamePath rejected the parsed target of %q: %v", s, err)
		}
		// The round trip must be byte-identical except for the scheme's case,
		// which the canonical form normalizes to lowercase.
		expected := s
		if idx := strings.Index(s, "://"); idx >= 0 {
			expected = strings.ToLower(s[:idx]) + s[idx:]
		}
		if produced != expected {
			t.Fatalf("round trip of %q produced %q, want %q", s, produced, expected)
		}
	})
}

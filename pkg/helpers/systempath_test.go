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

package helpers

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

type cutSystemPathCase struct {
	name       string
	input      string
	wantSystem string
	wantRest   string
	wantOK     bool
}

func TestCutSystemPath(t *testing.T) {
	t.Parallel()

	onWindows := runtime.GOOS == "windows"
	tests := []cutSystemPathCase{
		{name: "system and path", input: "SNES/game.sfc", wantSystem: "SNES", wantRest: "game.sfc", wantOK: true},
		{
			name: "splits at first slash", input: "PS1/WCW/nWo Thunder", wantSystem: "PS1",
			wantRest: "WCW/nWo Thunder", wantOK: true,
		},
		{name: "no separator", input: "SNES", wantOK: false},
		{name: "empty rest", input: "SNES/", wantSystem: "SNES", wantRest: "", wantOK: true},
		{name: "empty system", input: "/game.sfc", wantSystem: "", wantRest: "game.sfc", wantOK: true},
		{
			name: "slash before backslash", input: `SNES/roms\game.sfc`, wantSystem: "SNES",
			wantRest: `roms\game.sfc`, wantOK: true,
		},
	}
	if onWindows {
		tests = append(tests,
			cutSystemPathCase{
				name: "backslash splits on windows", input: `SNES\roms/game.sfc`, wantSystem: "SNES",
				wantRest: "roms/game.sfc", wantOK: true,
			},
		)
	} else {
		tests = append(tests,
			cutSystemPathCase{name: "backslash is a filename character", input: `SNES\game.sfc`, wantOK: false},
			cutSystemPathCase{
				name: "backslash before slash stays in system", input: `SNES\roms/game.sfc`,
				wantSystem: `SNES\roms`, wantRest: "game.sfc", wantOK: true,
			},
		)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			system, rest, ok := CutSystemPath(tt.input)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantSystem, system)
			assert.Equal(t, tt.wantRest, rest)
		})
	}
}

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

package playlists

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseReadersSource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		arg  string
		want []string
		ok   bool
	}{
		{name: "not a readers source", arg: "deck://abc"},
		{name: "too short", arg: "read"},
		{name: "no readers", arg: "readers://", want: []string{}, ok: true},
		{name: "listed order", arg: "readers://slot2,slot1", want: []string{"slot2", "slot1"}, ok: true},
		{name: "scheme case", arg: "Readers://slot1", want: []string{"slot1"}, ok: true},
		{
			name: "blanks and repeats dropped",
			arg:  "readers:// slot1 ,,slot2,SLOT1",
			want: []string{"slot1", "slot2"},
			ok:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ParseReadersSource(tt.arg)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReaderItems(t *testing.T) {
	t.Parallel()

	cards := map[string]string{
		"a": " **launch:/games/one.zip ",
		"b": "",
		"d": "**launch:/games/two.zip",
		"e": "**launch:/games/one.zip",
	}
	items := ReaderItems([]string{"a", "b", "c", "d", "e"}, func(ref string) (string, bool) {
		text, ok := cards[ref]
		return text, ok
	})
	assert.Equal(t, []PlaylistItem{
		{ZapScript: "**launch:/games/one.zip"},
		{ZapScript: "**launch:/games/two.zip"},
	}, items)

	assert.Empty(t, ReaderItems([]string{"x"}, func(string) (string, bool) { return "", false }))
}

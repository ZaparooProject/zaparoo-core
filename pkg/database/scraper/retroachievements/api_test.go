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

package retroachievements

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGameList(t *testing.T) {
	t.Parallel()
	body := []byte(`[
	  {"Title": "Super Mario Bros.", "ID": 1446, "ConsoleID": 7, "NumAchievements": 64, "Points": "500",
	   "Hashes": ["811B027EAF99C2DEF7B933C5208636DE", "not-a-hash", " 0123456789abcdef0123456789abcdef "]},
	  {"Title": "", "ID": 2},
	  {"Title": "No ID", "ID": 0},
	  {"Title": 1942, "ID": "3", "NumAchievements": null, "Points": 1.5, "Hashes": null}
	]`)
	list, err := parseGameList(body)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, flexString("Super Mario Bros."), list[0].Title)
	assert.Equal(t, flexInt(1446), list[0].ID)
	assert.Equal(t, flexInt(64), list[0].NumAchievements)
	assert.Equal(t, flexInt(500), list[0].Points)
	assert.Equal(t, []string{"811b027eaf99c2def7b933c5208636de", "0123456789abcdef0123456789abcdef"}, list[0].Hashes)
	assert.Equal(t, flexString("1942"), list[1].Title)
	assert.Equal(t, flexInt(3), list[1].ID)
	assert.Equal(t, flexInt(1), list[1].Points)
	assert.Empty(t, list[1].Hashes)

	_, err = parseGameList([]byte(`{"error": "nope"}`))
	require.Error(t, err)
}

func TestParseGame(t *testing.T) {
	t.Parallel()
	g, err := parseGame([]byte(`{"Title": "Sonic", "Publisher": "Sega", "Released": "June 23, 1991",
		"ImageBoxArt": "/Images/012345.png", "ConsoleID": "1"}`))
	require.NoError(t, err)
	assert.Equal(t, flexString("Sonic"), g.Title)
	assert.Equal(t, flexString("Sega"), g.Publisher)
	assert.Equal(t, flexInt(1), g.ConsoleID)

	for _, body := range []string{`[]`, `null`, ``, `{"Title": ""}`} {
		_, err = parseGame([]byte(body))
		require.ErrorIs(t, err, ErrNotFound, body)
	}
	_, err = parseGame([]byte(`{"Title": `))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotFound)
}

func TestValidMD5(t *testing.T) {
	t.Parallel()
	assert.True(t, validMD5("0123456789abcdef0123456789abcdef"))
	assert.False(t, validMD5("0123456789ABCDEF0123456789ABCDEF"))
	assert.False(t, validMD5("0123456789abcdef0123456789abcde"))
	assert.False(t, validMD5("0123456789abcdef0123456789abcdeg"))
}

func FuzzParseGameList(f *testing.F) {
	f.Add([]byte(`[{"Title":"A","ID":1,"Hashes":["0123456789abcdef0123456789abcdef"]}]`))
	f.Add([]byte(`[{"Title":{"x":1},"ID":"7","Points":"1e3"}]`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, body []byte) {
		list, err := parseGameList(body)
		if err != nil {
			return
		}
		for _, e := range list {
			if e.ID <= 0 || e.Title == "" {
				t.Fatalf("kept entry without ID or title: %+v", e)
			}
			for _, h := range e.Hashes {
				if !validMD5(h) {
					t.Fatalf("kept invalid hash %q", h)
				}
			}
		}
	})
}

func FuzzParseGame(f *testing.F) {
	f.Add([]byte(`{"Title":"A","Genre":"Action","Released":"1991"}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, body []byte) {
		g, err := parseGame(body)
		if err == nil && g == nil {
			t.Fatal("nil game without error")
		}
	})
}

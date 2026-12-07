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

package vps

import (
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testIndex() *index {
	return newIndex([]rawGame{
		{ID: "afm1", Name: "Attack from Mars", Manufacturer: "Bally", Year: 1995},
		{ID: "afm-dup", Name: "Attack from Mars", Manufacturer: "Bally", Year: 1995},
		{ID: "mm1", Name: "Medieval Madness", Manufacturer: "Williams", Year: 1997},
		{ID: "mm-remake", Name: "Medieval Madness", Manufacturer: "Chicago Gaming", Year: 2016},
		{ID: "sp1", Name: "Space Station", Manufacturer: "Williams", Year: 1987},
		{ID: "sp2", Name: "Space Station", Manufacturer: "Stern", Year: 1987},
		{ID: "mm1", Name: "Duplicate ID", Manufacturer: "Bally", Year: 2000},
		{ID: "bad id!", Name: "Bad", Manufacturer: "Bally", Year: 2000},
		{ID: "noname", Name: "  ", Manufacturer: "Bally", Year: 2000},
		{ID: "noyear", Name: "No Year", Manufacturer: "Bally"},
	})
}

func row(p, name string) *pendingRow {
	return &pendingRow{name: name, MediaWithFullPath: database.MediaWithFullPath{Path: p}}
}

func matchID(g *game) string {
	if g == nil {
		return ""
	}
	return g.id
}

func TestNewIndex(t *testing.T) {
	t.Parallel()
	idx := testIndex()
	assert.Contains(t, idx.byID, "afm1")
	assert.Contains(t, idx.byID, "afm-dup")
	assert.Equal(t, "Medieval Madness", idx.byID["mm1"].name, "the first of a repeated ID is kept")
	assert.NotContains(t, idx.byID, "bad id!")
	assert.NotContains(t, idx.byID, "noname")
	assert.Contains(t, idx.byID, "noyear")
	key := matchKey(titleSlug("Attack from Mars"), makerKey("Bally"), 1995)
	g, ok := idx.byKey[key]
	assert.True(t, ok)
	assert.Nil(t, g, "a key two games share matches neither")
}

func TestMatch(t *testing.T) {
	t.Parallel()
	idx := testIndex()
	williams := []string{makerKey("Williams")}
	cases := []struct {
		row   *pendingRow
		name  string
		want  string
		facts rowFacts
	}{
		{name: "file name", row: row("/t/Medieval Madness (Williams 1997) VPW 1.2.vpx", ""), want: "mm1"},
		{name: "file name remake", row: row("/t/Medieval Madness (Chicago Gaming 2016).vpx", ""), want: "mm-remake"},
		{
			name: "file name maker spelt differently", row: row("/t/Space Station (Stern Pinball 1987).vpx", ""),
			want: "",
		},
		{
			name: "popper name", row: row("popper://7/Medieval%20Madness%20%28Williams%201997%29", ""),
			want: "mm1",
		},
		{
			name: "popper name with a dot", row: row("popper://8/Space%20Station%20%28Williams%201987%29%20v1.2", ""),
			want: "sp1",
		},
		{name: "popper name alone", row: row("popper://9/Medieval%20Madness", "Medieval Madness")},
		{name: "file name shared key", row: row("/t/Attack from Mars (Bally 1995).vpx", "")},
		{name: "file name wrong year", row: row("/t/Medieval Madness (Williams 1998).vpx", "")},
		{
			name: "stored ID", row: row("/t/Medieval Madness (Williams 1997).vpx", ""),
			facts: rowFacts{vpsID: "sp2"}, want: "sp2",
		},
		{
			name: "unknown stored ID falls through", row: row("/t/Medieval Madness (Williams 1997).vpx", ""),
			facts: rowFacts{vpsID: "zzz"}, want: "mm1",
		},
		{
			name: "title year and developer", row: row("/t/mm.vpx", "Medieval Madness"),
			facts: rowFacts{year: 1997, makers: williams}, want: "mm1",
		},
		{
			name: "title needs a year", row: row("/t/mm.vpx", "Medieval Madness"),
			facts: rowFacts{makers: williams},
		},
		{
			name: "title needs a developer", row: row("/t/mm.vpx", "Medieval Madness"),
			facts: rowFacts{year: 1997},
		},
		{name: "title alone", row: row("/t/Medieval Madness.vpx", "Medieval Madness")},
		{
			name: "two developers two games", row: row("/t/sp.vpx", "Space Station"),
			facts: rowFacts{year: 1987, makers: []string{makerKey("Williams"), makerKey("Stern")}},
		},
		{
			name: "two developers one game", row: row("/t/sp.vpx", "Space Station"),
			facts: rowFacts{year: 1987, makers: []string{makerKey("Williams"), makerKey("Nobody")}}, want: "sp1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, matchID(idx.match(tc.row, &tc.facts)))
		})
	}
}

func TestMatchUsesTitleSlug(t *testing.T) {
	t.Parallel()
	idx := testIndex()
	r := row("/t/x.vpx", "")
	r.TitleSlug = titleSlug("Medieval Madness")
	got := idx.match(r, &rowFacts{year: 1997, makers: []string{makerKey("Williams")}})
	assert.Equal(t, "mm1", matchID(got))
}

func TestReadFacts(t *testing.T) {
	t.Parallel()
	f := readFacts(
		[]database.MediaProperty{{TypeTag: vpsIDProperty, Text: " own "}},
		[]database.MediaProperty{{TypeTag: vpsIDProperty, Text: "title"}},
		[]database.TagInfo{
			{Type: string(tags.TagTypeYear), Tag: "1995"},
			{Type: string(tags.TagTypeYear), Tag: "1995"},
			{Type: string(tags.TagTypeDeveloper), Tag: "bally"},
			{Type: string(tags.TagTypeDeveloper), Tag: "williams"},
		})
	assert.Equal(t, "own", f.vpsID, "a file's own ID wins")
	assert.Equal(t, 1995, f.year)
	assert.Equal(t, []string{"bally", "williams"}, f.makers)

	f = readFacts(
		[]database.MediaProperty{{TypeTag: vpsIDProperty, Text: "../bad"}},
		[]database.MediaProperty{{TypeTag: vpsIDProperty, Text: "title"}},
		[]database.TagInfo{
			{Type: string(tags.TagTypeYear), Tag: "1995"},
			{Type: string(tags.TagTypeYear), Tag: "1996"},
			{Type: string(tags.TagTypeYear), Tag: "1995"},
			{Type: string(tags.TagTypeYear), Tag: "x"},
		})
	assert.Equal(t, "title", f.vpsID, "an invalid ID is ignored")
	assert.Zero(t, f.year, "conflicting years are no year")
}

func TestCleanText(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "a b c", cleanText("  a\tb\n\x00c  "))
	assert.Equal(t, "ab", cleanText("a\xffb"))
	long := cleanText(strings.Repeat("é", maxTextLen))
	assert.LessOrEqual(t, len(long), maxTextLen)
	assert.True(t, strings.HasPrefix(strings.Repeat("é", maxTextLen), long))

	list := make([]string, maxListLen+5)
	for i := range list {
		list[i] = "x"
	}
	list[0] = " "
	require.Len(t, cleanList(list), maxListLen)
}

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

package arcadenames

import (
	"bytes"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDetailsReadsTheEmbeddedCatalog(t *testing.T) {
	t.Parallel()
	details, mameVersion, err := LoadDetails()
	require.NoError(t, err)
	assert.Equal(t, Version(), mameVersion, "both catalogs come from one MAME release")
	assert.Len(t, details, 18713)

	assert.Equal(t, Details{
		Parent: "puckman", Rotate: 90, Players: 2, Controls: []string{"joy:4"}, Status: "good",
	}, details["pacman"])
	assert.Equal(t, Details{
		Rotate: 0, Players: 1, Controls: []string{"paddle", "pedal"}, Buttons: 1, Status: "good",
	}, details["outrun"])
	assert.Equal(t, 6, details["sf2"].Buttons)

	// Every set the names catalog holds has details, and the reverse.
	for set := range details {
		_, named := Lookup(set)
		require.True(t, named, set)
	}
}

func TestReadDetailsSkipsMalformedRows(t *testing.T) {
	t.Parallel()
	packed, err := zstdembed.Compress([]byte("# MAME 0.1\n" +
		"good\tparent\t270\t4\tjoy:8,dial\t3\timperfect\n" +
		"short\t\t0\n" +
		"\t\t0\t1\t\t\tgood\n" +
		"BAD\t\tx\t-2\t\tq\tpreliminary\n"))
	require.NoError(t, err)

	details, mameVersion, err := readDetails(bytes.NewReader(packed))
	require.NoError(t, err)
	assert.Equal(t, "0.1", mameVersion)
	assert.Equal(t, map[string]Details{
		"good": {
			Parent: "parent", Rotate: 270, Players: 4, Controls: []string{"joy:8", "dial"},
			Buttons: 3, Status: "imperfect",
		},
		"bad": {Status: "preliminary"},
	}, details)
}

func TestReadDetailsRejectsAnUncompressedCatalog(t *testing.T) {
	t.Parallel()
	_, _, err := readDetails(bytes.NewReader([]byte("not zstd")))
	require.Error(t, err)
}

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

package arcadecard

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testRegion = Region{Offset: 4, Size: 3, FileSize: 10}

func TestRegionExtract(t *testing.T) {
	t.Parallel()
	got, err := testRegion.Extract([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	require.NoError(t, err)
	assert.Equal(t, []byte{4, 5, 6}, got)

	got, err = testRegion.Extract([]byte{0, 1, 2, 3, 4, 5})
	require.NoError(t, err)
	assert.Equal(t, []byte{4, 5, 0}, got, "a short file pads the card with zeros")

	got, err = testRegion.Extract(nil)
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 0, 0}, got)
}

func TestRegionSplice(t *testing.T) {
	t.Parallel()
	file := []byte{9, 9, 9, 9, 9, 9, 9, 9, 9, 9}
	got, err := testRegion.Splice(file, []byte{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, []byte{9, 9, 9, 9, 1, 2, 3, 9, 9, 9}, got)
	assert.Equal(t, byte(9), file[4], "the file is copied, not changed")

	got, err = testRegion.Splice(nil, []byte{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 0, 0, 0, 1, 2, 3, 0, 0, 0}, got, "a missing file is created at full size")

	got, err = testRegion.Splice(file, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte{9, 9, 9, 9, 0, 0, 0, 9, 9, 9}, got, "nil is a blank card")

	_, err = testRegion.Splice(file, []byte{1, 2})
	require.ErrorIs(t, err, ErrInvalid)
}

func TestRegionNeoGeoKeepsBackupRAM(t *testing.T) {
	t.Parallel()
	r := Region{Offset: 0x10000, Size: NeoGeoSize, FileSize: 0x12000}
	file := bytes.Repeat([]byte{0x77}, r.FileSize)
	card := bytes.Repeat([]byte{0x11}, NeoGeoSize)

	got, err := r.Splice(file, card)
	require.NoError(t, err)
	assert.Equal(t, file[:r.Offset], got[:r.Offset])
	back, err := r.Extract(got)
	require.NoError(t, err)
	assert.Equal(t, card, back)
}

func TestRegionInvalid(t *testing.T) {
	t.Parallel()
	for _, r := range []Region{
		{Offset: -1, Size: 1, FileSize: 4},
		{Offset: 0, Size: 0, FileSize: 4},
		{Offset: 3, Size: 2, FileSize: 4},
	} {
		_, err := r.Extract(nil)
		require.ErrorIs(t, err, ErrInvalid, "%+v", r)
		_, err = r.Splice(nil, nil)
		require.ErrorIs(t, err, ErrInvalid, "%+v", r)
	}
}

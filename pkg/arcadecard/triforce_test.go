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
	"encoding/binary"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fstEntry struct {
	name   string
	offset uint32
	size   uint32
	next   uint32
	dir    bool
}

// triforceImage builds a GameCube-format disc image with the given root
// entries and boot.id contents at 0x8000.
func triforceImage(entries []fstEntry, bootID []byte) []byte {
	const fstOff = 0x1000
	var names bytes.Buffer
	fst := make([]byte, gcFSTEntry*(len(entries)+1))
	fst[0] = 1
	binary.BigEndian.PutUint32(fst[8:12], uint32(len(entries)+1)) //nolint:gosec // a handful of entries
	for i, e := range entries {
		rec := fst[(i+1)*gcFSTEntry : (i+2)*gcFSTEntry]
		binary.BigEndian.PutUint32(rec[0:4], uint32(names.Len())) //nolint:gosec // a few short names
		if e.dir {
			rec[0] = 1
			binary.BigEndian.PutUint32(rec[8:12], e.next)
		} else {
			binary.BigEndian.PutUint32(rec[4:8], e.offset)
			binary.BigEndian.PutUint32(rec[8:12], e.size)
		}
		names.WriteString(e.name)
		names.WriteByte(0)
	}
	fst = slices.Concat(fst, names.Bytes())

	img := make([]byte, 0x9000)
	binary.BigEndian.PutUint32(img[gcFSTOffset:], fstOff)
	binary.BigEndian.PutUint32(img[gcFSTOffset+4:], uint32(len(fst))) //nolint:gosec // a small table
	copy(img[fstOff:], fst)
	copy(img[0x8000:], bootID)
	return img
}

func bootID(gameID string, region, maker byte) []byte {
	b := make([]byte, 0x80)
	copy(b, bootIDMagic)
	copy(b[0x30:], gameID)
	b[0x38] = region
	b[0x60] = maker
	return b
}

func standardEntries() []fstEntry {
	return []fstEntry{
		// A boot.id inside a directory is not the disc's.
		{name: "sub", dir: true, next: 3},
		{name: "boot.id", offset: 0x8800, size: 0x80},
		{name: "BOOT.ID", offset: 0x8000, size: 0x80},
	}
}

func TestReadTriforceGame(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		gameID string
		want   TriforceGame
		region byte
		maker  byte
	}{
		{
			name: "F-Zero AX", gameID: "GGGG", region: 0x02, maker: 'S',
			want: TriforceGame{Code: "gg", GameID: "GGGJ6E"},
		},
		{
			name: "Mario Kart GP 2", gameID: "SBNJ", region: 0x08, maker: 'N',
			want: TriforceGame{Code: "nj", GameID: "GNJW82"},
		},
		{
			name: "Virtua Striker 4", gameID: "SBHJ", region: 0x0E, maker: 'H',
			want: TriforceGame{Code: "hj", GameID: "GHJE6E"},
		},
		{
			name: "Europe", gameID: "SBLK", region: 0x0C, maker: 'S',
			want: TriforceGame{Code: "lk", GameID: "GLKP6E"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			img := triforceImage(standardEntries(), bootID(tt.gameID, tt.region, tt.maker))
			got, err := ReadTriforceGame(bytes.NewReader(img))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			f, ok := Lookup("Triforce", got.Code)
			require.True(t, ok)
			assert.NotEmpty(t, f.ID)
		})
	}
}

func TestReadTriforceGameRejects(t *testing.T) {
	t.Parallel()
	good := bootID("SBGG", 0x02, 'S')
	noMagic := bytes.Clone(good)
	copy(noMagic, "XXXX")
	badCode := bootID("SB!?", 0x02, 'S')
	badMaker := bootID("SBGG", 0x02, 'Z')
	tests := []struct {
		name string
		img  []byte
	}{
		{name: "too short", img: make([]byte, 0x100)},
		{name: "no file table", img: make([]byte, 0x9000)},
		{name: "no boot.id", img: triforceImage([]fstEntry{{name: "other", offset: 0x8000, size: 0x80}}, good)},
		{name: "boot.id only in a folder", img: triforceImage(standardEntries()[:2], good)},
		{name: "small boot.id", img: triforceImage([]fstEntry{{name: "boot.id", offset: 0x8000, size: 0x10}}, good)},
		{
			name: "boot.id past the end",
			img:  triforceImage([]fstEntry{{name: "boot.id", offset: 0x10000, size: 0x80}}, good),
		},
		{name: "no BTID", img: triforceImage(standardEntries(), noMagic)},
		{name: "bad code", img: triforceImage(standardEntries(), badCode)},
		{name: "unknown maker", img: triforceImage(standardEntries(), badMaker)},
		{name: "looping folder", img: triforceImage([]fstEntry{{name: "d", dir: true, next: 1}}, good)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := ReadTriforceGame(bytes.NewReader(tt.img))
			require.ErrorIs(t, err, ErrNotTriforce)
		})
	}
}

func FuzzReadTriforceGame(f *testing.F) {
	f.Add(triforceImage(standardEntries(), bootID("SBGG", 0x02, 'S')))
	f.Add(triforceImage([]fstEntry{{name: "d", dir: true, next: 9}}, nil))
	f.Fuzz(func(t *testing.T, img []byte) {
		got, err := ReadTriforceGame(bytes.NewReader(img))
		if err != nil {
			return
		}
		if len(got.Code) != 2 || len(got.GameID) != 6 {
			t.Fatalf("bad game %+v", got)
		}
	})
}

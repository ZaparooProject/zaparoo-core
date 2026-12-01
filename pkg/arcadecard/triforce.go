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
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	gcFSTOffset   = 0x424
	gcFSTEntry    = 12
	maxFSTSize    = 4 << 20
	bootIDName    = "boot.id"
	bootIDMinSize = 0x61
	bootIDMagic   = "BTID"
)

// ErrNotTriforce is returned for a disc image that is not a raw Triforce
// image Core can read.
var ErrNotTriforce = errors.New("not a raw Triforce disc image")

// TriforceGame is what Core needs of a Triforce disc: the two-letter code
// of its game, and the Dolphin game IDs it may run as.
type TriforceGame struct {
	// Code is the game's two-letter code, lower case.
	Code string
	// GameID is the game ID Dolphin gives the disc.
	GameID string
}

// ReadTriforceGame reads the boot.id file of a raw GameCube-format Triforce
// disc image and returns its game, as Dolphin names it.
func ReadTriforceGame(r io.ReaderAt) (TriforceGame, error) {
	var hdr [12]byte
	if _, err := r.ReadAt(hdr[:], gcFSTOffset); err != nil {
		return TriforceGame{}, fmt.Errorf("%w: %w", ErrNotTriforce, err)
	}
	fstOff := int64(binary.BigEndian.Uint32(hdr[0:4]))
	fstSize := int64(binary.BigEndian.Uint32(hdr[4:8]))
	if fstSize < gcFSTEntry || fstSize > maxFSTSize {
		return TriforceGame{}, fmt.Errorf("%w: file table size %d", ErrNotTriforce, fstSize)
	}
	fst := make([]byte, fstSize)
	if _, err := r.ReadAt(fst, fstOff); err != nil {
		return TriforceGame{}, fmt.Errorf("%w: %w", ErrNotTriforce, err)
	}
	off, size, err := findRootFile(fst, bootIDName)
	if err != nil {
		return TriforceGame{}, err
	}
	if size < bootIDMinSize {
		return TriforceGame{}, fmt.Errorf("%w: boot.id is %d bytes", ErrNotTriforce, size)
	}
	boot := make([]byte, bootIDMinSize)
	if _, err := r.ReadAt(boot, off); err != nil {
		return TriforceGame{}, fmt.Errorf("%w: %w", ErrNotTriforce, err)
	}
	return parseBootID(boot)
}

// findRootFile returns where a file in the root of a GameCube file table
// starts and how long it is.
func findRootFile(fst []byte, name string) (offset, size int64, err error) {
	count := int(binary.BigEndian.Uint32(fst[8:12]))
	if count < 1 || count*gcFSTEntry > len(fst) {
		return 0, 0, fmt.Errorf("%w: file table has %d entries", ErrNotTriforce, count)
	}
	names := fst[count*gcFSTEntry:]
	for i := 1; i < count; {
		e := fst[i*gcFSTEntry : (i+1)*gcFSTEntry]
		isDir := e[0] != 0
		nameOff := int(binary.BigEndian.Uint32(e[0:4]) & 0x00FFFFFF)
		if isDir {
			// A directory's last field is the index after its contents.
			next := int(binary.BigEndian.Uint32(e[8:12]))
			if next <= i {
				return 0, 0, fmt.Errorf("%w: bad directory entry", ErrNotTriforce)
			}
			i = next
			continue
		}
		if entryName(names, nameOff) == name {
			return int64(binary.BigEndian.Uint32(e[4:8])), int64(binary.BigEndian.Uint32(e[8:12])), nil
		}
		i++
	}
	return 0, 0, fmt.Errorf("%w: no boot.id", ErrNotTriforce)
}

func entryName(names []byte, off int) string {
	if off < 0 || off >= len(names) {
		return ""
	}
	end := off
	for end < len(names) && names[end] != 0 {
		end++
	}
	return strings.ToLower(string(names[off:end]))
}

// parseBootID builds Dolphin's game ID from a boot.id header: "G", the
// third and fourth letters of the header's game ID, a region letter and a
// maker code.
func parseBootID(b []byte) (TriforceGame, error) {
	if string(b[0:4]) != bootIDMagic {
		return TriforceGame{}, fmt.Errorf("%w: boot.id has no BTID mark", ErrNotTriforce)
	}
	code := string(b[0x32:0x34])
	for _, c := range code {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return TriforceGame{}, fmt.Errorf("%w: game code %q", ErrNotTriforce, code)
		}
	}
	region := byte('J')
	switch b[0x38] {
	case 0x08:
		region = 'W'
	case 0x0E:
		region = 'E'
	case 0x0C:
		region = 'P'
	}
	var maker string
	switch b[0x60] {
	case 'S', 'H':
		maker = "6E"
	case 'N':
		maker = "82"
	default:
		return TriforceGame{}, fmt.Errorf("%w: unknown maker", ErrNotTriforce)
	}
	return TriforceGame{
		Code:   strings.ToLower(code),
		GameID: "G" + code + string(region) + maker,
	}, nil
}

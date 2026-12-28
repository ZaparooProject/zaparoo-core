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

package toys

import (
	"crypto/aes"
	"crypto/sha1" //nolint:gosec // the figures' published key derivation uses SHA-1
	"strconv"
	"strings"
)

// InfinityBlock is the block holding a Disney Infinity figure's encrypted
// figure number.
const InfinityBlock = 1

// infinityUIDLen is the length of the UID the figure's keys derive from.
const infinityUIDLen = 7

// infinityHashSuffix is "(c) Disney 2013". The sector key hashes it after the
// UID; the AES key hashes it before.
var infinityHashSuffix = []byte{
	0x28, 0x63, 0x29, 0x20, 0x44, 0x69, 0x73, 0x6E,
	0x65, 0x79, 0x20, 0x32, 0x30, 0x31, 0x33,
}

// infinitySectorPrefix starts the hashed input for the sector key.
var infinitySectorPrefix = []byte{
	0x0A, 0x14, 0xFD, 0x05, 0x07, 0xFF, 0x4B, 0xCD,
	0x02, 0x6B, 0xA8, 0x3F, 0x0A, 0x3B, 0x89, 0xA9,
}

// infinityDataPrefix starts the hashed input for the AES key that encrypts
// the figure's data blocks.
var infinityDataPrefix = []byte{
	0xAF, 0x62, 0xD2, 0xEC, 0x04, 0x91, 0x96, 0x8C,
	0xC5, 0x2A, 0x1A, 0x71, 0x65, 0xF8, 0x65, 0xFE,
}

// infinitySectorHash hashes the prefix, the UID, then the suffix, as
// Proxmark3 derives the sector key.
func infinitySectorHash(uid []byte) [sha1.Size]byte {
	input := make([]byte, 0, len(infinitySectorPrefix)+len(uid)+len(infinityHashSuffix))
	input = append(input, infinitySectorPrefix...)
	input = append(input, uid...)
	input = append(input, infinityHashSuffix...)
	return sha1.Sum(input) //nolint:gosec // see import
}

// infinityDataHash hashes the prefix, the suffix, then the UID, as Dolphin
// derives the AES key for the data blocks.
func infinityDataHash(uid []byte) [sha1.Size]byte {
	input := make([]byte, 0, len(infinityDataPrefix)+len(infinityHashSuffix)+len(uid))
	input = append(input, infinityDataPrefix...)
	input = append(input, infinityHashSuffix...)
	input = append(input, uid...)
	return sha1.Sum(input) //nolint:gosec // see import
}

// InfinityKey returns the key, A and B alike, for every sector of a Disney
// Infinity figure with the given 7-byte UID. ok is false for any other UID
// length.
func InfinityKey(uid []byte) (key [6]byte, ok bool) {
	if len(uid) != infinityUIDLen {
		return key, false
	}
	h := infinitySectorHash(uid)
	return [6]byte{h[3], h[2], h[1], h[0], h[7], h[6]}, true
}

// DecodeInfinity describes a Disney Infinity figure from its 7-byte UID and
// block 1 of its tag, which holds the figure number encrypted with an AES
// key derived from the UID. It returns nil when the inputs are too short.
func DecodeInfinity(uid, block []byte) map[string]any {
	if len(uid) != infinityUIDLen || len(block) < aes.BlockSize {
		return nil
	}
	h := infinityDataHash(uid)
	// The key is the hash's first 16 bytes with each 4-byte word reversed.
	var key [aes.BlockSize]byte
	for i := range key {
		key[i] = h[i/4*4+3-i%4]
	}
	cipher, err := aes.NewCipher(key[:])
	if err != nil {
		return nil
	}
	plain := make([]byte, aes.BlockSize)
	cipher.Decrypt(plain, block[:aes.BlockSize])

	number := uint32(plain[1])<<16 | uint32(plain[2])<<8 | uint32(plain[3])
	traits := map[string]any{
		TraitToy:        ToyDisneyInfinity,
		TraitInfinityID: int64(number),
	}
	if kind := infinityType(number); kind != "" {
		traits[TraitType] = kind
	}
	fields, ok := lookup("infinity", strconv.FormatUint(uint64(number), 10))
	if !ok {
		return traits
	}
	series, name := splitInfinityName(number, field(fields, 0))
	setName(traits, TraitSeries, series)
	setName(traits, TraitName, name)
	if traits[TraitType] == infinityFigure {
		setName(traits, TraitCharacter, baseName(name))
	}
	return traits
}

const (
	infinityFigure    = "Figure"
	infinityPlaySet   = "Play Set"
	infinityPowerDisc = "Power Disc"
)

// infinityType is the product kind, from the million the number falls in.
func infinityType(number uint32) string {
	switch number / 1_000_000 {
	case 1:
		return infinityFigure
	case 2:
		return infinityPlaySet
	case 3, 4:
		return infinityPowerDisc
	default:
		return ""
	}
}

// splitInfinityName splits the table's "Franchise - Name" form. A power
// disc's name also ends with its kind ("- Ability"), which is dropped. Play
// set names are kept whole: some span several franchises.
func splitInfinityName(number uint32, full string) (series, name string) {
	parts := strings.Split(full, " - ")
	switch {
	case len(parts) < 2 || infinityType(number) == infinityPlaySet:
		return "", full
	case infinityType(number) == infinityPowerDisc && len(parts) >= 3:
		return parts[0], strings.Join(parts[1:len(parts)-1], " - ")
	default:
		return parts[0], strings.Join(parts[1:], " - ")
	}
}

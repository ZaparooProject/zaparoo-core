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
	"encoding/binary"
	"math/bits"
	"strconv"
)

// DimensionsIDPage is the first of the two pages holding a LEGO Dimensions
// figure's ID.
const DimensionsIDPage = 36

// dimensionsIDLen is the bytes of pages 36 and 37 the ID is read from.
const dimensionsIDLen = 8

// dimensionsUIDLen is the length of the NTAG UID the figure key derives from.
const dimensionsUIDLen = 7

// dimensionsMaxCharacter bounds character IDs. A larger value decrypted from
// page 36 means the page holds a vehicle or gadget ID in plain text.
const dimensionsMaxCharacter = 1000

// dimensionsVariants names the character of the figures the table names as a
// variant of one.
var dimensionsVariants = map[uint32]string{
	69:  "Batman",    // Excalibur Batman
	769: "Supergirl", // Supergirl Red Lantern
}

// dimensionsKeyConstant is mixed with the UID to derive a character's key.
var dimensionsKeyConstant = [17]byte{
	0xB7, 0xD5, 0xD7, 0xE6, 0xE7, 0xBA, 0x3C, 0xA8,
	0xD8, 0x75, 0x47, 0x68, 0xCF, 0x23, 0xE9, 0xFE, 0xAA,
}

// DecodeDimensions describes a LEGO Dimensions figure from its 7-byte UID
// and the 8 bytes of pages 36 and 37. A character's ID is stored encrypted
// with a key derived from the UID; a vehicle's or gadget's is stored in
// plain text. It returns nil when the inputs are too short.
func DecodeDimensions(uid, pages []byte) map[string]any {
	if len(uid) != dimensionsUIDLen || len(pages) < dimensionsIDLen {
		return nil
	}
	traits := map[string]any{TraitToy: ToyLegoDimensions}

	key := dimensionsFigureKey(uid)
	decrypted := dimensionsDecrypt(pages[:dimensionsIDLen], key)
	if id := binary.LittleEndian.Uint32(decrypted); id < dimensionsMaxCharacter {
		traits[TraitDimensionsID] = int64(id)
		traits[TraitType] = "Character"
		if fields, ok := lookup("dimensions", strconv.FormatUint(uint64(id), 10)); ok {
			setName(traits, TraitName, field(fields, 0))
			character := field(fields, 0)
			if base, ok := dimensionsVariants[id]; ok {
				character = base
			}
			setName(traits, TraitCharacter, character)
		}
		return traits
	}

	id := binary.LittleEndian.Uint32(pages)
	fields, ok := lookup("dimensions", strconv.FormatUint(uint64(id), 10))
	if !ok {
		// The upper half of the page can hold other data, so the ID alone
		// is tried before giving up on a name.
		id = uint32(binary.LittleEndian.Uint16(pages))
		fields, ok = lookup("dimensions", strconv.FormatUint(uint64(id), 10))
	}
	traits[TraitDimensionsID] = int64(id)
	traits[TraitType] = "Vehicle"
	if ok {
		setName(traits, TraitName, field(fields, 0))
	}
	return traits
}

// dimensionsFigureKey derives a character's TEA key from its UID.
func dimensionsFigureKey(uid []byte) [4]uint32 {
	var key [4]uint32
	for i := range key {
		key[i] = dimensionsScramble(uid, i+3)
	}
	return key
}

// dimensionsScramble mixes the UID and the key constant over count words.
func dimensionsScramble(uid []byte, count int) uint32 {
	buf := make([]byte, 0, dimensionsUIDLen+len(dimensionsKeyConstant))
	buf = append(buf, uid...)
	buf = append(buf, dimensionsKeyConstant[:]...)
	buf[count*4-1] = 0xAA
	return dimensionsRandomize(buf, count)
}

// dimensionsRandomize folds count little-endian words of buf into one. The
// toy pad's tag password derivation uses the same function.
func dimensionsRandomize(buf []byte, count int) uint32 {
	var scrambled uint32
	for i := range count {
		word := binary.LittleEndian.Uint32(buf[i*4:])
		scrambled = word + bits.RotateLeft32(scrambled, -25) + bits.RotateLeft32(scrambled, -10) - scrambled
	}
	return scrambled
}

const (
	teaDelta  = 0x9E3779B9
	teaRounds = 32
	// teaSum is teaDelta times teaRounds, modulo 2^32.
	teaSum = 0xC6EF3720
)

// dimensionsDecrypt is TEA decryption of one 8-byte block, with the block
// and key read as little-endian words.
func dimensionsDecrypt(data []byte, key [4]uint32) []byte {
	v0 := binary.LittleEndian.Uint32(data)
	v1 := binary.LittleEndian.Uint32(data[4:])
	sum := uint32(teaSum)
	for range teaRounds {
		v1 -= ((v0 << 4) + key[2]) ^ (v0 + sum) ^ ((v0 >> 5) + key[3])
		v0 -= ((v1 << 4) + key[0]) ^ (v1 + sum) ^ ((v1 >> 5) + key[1])
		sum -= teaDelta
	}
	out := make([]byte, dimensionsIDLen)
	binary.LittleEndian.PutUint32(out, v0)
	binary.LittleEndian.PutUint32(out[4:], v1)
	return out
}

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
	"crypto/sha1" //nolint:gosec // test mirrors the figures' key derivation
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeAmiibo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		want map[string]any
		name string
		id   []byte
	}{
		{
			name: "Smash Bros. Mario",
			id:   []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02},
			want: map[string]any{
				TraitToy: ToyAmiibo, TraitAmiiboID: "0000000000000002", TraitVariant: int64(0),
				TraitName: "Mario", TraitCharacter: "Mario", TraitGameSeries: "Super Mario",
				TraitType: "Figure", TraitSeries: "Super Smash Bros.",
			},
		},
		{
			name: "Animal Crossing card",
			id:   []byte{0x01, 0x81, 0x01, 0x01, 0x00, 0xB4, 0x05, 0x02},
			want: map[string]any{
				TraitToy: ToyAmiibo, TraitAmiiboID: "0181010100b40502", TraitVariant: int64(1),
				TraitName: "Isabelle - Winter", TraitCharacter: "Isabelle", TraitGameSeries: "Animal Crossing",
				TraitType: "Card", TraitSeries: "Animal Crossing",
			},
		},
		{
			name: "unknown figure keeps its ID",
			id:   []byte{0xFF, 0xFF, 0xFF, 0xFE, 0xFF, 0xFF, 0xFE, 0x02},
			want: map[string]any{
				TraitToy: ToyAmiibo, TraitAmiiboID: "fffffffefffffe02", TraitVariant: int64(0xFF),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, DecodeAmiibo(tt.id))
		})
	}

	assert.Nil(t, DecodeAmiibo([]byte{1, 2, 3}))
}

func TestDecodeSkylander(t *testing.T) {
	t.Parallel()

	block := func(id, variant uint16) []byte {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint16(b[0:], id)
		binary.LittleEndian.PutUint16(b[12:], variant)
		return b
	}

	assert.Equal(t, map[string]any{
		TraitToy: ToySkylanders, TraitSkylanderID: int64(0), TraitVariant: int64(0x1C02),
		TraitName: "Whirlwind (Polar)", TraitCharacter: "Whirlwind", TraitGame: "Giants",
		TraitElement: "Air", TraitType: "Skylander",
	}, DecodeSkylander(block(0, 0x1C02)))

	t.Run("unlisted variant falls back to the base figure", func(t *testing.T) {
		t.Parallel()
		got := DecodeSkylander(block(0, 0x7777))
		assert.Equal(t, "Whirlwind", got[TraitName])
		assert.Equal(t, int64(0x7777), got[TraitVariant])
	})

	t.Run("unlisted variant of a figure with no 0000 row", func(t *testing.T) {
		t.Parallel()
		got := DecodeSkylander(block(112, 0x7777))
		assert.Equal(t, map[string]any{
			TraitToy: ToySkylanders, TraitSkylanderID: int64(112), TraitVariant: int64(0x7777),
			TraitName: "Tree Rex", TraitCharacter: "Tree Rex", TraitGame: "Giants",
			TraitElement: "Life", TraitType: "Giant",
		}, got)
	})

	t.Run("character drops every variant label", func(t *testing.T) {
		t.Parallel()
		got := DecodeSkylander(block(1001, 0x2403))
		assert.Equal(t, "Free Ranger (Legendary) (Bottom)", got[TraitName])
		assert.Equal(t, "Free Ranger", got[TraitCharacter])
	})

	t.Run("items have no character", func(t *testing.T) {
		t.Parallel()
		got := DecodeSkylander(block(3500, 0x4000))
		assert.Equal(t, "Sky Trophy", got[TraitName])
		assert.Equal(t, "Trophy", got[TraitType])
		assert.NotContains(t, got, TraitCharacter)
	})

	t.Run("unknown figure keeps its ID", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, map[string]any{
			TraitToy: ToySkylanders, TraitSkylanderID: int64(65000), TraitVariant: int64(0),
		}, DecodeSkylander(block(65000, 0)))
	})

	assert.Nil(t, DecodeSkylander([]byte{1, 2}))
}

// dimensionsEncrypt is the toy pad's TEA encryption, to build tags.
func dimensionsEncrypt(data []byte, key [4]uint32) []byte {
	v0 := binary.LittleEndian.Uint32(data)
	v1 := binary.LittleEndian.Uint32(data[4:])
	var sum uint32
	for range teaRounds {
		sum += teaDelta
		v0 += ((v1 << 4) + key[0]) ^ (v1 + sum) ^ ((v1 >> 5) + key[1])
		v1 += ((v0 << 4) + key[2]) ^ (v0 + sum) ^ ((v0 >> 5) + key[3])
	}
	out := make([]byte, 8)
	binary.LittleEndian.PutUint32(out, v0)
	binary.LittleEndian.PutUint32(out[4:], v1)
	return out
}

func TestDimensionsRandomizeMatchesPublishedPassword(t *testing.T) {
	t.Parallel()

	// Proxmark3's self-test vector for the LEGO Dimensions tag password,
	// which runs the same fold over the UID and "(c) Copyright LEGO 2014".
	uid := []byte{0x04, 0x62, 0xB6, 0x8A, 0xB4, 0x42, 0x80}
	buf := append(append([]byte{}, uid...), []byte("(c) Copyright LEGO 2014\xAA\xAA")...)
	pwd := make([]byte, 4)
	binary.LittleEndian.PutUint32(pwd, dimensionsRandomize(buf, 8))
	assert.Equal(t, []byte{0x5A, 0x34, 0x95, 0x15}, pwd)
}

func TestDecodeDimensions(t *testing.T) {
	t.Parallel()

	uid := []byte{0x04, 0x62, 0xB6, 0x8A, 0xB4, 0x42, 0x80}

	t.Run("character ID is decrypted", func(t *testing.T) {
		t.Parallel()
		plain := []byte{1, 0, 0, 0, 1, 0, 0, 0}
		pages := dimensionsEncrypt(plain, dimensionsFigureKey(uid))
		assert.Equal(t, map[string]any{
			TraitToy: ToyLegoDimensions, TraitDimensionsID: int64(1), TraitType: "Character",
			TraitName: "Batman", TraitCharacter: "Batman",
		}, DecodeDimensions(uid, pages))
	})

	t.Run("variant figure names its character", func(t *testing.T) {
		t.Parallel()
		plain := []byte{69, 0, 0, 0, 69, 0, 0, 0}
		got := DecodeDimensions(uid, dimensionsEncrypt(plain, dimensionsFigureKey(uid)))
		assert.Equal(t, "Excalibur Batman", got[TraitName])
		assert.Equal(t, "Batman", got[TraitCharacter])
	})

	t.Run("vehicle ID is plain", func(t *testing.T) {
		t.Parallel()
		pages := []byte{0xE8, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
		assert.Equal(t, map[string]any{
			TraitToy: ToyLegoDimensions, TraitDimensionsID: int64(1000), TraitType: "Vehicle",
			TraitName: "Police Car",
		}, DecodeDimensions(uid, pages))
	})

	t.Run("vehicle ID with upgrade data after it", func(t *testing.T) {
		t.Parallel()
		pages := []byte{0xE8, 0x03, 0x12, 0x34, 0x00, 0x00, 0x00, 0x00}
		got := DecodeDimensions(uid, pages)
		assert.Equal(t, int64(1000), got[TraitDimensionsID])
		assert.Equal(t, "Police Car", got[TraitName])
	})

	assert.Nil(t, DecodeDimensions(uid[:4], make([]byte, 8)))
	assert.Nil(t, DecodeDimensions(uid, make([]byte, 4)))
}

// dolphinInfinityConstant is SHA1_CONSTANT from Dolphin's Infinity.cpp, less
// its trailing zero. Dolphin hashes it, then the UID, for the AES key.
var dolphinInfinityConstant = []byte{
	0xAF, 0x62, 0xD2, 0xEC, 0x04, 0x91, 0x96, 0x8C, 0xC5, 0x2A, 0x1A, 0x71, 0x65, 0xF8, 0x65, 0xFE,
	0x28, 0x63, 0x29, 0x20, 0x44, 0x69, 0x73, 0x6E, 0x65, 0x79, 0x20, 0x32, 0x30, 0x31, 0x33,
}

// infinityBlock builds block 1 of a figure the way Dolphin writes it.
func infinityBlock(t *testing.T, uid []byte, number uint32) []byte {
	t.Helper()
	input := append(append([]byte{}, dolphinInfinityConstant...), uid...)
	h := sha1.Sum(input) //nolint:gosec // see import
	var key [16]byte
	for i := range 4 {
		for x := 3; x >= 0; x-- {
			key[(3-x)+i*4] = h[x+i*4]
		}
	}
	plain := make([]byte, 16)
	binary.BigEndian.PutUint32(plain[0:4], number)
	c, err := aes.NewCipher(key[:])
	require.NoError(t, err)
	out := make([]byte, 16)
	c.Encrypt(out, plain)
	return out
}

func TestDecodeInfinity(t *testing.T) {
	t.Parallel()

	uid := []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

	tests := []struct {
		want   map[string]any
		name   string
		number uint32
	}{
		{
			name: "figure", number: 0x0F4241,
			want: map[string]any{
				TraitToy: ToyDisneyInfinity, TraitInfinityID: int64(0x0F4241), TraitType: "Figure",
				TraitSeries: "The Incredibles", TraitName: "Mr. Incredible", TraitCharacter: "Mr. Incredible",
			},
		},
		{
			name: "variant figure drops its label from the character", number: 0x0F425E,
			want: map[string]any{
				TraitToy: ToyDisneyInfinity, TraitInfinityID: int64(0x0F425E), TraitType: "Figure",
				TraitSeries: "The Incredibles", TraitName: "Mr. Incredible (Crystal)",
				TraitCharacter: "Mr. Incredible",
			},
		},
		{
			name: "play set spanning franchises", number: 0x1E8481,
			want: map[string]any{
				TraitToy: ToyDisneyInfinity, TraitInfinityID: int64(0x1E8481), TraitType: "Play Set",
				TraitName: "The Incredibles - Pirates of the Caribbean - Monsters University Play Set",
			},
		},
		{
			name: "power disc drops its kind", number: 0x3D0912,
			want: map[string]any{
				TraitToy: ToyDisneyInfinity, TraitInfinityID: int64(0x3D0912), TraitType: "Power Disc",
				TraitSeries: "Mickey Mouse Universe", TraitName: "Mickey's Car",
			},
		},
		{
			name: "unknown figure keeps its ID", number: 0x0F42FF,
			want: map[string]any{
				TraitToy: ToyDisneyInfinity, TraitInfinityID: int64(0x0F42FF), TraitType: "Figure",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, DecodeInfinity(uid, infinityBlock(t, uid, tt.number)))
		})
	}

	// Computed outside this package from Dolphin's layout, so a key built in
	// the wrong order cannot also build the fixture.
	block, err := hex.DecodeString("0ab8ecb38b805e3a68a4349e10e6b6c1")
	require.NoError(t, err)
	assert.Equal(t, "Mr. Incredible", DecodeInfinity(uid, block)[TraitName])

	assert.Nil(t, DecodeInfinity(uid[:4], make([]byte, 16)))
}

func TestInfinityKey(t *testing.T) {
	t.Parallel()

	uid := []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	input := append(append(append([]byte{}, infinitySectorPrefix...), uid...), infinityHashSuffix...)
	h := sha1.Sum(input) //nolint:gosec // see import

	key, ok := InfinityKey(uid)
	require.True(t, ok)
	// Proxmark3 packs the key as hash bytes 3, 2, 1, 0, 7, 6.
	assert.Equal(t, [6]byte{h[3], h[2], h[1], h[0], h[7], h[6]}, key)

	_, ok = InfinityKey(uid[:4])
	assert.False(t, ok)
}

func TestTableLoads(t *testing.T) {
	t.Parallel()
	for _, table := range []string{
		"amiibo", "amiibo_character", "amiibo_game_series", "amiibo_series", "amiibo_type",
		"skylander", "dimensions", "infinity",
	} {
		loadOnce.Do(load)
		assert.NotEmpty(t, tables[table], table)
	}
}

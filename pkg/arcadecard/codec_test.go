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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustFamily(t testing.TB, id string) *Family {
	t.Helper()
	f, ok := FamilyByID(id)
	require.True(t, ok, id)
	return f
}

func randomBytes(t testing.TB, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}

func rawPayload(t *testing.T, text string) []byte {
	t.Helper()
	raw, err := base64.RawStdEncoding.DecodeString(text)
	require.NoError(t, err)
	return raw
}

// reseal recomputes the CRC of a payload changed by a test.
func reseal(raw []byte) string {
	body := raw[:len(raw)-crcSize]
	out := binary.BigEndian.AppendUint32(bytes.Clone(body), crc32.ChecksumIEEE(body))
	return base64.RawStdEncoding.EncodeToString(out)
}

func TestEncodeDecodeCompressible(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "initiald")
	data := bytes.Repeat([]byte{0xAB}, MagneticSize)
	c := NewCard(family, data, 7)

	text, err := Encode(&c)
	require.NoError(t, err)
	raw := rawPayload(t, text)
	assert.NotZero(t, raw[2]&flagDeflate, "repetitive data is deflated")
	assert.Less(t, len(raw), len(data))

	got, err := Decode(text)
	require.NoError(t, err)
	assert.Equal(t, "initiald", got.Family)
	assert.Equal(t, TypeMagnetic, got.Type)
	assert.Equal(t, uint64(7), got.Revision)
	assert.False(t, got.Reference)
	assert.Equal(t, data, got.Data)
	assert.Equal(t, c.HashHex(), got.HashHex())
}

func TestEncodeDecodeIncompressible(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "vs4")
	data := randomBytes(t, ICCardSize)
	c := NewCard(family, data, 1)

	text, err := Encode(&c)
	require.NoError(t, err)
	raw := rawPayload(t, text)
	assert.Zero(t, raw[2]&flagDeflate, "random data is stored raw")

	got, err := Decode(text)
	require.NoError(t, err)
	assert.Equal(t, data, got.Data)
	assert.Equal(t, TypeICCard, got.Type)
}

func TestNewCardCopiesData(t *testing.T) {
	t.Parallel()
	data := []byte{1, 2, 3}
	c := NewCard(mustFamily(t, "neogeo"), data, 0)
	data[0] = 9
	assert.Equal(t, byte(1), c.Data[0])
}

func TestDecodeAcceptsPaddedBase64(t *testing.T) {
	t.Parallel()
	c := NewCard(mustFamily(t, "clubkart"), randomBytes(t, TrackSize), 3)
	text, err := Encode(&c)
	require.NoError(t, err)
	padded := base64.StdEncoding.EncodeToString(rawPayload(t, text))

	got, err := Decode(padded)
	require.NoError(t, err)
	assert.Equal(t, c.Data, got.Data)
}

func TestReferenceRoundTrip(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "initiald4")
	data := randomBytes(t, 1824)
	c := NewReference(family, data, 42)

	text, err := Encode(&c)
	require.NoError(t, err)
	got, err := Decode(text)
	require.NoError(t, err)
	assert.True(t, got.Reference)
	assert.Empty(t, got.Data)
	assert.Equal(t, uint64(len(data)), got.Size)
	assert.Equal(t, uint64(42), got.Revision)
	assert.Equal(t, sha256.Sum256(data), got.Hash)
	inline := NewCard(family, data, 0)
	assert.Equal(t, inline.HashHex(), got.HashHex())
}

func TestEncodeRejects(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "initiald")
	tests := []struct {
		name string
		card Card
	}{
		{name: "empty family", card: Card{Type: TypeMagnetic, Data: []byte{1}}},
		{name: "family with capitals", card: Card{Family: "InitialD", Type: TypeMagnetic, Data: []byte{1}}},
		{name: "family too long", card: Card{Family: strings.Repeat("a", maxFamilyLen+1), Type: TypeMagnetic}},
		{name: "unknown type", card: Card{Family: family.ID, Type: 99, Data: []byte{1}}},
		{name: "zero type", card: Card{Family: family.ID, Data: []byte{1}}},
		{name: "data too large", card: Card{Family: family.ID, Type: TypeMagnetic, Data: make([]byte, MaxDataSize+1)}},
		{name: "empty reference", card: Card{Family: family.ID, Type: TypeMagnetic, Reference: true}},
		{
			name: "reference too large",
			card: Card{Family: family.ID, Type: TypeMagnetic, Reference: true, Size: MaxReferenceSize + 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Encode(&tt.card)
			require.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestDecodeRejectsBadChecksum(t *testing.T) {
	t.Parallel()
	c := NewCard(mustFamily(t, "initiald"), randomBytes(t, MagneticSize), 1)
	text, err := Encode(&c)
	require.NoError(t, err)
	raw := rawPayload(t, text)
	raw[len(raw)/2] ^= 0xFF

	_, err = Decode(base64.RawStdEncoding.EncodeToString(raw))
	require.ErrorIs(t, err, ErrChecksum)
}

func TestDecodeRejectsMalformed(t *testing.T) {
	t.Parallel()
	c := NewCard(mustFamily(t, "initiald"), randomBytes(t, MagneticSize), 1)
	text, err := Encode(&c)
	require.NoError(t, err)
	good := rawPayload(t, text)

	edit := func(f func([]byte) []byte) string {
		return reseal(f(bytes.Clone(good)))
	}
	tests := []struct {
		want error
		name string
		text string
	}{
		{name: "not base64", text: "!!!", want: ErrInvalid},
		{name: "empty", text: "", want: ErrInvalid},
		{name: "too short", text: base64.RawStdEncoding.EncodeToString([]byte{1, 2, 3}), want: ErrInvalid},
		{
			name: "too long",
			text: strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxDataSize+64)+1),
			want: ErrInvalid,
		},
		{
			name: "newer version",
			text: edit(func(b []byte) []byte { b[0] = FormatVersion + 1; return b }),
			want: ErrVersion,
		},
		{name: "version zero", text: edit(func(b []byte) []byte { b[0] = 0; return b }), want: ErrInvalid},
		{name: "unknown type", text: edit(func(b []byte) []byte { b[1] = 200; return b }), want: ErrInvalid},
		{name: "unknown flag", text: edit(func(b []byte) []byte { b[2] |= 0x80; return b }), want: ErrInvalid},
		{name: "both flags", text: edit(func(b []byte) []byte { b[2] = knownFlags; return b }), want: ErrInvalid},
		{name: "family past end", text: edit(func(b []byte) []byte { b[3] = 0xFF; return b }), want: ErrInvalid},
		{name: "bad family", text: edit(func(b []byte) []byte { b[4] = 'X'; return b }), want: ErrInvalid},
		{
			name: "corrupt deflate",
			text: reseal([]byte{FormatVersion, byte(TypeMagnetic), flagDeflate, 1, 'a', 0, 0xFF, 0xFF, 0, 0, 0, 0}),
			want: ErrInvalid,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Decode(tt.text)
			require.ErrorIs(t, err, tt.want)
		})
	}
}

func TestDecodeRejectsDeflateBomb(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "initiald")
	packed, ok := deflate(make([]byte, MaxDataSize+1))
	require.True(t, ok)
	buf := []byte{FormatVersion, byte(TypeMagnetic), flagDeflate, byte(len(family.ID))} //nolint:gosec // a short ID
	buf = append(buf, family.ID...)
	buf = binary.AppendUvarint(buf, 1)
	buf = append(buf, packed...)
	buf = append(buf, 0, 0, 0, 0)

	_, err := Decode(reseal(buf))
	require.ErrorIs(t, err, ErrInvalid)
}

func TestDecodeRejectsBadReference(t *testing.T) {
	t.Parallel()
	c := NewReference(mustFamily(t, "initiald"), randomBytes(t, MagneticSize), 1)
	text, err := Encode(&c)
	require.NoError(t, err)
	good := rawPayload(t, text)

	truncated := bytes.Clone(good[:len(good)-crcSize-hashSize])
	_, err = Decode(reseal(append(truncated, 0, 0, 0, 0)))
	require.ErrorIs(t, err, ErrInvalid)

	trailing := bytes.Clone(good[:len(good)-crcSize])
	_, err = Decode(reseal(append(trailing, 1, 0, 0, 0, 0)))
	require.ErrorIs(t, err, ErrInvalid)
}

func FuzzDecode(f *testing.F) {
	for _, id := range []string{"initiald", "vs4", "neogeo", "initiald5"} {
		family, _ := FamilyByID(id)
		data := bytes.Repeat([]byte{0x5A, 0x01}, family.MaxSize()/2)
		c := NewCard(family, data, 3)
		if text, err := Encode(&c); err == nil {
			f.Add(text)
		}
		r := NewReference(family, data, 4)
		if text, err := Encode(&r); err == nil {
			f.Add(text)
		}
	}
	f.Add("")
	f.Add("AQEAAA")
	f.Fuzz(func(t *testing.T, text string) {
		c, err := Decode(text)
		if err != nil {
			return
		}
		if len(c.Data) > MaxDataSize {
			t.Fatalf("decoded %d bytes", len(c.Data))
		}
		again, err := Encode(&c)
		if err != nil {
			t.Fatalf("re-encode decoded card: %v", err)
		}
		back, err := Decode(again)
		if err != nil {
			t.Fatalf("decode re-encoded card: %v", err)
		}
		if back.Family != c.Family || back.Type != c.Type || back.Revision != c.Revision ||
			back.Reference != c.Reference || back.Hash != c.Hash || back.Size != c.Size ||
			!bytes.Equal(back.Data, c.Data) {
			t.Fatalf("round trip changed the card: %+v != %+v", back, c)
		}
	})
}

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

// Package arcadecard stores emulated arcade cards on Zaparoo cards.
//
// An arcade game that saves a player's progress to a card, such as Initial D
// or Derby Owners Club, has an emulator write that card to a file. Core puts
// the card's bytes in that file before the game reads it, and reads them back
// when the game writes them, so the Zaparoo card carries the player's card
// between sessions and devices.
//
// The bytes live in card memory under the key "card". A value of "" is a new
// blank card, and any other value is the base64 of a payload this package
// encodes. A payload holds the card's data, or a reference to a copy kept on
// the device when the data is too big for the card.
package arcadecard

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// MemoryKey is the card memory key that holds arcade cards.
const MemoryKey = "card"

// FormatVersion is the payload layout this package writes.
const FormatVersion = 1

// MaxDataSize bounds the data of one card, compressed or not. It is larger
// than any card the registry knows, and keeps a hostile payload from
// inflating without limit.
const MaxDataSize = 64 * 1024

const (
	maxFamilyLen = 32
	crcSize      = 4
	hashSize     = sha256.Size
)

const (
	flagDeflate   byte = 1 << 0
	flagReference byte = 1 << 1
	knownFlags         = flagDeflate | flagReference
)

var (
	// ErrInvalid reports a card value that is not a payload this package
	// can read.
	ErrInvalid = errors.New("invalid arcade card")
	// ErrChecksum reports a payload whose CRC does not match its contents.
	ErrChecksum = errors.New("arcade card checksum mismatch")
	// ErrVersion reports a payload written by a newer version of Core.
	ErrVersion = errors.New("arcade card format is newer than this version of Core")
	// ErrWrongGame reports a card made for a different game.
	ErrWrongGame = errors.New("arcade card is for a different game")
)

// Card is one arcade card as it is held in card memory.
type Card struct {
	// Family names the games that read this card, from the registry.
	Family string
	// Data is the card's bytes. It is empty for a reference.
	Data []byte
	// Hash is the SHA-256 of the data, set for a reference.
	Hash [hashSize]byte
	// Size is the length of the data, set for a reference.
	Size uint64
	// Revision counts the saves of this card. Each save adds one, so the
	// newest copy of a card is the one with the highest revision.
	Revision uint64
	// Type is the kind of card.
	Type Type
	// Reference is set when the data is kept on the device instead of on
	// the card.
	Reference bool
}

// HashHex returns the hex SHA-256 of the card's data, which names the
// device copy of the card.
func (c *Card) HashHex() string {
	if c.Reference {
		return hex.EncodeToString(c.Hash[:])
	}
	sum := sha256.Sum256(c.Data)
	return hex.EncodeToString(sum[:])
}

// NewCard returns an inline card holding data.
func NewCard(family *Family, data []byte, revision uint64) Card {
	return Card{
		Family:   family.ID,
		Type:     family.Type,
		Data:     bytes.Clone(data),
		Revision: revision,
	}
}

// NewReference returns a card that refers to data kept on the device.
func NewReference(family *Family, data []byte, revision uint64) Card {
	return Card{
		Family:    family.ID,
		Type:      family.Type,
		Hash:      sha256.Sum256(data),
		Size:      uint64(len(data)),
		Revision:  revision,
		Reference: true,
	}
}

// Encode returns the card as the base64 text stored in card memory. The data
// is compressed when that makes it smaller.
func Encode(c *Card) (string, error) {
	if err := validFamilyID(c.Family); err != nil {
		return "", err
	}
	if !c.Type.Known() {
		return "", fmt.Errorf("%w: unknown card type %d", ErrInvalid, c.Type)
	}
	buf := []byte{FormatVersion, byte(c.Type), 0, byte(len(c.Family))} //nolint:gosec // validFamilyID bounds the length
	buf = append(buf, c.Family...)
	buf = binary.AppendUvarint(buf, c.Revision)
	if c.Reference {
		if c.Size == 0 || c.Size > MaxReferenceSize {
			return "", fmt.Errorf("%w: reference size %d", ErrInvalid, c.Size)
		}
		buf[2] |= flagReference
		buf = append(buf, c.Hash[:]...)
		buf = binary.AppendUvarint(buf, c.Size)
	} else {
		if len(c.Data) > MaxDataSize {
			return "", fmt.Errorf("%w: %d bytes of data", ErrInvalid, len(c.Data))
		}
		data := c.Data
		if packed, ok := deflate(c.Data); ok {
			buf[2] |= flagDeflate
			data = packed
		}
		buf = append(buf, data...)
	}
	buf = binary.BigEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf))
	return base64.RawStdEncoding.EncodeToString(buf), nil
}

// MaxReferenceSize bounds the data a reference can name. Card files on the
// device are read whole, so the bound keeps a hostile reference from asking
// for an unbounded download.
const MaxReferenceSize = 1 << 20

// Decode reads a card from the base64 text stored in card memory.
func Decode(text string) (Card, error) {
	raw, err := decodeBase64(text)
	if err != nil {
		return Card{}, err
	}
	if len(raw) < 4+crcSize {
		return Card{}, fmt.Errorf("%w: too short", ErrInvalid)
	}
	body, sum := raw[:len(raw)-crcSize], raw[len(raw)-crcSize:]
	if crc32.ChecksumIEEE(body) != binary.BigEndian.Uint32(sum) {
		return Card{}, ErrChecksum
	}
	if body[0] != FormatVersion {
		if body[0] > FormatVersion {
			return Card{}, fmt.Errorf("%w: version %d", ErrVersion, body[0])
		}
		return Card{}, fmt.Errorf("%w: version %d", ErrInvalid, body[0])
	}
	c := Card{Type: Type(body[1])}
	if !c.Type.Known() {
		return Card{}, fmt.Errorf("%w: unknown card type %d", ErrInvalid, body[1])
	}
	flags := body[2]
	if flags&^knownFlags != 0 || flags == knownFlags {
		return Card{}, fmt.Errorf("%w: flags %#x", ErrInvalid, flags)
	}
	n := int(body[3])
	rest := body[4:]
	if n > len(rest) {
		return Card{}, fmt.Errorf("%w: truncated family", ErrInvalid)
	}
	c.Family = string(rest[:n])
	if err := validFamilyID(c.Family); err != nil {
		return Card{}, err
	}
	rest = rest[n:]
	revision, used := binary.Uvarint(rest)
	if used <= 0 {
		return Card{}, fmt.Errorf("%w: bad revision", ErrInvalid)
	}
	c.Revision = revision
	rest = rest[used:]

	if flags&flagReference != 0 {
		if len(rest) < hashSize {
			return Card{}, fmt.Errorf("%w: truncated reference", ErrInvalid)
		}
		c.Reference = true
		copy(c.Hash[:], rest[:hashSize])
		size, used := binary.Uvarint(rest[hashSize:])
		if used <= 0 || hashSize+used != len(rest) || size == 0 || size > MaxReferenceSize {
			return Card{}, fmt.Errorf("%w: bad reference size", ErrInvalid)
		}
		c.Size = size
		return c, nil
	}
	if flags&flagDeflate != 0 {
		data, err := inflate(rest)
		if err != nil {
			return Card{}, err
		}
		c.Data = data
		return c, nil
	}
	if len(rest) > MaxDataSize {
		return Card{}, fmt.Errorf("%w: %d bytes of data", ErrInvalid, len(rest))
	}
	c.Data = bytes.Clone(rest)
	return c, nil
}

func decodeBase64(text string) ([]byte, error) {
	// The longest payload is a full card of incompressible data plus its
	// header, so anything longer is refused before it is decoded.
	if len(text) > base64.StdEncoding.EncodedLen(MaxDataSize+64) {
		return nil, fmt.Errorf("%w: too long", ErrInvalid)
	}
	enc := base64.RawStdEncoding
	if len(text)%4 == 0 && text != "" && text[len(text)-1] == '=' {
		enc = base64.StdEncoding
	}
	raw, err := enc.Strict().DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return raw, nil
}

func deflate(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return nil, false
	}
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return nil, false
	}
	if _, err := w.Write(data); err != nil {
		return nil, false
	}
	if err := w.Close(); err != nil {
		return nil, false
	}
	if buf.Len() >= len(data) {
		return nil, false
	}
	return buf.Bytes(), true
}

func inflate(packed []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(packed))
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, MaxDataSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(data) > MaxDataSize {
		return nil, fmt.Errorf("%w: data inflates past %d bytes", ErrInvalid, MaxDataSize)
	}
	return data, nil
}

func validFamilyID(id string) error {
	if id == "" || len(id) > maxFamilyLen {
		return fmt.Errorf("%w: family %q", ErrInvalid, id)
	}
	for i := range len(id) {
		ch := id[i]
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '-' {
			return fmt.Errorf("%w: family %q", ErrInvalid, id)
		}
	}
	return nil
}

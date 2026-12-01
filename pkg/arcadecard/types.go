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

// Type is the kind of arcade card, which sets how its bytes are laid out.
type Type uint8

const (
	// TypeMagnetic is a Sanwa magnetic card of three 69-byte tracks, used by
	// the NAOMI Initial D and Derby Owners Club card readers.
	TypeMagnetic Type = 1
	// TypeMagneticTrack is a magnetic card of one 69-byte track, used by
	// Club Kart Prize.
	TypeMagneticTrack Type = 2
	// TypeTriforce is a Triforce magnetic card of one to three 69-byte
	// tracks.
	TypeTriforce Type = 3
	// TypeLindbergh is a card file of a Lindbergh game.
	TypeLindbergh Type = 4
	// TypePGM2 is a PGM2 IC memory card.
	TypePGM2 Type = 5
	// TypeNeoGeo is a Neo Geo memory card.
	TypeNeoGeo Type = 6
	// TypeRFID is a 128-byte RFID card, used by Virtua Fighter 4.
	TypeRFID Type = 7
	// TypeICCard is a 2048-byte Sega IC card of a Triforce card reader.
	TypeICCard Type = 8
)

// Known reports whether t is a type this version of Core reads.
func (t Type) Known() bool {
	return t >= TypeMagnetic && t <= TypeICCard
}

func (t Type) String() string {
	switch t {
	case TypeMagnetic:
		return "magnetic"
	case TypeMagneticTrack:
		return "magnetic-track"
	case TypeTriforce:
		return "triforce"
	case TypeLindbergh:
		return "lindbergh"
	case TypePGM2:
		return "pgm2"
	case TypeNeoGeo:
		return "neogeo"
	case TypeRFID:
		return "rfid"
	case TypeICCard:
		return "ic-card"
	default:
		return "unknown"
	}
}

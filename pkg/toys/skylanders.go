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
	"fmt"
	"strings"
)

// SkylandersKeyA is the key A every Skylander uses for sector 0. The other
// sectors' keys are derived from the UID; the figure ID needs only sector 0.
var SkylandersKeyA = [6]byte{0x4B, 0x0B, 0x20, 0x10, 0x7C, 0xCB}

// SkylandersBlock is the block holding a Skylander's toy and variant IDs.
const SkylandersBlock = 1

// Offsets of the little-endian toy and variant IDs in SkylandersBlock.
const (
	skylanderIDOffset      = 0
	skylanderVariantOffset = 12
)

// skylanderCharacterTypes are the figure types that depict a character, so
// their name less its variant is the character's.
var skylanderCharacterTypes = map[string]struct{}{
	"Skylander": {}, "Giant": {}, "Swapper": {}, "Trap Master": {}, "Mini": {},
}

// DecodeSkylander describes a Skylander from block 1 of its tag. It returns
// nil when block is shorter than a block.
func DecodeSkylander(block []byte) map[string]any {
	if len(block) < skylanderVariantOffset+2 {
		return nil
	}
	id := binary.LittleEndian.Uint16(block[skylanderIDOffset:])
	variant := binary.LittleEndian.Uint16(block[skylanderVariantOffset:])
	traits := map[string]any{
		TraitToy:         ToySkylanders,
		TraitSkylanderID: int64(id),
		TraitVariant:     int64(variant),
	}

	fields, ok := lookup("skylander", fmt.Sprintf("%d:%04x", id, variant))
	if !ok {
		// A variant the table lacks is still the same figure line, so the
		// base figure names it.
		fields, ok = lookup("skylander", fmt.Sprintf("%d:%04x", id, 0))
	}
	if !ok {
		return traits
	}
	name := field(fields, 0)
	kind := field(fields, 3)
	setName(traits, TraitName, name)
	setName(traits, TraitGame, field(fields, 1))
	setName(traits, TraitElement, field(fields, 2))
	setName(traits, TraitType, kind)
	if _, isCharacter := skylanderCharacterTypes[kind]; isCharacter {
		setName(traits, TraitCharacter, baseName(name))
	}
	return traits
}

// baseName drops a trailing parenthesised variant: "Whirlwind (Polar)" is
// "Whirlwind".
func baseName(name string) string {
	if i := strings.LastIndex(name, " ("); i > 0 && strings.HasSuffix(name, ")") {
		return name[:i]
	}
	return name
}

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
	"strconv"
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
		// figure's base row names it.
		fields, ok = lookup("skylander", fmt.Sprintf("%d:%s", id, skylanderBaseKey))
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

// baseName drops trailing parenthesised variants: "Whirlwind (Polar)" is
// "Whirlwind", and "Free Ranger (Legendary) (Bottom)" is "Free Ranger".
func baseName(name string) string {
	for strings.HasSuffix(name, ")") {
		i := strings.LastIndex(name, " (")
		if i <= 0 {
			break
		}
		name = name[:i]
	}
	return name
}

// skylanderBaseKey replaces the variant in the key of a figure's base row.
const skylanderBaseKey = "base"

// addSkylanderBases gives every figure ID a base row for variants the table
// lacks. Not every ID has a variant 0000 row, so the base is that row when
// there is one, else the lowest variant without a variant label, else the
// lowest variant with its labels dropped.
func addSkylanderBases(table map[string][]string) {
	type row struct {
		fields  []string
		variant uint64
	}
	bases := make(map[string]row)
	for key, fields := range table {
		id, v, ok := strings.Cut(key, ":")
		if !ok || v == skylanderBaseKey {
			continue
		}
		variant, err := strconv.ParseUint(v, 16, 16)
		if err != nil || len(fields) == 0 {
			continue
		}
		plain := baseName(fields[0]) == fields[0]
		current, seen := bases[id]
		currentPlain := seen && baseName(current.fields[0]) == current.fields[0]
		switch {
		case !seen,
			variant == 0,
			current.variant != 0 && plain && !currentPlain,
			current.variant != 0 && plain == currentPlain && variant < current.variant:
			bases[id] = row{fields: fields, variant: variant}
		}
	}
	for id, base := range bases {
		fields := append([]string{baseName(base.fields[0])}, base.fields[1:]...)
		table[id+":"+skylanderBaseKey] = fields
	}
}

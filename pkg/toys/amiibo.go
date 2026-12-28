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
	"encoding/hex"
)

// AmiiboIDLen is the length of the figure ID an Amiibo stores at page 21.
const AmiiboIDLen = 8

// DecodeAmiibo describes an Amiibo from its 8-byte figure ID. The ID packs
// the character (its first 16 bits, the first 12 of which are the game
// series), a variant byte, the figure type, a model number and the Amiibo
// series. It returns nil when id is not 8 bytes.
func DecodeAmiibo(id []byte) map[string]any {
	if len(id) != AmiiboIDLen {
		return nil
	}
	full := hex.EncodeToString(id)
	traits := map[string]any{
		TraitToy:      ToyAmiibo,
		TraitAmiiboID: full,
		TraitVariant:  int64(id[2]),
	}
	if fields, ok := lookup("amiibo", full); ok {
		setName(traits, TraitName, field(fields, 0))
	}
	if fields, ok := lookup("amiibo_character", full[:4]); ok {
		setName(traits, TraitCharacter, field(fields, 0))
	}
	if fields, ok := lookup("amiibo_game_series", full[:3]); ok {
		setName(traits, TraitGameSeries, field(fields, 0))
	}
	if fields, ok := lookup("amiibo_type", full[6:8]); ok {
		setName(traits, TraitType, field(fields, 0))
	}
	if fields, ok := lookup("amiibo_series", full[12:14]); ok {
		setName(traits, TraitSeries, field(fields, 0))
	}
	return traits
}

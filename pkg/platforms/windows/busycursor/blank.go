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

package busycursor

// Row padding bits can make a blank cursor read as visible. That errs toward
// showing the busy cursor, which is acceptable.

// monoBlank reports whether a monochrome cursor draws nothing. mask is the
// AND bitmap rows followed by the XOR bitmap rows, each half of mask.
func monoBlank(mask []byte) bool {
	if len(mask) == 0 || len(mask)%2 != 0 {
		return false
	}
	half := len(mask) / 2
	and, xor := mask[:half], mask[half:]
	for _, b := range and {
		if b != 0xFF {
			return false
		}
	}
	for _, b := range xor {
		if b != 0x00 {
			return false
		}
	}
	return true
}

// colorBlank reports whether a 32-bit BGRA cursor draws nothing. When any
// pixel has alpha, blank means every alpha is 0; without alpha, blank means
// the AND mask is all set and every BGR byte is 0.
func colorBlank(bgra, mask []byte) bool {
	if len(bgra) == 0 {
		return false
	}
	hasAlpha := false
	for i := 3; i < len(bgra); i += 4 {
		if bgra[i] != 0 {
			hasAlpha = true
			break
		}
	}
	if hasAlpha {
		for i := 3; i < len(bgra); i += 4 {
			if bgra[i] != 0 {
				return false
			}
		}
		return true
	}
	for _, b := range mask {
		if b != 0xFF {
			return false
		}
	}
	for i := range bgra {
		if i%4 != 3 && bgra[i] != 0 {
			return false
		}
	}
	return true
}

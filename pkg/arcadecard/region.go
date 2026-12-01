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
	"fmt"
)

// Region is the part of a larger save file that holds a card, such as the
// memory card inside a MiSTer Neo Geo save, which also holds the machine's
// backup RAM. Only the region belongs to the player; the rest of the file
// stays the machine's own.
type Region struct {
	// Offset is where the card starts in the file.
	Offset int
	// Size is the length of the card.
	Size int
	// FileSize is the length of the whole save file.
	FileSize int
}

func (r Region) valid() error {
	if r.Offset < 0 || r.Size <= 0 || r.FileSize < r.Offset+r.Size {
		return fmt.Errorf("%w: region %d+%d in %d", ErrInvalid, r.Offset, r.Size, r.FileSize)
	}
	return nil
}

// Extract returns a copy of the card held in a save file. A save file too
// short to reach the region holds a blank card.
func (r Region) Extract(file []byte) ([]byte, error) {
	if err := r.valid(); err != nil {
		return nil, err
	}
	out := make([]byte, r.Size)
	if len(file) > r.Offset {
		copy(out, file[r.Offset:min(len(file), r.Offset+r.Size)])
	}
	return out, nil
}

// Splice returns a copy of a save file with card in the region. A missing or
// short file is padded with zeros to the full size, and card must fill the
// region exactly; nil stands for a blank card.
func (r Region) Splice(file, card []byte) ([]byte, error) {
	if err := r.valid(); err != nil {
		return nil, err
	}
	if card == nil {
		card = make([]byte, r.Size)
	}
	if len(card) != r.Size {
		return nil, fmt.Errorf("%w: card is %d bytes, region is %d", ErrInvalid, len(card), r.Size)
	}
	out := bytes.Clone(file)
	if len(out) < r.FileSize {
		out = append(out, make([]byte, r.FileSize-len(out))...)
	}
	copy(out[r.Offset:], card)
	return out, nil
}

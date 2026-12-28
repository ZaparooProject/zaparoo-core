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
	"errors"
	"fmt"

	"github.com/ZaparooProject/go-zapscript"
)

// ErrNoCard reports card memory holding no card for the game, and no blank
// card that could become one.
var ErrNoCard = errors.New("no arcade card for this game")

// Slot is the card memory entry chosen for a game.
type Slot struct {
	// Card is the decoded card. It is the zero value for a blank card.
	Card Card
	// Index is the entry's position in a list, or -1 for a single value.
	Index int
	// Blank is set for a new blank card, which the game formats itself.
	Blank bool
}

// HasCards reports whether memory holds the card key at all.
func HasCards(m zapscript.Memory) bool {
	_, ok := m.Get(MemoryKey)
	return ok
}

// Values returns the card texts held in memory. A single value is returned as
// a list of one; list reports which form memory used.
func Values(m zapscript.Memory) (values []string, list bool, err error) {
	raw, ok := m.Get(MemoryKey)
	if !ok {
		return nil, false, ErrNoCard
	}
	switch v := raw.(type) {
	case string:
		return []string{v}, false, nil
	case []any:
		out := make([]string, 0, len(v))
		for i, elem := range v {
			s, isString := elem.(string)
			if !isString {
				return nil, true, fmt.Errorf("%w: entry %d is not text", ErrInvalid, i)
			}
			out = append(out, s)
		}
		return out, true, nil
	default:
		return nil, false, fmt.Errorf("%w: %s is not text", ErrInvalid, MemoryKey)
	}
}

// Select chooses the card memory entry for a family: a card made for it
// first, then a blank card. When neither is there, the error says why, so a
// damaged card is not reported as a missing one.
func Select(m zapscript.Memory, family *Family) (Slot, error) {
	values, list, err := Values(m)
	if err != nil {
		return Slot{}, err
	}
	index := func(i int) int {
		if list {
			return i
		}
		return -1
	}
	blank := -1
	var firstErr error
	for i, text := range values {
		if text == "" {
			if blank < 0 {
				blank = i
			}
			continue
		}
		c, decodeErr := Decode(text)
		if decodeErr != nil {
			if firstErr == nil {
				firstErr = decodeErr
			}
			continue
		}
		if c.Family != family.ID {
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: card is for %s", ErrWrongGame, c.Family)
			}
			continue
		}
		if c.Type != family.Type {
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: card type %s", ErrWrongGame, c.Type)
			}
			continue
		}
		return Slot{Card: c, Index: index(i)}, nil
	}
	if blank >= 0 {
		return Slot{Index: index(blank), Blank: true}, nil
	}
	if firstErr != nil {
		return Slot{}, firstErr
	}
	return Slot{}, ErrNoCard
}

// Store returns a copy of memory with text in the slot's place.
func Store(m zapscript.Memory, slot *Slot, text string) (zapscript.Memory, error) {
	out := m.Clone()
	if slot.Index < 0 {
		if err := out.Set(MemoryKey, text); err != nil {
			return nil, fmt.Errorf("store arcade card: %w", err)
		}
		return out, nil
	}
	values, list, err := Values(m)
	if err != nil {
		return nil, err
	}
	if !list || slot.Index >= len(values) {
		return nil, fmt.Errorf("%w: entry %d is gone", ErrInvalid, slot.Index)
	}
	values[slot.Index] = text
	if err := out.Set(MemoryKey, values); err != nil {
		return nil, fmt.Errorf("store arcade card: %w", err)
	}
	return out, nil
}

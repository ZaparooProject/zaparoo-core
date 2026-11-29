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

// Package cardmemory holds the memory a scanned card carries at the end of
// its ZapScript while one run of that card uses it.
//
// Commands change a copy in RAM. The service writes the copy back to the card
// before the next command with an effect runs, and once more when the run
// ends, so the card always holds what the effects that ran were paid for.
package cardmemory

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/ZaparooProject/go-zapscript"
)

var (
	// ErrNoCredits fails a command marked ?credits on a card with none left.
	ErrNoCredits = errors.New("no credits left")
	// ErrNotWritable fails a change to memory the run cannot write back:
	// there is no scanned card, or the card cannot be written.
	ErrNotWritable = errors.New("card memory cannot be changed")
	// ErrUntrusted fails a change to memory asked for by an untrusted script,
	// such as a remote zap link.
	ErrUntrusted = errors.New("card memory cannot be changed by an untrusted script")
	// ErrWrite reports that writing the memory back to the card failed.
	ErrWrite = errors.New("could not write card memory")
	// ErrTooLarge reports that the card cannot hold its script with the new
	// memory.
	ErrTooLarge = errors.New("card memory does not fit on the card")
	// ErrMissingKey fails memory.add on a key the memory does not hold.
	ErrMissingKey = errors.New("card memory has no such key")
	// ErrNotNumber fails memory.add on a value that is not a number.
	ErrNotNumber = errors.New("card memory value is not a number")
)

// Memory is one run's view of a card's memory.
//
// A run's commands execute one at a time on the run's goroutine, so it needs
// no lock. Supersede is the exception: a newer run calls it.
type Memory struct {
	// locked is why the memory cannot be changed, nil when it can.
	locked error
	// text is the card's ZapScript as it is on the card now.
	text    string
	values  zapscript.Memory
	pending bool
	// superseded is set once a newer run has scanned the same card.
	superseded atomic.Bool
}

// New returns the memory of a card whose ZapScript is text, holding values.
// A non-nil locked makes every change fail with it.
func New(text string, values zapscript.Memory, locked error) *Memory {
	return &Memory{text: text, values: values.Clone(), locked: locked}
}

// Supersede records that a newer run has scanned the same card. This run read
// the card before that one, so writing its copy would undo what the newer run
// pays for.
func (m *Memory) Supersede() {
	m.superseded.Store(true)
}

// Superseded reports whether a newer run has scanned the same card.
func (m *Memory) Superseded() bool {
	return m.superseded.Load()
}

// Map returns the values for expressions. It is nil-safe, and a copy, so an
// expression cannot change the memory.
func (m *Memory) Map() map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m.values.Clone().Map()
}

// Values returns a copy of the current values.
func (m *Memory) Values() zapscript.Memory {
	if m == nil {
		return nil
	}
	return m.values.Clone()
}

// Pending reports whether there are changes not yet written to the card.
func (m *Memory) Pending() bool {
	return m != nil && m.pending
}

// Text returns the card's ZapScript with the current memory in place of what
// was there, ready to be written.
func (m *Memory) Text() (string, error) {
	text, err := zapscript.ReplaceMemory(m.text, m.values)
	if err != nil {
		return "", fmt.Errorf("format card memory: %w", err)
	}
	return text, nil
}

// Written records that text, from Text, is now on the card.
func (m *Memory) Written(text string) {
	m.text = text
	m.pending = false
}

// Set stores value under key, creating the key if it is missing.
func (m *Memory) Set(key string, value any, untrusted bool) error {
	if err := m.writable(untrusted); err != nil {
		return err
	}
	if err := m.values.Set(key, value); err != nil {
		return fmt.Errorf("set card memory: %w", err)
	}
	m.pending = true
	return nil
}

// Add adds n to the number under key; a negative n subtracts. Two integers
// stay an integer; anything else gives a float.
func (m *Memory) Add(key string, n any, untrusted bool) error {
	if err := m.writable(untrusted); err != nil {
		return err
	}
	current, ok := m.values.Get(key)
	if !ok {
		return fmt.Errorf("%w: %s", ErrMissingKey, key)
	}
	sum, err := add(current, n)
	if err != nil {
		return fmt.Errorf("%w: %s", err, key)
	}
	return m.Set(key, sum, untrusted)
}

// Clear removes key. A missing key is left as it is.
func (m *Memory) Clear(key string, untrusted bool) error {
	if err := m.writable(untrusted); err != nil {
		return err
	}
	if m.values.Delete(key) {
		m.pending = true
	}
	return nil
}

// TakeCredit takes one from the credits key. It fails with ErrNoCredits when
// the key is missing, is not a whole number or is not above zero.
func (m *Memory) TakeCredit(untrusted bool) error {
	if err := m.writable(untrusted); err != nil {
		return err
	}
	current, ok := m.values.Get(string(zapscript.KeyCredits))
	credits, isInt := current.(int64)
	if !ok || !isInt || credits <= 0 {
		return ErrNoCredits
	}
	return m.Set(string(zapscript.KeyCredits), credits-1, untrusted)
}

func (m *Memory) writable(untrusted bool) error {
	switch {
	case m == nil:
		return ErrNotWritable
	case untrusted:
		return ErrUntrusted
	case m.locked != nil:
		return m.locked
	default:
		return nil
	}
}

func add(current, n any) (any, error) {
	a, aOK := number(current)
	b, bOK := number(n)
	if !aOK || !bOK {
		return nil, ErrNotNumber
	}
	x, xInt := current.(int64)
	y, yInt := n.(int64)
	if xInt && yInt {
		if (y > 0 && x > math.MaxInt64-y) || (y < 0 && x < math.MinInt64-y) {
			return nil, fmt.Errorf("%w: sum overflows", ErrNotNumber)
		}
		return x + y, nil
	}
	return a + b, nil
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	default:
		return 0, false
	}
}

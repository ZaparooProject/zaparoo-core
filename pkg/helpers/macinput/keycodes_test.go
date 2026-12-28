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

package macinput

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/keyboardmap"
	"github.com/stretchr/testify/assert"
)

func TestVirtualKeyKnownKeys(t *testing.T) {
	t.Parallel()
	cases := map[string]uint16{
		"a": 0x00, "z": 0x06, "1": 0x12, "0": 0x1D, "{enter}": 0x24, "{esc}": 0x35,
		"{space}": 0x31, "{up}": 0x7E, "{f1}": 0x7A, "{f12}": 0x6F, "{shift}": 0x38,
	}
	for name, want := range cases {
		code, ok := keyboardmap.KeyboardMap[name]
		if !assert.True(t, ok, name) {
			continue
		}
		vk, ok := VirtualKey(code)
		assert.True(t, ok, name)
		assert.Equal(t, want, vk, name)
	}
}

func TestVirtualKeysAreUnique(t *testing.T) {
	t.Parallel()
	seen := make(map[uint16]int, len(virtualKeys))
	for code, vk := range virtualKeys {
		if other, dup := seen[vk]; dup {
			t.Errorf("evdev %d and %d both map to 0x%02X", code, other, vk)
		}
		seen[vk] = code
	}
}

func TestVirtualKeyRejectsUnmapped(t *testing.T) {
	t.Parallel()
	for _, code := range []int{70, 99, 119, 164, 0, -1} {
		_, ok := VirtualKey(code)
		assert.False(t, ok, code)
	}
}

func TestModifiersHaveVirtualKeys(t *testing.T) {
	t.Parallel()
	for code := range modifierFlags {
		_, ok := VirtualKey(code)
		assert.True(t, ok, code)
	}
}

func TestModifierSetFlags(t *testing.T) {
	t.Parallel()
	held := modifierSet{}
	assert.False(t, held.press(30), "a is not a modifier")
	assert.True(t, held.press(42))
	assert.True(t, held.press(29))
	assert.Equal(t, flagShift|flagControl, held.flags())

	// Both shifts held; releasing one keeps shift down.
	assert.True(t, held.press(54))
	assert.True(t, held.release(42))
	assert.Equal(t, flagShift|flagControl, held.flags())
	held.release(54)
	held.release(29)
	assert.Zero(t, held.flags())
}

func TestLastKeyboardInjection(t *testing.T) {
	t.Parallel()
	markKeyboardInjection()
	assert.False(t, LastKeyboardInjection().IsZero())
}

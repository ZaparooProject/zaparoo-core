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

// Package macinput drives virtual keyboard input on macOS. The input engine
// works in raw evdev keycodes, so this package translates them to the macOS
// virtual keycodes Quartz event services expect.
package macinput

import (
	"sync/atomic"
	"time"
)

// Quartz modifier flag masks (CGEventFlags).
const (
	flagShift     uint64 = 0x00020000
	flagControl   uint64 = 0x00040000
	flagAlternate uint64 = 0x00080000
	flagCommand   uint64 = 0x00100000
)

// virtualKeys maps evdev keycodes to macOS virtual keycodes (kVK_*). Keys a
// Mac keyboard has no code for, such as Scroll Lock, Pause and the media keys,
// are left out and rejected.
//
//nolint:gochecknoglobals // immutable translation table
var virtualKeys = map[int]uint16{
	1:   0x35, // KEY_ESC
	2:   0x12, // KEY_1
	3:   0x13, // KEY_2
	4:   0x14, // KEY_3
	5:   0x15, // KEY_4
	6:   0x17, // KEY_5
	7:   0x16, // KEY_6
	8:   0x1A, // KEY_7
	9:   0x1C, // KEY_8
	10:  0x19, // KEY_9
	11:  0x1D, // KEY_0
	12:  0x1B, // KEY_MINUS
	13:  0x18, // KEY_EQUAL
	14:  0x33, // KEY_BACKSPACE
	15:  0x30, // KEY_TAB
	16:  0x0C, // KEY_Q
	17:  0x0D, // KEY_W
	18:  0x0E, // KEY_E
	19:  0x0F, // KEY_R
	20:  0x11, // KEY_T
	21:  0x10, // KEY_Y
	22:  0x20, // KEY_U
	23:  0x22, // KEY_I
	24:  0x1F, // KEY_O
	25:  0x23, // KEY_P
	26:  0x21, // KEY_LEFTBRACE
	27:  0x1E, // KEY_RIGHTBRACE
	28:  0x24, // KEY_ENTER
	29:  0x3B, // KEY_LEFTCTRL
	30:  0x00, // KEY_A
	31:  0x01, // KEY_S
	32:  0x02, // KEY_D
	33:  0x03, // KEY_F
	34:  0x05, // KEY_G
	35:  0x04, // KEY_H
	36:  0x26, // KEY_J
	37:  0x28, // KEY_K
	38:  0x25, // KEY_L
	39:  0x29, // KEY_SEMICOLON
	40:  0x27, // KEY_APOSTROPHE
	41:  0x32, // KEY_GRAVE
	42:  0x38, // KEY_LEFTSHIFT
	43:  0x2A, // KEY_BACKSLASH
	44:  0x06, // KEY_Z
	45:  0x07, // KEY_X
	46:  0x08, // KEY_C
	47:  0x09, // KEY_V
	48:  0x0B, // KEY_B
	49:  0x2D, // KEY_N
	50:  0x2E, // KEY_M
	51:  0x2B, // KEY_COMMA
	52:  0x2F, // KEY_DOT
	53:  0x2C, // KEY_SLASH
	54:  0x3C, // KEY_RIGHTSHIFT
	55:  0x43, // KEY_KPASTERISK
	56:  0x3A, // KEY_LEFTALT
	57:  0x31, // KEY_SPACE
	58:  0x39, // KEY_CAPSLOCK
	59:  0x7A, // KEY_F1
	60:  0x78, // KEY_F2
	61:  0x63, // KEY_F3
	62:  0x76, // KEY_F4
	63:  0x60, // KEY_F5
	64:  0x61, // KEY_F6
	65:  0x62, // KEY_F7
	66:  0x64, // KEY_F8
	67:  0x65, // KEY_F9
	68:  0x6D, // KEY_F10
	69:  0x47, // KEY_NUMLOCK (keypad Clear)
	71:  0x59, // KEY_KP7
	72:  0x5B, // KEY_KP8
	73:  0x5C, // KEY_KP9
	74:  0x4E, // KEY_KPMINUS
	75:  0x56, // KEY_KP4
	76:  0x57, // KEY_KP5
	77:  0x58, // KEY_KP6
	78:  0x45, // KEY_KPPLUS
	79:  0x53, // KEY_KP1
	80:  0x54, // KEY_KP2
	81:  0x55, // KEY_KP3
	82:  0x52, // KEY_KP0
	83:  0x41, // KEY_KPDOT
	86:  0x0A, // KEY_102ND (ISO section)
	87:  0x67, // KEY_F11
	88:  0x6F, // KEY_F12
	96:  0x4C, // KEY_KPENTER
	97:  0x3E, // KEY_RIGHTCTRL
	98:  0x4B, // KEY_KPSLASH
	100: 0x3D, // KEY_RIGHTALT
	102: 0x73, // KEY_HOME
	103: 0x7E, // KEY_UP
	104: 0x74, // KEY_PAGEUP
	105: 0x7B, // KEY_LEFT
	106: 0x7C, // KEY_RIGHT
	107: 0x77, // KEY_END
	108: 0x7D, // KEY_DOWN
	109: 0x79, // KEY_PAGEDOWN
	110: 0x72, // KEY_INSERT (Help)
	111: 0x75, // KEY_DELETE (forward delete)
	113: 0x4A, // KEY_MUTE
	114: 0x49, // KEY_VOLUMEDOWN
	115: 0x48, // KEY_VOLUMEUP
	125: 0x37, // KEY_LEFTMETA (Command)
	126: 0x36, // KEY_RIGHTMETA (right Command)
	183: 0x69, // KEY_F13
	184: 0x6B, // KEY_F14
	185: 0x71, // KEY_F15
	186: 0x6A, // KEY_F16
	187: 0x40, // KEY_F17
	188: 0x4F, // KEY_F18
	189: 0x50, // KEY_F19
	190: 0x5A, // KEY_F20
}

// modifierFlags maps the evdev modifier keycodes to their Quartz flag.
//
//nolint:gochecknoglobals // immutable translation table
var modifierFlags = map[int]uint64{
	29:  flagControl,   // KEY_LEFTCTRL
	97:  flagControl,   // KEY_RIGHTCTRL
	42:  flagShift,     // KEY_LEFTSHIFT
	54:  flagShift,     // KEY_RIGHTSHIFT
	56:  flagAlternate, // KEY_LEFTALT
	100: flagAlternate, // KEY_RIGHTALT
	125: flagCommand,   // KEY_LEFTMETA
	126: flagCommand,   // KEY_RIGHTMETA
}

// VirtualKey returns the macOS virtual keycode for an evdev keycode.
func VirtualKey(code int) (uint16, bool) {
	vk, ok := virtualKeys[code]
	return vk, ok
}

// modifierSet tracks which modifier keys Core is holding, so every event it
// posts carries the matching flags. Quartz does not derive them from earlier
// modifier events posted by another process.
type modifierSet map[int]struct{}

// press records code as held and reports whether it is a modifier.
func (m modifierSet) press(code int) bool {
	if _, ok := modifierFlags[code]; !ok {
		return false
	}
	m[code] = struct{}{}
	return true
}

// release records code as released and reports whether it is a modifier.
func (m modifierSet) release(code int) bool {
	if _, ok := modifierFlags[code]; !ok {
		return false
	}
	delete(m, code)
	return true
}

// flags returns the Quartz flags for the held modifiers.
func (m modifierSet) flags() uint64 {
	var flags uint64
	for code := range m {
		flags |= modifierFlags[code]
	}
	return flags
}

// Core's own synthetic input moves the system idle counter just as a person's
// does, so the time of Core's last injection is recorded and idle detection
// can discount input that lines up with it.
var lastKeyboardInjection atomic.Int64

func markKeyboardInjection() {
	lastKeyboardInjection.Store(time.Now().UnixNano())
}

// LastKeyboardInjection returns when Core last sent a synthetic key event, or
// the zero time if it never has.
func LastKeyboardInjection() time.Time {
	ns := lastKeyboardInjection.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

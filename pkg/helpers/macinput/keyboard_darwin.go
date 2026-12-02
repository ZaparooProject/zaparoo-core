//go:build darwin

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

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation
#include <stdint.h>
#include <ApplicationServices/ApplicationServices.h>

// zapPostKey posts one key event to the HID event tap. Modifier keys are sent
// as flags-changed events, which is how a real keyboard reports them.
static int zapPostKey(uint16_t key, int down, uint64_t flags, int modifier) {
	CGEventRef ev = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)key, down ? true : false);
	if (ev == NULL) {
		return 0;
	}
	if (modifier) {
		CGEventSetType(ev, kCGEventFlagsChanged);
	}
	CGEventSetFlags(ev, (CGEventFlags)flags);
	CGEventPost(kCGHIDEventTap, ev);
	CFRelease(ev);
	return 1;
}

// zapAccessibilityTrusted reports whether this process may post input. With
// prompt set, macOS shows its own dialog pointing the user to the setting.
static int zapAccessibilityTrusted(int prompt) {
	if (!prompt) {
		return AXIsProcessTrusted() ? 1 : 0;
	}
	const void *keys[] = { kAXTrustedCheckOptionPrompt };
	const void *values[] = { kCFBooleanTrue };
	CFDictionaryRef opts = CFDictionaryCreate(kCFAllocatorDefault, keys, values, 1,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	if (opts == NULL) {
		return AXIsProcessTrusted() ? 1 : 0;
	}
	Boolean trusted = AXIsProcessTrustedWithOptions(opts);
	CFRelease(opts);
	return trusted ? 1 : 0;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// ErrUnknownKey is returned for a keycode with no macOS virtual keycode.
var ErrUnknownKey = errors.New("key is not supported on macOS")

// ErrAccessibilityDenied is returned when macOS has not granted Core the
// Accessibility permission. Without it the system silently drops every
// posted event, so a press is refused rather than reported as sent.
var ErrAccessibilityDenied = errors.New(
	"macOS has not given Zaparoo Core permission to send key presses: " +
		"allow it in System Settings > Privacy & Security > Accessibility")

// Keyboard posts keystrokes into the logged-in user's session.
type Keyboard struct {
	held   modifierSet
	prompt sync.Once
	mu     syncutil.Mutex
}

// NewKeyboard returns a virtual keyboard. It does not check the
// Accessibility permission, which can be granted while Core runs; each press
// checks it instead.
func NewKeyboard() (*Keyboard, error) {
	return &Keyboard{held: modifierSet{}}, nil
}

// KeyDown presses a key, identified by its evdev keycode.
func (k *Keyboard) KeyDown(code int) error {
	return k.send(code, true)
}

// KeyUp releases a key, identified by its evdev keycode.
func (k *Keyboard) KeyUp(code int) error {
	return k.send(code, false)
}

// Close releases the keyboard. Nothing is held open, so this always succeeds.
func (*Keyboard) Close() error {
	return nil
}

func (k *Keyboard) send(code int, down bool) error {
	vk, ok := VirtualKey(code)
	if !ok {
		return fmt.Errorf("%w: keycode %d", ErrUnknownKey, code)
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	// A release clears held state before the permission check, so it always
	// lets go of a modifier. A press is recorded only once the check passes,
	// so a refused press is not left held for later keys.
	var modifier bool
	if !down {
		modifier = k.held.release(code)
	}

	if !k.trusted() {
		return ErrAccessibilityDenied
	}
	if down {
		modifier = k.held.press(code)
	}

	markKeyboardInjection()
	isDown, isModifier := C.int(0), C.int(0)
	if down {
		isDown = 1
	}
	if modifier {
		isModifier = 1
	}
	if C.zapPostKey(C.uint16_t(vk), isDown, C.uint64_t(k.held.flags()), isModifier) == 0 {
		return fmt.Errorf("could not create key event for keycode %d", code)
	}
	return nil
}

// trusted checks the Accessibility permission. The first refusal asks macOS
// to show its permission dialog; later ones only check, so the user is not
// prompted on every press.
func (k *Keyboard) trusted() bool {
	if C.zapAccessibilityTrusted(0) != 0 {
		return true
	}
	prompted := false
	k.prompt.Do(func() {
		prompted = true
	})
	if prompted {
		return C.zapAccessibilityTrusted(1) != 0
	}
	return false
}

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

package shared

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/keyboardmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// ErrInputUnsupported is returned by InitDevices on platforms with no virtual
// input backend.
var ErrInputUnsupported = errors.New("virtual input is not supported on this platform")

// KeyboardDevice is a virtual keyboard backend. Codes are raw evdev keycodes
// from keyboardmap; backends translate them to whatever their own API expects.
type KeyboardDevice interface {
	KeyDown(code int) error
	KeyUp(code int) error
	Close() error
}

// GamepadDevice is a virtual gamepad backend. Codes are raw evdev button codes
// from gamepadmap.
type GamepadDevice interface {
	ButtonDown(code int) error
	ButtonUp(code int) error
	Close() error
}

// DefaultInputDelay is the pause held between the down and up of a single
// press, to avoid overloading the OS or user applications.
const DefaultInputDelay = 40 * time.Millisecond

// DefaultInterKeyDelay is the default pause between consecutive key presses in a
// sequence. Matches the inter-key delay used by the per-key fallback loop.
const DefaultInterKeyDelay = 100 * time.Millisecond

// InputManager owns the virtual keyboard and gamepad devices and the input
// held on them. Embed it in platform implementations that support input.
//
// The backend constructors default to the platform's native implementation and
// exist so tests can inject recording devices.
type InputManager struct {
	NewKeyboard func() (KeyboardDevice, error)
	NewGamepad  func() (GamepadDevice, error)
	// PlayerGamepad, when set, presses gamepad buttons as a player of the
	// running game. Automatic gamepad input prefers it to the virtual gamepad.
	PlayerGamepad PlayerGamepad
	inputSessions map[*inputSession]*heldInputState
	keyboardRefs  map[int]int
	gamepadRefs   map[gamepadKey]int
	kbd           KeyboardDevice
	gpd           GamepadDevice
	gamepadErr    error
	// devicesDone is closed once StartDevices has finished creating the
	// devices, and devicesErr is the keyboard's creation error.
	devicesDone   chan struct{}
	devicesErr    error
	keyboardDelay time.Duration
	gamepadDelay  time.Duration
	sequenceMu    syncutil.Mutex
	inputMu       syncutil.Mutex
}

// ErrGamepadDisabled reports that virtual gamepad support is switched off.
var ErrGamepadDisabled = errors.New("virtual gamepad is disabled")

// gamepadUnavailable explains why there is no gamepad to drive. A gamepad that
// was asked for but could not be created reports the reason it failed, rather
// than claiming it was never enabled.
func (l *InputManager) gamepadUnavailable() error {
	if l.gamepadErr != nil {
		return fmt.Errorf("virtual gamepad unavailable: %w", l.gamepadErr)
	}
	// Enabling it would not help where there is no backend to enable.
	if !platformHasGamepad && l.NewGamepad == nil {
		return fmt.Errorf("virtual gamepad unavailable: %w", ErrInputUnsupported)
	}
	return ErrGamepadDisabled
}

// InitDevices initializes keyboard and optionally gamepad based on config.
// gamepadEnabledByDefault controls the default when config doesn't specify.
func (l *InputManager) InitDevices(cfg *config.Instance, gamepadEnabledByDefault bool) error {
	l.StartDevices(cfg, gamepadEnabledByDefault)
	return l.WaitDevices()
}

// StartDevices begins creating the keyboard and, when enabled, the gamepad,
// and returns without waiting for them. Creating a Linux uinput device waits
// 200 ms for the system to register it, so both are created at once, and a
// platform can do other startup work before WaitDevices. Nothing may press
// input until WaitDevices has returned.
func (l *InputManager) StartDevices(cfg *config.Instance, gamepadEnabledByDefault bool) {
	newKbd := l.NewKeyboard
	if newKbd == nil {
		newKbd = newPlatformKeyboard
	}
	newGpd := l.NewGamepad
	if newGpd == nil {
		newGpd = newPlatformGamepad
	}

	l.keyboardDelay = DefaultInputDelay
	// Player input presses gamepad buttons without the virtual gamepad, so
	// the hold length cannot depend on it.
	l.gamepadDelay = DefaultInputDelay
	gamepadEnabled := cfg.VirtualGamepadEnabled(gamepadEnabledByDefault)
	cfg.RecordGamepadAtStart(gamepadEnabledByDefault, gamepadEnabled)

	done := make(chan struct{})
	l.devicesDone = done
	l.devicesErr = nil
	go func() {
		defer close(done)
		var gpd GamepadDevice
		var gpdErr error
		var wg sync.WaitGroup
		if gamepadEnabled {
			wg.Go(func() { gpd, gpdErr = newGpd() })
		}
		kbd, kbdErr := newKbd()
		wg.Wait()

		if kbdErr != nil {
			if gpd != nil {
				if err := gpd.Close(); err != nil {
					log.Warn().Err(err).Msg("error closing gamepad after keyboard creation failed")
				}
			}
			l.devicesErr = fmt.Errorf("failed to create keyboard: %w", kbdErr)
			return
		}

		l.inputMu.Lock()
		l.kbd = kbd
		l.gpd = gpd
		l.gamepadErr = gpdErr
		l.inputMu.Unlock()
		if gpdErr != nil {
			// The virtual gamepad is optional, and on Windows it needs a
			// driver installed separately from Core. Losing it must not stop
			// the service from starting, so the error is kept and reported by
			// the commands that actually need a gamepad.
			log.Warn().Err(gpdErr).Msg("virtual gamepad unavailable")
		}
		log.Debug().Msg("input devices initialized successfully")
	}()
}

// WaitDevices waits for the devices StartDevices began creating, and returns
// the error that stops the keyboard from existing. A gamepad that could not be
// created is not an error here; the commands that need it report it.
func (l *InputManager) WaitDevices() error {
	if l.devicesDone == nil {
		return nil
	}
	<-l.devicesDone
	return l.devicesErr
}

// CloseDevices releases all held input before closing keyboard and gamepad devices.
func (l *InputManager) CloseDevices() {
	// Devices still being created would be left open after the close.
	if err := l.WaitDevices(); err != nil {
		log.Debug().Err(err).Msg("input devices were not created")
	}
	l.closeInputDevices()
}

// KeyboardPress sends a keyboard key press.
func (l *InputManager) KeyboardPress(arg string) error {
	return l.pressKeyboardToken(arg)
}

// resolveHoldKeyCodes converts a key name (as it appears inside a sigil or hold
// token, without braces) to the keys to press, in press order. Shifted single
// chars (e.g. "M", "*") include Shift, and combos (e.g. "ctrl+c") include every
// member. Multi-char names get braces added before looking them up (e.g.
// "shift" → "{shift}").
func resolveHoldKeyCodes(name string) ([]int, error) {
	// Choose the form ParseKeyCombo expects.
	arg := name
	if len([]rune(name)) > 1 {
		arg = "{" + name + "}"
	}
	codes, _, err := keyboardmap.ParseKeyCombo(arg)
	if err != nil {
		return nil, fmt.Errorf("unknown key %q: %w", name, err)
	}
	return keyboardmap.ExpandShift(codes), nil
}

// resolveGamepadHoldCode converts a button name (as it appears inside a sigil
// or hold token, without braces) to a button code.
func resolveGamepadHoldCode(name string) (int, error) {
	arg := name
	if len([]rune(name)) > 1 {
		arg = "{" + name + "}"
	}
	code, ok := gamepadmap.ToGamepadCode(arg)
	if !ok {
		return 0, fmt.Errorf("unknown button: %s", name)
	}
	return code, nil
}

// parseMacroDuration is the local copy of the duration parser used by the core
// zapscript package. It accepts plain integers (milliseconds) and Go durations
// ("1s", "500ms", "1m30s").
func parseMacroDuration(s string) (time.Duration, error) {
	if ms, err := strconv.Atoi(s); err == nil {
		return time.Duration(ms) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	return d, nil
}

// KeyboardPressSequence sends a request-scoped key sequence. Explicit press
// tokens are always released before this method returns.
func (l *InputManager) KeyboardPressSequence(args []string, interKeyDelay time.Duration) error {
	return l.pressKeyboardSequence(args, interKeyDelay)
}

// GamepadPress sends a gamepad button press as player 1 where possible, and
// on the virtual gamepad otherwise.
func (l *InputManager) GamepadPress(name string) error {
	return l.pressGamepadToken(name)
}

// GamepadPressSequence sends a request-scoped gamepad sequence to target.
// Explicit press tokens are always released before this method returns.
func (l *InputManager) GamepadPressSequence(
	target platforms.GamepadTarget,
	args []string,
	interKeyDelay time.Duration,
) error {
	return l.pressGamepadSequence(target, args, interKeyDelay)
}

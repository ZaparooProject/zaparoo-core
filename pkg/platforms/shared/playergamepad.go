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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// PlayerGamepad presses buttons as one of the running game's players, without
// a device of its own, so no player slot is taken from a real controller.
// Codes are evdev button codes from gamepadmap; players start at 1.
//
// ButtonDown returns an error wrapping platforms.ErrPlayerInputUnavailable
// when the game cannot take the press right now, also wrapping
// platforms.ErrPlayerInputMenuOpen when that is because the platform's menu is
// open, and one wrapping platforms.ErrPlayerInputUnmapped when it has no input
// for the button.
type PlayerGamepad interface {
	Available() bool
	ButtonDown(player, code int) error
	ButtonUp(player, code int) error
}

// gamepadKey is one button on one gamepad target. Player 0 is the virtual
// gamepad; 1 and up press as that player through PlayerGamepad.
type gamepadKey struct {
	player int
	code   int
}

func (l *InputManager) playerGamepadAvailable() bool {
	return l.PlayerGamepad != nil && l.PlayerGamepad.Available()
}

// gamepadTargetReady reports why a sequence for target cannot press anything,
// or nil.
func (l *InputManager) gamepadTargetReady(target platforms.GamepadTarget) error {
	switch {
	case target > 0:
		if !l.playerGamepadAvailable() {
			return fmt.Errorf("player %d: %w", target, platforms.ErrPlayerInputUnsupported)
		}
		return nil
	case target == platforms.GamepadAuto && l.playerGamepadAvailable():
		return nil
	case l.gamepadDeviceEnabled():
		return nil
	default:
		return l.gamepadUnavailable()
	}
}

// gamepadTargetDownLocked presses code on the gamepad target picks and
// returns which one it used. pressed is false when nothing was pressed and
// so nothing needs releasing: an automatic press of a button the running
// game has no input for. The menu button opens the platform's menu rather
// than being a player's button, so it always goes to the virtual gamepad.
func (l *InputManager) gamepadTargetDownLocked(
	target platforms.GamepadTarget,
	code int,
) (key gamepadKey, pressed bool, err error) {
	virtual := gamepadKey{code: code}
	if target == platforms.GamepadVirtual || code == gamepadmap.ButtonMode {
		if err := l.gamepadDownLocked(virtual); err != nil {
			return gamepadKey{}, false, err
		}
		return virtual, true, nil
	}

	if target > 0 {
		if !l.playerGamepadAvailable() {
			return gamepadKey{}, false, fmt.Errorf("player %d: %w", target, platforms.ErrPlayerInputUnsupported)
		}
		key := gamepadKey{player: int(target), code: code}
		if err := l.gamepadDownLocked(key); err != nil {
			return gamepadKey{}, false, err
		}
		return key, true, nil
	}

	if l.playerGamepadAvailable() {
		key := gamepadKey{player: 1, code: code}
		err := l.gamepadDownLocked(key)
		switch {
		case err == nil:
			return key, true, nil
		case errors.Is(err, platforms.ErrPlayerInputUnmapped):
			// The virtual gamepad goes through the same mapping, so it
			// would press nothing either and only take a player slot.
			log.Info().Err(err).Int("button_code", code).Msg("gamepad button not pressed")
			return gamepadKey{}, false, nil
		case errors.Is(err, platforms.ErrPlayerInputUnavailable) &&
			!errors.Is(err, platforms.ErrPlayerInputMenuOpen):
			log.Debug().Err(err).Int("button_code", code).
				Msg("cannot press as player 1, using the virtual gamepad")
		default:
			// An open menu or an unanswered press is reported rather than
			// sent to the virtual gamepad, which would take a player slot and
			// could push a reconnecting controller off player 1.
			return gamepadKey{}, false, err
		}
	}
	if err := l.gamepadDownLocked(virtual); err != nil {
		return gamepadKey{}, false, err
	}
	return virtual, true, nil
}

// heldGamepadKey finds the press of code a session holds that a release for
// target refers to. An automatic release lets go of whichever target the
// automatic press went to.
func heldGamepadKey(held map[gamepadKey]struct{}, target platforms.GamepadTarget, code int) (gamepadKey, bool) {
	var candidates []gamepadKey
	switch {
	case target == platforms.GamepadVirtual || code == gamepadmap.ButtonMode:
		candidates = []gamepadKey{{code: code}}
	case target > 0:
		candidates = []gamepadKey{{player: int(target), code: code}}
	default:
		candidates = []gamepadKey{{player: 1, code: code}, {code: code}}
	}
	for _, key := range candidates {
		if _, ok := held[key]; ok {
			return key, true
		}
	}
	return gamepadKey{}, false
}

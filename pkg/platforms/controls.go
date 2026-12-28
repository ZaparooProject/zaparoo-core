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

package platforms

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// ControlArgSlot is the optional argument naming the save state slot for
// save_state and load_state.
const ControlArgSlot = "slot"

// ControlArgName and ControlArgMode are the arguments of the cheat control:
// the cheat to change, and whether to turn it on, off, toggle it, or clear
// every enabled cheat.
const (
	ControlArgName = "name"
	ControlArgMode = "mode"
)

// ControlArgPlayer is the optional argument of insert_coin naming the player
// the coin is for. It defaults to player 1.
const ControlArgPlayer = "player"

// CoinInserter is implemented by platforms with their own way to insert a coin
// in the running game, used when the launcher defines no insert_coin control.
type CoinInserter interface {
	InsertCoin(ctx context.Context, player int) error
}

var (
	// ErrControlUnavailable reports a control the launcher defines but the
	// running core or emulator cannot perform right now.
	ErrControlUnavailable = errors.New("control not available for the running media")
	// ErrInvalidControlArg reports a control argument the caller got wrong,
	// such as a save state slot out of range.
	ErrInvalidControlArg = errors.New("invalid control argument")
)

// ControlNames returns the sorted action names a launcher defines controls
// for, leaving out controls that report themselves unavailable.
func ControlNames(l *Launcher) []string {
	if l == nil || len(l.Controls) == 0 {
		return nil
	}
	names := make([]string, 0, len(l.Controls))
	for action, control := range l.Controls {
		if control.Available != nil && !control.Available() {
			continue
		}
		names = append(names, action)
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return names
}

// SlotArg reads the optional "slot" argument of params as a number in
// [minSlot, maxSlot]. An absent or empty argument selects minSlot.
func SlotArg(params ControlParams, minSlot, maxSlot int) (int, error) {
	raw := params.Args[ControlArgSlot]
	if raw == "" {
		return minSlot, nil
	}
	slot, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: slot %q must be a number", ErrInvalidControlArg, raw)
	}
	if slot < minSlot || slot > maxSlot {
		return 0, fmt.Errorf("%w: slot %d must be between %d and %d", ErrInvalidControlArg, slot, minSlot, maxSlot)
	}
	return slot, nil
}

// PlayerArg reads the optional "player" argument of params as a number in
// [1, maxPlayer]. An absent or empty argument selects player 1.
func PlayerArg(params ControlParams, maxPlayer int) (int, error) {
	raw := params.Args[ControlArgPlayer]
	if raw == "" {
		return 1, nil
	}
	player, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: player %q must be a number", ErrInvalidControlArg, raw)
	}
	if player < 1 || player > maxPlayer {
		return 0, fmt.Errorf("%w: player %d must be between 1 and %d", ErrInvalidControlArg, player, maxPlayer)
	}
	return player, nil
}

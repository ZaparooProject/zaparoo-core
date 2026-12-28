//go:build linux && !android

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

package mister

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// mainCommandInput presses buttons as one of the running core's players.
	mainCommandInput = "input"

	playerInputVersion = "1"

	// playerInputCoin is the button name cores and MRA files give the coin
	// input.
	playerInputCoin = "core:Coin"

	// playerInputTapGap follows a tap: Main holds a tapped button for 100 ms,
	// and a core needs it released for a while to see the next tap as a new
	// press.
	playerInputTapGap = 200 * time.Millisecond
)

var playerInputStatePath = filepath.Join(string(filepath.Separator), "tmp", "zaparoo_input_state")

// errMainMenuOpen reports a press refused because the MiSTer menu is open.
// The menu would swallow it, so it is never redirected elsewhere.
var errMainMenuOpen = fmt.Errorf("%w: %w", platforms.ErrPlayerInputUnavailable, platforms.ErrPlayerInputMenuOpen)

// mainPlayerButtons maps gamepad codes to Main's standard button names. Main
// presses them through the running core's default mapping, which is laid out
// by button position like Zaparoo's gamepad names.
var mainPlayerButtons = map[int]string{
	gamepadmap.ButtonEast:         "a",
	gamepadmap.ButtonSouth:        "b",
	gamepadmap.ButtonNorth:        "x",
	gamepadmap.ButtonWest:         "y",
	gamepadmap.ButtonBumperLeft:   "l",
	gamepadmap.ButtonBumperRight:  "r",
	gamepadmap.ButtonTriggerLeft:  "l2",
	gamepadmap.ButtonTriggerRight: "r2",
	gamepadmap.ButtonSelect:       "select",
	gamepadmap.ButtonStart:        "start",
	gamepadmap.ButtonDpadUp:       "up",
	gamepadmap.ButtonDpadDown:     "down",
	gamepadmap.ButtonDpadLeft:     "left",
	gamepadmap.ButtonDpadRight:    "right",
}

// mainPlayerInput presses buttons as one of the running core's players
// through the Zaparoo Main fork's zaparoo_input command. Main adds the press
// to that player's input like any controller assigned to the player, so no
// player slot is taken from a real controller. It implements
// shared.PlayerGamepad.
//
// Main answers every command in the one state file, so mu keeps one command
// between sending and reading its reply at a time; another command's reply
// would otherwise replace it before it is read.
type mainPlayerInput struct {
	fs           afero.Fs
	main         *mainCommands
	newNonce     func() (string, error)
	statePath    string
	mu           syncutil.Mutex
	pollInterval time.Duration
	replyTimeout time.Duration
}

func newMainPlayerInput(fs afero.Fs) *mainPlayerInput {
	return &mainPlayerInput{
		fs:           fs,
		main:         newMainCommands(fs),
		newNonce:     newPlayerInputNonce,
		statePath:    playerInputStatePath,
		pollInterval: 20 * time.Millisecond,
		replyTimeout: time.Second,
	}
}

// Available reports whether the running Main has the zaparoo_input command.
func (p *mainPlayerInput) Available() bool {
	return p.main.supports(mainCommandInput)
}

func (p *mainPlayerInput) ButtonDown(player, code int) error {
	name, err := mainPlayerButton(code)
	if err != nil {
		return err
	}
	return p.request(context.Background(), player, "down", name)
}

// ButtonUp does not wait for Main. Main takes commands in order, so the
// release lands after the press it ends, and Main accepts a release whatever
// state it is in.
func (p *mainPlayerInput) ButtonUp(player, code int) error {
	name, err := mainPlayerButton(code)
	if err != nil {
		return err
	}
	if err := checkPlayer(player); err != nil {
		return err
	}
	return p.post(player, "up", name)
}

// Tap presses button for Main's tap length and waits out the gap a core needs
// before the next tap of the same button.
func (p *mainPlayerInput) Tap(ctx context.Context, player int, button string) error {
	if err := p.request(ctx, player, "tap", button); err != nil {
		return err
	}
	timer := time.NewTimer(playerInputTapGap)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait between taps: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// ReleaseAll lets go of every button Main holds for Zaparoo, such as one a
// previous Core run pressed and never released.
func (p *mainPlayerInput) ReleaseAll() error {
	nonce, err := p.newNonce()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.main.send(mainCommandInput, nonce, "release")
}

func (p *mainPlayerInput) post(player int, action, button string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.postLocked(player, action, button)
}

func (p *mainPlayerInput) postLocked(player int, action, button string) error {
	nonce, err := p.newNonce()
	if err != nil {
		return err
	}
	return p.main.send(mainCommandInput, nonce, strconv.Itoa(player), action, button)
}

func (p *mainPlayerInput) request(ctx context.Context, player int, action, button string) error {
	if err := checkPlayer(player); err != nil {
		return err
	}
	if _, err := mainCommandArg(button); err != nil {
		return err
	}
	nonce, err := p.newNonce()
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	// A caller that has already given up, such as a launcher that stopped,
	// must not press anything.
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("player %d %s %s: %w", player, action, button, err)
	}
	if err = p.main.send(mainCommandInput, nonce, strconv.Itoa(player), action, button); err != nil {
		if errors.Is(err, errMainCommandUnsupported) {
			return fmt.Errorf("%w: %w", platforms.ErrPlayerInputUnsupported, err)
		}
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, p.replyTimeout)
	defer cancel()
	state, err := p.waitForReply(ctx, nonce)
	if err != nil {
		// Main may still act on the press after Core gave up on it, so a
		// press must not be left behind holding the button.
		if action == "down" {
			if upErr := p.postLocked(player, "up", button); upErr != nil {
				log.Warn().Err(upErr).Msg("release unconfirmed player input")
			}
		}
		return fmt.Errorf("player %d %s %s: no reply from MiSTer Main: %w", player, action, button, err)
	}
	return playerInputResult(state, player, button)
}

func playerInputResult(state string, player int, button string) error {
	switch state {
	case "ok":
		return nil
	case "osd":
		return errMainMenuOpen
	case "unavailable":
		return fmt.Errorf("%w: no core is taking player input", platforms.ErrPlayerInputUnavailable)
	case "unknown":
		return fmt.Errorf("%w: %s", platforms.ErrPlayerInputUnmapped, button)
	default:
		return fmt.Errorf("MiSTer Main refused player %d input %s: %s", player, button, state)
	}
}

func (p *mainPlayerInput) waitForReply(ctx context.Context, nonce string) (string, error) {
	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()
	for {
		if state, ok := p.readReply(nonce); ok {
			return state, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

// readReply reads Main's reply to the command sent with nonce, from its state
// file: "1 <pid> <state> <nonce>".
func (p *mainPlayerInput) readReply(nonce string) (string, bool) {
	contents, err := afero.ReadFile(p.fs, p.statePath)
	if err != nil {
		return "", false
	}
	fields := strings.Fields(string(contents))
	if len(fields) != 4 || fields[0] != playerInputVersion || fields[3] != nonce {
		return "", false
	}
	return fields[2], true
}

func mainPlayerButton(code int) (string, error) {
	name, ok := mainPlayerButtons[code]
	if !ok {
		return "", fmt.Errorf("%w: gamepad button %d", platforms.ErrPlayerInputUnmapped, code)
	}
	return name, nil
}

func checkPlayer(player int) error {
	if player < 1 || player > platforms.MaxGamepadPlayer {
		return fmt.Errorf("%w: player %d must be 1 to %d",
			platforms.ErrInvalidGamepadPlayer, player, platforms.MaxGamepadPlayer)
	}
	return nil
}

func newPlayerInputNonce() (string, error) {
	var value [8]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate player input nonce: %w", err)
	}
	return hex.EncodeToString(value[:]), nil
}

// insertCoin inserts a coin for player through Main's player input, by the
// core's own button name. A core with no Coin button, or no core taking input
// at all, gets the arcade keyboard coin key instead: 5 for player 1 to 8 for
// player 4, which cores with a keyboard decoder of their own understand.
func insertCoin(
	ctx context.Context,
	input *mainPlayerInput,
	keyboardPress func(string) error,
	player int,
) error {
	if err := checkPlayer(player); err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrInvalidControlArg, err)
	}
	if input != nil && input.Available() {
		err := input.Tap(ctx, player, playerInputCoin)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, errMainMenuOpen):
			return fmt.Errorf("insert coin: %w", err)
		case errors.Is(err, platforms.ErrPlayerInputUnavailable),
			errors.Is(err, platforms.ErrPlayerInputUnmapped),
			errors.Is(err, platforms.ErrPlayerInputUnsupported):
			log.Debug().Err(err).Int("player", player).Msg("coin button not pressed, using the keyboard")
		default:
			return fmt.Errorf("insert coin: %w", err)
		}
	}

	const keyboardCoinPlayers = 4
	if player > keyboardCoinPlayers {
		return fmt.Errorf("insert coin: no coin key for player %d: %w", player, platforms.ErrControlUnavailable)
	}
	if err := keyboardPress(strconv.Itoa(4 + player)); err != nil {
		return fmt.Errorf("insert coin: %w", err)
	}
	return nil
}

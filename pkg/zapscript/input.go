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

package zapscript

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/inputmacro"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/keyboardmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
)

var (
	ErrInputNotAllowed = errors.New("input key not allowed")
	ErrInputBlocked    = errors.New("input key blocked")
)

var defaultDesktopBlockList = []string{
	// Linux: TTY switching
	"{ctrl+alt+f1}", "{ctrl+alt+f2}", "{ctrl+alt+f3}", "{ctrl+alt+f4}",
	"{ctrl+alt+f5}", "{ctrl+alt+f6}", "{ctrl+alt+f7}",
	// Linux: system/shell access
	"{ctrl+alt+delete}", "{ctrl+alt+t}", "{alt+sysrq}", "{super}", "{meta}",
	// Windows: close application
	"{alt+f4}",
	// macOS: launcher/quit
	"{cmd+space}", "{cmd+q}",
}

func defaultInputMode(platformID string) string {
	switch platformID {
	case platformids.Mister, platformids.Mistex, platformids.Batocera,
		platformids.Recalbox, platformids.LibreELEC, platformids.RetroPie,
		platformids.ReplayOS, platformids.Knulli, platformids.ROCKNIX,
		platformids.AmberELEC, platformids.ArkOS, platformids.MuOS,
		platformids.Lakka:
		return config.InputModeUnrestricted
	default:
		return config.InputModeCombos
	}
}

func isDesktopPlatform(platformID string) bool {
	switch platformID {
	case platformids.Linux, platformids.Windows, platformids.Mac,
		platformids.SteamOS, platformids.ChimeraOS, platformids.Bazzite,
		platformids.Armada, platformids.Sim:
		return true
	default:
		return false
	}
}

// isSpecialKey returns true for braced keys with more than one inner character
// (e.g. {f1}, {enter}, {ctrl+q}). Single chars like "a" and "{a}" return false.
func isSpecialKey(key string) bool {
	if len(key) < 4 || key[0] != '{' || key[len(key)-1] != '}' {
		return false
	}
	inner := key[1 : len(key)-1]
	return len(inner) > 1
}

func isKeyInList(key string, list []string) bool {
	for _, item := range list {
		if strings.EqualFold(key, item) {
			return true
		}
	}
	return false
}

// sameSideModifier folds right-hand modifiers onto their left-hand codes, so
// a block list entry naming one side covers both.
var sameSideModifier = map[int]int{
	97:  29,  // rctrl -> ctrl
	54:  42,  // rshift -> shift
	100: 56,  // ralt -> alt
	126: 125, // rmeta -> meta
}

// foldKeyNameCase lowercases the named keys in a braced key or combo, so
// {CTRL+Q} reads as {ctrl+q}. Single characters keep their case: an upper-case
// letter presses Shift, so {ctrl+M} is a different combo from {ctrl+m}.
func foldKeyNameCase(key string) string {
	if len(key) < 2 || key[0] != '{' || key[len(key)-1] != '}' {
		return key
	}
	parts := strings.Split(key[1:len(key)-1], "+")
	for i, part := range parts {
		if len(part) > 1 {
			parts[i] = strings.ToLower(part)
		}
	}
	return "{" + strings.Join(parts, "+") + "}"
}

// physicalKeys resolves a key or combo to the set of physical keys it presses,
// so aliases ({win}, {lwin}, {super}) and either-side modifiers compare equal.
func physicalKeys(key string) (map[int]struct{}, bool) {
	codes, _, err := keyboardmap.ParseKeyCombo(foldKeyNameCase(key))
	if err != nil {
		return nil, false
	}
	set := make(map[int]struct{}, len(codes)+1)
	for _, code := range keyboardmap.ExpandShift(codes) {
		if left, ok := sameSideModifier[code]; ok {
			code = left
		}
		set[code] = struct{}{}
	}
	return set, true
}

// isKeyBlocked matches a keyboard key against the block list by the keys it
// presses, not by how it is spelled. An entry for a combo blocks that exact
// combo under any alias; an entry for a single key also blocks every combo that
// includes it, so blocking {super} blocks {win+r}. A key or entry that names no
// keyboard key falls back to comparing names.
func isKeyBlocked(key string, list []string) bool {
	pressed, keyParsed := physicalKeys(key)
	for _, item := range list {
		blocked, itemParsed := physicalKeys(item)
		if !keyParsed || !itemParsed {
			if strings.EqualFold(key, item) {
				return true
			}
			continue
		}
		if len(blocked) == 1 {
			for code := range blocked {
				if _, hit := pressed[code]; hit {
					return true
				}
			}
			continue
		}
		if maps.Equal(blocked, pressed) {
			return true
		}
	}
	return false
}

// checkInputKey returns an error if the key is not permitted under the current
// input config. Precedence: allow list → block list → mode check.
//
// Control tokens are unwrapped to the key they act on before any check, so
// wrapping a key in a press, release, or hold macro cannot slip it past the
// lists or the mode.
func checkInputKey(cfg *config.Instance, platformID, key string) error {
	return checkInput(cfg, platformID, key, isKeyBlocked)
}

// checkGamepadButton is checkInputKey for a gamepad button. A button name such
// as A is not the keyboard's Shift+A, so the block list matches it by name.
func checkGamepadButton(cfg *config.Instance, platformID, button string) error {
	return checkInput(cfg, platformID, button, isKeyInList)
}

func checkInput(cfg *config.Instance, platformID, key string, blocked func(string, []string) bool) error {
	key, named := inputmacro.KeyForToken(key)
	if !named {
		// Delay tokens carry a duration rather than a key.
		return nil
	}

	settled, err := checkInputKeyLists(cfg, platformID, key, blocked)
	if err != nil {
		return err
	}
	if settled {
		return nil
	}

	return checkInputKeyMode(cfg, platformID, key)
}

// CheckAPIInputKey applies the allow and block lists to a key arriving over the
// API. It deliberately skips the mode check that checkInputKey ends with:
// desktop platforms default to combos mode, which rejects plain characters, and
// the API carries the app's on-screen keyboard where typing text is the point.
//
// Both lists are the same [zapscript.input] allow and block config the
// ZapScript path uses, so clearing one clears it everywhere.
func CheckAPIInputKey(cfg *config.Instance, platformID, key string) error {
	return checkAPIInput(cfg, platformID, key, isKeyBlocked)
}

// CheckAPIGamepadButton is CheckAPIInputKey for a gamepad button, matched
// against the block list by name rather than as a keyboard key.
func CheckAPIGamepadButton(cfg *config.Instance, platformID, button string) error {
	return checkAPIInput(cfg, platformID, button, isKeyInList)
}

func checkAPIInput(cfg *config.Instance, platformID, key string, blocked func(string, []string) bool) error {
	key, named := inputmacro.KeyForToken(key)
	if !named {
		return nil
	}
	_, err := checkInputKeyLists(cfg, platformID, key, blocked)
	return err
}

// checkInputKeyLists applies the allow list then the block list, using blocked
// to match the block list. A matched allow list entry settles the question and
// no further check should run.
func checkInputKeyLists(
	cfg *config.Instance,
	platformID, key string,
	blocked func(string, []string) bool,
) (settled bool, err error) {
	// 1. Strict allow mode — overrides everything
	allowList := cfg.InputAllowList()
	if len(allowList) > 0 {
		if !isKeyInList(key, allowList) {
			return false, fmt.Errorf("%w: %s", ErrInputNotAllowed, key)
		}
		return true, nil
	}

	// 2. Block list check — nil means not configured (use defaults),
	// empty slice means explicitly cleared (block = [])
	blockList := cfg.InputBlockList()
	if blockList == nil && isDesktopPlatform(platformID) {
		blockList = defaultDesktopBlockList
	}
	if blocked(key, blockList) {
		return false, fmt.Errorf("%w: %s", ErrInputBlocked, key)
	}

	return false, nil
}

func checkInputKeyMode(cfg *config.Instance, platformID, key string) error {
	// 3. Mode check
	mode := cfg.InputMode(defaultInputMode(platformID))
	switch mode {
	case config.InputModeCombos:
		if !isSpecialKey(key) {
			return fmt.Errorf("%w: %s", ErrInputNotAllowed, key)
		}
		return nil
	case config.InputModeUnrestricted:
		return nil
	default:
		log.Warn().Str("mode", mode).Msg("unknown input mode, defaulting to combos")
		if !isSpecialKey(key) {
			return fmt.Errorf("%w: %s", ErrInputNotAllowed, key)
		}
		return nil
	}
}

// DEPRECATED
//
//nolint:gocritic // single-use parameter in command handler
func cmdKey(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if env.Unsafe {
		return platforms.CmdResult{}, ErrRemoteSource
	}
	if len(env.Cmd.Args) != 1 {
		return platforms.CmdResult{}, ErrArgCount
	}
	legacyCode, err := strconv.Atoi(env.Cmd.Args[0])
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("invalid legacy key code: %s", env.Cmd.Args[0])
	}
	code := keyboardmap.GetLegacyKey(legacyCode)
	if code == "" {
		return platforms.CmdResult{}, fmt.Errorf("invalid legacy key code: %s", env.Cmd.Args[0])
	}
	if err := checkInputKey(env.Cfg, pl.ID(), code); err != nil {
		return platforms.CmdResult{}, err
	}
	if err := pl.KeyboardPress(code); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("failed to press keyboard key: %w", err)
	}
	return platforms.CmdResult{}, nil
}

const defaultInterKeyDelay = 100 * time.Millisecond

// keyboardSequencer is an optional interface platforms may implement to handle a
// whole key sequence at once. Implementations get shift-batching, inline token
// interpretation (delay/hold/sigils), and sequence-scoped release-all;
// the per-key fallback loop is used otherwise.
type keyboardSequencer interface {
	KeyboardPressSequence(args []string, interKeyDelay time.Duration) error
}

type gamepadSequencer interface {
	GamepadPressSequence(target platforms.GamepadTarget, args []string, interKeyDelay time.Duration) error
}

// PressKeyboardSequence is shared between ZapScript commands and API handlers.
// interKeyDelay sets the gap between consecutive key presses; pass 0 to use
// the default (100 ms). If the platform implements keyboardSequencer, the full
// args slice is handed off; otherwise falls back to pressing each key
// individually.
func PressKeyboardSequence(pl platforms.Platform, args []string, interKeyDelay time.Duration) error {
	if interKeyDelay == 0 {
		interKeyDelay = defaultInterKeyDelay
	}
	if ks, ok := pl.(keyboardSequencer); ok {
		if err := ks.KeyboardPressSequence(args, interKeyDelay); err != nil {
			return fmt.Errorf("keyboard sequence: %w", err)
		}
		return nil
	}
	for _, name := range args {
		if err := pl.KeyboardPress(name); err != nil {
			return fmt.Errorf("failed to press keyboard key '%s': %w", name, err)
		}
		time.Sleep(interKeyDelay)
	}
	return nil
}

// PressGamepadSequence is shared between ZapScript commands and API handlers.
// target picks the player the buttons are pressed as, or the virtual gamepad.
// interKeyDelay sets the gap between button presses; pass 0 to use the
// default.
func PressGamepadSequence(
	pl platforms.Platform,
	target platforms.GamepadTarget,
	args []string,
	interKeyDelay time.Duration,
) error {
	if interKeyDelay == 0 {
		interKeyDelay = defaultInterKeyDelay
	}
	if gs, ok := pl.(gamepadSequencer); ok {
		if err := gs.GamepadPressSequence(target, args, interKeyDelay); err != nil {
			return fmt.Errorf("gamepad sequence: %w", err)
		}
		return nil
	}
	// Without a sequencer the platform has only its virtual gamepad.
	if target > 0 {
		return fmt.Errorf("player %d: %w", target, platforms.ErrPlayerInputUnsupported)
	}
	for _, name := range args {
		if err := pl.GamepadPress(name); err != nil {
			return fmt.Errorf("failed to press gamepad button '%s': %w", name, err)
		}
		time.Sleep(interKeyDelay)
	}
	return nil
}

// parseSpeedArg reads the optional ?speed= advanced arg and converts it to a
// time.Duration using parseMacroDuration. Returns 0 (use default) if unset.
//
//nolint:gocritic // single-use parameter in command handler
func parseSpeedArg(env platforms.CmdEnv) time.Duration {
	s := env.Cmd.AdvArgs.Get(zapscript.KeySpeed)
	if s == "" {
		return 0
	}
	d, err := parseMacroDuration(s)
	if err != nil {
		log.Warn().Str("speed", s).Err(err).Msg("invalid speed arg, using default")
		return 0
	}
	return d
}

//nolint:gocritic // single-use parameter in command handler
func cmdKeyboard(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if env.Unsafe {
		return platforms.CmdResult{}, ErrRemoteSource
	}

	for _, key := range env.Cmd.Args {
		if err := checkInputKey(env.Cfg, pl.ID(), key); err != nil {
			return platforms.CmdResult{}, err
		}
	}

	log.Info().Int("key_count", len(env.Cmd.Args)).Msg("keyboard input")

	if err := PressKeyboardSequence(pl, env.Cmd.Args, parseSpeedArg(env)); err != nil {
		return platforms.CmdResult{}, err
	}

	return platforms.CmdResult{}, nil
}

//nolint:gocritic // single-use parameter in command handler
func cmdGamepad(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if env.Unsafe {
		return platforms.CmdResult{}, ErrRemoteSource
	}

	for _, btn := range env.Cmd.Args {
		if err := checkGamepadButton(env.Cfg, pl.ID(), btn); err != nil {
			return platforms.CmdResult{}, err
		}
	}

	target, err := platforms.ParseGamepadTarget(env.Cmd.AdvArgs.Get(zapscript.KeyPlayer))
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("gamepad input: %w", err)
	}

	log.Info().Int("button_count", len(env.Cmd.Args)).Int("target", int(target)).Msg("gamepad input")

	if err := PressGamepadSequence(pl, target, env.Cmd.Args, parseSpeedArg(env)); err != nil {
		return platforms.CmdResult{}, err
	}

	return platforms.CmdResult{}, nil
}

//nolint:gocritic // single-use parameter in command handler
func cmdInputText(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if env.Unsafe {
		return platforms.CmdResult{}, ErrRemoteSource
	}

	for _, key := range env.Cmd.Args {
		if err := checkInputKey(env.Cfg, pl.ID(), key); err != nil {
			return platforms.CmdResult{}, err
		}
	}

	log.Info().Int("char_count", len(env.Cmd.Args)).Msg("text input")

	if err := PressKeyboardSequence(pl, env.Cmd.Args, 0); err != nil {
		return platforms.CmdResult{}, err
	}

	return platforms.CmdResult{}, nil
}

// coinGap separates consecutive coins, so a game sees each as its own press.
const coinGap = 100 * time.Millisecond

//nolint:gocritic // single-use parameter in command handler
func insertCoin(
	pl platforms.Platform,
	env platforms.CmdEnv,
	player int,
	key string,
) (platforms.CmdResult, error) {
	const maxAmount = 99

	var amount int

	if len(env.Cmd.Args) == 0 || env.Cmd.Args[0] == "" {
		amount = 1
	} else {
		var err error
		amount, err = strconv.Atoi(env.Cmd.Args[0])
		if err != nil {
			return platforms.CmdResult{}, fmt.Errorf("invalid amount '%s': %w", env.Cmd.Args[0], err)
		}
		if amount < 0 || amount > maxAmount {
			return platforms.CmdResult{}, fmt.Errorf(
				"invalid amount '%s': must be between 0 and %d",
				env.Cmd.Args[0],
				maxAmount,
			)
		}
	}
	if amount == 0 {
		return platforms.CmdResult{}, nil
	}

	coin := coinInserter(pl, &env, player, key)
	ctx := env.LauncherCtx
	if ctx == nil {
		ctx = context.Background()
	}
	for i := range amount {
		if i > 0 {
			if err := sleepContext(ctx, coinGap); err != nil {
				return platforms.CmdResult{}, err
			}
		}
		if err := coin(ctx); err != nil {
			return platforms.CmdResult{}, fmt.Errorf("insert coin %d of %d for player %d: %w", i+1, amount, player, err)
		}
	}

	return platforms.CmdResult{}, nil
}

// coinInserter picks how a coin goes in: the running launcher's insert_coin
// control, then the platform's own way, then the arcade keyboard coin key.
// Inside a control script the launcher's control is skipped, so an
// insert_coin control that runs input.coinpN does not call itself.
func coinInserter(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	player int,
	key string,
) func(context.Context) error {
	if env.Source != tokens.SourceControl {
		if control, ok := activeLauncherControl(env, platforms.ControlInsertCoin); ok {
			params := platforms.ControlParams{
				Args: map[string]string{platforms.ControlArgPlayer: strconv.Itoa(player)},
			}
			return func(context.Context) error {
				return runLauncherControl(pl, env, control, params)
			}
		}
	}
	if coins, ok := pl.(platforms.CoinInserter); ok {
		return func(ctx context.Context) error {
			return coins.InsertCoin(ctx, player)
		}
	}
	return func(context.Context) error {
		if err := pl.KeyboardPress(key); err != nil {
			return fmt.Errorf("press coin key %s: %w", key, err)
		}
		return nil
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("canceled: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

//nolint:gocritic // single-use parameter in command handler
func cmdCoinP1(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	log.Info().Msgf("inserting coin for player 1: %v", env.Cmd.Args)
	return insertCoin(pl, env, 1, "5")
}

//nolint:gocritic // single-use parameter in command handler
func cmdCoinP2(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	log.Info().Msgf("inserting coin for player 2: %v", env.Cmd.Args)
	return insertCoin(pl, env, 2, "6")
}

//nolint:gocritic // single-use parameter in command handler
func cmdCoinP3(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	log.Info().Msgf("inserting coin for player 3: %v", env.Cmd.Args)
	return insertCoin(pl, env, 3, "7")
}

//nolint:gocritic // single-use parameter in command handler
func cmdCoinP4(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	log.Info().Msgf("inserting coin for player 4: %v", env.Cmd.Args)
	return insertCoin(pl, env, 4, "8")
}

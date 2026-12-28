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
	"fmt"
	"strings"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/boolutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// IsMemoryCommand reports whether a command only works on the card's memory.
// Such commands have no effect outside it, so pending memory waits for the
// next command that does before it is written.
func IsMemoryCommand(name string) bool {
	switch name {
	case zapscript.ZapScriptCmdMemorySet,
		zapscript.ZapScriptCmdMemoryAdd,
		zapscript.ZapScriptCmdMemoryClear,
		zapscript.ZapScriptCmdWhen:
		return true
	default:
		return false
	}
}

// UsesCardMemory reports whether a command changes the card's memory: one of
// the memory commands, or any command marked ?credits.
func UsesCardMemory(cmd *zapscript.Command) bool {
	switch cmd.Name {
	case zapscript.ZapScriptCmdMemorySet, zapscript.ZapScriptCmdMemoryAdd, zapscript.ZapScriptCmdMemoryClear:
		return true
	}
	return HasCredits(cmd)
}

// HasCredits reports whether a command is marked ?credits.
func HasCredits(cmd *zapscript.Command) bool {
	_, ok := cmd.AdvArgs.Raw()[string(zapscript.KeyCredits)]
	return ok
}

// takeCredit pays for a command marked ?credits: one credit comes off the
// card's memory and is written to the card before the command runs, so an
// effect never happens that the card has not paid for.
func takeCredit(cmd *zapscript.Command, untrusted bool, opts *RunCommandOptions) error {
	if !HasCredits(cmd) {
		return nil
	}
	if err := opts.CardMemory.TakeCredit(untrusted); err != nil {
		return fmt.Errorf("take credit: %w", err)
	}
	if opts.WriteCardMemory == nil {
		return nil
	}
	if err := opts.WriteCardMemory(); err != nil {
		return fmt.Errorf("take credit: %w", err)
	}
	return nil
}

// checkBeforePaying runs the checks a paid command would fail after taking
// its credit, so the card keeps the credit when the command would be
// refused. A launch is checked before the run starts, so only commands whose
// effect is decided later need checking here.
//
//nolint:gocritic // the command is read, not changed
func checkBeforePaying(
	pl platforms.Platform,
	cfg *config.Instance,
	cmd *zapscript.Command,
	source string,
	totalCmds int,
	opts *RunCommandOptions,
) error {
	if cmd.Name != zapscript.ZapScriptCmdPlaytimeExtend {
		return nil
	}
	env := platforms.CmdEnv{
		Cmd:           *cmd,
		Cfg:           cfg,
		Launchers:     &platforms.LauncherSnapshot{},
		Source:        source,
		TotalCommands: totalCmds,
	}
	req, err := parsePlaytimeExtend(pl, &env)
	if err != nil {
		return err
	}
	if opts.CheckPlaytimeGrant == nil {
		return nil
	}
	if err := opts.CheckPlaytimeGrant(req); err != nil {
		return fmt.Errorf("playtime extension refused: %w", err)
	}
	return nil
}

// cmdMemorySet stores a value in the card's memory, creating the key if it is
// missing: **memory.set:key=value. The value is read the way a value in the
// card's memory item is, and may be an expression.
//
//nolint:gocritic // single-use parameter in command handler
func cmdMemorySet(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	var args zapscript.GlobalArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}
	if len(env.Cmd.Args) == 0 {
		return platforms.CmdResult{}, ErrRequiredArgs
	}
	// The parser splits arguments at commas, which a value such as a list
	// holds, so the arguments are joined back into the one they were.
	key, raw, ok := strings.Cut(strings.Join(env.Cmd.Args, ","), "=")
	key = strings.TrimSpace(key)
	if !ok || key == "" {
		return platforms.CmdResult{}, fmt.Errorf("%w: want key=value", ErrInvalidArguments)
	}
	value, err := zapscript.ParseMemoryValue(raw)
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	if err := env.CardMemory.Set(key, value, env.Unsafe); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("memory.set: %w", err)
	}
	return platforms.CmdResult{}, nil
}

// cmdMemoryAdd adds a number to a number in the card's memory:
// **memory.add:key,n. A negative n subtracts.
//
//nolint:gocritic // single-use parameter in command handler
func cmdMemoryAdd(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	var args zapscript.GlobalArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}
	if len(env.Cmd.Args) != 2 {
		return platforms.CmdResult{}, ErrArgCount
	}
	key := strings.TrimSpace(env.Cmd.Args[0])
	n, err := zapscript.ParseMemoryValue(env.Cmd.Args[1])
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	switch n.(type) {
	case int64, float64:
	default:
		return platforms.CmdResult{}, fmt.Errorf("%w: amount must be a number", ErrInvalidArguments)
	}
	if err := env.CardMemory.Add(key, n, env.Unsafe); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("memory.add: %w", err)
	}
	return platforms.CmdResult{}, nil
}

// cmdMemoryClear removes a key from the card's memory: **memory.clear:key.
//
//nolint:gocritic // single-use parameter in command handler
func cmdMemoryClear(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	var args zapscript.GlobalArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}
	if len(env.Cmd.Args) != 1 {
		return platforms.CmdResult{}, ErrArgCount
	}
	if err := env.CardMemory.Clear(strings.TrimSpace(env.Cmd.Args[0]), env.Unsafe); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("memory.clear: %w", err)
	}
	return platforms.CmdResult{}, nil
}

// cmdWhen ends the run quietly when its argument is false: **when:[[expr]].
// The commands after it are skipped, and the run still succeeds.
//
//nolint:gocritic // single-use parameter in command handler
func cmdWhen(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	var args zapscript.GlobalArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}
	if len(env.Cmd.Args) != 1 {
		return platforms.CmdResult{}, ErrArgCount
	}
	if boolutil.IsTruthy(env.Cmd.Args[0]) {
		return platforms.CmdResult{}, nil
	}
	log.Info().Msg("when is false, ending the run")
	return platforms.CmdResult{EndRun: true}, nil
}

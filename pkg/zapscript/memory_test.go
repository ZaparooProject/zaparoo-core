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
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const memoryCardText = "**echo:x||$n=1 $s=\"a\""

func parseCmd(t *testing.T, text string) zapscript.Command {
	t.Helper()
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	require.NotEmpty(t, script.Cmds)
	return script.Cmds[0]
}

func cardMemory(t *testing.T) *cardmemory.Memory {
	t.Helper()
	script, err := zapscript.NewParser(memoryCardText).ParseScript()
	require.NoError(t, err)
	return cardmemory.New(memoryCardText, script.Memory, nil)
}

func memoryEnv(t *testing.T, text string, mem *cardmemory.Memory) (*mocks.MockPlatform, platforms.CmdEnv) {
	t.Helper()
	cfg := &config.Instance{}
	pl := mocks.NewMockPlatform()
	pl.On("Launchers", cfg).Return([]platforms.Launcher{}).Maybe()
	return pl, platforms.CmdEnv{Cmd: parseCmd(t, text), Cfg: cfg, CardMemory: mem}
}

func memoryValue(t *testing.T, mem *cardmemory.Memory, key string) any {
	t.Helper()
	v, ok := mem.Values().Get(key)
	require.True(t, ok, key)
	return v
}

func TestCmdMemorySetJoinsAListValue(t *testing.T) {
	t.Parallel()
	mem := cardMemory(t)
	pl, env := memoryEnv(t, "**memory.set:l=[1,2]", mem)

	_, err := cmdMemorySet(pl, env)
	require.NoError(t, err)
	assert.Equal(t, []any{int64(1), int64(2)}, memoryValue(t, mem, "l"))
	assert.True(t, mem.Pending())
}

func TestCmdMemorySetArgErrors(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"**memory.set:novalue", "**memory.set:=1"} {
		pl, env := memoryEnv(t, text, cardMemory(t))
		_, err := cmdMemorySet(pl, env)
		require.ErrorIs(t, err, ErrInvalidArguments, text)
	}
	pl, env := memoryEnv(t, "**memory.set", cardMemory(t))
	_, err := cmdMemorySet(pl, env)
	require.ErrorIs(t, err, ErrRequiredArgs)
}

func TestCmdMemoryUntrustedFails(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"**memory.set:a=1", "**memory.add:n,1", "**memory.clear:n"} {
		mem := cardMemory(t)
		pl, env := memoryEnv(t, text, mem)
		env.Unsafe = true
		cmd, ok := lookupCmd(env.Cmd.Name)
		require.True(t, ok, text)
		_, err := cmd(pl, env)
		require.ErrorIs(t, err, cardmemory.ErrUntrusted, text)
		assert.False(t, mem.Pending(), text)
	}
}

func TestCmdMemoryAdd(t *testing.T) {
	t.Parallel()
	mem := cardMemory(t)
	pl, env := memoryEnv(t, "**memory.add:n,-3", mem)
	_, err := cmdMemoryAdd(pl, env)
	require.NoError(t, err)
	assert.Equal(t, int64(-2), memoryValue(t, mem, "n"))

	for text, want := range map[string]error{
		"**memory.add:n":         ErrArgCount,
		"**memory.add:n,\"x\"":   ErrInvalidArguments,
		"**memory.add:s,1":       cardmemory.ErrNotNumber,
		"**memory.add:missing,1": cardmemory.ErrMissingKey,
	} {
		pl, env := memoryEnv(t, text, cardMemory(t))
		_, err := cmdMemoryAdd(pl, env)
		require.ErrorIs(t, err, want, text)
	}
}

func TestCmdMemoryClear(t *testing.T) {
	t.Parallel()
	mem := cardMemory(t)
	pl, env := memoryEnv(t, "**memory.clear:n", mem)
	_, err := cmdMemoryClear(pl, env)
	require.NoError(t, err)
	_, ok := mem.Values().Get("n")
	assert.False(t, ok)

	pl, env = memoryEnv(t, "**memory.clear:a,b", cardMemory(t))
	_, err = cmdMemoryClear(pl, env)
	require.ErrorIs(t, err, ErrArgCount)
}

func TestCmdWhen(t *testing.T) {
	t.Parallel()
	for text, end := range map[string]bool{
		"**when:true":  false,
		"**when:yes":   false,
		"**when:false": true,
	} {
		pl, env := memoryEnv(t, text, nil)
		result, err := cmdWhen(pl, env)
		require.NoError(t, err, text)
		assert.Equal(t, end, result.EndRun, text)
	}
	pl, env := memoryEnv(t, "**when:a,b", nil)
	_, err := cmdWhen(pl, env)
	require.ErrorIs(t, err, ErrArgCount)
}

func TestUsesCardMemory(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"**memory.set:a=1":       true,
		"**memory.add:a,1":       true,
		"**memory.clear:a":       true,
		"**input.coinp1?credits": true,
		"**when:true":            false,
		"**input.coinp1":         false,
	} {
		cmd := parseCmd(t, text)
		assert.Equal(t, want, UsesCardMemory(&cmd), text)
	}
	assert.True(t, IsMemoryCommand(zapscript.ZapScriptCmdWhen))
	assert.True(t, IsMemoryCommand(zapscript.ZapScriptCmdMemoryClear))
	assert.False(t, IsMemoryCommand(zapscript.ZapScriptCmdDelay))
}

func TestTakeCreditWritesBeforeTheCommand(t *testing.T) {
	t.Parallel()
	text := "**input.coinp1?credits||$credits=1"
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	mem := cardmemory.New(text, script.Memory, nil)

	writes := 0
	opts := &RunCommandOptions{CardMemory: mem, WriteCardMemory: func() error {
		writes++
		return nil
	}}
	cmd := script.Cmds[0]
	require.NoError(t, takeCredit(&cmd, false, opts))
	assert.Equal(t, 1, writes)
	assert.Equal(t, int64(0), memoryValue(t, mem, "credits"))

	require.ErrorIs(t, takeCredit(&cmd, false, opts), cardmemory.ErrNoCredits)
	assert.Equal(t, 1, writes)

	failing := cardmemory.New(text, script.Memory, nil)
	opts = &RunCommandOptions{CardMemory: failing, WriteCardMemory: func() error {
		return cardmemory.ErrWrite
	}}
	require.ErrorIs(t, takeCredit(&cmd, false, opts), cardmemory.ErrWrite)

	plain := parseCmd(t, "**input.coinp1")
	require.NoError(t, takeCredit(&plain, false, &RunCommandOptions{
		WriteCardMemory: func() error { return errors.New("must not write") },
	}))
}

func TestRunCommand_RefusedCommandKeepsItsCredit(t *testing.T) {
	t.Parallel()
	text := "**stop?credits||$credits=1"
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	mem := cardmemory.New(text, script.Memory, nil)
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML("[zapscript]\nblock_commands = [\"stop\"]"))

	_, err = RunCommand(
		context.Background(), mocks.NewMockPlatform(), cfg, playlists.PlaylistController{},
		tokens.Token{}, script.Cmds[0], 1, 0, nil,
		&RunCommandOptions{
			CardMemory:    mem,
			BeforeCommand: func() error { return errors.New("must not be prepared") },
		},
		&zapscript.ArgExprEnv{},
	)

	require.ErrorIs(t, err, ErrCommandBlocked)
	assert.Equal(t, int64(1), memoryValue(t, mem, "credits"))
}

func TestGetExprEnvNow(t *testing.T) {
	t.Parallel()
	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("test")
	st, _ := state.NewState(pl, "test-boot-uuid")

	before := time.Now().Unix()
	env := GetExprEnv(pl, &config.Instance{}, st, nil, nil)
	after := time.Now().Unix()

	assert.GreaterOrEqual(t, env.Now, before)
	assert.LessOrEqual(t, env.Now, after)
	assert.NotNil(t, env.Memory)
	assert.Empty(t, env.Memory)
}

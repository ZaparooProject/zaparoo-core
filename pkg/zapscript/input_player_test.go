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

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gamepadPlayerEnv(player string) platforms.CmdEnv {
	adv := map[string]string{"speed": "1ns"}
	if player != "" {
		adv[string(gozapscript.KeyPlayer)] = player
	}
	return platforms.CmdEnv{
		Cmd: gozapscript.Command{
			Name:    gozapscript.ZapScriptCmdInputGamepad,
			Args:    []string{"{start}"},
			AdvArgs: gozapscript.NewAdvArgs(adv),
		},
		Cfg: &config.Instance{},
	}
}

func TestCmdGamepad_PlayerArg(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		player string
		want   platforms.GamepadTarget
	}{
		{player: "", want: platforms.GamepadAuto},
		{player: "2", want: 2},
		{player: "virtual", want: platforms.GamepadVirtual},
	} {
		t.Run(tc.player, func(t *testing.T) {
			t.Parallel()

			pl := newGamepadSequenceMockPlatform()
			pl.recorder.gamepadTarget = -99
			pl.On("ID").Return(platformids.Mister)

			_, err := cmdGamepad(pl, gamepadPlayerEnv(tc.player))
			require.NoError(t, err)
			assert.Equal(t, tc.want, pl.recorder.gamepadTarget)
			assert.Equal(t, []string{"{start}"}, pl.recorder.sequenceArgs)
		})
	}
}

func TestCmdGamepad_InvalidPlayerPressesNothing(t *testing.T) {
	t.Parallel()

	pl := newGamepadSequenceMockPlatform()
	pl.On("ID").Return(platformids.Mister)

	_, err := cmdGamepad(pl, gamepadPlayerEnv("9"))
	require.ErrorIs(t, err, platforms.ErrInvalidGamepadPlayer)
	assert.Nil(t, pl.recorder.sequenceArgs)
}

func TestCmdGamepad_PlayerWithoutSequencer(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.On("ID").Return(platformids.Linux)

	_, err := cmdGamepad(pl, gamepadPlayerEnv("1"))
	require.ErrorIs(t, err, platforms.ErrPlayerInputUnsupported)
	assert.Empty(t, pl.GetGamepadPresses())

	pl.On("GamepadPress", "{start}").Return(nil).Once()
	_, err = cmdGamepad(pl, gamepadPlayerEnv(""))
	require.NoError(t, err)
	assert.Equal(t, []string{"{start}"}, pl.GetGamepadPresses())
}

type coinMockPlatform struct {
	*mocks.MockPlatform
	err     error
	players []int
}

func (p *coinMockPlatform) InsertCoin(_ context.Context, player int) error {
	p.players = append(p.players, player)
	return p.err
}

func coinEnv(args ...string) platforms.CmdEnv {
	return platforms.CmdEnv{
		Cmd: gozapscript.Command{Name: gozapscript.ZapScriptCmdInputCoinP1, Args: args},
	}
}

// coinControlEnv runs a coin command while a launcher with an insert_coin
// control is running.
func coinControlEnv(control platforms.Control, args ...string) platforms.CmdEnv {
	env := coinEnv(args...)
	env.LauncherCache = newControlLauncherCache([]platforms.Launcher{{
		ID:       "arcade",
		Controls: map[string]platforms.Control{platforms.ControlInsertCoin: control},
	}})
	env.ExprEnv = newControlExprEnv("arcade")
	return env
}

func TestInsertCoin_UsesLauncherControl(t *testing.T) {
	t.Parallel()

	var players []string
	control := platforms.Control{
		Func: func(_ context.Context, _ *config.Instance, params platforms.ControlParams) error {
			players = append(players, params.Args[platforms.ControlArgPlayer])
			return nil
		},
	}
	pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform()}

	_, err := insertCoin(pl, coinControlEnv(control, "2"), 3, "7")
	require.NoError(t, err)
	assert.Equal(t, []string{"3", "3"}, players)
	assert.Empty(t, pl.players)
	assert.Empty(t, pl.GetKeyboardPresses())
}

func TestInsertCoin_SkipsUnavailableLauncherControl(t *testing.T) {
	t.Parallel()

	control := platforms.Control{
		Func: func(context.Context, *config.Instance, platforms.ControlParams) error {
			t.Fatal("an unavailable control must not run")
			return nil
		},
		Available: func() bool { return false },
	}
	pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform()}

	_, err := insertCoin(pl, coinControlEnv(control), 2, "6")
	require.NoError(t, err)
	assert.Equal(t, []int{2}, pl.players)
}

// A launcher's insert_coin script that runs input.coinp1 must reach the
// platform's coin, not its own control again.
func TestInsertCoin_ControlScriptDoesNotCallItself(t *testing.T) {
	t.Parallel()

	control := platforms.Control{
		Func: func(context.Context, *config.Instance, platforms.ControlParams) error {
			t.Fatal("the launcher control must not call itself")
			return nil
		},
	}
	pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform()}
	env := coinControlEnv(control)
	env.Source = tokens.SourceControl

	_, err := insertCoin(pl, env, 1, "5")
	require.NoError(t, err)
	assert.Equal(t, []int{1}, pl.players)
}

func TestInsertCoin_LauncherControlScriptRunsPlatformCoin(t *testing.T) {
	t.Parallel()

	pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform()}
	pl.On("ID").Return("test")
	env := coinControlEnv(platforms.Control{Script: "**input.coinp2"})
	env.Cfg = &config.Instance{}

	_, err := insertCoin(pl, env, 1, "5")
	require.NoError(t, err)
	assert.Equal(t, []int{2}, pl.players)
}

func TestInsertCoin_ReportsErrors(t *testing.T) {
	t.Parallel()

	t.Run("platform coin", func(t *testing.T) {
		t.Parallel()
		pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform(), err: platforms.ErrPlayerInputUnavailable}
		_, err := insertCoin(pl, coinEnv("3"), 1, "5")
		require.ErrorIs(t, err, platforms.ErrPlayerInputUnavailable)
		assert.Equal(t, []int{1}, pl.players, "stops at the first failed coin")
	})

	t.Run("keyboard", func(t *testing.T) {
		t.Parallel()
		pl := mocks.NewMockPlatform()
		pl.On("KeyboardPress", "6").Return(errors.New("keyboard disabled")).Once()
		_, err := insertCoin(pl, coinEnv(), 2, "6")
		require.ErrorContains(t, err, "keyboard disabled")
	})

	t.Run("launcher control", func(t *testing.T) {
		t.Parallel()
		control := platforms.Control{
			Func: func(context.Context, *config.Instance, platforms.ControlParams) error {
				return errors.New("no coin")
			},
		}
		pl := mocks.NewMockPlatform()
		_, err := insertCoin(pl, coinControlEnv(control), 1, "5")
		require.ErrorContains(t, err, "no coin")
	})
}

func TestInsertCoin_ZeroAmountDoesNothing(t *testing.T) {
	t.Parallel()

	pl := &coinMockPlatform{MockPlatform: mocks.NewMockPlatform()}
	_, err := insertCoin(pl, coinEnv("0"), 1, "5")
	require.NoError(t, err)
	assert.Empty(t, pl.players)
}

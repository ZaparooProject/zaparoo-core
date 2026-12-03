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
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func inputCapabilities(pid int) string {
	return fmt.Sprintf("1 %d cheat save osd input\n", pid)
}

// newTestPlayerInput returns a player input whose nonces are n1, n2 and so on,
// with Main replying state to every command when state is not empty.
func newTestPlayerInput(t *testing.T, capabilities, state string) (*mainPlayerInput, afero.Fs) {
	t.Helper()
	m, fs := newTestMainCommands(t, capabilities)
	p := &mainPlayerInput{
		fs:           fs,
		main:         m,
		statePath:    filepath.Join(string(filepath.Separator), "tmp", "zaparoo_input_state"),
		pollInterval: time.Millisecond,
		replyTimeout: 50 * time.Millisecond,
	}
	var count int
	p.newNonce = func() (string, error) {
		count++
		nonce := fmt.Sprintf("n%d", count)
		if state != "" {
			reply := fmt.Sprintf("1 %d %s %s\n", testMainPID, state, nonce)
			require.NoError(t, afero.WriteFile(fs, p.statePath, []byte(reply), 0o600))
		}
		return nonce, nil
	}
	return p, fs
}

// sentLine is the last command written, which replaces the start of the
// previous one in the fake command file.
func sentLine(t *testing.T, p *mainPlayerInput, fs afero.Fs) string {
	t.Helper()
	line, _, _ := strings.Cut(sentMainCommand(t, p.main, fs), "\n")
	return line
}

func TestMainPlayerInput_Available(t *testing.T) {
	t.Parallel()

	p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "ok")
	assert.True(t, p.Available())

	p, _ = newTestPlayerInput(t, forkCapabilities(testMainPID), "ok")
	assert.False(t, p.Available(), "a fork without the input command")

	p, _ = newTestPlayerInput(t, inputCapabilities(testMainPID+1), "ok")
	assert.False(t, p.Available(), "a capability file left by a Main that has exited")

	p, _ = newTestPlayerInput(t, "", "ok")
	assert.False(t, p.Available(), "stock Main")
}

func TestMainPlayerInput_ButtonDownAndUp(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "ok")
	require.NoError(t, p.ButtonDown(2, gamepadmap.ButtonStart))
	assert.Equal(t, "zaparoo_input n1 2 down start", sentLine(t, p, fs))

	require.NoError(t, p.ButtonUp(2, gamepadmap.ButtonStart))
	assert.Equal(t, "zaparoo_input n2 2 up start", sentLine(t, p, fs))
}

func TestMainPlayerInput_ButtonNames(t *testing.T) {
	t.Parallel()

	tests := map[int]string{
		gamepadmap.ButtonEast:         "a",
		gamepadmap.ButtonSouth:        "b",
		gamepadmap.ButtonNorth:        "x",
		gamepadmap.ButtonWest:         "y",
		gamepadmap.ButtonBumperLeft:   "l",
		gamepadmap.ButtonTriggerRight: "r2",
		gamepadmap.ButtonSelect:       "select",
		gamepadmap.ButtonDpadLeft:     "left",
	}
	for code, want := range tests {
		name, err := mainPlayerButton(code)
		require.NoError(t, err)
		assert.Equal(t, want, name)
	}

	_, err := mainPlayerButton(gamepadmap.ButtonMode)
	require.ErrorIs(t, err, platforms.ErrPlayerInputUnmapped)
}

func TestMainPlayerInput_Replies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		wantErr error
		state   string
	}{
		{state: "osd", wantErr: errMainMenuOpen},
		{state: "unavailable", wantErr: platforms.ErrPlayerInputUnavailable},
		{state: "unknown", wantErr: platforms.ErrPlayerInputUnmapped},
		{state: "bad"},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			t.Parallel()
			p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), tt.state)
			err := p.ButtonDown(1, gamepadmap.ButtonEast)
			require.Error(t, err)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestMainPlayerInput_OSDIsUnavailable(t *testing.T) {
	t.Parallel()

	p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "osd")
	err := p.ButtonDown(1, gamepadmap.ButtonEast)
	require.ErrorIs(t, err, platforms.ErrPlayerInputUnavailable)
	require.ErrorIs(t, err, platforms.ErrPlayerInputMenuOpen)
}

// With no core taking input, such as on the MiSTer main menu, an automatic
// press may still fall back to the virtual gamepad.
func TestMainPlayerInput_NoCoreIsNotMenuOpen(t *testing.T) {
	t.Parallel()

	p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "unavailable")
	err := p.ButtonDown(1, gamepadmap.ButtonEast)
	require.ErrorIs(t, err, platforms.ErrPlayerInputUnavailable)
	require.NotErrorIs(t, err, platforms.ErrPlayerInputMenuOpen)
}

func TestMainPlayerInput_UnansweredPressIsReleased(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "")
	err := p.ButtonDown(3, gamepadmap.ButtonStart)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, "zaparoo_input n2 3 up start", sentLine(t, p, fs))
}

func TestMainPlayerInput_IgnoresReplyToAnotherCommand(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "")
	stale := fmt.Sprintf("1 %d ok n0\n", testMainPID)
	require.NoError(t, afero.WriteFile(fs, p.statePath, []byte(stale), 0o600))

	err := p.ButtonDown(1, gamepadmap.ButtonEast)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestMainPlayerInput_CanceledRequestSendsNothing(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "ok")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, p.Tap(ctx, 1, playerInputCoin), context.Canceled)
	assert.Empty(t, sentMainCommand(t, p.main, fs))
}

// Main answers every command in one file, so a command sent while another
// waits for its reply would replace that reply. It waits its turn instead.
func TestMainPlayerInput_OneCommandAwaitsItsReplyAtATime(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "")
	p.replyTimeout = 200 * time.Millisecond
	var count atomic.Int32
	p.newNonce = func() (string, error) {
		return fmt.Sprintf("n%d", count.Add(1)), nil
	}

	down := make(chan error, 1)
	go func() { down <- p.ButtonDown(1, gamepadmap.ButtonStart) }()
	require.Eventually(t, func() bool {
		contents, err := afero.ReadFile(fs, p.main.commandPath)
		return err == nil && strings.HasPrefix(string(contents), "zaparoo_input n1 1 down start")
	}, 5*time.Second, time.Millisecond)

	// The press gets no reply and releases start when it gives up. The
	// release of select, asked for meanwhile, is sent only after that.
	require.NoError(t, p.ButtonUp(1, gamepadmap.ButtonSelect))
	require.ErrorIs(t, <-down, context.DeadlineExceeded)
	assert.Equal(t, "zaparoo_input n3 1 up select", sentLine(t, p, fs))
}

func TestMainPlayerInput_RejectsBadRequests(t *testing.T) {
	t.Parallel()

	p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "ok")
	require.ErrorIs(t, p.ButtonDown(0, gamepadmap.ButtonEast), platforms.ErrInvalidGamepadPlayer)
	require.ErrorIs(t, p.ButtonDown(7, gamepadmap.ButtonEast), platforms.ErrInvalidGamepadPlayer)
	require.ErrorIs(t, p.ButtonUp(7, gamepadmap.ButtonEast), platforms.ErrInvalidGamepadPlayer)
	require.ErrorIs(t, p.Tap(t.Context(), 1, "core:Coin\nload_core x"), errMainCommandArg)

	p, _ = newTestPlayerInput(t, forkCapabilities(testMainPID), "ok")
	require.ErrorIs(t, p.ButtonDown(1, gamepadmap.ButtonEast), platforms.ErrPlayerInputUnsupported)
}

func TestMainPlayerInput_ReleaseAll(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "")
	require.NoError(t, p.ReleaseAll())
	assert.Equal(t, "zaparoo_input n1 release", sentLine(t, p, fs))
}

type keyboardRecorder struct {
	err  error
	keys []string
}

func (k *keyboardRecorder) press(key string) error {
	if k.err != nil {
		return k.err
	}
	k.keys = append(k.keys, key)
	return nil
}

func TestInsertCoin_TapsCoreCoinButton(t *testing.T) {
	t.Parallel()

	p, fs := newTestPlayerInput(t, inputCapabilities(testMainPID), "ok")
	keyboard := &keyboardRecorder{}
	require.NoError(t, insertCoin(t.Context(), p, keyboard.press, 2))
	assert.Equal(t, "zaparoo_input n1 2 tap core:Coin", sentLine(t, p, fs))
	assert.Empty(t, keyboard.keys)
}

func TestInsertCoin_FallsBackToKeyboard(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"unknown", "unavailable"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), state)
			keyboard := &keyboardRecorder{}
			require.NoError(t, insertCoin(t.Context(), p, keyboard.press, 3))
			assert.Equal(t, []string{"7"}, keyboard.keys)
		})
	}

	t.Run("stock Main", func(t *testing.T) {
		t.Parallel()
		p, _ := newTestPlayerInput(t, "", "ok")
		keyboard := &keyboardRecorder{}
		require.NoError(t, insertCoin(t.Context(), p, keyboard.press, 1))
		assert.Equal(t, []string{"5"}, keyboard.keys)
	})

	t.Run("no player input", func(t *testing.T) {
		t.Parallel()
		keyboard := &keyboardRecorder{}
		require.NoError(t, insertCoin(t.Context(), nil, keyboard.press, 4))
		assert.Equal(t, []string{"8"}, keyboard.keys)
	})
}

func TestInsertCoin_Errors(t *testing.T) {
	t.Parallel()

	t.Run("menu open", func(t *testing.T) {
		t.Parallel()
		p, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "osd")
		keyboard := &keyboardRecorder{}
		require.ErrorIs(t, insertCoin(t.Context(), p, keyboard.press, 1), errMainMenuOpen)
		assert.Empty(t, keyboard.keys)
	})

	t.Run("no coin key past player 4", func(t *testing.T) {
		t.Parallel()
		keyboard := &keyboardRecorder{}
		require.ErrorIs(t, insertCoin(t.Context(), nil, keyboard.press, 5), platforms.ErrControlUnavailable)
	})

	t.Run("bad player", func(t *testing.T) {
		t.Parallel()
		keyboard := &keyboardRecorder{}
		require.ErrorIs(t, insertCoin(t.Context(), nil, keyboard.press, 7), platforms.ErrInvalidControlArg)
	})

	t.Run("keyboard fails", func(t *testing.T) {
		t.Parallel()
		keyboard := &keyboardRecorder{err: errors.New("no keyboard")}
		require.ErrorContains(t, insertCoin(t.Context(), nil, keyboard.press, 1), "no keyboard")
	})
}

type coinPlatform struct {
	*mocks.MockPlatform
	players []int
}

func (c *coinPlatform) InsertCoin(_ context.Context, player int) error {
	c.players = append(c.players, player)
	return nil
}

func TestCoreControls_InsertCoin(t *testing.T) {
	t.Parallel()

	cc := newTestCoreControls(mocks.NewMockPlatform(), "SNES", nil)
	assert.NotContains(t, listedControls(cc), platforms.ControlInsertCoin)

	pl := &coinPlatform{MockPlatform: mocks.NewMockPlatform()}
	cc = newTestCoreControls(pl, "SNES", nil)
	control, ok := cc.controls()[platforms.ControlInsertCoin]
	require.True(t, ok)

	cfg := &config.Instance{}
	require.NoError(t, control.Func(t.Context(), cfg, platforms.ControlParams{}))
	require.NoError(t, control.Func(t.Context(), cfg, platforms.ControlParams{
		Args: map[string]string{platforms.ControlArgPlayer: "6"},
	}))
	assert.Equal(t, []int{1, 6}, pl.players)

	err := control.Func(t.Context(), cfg, platforms.ControlParams{
		Args: map[string]string{platforms.ControlArgPlayer: "7"},
	})
	require.ErrorIs(t, err, platforms.ErrInvalidControlArg)
}

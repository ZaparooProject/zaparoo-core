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
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type playerEvent struct {
	kind   string
	player int
	code   int
}

type fakePlayerGamepad struct {
	downErr     error
	events      []playerEvent
	unavailable bool
}

func (f *fakePlayerGamepad) Available() bool {
	return !f.unavailable
}

func (f *fakePlayerGamepad) ButtonDown(player, code int) error {
	if f.downErr != nil {
		return f.downErr
	}
	f.events = append(f.events, playerEvent{kind: "down", player: player, code: code})
	return nil
}

func (f *fakePlayerGamepad) ButtonUp(player, code int) error {
	f.events = append(f.events, playerEvent{kind: "up", player: player, code: code})
	return nil
}

func newPlayerInputDevices() (*InputManager, *fakePlayerGamepad, *recordingGamepad) {
	input, _, gamepad := newRecordingInputDevices()
	player := &fakePlayerGamepad{}
	input.PlayerGamepad = player
	return input, player, gamepad
}

func tapped(player, code int) []playerEvent {
	return []playerEvent{{kind: "down", player: player, code: code}, {kind: "up", player: player, code: code}}
}

func TestGamepadPressSequence_AutoPressesAsPlayerOne(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadAuto, []string{"{start}"}, time.Nanosecond))

	assert.Equal(t, tapped(1, gamepadmap.ButtonStart), player.events)
	assert.Empty(t, gamepad.events)
}

func TestGamepadPressSequence_ExplicitPlayer(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	require.NoError(t, input.GamepadPressSequence(3, []string{"a"}, time.Nanosecond))

	assert.Equal(t, tapped(3, gamepadmap.ButtonEast), player.events)
	assert.Empty(t, gamepad.events)
}

func TestGamepadPressSequence_VirtualTargetSkipsPlayerInput(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadVirtual, []string{"a"}, time.Nanosecond))

	assert.Empty(t, player.events)
	assert.Equal(t, []keyEvent{
		{kind: "down", code: gamepadmap.ButtonEast},
		{kind: "up", code: gamepadmap.ButtonEast},
	}, gamepad.events)
}

func TestGamepadPressSequence_MenuAlwaysUsesVirtualGamepad(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	require.NoError(t, input.GamepadPressSequence(2, []string{"{menu}"}, time.Nanosecond))

	assert.Empty(t, player.events)
	assert.Equal(t, []keyEvent{
		{kind: "down", code: gamepadmap.ButtonMode},
		{kind: "up", code: gamepadmap.ButtonMode},
	}, gamepad.events)
}

func TestGamepadPressSequence_AutoFallsBackWhenPlayerInputUnavailable(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.unavailable = true
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadAuto, []string{"a"}, time.Nanosecond))

	assert.Empty(t, player.events)
	assert.Len(t, gamepad.events, 2)
}

func TestGamepadPressSequence_AutoFallsBackWhenNoCoreTakesInput(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.downErr = platforms.ErrPlayerInputUnavailable
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadAuto, []string{"a"}, time.Nanosecond))

	assert.Equal(t, []keyEvent{
		{kind: "down", code: gamepadmap.ButtonEast},
		{kind: "up", code: gamepadmap.ButtonEast},
	}, gamepad.events)
}

func TestGamepadPressSequence_AutoMenuOpenIsAnError(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.downErr = fmt.Errorf("%w: %w", platforms.ErrPlayerInputUnavailable, platforms.ErrPlayerInputMenuOpen)
	err := input.GamepadPressSequence(platforms.GamepadAuto, []string{"{start}"}, time.Nanosecond)

	require.ErrorIs(t, err, platforms.ErrPlayerInputMenuOpen)
	assert.Empty(t, gamepad.events, "an open menu must not create the virtual gamepad")
}

func TestGamepadPressSequence_AutoFailedPressIsAnError(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.downErr = errors.New("no reply from MiSTer Main")
	err := input.GamepadPressSequence(platforms.GamepadAuto, []string{"{start}"}, time.Nanosecond)

	require.ErrorContains(t, err, "no reply from MiSTer Main")
	assert.Empty(t, gamepad.events, "a failed press must not create the virtual gamepad")
}

func TestGamepadPressSequence_AutoSkipsUnmappedButton(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.downErr = platforms.ErrPlayerInputUnmapped
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadAuto, []string{"a"}, time.Nanosecond))

	assert.Empty(t, player.events)
	assert.Empty(t, gamepad.events)
}

func TestGamepadPressSequence_ExplicitPlayerErrors(t *testing.T) {
	t.Parallel()

	t.Run("no player input", func(t *testing.T) {
		t.Parallel()
		input, _, gamepad := newRecordingInputDevices()
		err := input.GamepadPressSequence(1, []string{"a"}, time.Nanosecond)
		require.ErrorIs(t, err, platforms.ErrPlayerInputUnsupported)
		assert.Empty(t, gamepad.events)
	})

	t.Run("player input unavailable", func(t *testing.T) {
		t.Parallel()
		input, player, gamepad := newPlayerInputDevices()
		player.unavailable = true
		err := input.GamepadPressSequence(2, []string{"a"}, time.Nanosecond)
		require.ErrorIs(t, err, platforms.ErrPlayerInputUnsupported)
		assert.Empty(t, gamepad.events)
	})

	t.Run("press refused", func(t *testing.T) {
		t.Parallel()
		input, player, gamepad := newPlayerInputDevices()
		player.downErr = platforms.ErrPlayerInputUnavailable
		err := input.GamepadPressSequence(2, []string{"a"}, time.Nanosecond)
		require.ErrorIs(t, err, platforms.ErrPlayerInputUnavailable)
		assert.Empty(t, gamepad.events)
	})
}

func TestGamepadPressSequence_AutoWithoutAnyGamepad(t *testing.T) {
	t.Parallel()

	input := &InputManager{PlayerGamepad: &fakePlayerGamepad{unavailable: true}}
	err := input.GamepadPressSequence(platforms.GamepadAuto, []string{"a"}, time.Nanosecond)
	require.Error(t, err)

	player := &fakePlayerGamepad{}
	input = &InputManager{PlayerGamepad: player}
	require.NoError(t, input.GamepadPressSequence(platforms.GamepadAuto, []string{"a"}, time.Nanosecond))
	assert.Equal(t, tapped(1, gamepadmap.ButtonEast), player.events)
}

func TestInputSession_PlayerHoldAndRelease(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	session := input.NewInputSession()

	require.NoError(t, session.GamepadPressSequence(t.Context(), 2, []string{"{press:start}"}, 0))
	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{press:a}"}, 0))
	assert.Equal(t, []playerEvent{
		{kind: "down", player: 2, code: gamepadmap.ButtonStart},
		{kind: "down", player: 1, code: gamepadmap.ButtonEast},
	}, player.events)

	// An automatic release finds the automatic press as player 1.
	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{release:a}"}, 0))
	assert.Equal(t, playerEvent{kind: "up", player: 1, code: gamepadmap.ButtonEast}, player.events[2])

	// Releasing a button for the wrong player does nothing.
	require.NoError(t, session.GamepadPressSequence(t.Context(), 3, []string{"{release:start}"}, 0))
	assert.Len(t, player.events, 3)

	require.NoError(t, session.ReleaseAll())
	assert.Equal(t, playerEvent{kind: "up", player: 2, code: gamepadmap.ButtonStart}, player.events[3])
	assert.Empty(t, gamepad.events)
}

func TestInputSession_AutoReleaseFindsVirtualFallbackPress(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.unavailable = true
	session := input.NewInputSession()

	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{press:a}"}, 0))
	player.unavailable = false
	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{release:a}"}, 0))

	assert.Empty(t, player.events)
	assert.Equal(t, []keyEvent{
		{kind: "down", code: gamepadmap.ButtonEast},
		{kind: "up", code: gamepadmap.ButtonEast},
	}, gamepad.events)
}

// An automatic release ends the press its automatic press made, even when the
// session also holds the button as player 1.
func TestInputSession_AutoReleaseEndsItsOwnPress(t *testing.T) {
	t.Parallel()

	input, player, gamepad := newPlayerInputDevices()
	player.unavailable = true
	session := input.NewInputSession()

	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{press:a}"}, 0))
	player.unavailable = false
	require.NoError(t, session.GamepadPressSequence(t.Context(), 1, []string{"{press:a}"}, 0))
	require.NoError(t, session.GamepadPressSequence(t.Context(), platforms.GamepadAuto, []string{"{release:a}"}, 0))

	assert.Equal(t, []keyEvent{
		{kind: "down", code: gamepadmap.ButtonEast},
		{kind: "up", code: gamepadmap.ButtonEast},
	}, gamepad.events)
	assert.Equal(t, []playerEvent{{kind: "down", player: 1, code: gamepadmap.ButtonEast}}, player.events)

	require.NoError(t, session.GamepadPressSequence(t.Context(), 1, []string{"{release:a}"}, 0))
	assert.Equal(t, tapped(1, gamepadmap.ButtonEast), player.events)
}

func TestCloseDevices_ReleasesHeldPlayerButtons(t *testing.T) {
	t.Parallel()

	input, player, _ := newPlayerInputDevices()
	session := input.NewInputSession()
	require.NoError(t, session.GamepadPressSequence(t.Context(), 4, []string{"{press:start}"}, 0))

	input.CloseDevices()
	last := player.events[len(player.events)-1]
	assert.Equal(t, playerEvent{kind: "up", player: 4, code: gamepadmap.ButtonStart}, last)
}

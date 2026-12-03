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

package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingInputSession struct {
	keyboardErr   error
	gamepadErr    error
	keyboardArgs  []string
	gamepadArgs   []string
	keyboardDelay time.Duration
	gamepadDelay  time.Duration
	gamepadTarget platforms.GamepadTarget
	released      bool
}

func (s *recordingInputSession) KeyboardPressSequence(
	_ context.Context,
	args []string,
	delay time.Duration,
) error {
	s.keyboardArgs = append([]string(nil), args...)
	s.keyboardDelay = delay
	return s.keyboardErr
}

func (s *recordingInputSession) GamepadPressSequence(
	_ context.Context,
	target platforms.GamepadTarget,
	args []string,
	delay time.Duration,
) error {
	s.gamepadTarget = target
	s.gamepadArgs = append([]string(nil), args...)
	s.gamepadDelay = delay
	return s.gamepadErr
}

func (s *recordingInputSession) ReleaseAll() error {
	s.released = true
	return nil
}

func TestHandleInputKeyboard_UsesDurableInputSession(t *testing.T) {
	t.Parallel()

	session := &recordingInputSession{}
	env := requests.RequestEnv{
		Context:      t.Context(),
		InputSession: session,
		Params:       json.RawMessage(`{"keys":"{press:up}"}`),
		IsLocal:      true,
	}

	result, err := HandleInputKeyboard(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)
	assert.Equal(t, []string{"{press:up}"}, session.keyboardArgs)
	assert.Zero(t, session.keyboardDelay)
	assert.False(t, session.released)
}

// TestHandleInputKeyboard_TooManyHoldsIsClientError verifies a session refusing
// another held key combination is the client's request, not a server fault,
// while other press failures still are.
func TestHandleInputKeyboard_TooManyHoldsIsClientError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		err         error
		name        string
		clientError bool
	}{
		{
			name:        "too many holds",
			err:         fmt.Errorf("%w: session already holds 128", shared.ErrTooManyKeyboardHolds),
			clientError: true,
		},
		{name: "device failure", err: errors.New("device not available"), clientError: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := requests.RequestEnv{
				Context:      t.Context(),
				InputSession: &recordingInputSession{keyboardErr: tc.err},
				Params:       json.RawMessage(`{"keys":"{press:up}"}`),
				IsLocal:      true,
			}

			_, err := HandleInputKeyboard(env)

			require.ErrorIs(t, err, tc.err)
			var clientErr *models.ClientError
			assert.Equal(t, tc.clientError, errors.As(err, &clientErr))
			if tc.clientError {
				assert.Equal(t, models.ErrorCategoryTooLarge, clientErr.Category)
			}
		})
	}
}

func TestHandleInputGamepad_UsesDurableInputSession(t *testing.T) {
	t.Parallel()

	session := &recordingInputSession{}
	env := requests.RequestEnv{
		Context:      t.Context(),
		InputSession: session,
		Params:       json.RawMessage(`{"buttons":"{press:start}"}`),
		IsLocal:      true,
	}

	result, err := HandleInputGamepad(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)
	assert.Equal(t, []string{"{press:start}"}, session.gamepadArgs)
	assert.Zero(t, session.gamepadDelay)
}

func TestHandleInputKeyboard_RejectsPersistentInputWithoutSession(t *testing.T) {
	t.Parallel()

	env := requests.RequestEnv{
		Context: t.Context(),
		Params:  json.RawMessage(`{"keys":"{press:up}"}`),
		IsLocal: true,
	}

	_, err := HandleInputKeyboard(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires a supported WebSocket session")
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleInputGamepad_RejectsPersistentInputWithoutSession(t *testing.T) {
	t.Parallel()

	env := requests.RequestEnv{
		Context: t.Context(),
		Params:  json.RawMessage(`{"buttons":"{release:start}"}`),
		IsLocal: true,
	}

	_, err := HandleInputGamepad(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires a supported WebSocket session")
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleInputGamepad_Player(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		params string
		want   platforms.GamepadTarget
	}{
		{name: "default", params: `{"buttons":"a"}`, want: platforms.GamepadAuto},
		{name: "number", params: `{"buttons":"a","player":2}`, want: 2},
		{name: "string", params: `{"buttons":"a","player":"6"}`, want: 6},
		{name: "virtual", params: `{"buttons":"a","player":"Virtual"}`, want: platforms.GamepadVirtual},
		{name: "null", params: `{"buttons":"a","player":null}`, want: platforms.GamepadAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			session := &recordingInputSession{gamepadTarget: -99}
			env := requests.RequestEnv{
				Context:      t.Context(),
				InputSession: session,
				Params:       json.RawMessage(tc.params),
				IsLocal:      true,
			}

			_, err := HandleInputGamepad(env)
			require.NoError(t, err)
			assert.Equal(t, tc.want, session.gamepadTarget)
		})
	}
}

func TestHandleInputGamepad_InvalidPlayerIsClientError(t *testing.T) {
	t.Parallel()

	for _, params := range []string{
		`{"buttons":"a","player":0}`,
		`{"buttons":"a","player":7}`,
		`{"buttons":"a","player":1.5}`,
		`{"buttons":"a","player":"two"}`,
		`{"buttons":"a","player":true}`,
	} {
		t.Run(params, func(t *testing.T) {
			t.Parallel()

			session := &recordingInputSession{}
			env := requests.RequestEnv{
				Context:      t.Context(),
				InputSession: session,
				Params:       json.RawMessage(params),
				IsLocal:      true,
			}

			_, err := HandleInputGamepad(env)
			var clientErr *models.ClientError
			require.ErrorAs(t, err, &clientErr)
			assert.Nil(t, session.gamepadArgs, "nothing is pressed")
		})
	}
}

func TestHandleInputGamepad_UnsupportedPlayerIsClientError(t *testing.T) {
	t.Parallel()

	session := &recordingInputSession{gamepadErr: platforms.ErrPlayerInputUnsupported}
	env := requests.RequestEnv{
		Context:      t.Context(),
		InputSession: session,
		Params:       json.RawMessage(`{"buttons":"a","player":2}`),
		IsLocal:      true,
	}

	_, err := HandleInputGamepad(env)
	require.ErrorIs(t, err, platforms.ErrPlayerInputUnsupported)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryUnsupported, clientErr.Category)
}

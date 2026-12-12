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
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closeCountingGamepad counts its Close calls.
type closeCountingGamepad struct {
	mockGamepad
	closed atomic.Int32
}

func (g *closeCountingGamepad) Close() error {
	g.closed.Add(1)
	return nil
}

// closeCountingKeyboard counts its Close calls.
type closeCountingKeyboard struct {
	mockKeyboard
	closed atomic.Int32
}

func (k *closeCountingKeyboard) Close() error {
	k.closed.Add(1)
	return nil
}

// Each Linux uinput device takes 200 ms to create, so making the keyboard and
// gamepad one after the other doubles the wait on startup.
func TestInitDevices_CreatesKeyboardAndGamepadAtOnce(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	keyboardStarted := make(chan struct{})
	gamepadStarted := make(chan struct{})
	// Each factory only returns once the other has started, which can only
	// happen when both run at the same time.
	waitFor := func(ch <-chan struct{}) error {
		select {
		case <-ch:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("the other device was not being created at the same time")
		}
	}
	input := &InputManager{
		NewKeyboard: func() (KeyboardDevice, error) {
			close(keyboardStarted)
			if err := waitFor(gamepadStarted); err != nil {
				return nil, err
			}
			return &mockKeyboard{}, nil
		},
		NewGamepad: func() (GamepadDevice, error) {
			close(gamepadStarted)
			if err := waitFor(keyboardStarted); err != nil {
				return nil, err
			}
			return &mockGamepad{}, nil
		},
	}

	require.NoError(t, input.InitDevices(cfg, true))
	assert.True(t, input.keyboardDeviceEnabled())
	assert.True(t, input.gamepadDeviceEnabled())
}

func TestStartDevices_ReturnsBeforeTheDevicesExist(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	release := make(chan struct{})
	input := &InputManager{
		NewKeyboard: func() (KeyboardDevice, error) {
			<-release
			return &mockKeyboard{}, nil
		},
	}

	input.StartDevices(cfg, false)
	waited := make(chan error, 1)
	go func() { waited <- input.WaitDevices() }()
	select {
	case <-waited:
		t.Fatal("WaitDevices returned before the keyboard was created")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-waited:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("WaitDevices did not return once the keyboard was created")
	}
	assert.True(t, input.keyboardDeviceEnabled())
	// A second wait, as CloseDevices does, sees the same result.
	require.NoError(t, input.WaitDevices())
}

// The keyboard is required, so a gamepad made beside a keyboard that failed
// would otherwise be left open with nothing to close it.
func TestInitDevices_KeyboardErrorClosesTheGamepad(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	gpd := &closeCountingGamepad{}
	input := &InputManager{
		NewKeyboard: func() (KeyboardDevice, error) {
			return nil, errors.New("no uinput")
		},
		NewGamepad: func() (GamepadDevice, error) {
			return gpd, nil
		},
	}

	err = input.InitDevices(cfg, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create keyboard")
	assert.Equal(t, int32(1), gpd.closed.Load())
	assert.False(t, input.gamepadDeviceEnabled())
}

// A platform stopped while its devices are still being created, such as after
// a database failure at startup, must still close them.
func TestCloseDevices_WaitsForDevicesBeingCreated(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	release := make(chan struct{})
	kbd := &closeCountingKeyboard{}
	gpd := &closeCountingGamepad{}
	input := &InputManager{
		NewKeyboard: func() (KeyboardDevice, error) {
			<-release
			return kbd, nil
		},
		NewGamepad: func() (GamepadDevice, error) {
			<-release
			return gpd, nil
		},
	}

	input.StartDevices(cfg, true)
	closed := make(chan struct{})
	go func() {
		input.CloseDevices()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("CloseDevices returned while the devices were being created")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("CloseDevices did not return once the devices were created")
	}
	assert.Equal(t, int32(1), kbd.closed.Load())
	assert.Equal(t, int32(1), gpd.closed.Load())
}

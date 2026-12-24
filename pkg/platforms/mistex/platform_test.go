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

package mistex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLaunchSystem_MenuUsesLaunchMenu(t *testing.T) {
	t.Parallel()

	platform := &Platform{cmdPath: filepath.Join(t.TempDir(), "missing")}
	err := platform.LaunchSystem(&config.Instance{}, "Menu")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to launch menu")
}

// TestGamepadPress_DisabledReturnsError tests that GamepadPress returns an error
// when the virtual gamepad is disabled (gpd.Device is nil).
func TestGamepadPress_DisabledReturnsError(t *testing.T) {
	t.Parallel()

	// Create platform with zero-value gamepad (Device will be nil)
	platform := &Platform{}

	// Attempt to press a button
	err := platform.GamepadPress("a")

	// Should return error indicating gamepad is disabled
	require.Error(t, err)
	assert.Contains(t, err.Error(), "virtual gamepad is disabled")
}

// TestGamepadPress_ValidButtonsWhenDisabled tests various button names return the same disabled error
func TestGamepadPress_ValidButtonsWhenDisabled(t *testing.T) {
	t.Parallel()

	platform := &Platform{}

	buttons := []string{"a", "b", "x", "y", "start", "select", "up", "down", "left", "right"}
	for _, button := range buttons {
		t.Run(button, func(t *testing.T) {
			t.Parallel()
			err := platform.GamepadPress(button)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "virtual gamepad is disabled")
		})
	}
}

type closeRecorder struct{ closed bool }

func (*closeRecorder) KeyDown(int) error    { return nil }
func (*closeRecorder) KeyUp(int) error      { return nil }
func (*closeRecorder) ButtonDown(int) error { return nil }
func (*closeRecorder) ButtonUp(int) error   { return nil }

func (r *closeRecorder) Close() error {
	r.closed = true
	return nil
}

func TestStop_ClosesDevicesAfterStoppingTracker(t *testing.T) {
	t.Parallel()

	errTracker := errors.New("tracker stop failed")
	for name, trackerErr := range map[string]error{"tracker stops": nil, "tracker fails": errTracker} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			keyboard, gamepad := &closeRecorder{}, &closeRecorder{}
			platform := &Platform{stopTr: func() error { return trackerErr }}
			platform.NewKeyboard = func() (shared.KeyboardDevice, error) { return keyboard, nil }
			platform.NewGamepad = func() (shared.GamepadDevice, error) { return gamepad, nil }

			cfg := &config.Instance{}
			cfg.SetVirtualGamepadEnabled(true)
			require.NoError(t, platform.InitDevices(cfg, true))

			require.ErrorIs(t, platform.Stop(), trackerErr)
			assert.True(t, keyboard.closed)
			assert.True(t, gamepad.closed)
		})
	}
}

func TestReturnToMenu_LoadsMenuCore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ini  string
		want string
	}{
		{name: "no ini", want: "menu.rbf"},
		{name: "key missing", ini: "[MiSTer]\nlogo=1\n", want: "menu.rbf"},
		{name: "xilinx", ini: "[MiSTer]\nbitstream_extension=.bit ; xilinx\n", want: "menu.bit"},
		{name: "no dot", ini: "[MiSTer]\nBITSTREAM_EXTENSION=bit\n", want: "menu.rbf"},
		{name: "too long", ini: "[MiSTer]\nBITSTREAM_EXTENSION=.bitx\n", want: "menu.rbf"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			cmdPath := filepath.Join(dir, "cmd")
			iniPath := filepath.Join(dir, "MiSTer.ini")
			require.NoError(t, os.WriteFile(cmdPath, nil, 0o600))
			if tt.ini != "" {
				require.NoError(t, os.WriteFile(iniPath, []byte(tt.ini), 0o600))
			}

			active := &models.ActiveMedia{}
			platform := &Platform{
				cmdPath:        cmdPath,
				iniPath:        iniPath,
				setActiveMedia: func(media *models.ActiveMedia) { active = media },
			}

			require.NoError(t, platform.ReturnToMenu())

			written, err := os.ReadFile(cmdPath) //nolint:gosec // test temp file
			require.NoError(t, err)
			assert.Equal(t, "load_core "+tt.want+"\n", string(written))
			assert.Nil(t, active)
		})
	}
}

func TestReturnToMenu_NoCommandInterface(t *testing.T) {
	t.Parallel()

	platform := &Platform{cmdPath: filepath.Join(t.TempDir(), "missing")}

	err := platform.ReturnToMenu()
	require.ErrorIs(t, err, platforms.ErrStopFailed)
	require.ErrorContains(t, err, "failed to open command interface")
}

func TestReturnToMenu_WriteFailureKeepsActiveMedia(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{}
	platform := &Platform{
		// Opens for writing, then fails every write.
		cmdPath:        "/dev/full",
		iniPath:        filepath.Join(t.TempDir(), "missing"),
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
	}

	err := platform.ReturnToMenu()

	require.ErrorIs(t, err, platforms.ErrStopFailed)
	require.ErrorContains(t, err, "failed to write to command interface")
	assert.NotNil(t, active)
}

func TestReturnToMenu_BeforeStartPost(t *testing.T) {
	t.Parallel()

	cmdPath := filepath.Join(t.TempDir(), "cmd")
	require.NoError(t, os.WriteFile(cmdPath, nil, 0o600))
	platform := &Platform{cmdPath: cmdPath, iniPath: cmdPath + ".ini"}

	require.NoError(t, platform.ReturnToMenu())
}

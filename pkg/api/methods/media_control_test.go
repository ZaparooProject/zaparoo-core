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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleMediaControl_NoActiveMedia(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	env := requests.RequestEnv{
		Context: context.Background(),
		State:   st,
		Params:  json.RawMessage(`{"action": "save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no active media")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryNotFound, clientErr.Category)
}

func TestHandleMediaControl_UnknownAction(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"save_state": {Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "unknown_action"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not supported")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryUnsupported, clientErr.Category)
}

func TestHandleMediaControl_NoControls(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	require.ErrorIs(t, err, zapscript.ErrNoControlCapabilities)
	assert.Contains(t, err.Error(), "no control capabilities")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryUnsupported, clientErr.Category)
}

func TestHandleMediaControl_Success(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	called := false
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"save_state": {Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
					called = true
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "save_state"}`),
	}

	result, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.True(t, called)
	assert.NotNil(t, result)
}

func TestHandleMediaControl_MissingParams(t *testing.T) {
	t.Parallel()

	env := requests.RequestEnv{
		Context: context.Background(),
		Params:  json.RawMessage(`{}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
}

func TestHandleMediaControl_ArgsPassThrough(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	var receivedArgs map[string]string
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"save_state": {Func: func(_ context.Context, _ *config.Instance, cp platforms.ControlParams) error {
					receivedArgs = cp.Args
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "save_state", "args": {"slot": "3"}}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	require.NotNil(t, receivedArgs)
	assert.Equal(t, "3", receivedArgs["slot"])
}

func TestHandleMediaControl_ArgsNilWhenOmitted(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	var receivedArgs map[string]string
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"save_state": {Func: func(_ context.Context, _ *config.Instance, cp platforms.ControlParams) error {
					receivedArgs = cp.Args
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.Nil(t, receivedArgs)
}

func TestHandleMediaControl_ScriptExecution(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	pl.On("ID").Return("test")
	pl.On("KeyboardPress", "{f2}").Return(nil)

	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"quick_save": {Script: "**input.keyboard:{f2}"},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		Platform:      pl,
		Config:        &config.Instance{},
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "quick_save"}`),
	}

	result, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.NotNil(t, result)
	pl.AssertCalled(t, "KeyboardPress", "{f2}")
}

// A control script is ZapScript run on the caller's behalf; its failure is
// reported to every client, not only returned to the caller.
func TestHandleMediaControl_ScriptFailureNotifiesRunFailed(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	pl.On("ID").Return("test")
	pl.On("KeyboardPress", "{f2}").Return(errors.New("no keyboard"))

	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{
		ID:       "test-launcher",
		SystemID: "NES",
		Controls: map[string]platforms.Control{"quick_save": {Script: "**input.keyboard:{f2}"}},
	}})

	_, err := HandleMediaControl(requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		Platform:      pl,
		Config:        &config.Instance{},
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "quick_save"}`),
	})
	require.Error(t, err)
	// The command runner logged the failure; the API must not log it at Error
	// again, but the response keeps the internal category.
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Empty(t, clientErr.Category)

	var got *models.RunFailedParams
	for got == nil {
		select {
		case n := <-ns:
			if n.Method == models.NotificationRunFailed {
				got = &models.RunFailedParams{}
				require.NoError(t, json.Unmarshal(n.Params, got))
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no run.failed notification")
		}
	}
	assert.Equal(t, tokens.SourceControl, got.Source)
	assert.Equal(t, "**input.keyboard:{f2}", got.Script)
	assert.Equal(t, models.ErrorCategoryExecutionFailed, got.Category)
}

func TestHandleMediaControl_BackgroundSlot(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	// Only background media is active; primary slot is empty.
	background := models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID)
	st.SetBackgroundMedia(background)

	called := false
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: platforms.NativeAudioLauncherID,
			Controls: map[string]platforms.Control{
				"pause": {Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
					called = true
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"pause","slot":"background"}`),
	}

	result, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.True(t, called)
	assert.NotNil(t, result)
}

func TestHandleMediaControl_NativeAudioInjectsSlotArg(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID))

	var receivedArgs map[string]string
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: platforms.NativeAudioLauncherID,
			Controls: map[string]platforms.Control{
				"pause": {Func: func(_ context.Context, _ *config.Instance, cp platforms.ControlParams) error {
					receivedArgs = cp.Args
					return nil
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"pause"}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	require.NotNil(t, receivedArgs)
	// The slot must be injected even though the caller didn't pass it explicitly.
	assert.Equal(t, "primary", receivedArgs["slot"])
}

func TestHandleMediaControl_StopBackgroundClearsMedia(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	background := models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID)
	st.SetBackgroundMedia(background)
	require.NotNil(t, st.BackgroundMedia())

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: platforms.NativeAudioLauncherID,
			Controls: map[string]platforms.Control{
				platforms.ControlStop: {
					Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
						return nil
					},
				},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"stop","slot":"background"}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.Nil(t, st.BackgroundMedia(), "stop on background slot must clear background media")
}

// TestHandleMediaControl_StopPrimaryDelegatesMediaClear checks the handler no longer
// clears primary media itself. Native audio clears it from inside its own stop control
// so the ZapScript control command gets the same behaviour; see
// TestNativeAudioLauncher_StopControlClearsPrimaryMedia.
func TestHandleMediaControl_StopPrimaryDelegatesMediaClear(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID))
	require.NotNil(t, st.ActiveMedia())

	cleared := false
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: platforms.NativeAudioLauncherID,
			Controls: map[string]platforms.Control{
				platforms.ControlStop: {
					Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
						cleared = true
						st.SetActiveMedia(nil)
						return nil
					},
				},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"stop"}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.True(t, cleared, "the launcher control must be the one clearing active media")
	assert.Nil(t, st.ActiveMedia())
}

// TestHandleMediaControl_StopPrimaryNonAudioKeepsMedia pins that the handler does not
// clear primary media for launchers whose stop control does not, such as an emulator
// whose process exit is what ends the session.
func TestHandleMediaControl_StopPrimaryNonAudioKeepsMedia(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("SNES", "SNES", "game.sfc", "Game", "emulator"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: "emulator",
			Controls: map[string]platforms.Control{
				platforms.ControlStop: {
					Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
						return nil
					},
				},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"stop"}`),
	}

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.NotNil(t, st.ActiveMedia())
}

func TestHandleMediaControl_BackgroundSlotNoMedia(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	// No background media set; slot=background → "no active media" error.
	cache := &helpers.LauncherCache{}
	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"pause","slot":"background"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no active media")
}

func TestHandleMediaControl_InvalidSlot(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia(
		"NES", "NES", filepath.Join(string(os.PathSeparator), "game.nes"), "Game", "test-launcher",
	))

	env := requests.RequestEnv{
		Context: context.Background(),
		State:   st,
		Params:  json.RawMessage(`{"action":"save_state","slot":"badslot"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid slot")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleMediaControl_NilLauncherCache(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia(
		"NES", "NES", filepath.Join(string(os.PathSeparator), "game.nes"), "Game", "test-launcher",
	))

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: nil,
		Params:        json.RawMessage(`{"action":"save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no launcher associated")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryUnsupported, clientErr.Category)
}

func TestHandleMediaControl_LauncherNotFound(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia(
		"NES", "NES", filepath.Join(string(os.PathSeparator), "game.nes"), "Game", "missing-launcher",
	))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "other-launcher", SystemID: "NES"},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "launcher not found")
}

func TestHandleMediaControl_FuncReturnsError(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia(
		"NES", "NES", filepath.Join(string(os.PathSeparator), "game.nes"), "Game", "test-launcher",
	))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				"save_state": {Func: func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error {
					return errors.New("save failed")
				}},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "save failed")
}

func TestHandleMediaControl_NoImplementation(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia(
		"NES", "NES", filepath.Join(string(os.PathSeparator), "game.nes"), "Game", "test-launcher",
	))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID:       "test-launcher",
			SystemID: "NES",
			Controls: map[string]platforms.Control{
				// Control exists in the map but has neither Func nor Script set.
				"save_state": {},
			},
		},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action": "save_state"}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has no implementation")
}

// drainNotifications prevents goroutine leaks by draining the notification channel.
func drainNotifications(t *testing.T, ns <-chan models.Notification) {
	t.Helper()
	t.Cleanup(func() {
		for {
			select {
			case <-ns:
			default:
				return
			}
		}
	})
}

// ReplayOS, 2026-10-26: a save state slot out of range was logged as a server
// error. An argument the caller got wrong is the caller's error.
func TestHandleMediaControl_InvalidControlArgumentIsClientError(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	defer st.StopService()
	drainNotifications(t, ns)

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "/game.nes", "Game", "test-launcher"))

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{
		ID:       "test-launcher",
		SystemID: "NES",
		Controls: map[string]platforms.Control{
			"save_state": {Func: func(_ context.Context, _ *config.Instance, params platforms.ControlParams) error {
				if _, err := platforms.SlotArg(params, 1, 18); err != nil {
					return fmt.Errorf("save state: %w", err)
				}
				return nil
			}},
		},
	}})

	env := requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		Params:        json.RawMessage(`{"action":"save_state","args":{"slot":"19"}}`),
	}

	_, err := HandleMediaControl(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be between 1 and 18")

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func backgroundControlEnv(
	t *testing.T, action string, playlistPlaying bool, playbackPaused bool,
) (env requests.RequestEnv, requested *[]*playlists.Playlist) {
	t.Helper()
	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)
	drainNotifications(t, ns)

	st.SetBackgroundMedia(models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID))
	st.SetBackgroundPlaylist(&playlists.Playlist{
		ID: "music", Slot: mediaslot.Background, Playing: playlistPlaying,
		Items: []playlists.PlaylistItem{{ZapScript: "song.mp3"}},
	})
	var got []*playlists.Playlist
	st.SetPlaylistRequester(func(_ context.Context, pls *playlists.Playlist) error {
		got = append(got, pls)
		return nil
	})

	noop := func(_ context.Context, _ *config.Instance, _ platforms.ControlParams) error { return nil }
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{
		ID: platforms.NativeAudioLauncherID,
		Controls: map[string]platforms.Control{
			platforms.ControlPause:       {Func: noop},
			platforms.ControlResume:      {Func: noop},
			platforms.ControlTogglePause: {Func: noop},
			platforms.ControlFastForward: {Func: noop},
		},
	}})

	env = requests.RequestEnv{
		Context:       context.Background(),
		State:         st,
		LauncherCache: cache,
		PlaybackManager: newStubPlaybackManager(mediaslot.Background, audio.PlaybackState{
			Path: "song.mp3", Paused: playbackPaused, Playing: !playbackPaused,
		}),
		Params: json.RawMessage(fmt.Sprintf(`{"action":%q,"slot":"bg"}`, action)),
	}
	return env, &got
}

func TestHandleMediaControl_BackgroundPauseQueuesPlaylistPause(t *testing.T) {
	t.Parallel()
	env, requested := backgroundControlEnv(t, platforms.ControlPause, true, true)

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	require.Len(t, *requested, 1)
	update := (*requested)[0]
	assert.Equal(t, playlists.IntentPause, update.Intent, "only the intent travels, not a playlist copy")
	assert.Equal(t, mediaslot.Background, update.Slot)
}

func TestHandleMediaControl_BackgroundResumeQueuesPlaylistPlay(t *testing.T) {
	t.Parallel()
	env, requested := backgroundControlEnv(t, platforms.ControlResume, false, false)

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	require.Len(t, *requested, 1)
	assert.Equal(t, playlists.IntentPlay, (*requested)[0].Intent)
}

func TestHandleMediaControl_BackgroundToggleFollowsPlayback(t *testing.T) {
	t.Parallel()
	env, requested := backgroundControlEnv(t, platforms.ControlTogglePause, true, true)

	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	require.Len(t, *requested, 1)
	assert.Equal(t, playlists.IntentPause, (*requested)[0].Intent, "the toggle left the track paused")
}

func TestHandleMediaControl_BackgroundUnrelatedActionQueuesNothing(t *testing.T) {
	t.Parallel()

	env, requested := backgroundControlEnv(t, platforms.ControlFastForward, true, false)
	_, err := HandleMediaControl(env)
	require.NoError(t, err)
	assert.Empty(t, *requested, "a seek does not touch the playlist")
}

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
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	corehelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	corereaders "github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func drainCh(ch <-chan models.Notification) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

type configOpenTrackingFS struct {
	afero.Fs
	opens chan struct{}
	track atomic.Bool
}

func (fs *configOpenTrackingFS) Open(name string) (afero.File, error) {
	if fs.track.Load() {
		select {
		case fs.opens <- struct{}{}:
		default:
		}
	}
	return fs.Fs.Open(name) //nolint:wrapcheck // test wrapper preserves the backing filesystem error
}

// TestHandlePlaytimeLimitsUpdate_ReEnableWithActiveMedia tests that re-enabling
// playtime limits while a game is already running correctly triggers a session start.
// This is a regression test for the bug where disabling then re-enabling limits
// while a game was running would leave the session in "reset" state with 0m values.
func TestHandlePlaytimeLimitsUpdate_ReEnableWithActiveMedia(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	// Create a config using NewConfig with a temp directory so Save() works
	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	cfg.SetPlaytimeLimitsEnabled(false) // Start with limits disabled

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	// Use a reliable time (2025) so clock checks pass
	baseTime := time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)
	fakeClock := clockwork.NewFakeClockAt(baseTime)

	// Simulate a game already running
	appState.SetActiveMedia(&models.ActiveMedia{
		SystemID:   "NES",
		SystemName: "Nintendo Entertainment System",
		Name:       "Super Mario Bros",
		Path:       "/roms/nes/smb.nes",
		Started:    baseTime,
	})

	// Set up mock database - needed for checkLimits goroutine
	mockUserDB := helpers.NewMockUserDBI()
	mockUserDB.On("SumMediaPlayTimeForDay", mock.Anything).
		Return(int64(0), nil).Maybe()

	db := &database.Database{
		UserDB: mockUserDB,
	}

	// Create a LimitsManager with the mock database
	limitsManager := playtime.NewLimitsManager(db, mockPlatform, cfg, fakeClock, newNoOpMockPlayer())
	defer limitsManager.Stop() // Clean up goroutines

	// Prepare the request to enable limits
	enabled := true
	params := models.UpdatePlaytimeLimitsParams{
		Enabled: &enabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LimitsManager: limitsManager,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	// Call the handler
	result, err := HandlePlaytimeLimitsUpdate(env)
	require.NoError(t, err)
	assert.NotNil(t, result)

	// Verify that the limits are now enabled
	assert.True(t, cfg.PlaytimeLimitsEnabled(), "config should have limits enabled")
	assert.True(t, limitsManager.IsEnabled(), "limits manager should be enabled")

	// Verify that the session was started (state should be "active" not "reset")
	// This is the key assertion - the bug was that state remained "reset"
	status := limitsManager.GetStatus()
	assert.Equal(t, "active", status.State, "session should be active after re-enabling with running game")
	assert.True(t, status.SessionActive, "session should be marked as active")
}

// TestHandlePlaytimeLimitsUpdate_ReEnableWithNoActiveMedia tests that re-enabling
// playtime limits when no game is running leaves the session in "reset" state.
func TestHandlePlaytimeLimitsUpdate_BankAndLaunches(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	paramsJSON := json.RawMessage(`{"launches":3,"bank":true,"bankDeposit":"30m","bankMax":"5h"}`)
	env := requests.RequestEnv{
		Context: context.Background(),
		Config:  cfg,
		Params:  paramsJSON,
		IsLocal: true,
	}
	_, err = HandlePlaytimeLimitsUpdate(env)
	require.NoError(t, err)

	result, err := HandlePlaytimeLimits(env)
	require.NoError(t, err)
	resp, ok := result.(models.PlaytimeLimitsResponse)
	require.True(t, ok)
	assert.True(t, resp.Bank)
	require.NotNil(t, resp.BankDeposit)
	assert.Equal(t, "30m0s", *resp.BankDeposit)
	require.NotNil(t, resp.BankMax)
	assert.Equal(t, "5h0m0s", *resp.BankMax)
	require.NotNil(t, resp.Launches)
	assert.Equal(t, 3, *resp.Launches)

	// A rejected field leaves every other field of the request unapplied.
	env.Params = json.RawMessage(`{"enabled":true,"bank":false,"launches":9,"bankDeposit":"-30m"}`)
	_, err = HandlePlaytimeLimitsUpdate(env)
	require.Error(t, err, "a negative deposit is refused")
	assert.True(t, cfg.PlaytimeBankEnabled())
	assert.Equal(t, 3, cfg.LaunchLimit())
	assert.False(t, cfg.PlaytimeLimitsEnabled())

	env.Params = json.RawMessage(`{"bankMax":"-1h"}`)
	_, err = HandlePlaytimeLimitsUpdate(env)
	require.Error(t, err, "a negative maximum is refused")
	assert.Equal(t, 5*time.Hour, cfg.BankMax())
}

func TestHandlePlaytimeLimitsUpdate_ReEnableWithNoActiveMedia(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	// Create a config using NewConfig with a temp directory so Save() works
	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	cfg.SetPlaytimeLimitsEnabled(false) // Start with limits disabled

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	// No active media - simulate no game running

	// Set up mock database
	mockUserDB := helpers.NewMockUserDBI()
	db := &database.Database{
		UserDB: mockUserDB,
	}

	// Create a LimitsManager
	baseTime := time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)
	fakeClock := clockwork.NewFakeClockAt(baseTime)
	limitsManager := playtime.NewLimitsManager(db, mockPlatform, cfg, fakeClock, newNoOpMockPlayer())
	defer limitsManager.Stop() // Clean up goroutines

	// Prepare the request to enable limits
	enabled := true
	params := models.UpdatePlaytimeLimitsParams{
		Enabled: &enabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LimitsManager: limitsManager,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	// Call the handler
	result, err := HandlePlaytimeLimitsUpdate(env)
	require.NoError(t, err)
	assert.NotNil(t, result)

	// Verify that the limits are now enabled
	assert.True(t, cfg.PlaytimeLimitsEnabled(), "config should have limits enabled")
	assert.True(t, limitsManager.IsEnabled(), "limits manager should be enabled")

	// Verify that the session remains in reset state (no active game)
	status := limitsManager.GetStatus()
	assert.Equal(t, "reset", status.State, "session should be reset when no game is running")
	assert.False(t, status.SessionActive, "session should not be marked as active")
}

// TestHandleSettings_ReaderConnections tests that HandleSettings returns
// reader connection configuration in the response.
func TestHandleSettings_ReaderConnections(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Readers: config.Readers{
			Connect: []config.ReadersConnect{
				{Driver: "pn532", Path: "/dev/ttyUSB0"},
				{Driver: "libnfc", Path: ""},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok, "result should be SettingsResponse")

	assert.Len(t, resp.ReadersConnect, 2)
	assert.Equal(t, "pn532", resp.ReadersConnect[0].Driver)
	assert.Equal(t, "/dev/ttyUSB0", resp.ReadersConnect[0].Path)
	assert.Equal(t, "libnfc", resp.ReadersConnect[1].Driver)
	assert.Empty(t, resp.ReadersConnect[1].Path)
}

// TestHandleSettings_RunZapScriptIgnoresHolds locks in that settings reports
// the user's own runZapScript choice. A hold is a transient, per-connection
// block; a client that read it as the setting and wrote it back would leave
// ZapScript disabled with no hold behind it.
func TestHandleSettings_RunZapScriptIgnoresHolds(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	runZapScript := func() bool {
		result, handleErr := HandleSettings(requests.RequestEnv{Platform: mockPlatform, Config: cfg, State: appState})
		require.NoError(t, handleErr)
		resp, ok := result.(models.SettingsResponse)
		require.True(t, ok)
		return resp.RunZapScript
	}

	require.True(t, runZapScript())

	release := appState.AcquireZapScriptHold()
	assert.True(t, runZapScript(), "a hold must not change the reported setting")
	release()
	assert.True(t, runZapScript())

	appState.SetRunZapScript(false)
	release = appState.AcquireZapScriptHold()
	assert.False(t, runZapScript(), "the user's own disable is still reported")
	release()
	assert.False(t, runZapScript())
}

func TestHandleSettings_ReportsEncryptionSetting(t *testing.T) {
	t.Parallel()

	enabled := true
	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Service: config.Service{Encryption: &enabled},
	})
	require.NoError(t, err)
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	result, err := HandleSettings(requests.RequestEnv{Platform: mockPlatform, Config: cfg, State: appState})
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.True(t, resp.Encryption)
}

// TestHandleSettings_EmptyReaderConnections tests that HandleSettings returns
// an empty slice when no reader connections are configured.
func TestHandleSettings_EmptyReaderConnections(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok, "result should be SettingsResponse")

	assert.Empty(t, resp.ReadersConnect)
}

// TestHandleSettingsUpdate_ReaderConnections tests that HandleSettingsUpdate
// properly updates reader connection configuration.
func TestHandleSettingsUpdate_RemoteMemberCannotChangeProfileGate(t *testing.T) {
	t.Parallel()
	env := requests.RequestEnv{
		ClientRole: string(permissions.RoleMember),
		Params:     json.RawMessage(`{"profilesRequireForLaunch":false}`),
	}

	_, err := HandleSettingsUpdate(env)
	require.ErrorIs(t, err, ErrForbidden)
}

func TestHandleSettings_ReportsBLESetting(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		enabled *bool
		name    string
		want    bool
	}{
		{name: "unset is on", enabled: nil, want: true},
		{name: "turned off", enabled: new(false), want: false},
	} {
		cfg, err := config.NewConfig(t.TempDir(), config.Values{
			Service: config.Service{BLE: config.BLE{Enabled: tt.enabled}},
		})
		require.NoError(t, err)
		mockPlatform := mocks.NewMockPlatform()
		mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
		appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
		t.Cleanup(func() { drainCh(ns) })

		result, err := HandleSettings(requests.RequestEnv{Platform: mockPlatform, Config: cfg, State: appState})
		require.NoError(t, err)
		resp, ok := result.(models.SettingsResponse)
		require.True(t, ok)
		assert.Equal(t, tt.want, resp.BLEEnabled, tt.name)
	}
}

func TestHandleSettingsUpdate_BLEEnabled(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	require.True(t, cfg.BLEEnabled(), "on unless turned off")

	for _, want := range []bool{false, true} {
		params, marshalErr := json.Marshal(models.UpdateSettingsParams{BLEEnabled: &want})
		require.NoError(t, marshalErr)
		_, err = HandleSettingsUpdate(requests.RequestEnv{
			Config:  cfg,
			IsLocal: true,
			Params:  params,
		})
		require.NoError(t, err)
		assert.Equal(t, want, cfg.BLEEnabled())
	}
}

func TestHandleSettingsUpdate_EncryptionLocalOnly(t *testing.T) {
	t.Parallel()

	enabled := true
	params, err := json.Marshal(models.UpdateSettingsParams{Encryption: &enabled})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		ClientRole: string(permissions.RoleAdmin),
		Params:     params,
	})
	require.ErrorIs(t, err, ErrLocalhostOnly)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Config:  cfg,
		IsLocal: true,
		Params:  params,
	})
	require.NoError(t, err)
	assert.True(t, cfg.EncryptionEnabled())
}

func TestHandlePlaytimeLimitsUpdate_RemoteMemberForbidden(t *testing.T) {
	t.Parallel()
	env := requests.RequestEnv{
		ClientRole: string(permissions.RoleMember),
		Params:     json.RawMessage(`{"enabled":false}`),
	}

	_, err := HandlePlaytimeLimitsUpdate(env)
	require.ErrorIs(t, err, ErrForbidden)
}

func TestHandleSettingsUpdate_ReaderConnections(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	params := models.UpdateSettingsParams{
		ReadersConnect: &[]models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0"},
			{Driver: "libnfc", Path: ""},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	// Verify config was updated
	readers := cfg.Readers().Connect
	assert.Len(t, readers, 2)
	assert.Equal(t, "pn532", readers[0].Driver)
	assert.Equal(t, "/dev/ttyUSB0", readers[0].Path)
	assert.Equal(t, "libnfc", readers[1].Driver)
	assert.Empty(t, readers[1].Path)
}

// TestHandleSettings_ErrorReportingDefault tests that HandleSettings returns
// errorReporting as false by default.
func TestHandleSettings_ErrorReportingDefault(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok, "result should be SettingsResponse")

	assert.False(t, resp.ErrorReporting, "errorReporting should be false by default")
}

// TestHandleSettings_ErrorReportingEnabled tests that HandleSettings returns
// errorReporting as true when it's enabled in config.
func TestHandleSettings_ErrorReportingEnabled(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		ErrorReporting: true,
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok, "result should be SettingsResponse")

	assert.True(t, resp.ErrorReporting, "errorReporting should be true when enabled")
}

// TestHandleSettingsUpdate_ErrorReportingEnable tests that HandleSettingsUpdate
// properly enables error reporting.
func TestHandleSettingsUpdate_ErrorReportingEnable(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	assert.False(t, cfg.ErrorReporting(), "errorReporting should start as false")

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	enabled := true
	params := models.UpdateSettingsParams{
		ErrorReporting: &enabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.True(t, cfg.ErrorReporting(), "errorReporting should be enabled after update")
}

// TestHandleSettingsUpdate_ErrorReportingDisable tests that HandleSettingsUpdate
// properly disables error reporting.
func TestHandleSettingsUpdate_ErrorReportingDisable(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		ErrorReporting: true,
	})
	require.NoError(t, err)
	assert.True(t, cfg.ErrorReporting(), "errorReporting should start as true")

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	disabled := false
	params := models.UpdateSettingsParams{
		ErrorReporting: &disabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.False(t, cfg.ErrorReporting(), "errorReporting should be disabled after update")
}

func TestHandleSettingsUpdate_UpdateChannel(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, config.UpdateChannelStable, cfg.UpdateChannel())

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	beta := config.UpdateChannelBeta
	params := models.UpdateSettingsParams{
		UpdateChannel: &beta,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.Equal(t, config.UpdateChannelBeta, cfg.UpdateChannel())
}

// Checking is stored as a tri-state so an untouched install can follow the
// default, but the API has to report a plain answer either way. The default is
// on everywhere, including where a package manager owns the install, because a
// check only tells the user a newer release exists.
func TestHandleSettings_UpdateCheckRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		packaged bool
	}{
		{name: "standalone install defaults to on"},
		{name: "package manager install also defaults to on", packaged: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
			mockPlatform.On("ID").Return("test-platform").Maybe()
			mockPlatform.On("ManagedByPackageManager").Return(tt.packaged).Maybe()

			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)

			appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
			t.Cleanup(func() { drainCh(ns) })

			env := requests.RequestEnv{
				Context:  context.Background(),
				Platform: mockPlatform,
				Config:   cfg,
				State:    appState,
				IsLocal:  true,
			}

			result, err := HandleSettings(env)
			require.NoError(t, err)
			resp, ok := result.(models.SettingsResponse)
			require.True(t, ok)
			assert.True(t, resp.UpdateCheck)

			// An explicit choice has to survive, including when it matches the
			// default it is overriding.
			for _, want := range []bool{false, true} {
				paramsJSON, err := json.Marshal(models.UpdateSettingsParams{UpdateCheck: &want})
				require.NoError(t, err)
				env.Params = paramsJSON

				_, err = HandleSettingsUpdate(env)
				require.NoError(t, err)
				assert.Equal(t, want, cfg.UpdateCheck())

				result, err = HandleSettings(env)
				require.NoError(t, err)
				resp, ok = result.(models.SettingsResponse)
				require.True(t, ok)
				assert.Equal(t, want, resp.UpdateCheck)
			}
		})
	}
}

// TestHandleSettingsUpdate_ReaderConnectionsWithIDSource tests that IDSource
// field is preserved when updating reader connections.
func TestHandleSettingsUpdate_ReaderConnectionsWithIDSource(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	params := models.UpdateSettingsParams{
		ReadersConnect: &[]models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", IDSource: "uid"},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	// Verify config was updated with IDSource
	readers := cfg.Readers().Connect
	assert.Len(t, readers, 1)
	assert.Equal(t, "pn532", readers[0].Driver)
	assert.Equal(t, "/dev/ttyUSB0", readers[0].Path)
	assert.Equal(t, "uid", readers[0].IDSource)
}

// TestHandleSettingsUpdate_ReaderConnectionFeatures tests that a reader
// connection's features survive a settings round trip, so a client that
// echoes the list back does not drop them, and that unknown names are
// rejected.
func TestHandleSettingsUpdate_ReaderConnectionReceiverGain(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context: context.Background(), Platform: mockPlatform, Config: cfg, State: appState, IsLocal: true,
	}
	update := func(conn string) error {
		request := env
		request.Params = json.RawMessage(`{"readersConnect":[` + conn + `]}`)
		_, updateErr := HandleSettingsUpdate(request)
		return updateErr
	}
	gain := func() int { return cfg.Readers().Connect[0].ReceiverGain }

	require.NoError(t, update(`{"driver":"pn532i2c","path":"/dev/i2c-1","receiverGain":33}`))
	assert.Equal(t, 33, gain())

	require.NoError(t, update(`{"driver":"pn532i2c","path":"/dev/i2c-1"}`))
	assert.Equal(t, 33, gain(), "a client that does not know the field keeps it")

	require.Error(t, update(`{"driver":"pn532i2c","path":"/dev/i2c-1","receiverGain":30}`))
	assert.Equal(t, 33, gain())

	result, err := HandleSettings(env)
	require.NoError(t, err)
	response, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	require.NotNil(t, response.ReadersConnect[0].ReceiverGain)
	assert.Equal(t, 33, *response.ReadersConnect[0].ReceiverGain)

	require.NoError(t, update(`{"driver":"pn532i2c","path":"/dev/i2c-1","receiverGain":0}`))
	assert.Zero(t, gain())
}

// TestHandleSettingsUpdate_ReceiverGainNeedsRestart checks a client is told that
// a connected reader does not take a new gain at once.
func TestHandleSettingsUpdate_ReceiverGainNeedsRestart(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })
	update := func(params string) map[string][]string {
		result, updateErr := HandleSettingsUpdate(requests.RequestEnv{
			Context: context.Background(), Platform: mockPlatform, Config: cfg, State: appState, IsLocal: true,
			Params: json.RawMessage(params),
		})
		require.NoError(t, updateErr)
		updated, ok := result.(models.UpdateSettingsResult)
		require.True(t, ok)
		return updated.Applied
	}
	const withGain = `{"readersConnect":[{"driver":"pn532i2c","path":"/dev/i2c-1","receiverGain":33}]}`

	assert.Empty(t, update(withGain)["readersConnect"], "a reader not yet open gets it when it opens")

	reader := mocks.NewMockReader()
	reader.On("Metadata").Return(corereaders.DriverMetadata{ID: "pn532i2c"})
	reader.On("IDs").Return([]string{"pn532i2c"})
	reader.On("ReaderID").Return("pn532-1")
	reader.On("Path").Return("/dev/i2c-1")
	reader.On("Connected").Return(true).Maybe()
	reader.On("Info").Return("PN532").Maybe()
	reader.On("Capabilities").Return([]corereaders.Capability{}).Maybe()
	reader.On("Close").Return(nil).Maybe()
	appState.SetReader(reader)

	assert.Empty(t, update(withGain)["readersConnect"], "nothing changed")
	assert.Equal(t, []string{models.SettingNeedsRestart},
		update(`{"readersConnect":[{"driver":"pn532i2c","path":"/dev/i2c-1","receiverGain":23}]}`)["readersConnect"])
}

// TestHandleSettingsUpdate_ReaderDriversKeepOtherSettings checks that saving a
// driver's settings keeps those the API does not carry.
func TestHandleSettingsUpdate_ReaderDriversKeepOtherSettings(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	features := []string{config.ReaderFeatureFeliCa}
	cfg.SetReaderDrivers(map[string]config.DriverConfig{
		"pn532":      {ReceiverGain: 33, Features: &features, ScanMode: config.ScanModeHold},
		"zapdisplay": {Rotation: config.RotationHalf},
	})
	require.NoError(t, cfg.Save())
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Context: context.Background(), Platform: mockPlatform, Config: cfg, State: appState, IsLocal: true,
		Params: json.RawMessage(`{"readersDrivers":[
			{"id":"pn532","enabled":true},{"id":"libnfcauto"},{"id":"zapdisplay"}
		]}`),
	})
	require.NoError(t, err)
	require.NoError(t, cfg.Load())

	drivers := cfg.Readers().Drivers
	assert.Equal(t, 33, drivers["pn532"].ReceiverGain)
	assert.Equal(t, &features, drivers["pn532"].Features)
	assert.Equal(t, config.RotationHalf, drivers["zapdisplay"].Rotation)
	assert.Empty(t, drivers["pn532"].ScanMode, "a setting the API carries is replaced")
	assert.Zero(t, drivers["libnfcauto"].ReceiverGain)
}

func TestHandleSettingsUpdate_ReaderConnectionFeatures(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	update := func(conns []models.ReaderConnection) error {
		paramsJSON, marshalErr := json.Marshal(models.UpdateSettingsParams{ReadersConnect: &conns})
		require.NoError(t, marshalErr)
		_, updateErr := HandleSettingsUpdate(requests.RequestEnv{
			Context:  context.Background(),
			Platform: mockPlatform,
			Config:   cfg,
			State:    appState,
			Params:   paramsJSON,
			IsLocal:  true,
		})
		return updateErr
	}

	none := []string{}
	require.NoError(t, update([]models.ReaderConnection{
		{Driver: "pn532", Path: "/dev/ttyUSB0", Features: &[]string{" FeliCa ", "felica"}},
		{Driver: "pn532", Path: "/dev/ttyUSB1", Features: &none},
		{Driver: "pn532", Path: "/dev/ttyUSB2"},
	}))

	readers := cfg.Readers().Connect
	require.Len(t, readers, 3)
	require.NotNil(t, readers[0].Features)
	assert.Equal(t, []string{config.ReaderFeatureFeliCa}, *readers[0].Features)
	require.NotNil(t, readers[1].Features)
	assert.Empty(t, *readers[1].Features)
	assert.Nil(t, readers[2].Features)

	result, err := HandleSettings(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	})
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	require.Len(t, resp.ReadersConnect, 3)
	require.NotNil(t, resp.ReadersConnect[0].Features)
	assert.Equal(t, []string{config.ReaderFeatureFeliCa}, *resp.ReadersConnect[0].Features)
	require.NotNil(t, resp.ReadersConnect[1].Features)
	assert.Empty(t, *resp.ReadersConnect[1].Features)
	assert.Nil(t, resp.ReadersConnect[2].Features)

	err = update([]models.ReaderConnection{
		{Driver: "pn532", Path: "/dev/ttyUSB0", Features: &[]string{"felicia"}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "felicia")
	assert.Len(t, cfg.Readers().Connect, 3, "a rejected update changes nothing")

	// A config.toml written for a newer Core can name features this one
	// does not know. settings leaves them out, so echoing the list back
	// through settings.update is accepted.
	require.NoError(t, cfg.LoadTOML("[[readers.connect]]\ndriver = \"pn532\"\n"+
		"path = \"/dev/ttyUSB0\"\nfeatures = [\"FeliCa\", \"future_feature\"]\n\n"+
		"[[readers.connect]]\ndriver = \"pn532\"\npath = \"/dev/ttyUSB1\"\nfeatures = [\"future_feature\"]\n"))
	result, err = HandleSettings(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	})
	require.NoError(t, err)
	resp, ok = result.(models.SettingsResponse)
	require.True(t, ok)
	require.Len(t, resp.ReadersConnect, 2)
	require.NotNil(t, resp.ReadersConnect[0].Features)
	assert.Equal(t, []string{config.ReaderFeatureFeliCa}, *resp.ReadersConnect[0].Features)
	require.NotNil(t, resp.ReadersConnect[1].Features)
	assert.Empty(t, *resp.ReadersConnect[1].Features)
	require.NoError(t, update(resp.ReadersConnect))
}

// TestHandleSettings_ReaderConnectionsEnabled tests that the enabled field
// is passed through in the settings response.
func TestHandleSettingsUpdate_NonLocalBackupSettingsRejectBeforeMutation(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	cfg.SetDebugLogging(false)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	debugLogging := true
	backupRemoteEnabled := true
	backupRemoteAutoBackup := false
	playtimeSyncEnabled := true
	librarySyncEnabled := true
	remoteControlEnabled := true
	params := models.UpdateSettingsParams{
		DebugLogging:           &debugLogging,
		BackupRemoteEnabled:    &backupRemoteEnabled,
		BackupRemoteAutoBackup: &backupRemoteAutoBackup,
		PlaytimeSyncEnabled:    &playtimeSyncEnabled,
		LibrarySyncEnabled:     &librarySyncEnabled,
		RemoteControlEnabled:   &remoteControlEnabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:    context.Background(),
		Platform:   mockPlatform,
		Config:     cfg,
		State:      appState,
		Params:     paramsJSON,
		PlatformID: platformids.Mister,
		IsLocal:    false,
	}

	_, err = HandleSettingsUpdate(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "online settings require a local or admin client")
	assert.False(t, cfg.DebugLogging(), "non-local rejection must happen before any mutation")
	assert.False(t, cfg.BackupRemoteEnabled())
	assert.True(t, cfg.BackupRemoteAutoBackup())
	assert.False(t, cfg.PlaytimeSyncEnabled(), "consent setting must not change on rejected request")
	assert.False(t, cfg.LibrarySyncEnabled())
	assert.False(t, cfg.RemoteControlEnabled())

	// A remote member client is rejected the same way.
	env.ClientRole = string(permissions.RoleMember)
	_, err = HandleSettingsUpdate(env)
	require.Error(t, err)
	assert.False(t, cfg.BackupRemoteEnabled())
	assert.False(t, cfg.PlaytimeSyncEnabled())
	assert.False(t, cfg.LibrarySyncEnabled())
	assert.False(t, cfg.RemoteControlEnabled())

	// A paired admin client is as privileged as a local connection.
	env.ClientRole = string(permissions.RoleAdmin)
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.True(t, cfg.BackupRemoteEnabled())
	assert.False(t, cfg.BackupRemoteAutoBackup())
	assert.True(t, cfg.PlaytimeSyncEnabled())
	assert.True(t, cfg.LibrarySyncEnabled())
	assert.True(t, cfg.RemoteControlEnabled())
}

func TestHandleSettingsUpdate_LibrarySyncRequiresLocalOrAdmin(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	enabled := true
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{LibrarySyncEnabled: &enabled})
	require.NoError(t, err)
	env := requests.RequestEnv{
		Context:    context.Background(),
		Platform:   mockPlatform,
		Config:     cfg,
		State:      appState,
		Params:     paramsJSON,
		PlatformID: platformids.Mister,
		ClientRole: string(permissions.RoleMember),
	}

	_, err = HandleSettingsUpdate(env)
	require.Error(t, err)
	assert.False(t, cfg.LibrarySyncEnabled())

	env.IsLocal = true
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.True(t, cfg.LibrarySyncEnabled())
}

func TestHandleSettings_ReaderConnectionsEnabled(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	f := false
	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Readers: config.Readers{
			Connect: []config.ReadersConnect{
				{Driver: "pn532"},
				{Driver: "externaldrive", Enabled: &f},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)

	require.Len(t, resp.ReadersConnect, 2)
	assert.Nil(t, resp.ReadersConnect[0].Enabled)
	require.NotNil(t, resp.ReadersConnect[1].Enabled)
	assert.False(t, *resp.ReadersConnect[1].Enabled)
}

// TestHandleSettingsUpdate_ReaderConnectionsEnabled tests that the enabled
// field is preserved when updating reader connections via the API.
func TestHandleSettingsUpdate_ReaderConnectionsEnabled(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	f := false
	tr := true
	params := models.UpdateSettingsParams{
		ReadersConnect: &[]models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0"},
			{Driver: "externaldrive", Enabled: &tr},
			{Driver: "libnfc", Enabled: &f},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	readers := cfg.Readers().Connect
	require.Len(t, readers, 3)
	assert.Nil(t, readers[0].Enabled, "nil enabled should pass through")
	require.NotNil(t, readers[1].Enabled)
	assert.True(t, *readers[1].Enabled, "explicit true should pass through")
	require.NotNil(t, readers[2].Enabled)
	assert.False(t, *readers[2].Enabled, "explicit false should pass through")
}

func TestHandleSettings_LaunchGuardDefaults(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)

	assert.False(t, resp.LaunchGuardEnabled)
	assert.InDelta(t, 15, resp.LaunchGuardTimeout, 0)
	assert.InDelta(t, 0, resp.LaunchGuardDelay, 0)
	assert.False(t, resp.LaunchGuardRequireConfirm)
}

func TestHandleSettingsUpdate_LaunchGuard(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	enabled := true
	timeout := float32(30)
	delay := float32(10)
	requireConfirm := true
	params := models.UpdateSettingsParams{
		LaunchGuardEnabled:        &enabled,
		LaunchGuardTimeout:        &timeout,
		LaunchGuardDelay:          &delay,
		LaunchGuardRequireConfirm: &requireConfirm,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.True(t, cfg.LaunchGuardEnabled())
	assert.InDelta(t, 30, cfg.LaunchGuardTimeout(), 0)
	assert.InDelta(t, 10, cfg.LaunchGuardDelay(), 0)
	assert.True(t, cfg.LaunchGuardRequireConfirm())
}

// TestHandleSettingsUpdate_PreservesExternalEdits verifies that calling
// HandleSettingsUpdate does not overwrite external edits to config.toml.
// Regression test for the pre-save reload introduced for issue #653.
func TestHandleSettingsUpdate_PreservesExternalEdits(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	// Save initial config so the file exists on disk
	err = cfg.Save()
	require.NoError(t, err)

	// Externally modify config.toml to add volume=42
	cfgPath := tmpDir + "/" + config.CfgFile
	data, err := os.ReadFile(cfgPath) //nolint:gosec // test path from t.TempDir()
	require.NoError(t, err)
	content := strings.Replace(string(data),
		"scan_feedback = false", "scan_feedback = false\nvolume = 42", 1)
	content += `

[[systems.category]]
name = "Favorite Systems"
systems = ["SNES"]
`
	require.NotEqual(t, string(data), content, "replacement should have occurred")
	err = os.WriteFile(cfgPath, []byte(content), 0o600) //nolint:gosec // test path
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	// Call HandleSettingsUpdate changing a different field (error_reporting)
	enabled := true
	params := models.UpdateSettingsParams{
		ErrorReporting: &enabled,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	// Both the external edit and the API change should be present
	assert.Equal(t, 42, cfg.AudioVolume(), "external volume edit should survive settings update")
	assert.True(t, cfg.ErrorReporting(), "API change should be applied")
	assert.Equal(t, []string{"Console", "Favorite Systems"},
		cfg.SystemCategoryResolver().ForSystem("SNES", "Console"),
		"external category edit should survive settings update")
}

func TestHandleSettings_AudioVolumeDefault(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)

	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)

	assert.Equal(t, 100, resp.AudioVolume, "audioVolume should default to 100")
}

func TestHandleSettingsUpdate_AudioVolume(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()

	vol := 50
	params := models.UpdateSettingsParams{
		AudioVolume: &vol,
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Player:   mockPlayer,
		Params:   paramsJSON,
		IsLocal:  true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.Equal(t, 50, cfg.AudioVolume())
	mockPlayer.AssertCalled(t, "SetVolume", 0.5)
}

func TestHandleSettingsReload_DoesNotRefreshLaunchers(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := "/data"
	configDir := "/config"
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	require.NoError(t, memFS.Fs.MkdirAll(dataDir+"/"+config.MappingsDir, 0o750))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
	refreshable := &refreshableMockPlatform{MockPlatform: mockPlatform}

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: refreshable,
		Config:   cfg,
	}

	result, err := HandleSettingsReload(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)
	assert.Zero(t, refreshable.refreshCalls)

	mockPlatform.AssertExpectations(t)
}

func TestHandleSettingsReload_DoesNotDuplicateMappings(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := "data"
	configDir := "config"
	mappingsDir := filepath.Join(dataDir, config.MappingsDir)
	require.NoError(t, memFS.WriteFile(filepath.Join(mappingsDir, "test.toml"), []byte(`
[[mappings.entry]]
match_pattern = "file-pattern"
zapscript = "**launch:file"
`), 0o600))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)
	require.NoError(t, cfg.LoadMappings(mappingsDir))

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
	}

	for range 2 {
		result, reloadErr := HandleSettingsReload(env)
		require.NoError(t, reloadErr)
		assert.Equal(t, NoContent{}, result)
		require.Len(t, cfg.Mappings(), 1)
	}

	mockPlatform.AssertExpectations(t)
}

// TestHandleSettings_SystemDefaults verifies the settings response includes
// configured system default launcher overrides.
func TestHandleSettings_SystemDefaults(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Systems: config.Systems{
			Default: []config.SystemsDefault{
				{System: "Genesis", Launcher: "retroarch", BeforeExit: "echo bye"},
				{System: "SNES", Launcher: "snes9x"},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)

	require.Len(t, resp.SystemDefaults, 2)
	assert.Equal(t, "Genesis", resp.SystemDefaults[0].System)
	assert.Equal(t, "retroarch", resp.SystemDefaults[0].Launcher)
	assert.Equal(t, "echo bye", resp.SystemDefaults[0].BeforeExit)
	assert.Equal(t, "SNES", resp.SystemDefaults[1].System)
	assert.Equal(t, "snes9x", resp.SystemDefaults[1].Launcher)
	assert.Empty(t, resp.SystemDefaults[1].BeforeExit)
}

// TestHandleSettingsUpdate_SystemDefaults verifies an update replaces the
// configured system defaults when the launcher reference is known.
func TestHandleSettingsUpdate_SystemDefaults(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "retroarch", SystemID: "Genesis", Groups: []string{"libretro"}},
		{ID: "snes9x", SystemID: "SNES"},
	})

	params := models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{
			{System: "Genesis", Launcher: "retroarch", BeforeExit: "echo bye"},
			{System: "SNES", Launcher: "snes9x"},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	got := cfg.SystemDefaults()
	require.Len(t, got, 2)
	assert.Equal(t, "Genesis", got[0].System)
	assert.Equal(t, "retroarch", got[0].Launcher)
	assert.Equal(t, "echo bye", got[0].BeforeExit)
	assert.Equal(t, "SNES", got[1].System)
	assert.Equal(t, "snes9x", got[1].Launcher)
}

// TestHandleSettingsUpdate_SystemDefaultsKeepPauseOnLaunch covers a field the
// API does not model. An update replaces the whole list, so a client editing a
// launcher used to silently delete pause_on_launch from the user's config file.
func TestHandleSettingsUpdate_SystemDefaultsKeepPauseOnLaunch(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	pauseOnLaunch := false
	cfg.SetSystemDefaults([]config.SystemsDefault{
		{System: "Audio", PauseOnLaunch: &pauseOnLaunch},
		{System: "SNES", Launcher: "snes9x"},
	})
	require.NoError(t, cfg.Save())
	require.False(t, cfg.AudioPauseOnLaunch())

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "snes9x", SystemID: "SNES"},
		{ID: "audioplayer", SystemID: "Audio"},
	})

	params := models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{
			{System: "Audio", Launcher: "audioplayer"},
			{System: "SNES", Launcher: "snes9x"},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	got := cfg.SystemDefaults()
	require.Len(t, got, 2)
	assert.Equal(t, "Audio", got[0].System)
	assert.Equal(t, "audioplayer", got[0].Launcher, "the field the client did send is applied")
	require.NotNil(t, got[0].PauseOnLaunch, "the field the client cannot send survives")
	assert.False(t, *got[0].PauseOnLaunch)
	assert.False(t, cfg.AudioPauseOnLaunch())
}

// TestHandleSettingsUpdate_SystemDefaults_AcceptsGroup verifies a launcher
// group name is accepted as a launcher reference, mirroring config lookup.
func TestHandleSettingsUpdate_SystemDefaults_AcceptsGroup(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "kodi-snes", SystemID: "SNES", Groups: []string{"Kodi", "KodiTV"}},
	})

	params := models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{
			{System: "SNES", Launcher: "kodi"}, // matches group, case-insensitive
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	got := cfg.SystemDefaults()
	require.Len(t, got, 1)
	assert.Equal(t, "kodi", got[0].Launcher)
}

// TestHandleSettingsUpdate_SystemDefaults_RejectsUnknownLauncher verifies the
// handler rejects a payload referencing a launcher that doesn't exist.
func TestHandleSettingsUpdate_SystemDefaults_RejectsUnknownLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Systems: config.Systems{
			Default: []config.SystemsDefault{
				{System: "Genesis", Launcher: "retroarch"},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "retroarch", SystemID: "Genesis"},
	})

	params := models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{
			{System: "SNES", Launcher: "doesnotexist"},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	_, err = HandleSettingsUpdate(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "doesnotexist")

	// Pre-existing config should not have been replaced.
	got := cfg.SystemDefaults()
	require.Len(t, got, 1)
	assert.Equal(t, "Genesis", got[0].System)
	assert.Equal(t, "retroarch", got[0].Launcher)
	assert.Empty(t, got[0].BeforeExit)
}

func launcherPreferenceEnv(
	t *testing.T,
	cfg *config.Instance,
	params *models.UpdateSettingsParams,
) requests.RequestEnv {
	t.Helper()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "retroarch", SystemID: "Genesis", Groups: []string{"libretro"}},
		{ID: "snes9x", SystemID: "SNES"},
	})

	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	return requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}
}

func TestHandleSettings_LauncherPreference(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	env := launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{})
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.NotNil(t, resp.LauncherPreference)
	assert.Empty(t, resp.LauncherPreference)

	cfg.SetLauncherPreference([]string{"snes9x", "libretro", "Native"})
	result, err = HandleSettings(env)
	require.NoError(t, err)
	resp, ok = result.(models.SettingsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"snes9x", "libretro", "Native"}, resp.LauncherPreference)
}

func TestHandleSettingsUpdate_LauncherPreference(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)

	env := launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{
		LauncherPreference: &[]string{"SNES9X", "libretro", "retroarch"},
	})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	assert.Equal(t, []string{"SNES9X", "libretro", "retroarch"}, cfg.LauncherPreference())

	reloaded, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, []string{"SNES9X", "libretro", "retroarch"}, reloaded.LauncherPreference())
}

func TestHandleSettingsUpdate_LauncherPreference_RejectsUnknownAndEmpty(t *testing.T) {
	t.Parallel()

	for name, list := range map[string][]string{
		"unknown": {"snes9x", "doesnotexist"},
		"empty":   {"snes9x", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)
			cfg.SetLauncherPreference([]string{"retroarch"})
			require.NoError(t, cfg.Save())

			env := launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{LauncherPreference: &list})
			_, err = HandleSettingsUpdate(env)
			require.Error(t, err)
			assert.Equal(t, []string{"retroarch"}, cfg.LauncherPreference())
		})
	}
}

// A client that reads the list, reorders it and sends it back must not be
// refused for an entry the config already held, even one this platform lacks.
func TestHandleSettingsUpdate_LauncherPreference_KeepsStoredUnknownEntry(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	cfg.SetLauncherPreference([]string{"RetroDECK", "snes9x"})
	require.NoError(t, cfg.Save())

	env := launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{
		LauncherPreference: &[]string{"snes9x", "retrodeck"},
	})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, []string{"snes9x", "retrodeck"}, cfg.LauncherPreference())
}

func TestHandleSettingsUpdate_LauncherPreference_ClearAndOmit(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	cfg.SetLauncherPreference([]string{"snes9x"})
	require.NoError(t, cfg.Save())

	omit := true
	env := launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{DebugLogging: &omit})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, []string{"snes9x"}, cfg.LauncherPreference())

	env = launcherPreferenceEnv(t, cfg, &models.UpdateSettingsParams{LauncherPreference: &[]string{}})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Empty(t, cfg.LauncherPreference())
}

// TestHandleSettingsUpdate_SystemDefaults_RejectsUnknownSystem verifies the
// validate:"required,system" tag rejects payloads with an unknown system.
func TestHandleSettingsUpdate_SystemDefaults_RejectsUnknownSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Systems: config.Systems{
			Default: []config.SystemsDefault{
				{System: "Genesis", Launcher: "retroarch"},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "retroarch", SystemID: "Genesis"},
	})

	tests := []struct {
		name   string
		system string
	}{
		{name: "empty system rejected by required", system: ""},
		{name: "unknown system rejected by system validator", system: "NotARealSystem"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			params := models.UpdateSettingsParams{
				SystemDefaults: &[]models.SystemDefault{
					{System: tt.system, Launcher: "retroarch"},
				},
			}
			paramsJSON, err := json.Marshal(params)
			require.NoError(t, err)

			env := requests.RequestEnv{
				Context:       context.Background(),
				Platform:      mockPlatform,
				Config:        cfg,
				State:         appState,
				LauncherCache: cache,
				Params:        paramsJSON,
			}

			_, err = HandleSettingsUpdate(env)
			require.Error(t, err)

			// Pre-existing config should not have been replaced.
			got := cfg.SystemDefaults()
			require.Len(t, got, 1)
			assert.Equal(t, "Genesis", got[0].System)
		})
	}
}

// TestHandleSettingsUpdate_SystemDefaults_AllowsEmptyLauncher verifies an
// entry with no launcher (only before_exit) is accepted.
func TestHandleSettingsUpdate_SystemDefaults_AllowsEmptyLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{})

	params := models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{
			{System: "Genesis", BeforeExit: "echo bye"},
		},
	}
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		State:         appState,
		LauncherCache: cache,
		Params:        paramsJSON,
		IsLocal:       true,
	}

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	got := cfg.SystemDefaults()
	require.Len(t, got, 1)
	assert.Empty(t, got[0].Launcher)
	assert.Equal(t, "echo bye", got[0].BeforeExit)
}

func TestHandleSettings_OnlineBaseURLGatedToLocal(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{Platform: mockPlatform, Config: cfg, State: appState, IsLocal: true}
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	require.NotNil(t, resp.OnlineBaseURL)
	assert.Equal(t, config.DefaultOnlineBaseURL, *resp.OnlineBaseURL)
	require.NotNil(t, resp.PlaytimeSyncEnabled)
	assert.False(t, *resp.PlaytimeSyncEnabled)
	require.NotNil(t, resp.LibrarySyncEnabled)
	assert.False(t, *resp.LibrarySyncEnabled)

	env.IsLocal = false
	result, err = HandleSettings(env)
	require.NoError(t, err)
	resp, ok = result.(models.SettingsResponse)
	require.True(t, ok)
	assert.Nil(t, resp.OnlineBaseURL)
	assert.Nil(t, resp.PlaytimeSyncEnabled)
	assert.Nil(t, resp.LibrarySyncEnabled)
}

// TestHandleSettings_ReportsCustomOnlineServer pins that settings reflects
// a non-default online base URL, which the TUI's custom-server warning
// depends on.
func TestHandleSettings_ReportsCustomOnlineServer(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL("https://custom.example.com"))
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	// A local client is also told the image folder, which lives under DataDir.
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{Platform: mockPlatform, Config: cfg, State: appState, IsLocal: true}
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	require.NotNil(t, resp.OnlineBaseURL)
	assert.Equal(t, "https://custom.example.com", *resp.OnlineBaseURL)
}

func TestHandleSettings_UpdateInstallRoundTrip(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		IsLocal:  true,
	}

	// Installing on its own is off until someone asks for it, even on a
	// platform where checking for updates is on by default.
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.True(t, resp.UpdateCheck)
	assert.False(t, resp.UpdateInstall)

	enabled := true
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{UpdateInstall: &enabled})
	require.NoError(t, err)
	env.Params = paramsJSON

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	result, err = HandleSettings(env)
	require.NoError(t, err)
	resp, ok = result.(models.SettingsResponse)
	require.True(t, ok)
	assert.True(t, resp.UpdateInstall)

	disabled := false
	paramsJSON, err = json.Marshal(models.UpdateSettingsParams{UpdateInstall: &disabled})
	require.NoError(t, err)
	env.Params = paramsJSON

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	result, err = HandleSettings(env)
	require.NoError(t, err)
	resp, ok = result.(models.SettingsResponse)
	require.True(t, ok)
	assert.False(t, resp.UpdateInstall)
}

func TestHandleSettingsUpdate_UpdateInstallNeedsChecking(t *testing.T) {
	t.Parallel()

	enabled := true
	disabled := false

	tests := []struct {
		updateCheck    *bool
		name           string
		storedChecking bool
		wantErr        bool
	}{
		{
			name:           "checking already on",
			storedChecking: true,
		},
		{
			name:        "turned on in the same call",
			updateCheck: &enabled,
		},
		{
			name:    "checking off and left off",
			wantErr: true,
		},
		{
			name:        "turned off in the same call",
			updateCheck: &disabled,
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("ID").Return("test-platform").Maybe()
			mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)
			cfg.SetUpdateCheck(tt.storedChecking)
			// The handler reloads config from disk before it writes, so a
			// stored choice has to be on disk to still be there afterwards.
			require.NoError(t, cfg.Save())

			appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
			t.Cleanup(func() { drainCh(ns) })

			paramsJSON, err := json.Marshal(models.UpdateSettingsParams{
				UpdateCheck:   tt.updateCheck,
				UpdateInstall: &enabled,
			})
			require.NoError(t, err)

			env := requests.RequestEnv{
				Context:  context.Background(),
				Platform: mockPlatform,
				Config:   cfg,
				State:    appState,
				Params:   paramsJSON,
				IsLocal:  true,
			}

			_, err = HandleSettingsUpdate(env)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "automatic update checking")
				// The refusal comes before anything is written, so the device
				// is not left installing updates it never checks for.
				assert.False(t, cfg.UpdateInstall())
				return
			}
			require.NoError(t, err)
			assert.True(t, cfg.UpdateInstall())
		})
	}
}

func TestHandleSettingsUpdate_ConcurrentIndependentChanges(t *testing.T) {
	t.Parallel()

	fs := &configOpenTrackingFS{
		Fs:    afero.NewMemMapFs(),
		opens: make(chan struct{}, 1),
	}
	cfg, err := config.NewConfigWithFs(t.TempDir(), config.Values{}, fs)
	require.NoError(t, err)

	volumeEntered := make(chan struct{})
	releaseVolume := make(chan struct{})
	player := mocks.NewMockPlayer()
	player.On("SetVolume", 0.25).Run(func(mock.Arguments) {
		close(volumeEntered)
		<-releaseVolume
	}).Return().Once()

	volume := 25
	debugLogging := true
	firstParams, err := json.Marshal(models.UpdateSettingsParams{
		AudioVolume:  &volume,
		DebugLogging: &debugLogging,
	})
	require.NoError(t, err)
	errorReporting := true
	secondParams, err := json.Marshal(models.UpdateSettingsParams{ErrorReporting: &errorReporting})
	require.NoError(t, err)

	firstResult := make(chan error, 1)
	go func() {
		_, updateErr := HandleSettingsUpdate(requests.RequestEnv{
			Context: context.Background(), Config: cfg, Player: player, Params: firstParams, IsLocal: true,
		})
		firstResult <- updateErr
	}()

	select {
	case <-volumeEntered:
	case <-time.After(time.Second):
		t.Fatal("first settings update did not reach its runtime side effect")
	}

	fs.track.Store(true)
	secondStarted := make(chan struct{})
	secondResult := make(chan error, 1)
	go func() {
		close(secondStarted)
		_, updateErr := HandleSettingsUpdate(requests.RequestEnv{
			Context: context.Background(), Config: cfg, Params: secondParams, IsLocal: true,
		})
		secondResult <- updateErr
	}()
	<-secondStarted

	select {
	case <-fs.opens:
		close(releaseVolume)
		t.Fatal("second settings update loaded config before first update completed")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseVolume)

	select {
	case updateErr := <-firstResult:
		require.NoError(t, updateErr)
	case <-time.After(time.Second):
		t.Fatal("first settings update did not complete")
	}
	select {
	case updateErr := <-secondResult:
		require.NoError(t, updateErr)
	case <-time.After(time.Second):
		t.Fatal("second settings update did not complete")
	}

	require.NoError(t, cfg.Load())
	assert.True(t, cfg.DebugLogging())
	assert.True(t, cfg.ErrorReporting())
	assert.Equal(t, volume, cfg.AudioVolume())
	player.AssertExpectations(t)
}

func TestHandleSettingsUpdate_UpdateInstallReloadsChecking(t *testing.T) {
	t.Parallel()

	enabled := true
	disabled := false
	tests := []struct {
		requestCheck   *bool
		name           string
		diskChecking   bool
		memoryChecking bool
		wantChecking   bool
		wantErr        bool
	}{
		{
			name:           "disk enabled overrides stale disabled memory",
			diskChecking:   true,
			memoryChecking: false,
			wantChecking:   true,
		},
		{
			name:           "disk disabled overrides stale enabled memory",
			diskChecking:   false,
			memoryChecking: true,
			wantErr:        true,
		},
		{
			name:           "request enable overrides disabled disk",
			diskChecking:   false,
			memoryChecking: true,
			requestCheck:   &enabled,
			wantChecking:   true,
		},
		{
			name:           "request disable overrides enabled disk",
			diskChecking:   true,
			memoryChecking: false,
			requestCheck:   &disabled,
			wantErr:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("ID").Return("test-platform").Maybe()

			cfg, err := config.NewConfigWithFs(t.TempDir(), config.Values{}, afero.NewMemMapFs())
			require.NoError(t, err)
			cfg.SetUpdateCheck(tt.diskChecking)
			require.NoError(t, cfg.Save())
			cfg.SetUpdateCheck(tt.memoryChecking)

			appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
			t.Cleanup(appState.StopService)
			t.Cleanup(func() { drainCh(ns) })

			paramsJSON, err := json.Marshal(models.UpdateSettingsParams{
				UpdateCheck:   tt.requestCheck,
				UpdateInstall: &enabled,
			})
			require.NoError(t, err)

			_, err = HandleSettingsUpdate(requests.RequestEnv{
				Context:  context.Background(),
				Platform: mockPlatform,
				Config:   cfg,
				State:    appState,
				Params:   paramsJSON,
				IsLocal:  true,
			})
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "automatic update checking")
				assert.False(t, cfg.UpdateInstall())
				assert.Equal(t, tt.diskChecking, cfg.UpdateCheck())
				return
			}

			require.NoError(t, err)
			assert.True(t, cfg.UpdateInstall())
			assert.Equal(t, tt.wantChecking, cfg.UpdateCheck())
		})
	}
}

// A settings round-trip rebuilds the reader connection slice from the API
// model, so scan_mode has to survive both conversions or an unrelated settings
// edit would silently wipe a configured per-reader mode.
func TestHandleSettings_ReaderConnectionScanModeRoundTrip(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Readers: config.Readers{
			Connect: []config.ReadersConnect{
				{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: config.ScanModeHold},
				{Driver: "libnfc", Path: "/dev/ttyUSB1", ScanMode: config.ScanModeTrack, Name: "slot2"},
			},
		},
	})
	require.NoError(t, err)

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	readEnv := requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   []byte(`{}`),
	}

	result, err := HandleSettings(readEnv)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	require.Len(t, resp.ReadersConnect, 2)
	assert.Equal(t, config.ScanModeHold, resp.ReadersConnect[0].ScanMode)
	assert.Nil(t, resp.ReadersConnect[0].Name)
	assert.Equal(t, config.ScanModeTrack, resp.ReadersConnect[1].ScanMode)
	require.NotNil(t, resp.ReadersConnect[1].Name)
	assert.Equal(t, "slot2", *resp.ReadersConnect[1].Name)

	// Write the response straight back, as a client editing any other setting
	// on the same screen would.
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{
		ReadersConnect: &resp.ReadersConnect,
	})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	})
	require.NoError(t, err)

	stored := cfg.Readers().Connect
	require.Len(t, stored, 2)
	assert.Equal(t, config.ScanModeHold, stored[0].ScanMode)
	assert.Equal(t, config.ScanModeTrack, stored[1].ScanMode)
	assert.Equal(t, "slot2", stored[1].Name)
	assert.Equal(t, config.ScanModeHold, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
}

// scanMode reaches the config file verbatim, so the handler is what has to
// stop a typo getting there. Its validate tag never ran: without `dive` on the
// slice the validator stops at it and no element tag is consulted.
func TestHandleSettingsUpdate_ReaderConnectionScanModeValidation(t *testing.T) {
	t.Parallel()

	newEnv := func(t *testing.T) (*config.Instance, requests.RequestEnv) {
		t.Helper()
		mockPlatform := mocks.NewMockPlatform()
		mockPlatform.On("ID").Return("test-platform").Maybe()
		mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

		cfg, err := config.NewConfig(t.TempDir(), config.Values{})
		require.NoError(t, err)
		appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
		t.Cleanup(func() { drainCh(ns) })

		return cfg, requests.RequestEnv{
			Context:  context.Background(),
			Platform: mockPlatform,
			Config:   cfg,
			State:    appState,
			IsLocal:  true,
		}
	}

	update := func(t *testing.T, env requests.RequestEnv, conns []models.ReaderConnection) error {
		t.Helper()
		paramsJSON, err := json.Marshal(models.UpdateSettingsParams{ReadersConnect: &conns})
		require.NoError(t, err)
		env.Params = paramsJSON
		_, updateErr := HandleSettingsUpdate(env)
		return updateErr
	}

	t.Run("rejects an unrecognised mode", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		err := update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: "banana"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "banana")
		assert.Empty(t, cfg.Readers().Connect, "a rejected update must not be written")
	})

	// The rejection happens in the handler's pre-flight block, so nothing else
	// in the same request is applied either.
	t.Run("a rejected mode leaves the rest of the request unapplied", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		before := cfg.DebugLogging()
		conns := []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: "banana"},
		}
		debug := !before
		paramsJSON, err := json.Marshal(models.UpdateSettingsParams{
			ReadersConnect: &conns,
			DebugLogging:   &debug,
		})
		require.NoError(t, err)
		env.Params = paramsJSON
		_, updateErr := HandleSettingsUpdate(env)
		require.Error(t, updateErr)
		assert.Equal(t, before, cfg.DebugLogging(),
			"an invalid scanMode must not leave other settings half applied")
	})

	t.Run("rejects an empty driver", func(t *testing.T) {
		t.Parallel()
		_, env := newEnv(t)
		err := update(t, env, []models.ReaderConnection{
			{Driver: "", Path: "/dev/ttyUSB0"},
		})
		require.Error(t, err)
	})

	// A config file tolerates any spelling of the mode, and `settings` hands
	// back what the file holds, so a round trip of a hand-edited file must not
	// be rejected. It is stored canonically from then on.
	t.Run("accepts and canonicalises other spellings", func(t *testing.T) {
		t.Parallel()
		for _, spelling := range []string{"HOLD", "Hold", "  hold  "} {
			cfg, env := newEnv(t)
			require.NoError(t, update(t, env, []models.ReaderConnection{
				{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: spelling},
			}), "spelling %q must be accepted", spelling)
			stored := cfg.Readers().Connect
			require.Len(t, stored, 1)
			assert.Equal(t, config.ScanModeHold, stored[0].ScanMode,
				"spelling %q must be stored canonically", spelling)
		}
	})

	t.Run("an empty mode stays empty", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		require.NoError(t, update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0"},
		}))
		stored := cfg.Readers().Connect
		require.Len(t, stored, 1)
		assert.Empty(t, stored[0].ScanMode)
	})

	t.Run("accepts track and names", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		slot := "slot1"
		require.NoError(t, update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: "Track", Name: &slot},
		}))
		stored := cfg.Readers().Connect
		require.Len(t, stored, 1)
		assert.Equal(t, config.ScanModeTrack, stored[0].ScanMode)
		assert.Equal(t, "slot1", stored[0].Name)
	})

	// A client that predates names sends none; the names in the file stay.
	t.Run("a missing name keeps the stored one and an empty name clears it", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		slot := "slot1"
		require.NoError(t, update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", Name: &slot},
		}))
		require.NoError(t, update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: config.ScanModeTrack},
		}))
		assert.Equal(t, "slot1", cfg.Readers().Connect[0].Name)

		cleared := ""
		require.NoError(t, update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", Name: &cleared},
		}))
		assert.Empty(t, cfg.Readers().Connect[0].Name)
	})

	t.Run("rejects an invalid name", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		bad := "slot,1"
		err := update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", Name: &bad},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "slot,1")
		assert.Equal(t, models.ErrorCategoryInvalidParams, models.ErrorCategoryOf(err))
		assert.Empty(t, cfg.Readers().Connect)
	})

	// A readers playlist finds a slot by name, so two slots cannot share one.
	t.Run("rejects a name used twice", func(t *testing.T) {
		t.Parallel()
		cfg, env := newEnv(t)
		a, b := "slot1", "SLOT1"
		err := update(t, env, []models.ReaderConnection{
			{Driver: "pn532", Path: "/dev/ttyUSB0", Name: &a},
			{Driver: "pn532", Path: "/dev/ttyUSB1", Name: &b},
		})
		require.Error(t, err)
		assert.Equal(t, models.ErrorCategoryInvalidParams, models.ErrorCategoryOf(err))
		assert.Empty(t, cfg.Readers().Connect)
	})
}

// A connection sent without a name keeps the name the config file gives it,
// as the file holds it when the update is saved: one renamed by hand since
// the last load, or written with another spelling of its driver.
func TestHandleSettingsUpdate_ReaderNameComesFromTheFileOnDisk(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{
		Readers: config.Readers{Connect: []config.ReadersConnect{
			{Driver: "pn532", Path: "/dev/ttyUSB0", Name: "slot1"},
		}},
	})
	require.NoError(t, err)
	require.NoError(t, cfg.Save())

	cfgPath := filepath.Join(tmpDir, config.CfgFile)
	data, err := os.ReadFile(cfgPath) //nolint:gosec // test path from t.TempDir()
	require.NoError(t, err)
	edited := strings.Replace(string(data), "name = 'slot1'", "name = 'left'", 1)
	edited = strings.Replace(edited, "driver = 'pn532'", "driver = 'PN_532'", 1)
	require.NotEqual(t, string(data), edited)
	require.NoError(t, os.WriteFile(cfgPath, []byte(edited), 0o600)) //nolint:gosec // test path from t.TempDir()

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })
	conns := []models.ReaderConnection{{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: config.ScanModeTrack}}
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{ReadersConnect: &conns})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	})
	require.NoError(t, err)

	stored := cfg.Readers().Connect
	require.Len(t, stored, 1)
	assert.Equal(t, "left", stored[0].Name)
	assert.Equal(t, config.ScanModeTrack, stored[0].ScanMode)
}

func TestHandleSettingsUpdate_RefusesToOverwriteUnloadableConfig(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	cfgPath := filepath.Join(tmpDir, config.CfgFile)
	broken := []byte("debug_logging = true\n[audio\nvolume = 42\n")
	require.NoError(t, os.WriteFile(cfgPath, broken, 0o600))

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	enabled := true
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{ErrorReporting: &enabled})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	})
	require.Error(t, err)
	// A hand-edited file with a syntax error is the user's to fix: it goes
	// back to them with the parse position and stays out of error reports.
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryExecutionFailed, clientErr.Category)
	require.ErrorIs(t, err, config.ErrInvalidConfigFile)

	onDisk, err := os.ReadFile(cfgPath) //nolint:gosec // test path from t.TempDir()
	require.NoError(t, err)
	assert.Equal(t, string(broken), string(onDisk), "a config file that fails to load must not be overwritten")
	assert.False(t, cfg.ErrorReporting(), "a refused update must not change the running config")
}

func TestHandleSettingsReload_UnparseableConfigIsClientError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, config.CfgFile), []byte("[audio\n"), 0o600))

	_, err = HandleSettingsReload(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		IsLocal:  true,
	})
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryExecutionFailed, clientErr.Category)
	require.ErrorIs(t, err, config.ErrInvalidConfigFile)
}

func TestHandlePlaytimeLimitsUpdate_RefusesToOverwriteUnloadableConfig(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	cfgPath := filepath.Join(tmpDir, config.CfgFile)
	broken := []byte("debug_logging = true\n[playtime\n")
	require.NoError(t, os.WriteFile(cfgPath, broken, 0o600))

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	retention := 30
	paramsJSON, err := json.Marshal(models.UpdatePlaytimeLimitsParams{Retention: &retention})
	require.NoError(t, err)

	_, err = HandlePlaytimeLimitsUpdate(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	})
	require.Error(t, err)

	onDisk, err := os.ReadFile(cfgPath) //nolint:gosec // test path from t.TempDir()
	require.NoError(t, err)
	assert.Equal(t, string(broken), string(onDisk), "a config file that fails to load must not be overwritten")
}

func TestHandleSettingsUpdate_KeepsInlineCustomLaunchers(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()

	tmpDir := t.TempDir()
	cfg, err := config.NewConfig(tmpDir, config.Values{})
	require.NoError(t, err)

	cfgPath := filepath.Join(tmpDir, config.CfgFile)
	data, err := os.ReadFile(cfgPath) //nolint:gosec // test path from t.TempDir()
	require.NoError(t, err)
	content := string(data) + `
[[launchers.custom]]
id = "InlineTools"
kind = "virtual_system"
name = "Inline Tools"
execute = "echo inline"
`
	require.NoError(t, os.WriteFile(cfgPath, []byte(content), 0o600)) //nolint:gosec // test path from t.TempDir()

	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })

	enabled := true
	paramsJSON, err := json.Marshal(models.UpdateSettingsParams{ErrorReporting: &enabled})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(requests.RequestEnv{
		Context:  context.Background(),
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		Params:   paramsJSON,
		IsLocal:  true,
	})
	require.NoError(t, err)

	require.NoError(t, cfg.Load(), "reload as a restart would")
	launchers := cfg.CustomLaunchers()
	require.Len(t, launchers, 1, "settings.update must not delete inline custom launchers from config.toml")
	assert.Equal(t, "InlineTools", launchers[0].ID)
}

func TestHandlePlaytimeLimitsUpdate_WaitsForSettingsUpdate(t *testing.T) {
	t.Parallel()

	fs := &configOpenTrackingFS{
		Fs:    afero.NewMemMapFs(),
		opens: make(chan struct{}, 1),
	}
	cfg, err := config.NewConfigWithFs(t.TempDir(), config.Values{}, fs)
	require.NoError(t, err)

	volumeEntered := make(chan struct{})
	releaseVolume := make(chan struct{})
	player := mocks.NewMockPlayer()
	player.On("SetVolume", 0.25).Run(func(mock.Arguments) {
		close(volumeEntered)
		<-releaseVolume
	}).Return().Once()

	volume := 25
	settingsParams, err := json.Marshal(models.UpdateSettingsParams{AudioVolume: &volume})
	require.NoError(t, err)
	retention := 45
	playtimeParams, err := json.Marshal(models.UpdatePlaytimeLimitsParams{Retention: &retention})
	require.NoError(t, err)

	settingsResult := make(chan error, 1)
	go func() {
		_, updateErr := HandleSettingsUpdate(requests.RequestEnv{
			Context: context.Background(), Config: cfg, Player: player, Params: settingsParams, IsLocal: true,
		})
		settingsResult <- updateErr
	}()

	select {
	case <-volumeEntered:
	case <-time.After(time.Second):
		t.Fatal("settings update did not reach its runtime side effect")
	}

	fs.track.Store(true)
	playtimeStarted := make(chan struct{})
	playtimeResult := make(chan error, 1)
	go func() {
		close(playtimeStarted)
		_, updateErr := HandlePlaytimeLimitsUpdate(requests.RequestEnv{
			Context: context.Background(), Config: cfg, Params: playtimeParams, IsLocal: true,
		})
		playtimeResult <- updateErr
	}()
	<-playtimeStarted

	select {
	case <-fs.opens:
		close(releaseVolume)
		t.Fatal("playtime limits update loaded config before the settings update completed")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseVolume)

	select {
	case updateErr := <-settingsResult:
		require.NoError(t, updateErr)
	case <-time.After(time.Second):
		t.Fatal("settings update did not complete")
	}
	select {
	case updateErr := <-playtimeResult:
		require.NoError(t, updateErr)
	case <-time.After(time.Second):
		t.Fatal("playtime limits update did not complete")
	}

	require.NoError(t, cfg.Load())
	assert.Equal(t, volume, cfg.AudioVolume())
	assert.Equal(t, retention, cfg.PlaytimeRetention())
	player.AssertExpectations(t)
}

func musicSettingsEnv(t *testing.T, cfg *config.Instance, params *models.UpdateSettingsParams) requests.RequestEnv {
	t.Helper()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { drainCh(ns) })
	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()
	env := requests.RequestEnv{
		Context:         context.Background(),
		Platform:        mockPlatform,
		Config:          cfg,
		State:           appState,
		Player:          mockPlayer,
		PlaybackManager: newStubPlaybackManager(mediaslot.Background, audio.PlaybackState{}),
		IsLocal:         true,
	}
	if params != nil {
		paramsJSON, err := json.Marshal(params)
		require.NoError(t, err)
		env.Params = paramsJSON
	}
	return env
}

func TestHandleSettings_MusicDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	cfg.SetAudioVolume(70)
	env := musicSettingsEnv(t, cfg, nil)
	if pl, ok := env.Platform.(*mocks.MockPlatform); ok {
		pl.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	}

	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.Equal(t, 70, resp.AudioMusicVolume, "an unset music volume reports the volume it follows")
	assert.True(t, resp.AudioMusicAutoplay, "music comes back with the device by default")
	assert.True(t, resp.AudioMusicPauseOnLaunch)

	encoded, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"audioMusicVolume":70`)
	assert.Contains(t, string(encoded), `"audioMusicAutoplay":true`)
	assert.Contains(t, string(encoded), `"audioMusicPauseOnLaunch":true`)
}

func TestHandleSettingsUpdate_MusicSettings(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)

	vol := 140
	autoplay := true
	pause := false
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{
		AudioMusicVolume: &vol, AudioMusicAutoplay: &autoplay, AudioMusicPauseOnLaunch: &pause,
	})

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, 140, cfg.AudioMusicVolume())
	assert.Equal(t, 100, cfg.AudioVolume(), "the feedback volume is separate")
	assert.True(t, cfg.AudioMusicAutoplay())
	assert.False(t, cfg.AudioPauseOnLaunch())

	mgr, ok := env.PlaybackManager.(*stubPlaybackManager)
	require.True(t, ok)
	assert.InDelta(t, 1.4, mgr.volumes[mediaslot.Primary], 1e-9, "the new volume is heard at once")
	assert.InDelta(t, 1.4, mgr.volumes[mediaslot.Background], 1e-9)

	reloaded, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, 140, reloaded.AudioMusicVolume(), "the settings are saved")
	assert.True(t, reloaded.AudioMusicAutoplay())
	assert.False(t, reloaded.AudioPauseOnLaunch())
}

func TestHandleSettingsUpdate_AudioVolumeMovesUnsetMusicVolume(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	vol := 30
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioVolume: &vol})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)

	mgr, ok := env.PlaybackManager.(*stubPlaybackManager)
	require.True(t, ok)
	assert.InDelta(t, 0.3, mgr.volumes[mediaslot.Background], 1e-9,
		"music follows audioVolume while it has no volume of its own")
}

func TestHandleSettingsUpdate_MusicVolumeZeroIsAllowed(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	vol := 0
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioMusicVolume: &vol})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, 0, cfg.AudioMusicVolume())
	mgr, ok := env.PlaybackManager.(*stubPlaybackManager)
	require.True(t, ok)
	for _, slot := range []string{mediaslot.Primary, mediaslot.Background} {
		gain, recorded := mgr.volumes[slot]
		assert.True(t, recorded, "zero gain is recorded for %s", slot)
		assert.InDelta(t, 0.0, gain, 1e-9)
	}

	tooLoud := 201
	env = musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioMusicVolume: &tooLoud})
	_, err = HandleSettingsUpdate(env)
	require.Error(t, err)
}

func TestHandleSettingsReload_AppliesMusicVolume(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	cfg.SetAudioMusicVolume(60)
	require.NoError(t, cfg.Save())

	dataDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, config.MappingsDir), 0o750))
	env := musicSettingsEnv(t, cfg, nil)
	mockPlatform, ok := env.Platform.(*mocks.MockPlatform)
	require.True(t, ok)
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()

	_, err = HandleSettingsReload(env)
	require.NoError(t, err)

	mgr, ok := env.PlaybackManager.(*stubPlaybackManager)
	require.True(t, ok)
	assert.InDelta(t, 0.6, mgr.volumes[mediaslot.Primary], 1e-9)
	assert.InDelta(t, 0.6, mgr.volumes[mediaslot.Background], 1e-9)
}

func TestHandleSettingsUpdate_PauseOnLaunchAppliedAfterSystemDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	pauseOnLaunch := false
	cfg.SetSystemDefaults([]config.SystemsDefault{{System: "Audio", PauseOnLaunch: &pauseOnLaunch}})
	require.NoError(t, cfg.Save())

	pause := true
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{
		AudioMusicPauseOnLaunch: &pause,
		SystemDefaults:          &[]models.SystemDefault{{System: "Audio"}},
	})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.True(t, cfg.AudioPauseOnLaunch(), "the explicit setting wins over the carried one")
}

func TestHandleSettingsUpdate_SystemDefaultsWithoutAudioKeepPauseOnLaunch(t *testing.T) {
	t.Parallel()

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	pauseOnLaunch := false
	cfg.SetSystemDefaults([]config.SystemsDefault{
		{System: "Audio", PauseOnLaunch: &pauseOnLaunch},
		{System: "SNES", Launcher: "snes9x"},
	})
	require.NoError(t, cfg.Save())

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{ID: "snes9x", SystemID: "SNES"}})
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{
		SystemDefaults: &[]models.SystemDefault{{System: "SNES", Launcher: "snes9x"}},
	})
	env.LauncherCache = cache

	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.False(t, cfg.AudioPauseOnLaunch(), "leaving Audio out of the list keeps its pause_on_launch")
	got := cfg.SystemDefaults()
	require.Len(t, got, 2)
	assert.Equal(t, "SNES", got[0].System)
	assert.Equal(t, "Audio", got[1].System)
	assert.Empty(t, got[1].Launcher)
}

func TestHandleSettingsUpdate_MidiSoundFont(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)

	font := "gm.sf2"
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioMidiSoundFont: &font})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, "gm.sf2", cfg.MidiSoundFont())

	reloaded, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, "gm.sf2", reloaded.MidiSoundFont(), "the setting is saved")

	if pl, ok := env.Platform.(*mocks.MockPlatform); ok {
		pl.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	}
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.Equal(t, "gm.sf2", resp.AudioMidiSoundFont)

	cleared := ""
	env = musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioMidiSoundFont: &cleared})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Empty(t, cfg.MidiSoundFont(), "an empty path goes back to FM")
}

// saveFailFS fails the rename that commits a config save once failSaves is
// set, so a save fails the same way on every OS. A read-only folder does not
// stop a write on Windows.
type saveFailFS struct {
	afero.Fs
	failSaves atomic.Bool
}

//nolint:wrapcheck // Fault injector preserves filesystem errors unchanged.
func (fs *saveFailFS) Rename(from, to string) error {
	if fs.failSaves.Load() {
		return syscall.ENOSPC
	}
	return fs.Fs.Rename(from, to)
}

// newSaveFailConfig returns a config on disk whose saves fail once the
// returned filesystem's failSaves is set.
func newSaveFailConfig(t *testing.T) (*config.Instance, *saveFailFS) {
	t.Helper()
	fs := &saveFailFS{Fs: afero.NewOsFs()}
	cfg, err := config.NewConfigWithFs(t.TempDir(), config.Values{}, fs)
	require.NoError(t, err)
	return cfg, fs
}

// A save that fails leaves the SoundFont MIDI files play through as it was.
func TestHandleSettingsUpdate_MidiSoundFontKeptWhenSaveFails(t *testing.T) {
	t.Parallel()

	cfg, fs := newSaveFailConfig(t)
	cfg.SetMidiSoundFont("old.sf2")
	require.NoError(t, cfg.Save())
	fs.failSaves.Store(true)

	font := "new.sf2"
	_, err := HandleSettingsUpdate(musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioMidiSoundFont: &font}))
	require.ErrorContains(t, err, "failed to save config")
	assert.Equal(t, "old.sf2", cfg.MidiSoundFont())
}

func TestHandleSettingsUpdate_AudioNormalize(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)
	require.True(t, cfg.AudioNormalize(), "normalization is on by default")

	off := false
	env := musicSettingsEnv(t, cfg, &models.UpdateSettingsParams{AudioNormalize: &off})
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.False(t, cfg.AudioNormalize())

	reloaded, err := config.NewConfig(configDir, config.Values{})
	require.NoError(t, err)
	assert.False(t, reloaded.AudioNormalize(), "the setting is saved")

	if pl, ok := env.Platform.(*mocks.MockPlatform); ok {
		pl.On("Settings").Return(platforms.Settings{DataDir: t.TempDir(), HostManagedPaths: true}).Maybe()
	}
	result, err := HandleSettings(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	assert.False(t, resp.AudioNormalize)
}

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

package tui

import (
	"errors"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/romm"
	"github.com/rivo/tview"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func openMediaServersMenu(t *testing.T) (*TestAppRunner, *MockSettingsService) {
	t.Helper()
	return openMediaServersMenuWith(t, &models.SettingsResponse{AdminSettings: &models.AdminSettings{}})
}

func openMediaServersMenuWith(
	t *testing.T, settings *models.SettingsResponse,
) (*TestAppRunner, *MockSettingsService) {
	t.Helper()
	runner := NewTestAppRunner(t, 100, 30)
	t.Cleanup(runner.Stop)
	mockSvc := NewMockSettingsService()
	mockSvc.On("GetSettings", mock.Anything).Return(settings, nil)
	pages := tview.NewPages()
	runner.Start(pages)
	runner.QueueUpdateDraw(func() {
		buildMediaServersMenu(mockSvc, pages, runner.App(), func() {})
	})
	require.True(t, runner.WaitForText("Link Jellyfin", uiSettleTimeout))
	return runner, mockSvc
}

func TestMediaServersMenu_JellyfinNeedsAddress_Integration(t *testing.T) {
	t.Parallel()

	runner, mockSvc := openMediaServersMenu(t)
	// Plex address, Link Plex, Jellyfin address, Link Jellyfin.
	for range 3 {
		runner.SimulateArrowDown()
	}
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("Enter the Jellyfin server address first.", uiSettleTimeout))
	mockSvc.AssertNotCalled(t, "StartAuthLink", mock.Anything, mock.Anything, mock.Anything)
}

func TestMediaServersMenu_LinkPlexWithoutAddress_Integration(t *testing.T) {
	t.Parallel()

	runner, mockSvc := openMediaServersMenu(t)
	mockSvc.On("StartAuthLink", mock.Anything, models.AuthLinkProviderPlex, "").
		Return(&models.AuthLinkStatusResponse{
			Status:          models.AuthLinkStatusPending,
			UserCode:        "PX12",
			VerificationURL: "https://plex.tv/link",
			Provider:        models.AuthLinkProviderPlex,
		}, nil)
	mockSvc.On("GetAuthLinkStatus", mock.Anything).Return(&models.AuthLinkStatusResponse{
		Status: models.AuthLinkStatusApproved,
	}, nil)

	runner.SimulateArrowDown()
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("PX12", uiSettleTimeout))
	assert.True(t, runner.ContainsText("plex.tv/link"))
	// The poll loop ticks every 2 seconds before observing approval.
	require.True(t, runner.WaitForText("Plex linked", 5*time.Second))
	assert.False(t, runner.ContainsText("Turn on every online feature"))
}

func TestMediaServersMenu_LinkJellyfinShowsQuickConnect_Integration(t *testing.T) {
	t.Parallel()

	runner, mockSvc := openMediaServersMenu(t)
	mockSvc.On("StartAuthLink", mock.Anything, models.AuthLinkProviderJellyfin, "http://jf.lan:8096").
		Return(&models.AuthLinkStatusResponse{
			Status:   models.AuthLinkStatusPending,
			UserCode: "123456",
			Provider: models.AuthLinkProviderJellyfin,
		}, nil)
	mockSvc.On("GetAuthLinkStatus", mock.Anything).Return(&models.AuthLinkStatusResponse{
		Status: models.AuthLinkStatusPending,
	}, nil)
	cancelled := make(chan struct{})
	mockSvc.On("CancelAuthLink", mock.Anything).Return(nil).Run(func(mock.Arguments) { close(cancelled) })

	runner.SimulateArrowDown()
	runner.SimulateArrowDown()
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("Jellyfin server address", uiSettleTimeout))
	runner.SimulateString("jf.lan:8096")
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("jf.lan:8096", uiSettleTimeout))

	runner.SimulateArrowDown()
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("123456", uiSettleTimeout))
	assert.True(t, runner.ContainsText("Quick Connect"))
	assert.True(t, runner.ContainsText("http://jf.lan:8096"), "the sign-in address keeps its scheme")

	runner.SimulateEnter()
	require.True(t, runner.WaitForSignal(cancelled, uiSettleTimeout))
}

func TestMediaServersMenu_ShowsSavedAddresses_Integration(t *testing.T) {
	t.Parallel()

	runner, mockSvc := openMediaServersMenuWith(t, &models.SettingsResponse{
		AdminSettings: &models.AdminSettings{LauncherDefaults: []models.LauncherDefault{
			{Launcher: "romm", ServerURL: "http://192.168.9.113"},
			{Launcher: shared.LauncherGroupJellyfin, ServerURL: "http://jf.lan:8096"},
			{Launcher: "SNES", InstallDir: "/games"},
		}},
	})
	assert.True(t, runner.ContainsText("192.168.9.113"))
	assert.True(t, runner.ContainsText("jf.lan:8096"))
	assert.False(t, runner.ContainsText("Not set"), "RomM's entry is matched case-insensitively")
	assert.True(t, runner.ContainsText("Automatic"), "Plex has no saved address")

	mockSvc.On("StartAuthLink", mock.Anything, models.AuthLinkProviderRomM, "http://192.168.9.113").
		Return(&models.AuthLinkStatusResponse{
			Status:   models.AuthLinkStatusPending,
			UserCode: "CWVD5QTH",
			Provider: models.AuthLinkProviderRomM,
		}, nil)
	mockSvc.On("GetAuthLinkStatus", mock.Anything).Return(&models.AuthLinkStatusResponse{
		Status: models.AuthLinkStatusPending,
	}, nil)
	mockSvc.On("CancelAuthLink", mock.Anything).Return(nil)

	// Plex address, Link Plex, Jellyfin address, Link Jellyfin, RomM address, Link RomM.
	for range 5 {
		runner.SimulateArrowDown()
	}
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("CWVD5QTH", uiSettleTimeout), "linking uses the saved address")
}

func TestMediaServersMenu_AddressesFailToLoad_Integration(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 100, 30)
	t.Cleanup(runner.Stop)
	mockSvc := NewMockSettingsService()
	mockSvc.On("GetSettings", mock.Anything).Return(nil, errors.New("api down"))
	pages := tview.NewPages()
	runner.Start(pages)
	runner.QueueUpdateDraw(func() {
		buildMediaServersMenu(mockSvc, pages, runner.App(), func() {})
	})
	require.True(t, runner.WaitForText("Link RomM", uiSettleTimeout))
}

func TestMediaServers_LauncherIDs(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		models.AuthLinkProviderPlex:     shared.LauncherGroupPlex,
		models.AuthLinkProviderJellyfin: shared.LauncherGroupJellyfin,
		models.AuthLinkProviderRomM:     romm.LauncherID,
	}
	require.Len(t, mediaServers, len(want))
	for i := range mediaServers {
		assert.Equal(t, want[mediaServers[i].provider], mediaServers[i].launcher, mediaServers[i].name)
	}
}

func TestValidateServerURL(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"":                           "",
		"  ":                         "",
		"http://jf.lan:8096":         "http://jf.lan:8096",
		"https://plex.example.com/":  "https://plex.example.com/",
		" jf.lan:8096 ":              "http://jf.lan:8096",
		"https://media.lan/jellyfin": "https://media.lan/jellyfin",
	} {
		got, err := normalizeServerURL(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, got, text)
		require.NoError(t, validateServerURL(text), text)
	}
	for _, bad := range []string{"ftp://jf.lan", "http://", "not a url"} {
		require.ErrorIs(t, validateServerURL(bad), errServerURL, bad)
	}
	for _, bad := range []string{
		"http://jf.lan:8096/web/#/home", "http://jf.lan:8096/?api_key=x", "http://jf.lan:8096/?", "http://u:p@jf.lan",
	} {
		require.ErrorIs(t, validateServerURL(bad), errServerURLParts, bad)
	}
}

func TestMediaServersMenu_LinkRomMShowsPairingLinkWithCode_Integration(t *testing.T) {
	t.Parallel()

	runner, mockSvc := openMediaServersMenu(t)
	mockSvc.On("StartAuthLink", mock.Anything, models.AuthLinkProviderRomM, "http://romm.lan:8080").
		Return(&models.AuthLinkStatusResponse{
			Status:                  models.AuthLinkStatusPending,
			UserCode:                "CWVD5QTH",
			VerificationURL:         "http://romm.lan:8080/pair/device",
			VerificationURLComplete: "http://romm.lan:8080/pair/device?user_code=CWVD5QTH",
			Provider:                models.AuthLinkProviderRomM,
		}, nil)
	mockSvc.On("GetAuthLinkStatus", mock.Anything).Return(&models.AuthLinkStatusResponse{
		Status: models.AuthLinkStatusPending,
	}, nil)
	cancelled := make(chan struct{})
	mockSvc.On("CancelAuthLink", mock.Anything).Return(nil).Run(func(mock.Arguments) { close(cancelled) })

	// Plex address, Link Plex, Jellyfin address, Link Jellyfin, RomM address.
	for range 4 {
		runner.SimulateArrowDown()
	}
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("RomM server address", uiSettleTimeout))
	runner.SimulateString("romm.lan:8080")
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("romm.lan:8080", uiSettleTimeout))

	runner.SimulateArrowDown()
	runner.SimulateEnter()
	require.True(t, runner.WaitForText("approve the request", uiSettleTimeout))
	assert.True(t, runner.ContainsText("http://romm.lan:8080/pair/device?user_code=CWVD5QTH"),
		"RomM's pairing page needs the code in the address")

	runner.SimulateEnter()
	require.True(t, runner.WaitForSignal(cancelled, uiSettleTimeout))
}

func TestRommLinkMessage(t *testing.T) {
	t.Parallel()

	got := rommLinkMessage("http://romm.lan", &models.AuthLinkStatusResponse{
		UserCode:                "AB12CD34",
		VerificationURL:         "http://romm.lan/pair/device",
		VerificationURLComplete: "http://romm.lan/pair/device?user_code=AB12CD34",
	})
	assert.Contains(t, got, "http://romm.lan/pair/device?user_code=AB12CD34")
	assert.Contains(t, got, "AB12CD34[-::-]\n")

	// A server that gives no complete address gets the plain instructions.
	got = rommLinkMessage("http://romm.lan", &models.AuthLinkStatusResponse{
		UserCode:        "AB12CD34",
		VerificationURL: "http://romm.lan/pair/device",
	})
	assert.Equal(t, authLinkMessage("http://romm.lan/pair/device", "AB12CD34"), got)
}

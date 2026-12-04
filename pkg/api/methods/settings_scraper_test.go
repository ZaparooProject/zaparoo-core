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
	"encoding/json"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scraperSettingsEnv(t *testing.T, cfg *config.Instance, params string) requests.RequestEnv {
	t.Helper()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ManagedByPackageManager").Return(false).Maybe()
	mockPlatform.On("ID").Return("test").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: t.TempDir(), ConfigDir: t.TempDir(),
	}).Maybe()
	appState, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() {
		appState.StopService()
		drainCh(ns)
	})
	return requests.RequestEnv{
		Platform: mockPlatform,
		Config:   cfg,
		State:    appState,
		IsLocal:  true,
		Params:   json.RawMessage(params),
	}
}

func readLocalSettings(t *testing.T, cfg *config.Instance) models.SettingsResponse {
	t.Helper()
	env := scraperSettingsEnv(t, cfg, "")
	return readSettings(t, &env)
}

func readSettings(t *testing.T, env *requests.RequestEnv) models.SettingsResponse {
	t.Helper()
	result, err := HandleSettings(*env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsResponse)
	require.True(t, ok)
	return resp
}

func TestHandleSettings_ScraperDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	resp := readLocalSettings(t, cfg)
	assert.Equal(t, config.DefaultScraperMedia, resp.ScraperMedia)
	assert.Equal(t, config.ScraperMediaKinds, resp.ScraperMediaKinds)
	assert.Nil(t, resp.ScreenScraperMedia)
	assert.Equal(t, config.DefaultScraperMaxImageSize, resp.ScraperMaxImageSize)
	require.NotNil(t, resp.ScreenScraperBaseURL)
	assert.Equal(t, config.DefaultScreenScraperBaseURL, *resp.ScreenScraperBaseURL)

	member := scraperSettingsEnv(t, cfg, "")
	member.IsLocal = false
	member.ClientRole = string(permissions.RoleMember)
	assert.Nil(t, readSettings(t, &member).ScreenScraperBaseURL, "only local or admin clients see the address")
}

func TestHandleSettingsUpdate_ScraperSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"scraperMedia": ["boxart", "wheel"],
		"screenScraperMedia": [],
		"scraperMaxImageSize": 640,
		"screenScraperBaseUrl": " http://127.0.0.1:9/api2 "
	}`))
	require.NoError(t, err)

	resp := readLocalSettings(t, cfg)
	assert.Equal(t, []string{"boxart", "wheel"}, resp.ScraperMedia)
	require.NotNil(t, resp.ScreenScraperMedia)
	assert.Empty(t, *resp.ScreenScraperMedia, "an empty override downloads no images")
	assert.Empty(t, cfg.ScraperMedia("screenscraper"))
	assert.Equal(t, 640, resp.ScraperMaxImageSize)
	require.NotNil(t, resp.ScreenScraperBaseURL)
	assert.Equal(t, "http://127.0.0.1:9/api2", *resp.ScreenScraperBaseURL)

	reloaded, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, []string{"boxart", "wheel"}, reloaded.ScraperMediaSetting())
	assert.Equal(t, 640, reloaded.ScraperMaxImageSize())
	assert.Equal(t, "http://127.0.0.1:9/api2", reloaded.ScraperScreenScraperBaseURL())

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"scraperMediaReset": true,
		"screenScraperMediaReset": true,
		"scraperMaxImageSize": 0,
		"screenScraperBaseUrl": ""
	}`))
	require.NoError(t, err)
	resp = readLocalSettings(t, cfg)
	assert.Equal(t, config.DefaultScraperMedia, resp.ScraperMedia)
	assert.Nil(t, resp.ScreenScraperMedia)
	assert.Equal(t, config.DefaultScraperMaxImageSize, resp.ScraperMaxImageSize)
	assert.Equal(t, config.DefaultScreenScraperBaseURL, *resp.ScreenScraperBaseURL)
}

func TestHandleSettingsUpdate_ScraperSettingsRejected(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"unknown kind":       `{"scraperMedia": ["boxart", "nope"]}`,
		"unknown ss kind":    `{"screenScraperMedia": ["thumbnail"]}`,
		"size too small":     `{"scraperMaxImageSize": 10}`,
		"size too large":     `{"scraperMaxImageSize": 9000}`,
		"negative size":      `{"scraperMaxImageSize": -1}`,
		"ftp address":        `{"screenScraperBaseUrl": "ftp://example.com/api2"}`,
		"address with user":  `{"screenScraperBaseUrl": "https://u@example.com/api2"}`,
		"address with query": `{"screenScraperBaseUrl": "https://example.com/api2?x=1"}`,
	}
	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)
			_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, params))
			require.Error(t, err)
			assert.Equal(t, config.DefaultScraperMedia, cfg.ScraperMedia(""))
			assert.Equal(t, config.DefaultScraperMaxImageSize, cfg.ScraperMaxImageSize())
			assert.Equal(t, config.DefaultScreenScraperBaseURL, cfg.ScraperScreenScraperBaseURL())
		})
	}
}

func TestHandleSettingsUpdate_ScreenScraperBaseURLNeedsLocalOrAdmin(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	for _, role := range []string{"", string(permissions.RoleMember)} {
		env := scraperSettingsEnv(t, cfg, `{"screenScraperBaseUrl": "http://127.0.0.1:9/api2"}`)
		env.IsLocal = false
		env.ClientRole = role
		_, err = HandleSettingsUpdate(env)
		require.Error(t, err)
		assert.Equal(t, config.DefaultScreenScraperBaseURL, cfg.ScraperScreenScraperBaseURL())
	}

	env := scraperSettingsEnv(t, cfg, `{"screenScraperBaseUrl": "http://127.0.0.1:9/api2"}`)
	env.IsLocal = false
	env.ClientRole = string(permissions.RoleAdmin)
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9/api2", cfg.ScraperScreenScraperBaseURL())
}

func TestHandleSettingsUpdate_HasheousSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)

	resp := readLocalSettings(t, cfg)
	assert.Nil(t, resp.HasheousMedia)
	require.NotNil(t, resp.HasheousBaseURL)
	assert.Equal(t, config.DefaultHasheousBaseURL, *resp.HasheousBaseURL)

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"hasheousMedia": ["fanart"],
		"hasheousBaseUrl": " http://127.0.0.1:9 "
	}`))
	require.NoError(t, err)

	resp = readLocalSettings(t, cfg)
	require.NotNil(t, resp.HasheousMedia)
	assert.Equal(t, []string{"fanart"}, *resp.HasheousMedia)
	require.NotNil(t, resp.HasheousBaseURL)
	assert.Equal(t, "http://127.0.0.1:9", *resp.HasheousBaseURL)

	reloaded, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, []string{"fanart"}, reloaded.ScraperMedia("hasheous"))
	assert.Equal(t, "http://127.0.0.1:9", reloaded.ScraperHasheousBaseURL())

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"hasheousMediaReset": true,
		"hasheousBaseUrl": ""
	}`))
	require.NoError(t, err)
	resp = readLocalSettings(t, cfg)
	assert.Nil(t, resp.HasheousMedia)
	assert.Equal(t, config.DefaultHasheousBaseURL, *resp.HasheousBaseURL)

	member := scraperSettingsEnv(t, cfg, "")
	member.IsLocal = false
	member.ClientRole = string(permissions.RoleMember)
	assert.Nil(t, readSettings(t, &member).HasheousBaseURL, "only local or admin clients see the address")
}

func TestHandleSettingsUpdate_HasheousSettingsRejected(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"unknown kind":       `{"hasheousMedia": ["thumbnail"]}`,
		"ftp address":        `{"hasheousBaseUrl": "ftp://example.com"}`,
		"address with user":  `{"hasheousBaseUrl": "https://u@example.com"}`,
		"address with query": `{"hasheousBaseUrl": "https://example.com/?x=1"}`,
	}
	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)
			_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, params))
			require.Error(t, err)
			assert.Nil(t, cfg.ScraperHasheousMediaSetting())
			assert.Equal(t, config.DefaultHasheousBaseURL, cfg.ScraperHasheousBaseURL())
		})
	}
}

func TestHandleSettingsUpdate_HasheousBaseURLNeedsLocalOrAdmin(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	for _, role := range []string{"", string(permissions.RoleMember)} {
		env := scraperSettingsEnv(t, cfg, `{"hasheousBaseUrl": "http://127.0.0.1:9"}`)
		env.IsLocal = false
		env.ClientRole = role
		_, err = HandleSettingsUpdate(env)
		require.Error(t, err)
		assert.Equal(t, config.DefaultHasheousBaseURL, cfg.ScraperHasheousBaseURL())
	}

	env := scraperSettingsEnv(t, cfg, `{"hasheousBaseUrl": "http://127.0.0.1:9"}`)
	env.IsLocal = false
	env.ClientRole = string(permissions.RoleAdmin)
	_, err = HandleSettingsUpdate(env)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9", cfg.ScraperHasheousBaseURL())
}

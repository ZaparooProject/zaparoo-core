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
	assert.Contains(t, resp.ScraperMediaKinds, "flyer")
	assert.Contains(t, resp.ScraperMediaKinds, "cabinet")
	assert.Contains(t, resp.ScraperMediaKinds, "poster")
	assert.Contains(t, resp.ScraperMediaKinds, "banner")
	assert.Contains(t, resp.ScraperMediaKinds, "clearart")
	assert.Contains(t, resp.ScraperMediaKinds, "thumbnail")
	assert.Equal(t, config.DefaultScraperMaxImageSize, resp.ScraperMaxImageSize)
}

func TestHandleSettingsUpdate_ScraperSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"scraperMedia": ["boxart", "wheel"],
		"scraperMaxImageSize": 640
	}`))
	require.NoError(t, err)

	resp := readLocalSettings(t, cfg)
	assert.Equal(t, []string{"boxart", "wheel"}, resp.ScraperMedia)
	assert.Equal(t, 640, resp.ScraperMaxImageSize)

	reloaded, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)
	assert.Equal(t, []string{"boxart", "wheel"}, reloaded.ScraperMediaSetting())
	assert.Equal(t, 640, reloaded.ScraperMaxImageSize())

	_, err = HandleSettingsUpdate(scraperSettingsEnv(t, cfg, `{
		"scraperMediaReset": true,
		"scraperMaxImageSize": 0
	}`))
	require.NoError(t, err)
	resp = readLocalSettings(t, cfg)
	assert.Equal(t, config.DefaultScraperMedia, resp.ScraperMedia)
	assert.Equal(t, config.DefaultScraperMaxImageSize, resp.ScraperMaxImageSize)
}

func TestHandleSettingsUpdate_ScraperSettingsRejected(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"unknown kind":   `{"scraperMedia": ["boxart", "nope"]}`,
		"size too small": `{"scraperMaxImageSize": 10}`,
		"size too large": `{"scraperMaxImageSize": 9000}`,
		"negative size":  `{"scraperMaxImageSize": -1}`,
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
		})
	}
}

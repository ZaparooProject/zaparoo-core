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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	corehelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type refreshableMockPlatform struct {
	*mocks.MockPlatform
	refreshErr   error
	refreshCalls int
}

func (p *refreshableMockPlatform) RefreshLauncherDependencies() error {
	p.refreshCalls++
	return p.refreshErr
}

// TestHandleLaunchersRefresh_ReloadsFromDisk tests that HandleLaunchersRefresh
// reloads config and custom launcher files from disk before refreshing the cache.
func TestHandleLaunchersRefresh_ReloadsFromDisk(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := "/data"
	configDir := "/config"
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	require.NoError(t, memFS.Fs.MkdirAll(dataDir+"/"+config.LaunchersDir, 0o750))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	expectedLaunchers := []platforms.Launcher{
		{ID: "custom-launcher", SystemID: "SNES"},
		{ID: "another-launcher", SystemID: "Genesis"},
	}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(expectedLaunchers).Maybe()

	testCache := &corehelpers.LauncherCache{}
	assert.Empty(t, testCache.GetAllLaunchers())

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		LauncherCache: testCache,
	}

	result, err := HandleLaunchersRefresh(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	cached := testCache.GetAllLaunchers()
	require.Len(t, cached, 2)
	assert.Equal(t, "custom-launcher", cached[0].ID)
	assert.Equal(t, "SNES", cached[0].SystemID)
	assert.Equal(t, "another-launcher", cached[1].ID)
	assert.Equal(t, "Genesis", cached[1].SystemID)

	// Verify Launchers was called (cache was refreshed)
	mockPlatform.AssertCalled(t, "Launchers", mock.AnythingOfType("*config.Instance"))
}

func TestHandleLaunchersRefresh_InvalidFilesAreClientErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, document, position string
		clientError              bool
	}{
		{
			name: "unknown fields", document: "[[launchers.custom]]\nexcute='private value'",
			position: "bad.toml: unknown field launchers.custom.excute (line 2, column 1)", clientError: true,
		},
		{name: "syntax error", document: "broken {{{", position: "bad.toml: line 1, column", clientError: true},
		{
			name: "wrong value type", document: "[[launchers.custom]]\nid = 5",
			position: "bad.toml: line 2, column", clientError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fs := helpers.NewMemoryFS()
			configDir := filepath.Join(string(filepath.Separator), "config")
			dataDir := filepath.Join(string(filepath.Separator), "data")
			dir := filepath.Join(dataDir, config.LaunchersDir)
			require.NoError(t, fs.Fs.MkdirAll(configDir, 0o750))
			require.NoError(t, fs.Fs.MkdirAll(dir, 0o750))
			cfg, err := helpers.NewTestConfig(fs, configDir)
			require.NoError(t, err)
			require.NoError(t, afero.WriteFile(fs.Fs, filepath.Join(dir, "bad.toml"), []byte(tc.document), 0o600))
			pl := mocks.NewMockPlatform()
			pl.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
			_, err = HandleLaunchersRefresh(requests.RequestEnv{Context: t.Context(), Config: cfg, Platform: pl})
			require.ErrorContains(t, err, "error loading custom launchers: ")
			assert.Contains(t, err.Error(), tc.position, "the client is told where the file is wrong")
			assert.NotContains(t, err.Error(), "private value")
			var clientErr *models.ClientError
			if tc.clientError {
				require.ErrorAs(t, err, &clientErr)
				assert.Equal(t, models.ErrorCategoryExecutionFailed, clientErr.Category)
			} else {
				assert.NotErrorAs(t, err, &clientErr)
			}
			pl.AssertNotCalled(t, "Launchers", mock.Anything)
		})
	}
}

func TestHandleLaunchersRefresh_ForcesPlatformDependencies(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := filepath.Join(string(filepath.Separator), "data")
	configDir := filepath.Join(string(filepath.Separator), "config")
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	require.NoError(t, memFS.Fs.MkdirAll(filepath.Join(dataDir, config.LaunchersDir), 0o750))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	basePlatform := mocks.NewMockPlatform()
	basePlatform.On("ID").Return("test-platform").Maybe()
	basePlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
	basePlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "3DO", SystemID: "3DO"},
	})
	refreshable := &refreshableMockPlatform{MockPlatform: basePlatform}
	cache := &corehelpers.LauncherCache{}

	result, err := HandleLaunchersRefresh(requests.RequestEnv{
		Context:       context.Background(),
		Platform:      refreshable,
		Config:        cfg,
		LauncherCache: cache,
	})
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)
	assert.Equal(t, 1, refreshable.refreshCalls)
	require.Len(t, cache.GetAllLaunchers(), 1)
}

func TestHandleLaunchersRefresh_PropagatesPlatformRefreshError(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := filepath.Join(string(filepath.Separator), "data")
	configDir := filepath.Join(string(filepath.Separator), "config")
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	require.NoError(t, memFS.Fs.MkdirAll(filepath.Join(dataDir, config.LaunchersDir), 0o750))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	basePlatform := mocks.NewMockPlatform()
	basePlatform.On("ID").Return("test-platform").Maybe()
	basePlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
	refreshable := &refreshableMockPlatform{
		MockPlatform: basePlatform,
		refreshErr:   errors.New("RBF scan failed"),
	}
	cache := &corehelpers.LauncherCache{}

	result, err := HandleLaunchersRefresh(requests.RequestEnv{
		Context:       context.Background(),
		Platform:      refreshable,
		Config:        cfg,
		LauncherCache: cache,
	})
	require.ErrorContains(t, err, "error refreshing launcher dependencies")
	assert.Nil(t, result)
	assert.Equal(t, 1, refreshable.refreshCalls)
	assert.Empty(t, cache.GetAllLaunchers())
}

// TestHandleLaunchersRefresh_CacheUpdatesOnSecondCall tests that the cache
// reflects new data when the handler is called again with different launchers.
func TestHandleLaunchersRefresh_CacheUpdatesOnSecondCall(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	dataDir := "/data"
	configDir := "/config"
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	require.NoError(t, memFS.Fs.MkdirAll(dataDir+"/"+config.LaunchersDir, 0o750))

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()

	// First call returns one launcher
	firstLaunchers := []platforms.Launcher{
		{ID: "launcher-v1", SystemID: "NES"},
	}
	// Second call returns different launchers
	secondLaunchers := []platforms.Launcher{
		{ID: "launcher-v2", SystemID: "SNES"},
		{ID: "launcher-v3", SystemID: "Genesis"},
	}
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return(firstLaunchers).Once()
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
		Return(secondLaunchers).Once()

	testCache := &corehelpers.LauncherCache{}

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		LauncherCache: testCache,
	}

	// First refresh
	_, err = HandleLaunchersRefresh(env)
	require.NoError(t, err)
	cached := testCache.GetAllLaunchers()
	require.Len(t, cached, 1)
	assert.Equal(t, "launcher-v1", cached[0].ID)

	// Second refresh picks up updated launchers
	_, err = HandleLaunchersRefresh(env)
	require.NoError(t, err)
	cached = testCache.GetAllLaunchers()
	require.Len(t, cached, 2)
	assert.Equal(t, "launcher-v2", cached[0].ID)
	assert.Equal(t, "launcher-v3", cached[1].ID)
}

// TestHandleLaunchersRefresh_ConfigLoadError tests that HandleLaunchersRefresh
// returns an error when the config file cannot be loaded from disk.
func TestHandleLaunchersRefresh_ConfigLoadError(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()

	// Create config with a path that won't exist on the in-memory FS,
	// so that Load() fails when trying to stat the config file.
	cfg, err := config.NewConfigWithFs("/config", config.BaseDefaults, memFS.Fs)
	require.NoError(t, err)

	// Delete the config file so Load() fails
	require.NoError(t, memFS.Fs.Remove("/config/config.toml"))

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: "/data"}).Maybe()

	testCache := &corehelpers.LauncherCache{}

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		LauncherCache: testCache,
	}

	result, err := HandleLaunchersRefresh(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "error reloading config")
	assert.Nil(t, result)

	// Cache should not have been refreshed
	assert.Empty(t, testCache.GetAllLaunchers())
}

// TestHandleLaunchersRefresh_CustomLaunchersLoadError tests that HandleLaunchersRefresh
// returns an error when the custom launchers directory doesn't exist.
func TestHandleLaunchersRefresh_CustomLaunchersLoadError(t *testing.T) {
	t.Parallel()

	memFS := helpers.NewMemoryFS()
	configDir := "/config"
	dataDir := "/data"
	require.NoError(t, memFS.Fs.MkdirAll(configDir, 0o750))
	// Deliberately NOT creating the launchers dir so LoadCustomLaunchers fails

	cfg, err := helpers.NewTestConfig(memFS, configDir)
	require.NoError(t, err)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()

	testCache := &corehelpers.LauncherCache{}

	env := requests.RequestEnv{
		Context:       context.Background(),
		Platform:      mockPlatform,
		Config:        cfg,
		LauncherCache: testCache,
	}

	result, err := HandleLaunchersRefresh(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "error loading custom launchers")
	assert.Nil(t, result)

	// Cache should not have been refreshed
	assert.Empty(t, testCache.GetAllLaunchers())
}

// TestHandleLaunchers_ReturnsCachedLaunchers verifies HandleLaunchers serialises
// the cached launcher list, sorted by SystemID then ID, with identity-only fields.
func TestHandleLaunchers_ReturnsCachedLaunchers(t *testing.T) {
	t.Parallel()

	detected := true
	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{
			ID: "snes9x", SystemID: "SNES", Groups: []string{"libretro"}, Detected: &detected,
			DownloadURL: "https://example.com/snes9x",
		},
		{ID: "retroarch", SystemID: "Genesis"},
		{ID: "kodi-tv", SystemID: "TV", Groups: []string{"Kodi", "KodiTV"}},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		LauncherCache: cache,
	}

	result, err := HandleLaunchers(env)
	require.NoError(t, err)

	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	require.Len(t, resp.Launchers, 3)

	// Sorted by SystemID asc, then ID asc.
	assert.Equal(t, "Genesis", resp.Launchers[0].SystemID)
	assert.Equal(t, "retroarch", resp.Launchers[0].ID)
	assert.Equal(t, "SNES", resp.Launchers[1].SystemID)
	assert.Equal(t, "snes9x", resp.Launchers[1].ID)
	assert.Equal(t, []string{"libretro"}, resp.Launchers[1].Groups)
	assert.Equal(t, &detected, resp.Launchers[1].Detected)
	assert.Equal(t, "https://example.com/snes9x", resp.Launchers[1].DownloadURL)
	assert.Empty(t, resp.Launchers[0].DownloadURL)

	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(raw), `"downloadUrl"`), "left out when there is no page")
	assert.Contains(t, string(raw), `"downloadUrl":"https://example.com/snes9x"`)
	assert.Equal(t, "TV", resp.Launchers[2].SystemID)
	assert.Equal(t, "kodi-tv", resp.Launchers[2].ID)
	assert.Equal(t, []string{"Kodi", "KodiTV"}, resp.Launchers[2].Groups)
}

// TestHandleLaunchers_PopulatesSystemName verifies the handler enriches each
// launcher with the corresponding system display name from system metadata.
func TestHandleLaunchers_PopulatesSystemName(t *testing.T) {
	t.Parallel()

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "retroarch", SystemID: "Genesis"},
		{ID: "noname", SystemID: ""},
	})

	env := requests.RequestEnv{
		Context:       context.Background(),
		LauncherCache: cache,
	}

	result, err := HandleLaunchers(env)
	require.NoError(t, err)

	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	require.Len(t, resp.Launchers, 2)

	// Empty SystemID launcher: no SystemName resolved.
	assert.Empty(t, resp.Launchers[0].SystemID)
	assert.Empty(t, resp.Launchers[0].SystemName)

	// Genesis: name resolved from system metadata.
	assert.Equal(t, "Genesis", resp.Launchers[1].SystemID)
	assert.Equal(t, "Genesis", resp.Launchers[1].SystemName)
}

// TestHandleLaunchers_NilCacheReturnsEmpty verifies a missing launcher cache
// is handled gracefully rather than panicking.
func TestHandleLaunchers_NilCacheReturnsEmpty(t *testing.T) {
	t.Parallel()

	env := requests.RequestEnv{
		Context: context.Background(),
	}

	result, err := HandleLaunchers(env)
	require.NoError(t, err)

	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	assert.Empty(t, resp.Launchers)
}

func newLaunchersTestEnv(t *testing.T, cache *corehelpers.LauncherCache) requests.RequestEnv {
	t.Helper()
	cfg, err := helpers.NewTestConfig(nil, t.TempDir())
	require.NoError(t, err)
	return requests.RequestEnv{
		Context:       context.Background(),
		Config:        cfg,
		LauncherCache: cache,
	}
}

// TestHandleLaunchers_SystemsFilter verifies the systems param restricts
// results to matching launchers, case-insensitively, and an unmatched filter
// value returns an empty list rather than an error.
func TestHandleLaunchers_SystemsFilter(t *testing.T) {
	t.Parallel()

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "snes9x", SystemID: "SNES"},
		{ID: "retroarch", SystemID: "Genesis"},
	})
	env := newLaunchersTestEnv(t, cache)

	params, err := json.Marshal(models.LaunchersParams{Systems: &[]string{"snes"}})
	require.NoError(t, err)
	env.Params = params

	result, err := HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	require.Len(t, resp.Launchers, 1)
	assert.Equal(t, "snes9x", resp.Launchers[0].ID)

	params, err = json.Marshal(models.LaunchersParams{Systems: &[]string{"NoSuchSystem"}})
	require.NoError(t, err)
	env.Params = params

	result, err = HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok = result.(models.LaunchersResponse)
	require.True(t, ok)
	assert.Empty(t, resp.Launchers)

	// fuzzySystem resolves a known alias to its canonical system ID before
	// matching; without it, the same alias value matches nothing.
	fuzzy := true
	params, err = json.Marshal(models.LaunchersParams{Systems: &[]string{"MegaDrive"}, FuzzySystem: &fuzzy})
	require.NoError(t, err)
	env.Params = params

	result, err = HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok = result.(models.LaunchersResponse)
	require.True(t, ok)
	require.Len(t, resp.Launchers, 1)
	assert.Equal(t, "retroarch", resp.Launchers[0].ID)

	notFuzzy := false
	params, err = json.Marshal(models.LaunchersParams{Systems: &[]string{"MegaDrive"}, FuzzySystem: &notFuzzy})
	require.NoError(t, err)
	env.Params = params

	result, err = HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok = result.(models.LaunchersResponse)
	require.True(t, ok)
	assert.Empty(t, resp.Launchers)
}

// TestHandleLaunchers_DefaultFlag verifies Default is set when a launcher
// matches the configured system default, by ID or by group membership.
func TestHandleLaunchers_DefaultFlag(t *testing.T) {
	t.Parallel()

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "snes9x", SystemID: "SNES"},
		{ID: "kodi-video", SystemID: "Video", Groups: []string{"Kodi", "KodiTV"}},
		{ID: "other-video", SystemID: "Video"},
	})
	env := newLaunchersTestEnv(t, cache)
	env.Config.SetSystemDefaults([]config.SystemsDefault{
		{System: "SNES", Launcher: "snes9x"},
		{System: "Video", Launcher: "KodiTV"},
	})

	result, err := HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)

	byID := make(map[string]models.Launcher, len(resp.Launchers))
	for _, l := range resp.Launchers {
		byID[l.ID] = l
	}
	assert.True(t, byID["snes9x"].Default, "direct ID match should be default")
	assert.True(t, byID["kodi-video"].Default, "group match should be default")
	assert.False(t, byID["other-video"].Default, "non-matching launcher should not be default")
}

// TestHandleLaunchers_PreferredLauncherWithoutASystem covers a custom launcher
// that names no system: a launch takes it for any of them, so a launcher named
// after it in the preference is not the one that is used.
func TestHandleLaunchers_PreferredLauncherWithoutASystem(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{
		{ID: "RASNES", SystemID: "SNES", Groups: []string{"RetroAchievements"}},
		{ID: "MyEmu"},
	})
	pl.On("RootDirs", mock.Anything).Return([]string{}).Maybe()
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("ID").Return("test").Maybe()
	cache := &corehelpers.LauncherCache{}
	env := newLaunchersTestEnv(t, cache)
	env.Platform = pl
	env.Config.SetLauncherPreference([]string{"MyEmu", "RetroAchievements"})
	cache.Initialize(pl, env.Config)

	result, err := HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	preferred := make(map[string]bool, len(resp.Launchers))
	for _, l := range resp.Launchers {
		preferred[l.ID] = l.Preferred
	}
	assert.Equal(t, map[string]bool{"MyEmu": true, "RASNES": false}, preferred)
}

func TestHandleLaunchers_NamePreferredAndWhyUnavailable(t *testing.T) {
	t.Parallel()

	missing := platforms.NewLaunchRepairErrorWithReason(
		platforms.LaunchRepairLauncherComponentMissing, nil, "the MiSTer core SNES_DB9 is not installed")
	pl := mocks.NewMockPlatform()
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{
		{ID: "Atari2600", SystemID: "Atari2600"},
		{ID: "SNES", SystemID: "SNES", Runs: platforms.StaticRuns("SNES")},
		{ID: "RASNES", Name: "RetroAchievements", SystemID: "SNES", Groups: []string{"RetroAchievements"}},
		{
			ID: "DB9SNES", Name: "DB9", SystemID: "SNES", Groups: []string{"DB9"},
			Runs: platforms.StaticRuns("SNES"),
			Availability: func(*config.Instance) error {
				return missing //nolint:wrapcheck // the repair error itself is under test
			},
		},
		{ID: "NES", SystemID: "NES"},
		{ID: "Z486", SystemID: "DOS"},
	})
	pl.On("RootDirs", mock.Anything).Return([]string{}).Maybe()
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("ID").Return("test").Maybe()
	cache := &corehelpers.LauncherCache{}
	env := newLaunchersTestEnv(t, cache)
	env.Platform = pl
	env.Config.SetLauncherPreference([]string{"DB9", "RetroAchievements"})
	cache.Initialize(pl, env.Config)

	result, err := HandleLaunchers(env)
	require.NoError(t, err)
	resp, ok := result.(models.LaunchersResponse)
	require.True(t, ok)
	byID := make(map[string]models.Launcher, len(resp.Launchers))
	for _, l := range resp.Launchers {
		byID[l.ID] = l
	}

	assert.Equal(t, "RetroAchievements", byID["RASNES"].Name)
	assert.Equal(t, "Atari 2600", byID["Atari2600"].Name, "a system's own launcher goes by the system's name")
	assert.Equal(t, "Z486", byID["Z486"].Name, "an unnamed launcher goes by its ID")

	assert.True(t, byID["RASNES"].Preferred, "the first preference that is available")
	assert.False(t, byID["DB9SNES"].Preferred, "a preferred launcher that is not installed is passed over")
	assert.False(t, byID["SNES"].Preferred)
	assert.False(t, byID["NES"].Preferred, "no preference names a launcher of this system")

	assert.Equal(t, "launcher_component_missing", byID["DB9SNES"].AvailabilityCode)
	assert.Empty(t, byID["SNES"].AvailabilityCode)

	assert.NotNil(t, byID["SNES"].Runs)
	assert.Nil(t, byID["DB9SNES"].Runs, "a core that is not installed must not read as its system's own")
}

type runtimeMockPlatform struct {
	*mocks.MockPlatform
	runtime models.LauncherRuntime
}

func (p *runtimeMockPlatform) LauncherRuntime(_ *config.Instance, _ *platforms.Launcher) models.LauncherRuntime {
	return p.runtime
}

// TestHandleLaunchers_RuntimeDetail verifies a platform implementing
// LauncherRuntimeProvider has its detail attached, and a platform that
// doesn't implement it leaves Backend/MisterCore empty without panicking.
func TestHandleLaunchers_RuntimeDetail(t *testing.T) {
	t.Parallel()

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{ID: "DualRAM3DO", SystemID: "3DO"}})

	t.Run("with provider", func(t *testing.T) {
		t.Parallel()
		env := newLaunchersTestEnv(t, cache)
		env.Platform = &runtimeMockPlatform{
			MockPlatform: mocks.NewMockPlatform(),
			runtime: models.LauncherRuntime{
				Backend: models.LauncherBackendMisterCore,
				MisterCore: &models.MisterCoreInfo{
					Name: "3DO", File: "3DO_20250101.rbf", MGLPath: "_Console (Dual SDRAM)/3DO",
				},
			},
		}

		result, err := HandleLaunchers(env)
		require.NoError(t, err)
		resp, ok := result.(models.LaunchersResponse)
		require.True(t, ok)
		require.Len(t, resp.Launchers, 1)
		assert.Equal(t, models.LauncherBackendMisterCore, resp.Launchers[0].Backend)
		require.NotNil(t, resp.Launchers[0].MisterCore)
		assert.Equal(t, "3DO", resp.Launchers[0].MisterCore.Name)
	})

	t.Run("without provider", func(t *testing.T) {
		t.Parallel()
		env := newLaunchersTestEnv(t, cache)
		env.Platform = mocks.NewMockPlatform()

		result, err := HandleLaunchers(env)
		require.NoError(t, err)
		resp, ok := result.(models.LaunchersResponse)
		require.True(t, ok)
		require.Len(t, resp.Launchers, 1)
		assert.Empty(t, resp.Launchers[0].Backend)
		assert.Nil(t, resp.Launchers[0].MisterCore)
	})
}

// TestHandleLaunchers_OmitsLaunchableLaunchers pins that the generated
// launchers behind virtual systems and media are not offered as launcher
// choices. Each only runs its own zaparoo:// URI, so listing MiSTer's Paprium
// launcher as a Genesis override option was meaningless (#1683).
func TestHandleLaunchers_OmitsLaunchableLaunchers(t *testing.T) {
	t.Parallel()

	paprium := launchables.VirtualMedia{
		ID:       launchables.MisterGenesisPaprium,
		Name:     "Paprium",
		SystemID: systemdefs.SystemGenesis,
		Launch: func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
			return nil, nil //nolint:nilnil // test stub
		},
	}
	virtualLaunchers := launchables.LaunchersFor(nil, []launchables.VirtualMedia{paprium})
	require.Len(t, virtualLaunchers, 1)
	require.Equal(t, systemdefs.SystemGenesis, virtualLaunchers[0].SystemID)

	cache := &corehelpers.LauncherCache{}
	cache.InitializeFromSlice(append([]platforms.Launcher{
		{ID: "Genesis", SystemID: systemdefs.SystemGenesis},
	}, virtualLaunchers...))

	for _, params := range []string{``, `{"systems":["Genesis"]}`} {
		env := requests.RequestEnv{
			Context:       context.Background(),
			LauncherCache: cache,
		}
		if params != "" {
			env.Params = []byte(params)
		}
		result, err := HandleLaunchers(env)
		require.NoError(t, err)
		resp, ok := result.(models.LaunchersResponse)
		require.True(t, ok)
		require.Len(t, resp.Launchers, 1, "params %q", params)
		assert.Equal(t, "Genesis", resp.Launchers[0].ID)
	}
}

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

package mediascanner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type mediascannerLaunchablePlatform struct {
	*mocks.MockPlatform
	defs []launchables.Launchable
}

func (p *mediascannerLaunchablePlatform) Launchables(*config.Instance) []launchables.Launchable {
	return p.defs
}

func testVirtualLaunch() launchables.LaunchFunc {
	return func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
		return &os.Process{}, nil
	}
}

func TestNewIndexLauncherCacheIncludesPlatformLaunchers(t *testing.T) {
	id := uuid.MustParse("01890f4a-33e8-4d44-d3a8-56824d352000")
	item := launchables.VirtualMedia{
		ID:       id,
		SystemID: systemdefs.SystemCPS3,
		Name:     "Street Fighter III: 3rd Strike",
		Launch:   testVirtualLaunch(),
	}
	platform := &mediascannerLaunchablePlatform{
		MockPlatform: mocks.NewMockPlatform(),
		defs:         []launchables.Launchable{item},
	}
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{ID: "NativeLauncher", SystemID: systemdefs.SystemCPS3},
	})
	cfg := &config.Instance{}

	launcherCache, allLaunchers := newIndexLauncherCache(cfg, platform)

	assert.Len(t, allLaunchers, 3)
	audioLaunchers := launcherCache.GetLaunchersBySystem(systemdefs.SystemAudio)
	require.Len(t, audioLaunchers, 1, "native audio is indexed on every platform")
	assert.Equal(t, platforms.NativeAudioLauncherID, audioLaunchers[0].ID)
	systemLaunchers := launcherCache.GetLaunchersBySystem(systemdefs.SystemCPS3)
	require.Len(t, systemLaunchers, 2)

	virtualLauncherID := "ZaparooVirtual-" + launchables.EncodeID(id)
	var virtualLauncher *platforms.Launcher
	for i := range systemLaunchers {
		if systemLaunchers[i].ID == virtualLauncherID {
			virtualLauncher = &systemLaunchers[i]
			break
		}
	}
	require.NotNil(t, virtualLauncher)
	assert.True(t, helpers.PathIsLauncher(cfg, platform, virtualLauncher, item.ZapScript()))
	wrongURI := "zaparoo://aaaaaaaaaaaaaaaaaaaaaaaaaa/Wrong"
	assert.False(t, helpers.PathIsLauncher(cfg, platform, virtualLauncher, wrongURI))
	platform.AssertExpectations(t)
}

func TestNewNamesIndexIndexesVirtualMediaAndPreservesVirtualSystems(t *testing.T) {
	id := uuid.MustParse("01890f4a-33e8-4d44-d3a8-56824d352000")
	item := launchables.VirtualMedia{
		ID:       id,
		SystemID: systemdefs.SystemCPS3,
		Name:     "Street Fighter III: 3rd Strike",
		Launch:   testVirtualLaunch(),
	}

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()

	platform := &mediascannerLaunchablePlatform{
		MockPlatform: mocks.NewMockPlatform(),
		defs:         []launchables.Launchable{item},
	}
	platform.On("ID").Return("test-platform")
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{})

	count, err := NewNamesIndex(
		context.Background(),
		platform,
		cfg,
		[]systemdefs.System{{ID: systemdefs.SystemCPS3}},
		db,
		func(IndexStatus) {},
		nil,
	)

	require.NoError(t, err)
	assert.Equal(t, 1, count)
	media, err := db.MediaDB.GetMediaBySystemID(systemdefs.SystemCPS3)
	require.NoError(t, err)
	require.Len(t, media, 1)
	assert.Equal(t, item.ZapScript(), media[0].Path)
	assert.Equal(t, systemdefs.SystemCPS3, media[0].SystemID)
	platform.AssertExpectations(t)
}

// A platform can have an audio scanner of its own that covers the folders
// native audio names. A track both find is one media.
func TestNativeAudioFoldersOverlapAPlatformScanner(t *testing.T) {
	dir := t.TempDir()
	track := filepath.Join(dir, "Audio", "Track.mp3")
	require.NoError(t, os.MkdirAll(filepath.Dir(track), 0o750))
	require.NoError(t, os.WriteFile(track, nil, 0o600))

	launchers := []platforms.Launcher{{
		ID: "audio-scanner", SystemID: systemdefs.SystemAudio, SkipFilesystemScan: true,
		Scanner: func(context.Context, *config.Instance, string, []platforms.ScanResult) (
			[]platforms.ScanResult, error,
		) {
			return []platforms.ScanResult{{Path: track}}, nil
		},
	}}
	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("audio-test")
	pl.On("Settings").Return(platforms.Settings{})
	pl.On("RootDirs", mock.Anything).Return([]string{dir})
	pl.On("Launchers", mock.Anything).Return(launchers)
	cfg, err := testhelpers.NewTestConfig(testhelpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	db, cleanup := testhelpers.NewTestDatabase(t)
	t.Cleanup(cleanup)

	testLauncherCacheMutex.Lock()
	previous := helpers.GlobalLauncherCache
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		launchers[0], platforms.NativeAudioLauncher(nil, nil, nil, nil),
	})
	helpers.GlobalLauncherCache = cache
	t.Cleanup(func() {
		helpers.GlobalLauncherCache = previous
		testLauncherCacheMutex.Unlock()
	})

	for range 2 {
		_, err = NewNamesIndex(t.Context(), pl, cfg,
			[]systemdefs.System{{ID: systemdefs.SystemAudio}}, db, func(IndexStatus) {}, nil)
		require.NoError(t, err)
		rows, rowsErr := db.MediaDB.GetMediaBySystemID(systemdefs.SystemAudio)
		require.NoError(t, rowsErr)
		require.Len(t, rows, 1)
		assert.False(t, rows[0].IsMissing)
	}
}

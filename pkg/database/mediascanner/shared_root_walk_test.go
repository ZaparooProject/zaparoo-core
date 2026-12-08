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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// sharedRootFixture builds one folder listed by two systems' launchers: NES
// takes .nes and excludes the "Hacks" directory, SNES takes .nes and .sfc and
// excludes nothing. It installs the launchers in the global cache until the
// test ends.
func sharedRootFixture(
	tb testing.TB, filesPerDir int,
) (cfg *config.Instance, platform *mocks.MockPlatform, root string) {
	tb.Helper()
	root = tb.TempDir()
	for _, dir := range []string{"", "A", "A/Deep", "Hacks", "Hacks/More", ".hidden", "Ignored"} {
		dirPath := filepath.Join(root, dir)
		require.NoError(tb, os.MkdirAll(dirPath, 0o750))
		for i := range filesPerDir {
			for _, ext := range []string{".nes", ".sfc", ".txt"} {
				name := filepath.Join(dirPath, "Game "+string(rune('a'+i%26))+string(rune('a'+i/26%26))+ext)
				require.NoError(tb, os.WriteFile(name, []byte("x"), 0o600))
			}
		}
	}
	require.NoError(tb, os.WriteFile(filepath.Join(root, "Ignored", ".zaparooignore"), nil, 0o600))

	launchers := []platforms.Launcher{
		{
			ID: "nes-shared", SystemID: systemdefs.SystemNES, Folders: []string{root},
			Extensions: []string{".nes"}, ScanDirectoryExcludes: []string{"Hacks"},
		},
		{
			ID: "snes-shared", SystemID: systemdefs.SystemSNES, Folders: []string{root},
			Extensions: []string{".nes", ".sfc"},
		},
	}
	fs := testhelpers.NewMemoryFS()
	var err error
	cfg, err = testhelpers.NewTestConfig(fs, tb.TempDir())
	require.NoError(tb, err)
	platform = mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{})
	platform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	platform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(launchers)

	testLauncherCacheMutex.Lock()
	original := helpers.GlobalLauncherCache
	cache := &helpers.LauncherCache{}
	cache.Initialize(platform, cfg)
	helpers.GlobalLauncherCache = cache
	tb.Cleanup(func() {
		helpers.GlobalLauncherCache = original
		testLauncherCacheMutex.Unlock()
	})
	return cfg, platform, root
}

func scanResultPaths(results []platforms.ScanResult) []string {
	paths := make([]string, 0, len(results))
	for i := range results {
		paths = append(paths, results[i].Path)
	}
	return paths
}

// TestSharedRootWalkMatchesSeparateWalks checks that one walk serving two
// systems gives each exactly what its own walk gives, including a directory
// only one of them excludes.
func TestSharedRootWalkMatchesSeparateWalks(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	cfg, platform, root := sharedRootFixture(t, 3)
	ctx := context.Background()

	shared, err := getSharedRootScanResults(ctx, cfg, platform,
		[]string{systemdefs.SystemNES, systemdefs.SystemSNES}, root, nil, nil)
	require.NoError(t, err)

	for _, systemID := range []string{systemdefs.SystemNES, systemdefs.SystemSNES} {
		alone, aloneErr := getScanResultsReporting(ctx, cfg, platform, systemID, root, nil, nil)
		require.NoError(t, aloneErr)
		require.NotEmpty(t, alone, systemID)
		assert.ElementsMatch(t, scanResultPaths(alone), scanResultPaths(shared[systemID]), systemID)
	}
	for _, path := range scanResultPaths(shared[systemdefs.SystemNES]) {
		assert.NotContains(t, path, "Hacks", "NES excludes Hacks")
	}
	hacks := 0
	for _, path := range scanResultPaths(shared[systemdefs.SystemSNES]) {
		assert.NotContains(t, path, ".hidden")
		assert.NotContains(t, path, "Ignored")
		if filepath.Base(filepath.Dir(path)) == "Hacks" || filepath.Base(filepath.Dir(path)) == "More" {
			hacks++
		}
	}
	assert.Equal(t, 12, hacks, "SNES still walks the directory NES excludes")
}

// BenchmarkSharedRootWalk compares two systems that list the same folder
// walking it once each (separate) against one walk serving both (shared).
func BenchmarkSharedRootWalk(b *testing.B) {
	cfg, platform, root := sharedRootFixture(b, 300)
	ctx := context.Background()
	systems := []string{systemdefs.SystemNES, systemdefs.SystemSNES}
	b.Run("separate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			for _, systemID := range systems {
				if _, err := getScanResultsReporting(ctx, cfg, platform, systemID, root, nil, nil); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("shared", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := getSharedRootScanResults(ctx, cfg, platform, systems, root, nil, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestHeldScanResultsRoundTrip(t *testing.T) {
	t.Parallel()
	results := []platforms.ScanResult{
		{Path: "/g/a.nes"},
		{Path: "/g/b.zip/c.nes", UnicodeFileName: "c ü.nes"},
		{Path: ""},
		{Path: "/g/link.nes", LinkTarget: "/g/a.nes"},
		{Path: "kodi://1/x", NoExt: true, Name: "X", Source: &platforms.MediaSource{Path: "/s/x", Root: "/s"}},
		{Path: "/g/d.nes"},
	}
	held := packScanResults(results)
	assert.Equal(t, results, held.unpack())
	assert.Positive(t, held.size())
	empty := packScanResults(nil)
	assert.Empty(t, empty.unpack())
}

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

package cores

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRBFCacheRefresh_Basic(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.Refresh()

	systems, rbfs := cache.Count()
	t.Logf("Cache contains %d systems, %d RBF files", systems, rbfs)

	// On non-MiSTer systems, counts will be 0 (empty cache is valid)
	assert.GreaterOrEqual(t, systems, 0, "systems count should be non-negative")
	assert.GreaterOrEqual(t, rbfs, 0, "rbfs count should be non-negative")
}

func TestRBFCacheSetFilesystemDiscoversCores(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("media", "fat")
	coreDir := filepath.Join(root, "_Custom Cores", "Cores")
	require.NoError(t, fs.MkdirAll(coreDir, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(coreDir, "VGM_MD_MiSTer.rbf"), nil, 0o600))

	cache := &RBFCache{sdRoot: root}
	cache.SetFilesystem(fs)
	cache.Refresh()

	rbf, found := cache.GetBySystemID("MegaVGMDrive")
	require.True(t, found)
	assert.Equal(t, filepath.Join("_Custom Cores", "Cores", "VGM_MD_MiSTer"), rbf.MglName)
}

func TestRBFCacheGetByShortName_CaseInsensitive(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.Refresh()

	// Test case-insensitive lookup
	_, foundLower := cache.GetByShortName("nes")
	_, foundUpper := cache.GetByShortName("NES")
	_, foundMixed := cache.GetByShortName("Nes")

	// All should return same result (whether found or not depends on system)
	assert.Equal(t, foundLower, foundUpper, "lookups should be case-insensitive")
	assert.Equal(t, foundUpper, foundMixed, "lookups should be case-insensitive")
}

func TestRBFCacheRefresh_MultipleRefreshes(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.Refresh()

	initialSystems, initialRbfs := cache.Count()

	cache.Refresh()

	refreshedSystems, refreshedRbfs := cache.Count()

	t.Logf("Initial: %d systems, %d rbfs; Refreshed: %d systems, %d rbfs",
		initialSystems, initialRbfs, refreshedSystems, refreshedRbfs)

	assert.GreaterOrEqual(t, refreshedSystems, 0, "refreshed systems count should be non-negative")
	assert.GreaterOrEqual(t, refreshedRbfs, 0, "refreshed rbfs count should be non-negative")
}

func TestRBFCacheGetBySystemID(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.Refresh()

	// Unknown system should return false
	_, found := cache.GetBySystemID("UnknownSystem12345")
	assert.False(t, found, "unknown system should not be found")
}

func TestRBFCacheGetBySystemID_CacheHit(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{
		bySystemID: map[string]RBFInfo{
			"NES": {
				Path:      "/media/fat/_Console/NES_20231212.rbf",
				Filename:  "NES_20231212.rbf",
				ShortName: "NES",
				MglName:   "_Console/NES",
			},
		},
		byShortName: map[string][]RBFInfo{
			"nes": {{
				Path:      "/media/fat/_Console/NES_20231212.rbf",
				Filename:  "NES_20231212.rbf",
				ShortName: "NES",
				MglName:   "_Console/NES",
			}},
		},
	}

	// Test cache hit by system ID
	rbf, found := cache.GetBySystemID("NES")
	assert.True(t, found, "NES should be found in cache")
	assert.Equal(t, "_Console/NES", rbf.MglName)
	assert.Equal(t, "NES", rbf.ShortName)

	// Test cache hit by short name
	rbf, found = cache.GetByShortName("nes")
	assert.True(t, found, "nes should be found in cache")
	assert.Equal(t, "_Console/NES", rbf.MglName)

	// Verify count
	systems, rbfs := cache.Count()
	assert.Equal(t, 1, systems)
	assert.Equal(t, 1, rbfs)
}

func TestRBFCacheThreadSafety(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.Refresh()

	// Run concurrent reads and writes to verify no race conditions
	done := make(chan bool)

	// Multiple readers
	for range 10 {
		go func() {
			for range 100 {
				cache.GetBySystemID("NES")
				cache.GetByShortName("nes")
				cache.Count()
			}
			done <- true
		}()
	}

	// One writer refreshing
	go func() {
		for range 10 {
			cache.Refresh()
		}
		done <- true
	}()

	// Wait for all goroutines
	for range 11 {
		<-done
	}
}

func TestRegisterAltCore(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}

	// Register an alt core
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	// Verify it was stored
	cache.mu.RLock()
	rbfPaths, ok := cache.byLauncherID["2XPSX"]
	cache.mu.RUnlock()

	assert.True(t, ok, "launcher ID should be found")
	assert.Equal(t, []string{"_Other/PSX2XCPU"}, rbfPaths)
}

func TestRegisterAltCore_MultipleRegistrations(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}

	// Register multiple alt cores
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")
	cache.RegisterAltCore("PWMPSX", "_ConsolePWM/PSX_PWM")
	cache.RegisterAltCore("LLAPIPSX", "_LLAPI/PSX_LLAPI")

	cache.mu.RLock()
	assert.Len(t, cache.byLauncherID, 3, "should have 3 registered launchers")
	assert.Equal(t, []string{"_Other/PSX2XCPU"}, cache.byLauncherID["2XPSX"])
	assert.Equal(t, []string{"_ConsolePWM/PSX_PWM"}, cache.byLauncherID["PWMPSX"])
	assert.Equal(t, []string{"_LLAPI/PSX_LLAPI"}, cache.byLauncherID["LLAPIPSX"])
	cache.mu.RUnlock()
}

func TestGetByLauncherID_NotRegistered(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}

	// Lookup unregistered launcher should fail
	_, found := cache.GetByLauncherID("UnknownLauncher")
	assert.False(t, found, "unregistered launcher should not be found")
}

func TestGetByLauncherID_RegisteredButNotInShortNameCache(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{
		byShortName: make(map[string][]RBFInfo),
	}

	// Register an alt core
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	// Lookup should fail because PSX2XCPU isn't in byShortName
	_, found := cache.GetByLauncherID("2XPSX")
	assert.False(t, found, "should not be found when RBF not in cache")
}

func TestGetByLauncherID_CacheHit(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{
		byShortName: map[string][]RBFInfo{
			"psx2xcpu": {{
				Path:      "/media/fat/_Other/PSX2XCPU_20240101.rbf",
				Filename:  "PSX2XCPU_20240101.rbf",
				ShortName: "PSX2XCPU",
				MglName:   "_Other/PSX2XCPU",
			}},
		},
	}

	// Register an alt core
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	// Lookup should succeed
	rbf, found := cache.GetByLauncherID("2XPSX")
	assert.True(t, found, "registered launcher should be found")
	assert.Equal(t, "_Other/PSX2XCPU", rbf.MglName)
	assert.Equal(t, "PSX2XCPU", rbf.ShortName)
}

func TestGetByLauncherID_ExtractsShortNameFromPath(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{
		byShortName: map[string][]RBFInfo{
			"n64_80mhz": {{
				Path:      "/media/fat/_Other/N64_80MHz_20240101.rbf",
				Filename:  "N64_80MHz_20240101.rbf",
				ShortName: "N64_80MHz",
				MglName:   "_Other/N64_80MHz",
			}},
		},
	}

	// Register with nested path
	cache.RegisterAltCore("80MHzNintendo64", "_Other/N64_80MHz")

	// Lookup should extract short name from path and find it
	rbf, found := cache.GetByLauncherID("80MHzNintendo64")
	assert.True(t, found, "should find RBF by extracted short name")
	assert.Equal(t, "_Other/N64_80MHz", rbf.MglName)
}

// TestGetByLauncherID_MultipleCandidatesPrefersFirst verifies that when an alt
// core registers more than one candidate path (e.g. Sinden cores in the modern
// "Light Gun/" folder or the legacy "_Sinden/" folder), the first candidate
// that resolves wins when both are installed.
func TestGetByLauncherID_MultipleCandidatesPrefersFirst(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/Light Gun/NES-Sinden.rbf", ShortName: "NES-Sinden", MglName: "Light Gun/NES-Sinden"},
		{Path: "/media/fat/_Sinden/NES_Sinden.rbf", ShortName: "NES_Sinden", MglName: "_Sinden/NES_Sinden"},
	})
	cache.RegisterAltCore("SindenNES", "Light Gun/NES-Sinden", "_Sinden/NES_Sinden")

	rbf, found := cache.GetByLauncherID("SindenNES")
	assert.True(t, found, "registered launcher should be found")
	assert.Equal(t, "Light Gun/NES-Sinden", rbf.MglName, "should prefer the modern Light Gun path")
}

// TestGetByLauncherID_MultipleCandidatesFallsBack verifies that resolution falls
// through to a later candidate when the preferred one is not installed.
func TestGetByLauncherID_MultipleCandidatesFallsBack(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Sinden/NES_Sinden.rbf", ShortName: "NES_Sinden", MglName: "_Sinden/NES_Sinden"},
	})
	cache.RegisterAltCore("SindenNES", "Light Gun/NES-Sinden", "_Sinden/NES_Sinden")

	rbf, found := cache.GetByLauncherID("SindenNES")
	assert.True(t, found, "should fall back to the legacy candidate")
	assert.Equal(t, "_Sinden/NES_Sinden", rbf.MglName)
}

// TestGetByLauncherID_MultipleCandidatesNoneInstalled verifies that no candidate
// resolving returns not-found (Resolve then falls back to the base system core).
func TestGetByLauncherID_MultipleCandidatesNoneInstalled(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/NES_20240101.rbf", ShortName: "NES", MglName: "_Console/NES"},
	})
	cache.RegisterAltCore("SindenNES", "Light Gun/NES-Sinden", "_Sinden/NES_Sinden")

	_, found := cache.GetByLauncherID("SindenNES")
	assert.False(t, found, "no Sinden candidate installed should not resolve")
}

// TestRegression_Issue477_AltCoreUsesWrongRBFPath is a regression test for GitHub issue #477.
// Before the fix, alt cores like 2XPSX shared systemID ("PSX") with the main core, so the
// lookup returned the main core's path instead of the alt core's path.
func TestRegression_Issue477_AltCoreUsesWrongRBFPath(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/PSX_20240101.rbf", ShortName: "PSX", MglName: "_Console/PSX"},
		{Path: "/media/fat/_Other/PSX2XCPU_20240101.rbf", ShortName: "PSX2XCPU", MglName: "_Other/PSX2XCPU"},
	})
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	mainCore := &Core{ID: "PSX", RBF: "_Console/PSX"}
	mainInfo, err := cache.Resolve(nil, mainCore)
	require.NoError(t, err)
	assert.Equal(t, "_Console/PSX", mainInfo.MglName, "main PSX launcher should use standard PSX core")

	altCore := &Core{ID: "PSX", LauncherID: "2XPSX", RBF: "_Console/PSX"}
	altInfo, err := cache.Resolve(nil, altCore)
	require.NoError(t, err)
	assert.Equal(t, "_Other/PSX2XCPU", altInfo.MglName, "2XPSX launcher should use PSX2XCPU core")

	assert.NotEqual(t, mainInfo.MglName, altInfo.MglName,
		"alt core should resolve to different path than main core even though they share systemID")
}

func TestRBFCache_Resolve_LoadPath(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20260311.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
		{Path: "/media/fat/_Unstable/SNES_20260101.rbf", ShortName: "SNES", MglName: "_Unstable/SNES"},
	})

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_Unstable/SNES"
`))

	got, err := cache.Resolve(cfg, &Core{ID: "SNES", RBF: "_Console/SNES"})
	require.NoError(t, err)
	assert.Equal(t, "/media/fat/_Unstable/SNES_20260101.rbf", got.Path)
}

func TestRBFCache_Resolve_LoadPathInvalid(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20260311.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
	})

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_LLAPI/NonExistentCore"
`))

	_, err := cache.Resolve(cfg, &Core{ID: "SNES", RBF: "_Console/SNES"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "_LLAPI/NonExistentCore")
}

func TestRBFCache_Resolve_AltCoreUsesLauncherID(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/PSX_20240101.rbf", ShortName: "PSX", MglName: "_Console/PSX"},
		{Path: "/media/fat/_Other/PSX2XCPU_20240101.rbf", ShortName: "PSX2XCPU", MglName: "_Other/PSX2XCPU"},
	})
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	got, err := cache.Resolve(nil, &Core{ID: "PSX", LauncherID: "2XPSX", RBF: "_Console/PSX"})
	require.NoError(t, err)
	assert.Equal(t, "/media/fat/_Other/PSX2XCPU_20240101.rbf", got.Path)
}

func TestRBFCache_Resolve_RetroAchievementsAltCore(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/NES_20240101.rbf", ShortName: "NES", MglName: "_Console/NES"},
		{Path: "/media/fat/_RA_Cores/Cores/NES.rbf", ShortName: "NES", MglName: "_RA_Cores/Cores/NES"},
	})
	cache.RegisterAltCore("RANES", "_RA_Cores/Cores/NES")

	got, err := cache.Resolve(nil, &Core{ID: "NES", LauncherID: "RANES", RBF: "_Console/NES"})
	require.NoError(t, err)
	assert.Equal(t, "_RA_Cores/Cores/NES", got.MglName)
}

func TestResolveLauncherStrict_MissingAltCoreDoesNotFallBack(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20240101.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
	})
	cache.RegisterAltCore("LLAPISNES", "_LLAPI/SNES_LLAPI")

	// ResolveLauncher reports what a launch would actually load, which is the
	// stock core. Strict resolution must not, or every uninstalled alt core
	// family looks installed.
	got, ok := cache.ResolveLauncher(nil, "LLAPISNES", "SNES")
	require.True(t, ok)
	assert.Equal(t, "_Console/SNES", got.MglName)

	_, ok = cache.ResolveLauncherStrict(nil, "LLAPISNES", "SNES")
	assert.False(t, ok)
}

func TestResolveLauncherStrict_InstalledAltCoreResolves(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20240101.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
		{
			Path:      "/media/fat/_LLAPI/SNES_LLAPI_20240101.rbf",
			ShortName: "SNES_LLAPI", MglName: "_LLAPI/SNES_LLAPI",
		},
	})
	cache.RegisterAltCore("LLAPISNES", "_LLAPI/SNES_LLAPI")

	got, ok := cache.ResolveLauncherStrict(nil, "LLAPISNES", "SNES")
	require.True(t, ok)
	assert.Equal(t, "_LLAPI/SNES_LLAPI", got.MglName)
}

func TestResolveLauncherStrict_StockLauncherStillResolves(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20240101.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
	})

	got, ok := cache.ResolveLauncherStrict(nil, "SNES", "SNES")
	require.True(t, ok)
	assert.Equal(t, "_Console/SNES", got.MglName)
}

func TestRBFCache_Resolve_AltCoreFallsBackToSystemID(t *testing.T) {
	t.Parallel()

	// LauncherID set but not registered — should fall back to system ID lookup.
	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/PSX_20240101.rbf", ShortName: "PSX", MglName: "_Console/PSX"},
	})

	got, err := cache.Resolve(nil, &Core{ID: "PSX", LauncherID: "2XPSX", RBF: "_Console/PSX"})
	require.NoError(t, err)
	assert.Equal(t, "/media/fat/_Console/PSX_20240101.rbf", got.Path)
}

func TestRBFCache_Resolve_NotInCache(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs(nil)

	_, err := cache.Resolve(nil, &Core{ID: "Nintendo64", RBF: "_Console/N64"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Nintendo64")
}

func TestAltCorePaths_NotRegistered(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	assert.Nil(t, cache.AltCorePaths("NotRegistered"))
}

func TestAltCorePaths_ReturnsRegisteredOrder(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.RegisterAltCore("Sinden", "Light Gun/Core", "_Sinden/Core")
	assert.Equal(t, []string{"Light Gun/Core", "_Sinden/Core"}, cache.AltCorePaths("Sinden"))
}

func TestResolveLauncher_LoadPathOverride(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20260311.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
		{Path: "/media/fat/_Unstable/SNES_20260101.rbf", ShortName: "SNES", MglName: "_Unstable/SNES"},
	})

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_Unstable/SNES"
`))

	got, ok := cache.ResolveLauncher(cfg, "SNES", "SNES")
	require.True(t, ok)
	assert.Equal(t, "/media/fat/_Unstable/SNES_20260101.rbf", got.Path)
}

func TestResolveLauncher_LoadPathInvalidIsAMiss(t *testing.T) {
	t.Parallel()

	// An explicit but non-resolving load_path must not fall through to the
	// alt-core or system ID lookups — Resolve treats this as an error, and
	// ResolveLauncher must treat it as a miss rather than reporting a
	// different core than the one configured.
	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20260311.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
	})

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_LLAPI/NonExistentCore"
`))

	_, ok := cache.ResolveLauncher(cfg, "SNES", "SNES")
	assert.False(t, ok)
}

func TestResolveLauncher_AltCoreID(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/PSX_20240101.rbf", ShortName: "PSX", MglName: "_Console/PSX"},
		{Path: "/media/fat/_Other/PSX2XCPU_20240101.rbf", ShortName: "PSX2XCPU", MglName: "_Other/PSX2XCPU"},
	})
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	got, ok := cache.ResolveLauncher(nil, "2XPSX", "PSX")
	require.True(t, ok)
	assert.Equal(t, "/media/fat/_Other/PSX2XCPU_20240101.rbf", got.Path)
}

func TestResolveLauncher_AltCoreFallsBackToSystemID(t *testing.T) {
	t.Parallel()

	// Mirrors Resolve's real launch-time behavior: an alt core whose own
	// RBF isn't installed silently falls back to the base system core.
	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/PSX_20240101.rbf", ShortName: "PSX", MglName: "_Console/PSX"},
	})

	got, ok := cache.ResolveLauncher(nil, "2XPSX", "PSX")
	require.True(t, ok)
	assert.Equal(t, "/media/fat/_Console/PSX_20240101.rbf", got.Path)
}

func TestResolveLauncher_SystemIDOnly(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Path: "/media/fat/_Console/SNES_20260311.rbf", ShortName: "SNES", MglName: "_Console/SNES"},
	})

	got, ok := cache.ResolveLauncher(nil, "SNES", "SNES")
	require.True(t, ok)
	assert.Equal(t, "_Console/SNES", got.MglName)
}

func TestResolveLauncher_NotInCache(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs(nil)

	_, ok := cache.ResolveLauncher(nil, "Nintendo64", "Nintendo64")
	assert.False(t, ok)
}

func TestSplitRBFPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input     string
		wantDir   string
		wantShort string
	}{
		{"_Console/SNES", "_Console", "SNES"},
		{"_ConsolePWM/_Turbo/PSX2XCPU_PWM", "_ConsolePWM/_Turbo", "PSX2XCPU_PWM"},
		{"SNES", "", "SNES"},
		{"", "", ""},
		{"_Console/", "_Console", ""},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()

			dir, short := splitRBFPath(tc.input)
			assert.Equal(t, tc.wantDir, dir)
			assert.Equal(t, tc.wantShort, short)
		})
	}
}

func TestSelectByCanonicalDir(t *testing.T) {
	t.Parallel()

	console := RBFInfo{Path: "/media/fat/_Console/SNES_20240101.rbf", ShortName: "SNES", MglName: "_Console/SNES"}
	unstable := RBFInfo{Path: "/media/fat/_Unstable/SNES_20251001.rbf", ShortName: "SNES", MglName: "_Unstable/SNES"}
	rootLevel := RBFInfo{Path: "/media/fat/SNES_20240101.rbf", ShortName: "SNES", MglName: "SNES"}

	tests := []struct {
		name         string
		canonicalDir string
		wantMglName  string
		candidates   []RBFInfo
		wantOk       bool
	}{
		{
			name:         "empty candidates",
			candidates:   nil,
			canonicalDir: "_Console",
			wantOk:       false,
		},
		{
			name:         "single candidate any dir",
			candidates:   []RBFInfo{unstable},
			canonicalDir: "_Console",
			wantOk:       true,
			wantMglName:  "_Unstable/SNES",
		},
		{
			name:         "canonical match wins",
			candidates:   []RBFInfo{unstable, console},
			canonicalDir: "_Console",
			wantOk:       true,
			wantMglName:  "_Console/SNES",
		},
		{
			name:         "canonical match wins reversed order",
			candidates:   []RBFInfo{console, unstable},
			canonicalDir: "_Console",
			wantOk:       true,
			wantMglName:  "_Console/SNES",
		},
		{
			name:         "no canonical match falls back to first",
			candidates:   []RBFInfo{unstable, console},
			canonicalDir: "_Homebrew",
			wantOk:       true,
			wantMglName:  "_Unstable/SNES",
		},
		{
			name:         "empty canonical dir falls back to first when no root-level core",
			candidates:   []RBFInfo{unstable, console},
			canonicalDir: "",
			wantOk:       true,
			wantMglName:  "_Unstable/SNES",
		},
		{
			name:         "empty canonical dir selects root-level core",
			candidates:   []RBFInfo{console, unstable, rootLevel},
			canonicalDir: "",
			wantOk:       true,
			wantMglName:  "SNES",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := selectByCanonicalDir(tc.candidates, tc.canonicalDir)
			assert.Equal(t, tc.wantOk, ok)
			if ok {
				assert.Equal(t, tc.wantMglName, got.MglName)
			}
		})
	}
}

func TestBuildFromRBFs_IgnoresForkOnlyDefault(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
		Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
		ShortName: "GBA_20260528_ceb4a49_DB9",
		MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
	}})

	_, ok := cache.bySystemID["GBA"]
	assert.False(t, ok, "fork-only core must not become default GBA core")
}

func TestBuildFromRBFs_PrefersOriginalWhenForkAlsoExists(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{
			Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
			Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
			ShortName: "GBA_20260528_ceb4a49_DB9",
			MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
		},
		{
			Path:      "/media/fat/_Console/GBA_20260528.rbf",
			Filename:  "GBA_20260528.rbf",
			ShortName: "GBA",
			MglName:   "_Console/GBA",
		},
	})

	rbf, ok := cache.bySystemID["GBA"]
	assert.True(t, ok, "original GBA core should be mapped")
	assert.Equal(t, "_Console/GBA", rbf.MglName)
}

func TestUnstableCoreBaseName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		shortName string
		wantBase  string
		wantOK    bool
	}{
		{name: "3DO", shortName: "3DO_unstable_20260715_0995eb", wantBase: "3DO", wantOK: true},
		{
			name:      "base with underscore",
			shortName: "Saturn_DualSDRAM_unstable_20260720_176386",
			wantBase:  "Saturn_DualSDRAM",
			wantOK:    true,
		},
		{
			name:      "base with hyphen",
			shortName: "ZX-Spectrum_unstable_20260713_0746f6",
			wantBase:  "ZX-Spectrum",
			wantOK:    true,
		},
		{name: "case insensitive marker", shortName: "NES_UNSTABLE_20260720_13773d", wantBase: "NES", wantOK: true},
		{name: "missing base", shortName: "_unstable_20260715_0995eb"},
		{name: "invalid date", shortName: "3DO_unstable_2026071_0995eb"},
		{name: "invalid hash", shortName: "3DO_unstable_20260715_not-hex"},
		{name: "missing hash", shortName: "3DO_unstable_20260715_"},
		{name: "extra suffix", shortName: "3DO_unstable_20260715_0995eb_extra"},
		{name: "different marker", shortName: "3DO_beta_20260715_0995eb"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, ok := unstableCoreBaseName(tc.shortName)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantBase, base)
		})
	}
}

func TestBuildFromRBFs_ResolvesCoreByAlias(t *testing.T) {
	t.Parallel()

	rbf := func(dir, name string) RBFInfo {
		return RBFInfo{
			Path:      filepath.Join("media", "fat", dir, name+".rbf"),
			Filename:  name + ".rbf",
			ShortName: stripOfficialDateSuffix(name),
			MglName:   filepath.Join(dir, stripOfficialDateSuffix(name)),
		}
	}

	t.Run("release candidate build resolves", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{rbf("_Console", "Marty_20260927_RC3")})

		got, err := cache.Resolve(nil, &Core{ID: "FMTowns", RBF: "_Console/Marty"})
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("_Console", "Marty_20260927_RC3"), got.MglName)
	})

	t.Run("newest matching build wins", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{
			rbf("_Console", "Marty_20260901_RC1"),
			rbf("_Console", "Marty_20260927_RC3"),
		})

		got, ok := cache.GetBySystemID("FMTowns")
		require.True(t, ok)
		assert.Equal(t, filepath.Join("_Console", "Marty_20260927_RC3"), got.MglName)
	})

	t.Run("exact name beats alias", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{
			rbf("_Console", "Marty_20260927_RC3"),
			rbf("_Console", "Marty"),
		})

		got, ok := cache.GetBySystemID("FMTowns")
		require.True(t, ok)
		assert.Equal(t, filepath.Join("_Console", "Marty"), got.MglName)
	})

	t.Run("unrelated core does not match", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{rbf("_Console", "MartyMcFly_20260927")})

		_, ok := cache.GetBySystemID("FMTowns")
		assert.False(t, ok)
	})

	t.Run("MSX1 falls back to the MSX core", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{rbf("_Computer", "MSX_20261212")})

		got, ok := cache.GetBySystemID("MSX1")
		require.True(t, ok)
		assert.Equal(t, filepath.Join("_Computer", "MSX"), got.MglName)
	})

	t.Run("installed MSX1 core beats the MSX alias", func(t *testing.T) {
		t.Parallel()

		cache := &RBFCache{}
		cache.BuildFromRBFs([]RBFInfo{
			rbf("_Computer", "MSX_20261212"),
			rbf("_Computer", "MSX1_20240101"),
		})

		got, ok := cache.GetBySystemID("MSX1")
		require.True(t, ok)
		assert.Equal(t, filepath.Join("_Computer", "MSX1"), got.MglName)
	})
}

func TestBuildFromRBFs_UsesUnstableNightlyFallback(t *testing.T) {
	t.Parallel()

	unstablePath := filepath.Join("media", "fat", "_Unstable", "3DO_unstable_20260715_0995eb.rbf")
	unstableMGL := filepath.Join("_Unstable", "3DO_unstable_20260715_0995eb")
	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      unstablePath,
		Filename:  filepath.Base(unstablePath),
		ShortName: "3DO_unstable_20260715_0995eb",
		MglName:   unstableMGL,
	}})

	got, err := cache.Resolve(nil, &Core{ID: "3DO", RBF: filepath.Join("_Console", "3DO")})
	require.NoError(t, err)
	assert.Equal(t, unstablePath, got.Path)
	assert.Equal(t, unstableMGL, got.MglName)

	_, exactFound := cache.GetByShortName("3DO")
	assert.False(t, exactFound, "unstable fallback must not become an exact short-name alias")
	_, rbfCount := cache.Count()
	assert.Equal(t, 1, rbfCount)
}

func TestBuildFromRBFs_PrefersOfficialOverUnstable(t *testing.T) {
	t.Parallel()

	official := RBFInfo{
		Path:      filepath.Join("media", "fat", "_Console", "3DO_20260717.rbf"),
		Filename:  "3DO_20260717.rbf",
		ShortName: "3DO",
		MglName:   filepath.Join("_Console", "3DO"),
	}
	unstable := RBFInfo{
		Path:      filepath.Join("media", "fat", "_Unstable", "3DO_unstable_20260715_0995eb.rbf"),
		Filename:  "3DO_unstable_20260715_0995eb.rbf",
		ShortName: "3DO_unstable_20260715_0995eb",
		MglName:   filepath.Join("_Unstable", "3DO_unstable_20260715_0995eb"),
	}

	for _, files := range [][]RBFInfo{{unstable, official}, {official, unstable}} {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)
		got, ok := cache.GetBySystemID("3DO")
		require.True(t, ok)
		assert.Equal(t, official.Path, got.Path)
	}
}

func TestBuildFromRBFs_SelectsNewestUnstableNightly(t *testing.T) {
	t.Parallel()

	older := RBFInfo{
		Path:      filepath.Join("media", "fat", "_Unstable", "3DO_unstable_20260714_ffffff.rbf"),
		Filename:  "3DO_unstable_20260714_ffffff.rbf",
		ShortName: "3DO_unstable_20260714_ffffff",
		MglName:   filepath.Join("_Unstable", "3DO_unstable_20260714_ffffff"),
	}
	newer := RBFInfo{
		Path:      filepath.Join("media", "fat", "_Unstable", "3DO_unstable_20260715_000001.rbf"),
		Filename:  "3DO_unstable_20260715_000001.rbf",
		ShortName: "3DO_unstable_20260715_000001",
		MglName:   filepath.Join("_Unstable", "3DO_unstable_20260715_000001"),
	}

	for _, files := range [][]RBFInfo{{older, newer}, {newer, older}} {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)
		got, ok := cache.GetBySystemID("3DO")
		require.True(t, ok)
		assert.Equal(t, newer.Path, got.Path)
	}
}

func TestRBFCache_ForceRefreshBypassesFastPath(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("media", "fat")
	consoleDir := filepath.Join(root, "_Console")
	require.NoError(t, fs.MkdirAll(consoleDir, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(consoleDir, "NES_20260701.rbf"), nil, 0o600))

	cache := &RBFCache{fs: fs, sdRoot: root}
	cache.Refresh()
	_, found := cache.GetBySystemID("NES")
	require.True(t, found)

	require.NoError(t, afero.WriteFile(fs, filepath.Join(consoleDir, "3DO_20260717.rbf"), nil, 0o600))
	var err error
	cache.lastDirMtimes, err = snapshotDirMtimesWithFS(fs, root)
	require.NoError(t, err)
	cache.lastRootRBFs, err = snapshotRootRBFsWithFS(fs, root)
	require.NoError(t, err)

	cache.Refresh()
	_, found = cache.GetBySystemID("3DO")
	assert.False(t, found, "normal refresh should use unchanged-snapshot fast path")

	require.NoError(t, cache.ForceRefresh())
	got, found := cache.GetBySystemID("3DO")
	require.True(t, found)
	assert.Equal(t, filepath.Join("_Console", "3DO"), got.MglName)
}

func TestRBFCache_ForceRefreshFailurePreservesCache(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{
		fs:     afero.NewMemMapFs(),
		sdRoot: filepath.Join("missing", "root"),
	}
	existing := RBFInfo{
		Path:      filepath.Join("media", "fat", "_Console", "NES_20260701.rbf"),
		Filename:  "NES_20260701.rbf",
		ShortName: "NES",
		MglName:   filepath.Join("_Console", "NES"),
	}
	cache.BuildFromRBFs([]RBFInfo{existing})

	require.Error(t, cache.ForceRefresh())
	got, found := cache.GetBySystemID("NES")
	require.True(t, found)
	assert.Equal(t, existing, got)
	assert.True(t, cache.NeedsRescan())
}

func TestGetByLauncherID_GlobRegisteredAltCore(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Console/MegaDrive_20260528_fef1285_DB9.rbf",
		Filename:  "MegaDrive_20260528_fef1285_DB9.rbf",
		ShortName: "MegaDrive_20260528_fef1285_DB9",
		MglName:   "_Console/MegaDrive_20260528_fef1285_DB9",
	}})
	cache.RegisterAltCore("DB9MegaDrive", "_Console/MegaDrive_<date>_<hash>_DB9")

	got, ok := cache.GetByLauncherID("DB9MegaDrive")
	require.True(t, ok)
	assert.Equal(t, "_Console/MegaDrive_20260528_fef1285_DB9", got.MglName)
}

func TestRBFCache_Resolve_GlobAltCore(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Console/MegaDrive_20260528_fef1285_DB9.rbf",
		Filename:  "MegaDrive_20260528_fef1285_DB9.rbf",
		ShortName: "MegaDrive_20260528_fef1285_DB9",
		MglName:   "_Console/MegaDrive_20260528_fef1285_DB9",
	}})
	cache.RegisterAltCore("DB9MegaDrive", "_Console/MegaDrive_<date>_<hash>_DB9")

	got, err := cache.Resolve(nil, &Core{ID: "Genesis", LauncherID: "DB9MegaDrive", RBF: "_Console/MegaDrive"})
	require.NoError(t, err)
	assert.Equal(t, "_Console/MegaDrive_20260528_fef1285_DB9", got.MglName)
}

func TestGetByMglPath_GlobSelectsNewestMatch(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{
			Path:      "/media/fat/_Console/GBA_20260527_aaaaaaa_DB9.rbf",
			Filename:  "GBA_20260527_aaaaaaa_DB9.rbf",
			ShortName: "GBA_20260527_aaaaaaa_DB9",
			MglName:   "_Console/GBA_20260527_aaaaaaa_DB9",
		},
		{
			Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
			Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
			ShortName: "GBA_20260528_ceb4a49_DB9",
			MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
		},
	})

	got, ok := cache.GetByMglPath("_Console/GBA_<date>_<hash>_DB9")
	require.True(t, ok)
	assert.Equal(t, "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf", got.Path)
}

func TestGetByMglPath_GlobRespectsDirectory(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{
			Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
			Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
			ShortName: "GBA_20260528_ceb4a49_DB9",
			MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
		},
		{
			Path:      "/media/fat/_LLAPI/GBA_LLAPI_20251205.rbf",
			Filename:  "GBA_LLAPI_20251205.rbf",
			ShortName: "GBA_LLAPI",
			MglName:   "_LLAPI/GBA_LLAPI",
		},
	})

	got, ok := cache.GetByMglPath("_Console/GBA_<date>_<hash>_DB9")
	require.True(t, ok)
	assert.Equal(t, "_Console/GBA_20260528_ceb4a49_DB9", got.MglName)
}

func TestGetByMglPath_DB9BasePatternExcludesVariants(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{
			Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
			Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
			ShortName: "GBA_20260528_ceb4a49_DB9",
			MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
		},
		{
			Path:      "/media/fat/_Console/GBA_accuracy_20260528_e466e14_DB9.rbf",
			Filename:  "GBA_accuracy_20260528_e466e14_DB9.rbf",
			ShortName: "GBA_accuracy_20260528_e466e14_DB9",
			MglName:   "_Console/GBA_accuracy_20260528_e466e14_DB9",
		},
	})

	got, ok := cache.GetByMglPath("_Console/GBA_<date>_<hash>_DB9")
	require.True(t, ok)
	assert.Equal(t, "_Console/GBA_20260528_ceb4a49_DB9", got.MglName)

	got, ok = cache.GetByMglPath("_Console/GBA_accuracy_<date>_<hash>_DB9")
	require.True(t, ok)
	assert.Equal(t, "_Console/GBA_accuracy_20260528_e466e14_DB9", got.MglName)
}

func TestGetByMglPath_DB9BasePatternsExcludeKnownVariants(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		basePattern string
		base        RBFInfo
		variant     RBFInfo
	}{
		{
			name:        "PSX excludes DualSDRAM",
			basePattern: "_Console/PSX_<date>_<hash>_DB9",
			base: RBFInfo{
				Path:      "/media/fat/_Console/PSX_20260528_38792bb_DB9.rbf",
				Filename:  "PSX_20260528_38792bb_DB9.rbf",
				ShortName: "PSX_20260528_38792bb_DB9",
				MglName:   "_Console/PSX_20260528_38792bb_DB9",
			},
			variant: RBFInfo{
				Path:      "/media/fat/_Console/PSX_DualSDRAM_20260528_38792bb_DB9.rbf",
				Filename:  "PSX_DualSDRAM_20260528_38792bb_DB9.rbf",
				ShortName: "PSX_DualSDRAM_20260528_38792bb_DB9",
				MglName:   "_Console/PSX_DualSDRAM_20260528_38792bb_DB9",
			},
		},
		{
			name:        "Saturn excludes DualSDRAM",
			basePattern: "_Console/Saturn_<date>_<hash>_DB9",
			base: RBFInfo{
				Path:      "/media/fat/_Console/Saturn_20260530_d4b8f3d_DB9.rbf",
				Filename:  "Saturn_20260530_d4b8f3d_DB9.rbf",
				ShortName: "Saturn_20260530_d4b8f3d_DB9",
				MglName:   "_Console/Saturn_20260530_d4b8f3d_DB9",
			},
			variant: RBFInfo{
				Path:      "/media/fat/_Console/Saturn_DualSDRAM_20260530_d4b8f3d_DB9.rbf",
				Filename:  "Saturn_DualSDRAM_20260530_d4b8f3d_DB9.rbf",
				ShortName: "Saturn_DualSDRAM_20260530_d4b8f3d_DB9",
				MglName:   "_Console/Saturn_DualSDRAM_20260530_d4b8f3d_DB9",
			},
		},
		{
			name:        "NeoGeo excludes 24MHz",
			basePattern: "_Console/NeoGeo_<date>_<hash>_DB9",
			base: RBFInfo{
				Path:      "/media/fat/_Console/NeoGeo_20260528_9d7ef5f_DB9.rbf",
				Filename:  "NeoGeo_20260528_9d7ef5f_DB9.rbf",
				ShortName: "NeoGeo_20260528_9d7ef5f_DB9",
				MglName:   "_Console/NeoGeo_20260528_9d7ef5f_DB9",
			},
			variant: RBFInfo{
				Path:      "/media/fat/_Console/NeoGeo_24MHz_cpu_only_20260528_bc199bf_DB9.rbf",
				Filename:  "NeoGeo_24MHz_cpu_only_20260528_bc199bf_DB9.rbf",
				ShortName: "NeoGeo_24MHz_cpu_only_20260528_bc199bf_DB9",
				MglName:   "_Console/NeoGeo_24MHz_cpu_only_20260528_bc199bf_DB9",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cache := &RBFCache{}
			cache.BuildFromRBFs([]RBFInfo{tc.variant, tc.base})

			got, ok := cache.GetByMglPath(tc.basePattern)
			require.True(t, ok)
			assert.Equal(t, tc.base.MglName, got.MglName)
		})
	}
}

func TestGetByMglPath_InvalidGlobReturnsFalse(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
		Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
		ShortName: "GBA_20260528_ceb4a49_DB9",
		MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
	}})

	_, ok := cache.GetByMglPath("_Console/GBA_[")
	assert.False(t, ok)
}

func TestRBFCache_Resolve_ForkRequiresExplicitLoadPath(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
		Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
		ShortName: "GBA_20260528_ceb4a49_DB9",
		MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
	}})

	_, err := cache.Resolve(nil, &Core{ID: "GBA", RBF: "_Console/GBA"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no original core found for system GBA")
	assert.Contains(t, err.Error(), "_Console/GBA_20260528_ceb4a49_DB9")
	assert.Contains(t, err.Error(), "load_path")

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "GBA"
load_path = "_Console/GBA_20260528_ceb4a49_DB9"
`))

	got, err := cache.Resolve(cfg, &Core{ID: "GBA", RBF: "_Console/GBA"})
	require.NoError(t, err)
	assert.Equal(t, "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf", got.Path)
}

func TestBuildFromRBFs_PrefersCanonicalDir(t *testing.T) {
	t.Parallel()

	console := RBFInfo{
		Path:      "/media/fat/_Console/SNES_20240101.rbf",
		Filename:  "SNES_20240101.rbf",
		ShortName: "SNES",
		MglName:   "_Console/SNES",
	}
	unstable := RBFInfo{
		Path:      "/media/fat/_Unstable/SNES_20251001.rbf",
		Filename:  "SNES_20251001.rbf",
		ShortName: "SNES",
		MglName:   "_Unstable/SNES",
	}

	// Canonical dir wins regardless of iteration order
	for _, files := range [][]RBFInfo{
		{console, unstable},
		{unstable, console},
	} {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)

		rbf, ok := cache.bySystemID["SNES"]
		assert.True(t, ok, "SNES should be mapped")
		assert.Equal(t, "_Console/SNES", rbf.MglName, "canonical dir must win")
	}
}

func TestBuildFromRBFs_FallsBackToNonCanonical(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_Unstable/SNES_20251001.rbf",
		Filename:  "SNES_20251001.rbf",
		ShortName: "SNES",
		MglName:   "_Unstable/SNES",
	}})

	rbf, ok := cache.bySystemID["SNES"]
	assert.True(t, ok, "SNES should be mapped via fallback")
	assert.Equal(t, "_Unstable/SNES", rbf.MglName, "fallback to non-canonical when canonical absent")
}

func TestGetByLauncherID_PrefersCanonicalDir(t *testing.T) {
	t.Parallel()

	other := RBFInfo{
		Path:      "/media/fat/_Other/PSX2XCPU_20240101.rbf",
		Filename:  "PSX2XCPU_20240101.rbf",
		ShortName: "PSX2XCPU",
		MglName:   "_Other/PSX2XCPU",
	}
	unstable := RBFInfo{
		Path:      "/media/fat/_Unstable/PSX2XCPU_20251001.rbf",
		Filename:  "PSX2XCPU_20251001.rbf",
		ShortName: "PSX2XCPU",
		MglName:   "_Unstable/PSX2XCPU",
	}

	cache := &RBFCache{
		byShortName: map[string][]RBFInfo{
			"psx2xcpu": {unstable, other},
		},
	}
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	rbf, found := cache.GetByLauncherID("2XPSX")
	assert.True(t, found)
	assert.Equal(t, "_Other/PSX2XCPU", rbf.MglName, "registered canonical dir must win")

	// Returns false when only a non-matching directory is present
	cache2 := &RBFCache{
		byShortName: map[string][]RBFInfo{
			"psx2xcpu": {unstable},
		},
	}
	cache2.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	_, found = cache2.GetByLauncherID("2XPSX")
	assert.False(t, found, "directory mismatch should not resolve")
}

func TestGetByMglPath(t *testing.T) {
	t.Parallel()

	console := RBFInfo{
		Path:      "/media/fat/_Console/SNES_20240101.rbf",
		Filename:  "SNES_20240101.rbf",
		ShortName: "SNES",
		MglName:   "_Console/SNES",
	}
	unstable := RBFInfo{
		Path:      "/media/fat/_Unstable/SNES_20251001.rbf",
		Filename:  "SNES_20251001.rbf",
		ShortName: "SNES",
		MglName:   "_Unstable/SNES",
	}

	cache := &RBFCache{
		byShortName: map[string][]RBFInfo{
			"snes": {console, unstable},
		},
	}

	// Prefers the directory embedded in the mgl path
	rbf, ok := cache.GetByMglPath("_Unstable/SNES")
	assert.True(t, ok)
	assert.Equal(t, "_Unstable/SNES", rbf.MglName)

	rbf, ok = cache.GetByMglPath("_Console/SNES")
	assert.True(t, ok)
	assert.Equal(t, "_Console/SNES", rbf.MglName)

	// Returns false when dir doesn't match any candidate
	_, ok = cache.GetByMglPath("_Homebrew/SNES")
	assert.False(t, ok)

	// Returns false when short name unknown
	_, ok = cache.GetByMglPath("_Console/Unknown12345")
	assert.False(t, ok)
}

func TestBuildFromRBFs_PrefersNewestReleaseBuild(t *testing.T) {
	t.Parallel()

	root := filepath.Join("media", "fat")
	at := func(name string) RBFInfo {
		return parseRBFPathAt(root, filepath.Join(root, "_Console", name))
	}
	older := at("PSX_20240101.rbf")
	newer := at("PSX_20241010.rbf")
	undated := at("PSX.rbf")
	unstable := at("PSX_unstable_20250101_abc123.rbf")

	orders := [][]RBFInfo{
		{older, newer, undated, unstable},
		{unstable, undated, newer, older},
		{undated, older, unstable, newer},
	}
	for _, files := range orders {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)

		got, ok := cache.GetBySystemID("PSX")
		require.True(t, ok)
		assert.Equal(t, newer.Path, got.Path)
		assert.Equal(t, filepath.Join("_Console", "PSX_20241010"), got.MglExactName())

		got, ok = cache.GetByMglPath(filepath.Join("_Console", "PSX"))
		require.True(t, ok)
		assert.Equal(t, newer.Path, got.Path)

		got, ok = cache.GetByShortName("PSX")
		require.True(t, ok)
		assert.Equal(t, newer.Path, got.Path)
	}
}

func TestBuildFromRBFs_DatedReleaseBeatsUndated(t *testing.T) {
	t.Parallel()

	root := filepath.Join("media", "fat")
	dated := parseRBFPathAt(root, filepath.Join(root, "_Console", "PSX_20240101.rbf"))
	undated := parseRBFPathAt(root, filepath.Join(root, "_Console", "PSX.rbf"))

	for _, files := range [][]RBFInfo{{undated, dated}, {dated, undated}} {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)
		got, ok := cache.GetBySystemID("PSX")
		require.True(t, ok)
		assert.Equal(t, dated.Path, got.Path)
	}
}

func TestGetByMglPath_GlobPrefersNewestReleaseBuild(t *testing.T) {
	t.Parallel()

	root := filepath.Join("media", "fat")
	older := parseRBFPathAt(root, filepath.Join(root, "_Console", "PSX2P_20240101.rbf"))
	newer := parseRBFPathAt(root, filepath.Join(root, "_Console", "PSX2P_20241010.rbf"))

	for _, files := range [][]RBFInfo{{older, newer}, {newer, older}} {
		cache := &RBFCache{}
		cache.BuildFromRBFs(files)
		got, ok := cache.GetByMglPath(filepath.Join("_Console", "PSX2*"))
		require.True(t, ok)
		assert.Equal(t, newer.Path, got.Path)
	}
}

func TestRBFCacheGenerationChangesOnRebuild(t *testing.T) {
	t.Parallel()
	cache := &RBFCache{}
	before := cache.Generation()
	cache.BuildFromRBFs(nil)
	first := cache.Generation()
	assert.NotEqual(t, before, first)
	assert.Equal(t, first, cache.Generation(), "reading it does not change it")
	cache.BuildFromRBFs(nil)
	assert.NotEqual(t, first, cache.Generation())
}

// Wildcard lookups are remembered, but only for the core index they were
// made against: installing a newer build must be seen at once.
func TestGetByMglPath_GlobMemoFollowsRebuild(t *testing.T) {
	t.Parallel()

	older := RBFInfo{
		Path:      "/media/fat/_Console/GBA_20260527_aaaaaaa_DB9.rbf",
		Filename:  "GBA_20260527_aaaaaaa_DB9.rbf",
		ShortName: "GBA_20260527_aaaaaaa_DB9",
		MglName:   "_Console/GBA_20260527_aaaaaaa_DB9",
	}
	newer := RBFInfo{
		Path:      "/media/fat/_Console/GBA_20260528_ceb4a49_DB9.rbf",
		Filename:  "GBA_20260528_ceb4a49_DB9.rbf",
		ShortName: "GBA_20260528_ceb4a49_DB9",
		MglName:   "_Console/GBA_20260528_ceb4a49_DB9",
	}
	const pattern = "_Console/GBA_<date>_<hash>_DB9"

	cache := &RBFCache{}
	cache.BuildFromRBFs(nil)
	_, ok := cache.GetByMglPath(pattern)
	require.False(t, ok)
	_, ok = cache.GetByMglPath(pattern)
	require.False(t, ok, "a remembered miss stays a miss")

	cache.BuildFromRBFs([]RBFInfo{older})
	got, ok := cache.GetByMglPath(pattern)
	require.True(t, ok, "a rebuild drops the remembered miss")
	assert.Equal(t, older.Path, got.Path)

	cache.BuildFromRBFs([]RBFInfo{older, newer})
	got, ok = cache.GetByMglPath(pattern)
	require.True(t, ok)
	assert.Equal(t, newer.Path, got.Path)
	got, ok = cache.GetByMglPath(pattern)
	require.True(t, ok)
	assert.Equal(t, newer.Path, got.Path, "the remembered answer is the current one")
}

// A remembered answer for one directory must not stand for another that the
// directory match tells apart, even where lower-casing would merge them.
func TestGetByMglPath_GlobMemoKeepsDirectoriesApart(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{{
		Path:      "/media/fat/_İ/GBA_20260527_aaaaaaa_DB9.rbf",
		Filename:  "GBA_20260527_aaaaaaa_DB9.rbf",
		ShortName: "GBA_20260527_aaaaaaa_DB9",
		MglName:   "_İ/GBA_20260527_aaaaaaa_DB9",
	}})

	_, ok := cache.GetByMglPath("_i/GBA_<date>_<hash>_DB9")
	require.False(t, ok, "_i is not _İ")
	got, ok := cache.GetByMglPath("_İ/GBA_<date>_<hash>_DB9")
	require.True(t, ok, "the miss for _i must not answer for _İ")
	assert.Equal(t, "/media/fat/_İ/GBA_20260527_aaaaaaa_DB9.rbf", got.Path)
}

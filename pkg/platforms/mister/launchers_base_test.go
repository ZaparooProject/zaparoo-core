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

package mister

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgls"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every launcher a custom launcher can be based on has to hand the replacement
// core to the launch, or it silently loads the stock one.
func TestLoadPathLaunchersLoadTheReplacementCore(t *testing.T) {
	const loadPath = "_Other/Custom_Core"

	oldCache := cores.GlobalRBFCache
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{{
		Filename: "N64.rbf", ShortName: "N64", MglName: "_Console/N64",
	}, {
		Path:      filepath.Join("media", "fat", "_Other", "Custom_Core.rbf"),
		Filename:  "Custom_Core.rbf",
		ShortName: "Custom_Core",
		MglName:   loadPath,
	}})
	cores.GlobalRBFCache = cache
	oldLaunch := launchGameFn
	var loaded []string
	launchGameFn = func(
		_ *config.Instance, _ cores.RootDirLister, core *cores.Core, _ string, _ []mgls.Setting,
	) error {
		loaded = append(loaded, core.LoadPath)
		return nil
	}
	t.Cleanup(func() {
		cores.GlobalRBFCache = oldCache
		launchGameFn = oldLaunch
	})

	launchers, _ := NewPlatform().buildBuiltInLaunchers()

	supported := map[string]bool{}
	for i := range launchers {
		l := &launchers[i]
		if l.LoadPathAvailability == nil {
			continue
		}
		supported[l.ID] = true
		loaded = nil
		_, err := l.Launch(&config.Instance{}, filepath.Join(t.TempDir(), "game.bin"),
			&platforms.LaunchOptions{LoadPath: loadPath})
		if assert.NoError(t, err, l.ID) {
			assert.Equal(t, []string{loadPath}, loaded, l.ID)
		}
	}

	for _, id := range []string{
		systemdefs.SystemNintendo64, "80MHzNintendo64", "94MHzNintendo64", "LLAPINintendo64",
		systemdefs.SystemNeoGeo, systemdefs.SystemAtari2600, systemdefs.SystemDOS, "RANES",
	} {
		assert.True(t, supported[id], id)
	}
	assert.False(t, supported[systemdefs.SystemArcade])

	require.NoError(t, loadPathAvailability(nil, loadPath))
	require.Error(t, loadPathAvailability(nil, "_Other/Missing"))
}

func TestDerivedLauncherRuntimeNamesItsOwnCore(t *testing.T) {
	oldCache := cores.GlobalRBFCache
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{
		{Filename: "N64.rbf", ShortName: "N64", MglName: "_Console/N64"},
		{Filename: "N64_94MHz_20260112.rbf", ShortName: "N64_94MHz", MglName: "_Other/N64_94MHz"},
	})
	cores.GlobalRBFCache = cache
	t.Cleanup(func() { cores.GlobalRBFCache = oldCache })

	runtime := NewPlatform().LauncherRuntime(&config.Instance{}, &platforms.Launcher{
		ID: "Turbo", BaseID: systemdefs.SystemNintendo64, SystemID: systemdefs.SystemNintendo64,
		LoadPath: "_Other/N64_94MHz",
	})

	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, "_Other/N64_94MHz", runtime.MisterCore.MGLPath)
}

// The tracker learns a replacement core against a system, which is not always
// the MiSTer core ID, and only for a launch that went through.
func TestLaunchGameExpectsTheLauncherSystem(t *testing.T) {
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{{Filename: "Odd.rbf", ShortName: "Odd", MglName: "_Other/Odd"}})
	oldCache, oldLaunch := cores.GlobalRBFCache, launchGameFn
	cores.GlobalRBFCache = cache
	var launchErr error
	launchGameFn = func(*config.Instance, cores.RootDirLister, *cores.Core, string, []mgls.Setting) error {
		return launchErr
	}
	t.Cleanup(func() { cores.GlobalRBFCache, launchGameFn = oldCache, oldLaunch })

	p := NewPlatform()
	core := &cores.Core{ID: "Z486"}
	opts := &platforms.LaunchOptions{LoadPath: "_Other/Odd", LoadPathSystemID: systemdefs.SystemDOS}

	require.NoError(t, launchGame(nil, p, core, "game.img", opts))
	systemID, ok := p.TakeExpectedCustomCore()
	require.True(t, ok)
	assert.Equal(t, systemdefs.SystemDOS, systemID)

	launchErr = assert.AnError
	require.Error(t, launchGame(nil, p, core, "game.img", opts))
	_, ok = p.TakeExpectedCustomCore()
	assert.False(t, ok, "a failed launch must leave nothing expected")

	// Only unrelated cores are indexed, none belonging to a system.
	require.Error(t, loadPathAvailability(nil, "_Other/Missing"))
}

func TestLaunchSystemLauncherExpectsItsReplacementCore(t *testing.T) {
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{{Filename: "Odd.rbf", ShortName: "Odd", MglName: "_Other/Odd"}})
	oldCache := cores.GlobalRBFCache
	cores.GlobalRBFCache = cache
	t.Cleanup(func() { cores.GlobalRBFCache = oldCache })

	p := NewPlatform()
	p.launchCoreAtRBF = func(cores.RBFInfo) error { return nil }
	launcher := &platforms.Launcher{
		ID: "Turbo", BaseID: systemdefs.SystemNintendo64, SystemID: systemdefs.SystemNintendo64,
		LoadPath: "_Other/Odd",
	}

	require.NoError(t, p.LaunchSystemLauncher(&config.Instance{}, systemdefs.SystemNintendo64, launcher))
	systemID, ok := p.TakeExpectedCustomCore()
	require.True(t, ok)
	assert.Equal(t, systemdefs.SystemNintendo64, systemID)
}

func TestExpectedCustomCoreIsTakenOnce(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	p.expectCustomCore(systemdefs.SystemNintendo64)
	systemID, ok := p.TakeExpectedCustomCore()
	assert.True(t, ok)
	assert.Equal(t, systemdefs.SystemNintendo64, systemID)
	_, ok = p.TakeExpectedCustomCore()
	assert.False(t, ok)

	p.expectCustomCore(systemdefs.SystemNintendo64)
	p.expectCustomCore("")
	_, ok = p.TakeExpectedCustomCore()
	assert.False(t, ok, "a launch without a replacement core must clear the expectation")
}

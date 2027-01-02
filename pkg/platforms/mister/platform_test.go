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
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettings_MiSTerResourcePolicies(t *testing.T) {
	t.Parallel()
	settings := (&Platform{}).Settings()
	assert.True(t, settings.DisableZapScriptInTUI)
	assert.True(t, settings.ResourceConstrained)
}

func TestResourceTopologyManager_TransitionsAndRestoresOnCancellation(t *testing.T) {
	leaseStates := make(chan bool, 2)
	leaseStates <- true
	leaseStates <- false
	coreCalls := make(chan bool, 3)
	irqCalls := make(chan bool, 3)
	ticks := make(chan time.Time, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		runResourceTopologyManager(ctx, ticks, resourceTopologyHooks{
			setCoreNice: func() error { return nil },
			leaseActive: func() (bool, error) {
				return <-leaseStates, nil
			},
			setCoreAffinity: func(active bool) error {
				coreCalls <- active
				return nil
			},
			setMMCAffinity: func(active bool) error {
				irqCalls <- active
				return nil
			},
		})
		close(done)
	}()

	require.True(t, <-coreCalls)
	require.True(t, <-irqCalls)
	ticks <- time.Now()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	cancel()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resource topology manager did not stop after cancellation")
	}
}

func TestResourceTopologyManager_RetriesFailedMMCAffinityUpdate(t *testing.T) {
	coreCalls := make(chan bool, 3)
	irqCalls := make(chan bool, 3)
	ticks := make(chan time.Time, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	irqAttempts := 0

	go func() {
		runResourceTopologyManager(ctx, ticks, resourceTopologyHooks{
			setCoreNice: func() error { return nil },
			leaseActive: func() (bool, error) { return true, nil },
			setCoreAffinity: func(active bool) error {
				coreCalls <- active
				return nil
			},
			setMMCAffinity: func(active bool) error {
				irqCalls <- active
				if active {
					irqAttempts++
					if irqAttempts == 1 {
						return errors.New("MMC affinity update failed")
					}
				}
				return nil
			},
		})
		close(done)
	}()

	require.True(t, <-coreCalls)
	require.True(t, <-irqCalls)
	ticks <- time.Now()
	// Core affinity already applied for this lease state is not reapplied.
	select {
	case active := <-irqCalls:
		require.True(t, active, "failed MMC update must be retried on next tick")
	case <-time.After(time.Second):
		t.Fatal("failed MMC affinity update was not retried")
	}
	cancel()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resource topology manager did not stop after cancellation")
	}
}

func TestResourceTopologyManager_PersistentMMCAffinityFailureWarnsOnce(t *testing.T) {
	oldLogger := log.Logger
	var logs bytes.Buffer
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = oldLogger })

	coreCalls := make(chan bool, 4)
	irqCalls := make(chan bool, 4)
	ticks := make(chan time.Time, 2)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		runResourceTopologyManager(ctx, ticks, resourceTopologyHooks{
			setCoreNice: func() error { return nil },
			leaseActive: func() (bool, error) { return true, nil },
			setCoreAffinity: func(active bool) error {
				coreCalls <- active
				return nil
			},
			setMMCAffinity: func(active bool) error {
				irqCalls <- active
				if active {
					return errors.New("MMC affinity update failed")
				}
				return nil
			},
		})
		close(done)
	}()

	for attempt := range 3 {
		if attempt == 0 {
			// Core affinity is applied once; only the MMC update is retried.
			require.True(t, <-coreCalls)
		}
		require.True(t, <-irqCalls)
		if attempt < 2 {
			ticks <- time.Now()
		}
	}
	cancel()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resource topology manager did not stop after cancellation")
	}
	assert.Empty(t, coreCalls, "core affinity was not reapplied on every tick")

	assert.Equal(t, 1, strings.Count(logs.String(), "failed to apply MiSTer MMC IRQ affinity"))
}

func TestResourceTopologyManager_RestoresIRQAfterCoreRestoreFailure(t *testing.T) {
	coreCalls := make(chan bool, 2)
	irqCalls := make(chan bool, 2)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		runResourceTopologyManager(ctx, make(chan time.Time), resourceTopologyHooks{
			setCoreNice: func() error { return nil },
			leaseActive: func() (bool, error) { return true, nil },
			setCoreAffinity: func(active bool) error {
				coreCalls <- active
				if !active {
					return errors.New("core affinity restore failed")
				}
				return nil
			},
			setMMCAffinity: func(active bool) error {
				irqCalls <- active
				return nil
			},
		})
		close(done)
	}()

	require.True(t, <-coreCalls)
	require.True(t, <-irqCalls)
	cancel()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resource topology manager did not stop after cancellation")
	}
}

func TestResourceTopologyManager_RetriesLeaseProbeAfterError(t *testing.T) {
	leaseCalls := make(chan int, 2)
	coreCalls := make(chan bool, 2)
	irqCalls := make(chan bool, 2)
	ticks := make(chan time.Time, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	attempt := 0

	go func() {
		runResourceTopologyManager(ctx, ticks, resourceTopologyHooks{
			setCoreNice: func() error { return nil },
			leaseActive: func() (bool, error) {
				attempt++
				leaseCalls <- attempt
				if attempt == 1 {
					return false, errors.New("lease probe failed")
				}
				return true, nil
			},
			setCoreAffinity: func(active bool) error {
				coreCalls <- active
				return nil
			},
			setMMCAffinity: func(active bool) error {
				irqCalls <- active
				return nil
			},
		})
		close(done)
	}()

	require.Equal(t, 1, <-leaseCalls)
	ticks <- time.Now()
	require.Equal(t, 2, <-leaseCalls)
	require.True(t, <-coreCalls)
	require.True(t, <-irqCalls)
	cancel()
	require.False(t, <-coreCalls)
	require.False(t, <-irqCalls)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resource topology manager did not stop after cancellation")
	}
}

func TestSetMMCAffinityAt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	interruptsFile := filepath.Join(root, "interrupts")
	affinityRoot := filepath.Join(root, "irq")
	affinityDir := filepath.Join(affinityRoot, "42")
	require.NoError(t, os.MkdirAll(affinityDir, 0o700))
	require.NoError(t, os.WriteFile(
		interruptsFile,
		[]byte(" 42: 1 2 3 4 dw-mci\n"),
		0o600,
	))
	affinityFile := filepath.Join(affinityDir, "smp_affinity_list")
	require.NoError(t, os.WriteFile(affinityFile, nil, 0o600))

	require.NoError(t, setMMCAffinityAt(interruptsFile, affinityRoot, true))
	contents, err := os.ReadFile(affinityFile) //nolint:gosec // Controlled test path.
	require.NoError(t, err)
	assert.Equal(t, "1", string(contents))

	require.NoError(t, setMMCAffinityAt(interruptsFile, affinityRoot, false))
	contents, err = os.ReadFile(affinityFile) //nolint:gosec // Controlled test path.
	require.NoError(t, err)
	assert.Equal(t, "0-1", string(contents))
}

func TestFindIRQ(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		interrupts string
		device     string
		wantIRQ    int
		wantFound  bool
	}{
		{name: "matching device", interrupts: " 42: 1 2 3 4 dw-mci\n", device: "dw-mci", wantIRQ: 42, wantFound: true},
		{name: "other device", interrupts: " 42: 1 2 3 4 xhci-hcd\n", device: "dw-mci"},
		{name: "invalid IRQ", interrupts: " bad: 1 2 3 4 dw-mci\n", device: "dw-mci"},
		{name: "missing separator", interrupts: "42 dw-mci\n", device: "dw-mci"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			irq, found := findIRQ(tt.interrupts, tt.device)
			assert.Equal(t, tt.wantIRQ, irq)
			assert.Equal(t, tt.wantFound, found)
		})
	}
}

func TestMiSTerResourceTopologyPaths(t *testing.T) {
	t.Parallel()
	root := string(filepath.Separator)
	assert.Equal(t, filepath.Join(root, "tmp", "zaparoo", "frontend.active.lock"), frontendResourceLeasePath)
	assert.Equal(t, filepath.Join(root, "proc", "interrupts"), interruptsPath)
	assert.Equal(t, filepath.Join(root, "proc", "self", "task"), coreTasksPath)
	assert.Equal(t, filepath.Join(root, "proc", "irq"), irqAffinityRoot)
}

// mockLauncherManager is a minimal mock for testing
type mockLauncherManager struct{}

// recordingLauncherRBFCache stays local because shared test helpers have no
// MiSTer RBF cache double with call-order recording and configurable refresh errors.
type recordingLauncherRBFCache struct {
	fs          afero.Fs
	forceErr    error
	persistPath string
	calls       []string
}

func (c *recordingLauncherRBFCache) SetFilesystem(fs afero.Fs) {
	c.calls = append(c.calls, "filesystem")
	c.fs = fs
}

func (c *recordingLauncherRBFCache) SetPersistPath(path string) {
	c.calls = append(c.calls, "persist")
	c.persistPath = path
}

func (c *recordingLauncherRBFCache) ForceRefresh() error {
	c.calls = append(c.calls, "refresh")
	return c.forceErr
}

func (*mockLauncherManager) GetContext() context.Context {
	return context.Background()
}

func (*mockLauncherManager) NewContext() context.Context {
	return context.Background()
}

func TestRefreshLauncherDependencies(t *testing.T) {
	t.Run("global cache fallback", func(t *testing.T) {
		// Keep this subtest sequential while replacing the package singleton.
		oldCache := cores.GlobalRBFCache
		cache := &cores.RBFCache{}
		cores.GlobalRBFCache = cache
		defer func() { cores.GlobalRBFCache = oldCache }()

		platform := &Platform{fs: afero.NewMemMapFs()}
		require.Nil(t, platform.launcherRBFCache)
		var refresher platforms.LauncherRefreshProvider = platform

		err := refresher.RefreshLauncherDependencies()
		require.ErrorIs(t, err, os.ErrNotExist)
		assert.True(t, cache.NeedsRescan())
	})

	refreshErr := errors.New("refresh failed")
	tests := []struct {
		forceErr error
		name     string
	}{
		{name: "success"},
		{name: "refresh error", forceErr: refreshErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			cache := &recordingLauncherRBFCache{forceErr: tt.forceErr}
			platform := &Platform{fs: fs, launcherRBFCache: cache}
			var refresher platforms.LauncherRefreshProvider = platform

			err := refresher.RefreshLauncherDependencies()
			if tt.forceErr != nil {
				require.ErrorIs(t, err, tt.forceErr)
			} else {
				require.NoError(t, err)
			}
			assert.Same(t, fs, cache.fs)
			assert.Equal(t,
				filepath.Join(helpers.DataDir(platform), config.CacheDir, cores.RBFCacheFileName),
				cache.persistPath,
			)
			assert.Equal(t, []string{"filesystem", "persist", "refresh"}, cache.calls)
		})
	}
}

// withRBFCache swaps cores.GlobalRBFCache for a fresh cache built from rbfs,
// restoring the original on cleanup. Subtests using it must not run in
// parallel with each other or with anything else touching the global.
func withRBFCache(t *testing.T, rbfs []cores.RBFInfo) *cores.RBFCache {
	t.Helper()
	oldCache := cores.GlobalRBFCache
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs(rbfs)
	cores.GlobalRBFCache = cache
	t.Cleanup(func() { cores.GlobalRBFCache = oldCache })
	return cache
}

func TestLauncherRuntime_BaseCoreResolved(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})

	p := &Platform{}
	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "SNES", SystemID: "SNES"})

	assert.Equal(t, models.LauncherBackendMisterCore, runtime.Backend)
	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, "SNES", runtime.MisterCore.Name)
	assert.Equal(t, "SNES_20260311.rbf", runtime.MisterCore.File)
	assert.Equal(t, "_Console/SNES", runtime.MisterCore.MGLPath)
}

func TestLauncherRuntime_AltCoreResolved(t *testing.T) {
	cache := withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Other/PSX2XCPU_20240101.rbf", Filename: "PSX2XCPU_20240101.rbf",
			ShortName: "PSX2XCPU", MglName: "_Other/PSX2XCPU",
		},
	})
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")

	p := &Platform{}
	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "2XPSX", SystemID: "PSX"})

	assert.Equal(t, models.LauncherBackendMisterCore, runtime.Backend)
	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, "PSX2XCPU", runtime.MisterCore.Name)
}

func TestLauncherRuntime_RetroAchievementsReportsActiveCoreName(t *testing.T) {
	cache := withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_RA_Cores/Cores/SNES.rbf", Filename: "SNES.rbf",
			ShortName: "SNES", MglName: "_RA_Cores/Cores/SNES",
		},
	})
	cache.RegisterAltCore("RASNES", "_RA_Cores/Cores/SNES")

	p := &Platform{}
	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "RASNES", SystemID: "SNES"})

	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, "RA_SNES", runtime.MisterCore.Name)
}

func TestLauncherRuntime_MissingCore(t *testing.T) {
	withRBFCache(t, nil)

	p := &Platform{}
	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "SNES", SystemID: "SNES"})

	assert.Equal(t, models.LauncherBackendMisterCore, runtime.Backend, "still a core-backed launcher")
	assert.Nil(t, runtime.MisterCore, "core not installed")
}

func TestLauncherRuntime_NonCoreLauncherIsZeroValue(t *testing.T) {
	withRBFCache(t, nil)

	p := &Platform{}
	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "Generic", SystemID: "Generic"})

	assert.Equal(t, models.LauncherRuntime{}, runtime)
}

func TestLauncherRuntime_LoadPathOverrideChangesReportedCore(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
		{
			Path: "/media/fat/_Unstable/SNES_20260101.rbf", Filename: "SNES_20260101.rbf",
			ShortName: "SNES", MglName: "_Unstable/SNES",
		},
	})

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_Unstable/SNES"
`))

	p := &Platform{}
	runtime := p.LauncherRuntime(cfg, &platforms.Launcher{ID: "SNES", SystemID: "SNES"})

	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, "_Unstable/SNES", runtime.MisterCore.MGLPath)
}

func TestSetCoreAvailability_ResolvedCoreIsAvailable(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})

	launchers := []platforms.Launcher{{ID: "SNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	assert.NoError(t, launchers[0].Availability(nil))
}

func TestSetCoreAvailability_MissingCoreIsUnavailableWithReason(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/NES_20260311.rbf", Filename: "NES_20260311.rbf",
			ShortName: "NES", MglName: "_Console/NES",
		},
	})

	launchers := []platforms.Launcher{{ID: "SNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	err := launchers[0].Availability(nil)
	require.Error(t, err)
	assert.Equal(t, "the MiSTer core SNES is not installed", err.Error())
}

// A load_path override that is not installed is the core reported, even when
// the system's registered core is installed.
func TestSetCoreAvailability_MissingLoadPathReportsTheOverride(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "SNES"
load_path = "_Console/SNES_Custom"
`))

	launchers := []platforms.Launcher{{ID: "SNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	err := launchers[0].Availability(cfg)
	require.Error(t, err)
	assert.Equal(t, "the MiSTer core SNES_Custom is not installed", err.Error())
}

// TestSetCoreAvailability_MissingAltCoreIsUnavailable covers the rule that
// makes an ordered launchers.preference work: a launcher for a core family the
// device does not have must report unavailable, even though launching it would
// silently fall back to the system's stock core.
func TestSetCoreAvailability_MissingAltCoreIsUnavailable(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})
	cores.GlobalRBFCache.RegisterAltCore("LLAPISNES", "_LLAPI/SNES_LLAPI")

	launchers := []platforms.Launcher{{ID: "LLAPISNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)

	err := launchers[0].Availability(nil)
	require.Error(t, err)
	assert.Equal(t, "the MiSTer core SNES_LLAPI is not installed", err.Error())
}

// TestSetCoreAvailability_InstalledAltCoreIsAvailable is the other half: once
// the family's core is on the card the launcher reports available.
func TestSetCoreAvailability_InstalledAltCoreIsAvailable(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
		{
			Path: "/media/fat/_LLAPI/SNES_LLAPI_20260311.rbf", Filename: "SNES_LLAPI_20260311.rbf",
			ShortName: "SNES_LLAPI", MglName: "_LLAPI/SNES_LLAPI",
		},
	})
	cores.GlobalRBFCache.RegisterAltCore("LLAPISNES", "_LLAPI/SNES_LLAPI")

	launchers := []platforms.Launcher{{ID: "LLAPISNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	assert.NoError(t, launchers[0].Availability(nil))
}

func TestSetCoreAvailability_NonCoreLauncherLeftAlone(t *testing.T) {
	withRBFCache(t, nil)

	launchers := []platforms.Launcher{{ID: "Generic", SystemID: "Generic"}}
	setCoreAvailability(launchers)
	assert.Nil(t, launchers[0].Availability)
}

func TestSetCoreAvailability_ExistingAvailabilityIsNotOverwritten(t *testing.T) {
	withRBFCache(t, nil)

	sentinel := errors.New("custom unavailable")
	launchers := []platforms.Launcher{{
		ID: "SNES", SystemID: "SNES",
		Availability: func(*config.Instance) error { return sentinel },
	}}
	setCoreAvailability(launchers)
	require.ErrorIs(t, launchers[0].Availability(nil), sentinel)
}

func TestSetCoreAvailability_EmptyCacheFailsOpen(t *testing.T) {
	// An empty RBF cache means the scan hasn't populated yet, not that no
	// cores are installed — every core-backed launcher must report
	// available so a boot-time race doesn't collapse the systems list.
	withRBFCache(t, nil)

	launchers := []platforms.Launcher{{ID: "SNES", SystemID: "SNES"}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	assert.NoError(t, launchers[0].Availability(nil))
}

var (
	gameAndWatchRBFInfo = cores.RBFInfo{
		Path: "/media/fat/_Console/GameAndWatch_20230630.rbf", Filename: "GameAndWatch_20230630.rbf",
		ShortName: "GameAndWatch", MglName: "_Console/GameAndWatch",
	}
	nesRBFInfo = cores.RBFInfo{
		Path: "/media/fat/_Console/NES_20260311.rbf", Filename: "NES_20260311.rbf",
		ShortName: "NES", MglName: "_Console/NES",
	}
	gnwRBFInfo = cores.RBFInfo{
		Path: "/media/fat/_Console/GnW_20251208.rbf", Filename: "GnW_20251208.rbf",
		ShortName: "GnW", MglName: "_Console/GnW",
	}
)

func gameAndWatchAvailability(t *testing.T) error {
	t.Helper()
	launchAggGnw(NewPlatform())
	launchers := []platforms.Launcher{{ID: gameAndWatchLauncherID, SystemID: systemdefs.SystemGameNWatch}}
	setCoreAvailability(launchers)
	require.NotNil(t, launchers[0].Availability)
	return launchers[0].Availability(nil) //nolint:wrapcheck // the test asserts on the raw reason
}

// TestGameAndWatchAvailability_OwnCoreInstalled is the regression for .gnw
// launches refused with "core not installed: _Console/GnW" on devices that
// have agg23's core: the launcher must check the core it actually loads.
func TestGameAndWatchAvailability_OwnCoreInstalled(t *testing.T) {
	// A stock core keeps the cache from looking unpopulated, which would
	// fail open and pass without the fix.
	withRBFCache(t, []cores.RBFInfo{nesRBFInfo, gameAndWatchRBFInfo})
	assert.NoError(t, gameAndWatchAvailability(t))
}

func TestGameAndWatchAvailability_OnlyStockCoreInstalled(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{gnwRBFInfo})
	err := gameAndWatchAvailability(t)
	var repair *platforms.LaunchRepairError
	require.ErrorAs(t, err, &repair)
	assert.Equal(t, platforms.LaunchRepairLauncherComponentMissing, repair.Reason())
	assert.Equal(t, "GameAndWatch", repair.Params()[platforms.LaunchRepairParamPlugin])
	assert.Equal(t, "the MiSTer core GameAndWatch is not installed", repair.Error())
}

func TestGameAndWatchCore_ResolvesOwnRBF(t *testing.T) {
	cache := withRBFCache(t, []cores.RBFInfo{gnwRBFInfo, gameAndWatchRBFInfo})
	launchAggGnw(NewPlatform())

	core, err := gameAndWatchCore()
	require.NoError(t, err)
	rbfInfo, err := cache.Resolve(nil, core)
	require.NoError(t, err)
	assert.Equal(t, gameAndWatchRBFInfo.Path, rbfInfo.Path)
}

// agg23's core declares its cartridge as the unnumbered "FS0,gnw" entry. Main
// drops an MGL whose index matches no entry, so the slot must be f/0.
func TestGameAndWatchCore_SlotMatchesCoreMenu(t *testing.T) {
	t.Parallel()

	core, err := gameAndWatchCore()
	require.NoError(t, err)
	params, err := cores.PathToMGLDef(core, "Octopus.gnw")
	require.NoError(t, err)
	assert.Equal(t, "f", params.Method)
	assert.Equal(t, 0, params.Index)
}

// agg23's core only has a .gnw slot, so other media is refused while the MGL
// is built, before anything is written to the SD card or command interface.
func TestLaunchAggGnw_RefusesNonGnwMedia(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{nesRBFInfo, gameAndWatchRBFInfo})
	launch := launchAggGnw(NewPlatform())

	rom := filepath.Join(string(filepath.Separator), "media", "fat", "games", "Game and Watch", "Octopus.nes")
	proc, err := launch(nil, rom, nil)
	require.Error(t, err)
	assert.Nil(t, proc)
	assert.Contains(t, err.Error(), "failed to launch game")
	assert.Contains(t, err.Error(), "failed to get MGL definition")
}

// TestLaunchSystemLauncher_ResolvesCoreThenAttemptsLoad verifies resolution
// picks the expected RBF and hands it to the launch step, which is the fake
// injected here rather than the real off-device hardware write.
func TestLaunchSystemLauncher_ResolvesCoreThenAttemptsLoad(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})
	launchErr := errors.New("no /dev/MiSTer_cmd")
	var captured cores.RBFInfo
	p := &Platform{launchCoreAtRBF: func(rbfInfo cores.RBFInfo) error {
		captured = rbfInfo
		return launchErr
	}}
	err := p.LaunchSystemLauncher(nil, "SNES", &platforms.Launcher{ID: "SNES", SystemID: "SNES"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to launch core")
	require.ErrorIs(t, err, launchErr)
	assert.Equal(t, "/media/fat/_Console/SNES_20260311.rbf", captured.Path)
}

func TestLaunchSystemLauncher_AltCoreResolvesThenAttemptsLoad(t *testing.T) {
	cache := withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Other/PSX2XCPU_20240101.rbf", Filename: "PSX2XCPU_20240101.rbf",
			ShortName: "PSX2XCPU", MglName: "_Other/PSX2XCPU",
		},
	})
	cache.RegisterAltCore("2XPSX", "_Other/PSX2XCPU")
	launchErr := errors.New("no /dev/MiSTer_cmd")
	var captured cores.RBFInfo
	p := &Platform{launchCoreAtRBF: func(rbfInfo cores.RBFInfo) error {
		captured = rbfInfo
		return launchErr
	}}
	err := p.LaunchSystemLauncher(nil, "PSX", &platforms.Launcher{ID: "2XPSX", SystemID: "PSX"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to launch core")
	require.ErrorIs(t, err, launchErr)
	assert.Equal(t, "/media/fat/_Other/PSX2XCPU_20240101.rbf", captured.Path)
}

func TestLaunchSystemLauncher_MissingCore(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/NES_20260311.rbf", Filename: "NES_20260311.rbf",
			ShortName: "NES", MglName: "_Console/NES",
		},
	})

	p := &Platform{}
	err := p.LaunchSystemLauncher(nil, "SNES", &platforms.Launcher{ID: "SNES", SystemID: "SNES"})
	var repair *platforms.LaunchRepairError
	require.ErrorAs(t, err, &repair)
	assert.Equal(t, platforms.LaunchRepairLauncherComponentMissing, repair.Reason())
	assert.Equal(t, "the MiSTer core SNES is not installed", repair.Error())
	assert.Equal(t, map[string]string{
		platforms.LaunchRepairParamLauncher: "MiSTer",
		platforms.LaunchRepairParamPlugin:   "SNES",
	}, repair.Params())
}

func TestErrMissingCoreKeepsUnsafeNamesOutOfTheMessage(t *testing.T) {
	t.Parallel()
	generic := "the MiSTer core for this system is not installed"
	for _, name := range []string{"", "/media/fat/_Console/SNES", "_Console/..", "a b", "a\nb"} {
		err := errMissingCore(name)
		assert.Equal(t, generic, err.Error(), name)
	}
	assert.Equal(t, "the MiSTer core jtcps1 is not installed", errMissingCore("jtcps1").Error())
}

// A registered pattern's date and hash placeholders are dropped, so the name
// reaches both the message and the plugin parameter.
func TestErrMissingCoreDropsPatternPlaceholders(t *testing.T) {
	t.Parallel()
	for path, name := range map[string]string{
		"_Console/AdventureVision_<date>_<hash>_DB9": "AdventureVision_DB9",
		"_Unstable/SNES_unstable_<date>_<hash>":      "SNES_unstable",
	} {
		var repair *platforms.LaunchRepairError
		require.ErrorAs(t, errMissingCore(path), &repair)
		assert.Equal(t, "the MiSTer core "+name+" is not installed", repair.Error())
		assert.Equal(t, name, repair.Params()[platforms.LaunchRepairParamPlugin])
	}
}

func TestLaunchSystemLauncher_NonCoreLauncher(t *testing.T) {
	withRBFCache(t, nil)

	p := &Platform{}
	err := p.LaunchSystemLauncher(nil, "Generic", &platforms.Launcher{ID: "Generic", SystemID: "Generic"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no selectable core")
}

func TestConfigureTLSRootFallback_ConfiguresDefaultsAndCustomTransports(t *testing.T) {
	restoreTLSRootFallbackHooks(t)

	expectedPaths := []string{
		misterconfig.UpdateAllDownloaderCACert,
		misterconfig.SystemCACert,
	}
	var receivedPaths []string
	zapLinkConfigured := false
	installerConfigured := false
	configureTLSDefaults = func(paths []string) (string, error) {
		receivedPaths = append([]string(nil), paths...)
		return misterconfig.UpdateAllDownloaderCACert, nil
	}
	configureZapLinkHTTPTransport = func() { zapLinkConfigured = true }
	configureInstallerHTTPTransport = func() { installerConfigured = true }

	configureTLSRootFallback()

	assert.Equal(t, expectedPaths, receivedPaths)
	assert.True(t, zapLinkConfigured)
	assert.True(t, installerConfigured)
}

func TestConfigureTLSRootFallback_SkipsCustomTransportsOnDefaultError(t *testing.T) {
	restoreTLSRootFallbackHooks(t)

	zapLinkConfigured := false
	installerConfigured := false
	configureTLSDefaults = func(_ []string) (string, error) {
		return "", errors.New("load roots")
	}
	configureZapLinkHTTPTransport = func() { zapLinkConfigured = true }
	configureInstallerHTTPTransport = func() { installerConfigured = true }

	configureTLSRootFallback()

	assert.False(t, zapLinkConfigured)
	assert.False(t, installerConfigured)
}

func restoreTLSRootFallbackHooks(t *testing.T) {
	t.Helper()

	oldConfigureTLSDefaults := configureTLSDefaults
	oldConfigureZapLinkHTTPTransport := configureZapLinkHTTPTransport
	oldConfigureInstallerHTTPTransport := configureInstallerHTTPTransport
	t.Cleanup(func() {
		configureTLSDefaults = oldConfigureTLSDefaults
		configureZapLinkHTTPTransport = oldConfigureZapLinkHTTPTransport
		configureInstallerHTTPTransport = oldConfigureInstallerHTTPTransport
	})
}

func TestIsWidgetScript(t *testing.T) {
	t.Parallel()

	assert.False(t, isWidgetScript("/media/fat/Scripts/test.sh", ""))
	assert.False(t, isWidgetScript("/media/fat/Scripts/zaparoo.sh", "-show-text"))
	assert.True(t, isWidgetScript("/media/fat/Scripts/zaparoo.sh", "'-show-text'"))
}

func TestScriptRunMode(t *testing.T) {
	t.Parallel()

	runScript, widget := scriptRunMode("/media/fat/Scripts/test.sh", "")
	assert.Equal(t, misterScriptRunFlag, runScript)
	assert.False(t, widget)

	runScript, widget = scriptRunMode("/media/fat/Scripts/zaparoo.sh", "'-show-text'")
	assert.Equal(t, misterWidgetRunFlag, runScript)
	assert.True(t, widget)
}

func TestRunScript_HiddenSetsMiSTerEnvironment(t *testing.T) {
	t.Parallel()

	if scriptIsActive(context.Background()) {
		t.Skip("MiSTer script already active")
	}

	tmpDir := t.TempDir()
	flagPath := filepath.Join(tmpDir, "run_flag")
	originPath := filepath.Join(tmpDir, "origin")
	argPath := filepath.Join(tmpDir, "arg")
	scriptPath := filepath.Join(tmpDir, "script.sh")
	script := "#!/bin/sh\n" +
		"printf '%s' \"$ZAPAROO_RUN_SCRIPT\" > run_flag\n" +
		"printf '%s' \"$LAUNCH_ORIGIN_ID\" > origin\n" +
		"printf '%s' \"$1\" > arg\n"
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o700)) //nolint:gosec // test script must be executable

	err := runScriptContext(context.Background(), nil, scriptPath, "hello", true, "zaparoo_frontend")
	require.NoError(t, err)

	flag, err := os.ReadFile(flagPath) //nolint:gosec // test reads from its temp dir
	require.NoError(t, err)
	assert.Equal(t, misterScriptRunFlag, string(flag))

	origin, err := os.ReadFile(originPath) //nolint:gosec // test reads from its temp dir
	require.NoError(t, err)
	assert.Equal(t, "zaparoo_frontend", string(origin))

	arg, err := os.ReadFile(argPath) //nolint:gosec // test reads from its temp dir
	require.NoError(t, err)
	assert.Equal(t, "hello", string(arg))
}

func TestRunScript_HiddenSplitsQuotedArgs(t *testing.T) {
	t.Parallel()

	if scriptIsActive(context.Background()) {
		t.Skip("MiSTer script already active")
	}

	tests := []struct {
		name string
		args string
		want []string
	}{
		{name: "none", args: "", want: []string{}},
		{
			name: "quoted words",
			args: `'hello world' 'it'\''s' '$HOME' '"x"'`,
			want: []string{"hello world", "it's", "$HOME", `"x"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			scriptPath := filepath.Join(tmpDir, "script.sh")
			script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > args\n"
			//nolint:gosec // test script must be executable
			require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o700))

			require.NoError(t, runScriptContext(context.Background(), nil, scriptPath, tt.args, true, ""))

			out, err := os.ReadFile(filepath.Join(tmpDir, "args")) //nolint:gosec // test reads from its temp dir
			require.NoError(t, err)
			got := strings.Split(string(out), "\n")
			assert.Equal(t, tt.want, got[:len(got)-1])
		})
	}
}

func TestLaunchSystem_MenuUsesLaunchMenu(t *testing.T) {
	t.Parallel()

	p := &Platform{}
	err := p.LaunchSystem(&config.Instance{}, "Menu")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to launch menu")
}

func TestStopActiveLauncher_CustomKill(t *testing.T) {
	t.Parallel()

	tests := []struct {
		customKillErr     error
		customKillFunc    func(*config.Instance) error
		name              string
		customKillCalled  bool
		hasTrackedProcess bool
		expectSignalKill  bool
	}{
		{
			name: "custom Kill function is called when defined",
			customKillFunc: func(_ *config.Instance) error {
				return nil
			},
			customKillCalled:  true,
			hasTrackedProcess: true,
			expectSignalKill:  false,
		},
		{
			name: "custom Kill function error is logged but not fatal",
			customKillFunc: func(_ *config.Instance) error {
				return assert.AnError
			},
			customKillCalled:  true,
			customKillErr:     assert.AnError,
			hasTrackedProcess: true,
			expectSignalKill:  false,
		},
		{
			name:              "signal-based kill used when no custom Kill defined",
			customKillFunc:    nil,
			customKillCalled:  false,
			hasTrackedProcess: true,
			expectSignalKill:  true,
		},
		{
			name:              "no kill attempted when no tracked process",
			customKillFunc:    nil,
			customKillCalled:  false,
			hasTrackedProcess: false,
			expectSignalKill:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Create platform instance
			p := NewPlatform()
			p.setActiveMedia = func(_ *models.ActiveMedia) {}

			// Track if custom Kill was called
			killCalled := false
			var launcher platforms.Launcher
			if tt.customKillFunc != nil {
				launcher.Kill = func(cfg *config.Instance) error {
					killCalled = true
					err := tt.customKillFunc(cfg)
					if err == nil {
						p.processMu.Lock()
						proc := p.trackedProcess
						p.processMu.Unlock()
						if proc != nil {
							_ = proc.Signal(syscall.SIGTERM)
						}
					}
					return err
				}
			}
			p.setLastLauncher(&launcher)

			// Set up tracked process if needed
			if tt.hasTrackedProcess {
				// Create a dummy process (sleep) that we can kill
				ctx := context.Background()
				cmd := exec.CommandContext(ctx, "sleep", "10")
				err := cmd.Start()
				require.NoError(t, err)
				defer func() {
					// Clean up process if still running
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
				}()
				p.SetTrackedProcess(cmd.Process)
			}

			// Call StopActiveLauncher
			err := p.StopActiveLauncher(platforms.StopForPreemption)

			// Verify no error from StopActiveLauncher itself
			require.NoError(t, err)

			// Verify custom Kill was called if expected
			assert.Equal(t, tt.customKillCalled, killCalled, "custom Kill called mismatch")
		})
	}
}

func TestStopActiveLauncher_DoesNotReuseStaleKillForScript(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	killCalls := 0
	launcher := platforms.Launcher{Kill: func(*config.Instance) error {
		killCalls++
		p.processMu.Lock()
		proc := p.trackedProcess
		p.processMu.Unlock()
		return proc.Signal(syscall.SIGTERM)
	}}
	p.setLastLauncher(&launcher)

	first := exec.CommandContext(context.Background(), "sleep", "10")
	require.NoError(t, first.Start())
	p.SetTrackedProcess(first.Process)
	require.NoError(t, p.StopActiveLauncher(platforms.StopForMenu))
	assert.Equal(t, 1, killCalls)

	second := exec.CommandContext(context.Background(), "sleep", "10")
	require.NoError(t, second.Start())
	p.SetTrackedProcess(second.Process)
	require.NoError(t, p.StopActiveLauncher(platforms.StopForMenu))
	assert.Equal(t, 1, killCalls, "script stop reused stale launcher Kill hook")
}

func TestStopActiveLauncher_ReportsMenuFailureWhenNothingTracked(t *testing.T) {
	t.Parallel()

	// With no tracked process the stop is a load_core menu.rbf write to
	// /dev/MiSTer_cmd, which does not exist on a test host. The core is still
	// running, so the failure must reach the caller instead of reading as a stop.
	if _, err := os.Stat(misterconfig.CmdInterface); err == nil {
		t.Skip("MiSTer command interface present; cannot force a menu launch failure")
	}

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	err := p.StopActiveLauncher(platforms.StopForMenu)
	require.ErrorIs(t, err, platforms.ErrStopFailed)
}

func TestScummVMLauncher_HasCustomKill(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	launcher := createScummVMLauncher(p)

	// Verify ScummVM launcher has a custom Kill function
	// This is important because ScummVM requires keyboard-based exit (Ctrl+q)
	// instead of signal-based termination to avoid VT lock issues on MiSTer
	assert.NotNil(t, launcher.Kill, "ScummVM launcher should have custom Kill function")

	// Note: We can't actually test keyboard input without initializing the
	// keyboard device, which requires uinput access. The function signature
	// and presence is what matters for the platform to use it correctly.
}

func TestStopActiveLauncher_WaitsForCleanup(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	p.launcherManager = &mockLauncherManager{}
	p.setActiveMedia = func(_ *models.ActiveMedia) {} // Required by StopActiveLauncher

	// Simulate a tracked process with cleanup channel
	done := make(chan struct{})
	p.processMu.Lock()
	p.trackedProcess = &os.Process{Pid: 99999} // Fake PID
	p.processDone = done
	p.processMu.Unlock()

	// Track when StopActiveLauncher returns
	stopReturned := make(chan struct{})

	// Call StopActiveLauncher in goroutine
	go func() {
		_ = p.StopActiveLauncher(platforms.StopForPreemption)
		close(stopReturned)
	}()

	// Give it a moment to start waiting
	time.Sleep(50 * time.Millisecond)

	// Verify StopActiveLauncher hasn't returned yet (should be blocked on channel)
	select {
	case <-stopReturned:
		t.Fatal("StopActiveLauncher returned before cleanup completed")
	default:
		// Good - still waiting
	}

	// Now signal cleanup completion
	close(done)

	// StopActiveLauncher should now return
	select {
	case <-stopReturned:
		// Good - returned after cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("StopActiveLauncher did not return after cleanup completed")
	}
}

func TestReturnToMenu_StopsTrackedConsoleProcess(t *testing.T) {
	t.Parallel()

	cmd := exec.CommandContext(context.Background(), "sleep", "10")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	restoreDone := make(chan struct{})
	proc, err := runTrackedProcess(p, cmd, func() { close(restoreDone) }, "return-to-menu-test", trackedExit{})
	require.NoError(t, err)

	require.NoError(t, p.ReturnToMenu())
	select {
	case <-restoreDone:
	case <-time.After(time.Second):
		t.Fatal("console cleanup did not complete before ReturnToMenu returned")
	}
	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(proc.Pid, 0), syscall.ESRCH)
	}, time.Second, 10*time.Millisecond, "tracked console process survived ReturnToMenu")
}

// A tracked launcher that loads its own core, such as Moonlight, can be
// stopped for the menu before that core is up. Main drops the menu request
// then, so the stop must be kept for the core to be stopped once it loads.
func TestStopActiveLauncher_MenuStopKeptForLoadingCore(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		intent platforms.StopIntent
		want   bool
	}{
		{name: "menu", intent: platforms.StopForMenu, want: true},
		{name: "preemption", intent: platforms.StopForPreemption, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(context.Background(), "sleep", "10")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

			p := NewPlatform()
			p.launcherManager = &mockLauncherManager{}
			p.setActiveMedia = func(_ *models.ActiveMedia) {}
			_, err := runTrackedProcess(p, cmd, func() {}, "core-load-stop-test", trackedExit{})
			require.NoError(t, err)
			p.coreLoads.launched(time.Now())

			require.NoError(t, p.StopActiveLauncher(tc.intent))
			assert.Equal(t, tc.want, p.coreLoads.coreChanged("H264", time.Now()))
		})
	}
}

func processExited(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}

	const procRoot = "/proc"
	stat, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat")) //nolint:gosec // Test-owned PID.
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	stateAt := strings.LastIndex(string(stat), ") ")
	return stateAt >= 0 && len(stat) > stateAt+2 && stat[stateAt+2] == 'Z'
}

func TestStopActiveLauncher_KillsProcessGroupBeforeCleanup(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	cmd := exec.CommandContext( //nolint:gosec // Fixed test shell; only temp path is variable.
		context.Background(),
		"sh",
		"-c",
		`trap 'exit 0' TERM; sh -c 'trap "" TERM; while :; do sleep 1; done' & echo $! > "$1"; wait`,
		"sh",
		pidPath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	restoreDone := make(chan struct{})
	_, err := runTrackedProcess(p, cmd, func() { close(restoreDone) }, "group-test", trackedExit{})
	require.NoError(t, err)

	var childPID int
	require.Eventually(t, func() bool {
		contents, readErr := os.ReadFile(pidPath) //nolint:gosec // Test-owned temporary file.
		if readErr != nil {
			return false
		}
		childPID, readErr = strconv.Atoi(strings.TrimSpace(string(contents)))
		return readErr == nil
	}, time.Second, 10*time.Millisecond)

	require.NoError(t, p.StopActiveLauncher(platforms.StopForMenu))
	select {
	case <-restoreDone:
	case <-time.After(time.Second):
		t.Fatal("console cleanup did not complete before stop returned")
	}

	// A killed orphan may remain as a zombie until this environment's PID 1
	// reaps it. Zombies cannot execute; requiring ESRCH alone makes cleanup
	// correctness depend on the host's reaper.
	require.Eventually(t, func() bool {
		return processExited(childPID)
	}, time.Second, 10*time.Millisecond, "descendant process survived console cleanup")
}

func TestArcadeCardLaunchCache(t *testing.T) {
	t.Parallel()

	t.Run("SetArcadeCardLaunch stores setname and timestamp", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		p.SetArcadeCardLaunch("sf2")

		// Verify setname was stored (indirectly via CheckAndClearArcadeCardLaunch)
		result := p.CheckAndClearArcadeCardLaunch("sf2")
		assert.True(t, result, "should match freshly cached setname")
	})

	t.Run("CheckAndClearArcadeCardLaunch returns false for empty cache", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		result := p.CheckAndClearArcadeCardLaunch("pacman")

		assert.False(t, result, "should return false for empty cache")
	})

	t.Run("CheckAndClearArcadeCardLaunch returns false for mismatched setname", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		p.SetArcadeCardLaunch("sf2")

		result := p.CheckAndClearArcadeCardLaunch("pacman")
		assert.False(t, result, "should return false for mismatched setname")

		// Original setname should still be in cache
		result2 := p.CheckAndClearArcadeCardLaunch("sf2")
		assert.True(t, result2, "original setname should still be cached")
	})

	t.Run("CheckAndClearArcadeCardLaunch clears cache on match", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		p.SetArcadeCardLaunch("dkong")

		// First check should match and clear
		result1 := p.CheckAndClearArcadeCardLaunch("dkong")
		assert.True(t, result1, "first check should match")

		// Second check should return false (cache cleared)
		result2 := p.CheckAndClearArcadeCardLaunch("dkong")
		assert.False(t, result2, "second check should return false (cache cleared)")
	})

	t.Run("CheckAndClearArcadeCardLaunch handles case sensitivity", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		p.SetArcadeCardLaunch("StreetFighter2")

		// Should match exactly
		result := p.CheckAndClearArcadeCardLaunch("StreetFighter2")
		assert.True(t, result, "should match exact case")
	})

	t.Run("CheckAndClearArcadeCardLaunch returns false and clears stale cache", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()
		p.SetArcadeCardLaunch("mk2")

		// Manually set timestamp to 16 seconds ago (past the 15 second window)
		p.arcadeCardLaunch.mu.Lock()
		p.arcadeCardLaunch.timestamp = p.arcadeCardLaunch.timestamp.Add(-16e9) // -16 seconds in nanoseconds
		p.arcadeCardLaunch.mu.Unlock()

		result := p.CheckAndClearArcadeCardLaunch("mk2")
		assert.False(t, result, "should return false for stale cache (>15s)")

		// Cache should be cleared
		p.arcadeCardLaunch.mu.RLock()
		cached := p.arcadeCardLaunch.setname
		p.arcadeCardLaunch.mu.RUnlock()
		assert.Empty(t, cached, "cache should be cleared after stale check")
	})

	t.Run("concurrent SetArcadeCardLaunch and CheckAndClearArcadeCardLaunch", func(t *testing.T) {
		t.Parallel()

		p := NewPlatform()

		// Launch concurrent goroutines
		const goroutines = 10
		done := make(chan bool, goroutines)

		for i := range goroutines {
			go func(index int) {
				if index%2 == 0 {
					p.SetArcadeCardLaunch("concurrent")
				} else {
					_ = p.CheckAndClearArcadeCardLaunch("concurrent")
				}
				done <- true
			}(i)
		}

		// Wait for all goroutines to complete
		for range goroutines {
			<-done
		}

		// Test should complete without race conditions
		// (run with go test -race to verify)
	})
}

// TestGamepadPress_DisabledReturnsError tests that GamepadPress returns an error
// when the virtual gamepad is disabled (gpd.Device is nil).
func TestGamepadPress_DisabledReturnsError(t *testing.T) {
	t.Parallel()

	// Create platform with zero-value gamepad (Device will be nil)
	platform := NewPlatform()

	// Attempt to press a button
	err := platform.GamepadPress("a")

	// Should return error indicating gamepad is disabled
	require.Error(t, err)
	assert.Contains(t, err.Error(), "virtual gamepad is disabled")
}

// TestGamepadPress_ValidButtonsWhenDisabled tests various button names return the same disabled error
func TestGamepadPress_ValidButtonsWhenDisabled(t *testing.T) {
	t.Parallel()

	platform := NewPlatform()

	buttons := []string{"a", "b", "x", "y", "start", "select", "up", "down", "left", "right"}
	for _, button := range buttons {
		t.Run(button, func(t *testing.T) {
			t.Parallel()
			err := platform.GamepadPress(button)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "virtual gamepad is disabled")
		})
	}
}

func TestMinimumUIDisplay(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	assert.Equal(t, 5*time.Second, p.MinimumUIDisplay(models.UIEventKindNotice))
	assert.Zero(t, p.MinimumUIDisplay(models.UIEventKindLoader))
}

func TestPresentUIRejectsUnsupportedKind(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	closeFn, err := p.PresentUI(t.Context(), &models.UIEvent{Kind: "future"})
	require.ErrorIs(t, err, platforms.ErrNotSupported)
	assert.Nil(t, closeFn)
}

func TestPresentUIPreviousEventDelayRespectsCancellation(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	p.lastUIHidden = time.Now()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	start := time.Now()
	closeFn, err := p.PresentUI(ctx, &models.UIEvent{Kind: models.UIEventKindNotice})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, closeFn)
	assert.Less(t, time.Since(start), time.Second)
}

// TestPresentUI_NoDeadlockWithActiveMedia guards against holding platformMu
// while renderer startup calls StopActiveLauncher, which also needs platformMu.
func TestPresentUI_NoDeadlockWithActiveMedia(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	p.launcherManager = &mockLauncherManager{}
	p.setActiveMedia = func(_ *models.ActiveMedia) {}

	// Set activeMedia function to return active media state
	// This triggers the StopActiveLauncher path in runScript
	p.activeMedia = func() *models.ActiveMedia {
		return &models.ActiveMedia{
			SystemID: "TestSystem",
			Path:     "/test/game.rom",
		}
	}

	// Run PresentUI in a goroutine with timeout detection.
	done := make(chan struct{})
	go func() {
		// This will fail (no actual script/console), but should NOT deadlock.
		_, _ = p.PresentUI(t.Context(), &models.UIEvent{
			Kind:    models.UIEventKindLoader,
			Message: "Test loader",
		})
		close(done)
	}()

	// If deadlock occurs, this will timeout
	select {
	case <-done:
		// Success - no deadlock
	case <-time.After(5 * time.Second):
		t.Fatal("PresentUI deadlocked while stopping active launcher")
	}
}

func withStopCoreName(t *testing.T, core string) {
	t.Helper()
	orig := stopCoreName
	stopCoreName = func() string { return core }
	t.Cleanup(func() { stopCoreName = orig })
}

// Hardware, 2026-11-14: **playlist.stop scanned on the menu reloaded it, and
// Main dropped the launch of the playlist scanned next.
func TestStopActiveLauncher_LeavesAnIdleMenuAlone(t *testing.T) {
	if _, err := os.Stat(misterconfig.CmdInterface); err == nil {
		t.Skip("MiSTer command interface present; a menu write would succeed")
	}
	withStopCoreName(t, misterconfig.MenuCore)

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	// A menu write fails on a test host, so success means none was made.
	require.NoError(t, p.StopActiveLauncher(platforms.StopForMenu))
}

func TestStopActiveLauncher_StillStopsACoreThatIsLoading(t *testing.T) {
	if _, err := os.Stat(misterconfig.CmdInterface); err == nil {
		t.Skip("MiSTer command interface present; cannot force a menu launch failure")
	}
	// Main still reports the menu while it loads a launched core.
	withStopCoreName(t, misterconfig.MenuCore)

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	p.coreLoads.launched(time.Now())
	err := p.StopActiveLauncher(platforms.StopForMenu)
	require.ErrorIs(t, err, platforms.ErrStopFailed, "the stop must reach the core on its way")
}

func TestStopActiveLauncher_ReloadsForAConsoleReset(t *testing.T) {
	if _, err := os.Stat(misterconfig.CmdInterface); err == nil {
		t.Skip("MiSTer command interface present; cannot force a menu launch failure")
	}
	withStopCoreName(t, misterconfig.MenuCore)

	p := NewPlatform()
	p.setActiveMedia = func(_ *models.ActiveMedia) {}
	require.ErrorIs(t, p.StopActiveLauncher(platforms.StopForConsoleReset), platforms.ErrStopFailed)
}

// A system launch loads its core with no game, and Main still reports the
// menu until the core is up: a stop in that window must not be skipped.
func TestStopActiveLauncher_StillStopsALoadingSystemCore(t *testing.T) {
	if _, err := os.Stat(misterconfig.CmdInterface); err == nil {
		t.Skip("MiSTer command interface present; cannot force a menu launch failure")
	}
	withStopCoreName(t, misterconfig.MenuCore)
	withRBFCache(t, []cores.RBFInfo{{
		Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
		ShortName: "SNES", MglName: "_Console/SNES",
	}})

	launches := map[string]func(p *Platform) error{
		"system": func(p *Platform) error {
			return p.LaunchSystem(&config.Instance{}, systemdefs.SystemSNES)
		},
		"system launcher": func(p *Platform) error {
			return p.LaunchSystemLauncher(nil, "SNES", &platforms.Launcher{ID: "SNES", SystemID: "SNES"})
		},
	}
	for name, launch := range launches {
		t.Run(name, func(t *testing.T) {
			p := NewPlatform()
			p.setActiveMedia = func(_ *models.ActiveMedia) {}
			p.launchSystemCore = func(*config.Instance, platforms.Platform, *cores.Core) error { return nil }
			p.launchCoreAtRBF = func(cores.RBFInfo) error { return nil }
			require.NoError(t, launch(p))
			err := p.StopActiveLauncher(platforms.StopForMenu)
			require.ErrorIs(t, err, platforms.ErrStopFailed, "the stop must reach the core on its way")
		})
	}
}

// useTestPlayerInput gives p a Main command interface on a memory filesystem,
// so StartPre releasing player input never writes to a live Main on the test
// host.
func useTestPlayerInput(t *testing.T, p *Platform) {
	t.Helper()
	input, _ := newTestPlayerInput(t, inputCapabilities(testMainPID), "")
	p.playerInput = input
	p.PlayerGamepad = input
}

// startPreKeyboard is a keyboard that presses nothing.
type startPreKeyboard struct{}

func (startPreKeyboard) KeyDown(_ int) error { return nil }
func (startPreKeyboard) KeyUp(_ int) error   { return nil }
func (startPreKeyboard) Close() error        { return nil }

// Loading the CA bundles and creating the uinput devices run while the service
// opens its databases: StartPre starts both, and FinishStartPre waits for them.
func TestStartPre_LoadsCABundlesWhileCreatingInputDevices(t *testing.T) {
	restoreTLSRootFallbackHooks(t)

	tlsLoading := make(chan struct{})
	configureTLSDefaults = func(_ []string) (string, error) {
		close(tlsLoading)
		return "", nil
	}
	configureZapLinkHTTPTransport = func() {}
	configureInstallerHTTPTransport = func() {}

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	release := make(chan struct{})
	p := NewPlatform()
	useTestPlayerInput(t, p)
	p.NewKeyboard = func() (shared.KeyboardDevice, error) {
		<-release
		select {
		case <-tlsLoading:
			return startPreKeyboard{}, nil
		case <-time.After(5 * time.Second):
			return nil, errors.New("CA bundles were not loaded while the keyboard was being created")
		}
	}
	p.NewGamepad = func() (shared.GamepadDevice, error) {
		return nil, errors.New("no gamepad in this test")
	}

	// StartPre returns while the keyboard is still being created.
	require.NoError(t, p.StartPre(cfg))
	close(release)
	require.NoError(t, p.FinishStartPre())
	require.NoError(t, p.Stop())
}

// A keyboard that cannot be created fails startup from FinishStartPre, as it
// did from StartPre.
func TestFinishStartPre_ReportsKeyboardFailure(t *testing.T) {
	restoreTLSRootFallbackHooks(t)
	configureTLSDefaults = func(_ []string) (string, error) { return "", nil }
	configureZapLinkHTTPTransport = func() {}
	configureInstallerHTTPTransport = func() {}

	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	p := NewPlatform()
	useTestPlayerInput(t, p)
	p.NewKeyboard = func() (shared.KeyboardDevice, error) {
		return nil, errors.New("no uinput")
	}
	p.NewGamepad = func() (shared.GamepadDevice, error) {
		return nil, errors.New("no gamepad in this test")
	}

	require.NoError(t, p.StartPre(cfg))
	err = p.FinishStartPre()
	require.ErrorContains(t, err, "failed to initialize input devices")
	require.ErrorContains(t, err, "no uinput")
	require.NoError(t, p.Stop())
}

func TestLauncherRuntime_RunsNamesTheInstalledCore(t *testing.T) {
	withRBFCache(t, []cores.RBFInfo{
		{
			Path: "/media/fat/_Console/SNES_20260311.rbf", Filename: "SNES_20260311.rbf",
			ShortName: "SNES", MglName: "_Console/SNES",
		},
	})
	p := &Platform{}

	runtime := p.LauncherRuntime(nil, &platforms.Launcher{ID: "SNES", SystemID: "SNES"})
	assert.Equal(t, &models.LauncherRuns{Name: "SNES", File: "SNES_20260311.rbf"}, runtime.Runs)

	missing := p.LauncherRuntime(nil, &platforms.Launcher{ID: "NES", SystemID: "NES"})
	assert.Nil(t, missing.Runs)
}

// Z486 and ao486 both play DOS, so the system alone cannot name the core.
func TestLauncherRuntime_LauncherWithItsOwnCoreInASharedSystem(t *testing.T) {
	ao486 := cores.RBFInfo{
		Path: "/media/fat/_Computer/ao486_20260101.rbf", Filename: "ao486_20260101.rbf",
		ShortName: "ao486", MglName: "_Computer/ao486",
	}
	z486Core, err := cores.GetCore("Z486")
	require.NoError(t, err)
	z486 := cores.RBFInfo{
		Path: "/media/fat/" + z486Core.RBF + "_20260202.rbf", Filename: filepath.Base(z486Core.RBF) + "_20260202.rbf",
		ShortName: filepath.Base(z486Core.RBF), MglName: z486Core.RBF,
	}
	launcher := &platforms.Launcher{ID: "Z486", SystemID: "DOS"}
	p := &Platform{}

	withRBFCache(t, []cores.RBFInfo{ao486, z486})
	runtime := p.LauncherRuntime(nil, launcher)
	require.NotNil(t, runtime.Runs)
	assert.Equal(t, z486.Filename, runtime.Runs.File)
	require.NotNil(t, runtime.MisterCore)
	assert.Equal(t, z486.Filename, runtime.MisterCore.File)

	withRBFCache(t, []cores.RBFInfo{ao486})
	assert.Nil(t, p.LauncherRuntime(nil, launcher).Runs, "ao486 must not stand in for Z486")
	dos := p.LauncherRuntime(nil, &platforms.Launcher{ID: "DOS", SystemID: "DOS"})
	assert.Equal(t, &models.LauncherRuns{Name: "ao486", File: "ao486_20260101.rbf"}, dos.Runs)
}

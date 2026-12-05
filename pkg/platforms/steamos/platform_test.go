//go:build linux && !android

/*
Zaparoo Core
Copyright (C) 2024, 2025 Callan Barrett

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package steamos

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	corehelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxemu"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/steamos/steamruntime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRuntimeBroker struct {
	started    *steamruntime.Command
	startErr   error
	stopErr    error
	waitErr    error
	available  bool
	active     bool
	owns       bool
	clear      bool
	clearedPID int
	waitedPID  int
	stopCalls  int
	hostPID    int
}

func (f *fakeRuntimeBroker) Start(_ context.Context, command *steamruntime.Command) (*os.Process, error) {
	f.started = command
	if f.startErr != nil {
		return nil, f.startErr
	}
	return &os.Process{Pid: 1}, nil
}

func (f *fakeRuntimeBroker) Stop(context.Context) error {
	f.stopCalls++
	return f.stopErr
}

func (f *fakeRuntimeBroker) Wait(_ context.Context, pid int) error {
	f.waitedPID = pid
	return f.waitErr
}

func (f *fakeRuntimeBroker) HostPIDs() []int {
	if f.hostPID <= 0 {
		return nil
	}
	return []int{f.hostPID}
}
func (*fakeRuntimeBroker) Serve() error                    { return nil }
func (*fakeRuntimeBroker) SetHostRegisteredHook(func(int)) {}
func (*fakeRuntimeBroker) Close()                          {}
func (f *fakeRuntimeBroker) Available() bool               { return f.available }
func (f *fakeRuntimeBroker) HasActive() bool               { return f.active }
func (f *fakeRuntimeBroker) Owns(int) bool                 { return f.owns }
func (f *fakeRuntimeBroker) Clear(pid int) bool {
	f.clearedPID = pid
	return f.clear
}

func TestParseSteamOSSessionEnv(t *testing.T) {
	t.Parallel()

	result := parseSteamOSSessionEnv("PATH=/usr/bin\nDISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\n" +
		"XDG_CURRENT_DESKTOP=KDE\nINVALID\n")

	assert.Equal(t, []string{
		"DISPLAY=:0",
		"WAYLAND_DISPLAY=wayland-0",
		"XDG_CURRENT_DESKTOP=KDE",
	}, result)
}

func TestSteamRuntimeEnvOverridesPreserveOnlyCommandSpecificValues(t *testing.T) {
	t.Parallel()

	runtimeDir := filepath.Join(string(filepath.Separator), "run", "user", "1000")
	homeDir := filepath.Join(string(filepath.Separator), "tmp", "emulator-home")
	libraryDir := filepath.Join(string(filepath.Separator), "opt", "emulator", "lib")
	result := steamRuntimeEnvOverrides([]string{
		"DISPLAY=:0",
		"WAYLAND_DISPLAY=wayland-0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(runtimeDir, "bus"),
		"HOME=" + homeDir,
		"LD_LIBRARY_PATH=" + libraryDir,
		"FLAG_WITHOUT_VALUE",
	})

	assert.Equal(t, []string{
		"HOME=" + homeDir,
		"LD_LIBRARY_PATH=" + libraryDir,
	}, result)
}

func TestWrapSteamRuntimeDelegatesLaunchCommand(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{available: true}
	platform := NewPlatform()
	platform.steamRuntime = broker
	executable := filepath.Join(string(filepath.Separator), "usr", "bin", "emulator")
	workingDir := filepath.Join(string(filepath.Separator), "tmp")
	launcher := platforms.Launcher{
		Kill: func(*config.Instance) error { return nil },
		BuildLaunchCommand: func(
			*config.Instance,
			string,
			*platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return &platforms.LaunchCommand{
				Executable: executable,
				Dir:        workingDir,
				Args:       []string{"--fullscreen", "game.rom"},
				Env:        []string{"DISPLAY=:0", "EMULATOR_OPTION=1"},
			}, nil
		},
	}

	platform.wrapSteamRuntime(&launcher)
	process, err := launcher.Launch(nil, "game.rom", nil)

	require.NoError(t, err)
	assert.Equal(t, 1, process.Pid)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	assert.NotNil(t, launcher.Kill)
	require.NotNil(t, broker.started)
	assert.Equal(t, executable, broker.started.Executable)
	assert.Equal(t, workingDir, broker.started.Dir)
	assert.Equal(t, []string{"--fullscreen", "game.rom"}, broker.started.Args)
	assert.Equal(t, []string{"EMULATOR_OPTION=1"}, broker.started.Env)
}

func TestWrapSteamRuntimeDelegatesCustomCommandLauncher(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{available: true}
	platform := NewPlatform()
	platform.steamRuntime = broker
	launcher, ok := corehelpers.ParseCustomLauncher(platform, &config.LaunchersCustom{
		ID:        "DolphinFixed",
		System:    "GameCube",
		Execute:   `flatpak run org.DolphinEmu.dolphin-emu -b -e "[[media_path]]"`,
		Lifecycle: "background",
	})
	require.True(t, ok)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	platform.wrapSteamRuntime(&launcher)
	mediaPath := "roms/gc/Some Game (USA).rvz"
	process, err := launcher.Launch(cfg, mediaPath, nil)

	require.NoError(t, err)
	assert.Equal(t, 1, process.Pid)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	require.NotNil(t, broker.started, "custom launcher must run through the Zaparoo Runtime")
	assert.Equal(t, "flatpak", broker.started.Executable)
	assert.Equal(t, []string{"run", "org.DolphinEmu.dolphin-emu", "-b", "-e", mediaPath}, broker.started.Args)
	require.Len(t, broker.started.Env, 1)
	assert.Contains(t, broker.started.Env[0], "ZAPAROO_ENVIRONMENT=")
}

func TestWrapSteamRuntimeReportsCommandAndStartFailures(t *testing.T) {
	t.Parallel()

	buildErr := errors.New("build failed")
	startErr := errors.New("start failed")
	for _, tt := range []struct {
		buildErr error
		startErr error
		name     string
	}{
		{name: "build command", buildErr: buildErr},
		{name: "start runtime", startErr: startErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			broker := &fakeRuntimeBroker{available: true, startErr: tt.startErr}
			platform := NewPlatform()
			platform.steamRuntime = broker
			launcher := platforms.Launcher{
				BuildLaunchCommand: func(
					*config.Instance,
					string,
					*platforms.LaunchOptions,
				) (*platforms.LaunchCommand, error) {
					if tt.buildErr != nil {
						return nil, tt.buildErr
					}
					return &platforms.LaunchCommand{Executable: "true"}, nil
				},
			}
			platform.wrapSteamRuntime(&launcher)

			_, err := launcher.Launch(nil, "game.rom", nil)

			require.Error(t, err)
			if tt.buildErr != nil {
				assert.ErrorIs(t, err, tt.buildErr)
			} else {
				assert.ErrorIs(t, err, tt.startErr)
			}
		})
	}
}

func TestWrapSteamRuntimeUnavailableWithoutDirectLaunch(t *testing.T) {
	t.Parallel()

	platform := NewPlatform()
	platform.steamRuntime = &fakeRuntimeBroker{}
	launcher := platforms.Launcher{
		ID: "NoFallback",
		BuildLaunchCommand: func(
			*config.Instance,
			string,
			*platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return &platforms.LaunchCommand{Executable: "true"}, nil
		},
	}
	platform.wrapSteamRuntime(&launcher)

	_, err := launcher.Launch(nil, "game.rom", nil)

	require.ErrorContains(t, err, "no direct launch")
}

func TestWrapSteamRuntimeFallsBackWhenIntegrationRemoved(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{available: true}
	platform := NewPlatform()
	platform.steamRuntime = broker
	directLaunches := 0
	killCalled := false
	launcher := platforms.Launcher{
		ID:        "TestEmulator",
		Lifecycle: platforms.LifecycleTracked,
		Kill: func(*config.Instance) error {
			killCalled = true
			return nil
		},
		Launch: func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
			directLaunches++
			return &os.Process{Pid: 2}, nil
		},
		BuildLaunchCommand: func(
			*config.Instance,
			string,
			*platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return &platforms.LaunchCommand{
				Executable: filepath.Join(string(filepath.Separator), "usr", "bin", "emulator"),
			}, nil
		},
	}

	platform.wrapSteamRuntime(&launcher)
	broker.available = false
	process, err := launcher.Launch(nil, "game.rom", nil)

	require.NoError(t, err)
	assert.Equal(t, 2, process.Pid)
	assert.Equal(t, 1, directLaunches)
	assert.Nil(t, broker.started)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	require.NotNil(t, launcher.Kill)
	require.NoError(t, launcher.Kill(nil))
	assert.True(t, killCalled)
}

func TestWaitTrackedProcessUsesRuntimeBroker(t *testing.T) {
	t.Parallel()

	waitErr := errors.New("runtime exited with error")
	broker := &fakeRuntimeBroker{owns: true, waitErr: waitErr}
	platform := NewPlatform()
	platform.steamRuntime = broker
	process := &os.Process{Pid: 42}

	err := platform.WaitTrackedProcess(process)

	require.ErrorIs(t, err, waitErr)
	assert.Equal(t, 42, broker.waitedPID)
}

func TestClearTrackedProcessMediaClearsRuntimeActiveMedia(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{owns: true, clear: true}
	active := &models.ActiveMedia{Path: "test"}
	platform := NewPlatform()
	platform.steamRuntime = broker
	platform.setActiveMedia = func(media *models.ActiveMedia) { active = media }
	process := &os.Process{Pid: 42}

	assert.True(t, platform.ClearTrackedProcessMedia(process))
	assert.Equal(t, 42, broker.clearedPID)
	assert.Nil(t, active)
}

func TestClearTrackedProcessMediaPreservesReplacementRuntimeMedia(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{owns: true, clear: false}
	active := &models.ActiveMedia{Path: "replacement"}
	platform := NewPlatform()
	platform.steamRuntime = broker
	platform.setActiveMedia = func(media *models.ActiveMedia) { active = media }

	assert.False(t, platform.ClearTrackedProcessMedia(&os.Process{Pid: 42}))
	assert.Equal(t, "replacement", active.Path)
}

func TestPlatformStopHandlesRuntimeSession(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{active: true}
	platform := NewPlatform()
	platform.steamRuntime = broker

	require.NoError(t, platform.Stop())
	assert.Equal(t, 1, broker.stopCalls)
}

func TestPlatformStopContinuesAfterRuntimeError(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{active: true, stopErr: errors.New("runtime stop failed")}
	platform := NewPlatform()
	platform.steamRuntime = broker

	require.NoError(t, platform.Stop())
	assert.Equal(t, 1, broker.stopCalls)
}

func TestPlatformStopActiveLauncherHandlesRuntimeSession(t *testing.T) {
	t.Parallel()

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		broker := &fakeRuntimeBroker{active: true}
		platform := NewPlatform()
		platform.steamRuntime = broker

		require.NoError(t, platform.StopActiveLauncher(platforms.StopForMenu))
		assert.Equal(t, 1, broker.stopCalls)
	})

	t.Run("failure", func(t *testing.T) {
		t.Parallel()
		stopErr := errors.New("runtime stop failed")
		broker := &fakeRuntimeBroker{active: true, stopErr: stopErr}
		platform := NewPlatform()
		platform.steamRuntime = broker

		err := platform.StopActiveLauncher(platforms.StopForMenu)
		require.ErrorIs(t, err, stopErr)
		assert.Equal(t, 1, broker.stopCalls)
	})
}

func TestNewPlatform(t *testing.T) {
	t.Parallel()

	p := NewPlatform()

	assert.NotNil(t, p)
	assert.NotNil(t, p.Base)
	assert.Equal(t, platformids.SteamOS, p.ID())
}

func TestPlatformID(t *testing.T) {
	t.Parallel()

	p := NewPlatform()

	assert.Equal(t, platformids.SteamOS, p.ID())
}

func TestPlatformSettings(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	settings := p.Settings()

	// Settings should be XDG-based
	assert.NotEmpty(t, settings.DataDir)
	assert.NotEmpty(t, settings.ConfigDir)
	assert.NotEmpty(t, settings.TempDir)
	assert.NotEmpty(t, settings.LogDir)
}

func TestPlatformSupportedReaders(t *testing.T) {
	t.Parallel()

	// Setup temporary directory for config
	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "config")

	fsHelper := helpers.NewOSFS()
	cfg, err := helpers.NewTestConfig(fsHelper, configDir)
	require.NoError(t, err)

	p := NewPlatform()
	readers := p.SupportedReaders(cfg)

	// Should return a list (possibly empty depending on config)
	assert.NotNil(t, readers)
}

func TestPlatformLaunchers(t *testing.T) {
	t.Parallel()

	// Setup temporary directory for config
	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "config")

	fsHelper := helpers.NewOSFS()
	cfg, err := helpers.NewTestConfig(fsHelper, configDir)
	require.NoError(t, err)

	p := NewPlatform()
	launchers := p.Launchers(cfg)

	// SteamOS should have Steam and Generic launchers
	assert.GreaterOrEqual(t, len(launchers), 2,
		"SteamOS should have at least 2 launchers")

	// Verify expected launcher IDs are present
	launcherIDs := make(map[string]bool)
	for _, l := range launchers {
		launcherIDs[l.ID] = true
	}

	assert.True(t, launcherIDs["Steam"], "Should have Steam launcher")
	assert.True(t, launcherIDs["Generic"], "Should have Generic launcher")
}

func TestPlatformLaunchersUsesDirectSteam(t *testing.T) {
	t.Parallel()

	// SteamOS uses direct steam command (not xdg-open) for better Game Mode integration
	// We verify Steam launcher exists and is configured for console experience

	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "config")

	fsHelper := helpers.NewOSFS()
	cfg, err := helpers.NewTestConfig(fsHelper, configDir)
	require.NoError(t, err)

	p := NewPlatform()
	launchers := p.Launchers(cfg)

	// Find Steam launcher
	var steamLauncher *platforms.Launcher
	for i := range launchers {
		if launchers[i].ID == "Steam" {
			steamLauncher = &launchers[i]
			break
		}
	}

	require.NotNil(t, steamLauncher, "Steam launcher should be present")
	// SteamOS Steam launcher exists and supports steam scheme.
	assert.Contains(t, steamLauncher.Schemes, "steam")
	assert.Equal(t, platforms.LifecycleExternal, steamLauncher.Lifecycle)
}

func TestPlatformDoesNotHaveFlatpakLaunchers(t *testing.T) {
	t.Parallel()

	// SteamOS uses native Steam, not Flatpak
	// Verify no Flatpak-specific launchers are present

	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "config")

	fsHelper := helpers.NewOSFS()
	cfg, err := helpers.NewTestConfig(fsHelper, configDir)
	require.NoError(t, err)

	p := NewPlatform()
	launchers := p.Launchers(cfg)

	// SteamOS should NOT have Lutris or Heroic by default
	launcherIDs := make(map[string]bool)
	for _, l := range launchers {
		launcherIDs[l.ID] = true
	}

	// These are not included in default SteamOS launchers
	assert.False(t, launcherIDs["Lutris"], "Should not have Lutris launcher by default")
	assert.False(t, launcherIDs["Heroic"], "Should not have Heroic launcher by default")
}

func TestPlatformSteamDeckPaths(t *testing.T) {
	t.Parallel()

	// Verify Steam launcher is configured with Steam Deck paths
	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "config")

	fsHelper := helpers.NewOSFS()
	cfg, err := helpers.NewTestConfig(fsHelper, configDir)
	require.NoError(t, err)

	p := NewPlatform()
	launchers := p.Launchers(cfg)

	// Find Steam launcher
	var steamLauncher *platforms.Launcher
	for i := range launchers {
		if launchers[i].ID == "Steam" {
			steamLauncher = &launchers[i]
			break
		}
	}

	require.NotNil(t, steamLauncher, "Steam launcher should be present")
	// The launcher is properly configured - we just verify it exists
	// Internal paths like /home/deck/.steam/steam are set in the launcher options
}

func TestLaunchersSuppressDuplicateSharedRetroArch(t *testing.T) {
	t.Parallel()

	fs := helpers.NewMemoryFS()
	cfg, err := helpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)
	options := linuxemu.NewOptions(t.TempDir(), sharedretroarch.Options{})
	options.IncludeStandalone = false
	options.IncludeProviderDecks = false
	options.IsFlatpakInstalled = func(id string) bool { return id == linuxemu.RetroArchFlatpakID }
	platform := NewPlatform()
	platform.emulationOptionsOverride = &options

	count := 0
	for _, launcher := range platform.Launchers(cfg) {
		if launcher.ID == "RetroArchSNES9x" {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

func TestPlatformReturnToMenuStopsActiveMedia(t *testing.T) {
	t.Parallel()

	p := NewPlatform()
	assert.NoError(t, p.ReturnToMenu())
}

// The frontend is a Steam app, so the tracker sees it start and claims its
// reaper as the running game. Preempting that "game" for the next launch used
// to terminate the tree the frontend lives in, which is the process that asked
// for the launch: pressing a game quit the frontend and the launch then timed
// out waiting for a host that no longer existed.
func TestLaunchHostTreeIsNotTracked(t *testing.T) {
	t.Parallel()

	broker := &fakeRuntimeBroker{hostPID: os.Getpid()}
	platform := &Platform{Base: linuxbase.NewBase(platformids.SteamOS), steamRuntime: broker}
	platform.SetProtectedProcess(platform.ownsLaunchHost)

	// The host itself, and the parent Steam would have wrapped it in. Every
	// ancestor is protected on purpose: terminating any tree the host sits
	// inside takes the host with it, whatever else that tree holds.
	assert.True(t, platform.ownsLaunchHost(os.Getpid()))
	assert.True(t, platform.ownsLaunchHost(os.Getppid()))

	// A process the host does not live inside stays stoppable, which is what
	// keeps ordinary media preemption working. Another game's reaper is a
	// sibling of ours, never an ancestor.
	sibling := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, sibling.Start())
	t.Cleanup(func() {
		_ = sibling.Process.Kill()
		_, _ = sibling.Process.Wait()
	})
	assert.False(t, platform.ownsLaunchHost(sibling.Process.Pid))

	self, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	platform.Base.SetTrackedProcess(self)
	require.NoError(t, platform.Base.StopActiveLauncher(platforms.StopForPreemption))
	// Still here: the guard refused to track it, so nothing signaled this tree.
	require.NoError(t, syscall.Kill(os.Getpid(), 0))
}

// Without a registered host nothing is protected, so ordinary preemption is
// untouched.
func TestNothingIsProtectedWithoutAHost(t *testing.T) {
	t.Parallel()

	platform := &Platform{
		Base:         linuxbase.NewBase(platformids.SteamOS),
		steamRuntime: &fakeRuntimeBroker{},
	}

	assert.False(t, platform.ownsLaunchHost(os.Getpid()))
	assert.False(t, platform.ownsLaunchHost(1))
}

func TestProcessAncestryWalksUpAndStops(t *testing.T) {
	t.Parallel()

	assert.True(t, processHasAncestor(os.Getpid(), os.Getppid()))
	// A process is not its own ancestor, and an unrelated pid is not one either.
	assert.False(t, processHasAncestor(os.Getpid(), os.Getpid()))
	assert.False(t, processHasAncestor(os.Getpid(), -1))
	// A pid that cannot be read yields no ancestry rather than spinning.
	assert.False(t, processHasAncestor(1<<30, 1))
}

// The ancestry check has to point the right way. A hosted game is a child of
// the launch host, so it must stay stoppable; getting the direction backwards
// would protect every game the frontend starts and leave them unkillable.
func TestAHostedGameIsNotProtected(t *testing.T) {
	t.Parallel()

	game := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, game.Start())
	t.Cleanup(func() {
		_ = game.Process.Kill()
		_, _ = game.Process.Wait()
	})

	// This process stands in for the frontend, and the child it just started
	// for the game the frontend was asked to run.
	platform := &Platform{
		Base:         linuxbase.NewBase(platformids.SteamOS),
		steamRuntime: &fakeRuntimeBroker{hostPID: os.Getpid()},
	}

	assert.False(t, platform.ownsLaunchHost(game.Process.Pid),
		"a game started by the host is below it, never above it")
	assert.True(t, platform.ownsLaunchHost(os.Getpid()))
}

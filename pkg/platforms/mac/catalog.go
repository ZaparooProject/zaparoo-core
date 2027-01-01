//go:build unix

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

package mac

// The launcher catalog is kept free of darwin-only code so it can be tested on
// every platform. platform.go supplies the real filesystem and paths.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/launchers"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/spf13/afero"
)

const (
	retroArchName          = "RetroArch"
	openEmuName            = "OpenEmu"
	heroicName             = "Heroic"
	moonlightName          = "Moonlight"
	retroArchNetworkAddr   = "127.0.0.1:55355"
	retroArchNetworkConfig = "retroarch-network.cfg"
)

// catalogEnv is what the launcher catalog needs from the machine.
type catalogEnv struct {
	fs afero.Fs
	// configured returns a launcher's install_dir setting.
	configured func(id string) string
	// taken reports launcher IDs a custom launcher already uses.
	taken func(id string) bool
	// start runs a command that is not tracked, such as "open".
	start func(cmd *exec.Cmd) error
	// quit stops every process of an app bundle.
	quit    func(app string) error
	home    string
	dataDir string
	roots   []string
}

// appEmulators are the apps found alongside the standalone emulators whose
// launchers are built here instead of from the standalone table.
func appEmulators() []standalone.MacEmulator {
	return []standalone.MacEmulator{
		{Name: retroArchName, Bundles: []string{"RetroArch"}},
		{Name: openEmuName, Bundles: []string{"OpenEmu"}},
		{Name: heroicName, Bundles: []string{"Heroic"}},
		{Name: moonlightName, Bundles: []string{"Moonlight"}},
	}
}

// installedLaunchers returns launchers for the emulators and apps installed on
// this Mac, leaving out IDs a custom launcher already uses. Standalone
// emulators come first, then RetroArch, then OpenEmu, so OpenEmu is only
// picked for a file when nothing more specific can run it.
func installedLaunchers(env *catalogEnv) []platforms.Launcher {
	emulators := standalone.MacEmulators()
	systems := standalone.MacEmulatorSystems(emulators)
	apps := appEmulators()
	all := append(append(make([]standalone.MacEmulator, 0, len(emulators)+len(apps)), emulators...), apps...)
	installs := standalone.DiscoverMac(&standalone.MacEnv{
		FS:         env.fs,
		Configured: env.configured,
		AppDirs:    standalone.MacAppDirs(env.home),
		BinDirs:    standalone.MacBinDirs(),
	}, all, systems)

	result := standalone.MacLaunchers(emulators, systems, installs, env.taken)
	if install, ok := installs[retroArchName]; ok {
		result = append(result, retroArchLaunchers(env, install)...)
	}
	if install, ok := installs[openEmuName]; ok {
		result = append(result, openEmuLaunchers(env, install)...)
	}
	if install, ok := installs[heroicName]; ok && !isTaken(env, heroicName) {
		result = append(result, heroicLauncher(env, install))
	}
	if install, ok := installs[moonlightName]; ok && !isTaken(env, moonlightName) {
		result = append(result, moonlightLauncher(install))
	}

	gamelists := filepath.Join(env.home, "ES-DE", "gamelists")
	if info, err := env.fs.Stat(gamelists); err == nil && info.IsDir() {
		esde.AttachGamelistScanners(result, env.roots, gamelists)
	}
	return result
}

func isTaken(env *catalogEnv, id string) bool {
	return env.taken != nil && env.taken(id)
}

// retroArchCoresDir is where RetroArch for macOS keeps its downloaded cores.
func retroArchCoresDir(home string) string {
	return filepath.Join(home, "Library", "Application Support", "RetroArch", "cores")
}

func retroArchLaunchers(env *catalogEnv, install standalone.MacInstall) []platforms.Launcher {
	overlay := filepath.Join(env.dataDir, retroArchNetworkConfig)
	fs := env.fs
	opts := sharedretroarch.Options{
		FS:               fs,
		Exec:             []string{install.Exe},
		ExtraArgs:        []string{"--fullscreen"},
		CoresDir:         retroArchCoresDir(env.home),
		InfoDirs:         []string{filepath.Join(env.home, "Library", "Application Support", "RetroArch", "info")},
		AppendConfigPath: overlay,
		NetworkCmdAddr:   retroArchNetworkAddr,
		MacOS:            true,
		Preflight: sharedretroarch.MemoizePreflight(func(string) error {
			return sharedretroarch.EnsureNetworkCommandConfig(fs, overlay)
		}),
	}
	cores := sharedretroarch.CoreLaunches(sharedretroarch.ProfileDesktop)
	result := make([]platforms.Launcher, 0, len(cores))
	for i := range cores {
		if isTaken(env, cores[i].ID) {
			continue
		}
		launcher := sharedretroarch.NewLauncher(opts, cores[i])
		launcher.Groups = append(launcher.Groups, platformshared.LauncherGroupNative)
		result = append(result, launcher)
	}
	return result
}

// openEmuSystems are the systems OpenEmu has a stable core for.
func openEmuSystems() []string {
	return []string{
		systemdefs.System3DO, systemdefs.SystemAtari2600, systemdefs.SystemAtari5200,
		systemdefs.SystemAtari7800, systemdefs.SystemAtariLynx, systemdefs.SystemColecoVision,
		systemdefs.SystemFDS, systemdefs.SystemGameboy, systemdefs.SystemGameboyColor,
		systemdefs.SystemGameGear, systemdefs.SystemGBA, systemdefs.SystemGenesis,
		systemdefs.SystemIntellivision, systemdefs.SystemJaguar, systemdefs.SystemMasterSystem,
		systemdefs.SystemMegaCD, systemdefs.SystemNDS, systemdefs.SystemNeoGeoPocket,
		systemdefs.SystemNeoGeoPocketColor, systemdefs.SystemNES, systemdefs.SystemNintendo64,
		systemdefs.SystemOdyssey2, systemdefs.SystemPCFX, systemdefs.SystemPokemonMini,
		systemdefs.SystemPSP, systemdefs.SystemPSX, systemdefs.SystemSaturn,
		systemdefs.SystemSega32X, systemdefs.SystemSG1000, systemdefs.SystemSNES,
		systemdefs.SystemTurboGrafx16, systemdefs.SystemTurboGrafx16CD, systemdefs.SystemVectrex,
		systemdefs.SystemVirtualBoy, systemdefs.SystemWonderSwan, systemdefs.SystemWonderSwanColor,
	}
}

// openEmuLaunchers hands files to OpenEmu, one launcher per system, using the
// folders and extensions RetroArch's desktop core for that system scans.
// OpenEmu runs games inside its own long-lived process, which Core does not
// start, so stopping a game quits OpenEmu.
func openEmuLaunchers(env *catalogEnv, install standalone.MacInstall) []platforms.Launcher {
	bySystem := make(map[string]sharedretroarch.CoreLaunch)
	for _, core := range sharedretroarch.CoreLaunches(sharedretroarch.ProfileDesktop) {
		if _, seen := bySystem[core.SystemID]; !seen {
			bySystem[core.SystemID] = core
		}
	}
	app := install.App
	if app == "" {
		app = install.Exe
	}
	start := env.start
	if start == nil {
		start = command.StartAndReap
	}
	quit := env.quit
	if quit == nil {
		quit = func(app string) error { return quitApp(app, defaultTermTimeout) }
	}

	systems := openEmuSystems()
	result := make([]platforms.Launcher, 0, len(systems))
	for _, system := range systems {
		core, ok := bySystem[system]
		id := openEmuName + system
		if !ok || isTaken(env, id) {
			continue
		}
		result = append(result, platforms.Launcher{
			ID:         id,
			Name:       openEmuName,
			SystemID:   system,
			Runs:       platforms.StaticRuns(openEmuName),
			Folders:    append([]string(nil), core.Folders...),
			Extensions: append([]string(nil), core.Extensions...),
			Lifecycle:  platforms.LifecycleFireAndForget,
			Groups:     []string{platformshared.LauncherGroupNative},
			Kill: func(*config.Instance) error {
				return quit(app)
			},
			Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
				//nolint:gosec // G204: app is a discovered OpenEmu bundle, path is the media file
				cmd := exec.CommandContext(context.Background(), "open", "-a", app, "--", path)
				if err := start(cmd); err != nil {
					return nil, fmt.Errorf("open %s in OpenEmu: %w", path, err)
				}
				return nil, nil //nolint:nilnil // OpenEmu owns the game; there is no process to track
			},
		})
	}
	return result
}

// heroicStoreCache is where Heroic for macOS keeps its library files.
func heroicStoreCache(home string) string {
	return filepath.Join(home, "Library", "Application Support", "heroic", "store_cache")
}

func heroicLauncher(env *catalogEnv, install standalone.MacInstall) platforms.Launcher {
	home := env.home
	return withCommandLaunch(&platforms.Launcher{
		ID:        heroicName,
		SystemID:  systemdefs.SystemPC,
		Schemes:   []string{platformshared.SchemeHeroic},
		Test:      platformshared.SchemeIDTest(platformshared.SchemeHeroic),
		Lifecycle: platforms.LifecycleBlocking,
		BuildLaunchCommand: func(
			_ *config.Instance, path string, _ *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			launchURL, err := launchers.HeroicLaunchURL(path)
			if err != nil {
				return nil, fmt.Errorf("build Heroic launch: %w", err)
			}
			return &platforms.LaunchCommand{Executable: install.Exe, Args: []string{"--no-gui", launchURL}}, nil
		},
		Scanner: func(
			_ context.Context, _ *config.Instance, _ string, results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			games, err := launchers.ScanHeroicGames(heroicStoreCache(home))
			if err != nil {
				return results, fmt.Errorf("scan Heroic games: %w", err)
			}
			return append(results, games...), nil
		},
	})
}

func moonlightLauncher(install standalone.MacInstall) platforms.Launcher {
	return withCommandLaunch(&platforms.Launcher{
		ID:            moonlightName,
		SystemID:      systemdefs.SystemPC,
		Folders:       []string{"moonlight"},
		Extensions:    []string{".moonlight"},
		Lifecycle:     platforms.LifecycleBlocking,
		AllowListOnly: true,
		BuildLaunchCommand: func(
			_ *config.Instance, path string, _ *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			args, err := launchers.MoonlightStreamArgs(path)
			if err != nil {
				return nil, fmt.Errorf("read Moonlight target: %w", err)
			}
			return &platforms.LaunchCommand{Executable: install.Exe, Args: args}, nil
		},
	})
}

// withCommandLaunch gives a launcher a Launch that starts the command its
// BuildLaunchCommand describes and hands Core the process to track.
func withCommandLaunch(launcher *platforms.Launcher) platforms.Launcher {
	build := launcher.BuildLaunchCommand
	id := launcher.ID
	launcher.Launch = func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		spec, err := build(cfg, path, opts)
		if err != nil {
			return nil, err
		}
		//nolint:gosec // G204: executable comes from app discovery, arguments are validated by the builder
		cmd := exec.CommandContext(context.Background(), spec.Executable, spec.Args...)
		cmd.Dir = spec.Dir
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("launch %s: %w", id, err)
		}
		return cmd.Process, nil
	}
	return *launcher
}

// defaultROMsDir is the ROM folder ES-DE creates in the home directory.
const defaultROMsDir = "ROMs"

// rootDirs returns the configured index roots followed by ~/ROMs, without
// duplicates.
func rootDirs(indexRoots []string, home string) []string {
	result := make([]string, 0, len(indexRoots)+1)
	seen := make(map[string]bool, len(indexRoots)+1)
	add := func(dir string) {
		if dir == "" {
			return
		}
		key := filepath.Clean(dir)
		if seen[key] {
			return
		}
		seen[key] = true
		result = append(result, dir)
	}
	for _, root := range indexRoots {
		add(root)
	}
	if home != "" {
		add(filepath.Join(home, defaultROMsDir))
	}
	return result
}

// customIDTaken reports launcher IDs already used by a custom launcher.
func customIDTaken(custom []platforms.Launcher) func(id string) bool {
	ids := make(map[string]bool, len(custom))
	for i := range custom {
		ids[strings.ToLower(custom[i].ID)] = true
	}
	return func(id string) bool { return ids[strings.ToLower(id)] }
}

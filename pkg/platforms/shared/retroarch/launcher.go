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

package retroarch

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// launchedCores holds the core most recently launched into the RetroArch at
// each network command address. It is shared by every launcher, not kept per
// launcher, because a platform may build its launchers again: the instance
// that launched a game is not always the one whose controls run next.
var launchedCores = &coreRegistry{cores: make(map[string]string)}

type coreRegistry struct {
	cores map[string]string
	mu    syncutil.Mutex
}

func (r *coreRegistry) set(addr, core string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cores[addr] = core
}

func (r *coreRegistry) get(addr string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cores[addr]
}

// NewLauncher creates a blocking RetroArch launcher.
func NewLauncher(opts Options, c CoreLaunch) platforms.Launcher { //nolint:gocritic // Public value API.
	opts = cloneOptions(&opts)
	c = cloneCoreLaunch(&c)
	guard := NewStatusGuard(StatusGuardOptions{
		FS:         opts.FS,
		Addr:       opts.NetworkCmdAddr,
		ConfigPath: opts.ConfigPath,
		Home:       opts.Home,
		InfoDirs:   opts.InfoDirs,
		Core: func() string {
			return launchedCores.get(opts.NetworkCmdAddr)
		},
	})
	launcher := platforms.Launcher{
		ID:        c.ID,
		Name:      LauncherName(coreDisplayName(c.Core)),
		SystemID:  c.SystemID,
		Lifecycle: platforms.LifecycleBlocking,
		Controls:  GuardedControls(opts.NetworkCmdAddr, guard),
	}
	if c.Scan {
		launcher.Folders = c.Folders
		launcher.Extensions = c.Extensions
		launcher.ScanExcludes = esde.ScanExcludes(c.SystemID)
	}

	launcher.Runs = func(cfg *config.Instance, l *platforms.Launcher, _ string) (models.LauncherRuns, bool) {
		core, err := resolveCore(cfg, &c, opts.coreSuffix(), l.LoadPath)
		if err != nil {
			return models.LauncherRuns{}, false
		}
		return CoreRuns(core), true
	}
	launcher.Availability = func(cfg *config.Instance) error {
		core, err := resolveCore(cfg, &c, opts.coreSuffix(), "")
		if err != nil {
			return err
		}
		return validateLaunch(&opts, filepath.Join(opts.CoresDir, core))
	}
	launcher.LoadPathAvailability = func(cfg *config.Instance, loadPath string) error {
		core, err := resolveCore(cfg, &c, opts.coreSuffix(), loadPath)
		if err != nil {
			return err
		}
		return validateLaunch(&opts, filepath.Join(opts.CoresDir, core))
	}
	launcher.BuildLaunchCommand = func(
		cfg *config.Instance,
		mediaPath string,
		launchOpts *platforms.LaunchOptions,
	) (*platforms.LaunchCommand, error) {
		var loadPath string
		if launchOpts != nil {
			loadPath = launchOpts.LoadPath
		}
		core, err := resolveCore(cfg, &c, opts.coreSuffix(), loadPath)
		if err != nil {
			return nil, err
		}
		corePath := filepath.Join(opts.CoresDir, core)
		if err := validateLaunch(&opts, corePath); err != nil {
			// validateLaunch also backs the availability check, which runs
			// for every launcher, so only a refused launch logs the paths.
			log.Warn().Err(err).Strs("exec", opts.Exec).Str("core", corePath).Msg("retroarch launch refused")
			return nil, err
		}
		spec := buildCommandWithCore(&opts, core, mediaPath)
		if spec.Name == "" {
			return nil, errors.New("retroarch executable is not configured")
		}
		launchedCores.set(opts.NetworkCmdAddr, corePath)
		env := append([]string(nil), spec.Env...)
		if opts.LaunchEnv != nil {
			env = helpers.MergeEnviron(env, opts.LaunchEnv())
		}
		return &platforms.LaunchCommand{Executable: spec.Name, Args: spec.Args, Env: env}, nil
	}
	buildLaunchCommand := launcher.BuildLaunchCommand
	launcher.Launch = func(
		cfg *config.Instance,
		mediaPath string,
		launchOpts *platforms.LaunchOptions,
	) (*os.Process, error) {
		commandSpec, err := buildLaunchCommand(cfg, mediaPath, launchOpts)
		if err != nil {
			return nil, fmt.Errorf("build retroarch launch command: %w", err)
		}

		//nolint:gosec // command argv comes from built-in platform configuration
		cmd := exec.CommandContext(context.Background(), commandSpec.Executable, commandSpec.Args...)
		cmd.Env = helpers.MergeEnviron(os.Environ(), commandSpec.Env)
		if !opts.Windows {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
		}
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("start retroarch: %w", err)
		}
		return cmd.Process, nil
	}

	if opts.NetworkCmdAddr != "" {
		launcher.WaitForReady = waitForContent(opts.NetworkCmdAddr, guard, clockwork.NewRealClock())
		launcher.Kill = func(_ *config.Instance) error {
			return sendCommand(context.Background(), opts.NetworkCmdAddr, commandQuit)
		}
	}

	return launcher
}

// NewLaunchers creates launchers in the same order as cs.
func NewLaunchers(opts Options, cs []CoreLaunch) []platforms.Launcher { //nolint:gocritic // Public value API.
	launchers := make([]platforms.Launcher, 0, len(cs))
	for i := range cs {
		launchers = append(launchers, NewLauncher(opts, cs[i]))
	}
	return launchers
}

// resolveCore names the core file to load. loadPath, a derived launcher's own
// core, beats the configured default for the launcher it was copied from.
func resolveCore(cfg *config.Instance, c *CoreLaunch, suffix, loadPath string) (string, error) {
	core := c.Core
	switch {
	case loadPath != "":
		core = loadPath
	case cfg != nil:
		if override := cfg.LookupLauncherDefaults(c.ID, nil).LoadPath; override != "" {
			core = override
		}
	}

	if suffix != unixCoreSuffix {
		if name, ok := strings.CutSuffix(core, suffix); ok {
			core = name + unixCoreSuffix
		}
	}
	resolved, err := normalizeCoreFilename(core)
	if err != nil {
		return "", fmt.Errorf("invalid RetroArch core override for %s: %w", c.ID, err)
	}
	return strings.TrimSuffix(resolved, unixCoreSuffix) + suffix, nil
}

// CoreRuns describes a libretro core by its filename, such as
// "snes9x_libretro.so".
func CoreRuns(file string) models.LauncherRuns {
	name, _, _ := strings.Cut(file, "_libretro")
	return models.LauncherRuns{Name: name, File: file}
}

const (
	unixCoreSuffix    = "_libretro.so"
	windowsCoreSuffix = "_libretro.dll"
	macOSCoreSuffix   = "_libretro.dylib"
)

func normalizeCoreFilename(core string) (string, error) {
	if core == "" {
		return "", errors.New("core name is empty")
	}
	if filepath.Base(core) != core || core == "." || core == ".." {
		return "", fmt.Errorf("core must be a filename, got %q", core)
	}

	switch {
	case strings.HasSuffix(core, "_libretro.so"):
		return core, nil
	case strings.HasSuffix(core, "_libretro"):
		return core + ".so", nil
	case filepath.Ext(core) == "":
		return core + "_libretro.so", nil
	default:
		return "", fmt.Errorf("core must use a _libretro.so filename, got %q", core)
	}
}

func validateLaunch(opts *Options, corePath string) error {
	if len(opts.Exec) == 0 || opts.Exec[0] == "" {
		return errors.New("retroarch executable is not configured")
	}

	fs := opts.FS
	if fs == nil {
		fs = afero.NewOsFs()
	}

	executable := opts.Exec[0]
	if filepath.IsAbs(executable) {
		info, err := fs.Stat(executable)
		if errors.Is(err, iofs.ErrNotExist) {
			//nolint:wrapcheck // the repair error is the whole message; a wrapper would only prefix it
			return platforms.NewLaunchRepairErrorWithReason(
				platforms.LaunchRepairLauncherNotInstalled,
				map[string]string{platforms.LaunchRepairParamLauncher: "RetroArch"},
				"RetroArch is not installed",
			)
		} else if err != nil {
			return fmt.Errorf("failed to stat retroarch executable %s: %w", executable, err)
		}
		// Windows has no execute permission bit.
		if info.IsDir() || (!opts.Windows && info.Mode().Perm()&0o111 == 0) {
			return fmt.Errorf("retroarch executable is not executable: %s", executable)
		}
	}

	if opts.Preflight != nil {
		if err := opts.Preflight(corePath); err != nil {
			return fmt.Errorf("retroarch preflight: %w", err)
		}
	}

	info, err := fs.Stat(corePath)
	if errors.Is(err, iofs.ErrNotExist) {
		//nolint:wrapcheck // the repair error is the whole message; a wrapper would only prefix it
		return platforms.NewLaunchRepairErrorWithReason(
			platforms.LaunchRepairLauncherComponentMissing,
			map[string]string{platforms.LaunchRepairParamLauncher: "RetroArch"},
			"the RetroArch core for this system is not installed",
		)
	} else if err != nil {
		return fmt.Errorf("failed to stat retroarch core %s: %w", corePath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("retroarch core path is not a file: %s", corePath)
	}
	return nil
}

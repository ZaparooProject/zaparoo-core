//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package linuxemu

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	sharedlaunchers "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/launchers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase/gamescope"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
)

const (
	RetroArchFlatpakID     = "org.libretro.RetroArch"
	RetroArchNetworkAddr   = "127.0.0.1:55355"
	retroArchNetworkConfig = "retroarch-network.cfg"
)

// DesktopRetroArchConfigPath returns the shared Linux desktop network-command overlay path.
func DesktopRetroArchConfigPath() string {
	return filepath.Join(linuxbase.Settings().ConfigDir, retroArchNetworkConfig)
}

// FlatpakRetroArchInfoDirs returns where the RetroArch Flatpak may read core
// info: the folder the core updater fills and the info shipped in the app.
func FlatpakRetroArchInfoDirs() []string {
	files := sharedlaunchers.FlatpakFilesPaths(RetroArchFlatpakID)
	dirs := make([]string, 0, len(files)+1)
	dirs = append(dirs,
		filepath.Join(sharedlaunchers.FlatpakAppPath(RetroArchFlatpakID), "config", "retroarch", "cores"))
	for _, root := range files {
		dirs = append(dirs, filepath.Join(root, "share", "libretro", "info"))
	}
	return dirs
}

// DesktopRetroArchOptions builds standard Flatpak RetroArch options for Linux desktops.
func DesktopRetroArchOptions(appendConfigPath string) sharedretroarch.Options {
	options := sharedretroarch.Options{
		Exec: []string{"flatpak", "run", RetroArchFlatpakID},
		CoresDir: filepath.Join(
			sharedlaunchers.FlatpakAppPath(RetroArchFlatpakID), "config", "retroarch", "cores",
		),
		AppendConfigPath: appendConfigPath,
		NetworkCmdAddr:   RetroArchNetworkAddr,
		InfoDirs:         FlatpakRetroArchInfoDirs(),
		Preflight: sharedretroarch.MemoizePreflight(func(_ string) error {
			if !sharedlaunchers.IsFlatpakInstalled(RetroArchFlatpakID) {
				return errors.New("RetroArch Flatpak is not installed")
			}
			return EnsureRetroArchNetworkConfig(appendConfigPath)
		}),
	}
	return options
}

// DesktopEmulationOptions applies shared desktop launch-environment wiring.
//
//nolint:gocritic // Value API owns a copy so caller-provided RetroArch options remain unchanged.
func DesktopEmulationOptions(
	gameMode *gamescope.Manager,
	retroArch sharedretroarch.Options,
) Options {
	launchEnv := func() []string { return linuxbase.DesktopSessionEnvOverrides(gameMode) }
	retroArch.LaunchEnv = launchEnv
	options := NewOptions("", retroArch)
	options.LaunchEnv = launchEnv
	return options
}

// EnsureRetroArchNetworkConfig writes the shared network-command overlay.
func EnsureRetroArchNetworkConfig(path string) error {
	if err := sharedretroarch.EnsureNetworkCommandConfig(nil, path); err != nil {
		return fmt.Errorf("write RetroArch network config: %w", err)
	}
	return nil
}

func retroArchAvailable(options *Options) bool {
	if options == nil || options.RetroArch == nil || len(options.RetroArch.Exec) == 0 {
		return false
	}
	executable := options.RetroArch.Exec[0]
	if executable == "flatpak" {
		return options.IsFlatpakInstalled(RetroArchFlatpakID)
	}
	if filepath.IsAbs(executable) {
		info, err := os.Stat(executable)
		return err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0
	}
	_, err := options.LookPath(executable)
	return err == nil
}

func defaultRetroArchLaunchers(options *Options) []platforms.Launcher {
	cores := sharedretroarch.CoreLaunches(sharedretroarch.ProfileDesktop)
	result := make([]platforms.Launcher, 0, len(cores))
	for i := range cores {
		launcher := sharedretroarch.NewLauncher(*options.RetroArch, cores[i])
		launcher.Groups = append(launcher.Groups, platformshared.LauncherGroupNative)
		wrapGameMode(options, &launcher)
		result = append(result, launcher)
	}
	return result
}

// AttachPlainESDEScanners enriches filesystem results from explicit index roots
// using standard ~/ES-DE/gamelists metadata. It never adds or scans roots.
//
//nolint:gocritic // Value API owns a copy, which normalize fills in.
func AttachPlainESDEScanners(cfg *config.Instance, options Options, catalog []platforms.Launcher) {
	options.normalize()
	configurePlainESDEScanners(cfg, &options, catalog)
}

// AttachPlainESDEScannersForRoots is AttachPlainESDEScanners for the roots a
// platform indexes, which can be a default ROM folder when no index roots are
// configured.
//
//nolint:gocritic // Value API owns a copy, which normalize fills in.
func AttachPlainESDEScannersForRoots(
	cfg *config.Instance,
	options Options,
	catalog []platforms.Launcher,
	roots []string,
) {
	options.normalize()
	attachPlainESDEScannersToRoots(cfg, &options, catalog, roots)
}

func configurePlainESDEScanners(cfg *config.Instance, options *Options, catalog []platforms.Launcher) {
	if cfg == nil {
		return
	}
	attachPlainESDEScannersToRoots(cfg, options, catalog, cfg.IndexRoots())
}

func attachPlainESDEScannersToRoots(
	cfg *config.Instance,
	options *Options,
	catalog []platforms.Launcher,
	roots []string,
) {
	if cfg == nil || len(roots) == 0 {
		return
	}
	gamelistsPath := filepath.Join(options.HomeDir, "ES-DE", "gamelists")
	if !directoryExists(gamelistsPath) {
		return
	}
	esde.AttachGamelistScanners(catalog, roots, gamelistsPath)
}

func directoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

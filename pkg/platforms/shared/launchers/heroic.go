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

package launchers

import (
	"context"
	"fmt"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
)

const (
	// Run Heroic's supported no-GUI entrypoint as the Flatpak command so its
	// lifetime represents this launch, never an unrelated resident Heroic GUI.
	heroicFlatpakMonitor = `exec /app/bin/heroic-run --no-gui "$1"`
)

// NewHeroicLauncher creates a configurable Heroic Games Launcher.
func NewHeroicLauncher(opts HeroicOptions) platforms.Launcher {
	resolve := newApplicationResolver("heroic", FlatpakHeroicID, applicationResolverOptions{
		lookPath: opts.lookPath, isFlatpakInstalled: opts.isFlatpakInstalled, checkFlatpak: opts.CheckFlatpak,
	})
	buildCommand := func(path string) (*platforms.LaunchCommand, error) {
		launchURL, err := HeroicLaunchURL(path)
		if err != nil {
			return nil, err
		}
		installation, err := resolve()
		if err != nil {
			return nil, err
		}
		if installation.flatpak {
			installation.argsPrefix = []string{
				"run", "--die-with-parent", "--command=sh", FlatpakHeroicID,
			}
			return buildApplicationCommand(
				installation, []string{"-c", heroicFlatpakMonitor, "zaparoo-heroic", launchURL}, opts.launchEnv,
			), nil
		}
		return buildApplicationCommand(installation, []string{"--no-gui", launchURL}, opts.launchEnv), nil
	}

	return platforms.Launcher{
		ID: "Heroic", SystemID: systemdefs.SystemPC, Schemes: []string{shared.SchemeHeroic},
		Test:      shared.SchemeIDTest(shared.SchemeHeroic),
		Lifecycle: platforms.LifecycleBlocking,
		Availability: func(*config.Instance) error {
			_, err := resolve()
			return err
		},
		BuildLaunchCommand: func(
			_ *config.Instance, path string, _ *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return buildCommand(path)
		},
		Scanner: func(
			_ context.Context,
			_ *config.Instance,
			_ string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			if _, err := resolve(); err != nil {
				return results, nil //nolint:nilerr // An uninstalled optional launcher contributes no media.
			}
			storeCacheDir, found := FindHeroicStoreCache(opts.CheckFlatpak)
			if !found {
				return results, nil
			}
			heroicResults, err := ScanHeroicGames(storeCacheDir)
			if err != nil {
				return results, fmt.Errorf("scan Heroic games: %w", err)
			}
			return append(results, heroicResults...), nil
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			command, err := buildCommand(path)
			if err != nil {
				return nil, err
			}
			process, err := startTrackedApplicationCommand(command)
			if err != nil {
				return nil, fmt.Errorf("start Heroic Games Launcher: %w", err)
			}
			return process, nil
		},
	}
}

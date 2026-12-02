//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package launchers

import (
	"fmt"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

//nolint:govet // Test hooks keep resolver configuration grouped.
type moonlightOptions struct {
	resolver  applicationResolverOptions
	launchEnv func() []string
}

// NewMoonlightLauncher creates a launcher for bounded .moonlight target files.
// Targets may be JSON ({"host":"host","app":"app"}) or two lines containing host and app.
func NewMoonlightLauncher() platforms.Launcher {
	return buildMoonlightLauncher(moonlightOptions{
		resolver: applicationResolverOptions{checkFlatpak: true},
	})
}

func buildMoonlightLauncher(options moonlightOptions) platforms.Launcher {
	resolve := newApplicationResolver("moonlight", FlatpakMoonlightID, options.resolver)
	buildCommand := func(path string) (*platforms.LaunchCommand, error) {
		args, err := MoonlightStreamArgs(path)
		if err != nil {
			return nil, err
		}
		installation, err := resolve()
		if err != nil {
			return nil, err
		}
		return buildApplicationCommand(
			withFlatpakDieWithParent(installation),
			args, options.launchEnv,
		), nil
	}

	return platforms.Launcher{
		ID: "Moonlight", SystemID: systemdefs.SystemPC,
		Folders: []string{"moonlight"}, Extensions: []string{".moonlight"},
		Lifecycle: platforms.LifecycleBlocking, AllowListOnly: true,
		Availability: func(*config.Instance) error {
			_, err := resolve()
			return err
		},
		BuildLaunchCommand: func(
			_ *config.Instance, path string, _ *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return buildCommand(path)
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			command, err := buildCommand(path)
			if err != nil {
				return nil, err
			}
			process, err := startTrackedApplicationCommand(command)
			if err != nil {
				return nil, fmt.Errorf("start Moonlight stream: %w", err)
			}
			return process, nil
		},
	}
}

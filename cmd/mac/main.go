//go:build darwin

/*
Zaparoo Core
Copyright (C) 2023 Gareth Jones
Copyright (C) 2023, 2024 Callan Barrett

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

package main

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"

	"github.com/ZaparooProject/zaparoo-core/v2/internal/telemetry"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/cli"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/macapp"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mac"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/restart"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/systray"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/tui"
	"github.com/rs/zerolog/log"
)

//go:embed app/systrayicon.png
var systrayIcon []byte

func main() {
	if err := run(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		os.Exit(1)
	}
}

// macDefaults turns on connection encryption for new installs and, because
// Service.Encryption is a pointer, for existing configs that never wrote the
// key. macOS is not a legacy platform, so with encryption off a remote client
// can only connect with an API key; pairing needs encryption on.
func macDefaults() config.Values {
	defaults := config.BaseDefaults
	enabled := true
	defaults.Service.Encryption = &enabled
	return defaults
}

func run() error {
	defer telemetry.Close()
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			_, _ = fmt.Fprintf(os.Stderr, "Panic: %v\n%s\n", r, stack)
			log.Error().
				Interface("panic", r).
				Bytes("stack", stack).
				Msg("recovered from panic")
			telemetry.Flush()
			os.Exit(1)
		}
	}()

	if os.Geteuid() == 0 {
		return errors.New("zaparoo cannot be run as root")
	}

	pl := &mac.Platform{}

	// Finder and launchd start the app bundle with no arguments of ours, and
	// that has to mean the tray rather than a TUI with no terminal to draw in.
	os.Args = append(os.Args[:1], macapp.UserArgs(os.Args[1:])...)
	exe := executablePath()
	bundle, inBundle := macapp.BundlePath(exe)
	bundleDefault := inBundle && len(os.Args) == 1

	flags := cli.SetupFlags()

	daemonMode := flag.Bool(
		"daemon",
		false,
		"run service in foreground with no UI",
	)
	guiMode := flag.Bool(
		"gui",
		false,
		"run service as daemon with GUI",
	)

	flags.Pre(pl)
	if bundleDefault {
		*guiMode = true
	}

	var logWriters []io.Writer
	if *daemonMode || *guiMode {
		logWriters = []io.Writer{os.Stderr}
	}

	cfg := cli.Setup(
		pl,
		macDefaults(),
		logWriters,
	)

	flags.Post(cfg, pl)

	var svcResult *service.StartResult
	if !client.IsServiceRunning(cfg) {
		log.Info().Msg("starting new service instance")
		var err error
		svcResult, err = service.Start(pl, cfg)
		if err != nil {
			// The previous version is back on disk, but this process is still the
			// image that failed and nothing here would start the restored one.
			if errors.Is(err, updater.ErrRolledBack) {
				return fmt.Errorf("restarting after update rollback: %w", restart.ExecAfterRollback(err))
			}

			// A taken API port and a database newer than this build were already
			// logged at Warn where they happened.
			if !api.IsAddrInUse(err) && !errors.Is(err, database.ErrSchemaAhead) {
				log.Error().Msgf("error starting service: %s", err)
			}
			return fmt.Errorf("error starting service: %w", err)
		}
	} else {
		log.Info().
			Int("port", cfg.APIPort()).
			Msg("connecting to existing service instance")
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

	exit := make(chan bool, 1)

	var (
		svcDone          <-chan struct{}
		restartRequested func() bool
	)
	if svcResult != nil {
		svcDone = svcResult.Done
		restartRequested = svcResult.RestartRequested
	}

	// The tray and the TUI each own the main thread until the user closes them,
	// so the service is watched alongside whichever one is running rather than
	// after it. Each mode passes the call that ends its own loop.
	var restarting <-chan bool

	// Handle application modes
	switch {
	case *daemonMode:
		log.Info().Msg("started in daemon mode")
		// Nothing to end here, so this blocks below on its own.
		restarting = restart.WaitForShutdown(sigs, exit, svcDone, restartRequested, nil)
	case *guiMode:
		restarting = restart.WaitForShutdown(sigs, exit, svcDone, restartRequested, systray.Quit)
		var opts systray.Options
		if inBundle {
			opts.LoginItem = loginItem(pl, exe, bundle)
		}
		systray.RunWithOptions(cfg, pl, systrayIcon, func(string) {}, func() {
			exit <- true
		}, opts)
	default:
		// default to showing the TUI
		app, err := tui.BuildMain(
			cfg, pl,
			func() bool { return client.IsServiceRunning(cfg) },
			filepath.Join(os.Getenv("HOME"), "Desktop", "core.log"),
			"desktop",
		)
		if err != nil {
			warnTUIUnavailable(err)
			restarting = restart.WaitForShutdown(sigs, exit, svcDone, restartRequested, nil)
			break
		}

		restarting = restart.WaitForShutdown(sigs, exit, svcDone, restartRequested, app.Stop)
		err = app.Run()
		if err != nil {
			// The shutdown watcher is already running, so keep the service
			// up headless until it is signalled.
			warnTUIUnavailable(err)
			break
		}

		exit <- true
	}

	if <-restarting {
		// The service already stopped itself on the way to being replaced.
		// Exec replaces this process on success, so it only ever returns to
		// report a failure.
		return fmt.Errorf("failed to re-exec for restart: %w", restart.Exec())
	}
	if svcResult != nil {
		if err := svcResult.Stop(); err != nil {
			log.Error().Msgf("error stopping service: %s", err)
		}
	}

	return nil
}

// executablePath is this process's executable with symlinks resolved, or ""
// if it cannot be found.
func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

// loginItem returns the tray's "Start at Login" toggle for the bundle Core is
// running from, turning it on the first time an installed bundle runs. A
// bundle run from a disk image, Downloads or an App Translocation copy gets no
// toggle, so trying the app out never leaves an agent pointing at a path that
// is about to disappear.
func loginItem(pl *mac.Platform, exe, bundle string) systray.LoginToggle {
	item, err := macapp.NewLoginItem(exe, helpers.DataDir(pl))
	if err != nil {
		log.Warn().Err(err).Msg("start at login unavailable")
		return nil
	}
	if !macapp.IsInstalled(bundle, item.Home) {
		log.Info().Str("bundle", bundle).Msg("start at login needs the app in an Applications folder")
		return nil
	}
	if err := item.Sync(); err != nil {
		log.Warn().Err(err).Msg("failed to set up start at login")
	}
	return item
}

// warnTUIUnavailable reports a TUI that could not start, typically because
// there is no terminal (no tty or TERM). The service keeps running headless,
// so this is not a fault.
func warnTUIUnavailable(err error) {
	log.Warn().Err(err).Msg("TUI unavailable, running headless")
	_, _ = fmt.Fprintf(os.Stderr, "TUI unavailable (%s), running headless. Press Ctrl+C to stop.\n", err)
}

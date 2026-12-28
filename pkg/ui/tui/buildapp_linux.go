//go:build linux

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

package tui

import (
	"errors"
	"fmt"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/consolefont"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

func tryRunApp(
	app *tview.Application,
	builder func() (*tview.Application, error),
) error {
	if runErr := app.Run(); runErr != nil {
		appTty2, err := builder()
		if err != nil {
			return errors.Join(runErr, err)
		}

		ttyPath := fallbackTTYPath()

		tty, err := tcell.NewDevTtyFromDev(ttyPath)
		if err != nil {
			return errors.Join(runErr, fmt.Errorf("failed to create tty from device %s: %w", ttyPath, err))
		}

		screen, err := tcell.NewTerminfoScreenFromTty(tty)
		if err != nil {
			return errors.Join(runErr, fmt.Errorf("failed to create screen from tty: %w", err))
		}

		appTty2.SetScreen(screen)

		if err := appTty2.Run(); err != nil {
			return errors.Join(runErr, fmt.Errorf("failed to run TUI application: %w", err))
		}
	}
	return nil
}

// fallbackTTYPath is the console tryRunApp draws on when it cannot use the
// controlling terminal.
func fallbackTTYPath() string {
	if os.Getenv("ZAPAROO_RUN_SCRIPT") == "2" {
		log.Debug().Msg("alternate tty for widgets from zapscript")
		return "/dev/tty4"
	}
	return "/dev/tty2"
}

// ScreenGlyphs says which characters the screen tryRunApp draws on can draw:
// the controlling terminal, which tcell opens as /dev/tty, or the fallback
// console when there is none. It is nil, meaning unknown, when that screen is
// not a Linux text console, such as a terminal emulator.
func ScreenGlyphs() i18n.CanDraw {
	return screenGlyphsAt("/dev/tty", fallbackTTYPath())
}

func screenGlyphsAt(ctty, fallback string) i18n.CanDraw {
	//nolint:gosec // G304: ctty is the controlling terminal device
	f, err := os.OpenFile(ctty, os.O_RDONLY|unix.O_NOCTTY, 0)
	if err != nil {
		canDraw, _ := consolefont.DeviceGlyphs(fallback)
		return canDraw
	}
	defer func() { _ = f.Close() }()
	canDraw, _ := consolefont.Glyphs(f)
	return canDraw
}

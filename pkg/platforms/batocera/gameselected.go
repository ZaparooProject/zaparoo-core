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

package batocera

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const gameSelectedEvent = "game-selected"

// esScriptRoots are the folders EmulationStation runs event scripts from:
// the user's, its own and the one services such as the MultiScreens
// backglass and the DMD simulator link their hooks into at runtime.
var esScriptRoots = []string{
	ESConfigDir + "/scripts",
	"/usr/share/emulationstation/scripts",
	"/var/run/emulationstation/scripts",
}

// esSingleScriptExts are the extensions EmulationStation accepts for a
// script directly in a scripts folder, which it runs for every event.
var esSingleScriptExts = map[string]struct{}{
	".exe": {}, ".cmd": {}, ".bat": {}, ".ps1": {}, ".sh": {}, ".py": {},
}

// gameSelected fires EmulationStation's game-selected event for a game
// launched through its API. ES fires the event only when the user moves to
// a game in its UI, never for an API launch, so displays that follow it,
// such as the MultiScreens backglass and the DMD simulator, would keep
// showing the game picked before the launch.
type gameSelected struct {
	fs       afero.Fs
	caps     func() (map[string]any, error)
	gameName func(system, path string) (string, error)
	start    func(name string, args ...string) error
	roots    []string
}

func newGameSelected() *gameSelected {
	return &gameSelected{
		fs:       afero.NewOsFs(),
		roots:    esScriptRoots,
		caps:     esapi.APICaps,
		gameName: esapi.APIGameName,
		start: func(name string, args ...string) error {
			// ES leaves its event scripts running, so nothing cancels them.
			//nolint:gosec // G204: runs the scripts ES itself would run for this event
			return command.StartAndReap(exec.CommandContext(context.Background(), name, args...))
		},
	}
}

// afterLaunch fires the event in the background, so the launch never waits
// on ES or on a script.
func (g *gameSelected) afterLaunch(system, path string) {
	go g.fire(system, path)
}

// fire runs the game-selected scripts as EmulationStation does: each script
// in a game-selected folder with the system, path and name of the game, and
// each single script with the event name first.
func (g *gameSelected) fire(system, path string) {
	if system == "" {
		log.Debug().Str("path", path).Msg("no EmulationStation system for launched game, not firing game-selected")
		return
	}
	if caps, err := g.caps(); err != nil {
		log.Debug().Err(err).Msg("could not read EmulationStation capabilities")
	} else if fires, ok := caps[esapi.GameSelectedOnLaunchCap].(bool); ok && fires {
		log.Debug().Msg("EmulationStation fires game-selected on launch itself")
		return
	}

	name, err := g.gameName(system, path)
	if err != nil || name == "" {
		log.Debug().Err(err).Str("path", path).Msg("could not look up game name, using file name")
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	args := esScriptArgs(system, path, name)

	ran := 0
	for _, root := range g.roots {
		dir := filepath.Join(root, gameSelectedEvent)
		entries, err := afero.ReadDir(g.fs, dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			ran += g.run(filepath.Join(dir, entry.Name()), args...)
		}
	}
	for _, root := range g.roots {
		entries, err := afero.ReadDir(g.fs, root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			if _, ok := esSingleScriptExts[strings.ToLower(filepath.Ext(entry.Name()))]; !ok {
				continue
			}
			ran += g.run(filepath.Join(root, entry.Name()), append([]string{gameSelectedEvent}, args...)...)
		}
	}
	log.Debug().Str("system", system).Str("path", path).Int("scripts", ran).Msg("fired game-selected")
}

func (g *gameSelected) run(script string, args ...string) int {
	if err := g.start(script, args...); err != nil {
		log.Debug().Err(err).Str("script", script).Msg("failed to run game-selected script")
		return 0
	}
	return 1
}

// esScriptArgs prepares script arguments the way EmulationStation does: an
// empty argument ends the list, and double quotes are dropped.
func esScriptArgs(values ...string) []string {
	args := make([]string, 0, len(values))
	for _, v := range values {
		if v == "" {
			break
		}
		args = append(args, strings.ReplaceAll(v, `"`, ""))
	}
	return args
}

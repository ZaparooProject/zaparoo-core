//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package batocera

import (
	"errors"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	userScripts    = "/userdata/system/configs/emulationstation/scripts"
	runtimeScripts = "/var/run/emulationstation/scripts"
	gamePath       = "/userdata/roms/snes/Super Game (USA).sfc"
)

type gameSelectedRig struct {
	fs      afero.Fs
	capsErr error
	nameErr error
	g       *gameSelected
	caps    map[string]any
	name    string
	failing string
	ran     []string
}

func newGameSelectedRig(t *testing.T) *gameSelectedRig {
	t.Helper()
	r := &gameSelectedRig{
		fs:   afero.NewMemMapFs(),
		caps: map[string]any{"Version": "43u.1 2026/05/29 12:46", "SortName": false},
		name: "Super Game",
	}
	r.g = &gameSelected{
		fs:    r.fs,
		roots: []string{userScripts, "/usr/share/emulationstation/scripts", runtimeScripts},
		caps:  func() (map[string]any, error) { return r.caps, r.capsErr },
		gameName: func(system, path string) (string, error) {
			assert.Equal(t, "snes", system)
			assert.Equal(t, gamePath, path)
			return r.name, r.nameErr
		},
		start: func(name string, args ...string) error {
			if name == r.failing {
				return errors.New("exec format error")
			}
			r.ran = append(r.ran, name+" | "+strings.Join(args, " | "))
			return nil
		},
	}
	return r
}

func (r *gameSelectedRig) file(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, afero.WriteFile(r.fs, path, []byte("#!/bin/sh\n"), 0o755))
}

func TestGameSelected_RunsHooksLikeES(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/batocera-backglass.sh")
	r.file(t, runtimeScripts+"/game-selected/dmd-simulator.sh")
	r.file(t, userScripts+"/game-selected/marquee.sh")
	r.file(t, userScripts+"/events.sh")
	r.file(t, userScripts+"/notes.txt")
	r.file(t, runtimeScripts+"/game-start/dmd-simulator.sh")
	require.NoError(t, r.fs.MkdirAll(userScripts+"/game-selected/nested", 0o755))

	r.g.fire("snes", gamePath)

	assert.ElementsMatch(t, []string{
		userScripts + "/game-selected/marquee.sh | snes | " + gamePath + " | Super Game",
		runtimeScripts + "/game-selected/batocera-backglass.sh | snes | " + gamePath + " | Super Game",
		runtimeScripts + "/game-selected/dmd-simulator.sh | snes | " + gamePath + " | Super Game",
		userScripts + "/events.sh | game-selected | snes | " + gamePath + " | Super Game",
	}, r.ran)
}

func TestGameSelected_SkipsWhenESFiresItItself(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/batocera-backglass.sh")
	r.caps[esapi.GameSelectedOnLaunchCap] = true

	r.g.fire("snes", gamePath)

	assert.Empty(t, r.ran, "an ES that fires game-selected on launch must not see it twice")
}

func TestGameSelected_FiresWhenCapsUnreadable(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/batocera-backglass.sh")
	r.caps = nil
	r.capsErr = errors.New("connection refused")

	r.g.fire("snes", gamePath)

	assert.Len(t, r.ran, 1)
}

func TestGameSelected_FallsBackToFileName(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/batocera-backglass.sh")
	r.nameErr = errors.New("404")

	r.g.fire("snes", gamePath)

	require.Len(t, r.ran, 1)
	assert.True(t, strings.HasSuffix(r.ran[0], " | Super Game (USA)"), r.ran[0])
}

func TestGameSelected_FailedScriptDoesNotStopOthers(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/a-broken.sh")
	r.file(t, runtimeScripts+"/game-selected/b-backglass.sh")
	r.failing = runtimeScripts + "/game-selected/a-broken.sh"

	r.g.fire("snes", gamePath)

	require.Len(t, r.ran, 1)
	assert.True(t, strings.HasPrefix(r.ran[0], runtimeScripts+"/game-selected/b-backglass.sh"))
}

func TestGameSelected_NoSystemFiresNothing(t *testing.T) {
	t.Parallel()

	r := newGameSelectedRig(t)
	r.file(t, runtimeScripts+"/game-selected/batocera-backglass.sh")

	r.g.fire("", "/media/usb/game.sfc")

	assert.Empty(t, r.ran)
}

func TestESScriptArgs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"snes", "/roms/a.sfc", "Say Hi"},
		esScriptArgs("snes", "/roms/a.sfc", `Say "Hi"`))
	assert.Equal(t, []string{"snes"}, esScriptArgs("snes", "", "name"),
		"an empty argument ends the list")
}

func TestOptions_FiresGameSelectedAfterLaunch(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, Options().AfterLaunch)
}

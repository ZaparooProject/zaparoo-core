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

package zapscript

import (
	"runtime"
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readersEnv runs script's first command against readers holding cards.
func readersEnv(
	t *testing.T, script string, cards map[string]string,
) (env platforms.CmdEnv, queue chan *playlists.Playlist) {
	t.Helper()
	parsed, err := zapscript.NewParser(script).ParseScript()
	require.NoError(t, err)
	require.Len(t, parsed.Cmds, 1)
	queue = make(chan *playlists.Playlist, 1)
	env = platforms.CmdEnv{
		ServiceCtx: t.Context(),
		Cmd:        parsed.Cmds[0],
		Cfg:        &config.Instance{},
		Playlist:   playlists.PlaylistController{Queue: queue},
		ReaderCardText: func(ref string) (string, bool) {
			text, ok := cards[ref]
			return text, ok
		},
	}
	return env, queue
}

func TestCmdPlaylistPlay_ReadersSource(t *testing.T) {
	t.Parallel()

	env, queue := readersEnv(t, "**playlist.play:readers://slot1,slot2,slot3,slot4,slot5", map[string]string{
		"slot1": "**launch:/games/mslug.zip",
		"slot2": "",
		"slot3": "**launch:/games/kof98.zip",
		"slot4": "**launch:/games/mslug.zip",
		"slot5": "**launch:/games/garou.zip",
	})

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	pls := <-queue

	assert.Equal(t, "readers://slot1,slot2,slot3,slot4,slot5", pls.ID,
		"the readers list is one source even though ZapScript splits it on commas")
	assert.Equal(t, []string{"slot1", "slot2", "slot3", "slot4", "slot5"}, pls.Readers)
	assert.Equal(t, []playlists.PlaylistItem{
		{Name: "mslug", ZapScript: "**launch:/games/mslug.zip"},
		{Name: "kof98", ZapScript: "**launch:/games/kof98.zip"},
		{Name: "garou", ZapScript: "**launch:/games/garou.zip"},
	}, pls.Items, "listed order, empty slots skipped, a game in two slots listed once")
	assert.True(t, pls.Playing)
	assert.True(t, pls.Ephemeral, "the cards decide the items, so there is nothing to remember")
	assert.False(t, pls.Unsafe)
}

func TestCmdPlaylistLoad_ReadersSourceOpensEmpty(t *testing.T) {
	t.Parallel()

	env, queue := readersEnv(t, "**playlist.load:readers://slot1,slot2?advance=30s", nil)

	_, err := cmdPlaylistLoad(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	pls := <-queue
	assert.Empty(t, pls.Items, "a cabinet with every slot empty still opens its playlist")
	assert.Equal(t, []string{"slot1", "slot2"}, pls.Readers)
	assert.Equal(t, 30*time.Second, pls.Advance)
}

// Cards run with the trust of whoever opened the playlist, like any other
// playlist's items.
func TestCmdPlaylistPlay_ReadersSourceKeepsCallerTrust(t *testing.T) {
	t.Parallel()

	env, queue := readersEnv(t, "**playlist.play:readers://slot1", map[string]string{
		"slot1": "**launch:/games/mslug.zip",
	})
	env.Unsafe = true
	env.AllowedCommands = tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch)

	_, err := cmdPlaylistPlay(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	pls := <-queue
	assert.True(t, pls.Unsafe)
	assert.Equal(t, env.AllowedCommands, pls.AllowedCommands)
}

func TestCmdPlaylistPlay_ReadersSourceErrors(t *testing.T) {
	t.Parallel()

	env, queue := readersEnv(t, "**playlist.play:readers://", nil)
	_, err := cmdPlaylistPlay(newPlaylistTestPlatform(), env)
	require.Error(t, err)
	assert.Empty(t, queue)

	env, queue = readersEnv(t, "**playlist.play:readers://slot1", nil)
	env.ReaderCardText = nil
	_, err = cmdPlaylistPlay(newPlaylistTestPlatform(), env)
	require.Error(t, err)
	assert.Empty(t, queue)
}

func TestCmdRandom_ReadersSourcePicksAPresentCard(t *testing.T) {
	t.Parallel()

	env, queue := readersEnv(t, "**launch.random:readers://slot1,slot2", map[string]string{
		"slot2": "**launch:/games/kof98.zip",
	})

	_, err := cmdRandom(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	pls := <-queue
	require.Len(t, pls.Items, 1)
	assert.Equal(t, "**launch:/games/kof98.zip", pls.Items[0].ZapScript)
}

func TestCardItemName(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"**launch:/games/SNES/Super Metroid (USA).sfc": "Super Metroid (USA)",
		"/games/Genesis/Sonic.md":                      "Sonic",
		"**launch.title:SNES/Super Mario World":        "Super Mario World",
		"**launch:/games/a.zip||**echo:hi":             "",
		"**stop":                                       "",
		"**launch.random:SNES":                         "",
	}
	// A backslash separates the system on Windows only.
	if runtime.GOOS == "windows" {
		tests[`**launch.title:SNES\Super Mario World`] = "Super Mario World"
	} else {
		tests[`**launch.title:SNES\Super Mario World`] = ""
	}
	for script, want := range tests {
		assert.Equal(t, want, cardItemName(script), script)
	}
}

func TestCollectionSource(t *testing.T) {
	t.Parallel()

	assert.Empty(t, collectionSource(nil))
	assert.Equal(t, "deck://abc", collectionSource([]string{"deck://abc"}))
	assert.Equal(t, "/games/a.zip", collectionSource([]string{"/games/a.zip", "extra"}),
		"only a readers source rejoins its arguments")
	assert.Equal(t, "readers://a,b", collectionSource([]string{"readers://a", "b"}))
	assert.Equal(t, "READERS://a,b", collectionSource([]string{"READERS://a", "b"}))
}

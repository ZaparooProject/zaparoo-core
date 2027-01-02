//go:build !deadlock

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

// The test here runs in a synctest bubble, which cannot share a process with
// the deadlock build: the detector reuses its lock timers, so one made in a
// bubble crashes the next lock taken outside it. Logging alone takes such a
// lock.

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A remote operation cancels its context when the command returns, so the
// picker must not be tied to it.
func TestCmdPlaylistOpen_PickerOutlivesCommandContext(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
		commandCtx, endCommand := context.WithCancel(t.Context())
		defer endCommand()
		env := platforms.CmdEnv{
			ServiceCtx: commandCtx,
			UI:         ui,
			Cmd:        zapscript.Command{Name: "playlist.open"},
			Cfg:        &config.Instance{},
			Playlist: playlists.PlaylistController{
				Active: &playlists.Playlist{
					ID:    "test-playlist",
					Name:  "Test Playlist",
					Items: []playlists.PlaylistItem{{Name: "Item", ZapScript: "**test"}},
				},
				Queue: make(chan *playlists.Playlist, 1),
			},
		}

		_, err := cmdPlaylistOpen(newPlaylistTestPlatform(), env)
		require.NoError(t, err)
		require.Len(t, ui.State().Events, 1)

		endCommand()
		synctest.Wait()
		assert.Len(t, ui.State().Events, 1, "picker closed with the command that opened it")

		ui.Shutdown()
		synctest.Wait()
		assert.Empty(t, ui.State().Events)
	})
}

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

package service

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var testFrontendClient = api.ClientInfo{Name: "Zaparoo-Frontend", Version: "2.3.0", Local: true}

func newClientHooksTest(t *testing.T, toml string) (*clientHooks, *mocks.MockPlatform, *state.State) {
	t.Helper()
	testRoot := t.TempDir()
	cfg, err := testhelpers.NewTestConfig(nil, filepath.Join(testRoot, "config"))
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(toml))

	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("mock-platform").Maybe()
	pl.On("Settings").Return(platforms.Settings{DataDir: filepath.Join(testRoot, "data")}).Maybe()
	pl.On("LookupMapping", mock.Anything).Return("", false).Maybe()

	userDB := &testhelpers.MockUserDBI{}
	userDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	st, _ := state.NewState(pl, "test-boot-uuid")
	t.Cleanup(st.StopService)
	svc := &ServiceContext{
		Platform:      pl,
		Config:        cfg,
		State:         st,
		DB:            &database.Database{UserDB: userDB},
		PlaylistQueue: make(chan *playlists.Playlist, 1),
	}
	return newClientHooks(svc), pl, st
}

// drain runs every queued hook on the calling goroutine.
func (h *clientHooks) drain() {
	for {
		select {
		case run := <-h.runs:
			h.runOne(run)
		default:
			return
		}
	}
}

func TestClientHooksSeeTheClient(t *testing.T) {
	t.Parallel()

	hooks, pl, _ := newClientHooksTest(t, `[service]
on_client_connect = '**input.keyboard:{f1}?when=[[client.name == "Zaparoo-Frontend" && client.local]]'
on_client_disconnect = '**input.keyboard:{f2}?when=[[client.name == "Zaparoo-Frontend" && client.version == "2.3.0"]]'
`)
	pl.On("KeyboardPress", "{f1}").Return(nil).Once()
	pl.On("KeyboardPress", "{f2}").Return(nil).Once()

	hooks.ClientConnected(testFrontendClient)
	hooks.ClientConnected(api.ClientInfo{Name: "Zaparoo-Core", Version: "2.18.0", Local: true})
	hooks.ClientDisconnected(api.ClientInfo{Name: "Zaparoo-Core", Version: "2.18.0", Local: true})
	hooks.ClientDisconnected(testFrontendClient)
	hooks.drain()

	pl.AssertExpectations(t)
	pl.AssertNumberOfCalls(t, "KeyboardPress", 2)
}

func TestClientHooksRunInOrder(t *testing.T) {
	t.Parallel()

	hooks, pl, _ := newClientHooksTest(t, `[service]
on_client_connect = "**input.keyboard:{f1}"
on_client_disconnect = "**input.keyboard:{f2}"
`)
	var pressed []string
	pl.On("KeyboardPress", mock.Anything).Run(func(args mock.Arguments) {
		pressed = append(pressed, args.String(0))
	}).Return(nil)

	hooks.ClientConnected(testFrontendClient)
	hooks.ClientDisconnected(testFrontendClient)
	hooks.ClientConnected(testFrontendClient)
	hooks.drain()

	assert.Equal(t, []string{"{f1}", "{f2}", "{f1}"}, pressed)
}

func TestClientHooksQueueNothingUnconfigured(t *testing.T) {
	t.Parallel()

	hooks, _, _ := newClientHooksTest(t, "")
	hooks.ClientConnected(testFrontendClient)
	hooks.ClientDisconnected(testFrontendClient)
	assert.Empty(t, hooks.runs)
}

func TestClientHooksQueueNothingWhileStopping(t *testing.T) {
	t.Parallel()

	hooks, _, st := newClientHooksTest(t, `[service]
on_client_disconnect = "**input.keyboard:{f2}"
`)
	st.StopService()
	hooks.ClientDisconnected(testFrontendClient)
	assert.Empty(t, hooks.runs, "stopping closes every session; none of those is a client leaving")
}

func TestClientHooksDropRunsPastTheQueue(t *testing.T) {
	t.Parallel()

	hooks, _, _ := newClientHooksTest(t, `[service]
on_client_connect = "**input.keyboard:{f1}"
`)
	for range clientHookQueueSize + 1 {
		hooks.ClientConnected(testFrontendClient)
	}
	assert.Len(t, hooks.runs, clientHookQueueSize, "the API is never held up by a backlog")
}

func TestClientHooksWorkerStopsWithTheService(t *testing.T) {
	t.Parallel()

	hooks, _, st := newClientHooksTest(t, "")
	done := make(chan struct{})
	go func() {
		hooks.run(st.GetContext())
		close(done)
	}()
	st.StopService()
	<-done
}

// A client hook drives the background playlist the way any other run does,
// such as pausing the music when the Frontend goes away.
func TestClientHooksSeeTheBackgroundPlaylist(t *testing.T) {
	t.Parallel()

	hooks, _, st := newClientHooksTest(t, `[service]
on_client_disconnect = "**playlist.pause?slot=background"
`)
	music := playlists.NewPlaylist("music", "Music", []playlists.PlaylistItem{{ZapScript: "**echo:track"}})
	music.Slot = mediaslot.Background
	music.Playing = true
	st.SetBackgroundPlaylist(music)

	hooks.ClientDisconnected(testFrontendClient)
	hooks.drain()

	queue := hooks.svc.PlaylistQueue
	require.Len(t, queue, 1, "the pause reaches the playlist queue")
	paused := <-queue
	assert.Equal(t, "music", paused.ID)
	assert.Equal(t, mediaslot.Background, paused.Slot)
	assert.False(t, paused.Playing)
}

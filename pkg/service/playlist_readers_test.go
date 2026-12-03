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
	"context"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cabinetItems(scripts ...string) []playlists.PlaylistItem {
	items := make([]playlists.PlaylistItem, 0, len(scripts))
	for _, s := range scripts {
		items = append(items, playlists.PlaylistItem{ZapScript: s})
	}
	return items
}

func cabinetPlaylist(scripts ...string) *playlists.Playlist {
	pls := playlists.NewPlaylist("readers://slot1,slot2,slot3", "slot1, slot2, slot3", cabinetItems(scripts...))
	pls.Readers = []string{"slot1", "slot2", "slot3"}
	pls.Ephemeral = true
	return pls
}

func cabinetRefresh(active *playlists.Playlist, scripts ...string) *playlists.Playlist {
	return &playlists.Playlist{
		ID: active.ID, Name: active.Name, Items: cabinetItems(scripts...),
		Readers: active.Readers, Refresh: true,
	}
}

// Pulling a cartridge never stops the game running; the playlist moves on to
// the next card that is still there.
func TestHandlePlaylist_ReadersRefreshFollowsTheCurrentCard(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := cabinetPlaylist("**a", "**b", "**c")
	active.Index = 1
	active.Playing = true
	svc.State.SetActivePlaylist(active)

	// A card placed in an earlier slot moves the current card down a place.
	handlePlaylist(svc, cabinetRefresh(active, "**new", "**a", "**b", "**c"), nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, "**b", got.Current().ZapScript, "the current card stays current")
	assert.Equal(t, 2, got.Index)
	assert.True(t, got.Playing)

	// The current card is pulled: the index stays and names the next card.
	handlePlaylist(svc, cabinetRefresh(got, "**new", "**a", "**c"), nil)
	got = svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, "**c", got.Current().ZapScript)
	assert.True(t, got.Playing, "pulling a card does not stop the playlist")

	// The last card is the current one and is pulled: it falls back in range.
	handlePlaylist(svc, cabinetRefresh(got, "**new", "**a"), nil)
	got = svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, "**a", got.Current().ZapScript)
}

// Several cards lifted at once, the current one among them: the playlist
// moves to the first card after it that is still placed.
func TestHandlePlaylist_ReadersRefreshSkipsToTheNextPlacedCard(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := cabinetPlaylist("**a", "**b", "**c", "**d")
	active.Index = 1
	active.Playing = true
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, cabinetRefresh(active, "**c", "**d"), nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, "**c", got.Current().ZapScript)
	assert.Equal(t, 0, got.Index)
}

func TestHandlePlaylist_ReadersRefreshToEmptyStaysOpen(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := cabinetPlaylist("**a", "**b")
	active.Index = 1
	active.Playing = true
	active.Advance = time.Minute
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, cabinetRefresh(active), nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got, "a cabinet with every slot empty keeps its playlist open")
	assert.Empty(t, got.Items)
	assert.Equal(t, active.Readers, got.Readers)
	assert.Equal(t, time.Minute, got.Advance)
	assert.Empty(t, recorder.played)
	assert.Empty(t, recorder.stopped)

	// The next card placed fills it again from the top.
	handlePlaylist(svc, cabinetRefresh(got, "**c"), nil)
	got = svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, cabinetItems("**c"), got.Items)
	assert.Equal(t, 0, got.Index)
	assert.Empty(t, recorder.played, "a refresh never launches")
}

func TestHandlePlaylist_ShuffledReadersRefreshRefillsShuffled(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := playlists.SetShuffle(cabinetPlaylist("**a", "**b"), true)
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, cabinetRefresh(active), nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Empty(t, got.Items)
	assert.True(t, got.Shuffled, "emptying the slots keeps the shuffle setting")

	handlePlaylist(svc, cabinetRefresh(got, "**c", "**d"), nil)
	got = svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.True(t, got.Shuffled)
	assert.Equal(t, cabinetItems("**c", "**d"), got.Original)
	assert.ElementsMatch(t, cabinetItems("**c", "**d"), got.Items)
}

// A refresh names the readers it was built from, so it never lands on a
// playlist following other readers, or on one that follows none.
func TestHandlePlaylist_ReadersRefreshNeedsTheSameReaders(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := cabinetPlaylist("**a")
	svc.State.SetActivePlaylist(active)

	other := cabinetRefresh(active, "**x")
	other.Readers = []string{"slot9"}
	handlePlaylist(svc, other, nil)
	assert.Same(t, active, svc.State.GetActivePlaylist())

	plain := makeServicePlaylist()
	svc.State.SetActivePlaylist(plain)
	handlePlaylist(svc, &playlists.Playlist{
		ID: plain.ID, Refresh: true, Items: cabinetItems("**x"), Readers: []string{"slot1"},
	}, nil)
	assert.Same(t, plain, svc.State.GetActivePlaylist())
}

// Opening a readers playlist with nothing placed has nothing to launch: it
// waits for the device to idle when it rotates on idle, and is paused
// otherwise.
func TestHandlePlaylist_EmptyReadersPlaylistWaits(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	pls := playlists.Play(*cabinetPlaylist())
	handlePlaylist(svc, pls, nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.False(t, got.Playing)
	assert.False(t, got.Armed)

	svc = setupPlaylistTestEnv(t)
	idle := cabinetPlaylist()
	idle.Idle = time.Minute
	handlePlaylist(svc, playlists.Play(*idle), nil)
	got = svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.False(t, got.Playing)
	assert.True(t, got.Armed)
}

func newCabinetReader(readerID, path string) *mocks.MockReader {
	r := mocks.NewMockReader()
	r.On("ReaderID").Return(readerID).Maybe()
	r.On("Path").Return(path).Maybe()
	r.On("IDs").Return([]string{"pn532"}).Maybe()
	r.On("Metadata").Return(readers.DriverMetadata{ID: "pn532"}).Maybe()
	r.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	r.On("Close").Return(nil).Maybe()
	return r
}

func TestRefreshOpenReadersPlaylists_FollowsCardsByNameAndID(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	cfg, err := config.NewConfig(t.TempDir(), config.Values{Readers: config.Readers{
		Connect: []config.ReadersConnect{
			{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: config.ScanModeTrack, Name: "slot1"},
			{Driver: "pn532", Path: "/dev/ttyUSB1", ScanMode: config.ScanModeTrack, Name: "slot2"},
		},
	}})
	require.NoError(t, err)
	svc.Config = cfg
	svc.State.SetReader(newCabinetReader("pn532-aaaa", "/dev/ttyUSB0"))
	svc.State.SetReader(newCabinetReader("pn532-bbbb", "/dev/ttyUSB1"))
	svc.State.SetReader(newCabinetReader("pn532-cccc", "/dev/ttyUSB2"))

	active := playlists.NewPlaylist("readers://slot1,SLOT2,pn532-cccc", "slots", nil)
	active.Readers = []string{"slot1", "SLOT2", "pn532-cccc"}
	svc.State.SetActivePlaylist(active)

	// Nothing changed: no refresh.
	refreshOpenReadersPlaylists(context.Background(), svc)
	assert.Empty(t, svc.PlaylistQueue)

	now := time.Now()
	svc.State.SetReaderToken("pn532-cccc", &tokens.Token{UID: "3", Text: "**c", ReaderID: "pn532-cccc"}, now)
	svc.State.SetReaderToken("pn532-bbbb", &tokens.Token{UID: "2", Text: "**b", ReaderID: "pn532-bbbb"}, now)
	refreshOpenReadersPlaylists(context.Background(), svc)

	select {
	case queued := <-svc.PlaylistQueue:
		assert.True(t, queued.Refresh)
		assert.Equal(t, active.ID, queued.ID)
		assert.Equal(t, active.Readers, queued.Readers)
		assert.Equal(t, cabinetItems("**b", "**c"), queued.Items, "listed reader order, not scan order")
	default:
		t.Fatal("expected a refresh for the open readers playlist")
	}
}

func TestRefreshOpenReadersPlaylists_IgnoresOtherPlaylists(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.State.SetActivePlaylist(makeServicePlaylist())
	refreshOpenReadersPlaylists(context.Background(), svc)
	assert.Empty(t, svc.PlaylistQueue)
}

// An automatic move decided before a card was pulled must not start the
// pulled card or put it back in the list.
func TestRetargetReadersMove_FollowsTheCardsPlacedNow(t *testing.T) {
	t.Parallel()

	decided := cabinetPlaylist("**a", "**b", "**c")
	move := func(from, to int) *playlists.Playlist {
		m := *decided
		m.Index = to
		m.EngineStarted = true
		m.EngineFromIndex = from
		return &m
	}
	now := func(index int, scripts ...string) *playlists.Playlist {
		pls := cabinetPlaylist(scripts...)
		pls.Index = index
		return pls
	}

	// The target was pulled: the next card still placed is started instead.
	got := retargetReadersMove(now(0, "**a", "**c"), move(0, 1))
	require.NotNil(t, got)
	assert.Equal(t, "**c", got.Current().ZapScript)
	assert.Equal(t, 0, got.EngineFromIndex)
	assert.Equal(t, cabinetItems("**a", "**c"), got.Items, "the pulled card stays out")

	// A card placed ahead moved both items down a place.
	got = retargetReadersMove(now(1, "**new", "**a", "**b", "**c"), move(0, 1))
	require.NotNil(t, got)
	assert.Equal(t, "**b", got.Current().ZapScript)
	assert.Equal(t, 1, got.EngineFromIndex)

	// The card it moved from was pulled: the refresh already moved on, and the
	// move still stands from there.
	got = retargetReadersMove(now(0, "**b", "**c"), move(0, 1))
	require.NotNil(t, got)
	assert.Equal(t, "**b", got.Current().ZapScript)
	assert.Equal(t, 0, got.EngineFromIndex)

	// Every card is gone: there is nothing to move to.
	assert.Nil(t, retargetReadersMove(now(0), move(0, 1)))

	// Nothing changed, or the move is not automatic: it is left alone.
	unchanged := move(0, 1)
	assert.Same(t, unchanged, retargetReadersMove(now(0, "**a", "**b", "**c"), unchanged))
	manual := move(0, 1)
	manual.EngineStarted = false
	assert.Same(t, manual, retargetReadersMove(now(0, "**a", "**c"), manual))
}

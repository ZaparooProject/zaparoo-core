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
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func setupPlaylistTestEnv(t *testing.T) *ServiceContext {
	t.Helper()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("ReturnToMenu").Return(nil).Maybe()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false).Maybe()

	cfg := &config.Instance{}

	st, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() {
		st.StopService()
		for {
			select {
			case <-ns:
			default:
				return
			}
		}
	})

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	mockUserDB.On("GetSupportedZapLinkHosts").Return([]string{}, nil).Maybe()

	return &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  &database.Database{UserDB: mockUserDB},
		LaunchSoftwareQueue: make(chan softwareTokenUpdate, 10),
		PlaylistQueue:       make(chan *playlists.Playlist, 10),
		BackgroundWG:        &sync.WaitGroup{},
	}
}

func makeServicePlaylist() *playlists.Playlist {
	items := []playlists.PlaylistItem{
		{Name: "Item 1", ZapScript: "**test1"},
		{Name: "Item 2", ZapScript: "**test2"},
		{Name: "Item 3", ZapScript: "**test3"},
	}
	return playlists.NewPlaylist("id", "name", items)
}

type servicePlaybackRecorder struct {
	states  map[string]audio.PlaybackState
	played  []string
	stopped []string
	paused  []string
	resumed []string
}

func (r *servicePlaybackRecorder) Play(slot, _ string, _ audio.PlaybackOptions) error {
	r.played = append(r.played, slot)
	return nil
}

func (r *servicePlaybackRecorder) Stop(slot string) error {
	r.stopped = append(r.stopped, slot)
	return nil
}

func (r *servicePlaybackRecorder) Pause(slot string) error {
	r.paused = append(r.paused, slot)
	return nil
}

func (r *servicePlaybackRecorder) Resume(slot string) error {
	r.resumed = append(r.resumed, slot)
	return nil
}

func (*servicePlaybackRecorder) TogglePause(string) error {
	return nil
}

func (*servicePlaybackRecorder) SkipTrack(string, int) error { return nil }

func (*servicePlaybackRecorder) Seek(string, time.Duration) error {
	return nil
}

func (*servicePlaybackRecorder) SetVolume(string, float64) error {
	return nil
}

func (r *servicePlaybackRecorder) State(slot string) audio.PlaybackState {
	if r.states == nil {
		return audio.PlaybackState{}
	}
	return r.states[slot]
}

func TestRunTokenZapScript_ClearsPlaylistOnMediaChange(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)

	plq := make(chan *playlists.Playlist, 10)
	plsc := playlists.PlaylistController{Queue: plq}

	token := tokens.Token{
		Text:     "**launch.system:menu",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	select {
	case pls := <-plq:
		assert.Nil(t, pls, "playlist queue should receive nil to clear the active playlist")
	case <-time.After(time.Second):
		t.Fatal("expected nil on playlist queue but nothing was sent")
	}
}

func TestRunTokenZapScript_ReturnsWhenPlaylistClearBlockedByShutdown(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false).Maybe()

	cfg := &config.Instance{}
	st, ns := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() {
		st.StopService()
		for {
			select {
			case <-ns:
			default:
				return
			}
		}
	})
	mockPlatform.On("ReturnToMenu").Run(func(mock.Arguments) {
		st.StopService()
	}).Return(nil)

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	mockUserDB.On("GetSupportedZapLinkHosts").Return([]string{}, nil).Maybe()
	svc := &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  &database.Database{UserDB: mockUserDB},
		LaunchSoftwareQueue: make(chan softwareTokenUpdate, 10),
	}

	plq := make(chan *playlists.Playlist)
	plsc := playlists.PlaylistController{Queue: plq}
	token := tokens.Token{
		Text:     "**launch.system:menu",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)

	require.ErrorContains(t, err, "service shutting down")
	select {
	case pls := <-plq:
		t.Fatalf("playlist queue should remain blocked during shutdown, got: %v", pls)
	default:
	}
}

func TestRunTokenZapScript_ReturnsWhenPlaylistClearBlockedByExecutionContext(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)
	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	launchStarted := make(chan struct{})
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Run(func(mock.Arguments) { close(launchStarted) }).Return(nil).Once()

	runCtx, cancel := context.WithCancel(context.Background())
	playlistQueue := make(chan *playlists.Playlist)
	result := make(chan error, 1)
	go func() {
		result <- runTokenZapScriptWithContext(runCtx, svc, tokens.Token{
			Text: "**launch:" + path, ScanTime: time.Now(),
		}, playlists.PlaylistController{Queue: playlistQueue}, nil, false)
	}()
	<-launchStarted
	cancel()

	err := <-result

	require.ErrorIs(t, err, context.Canceled)
	select {
	case playlist := <-playlistQueue:
		t.Fatalf("playlist update escaped expired execution context: %v", playlist)
	default:
	}
}

func TestRunTokenZapScript_ReturnsWhenSoftwareTokenBlockedByExecutionContext(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)
	const readerID = "mock-removable-reader"
	mockReader := mocks.NewMockReader()
	mockReader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	mockReader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	mockReader.On("Path").Return(filepath.Join(string(filepath.Separator), "dev", "mock-device")).Maybe()
	mockReader.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	mockReader.On("ReaderID").Return(readerID).Maybe()
	svc.State.SetReader(mockReader)
	svc.LaunchSoftwareQueue = make(chan softwareTokenUpdate)

	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Return(nil).Once()
	runCtx, cancel := context.WithCancel(context.Background())
	playlistQueue := make(chan *playlists.Playlist)
	playlistCleared := make(chan struct{})
	go func() {
		<-playlistQueue
		cancel()
		close(playlistCleared)
	}()

	err := runTokenZapScriptWithContext(runCtx, svc, tokens.Token{
		Text: "**launch:" + path, ScanTime: time.Now(), ReaderID: readerID,
	}, playlists.PlaylistController{Queue: playlistQueue}, nil, false)

	require.ErrorIs(t, err, context.Canceled)
	<-playlistCleared
	select {
	case token := <-svc.LaunchSoftwareQueue:
		t.Fatalf("software token update escaped expired execution context: %v", token)
	default:
	}
}

func TestRunTokenZapScript_SkipsPlaylistClearForPlaylistSource(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)

	plq := make(chan *playlists.Playlist, 10)
	plsc := playlists.PlaylistController{Queue: plq}

	token := tokens.Token{
		Text:     "**launch.system:menu",
		ScanTime: time.Now(),
		Source:   tokens.SourcePlaylist,
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	select {
	case pls := <-plq:
		t.Fatalf("playlist queue should NOT receive anything for playlist-sourced tokens, got: %v", pls)
	case <-time.After(100 * time.Millisecond):
		// expected: nothing sent
	}
}

func TestRunTokenZapScript_NoPlaylistClearForNonMediaCommand(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.Platform.(*mocks.MockPlatform).On("KeyboardPress", "{f2}").Return(nil)

	plq := make(chan *playlists.Playlist, 10)
	plsc := playlists.PlaylistController{Queue: plq}

	token := tokens.Token{
		Text:     "**input.keyboard:{f2}",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	select {
	case pls := <-plq:
		t.Fatalf("playlist queue should NOT receive anything for non-media commands, got: %v", pls)
	case <-time.After(100 * time.Millisecond):
		// expected: nothing sent
	}
}

// TestLaunchPlaylistMedia_DisabledRunZapScriptDoesNotPlayFailSoundOrRecordFailure
// pins that a disabled "run ZapScript" setting is treated as the prior
// silent-no-op success, not a launch failure: runTokenZapScriptWithContext
// returns state.ErrRunZapScriptDisabled (rather than nil) so remote
// operations can report a distinct "disabled" result, but that must not
// leak into physical/playlist launches as a fail sound plus a failed
// history entry.
func TestLaunchPlaylistMedia_DisabledRunZapScriptDoesNotPlayFailSoundOrRecordFailure(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.Config.SetAudioFeedback(true)
	svc.State.SetRunZapScript(false)

	mockUserDB, ok := svc.DB.UserDB.(*testhelpers.MockUserDBI)
	require.True(t, ok)
	var recorded *database.HistoryEntry
	mockUserDB.On("AddHistory", mock.Anything).Run(func(args mock.Arguments) {
		recorded, ok = args.Get(0).(*database.HistoryEntry)
		require.True(t, ok)
	}).Return(nil).Once()

	mockPlayer := mocks.NewMockPlayer()

	launchPlaylistMedia(svc, makeServicePlaylist(), mockPlayer)

	require.NotNil(t, recorded)
	assert.True(t, recorded.Success, "a disabled RunZapScript setting must record success, not a failure")
	mockPlayer.AssertNotCalled(t, "PlayBytes", mock.Anything)
	mockPlayer.AssertNotCalled(t, "PlayFile", mock.Anything)
	mockUserDB.AssertExpectations(t)
}

// TestLaunchPlaylistMedia_UntrustedPlaylistRefusesInput pins that an item of
// an untrusted playlist runs as an untrusted token: a command that drives
// input is refused and recorded as a failed launch.
func TestLaunchPlaylistMedia_UntrustedPlaylistRefusesInput(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.State.SetRunZapScript(true)
	mockUserDB, ok := svc.DB.UserDB.(*testhelpers.MockUserDBI)
	require.True(t, ok)
	var recorded *database.HistoryEntry
	mockUserDB.On("AddHistory", mock.Anything).Run(func(args mock.Arguments) {
		recorded, ok = args.Get(0).(*database.HistoryEntry)
		require.True(t, ok)
	}).Return(nil).Once()

	pls := playlists.NewPlaylist("ZON-shared", "Shared", []playlists.PlaylistItem{{ZapScript: "**input.keyboard:a"}})
	pls.Unsafe = true
	launchPlaylistMedia(svc, pls, mocks.NewMockPlayer())

	require.NotNil(t, recorded)
	assert.False(t, recorded.Success, "input from an untrusted playlist is refused")
	mockUserDB.AssertExpectations(t)
}

// TestLaunchPlaylistMedia_NestedPlaylistStaysUntrusted pins that a playlist
// opened by an item of an untrusted playlist is untrusted too, so nesting is
// not a way for a fetched script to reach input and program commands.
func TestLaunchPlaylistMedia_NestedPlaylistStaysUntrusted(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.State.SetRunZapScript(true)
	mockUserDB, ok := svc.DB.UserDB.(*testhelpers.MockUserDBI)
	require.True(t, ok)
	mockUserDB.On("AddHistory", mock.Anything).Return(nil).Once()

	nested := `**playlist.load:{"id":"ZON-nested","name":"Nested",` +
		`"items":[{"name":"A","zapscript":"**input.keyboard:a"}]}`
	outer := playlists.NewPlaylist("ZON-outer", "Outer", []playlists.PlaylistItem{{ZapScript: nested}})
	outer.Unsafe = true

	done := make(chan struct{})
	go func() {
		defer close(done)
		launchPlaylistMedia(svc, outer, mocks.NewMockPlayer())
	}()

	select {
	case got := <-svc.PlaylistQueue:
		require.NotNil(t, got)
		assert.Equal(t, "ZON-nested", got.ID)
		assert.True(t, got.Unsafe, "a playlist nested in an untrusted playlist stays untrusted")
	case <-time.After(5 * time.Second):
		t.Fatal("timeout: expected the nested playlist on the queue")
	}
	<-done
}

// TestHandlePlaylist_RefreshKeepsUnsafe pins that an open playlist keeps its
// own trust across an in-place refresh. A shared deck edited elsewhere is
// refreshed while it plays, and the refresh carries no trust of its own, so
// the items must stay untrusted afterwards.
func TestHandlePlaylist_RefreshKeepsUnsafe(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.PlaybackManager = &servicePlaybackRecorder{}
	active := makeServicePlaylist()
	active.Unsafe = true
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, &playlists.Playlist{
		ID: active.ID, Name: "renamed", Refresh: true,
		Items: []playlists.PlaylistItem{{Name: "Item 9", ZapScript: "**test9"}},
	}, nil)

	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.True(t, got.Unsafe, "a refresh must not make an untrusted playlist trusted")
}

func TestHandlePlaylist_RefreshKeepsPositionAndPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := makeServicePlaylist()
	active.Index = 1
	active.Playing = true
	active.LoopOne = true
	svc.State.SetActivePlaylist(active)

	refresh := &playlists.Playlist{
		ID: active.ID, Name: "renamed", Refresh: true, Loop: true,
		Items: []playlists.PlaylistItem{
			{Name: "Item 1", ZapScript: "**test1"},
			{Name: "Item 2", ZapScript: "**test2"},
			{Name: "Item 4", ZapScript: "**test4"},
		},
	}
	handlePlaylist(svc, refresh, nil)

	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.NotSame(t, active, got, "the active playlist is replaced")
	assert.Equal(t, "renamed", got.Name)
	assert.Len(t, got.Items, 3)
	assert.Equal(t, "**test4", got.Items[2].ZapScript)
	assert.Equal(t, 1, got.Index, "the position is kept")
	assert.True(t, got.Playing, "playback state is kept")
	assert.True(t, got.LoopOne, "the open playlist's repeat is kept")
	assert.False(t, got.Loop, "a refresh never changes the repeat")
	assert.Empty(t, recorder.played, "a refresh never launches")
}

func TestHandlePlaylist_RefreshReshufflesKeepingCurrentItem(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := playlists.SetShuffle(makeServicePlaylist(), true)
	active = playlists.Goto(*active, 1)
	current := active.Current()
	svc.State.SetActivePlaylist(active)

	newItems := []playlists.PlaylistItem{
		{Name: "Item 5", ZapScript: "**test5"},
		current,
		{Name: "Item 6", ZapScript: "**test6"},
	}
	handlePlaylist(svc, &playlists.Playlist{ID: active.ID, Refresh: true, Items: newItems}, nil)

	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.True(t, got.Shuffled)
	assert.Equal(t, current, got.Current(), "the current item stays current")
	assert.Equal(t, newItems, got.Original, "the refreshed items are the new load order")
	assert.ElementsMatch(t, newItems, got.Items)
	assert.Empty(t, recorder.played)
}

func TestHandlePlaylist_ModeChange(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := makeServicePlaylist()
	active.Index = 1
	active.Playing = true
	active.Slot = mediaslot.Background
	svc.State.SetBackgroundPlaylist(active)
	current := active.Current()

	repeat := playlists.RepeatOne
	handlePlaylist(svc, &playlists.Playlist{
		Slot: mediaslot.Background, ModeChange: true, ShuffleSet: true, Shuffle: true, Repeat: &repeat,
	}, nil)

	got := svc.State.GetBackgroundPlaylist()
	require.NotNil(t, got)
	assert.NotSame(t, active, got)
	assert.Equal(t, active.ID, got.ID, "the open playlist is changed, not replaced")
	assert.True(t, got.Shuffled)
	assert.True(t, got.LoopOne)
	assert.Equal(t, current, got.Current())
	assert.True(t, got.Playing, "playback is kept")
	assert.False(t, got.ModeChange, "the update's own flags are not stored")
	assert.Nil(t, got.Repeat)
	assert.Empty(t, recorder.played, "a mode change never launches")
	assert.Empty(t, recorder.stopped)
	assert.Nil(t, svc.State.GetActivePlaylist(), "the other slot is untouched")

	off := playlists.RepeatNone
	handlePlaylist(svc, &playlists.Playlist{
		Slot: mediaslot.Background, ModeChange: true, ShuffleSet: true, Shuffle: false, Repeat: &off,
	}, nil)
	got = svc.State.GetBackgroundPlaylist()
	assert.False(t, got.Shuffled)
	assert.False(t, got.LoopOne)
	assert.Equal(t, active.Items, got.Items, "the load order is back")
	assert.Equal(t, current, got.Current())
}

func TestHandlePlaylist_ModeChangeWithNothingOpenIsIgnored(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	handlePlaylist(svc, &playlists.Playlist{ModeChange: true, ShuffleSet: true, Shuffle: true}, nil)
	assert.Nil(t, svc.State.GetActivePlaylist(), "a mode change never opens a playlist")

	bad := "sometimes"
	active := makeServicePlaylist()
	svc.State.SetActivePlaylist(active)
	handlePlaylist(svc, &playlists.Playlist{ModeChange: true, Repeat: &bad}, nil)
	assert.Same(t, active, svc.State.GetActivePlaylist(), "an invalid repeat changes nothing")
}

func TestHandlePlaylist_RefreshClampsIndexAndIgnoresOtherIDs(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	active.Index = 2
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, &playlists.Playlist{ID: "other", Refresh: true, Items: active.Items}, nil)
	assert.Same(t, active, svc.State.GetActivePlaylist(), "a refresh for another playlist is ignored")

	handlePlaylist(svc, &playlists.Playlist{
		ID: active.ID, DeckID: "0123456789ab", Refresh: true, Items: active.Items[:1],
	}, nil)
	assert.Same(t, active, svc.State.GetActivePlaylist(),
		"a deck's refresh is ignored by a playlist that only shares its ID")

	handlePlaylist(svc, &playlists.Playlist{
		ID: active.ID, Refresh: true, Items: []playlists.PlaylistItem{{Name: "Only", ZapScript: "**only"}},
	}, nil)
	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, 0, got.Index, "the position is clamped to the new length")

	svc.State.SetActivePlaylist(nil)
	handlePlaylist(svc, &playlists.Playlist{ID: active.ID, Refresh: true, Items: active.Items}, nil)
	assert.Nil(t, svc.State.GetActivePlaylist(), "a refresh never opens a playlist")
}

func TestHandlePlaylist_BackgroundSlotUpdatesBackgroundStateOnly(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	svc.State.SetActivePlaylist(active)
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	background.Playing = false

	handlePlaylist(svc, background, nil)

	assert.Same(t, active, svc.State.GetActivePlaylist(), "background update must not replace active playlist")
	assert.Same(t, background, svc.State.GetBackgroundPlaylist())
	assert.Equal(t, mediaslot.Background, background.Slot)
}

func TestHandlePlaylist_BackgroundClearStopsPlaybackAndClearsBackgroundOnly(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := makeServicePlaylist()
	svc.State.SetActivePlaylist(active)
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	svc.State.SetBackgroundPlaylist(background)
	svc.State.SetBackgroundMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))
	require.NotNil(t, svc.State.BackgroundMedia())

	handlePlaylist(svc, &playlists.Playlist{Slot: mediaslot.Background, Clear: true}, nil)

	assert.Same(t, active, svc.State.GetActivePlaylist(), "background clear must not clear active playlist")
	assert.Nil(t, svc.State.GetBackgroundPlaylist())
	assert.Nil(t, svc.State.BackgroundMedia())
	assert.Equal(t, []string{mediaslot.Background}, recorder.stopped)
}

func TestHandlePlaylist_BackgroundPausePausesPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{states: map[string]audio.PlaybackState{
		mediaslot.Background: {Path: "track.mp3", Playing: true},
	}}
	svc.PlaybackManager = recorder
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	background.Playing = true
	svc.State.SetBackgroundPlaylist(background)

	paused := playlists.Pause(*background)
	handlePlaylist(svc, paused, nil)

	assert.Equal(t, []string{mediaslot.Background}, recorder.paused)
	assert.False(t, svc.State.GetBackgroundPlaylist().Playing)
}

func TestHandlePlaylist_PrimaryPausePausesPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{states: map[string]audio.PlaybackState{
		mediaslot.Primary: {Path: "track.mp3", Playing: true},
	}}
	svc.PlaybackManager = recorder
	primary := makeServicePlaylist()
	primary.Playing = true
	svc.State.SetActivePlaylist(primary)

	paused := playlists.Pause(*primary)
	handlePlaylist(svc, paused, nil)

	assert.Equal(t, []string{mediaslot.Primary}, recorder.paused)
	assert.False(t, svc.State.GetActivePlaylist().Playing)
}

func TestHandlePlaylist_BackgroundPlayResumesPausedPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{states: map[string]audio.PlaybackState{
		mediaslot.Background: {Path: "track.mp3", Paused: true},
	}}
	svc.PlaybackManager = recorder
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	background.Playing = false
	svc.State.SetBackgroundPlaylist(background)

	playing := playlists.Play(*background)
	handlePlaylist(svc, playing, nil)

	assert.Equal(t, []string{mediaslot.Background}, recorder.resumed)
	assert.Empty(t, recorder.played)
	assert.True(t, svc.State.GetBackgroundPlaylist().Playing)
}

func TestHandlePlaylist_PrimaryPlayResumesPausedPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{states: map[string]audio.PlaybackState{
		mediaslot.Primary: {Path: "track.mp3", Paused: true},
	}}
	svc.PlaybackManager = recorder
	primary := makeServicePlaylist()
	primary.Playing = false
	svc.State.SetActivePlaylist(primary)

	playing := playlists.Play(*primary)
	handlePlaylist(svc, playing, nil)

	assert.Equal(t, []string{mediaslot.Primary}, recorder.resumed)
	assert.Empty(t, recorder.played)
	assert.True(t, svc.State.GetActivePlaylist().Playing)
}

// The relaunch this test names happens on a goroutine (handlePlaylist only
// sets state synchronously before spawning it), so the item's ZapScript must
// actually succeed and the test must wait for svc.BackgroundWG: otherwise the
// launch and the assertion race, and an item that fails to launch (e.g. an
// unresolvable command) pauses the playlist out from under a check that
// assumed it was still the pre-launch state.
func TestHandlePlaylist_BackgroundPlayRelaunchesWhenNoPlaybackSource(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	path := filepath.Join(t.TempDir(), "track.mp3")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	// A background launch picks native audio itself when the launcher cache
	// knows it, so the launcher is whatever the cache holds.
	mockPlatform.On("LaunchMedia", svc.Config, path, mock.Anything, svc.DB,
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Slot == mediaslot.Background
		})).Return(nil).Once()

	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	background := playlists.NewPlaylist("id", "name", []playlists.PlaylistItem{
		{Name: "Item 1", ZapScript: "**launch:" + path + "?slot=background"},
	})
	background.Slot = mediaslot.Background
	background.Playing = false
	svc.State.SetBackgroundPlaylist(background)

	playing := playlists.Play(*background)
	handlePlaylist(svc, playing, nil)
	svc.BackgroundWG.Wait()

	assert.Empty(t, recorder.resumed)
	assert.True(t, svc.State.GetBackgroundPlaylist().Playing)
	mockPlatform.AssertNumberOfCalls(t, "LaunchMedia", 1)
}

func TestStopNativePlaybackBeforePrimaryCommandStopsAndClearsPrimaryNativeAudio(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	svc.State.SetActiveMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))

	err := stopNativePlaybackBeforePrimaryCommand(svc, gozapscript.Command{
		Name: gozapscript.ZapScriptCmdLaunch,
	}, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{mediaslot.Primary}, recorder.stopped)
	assert.Nil(t, svc.State.ActiveMedia())
}

func TestStopNativePlaybackBeforePrimaryCommandPreservesPrimaryPlaylistPause(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	svc.State.SetActiveMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))

	err := stopNativePlaybackBeforePrimaryCommand(svc, gozapscript.Command{
		Name: gozapscript.ZapScriptCmdPlaylistPause,
	}, nil)

	require.NoError(t, err)
	assert.Empty(t, recorder.stopped)
	assert.NotNil(t, svc.State.ActiveMedia())
}

func TestStopNativePlaybackBeforePrimaryCommandStopsPrimaryPlaylistStop(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	svc.State.SetActiveMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))

	err := stopNativePlaybackBeforePrimaryCommand(svc, gozapscript.Command{
		Name: gozapscript.ZapScriptCmdPlaylistStop,
	}, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{mediaslot.Primary}, recorder.stopped)
	assert.Nil(t, svc.State.ActiveMedia())
}

func TestStopNativePlaybackBeforePrimaryCommandSkipsBackgroundLaunch(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	svc.State.SetActiveMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))

	err := stopNativePlaybackBeforePrimaryCommand(svc, gozapscript.Command{
		Name:    gozapscript.ZapScriptCmdLaunch,
		AdvArgs: gozapscript.NewAdvArgs(map[string]string{string(gozapscript.KeySlot): mediaslot.Background}),
	}, nil)

	require.NoError(t, err)
	assert.Empty(t, recorder.stopped)
	assert.NotNil(t, svc.State.ActiveMedia())
}

func TestRunTokenZapScript_BackgroundLaunchPreservesPrimaryPlaylist(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	path := filepath.Join(t.TempDir(), "track.mp3")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	// A background launch picks native audio itself when the launcher cache
	// knows it, so the launcher is whatever the cache holds.
	mockPlatform.On("LaunchMedia", svc.Config, path, mock.Anything, svc.DB,
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Slot == mediaslot.Background
		})).Return(nil).Once()

	plq := make(chan *playlists.Playlist, 10)
	plsc := playlists.PlaylistController{Queue: plq}
	token := tokens.Token{
		Text:     "**launch:" + path + "?slot=background",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	select {
	case pls := <-plq:
		t.Fatalf("background launch must not clear the primary playlist, got: %v", pls)
	default:
	}
	mockPlatform.AssertNumberOfCalls(t, "LaunchMedia", 1)
}

func TestRunTokenZapScript_BackgroundPlaylistCommandDoesNotBecomeCurrent(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	primary := makeServicePlaylist()
	primary.Slot = mediaslot.Primary
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	plq := make(chan *playlists.Playlist, 2)
	plsc := playlists.PlaylistController{Active: primary, Background: background, Current: primary, Queue: plq}
	token := tokens.Token{
		Text:     "**playlist.next?slot=background||**playlist.next",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	first := <-plq
	second := <-plq
	assert.Equal(t, mediaslot.Background, first.Slot)
	assert.Equal(t, 1, first.Index)
	assert.Equal(t, mediaslot.Primary, second.Slot)
	assert.Equal(t, 1, second.Index)
}

func TestRunTokenZapScript_BackgroundLaunchSkipsSoftwareToken(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	const readerID = "mock-removable-reader"
	readerPath := filepath.Join(string(filepath.Separator), "dev", "mock-device")
	mockReader := mocks.NewMockReader()
	mockReader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	mockReader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	mockReader.On("Path").Return(readerPath).Maybe()
	mockReader.On("Capabilities").Return([]readers.Capability{
		readers.CapabilityRemovable,
	}).Maybe()
	mockReader.On("ReaderID").Return(readerID).Maybe()
	svc.State.SetReader(mockReader)

	path := filepath.Join(t.TempDir(), "track.mp3")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	// A background launch picks native audio itself when it is known, so
	// the launcher is whatever the launcher cache holds.
	mockPlatform.On("LaunchMedia", svc.Config, path, mock.Anything, svc.DB,
		mock.Anything).Return(nil).Once()

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 10)}
	token := tokens.Token{
		Text:     "**launch:" + path + "?slot=background",
		ScanTime: time.Now(),
		ReaderID: readerID,
	}

	err := runTokenZapScript(svc, token, plsc, nil, false)
	require.NoError(t, err)

	select {
	case st := <-svc.LaunchSoftwareQueue:
		t.Fatalf("background launch must not update the software token, got: %v", st)
	default:
	}
	mockPlatform.AssertNumberOfCalls(t, "LaunchMedia", 1)
}

func TestRunTokenZapScript_PhysicalPlaylistCommandTransfersHoldOwner(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	active.Playing = true
	plq := make(chan *playlists.Playlist, 1)
	owner := tokens.Token{
		UID:      "playlist-card",
		Text:     "**playlist.next",
		Source:   tokens.SourceReader,
		ReaderID: "mock-removable-reader",
		ScanTime: time.Now(),
	}

	err := runTokenZapScript(svc, owner, playlists.PlaylistController{
		Active:  active,
		Current: active,
		Queue:   plq,
	}, nil, false)
	require.NoError(t, err)

	updated := <-plq
	require.NotNil(t, updated.HoldToken)
	assert.True(t, helpers.TokensEqual(&owner, updated.HoldToken))
	assert.Equal(t, owner.ReaderID, updated.HoldToken.ReaderID)
}

func TestRunTokenZapScript_PrimaryPlaylistLaunchPublishesPhysicalOwner(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	const readerID = "mock-removable-reader"
	mockReader := mocks.NewMockReader()
	mockReader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	mockReader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	mockReader.On("Path").Return(filepath.Join(string(filepath.Separator), "dev", "mock-device")).Maybe()
	mockReader.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	mockReader.On("ReaderID").Return(readerID).Maybe()
	svc.State.SetReader(mockReader)

	owner := &tokens.Token{
		UID:      "playlist-card",
		Text:     "**playlist.play:games",
		Source:   tokens.SourceReader,
		ReaderID: readerID,
		ScanTime: time.Now(),
	}
	active := makeServicePlaylist()
	active.Playing = true
	active.HoldToken = owner

	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Return(nil).Once()

	err := runTokenZapScript(svc, tokens.Token{
		Text:     "**launch:" + path,
		Source:   tokens.SourcePlaylist,
		ScanTime: time.Now(),
	}, playlists.PlaylistController{
		Active:    active,
		Current:   active,
		HoldToken: owner,
		Queue:     make(chan *playlists.Playlist, 1),
	}, nil, false)
	require.NoError(t, err)

	softwareToken := (<-svc.LaunchSoftwareQueue).token
	require.NotNil(t, softwareToken)
	assert.True(t, helpers.TokensEqual(owner, softwareToken))
	assert.Equal(t, owner.ReaderID, softwareToken.ReaderID)
}

// A primary launch from a token no removable reader holds releases the hold
// owner, ordered by when the launch began.
func TestRunTokenZapScript_APILaunchReleasesHoldOwnerInLaunchOrder(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Return(nil).Twice()

	seqs := make([]uint64, 0, 2)
	for range 2 {
		err := runTokenZapScript(svc, tokens.Token{
			Text:     "**launch:" + path,
			Source:   tokens.SourceAPI,
			ScanTime: time.Now(),
		}, playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}, nil, false)
		require.NoError(t, err)

		update := <-svc.LaunchSoftwareQueue
		assert.True(t, update.release)
		assert.Nil(t, update.token)
		seqs = append(seqs, update.launchSeq)
	}
	assert.NotZero(t, seqs[0])
	assert.Greater(t, seqs[1], seqs[0])
}

// statefulPlaybackStub tracks per-slot playing state so tests can observe the
// pause/resume ordering of the launch path.
type statefulPlaybackStub struct {
	playing map[string]bool
}

func (s *statefulPlaybackStub) Play(slot, _ string, _ audio.PlaybackOptions) error {
	s.playing[slot] = true
	return nil
}

func (s *statefulPlaybackStub) Stop(slot string) error {
	delete(s.playing, slot)
	return nil
}

func (s *statefulPlaybackStub) Pause(slot string) error {
	s.playing[slot] = false
	return nil
}

func (s *statefulPlaybackStub) Resume(slot string) error {
	s.playing[slot] = true
	return nil
}

func (s *statefulPlaybackStub) TogglePause(slot string) error {
	s.playing[slot] = !s.playing[slot]
	return nil
}

func (*statefulPlaybackStub) SkipTrack(string, int) error {
	return nil
}

func (*statefulPlaybackStub) Seek(string, time.Duration) error {
	return nil
}

func (*statefulPlaybackStub) SetVolume(string, float64) error {
	return nil
}

func (s *statefulPlaybackStub) State(slot string) audio.PlaybackState {
	return audio.PlaybackState{Playing: s.playing[slot]}
}

func TestGameReplacingPrimaryAudioKeepsBackgroundPaused(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false, // auto-paused by an earlier primary launch
	}}
	svc.PlaybackManager = pm
	svc.State.SetBackgroundAutoPaused(true)
	svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(svc) })
	svc.State.SetActiveMedia(models.NewActiveMedia(
		"Audio", "Audio", "track.mp3", "Track", platforms.NativeAudioLauncherID,
	))

	// A game token replaces the playing primary audio: the native audio stop fires
	// the media-stop hook (resuming auto-paused background), and the pause step
	// must then run after that resume so the background ends up paused again.
	launchCmd := gozapscript.Command{
		Name:    gozapscript.ZapScriptCmdLaunch,
		AdvArgs: gozapscript.NewAdvArgs(map[string]string{}),
	}
	require.NoError(t, stopNativePlaybackBeforePrimaryCommand(svc, launchCmd, nil))
	require.NoError(t, pauseBackgroundForPrimaryLaunch(svc, launchCmd, nil))

	assert.False(t, pm.playing[mediaslot.Background], "background must be paused while the game runs")
	assert.True(t, svc.State.BackgroundAutoPaused(), "auto-pause flag must be re-armed for resume on game exit")
	assert.Nil(t, svc.State.ActiveMedia())
}

// A launch.system card tapped over a running game stops that game on the way,
// as MiSTer's LaunchSystem does. Music paused for the game must stay paused
// for the system it switches to.
func TestLaunchSystemOverGameKeepsBackgroundPaused(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false, // auto-paused for the running game
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(env.svc) })
	env.setNESMediaRunning()
	env.platform.On("LaunchSystem", mock.Anything, mock.Anything).Run(func(_ mock.Arguments) {
		env.svc.State.SetActiveMedia(nil)
	}).Return(nil).Once()

	require.NoError(t, env.run(t, "**launch.system:snes"))

	env.platform.AssertCalled(t, "LaunchSystem", mock.Anything, mock.Anything)
	assert.False(t, pm.playing[mediaslot.Background], "music must stay paused for the system launched")
	assert.True(t, env.svc.State.BackgroundAutoPaused(), "music must still resume when the system exits")
}

// A core opened over a game publishes no media of its own, so nothing stops
// when it is left. The menu coming back resumes the music paused for it.
func TestLaunchSystemOverGameResumesBackgroundAtMenu(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false,
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(env.svc) })
	env.setNESMediaRunning()
	env.platform.On("LaunchSystem", mock.Anything, mock.Anything).Run(func(_ mock.Arguments) {
		env.svc.State.SetActiveMedia(nil)
		// MiSTer can show the menu between the old core and the new one.
		resumeBackgroundAtMenu(env.svc)
	}).Return(nil).Once()

	require.NoError(t, env.run(t, "**launch.system:snes"))
	require.False(t, pm.playing[mediaslot.Background], "the menu shown mid-launch must not resume the music")

	resumeBackgroundAtMenu(env.svc)

	assert.True(t, pm.playing[mediaslot.Background], "music must resume once the menu is back")
	assert.False(t, env.svc.State.BackgroundAutoPaused())
}

// The menu signal never resumes music over a game that is running.
func TestMenuWithGameRunningKeepsBackgroundPaused(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false,
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.setNESMediaRunning()

	resumeBackgroundAtMenu(env.svc)

	assert.False(t, pm.playing[mediaslot.Background])
	assert.True(t, env.svc.State.BackgroundAutoPaused())
}

// A launch.system that fails after stopping the running game leaves nothing
// playing, so music paused for that game resumes.
func TestFailedLaunchSystemOverGameResumesBackground(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false,
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(env.svc) })
	env.setNESMediaRunning()
	env.platform.On("LaunchSystem", mock.Anything, mock.Anything).Run(func(_ mock.Arguments) {
		env.svc.State.SetActiveMedia(nil)
	}).Return(errors.New("core missing")).Once()

	require.Error(t, env.run(t, "**launch.system:snes"))

	assert.True(t, pm.playing[mediaslot.Background], "music must resume when nothing replaced the game")
	assert.False(t, env.svc.State.BackgroundAutoPaused())
}

// Going back to the menu over a game stops the game and starts nothing, so
// music paused for the game resumes.
func TestLaunchMenuOverGameResumesBackground(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false,
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(env.svc) })
	env.setNESMediaRunning()
	var defaults []*mock.Call
	for _, call := range env.platform.ExpectedCalls {
		if call.Method == "ReturnToMenu" {
			defaults = append(defaults, call)
		}
	}
	for _, call := range defaults {
		call.Unset()
	}
	env.platform.On("ReturnToMenu").Run(func(_ mock.Arguments) {
		env.svc.State.SetActiveMedia(nil)
	}).Return(nil).Once()

	require.NoError(t, env.run(t, "**launch.system:menu"))

	env.platform.AssertCalled(t, "ReturnToMenu")
	assert.True(t, pm.playing[mediaslot.Background], "music must resume at the menu")
	assert.False(t, env.svc.State.BackgroundAutoPaused())
}

// A launch that panics after stopping the running game still ends, so later
// stops and menu returns are not taken for part of it, and the music paused
// for the game resumes.
func TestPanickingLaunchOverGameResumesBackground(t *testing.T) {
	t.Parallel()

	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{
		mediaslot.Background: false,
	}}
	env.svc.PlaybackManager = pm
	env.svc.State.SetBackgroundAutoPaused(true)
	env.svc.State.SetOnMediaStopHook(func() { resumeBackgroundAfterMediaStop(env.svc) })
	env.setNESMediaRunning()
	env.platform.On("LaunchSystem", mock.Anything, mock.Anything).Run(func(_ mock.Arguments) {
		env.svc.State.SetActiveMedia(nil)
		panic("launcher bug")
	}).Return(nil).Once()

	err := runTokenZapScriptRecovering(t.Context(), env.svc, tokens.Token{
		UID:      "card",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}, playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 10)})

	require.ErrorIs(t, err, errLaunchPanicked)
	assert.False(t, env.svc.State.ReplacingForLaunch(), "the launch must end when it panics")
	assert.True(t, pm.playing[mediaslot.Background], "music must resume when nothing replaced the game")
	assert.False(t, env.svc.State.BackgroundAutoPaused())
}

func TestHandlePlaylist_InvalidSlotIgnored(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	background := makeServicePlaylist()
	svc.State.SetActivePlaylist(active)
	svc.State.SetBackgroundPlaylist(background)

	handlePlaylist(svc, &playlists.Playlist{Slot: "badslot", Clear: true}, nil)

	assert.Same(t, active, svc.State.GetActivePlaylist())
	assert.Same(t, background, svc.State.GetBackgroundPlaylist())
}

// The card that started a playlist keeps its scan-mode override across track
// changes, since each track launches through the card's hold token.
func TestRunTokenZapScript_PlaylistLaunchCarriesCardScanMode(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	const readerID = "mock-removable-reader"
	mockReader := mocks.NewMockReader()
	mockReader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	mockReader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	mockReader.On("Path").Return(filepath.Join(string(filepath.Separator), "dev", "mock-device")).Maybe()
	mockReader.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	mockReader.On("ReaderID").Return(readerID).Maybe()
	svc.State.SetReader(mockReader)

	owner := &tokens.Token{
		UID:      "playlist-card",
		Text:     "#tap||**playlist.play:games",
		Source:   tokens.SourceReader,
		ReaderID: readerID,
		ScanTime: time.Now(),
		Traits:   tokens.ResolveTraits(map[string]any{tokens.TraitTap: true}),
	}
	active := makeServicePlaylist()
	active.Playing = true
	active.HoldToken = owner

	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Return(nil).Once()

	err := runTokenZapScript(svc, tokens.Token{
		Text:     "**launch:" + path,
		Source:   tokens.SourcePlaylist,
		ScanTime: time.Now(),
	}, playlists.PlaylistController{
		Active:    active,
		Current:   active,
		HoldToken: owner,
		Queue:     make(chan *playlists.Playlist, 1),
	}, nil, false)
	require.NoError(t, err)

	softwareToken := (<-svc.LaunchSoftwareQueue).token
	require.NotNil(t, softwareToken)
	assert.Equal(t, config.ScanModeTap, softwareToken.Traits.ScanMode())
}

// A playlist item's own script must not flip the policy the card launched
// under, or the mode could change part-way through a playlist.
func TestRunTokenZapScript_PlaylistItemTraitDoesNotOverrideCardScanMode(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)

	const readerID = "mock-removable-reader"
	mockReader := mocks.NewMockReader()
	mockReader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	mockReader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	mockReader.On("Path").Return(filepath.Join(string(filepath.Separator), "dev", "mock-device")).Maybe()
	mockReader.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	mockReader.On("ReaderID").Return(readerID).Maybe()
	svc.State.SetReader(mockReader)

	owner := &tokens.Token{
		UID:      "playlist-card",
		Text:     "#tap||**playlist.play:games",
		Source:   tokens.SourceReader,
		ReaderID: readerID,
		ScanTime: time.Now(),
		Traits:   tokens.ResolveTraits(map[string]any{tokens.TraitTap: true}),
	}
	active := makeServicePlaylist()
	active.Playing = true
	active.HoldToken = owner

	path := filepath.Join(t.TempDir(), "game.rom")
	require.NoError(t, os.WriteFile(path, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", svc.Config, path, (*platforms.Launcher)(nil), svc.DB,
		mock.Anything).Return(nil).Once()

	err := runTokenZapScript(svc, tokens.Token{
		Text:     "#hold||**launch:" + path,
		Source:   tokens.SourcePlaylist,
		ScanTime: time.Now(),
	}, playlists.PlaylistController{
		Active:    active,
		Current:   active,
		HoldToken: owner,
		Queue:     make(chan *playlists.Playlist, 1),
	}, nil, false)
	require.NoError(t, err)

	softwareToken := (<-svc.LaunchSoftwareQueue).token
	require.NotNil(t, softwareToken)
	assert.Equal(t, config.ScanModeTap, softwareToken.Traits.ScanMode(),
		"playlist item traits must not replace the card's policy")
}

// Starting a playlist carries the card's already-resolved traits onto the
// queued playlist's hold token, which is what later track launches read them
// back from.
func TestRunTokenZapScript_PlaylistHoldTokenCarriesTraitOverride(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	active.Playing = true
	plq := make(chan *playlists.Playlist, 1)
	owner := tokens.Token{
		UID:      "playlist-card",
		Text:     "#tap||**playlist.next",
		Source:   tokens.SourceReader,
		ReaderID: "mock-removable-reader",
		ScanTime: time.Now(),
		Traits:   tokens.ResolveTraits(map[string]any{tokens.TraitTap: true}),
	}

	err := runTokenZapScript(svc, owner, playlists.PlaylistController{
		Active:  active,
		Current: active,
		Queue:   plq,
	}, nil, false)
	require.NoError(t, err)

	updated := <-plq
	require.NotNil(t, updated.HoldToken)
	assert.Equal(t, config.ScanModeTap, updated.HoldToken.Traits.ScanMode())
}

// TestHandlePlaylist_RefreshToEmptyClosesPlaylist pins that a deck emptied
// elsewhere closes the playlist instead of leaving one open with nothing in
// it, which a loop would advance into and try to launch as an empty script.
func TestHandlePlaylist_RefreshToEmptyClosesPlaylist(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	active.Index = 1
	active.Playing = true
	active.LoopOne = true
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, &playlists.Playlist{ID: active.ID, Refresh: true, Items: nil}, nil)
	assert.Nil(t, svc.State.GetActivePlaylist(), "an emptied deck closes its playlist")
}

// TestHandlePlaylist_RefreshToEmptyIgnoresOtherIDs pins that the empty case
// still only touches the playlist it names.
func TestHandlePlaylist_RefreshToEmptyIgnoresOtherIDs(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	active := makeServicePlaylist()
	svc.State.SetActivePlaylist(active)

	handlePlaylist(svc, &playlists.Playlist{ID: "other", Refresh: true, Items: nil}, nil)
	assert.Same(t, active, svc.State.GetActivePlaylist(), "another deck emptying leaves this one open")
}

// TestHandlePlaylist_BackgroundRefreshToEmptyStopsPlayback pins that closing
// an emptied background playlist stops its playback, as an ordinary clear
// does.
func TestHandlePlaylist_BackgroundRefreshToEmptyStopsPlayback(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := makeServicePlaylist()
	active.Slot = mediaslot.Background
	svc.State.SetBackgroundPlaylist(active)

	handlePlaylist(svc, &playlists.Playlist{
		ID: active.ID, Slot: mediaslot.Background, Refresh: true, Items: nil,
	}, nil)
	assert.Nil(t, svc.State.GetBackgroundPlaylist())
	assert.Contains(t, recorder.stopped, mediaslot.Background, "background playback is stopped")
}

// TestHandlePlaylist_DifferentPlaylistOpeningOnTheSameItemTakesOver pins that
// opening one playlist while another plays is never mistaken for a repeat of
// the one already open. The dedup asks only whether the current item and
// playback state changed, so a playlist whose first item is the game already
// running looked like no change at all and never took the slot, leaving every
// later playlist command acting on the playlist the user swapped away from.
func TestHandlePlaylist_DifferentPlaylistOpeningOnTheSameItemTakesOver(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	recorder := &servicePlaybackRecorder{}
	svc.PlaybackManager = recorder
	active := makeServicePlaylist()
	active.ID = "first"
	active.Index = 1
	active.Playing = true
	svc.State.SetActivePlaylist(active)

	incoming := playlists.NewPlaylist("second", "second", []playlists.PlaylistItem{
		{Name: "Item 2", ZapScript: "**test2"},
		{Name: "Item 9", ZapScript: "**test9"},
	})
	incoming.Playing = true

	handlePlaylist(svc, incoming, nil)

	got := svc.State.GetActivePlaylist()
	require.NotNil(t, got)
	assert.Equal(t, "second", got.ID, "the playlist that was opened takes the slot")
	assert.Equal(t, 0, got.Index)
	assert.Empty(t, recorder.played, "the item already playing is not relaunched")
}

// TestRunTokenZapScript_BackgroundStopLeavesPrimaryGameRunning pins that a
// background stop ends the background audio and nothing else: the game in the
// primary slot keeps running and the platform is never asked to return to the
// menu, which on MiSTer would reload the menu core over it.
func TestRunTokenZapScript_BackgroundStopLeavesPrimaryGameRunning(t *testing.T) {
	t.Parallel()

	svc := setupPlaylistTestEnv(t)
	svc.State.SetRunZapScript(true)
	mockPlatform, ok := svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)
	recorder := &servicePlaybackRecorder{states: map[string]audio.PlaybackState{
		mediaslot.Background: {Path: "song.mp3", Playing: true},
	}}
	svc.PlaybackManager = recorder
	game := models.NewActiveMedia("Genesis", "Genesis", "/games/gunstar.md", "Gunstar Heroes", "genesis")
	svc.State.SetActiveMedia(game)
	svc.State.SetBackgroundMedia(models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song",
		platforms.NativeAudioLauncherID))
	background := makeServicePlaylist()
	background.Slot = mediaslot.Background
	background.Playing = true
	svc.State.SetBackgroundPlaylist(background)

	err := runTokenZapScript(svc, tokens.Token{Text: "**stop?slot=background", ScanTime: time.Now()},
		playlists.PlaylistController{Background: background, Queue: svc.PlaylistQueue}, nil, false)
	require.NoError(t, err)
	select {
	case update := <-svc.PlaylistQueue:
		handlePlaylist(svc, update, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("a background stop must close the background slot")
	}

	assert.Equal(t, []string{mediaslot.Background}, recorder.stopped)
	assert.Nil(t, svc.State.BackgroundMedia())
	assert.Nil(t, svc.State.GetBackgroundPlaylist())
	assert.Same(t, game, svc.State.ActiveMedia(), "the primary game keeps running")
	mockPlatform.AssertNotCalled(t, "ReturnToMenu")
	mockPlatform.AssertNotCalled(t, "StopActiveLauncher", mock.Anything)
}

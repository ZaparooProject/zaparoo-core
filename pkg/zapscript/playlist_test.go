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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	apimodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	servicestate "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// newPlaylistTestPlatform creates a mock platform with Launchers configured for playlist tests.
func newPlaylistTestPlatform() *mocks.MockPlatform {
	mp := mocks.NewMockPlatform()
	mp.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	return mp
}

func selectedChoiceIndex(event *apimodels.UIEvent) int {
	for i, choice := range event.Choices {
		if choice.ID == event.SelectedChoiceID {
			return i
		}
	}
	return -1
}

func TestQueuePlaylistUpdateReturnsWhenContextCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	env := platforms.CmdEnv{
		LauncherCtx: ctx,
		Playlist: playlists.PlaylistController{
			Queue: make(chan *playlists.Playlist),
		},
	}

	err := queuePlaylistUpdate(&env, &playlists.Playlist{})

	require.ErrorIs(t, err, context.Canceled)
}

func TestQueuePlaylistUpdateReturnsWhenServiceContextCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	env := platforms.CmdEnv{
		ServiceCtx: ctx,
		Playlist: playlists.PlaylistController{
			Queue: make(chan *playlists.Playlist),
		},
	}

	err := queuePlaylistUpdate(&env, &playlists.Playlist{})

	require.ErrorIs(t, err, context.Canceled)
}

func TestQueuePlaylistUpdate_HoldTokenAssignment(t *testing.T) {
	t.Parallel()

	owner := &tokens.Token{
		UID:      "playlist-card",
		Text:     "**playlist.next",
		Source:   tokens.SourceReader,
		ReaderID: "reader-1",
	}
	staleOwner := &tokens.Token{UID: "stale-card"}

	tests := []struct {
		owner       *tokens.Token
		name        string
		slot        string
		expectOwner bool
	}{
		{name: "primary copies owner", slot: mediaslot.Primary, owner: owner, expectOwner: true},
		{name: "background clears owner", slot: mediaslot.Background, owner: owner},
		{name: "primary without owner stays clear", slot: mediaslot.Primary},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			queue := make(chan *playlists.Playlist, 1)
			playlist := &playlists.Playlist{Slot: tt.slot, HoldToken: staleOwner}
			env := platforms.CmdEnv{
				Playlist: playlists.PlaylistController{HoldToken: tt.owner, Queue: queue},
			}

			err := queuePlaylistUpdate(&env, playlist)
			require.NoError(t, err)
			queued := <-queue

			if !tt.expectOwner {
				assert.Nil(t, queued.HoldToken)
				return
			}
			require.NotNil(t, queued.HoldToken)
			assert.NotSame(t, owner, queued.HoldToken)
			assert.True(t, helpers.TokensEqual(owner, queued.HoldToken))
			assert.Equal(t, owner.ReaderID, queued.HoldToken.ReaderID)
			assert.Equal(t, owner.Source, queued.HoldToken.Source)
		})
	}
}

func TestReadPlsFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		plsContent     string
		expectedErrMsg string
		expectedMedia  []playlists.PlaylistItem
	}{
		{
			name: "valid_pls_with_multiple_entries",
			plsContent: `[playlist]
File1=/path/to/song1.mp3
Title1=Song 1
File2=/path/to/song2.mp3
Title2=Song 2`,
			expectedMedia: []playlists.PlaylistItem{
				{Name: "Song 1", ZapScript: "/path/to/song1.mp3"},
				{Name: "Song 2", ZapScript: "/path/to/song2.mp3"},
			},
			expectedErrMsg: "",
		},
		{
			name: "valid_pls_with_missing_titles",
			plsContent: `[playlist]
File1=/path/to/song1.mp3
File2=/path/to/song2.mp3`,
			expectedMedia: []playlists.PlaylistItem{
				{Name: "", ZapScript: "/path/to/song1.mp3"},
				{Name: "", ZapScript: "/path/to/song2.mp3"},
			},
			expectedErrMsg: "",
		},
		{
			name: "valid_pls_with_missing_files",
			plsContent: `[playlist]
Title1=Song 1
File2=/path/to/song2.mp3`,
			expectedMedia: []playlists.PlaylistItem{
				{Name: "", ZapScript: "/path/to/song2.mp3"},
			},
			expectedErrMsg: "",
		},
		{
			name: "missing_header",
			plsContent: `File1=/path/to/song1.mp3
Title1=Song 1
File2=/path/to/song2.mp3
Title2=Song 2`,
			expectedMedia:  nil,
			expectedErrMsg: "no items found in pls file",
		},
		{
			name: "empty_pls_file",
			plsContent: `
			`,
			expectedMedia:  nil,
			expectedErrMsg: "no items found in pls file",
		},
		{
			name: "invalid_entry_ids",
			plsContent: `[playlist]
FileA=/path/to/song1.mp3
TitleB=Song 1`,
			expectedMedia:  nil,
			expectedErrMsg: "no items found in pls file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			plsFile := filepath.Join(t.TempDir(), "test.pls")
			err := os.WriteFile(plsFile, []byte(tt.plsContent), 0o600)
			require.NoError(t, err)

			media, err := readPlaylistFile(nil, nil, plsFile)
			if tt.expectedErrMsg != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErrMsg)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedMedia, media)
			}
		})
	}
}

// TestCmdPlaylistOpen_NoArgs tests playlist.open command behavior with no arguments
func TestCmdPlaylistOpen_NoArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		activePlaylist   *playlists.Playlist
		expectedError    string
		expectPickerCall bool
	}{
		{
			name: "no args with active playlist shows picker",
			activePlaylist: &playlists.Playlist{
				ID:   "test-playlist",
				Name: "Test Playlist",
				Items: []playlists.PlaylistItem{
					{Name: "Item 1", ZapScript: "**test1"},
					{Name: "Item 2", ZapScript: "**test2"},
					{Name: "Item 3", ZapScript: "**test3"},
				},
				Index:   1, // Currently at second item
				Playing: true,
			},
			expectPickerCall: true,
		},
		{
			name:           "no args with no active playlist returns error",
			activePlaylist: nil,
			expectedError:  "no playlist active",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := newPlaylistTestPlatform()
			cfg := &config.Instance{}

			var ui *uievents.Service
			if tt.expectPickerCall {
				ui = uievents.New(clockwork.NewFakeClock(), nil, nil)
			}

			// Create playlist queue channel
			playlistQueue := make(chan *playlists.Playlist, 1)

			env := platforms.CmdEnv{
				ServiceCtx: t.Context(),
				UI:         ui,
				Cmd: zapscript.Command{
					Name: "playlist.open",
					Args: []string{}, // No arguments!
				},
				Cfg: cfg,
				Playlist: playlists.PlaylistController{
					Active: tt.activePlaylist,
					Queue:  playlistQueue,
				},
			}

			result, err := cmdPlaylistOpen(mockPlatform, env)

			if tt.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				require.NoError(t, err)
				assert.True(t, result.PlaylistChanged)
				assert.Equal(t, tt.activePlaylist, result.Playlist)

				// Verify playlist was sent to queue
				select {
				case queuedPlaylist := <-playlistQueue:
					assert.Equal(t, tt.activePlaylist, queuedPlaylist)
				default:
					t.Fatal("expected playlist to be queued")
				}

				state := ui.State()
				require.Len(t, state.Events, 1)
				assert.Equal(t, tt.activePlaylist.Index, selectedChoiceIndex(&state.Events[0]))
				require.NoError(t, ui.Respond(
					state.Events[0].ID, apimodels.UIResponseActionDismiss, "",
				))
			}
		})
	}
}

func TestCmdPlaylistOpen_UsesGlobalUIEvent(t *testing.T) {
	t.Parallel()

	active := &playlists.Playlist{
		ID:   "test-playlist",
		Name: "Test Playlist",
		Items: []playlists.PlaylistItem{
			{Name: "Item 1", ZapScript: "**test1"},
			{Name: "Item 2", ZapScript: "**test2"},
		},
		Index: 1,
	}
	ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
	queue := make(chan *playlists.Playlist, 1)
	env := platforms.CmdEnv{
		ServiceCtx: t.Context(),
		UI:         ui,
		Cmd:        zapscript.Command{Name: "playlist.open"},
		Cfg:        &config.Instance{},
		Playlist: playlists.PlaylistController{
			Active: active,
			Queue:  queue,
		},
	}

	result, err := cmdPlaylistOpen(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)

	state := ui.State()
	require.Len(t, state.Events, 1)
	event := state.Events[0]
	assert.Equal(t, apimodels.UIEventKindPicker, event.Kind)
	assert.Equal(t, "Test Playlist", event.Title)
	require.Len(t, event.Choices, 2)
	assert.Equal(t, event.Choices[1].ID, event.SelectedChoiceID)

	encoded, err := json.Marshal(event)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "**test")
	require.NoError(t, ui.Respond(event.ID, apimodels.UIResponseActionDismiss, ""))
}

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

func TestCmdPlaylistOpen_PickerUnavailableKeepsPlaylistUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		ui   func() *uievents.Service
		name string
	}{
		{name: "missing service"},
		{
			name: "closed service",
			ui: func() *uievents.Service {
				service := uievents.New(clockwork.NewFakeClock(), nil, nil)
				service.Shutdown()
				return service
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var ui *uievents.Service
			if tt.ui != nil {
				ui = tt.ui()
			}
			active := &playlists.Playlist{
				ID:    "test-playlist",
				Name:  "Test Playlist",
				Items: []playlists.PlaylistItem{{Name: "Item", ZapScript: "**test"}},
			}
			queue := make(chan *playlists.Playlist, 1)
			env := platforms.CmdEnv{
				ServiceCtx: t.Context(),
				UI:         ui,
				Cmd:        zapscript.Command{Name: "playlist.open"},
				Cfg:        &config.Instance{},
				Playlist: playlists.PlaylistController{
					Active: active,
					Queue:  queue,
				},
			}

			result, err := cmdPlaylistOpen(newPlaylistTestPlatform(), env)
			require.NoError(t, err)
			assert.True(t, result.PlaylistChanged)
			assert.Equal(t, active, result.Playlist)
			select {
			case queued := <-queue:
				assert.Equal(t, active, queued)
			case <-time.After(time.Second):
				t.Fatal("playlist update was not queued")
			}
			if ui != nil {
				assert.Empty(t, ui.State().Events)
			}
		})
	}
}

func TestRunPickerResult_ExecutesPrivateActionOnce(t *testing.T) {
	t.Parallel()

	ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
	handle, err := ui.Open(t.Context(), &uievents.Request{
		Kind:    apimodels.UIEventKindPicker,
		Choices: []uievents.Choice{{Label: "Game", Value: "**launch:game"}},
	})
	require.NoError(t, err)

	called := make(chan apimodels.RunParams, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPickerResult(&config.Instance{}, handle, func(
			_ context.Context,
			_ *config.Instance,
			method string,
			params string,
		) (string, error) {
			assert.Equal(t, apimodels.MethodRun, method)
			var runParams apimodels.RunParams
			if unmarshalErr := json.Unmarshal([]byte(params), &runParams); unmarshalErr != nil {
				assert.NoError(t, unmarshalErr)
				return "", fmt.Errorf("unmarshal picker params: %w", unmarshalErr)
			}
			called <- runParams
			return "", nil
		})
	}()

	event := ui.State().Events[0]
	require.NoError(t, ui.Respond(
		event.ID, apimodels.UIResponseActionSelect, event.Choices[0].ID,
	))

	select {
	case params := <-called:
		require.NotNil(t, params.Text)
		assert.Equal(t, "**launch:game", *params.Text)
	case <-time.After(time.Second):
		t.Fatal("picker action was not executed")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("picker result handler did not exit")
	}
}

func TestRunPickerResult_DismissExecutesNothing(t *testing.T) {
	t.Parallel()

	ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
	handle, err := ui.Open(t.Context(), &uievents.Request{
		Kind:        apimodels.UIEventKindPicker,
		Choices:     []uievents.Choice{{Label: "Game", Value: "**launch:game"}},
		Dismissible: true,
	})
	require.NoError(t, err)

	called := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPickerResult(&config.Instance{}, handle, func(
			context.Context, *config.Instance, string, string,
		) (string, error) {
			called <- struct{}{}
			return "", nil
		})
	}()

	event := ui.State().Events[0]
	require.NoError(t, ui.Respond(event.ID, apimodels.UIResponseActionDismiss, ""))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("picker result handler did not exit")
	}
	select {
	case <-called:
		t.Fatal("dismissed picker executed an action")
	default:
	}
}

func TestRunCommandLoadsPlaylistFromPathRoot(t *testing.T) {
	t.Parallel()

	pathRoot := t.TempDir()
	normalRoot := t.TempDir()
	gamePath := filepath.Join(pathRoot, "Game.mgl")
	playlistPath := filepath.Join(pathRoot, "portable.pls")
	require.NoError(t, os.WriteFile(gamePath, []byte("game"), 0o600))
	require.NoError(t, os.WriteFile(playlistPath, []byte(`[playlist]
File1=Game.mgl
Title1=Portable Game`), 0o600))

	cfg := &config.Instance{}
	mockPlatform := newPlaylistTestPlatform()
	mockPlatform.On("RootDirs", cfg).Return([]string{normalRoot}).Once()
	queue := make(chan *playlists.Playlist, 1)

	result, err := RunCommand(
		t.Context(),
		mockPlatform,
		cfg,
		playlists.PlaylistController{Queue: queue},
		tokens.Token{PathRoot: pathRoot},
		zapscript.Command{
			Name: zapscript.ZapScriptCmdPlaylistLoad,
			Args: []string{"portable.pls"},
		},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	require.Len(t, result.Playlist.Items, 1)
	assert.Equal(t, gamePath, result.Playlist.Items[0].ZapScript)
	assert.Same(t, result.Playlist, <-queue)
	mockPlatform.AssertExpectations(t)
}

// TestCmdPlaylistOpen_PreservesPosition tests that position is preserved when reopening active playlist
// TestLoadPlaylist_InheritsScriptTrust pins that a playlist written into a
// script is trusted exactly as far as that script: one fetched from a
// ZapLink, or nested inside an untrusted playlist's item, is untrusted.
func TestLoadPlaylist_InheritsScriptTrust(t *testing.T) {
	t.Parallel()

	arg := `{"id":"ZON-abc","name":"Shared","items":[{"name":"A","zapscript":"**input.keyboard:a"}]}`
	for _, unsafe := range []bool{false, true} {
		env := platforms.CmdEnv{
			ServiceCtx: t.Context(),
			Cfg:        &config.Instance{},
			Unsafe:     unsafe,
			Cmd:        zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistOpen, Args: []string{arg}},
		}
		pls, err := loadPlaylist(newPlaylistTestPlatform(), env)
		require.NoError(t, err)
		assert.Equal(t, unsafe, pls.Unsafe)
	}
}

// TestLoadPlaylist_InheritsCommandPolicy pins that a playlist carries the
// bound of the script that opened it. A playlist is an indirection like a
// ZapLink — its items are arbitrary ZapScript that re-enter as their own
// tokens — so opening one must not let those items reach commands the script
// that opened it could not run itself.
func TestLoadPlaylist_InheritsCommandPolicy(t *testing.T) {
	t.Parallel()

	arg := `{"id":"deck-1","name":"Shared","items":[{"name":"A","zapscript":"**input.keyboard:a"}]}`
	policy := tokens.NewCommandPolicy(
		zapscript.ZapScriptCmdLaunch, zapscript.ZapScriptCmdPlaylistOpen)
	env := platforms.CmdEnv{
		ServiceCtx:      t.Context(),
		Cfg:             &config.Instance{},
		AllowedCommands: policy,
		Cmd:             zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistOpen, Args: []string{arg}},
	}

	pls, err := loadPlaylist(newPlaylistTestPlatform(), env)
	require.NoError(t, err)

	assert.False(t, pls.AllowedCommands.Unrestricted())
	assert.True(t, pls.AllowedCommands.Allows(zapscript.ZapScriptCmdLaunch))
	assert.False(t, pls.AllowedCommands.Allows("input.keyboard"))
}

// TestLoadPlaylist_UnboundedScriptLeavesPlaylistUnbounded pins that the bound
// is opt-in: a reader scan or the run API opens a playlist with no policy.
func TestLoadPlaylist_UnboundedScriptLeavesPlaylistUnbounded(t *testing.T) {
	t.Parallel()

	arg := `{"id":"deck-1","name":"Shared","items":[{"name":"A","zapscript":"**input.keyboard:a"}]}`
	env := platforms.CmdEnv{
		ServiceCtx: t.Context(),
		Cfg:        &config.Instance{},
		Cmd:        zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistOpen, Args: []string{arg}},
	}

	pls, err := loadPlaylist(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	assert.True(t, pls.AllowedCommands.Unrestricted())
}

func TestCmdPlaylistOpen_PreservesPosition(t *testing.T) {
	t.Parallel()

	// Create a test playlist file
	plsContent := `[playlist]
File1=**test1
Title1=Item 1
File2=**test2
Title2=Item 2
File3=**test3
Title3=Item 3`

	plsFile := filepath.Join(t.TempDir(), "test.pls")
	err := os.WriteFile(plsFile, []byte(plsContent), 0o600)
	require.NoError(t, err)

	mockPlatform := newPlaylistTestPlatform()
	cfg := &config.Instance{}

	// Active playlist at index 2 (third item)
	activePlaylist := &playlists.Playlist{
		ID:   plsFile, // ID is the file path
		Name: "test.pls",
		Items: []playlists.PlaylistItem{
			{Name: "Item 1", ZapScript: "**test1"},
			{Name: "Item 2", ZapScript: "**test2"},
			{Name: "Item 3", ZapScript: "**test3"},
		},
		Index:   2, // At third item
		Playing: true,
	}

	ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
	playlistQueue := make(chan *playlists.Playlist, 1)

	env := platforms.CmdEnv{
		ServiceCtx: t.Context(),
		UI:         ui,
		Cmd: zapscript.Command{
			Name: "playlist.open",
			Args: []string{plsFile}, // Argument matches active playlist
		},
		Cfg: cfg,
		Playlist: playlists.PlaylistController{
			Active: activePlaylist,
			Queue:  playlistQueue,
		},
	}

	result, err := cmdPlaylistOpen(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Equal(t, 2, result.Playlist.Index, "should preserve current position")
	state := ui.State()
	require.Len(t, state.Events, 1)
	assert.Equal(t, 2, selectedChoiceIndex(&state.Events[0]))
	require.NoError(t, ui.Respond(state.Events[0].ID, apimodels.UIResponseActionDismiss, ""))
}

// makePlaylistEnv returns a 3-item playlist and a buffered queue channel for use in tests.
func makePlaylistEnv() (pls *playlists.Playlist, queue chan *playlists.Playlist) {
	items := []playlists.PlaylistItem{
		{Name: "Item 1", ZapScript: "**test1"},
		{Name: "Item 2", ZapScript: "**test2"},
		{Name: "Item 3", ZapScript: "**test3"},
	}
	pls = playlists.NewPlaylist("id", "name", items)
	queue = make(chan *playlists.Playlist, 1)
	return pls, queue
}

// bgAdvArgs returns an AdvArgs with slot=background set.
func bgAdvArgs() zapscript.AdvArgs {
	var aa zapscript.AdvArgs
	return aa.With(zapscript.KeySlot, "background")
}

type playlistPlaybackStub struct {
	seekSlot   string
	state      audio.PlaybackState
	seekOffset time.Duration
	seekCalled bool
}

func (*playlistPlaybackStub) Play(_, _ string, _ audio.PlaybackOptions) error { return nil }
func (*playlistPlaybackStub) Stop(_ string) error                             { return nil }
func (*playlistPlaybackStub) Pause(_ string) error                            { return nil }
func (*playlistPlaybackStub) Resume(_ string) error                           { return nil }
func (*playlistPlaybackStub) TogglePause(_ string) error                      { return nil }

func (*playlistPlaybackStub) SkipTrack(string, int) error          { return nil }
func (*playlistPlaybackStub) SetVolume(_ string, _ float64) error  { return nil }
func (p *playlistPlaybackStub) State(_ string) audio.PlaybackState { return p.state }
func (p *playlistPlaybackStub) Seek(slot string, offset time.Duration) error {
	p.seekCalled = true
	p.seekSlot = slot
	p.seekOffset = offset
	return nil
}

// TestCommandSlot_InheritFromPlaylistSlot verifies that commandSlot inherits the
// slot from the active playlist when no AdvArgs slot is set.
func TestCommandSlot_InheritFromPlaylistSlot(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = "background"

	// No AdvArgs slot → inherit from Active.Slot ("background").
	// Background must also be set so activePlaylistForSlot("background") is non-nil.
	result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	<-queue
}

// TestCmdPlaylistPlay_ResumesActivePausedPlaylist covers the path where an active
// paused playlist is resumed with no args (slot=primary, active != nil, no arg).
func TestCmdPlaylistPlay_ResumesActivePausedPlaylist(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Playing = false // paused

	result, err := cmdPlaylistPlay(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{}},
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.True(t, result.Playlist.Playing, "play must set Playing=true")
	queued := <-queue
	assert.True(t, queued.Playing)
}

func TestCmdPlaylistPlay_BackgroundSlotResumesBackgroundPlaylist(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = mediaslot.Background
	pls.Playing = false

	result, err := cmdPlaylistPlay(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: bgAdvArgs(), Args: []string{}},
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.True(t, result.Playlist.Playing)
	assert.Equal(t, mediaslot.Background, result.Playlist.Slot)
	queued := <-queue
	assert.Equal(t, mediaslot.Background, queued.Slot)
}

func TestCmdPlaylistPlay_FallsBackToBackgroundPlaylist(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = mediaslot.Background
	pls.Playing = false

	result, err := cmdPlaylistPlay(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{}},
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.True(t, result.Playlist.Playing)
	assert.Equal(t, mediaslot.Background, result.Playlist.Slot)
	queued := <-queue
	assert.Equal(t, mediaslot.Background, queued.Slot)
}

func TestQueuePlaylistUpdate_SetsSlotFromCommandArgs(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = ""
	err := queuePlaylistUpdate(&platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: bgAdvArgs()},
		Playlist: playlists.PlaylistController{Queue: queue},
	}, pls)
	require.NoError(t, err)
	queued := <-queue
	assert.Same(t, pls, queued)
	assert.Equal(t, mediaslot.Background, queued.Slot)
}

func TestCmdPlaylistNext_AdvancesIndex(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()

	result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Equal(t, 1, result.Playlist.Index)
	assert.Equal(t, 1, (<-queue).Index)
}

func TestCmdPlaylistNext_WrapsAround(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 2

	result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.Equal(t, 0, result.Playlist.Index, "next from last item wraps to first")
	<-queue
}

func TestCmdPlaylistNext_NoActivePlaylist(t *testing.T) {
	t.Parallel()

	_, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)},
	})
	require.Error(t, err)
}

func TestCmdPlaylistNext_FallsBackToBackgroundPlaylist(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = mediaslot.Background

	result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Equal(t, 1, result.Playlist.Index)
	assert.Equal(t, mediaslot.Background, result.Playlist.Slot)
	queued := <-queue
	assert.Equal(t, mediaslot.Background, queued.Slot)
}

func TestCmdPlaylistNext_ExplicitPrimaryDoesNotFallback(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Slot = mediaslot.Background
	var aa zapscript.AdvArgs
	aa = aa.With(zapscript.KeySlot, mediaslot.Primary)

	_, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: aa},
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.Error(t, err)
}

func TestCmdPlaylistPrevious_DecrementsIndex(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 2

	result, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Playlist.Index)
	<-queue
}

func TestCmdPlaylistPrevious_WrapsAround(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 0

	result, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Playlist.Index, "previous from first item wraps to last")
	<-queue
}

func TestCmdPlaylistPrevious_RestartsCurrentAudioTrack(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 2
	playback := &playlistPlaybackStub{state: audio.PlaybackState{
		Path:     "track.mp3",
		Position: 5 * time.Second,
		Duration: time.Minute,
		Playing:  true,
	}}

	result, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
		PlaybackManager: playback,
		Playlist:        playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.False(t, result.PlaylistChanged)
	assert.True(t, playback.seekCalled)
	assert.Equal(t, mediaslot.Primary, playback.seekSlot)
	assert.Equal(t, -5*time.Second, playback.seekOffset)
	select {
	case queued := <-queue:
		t.Fatalf("unexpected playlist queue update: %#v", queued)
	default:
	}
}

func TestCmdPlaylistPrevious_NearStartGoesToPreviousTrack(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 2
	playback := &playlistPlaybackStub{state: audio.PlaybackState{
		Path:     "track.mp3",
		Position: time.Second,
		Duration: time.Minute,
		Playing:  true,
	}}

	result, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
		PlaybackManager: playback,
		Playlist:        playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.False(t, playback.seekCalled)
	assert.Equal(t, 1, result.Playlist.Index)
	<-queue
}

func TestCmdPlaylistPrevious_NoActivePlaylist(t *testing.T) {
	t.Parallel()

	_, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)},
	})
	require.Error(t, err)
}

func TestCmdPlaylistGoto_JumpsToIndex(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()

	// Goto is 1-based: "3" → index 2.
	result, err := cmdPlaylistGoto(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{"3"}},
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Equal(t, 2, result.Playlist.Index)
	<-queue
}

func TestCmdPlaylistGoto_SameIndexNoOp(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	pls.Index = 1

	result, err := cmdPlaylistGoto(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{"2"}},
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.False(t, result.PlaylistChanged, "already at target index — no-op")
}

func TestCmdPlaylistGoto_InvalidArg(t *testing.T) {
	t.Parallel()

	pls, queue := makePlaylistEnv()
	_, err := cmdPlaylistGoto(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{"notanumber"}},
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.Error(t, err)
}

func TestCmdPlaylistGoto_NoActivePlaylist(t *testing.T) {
	t.Parallel()

	_, err := cmdPlaylistGoto(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{"1"}},
		Playlist: playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)},
	})
	require.Error(t, err)
}

// playlistMoveRoutes are the commands that move the open playlist onto an item
// and launch it. Each one runs against a copy of active and returns the update
// it queued.
type playlistMove func(t *testing.T, env platforms.CmdEnv, active *playlists.Playlist) *playlists.Playlist

//nolint:gochecknoglobals // shared table of routes for the narrowing tests
var playlistMoveRoutes = map[string]playlistMove{
	"next": func(t *testing.T, env platforms.CmdEnv, active *playlists.Playlist) *playlists.Playlist {
		return runPlaylistMove(t, cmdPlaylistNext, env, active)
	},
	"previous": func(t *testing.T, env platforms.CmdEnv, active *playlists.Playlist) *playlists.Playlist {
		return runPlaylistMove(t, cmdPlaylistPrevious, env, active)
	},
	"goto": func(t *testing.T, env platforms.CmdEnv, active *playlists.Playlist) *playlists.Playlist {
		env.Cmd.Args = []string{"3"}
		return runPlaylistMove(t, cmdPlaylistGoto, env, active)
	},
	"play resumes paused": func(t *testing.T, env platforms.CmdEnv, active *playlists.Playlist) *playlists.Playlist {
		active.Playing = false
		return runPlaylistMove(t, cmdPlaylistPlay, env, active)
	},
	"play naming paused active": func(
		t *testing.T, env platforms.CmdEnv, active *playlists.Playlist,
	) *playlists.Playlist {
		active.Playing = false
		env.Cmd.Args = []string{activePlaylistJSON}
		return runPlaylistMove(t, cmdPlaylistPlay, env, active)
	},
	"play naming playing active": func(
		t *testing.T, env platforms.CmdEnv, active *playlists.Playlist,
	) *playlists.Playlist {
		active.Playing = true
		env.Cmd.Args = []string{activePlaylistJSON}
		return runPlaylistMove(t, cmdPlaylistPlay, env, active)
	},
}

// activePlaylistJSON is an inline playlist with the ID makePlaylistEnv gives
// the open one, so playlist.play acts on the playlist already open.
const activePlaylistJSON = `{"id":"id","name":"name","items":[{"zapscript":"**test1"},{"zapscript":"**test2"}]}`

func runPlaylistMove(
	t *testing.T,
	cmd func(platforms.Platform, platforms.CmdEnv) (platforms.CmdResult, error),
	env platforms.CmdEnv, //nolint:gocritic // test helper mirrors the handler signature
	active *playlists.Playlist,
) *playlists.Playlist {
	t.Helper()
	queue := make(chan *playlists.Playlist, 1)
	env.ServiceCtx = t.Context()
	env.Cfg = &config.Instance{}
	env.Playlist = playlists.PlaylistController{Active: active, Queue: queue}
	result, err := cmd(newPlaylistTestPlatform(), env)
	require.NoError(t, err)
	require.True(t, result.PlaylistChanged)
	queued := <-queue
	require.NotNil(t, queued)
	return queued
}

// TestPlaylistMove_UntrustedCallerNarrowsTrustedPlaylist pins #1536: a script
// that lost trust can still move the open playlist, but the item it lands on
// runs untrusted rather than with the playlist's trust.
func TestPlaylistMove_UntrustedCallerNarrowsTrustedPlaylist(t *testing.T) {
	t.Parallel()

	for name, move := range playlistMoveRoutes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active, _ := makePlaylistEnv()
			queued := move(t, platforms.CmdEnv{Unsafe: true}, active)
			assert.True(t, queued.Unsafe, "the moved playlist must not run items trusted")
			assert.False(t, active.Unsafe, "the open playlist value itself is not mutated")
		})
	}
}

// TestPlaylistMove_BoundedCallerNarrowsUnboundedPlaylist pins the command
// bound side of #1536: a caller bounded to a few commands cannot make an item
// run under the playlist's wider bound.
func TestPlaylistMove_BoundedCallerNarrowsUnboundedPlaylist(t *testing.T) {
	t.Parallel()

	policy := tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch, zapscript.ZapScriptCmdPlaylistPlay)
	for name, move := range playlistMoveRoutes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active, _ := makePlaylistEnv()
			queued := move(t, platforms.CmdEnv{AllowedCommands: policy}, active)
			assert.Equal(t, policy.Names(), queued.AllowedCommands.Names())
			assert.False(t, queued.AllowedCommands.Allows("execute"))
		})
	}
}

// TestPlaylistMove_TrustedCallerNeverWidensPlaylist pins that narrowing only
// goes one way: a trusted, unbounded caller moving an untrusted, bounded
// playlist leaves its items exactly as restricted as they were.
func TestPlaylistMove_TrustedCallerNeverWidensPlaylist(t *testing.T) {
	t.Parallel()

	policy := tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch)
	for name, move := range playlistMoveRoutes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active, _ := makePlaylistEnv()
			active.Unsafe = true
			active.AllowedCommands = policy
			queued := move(t, platforms.CmdEnv{}, active)
			assert.True(t, queued.Unsafe)
			assert.Equal(t, policy.Names(), queued.AllowedCommands.Names())
		})
	}
}

// TestPlaylistMove_UntrustedPlaylistDrivesItself pins the case the rule has
// to keep: an item of an untrusted playlist moving its own playlist carries
// the same trust as the playlist, so it moves as before.
func TestPlaylistMove_UntrustedPlaylistDrivesItself(t *testing.T) {
	t.Parallel()

	for name, move := range playlistMoveRoutes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active, _ := makePlaylistEnv()
			active.Unsafe = true
			queued := move(t, platforms.CmdEnv{Unsafe: true}, active)
			assert.True(t, queued.Unsafe)
			assert.True(t, queued.AllowedCommands.Unrestricted())
		})
	}
}

// TestRunCommand_UnsafeTokenGotoNarrowsTrustedPlaylist runs the #1536 path
// end to end: an untrusted token running playlist.goto against a trusted open
// playlist queues an update whose item launches untrusted.
func TestRunCommand_UnsafeTokenGotoNarrowsTrustedPlaylist(t *testing.T) {
	t.Parallel()

	active, queue := makePlaylistEnv()
	_, err := RunCommand(
		t.Context(),
		newPlaylistTestPlatform(),
		&config.Instance{},
		playlists.PlaylistController{Active: active, Queue: queue},
		tokens.Token{Unsafe: true},
		zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistGoto, Args: []string{"3"}},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)
	require.NoError(t, err)
	queued := <-queue
	assert.Equal(t, 2, queued.Index)
	assert.True(t, queued.Unsafe)
}

func TestCmdPlaylistStop_BackgroundSlot(t *testing.T) {
	t.Parallel()

	// StopActiveLauncher is NOT mocked — a call to it would panic the test.
	mp := newPlaylistTestPlatform()

	pls, queue := makePlaylistEnv()
	pls.Slot = "background"

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: bgAdvArgs()},
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Nil(t, result.Playlist)

	queued := <-queue
	require.NotNil(t, queued)
	assert.True(t, queued.Clear, "clear sentinel must be set for background stop")
}

func TestCmdPlaylistStop_NothingActiveIsANoOp(t *testing.T) {
	t.Parallel()

	// StopActiveLauncher is NOT mocked: stopping nothing must not touch the
	// launcher.
	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	assert.False(t, result.PlaylistChanged)
	assert.Empty(t, queue)
	mp.AssertExpectations(t)
}

func TestCmdPlaylistStop_PrimarySlotStopsBeforeClearing(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	pls, queue := makePlaylistEnv()
	mp.On("StopActiveLauncher", platforms.StopForMenu).Run(func(_ mock.Arguments) {
		assert.Empty(t, queue, "the playlist must not be cleared before the game has stopped")
	}).Return(nil).Once()

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	assert.Nil(t, result.Playlist)

	queued := <-queue
	require.NotNil(t, queued)
	assert.True(t, queued.Clear, "clear sentinel must be set once the game has stopped")
	mp.AssertExpectations(t)
}

// TestCmdPlaylistStop_OwnCancellationIsNotAFailure covers a stop issued while
// a playlist item is still launching. Stopping the launcher cancels the
// launcher context, and the clear was then queued through a select that gave
// up as soon as that same context was done. If the playlist handler was not
// ready to receive at that instant, the stop reported "context canceled" -
// and could leave the clear unqueued - for a stop that had worked.
func TestCmdPlaylistStop_OwnCancellationIsNotAFailure(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	pls, _ := makePlaylistEnv()
	queue := make(chan *playlists.Playlist)
	launcherCtx, cancelLauncher := context.WithCancel(t.Context())
	defer cancelLauncher()
	mp.On("StopActiveLauncher", platforms.StopForMenu).Run(func(_ mock.Arguments) {
		// What stopping the real launcher does to its context.
		cancelLauncher()
	}).Return(nil).Once()

	received := make(chan *playlists.Playlist, 1)
	go func() {
		// The handler is busy with the launch being stopped, so it is not
		// ready to receive until a moment after the stop.
		time.Sleep(50 * time.Millisecond)
		received <- <-queue
	}()

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Playlist:    playlists.PlaylistController{Active: pls, Queue: queue},
		LauncherCtx: launcherCtx,
		ServiceCtx:  t.Context(),
	})
	require.NoError(t, err, "a stop that reached its end state must report success")
	assert.True(t, result.PlaylistChanged)

	select {
	case queued := <-received:
		require.NotNil(t, queued)
		assert.True(t, queued.Clear, "the clear must still be queued")
	case <-time.After(2 * time.Second):
		t.Fatal("the playlist clear was never queued")
	}
	mp.AssertExpectations(t)
}

// TestCmdPlaylistStop_ServiceShutdownStillAbandonsTheClear keeps the bound
// on the fix above. With the launcher context no longer watched, the clear
// waits for the playlist handler; a service shutting down must still end
// that wait rather than leave the command blocked on a queue nobody reads.
func TestCmdPlaylistStop_ServiceShutdownStillAbandonsTheClear(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	pls, _ := makePlaylistEnv()
	queue := make(chan *playlists.Playlist) // nobody ever receives
	serviceCtx, stopService := context.WithCancel(t.Context())
	mp.On("StopActiveLauncher", platforms.StopForMenu).Run(func(_ mock.Arguments) {
		stopService()
	}).Return(nil).Once()

	done := make(chan error, 1)
	go func() {
		_, err := cmdPlaylistStop(mp, platforms.CmdEnv{
			Playlist:   playlists.PlaylistController{Active: pls, Queue: queue},
			ServiceCtx: serviceCtx,
		})
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("a stopping service must not leave playlist.stop blocked")
	}
}

// A stop the platform could not carry out leaves the game running. The
// playlist belongs to that game and must stay attached to it; a clear queued
// beforehand could not be taken back.
func TestCmdPlaylistStop_PrimarySlotKeepsPlaylistWhenStopFails(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	pls, queue := makePlaylistEnv()
	mp.On("StopActiveLauncher", platforms.StopForMenu).Return(platforms.ErrStopFailed).Once()

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.ErrorIs(t, err, platforms.ErrStopFailed)
	assert.False(t, result.PlaylistChanged)
	assert.Empty(t, queue, "the game is still running, so its playlist stays")
	mp.AssertExpectations(t)
}

// Only ErrStopFailed means the game is still up. Any other stop error is
// reported, but the media is treated as gone and the playlist cleared with it,
// as it always was.
func TestCmdPlaylistStop_PrimarySlotClearsOnOtherStopErrors(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	pls, queue := makePlaylistEnv()
	stopErr := errors.New("launcher exited with status 1")
	mp.On("StopActiveLauncher", platforms.StopForMenu).Return(stopErr).Once()

	result, err := cmdPlaylistStop(mp, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.ErrorIs(t, err, stopErr)
	assert.True(t, result.PlaylistChanged)
	assert.Nil(t, result.Playlist)

	queued := <-queue
	require.NotNil(t, queued)
	assert.True(t, queued.Clear)
}

func TestCmdPlaylistPause_BackgroundSlot(t *testing.T) {
	t.Parallel()

	// StopActiveLauncher is NOT mocked — a call to it would panic the test.
	mp := newPlaylistTestPlatform()

	pls, queue := makePlaylistEnv()
	pls.Slot = "background"
	pls.Playing = true

	result, err := cmdPlaylistPause(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: bgAdvArgs()},
		Playlist: playlists.PlaylistController{Background: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.False(t, result.Playlist.Playing, "paused playlist must have Playing=false")
	<-queue
}

func TestCmdPlaylistPause_PrimaryNativeAudioPreservesLauncher(t *testing.T) {
	t.Parallel()

	// StopActiveLauncher is NOT mocked — a call to it would panic the test.
	mp := newPlaylistTestPlatform()
	playback := &playlistPlaybackStub{state: audio.PlaybackState{
		Path:    "track.mp3",
		Playing: true,
	}}
	pls, queue := makePlaylistEnv()
	pls.Playing = true

	result, err := cmdPlaylistPause(mp, platforms.CmdEnv{
		PlaybackManager: playback,
		Playlist:        playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.False(t, result.Playlist.Playing)
	<-queue
}

func TestCmdPlaylistPause_PrimaryNonAudioStopsLauncher(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	mp.On("StopActiveLauncher", platforms.StopForMenu).Return(nil).Once()
	pls, queue := makePlaylistEnv()
	pls.Playing = true

	result, err := cmdPlaylistPause(mp, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{Active: pls, Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	<-queue
	mp.AssertExpectations(t)
}

// initTestLauncherCache seeds GlobalLauncherCache with a launcher that accepts
// the given extensions (no folder restriction) and cleans up after the test.
// Call from non-parallel tests only, since the cache is global.
func initTestLauncherCache(t *testing.T, extensions []string) {
	t.Helper()
	helpers.GlobalLauncherCache.InitializeFromSlice([]platforms.Launcher{
		{ID: "test-launcher", Extensions: extensions},
	})
	t.Cleanup(func() { helpers.GlobalLauncherCache.InitializeFromSlice(nil) })
}

func TestReadPlaylistFolder_ReturnsItems(t *testing.T) {
	initTestLauncherCache(t, []string{".nes", ".sfc", ".md"})

	dir := t.TempDir()
	for _, name := range []string{"alpha.nes", "beta.sfc", "gamma.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte{}, 0o600))
	}

	mp := mocks.NewMockPlatform()
	items, err := readPlaylistFolder(&config.Instance{}, mp, dir, nil)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, "alpha", items[0].Name)
	assert.Equal(t, filepath.Join(dir, "alpha.nes"), items[0].ZapScript)
}

func TestReadPlaylistFolder_HiddenFilesSkipped(t *testing.T) {
	initTestLauncherCache(t, []string{".rom"})

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte{}, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "visible.rom"), []byte{}, 0o600))

	mp := mocks.NewMockPlatform()
	items, err := readPlaylistFolder(&config.Instance{}, mp, dir, nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "visible", items[0].Name)
}

func TestReadPlaylistFolder_NonPlayableFilesFiltered(t *testing.T) {
	initTestLauncherCache(t, []string{".mp3", ".ogg", ".flac"})

	dir := t.TempDir()
	for _, name := range []string{"track1.mp3", "track2.ogg", "cover.jpg", "notes.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte{}, 0o600))
	}

	mp := mocks.NewMockPlatform()
	items, err := readPlaylistFolder(&config.Instance{}, mp, dir, nil)
	require.NoError(t, err)
	require.Len(t, items, 2, "only .mp3 and .ogg should survive the launcher filter")
	assert.Equal(t, "track1", items[0].Name)
	assert.Equal(t, "track2", items[1].Name)
}

func TestReadPlaylistFolder_AllFilesFilteredReturnsError(t *testing.T) {
	initTestLauncherCache(t, []string{".mp3"})

	dir := t.TempDir()
	// Only cover art — no matching audio files
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte{}, 0o600))

	mp := mocks.NewMockPlatform()
	_, err := readPlaylistFolder(&config.Instance{}, mp, dir, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no valid files found")
}

func TestReadPlaylistFolder_EmptyDir(t *testing.T) {
	t.Parallel()

	_, err := readPlaylistFolder(nil, nil, t.TempDir(), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no valid files found")
}

func TestCommandSlot_InvalidSlotReturnsError(t *testing.T) {
	t.Parallel()

	var aa zapscript.AdvArgs
	aa = aa.With(zapscript.KeySlot, "badvalue")
	_, err := cmdPlaylistNext(nil, platforms.CmdEnv{
		Cmd:      zapscript.Command{AdvArgs: aa},
		Playlist: playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "normalize media slot")
}

func TestLoadPlaylist_JSONArg(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)

	jsonArg := `{"id":"list-1","name":"My List",` +
		`"items":[{"name":"Track A","zapscript":"**test.a"},{"name":"Track B","zapscript":"**test.b"}]}`
	result, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonArg}},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, "list-1", result.Playlist.ID)
	assert.Equal(t, "My List", result.Playlist.Name)
	require.Len(t, result.Playlist.Items, 2)
	assert.Equal(t, "Track A", result.Playlist.Items[0].Name)
	<-queue
}

// repeatAdvArgs returns AdvArgs with the repeat key set.
func repeatAdvArgs(repeat string) zapscript.AdvArgs {
	var aa zapscript.AdvArgs
	return aa.With(zapscript.KeyRepeat, repeat)
}

// jsonPlaylistArg is a minimal playlist JSON arg for repeat tests.
const jsonPlaylistArg = `{"id":"rpt","name":"Repeat Test",` +
	`"items":[{"name":"T1","zapscript":"**t1"},{"name":"T2","zapscript":"**t2"}]}`

func TestLoadPlaylist_RepeatOff_DefaultBehaviourNoLoop(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)
	result, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonPlaylistArg}},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.False(t, result.Playlist.Loop, "absent repeat means no loop")
	assert.False(t, result.Playlist.LoopOne)
	<-queue
}

func TestLoadPlaylist_RepeatAll_SetsLoop(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)
	result, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonPlaylistArg}, AdvArgs: repeatAdvArgs("all")},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.True(t, result.Playlist.Loop)
	assert.False(t, result.Playlist.LoopOne)
	<-queue
}

func TestLoadPlaylist_RepeatOne_SetsLoopOne(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)
	result, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonPlaylistArg}, AdvArgs: repeatAdvArgs("one")},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.False(t, result.Playlist.Loop)
	assert.True(t, result.Playlist.LoopOne)
	<-queue
}

func TestLoadPlaylist_RepeatAllWithShuffle_BothApply(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)
	var aa zapscript.AdvArgs
	aa = aa.With(zapscript.KeyRepeat, "all")
	aa = aa.With(zapscript.KeyMode, "shuffle")
	result, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonPlaylistArg}, AdvArgs: aa},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.True(t, result.Playlist.Loop, "repeat=all should set Loop")
	assert.False(t, result.Playlist.LoopOne)
	assert.True(t, result.Playlist.Shuffled, "mode=shuffle applies to an inline playlist too")
	assert.Equal(t, []string{"**t1", "**t2"}, playlists.ItemScripts(result.Playlist.Original),
		"the order the items loaded in is kept")
	assert.ElementsMatch(t, []string{"**t1", "**t2"}, playlists.ItemScripts(result.Playlist.Items))
	<-queue
}

func TestLoadPlaylist_InvalidRepeat_ReturnsError(t *testing.T) {
	t.Parallel()

	mp := newPlaylistTestPlatform()
	queue := make(chan *playlists.Playlist, 1)
	_, err := cmdPlaylistLoad(mp, platforms.CmdEnv{
		Cmd:      zapscript.Command{Args: []string{jsonPlaylistArg}, AdvArgs: repeatAdvArgs("forever")},
		Cfg:      &config.Instance{},
		Playlist: playlists.PlaylistController{Queue: queue},
	})
	require.Error(t, err, "invalid repeat value must be rejected")
}

func TestReadPlaylistFolder_EmptyPath(t *testing.T) {
	t.Parallel()

	_, err := readPlaylistFolder(nil, nil, "", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no playlist path specified")
}

func TestReadPlaylistFolder_NonexistentPath(t *testing.T) {
	t.Parallel()

	_, err := readPlaylistFolder(nil, nil, filepath.Join("nonexistent", "path", "12345"), nil)
	require.Error(t, err)
}

// threePlaylistItems matches the contents written by writePlsFile.
func threePlaylistItems() []playlists.PlaylistItem {
	return []playlists.PlaylistItem{
		{Name: "Item 1", ZapScript: "**test1"},
		{Name: "Item 2", ZapScript: "**test2"},
		{Name: "Item 3", ZapScript: "**test3"},
	}
}

// writePlsFile writes a playlist file and returns its path. The path is also
// the ID the playlist loads with, so it is what a token names to reach it.
func writePlsFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.pls")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func writeThreeItemPls(t *testing.T) string {
	t.Helper()
	return writePlsFile(t, `[playlist]
File1=**test1
Title1=Item 1
File2=**test2
Title2=Item 2
File3=**test3
Title3=Item 3`)
}

// playScanEnv is the environment a token carrying "playlist.play:<path>"
// produces. slot is optional; empty means the command names no slot.
func playScanEnv(
	t *testing.T, path, slot string, controller playlists.PlaylistController,
) platforms.CmdEnv {
	t.Helper()
	cmd := zapscript.Command{Name: "playlist.play", Args: []string{path}}
	if slot != "" {
		cmd.AdvArgs = cmd.AdvArgs.With(zapscript.KeySlot, slot)
	}
	return platforms.CmdEnv{
		ServiceCtx: t.Context(),
		Cfg:        &config.Instance{},
		Cmd:        cmd,
		Playlist:   controller,
	}
}

// TestCmdPlaylistPlay_AdvancesActivePlaylistOnRepeatScan is the behaviour
// issue #1443 asks for: scanning the token of the playlist already playing
// moves it on instead of starting it over.
func TestCmdPlaylistPlay_AdvancesActivePlaylistOnRepeatScan(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	active := &playlists.Playlist{
		ID:      plsFile,
		Name:    "test",
		Items:   threePlaylistItems(),
		Index:   0,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	assert.True(t, result.PlaylistChanged)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 1, result.Playlist.Index, "a repeat scan moves to the next item")
	assert.True(t, result.Playlist.Playing)
	assert.False(t, result.Playlist.ForceRelaunch)
	queued := <-queue
	assert.Equal(t, 1, queued.Index)
	assert.Equal(t, plsFile, queued.ID)
}

func TestCmdPlaylistPlay_WrapsActivePlaylistAfterTheLastItem(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	// The playlist is in an order of its own, so wrapping to its first item
	// cannot be confused with the first item of a freshly loaded copy.
	active := &playlists.Playlist{
		ID: plsFile,
		Items: []playlists.PlaylistItem{
			{Name: "Item 3", ZapScript: "**test3"},
			{Name: "Item 1", ZapScript: "**test1"},
			{Name: "Item 2", ZapScript: "**test2"},
		},
		Index:   2,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 0, result.Playlist.Index, "the item after the last is the first")
	assert.Equal(t, "**test3", result.Playlist.Current().ZapScript)
	<-queue
}

// TestCmdPlaylistPlay_ResumesPausedPlaylistItNames pins the case persistent
// playlist state depends on: a playlist that is not playing starts where it
// left off rather than skipping the item it is sitting on.
func TestCmdPlaylistPlay_ResumesPausedPlaylistItNames(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	active := &playlists.Playlist{
		ID:      plsFile,
		Items:   threePlaylistItems(),
		Index:   2,
		Playing: false,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 2, result.Playlist.Index, "a paused playlist keeps its position")
	assert.True(t, result.Playlist.Playing)
	queued := <-queue
	assert.Equal(t, 2, queued.Index)
	assert.True(t, queued.Playing)
}

// TestCmdPlaylistPlay_DoesNotAdvanceAnUnrelatedPlaylist checks the identity
// rule: another playlist being active is no reason to skip an item of the one
// the token names.
func TestCmdPlaylistPlay_DoesNotAdvanceAnUnrelatedPlaylist(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	unrelated := &playlists.Playlist{
		ID:      "some other playlist",
		Items:   threePlaylistItems(),
		Index:   1,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: unrelated, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, plsFile, result.Playlist.ID)
	assert.Equal(t, 0, result.Playlist.Index, "a playlist that was not active starts at its first item")
	assert.Equal(t, 1, unrelated.Index, "the playlist that was active is left alone")
	queued := <-queue
	assert.Equal(t, plsFile, queued.ID)
}

// TestCmdPlaylistPlay_KeepsTheOrderTheActivePlaylistIsPlaying pins that the
// freshly loaded copy is discarded. A shuffled playlist draws a new order
// every time it loads, and "next" only means something against the order the
// playlist is actually playing in.
func TestCmdPlaylistPlay_KeepsTheOrderTheActivePlaylistIsPlaying(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	shuffled := []playlists.PlaylistItem{
		{Name: "Item 3", ZapScript: "**test3"},
		{Name: "Item 1", ZapScript: "**test1"},
		{Name: "Item 2", ZapScript: "**test2"},
	}
	active := &playlists.Playlist{ID: plsFile, Items: shuffled, Index: 0, Playing: true}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, shuffled, result.Playlist.Items)
	assert.Equal(t, "**test1", result.Playlist.Current().ZapScript)
	<-queue
}

// TestCmdPlaylistPlay_SingleItemPlaylistRelaunchesItsItem covers the playlist
// that wraps onto the item it is already on, which the queue would otherwise
// drop as no change.
func TestCmdPlaylistPlay_SingleItemPlaylistRelaunchesItsItem(t *testing.T) {
	t.Parallel()

	plsFile := writePlsFile(t, `[playlist]
File1=**test1
Title1=Item 1`)
	active := &playlists.Playlist{
		ID:      plsFile,
		Items:   []playlists.PlaylistItem{{Name: "Item 1", ZapScript: "**test1"}},
		Index:   0,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 0, result.Playlist.Index)
	queued := <-queue
	assert.True(t, queued.ForceRelaunch, "a playlist of one must still relaunch its item")
}

func TestCmdPlaylistPlay_AdvancesTheBackgroundPlaylistItNames(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	background := &playlists.Playlist{
		ID:      plsFile,
		Items:   threePlaylistItems(),
		Index:   1,
		Playing: true,
		Slot:    mediaslot.Background,
	}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(),
		playScanEnv(t, plsFile, mediaslot.Background,
			playlists.PlaylistController{Background: background, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 2, result.Playlist.Index)
	assert.Equal(t, mediaslot.Background, result.Playlist.Slot)
	queued := <-queue
	assert.Equal(t, 2, queued.Index)
	assert.Equal(t, mediaslot.Background, queued.Slot)
}

// TestCmdPlaylistPlay_DoesNotAdvanceAnUnidentifiedJSONPlaylist checks that a
// playlist written inline with no "id" is not mistaken for another one. Two
// such playlists both load with an empty ID, so matching on it alone would
// make a card naming the second playlist advance the first.
func TestCmdPlaylistPlay_DoesNotAdvanceAnUnidentifiedJSONPlaylist(t *testing.T) {
	t.Parallel()

	active := &playlists.Playlist{
		ID:      "",
		Name:    "discs",
		Items:   threePlaylistItems(),
		Index:   0,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)
	other := `{"name":"ports","items":[{"name":"Only","zapscript":"**only"}]}`

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, other, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, "ports", result.Playlist.Name, "the playlist the token names is the one that plays")
	assert.Equal(t, 0, result.Playlist.Index)
	require.Len(t, result.Playlist.Items, 1)
	assert.Equal(t, "**only", result.Playlist.Items[0].ZapScript)
	assert.Equal(t, 0, active.Index, "the playlist that was active is left alone")
	<-queue
}

// TestCmdPlaylistPlay_RelaunchesWhenTheNextItemRepeatsTheCurrent covers a
// playlist whose next item is the same as the one playing. The queue drops an
// update whose current item and playing state are unchanged, so without a
// forced relaunch the advance is thrown away and the playlist never moves.
func TestCmdPlaylistPlay_RelaunchesWhenTheNextItemRepeatsTheCurrent(t *testing.T) {
	t.Parallel()

	plsFile := writeThreeItemPls(t)
	repeated := playlists.PlaylistItem{Name: "Item 1", ZapScript: "**test1"}
	active := &playlists.Playlist{
		ID:      plsFile,
		Items:   []playlists.PlaylistItem{repeated, repeated, {Name: "Item 2", ZapScript: "**test2"}},
		Index:   0,
		Playing: true,
	}
	queue := make(chan *playlists.Playlist, 1)

	_, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, plsFile, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	queued := <-queue
	assert.Equal(t, 1, queued.Index)
	assert.True(t, queued.ForceRelaunch, "an advance onto the same item must still relaunch it")
}

// TestCmdPlaylistPlay_EmptyActivePlaylistDoesNotForceRelaunch covers the
// playlist with nothing in it. Advancing has nowhere to go, and forcing the
// relaunch would hand the launcher an empty item on every scan.
func TestCmdPlaylistPlay_EmptyActivePlaylistDoesNotForceRelaunch(t *testing.T) {
	t.Parallel()

	arg := `{"id":"empty","name":"empty","items":[]}`
	active := &playlists.Playlist{ID: "empty", Name: "empty", Index: 0, Playing: true}
	queue := make(chan *playlists.Playlist, 1)

	result, err := cmdPlaylistPlay(newPlaylistTestPlatform(), playScanEnv(t, arg, "",
		playlists.PlaylistController{Active: active, Queue: queue}))

	require.NoError(t, err)
	require.NotNil(t, result.Playlist)
	assert.Equal(t, 0, result.Playlist.Index)
	queued := <-queue
	assert.Empty(t, queued.Items)
	assert.False(t, queued.ForceRelaunch, "an empty playlist has no item to relaunch")
}

// TestCmdPlaylistNext_RelaunchesWhenTheNextItemRepeatsTheCurrent covers the
// playlist whose next item is the one already playing. The queue drops an
// update whose current item and playing state are unchanged, so without a
// forced relaunch the command moved nothing and launched nothing.
func TestCmdPlaylistNext_RelaunchesWhenTheNextItemRepeatsTheCurrent(t *testing.T) {
	t.Parallel()

	repeated := playlists.PlaylistItem{Name: "Item 1", ZapScript: "**test1"}
	tests := []struct {
		name  string
		items []playlists.PlaylistItem
		index int
	}{
		{
			name:  "a playlist of one wraps onto its only item",
			items: []playlists.PlaylistItem{repeated},
			index: 0,
		},
		{
			name:  "a playlist listing the same item twice",
			items: []playlists.PlaylistItem{repeated, repeated, {Name: "Item 2", ZapScript: "**test2"}},
			index: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			active := &playlists.Playlist{ID: "pls", Items: tt.items, Index: 0, Playing: true}
			queue := make(chan *playlists.Playlist, 1)

			result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
				Playlist: playlists.PlaylistController{Active: active, Queue: queue},
			})

			require.NoError(t, err)
			require.NotNil(t, result.Playlist)
			assert.Equal(t, tt.index, result.Playlist.Index)
			queued := <-queue
			assert.Equal(t, tt.index, queued.Index)
			assert.True(t, queued.ForceRelaunch, "an advance onto the same item must still relaunch it")
		})
	}
}

// TestCmdPlaylistPrevious_RelaunchesWhenThePreviousItemRepeatsTheCurrent is
// the same case as its next counterpart, the other way round. The early
// restart only covers native playback past its threshold, so a playlist of
// games reaches the move itself.
func TestCmdPlaylistPrevious_RelaunchesWhenThePreviousItemRepeatsTheCurrent(t *testing.T) {
	t.Parallel()

	repeated := playlists.PlaylistItem{Name: "Item 1", ZapScript: "**test1"}
	tests := []struct {
		name  string
		items []playlists.PlaylistItem
		from  int
		index int
	}{
		{
			name:  "a playlist of one wraps onto its only item",
			items: []playlists.PlaylistItem{repeated},
			from:  0,
			index: 0,
		},
		{
			name:  "a playlist listing the same item twice",
			items: []playlists.PlaylistItem{repeated, repeated, {Name: "Item 2", ZapScript: "**test2"}},
			from:  1,
			index: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			active := &playlists.Playlist{ID: "pls", Items: tt.items, Index: tt.from, Playing: true}
			queue := make(chan *playlists.Playlist, 1)

			result, err := cmdPlaylistPrevious(nil, platforms.CmdEnv{
				Playlist: playlists.PlaylistController{Active: active, Queue: queue},
			})

			require.NoError(t, err)
			require.NotNil(t, result.Playlist)
			assert.Equal(t, tt.index, result.Playlist.Index)
			queued := <-queue
			assert.Equal(t, tt.index, queued.Index)
			assert.True(t, queued.ForceRelaunch, "a step back onto the same item must still relaunch it")
		})
	}
}

func launching() bool { return true }

// While a launch holds the launch lock, a playlist update that would start
// another launch is refused and the playlist stays where it is. Moving it
// anyway leaves it claiming an item that never launched while the earlier
// item's media plays.
func TestPlaylistMovesRefusedWhileLaunching(t *testing.T) {
	t.Parallel()

	cases := map[string]func(env platforms.CmdEnv) (platforms.CmdResult, error){
		"next":     func(env platforms.CmdEnv) (platforms.CmdResult, error) { return cmdPlaylistNext(nil, env) },
		"previous": func(env platforms.CmdEnv) (platforms.CmdResult, error) { return cmdPlaylistPrevious(nil, env) },
		"goto": func(env platforms.CmdEnv) (platforms.CmdResult, error) {
			env.Cmd = zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistGoto, Args: []string{"3"}}
			return cmdPlaylistGoto(nil, env)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pls, queue := makePlaylistEnv()
			pls.Playing = true

			_, err := run(platforms.CmdEnv{
				Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
				LaunchInProgress: launching,
			})

			require.ErrorIs(t, err, servicestate.ErrLaunchInProgress)
			assert.Empty(t, queue, "a refused move queues nothing")
			assert.Equal(t, 0, pls.Index)
		})
	}
}

// Starting a paused playlist, or replacing the open one with a new playing
// playlist, starts a launch too.
func TestPlaylistPlayRefusedWhileLaunching(t *testing.T) {
	t.Parallel()

	t.Run("paused playlist", func(t *testing.T) {
		t.Parallel()
		pls, queue := makePlaylistEnv()
		_, err := cmdPlaylistPlay(nil, platforms.CmdEnv{
			Cmd:              zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistPlay},
			Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
			LaunchInProgress: launching,
		})
		require.ErrorIs(t, err, servicestate.ErrLaunchInProgress)
		assert.Empty(t, queue)
	})
	t.Run("new playlist", func(t *testing.T) {
		t.Parallel()
		queue := make(chan *playlists.Playlist, 1)
		pl := mocks.NewMockPlatform()
		pl.SetupBasicMock()
		_, err := cmdPlaylistPlay(pl, platforms.CmdEnv{
			Cfg: &config.Instance{},
			Cmd: zapscript.Command{
				Name: zapscript.ZapScriptCmdPlaylistPlay,
				Args: []string{`{"id":"new","items":[{"zapscript":"**echo:a"}]}`},
			},
			Playlist:         playlists.PlaylistController{Queue: queue},
			LaunchInProgress: launching,
		})
		require.ErrorIs(t, err, servicestate.ErrLaunchInProgress)
		assert.Empty(t, queue)
	})
}

// Updates that start no launch still go through while one is in progress: the
// play the picker sends after its goto started the item, pausing, and moving
// the cursor of a paused playlist.
func TestPlaylistUpdatesThatLaunchNothingPassWhileLaunching(t *testing.T) {
	t.Parallel()

	t.Run("play on a playlist already playing that item", func(t *testing.T) {
		t.Parallel()
		pls, queue := makePlaylistEnv()
		pls.Playing = true
		_, err := cmdPlaylistPlay(nil, platforms.CmdEnv{
			Cmd:              zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistPlay},
			Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
			LaunchInProgress: launching,
		})
		require.NoError(t, err)
		assert.Len(t, queue, 1)
	})
	t.Run("pause", func(t *testing.T) {
		t.Parallel()
		pls, queue := makePlaylistEnv()
		pls.Playing = true
		pl := mocks.NewMockPlatform()
		pl.On("StopActiveLauncher", mock.Anything).Return(nil)
		_, err := cmdPlaylistPause(pl, platforms.CmdEnv{
			Cmd:              zapscript.Command{Name: zapscript.ZapScriptCmdPlaylistPause},
			Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
			LaunchInProgress: launching,
		})
		require.NoError(t, err)
		assert.Len(t, queue, 1)
	})
	t.Run("next on a paused playlist", func(t *testing.T) {
		t.Parallel()
		pls, queue := makePlaylistEnv()
		result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
			Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
			LaunchInProgress: launching,
		})
		require.NoError(t, err)
		assert.Equal(t, 1, result.Playlist.Index)
	})
	t.Run("next with no launch in progress", func(t *testing.T) {
		t.Parallel()
		pls, queue := makePlaylistEnv()
		pls.Playing = true
		result, err := cmdPlaylistNext(nil, platforms.CmdEnv{
			Playlist:         playlists.PlaylistController{Active: pls, Queue: queue},
			LaunchInProgress: func() bool { return false },
		})
		require.NoError(t, err)
		assert.Equal(t, 1, result.Playlist.Index)
	})
}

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
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/runfailure"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// recordHistory replaces the env's AddHistory expectation with one that hands
// every written entry to the returned channel.
func (env *runFailedEnv) recordHistory(t *testing.T) <-chan database.HistoryEntry {
	t.Helper()
	written := make(chan database.HistoryEntry, 8)
	env.userDB.ExpectedCalls = nil
	env.userDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	env.userDB.On("GetSupportedZapLinkHosts").Return([]string{}, nil).Maybe()
	env.userDB.On("AddHistory", mock.Anything).Run(func(args mock.Arguments) {
		he, ok := args.Get(0).(*database.HistoryEntry)
		require.True(t, ok)
		written <- *he
	}).Return(nil)
	return written
}

func waitHistory(t *testing.T, written <-chan database.HistoryEntry) database.HistoryEntry {
	t.Helper()
	select {
	case he := <-written:
		return he
	case <-time.After(runFailedTimeout):
		t.Fatal("no history entry was written")
		return database.HistoryEntry{}
	}
}

func TestHandleQueuedToken_HistoryRecordsSourceAndFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		setup    func(env *runFailedEnv)
		name     string
		source   string
		text     string
		category string
		message  string
		success  bool
	}{
		{name: "success", source: tokens.SourceReader, text: "**echo:hi", success: true},
		{
			// Disabled execution has always been recorded as a success.
			name: "disabled", source: tokens.SourceAPI, text: "**echo:hi", success: true,
			setup: func(env *runFailedEnv) { env.svc.State.SetRunZapScript(false) },
		},
		{
			name: "launch error", source: tokens.SourceReader, text: "**nonexistent.cmd",
			category: models.ErrorCategoryInvalidScript, message: "unknown command",
		},
		{
			name: "parse error", source: tokens.SourceReader, text: "**echo:[[1",
			category: models.ErrorCategoryInvalidScript, message: "ZapScript is invalid",
		},
		{
			name: "invalid next action", source: tokens.SourceAPI, text: "**write:",
			category: models.ErrorCategoryInvalidScript, message: "ZapScript is invalid",
		},
		{
			name: "blocked next action", source: tokens.SourceAPI, text: "**write:payload",
			category: models.ErrorCategoryBlocked, message: "ZapScript execution was blocked",
			setup: func(env *runFailedEnv) {
				require.NoError(t, env.svc.Config.LoadTOML("[zapscript]\nblock_commands = [\"write\"]\n"))
			},
		},
		{
			name: "profile required", source: tokens.SourceReader, text: "**launch.system:nes",
			category: models.ErrorCategoryBlocked, message: "a profile must be chosen first",
			setup: func(env *runFailedEnv) { env.svc.Config.SetProfilesRequireForLaunch(true) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := setupRunFailedEnv(t)
			env.player.On("PlayBytes", mock.Anything).Return(nil).Maybe()
			written := env.recordHistory(t)
			if tt.setup != nil {
				tt.setup(env)
			}

			runErr := waitRunCompletion(t, env.queue(t, tt.source, tt.text))
			he := waitHistory(t, written)
			env.svc.BackgroundWG.Wait()

			assert.Equal(t, tt.source, he.Source)
			assert.Equal(t, "reader-1", he.ReaderID)
			assert.Equal(t, tt.success, he.Success)
			assert.Equal(t, tt.category, he.FailureCategory)
			assert.Equal(t, tt.message, he.FailureMessage)
			if !tt.success {
				// History reports exactly what run.failed does.
				category, message := runfailure.Classify(runErr)
				assert.Equal(t, category, he.FailureCategory)
				assert.Equal(t, message, he.FailureMessage)
			} else if runErr != nil {
				require.ErrorIs(t, runErr, state.ErrRunZapScriptDisabled)
			}
		})
	}
}

func TestLaunchPlaylistMedia_HistoryRecordsItemFailure(t *testing.T) {
	t.Parallel()
	env := setupRunFailedEnv(t)
	env.player.On("PlayBytes", mock.Anything).Return(nil).Maybe()
	written := env.recordHistory(t)

	pls := failingPlaylist("deck://abc", 0)
	env.svc.State.SetActivePlaylist(pls)
	launchPlaylistMedia(env.svc, pls, env.player)

	he := waitHistory(t, written)
	assert.False(t, he.Success)
	assert.Equal(t, tokens.SourcePlaylist, he.Source)
	assert.Empty(t, he.ReaderID)
	assert.Equal(t, models.ErrorCategoryInvalidScript, he.FailureCategory)
	assert.Equal(t, "unknown command", he.FailureMessage)
}

// exclusiveAudioPlatform is a platform where a game and Core cannot both have
// the sound output.
type exclusiveAudioPlatform struct {
	*mocks.MockPlatform
}

func (exclusiveAudioPlatform) ExclusiveAudio() bool { return true }

func TestHeldScanSound_LeavesSoundToGameStartedMeanwhile(t *testing.T) {
	t.Parallel()

	env := setupRunFailedEnv(t)
	pl, ok := env.svc.Platform.(*mocks.MockPlatform)
	require.True(t, ok)
	env.svc.Platform = exclusiveAudioPlatform{pl}
	plays := 0

	newHeldScanSound(env.svc, func() { plays++ }).Play()
	assert.Equal(t, 1, plays)

	held := newHeldScanSound(env.svc, func() { plays++ })
	env.svc.State.SetActiveMedia(&models.ActiveMedia{Path: "/games/game.sfc", Name: "Game"})
	held.Play()
	assert.Equal(t, 1, plays, "the game started before the card was written")
}

func TestLaunchQueuedToken_LeavesSoundToRunningGame(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		launcher  string
		exclusive bool
		playing   bool
		wantSound bool
	}{
		{name: "shared output", playing: true, wantSound: true},
		{name: "exclusive output, nothing running", exclusive: true, wantSound: true},
		{name: "exclusive output, game running", exclusive: true, playing: true},
		{
			name: "exclusive output, Core's own music", launcher: platforms.NativeAudioLauncherID,
			exclusive: true, playing: true, wantSound: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := setupRunFailedEnv(t)
			env.player.On("PlayBytes", mock.Anything).Return(nil).Maybe()
			if tt.exclusive {
				pl, ok := env.svc.Platform.(*mocks.MockPlatform)
				require.True(t, ok)
				env.svc.Platform = exclusiveAudioPlatform{pl}
			}
			if tt.playing {
				env.svc.State.SetActiveMedia(&models.ActiveMedia{
					LauncherID: tt.launcher, Path: "/games/game.sfc", Name: "Game",
				})
			}

			env.svc.BackgroundWG.Add(1)
			launchQueuedToken(t.Context(), env.svc,
				tokens.Token{Text: "**echo:hi", Source: tokens.SourceAPI},
				&database.HistoryEntry{}, env.player, true)

			want := 0
			if tt.wantSound {
				want = 1
			}
			env.player.AssertNumberOfCalls(t, "PlayBytes", want)
		})
	}
}

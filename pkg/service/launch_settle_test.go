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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// settlingPlatform is a platform whose launches settle after they return, as
// MiSTer's do. It records the order of launches, settle waits and key presses.
type settlingPlatform struct {
	*mocks.MockPlatform
	events []string
	mu     syncutil.Mutex
}

func (p *settlingPlatform) record(event string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, event)
}

func (p *settlingPlatform) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.events...)
}

func (p *settlingPlatform) WaitForLaunchSettle(context.Context) error {
	p.record("settle")
	return nil
}

func setupSettlingRun(t *testing.T) (*ServiceContext, *settlingPlatform, string) {
	t.Helper()
	svc, mockPlatform, cfg := setupNextActionTestEnv(t)
	require.NoError(t, cfg.LoadTOML(`[zapscript.input]
mode = "unrestricted"`))
	pl := &settlingPlatform{MockPlatform: mockPlatform}
	svc.Platform = pl
	game := filepath.Join(t.TempDir(), "game.chd")
	require.NoError(t, os.WriteFile(game, []byte("rom"), 0o600))
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, game, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Run(func(mock.Arguments) { pl.record("launch") })
	mockPlatform.On("KeyboardPress", mock.Anything).
		Return(nil).Run(func(mock.Arguments) { pl.record("key") }).Maybe()
	return svc, pl, game
}

// A command that follows a launch in the same script waits for the launched
// media to settle first, so input reaches the game rather than the menu.
func TestRunTokenZapScript_CommandAfterLaunchWaitsForSettle(t *testing.T) {
	t.Parallel()
	svc, pl, game := setupSettlingRun(t)

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
	token := tokens.Token{Text: "**launch:" + game + "||**input.keyboard:a", ScanTime: time.Now()}
	require.NoError(t, runTokenZapScript(svc, token, plsc, nil, false))

	assert.Equal(t, []string{"launch", "settle", "key"}, pl.recorded())
}

// A card that only launches returns as soon as the launch does.
func TestRunTokenZapScript_SingleLaunchDoesNotWaitForSettle(t *testing.T) {
	t.Parallel()
	svc, pl, game := setupSettlingRun(t)

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
	token := tokens.Token{Text: "**launch:" + game, ScanTime: time.Now()}
	require.NoError(t, runTokenZapScript(svc, token, plsc, nil, false))

	assert.Equal(t, []string{"launch"}, pl.recorded())
}

// startingPlatform is a platform still starting up, as MiSTer is when a card
// is already on the reader at power-on. Launches wait until ready is closed.
type startingPlatform struct {
	platforms.Platform
	waiting chan struct{}
	ready   chan struct{}
}

func (p *startingPlatform) WaitForLaunchReady(ctx context.Context) error {
	p.waiting <- struct{}{}
	select {
	case <-p.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A card swapped while the first one's launch waits for the platform to start
// wins: the first launch is dropped, and the second is not refused as busy.
func TestHandleQueuedToken_SwappedCardWinsWhilePlatformStarts(t *testing.T) {
	t.Parallel()

	game := filepath.Join(t.TempDir(), "First.nes")
	require.NoError(t, os.WriteFile(game, []byte("rom"), 0o600))
	for name, first := range map[string]string{
		"game":   "**launch:" + game + "?system=NES",
		"system": "**launch.system:NES",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := setupDownloadEnv(t)
			pl := &startingPlatform{
				Platform: env.svc.Platform, waiting: make(chan struct{}, 2), ready: make(chan struct{}),
			}
			env.svc.Platform = pl
			waits := func() {
				select {
				case <-pl.waiting:
				case <-time.After(runFailedTimeout):
					t.Fatal("the launch did not wait for the platform")
				}
			}

			firstRun := env.queue(t, tokens.SourceReader, first)
			waits()
			other := filepath.Join(t.TempDir(), "Other.nes")
			require.NoError(t, os.WriteFile(other, []byte("rom"), 0o600))
			secondRun := env.queue(t, tokens.SourceReader, "**launch:"+other+"?system=NES")
			require.NoError(t, waitRunCompletion(t, firstRun), "a replaced launch is not a failure")
			waits()
			close(pl.ready)

			require.NoError(t, waitRunCompletion(t, secondRun))
			select {
			case got := <-env.launched:
				assert.Equal(t, other, got)
			default:
				t.Fatal("the second card's game was not launched")
			}
			assert.Empty(t, env.launched, "the first card launched as well")
			env.expectNoRunFailed(t)
		})
	}
}

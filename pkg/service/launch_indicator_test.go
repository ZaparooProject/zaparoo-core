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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	statepkg "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// recordingIndicator records the calls it receives and doubles as a platform
// that implements platforms.LaunchIndicator.
type recordingIndicator struct {
	*mocks.MockPlatform
	calls []string
	mu    syncutil.Mutex
}

func (r *recordingIndicator) ShowLaunchIndicator() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, "show")
}

func (r *recordingIndicator) HideLaunchIndicator() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, "hide")
}

func (r *recordingIndicator) record() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func newIndicatorService(ind *recordingIndicator, clock clockwork.Clock) *ServiceContext {
	st, _ := statepkg.NewState(mocks.NewMockPlatform(), "test-boot")
	return &ServiceContext{
		Platform:        mocks.NewMockPlatform(),
		Config:          &config.Instance{},
		State:           st,
		launchIndicator: newLaunchIndicator(ind, clock),
	}
}

func TestNewLaunchIndicatorNilWithoutPlatformSupport(t *testing.T) {
	t.Parallel()

	li := newLaunchIndicator(mocks.NewMockPlatform(), clockwork.NewFakeClock())
	require.Nil(t, li)

	release := li.begin()
	require.NotNil(t, release)
	release()
	assert.Equal(t, 0, li.holders())
}

func TestLaunchIndicatorReleaseBeforeDelayShowsNothing(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	fc := clockwork.NewFakeClock()
	li := newLaunchIndicator(ind, fc)
	require.NotNil(t, li)

	release := li.begin()
	require.Equal(t, 1, li.holders())
	release()

	ctx := context.Background()
	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorDelay)

	assert.Empty(t, ind.record())
	assert.Equal(t, 0, li.holders())
}

func TestLaunchIndicatorShowsAfterDelayAndHidesOnRelease(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	fc := clockwork.NewFakeClock()
	li := newLaunchIndicator(ind, fc)

	release := li.begin()

	ctx := context.Background()
	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorDelay)
	require.Eventually(t, func() bool { return len(ind.record()) > 0 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"show"}, ind.record())

	release()
	assert.Equal(t, []string{"show", "hide"}, ind.record())
}

func TestLaunchIndicatorOverlappingLaunchesShowOnceHideOnce(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	fc := clockwork.NewFakeClock()
	li := newLaunchIndicator(ind, fc)

	first := li.begin()
	second := li.begin()

	ctx := context.Background()
	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorDelay)
	require.Eventually(t, func() bool { return len(ind.record()) > 0 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"show"}, ind.record())

	first()
	assert.Equal(t, []string{"show"}, ind.record())
	assert.Equal(t, 1, li.holders())

	second()
	require.Eventually(t, func() bool { return len(ind.record()) == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"show", "hide"}, ind.record())
	assert.Equal(t, 0, li.holders())
}

func TestLaunchIndicatorReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	fc := clockwork.NewFakeClock()
	li := newLaunchIndicator(ind, fc)

	first := li.begin()
	second := li.begin()

	ctx := context.Background()
	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorDelay)
	require.Eventually(t, func() bool { return len(ind.record()) > 0 }, time.Second, 5*time.Millisecond)

	first()
	first()
	assert.Equal(t, 1, li.holders())
	assert.Equal(t, []string{"show"}, ind.record())

	second()
	second()
	require.Eventually(t, func() bool { return len(ind.record()) == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, 0, li.holders())
	assert.Equal(t, []string{"show", "hide"}, ind.record())
}

func TestHoldLaunchIndicatorReleasesWhenMediaReady(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())
	media := models.NewActiveMedia("nes", "NES", "game.nes", "Game", "retroarch")
	svc.State.SetActiveMedia(media)

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	select {
	case <-released:
		t.Fatal("release was called before the media was ready")
	case <-time.After(50 * time.Millisecond):
	}

	gen, ok := svc.State.ActiveMediaReadyGeneration()
	require.True(t, ok)
	svc.State.MarkActiveMediaReady(gen)

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called after the media was ready")
	}
}

func TestHoldLaunchIndicatorReleasesWhenMediaCleared(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())
	media := models.NewActiveMedia("nes", "NES", "game.nes", "Game", "retroarch")
	svc.State.SetActiveMedia(media)

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	svc.State.SetActiveMedia(nil)

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called after the media was cleared")
	}
}

func TestHoldLaunchIndicatorReleasesAtCap(t *testing.T) {
	oldCap := launchIndicatorCap
	launchIndicatorCap = 500 * time.Millisecond
	t.Cleanup(func() { launchIndicatorCap = oldCap })

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())
	media := models.NewActiveMedia("nes", "NES", "game.nes", "Game", "retroarch")
	svc.State.SetActiveMedia(media)

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called at the cap")
	}
}

func TestHoldLaunchIndicatorReleasesSynchronouslyWithoutIndicator(t *testing.T) {
	t.Parallel()

	svc := newIndicatorService(&recordingIndicator{MockPlatform: mocks.NewMockPlatform()}, clockwork.NewFakeClock())
	svc.launchIndicator = nil

	called := false
	holdLaunchIndicator(svc, func() { called = true }, 0, false, true)
	assert.True(t, called)
}

func TestHoldLaunchIndicatorWaitsForUnpublishedMedia(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	select {
	case <-released:
		t.Fatal("release was called before any media appeared")
	case <-time.After(50 * time.Millisecond):
	}

	media := models.NewActiveMedia("nes", "NES", "game.nes", "Game", "retroarch")
	svc.State.SetActiveMedia(media)
	gen, ok := svc.State.ActiveMediaReadyGeneration()
	require.True(t, ok)
	svc.State.MarkActiveMediaReady(gen)

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called after the media appeared and was ready")
	}
}

func TestHoldLaunchIndicatorReleasesWhenUnpublishedMediaNeverAppears(t *testing.T) {
	oldCap := launchIndicatorCap
	launchIndicatorCap = 50 * time.Millisecond
	t.Cleanup(func() { launchIndicatorCap = oldCap })

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called when no media appeared")
	}
}

func TestHoldLaunchIndicatorEndsWhenStopped(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	svc := newIndicatorService(ind, clockwork.NewFakeClock())

	released := make(chan struct{})
	holdLaunchIndicator(svc, func() { close(released) }, 0, false, true)

	// Stopping ends the launcher's context, whether or not media appeared.
	svc.State.LauncherManager().NewContext()

	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("release was not called when the launch was stopped")
	}
}

func setupIndicatorRun(t *testing.T) (*ServiceContext, *recordingIndicator, string) {
	t.Helper()
	return setupIndicatorRunWith(t, []platforms.Launcher{})
}

func setupIndicatorRunWith(
	t *testing.T, launchers []platforms.Launcher,
) (*ServiceContext, *recordingIndicator, string) {
	t.Helper()
	svc, mockPlatform, cfg := setupNextActionTestEnv(t)
	require.NoError(t, cfg.LoadTOML(`[zapscript.input]
mode = "unrestricted"`))
	ind := &recordingIndicator{MockPlatform: mockPlatform}
	svc.Platform = ind
	svc.launchIndicator = newLaunchIndicator(ind, clockwork.NewFakeClock())
	game := filepath.Join(t.TempDir(), "game.chd")
	require.NoError(t, os.WriteFile(game, []byte("rom"), 0o600))
	mockPlatform.On("Launchers", cfg).Return(launchers).Maybe()
	mockPlatform.On("LaunchMedia", cfg, game, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()
	mockPlatform.On("KeyboardPress", mock.Anything).Return(nil).Maybe()
	return svc, ind, game
}

func TestRunTokenZapScript_FailedLaunchReleasesIndicator(t *testing.T) {
	t.Parallel()
	svc, ind, _ := setupIndicatorRun(t)

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
	token := tokens.Token{Text: "**launch:" + filepath.Join(t.TempDir(), "missing.chd"), ScanTime: time.Now()}
	require.Error(t, runTokenZapScript(svc, token, plsc, nil, false))

	assert.Equal(t, 0, svc.launchIndicator.holders())
	assert.Empty(t, ind.record())
}

func TestLaunchIndicatorCapReleasesFromLaunchStart(t *testing.T) {
	t.Parallel()

	ind := &recordingIndicator{MockPlatform: mocks.NewMockPlatform()}
	fc := clockwork.NewFakeClock()
	li := newLaunchIndicator(ind, fc)

	_ = li.begin()

	ctx := context.Background()
	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorDelay)
	require.Eventually(t, func() bool { return len(ind.record()) == 1 }, time.Second, 5*time.Millisecond)

	require.NoError(t, fc.BlockUntilContext(ctx, 1))
	fc.Advance(launchIndicatorCap - launchIndicatorDelay)
	require.Eventually(t, func() bool { return len(ind.record()) == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"show", "hide"}, ind.record())
	assert.Equal(t, 0, li.holders())
}

func TestRunTokenZapScript_SuccessfulLaunchHoldsIndicator(t *testing.T) {
	t.Parallel()
	svc, ind, game := setupIndicatorRunWith(t, []platforms.Launcher{{
		ID: "Tracked", Extensions: []string{".chd"}, Lifecycle: platforms.LifecycleExternal,
	}})

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
	token := tokens.Token{Text: "**launch:" + game + "?launcher=Tracked", ScanTime: time.Now()}
	require.NoError(t, runTokenZapScript(svc, token, plsc, nil, false))

	assert.Equal(t, 1, svc.launchIndicator.holders())
	assert.Empty(t, ind.record())
}

// A launcher that publishes nothing after it returns, such as the web browser,
// has no media to wait for, so the busy pointer ends with the launch.
func TestRunTokenZapScript_LaunchWithoutMediaReleasesIndicator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		lifecycle platforms.LauncherLifecycle
		holders   int
	}{
		{name: "fire and forget", lifecycle: platforms.LifecycleFireAndForget, holders: 0},
		{name: "published by a tracker", lifecycle: platforms.LifecycleExternal, holders: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, ind, game := setupIndicatorRunWith(t, []platforms.Launcher{{
				ID:         "NoMedia",
				Extensions: []string{".chd"},
				Lifecycle:  tt.lifecycle,
			}})

			plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
			token := tokens.Token{Text: "**launch:" + game + "?launcher=NoMedia", ScanTime: time.Now()}
			require.NoError(t, runTokenZapScript(svc, token, plsc, nil, false))

			assert.Equal(t, tt.holders, svc.launchIndicator.holders())
			assert.Empty(t, ind.record())
		})
	}
}

func TestRunTokenZapScript_NonLaunchScriptNeverBeginsIndicator(t *testing.T) {
	t.Parallel()
	svc, ind, _ := setupIndicatorRun(t)

	plsc := playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)}
	token := tokens.Token{Text: "**input.keyboard:a", ScanTime: time.Now()}
	require.NoError(t, runTokenZapScript(svc, token, plsc, nil, false))

	assert.Equal(t, 0, svc.launchIndicator.holders())
	assert.Empty(t, ind.record())
}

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

package state

import (
	"context"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	backupcoordinator "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup/coordinator"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// drainState drains the notification channel in t.Cleanup so goroutines don't leak.
func drainState(t *testing.T, st *State, ns <-chan models.Notification) {
	t.Helper()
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
}

// TestRestoreGateWaitsOutAnInFlightRequest covers the release-candidate bug
// where a restore was refused whenever anything else was mid-flight. Every API
// request holds the read side of the restore gate for as long as its handler
// runs, so a single-shot TryLock lost the race against ordinary traffic - often
// traffic from the same client that asked for the restore - and reported it as
// "media is launching or restart is pending" with nothing launching.
func TestRestoreGateWaitsOutAnInFlightRequest(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	// The read side is held on its own goroutine because that is how it
	// happens: an API request handler holds it while the restore arrives on
	// another connection. Taking both sides on one goroutine would be a real
	// recursive-lock fault, and go-deadlock rightly refuses it.
	held := make(chan struct{})
	accessErr := make(chan error, 1)
	go func() {
		release, err := st.TryAcquireRestoreAccess()
		close(held)
		if err != nil {
			accessErr <- err
			return
		}
		time.Sleep(150 * time.Millisecond)
		release()
		accessErr <- nil
	}()
	<-held

	finish, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err, "a request that finishes must not refuse the restore")
	finish(false)
	require.NoError(t, <-accessErr)
}

// TestRestoreGateStopsALibrarySyncPass covers the reason a pass holds the
// gate at all: it carries sync bookkeeping read from one user database, and a
// restore swaps that database underneath it. A pass can run for minutes, far
// longer than a restore waits, so the restore stops it rather than waiting.
func TestRestoreGateStopsALibrarySyncPass(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	// The pass runs on its own goroutine, as it does in the service.
	started := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		passCtx, leave, passErr := st.AcquireLibrarySyncPass(t.Context())
		started <- passErr
		if passErr != nil {
			return
		}
		<-passCtx.Done()
		leave()
		close(stopped)
	}()
	require.NoError(t, <-started)

	finish, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err, "a pass in flight must not refuse the restore")
	<-stopped

	// A pass never starts on the goroutine that holds the restore gate.
	tryPass := func() error {
		result := make(chan error, 1)
		go func() {
			_, leave, passErr := st.AcquireLibrarySyncPass(t.Context())
			if passErr == nil {
				leave()
			}
			result <- passErr
		}()
		return <-result
	}
	require.ErrorIs(t, tryPass(), ErrRestoreInProgress, "no pass starts while the database is being swapped")

	finish(true)
	require.ErrorIs(t, tryPass(), ErrRestoreRestartRequired, "nor before the service has restarted on the new one")
}

func TestLibrarySyncPassesResumeAfterAFailedRestore(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	finish, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	finish(false)

	passCtx, leave, err := st.AcquireLibrarySyncPass(t.Context())
	require.NoError(t, err)
	require.NoError(t, passCtx.Err())
	leave()
	require.ErrorIs(t, passCtx.Err(), context.Canceled)
}

// TestRestoreGateReportsRestartSeparately keeps the two refusals distinct: a
// restore that has already run and is waiting for a restart is a different
// condition from losing the gate, and the client message depends on which.
func TestRestoreGateReportsRestartSeparately(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	finish, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	finish(true)

	_, err = st.BeginRestoreGate(t.Context())
	require.ErrorIs(t, err, ErrRestoreRestartRequired)
	require.NotErrorIs(t, err, ErrRestoreGateBusy)
}

func TestMediaRestoreGateMutualExclusion(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	launchAccess, err := st.AcquireMediaLaunch()
	require.NoError(t, err)
	restoreErr := make(chan error, 1)
	go func() {
		// A launch that never finishes must not hold a restore forever, so
		// this asks for a short budget rather than the full default wait.
		waitCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		finish, beginErr := st.BeginRestoreGate(waitCtx)
		if finish != nil {
			finish(false)
		}
		restoreErr <- beginErr
	}()
	require.ErrorIs(t, <-restoreErr, ErrRestoreGateBusy)
	launchAccess.Release()

	finishRestore, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	launchErr := make(chan error, 1)
	go func() {
		access, acquireErr := st.AcquireMediaLaunch()
		if access.Release != nil {
			access.Release()
		}
		launchErr <- acquireErr
	}()
	require.ErrorIs(t, <-launchErr, ErrRestoreInProgress)
	finishRestore(false)

	launchAccess, err = st.AcquireMediaLaunch()
	require.NoError(t, err)
	launchAccess.Release()
}

func TestMediaStopGateWaitsForLaunchAndBlocksReplacement(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	launchAccess, err := st.AcquireMediaLaunch()
	require.NoError(t, err)

	stopRelease := make(chan func(), 1)
	stopErr := make(chan error, 1)
	go func() {
		release, acquireErr := st.AcquireMediaStop(context.Background())
		if acquireErr != nil {
			stopErr <- acquireErr
			return
		}
		stopRelease <- release
	}()

	select {
	case <-stopRelease:
		t.Fatal("media stop gate acquired while launch was in flight")
	case err := <-stopErr:
		require.NoError(t, err)
	case <-time.After(50 * time.Millisecond):
	}

	launchAccess.Release()
	var releaseStop func()
	select {
	case releaseStop = <-stopRelease:
	case err := <-stopErr:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("media stop gate did not acquire after launch completed")
	}

	replacementResult := make(chan struct {
		release func()
		err     error
	}, 1)
	go func() {
		access, acquireErr := st.AcquireMediaLaunch()
		replacementResult <- struct {
			release func()
			err     error
		}{release: access.Release, err: acquireErr}
	}()

	select {
	case result := <-replacementResult:
		if result.release != nil {
			result.release()
		}
		require.NoError(t, result.err)
		t.Fatal("replacement launch started while media stop gate was held")
	case <-time.After(50 * time.Millisecond):
	}

	releaseStop()
	select {
	case result := <-replacementResult:
		require.NoError(t, result.err)
		require.NotNil(t, result.release)
		result.release()
	case <-time.After(time.Second):
		t.Fatal("replacement launch did not resume after media stop completed")
	}
}

func TestUpdateMediaGateBlocksExternalPublicationThroughRestart(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	releaseUpdate, err := st.AcquireUpdateMediaGate(context.Background())
	require.NoError(t, err)

	published := make(chan struct{})
	go func() {
		st.SetActiveMedia(&models.ActiveMedia{SystemID: "SNES", Name: "Game"})
		close(published)
	}()
	select {
	case <-published:
		t.Fatal("external ActiveMedia publication bypassed update gate")
	case <-time.After(50 * time.Millisecond):
	}
	assert.Nil(t, st.ActiveMedia())

	st.RestartService()
	releaseUpdate()
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("external ActiveMedia publication did not stop after restart")
	}
	assert.Nil(t, st.ActiveMedia())
}

func TestUpdateMediaGateReleasesLaunchGateWhenPublicationWaitIsCanceled(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	st.activeMediaPublishMu.RLock()
	defer st.activeMediaPublishMu.RUnlock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		release, err := st.AcquireUpdateMediaGate(ctx)
		if release != nil {
			release()
		}
		result <- err
	}()

	require.Eventually(t, func() bool {
		if st.mediaLaunchMu.TryRLock() {
			st.mediaLaunchMu.RUnlock()
			return false
		}
		return true
	}, time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	require.True(t, st.mediaLaunchMu.TryRLock(), "canceled update gate retained media launch lock")
	st.mediaLaunchMu.RUnlock()
}

func TestMediaStopGateHonorsContextCancellation(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	launchAccess, err := st.AcquireMediaLaunch()
	require.NoError(t, err)
	defer func() {
		if launchAccess.Release != nil {
			launchAccess.Release()
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	releaseStop, err := st.AcquireMediaStop(ctx)
	assert.Nil(t, releaseStop)
	require.ErrorIs(t, err, context.Canceled)

	replacementResult := make(chan struct {
		release func()
		err     error
	}, 1)
	go func() {
		access, acquireErr := st.AcquireMediaLaunch()
		replacementResult <- struct {
			release func()
			err     error
		}{release: access.Release, err: acquireErr}
	}()

	select {
	case result := <-replacementResult:
		require.NoError(t, result.err)
		require.NotNil(t, result.release)
		result.release()
	case <-time.After(time.Second):
		t.Fatal("canceled media stop kept a replacement launch blocked")
	}

	launchAccess.Release()
	launchAccess.Release = nil
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Second)
	defer cleanupCancel()
	releaseStop, err = st.AcquireMediaStop(cleanupCtx)
	require.NoError(t, err)
	releaseStop()
}

func TestExternalActiveMediaCancelsRestoreBeforeUpdatingState(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()
	lease, err := st.BackupCoordinator().Begin(
		context.Background(), backupcoordinator.OperationLocalRestore, backupcoordinator.OperationWrite,
	)
	require.NoError(t, err)
	defer lease.Release()
	finishRestore, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	updated := make(chan struct{})
	go func() {
		st.SetActiveMedia(&models.ActiveMedia{SystemID: "SNES", Path: "game.sfc", Name: "Game"})
		close(updated)
	}()

	select {
	case <-lease.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("external active media did not cancel restore")
	}
	select {
	case <-updated:
		t.Fatal("active media changed before restore gate released")
	case <-time.After(50 * time.Millisecond):
	}
	finishRestore(false)
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("active media update did not resume after rollback gate released")
	}
	assert.NotNil(t, st.ActiveMedia())
}

func TestReleasedMediaLaunchPublisherUsesExternalRestoreAccess(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	launchAccess, err := st.AcquireMediaLaunch()
	require.NoError(t, err)
	launchAccess.Release()

	lease, err := st.BackupCoordinator().Begin(
		context.Background(), backupcoordinator.OperationLocalRestore, backupcoordinator.OperationWrite,
	)
	require.NoError(t, err)
	defer lease.Release()
	finishRestore, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)

	updated := make(chan struct{})
	go func() {
		launchAccess.SetActiveMedia(&models.ActiveMedia{SystemID: "SNES", Path: "game.sfc", Name: "Game"})
		close(updated)
	}()

	select {
	case <-lease.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("released launch publisher did not use external restore handling")
	}
	select {
	case <-updated:
		t.Fatal("released launch publisher changed media before restore gate released")
	case <-time.After(50 * time.Millisecond):
	}
	finishRestore(false)
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("released launch publisher did not resume after restore gate released")
	}
	assert.NotNil(t, st.ActiveMedia())
}

func TestBlockingRestoreAccessWaitsForRollback(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()
	finishRestore, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	acquired := make(chan error, 1)
	go func() {
		release, accessErr := st.AcquireRestoreAccess()
		if release != nil {
			release()
		}
		acquired <- accessErr
	}()
	select {
	case <-acquired:
		t.Fatal("restore-sensitive operation did not wait for restore")
	case <-time.After(50 * time.Millisecond):
	}
	finishRestore(false)
	require.NoError(t, <-acquired)
}

func TestSuccessfulRestoreGateBlocksLaunchUntilRestart(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	defer st.StopService()

	finishRestore, err := st.BeginRestoreGate(t.Context())
	require.NoError(t, err)
	finishRestore(true)

	_, err = st.AcquireMediaLaunch()
	require.ErrorIs(t, err, ErrRestoreRestartRequired)
	_, err = st.BeginRestoreGate(t.Context())
	require.ErrorIs(t, err, ErrRestoreRestartRequired)
}

func TestAcquireMediaLaunch_RejectsStoppedService(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "test-boot")
	st.StopService()

	access, err := st.AcquireMediaLaunch()
	assert.Nil(t, access.Release)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSetRunZapScript(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "boot")
	defer st.StopService()

	assert.True(t, st.RunZapScriptEnabled(), "default should be enabled")

	st.SetRunZapScript(false)
	assert.False(t, st.RunZapScriptEnabled())

	st.SetRunZapScript(true)
	assert.True(t, st.RunZapScriptEnabled())
}

func TestActivePlaylist(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "boot")
	defer st.StopService()

	assert.Nil(t, st.GetActivePlaylist())

	pls := &playlists.Playlist{ID: "test"}
	st.SetActivePlaylist(pls)
	assert.Equal(t, pls, st.GetActivePlaylist())

	st.SetActivePlaylist(nil)
	assert.Nil(t, st.GetActivePlaylist())
}

func TestBackgroundPlaylist(t *testing.T) {
	t.Parallel()
	st, _ := NewState(nil, "boot")
	defer st.StopService()

	assert.Nil(t, st.GetBackgroundPlaylist())

	pls := &playlists.Playlist{ID: "bg"}
	st.SetBackgroundPlaylist(pls)
	assert.Equal(t, pls, st.GetBackgroundPlaylist())

	st.SetBackgroundPlaylist(nil)
	assert.Nil(t, st.GetBackgroundPlaylist())
}

func TestSetBackgroundMedia_Changed(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	first := models.NewActiveMedia("Audio", "Audio", "song1.mp3", "Song 1", "native-audio")
	st.SetBackgroundMedia(first)
	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStarted, n.Method)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted")
	}

	second := models.NewActiveMedia("Audio", "Audio", "song2.mp3", "Song 2", "native-audio")
	st.SetBackgroundMedia(second)

	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStopped, n.Method)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStopped on change")
	}
	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStarted, n.Method)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted on change")
	}

	assert.Equal(t, second, st.BackgroundMedia())
}

func TestSetBackgroundMedia_SameNameOtherPathIsAChange(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	first := models.NewActiveMedia("Audio", "Audio", "/music/Album A/01 Intro.mp3", "Intro", "native-audio")
	st.SetBackgroundMedia(first)
	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStarted, n.Method)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted")
	}

	second := models.NewActiveMedia("Audio", "Audio", "/music/Album B/01 Intro.mp3", "Intro", "native-audio")
	st.SetBackgroundMedia(second)
	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStopped, n.Method)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStopped on change")
	}
	select {
	case n := <-ns:
		assert.Equal(t, models.NotificationStarted, n.Method)
		assert.Contains(t, string(n.Params), "Album B")
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted on change")
	}
	assert.Equal(t, second.Path, st.BackgroundMedia().Path)
}

func TestSetBackgroundMedia_SameMediaIsNoOp(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	media := models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", "native-audio")
	st.SetBackgroundMedia(media)
	select {
	case <-ns:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for initial MediaStarted")
	}

	// Setting the identical media again must not produce notifications.
	st.SetBackgroundMedia(media)
	select {
	case n := <-ns:
		t.Fatalf("unexpected notification on same-media set: %s", n.Method)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestActiveMediaReady_LifecycleWithMarkAndWait(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	// No active media → not ready, no generation.
	assert.False(t, st.ActiveMediaReady())
	_, ok := st.ActiveMediaReadyGeneration()
	assert.False(t, ok)

	// Set media — ready is false until marked.
	media := models.NewActiveMedia("NES", "NES", "game.nes", "Game", "retroarch")
	st.SetActiveMedia(media)
	select {
	case <-ns:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted")
	}

	assert.False(t, st.ActiveMediaReady())
	gen, ok := st.ActiveMediaReadyGeneration()
	require.True(t, ok)

	// After marking, both predicates flip and WaitForActiveMediaReady returns immediately.
	st.MarkActiveMediaReady(gen)
	assert.True(t, st.ActiveMediaReady())

	require.NoError(t, st.WaitForActiveMediaReady(context.Background(), gen))
}

func TestWaitForActiveMediaReady_NoMedia(t *testing.T) {
	t.Parallel()

	st, _ := NewState(nil, "boot")
	defer st.StopService()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := st.WaitForActiveMediaReady(ctx, 1)
	require.ErrorIs(t, err, ErrNoActiveMedia)
}

func TestWaitForActiveMediaReady_WrongGeneration(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	media := models.NewActiveMedia("NES", "NES", "game.nes", "Game", "retroarch")
	st.SetActiveMedia(media)
	select {
	case <-ns:
	case <-ctx.Done():
		t.Fatal("timeout waiting for MediaStarted")
	}

	gen, _ := st.ActiveMediaReadyGeneration()

	// Change active media — gen is invalidated.
	media2 := models.NewActiveMedia("SNES", "SNES", "game.sfc", "Game2", "retroarch")
	st.SetActiveMedia(media2)
	select {
	case <-ns:
	case <-ctx.Done():
		t.Fatal("timeout waiting for MediaStopped")
	}
	select {
	case <-ns:
	case <-ctx.Done():
		t.Fatal("timeout waiting for MediaStarted")
	}

	err := st.WaitForActiveMediaReady(ctx, gen)
	require.ErrorIs(t, err, ErrActiveMediaChanged)
}

func TestWaitForActiveMediaReady_ContextCancelled(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	media := models.NewActiveMedia("NES", "NES", "game.nes", "Game", "retroarch")
	st.SetActiveMedia(media)
	select {
	case <-ns:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for MediaStarted")
	}

	gen, _ := st.ActiveMediaReadyGeneration()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := st.WaitForActiveMediaReady(ctx, gen)
	require.ErrorIs(t, err, context.Canceled)
}

func TestRequestPlaylistUpdate(t *testing.T) {
	t.Parallel()

	st, ns := NewState(nil, "boot")
	drainState(t, st, ns)

	err := st.RequestPlaylistUpdate(context.Background(), &playlists.Playlist{})
	require.ErrorIs(t, err, ErrPlaylistQueueUnavailable)

	var got *playlists.Playlist
	st.SetPlaylistRequester(func(_ context.Context, pls *playlists.Playlist) error {
		got = pls
		return nil
	})
	want := &playlists.Playlist{ModeChange: true}
	require.NoError(t, st.RequestPlaylistUpdate(context.Background(), want))
	assert.Same(t, want, got)
}

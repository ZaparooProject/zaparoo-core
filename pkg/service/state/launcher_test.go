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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLauncherManager_NewContext(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	ctx1 := lm.GetContext()
	ctx2 := lm.NewContext()

	assert.NotEqual(t, ctx1, ctx2)
	require.Error(t, ctx1.Err())
	assert.Equal(t, context.Canceled, ctx1.Err())
	assert.NoError(t, ctx2.Err())
}

func TestLauncherManager_NewContext_CancelsMultipleTimes(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	ctx1 := lm.GetContext()
	ctx2 := lm.NewContext()
	ctx3 := lm.NewContext()

	require.Error(t, ctx1.Err())
	require.Error(t, ctx2.Err())
	assert.NoError(t, ctx3.Err())
}

func TestLauncherManager_ConcurrentAccess(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	done := make(chan bool)

	for range 10 {
		go func() {
			defer func() { done <- true }()
			for range 100 {
				_ = lm.GetContext()
			}
		}()
	}

	for range 5 {
		go func() {
			defer func() { done <- true }()
			for range 50 {
				_ = lm.NewContext()
				time.Sleep(time.Millisecond)
			}
		}()
	}

	for range 15 {
		<-done
	}
}

func TestLauncherManager_ContextCancellationSignaling(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	ctx := lm.GetContext()

	cancelled := make(chan bool)
	go func() {
		<-ctx.Done()
		cancelled <- true
	}()

	_ = lm.NewContext()

	select {
	case <-cancelled:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("context was not cancelled")
	}
}

func TestLauncherManager_LauncherSupersession(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()

	launcher1Ctx := lm.GetContext()
	require.NoError(t, launcher1Ctx.Err())

	time.Sleep(10 * time.Millisecond)

	// New launcher supersedes previous one
	launcher2Ctx := lm.NewContext()

	// Previous context is cancelled so cleanup routines can detect staleness
	require.Error(t, launcher1Ctx.Err())
	assert.NoError(t, launcher2Ctx.Err())
}

func TestLauncherManager_TryStartLaunch(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()

	err := lm.TryStartLaunch()
	require.NoError(t, err)

	err = lm.TryStartLaunch()
	require.ErrorIs(t, err, ErrLaunchInProgress)

	lm.EndLaunch()
	err = lm.TryStartLaunch()
	require.NoError(t, err)
}

func TestLauncherManager_LaunchGuardConcurrent(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	var successCount atomic.Int32
	done := make(chan bool)

	for range 10 {
		go func() {
			defer func() { done <- true }()
			if err := lm.TryStartLaunch(); err == nil {
				successCount.Add(1)
				time.Sleep(10 * time.Millisecond)
				lm.EndLaunch()
			}
		}()
	}

	for range 10 {
		<-done
	}

	assert.GreaterOrEqual(t, successCount.Load(), int32(1))
}

// A playlist launch reservation counts as a launch in progress until it ends,
// but it is not the launch lock: the reserved item still takes the lock
// itself when it launches.
func TestLauncherManager_PlaylistLaunchReservation(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	require.True(t, lm.TryBeginPlaylistLaunch(false))
	assert.True(t, lm.Launching(), "a queued playlist launch is a launch in progress")
	assert.False(t, lm.LockHeld(), "reserving is not taking the lock")
	require.NoError(t, lm.TryStartLaunch(), "the reserved item can still take the lock")
	lm.EndLaunch()

	assert.False(t, lm.TryBeginPlaylistLaunch(false), "a second playlist launch waits for the first")
	assert.True(t, lm.TryBeginPlaylistLaunch(true), "the item's own nested launch is part of it")
	lm.EndPlaylistLaunch()
	lm.EndPlaylistLaunch()
	assert.False(t, lm.Launching())

	require.NoError(t, lm.TryStartLaunch())
	assert.False(t, lm.TryBeginPlaylistLaunch(false), "no playlist launch while the lock is held")
	assert.False(t, lm.TryBeginPlaylistLaunch(true), "nor a nested one")
	lm.EndLaunch()

	lm.EndPlaylistLaunch()
	assert.False(t, lm.Launching(), "an extra end never goes negative")
	assert.True(t, lm.TryBeginPlaylistLaunch(false))
}

func TestStartScanLaunchRefusesLiveHolderAtOnce(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	holderScan, cancelHolder := context.WithCancel(t.Context())
	defer cancelHolder()
	require.NoError(t, lm.StartScanLaunch(t.Context(), holderScan, nil))

	// Neither expiry nor ctx is ever reached: the refusal is immediate.
	never := make(chan time.Time)
	require.ErrorIs(t, lm.StartScanLaunch(t.Context(), t.Context(), never), ErrLaunchInProgress,
		"a holder whose scan is still live is not waited for")
	require.ErrorIs(t, lm.StartScanLaunch(t.Context(), nil, never), ErrLaunchInProgress,
		"a launch not from a scan does not wait")

	lm.EndLaunch()
	require.NoError(t, lm.TryStartLaunch())
	cancelHolder()
	require.ErrorIs(t, lm.StartScanLaunch(t.Context(), t.Context(), never), ErrLaunchInProgress,
		"a holder that took the lock outside a scan is not waited for")
}

func TestStartScanLaunchWaitsForSupersededHolder(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	holderScan, supersede := context.WithCancel(t.Context())
	require.NoError(t, lm.StartScanLaunch(t.Context(), holderScan, nil))
	supersede()

	got := make(chan error, 1)
	go func() { got <- lm.StartScanLaunch(t.Context(), t.Context(), make(chan time.Time)) }()
	select {
	case err := <-got:
		t.Fatalf("took the lock while the superseded run still held it: %v", err)
	default:
	}
	lm.EndLaunch()
	select {
	case err := <-got:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("not handed the lock when the superseded run let go")
	}
	assert.True(t, lm.LockHeld())
}

func TestStartScanLaunchGivesUpOnExpiryAndContext(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	holderScan, supersede := context.WithCancel(t.Context())
	require.NoError(t, lm.StartScanLaunch(t.Context(), holderScan, nil))
	supersede()

	expired := make(chan time.Time, 1)
	expired <- time.Now()
	require.ErrorIs(t, lm.StartScanLaunch(t.Context(), t.Context(), expired), ErrLaunchInProgress)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, lm.StartScanLaunch(ctx, t.Context(), make(chan time.Time)), context.Canceled)
	assert.True(t, lm.LockHeld(), "the holder keeps the lock")
}

// A run waiting on a superseded holder whose own scan is then superseded
// gives up rather than taking the lock and launching ahead of the newer tap.
func TestStartScanLaunchDropsWaiterWhoseScanWasSuperseded(t *testing.T) {
	t.Parallel()

	lm := NewLauncherManager()
	holderScan, supersedeHolder := context.WithCancel(t.Context())
	require.NoError(t, lm.StartScanLaunch(t.Context(), holderScan, nil))
	supersedeHolder()

	waiterScan, supersedeWaiter := context.WithCancel(t.Context())
	got := make(chan error, 1)
	go func() { got <- lm.StartScanLaunch(t.Context(), waiterScan, make(chan time.Time)) }()
	require.Eventually(t, func() bool {
		lm.launchMu.Lock()
		defer lm.launchMu.Unlock()
		return lm.released != nil
	}, 5*time.Second, time.Millisecond, "the waiter never started waiting")

	supersedeWaiter()
	lm.EndLaunch()
	select {
	case err := <-got:
		require.ErrorIs(t, err, ErrLaunchSuperseded)
	case <-time.After(5 * time.Second):
		t.Fatal("the superseded waiter kept waiting")
	}
	assert.False(t, lm.LockHeld(), "a superseded waiter does not take the lock")
}

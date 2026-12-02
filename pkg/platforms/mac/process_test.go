//go:build unix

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

package mac

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mediaState is a stand-in for the service's active media.
type mediaState struct {
	media *models.ActiveMedia
	mu    syncutil.Mutex
}

func (m *mediaState) get() *models.ActiveMedia {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.media
}

func (m *mediaState) set(media *models.ActiveMedia) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.media = media
}

func newTestTracker() (*processTracker, *mediaState) {
	state := &mediaState{media: &models.ActiveMedia{Path: "/roms/game.sfc"}}
	return &processTracker{
		activeMedia:       state.get,
		setActiveMedia:    state.set,
		customKillTimeout: 200 * time.Millisecond,
		termTimeout:       500 * time.Millisecond,
		killTimeout:       2 * time.Second,
	}, state
}

func startProcess(t *testing.T, name string, args ...string) *os.Process {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), name, args...) //nolint:gosec // test helper with fixed commands
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd.Process
}

func TestStopTerminatesTrackedProcess(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	proc := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(proc)
	tracker.setLastLauncher(&platforms.Launcher{ID: "DolphinGameCube"}, nil)

	require.NoError(t, tracker.stop())
	assert.False(t, helpers.IsProcessRunning(proc))
	assert.Nil(t, state.get())
	assert.Nil(t, tracker.tracked)
	assert.Empty(t, tracker.lastLauncher.ID)
}

func TestStopKillsProcessIgnoringSIGTERM(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	proc := startProcess(t, "sh", "-c", `trap "" TERM; while :; do sleep 0.05; done`)
	tracker.SetTrackedProcess(proc)
	// Give the shell time to install its trap.
	time.Sleep(200 * time.Millisecond)

	require.NoError(t, tracker.stop())
	assert.False(t, helpers.IsProcessRunning(proc))
	assert.Nil(t, state.get())
}

func TestStopUsesLauncherKillFirst(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	proc := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(proc)
	killed := false
	tracker.setLastLauncher(&platforms.Launcher{ID: "RetroArchSNES", Kill: func(*config.Instance) error {
		killed = true
		return proc.Kill()
	}}, nil)

	require.NoError(t, tracker.stop())
	assert.True(t, killed)
	assert.False(t, helpers.IsProcessRunning(proc))
	assert.Nil(t, state.get())
}

func TestStopFallsBackToSignalsWhenKillFails(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	proc := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(proc)
	tracker.setLastLauncher(&platforms.Launcher{ID: "RetroArchSNES", Kill: func(*config.Instance) error {
		return errors.New("no network command port")
	}}, nil)

	require.NoError(t, tracker.stop())
	assert.False(t, helpers.IsProcessRunning(proc))
	assert.Nil(t, state.get())
}

func TestStopWithKillOnly(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	calls := 0
	tracker.setLastLauncher(&platforms.Launcher{ID: "OpenEmuSNES", Kill: func(*config.Instance) error {
		calls++
		return nil
	}}, nil)

	require.NoError(t, tracker.stop())
	assert.Equal(t, 1, calls)
	assert.Nil(t, state.get())
	assert.Empty(t, tracker.lastLauncher.ID)
}

func TestStopFailureKeepsStateForRetry(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	tracker.setLastLauncher(&platforms.Launcher{ID: "OpenEmuSNES", Kill: func(*config.Instance) error {
		return errors.New("OpenEmu is still running")
	}}, nil)

	err := tracker.stop()
	require.ErrorIs(t, err, platforms.ErrStopFailed)
	assert.NotNil(t, state.get(), "media that did not stop stays active")
	assert.Equal(t, "OpenEmuSNES", tracker.lastLauncher.ID, "the launcher is kept so a retry can use its Kill")

	// With nothing playing, a failing Kill is not a failed stop.
	state.set(nil)
	require.NoError(t, tracker.stop())
	assert.Empty(t, tracker.lastLauncher.ID)
}

func TestStopWithoutMechanismClearsMedia(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	tracker.setLastLauncher(&platforms.Launcher{ID: "WebBrowser"}, nil)

	require.NoError(t, tracker.stop())
	assert.Nil(t, state.get())
	assert.Empty(t, tracker.lastLauncher.ID)
}

func TestWaitTrackedProcessClearsOnlyItsOwnMedia(t *testing.T) {
	t.Parallel()
	tracker, _ := newTestTracker()
	first := startProcess(t, "true")
	tracker.SetTrackedProcess(first)
	require.NoError(t, tracker.WaitTrackedProcess(first))
	assert.True(t, tracker.ClearTrackedProcessMedia(first))

	// A newer launch replaces the finished one before its waiter clears media.
	old := startProcess(t, "true")
	tracker.SetTrackedProcess(old)
	require.NoError(t, tracker.WaitTrackedProcess(old))
	replacement := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(replacement)
	assert.False(t, tracker.ClearTrackedProcessMedia(old))

	require.Error(t, tracker.WaitTrackedProcess(old), "a process that is no longer tracked is not waited on")
}

func TestSetTrackedProcessKillsPrevious(t *testing.T) {
	t.Parallel()
	tracker, _ := newTestTracker()
	first := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(first)
	done := make(chan struct{})
	go func() {
		_ = tracker.WaitTrackedProcess(first)
		close(done)
	}()

	tracker.SetTrackedProcess(startProcess(t, "sleep", "30"))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.Fail(t, "previous process was not killed")
	}

	// The same PID reported again keeps the existing tracking.
	current := tracker.tracked
	again, err := os.FindProcess(current.Pid)
	require.NoError(t, err)
	tracker.SetTrackedProcess(again)
	assert.Same(t, current, tracker.tracked)
}

func TestWaitAndStopReapOnce(t *testing.T) {
	t.Parallel()
	tracker, state := newTestTracker()
	proc := startProcess(t, "sleep", "30")
	tracker.SetTrackedProcess(proc)
	waitDone := make(chan error, 1)
	go func() { waitDone <- tracker.WaitTrackedProcess(proc) }()

	require.NoError(t, tracker.stop())
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		require.Fail(t, "waiter did not return after the stop")
	}
	assert.Nil(t, state.get())
}

// A process Core did not start, such as a Steam game, cannot be waited on.
// The waiter giving up must not drop it, or a stop that fails to end it
// could not be retried.
func TestWaiterKeepsProcessItCannotWaitOn(t *testing.T) {
	t.Parallel()
	tracker, _ := newTestTracker()
	// This test process is no child of itself, so Wait on it fails.
	self, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	tracker.SetTrackedProcess(self)

	tracker.mu.Lock()
	tracker.claimWaiterLocked(self)
	done := tracker.done
	tracker.mu.Unlock()
	<-done

	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	assert.Same(t, self, tracker.tracked)
}

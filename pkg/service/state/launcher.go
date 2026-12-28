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
	"errors"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// ErrLaunchInProgress is returned when a launch is attempted while another is in progress.
var ErrLaunchInProgress = errors.New("launch already in progress")

// ErrLaunchSuperseded is returned to a launch that was waiting for the launch
// lock when a newer scan superseded the scan it came from. The run it belongs
// to was replaced, not refused.
var ErrLaunchSuperseded = errors.New("launch superseded by a newer scan")

// ErrRunZapScriptDisabled is returned when ZapScript execution is attempted
// while the user has disabled it via settings.runZapScript. Every source
// (local scans, mappings, remote operations) is subject to this switch —
// there is no bypass.
var ErrRunZapScriptDisabled = errors.New("run ZapScript is disabled")

// ErrLaunchBlockedByHook is returned when the before_media_start hook rejects
// a launch.
var ErrLaunchBlockedByHook = errors.New("launch blocked by before_media_start hook")

// ErrLaunchRequiresProfile is returned when profiles.require_for_launch is
// set and no profile is active.
var ErrLaunchRequiresProfile = errors.New("launch requires an active profile")

// ErrInvalidNextAction is returned when a one-shot next-action command
// (launcher override or next-card write) fails validation.
var ErrInvalidNextAction = errors.New("invalid next-action command")

// LauncherManager manages the lifecycle of launcher contexts across the application.
// It provides thread-safe access to a shared context that gets canceled whenever
// a new launcher starts, allowing previous launcher cleanup routines to detect
// when they've been superseded and should skip their cleanup actions.
type LauncherManager struct {
	ctx    context.Context
	cancel context.CancelFunc
	// holderScan is the scan generation of the run holding the launch
	// lock, nil when that run did not come from a scan. Guarded by
	// launchMu.
	holderScan context.Context
	// released is closed when the launch lock is next let go, nil while
	// nothing waits for that. Guarded by launchMu.
	released chan struct{}
	mu       syncutil.RWMutex

	launchMu syncutil.Mutex
	// pendingPlaylistLaunches counts playlist items whose launch has been
	// queued but not finished. An item takes the launch lock only once it
	// has resolved its media, which can take seconds, so the count is what
	// stops a second playlist move from slipping into that gap.
	pendingPlaylistLaunches int
	launching               bool
}

func NewLauncherManager() *LauncherManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &LauncherManager{
		ctx:    ctx,
		cancel: cancel,
	}
}

// GetContext returns the current launcher context.
// This context will be canceled when a new launcher starts.
func (lm *LauncherManager) GetContext() context.Context {
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	return lm.ctx
}

// NewContext cancels the current launcher context and creates a new one.
// This should be called when starting a new launcher to invalidate
// any cleanup routines from previous launchers.
// Returns the newly created context.
func (lm *LauncherManager) NewContext() context.Context {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	if lm.cancel != nil {
		lm.cancel()
	}

	lm.ctx, lm.cancel = context.WithCancel(context.Background())
	return lm.ctx
}

// TryStartLaunch attempts to acquire the launch lock.
// Returns ErrLaunchInProgress if a launch is already in progress.
func (lm *LauncherManager) TryStartLaunch() error {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()

	if lm.launching {
		return ErrLaunchInProgress
	}

	lm.launching = true
	lm.holderScan = nil
	return nil
}

// StartScanLaunch takes the launch lock for a run of the scan generation
// scan. While the lock is held by a run whose own scan a newer one has
// superseded, it waits for that run to let go, until expired fires or ctx
// ends: the superseded run is already stopping, as a download it was doing
// is, and the new tap is the one that should win. A run superseded itself
// while it waits gets ErrLaunchSuperseded rather than the lock. A lock held by
// any other launch is refused at once, as TryStartLaunch refuses it. A nil
// scan is TryStartLaunch.
func (lm *LauncherManager) StartScanLaunch(
	ctx context.Context,
	scan context.Context,
	expired <-chan time.Time,
) error {
	waited := false
	for {
		lm.launchMu.Lock()
		if waited && scan.Err() != nil {
			lm.launchMu.Unlock()
			return ErrLaunchSuperseded
		}
		if !lm.launching {
			lm.launching = true
			lm.holderScan = scan
			lm.launchMu.Unlock()
			return nil
		}
		holder := lm.holderScan
		if scan == nil || holder == nil || holder.Err() == nil {
			lm.launchMu.Unlock()
			return ErrLaunchInProgress
		}
		if lm.released == nil {
			lm.released = make(chan struct{})
		}
		released := lm.released
		lm.launchMu.Unlock()

		select {
		case <-released:
		case <-scan.Done():
			return ErrLaunchSuperseded
		case <-expired:
			return ErrLaunchInProgress
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // bare ctx.Err is the contract
		}
		waited = true
	}
}

// Launching reports whether a launch holds the launch lock or a playlist item
// has a launch queued that has not finished.
func (lm *LauncherManager) Launching() bool {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()
	return lm.launching || lm.pendingPlaylistLaunches > 0
}

// LockHeld reports whether a launch holds the launch lock right now, leaving
// out queued playlist launches. A playlist item's own commands use it, since
// the pending launch they would otherwise see is their own.
func (lm *LauncherManager) LockHeld() bool {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()
	return lm.launching
}

// TryBeginPlaylistLaunch reserves a playlist item launch, refusing while
// another launch holds the lock or another playlist launch is pending. The
// check and the reservation are one step. A launch requested from inside a
// playlist item's own run is part of that item's launch, so it ignores the
// pending count. Every successful call must be paired with
// EndPlaylistLaunch.
func (lm *LauncherManager) TryBeginPlaylistLaunch(fromPlaylistItem bool) bool {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()
	if lm.launching || (!fromPlaylistItem && lm.pendingPlaylistLaunches > 0) {
		return false
	}
	lm.pendingPlaylistLaunches++
	return true
}

// EndPlaylistLaunch releases a reservation taken by TryBeginPlaylistLaunch.
func (lm *LauncherManager) EndPlaylistLaunch() {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()
	if lm.pendingPlaylistLaunches > 0 {
		lm.pendingPlaylistLaunches--
	}
}

// EndLaunch releases the launch lock.
func (lm *LauncherManager) EndLaunch() {
	lm.launchMu.Lock()
	defer lm.launchMu.Unlock()

	lm.launching = false
	lm.holderScan = nil
	if lm.released != nil {
		close(lm.released)
		lm.released = nil
	}
}

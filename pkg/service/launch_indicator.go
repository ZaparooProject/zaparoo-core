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
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

var (
	launchIndicatorDelay = 500 * time.Millisecond
	launchIndicatorCap   = 60 * time.Second
)

// launchIndicator shows a platform's busy pointer while a media launch is
// under way. It shows at most once while launches are held and hides once the
// last one is released, so an older launch finishing while a newer one is
// still held does not hide the pointer.
type launchIndicator struct {
	indicator platforms.LaunchIndicator
	clock     clockwork.Clock
	limit     time.Duration
	mu        syncutil.Mutex
	held      int
	shown     bool
}

// newLaunchIndicator returns nil when the platform has no launch indicator.
func newLaunchIndicator(pl platforms.Platform, clock clockwork.Clock) *launchIndicator {
	indicator, ok := pl.(platforms.LaunchIndicator)
	if !ok {
		return nil
	}
	return &launchIndicator{indicator: indicator, clock: clock, limit: launchIndicatorCap}
}

// begin counts one launch in progress and returns its release. Release is
// idempotent and safe on every exit path.
func (l *launchIndicator) begin() func() {
	if l == nil {
		return func() {}
	}

	l.mu.Lock()
	l.held++
	l.mu.Unlock()

	done := make(chan struct{})
	released := false
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(done)
			l.mu.Lock()
			defer l.mu.Unlock()
			released = true
			l.held--
			if l.held == 0 && l.shown {
				l.shown = false
				l.indicator.HideLaunchIndicator()
			}
		})
	}

	go func() {
		select {
		case <-l.clock.After(launchIndicatorDelay):
			l.mu.Lock()
			if !released && !l.shown {
				l.shown = true
				l.indicator.ShowLaunchIndicator()
			}
			l.mu.Unlock()
		case <-done:
			return
		}

		// The cap runs from the start of the launch, so a long command
		// cannot keep the pointer busy past it.
		select {
		case <-l.clock.After(l.limit - launchIndicatorDelay):
			release()
		case <-done:
		}
	}()

	return release
}

// holders reports how many launches are in progress.
func (l *launchIndicator) holders() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

// holdLaunchIndicator keeps the busy pointer until the launch's media is
// ready or replaced, the launch is stopped, or the cap ends the wait.
// publishesLater says a tracker may publish the media after the launch
// returned; without it, a launch that published nothing has nothing to wait
// for. genBefore and hadBefore describe the active media before the launch.
func holdLaunchIndicator(
	svc *ServiceContext, release func(), genBefore uint64, hadBefore, publishesLater bool,
) {
	if svc.launchIndicator == nil {
		release()
		return
	}

	gen, ok := svc.State.ActiveMediaReadyGeneration()
	published := ok && (!hadBefore || gen != genBefore)
	if !published && !publishesLater {
		release()
		return
	}
	launchCtx := svc.State.LauncherManager().GetContext()

	go func() {
		defer release()

		ctx, cancel := context.WithTimeout(svc.State.GetContext(), svc.launchIndicator.limit)
		defer cancel()
		// A stop or a newer launch replaces the launcher context.
		defer context.AfterFunc(launchCtx, cancel)()

		if !published {
			// Steam's external tracker announces the game only once it
			// runs, so a slow start keeps the pointer for up to the cap.
			var appeared bool
			if gen, appeared = awaitLaunchedMedia(ctx, svc, genBefore, hadBefore); !appeared {
				return
			}
		}

		if err := svc.State.WaitForActiveMediaReady(ctx, gen); err != nil {
			log.Debug().Err(err).Msg("launch indicator ended before the media was ready")
		}
	}()
}

// awaitLaunchedMedia polls for the launch's media to appear, returning its
// readiness generation. It reports false when the context ends first.
func awaitLaunchedMedia(
	ctx context.Context,
	svc *ServiceContext,
	genBefore uint64,
	hadBefore bool,
) (uint64, bool) {
	ticker := time.NewTicker(mediaAppearPoll)
	defer ticker.Stop()

	for {
		if gen, ok := svc.State.ActiveMediaReadyGeneration(); ok && (!hadBefore || gen != genBefore) {
			return gen, true
		}
		select {
		case <-ctx.Done():
			return 0, false
		case <-ticker.C:
		}
	}
}

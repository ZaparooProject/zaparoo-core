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

package playtime

import (
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// clockJumpTolerance absorbs NTP slewing and the one-second granularity of
// the Linux uptime counter, so only a deliberate step counts as a jump.
const clockJumpTolerance = 5 * time.Minute

// bootGracePeriod covers network time sync on devices without a real-time
// clock, which steps the clock forward early in boot.
const bootGracePeriod = 15 * time.Minute

// dayGuard keeps a forward wall-clock change from resetting daily usage.
//
// Daily usage is summed from local midnight with no upper bound, so moving
// the clock backward cannot hide play, but moving it to a later day would.
// System uptime keeps counting through sleep and cannot be set by the user,
// so wall time running ahead of uptime between two samples is a clock change.
// When that change follows play in this run and lands on another day, usage
// keeps counting from the pre-change day start until the wall-clock day
// changes again. The carry reaches back at most one day, so a clock that was
// days stale cannot pull in more than the previous day's play.
//
// On macOS and the BSDs go-osstat computes uptime as wall time minus
// kern.boottime. Those kernels shift kern.boottime by the same amount when
// the clock is set, so the result stays true elapsed time. A kernel that did
// not would make a change read as zero drift: missed, never invented.
//
// It holds its own leaf lock so it can be consulted with or without the
// manager's mu held.
type dayGuard struct {
	uptime      func() (time.Duration, error)
	anchorWall  time.Time
	carryStart  time.Time
	carryDay    time.Time
	anchorUp    time.Duration
	mu          syncutil.Mutex
	anchored    bool
	playedInRun bool
}

func newDayGuard(uptime func() (time.Duration, error)) *dayGuard {
	return &dayGuard{uptime: uptime}
}

func localDayStart(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, t.Location())
}

// notePlay records that media started, sampling first so a change made
// before this start is judged against the earlier state.
func (g *dayGuard) notePlay(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sampleLocked(now)
	g.playedInRun = true
}

// dayStart samples the clock and returns where today's usage window starts.
// Every daily-usage computation must use it so they all agree.
func (g *dayGuard) dayStart(now time.Time) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sampleLocked(now)
	return g.effectiveDayStartLocked(now)
}

func (g *dayGuard) effectiveDayStartLocked(now time.Time) time.Time {
	wallStart := localDayStart(now)
	if g.carryDay.IsZero() {
		return wallStart
	}
	if !g.carryDay.Equal(wallStart) {
		g.carryDay = time.Time{}
		g.carryStart = time.Time{}
		return wallStart
	}
	return g.carryStart
}

// sampleLocked checks for a clock change since the last sample, then expires
// a carry whose day has passed, so a later rollback onto that day cannot
// revive it. A carry the sample itself set belongs to today and stays.
func (g *dayGuard) sampleLocked(now time.Time) {
	// Round(0) drops the monotonic reading so Sub compares wall clocks.
	now = now.Round(0)
	g.detectJumpLocked(now)
	g.effectiveDayStartLocked(now)
}

func (g *dayGuard) detectJumpLocked(now time.Time) {
	up, err := g.uptime()
	if err != nil {
		log.Debug().Err(err).Msg("playtime: failed to read system uptime for clock check")
		g.anchored = false
		return
	}

	if !g.anchored {
		g.anchorWall, g.anchorUp, g.anchored = now, up, true
		return
	}

	prevWall := g.anchorWall
	upDelta := up - g.anchorUp
	g.anchorWall, g.anchorUp = now, up
	if upDelta < 0 {
		return
	}

	drift := now.Sub(prevWall) - upDelta
	if drift <= clockJumpTolerance {
		return
	}

	switch {
	case up < bootGracePeriod:
		log.Debug().
			Dur("drift", drift).
			Dur("uptime", up).
			Msg("playtime: ignoring forward clock jump early in boot")
		return
	case !helpers.IsClockReliable(prevWall):
		log.Debug().
			Dur("drift", drift).
			Int("from_year", prevWall.Year()).
			Msg("playtime: ignoring forward clock jump from an unset clock")
		return
	case localDayStart(now).Equal(localDayStart(prevWall)):
		log.Debug().Dur("drift", drift).Msg("playtime: ignoring forward clock jump within the same day")
		return
	case !g.playedInRun:
		log.Debug().Dur("drift", drift).Msg("playtime: ignoring forward clock jump before any play")
		return
	}

	newDayStart := localDayStart(now)
	carryStart := g.effectiveDayStartLocked(prevWall)
	// AddDate rather than 24h keeps the boundary at midnight across DST.
	if floor := newDayStart.AddDate(0, 0, -1); carryStart.Before(floor) {
		carryStart = floor
	}
	g.carryDay = newDayStart
	g.carryStart = carryStart
	log.Info().
		Time("from", prevWall).
		Time("to", now).
		Time("usage_from", carryStart).
		Msg("playtime: clock moved forward to another day after play, earlier usage still counts today")
}

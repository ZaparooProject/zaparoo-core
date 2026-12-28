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
	"errors"
	"sync/atomic"
	"testing"
	"time"

	apimodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeUptime struct {
	err atomic.Bool
	ns  atomic.Int64
}

func newFakeUptime(start time.Duration) *fakeUptime {
	u := &fakeUptime{}
	u.ns.Store(int64(start))
	return u
}

func (u *fakeUptime) get() (time.Duration, error) {
	if u.err.Load() {
		return 0, errors.New("uptime unavailable")
	}
	return time.Duration(u.ns.Load()), nil
}

func (u *fakeUptime) advance(d time.Duration) {
	u.ns.Add(int64(d))
}

var (
	guardDay1 = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	guardDay2 = guardDay1.AddDate(0, 0, 1)
	guardDay3 = guardDay1.AddDate(0, 0, 2)
	guardDay4 = guardDay1.AddDate(0, 0, 3)
	guardDay5 = guardDay1.AddDate(0, 0, 4)
)

type guardedManager struct {
	tm    *LimitsManager
	clock *clockwork.FakeClock
	up    *fakeUptime
	db    *testhelpers.MockUserDBI
}

// newGuardedManager builds a manager with a 1h daily limit where day 1
// already has the full hour of recorded play and later days have none.
func newGuardedManager(
	t *testing.T,
	start time.Time,
) guardedManager {
	t.Helper()

	mockDB := testhelpers.NewMockUserDBI()
	mockDB.On("SumMediaPlayTimeForDay", guardDay1).Return(int64(3600), nil).Maybe()
	mockDB.On("SumMediaPlayTimeForDay", guardDay2).Return(int64(0), nil).Maybe()
	mockDB.On("SumMediaPlayTimeForDay", guardDay3).Return(int64(0), nil).Maybe()
	mockDB.On("SumMediaPlayTimeForDay", guardDay4).Return(int64(0), nil).Maybe()
	mockDB.On("SumMediaPlayTimeForDay", guardDay5).Return(int64(0), nil).Maybe()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("mock-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockPlatform.On("StopActiveLauncher", platforms.StopForMenu).Return(nil).Maybe()

	enabled := true
	cfg := newTestConfig(t, &config.Values{
		Playtime: config.Playtime{Limits: config.PlaytimeLimits{
			Enabled: &enabled,
			Daily:   "1h",
		}},
	})

	clock := clockwork.NewFakeClockAt(start)
	up := newFakeUptime(3 * time.Hour)
	tm := NewLimitsManager(&database.Database{UserDB: mockDB}, mockPlatform, cfg, clock, newNoOpMockPlayer())
	tm.dayGuard.uptime = up.get
	tm.SetEnabled(true)

	return guardedManager{tm: tm, clock: clock, up: up, db: mockDB}
}

// playOnce starts and stops a game, then waits for the manager's goroutines
// so later clock changes are only ever sampled by the test itself.
func playOnce(tm *LimitsManager) {
	tm.OnMediaStarted()
	tm.OnMediaStopped()
	tm.Stop()
}

func requireDailyBlocked(t *testing.T, tm *LimitsManager) {
	t.Helper()
	reason, err := tm.CheckBeforeLaunch()
	require.ErrorIs(t, err, ErrLimitReached)
	assert.Equal(t, apimodels.PlaytimeLimitReasonDaily, reason)
}

func requireAllowed(t *testing.T, tm *LimitsManager) {
	t.Helper()
	reason, err := tm.CheckBeforeLaunch()
	require.NoError(t, err)
	assert.Empty(t, reason)
}

func TestDayGuard_ForwardJumpAfterPlayKeepsEarlierUsage(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	playOnce(tm)
	requireDailyBlocked(t, tm)

	up.advance(time.Minute)
	clock.Advance(24*time.Hour + time.Minute)

	requireDailyBlocked(t, tm)
	status := tm.GetStatus()
	require.NotNil(t, status.DailyUsageToday)
	assert.Equal(t, time.Hour, *status.DailyUsageToday)
}

func TestDayGuard_ChainedForwardJumpsCarryOnlyPreviousDay(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)
	requireDailyBlocked(t, tm)

	// The second jump carries from day 2, not all the way back to day 1.
	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)
	requireAllowed(t, tm)
	mockDB.AssertCalled(t, "SumMediaPlayTimeForDay", guardDay2)
}

func TestDayGuard_StaleClockCarriesAtMostOneDay(t *testing.T) {
	t.Parallel()

	// The clock was days behind when play started, then moved forward.
	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(guardDay5.Add(9 * time.Hour).Sub(clock.Now()))

	requireAllowed(t, tm)
	mockDB.AssertCalled(t, "SumMediaPlayTimeForDay", guardDay4)
}

func TestDayGuard_JumpEarlyInBootIgnored(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	up.ns.Store(int64(5 * time.Minute))
	playOnce(tm)

	up.advance(5 * time.Minute)
	clock.Advance(24 * time.Hour)

	requireAllowed(t, tm)
}

func TestDayGuard_ForwardJumpBeforePlayIsNotTampering(t *testing.T) {
	t.Parallel()

	// A stale saved clock corrected by NTP before anything is played.
	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	t.Cleanup(tm.Stop)
	requireDailyBlocked(t, tm)

	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)

	requireAllowed(t, tm)
	mockDB.AssertCalled(t, "SumMediaPlayTimeForDay", guardDay2)
}

func TestDayGuard_ForwardJumpFromUnsetClockIsNotTampering(t *testing.T) {
	t.Parallel()

	epoch := time.Date(1970, 1, 1, 0, 5, 0, 0, time.UTC)
	g := newGuardedManager(t, epoch)
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	mockDB.On("SumMediaPlayTimeForDay", time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)).
		Return(int64(3600), nil).Maybe()
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(guardDay2.Add(9 * time.Hour).Sub(epoch))

	requireAllowed(t, tm)
	mockDB.AssertCalled(t, "SumMediaPlayTimeForDay", guardDay2)
	mockDB.AssertNotCalled(t, "SumMediaPlayTimeForDay", time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC))
}

func TestDayGuard_ForwardJumpWithinSameDay(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(8*time.Hour))
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(12 * time.Hour)

	requireDailyBlocked(t, tm)
	mockDB.AssertNotCalled(t, "SumMediaPlayTimeForDay", guardDay2)
}

func TestDayGuard_SmallDriftIgnored(t *testing.T) {
	t.Parallel()

	// A sub-tolerance correction that happens to cross midnight is a normal
	// new day, not a carried one.
	g := newGuardedManager(t, guardDay1.Add(23*time.Hour+58*time.Minute))
	tm, clock := g.tm, g.clock
	playOnce(tm)

	clock.Advance(4 * time.Minute)

	requireAllowed(t, tm)
}

func TestDayGuard_SleepAcrossMidnightResetsNormally(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	playOnce(tm)

	up.advance(8 * time.Hour)
	clock.Advance(8 * time.Hour)

	requireAllowed(t, tm)
}

func TestDayGuard_CarryEndsWhenWallDayChangesAgain(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)
	requireDailyBlocked(t, tm)

	// Real time passes until the jumped-to day ends.
	up.advance(4*time.Hour + 30*time.Minute)
	clock.Advance(4*time.Hour + 30*time.Minute)
	requireAllowed(t, tm)
}

func TestDayGuard_BackwardJumpDropsCarry(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up, mockDB := g.tm, g.clock, g.up, g.db
	playOnce(tm)

	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)
	requireDailyBlocked(t, tm)

	up.advance(time.Minute)
	clock.Advance(-24 * time.Hour)
	requireDailyBlocked(t, tm)

	// Forward to day 2 by real elapsed time: day 1's play no longer counts.
	up.advance(5 * time.Hour)
	clock.Advance(5 * time.Hour)
	requireAllowed(t, tm)
	mockDB.AssertCalled(t, "SumMediaPlayTimeForDay", guardDay2)
}

func TestDayGuard_PlayOnALaterDayExpiresTheCarry(t *testing.T) {
	t.Parallel()

	up := newFakeUptime(3 * time.Hour)
	g := newDayGuard(up.get)
	now := guardDay1.Add(20 * time.Hour)
	g.notePlay(now)

	// Forward to day 2 after play: day 1 still counts.
	up.advance(time.Minute)
	now = now.Add(24*time.Hour + time.Minute)
	require.Equal(t, guardDay1, g.dayStart(now))

	// Day 3 arrives in real time, and play starts there.
	up.advance(5 * time.Hour)
	now = now.Add(5 * time.Hour)
	g.notePlay(now)

	// Rolled back onto day 2, the expired carry must not count day 1 again.
	up.advance(time.Minute)
	now = now.Add(-24 * time.Hour)
	assert.Equal(t, guardDay2, g.dayStart(now))
}

func TestDayGuard_UptimeFailureReanchors(t *testing.T) {
	t.Parallel()

	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	playOnce(tm)

	up.err.Store(true)
	requireDailyBlocked(t, tm)
	up.err.Store(false)

	// Without a valid anchor the jump cannot be measured, so it is not
	// treated as tampering.
	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)
	requireAllowed(t, tm)
}

func TestDayGuard_ActiveSessionProRatedFromCarriedStart(t *testing.T) {
	t.Parallel()

	g := newDayGuard(newFakeUptime(time.Hour).get)
	start := guardDay1.Add(20 * time.Hour)
	g.notePlay(start)

	jumped := guardDay2.Add(20*time.Hour + time.Minute)
	assert.Equal(t, guardDay1, g.dayStart(jumped))

	mockDB := testhelpers.NewMockUserDBI()
	mockDB.On("SumMediaPlayTimeForDay", guardDay1).Return(int64(600), nil).Once()
	mockDB.On("SumMediaPlayTimeForDay", guardDay2).Return(int64(0), nil).Maybe()
	enabled := true
	cfg := newTestConfig(t, &config.Values{
		Playtime: config.Playtime{Limits: config.PlaytimeLimits{Enabled: &enabled, Daily: "1h"}},
	})
	tm := NewLimitsManager(
		&database.Database{UserDB: mockDB}, nil, cfg, clockwork.NewFakeClockAt(jumped), newNoOpMockPlayer(),
	)
	tm.dayGuard = g
	tm.SetEnabled(true)

	// The running game started on day 1 before the jump, so it is pro-rated
	// from the carried day start rather than from day 2's midnight.
	sessionStart := guardDay1.Add(19*time.Hour + 50*time.Minute)
	tm.mu.Lock()
	tm.sessionStart = sessionStart
	tm.sessionCumulativeTime = 0
	tm.sessionStartReliable = true
	tm.mu.Unlock()

	ctx, err := tm.buildRuleContext(sessionStart)
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute+ctx.SessionDuration, ctx.DailyUsageToday)
	mockDB.AssertExpectations(t)
}

func TestDayGuard_JumpDuringPlayCaughtByRuleCheck(t *testing.T) {
	t.Parallel()

	// The check loop samples too: a jump during play is caught there and the
	// running game is still measured against the earlier day's usage.
	g := newGuardedManager(t, guardDay1.Add(20*time.Hour))
	tm, clock, up := g.tm, g.clock, g.up
	tm.dayGuard.notePlay(clock.Now())

	up.advance(time.Minute)
	clock.Advance(24 * time.Hour)

	tm.mu.Lock()
	tm.sessionStart = clock.Now().Add(-time.Minute)
	tm.sessionStartReliable = true
	tm.mu.Unlock()

	ctx, err := tm.buildRuleContext(clock.Now().Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, time.Hour+time.Minute, ctx.DailyUsageToday)
}

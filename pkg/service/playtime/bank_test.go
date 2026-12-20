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
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// bankNow is noon, so a test has the whole afternoon before midnight.
var bankNow = time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)

// newRealDBManager builds a manager over a real UserDB, so the time bank,
// launch counts and stored grants go through the actual SQL.
func newRealDBManager(
	t *testing.T, now time.Time, provider LimitsProvider,
) (*LimitsManager, *userdb.UserDB, *clockwork.FakeClock) {
	t.Helper()
	db, cleanup := testhelpers.NewInMemoryUserDB(t)
	t.Cleanup(cleanup)
	tm, clock := newManagerOver(t, db, now, provider)
	return tm, db, clock
}

// newManagerOver builds a manager over an existing UserDB, which is how a
// restart is simulated.
func newManagerOver(
	t *testing.T, db *userdb.UserDB, now time.Time, provider LimitsProvider,
) (*LimitsManager, *clockwork.FakeClock) {
	t.Helper()
	clock := clockwork.NewFakeClockAt(now)
	tm := NewLimitsManager(
		&database.Database{UserDB: db}, nil, newTestConfig(t, &config.Values{}),
		clock, newNoOpMockPlayer(),
	)
	tm.SetLimitsProvider(provider)
	return tm, clock
}

// bankProvider is a provider with limits on and the given time bank.
func bankProvider(bank BankSettings) stubProvider {
	return stubProvider{enabled: true, extra: &stubExtra{bank: bank}}
}

// startPlay adds a game still being played to the history, as the tracker
// does when media starts, and returns its row.
func startPlay(t *testing.T, db *userdb.UserDB, start time.Time, path, profileID string) int64 {
	t.Helper()
	entry := &database.MediaHistoryEntry{
		StartTime:  start,
		SystemID:   "SNES",
		SystemName: "Super Nintendo",
		MediaPath:  path,
		MediaName:  path,
		LauncherID: "test",
		CreatedAt:  start,
		UpdatedAt:  start,
	}
	if profileID != "" {
		entry.ProfileID = &profileID
	}
	dbid, err := db.AddMediaHistory(entry)
	require.NoError(t, err)
	return dbid
}

// recordPlay adds a finished game to the history.
func recordPlay(
	t *testing.T, db *userdb.UserDB, start time.Time, path string, played time.Duration, profileID string,
) {
	t.Helper()
	entry := &database.MediaHistoryEntry{
		StartTime:  start,
		SystemID:   "SNES",
		SystemName: "Super Nintendo",
		MediaPath:  path,
		MediaName:  path,
		LauncherID: "test",
		CreatedAt:  start,
		UpdatedAt:  start,
	}
	if profileID != "" {
		entry.ProfileID = &profileID
	}
	dbid, err := db.AddMediaHistory(entry)
	require.NoError(t, err)
	require.NoError(t, db.CloseMediaHistory(dbid, start.Add(played), int(played/time.Second)))
}

func bankBalance(t *testing.T, tm *LimitsManager) time.Duration {
	t.Helper()
	remaining, _, err := tm.bankRemaining(tm.clock.Now())
	require.NoError(t, err)
	return remaining
}

// activateSession puts the manager in the middle of a game started at start.
func activateSession(tm *LimitsManager, start time.Time) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.state = StateActive
	tm.sessionStart = start
	tm.sessionStartReliable = true
	tm.sessionLimits = tm.snapshotLimits()
}

func TestBank_StartsAfterPastPlayAndDepositsOnFirstUse(t *testing.T) {
	t.Parallel()
	provider := bankProvider(BankSettings{Enabled: true, Deposit: 30 * time.Minute})
	tm, db, _ := newRealDBManager(t, bankNow, provider)

	// Play before the bank existed is never charged to it.
	recordPlay(t, db, bankNow.Add(-2*time.Hour), "snes/a.sfc", time.Hour, "")

	assert.Equal(t, 30*time.Minute, bankBalance(t, tm), "the first use makes today's deposit")

	recordPlay(t, db, bankNow.Add(-10*time.Minute), "snes/b.sfc", 10*time.Minute, "")
	tm.FoldBanks()
	assert.Equal(t, 20*time.Minute, bankBalance(t, tm), "a finished game comes off the balance")

	tm.FoldBanks()
	assert.Equal(t, 20*time.Minute, bankBalance(t, tm), "the same game never comes off twice")
}

func TestBank_BalanceNeverGoesBelowZero(t *testing.T) {
	t.Parallel()
	provider := bankProvider(BankSettings{Enabled: true})
	tm, db, _ := newRealDBManager(t, bankNow, provider)

	_, err := tm.SetBankBalance("", 5*time.Minute)
	require.NoError(t, err)
	recordPlay(t, db, bankNow.Add(-20*time.Minute), "snes/a.sfc", 10*time.Minute, "")
	tm.FoldBanks()
	assert.Equal(t, time.Duration(0), bankBalance(t, tm))
}

func TestBank_DepositCatchUp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		lastDay string
		bank    BankSettings
		start   int64
		want    time.Duration
	}{
		{
			name:    "missed days are made up to the cap",
			lastDay: "2026-06-09",
			bank:    BankSettings{Enabled: true, Deposit: 30 * time.Minute, Max: time.Hour},
			want:    time.Hour,
		},
		{
			name:    "three missed days without a cap",
			lastDay: "2026-06-09",
			bank:    BankSettings{Enabled: true, Deposit: 30 * time.Minute},
			want:    90 * time.Minute,
		},
		{
			name:    "a clock years ahead makes up a week at most without a cap",
			lastDay: "2020-01-01",
			bank:    BankSettings{Enabled: true, Deposit: 30 * time.Minute},
			want:    maxDepositCatchUpDays * 30 * time.Minute,
		},
		{
			name:    "a clock moved back before the last deposit deposits nothing",
			lastDay: "2026-06-13",
			bank:    BankSettings{Enabled: true, Deposit: 30 * time.Minute},
			want:    0,
		},
		{
			name:    "a balance over a lowered cap is kept",
			lastDay: "2026-06-11",
			bank:    BankSettings{Enabled: true, Deposit: 30 * time.Minute, Max: time.Hour},
			start:   2 * 3600,
			want:    2 * time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tm, db, _ := newRealDBManager(t, bankNow, bankProvider(tt.bank))
			require.NoError(t, db.SavePlaytimeBank(&database.PlaytimeBank{
				BalanceSec: tt.start, LastDepositDay: tt.lastDay, UpdatedAt: 1,
			}))
			assert.Equal(t, tt.want, bankBalance(t, tm))
		})
	}
}

func TestBank_DepositSkippedWithUnreliableClock(t *testing.T) {
	t.Parallel()
	provider := bankProvider(BankSettings{Enabled: true, Deposit: 30 * time.Minute})
	tm, _, _ := newRealDBManager(t, time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC), provider)
	assert.Equal(t, time.Duration(0), bankBalance(t, tm), "days cannot be counted without a clock")
}

func TestBank_PlayUnderWaiverIsFree(t *testing.T) {
	t.Parallel()
	tm, db, clock := newRealDBManager(t, bankNow, bankProvider(BankSettings{Enabled: true}))
	_, err := tm.SetBankBalance("", time.Hour)
	require.NoError(t, err)

	// Before the waiver is granted, play still costs.
	recordPlay(t, db, bankNow.Add(-20*time.Minute), "snes/a.sfc", 10*time.Minute, "")
	_, err = tm.Grant(&GrantRequest{Mode: GrantModeToday, AuthorizerProfileID: "parent"})
	require.NoError(t, err)
	tm.FoldBanks()
	assert.Equal(t, 50*time.Minute, bankBalance(t, tm))

	clock.Advance(time.Hour)
	recordPlay(t, db, bankNow.Add(10*time.Minute), "snes/b.sfc", 30*time.Minute, "")
	tm.FoldBanks()
	assert.Equal(t, 50*time.Minute, bankBalance(t, tm), "play under a day waiver is free")
}

// A game still running when the waiver ends at midnight is charged only for
// its play after midnight, both while it runs and when it finishes.
func TestBank_GameRunningPastWaiverChargesOnlyAfter(t *testing.T) {
	t.Parallel()
	evening := time.Date(2026, 6, 12, 23, 30, 0, 0, time.UTC)
	tm, db, clock := newRealDBManager(t, evening, bankProvider(BankSettings{Enabled: true}))
	_, err := tm.SetBankBalance("", time.Hour)
	require.NoError(t, err)
	_, err = tm.Grant(&GrantRequest{Mode: GrantModeToday, AuthorizerProfileID: "parent"})
	require.NoError(t, err)

	gameStart := evening.Add(10 * time.Minute)
	row := startPlay(t, db, gameStart, "snes/a.sfc", "")
	activateSession(tm, gameStart)

	clock.Advance(35 * time.Minute) // 00:05, five minutes past the waiver
	assert.Equal(t, 55*time.Minute, bankBalance(t, tm))

	clock.Advance(5 * time.Minute) // 00:10
	require.NoError(t, db.CloseMediaHistory(row, clock.Now(), 30*60))
	tm.FoldBanks()
	tm.mu.Lock()
	tm.state = StateCooldown
	tm.sessionStart = time.Time{}
	tm.mu.Unlock()
	assert.Equal(t, 50*time.Minute, bankBalance(t, tm))
}

func TestBank_PlayWithLimitsOffIsFree(t *testing.T) {
	t.Parallel()
	provider := &swappableProvider{cur: bankProvider(BankSettings{Enabled: true})}
	tm, db, _ := newRealDBManager(t, bankNow, provider)
	_, err := tm.SetBankBalance("", time.Hour)
	require.NoError(t, err)

	provider.set(stubProvider{enabled: false, extra: &stubExtra{bank: BankSettings{Enabled: true}}})
	recordPlay(t, db, bankNow.Add(-5*time.Minute), "snes/b.sfc", 3*time.Minute, "")
	tm.FoldBanks()
	provider.set(bankProvider(BankSettings{Enabled: true}))
	assert.Equal(t, time.Hour, bankBalance(t, tm), "play with limits off is free")
}

// The game being played comes off the bank once: while it runs, and not again
// in the moment after its row is closed but before the session ends.
func TestBank_GameInProgressCountsOnce(t *testing.T) {
	t.Parallel()
	tm, db, clock := newRealDBManager(t, bankNow, bankProvider(BankSettings{Enabled: true}))
	_, err := tm.SetBankBalance("", 30*time.Minute)
	require.NoError(t, err)

	row := startPlay(t, db, bankNow, "snes/a.sfc", "")
	activateSession(tm, bankNow)
	clock.Advance(10 * time.Minute)
	assert.Equal(t, 20*time.Minute, bankBalance(t, tm))

	require.NoError(t, db.CloseMediaHistory(row, clock.Now(), 10*60))
	tm.FoldBanks()
	assert.Equal(t, 20*time.Minute, bankBalance(t, tm), "a finished game is not also counted as running")
}

// Setting a balance during a game sets what is left from then on; the play
// before it does not come off the new balance.
func TestSetBankBalance_DuringGame(t *testing.T) {
	t.Parallel()
	tm, db, clock := newRealDBManager(t, bankNow, bankProvider(BankSettings{Enabled: true}))
	_, err := tm.SetBankBalance("", time.Hour)
	require.NoError(t, err)

	row := startPlay(t, db, bankNow, "snes/a.sfc", "")
	activateSession(tm, bankNow)
	clock.Advance(20 * time.Minute)

	set, err := tm.SetBankBalance("", 10*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute, set)
	assert.Equal(t, 10*time.Minute, bankBalance(t, tm))

	clock.Advance(5 * time.Minute)
	require.NoError(t, db.CloseMediaHistory(row, clock.Now(), 25*60))
	tm.FoldBanks()
	assert.Equal(t, 5*time.Minute, bankBalance(t, tm))
}

// The cap check and the midnight deposit both see what is left with the game
// in progress taken off.
func TestBank_CapCountsGameInProgress(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true, Max: 30 * time.Minute}
	tm, db, clock := newRealDBManager(t, bankNow, bankProvider(bank))
	_, err := tm.SetBankBalance("", 30*time.Minute)
	require.NoError(t, err)

	startPlay(t, db, bankNow, "snes/a.sfc", "")
	activateSession(tm, bankNow)
	clock.Advance(10 * time.Minute)

	result, err := tm.Grant(durationGrant(10 * time.Minute))
	require.NoError(t, err, "20 minutes are left, so 10 more fit under the cap")
	assert.Equal(t, 30*time.Minute, result.BankBalance)
	require.ErrorIs(t, tm.CheckGrant(durationGrant(time.Minute)), ErrGrantBankFull)
}

func TestBank_DepositCapCountsGameInProgress(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true, Deposit: 30 * time.Minute, Max: 5 * time.Hour}
	tm, db, clock := newRealDBManager(t, bankNow, bankProvider(bank))
	require.NoError(t, db.SavePlaytimeBank(&database.PlaytimeBank{
		BalanceSec: 5 * 3600, LastDepositDay: "2026-06-11", UpdatedAt: 1,
	}))
	tm.mu.Lock()
	tm.dayGuard.uptime = newFakeUptime(time.Hour).get
	tm.mu.Unlock()

	startPlay(t, db, bankNow.Add(-time.Hour), "snes/a.sfc", "")
	activateSession(tm, bankNow.Add(-time.Hour))
	clock.Advance(0)
	assert.Equal(t, 4*time.Hour+30*time.Minute, bankBalance(t, tm),
		"the deposit fills toward the cap from what is left, not from before the game")
}

// A clock set forward while Core runs earns no deposits; days uptime says
// have passed do.
func TestBank_DepositIgnoresClockSetForward(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true, Deposit: 30 * time.Minute}
	tm, _, clock := newRealDBManager(t, bankNow, bankProvider(bank))
	up := newFakeUptime(time.Hour)
	tm.mu.Lock()
	tm.dayGuard.uptime = up.get
	tm.mu.Unlock()

	assert.Equal(t, 30*time.Minute, bankBalance(t, tm))

	clock.Advance(24 * time.Hour)
	up.advance(time.Minute)
	assert.Equal(t, 30*time.Minute, bankBalance(t, tm), "a day on the clock but not in uptime")

	up.advance(24 * time.Hour)
	assert.Equal(t, time.Hour, bankBalance(t, tm), "a day in uptime too")
}

// A bank whose profile cannot be read keeps its checkpoint, so the play is
// charged once the profile can be read again rather than going free.
func TestFoldBanks_ProfileLookupFailureLeavesPlayForLater(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true}
	extra := &stubExtra{bank: bank, profileBanks: map[string]BankSettings{"kid": bank}}
	tm, db, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, extra: extra})
	require.NoError(t, db.CreateProfile(&database.Profile{
		ProfileID: "kid", Name: "Kid", Role: "admin", SwitchID: "switch-kid", CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err := tm.SetBankBalance("kid", time.Hour)
	require.NoError(t, err)

	recordPlay(t, db, bankNow.Add(-20*time.Minute), "snes/a.sfc", 10*time.Minute, "kid")
	extra.lookupErr = errors.New("database busy")
	tm.FoldBanks()
	stored, _, err := db.GetPlaytimeBank("kid")
	require.NoError(t, err)
	assert.Equal(t, int64(3600), stored.BalanceSec)

	extra.lookupErr = nil
	tm.FoldBanks()
	stored, _, err = db.GetPlaytimeBank("kid")
	require.NoError(t, err)
	assert.Equal(t, int64(50*60), stored.BalanceSec)
}

func TestBank_ProfileAndSharedScopes(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true}
	provider := stubProvider{
		enabled:   true,
		profileID: "kid",
		extra:     &stubExtra{bank: bank, profileBanks: map[string]BankSettings{"": bank}},
	}
	tm, db, _ := newRealDBManager(t, bankNow, provider)
	require.NoError(t, db.CreateProfile(&database.Profile{
		ProfileID: "kid", Name: "Kid", Role: "admin", SwitchID: "switch-kid", CreatedAt: 1, UpdatedAt: 1,
	}))
	_, err := tm.SetBankBalance("kid", time.Hour)
	require.NoError(t, err)
	_, err = tm.SetBankBalance("", time.Hour)
	require.NoError(t, err)

	recordPlay(t, db, bankNow.Add(-30*time.Minute), "snes/a.sfc", 10*time.Minute, "kid")
	recordPlay(t, db, bankNow.Add(-15*time.Minute), "snes/b.sfc", 5*time.Minute, "sibling")
	tm.FoldBanks()

	kid, _, err := db.GetPlaytimeBank("kid")
	require.NoError(t, err)
	assert.Equal(t, int64(50*60), kid.BalanceSec, "a profile's bank covers its own play")

	shared, _, err := db.GetPlaytimeBank("")
	require.NoError(t, err)
	assert.Equal(t, int64(45*60), shared.BalanceSec, "the shared bank covers all play on the device")
}

func TestCheckBeforeLaunch_TimeBank(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		wantReason string
		balance    time.Duration
		waived     bool
	}{
		{name: "empty bank blocks", balance: 0, wantReason: models.PlaytimeLimitReasonBank},
		{name: "under a minute blocks", balance: 30 * time.Second, wantReason: models.PlaytimeLimitReasonBank},
		{name: "enough time allows", balance: 10 * time.Minute},
		{name: "a day waiver lifts the bank", balance: 0, waived: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tm, _, _ := newRealDBManager(t, bankNow, bankProvider(BankSettings{Enabled: true}))
			_, err := tm.SetBankBalance("", tt.balance)
			require.NoError(t, err)
			if tt.waived {
				_, err = tm.Grant(&GrantRequest{Mode: GrantModeToday, AuthorizerProfileID: "parent"})
				require.NoError(t, err)
			}

			reason, err := tm.CheckBeforeLaunch()
			assert.Equal(t, tt.wantReason, reason)
			if tt.wantReason == "" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrLimitReached)
			}
		})
	}
}

func TestCheckLimits_EmptyBankStopsGame(t *testing.T) {
	t.Parallel()
	provider := bankProvider(BankSettings{Enabled: true})
	tm, db, _ := newRealDBManager(t, bankNow, provider)
	_, err := tm.SetBankBalance("", 5*time.Minute)
	require.NoError(t, err)

	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("mock-platform").Maybe()
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("StopActiveLauncher", platforms.StopForMenu).Return(nil).Once()
	tm.platform = pl
	notifs := make(chan models.Notification, 8)
	tm.notificationsSend = notifs

	startPlay(t, db, bankNow.Add(-6*time.Minute), "snes/a.sfc", "")
	activateSession(tm, bankNow.Add(-6*time.Minute))
	tm.checkLimits()

	pl.AssertExpectations(t)
	notif := <-notifs
	assert.Equal(t, models.NotificationPlaytimeLimitReached, notif.Method)
	var params models.PlaytimeLimitReachedParams
	require.NoError(t, json.Unmarshal(notif.Params, &params))
	assert.Equal(t, models.PlaytimeLimitReasonBank, params.Reason)
}

// The issue this work came from: a daily limit of a minute plus paid
// extension cards, used as a bank. An extension has to raise the daily
// limit, and has to work before any game is running.
func TestGrant_DurationRaisesDailyLimitWithoutASession(t *testing.T) {
	t.Parallel()
	tm, db, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, daily: time.Minute})
	recordPlay(t, db, bankNow.Add(-time.Hour), "snes/a.sfc", time.Minute, "")

	reason, err := tm.CheckBeforeLaunch()
	require.ErrorIs(t, err, ErrLimitReached)
	assert.Equal(t, models.PlaytimeLimitReasonDaily, reason)

	require.NoError(t, tm.CheckGrant(durationGrant(15*time.Minute)))
	result, err := tm.Grant(durationGrant(15 * time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 15*time.Minute, result.DailyExtension)
	assert.Equal(t, 15*time.Minute, result.Duration)
	assert.Equal(t, 16*time.Minute, tm.effectiveDailyLimit())

	_, err = tm.CheckBeforeLaunch()
	require.NoError(t, err, "the granted time can be played today")

	status := tm.GetStatus()
	require.NotNil(t, status.DailyRemaining)
	assert.Equal(t, 15*time.Minute, *status.DailyRemaining)
	assert.Equal(t, 15*time.Minute, status.DailyExtension)
}

func TestGrant_RefusedWhenNothingToExtend(t *testing.T) {
	t.Parallel()

	tests := []struct {
		wantErr  error
		req      *GrantRequest
		name     string
		provider stubProvider
	}{
		{
			name:     "duration with only a launch limit",
			provider: stubProvider{enabled: true, extra: &stubExtra{launches: 3}},
			req:      durationGrant(15 * time.Minute),
			wantErr:  ErrGrantNothingToExtend,
		},
		{
			name:     "duration with only a session limit and no session",
			provider: stubProvider{enabled: true, session: time.Hour},
			req:      durationGrant(15 * time.Minute),
			wantErr:  ErrGrantNoSession,
		},
		{
			name:     "launches with no launch limit",
			provider: stubProvider{enabled: true, daily: time.Hour},
			req:      &GrantRequest{Mode: GrantModeLaunches, Launches: 1},
			wantErr:  ErrGrantNothingToExtend,
		},
		{
			name:     "today with only a daily limit",
			provider: stubProvider{enabled: true, daily: time.Hour},
			req:      &GrantRequest{Mode: GrantModeToday},
			wantErr:  ErrGrantNothingToExtend,
		},
		{
			name:     "today carrying launches",
			provider: stubProvider{enabled: true, extra: &stubExtra{launches: 3}},
			req:      &GrantRequest{Mode: GrantModeToday, Launches: 1},
			wantErr:  ErrGrantModeInvalid,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tm, _, _ := newRealDBManager(t, bankNow, tt.provider)
			require.ErrorIs(t, tm.CheckGrant(tt.req), tt.wantErr)
			_, err := tm.Grant(tt.req)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestGrant_DurationGoesIntoBank(t *testing.T) {
	t.Parallel()
	bank := BankSettings{Enabled: true, Max: time.Hour}
	tm, _, _ := newRealDBManager(t, bankNow, bankProvider(bank))

	require.NoError(t, tm.CheckGrant(durationGrant(40*time.Minute)))
	assert.Equal(t, time.Duration(0), bankBalance(t, tm), "a check grants nothing")

	result, err := tm.Grant(durationGrant(40 * time.Minute))
	require.NoError(t, err)
	assert.True(t, result.Bank)
	assert.Equal(t, 40*time.Minute, result.BankBalance)
	assert.Equal(t, 40*time.Minute, bankBalance(t, tm))

	err = tm.CheckGrant(durationGrant(30 * time.Minute))
	require.ErrorIs(t, err, ErrGrantBankFull, "a grant past the cap is refused before a card pays")
	_, err = tm.Grant(durationGrant(30 * time.Minute))
	require.ErrorIs(t, err, ErrGrantBankFull)
	assert.Equal(t, 40*time.Minute, bankBalance(t, tm), "a refused grant leaves the bank alone")
}

func TestLaunchLimit(t *testing.T) {
	t.Parallel()
	tm, db, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, extra: &stubExtra{launches: 2}})

	recordPlay(t, db, bankNow.Add(-3*time.Hour), "snes/a.sfc", time.Minute, "")
	_, err := tm.CheckBeforeLaunch()
	require.NoError(t, err)

	// Restarting the same game straight after does not use a launch.
	recordPlay(t, db, bankNow.Add(-2*time.Hour), "snes/a.sfc", time.Minute, "")
	_, err = tm.CheckBeforeLaunch()
	require.NoError(t, err)

	recordPlay(t, db, bankNow.Add(-time.Hour), "snes/b.sfc", time.Minute, "")
	reason, err := tm.CheckBeforeLaunch()
	require.ErrorIs(t, err, ErrLimitReached)
	assert.Equal(t, models.PlaytimeLimitReasonLaunches, reason)

	status := tm.GetStatus()
	require.NotNil(t, status.LaunchesToday)
	assert.Equal(t, 2, *status.LaunchesToday)
	assert.Equal(t, 2, status.LaunchLimit)

	result, err := tm.Grant(&GrantRequest{Mode: GrantModeLaunches, Launches: 1, AuthorizerProfileID: "parent"})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Launches)
	assert.Equal(t, 1, result.LaunchExtension)
	_, err = tm.CheckBeforeLaunch()
	require.NoError(t, err, "a granted launch can be used today")

	recordPlay(t, db, bankNow.Add(-30*time.Minute), "snes/c.sfc", time.Minute, "")
	_, err = tm.CheckBeforeLaunch()
	require.ErrorIs(t, err, ErrLimitReached)

	_, err = tm.Grant(&GrantRequest{Mode: GrantModeToday, AuthorizerProfileID: "parent"})
	require.NoError(t, err)
	_, err = tm.CheckBeforeLaunch()
	require.NoError(t, err, "a day waiver lifts the launch limit")
}

// A game started some other way, such as from the platform's own menu, past
// the launch limit is stopped by the running check.
func TestCheckLimits_GameStartedPastLaunchLimitStops(t *testing.T) {
	t.Parallel()
	tm, db, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, extra: &stubExtra{launches: 1}})
	recordPlay(t, db, bankNow.Add(-time.Hour), "snes/a.sfc", time.Minute, "")
	recordPlay(t, db, bankNow.Add(-time.Minute), "snes/b.sfc", time.Second, "")

	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("mock-platform").Maybe()
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("StopActiveLauncher", platforms.StopForMenu).Return(nil).Once()
	tm.platform = pl
	tm.notificationsSend = make(chan models.Notification, 8)

	activateSession(tm, bankNow.Add(-time.Minute))
	tm.checkLimits()
	pl.AssertExpectations(t)
}

func TestDayExtensions_SurviveRestart(t *testing.T) {
	t.Parallel()
	provider := stubProvider{enabled: true, daily: time.Hour, extra: &stubExtra{launches: 2}}
	tm, db, _ := newRealDBManager(t, bankNow, provider)

	req := durationGrant(20 * time.Minute)
	req.Launches = 1
	result, err := tm.Grant(req)
	require.NoError(t, err)
	assert.Equal(t, 20*time.Minute, result.DailyExtension)
	assert.Equal(t, 1, result.Launches)

	restarted, _ := newManagerOver(t, db, bankNow.Add(time.Hour), provider)
	restarted.RestoreExtensions(bankNow.Add(time.Hour))
	assert.Equal(t, 80*time.Minute, restarted.effectiveDailyLimit())
	assert.Equal(t, 3, restarted.effectiveLaunchLimit())

	tomorrow, _ := newManagerOver(t, db, bankNow.Add(13*time.Hour), provider)
	tomorrow.RestoreExtensions(bankNow.Add(13 * time.Hour))
	assert.Equal(t, time.Hour, tomorrow.effectiveDailyLimit(), "today's grant ends at midnight")
	assert.Equal(t, 2, tomorrow.effectiveLaunchLimit())
}

func TestHandleNotifications_IgnoresBackgroundSlot(t *testing.T) {
	t.Parallel()
	mockDB := testhelpers.NewMockUserDBI()
	mockDB.On("SumMediaPlayTimeForDay", mock.Anything).Return(int64(0), nil).Maybe()
	limitsEnabled := true
	cfg := newTestConfig(t, &config.Values{Playtime: config.Playtime{Limits: config.PlaytimeLimits{
		Enabled: &limitsEnabled, Daily: "2h",
	}}})
	tm := NewLimitsManager(
		&database.Database{UserDB: mockDB}, nil, cfg,
		clockwork.NewFakeClockAt(bankNow), newNoOpMockPlayer(),
	)
	tm.SetEnabled(true)
	broker := &captureBroker{}
	tm.Start(broker, make(chan models.Notification, 8))
	defer tm.Stop()

	send := func(method, slot string) {
		params, err := json.Marshal(map[string]string{"slot": slot})
		require.NoError(t, err)
		broker.ch <- models.Notification{Method: method, Params: params}
	}

	send(models.NotificationStarted, mediaslot.Background)
	send(models.NotificationStarted, mediaslot.Primary)
	// A music track ending mid-game must not end the game's session.
	send(models.NotificationStopped, mediaslot.Background)
	// Wait for the handler to take the last one.
	send(models.NotificationProfilesActive, "")

	tm.mu.Lock()
	defer tm.mu.Unlock()
	assert.Equal(t, StateActive, tm.state)
}

// A card that pays for today when today is already waived would pay for
// nothing, so the check refuses it. An unpaid repeat still replays.
func TestCheckGrant_PaidRepeatOfToday(t *testing.T) {
	t.Parallel()
	tm, _, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, session: time.Hour})
	_, err := tm.Grant(&GrantRequest{Mode: GrantModeToday, AuthorizerProfileID: "parent"})
	require.NoError(t, err)

	require.NoError(t, tm.CheckGrant(&GrantRequest{Mode: GrantModeToday}))
	require.ErrorIs(t, tm.CheckGrant(&GrantRequest{Mode: GrantModeToday, Paid: true}), ErrGrantAlreadyApplied)
}

// Every part of a grant has to apply: time with no time limit to raise is
// refused even when the launches it carries could be granted.
func TestGrant_DurationWithLaunchesNeedsATimeLimit(t *testing.T) {
	t.Parallel()
	tm, _, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, extra: &stubExtra{launches: 3}})
	req := durationGrant(15 * time.Minute)
	req.Launches = 1
	_, err := tm.Grant(req)
	require.ErrorIs(t, err, ErrGrantNothingToExtend)
	assert.Equal(t, 3, tm.effectiveLaunchLimit(), "nothing was granted")
}

// A retried request whose grant outlived its session replays instead of
// granting again.
func TestGrant_ReplayOutlivesSessionForDayGrants(t *testing.T) {
	t.Parallel()
	tm, _, _ := newRealDBManager(t, bankNow, stubProvider{enabled: true, extra: &stubExtra{launches: 2}})
	req := &GrantRequest{Mode: GrantModeLaunches, Launches: 1, IdempotencyKey: "request-1"}
	_, err := tm.Grant(req)
	require.NoError(t, err)

	tm.mu.Lock()
	tm.clearSessionExtensionLocked()
	tm.mu.Unlock()

	result, err := tm.Grant(req)
	require.NoError(t, err)
	assert.True(t, result.Replayed)
	assert.Equal(t, 3, tm.effectiveLaunchLimit())
}

func TestGrant_SubSecondBankMaxIsACap(t *testing.T) {
	t.Parallel()
	tm, _, _ := newRealDBManager(t, bankNow, bankProvider(BankSettings{Enabled: true, Max: 500 * time.Millisecond}))
	_, err := tm.Grant(durationGrant(time.Minute))
	require.ErrorIs(t, err, ErrGrantBankFull)
}

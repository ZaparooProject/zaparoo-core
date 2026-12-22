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

// The time bank is a balance of play time per profile that carries over from
// day to day. Play comes off it when a MediaHistory row finishes, using the
// row's play time, which is measured on the monotonic clock: a wall clock
// moved back or forward cannot drain it. Each bank keeps a checkpoint, the
// last row already taken off, so play is taken off exactly once however late
// the bank looks.
//
// A game still being played has not come off yet. Everything that reads the
// balance takes that play in progress off first, so the game counts once
// whether it is still running or has just finished.
//
// Whether a finished game costs anything is decided when it is taken off:
// play while limits or the bank are off is free, and so is play inside the
// bank's free window, the latest day waiver. The shared profile's bank covers
// every row on the device, as the shared profile's daily limit does, so
// clearing a profile does not reach a fresh balance.

import (
	"errors"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/rs/zerolog/log"
)

// maxDepositCatchUpDays bounds how many missed daily deposits are made up at
// once when the bank has no cap, so a clock moved years ahead cannot fill it.
const maxDepositCatchUpDays = 7

// ErrBankBalanceRange is returned for a negative time bank balance.
var ErrBankBalanceRange = errors.New("time bank balance must not be negative")

// bankView is the governing profile's time bank as play sees it.
type bankView struct {
	// remaining is the balance with the play in progress taken off.
	remaining time.Duration
	max       time.Duration
	// enabled reports whether the bank is on for the profile.
	enabled bool
	// active reports whether the bank governs play right now: it is on and
	// no day waiver lifts it.
	active bool
}

// depositMark is a wall-clock reading paired with system uptime, so a clock
// moved forward while Core runs can be told from days actually passing.
type depositMark struct {
	wall   time.Time
	uptime time.Duration
}

// bankScope returns the MediaHistory rows a profile's bank covers: its own,
// or every row on the device for the shared profile.
func bankScope(profileID string) *string {
	if profileID == "" {
		return nil
	}
	return &profileID
}

// secondsOf converts a duration to the whole seconds a bank stores,
// rounding down.
func secondsOf(d time.Duration) int64 {
	return int64(d / time.Second)
}

// ceilSeconds converts a cap to whole seconds, rounding up so a positive cap
// under a second is not read as no cap.
func ceilSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Second - 1) / time.Second)
}

// bankInForce reports whether the time bank governs play right now.
func (tm *LimitsManager) bankInForce() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.bankInForceLocked(tm.clock.Now())
}

// bankInForceLocked is bankInForce for callers holding tm.mu.
func (tm *LimitsManager) bankInForceLocked(now time.Time) bool {
	if !tm.effectiveEnabledLocked() || !tm.effectiveBankLocked().Enabled {
		return false
	}
	return tm.dayWaiverExpiryLocked(tm.effectiveProfileIDLocked(), now).IsZero()
}

// bankDrainsLocked reports whether play attributed to profileID comes off
// its bank: limits and the bank are both on for it. It reads the profile's
// own settings rather than the launch-time pin, because the game may have
// ended and the profile may no longer be the one playing. Day waivers are
// handled by the bank's free window instead. Caller must hold tm.mu.
func (tm *LimitsManager) bankDrainsLocked(profileID string) (bool, error) {
	limitsEnabled, settings, err := tm.limits.ProfileBank(profileID)
	if err != nil {
		return false, fmt.Errorf("failed to read limits of profile for time bank: %w", err)
	}
	return limitsEnabled && settings.Enabled, nil
}

// bankState returns the governing profile's time bank, bringing it up to
// date first.
func (tm *LimitsManager) bankState(now time.Time) (bankView, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	settings := tm.effectiveBankLocked()
	if !tm.effectiveEnabledLocked() || !settings.Enabled {
		return bankView{}, nil
	}
	view := bankView{
		enabled: true,
		active:  tm.bankInForceLocked(now),
		max:     settings.Max,
	}
	bank, running, err := tm.loadBankLocked(tm.effectiveProfileIDLocked(), settings, now)
	if err != nil {
		return bankView{}, err
	}
	view.remaining = time.Duration(bank.BalanceSec)*time.Second - running
	return view, nil
}

// bankRemaining returns what is left in the governing profile's time bank
// with the play in progress taken off, and whether the bank governs play.
func (tm *LimitsManager) bankRemaining(now time.Time) (time.Duration, bool, error) {
	view, err := tm.bankState(now)
	if err != nil {
		return 0, false, err
	}
	return view.remaining, view.active, nil
}

// loadBankLocked reads a profile's time bank, creating it on first use, takes
// off any finished play not yet taken off and makes any daily deposit due,
// and stores the result when anything changed. It also returns the play in
// progress: what the game being played will cost once it finishes. Caller
// must hold tm.mu.
func (tm *LimitsManager) loadBankLocked(
	profileID string,
	settings BankSettings,
	now time.Time,
) (bank database.PlaytimeBank, running time.Duration, err error) {
	if tm.db == nil || tm.db.UserDB == nil {
		return database.PlaytimeBank{}, 0, ErrGrantUnavailable
	}

	bank, found, err := tm.db.UserDB.GetPlaytimeBank(profileID)
	if err != nil {
		return database.PlaytimeBank{}, 0, fmt.Errorf("failed to read time bank: %w", err)
	}
	changed := false
	if !found {
		// A new bank starts after the play already on record: turning the
		// bank on must not charge for the past.
		checkpoint, lastErr := tm.db.UserDB.LastFinishedMediaHistoryDBID()
		if lastErr != nil {
			return database.PlaytimeBank{}, 0, fmt.Errorf("failed to start time bank: %w", lastErr)
		}
		bank = database.PlaytimeBank{ProfileID: profileID, CheckpointDBID: checkpoint}
		changed = true
	}
	if tm.syncFreeWindowLocked(&bank, now) {
		changed = true
	}

	drains, err := tm.bankDrainsLocked(profileID)
	if err != nil {
		return database.PlaytimeBank{}, 0, err
	}
	open, folded, err := tm.foldBankLocked(&bank, drains)
	if err != nil {
		return database.PlaytimeBank{}, 0, err
	}
	if folded {
		changed = true
	}
	if open && drains {
		running = tm.runningPlayLocked(&bank, now)
	}
	if settings.Enabled && tm.applyDepositLocked(&bank, settings, now, running) {
		changed = true
	}

	if changed {
		bank.UpdatedAt = now.Unix()
		if err := tm.db.UserDB.SavePlaytimeBank(&bank); err != nil {
			return database.PlaytimeBank{}, 0, fmt.Errorf("failed to store time bank: %w", err)
		}
	}
	return bank, running, nil
}

// syncFreeWindowLocked makes the bank's free window cover a day waiver in
// force for its profile, such as one granted while the bank was off. It
// reports whether the bank changed. Caller must hold tm.mu.
func (tm *LimitsManager) syncFreeWindowLocked(bank *database.PlaytimeBank, now time.Time) bool {
	expires := tm.dayWaiverExpiryLocked(bank.ProfileID, now)
	if expires.IsZero() || bank.FreeUntil >= expires.Unix() {
		return false
	}
	if bank.FreeUntil < now.Unix() {
		bank.FreeFrom = now.Unix()
	}
	bank.FreeUntil = expires.Unix()
	return true
}

// foldBankLocked takes finished play recorded since the bank's checkpoint
// off its balance, when it drains, and moves the checkpoint past it. It
// reports whether a game in the bank's scope is still being played, and
// whether the bank changed. Caller must hold tm.mu.
func (tm *LimitsManager) foldBankLocked(
	bank *database.PlaytimeBank,
	drains bool,
) (open, changed bool, err error) {
	play, err := tm.db.UserDB.SumBankPlayAfter(
		bank.CheckpointDBID, bankScope(bank.ProfileID), bank.FreeFrom, bank.FreeUntil,
	)
	if err != nil {
		return false, false, fmt.Errorf("failed to read play for time bank: %w", err)
	}
	if play.LastDBID <= bank.CheckpointDBID {
		return play.Open, false, nil
	}
	if play.PlaySec > 0 && drains {
		// The balance never goes below zero. A game can run a little past
		// an empty bank before the next check stops it, and that overrun is
		// not carried as a debt into the next deposit.
		bank.BalanceSec = max(bank.BalanceSec-play.PlaySec, 0)
	}
	bank.CheckpointDBID = play.LastDBID
	return play.Open, true, nil
}

// runningPlayLocked returns what the game being played will cost the bank
// once it finishes: its play so far, less any of it inside the free window.
// The game only counts against the bank of the profile it is played under,
// or the shared bank. Caller must hold tm.mu.
func (tm *LimitsManager) runningPlayLocked(bank *database.PlaytimeBank, now time.Time) time.Duration {
	if tm.state != StateActive || tm.sessionStart.IsZero() {
		return 0
	}
	if bank.ProfileID != "" && bank.ProfileID != tm.effectiveProfileIDLocked() {
		return 0
	}
	elapsed := gameElapsed(now, tm.sessionStart, tm.sessionStartMono)
	if bank.FreeUntil > 0 {
		from := tm.sessionStart
		if freeFrom := time.Unix(bank.FreeFrom, 0); freeFrom.After(from) {
			from = freeFrom
		}
		to := now
		if freeUntil := time.Unix(bank.FreeUntil, 0); freeUntil.Before(to) {
			to = freeUntil
		}
		if free := to.Sub(from); free > 0 {
			elapsed -= free
		}
	}
	return max(elapsed, 0)
}

// applyDepositLocked makes the daily deposits due since the last one,
// including days Core was not running, up to the bank's cap. The cap applies
// to what is left with the play in progress taken off. With no cap, at most
// maxDepositCatchUpDays are made up at once. It reports whether the bank
// changed. Caller must hold tm.mu.
func (tm *LimitsManager) applyDepositLocked(
	bank *database.PlaytimeBank,
	settings BankSettings,
	now time.Time,
	running time.Duration,
) bool {
	// Days cannot be counted without a clock to count them by.
	if !helpers.IsClockReliable(now) {
		return false
	}
	today := tm.dayGuard.dayStart(tm.depositClockLocked(bank.ProfileID, now))
	todayKey := today.Format(time.DateOnly)
	if bank.LastDepositDay == todayKey {
		return false
	}

	days := 1
	if bank.LastDepositDay != "" {
		last, err := time.ParseInLocation(time.DateOnly, bank.LastDepositDay, today.Location())
		if err == nil {
			days = calendarDaysBetween(last, today)
			if days <= 0 {
				// The clock went back past the last deposit. Leave the
				// record alone so moving the clock back and forth cannot
				// deposit the same day twice.
				return false
			}
		}
	}
	if settings.Max == 0 && days > maxDepositCatchUpDays {
		days = maxDepositCatchUpDays
	}

	if settings.Deposit > 0 {
		balance := bank.BalanceSec + secondsOf(settings.Deposit)*int64(days)
		if capSec := ceilSeconds(settings.Max); capSec > 0 {
			runningSec := secondsOf(running)
			if balance-runningSec > capSec {
				// A balance already over the cap, such as after the cap was
				// lowered, is kept rather than cut down.
				balance = max(bank.BalanceSec, capSec+runningSec)
			}
		}
		bank.BalanceSec = balance
		log.Info().
			Str("profile_id", bank.ProfileID).
			Int("days", days).
			Int64("balance_sec", bank.BalanceSec).
			Msg("playtime: time bank deposit")
	}
	bank.LastDepositDay = todayKey
	return true
}

// depositClockLocked returns the time to count deposit days by. While Core
// runs, a wall clock that moves further than system uptime says time has
// passed was set forward, and does not earn deposits: the time uptime
// accounts for is used instead. A change early in boot, or from a clock that
// was not set, is network time arriving and is believed. A clock changed
// while Core was stopped cannot be told apart, so the bank's cap is what
// bounds it. Caller must hold tm.mu.
func (tm *LimitsManager) depositClockLocked(profileID string, now time.Time) time.Time {
	if tm.dayGuard == nil || tm.dayGuard.uptime == nil {
		return now
	}
	up, err := tm.dayGuard.uptime()
	if err != nil {
		return now
	}
	// Round(0) drops the monotonic reading so Sub compares wall clocks.
	now = now.Round(0)
	if tm.depositMarks == nil {
		tm.depositMarks = make(map[string]depositMark)
	}
	mark, ok := tm.depositMarks[profileID]
	if ok && up >= mark.uptime && up >= bootGracePeriod && helpers.IsClockReliable(mark.wall) {
		expected := mark.wall.Add(up - mark.uptime)
		if now.Sub(expected) > clockJumpTolerance {
			log.Debug().
				Time("wall", now).
				Time("expected", expected).
				Msg("playtime: clock moved forward, deposits count by uptime")
			// The mark stays, so later reads keep discounting the change.
			return expected
		}
	}
	tm.depositMarks[profileID] = depositMark{wall: now, uptime: up}
	return now
}

// calendarDaysBetween counts the local calendar days from a to b. Noon
// avoids the 23 and 25 hour days at DST changes.
func calendarDaysBetween(a, b time.Time) int {
	loc := b.Location()
	ay, am, ad := a.In(loc).Date()
	by, bm, bd := b.Date()
	noonA := time.Date(ay, am, ad, 12, 0, 0, 0, loc)
	noonB := time.Date(by, bm, bd, 12, 0, 0, 0, loc)
	return int(noonB.Sub(noonA).Round(24*time.Hour) / (24 * time.Hour))
}

// FoldBanks takes every finished game not yet taken off a time bank off it.
// Called whenever a MediaHistory row finishes and once at startup for rows
// closed after a crash. Banks are folded whether or not anyone is playing,
// so the decision about whether a game cost anything is made as it ends. A
// bank whose profile cannot be read is left for a later fold.
func (tm *LimitsManager) FoldBanks() {
	if tm.db == nil || tm.db.UserDB == nil {
		return
	}

	tm.mu.Lock()
	defer tm.mu.Unlock()

	banks, err := tm.db.UserDB.ListPlaytimeBanks()
	if err != nil {
		log.Warn().Err(err).Msg("playtime: failed to list time banks")
		return
	}
	now := tm.clock.Now()
	for i := range banks {
		bank := banks[i]
		synced := tm.syncFreeWindowLocked(&bank, now)
		drains, drainErr := tm.bankDrainsLocked(bank.ProfileID)
		if drainErr != nil {
			log.Warn().Err(drainErr).Str("profile_id", bank.ProfileID).Msg("playtime: failed to update time bank")
			continue
		}
		_, changed, foldErr := tm.foldBankLocked(&bank, drains)
		if foldErr != nil {
			log.Warn().Err(foldErr).Str("profile_id", bank.ProfileID).Msg("playtime: failed to update time bank")
			continue
		}
		if !changed && !synced {
			continue
		}
		bank.UpdatedAt = now.Unix()
		if saveErr := tm.db.UserDB.SavePlaytimeBank(&bank); saveErr != nil {
			log.Warn().Err(saveErr).Str("profile_id", bank.ProfileID).Msg("playtime: failed to store time bank")
		}
	}
}

// SetBankBalance sets a profile's time bank balance, "" being the shared
// profile, and returns it. Play already finished is taken off first, and a
// game being played keeps its earlier play out of the new balance, so the
// new balance is what is left from now on.
func (tm *LimitsManager) SetBankBalance(profileID string, balance time.Duration) (time.Duration, error) {
	if balance < 0 {
		return 0, ErrBankBalanceRange
	}
	now := tm.clock.Now()

	tm.mu.Lock()
	_, settings, err := tm.limits.ProfileBank(profileID)
	if err != nil {
		tm.mu.Unlock()
		return 0, fmt.Errorf("failed to read limits of profile for time bank: %w", err)
	}
	bank, running, err := tm.loadBankLocked(profileID, settings, now)
	if err != nil {
		tm.mu.Unlock()
		return 0, err
	}
	// The game in progress has yet to come off; what it played so far was
	// spent before this balance was set, so it is added back now.
	bank.BalanceSec = secondsOf(balance) + secondsOf(running)
	bank.UpdatedAt = now.Unix()
	if err := tm.db.UserDB.SavePlaytimeBank(&bank); err != nil {
		tm.mu.Unlock()
		return 0, fmt.Errorf("failed to store time bank: %w", err)
	}
	// Warnings already given were measured against the old balance.
	tm.warningsGiven = make(map[time.Duration]bool)
	tm.mu.Unlock()

	log.Info().Str("profile_id", profileID).Dur("balance", balance).Msg("playtime: time bank balance set")
	tm.checkLimits()
	return time.Duration(secondsOf(balance)) * time.Second, nil
}

// countLaunchesToday counts the games the governing profile started since
// dayStart; the shared profile counts every game on the device.
func (tm *LimitsManager) countLaunchesToday(dayStart time.Time) (int, error) {
	count, err := tm.db.UserDB.CountMediaLaunchesForDay(dayStart, bankScope(tm.effectiveProfileID()))
	if err != nil {
		return 0, fmt.Errorf("failed to count launches: %w", err)
	}
	return count, nil
}

// checkLaunchesBeforeLaunch refuses a launch once today's launches are used
// up. Like the daily limit, it needs a reliable clock to know which day it
// is.
func (tm *LimitsManager) checkLaunchesBeforeLaunch(now time.Time, limit int) (string, error) {
	if !helpers.IsClockReliable(now) {
		log.Warn().Int("year", now.Year()).Msg("playtime: clock unreliable, skipping launch limit check")
		return "", nil
	}
	count, err := tm.countLaunchesToday(tm.dayGuard.dayStart(now))
	if err != nil {
		return "", fmt.Errorf("failed to check launches today: %w", err)
	}
	if count >= limit {
		log.Warn().Int("launches", count).Int("limit", limit).
			Msg("playtime: launch limit reached, blocking launch")
		return models.PlaytimeLimitReasonLaunches,
			fmt.Errorf("launch %w (%d / %d)", ErrLimitReached, count, limit)
	}
	return "", nil
}

// checkBankBeforeLaunch refuses a launch when the time bank cannot cover a
// viable session.
func (tm *LimitsManager) checkBankBeforeLaunch(now time.Time) (string, error) {
	remaining, active, err := tm.bankRemaining(now)
	if err != nil {
		return "", fmt.Errorf("failed to check time bank: %w", err)
	}
	if !active {
		return "", nil
	}
	if remaining <= 0 {
		log.Warn().Msg("playtime: time bank empty, blocking launch")
		return models.PlaytimeLimitReasonBank, fmt.Errorf("time bank empty: %w", ErrLimitReached)
	}
	if remaining < MinimumViableSession {
		log.Warn().Dur("remaining", remaining).Dur("minimum", MinimumViableSession).
			Msg("playtime: insufficient time in the time bank for viable session, blocking launch")
		return models.PlaytimeLimitReasonBank, fmt.Errorf(
			"insufficient time in the time bank (%s left, need %s min): %w",
			remaining, MinimumViableSession, ErrLimitReached,
		)
	}
	return "", nil
}

// gameElapsed measures a running game on the wall clock, unless the wall
// clock moved back more than five minutes against the monotonic clock, in
// which case the monotonic measure is used.
func gameElapsed(now, start, startMono time.Time) time.Duration {
	wallElapsed := now.Sub(start)
	if startMono.IsZero() {
		return max(wallElapsed, 0)
	}
	monoElapsed := time.Since(startMono)
	if wallElapsed < 0 || monoElapsed > wallElapsed+5*time.Minute {
		log.Warn().
			Dur("wall_elapsed", wallElapsed).
			Dur("mono_elapsed", monoElapsed).
			Msg("playtime: clock rollback detected, using monotonic for session duration")
		return monoElapsed
	}
	return wallElapsed
}

// fillStatusExtras adds the day's grants, the launch limit and the time
// bank to a status. Lookup failures leave the fields out rather than fail
// the status.
func (tm *LimitsManager) fillStatusExtras(status *StatusInfo, now time.Time) {
	tm.mu.Lock()
	recipient := tm.effectiveProfileIDLocked()
	ext := tm.dayExtensionLocked(recipient, now)
	launchLimit := tm.effectiveLaunchLimitLocked(now)
	baseLaunches := tm.limits.LaunchLimit()
	if p := tm.pinnedLocked(); p != nil {
		baseLaunches = p.launches
	}
	enabled := tm.effectiveEnabledLocked()
	tm.mu.Unlock()

	status.DailyExtension = ext.duration
	status.LaunchExtension = ext.launches
	status.LaunchLimit = launchLimit

	if enabled && baseLaunches > 0 && helpers.IsClockReliable(now) {
		count, err := tm.countLaunchesToday(tm.dayGuard.dayStart(now))
		if err != nil {
			log.Warn().Err(err).Msg("playtime: failed to count launches for status")
		} else {
			status.LaunchesToday = &count
		}
	}

	view, err := tm.bankState(now)
	if err != nil {
		log.Warn().Err(err).Msg("playtime: failed to read time bank for status")
		return
	}
	if view.enabled {
		balance := max(view.remaining, 0)
		status.BankBalance = &balance
		status.BankMax = view.max
	}
}

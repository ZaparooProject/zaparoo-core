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
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/rs/zerolog/log"
)

// GrantMode selects what an extension grant does to the recipient's limits.
type GrantMode string

const (
	// GrantModeDuration adds time to every time limit that is set: the
	// current session's allowance (cleared when that session resets),
	// today's daily allowance (until midnight) and the time bank.
	GrantModeDuration GrantMode = "duration"
	// GrantModeToday lifts the session limit, the launch limit and the time
	// bank for the recipient profile until the next local midnight. The
	// daily limit still applies.
	GrantModeToday GrantMode = "today"
	// GrantModeLaunches grants launches only, with no time. A duration grant
	// can carry launches too.
	GrantModeLaunches GrantMode = "launches"
)

const (
	// MinGrantDuration is the smallest duration grant accepted. Anything
	// shorter is not worth the scan and would be swallowed by the 30 second
	// check interval.
	MinGrantDuration = 1 * time.Minute
	// MaxGrantDuration is the largest duration a single grant may add.
	MaxGrantDuration = 24 * time.Hour
	// MaxSessionExtension caps the duration accumulated across every grant
	// applied to one session. Grants that would exceed it are rejected
	// rather than clamped, so the caller learns the grant did not apply.
	MaxSessionExtension = 24 * time.Hour
	// MaxDayExtension caps the time granted on top of one day's daily limit.
	MaxDayExtension = 24 * time.Hour
	// MaxGrantLaunches is the most launches a single grant may add.
	MaxGrantLaunches = 100
	// MaxDayLaunchExtension caps the launches granted for one day.
	MaxDayLaunchExtension = 100
	// grantLedgerSize bounds the per-session idempotency ledger. Grants are
	// rare; this only needs to absorb retries and reader bounce.
	grantLedgerSize = 16
	// extensionsStateVersion is the schema version of the persisted
	// extensions snapshot. An unknown version fails closed.
	extensionsStateVersion = 1
)

// Grant rejection reasons. Callers map these onto their own error surfaces:
// a failed ZapScript command for the card path, a client error for the API.
var (
	// ErrGrantModeInvalid is returned for an unrecognized grant mode, or a
	// mode the launches it carries do not fit.
	ErrGrantModeInvalid = errors.New("unknown playtime extension mode")
	// ErrGrantDurationRange is returned when a duration grant falls outside
	// MinGrantDuration..MaxGrantDuration.
	ErrGrantDurationRange = errors.New("playtime extension duration out of range")
	// ErrGrantLaunchesRange is returned when a grant's launches fall outside
	// 1..MaxGrantLaunches.
	ErrGrantLaunchesRange = errors.New("playtime extension launches out of range")
	// ErrGrantCapExceeded is returned when a grant would push the session's
	// or the day's accumulated extension past its cap.
	ErrGrantCapExceeded = errors.New("playtime extension would exceed the cap")
	// ErrGrantNoSession is returned when a duration grant is attempted with
	// no session to extend and the session limit is the only one it could
	// raise.
	ErrGrantNoSession = errors.New("no playtime session to extend")
	// ErrGrantNothingToExtend is returned when no limit the grant applies to
	// is set, so it would change nothing.
	ErrGrantNothingToExtend = errors.New("no limit for this playtime extension to raise")
	// ErrGrantBankFull is returned when a duration grant would take the time
	// bank past its cap.
	ErrGrantBankFull = errors.New("playtime extension would take the time bank past its cap")
	// ErrGrantAlreadyApplied is returned to a card that pays for a grant
	// already in force, such as today when today is already waived, so it
	// does not pay for nothing.
	ErrGrantAlreadyApplied = errors.New("playtime extension is already in force")
	// ErrGrantLimitsDisabled is returned when limits are not being enforced,
	// so there is nothing to extend.
	ErrGrantLimitsDisabled = errors.New("playtime limits are not enabled")
	// ErrGrantClockUnreliable is returned when a day-scoped grant is
	// attempted while the system clock cannot be trusted to find midnight.
	ErrGrantClockUnreliable = errors.New("system clock is unreliable")
	// ErrGrantStateChanged is returned when the session changed underneath a
	// grant while it was being applied. The caller may retry.
	ErrGrantStateChanged = errors.New("playtime session changed during grant")
	// ErrGrantUnavailable is returned when the grant cannot be persisted, so
	// it is refused rather than held only in memory.
	ErrGrantUnavailable = errors.New("playtime extension storage unavailable")
)

// GrantRequest asks for an extension to the effective playtime session.
// The recipient is never chosen by the caller: it is the profile currently
// governing playtime, so a grant cannot be aimed at somebody else.
type GrantRequest struct {
	AuthorizerProfileID string
	AuthorizerClientID  string
	Source              string
	IdempotencyKey      string
	Mode                GrantMode
	IdempotencyWindow   time.Duration
	Duration            time.Duration
	// Launches adds to today's launch allowance. A duration grant may carry
	// them; a launches grant is nothing else.
	Launches int
	// Paid reports that a card pays for the grant, so a grant that would
	// change nothing is refused rather than replayed.
	Paid bool
}

// GrantResult describes an applied grant. It is also what a deduplicated
// repeat returns, so a retry sees the same answer as the original call.
type GrantResult struct {
	// ExpiresAt is when a day waiver lapses. Zero for duration grants.
	ExpiresAt time.Time
	// RecipientProfileID is the profile the grant applies to. Empty is the
	// shared profile, matching daily accounting elsewhere.
	RecipientProfileID string
	// AuthorizerProfileID is the profile that authorized the grant.
	AuthorizerProfileID string
	// Mode is the mode that was applied.
	Mode GrantMode
	// Duration is the time this grant added. Zero for day waivers, and for a
	// grant whose time had no limit to raise.
	Duration time.Duration
	// SessionExtension is the session's accumulated duration extension after
	// this grant.
	SessionExtension time.Duration
	// DailyExtension is the time granted on top of today's daily limit after
	// this grant.
	DailyExtension time.Duration
	// BankBalance is the time bank's balance after this grant, when the
	// grant went into the bank.
	BankBalance time.Duration
	// Launches is the launches this grant added.
	Launches int
	// LaunchExtension is the launches granted for today after this grant.
	LaunchExtension int
	// Bank reports whether the grant's time went into the time bank.
	Bank bool
	// Replayed is true when the request granted no new time, either because a
	// matching idempotency key had already been applied or because the day
	// was already waived.
	Replayed bool
}

// ExtendedParams renders the grant for the playtime.extended notification.
func (r *GrantResult) ExtendedParams() *models.PlaytimeExtendedParams {
	payload := &models.PlaytimeExtendedParams{
		Mode:      string(r.Mode),
		ProfileID: r.RecipientProfileID,
		GrantedBy: r.AuthorizerProfileID,
		Launches:  r.Launches,
	}
	if r.Duration > 0 {
		payload.Duration = r.Duration.String()
	}
	if r.SessionExtension > 0 {
		payload.SessionExtension = r.SessionExtension.String()
	}
	if r.DailyExtension > 0 {
		payload.DailyExtension = r.DailyExtension.String()
	}
	if r.Bank {
		payload.BankBalance = r.BankBalance.String()
	}
	if !r.ExpiresAt.IsZero() {
		payload.Expires = r.ExpiresAt.Format(time.RFC3339)
	}
	return payload
}

// sessionExtension is the duration granted to the current session. It is
// pinned to the profile that owned the session when the grant landed, so a
// later profile switch cannot inherit it.
type sessionExtension struct {
	updatedAt           time.Time
	recipientProfileID  string
	authorizerProfileID string
	total               time.Duration
}

// dayWaiver lifts the session limit, the launch limit and the time bank for
// one profile until it expires.
type dayWaiver struct {
	expires             time.Time
	authorizerProfileID string
}

// dayExtension is the time and launches granted to one profile on top of
// its daily limit and launch limit until it expires at midnight.
type dayExtension struct {
	expires             time.Time
	authorizerProfileID string
	duration            time.Duration
	launches            int
}

// appliedGrant is one entry in the per-session idempotency ledger.
type appliedGrant struct {
	at     time.Time
	expiry time.Time
	key    string
	result GrantResult
}

// grantPlan is the state a grant leaves behind, worked out before anything
// is stored.
type grantPlan struct {
	session *sessionExtension
	waivers map[string]dayWaiver
	dayExts map[string]dayExtension
	bank    *database.PlaytimeBank
	result  GrantResult
	// replay is set when the grant repeats one already in force and
	// changes nothing.
	replay bool
}

// validateGrantRequest checks the parts of a request that do not depend on
// state.
func validateGrantRequest(req *GrantRequest) error {
	if req.Launches < 0 || req.Launches > MaxGrantLaunches {
		return fmt.Errorf("%w: %d", ErrGrantLaunchesRange, req.Launches)
	}
	switch req.Mode {
	case GrantModeDuration:
		if req.Duration < MinGrantDuration || req.Duration > MaxGrantDuration {
			return fmt.Errorf("%w: %s", ErrGrantDurationRange, req.Duration)
		}
	case GrantModeToday:
		// A day waiver already lifts the launch limit.
		if req.Launches != 0 {
			return fmt.Errorf("%w: today cannot carry launches", ErrGrantModeInvalid)
		}
	case GrantModeLaunches:
		if req.Launches == 0 {
			return fmt.Errorf("%w: 0", ErrGrantLaunchesRange)
		}
	default:
		return fmt.Errorf("%w: %q", ErrGrantModeInvalid, req.Mode)
	}
	return nil
}

// precheckGrant runs the checks Grant and CheckGrant share before taking
// the lock.
func (tm *LimitsManager) precheckGrant(req *GrantRequest, now time.Time) error {
	// Both helpers take tm.mu, so they must be called before it is held.
	if !tm.effectiveEnabled() {
		return ErrGrantLimitsDisabled
	}
	if err := validateGrantRequest(req); err != nil {
		return err
	}
	// A day waiver is anchored to the local calendar, so it needs a clock we
	// can believe. Duration grants are measured against the session, which
	// already falls back to monotonic elapsed time.
	if req.Mode == GrantModeToday && !helpers.IsClockReliable(now) {
		return fmt.Errorf("%w: year %d", ErrGrantClockUnreliable, now.Year())
	}
	return nil
}

// CheckGrant reports whether Grant would accept req right now, without
// granting anything. A paid card runs it before taking its credit, so a
// grant that would be refused never costs one. A grant that would replay
// one already applied passes.
func (tm *LimitsManager) CheckGrant(req *GrantRequest) error {
	now := tm.clock.Now()
	if err := tm.precheckGrant(req, now); err != nil {
		return err
	}

	tm.mu.Lock()
	defer tm.mu.Unlock()
	if _, ok := tm.lookupGrantLocked(req.IdempotencyKey, now); ok {
		return nil
	}
	plan, err := tm.planGrantLocked(req, now)
	if err != nil {
		return err
	}
	if plan.replay && req.Paid {
		return ErrGrantAlreadyApplied
	}
	return nil
}

// Grant applies an extension to the effective session. It resolves the
// recipient, validates the request against current state, persists the new
// snapshot, and only then updates memory: a grant that cannot be stored is
// refused rather than surviving only until the next restart.
//
// On success the caller should treat the returned result as the record of
// what happened, including for a deduplicated repeat.
func (tm *LimitsManager) Grant(req *GrantRequest) (GrantResult, error) {
	now := tm.clock.Now()
	if err := tm.precheckGrant(req, now); err != nil {
		return GrantResult{}, err
	}

	result, err := tm.applyGrant(req, now)
	if err != nil {
		return GrantResult{}, err
	}

	if result.Replayed {
		return result, nil
	}

	log.Info().
		Str("mode", string(result.Mode)).
		Dur("duration", result.Duration).
		Dur("session_extension_total", result.SessionExtension).
		Dur("daily_extension_total", result.DailyExtension).
		Int("launches", result.Launches).
		Int("launch_extension_total", result.LaunchExtension).
		Bool("bank", result.Bank).
		Time("expires_at", result.ExpiresAt).
		Str("recipient_profile_id", result.RecipientProfileID).
		Str("authorizer_profile_id", result.AuthorizerProfileID).
		Str("authorizer_client_id", req.AuthorizerClientID).
		Str("source", req.Source).
		Msg("playtime: extension granted")

	// Re-evaluate immediately so the new allowance and the re-armed warning
	// thresholds take effect now instead of at the next 30 second tick.
	tm.checkLimits()

	return result, nil
}

// applyGrant performs the locked portion of Grant: plan, persist, commit.
func (tm *LimitsManager) applyGrant(req *GrantRequest, now time.Time) (GrantResult, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	if replay, ok := tm.lookupGrantLocked(req.IdempotencyKey, now); ok {
		return replay, nil
	}

	plan, err := tm.planGrantLocked(req, now)
	if err != nil {
		return GrantResult{}, err
	}
	if plan.replay {
		tm.recordGrantLocked(req, &plan.result, now)
		return plan.result, nil
	}

	if plan.bank == nil {
		if err := tm.persistExtensionsLocked(plan.session, plan.waivers, plan.dayExts); err != nil {
			return GrantResult{}, err
		}
	} else {
		// The bank and the rest of the grant are stored together, so a
		// crash between them cannot keep half a grant.
		encoded, ok, err := encodeExtensions(plan.session, plan.waivers, plan.dayExts)
		if err != nil {
			return GrantResult{}, err
		}
		var value *string
		if ok {
			value = &encoded
		}
		if err := tm.db.UserDB.SavePlaytimeGrant(
			plan.bank, database.DeviceStateKeyPlaytimeExtensions, value,
		); err != nil {
			return GrantResult{}, fmt.Errorf("%w: %w", ErrGrantUnavailable, err)
		}
	}

	tm.sessionExtension = plan.session
	tm.dayWaivers = plan.waivers
	tm.dayExtensions = plan.dayExts

	// Warning thresholds already given were measured against the old
	// allowance. Re-arm them so they fire again against the new one.
	tm.warningsGiven = make(map[time.Duration]bool)

	tm.recordGrantLocked(req, &plan.result, now)

	return plan.result, nil
}

// planGrantLocked works out what a grant would change, refusing it when it
// would break a cap or change nothing. A duration grant raises each time
// limit that is set; launches raise the launch limit. The parts that apply
// are applied together, and a cap on any of them refuses the whole grant.
// It reads and may bring the time bank up to date, which is bookkeeping, not
// a grant. Caller must hold tm.mu.
func (tm *LimitsManager) planGrantLocked(req *GrantRequest, now time.Time) (grantPlan, error) {
	recipient := tm.effectiveProfileIDLocked()
	plan := grantPlan{
		session: tm.sessionExtension,
		waivers: tm.copyWaiversLocked(now),
		dayExts: tm.copyDayExtensionsLocked(now),
		result: GrantResult{
			Mode:                req.Mode,
			RecipientProfileID:  recipient,
			AuthorizerProfileID: req.AuthorizerProfileID,
		},
	}

	sessionBase := tm.limits.SessionLimit()
	dailyBase := tm.limits.DailyLimit()
	launchBase := tm.limits.LaunchLimit()
	bank := tm.limits.Bank()
	if p := tm.pinnedLocked(); p != nil {
		sessionBase, dailyBase, launchBase, bank = p.session, p.daily, p.launches, p.bank
	}
	clockReliable := helpers.IsClockReliable(now)
	plan.result.SessionExtension = tm.sessionExtensionTotalLocked(recipient)

	if req.Mode == GrantModeToday {
		if sessionBase == 0 && launchBase == 0 && !bank.Enabled {
			return grantPlan{}, ErrGrantNothingToExtend
		}
		// Repeating a day waiver is a no-op rather than a rolling extension:
		// the boundary is midnight either way.
		if existing, ok := plan.waivers[recipient]; ok && existing.expires.After(now) {
			plan.result.ExpiresAt = existing.expires
			// Nothing new was granted, so this must not read as a fresh grant
			// to notification subscribers.
			plan.result.Replayed = true
			plan.replay = true
			return plan, nil
		}
		expires := nextLocalMidnight(now)
		plan.waivers[recipient] = dayWaiver{
			expires:             expires,
			authorizerProfileID: req.AuthorizerProfileID,
		}
		plan.result.ExpiresAt = expires
		if bank.Enabled {
			// Play from now until midnight is free. The window is kept on the
			// bank, so a game still running when the waiver ends is charged
			// only for its play after midnight.
			current, _, err := tm.loadBankLocked(recipient, bank, now)
			if err != nil {
				return grantPlan{}, fmt.Errorf("%w: %w", ErrGrantUnavailable, err)
			}
			current.FreeFrom = now.Unix()
			current.FreeUntil = expires.Unix()
			current.UpdatedAt = now.Unix()
			plan.bank = &current
		}
		return plan, nil
	}

	// Every part of a grant has to apply: a card that pays for time and a
	// launch must not pay for the launch alone.
	if req.Mode == GrantModeDuration {
		timeApplied, err := tm.planDurationLocked(&plan, req, now, recipient, sessionBase, dailyBase, bank)
		if err != nil {
			return grantPlan{}, err
		}
		if !timeApplied {
			// The session limit is the only time limit, and a session has to
			// exist for it to be raised.
			if sessionBase > 0 && dailyBase == 0 && !bank.Enabled && tm.state == StateReset {
				return grantPlan{}, ErrGrantNoSession
			}
			return grantPlan{}, ErrGrantNothingToExtend
		}
	}

	if req.Launches > 0 {
		if launchBase == 0 || !clockReliable {
			return grantPlan{}, ErrGrantNothingToExtend
		}
		ext := plan.dayExts[recipient]
		total := ext.launches + req.Launches
		if total > MaxDayLaunchExtension {
			return grantPlan{}, fmt.Errorf(
				"%w: %d launches granted today, %d requested, %d cap",
				ErrGrantCapExceeded, ext.launches, req.Launches, MaxDayLaunchExtension,
			)
		}
		ext.launches = total
		tm.stampDayExtension(&ext, req, now)
		plan.dayExts[recipient] = ext
		plan.result.Launches = req.Launches
		plan.result.LaunchExtension = total
		plan.result.DailyExtension = ext.duration
	}

	return plan, nil
}

// planDurationLocked adds a duration grant's time to each time limit that is
// set, and reports whether any was. Caller must hold tm.mu.
func (tm *LimitsManager) planDurationLocked(
	plan *grantPlan,
	req *GrantRequest,
	now time.Time,
	recipient string,
	sessionBase, dailyBase time.Duration,
	bank BankSettings,
) (bool, error) {
	applied := false

	// Cooldown is the same session as the game that just stopped, and it is
	// when a grant is most useful: the limit stopped the game and the player
	// is about to relaunch. Only a reset session has nothing to extend.
	if sessionBase > 0 && tm.state != StateReset {
		total := req.Duration
		if plan.session != nil && plan.session.recipientProfileID == recipient {
			total += plan.session.total
		}
		if total > MaxSessionExtension {
			return false, fmt.Errorf(
				"%w: %s granted to the session, %s requested, %s cap",
				ErrGrantCapExceeded, tm.sessionExtensionTotalLocked(recipient), req.Duration, MaxSessionExtension,
			)
		}
		plan.session = &sessionExtension{
			recipientProfileID:  recipient,
			authorizerProfileID: req.AuthorizerProfileID,
			total:               total,
			updatedAt:           now,
		}
		plan.result.SessionExtension = total
		applied = true
	}

	// The daily limit is only enforced with a reliable clock, and the grant
	// lasts until midnight, which needs one to find.
	if dailyBase > 0 && helpers.IsClockReliable(now) {
		ext := plan.dayExts[recipient]
		total := ext.duration + req.Duration
		if total > MaxDayExtension {
			return false, fmt.Errorf(
				"%w: %s granted today, %s requested, %s cap",
				ErrGrantCapExceeded, ext.duration, req.Duration, MaxDayExtension,
			)
		}
		ext.duration = total
		tm.stampDayExtension(&ext, req, now)
		plan.dayExts[recipient] = ext
		plan.result.DailyExtension = total
		plan.result.LaunchExtension = ext.launches
		applied = true
	}

	if bank.Enabled {
		current, running, err := tm.loadBankLocked(recipient, bank, now)
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrGrantUnavailable, err)
		}
		// The cap applies to what is left, with the game in progress
		// taken off, the same balance status and enforcement show.
		remaining := current.BalanceSec - secondsOf(running) + secondsOf(req.Duration)
		if capSec := ceilSeconds(bank.Max); capSec > 0 && remaining > capSec {
			return false, fmt.Errorf(
				"%w: %s in the bank, %s requested, %s cap",
				ErrGrantBankFull, time.Duration(current.BalanceSec-secondsOf(running))*time.Second,
				req.Duration, bank.Max,
			)
		}
		next := current
		next.BalanceSec += secondsOf(req.Duration)
		next.UpdatedAt = now.Unix()
		plan.bank = &next
		plan.result.BankBalance = time.Duration(remaining) * time.Second
		plan.result.Bank = true
		applied = true
	}

	if applied {
		plan.result.Duration = req.Duration
	}
	return applied, nil
}

// stampDayExtension sets a day extension's expiry the first time it is
// granted today and records who authorized it last.
func (*LimitsManager) stampDayExtension(ext *dayExtension, req *GrantRequest, now time.Time) {
	if ext.expires.IsZero() {
		ext.expires = nextLocalMidnight(now)
	}
	ext.authorizerProfileID = req.AuthorizerProfileID
}

// sessionExtensionTotalLocked returns the duration extension in force for
// recipient, or zero when the current grant belongs to another profile.
func (tm *LimitsManager) sessionExtensionTotalLocked(recipient string) time.Duration {
	if tm.sessionExtension == nil || tm.sessionExtension.recipientProfileID != recipient {
		return 0
	}
	return tm.sessionExtension.total
}

// dayWaiverExpiryLocked returns the expiry of recipient's active day waiver,
// or the zero time when none applies. Expired waivers read as absent whether
// or not they have been pruned yet, so correctness never depends on pruning.
func (tm *LimitsManager) dayWaiverExpiryLocked(recipient string, now time.Time) time.Time {
	waiver, ok := tm.dayWaivers[recipient]
	if !ok {
		return time.Time{}
	}
	// A waiver written under a good clock must not be honored (or expired)
	// while the clock is untrustworthy: "before midnight" is meaningless.
	if !helpers.IsClockReliable(now) {
		return time.Time{}
	}
	if !waiver.expires.After(now) {
		return time.Time{}
	}
	return waiver.expires
}

// copyWaiversLocked returns a copy of the waiver map with expired entries
// dropped. Callers mutate the copy and swap it in on success.
func (tm *LimitsManager) copyWaiversLocked(now time.Time) map[string]dayWaiver {
	next := make(map[string]dayWaiver, len(tm.dayWaivers))
	for profileID, waiver := range tm.dayWaivers {
		// Keep future waivers under an unreliable clock: the grant may
		// simply be waiting for time to be set. dayWaiverExpiryLocked
		// refuses to honor them until then.
		if !helpers.IsClockReliable(now) || waiver.expires.After(now) {
			next[profileID] = waiver
		}
	}
	return next
}

// copyDayExtensionsLocked returns a copy of the day extensions with expired
// entries dropped. Callers mutate the copy and swap it in on success.
func (tm *LimitsManager) copyDayExtensionsLocked(now time.Time) map[string]dayExtension {
	next := make(map[string]dayExtension, len(tm.dayExtensions))
	for profileID, ext := range tm.dayExtensions {
		// Kept under an unreliable clock for the same reason as waivers.
		if !helpers.IsClockReliable(now) || ext.expires.After(now) {
			next[profileID] = ext
		}
	}
	return next
}

// dayExtensionLocked returns recipient's time and launches granted for
// today, or the zero value when none applies. Like a waiver, it is neither
// honored nor expired while the clock is unreliable. Caller must hold tm.mu.
func (tm *LimitsManager) dayExtensionLocked(recipient string, now time.Time) dayExtension {
	ext, ok := tm.dayExtensions[recipient]
	if !ok || !helpers.IsClockReliable(now) || !ext.expires.After(now) {
		return dayExtension{}
	}
	return ext
}

// lookupGrantLocked returns a previously applied grant for key, if it is
// still within its idempotency window.
func (tm *LimitsManager) lookupGrantLocked(key string, now time.Time) (GrantResult, bool) {
	if key == "" {
		return GrantResult{}, false
	}
	for i := range tm.grantLedger {
		entry := &tm.grantLedger[i]
		if entry.key != key {
			continue
		}
		if !entry.expiry.IsZero() && !entry.expiry.After(now) {
			continue
		}
		replay := entry.result
		replay.Replayed = true
		return replay, true
	}
	return GrantResult{}, false
}

// recordGrantLocked appends an applied grant to the bounded ledger.
func (tm *LimitsManager) recordGrantLocked(req *GrantRequest, result *GrantResult, now time.Time) {
	if req.IdempotencyKey == "" {
		return
	}
	entry := appliedGrant{
		key:    req.IdempotencyKey,
		at:     now,
		result: *result,
	}
	if req.IdempotencyWindow > 0 {
		entry.expiry = now.Add(req.IdempotencyWindow)
	}
	tm.grantLedger = append(tm.grantLedger, entry)
	if len(tm.grantLedger) > grantLedgerSize {
		tm.grantLedger = tm.grantLedger[len(tm.grantLedger)-grantLedgerSize:]
	}
}

// clearSessionExtensionLocked drops the current session's duration grant and
// the replay records of grants that ended with it. Day grants outlive the
// session and are kept.
// Persistence failures are logged, not returned: the in-memory clear is the
// safe direction, and a stale stored grant is discarded at restore time when
// its recipient no longer matches.
func (tm *LimitsManager) clearSessionExtensionLocked() {
	if tm.sessionExtension == nil && len(tm.grantLedger) == 0 {
		return
	}
	tm.sessionExtension = nil
	// A grant that also raised today's limits or the time bank is still in
	// force after the session, so a retry of it must still replay rather
	// than grant again.
	kept := tm.grantLedger[:0]
	for i := range tm.grantLedger {
		if tm.grantLedger[i].result.outlivesSession() {
			kept = append(kept, tm.grantLedger[i])
		}
	}
	tm.grantLedger = kept
	if len(tm.grantLedger) == 0 {
		tm.grantLedger = nil
	}
	if err := tm.persistExtensionsLocked(nil, tm.dayWaivers, tm.dayExtensions); err != nil {
		log.Warn().Err(err).Msg("playtime: failed to clear stored session extension")
	}
}

// outlivesSession reports whether any part of a grant lasts past the
// session it was made in.
func (r *GrantResult) outlivesSession() bool {
	return r.Mode == GrantModeToday || r.Launches > 0 || r.Bank || r.DailyExtension > 0
}

// pruneExpiredWaivers drops lapsed day waivers and day extensions and
// rewrites the stored snapshot when anything actually changed.
func (tm *LimitsManager) pruneExpiredWaivers() {
	now := tm.clock.Now()

	tm.mu.Lock()
	defer tm.mu.Unlock()

	if len(tm.dayWaivers) == 0 && len(tm.dayExtensions) == 0 {
		return
	}
	nextWaivers := tm.copyWaiversLocked(now)
	nextExts := tm.copyDayExtensionsLocked(now)
	if len(nextWaivers) == len(tm.dayWaivers) && len(nextExts) == len(tm.dayExtensions) {
		return
	}
	if err := tm.persistExtensionsLocked(tm.sessionExtension, nextWaivers, nextExts); err != nil {
		log.Warn().Err(err).Msg("playtime: failed to prune stored day grants")
		return
	}
	tm.dayWaivers = nextWaivers
	tm.dayExtensions = nextExts
}

// nextLocalMidnight returns the start of the next local day. Building the
// date rather than adding 24 hours keeps the boundary correct across DST.
func nextLocalMidnight(now time.Time) time.Time {
	year, month, day := now.Date()
	return time.Date(year, month, day+1, 0, 0, 0, 0, now.Location())
}

// persistedExtensions is the stored form of the manager's grant state. It
// holds resolved profile IDs only: switch IDs are bearer credentials and
// never reach durable storage.
type persistedExtensions struct {
	Session       *persistedSessionExtension `json:"session,omitempty"`
	DayWaivers    []persistedDayWaiver       `json:"dayWaivers,omitempty"`
	DayExtensions []persistedDayExtension    `json:"dayExtensions,omitempty"`
	Version       int                        `json:"version"`
}

type persistedSessionExtension struct {
	UpdatedAt           time.Time `json:"updatedAt"`
	RecipientProfileID  string    `json:"recipientProfileId"`
	AuthorizerProfileID string    `json:"authorizerProfileId"`
	TotalSeconds        int64     `json:"totalSeconds"`
}

type persistedDayWaiver struct {
	Expires             time.Time `json:"expires"`
	ProfileID           string    `json:"profileId"`
	AuthorizerProfileID string    `json:"authorizerProfileId"`
}

// persistedDayExtension is added to the version 1 snapshot without a version
// change: a build that predates it ignores the field, losing only today's
// extra time and launches.
type persistedDayExtension struct {
	Expires             time.Time `json:"expires"`
	ProfileID           string    `json:"profileId"`
	AuthorizerProfileID string    `json:"authorizerProfileId"`
	Seconds             int64     `json:"seconds,omitempty"`
	Launches            int       `json:"launches,omitempty"`
}

// persistExtensionsLocked writes the complete snapshot, or deletes the key
// when there is nothing left to remember.
func (tm *LimitsManager) persistExtensionsLocked(
	session *sessionExtension,
	waivers map[string]dayWaiver,
	dayExts map[string]dayExtension,
) error {
	if tm.db == nil || tm.db.UserDB == nil {
		return ErrGrantUnavailable
	}

	encoded, ok, err := encodeExtensions(session, waivers, dayExts)
	if err != nil {
		return err
	}
	if !ok {
		if err := tm.db.UserDB.DeleteDeviceState(database.DeviceStateKeyPlaytimeExtensions); err != nil {
			return fmt.Errorf("failed to delete playtime extension state: %w", err)
		}
		return nil
	}
	if err := tm.db.UserDB.SetDeviceState(database.DeviceStateKeyPlaytimeExtensions, encoded); err != nil {
		return fmt.Errorf("failed to store playtime extension state: %w", err)
	}
	return nil
}

// encodeExtensions renders the stored snapshot. ok is false when there is
// nothing left to remember and the key should be deleted.
func encodeExtensions(
	session *sessionExtension,
	waivers map[string]dayWaiver,
	dayExts map[string]dayExtension,
) (encoded string, ok bool, err error) {
	if session == nil && len(waivers) == 0 && len(dayExts) == 0 {
		return "", false, nil
	}

	state := persistedExtensions{Version: extensionsStateVersion}
	if session != nil {
		state.Session = &persistedSessionExtension{
			RecipientProfileID:  session.recipientProfileID,
			AuthorizerProfileID: session.authorizerProfileID,
			TotalSeconds:        int64(session.total / time.Second),
			UpdatedAt:           session.updatedAt,
		}
	}
	for profileID, waiver := range waivers {
		state.DayWaivers = append(state.DayWaivers, persistedDayWaiver{
			ProfileID:           profileID,
			AuthorizerProfileID: waiver.authorizerProfileID,
			Expires:             waiver.expires,
		})
	}
	for profileID, ext := range dayExts {
		state.DayExtensions = append(state.DayExtensions, persistedDayExtension{
			ProfileID:           profileID,
			AuthorizerProfileID: ext.authorizerProfileID,
			Expires:             ext.expires,
			Seconds:             int64(ext.duration / time.Second),
			Launches:            ext.launches,
		})
	}

	data, err := json.Marshal(state)
	if err != nil {
		return "", false, fmt.Errorf("failed to encode playtime extension state: %w", err)
	}
	return string(data), true, nil
}

// RestoreExtensions reloads granted extensions after a restart. It must run
// after RestoreSessionFromHistory so it can see whether the session the
// duration grant belongs to actually came back.
//
// Day waivers restore on their own: they are scoped to a profile and a
// calendar day, not to a session. A duration grant only restores when its
// session was restored and the recipient still matches, so a grant cannot be
// carried into somebody else's session by restarting the service.
func (tm *LimitsManager) RestoreExtensions(now time.Time) {
	if tm.db == nil || tm.db.UserDB == nil {
		return
	}

	raw, ok, err := tm.db.UserDB.GetDeviceState(database.DeviceStateKeyPlaytimeExtensions)
	if err != nil {
		log.Warn().Err(err).Msg("playtime: failed to read stored extensions")
		return
	}
	if !ok || raw == "" {
		return
	}

	var state persistedExtensions
	if decodeErr := json.Unmarshal([]byte(raw), &state); decodeErr != nil {
		log.Warn().Err(decodeErr).Msg("playtime: discarding malformed extension state")
		tm.discardStoredExtensions()
		return
	}
	if state.Version != extensionsStateVersion {
		log.Warn().
			Int("version", state.Version).
			Int("expected", extensionsStateVersion).
			Msg("playtime: discarding extension state written by another version")
		tm.discardStoredExtensions()
		return
	}

	waivers := make(map[string]dayWaiver, len(state.DayWaivers))
	for i := range state.DayWaivers {
		stored := &state.DayWaivers[i]
		// Keep future waivers under an unreliable clock so a device that
		// boots before NTP does not silently drop a grant.
		if helpers.IsClockReliable(now) && !stored.Expires.After(now) {
			continue
		}
		waivers[stored.ProfileID] = dayWaiver{
			expires:             stored.Expires,
			authorizerProfileID: stored.AuthorizerProfileID,
		}
	}

	dayExts := make(map[string]dayExtension, len(state.DayExtensions))
	for i := range state.DayExtensions {
		stored := &state.DayExtensions[i]
		if helpers.IsClockReliable(now) && !stored.Expires.After(now) {
			continue
		}
		dayExts[stored.ProfileID] = dayExtension{
			expires:             stored.Expires,
			authorizerProfileID: stored.AuthorizerProfileID,
			duration:            time.Duration(stored.Seconds) * time.Second,
			launches:            stored.Launches,
		}
	}

	tm.mu.Lock()
	restoredSession := tm.state != StateReset
	recipient := tm.effectiveProfileIDLocked()

	var session *sessionExtension
	switch {
	case state.Session == nil:
	case !restoredSession:
		log.Info().Msg("playtime: discarding stored session extension, no session restored")
	case state.Session.RecipientProfileID != recipient:
		log.Info().
			Str("stored_profile_id", state.Session.RecipientProfileID).
			Str("effective_profile_id", recipient).
			Msg("playtime: discarding stored session extension, recipient changed")
	default:
		session = &sessionExtension{
			recipientProfileID:  state.Session.RecipientProfileID,
			authorizerProfileID: state.Session.AuthorizerProfileID,
			total:               time.Duration(state.Session.TotalSeconds) * time.Second,
			updatedAt:           state.Session.UpdatedAt,
		}
	}

	tm.sessionExtension = session
	tm.dayWaivers = waivers
	tm.dayExtensions = dayExts
	err = tm.persistExtensionsLocked(session, waivers, dayExts)
	tm.mu.Unlock()

	if err != nil {
		log.Warn().Err(err).Msg("playtime: failed to rewrite extension state after restore")
	}

	if session != nil {
		log.Info().
			Dur("session_extension", session.total).
			Str("recipient_profile_id", session.recipientProfileID).
			Msg("playtime: restored session extension")
	}
	if len(waivers) > 0 {
		log.Info().Int("day_waivers", len(waivers)).Msg("playtime: restored day waivers")
	}
	if len(dayExts) > 0 {
		log.Info().Int("day_extensions", len(dayExts)).Msg("playtime: restored day extensions")
	}
}

// discardStoredExtensions removes state this build cannot interpret, so a
// device does not carry an unreadable grant forward indefinitely.
func (tm *LimitsManager) discardStoredExtensions() {
	if err := tm.db.UserDB.DeleteDeviceState(database.DeviceStateKeyPlaytimeExtensions); err != nil {
		log.Warn().Err(err).Msg("playtime: failed to discard stored extensions")
	}
}

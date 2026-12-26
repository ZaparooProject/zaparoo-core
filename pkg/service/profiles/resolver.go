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

package profiles

import (
	"errors"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
)

// LimitsResolver layers the active profile's playtime limit overrides over
// the global config. It satisfies the playtime.LimitsProvider interface.
// Reads come from the in-memory active-profile snapshot, never the
// database, so it is safe on the limit-check hot path.
//
// An explicit (non-nil) profile field wins; a nil field inherits the
// global config value. A "0" duration string means explicitly unlimited.
// Warning intervals are device UX, not per-person policy, and always come
// from global config.
type LimitsResolver struct {
	cfg    *config.Instance
	st     *state.State
	lookup func(profileID string) (*database.Profile, error)
}

// NewLimitsResolver creates a resolver over the global config and the
// service state holding the active profile.
func NewLimitsResolver(cfg *config.Instance, st *state.State) *LimitsResolver {
	return &LimitsResolver{cfg: cfg, st: st}
}

// PlaytimeLimitsEnabled returns the active profile's enabled override, or
// the global config value when no profile is active or it has no override.
func (r *LimitsResolver) PlaytimeLimitsEnabled() bool {
	if p := r.st.ActiveProfile(); p != nil && p.LimitsEnabled != nil {
		return *p.LimitsEnabled
	}
	return r.cfg.PlaytimeLimitsEnabled()
}

// DailyLimit returns the active profile's daily limit override, or the
// global config value. Returns 0 for "no limit".
func (r *LimitsResolver) DailyLimit() time.Duration {
	if p := r.st.ActiveProfile(); p != nil && hasLimitOverride(p.DailyLimit) {
		return parseLimit(*p.DailyLimit)
	}
	return r.cfg.DailyLimit()
}

// SessionLimit returns the active profile's session limit override, or the
// global config value. Returns 0 for "no limit".
func (r *LimitsResolver) SessionLimit() time.Duration {
	if p := r.st.ActiveProfile(); p != nil && hasLimitOverride(p.SessionLimit) {
		return parseLimit(*p.SessionLimit)
	}
	return r.cfg.SessionLimit()
}

// LaunchLimit returns the active profile's daily launch limit override, or
// the global config value. Returns 0 for "no limit".
func (r *LimitsResolver) LaunchLimit() int {
	if p := r.st.ActiveProfile(); p != nil && p.LaunchLimit != nil {
		return max(*p.LaunchLimit, 0)
	}
	return r.cfg.LaunchLimit()
}

// Bank returns the active profile's time bank settings, each field
// overridden separately like the other limits.
func (r *LimitsResolver) Bank() playtime.BankSettings {
	if p := r.st.ActiveProfile(); p != nil {
		return r.resolveBank(p.BankEnabled, p.BankDeposit, p.BankMax)
	}
	return r.resolveBank(nil, nil, nil)
}

// SetProfileLookup sets how profiles other than the active one are read,
// for ProfileBank. Without it, they cannot be read.
func (r *LimitsResolver) SetProfileLookup(lookup func(profileID string) (*database.Profile, error)) {
	r.lookup = lookup
}

// ProfileBank returns whether limits are enforced for any profile and how
// its time bank is set up. The active profile is read from its snapshot;
// another profile is read from the database. A profile that cannot be read
// returns an error, so the caller can leave its play to be taken off later
// rather than letting it through for free.
func (r *LimitsResolver) ProfileBank(
	profileID string,
) (limitsEnabled bool, bank playtime.BankSettings, err error) {
	if profileID == "" {
		return r.cfg.PlaytimeLimitsEnabled(), r.resolveBank(nil, nil, nil), nil
	}
	// One snapshot answers both questions, so a switch in between cannot
	// pair this profile's identity with the next profile's settings.
	if p := r.st.ActiveProfile(); p != nil && p.ProfileID == profileID {
		return r.limitsEnabled(p.LimitsEnabled), r.resolveBank(p.BankEnabled, p.BankDeposit, p.BankMax), nil
	}
	if r.lookup == nil {
		return false, playtime.BankSettings{}, errors.New("no profile lookup")
	}
	p, err := r.lookup(profileID)
	if err != nil {
		return false, playtime.BankSettings{}, fmt.Errorf("read profile limits: %w", err)
	}
	if p == nil {
		return false, playtime.BankSettings{}, fmt.Errorf("read profile limits: %s not found", profileID)
	}
	return r.limitsEnabled(p.LimitsEnabled), r.resolveBank(p.BankEnabled, p.BankDeposit, p.BankMax), nil
}

// limitsEnabled resolves an enabled override against the global setting.
func (r *LimitsResolver) limitsEnabled(override *bool) bool {
	if override != nil {
		return *override
	}
	return r.cfg.PlaytimeLimitsEnabled()
}

func (r *LimitsResolver) resolveBank(enabled *bool, deposit, maxBalance *string) playtime.BankSettings {
	bank := playtime.BankSettings{
		Enabled: r.cfg.PlaytimeBankEnabled(),
		Deposit: r.cfg.BankDeposit(),
		Max:     r.cfg.BankMax(),
	}
	if enabled != nil {
		bank.Enabled = *enabled
	}
	if deposit != nil {
		bank.Deposit = parseLimit(*deposit)
	}
	if maxBalance != nil {
		bank.Max = parseLimit(*maxBalance)
	}
	return bank
}

// WarningIntervals always returns the global config warning intervals.
func (r *LimitsResolver) WarningIntervals() []time.Duration {
	return r.cfg.WarningIntervals()
}

// ActiveProfileID returns the active profile's ID, or "" when no profile
// is active. The playtime limits manager uses this to scope daily usage
// accounting to the active profile's attributed history.
func (r *LimitsResolver) ActiveProfileID() string {
	if p := r.st.ActiveProfile(); p != nil {
		return p.ProfileID
	}
	return ""
}

// hasLimitOverride reports whether a profile sets its own duration limit. An
// empty string does not: Core 2.25 and older stored one when a limit was
// cleared, and "0" is what lifts a limit.
func hasLimitOverride(limit *string) bool {
	return limit != nil && *limit != ""
}

// parseLimit parses a stored limit duration string. Strings are validated
// at write time; an unparseable value degrades to 0 (no limit), matching
// the config accessors' behavior.
func parseLimit(s string) time.Duration {
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}
	return d
}

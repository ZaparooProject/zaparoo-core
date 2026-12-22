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

package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlaytimeSyncEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		sync *bool
		name string
		want bool
	}{
		{name: "unset defaults disabled", sync: nil, want: false},
		{name: "explicitly disabled", sync: boolPtr(false), want: false},
		{name: "explicitly enabled", sync: boolPtr(true), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := &Instance{vals: Values{Playtime: Playtime{Sync: tt.sync}}}
			assert.Equal(t, tt.want, inst.PlaytimeSyncEnabled())
		})
	}
}

func TestPlaytimeLimitsEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		enabled *bool
		name    string
		want    bool
	}{
		{
			name:    "nil returns false",
			enabled: nil,
			want:    false,
		},
		{
			name:    "false returns false",
			enabled: boolPtr(false),
			want:    false,
		},
		{
			name:    "true returns true",
			enabled: boolPtr(true),
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							Enabled: tt.enabled,
						},
					},
				},
			}

			got := inst.PlaytimeLimitsEnabled()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDailyLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		limit string
		name  string
		want  time.Duration
	}{
		{
			name:  "empty string returns 0",
			limit: "",
			want:  0,
		},
		{
			name:  "valid duration in hours",
			limit: "2h",
			want:  2 * time.Hour,
		},
		{
			name:  "valid duration in minutes",
			limit: "90m",
			want:  90 * time.Minute,
		},
		{
			name:  "invalid duration returns 0",
			limit: "invalid",
			want:  0,
		},
		{
			name:  "complex duration",
			limit: "1h30m",
			want:  90 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							Daily: tt.limit,
						},
					},
				},
			}

			got := inst.DailyLimit()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSessionLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		limit string
		name  string
		want  time.Duration
	}{
		{
			name:  "empty string returns 0",
			limit: "",
			want:  0,
		},
		{
			name:  "valid duration in minutes",
			limit: "45m",
			want:  45 * time.Minute,
		},
		{
			name:  "valid duration in hours",
			limit: "1h",
			want:  1 * time.Hour,
		},
		{
			name:  "invalid duration returns 0",
			limit: "not-a-duration",
			want:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							Session: tt.limit,
						},
					},
				},
			}

			got := inst.SessionLimit()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestWarningIntervals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		intervals []string
		name      string
		want      []time.Duration
	}{
		{
			name:      "nil returns defaults",
			intervals: nil,
			want:      []time.Duration{5 * time.Minute, 2 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "empty slice returns defaults",
			intervals: []string{},
			want:      []time.Duration{5 * time.Minute, 2 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "valid intervals",
			intervals: []string{"10m", "5m", "1m"},
			want:      []time.Duration{10 * time.Minute, 5 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "skips invalid intervals",
			intervals: []string{"10m", "invalid", "1m"},
			want:      []time.Duration{10 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "skips zero and negative intervals",
			intervals: []string{"10m", "0m", "-5m", "1m"},
			want:      []time.Duration{10 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "custom intervals",
			intervals: []string{"15m", "7m", "3m", "30s"},
			want: []time.Duration{
				15 * time.Minute,
				7 * time.Minute,
				3 * time.Minute,
				30 * time.Second,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							Warnings: tt.intervals,
						},
					},
				},
			}

			got := inst.WarningIntervals()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPlaytimeRetention(t *testing.T) {
	t.Parallel()

	tests := []struct {
		retention *int
		name      string
		want      int
	}{
		{
			name:      "nil returns 365 days default",
			retention: nil,
			want:      365,
		},
		{
			name:      "zero returns zero",
			retention: intPtr(0),
			want:      0,
		},
		{
			name:      "custom value",
			retention: intPtr(90),
			want:      90,
		},
		{
			name:      "one year",
			retention: intPtr(365),
			want:      365,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Retention: tt.retention,
					},
				},
			}

			got := inst.PlaytimeRetention()
			assert.Equal(t, tt.want, got)
		})
	}
}

func intPtr(i int) *int {
	return &i
}

func TestSetPlaytimeLimitsEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		initial *bool
		name    string
		set     bool
		want    bool
	}{
		{
			name:    "set to true",
			initial: nil,
			set:     true,
			want:    true,
		},
		{
			name:    "set to false",
			initial: boolPtr(true),
			set:     false,
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							Enabled: tt.initial,
						},
					},
				},
			}

			inst.SetPlaytimeLimitsEnabled(tt.set)
			got := inst.PlaytimeLimitsEnabled()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSetDailyLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		duration  string
		wantError bool
		wantValue time.Duration
	}{
		{
			name:      "valid duration",
			duration:  "2h30m",
			wantError: false,
			wantValue: 2*time.Hour + 30*time.Minute,
		},
		{
			name:      "empty string clears limit",
			duration:  "",
			wantError: false,
			wantValue: 0,
		},
		{
			name:      "invalid duration returns error",
			duration:  "not-valid",
			wantError: true,
		},
		{
			name:      "valid hours only",
			duration:  "3h",
			wantError: false,
			wantValue: 3 * time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{},
					},
				},
			}

			err := inst.SetDailyLimit(tt.duration)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				got := inst.DailyLimit()
				assert.Equal(t, tt.wantValue, got)
			}
		})
	}
}

func TestSetSessionLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		duration  string
		wantError bool
		wantValue time.Duration
	}{
		{
			name:      "valid duration",
			duration:  "45m",
			wantError: false,
			wantValue: 45 * time.Minute,
		},
		{
			name:      "empty string clears limit",
			duration:  "",
			wantError: false,
			wantValue: 0,
		},
		{
			name:      "invalid duration returns error",
			duration:  "invalid",
			wantError: true,
		},
		{
			name:      "valid hours",
			duration:  "1h",
			wantError: false,
			wantValue: 1 * time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{},
					},
				},
			}

			err := inst.SetSessionLimit(tt.duration)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				got := inst.SessionLimit()
				assert.Equal(t, tt.wantValue, got)
			}
		})
	}
}

func TestSetWarningIntervals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		intervals []string
		wantValue []time.Duration
		wantError bool
	}{
		{
			name:      "valid intervals",
			intervals: []string{"10m", "5m", "2m"},
			wantError: false,
			wantValue: []time.Duration{10 * time.Minute, 5 * time.Minute, 2 * time.Minute},
		},
		{
			name:      "empty slice sets defaults",
			intervals: []string{},
			wantError: false,
			wantValue: []time.Duration{5 * time.Minute, 2 * time.Minute, 1 * time.Minute},
		},
		{
			name:      "invalid interval returns error",
			intervals: []string{"10m", "not-valid", "2m"},
			wantError: true,
		},
		{
			name:      "mixed valid durations",
			intervals: []string{"15m", "30s"},
			wantError: false,
			wantValue: []time.Duration{15 * time.Minute, 30 * time.Second},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{},
					},
				},
			}

			err := inst.SetWarningIntervals(tt.intervals)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				got := inst.WarningIntervals()
				assert.Equal(t, tt.wantValue, got)
			}
		})
	}
}

func TestSetPlaytimeRetention(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		days int
		want int
	}{
		{
			name: "set to 30 days",
			days: 30,
			want: 30,
		},
		{
			name: "set to 0 disables cleanup",
			days: 0,
			want: 0,
		},
		{
			name: "set to 365 days",
			days: 365,
			want: 365,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{},
				},
			}

			inst.SetPlaytimeRetention(tt.days)
			got := inst.PlaytimeRetention()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSessionResetTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reset *string
		name  string
		want  time.Duration
	}{
		{
			name:  "nil returns 20 minute default",
			reset: nil,
			want:  20 * time.Minute,
		},
		{
			name:  "zero disables session reset",
			reset: stringPtr("0"),
			want:  0,
		},
		{
			name:  "valid duration in minutes",
			reset: stringPtr("15m"),
			want:  15 * time.Minute,
		},
		{
			name:  "valid duration in hours",
			reset: stringPtr("1h"),
			want:  1 * time.Hour,
		},
		{
			name:  "invalid duration returns default",
			reset: stringPtr("invalid"),
			want:  20 * time.Minute,
		},
		{
			name:  "complex duration",
			reset: stringPtr("30m"),
			want:  30 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{
							SessionReset: tt.reset,
						},
					},
				},
			}

			got := inst.SessionResetTimeout()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSetSessionResetTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		duration  *string
		name      string
		wantValue time.Duration
		wantError bool
	}{
		{
			name:      "valid duration",
			duration:  stringPtr("15m"),
			wantError: false,
			wantValue: 15 * time.Minute,
		},
		{
			name:      "zero disables timeout",
			duration:  stringPtr("0"),
			wantError: false,
			wantValue: 0,
		},
		{
			name:      "nil resets to default",
			duration:  nil,
			wantError: false,
			wantValue: 20 * time.Minute,
		},
		{
			name:      "invalid duration returns error",
			duration:  stringPtr("not-valid"),
			wantError: true,
		},
		{
			name:      "valid hours",
			duration:  stringPtr("2h"),
			wantError: false,
			wantValue: 2 * time.Hour,
		},
		{
			name:      "empty string is valid (same as nil)",
			duration:  stringPtr(""),
			wantError: false,
			wantValue: 20 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Playtime: Playtime{
						Limits: PlaytimeLimits{},
					},
				},
			}

			err := inst.SetSessionResetTimeout(tt.duration)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				got := inst.SessionResetTimeout()
				assert.Equal(t, tt.wantValue, got)
			}
		})
	}
}

func stringPtr(s string) *string {
	return &s
}

func TestPlaytimeBankAndLaunchSettings(t *testing.T) {
	t.Parallel()

	inst := &Instance{}
	assert.False(t, inst.PlaytimeBankEnabled(), "the bank is off by default")
	assert.Equal(t, time.Duration(0), inst.BankDeposit())
	assert.Equal(t, time.Duration(0), inst.BankMax())
	assert.Equal(t, 0, inst.LaunchLimit())

	inst.SetPlaytimeBankEnabled(true)
	require.NoError(t, inst.SetBankDeposit("30m"))
	require.NoError(t, inst.SetBankMax("5h"))
	require.NoError(t, inst.SetLaunchLimit(4))
	assert.True(t, inst.PlaytimeBankEnabled())
	assert.Equal(t, 30*time.Minute, inst.BankDeposit())
	assert.Equal(t, 5*time.Hour, inst.BankMax())
	assert.Equal(t, 4, inst.LaunchLimit())

	require.Error(t, inst.SetBankDeposit("-30m"))
	require.Error(t, inst.SetBankMax("soon"))
	require.Error(t, inst.SetLaunchLimit(-1))
	assert.Equal(t, 30*time.Minute, inst.BankDeposit(), "a refused value leaves the setting alone")

	require.NoError(t, inst.SetBankDeposit(""))
	assert.Equal(t, time.Duration(0), inst.BankDeposit())

	// Hand-edited values that do not parse turn the setting off.
	edited := &Instance{vals: Values{Playtime: Playtime{Limits: PlaytimeLimits{
		BankDeposit: "-1h", BankMax: "lots", Launches: -2,
	}}}}
	assert.Equal(t, time.Duration(0), edited.BankDeposit())
	assert.Equal(t, time.Duration(0), edited.BankMax())
	assert.Equal(t, 0, edited.LaunchLimit())
}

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

package screenscraper

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPacerSpacesRequests(t *testing.T) {
	t.Parallel()
	clock := clockwork.NewFakeClock()
	p := newPacer(clock, 30) // one request every 2s
	require.NoError(t, p.wait(t.Context()), "the first request goes at once")

	done := make(chan error, 1)
	go func() { done <- p.wait(t.Context()) }()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	clock.Advance(time.Second)
	select {
	case <-done:
		t.Fatal("second request went before its slot")
	default:
	}
	clock.Advance(time.Second)
	require.NoError(t, <-done)

	// An idle pacer does not bank slots.
	clock.Advance(time.Minute)
	require.NoError(t, p.wait(t.Context()))
}

func TestPacerDefaultsAndCancel(t *testing.T) {
	t.Parallel()
	clock := clockwork.NewFakeClock()
	p := newPacer(clock, 0)
	assert.Equal(t, time.Minute/defaultPerMinute, p.interval)
	require.NoError(t, p.wait(t.Context()))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, p.wait(ctx), context.Canceled)
}

func TestQuotaGate(t *testing.T) {
	t.Parallel()
	g := &quotaGate{clock: clockwork.NewFakeClock()}
	require.NoError(t, g.check(), "no reply yet means no limit known")

	g.mu.Lock()
	g.quota, g.known = Quota{MaxRequestsPerDay: 100, RequestsToday: 99}, true
	g.mu.Unlock()
	require.NoError(t, g.check())

	g.mu.Lock()
	g.quota.RequestsToday = 100
	g.mu.Unlock()
	require.ErrorIs(t, g.check(), ErrDailyQuota)

	g.mu.Lock()
	g.quota = Quota{MaxRequestsPerDay: 100, MaxFailedPerDay: 10, FailedToday: 10}
	g.mu.Unlock()
	require.ErrorIs(t, g.check(), ErrTooManyUnknown)
}

func TestQuotaGateRemembersRefusal(t *testing.T) {
	t.Parallel()
	g := &quotaGate{clock: clockwork.NewFakeClock()}
	g.refuse(ErrNotFound)
	g.refuse(ErrBusy)
	require.NoError(t, g.refused(), "an ordinary miss does not end the run")
	require.NoError(t, g.check())

	g.refuse(ErrBlacklisted)
	g.refuse(ErrDailyQuota)
	require.ErrorIs(t, g.refused(), ErrBlacklisted, "the first refusal is kept")
	require.ErrorIs(t, g.check(), ErrBlacklisted)
}

// testRun is a run with an unpaced pacer, for driving request directly.
func testRun(clock clockwork.Clock) *run {
	return &run{clock: clock, gate: &quotaGate{clock: clock}, pace: &pacer{clock: clock}}
}

func TestRequestRetriesRateLimitWithBackoff(t *testing.T) {
	t.Parallel()
	clock := clockwork.NewFakeClock()
	r := testRun(clock)
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- r.request(t.Context(), func() error {
			if calls.Add(1) < 3 {
				return ErrRateLimited
			}
			return nil
		})
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	assert.Equal(t, int32(1), calls.Load())
	clock.Advance(rateLimitBackoff)
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	assert.Equal(t, int32(2), calls.Load())
	clock.Advance(rateLimitBackoff)
	select {
	case <-done:
		t.Fatal("the second backoff is twice the first")
	default:
	}
	clock.Advance(rateLimitBackoff)
	require.NoError(t, <-done)
	assert.Equal(t, int32(3), calls.Load())
}

func TestRequestGivesUpAfterRetries(t *testing.T) {
	t.Parallel()
	clock := clockwork.NewFakeClock()
	r := testRun(clock)
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- r.request(t.Context(), func() error {
			calls.Add(1)
			return ErrBusy
		})
	}()
	for range maxRetries {
		require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
		clock.Advance(busyBackoff * maxRetries)
	}
	require.ErrorIs(t, <-done, ErrBusy)
	assert.Equal(t, int32(maxRetries+1), calls.Load())
}

func TestRequestStopsOnOtherErrorsAndQuota(t *testing.T) {
	t.Parallel()
	r := testRun(clockwork.NewFakeClock())
	var calls int
	err := r.request(t.Context(), func() error {
		calls++
		return ErrNotFound
	})
	require.ErrorIs(t, err, ErrNotFound)
	assert.Equal(t, 1, calls)

	errBoom := errors.New("boom")
	require.ErrorIs(t, r.request(t.Context(), func() error { return errBoom }), errBoom)

	r.gate.mu.Lock()
	r.gate.quota, r.gate.known = Quota{MaxRequestsPerDay: 1, RequestsToday: 1}, true
	r.gate.mu.Unlock()
	calls = 0
	err = r.request(t.Context(), func() error {
		calls++
		return nil
	})
	require.ErrorIs(t, err, ErrDailyQuota)
	assert.Zero(t, calls, "a spent quota sends nothing")
}

func TestRequestSendsNothingAfterRefusal(t *testing.T) {
	t.Parallel()
	r := testRun(clockwork.NewFakeClock())
	var calls int
	call := func() error {
		calls++
		return ErrBadDevCredentials
	}
	require.ErrorIs(t, r.request(t.Context(), call), ErrBadDevCredentials)
	require.ErrorIs(t, r.request(t.Context(), call), ErrBadDevCredentials)
	assert.Equal(t, 1, calls, "a refused run sends no further requests")
}

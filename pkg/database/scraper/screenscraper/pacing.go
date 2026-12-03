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
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
)

const (
	// defaultPerMinute paces requests when the server states no limit.
	defaultPerMinute = 60
	// maxWorkers bounds the threads used whatever the account allows.
	maxWorkers = 16
	// maxRetries is how often a rate-limited or busy request is retried.
	maxRetries = 3
)

// Backoffs before a retry, multiplied by the attempt number. Variables so
// tests can shorten them.
var (
	rateLimitBackoff = 30 * time.Second
	busyBackoff      = time.Minute
)

// pacer spaces requests evenly to stay under a per-minute limit.
type pacer struct {
	next     time.Time
	clock    clockwork.Clock
	mu       syncutil.Mutex
	interval time.Duration
}

func newPacer(clock clockwork.Clock, perMinute int) *pacer {
	if perMinute <= 0 {
		perMinute = defaultPerMinute
	}
	return &pacer{clock: clock, interval: time.Minute / time.Duration(perMinute)}
}

// wait blocks until the caller's slot comes up.
func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := p.clock.Now()
	at := p.next
	if at.Before(now) {
		at = now
	}
	p.next = at.Add(p.interval)
	p.mu.Unlock()
	return sleep(ctx, p.clock, at.Sub(now))
}

func sleep(ctx context.Context, clock clockwork.Clock, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	select {
	case <-clock.After(d):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("screenscraper: %w", ctx.Err())
	}
}

// quotaGate tracks the allowance the server last reported and refuses
// requests once the day's allowance is gone or the server has refused the
// run, so no worker sends another request after a refusal.
type quotaGate struct {
	clock   clockwork.Clock
	refusal error
	quota   Quota
	// gen is the status generation the run started under.
	gen   uint64
	mu    syncutil.Mutex
	known bool
}

// refuse remembers the first run-ending reply.
func (g *quotaGate) refuse(err error) {
	if !fatal(err) {
		return
	}
	g.mu.Lock()
	if g.refusal == nil {
		g.refusal = err
	}
	g.mu.Unlock()
}

// refused returns the reply that ended the run, if any.
func (g *quotaGate) refused() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refusal
}

func (g *quotaGate) set(q *Quota) {
	if q == nil {
		return
	}
	g.mu.Lock()
	g.quota, g.known = *q, true
	g.mu.Unlock()
	recordQuota(g.clock.Now(), g.gen, q)
}

func (g *quotaGate) check() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.refusal != nil {
		return g.refusal
	}
	if !g.known {
		return nil
	}
	q := g.quota
	if q.MaxRequestsPerDay > 0 && q.RequestsToday >= q.MaxRequestsPerDay {
		return ErrDailyQuota
	}
	if q.MaxFailedPerDay > 0 && q.FailedToday >= q.MaxFailedPerDay {
		return ErrTooManyUnknown
	}
	return nil
}

// request runs one counted API call: it waits for the day's allowance and
// the pacer, then retries rate-limited and busy replies with a backoff.
func (r *run) request(ctx context.Context, call func() error) error {
	for attempt := 1; ; attempt++ {
		if err := r.gate.check(); err != nil {
			return err
		}
		if err := r.pace.wait(ctx); err != nil {
			return err
		}
		err := call()
		var backoff time.Duration
		switch {
		case err == nil:
			return nil
		case errors.Is(err, ErrRateLimited):
			backoff = rateLimitBackoff
		case errors.Is(err, ErrBusy):
			backoff = busyBackoff
		default:
			r.gate.refuse(err)
			return err
		}
		if attempt > maxRetries {
			return err
		}
		if err := sleep(ctx, r.clock, backoff*time.Duration(attempt)); err != nil {
			return err
		}
	}
}

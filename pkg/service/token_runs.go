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
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

// tokenRuns tracks the scripts queued tokens are running, each with a
// context for the downloads it starts, so lifting a card in hold mode can
// stop a download its own script started.
type tokenRuns struct {
	runs map[holdTokenKey]map[uint64]context.CancelFunc
	// lifts are the pending stops of cards lifted in hold mode, one per
	// card, so a later lift or putting the card back replaces or ends it.
	lifts map[holdTokenKey]clockwork.Timer
	next  uint64
	mu    syncutil.Mutex
}

// armLift records timer as the pending stop for t, stopping any earlier one.
func (r *tokenRuns) armLift(t *tokens.Token, timer clockwork.Timer) {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lifts == nil {
		r.lifts = make(map[holdTokenKey]clockwork.Timer)
	}
	if old, ok := r.lifts[key]; ok {
		old.Stop()
	}
	r.lifts[key] = timer
}

// stopLift ends the pending stop for t, as when the card is put back. It
// reports whether one was pending.
func (r *tokenRuns) stopLift(t *tokens.Token) bool {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	timer, ok := r.lifts[key]
	if !ok {
		return false
	}
	timer.Stop()
	delete(r.lifts, key)
	return true
}

// firedLift forgets timer once it has run, unless a later lift replaced it.
func (r *tokenRuns) firedLift(t *tokens.Token, timer clockwork.Timer) {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lifts[key] == timer {
		delete(r.lifts, key)
	}
}

// start registers a run of t under parent and returns the context its
// downloads run under, and the func to call when the run ends.
func (r *tokenRuns) start(parent context.Context, t *tokens.Token) (ctx context.Context, end func()) {
	ctx, cancel := context.WithCancel(parent)
	key := newHoldTokenKey(t)
	r.mu.Lock()
	if r.runs == nil {
		r.runs = make(map[holdTokenKey]map[uint64]context.CancelFunc)
	}
	r.next++
	id := r.next
	if r.runs[key] == nil {
		r.runs[key] = make(map[uint64]context.CancelFunc)
	}
	r.runs[key][id] = cancel
	r.mu.Unlock()
	return ctx, func() {
		r.mu.Lock()
		delete(r.runs[key], id)
		if len(r.runs[key]) == 0 {
			delete(r.runs, key)
		}
		r.mu.Unlock()
		cancel()
	}
}

// running reports whether a run of t is still going.
func (r *tokenRuns) running(t *tokens.Token) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs[newHoldTokenKey(t)]) > 0
}

// cancel stops the downloads of every run of t still going and returns how
// many runs it reached.
func (r *tokenRuns) cancel(t *tokens.Token) int {
	r.mu.Lock()
	runs := r.runs[newHoldTokenKey(t)]
	cancels := make([]context.CancelFunc, 0, len(runs))
	for _, c := range runs {
		cancels = append(cancels, c)
	}
	r.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	return len(cancels)
}

type installCtxKey struct{}

// withInstallContext carries the context a token's downloads run under on
// the context its script runs under.
func withInstallContext(runCtx, installCtx context.Context) context.Context {
	return context.WithValue(runCtx, installCtxKey{}, installCtx)
}

// installContextFrom returns the context a script's downloads run under, nil
// when it did not come from a queued token.
func installContextFrom(ctx context.Context) context.Context {
	if installCtx, ok := ctx.Value(installCtxKey{}).(context.Context); ok {
		return installCtx
	}
	return nil
}

// stopLiftedCardRun stops, once the exit delay passes, a download that the
// run of a card lifted in hold mode is still doing, as hold mode stops the
// game the card started. A card put back before then keeps it going. The
// card's run, not media, is what it owns at this point, so the exit timer
// does not cover it.
func stopLiftedCardRun(svc *ServiceContext, clock clockwork.Clock, removed *tokens.Token) {
	if removed == nil || removed.Source != tokens.SourceReader || !svc.runs.running(removed) {
		return
	}
	policy := withHoldOwnerTraits(svc.State, removed)
	if !holdModeForToken(svc, &policy) {
		return
	}
	r, ok := svc.State.GetReader(removed.ReaderID)
	if !ok || !readers.HasCapability(r, readers.CapabilityRemovable) {
		return
	}
	lifted := *removed
	delay := time.Duration(float64(svc.Config.ReadersScan().ExitDelay) * float64(time.Second))
	var timer clockwork.Timer
	fired := make(chan struct{})
	timer = clock.AfterFunc(delay, func() {
		<-fired
		svc.runs.firedLift(&lifted, timer)
		active := svc.State.GetActiveCard()
		if helpers.TokensEqual(&lifted, &active) {
			log.Debug().Msg("lifted card put back, its run continues")
			return
		}
		if n := svc.runs.cancel(&lifted); n > 0 {
			log.Info().Msg("card lifted in hold mode, stopping the download its run started")
		}
	})
	svc.runs.armLift(&lifted, timer)
	close(fired)
}

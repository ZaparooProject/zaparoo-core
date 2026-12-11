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

// tokenRun is one run of a queued token: the cancel for the downloads it
// starts, and whether lifting its card stops them.
type tokenRun struct {
	cancel context.CancelFunc
	hold   bool
}

// cardLift is the pending stop of a card lifted in hold mode. It stays after
// its timer fires, so a run of the card that registers only then is stopped
// as well.
type cardLift struct {
	timer clockwork.Timer
	fired bool
}

// tokenRuns tracks the scripts queued tokens are running, each with a
// context for the downloads it starts, so lifting a card in hold mode can
// stop a download its own script started.
type tokenRuns struct {
	runs map[holdTokenKey]map[uint64]tokenRun
	// lifts are the cards lifted in hold mode, one per card, so a later lift
	// or putting the card back replaces or ends it.
	lifts map[holdTokenKey]*cardLift
	next  uint64
	mu    syncutil.Mutex
}

// armLift records timer as the pending stop for t, stopping any earlier one.
func (r *tokenRuns) armLift(t *tokens.Token, timer clockwork.Timer) {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lifts == nil {
		r.lifts = make(map[holdTokenKey]*cardLift)
	}
	if old, ok := r.lifts[key]; ok {
		old.timer.Stop()
	} else if len(r.lifts) >= maxPendingHoldRemovals {
		for k, l := range r.lifts {
			l.timer.Stop()
			delete(r.lifts, k)
			break
		}
	}
	r.lifts[key] = &cardLift{timer: timer}
}

// stopLift forgets the lift of t, as when the card is put back. It reports
// whether one was recorded.
func (r *tokenRuns) stopLift(t *tokens.Token) bool {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	lift, ok := r.lifts[key]
	if !ok {
		return false
	}
	lift.timer.Stop()
	delete(r.lifts, key)
	return true
}

// fireLift runs the stop timer armed for t. Unless a later lift replaced
// timer or the card was put back, it stops the downloads of every run of t
// that lifting stops, and returns how many it reached. The check and the
// stop are one step, so a replacement cannot land between them.
func (r *tokenRuns) fireLift(t *tokens.Token, timer clockwork.Timer, putBack bool) int {
	key := newHoldTokenKey(t)
	r.mu.Lock()
	defer r.mu.Unlock()
	lift, ok := r.lifts[key]
	if !ok || lift.timer != timer {
		return 0
	}
	if putBack {
		delete(r.lifts, key)
		return 0
	}
	lift.fired = true
	n := 0
	for _, run := range r.runs[key] {
		if run.hold {
			run.cancel()
			n++
		}
	}
	return n
}

// start registers a run of t under parent and returns the context its
// downloads run under, and the func to call when the run ends. hold is
// whether lifting t's card stops those downloads; a run whose card was
// lifted and its delay passed before it got here starts stopped.
func (r *tokenRuns) start(
	parent context.Context,
	t *tokens.Token,
	hold bool,
) (ctx context.Context, end func()) {
	ctx, cancel := context.WithCancel(parent)
	key := newHoldTokenKey(t)
	r.mu.Lock()
	if r.runs == nil {
		r.runs = make(map[holdTokenKey]map[uint64]tokenRun)
	}
	r.next++
	id := r.next
	if r.runs[key] == nil {
		r.runs[key] = make(map[uint64]tokenRun)
	}
	r.runs[key][id] = tokenRun{cancel: cancel, hold: hold}
	lifted := hold && r.lifts[key] != nil && r.lifts[key].fired
	r.mu.Unlock()
	if lifted {
		log.Info().Msg("card was lifted in hold mode before its run started, its downloads are stopped")
		cancel()
	}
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

// liftStopsRun reports whether lifting the card of t, a token about to run,
// stops the downloads its run starts: it came from a reader and is held, by
// its own resolved #hold or #tap trait, else its reader's mode, else the
// global one.
func liftStopsRun(svc *ServiceContext, t *tokens.Token) bool {
	return t.Source == tokens.SourceReader && holdModeForToken(svc, t)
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
// run of a card lifted from a removable reader is still doing, as hold mode
// stops the game the card started. Whether a run is held was settled from its
// traits when it started. A card put back before then keeps it going. The
// lift is recorded even with no run going yet, since the card's queued run
// may register after it.
func stopLiftedCardRun(svc *ServiceContext, clock clockwork.Clock, removed *tokens.Token) {
	if removed == nil || removed.Source != tokens.SourceReader {
		return
	}
	r, ok := svc.State.GetReader(removed.ReaderID)
	if !ok || !readers.HasCapability(r, readers.CapabilityRemovable) {
		return
	}
	lifted := *removed
	delay := time.Duration(float64(svc.Config.ReadersScan().ExitDelay) * float64(time.Second))
	var timer clockwork.Timer
	armed := make(chan struct{})
	timer = clock.AfterFunc(delay, func() {
		<-armed
		active := svc.State.GetActiveCard()
		putBack := helpers.TokensEqual(&lifted, &active)
		if putBack {
			log.Debug().Msg("lifted card put back, its run continues")
		}
		if n := svc.runs.fireLift(&lifted, timer, putBack); n > 0 {
			log.Info().Msg("card lifted in hold mode, stopping the download its run started")
		}
	})
	svc.runs.armLift(&lifted, timer)
	close(armed)
}

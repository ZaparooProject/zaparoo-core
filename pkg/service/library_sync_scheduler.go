/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/decks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/librarysync"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

type librarySyncTimings struct {
	// check paces how often the loop looks at its triggers.
	check time.Duration
	// idleSlice is how long the pass waits for the device to fall quiet before
	// looking at the Library sync setting again.
	idleSlice time.Duration
	// startup delays the first pass past the boot burst.
	startup time.Duration
	// recheck is how long a quiet pass is trusted before the next one.
	recheck        time.Duration
	initialBackoff time.Duration
	maxBackoff     time.Duration
	idleQuiet      time.Duration
	idleMaxWait    time.Duration
}

var defaultLibrarySyncTimings = librarySyncTimings{
	check:          time.Minute,
	idleSlice:      5 * time.Second,
	startup:        2 * time.Minute,
	recheck:        15 * time.Minute,
	initialBackoff: time.Minute,
	maxBackoff:     time.Hour,
	idleQuiet:      5 * time.Second,
	idleMaxWait:    300 * time.Second,
}

// librarySyncRunner is the part of the Library sync service the scheduler
// drives.
type librarySyncRunner interface {
	Enabled() bool
	ApplySetting(ctx context.Context) (bool, error)
	DeleteInventory(ctx context.Context) (bool, error)
	SyncInventory(ctx context.Context, force bool) (librarysync.InventoryResult, error)
}

// systemLaunchers returns a lookup of the launchers that serve one system,
// the same set a title launch ranks file types with.
func systemLaunchers(cfg *config.Instance, pl platforms.Platform) func(systemID string) []platforms.Launcher {
	return func(systemID string) []platforms.Launcher {
		all := pl.Launchers(cfg)
		out := make([]platforms.Launcher, 0, len(all))
		for i := range all {
			if all[i].SystemID == systemID {
				out = append(out, all[i])
			}
		}
		return out
	}
}

func startLibrarySyncScheduler(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	db *database.Database,
	st *state.State,
	idleSched *idle.Scheduler,
	pauser *syncutil.Pauser,
	notifBroker *broker.Broker,
	wg *sync.WaitGroup,
) {
	manager := backupsvc.NewManager(cfg, pl, db).WithCoordinator(st.BackupCoordinator())
	svc := librarysync.New(&librarysync.Options{
		Config:        cfg,
		DB:            db,
		NewClient:     manager.NewOnlineClient,
		Inbox:         st.Inbox(),
		Pauser:        pauser,
		SendHeartbeat: manager.SendCapabilityHeartbeat,
		Launchers:     systemLaunchers(cfg, pl),
		FetchDeck: func(ctx context.Context, link string) (decks.PlaylistArg, error) {
			return zapscript.FetchDeckLink(ctx, db, link, pl.ID())
		},
		Notifications: st.Notifications,
		DeckCovers:    decks.NewCovers(pl),
		Gate:          st.AcquireLibrarySyncPass,
	})
	requests := make(chan struct{}, 1)
	stateRequests := make(chan struct{}, 1)
	accessRequests := make(chan struct{}, 1)
	hints := make(chan libraryHint, 16)
	var pipe atomic.Bool
	st.SetLibrarySyncSignals(state.LibrarySyncSignals{
		SettingChanged: func() {
			signalLibrarySync(requests)
			signalLibrarySync(stateRequests)
		},
		StateChanged:  func() { signalLibrarySync(stateRequests) },
		DecksChanged:  func() { signalLibrarySync(stateRequests) },
		DecksAccessed: func() { signalLibrarySync(accessRequests) },
		// A deck opens its local copy at once; the loop pulls in the
		// background when the last pull is stale and refreshes the open
		// playlist in place if the deck changed.
		RefreshDeck: func(context.Context, string) { signalLibrarySync(accessRequests) },
		Hint:        func(kinds []string, revision int64) { offerLibraryHint(hints, kinds, revision) },
		PipeState:   pipe.Store,
	})
	indexing, subID := notifBroker.Subscribe(32, models.NotificationMediaIndexing)
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer notifBroker.Unsubscribe(subID)
		librarySyncLoop(ctx, svc, idleSched, requests, indexing, &defaultLibrarySyncTimings)
	}()
	go func() {
		defer wg.Done()
		libraryStateLoop(ctx, svc, stateRequests, accessRequests, hints, pipe.Load, &defaultLibraryStateTimings)
	}()
}

// libraryHint is a change hint from the account: which kinds of library
// data moved and the revision of the write.
type libraryHint struct {
	kinds    []string
	revision int64
}

// offerLibraryHint hands a change hint to the state loop without waiting
// for it. Hints are best effort: one that finds the channel full is covered
// by the timer.
func offerLibraryHint(hints chan<- libraryHint, kinds []string, revision int64) {
	select {
	case hints <- libraryHint{kinds: kinds, revision: revision}:
	default:
	}
}

func signalLibrarySync(requests chan<- struct{}) {
	select {
	case requests <- struct{}{}:
	default:
	}
}

type libraryStateTimings struct {
	check    time.Duration
	startup  time.Duration
	debounce time.Duration
	// interval is the backstop between passes while change hints arrive
	// over the wait pipe; intervalNoPipe applies while they do not.
	interval       time.Duration
	intervalNoPipe time.Duration
	initialBackoff time.Duration
	maxBackoff     time.Duration
}

var defaultLibraryStateTimings = libraryStateTimings{
	check:          time.Minute,
	startup:        2 * time.Minute,
	debounce:       2 * time.Second,
	interval:       15 * time.Minute,
	intervalNoPipe: 5 * time.Minute,
	initialBackoff: time.Minute,
	maxBackoff:     time.Hour,
}

// libraryStateRunner is the part of the Library sync service that keeps
// personal state and decks converged.
type libraryStateRunner interface {
	SyncState(ctx context.Context) (librarysync.StateResult, error)
	SyncDecks(ctx context.Context) (librarysync.DecksResult, error)
	PullDecksIfStale(ctx context.Context) error
	HintNeedsPull(kind string, revision int64) bool
	// RestorePending reports a restored backup still to be settled with the
	// account.
	RestorePending() bool
}

// passError reports the outcome of one pass over both halves. A real failure
// wins, so it is backed off; otherwise a half that deferred keeps the pass
// pending, so an edit waiting on the index is asked for again rather than
// counted as pushed.
func passError(stateErr, decksErr error) error {
	switch {
	case stateErr != nil && !librarysync.IsIdleError(stateErr):
		return stateErr
	case decksErr != nil && !librarysync.IsIdleError(decksErr):
		return decksErr
	case librarysync.IsDeferredError(decksErr) && !librarysync.IsDeferredError(stateErr):
		return decksErr
	case stateErr != nil:
		return stateErr
	default:
		return decksErr
	}
}

// libraryStateLoop pulls and pushes personal state and decks apart from the
// inventory, so an edit is pushed within seconds even while a large first
// inventory is still being resolved. Edits are coalesced over a short
// debounce; otherwise a pass runs after startup and on a timer whose length
// depends on whether change hints arrive over the wait pipe. A client
// looking at decks, or a deck opening, pulls them when the last pull is
// stale. A change hint from the account that names a write not pulled yet
// runs a pass the same way an edit does.
func libraryStateLoop(
	ctx context.Context,
	runner libraryStateRunner,
	requests <-chan struct{},
	accesses <-chan struct{},
	hints <-chan libraryHint,
	pipeConnected func() bool,
	timings *libraryStateTimings,
) {
	startupDelay := timings.startup
	if runner.RestorePending() {
		// The service has just restarted after a restore. Until this pass
		// runs the device shows the backup's library whichever side was
		// chosen, and the user is watching for the result.
		startupDelay = timings.debounce
	}
	startup := time.NewTimer(startupDelay)
	defer startup.Stop()
	ticker := time.NewTicker(timings.check)
	defer ticker.Stop()
	debounce := time.NewTimer(timings.debounce)
	debounce.Stop()
	defer debounce.Stop()

	started := false
	pending := false
	deferred := false
	retry := intervalState{backoff: timings.initialBackoff}
	run := func() {
		now := time.Now()
		_, stateErr := runner.SyncState(ctx)
		_, decksErr := runner.SyncDecks(ctx)
		err := passError(stateErr, decksErr)
		switch {
		case ctx.Err() != nil:
		case librarysync.IsDeferredError(err):
			// The media database is being written, so the pass deferred.
			// Nothing synced, so recording a success would hold the device
			// back for the whole interval once the index finishes, edit or
			// no edit. Nothing failed either, so the failure backoff is left
			// as it was: just ask again at the next check, and let an edit
			// in the meantime try straight away.
			pending = true
			deferred = true
		case err == nil || librarysync.IsIdleError(err):
			pending = false
			deferred = false
			retry.recordSuccess(now, timings.initialBackoff)
		default:
			deferred = false
			retry.recordFailure(now, timings.initialBackoff, timings.maxBackoff)
			log.Warn().Err(err).Dur("retry_in", retry.nextAttempt.Sub(now)).Msg("library state sync failed")
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-startup.C:
			started = true
			run()
		case <-requests:
			pending = true
			debounce.Reset(timings.debounce)
		case hint := <-hints:
			for _, kind := range hint.kinds {
				if runner.HintNeedsPull(kind, hint.revision) {
					pending = true
					debounce.Reset(timings.debounce)
					break
				}
			}
		case <-accesses:
			if err := runner.PullDecksIfStale(ctx); err != nil && !librarysync.IsIdleError(err) {
				log.Debug().Err(err).Msg("decks not pulled for a client")
			}
		case <-debounce.C:
			if deferred || retry.nextAttempt.IsZero() || !time.Now().Before(retry.nextAttempt) {
				run()
			}
		case <-ticker.C:
			now := time.Now()
			interval := timings.intervalNoPipe
			if pipeConnected() {
				interval = timings.interval
			}
			intervalDue := (pending || started) && retry.due(now, interval)
			retryDue := pending && !retry.nextAttempt.IsZero() && !now.Before(retry.nextAttempt)
			if intervalDue || retryDue || deferred {
				run()
			}
		}
	}
}

// librarySyncLoop runs Library sync passes: after the startup delay, when the
// setting changes, after an index finishes, and otherwise every recheck
// interval. Failures back off; being off or unlinked does not. A pass that
// finds the media database busy is asked again at the check interval.
func librarySyncLoop(
	ctx context.Context,
	runner librarySyncRunner,
	idleSched *idle.Scheduler,
	requests <-chan struct{},
	indexing <-chan models.Notification,
	timings *librarySyncTimings,
) {
	startup := time.NewTimer(timings.startup)
	defer startup.Stop()
	ticker := time.NewTicker(timings.check)
	defer ticker.Stop()

	started := false
	requested := false
	indexChanged := false
	deferred := false
	retry := intervalState{backoff: timings.initialBackoff}
	status := newInventoryStatus()
	for {
		select {
		case <-ctx.Done():
			return
		case <-startup.C:
			started = true
		case <-requests:
			requested = true
		case _, ok := <-indexing:
			if !ok {
				indexing = nil
				continue
			}
			indexChanged = true
			continue
		case <-ticker.C:
		}
		// A deferred pass is retried even before the startup delay ends: it
		// was asked for by a setting change, and is still owed.
		if !started && !requested && !deferred {
			continue
		}
		now := time.Now()
		indexDue := indexChanged && retry.nextAttempt.IsZero()
		if !requested && !indexDue && !deferred && !retry.due(now, timings.recheck) {
			continue
		}
		requested = false

		err := runLibrarySyncPass(ctx, runner, idleSched, timings, status)
		indexChanged = false
		// A first sync of a large library runs for far longer than the first
		// backoff, so the interval is measured from when the pass finished. From
		// when it started, a failure's next attempt would already be in the past
		// and the backoff would not hold at all.
		finished := time.Now()
		switch {
		case ctx.Err() != nil:
			return
		case librarysync.IsDeferredError(err):
			// The media database was being indexed, optimized, scraped or
			// written, so nothing was uploaded. Optimizing, scraping and a
			// busy writer send no notification when they finish, so counting
			// this as a success held the upload back for the whole recheck.
			// Nothing failed either, so the backoff is left as it was and
			// the pass is asked again at the next check.
			deferred = true
		case err == nil || librarysync.IsIdleError(err):
			deferred = false
			retry.recordSuccess(finished, timings.initialBackoff)
		default:
			deferred = false
			retry.recordFailure(finished, timings.initialBackoff, timings.maxBackoff)
			log.Warn().Err(err).Dur("retry_in", retry.nextAttempt.Sub(finished)).Msg("library sync pass failed")
		}
	}
}

// waitForQuietDevice waits for the device to stop serving requests before a
// pass reads the whole library, giving up after idleMaxWait.
//
// The wait is taken in slices so that turning Library sync off is acted on
// without waiting out a device that is busy: the loop cannot deliver the
// setting request while a pass is running, and on a device with an app polling
// it the wait runs to its limit. Between slices the setting is read again, and
// a pass that is no longer wanted returns to the loop, which has the request
// buffered and starts the pass that removes the inventory.
func waitForQuietDevice(
	ctx context.Context,
	runner librarySyncRunner,
	idleSched *idle.Scheduler,
	timings *librarySyncTimings,
) error {
	if idleSched == nil {
		return nil
	}
	slice := timings.idleSlice
	if slice <= 0 {
		slice = timings.idleMaxWait
	}
	deadline := time.Now().Add(timings.idleMaxWait)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		err := idleSched.WaitForIdle(ctx, timings.idleQuiet, min(slice, remaining))
		if err == nil {
			return nil
		}
		if !errors.Is(err, idle.ErrMaxWaitElapsed) {
			return err //nolint:wrapcheck // only context cancellation reaches here
		}
		if !runner.Enabled() {
			return nil
		}
	}
}

func runLibrarySyncPass(
	ctx context.Context,
	runner librarySyncRunner,
	idleSched *idle.Scheduler,
	timings *librarySyncTimings,
	status *inventoryStatus,
) error {
	if _, err := runner.ApplySetting(ctx); err != nil {
		return fmt.Errorf("apply library sync setting: %w", err)
	}
	if _, err := runner.DeleteInventory(ctx); err != nil {
		return fmt.Errorf("remove library inventory: %w", err)
	}
	// Applying the setting and removing a dropped inventory are the whole
	// pass while sync is off. Everything below serves an upload, so waiting
	// for the device to fall idle first would be a wait for nothing.
	if !runner.Enabled() {
		status.report("library sync is off")
		return nil
	}
	if err := waitForQuietDevice(ctx, runner, idleSched, timings); err != nil {
		return err
	}
	if !runner.Enabled() {
		status.report("library sync is off")
		return nil
	}
	result, err := runner.SyncInventory(ctx, false)
	if err != nil {
		if librarysync.IsIdleError(err) {
			status.report(idleInventoryReason(err))
		}
		return err //nolint:wrapcheck // the service already names the failing step
	}
	status.report(inventoryOutcomeReason(&result))
	return nil
}

// inventoryStatus says why the library inventory is not being uploaded, once
// each time the reason changes.
//
// Every pass that does not upload used to be silent, including the ones that
// never would: a device whose inventory could not upload looked exactly like
// one that was simply up to date. A line on every pass would be noise on a
// quiet device, so the reason is logged only when it differs from the last.
// An upload clears it, so the steady state after one is reported once.
type inventoryStatus struct {
	emit func(reason string)
	last string
}

func newInventoryStatus() *inventoryStatus {
	return &inventoryStatus{emit: func(reason string) {
		log.Info().Str("reason", reason).Msg("library inventory not uploaded")
	}}
}

func (s *inventoryStatus) report(reason string) {
	if s == nil || reason == s.last {
		return
	}
	s.last = reason
	if reason != "" {
		s.emit(reason)
	}
}

func idleInventoryReason(err error) string {
	switch {
	case errors.Is(err, librarysync.ErrDisabled):
		return "library sync is off"
	case backupsvc.IsRemoteUnlinkedError(err):
		return "this device is not linked to an account"
	default:
		// Not settled, a transaction open, or the database not yet open: all
		// mean the index is busy and the pass will run again once it is not.
		return "the media index is busy"
	}
}

// inventoryOutcomeReason is empty for an upload, which logs its own start and
// finish, and names the reason for every other outcome.
func inventoryOutcomeReason(result *librarysync.InventoryResult) string {
	switch result.Outcome {
	case librarysync.InventoryUploaded:
		return ""
	case librarysync.InventoryTooLarge:
		return "the library is larger than the account accepts"
	case librarysync.InventorySkipped:
		if result.Generation == 0 {
			return "nothing has been indexed yet"
		}
		return "already up to date with the account"
	default:
		return "already up to date with the account"
	}
}

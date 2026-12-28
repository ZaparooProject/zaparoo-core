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

// Package librarysync keeps this device's library converged with the linked
// Zaparoo Online account while the user has Library sync turned on. Every
// local feature it touches works without it: sync only uploads what the
// device already holds and never makes a local list depend on the account.
package librarysync

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/decks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/rs/zerolog/log"
)

const (
	// DeviceStateKeyEnabledSeen records the Library sync setting the last
	// pass acted on, so turning it off is noticed even across a restart or a
	// hand-edited config file.
	DeviceStateKeyEnabledSeen = database.DeviceStateKeyLibrarySyncEnabledSeen
	// DeviceStateKeyInventoryDeletePending records that the account still
	// holds this device's inventory after Library sync was turned off.
	DeviceStateKeyInventoryDeletePending = "library_inventory_delete_pending"
)

var (
	// ErrDisabled reports a pass skipped because Library sync is off.
	ErrDisabled = errors.New("library sync is disabled")
	// ErrNotSettled reports a pass deferred because the media database is
	// being indexed or optimized.
	ErrNotSettled = errors.New("media database is not settled")
	// ErrRestoreUnsettled reports a pass that waited because the other half
	// of a restored library is still to be settled with the account.
	ErrRestoreUnsettled = errors.New("a restored library is still being settled")
	// ErrRestoring reports a pass skipped because a backup restore is
	// replacing the user database, or has and the service is yet to restart.
	ErrRestoring = errors.New("a backup restore is in progress")
)

// IsIdleError reports an error that means there is nothing to do right now
// rather than a failure: sync is off, the device is not linked, or the media
// database is busy or between connections. None of these deserve the failure
// backoff, because waiting for the next pass is the whole remedy.
func IsIdleError(err error) bool {
	return errors.Is(err, ErrDisabled) || errors.Is(err, ErrNotSettled) || errors.Is(err, ErrRestoring) ||
		errors.Is(err, ErrRestoreUnsettled) ||
		errors.Is(err, mediadb.ErrTransactionActive) || errors.Is(err, mediadb.ErrNullSQL) ||
		backup.IsRemoteUnlinkedError(err)
}

// ClientFactory returns a client for the Library sync endpoint.
type ClientFactory func(baseURL string) (*backup.OnlineClient, error)

// Options configures a Service.
type Options struct {
	Now           func() time.Time
	DB            *database.Database
	NewClient     ClientFactory
	Inbox         *inbox.Service
	Pauser        *syncutil.Pauser
	SendHeartbeat func(context.Context) error
	Config        *config.Instance
	Launchers     func(systemID string) []platforms.Launcher
	FetchDeck     DeckFetcher
	Notifications chan<- models.Notification
	DeckCovers    *decks.Covers
	Gate          PassGate
	ResolvePace   time.Duration
}

// PassGate admits one Library sync pass, returning the context it runs under
// and the function that ends it.
type PassGate func(ctx context.Context) (context.Context, func(), error)

// Service runs Library sync passes.
type Service struct {
	cfg           *config.Instance
	db            *database.Database
	newClient     ClientFactory
	inbox         *inbox.Service
	pauser        *syncutil.Pauser
	sendHeartbeat func(context.Context) error
	now           func() time.Time
	launchers     func(systemID string) []platforms.Launcher
	fetchDeck     DeckFetcher
	deckCovers    *decks.Covers
	notifications chan<- models.Notification
	gate          PassGate
	deckSem       chan struct{}
	savedSem      chan struct{}
	// stateCache is what the last clean state pass read, kept under stateMu.
	stateCache   *stateCache
	resolvePace  time.Duration
	lastDeckPull atomic.Int64
	inventoryMu  syncutil.Mutex
	stateMu      syncutil.Mutex
	restoreMu    syncutil.Mutex
}

// New returns a Service.
func New(opts *Options) *Service {
	s := &Service{
		cfg:           opts.Config,
		db:            opts.DB,
		newClient:     opts.NewClient,
		inbox:         opts.Inbox,
		pauser:        opts.Pauser,
		sendHeartbeat: opts.SendHeartbeat,
		now:           opts.Now,
		launchers:     opts.Launchers,
		resolvePace:   opts.ResolvePace,
		fetchDeck:     opts.FetchDeck,
		deckCovers:    opts.DeckCovers,
		notifications: opts.Notifications,
		gate:          opts.Gate,
		deckSem:       make(chan struct{}, 1),
		savedSem:      make(chan struct{}, 1),
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.resolvePace <= 0 {
		s.resolvePace = defaultResolvePace
	}
	return s
}

// enter admits a pass through the restore gate. Every pass that touches the
// user database goes through it, so none reads bookkeeping from one database
// and writes it into the one a restore swapped in.
func (s *Service) enter(ctx context.Context) (context.Context, func(), error) {
	if s.gate == nil {
		return ctx, func() {}, nil
	}
	passCtx, leave, err := s.gate(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrRestoring, err)
	}
	return passCtx, leave, nil
}

// Enabled reports whether the user has Library sync turned on, so a caller
// can skip work that only exists to serve it.
func (s *Service) Enabled() bool {
	return s.cfg.LibrarySyncEnabled()
}

// Kinds of library data a change hint from the account can name.
const (
	HintKindState = "state"
	HintKindDecks = "decks"
	// HintKindSavedDecks names a change to the decks the account saved from
	// other accounts. The list has no cursor, so it is always read again.
	HintKindSavedDecks = "saved_decks"
)

// HintNeedsPull reports whether a change hint names a write this device has
// not pulled yet. A hint at or below the pull cursor for its kind is an echo
// of something already seen; a kind without a cursor, and an unknown kind,
// is always worth a pass.
func (s *Service) HintNeedsPull(kind string, revision int64) bool {
	var key string
	switch kind {
	case HintKindState:
		key = DeviceStateKeyStateSince
	case HintKindDecks:
		key = DeviceStateKeyDecksSince
	case HintKindSavedDecks:
		return true
	default:
		return true
	}
	raw, found, err := s.db.UserDB.GetDeviceState(key)
	if err != nil || !found {
		return true
	}
	since, parseErr := strconv.ParseInt(raw, 10, 64)
	if parseErr != nil {
		return true
	}
	return revision <= 0 || revision > since
}

// IsDeferredError reports a pass that stepped aside because the media
// database was busy: being indexed, optimized or scraped, held by another
// writer, or between connections. Whatever the pass was asked to carry is
// still waiting, so it has to be asked again soon rather than counted as done.
func IsDeferredError(err error) bool {
	return errors.Is(err, ErrNotSettled) || errors.Is(err, ErrRestoreUnsettled) ||
		errors.Is(err, mediadb.ErrTransactionActive) ||
		errors.Is(err, mediadb.ErrNullSQL)
}

func (s *Service) client() (*backup.OnlineClient, error) {
	if s.newClient == nil {
		return nil, errors.New("library sync has no online client")
	}
	return s.newClient(s.cfg.OnlineBaseURL())
}

// ApplySetting acts on a change of the Library sync setting since the last
// time it was applied: turning it off marks the device's inventory for
// deletion, turning it on forces the next pass to check what the account
// holds, and either way the account is told through a heartbeat. It reports
// whether the setting had changed.
func (s *Service) ApplySetting(ctx context.Context) (bool, error) {
	ctx, leave, err := s.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	enabled := s.cfg.LibrarySyncEnabled()
	raw, found, err := s.db.UserDB.GetDeviceState(DeviceStateKeyEnabledSeen)
	if err != nil {
		return false, fmt.Errorf("read library sync setting marker: %w", err)
	}
	seen := found && raw == "1"
	if enabled == seen {
		return false, nil
	}

	if enabled {
		if err := s.db.UserDB.SetDeviceState(DeviceStateKeyInventoryDeletePending, "0"); err != nil {
			return false, fmt.Errorf("clear library inventory delete marker: %w", err)
		}
		if err := s.forgetInventoryConfirmation(ctx); err != nil {
			return false, err
		}
	} else if err := s.db.UserDB.SetDeviceState(DeviceStateKeyInventoryDeletePending, "1"); err != nil {
		return false, fmt.Errorf("mark library inventory for deletion: %w", err)
	}
	value := "0"
	if enabled {
		value = "1"
	}
	if err := s.db.UserDB.SetDeviceState(DeviceStateKeyEnabledSeen, value); err != nil {
		return false, fmt.Errorf("record library sync setting: %w", err)
	}
	log.Info().Bool("enabled", enabled).Msg("library sync setting changed")

	if s.sendHeartbeat != nil {
		if hbErr := s.sendHeartbeat(ctx); hbErr != nil && !backup.IsRemoteUnlinkedError(hbErr) {
			log.Debug().Err(hbErr).Msg("library sync capability heartbeat not sent")
		}
	}
	return true, nil
}

// forgetInventoryConfirmation makes the next inventory pass ask the account
// what it holds instead of trusting the local record, since the account may
// have dropped the inventory while sync was off.
func (s *Service) forgetInventoryConfirmation(ctx context.Context) error {
	state, err := s.db.MediaDB.GetLibraryInventoryState(ctx)
	if err != nil {
		return fmt.Errorf("read library inventory state: %w", err)
	}
	if state.ConfirmedAt.IsZero() {
		return nil
	}
	state.ConfirmedAt = time.Time{}
	if err := s.db.MediaDB.SetLibraryInventoryState(ctx, &state); err != nil {
		return fmt.Errorf("store library inventory state: %w", err)
	}
	return nil
}

// mediaDBSettled reports whether the index is quiet enough to read as the
// device's library.
func mediaDBSettled(mediaDB database.MediaDBI) bool {
	indexing, err := mediaDB.GetIndexingStatus()
	if err != nil || indexing == mediadb.IndexingStatusRunning || indexing == mediadb.IndexingStatusPending {
		return false
	}
	optimizing, err := mediaDB.GetOptimizationStatus()
	if err != nil || optimizing == mediadb.IndexingStatusRunning || optimizing == mediadb.IndexingStatusPending {
		return false
	}
	// A scrape rewrites the tags an identity is built from, and it holds the
	// writer the inventory's own cache writes need, so the two only slow each
	// other down. The scheduler rechecks once the scrape is over.
	scraping, err := mediaDB.GetScrapingStatus()
	if err != nil || scraping == mediadb.IndexingStatusRunning || scraping == mediadb.IndexingStatusPending {
		return false
	}
	return true
}

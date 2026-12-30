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

package librarysync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/httpretry"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/rs/zerolog/log"
)

const (
	inventoryPageSize      = 500
	inventorySchemaVersion = 1
	// defaultResolvePace spaces resolve requests to the budget the account
	// allows one device on the resolve route, 600 an hour. A first sync of a
	// large library is the only thing that ever approaches it: at a page of
	// 500 files per request, this paces about 250,000 files an hour, and
	// later passes answer from the ordinal cache without asking at all.
	// Going faster does not help. The budget is a sliding hour, so a burst
	// only borrows from the same hour, and the edge in front of the account
	// sheds a sustained burst with a plain 403 that no retry recovers.
	defaultResolvePace = 6 * time.Second
	// rejectedRetryAfter is how long a rejected fingerprint is trusted
	// before it is offered to the account again.
	rejectedRetryAfter = 7 * 24 * time.Hour
	// inventoryConfirmInterval is how often an unchanged index is checked
	// against what the account holds.
	inventoryConfirmInterval = time.Hour
	// tooLargeRetryAfter is how long the account's refusal of an inventory
	// as too large stands before the same one is offered again, so a raised
	// limit reaches a device whose library never changes.
	tooLargeRetryAfter = 24 * time.Hour
)

// seenFlushSize is how many met fingerprints the walk holds before it
// records them. Each write rewrites the cache pages the fingerprints land
// on, which is most of the table for a few thousand of them, so fewer,
// larger writes cost far less on an SD card; this bounds what is held to
// about 4 MB. A variable so tests can cross it with a small library.
var seenFlushSize = 50_000

// syncedMediaTypes are the media types whose files go into the inventory.
var syncedMediaTypes = map[slugs.MediaType]bool{
	slugs.MediaTypeGame: true,
}

// Inventory pass outcomes.
const (
	InventorySkipped   = "skipped"
	InventoryConfirmed = "confirmed"
	InventoryUploaded  = "uploaded"
	InventoryTooLarge  = "too_large"
)

var errUnknownOrdinal = errors.New("inventory names an ordinal the account never issued")

// InventoryResult summarizes one inventory pass. Skipped counts present files
// the walk could not describe at all, so a library whose inventory is smaller
// than its file count has an answer in the log rather than only a discrepancy.
// Unanswered counts identities the account returned nothing usable for, which
// makes the inventory an incomplete description of the library.
type InventoryResult struct {
	Outcome    string
	Generation int64
	ItemCount  int
	Resolved   int
	Rejected   int
	Skipped    int
	Unanswered int
}

// SyncInventory brings the account's copy of this device's inventory up to
// date with the current index. An index generation already committed is only
// checked against the account once an hour; force checks it now. One the
// account refused as too large is offered again once a day, forced or not.
func (s *Service) SyncInventory(ctx context.Context, force bool) (InventoryResult, error) {
	ctx, leave, err := s.enter(ctx)
	if err != nil {
		return InventoryResult{}, err
	}
	defer leave()
	s.inventoryMu.Lock()
	defer s.inventoryMu.Unlock()

	if !s.cfg.LibrarySyncEnabled() {
		return InventoryResult{}, ErrDisabled
	}
	client, err := s.client()
	if err != nil {
		return InventoryResult{}, err
	}
	mediaDB := s.db.MediaDB
	if !mediaDBSettled(mediaDB) {
		return InventoryResult{}, ErrNotSettled
	}
	generation, err := mediaDB.IndexGeneration()
	if err != nil {
		return InventoryResult{}, fmt.Errorf("read index generation: %w", err)
	}
	if generation == 0 {
		// Nothing has been indexed, so there is no library to describe yet.
		return InventoryResult{Outcome: InventorySkipped}, nil
	}

	state, err := mediaDB.GetLibraryInventoryState(ctx)
	if err != nil {
		return InventoryResult{}, fmt.Errorf("read library inventory state: %w", err)
	}
	if state.Endpoint != client.BaseURL() {
		// Ordinals belong to the server that issued them.
		if clearErr := mediaDB.ClearLibraryOrdinalCache(ctx); clearErr != nil {
			return InventoryResult{}, fmt.Errorf("clear library ordinal cache: %w", clearErr)
		}
		state = database.LibraryInventoryState{Endpoint: client.BaseURL()}
	}
	if state.Credential != client.CredentialTag() {
		// Linked again since the last commit: the account side starts with
		// no inventory for this device, so the record proves nothing.
		state.Credential = client.CredentialTag()
		state.ConfirmedAt = time.Time{}
		state.TooLarge = false
	}

	result := InventoryResult{Generation: generation, ItemCount: state.ItemCount}
	if state.Generation == generation {
		if state.TooLarge && !state.ConfirmedAt.IsZero() && s.now().Sub(state.ConfirmedAt) < tooLargeRetryAfter {
			result.Outcome = InventoryTooLarge
			return result, nil
		}
		if state.SHA256 != "" {
			if !force && !state.ConfirmedAt.IsZero() && s.now().Sub(state.ConfirmedAt) < inventoryConfirmInterval {
				result.Outcome = InventorySkipped
				return result, nil
			}
			held, holds, getErr := accountInventory(ctx, client)
			if getErr != nil {
				return InventoryResult{}, getErr
			}
			if holds && held.ContentSHA256 == state.SHA256 {
				state.ConfirmedAt = s.now()
				if setErr := mediaDB.SetLibraryInventoryState(ctx, &state); setErr != nil {
					return InventoryResult{}, fmt.Errorf("store library inventory state: %w", setErr)
				}
				result.Outcome = InventoryConfirmed
				return result, nil
			}
		}
	}

	result, err = s.buildAndCommit(ctx, client, &state, generation)
	if errors.Is(err, errUnknownOrdinal) {
		log.Warn().Msg("library inventory held an ordinal the account does not know; resolving the library again")
		if clearErr := mediaDB.ClearLibraryOrdinalCache(ctx); clearErr != nil {
			return InventoryResult{}, fmt.Errorf("clear library ordinal cache: %w", clearErr)
		}
		result, err = s.buildAndCommit(ctx, client, &state, generation)
	}
	return result, err
}

func (s *Service) buildAndCommit(
	ctx context.Context,
	client *backup.OnlineClient,
	state *database.LibraryInventoryState,
	generation int64,
) (InventoryResult, error) {
	mediaDB := s.db.MediaDB
	// Building the inventory resolves every title against the account, which
	// took 22 minutes for a 200,000-file library and was silent throughout.
	started := s.now()
	log.Info().Int64("generation", generation).Msg("building library inventory")
	bitmap, result, err := s.buildInventory(ctx, client, generation)
	if err != nil {
		return InventoryResult{}, err
	}
	result.Generation = generation
	// The index must not have moved under the walk, or the bitmap describes
	// no generation at all.
	after, err := mediaDB.IndexGeneration()
	if err != nil {
		return InventoryResult{}, fmt.Errorf("read index generation: %w", err)
	}
	if after != generation || !mediaDBSettled(mediaDB) {
		return InventoryResult{}, ErrNotSettled
	}

	bitmap.RunOptimize()
	body, err := bitmap.MarshalBinary()
	if err != nil {
		return InventoryResult{}, fmt.Errorf("encode library inventory: %w", err)
	}
	// Core does not second-guess how large an inventory the account accepts:
	// its limits are policy that can be raised without updating every device,
	// and a copy of them here would hold the installed base at the old number.
	// An inventory over them comes back rejected and is recorded as too large.
	// Ordinals are 1..MaxInt32 by contract, so the cardinality is an int.
	result.ItemCount = int(min(bitmap.GetCardinality(), math.MaxInt32))
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])

	// The walk can take minutes on a first sync; never upload for a user who
	// turned sync off meanwhile.
	if !s.cfg.LibrarySyncEnabled() {
		return InventoryResult{}, ErrDisabled
	}
	if err = putInventory(ctx, client, digest, body, generation, result.ItemCount); err != nil {
		if apiErr, ok := backup.AsAPIError(err); ok {
			switch {
			case apiErr.Code == codeUnknownOrdinal:
				return InventoryResult{}, errUnknownOrdinal
			case apiErr.Code == codeInventoryTooLarge, apiErr.Code == codePayloadTooLarge,
				apiErr.Status == http.StatusRequestEntityTooLarge:
				return s.recordTooLarge(ctx, state, &result)
			}
		}
		return InventoryResult{}, err
	}

	now := s.now()
	committedGeneration := generation
	if result.Unanswered > 0 {
		// The account left some identities unanswered, so this inventory does
		// not describe the whole library. Record no generation: the account
		// keeps what was built, and the next pass builds it again and asks for
		// the rest instead of trusting this one for the hour.
		committedGeneration = 0
		log.Warn().Int("unanswered", result.Unanswered).Int("items", result.ItemCount).
			Msg("library inventory is missing titles the account did not answer; it will be built again")
	}
	*state = database.LibraryInventoryState{
		Endpoint:    state.Endpoint,
		Credential:  state.Credential,
		SHA256:      digest,
		Generation:  committedGeneration,
		ItemCount:   result.ItemCount,
		CommittedAt: now,
		ConfirmedAt: now,
	}
	if err := mediaDB.SetLibraryInventoryState(ctx, state); err != nil {
		return InventoryResult{}, fmt.Errorf("store library inventory state: %w", err)
	}
	if removed, pruneErr := mediaDB.PruneLibraryOrdinals(ctx, generation); pruneErr != nil {
		log.Debug().Err(pruneErr).Msg("failed to prune library ordinal cache")
	} else if removed > 0 {
		log.Debug().Int64("removed", removed).Msg("pruned library ordinal cache")
	}
	result.Outcome = InventoryUploaded
	log.Info().Int("items", result.ItemCount).Int("bytes", len(body)).Int64("generation", generation).
		Int("resolved", result.Resolved).Int("rejected", result.Rejected).Int("skipped", result.Skipped).
		Int("unanswered", result.Unanswered).Dur("took", s.now().Sub(started)).
		Msg("library inventory committed")
	return result, nil
}

// inventoryWalk is the state of one buildInventory pass.
type inventoryWalk struct {
	lastResolve time.Time
	client      *backup.OnlineClient
	bitmap      *roaring.Bitmap
	// queued holds identities the cache has no usable answer for, in the
	// order the walk met them, until there are enough to fill a resolve
	// request. Every request waits out the account's pace, so a request per
	// page would make an update that found a few new games in many folders
	// take as long as resolving the whole library.
	queued    []*database.MediaIdentity
	queuedSet map[string]struct{}
	// seen holds cached fingerprints the walk met whose SeenGeneration is
	// not yet recorded. The cache is keyed by a hash, so a page's
	// fingerprints land all over the table and recording them a page at a
	// time rewrites most of it for every page.
	seen       []string
	result     InventoryResult
	generation int64
}

// buildInventory walks every present file of a synced media type, resolving
// fingerprints the cache has no usable answer for, and returns the bitmap of
// their ordinals.
func (s *Service) buildInventory(
	ctx context.Context,
	client *backup.OnlineClient,
	generation int64,
) (*roaring.Bitmap, InventoryResult, error) {
	mediaDB := s.db.MediaDB
	walk := &inventoryWalk{
		client:     client,
		bitmap:     roaring.New(),
		queuedSet:  make(map[string]struct{}),
		generation: generation,
	}
	after := int64(0)
	for {
		// A first sync of a large library runs for a long time at the pace the
		// account allows, so the walk stops asking the moment the user turns
		// sync off rather than carrying on until the upload.
		if !s.cfg.LibrarySyncEnabled() {
			return nil, walk.result, ErrDisabled
		}
		if err := s.pauser.Wait(ctx); err != nil {
			return nil, walk.result, fmt.Errorf("library inventory walk: %w", err)
		}
		// An index or scrape that starts during the walk makes its result
		// unusable, and the walk's cache writes would queue behind the same
		// writer for as long as it carried on.
		if !mediaDBSettled(mediaDB) {
			return nil, walk.result, ErrNotSettled
		}
		page, err := mediaDB.LibraryMediaPage(ctx, after, inventoryPageSize)
		if err != nil {
			return nil, walk.result, fmt.Errorf("read library media page: %w", err)
		}
		if len(page) == 0 {
			break
		}
		identities, skipped, err := pageIdentities(ctx, mediaDB, page)
		after = page[len(page)-1].MediaDBID
		if err != nil {
			return nil, walk.result, err
		}
		walk.result.Skipped += skipped
		// An identity already waiting for a request is asked about once.
		for fingerprint := range identities {
			if _, queued := walk.queuedSet[fingerprint]; queued {
				delete(identities, fingerprint)
			}
		}
		if len(identities) == 0 {
			continue
		}
		pending, err := s.addCachedOrdinals(ctx, walk, identities)
		if err != nil {
			return nil, walk.result, err
		}
		for _, identity := range pending {
			walk.queued = append(walk.queued, identity)
			walk.queuedSet[identity.ObservationFingerprint] = struct{}{}
		}
		for len(walk.queued) >= inventoryPageSize {
			if err := s.resolveQueued(ctx, walk, inventoryPageSize); err != nil {
				return nil, walk.result, err
			}
		}
	}
	if err := s.resolveQueued(ctx, walk, len(walk.queued)); err != nil {
		return nil, walk.result, err
	}
	if err := s.flushSeen(ctx, walk); err != nil {
		return nil, walk.result, err
	}
	return walk.bitmap, walk.result, nil
}

// resolveQueued resolves the first n queued identities in one request, caches
// the answers and adds the ordinals to the bitmap.
func (s *Service) resolveQueued(ctx context.Context, walk *inventoryWalk, n int) error {
	if n == 0 {
		return nil
	}
	pending := walk.queued[:n:n]
	answers, err := s.resolvePending(ctx, walk.client, pending, walk.generation, &walk.lastResolve)
	if err != nil {
		return err
	}
	// An identity the account did not answer is not cached, so the next
	// walk asks again. The generation must not be recorded as committed
	// meanwhile, or that walk never happens.
	if unanswered := len(pending) - len(answers); unanswered > 0 {
		walk.result.Unanswered += unanswered
	}
	if err := s.db.MediaDB.PutLibraryOrdinals(ctx, answers); err != nil {
		return fmt.Errorf("store library ordinals: %w", err)
	}
	for i := range answers {
		if answers[i].Ordinal > 0 {
			walk.bitmap.Add(answers[i].Ordinal)
			walk.result.Resolved++
		} else {
			walk.result.Rejected++
		}
	}
	// An unanswered identity met again later in the walk is asked about
	// again, as it was when every page resolved on its own.
	for _, identity := range pending {
		delete(walk.queuedSet, identity.ObservationFingerprint)
	}
	rest := copy(walk.queued, walk.queued[n:])
	clear(walk.queued[rest:])
	walk.queued = walk.queued[:rest]
	return nil
}

// flushSeen records the SeenGeneration of the cached fingerprints the walk
// has met so far.
func (s *Service) flushSeen(ctx context.Context, walk *inventoryWalk) error {
	if len(walk.seen) == 0 {
		return nil
	}
	if err := s.db.MediaDB.MarkLibraryOrdinalsSeen(ctx, walk.seen, walk.generation); err != nil {
		return fmt.Errorf("mark library ordinals seen: %w", err)
	}
	clear(walk.seen)
	walk.seen = walk.seen[:0]
	return nil
}

// resolvePending resolves one page's worth of identities at the account's
// pace.
//
// The edge in front of the account filters request bodies, and some ordinary
// titles trip it: it answers the whole request with a 403 page of its own
// instead of passing it to the account, which no retry recovers. A walk that
// treated that as a failure would stop at the first such title and never
// upload an inventory at all, so the batch is split until the titles it
// objects to are alone, and those are cached as rejections. They are offered
// again a week later, in case the filter changed its mind, and everything
// around them syncs now.
func (s *Service) resolvePending(
	ctx context.Context,
	client *backup.OnlineClient,
	pending []*database.MediaIdentity,
	generation int64,
	lastResolve *time.Time,
) ([]database.LibraryOrdinal, error) {
	if waitErr := s.waitResolvePace(ctx, *lastResolve); waitErr != nil {
		return nil, waitErr
	}
	if !s.cfg.LibrarySyncEnabled() {
		return nil, ErrDisabled
	}
	*lastResolve = s.now()
	answers, err := resolveIdentities(ctx, client, pending, s.now(), generation)
	if err == nil {
		return answers, nil
	}
	if !isEdgeRefusal(err) {
		return nil, err
	}
	if len(pending) == 1 {
		log.Warn().Str("system", pending[0].CanonicalSystemID).Str("title", pending[0].DisplayName).
			Msg("the account's edge refused a title; leaving it out of the inventory for now")
		return []database.LibraryOrdinal{{
			Fingerprint:    pending[0].ObservationFingerprint,
			Code:           codeEdgeRefused,
			ResolvedAt:     s.now(),
			SeenGeneration: generation,
		}}, nil
	}
	mid := len(pending) / 2
	first, err := s.resolvePending(ctx, client, pending[:mid], generation, lastResolve)
	if err != nil {
		return nil, err
	}
	second, err := s.resolvePending(ctx, client, pending[mid:], generation, lastResolve)
	if err != nil {
		return nil, err
	}
	return append(first, second...), nil
}

// isEdgeRefusal reports a request the account never answered because the edge
// in front of it refused the body. An answer from the account itself carries
// an error code; this does not.
func isEdgeRefusal(err error) bool {
	apiErr, ok := backup.AsAPIError(err)
	return ok && apiErr.Status == http.StatusForbidden && apiErr.Code == ""
}

// pageIdentities builds the identity observation of each file in a page
// whose system holds a synced media type, keyed by fingerprint. It also
// reports how many files of a synced media type it could not describe.
func pageIdentities(
	ctx context.Context, mediaDB database.MediaDBI, page []database.LibraryMediaRow,
) (identities map[string]*database.MediaIdentity, skipped int, err error) {
	kept := make([]database.LibraryMediaRow, 0, len(page))
	mediaTypes := make(map[string]slugs.MediaType)
	for i := range page {
		mediaType, ok := mediaTypes[page[i].SystemID]
		if !ok {
			system, systemErr := systemdefs.GetSystem(page[i].SystemID)
			if systemErr != nil {
				// An indexed system this Core does not know cannot be
				// classified, so it is not a game as far as sync goes.
				continue
			}
			mediaType = system.GetMediaType()
			mediaTypes[page[i].SystemID] = mediaType
		}
		if !syncedMediaTypes[mediaType] {
			continue
		}
		kept = append(kept, page[i])
	}
	identities = make(map[string]*database.MediaIdentity, len(kept))
	if len(kept) == 0 {
		return identities, 0, nil
	}
	keptIDs := make([]int64, len(kept))
	for i := range kept {
		keptIDs[i] = kept[i].MediaDBID
	}
	tags, err := mediaDB.LibraryMediaIdentityTags(ctx, keptIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("read library media tags: %w", err)
	}
	for i := range kept {
		row := &kept[i]
		identity, buildErr := database.BuildMediaIdentity(
			mediaTypes[row.SystemID], row.SystemID, row.Name, row.Slug, tags[row.MediaDBID],
		)
		if buildErr != nil {
			// A title whose name slugifies to nothing cannot name a game.
			skipped++
			continue
		}
		if _, seen := identities[identity.ObservationFingerprint]; !seen {
			identities[identity.ObservationFingerprint] = &identity
		}
	}
	return identities, skipped, nil
}

// addCachedOrdinals adds every usable cached answer to the bitmap, queues the
// cached fingerprints to be recorded as met by this generation, and returns
// the identities still to resolve.
func (s *Service) addCachedOrdinals(
	ctx context.Context,
	walk *inventoryWalk,
	identities map[string]*database.MediaIdentity,
) ([]*database.MediaIdentity, error) {
	mediaDB := s.db.MediaDB
	fingerprints := make([]string, 0, len(identities))
	for fingerprint := range identities {
		fingerprints = append(fingerprints, fingerprint)
	}
	cached, err := mediaDB.GetLibraryOrdinals(ctx, fingerprints)
	if err != nil {
		return nil, fmt.Errorf("read library ordinal cache: %w", err)
	}
	now := s.now()
	pending := make([]*database.MediaIdentity, 0, len(identities)-len(cached))
	for fingerprint, identity := range identities {
		entry, ok := cached[fingerprint]
		switch {
		case !ok:
			pending = append(pending, identity)
		case entry.Ordinal > 0:
			walk.bitmap.Add(entry.Ordinal)
			if entry.SeenGeneration != walk.generation {
				walk.seen = append(walk.seen, fingerprint)
			}
		case now.Sub(entry.ResolvedAt) >= rejectedRetryAfter:
			pending = append(pending, identity)
		case entry.SeenGeneration != walk.generation:
			walk.seen = append(walk.seen, fingerprint)
		}
	}
	if len(walk.seen) >= seenFlushSize {
		if err := s.flushSeen(ctx, walk); err != nil {
			return nil, err
		}
	}
	return pending, nil
}

func (s *Service) waitResolvePace(ctx context.Context, last time.Time) error {
	if last.IsZero() {
		return nil
	}
	wait := s.resolvePace - s.now().Sub(last)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("library inventory walk: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// resolveIdentities asks the account for the ordinal of each identity and
// returns the answers to cache. An item the response does not answer, or
// answers with an ordinal out of range, is left out so a later walk asks
// again.
func resolveIdentities(
	ctx context.Context,
	client *backup.OnlineClient,
	identities []*database.MediaIdentity,
	now time.Time,
	generation int64,
) ([]database.LibraryOrdinal, error) {
	request := resolveRequest{Items: make([]resolveItem, len(identities))}
	for i := range identities {
		request.Items[i] = resolveItem{MediaIdentity: identities[i]}
	}
	var response resolveResponse
	err := client.RetryRateLimited(ctx, func() error {
		response = resolveResponse{}
		return client.DoJSON(httpretry.Idempotent(ctx), http.MethodPost, pathResolve, &request, &response)
	})
	if err != nil {
		return nil, fmt.Errorf("resolve library media: %w", err)
	}
	return resolveAnswers(identities, &response, now, generation), nil
}

// resolveAnswers turns a resolve response into cache entries, keeping the
// first well-formed answer for each requested item.
func resolveAnswers(
	identities []*database.MediaIdentity,
	response *resolveResponse,
	now time.Time,
	generation int64,
) []database.LibraryOrdinal {
	answers := make([]database.LibraryOrdinal, 0, len(response.Items))
	answered := make(map[int]bool, len(response.Items))
	for _, item := range response.Items {
		if item.Index < 0 || item.Index >= len(identities) || answered[item.Index] {
			continue
		}
		answer := database.LibraryOrdinal{
			Fingerprint:    identities[item.Index].ObservationFingerprint,
			ResolvedAt:     now,
			SeenGeneration: generation,
		}
		switch item.Status {
		case resolveStatusResolved:
			if item.Ordinal == nil || *item.Ordinal < 1 || *item.Ordinal > math.MaxInt32 {
				continue
			}
			answer.Ordinal = uint32(*item.Ordinal)
		case resolveStatusRejected:
			answer.Code = item.Code
		default:
			continue
		}
		answered[item.Index] = true
		answers = append(answers, answer)
	}
	return answers
}

// accountInventory returns what the account holds for this device, and
// whether it holds anything.
func accountInventory(ctx context.Context, client *backup.OnlineClient) (inventoryResponse, bool, error) {
	var held inventoryResponse
	err := client.RetryRateLimited(ctx, func() error {
		held = inventoryResponse{}
		return client.DoJSON(ctx, http.MethodGet, pathInventory, nil, &held)
	})
	if apiErr, ok := backup.AsAPIError(err); ok && apiErr.Status == http.StatusNotFound {
		return inventoryResponse{}, false, nil
	}
	if err != nil {
		return inventoryResponse{}, false, fmt.Errorf("read library inventory: %w", err)
	}
	return held, true, nil
}

// putInventory commits the bitmap. An upload the account reports as
// superseded carries an older generation than the one it holds, which only
// happens when this device's generation counter restarted, so the held
// inventory is dropped and the upload repeated once.
func putInventory(
	ctx context.Context,
	client *backup.OnlineClient,
	digest string,
	body []byte,
	generation int64,
	itemCount int,
) error {
	headers := http.Header{}
	headers.Set(headerGeneration, strconv.FormatInt(generation, 10))
	headers.Set(headerSchemaVersion, strconv.Itoa(inventorySchemaVersion))
	headers.Set(headerItemCount, strconv.Itoa(itemCount))
	path := pathInventory + "/" + digest

	put := func() (*inventoryResponse, error) {
		var committed inventoryResponse
		err := client.RetryRateLimited(ctx, func() error {
			committed = inventoryResponse{}
			return client.DoBytes(ctx, http.MethodPut, path, body, headers, &committed)
		})
		if err != nil {
			return nil, fmt.Errorf("commit library inventory: %w", err)
		}
		return &committed, nil
	}

	committed, err := put()
	if err != nil {
		return err
	}
	if !committed.Superseded {
		return nil
	}
	log.Warn().Int64("generation", generation).Int64("held_generation", committed.IndexGeneration).
		Msg("library inventory superseded by an older index counter; replacing it")
	if dropErr := dropInventory(ctx, client); dropErr != nil {
		return dropErr
	}
	again, err := put()
	if err != nil {
		return err
	}
	if again.Superseded {
		return errors.New("library inventory still superseded after replacing it")
	}
	return nil
}

func (s *Service) recordTooLarge(
	ctx context.Context, state *database.LibraryInventoryState, result *InventoryResult,
) (InventoryResult, error) {
	// The daily retry of the same index has nothing new to tell the user.
	alreadyTold := state.TooLarge && state.Generation == result.Generation
	*state = database.LibraryInventoryState{
		Endpoint:    state.Endpoint,
		Credential:  state.Credential,
		Generation:  result.Generation,
		ItemCount:   result.ItemCount,
		ConfirmedAt: s.now(),
		TooLarge:    true,
	}
	if err := s.db.MediaDB.SetLibraryInventoryState(ctx, state); err != nil {
		return InventoryResult{}, fmt.Errorf("store library inventory state: %w", err)
	}
	log.Warn().Int("items", result.ItemCount).Msg("library inventory is larger than the account accepts")
	if s.inbox != nil && !alreadyTold {
		if err := s.inbox.Add(
			"Library too large to sync",
			inbox.WithBody(fmt.Sprintf(
				"This device holds %d games, more than Zaparoo Online can list for one device. "+
					"Favorites and decks still sync.", result.ItemCount,
			)),
			inbox.WithSeverity(inbox.SeverityWarning),
			inbox.WithCategory(inbox.CategoryLibraryInventoryTooLarge),
		); err != nil {
			log.Warn().Err(err).Msg("failed to add library inventory inbox message")
		}
	}
	result.Outcome = InventoryTooLarge
	return *result, nil
}

// DeleteInventory drops this device's inventory from the account if Library
// sync was turned off since it was last committed. A device that is no
// longer linked has nothing left to drop.
func (s *Service) DeleteInventory(ctx context.Context) (bool, error) {
	ctx, leave, err := s.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	s.inventoryMu.Lock()
	defer s.inventoryMu.Unlock()

	raw, found, err := s.db.UserDB.GetDeviceState(DeviceStateKeyInventoryDeletePending)
	if err != nil {
		return false, fmt.Errorf("read library inventory delete marker: %w", err)
	}
	if !found || raw != "1" || s.cfg.LibrarySyncEnabled() {
		return false, nil
	}
	client, err := s.client()
	if err == nil {
		err = dropInventory(ctx, client)
	}
	if err != nil && !backup.IsRemoteUnlinkedError(err) {
		return false, err
	}
	if setErr := s.db.UserDB.SetDeviceState(DeviceStateKeyInventoryDeletePending, "0"); setErr != nil {
		return false, fmt.Errorf("clear library inventory delete marker: %w", setErr)
	}
	state, err := s.db.MediaDB.GetLibraryInventoryState(ctx)
	if err != nil {
		return true, fmt.Errorf("read library inventory state: %w", err)
	}
	// The ordinal cache stays: it is still valid for the same server.
	state = database.LibraryInventoryState{Endpoint: state.Endpoint, Credential: state.Credential}
	if err := s.db.MediaDB.SetLibraryInventoryState(ctx, &state); err != nil {
		return true, fmt.Errorf("store library inventory state: %w", err)
	}
	log.Info().Msg("library inventory removed from the account")
	return true, nil
}

func dropInventory(ctx context.Context, client *backup.OnlineClient) error {
	err := client.RetryRateLimited(ctx, func() error {
		return client.DoJSON(ctx, http.MethodDelete, pathInventory, nil, nil)
	})
	if err != nil {
		return fmt.Errorf("delete library inventory: %w", err)
	}
	return nil
}

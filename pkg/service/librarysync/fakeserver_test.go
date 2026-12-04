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

package librarysync_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// fakeOnline implements the device side of the Library sync contract in
// memory, closely enough to exercise every path Core takes.
type fakeOnline struct {
	decks        map[string]*fakeDeck
	cards        map[string]fakeCard
	takenDeckIDs map[string]bool
	t            *testing.T
	stateRows    map[string]*fakeStateRow
	ordinals     map[string]uint32
	rejected     map[string]string
	issued       map[uint32]bool
	calls        map[string]int
	edgeRefuse   map[string]bool
	// badGateway answers the next n requests to a route with the 502 a CDN
	// sends when it cannot reach the service.
	badGateway   map[string]int
	omitAnswer   map[string]bool
	held         *fakeInventory
	server       *httptest.Server
	token        string
	putError     string
	resolveCode  string
	rejectState  string
	resolved     [][]database.MediaIdentity
	deckPushHook func(*fakeOnline)
	// resolveHook runs as each resolve request arrives.
	resolveHook func()
	// imageUploads maps a staged upload to its deck and bytes.
	imageUploads map[string]fakeImageUpload
	// stageCode and stageStatus make staging fail; expireUploads makes the
	// next pushes that commit an upload find it expired.
	stageCode     string
	statePushes   [][]fakeStatePushItem
	deckPushes    [][]fakeDeckPushRecord
	savedDecks    []fakeSavedDeck
	mu            syncutil.Mutex
	resolveStatus int
	savedStatus   int
	deckPullFail  int
	limitFirst    int
	stateRevision int64
	stateFloor    int64
	deckRevision  int64
	deckFloor     int64
	stageStatus   int
	expireUploads int
	stagedCount   int
	nextID        uint32
}

//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeResolveItem struct {
	MediaIdentity database.MediaIdentity `json:"media_identity"`
}

type fakeResolveRequest struct {
	Items []fakeResolveItem `json:"items"`
}

// fakeStateRow is one personal state row as the fake account holds it.
//
//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeStateRow struct {
	MediaType     string   `json:"media_type"`
	SystemID      string   `json:"system_id"`
	CoreSlug      string   `json:"core_slug"`
	Title         string   `json:"title"`
	Intent        string   `json:"intent"`
	Reaction      string   `json:"reaction"`
	VariantTags   []string `json:"variant_tags"`
	PreferredTags []string `json:"preferred_tags"`
	Revision      int64    `json:"revision"`
	Favorite      bool     `json:"favorite"`
	Deleted       bool     `json:"deleted"`
}

func (row *fakeStateRow) isDefault() bool {
	return !row.Favorite && row.Intent == "none" && row.Reaction == "none"
}

//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeStatePushItem struct {
	Favorite      *bool     `json:"favorite"`
	PreferredTags *[]string `json:"preferred_tags"`
	MediaType     string    `json:"media_type"`
	SystemID      string    `json:"system_id"`
	CoreSlug      string    `json:"core_slug"`
	Title         string    `json:"title"`
	Intent        string    `json:"intent"`
	Reaction      string    `json:"reaction"`
	Tags          []string  `json:"tags"`
	BaseRevision  int64     `json:"base_revision"`
}

// fakeDeck is one deck as the fake account holds it.
//
//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeDeck struct {
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	ImageURL    *string         `json:"image_url,omitempty"`
	DeckID      string          `json:"deck_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Visibility  string          `json:"visibility"`
	Items       []fakeDeckItem  `json:"items,omitempty"`
	Revision    int64           `json:"revision"`
	ItemCount   int             `json:"item_count"`
	IsLocked    bool            `json:"is_locked"`
	Deleted     bool            `json:"deleted"`
}

// fakeSavedDeck is one deck the fake account saved from another account.
//
//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeSavedDeck struct {
	Name    *string `json:"name,omitempty"`
	OwnedBy *string `json:"owned_by,omitempty"`
	DeckID  string  `json:"deck_id"`
	Link    string  `json:"link"`
	SavedAt string  `json:"saved_at"`
}

// saveDecks replaces the account's saved deck list.
func (f *fakeOnline) saveDecks(items ...fakeSavedDeck) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedDecks = items
}

func (f *fakeOnline) failDeckPull(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deckPullFail = status
}

func (f *fakeOnline) failSavedDecks(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedStatus = status
}

//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeDeckItem struct {
	Metadata  json.RawMessage           `json:"metadata,omitempty"`
	Kind      string                    `json:"kind"`
	CardID    string                    `json:"card_id,omitempty"`
	Name      string                    `json:"name,omitempty"`
	ZapScript string                    `json:"zapscript,omitempty"`
	Scripts   []database.DeckCardScript `json:"scripts,omitempty"`
	Position  int                       `json:"position"`
}

type fakeCard struct {
	metadata json.RawMessage
	name     string
	scripts  []database.DeckCardScript
}

//nolint:tagliatelle // Wire shape follows the Zaparoo Online API contract.
type fakeDeckPushRecord struct {
	Name          *string         `json:"name"`
	Description   *string         `json:"description"`
	Items         *[]fakeDeckItem `json:"items"`
	DeckID        string          `json:"deck_id"`
	ImageUploadID string          `json:"image_upload_id"`
	BaseRevision  int64           `json:"base_revision"`
	Deleted       bool            `json:"deleted"`
	RemoveImage   bool            `json:"remove_image"`
}

type fakeInventory struct {
	sha        string
	ordinals   []uint32
	generation int64
}

func newFakeOnline(t *testing.T) *fakeOnline {
	t.Helper()
	f := &fakeOnline{
		t:            t,
		ordinals:     make(map[string]uint32),
		rejected:     make(map[string]string),
		issued:       make(map[uint32]bool),
		calls:        make(map[string]int),
		edgeRefuse:   make(map[string]bool),
		badGateway:   make(map[string]int),
		omitAnswer:   make(map[string]bool),
		stateRows:    make(map[string]*fakeStateRow),
		decks:        make(map[string]*fakeDeck),
		cards:        make(map[string]fakeCard),
		takenDeckIDs: make(map[string]bool),
		imageUploads: make(map[string]fakeImageUpload),
		nextID:       100,
		token:        "library-token",
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeOnline) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[key]
}

func (f *fakeOnline) setPutError(code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putError = code
}

// setResolveStatus makes the fake account answer resolve with an API error of
// its own, as opposed to the edge refusing the request.
func (f *fakeOnline) setResolveStatus(status int, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveStatus, f.resolveCode = status, code
}

// setOmitAnswer makes the fake account return no answer at all for a title,
// the way a partial response would arrive.
func (f *fakeOnline) setOmitAnswer(title string, omit bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if omit {
		f.omitAnswer[title] = true
		return
	}
	delete(f.omitAnswer, title)
}

// setEdgeRefused makes the fake edge refuse any request carrying this title,
// the way the filter in front of the account answers a body it dislikes: a 403
// HTML page rather than an answer from the account.
func (f *fakeOnline) setEdgeRefused(title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edgeRefuse[title] = true
}

func (f *fakeOnline) setRejected(fingerprint, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if code == "" {
		delete(f.rejected, fingerprint)
		return
	}
	f.rejected[fingerprint] = code
}

func (f *fakeOnline) failWithBadGateway(route string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.badGateway[route] = n
}

func (f *fakeOnline) setLimitFirst(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limitFirst = n
}

func (f *fakeOnline) resolvedBatches() [][]database.MediaIdentity {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]database.MediaIdentity(nil), f.resolved...)
}

func (f *fakeOnline) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = make(map[string]int)
	f.resolved = nil
}

func (f *fakeOnline) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	if strings.HasPrefix(r.URL.Path, "/v1/device/library/inventory/") {
		key = r.Method + " /v1/device/library/inventory/{sha256}"
	}
	if strings.HasPrefix(r.URL.Path, "/v1/device/decks/") && strings.HasSuffix(r.URL.Path, "/image-uploads") {
		key = r.Method + " /v1/device/decks/{id}/image-uploads"
	}
	f.calls[key]++
	if f.badGateway[key] > 0 {
		f.badGateway[key]--
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch key {
	case "POST /v1/device/library/resolve":
		f.handleResolve(w, r)
	case "GET /v1/device/library/inventory":
		if f.held == nil {
			writeFakeError(w, http.StatusNotFound, "not_found")
			return
		}
		writeFakeJSON(w, f.inventoryBody(false))
	case "DELETE /v1/device/library/inventory":
		f.held = nil
		w.WriteHeader(http.StatusNoContent)
	case "PUT /v1/device/library/inventory/{sha256}":
		f.handlePut(w, r)
	case "POST /v1/device/library/state":
		f.handleStatePush(w, r)
	case "GET /v1/device/library/state":
		f.handleStatePull(w, r)
	case "POST /v1/device/decks":
		f.handleDeckPush(w, r)
	case "POST /v1/device/decks/{id}/image-uploads":
		f.handleStageDeckImage(w, r)
	case "GET /v1/device/decks":
		f.handleDeckPull(w, r)
	case "GET /v1/device/saved-decks":
		if f.savedStatus != 0 {
			writeFakeError(w, f.savedStatus, "internal_error")
			return
		}
		items := f.savedDecks
		if items == nil {
			items = []fakeSavedDeck{}
		}
		writeFakeJSON(w, map[string]any{"items": items})
	default:
		f.t.Errorf("unexpected request %s", key)
		w.WriteHeader(http.StatusTeapot)
	}
}

func (f *fakeOnline) handleResolve(w http.ResponseWriter, r *http.Request) {
	if f.resolveHook != nil {
		f.resolveHook()
	}
	if f.resolveStatus != 0 {
		writeFakeError(w, f.resolveStatus, f.resolveCode)
		return
	}
	if f.limitFirst > 0 {
		f.limitFirst--
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("Too Many Requests"))
		return
	}
	var request fakeResolveRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Items) == 0 ||
		len(request.Items) > 500 {
		writeFakeError(w, http.StatusBadRequest, "validation_error")
		return
	}
	for i := range request.Items {
		if !f.edgeRefuse[request.Items[i].MediaIdentity.DisplayName] {
			continue
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<!DOCTYPE html>\n<html><head><title>403 Forbidden</title></head></html>"))
		return
	}
	batch := make([]database.MediaIdentity, 0, len(request.Items))
	items := make([]map[string]any, 0, len(request.Items))
	for i := range request.Items {
		identity := request.Items[i].MediaIdentity
		batch = append(batch, identity)
		if f.omitAnswer[identity.DisplayName] {
			continue
		}
		fingerprint, err := database.ComputeMediaIdentityFingerprint(&identity)
		if err != nil || fingerprint != identity.ObservationFingerprint {
			items = append(items, map[string]any{"index": i, "status": "rejected", "code": "invalid_fingerprint"})
			continue
		}
		if code, ok := f.rejected[fingerprint]; ok {
			items = append(items, map[string]any{"index": i, "status": "rejected", "code": code})
			continue
		}
		ordinal, ok := f.ordinals[fingerprint]
		if !ok {
			f.nextID++
			ordinal = f.nextID
			f.ordinals[fingerprint] = ordinal
			f.issued[ordinal] = true
		}
		items = append(items, map[string]any{"index": i, "status": "resolved", "ordinal": ordinal})
	}
	f.resolved = append(f.resolved, batch)
	writeFakeJSON(w, map[string]any{"items": items, "resolved": 0, "rejected": 0})
}

func (f *fakeOnline) handlePut(w http.ResponseWriter, r *http.Request) {
	if f.putError != "" {
		writeFakeError(w, http.StatusBadRequest, f.putError)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeFakeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	if !strings.HasSuffix(r.URL.Path, "/"+digest) {
		writeFakeError(w, http.StatusBadRequest, "integrity_mismatch")
		return
	}
	generation, genErr := strconv.ParseInt(r.Header.Get("X-Zaparoo-Library-Generation"), 10, 64)
	count, countErr := strconv.ParseUint(r.Header.Get("X-Zaparoo-Library-Item-Count"), 10, 32)
	if genErr != nil || countErr != nil || r.Header.Get("X-Zaparoo-Library-Schema-Version") != "1" ||
		r.Header.Get("Content-Type") != "application/octet-stream" {
		writeFakeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	bitmap := roaring.New()
	if unmarshalErr := bitmap.UnmarshalBinary(body); unmarshalErr != nil {
		writeFakeError(w, http.StatusBadRequest, "invalid_bitmap")
		return
	}
	if bitmap.GetCardinality() != count {
		writeFakeError(w, http.StatusBadRequest, "item_count_mismatch")
		return
	}
	for _, ordinal := range bitmap.ToArray() {
		if !f.issued[ordinal] {
			writeFakeError(w, http.StatusBadRequest, "unknown_ordinal")
			return
		}
	}
	if f.held != nil && generation < f.held.generation {
		writeFakeJSON(w, f.inventoryBody(true))
		return
	}
	f.held = &fakeInventory{sha: digest, ordinals: bitmap.ToArray(), generation: generation}
	writeFakeJSON(w, f.inventoryBody(false))
}

func (f *fakeOnline) inventoryBody(superseded bool) map[string]any {
	return map[string]any{
		"content_sha256":   f.held.sha,
		"index_generation": f.held.generation,
		"schema_version":   1,
		"item_count":       len(f.held.ordinals),
		"size_bytes":       0,
		"system_counts":    map[string]int{},
		"committed_at":     "2026-09-14T00:00:00Z",
		"deduplicated":     false,
		"unchanged":        false,
		"superseded":       superseded,
	}
}

func writeFakeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeFakeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": code}})
}

func fakeStateKey(mediaType, systemID, slug string, tagList []string) (key string, variants []string) {
	variants = make([]string, 0, 1)
	for _, tv := range tagList {
		tagType, value, _ := strings.Cut(tv, ":")
		if tags.IsGameVariantTag(tagType, value) {
			variants = append(variants, tv)
		}
	}
	sort.Strings(variants)
	return mediaType + "|" + systemID + "|" + slug + "|" + strings.Join(variants, "+"), variants
}

// putStateRow writes a row as if another device or Zaparoo Online had.
func (f *fakeOnline) putStateRow(row *fakeStateRow) *fakeStateRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, variants := fakeStateKey(row.MediaType, row.SystemID, row.CoreSlug, row.VariantTags)
	f.stateRevision++
	stored := *row
	stored.VariantTags = variants
	stored.Revision = f.stateRevision
	if stored.PreferredTags == nil {
		stored.PreferredTags = []string{}
	}
	if stored.Intent == "" {
		stored.Intent = "none"
	}
	if stored.Reaction == "" {
		stored.Reaction = "none"
	}
	f.stateRows[key] = &stored
	copied := stored
	return &copied
}

func (f *fakeOnline) stateRow(mediaType, systemID, slug string, variants ...string) *fakeStateRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, _ := fakeStateKey(mediaType, systemID, slug, variants)
	row, ok := f.stateRows[key]
	if !ok {
		return nil
	}
	copied := *row
	return &copied
}

// eraseState erases every state row the way an account-wide erase does.
func (f *fakeOnline) eraseState() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stateRevision++
	f.stateFloor = f.stateRevision
	f.stateRows = make(map[string]*fakeStateRow)
}

func (f *fakeOnline) pushedState() [][]fakeStatePushItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]fakeStatePushItem(nil), f.statePushes...)
}

func (f *fakeOnline) setRejectState(code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejectState = code
}

func (f *fakeOnline) handleStatePush(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Items []fakeStatePushItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Items) == 0 {
		writeFakeError(w, http.StatusBadRequest, "validation_error")
		return
	}
	f.statePushes = append(f.statePushes, request.Items)
	results := make([]map[string]any, 0, len(request.Items))
	for i := range request.Items {
		item := &request.Items[i]
		if item.Tags == nil {
			writeFakeError(w, http.StatusBadRequest, "validation_error")
			return
		}
		if f.rejectState != "" {
			results = append(results, map[string]any{
				"index": i, "status": "rejected", "code": f.rejectState, "state": nil,
			})
			continue
		}
		key, variants := fakeStateKey(item.MediaType, item.SystemID, item.CoreSlug, item.Tags)
		row := f.stateRows[key]
		switch {
		case row == nil && item.BaseRevision > 0:
			results = append(results, map[string]any{"index": i, "status": "conflict", "state": nil})
			continue
		case row != nil && row.Revision != item.BaseRevision:
			results = append(results, map[string]any{"index": i, "status": "conflict", "state": row})
			continue
		}
		next := fakeStateRow{
			MediaType: item.MediaType, SystemID: item.SystemID, CoreSlug: item.CoreSlug,
			VariantTags: variants, Intent: "none", Reaction: "none", PreferredTags: []string{},
		}
		if row != nil && !row.Deleted {
			next = *row
		}
		if item.Title != "" {
			next.Title = item.Title
		}
		if item.Favorite != nil {
			next.Favorite = *item.Favorite
		}
		if item.Intent != "" {
			next.Intent = item.Intent
		}
		if item.Reaction != "" {
			next.Reaction = item.Reaction
		}
		if item.PreferredTags != nil {
			next.PreferredTags = *item.PreferredTags
		}
		if next.Favorite && next.Reaction == "disliked" {
			results = append(results, map[string]any{
				"index": i, "status": "rejected", "code": "invalid_state", "state": nil,
			})
			continue
		}
		if row == nil && next.isDefault() {
			results = append(results, map[string]any{"index": i, "status": "applied", "state": nil})
			continue
		}
		f.stateRevision++
		next.Revision = f.stateRevision
		next.Deleted = next.isDefault()
		stored := next
		f.stateRows[key] = &stored
		results = append(results, map[string]any{"index": i, "status": "applied", "state": &stored})
	}
	writeFakeJSON(w, map[string]any{"items": results, "applied": 0, "conflicts": 0, "rejected": 0})
}

func (f *fakeOnline) handleStatePull(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		writeFakeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	reset := false
	if since > 0 && since < f.stateFloor {
		reset = true
		since = 0
	}
	rows := make([]*fakeStateRow, 0)
	for _, row := range f.stateRows {
		if row.Revision > since {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Revision < rows[j].Revision })
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	next := since
	if len(rows) > 0 {
		next = rows[len(rows)-1].Revision
	}
	writeFakeJSON(w, map[string]any{"items": rows, "next_since": next, "has_more": hasMore, "reset": reset})
}

// putDeck writes a deck as Zaparoo Online would, filling card items from the
// account's cards.
func (f *fakeOnline) putDeck(deck *fakeDeck) *fakeDeck {
	f.mu.Lock()
	defer f.mu.Unlock()
	stored := *deck
	stored.DeckID = strings.ToUpper(deck.DeckID)
	stored.Items = f.enrichDeckItems(deck.Items)
	stored.ItemCount = len(stored.Items)
	f.deckRevision++
	stored.Revision = f.deckRevision
	f.decks[stored.DeckID] = &stored
	copied := stored
	return &copied
}

func (f *fakeOnline) deck(deckID string) *fakeDeck {
	f.mu.Lock()
	defer f.mu.Unlock()
	deck, ok := f.decks[strings.ToUpper(deckID)]
	if !ok {
		return nil
	}
	copied := *deck
	return &copied
}

func (f *fakeOnline) addCard(cardID, name string, metadata json.RawMessage, scripts ...database.DeckCardScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cards[cardID] = fakeCard{name: name, scripts: scripts, metadata: metadata}
}

func (f *fakeOnline) takeDeckID(deckID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.takenDeckIDs[strings.ToUpper(deckID)] = true
}

func (f *fakeOnline) enrichDeckItems(items []fakeDeckItem) []fakeDeckItem {
	out := make([]fakeDeckItem, 0, len(items))
	for i, item := range items {
		item.Position = i + 1
		if item.Kind == "card" {
			if card, ok := f.cards[item.CardID]; ok {
				item.Name = card.name
				item.Scripts = card.scripts
				item.Metadata = card.metadata
			}
		}
		out = append(out, item)
	}
	return out
}

// unknownCards returns the positions of the card items naming a card the
// account does not hold, as the account lists them on a rejection.
func (f *fakeOnline) unknownCards(items []fakeDeckItem) []map[string]any {
	var out []map[string]any
	for i, item := range items {
		if item.Kind == "card" {
			if _, ok := f.cards[item.CardID]; !ok {
				out = append(out, map[string]any{"index": i, "code": "unknown_card"})
			}
		}
	}
	return out
}

// mintedFakeDeckID mirrors the account's rule for a create: twelve
// characters of Crockford base32.
func mintedFakeDeckID(deckID string) bool {
	if len(deckID) != 12 {
		return false
	}
	for _, r := range strings.ToUpper(deckID) {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZ", r) {
			return false
		}
	}
	return true
}

type fakeImageUpload struct {
	deckID string
	data   []byte
}

// handleStageDeckImage stages an image for a deck the account holds, as
// POST /v1/device/decks/{deck_id}/image-uploads does.
func (f *fakeOnline) handleStageDeckImage(w http.ResponseWriter, r *http.Request) {
	deckID := strings.ToUpper(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/device/decks/"), "/image-uploads"))
	if f.stageStatus != 0 {
		writeFakeError(w, f.stageStatus, f.stageCode)
		return
	}
	deck := f.decks[deckID]
	if deck == nil || deck.Deleted {
		writeFakeError(w, http.StatusNotFound, "not_found")
		return
	}
	if deck.IsLocked {
		writeFakeError(w, http.StatusForbidden, "deck_locked")
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil || len(data) == 0 {
		writeFakeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	f.stagedCount++
	uploadID := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.stagedCount)
	f.imageUploads[uploadID] = fakeImageUpload{deckID: deckID, data: data}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"image_upload_id": uploadID, "preview_url": "https://img.example/preview/" + uploadID,
		"expires_at": "2026-09-15T12:00:00Z",
	})
}

// applyImageChange applies a record's image change, or returns the code it
// is rejected with.
func (f *fakeOnline) applyImageChange(record *fakeDeckPushRecord, deck *fakeDeck) string {
	switch {
	case record.ImageUploadID != "":
		if f.expireUploads > 0 {
			f.expireUploads--
			delete(f.imageUploads, record.ImageUploadID)
			return "image_upload_expired"
		}
		upload, ok := f.imageUploads[record.ImageUploadID]
		if !ok || upload.deckID != deck.DeckID {
			return "image_upload_not_found"
		}
		delete(f.imageUploads, record.ImageUploadID)
		imageURL := "https://img.example/decks/" + record.ImageUploadID + ".png"
		deck.ImageURL = &imageURL
	case record.RemoveImage:
		deck.ImageURL = nil
	}
	return ""
}

// imageChanges lists the image change of every pushed record, in order:
// the upload ID, "remove", or "" for none.
func (f *fakeOnline) imageChanges() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, push := range f.deckPushes {
		for _, record := range push {
			switch {
			case record.ImageUploadID != "":
				out = append(out, record.ImageUploadID)
			case record.RemoveImage:
				out = append(out, "remove")
			default:
				out = append(out, "")
			}
		}
	}
	return out
}

func (f *fakeOnline) handleDeckPush(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Items []fakeDeckPushRecord `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Items) == 0 ||
		len(request.Items) > 200 {
		writeFakeError(w, http.StatusBadRequest, "validation_error")
		return
	}
	// The account reads a create's deck ID as one a device minted and
	// refuses the whole request over a single bad record, before it applies
	// any of them.
	for i := range request.Items {
		if request.Items[i].BaseRevision == 0 && !mintedFakeDeckID(request.Items[i].DeckID) {
			writeFakeError(w, http.StatusBadRequest, "validation_error")
			return
		}
	}
	if hook := f.deckPushHook; hook != nil {
		f.deckPushHook = nil
		hook(f)
	}
	f.deckPushes = append(f.deckPushes, request.Items)
	results := make([]map[string]any, 0, len(request.Items))
	result := func(i int, status, code string, deck *fakeDeck) {
		entry := map[string]any{"index": i, "status": status, "deck": deck}
		if code != "" {
			entry["code"] = code
		}
		results = append(results, entry)
	}
	refuseItems := func(i int, refused []map[string]any) {
		result(i, "rejected", "unknown_card", nil)
		results[len(results)-1]["item_index"] = refused[0]["index"]
		results[len(results)-1]["item_errors"] = refused
	}
	for i := range request.Items {
		record := &request.Items[i]
		deckID := strings.ToUpper(record.DeckID)
		if f.takenDeckIDs[deckID] {
			result(i, "rejected", "deck_id_taken", nil)
			continue
		}
		deck := f.decks[deckID]
		if record.ImageUploadID != "" && record.RemoveImage {
			writeFakeError(w, http.StatusBadRequest, "validation_error")
			return
		}
		if record.BaseRevision == 0 && (record.ImageUploadID != "" || record.RemoveImage) {
			result(i, "rejected", "image_needs_existing_deck", nil)
			continue
		}
		if record.BaseRevision == 0 {
			if deck != nil {
				if deck.Deleted {
					result(i, "conflict", "", deck)
				} else {
					result(i, "applied", "", deck)
				}
				continue
			}
			if record.Name == nil || *record.Name == "" {
				writeFakeError(w, http.StatusBadRequest, "validation_error")
				return
			}
			var items []fakeDeckItem
			if record.Items != nil {
				items = *record.Items
			}
			if refused := f.unknownCards(items); len(refused) > 0 {
				refuseItems(i, refused)
				continue
			}
			description := ""
			if record.Description != nil {
				description = *record.Description
			}
			f.deckRevision++
			created := &fakeDeck{
				DeckID: deckID, Name: *record.Name, Description: description, Visibility: "private",
				Items: f.enrichDeckItems(items), Revision: f.deckRevision,
				Metadata: json.RawMessage(`{"zaps":0}`),
			}
			created.ItemCount = len(created.Items)
			f.decks[deckID] = created
			result(i, "applied", "", created)
			continue
		}
		switch {
		case deck == nil:
			result(i, "conflict", "", nil)
			continue
		case deck.Revision != record.BaseRevision:
			result(i, "conflict", "", deck)
			continue
		case deck.IsLocked:
			result(i, "rejected", "deck_locked", deck)
			continue
		}
		if record.Deleted {
			f.deckRevision++
			deck.Deleted = true
			deck.Items = nil
			deck.Revision = f.deckRevision
			result(i, "applied", "", deck)
			continue
		}
		if record.Items != nil {
			if refused := f.unknownCards(*record.Items); len(refused) > 0 {
				refuseItems(i, refused)
				continue
			}
		}
		before := *deck
		if deck.Deleted {
			// The account drops a deck's image when the deck is deleted.
			deck.ImageURL = nil
		}
		if code := f.applyImageChange(record, deck); code != "" {
			*deck = before
			result(i, "rejected", code, nil)
			continue
		}
		// An update against a tombstone's revision brings the deck back.
		deck.Deleted = false
		if record.Name != nil {
			deck.Name = *record.Name
		}
		if record.Description != nil {
			deck.Description = *record.Description
		}
		if record.Items != nil {
			deck.Items = f.enrichDeckItems(*record.Items)
			deck.ItemCount = len(deck.Items)
		}
		f.deckRevision++
		deck.Revision = f.deckRevision
		result(i, "applied", "", deck)
	}
	writeFakeJSON(w, map[string]any{"items": results, "applied": 0, "conflicts": 0, "rejected": 0})
}

func (f *fakeOnline) handleDeckPull(w http.ResponseWriter, r *http.Request) {
	if f.deckPullFail != 0 {
		writeFakeError(w, f.deckPullFail, "internal_error")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		writeFakeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	reset := false
	if since > 0 && since < f.deckFloor {
		reset = true
		since = 0
	}
	decks := make([]*fakeDeck, 0)
	for _, deck := range f.decks {
		if deck.Revision > since && (since > 0 || !deck.Deleted) {
			decks = append(decks, deck)
		}
	}
	sort.Slice(decks, func(i, j int) bool { return decks[i].Revision < decks[j].Revision })
	hasMore := len(decks) > limit
	if hasMore {
		decks = decks[:limit]
	}
	next := since
	if len(decks) > 0 {
		next = decks[len(decks)-1].Revision
	}
	writeFakeJSON(w, map[string]any{"items": decks, "next_since": next, "has_more": hasMore, "reset": reset})
}

// onDeckPush runs fn once, inside the next deck push, to act out a race with
// whatever the device does between building the push and reading its answer.
func (f *fakeOnline) onDeckPush(fn func(*fakeOnline)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deckPushHook = fn
}

// moveDeckOn gives a deck a new revision the way another device's edit
// would. It takes no lock: it is called from inside a request.
func (f *fakeOnline) moveDeckOn(deckID, name string) {
	deck, ok := f.decks[deckID]
	if !ok {
		return
	}
	f.deckRevision++
	deck.Revision = f.deckRevision
	deck.Name = name
}

// lockDeck locks a deck without moving its revision, the way the account
// does when its owner locks it.
func (f *fakeOnline) lockDeck(deckID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if deck, ok := f.decks[strings.ToUpper(deckID)]; ok {
		deck.IsLocked = true
	}
}

// forgetDeck drops a deck from the account entirely, without a tombstone.
func (f *fakeOnline) forgetDeck(deckID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.decks, strings.ToUpper(deckID))
}

// eraseDecks is the account-wide erase: every deck is gone and a pull from
// an older cursor is told to reset.
func (f *fakeOnline) eraseDecks() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deckRevision++
	f.deckFloor = f.deckRevision
	f.decks = make(map[string]*fakeDeck)
}

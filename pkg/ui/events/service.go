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

// Package events manages global, transient UI requests. It owns presentation
// lifecycle and response arbitration; callers retain ownership of domain work.
package events

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/bits"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/google/uuid"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

const (
	MaxTitleBytes   = 512
	MaxMessageBytes = 16 * 1024
	MaxChoices      = 1000
	MaxLabelBytes   = 512
	// MaxParams caps the translation parameters of one event.
	MaxParams = 16
)

var (
	ErrClosed         = errors.New("UI event service is closed")
	ErrNoActiveEvent  = errors.New("no active UI event")
	ErrEventNotActive = errors.New("UI event is not active")
	ErrInvalidKind    = errors.New("invalid UI event kind")
	ErrInvalidAction  = errors.New("invalid UI response action")
	ErrNotDismissible = errors.New("UI event is not dismissible")
	ErrChoiceRequired = errors.New("choice ID is required")
	ErrChoiceNotFound = errors.New("UI choice was not found")
	ErrInvalidRequest = errors.New("invalid UI event request")
	ErrInvalidOutcome = errors.New("invalid UI event outcome")
	ErrEventExpired   = errors.New("UI event has expired")
)

// Renderer presents UI events on the host platform. Renderer failure never
// cancels an event because remote clients remain valid fallback renderers.
type Renderer interface {
	PresentUI(context.Context, *models.UIEvent) (closeFn func() error, err error)
}

// KindRenderer is optionally implemented by a Renderer that shows only some
// kinds of event, so callers can tell whether a kind will reach the screen.
// A Renderer without it is taken to show every kind.
type KindRenderer interface {
	RendersUIKind(models.UIEventKind) bool
}

// GlyphRenderer is optionally implemented by a Renderer whose font may lack
// characters, such as a Linux text console. Glyphs returns which characters
// it can draw, or nil when that is unknown. Events it would draw in a
// language it cannot show stay in English.
type GlyphRenderer interface {
	Glyphs() i18n.CanDraw
}

// RendererGlyphs returns r's Glyphs method, or nil when r does not have one.
func RendererGlyphs(r Renderer) func() i18n.CanDraw {
	if glyphs, ok := r.(GlyphRenderer); ok {
		return glyphs.Glyphs
	}
	return nil
}

// RendersKind reports whether r exists and shows events of kind. A nil
// renderer shows nothing; one that does not say which kinds it shows is
// assumed to show them all.
func RendersKind(r Renderer, kind models.UIEventKind) bool {
	if r == nil {
		return false
	}
	if kr, ok := r.(KindRenderer); ok {
		return kr.RendersUIKind(kind)
	}
	return true
}

// OverMediaRenderer is optionally implemented by a Renderer that cannot show
// an event while media is running without disturbing it, such as one whose
// display replaces the running program. A Renderer without it is taken to
// show events over running media without harm.
type OverMediaRenderer interface {
	RendersOverMedia() bool
}

// RendersOverMedia reports whether r can show an event while media is
// running without disturbing it. A nil renderer shows nothing.
func RendersOverMedia(r Renderer) bool {
	if r == nil {
		return false
	}
	if om, ok := r.(OverMediaRenderer); ok {
		return om.RendersOverMedia()
	}
	return true
}

// HandoffRenderer is optionally implemented by a Renderer that at times
// leaves events to API clients drawing on the same screen, such as a
// frontend that runs in place of the host's own UI. HandOffUI is asked in
// place of PresentUI. handled reports that the event is left to clients and
// must not be presented. When the clients first need the screen, as when
// running media has to give way to them, HandOffUI does that and returns the
// least time the event must stay open from now so a client can start and
// draw it; otherwise minOpen is zero.
type HandoffRenderer interface {
	HandOffUI(ctx context.Context, event *models.UIEvent) (handled bool, minOpen time.Duration)
}

// UpdatingRenderer optionally applies producer updates to an existing host UI.
type UpdatingRenderer interface {
	UpdateUI(context.Context, *models.UIEvent) error
}

// TimedRenderer reports minimum time a producer should keep a newly presented
// event open before completing it. This accommodates host UI startup latency.
type TimedRenderer interface {
	MinimumUIDisplay(models.UIEventKind) time.Duration
}

// Publisher broadcasts an authoritative UI state snapshot.
type Publisher func(models.UIStateResponse)

// UpdatePublisher broadcasts the active event after a progress update. It is
// not a state transition: the revision stays as it was.
type UpdatePublisher func(*models.UIEvent)

// Choice combines public display text with a private caller-owned value. Value
// is returned only to producer and is never serialized into public event.
type Choice struct {
	Value any
	// Media names the local game the choice stands for, nil when it is not
	// a game. It is public and copied into the event.
	Media *models.UIChoiceMedia
	Label string
	// Key is the translation key for Label. Set it only on choices Core
	// writes itself, never on text a ZapScript author supplied.
	Key string
	// Current marks the choice standing for what is open now. Only host
	// widgets show it; it is not part of the public event.
	Current bool
}

// Request describes one transient UI interaction. A positive Timeout creates
// authoritative expiry; zero or negative values leave event open until resolved.
type Request struct {
	// Params fills the {name} placeholders of every key in the request.
	Params  map[string]string
	Kind    models.UIEventKind
	Title   string
	Message string
	// TitleKey and MessageKey are translation keys for Title and Message.
	// Set them only for text Core writes itself, never for text a ZapScript
	// author supplied.
	TitleKey   string
	MessageKey string
	// HostNotice is what a host renderer that cannot show this kind, but can
	// show notices, puts on screen instead. A notice carries no choices, so
	// the event does not count as shown and stays open for API clients.
	HostNotice string
	// HostNoticeKey is the translation key for HostNotice.
	HostNoticeKey string
	Choices       []Choice
	// SelectedChoice is picker choice index. Zero selects first choice; use -1
	// explicitly when no choice should be preselected.
	SelectedChoice int
	Timeout        time.Duration
	Dismissible    bool
	// SkipHostRenderer keeps the request available to API clients without
	// presenting it through the platform renderer.
	SkipHostRenderer bool
}

// Update changes presentation of active event while preserving its ID. Nil
// fields remain unchanged. A non-positive Timeout removes authoritative expiry.
type Update struct {
	// Title and Message replace the event's text and clear its translation
	// key, so a stale key never outlives its text.
	Title       *string
	Message     *string
	Timeout     *time.Duration
	Dismissible *bool
}

// MaxProgressStageBytes caps a progress stage name.
const MaxProgressStageBytes = 32

// ProgressUpdate reports how far the work behind the active event has got.
// A non-empty Message replaces the event's text, with MessageKey and Params
// as its translation, so a renderer that only draws text still shows the
// progress.
type ProgressUpdate struct {
	Params     map[string]string
	Message    string
	MessageKey string
	Progress   models.UIProgress
}

// Result is delivered once when an external response, timeout, cancellation,
// or supersession resolves request. Value contains private selected choice value.
type Result struct {
	Value      any
	Resolution models.UIResolution
}

// Handle lets producer update or complete request it opened.
type Handle struct {
	service *Service
	Results <-chan Result
	// Shown receives, once, the time the event was first put on screen: by a
	// client reporting it through Service.Shown or by the host renderer
	// presenting it. It is never closed.
	Shown <-chan time.Time
	ID    string
	// HandOffHold is the least time the event was kept open for a client to
	// start and draw it when HandedOff is set; zero when no wait was asked.
	HandOffHold    time.Duration
	MinimumDisplay time.Duration
	// HandedOff reports that the host renderer left the event to API clients.
	HandedOff bool
}

// Complete resolves event from producer side. Completing stale/superseded
// handle is harmless so deferred loader cleanup remains safe.
func (h *Handle) Complete(outcome models.UIOutcome) error {
	if h == nil || h.service == nil {
		return nil
	}
	err := h.service.complete(h.ID, outcome)
	if outcome != models.UIOutcomeConfirmed &&
		(errors.Is(err, ErrNoActiveEvent) || errors.Is(err, ErrEventNotActive)) {
		return nil
	}
	return err
}

// Update changes active event. Updating stale handle is reported to caller.
func (h *Handle) Update(update Update) error {
	if h == nil || h.service == nil {
		return ErrEventNotActive
	}
	return h.service.Update(h.ID, update)
}

// Progress reports progress on the event. A stale handle is reported to the
// caller, which can ignore it: the event was replaced or answered.
func (h *Handle) Progress(update *ProgressUpdate) error {
	if h == nil || h.service == nil {
		return ErrEventNotActive
	}
	return h.service.Progress(h.ID, update)
}

type activeEvent struct {
	stopContext   func() bool
	closeRenderer func() error
	timer         clockwork.Timer
	choices       map[string]Choice
	result        chan Result
	shown         chan time.Time
	event         models.UIEvent
	// timeout is the request's own timeout, or the last one Update set, which
	// the event gets in full from the moment it is shown.
	timeout          time.Duration
	timerGeneration  uint64
	skipHostRenderer bool
	wasShown         bool
}

// Service owns current global UI event and arbitrates all terminal outcomes.
type Service struct {
	clock    clockwork.Clock
	renderer Renderer
	publish  Publisher
	// publishUpdate carries progress updates, nil when nothing listens.
	publishUpdate UpdatePublisher
	// hostLocalizer returns the language the host renderer draws in, or nil
	// for English.
	hostLocalizer func() *i18n.Localizer
	active        *activeEvent
	revision      uint64
	closed        bool
	mu            syncutil.Mutex
}

// New creates UI event service. Nil clock uses real time. Renderer and
// publisher may be nil for headless use and tests.
func New(clock clockwork.Clock, renderer Renderer, publish Publisher) *Service {
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	return &Service{
		clock:    clock,
		renderer: renderer,
		publish:  publish,
	}
}

// SetHostLocalizer sets how the host renderer's language is found. It is
// asked again for every event presented, so a language change applies to the
// next event. Call it before the first Open.
func (s *Service) SetHostLocalizer(fn func() *i18n.Localizer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostLocalizer = fn
}

// SetUpdatePublisher sets where progress updates are broadcast. Call it
// before the first Open.
func (s *Service) SetUpdatePublisher(fn UpdatePublisher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishUpdate = fn
}

// Open replaces current request, if any, and returns producer handle.
func (s *Service) Open(ctx context.Context, request *Request) (*Handle, error) {
	if err := validateRequest(request); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	now := s.clock.Now()
	entry := newActiveEvent(request, now)
	eventID := entry.event.ID
	timerGeneration := entry.timerGeneration

	var replaced *activeEvent
	var replacedResolution *models.UIResolution

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if s.active != nil {
		replaced = s.active
		stopActiveTimers(replaced)
		resolution := models.UIResolution{
			ID:      replaced.event.ID,
			Outcome: models.UIOutcomeSuperseded,
		}
		replacedResolution = &resolution
	}
	s.active = entry
	s.revision++
	state := s.stateLocked(resolutionSlice(replacedResolution))
	s.mu.Unlock()

	if replaced != nil {
		closeRenderer(replaced)
		s.deliverResult(replaced, Result{Resolution: *replacedResolution})
	}
	s.publishState(state)

	s.attachCancellation(ctx, eventID)
	s.attachTimer(eventID, timerGeneration, request.Timeout)

	minimumDisplay := time.Duration(0)
	handedOff := false
	hold := time.Duration(0)
	if !entry.skipHostRenderer {
		event := cloneEvent(&entry.event)
		handedOff, hold = s.handOff(ctx, eventID, &event)
		if !handedOff {
			s.present(ctx, eventID, &event, hostNotice{text: request.HostNotice, key: request.HostNoticeKey})
		}
		if timedRenderer, ok := s.renderer.(TimedRenderer); ok {
			minimumDisplay = timedRenderer.MinimumUIDisplay(entry.event.Kind)
		}
	}
	return &Handle{
		service:        s,
		Results:        entry.result,
		Shown:          entry.shown,
		ID:             eventID,
		HandOffHold:    hold,
		MinimumDisplay: minimumDisplay,
		HandedOff:      handedOff,
	}, nil
}

// State returns immutable current snapshot. Resolved is always empty for query.
func (s *Service) State() models.UIStateResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked(nil)
}

// Respond atomically resolves current event from API or host renderer input.
func (s *Service) Respond(id string, action models.UIResponseAction, choiceID string) error {
	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.eventExpired(entry) {
		state, resolution := s.expireLocked(entry)
		s.mu.Unlock()
		closeRenderer(entry)
		s.publishState(state)
		s.deliverResult(entry, Result{Resolution: resolution})
		return ErrEventExpired
	}

	resolution, value, err := validateResponse(entry, action, choiceID)
	if err != nil {
		s.mu.Unlock()
		return err
	}

	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	state := s.stateLocked([]models.UIResolution{resolution})
	s.mu.Unlock()

	closeRenderer(entry)
	s.publishState(state)
	s.deliverResult(entry, Result{Resolution: resolution, Value: value})
	return nil
}

// Update changes one active event and publishes newer revision.
func (s *Service) Update(id string, update Update) error {
	if err := validateUpdate(update); err != nil {
		return err
	}

	var timeout time.Duration
	var resetTimer bool

	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.eventExpired(entry) {
		state, resolution := s.expireLocked(entry)
		s.mu.Unlock()
		closeRenderer(entry)
		s.publishState(state)
		s.deliverResult(entry, Result{Resolution: resolution})
		return ErrEventExpired
	}

	if update.Title != nil {
		entry.event.Title = *update.Title
		entry.event.TitleKey = ""
	}
	if update.Message != nil {
		entry.event.Message = *update.Message
		entry.event.MessageKey = ""
	}
	if update.Dismissible != nil {
		entry.event.Dismissible = *update.Dismissible
	}
	if update.Timeout != nil {
		resetTimer = true
		timeout = *update.Timeout
		// Shown restarts the expiry at the timeout as it now stands.
		entry.timeout = timeout
		entry.timerGeneration++
		if entry.timer != nil {
			entry.timer.Stop()
			entry.timer = nil
		}
		if timeout > 0 {
			expiresAt := s.clock.Now().Add(timeout)
			entry.event.ExpiresAt = &expiresAt
		} else {
			entry.event.ExpiresAt = nil
		}
	}

	s.revision++
	event := cloneEvent(&entry.event)
	generation := entry.timerGeneration
	skipHostRenderer := entry.skipHostRenderer
	state := s.stateLocked(nil)
	s.mu.Unlock()

	s.publishState(state)
	if updatingRenderer, ok := s.renderer.(UpdatingRenderer); ok && !skipHostRenderer {
		if err = updatingRenderer.UpdateUI(context.Background(), localizeEvent(s.localizer(), &event)); err != nil {
			log.Warn().Err(err).Str("event_id", id).Msg("host UI renderer update failed")
		}
	}
	if resetTimer {
		s.attachTimer(id, generation, timeout)
	}
	return nil
}

// Progress records how far the work behind one active event has got and
// broadcasts the event through the update publisher. Progress is frequent and
// is not a state transition, so it neither bumps the revision nor publishes
// ui.changed; the event as returned by State carries it all the same.
func (s *Service) Progress(id string, update *ProgressUpdate) error {
	if err := validateProgress(update); err != nil {
		return err
	}
	progress := update.Progress
	progress.Percent = nil
	if progress.BytesTotal > 0 {
		pct := percentOf(progress.BytesDone, progress.BytesTotal)
		progress.Percent = &pct
	}

	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.eventExpired(entry) {
		state, resolution := s.expireLocked(entry)
		s.mu.Unlock()
		closeRenderer(entry)
		s.publishState(state)
		s.deliverResult(entry, Result{Resolution: resolution})
		return ErrEventExpired
	}
	entry.event.Progress = &progress
	if update.Message != "" {
		entry.event.Message = update.Message
		entry.event.MessageKey = update.MessageKey
		entry.event.Params = maps.Clone(update.Params)
	}
	event := cloneEvent(&entry.event)
	skipHostRenderer := entry.skipHostRenderer
	publish := s.publishUpdate
	s.mu.Unlock()

	if publish != nil {
		publish(&event)
	}
	if updatingRenderer, ok := s.renderer.(UpdatingRenderer); ok && !skipHostRenderer {
		if err = updatingRenderer.UpdateUI(context.Background(), localizeEvent(s.localizer(), &event)); err != nil {
			log.Warn().Err(err).Str("event_id", id).Msg("host UI renderer progress update failed")
		}
	}
	return nil
}

// shownRestartMin is the least an expiry restart must move the deadline by,
// either way.
const shownRestartMin = time.Second

// Shown records that the active event is on screen. The first report restarts
// the event's expiry at its full request timeout from now, so time spent
// waiting for a client to start does not count against the person answering
// it, and signals the producer through Handle.Shown. Later reports for the
// same event are no-ops; an ID that is not the active event is an error, as
// for Respond.
func (s *Service) Shown(id string) error {
	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.eventExpired(entry) {
		state, resolution := s.expireLocked(entry)
		s.mu.Unlock()
		closeRenderer(entry)
		s.publishState(state)
		s.deliverResult(entry, Result{Resolution: resolution})
		return ErrEventExpired
	}
	if entry.wasShown {
		s.mu.Unlock()
		return nil
	}
	entry.wasShown = true
	now := s.clock.Now()
	// Buffered for exactly this one send.
	entry.shown <- now

	timeout := entry.timeout
	if timeout <= 0 {
		s.mu.Unlock()
		return nil
	}
	expiresAt := now.Add(timeout)
	// An event shown within a second of opening, such as one the host
	// renderer presents at once, keeps its expiry: no client counts down
	// finer than that, and republishing would only add a revision.
	if entry.event.ExpiresAt != nil && expiresAt.Sub(*entry.event.ExpiresAt).Abs() < shownRestartMin {
		s.mu.Unlock()
		return nil
	}
	entry.timerGeneration++
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	entry.event.ExpiresAt = &expiresAt
	generation := entry.timerGeneration
	s.revision++
	state := s.stateLocked(nil)
	s.mu.Unlock()

	log.Debug().Str("event_id", id).Dur("timeout", timeout).
		Msg("UI event shown; expiry restarted")
	s.publishState(state)
	s.attachTimer(id, generation, timeout)
	return nil
}

// Cancel resolves active event and notifies producer.
func (s *Service) Cancel(id string) error {
	return s.resolve(id, models.UIOutcomeCancelled, true)
}

// Shutdown prevents new events and cancels active request, if present.
func (s *Service) Shutdown() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	entry := s.active
	if entry == nil {
		s.mu.Unlock()
		return
	}
	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	resolution := models.UIResolution{ID: entry.event.ID, Outcome: models.UIOutcomeCancelled}
	state := s.stateLocked([]models.UIResolution{resolution})
	s.mu.Unlock()

	closeRenderer(entry)
	s.publishState(state)
	s.deliverResult(entry, Result{Resolution: resolution})
}

func (s *Service) complete(id string, outcome models.UIOutcome) error {
	if !producerOutcomeAllowed(outcome) {
		return ErrInvalidOutcome
	}

	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if s.eventExpired(entry) {
		state, resolution := s.expireLocked(entry)
		s.mu.Unlock()
		closeRenderer(entry)
		s.publishState(state)
		s.deliverResult(entry, Result{Resolution: resolution})
		return ErrEventExpired
	}

	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	resolution := models.UIResolution{ID: entry.event.ID, Outcome: outcome}
	state := s.stateLocked([]models.UIResolution{resolution})
	s.mu.Unlock()

	closeRenderer(entry)
	s.publishState(state)
	return nil
}

func (s *Service) resolve(id string, outcome models.UIOutcome, notifyProducer bool) error {
	s.mu.Lock()
	entry, err := s.activeForIDLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}

	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	resolution := models.UIResolution{ID: entry.event.ID, Outcome: outcome}
	state := s.stateLocked([]models.UIResolution{resolution})
	s.mu.Unlock()

	closeRenderer(entry)
	s.publishState(state)
	if notifyProducer {
		s.deliverResult(entry, Result{Resolution: resolution})
	}
	return nil
}

func (s *Service) eventExpired(entry *activeEvent) bool {
	return entry.event.ExpiresAt != nil && !s.clock.Now().Before(*entry.event.ExpiresAt)
}

func (s *Service) expireLocked(entry *activeEvent) (models.UIStateResponse, models.UIResolution) {
	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	resolution := models.UIResolution{ID: entry.event.ID, Outcome: models.UIOutcomeTimedOut}
	return s.stateLocked([]models.UIResolution{resolution}), resolution
}

func (s *Service) activeForIDLocked(id string) (*activeEvent, error) {
	if s.active == nil {
		return nil, ErrNoActiveEvent
	}
	if s.active.event.ID != id {
		return nil, ErrEventNotActive
	}
	return s.active, nil
}

func (s *Service) stateLocked(resolved []models.UIResolution) models.UIStateResponse {
	events := make([]models.UIEvent, 0, 1)
	if s.active != nil {
		events = append(events, cloneEvent(&s.active.event))
	}
	if resolved == nil {
		resolved = make([]models.UIResolution, 0)
	} else {
		resolved = append([]models.UIResolution(nil), resolved...)
	}
	return models.UIStateResponse{
		Events:   events,
		Resolved: resolved,
		Revision: s.revision,
	}
}

func (s *Service) attachCancellation(ctx context.Context, id string) {
	stop := context.AfterFunc(ctx, func() {
		if err := s.resolve(id, models.UIOutcomeCancelled, true); err != nil &&
			!errors.Is(err, ErrNoActiveEvent) && !errors.Is(err, ErrEventNotActive) {
			log.Warn().Err(err).Str("event_id", id).Msg("failed to cancel UI event from context")
		}
	})

	s.mu.Lock()
	if s.active != nil && s.active.event.ID == id {
		s.active.stopContext = stop
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	stop()
}

func (s *Service) attachTimer(id string, generation uint64, timeout time.Duration) {
	if timeout <= 0 {
		return
	}

	timer := s.clock.AfterFunc(timeout, func() {
		s.resolveTimeout(id, generation)
	})

	s.mu.Lock()
	if s.active != nil && s.active.event.ID == id && s.active.timerGeneration == generation {
		s.active.timer = timer
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	timer.Stop()
}

func (s *Service) resolveTimeout(id string, generation uint64) {
	s.mu.Lock()
	if s.active == nil || s.active.event.ID != id || s.active.timerGeneration != generation {
		s.mu.Unlock()
		return
	}
	entry := s.active
	s.active = nil
	stopActiveTimers(entry)
	s.revision++
	resolution := models.UIResolution{ID: id, Outcome: models.UIOutcomeTimedOut}
	state := s.stateLocked([]models.UIResolution{resolution})
	s.mu.Unlock()

	closeRenderer(entry)
	s.publishState(state)
	s.deliverResult(entry, Result{Resolution: resolution})
}

// handOff offers an event to a HandoffRenderer and reports whether the
// renderer left it to API clients, with the least open time it asked for. A
// handed-off event is never shown or updated through the host renderer, and
// its expiry is pushed out to that least open time. An event without an
// expiry keeps none.
func (s *Service) handOff(ctx context.Context, id string, event *models.UIEvent) (bool, time.Duration) {
	handoff, ok := s.renderer.(HandoffRenderer)
	if !ok {
		return false, 0
	}
	handled, minOpen := handoff.HandOffUI(ctx, event)
	if !handled {
		return false, 0
	}
	minOpen = max(minOpen, 0)

	s.mu.Lock()
	entry := s.active
	if entry == nil || entry.event.ID != id {
		s.mu.Unlock()
		return true, minOpen
	}
	entry.skipHostRenderer = true
	floor := s.clock.Now().Add(minOpen)
	if minOpen <= 0 || entry.event.ExpiresAt == nil || !entry.event.ExpiresAt.Before(floor) {
		s.mu.Unlock()
		return true, minOpen
	}
	entry.timerGeneration++
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	entry.event.ExpiresAt = &floor
	generation := entry.timerGeneration
	s.revision++
	state := s.stateLocked(nil)
	s.mu.Unlock()

	log.Debug().Str("event_id", id).Dur("min_open", minOpen).
		Msg("UI event left to API clients; expiry extended")
	s.publishState(state)
	s.attachTimer(id, generation, minOpen)
	return true, minOpen
}

// hostNotice is a request's HostNotice text and its translation key.
type hostNotice struct {
	text string
	key  string
}

// present shows an event through the host renderer. An event it presents
// without error is on screen, so it counts as shown. A renderer that cannot
// show the event's kind is given the host notice as a notice instead, when
// there is one; that leaves the event itself unshown. Text with a translation
// key is drawn in the host's language.
func (s *Service) present(ctx context.Context, id string, event *models.UIEvent, notice hostNotice) {
	if s.renderer == nil {
		return
	}
	asNotice := notice.text != "" && !RendersKind(s.renderer, event.Kind) &&
		RendersKind(s.renderer, models.UIEventKindNotice)
	if asNotice {
		event = &models.UIEvent{
			ID:         event.ID,
			Kind:       models.UIEventKindNotice,
			Message:    notice.text,
			MessageKey: notice.key,
			Params:     event.Params,
			CreatedAt:  event.CreatedAt,
		}
	}
	event = localizeEvent(s.localizer(), event)
	closeFn, err := s.renderer.PresentUI(ctx, event)
	if err != nil {
		log.Warn().Err(err).Str("event_id", id).Msg("host UI renderer failed")
	}
	if closeFn == nil {
		return
	}

	s.mu.Lock()
	if s.active != nil && s.active.event.ID == id {
		s.active.closeRenderer = closeFn
		s.mu.Unlock()
		if err == nil && !asNotice {
			if shownErr := s.Shown(id); shownErr != nil && !errors.Is(shownErr, ErrNoActiveEvent) &&
				!errors.Is(shownErr, ErrEventNotActive) {
				log.Debug().Err(shownErr).Str("event_id", id).Msg("presented UI event could not be marked shown")
			}
		}
		return
	}
	s.mu.Unlock()
	if err = closeFn(); err != nil {
		log.Warn().Err(err).Str("event_id", id).Msg("failed to close stale host UI renderer")
	}
}

func closeRenderer(entry *activeEvent) {
	if entry == nil || entry.closeRenderer == nil {
		return
	}
	if err := entry.closeRenderer(); err != nil {
		log.Warn().Err(err).Str("event_id", entry.event.ID).Msg("failed to close host UI renderer")
	}
}

func (s *Service) publishState(state models.UIStateResponse) {
	if s.publish != nil {
		s.publish(state)
	}
}

func (*Service) deliverResult(entry *activeEvent, result Result) {
	if entry == nil {
		return
	}
	entry.result <- result
	close(entry.result)
}

func newActiveEvent(request *Request, now time.Time) *activeEvent {
	id := uuid.NewString()
	publicChoices := make([]models.UIChoice, 0, len(request.Choices))
	privateChoices := make(map[string]Choice, len(request.Choices))
	selectedChoiceID := ""

	for i, choice := range request.Choices {
		choiceID := uuid.NewString()
		publicChoices = append(publicChoices, models.UIChoice{
			ID: choiceID, Label: choice.Label, Key: choice.Key, Media: cloneChoiceMedia(choice.Media),
			Current: choice.Current,
		})
		privateChoices[choiceID] = choice
		if i == request.SelectedChoice {
			selectedChoiceID = choiceID
		}
	}

	var expiresAt *time.Time
	if request.Timeout > 0 {
		expires := now.Add(request.Timeout)
		expiresAt = &expires
	}

	return &activeEvent{
		choices:          privateChoices,
		result:           make(chan Result, 1),
		shown:            make(chan time.Time, 1),
		timeout:          request.Timeout,
		skipHostRenderer: request.SkipHostRenderer,
		event: models.UIEvent{
			ExpiresAt:        expiresAt,
			ID:               id,
			Kind:             request.Kind,
			Title:            request.Title,
			Message:          request.Message,
			TitleKey:         request.TitleKey,
			MessageKey:       request.MessageKey,
			Params:           maps.Clone(request.Params),
			Choices:          publicChoices,
			SelectedChoiceID: selectedChoiceID,
			CreatedAt:        now,
			Dismissible:      request.Dismissible,
		},
		timerGeneration: 1,
	}
}

func validateRequest(request *Request) error {
	if request == nil {
		return fmt.Errorf("%w: request is required", ErrInvalidRequest)
	}
	switch request.Kind {
	case models.UIEventKindNotice, models.UIEventKindLoader, models.UIEventKindPicker, models.UIEventKindConfirm:
	default:
		return fmt.Errorf("%w: %q", ErrInvalidKind, request.Kind)
	}
	if len(request.Title) > MaxTitleBytes {
		return fmt.Errorf("%w: title exceeds %d bytes", ErrInvalidRequest, MaxTitleBytes)
	}
	if len(request.Message) > MaxMessageBytes {
		return fmt.Errorf("%w: message exceeds %d bytes", ErrInvalidRequest, MaxMessageBytes)
	}
	if len(request.Choices) > MaxChoices {
		return fmt.Errorf("%w: choices exceed %d items", ErrInvalidRequest, MaxChoices)
	}
	if request.Kind == models.UIEventKindPicker && len(request.Choices) == 0 {
		return fmt.Errorf("%w: picker requires at least one choice", ErrInvalidRequest)
	}
	if request.Kind != models.UIEventKindPicker && len(request.Choices) != 0 {
		return fmt.Errorf("%w: choices require picker kind", ErrInvalidRequest)
	}
	for _, choice := range request.Choices {
		if choice.Label == "" {
			return fmt.Errorf("%w: choice label is required", ErrInvalidRequest)
		}
		if len(choice.Label) > MaxLabelBytes {
			return fmt.Errorf("%w: choice label exceeds %d bytes", ErrInvalidRequest, MaxLabelBytes)
		}
	}
	if len(request.Choices) > 0 &&
		(request.SelectedChoice < -1 || request.SelectedChoice >= len(request.Choices)) {
		return fmt.Errorf("%w: selected choice is out of range", ErrInvalidRequest)
	}
	return validateParams(request.Params)
}

func validateParams(params map[string]string) error {
	if len(params) > MaxParams {
		return fmt.Errorf("%w: params exceed %d entries", ErrInvalidRequest, MaxParams)
	}
	for name, value := range params {
		if name == "" || len(name) > MaxLabelBytes {
			return fmt.Errorf("%w: param name must be 1 to %d bytes", ErrInvalidRequest, MaxLabelBytes)
		}
		if len(value) > MaxMessageBytes {
			return fmt.Errorf("%w: param %q exceeds %d bytes", ErrInvalidRequest, name, MaxMessageBytes)
		}
	}
	return nil
}

func validateUpdate(update Update) error {
	if update.Title != nil && len(*update.Title) > MaxTitleBytes {
		return fmt.Errorf("%w: title exceeds %d bytes", ErrInvalidRequest, MaxTitleBytes)
	}
	if update.Message != nil && len(*update.Message) > MaxMessageBytes {
		return fmt.Errorf("%w: message exceeds %d bytes", ErrInvalidRequest, MaxMessageBytes)
	}
	return nil
}

// percentOf is done as a whole percent of total, which must be positive. The
// product is taken in 128 bits so no count a caller may send overflows it.
func percentOf(done, total int64) int {
	//nolint:gosec // both counts are non-negative here, total positive
	hi, lo := bits.Mul64(uint64(max(min(done, total), 0)), 100)
	pct, _ := bits.Div64(hi, lo, uint64(total)) //nolint:gosec // total is positive
	return int(pct)                             //nolint:gosec // at most 100
}

func validateProgress(update *ProgressUpdate) error {
	if update == nil {
		return fmt.Errorf("%w: progress is required", ErrInvalidRequest)
	}
	p := update.Progress
	if p.Stage == "" || len(p.Stage) > MaxProgressStageBytes {
		return fmt.Errorf("%w: progress stage must be 1 to %d bytes", ErrInvalidRequest, MaxProgressStageBytes)
	}
	if p.BytesDone < 0 || p.BytesTotal < 0 {
		return fmt.Errorf("%w: progress bytes must not be negative", ErrInvalidRequest)
	}
	if len(update.Message) > MaxMessageBytes {
		return fmt.Errorf("%w: message exceeds %d bytes", ErrInvalidRequest, MaxMessageBytes)
	}
	return validateParams(update.Params)
}

func validateResponse(
	entry *activeEvent,
	action models.UIResponseAction,
	choiceID string,
) (models.UIResolution, any, error) {
	resolution := models.UIResolution{ID: entry.event.ID}

	switch action {
	case models.UIResponseActionDismiss:
		if !entry.event.Dismissible {
			return models.UIResolution{}, nil, ErrNotDismissible
		}
		resolution.Outcome = models.UIOutcomeDismissed
		return resolution, nil, nil
	case models.UIResponseActionConfirm:
		if entry.event.Kind != models.UIEventKindConfirm {
			return models.UIResolution{}, nil, ErrInvalidAction
		}
		resolution.Outcome = models.UIOutcomeConfirmed
		return resolution, nil, nil
	case models.UIResponseActionSelect:
		if entry.event.Kind != models.UIEventKindPicker {
			return models.UIResolution{}, nil, ErrInvalidAction
		}
		if choiceID == "" {
			return models.UIResolution{}, nil, ErrChoiceRequired
		}
		choice, ok := entry.choices[choiceID]
		if !ok {
			return models.UIResolution{}, nil, ErrChoiceNotFound
		}
		resolution.Outcome = models.UIOutcomeSelected
		resolution.ChoiceID = choiceID
		return resolution, choice.Value, nil
	default:
		return models.UIResolution{}, nil, ErrInvalidAction
	}
}

func producerOutcomeAllowed(outcome models.UIOutcome) bool {
	switch outcome {
	case models.UIOutcomeConfirmed,
		models.UIOutcomeDismissed,
		models.UIOutcomeCompleted,
		models.UIOutcomeCancelled:
		return true
	default:
		return false
	}
}

func stopActiveTimers(entry *activeEvent) {
	if entry == nil {
		return
	}
	entry.timerGeneration++
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	if entry.stopContext != nil {
		entry.stopContext()
		entry.stopContext = nil
	}
}

func (s *Service) localizer() *i18n.Localizer {
	s.mu.Lock()
	fn := s.hostLocalizer
	s.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// localizeEvent returns event with its keyed text translated by localizer.
// The event is copied first, so the published API event keeps its English
// text and keys. A nil localizer leaves the English text.
func localizeEvent(localizer *i18n.Localizer, event *models.UIEvent) *models.UIEvent {
	if localizer == nil {
		return event
	}
	localized := cloneEvent(event)
	localized.Title = localizer.Key(event.TitleKey, event.Params, event.Title)
	localized.Message = localizer.Key(event.MessageKey, event.Params, event.Message)
	for i := range localized.Choices {
		choice := &localized.Choices[i]
		choice.Label = localizer.Key(choice.Key, event.Params, choice.Label)
	}
	return &localized
}

func cloneEvent(event *models.UIEvent) models.UIEvent {
	cloned := *event
	if event.ExpiresAt != nil {
		expiresAt := *event.ExpiresAt
		cloned.ExpiresAt = &expiresAt
	}
	if event.Progress != nil {
		progress := *event.Progress
		if progress.Percent != nil {
			pct := *progress.Percent
			progress.Percent = &pct
		}
		cloned.Progress = &progress
	}
	cloned.Params = maps.Clone(event.Params)
	cloned.Choices = append([]models.UIChoice(nil), event.Choices...)
	for i := range cloned.Choices {
		cloned.Choices[i].Media = cloneChoiceMedia(cloned.Choices[i].Media)
	}
	return cloned
}

func cloneChoiceMedia(media *models.UIChoiceMedia) *models.UIChoiceMedia {
	if media == nil {
		return nil
	}
	copied := *media
	return &copied
}

func resolutionSlice(resolution *models.UIResolution) []models.UIResolution {
	if resolution == nil {
		return nil
	}
	return []models.UIResolution{*resolution}
}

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

package state

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	backupcoordinator "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup/coordinator"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/device"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/kiosk"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/rs/zerolog/log"
)

// State holds the runtime state of the Zaparoo service.
//
// LOCKING RULES: The mu mutex protects all mutable fields. To prevent deadlocks:
//   - Never send to channels while holding the lock (notifications, callbacks)
//   - Never call external methods (reader.OnMediaChange, hooks) while holding the lock
//   - Pattern: lock → modify state → copy needed data → unlock → send notifications
//
// See SetActiveCard, SetActiveMedia, SetReader, RemoveReader for examples.
type PendingWrite struct {
	Source    tokens.Token
	CreatedAt time.Time
	Payload   string
}

type readerWriteState struct {
	wroteToken                *tokens.Token
	activeWrites              int
	clearWroteTokenAfterWrite bool
}

type State struct {
	activeToken            tokens.Token
	lastScanned            *tokens.Token
	librarySyncSignals     LibrarySyncSignals
	activeMediaPublishedAt time.Time
	lastLaunchAt           time.Time
	platform               platforms.Platform
	ctx                    context.Context
	librarySyncPasses      map[uint64]context.CancelFunc
	Notifications          chan<- models.Notification
	activeMedia            *models.ActiveMedia
	backgroundMedia        *models.ActiveMedia
	activeProfile          *models.ActiveProfile
	activePlaylist         *playlists.Playlist
	backgroundPlaylist     *playlists.Playlist
	activeMediaReadyCh     chan struct{}
	inbox                  *inbox.Service
	deviceMonitor          *device.Monitor
	onMediaStartHook       func(*models.ActiveMedia, uint64)
	onMediaStopHook        func()
	onLaunchAbandoned      func(*models.ActiveMedia)
	ctxCancelFunc          context.CancelFunc
	playlistObserver       func(slot string, pls *playlists.Playlist)
	playlistRequester      func(ctx context.Context, pls *playlists.Playlist) error
	beforeExitHook         func()
	readerTokens           map[string]tokens.Token
	tokenRedactor          TokenRedactor
	pendingWrite           *PendingWrite
	artworkSource          readers.ArtworkSource
	backupCoordinator      *backupcoordinator.Coordinator
	launcherManager        *LauncherManager
	kiosk                  atomic.Pointer[kiosk.Service]
	readerWrites           map[string]*readerWriteState
	softwareToken          *tokens.Token
	readers                map[string]readers.Reader
	readerConnectErrors    map[string]string
	uiEvents               *uievents.Service
	remoteStatus           RemoteStatus
	earlyStop              earlyStop
	bootUUID               string
	launchModifiers        []LaunchModifier
	mediaObservers         []MediaObserver
	scanClaims             []*ScanClaim
	stopIntent             mediaStopIntent
	librarySyncPassSeq     uint64
	earlyStopWindow        time.Duration
	activeMediaReadyGen    uint64
	// neverStartedGen is the generation ExitNeverStartedMedia cleared, so its
	// end is reported as a launch that never started.
	neverStartedGen uint64
	stopSeq         uint64
	userStopSeq     uint64
	stopsDone       uint64
	stopsInProgress int
	zapScriptHolds  int
	// primaryLaunches counts primary media launches in progress. While one
	// runs, stopping the media it replaces must not resume paused music.
	primaryLaunches       int
	librarySyncHeld       int
	stopIntentTTL         time.Duration
	activeMediaPublishMu  syncutil.RWMutex
	remoteStatusMu        syncutil.RWMutex
	mediaRestoreMu        syncutil.RWMutex
	mu                    syncutil.RWMutex
	mediaLaunchMu         syncutil.RWMutex
	scanClaimsMu          syncutil.Mutex
	activeMediaReady      bool
	publishedSinceLaunch  bool
	beforeExitRunning     bool
	restartRequested      bool
	restorePendingRestart bool
	runZapScript          bool
	backgroundAutoPaused  bool
	// launchPublished is set once media starts during a primary launch, after
	// which a stop ends that media rather than the one it replaced.
	launchPublished       bool
	mediaDBRecoveryActive bool
	stopService           bool
}

// NotificationQueueSize is the buffer for the notification queue. It leaves
// headroom for high-volume events (e.g., MediaIndexing) without dropping
// critical user-facing notifications (tokens, readers, media state).
const NotificationQueueSize = 500

// NewState returns a State with its own notification queue, which it returns
// for the caller to drain.
func NewState(platform platforms.Platform, bootUUID string) (state *State, notificationCh <-chan models.Notification) {
	ns := make(chan models.Notification, NotificationQueueSize)
	return NewStateWithNotifications(platform, bootUUID, ns), ns
}

// NewStateWithNotifications returns a State that sends its notifications to
// ns. The caller owns ns and must drain it.
func NewStateWithNotifications(
	platform platforms.Platform,
	bootUUID string,
	ns chan<- models.Notification,
) *State {
	ctx, ctxCancelFunc := context.WithCancel(context.Background())
	state := &State{
		runZapScript:      true,
		platform:          platform,
		readers:           make(map[string]readers.Reader),
		readerWrites:      make(map[string]*readerWriteState),
		Notifications:     ns,
		ctx:               ctx,
		ctxCancelFunc:     ctxCancelFunc,
		launcherManager:   NewLauncherManager(),
		backupCoordinator: backupcoordinator.New(),
		bootUUID:          bootUUID,
		stopIntentTTL:     defaultStopIntentTTL,
		earlyStopWindow:   defaultEarlyStopWindow,
	}
	// Terminal backup.state event: clients showing a paused/throttled backup
	// banner clear it when the operation's lease is released.
	state.backupCoordinator.SetOnWriteFinished(func(kind backupcoordinator.OperationKind) {
		notifications.BackupState(ns, models.BackupStateNotification{
			Operation: string(kind),
			Finished:  true,
		})
	})
	return state
}

func (s *State) BackupCoordinator() *backupcoordinator.Coordinator {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backupCoordinator
}

// SetMediaDBRecoveryActive records whether automatic media database recovery
// currently owns the recovery workflow.
func (s *State) SetMediaDBRecoveryActive(active bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mediaDBRecoveryActive = active
}

// MediaDBRecoveryActive reports whether automatic media database recovery is
// currently running.
func (s *State) MediaDBRecoveryActive() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mediaDBRecoveryActive
}

// SetUIEvents stores the process-wide UI event service.
func (s *State) SetUIEvents(service *uievents.Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uiEvents = service
}

// UIEvents returns the process-wide UI event service.
func (s *State) UIEvents() *uievents.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.uiEvents
}

func (s *State) SetActiveCard(card tokens.Token) { //nolint:gocritic // single-use parameter in state setter
	s.mu.Lock()

	if helpers.TokensEqual(&s.activeToken, &card) && card.ScanTime.IsZero() {
		// ignore duplicate removals
		s.mu.Unlock()
		return
	}

	previous := s.activeToken
	s.activeToken = card

	// Prepare notification payload inside lock, send outside
	added := !s.activeToken.ScanTime.IsZero()
	if added {
		lastScanned := card
		s.lastScanned = &lastScanned
	}
	redact := s.tokenRedactor

	s.mu.Unlock()

	// Send notification outside lock to prevent deadlock
	if added {
		notifications.TokensAdded(s.Notifications, activeTokenResponse(&card, redact))
	} else {
		notifications.TokensRemoved(s.Notifications, activeTokenResponse(&previous, redact))
	}
}

// activeTokenResponse is the tokens.added and tokens.removed payload for t,
// with credentials taken out of its text and data by redact when one is set.
func activeTokenResponse(t *tokens.Token, redact TokenRedactor) models.TokenResponse {
	text, data := t.Text, t.Data
	if redact != nil {
		text, data = redact(text, data)
	}
	return models.TokenResponse{
		Type:     t.Type,
		UID:      t.UID,
		Text:     text,
		Data:     data,
		ScanTime: t.ScanTime,
		ReaderID: t.ReaderID,
		Traits:   t.ReaderTraits,
	}
}

// ClearActiveCardFrom clears the active card when a token leaves readerID. A
// card resting on another reader stays active: lifting one card off a reader
// is not the removal of a card scanned on a different one. A card with no
// reader, or a removal from an unknown reader, clears it as before.
func (s *State) ClearActiveCardFrom(readerID string) {
	s.mu.Lock()
	active := s.activeToken
	if readerID != "" && active.ReaderID != "" && active.ReaderID != readerID {
		s.mu.Unlock()
		return
	}
	if active.ScanTime.IsZero() && helpers.TokensEqual(&active, &tokens.Token{}) {
		// ignore duplicate removals
		s.mu.Unlock()
		return
	}
	s.activeToken = tokens.Token{}
	redact := s.tokenRedactor
	s.mu.Unlock()

	notifications.TokensRemoved(s.Notifications, activeTokenResponse(&active, redact))
}

func (s *State) GetActiveCard() tokens.Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeToken
}

// SetActiveProfile sets or clears (nil) the device's active profile and
// broadcasts a profiles.active notification. The snapshot is stored by
// value internally so callers cannot mutate state through the pointer.
func (s *State) SetActiveProfile(profile *models.ActiveProfile) {
	s.mu.Lock()

	if profile == nil && s.activeProfile == nil {
		// ignore duplicate deactivations
		s.mu.Unlock()
		return
	}

	var stored *models.ActiveProfile
	if profile != nil {
		profileCopy := *profile
		stored = &profileCopy
	}
	s.activeProfile = stored

	// Prepare notification payload inside lock, send outside
	var payload *models.ActiveProfile
	if stored != nil {
		payloadCopy := *stored
		payload = &payloadCopy
	}

	s.mu.Unlock()

	notifications.ProfilesActiveChanged(s.Notifications, models.ProfilesActiveNotification{Profile: payload})
}

// ActiveProfile returns a copy of the device's active profile snapshot, or
// nil when no profile is active.
func (s *State) ActiveProfile() *models.ActiveProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.activeProfile == nil {
		return nil
	}
	profileCopy := *s.activeProfile
	return &profileCopy
}

// GetLastScanned returns a copy of the most recently scanned token, or nil
// if no token has been scanned since startup.
func (s *State) GetLastScanned() *tokens.Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastScanned == nil {
		return nil
	}
	lastScanned := *s.lastScanned
	return &lastScanned
}

func (s *State) StopService() {
	s.mu.Lock()
	s.stopService = true
	s.mu.Unlock()
	s.ctxCancelFunc()
}

// RestartService signals the service to shut down and restart with the new
// binary. Used after applying an update for graceful restart instead of
// os.Exit.
func (s *State) RestartService() {
	s.mu.Lock()
	s.restartRequested = true
	s.stopService = true
	s.mu.Unlock()
	s.ctxCancelFunc()
}

// RestartRequested returns true if the service shutdown was triggered by a
// restart request (e.g. after applying an update).
func (s *State) RestartRequested() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.restartRequested
}

func (s *State) SetRunZapScript(run bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runZapScript = run
}

// RunZapScriptSetting returns the user's runZapScript choice, ignoring holds.
func (s *State) RunZapScriptSetting() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runZapScript
}

// RunZapScriptEnabled reports whether ZapScript may run. It is false while the
// user setting is off or any client holds ZapScript disabled.
func (s *State) RunZapScriptEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runZapScript && s.zapScriptHolds == 0
}

// AcquireZapScriptHold disables ZapScript until the returned release function
// is called. Holds are independent of the runZapScript setting, so a holder
// that goes away always leaves the user's own choice intact. The release
// function is safe to call more than once.
func (s *State) AcquireZapScriptHold() (release func()) {
	s.mu.Lock()
	s.zapScriptHolds++
	s.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.zapScriptHolds--
			s.mu.Unlock()
		})
	}
}

func (s *State) SetOnMediaStartHook(hook func(*models.ActiveMedia, uint64)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onMediaStartHook = hook
}

func (s *State) SetOnMediaStopHook(hook func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onMediaStopHook = hook
}

// SetOnLaunchAbandoned registers the callback run when a stop overtakes a
// launch whose media was about to be published. It stops anything the launch
// started that the platform's own stop cannot find because nothing was
// published, such as native audio playback. Pass nil to clear it.
func (s *State) SetOnLaunchAbandoned(hook func(*models.ActiveMedia)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLaunchAbandoned = hook
}

// SetBeforeExitHook registers the callback run just before active media is
// stopped or replaced. Pass nil to clear it.
func (s *State) SetBeforeExitHook(hook func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeExitHook = hook
}

// RunBeforeExitHook invokes the registered before_exit callback synchronously
// in the caller's goroutine. It is a no-op when no hook is registered or when
// another before_exit run is already in flight: at most one before_exit script
// runs process-wide at a time, so a script that itself stops or launches media
// cannot re-enter this path from any goroutine.
//
// Callers must not hold a media gate (AcquireMediaStop, AcquireUpdateMediaGate)
// when calling this. The hook script may launch media, which takes the read
// side of the same gate and would deadlock against the exclusive holder.
func (s *State) RunBeforeExitHook() {
	s.mu.Lock()
	hook := s.beforeExitHook
	if hook == nil || s.beforeExitRunning {
		s.mu.Unlock()
		return
	}
	s.beforeExitRunning = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.beforeExitRunning = false
		s.mu.Unlock()
	}()

	hook()
}

func (s *State) BackgroundAutoPaused() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backgroundAutoPaused
}

func (s *State) SetBackgroundAutoPaused(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backgroundAutoPaused = v
}

// BeginPrimaryLaunch marks a primary media launch as in progress until the
// returned end is called. The media it replaces is stopped on the way, and
// music paused for that media stays paused for the one taking its place.
func (s *State) BeginPrimaryLaunch() (end func()) {
	s.mu.Lock()
	s.primaryLaunches++
	s.launchPublished = false
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.primaryLaunches--
			s.mu.Unlock()
		})
	}
}

// ReplacingForLaunch reports whether a primary media launch is between
// BeginPrimaryLaunch and its end and has not started media of its own yet, so
// media stopping now is media the launch replaces.
func (s *State) ReplacingForLaunch() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.primaryLaunches > 0 && !s.launchPublished
}

// GetReader returns the Reader for a given ReaderID.
func (s *State) GetReader(readerID string) (readers.Reader, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.readers[readerID]
	return r, ok
}

// SetReader registers a reader using its ReaderID as the key.
// If a reader with the same ReaderID exists, it is closed first.
func (s *State) SetReader(reader readers.Reader) {
	readerID := reader.ReaderID()

	s.mu.Lock()

	existing := s.readers[readerID]
	s.readers[readerID] = reader

	// Prepare payload inside lock
	payload := models.ReaderResponse{
		Connected: true,
		Driver:    reader.Metadata().ID,
		Path:      reader.Path(),
	}
	artworkSource := s.artworkSource

	s.mu.Unlock()

	// Everything below calls into a reader or the notification channel, so it
	// must stay outside the lock. That includes closing the old reader: it waits
	// for its worker, which may be waiting to read the state.
	if existing != nil {
		if err := existing.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing existing reader")
		}
	}
	if consumer, ok := reader.(readers.ArtworkConsumer); ok && artworkSource != nil {
		consumer.SetArtworkSource(artworkSource)
	}

	// Send notification outside lock to prevent deadlock
	notifications.ReadersAdded(s.Notifications, payload)

	// A display connected part way through a session has no media change to
	// react to, so hand it the current state instead of leaving it on an idle
	// screen while a game is running.
	//
	// The media can change while the reader is being told about it, and the reader
	// may hear of that change first, so go on until what it heard last is current.
	var told *models.ActiveMedia
	for current := s.ActiveMedia(); current != told; current = s.ActiveMedia() {
		s.safeNotifyReader(reader, current)
		told = current
	}
}

// SetArtworkSource sets the source display readers use to resolve cover art.
// Called during service startup once the database is ready.
func (s *State) SetArtworkSource(source readers.ArtworkSource) {
	s.mu.Lock()
	s.artworkSource = source
	consumers := make([]readers.ArtworkConsumer, 0, len(s.readers))
	for _, r := range s.readers {
		if consumer, ok := r.(readers.ArtworkConsumer); ok {
			consumers = append(consumers, consumer)
		}
	}
	s.mu.Unlock()

	// Outside the lock, as in SetReader, because a reader may call back in.
	for _, consumer := range consumers {
		consumer.SetArtworkSource(source)
	}
}

// ArtworkSource returns the cover art source, or nil if one was never set.
func (s *State) ArtworkSource() readers.ArtworkSource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.artworkSource
}

// RemoveReader removes a reader by its ReaderID and closes it.
func (s *State) RemoveReader(readerID string) {
	s.mu.Lock()

	r, ok := s.readers[readerID]
	var driverID, path string
	if ok && r != nil {
		driverID = r.Metadata().ID
		path = r.Path()
	}
	// Read before the reader is dropped: only a reader that reports removal
	// has its card reported.
	var tokenChange *readerTokenChange
	if _, had := s.readerTokens[readerID]; had {
		tokenChange = s.readerTokenChangeLocked(readerID, nil)
	}
	delete(s.readers, readerID)

	// A card cannot rest on a reader that is gone, and nothing will report
	// its removal now, so its sticky modifier ends with the reader.
	delete(s.readerTokens, readerID)
	now := time.Now()
	modifiersChanged := s.releaseReaderModifiersLocked(readerID, now, false)
	var modifiersPayload models.LaunchModifiersParams
	if modifiersChanged {
		modifiersPayload = s.launchModifiersPayloadLocked(now)
	}

	// Prepare payload inside lock
	payload := models.ReaderResponse{
		Connected: false,
		Driver:    driverID,
		Path:      path,
	}

	s.mu.Unlock()

	// Closing waits for the reader's worker, which may be waiting to read the
	// state, so it must stay outside the lock.
	if r != nil {
		if err := r.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing reader")
		}
	}

	// Send notification outside lock to prevent deadlock
	notifications.ReadersRemoved(s.Notifications, payload)
	tokenChange.send(s.Notifications)
	if modifiersChanged {
		notifications.TokensModifiers(s.Notifications, modifiersPayload)
	}
}

// ListReaders returns all registered Reader instances.
func (s *State) ListReaders() []readers.Reader {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rs := make([]readers.Reader, 0, len(s.readers))
	for _, r := range s.readers {
		rs = append(rs, r)
	}

	return rs
}

func (s *State) SetSoftwareToken(token *tokens.Token) {
	s.mu.Lock()
	s.softwareToken = token
	s.mu.Unlock()
}

func (s *State) GetSoftwareToken() *tokens.Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.softwareToken
}

func (s *State) SetReaderWriteActive(active bool, readerIDs ...string) {
	readerID := ""
	if len(readerIDs) > 0 {
		readerID = readerIDs[0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	writeState := s.readerWrites[readerID]
	if active {
		if writeState == nil {
			writeState = &readerWriteState{}
			s.readerWrites[readerID] = writeState
		}
		writeState.activeWrites++
		return
	}
	if writeState == nil || writeState.activeWrites == 0 {
		return
	}
	writeState.activeWrites--
	if writeState.activeWrites == 0 && writeState.clearWroteTokenAfterWrite {
		writeState.wroteToken = nil
		writeState.clearWroteTokenAfterWrite = false
	}
	if writeState.activeWrites == 0 && writeState.wroteToken == nil {
		delete(s.readerWrites, readerID)
	}
}

func (s *State) ReaderWriteActive(readerIDs ...string) bool {
	readerID := ""
	if len(readerIDs) > 0 {
		readerID = readerIDs[0]
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeState := s.readerWrites[readerID]
	return writeState != nil && writeState.activeWrites > 0
}

// AnyReaderWriteActive reports whether any reader is part-way through writing
// a token.
//
// ReaderWriteActive answers for one reader and defaults to the empty ID, which
// no production caller records under: writes are tracked per reader by
// Reader.ID(). A caller that wants to know whether the device is mid-write at
// all — the updater, before it restarts the service — has to ask about every
// reader, not about a reader that does not exist.
func (s *State) AnyReaderWriteActive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, writeState := range s.readerWrites {
		if writeState != nil && writeState.activeWrites > 0 {
			return true
		}
	}
	return false
}

func (s *State) MarkWrittenTagRemoved(readerIDs ...string) {
	readerID := ""
	if len(readerIDs) > 0 {
		readerID = readerIDs[0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	writeState := s.readerWrites[readerID]
	if writeState == nil {
		return
	}
	if writeState.activeWrites > 0 {
		writeState.clearWroteTokenAfterWrite = true
		return
	}
	delete(s.readerWrites, readerID)
}

func (s *State) SetWroteToken(token *tokens.Token) {
	if token == nil {
		s.mu.Lock()
		for readerID, writeState := range s.readerWrites {
			writeState.wroteToken = nil
			if writeState.activeWrites == 0 {
				delete(s.readerWrites, readerID)
			}
		}
		s.mu.Unlock()
		return
	}
	s.SetWroteTokenForReader(token.ReaderID, token)
}

func (s *State) SetWroteTokenForReader(readerID string, token *tokens.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeState := s.readerWrites[readerID]
	if writeState == nil {
		if token == nil {
			return
		}
		writeState = &readerWriteState{}
		s.readerWrites[readerID] = writeState
	}
	writeState.wroteToken = token
	if writeState.activeWrites == 0 && writeState.clearWroteTokenAfterWrite {
		delete(s.readerWrites, readerID)
		return
	}
	if writeState.activeWrites == 0 && token == nil {
		delete(s.readerWrites, readerID)
	}
}

func (s *State) GetWroteToken(readerIDs ...string) *tokens.Token {
	readerID := ""
	if len(readerIDs) > 0 {
		readerID = readerIDs[0]
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeState := s.readerWrites[readerID]
	if writeState == nil {
		return nil
	}
	return writeState.wroteToken
}

func (s *State) SetPendingWrite(pending *PendingWrite) {
	s.mu.Lock()
	s.pendingWrite = pending
	s.mu.Unlock()
}

func (s *State) GetPendingWrite() *PendingWrite {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pendingWrite
}

func (s *State) ConsumePendingWrite() *PendingWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.pendingWrite
	s.pendingWrite = nil
	return pending
}

func (s *State) ClearPendingWrite() {
	s.mu.Lock()
	s.pendingWrite = nil
	s.mu.Unlock()
}

func (s *State) GetActivePlaylist() *playlists.Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activePlaylist
}

func (s *State) SetActivePlaylist(playlist *playlists.Playlist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activePlaylist = playlist
	s.notifyPlaylistLocked(mediaslot.Primary, playlist)
}

// SetPlaylistObserver registers fn to hear every playlist stored in either
// slot, nil when a slot is closed. fn runs under the state lock, so changes
// reach it in the order they were made; it must return at once and must not
// call back into State.
func (s *State) SetPlaylistObserver(fn func(slot string, pls *playlists.Playlist)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playlistObserver = fn
}

// ErrPlaylistQueueUnavailable is returned by RequestPlaylistUpdate when no
// playlist queue is wired, as before the service has started.
var ErrPlaylistQueueUnavailable = errors.New("playlist queue unavailable")

// SetPlaylistRequester registers fn as the way RequestPlaylistUpdate hands a
// playlist update to the playlist queue worker, the only writer of the
// playlists.
func (s *State) SetPlaylistRequester(fn func(ctx context.Context, pls *playlists.Playlist) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playlistRequester = fn
}

// RequestPlaylistUpdate queues pls for the playlist queue worker, waiting no
// longer than ctx allows.
func (s *State) RequestPlaylistUpdate(ctx context.Context, pls *playlists.Playlist) error {
	s.mu.RLock()
	fn := s.playlistRequester
	s.mu.RUnlock()
	if fn == nil {
		return ErrPlaylistQueueUnavailable
	}
	return fn(ctx, pls)
}

func (s *State) notifyPlaylistLocked(slot string, pls *playlists.Playlist) {
	if s.playlistObserver != nil {
		s.playlistObserver(slot, pls)
	}
}

func (s *State) GetBackgroundPlaylist() *playlists.Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backgroundPlaylist
}

func (s *State) SetBackgroundPlaylist(playlist *playlists.Playlist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backgroundPlaylist = playlist
	s.notifyPlaylistLocked(mediaslot.Background, playlist)
}

// PausePlaylistIfCurrent stores the playlist in slot as paused, but only while
// the stored playlist is still exactly launched: the same value, not merely
// the same ID, since two unnamed playlists share an empty one. Every update
// stores a new value, so a launch that fails after the playlist moved, was
// refreshed, or was replaced changes nothing. The check and the write share
// one critical section. It reports whether the playlist was paused. The
// playlist is marked as paused by a failure, so moving to another item plays
// it again.
func (s *State) PausePlaylistIfCurrent(slot string, launched *playlists.Playlist) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := &s.activePlaylist
	if slot == mediaslot.Background {
		target = &s.backgroundPlaylist
	} else {
		slot = mediaslot.Primary
	}
	current := *target
	if current == nil || current != launched || !current.Playing {
		return false
	}
	paused := playlists.Pause(*current)
	paused.PausedByFailure = true
	*target = paused
	s.notifyPlaylistLocked(slot, paused)
	return true
}

var (
	ErrNoActiveMedia          = errors.New("no active media")
	ErrActiveMediaChanged     = errors.New("active media changed")
	ErrRestoreInProgress      = errors.New("backup restore is in progress")
	ErrMediaLaunchInProgress  = errors.New("media launch is in progress")
	ErrRestoreRestartRequired = errors.New("backup restore restart is pending")
	ErrRestoreGateBusy        = errors.New("another request or media launch is in progress")
)

// restoreGateWait bounds how long a restore waits for the exclusive side of
// the restore gate. Every API request holds the read side for the whole time
// its handler runs (see apiMethodManagesRestoreAccess in pkg/api/server.go),
// and a media launch holds it too, so a single attempt loses the race
// whenever anything else is in flight - including requests from the very
// client asking for the restore. Waiting turns an ordinary overlap into a
// short pause instead of a refusal, and a real conflict still reports itself
// once the budget runs out.
const restoreGateWait = 5 * time.Second

func (s *State) restoreAccessAfterLock() (func(), error) {
	s.mu.RLock()
	pendingRestart := s.restorePendingRestart
	s.mu.RUnlock()
	if pendingRestart {
		s.mediaRestoreMu.RUnlock()
		return nil, ErrRestoreRestartRequired
	}
	return s.mediaRestoreMu.RUnlock, nil
}

func (s *State) TryAcquireRestoreAccess() (func(), error) {
	if !s.mediaRestoreMu.TryRLock() {
		return nil, ErrRestoreInProgress
	}
	return s.restoreAccessAfterLock()
}

func (s *State) AcquireRestoreAccess() (func(), error) {
	s.mediaRestoreMu.RLock()
	return s.restoreAccessAfterLock()
}

func (s *State) AcquireMediaLaunch() (platforms.MediaLaunchAccess, error) {
	releaseRestore, err := s.TryAcquireRestoreAccess()
	if err != nil {
		return platforms.MediaLaunchAccess{}, err
	}

	// Stop operations take the exclusive side of this gate. Holding the read
	// side through Platform.LaunchMedia keeps stop requests behind platform
	// launch settling and active-media readiness setup.
	s.mediaLaunchMu.RLock()
	if err := s.ctx.Err(); err != nil {
		s.mediaLaunchMu.RUnlock()
		releaseRestore()
		return platforms.MediaLaunchAccess{}, err
	}

	// A new launch supersedes any stop still waiting for a game to turn up.
	s.mu.Lock()
	s.lastLaunchAt = time.Now()
	s.publishedSinceLaunch = false
	s.earlyStop = earlyStop{}
	s.mu.Unlock()

	var accessMu syncutil.Mutex
	held := true
	finish := newLaunchFinish(s)
	startedAtStops := s.UserStopSeq()
	return platforms.MediaLaunchAccess{
		SetActiveMedia: func(media *models.ActiveMedia) {
			if media != nil && s.UserStopSeq() > startedAtStops {
				// A stop was requested after this launch began and before its
				// media appeared: it is the launch that gets stopped.
				s.abandonOvertakenLaunch(media)
				return
			}
			accessMu.Lock()
			if !held {
				accessMu.Unlock()
				s.SetActiveMedia(media)
				finish.bind(media)
				return
			}
			s.publishActiveMedia(media, true)
			accessMu.Unlock()
			finish.bind(media)
		},
		RecordMediaStop: s.RecordMediaStop,
		MediaFinished:   finish.finish,
		MediaExited:     finish.exit,
		Release: func() {
			accessMu.Lock()
			defer accessMu.Unlock()
			if !held {
				return
			}
			held = false
			s.mediaLaunchMu.RUnlock()
			releaseRestore()
		},
	}, nil
}

// abandonOvertakenLaunch drops the publication of media whose launch a stop
// overtook, and has what that launch started stopped. The launch still holds
// the launch gate, so the stop runs once it is released.
func (s *State) abandonOvertakenLaunch(media *models.ActiveMedia) {
	log.Info().Str("path", media.Path).Msg("a stop came during the launch, not publishing its media")
	s.mu.RLock()
	gen := s.activeMediaReadyGen
	hook := s.onLaunchAbandoned
	s.mu.RUnlock()
	if s.platform == nil && hook == nil {
		return
	}
	go s.stopAbandonedLaunch(media, gen, hook)
}

// stopAbandonedLaunch stops what an abandoned launch started. It waits for the
// launch gate, which the launch holds until it returns, so that a launch begun
// meanwhile is either not started yet or already published. Media published
// since the launch was abandoned belongs to a newer launch, and the stop must
// not reach it.
func (s *State) stopAbandonedLaunch(media *models.ActiveMedia, gen uint64, hook func(*models.ActiveMedia)) {
	release, err := acquireExclusiveGate(s.ctx, &s.mediaLaunchMu)
	if err != nil {
		log.Debug().Err(err).Msg("not stopping a launch that a stop overtook")
		return
	}
	defer release()

	s.mu.RLock()
	superseded := s.activeMedia != nil && s.activeMediaReadyGen != gen
	s.mu.RUnlock()
	if superseded {
		log.Info().Str("path", media.Path).Msg("newer media was published, leaving it running")
		return
	}

	if hook != nil {
		hook(media)
	}
	if s.platform == nil {
		return
	}
	if err := s.platform.StopActiveLauncher(platforms.StopForMenu); err != nil {
		log.Warn().Err(err).Msg("failed to stop a launch that a stop overtook")
	}
}

// AcquireMediaStop waits for in-flight media launches, then prevents another
// launch from starting until the returned release function is called.
func (s *State) AcquireMediaStop(ctx context.Context) (func(), error) {
	release, err := acquireExclusiveGate(ctx, &s.mediaLaunchMu)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.stopsInProgress++
	s.mu.Unlock()
	return func() {
		// Counted before the gate opens, so a launch that was waiting on the
		// stop sees that one finished.
		s.mu.Lock()
		s.stopsInProgress--
		s.stopsDone++
		s.mu.Unlock()
		release()
	}, nil
}

// StopInProgress reports whether a stop holds the media stop gate right now.
// Stopping takes seconds on some platforms, and what is decided meanwhile was
// decided about media that is going away.
func (s *State) StopInProgress() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stopsInProgress > 0
}

// StopEpoch counts every stop of the primary media at both its start and its
// completion. The auto-advance engine stamps its moves with it, so a move
// decided while a stop was running is cancelled once that stop completes,
// where an update issued by a person during the stop is not.
func (s *State) StopEpoch() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.userStopSeq + s.stopsDone
}

// AcquireUpdateMediaGate waits for in-flight launches and ActiveMedia
// publications, then prevents either from starting until release. The updater
// holds this gate from its final safety check through restart cancellation.
func (s *State) AcquireUpdateMediaGate(ctx context.Context) (func(), error) {
	releaseLaunch, err := acquireExclusiveGate(ctx, &s.mediaLaunchMu)
	if err != nil {
		return nil, err
	}
	releasePublish, err := acquireExclusiveGate(ctx, &s.activeMediaPublishMu)
	if err != nil {
		releaseLaunch()
		return nil, err
	}
	return func() {
		releasePublish()
		releaseLaunch()
	}, nil
}

func acquireExclusiveGate(ctx context.Context, gate *syncutil.RWMutex) (func(), error) {
	const retryInterval = 5 * time.Millisecond

	retry := time.NewTicker(retryInterval)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		// TryLock avoids registering a writer that would keep blocking new
		// readers after this request is canceled.
		if gate.TryLock() {
			return gate.Unlock, nil
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.C:
		}
	}
}

// AcquireLibrarySyncPass admits one Library sync pass. A pass reads and
// writes sync bookkeeping in the user database, which a restore replaces
// underneath it, so a pass holds the restore gate for as long as it runs and
// none starts while a restore runs or its restart is pending. The returned
// context is canceled when a restore begins: a pass can spend minutes on the
// network, far longer than a restore waits for the gate.
func (s *State) AcquireLibrarySyncPass(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.librarySyncHeld > 0 {
		s.mu.Unlock()
		return nil, nil, ErrRestoreInProgress
	}
	s.mu.Unlock()
	releaseRestore, err := s.TryAcquireRestoreAccess()
	if err != nil {
		return nil, nil, err
	}
	passCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.librarySyncHeld > 0 {
		s.mu.Unlock()
		cancel()
		releaseRestore()
		return nil, nil, ErrRestoreInProgress
	}
	if s.librarySyncPasses == nil {
		s.librarySyncPasses = make(map[uint64]context.CancelFunc)
	}
	s.librarySyncPassSeq++
	id := s.librarySyncPassSeq
	s.librarySyncPasses[id] = cancel
	s.mu.Unlock()
	return passCtx, func() {
		s.mu.Lock()
		delete(s.librarySyncPasses, id)
		s.mu.Unlock()
		cancel()
		releaseRestore()
	}, nil
}

// holdLibrarySync stops Library sync passes in flight and keeps new ones
// from starting until the returned function runs.
func (s *State) holdLibrarySync() func() {
	s.mu.Lock()
	s.librarySyncHeld++
	for _, cancel := range s.librarySyncPasses {
		cancel()
	}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.librarySyncHeld--
		s.mu.Unlock()
	}
}

func (s *State) BeginRestoreGate(ctx context.Context) (func(bool), error) {
	waitCtx, cancel := context.WithTimeout(ctx, restoreGateWait)
	defer cancel()

	releaseLibrarySync := s.holdLibrarySync()
	defer releaseLibrarySync()
	release, err := acquireExclusiveGate(waitCtx, &s.mediaRestoreMu)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, ErrRestoreGateBusy
	}

	s.mu.RLock()
	pendingRestart := s.restorePendingRestart
	s.mu.RUnlock()
	if pendingRestart {
		release()
		return nil, ErrRestoreRestartRequired
	}
	return func(success bool) {
		if success {
			s.mu.Lock()
			s.restorePendingRestart = true
			s.mu.Unlock()
		}
		release()
	}, nil
}

func (s *State) ActiveMedia() *models.ActiveMedia {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeMedia
}

func (s *State) BackgroundMedia() *models.ActiveMedia {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backgroundMedia
}

func (s *State) ActiveMediaReady() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeMedia != nil && s.activeMediaReady
}

func (s *State) ActiveMediaReadyGeneration() (uint64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.activeMedia == nil {
		return 0, false
	}
	return s.activeMediaReadyGen, true
}

// ActiveMediaReplacedSince reports whether the active media changed since gen
// was captured alongside hadMedia. It is how a caller that ran before_exit
// tells that the hook launched or stopped media itself: stopping after that
// would kill what the hook started rather than the media the caller set out
// to exit. With nothing active when gen was taken, before_exit is a no-op and
// there is nothing it could have replaced.
//
// The generation tracks media identity, not launches, so a before_exit script
// that relaunches media comparing equal to the outgoing media (ActiveMedia.Equal:
// same slot, system and slugified name) does not read as a replacement, and the
// caller's stop goes ahead. That is correct: media with the same content is the
// same media, so the caller is still stopping exactly what it asked to stop.
// Only a launch of something genuinely different needs protecting from the stop.
func (s *State) ActiveMediaReplacedSince(gen uint64, hadMedia bool) bool {
	if !hadMedia {
		return false
	}
	current, active := s.ActiveMediaReadyGeneration()
	return !active || current != gen
}

func (s *State) WaitForActiveMediaReady(ctx context.Context, expectedGen uint64) error {
	for {
		s.mu.RLock()
		if s.activeMedia == nil {
			s.mu.RUnlock()
			return ErrNoActiveMedia
		}
		if s.activeMediaReadyGen != expectedGen {
			s.mu.RUnlock()
			return ErrActiveMediaChanged
		}
		if s.activeMediaReady {
			s.mu.RUnlock()
			return nil
		}
		readyCh := s.activeMediaReadyCh
		s.mu.RUnlock()

		select {
		case <-readyCh:
			continue
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *State) MarkActiveMediaReady(gen uint64) {
	var readyCh chan struct{}

	s.mu.Lock()
	if s.activeMedia == nil || s.activeMediaReadyGen != gen || s.activeMediaReady {
		s.mu.Unlock()
		return
	}
	s.activeMediaReady = true
	readyCh = s.activeMediaReadyCh
	s.activeMediaReadyCh = nil
	s.mu.Unlock()

	close(readyCh)
}

func (s *State) SetActiveMedia(media *models.ActiveMedia) {
	s.publishActiveMedia(media, false)
}

// ClearActiveMediaIf clears the active media when cond holds for its current
// value, and reports whether it did. The check and the clear happen under one
// lock, so a publication that lands between them cannot be wiped by a stop
// that was meant for the media it replaced.
func (s *State) ClearActiveMediaIf(cond func(*models.ActiveMedia) bool) bool {
	return s.updateActiveMediaState(nil, cond)
}

func (s *State) publishActiveMedia(media *models.ActiveMedia, restoreAccessHeld bool) {
	if media != nil {
		if err := s.ctx.Err(); err != nil {
			log.Debug().Err(err).Msg("active media update rejected while service is stopping")
			return
		}

		// A launch publishes its own media with restore access held, and a
		// stop that overtook it is handled by the launch itself. Media turning
		// up any other way, from a tracker or watcher, may be the game a stop
		// landed too early to end.
		if !restoreAccessHeld && s.takeEarlyStopFor(media) {
			log.Info().Str("path", media.Path).Msg("game appeared after a stop meant for it, stopping it")
			s.abandonOvertakenLaunch(media)
			return
		}

		// Restore access comes first. The service takes these three locks in
		// one order everywhere — restore, then launch, then publish — and
		// taking them in any other order closes a cycle between this, a media
		// launch, and the updater's gate.
		if !restoreAccessHeld {
			release, err := s.TryAcquireRestoreAccess()
			if errors.Is(err, ErrRestoreInProgress) {
				s.backupCoordinator.CancelRestore()
				release, err = s.AcquireRestoreAccess()
			}
			if err != nil {
				log.Warn().Err(err).Msg("active media update rejected during backup restore")
				return
			}
			defer release()
		}

		// This gate is separate from mediaLaunchMu because normal launch code
		// already holds that lock when it publishes ActiveMedia. External
		// lifecycle trackers do not, so every publication takes this read side.
		s.activeMediaPublishMu.RLock()
		defer s.activeMediaPublishMu.RUnlock()
		if err := s.ctx.Err(); err != nil {
			log.Debug().Err(err).Msg("active media update rejected while service is stopping")
			return
		}
	}

	s.updateActiveMediaState(media, nil)
}

// updateActiveMediaState applies media as the new active media and reports
// whether the state changed. A non-nil cond is evaluated against the current
// media under the lock and vetoes the update when it returns false.
func (s *State) updateActiveMediaState(media *models.ActiveMedia, cond func(*models.ActiveMedia) bool) bool {
	return s.updateActiveMediaStateAs(media, cond, "")
}

// updateActiveMediaStateAs is updateActiveMediaState with the reason the media
// ends when the update clears it. A non-empty endReason takes the place of any
// recorded stop, and is chosen in the same critical section that clears the
// media, so a condition that fails leaves a recorded stop untouched.
func (s *State) updateActiveMediaStateAs(
	media *models.ActiveMedia, cond func(*models.ActiveMedia) bool, endReason string,
) bool {
	s.mu.Lock()

	// Read oldMedia inside lock to prevent race condition where another
	// goroutine modifies activeMedia between our read and lock acquisition
	oldMedia := s.activeMedia

	if cond != nil && !cond(oldMedia) {
		s.mu.Unlock()
		return false
	}

	if oldMedia == nil && media == nil {
		s.mu.Unlock()
		return false
	}

	// Capture hook references inside lock
	hook := s.onMediaStartHook
	stopHook := s.onMediaStopHook

	if media == nil {
		// media has stopped
		readyCh := s.activeMediaReadyCh
		endedGen := s.activeMediaReadyGen
		reason := s.takeStopReasonLocked(models.MediaStopReasonExited)
		if endReason != "" {
			reason = endReason
		}
		neverStarted := !s.activeMediaReady || s.neverStartedGen == endedGen
		observers := s.mediaObservers
		s.activeMedia = media
		s.activeMediaReady = false
		s.activeMediaReadyCh = nil
		s.activeMediaReadyGen++
		s.mu.Unlock()

		if readyCh != nil {
			close(readyCh)
		}

		// Send notifications outside lock to prevent deadlock
		stoppedParams := buildMediaStoppedParams(oldMedia, mediaslot.Primary)
		stoppedParams.Reason = reason
		notifications.MediaStopped(s.Notifications, &stoppedParams)
		s.notifyDisplayReaders(media)
		notifyMediaEnded(observers, oldMedia, mediaslot.Primary, reason, endedGen, neverStarted)
		// Run the hook synchronously (outside the lock) so callers observe its
		// effects before their next step — the launch path stops native audio and
		// then decides whether to pause background music, which must happen after
		// any auto-resume the hook performs.
		if stopHook != nil {
			stopHook()
		}
		return true
	}

	media.Slot = mediaslot.Primary
	applyTokenMetadata(media, &s.activeToken)
	if oldMedia == nil {
		// media has started
		s.activeMedia = media
		s.activeMediaReady = false
		s.activeMediaPublishedAt = time.Now()
		s.publishedSinceLaunch = true
		s.launchPublished = true
		s.activeMediaReadyGen++
		gen := s.activeMediaReadyGen
		s.activeMediaReadyCh = make(chan struct{})
		observers := s.mediaObservers
		s.mu.Unlock()

		// Send notifications outside lock to prevent deadlock
		notifications.MediaStarted(s.Notifications, models.MediaStartedParams{
			SystemID:   media.SystemID,
			SystemName: media.SystemName,
			MediaName:  media.Name,
			MediaPath:  media.Path,
			Slot:       mediaslot.Primary,
		})
		s.notifyDisplayReaders(media)
		notifyMediaStarted(observers, media, mediaslot.Primary, gen)

		// Execute OnMediaStart hook if set
		if hook != nil {
			go hook(media, gen)
		}
		return true
	}

	if !oldMedia.Equal(media) {
		// media has changed
		readyCh := s.activeMediaReadyCh
		endedGen := s.activeMediaReadyGen
		reason := s.takeStopReasonLocked(models.MediaStopReasonReplaced)
		observers := s.mediaObservers
		s.activeMedia = media
		s.activeMediaReady = false
		s.activeMediaPublishedAt = time.Now()
		s.publishedSinceLaunch = true
		s.launchPublished = true
		s.activeMediaReadyGen++
		gen := s.activeMediaReadyGen
		s.activeMediaReadyCh = make(chan struct{})
		s.mu.Unlock()

		if readyCh != nil {
			close(readyCh)
		}

		// Send notifications outside lock to prevent deadlock
		changedStoppedParams := buildMediaStoppedParams(oldMedia, mediaslot.Primary)
		changedStoppedParams.Reason = reason
		notifications.MediaStopped(s.Notifications, &changedStoppedParams)
		notifications.MediaStarted(s.Notifications, models.MediaStartedParams{
			SystemID:   media.SystemID,
			SystemName: media.SystemName,
			MediaName:  media.Name,
			MediaPath:  media.Path,
			Slot:       mediaslot.Primary,
		})
		s.notifyDisplayReaders(media)
		notifyMediaEnded(observers, oldMedia, mediaslot.Primary, reason, endedGen, false)
		notifyMediaStarted(observers, media, mediaslot.Primary, gen)

		// Execute OnMediaStart hook if set (new media started)
		if hook != nil {
			go hook(media, gen)
		}
		return true
	}

	// No changes
	s.mu.Unlock()
	return false
}

// applyTokenMetadata labels media with the name, description and cover the
// active token declares, such as an external drive's zaparoo.json. It applies
// only to media stored under the token's own root, or launched from the
// token's own MediaPrefix, so a drive whose script launches a game from the
// library cannot relabel that game.
func applyTokenMetadata(media *models.ActiveMedia, token *tokens.Token) {
	meta := token.Metadata
	if meta == nil || media.Path == "" {
		return
	}
	switch {
	case meta.MediaPrefix != "":
		if !strings.HasPrefix(media.Path, meta.MediaPrefix) {
			return
		}
	case token.PathRoot == "" || !helpers.PathHasPrefix(media.Path, token.PathRoot):
		return
	}
	imageRoot := meta.ImageRoot
	if imageRoot == "" {
		imageRoot = token.PathRoot
	}
	if meta.Name != "" && meta.Name != media.Name {
		media.LaunchedName = media.Name
		media.Name = meta.Name
	}
	media.Description = meta.Description
	media.ImagePath = meta.ImagePath
	if meta.ImagePath != "" {
		media.ImageRoot = imageRoot
	}
}

// SetBackgroundMedia sets the background-slot media. Clearing it with nil is
// a Core-initiated stop; ClearBackgroundMedia says why when it is not.
func (s *State) SetBackgroundMedia(media *models.ActiveMedia) {
	s.applyBackgroundMedia(media, models.MediaStopReasonStopped, nil)
}

// ClearBackgroundMedia clears the background-slot media and reports reason,
// one of the models.MediaStopReason values, to clients and media observers.
func (s *State) ClearBackgroundMedia(reason string) {
	s.applyBackgroundMedia(nil, reason, nil)
}

// ClearBackgroundMediaIf clears the background-slot media with reason when
// owns holds for the media currently there, and reports whether it did. The
// check and the clear are one step, so media that took the slot meanwhile is
// left alone.
func (s *State) ClearBackgroundMediaIf(owns func(*models.ActiveMedia) bool, reason string) bool {
	return s.applyBackgroundMedia(nil, reason, owns)
}

// applyBackgroundMedia sets or clears the background slot. A non-nil owns
// vetoes a clear when it returns false for the current media.
func (s *State) applyBackgroundMedia(
	media *models.ActiveMedia, clearReason string, owns func(*models.ActiveMedia) bool,
) bool {
	s.mu.Lock()
	oldMedia := s.backgroundMedia
	if oldMedia == nil && media == nil {
		s.mu.Unlock()
		return false
	}
	if owns != nil && !owns(oldMedia) {
		s.mu.Unlock()
		return false
	}
	observers := s.mediaObservers

	if media == nil {
		s.backgroundMedia = nil
		s.mu.Unlock()
		stoppedParams := buildMediaStoppedParams(oldMedia, mediaslot.Background)
		stoppedParams.Reason = clearReason
		notifications.MediaStopped(s.Notifications, &stoppedParams)
		notifyMediaEnded(observers, oldMedia, mediaslot.Background, clearReason, 0, false)
		return true
	}

	media.Slot = mediaslot.Background
	if oldMedia == nil {
		s.backgroundMedia = media
		s.mu.Unlock()
		notifications.MediaStarted(s.Notifications, models.MediaStartedParams{
			SystemID:   media.SystemID,
			SystemName: media.SystemName,
			MediaName:  media.Name,
			MediaPath:  media.Path,
			Slot:       mediaslot.Background,
		})
		notifyMediaStarted(observers, media, mediaslot.Background, 0)
		return true
	}

	// Background tracks are told apart by path: two tracks with the same
	// title in different albums are different tracks.
	if oldMedia.Path != media.Path || !oldMedia.Equal(media) {
		s.backgroundMedia = media
		s.mu.Unlock()
		stoppedParams := buildMediaStoppedParams(oldMedia, mediaslot.Background)
		stoppedParams.Reason = models.MediaStopReasonReplaced
		notifications.MediaStopped(s.Notifications, &stoppedParams)
		notifications.MediaStarted(s.Notifications, models.MediaStartedParams{
			SystemID:   media.SystemID,
			SystemName: media.SystemName,
			MediaName:  media.Name,
			MediaPath:  media.Path,
			Slot:       mediaslot.Background,
		})
		notifyMediaEnded(observers, oldMedia, mediaslot.Background, models.MediaStopReasonReplaced, 0, false)
		notifyMediaStarted(observers, media, mediaslot.Background, 0)
		return true
	}

	s.mu.Unlock()
	return false
}

func buildMediaStoppedParams(media *models.ActiveMedia, slot string) models.MediaStoppedParams {
	elapsed := max(0, int(time.Since(media.Started).Seconds()))
	return models.MediaStoppedParams{
		SystemID:   media.SystemID,
		SystemName: media.SystemName,
		MediaName:  media.Name,
		MediaPath:  media.Path,
		LauncherID: media.LauncherID,
		Slot:       slot,
		Elapsed:    elapsed,
	}
}

// notifyDisplayReaders calls OnMediaChange for all readers with display capability.
// This method acquires a read lock to copy the readers list, then releases the lock
// before making external calls to prevent deadlocks.
//
// Note: Because we release the lock before calling OnMediaChange, a reader could be
// closed by RemoveReader concurrently. We use defer/recover to handle any panics
// from calling methods on closed readers.
func (s *State) notifyDisplayReaders(media *models.ActiveMedia) {
	// Copy readers list inside lock to avoid holding lock during external calls
	s.mu.RLock()
	readersToNotify := make([]readers.Reader, 0, len(s.readers))
	for _, r := range s.readers {
		if r != nil {
			readersToNotify = append(readersToNotify, r)
		}
	}
	s.mu.RUnlock()

	// Call OnMediaChange outside lock to prevent deadlock
	for _, reader := range readersToNotify {
		s.safeNotifyReader(reader, media)
	}
}

// safeNotifyReader calls OnMediaChange on a reader with panic recovery, in
// case the reader is closed concurrently by RemoveReader. The built-in readers
// are close-safe; the recover guards against one that is not.
func (*State) safeNotifyReader(reader readers.Reader, media *models.ActiveMedia) {
	// Skip readers that are already disconnected (fast path)
	if !reader.Connected() {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			log.Error().Interface("panic", r).Msg("panic in reader OnMediaChange (reader may have been closed)")
		}
	}()

	capabilities := reader.Capabilities()
	hasDisplayCapability := false
	for _, cap := range capabilities {
		if cap == readers.CapabilityDisplay {
			hasDisplayCapability = true
			break
		}
	}

	if hasDisplayCapability {
		if err := reader.OnMediaChange(media); err != nil {
			log.Warn().Err(err).Msg("failed to notify display reader of media change")
		}
	}
}

func (s *State) GetContext() context.Context {
	return s.ctx
}

// SetKiosk attaches the device's kiosk lock. It is set once at startup.
func (s *State) SetKiosk(k *kiosk.Service) {
	s.kiosk.Store(k)
}

// Kiosk returns the device's kiosk lock. It is nil-safe at both ends: a nil
// State, or one never given a lock, returns a nil service, whose queries
// all report the lock as off.
func (s *State) Kiosk() *kiosk.Service {
	if s == nil {
		return nil
	}
	return s.kiosk.Load()
}

func (s *State) LauncherManager() *LauncherManager {
	return s.launcherManager
}

func (s *State) BootUUID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bootUUID
}

// SetDeviceMonitor sets the device status monitor. Called during service
// startup, before the API accepts requests.
func (s *State) SetDeviceMonitor(monitor *device.Monitor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deviceMonitor = monitor
}

// DeviceMonitor returns the device status monitor, or nil when the service
// was started without one.
func (s *State) DeviceMonitor() *device.Monitor {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.deviceMonitor
}

// SetInbox sets the inbox service. Called during service startup after database is ready.
func (s *State) SetInbox(svc *inbox.Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inbox = svc
}

// Inbox returns the inbox service for adding system notifications.
func (s *State) Inbox() *inbox.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inbox
}

// LibrarySyncSignals are the functions the Library sync scheduler installs
// so the rest of the service can ask it for a pass.
type LibrarySyncSignals struct {
	// SettingChanged runs every Library sync pass soon.
	SettingChanged func()
	// StateChanged pushes personal state soon, after a local edit.
	StateChanged func()
	// DecksChanged pushes decks soon, after a local edit.
	DecksChanged func()
	// DecksAccessed pulls decks when the last pull is stale, for a client
	// listing them.
	DecksAccessed func()
	// RefreshDeck asks for a background pull of decks as one opens, when the
	// last pull is stale. It returns at once.
	RefreshDeck func(ctx context.Context, deckID string)
	// Hint passes on a change hint from the account: which kinds of library
	// data moved (state, decks) and the revision of the write.
	Hint func(kinds []string, revision int64)
	// PipeState reports whether the wait that delivers hints is held.
	PipeState func(connected bool)
}

// SetLibrarySyncSignals installs the Library sync scheduler's signals.
func (s *State) SetLibrarySyncSignals(signals LibrarySyncSignals) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.librarySyncSignals = signals
}

func (s *State) librarySync() LibrarySyncSignals {
	if s == nil {
		return LibrarySyncSignals{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.librarySyncSignals
}

// RequestLibrarySync asks for every Library sync pass soon, for example after
// the setting changed. It does nothing before the scheduler starts.
func (s *State) RequestLibrarySync() {
	if signal := s.librarySync().SettingChanged; signal != nil {
		signal()
	}
}

// NotifyLibraryStateChanged tells Library sync that a favorite, reaction or
// play-later flag changed on this device.
func (s *State) NotifyLibraryStateChanged() {
	if signal := s.librarySync().StateChanged; signal != nil {
		signal()
	}
}

// NotifyLibraryDecksChanged tells Library sync that a deck changed on this
// device.
func (s *State) NotifyLibraryDecksChanged() {
	if signal := s.librarySync().DecksChanged; signal != nil {
		signal()
	}
}

// NotifyLibraryDecksAccessed tells Library sync that a client is looking at
// decks.
func (s *State) NotifyLibraryDecksAccessed() {
	if signal := s.librarySync().DecksAccessed; signal != nil {
		signal()
	}
}

// RefreshLibraryDeck asks Library sync for a background pull as an owned
// deck opens. It returns at once.
func (s *State) RefreshLibraryDeck(ctx context.Context, deckID string) {
	if refresh := s.librarySync().RefreshDeck; refresh != nil {
		refresh(ctx, deckID)
	}
}

// NotifyLibraryHint passes a change hint from the account to Library sync.
func (s *State) NotifyLibraryHint(kinds []string, revision int64) {
	if hint := s.librarySync().Hint; hint != nil {
		hint(kinds, revision)
	}
}

// SetLibraryPipeState tells Library sync whether the wait that delivers
// change hints is held.
func (s *State) SetLibraryPipeState(connected bool) {
	if pipe := s.librarySync().PipeState; pipe != nil {
		pipe(connected)
	}
}

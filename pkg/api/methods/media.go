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

package methods

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/internal/apidiag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scummvmnames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/memrelease"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	inboxservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	zapscriptcmd "github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

const defaultMaxResults = 100

const (
	preparingMediaDatabaseUpdateDisplay       = "Preparing media database update"
	preparingResumeMediaDatabaseUpdateDisplay = "Preparing to resume media database update"
	preparingDatabaseOptimizationDisplay      = "Preparing database optimization"
	recoveringMediaDatabaseDisplay            = "Recovering media database"
	mediaDatabaseRecoveryRequiredDisplay      = "Media database recovery required"
	preparingMediaScrapeDisplay               = "Preparing media scrape"
)

// tagsPerCategoryLimit caps the number of tags returned per type in media.tags
// responses. Tags are sorted by usage count (most popular first) before capping,
// so long-tail categories like credit: don't flood the response.
const tagsPerCategoryLimit = 100

// progressNotificationInterval is the minimum gap between progress
// notifications that change nothing a client displays as a step.
const progressNotificationInterval = 250 * time.Millisecond

// progressThrottle rate-limits progress notifications. A notification whose
// visible key changed (phase, system, step) or that is final is always sent;
// otherwise at most one is sent per interval.
type progressThrottle struct {
	lastTime time.Time
	lastKey  string
	hasLast  bool
}

func (p *progressThrottle) allow(key string, final bool, now time.Time, interval time.Duration) bool {
	changed := !p.hasLast || key != p.lastKey
	if !final && !changed && now.Sub(p.lastTime) < interval {
		return false
	}
	p.lastTime = now
	p.lastKey = key
	p.hasLast = true
	return true
}

type indexingNotificationState struct {
	throttle progressThrottle
}

// capTagsByCategory returns at most limit tags per type, sorted by count desc
// then tag asc within each group. Long-tail types (credit, publisher, etc.)
// are capped at limit; taxonomy types (region, year, lang, etc.) are returned
// in full.
func compareTagsByUse(a, b database.TagInfo) int {
	if c := cmp.Compare(b.Count, a.Count); c != 0 {
		return c
	}
	return cmp.Compare(a.Tag, b.Tag)
}

func capTagsByCategory(tagList []database.TagInfo, limit int) []database.TagInfo {
	grouped := make(map[string][]database.TagInfo)
	typeOrder := make([]string, 0, 8)
	for _, t := range tagList {
		if _, exists := grouped[t.Type]; !exists {
			typeOrder = append(typeOrder, t.Type)
		}
		grouped[t.Type] = append(grouped[t.Type], t)
	}

	result := make([]database.TagInfo, 0, len(tagList))
	for _, typ := range typeOrder {
		group := grouped[typ]
		// The cached lists arrive in this order already; checking is linear.
		if !slices.IsSortedFunc(group, compareTagsByUse) {
			slices.SortFunc(group, compareTagsByUse)
		}
		if isCappedTagType(typ) && len(group) > limit {
			group = group[:limit]
		}
		result = append(result, group...)
	}
	return result
}

// searchSem limits concurrent media.search requests to 3 to avoid saturating
// SQLite with long-running LIKE queries. Additional callers block until a slot
// opens or their request context is cancelled.
var searchSem = make(chan struct{}, 3)

func resolveSystem(id string, fuzzyMatch bool) (*systemdefs.System, error) {
	if fuzzyMatch {
		sys, err := systemdefs.LookupSystem(id)
		if err != nil {
			return nil, fmt.Errorf("error looking up system %q: %w", id, err)
		}
		return sys, nil
	}
	sys, err := systemdefs.GetSystem(id)
	if err != nil {
		return nil, fmt.Errorf("error getting system %q: %w", id, err)
	}
	return sys, nil
}

// resolveSystems resolves a list of system ID strings to canonical System
// values. Handles fuzzy matching, deduplication, and falls back to AllSystems
// when the input list is nil or empty.
func resolveSystems(ids []string, fuzzy bool) ([]systemdefs.System, error) {
	if len(ids) == 0 {
		return systemdefs.AllSystems(), nil
	}
	seen := make(map[string]bool, len(ids))
	systems := make([]systemdefs.System, 0, len(ids))
	for _, id := range ids {
		sys, err := resolveSystem(id, fuzzy)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryNotFound, "invalid system ID %s: %w", id, err)
		}
		if seen[sys.ID] {
			continue
		}
		seen[sys.ID] = true
		systems = append(systems, *sys)
	}
	return systems, nil
}

const sortedSearchCursorVersion = 2

type cursorData struct {
	IncludeHidden       *bool  `json:"includeHidden,omitempty"`
	SortValue           string `json:"sortValue,omitempty"`
	Sort                string `json:"sort,omitempty"`
	PreferencesRevision string `json:"preferencesRevision,omitempty"`
	Version             int    `json:"version,omitempty"`
	LastID              int64  `json:"lastId"`
}

func encodeMediaSearchCursorData(data cursorData) (string, error) {
	bytes, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("failed to marshal cursor data: %w", err)
	}
	return base64.StdEncoding.EncodeToString(bytes), nil
}

func encodeCursor(lastID int64) (string, error) {
	return encodeMediaSearchCursorData(cursorData{LastID: lastID})
}

// encodeSearchCursor stamps the visibility a search page ran under. History
// pagination uses encodeCursor instead: history keeps hidden entries, so its
// result set does not move when a preference changes.
func encodeSearchCursor(lastID int64, visibility searchVisibility) (string, error) {
	return encodeMediaSearchCursorData(cursorData{
		LastID:              lastID,
		IncludeHidden:       &visibility.IncludeHidden,
		PreferencesRevision: visibility.Revision,
	})
}

func encodeSortedSearchCursor(
	result *database.SearchResultWithCursor, sortOrder string, visibility searchVisibility,
) (string, error) {
	return encodeMediaSearchCursorData(cursorData{
		Version:             sortedSearchCursorVersion,
		Sort:                sortOrder,
		SortValue:           result.SortValue,
		LastID:              result.MediaID,
		IncludeHidden:       &visibility.IncludeHidden,
		PreferencesRevision: visibility.Revision,
	})
}

func decodeCursorData(cursor string) (*cursorData, error) {
	if cursor == "" {
		return nil, nil //nolint:nilnil // empty cursor is valid and should return nil
	}

	bytes, err := base64.StdEncoding.DecodeString(cursor)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid cursor format: %w", err)
	}

	var data cursorData
	if err = json.Unmarshal(bytes, &data); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid cursor data: %w", err)
	}
	return &data, nil
}

func decodeCursor(cursor string) (*int64, error) {
	data, err := decodeCursorData(cursor)
	if err != nil || data == nil {
		return nil, err
	}
	if data.Version != 0 || data.Sort != "" || data.SortValue != "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "cursor requires matching search sort")
	}
	return &data.LastID, nil
}

func decodeMediaSearchCursor(
	cursor string,
	sortOrder string,
) (*int64, *database.SearchCursor, error) {
	if sortOrder == "" {
		legacy, err := decodeCursor(cursor)
		return legacy, nil, err
	}

	data, err := decodeCursorData(cursor)
	if err != nil || data == nil {
		return nil, nil, err
	}
	if data.Version != sortedSearchCursorVersion || data.Sort != sortOrder {
		return nil, nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
			"cursor does not match search sort %q", sortOrder)
	}
	return nil, &database.SearchCursor{
		SortValue: data.SortValue,
		Sort:      data.Sort,
		LastID:    data.LastID,
	}, nil
}

type indexingStatusVals struct {
	currentDesc    string
	scanPath       string
	totalSteps     int
	currentStep    int
	totalFiles     int
	scannedEntries int
	indexing       bool
	finished       bool
}

type indexingStatus struct {
	cancelFunc     context.CancelFunc
	currentDesc    string
	scanPath       string
	totalSteps     int
	currentStep    int
	totalFiles     int
	scannedEntries int
	mu             syncutil.RWMutex
	indexing       bool
	// finished marks a run that has completed and announced it, while it
	// still holds indexing until optimization takes over.
	finished bool
}

func (s *indexingNotificationState) shouldSend(
	status *mediascanner.IndexStatus,
	now time.Time,
	interval time.Duration,
) bool {
	key := fmt.Sprintf("%s\x00%s\x00%d", status.Phase, status.SystemID, status.Step)
	isFinalStep := status.Total > 0 && status.Step == status.Total
	return s.throttle.allow(key, isFinalStep, now, interval)
}

// scrapingNotificationState throttles media.scraping the same way: state,
// system, step, pause and throttle changes, errors and the final update are
// always sent; per-item progress is sent at most once per interval.
type scrapingNotificationState struct {
	throttle progressThrottle
}

func (s *scrapingNotificationState) shouldSend(
	status *models.ScrapingStatusResponse, now time.Time, interval time.Duration,
) bool {
	step := -1
	if status.CurrentStep != nil {
		step = *status.CurrentStep
	}
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%t\x00%t\x00%t",
		status.State, status.SystemID, step, status.Scraping, status.Paused, status.Throttled)
	// A system's last item is sent so its progress visibly completes.
	final := status.Done || status.Error != "" || (status.Total > 0 && status.Processed >= status.Total)
	return s.throttle.allow(key, final, now, interval)
}

func (s *indexingStatus) get() indexingStatusVals {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return indexingStatusVals{
		indexing:       s.indexing,
		totalSteps:     s.totalSteps,
		currentStep:    s.currentStep,
		currentDesc:    s.currentDesc,
		totalFiles:     s.totalFiles,
		scannedEntries: s.scannedEntries,
		scanPath:       s.scanPath,
		finished:       s.finished,
	}
}

func (s *indexingStatus) startIfNotRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexing {
		return false
	}
	s.indexing = true
	s.finished = false
	s.totalSteps = 0
	s.currentStep = 0
	s.currentDesc = ""
	s.totalFiles = 0
	s.scannedEntries = 0
	s.scanPath = ""
	return true
}

func (s *indexingStatus) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexing = false
	s.finished = false
	s.totalSteps = 0
	s.currentStep = 0
	s.currentDesc = ""
	s.totalFiles = 0
	s.scannedEntries = 0
	s.scanPath = ""
	s.cancelFunc = nil
}

// ClearIndexingStatus clears the global indexing status - used for testing
func ClearIndexingStatus() {
	statusInstance.clear()
}

// SetIndexingForTest marks indexing as in progress - used for testing.
func SetIndexingForTest() {
	statusInstance.startIfNotRunning()
}

// IsIndexing reports whether media indexing is currently in progress.
func IsIndexing() bool {
	return statusInstance.get().indexing
}

// CancelIndexing cancels the currently running indexing operation - used for testing
func CancelIndexing() bool {
	return statusInstance.cancel()
}

func (s *indexingStatus) set(vals indexingStatusVals) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexing = vals.indexing
	s.totalSteps = vals.totalSteps
	s.currentStep = vals.currentStep
	s.currentDesc = vals.currentDesc
	s.totalFiles = vals.totalFiles
	s.scannedEntries = vals.scannedEntries
	s.scanPath = vals.scanPath
	s.finished = vals.finished
}

func (s *indexingStatus) setCancelFunc(cancelFunc context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelFunc = cancelFunc
}

func (s *indexingStatus) cancel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelFunc != nil && s.indexing && !s.finished {
		s.cancelFunc()
		s.indexing = false // Set indexing to false after canceling
		return true
	}
	return false
}

func (s *indexingStatus) isRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.indexing
}

func (s *indexingStatus) setRunning(running bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexing = running
}

// markFinished records that the run completed. Clients are told indexing
// stopped before optimization takes over, so status reads must agree from
// then on even though the run still holds indexing.
func (s *indexingStatus) markFinished() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = true
}

func (s *indexingStatus) getCancelFunc() context.CancelFunc {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cancelFunc
}

func newIndexingStatus() *indexingStatus {
	return &indexingStatus{}
}

var statusInstance = newIndexingStatus()

// setScanProgress reports the folder scan while one is reading.
func setScanProgress(resp *models.IndexingStatusResponse, entries int, path string) {
	if entries <= 0 {
		return
	}
	resp.Scan = &models.IndexingScanResponse{Entries: entries, Path: path}
}

// runningIndexStatus is the full status of a running index: its progress and
// whether the media database already holds usable data.
func runningIndexStatus(
	status indexingStatusVals, mediaDB database.MediaDBI, paused, throttled bool,
) models.IndexingStatusResponse {
	systemsCompleted := max(status.currentStep-1, 0)
	systemsTotal := max(status.totalSteps-1, 0)
	resp := models.IndexingStatusResponse{
		Exists:             mediaDBHasUsableData(mediaDB),
		Indexing:           true,
		Paused:             paused,
		Throttled:          throttled,
		TotalSteps:         &status.totalSteps,
		CurrentStep:        &status.currentStep,
		CurrentStepDisplay: &status.currentDesc,
		TotalFiles:         &status.totalFiles,
		SystemsCompleted:   &systemsCompleted,
		SystemsTotal:       &systemsTotal,
	}
	setScanProgress(&resp, status.scannedEntries, status.scanPath)
	return resp
}

// PublishIndexPauseStatus tells clients the running index was paused,
// throttled or resumed. Clients replace their whole status with each
// notification, so it carries the full status, not just the pause flags.
func PublishIndexPauseStatus(ns chan<- models.Notification, mediaDB database.MediaDBI, paused, throttled bool) {
	resp := runningIndexStatus(statusInstance.get(), mediaDB, paused, throttled)
	notifications.MediaIndexing(ns, &resp)
}

// indexingInbox receives messages about indexing that the user should act on.
// The service sets it once the inbox exists; indexing runs without it in tests.
var indexingInbox atomic.Pointer[inboxservice.Service]

// SetIndexingInbox sets the inbox indexing reports to.
func SetIndexingInbox(inbox *inboxservice.Service) {
	indexingInbox.Store(inbox)
}

// reportStalledScan tells the user a system's folder scan has slowed to a
// crawl, naming the folder so it can be excluded. Without it a stalled scan
// looks like the whole device misbehaving.
func reportStalledScan(system, folder string, entries int) {
	inbox := indexingInbox.Load()
	if inbox == nil {
		return
	}
	body := fmt.Sprintf("Indexing %s has read only %d files and folders in over five minutes. "+
		"The folder being read when this was noticed is:\n%s\n\n"+
		"Indexing is still running. If this folder should not be indexed, put an empty file named "+
		".zaparooignore in it and index again.", system, entries, folder)
	if err := inbox.Add("Media indexing is running very slowly",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryMediaIndexScanStalled),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about a stalled media scan")
	}
}

func activeMediaPausesMediaWork(media *models.ActiveMedia) bool {
	if media == nil {
		return false
	}
	slot, err := mediaslot.Normalize(media.Slot)
	if err != nil {
		log.Warn().Err(err).Str("slot", media.Slot).Msg("active media has invalid slot; pausing media work")
		return true
	}
	return slot == mediaslot.Primary
}

func syncMediaWorkPauserWithActiveMedia(cfg *config.Instance, media *models.ActiveMedia, pauser *syncutil.Pauser) {
	if pauser == nil {
		return
	}
	if activeMediaPausesMediaWork(media) {
		policy := config.MediaPausePolicy{Mode: config.IndexDuringMediaThrottle, Level: syncutil.ThrottleLight}
		if cfg != nil {
			systemID := ""
			if media != nil {
				systemID = media.SystemID
			}
			policy = cfg.ResolveMediaPausePolicy(systemID)
		}
		if policy.Mode == config.IndexDuringMediaPause {
			pauser.Pause()
		} else {
			pauser.Throttle(policy.Level)
		}
		return
	}
	pauser.Resume()
}

func ptrString(value string) *string {
	return &value
}

func isPersistentMediaWorkStatus(status string) bool {
	return status == mediadb.IndexingStatusRunning || status == mediadb.IndexingStatusPending
}

// mediaDBHasUsableData reports whether the media database holds queryable
// data right now: a completed prior index, or at least one system committed
// by an in-progress one. Drives the Exists field so clients can serve
// partial results mid-index instead of treating the database as absent.
func mediaDBHasUsableData(mediaDB database.MediaDBI) bool {
	if mediaDB == nil {
		return false
	}
	if lastGenerated, err := mediaDB.GetLastGenerated(); err == nil && !lastGenerated.IsZero() {
		return true
	}
	hasMedia, err := mediaDB.HasAnyMedia()
	return err == nil && hasMedia
}

func notifyMediaIndexingStopped(ns chan<- models.Notification, mediaDB database.MediaDBI) {
	notifications.MediaIndexing(ns, WithMediaCounts(&models.IndexingStatusResponse{
		Exists:   mediaDBHasUsableData(mediaDB),
		Indexing: false,
	}, mediaDB))
}

// indexingFailedStatus is the final status of an indexing run that failed,
// carrying the reason so a client can show it.
func indexingFailedStatus(mediaDB database.MediaDBI, total int, err error) *models.IndexingStatusResponse {
	return WithMediaCounts(&models.IndexingStatusResponse{
		Exists:     mediaDBHasUsableData(mediaDB),
		Indexing:   false,
		TotalFiles: &total,
		Error:      err.Error(),
	}, mediaDB)
}

// WithMediaCounts adds the library size to a settled (not indexing) status.
// Clients replace their whole status with each notification, and the counts
// are otherwise only in the media query, so a notification without them makes
// a client forget how many titles the library holds. The counts are read from
// stored values, so this is cheap enough for every notification.
func WithMediaCounts(resp *models.IndexingStatusResponse, mediaDB database.MediaDBI) *models.IndexingStatusResponse {
	resp.Queued = mediaWork.indexQueued()
	if resp.Indexing || !resp.Exists || mediaDB == nil {
		return resp
	}
	if total, err := mediaDB.GetTotalMediaCount(); err != nil {
		log.Warn().Err(err).Msg("failed to get total media count for notification")
	} else {
		resp.TotalMedia = &total
	}
	if missing, err := mediaDB.GetMissingMediaCount(); err != nil {
		log.Warn().Err(err).Msg("failed to get missing media count for notification")
	} else {
		resp.MissingMedia = &missing
	}
	return resp
}

// invalidateIndexedThumbnails forgets resolved thumbnails for the indexed
// systems once an index completes, since an index can move media to new rows.
// Cached thumbnail files stay: they are named after their source image.
func invalidateIndexedThumbnails(systems []systemdefs.System, rebuild bool) {
	if rebuild || len(systems) == 0 {
		InvalidateMediaThumbMemo()
		return
	}
	requested := make(map[string]struct{}, len(systems))
	for _, system := range systems {
		requested[system.ID] = struct{}{}
	}
	allSystems := systemdefs.AllSystems()
	if len(requested) >= len(allSystems) {
		allRequested := true
		for _, system := range allSystems {
			if _, ok := requested[system.ID]; !ok {
				allRequested = false
				break
			}
		}
		if allRequested {
			InvalidateMediaThumbMemo()
			return
		}
	}
	systemIDs := make([]string, 0, len(requested))
	for systemID := range requested {
		systemIDs = append(systemIDs, systemID)
	}
	InvalidateMediaThumbMemoSystems(systemIDs)
}

var mediaIndexGeneration atomic.Uint64

// MediaIndexGeneration changes each time an index completes.
func MediaIndexGeneration() uint64 { return mediaIndexGeneration.Load() }

func GenerateMediaDB(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	ns chan<- models.Notification,
	systems []systemdefs.System,
	db *database.Database,
	pauser *syncutil.Pauser,
) error {
	return startMediaDBGeneration(ctx, pl, cfg, ns, systems, db, pauser, false, nil)
}

// GenerateMediaDBRebuild is GenerateMediaDB with a fresh start: the media
// database file is discarded and recreated before indexing, so everything —
// including scraped metadata — is rebuilt from scratch. User data (favourites,
// launcher overrides) lives in UserDB and is re-applied after indexing.
func GenerateMediaDBRebuild(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	ns chan<- models.Notification,
	systems []systemdefs.System,
	db *database.Database,
	pauser *syncutil.Pauser,
) error {
	return startMediaDBGeneration(ctx, pl, cfg, ns, systems, db, pauser, true, nil)
}

// GenerateMediaDBWithLease starts indexing with ownership atomically handed off
// by another MediaDB operation, such as corruption recovery.
func GenerateMediaDBWithLease(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	ns chan<- models.Notification,
	systems []systemdefs.System,
	db *database.Database,
	pauser *syncutil.Pauser,
	lease *database.MediaWriteLease,
) error {
	return startMediaDBGeneration(ctx, pl, cfg, ns, systems, db, pauser, false, lease)
}

// releaseMediaJobMemory drops what an index or scrape run loaded for itself
// and hands the freed memory back to the OS.
func releaseMediaJobMemory(reason string) {
	arcadenames.Release()
	scummvmnames.Release()
	memrelease.Release(reason)
}

func startPostIndexOptimization(
	mediaDB database.MediaDBI,
	lease *database.MediaWriteLease,
	statusCallback func(optimizing bool),
	pauser *syncutil.Pauser,
) error {
	coordinator, err := database.GetMediaDBWriteCoordinator(mediaDB)
	if err != nil {
		return fmt.Errorf("get media database write coordinator for optimization handoff: %w", err)
	}
	if err := lease.Handoff(database.MediaWriteOperationOptimization); err != nil {
		return fmt.Errorf("handoff indexing to optimization: %w", err)
	}

	// Track wrapper before starting goroutine so Close cannot return before
	// RunBackgroundOptimizationWithLease registers its internal work.
	mediaDB.TrackBackgroundOperation()
	go func() {
		defer mediaDB.BackgroundOperationDone()
		// Runs last, on every path out. Indexing and optimizing are the
		// largest allocations Core makes, and the name catalogs indexing
		// loaded are not read again until the next index or scrape.
		defer releaseMediaJobMemory("post-index optimization")
		// The lease is free on every path out of here, so whatever waited for
		// the index and its optimization can start.
		defer mediaWork.wake()
		// An index that changed nothing leaves the optimization status at
		// completed instead of queueing a pass: everything the pass rebuilds
		// is still current.
		if status, statusErr := mediaDB.GetOptimizationStatus(); statusErr == nil &&
			status == mediadb.IndexingStatusCompleted {
			log.Debug().Msg("post-index background optimization not needed")
			lease.Release()
			if statusCallback != nil {
				statusCallback(false)
			}
			return
		}
		if err := coordinator.RunBackgroundOptimizationWithLease(statusCallback, pauser, lease); err != nil {
			if database.IsOptimizationCanceled(err) {
				log.Debug().Err(err).Msg("post-index background optimization canceled")
			} else {
				log.WithLevel(database.StorageFailureLevel(err)).Err(err).
					Msg("post-index background optimization failed")
			}
		}
	}()
	return nil
}

func startMediaDBGeneration(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	ns chan<- models.Notification,
	systems []systemdefs.System,
	db *database.Database,
	pauser *syncutil.Pauser,
	rebuild bool,
	lease *database.MediaWriteLease,
) error {
	var err error
	if lease == nil {
		lease, err = startIndexing(db.MediaDB)
		if err != nil {
			return err
		}
	} else {
		if !lease.ValidFor(database.MediaWriteOperationIndexing) {
			return database.ErrMediaWriteLease
		}
		if !statusInstance.startIfNotRunning() {
			lease.Release()
			return mediaBusyError("indexing already in progress", nil)
		}
	}
	leaseOwned := true
	defer func() {
		if leaseOwned {
			lease.Release()
		}
	}()

	notifications.MediaIndexing(ns, &models.IndexingStatusResponse{
		Exists:             mediaDBHasUsableData(db.MediaDB),
		Indexing:           true,
		Paused:             pauser != nil && pauser.IsPaused(),
		Throttled:          pauser != nil && pauser.IsThrottled(),
		CurrentStepDisplay: ptrString(preparingMediaDatabaseUpdateDisplay),
	})

	// Also prevent indexing if optimization is actively running in this process.
	// A persisted "running" optimization without the process-local flag means the
	// previous optimization was interrupted before this boot; don't let that stale
	// state block resuming an interrupted index.
	optimizationStatus, err := db.MediaDB.GetOptimizationStatus()
	switch {
	case err != nil:
		statusInstance.clear()
		notifyMediaIndexingStopped(ns, db.MediaDB)
		return fmt.Errorf("failed to get optimization status during indexing check: %w", err)
	case db.MediaDB.IsOptimizing():
		statusInstance.clear()
		notifyMediaIndexingStopped(ns, db.MediaDB)
		return mediaBusyError("database optimization in progress", nil)
	case optimizationStatus == mediadb.IndexingStatusRunning:
		log.Info().Msg("persisted optimization was interrupted; allowing media indexing to start")
	}

	// Check available disk space before starting indexing
	dbDir := filepath.Dir(db.MediaDB.GetDBPath())
	freeBytes, err := helpers.FreeDiskSpace(dbDir)
	if err != nil {
		log.Warn().Err(err).Msg("unable to check free disk space before indexing")
	} else if freeBytes < config.MinFreeDiskBytes {
		statusInstance.clear()
		notifyMediaIndexingStopped(ns, db.MediaDB)
		freeMB := freeBytes / (1024 * 1024)
		needMB := config.MinFreeDiskBytes / (1024 * 1024)
		return models.ClientErrf(models.ErrorCategoryExecutionFailed,
			"insufficient disk space for indexing: %d MB free, need at least %d MB", freeMB, needMB,
		)
	}

	startTime := time.Now()

	// Create cancellable context for indexing
	indexCtx, cancelFunc := context.WithCancel(ctx)
	statusInstance.setCancelFunc(cancelFunc)

	log.Info().Msg("generating media db")

	db.MediaDB.TrackBackgroundOperation()
	leaseOwned = false
	go func() {
		leaseTransferred := false
		defer func() {
			if !leaseTransferred {
				lease.Release()
				mediaWork.wake()
			}
		}()
		defer db.MediaDB.BackgroundOperationDone()
		defer debug.FreeOSMemory()

		// Lowest CPU/IO priority for the whole index run; the locked thread
		// dies with this goroutine so the change never leaks.
		bgpriority.Apply()

		// Widen the connection pool for the duration: the indexing writer
		// holds a connection near-continuously, and foreground search +
		// browse must not queue behind each other on the single remainder.
		//
		// The restore is released explicitly before optimization is handed off
		// (see releaseConnBoost below); this defer only covers the paths that
		// return before reaching that point. Leaving it to the defer alone
		// raced optimization's own boost and broke it on three consecutive
		// device runs — see #1279 and releaseConnBoost's comment.
		connBoostReleased := false
		releaseConnBoost := func() {
			if connBoostReleased {
				return
			}
			connBoostReleased = true
			db.MediaDB.SetIndexingConnBoost(false)
		}
		db.MediaDB.SetIndexingConnBoost(true)
		defer releaseConnBoost()

		if rebuild {
			// Recreate closes the database, and Close waits for all tracked
			// background operations — including this goroutine — so step out of
			// the tracked set for the recreate and re-register before indexing.
			// The indexing slot claimed above keeps competing index/scrape
			// requests out during the untracked window.
			db.MediaDB.BackgroundOperationDone()
			recreateErr := db.MediaDB.Recreate(false)
			db.MediaDB.TrackBackgroundOperation()
			if recreateErr != nil {
				log.Error().Err(recreateErr).Msg("failed to recreate media database for rebuild")
				notifyMediaIndexingStopped(ns, db.MediaDB)
				statusInstance.clear()
				return
			}
			// Recreate opened a fresh pool at the steady-state size; re-widen it.
			db.MediaDB.SetIndexingConnBoost(true)
			log.Info().Msg("media database recreated for full rebuild; starting reindex")
		}

		notifState := indexingNotificationState{}
		const notifThrottleInterval = progressNotificationInterval

		// Tracks whether the DB holds queryable data, so status notifications
		// stay truthful mid-index (clients serve partial results against it).
		// Sticky once true: media only accumulates during a run. Rechecked at
		// most once per throttled notification until it flips.
		dbHasData := mediaDBHasUsableData(db.MediaDB)

		availableScrapers := pl.Scrapers(cfg)
		var indexedSources []mediascanner.IndexedSource
		sourceOptions := mediascanner.IndexSourceOptions{
			LauncherIDs:  scrapeSourceLaunchers(availableScrapers),
			AllLaunchers: scrapeSourcesAllLaunchers(availableScrapers),
			Completed:    func(sources []mediascanner.IndexedSource) { indexedSources = sources },
		}
		total, err := mediascanner.NewNamesIndexWithSources(
			indexCtx, pl, cfg, systems, db, func(status mediascanner.IndexStatus) {
				var desc string
				switch {
				case status.Phase == mediascanner.PhaseDiscovering:
					desc = "Finding media folders"
				case status.Phase == mediascanner.PhaseInitializing:
					desc = "Initializing database"
				case status.Phase == mediascanner.PhaseCreatingIndexes:
					desc = "Creating indexes"
				case status.Phase == mediascanner.PhaseBuildingCaches:
					desc = "Building search caches"
				case status.Step == status.Total:
					desc = "Writing database"
				default:
					system, err := systemdefs.GetSystem(status.SystemID)
					if err != nil {
						desc = status.SystemID
					} else {
						md, err := assets.GetSystemMetadata(system.ID)
						if err != nil {
							desc = system.ID
						} else {
							desc = md.Name
						}
					}
				}

				// Once cancellation is requested the scanner may fire one more status
				// update before it observes the cancelled context. Skip it so the
				// running flag isn't resurrected after cancel() cleared it.
				if indexCtx.Err() != nil {
					return
				}

				// Always update in-memory status for polling clients.
				statusInstance.set(indexingStatusVals{
					indexing:       true,
					totalSteps:     status.Total,
					currentStep:    status.Step,
					currentDesc:    desc,
					totalFiles:     status.Files,
					scannedEntries: status.WalkEntries,
					scanPath:       status.WalkPath,
				})
				if status.WalkStalled {
					reportStalledScan(desc, status.WalkPath, status.WalkEntries)
				}

				// Throttle duplicate WebSocket push notifications to prevent
				// channel overflow, but always send visible progress changes so
				// notification-only clients don't show the previous system while
				// the next system is doing long-running work.
				if !notifState.shouldSend(&status, time.Now(), notifThrottleInterval) {
					return
				}

				if !dbHasData {
					dbHasData = mediaDBHasUsableData(db.MediaDB)
				}
				// Step increments as each system starts, so Step-1 systems have
				// committed; Total includes the final "Writing database" step.
				systemsCompleted := max(status.Step-1, 0)
				systemsTotal := max(status.Total-1, 0)
				resp := models.IndexingStatusResponse{
					Exists:             dbHasData,
					Indexing:           true,
					Paused:             pauser != nil && pauser.IsPaused(),
					Throttled:          pauser != nil && pauser.IsThrottled(),
					TotalSteps:         &status.Total,
					CurrentStep:        &status.Step,
					CurrentStepDisplay: &desc,
					TotalFiles:         &status.Files,
					SystemsCompleted:   &systemsCompleted,
					SystemsTotal:       &systemsTotal,
				}
				setScanProgress(&resp, status.WalkEntries, status.WalkPath)
				resp.Queued = mediaWork.indexQueued()
				notifications.MediaIndexing(ns, &resp)

				log.Debug().Msgf("indexing status: %v", indexingStatusVals{
					indexing:    true,
					totalSteps:  status.Total,
					currentStep: status.Step,
					currentDesc: desc,
					totalFiles:  status.Files,
				})
			}, pauser, &sourceOptions)
		if err != nil {
			// Corruption transitions directly into recovery. Do not publish a
			// stopped state between failed indexing and the recovery watcher.
			switch {
			case database.IsCorruptionError(err):
				log.Error().Err(err).Msg("media database corruption detected during indexing; awaiting recovery")
				notifications.MediaIndexing(ns, &models.IndexingStatusResponse{
					Exists:             false,
					Indexing:           true,
					CurrentStepDisplay: ptrString(recoveringMediaDatabaseDisplay),
					TotalFiles:         &total,
				})
			case errors.Is(err, context.Canceled):
				log.Info().Msg("media indexing was cancelled")
				notifications.MediaIndexing(ns, WithMediaCounts(&models.IndexingStatusResponse{
					Exists:     mediaDBHasUsableData(db.MediaDB),
					Indexing:   false,
					TotalFiles: &total,
				}, db.MediaDB))
			default:
				log.WithLevel(database.StorageFailureLevel(err)).Err(err).Msg("error generating media db")
				notifications.MediaIndexing(ns, indexingFailedStatus(db.MediaDB, total, err))
			}
			statusInstance.clear()
			return
		}
		log.Info().Msg("finished generating media db successfully")
		// Rebuilt rows lost their deck tags, and files may have moved.
		db.QueueAllDeckTags()
		if indexCtx.Err() == nil {
			jobs := scrapeJobsForSources(availableScrapers, indexedSources)
			if queueErr := enqueueScrapeJobs(db.MediaDB, jobs, availableScrapers); queueErr != nil {
				log.Error().Err(queueErr).Msg("failed to queue post-index scraping")
			}
		}
		// A completed index (whether a fresh run or a resumed one) clears the
		// consecutive resume-attempt counter immediately, rather than waiting for
		// the next boot to observe a clean status. Otherwise interruptions from an
		// earlier effort keep counting and could trip the resume cap prematurely.
		if resetErr := db.MediaDB.ResetIndexResumeAttempts(); resetErr != nil {
			log.Warn().Err(resetErr).Msg("failed to reset index resume attempts after successful index")
		}
		mediaImageNoImages.clear()
		invalidateIndexedThumbnails(systems, rebuild)
		mediaIndexGeneration.Add(1)
		statusInstance.markFinished()
		notifications.MediaIndexing(ns, WithMediaCounts(&models.IndexingStatusResponse{
			Exists:     true,
			Indexing:   false,
			TotalFiles: &total,
		}, db.MediaDB))

		// Release indexing memory. ScanState maps are already nil'd but GC
		// hasn't collected them yet. Force collection and return pages to
		// the OS so idle RSS drops from peak.
		runtime.GC()
		debug.FreeOSMemory()

		// Drop the indexing pool boost BEFORE optimization is spawned, not on
		// the way out of this goroutine.
		//
		// Optimization re-applies its own boost as its first act, and that
		// begins by draining every pooled connection. It sizes that drain from
		// SetMaxOpenConns, so if this restore is still pending it reads the
		// widened cap, tries to acquire one more connection than the pool will
		// ever hand out once the restore lands, and deadlocks against its own
		// held connections until the acquire deadline expires. Releasing here
		// gives the two a happens-before edge without any waiting.
		releaseConnBoost()

		// Atomically hand indexing ownership to optimization so scraping cannot
		// enter between completed indexing and post-index maintenance.
		if handoffErr := startPostIndexOptimization(db.MediaDB, lease, func(optimizing bool) {
			notifications.MediaIndexing(ns, WithMediaCounts(&models.IndexingStatusResponse{
				Exists:     true,
				Indexing:   false,
				Optimizing: optimizing,
				TotalFiles: &total,
			}, db.MediaDB))
		}, pauser); handoffErr != nil {
			log.Error().Err(handoffErr).Msg("failed to hand off indexing to background optimization")
			statusInstance.clear()
			return
		}
		leaseTransferred = true

		statusInstance.clear()
		log.Info().Msgf("finished generating media db in %v", time.Since(startTime))
	}()

	return nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleGenerateMedia(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received generate media request")

	var systems []systemdefs.System
	var isSelectiveIndexing bool
	var rebuild, queue bool

	if len(env.Params) > 0 {
		var params models.MediaIndexParams
		if unmarshalErr := json.Unmarshal(env.Params, &params); unmarshalErr != nil {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}

		// Validate params (systems are validated by struct tags)
		if validateErr := validation.DefaultValidator.Validate(&params); validateErr != nil {
			log.Warn().Err(validateErr).Msg("invalid params")
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", validateErr)
		}

		rebuild = params.Rebuild != nil && *params.Rebuild
		if rebuild && params.Systems != nil {
			// A rebuild discards the whole database; indexing only a subset
			// afterwards would silently drop every other system's media.
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"rebuild cannot be combined with a systems filter")
		}
		queue = params.Queue
		if rebuild && queue {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "rebuild cannot be queued")
		}

		fuzzy := params.FuzzySystem != nil && *params.FuzzySystem
		var ids []string
		if params.Systems != nil {
			ids = *params.Systems
		}

		var resolveErr error
		systems, resolveErr = resolveSystems(ids, fuzzy)
		if resolveErr != nil {
			return nil, resolveErr
		}

		if len(ids) > 0 && len(systems) < len(systemdefs.AllSystems()) {
			isSelectiveIndexing = true
			log.Info().Msgf("Starting selective media indexing for systems: %v", ids)
		}
	} else {
		systems = systemdefs.AllSystems()
	}

	// Ensure at least one resolved system is specified for selective indexing.
	// Process-local lease ownership, not persisted optimization status, decides conflicts.
	if isSelectiveIndexing && len(systems) == 0 {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
			"at least one system must be specified for selective indexing")
	}

	err := startRequestedIndex(&env, systems, isSelectiveIndexing, rebuild)
	switch {
	case err != nil && queue && isMediaBusy(err):
		var ids []string
		if isSelectiveIndexing {
			for i := range systems {
				ids = append(ids, systems[i].ID)
			}
		}
		return queueIndex(&env, ids), nil
	case err != nil:
		return nil, err
	case queue:
		return models.MediaQueuedResponse{}, nil
	default:
		return NoContent{}, nil
	}
}

// startRequestedIndex starts an index a client asked for, now or from the
// queue.
func startRequestedIndex(
	env *requests.RequestEnv, systems []systemdefs.System, isSelectiveIndexing, rebuild bool,
) error {
	// A database file keeps the page size it was created with, and the size
	// new databases get makes bulk writes several times cheaper on slow
	// storage. A full index is the one point where every row is about to be
	// visited anyway, so it starts from a new file instead. User flags are
	// re-applied from UserDB as on any rebuild; scraped data is fetched again.
	if !rebuild && !isSelectiveIndexing && env.Database.MediaDB.StoragePageSizeOutdated() {
		log.Info().Msg("media database uses an outdated page size, rebuilding it for this full index")
		rebuild = true
	}

	// Reconcile with current primary-media state before reporting initial
	// paused status. This clears stale pauses left by non-primary media events.
	if env.State != nil {
		syncMediaWorkPauserWithActiveMedia(env.Config, env.State.ActiveMedia(), env.IndexPauser)
	}

	// The write lease comes first: a request that another operation refuses
	// must not write to a database that operation holds, where the write
	// would sit out its lock before the refusal was sent.
	coordinator, err := database.GetMediaDBWriteCoordinator(env.Database.MediaDB)
	if err != nil {
		return fmt.Errorf("get media database write coordinator for indexing: %w", err)
	}
	lease, err := coordinator.AcquireMediaWrite(database.MediaWriteOperationIndexing)
	if err != nil {
		return mediaWriteClientError(err, database.MediaWriteOperationIndexing)
	}

	// An index the user starts covers every system it names again, including
	// any auto-resume skipped. A request made while indexing runs is refused
	// below, so the running index keeps its list.
	if !statusInstance.isRunning() {
		if clearErr := env.Database.MediaDB.SetIndexingSkippedSystems(nil); clearErr != nil {
			log.Warn().Err(clearErr).Msg("failed to clear systems skipped by indexing resume")
		}
	}

	// Use app-scoped context — indexing outlives the API request
	return startMediaDBGeneration(
		env.State.GetContext(),
		env.Platform,
		env.Config,
		env.State.Notifications,
		systems,
		env.Database,
		env.IndexPauser,
		rebuild,
		lease,
	)
}

func searchResultSystem(
	systemID string,
	launchableSystems map[string]launchables.VirtualSystem,
	categoryResolver config.CategoryResolver,
) models.System {
	result := models.System{ID: systemID, Name: systemID}
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		result.ID = system.ID
		metadata, metadataErr := assets.GetSystemMetadata(system.ID)
		if metadataErr != nil {
			log.Err(metadataErr).Str("systemID", system.ID).Msg("error getting system metadata")
			applyOrdinarySystemCategories(&result, categoryResolver, system.ID)
			return result
		}
		result.Name = metadata.Name
		result.Category = metadata.Category
		if metadata.ReleaseDate != "" {
			result.ReleaseDate = &metadata.ReleaseDate
		}
		if metadata.Manufacturer != "" {
			result.Manufacturer = &metadata.Manufacturer
		}
		if metadata.ManufacturerID != "" {
			result.ManufacturerID = &metadata.ManufacturerID
		}
		applyOrdinarySystemCategories(&result, categoryResolver, system.ID)
		return result
	}

	if system, ok := launchableSystems[systemID]; ok {
		result.Name = system.Name
		result.Category = system.Category
		result.ZapScript = system.ZapScript()
		applyVirtualSystemCategories(&result, categoryResolver, system.Categories)
	}
	return result
}

func HandleMediaSearch(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received media search request")
	handlerStarted := time.Now()
	semaphoreStarted := time.Now()
	endSlot := apidiag.Begin(env.Context, apidiag.ConcurrencySlot)
	defer endSlot()

	select {
	case searchSem <- struct{}{}:
		defer func() { <-searchSem }()
	case <-env.Context.Done():
		return nil, env.Context.Err()
	}
	semaphoreDuration := time.Since(semaphoreStarted)
	endSlot()

	var params models.SearchParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	maxResults := defaultMaxResults
	if params.MaxResults != nil && *params.MaxResults > 0 {
		maxResults = *params.MaxResults
	}
	ctx := env.Context

	var sortOrder string
	if params.Sort != nil {
		sortOrder = *params.Sort
	}

	grouped := params.GroupBy != nil && *params.GroupBy == searchGroupByTitle
	if grouped && params.TitleID != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "groupBy cannot be combined with titleId")
	}
	if grouped && (sortOrder == "filename-asc" || sortOrder == "filename-desc") {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
			"sort %q is not supported when grouping by title", sortOrder)
	}

	// Handle cursor-based pagination. Legacy unsorted requests keep their
	// DBID-only cursor; explicit sorts use a compound sort-value/DBID cursor.
	// Grouped searches page titles, so their cursor holds a title position.
	var cursorStr string
	if params.Cursor != nil {
		cursorStr = *params.Cursor
	}
	var cursor *int64
	var sortCursor *database.SearchCursor
	var err error
	if grouped {
		sortCursor, err = decodeGroupedSearchCursor(cursorStr, sortOrder)
	} else {
		cursor, sortCursor, err = decodeMediaSearchCursor(cursorStr, sortOrder)
	}
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid cursor: %w", err)
	}

	narrowedSystems, narrowErr := kioskNarrowSystems(&env, params.Systems)
	if narrowErr != nil {
		return nil, narrowErr
	}
	params.Systems = narrowedSystems
	kioskSystems, kioskCapped := kioskScope(&env)
	system := params.Systems
	var query string
	if params.Query != nil {
		query = *params.Query
	}
	var pathPrefix string
	if params.PathPrefix != nil {
		pathPrefix = *params.PathPrefix
	}
	tagParams := params.Tags

	// Validate and parse tags parameter - requires type:value format
	// Supports operator prefixes: "+" (AND), "-" (NOT), "~" (OR)
	untagged, err := untaggedFilters(params.Untagged)
	if err != nil {
		return nil, err
	}
	var tagFilters []zapscript.TagFilter
	if tagParams != nil && len(*tagParams) > 0 {
		parsed, parseErr := filters.ParseTagFilters(*tagParams)
		if parseErr != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"failed to parse tag filters: %w", parseErr)
		}
		tagFilters = parsed
	}
	tagFilters = slices.Concat(tagFilters, untagged)

	var addedFlag database.MediaUserFlag
	if sortOrder == searchSortAddedDesc {
		if grouped || params.TitleID != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"sort %q cannot be combined with groupBy or titleId", sortOrder)
		}
		flag, ok := addedSortFlag(tagFilters)
		if !ok {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"sort %q needs a user:favorite, user:liked, user:disliked or user:playlater tag", sortOrder)
		}
		if env.Database == nil || env.Database.UserDB == nil {
			return nil, errors.New("user database is not available")
		}
		addedFlag = flag
	}
	// A search that requires a user flag lists a multi-disc folder once.
	_, flagRequired := addedSortFlag(tagFilters)
	flagged := flagRequired && !grouped && params.TitleID == nil && env.Database != nil

	// Normalize letter parameter (validation already done by struct tag)
	var validatedLetter *string
	if params.Letter != nil && *params.Letter != "" {
		letterValue := strings.ToUpper(strings.TrimSpace(*params.Letter))
		validatedLetter = &letterValue
	}

	// Add 1 to limit to check if there are more results
	limit := maxResults + 1
	var searchResults []database.SearchResultWithCursor

	// Prepare systems for search
	fuzzy := params.FuzzySystem != nil && *params.FuzzySystem
	var systemIDs []string
	if system != nil {
		systemIDs = *system
	}
	// A titleId search ignores systems, so it does not validate them either.
	var systems []systemdefs.System
	if params.TitleID == nil {
		var resolveErr error
		systems, resolveErr = resolveSystems(systemIDs, fuzzy)
		if resolveErr != nil {
			return nil, resolveErr
		}
	}

	visibility, err := validateSearchVisibility(
		&env, cursorStr, kioskCapped || !filters.IncludesHidden(tagFilters, params.IncludeHidden),
	)
	if err != nil {
		return nil, err
	}

	searchFilters := database.SearchFilters{
		ExcludeHidden: !visibility.IncludeHidden,
		Systems:       systems,
		PathPrefix:    pathPrefix,
		Query:         query,
		Sort:          sortOrder,
		Tags:          tagFilters, // Will be empty if no tags provided
		Letter:        validatedLetter,
		Cursor:        cursor,
		SortCursor:    sortCursor,
		Limit:         limit,
	}

	searchStarted := time.Now()
	var groups []database.SearchTitleGroup
	var flaggedRows []flaggedSearchRow
	var versionCounts []int
	var hasNextPage bool
	switch {
	case grouped:
		groups, err = env.Database.MediaDB.SearchMediaTitleGroups(ctx, &searchFilters)
		if err != nil {
			return nil, fmt.Errorf("error searching media title groups: %w", err)
		}
		hasNextPage = len(groups) > maxResults
		if hasNextPage {
			groups = groups[:maxResults]
		}
		searchResults, versionCounts, err = defaultTitleVersions(&env, groups, &searchFilters)
		if err != nil {
			return nil, fmt.Errorf("error choosing title defaults: %w", err)
		}
	case params.TitleID != nil:
		// Folding container members needs the whole title, so the title's
		// rows are read in one go and paged here.
		// A title that shares its game with titles of other names lists
		// theirs too, so the list matches the count the title was shown with.
		groupTitles, groupErr := versionGroupTitles(ctx, env.Database.MediaDB, *params.TitleID)
		if groupErr != nil {
			return nil, groupErr
		}
		if len(groupTitles) > 1 {
			searchFilters.TitleDBIDs = groupTitles
		} else {
			searchFilters.TitleDBID = *params.TitleID
		}
		searchFilters.Cursor = nil
		searchFilters.SortCursor = nil
		searchFilters.Limit = titleVersionsLimit
		searchResults, err = env.Database.MediaDB.SearchMediaWithFilters(ctx, &searchFilters)
		if err != nil {
			return nil, fmt.Errorf("error searching title versions: %w", err)
		}
		if len(searchResults) >= titleVersionsLimit {
			return nil, fmt.Errorf("title %d has more than %d versions", *params.TitleID, titleVersionsLimit-1)
		}
		versions, foldErr := foldVersions(ctx, env.Database.MediaDB, searchResults)
		if foldErr != nil {
			return nil, fmt.Errorf("error folding title versions: %w", foldErr)
		}
		// A title's versions are looked up by title alone, so the system
		// scope a locked device holds its callers to is applied here.
		if kioskSystems.Limited() {
			open := versions[:0]
			for i := range versions {
				if kioskSystems.Permits(versions[i].SystemID) {
					open = append(open, versions[i])
				}
			}
			versions = open
		}
		searchResults = pageTitleVersions(versions, sortOrder, cursor, sortCursor, limit)
	case flagged:
		flaggedRows, err = searchFlagged(ctx, &env, addedFlag, &searchFilters, cursor, sortCursor, limit)
		if err != nil {
			return nil, err
		}
		searchResults = make([]database.SearchResultWithCursor, 0, len(flaggedRows))
		for i := range flaggedRows {
			searchResults = append(searchResults, flaggedRows[i].result)
		}
	default:
		searchResults, err = env.Database.MediaDB.SearchMediaWithFilters(ctx, &searchFilters)
		if err != nil {
			return nil, fmt.Errorf("error searching media with filters: %w", err)
		}
	}
	searchDuration := time.Since(searchStarted)

	// Check if there are more results
	if !grouped {
		hasNextPage = len(searchResults) > maxResults
		if hasNextPage {
			searchResults = searchResults[:maxResults]
			if flaggedRows != nil {
				flaggedRows = flaggedRows[:maxResults]
			}
		}
	}

	builder := newSearchResultBuilder(&env)
	results := builder.build(ctx, searchResults)
	for i := range results {
		if versionCounts != nil {
			results[i].VersionCount = &versionCounts[i]
		}
		if i < len(flaggedRows) && flaggedRows[i].set != nil {
			results[i].MultiDisc = true
			results[i].DisambiguatingTags = withoutDiscTags(results[i].DisambiguatingTags)
		}
	}
	coverDuration := builder.cover
	responseBuildStarted := time.Now().Add(-builder.rows)
	systemBuildDuration := builder.system
	zapScriptDuration := builder.zapScript
	relativePathDuration := builder.relativePath

	// Build pagination info
	var pagination *models.PaginationInfo
	if len(results) > 0 {
		var nextCursor *string
		if hasNextPage {
			lastResult := searchResults[len(searchResults)-1]
			if flaggedRows != nil {
				lastResult = flaggedRows[len(flaggedRows)-1].key
			}
			var cursorStr string
			var err error
			switch {
			case grouped:
				cursorStr, err = encodeGroupedSearchCursor(&groups[len(groups)-1], sortOrder, visibility)
			case sortOrder == "":
				cursorStr, err = encodeSearchCursor(lastResult.MediaID, visibility)
			default:
				cursorStr, err = encodeSortedSearchCursor(&lastResult, sortOrder, visibility)
			}
			if err != nil {
				log.Error().Err(err).Msg("failed to encode next cursor")
				return nil, fmt.Errorf("failed to generate next page cursor: %w", err)
			}
			nextCursor = &cursorStr
		}

		pagination = &models.PaginationInfo{
			NextCursor:  nextCursor,
			HasNextPage: hasNextPage,
			PageSize:    maxResults,
		}
	}
	responseBuildDuration := time.Since(responseBuildStarted)

	log.Debug().
		Int("rows", len(results)).
		Dur("semaphoreDuration", semaphoreDuration).
		Dur("searchDuration", searchDuration).
		Dur("coverDuration", coverDuration).
		Dur("responseBuildDuration", responseBuildDuration).
		Dur("systemBuildDuration", systemBuildDuration).
		Dur("zapScriptDuration", zapScriptDuration).
		Dur("relativePathDuration", relativePathDuration).
		Dur("handlerDuration", time.Since(handlerStarted)).
		Msg("media search handler step timing")

	return models.SearchResults{
		Results:    results,
		Total:      len(results), // Deprecated: returns count of results in response
		Pagination: pagination,
	}, nil
}

func HandleMediaTags(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received media tags request")

	var params models.MediaTagsParams
	if len(env.Params) > 0 {
		err := json.Unmarshal(env.Params, &params)
		if err != nil {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}

		// Validate params (systems are validated by struct tags)
		if err := validation.DefaultValidator.Validate(&params); err != nil {
			log.Warn().Err(err).Msg("invalid params")
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
	}

	var types []string
	if params.Types != nil {
		if err := validateTagTypes("types", *params.Types); err != nil {
			return nil, err
		}
		types = *params.Types
	}
	scoped := (params.Tags != nil && len(*params.Tags) > 0) || (params.Untagged != nil && len(*params.Untagged) > 0)
	if scoped {
		return scopedMediaTags(&env, &params, types)
	}
	if params.Rollup {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "rollup needs tags or untagged")
	}

	ctx := env.Context

	system := params.Systems

	var tagList []database.TagInfo
	var err error

	// Prefer SystemTagsCache for all-systems too. Scanning MediaTags and
	// MediaTitleTags directly can take seconds on million-row libraries, while the
	// cache is rebuilt after indexing and is small enough for request-time use.
	fuzzy := params.FuzzySystem != nil && *params.FuzzySystem
	switch {
	case system == nil || len(*system) == 0:
		indexedSystemIDs, indexedErr := env.Database.MediaDB.IndexedSystems()
		if indexedErr == nil && len(indexedSystemIDs) > 0 {
			var systems []systemdefs.System
			systems, err = resolveSystems(indexedSystemIDs, false)
			if err == nil {
				tagList, err = env.Database.MediaDB.GetSystemTagsCached(ctx, systems)
			}
		}
		if indexedErr != nil || len(indexedSystemIDs) == 0 || err != nil {
			if indexedErr != nil {
				log.Debug().Err(indexedErr).Msg("failed to get indexed systems for cached tag list")
			}
			if err != nil {
				log.Debug().Err(err).Msg("failed to get cached all-system tags")
			}
			tagList, err = env.Database.MediaDB.GetAllUsedTags(ctx)
		}
	default:
		systems, resolveErr := resolveSystems(*system, fuzzy)
		if resolveErr != nil {
			return nil, resolveErr
		}
		tagList, err = env.Database.MediaDB.GetSystemTagsCached(ctx, systems)
	}
	if err != nil {
		return nil, fmt.Errorf("error getting tags: %w", err)
	}
	if len(types) > 0 {
		tagList = slices.DeleteFunc(tagList, func(t database.TagInfo) bool {
			return !slices.Contains(types, t.Type)
		})
	}

	return models.TagsResponse{
		Tags: capTagsByCategory(tagList, tagsPerCategoryLimit),
	}, nil
}

// scopedMediaTags lists the tags of the media a filter matches, each counted
// once per media, and per requested type how many carry none. The set is
// bounded by the filter, so it is not capped per type. Hidden media and a
// locked device's systems are left out as a search with the same filter
// leaves them out.
func scopedMediaTags(
	env *requests.RequestEnv, params *models.MediaTagsParams, types []string,
) (any, error) {
	untagged, err := untaggedFilters(params.Untagged)
	if err != nil {
		return nil, err
	}
	var tagFilters []zapscript.TagFilter
	if params.Tags != nil && len(*params.Tags) > 0 {
		tagFilters, err = filters.ParseTagFilters(*params.Tags)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "failed to parse tag filters: %w", err)
		}
	}
	_, kioskCapped := kioskScope(env)
	excludeHidden := kioskCapped || !filters.IncludesHidden(tagFilters, params.IncludeHidden)
	tagFilters = slices.Concat(tagFilters, untagged)

	narrowed, err := kioskNarrowSystems(env, params.Systems)
	if err != nil {
		return nil, err
	}
	var systems []systemdefs.System
	if narrowed != nil && len(*narrowed) > 0 {
		fuzzy := params.FuzzySystem != nil && *params.FuzzySystem
		systems, err = resolveSystems(*narrowed, fuzzy)
		if err != nil {
			return nil, err
		}
	}

	result, err := env.Database.MediaDB.ScopedTagCounts(env.Context, &database.ScopedTagsQuery{
		Systems:       systems,
		Tags:          tagFilters,
		Types:         types,
		ExcludeHidden: excludeHidden,
		Rollup:        params.Rollup,
	})
	if err != nil {
		return nil, fmt.Errorf("error getting scoped tags: %w", err)
	}
	return models.TagsResponse{Tags: result.Tags, Untagged: result.Untagged}, nil
}

// validateTagTypes refuses a tag type Core does not define.
func validateTagTypes(param string, types []string) error {
	for _, t := range types {
		if !tags.IsKnownType(tags.TagType(t)) {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "%s: unknown tag type %q", param, t)
		}
	}
	return nil
}

// untaggedFilters is the filter list for an untagged param: one filter per
// type, each keeping media that carry no tag of it.
func untaggedFilters(raw *[]string) ([]zapscript.TagFilter, error) {
	if raw == nil || len(*raw) == 0 {
		return nil, nil
	}
	if err := validateTagTypes("untagged", *raw); err != nil {
		return nil, err
	}
	out := make([]zapscript.TagFilter, 0, len(*raw))
	for _, t := range *raw {
		out = append(out, filters.Untagged(t))
	}
	return out, nil
}

func HandleMedia(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received media request")

	resp := models.MediaResponse{
		Active: make([]models.ActiveMediaResponse, 0),
	}

	activeMedia := env.State.ActiveMedia()
	if activeMedia != nil && activeMedia.Path != "" {
		system, err := assets.GetSystemMetadata(activeMedia.SystemID)
		if err != nil {
			return nil, fmt.Errorf("error getting system metadata: %w", err)
		}

		mediaID, zapScript := activeMediaEnrichment(&env, system.ID, activeMedia.Path, activeMedia.TitleName())

		primaryEntry := models.ActiveMedia{
			MediaID:          mediaID,
			RelPath:          mediaResponseRelativePath(&env, system.ID, activeMedia.Path),
			Started:          activeMedia.Started,
			LauncherID:       activeMedia.LauncherID,
			SystemID:         system.ID,
			SystemName:       system.Name,
			Name:             activeMedia.Name,
			Description:      activeMedia.Description,
			Path:             activeMedia.Path,
			Slot:             mediaslot.Primary,
			LauncherControls: activeMedia.LauncherControls,
		}
		enrichPlaybackState(&env, &primaryEntry, mediaslot.Primary)
		resp.Active = append(resp.Active, models.ActiveMediaResponse{
			ActiveMedia: primaryEntry,
			ZapScript:   zapScript,
		})
	}

	backgroundMedia := env.State.BackgroundMedia()
	if backgroundMedia != nil && backgroundMedia.Path != "" {
		bgEntry := models.ActiveMedia{
			RelPath:          backgroundMedia.RelPath,
			Started:          backgroundMedia.Started,
			LauncherID:       backgroundMedia.LauncherID,
			SystemID:         backgroundMedia.SystemID,
			SystemName:       backgroundMedia.SystemName,
			Name:             backgroundMedia.Name,
			Path:             backgroundMedia.Path,
			Slot:             mediaslot.Background,
			LauncherControls: backgroundMedia.LauncherControls,
		}
		enrichPlaybackState(&env, &bgEntry, mediaslot.Background)
		resp.Active = append(resp.Active, models.ActiveMediaResponse{
			ActiveMedia: bgEntry,
			// A background track has no media database entry, and its title
			// is not unique across albums, so its path is what plays it again.
			ZapScript: backgroundTrackZapScript(backgroundMedia.Path),
		})
	}

	// Populate active playlist state for both slots.
	if activePL := env.State.GetActivePlaylist(); activePL != nil {
		resp.Playlists = append(resp.Playlists, activePL.APIState())
	}
	if bgPL := env.State.GetBackgroundPlaylist(); bgPL != nil {
		resp.Playlists = append(resp.Playlists, bgPL.APIState())
	}

	status := statusInstance.get()
	resp.Database.Indexing = status.indexing && !status.finished

	// Get persisted work statuses. Process-local status wins when present, but
	// persisted DBConfig state lets clients show boot-time interrupted work before
	// the resume goroutine has rebuilt in-memory progress.
	persistedIndexingStatus := ""
	if !resp.Database.Indexing {
		var indexingErr error
		persistedIndexingStatus, indexingErr = env.Database.MediaDB.GetIndexingStatus()
		if indexingErr != nil {
			log.Warn().Err(indexingErr).Msg("failed to get persisted indexing status for media response")
			persistedIndexingStatus = ""
		}
	}

	optimizationStatus, err := env.Database.MediaDB.GetOptimizationStatus()
	if err != nil {
		log.Warn().Err(err).Msg("failed to get optimization status for media response")
		optimizationStatus = ""
	}

	paused := env.IndexPauser != nil && env.IndexPauser.IsPaused()
	throttled := env.IndexPauser != nil && env.IndexPauser.IsThrottled()

	switch {
	case resp.Database.Indexing:
		// During indexing, don't show optimizing even if optimization is running
		resp.Database = runningIndexStatus(status, env.Database.MediaDB, paused, throttled)
	case persistedIndexingStatus == mediadb.IndexingStatusCorrupt || env.Database.MediaDB.IsMarkedCorrupt():
		resp.Database.Optimizing = false
		resp.Database.Paused = paused
		resp.Database.Throttled = throttled
		resp.Database.Exists = false
		resp.Database.Indexing = env.State != nil && env.State.MediaDBRecoveryActive()
		if resp.Database.Indexing {
			resp.Database.CurrentStepDisplay = ptrString(recoveringMediaDatabaseDisplay)
		} else {
			resp.Database.CurrentStepDisplay = ptrString(mediaDatabaseRecoveryRequiredDisplay)
		}
	case isPersistentMediaWorkStatus(persistedIndexingStatus):
		resp.Database.Indexing = true
		resp.Database.Optimizing = false
		resp.Database.Paused = paused
		resp.Database.Throttled = throttled
		resp.Database.Exists = mediaDBHasUsableData(env.Database.MediaDB)
		resp.Database.CurrentStepDisplay = ptrString(preparingResumeMediaDatabaseUpdateDisplay)
	// IsOptimizing also covers a standalone browse-cache rebuild (e.g. the startup
	// self-heal) that runs outside a full RunBackgroundOptimization pass and so
	// never touches the persisted OptimizationStatus. See MediaDB.IsOptimizing.
	case isPersistentMediaWorkStatus(optimizationStatus) || env.Database.MediaDB.IsOptimizing():
		resp.Database.Optimizing = true
		resp.Database.Paused = paused
		// If optimizing, show the current optimization step
		optimizationStep, stepErr := env.Database.MediaDB.GetOptimizationStep()
		switch {
		case stepErr != nil:
			log.Warn().Err(stepErr).Msg("failed to get optimization step")
		case optimizationStep != "":
			resp.Database.CurrentStepDisplay = &optimizationStep
		case optimizationStatus == mediadb.IndexingStatusPending:
			resp.Database.CurrentStepDisplay = ptrString(preparingDatabaseOptimizationDisplay)
		}

		// Database exists but is being optimized
		resp.Database.Exists = true
	default:
		// Not indexing and not optimizing. Existence covers both a completed
		// index and partial data left by an interrupted one.
		resp.Database.Optimizing = false
		resp.Database.Exists = mediaDBHasUsableData(env.Database.MediaDB)
	}

	resp.Database.Queued = mediaWork.indexQueued()

	// Get media counts if database exists and is not indexing
	if resp.Database.Exists && !resp.Database.Indexing {
		totalCount, err := env.Database.MediaDB.GetTotalMediaCount()
		if err != nil {
			log.Warn().Err(err).Msg("failed to get total media count")
		} else {
			resp.Database.TotalMedia = &totalCount
		}
		missingCount, err := env.Database.MediaDB.GetMissingMediaCount()
		if err != nil {
			log.Warn().Err(err).Msg("failed to get missing media count")
		} else {
			resp.Database.MissingMedia = &missingCount
		}
	}

	return resp, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleUpdateActiveMedia(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received update active media request")

	if len(env.Params) == 0 {
		log.Info().Msg("clearing active media")
		env.State.SetActiveMedia(nil)
		return NoContent{}, nil
	}

	var params models.UpdateActiveMediaParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	system, err := systemdefs.LookupSystem(params.SystemID)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryNotFound, "error looking up system: %w", err)
	}

	systemMeta, err := assets.GetSystemMetadata(system.ID)
	if err != nil {
		return nil, fmt.Errorf("error getting system metadata: %w", err)
	}

	activeMedia := models.NewActiveMedia(
		system.ID,
		systemMeta.Name,
		params.MediaPath,
		params.MediaName,
		"", // LauncherID unknown when set via API
	)

	env.State.SetActiveMedia(activeMedia)
	return NoContent{}, nil
}

func HandleActiveMedia(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received active media request")

	// Optional slot param — defaults to primary when absent.
	slot := mediaslot.Primary
	if len(env.Params) > 0 {
		var params models.ActiveMediaQueryParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
		if params.Slot != "" {
			var normalizeErr error
			slot, normalizeErr = mediaslot.Normalize(params.Slot)
			if normalizeErr != nil {
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid slot: %w", normalizeErr)
			}
		}
	}

	entry := ActiveMediaEntry(&env, slot)
	if entry == nil {
		return nil, nil //nolint:nilnil // nil response means no active media
	}
	return *entry, nil
}

// backgroundTrackZapScript is what plays path again: the bare path, which
// launches as it stands, unless it holds ZapScript syntax, when it is
// escaped into one launch command so it cannot split into several.
func backgroundTrackZapScript(path string) string {
	if audio.IsStreamURL(path) {
		return zapscriptcmd.LocationZapScript(path)
	}
	script := zapscript.Command{
		Name: zapscript.ZapScriptCmdLaunch,
		Args: []string{path},
	}.String()
	if script == "**"+zapscript.ZapScriptCmdLaunch+":"+path {
		return path
	}
	return script
}

// ActiveMediaEntry returns what media.active reports for slot, a normalized
// slot key, or nil when nothing is active there. The media.playback
// notification carries the same object.
func ActiveMediaEntry(env *requests.RequestEnv, slot string) *models.ActiveMediaResponse {
	var media *models.ActiveMedia
	if slot == mediaslot.Background {
		media = env.State.BackgroundMedia()
	} else {
		media = env.State.ActiveMedia()
	}
	if media == nil {
		return nil
	}

	// Media ID and disambiguated zapScript come from MediaDB for the primary
	// slot only; background audio has no media DB entry to look up.
	var mediaID int64
	var zapScript string
	if slot == mediaslot.Background {
		// A background track's title is not unique across albums, so its
		// path is what plays it again.
		zapScript = backgroundTrackZapScript(media.Path)
	} else {
		mediaID, zapScript = activeMediaEnrichment(env, media.SystemID, media.Path, media.TitleName())
	}

	entry := models.ActiveMedia{
		RelPath:          mediaResponseRelativePath(env, media.SystemID, media.Path),
		Started:          media.Started,
		LauncherID:       media.LauncherID,
		SystemID:         media.SystemID,
		SystemName:       media.SystemName,
		Name:             media.Name,
		Description:      media.Description,
		Path:             media.Path,
		Slot:             slot,
		LauncherControls: media.LauncherControls,
		MediaID:          mediaID,
	}

	enrichPlaybackState(env, &entry, slot)

	return &models.ActiveMediaResponse{
		ActiveMedia: entry,
		ZapScript:   zapScript,
	}
}

//nolint:gocritic,revive // single-use parameter in API handler
func HandleMediaGenerateCancel(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received media generate cancel request")

	// Cancelling means no scan, so one waiting behind the running one goes too.
	dequeued := mediaWork.takeIndex() != nil
	if dequeued && env.State != nil && env.Database != nil {
		mediaWork.save(env.State.GetContext(), env.Database.MediaDB)
	}

	if statusInstance.cancel() || dequeued {
		log.Info().Msg("media indexing cancellation requested")
		return map[string]any{
			"message": "Media indexing cancelled successfully",
		}, nil
	}

	return map[string]any{
		"message": "No media indexing operation is currently running or it has already been cancelled",
	}, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleMediaGenerateResume(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received media generate resume request")

	if env.IndexPauser == nil || !env.IndexPauser.IsPaused() {
		return map[string]any{
			"message": "Media indexing is not paused",
		}, nil
	}

	env.IndexPauser.Resume()
	log.Info().Msg("media indexing manually resumed")

	return map[string]any{
		"message": "Media indexing resumed",
	}, nil
}

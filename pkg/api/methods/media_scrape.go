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
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	inboxservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// scrapingStatus tracks the lifecycle of an active media.scrape operation.
// It mirrors the indexingStatus pattern in media.go for consistent state
// management and safe concurrent access.
const (
	scrapeTotalScrapedRefreshInterval = 5 * time.Second
	scrapeTotalScrapedFailureBackoff  = 60 * time.Second
	scrapeTotalScrapedStatusTimeout   = 2 * time.Second
	scrapeStateIdle                   = "idle"
	scrapeStateRunning                = "running"
	scrapeStatePaused                 = "paused"
	scrapeStateCompleted              = "completed"
	scrapeStateCancelled              = "cancelled"
	scrapeStateFailed                 = "failed"
)

type scrapedCountCache struct {
	lastRefresh time.Time
	lastFailure time.Time
	scraperID   string
	count       int
	valid       bool
}

type scrapingStatus struct {
	cancelFunc      context.CancelFunc
	dropped         map[string]struct{}
	scraperID       string
	countCache      scrapedCountCache
	latest          models.ScrapingStatusResponse
	mu              syncutil.RWMutex
	force           bool
	skipImages      bool
	running         bool
	fillMissing     bool
	cancelRequested bool
	yieldRequested  bool
}

func (s *scrapingStatus) startIfNotRunning(scraperID string, force, skipImages bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	s.cancelRequested = false
	s.yieldRequested = false
	s.dropped = nil
	s.fillMissing = false
	s.scraperID = scraperID
	s.force = force
	s.skipImages = skipImages
	s.countCache = scrapedCountCache{}
	s.latest = models.ScrapingStatusResponse{
		ScraperID:  scraperID,
		State:      scrapeStateRunning,
		Scraping:   true,
		Force:      force,
		SkipImages: skipImages,
	}
	return true
}

// isRunningScraper reports whether the named scraper is running. A cancelled
// run counts until its goroutine has wound down, since it may still be writing.
func (s *scrapingStatus) isRunningScraper(scraperID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running && s.scraperID == scraperID
}

func (s *scrapingStatus) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	s.scraperID = ""
	s.force = false
	s.skipImages = false
	s.cancelFunc = nil
	s.latest = models.ScrapingStatusResponse{}
	s.countCache = scrapedCountCache{}
}

// clearIfOwner clears state only when the caller's scraperID matches the stored one.
// This prevents a cancelled goroutine from clobbering a freshly-started scrape that
// reused the slot after cancel() returned but before the old goroutine reached clear().
func (s *scrapingStatus) clearIfOwner(scraperID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scraperID != scraperID {
		return
	}
	s.running = false
	s.scraperID = ""
	s.force = false
	s.skipImages = false
	s.cancelFunc = nil
}

func (s *scrapingStatus) setLatest(status *models.ScrapingStatusResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = *status
}

// setPaused records a pause or resume of the active run. It reports false, and
// changes nothing, once the run has reached a terminal state: the run stays
// owned until its goroutine winds down, and must not read as active again.
func (s *scrapingStatus) setPaused(paused, throttled bool) (models.ScrapingStatusResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.latest.Done {
		return models.ScrapingStatusResponse{}, false
	}
	s.latest.Scraping = true
	s.latest.Paused = paused
	s.latest.Throttled = throttled
	s.latest.State = scrapeStateRunning
	if paused {
		s.latest.State = scrapeStatePaused
	}
	status := s.latest
	status.Force = s.force
	status.SkipImages = s.skipImages
	return status, true
}

func (s *scrapingStatus) getLatest() models.ScrapingStatusResponse {
	status, _ := s.getLatestAndRunning()
	return status
}

func (s *scrapingStatus) getLatestAndRunning() (models.ScrapingStatusResponse, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	status := s.latest
	status.Force = s.force
	status.SkipImages = s.running && s.skipImages
	return status, s.running
}

func (s *scrapingStatus) setCancelFunc(cancelFunc context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelFunc = cancelFunc
	if _, dropped := s.dropped[s.scraperID]; dropped || s.cancelRequested || s.yieldRequested {
		cancelFunc()
	}
}

// yield stops the run without ending it: its job stays stored, with the
// markers that let it carry on from where it was. With fillMissingOnly, a run
// the user asked for is left alone. It reports whether a run was stopped.
func (s *scrapingStatus) yield(fillMissingOnly bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.cancelRequested || fillMissingOnly && !s.fillMissing {
		return false
	}
	s.yieldRequested = true
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	return true
}

// stopReason tells why a run's context ended: it stepped aside, or its own
// scraper was cancelled by name. Neither holds once the user has cancelled
// everything.
func (s *scrapingStatus) stopReason(scraperID string) (yielded, dropped bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cancelRequested {
		return false, false
	}
	_, dropped = s.dropped[scraperID]
	return s.yieldRequested && !dropped, dropped
}

func (s *scrapingStatus) cancel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelLocked()
}

func (s *scrapingStatus) cancelLocked() bool {
	if s.running {
		s.cancelRequested = true
		if s.cancelFunc != nil {
			s.cancelFunc()
		}
		s.latest.Scraping = false
		s.latest.Done = true
		s.latest.Paused = false
		s.latest.State = scrapeStateCancelled
		// Do NOT clear running/scraperID here. The goroutine's deferred
		// clearIfOwner call is the single writer for those fields, preventing
		// a new scrape from starting only to have its state cleared by the
		// old goroutine winding down.
		return true
	}
	return false
}

func (s *scrapingStatus) userCancelled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cancelRequested
}

func (s *scrapingStatus) isRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running
}

func (s *scrapingStatus) getFreshCountCache(scraperID string, now time.Time) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.countCache.valid || s.countCache.scraperID != scraperID {
		return 0, false
	}
	if now.Sub(s.countCache.lastRefresh) >= scrapeTotalScrapedRefreshInterval {
		return 0, false
	}
	return s.countCache.count, true
}

func (s *scrapingStatus) getAnyCountCache(scraperID string) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.countCache.valid || s.countCache.scraperID != scraperID {
		return 0, false
	}
	return s.countCache.count, true
}

func (s *scrapingStatus) countRefreshBackedOff(scraperID string, now time.Time) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.countCache.scraperID != scraperID || s.countCache.lastFailure.IsZero() {
		return false
	}
	return now.Sub(s.countCache.lastFailure) < scrapeTotalScrapedFailureBackoff
}

func (s *scrapingStatus) updateCountCache(scraperID string, count int, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.countCache.valid && s.countCache.scraperID == scraperID && count < s.countCache.count {
		count = s.countCache.count
	}
	s.countCache = scrapedCountCache{
		scraperID:   scraperID,
		count:       count,
		lastRefresh: now,
		valid:       true,
	}
}

func (s *scrapingStatus) updateCountFailure(scraperID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.countCache.scraperID != scraperID {
		s.countCache = scrapedCountCache{scraperID: scraperID}
	}
	s.countCache.lastFailure = now
}

func publishScrapingStatus(ns chan<- models.Notification, status *models.ScrapingStatusResponse) {
	scrapingStatusInstance.setLatest(status)
	notifications.MediaScraping(ns, status)
}

func populateScrapedMediaCount(
	ctx context.Context,
	db *database.Database,
	status *models.ScrapingStatusResponse,
) {
	populateScrapedMediaCountCached(ctx, db, status)
}

func populateScrapedMediaCountExact(
	ctx context.Context,
	db *database.Database,
	status *models.ScrapingStatusResponse,
) {
	scraperID := status.ScraperID
	count, ok := queryScrapedMediaCount(ctx, db, scraperID)
	if !ok {
		status.TotalScraped = fallbackScrapedMediaCount(ctx, db, scraperID)
		return
	}
	status.TotalScraped = count
	scrapingStatusInstance.updateCountCache(scraperID, count, time.Now())
}

// storedScrapedMediaCount reads the persisted count, which is one row and so
// is not subject to the live count query's timeout.
func storedScrapedMediaCount(ctx context.Context, db *database.Database, scraperID string) (int, bool) {
	if db == nil || db.MediaDB == nil {
		return 0, false
	}
	count, ok, err := db.MediaDB.GetStoredScrapedMediaCount(ctx, scraperID)
	if err != nil {
		log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to read stored scraped media count")
		return 0, false
	}
	return count, ok
}

// fallbackScrapedMediaCount is the best known count when the live query could
// not run: the in-memory cache, then the persisted count.
func fallbackScrapedMediaCount(ctx context.Context, db *database.Database, scraperID string) int {
	if cached, ok := scrapingStatusInstance.getAnyCountCache(scraperID); ok {
		return cached
	}
	// The live query that sent us here may have spent the caller's deadline, so
	// the stored read gets its own bound instead of an already-expired context.
	//nolint:gosec // cancel is deferred below.
	storedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scrapeTotalScrapedStatusTimeout)
	defer cancel()
	count, _ := storedScrapedMediaCount(storedCtx, db, scraperID)
	return count
}

// refreshStoredScrapedCounts recomputes the persisted counts and reports
// whether it succeeded, so callers only trust the stored value after a refresh.
func refreshStoredScrapedCounts(ctx context.Context, mediaDB database.MediaDBI) bool {
	if err := mediaDB.RefreshScrapedMediaCounts(ctx); err != nil {
		log.Warn().Err(err).Msg("failed to refresh stored scraped media counts")
		return false
	}
	return true
}

func populateScrapedMediaCountCached(
	ctx context.Context,
	db *database.Database,
	status *models.ScrapingStatusResponse,
) {
	scraperID := status.ScraperID
	// Nothing is being written while idle, so the persisted count is current.
	if !status.Scraping {
		if stored, ok := storedScrapedMediaCount(ctx, db, scraperID); ok {
			status.TotalScraped = stored
			return
		}
	}

	now := time.Now()
	if cached, ok := scrapingStatusInstance.getFreshCountCache(scraperID, now); ok {
		status.TotalScraped = cached
		return
	}
	if scrapingStatusInstance.countRefreshBackedOff(scraperID, now) {
		status.TotalScraped = fallbackScrapedMediaCount(ctx, db, scraperID)
		return
	}

	count, ok := queryScrapedMediaCount(ctx, db, scraperID)
	queryDone := time.Now()
	if !ok {
		scrapingStatusInstance.updateCountFailure(scraperID, queryDone)
		status.TotalScraped = fallbackScrapedMediaCount(ctx, db, scraperID)
		return
	}
	if cached, cachedOK := scrapingStatusInstance.getAnyCountCache(scraperID); cachedOK && count < cached {
		count = cached
	}
	status.TotalScraped = count
	scrapingStatusInstance.updateCountCache(scraperID, count, queryDone)
}

func scrapeCountStatusContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	//nolint:gosec // Caller owns and invokes returned cancel function.
	return context.WithTimeout(parent, scrapeTotalScrapedStatusTimeout)
}

func invalidateChangedScrapeThumbnails(mediaDB database.MediaDBI) {
	systems, all := mediaDB.ConsumeScrapeImageChanges()
	if all {
		InvalidateMediaThumbMemo()
		return
	}
	InvalidateMediaThumbMemoSystems(systems)
}

// reapplyMediaUserFieldsAfterScrape restores the metadata the user edited by
// hand over whatever a scrape wrote in its place. A restore that fails is
// handed to the media user data reconcile, which saves the request and
// retries it, across a restart too.
func reapplyMediaUserFieldsAfterScrape(env *requests.RequestEnv, db *database.Database) {
	if _, err := database.ReapplyMediaUserFields(env.State.GetContext(), db); err != nil {
		log.Warn().Err(err).Msg("failed to re-apply media user fields after scrape; queueing a reconcile")
		db.QueueMediaUserDataReconcile()
	}
}

// refreshScrapedTags makes tags written by a scrape visible to media.tags.
// Scrape writes commit incrementally, so this runs on every terminal outcome.
func refreshScrapedTags(ctx context.Context, mediaDB database.MediaDBI) {
	if err := mediaDB.RefreshScrapeTagCache(ctx); err != nil {
		log.Warn().Err(err).Msg("failed to refresh tag cache after scrape")
	}
}

func queryScrapedMediaCount(ctx context.Context, db *database.Database, scraperID string) (int, bool) {
	if db == nil || db.MediaDB == nil {
		return 0, false
	}

	started := time.Now()
	queryKind := "total"
	var (
		count int
		err   error
	)
	if scraperID != "" {
		queryKind = "per_scraper"
		count, err = db.MediaDB.GetScrapedMediaCount(ctx, scraperID)
	} else {
		count, err = db.MediaDB.GetTotalScrapedMediaCount(ctx)
	}
	duration := time.Since(started)
	if err != nil {
		timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
		log.Warn().Err(err).
			Str("scraper", scraperID).
			Str("queryKind", queryKind).
			Int64("durationMs", duration.Milliseconds()).
			Bool("timeout", timedOut).
			Msg("failed to get scraped media count")
		return 0, false
	}
	log.Debug().
		Str("scraper", scraperID).
		Str("queryKind", queryKind).
		Int64("durationMs", duration.Milliseconds()).
		Int("count", count).
		Msg("got scraped media count")
	return count, true
}

func systemProgressDisplay(systemID string) string {
	if systemID == "" {
		return ""
	}
	md, err := assets.GetSystemMetadata(systemID)
	if err != nil || md.Name == "" {
		return systemID
	}
	return md.Name
}

func ptrIfPositive(v int) *int {
	if v <= 0 {
		return nil
	}
	return &v
}

func ptrIfNotEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// scrapeCancelled reports whether a run's last update ends a cancelled run.
// A scraper stopped mid-run hands back an error as it ends, usually the
// context's own, which is the cancel arriving and not a failure. The stored
// status of the run is decided the same way.
func scrapeCancelled(scrapeCtx context.Context, update *scraper.ScrapeUpdate) bool {
	return update.Done && scrapeCtx != nil && scrapeCtx.Err() != nil
}

func scrapeState(scrapeCtx context.Context, update *scraper.ScrapeUpdate, paused bool) string {
	switch {
	case scrapeCancelled(scrapeCtx, update):
		return scrapeStateCancelled
	case update.FatalErr != nil:
		return scrapeStateFailed
	case update.Done:
		return scrapeStateCompleted
	case paused:
		return scrapeStatePaused
	default:
		return scrapeStateRunning
	}
}

func scrapingStatusFromUpdate(
	scrapeCtx context.Context,
	scraperID string,
	force bool,
	update *scraper.ScrapeUpdate,
	paused bool,
	throttled bool,
) models.ScrapingStatusResponse {
	display := systemProgressDisplay(update.SystemID)
	status := models.ScrapingStatusResponse{
		ScraperID:          scraperID,
		SystemID:           update.SystemID,
		Processed:          update.Processed,
		Total:              update.Total,
		Matched:            update.Matched,
		Skipped:            update.Skipped,
		Scraping:           !update.Done,
		Done:               update.Done,
		Paused:             paused && !update.Done,
		Throttled:          throttled && !update.Done,
		State:              scrapeState(scrapeCtx, update, paused && !update.Done),
		Force:              force,
		TotalSteps:         ptrIfPositive(update.TotalSteps),
		CurrentStep:        ptrIfPositive(update.CurrentStep),
		CurrentStepDisplay: ptrIfNotEmpty(display),
	}
	if update.FatalErr != nil && !scrapeCancelled(scrapeCtx, update) {
		status.Error = update.FatalErr.Error()
		if errors.Is(update.FatalErr, scraper.ErrUnavailable) {
			status.ErrorCategory = models.ErrorCategoryUnavailable
		}
	}
	if update.SystemID != "" {
		status.CurrentSystem = &models.ScrapeSystemProgressResponse{
			SystemID:   update.SystemID,
			SystemName: display,
			Processed:  update.Processed,
			Total:      update.Total,
			Matched:    update.Matched,
			Skipped:    update.Skipped,
		}
	}
	return status
}

// maxReportedScrapeSourceErrors bounds how many unreadable files one inbox
// message names; the rest are summarised as a count.
const maxReportedScrapeSourceErrors = 5

// scrapeSourceErrors gathers the metadata files a scrape job found but could
// not load. They do not fail the job, so without this the run reports
// "completed" with nothing imported and no reason the user can see.
type scrapeSourceErrors struct {
	seen  map[string]struct{}
	lines []string
	extra int
}

func (c *scrapeSourceErrors) add(err error) {
	var sourceErr *scraper.SourceError
	if !errors.As(err, &sourceErr) {
		return
	}
	if _, dup := c.seen[sourceErr.Path]; dup {
		return
	}
	if c.seen == nil {
		c.seen = make(map[string]struct{})
	}
	c.seen[sourceErr.Path] = struct{}{}
	if len(c.lines) >= maxReportedScrapeSourceErrors {
		c.extra++
		return
	}
	c.lines = append(c.lines, sourceErr.Path+": "+scrapeSourceErrorReason(sourceErr.Err))
}

func (c *scrapeSourceErrors) report(inbox *inboxservice.Service) {
	if len(c.lines) == 0 || inbox == nil {
		return
	}
	body := "These metadata files were found but could not be read, so nothing was imported from them:\n" +
		strings.Join(c.lines, "\n")
	if c.extra > 0 {
		body += fmt.Sprintf("\n…and %d more.", c.extra)
	}
	if err := inbox.Add("Some metadata files could not be read",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryScrapeSourceUnreadable),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about unreadable metadata files")
	}
}

// maxReportedScrapeRowReasons and maxReportedScrapeRowExamples bound the
// lookup failure message: one line per distinct cause, and a few of the
// affected items so the user can tell which part of the library it hit.
const (
	maxReportedScrapeRowReasons  = 5
	maxReportedScrapeRowExamples = 3
)

// scrapeRowErrors gathers the items a scrape job could not finish because a
// lookup or download failed. These are media, not metadata files, so they get
// their own message: the cause is the service, not the user's files.
type scrapeRowErrors struct {
	seen     map[string]struct{}
	counts   map[string]int
	reasons  []string
	examples []string
}

func (c *scrapeRowErrors) add(err error) {
	var rowErr *scraper.RowError
	// A cancelled run stops its in-flight lookups; that is not a failure.
	if !errors.As(err, &rowErr) || errors.Is(err, context.Canceled) {
		return
	}
	if _, dup := c.seen[rowErr.Path]; dup {
		return
	}
	if c.seen == nil {
		c.seen = make(map[string]struct{})
		c.counts = make(map[string]int)
	}
	c.seen[rowErr.Path] = struct{}{}
	reason := innermostError(rowErr.Err).Error()
	if _, known := c.counts[reason]; !known {
		c.reasons = append(c.reasons, reason)
	}
	c.counts[reason]++
	if len(c.examples) < maxReportedScrapeRowExamples {
		c.examples = append(c.examples, rowErr.Path)
	}
}

func (c *scrapeRowErrors) report(inbox *inboxservice.Service, scraperName string) {
	if len(c.seen) == 0 || inbox == nil {
		return
	}
	lines := make([]string, 0, len(c.reasons)+3)
	lines = append(lines, fmt.Sprintf(
		"%s could not finish %s because a lookup or download failed:",
		scraperName, scrapeItemCount(len(c.seen))))
	other := 0
	for i, reason := range c.reasons {
		if i >= maxReportedScrapeRowReasons {
			other += c.counts[reason]
			continue
		}
		lines = append(lines, fmt.Sprintf("%s (%s)", reason, scrapeItemCount(c.counts[reason])))
	}
	if other > 0 {
		lines = append(lines, fmt.Sprintf("other errors (%s)", scrapeItemCount(other)))
	}
	lines = append(lines, "Affected items include: "+strings.Join(c.examples, ", "))
	if err := inbox.Add(scraperName+" could not scrape some items",
		inboxservice.WithBody(strings.Join(lines, "\n")),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryScrapeLookupFailed),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about failed scrape lookups")
	}
}

func scrapeItemCount(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// scraperDisplayName is the name a scraper shows users, falling back to its ID.
func scraperDisplayName(env *requests.RequestEnv, scraperID string) string {
	if s, ok := env.Platform.Scrapers(env.Config)[scraperID]; ok && s.Name != "" {
		return s.Name
	}
	return scraperID
}

// scrapeSourceErrorReason gives the limits a user can act on a plain wording.
// Anything else falls back to the innermost cause, because the wrappers a
// loader adds on the way out already name the file this message is about.
func scrapeSourceErrorReason(err error) string {
	var syntaxErr *xml.SyntaxError
	var tooLargeErr *esapi.GameListTooLargeError
	switch {
	case errors.As(err, &syntaxErr):
		return fmt.Sprintf("invalid XML on line %d (%s)", syntaxErr.Line, syntaxErr.Msg)
	case errors.As(err, &tooLargeErr):
		// The limit differs by platform, so the error names the one that applied.
		return tooLargeErr.Error()
	case errors.Is(err, esapi.ErrGameListTooManyItems):
		return fmt.Sprintf("file has more than %d entries", esapi.MaxGameListEntries)
	case errors.Is(err, esapi.ErrGameListTooDeep):
		return esapi.ErrGameListTooDeep.Error()
	case errors.Is(err, esapi.ErrGameListInvalidRoot):
		return esapi.ErrGameListInvalidRoot.Error()
	default:
		return innermostError(err).Error()
	}
}

// innermostError unwraps to the cause an operating system or library reported,
// dropping the path-carrying context each layer added. A wrapper made with
// several %w verbs ("%w (label): %w") is followed through its last operand,
// which by convention is the cause; the earlier ones are sentinels or context.
func innermostError(err error) error {
	for {
		unwrapped := errors.Unwrap(err)
		if unwrapped == nil {
			multi, ok := err.(interface{ Unwrap() []error })
			if !ok {
				return err
			}
			errs := multi.Unwrap()
			if len(errs) == 0 || errs[len(errs)-1] == nil {
				return err
			}
			unwrapped = errs[len(errs)-1]
		}
		err = unwrapped
	}
}

func PublishScrapePauseStatus(ns chan<- models.Notification, paused, throttled bool) {
	if status, ok := scrapingStatusInstance.setPaused(paused, throttled); ok {
		notifications.MediaScraping(ns, &status)
	}
}

var scrapingStatusInstance = &scrapingStatus{}

// queuedScrapeRuns holds the run IDs this process gave to scrape jobs it
// queued and has not started. A job with one of them has written nothing, so
// resuming it needs none of the cleanup for writes lost across a restart.
var queuedScrapeRuns = &scrapeRunSet{runs: make(map[string]struct{})}

type scrapeRunSet struct {
	runs map[string]struct{}
	mu   syncutil.Mutex
}

func (s *scrapeRunSet) add(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[runID] = struct{}{}
}

func (s *scrapeRunSet) remove(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runs, runID)
}

func (s *scrapeRunSet) has(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.runs[runID]
	return ok
}

// ScrapeRunQueuedHere reports whether runID names a scrape job this process
// queued and has not started yet. Such a job has no writes from before a
// restart that would need marking for cleanup.
func ScrapeRunQueuedHere(runID string) bool {
	return runID != "" && queuedScrapeRuns.has(runID)
}

// ClearScrapingStatus resets the global scraping status — used for testing.
func ClearScrapingStatus() {
	scrapingStatusInstance.clear()
}

// SetScrapingForTest marks a scrape as in progress - used for testing.
func SetScrapingForTest() {
	scrapingStatusInstance.startIfNotRunning("test", false, false)
}

// IsScrapingRunning reports whether a media.scrape operation is currently active.
func IsScrapingRunning() bool {
	return scrapingStatusInstance.isRunning()
}

// HandleMediaScrape starts a named scraper as a tracked background operation.
// Returns immediately with a null result; progress is broadcast as
// "media.scraping" notifications. Scraping and indexing are mutually exclusive.
func HandleMediaScrape(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	var params models.MediaScrapeParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	if !params.Queue {
		return startMediaScrape(&env, params)
	}
	_, err := startMediaScrape(&env, params)
	if err == nil {
		return models.MediaQueuedResponse{}, nil
	}
	if !isMediaBusy(err) {
		return nil, err
	}
	scope, err := resolveScrapeScope(&env, params)
	if err != nil {
		return nil, err
	}
	job := database.ScrapeJob{
		ScraperID: params.ScraperID, Systems: params.Systems, Force: params.Force,
		SkipImages: params.SkipImages, Scope: scope,
	}
	if scope != nil {
		job.Systems = []string{scope.SystemID}
	}
	if err := queueScrapes(&env, []database.ScrapeJob{job}); err != nil {
		return nil, err
	}
	return models.MediaQueuedResponse{Queued: true}, nil
}

//nolint:gocritic // Preserve the existing service resume contract.
func ResumeMediaScrape(env *requests.RequestEnv, operation database.ScrapingOperation) error {
	_, err := startMediaScrapeOperation(env, &operation, nil, true)
	return err
}

func startMediaScrape(env *requests.RequestEnv, params models.MediaScrapeParams) (any, error) {
	return startMediaScrapeWithRunID(env, params, "")
}

func startMediaScrapeWithRunID(env *requests.RequestEnv, params models.MediaScrapeParams, runID string) (any, error) {
	return startMediaScrapeOperation(env, &database.ScrapingOperation{
		ScraperID: params.ScraperID, Systems: params.Systems, Force: params.Force, RunID: runID,
		SkipImages: params.SkipImages,
	}, params.Scope, false)
}

func startMediaScrapeOperation(
	env *requests.RequestEnv,
	request *database.ScrapingOperation,
	requestedScope *models.MediaScrapeScope,
	resume bool,
) (any, error) {
	operation := *request
	if err := operation.Validate(); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid scraping operation options: %w", err)
	}
	params := models.MediaScrapeParams{
		Scope: requestedScope, ScraperID: operation.ScraperID, Systems: operation.Systems, Force: operation.Force,
		SkipImages: operation.SkipImages,
	}
	// A resumed or queued job already carries a resolved scope; a fresh request
	// resolves one from its parameters below.
	scope := operation.Scope
	platformScrapers := env.Platform.Scrapers(env.Config)
	s, ok := platformScrapers[params.ScraperID]
	var startErr error
	switch {
	case !ok:
		startErr = models.ClientErrf(models.ErrorCategoryNotFound, "unknown scraper: %s", params.ScraperID)
	case s.Scrape == nil:
		startErr = fmt.Errorf("scraper %q has no Scrape function", s.ID)
	case operation.FillMissing && !s.SupportsFillMissing:
		startErr = models.ClientErrf(models.ErrorCategoryUnsupported, "scraper %q does not support fill-missing", s.ID)
	case operation.SkipImages && !s.SupportsSkipImages:
		startErr = models.ClientErrf(models.ErrorCategoryUnsupported, "scraper %q does not support skipImages", s.ID)
	}
	if startErr != nil && len(operation.Pending) == 0 && !resume {
		return nil, startErr
	}
	if !resume {
		// Refuse before announcing a run, so a request that cannot start does
		// not replace the reported status. persistStart checks again under the
		// write lease.
		job, err := readStoredScrapeJob(env.Database.MediaDB)
		if err != nil {
			return nil, err
		}
		if job.resumable {
			return nil, errScrapeJobsPending()
		}
	}

	lease, err := startScraping(env.Database.MediaDB, params.ScraperID, params.Force, params.SkipImages)
	if err != nil {
		return nil, err
	}
	leaseOwned := true
	defer func() {
		if leaseOwned {
			lease.Release()
		}
	}()

	// Resolve while holding the indexing exclusion lease so IDs cannot change
	// between validation and the background scraper's selection queries.
	if scope == nil {
		scope, err = resolveScrapeScope(env, params)
	} else {
		err = scope.Validate()
		if err == nil && !scope.Subtree {
			var rows []database.MediaFullRow
			rows, err = env.Database.MediaDB.GetScrapeMedia(env.Context, *scope)
			if err != nil {
				err = fmt.Errorf("find stored scrape media: %w", err)
			}
			// A job whose file has gone can never start, so it ends like one
			// whose scraper has gone and the jobs behind it get their turn.
			// Left stored it would be retried forever and refuse every other
			// scrape.
			if err == nil && len(rows) != 1 && startErr == nil {
				startErr = models.ClientErrf(models.ErrorCategoryMediaNotFound, "stored scrape media no longer exists")
			}
		}
	}
	if err != nil {
		scrapingStatusInstance.clear()
		return nil, err
	}
	if scope != nil {
		params.Systems = []string{scope.SystemID}
	}

	ns := env.State.Notifications
	db := env.Database
	preparingStatus := models.ScrapingStatusResponse{
		ScraperID:          params.ScraperID,
		State:              scrapeStateRunning,
		Scraping:           true,
		Force:              params.Force,
		SkipImages:         params.SkipImages,
		CurrentStepDisplay: ptrIfNotEmpty(preparingMediaScrapeDisplay),
	}
	publishScrapingStatus(ns, &preparingStatus)

	// The durable record has to carry the resolved scope, or a resume after a
	// restart would widen the request back to its whole system.
	operation.Scope, operation.Systems = scope, params.Systems
	if err := scrapingStatusInstance.persistStart(env.Database.MediaDB, &operation, resume); err != nil {
		scrapingStatusInstance.clearIfOwner(params.ScraperID)
		publishScrapingStatus(ns, &models.ScrapingStatusResponse{
			ScraperID:  params.ScraperID,
			State:      scrapeStateFailed,
			Force:      params.Force,
			SkipImages: params.SkipImages,
			Done:       true,
			Error:      "failed to start media scrape",
		})
		return nil, fmt.Errorf("failed to persist scraping operation: %w", err)
	}
	runID := operation.RunID
	// A job carried over from before a restart may have written before it
	// stopped, and nothing in this process counted those writes.
	carriedOver := resume && !ScrapeRunQueuedHere(runID)
	queuedScrapeRuns.remove(runID)
	params.Systems, params.Force = operation.Systems, operation.Force

	// Use app-scoped context — scraping outlives the API request.
	scrapeCtx, cancelFunc := context.WithCancel(env.State.GetContext())
	scrapingStatusInstance.setCancelFunc(cancelFunc)
	// One queued while this run was being admitted found nothing running to
	// stop. It is seen here instead.
	if mediaWork.indexQueued() {
		scrapingStatusInstance.yield(false)
	}

	// Reconcile with current primary-media state before reporting initial
	// paused status. This clears stale pauses left by non-primary media events.
	syncMediaWorkPauserWithActiveMedia(env.Config, env.State.ActiveMedia(), env.ScrapePauser)

	paused := env.ScrapePauser != nil && env.ScrapePauser.IsPaused()
	throttled := env.ScrapePauser != nil && env.ScrapePauser.IsThrottled()
	opts := scraper.ScrapeOptions{
		Scope: scope, Systems: params.Systems, RunID: runID, Force: params.Force,
		FillMissing: operation.FillMissing, SkipImages: operation.SkipImages, Pauser: env.ScrapePauser,
	}
	ch := make(chan scraper.ScrapeUpdate, 32)
	// Scraper startup can read/write the database before it returns a channel
	// producer. Register that work before shutdown can begin draining it.
	db.MediaDB.TrackBackgroundOperation()

	// The request is answered once the job is admitted. Scraper startup, such
	// as finding installed packs, and the initial count read the SD card and
	// the database, which on a MiSTer took longer than a client waits.
	scraperID := params.ScraperID
	leaseOwned = false
	go func() {
		// Runs last: a scrape run's pack and catalog buffers are freed by now.
		defer releaseMediaJobMemory("scrape run")
		// After the lease is free, so whatever this run stepped aside for or
		// kept waiting can start at once.
		defer mediaWork.wake()
		defer lease.Release()
		defer func() { scrapingStatusInstance.clearIfOwner(scraperID) }()
		defer cancelFunc()
		defer db.MediaDB.BackgroundOperationDone()

		metadataWrites := db.MediaDB.MetadataWrites()
		if startErr == nil {
			startErr = s.Scrape(scrapeCtx, env.Config, env.Platform, afero.NewOsFs(), env.Database, opts, nil, ch)
		}
		if startErr != nil && len(operation.Pending) > 0 {
			ch <- scraper.ScrapeUpdate{FatalErr: startErr, Done: true}
			close(ch)
		} else if startErr != nil {
			log.WithLevel(scrapeStartFailureLevel(startErr)).Err(startErr).Str("scraper", scraperID).
				Msg("failed to start scraper")
			yielded, dropped := scrapingStatusInstance.stopReason(scraperID)
			cancelFunc()
			scrapingStatusInstance.clear()
			failureStatus := mediadb.IndexingStatusFailed
			switch {
			case yielded || env.State.GetContext().Err() != nil && !scrapingStatusInstance.userCancelled():
				failureStatus = mediadb.IndexingStatusPending
			case dropped:
				failureStatus = mediadb.IndexingStatusCancelled
			}
			statusErr := scrapingStatusInstance.persistTerminal(env.Database.MediaDB, &operation, failureStatus)
			if statusErr != nil {
				log.Warn().Err(statusErr).Msg("failed to persist scraping failure status")
			}
			switch {
			case yielded:
				// The job is stored as it was, and starts over after the index.
				waiting := queuedScrapingStatus(scraperID, params.Force, params.SkipImages)
				publishScrapingStatus(ns, &waiting)
				return
			case dropped:
				if err := db.MediaDB.ClearScrapingOperation(); err != nil {
					log.Warn().Err(err).Msg("failed to clear cancelled scraping operation")
				}
				publishScrapingStatus(ns, &models.ScrapingStatusResponse{
					ScraperID: scraperID, State: scrapeStateCancelled, Done: true,
					Force: params.Force, SkipImages: params.SkipImages,
				})
				return
			}
			publishScrapingStatus(ns, &models.ScrapingStatusResponse{
				ScraperID:  scraperID,
				State:      scrapeStateFailed,
				Force:      params.Force,
				SkipImages: params.SkipImages,
				Done:       true,
				Error:      "failed to start media scrape",
			})
			return
		}

		initialState := scrapeStateRunning
		if paused {
			initialState = scrapeStatePaused
		}
		initialStatus := models.ScrapingStatusResponse{
			ScraperID:  scraperID,
			State:      initialState,
			Scraping:   true,
			Paused:     paused,
			Throttled:  throttled,
			Force:      params.Force,
			SkipImages: params.SkipImages,
		}
		populateScrapedMediaCountExact(env.State.GetContext(), db, &initialStatus)
		publishScrapingStatus(ns, &initialStatus)

		// The terminal status is held until the tag cache refresh has run, so
		// clients that re-read media.tags on completion see the scraped tags.
		var terminal *models.ScrapingStatusResponse
		publishTerminal := func() {
			if terminal != nil {
				publishScrapingStatus(ns, terminal)
				terminal = nil
			}
		}
		defer publishTerminal()
		// Runs first on every exit: after any run marker cleanup, while the
		// indexing exclusion lease is held and before Close can proceed.
		defer refreshScrapedTags(env.State.GetContext(), db.MediaDB)

		for {
			finalStatus := mediadb.IndexingStatusCompleted
			var receivedDone bool
			var sourceErrs scrapeSourceErrors
			var rowErrs scrapeRowErrors
			notifState := scrapingNotificationState{}
			for update := range ch {
				if update.Done {
					receivedDone = true
				}
				sourceErrs.add(update.Err)
				rowErrs.add(update.Err)
				paused := env.ScrapePauser != nil && env.ScrapePauser.IsPaused()
				throttled := env.ScrapePauser != nil && env.ScrapePauser.IsThrottled()
				status := scrapingStatusFromUpdate(scrapeCtx, scraperID, params.Force, &update, paused, throttled)
				status.SkipImages = params.SkipImages
				if update.FatalErr != nil {
					finalStatus = mediadb.IndexingStatusFailed
				}
				if scrapeCancelled(scrapeCtx, &update) {
					finalStatus = mediadb.IndexingStatusCancelled
				}
				if update.Done {
					populateScrapedMediaCountExact(env.State.GetContext(), db, &status)
					terminal = &status
					continue
				}
				populateScrapedMediaCountCached(env.State.GetContext(), db, &status)
				// Per-item progress is rate-limited so a fast scraper does not
				// flood clients; the status query still sees every update.
				if notifState.shouldSend(&status, time.Now(), progressNotificationInterval) {
					publishScrapingStatus(ns, &status)
				} else {
					scrapingStatusInstance.setLatest(&status)
				}
			}

			dropped := false
			if scrapeCtx.Err() != nil {
				finalStatus = mediadb.IndexingStatusCancelled
				var yielded bool
				yielded, dropped = scrapingStatusInstance.stopReason(scraperID)
				if yielded || env.State.GetContext().Err() != nil && !scrapingStatusInstance.userCancelled() {
					finalStatus = mediadb.IndexingStatusPending
					dropped = false
				}
				if yielded {
					// To a client the scrape is not over, so it is not reported
					// as cancelled.
					waiting := queuedScrapingStatus(scraperID, params.Force, params.SkipImages)
					terminal = &waiting
				}
			}
			operation.Pending = scrapingStatusInstance.withoutDropped(operation.Pending)
			sourceErrs.report(env.State.Inbox())
			rowErrs.report(env.State.Inbox(), scraperDisplayName(env, scraperID))
			// Scrapers write only to a linked row's target. Copying onto the
			// links runs before the counts and caches below are refreshed, so
			// they include it.
			if syncErr := db.MediaDB.SyncLinkedMedia(
				env.State.GetContext(), params.Systems, operation.Scope,
			); syncErr != nil {
				log.Warn().Err(syncErr).Str("scraper", scraperID).Msg("failed to sync linked media after scrape")
				// The links still show what they had before, so the run did not
				// finish. Failing it keeps the operation and its run markers, and
				// the user sees why.
				if finalStatus == mediadb.IndexingStatusCompleted {
					finalStatus = mediadb.IndexingStatusFailed
					failed := scrapingStatusInstance.getLatest()
					if terminal != nil {
						failed = *terminal
					}
					failed.ScraperID = scraperID
					failed.Force = params.Force
					failed.SkipImages = params.SkipImages
					failed.Scraping = false
					failed.Paused = false
					failed.Done = true
					failed.State = scrapeStateFailed
					failed.Error = "failed to update linked games"
					terminal = &failed
				}
			}
			// A scrape can give a game the identity that ties it to its other
			// versions. Only the systems it touched are regrouped.
			groupSystems := params.Systems
			if operation.Scope != nil {
				groupSystems = []string{operation.Scope.SystemID}
			}
			regroupScrapedVersions(env.State.GetContext(), db.MediaDB, scraperID, groupSystems,
				carriedOver || db.MediaDB.MetadataWrites() != metadataWrites)
			if refreshStoredScrapedCounts(env.State.GetContext(), db.MediaDB) && terminal != nil {
				// The terminal count was read before this refresh and may have come
				// from a stale fallback; the refreshed value is the settled one.
				if stored, ok := storedScrapedMediaCount(env.State.GetContext(), db, terminal.ScraperID); ok {
					terminal.TotalScraped = stored
				}
			}
			// A scrape upserts properties and replaces exclusive tags by type,
			// which overwrites a value the user set by hand. Put those back
			// before the caches below are refreshed.
			reapplyMediaUserFieldsAfterScrape(env, db)
			// Scrape writes commit incrementally, so changed artwork must be
			// invalidated on every terminal outcome, including failure/cancellation.
			mediaImageNoImages.clear()
			invalidateChangedScrapeThumbnails(db.MediaDB)

			// Only synthesize a completed notification if the channel closed without
			// a Done=true update and no failure/cancel status was observed.
			// Otherwise the channel already delivered the terminal state, or there is
			// no successful completion to announce.
			if !receivedDone && finalStatus == mediadb.IndexingStatusCompleted {
				terminalStatus := scrapingStatusInstance.getLatest()
				terminalStatus.ScraperID = scraperID
				terminalStatus.Force = params.Force
				terminalStatus.SkipImages = params.SkipImages
				terminalStatus.Scraping = false
				terminalStatus.Done = true
				terminalStatus.Paused = false
				terminalStatus.State = scrapeStateCompleted
				populateScrapedMediaCountExact(env.State.GetContext(), db, &terminalStatus)
				terminal = &terminalStatus
			}
			persistedStatus := finalStatus
			queueContinues := len(operation.Pending) > 0 && (scrapeCtx.Err() == nil || dropped)
			if queueContinues {
				// Until the next queue position is durable, recovery must retain this
				// job's markers and replay its completion rather than lose pending work.
				persistedStatus = mediadb.IndexingStatusPending
			}
			if err := scrapingStatusInstance.persistTerminal(db.MediaDB, &operation, persistedStatus); err != nil {
				log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to persist scraping terminal status")
				return
			}
			if (finalStatus == mediadb.IndexingStatusCancelled && !queueContinues) ||
				(finalStatus == mediadb.IndexingStatusCompleted && len(operation.Pending) == 0) {
				if err := db.MediaDB.ClearScrapingOperation(); err != nil {
					log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to clear scraping operation")
					return
				}
				if (operation.Force || operation.FillMissing) && runID != "" {
					cleanupErr := db.MediaDB.ClearScrapeRunMarkers(env.State.GetContext(), scraperID, runID)
					if cleanupErr != nil {
						log.Warn().Err(cleanupErr).Str("scraper", scraperID).Msg("failed to clear scrape run markers")
					}
				}
			}
			if checkpointScrapingWAL(db.MediaDB, scraperID) {
				// Wake the corruption-recovery watcher, which only observes media-indexing
				// notifications. Scraping status is already terminal here, so recovery won't defer.
				notifications.MediaIndexing(ns, WithMediaCounts(
					&models.IndexingStatusResponse{Exists: true, Indexing: false}, db.MediaDB,
				))
				return
			}
			log.Info().Str("scraper", scraperID).Str("status", finalStatus).Msg("scraper run complete")
			if !queueContinues {
				return
			}
			// A scraper cancelled by name took this run's context with it. The
			// jobs behind it are stored, and the service starts them again.
			advanceCtx := scrapeCtx
			if dropped {
				advanceCtx = env.State.GetContext()
			}
			next, nextErr := scrapingStatusInstance.advance(advanceCtx, db.MediaDB, &operation)
			if nextErr != nil {
				log.Error().Err(nextErr).Msg("failed to advance scraper queue")
				return
			}
			if (operation.Force || operation.FillMissing) && runID != "" {
				cleanupErr := db.MediaDB.ClearScrapeRunMarkers(env.State.GetContext(), scraperID, runID)
				if cleanupErr != nil {
					log.Warn().Err(cleanupErr).Msg("failed to clear completed scrape markers")
				}
			}
			if dropped {
				// advance named the next job's scraper as the owner to clear.
				scraperID = next.ScraperID
				return
			}
			refreshScrapedTags(env.State.GetContext(), db.MediaDB)
			publishTerminal()
			operation = next
			scraperID, runID = operation.ScraperID, operation.RunID
			params.Force, params.SkipImages = operation.Force, operation.SkipImages
			params.Systems = operation.Systems
			if operation.Scope != nil {
				params.Systems = []string{operation.Scope.SystemID}
			}
			// A job this process queued has not run, so it wrote nothing until
			// now. Any other job may be a run an index folded back into the
			// queue after it wrote before a restart.
			carriedOver = !ScrapeRunQueuedHere(runID)
			queuedScrapeRuns.remove(runID)
			metadataWrites = db.MediaDB.MetadataWrites()
			ch = startQueuedScraper(scrapeCtx, env, &operation)
		}
	}()

	return NoContent{}, nil
}

// regroupScrapedVersions regroups the systems a scraper run covered. A run
// that wrote no tag, property or version key, linked-media copy included,
// cannot have changed a group, and a regroup of a large library costs seconds
// on a MiSTer for every scraper in the queue after an index; such a run only
// counts again the systems whose version counts are stale, which a regroup
// would also have done.
func regroupScrapedVersions(
	ctx context.Context, mediaDB database.MediaDBI, scraperID string, systems []string, wrote bool,
) {
	if !wrote {
		log.Debug().Str("scraper", scraperID).Msg("scraper wrote no metadata; version groups unchanged")
		if err := mediaDB.RecomputeVersionCounts(ctx, systems); err != nil {
			log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to recount versions after scrape")
		}
		return
	}
	if err := mediaDB.RecomputeVersionGroups(ctx, systems); err != nil {
		log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to regroup versions after scrape")
	}
}

// checkpointScrapingWAL flushes the WAL after a scraper run. It returns true when the
// checkpoint failure flagged the database corrupt, so the caller can wake the recovery
// watcher; the scrape flow otherwise emits only scraping notifications, which the watcher
// does not observe.
func checkpointScrapingWAL(mediaDB database.MediaDBI, scraperID string) (corrupt bool) {
	started := time.Now()
	if err := mediaDB.WALCheckpoint(); err != nil {
		// A malformed-page failure during the post-scrape checkpoint flags the database
		// corrupt so the recovery flow rebuilds it rather than serving a broken cache.
		corrupt = mediaDB.NoteCorruption(err)
		log.Warn().Err(err).Str("scraper", scraperID).Msg("failed to checkpoint WAL after scraper run")
		return corrupt
	}
	log.Debug().Str("scraper", scraperID).Dur("duration", time.Since(started)).Msg("checkpointed WAL after scraper run")
	return false
}

// HandleMediaScrapeStatus returns the latest known media.scrape status snapshot.
//
//nolint:gocritic // API handler signature; large env param cannot be passed by pointer
func HandleMediaScrapeStatus(env requests.RequestEnv) (any, error) {
	status, running := scrapingStatusInstance.getLatestAndRunning()
	if !running && (!status.Scraping || status.Queued) {
		// Jobs queued by indexing, or left for resume, are reported ahead of
		// the last finished run: a new scrape is refused until they run.
		if persisted, ok := persistedScrapingStatus(env); ok {
			status = persisted
		} else if job, ok := mediaWork.firstScrape(); ok {
			status = queuedScrapingStatus(job.ScraperID, job.Force, job.SkipImages)
		} else if status.Queued {
			status = models.ScrapingStatusResponse{}
		}
	}
	if status.State == "" {
		status.State = scrapeStateIdle
		if status.Scraping {
			status.State = scrapeStateRunning
		}
	}
	if status.Scraping && env.ScrapePauser != nil {
		status.Paused = env.ScrapePauser.IsPaused()
		status.Throttled = env.ScrapePauser.IsThrottled()
		status.State = scrapeStateRunning
		if status.Paused {
			status.State = scrapeStatePaused
		}
	}
	if env.Database == nil || env.Database.MediaDB == nil {
		return status, nil
	}

	countCtx, cancel := scrapeCountStatusContext(env.Context)
	defer cancel()
	populateScrapedMediaCount(countCtx, env.Database, &status)

	return status, nil
}

// HandleMediaScrapeCancel cancels the currently running media.scrape operation.
//
//nolint:gocritic // API handler signature; large env param cannot be passed by pointer
func persistedScrapingStatus(env requests.RequestEnv) (models.ScrapingStatusResponse, bool) {
	if env.Database == nil || env.Database.MediaDB == nil {
		return models.ScrapingStatusResponse{}, false
	}
	status, err := env.Database.MediaDB.GetScrapingStatus()
	if err != nil || (status != mediadb.IndexingStatusRunning && status != mediadb.IndexingStatusPending) {
		return models.ScrapingStatusResponse{}, false
	}
	operation, found, err := env.Database.MediaDB.GetScrapingOperation()
	// The operation's own status wins over the legacy one, which can be left
	// running when its write fails after the operation recorded the outcome.
	if err != nil || !found || operation.ScraperID == "" || !operation.IsResumable(status) {
		return models.ScrapingStatusResponse{}, false
	}
	return queuedScrapingStatus(operation.ScraperID, operation.Force, operation.SkipImages), true
}

// queuedScrapingStatus reports a scrape that is waiting for its turn.
func queuedScrapingStatus(scraperID string, force, skipImages bool) models.ScrapingStatusResponse {
	return models.ScrapingStatusResponse{
		ScraperID: scraperID, Scraping: true, State: scrapeStateRunning, Queued: true,
		Force: force, SkipImages: skipImages,
	}
}

func HandleMediaScrapeCancel(env requests.RequestEnv) (any, error) { //nolint:gocritic // API handler signature
	var db database.MediaDBI
	if env.Database != nil {
		db = env.Database.MediaDB
	}
	var params models.MediaScrapeCancelParams
	if len(env.Params) > 0 {
		if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
	}
	dequeued := mediaWork.dropScrapes(env.Database, params.ScraperID)
	var cancelled bool
	var err error
	if params.ScraperID != "" {
		cancelled, err = scrapingStatusInstance.dropScraper(db, params.ScraperID)
	} else {
		cancelled, err = scrapingStatusInstance.cancelPersisted(db)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to persist scraping cancellation: %w", err)
	}
	cancelled = cancelled || dequeued
	if cancelled {
		return map[string]any{"message": "scraping cancelled"}, nil
	}
	return map[string]any{"message": "no scraping operation is currently running"}, nil
}

// HandleMediaScrapeResume manually resumes a paused media.scrape operation.
//
//nolint:gocritic // API handler signature; large env param cannot be passed by pointer
func HandleMediaScrapeResume(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received media scrape resume request")

	if env.ScrapePauser == nil || !env.ScrapePauser.IsPaused() {
		return map[string]any{"message": "Media scraping is not paused"}, nil
	}

	env.ScrapePauser.Resume()
	if scrapingStatusInstance.isRunning() {
		PublishScrapePauseStatus(env.State.Notifications, false, false)
	}
	log.Info().Msg("media scraping manually resumed")

	return map[string]any{"message": "Media scraping resumed"}, nil
}

// HandleScrapers returns the list of registered scrapers with their IDs and
// human-readable names.
//
//nolint:gocritic // API handler signature; large env param cannot be passed by pointer
func HandleScrapers(env requests.RequestEnv) (any, error) {
	platformScrapers := env.Platform.Scrapers(env.Config)
	infos := make([]models.ScraperInfo, 0, len(platformScrapers))
	for _, s := range platformScrapers {
		// An unset list means every system; clients expect an array, not null.
		supported := s.SupportedSystemIDs
		if supported == nil {
			supported = []string{}
		}
		infos = append(infos, models.ScraperInfo{
			ID:                 s.ID,
			Name:               s.Name,
			SupportedSystems:   supported,
			SupportsSkipImages: s.SupportsSkipImages,
		})
	}
	// The platform returns a map; sorting by name keeps the list stable
	// between calls and in the order a client shows it.
	slices.SortFunc(infos, func(a, b models.ScraperInfo) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return models.ScrapersResponse{Scrapers: infos}, nil
}

// scrapeStartFailureLevel is the level a scraper that failed to start logs
// at. A source with no server set, or one that cannot be reached, is the
// user's setup rather than a Core fault.
func scrapeStartFailureLevel(err error) zerolog.Level {
	if errors.Is(err, platforms.ErrScannerSourceUnreachable) {
		return zerolog.WarnLevel
	}
	return zerolog.ErrorLevel
}

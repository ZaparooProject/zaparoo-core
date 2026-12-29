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
	"errors"
	"fmt"
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/google/uuid"
	"github.com/spf13/afero"
)

var errScrapeJobRetired = errors.New("scrape job was cancelled or replaced before recovery")

// IsScrapeJobRetired reports whether a scrape resume found its job cancelled or
// replaced, so there was nothing left to resume.
func IsScrapeJobRetired(err error) bool {
	return errors.Is(err, errScrapeJobRetired)
}

func errScrapeJobsPending() error {
	return models.ClientErrf(models.ErrorCategoryBusy,
		"scraping jobs are pending; cancel them before starting another scrape")
}

// storedScrapeJob is the durable scrape job and whether it is still waiting
// to run or resume.
type storedScrapeJob struct {
	operation database.ScrapingOperation
	found     bool
	resumable bool
}

func readStoredScrapeJob(db database.MediaDBI) (storedScrapeJob, error) {
	operation, found, err := db.GetScrapingOperation()
	if err != nil {
		return storedScrapeJob{}, fmt.Errorf("read pending scrape jobs: %w", err)
	}
	job := storedScrapeJob{operation: operation, found: found}
	if !found {
		return job, nil
	}
	status := operation.Status
	if operation.Version == 0 || status == "" {
		status, err = db.GetScrapingStatus()
		if err != nil {
			return job, fmt.Errorf("read pending scrape status: %w", err)
		}
	}
	job.resumable = operation.IsResumable(status)
	return job, nil
}

// persistStart rechecks recovery after acquiring the write lease. Cancellation
// and queue acceptance use the same mutex, so stale recovery cannot revive work.
func (s *scrapingStatus) persistStart(db database.MediaDBI, operation *database.ScrapingOperation, resume bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelRequested {
		return context.Canceled
	}
	job, err := readStoredScrapeJob(db)
	if err != nil {
		return err
	}
	stored := job.operation
	if resume && (!job.found || stored.ScraperID != operation.ScraperID || stored.RunID != operation.RunID) {
		return errScrapeJobRetired
	}
	if job.found {
		if resume {
			if !job.resumable {
				return errScrapeJobRetired
			}
			*operation = stored
		} else if job.resumable {
			return errScrapeJobsPending()
		}
	}
	if err := operation.Validate(); err != nil {
		return fmt.Errorf("validate scrape job: %w", err)
	}
	if operation.RunID == "" && (operation.Force || operation.FillMissing) {
		operation.RunID = uuid.NewString()
	}
	// Legacy records are upgraded when admitted, not interpreted as a
	// different kind of worker or given different cancellation semantics.
	operation.Version = 1
	operation.Status = mediadb.IndexingStatusRunning
	if err := db.SetScrapingOperation(*operation); err != nil {
		return fmt.Errorf("persist scrape job: %w", err)
	}
	s.force, s.skipImages, s.fillMissing = operation.Force, operation.SkipImages, operation.FillMissing
	if err := db.SetScrapingStatus(mediadb.IndexingStatusRunning); err != nil {
		return fmt.Errorf("failed to persist scraping status: %w", err)
	}
	return nil
}

func (s *scrapingStatus) cancelPersisted(db database.MediaDBI) (bool, error) {
	if db == nil {
		return s.cancel(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.cancelLocked()
	op, found, err := db.GetScrapingOperation()
	if err != nil {
		return active, fmt.Errorf("read scrape jobs for cancellation: %w", err)
	}
	if !active && !found {
		return false, nil
	}
	if found && op.Version == 1 {
		op.Status = mediadb.IndexingStatusCancelled
		if err := db.SetScrapingOperation(op); err != nil {
			return true, fmt.Errorf("cancel scrape jobs: %w", err)
		}
	}
	statusErr := db.SetScrapingStatus(mediadb.IndexingStatusCancelled)
	clearErr := db.ClearScrapingOperation()
	return true, errors.Join(statusErr, clearErr)
}

// withoutDropped leaves out the jobs of scrapers cancelled by name.
func (s *scrapingStatus) withoutDropped(jobs []database.ScrapeJob) []database.ScrapeJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.withoutDroppedLocked(jobs)
}

func (s *scrapingStatus) withoutDroppedLocked(jobs []database.ScrapeJob) []database.ScrapeJob {
	if len(s.dropped) == 0 {
		return jobs
	}
	return slices.DeleteFunc(slices.Clone(jobs), func(job database.ScrapeJob) bool {
		_, dropped := s.dropped[job.ScraperID]
		return dropped
	})
}

// dropScraper cancels one scraper's runs and leaves the rest of the queue. A
// running worker owns the stored job, so it is told and stores the result;
// otherwise the stored job is rewritten here.
func (s *scrapingStatus) dropScraper(db database.MediaDBI, scraperID string) (bool, error) {
	if db == nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, err := readStoredScrapeJob(db)
	if err != nil {
		return false, err
	}
	jobs := append([]database.ScrapeJob{operationJob(&job.operation)}, job.operation.Pending...)
	kept := slices.DeleteFunc(slices.Clone(jobs), func(j database.ScrapeJob) bool { return j.ScraperID == scraperID })
	if s.running {
		if s.dropped == nil {
			s.dropped = make(map[string]struct{})
		}
		s.dropped[scraperID] = struct{}{}
		// Stored too: the run may step aside or be cut short before it moves
		// on, and whatever resumes it reads the stored jobs.
		if job.found && len(kept) < len(jobs) && s.scraperID != scraperID {
			job.operation.Pending = kept[1:]
			if err := db.SetScrapingOperation(job.operation); err != nil {
				return true, fmt.Errorf("persist scrape jobs after cancellation: %w", err)
			}
		}
		if s.scraperID == scraperID && s.cancelFunc != nil {
			s.cancelFunc()
		}
		return s.scraperID == scraperID || job.found && len(kept) < len(jobs), nil
	}
	if !job.found || !job.resumable || len(kept) == len(jobs) {
		return false, nil
	}
	if len(kept) == 0 {
		return true, errors.Join(
			db.SetScrapingStatus(mediadb.IndexingStatusCancelled), db.ClearScrapingOperation())
	}
	if err := db.SetScrapingOperation(pendingOperation(kept)); err != nil {
		return true, fmt.Errorf("persist scrape jobs after cancellation: %w", err)
	}
	return true, nil
}

// operationJob is the job an operation is on, as a queue entry.
func operationJob(op *database.ScrapingOperation) database.ScrapeJob {
	return database.ScrapeJob{
		ScraperID: op.ScraperID, RunID: op.RunID,
		Systems: op.Systems, Force: op.Force, FillMissing: op.FillMissing, SkipImages: op.SkipImages,
		// Dropping the scope would turn a single-file request into a scrape
		// of the whole system.
		Scope: op.Scope,
	}
}

// pendingOperation stores jobs as an operation waiting on the first of them.
func pendingOperation(jobs []database.ScrapeJob) database.ScrapingOperation {
	first := jobs[0]
	return database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: first.ScraperID, Systems: first.Systems, RunID: first.RunID, Force: first.Force,
		FillMissing: first.FillMissing, SkipImages: first.SkipImages, Pending: jobs[1:],
		// The head becomes the current operation again, scope included.
		Scope: first.Scope,
	}
}

// persistTerminal keeps versioned failure/shutdown state in the job record.
// Completed records are deleted before their markers can be retired.
func (s *scrapingStatus) persistTerminal(
	db database.MediaDBI, operation *database.ScrapingOperation, status string,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelRequested {
		status = mediadb.IndexingStatusCancelled
	}
	if operation.Version == 1 && (status == mediadb.IndexingStatusFailed ||
		status == mediadb.IndexingStatusPending && !operation.IsResumable("")) {
		operation.Status = status
		if err := db.SetScrapingOperation(*operation); err != nil {
			return fmt.Errorf("persist terminal scrape job: %w", err)
		}
	}
	if err := db.SetScrapingStatus(status); err != nil {
		return fmt.Errorf("persist terminal scrape status: %w", err)
	}
	return nil
}

// advance serializes queue persistence with explicit cancellation. The worker
// retains the same context, pauser and write lease across ordinary scrape jobs.
func (s *scrapingStatus) advance(
	ctx context.Context, db database.MediaDBI, current *database.ScrapingOperation,
) (database.ScrapingOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelRequested || ctx.Err() != nil {
		return database.ScrapingOperation{}, context.Canceled
	}
	pending := s.withoutDroppedLocked(current.Pending)
	if len(pending) == 0 {
		return database.ScrapingOperation{}, errors.New("scraper queue is empty")
	}
	job := pending[0]
	next := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: job.ScraperID, Systems: job.Systems, Force: job.Force,
		FillMissing: job.FillMissing, SkipImages: job.SkipImages, RunID: job.RunID, Pending: pending[1:],
		// Without this a queued single-file request is promoted to a
		// whole-system scrape when its turn comes.
		Scope: job.Scope,
	}
	if next.RunID == "" && (next.Force || next.FillMissing) {
		next.RunID = uuid.NewString()
	}
	if err := db.SetScrapingOperation(next); err != nil {
		return database.ScrapingOperation{}, fmt.Errorf("persist next scrape job: %w", err)
	}
	s.scraperID, s.force, s.skipImages = next.ScraperID, next.Force, next.SkipImages
	s.fillMissing = next.FillMissing
	s.countCache = scrapedCountCache{}
	return next, nil
}

func startQueuedScraper(
	ctx context.Context, env *requests.RequestEnv, operation *database.ScrapingOperation,
) chan scraper.ScrapeUpdate {
	ch := make(chan scraper.ScrapeUpdate, 32)
	fail := func(err error) chan scraper.ScrapeUpdate {
		ch <- scraper.ScrapeUpdate{Done: true, FatalErr: err}
		close(ch)
		return ch
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	s, ok := env.Platform.Scrapers(env.Config)[operation.ScraperID]
	if !ok || s.Scrape == nil {
		return fail(fmt.Errorf("scraper %q is unavailable", operation.ScraperID))
	}
	if operation.FillMissing && (operation.Force || !s.SupportsFillMissing) {
		return fail(fmt.Errorf("scraper %q cannot apply requested fill-missing policy", operation.ScraperID))
	}
	if operation.SkipImages && !s.SupportsSkipImages {
		return fail(fmt.Errorf("scraper %q does not support skipImages", operation.ScraperID))
	}
	publishScrapingStatus(env.State.Notifications, &models.ScrapingStatusResponse{
		ScraperID: operation.ScraperID, Force: operation.Force, SkipImages: operation.SkipImages,
		Scraping: true, State: scrapeStateRunning,
		Paused:             env.ScrapePauser != nil && env.ScrapePauser.IsPaused(),
		Throttled:          env.ScrapePauser != nil && env.ScrapePauser.IsThrottled(),
		CurrentStepDisplay: ptrIfNotEmpty(preparingMediaScrapeDisplay),
	})
	opts := scraper.ScrapeOptions{
		Scope: operation.Scope, Systems: operation.Systems, RunID: operation.RunID, Force: operation.Force,
		FillMissing: operation.FillMissing, SkipImages: operation.SkipImages, Pauser: env.ScrapePauser,
	}
	if err := s.Scrape(ctx, env.Config, env.Platform, afero.NewOsFs(), env.Database, opts, nil, ch); err != nil {
		return fail(err)
	}
	return ch
}

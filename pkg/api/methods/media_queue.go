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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

const (
	mediaQueueSaveAttempts = 30
	mediaQueueSaveDelay    = 2 * time.Second
	// maxQueuedScrapes bounds what clients can leave waiting. The stored
	// scrape queue these jobs join has the same order of limit.
	maxQueuedScrapes = 32
)

// queuedIndex is one more index to run. Any number of requests made while
// another job is running become one: every system any of them named.
type queuedIndex struct {
	// Systems is empty for every system.
	Systems []string `json:"systems,omitempty"`
}

// queuedMediaWork is the stored form of what is waiting.
type queuedMediaWork struct {
	Index   *queuedIndex         `json:"index,omitempty"`
	Scrapes []database.ScrapeJob `json:"scrapes,omitempty"`
}

// mediaWorkQueue holds media requests made with "queue" while another media
// job owned the database. The service watcher starts them once it is free, an
// index ahead of any scrape.
//
// Memory is what this process acts on. The stored copy is only for a restart
// and is written behind the request, because the running job can hold the
// database's write lock for longer than a client waits.
type mediaWorkQueue struct {
	wakeCh  chan struct{}
	index   *queuedIndex
	scrapes []database.ScrapeJob
	mu      syncutil.Mutex
	dirty   bool
	saving  bool
}

func newMediaWorkQueue() *mediaWorkQueue {
	return &mediaWorkQueue{wakeCh: make(chan struct{}, 1)}
}

var mediaWork = newMediaWorkQueue()

// MediaWorkQueued signals that queued media work may be able to start.
func MediaWorkQueued() <-chan struct{} {
	return mediaWork.wakeCh
}

// IsIndexQueued reports whether an index waits to run.
func IsIndexQueued() bool {
	return mediaWork.indexQueued()
}

// ClearQueuedMediaWork forgets everything waiting - used for testing.
func ClearQueuedMediaWork() {
	mediaWork.mu.Lock()
	defer mediaWork.mu.Unlock()
	mediaWork.index, mediaWork.scrapes = nil, nil
	select {
	case <-mediaWork.wakeCh:
	default:
	}
}

func (q *mediaWorkQueue) wake() {
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

// addIndex merges a request into the one index that is waiting. An empty list
// asks for every system.
func (q *mediaWorkQueue) addIndex(systems []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.index == nil {
		q.index = &queuedIndex{Systems: slices.Clone(systems)}
		return
	}
	if len(q.index.Systems) == 0 || len(systems) == 0 {
		q.index.Systems = nil
		return
	}
	for _, id := range systems {
		if !slices.Contains(q.index.Systems, id) {
			q.index.Systems = append(q.index.Systems, id)
		}
	}
}

func (q *mediaWorkQueue) takeIndex() *queuedIndex {
	q.mu.Lock()
	defer q.mu.Unlock()
	index := q.index
	q.index = nil
	return index
}

func (q *mediaWorkQueue) indexQueued() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.index != nil
}

// addScrapes queues jobs, dropping any that already wait.
func (q *mediaWorkQueue) addScrapes(jobs []database.ScrapeJob) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	queued := slices.Clone(q.scrapes)
	for i := range jobs {
		if !slices.ContainsFunc(queued, func(job database.ScrapeJob) bool {
			return sameScrapeJob(&job, &jobs[i])
		}) {
			queued = append(queued, jobs[i])
		}
	}
	if len(queued) > maxQueuedScrapes {
		return models.ClientErrf(models.ErrorCategoryBusy, "too many scrapes are already queued")
	}
	q.scrapes = queued
	return nil
}

func (q *mediaWorkQueue) takeScrapes() []database.ScrapeJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := q.scrapes
	q.scrapes = nil
	return jobs
}

func (q *mediaWorkQueue) firstScrape() (database.ScrapeJob, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.scrapes) == 0 {
		return database.ScrapeJob{}, false
	}
	return q.scrapes[0], true
}

// dropScrapes forgets waiting scrapes, all of them or one scraper's, and
// reports whether there were any.
func (q *mediaWorkQueue) dropScrapes(scraperID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	before := len(q.scrapes)
	q.scrapes = slices.DeleteFunc(q.scrapes, func(job database.ScrapeJob) bool {
		return scraperID == "" || job.ScraperID == scraperID
	})
	return len(q.scrapes) != before
}

func (q *mediaWorkQueue) encode() (string, error) {
	if q.index == nil && len(q.scrapes) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(queuedMediaWork{Index: q.index, Scrapes: q.scrapes})
	if err != nil {
		return "", fmt.Errorf("encode queued media work: %w", err)
	}
	return string(raw), nil
}

// save stores the queue in the background. One writer runs at a time and
// always stores the latest state.
func (q *mediaWorkQueue) save(ctx context.Context, db database.MediaDBI) {
	q.mu.Lock()
	q.dirty = true
	if q.saving {
		q.mu.Unlock()
		return
	}
	q.saving = true
	q.mu.Unlock()

	db.TrackBackgroundOperation()
	go func() {
		defer db.BackgroundOperationDone()
		for attempt := 0; ; {
			q.mu.Lock()
			if !q.dirty || attempt >= mediaQueueSaveAttempts || ctx.Err() != nil {
				q.saving = false
				q.mu.Unlock()
				return
			}
			q.dirty = false
			raw, err := q.encode()
			q.mu.Unlock()
			if err == nil {
				err = db.SetQueuedMediaWork(raw)
			}
			if err == nil {
				continue
			}
			attempt++
			log.Debug().Err(err).Int("attempt", attempt).Msg("queued media work not stored yet")
			q.mu.Lock()
			q.dirty = true
			q.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-time.After(mediaQueueSaveDelay):
			}
		}
	}()
}

// RestoreQueuedMediaWork loads what was still waiting when Core last stopped.
func RestoreQueuedMediaWork(db database.MediaDBI) {
	raw, err := db.GetQueuedMediaWork()
	if err != nil {
		log.Warn().Err(err).Msg("failed to read queued media work")
		return
	}
	if raw == "" {
		return
	}
	var stored queuedMediaWork
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		log.Warn().Err(err).Msg("ignoring unreadable queued media work")
		return
	}
	if stored.Index != nil {
		mediaWork.addIndex(stored.Index.Systems)
	}
	if err := mediaWork.addScrapes(stored.Scrapes); err != nil {
		log.Warn().Err(err).Msg("ignoring queued scrapes")
	}
	log.Info().Bool("index", stored.Index != nil).Int("scrapes", len(stored.Scrapes)).
		Msg("restored queued media work")
	mediaWork.wake()
}

func isMediaBusy(err error) bool {
	return errors.Is(err, database.ErrMediaWriteConflict) ||
		models.ErrorCategoryOf(err) == models.ErrorCategoryBusy
}

// queueIndex leaves an index waiting for the job that refused it. A scrape
// steps aside and carries on afterwards: a scan takes seconds to minutes and
// art for a library can take hours, and games the user just added should not
// wait for art.
func queueIndex(env *requests.RequestEnv, systems []string) models.MediaQueuedResponse {
	mediaWork.addIndex(systems)
	if scrapingStatusInstance.yield(false) {
		log.Info().Msg("media scraping is stepping aside for a queued index")
	}
	mediaWork.save(env.State.GetContext(), env.Database.MediaDB)
	mediaWork.wake()
	return models.MediaQueuedResponse{Queued: true}
}

// queueScrapes leaves scrapes waiting for the job that refused them. One the
// user asked for goes ahead of the fill-missing runs an index queued, so such
// a run steps aside for it.
func queueScrapes(env *requests.RequestEnv, jobs []database.ScrapeJob) error {
	if err := mediaWork.addScrapes(jobs); err != nil {
		return err
	}
	if slices.ContainsFunc(jobs, func(job database.ScrapeJob) bool { return !job.FillMissing }) {
		scrapingStatusInstance.yield(true)
	}
	mediaWork.save(env.State.GetContext(), env.Database.MediaDB)
	mediaWork.wake()
	return nil
}

// StartQueuedMediaWork moves waiting work along while no media job is
// running. It starts a queued index, or adds queued scrapes to the stored
// scrape jobs for the caller to start.
func StartQueuedMediaWork(env *requests.RequestEnv) (indexing, scrapes bool) {
	db := env.Database.MediaDB
	if index := mediaWork.takeIndex(); index != nil {
		err := startQueuedIndex(env, index)
		switch {
		case err == nil:
			mediaWork.save(env.State.GetContext(), db)
			return true, false
		case isMediaBusy(err):
			mediaWork.addIndex(index.Systems)
			return false, false
		default:
			mediaWork.save(env.State.GetContext(), db)
			log.WithLevel(database.StorageFailureLevel(err)).Err(err).Msg("failed to start queued media indexing")
			notifications.MediaIndexing(env.State.Notifications, indexingFailedStatus(db, 0, err))
		}
	}
	jobs := mediaWork.takeScrapes()
	if len(jobs) == 0 {
		return false, false
	}
	if err := enqueueScrapeJobs(db, jobs, env.Platform.Scrapers(env.Config)); err != nil {
		log.Warn().Err(err).Msg("failed to add queued scrapes to the stored jobs")
		if addErr := mediaWork.addScrapes(jobs); addErr != nil {
			log.Warn().Err(addErr).Msg("dropping queued scrapes")
		}
		return false, false
	}
	mediaWork.save(env.State.GetContext(), db)
	return false, true
}

func startQueuedIndex(env *requests.RequestEnv, index *queuedIndex) error {
	systems, err := resolveSystems(index.Systems, false)
	if err != nil {
		return err
	}
	log.Info().Strs("systems", index.Systems).Msg("starting queued media indexing")
	selective := len(index.Systems) > 0 && len(systems) < len(systemdefs.AllSystems())
	return startRequestedIndex(env, systems, selective, false)
}

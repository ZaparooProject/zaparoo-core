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
	"encoding/json"
	"errors"
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// maxQueuedScrapes bounds what clients can leave waiting. The stored scrape
// jobs these join have the same order of limit.
const maxQueuedScrapes = 32

// queuedIndex is one more index to run. Any number of requests made while
// another job is running become one: every system any of them named.
type queuedIndex struct {
	// Systems is empty for every system.
	Systems []string `json:"systems,omitempty"`
}

func (q *queuedIndex) merge(other *queuedIndex) *queuedIndex {
	switch {
	case q == nil:
		return other
	case other == nil:
		return q
	case len(q.Systems) == 0 || len(other.Systems) == 0:
		return &queuedIndex{}
	}
	merged := &queuedIndex{Systems: slices.Clone(q.Systems)}
	for _, id := range other.Systems {
		if !slices.Contains(merged.Systems, id) {
			merged.Systems = append(merged.Systems, id)
		}
	}
	return merged
}

// queuedMediaWork is the stored form of what is waiting.
type queuedMediaWork struct {
	Index   *queuedIndex         `json:"index,omitempty"`
	Scrapes []database.ScrapeJob `json:"scrapes,omitempty"`
}

// mediaWorkQueue holds media requests made with "queue" while another media
// job owned the database. The service watcher starts them once it is free, an
// index ahead of any scrape. Every change is stored as it is made.
//
// Its lock may be held while taking scrapingStatus's, never the other way.
type mediaWorkQueue struct {
	wakeCh chan struct{}
	index  *queuedIndex
	// starting is the index the watcher has taken to start. It still counts as
	// waiting, for a cancellation and for the stored copy, until it has.
	starting *queuedIndex
	scrapes  []database.ScrapeJob
	mu       syncutil.Mutex
}

var mediaWork = &mediaWorkQueue{wakeCh: make(chan struct{}, 1)}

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
	mediaWork.index, mediaWork.starting, mediaWork.scrapes = nil, nil, nil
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

// storeLocked keeps the queue for a restart. What waits runs without it, so a
// failure is only logged.
func (q *mediaWorkQueue) storeLocked(db *database.Database) {
	if db == nil || db.UserDB == nil {
		return
	}
	index := q.index.merge(q.starting)
	var err error
	if index == nil && len(q.scrapes) == 0 {
		err = db.UserDB.DeleteDeviceState(database.DeviceStateKeyQueuedMediaWork)
	} else {
		var raw []byte
		raw, err = json.Marshal(queuedMediaWork{Index: index, Scrapes: q.scrapes})
		if err == nil {
			err = db.UserDB.SetDeviceState(database.DeviceStateKeyQueuedMediaWork, string(raw))
		}
	}
	if err != nil {
		log.Warn().Err(err).Msg("failed to store queued media work")
	}
}

// addIndex merges a request into the one index that is waiting. An empty list
// asks for every system.
func (q *mediaWorkQueue) addIndex(db *database.Database, systems []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.index = q.index.merge(&queuedIndex{Systems: slices.Clone(systems)})
	q.storeLocked(db)
}

func (q *mediaWorkQueue) indexQueued() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.index != nil
}

// takeIndex hands the waiting index to the watcher to start, or nil.
// indexStarted or returnIndex follows.
func (q *mediaWorkQueue) takeIndex() *queuedIndex {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.starting, q.index = q.index, nil
	return q.starting
}

// indexStarted ends the taken index's wait. It reports false when it was
// cancelled while it was starting.
func (q *mediaWorkQueue) indexStarted(db *database.Database) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.starting != nil
	q.starting = nil
	q.storeLocked(db)
	return kept
}

// returnIndex puts back an index that could not start yet, unless it was
// cancelled meanwhile.
func (q *mediaWorkQueue) returnIndex() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.index, q.starting = q.index.merge(q.starting), nil
}

// dropIndex forgets the waiting index and reports whether there was one.
func (q *mediaWorkQueue) dropIndex(db *database.Database) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.index == nil && q.starting == nil {
		return false
	}
	q.index, q.starting = nil, nil
	q.storeLocked(db)
	return true
}

// addScrapes queues jobs, dropping any that already wait.
func (q *mediaWorkQueue) addScrapes(db *database.Database, jobs []database.ScrapeJob) error {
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
	q.storeLocked(db)
	return nil
}

func (q *mediaWorkQueue) firstScrape() (database.ScrapeJob, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.scrapes) == 0 {
		return database.ScrapeJob{}, false
	}
	return q.scrapes[0], true
}

// moveScrapes hands every waiting scrape to store. They stay queued when it
// fails. The lock is held throughout, so a cancellation finds them in one
// place or the other.
func (q *mediaWorkQueue) moveScrapes(
	db *database.Database, store func([]database.ScrapeJob) error,
) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.scrapes) == 0 {
		return false, nil
	}
	if err := store(q.scrapes); err != nil {
		return false, err
	}
	q.scrapes = nil
	q.storeLocked(db)
	return true, nil
}

// dropScrapes forgets waiting scrapes, all of them or one scraper's, and
// reports whether there were any.
func (q *mediaWorkQueue) dropScrapes(db *database.Database, scraperID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	before := len(q.scrapes)
	q.scrapes = slices.DeleteFunc(q.scrapes, func(job database.ScrapeJob) bool {
		return scraperID == "" || job.ScraperID == scraperID
	})
	if len(q.scrapes) == before {
		return false
	}
	q.storeLocked(db)
	return true
}

// RestoreQueuedMediaWork loads what was still waiting when Core last stopped.
func RestoreQueuedMediaWork(db *database.Database) {
	if db == nil || db.UserDB == nil {
		return
	}
	raw, found, err := db.UserDB.GetDeviceState(database.DeviceStateKeyQueuedMediaWork)
	if err != nil {
		log.Warn().Err(err).Msg("failed to read queued media work")
		return
	}
	if !found || raw == "" {
		return
	}
	var stored queuedMediaWork
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		log.Warn().Err(err).Msg("ignoring unreadable queued media work")
		return
	}
	mediaWork.mu.Lock()
	mediaWork.index = mediaWork.index.merge(stored.Index)
	mediaWork.scrapes = append(mediaWork.scrapes, stored.Scrapes...)
	mediaWork.mu.Unlock()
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
	mediaWork.addIndex(env.Database, systems)
	if scrapingStatusInstance.yield(false) {
		log.Info().Msg("media scraping is stepping aside for a queued index")
	}
	mediaWork.wake()
	return models.MediaQueuedResponse{Queued: true}
}

// queueScrapes leaves scrapes waiting for the job that refused them. One the
// user asked for goes ahead of the fill-missing runs an index queued, so such
// a run steps aside for it.
func queueScrapes(env *requests.RequestEnv, jobs []database.ScrapeJob) error {
	if err := mediaWork.addScrapes(env.Database, jobs); err != nil {
		return err
	}
	if slices.ContainsFunc(jobs, func(job database.ScrapeJob) bool { return !job.FillMissing }) {
		scrapingStatusInstance.yield(true)
	}
	mediaWork.wake()
	return nil
}

// StartQueuedMediaWork moves waiting work along while no media job is
// running. It starts a queued index, or adds queued scrapes to the stored
// scrape jobs for the caller to start.
func StartQueuedMediaWork(env *requests.RequestEnv) (indexing, scrapes bool) {
	if index := mediaWork.takeIndex(); index != nil {
		err := startQueuedIndex(env, index)
		if err != nil && isMediaBusy(err) {
			mediaWork.returnIndex()
			// Whatever got in first may be a scrape, which gives way.
			scrapingStatusInstance.yield(false)
			return false, false
		}
		kept := mediaWork.indexStarted(env.Database)
		if err == nil {
			if !kept {
				statusInstance.cancel()
			}
			return true, false
		}
		log.WithLevel(database.StorageFailureLevel(err)).Err(err).Msg("failed to start queued media indexing")
		notifications.MediaIndexing(
			env.State.Notifications, indexingFailedStatus(env.Database.MediaDB, 0, err))
	}
	moved, err := mediaWork.moveScrapes(env.Database, func(jobs []database.ScrapeJob) error {
		return enqueueScrapeJobs(env.Database.MediaDB, jobs, env.Platform.Scrapers(env.Config))
	})
	if err != nil {
		log.Warn().Err(err).Msg("failed to add queued scrapes to the stored jobs")
	}
	return false, moved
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

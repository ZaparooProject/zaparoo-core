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
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/spf13/afero"
	assertmock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// regroupJob is one scraper in a queue run by runRegroupQueue: whether it
// writes metadata, whether the user cancels the run while it scrapes, and,
// for a job behind the first, whether its run is one carried over from
// before a restart rather than one this process queued.
type regroupJob struct {
	id          string
	system      string
	writes      bool
	cancel      bool
	carriedOver bool
}

// regroupCalls is what the post-scrape step did for each system, and the
// runs still reported as only queued once their scraper had started.
type regroupCalls struct {
	regrouped     []string
	recounted     []string
	queuedRunning []string
	mu            syncutil.Mutex
}

// runRegroupQueue runs jobs as one queue resumed from op's stored state and
// returns which systems were regrouped and which only recounted. The
// database's write counter moves only when a job writes.
func runRegroupQueue(t *testing.T, runID string, jobs []regroupJob) *regroupCalls {
	t.Helper()
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	db := testhelpers.NewMockMediaDBI()
	var writes atomic.Uint64
	db.On("MetadataWrites").Return(writes.Load)
	calls := &regroupCalls{}
	db.On("RecomputeVersionGroups", assertmock.Anything, assertmock.Anything).Run(func(args assertmock.Arguments) {
		calls.mu.Lock()
		defer calls.mu.Unlock()
		if systems, ok := args.Get(1).([]string); ok {
			calls.regrouped = append(calls.regrouped, systems...)
		}
	}).Return(nil)
	db.On("RecomputeVersionCounts", assertmock.Anything, assertmock.Anything).Run(func(args assertmock.Arguments) {
		calls.mu.Lock()
		defer calls.mu.Unlock()
		if systems, ok := args.Get(1).([]string); ok {
			calls.recounted = append(calls.recounted, systems...)
		}
	}).Return(nil)
	db.On("SetScrapingOperation", assertmock.Anything).Return(nil)
	db.On("SetScrapingStatus", assertmock.Anything).Return(nil)
	db.On("ClearScrapingOperation").Return(nil)
	db.On("ClearScrapeRunMarkers", assertmock.Anything, assertmock.Anything, assertmock.Anything).Return(nil)
	db.On("RefreshScrapeTagCache", assertmock.Anything).Return(nil)
	db.On("WALCheckpoint").Return(nil)
	db.On("TrackBackgroundOperation").Return()
	db.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	db.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(0, nil)
	finished := make(chan struct{})
	db.On("BackgroundOperationDone").Run(func(assertmock.Arguments) { close(finished) }).Return().Once()

	scrapers := make(map[string]platforms.Scraper, len(jobs))
	for _, job := range jobs {
		scrapers[job.id] = platforms.Scraper{ID: job.id, SupportsFillMissing: true, Scrape: func(
			ctx context.Context, _ *config.Instance, _ platforms.Platform, _ afero.Fs, _ *database.Database,
			opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			if ScrapeRunQueuedHere(opts.RunID) {
				calls.mu.Lock()
				calls.queuedRunning = append(calls.queuedRunning, opts.RunID)
				calls.mu.Unlock()
			}
			go func() {
				if job.writes {
					writes.Add(1)
				}
				if job.cancel {
					_, _ = HandleMediaScrapeCancel(requests.RequestEnv{Context: ctx})
				}
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		}}
	}
	op := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending, ScraperID: jobs[0].id, RunID: runID,
		FillMissing: true, Systems: []string{jobs[0].system},
	}
	for _, job := range jobs[1:] {
		pendingRunID := job.id + "-run"
		if !job.carriedOver {
			queuedScrapeRuns.add(pendingRunID)
			t.Cleanup(func() { queuedScrapeRuns.remove(pendingRunID) })
		}
		op.Pending = append(op.Pending, database.ScrapeJob{
			ScraperID: job.id, RunID: pendingRunID, FillMissing: true, Systems: []string{job.system},
		})
	}
	db.On("GetScrapingOperation").Return(op, true, nil).Once()
	db.On("GetScrapingStatus").Return(mediadb.IndexingStatusPending, nil).Once()

	env := makeScrapeEnv(t, scrapers, db, nil)
	require.NoError(t, ResumeMediaScrape(&env, op))
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("scraper queue did not finish")
	}
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, 2*time.Second, 10*time.Millisecond)
	calls.mu.Lock()
	defer calls.mu.Unlock()
	return calls
}

// After an index, every scraper in the queue regrouped its systems even when
// it found nothing to scrape. A job that wrote is regrouped; one that wrote
// nothing only has stale version counts caught up.
func TestScrapeQueueRegroupsOnlyAfterWrites(t *testing.T) {
	queuedScrapeRuns.add("queued-run")
	t.Cleanup(func() { queuedScrapeRuns.remove("queued-run") })
	calls := runRegroupQueue(t, "queued-run", []regroupJob{
		{id: "first", system: "Pinball", writes: true},
		{id: "second", system: "Arcade"},
		{id: "third", system: "NES", writes: true},
	})
	require.Equal(t, []string{"Pinball", "NES"}, calls.regrouped)
	require.Equal(t, []string{"Arcade"}, calls.recounted)
	require.Empty(t, calls.queuedRunning, "a job promoted from the queue has started")
	require.False(t, ScrapeRunQueuedHere("second-run"))
	require.False(t, ScrapeRunQueuedHere("third-run"))
}

// An index folds a run that was in flight back into the queue, where it can
// land behind another job. A run carried over from before a restart keeps its
// run ID there and is regrouped when its turn comes, even if its replay
// writes nothing.
func TestScrapeQueueRegroupsPromotedCarriedOverRun(t *testing.T) {
	queuedScrapeRuns.add("queued-run")
	t.Cleanup(func() { queuedScrapeRuns.remove("queued-run") })
	calls := runRegroupQueue(t, "queued-run", []regroupJob{
		{id: "first", system: "Pinball"},
		{id: "second", system: "Arcade", carriedOver: true},
		{id: "third", system: "NES"},
	})
	require.Equal(t, []string{"Arcade"}, calls.regrouped)
	require.Equal(t, []string{"Pinball", "NES"}, calls.recounted)
}

// A job carried over from before a restart may have written before Core
// stopped, which this process never counted, so it is always regrouped. The
// jobs queued behind it never ran and are judged by their own writes.
func TestScrapeQueueRegroupsCarriedOverRunWithoutWrites(t *testing.T) {
	calls := runRegroupQueue(t, "carried-over-run", []regroupJob{
		{id: "first", system: "Pinball"},
		{id: "second", system: "Arcade"},
	})
	require.Equal(t, []string{"Pinball"}, calls.regrouped)
	require.Equal(t, []string{"Arcade"}, calls.recounted)
}

// A cancelled run keeps what it wrote before the cancel, so it is regrouped
// like a finished one; a cancelled run that wrote nothing is not.
func TestScrapeCancelledRunRegroupsWhatItWrote(t *testing.T) {
	queuedScrapeRuns.add("queued-run")
	t.Cleanup(func() { queuedScrapeRuns.remove("queued-run") })
	calls := runRegroupQueue(t, "queued-run", []regroupJob{
		{id: "first", system: "Pinball", writes: true, cancel: true},
		{id: "second", system: "Arcade"},
	})
	require.Equal(t, []string{"Pinball"}, calls.regrouped, "the cancel stops the queue after the first job")
	require.Empty(t, calls.recounted)

	queuedScrapeRuns.add("queued-run-2")
	t.Cleanup(func() { queuedScrapeRuns.remove("queued-run-2") })
	calls = runRegroupQueue(t, "queued-run-2", []regroupJob{
		{id: "first", system: "Pinball", cancel: true},
	})
	require.Empty(t, calls.regrouped)
	require.Equal(t, []string{"Pinball"}, calls.recounted)
}

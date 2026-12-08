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

package gamelistxml

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errBadRow = errors.New("bad row")

// recordingBatchDB passes writes to a real MediaDB, recording each batch and
// failing every write that carries failMedia.
type recordingBatchDB struct {
	database.MediaDBI
	batched    chan int
	batchSizes []int
	failMedia  int64
}

func (d *recordingBatchDB) ApplyScrapeResults(ctx context.Context, targets []database.ScrapeWriteTarget) error {
	d.batchSizes = append(d.batchSizes, len(targets))
	defer func() {
		if d.batched != nil {
			d.batched <- len(targets)
		}
	}()
	for i := range targets {
		if targets[i].MediaDBID == d.failMedia {
			return errBadRow
		}
	}
	//nolint:wrapcheck // test double passes the database's error through
	return d.MediaDBI.(database.ScrapeResultBatchApplier).ApplyScrapeResults(ctx, targets)
}

func (d *recordingBatchDB) ApplyScrapeResult(
	ctx context.Context, mediaDBID, mediaTitleDBID int64, write *database.ScrapeWrite,
) error {
	if mediaDBID == d.failMedia {
		return errBadRow
	}
	//nolint:wrapcheck // test double passes the database's error through
	return d.MediaDBI.ApplyScrapeResult(ctx, mediaDBID, mediaTitleDBID, write)
}

func scrapedCount(t *testing.T, db database.MediaDBI, system scraper.ScrapeSystem) int {
	t.Helper()
	ids, err := db.GetScrapedMediaIDs(context.Background(), "gamelist.xml", system.DBID)
	require.NoError(t, err)
	return len(ids)
}

func TestScrapeLoop_RecordsWriteInBatches(t *testing.T) {
	t.Parallel()
	mdb, system := seedWriteBenchSystem(t, 250)
	db := &recordingBatchDB{MediaDBI: mdb}
	g := &GamelistXMLScraper{db: db, fs: afero.NewOsFs(), clock: clockwork.NewFakeClock()}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go g.scrapeLoop(context.Background(), scraper.ScrapeOptions{Pauser: syncutil.NewPauser()},
		[]scraper.ScrapeSystem{system}, db, ch)
	updates := drainChannel(ch)

	last := updates[len(updates)-1]
	assert.True(t, last.Done)
	assert.Equal(t, 250, last.Processed)
	assert.Equal(t, 250, last.Matched)
	assert.Zero(t, last.Skipped)
	assert.Equal(t, []int{100, 100, 50}, db.batchSizes)
	assert.Equal(t, 250, scrapedCount(t, mdb, system))
}

// A record that cannot be written is skipped and reported on its own; the
// rest of its batch is still written.
func TestScrapeLoop_FailedRecordSkippedAlone(t *testing.T) {
	t.Parallel()
	mdb, system := seedWriteBenchSystem(t, 150)
	media, err := mdb.GetMediaBySystemID(system.ID)
	require.NoError(t, err)
	db := &recordingBatchDB{MediaDBI: mdb, failMedia: media[42].DBID}
	g := &GamelistXMLScraper{db: db, fs: afero.NewOsFs(), clock: clockwork.NewFakeClock()}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go g.scrapeLoop(context.Background(), scraper.ScrapeOptions{Pauser: syncutil.NewPauser()},
		[]scraper.ScrapeSystem{system}, db, ch)
	updates := drainChannel(ch)

	var errs []error
	for _, u := range updates {
		require.NoError(t, u.FatalErr)
		if u.Err != nil {
			errs = append(errs, u.Err)
		}
	}
	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], errBadRow)
	last := updates[len(updates)-1]
	assert.True(t, last.Done)
	assert.Equal(t, 150, last.Processed)
	assert.Equal(t, 149, last.Matched)
	assert.Equal(t, 1, last.Skipped)
	assert.Equal(t, 149, scrapedCount(t, mdb, system))
}

// A cancelled run keeps the records it queued, as it did when every record
// committed on its own.
func TestScrapeLoop_CancelKeepsQueuedRecords(t *testing.T) {
	t.Parallel()
	mdb, system := seedWriteBenchSystem(t, 250)
	db := &recordingBatchDB{MediaDBI: mdb}
	g := &GamelistXMLScraper{
		db: db, fs: afero.NewOsFs(), progressInterval: time.Nanosecond, clock: clockwork.NewFakeClock(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan scraper.ScrapeUpdate)
	go g.scrapeLoop(ctx, scraper.ScrapeOptions{Pauser: syncutil.NewPauser()},
		[]scraper.ScrapeSystem{system}, db, ch)
	var last scraper.ScrapeUpdate
	for u := range ch {
		if u.Processed >= 150 {
			cancel()
		}
		last = u
	}

	assert.True(t, last.Done)
	require.GreaterOrEqual(t, last.Processed, 150)
	require.Less(t, last.Processed, 200, "the run must stop inside the second batch")
	// A record the cancel caught before it was queued counts as processed
	// and is not written, as before batching.
	assert.LessOrEqual(t, last.Processed-last.Matched, 1)
	assert.Equal(t, last.Matched, scrapedCount(t, mdb, system))
	assert.Equal(t, []int{100, last.Matched - 100}, db.batchSizes)
}

// A pause commits the queued records before the run stops, so they are not
// held back for as long as the pause lasts.
func TestScrapeLoop_PauseCommitsQueuedRecords(t *testing.T) {
	t.Parallel()
	mdb, system := seedWriteBenchSystem(t, 250)
	db := &recordingBatchDB{MediaDBI: mdb, batched: make(chan int, 8)}
	g := &GamelistXMLScraper{
		db: db, fs: afero.NewOsFs(), progressInterval: time.Nanosecond, clock: clockwork.NewFakeClock(),
	}
	pauser := syncutil.NewPauser()
	ch := make(chan scraper.ScrapeUpdate)
	go g.scrapeLoop(context.Background(), scraper.ScrapeOptions{Pauser: pauser},
		[]scraper.ScrapeSystem{system}, db, ch)
	var last scraper.ScrapeUpdate
	paused, batches, queued := false, 0, 0
	for done := false; !done; {
		select {
		case u, ok := <-ch:
			if !ok {
				done = true
				continue
			}
			last = u
			if u.Processed >= 150 && !paused {
				paused = true
				pauser.Pause()
			}
		case n := <-db.batched:
			batches++
			if !paused || batches != 2 {
				continue
			}
			// The run stops a record or two after the pause lands, and
			// commits what it queued before it does.
			queued = n
			assert.Less(t, queued, 100, "the pause, not a full batch, commits the queued records")
			assert.Equal(t, 100+queued, scrapedCount(t, mdb, system))
			assert.LessOrEqual(t, last.Processed, 100+queued)
			pauser.Resume()
		}
	}

	assert.True(t, last.Done)
	assert.Equal(t, 250, last.Matched)
	assert.Equal(t, []int{100, queued, 150 - queued}, db.batchSizes)
	assert.Equal(t, 250, scrapedCount(t, mdb, system))
}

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

package scraper_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// batchDB adds the optional batch applier to the mock.
type batchDB struct {
	*helpers.MockMediaDBI
	err     error
	batches [][]database.ScrapeWriteTarget
}

func (b *batchDB) ApplyScrapeResults(ctx context.Context, targets []database.ScrapeWriteTarget) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b.batches = append(b.batches, targets)
	return b.err
}

func target(id int64) database.ScrapeWriteTarget {
	return database.ScrapeWriteTarget{MediaDBID: id, MediaTitleDBID: id * 10, Write: &database.ScrapeWrite{}}
}

func TestWriteBatchFlushesWhenFull(t *testing.T) {
	t.Parallel()
	db := &batchDB{MockMediaDBI: helpers.NewMockMediaDBI()}
	b := scraper.NewWriteBatch(db, clockwork.NewFakeClock())
	for i := range scraper.BatchSize - 1 {
		require.NoError(t, b.Add(context.Background(), target(int64(i+1))))
	}
	assert.Empty(t, db.batches)
	require.NoError(t, b.Add(context.Background(), target(scraper.BatchSize)))
	require.Len(t, db.batches, 1)
	assert.Len(t, db.batches[0], scraper.BatchSize)
	assert.False(t, b.Due())
}

func TestWriteBatchFlushesWhenOldestRowWaited(t *testing.T) {
	t.Parallel()
	db := &batchDB{MockMediaDBI: helpers.NewMockMediaDBI()}
	clock := clockwork.NewFakeClock()
	b := scraper.NewWriteBatch(db, clock)
	require.NoError(t, b.Add(context.Background(), target(1)))
	assert.False(t, b.Due())
	clock.Advance(scraper.BatchInterval)
	assert.True(t, b.Due())
	require.NoError(t, b.Add(context.Background(), target(2)))
	require.Len(t, db.batches, 1)
	assert.Len(t, db.batches[0], 2)
}

func TestWriteBatchQueueDoesNotFlush(t *testing.T) {
	t.Parallel()
	db := &batchDB{MockMediaDBI: helpers.NewMockMediaDBI()}
	b := scraper.NewWriteBatch(db, clockwork.NewFakeClock())
	for i := range scraper.BatchSize + 1 {
		b.Queue(target(int64(i + 1)))
	}
	assert.Empty(t, db.batches)
	assert.True(t, b.Due())
	require.NoError(t, b.Flush(context.Background()))
	require.Len(t, db.batches, 1)
	assert.Len(t, db.batches[0], scraper.BatchSize+1)
	require.NoError(t, b.Flush(context.Background()), "an empty flush is a no-op")
	assert.Len(t, db.batches, 1)
}

func TestWriteBatchFlushIgnoresCancellation(t *testing.T) {
	t.Parallel()
	db := &batchDB{MockMediaDBI: helpers.NewMockMediaDBI()}
	b := scraper.NewWriteBatch(db, clockwork.NewFakeClock())
	b.Queue(target(1))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, b.Flush(ctx))
	require.Len(t, db.batches, 1)
}

func TestWriteBatchFallsBackToPerRowWrites(t *testing.T) {
	t.Parallel()
	db := &batchDB{MockMediaDBI: helpers.NewMockMediaDBI(), err: errors.New("busy")}
	db.On("ApplyScrapeResult", mock.Anything, int64(1), int64(10), mock.Anything).Return(nil)
	db.On("ApplyScrapeResult", mock.Anything, int64(2), int64(20), mock.Anything).Return(nil)
	b := scraper.NewWriteBatch(db, clockwork.NewFakeClock())
	b.Queue(target(1))
	b.Queue(target(2))
	require.NoError(t, b.Flush(context.Background()))
	db.AssertNumberOfCalls(t, "ApplyScrapeResult", 2)
}

func TestWriteBatchWithoutBatchApplierWritesRows(t *testing.T) {
	t.Parallel()
	db := helpers.NewMockMediaDBI()
	db.On("ApplyScrapeResult", mock.Anything, int64(1), int64(10), mock.Anything).Return(nil)
	db.On("ApplyScrapeResult", mock.Anything, int64(2), int64(20), mock.Anything).
		Return(errors.New("disk full"))
	b := scraper.NewWriteBatch(db, clockwork.NewFakeClock())
	b.Queue(target(1))
	b.Queue(target(2))
	err := b.Flush(context.Background())
	require.ErrorContains(t, err, "write media 2")
	db.AssertNumberOfCalls(t, "ApplyScrapeResult", 2)
}

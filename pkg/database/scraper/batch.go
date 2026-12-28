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

package scraper

import (
	"context"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

// BatchSize is how many rows a WriteBatch from NewWriteBatch writes in one
// transaction.
const BatchSize = 32

// BatchInterval bounds how long a row waits for its batch, so a slow run
// still commits its progress regularly. A variable so tests can shorten it.
var BatchInterval = time.Second

// WriteBatch collects scraped rows and writes them together, so one
// transaction and one title disambiguation pass cover many rows. It flushes
// at BatchSize rows or once its oldest row has waited BatchInterval. It is
// not safe for concurrent use.
type WriteBatch struct {
	started time.Time
	db      database.MediaDBI
	clock   clockwork.Clock
	pending []database.ScrapeWriteTarget
	size    int
}

// NewWriteBatch returns an empty batch writing to db.
func NewWriteBatch(db database.MediaDBI, clock clockwork.Clock) *WriteBatch {
	return NewWriteBatchOf(db, clock, BatchSize)
}

// NewWriteBatchOf returns an empty batch writing to db that flushes at size
// rows. A scraper whose rows cost no network round trip fills a batch in
// moments, so it can use WriteBatchSize and pay for fewer commits.
func NewWriteBatchOf(db database.MediaDBI, clock clockwork.Clock, size int) *WriteBatch {
	return &WriteBatch{db: db, clock: clock, size: max(size, 1)}
}

// Add queues a row and flushes when the batch is due.
func (b *WriteBatch) Add(ctx context.Context, target database.ScrapeWriteTarget) error {
	b.Queue(target)
	if b.Due() {
		return b.Flush(ctx)
	}
	return nil
}

// Queue adds a row without flushing, such as while a stopping run collects
// what its workers finished.
func (b *WriteBatch) Queue(target database.ScrapeWriteTarget) {
	if len(b.pending) == 0 {
		b.started = b.clock.Now()
	}
	b.pending = append(b.pending, target)
}

// Len reports how many rows are waiting to be written.
func (b *WriteBatch) Len() int {
	return len(b.pending)
}

// Due reports whether the batch is full or its oldest row has waited long
// enough.
func (b *WriteBatch) Due() bool {
	return len(b.pending) >= b.size ||
		(len(b.pending) > 0 && b.clock.Since(b.started) >= BatchInterval)
}

// Flush writes the pending rows. They are finished work, so the write does
// not inherit a cancellation: a cancelled run still keeps them.
func (b *WriteBatch) Flush(parent context.Context) error {
	if len(b.pending) == 0 {
		return nil
	}
	ctx := context.WithoutCancel(parent)
	targets := b.pending
	b.pending = nil
	if batcher, ok := b.db.(database.ScrapeResultBatchApplier); ok {
		batchErr := batcher.ApplyScrapeResults(ctx, targets)
		if batchErr == nil {
			return nil
		}
		log.Warn().Err(batchErr).Int("targets", len(targets)).
			Msg("scraper: batch write failed, falling back to per-record writes")
	}
	for _, target := range targets {
		if err := b.db.ApplyScrapeResult(ctx, target.MediaDBID, target.MediaTitleDBID, target.Write); err != nil {
			return fmt.Errorf("write media %d: %w", target.MediaDBID, err)
		}
	}
	return nil
}

// FlushEach writes the pending rows like Flush, except that one row that
// cannot be written does not stop the others: when the batch write fails,
// each row is written on its own, and failed receives every row that still
// failed. It returns how many rows were written.
func (b *WriteBatch) FlushEach(
	parent context.Context, failed func(target database.ScrapeWriteTarget, err error),
) int {
	if len(b.pending) == 0 {
		return 0
	}
	ctx := context.WithoutCancel(parent)
	targets := b.pending
	b.pending = nil
	if batcher, ok := b.db.(database.ScrapeResultBatchApplier); ok {
		batchErr := batcher.ApplyScrapeResults(ctx, targets)
		if batchErr == nil {
			return len(targets)
		}
		log.Warn().Err(batchErr).Int("targets", len(targets)).
			Msg("scraper: batch write failed, falling back to per-record writes")
	}
	written := 0
	for _, target := range targets {
		if err := b.db.ApplyScrapeResult(ctx, target.MediaDBID, target.MediaTitleDBID, target.Write); err != nil {
			failed(target, err)
			continue
		}
		written++
	}
	return written
}

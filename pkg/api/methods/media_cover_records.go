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
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// coverRecordDelay is how long cover records gather before they are written.
// A screen of new covers asks for them within a second or two.
const coverRecordDelay = 500 * time.Millisecond

// coverRecorder writes cover records in batches, after the response. Each
// record used to be its own commit before media.image answered: two per new
// cover (the colour preview and the grid size), each tens of milliseconds on
// a MiSTer's sync-mounted card and holding the writer lock throughout.
//
// The records are an optimisation, so one lost to a crash before its batch
// is written costs only a full lookup the next time that cover is asked for.
var coverRecorder = &coverThumbRecorder{delay: coverRecordDelay}

type coverThumbRecorder struct {
	pending map[database.MediaDBI]map[int64]database.MediaCoverThumbRecord
	done    chan struct{}
	// gather waits for a batch to collect; nil sleeps for delay. Tests
	// release it themselves.
	gather  func()
	delay   time.Duration
	mu      syncutil.Mutex
	running bool
}

// add queues a record. A later record for the same media replaces the
// earlier one the way the upsert would: a record without a colour keeps the
// earlier colour when it names the same type and source.
func (r *coverThumbRecorder) add(db database.MediaDBI, rec database.MediaCoverThumbRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = make(map[database.MediaDBI]map[int64]database.MediaCoverThumbRecord)
	}
	byMedia := r.pending[db]
	if byMedia == nil {
		byMedia = make(map[int64]database.MediaCoverThumbRecord)
		r.pending[db] = byMedia
	}
	if prev, ok := byMedia[rec.MediaDBID]; ok && rec.Color == nil &&
		prev.TypeTag == rec.TypeTag && prev.SourceKey == rec.SourceKey {
		rec.Color = prev.Color
	}
	byMedia[rec.MediaDBID] = rec
	if !r.running {
		r.running = true
		r.done = make(chan struct{})
		go r.run(r.done)
	}
}

// run writes batches until a wait turns up nothing new, then exits; the next
// add starts it again.
func (r *coverThumbRecorder) run(done chan struct{}) {
	defer close(done)
	for {
		if r.gather != nil {
			r.gather()
		} else {
			time.Sleep(r.delay)
		}
		r.mu.Lock()
		batch := r.pending
		r.pending = nil
		if len(batch) == 0 {
			r.running = false
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		for db, byMedia := range batch {
			records := make([]database.MediaCoverThumbRecord, 0, len(byMedia))
			for _, rec := range byMedia {
				records = append(records, rec)
			}
			if err := db.PutMediaCoverThumbs(context.Background(), records); err != nil {
				log.Debug().Err(err).Int("records", len(records)).Msg("media.image: failed to record cover thumbs")
			}
		}
	}
}

// flush waits until every queued record has been written.
func (r *coverThumbRecorder) flush() {
	r.mu.Lock()
	done := r.done
	running := r.running
	r.mu.Unlock()
	if running && done != nil {
		<-done
	}
}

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

package mediadb

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/rs/zerolog/log"
)

// maxTitleOrderSpan bounds the DBID range the name order covers, and so its
// memory: four bytes per DBID. A library whose title DBIDs are spread wider
// than this goes without and searches the way it did before.
const maxTitleOrderSpan = 8 << 20

// titleNameOrder is every title's place in media.search's name order: equal
// for titles whose names compare equal, larger for later names. With it a
// name-sorted search picks the titles that lead the page from the in-memory
// candidates and reads only their rows. Without it the rows had to be found
// by reading through the title table, one random SD-card read per row on a
// MiSTer.
//
// It holds for the slug search cache it was built against. Titles are only
// renamed by an indexing run, which publishes a new cache, and by a user
// rename, which bumps titleOrderEpoch; either makes it stale.
type titleNameOrder struct {
	cache *SlugSearchCache
	ranks []uint32 // indexed by DBID - base; 0 is a title not seen
	// byRank lists the title DBIDs in name order, for walking it.
	byRank []int64
	// entries maps DBID - base to the title's cache entry plus one; 0 is a
	// title the cache does not hold.
	entries []int32
	base    int64
	epoch   uint64
	titles  int
}

// entry returns the title's slug cache entry index.
func (o *titleNameOrder) entry(titleDBID int64) (int, bool) {
	i := titleDBID - o.base
	if i < 0 || i >= int64(len(o.entries)) || o.entries[i] == 0 {
		return 0, false
	}
	return int(o.entries[i] - 1), true
}

// rank returns the title's name rank, or false for a title the order does
// not know, such as one added since it was built.
func (o *titleNameOrder) rank(titleDBID int64) (uint32, bool) {
	i := titleDBID - o.base
	if i < 0 || i >= int64(len(o.ranks)) {
		return 0, false
	}
	r := o.ranks[i]
	return r, r != 0
}

// titleOrderFor returns the name order for cache when a current one exists.
// Otherwise it starts building one in the background and returns nil, and
// the caller answers the slower way this once.
func (db *MediaDB) titleOrderFor(cache *SlugSearchCache) *titleNameOrder {
	if cache == nil {
		return nil
	}
	epoch := db.titleOrderEpoch.Load()
	if o := db.titleOrder.Load(); o != nil && o.cache == cache && o.epoch == epoch {
		return o
	}
	if db.titleOrderClosing.Load() {
		return nil
	}
	if db.titleOrderBuilding.CompareAndSwap(false, true) {
		db.titleOrderBuilds.Add(1)
		ctx, cancel := context.WithCancel(db.ctx)
		db.titleOrderCancel.Store(&cancel)
		go func() {
			defer db.titleOrderBuilds.Done()
			defer db.titleOrderBuilding.Store(false)
			defer cancel()
			// Close may have started between the check above and the store.
			if db.titleOrderClosing.Load() {
				return
			}
			if err := db.buildTitleOrder(ctx, cache, epoch); err != nil {
				log.Debug().Err(err).Msg("title name order not built")
			}
		}()
	}
	return nil
}

// stopTitleOrderBuild cancels a build in progress. Close calls it before it
// waits for background work: a build waiting for a pooled connection would
// otherwise wait on a transaction Close only rolls back after that wait.
func (db *MediaDB) stopTitleOrderBuild() {
	db.titleOrderClosing.Store(true)
	if cancel := db.titleOrderCancel.Load(); cancel != nil {
		(*cancel)()
	}
}

// prepareTitleOrder starts building the name order for a newly published
// complete cache, so the first name-sorted search after a start or an index
// does not wait on it or compete with it.
func (db *MediaDB) prepareTitleOrder(cache *SlugSearchCache) {
	if cache != nil && cache.complete {
		db.titleOrderFor(cache)
	}
}

// invalidateTitleOrder marks the name order stale after titles may have been
// renamed without a new slug search cache being published.
func (db *MediaDB) invalidateTitleOrder() {
	db.titleOrderEpoch.Add(1)
}

func (db *MediaDB) buildTitleOrder(ctx context.Context, cache *SlugSearchCache, epoch uint64) error {
	started := time.Now()
	sqlDB, err := db.readConn()
	if err != nil {
		return err
	}
	var minID, maxID, count int64
	if err = sqlDB.QueryRowContext(ctx,
		`SELECT IFNULL(MIN(DBID), 0), IFNULL(MAX(DBID), 0), COUNT(*) FROM MediaTitles`,
	).Scan(&minID, &maxID, &count); err != nil {
		return fmt.Errorf("title order bounds: %w", err)
	}
	if count == 0 {
		return nil
	}
	if maxID-minID >= maxTitleOrderSpan {
		return fmt.Errorf("title DBIDs span %d, more than %d", maxID-minID+1, maxTitleOrderSpan)
	}

	// The covering index already holds Name and DBID in the order wanted, so
	// this is one sequential read of it.
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT DBID, Name FROM MediaTitles
		WHERE Name COLLATE NOCASE >= ''
		ORDER BY Name COLLATE NOCASE, DBID`)
	if err != nil {
		return fmt.Errorf("title order: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ranks := make([]uint32, maxID-minID+1)
	byRank := make([]int64, 0, count)
	var rank uint32
	var prev string
	n := 0
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return fmt.Errorf("title order row: %w", err)
		}
		if n == 0 || sqliteNoCaseCompare(prev, name) != 0 {
			rank++
			prev = name
		}
		// A title added after the bounds were read is left unranked, and a
		// search that nominates it answers without the order.
		if i := id - minID; i >= 0 && i < int64(len(ranks)) {
			ranks[i] = rank
			byRank = append(byRank, id)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("title order rows: %w", err)
	}

	// Entries appended later replace a title's earlier, tombstoned one.
	entries := make([]int32, len(ranks))
	for i, id := range cache.titleDBIDs {
		if j := id - minID; j >= 0 && j < int64(len(entries)) && i < math.MaxInt32 {
			entries[j] = int32(i + 1) //nolint:gosec // bounded by the check above
		}
	}

	if db.titleOrderEpoch.Load() != epoch || db.slugSearchCache.Load() != cache {
		return nil
	}
	db.titleOrder.Store(&titleNameOrder{
		cache: cache, ranks: ranks, byRank: byRank, entries: entries, base: minID, epoch: epoch, titles: n,
	})
	log.Debug().Int("titles", n).Int64("span", maxID-minID+1).Dur("duration", time.Since(started)).
		Msg("title name order built")
	return nil
}

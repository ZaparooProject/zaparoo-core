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

package android

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errBadIconWrite = errors.New("bad icon write")

// batchAppScrapeDB records the batches it is given, and fails every write
// that carries failMedia.
type batchAppScrapeDB struct {
	*appScrapeDB
	batchSizes []int
	committed  atomic.Int64
	failMedia  int64
}

func (db *batchAppScrapeDB) ApplyScrapeResults(_ context.Context, targets []database.ScrapeWriteTarget) error {
	db.batchSizes = append(db.batchSizes, len(targets))
	for i := range targets {
		if targets[i].MediaDBID == db.failMedia {
			return errBadIconWrite
		}
	}
	db.writes = append(db.writes, targets...)
	db.committed.Add(int64(len(targets)))
	return nil
}

func (db *batchAppScrapeDB) ApplyScrapeResult(
	ctx context.Context, mediaID, titleID int64, write *database.ScrapeWrite,
) error {
	if mediaID == db.failMedia {
		return errBadIconWrite
	}
	db.committed.Add(1)
	return db.appScrapeDB.ApplyScrapeResult(ctx, mediaID, titleID, write)
}

// cancellingHost cancels the run when asked for the icon of cancelAt.
type cancellingHost struct {
	*fakeHost
	cancel   context.CancelFunc
	cancelAt string
}

func (h *cancellingHost) AppIcon(packageName string) (string, error) {
	if packageName == h.cancelAt {
		h.cancel()
	}
	return h.fakeHost.AppIcon(packageName)
}

func manyApps(count int) (media []database.MediaWithFullPath, icons map[string]string) {
	media = make([]database.MediaWithFullPath, 0, count)
	icons = make(map[string]string, count)
	for i := range count {
		pkg := fmt.Sprintf("com.example.game%03d", i)
		media = append(media, database.MediaWithFullPath{
			DBID: int64(i + 1), MediaTitleDBID: int64(i + 1001),
			Path: (AppIdentity{Package: pkg, Name: "Game"}).AppPath(),
		})
		icons[pkg] = "/private/" + pkg + ".png"
	}
	return media, icons
}

func TestAppScraperWritesIconsInBatches(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(150)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(t.Context(), &fakeHost{icons: icons}, db,
		scraper.ScrapeOptions{Systems: []string{systemdefs.SystemAndroid}}, clockwork.NewRealClock(), ch)
	var last scraper.ScrapeUpdate
	for u := range ch {
		last = u
	}
	require.NoError(t, last.FatalErr)
	require.Equal(t, 150, last.Matched)
	require.Equal(t, []int{100, 50}, db.batchSizes)
	require.Len(t, db.writes, 150)
}

// A cancelled run keeps the icons it already fetched, as it did when each was
// written on its own.
func TestAppScraperCancelKeepsQueuedIcons(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(150)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host := &cancellingHost{fakeHost: &fakeHost{icons: icons}, cancel: cancel, cancelAt: "com.example.game119"}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(ctx, host, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemAndroid}},
		clockwork.NewRealClock(), ch)
	var last scraper.ScrapeUpdate
	for u := range ch {
		last = u
	}
	require.ErrorIs(t, last.FatalErr, context.Canceled)
	// The 120th icon was fetched as the run was cancelled, so it is kept too.
	require.Equal(t, 120, last.Matched)
	require.Equal(t, []int{100, 20}, db.batchSizes)
	require.Len(t, db.writes, 120)
}

// An icon that cannot be written is skipped and reported on its own: the
// rest of its batch is still written, only written icons count as matched,
// and the run goes on to the other system.
func TestAppScraperFailedIconWriteSkippedAlone(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(150)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}, failMedia: 43}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(t.Context(), &fakeHost{icons: icons}, db, scraper.ScrapeOptions{}, clockwork.NewRealClock(), ch)
	var errs []error
	var last scraper.ScrapeUpdate
	for u := range ch {
		require.NoError(t, u.FatalErr)
		if u.Err != nil {
			errs = append(errs, u.Err)
		}
		assert.LessOrEqual(t, int64(u.Matched), db.committed.Load(), "matched must count only written icons")
		last = u
	}
	require.Len(t, errs, 2, "one failed icon per system")
	var rowErr *scraper.RowError
	require.ErrorAs(t, errs[0], &rowErr)
	require.ErrorIs(t, errs[0], errBadIconWrite)
	assert.Equal(t, media[42].Path, rowErr.Path)
	assert.Equal(t, 2, last.CurrentStep, "the second system still ran")
	assert.Equal(t, 298, last.Matched)
	assert.Equal(t, 2, last.Skipped)
	assert.Len(t, db.writes, 298)
}

// iconClockHost has the first app's icon and no other, and moves the clock on
// with every icon it is asked for.
type iconClockHost struct {
	*fakeHost
	clock   *clockwork.FakeClock
	db      *batchAppScrapeDB
	batched []int
}

func (h *iconClockHost) AppIcon(packageName string) (string, error) {
	h.batched = append(h.batched, len(h.db.batchSizes))
	h.clock.Advance(time.Second)
	return h.fakeHost.AppIcon(packageName)
}

// A queued icon is written once it has waited BatchInterval, even while every
// later app has no icon to give.
func TestAppScraperFlushesOverdueIconWhileOthersAreUnavailable(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(10)
	first := media[0]
	identity, err := ParseAppPath(first.Path)
	require.NoError(t, err)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}}
	host := &iconClockHost{
		fakeHost: &fakeHost{icons: map[string]string{identity.Package: icons[identity.Package]}},
		clock:    clockwork.NewFakeClock(),
		db:       db,
	}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(t.Context(), host, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemAndroid}},
		host.clock, ch)
	for u := range ch {
		require.NoError(t, u.FatalErr)
	}
	require.Equal(t, []int{1}, db.batchSizes)
	require.Len(t, host.batched, 10)
	// The batch was written well before the last app was asked for.
	assert.Equal(t, 1, host.batched[len(host.batched)-1])
	assert.Less(t, slicesIndex(host.batched, 1), 5)
}

func slicesIndex(values []int, want int) int {
	for i, v := range values {
		if v == want {
			return i
		}
	}
	return len(values)
}

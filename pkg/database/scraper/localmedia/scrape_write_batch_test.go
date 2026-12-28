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

package localmedia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errBadRow = errors.New("bad row")

// recordingBatchDB passes writes to a real MediaDB, recording each batch and
// failing every write that carries failMedia. Stale art must be withdrawn in
// the write, never with a separate delete.
type recordingBatchDB struct {
	database.MediaDBI
	t          *testing.T
	batchSizes []int
	failMedia  int64
}

func (d *recordingBatchDB) ApplyScrapeResults(ctx context.Context, targets []database.ScrapeWriteTarget) error {
	d.batchSizes = append(d.batchSizes, len(targets))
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

func (d *recordingBatchDB) DeleteMediaProperty(context.Context, int64, int64) error {
	d.t.Error("stale art must be withdrawn inside the write")
	return nil
}

func runLocalMediaScrape(
	t *testing.T, db database.MediaDBI, system scraper.ScrapeSystem, opts scraper.ScrapeOptions,
) []scraper.ScrapeUpdate {
	t.Helper()
	opts.Pauser = syncutil.NewPauser()
	// A clock that stands still keeps batches to their size however slowly
	// a loaded machine runs the test.
	s := &scraperImpl{db: db, fs: afero.NewOsFs(), clock: clockwork.NewFakeClock()}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go s.scrapeLoop(context.Background(), opts, []scraper.ScrapeSystem{system}, ch)
	var updates []scraper.ScrapeUpdate
	for u := range ch {
		require.NoError(t, u.FatalErr)
		updates = append(updates, u)
	}
	require.NotEmpty(t, updates)
	return updates
}

func scrapedCount(t *testing.T, db database.MediaDBI, system scraper.ScrapeSystem) int {
	t.Helper()
	ids, err := db.GetScrapedMediaIDs(context.Background(), scraperID, system.DBID)
	require.NoError(t, err)
	return len(ids)
}

func TestScrapeLoop_RowsWriteInBatches(t *testing.T) {
	t.Parallel()
	mdb, system, _ := seedWriteBenchSystem(t, 250)
	db := &recordingBatchDB{MediaDBI: mdb, t: t}
	updates := runLocalMediaScrape(t, db, system, scraper.ScrapeOptions{})

	last := updates[len(updates)-1]
	assert.True(t, last.Done)
	assert.Equal(t, 250, last.Processed)
	assert.Equal(t, 250, last.Matched)
	assert.Zero(t, last.Skipped)
	// The last progress update already counts every row.
	assert.Equal(t, 250, updates[len(updates)-2].Matched)
	assert.Equal(t, []int{100, 100, 50}, db.batchSizes)
	assert.Equal(t, 250, scrapedCount(t, mdb, system))
}

// A row that cannot be written is skipped and reported on its own; the rest
// of its batch is still written.
func TestScrapeLoop_FailedRowSkippedAlone(t *testing.T) {
	t.Parallel()
	mdb, system, rows := seedWriteBenchSystem(t, 150)
	db := &recordingBatchDB{MediaDBI: mdb, t: t, failMedia: rows[42].MediaDBID}
	updates := runLocalMediaScrape(t, db, system, scraper.ScrapeOptions{})

	var errs []error
	for _, u := range updates {
		if u.Err != nil {
			errs = append(errs, u.Err)
		}
	}
	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], errBadRow)
	last := updates[len(updates)-1]
	assert.Equal(t, 150, last.Processed)
	assert.Equal(t, 149, last.Matched)
	assert.Equal(t, 1, last.Skipped)
	assert.Equal(t, 149, scrapedCount(t, mdb, system))
}

// A forced run withdraws art it wrote whose file is gone in the same batch
// as the rest of the row, and leaves art from elsewhere alone.
func TestScrapeLoop_ForceWithdrawsStaleArtInBatch(t *testing.T) {
	t.Parallel()
	mdb, system, rows := seedWriteBenchSystem(t, 3)
	root := system.ROMPaths[0]
	titleShot := tags.PropertyTypeTag(tags.TagPropertyImageTitleshot)
	staleShot := func(i int) string {
		return filepath.ToSlash(filepath.Join(root, "media", "titleshots", fmt.Sprintf("Game %06d.png", i)))
	}
	foreignShot := filepath.ToSlash(filepath.Join(root, "custom", "Game 000001.png"))
	stored := []string{staleShot(0), foreignShot, staleShot(2)}
	seed := make([]database.ScrapeWriteTarget, 0, len(rows))
	for i := range rows {
		seed = append(seed, database.ScrapeWriteTarget{
			MediaDBID: rows[i].MediaDBID, MediaTitleDBID: rows[i].MediaTitleDBID,
			Write: &database.ScrapeWrite{MediaProps: []database.MediaProperty{{TypeTag: titleShot, Text: stored[i]}}},
		})
	}
	require.NoError(t, scraper.ApplyTargets(context.Background(), mdb, scraper.ScrapeOptions{}, "test", seed, nil))
	// The third game's art has all gone.
	for _, dir := range []string{"covers", "screenshots"} {
		require.NoError(t, os.Remove(filepath.Join(root, "media", dir, "Game 000002.png")))
	}

	db := &recordingBatchDB{MediaDBI: mdb, t: t}
	updates := runLocalMediaScrape(t, db, system, scraper.ScrapeOptions{Force: true})

	last := updates[len(updates)-1]
	assert.Equal(t, 3, last.Matched, "a row whose stale art was withdrawn counts as matched")
	assert.Equal(t, []int{3}, db.batchSizes)
	texts := func(i int) map[string]string {
		props, err := mdb.GetMediaPropertyMetadata(context.Background(), rows[i].MediaDBID)
		require.NoError(t, err)
		out := map[string]string{}
		for _, p := range props {
			out[p.TypeTag] = p.Text
		}
		return out
	}
	assert.NotContains(t, texts(0), titleShot)
	assert.Contains(t, texts(0), tags.PropertyTypeTag(tags.TagPropertyImageBoxart))
	assert.Equal(t, foreignShot, texts(1)[titleShot])
	assert.Empty(t, texts(2))
	// Nothing was found for the third game, so it keeps no sentinel and a
	// later run looks for its art again.
	assert.Equal(t, 2, scrapedCount(t, mdb, system))
}

// A queued row is written once it has waited BatchInterval, even while the
// rows after it are passed over as already done.
func TestScrapeLoop_FlushesOverdueRowWhileLaterRowsAreSkipped(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fs := afero.NewMemMapFs()
	art := filepath.Join(root, "media", "boxart", "Game 1.png")
	require.NoError(t, fs.MkdirAll(filepath.Dir(art), 0o750))
	require.NoError(t, afero.WriteFile(fs, art, []byte("image"), 0o600))
	scope := &database.ScrapeScope{SystemID: "NES", Path: filepath.ToSlash(root)}
	rows := make([]database.MediaFullRow, 0, 3)
	for i := 1; i <= 3; i++ {
		rows = append(rows, database.MediaFullRow{
			Media: database.Media{
				DBID: int64(i), MediaTitleDBID: int64(10 + i),
				Path: filepath.ToSlash(filepath.Join(root, fmt.Sprintf("Game %d.nes", i))),
			},
			Title:  database.MediaTitle{DBID: int64(10 + i), Name: fmt.Sprintf("Game %d", i)},
			System: database.System{DBID: 100, SystemID: "NES"},
		})
	}
	mdb := testhelpers.NewMockMediaDBI()
	mdb.On("GetScrapeMedia", mock.Anything, *scope).Return(rows, nil).Once()
	mdb.On("GetScopedScrapeMediaIDs", mock.Anything, *scope, scraperID, "").
		Return(map[int64]struct{}{2: {}, 3: {}}, nil).Once()
	mdb.On("FindSingleContainerLaunchMediaBySystemID", mock.Anything, "NES", mock.Anything).
		Return(nil, nil).Maybe()
	mdb.On("ApplyScrapeResult", mock.Anything, int64(1), int64(11), mock.Anything).Return(nil).Once()
	// The row's own check right after it is queued finds it fresh; every
	// later check finds it overdue.
	s := &scraperImpl{db: mdb, fs: fs, clock: &agingClock{Clock: clockwork.NewFakeClock()}}
	ch := make(chan scraper.ScrapeUpdate)
	go s.scrapeLoop(context.Background(), scraper.ScrapeOptions{Scope: scope},
		[]scraper.ScrapeSystem{{ID: "NES", ROMPaths: []string{root}}}, ch)
	var final scraper.ScrapeUpdate
	for u := range ch {
		require.NoError(t, u.FatalErr)
		if u.Processed == 2 {
			mdb.AssertNumberOfCalls(t, "ApplyScrapeResult", 1)
		}
		final = u
	}
	require.True(t, final.Done)
	assert.Equal(t, 1, final.Matched)
	mdb.AssertExpectations(t)
}

// agingClock reports no time passed the first time it is asked and
// BatchInterval every time after.
type agingClock struct {
	clockwork.Clock
	asked bool
}

func (c *agingClock) Since(time.Time) time.Duration {
	if !c.asked {
		c.asked = true
		return 0
	}
	return scraper.BatchInterval
}

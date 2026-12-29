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

package service

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	testmocks "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const mediaQueueWait = 10 * time.Second

// mediaQueueFixture runs the real media database, indexer and service watcher
// against scrapers the test holds open.
type mediaQueueFixture struct {
	t       *testing.T
	release map[string]chan struct{}
	watch   func()
	events  []string
	env     requests.RequestEnv
	mu      syncutil.Mutex
}

func (f *mediaQueueFixture) record(event string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
}

func (f *mediaQueueFixture) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

func (f *mediaQueueFixture) waitFor(events ...string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return slices.Equal(events, f.seen()) },
		mediaQueueWait, 5*time.Millisecond, "want %v, got %v", events, &f.events)
}

func (f *mediaQueueFixture) call(
	handler func(requests.RequestEnv) (any, error), params string,
) any {
	f.t.Helper()
	env := f.env
	env.Params = json.RawMessage(params)
	result, err := handler(env)
	require.NoError(f.t, err)
	return result
}

func newMediaQueueFixture(t *testing.T, scrapers ...string) *mediaQueueFixture {
	t.Helper()
	f := newStartingMediaQueueFixture(t, scrapers...)
	f.watch()
	return f
}

// newStartingMediaQueueFixture is a Core still starting: nothing runs until
// watch.
func newStartingMediaQueueFixture(t *testing.T, scrapers ...string) *mediaQueueFixture {
	t.Helper()
	methods.ClearIndexingStatus()
	methods.ClearScrapingStatus()
	methods.ClearQueuedMediaWork()
	pendingMediaWriteRetries.Store(0)
	f := &mediaQueueFixture{t: t, release: make(map[string]chan struct{})}

	registered := make(map[string]platforms.Scraper)
	for _, id := range scrapers {
		release := make(chan struct{})
		f.release[id] = release
		registered[id] = platforms.Scraper{ID: id, SupportsFillMissing: true, Scrape: func(
			ctx context.Context, _ *config.Instance, _ platforms.Platform, _ afero.Fs, _ *database.Database,
			_ scraper.ScrapeOptions, _ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			f.record("start " + id)
			go func() {
				defer close(ch)
				select {
				case <-release:
					f.record("finish " + id)
				case <-ctx.Done():
					f.record("stop " + id)
				}
				ch <- scraper.ScrapeUpdate{Done: true}
			}()
			return nil
		}}
	}

	pl := testmocks.NewMockPlatform()
	pl.On("Scrapers", mock.Anything).Return(registered)
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	pl.On("RootDirs", mock.Anything).Return([]string{t.TempDir()}).Maybe()
	pl.SetupBasicMock()
	db, cleanup := helpers.NewTestDatabase(t)
	st, ns := state.NewState(pl, "test-boot-uuid")
	ctx, cancel := context.WithCancel(context.Background())
	b := broker.NewBroker(ctx, ns)
	b.Start()

	// An index is recorded once, when it is over.
	notifs, subID := b.Subscribe(256, models.NotificationMediaIndexing)
	indexing := false
	go func() {
		for notif := range notifs {
			var status models.IndexingStatusResponse
			if json.Unmarshal(notif.Params, &status) != nil {
				continue
			}
			if indexing && !status.Indexing {
				f.record("index")
			}
			indexing = status.Indexing
		}
	}()

	f.env = requests.RequestEnv{
		Context: ctx, Platform: pl, Config: &config.Instance{}, State: st, Database: db,
		IndexPauser: syncutil.NewPauser(), ScrapePauser: syncutil.NewPauser(), ClientID: "127.0.0.1:1",
	}
	var watching sync.WaitGroup
	f.watch = func() {
		watching.Go(func() {
			watchMediaDBRecovery(ctx, b, pl, f.env.Config, db, st, f.env.IndexPauser, f.env.ScrapePauser,
				20*time.Millisecond, time.Minute)
		})
	}
	t.Cleanup(func() {
		st.StopService()
		cancel()
		watching.Wait()
		b.Unsubscribe(subID)
		require.Eventually(t, func() bool { return !methods.IsScrapingRunning() && !methods.IsIndexing() },
			mediaQueueWait, 5*time.Millisecond)
		b.Stop()
		cleanup()
		methods.ClearQueuedMediaWork()
		pendingMediaWriteRetries.Store(0)
	})
	return f
}

func (f *mediaQueueFixture) scrapeStatus() models.ScrapingStatusResponse {
	f.t.Helper()
	status, ok := f.call(methods.HandleMediaScrapeStatus, "").(models.ScrapingStatusResponse)
	require.True(f.t, ok)
	return status
}

func (f *mediaQueueFixture) stored() string {
	f.t.Helper()
	value, _, err := f.env.Database.UserDB.GetDeviceState(database.DeviceStateKeyQueuedMediaWork)
	require.NoError(f.t, err)
	return value
}

func TestQueuedIndexRunsAheadOfARunningScrape(t *testing.T) {
	f := newMediaQueueFixture(t, "covers")
	require.Equal(t, models.MediaQueuedResponse{},
		f.call(methods.HandleMediaScrape, `{"scraperId":"covers","force":true,"queue":true}`))
	f.waitFor("start covers")
	before, found, err := f.env.Database.MediaDB.GetScrapingOperation()
	require.NoError(t, err)
	require.True(t, found)

	require.Equal(t, models.MediaQueuedResponse{Queued: true},
		f.call(methods.HandleGenerateMedia, `{"queue":true}`))

	// The scrape carries on after the index as the same run, so what it had
	// already looked up is not looked up again.
	f.waitFor("start covers", "stop covers", "index", "start covers")
	after, found, err := f.env.Database.MediaDB.GetScrapingOperation()
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, before.RunID, after.RunID)
	require.True(t, f.scrapeStatus().Scraping)

	close(f.release["covers"])
	f.waitFor("start covers", "stop covers", "index", "start covers", "finish covers")
	require.Eventually(t, func() bool { return f.scrapeStatus().State == "completed" },
		mediaQueueWait, 5*time.Millisecond)
	_, found, err = f.env.Database.MediaDB.GetScrapingOperation()
	require.NoError(t, err)
	require.False(t, found)
}

func TestRequestsQueuedDuringAnIndexRunOnceAfterIt(t *testing.T) {
	f := newMediaQueueFixture(t, "covers")
	f.env.IndexPauser.Pause()
	f.call(methods.HandleGenerateMedia, `{"queue":true}`)
	require.True(t, methods.IsIndexing())

	covers := `{"scraperId":"covers","queue":true}`
	for range 3 {
		require.Equal(t, models.MediaQueuedResponse{Queued: true},
			f.call(methods.HandleGenerateMedia, `{"queue":true}`))
		require.Equal(t, models.MediaQueuedResponse{Queued: true}, f.call(methods.HandleMediaScrape, covers))
	}
	status := f.scrapeStatus()
	require.True(t, status.Queued)
	require.Equal(t, "covers", status.ScraperID)
	media, ok := f.call(methods.HandleMedia, "").(models.MediaResponse)
	require.True(t, ok)
	require.True(t, media.Database.Queued)

	close(f.release["covers"])
	f.env.IndexPauser.Resume()
	f.waitFor("index", "index", "start covers", "finish covers")
}

func TestQueuedScrapeSurvivesTheScrapeThatIsRunning(t *testing.T) {
	f := newMediaQueueFixture(t, "covers", "screens")
	f.call(methods.HandleMediaScrape, `{"scraperId":"covers"}`)
	f.waitFor("start covers")
	require.Equal(t, models.MediaQueuedResponse{Queued: true},
		f.call(methods.HandleMediaScrape, `{"scraperId":"screens","queue":true}`))
	close(f.release["covers"])
	close(f.release["screens"])
	f.waitFor("start covers", "finish covers", "start screens", "finish screens")
}

func TestCancellingOneScraperKeepsTheOthers(t *testing.T) {
	f := newMediaQueueFixture(t, "covers", "screens", "extra")
	db := f.env.Database.MediaDB
	op := database.ScrapingOperation{
		Version: 1, Status: "pending", ScraperID: "covers", Systems: []string{}, Pending: []database.ScrapeJob{
			{ScraperID: "extra", Systems: []string{}}, {ScraperID: "screens", Systems: []string{}},
		},
	}
	require.NoError(t, db.SetScrapingOperation(op))
	require.NoError(t, db.SetScrapingStatus("pending"))
	require.NoError(t, methods.ResumeMediaScrape(&f.env, op))
	f.waitFor("start covers")

	// One that waits, then the one that runs. The first is out of the stored
	// jobs at once, so nothing that resumes them brings it back.
	f.call(methods.HandleMediaScrapeCancel, `{"scraperId":"extra"}`)
	stored, found, err := db.GetScrapingOperation()
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "covers", stored.ScraperID)
	require.Len(t, stored.Pending, 1)
	require.Equal(t, "screens", stored.Pending[0].ScraperID)
	f.call(methods.HandleMediaScrapeCancel, `{"scraperId":"covers"}`)
	close(f.release["screens"])
	f.waitFor("start covers", "stop covers", "start screens", "finish screens")
}

func TestRequestedScrapeRunsAheadOfFillMissingRuns(t *testing.T) {
	f := newMediaQueueFixture(t, "covers", "details")
	op := database.ScrapingOperation{
		Version: 1, Status: "pending", ScraperID: "details", RunID: "fill", Systems: []string{}, FillMissing: true,
	}
	require.NoError(t, f.env.Database.MediaDB.SetScrapingOperation(op))
	require.NoError(t, f.env.Database.MediaDB.SetScrapingStatus("pending"))
	require.NoError(t, methods.ResumeMediaScrape(&f.env, op))
	f.waitFor("start details")

	f.call(methods.HandleMediaScrape, `{"scraperId":"covers","queue":true}`)
	close(f.release["covers"])
	f.waitFor("start details", "stop details", "start covers", "finish covers", "start details")
}

func TestCancellingDropsQueuedWork(t *testing.T) {
	f := newMediaQueueFixture(t, "covers")
	f.env.IndexPauser.Pause()
	f.call(methods.HandleGenerateMedia, `{}`)
	f.call(methods.HandleGenerateMedia, `{"queue":true}`)
	f.call(methods.HandleMediaScrape, `{"scraperId":"covers","queue":true}`)
	f.call(methods.HandleMediaScrapeCancel, "")
	f.call(methods.HandleMediaGenerateCancel, "")
	f.env.IndexPauser.Resume()
	f.waitFor("index")
	require.Never(t, func() bool { return len(f.seen()) > 1 }, 300*time.Millisecond, 10*time.Millisecond)
	require.False(t, f.scrapeStatus().Scraping)
}

func TestQueuedMediaWorkIsRestoredAfterARestart(t *testing.T) {
	f := newMediaQueueFixture(t, "covers")
	f.env.IndexPauser.Pause()
	f.call(methods.HandleGenerateMedia, `{}`)
	f.call(methods.HandleGenerateMedia, `{"queue":true,"systems":["SNES"]}`)
	f.call(methods.HandleMediaScrape, `{"scraperId":"covers","queue":true}`)
	stored := f.stored()
	require.Contains(t, stored, "SNES")
	require.Contains(t, stored, "covers")

	methods.ClearQueuedMediaWork()
	media, ok := f.call(methods.HandleMedia, "").(models.MediaResponse)
	require.True(t, ok)
	require.False(t, media.Database.Queued)
	methods.RestoreQueuedMediaWork(f.env.Database)
	close(f.release["covers"])
	f.env.IndexPauser.Resume()
	f.waitFor("index", "index", "start covers", "finish covers")
	require.Empty(t, f.stored(), "nothing is left to restore a second time")
}

// An index a restart cut short resumes from the system it reached. The one
// waiting behind it still covers every system.
func TestQueuedIndexRunsAfterAnInterruptedOne(t *testing.T) {
	f := newMediaQueueFixture(t)
	db := f.env.Database.MediaDB
	require.NoError(t, db.SetIndexingStatus(mediadb.IndexingStatusRunning))
	require.NoError(t, db.SetIndexingSystems([]string{"NES", "SNES"}))
	require.NoError(t, db.SetLastIndexedSystem("NES"))
	require.NoError(t, f.env.Database.UserDB.SetDeviceState(
		database.DeviceStateKeyQueuedMediaWork, `{"index":{}}`))
	methods.RestoreQueuedMediaWork(f.env.Database)
	f.waitFor("index", "index")
	status, err := db.GetIndexingStatus()
	require.NoError(t, err)
	require.Equal(t, mediadb.IndexingStatusCompleted, status)
}

func TestRebuildCannotBeQueued(t *testing.T) {
	f := newMediaQueueFixture(t)
	env := f.env
	env.Params = json.RawMessage(`{"rebuild":true,"queue":true}`)
	_, err := methods.HandleGenerateMedia(env)
	require.Equal(t, models.ErrorCategoryInvalidParams, models.ErrorCategoryOf(err))
}

// Cancelling an index takes its uncommitted writes with it. What waits behind
// it was accepted, and is kept.
func TestQueuedScrapeOutlivesACancelledIndex(t *testing.T) {
	f := newMediaQueueFixture(t, "covers")
	f.env.IndexPauser.Pause()
	f.call(methods.HandleGenerateMedia, `{}`)
	f.call(methods.HandleMediaScrape, `{"scraperId":"covers","queue":true}`)
	f.call(methods.HandleMediaGenerateCancel, "")
	f.env.IndexPauser.Resume()
	close(f.release["covers"])
	f.waitFor("index", "start covers", "finish covers")
}

// A start with both waiting: the index first, and the scrape does not begin
// only to step aside.
func TestRestoredIndexStartsBeforeAnInterruptedScrape(t *testing.T) {
	f := newStartingMediaQueueFixture(t, "covers")
	op := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusRunning, ScraperID: "covers", Systems: []string{},
	}
	require.NoError(t, f.env.Database.MediaDB.SetScrapingOperation(op))
	require.NoError(t, f.env.Database.MediaDB.SetScrapingStatus(mediadb.IndexingStatusRunning))
	require.NoError(t, f.env.Database.UserDB.SetDeviceState(
		database.DeviceStateKeyQueuedMediaWork, `{"index":{}}`))
	close(f.release["covers"])
	methods.RestoreQueuedMediaWork(f.env.Database)
	checkAndResumeScraping(f.env.Platform, f.env.Config, f.env.Database, f.env.State, f.env.ScrapePauser)
	require.False(t, methods.IsScrapingRunning())
	f.watch()
	f.waitFor("index", "start covers", "finish covers")
}

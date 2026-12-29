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
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	inboxservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	assertmock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errScrapeTestUnreachable = errors.New("scraper: server unreachable")

// emptyPlatformScraper returns a platforms.Scraper that immediately closes the
// update channel without emitting any updates.
func emptyPlatformScraper(id, name string) platforms.Scraper {
	return platforms.Scraper{
		ID:   id,
		Name: name,
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			go func() { close(ch) }()
			return nil
		},
	}
}

func fatalUpdatePlatformScraper(id string) platforms.Scraper {
	return platforms.Scraper{
		ID:   id,
		Name: "fatal update scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			go func() {
				ch <- scraper.ScrapeUpdate{FatalErr: errors.New("scrape failed")}
				close(ch)
			}()
			return nil
		},
	}
}

// errorPlatformScraper returns a platforms.Scraper whose Scrape always returns err.
func errorPlatformScraper(id string, err error) platforms.Scraper {
	return platforms.Scraper{
		ID:   id,
		Name: "error scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, _ chan<- scraper.ScrapeUpdate,
		) error {
			return err
		},
	}
}

func makeScrapeEnv(
	t *testing.T,
	scrapers map[string]platforms.Scraper,
	mockMediaDB *testhelpers.MockMediaDBI,
	params any,
) requests.RequestEnv {
	t.Helper()
	env, ns := makeScrapeEnvWithNotifications(t, scrapers, mockMediaDB, params)
	drainNotifications(t, ns)
	return env
}

// makeScrapeEnvWithNotifications is makeScrapeEnv for tests that read the
// published notifications themselves.
func makeScrapeEnvWithNotifications(
	t *testing.T,
	scrapers map[string]platforms.Scraper,
	mockMediaDB *testhelpers.MockMediaDBI,
	params any,
) (env requests.RequestEnv, ns <-chan models.Notification) {
	t.Helper()

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(scrapers)
	pl.SetupBasicMock()
	st, notifications := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		require.NoError(t, err)
		rawParams = b
	}

	return requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockMediaDB},
		Params:   rawParams,
	}, notifications
}

// receiveScrapeOptions waits for a fake scraper to be started, which happens
// after media.scrape has answered.
func receiveScrapeOptions(t *testing.T, got <-chan scraper.ScrapeOptions) scraper.ScrapeOptions {
	t.Helper()
	select {
	case opts := <-got:
		return opts
	case <-time.After(2 * time.Second):
		require.FailNow(t, "scraper was not started")
		return scraper.ScrapeOptions{}
	}
}

func waitScrapeNotification(t *testing.T, ns <-chan models.Notification) models.Notification {
	t.Helper()
	select {
	case n := <-ns:
		return n
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for media.scraping notification")
		return models.Notification{}
	}
}

// TestHandleMediaScrape_UnknownScraper verifies that supplying an unregistered
// scraperID returns a client error immediately without touching the DB.
func TestHandleMediaScrape_UnknownScraper(t *testing.T) {
	// Not parallel — calls ClearScrapingStatus which resets shared global state.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{},
		mockDB,
		models.MediaScrapeParams{ScraperID: "unknown"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown scraper")
}

// TestHandleMediaScrape_IndexingInProgress verifies that media.scrape is
// rejected while a media.generate (indexing) operation is running.
func TestHandleMediaScrape_IndexingInProgress(t *testing.T) {
	// Not parallel — manipulates shared statusInstance.
	ClearScrapingStatus()
	statusInstance.setRunning(true)
	defer statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	lease, acquireErr := mockDB.AcquireMediaWrite(database.MediaWriteOperationIndexing)
	require.NoError(t, acquireErr)
	defer lease.Release()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper")},
		mockDB,
		models.MediaScrapeParams{ScraperID: "test-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "media indexing is in progress")
}

// TestHandleMediaScrape_AlreadyRunning verifies that a second media.scrape
// call is rejected while one is already in progress.
func TestHandleMediaScrape_AlreadyRunning(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	scrapingStatusInstance.startIfNotRunning("test-scraper", false, false)
	defer scrapingStatusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper")},
		mockDB,
		models.MediaScrapeParams{ScraperID: "test-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scraping already in progress")
}

// TestHandleMediaScrape_InvalidParams verifies that missing required params
// return a client error.
func TestHandleMediaScrape_InvalidParams(t *testing.T) {
	// Not parallel — calls ClearScrapingStatus which resets shared global state.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	// scraperId is required — omitting it should fail validation.
	env := makeScrapeEnv(t, map[string]platforms.Scraper{}, mockDB, map[string]any{})

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
}

// expectScrapeFinished expects the scrape goroutine's one
// BackgroundOperationDone call and returns a wait for the goroutine to finish.
// The running flag alone is not proof: every test shares it, and a goroutine
// an earlier test left behind can clear it before this test's run is done.
func expectScrapeFinished(t *testing.T, mockDB *testhelpers.MockMediaDBI) func() {
	t.Helper()
	done := make(chan struct{})
	mockDB.On("BackgroundOperationDone").Run(func(assertmock.Arguments) {
		close(done)
	}).Return().Once()
	return func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("the scrape goroutine never called BackgroundOperationDone")
		}
		// clearIfOwner runs right after BackgroundOperationDone unwinds.
		require.Eventually(t, func() bool { return !IsScrapingRunning() }, 2*time.Second, 10*time.Millisecond)
	}
}

// TestHandleMediaScrape_HappyPath verifies that a valid request starts the
// goroutine, returns nil result, and sends an initial "scraping: true"
// notification followed by "done: true" once the channel closes.
func TestHandleMediaScrape_HappyPath(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("ClearScrapingOperation").Return(nil).Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(5, nil)
	// Linked rows take the run's results once it finishes, across every
	// system the run covered.
	mockDB.On("SyncLinkedMedia", assertmock.Anything, []string(nil), (*database.ScrapeScope)(nil)).Return(nil).Once()
	// What a scrape learned can tie a game to its other versions.
	mockDB.On("RecomputeVersionGroups", assertmock.Anything, []string(nil)).Return(nil).Once()

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper"),
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
	}

	result, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	// Collect notifications: expect at minimum the initial "scraping:true" and
	// the terminal "done:true" notifications.
	var gotStart, gotDone bool
	timeout := time.After(2 * time.Second)
	for !gotDone {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var payload models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &payload))
			assert.Equal(t, "test-scraper", payload.ScraperID)
			if payload.CurrentStepDisplay != nil && *payload.CurrentStepDisplay == preparingMediaScrapeDisplay {
				gotStart = true
				continue
			}
			assert.Equal(t, 5, payload.TotalScraped)
			if payload.Scraping && !payload.Done {
				gotStart = true
			}
			if payload.Done {
				gotDone = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for media.scraping notifications")
		}
	}

	assert.True(t, gotStart, "expected an initial scraping=true notification")
	assert.True(t, gotDone, "expected a done=true notification")

	// Wait for the goroutine to fully wind down before asserting status.
	scrapeFinished()
	mockDB.AssertCalled(t, "RecomputeVersionGroups", assertmock.Anything, []string(nil))

	statusResult, err := HandleMediaScrapeStatus(requests.RequestEnv{Context: context.Background()})
	require.NoError(t, err)
	status, ok := statusResult.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, "test-scraper", status.ScraperID)
	assert.False(t, status.Scraping)
	assert.True(t, status.Done)

	mockDB.AssertExpectations(t)
}

// A run whose linked games could not be updated has not finished: it ends
// failed with a reason and keeps its operation instead of reporting success.
func TestHandleMediaScrape_LinkSyncFailureFailsRun(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusFailed,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusFailed).Return(nil).Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	backgroundOperationDone := make(chan struct{})
	mockDB.On("BackgroundOperationDone").Run(func(assertmock.Arguments) {
		close(backgroundOperationDone)
	}).Return().Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(5, nil)
	mockDB.On("SyncLinkedMedia", assertmock.Anything, []string(nil), (*database.ScrapeScope)(nil)).
		Return(errors.New("database is locked")).Once()

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper"),
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	_, err := HandleMediaScrape(requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
	})
	require.NoError(t, err)

	var final models.ScrapingStatusResponse
	timeout := time.After(2 * time.Second)
	for !final.Done {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			require.NoError(t, json.Unmarshal(n.Params, &final))
		case <-timeout:
			t.Fatal("timed out waiting for the terminal media.scraping notification")
		}
	}
	assert.Equal(t, scrapeStateFailed, final.State)
	assert.Equal(t, "failed to update linked games", final.Error)
	assert.False(t, final.Scraping)

	select {
	case <-backgroundOperationDone:
	case <-time.After(2 * time.Second):
		t.Fatal("scrape did not release the database")
	}
	mockDB.AssertNotCalled(t, "ClearScrapingOperation")
	mockDB.AssertExpectations(t)
}

// TestHandleMediaScrape_TerminalCountUsesRefreshedStoredCount verifies the
// terminal notification reports the refreshed stored count rather than the
// value read before the refresh.
func TestHandleMediaScrape_TerminalCountUsesRefreshedStoredCount(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("ClearScrapingOperation").Return(nil).Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(5, nil)
	mockDB.On("RefreshScrapedMediaCounts", assertmock.Anything).Return(nil)
	mockDB.On("GetStoredScrapedMediaCount", assertmock.Anything, "test-scraper").Return(9, true, nil)

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"test-scraper": doneUpdatePlatformScraper("test-scraper", "Test Scraper"),
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	_, err := HandleMediaScrape(requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
	})
	require.NoError(t, err)

	timeout := time.After(2 * time.Second)
	for {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var payload models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &payload))
			if !payload.Done {
				continue
			}
			assert.Equal(t, 9, payload.TotalScraped)
			scrapeFinished()
			return
		case <-timeout:
			t.Fatal("timed out waiting for the terminal media.scraping notification")
		}
	}
}

// TestHandleMediaScrape_PublishesDoneAfterTagRefresh covers clients that
// re-read media.tags when a scrape reports completion. The terminal status has
// to wait for the tag cache refresh, or that read returns the pre-scrape tags.
func TestHandleMediaScrape_PublishesDoneAfterTagRefresh(t *testing.T) {
	tests := []struct {
		name    string
		scraper platforms.Scraper
	}{
		{name: "done update", scraper: doneUpdatePlatformScraper("test-scraper", "Test Scraper")},
		{name: "synthesized completion", scraper: emptyPlatformScraper("test-scraper", "Test Scraper")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Not parallel — manipulates shared scrapingStatusInstance.
			ClearScrapingStatus()
			statusInstance.clear()

			pl := mocks.NewMockPlatform()
			pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
				"test-scraper": tt.scraper,
			})
			pl.SetupBasicMock()
			st, ns := state.NewState(pl, "test")
			t.Cleanup(st.StopService)

			terminalSeen := func(n models.Notification) bool {
				if n.Method != models.NotificationMediaScraping {
					return false
				}
				var payload models.ScrapingStatusResponse
				require.NoError(t, json.Unmarshal(n.Params, &payload))
				return payload.Done || !payload.Scraping
			}
			doneBeforeRefresh := make(chan bool, 1)
			mockDB := testhelpers.NewMockMediaDBI()
			mockDB.On("SetScrapingOperation", database.ScrapingOperation{
				ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
			}).Return(nil).Once()
			mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
			mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
			mockDB.On("ClearScrapingOperation").Return(nil).Once()
			mockDB.On("WALCheckpoint").Return(nil).Once()
			mockDB.On("RefreshScrapeTagCache", assertmock.Anything).Run(func(assertmock.Arguments) {
				seen := false
				for {
					select {
					case n := <-ns:
						seen = seen || terminalSeen(n)
						continue
					default:
					}
					break
				}
				doneBeforeRefresh <- seen
			}).Return(nil).Once()
			mockDB.On("TrackBackgroundOperation").Return()
			mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
			scrapeFinished := expectScrapeFinished(t, mockDB)
			mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, nil)

			_, err := HandleMediaScrape(requests.RequestEnv{
				Context:  context.Background(),
				Platform: pl,
				State:    st,
				Database: &database.Database{MediaDB: mockDB},
				Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
			})
			require.NoError(t, err)

			select {
			case seen := <-doneBeforeRefresh:
				assert.False(t, seen, "completion must not be published before the tag cache refresh")
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for the tag cache refresh")
			}
			timeout := time.After(2 * time.Second)
			for {
				select {
				case n := <-ns:
					if terminalSeen(n) {
						scrapeFinished()
						mockDB.AssertExpectations(t)
						return
					}
				case <-timeout:
					t.Fatal("timed out waiting for the completion notification")
				}
			}
		})
	}
}

// doneUpdatePlatformScraper returns a scraper that emits a single Done=true
// update then closes the channel.
func doneUpdatePlatformScraper(id, name string) platforms.Scraper {
	return platforms.Scraper{
		ID:   id,
		Name: name,
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}
}

func TestHandleMediaScrape_NotifiesPreparingBeforeScraperStartFailure(t *testing.T) {
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusFailed,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusFailed).Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	// The goroutine clears the running flag (which IsScrapingRunning reads)
	// before its deferred BackgroundOperationDone unwinds, so polling
	// IsScrapingRunning is not proof the mock call already landed. Wait on
	// the call itself instead.
	backgroundOperationDone := make(chan struct{})
	mockDB.On("BackgroundOperationDone").Run(func(assertmock.Arguments) {
		close(backgroundOperationDone)
	}).Return().Once()

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"test-scraper": {
			ID:   "test-scraper",
			Name: "Test Scraper",
			Scrape: func(
				_ context.Context, _ *config.Instance, _ platforms.Platform,
				_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
				_ platforms.ScraperCustomOptions, _ chan<- scraper.ScrapeUpdate,
			) error {
				return errors.New("boom")
			},
		},
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
	}

	// The request is answered once the job is admitted; a scraper that fails
	// to start reports it through the failed notification.
	_, err := HandleMediaScrape(env)
	require.NoError(t, err)

	first := <-ns
	require.Equal(t, models.NotificationMediaScraping, first.Method)
	var payload models.ScrapingStatusResponse
	require.NoError(t, json.Unmarshal(first.Params, &payload))
	assert.True(t, payload.Scraping)
	require.NotNil(t, payload.CurrentStepDisplay)
	assert.Equal(t, preparingMediaScrapeDisplay, *payload.CurrentStepDisplay)

	second := <-ns
	require.Equal(t, models.NotificationMediaScraping, second.Method)
	var failedPayload models.ScrapingStatusResponse
	require.NoError(t, json.Unmarshal(second.Params, &failedPayload))
	assert.Equal(t, "test-scraper", failedPayload.ScraperID)
	assert.Equal(t, scrapeStateFailed, failedPayload.State)
	assert.False(t, failedPayload.Scraping)
	assert.True(t, failedPayload.Done)
	assert.False(t, failedPayload.Paused)
	assert.Equal(t, "failed to start media scrape", failedPayload.Error)
	select {
	case <-backgroundOperationDone:
	case <-time.After(2 * time.Second):
		t.Fatal("scraper start failure goroutine never called BackgroundOperationDone")
	}
	// The goroutine clears the running flag before this deferred call, so
	// receiving from the channel above already proves it is false here.
	assert.False(t, IsScrapingRunning())
	mockDB.AssertExpectations(t)
}

// TestHandleMediaScrape_WipesThumbCacheOnCompletion verifies that terminal
// scrape handling invalidates systems whose committed image properties changed.
// Both completion paths are covered: an explicit Done update and channel close.
func TestHandleMediaScrape_ForgetsResolvedThumbsOnCompletion(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance and the
	// process-wide thumb cache pointer.
	tests := []struct {
		name    string
		scraper platforms.Scraper
	}{
		{
			name:    "explicit done update",
			scraper: doneUpdatePlatformScraper("test-scraper", "Test Scraper"),
		},
		{
			name:    "synthesized done on channel close",
			scraper: emptyPlatformScraper("test-scraper", "Test Scraper"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ClearScrapingStatus()
			statusInstance.clear()

			fs := afero.NewMemMapFs()
			oldCache := &mediaThumbCache{
				fs:       fs,
				dir:      filepath.Join("images", mediaThumbCacheDirName, mediaThumbCacheVersionDir()),
				resolved: make(map[string]resolvedThumb),
			}
			mediaID := int64(1)
			ref := mediaRefParam{MediaID: &mediaID}
			path := setMediaThumbCacheForTest(t, oldCache, "f:1:1:/boxart.png", 100, []byte("png-data"), "image/png")
			oldCache.setResolvedThumb(ref, nil, 100, resolvedThumb{
				system: "SNES", typeTag: "property:image-boxart", path: path, contentType: "image/png",
			})
			mediaThumbCachePointer.Store(oldCache)
			t.Cleanup(func() { mediaThumbCachePointer.Store(nil) })

			mockDB := testhelpers.NewMockMediaDBI()
			mockDB.ScrapeImageSystems = []string{"SNES"}
			mockDB.On("SetScrapingOperation", database.ScrapingOperation{
				ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
			}).Return(nil).Once()
			mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
			mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
			mockDB.On("ClearScrapingOperation").Return(nil).Once()
			mockDB.On("WALCheckpoint").Return(nil).Once()
			mockDB.On("TrackBackgroundOperation").Return()
			mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
			scrapeFinished := expectScrapeFinished(t, mockDB)
			mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, nil)

			pl := mocks.NewMockPlatform()
			pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
				"test-scraper": tt.scraper,
			})
			pl.SetupBasicMock()
			st, ns := state.NewState(pl, "test")
			t.Cleanup(st.StopService)

			env := requests.RequestEnv{
				Context:  context.Background(),
				Platform: pl,
				State:    st,
				Database: &database.Database{MediaDB: mockDB},
				Params:   json.RawMessage(`{"scraperId":"test-scraper"}`),
			}

			result, err := HandleMediaScrape(env)
			require.NoError(t, err)
			assert.Equal(t, NoContent{}, result)

			var gotDone bool
			timeout := time.After(2 * time.Second)
			for !gotDone {
				select {
				case n := <-ns:
					if n.Method != models.NotificationMediaScraping {
						continue
					}
					var payload models.ScrapingStatusResponse
					require.NoError(t, json.Unmarshal(n.Params, &payload))
					if payload.Done {
						gotDone = true
					}
				case <-timeout:
					t.Fatal("timed out waiting for done=true notification")
				}
			}

			scrapeFinished()

			assert.Same(t, oldCache, mediaThumbCachePointer.Load())
			_, memoOK := oldCache.getResolvedThumb(ref, nil, 100)
			assert.False(t, memoOK, "scrape completion makes changed covers resolve their source again")
			_, _, found := oldCache.get("f:1:1:/boxart.png", 100)
			assert.True(t, found, "cached thumbnails are named by source and survive the scrape")
		})
	}
}

func TestInvalidateChangedScrapeThumbnails_NoChangesPreservesCache(t *testing.T) {
	fs := afero.NewMemMapFs()
	cache := &mediaThumbCache{
		fs: fs, dir: filepath.Join("images", mediaThumbCacheDirName, mediaThumbCacheVersionDir()),
		resolved: make(map[string]resolvedThumb),
	}
	mediaID := int64(1)
	ref := mediaRefParam{MediaID: &mediaID}
	path := setMediaThumbCacheForTest(t, cache, "f:1:1:/boxart.png", 256, []byte("cached"), "image/webp")
	cache.setResolvedThumb(ref, nil, 256, resolvedThumb{system: "SNES", path: path, contentType: "image/webp"})
	mediaThumbCachePointer.Store(cache)
	t.Cleanup(func() { mediaThumbCachePointer.Store(nil) })

	invalidateChangedScrapeThumbnails(testhelpers.NewMockMediaDBI())

	_, memoOK := cache.getResolvedThumb(ref, nil, 256)
	assert.True(t, memoOK, "metadata-only scrape must keep resolved thumbnails")
}

func TestHandleMediaScrape_ResumesStalePauseForBackgroundMedia(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("ClearScrapingOperation").Return(nil).Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, nil)

	pauser := syncutil.NewPauser()
	pauser.Pause()
	// The scraper's own Scrape function now runs on the background goroutine
	// media.scrape starts once the job is admitted, so this is read only after
	// synchronizing on the initial "scraping" notification below.
	var scraperSawPaused atomic.Bool
	testScraper := platforms.Scraper{
		ID:   "test-scraper",
		Name: "Test Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			scraperSawPaused.Store(opts.Pauser != nil && opts.Pauser.IsPaused())
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{"test-scraper": testScraper})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)
	background := models.NewActiveMedia("Audio", "Audio", "song.mp3", "Song", platforms.NativeAudioLauncherID)
	st.SetBackgroundMedia(background)

	env := requests.RequestEnv{
		Context:      context.Background(),
		Platform:     pl,
		State:        st,
		Database:     &database.Database{MediaDB: mockDB},
		Params:       json.RawMessage(`{"scraperId":"test-scraper"}`),
		ScrapePauser: pauser,
	}

	result, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)
	assert.False(t, pauser.IsPaused())

	var gotStart bool
	timeout := time.After(2 * time.Second)
	for !gotStart {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var payload models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &payload))
			if payload.Scraping && !payload.Done {
				assert.False(t, payload.Paused)
				// The initial notification is published after the scraper's own
				// Scrape function has already run on the background goroutine, so
				// scraperSawPaused is safe to read from here on.
				assert.False(t, scraperSawPaused.Load())
				gotStart = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for initial media.scraping notification")
		}
	}

	scrapeFinished()
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrape_FatalUpdateDoesNotSynthesizeDone(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	fs := afero.NewMemMapFs()
	cache := &mediaThumbCache{
		fs: fs, dir: filepath.Join("images", mediaThumbCacheDirName, mediaThumbCacheVersionDir()),
		resolved: make(map[string]resolvedThumb),
	}
	mediaID := int64(1)
	ref := mediaRefParam{MediaID: &mediaID}
	path := setMediaThumbCacheForTest(t, cache, "f:1:1:/boxart.png", 256, []byte("cached"), "image/webp")
	cache.setResolvedThumb(ref, nil, 256, resolvedThumb{system: "SNES", path: path, contentType: "image/webp"})
	mediaThumbCachePointer.Store(cache)
	t.Cleanup(func() { mediaThumbCachePointer.Store(nil) })

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.ScrapeImageSystems = []string{"SNES"}
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "fail-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(nil).Once()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "fail-scraper", Version: 1, Status: mediadb.IndexingStatusFailed,
	}).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusFailed).Return(nil).Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	// Writes before the failure committed, so their tags must still be refreshed.
	mockDB.On("RefreshScrapeTagCache", assertmock.Anything).Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "fail-scraper").Return(0, nil)

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"fail-scraper": fatalUpdatePlatformScraper("fail-scraper"),
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"fail-scraper"}`),
	}

	result, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	scrapeFinished()
	_, memoOK := cache.getResolvedThumb(ref, nil, 256)
	assert.False(t, memoOK, "failed scrape must re-resolve artwork changed before failure")

	var sawFailure bool
	for {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var payload models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &payload))
			assert.False(t, payload.Done, "fatal scrape must not synthesize a completed Done update")
			if payload.State == scrapeStateFailed {
				sawFailure = true
			}
		default:
			assert.True(t, sawFailure, "expected failed scraping notification")
			mockDB.AssertExpectations(t)
			return
		}
	}
}

func TestHandleMediaScrapeStatus_NoRun(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetTotalScrapedMediaCount", assertmock.Anything).Return(7, nil)

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Empty(t, status.ScraperID)
	assert.False(t, status.Scraping)
	assert.False(t, status.Done)
	assert.Equal(t, 7, status.TotalScraped)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_IdleUsesStoredCountWithoutQuery(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetStoredScrapedMediaCount", assertmock.Anything, "").Return(9, true, nil)

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, 9, status.TotalScraped)
	mockDB.AssertNotCalled(t, "GetTotalScrapedMediaCount", assertmock.Anything)
}

func TestHandleMediaScrapeStatus_QueryTimeoutFallsBackToStoredCount(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	publishScrapingStatus(make(chan models.Notification, 1), &models.ScrapingStatusResponse{
		ScraperID: "test-scraper",
		Scraping:  true,
	})

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, context.DeadlineExceeded)
	mockDB.On("GetStoredScrapedMediaCount", assertmock.Anything, "test-scraper").Return(12, true, nil)

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, 12, status.TotalScraped, "a timed-out count must not report zero")
}

func TestWithMediaCounts(t *testing.T) {
	t.Parallel()

	t.Run("settled status gets the library size", func(t *testing.T) {
		t.Parallel()
		mockDB := testhelpers.NewMockMediaDBI()
		mockDB.On("GetTotalMediaCount").Return(1234, nil)
		mockDB.On("GetMissingMediaCount").Return(5, nil)

		resp := WithMediaCounts(&models.IndexingStatusResponse{Exists: true}, mockDB)
		require.NotNil(t, resp.TotalMedia)
		require.NotNil(t, resp.MissingMedia)
		assert.Equal(t, 1234, *resp.TotalMedia)
		assert.Equal(t, 5, *resp.MissingMedia)
	})

	t.Run("indexing status is left alone", func(t *testing.T) {
		t.Parallel()
		mockDB := testhelpers.NewMockMediaDBI()
		resp := WithMediaCounts(&models.IndexingStatusResponse{Exists: true, Indexing: true}, mockDB)
		assert.Nil(t, resp.TotalMedia)
		mockDB.AssertNotCalled(t, "GetTotalMediaCount")
	})

	t.Run("no database leaves counts unset", func(t *testing.T) {
		t.Parallel()
		missing := WithMediaCounts(&models.IndexingStatusResponse{Exists: false}, testhelpers.NewMockMediaDBI())
		assert.Nil(t, missing.TotalMedia)
		assert.Nil(t, WithMediaCounts(&models.IndexingStatusResponse{Exists: true}, nil).TotalMedia)
	})

	t.Run("count errors leave the field unset", func(t *testing.T) {
		t.Parallel()
		mockDB := testhelpers.NewMockMediaDBI()
		mockDB.On("GetTotalMediaCount").Return(0, errors.New("boom"))
		mockDB.On("GetMissingMediaCount").Return(0, errors.New("boom"))
		resp := WithMediaCounts(&models.IndexingStatusResponse{Exists: true}, mockDB)
		assert.Nil(t, resp.TotalMedia)
		assert.Nil(t, resp.MissingMedia)
	})
}

func TestFallbackScrapedMediaCount_ReadsStoredCountAfterContextExpired(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	expired, cancel := context.WithCancel(context.Background())
	cancel()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetStoredScrapedMediaCount", assertmock.MatchedBy(func(ctx context.Context) bool {
		return ctx.Err() == nil
	}), "test-scraper").Return(8, true, nil)

	count := fallbackScrapedMediaCount(expired, &database.Database{MediaDB: mockDB}, "test-scraper")
	assert.Equal(t, 8, count, "the stored read must not inherit the expired caller context")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_UsesFreshCachedCount(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	scrapingStatusInstance.updateCountCache("test-scraper", 5, time.Now())
	publishScrapingStatus(make(chan models.Notification, 1), &models.ScrapingStatusResponse{
		ScraperID:    "test-scraper",
		SystemID:     "SNES",
		Processed:    42,
		Total:        100,
		Matched:      38,
		Skipped:      4,
		TotalScraped: 5,
		Scraping:     true,
	})

	mockDB := testhelpers.NewMockMediaDBI()

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, 5, status.TotalScraped)
	mockDB.AssertNotCalled(t, "GetScrapedMediaCount", assertmock.Anything, "test-scraper")
}

func TestHandleMediaScrapeStatus_TracksLatestProgress(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	publishScrapingStatus(make(chan models.Notification, 1), &models.ScrapingStatusResponse{
		ScraperID: "test-scraper",
		SystemID:  "SNES",
		Processed: 42,
		Total:     100,
		Matched:   38,
		Skipped:   4,
		Scraping:  true,
	})

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(11, nil)

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, models.ScrapingStatusResponse{
		ScraperID:    "test-scraper",
		SystemID:     "SNES",
		State:        "running",
		Processed:    42,
		Total:        100,
		Matched:      38,
		Skipped:      4,
		TotalScraped: 11,
		Scraping:     true,
		Paused:       false,
	}, status)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_IgnoresScrapedCountError(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	publishScrapingStatus(make(chan models.Notification, 1), &models.ScrapingStatusResponse{
		ScraperID: "test-scraper",
		SystemID:  "SNES",
		Processed: 12,
		Total:     20,
		Matched:   10,
		Skipped:   2,
		Scraping:  true,
	})

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, errors.New("count failed"))

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, "test-scraper", status.ScraperID)
	assert.Equal(t, "SNES", status.SystemID)
	assert.Equal(t, 12, status.Processed)
	assert.Equal(t, 20, status.Total)
	assert.Equal(t, 10, status.Matched)
	assert.Equal(t, 2, status.Skipped)
	assert.Zero(t, status.TotalScraped)
	assert.True(t, status.Scraping)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_BoundsSlowScrapedCount(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetTotalScrapedMediaCount", assertmock.Anything).
		Run(func(args assertmock.Arguments) {
			ctx, ok := args.Get(0).(context.Context)
			require.True(t, ok)
			<-ctx.Done()
		}).
		Return(0, context.DeadlineExceeded).
		Once()

	started := time.Now()
	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})

	require.NoError(t, err)
	assert.Less(t, time.Since(started), 3*time.Second)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Zero(t, status.TotalScraped)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_UsesCachedCountWhenRefreshTimesOut(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	scrapingStatusInstance.updateCountCache("", 9, time.Now().Add(-scrapeTotalScrapedRefreshInterval-time.Second))

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetTotalScrapedMediaCount", assertmock.Anything).
		Return(0, context.DeadlineExceeded).
		Once()

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})

	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, 9, status.TotalScraped)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_BacksOffAfterScrapedCountTimeout(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetTotalScrapedMediaCount", assertmock.Anything).
		Return(0, context.DeadlineExceeded).
		Once()

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Zero(t, status.TotalScraped)

	result, err = HandleMediaScrapeStatus(requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
	})
	require.NoError(t, err)
	status, ok = result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Zero(t, status.TotalScraped)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_UsesScrapePauser(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	publishScrapingStatus(make(chan models.Notification, 1), &models.ScrapingStatusResponse{
		ScraperID: "test-scraper",
		Scraping:  true,
	})
	pauser := syncutil.NewPauser()
	pauser.Pause()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, nil)

	result, err := HandleMediaScrapeStatus(requests.RequestEnv{
		Context:      context.Background(),
		Database:     &database.Database{MediaDB: mockDB},
		ScrapePauser: pauser,
	})
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.True(t, status.Paused)
	mockDB.AssertExpectations(t)
}

// TestResumeMediaScrape_RestoresStoredOptions verifies that a resumed job
// starts its scraper with the stored scope, systems, run ID and force flag.
func TestResumeMediaScrape_RestoresStoredOptions(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	operation := database.ScrapingOperation{
		Scope: &database.ScrapeScope{
			SystemID: "SNES", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "games")), Subtree: true,
		},
		ScraperID: "resume-scraper",
		Systems:   []string{"SNES"},
		RunID:     "resume-run",
		Force:     true,
	}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapingOperation").Return(operation, true, nil).Once()
	mockDB.On("GetScrapingStatus").Return(mediadb.IndexingStatusPending, nil).Once()
	upgraded := operation
	upgraded.Version, upgraded.Status = 1, mediadb.IndexingStatusRunning
	mockDB.On("SetScrapingOperation", upgraded).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("ClearScrapeRunMarkers", assertmock.Anything, "resume-scraper", "resume-run").Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "resume-scraper").Return(0, nil)
	mockDB.On("ClearScrapingOperation").Return(nil).Once()

	gotOptions := make(chan scraper.ScrapeOptions, 1)
	resumeScraper := platforms.Scraper{
		ID:   "resume-scraper",
		Name: "Resume Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			gotOptions <- opts
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"resume-scraper": resumeScraper},
		mockDB,
		nil,
	)

	require.NoError(t, ResumeMediaScrape(&env, operation))
	opts := receiveScrapeOptions(t, gotOptions)
	assert.Equal(t, []string{"SNES"}, opts.Systems)
	assert.Equal(t, "resume-run", opts.RunID)
	assert.Equal(t, operation.Scope, opts.Scope)
	assert.True(t, opts.Force)
	scrapeFinished()
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrape_PassesResolvedScopeToScraper(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	id := int64(42)
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "game.nes"))
	row := database.MediaFullRow{
		Media:  database.Media{DBID: id, Path: path},
		System: database.System{DBID: 1, SystemID: "NES"},
	}
	expectedScope := &database.ScrapeScope{SystemID: "NES", Path: path, MediaID: id}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetMediaWithTitleAndSystem", assertmock.Anything, id).Return(&row, nil).Once()
	mockDB.On("SetScrapingOperation", assertmock.MatchedBy(func(operation database.ScrapingOperation) bool {
		return operation.Scope != nil && *operation.Scope == *expectedScope
	})).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "scope-scraper").Return(0, nil)
	mockDB.On("ClearScrapingOperation").Return(nil).Once()

	gotOptions := make(chan scraper.ScrapeOptions, 1)
	scopeScraper := platforms.Scraper{
		ID: "scope-scraper", Name: "Scope Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			gotOptions <- opts
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"scope-scraper": scopeScraper},
		mockDB,
		models.MediaScrapeParams{
			ScraperID: "scope-scraper",
			Scope:     &models.MediaScrapeScope{MediaID: &id},
		},
	)

	_, err := HandleMediaScrape(env)
	require.NoError(t, err)
	opts := receiveScrapeOptions(t, gotOptions)
	require.Equal(t, expectedScope, opts.Scope)
	require.Equal(t, []string{"NES"}, opts.Systems)
	scrapeFinished()
	mockDB.AssertExpectations(t)
}

// Issue #1584: on a MiSTer, a scraper's startup (finding installed packs on
// the SD card) took longer than the TUI waits, so a scrape that did start was
// reported as failed. media.scrape answers once the job is admitted.
func TestHandleMediaScrape_AnswersBeforeScraperStartupFinishes(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", assertmock.Anything).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "slow-scraper").Return(0, nil)
	mockDB.On("ClearScrapingOperation").Return(nil).Once()

	startupRelease := make(chan struct{})
	slowScraper := platforms.Scraper{
		ID: "slow-scraper", Name: "Slow Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			<-startupRelease
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"slow-scraper": slowScraper},
		mockDB,
		models.MediaScrapeParams{ScraperID: "slow-scraper"},
	)

	answered := make(chan error, 1)
	go func() {
		_, err := HandleMediaScrape(env)
		answered <- err
	}()
	select {
	case err := <-answered:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		close(startupRelease)
		require.FailNow(t, "media.scrape waited for the scraper's startup")
	}
	assert.True(t, IsScrapingRunning(), "the admitted scrape is running while its startup finishes")

	close(startupRelease)
	scrapeFinished()
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrapeStatus_UsesPersistedRunningOperation(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	operation := database.ScrapingOperation{ScraperID: "stored-scraper", Force: true}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapingStatus").Return(mediadb.IndexingStatusPending, nil).Once()
	mockDB.On("GetScrapingOperation").Return(operation, true, nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "stored-scraper").Return(12, nil).Once()

	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{},
		mockDB,
		nil,
	)

	result, err := HandleMediaScrapeStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, "stored-scraper", status.ScraperID)
	assert.Equal(t, "running", status.State)
	assert.True(t, status.Scraping)
	assert.True(t, status.Force)
	assert.Equal(t, 12, status.TotalScraped)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrape_PersistStatusErrorClearsRunning(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	operation := database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}
	mockDB.On("SetScrapingOperation", operation).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(errors.New("status failed")).Once()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper")},
		mockDB,
		models.MediaScrapeParams{ScraperID: "test-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to persist scraping status")
	assert.False(t, IsScrapingRunning())
	assert.Equal(t, database.MediaWriteOperationNone, mockDB.ActiveMediaWriteOperation())
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrape_PersistOperationErrorClearsRunning(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", database.ScrapingOperation{
		ScraperID: "test-scraper", Version: 1, Status: mediadb.IndexingStatusRunning,
	}).Return(errors.New("persist failed")).Once()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper")},
		mockDB,
		models.MediaScrapeParams{ScraperID: "test-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to persist scraping operation")
	assert.False(t, IsScrapingRunning())
	assert.Equal(t, database.MediaWriteOperationNone, mockDB.ActiveMediaWriteOperation())
	mockDB.AssertExpectations(t)
}

// TestHandleMediaScrape_ScraperInitError verifies that when the scraper's
// Scrape method returns an error, the scraping status is cleared and the
// lease released.
func TestHandleMediaScrape_ScraperInitError(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	scrapeErr := errors.New("connection refused")
	failingScraper := errorPlatformScraper("fail-scraper", scrapeErr)

	mockDB := testhelpers.NewMockMediaDBI()
	// Startup itself is tracked, even when no producer goroutine is created.
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"fail-scraper": failingScraper},
		mockDB,
		models.MediaScrapeParams{ScraperID: "fail-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.NoError(t, err, "startup runs after the request is answered")

	scrapeFinished()
	require.Eventually(t, func() bool {
		return !IsScrapingRunning() && mockDB.ActiveMediaWriteOperation() == database.MediaWriteOperationNone
	}, 2*time.Second, 10*time.Millisecond, "a failed start clears the status and releases the lease")
	mockDB.AssertExpectations(t)
}

// TestHandleMediaScrapeCancel_NoneRunning verifies the response when no
// scraping is active.
func TestHandleMediaScrapeCancel_NoneRunning(t *testing.T) {
	ClearScrapingStatus()

	env := requests.RequestEnv{Context: context.Background()}
	result, err := HandleMediaScrapeCancel(env)
	require.NoError(t, err)
	resp, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no scraping operation is currently running", resp["message"])
}

// TestHandleMediaScrapeCancel_CancelsActive verifies that an active scrape is
// cancelled and the response message reflects that.
func TestHandleMediaScrapeCancel_CancelsActive(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	ctx, cancel := context.WithCancel(context.Background())
	scrapingStatusInstance.startIfNotRunning("test-scraper", false, false)
	scrapingStatusInstance.setCancelFunc(cancel)
	defer func() {
		cancel()
		scrapingStatusInstance.clear()
	}()

	env := requests.RequestEnv{Context: ctx}
	result, err := HandleMediaScrapeCancel(env)
	require.NoError(t, err)

	resp, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "scraping cancelled", resp["message"])

	statusResult, err := HandleMediaScrapeStatus(requests.RequestEnv{Context: context.Background()})
	require.NoError(t, err)
	status, ok := statusResult.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.False(t, status.Scraping)
	assert.True(t, status.Done)
	assert.Equal(t, "cancelled", status.State)
}

func TestScrapeQueueSortsWaitingJobsWithNewOnes(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	// An earlier index left a catalog job waiting; this one adds the device's
	// own arcade source, which must fill first.
	waiting := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "gamedatabase", RunID: "waiting", FillMissing: true, Systems: []string{"Arcade"},
		Pending: []database.ScrapeJob{
			{ScraperID: "mister-docs", RunID: "docs", FillMissing: true, Systems: []string{"Arcade"}},
		},
	}
	db.On("GetScrapingOperation").Return(waiting, true, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		var ok bool
		stored, ok = args.Get(0).(database.ScrapingOperation)
		require.True(t, ok)
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()

	scrapers := map[string]platforms.Scraper{
		"mister-arcade": {ID: "mister-arcade", AutoScrapeOrder: scraper.AutoOrderDevice},
		"gamedatabase":  {ID: "gamedatabase", AutoScrapeOrder: scraper.AutoOrderCatalog},
		"mister-docs":   {ID: "mister-docs", AutoScrapeOrder: scraper.AutoOrderDocuments},
	}
	arcade := database.ScrapeJob{ScraperID: "mister-arcade", FillMissing: true, Systems: []string{"Arcade"}}
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{arcade}, scrapers))

	require.Equal(t, "mister-arcade", stored.ScraperID)
	require.NotEmpty(t, stored.RunID)
	require.Len(t, stored.Pending, 2)
	require.Equal(t, "gamedatabase", stored.Pending[0].ScraperID)
	require.Equal(t, "waiting", stored.Pending[0].RunID, "the waiting job keeps its run and its markers")
	require.Equal(t, "mister-docs", stored.Pending[1].ScraperID)
}

// A job this process queued has not run, so resuming it at the head of the
// queue needs no cleanup for writes lost to a restart; a job carried over from
// an earlier run does.
func TestScrapeRunQueuedHereOnlyForJobsQueuedHere(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	carried := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "manual", RunID: "carried-over", FillMissing: true, Systems: []string{"SNES"},
	}
	db.On("GetScrapingOperation").Return(carried, true, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		var ok bool
		stored, ok = args.Get(0).(database.ScrapingOperation)
		require.True(t, ok)
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()
	job := database.ScrapeJob{ScraperID: "local", FillMissing: true, Systems: []string{"NES"}}
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{job}, nil))
	require.Len(t, stored.Pending, 1)
	// The queue is sorted by scraper ID, so the new job runs first.
	require.Equal(t, "local", stored.ScraperID)
	require.Equal(t, "carried-over", stored.Pending[0].RunID)
	queued := stored.RunID
	t.Cleanup(func() { queuedScrapeRuns.remove(queued) })

	assert.True(t, ScrapeRunQueuedHere(queued), "a run queued here has not started")
	assert.False(t, ScrapeRunQueuedHere("carried-over"), "a run carried over may have written")
	assert.False(t, ScrapeRunQueuedHere(""))
	queuedScrapeRuns.remove(queued)
	assert.False(t, ScrapeRunQueuedHere(queued), "a run that has started is no longer only queued")
	db.AssertExpectations(t)
}

func TestScrapeQueuePreservesAndDeduplicatesPendingWork(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	old := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "manual", RunID: "retained", Force: true, Systems: []string{"SNES"},
	}
	db.On("GetScrapingOperation").Return(old, true, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		var ok bool
		stored, ok = args.Get(0).(database.ScrapingOperation)
		require.True(t, ok)
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()
	job := database.ScrapeJob{ScraperID: "local", FillMissing: true, Systems: []string{"Pinball"}}
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{job, job}, nil))
	require.Equal(t, old.ScraperID, stored.ScraperID)
	require.Equal(t, old.RunID, stored.RunID)
	require.True(t, stored.Force)
	require.Len(t, stored.Pending, 1)
	require.True(t, stored.Pending[0].FillMissing)
	require.NotEmpty(t, stored.Pending[0].RunID)
	db.AssertExpectations(t)
}

func TestScrapeQueueCancellationFencesAdvancement(t *testing.T) {
	s := &scrapingStatus{running: true}
	db := testhelpers.NewMockMediaDBI()
	op := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "first", RunID: "one", Pending: []database.ScrapeJob{{ScraperID: "second"}},
	}
	db.On("GetScrapingOperation").Return(op, true, nil).Once()
	cancelled := op
	cancelled.Status = mediadb.IndexingStatusCancelled
	db.On("SetScrapingOperation", cancelled).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusCancelled).Return(nil).Once()
	db.On("ClearScrapingOperation").Return(nil).Once()
	ok, err := s.cancelPersisted(db)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = s.advance(t.Context(), db, &op)
	require.ErrorIs(t, err, context.Canceled)
	db.AssertExpectations(t)
	db.AssertNumberOfCalls(t, "SetScrapingOperation", 1)
}

// scrapeObservation records what a scraper saw on the queue worker, so the
// assertions can run on the test goroutine where FailNow is legal.
type scrapeObservation struct {
	pauser      *syncutil.Pauser
	tracked     bool
	fillMissing bool
	force       bool
}

func TestResumeMediaScrapeUsesOneOrdinaryQueue(t *testing.T) {
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	pauser := syncutil.NewPauser()
	var stored []database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		stored = append(stored, args.Get(0).(database.ScrapingOperation))
	}).Return(nil).Twice()
	db.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	db.On("ClearScrapingOperation").Return(nil).Once()
	// require calls FailNow, which is Goexit, and these callbacks run on the
	// queue worker. Killing that goroutine hangs the queue instead of failing
	// the test, so record what was seen and assert it after the queue finishes.
	storedWhenRetiring := -1
	var events []string
	db.On("ClearScrapeRunMarkers", assertmock.Anything, "first", "one").Run(func(assertmock.Arguments) {
		storedWhenRetiring = len(stored)
		events = append(events, "clear:first")
	}).Return(nil).Once()
	db.On("ClearScrapeRunMarkers", assertmock.Anything, "second", "two").Run(func(assertmock.Arguments) {
		events = append(events, "clear:second")
	}).Return(nil).Once()
	db.On("RefreshScrapeTagCache", assertmock.Anything).Run(func(assertmock.Arguments) {
		events = append(events, "refresh")
	}).Return(nil).Twice()
	db.On("WALCheckpoint").Return(nil).Twice()
	tracked := false
	db.On("TrackBackgroundOperation").Run(func(assertmock.Arguments) { tracked = true }).Return().Once()
	db.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	finished := make(chan struct{})
	db.On("BackgroundOperationDone").Run(func(assertmock.Arguments) {
		events = append(events, "done")
		close(finished)
	}).Return().Once()
	db.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(0, nil)
	var calls []string
	var observed []scrapeObservation
	scrapers := make(map[string]platforms.Scraper)
	for _, id := range []string{"first", "second"} {
		scrapers[id] = platforms.Scraper{ID: id, SupportsFillMissing: true, Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform, _ afero.Fs, _ *database.Database,
			opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			observed = append(observed, scrapeObservation{
				tracked: tracked, pauser: opts.Pauser,
				fillMissing: opts.FillMissing, force: opts.Force,
			})
			calls = append(calls, id)
			ch <- scraper.ScrapeUpdate{Done: true}
			close(ch)
			return nil
		}}
	}
	env := makeScrapeEnv(t, scrapers, db, nil)
	env.ScrapePauser = pauser
	op := database.ScrapingOperation{
		Version: 1, ScraperID: "first", RunID: "one", FillMissing: true,
		Systems: []string{"Pinball"}, Pending: []database.ScrapeJob{
			{ScraperID: "second", RunID: "two", FillMissing: true, Systems: []string{"Arcade"}},
		},
	}
	// Each job's linked rows are synced for that job's own systems.
	db.On("SyncLinkedMedia", assertmock.Anything, []string{"Pinball"}, (*database.ScrapeScope)(nil)).Return(nil).Once()
	db.On("SyncLinkedMedia", assertmock.Anything, []string{"Arcade"}, (*database.ScrapeScope)(nil)).Return(nil).Once()
	// Versions are regrouped for those systems alone, not the whole library.
	db.On("RecomputeVersionGroups", assertmock.Anything, []string{"Pinball"}).Return(nil).Once()
	db.On("RecomputeVersionGroups", assertmock.Anything, []string{"Arcade"}).Return(nil).Once()
	db.On("GetScrapingOperation").Return(op, true, nil).Once()
	db.On("GetScrapingStatus").Return(mediadb.IndexingStatusPending, nil).Once()
	require.NoError(t, ResumeMediaScrape(&env, op))
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("scraper queue did not finish")
	}
	require.Equal(t, []string{"first", "second"}, calls)
	db.AssertNumberOfCalls(t, "RecomputeVersionGroups", 2)
	require.Equal(t, 2, storedWhenRetiring,
		"next job must be durable before retiring previous markers")
	require.Equal(t, []string{"clear:first", "refresh", "clear:second", "refresh", "done"}, events,
		"each job must refresh the tag cache after its markers are cleared and before the database is released")
	require.Len(t, observed, 2)
	for i := range observed {
		require.True(t, observed[i].tracked,
			"startup must be registered before the scraper accesses the database")
		require.Same(t, pauser, observed[i].pauser)
		require.True(t, observed[i].fillMissing)
		require.False(t, observed[i].force)
	}
	require.Len(t, stored, 2)
	require.Equal(t, "second", stored[1].ScraperID)
	require.Equal(t, "two", stored[1].RunID)
	require.True(t, stored[1].FillMissing)
	require.Empty(t, stored[1].Pending)
	db.AssertExpectations(t)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, time.Second, time.Millisecond)
}

func TestScrapeQueueContinuesPastUnavailableJob(t *testing.T) {
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	op := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending, ScraperID: "first",
		Pending: []database.ScrapeJob{{ScraperID: "unavailable"}, {ScraperID: "last"}},
	}
	db.On("GetScrapingOperation").Return(op, true, nil).Once()
	var positions []string
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		// Not require: this runs on the queue worker, where FailNow would kill
		// the goroutine and hang the queue rather than fail the test.
		if stored, ok := args.Get(0).(database.ScrapingOperation); ok {
			positions = append(positions, stored.ScraperID)
		}
	}).Return(nil).Times(3)
	db.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Twice()
	db.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	db.On("ClearScrapingOperation").Return(nil).Once()
	db.On("WALCheckpoint").Return(nil).Times(3)
	db.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(0, nil)
	db.On("TrackBackgroundOperation").Return().Once()
	db.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	done := make(chan struct{})
	db.On("BackgroundOperationDone").Run(func(assertmock.Arguments) { close(done) }).Return().Once()
	env := makeScrapeEnv(t, map[string]platforms.Scraper{
		"first": emptyPlatformScraper("first", "First"), "last": emptyPlatformScraper("last", "Last"),
	}, db, nil)
	require.NoError(t, ResumeMediaScrape(&env, op))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("queue did not continue after unavailable scraper")
	}
	require.Equal(t, []string{"first", "unavailable", "last"}, positions)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, time.Second, time.Millisecond)
	db.AssertExpectations(t)
}

func TestMediaScrapeShutdownRetainsResumableWork(t *testing.T) {
	for _, mode := range []string{"manual", "queued"} {
		t.Run(mode, func(t *testing.T) {
			ClearScrapingStatus()
			statusInstance.clear()
			t.Cleanup(ClearScrapingStatus)
			db := testhelpers.NewMockMediaDBI()
			var stored database.ScrapingOperation
			// The scraper below runs on its own goroutine, so this callback can
			// too, and require there is Goexit rather than a failure.
			db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
				if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
					stored = operation
				}
			}).Return(nil).Once()
			var terminal string
			db.On("SetScrapingStatus", assertmock.Anything).Run(func(args assertmock.Arguments) {
				terminal = args.String(0)
			}).Return(nil)
			db.On("ClearScrapingOperation").Return(nil).Maybe()
			db.On("ClearScrapeRunMarkers", assertmock.Anything, "test-scraper", assertmock.Anything).Return(nil).Maybe()
			db.On("WALCheckpoint").Return(nil).Once()
			db.On("TrackBackgroundOperation").Return().Once()
			db.On("GetOptimizationStatus").Return("pending", nil).Maybe()
			finished := make(chan struct{})
			db.On("BackgroundOperationDone").Run(func(assertmock.Arguments) { close(finished) }).Return().Once()
			db.On("GetScrapedMediaCount", assertmock.Anything, "test-scraper").Return(0, nil)
			s := platforms.Scraper{ID: "test-scraper", Scrape: func(
				ctx context.Context, _ *config.Instance, _ platforms.Platform, _ afero.Fs, _ *database.Database,
				opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
			) error {
				if opts.Pauser != nil {
					opts.Pauser.Pause()
				}
				go func() {
					if opts.Pauser != nil {
						_ = opts.Pauser.Wait(ctx)
					} else {
						<-ctx.Done()
					}
					ch <- scraper.ScrapeUpdate{Done: true}
					close(ch)
				}()
				return nil
			}}
			env := makeScrapeEnv(t, map[string]platforms.Scraper{s.ID: s}, db,
				models.MediaScrapeParams{ScraperID: s.ID, Force: true})
			if mode == "queued" {
				op := database.ScrapingOperation{
					Version: 1, Status: mediadb.IndexingStatusPending,
					ScraperID: s.ID, Force: true, RunID: "resume-run",
					Pending: []database.ScrapeJob{{ScraperID: "must-not-start", RunID: "next-run"}},
				}
				db.On("GetScrapingOperation").Return(op, true, nil).Once()
				env.ScrapePauser = syncutil.NewPauser()
				require.NoError(t, ResumeMediaScrape(&env, op))
				require.Eventually(t, env.ScrapePauser.IsPaused, 2*time.Second, 10*time.Millisecond)
			} else {
				_, err := HandleMediaScrape(env)
				require.NoError(t, err)
			}
			env.State.StopService()
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("scraper did not drain after shutdown")
			}
			require.Equal(t, mediadb.IndexingStatusPending, terminal)
			if mode == "queued" {
				require.Equal(t, "resume-run", stored.RunID)
				require.Len(t, stored.Pending, 1)
				require.Equal(t, "next-run", stored.Pending[0].RunID)
			}
			db.AssertNotCalled(t, "ClearScrapingOperation")
			db.AssertNotCalled(t, "ClearScrapeRunMarkers", assertmock.Anything, s.ID, assertmock.Anything)
			db.AssertExpectations(t)
			require.Eventually(t, func() bool { return !IsScrapingRunning() }, time.Second, time.Millisecond)
		})
	}
}

func TestHandleMediaScrapeResume_ResumesPausedScrape(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	pl := mocks.NewMockPlatform()
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)
	drainNotifications(t, ns)

	scrapingStatusInstance.startIfNotRunning("test-scraper", false, false)
	defer scrapingStatusInstance.clear()
	pauser := syncutil.NewPauser()
	pauser.Pause()

	result, err := HandleMediaScrapeResume(requests.RequestEnv{
		Context:      context.Background(),
		State:        st,
		ScrapePauser: pauser,
	})
	require.NoError(t, err)
	resp, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Media scraping resumed", resp["message"])
	assert.False(t, pauser.IsPaused())

	notif := waitScrapeNotification(t, ns)
	assert.Equal(t, models.NotificationMediaScraping, notif.Method)
	var payload models.ScrapingStatusResponse
	require.NoError(t, json.Unmarshal(notif.Params, &payload))
	assert.True(t, payload.Scraping)
	assert.False(t, payload.Paused)
	assert.Equal(t, "running", payload.State)
}

func TestHandleMediaScrapeResume_NilPauser(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	result, err := HandleMediaScrapeResume(requests.RequestEnv{Context: context.Background()})
	require.NoError(t, err)
	resp, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Media scraping is not paused", resp["message"])
}

func TestHandleMediaScrapeResume_NotPaused(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()

	pauser := syncutil.NewPauser()
	result, err := HandleMediaScrapeResume(requests.RequestEnv{
		Context:      context.Background(),
		ScrapePauser: pauser,
	})
	require.NoError(t, err)
	resp, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Media scraping is not paused", resp["message"])
}

func TestScrapingStatus_ClearIfOwner_MatchingID_Clears(t *testing.T) {
	t.Parallel()
	s := &scrapingStatus{}
	s.startIfNotRunning("my-scraper", true, false)
	s.clearIfOwner("my-scraper")
	assert.False(t, s.isRunning())
	assert.False(t, s.force)
}

func TestScrapingStatus_ClearIfOwner_MismatchedID_Preserves(t *testing.T) {
	t.Parallel()
	s := &scrapingStatus{}
	s.startIfNotRunning("owner-a", true, false)
	s.clearIfOwner("owner-b")
	assert.True(t, s.isRunning(), "non-owner clearIfOwner must not clear state")
	assert.True(t, s.force, "non-owner clearIfOwner must preserve force state")
	s.clear()
}

func TestHandleMediaScrape_CachesProgressScrapedCountAndRefreshesDone(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	scrapeFinished := expectScrapeFinished(t, mockDB)
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "cached-progress").Return(5, nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "cached-progress").Return(9, nil).Once()

	progressScraper := platforms.Scraper{
		ID:   "cached-progress",
		Name: "Cached Progress",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			go func() {
				defer close(ch)
				ch <- scraper.ScrapeUpdate{SystemID: "SNES", Total: 30, Processed: 10, Matched: 8, Skipped: 2}
				ch <- scraper.ScrapeUpdate{SystemID: "SNES", Total: 30, Processed: 20, Matched: 16, Skipped: 4}
				ch <- scraper.ScrapeUpdate{
					SystemID: "SNES", Total: 30, Processed: 30, Matched: 24, Skipped: 6, Done: true,
				}
			}()
			return nil
		},
	}

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"cached-progress": progressScraper,
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"cached-progress"}`),
	}

	result, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	var progressCounts []int
	var doneCount int
	var gotDone bool
	timeout := time.After(2 * time.Second)
	for !gotDone {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var p models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &p))
			if p.Done {
				doneCount = p.TotalScraped
				gotDone = true
			} else if p.Processed > 0 {
				progressCounts = append(progressCounts, p.TotalScraped)
			}
		case <-timeout:
			t.Fatal("timed out waiting for media.scraping done notification")
		}
	}

	// The second progress update lands inside the notification throttle, so
	// only the first is published; it still reads the cached count rather
	// than querying again (the mock allows one progress query).
	assert.Equal(t, []int{5}, progressCounts)
	assert.Equal(t, 9, doneCount)
	scrapeFinished()
	mockDB.AssertExpectations(t)
}

func TestHandleMediaScrape_EmitsFatalStatus(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	mockDB.On("BackgroundOperationDone").Return()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "fatal-scraper").Return(0, nil)

	scrapeErr := errors.New("parse failed")
	fatalScraper := platforms.Scraper{
		ID:   "fatal-scraper",
		Name: "Fatal Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			go func() {
				defer close(ch)
				ch <- scraper.ScrapeUpdate{
					SystemID: "SNES", FatalErr: scrapeErr, Done: true, TotalSteps: 2, CurrentStep: 1,
				}
			}()
			return nil
		},
	}

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{"fatal-scraper": fatalScraper})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	_, err := HandleMediaScrape(requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"fatal-scraper"}`),
	})
	require.NoError(t, err)

	var gotFatal bool
	timeout := time.After(2 * time.Second)
	for !gotFatal {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var p models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &p))
			if p.Done {
				assert.Equal(t, "failed", p.State)
				assert.Equal(t, "parse failed", p.Error)
				gotFatal = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for fatal media.scraping notification")
		}
	}
	require.Eventually(t, func() bool {
		return !IsScrapingRunning()
	}, 2*time.Second, 10*time.Millisecond)
	mockDB.AssertExpectations(t)
}

// TestHandleMediaScrape_ReportsUnreadableSources covers issue #1502: a source
// file the scraper found but could not load must not end as a bare "completed".
// The run still completes, and the user gets one inbox warning naming the file.
func TestHandleMediaScrape_ReportsUnreadableSources(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	for _, tc := range []struct {
		name         string
		wantCategory string
		updates      []scraper.ScrapeUpdate
		wantBody     []string
		notBody      []string
		wantAdds     int
	}{
		{
			name: "source errors", wantCategory: inboxservice.CategoryScrapeSourceUnreadable,
			updates: []scraper.ScrapeUpdate{
				{SystemID: "C64", Err: &scraper.SourceError{
					Path: "/games/C64/gamelist.xml",
					Err: fmt.Errorf("read: %w",
						&esapi.GameListTooLargeError{Limit: esapi.MaxGameListXMLSizeConstrained}),
				}},
				{SystemID: "C64", Err: &scraper.SourceError{
					Path: "/games/C64/gamelist.xml", Err: esapi.ErrGameListTooLarge,
				}},
				{SystemID: "NES", Err: &scraper.SourceError{
					Path: "/games/NES/gamelist.xml", Err: errors.New("denied"),
				}},
				{SystemID: "NES", Err: errors.New("one write failed")},
			},
			wantAdds: 1,
			wantBody: []string{
				"/games/C64/gamelist.xml: file is larger than the 16 MB limit",
				"/games/NES/gamelist.xml: denied",
			},
		},
		{
			// An unreachable service fails each row's lookup. Those rows are the
			// user's games, so they must not be reported as unreadable metadata
			// files, and the message names the service and the cause.
			name: "lookup failures", wantCategory: inboxservice.CategoryScrapeLookupFailed,
			updates: []scraper.ScrapeUpdate{
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/dinorex.zip",
					Err:  fmt.Errorf("query: %w", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
				}},
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/sf2.zip",
					Err:  fmt.Errorf("query: %w", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
				}},
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/1942.zip", Err: errors.New("server busy"),
				}},
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/pacman.zip", Err: context.Canceled,
				}},
			},
			wantAdds: 1,
			wantBody: []string{
				"Source Scraper could not finish 3 items because a lookup or download failed:",
				"connection refused (2 items)",
				"server busy (1 item)",
				"/roms/arcade/dinorex.zip",
			},
			notBody: []string{"metadata files", "pacman.zip"},
		},
		{
			// A scraper can wrap its own sentinel and the request label around
			// the cause with two %w verbs. The same refused connection from two
			// different requests is still one reason.
			name: "lookup failures wrapped with a sentinel", wantCategory: inboxservice.CategoryScrapeLookupFailed,
			updates: []scraper.ScrapeUpdate{
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/dinorex.zip",
					Err: fmt.Errorf("%w (%s): %w", errScrapeTestUnreachable, "query",
						&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
				}},
				{SystemID: "Arcade", Err: &scraper.RowError{
					Path: "/roms/arcade/sf2.zip",
					Err: fmt.Errorf("%w (%s): %w", errScrapeTestUnreachable, "media",
						&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
				}},
			},
			wantAdds: 1,
			wantBody: []string{
				"Source Scraper could not finish 2 items because a lookup or download failed:",
				"connection refused (2 items)",
			},
			notBody: []string{"query", "media"},
		},
		{
			name:    "ordinary errors only",
			updates: []scraper.ScrapeUpdate{{SystemID: "NES", Err: errors.New("one write failed")}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ClearScrapingStatus()
			statusInstance.clear()

			// The worker reports after the terminal notification, so the inbox is
			// only settled once it has released its background operation.
			workerDone := make(chan struct{})
			mockDB := testhelpers.NewMockMediaDBI()
			mockDB.On("TrackBackgroundOperation").Return()
			mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
			mockDB.On("BackgroundOperationDone").Run(func(assertmock.Arguments) { close(workerDone) }).Return()
			mockDB.On("WALCheckpoint").Return(nil).Once()
			mockDB.On("GetScrapedMediaCount", assertmock.Anything, "source-scraper").Return(0, nil)

			sourceScraper := platforms.Scraper{
				ID:   "source-scraper",
				Name: "Source Scraper",
				Scrape: func(
					_ context.Context, _ *config.Instance, _ platforms.Platform,
					_ afero.Fs, _ *database.Database, _ scraper.ScrapeOptions,
					_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
				) error {
					go func() {
						defer close(ch)
						for _, update := range tc.updates {
							ch <- update
						}
						ch <- scraper.ScrapeUpdate{Done: true}
					}()
					return nil
				},
			}

			pl := mocks.NewMockPlatform()
			pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{"source-scraper": sourceScraper})
			pl.SetupBasicMock()
			st, ns := state.NewState(pl, "test")
			t.Cleanup(st.StopService)

			userDB := testhelpers.NewMockUserDBI()
			var added []*database.InboxMessage
			userDB.On("AddInboxMessage", assertmock.Anything).
				Run(func(args assertmock.Arguments) {
					msg, ok := args.Get(0).(*database.InboxMessage)
					require.True(t, ok)
					added = append(added, msg)
				}).
				Return(&database.InboxMessage{DBID: 1}, nil)
			st.SetInbox(inboxservice.NewService(userDB, make(chan models.Notification, 8)))

			_, err := HandleMediaScrape(requests.RequestEnv{
				Context:  context.Background(),
				Platform: pl,
				State:    st,
				Database: &database.Database{MediaDB: mockDB},
				Params:   json.RawMessage(`{"scraperId":"source-scraper"}`),
			})
			require.NoError(t, err)

			var gotDone bool
			timeout := time.After(2 * time.Second)
			for !gotDone {
				select {
				case n := <-ns:
					if n.Method != models.NotificationMediaScraping {
						continue
					}
					var p models.ScrapingStatusResponse
					require.NoError(t, json.Unmarshal(n.Params, &p))
					if p.Done {
						assert.Equal(t, "completed", p.State)
						assert.Empty(t, p.Error)
						gotDone = true
					}
				case <-timeout:
					t.Fatal("timed out waiting for terminal media.scraping notification")
				}
			}
			select {
			case <-workerDone:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for the scrape worker to finish")
			}

			require.Len(t, added, tc.wantAdds)
			if tc.wantAdds > 0 {
				assert.Equal(t, tc.wantCategory, added[0].Category)
				assert.Equal(t, inboxservice.SeverityWarning, added[0].Severity)
				for _, want := range tc.wantBody {
					assert.Contains(t, added[0].Body, want)
				}
				for _, unwanted := range tc.notBody {
					assert.NotContains(t, added[0].Body, unwanted)
				}
				assert.NotContains(t, added[0].Body, "one write failed")
				if tc.wantCategory == inboxservice.CategoryScrapeSourceUnreadable {
					assert.Equal(t, 1, strings.Count(added[0].Body, "/games/C64/gamelist.xml"))
				}
			}
		})
	}
}

func TestScrapeSourceErrors_CapsListedFiles(t *testing.T) {
	t.Parallel()

	var sourceErrs scrapeSourceErrors
	for i := range maxReportedScrapeSourceErrors + 3 {
		sourceErrs.add(&scraper.SourceError{
			Path: fmt.Sprintf("/games/S%d/gamelist.xml", i),
			Err:  &xml.SyntaxError{Line: 7, Msg: "unexpected EOF"},
		})
	}
	require.Len(t, sourceErrs.lines, maxReportedScrapeSourceErrors)
	assert.Equal(t, 3, sourceErrs.extra)
	assert.Equal(t, "/games/S0/gamelist.xml: invalid XML on line 7 (unexpected EOF)", sourceErrs.lines[0])
	assert.Equal(t,
		fmt.Sprintf("file has more than %d entries", esapi.MaxGameListEntries),
		scrapeSourceErrorReason(esapi.ErrGameListTooManyItems))
}

// TestScrapeSourceErrorReason_RealLoaderErrors feeds the reason formatter the
// error chains the loader actually produces, rather than the hand-built ones
// the rest of these tests use. Every wrapper on the way out names the file, so
// a reason taken verbatim repeats the path the inbox line already starts with
// and hands the user the parser's internal wording.
func TestScrapeSourceErrorReason_RealLoaderErrors(t *testing.T) {
	t.Parallel()

	oversize := strings.Repeat(" ", 200)
	var tooMany strings.Builder
	_, _ = tooMany.WriteString("<gameList>")
	for range esapi.MaxGameListEntries + 1 {
		_, _ = tooMany.WriteString("<game><path>./x</path></game>")
	}
	_, _ = tooMany.WriteString("</gameList>")

	for _, tc := range []struct {
		name  string
		body  string
		want  string
		limit int64
	}{
		{
			name: "empty file", body: "",
			want: "file is not an EmulationStation game list",
		},
		{
			name: "not xml at all", body: "<html><body>404</body></html>",
			want: "file is not an EmulationStation game list",
		},
		{
			name: "wrong document", body: `<systemList><system/></systemList>`,
			want: "file is not an EmulationStation game list",
		},
		{
			name: "truncated", body: `<gameList><game><path>./A</path>`,
			want: "invalid XML on line 1 (unexpected EOF)",
		},
		{
			name: "bare ampersand", body: `<gameList><game><desc>Tom & Jerry</desc></game></gameList>`,
			want: "invalid XML on line 1 (invalid character entity & (no semicolon))",
		},
		{
			name: "too large", body: oversize, limit: 100,
			want: "file is larger than the 100 byte limit",
		},
		{
			name: "too many entries", body: tooMany.String(),
			want: fmt.Sprintf("file has more than %d entries", esapi.MaxGameListEntries),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			path := filepath.Join("games", "C64", "gamelist.xml")
			require.NoError(t, afero.WriteFile(fs, path, []byte(tc.body), 0o600))
			limit := tc.limit
			if limit == 0 {
				limit = esapi.MaxGameListXMLSizeConstrained
			}

			_, loadErr := esapi.ReadGameListXMLLimitFS(fs, path, limit)
			require.Error(t, loadErr)

			var collected scrapeSourceErrors
			collected.add(&scraper.SourceError{Path: path, Err: loadErr})
			require.Len(t, collected.lines, 1)
			assert.Equal(t, path+": "+tc.want, collected.lines[0])
			assert.Equal(t, 1, strings.Count(collected.lines[0], path),
				"the line already starts with the file, so the reason must not repeat it")
		})
	}
}

// TestScrapeSourceErrorReason_UnwrapsIOErrors covers a file that exists but
// cannot be opened: the reason must be what the OS said, not the loader's
// path-carrying wrapper around it.
func TestScrapeSourceErrorReason_UnwrapsIOErrors(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	path := filepath.Join("games", "NES", "gamelist.xml")
	_, loadErr := esapi.ReadGameListXMLLimitFS(fs, path, esapi.MaxGameListXMLSizeConstrained)
	require.Error(t, loadErr)

	reason := scrapeSourceErrorReason(loadErr)
	assert.NotContains(t, reason, path)
	assert.NotContains(t, reason, "gamelist XML file")
	assert.Contains(t, reason, "does not exist")
}

func TestHandleMediaScrape_EmitsProgressUpdates(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()

	mockDB := testhelpers.NewMockMediaDBI()
	var persistedRunID string
	mockDB.On("SetScrapingOperation", assertmock.MatchedBy(func(operation database.ScrapingOperation) bool {
		persistedRunID = operation.RunID
		return operation.ScraperID == "progress-scraper" && operation.Force && operation.RunID != ""
	})).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	runIDMatcher := assertmock.MatchedBy(func(runID string) bool {
		return runID != "" && runID == persistedRunID
	})
	mockDB.On("ClearScrapeRunMarkers", assertmock.Anything, "progress-scraper", runIDMatcher).
		Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	mockDB.On("BackgroundOperationDone").Return()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "progress-scraper").Return(3, nil)

	var gotForceOption bool
	var gotRunID string
	progressScraper := platforms.Scraper{
		ID:   "progress-scraper",
		Name: "Progress Scraper",
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			gotForceOption = opts.Force
			gotRunID = opts.RunID
			go func() {
				defer close(ch)
				ch <- scraper.ScrapeUpdate{
					SystemID: "SNES", Total: 10, Processed: 5, Matched: 4, Skipped: 1,
					TotalSteps: 2, CurrentStep: 1,
				}
				ch <- scraper.ScrapeUpdate{
					SystemID: "SNES", Total: 10, Processed: 10, Matched: 8, Skipped: 2,
					TotalSteps: 2, CurrentStep: 1, Done: true,
				}
			}()
			return nil
		},
	}

	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", assertmock.Anything).Return(map[string]platforms.Scraper{
		"progress-scraper": progressScraper,
	})
	pl.SetupBasicMock()
	st, ns := state.NewState(pl, "test")
	t.Cleanup(st.StopService)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
		State:    st,
		Database: &database.Database{MediaDB: mockDB},
		Params:   json.RawMessage(`{"scraperId":"progress-scraper","force":true}`),
	}

	result, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	var gotDone bool
	var maxProcessed int
	var sawCurrentSystem bool
	var sawForce bool
	timeout := time.After(2 * time.Second)
	for !gotDone {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var p models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &p))
			if p.Force {
				sawForce = true
			}
			if p.Processed > maxProcessed {
				maxProcessed = p.Processed
			}
			if p.CurrentSystem != nil && !p.Done {
				sawCurrentSystem = true
				assert.Equal(t, "SNES", p.CurrentSystem.SystemID)
				assert.Equal(t, p.Processed, p.CurrentSystem.Processed)
				assert.Equal(t, p.Total, p.CurrentSystem.Total)
				require.NotNil(t, p.TotalSteps)
				require.NotNil(t, p.CurrentStep)
				assert.Equal(t, 2, *p.TotalSteps)
				assert.Equal(t, 1, *p.CurrentStep)
				assert.Equal(t, "running", p.State)
			}
			if p.Done {
				gotDone = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for media.scraping done notification")
		}
	}

	assert.True(t, gotForceOption, "force option should be passed to scraper")
	assert.Equal(t, persistedRunID, gotRunID, "generated run ID should be passed to scraper")
	assert.NotEmpty(t, gotRunID, "force scrape should get a resumable run ID")
	assert.True(t, sawForce, "scrape status should expose active force scrape")
	assert.Equal(t, 10, maxProcessed, "progress updates should reflect actual processed count")
	assert.True(t, sawCurrentSystem, "progress updates should expose currentSystem and step fields")
	require.Eventually(t, func() bool {
		return !IsScrapingRunning()
	}, 2*time.Second, 10*time.Millisecond)
	mockDB.AssertExpectations(t)
}

// TestCheckpointScrapingWAL_CorruptionReported verifies that a checkpoint failure flagged
// as corruption is reported back so the caller can wake the recovery watcher.
func TestCheckpointScrapingWAL_CorruptionReported(t *testing.T) {
	t.Parallel()
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("WALCheckpoint").Return(errors.New("database disk image is malformed"))
	mockDB.On("NoteCorruption", assertmock.Anything).Return(true)

	assert.True(t, checkpointScrapingWAL(mockDB, "scraper-1"))
	mockDB.AssertExpectations(t)
}

// TestCheckpointScrapingWAL_NonCorruptionError verifies that a non-corruption checkpoint
// failure is not reported as corruption.
func TestCheckpointScrapingWAL_NonCorruptionError(t *testing.T) {
	t.Parallel()
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("WALCheckpoint").Return(errors.New("disk full"))
	mockDB.On("NoteCorruption", assertmock.Anything).Return(false)

	assert.False(t, checkpointScrapingWAL(mockDB, "scraper-1"))
	mockDB.AssertExpectations(t)
}

// TestCheckpointScrapingWAL_Success verifies the healthy path reports no corruption and
// does not consult corruption detection.
func TestCheckpointScrapingWAL_Success(t *testing.T) {
	t.Parallel()
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("WALCheckpoint").Return(nil)

	assert.False(t, checkpointScrapingWAL(mockDB, "scraper-1"))
	mockDB.AssertNotCalled(t, "NoteCorruption", assertmock.Anything)
}

// A scoped request is the whole point of media.scrape scopes, and the queue
// flattens the running operation into a job when an index finishes. Dropping
// the scope there turns a single-file request into a scrape of its whole
// system, silently and only on installs that index while one is running.
func TestScrapeQueueKeepsScopeAcrossTheQueue(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	// Scope validation requires a path that is absolute on this OS; a Unix
	// path is relative on Windows.
	scopePath, err := database.CanonicalScrapePath(browseTestAbsPath("roms", "SNES", "game.sfc"), false)
	require.NoError(t, err)
	scope := &database.ScrapeScope{SystemID: "SNES", Path: scopePath, MediaID: 7}
	running := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "manual", RunID: "retained", Systems: []string{"SNES"}, Scope: scope,
	}
	db.On("GetScrapingOperation").Return(running, true, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
			stored = operation
		}
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()

	// A post-index fill-missing job for the same scraper and system must not be
	// deduplicated against the scoped one: they are different requests.
	wide := database.ScrapeJob{ScraperID: "manual", FillMissing: true, Systems: []string{"SNES"}}
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{wide}, nil))
	require.Equal(t, scope, stored.Scope, "the running scope must survive being folded into the queue")
	require.Len(t, stored.Pending, 1, "a whole-system job is not a duplicate of a scoped one")
	require.Nil(t, stored.Pending[0].Scope)
	db.AssertExpectations(t)
}

// advance promotes the head of the queue to the current operation.
func TestScrapeQueueAdvancePromotesJobScope(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	scope := &database.ScrapeScope{SystemID: "NES", Path: "/roms/NES", Subtree: true}
	current := database.ScrapingOperation{
		Version: 1, ScraperID: "first", Pending: []database.ScrapeJob{
			{ScraperID: "second", Systems: []string{"NES"}, Scope: scope},
		},
	}
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
			stored = operation
		}
	}).Return(nil).Once()

	next, err := scrapingStatusInstance.advance(t.Context(), db, &current)
	require.NoError(t, err)
	require.Equal(t, scope, next.Scope, "a queued scope must survive promotion")
	require.Equal(t, scope, stored.Scope, "and must be persisted with it")
	db.AssertExpectations(t)
}

// A scraper stopped by a cancel reports the context's own error as it ends.
// That is the cancel arriving, not the run failing.
func TestScrapingStatusFromUpdate_CancelIsNotAFailure(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	update := scraper.ScrapeUpdate{Done: true, FatalErr: context.Canceled, Processed: 3, Total: 9}

	status := scrapingStatusFromUpdate(cancelled, "media-folder", false, &update, false, false)
	assert.Equal(t, scrapeStateCancelled, status.State)
	assert.Empty(t, status.Error)

	// The same run ending on an error of its own is still a failure.
	failed := scraper.ScrapeUpdate{Done: true, FatalErr: errors.New("disk gone")}
	status = scrapingStatusFromUpdate(context.Background(), "media-folder", false, &failed, false, false)
	assert.Equal(t, scrapeStateFailed, status.State)
	assert.Equal(t, "disk gone", status.Error)
	assert.Empty(t, status.ErrorCategory)

	// A source that is down is told apart from one that broke.
	down := scraper.ScrapeUpdate{Done: true, FatalErr: fmt.Errorf("x: %w", scraper.ErrUnavailable)}
	status = scrapingStatusFromUpdate(context.Background(), "media-folder", false, &down, false, false)
	assert.Equal(t, scrapeStateFailed, status.State)
	assert.Equal(t, models.ErrorCategoryUnavailable, status.ErrorCategory)

	// A cancelled run is stored as cancelled whatever error it ended on, and
	// is reported the same way.
	both := scraper.ScrapeUpdate{Done: true, FatalErr: errors.New("disk gone")}
	status = scrapingStatusFromUpdate(cancelled, "media-folder", false, &both, false, false)
	assert.Equal(t, scrapeStateCancelled, status.State)
	assert.Empty(t, status.Error)
}

// skipImagesScraper reports the options it was started with and the status a
// client polling media.scrape.status would see while it runs.
func skipImagesScraper(
	id string, supported bool, got chan<- scraper.ScrapeOptions, status chan<- bool,
) platforms.Scraper {
	return platforms.Scraper{
		ID: id, Name: id, SupportsSkipImages: supported,
		Scrape: func(
			_ context.Context, _ *config.Instance, _ platforms.Platform,
			_ afero.Fs, _ *database.Database, opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			if status != nil {
				status <- scrapingStatusInstance.getLatest().SkipImages
			}
			got <- opts
			go func() {
				ch <- scraper.ScrapeUpdate{Done: true}
				close(ch)
			}()
			return nil
		},
	}
}

func TestHandleMediaScrape_RejectsSkipImagesForUnsupportedScraper(t *testing.T) {
	// Not parallel — calls ClearScrapingStatus which resets shared global state.
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"art-only": skipImagesScraper("art-only", false, nil, nil)},
		mockDB,
		models.MediaScrapeParams{ScraperID: "art-only", SkipImages: true},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryUnsupported, clientErr.Category)
	assert.Contains(t, err.Error(), `scraper "art-only" does not support skipImages`)
	assert.False(t, IsScrapingRunning())
	mockDB.AssertNotCalled(t, "SetScrapingOperation", assertmock.Anything)
}

func TestHandleMediaScrape_PassesSkipImagesToScraper(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", assertmock.MatchedBy(func(operation database.ScrapingOperation) bool {
		return operation.SkipImages
	})).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusRunning).Return(nil).Once()
	mockDB.On("SetScrapingStatus", mediadb.IndexingStatusCompleted).Return(nil).Once()
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	mockDB.On("BackgroundOperationDone").Return().Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "mixed").Return(0, nil)
	mockDB.On("ClearScrapingOperation").Return(nil).Once()

	gotOptions := make(chan scraper.ScrapeOptions, 1)
	gotStatus := make(chan bool, 1)
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"mixed": skipImagesScraper("mixed", true, gotOptions, gotStatus)},
		mockDB,
		models.MediaScrapeParams{ScraperID: "mixed", SkipImages: true},
	)

	_, err := HandleMediaScrape(env)
	require.NoError(t, err)
	assert.True(t, receiveScrapeOptions(t, gotOptions).SkipImages)
	assert.True(t, <-gotStatus, "the running status reports a metadata-only run")
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, 2*time.Second, 10*time.Millisecond)
	assert.False(t, scrapingStatusInstance.getLatest().SkipImages, "the flag ends with the run")
	mockDB.AssertExpectations(t)
}

// collectScrapingStatuses reads media.scraping notifications until want of
// them are done.
func collectScrapingStatuses(
	t *testing.T, ns <-chan models.Notification, want int,
) []models.ScrapingStatusResponse {
	t.Helper()
	var statuses []models.ScrapingStatusResponse
	timeout := time.After(2 * time.Second)
	for done := 0; done < want; {
		select {
		case n := <-ns:
			if n.Method != models.NotificationMediaScraping {
				continue
			}
			var status models.ScrapingStatusResponse
			require.NoError(t, json.Unmarshal(n.Params, &status))
			statuses = append(statuses, status)
			if status.Done {
				done++
			}
		case <-timeout:
			t.Fatalf("got %d of %d finished scrape notifications", len(statuses), want)
		}
	}
	return statuses
}

// The preparing notification went out before the job record was written, and
// reported a metadata-only run as a full one.
func TestHandleMediaScrape_SkipImagesOnEveryNotification(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("SetScrapingOperation", assertmock.Anything).Return(nil).Once()
	mockDB.On("SetScrapingStatus", assertmock.Anything).Return(nil)
	mockDB.On("TrackBackgroundOperation").Return().Once()
	mockDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	mockDB.On("BackgroundOperationDone").Return().Once()
	mockDB.On("WALCheckpoint").Return(nil).Once()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, "mixed").Return(0, nil)
	mockDB.On("ClearScrapingOperation").Return(nil).Once()

	mixed := skipImagesScraper("mixed", true, make(chan scraper.ScrapeOptions, 1), nil)
	env, ns := makeScrapeEnvWithNotifications(t,
		map[string]platforms.Scraper{"mixed": mixed},
		mockDB,
		models.MediaScrapeParams{ScraperID: "mixed", SkipImages: true},
	)

	_, err := HandleMediaScrape(env)
	require.NoError(t, err)
	statuses := collectScrapingStatuses(t, ns, 1)
	require.NotNil(t, statuses[0].CurrentStepDisplay)
	assert.Equal(t, preparingMediaScrapeDisplay, *statuses[0].CurrentStepDisplay)
	for i := range statuses {
		assert.True(t, statuses[i].SkipImages, "notification %d: %+v", i, statuses[i])
	}
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, 2*time.Second, 10*time.Millisecond)
}

func TestScrapingStatusReportsSkipImagesFromAdmission(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	require.True(t, scrapingStatusInstance.startIfNotRunning("mixed", false, true))
	assert.True(t, scrapingStatusInstance.getLatest().SkipImages,
		"a status poll while the run prepares reports it as metadata-only")
}

// Two queued jobs for the same scraper: the first job's finished status was
// published after the second was promoted, and took the second job's flag.
func TestScrapeQueueReportsEachJobsSkipImages(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	t.Cleanup(ClearScrapingStatus)

	db := testhelpers.NewMockMediaDBI()
	op := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending, ScraperID: "mixed",
		Pending: []database.ScrapeJob{{ScraperID: "mixed", SkipImages: true}},
	}
	db.On("GetScrapingOperation").Return(op, true, nil).Once()
	db.On("SetScrapingOperation", assertmock.Anything).Return(nil).Twice()
	db.On("SetScrapingStatus", assertmock.Anything).Return(nil)
	db.On("ClearScrapingOperation").Return(nil).Once()
	db.On("WALCheckpoint").Return(nil).Twice()
	db.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(0, nil)
	db.On("TrackBackgroundOperation").Return().Once()
	db.On("GetOptimizationStatus").Return("pending", nil).Maybe()
	db.On("BackgroundOperationDone").Return().Once()
	gotOptions := make(chan scraper.ScrapeOptions, 2)
	env, ns := makeScrapeEnvWithNotifications(t,
		map[string]platforms.Scraper{"mixed": skipImagesScraper("mixed", true, gotOptions, nil)}, db, nil)

	require.NoError(t, ResumeMediaScrape(&env, op))
	statuses := collectScrapingStatuses(t, ns, 2)
	var finished []bool
	for i := range statuses {
		if statuses[i].Done {
			finished = append(finished, statuses[i].SkipImages)
		}
	}
	assert.Equal(t, []bool{false, true}, finished)
	assert.False(t, receiveScrapeOptions(t, gotOptions).SkipImages)
	assert.True(t, receiveScrapeOptions(t, gotOptions).SkipImages)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, 2*time.Second, 10*time.Millisecond)
}

// A queued job keeps its scope and metadata-only flag when its turn comes.
// The scope was dropped here before, so a queued single-file request ran over
// the whole system.
func TestStartQueuedScraperKeepsScopeAndSkipImages(t *testing.T) {
	t.Parallel()
	scope := &database.ScrapeScope{SystemID: "NES", Path: "/roms/NES", Subtree: true}
	gotOptions := make(chan scraper.ScrapeOptions, 1)
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"mixed": skipImagesScraper("mixed", true, gotOptions, nil)},
		testhelpers.NewMockMediaDBI(), nil,
	)
	operation := database.ScrapingOperation{
		ScraperID: "mixed", Systems: []string{"NES"}, Scope: scope, SkipImages: true,
	}

	ch := startQueuedScraper(t.Context(), &env, &operation)
	opts := receiveScrapeOptions(t, gotOptions)
	assert.Equal(t, scope, opts.Scope)
	assert.True(t, opts.SkipImages)
	for update := range ch {
		require.NoError(t, update.FatalErr)
	}
}

func TestStartQueuedScraperRejectsUnsupportedSkipImages(t *testing.T) {
	t.Parallel()
	gotOptions := make(chan scraper.ScrapeOptions, 1)
	env := makeScrapeEnv(t,
		map[string]platforms.Scraper{"art-only": skipImagesScraper("art-only", false, gotOptions, nil)},
		testhelpers.NewMockMediaDBI(), nil,
	)
	operation := database.ScrapingOperation{ScraperID: "art-only", SkipImages: true}

	ch := startQueuedScraper(t.Context(), &env, &operation)
	update := <-ch
	require.Error(t, update.FatalErr)
	assert.Contains(t, update.FatalErr.Error(), "does not support skipImages")
	assert.Empty(t, gotOptions, "the scraper must not start")
}

func TestScrapeQueueAdvanceCarriesSkipImages(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	current := database.ScrapingOperation{
		Version: 1, ScraperID: "first", Pending: []database.ScrapeJob{
			{ScraperID: "second", Systems: []string{"NES"}, SkipImages: true},
		},
	}
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
			stored = operation
		}
	}).Return(nil).Once()

	next, err := scrapingStatusInstance.advance(t.Context(), db, &current)
	require.NoError(t, err)
	assert.True(t, next.SkipImages)
	assert.True(t, stored.SkipImages, "the flag is persisted so a resume keeps it")
	db.AssertExpectations(t)
}

func TestScrapeQueueKeepsSkipImagesJobsApart(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	db.On("GetScrapingOperation").Return(database.ScrapingOperation{}, false, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
			stored = operation
		}
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()

	full := database.ScrapeJob{ScraperID: "mixed", Systems: []string{"NES"}}
	metadataOnly := full
	metadataOnly.SkipImages = true
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{full, metadataOnly, metadataOnly}, nil))
	jobs := append([]database.ScrapeJob{{
		ScraperID: stored.ScraperID, Systems: stored.Systems, SkipImages: stored.SkipImages,
	}}, stored.Pending...)
	require.Len(t, jobs, 2, "a metadata-only job is not a duplicate of a full one")
	assert.NotEqual(t, jobs[0].SkipImages, jobs[1].SkipImages)
	db.AssertExpectations(t)
}

// A metadata-only run in flight when an index finishes is folded back into
// the queue and must stay metadata-only.
func TestScrapeQueueKeepsRunningSkipImages(t *testing.T) {
	ClearScrapingStatus()
	t.Cleanup(ClearScrapingStatus)
	db := testhelpers.NewMockMediaDBI()
	running := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending,
		ScraperID: "mixed", RunID: "retained", Systems: []string{"NES"}, SkipImages: true,
	}
	db.On("GetScrapingOperation").Return(running, true, nil).Once()
	var stored database.ScrapingOperation
	db.On("SetScrapingOperation", assertmock.Anything).Run(func(args assertmock.Arguments) {
		if operation, ok := args.Get(0).(database.ScrapingOperation); ok {
			stored = operation
		}
	}).Return(nil).Once()
	db.On("SetScrapingStatus", mediadb.IndexingStatusPending).Return(nil).Once()

	wide := database.ScrapeJob{ScraperID: "other", FillMissing: true, Systems: []string{"NES"}}
	require.NoError(t, enqueueScrapeJobs(db, []database.ScrapeJob{wide}, nil))
	require.Equal(t, "retained", stored.RunID)
	assert.True(t, stored.SkipImages, "the running job stays metadata-only")
	require.Len(t, stored.Pending, 1)
	assert.False(t, stored.Pending[0].SkipImages)
	db.AssertExpectations(t)
}

func TestReapplyMediaUserFieldsAfterScrape_FailureQueuesReconcile(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	userDB := testhelpers.NewMockUserDBI()
	userDB.On("ListMediaUserFields").Unset()
	userDB.On("ListMediaUserFields").Return(nil, errors.New("disk I/O error"))
	reconciler := &recordingMediaUserDataReconciler{}
	db := &database.Database{MediaDB: mediaDB, UserDB: userDB, MediaUserData: reconciler}
	st, _ := state.NewState(mocks.NewMockPlatform(), "test")
	t.Cleanup(st.StopService)

	reapplyMediaUserFieldsAfterScrape(&requests.RequestEnv{State: st}, db)
	assert.Equal(t, int32(1), reconciler.queued.Load(), "the restore is retried later")

	userDB.On("ListMediaUserFields").Unset()
	userDB.On("ListMediaUserFields").Return([]database.MediaUserField{}, nil)
	reapplyMediaUserFieldsAfterScrape(&requests.RequestEnv{State: st}, db)
	assert.Equal(t, int32(1), reconciler.queued.Load(), "a restore that worked queues nothing")
}

// A scraper whose server is not set or cannot be reached is the user's setup
// and stays out of error reporting; other start failures are still errors.
func TestScrapeStartFailureLevel(t *testing.T) {
	t.Parallel()
	assert.Equal(t, zerolog.WarnLevel, scrapeStartFailureLevel(
		fmt.Errorf("romm: %w: %w", platforms.ErrScannerSourceUnreachable, errors.New("not configured"))))
	assert.Equal(t, zerolog.ErrorLevel, scrapeStartFailureLevel(errors.New("romm: media database is required")))
}

// RC 2.25.0: after an earlier scrape finished, indexing queued more scrape
// jobs, but media.scrape.status kept reporting the finished run with
// scraping:false. A client waiting for scraping:false then had its own
// media.scrape refused because jobs were pending.
func TestHandleMediaScrapeStatus_ReportsQueuedJobsAfterEarlierRun(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	scrapingStatusInstance.setLatest(&models.ScrapingStatusResponse{
		ScraperID: "earlier-scraper", State: scrapeStateCompleted, Done: true,
	})
	t.Cleanup(ClearScrapingStatus)

	operation := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending, ScraperID: "queued-scraper",
	}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapingStatus").Return(mediadb.IndexingStatusPending, nil).Maybe()
	mockDB.On("GetScrapingOperation").Return(operation, true, nil).Maybe()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(3, nil).Maybe()
	env := makeScrapeEnv(t, map[string]platforms.Scraper{}, mockDB, nil)

	result, err := HandleMediaScrapeStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, "queued-scraper", status.ScraperID)
	assert.Equal(t, scrapeStateRunning, status.State)
	assert.True(t, status.Scraping)
	assert.False(t, status.Done)
}

// The versioned operation status is authoritative: a job whose operation write
// recorded the failure must not be reported as running just because the legacy
// status write after it did not land.
func TestHandleMediaScrapeStatus_FailedOperationNotReportedRunning(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	scrapingStatusInstance.setLatest(&models.ScrapingStatusResponse{
		ScraperID: "failed-scraper", State: scrapeStateFailed, Done: true,
	})
	t.Cleanup(ClearScrapingStatus)

	operation := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusFailed, ScraperID: "failed-scraper",
	}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapingStatus").Return(mediadb.IndexingStatusRunning, nil).Maybe()
	mockDB.On("GetScrapingOperation").Return(operation, true, nil).Maybe()
	mockDB.On("GetScrapedMediaCount", assertmock.Anything, assertmock.Anything).Return(3, nil).Maybe()
	env := makeScrapeEnv(t, map[string]platforms.Scraper{}, mockDB, nil)

	result, err := HandleMediaScrapeStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.ScrapingStatusResponse)
	require.True(t, ok)
	assert.Equal(t, scrapeStateFailed, status.State)
	assert.False(t, status.Scraping)
	assert.True(t, status.Done)
}

// RC 2.25.0: a media.scrape refused because indexing had queued jobs still
// announced itself as running and then failed, so status showed a failed run
// for a scraper that never started.
func TestHandleMediaScrape_RefusedForQueuedJobsLeavesStatusAlone(t *testing.T) {
	// Not parallel — manipulates shared scrapingStatusInstance.
	ClearScrapingStatus()
	statusInstance.clear()
	previous := models.ScrapingStatusResponse{
		ScraperID: "earlier-scraper", State: scrapeStateCompleted, Done: true,
	}
	scrapingStatusInstance.setLatest(&previous)
	t.Cleanup(ClearScrapingStatus)

	queued := database.ScrapingOperation{
		Version: 1, Status: mediadb.IndexingStatusPending, ScraperID: "queued-scraper",
	}
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetScrapingOperation").Return(queued, true, nil)
	env, ns := makeScrapeEnvWithNotifications(t,
		map[string]platforms.Scraper{"test-scraper": emptyPlatformScraper("test-scraper", "Test Scraper")},
		mockDB,
		models.MediaScrapeParams{ScraperID: "test-scraper"},
	)

	_, err := HandleMediaScrape(env)
	require.Error(t, err)
	assert.Equal(t, models.ErrorCategoryBusy, models.ErrorCategoryOf(err))
	assert.Contains(t, err.Error(), "scraping jobs are pending")
	assert.False(t, IsScrapingRunning())
	assert.Equal(t, database.MediaWriteOperationNone, mockDB.ActiveMediaWriteOperation())
	assert.Equal(t, previous.State, scrapingStatusInstance.getLatest().State)
	assert.Equal(t, previous.ScraperID, scrapingStatusInstance.getLatest().ScraperID)
	for len(ns) > 0 {
		n := <-ns
		assert.NotEqual(t, models.NotificationMediaScraping, n.Method,
			"a refused scrape must not publish a scraping status")
	}
	mockDB.AssertNotCalled(t, "SetScrapingOperation", assertmock.Anything)
}

func TestScrapingStatusSetPausedLeavesAFinishedRunFinished(t *testing.T) {
	t.Parallel()
	status := &scrapingStatus{}
	_, ok := status.setPaused(true, false)
	require.False(t, ok, "nothing is running")

	require.True(t, status.startIfNotRunning("libretro-thumbnails", true, false))
	paused, ok := status.setPaused(true, false)
	require.True(t, ok)
	require.True(t, paused.Paused)
	require.True(t, paused.Force)
	require.Equal(t, scrapeStatePaused, paused.State)

	failed := models.ScrapingStatusResponse{
		State: scrapeStateFailed, Done: true, ErrorCategory: models.ErrorCategoryUnavailable,
	}
	status.setLatest(&failed)
	_, ok = status.setPaused(false, false)
	require.False(t, ok, "the run has ended, though its goroutine still owns it")
	require.False(t, status.getLatest().Scraping)
	require.Equal(t, scrapeStateFailed, status.getLatest().State)
}

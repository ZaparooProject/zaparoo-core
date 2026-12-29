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
	"errors"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const queueWait = 10 * time.Second

// newQueueEnv is a request environment over real databases, for a platform
// whose one scraper is run.
func newQueueEnv(
	t *testing.T, run func(ctx context.Context, ch chan<- scraper.ScrapeUpdate) error,
) requests.RequestEnv {
	t.Helper()
	ClearIndexingStatus()
	ClearScrapingStatus()
	ClearQueuedMediaWork()
	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", mock.Anything).Return(map[string]platforms.Scraper{"covers": {
		ID: "covers", SupportsFillMissing: true, Scrape: func(
			ctx context.Context, _ *config.Instance, _ platforms.Platform, _ afero.Fs, _ *database.Database,
			_ scraper.ScrapeOptions, _ platforms.ScraperCustomOptions, ch chan<- scraper.ScrapeUpdate,
		) error {
			return run(ctx, ch)
		},
	}})
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	pl.On("RootDirs", mock.Anything).Return([]string{t.TempDir()}).Maybe()
	pl.SetupBasicMock()
	db, cleanup := helpers.NewTestDatabase(t)
	st, ns := state.NewState(pl, "test")
	drainNotifications(t, ns)
	t.Cleanup(func() {
		st.StopService()
		require.Eventually(t, func() bool { return !IsScrapingRunning() && !IsIndexing() },
			queueWait, time.Millisecond)
		cleanup()
		ClearIndexingStatus()
		ClearScrapingStatus()
		ClearQueuedMediaWork()
	})
	return requests.RequestEnv{
		Context: t.Context(), Platform: pl, Config: &config.Instance{}, State: st, Database: db,
		IndexPauser: syncutil.NewPauser(), ScrapePauser: syncutil.NewPauser(), ClientID: "127.0.0.1:1",
	}
}

func untilStopped(ctx context.Context, ch chan<- scraper.ScrapeUpdate) error {
	go func() {
		defer close(ch)
		<-ctx.Done()
		ch <- scraper.ScrapeUpdate{Done: true}
	}()
	return nil
}

func queueParams(env requests.RequestEnv, params string) requests.RequestEnv { //nolint:gocritic // a copy is the point
	env.Params = []byte(params)
	return env
}

func queuedState(t *testing.T, env *requests.RequestEnv) string {
	t.Helper()
	value, _, err := env.Database.UserDB.GetDeviceState(database.DeviceStateKeyQueuedMediaWork)
	require.NoError(t, err)
	return value
}

func TestQueuedIndexesBecomeOne(t *testing.T) {
	t.Parallel()
	nes, snes := &queuedIndex{Systems: []string{"NES"}}, &queuedIndex{Systems: []string{"SNES", "NES"}}
	all := &queuedIndex{}
	var none *queuedIndex
	require.Nil(t, none.merge(nil))
	require.Equal(t, nes, none.merge(nes))
	require.Equal(t, nes, nes.merge(nil))
	require.Equal(t, []string{"NES", "SNES"}, nes.merge(snes).Systems)
	require.Equal(t, []string{"NES"}, nes.Systems, "merging leaves both as they were")
	require.Empty(t, nes.merge(all).Systems, "every system covers one")
	require.Empty(t, all.merge(nes).Systems)
}

func TestQueuedScrapesStayWhenTheyCannotBeStored(t *testing.T) {
	t.Parallel()
	q := &mediaWorkQueue{wakeCh: make(chan struct{}, 1)}
	jobs := make([]database.ScrapeJob, maxQueuedScrapes)
	for i := range jobs {
		jobs[i] = database.ScrapeJob{ScraperID: "covers", Systems: []string{string(rune('A' + i))}}
	}
	require.NoError(t, q.addScrapes(nil, jobs))
	require.NoError(t, q.addScrapes(nil, jobs[:3]), "ones that already wait take no room")
	err := q.addScrapes(nil, []database.ScrapeJob{{ScraperID: "one more"}})
	require.Equal(t, models.ErrorCategoryBusy, models.ErrorCategoryOf(err))

	moved, err := q.moveScrapes(nil, func([]database.ScrapeJob) error { return errors.New("no room on the card") })
	require.Error(t, err)
	require.False(t, moved)
	require.Len(t, q.scrapes, maxQueuedScrapes)

	moved, err = q.moveScrapes(nil, func(got []database.ScrapeJob) error {
		require.Len(t, got, maxQueuedScrapes)
		return nil
	})
	require.NoError(t, err)
	require.True(t, moved)
	_, waiting := q.firstScrape()
	require.False(t, waiting)
}

func TestCancellingAnIndexThatIsBeingStarted(t *testing.T) {
	t.Parallel()
	q := &mediaWorkQueue{wakeCh: make(chan struct{}, 1)}
	q.addIndex(nil, nil)
	require.NotNil(t, q.takeIndex())
	require.True(t, q.dropIndex(nil), "it is still waiting to whoever cancels it")
	require.False(t, q.indexStarted(nil), "so it is stopped again")

	q.addIndex(nil, nil)
	require.NotNil(t, q.takeIndex())
	q.dropIndex(nil)
	q.returnIndex()
	require.False(t, q.indexQueued(), "one that could not start does not come back either")

	q.addIndex(nil, []string{"NES"})
	require.NotNil(t, q.takeIndex())
	q.addIndex(nil, []string{"SNES"})
	require.True(t, q.indexStarted(nil))
	require.Equal(t, []string{"SNES"}, q.takeIndex().Systems, "asked for since, so it runs after")
}

// A scraper can still be reading the database to start when an index asks it
// to step aside. That is not a failure either.
func TestScrapeStoppedWhileStartingCarriesOnLater(t *testing.T) {
	starting := make(chan struct{})
	env := newQueueEnv(t, func(ctx context.Context, _ chan<- scraper.ScrapeUpdate) error {
		close(starting)
		<-ctx.Done()
		return ctx.Err()
	})
	_, err := HandleMediaScrape(queueParams(env, `{"scraperId":"covers"}`))
	require.NoError(t, err)
	<-starting
	result, err := HandleGenerateMedia(queueParams(env, `{"queue":true,"systems":["NES"]}`))
	require.NoError(t, err)
	require.Equal(t, models.MediaQueuedResponse{Queued: true}, result)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, queueWait, time.Millisecond)

	job, err := readStoredScrapeJob(env.Database.MediaDB)
	require.NoError(t, err)
	require.True(t, job.resumable)
	status, err := HandleMediaScrapeStatus(env)
	require.NoError(t, err)
	require.True(t, status.(models.ScrapingStatusResponse).Queued) //nolint:forcetypeassert,revive // checked by the test
	require.Contains(t, queuedState(t, &env), "NES")

	indexing, scrapes := StartQueuedMediaWork(&env)
	require.True(t, indexing)
	require.False(t, scrapes)
	require.Empty(t, queuedState(t, &env))
}

func TestCancelledByNameWhileStarting(t *testing.T) {
	starting := make(chan struct{})
	env := newQueueEnv(t, func(ctx context.Context, _ chan<- scraper.ScrapeUpdate) error {
		close(starting)
		<-ctx.Done()
		return ctx.Err()
	})
	_, err := HandleMediaScrape(queueParams(env, `{"scraperId":"covers"}`))
	require.NoError(t, err)
	<-starting
	_, err = HandleMediaScrapeCancel(queueParams(env, `{"scraperId":"covers"}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, queueWait, time.Millisecond)
	_, found, err := env.Database.MediaDB.GetScrapingOperation()
	require.NoError(t, err)
	require.False(t, found)
	require.Equal(t, scrapeStateCancelled, scrapingStatusInstance.getLatest().State)
}

// An index queued in the moment a scrape is being admitted finds nothing
// running to stop. The scrape gives way by itself.
func TestScrapeAdmittedBesideAQueuedIndexStepsAside(t *testing.T) {
	env := newQueueEnv(t, untilStopped)
	mediaWork.addIndex(env.Database, nil)
	_, err := HandleMediaScrape(queueParams(env, `{"scraperId":"covers"}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !IsScrapingRunning() }, queueWait, time.Millisecond)
	job, err := readStoredScrapeJob(env.Database.MediaDB)
	require.NoError(t, err)
	require.True(t, job.resumable)
	require.True(t, IsIndexQueued())
}

func TestStoredScrapesCancelledByName(t *testing.T) {
	env := newQueueEnv(t, untilStopped)
	db := env.Database.MediaDB
	op := pendingOperation([]database.ScrapeJob{{ScraperID: "covers"}, {ScraperID: "other"}})
	require.NoError(t, db.SetScrapingOperation(op))
	cancel := func(id string) string {
		t.Helper()
		result, err := HandleMediaScrapeCancel(queueParams(env, `{"scraperId":"`+id+`"}`))
		require.NoError(t, err)
		return result.(map[string]any)["message"].(string) //nolint:forcetypeassert,revive // checked by the test
	}
	require.Contains(t, cancel("unknown"), "no scraping")
	require.Contains(t, cancel("covers"), "cancelled")
	left, found, err := db.GetScrapingOperation()
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "other", left.ScraperID)
	require.Contains(t, cancel("other"), "cancelled")
	_, found, err = db.GetScrapingOperation()
	require.NoError(t, err)
	require.False(t, found)

	require.NoError(t, mediaWork.addScrapes(env.Database, []database.ScrapeJob{{ScraperID: "covers"}}))
	require.Contains(t, cancel("covers"), "cancelled")
	require.Empty(t, queuedState(t, &env))
}

func TestQueueOnAnIdleCoreStartsAtOnce(t *testing.T) {
	env := newQueueEnv(t, untilStopped)
	result, err := HandleMediaScrape(queueParams(env, `{"scraperId":"covers","queue":true}`))
	require.NoError(t, err)
	require.Equal(t, models.MediaQueuedResponse{}, result)
	_, err = HandleMediaScrape(queueParams(env, `{"scraperId":"nobody","queue":true}`))
	require.Equal(t, models.ErrorCategoryNotFound, models.ErrorCategoryOf(err), "only a busy Core queues")
	result, err = HandleMediaScrape(queueParams(env, `{"scraperId":"covers","queue":true,"systems":["NES"]}`))
	require.NoError(t, err)
	require.Equal(t, models.MediaQueuedResponse{Queued: true}, result)
	_, err = HandleMediaScrapeCancel(env)
	require.NoError(t, err)
	require.Empty(t, queuedState(t, &env))
}

func TestRestoreIgnoresWhatItCannotRead(t *testing.T) {
	env := newQueueEnv(t, untilStopped)
	RestoreQueuedMediaWork(nil)
	require.NoError(t, env.Database.UserDB.SetDeviceState(database.DeviceStateKeyQueuedMediaWork, "{"))
	RestoreQueuedMediaWork(env.Database)
	require.False(t, IsIndexQueued())
	require.NoError(t, env.Database.UserDB.SetDeviceState(
		database.DeviceStateKeyQueuedMediaWork, `{"index":{"systems":["NES"]},"scrapes":[{"scraperId":"covers"}]}`))
	RestoreQueuedMediaWork(env.Database)
	require.True(t, IsIndexQueued())
	job, waiting := mediaWork.firstScrape()
	require.True(t, waiting)
	require.Equal(t, "covers", job.ScraperID)
	select {
	case <-MediaWorkQueued():
	default:
		t.Fatal("nobody was told there is work to start")
	}
}

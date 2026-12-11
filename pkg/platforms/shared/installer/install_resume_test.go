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

package installer

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uiRecorder collects the ui.updated events a UI service publishes.
type uiRecorder struct {
	onUpdate func(models.UIEvent)
	updates  []models.UIEvent
	mu       syncutil.Mutex
}

func (r *uiRecorder) publish(event *models.UIEvent) {
	r.mu.Lock()
	r.updates = append(r.updates, *event)
	fn := r.onUpdate
	r.mu.Unlock()
	if fn != nil {
		fn(*event)
	}
}

func (r *uiRecorder) stages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for i := range r.updates {
		p := r.updates[i].Progress
		if p != nil && (len(out) == 0 || out[len(out)-1] != p.Stage) {
			out = append(out, p.Stage)
		}
	}
	return out
}

func newRecordingUI() (*uievents.Service, *uiRecorder) {
	rec := &uiRecorder{}
	ui := uievents.New(clockwork.NewFakeClock(), nil, nil)
	ui.SetUpdatePublisher(rec.publish)
	return ui, rec
}

func psxPlatform(t *testing.T) (pl platforms.Platform, gameDir string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "PSX"), 0o750))
	pl = platformWithFolders(t, t.TempDir(), []string{root},
		[]platforms.Launcher{{ID: "PSX", SystemID: "PSX", Folders: []string{"PSX"}}})
	return pl, filepath.Join(root, "PSX")
}

func TestInstallRemoteMediaDismissCancelsAndKeepsPartial(t *testing.T) {
	t.Parallel()

	content := testContent(120_000)
	srv := &blockingServer{content: content, half: 50_000, block: true, sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()
	pl, dir := psxPlatform(t)
	ui, rec := newRecordingUI()
	media := &RemoteMedia{URL: server.URL + "/Game.chd", SystemID: "psx", DisplayName: "Game"}

	reached := make(chan struct{})
	var once sync.Once
	downloader := func(a DownloaderArgs) error {
		inner := a.fetch.progress
		a.fetch.progress = func(done, total int64) {
			if inner != nil {
				inner(done, total)
			}
			if done >= 50_000 {
				once.Do(func() { close(reached) })
			}
		}
		return DownloadHTTPFile(a)
	}

	type result struct {
		err  error
		path string
	}
	done := make(chan result, 1)
	go func() {
		p, err := installMedia(t.Context(), &config.Instance{}, pl, ui, media, downloader, instantRetries())
		done <- result{path: p, err: err}
	}()
	<-reached
	state := ui.State()
	require.Len(t, state.Events, 1)
	loaderEvent := state.Events[0]
	assert.Equal(t, models.UIEventKindLoader, loaderEvent.Kind)
	assert.True(t, loaderEvent.Dismissible, "a download can be called off from its loader")
	require.NoError(t, ui.Respond(loaderEvent.ID, models.UIResponseActionDismiss, ""))

	res := <-done
	require.ErrorIs(t, res.err, ErrCancelled)
	require.ErrorIs(t, res.err, context.Canceled)
	part := filepath.Join(dir, "Game.chd"+partSuffix)
	info, err := os.Stat(part)
	require.NoError(t, err, "the partial is kept for the next tap")
	assert.Equal(t, int64(50_000), info.Size())
	assert.FileExists(t, sidecarPath(part))
	assert.Equal(t, []string{models.UIProgressStageDownload}, rec.stages())

	first := rec.updates[0]
	require.NotNil(t, first.Progress)
	assert.Equal(t, int64(120_000), first.Progress.BytesTotal)
	assert.Equal(t, models.UIKeyDownloadProgressMessage, first.MessageKey)

	// Tapping the card again resumes from where it stopped.
	got, err := installMedia(t.Context(), &config.Instance{}, pl, ui, media, DownloadHTTPFile, instantRetries())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Game.chd"), got)
	data, err := os.ReadFile(got) //nolint:gosec // Test file path from t.TempDir()
	require.NoError(t, err)
	assert.Equal(t, content, data)
	assert.Equal(t, []string{"", "bytes=50000-"}, srv.seenRanges())
	assert.NoFileExists(t, part)
	assert.NoFileExists(t, sidecarPath(part))
	assert.Empty(t, ui.State().Events, "the loader closes when the download ends")
}

func TestInstallRemoteMediaContextCancelReturnsCancelled(t *testing.T) {
	t.Parallel()

	content := testContent(60_000)
	srv := &blockingServer{content: content, half: 20_000, block: true, sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()
	pl, dir := psxPlatform(t)

	ctx, cancel := context.WithCancel(t.Context())
	reached := make(chan struct{})
	var once sync.Once
	downloader := func(a DownloaderArgs) error {
		a.fetch.progress = func(done, _ int64) {
			if done >= 20_000 {
				once.Do(func() { close(reached) })
			}
		}
		return DownloadHTTPFile(a)
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := installMedia(ctx, &config.Instance{}, pl, nil,
			&RemoteMedia{URL: server.URL + "/Game.chd", SystemID: "psx"}, downloader, instantRetries())
		errCh <- err
	}()
	<-reached
	cancel()
	err := <-errCh
	require.ErrorIs(t, err, ErrCancelled)
	assert.FileExists(t, sidecarPath(filepath.Join(dir, "Game.chd"+partSuffix)))
}

func TestInstallRemoteMediaArchiveResumesAfterCancelledExtraction(t *testing.T) {
	t.Parallel()

	body := buildZip(t, []zipEntry{
		{name: "Game.cue", body: "cue"},
		{name: "Game.bin", body: "bin"},
	})
	srv := &rangeServer{content: body, etag: `"zip1"`}
	server := httptest.NewServer(srv)
	defer server.Close()
	pl, dir := psxPlatform(t)
	media := &RemoteMedia{
		URL: server.URL + "/api/roms/1/content/Game", SystemID: "psx", FileName: "Game",
		Archive: true, LaunchExts: []string{".cue"}, Hash: FileHash{SHA1: sha1Hex(body)},
	}

	ui, rec := newRecordingUI()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec.onUpdate = func(e models.UIEvent) {
		if e.Progress != nil && e.Progress.Stage == models.UIProgressStageExtract {
			cancel()
		}
	}
	deps := instantRetries()
	clock := clockwork.NewFakeClock()
	deps.clock = clock
	// A second passes with each download report, so the extraction's first
	// report is not held back by the once-a-second limit.
	downloader := func(a DownloaderArgs) error {
		inner := a.fetch.progress
		a.fetch.progress = func(done, total int64) {
			inner(done, total)
			clock.Advance(time.Second)
		}
		return DownloadHTTPFile(a)
	}
	_, err := installMedia(ctx, &config.Instance{}, pl, ui, media, downloader, deps)
	require.ErrorIs(t, err, ErrCancelled)
	assert.Equal(t, []string{models.UIProgressStageDownload, models.UIProgressStageExtract}, rec.stages())
	zipPart := filepath.Join(dir, ".Game.zip"+partSuffix)
	assert.FileExists(t, zipPart, "the finished zip is kept when extraction is cut short")
	assert.NoDirExists(t, filepath.Join(dir, ".Game.extracting"))
	sc, err := readSidecar(sidecarPath(zipPart))
	require.NoError(t, err)
	assert.True(t, sc.Complete)

	got, err := installMedia(t.Context(), &config.Instance{}, pl, nil, media, DownloadHTTPFile, instantRetries())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Game", "Game.cue"), got)
	assert.NoFileExists(t, zipPart)
	assert.NoFileExists(t, sidecarPath(zipPart))
	reqs := srv.requestHeaders()
	require.Len(t, reqs, 2)
	assert.Equal(t, "bytes="+strconv.Itoa(len(body))+"-", reqs[1].Get("Range"),
		"the kept zip is confirmed, not fetched again")
}

func TestInstallRemoteMediaCleansAbandonedPartials(t *testing.T) {
	t.Parallel()

	pl, dir := psxPlatform(t)
	clock := clockwork.NewFakeClock()
	deps := instantRetries()
	deps.clock = clock
	stale := filepath.Join(dir, "Other.chd"+partSuffix)
	sc := goodSidecar()
	sc.Updated = clock.Now().Add(-partialMaxAge - time.Hour)
	writePartial(t, stale, 3, sc)

	calls := 0
	_, err := installMedia(t.Context(), &config.Instance{}, pl, nil,
		&RemoteMedia{URL: "http://example.com/Game.chd", SystemID: "psx"}, fileDownloader(t, []byte("x"), &calls), deps)
	require.NoError(t, err)
	assert.NoFileExists(t, stale)
	assert.NoFileExists(t, sidecarPath(stale))
}

func TestInstallRemoteMediaSpaceCheckCountsPartial(t *testing.T) {
	t.Parallel()

	pl, dir := psxPlatform(t)
	deps := instantRetries()
	deps.freeSpace = func(string) (uint64, error) { return 400 + downloadHeadroom, nil }
	media := &RemoteMedia{URL: "http://example.com/Game.chd", SystemID: "psx", Size: 1000}
	calls := 0

	_, err := installMedia(t.Context(), &config.Instance{}, pl, nil, media,
		fileDownloader(t, []byte("x"), &calls), deps)
	require.ErrorIs(t, err, ErrInsufficientSpace)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "Game.chd"+partSuffix), make([]byte, 600), 0o600))
	_, err = installMedia(t.Context(), &config.Instance{}, pl, nil, media,
		fileDownloader(t, []byte("x"), &calls), deps)
	require.NoError(t, err, "only what is left to fetch needs room")
}

// A new stage starting within a second of the last update waits for the next
// one a second on, so an event is never updated more than once a second.
func TestLoaderRateLimitSpansStages(t *testing.T) {
	t.Parallel()

	ui, rec := newRecordingUI()
	clock := clockwork.NewFakeClock()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	ld := openLoader(ctx, ui, clock, "Game", cancel)
	defer ld.close()

	download := ld.stage(models.UIProgressStageDownload)
	extract := ld.stage(models.UIProgressStageExtract)
	download(0, 100)
	download(100, 100)
	extract(0, 100)
	assert.Equal(t, []string{models.UIProgressStageDownload}, rec.stages())

	clock.Advance(time.Second)
	extract(0, 100)
	assert.Equal(t, []string{models.UIProgressStageDownload, models.UIProgressStageExtract}, rec.stages())
}

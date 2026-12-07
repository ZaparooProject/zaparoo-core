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

package arcadedb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mediaDir   = "/images/arcadedb"
	sampleHost = "https://adb.arcadeitalia.net"
	// mp4Bytes is the head of an MP4 file, enough to be sniffed as one.
	mp4Bytes = "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"
)

// mp4 is an MP4 head padded to n bytes.
func mp4(n int) []byte {
	return append([]byte(mp4Bytes), make([]byte, max(0, n-len(mp4Bytes)))...)
}

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

// fakeServer answers queries from the testdata replies, with their media
// links pointed at itself, and serves the media it is given.
type fakeServer struct {
	media    map[string][]byte
	replies  map[string]string
	status   map[string]int
	url      string
	requests []string
	mu       syncutil.Mutex
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{media: map[string][]byte{}, replies: map[string]string{}, status: map[string]int{}}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	f.url = ts.URL
	return f
}

// reply serves a testdata reply for setName.
func (f *fakeServer) reply(t *testing.T, setName string) {
	t.Helper()
	f.replies[setName] = strings.ReplaceAll(string(fixture(t, setName)), sampleHost, f.url)
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.URL.RequestURI())
	status := f.status[r.URL.Path]
	body, isMedia := f.media[r.URL.Path]
	reply, known := f.replies[r.URL.Query().Get("game_name")]
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html><body>busy</body></html>"))
		return
	}
	switch {
	case r.URL.Path == queryPath:
		if r.URL.Query().Get("ajax") != "query_mame" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !known {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<html><body>Bad request</body></html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	case isMedia:
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeServer) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			out = append(out, r)
		}
	}
	return out
}

type fakeDB struct {
	database.MediaDBI
	media  []database.MediaWithFullPath
	writes []database.ScrapeWriteTarget
	mu     syncutil.Mutex
}

func (*fakeDB) IndexedSystems() ([]string, error) {
	return []string{systemdefs.SystemArcade, systemdefs.SystemNES}, nil
}

func (*fakeDB) FindSystemBySystemID(string) (database.System, error) {
	return database.System{DBID: 7}, nil
}

func (db *fakeDB) GetMediaBySystemID(string) ([]database.MediaWithFullPath, error) {
	return append([]database.MediaWithFullPath(nil), db.media...), nil
}

func (*fakeDB) GetScrapedMediaIDs(context.Context, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (*fakeDB) GetScrapeRunMediaIDs(context.Context, string, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (db *fakeDB) ApplyScrapeResults(_ context.Context, targets []database.ScrapeWriteTarget) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.writes = append(db.writes, targets...)
	return nil
}

func (db *fakeDB) PropertyTextsWithPrefix(_ context.Context, prefix string) ([]string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	var out []string
	for _, w := range db.writes {
		for _, p := range w.Write.MediaProps {
			if strings.HasPrefix(p.Text, prefix) {
				out = append(out, p.Text)
			}
		}
	}
	return out, nil
}

func (db *fakeDB) byMedia() map[int64]*database.ScrapeWrite {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := map[int64]*database.ScrapeWrite{}
	for _, w := range db.writes {
		out[w.MediaDBID] = w.Write
	}
	return out
}

type harness struct {
	srv       *fakeServer
	fs        afero.Fs
	cfg       *config.Instance
	cache     SetNameCache
	clock     clockwork.Clock
	freeSpace uint64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{
		srv: newFakeServer(t), fs: afero.NewMemMapFs(), cfg: cfg,
		clock: clockwork.NewRealClock(), freeSpace: 1 << 40,
	}
}

func (h *harness) scraper() platforms.Scraper {
	return newScraper(&deps{
		clock: h.clock, baseURL: h.srv.url, dir: mediaDir, cache: h.cache,
		freeSpace: func(string) (uint64, error) { return h.freeSpace, nil },
	})
}

func (h *harness) start(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) <-chan scraper.ScrapeUpdate {
	t.Helper()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, h.scraper().Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db}, opts,
		platforms.ScraperCustomOptions{}, updates))
	return updates
}

func (h *harness) scrape(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) scraper.ScrapeUpdate {
	t.Helper()
	var last scraper.ScrapeUpdate
	for u := range h.start(t, db, opts) {
		last = u
	}
	require.True(t, last.Done)
	return last
}

func row(id int64, file string) database.MediaWithFullPath {
	return database.MediaWithFullPath{DBID: id, MediaTitleDBID: id + 100, Path: "/roms/arcade/" + file}
}

func TestScrapeArchivesAndDescriptors(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperArcadeDBMedia([]string{"screenshot", "marquee", "flyer", "video"})
	h.srv.reply(t, "1942")
	h.srv.reply(t, "sf2")
	img := pngBytes(t)
	h.srv.media["/media/mame/machines/1942/ingame"] = img
	h.srv.media["/media/mame/machines/1942/marquee"] = img
	// The standard video is missing, so the HD one is used.
	h.srv.media["/media/mame/machines/1942/video-hd"] = mp4(mediastore.MinBytes)
	h.cache = func(path string) (string, bool) {
		if strings.HasSuffix(path, "Street Fighter II.mra") {
			return "SF2", true
		}
		return "", false
	}
	require.NoError(t, afero.WriteFile(h.fs, "/roms/arcade/Ten Yard.mra", []byte(
		"<misterromdescription><name>Vs</name><setname>vs10yard</setname>"+
			"<rom index=\"0\"><part>AAAA</part></rom></misterromdescription>"), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{
		row(1, "1942.zip"),
		row(2, "Street Fighter II.mra"),
		row(3, "Ten Yard.mra"),
		row(4, "readme.txt"),
		row(5, "1942.7z"),
		row(6, "../../evil name.zip"),
	}}

	last := h.scrape(t, db, scraper.ScrapeOptions{RunID: "run1"})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 6, last.Processed)
	assert.Equal(t, 3, last.Matched)
	assert.Equal(t, 3, last.Skipped)

	queries := h.srv.calls(queryPath)
	assert.Len(t, h.srv.calls(queryPath+"?ajax=query_mame&game_name=1942"), 1, "a set is asked about once a run")
	assert.Len(t, queries, 3, "1942, sf2 and vs10yard; no query for a row without a valid set name")

	writes := db.byMedia()
	require.Len(t, writes, 6)
	for id, w := range writes {
		scrapertest.RequireValidWrite(t, w)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel, "row %d is done", id)
	}

	archive := writes[1]
	assert.Equal(t, ScraperID, archive.TagSource)
	assert.Contains(t, tagStrings(archive.MediaTags), tag(tags.TagTypeMameStatus, tags.TagMameStatusGood))
	runTag := tagStrings([]database.TagInfo{scraper.RunTagInfo(ScraperID, "run1")})[0]
	assert.Contains(t, tagStrings(archive.MediaTags), runTag)
	props := propMap(archive.MediaProps)
	assert.Equal(t, "arcadedb/Arcade/1942/screenshot-1942-1280.png",
		strings.TrimPrefix(props[pt(tags.TagPropertyImageScreenshot)], "images://"))
	assert.Contains(t, props[pt(tags.TagPropertyImageMarquee)], "marquee-1942-1280.png")
	assert.Contains(t, props[pt(tags.TagPropertyVideo)], "video-1942.mp4")
	assert.NotContains(t, props, pt(tags.TagPropertyImageFlyer), "a missing image is skipped")
	assert.NotContains(t, props, pt(tags.TagPropertyImageTitleshot), "an unwanted kind is not fetched")
	assert.Empty(t, h.srv.calls("/media/mame/machines/1942/title"))
	assert.Len(t, h.srv.calls("/media/mame/machines/1942/ingame"), 1, "the second 1942 row reuses the file")

	descriptor := writes[2]
	assert.Equal(t, "sf2", propMap(descriptor.MediaProps)[pt(tags.TagPropertyMAMESetName)])
	for _, s := range tagStrings(descriptor.MediaTags) {
		assert.NotContains(t, s, "mamestatus:", "a descriptor carries no MAME driver status")
	}
	assert.Empty(t, writes[3].TagSource, "an unknown set writes no metadata")
	assert.Empty(t, writes[4].TitleTags)
	assert.Empty(t, writes[6].TitleTags)
}

func TestScrapeSkipImagesFetchesNoMedia(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperArcadeDBMedia([]string{"screenshot", "video"})
	h.srv.reply(t, "1942")
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip")}}

	last := h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	assert.Empty(t, h.srv.calls("/media/"))
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.True(t, w.SkipImages)
	assert.NotEmpty(t, w.TitleTags)
}

func TestScrapeFillMissingPassesThrough(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.reply(t, "1942")
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip")}}
	last := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.True(t, db.byMedia()[1].FillMissing)
}

func TestScrapeRejectsFillMissingWithForce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	err := h.scraper().Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{FillMissing: true, Force: true}, platforms.ScraperCustomOptions{},
		make(chan scraper.ScrapeUpdate, 1))
	require.Error(t, err)
}

// Media links that leave the configured server are never requested.
func TestScrapeForeignMediaLinkSkipped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperArcadeDBMedia([]string{"screenshot"})
	h.srv.reply(t, "1942")
	h.srv.replies["1942"] = strings.Replace(h.srv.replies["1942"],
		h.srv.url+"/media/mame/machines/1942/ingame", "https://elsewhere.example.com/ingame.png", 1)
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip")}}

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.NotContains(t, propMap(w.MediaProps), pt(tags.TagPropertyImageScreenshot))
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel)
}

// A full disk stops the run, keeps the row's metadata and leaves it pending.
func TestScrapeLowSpaceStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.freeSpace = 0
	h.cfg.SetScraperArcadeDBMedia([]string{"screenshot"})
	h.srv.reply(t, "1942")
	h.srv.reply(t, "sf2")
	h.srv.media["/media/mame/machines/1942/ingame"] = pngBytes(t)
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip"), row(2, "sf2.zip")}}

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, mediastore.ErrLowSpace)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.NotEmpty(t, w.TitleTags)
	assert.Empty(t, w.Sentinel.Type)
	assert.Nil(t, db.byMedia()[2], "the run stopped")
}

// A server under maintenance is retried, then stops the run with the row
// left pending.
func TestScrapeMaintenanceStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	clock := clockwork.NewFakeClock()
	h.clock = clock
	h.srv.status[queryPath] = http.StatusServiceUnavailable
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip"), row(2, "sf2.zip")}}

	updates := h.start(t, db, scraper.ScrapeOptions{})
	done := make(chan scraper.ScrapeUpdate)
	go func() {
		var last scraper.ScrapeUpdate
		for u := range updates {
			last = u
		}
		done <- last
	}()
	for range maxRetries {
		require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
		clock.Advance(defaultRetryWait)
	}
	last := <-done
	require.ErrorIs(t, last.FatalErr, ErrMaintenance)
	assert.Len(t, h.srv.calls(queryPath), maxRetries+1)
	assert.Empty(t, db.byMedia(), "nothing is marked done")
}

// A server error on one set leaves that row pending and carries on.
func TestScrapeServerErrorSkipsRow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.status[queryPath] = http.StatusBadGateway
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "1942.zip"), row(2, "sf2.zip")}}

	var errs []error
	var last scraper.ScrapeUpdate
	for u := range h.start(t, db, scraper.ScrapeOptions{}) {
		if u.Err != nil {
			errs = append(errs, u.Err)
		}
		last = u
	}
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 2, last.Processed)
	require.Len(t, errs, 2)
	require.ErrorIs(t, errs[0], ErrBusy)
	assert.NotContains(t, errs[0].Error(), h.srv.url)
	// A failed lookup names the game, which is not an unreadable metadata file.
	var rowErr *scraper.RowError
	require.ErrorAs(t, errs[0], &rowErr)
	var sourceErr *scraper.SourceError
	assert.NotErrorAs(t, errs[0], &sourceErr)
	assert.Empty(t, db.byMedia())
}

func TestScrapeOnlyArcadeSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{}
	last := h.scrape(t, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemNES}})
	require.NoError(t, last.FatalErr)
	assert.Zero(t, last.TotalSteps)
	assert.Empty(t, h.srv.calls("/"))
}

// RC 2.25.0: with the server down, every row still waited its turn and
// failed on its own, so a large arcade library spent the whole run failing.
// A run stops once a few rows in a row get no reply at all.
func TestScrapeUnreachableServerStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	h.srv.url = closed.URL
	media := make([]database.MediaWithFullPath, 0, 10)
	for i := range 10 {
		media = append(media, row(int64(i+1), fmt.Sprintf("set%d.zip", i)))
	}
	db := &fakeDB{media: media}

	var last scraper.ScrapeUpdate
	var failedRows []string
	for u := range h.start(t, db, scraper.ScrapeOptions{}) {
		last = u
		var rowErr *scraper.RowError
		if errors.As(u.Err, &rowErr) {
			failedRows = append(failedRows, rowErr.Path)
		}
	}
	require.ErrorIs(t, last.FatalErr, ErrUnreachable)
	assert.Equal(t, maxUnreachableRows, last.Processed)
	// Every row that got no reply is reported, including the one that
	// stopped the run.
	assert.Len(t, failedRows, maxUnreachableRows)
	assert.NotContains(t, last.FatalErr.Error(), closed.URL)
	assert.Empty(t, db.byMedia(), "nothing is marked done")
}

// One request with no reply between answered ones is a blip, not a server
// that is down.
func TestScrapeUnreachableCountResetsOnReply(t *testing.T) {
	t.Parallel()
	r := &run{}
	for range maxUnreachableRows - 1 {
		assert.False(t, r.serverDown(fmt.Errorf("query: %w", ErrUnreachable)))
	}
	assert.False(t, r.serverDown(nil))
	for range maxUnreachableRows - 1 {
		assert.False(t, r.serverDown(ErrUnreachable))
	}
	assert.True(t, r.serverDown(ErrUnreachable))
}

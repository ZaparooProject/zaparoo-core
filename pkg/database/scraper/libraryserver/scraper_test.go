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

package libraryserver

import (
	"bytes"
	"context"
	"errors"
	goimage "image"
	"image/png"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The test scraper borrows Kodi's ID, so its sentinel is a known tag type
// and its media list is Kodi's default.
const (
	testID     = "kodi"
	testServer = "http://media.test"
	testRoot   = "/images/kodi"
)

var errTestNotFound = errors.New("test image not found")

//nolint:gochecknoglobals // A fixed table.
var testSlots = []Slot{
	{Key: "poster", Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
	{Key: "fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
}

type testItem struct {
	Art   map[string]string
	ID    string
	Title string
}

// fakeClient serves artwork from memory.
type fakeClient struct {
	images map[string][]byte
	fail   map[string]error
	calls  []string
	sizes  []int
	mu     syncutil.Mutex
}

func (*fakeClient) ServerURL() string { return testServer }

func (c *fakeClient) DownloadImage(
	_ context.Context, ref string, maxSize int, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, ref)
	c.sizes = append(c.sizes, maxSize)
	if failErr := c.fail[ref]; failErr != nil {
		return nil, 0, failErr
	}
	body, ok := c.images[ref]
	if !ok {
		return nil, 0, errTestNotFound
	}
	if int64(len(body)) > limit {
		return nil, 0, errors.New("too large")
	}
	written, err := w.Write(body)
	return body[:min(len(body), 512)], int64(written), err
}

func (c *fakeClient) downloads() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

// library is a server with a movie and a TV show section.
type library struct {
	client    *fakeClient
	clientErr error
	loadErr   error
	items     map[string][]testItem
	fs        afero.Fs
	cfg       *config.Instance
	loads     []string
	free      uint64
	mu        syncutil.Mutex
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &library{
		client: &fakeClient{images: map[string][]byte{}, fail: map[string]error{}},
		items:  map[string][]testItem{}, fs: afero.NewMemMapFs(), cfg: cfg, free: 1 << 40,
	}
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

func (l *library) kind(system, scheme, launcher string) Kind[*fakeClient] {
	return Kind[*fakeClient]{
		Launcher: func() platforms.Launcher { return platforms.Launcher{ID: launcher} },
		System:   system,
		Scheme:   scheme,
		Load: func(_ context.Context, _ *fakeClient, server string) (*Source, error) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.loads = append(l.loads, system)
			if l.loadErr != nil {
				return nil, l.loadErr
			}
			return NewSource(server, l.items[system], func(i *testItem) string { return strings.ToLower(i.ID) },
				func(i *testItem, u *scraper.UnmappedValues) (*database.ScrapeWrite, []Art) {
					b := NewBuilder(testID, u)
					b.Description(i.Title)
					return b.Write(), ArtRefs(i.Art, testSlots)
				}, 0), nil
		},
	}
}

func (l *library) definition() *Definition[*fakeClient] {
	return &Definition[*fakeClient]{
		ID: testID, Name: "Test", ImageDir: "kodi", ItemKey: strings.ToLower,
		ImageNotFound: errTestNotFound, ImageMaxBytes: 1 << 20, FingerprintVersion: 1,
		Kinds: []Kind[*fakeClient]{
			l.kind(systemdefs.SystemMovie, shared.SchemeKodiMovie, "TestMovie"),
			l.kind(systemdefs.SystemTVShow, shared.SchemeKodiShow, "TestShow"),
		},
	}
}

func (l *library) set(system string, items ...testItem) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items[system] = items
}

func (l *library) scrape(t *testing.T, db *scrapertest.LibraryDB, opts scraper.ScrapeOptions) []scraper.ScrapeUpdate {
	t.Helper()
	s := NewScraper(l.definition(), &Deps[*fakeClient]{
		Clock: clockwork.NewRealClock(), Dir: testRoot,
		FreeSpace: func(string) (uint64, error) { return l.free, nil },
		Client: func(*config.Instance, *platforms.Launcher) (*fakeClient, error) {
			return l.client, l.clientErr
		},
	})
	ch := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, s.Scrape(t.Context(), l.cfg, nil, l.fs, &database.Database{MediaDB: db}, opts,
		platforms.ScraperCustomOptions{}, ch))
	var updates []scraper.ScrapeUpdate
	for u := range ch {
		updates = append(updates, u)
	}
	require.NotEmpty(t, updates)
	require.True(t, updates[len(updates)-1].Done)
	for _, w := range db.ByMedia() {
		scrapertest.RequireValidWrite(t, w)
	}
	return updates
}

func (l *library) loaded() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.loads...)
}

func moviePath(id, name string) string {
	return virtualpath.CreateVirtualPath(shared.SchemeKodiMovie, id, name)
}

func rowErrors(updates []scraper.ScrapeUpdate) []error {
	var out []error
	for _, u := range updates {
		if u.Err != nil {
			out = append(out, u.Err)
		}
	}
	return out
}

func TestDefinitionLists(t *testing.T) {
	t.Parallel()
	def := newLibrary(t).definition()
	assert.Equal(t, []string{systemdefs.SystemMovie, systemdefs.SystemTVShow}, def.SupportedSystems())
	assert.Equal(t, []string{"TestMovie", "TestShow"}, def.LauncherIDs())
	s := NewScraper(def, &Deps[*fakeClient]{})
	assert.Equal(t, scraper.AutoOrderLibraryServer, s.AutoScrapeOrder)
	assert.True(t, s.SupportsFillMissing)
}

func TestImageRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := config.NewConfig(dir, config.Values{})
	require.NoError(t, err)
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{DataDir: dir, ConfigDir: dir, TempDir: dir, HostManagedPaths: true})
	for _, c := range []*config.Instance{cfg, nil} {
		root := ImageRoot(c, pl, "kodi")
		assert.Equal(t, "kodi", filepath.Base(root))
		assert.True(t, strings.HasPrefix(root, dir), root)
	}
}

func TestScrapeMatchesByLibraryID(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	poster := pngBytes(t)
	l.client.images["shared-poster"] = poster
	l.set(systemdefs.SystemMovie,
		testItem{ID: "M1", Title: "One", Art: map[string]string{"poster": "shared-poster", "fanart": "gone"}},
		testItem{ID: "M2", Title: "Two", Art: map[string]string{"poster": "shared-poster"}})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
	db.Add(systemdefs.SystemMovie, 2, moviePath("M2", "Two"))
	db.Add(systemdefs.SystemMovie, 3, moviePath("m3", "Removed from the server"))
	db.Add(systemdefs.SystemMovie, 4, "/roms/movies/local.mkv")
	db.Add(systemdefs.SystemMovie, 5, moviePath("m1", "Missing file"))
	db.Media[systemdefs.SystemMovie][4].IsMissing = true

	updates := l.scrape(t, db, scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 2, final.Matched)
	assert.Equal(t, 1, final.Skipped, "an item the server no longer has")
	assert.Equal(t, 3, final.Processed, "only rows indexed from the server")
	assert.Empty(t, rowErrors(updates), "art the server lacks is not an error")
	assert.Equal(t, []string{systemdefs.SystemMovie}, l.loaded(), "a system with no rows is not read")

	writes := db.ByMedia()
	require.Len(t, writes, 2)
	one, two := writes[1], writes[2]
	assert.Equal(t, "One", scrapertest.PropText(one.TitleProps, tags.TagPropertyDescription))
	posterText := scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster)
	assert.True(t, strings.HasPrefix(posterText, "images://kodi/"), posterText)
	assert.Equal(t, posterText, scrapertest.PropText(two.MediaProps, tags.TagPropertyImagePoster),
		"items sharing art share one file")
	assert.Empty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageFanart))
	assert.NotEmpty(t, one.Sentinel.Type, "a row whose art the server lacks is done")
	assert.Equal(t, []string{"shared-poster", "gone"}, l.client.downloads(), "each reference fetched once a run")
	assert.Equal(t, []int{1280, 1280}, l.client.sizes, "the configured max_image_size")
	assert.Contains(t, db.Fingerprints, systemdefs.SystemMovie)

	// An ordinary run leaves scraped rows alone; a forced one rewrites them
	// and downloads again.
	l.scrape(t, db, scraper.ScrapeOptions{})
	assert.Len(t, db.Writes, 2)
	l.scrape(t, db, scraper.ScrapeOptions{Force: true})
	assert.Len(t, db.Writes, 4)
	assert.Len(t, l.client.downloads(), 4)
}

func TestScrapeFillMissingSkipsUnchanged(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.client.images["p"] = pngBytes(t)
	l.set(systemdefs.SystemMovie, testItem{ID: "m1", Title: "One", Art: map[string]string{"poster": "p"}})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))

	l.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.Len(t, db.Writes, 1)
	assert.True(t, db.Writes[0].Write.FillMissing)

	l.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Len(t, db.Writes, 1, "an unchanged library is passed over")
	assert.Len(t, l.client.downloads(), 1)

	l.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	assert.Len(t, db.Writes, 2, "asking for other artwork is a change")
	assert.Empty(t, db.Writes[1].Write.MediaProps)
	assert.True(t, db.Writes[1].Write.SkipImages)

	l.set(systemdefs.SystemMovie, testItem{ID: "m1", Title: "One, edited", Art: map[string]string{"poster": "p"}})
	l.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.Len(t, db.Writes, 3, "an edit on the server is a change")
	assert.Equal(t, "One, edited", scrapertest.PropText(db.Writes[2].Write.TitleProps, tags.TagPropertyDescription))
	assert.Len(t, l.client.downloads(), 1, "a stored file is reused")
}

func TestScrapeUnreachableArtwork(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.client.fail["p1"] = platforms.ErrScannerSourceUnreachable
	l.client.images["p2"] = pngBytes(t)
	l.set(systemdefs.SystemMovie,
		testItem{ID: "m1", Art: map[string]string{"poster": "p1", "fanart": "f1"}},
		testItem{ID: "m2", Art: map[string]string{"poster": "p2"}})
	l.set(systemdefs.SystemTVShow, testItem{ID: "s1", Art: map[string]string{"poster": "p2"}})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
	db.Add(systemdefs.SystemMovie, 2, moviePath("m2", "Two"))
	db.Add(systemdefs.SystemTVShow, 3, virtualpath.CreateVirtualPath(shared.SchemeKodiShow, "s1", "Show"))

	updates := l.scrape(t, db, scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr, "lost artwork is not a fault")
	assert.Equal(t, 3, final.Matched)
	errs := rowErrors(updates)
	require.Len(t, errs, 2)
	var srcErr *scraper.SourceError
	require.ErrorAs(t, errs[0], &srcErr)
	require.ErrorIs(t, errs[0], platforms.ErrScannerSourceUnreachable)

	writes := db.ByMedia()
	assert.Empty(t, writes[1].Sentinel.Type, "a row missing artwork is fetched again")
	assert.Empty(t, writes[2].Sentinel.Type, "downloads stopped for the section")
	assert.NotContains(t, db.Fingerprints, systemdefs.SystemMovie)
	assert.NotEmpty(t, writes[3].Sentinel.Type, "the next section tries the server again")
	assert.NotEmpty(t, scrapertest.PropText(writes[3].MediaProps, tags.TagPropertyImagePoster))
	assert.Equal(t, []string{"p1", "p2"}, l.client.downloads())
}

func TestScrapeLowSpaceKeepsText(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.free = 0
	l.client.images["p"] = pngBytes(t)
	l.set(systemdefs.SystemMovie, testItem{ID: "m1", Title: "One", Art: map[string]string{"poster": "p"}})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
	updates := l.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	require.Len(t, rowErrors(updates), 1)
	w := db.ByMedia()[1]
	assert.Equal(t, "One", scrapertest.PropText(w.TitleProps, tags.TagPropertyDescription))
	assert.Empty(t, w.MediaProps)
	assert.Empty(t, l.client.downloads())
}

func TestScrapeServerErrors(t *testing.T) {
	t.Parallel()
	db := func() *scrapertest.LibraryDB {
		db := scrapertest.NewLibraryDB()
		db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
		return db
	}

	l := newLibrary(t)
	l.clientErr = platforms.ErrScannerSourceUnreachable
	updates := l.scrape(t, db(), scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr, "an unreachable server only logs")

	l = newLibrary(t)
	l.loadErr = errors.New("token rejected")
	updates = l.scrape(t, db(), scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.Error(t, final.FatalErr)
	assert.Contains(t, final.FatalErr.Error(), "token rejected")
	assert.Equal(t, systemdefs.SystemMovie, final.SystemID)

	l = newLibrary(t)
	l.loadErr = context.DeadlineExceeded
	updates = l.scrape(t, db(), scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr, "a server that timed out only logs")
}

func TestScrapeOnlyRequestedSystems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
	db.Add(systemdefs.SystemTVShow, 2, virtualpath.CreateVirtualPath(shared.SchemeKodiShow, "s1", "Show"))
	db.Add(systemdefs.SystemNES, 3, "/roms/nes/game.nes")
	l.scrape(t, db, scraper.ScrapeOptions{Systems: []string{"tvshow"}})
	assert.Equal(t, []string{systemdefs.SystemTVShow}, l.loaded())
}

func TestScrapeResumedRun(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.set(systemdefs.SystemMovie, testItem{ID: "m1"}, testItem{ID: "m2"})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, moviePath("m1", "One"))
	db.Add(systemdefs.SystemMovie, 2, moviePath("m2", "Two"))
	db.RunDone = map[int64]struct{}{1: {}}
	l.scrape(t, db, scraper.ScrapeOptions{Force: true, RunID: "run-1"})
	require.Len(t, db.Writes, 1, "a row an earlier attempt wrote is left alone")
	assert.Equal(t, int64(2), db.Writes[0].MediaDBID)
	assert.Contains(t, db.Writes[0].Write.MediaTags, scraper.RunTagInfo(testID, "run-1"))
	assert.NotContains(t, db.Fingerprints, systemdefs.SystemMovie, "rows this run did not write have not seen it")
}

func TestScrapeScoped(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.set(systemdefs.SystemMovie, testItem{ID: "m1", Title: "One"})
	db := scrapertest.NewLibraryDB()
	p := moviePath("m1", "One")
	db.Scoped = []database.MediaFullRow{{
		Media:  database.Media{DBID: 1, MediaTitleDBID: 10, Path: p},
		Title:  database.MediaTitle{DBID: 10, Name: "One", Slug: "one"},
		System: database.System{DBID: 7, SystemID: systemdefs.SystemMovie},
	}}
	scope := &database.ScrapeScope{SystemID: systemdefs.SystemMovie, Path: p, MediaID: 1}
	updates := l.scrape(t, db, scraper.ScrapeOptions{Scope: scope, SkipImages: true})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 1, final.Matched)
	require.Len(t, db.Writes, 1)
	assert.Equal(t, int64(10), db.Writes[0].MediaTitleDBID)

	l.clientErr = platforms.ErrScannerSourceUnreachable
	updates = l.scrape(t, db, scraper.ScrapeOptions{Scope: scope, SkipImages: true})
	require.NoError(t, updates[len(updates)-1].FatalErr)
}

func TestScrapeRejectsBadOptions(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	s := NewScraper(l.definition(), &Deps[*fakeClient]{})
	ch := make(chan scraper.ScrapeUpdate, 1)
	db := &database.Database{MediaDB: scrapertest.NewLibraryDB()}
	require.Error(t, s.Scrape(t.Context(), l.cfg, nil, l.fs, db,
		scraper.ScrapeOptions{Force: true, FillMissing: true}, platforms.ScraperCustomOptions{}, ch))
	require.Error(t, s.Scrape(t.Context(), l.cfg, nil, l.fs, &database.Database{},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch))
	require.Error(t, s.Scrape(t.Context(), nil, nil, l.fs, db,
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch))
}

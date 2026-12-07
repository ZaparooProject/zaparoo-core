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

package vps

import (
	"bytes"
	"context"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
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
	mediaDir = "/images/vps"
	dataDir  = "/data/vps"
	imgPath  = "/img"
	// upstream is where the database says its images are; only the file
	// name is taken from it.
	upstream = "https://virtualpinballspreadsheet.github.io/vps-db/img/"
)

// afmJSON is a game with every field the scraper reads.
const afmJSON = `{"id":"afm1","name":"Attack from Mars","manufacturer":"Bally","type":"SS",
"MPU":"Williams WPC-95","ipdbUrl":"https://www.ipdb.org/machine.cgi?id=3781","year":1995,"players":4,
"theme":["Movie","Pinball","Las Vegas"],"designers":["Brian Eddy"],"imgUrl":"` + upstream + `afm_b2s_1.webp",
"tableFiles":[
 {"tableFormat":"VPX","updatedAt":100,"imgUrl":"` + upstream + `afm_vpx_old.webp"},
 {"tableFormat":"VPX","updatedAt":200,"imgUrl":"` + upstream + `afm_vpx_new.webp"},
 {"tableFormat":"FP","updatedAt":300,"imgUrl":"` + upstream + `afm_fp.webp"}],
"b2sFiles":[{"updatedAt":5,"imgUrl":"` + upstream + `afm_b2s_2.webp"}],
"authors":["ignored"],"features":["ignored"]}`

// mmJSON is a second game with little data.
const mmJSON = `{"id":"mm1","name":"Medieval Madness","manufacturer":"Williams","year":1997,"type":"SS"}`

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 40, 30))))
	return buf.Bytes()
}

// fakeServer serves the database, its stamp and the images.
type fakeServer struct {
	// status forces a reply code for a path.
	status   map[string]int
	stamp    string
	db       string
	image    []byte
	requests []string
	mu       syncutil.Mutex
}

func newFakeServer(t testing.TB, games ...string) *fakeServer {
	t.Helper()
	return &fakeServer{
		status: map[string]int{}, stamp: "1700000000000", db: "[" + strings.Join(games, ",") + "]",
		image: pngBytes(t),
	}
}

func (f *fakeServer) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.URL.Path)
	if code := f.status[r.URL.Path]; code != 0 {
		w.WriteHeader(code)
		return
	}
	switch {
	case r.URL.Path == stampPath:
		_, _ = w.Write([]byte(f.stamp))
	case r.URL.Path == dbPath:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(f.db))
	case strings.HasPrefix(r.URL.Path, imgPath+"/"):
		_, _ = w.Write(f.image)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeServer) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.requests {
		if strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	return out
}

type fakeDB struct {
	database.MediaDBI
	props      map[int64][]database.MediaProperty
	titleProps map[int64][]database.MediaProperty
	tags       map[int64][]database.TagInfo
	names      map[int64]string
	systems    []string
	media      []database.MediaWithFullPath
	writes     []database.ScrapeWriteTarget
	mu         syncutil.Mutex
}

func (db *fakeDB) IndexedSystems() ([]string, error) {
	if db.systems != nil {
		return db.systems, nil
	}
	return []string{systemdefs.SystemPinball}, nil
}

func (*fakeDB) FindSystemBySystemID(string) (database.System, error) {
	return database.System{DBID: 7}, nil
}

func (db *fakeDB) GetMediaBySystemID(string) ([]database.MediaWithFullPath, error) {
	out := append([]database.MediaWithFullPath(nil), db.media...)
	for i := range out {
		out[i].TitleSlug = ""
	}
	return out, nil
}

func (db *fakeDB) GetTitlesBySystemID(string) ([]database.TitleWithSystem, error) {
	out := make([]database.TitleWithSystem, 0, len(db.media))
	for i := range db.media {
		out = append(out, database.TitleWithSystem{
			DBID: db.media[i].MediaTitleDBID, Slug: db.media[i].TitleSlug, Name: db.names[db.media[i].MediaTitleDBID],
		})
	}
	return out, nil
}

func (*fakeDB) GetScrapedMediaIDs(context.Context, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (*fakeDB) GetScrapeRunMediaIDs(context.Context, string, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func pick(src map[int64][]database.MediaProperty, ids []int64) map[int64][]database.MediaProperty {
	out := map[int64][]database.MediaProperty{}
	for _, id := range ids {
		if p, ok := src[id]; ok {
			out[id] = p
		}
	}
	return out
}

func (db *fakeDB) GetMediaPropertiesByMediaDBIDs(
	_ context.Context, ids []int64,
) (map[int64][]database.MediaProperty, error) {
	return pick(db.props, ids), nil
}

func (db *fakeDB) GetMediaTitlePropertiesByMediaTitleDBIDs(
	_ context.Context, ids []int64,
) (map[int64][]database.MediaProperty, error) {
	return pick(db.titleProps, ids), nil
}

func (db *fakeDB) GetMediaTagsByMediaRefs(
	_ context.Context, refs []database.MediaRef,
) (map[int64][]database.TagInfo, error) {
	out := map[int64][]database.TagInfo{}
	for _, r := range refs {
		out[r.MediaDBID] = db.tags[r.MediaDBID]
	}
	return out, nil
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

// add adds a row whose title is name.
func (db *fakeDB) add(id int64, p, name string) {
	if db.names == nil {
		db.names = map[int64]string{}
	}
	db.media = append(db.media, database.MediaWithFullPath{
		DBID: id, MediaTitleDBID: id + 100, Path: p, SystemID: systemdefs.SystemPinball, TitleSlug: titleSlug(name),
	})
	db.names[id+100] = name
}

type harness struct {
	srv   *fakeServer
	fs    afero.Fs
	cfg   *config.Instance
	clock *clockwork.FakeClock
	url   string
}

func newHarness(t *testing.T, games ...string) *harness {
	t.Helper()
	srv := newFakeServer(t, games...)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{
		srv: srv, fs: afero.NewMemMapFs(), cfg: cfg, url: ts.URL,
		clock: clockwork.NewFakeClockAt(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
	}
}

func (h *harness) deps() *deps {
	return &deps{
		clock: h.clock, baseURL: h.url, imagesURL: h.url + imgPath, dir: mediaDir, dataDir: dataDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
	}
}

func (h *harness) start(t *testing.T, db database.MediaDBI, opts scraper.ScrapeOptions) <-chan scraper.ScrapeUpdate {
	t.Helper()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, newScraper(h.deps()).Scrape(t.Context(), h.cfg, nil, h.fs,
		&database.Database{MediaDB: db}, opts, platforms.ScraperCustomOptions{}, updates))
	return updates
}

func drain(t *testing.T, updates <-chan scraper.ScrapeUpdate) (last scraper.ScrapeUpdate, all []scraper.ScrapeUpdate) {
	t.Helper()
	for u := range updates {
		all = append(all, u)
		last = u
	}
	require.True(t, last.Done)
	return last, all
}

func (h *harness) scrape(t *testing.T, db database.MediaDBI, opts scraper.ScrapeOptions) scraper.ScrapeUpdate {
	t.Helper()
	last, _ := drain(t, h.start(t, db, opts))
	return last
}

func propMap(props []database.MediaProperty) map[string]string {
	out := map[string]string{}
	for _, p := range props {
		out[p.TypeTag] = p.Text
	}
	return out
}

func pt(v tags.TagValue) string { return tags.PropertyTypeTag(v) }

// art is the images:// path the scraper stores for the server file name.
func (h *harness) art(gameID, kind, name string) string {
	return config.ImagePath(ImageDir + "/" + systemdefs.SystemPinball + "/" + gameID + "/" + kind + "-" +
		strings.Replace(name, ".", "-", 1) + "-" + strconv.Itoa(h.cfg.ScraperMaxImageSize()) + ".png")
}

func hasTag(list []database.TagInfo, t tags.TagType, v tags.TagValue) bool {
	for _, info := range list {
		if info.Type == string(t) && info.Tag == string(v) {
			return true
		}
	}
	return false
}

func TestScrapeMatchesByFileName(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON, mmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995) VPW 2.0.vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)

	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	props := propMap(w.MediaProps)
	assert.Equal(t, "afm1", props[vpsIDProperty])
	assert.Equal(t, "3781", props[ipdbIDProperty])
	assert.Equal(t, h.art("afm1", config.ScraperMediaMarquee, "afm_b2s_1.webp"),
		props[pt(tags.TagPropertyImageMarquee)])
	assert.Equal(t, h.art("afm1", config.ScraperMediaScreenshot, "afm_vpx_new.webp"),
		props[pt(tags.TagPropertyImageScreenshot)], "the newest playfield of the row's own format")
	assert.Equal(t, ScraperID, w.TagSource)
	assert.Equal(t, idProps, w.DropMediaProps)
	assert.Equal(t, "images://vps/", w.DropOwnArt)
	assert.ElementsMatch(t, allArtTypes(), w.DropOwnArtTypes)
	assert.NotEmpty(t, w.Sentinel.Tag)
	assert.True(t, hasTag(w.TitleTags, tags.TagTypeYear, "1995"))
	assert.True(t, hasTag(w.TitleTags, tags.TagTypePinball, tags.TagPinballSolidState))
	assert.True(t, hasTag(w.TitleTags, tags.TagTypeArcadeBoard, tags.TagArcadeBoardWilliamsWPC95))

	got, err := afero.ReadFile(h.fs, mediaDir+"/"+systemdefs.SystemPinball+"/afm1/marquee-afm_b2s_1-webp-"+
		strconv.Itoa(h.cfg.ScraperMaxImageSize())+".png")
	require.NoError(t, err)
	assert.NotEmpty(t, got)
}

func TestScrapeMatchesByTitleYearAndDeveloper(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON, mmJSON)
	db := &fakeDB{tags: map[int64][]database.TagInfo{
		1: {
			{Type: string(tags.TagTypeYear), Tag: "1995"},
			{Type: string(tags.TagTypeDeveloper), Tag: string(tags.NormalizeCompanyName("Bally"))},
		},
		2: {{Type: string(tags.TagTypeYear), Tag: "1995"}},
	}}
	db.add(1, "/pinball/afm.vpx", "Attack from Mars")
	db.add(2, "/pinball/afm-copy.vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	assert.Equal(t, 1, last.Skipped)
	writes := db.byMedia()
	assert.Equal(t, "afm1", propMap(writes[1].MediaProps)[vpsIDProperty])
	assert.NotContains(t, propMap(writes[2].MediaProps), vpsIDProperty, "a title and year alone never match")
}

func TestScrapeStoredIDWins(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON, mmJSON)
	db := &fakeDB{titleProps: map[int64][]database.MediaProperty{
		101: {{TypeTag: vpsIDProperty, Text: "mm1"}},
	}}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, "mm1", propMap(db.byMedia()[1].MediaProps)[vpsIDProperty])
}

func TestScrapeMissWithdrawsEarlierMatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, mmJSON)
	stored := []database.MediaProperty{
		{TypeTag: vpsIDProperty, Text: "gone1"},
		{TypeTag: pt(tags.TagPropertyImageMarquee), Text: "images://vps/Pinball/gone1/marquee-x-0.png"},
	}
	db := &fakeDB{props: map[int64][]database.MediaProperty{1: stored}}
	db.add(1, "/pinball/Unknown Table.vpx", "Unknown Table")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 0, last.Matched)
	assert.Equal(t, 1, last.Skipped)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Equal(t, ScraperID, w.TagSource, "the scraper's earlier tags are withdrawn")
	assert.Equal(t, idProps, w.DropMediaProps)
	assert.Equal(t, "images://vps/", w.DropOwnArt)
	assert.ElementsMatch(t, allArtTypes(), w.DropOwnArtTypes)
	assert.Empty(t, w.TitleTags)
	assert.Empty(t, w.MediaProps)
	assert.NotEmpty(t, w.Sentinel.Tag)
	assert.Empty(t, h.srv.calls(imgPath+"/"))
}

func TestScrapeFillMissingKeepsArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	db.add(2, "/pinball/Nothing.vpx", "Nothing")
	last := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.NoError(t, last.FatalErr)
	writes := db.byMedia()
	require.Len(t, writes, 2, "the match and the miss are both written")
	for id, w := range writes {
		assert.True(t, w.FillMissing, id)
		assert.Empty(t, w.DropOwnArt, id)
		assert.Empty(t, w.DropOwnArtTypes, id)
	}
}

func TestScrapeSkipImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.True(t, w.SkipImages)
	assert.Empty(t, w.DropOwnArt)
	assert.Equal(t, "afm1", propMap(w.MediaProps)[vpsIDProperty])
	assert.NotContains(t, propMap(w.MediaProps), pt(tags.TagPropertyImageMarquee))
	assert.Empty(t, h.srv.calls(imgPath+"/"))
}

func TestScrapeRefusesForcedFillAndMissingDeps(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := newScraper(h.deps())
	assert.True(t, s.SupportsFillMissing)
	assert.True(t, s.SupportsSkipImages)
	updates := make(chan scraper.ScrapeUpdate, 1)
	db := &database.Database{MediaDB: &fakeDB{}}
	require.Error(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, db,
		scraper.ScrapeOptions{FillMissing: true, Force: true}, platforms.ScraperCustomOptions{}, updates))
	require.Error(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	require.Error(t, s.Scrape(t.Context(), nil, nil, h.fs, db,
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
}

func TestScrapeImageGoneDropsItsKind(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	h.srv.set(func() { h.srv.status[imgPath+"/afm_b2s_1.webp"] = http.StatusNotFound })
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	props := propMap(w.MediaProps)
	assert.NotContains(t, props, pt(tags.TagPropertyImageMarquee))
	assert.Contains(t, props, pt(tags.TagPropertyImageScreenshot))
	assert.ElementsMatch(t, allArtTypes(), w.DropOwnArtTypes, "the missing marquee withdraws the old one")
	assert.NotEmpty(t, w.Sentinel.Tag)
}

func TestScrapeUnusableImageNameKeepsItsKind(t *testing.T) {
	t.Parallel()
	h := newHarness(t, strings.Replace(afmJSON, "afm_b2s_1.webp", "afm_b2s_1.gif", 1))
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	props := propMap(w.MediaProps)
	assert.NotContains(t, props, pt(tags.TagPropertyImageMarquee))
	assert.Contains(t, props, pt(tags.TagPropertyImageScreenshot))
	assert.Equal(t, []string{pt(tags.TagPropertyImageScreenshot)}, w.DropOwnArtTypes,
		"a skipped name is not taken as the marquee being gone")
	assert.Empty(t, h.srv.calls(imgPath+"/afm_b2s_1.gif"))
}

func TestScrapeImageServerErrorLeavesRowOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	h.srv.set(func() { h.srv.status[imgPath+"/afm_b2s_1.webp"] = http.StatusInternalServerError })
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last, all := drain(t, h.start(t, db, scraper.ScrapeOptions{}))
	require.NoError(t, last.FatalErr)
	var rowErr *scraper.SourceError
	for _, u := range all {
		if u.Err != nil {
			require.ErrorAs(t, u.Err, &rowErr)
		}
	}
	require.NotNil(t, rowErr)
	require.ErrorIs(t, rowErr, ErrBusy)
	w := db.byMedia()[1]
	assert.Empty(t, w.Sentinel.Tag, "the next run fetches the rest")
	assert.Contains(t, propMap(w.MediaProps), pt(tags.TagPropertyImageScreenshot))
	assert.Equal(t, []string{pt(tags.TagPropertyImageScreenshot)}, w.DropOwnArtTypes,
		"the marquee that failed keeps its old file")
}

func TestScrapeDatabaseUnavailableFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	h.srv.set(func() { h.srv.status[dbPath] = http.StatusNotFound })
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, ErrNotFound)
	assert.Empty(t, db.byMedia())
}

func TestScrapeNothingToDoSendsNoRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	last := h.scrape(t, &fakeDB{systems: []string{systemdefs.SystemSNES}}, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	last = h.scrape(t, &fakeDB{}, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Empty(t, h.srv.calls("/"))
}

func TestScrapeSecondRunReusesDatabaseAndImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	require.Len(t, h.srv.calls(dbPath), 1)
	images := len(h.srv.calls(imgPath + "/"))
	require.Equal(t, 2, images)

	db2 := &fakeDB{}
	db2.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	require.NoError(t, h.scrape(t, db2, scraper.ScrapeOptions{}).FatalErr)
	assert.Len(t, h.srv.calls(dbPath), 1, "an unchanged stamp keeps the stored database")
	assert.Len(t, h.srv.calls(imgPath+"/"), images, "stored images are not downloaded again")
	assert.Equal(t, propMap(db.byMedia()[1].MediaProps), propMap(db2.byMedia()[1].MediaProps))

	db3 := &fakeDB{}
	db3.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	require.NoError(t, h.scrape(t, db3, scraper.ScrapeOptions{Force: true}).FatalErr)
	assert.Len(t, h.srv.calls(dbPath), 2, "a forced run downloads the database again")
	assert.Len(t, h.srv.calls(imgPath+"/"), 2*images, "and the images")
}

func TestScrapeRunTagMarksRows(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	db.add(2, "/pinball/Nothing.vpx", "Nothing")
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{RunID: "run-1"}).FatalErr)
	want := scraper.RunTagInfo(ScraperID, "run-1")
	writes := db.byMedia()
	require.Len(t, writes, 2, "the match and the miss are both written")
	for id, w := range writes {
		assert.Contains(t, w.MediaTags, want, id)
	}
}

func TestScrapeCancelledStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, afmJSON)
	db := &fakeDB{}
	db.add(1, "/pinball/Attack from Mars (Bally 1995).vpx", "Attack from Mars")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, newScraper(h.deps()).Scrape(ctx, h.cfg, nil, h.fs,
		&database.Database{MediaDB: db}, scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	last, _ := drain(t, updates)
	require.ErrorIs(t, last.FatalErr, context.Canceled)
	assert.Empty(t, db.byMedia())
}

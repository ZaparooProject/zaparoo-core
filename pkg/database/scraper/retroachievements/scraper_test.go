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

package retroachievements

import (
	"bytes"
	"context"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testKey  = "ra-web-api-key-0123456789abcdef"
	mediaDir = "/images/retroachievements"
	cacheDir = "/data/retroachievements"
)

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 3))))
	return buf.Bytes()
}

type logged struct {
	path  string
	query string
}

// fakeServer is the Web API and the image host on one server.
type fakeServer struct {
	lists    map[string]string
	games    map[string]string
	status   map[string]int
	image    []byte
	requests []logged
	mu       syncutil.Mutex
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	return &fakeServer{
		lists: map[string]string{}, games: map[string]string{}, status: map[string]int{}, image: pngBytes(t),
	}
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, logged{path: r.URL.Path, query: r.URL.RawQuery})
	if code := f.status[r.URL.Path]; code != 0 {
		w.WriteHeader(code)
		// The reply echoes the key, as a careless server might.
		_, _ = w.Write([]byte(`{"message":"refused ` + r.URL.Query().Get("y") + `"}`)) //nolint:gosec // test fake
		return
	}
	q := r.URL.Query()
	switch p := r.URL.Path; {
	case strings.HasPrefix(p, "/Images/"):
		_, _ = w.Write(f.image)
	case strings.HasPrefix(p, "/API/"):
		if q.Get("y") != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Unauthenticated."}`))
			return
		}
		switch p {
		case "/API/API_GetGameList.php":
			if q.Get("h") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, ok := f.lists[q.Get("i")]
			if !ok {
				body = "[]"
			}
			_, _ = w.Write([]byte(body))
		case "/API/API_GetGame.php":
			body, ok := f.games[q.Get("i")]
			if !ok {
				body = "[]"
			}
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeServer) calls(prefix string) []logged {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []logged
	for _, r := range f.requests {
		if strings.HasPrefix(r.path, prefix) {
			out = append(out, r)
		}
	}
	return out
}

type fakeDB struct {
	database.MediaDBI
	props   map[int64][]database.MediaProperty
	media   []database.MediaWithFullPath
	writes  []database.ScrapeWriteTarget
	systems []string
	mu      syncutil.Mutex
}

func (db *fakeDB) IndexedSystems() ([]string, error) {
	if db.systems != nil {
		return db.systems, nil
	}
	return []string{systemdefs.SystemNES, "NotARetroAchievementsSystem"}, nil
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
		out = append(out, database.TitleWithSystem{DBID: db.media[i].MediaTitleDBID, Slug: db.media[i].TitleSlug})
	}
	return out, nil
}

func (*fakeDB) GetScrapedMediaIDs(context.Context, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (*fakeDB) GetScrapeRunMediaIDs(context.Context, string, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (db *fakeDB) GetMediaPropertiesByMediaDBIDs(
	_ context.Context, ids []int64,
) (map[int64][]database.MediaProperty, error) {
	out := map[int64][]database.MediaProperty{}
	for _, id := range ids {
		if p, ok := db.props[id]; ok {
			out[id] = p
		}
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

type harness struct {
	srv   *fakeServer
	fs    afero.Fs
	cfg   *config.Instance
	clock *clockwork.FakeClock
	login *Login
	url   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{
		srv: srv, fs: afero.NewMemMapFs(), cfg: cfg, url: ts.URL,
		clock: clockwork.NewFakeClockAt(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
		login: &Login{Username: "player", Key: testKey},
	}
}

func (h *harness) scraper() platforms.Scraper {
	hashing := true
	return newScraper(&deps{
		clock: h.clock, baseURL: h.url, imagesURL: h.url, dir: mediaDir, cacheDir: cacheDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
		login:     h.login, hashing: &hashing,
	})
}

func (h *harness) scrape(
	t *testing.T, db *fakeDB, pl platforms.Platform, opts scraper.ScrapeOptions,
) scraper.ScrapeUpdate {
	t.Helper()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, h.scraper().Scrape(t.Context(), h.cfg, pl, h.fs, &database.Database{MediaDB: db}, opts,
		platforms.ScraperCustomOptions{}, updates))
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.True(t, last.Done)
	return last
}

func slugOf(name string) string {
	return slugs.Slugify(slugs.MediaTypeGame, filetitle.Parse(name, false, slugs.MediaTypeGame))
}

func row(id int64, file string) database.MediaWithFullPath {
	return database.MediaWithFullPath{
		DBID: id, MediaTitleDBID: id + 100, Path: "/roms/nes/" + file,
		TitleSlug: slugOf(strings.TrimSuffix(file, path.Ext(file))),
	}
}

func tagStrings(infos []database.TagInfo) []string {
	out := make([]string, 0, len(infos))
	for _, ti := range infos {
		out = append(out, ti.Type+":"+ti.Tag)
	}
	return out
}

func propMap(props []database.MediaProperty) map[string]string {
	out := map[string]string{}
	for _, p := range props {
		out[p.TypeTag] = p.Text
	}
	return out
}

func pt(v tags.TagValue) string { return tags.PropertyTypeTag(v) }

var achievementsTag = string(tags.TagTypeAchievements) + ":" + string(tags.TagAchievementsRetroAchievements)

// requireNoKey checks no stored value and no image request carries the key.
func requireNoKey(t *testing.T, h *harness, writes map[int64]*database.ScrapeWrite) {
	t.Helper()
	for _, w := range writes {
		for _, p := range append(append([]database.MediaProperty(nil), w.MediaProps...), w.TitleProps...) {
			assert.NotContains(t, p.Text, testKey)
		}
		for _, tg := range append(append([]database.TagInfo(nil), w.MediaTags...), w.TitleTags...) {
			assert.NotContains(t, tg.Tag+tg.Label, testKey)
		}
	}
	for _, r := range h.srv.calls("/Images/") {
		assert.NotContains(t, r.query, testKey, "the key is never sent to the image host")
	}
}

// nesROM is a headered NES image and the hash RetroAchievements lists for it.
func nesROM(body string) (data []byte, sum string) {
	header := append([]byte("NES\x1a"), make([]byte, 12)...)
	return append(header, body...), sumOf([]byte(body))
}

const marioGame = `{"Title": "Super Mario Bros.", "Publisher": "Nintendo", "Developer": "Nintendo",
  "Genre": "Platforming", "Released": "1985-09-13", "ConsoleID": 7,
  "ImageBoxArt": "/Images/012345.png", "ImageTitle": "/Images/000002.png", "ImageIngame": "/Images/054321.png"}`

func TestScrapeMatchesByHashAndTitle(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperRetroAchievementsMedia([]string{
		config.ScraperMediaBoxart, config.ScraperMediaScreenshot,
		config.ScraperMediaTitleshot,
	})
	mario, marioSum := nesROM("mario rom bytes")
	zelda, _ := nesROM("a zelda dump the set does not support")
	h.srv.lists["7"] = `[
	  {"Title": "Super Mario Bros.", "ID": 1446, "ConsoleID": 7, "NumAchievements": 64, "Points": 500,
	   "Hashes": ["` + strings.ToUpper(marioSum) + `"]},
	  {"Title": "Zelda", "ID": 1447, "ConsoleID": 7, "NumAchievements": 40, "Points": 400, "Hashes": []},
	  {"Title": "~Hack~ Hacky", "ID": 1448, "ConsoleID": 7, "NumAchievements": 10, "Points": 50, "Hashes": []},
	  {"Title": "Bonus [Subset - Bonus]", "ID": 1449, "ConsoleID": 7, "NumAchievements": 5, "Hashes": []}
	]`
	h.srv.games["1446"] = marioGame
	h.srv.games["1447"] = `{"Title": "Zelda", "Genre": "Action Adventure", "Released": "1986"}`
	h.srv.games["1448"] = `{"Title": "~Hack~ Hacky", "Genre": "Platforming"}`
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Mario Bros. (World).nes", mario, 0o600))
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Zelda (USA).nes", zelda, 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{
		row(1, "Super Mario Bros. (World).nes"),
		row(2, "Zelda (USA).nes"),
		row(3, "Zelda (Europe).nes"),
		row(4, "Hacky (USA).nes"),
		row(5, "Bonus.nes"),
	}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 5, last.Processed)
	assert.Equal(t, 4, last.Matched)
	assert.Equal(t, 1, last.Skipped)

	writes := db.byMedia()
	requireNoKey(t, h, writes)
	for id, w := range writes {
		scrapertest.RequireValidWrite(t, w)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel, "row %d is marked done", id)
	}

	w := writes[1]
	require.NotNil(t, w)
	assert.Equal(t, ScraperID, w.TagSource)
	assert.Contains(t, tagStrings(w.MediaTags), achievementsTag)
	props := propMap(w.MediaProps)
	assert.Equal(t, "1446", props[pt(tags.TagPropertyRetroAchievementsID)])
	assert.Equal(t, "64", props[pt(tags.TagPropertyRetroAchievementsCount)])
	assert.Equal(t, "500", props[pt(tags.TagPropertyRetroAchievementsPoints)])
	assert.Equal(t, marioSum, props[pt(tags.TagPropertyHashRetroAchievements)])
	assert.NotEmpty(t, props[pt(tags.TagPropertyHashRetroAchievementsStat)])
	assert.NotEmpty(t, props[pt(tags.TagPropertyImageBoxart)])
	assert.NotEmpty(t, props[pt(tags.TagPropertyImageScreenshot)])
	assert.Empty(t, props[pt(tags.TagPropertyImageTitleshot)], "the placeholder image is skipped")
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt,
		"a write with all the game's art withdraws earlier art it does not carry")
	title := tagStrings(w.TitleTags)
	assert.Contains(t, title, "year:1985")
	assert.Contains(t, title, string(tags.TagTypeGenre)+":"+string(tags.TagGameGenreActionPlatformer))

	unsupported := writes[2]
	require.NotNil(t, unsupported)
	assert.Equal(t, "1447", propMap(unsupported.MediaProps)[pt(tags.TagPropertyRetroAchievementsID)])
	assert.NotContains(t, tagStrings(unsupported.MediaTags), achievementsTag,
		"a hashed dump the set does not list has no achievements")
	assert.Empty(t, propMap(unsupported.MediaProps)[pt(tags.TagPropertyRetroAchievementsCount)])
	assert.ElementsMatch(t, []string{
		pt(tags.TagPropertyRetroAchievementsCount), pt(tags.TagPropertyRetroAchievementsPoints),
	}, unsupported.DropMediaProps, "a rescrape withdraws totals the dump no longer has")
	assert.Equal(t, ScraperID, unsupported.TagSource, "the achievements tag is withdrawn too")

	unhashed := writes[3]
	require.NotNil(t, unhashed)
	assert.Contains(t, tagStrings(unhashed.MediaTags), achievementsTag, "a file not on disk matches by title")

	hack := writes[4]
	require.NotNil(t, hack)
	assert.Contains(t, tagStrings(hack.MediaTags),
		string(tags.TagTypeUnlicensed)+":"+string(tags.TagUnlicensedHack))

	miss := writes[5]
	require.NotNil(t, miss)
	assert.Empty(t, propMap(miss.MediaProps)[pt(tags.TagPropertyRetroAchievementsID)],
		"a subset is not matched by title")
	assert.Equal(t, ScraperID, miss.TagSource, "a miss withdraws the tags an earlier match claimed")
	assert.ElementsMatch(t, []string{
		pt(tags.TagPropertyRetroAchievementsID),
		pt(tags.TagPropertyRetroAchievementsCount), pt(tags.TagPropertyRetroAchievementsPoints),
	}, miss.DropMediaProps, "a miss withdraws what an earlier match stored")
	assert.Equal(t, config.ImagePath(ImageDir)+"/", miss.DropOwnArt, "a miss withdraws its earlier art")

	assert.Len(t, h.srv.calls("/API/API_GetGameList.php"), 1)
	assert.Len(t, h.srv.calls("/API/API_GetGame.php"), 3, "game details are read once per game")
}

func TestScrapeReusesCachedListForAWeek(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.lists["7"] = `[{"Title": "Zelda", "ID": 1447, "NumAchievements": 1}]`
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Zelda.nes")}}
	h.scrape(t, db, nil, scraper.ScrapeOptions{Force: true})
	h.scrape(t, db, nil, scraper.ScrapeOptions{})
	assert.Len(t, h.srv.calls("/API/API_GetGameList.php"), 1, "a fresh stored list is reused")

	h.scrape(t, db, nil, scraper.ScrapeOptions{Force: true})
	assert.Len(t, h.srv.calls("/API/API_GetGameList.php"), 2, "a forced run fetches the list again")

	h.clock.Advance(8 * 24 * time.Hour)
	h.srv.mu.Lock()
	h.srv.status["/API/API_GetGameList.php"] = http.StatusBadGateway
	h.srv.mu.Unlock()
	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr, "a failed refresh falls back to the stored list")
	assert.Equal(t, 1, last.Matched)
	assert.Len(t, h.srv.calls("/API/API_GetGameList.php"), 3)
}

func TestScrapeRefusedKeyStopsRun(t *testing.T) {
	h := newHarness(t)
	h.login = &Login{Username: "player", Key: "wrong-key-value-123"}
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Zelda.nes")}}
	ClearStatus()
	t.Cleanup(ClearStatus)

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, ErrBadLogin)
	assert.NotContains(t, last.FatalErr.Error(), "wrong-key-value-123")
	assert.Empty(t, db.writes)
	st, ok := LastStatus()
	require.True(t, ok)
	assert.NotEmpty(t, st.Error)
	assert.NotContains(t, st.Error, "wrong-key-value-123")

	h.login = &Login{Username: "player", Key: testKey}
	h.srv.lists["7"] = `[]`
	last = h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	st, ok = LastStatus()
	require.True(t, ok)
	assert.Empty(t, st.Error, "a working key clears the error")
}

func TestScrapeRateLimitStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.lists["7"] = `[{"Title": "Zelda", "ID": 1447}]`
	h.srv.status["/API/API_GetGame.php"] = http.StatusTooManyRequests
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Zelda.nes"), row(2, "Zelda (Europe).nes")}}

	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, h.scraper().Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	// Each Retry-After wait runs on the fake clock.
	for range maxRetries {
		require.NoError(t, h.clock.BlockUntilContext(t.Context(), 1))
		h.clock.Advance(maxRetryWait)
	}
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.True(t, last.Done)
	require.ErrorIs(t, last.FatalErr, ErrRateLimited)
	assert.Equal(t, 1, last.Processed, "the run stops at the first refused row")
	assert.Len(t, h.srv.calls("/API/API_GetGame.php"), maxRetries+1, "a refused request is retried")
	for _, w := range db.byMedia() {
		assert.Empty(t, w.Sentinel, "a rate-limited row stays pending")
	}
}

func TestScrapeNeedsLogin(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login = &Login{}
	err := h.scraper().Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrNoLogin)
}

func TestScrapeRefusesPublicHTTPServer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := newScraper(&deps{clock: h.clock, baseURL: "http://retroachievements.example", login: h.login})
	err := s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrInsecureServer)
}

func TestScrapeUsesSavedLogin(t *testing.T) {
	h := newHarness(t)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		h.url: {Username: "player", Password: testKey},
	})
	t.Cleanup(func() { config.SetAuthCfgForTesting(nil) })
	h.srv.lists["7"] = `[{"Title": "Zelda", "ID": 1447}]`
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Zelda.nes")}}
	hashing := true
	s := newScraper(&deps{
		clock: h.clock, baseURL: h.url, imagesURL: h.url, dir: mediaDir, cacheDir: cacheDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil }, hashing: &hashing,
	})
	updates := make(chan scraper.ScrapeUpdate, 64)
	require.NoError(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
}

func TestScrapeSkipImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperRetroAchievementsMedia([]string{config.ScraperMediaBoxart})
	h.srv.lists["7"] = `[{"Title": "Super Mario Bros.", "ID": 1446}]`
	h.srv.games["1446"] = marioGame
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros..nes")}}
	h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	assert.Empty(t, h.srv.calls("/Images/"))
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.True(t, w.SkipImages)
}

func TestScrapeFailedImageKeepsEarlierArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperRetroAchievementsMedia([]string{
		config.ScraperMediaBoxart, config.ScraperMediaScreenshot,
		config.ScraperMediaTitleshot,
	})
	h.srv.lists["7"] = `[{"Title": "Super Mario Bros.", "ID": 1446}]`
	h.srv.games["1446"] = marioGame
	h.srv.status["/Images/054321.png"] = http.StatusServiceUnavailable
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros..nes")}}
	h.scrape(t, db, nil, scraper.ScrapeOptions{})
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.NotEmpty(t, propMap(w.MediaProps)[pt(tags.TagPropertyImageBoxart)])
	assert.Empty(t, w.Sentinel, "a row missing a download is fetched again next run")
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt)
	assert.ElementsMatch(t, []string{
		tags.PropertyTypeTag(tags.TagPropertyImageBoxart),
		tags.PropertyTypeTag(tags.TagPropertyImageTitleshot),
	}, w.DropOwnArtTypes, "the screenshot that failed to download keeps its earlier file")
}

func TestScrapeConstrainedPlatformDoesNotHash(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	mario, marioSum := nesROM("mario rom bytes")
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Mario.nes", mario, 0o600))
	h.srv.lists["7"] = `[{"Title": "Something Else", "ID": 1446, "Hashes": ["` + marioSum + `"]}]`
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Mario.nes")}}
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true})
	pl.On("ID").Return("mock").Maybe()
	s := newScraper(&deps{
		clock: h.clock, baseURL: h.url, imagesURL: h.url, dir: mediaDir, cacheDir: cacheDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil }, login: h.login,
	})
	updates := make(chan scraper.ScrapeUpdate, 64)
	require.NoError(t, s.Scrape(t.Context(), h.cfg, pl, h.fs, &database.Database{MediaDB: db},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 0, last.Matched, "without hashing the file only matches by title")
}

func TestScrapeSkipsUnsupportedSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{systems: []string{"NotARetroAchievementsSystem"}}
	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 0, last.TotalSteps)
	assert.Empty(t, h.srv.calls("/API/"))
}

func TestSupportedSystemsSorted(t *testing.T) {
	t.Parallel()
	ids := SupportedSystems()
	require.NotEmpty(t, ids)
	for i := 1; i < len(ids); i++ {
		assert.Less(t, ids[i-1], ids[i])
	}
	for _, id := range ids {
		_, err := systemdefs.GetSystem(id)
		assert.NoError(t, err, id)
	}
}

func TestScrapeMatchDropsOnlyCheckedKinds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// The media list no longer asks for title or in-game shots.
	h.cfg.SetScraperRetroAchievementsMedia([]string{config.ScraperMediaBoxart})
	h.srv.lists["7"] = `[{"Title": "Super Mario Bros.", "ID": 1446}]`
	h.srv.games["1446"] = marioGame
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros..nes")}}
	h.scrape(t, db, nil, scraper.ScrapeOptions{})
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt)
	assert.Equal(t, []string{tags.PropertyTypeTag(tags.TagPropertyImageBoxart)}, w.DropOwnArtTypes,
		"art of kinds no longer asked for is kept")
}

func TestWASM4Console(t *testing.T) {
	t.Parallel()
	assert.Equal(t, console{72, hashWhole}, consoles()[systemdefs.SystemWASM4],
		"rcheevos hashes a WASM-4 cart as the whole file")
}

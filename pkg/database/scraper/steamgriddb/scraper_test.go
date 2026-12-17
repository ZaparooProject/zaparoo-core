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

package steamgriddb

import (
	"bytes"
	"context"
	"fmt"
	goimage "image"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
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
	testKey  = "sgdb-api-key-0123456789abcdef"
	mediaDir = "/images/steamgriddb"
	apiPath  = "/api/v2"
	imgPath  = "/img"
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
	auth  string
}

// fakeServer is the API and the image host on one server.
type fakeServer struct {
	// games are the game replies by path after the base, such as
	// "/games/steam/620".
	games map[string]string
	// searches are the search results by term.
	searches map[string]string
	// assets are the image lists by path after the base, such as
	// "/grids/game/10".
	assets map[string]string
	// status forces a reply code for a path.
	status   map[string]int
	image    []byte
	requests []logged
	mu       syncutil.Mutex
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	return &fakeServer{
		games: map[string]string{}, searches: map[string]string{}, assets: map[string]string{},
		status: map[string]int{}, image: pngBytes(t),
	}
}

func (f *fakeServer) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body)) //nolint:gosec // G705: a test fake's canned JSON
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	f.requests = append(f.requests, logged{path: r.URL.Path, query: r.URL.RawQuery, auth: auth})
	if code := f.status[r.URL.Path]; code != 0 {
		// The reply echoes the key, as a careless server might.
		writeJSON(w, code, `{"success":false,"errors":["refused `+auth+`"]}`)
		return
	}
	p := r.URL.Path
	if strings.HasPrefix(p, imgPath+"/") {
		_, _ = w.Write(f.image)
		return
	}
	if !strings.HasPrefix(p, apiPath+"/") {
		http.NotFound(w, r)
		return
	}
	if auth != "Bearer "+testKey {
		writeJSON(w, http.StatusUnauthorized, `{"success":false,"errors":["Invalid API key"]}`)
		return
	}
	rel := strings.TrimPrefix(p, apiPath)
	switch {
	case strings.HasPrefix(rel, "/search/autocomplete/"):
		body, ok := f.searches[strings.TrimPrefix(rel, "/search/autocomplete/")]
		if !ok {
			body = "[]"
		}
		writeJSON(w, http.StatusOK, `{"success":true,"data":`+body+`}`)
	case strings.HasPrefix(rel, "/games/"):
		body, ok := f.games[rel]
		if !ok {
			writeJSON(w, http.StatusNotFound, `{"success":false,"errors":["Game not found"]}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"success":true,"data":`+body+`}`)
	default:
		body, ok := f.assets[rel]
		if !ok {
			writeJSON(w, http.StatusNotFound, `{"success":false,"errors":["Game not found"]}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"success":true,"data":`+body+`}`)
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
	props      map[int64][]database.MediaProperty
	titleProps map[int64][]database.MediaProperty
	tags       map[int64][]database.TagInfo
	names      map[int64]string
	media      []database.MediaWithFullPath
	writes     []database.ScrapeWriteTarget
	systems    []string
	mu         syncutil.Mutex
}

func (db *fakeDB) IndexedSystems() ([]string, error) {
	if db.systems != nil {
		return db.systems, nil
	}
	return []string{systemdefs.SystemPC}, nil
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
		DBID: id, MediaTitleDBID: id + 100, Path: p, SystemID: systemdefs.SystemPC, TitleSlug: slugOf(name),
	})
	db.names[id+100] = name
}

type harness struct {
	srv   *fakeServer
	fs    afero.Fs
	cfg   *config.Instance
	clock *clockwork.FakeClock
	key   *string
	url   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	key := testKey
	return &harness{
		srv: srv, fs: afero.NewMemMapFs(), cfg: cfg, url: ts.URL, key: &key,
		clock: clockwork.NewFakeClockAt(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
	}
}

func (h *harness) deps() *deps {
	return &deps{
		clock: h.clock, baseURL: h.url + apiPath, imagesURL: h.url + imgPath, dir: mediaDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil }, key: h.key,
	}
}

func (h *harness) start(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) <-chan scraper.ScrapeUpdate {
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

func (h *harness) scrape(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) scraper.ScrapeUpdate {
	t.Helper()
	last, all := drain(t, h.start(t, db, opts))
	requireNoKeyInUpdates(t, all)
	return last
}

func slugOf(name string) string {
	return slugs.Slugify(slugs.MediaTypeGame, filetitle.Parse(name, false, slugs.MediaTypeGame))
}

func propMap(props []database.MediaProperty) map[string]string {
	out := map[string]string{}
	for _, p := range props {
		out[p.TypeTag] = p.Text
	}
	return out
}

func pt(v tags.TagValue) string { return tags.PropertyTypeTag(v) }

func prop(v tags.TagValue, text string) database.MediaProperty {
	return database.MediaProperty{TypeTag: pt(v), Text: text}
}

// imageEntry is one image in a list reply on the fake image host.
func imageEntry(h *harness, id, score, width, height int, mime, extra string) string {
	return fmt.Sprintf(`{"id":%d,"score":%d,"width":%d,"height":%d,"mime":%q,"url":%q,`+
		`"nsfw":false,"humor":false,"epilepsy":false,"style":"alternate"%s}`,
		id, score, width, height, mime, fmt.Sprintf("%s%s/grid/%d.png", h.url, imgPath, id), extra)
}

func gameJSON(id int, name string, released int64) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"types":["steam"],"verified":true,"release_date":%d}`, id, name, released)
}

func unixYear(year int) int64 {
	return time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC).Unix()
}

func requireNoKeyInUpdates(t *testing.T, updates []scraper.ScrapeUpdate) {
	t.Helper()
	for _, u := range updates {
		for _, err := range []error{u.Err, u.FatalErr} {
			if err != nil {
				assert.NotContains(t, err.Error(), testKey)
			}
		}
	}
}

// requireNoKey checks no stored value carries the key and no request to the
// image host carried it.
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
	for _, r := range h.srv.calls(imgPath + "/") {
		assert.Empty(t, r.auth, "the key is never sent to the image host")
		assert.NotContains(t, r.query, testKey)
	}
}

// fullArt gives a game one image of each kind.
func fullArt(h *harness, gameID int) {
	base := gameID * 100
	h.srv.assets[fmt.Sprintf("/grids/game/%d", gameID)] = "[" +
		imageEntry(h, base+1, 1, 600, 900, "image/png", "") + "," +
		imageEntry(h, base+2, 1, 920, 430, "image/png", "") + "]"
	h.srv.assets[fmt.Sprintf("/heroes/game/%d", gameID)] = "[" +
		imageEntry(h, base+3, 1, 1920, 620, "image/png", "") + "]"
	h.srv.assets[fmt.Sprintf("/logos/game/%d", gameID)] = "[" +
		imageEntry(h, base+4, 1, 800, 300, "image/png", "") + "]"
}

func TestScrapeMatchLadder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaWheel})
	db := &fakeDB{
		props:      map[int64][]database.MediaProperty{},
		titleProps: map[int64][]database.MediaProperty{},
		tags:       map[int64][]database.TagInfo{},
	}
	// 1: a Steam launcher row, by its app ID.
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", unixYear(2011))
	// 2: the same app again, looked up once.
	db.add(2, "steam://620/Portal 2", "Portal 2")
	// 3: a Steam app ID another scraper stored on the file.
	db.add(3, "/roms/pc/Half-Life.zip", "Half-Life")
	db.props[3] = []database.MediaProperty{prop(tags.TagPropertySteamID, "70")}
	h.srv.games["/games/steam/70"] = gameJSON(11, "Half-Life", unixYear(1998))
	// 4: a Steam app ID stored on the title.
	db.add(4, "/roms/pc/Braid.zip", "Braid")
	db.titleProps[104] = []database.MediaProperty{prop(tags.TagPropertySteamID, "26800")}
	h.srv.games["/games/steam/26800"] = gameJSON(12, "Braid", unixYear(2009))
	// 5: a SteamGridDB ID, after a Steam ID the server does not know.
	db.add(5, "/roms/pc/Quake.zip", "Quake")
	db.props[5] = []database.MediaProperty{
		prop(tags.TagPropertySteamID, "999999"), prop(tags.TagPropertySteamGridDBID, " 13 "),
	}
	h.srv.games["/games/id/13"] = gameJSON(13, "Quake", unixYear(1996))
	// 6: by exact title; a longer name is not a match.
	db.add(6, "/roms/pc/Celeste.zip", "Celeste")
	h.srv.searches["Celeste"] = `[` + gameJSON(99, "Celeste Classic", 0) + `,` + gameJSON(14, "Celeste", 0) + `]`
	// 7 and 8: two games share a title; the row's year picks one.
	db.add(7, "/roms/pc/Doom (2016).zip", "Doom")
	db.tags[7] = []database.TagInfo{{Type: string(tags.TagTypeYear), Tag: "2016"}}
	db.add(8, "/roms/pc/Doom.zip", "Doom")
	h.srv.searches["Doom"] = `[` + gameJSON(15, "DOOM", unixYear(1993)) + `,` +
		gameJSON(16, "DOOM", unixYear(2016)) + `]`
	// 9: nothing found.
	db.add(9, "/roms/pc/Unknown Thing.zip", "Unknown Thing")
	// 10: a BIOS dump is not searched for, though a game has its name.
	db.add(10, "/roms/pc/[BIOS] Atari Lynx (USA, Europe).lnx", "Atari Lynx")
	db.tags[10] = []database.TagInfo{{Type: string(tags.TagTypeDump), Tag: string(tags.TagDumpBIOS)}}
	h.srv.searches["Atari Lynx"] = `[` + gameJSON(17, "Atari Lynx", unixYear(1989)) + `]`
	for _, id := range []int{10, 11, 12, 13, 14, 16, 17} {
		fullArt(h, id)
	}

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 10, last.Processed)
	assert.Equal(t, 7, last.Matched)
	assert.Equal(t, 3, last.Skipped)

	writes := db.byMedia()
	requireNoKey(t, h, writes)
	wheels := map[int64]string{}
	for id, w := range writes {
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel, "row %d is marked done", id)
		assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt,
			"row %d withdraws its earlier art, matched or not", id)
		assert.Empty(t, w.TitleProps, "only images are written")
		wheels[id] = propMap(w.MediaProps)[pt(tags.TagPropertyImageWheel)]
	}
	want := map[int64]int{1: 10, 2: 10, 3: 11, 4: 12, 5: 13, 6: 14, 7: 16}
	for row, game := range want {
		assert.Contains(t, wheels[row], fmt.Sprintf("/%s/%d/wheel-%d04-", systemdefs.SystemPC, game, game), row)
	}
	assert.Empty(t, wheels[8], "a shared title without a year is skipped")
	assert.Empty(t, wheels[9])
	assert.Empty(t, wheels[10], "a BIOS dump gets no game's images")
	assert.Empty(t, h.srv.calls(apiPath+"/search/autocomplete/Atari"), "a BIOS dump sends no search")

	assert.Len(t, h.srv.calls(apiPath+"/games/steam/620"), 1, "a game is looked up once per run")
	assert.Len(t, h.srv.calls(apiPath+"/search/autocomplete/Doom"), 1, "a search is sent once per run")
	assert.Len(t, h.srv.calls(apiPath+"/logos/game/10"), 1, "a game's images are listed once per run")
	assert.Empty(t, h.srv.calls(apiPath+"/grids/"), "only the endpoints a wanted kind needs are asked")
	assert.Empty(t, h.srv.calls(apiPath+"/heroes/"))
	assert.Empty(t, h.srv.calls(apiPath+"/search/autocomplete/Portal"), "an ID match sends no search")
}

// The only game with a row's title is still not the row's game when both
// carry a year and the years differ: SteamGridDB has one entry per title
// across every platform, so a 1991 Gamate cartridge would otherwise take the
// art of a 2001 PC game that shares its name.
func TestScrapeTitleMatchRefusesOtherYear(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaWheel})
	db := &fakeDB{
		props:      map[int64][]database.MediaProperty{},
		titleProps: map[int64][]database.MediaProperty{},
		tags:       map[int64][]database.TagInfo{},
	}
	year := func(y string) []database.TagInfo { return []database.TagInfo{{Type: string(tags.TagTypeYear), Tag: y}} }
	// 1: the years differ, so the one game with the title is not this row's.
	db.add(1, "/roms/pc/Marauder (1991).zip", "Marauder")
	db.tags[1] = year("1991")
	h.srv.searches["Marauder"] = `[` + gameJSON(20, "Marauder", unixYear(2001)) + `]`
	// 2: the years agree.
	db.add(2, "/roms/pc/Robin Hood (1994).zip", "Robin Hood")
	db.tags[2] = year("1994")
	h.srv.searches["Robin Hood"] = `[` + gameJSON(21, "Robin Hood", unixYear(1994)) + `]`
	// 3: the row has no year, so the title alone decides.
	db.add(3, "/roms/pc/Vindicators.zip", "Vindicators")
	h.srv.searches["Vindicators"] = `[` + gameJSON(22, "Vindicators", unixYear(1990)) + `]`
	// 4: the server has no year, so the title alone decides.
	db.add(4, "/roms/pc/Gauntlet (1985).zip", "Gauntlet")
	db.tags[4] = year("1985")
	h.srv.searches["Gauntlet"] = `[` + gameJSON(23, "Gauntlet", 0) + `]`
	for _, id := range []int{20, 21, 22, 23} {
		fullArt(h, id)
	}

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 4, last.Processed)
	assert.Equal(t, 3, last.Matched)
	assert.Equal(t, 1, last.Skipped)

	wheels := map[int64]string{}
	for id, w := range db.byMedia() {
		wheels[id] = propMap(w.MediaProps)[pt(tags.TagPropertyImageWheel)]
	}
	assert.Empty(t, wheels[1], "a game from another year is not the row's game")
	for row, game := range map[int64]int{2: 21, 3: 22, 4: 23} {
		assert.Contains(t, wheels[row], fmt.Sprintf("/%s/%d/wheel-%d04-", systemdefs.SystemPC, game, game), row)
	}
}

func TestScrapePicksBestStaticSafeImage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	offHost := `{"id":7,"score":99,"width":600,"height":900,"mime":"image/png","url":"https://elsewhere.example/a.png"}`
	h.srv.assets["/grids/game/10"] = "[" +
		imageEntry(h, 1, 5, 600, 900, "image/png", "") + "," +
		imageEntry(h, 2, 50, 600, 900, "image/png", `,"nsfw":true`) + "," +
		imageEntry(h, 3, 40, 600, 900, "image/png", `,"humor":"1"`) + "," +
		imageEntry(h, 4, 30, 600, 900, "image/png", `,"epilepsy":"yes"`) + "," +
		imageEntry(h, 5, 20, 600, 900, "image/gif", "") + "," +
		imageEntry(h, 6, 8, 600, 900, "image/jpeg", "") + "," +
		imageEntry(h, 8, 8, 600, 900, "image/png", "") + "," +
		imageEntry(h, 9, 60, 342, 482, "image/png", "") + "," +
		offHost + "," +
		imageEntry(h, 10, 3, 920, 430, "image/webp", "") + "]"
	h.srv.assets["/heroes/game/10"] = "[]"
	h.srv.assets["/logos/game/10"] = "[" + imageEntry(h, 11, 0, 400, 100, "image/png", "") + "]"

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	requireNoKey(t, h, db.byMedia())
	props := propMap(w.MediaProps)
	assert.Contains(t, props[pt(tags.TagPropertyImagePoster)], "/poster-6-",
		"the highest score wins, the lowest ID on a tie; flagged, animated and off-host images are left out")
	assert.Contains(t, props[pt(tags.TagPropertyImageBanner)], "/banner-10-")
	assert.Contains(t, props[pt(tags.TagPropertyImageWheel)], "/wheel-11-")
	assert.NotContains(t, props, pt(tags.TagPropertyImageFanart), "no hero, no fanart")
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel)
	assert.True(t, strings.HasPrefix(props[pt(tags.TagPropertyImagePoster)], config.ImagePath(ImageDir+"/")))

	grids := h.srv.calls(apiPath + "/grids/game/10")
	require.Len(t, grids, 1, "grids are asked once for both sizes")
	for _, want := range []string{
		"types=static", "nsfw=false", "humor=false", "epilepsy=false",
		"dimensions=600x900%2C920x430",
	} {
		assert.Contains(t, grids[0].query, want)
	}
	assert.Len(t, h.srv.calls(imgPath+"/"), 3)

	// A second run reuses the stored files.
	h.scrape(t, db, scraper.ScrapeOptions{})
	assert.Len(t, h.srv.calls(imgPath+"/"), 3, "stored images are not downloaded again")
}

func TestScrapeSquareGridsAndIcons(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaSquare, config.ScraperMediaIcon})
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	h.srv.assets["/grids/game/10"] = "[" +
		imageEntry(h, 1, 50, 600, 900, "image/png", "") + "," +
		imageEntry(h, 2, 5, 512, 512, "image/png", "") + "," +
		imageEntry(h, 3, 9, 1024, 1024, "image/png", "") + "]"
	h.srv.assets["/icons/game/10"] = "[" +
		imageEntry(h, 4, 1, 256, 256, "image/vnd.microsoft.icon", "") + "," +
		imageEntry(h, 5, 0, 256, 256, "image/png", "") + "]"

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	props := propMap(w.MediaProps)
	assert.Contains(t, props[pt(tags.TagPropertyImageSquare)], "/square-3-", "either square size, best score first")
	assert.Contains(t, props[pt(tags.TagPropertyImageIcon)], "/icon-5-", "an .ico icon is not a static image type")
	assert.NotContains(t, props, pt(tags.TagPropertyImagePoster), "posters are not wanted")

	grids := h.srv.calls(apiPath + "/grids/game/10")
	require.Len(t, grids, 1)
	assert.Contains(t, grids[0].query, "dimensions=1024x1024%2C512x512", "only the wanted grid sizes are asked")
}

func TestScrapeFillMissing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	fullArt(h, 10)
	last := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.True(t, w.FillMissing)
	assert.Len(t, w.MediaProps, 4)
}

func TestScrapeNothingWanted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaBoxart})
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 0, last.TotalSteps)
	assert.Empty(t, h.srv.calls("/"))
}

func TestScrapeRefusedKeyStopsRun(t *testing.T) {
	h := newHarness(t)
	wrong := "wrong-key-value-123"
	h.key = &wrong
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	db.add(2, "steam://70/Half-Life", "Half-Life")
	ClearStatus()
	t.Cleanup(ClearStatus)

	last, all := drain(t, h.start(t, db, scraper.ScrapeOptions{}))
	require.ErrorIs(t, last.FatalErr, ErrBadLogin)
	for _, u := range all {
		for _, err := range []error{u.Err, u.FatalErr} {
			if err != nil {
				assert.NotContains(t, err.Error(), wrong)
			}
		}
	}
	assert.Equal(t, 1, last.Processed, "the run stops at the first refused request")
	for _, w := range db.byMedia() {
		assert.Empty(t, w.Sentinel, "a refused row stays pending")
	}
	st, ok := LastStatus()
	require.True(t, ok)
	assert.NotEmpty(t, st.Error)
	assert.NotContains(t, st.Error, wrong)

	right := testKey
	h.key = &right
	h.srv.set(func() { h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0) })
	last = h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	st, ok = LastStatus()
	require.True(t, ok)
	assert.Empty(t, st.Error, "a working key clears the error")
	assert.Equal(t, strings.TrimRight(h.url+apiPath, "/"), st.BaseURL)
}

func TestScrapeRateLimitStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.status[apiPath+"/games/steam/620"] = http.StatusTooManyRequests
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	db.add(2, "steam://70/Half-Life", "Half-Life")

	updates := h.start(t, db, scraper.ScrapeOptions{})
	// Each Retry-After wait runs on the fake clock.
	for range maxRetries {
		require.NoError(t, h.clock.BlockUntilContext(t.Context(), 1))
		h.clock.Advance(maxRetryWait)
	}
	last, all := drain(t, updates)
	requireNoKeyInUpdates(t, all)
	require.ErrorIs(t, last.FatalErr, ErrRateLimited)
	assert.Equal(t, 1, last.Processed, "the run stops at the first refused row")
	assert.Len(t, h.srv.calls(apiPath+"/games/steam/620"), maxRetries+1, "a refused request is retried")
	assert.Empty(t, h.srv.calls(apiPath+"/games/steam/70"))
	for _, w := range db.byMedia() {
		assert.Empty(t, w.Sentinel, "a rate-limited row stays pending")
	}
}

func TestScrapeServerErrorLeavesRowPending(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	db.add(2, "steam://70/Half-Life", "Half-Life")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	h.srv.games["/games/steam/70"] = gameJSON(11, "Half-Life", 0)
	h.srv.status[apiPath+"/grids/game/10"] = http.StatusBadGateway
	fullArt(h, 11)

	last, all := drain(t, h.start(t, db, scraper.ScrapeOptions{}))
	requireNoKeyInUpdates(t, all)
	require.NoError(t, last.FatalErr, "a server failure for one game does not end the run")
	assert.Equal(t, 2, last.Processed)
	var rowErr error
	for _, u := range all {
		if u.Err != nil {
			rowErr = u.Err
		}
	}
	require.ErrorIs(t, rowErr, ErrBusy)
	writes := db.byMedia()
	assert.Nil(t, writes[1], "a failed row is left for the next run")
	require.NotNil(t, writes[2])
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), writes[2].Sentinel)
}

func TestScrapeBrokenImageKeepsOthers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	fullArt(h, 10)
	// The poster's file is gone from the image host.
	h.srv.status[imgPath+"/grid/1001.png"] = http.StatusNotFound
	h.srv.status[imgPath+"/grid/1003.png"] = http.StatusServiceUnavailable

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	props := propMap(w.MediaProps)
	assert.NotContains(t, props, pt(tags.TagPropertyImagePoster))
	assert.NotContains(t, props, pt(tags.TagPropertyImageFanart))
	assert.Contains(t, props, pt(tags.TagPropertyImageBanner))
	assert.Contains(t, props, pt(tags.TagPropertyImageWheel))
	assert.Empty(t, w.Sentinel, "a row missing a download is fetched again next run")
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt)
	assert.ElementsMatch(t, []string{
		tags.PropertyTypeTag(tags.TagPropertyImagePoster),
		tags.PropertyTypeTag(tags.TagPropertyImageBanner),
		tags.PropertyTypeTag(tags.TagPropertyImageWheel),
	}, w.DropOwnArtTypes,
		"the fanart that failed to download keeps its earlier file; the poster gone from the server does not")
}

func TestScrapeMissRemovesEarlierArtFiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{props: map[int64][]database.MediaProperty{}}
	db.add(1, "/roms/pc/Unknown Thing.zip", "Unknown Thing")
	old := filepath.Join(mediaDir, systemdefs.SystemPC, "5", "wheel-1-1280.png")
	require.NoError(t, afero.WriteFile(h.fs, old, []byte("old wheel"), 0o600))
	db.props[1] = []database.MediaProperty{
		prop(tags.TagPropertyImageWheel, config.ImagePath(ImageDir+"/"+systemdefs.SystemPC+"/5/wheel-1-1280.png")),
	}

	last := h.scrape(t, db, scraper.ScrapeOptions{Force: true})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt)
	_, err := h.fs.Stat(old)
	require.ErrorIs(t, err, os.ErrNotExist, "the dropped art's file is cleaned up")
}

func TestScrapeNeedsKey(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	empty := ""
	h.key = &empty
	err := newScraper(h.deps()).Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrNoLogin)
}

func TestScrapeRefusesPublicHTTPServer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	d := h.deps()
	d.baseURL = "http://steamgriddb.example/api/v2"
	err := newScraper(d).Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrInsecureServer)
}

func TestScrapeRefusesSkipImagesAndForcedFill(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, opts := range []scraper.ScrapeOptions{{SkipImages: true}, {FillMissing: true, Force: true}} {
		err := newScraper(h.deps()).Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
			opts, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
		require.Error(t, err)
	}
	assert.False(t, newScraper(h.deps()).SupportsSkipImages)
	assert.True(t, newScraper(h.deps()).SupportsFillMissing)
}

func TestScrapeUsesSavedKey(t *testing.T) {
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBBaseURL(h.url + apiPath)
	h.cfg.SetScraperSteamGridDBImagesURL(h.url + imgPath)
	t.Cleanup(func() { config.SetAuthCfgForTesting(nil) })
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	fullArt(h, 10)
	run := func() (scraper.ScrapeUpdate, error) {
		s := newScraper(&deps{
			clock: h.clock, dir: mediaDir, freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
		})
		updates := make(chan scraper.ScrapeUpdate, 64)
		err := s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db},
			scraper.ScrapeOptions{Force: true}, platforms.ScraperCustomOptions{}, updates)
		if err != nil {
			return scraper.ScrapeUpdate{}, err //nolint:wrapcheck // the test checks the scraper's own error
		}
		last, _ := drain(t, updates)
		return last, nil
	}

	// A bearer token saved for the host is some other client's, not the key.
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{h.url: {Bearer: testKey}})
	_, err := run()
	require.ErrorIs(t, err, ErrNoLogin)

	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{h.url + apiPath: {Password: testKey}})
	last, err := run()
	require.NoError(t, err)
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
}

func TestScrapeScopeSkipsUnsupportedSystem(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := &fakeDB{systems: []string{"NotASystem"}}
	for _, opts := range []scraper.ScrapeOptions{
		{},
		{Scope: &database.ScrapeScope{SystemID: "NotASystem"}},
	} {
		last := h.scrape(t, db, opts)
		require.NoError(t, last.FatalErr)
		assert.Equal(t, 0, last.TotalSteps)
	}
	assert.Empty(t, h.srv.calls(apiPath+"/"))
}

func TestSupportedSystems(t *testing.T) {
	t.Parallel()
	ids := SupportedSystems()
	require.NotEmpty(t, ids)
	assert.Contains(t, ids, systemdefs.SystemPC)
	assert.Contains(t, ids, systemdefs.SystemNES)
	for i := 1; i < len(ids); i++ {
		assert.Less(t, ids[i-1], ids[i])
	}
	for _, id := range ids {
		s, err := systemdefs.GetSystem(id)
		require.NoError(t, err, id)
		assert.Equal(t, slugs.MediaTypeGame, s.GetMediaType(), id)
	}
	assert.Less(t, len(ids), len(systemdefs.AllSystems()), "non-game systems are left out")
}

func TestSteamAppID(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int64(620), steamAppID("steam://620/Portal 2"))
	assert.Equal(t, int64(620), steamAppID("STEAM://620/Portal%202"))
	assert.Zero(t, steamAppID("steam://abc/Name"))
	assert.Zero(t, steamAppID("steam://-5/Name"))
	assert.Zero(t, steamAppID("/roms/pc/steam://620"))
	assert.Zero(t, steamAppID("kodi-movie://620/Name"))
	assert.Zero(t, parseID("123456789012345678901"))
	assert.Equal(t, int64(42), parseID(" 42 "))
}

func TestReadTags(t *testing.T) {
	t.Parallel()
	year := func(y string) database.TagInfo { return database.TagInfo{Type: string(tags.TagTypeYear), Tag: y} }
	bios := database.TagInfo{Type: string(tags.TagTypeDump), Tag: string(tags.TagDumpBIOS)}

	y, b := readTags([]database.TagInfo{year("1991"), year("1991"), year("junk"), year("-4")})
	assert.Equal(t, 1991, y)
	assert.False(t, b)

	y, b = readTags([]database.TagInfo{year("1991"), year("1992"), year("1991"), bios})
	assert.Zero(t, y, "two years pick neither")
	assert.True(t, b)

	y, b = readTags([]database.TagInfo{{Type: string(tags.TagTypeDump), Tag: "verified"}})
	assert.Zero(t, y)
	assert.False(t, b)
}

func TestScrapeStoredSteamIDAfterLauncherMiss(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaWheel})
	db := &fakeDB{props: map[int64][]database.MediaProperty{}}
	// The launcher's app ID is unknown to the server; the stored one is not.
	db.add(1, "steam://999999/Half-Life", "Half-Life")
	db.props[1] = []database.MediaProperty{prop(tags.TagPropertySteamID, "70")}
	h.srv.games["/games/steam/70"] = gameJSON(11, "Half-Life", unixYear(1998))
	fullArt(h, 11)

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Contains(t, propMap(w.MediaProps)[pt(tags.TagPropertyImageWheel)], "/11/wheel-1104-")
	assert.Len(t, h.srv.calls(apiPath+"/games/steam/999999"), 1)
	assert.Empty(t, h.srv.calls(apiPath+"/search/autocomplete/"), "an ID match sends no search")
}

func TestScrapeMatchDropsOnlyCheckedKinds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// The media list no longer asks for posters, banners or fanart.
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaWheel})
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	fullArt(h, 10)

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Equal(t, config.ImagePath(ImageDir)+"/", w.DropOwnArt)
	assert.Equal(t, []string{tags.PropertyTypeTag(tags.TagPropertyImageWheel)}, w.DropOwnArtTypes,
		"art of kinds no longer asked for is kept")
}

func TestScrapeAnimatedFileKeepsEarlierArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.SetScraperSteamGridDBMedia([]string{config.ScraperMediaWheel})
	// The list says PNG; the file is a GIF.
	var buf bytes.Buffer
	require.NoError(t, gif.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 3)), nil))
	h.srv.image = buf.Bytes()
	db := &fakeDB{}
	db.add(1, "steam://620/Portal 2", "Portal 2")
	h.srv.games["/games/steam/620"] = gameJSON(10, "Portal 2", 0)
	fullArt(h, 10)

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Empty(t, propMap(w.MediaProps)[pt(tags.TagPropertyImageWheel)], "a GIF is not stored")
	assert.Empty(t, w.DropOwnArtTypes, "the earlier wheel stays")
}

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

package screenscraper

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	nesID    = 3
	mediaDir = "/images/screenscraper"
)

// pngBody is a body the sniffer takes for a PNG.
var pngBody = "\x89PNG\r\n\x1a\n" + strings.Repeat("p", 120)

type fakeMedia struct {
	typ, region, md5, body string
}

type fakeGame struct {
	id, name, romRegions string
	medias               []fakeMedia
	system               int
}

// fakeSS is a ScreenScraper server. It echoes every credential back in its
// replies and media links, as the real one does.
type fakeSS struct {
	games    map[string]*fakeGame
	byRom    map[string]string // romnom -> game ID; the request must carry its CRC
	romCRC   map[string]string
	bySerial map[string]string
	search   map[string][]string
	// status forces a status code per endpoint.
	status   map[string]int
	user     map[string]string
	userBody string
	base     string
	requests []url.Values
	mu       syncutil.Mutex
}

func newFakeSS() *fakeSS {
	return &fakeSS{
		games: map[string]*fakeGame{}, byRom: map[string]string{}, romCRC: map[string]string{},
		bySerial: map[string]string{}, search: map[string][]string{}, status: map[string]int{},
		user: map[string]string{
			"id": testUser, "niveau": "1", "maxthreads": "1", "maxrequestspermin": "60000",
			"maxrequestsperday": "20000", "requeststoday": "5", "requestskotoday": "0",
			"maxrequestskoperday": "2000",
		},
	}
}

func (f *fakeSS) add(g *fakeGame) {
	if g.system == 0 {
		g.system = nesID
	}
	f.games[g.id] = g
}

func (f *fakeSS) gameJSON(g *fakeGame, echo url.Values) map[string]any {
	medias := make([]map[string]string, 0, len(g.medias))
	for _, m := range g.medias {
		link := url.Values{}
		for k, v := range echo {
			link[k] = v
		}
		link.Set("systemeid", strconv.Itoa(g.system))
		link.Set("jeuid", g.id)
		link.Set("media", m.typ+"("+m.region+")")
		medias = append(medias, map[string]string{
			"type": m.typ, "region": m.region, "md5": m.md5, "format": "png",
			"url": f.base + "/mediaJeu.php?" + link.Encode(),
		})
	}
	out := map[string]any{
		"id": g.id, "noms": []map[string]string{{"region": "wor", "text": g.name}},
		"systeme":  map[string]string{"id": strconv.Itoa(g.system)},
		"rotation": 0, "medias": medias,
		"synopsis": []map[string]string{{"langue": "en", "text": g.name + " synopsis"}},
	}
	if g.romRegions != "" {
		out["rom"] = map[string]string{"romregions": g.romRegions}
	}
	return out
}

func (f *fakeSS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	endpoint := path.Base(r.URL.Path)
	f.mu.Lock()
	defer f.mu.Unlock()
	logged := url.Values{"endpoint": {endpoint}}
	for k, v := range q {
		logged[k] = v
	}
	f.requests = append(f.requests, logged)
	if q.Get("devid") != testDevID || q.Get("devpassword") != testDevPassword {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if code := f.status[endpoint]; code != 0 {
		w.WriteHeader(code)
		_, _ = w.Write([]byte("Erreur : " + endpoint)) //nolint:gosec // test fixture
		return
	}
	echo := url.Values{}
	for _, k := range []string{"devid", "devpassword", "ssid", "sspassword", "softname"} {
		if v := q.Get(k); v != "" {
			echo.Set(k, v)
		}
	}
	reply := func(response map[string]any) {
		response["ssuser"] = f.user
		body, _ := json.Marshal(map[string]any{
			"header": map[string]string{"commandRequested": r.URL.String()}, "response": response,
		})
		_, _ = w.Write(body) //nolint:gosec // test fixture
	}
	switch endpoint {
	case "ssuserInfos.php":
		if f.userBody != "" {
			_, _ = w.Write([]byte(f.userBody)) //nolint:gosec // test fixture
			return
		}
		reply(map[string]any{})
	case "jeuInfos.php":
		id := q.Get("gameid")
		switch {
		case id != "":
		case q.Get("serialnum") != "":
			id = f.bySerial[q.Get("serialnum")]
		default:
			name := q.Get("romnom")
			if crc := f.romCRC[name]; crc == "" || q.Get("crc") == crc {
				id = f.byRom[name]
			}
		}
		g := f.games[id]
		if g == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Erreur : Rom/Iso/Dossier non trouvée !"))
			return
		}
		reply(map[string]any{"jeu": f.gameJSON(g, echo)})
	case "jeuRecherche.php":
		var list []map[string]any
		for _, id := range f.search[q.Get("recherche")] {
			list = append(list, f.gameJSON(f.games[id], echo))
		}
		reply(map[string]any{"jeux": list})
	case "mediaJeu.php":
		g := f.games[q.Get("jeuid")]
		if g == nil {
			http.NotFound(w, r)
			return
		}
		for _, m := range g.medias {
			if q.Get("media") == m.typ+"("+m.region+")" {
				_, _ = w.Write([]byte(m.body))
				return
			}
		}
		_, _ = w.Write([]byte("NOMEDIA"))
	default:
		http.NotFound(w, r)
	}
}

// calls returns the logged requests to one endpoint.
func (f *fakeSS) calls(endpoint string) []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []url.Values
	for _, q := range f.requests {
		if q.Get("endpoint") == endpoint {
			out = append(out, q)
		}
	}
	return out
}

func (f *fakeSS) reset() {
	f.mu.Lock()
	f.requests = nil
	f.mu.Unlock()
}

type fakeDB struct {
	database.MediaDBI
	props  map[int64][]database.MediaProperty
	media  []database.MediaWithFullPath
	writes []database.ScrapeWriteTarget
	mu     syncutil.Mutex
}

func (*fakeDB) IndexedSystems() ([]string, error) { return []string{"NES", "NotScreenScraped"}, nil }

func (*fakeDB) FindSystemBySystemID(string) (database.System, error) {
	return database.System{DBID: 7}, nil
}

// GetMediaBySystemID leaves TitleSlug empty, as MediaDB does.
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

func (db *fakeDB) ApplyScrapeResult(_ context.Context, mediaID, titleID int64, write *database.ScrapeWrite) error {
	return db.ApplyScrapeResults(context.Background(), []database.ScrapeWriteTarget{
		{MediaDBID: mediaID, MediaTitleDBID: titleID, Write: write},
	})
}

// PropertyTextsWithPrefix answers from the stored properties and the latest
// write per row, which replaces a row's properties as the database does.
func (db *fakeDB) PropertyTextsWithPrefix(_ context.Context, prefix string) ([]string, error) {
	current := map[int64][]database.MediaProperty{}
	for id, p := range db.props {
		current[id] = p
	}
	for id, w := range db.byMedia() {
		current[id] = append(append([]database.MediaProperty(nil), w.MediaProps...), w.TitleProps...)
	}
	var out []string
	for _, props := range current {
		for _, p := range props {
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
	ss        *fakeSS
	fs        afero.Fs
	cfg       *config.Instance
	freeSpace func(string) (uint64, error)
	url       string
}

func newHarness(t *testing.T, login bool) *harness {
	t.Helper()
	ss := newFakeSS()
	ts := httptest.NewServer(ss)
	t.Cleanup(ts.Close)
	ss.base = ts.URL
	if login {
		t.Cleanup(config.AddAuthEntryForTesting(ts.URL, config.CredentialEntry{
			Username: testUser, Password: testPassword,
		}))
	}
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{
		ss: ss, fs: afero.NewMemMapFs(), cfg: cfg, url: ts.URL,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
	}
}

func (h *harness) scrape(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) scraper.ScrapeUpdate {
	t.Helper()
	s := newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: h.freeSpace, baseURL: h.url, dir: mediaDir,
	})
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db}, opts,
		platforms.ScraperCustomOptions{}, updates))
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.True(t, last.Done)
	return last
}

func prop(v tags.TagValue, text string) database.MediaProperty {
	return database.MediaProperty{TypeTag: tags.PropertyTypeTag(v), Text: text}
}

func slugOf(name string) string {
	return slugs.Slugify(slugs.MediaTypeGame, filetitle.Parse(name, false, slugs.MediaTypeGame))
}

func mediaPath(game, file string) string {
	return config.ImagePath(ImageDir + "/" + strconv.Itoa(nesID) + "/" + game + "/" + file)
}

// requireWriteHasNoSecret checks every stored value of a write.
func requireWriteHasNoSecret(t *testing.T, w *database.ScrapeWrite) {
	t.Helper()
	for _, p := range append(append([]database.MediaProperty(nil), w.MediaProps...), w.TitleProps...) {
		requireNoSecret(t, p.Text)
	}
	for _, tg := range append(append([]database.TagInfo(nil), w.MediaTags...), w.TitleTags...) {
		requireNoSecret(t, tg.Tag+tg.Label)
	}
}

const charlieROM = "charlie rom bytes"

func ladderFixture(h *harness) *fakeDB {
	box := fakeMedia{typ: "box-2D", region: "us", md5: "AAAAAAAAAAAAAAAA0000", body: pngBody}
	h.ss.add(&fakeGame{id: "100", name: "Alpha", medias: []fakeMedia{
		box,
		{typ: "ss", region: "wor", md5: "bb", body: "NOMEDIA"},
		{typ: "sstitle", region: "wor", md5: "cc", body: strings.Repeat("not an image ", 10)},
	}})
	h.ss.add(&fakeGame{id: "200", name: "Bravo"})
	h.ss.add(&fakeGame{id: "300", name: "Charlie", romRegions: "us"})
	h.ss.byRom["Charlie (USA).nes"] = "300"
	sum := binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte(charlieROM)))
	h.ss.romCRC["Charlie (USA).nes"] = strings.ToUpper(hex.EncodeToString(sum))
	h.ss.add(&fakeGame{id: "400", name: "Delta", romRegions: "jp"})
	h.ss.bySerial["SLUS-00001"] = "400"
	h.ss.add(&fakeGame{id: "501", name: "Echo"})
	h.ss.add(&fakeGame{id: "502", name: "Echo", system: 4})
	h.ss.add(&fakeGame{id: "503", name: "Echo II"})
	h.ss.search["Echo"] = []string{"503", "502", "501"}
	h.ss.add(&fakeGame{id: "601", name: "Foxtrot"})
	h.ss.add(&fakeGame{id: "602", name: "Foxtrot"})
	h.ss.search["Foxtrot"] = []string{"601", "602"}

	for name, body := range map[string]string{
		"Alpha (USA).nes": "alpha", "Bravo (USA).nes": "bravo",
		"Charlie (USA).nes": charlieROM, "Delta (Japan).nes": "delta",
	} {
		_ = afero.WriteFile(h.fs, "/roms/NES/"+name, []byte(body), 0o644)
	}
	return &fakeDB{
		media: []database.MediaWithFullPath{
			{DBID: 1, MediaTitleDBID: 11, Path: "/roms/NES/Alpha (USA).nes", TitleSlug: slugOf("Alpha")},
			{DBID: 2, MediaTitleDBID: 12, Path: "/roms/NES/Bravo (USA).nes", TitleSlug: slugOf("Bravo")},
			{DBID: 3, MediaTitleDBID: 13, Path: "/roms/NES/Charlie (USA).nes", TitleSlug: slugOf("Charlie")},
			{DBID: 4, MediaTitleDBID: 14, Path: "/roms/NES/Delta (Japan).nes", TitleSlug: slugOf("Delta")},
			{DBID: 5, MediaTitleDBID: 15, Path: "/roms/NES/Echo (USA).nes", TitleSlug: slugOf("Echo")},
			{DBID: 6, MediaTitleDBID: 16, Path: "/roms/NES/Foxtrot.nes", TitleSlug: slugOf("Foxtrot")},
			{DBID: 7, MediaTitleDBID: 17, Path: "/roms/NES/Gone.nes", TitleSlug: slugOf("Gone"), IsMissing: true},
		},
		props: map[int64][]database.MediaProperty{
			1: {prop(tags.TagPropertyScreenScraperID, "100")},
			2: {prop(tags.TagPropertyScreenScraperID, "999"), prop(tags.TagPropertyXMLGameID, "200")},
			4: {prop(tags.TagPropertyGameID, "SLUS-00001")},
		},
	}
}

func TestScrapeMatchLadder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	last := h.scrape(t, db, scraper.ScrapeOptions{RunID: "r1"})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 6, last.Processed)
	assert.Equal(t, 5, last.Matched)
	assert.Equal(t, 1, last.Skipped)

	writes := db.byMedia()
	require.Len(t, writes, 6)
	for id, w := range writes {
		scrapertest.RequireValidWrite(t, w)
		requireWriteHasNoSecret(t, w)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel, "row %d", id)
		if id == 6 {
			assert.Empty(t, w.TagSource, "a miss must not withdraw what an earlier match wrote")
		} else {
			assert.Equal(t, ScraperID, w.TagSource, "row %d", id)
		}
		assert.Contains(t, w.MediaTags, scraper.RunTagInfo(ScraperID, "r1"), "row %d", id)
	}
	ssID := tags.PropertyTypeTag(tags.TagPropertyScreenScraperID)
	for id, want := range map[int64]string{1: "100", 2: "200", 3: "300", 4: "400", 5: "501"} {
		assert.Equal(t, want, propMap(writes[id].MediaProps)[ssID], "row %d", id)
	}
	assert.NotContains(t, propMap(writes[6].MediaProps), ssID, "two games share the title: no match")

	charlie := propMap(writes[3].MediaProps)
	assert.Equal(t, strings.ToLower(h.ss.romCRC["Charlie (USA).nes"]),
		charlie[tags.PropertyTypeTag(tags.TagPropertyHashCRC32)])
	assert.NotEmpty(t, charlie[tags.PropertyTypeTag(tags.TagPropertyHashMD5)])
	assert.NotEmpty(t, charlie[tags.PropertyTypeTag(tags.TagPropertyHashSHA1)])
	assert.Contains(t, tagStrings(writes[3].MediaTags), "region:us", "a file match sets the file's region")
	assert.NotContains(t, tagStrings(writes[4].MediaTags), "region:jp", "a serial match does not")
	assert.ElementsMatch(t, []string{
		string(tags.TagTypeRegion), string(tags.TagTypeLang), string(tags.TagTypeUnfinished),
		string(tags.TagTypeUnlicensed), string(tags.TagTypeAchievements),
	}, writes[4].KeepMediaTagTypes, "a serial match keeps the file's earlier region, language and flags")

	// Ladder order, one worker: stored ID, then XML ID, then the file, the
	// serial and the title search.
	var steps []string
	for _, q := range h.ss.calls("jeuInfos.php") {
		switch {
		case q.Has("gameid"):
			steps = append(steps, "id:"+q.Get("gameid"))
		case q.Has("serialnum"):
			steps = append(steps, "serial:"+q.Get("serialnum"))
		default:
			steps = append(steps, "file:"+q.Get("romnom"))
		}
		assert.Equal(t, "3", q.Get("systemeid"))
	}
	assert.Equal(t, []string{
		"id:100", "id:999", "id:200", "file:Charlie (USA).nes",
		"file:Delta (Japan).nes", "serial:SLUS-00001",
	}, steps, "files not on disk go straight to the title search")
	searched := make([]string, 0, 2)
	for _, q := range h.ss.calls("jeuRecherche.php") {
		searched = append(searched, q.Get("recherche"))
	}
	assert.Equal(t, []string{"Echo", "Foxtrot"}, searched)
	for _, q := range h.ss.calls("jeuInfos.php") {
		if q.Get("romnom") == "Charlie (USA).nes" {
			assert.Equal(t, h.ss.romCRC["Charlie (USA).nes"], q.Get("crc"), "hashes are sent uppercase")
			assert.Equal(t, strconv.Itoa(len(charlieROM)), q.Get("romtaille"))
			assert.Equal(t, "rom", q.Get("romtype"))
		}
	}
}

func TestScrapeMediaDownloadAndReuse(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	db.media = db.media[:1]
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)

	file := "boxart-aaaaaaaaaaaa-1280.png"
	write := db.byMedia()[1]
	require.NotNil(t, write)
	got := propMap(write.MediaProps)
	assert.Equal(t, mediaPath("100", file), got[tags.PropertyTypeTag(tags.TagPropertyImageBoxart)])
	assert.NotContains(t, got, tags.PropertyTypeTag(tags.TagPropertyImageScreenshot), "NOMEDIA is skipped")
	assert.NotContains(t, got, tags.PropertyTypeTag(tags.TagPropertyImageTitleshot), "non-images are skipped")
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), write.Sentinel, "missing kinds do not hold the row back")
	stored := filepath.Join(mediaDir, "3", "100", file)
	data, err := afero.ReadFile(h.fs, stored)
	require.NoError(t, err)
	assert.Equal(t, pngBody, string(data))

	downloads := h.ss.calls("mediaJeu.php")
	require.Len(t, downloads, 3, "boxart, screenshot and titleshot by default; wheel has no media")
	for _, q := range downloads {
		assert.Equal(t, "1280", q.Get("maxwidth"))
		assert.Equal(t, "1280", q.Get("maxheight"))
		assert.Equal(t, testUser, q.Get("ssid"), "downloads use this run's own login")
	}

	// A second run reuses the stored file.
	h.ss.reset()
	db.writes = nil
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	for _, q := range h.ss.calls("mediaJeu.php") {
		assert.NotEqual(t, "box-2D(us)", q.Get("media"), "an unchanged file is not downloaded again")
	}
	assert.Equal(t, mediaPath("100", file),
		propMap(db.byMedia()[1].MediaProps)[tags.PropertyTypeTag(tags.TagPropertyImageBoxart)])

	// A smaller max_image_size downloads again at the new size.
	h.cfg.SetScraperMaxImageSize(640)
	h.ss.reset()
	db.writes = nil
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	assert.Equal(t, mediaPath("100", "boxart-aaaaaaaaaaaa-640.png"),
		propMap(db.byMedia()[1].MediaProps)[tags.PropertyTypeTag(tags.TagPropertyImageBoxart)])
	for _, q := range h.ss.calls("mediaJeu.php") {
		assert.Equal(t, "640", q.Get("maxwidth"))
	}
	h.cfg.SetScraperMaxImageSize(0)

	_, err = h.fs.Stat(stored)
	require.Error(t, err, "the copy at the old size is cleaned up once no row uses it")
	stored = filepath.Join(mediaDir, "3", "100", "boxart-aaaaaaaaaaaa-1280.png")

	// A changed file downloads under a new name.
	h.ss.mu.Lock()
	h.ss.games["100"].medias[0].md5 = "BBBBBBBBBBBBBBBB"
	h.ss.mu.Unlock()
	db.writes = nil
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	newFile := "boxart-bbbbbbbbbbbb-1280.png"
	assert.Equal(t, mediaPath("100", newFile),
		propMap(db.byMedia()[1].MediaProps)[tags.PropertyTypeTag(tags.TagPropertyImageBoxart)])
	_, err = h.fs.Stat(stored)
	require.Error(t, err, "the replaced file is cleaned up once no row uses it")
	_, err = h.fs.Stat(filepath.Join(mediaDir, "3", "100", newFile))
	require.NoError(t, err)
	parts, err := afero.Glob(h.fs, filepath.Join(mediaDir, "3", "100", "*.part"))
	require.NoError(t, err)
	assert.Empty(t, parts, "no temp files are left behind")
}

func TestScrapeMediaKeepsFilesOtherRowsUse(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	h.ss.add(&fakeGame{id: "100", name: "Alpha", medias: []fakeMedia{
		{typ: "box-2D", region: "us", md5: "aa", body: pngBody},
		{typ: "box-2D", region: "jp", md5: "bb", body: pngBody},
	}})
	db := &fakeDB{
		media: []database.MediaWithFullPath{
			{DBID: 1, MediaTitleDBID: 11, Path: "/roms/NES/Alpha (USA).nes", TitleSlug: slugOf("Alpha")},
			{DBID: 2, MediaTitleDBID: 11, Path: "/roms/NES/Alpha (Japan).nes", TitleSlug: slugOf("Alpha")},
		},
		props: map[int64][]database.MediaProperty{
			1: {prop(tags.TagPropertyScreenScraperID, "100")},
			2: {prop(tags.TagPropertyScreenScraperID, "100")},
		},
	}
	_ = h.fs.MkdirAll(filepath.Join(mediaDir, "3", "100"), 0o755)
	stray := filepath.Join(mediaDir, "3", "100", "boxart-cc-1280.png.123.part")
	require.NoError(t, afero.WriteFile(h.fs, stray, []byte("partial"), 0o644))
	h.cfg.SetScraperMedia([]string{config.ScraperMediaBoxart})
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)

	box := tags.PropertyTypeTag(tags.TagPropertyImageBoxart)
	writes := db.byMedia()
	assert.Equal(t, mediaPath("100", "boxart-aa-1280.png"), propMap(writes[1].MediaProps)[box])
	assert.Equal(t, mediaPath("100", "boxart-bb-1280.png"), propMap(writes[2].MediaProps)[box])
	for _, f := range []string{"boxart-aa-1280.png", "boxart-bb-1280.png"} {
		_, err := h.fs.Stat(filepath.Join(mediaDir, "3", "100", f))
		require.NoError(t, err, "%s is used by a row", f)
	}
	_, err := h.fs.Stat(stray)
	require.Error(t, err, "an interrupted download is cleaned up")
}

func TestScrapeMediaRejectsWrongFormatForKind(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	pdf := "%PDF-1.4\n" + strings.Repeat("x", 120)
	h.ss.add(&fakeGame{id: "100", name: "Alpha", medias: []fakeMedia{
		{typ: "box-2D", region: "us", md5: "aa", body: pdf},
		{typ: "manuel", region: "us", md5: "bb", body: pdf},
	}})
	db := &fakeDB{
		media: []database.MediaWithFullPath{
			{DBID: 1, MediaTitleDBID: 11, Path: "/roms/NES/Alpha (USA).nes", TitleSlug: slugOf("Alpha")},
		},
		props: map[int64][]database.MediaProperty{1: {prop(tags.TagPropertyScreenScraperID, "100")}},
	}
	h.cfg.SetScraperMedia([]string{config.ScraperMediaBoxart, config.ScraperMediaManual})
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)

	got := propMap(db.byMedia()[1].MediaProps)
	assert.NotContains(t, got, tags.PropertyTypeTag(tags.TagPropertyImageBoxart), "a PDF is not box art")
	assert.Equal(t, mediaPath("100", "manual-bb.pdf"), got[tags.PropertyTypeTag(tags.TagPropertyManual)])
	_, err := h.fs.Stat(filepath.Join(mediaDir, "3", "100", "boxart-aa-1280.pdf"))
	require.Error(t, err, "the rejected file is not kept")
}

func TestScrapeReusesStoredHashes(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	db.media = db.media[2:3]
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	first := db.byMedia()[3]
	require.NotNil(t, first)
	var hashes []database.MediaProperty
	for _, p := range first.MediaProps {
		if strings.HasPrefix(p.TypeTag, tags.PropertyTypeTag("hash-")) {
			hashes = append(hashes, p)
		}
	}
	require.Len(t, hashes, 4)

	db.props = map[int64][]database.MediaProperty{3: hashes}
	db.writes = nil
	h.ss.reset()
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{}).FatalErr)
	second := propMap(db.byMedia()[3].MediaProps)
	assert.NotContains(t, second, tags.PropertyTypeTag(tags.TagPropertyHashCRC32), "unchanged files are not rehashed")
	calls := h.ss.calls("jeuInfos.php")
	require.Len(t, calls, 1)
	assert.Equal(t, h.ss.romCRC["Charlie (USA).nes"], calls[0].Get("crc"), "stored hashes are still sent")
}

// A ROM inside a zip the index lists as a folder is looked up by its name,
// size and hashes, like a loose file.
func TestScrapeHashesZipMember(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("Charlie (USA).nes")
	require.NoError(t, err)
	_, err = w.Write([]byte(charlieROM))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, afero.WriteFile(h.fs, "/roms/NES/Set.zip", buf.Bytes(), 0o644))
	db.media = []database.MediaWithFullPath{{
		DBID: 3, MediaTitleDBID: 13, Path: "/roms/NES/Set.zip/Charlie (USA).nes", TitleSlug: slugOf("Charlie"),
	}}

	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	calls := h.ss.calls("jeuInfos.php")
	require.Len(t, calls, 1)
	assert.Equal(t, "Charlie (USA).nes", calls[0].Get("romnom"))
	assert.Equal(t, strconv.Itoa(len(charlieROM)), calls[0].Get("romtaille"))
	assert.Equal(t, h.ss.romCRC["Charlie (USA).nes"], calls[0].Get("crc"))
	props := propMap(db.byMedia()[3].MediaProps)
	assert.Equal(t, "300", props[tags.PropertyTypeTag(tags.TagPropertyScreenScraperID)])
	stat := props[tags.PropertyTypeTag(tags.TagPropertyHashStat)]
	assert.True(t, strings.HasPrefix(stat, "zip:"), stat)
}

func TestScrapeSkipImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	db.media = db.media[:1]
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true}).FatalErr)
	assert.Empty(t, h.ss.calls("mediaJeu.php"))
	write := db.byMedia()[1]
	require.NotNil(t, write)
	assert.True(t, write.SkipImages)
	assert.Equal(t, "100", propMap(write.MediaProps)[tags.PropertyTypeTag(tags.TagPropertyScreenScraperID)])
}

func TestScrapeMetadataOnlyMissStaysEligibleForArt(t *testing.T) {
	t.Parallel()
	for _, skip := range []bool{true, false} {
		h := newHarness(t, true)
		db := &fakeDB{media: []database.MediaWithFullPath{
			{DBID: 1, MediaTitleDBID: 11, Path: "/roms/NES/Zulu.nes", TitleSlug: slugOf("Zulu")},
		}}
		require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{SkipImages: skip}).FatalErr)
		write := db.byMedia()[1]
		require.NotNil(t, write, "skip=%v", skip)
		// The database drops the sentinel from a SkipImages write, so only an
		// ordinary run's miss is final.
		assert.Equal(t, skip, write.SkipImages, "skip=%v", skip)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), write.Sentinel, "skip=%v", skip)
	}
}

func TestScrapeLowSpaceStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	db := ladderFixture(h)
	db.media = db.media[:2]
	h.ss.games["200"].medias = []fakeMedia{{typ: "box-2D", region: "us", md5: "dd", body: pngBody}}
	h.freeSpace = func(string) (uint64, error) { return 0, nil }
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, mediastore.ErrLowSpace)
	assert.Empty(t, h.ss.calls("mediaJeu.php"))
	write := db.byMedia()[1]
	require.NotNil(t, write, "the row keeps its metadata")
	assert.Empty(t, write.Sentinel.Type, "and stays pending for its art")
	// A row in flight when the run stopped keeps what it finished, but its
	// art is missing too, so nothing marks it done.
	if second := db.byMedia()[2]; second != nil {
		assert.Empty(t, second.Sentinel.Type, "a row in flight at the stop stays pending")
	}
}

func TestScrapeAnonymousUsesOneThreadAndNoLogin(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	db := ladderFixture(h)
	db.media = db.media[:1]
	require.NoError(t, h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true}).FatalErr)
	assert.Empty(t, h.ss.calls("ssuserInfos.php"))
	calls := h.ss.calls("jeuInfos.php")
	require.Len(t, calls, 1)
	assert.False(t, calls[0].Has("ssid"))
	assert.False(t, calls[0].Has("sspassword"))
}

func TestScrapeOptionErrors(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	s := newScraper(&deps{clock: clockwork.NewRealClock(), baseURL: h.url, dir: mediaDir})
	db := &database.Database{MediaDB: &fakeDB{}}
	ch := make(chan scraper.ScrapeUpdate, 1)
	err := s.Scrape(t.Context(), h.cfg, nil, h.fs, db,
		scraper.ScrapeOptions{Force: true, FillMissing: true}, platforms.ScraperCustomOptions{}, ch)
	require.Error(t, err)
	err = s.Scrape(t.Context(), nil, nil, h.fs, db, scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch)
	require.Error(t, err)
	err = s.Scrape(t.Context(), h.cfg, nil, h.fs, nil, scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch)
	require.Error(t, err)
}

// The tests below read or change package state, so they do not run in
// parallel.

func TestScrapeQuotaErrorsStopAndRecord(t *testing.T) {
	for _, tt := range []struct {
		want error
		code int
	}{
		{code: 430, want: ErrDailyQuota},
		{code: 431, want: ErrTooManyUnknown},
		{code: http.StatusForbidden, want: ErrBadDevCredentials},
	} {
		t.Run(strconv.Itoa(tt.code), func(t *testing.T) {
			ClearStatus()
			h := newHarness(t, true)
			db := ladderFixture(h)
			h.ss.status["jeuInfos.php"] = tt.code
			last := h.scrape(t, db, scraper.ScrapeOptions{})
			require.ErrorIs(t, last.FatalErr, tt.want)
			assert.Len(t, h.ss.calls("jeuInfos.php"), 1, "the run stops at the first refusal")
			for _, w := range db.byMedia() {
				assert.Empty(t, w.Sentinel.Type, "a refused row is not marked done")
			}
			st, ok := LastStatus()
			require.True(t, ok)
			assert.Equal(t, last.FatalErr.Error(), st.Error)
			assert.Equal(t, testUser, st.Quota.Username, "the last known quota is kept")
			requireNoSecret(t, st.Error)
		})
	}
}

func TestStatusFromAnEarlierLoginIsDropped(t *testing.T) {
	ClearStatus()
	t.Cleanup(ClearStatus)
	gate := &quotaGate{clock: clockwork.NewFakeClock(), gen: statusGeneration()}
	q := Quota{Username: testUser, MaxRequestsPerDay: 100}

	// The login is removed while the run is still working.
	ClearStatus()
	gate.set(&q)
	recordError(gate.clock.Now(), gate.gen, ErrDailyQuota)
	_, ok := LastStatus()
	assert.False(t, ok, "a run for a removed login records nothing")

	// A new login replaces the old one mid-run.
	gate = &quotaGate{clock: gate.clock, gen: statusGeneration()}
	recordNewLogin(gate.clock.Now(), &Quota{Username: "other"})
	gate.set(&q)
	st, ok := LastStatus()
	require.True(t, ok)
	assert.Equal(t, "other", st.Quota.Username)
}

func TestScrapeSpentQuotaSendsNothing(t *testing.T) {
	h := newHarness(t, true)
	db := ladderFixture(h)
	h.ss.user["requeststoday"] = h.ss.user["maxrequestsperday"]
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, ErrDailyQuota)
	assert.Empty(t, h.ss.calls("jeuInfos.php"))
	assert.Empty(t, db.byMedia())
}

func TestScrapeBadLoginSentAsOK(t *testing.T) {
	h := newHarness(t, true)
	db := ladderFixture(h)
	h.ss.userBody = "Erreur de login : Vérifier vos identifiants !"
	last := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, ErrBadLogin)
	assert.Empty(t, h.ss.calls("jeuInfos.php"))
}

func TestScrapeNoDevCredentials(t *testing.T) {
	devID = ""
	t.Cleanup(func() { devID = testDevID })
	h := newHarness(t, true)
	s := newScraper(&deps{clock: clockwork.NewRealClock(), baseURL: h.url, dir: mediaDir})
	err := s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrNoDevCredentials)
	_, err = VerifyLogin(t.Context(), nil, h.url, Login{Username: testUser, Password: testPassword})
	require.ErrorIs(t, err, ErrNoDevCredentials)
	assert.Empty(t, h.ss.calls("ssuserInfos.php"))
}

func TestVerifyLogin(t *testing.T) {
	ClearStatus()
	h := newHarness(t, false)
	quota, err := VerifyLogin(t.Context(), nil, h.url, Login{Username: testUser, Password: testPassword})
	require.NoError(t, err)
	assert.Equal(t, 1, quota.MaxThreads)
	assert.Equal(t, 20000-5, quota.RemainingToday())
	st, ok := LastStatus()
	require.True(t, ok)
	assert.Equal(t, quota, st.Quota)
	assert.Empty(t, st.Error)

	_, err = VerifyLogin(t.Context(), nil, h.url, Login{Username: "someone-else", Password: testPassword})
	require.ErrorIs(t, err, ErrBadLogin, "a reply for another account is refused")
	_, err = VerifyLogin(t.Context(), nil, h.url, Login{Username: testUser})
	require.ErrorIs(t, err, ErrBadLogin)

	h.ss.userBody = "Erreur de login : Vérifier vos identifiants !"
	_, err = VerifyLogin(t.Context(), nil, h.url, Login{Username: testUser, Password: "wrong"})
	require.ErrorIs(t, err, ErrBadLogin)
	requireNoSecret(t, err.Error())

	ClearStatus()
	_, ok = LastStatus()
	assert.False(t, ok)
}

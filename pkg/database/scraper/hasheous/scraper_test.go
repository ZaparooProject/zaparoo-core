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

package hasheous

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the server's lookup key
	"encoding/hex"
	"encoding/json"
	goimage "image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"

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
	testKey  = "test-client-key-0123456789"
	mediaDir = "/images/hasheous"
	romBytes = "super mario rom bytes"
	logoHex  = "5180978508F31BC7FDDF60A63859172B635FAD6F"
)

// pngBytes is a small real PNG, since images are decoded and scaled.
func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 3))))
	return buf.Bytes()
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec // the server's lookup key
	return hex.EncodeToString(sum[:])
}

// lookupFixture is a hash reply shaped like the server's: a NoIntros match,
// a TOSEC one with other regions, cross IDs and a logo.
const lookupFixture = `{
  "id": 4242, "name": "Super Mario Bros.",
  "platform": {"name": "Nintendo Entertainment System", "metadata": []},
  "publisher": {"name": "Nintendo", "metadata": []},
  "signatures": {
    "NoIntros": [{"game": {"countries": {"AS": "Asia", "EU": "Europe", "World": "Worldwide"},
      "languages": {"en": "English"}, "year": "", "publisher": ""},
      "rom": {"signatureSource": "NoIntros"}}],
    "TOSEC": [{"game": {"country": {"JP": "Japan", "US": "United States"}, "language": {},
      "year": "1985-09-13", "publisher": "Nintendo"}, "rom": {"signatureSource": "TOSEC"}}]
  },
  "metadata": [
    {"objectType": "Game", "id": "358", "status": "Mapped", "source": "IGDB"},
    {"objectType": "Game", "id": "140", "status": "Mapped", "source": "TheGamesDb"},
    {"objectType": "Game", "id": "1446", "status": "Mapped", "source": "RetroAchievements"},
    {"objectType": "Game", "id": "", "status": "NotMapped", "source": "Steam"},
    {"objectType": "Game", "id": "https://en.wikipedia.org/wiki/Super_Mario_Bros.", "status": "Mapped",
     "source": "Wikipedia"},
    {"objectType": "Game", "id": "1245", "status": "Mapped", "source": "ScreenScraper"},
    {"objectType": "Game", "id": "bad id with spaces", "status": "Mapped", "source": "LaunchBox"},
    {"objectType": "Game", "id": "77", "status": "Mapped", "source": "Libretro"}
  ],
  "attributes": [
    {"attributeType": "LongString", "attributeName": "AIDescription", "value": "## AI text"},
    {"link": "https://vimm.net/manual/905", "attributeType": "ShortString", "attributeName": "VIMMManualId",
     "value": "905"},
    {"attributeType": "ImageAttribution", "attributeName": "LogoAttribution", "value": "IGDB"},
    {"link": "/api/v1/images/` + logoHex + `", "attributeType": "ImageId", "attributeName": "Logo",
     "value": "` + logoHex + `"}
  ]
}`

// gameFixture is an IGDB game with some fields expanded and some not, as
// the proxy sends them.
const gameFixture = `{
  "id": 358, "name": "Super Mario Bros.", "summary": "Mario &amp; Luigi save the princess.",
  "first_release_date": "1985-09-13T00:00:00+00:00",
  "rating": 84.6, "aggregated_rating": 90.2,
  "genres": [8, 31, 33], "themes": [1, 17, 99], "game_modes": [1, 2, 3], "player_perspectives": [4, 7],
  "platforms": [18],
  "cover": {"id": 5, "image_id": "co1abc"},
  "screenshots": {"11": {"id": 11, "image_id": "sc11"}, "12": {"id": 12, "image_id": "sc12"}},
  "artworks": [21],
  "franchise": 31,
  "franchises": {"31": {"id": 31, "name": "Super Mario"}},
  "involved_companies": {
    "41": {"id": 41, "company": 70, "developer": true, "publisher": true},
    "42": {"id": 42, "company": 71, "developer": false, "publisher": false}
  },
  "age_ratings": {
    "51": {"id": 51, "organization": 1, "rating_category": 61},
    "52": {"id": 52, "organization": 2, "rating_category": 62},
    "53": {"id": 53, "organization": 1, "rating_category": 63},
    "54": {"id": 54, "organization": 6, "rating_category": 64}
  }
}`

type logged struct {
	header http.Header
	method string
	path   string
	query  string
}

// fakeServer is a Hasheous server. Proxy objects are keyed "Type:ID".
type fakeServer struct {
	byMD5    map[string]string
	objects  map[string]string
	search   map[string]string
	status   map[string]int
	image    []byte
	requests []logged
	mu       syncutil.Mutex
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	return &fakeServer{
		byMD5: map[string]string{}, search: map[string]string{}, status: map[string]int{},
		objects: map[string]string{
			"Game:358":                 gameFixture,
			"Artwork:21":               `{"id": 21, "image_id": "ar21"}`,
			"Company:70":               `{"id": 70, "name": "Nintendo"}`,
			"Company:71":               `{"id": 71, "name": "Unused Co"}`,
			"AgeRatingCategory:61":     `{"id": 61, "rating": "E", "organization": 1}`,
			"AgeRatingCategory:62":     `{"id": 62, "rating": "3", "organization": 2}`,
			"AgeRatingCategory:63":     `{"id": 63, "rating": "RP", "organization": 1}`,
			"AgeRatingCategory:64":     `{"id": 64, "rating": "12", "organization": 6}`,
			"AgeRatingOrganization:1":  `{"id": 1, "name": "ESRB"}`,
			"AgeRatingOrganization:2":  `{"id": 2, "name": "PEGI"}`,
			"AgeRatingOrganization:6":  `{"id": 6, "name": "CLASS_IND"}`,
			"Franchise:31":             `{"id": 31, "name": "Super Mario"}`,
			"Game:900":                 `{"id": 900, "name": "Echo", "platforms": [18], "genres": [9]}`,
			"AgeRatingOrganization:99": `{"id": 99, "name": "Unknown"}`,
		},
		image: pngBytes(t),
	}
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, logged{
		method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, header: r.Header.Clone(),
	})
	if code := f.status[r.URL.Path]; code != 0 {
		w.WriteHeader(code)
		_, _ = w.Write([]byte("refused"))
		return
	}
	p := r.URL.Path
	switch {
	case p == "/api/v1/Lookup/ByHash" && r.Method == http.MethodPost:
		var q hashQuery
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &q)
		reply, ok := f.byMD5[q.MD5]
		if !ok {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("The provided hash was not found in the signature database."))
			return
		}
		_, _ = w.Write([]byte(reply))
	case strings.HasPrefix(p, "/api/v1/MetadataProxy/IGDB/Image/"), strings.HasPrefix(p, "/api/v1/images/"):
		_, _ = w.Write(f.image)
	case strings.HasPrefix(p, "/api/v1/MetadataProxy/IGDB/Search/Platform/"):
		if r.Header.Get(keyHeader) != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply, ok := f.search[r.URL.Query().Get("SearchString")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"Error": "No platforms found matching the search criteria."}`))
			return
		}
		_, _ = w.Write([]byte(reply))
	case strings.HasPrefix(p, "/api/v1/MetadataProxy/IGDB/"):
		if r.Header.Get(keyHeader) != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		obj, ok := f.objects[path.Base(p)+":"+r.URL.Query().Get("Id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(obj))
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

func (f *fakeServer) all() []logged {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]logged(nil), f.requests...)
}

type fakeDB struct {
	database.MediaDBI
	props  map[int64][]database.MediaProperty
	media  []database.MediaWithFullPath
	writes []database.ScrapeWriteTarget
	mu     syncutil.Mutex
}

func (*fakeDB) IndexedSystems() ([]string, error) {
	return []string{systemdefs.SystemNES, "NotAHasheousSystem"}, nil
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
	srv *fakeServer
	fs  afero.Fs
	cfg *config.Instance
	url string
	key string
}

func newHarness(t *testing.T, key string) *harness {
	t.Helper()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{srv: srv, fs: afero.NewMemMapFs(), cfg: cfg, url: ts.URL, key: key}
}

func (h *harness) scraper() platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), baseURL: h.url, dir: mediaDir,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
		key:       func() string { return h.key },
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

// requireNoKey checks no stored value and no request URL carries the key.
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
	for _, r := range h.srv.all() {
		assert.NotContains(t, r.path+"?"+r.query, testKey)
	}
}

func TestScrapeHashMatchWithIGDB(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.cfg.SetScraperHasheousMedia([]string{"boxart", "screenshot", "fanart", "wheel"})
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Mario Bros. (World).nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros. (World).nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)

	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel)
	assert.Equal(t, ScraperID, w.TagSource, "a full match replaces what the last run wrote")

	title := tagStrings(w.TitleTags)
	for _, want := range []string{
		"year:1985", "publisher:nintendo", "developer:nintendo",
		"genre:action", "genre:action:platformer", "genre:adventure",
		"theme:fantasy", "players:1", "players:coop",
		"perspective:sideview", "search:vr",
		"rating:85", "criticrating:90",
		"agerating:esrb:e", "agerating:pegi:3", "agerating:classind:12",
	} {
		assert.Contains(t, title, want)
	}
	franchise, ok := tags.LookupFranchise("Super Mario")
	require.True(t, ok)
	assert.Contains(t, title, "search:"+string(franchise))
	assert.NotContains(t, title, "publisher:unused-co")
	assert.ElementsMatch(t, []string{"region:asia", "region:eu", "region:world", "lang:en"}, tagStrings(w.MediaTags))

	props := propMap(w.MediaProps)
	assert.Equal(t, "4242", props[pt(tags.TagPropertyHasheousID)])
	assert.Equal(t, "358", props[pt(tags.TagPropertyIGDBID)])
	assert.Equal(t, "140", props[pt(tags.TagPropertyTheGamesDBID)])
	assert.Equal(t, "1446", props[pt(tags.TagPropertyRetroAchievementsID)])
	assert.Equal(t, "1245", props[pt(tags.TagPropertyScreenScraperID)])
	assert.Equal(t, "https://en.wikipedia.org/wiki/Super_Mario_Bros.", props[pt(tags.TagPropertyWikipedia)])
	assert.NotContains(t, props, pt(tags.TagPropertySteamID))
	assert.NotContains(t, props, pt(tags.TagPropertyLaunchBoxID))
	assert.Equal(t, md5Hex(romBytes), props[pt(tags.TagPropertyHashMD5)])
	for kind, v := range map[string]tags.TagValue{
		"boxart-co1abc": tags.TagPropertyImageBoxart, "screenshot-sc11": tags.TagPropertyImageScreenshot,
		"fanart-ar21": tags.TagPropertyImageFanart, "wheel-" + logoHex[:32]: tags.TagPropertyImageWheel,
	} {
		assert.Contains(t, props[pt(v)], "/NES/4242/"+kind+"-", kind)
	}
	require.Len(t, w.TitleProps, 1)
	assert.Equal(t, "Mario & Luigi save the princess.", w.TitleProps[0].Text)

	for _, r := range h.srv.all() {
		isProxy := strings.HasPrefix(r.path, "/api/v1/MetadataProxy/IGDB/") &&
			!strings.HasPrefix(r.path, "/api/v1/MetadataProxy/IGDB/Image/")
		if isProxy {
			assert.Equal(t, testKey, r.header.Get(keyHeader), r.path)
		} else {
			assert.Empty(t, r.header.Get(keyHeader), r.path)
		}
	}
	assert.Empty(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Search/"), "an IGDB hash match skips search")
	requireNoKey(t, h, db.byMedia())
}

// IGDB lists every company that worked on a game, but developer and publisher
// hold one value each; the live server's Super Metroid has two developers.
func TestScrapeKeepsOneDeveloperAndPublisher(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.objects["Game:358"] = strings.Replace(gameFixture, `"42": {"id": 42`,
		`"43": {"id": 43, "company": 72, "developer": true, "publisher": false},
    "44": {"id": 44, "company": 73, "developer": false, "publisher": true},
    "42": {"id": 42`, 1)
	h.srv.objects["Company:72"] = `{"id": 72, "name": "Intelligent Systems"}`
	h.srv.objects["Company:73"] = `{"id": 73, "name": "Nintendo of America"}`
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/A.nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "A.nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	var companies []string
	for _, s := range tagStrings(w.TitleTags) {
		if strings.HasPrefix(s, "developer:") || strings.HasPrefix(s, "publisher:") {
			companies = append(companies, s)
		}
	}
	assert.ElementsMatch(t, []string{"developer:nintendo", "publisher:nintendo"}, companies,
		"the first of each wins; the hash match's publisher comes first")
}

// TestScrapeRegionsFromMatchedFileNames covers a DAT whose country and
// language lists span every release of the game, as Hasheous sends for
// No-Intro: the matched file's DAT name decides the regions and languages.
func TestScrapeRegionsFromMatchedFileNames(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	h.srv.byMD5[md5Hex(romBytes)] = `{"id": 6292, "name": "Super Metroid", "signatures": {
    "NoIntros": [
      {"game": {"countries": {"EU": "Europe", "JP": "Japan", "US": "United States"},
        "languages": {"de": "German", "en": "English", "fr": "French", "ja": "Japanese"}},
        "rom": {"name": "Super Metroid.sfc", "signatureSource": "NoIntros"}},
      {"game": {"countries": {"EU": "Europe", "JP": "Japan", "US": "United States"},
        "languages": {"de": "German", "en": "English", "fr": "French", "ja": "Japanese"}},
        "rom": {"name": "Super Metroid (Japan, USA) (En,Ja).sfc", "signatureSource": "NoIntros"}}],
    "TOSEC": [{"game": {"country": {"JP": "Japan"}, "language": {"en": "English"}},
      "rom": {"name": "Super Metroid (1994)(Nintendo)(JP-US)(en).bin", "signatureSource": "TOSEC"}}]
  }}`
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Metroid.nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Metroid.nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	assert.ElementsMatch(t, []string{"region:jp", "region:us", "lang:en", "lang:ja"}, tagStrings(w.MediaTags))
}

func TestScrapeFreeOnlyWithoutKey(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Mario Bros. (World).nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros. (World).nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	assert.ElementsMatch(t, []string{"year:1985", "publisher:nintendo"}, tagStrings(w.TitleTags))
	assert.Empty(t, w.TagSource, "a run without IGDB must not withdraw an earlier run's IGDB tags")
	props := propMap(w.MediaProps)
	assert.Equal(t, "358", props[pt(tags.TagPropertyIGDBID)])
	assert.Contains(t, props[pt(tags.TagPropertyImageWheel)], "/NES/4242/wheel-")
	assert.NotContains(t, props, pt(tags.TagPropertyImageBoxart))
	for _, r := range h.srv.all() {
		assert.False(t, strings.HasPrefix(r.path, "/api/v1/MetadataProxy/IGDB/") &&
			!strings.HasPrefix(r.path, "/api/v1/MetadataProxy/IGDB/Image/"), r.path)
	}
}

// A ROM inside a zip the index lists as a folder is hashed and looked up
// like a loose file.
func TestScrapeHashesZipMember(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("Super Mario Bros. (World).nes")
	require.NoError(t, err)
	_, err = w.Write([]byte(romBytes))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Games.zip", buf.Bytes(), 0o600))
	r := row(1, "Super Mario Bros. (World).nes")
	r.Path = "/roms/nes/Games.zip/Super Mario Bros. (World).nes"
	db := &fakeDB{media: []database.MediaWithFullPath{r}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	require.Len(t, h.srv.calls("/api/v1/Lookup/ByHash"), 1)
	props := propMap(db.byMedia()[1].MediaProps)
	assert.Equal(t, "4242", props[pt(tags.TagPropertyHasheousID)])
	assert.Equal(t, md5Hex(romBytes), props[pt(tags.TagPropertyHashMD5)])
	assert.True(t, strings.HasPrefix(props[pt(tags.TagPropertyHashStat)], "zip:"), props[pt(tags.TagPropertyHashStat)])
}

func TestScrapeTitleSearchExactOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.search["Echo"] = `[{"id": 901, "name": "Echo II", "platforms": [18]},
		{"id": 902, "name": "Echo", "platforms": [19]}, {"id": 900, "name": "Echo", "platforms": [18]}]`
	h.srv.search["Foxtrot"] = `[{"id": 601, "name": "Foxtrot"}, {"id": 602, "name": "Foxtrot"}]`
	db := &fakeDB{media: []database.MediaWithFullPath{
		row(1, "Echo (USA).nes"), row(2, "Foxtrot (USA).nes"), row(3, "Golf (USA).nes"),
	}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	writes := db.byMedia()
	require.NotNil(t, writes[1])
	assert.Equal(t, "900", propMap(writes[1].MediaProps)[pt(tags.TagPropertyIGDBID)])
	assert.Contains(t, tagStrings(writes[1].TitleTags), "genre:puzzle")
	for _, id := range []int64{2, 3} {
		require.NotNil(t, writes[id], id)
		assert.Empty(t, writes[id].TitleTags, "two games share the title, or none has it")
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), writes[id].Sentinel)
	}
	for _, r := range h.srv.calls("/api/v1/MetadataProxy/IGDB/Search/Platform/") {
		assert.Equal(t, "/api/v1/MetadataProxy/IGDB/Search/Platform/18/Game", r.path)
	}
}

// IGDB lists ROM hacks as mods (game type 5), and some reuse the game's
// title, as a hack named `Super ""Mario"" World` does on the live server.
func TestScrapeTitleSearchIgnoresModsSharingTheTitle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.search["Echo"] = `[{"id": 905, "name": "Echo", "platforms": [18], "game_type": 5},
		{"id": 900, "name": "Echo", "platforms": [18], "game_type": 0},
		{"id": 906, "name": "\"Echo\"", "platforms": [18], "game_type": 5}]`
	h.srv.search["Hotel"] = `[{"id": 700, "name": "Hotel", "platforms": [18], "game_type": 5}]`
	h.srv.search["India"] = `[{"id": 801, "name": "India", "game_type": 5},
		{"id": 802, "name": "India", "game_type": 5}]`
	h.srv.objects["Game:700"] = strings.Replace(h.srv.objects["Game:900"], `"id": 900`, `"id": 700`, 1)
	db := &fakeDB{media: []database.MediaWithFullPath{
		row(1, "Echo (USA).nes"), row(2, "Hotel (USA).nes"), row(3, "India (USA).nes"),
	}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 2, last.Matched)
	writes := db.byMedia()
	assert.Equal(t, "900", propMap(writes[1].MediaProps)[pt(tags.TagPropertyIGDBID)], "the game, not the mods")
	assert.Equal(t, "700", propMap(writes[2].MediaProps)[pt(tags.TagPropertyIGDBID)], "a mod alone is the match")
	require.NotNil(t, writes[3])
	assert.Empty(t, writes[3].TitleTags, "two mods share the title")
}

func TestScrapeRefusedKeyKeepsFreeData(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "wrong-key")
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	h.srv.byMD5[md5Hex("other")] = strings.Replace(lookupFixture, `"id": 4242`, `"id": 4243`, 1)
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/A.nes", []byte(romBytes), 0o600))
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/B.nes", []byte("other"), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "A.nes"), row(2, "B.nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 2, last.Matched)
	for id, w := range db.byMedia() {
		assert.ElementsMatch(t, []string{"year:1985", "publisher:nintendo"}, tagStrings(w.TitleTags), id)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel)
	}
	assert.Len(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Game"), 1, "a refused key is tried once a run")
}

func TestScrapeRateLimitStopsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.status["/api/v1/Lookup/ByHash"] = http.StatusTooManyRequests
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/A.nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "A.nes")}}

	clock := clockwork.NewFakeClock()
	s := newScraper(&deps{
		clock: clock, baseURL: h.url, dir: mediaDir, key: func() string { return testKey },
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
	})
	updates := make(chan scraper.ScrapeUpdate, 64)
	require.NoError(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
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
	require.ErrorIs(t, last.FatalErr, ErrRateLimited)
	assert.Len(t, h.srv.calls("/api/v1/Lookup/ByHash"), maxRetries+1)
	w := db.byMedia()[1]
	require.NotNil(t, w, "the hashes are kept")
	assert.Empty(t, w.Sentinel.Type, "the row stays pending")
}

func TestScrapeNothingToDoOnConstrainedPlatformWithoutKey(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true})
	err := h.scraper().Scrape(t.Context(), h.cfg, pl, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrNothingToDo)
}

// A key must never go over plain http to a public host, so such a base URL
// runs without IGDB: on a platform that cannot hash, that leaves nothing to do.
func TestScrapeKeyNotSentOverPublicHTTP(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.url = "http://hasheous.example.com"
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true})
	err := h.scraper().Scrape(t.Context(), h.cfg, pl, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, make(chan scraper.ScrapeUpdate, 1))
	require.ErrorIs(t, err, ErrNothingToDo)
}

// A hash match whose IGDB game is gone has no IGDB tags, so the write must
// not withdraw the ones an earlier run added.
func TestScrapeMissingIGDBGameKeepsEarlierTags(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	delete(h.srv.objects, "Game:358")
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Mario Bros. (World).nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros. (World).nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Len(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Game"), 1)
	assert.Empty(t, w.TagSource)
}

// A run that skips images resolves no IGDB image references either.
func TestScrapeSkipImagesResolvesNoImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.cfg.SetScraperHasheousMedia([]string{"boxart", "screenshot", "fanart", "wheel"})
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Super Mario Bros. (World).nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Super Mario Bros. (World).nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	assert.Empty(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Artwork"))
	assert.Empty(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Image/"))
	assert.Empty(t, h.srv.calls("/api/v1/images/"))
}

func TestScrapeConstrainedPlatformSearchesWithoutHashing(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.byMD5[md5Hex(romBytes)] = lookupFixture
	h.srv.search["Echo"] = `[{"id": 900, "name": "Echo", "platforms": [18]}]`
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Echo.nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Echo.nes")}}
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true})

	last := h.scrape(t, db, pl, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	assert.Empty(t, h.srv.calls("/api/v1/Lookup/ByHash"))
	props := propMap(db.byMedia()[1].MediaProps)
	assert.Equal(t, "900", props[pt(tags.TagPropertyIGDBID)])
	assert.NotContains(t, props, pt(tags.TagPropertyHashMD5))
	assert.Equal(t, ScraperID, db.byMedia()[1].TagSource,
		"a platform that never hashes loses nothing to a missing hash")
}

// A file that is normally hashed but could not be this time has no hash
// lookup, so its regions and languages are missing from the write. The write
// must not withdraw the ones an earlier hashed run added.
func TestScrapeUnhashedFileKeepsEarlierTags(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	db := &fakeDB{
		media: []database.MediaWithFullPath{row(1, "Gone.nes")},
		props: map[int64][]database.MediaProperty{1: {{TypeTag: pt(tags.TagPropertyIGDBID), Text: "900"}}},
	}
	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	assert.Contains(t, tagStrings(w.TitleTags), "genre:puzzle")
	assert.Empty(t, w.TagSource)
}

// A hash match Hasheous has not linked to IGDB still gets the IGDB game
// its title names, as an unhashed file would.
func TestScrapeHashMatchWithoutIGDBSearchesTitle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	h.srv.byMD5[md5Hex(romBytes)] = `{"id": 5150, "name": "Echo",
  "signatures": {"NoIntros": [{"game": {}, "rom": {"name": "Echo (USA).nes", "signatureSource": "NoIntros"}}]},
  "metadata": [{"objectType": "Game", "id": "", "status": "NotMapped", "source": "IGDB"}]}`
	h.srv.search["Echo"] = `[{"id": 900, "name": "Echo", "platforms": [18]}]`
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Echo (USA).nes", []byte(romBytes), 0o600))
	db := &fakeDB{media: []database.MediaWithFullPath{row(1, "Echo (USA).nes")}}

	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	w := db.byMedia()[1]
	require.NotNil(t, w)
	scrapertest.RequireValidWrite(t, w)
	props := propMap(w.MediaProps)
	assert.Equal(t, "5150", props[pt(tags.TagPropertyHasheousID)])
	assert.Equal(t, "900", props[pt(tags.TagPropertyIGDBID)])
	assert.Contains(t, tagStrings(w.TitleTags), "genre:puzzle")
	assert.Contains(t, tagStrings(w.MediaTags), "region:us")
}

func TestScrapeStoredIGDBIDSkipsSearch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	db := &fakeDB{
		media: []database.MediaWithFullPath{row(1, "Whatever.nes")},
		props: map[int64][]database.MediaProperty{1: {{TypeTag: pt(tags.TagPropertyIGDBID), Text: "900"}}},
	}
	last := h.scrape(t, db, nil, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Matched)
	assert.Empty(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Search/"))
	assert.Empty(t, h.srv.calls("/api/v1/MetadataProxy/IGDB/Image/"))
	assert.Contains(t, tagStrings(db.byMedia()[1].TitleTags), "genre:puzzle")
}

func TestScrapeSkipsUnsupportedSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testKey)
	db := &fakeDB{}
	last := h.scrape(t, db, nil, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.TotalSteps, "only NES is covered")
}

func TestSupportedSystemsSorted(t *testing.T) {
	t.Parallel()
	got := SupportedSystems()
	assert.True(t, slices.IsSorted(got))
	assert.Contains(t, got, systemdefs.SystemNES)
	assert.Len(t, got, len(platformIDs()))
}

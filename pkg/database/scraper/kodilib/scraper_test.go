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

package kodilib

import (
	"bytes"
	"encoding/json"
	"errors"
	goimage "image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const mediaDir = "/images/kodi"

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

// fakeKodi answers library lists from canned items and serves artwork by
// its art reference.
type fakeKodi struct {
	lists    map[string]string
	images   map[string][]byte
	status   map[string]int
	srv      *httptest.Server
	requests []string
	mu       syncutil.Mutex
}

func newFakeKodi(t *testing.T) *fakeKodi {
	t.Helper()
	f := &fakeKodi{lists: map[string]string{}, images: map[string][]byte{}, status: map[string]int{}}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

// list sets the items one library method returns, under key.
func (f *fakeKodi) list(method, key string, items ...map[string]any) {
	body, _ := json.Marshal(map[string]any{
		key: items, "limits": map[string]int{"start": 0, "end": len(items), "total": len(items)},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists[method] = string(body)
}

func (f *fakeKodi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if ref, ok := strings.CutPrefix(r.URL.Path, "/image/"); ok {
		f.mu.Lock()
		f.requests = append(f.requests, "image:"+ref)
		body, found := f.images[ref]
		status := f.status[ref]
		f.mu.Unlock()
		switch {
		case status != 0:
			w.WriteHeader(status)
		case !found:
			http.NotFound(w, r)
		default:
			_, _ = w.Write(body)
		}
		return
	}
	var payload struct {
		ID     string `json:"id"`
		Method string `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, payload.Method)
	result, ok := f.lists[payload.Method]
	f.mu.Unlock()
	if !ok {
		result = `{"limits":{"start":0,"end":0,"total":0}}`
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(kodi.APIResponse{JSONRPC: "2.0", ID: payload.ID, Result: json.RawMessage(result)})
}

func (f *fakeKodi) imageCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if strings.HasPrefix(r, "image:") {
			n++
		}
	}
	return n
}

func (f *fakeKodi) image(t *testing.T, ref string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images[ref] = pngBytes(t)
}

type harness struct {
	kodi   *fakeKodi
	fs     afero.Fs
	cfg    *config.Instance
	server string
	free   uint64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	k := newFakeKodi(t)
	return &harness{kodi: k, fs: afero.NewMemMapFs(), cfg: cfg, server: k.srv.URL + "/jsonrpc", free: 1 << 40}
}

func (h *harness) scrape(t *testing.T, db *scrapertest.LibraryDB, opts scraper.ScrapeOptions) []scraper.ScrapeUpdate {
	t.Helper()
	s := libraryserver.NewScraper(definition, &libraryserver.Deps[*kodi.Client]{
		Clock: clockwork.NewRealClock(), Dir: mediaDir,
		FreeSpace: func(string) (uint64, error) { return h.free, nil },
		Client: func(*config.Instance, *platforms.Launcher) (*kodi.Client, error) {
			c := kodi.NewLibraryClient(nil, "", nil)
			c.SetURL(h.server)
			return c, nil
		},
	})
	ch := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: db}, opts,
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

func path(scheme string, id int, name string) string {
	return virtualpath.CreateVirtualPath(scheme, strconv.Itoa(id), name)
}

func richMovie() map[string]any {
	cast := make([]map[string]any, 0, 20)
	for i := 20; i > 0; i-- {
		cast = append(cast, map[string]any{
			"name": "Actor " + strconv.Itoa(i), "order": i - 1, "role": "Role", "thumb": "image://face/",
		})
	}
	return map[string]any{
		"movieid": 12, "title": "Big Film", "plot": "A long story.", "tagline": "It is big.",
		"runtime": 7260, "year": 2001, "genre": []string{"Science Fiction", "Kitchen Sink"},
		"director": []string{"Jane Doe"}, "writer": []string{"John Roe", "Jane Doe"},
		"studio": []string{"Big Studio"}, "country": []string{"United States of America"},
		"mpaa": "Rated PG-13", "rating": 7.46,
		"ratings": map[string]any{
			"imdb":                  map[string]any{"rating": 7.46, "votes": 100, "default": true},
			"tomatometerallcritics": map[string]any{"rating": 6.0},
			"metacritic":            map[string]any{"rating": 8.1},
		},
		"uniqueid": map[string]string{"tmdb": "603", "imdb": "tt0133093", "tvdb": "bad"},
		"cast":     cast,
		"art": map[string]string{
			"poster": "image://poster%2ejpg/", "fanart": "image://fanart%2ejpg/",
			"clearlogo": "image://logo%2epng/", "banner": "image://banner%2ejpg/",
		},
		"streamdetails": map[string]any{
			"video": []map[string]any{{"codec": "hevc", "width": 3840, "height": 1600, "hdrtype": "dolbyvision"}},
			"audio": []map[string]any{
				{"codec": "truehd", "channels": 8, "language": "eng"},
				{"codec": "ac3", "channels": 6, "language": "ger"},
				{"codec": "aac", "channels": 4, "language": "und"},
			},
			"subtitle": []map[string]any{{"language": "eng"}, {"language": "fre"}},
		},
	}
}

func TestScraperDefinition(t *testing.T) {
	t.Parallel()
	s := NewPlatformScraper()
	assert.Equal(t, ScraperID, s.ID)
	assert.Equal(t, scraper.AutoOrderLibraryServer, s.AutoScrapeOrder)
	assert.True(t, s.SupportsFillMissing)
	assert.True(t, s.SupportsSkipImages)
	assert.ElementsMatch(t, []string{
		shared.LauncherKodiMovie, shared.LauncherKodiTVShow, shared.LauncherKodiTVEpisode,
		shared.LauncherKodiAlbum, shared.LauncherKodiArtist, shared.LauncherKodiSong,
	}, s.AutoScrapeLaunchers)
	assert.ElementsMatch(t, []string{
		systemdefs.SystemMovie, systemdefs.SystemTVShow, systemdefs.SystemTVEpisode,
		systemdefs.SystemMusicAlbum, systemdefs.SystemMusicArtist, systemdefs.SystemMusicTrack,
	}, s.SupportedSystemIDs)
}

func TestScrapeMovie(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	for _, ref := range []string{"image://poster%2ejpg/", "image://fanart%2ejpg/", "image://logo%2epng/"} {
		h.kodi.image(t, ref)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film (2001)"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemeKodiMovie, 99, "Gone Film"))
	// A movie the device plays from a file is not Kodi's to describe.
	db.Add(systemdefs.SystemMovie, 3, "/media/movies/Other.mkv")

	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 1, final.Matched)
	assert.Equal(t, 1, final.Skipped, "the movie Kodi no longer has")
	writes := db.ByMedia()
	require.Len(t, writes, 1)
	w := writes[1]
	require.NotNil(t, w)

	assert.Equal(t, ScraperID, w.TagSource)
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel)
	assert.Equal(t, []string{"science-fiction"}, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"2001"}, scrapertest.TitleTags(w, tags.TagTypeYear))
	assert.Equal(t, []string{"mpa:pg-13"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating))
	assert.Equal(t, []string{"75"}, scrapertest.TitleTags(w, tags.TagTypeRating))
	assert.Equal(t, []string{"81"}, scrapertest.TitleTags(w, tags.TagTypeCriticRating), "metacritic is preferred")
	assert.Equal(t, []string{"jane-doe"}, scrapertest.TitleTags(w, tags.TagTypeDirector))
	assert.Equal(t, []string{"john-roe", "jane-doe"}, scrapertest.TitleTags(w, tags.TagTypeWriter))
	assert.Equal(t, []string{string(tags.NormalizeCompanyName("Big Studio"))},
		scrapertest.TitleTags(w, tags.TagTypeCredit))
	assert.Equal(t, []string{"us"}, scrapertest.TitleTags(w, tags.TagTypeCountry))
	castTags := scrapertest.TitleTags(w, tags.TagTypeCast)
	require.Len(t, castTags, libraryserver.MaxCastTags)
	assert.Equal(t, "actor-1", castTags[0], "billing order, not list order")
	for _, tag := range w.TitleTags {
		if tag.Type == string(tags.TagTypeCast) && tag.Tag == "actor-1" {
			assert.Equal(t, "Actor 1", tag.Label, "the source spelling is the label")
		}
	}
	castProp := strings.Split(scrapertest.PropText(w.TitleProps, tags.TagPropertyCast), "\n")
	assert.Len(t, castProp, 20)
	assert.Equal(t, "Actor 20", castProp[19])

	assert.Equal(t, "A long story.", scrapertest.PropText(w.TitleProps, tags.TagPropertyDescription))
	assert.Equal(t, "It is big.", scrapertest.PropText(w.TitleProps, tags.TagPropertyTagline))
	assert.Equal(t, "121", scrapertest.PropText(w.TitleProps, tags.TagPropertyRuntime))
	assert.Equal(t, "603", scrapertest.PropText(w.TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "tt0133093", scrapertest.PropText(w.TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, scrapertest.PropText(w.TitleProps, tags.TagPropertyTVDBID), "not a TVDB ID")

	assert.Equal(t, []string{"4k"}, scrapertest.MediaTags(w, tags.TagTypeResolution))
	assert.Equal(t, []string{"dolbyvision"}, scrapertest.MediaTags(w, tags.TagTypeHDR))
	assert.Equal(t, []string{"7-1", "5-1"}, scrapertest.MediaTags(w, tags.TagTypeAudioChannels))
	assert.Equal(t, []string{"en", "de"}, scrapertest.MediaTags(w, tags.TagTypeAudioLang))
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeLang), "a sound track's language is not the title's language")
	assert.Equal(t, []string{"en", "fr"}, scrapertest.MediaTags(w, tags.TagTypeSubtitle))

	poster := scrapertest.PropText(w.MediaProps, tags.TagPropertyImagePoster)
	assert.True(t, strings.HasPrefix(poster, config.ImagePath(ImageDir)+"/"), poster)
	assert.NotEmpty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageFanart))
	assert.NotEmpty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageWheel))
	assert.Empty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageBanner),
		"banner is not in the default media list")
	assert.Equal(t, 3, h.kodi.imageCalls())
}

// Episodes of one show share its art files and inherit its genres, studio
// and rating.
func TestScrapeEpisodesShareShowArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetTVShows", "tvshows", map[string]any{
		"tvshowid": 5, "title": "The Show", "genre": []string{"Drama", "Action & Adventure"},
		"studio": []string{"HBO"}, "mpaa": "TV-MA",
		"art": map[string]string{"poster": "image://show-poster/", "clearlogo": "image://show-logo/"},
	})
	episode := func(id int, thumb string) map[string]any {
		return map[string]any{
			"episodeid": id, "tvshowid": 5, "title": "Ep", "plot": "Things happen.", "firstaired": "2011-04-17",
			"runtime": 3300, "director": "A Director", "season": 1, "episode": id,
			"art": map[string]string{"thumb": thumb, "tvshow.poster": "image://show-poster/"},
		}
	}
	h.kodi.list("VideoLibrary.GetEpisodes", "episodes", episode(1, "image://ep1/"), episode(2, "image://ep2/"))
	for _, ref := range []string{"image://show-poster/", "image://show-logo/", "image://ep1/", "image://ep2/"} {
		h.kodi.image(t, ref)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemTVEpisode, 1, path(shared.SchemeKodiEpisode, 1, "The Show S01E01"))
	db.Add(systemdefs.SystemTVEpisode, 2, path(shared.SchemeKodiEpisode, 2, "The Show S01E02"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	one, two := writes[1], writes[2]
	assert.Equal(t, []string{"2011"}, scrapertest.TitleTags(one, tags.TagTypeYear))
	assert.Equal(t, []string{"drama", "action", "adventure"}, scrapertest.TitleTags(one, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"ustv:ma"}, scrapertest.TitleTags(one, tags.TagTypeAgeRating))
	assert.Equal(t, []string{"a-director"}, scrapertest.TitleTags(one, tags.TagTypeDirector))
	assert.NotEmpty(t, scrapertest.TitleTags(one, tags.TagTypeCredit))
	assert.Equal(t, "55", scrapertest.PropText(one.TitleProps, tags.TagPropertyRuntime))

	assert.Equal(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImagePoster), "one file for the show's poster")
	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageWheel),
		"the show's logo fills the gap")
	assert.NotEqual(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageThumbnail),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Equal(t, 4, h.kodi.imageCalls(), "shared art is downloaded once")
}

func TestScrapeMusic(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("AudioLibrary.GetSongs", "songs", map[string]any{
		"songid": 3, "title": "Song", "artist": []string{"The Who"}, "albumartist": []string{"The Who"},
		"album": "Who's Next", "genre": []string{"Rock", "Hard Rock"}, "year": 1971, "mood": []string{"Brash", "zzz"},
		"musicbrainztrackid": "6F9C9B63-1D5B-4A63-9E3D-1C2B3A4D5E6F",
		"art":                map[string]string{"album.thumb": "image://cover/"},
	})
	h.kodi.list("AudioLibrary.GetAlbums", "albums", map[string]any{
		"albumid": 4, "title": "Who's Next", "artist": []string{"The Who"}, "genre": []string{"Rock"},
		"style": []string{"Hard Rock"}, "theme": []string{"Revolution"}, "albumlabel": "Track Record",
		"description": "An album.", "rating": 9.0, "year": 1971,
		"art": map[string]string{"thumb": "image://cover/", "back": "image://back/"},
	})
	h.kodi.list("AudioLibrary.GetArtists", "artists", map[string]any{
		"artistid": 6, "artist": "The Who", "genre": []string{"Rock"},
		"musicbrainzartistid": []string{"9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"},
		"art":                 map[string]string{"thumb": "image://who/"},
	})
	for _, ref := range []string{"image://cover/", "image://back/", "image://who/"} {
		h.kodi.image(t, ref)
	}
	h.cfg.SetScraperKodiMedia([]string{"boxart", "boxartback", "thumbnail"})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMusicTrack, 1, path(shared.SchemeKodiSong, 3, "The Who - Song"))
	db.Add(systemdefs.SystemMusicAlbum, 2, path(shared.SchemeKodiAlbum, 4, "The Who - Who's Next (1971)"))
	db.Add(systemdefs.SystemMusicArtist, 3, path(shared.SchemeKodiArtist, 6, "The Who"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 3)

	song := writes[1]
	assert.Equal(t, []string{"pop-rock"}, scrapertest.TitleTags(song, tags.TagTypeMusicGenre))
	assert.Equal(t, []string{"hard-rock"}, scrapertest.TitleTags(song, tags.TagTypeMusicStyle))
	assert.Equal(t, []string{"brash"}, scrapertest.TitleTags(song, tags.TagTypeMusicMood))
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeArtist))
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeAlbumArtist))
	assert.Equal(t, []string{"whos-next"}, scrapertest.TitleTags(song, tags.TagTypeAlbum))
	assert.Equal(t, "6f9c9b63-1d5b-4a63-9e3d-1c2b3a4d5e6f",
		scrapertest.PropText(song.TitleProps, tags.TagPropertyMusicBrainzID))
	assert.NotEmpty(t, scrapertest.PropText(song.MediaProps, tags.TagPropertyImageBoxart), "the album's cover")

	album := writes[2]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(album, tags.TagTypeAlbumArtist))
	assert.Equal(t, []string{"hard-rock"}, scrapertest.TitleTags(album, tags.TagTypeMusicStyle))
	assert.Equal(t, []string{"revolution"}, scrapertest.TitleTags(album, tags.TagTypeMusicTheme))
	assert.Equal(t, []string{"90"}, scrapertest.TitleTags(album, tags.TagTypeRating))
	assert.NotEmpty(t, scrapertest.TitleTags(album, tags.TagTypeCredit), "the record label")
	assert.Equal(t, scrapertest.PropText(song.MediaProps, tags.TagPropertyImageBoxart),
		scrapertest.PropText(album.MediaProps, tags.TagPropertyImageBoxart), "one file for one cover")
	assert.NotEmpty(t, scrapertest.PropText(album.MediaProps, tags.TagPropertyImageBoxartBack))

	artist := writes[3]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(artist, tags.TagTypeArtist))
	assert.Equal(t, "9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa",
		scrapertest.PropText(artist.TitleProps, tags.TagPropertyMusicBrainzID))
	assert.NotEmpty(t, scrapertest.PropText(artist.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Equal(t, 3, h.kodi.imageCalls())
}

func TestScrapeFillMissingSkipsUnchangedLibrary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film (2001)"))

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.Len(t, db.Writes, 1)
	require.NotEmpty(t, db.Fingerprints[systemdefs.SystemMovie])

	updates := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Zero(t, updates[len(updates)-1].Processed)
	assert.Len(t, db.Writes, 1, "an unchanged library is not read again")

	changed := richMovie()
	changed["plot"] = "A new story."
	h.kodi.list("VideoLibrary.GetMovies", "movies", changed)
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.Len(t, db.Writes, 2, "an edit on the server is read")
	assert.Equal(t, "A new story.", scrapertest.PropText(db.Writes[1].Write.TitleProps, tags.TagPropertyDescription))
	assert.True(t, db.Writes[1].Write.FillMissing)
}

// A fill-missing run after one that skipped images, or with another media
// list, is not passed over as unchanged.
func TestScrapeFillMissingRereadsForImageSettings(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	h.kodi.image(t, "image://poster%2ejpg/")
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film (2001)"))

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.Len(t, db.Writes, 1)
	require.NotEmpty(t, db.Fingerprints[systemdefs.SystemMovie])
	assert.Zero(t, h.kodi.imageCalls())

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.Len(t, db.Writes, 2, "images now asked for are fetched")
	assert.NotEmpty(t, scrapertest.PropText(db.Writes[1].Write.MediaProps, tags.TagPropertyImagePoster))

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Len(t, db.Writes, 2, "the same settings again are passed over")

	h.cfg.SetScraperKodiMedia([]string{"boxart", "banner"})
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Len(t, db.Writes, 3, "another media list is read again")
}

// A resumed forced or fill-missing run passes over the rows its earlier
// attempt wrote, which saw an older library, so it records no state.
func TestScrapeResumedRunLeavesStateOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemeKodiMovie, 13, "Other Film"))
	db.RunDone = map[int64]struct{}{1: {}}

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true, RunID: "run-1"})
	writes := db.ByMedia()
	assert.NotContains(t, writes, int64(1), "the earlier attempt's row is passed over")
	assert.Empty(t, db.Fingerprints[systemdefs.SystemMovie])
}

// A system with nothing indexed from Kodi does not ask the server.
func TestScrapeSystemWithoutKodiRowsDoesNotConnect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, "/media/movies/Other.mkv")
	db.Media[systemdefs.SystemMovie] = append(db.Media[systemdefs.SystemMovie], database.MediaWithFullPath{
		DBID: 2, MediaTitleDBID: 1002, Path: path(shared.SchemeKodiMovie, 12, "Gone"),
		SystemID: systemdefs.SystemMovie, IsMissing: true,
	})
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	h.kodi.mu.Lock()
	defer h.kodi.mu.Unlock()
	assert.Empty(t, h.kodi.requests)
}

// A server that refused artwork for one section is asked again for the next.
func TestScrapeImageFailureResetsPerSection(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	h.kodi.list("VideoLibrary.GetTVShows", "tvshows", map[string]any{
		"tvshowid": 5, "title": "The Show", "art": map[string]string{"poster": "image://show-poster/"},
	})
	h.kodi.status["image://poster%2ejpg/"] = http.StatusUnauthorized
	h.kodi.image(t, "image://show-poster/")
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	db.Add(systemdefs.SystemTVShow, 2, path(shared.SchemeKodiShow, 5, "The Show"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	assert.Empty(t, writes[1].Sentinel.Type, "the movie's art is retried")
	assert.NotEmpty(t, scrapertest.PropText(writes[2].MediaProps, tags.TagPropertyImagePoster))
}

func TestScrapeOrdinaryRunSkipsScrapedRows(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film (2001)"))
	h.scrape(t, db, scraper.ScrapeOptions{})
	h.scrape(t, db, scraper.ScrapeOptions{})
	assert.Len(t, db.Writes, 1)
	h.scrape(t, db, scraper.ScrapeOptions{Force: true})
	assert.Len(t, db.Writes, 2, "a forced run writes again")
}

func TestScrapeSkipImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	h.kodi.image(t, "image://poster%2ejpg/")
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film (2001)"))
	h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true})
	require.Len(t, db.Writes, 1)
	w := db.Writes[0].Write
	assert.True(t, w.SkipImages)
	assert.Empty(t, w.MediaProps)
	assert.NotEmpty(t, w.TitleTags)
	assert.Zero(t, h.kodi.imageCalls())
}

// Artwork Kodi no longer has is skipped and the row is done; artwork that
// failed for now leaves the row and the system open for the next run.
func TestScrapeArtworkFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	movie := richMovie()
	movie["art"] = map[string]string{"poster": "image://gone/"}
	other := richMovie()
	other["movieid"] = 13
	other["art"] = map[string]string{"poster": "image://broken/"}
	h.kodi.list("VideoLibrary.GetMovies", "movies", movie, other)
	h.kodi.status["image://broken/"] = http.StatusInternalServerError
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemeKodiMovie, 13, "Other Film"))

	updates := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	assert.NotEmpty(t, writes[1].Sentinel.Type, "missing art does not hold the row open")
	assert.Empty(t, writes[2].Sentinel.Type, "failed art is retried")
	assert.NotEmpty(t, scrapertest.TitleTags(writes[2], tags.TagTypeFilmGenre), "text still lands")
	assert.Empty(t, db.Fingerprints[systemdefs.SystemMovie], "the system is not done")
	hasRowErr := slices.ContainsFunc(updates, func(u scraper.ScrapeUpdate) bool { return u.Err != nil })
	assert.True(t, hasRowErr)
}

func TestScrapeLowSpaceKeepsText(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.free = 0
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	h.kodi.image(t, "image://poster%2ejpg/")
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	require.Len(t, db.Writes, 1)
	assert.NotEmpty(t, db.Writes[0].Write.TitleTags)
	assert.Empty(t, db.Writes[0].Write.Sentinel.Type)
	assert.Zero(t, h.kodi.imageCalls())
}

// A Kodi that has closed since the index ends the run with a log line, and
// its login never reaches an error.
func TestScrapeUnreachableServer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	h.server = "http://kodi:hunter2@" + addr + "/jsonrpc"
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	for _, u := range updates {
		require.NoError(t, u.FatalErr)
		if u.Err != nil {
			assert.NotContains(t, u.Err.Error(), "hunter2")
		}
	}
	assert.Empty(t, db.Writes)
}

func TestScrapeCredentialsStayOutOfStoredPaths(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u, err := url.Parse(h.server)
	require.NoError(t, err)
	u.User = url.UserPassword("kodi", "hunter2")
	h.server = u.String()
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	h.kodi.image(t, "image://poster%2ejpg/")
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	h.scrape(t, db, scraper.ScrapeOptions{})
	require.Len(t, db.Writes, 1)
	for _, p := range db.Writes[0].Write.MediaProps {
		assert.NotContains(t, p.Text, "hunter2")
		assert.NotContains(t, p.Text, "kodi:")
	}
	files, err := afero.Glob(h.fs, mediaDir+"/*/*/*")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		assert.NotContains(t, f, "hunter2")
	}
}

func TestScrapeScoped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	db := scrapertest.NewLibraryDB()
	p := path(shared.SchemeKodiMovie, 12, "Big Film")
	db.Scoped = []database.MediaFullRow{{
		Media:  database.Media{DBID: 1, MediaTitleDBID: 10, Path: p},
		Title:  database.MediaTitle{DBID: 10, Name: "Big Film", Slug: "bigfilm"},
		System: database.System{DBID: 7, SystemID: systemdefs.SystemMovie},
	}}
	scope := &database.ScrapeScope{SystemID: systemdefs.SystemMovie, Path: p, MediaID: 1}
	updates := h.scrape(t, db, scraper.ScrapeOptions{Scope: scope, SkipImages: true})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 1, final.Matched)
	require.Len(t, db.Writes, 1)
	assert.Equal(t, int64(10), db.Writes[0].MediaTitleDBID)
}

// A scoped row whose artwork failed still lands, and the failure is
// reported.
func TestScrapeScopedReportsArtworkFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	movie := richMovie()
	movie["art"] = map[string]string{"poster": "image://broken/"}
	h.kodi.list("VideoLibrary.GetMovies", "movies", movie)
	h.kodi.status["image://broken/"] = http.StatusInternalServerError
	db := scrapertest.NewLibraryDB()
	p := path(shared.SchemeKodiMovie, 12, "Big Film")
	db.Scoped = []database.MediaFullRow{{
		Media:  database.Media{DBID: 1, MediaTitleDBID: 10, Path: p},
		Title:  database.MediaTitle{DBID: 10, Name: "Big Film", Slug: "bigfilm"},
		System: database.System{DBID: 7, SystemID: systemdefs.SystemMovie},
	}}
	scope := &database.ScrapeScope{SystemID: systemdefs.SystemMovie, Path: p, MediaID: 1}
	updates := h.scrape(t, db, scraper.ScrapeOptions{Scope: scope})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	require.Len(t, db.Writes, 1)
	assert.Empty(t, db.Writes[0].Write.Sentinel.Type)
	var srcErr *scraper.SourceError
	hasRowErr := slices.ContainsFunc(updates, func(u scraper.ScrapeUpdate) bool { return errors.As(u.Err, &srcErr) })
	assert.True(t, hasRowErr)
}

func TestScrapeOnlyRequestedSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.kodi.list("VideoLibrary.GetMovies", "movies", richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeKodiMovie, 12, "Big Film"))
	db.Add(systemdefs.SystemMusicTrack, 2, path(shared.SchemeKodiSong, 3, "Song"))
	h.scrape(t, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemMusicTrack}})
	writes := db.ByMedia()
	assert.NotContains(t, writes, int64(1))
	h.kodi.mu.Lock()
	defer h.kodi.mu.Unlock()
	assert.NotContains(t, h.kodi.requests, "VideoLibrary.GetMovies")
}

func TestScrapeRejectsBadOptions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := NewPlatformScraper()
	ch := make(chan scraper.ScrapeUpdate, 1)
	db := &database.Database{MediaDB: scrapertest.NewLibraryDB()}
	require.Error(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, db,
		scraper.ScrapeOptions{Force: true, FillMissing: true}, platforms.ScraperCustomOptions{}, ch))
	require.Error(t, s.Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch))
	require.Error(t, s.Scrape(t.Context(), nil, nil, h.fs, db,
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, ch))
}

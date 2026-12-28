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

package jellyfinlib

import (
	"bytes"
	"encoding/json"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mediaDir  = "/images/jellyfin"
	testToken = "secret-token-hunter2"
	userID    = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
)

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

// gid builds a dashed, upper-case GUID for item n, the form some Jellyfin
// versions and plugins write.
func gid(n int) string {
	s := strings.Repeat("0", 32-len(strconv.Itoa(n))) + strconv.Itoa(n)
	return strings.ToUpper(s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:])
}

// id is the plain form of gid(n), as the index writes it into paths.
func id(n int) string { return strings.ToLower(strings.ReplaceAll(gid(n), "-", "")) }

// fakeJellyfin answers library reads from canned items by item type and
// serves artwork by path and tag.
type fakeJellyfin struct {
	items    map[string][]map[string]any
	images   map[string][]byte
	status   map[string]int
	srv      *httptest.Server
	requests []string
	listErr  int
	mu       syncutil.Mutex
}

func newFakeJellyfin(t *testing.T) *fakeJellyfin {
	t.Helper()
	f := &fakeJellyfin{items: map[string][]map[string]any{}, images: map[string][]byte{}, status: map[string]int{}}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeJellyfin) list(itemType string, items ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[itemType] = items
}

// image serves a picture for an ImageRef.
func (f *fakeJellyfin) image(t *testing.T, ref string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images[refPath(ref)] = pngBytes(t)
}

// refPath is the request path an ImageRef is fetched at. Jellyfin accepts
// either form of an item ID; the fake answers the plain one, which the
// scraper sends.
func refPath(ref string) string {
	parts := strings.Split(ref, "/")
	return "/Items/" + itemKey(parts[0]) + "/Images/" + parts[1] + "/" + parts[2] + "?tag=" + parts[3]
}

func (f *fakeJellyfin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") == "" || !strings.Contains(r.Header.Get("Authorization"), testToken) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	switch {
	case r.URL.Path == "/Users/Me":
		_ = json.NewEncoder(w).Encode(map[string]string{"Id": userID})
	case r.URL.Path == "/Items" || r.URL.Path == "/Artists/AlbumArtists":
		key := q.Get("IncludeItemTypes")
		if r.URL.Path == "/Artists/AlbumArtists" {
			key = "MusicArtist"
		}
		f.requests = append(f.requests, "list:"+key)
		if f.listErr != 0 {
			w.WriteHeader(f.listErr)
			return
		}
		if s := f.status["list:"+key]; s != 0 {
			w.WriteHeader(s)
			return
		}
		items := f.items[key]
		if items == nil {
			items = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": items, "TotalRecordCount": len(items)})
	case strings.HasPrefix(r.URL.Path, "/Items/"):
		key := r.URL.Path + "?tag=" + q.Get("tag")
		f.requests = append(f.requests, "image:"+key+" max="+q.Get("maxWidth")+"x"+q.Get("maxHeight"))
		body, found := f.images[key]
		switch {
		case f.status[key] != 0:
			w.WriteHeader(f.status[key])
		case !found:
			http.NotFound(w, r)
		default:
			_, _ = w.Write(body)
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeJellyfin) calls(prefix string) []string {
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

type harness struct {
	jf   *fakeJellyfin
	fs   afero.Fs
	cfg  *config.Instance
	free uint64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{jf: newFakeJellyfin(t), fs: afero.NewMemMapFs(), cfg: cfg, free: 1 << 40}
}

func (h *harness) scrape(t *testing.T, db *scrapertest.LibraryDB, opts scraper.ScrapeOptions) []scraper.ScrapeUpdate {
	t.Helper()
	return runScrape(t, h, db, opts, func(*config.Instance, *platforms.Launcher) (*jellyfin.HTTPClient, error) {
		return jellyfin.NewClient(h.jf.srv.URL, testToken, "", "zaparoo-test-device")
	})
}

func runScrape(
	t *testing.T, h *harness, db *scrapertest.LibraryDB, opts scraper.ScrapeOptions,
	client func(*config.Instance, *platforms.Launcher) (*jellyfin.HTTPClient, error),
) []scraper.ScrapeUpdate {
	t.Helper()
	s := libraryserver.NewScraper(definition, &libraryserver.Deps[*jellyfin.HTTPClient]{
		Clock: clockwork.NewRealClock(), Dir: mediaDir,
		FreeSpace: func(string) (uint64, error) { return h.free, nil },
		Client:    client,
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

func path(scheme, itemID, name string) string {
	return virtualpath.CreateVirtualPath(scheme, itemID, name)
}

func richMovie() map[string]any {
	people := make([]map[string]any, 0, 22)
	people = append(people,
		map[string]any{"Name": "Jane Doe", "Type": "Director", "Role": "Director"},
		map[string]any{"Name": "John Roe", "Type": "Writer"})
	for i := 1; i <= 20; i++ {
		people = append(people, map[string]any{"Name": "Actor " + strconv.Itoa(i), "Type": "Actor", "Role": "Role"})
	}
	return map[string]any{
		"Id": gid(12), "Name": "Big Film", "Type": "Movie", "Overview": "A long story.",
		"Taglines": []string{"It is big."}, "RunTimeTicks": 72_600_000_000, "ProductionYear": 2001,
		"Genres": []string{"Science Fiction", "Kitchen Sink"}, "OfficialRating": "PG-13",
		"CommunityRating": 7.46, "CriticRating": 81,
		"People":              people,
		"Studios":             []map[string]any{{"Name": "Big Studio", "Id": gid(900)}},
		"ProductionLocations": []string{"United States of America"},
		"ProviderIds":         map[string]string{"Tmdb": "603", "Imdb": "tt0133093", "Tvdb": "bad"},
		"ImageTags":           map[string]string{"Primary": "p1", "Logo": "l1", "Banner": "b1"},
		"BackdropImageTags":   []string{"bd1", "bd2"},
		"MediaStreams": []map[string]any{
			{"Type": "Video", "Width": 3840, "Height": 1600, "VideoRangeType": "DOVIWithHDR10"},
			{"Type": "Video", "Width": 640, "Height": 480},
			{"Type": "Audio", "Channels": 8, "Language": "eng", "Codec": "dts", "Profile": "DTS-HD MA"},
			{"Type": "Audio", "Channels": 6, "Language": "ger"},
			{"Type": "Subtitle", "Language": "eng"},
			{"Type": "Subtitle", "Language": "fre"},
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
		shared.LauncherJellyfinMovie, shared.LauncherJellyfinTVShow, shared.LauncherJellyfinTVEpisode,
		shared.LauncherJellyfinAlbum, shared.LauncherJellyfinArtist, shared.LauncherJellyfinSong,
	}, s.AutoScrapeLaunchers)
	assert.ElementsMatch(t, []string{
		systemdefs.SystemMovie, systemdefs.SystemTVShow, systemdefs.SystemTVEpisode,
		systemdefs.SystemMusicAlbum, systemdefs.SystemMusicArtist, systemdefs.SystemMusicTrack,
	}, SupportedSystems())
}

func TestItemKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, id(5), itemKey(gid(5)))
	assert.Equal(t, id(5), itemKey(" "+id(5)+" "))
}

func TestScrapeMovie(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Movie", richMovie())
	for _, ref := range []string{
		jellyfin.ImageRef(gid(12), "Primary", 0, "p1"), jellyfin.ImageRef(gid(12), "Backdrop", 0, "bd1"),
		jellyfin.ImageRef(gid(12), "Logo", 0, "l1"),
	} {
		h.jf.image(t, ref)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film (2001)"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemeJellyfinMovie, id(99), "Gone Film"))
	db.Add(systemdefs.SystemMovie, 3, "/media/movies/Other.mkv")

	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 1, final.Matched, "the dashed upper-case ID matches the indexed path")
	assert.Equal(t, 1, final.Skipped, "the movie Jellyfin no longer has")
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
	assert.Equal(t, []string{"81"}, scrapertest.TitleTags(w, tags.TagTypeCriticRating))
	assert.Equal(t, []string{"jane-doe"}, scrapertest.TitleTags(w, tags.TagTypeDirector))
	assert.Equal(t, []string{"john-roe"}, scrapertest.TitleTags(w, tags.TagTypeWriter))
	assert.Equal(t, []string{string(tags.NormalizeCompanyName("Big Studio"))},
		scrapertest.TitleTags(w, tags.TagTypeCredit))
	assert.Equal(t, []string{"us"}, scrapertest.TitleTags(w, tags.TagTypeCountry))
	castTags := scrapertest.TitleTags(w, tags.TagTypeCast)
	require.Len(t, castTags, libraryserver.MaxCastTags)
	assert.Equal(t, "actor-1", castTags[0], "billing order")
	castProp := strings.Split(scrapertest.PropText(w.TitleProps, tags.TagPropertyCast), "\n")
	assert.Len(t, castProp, 20)

	assert.Equal(t, "A long story.", scrapertest.PropText(w.TitleProps, tags.TagPropertyDescription))
	assert.Equal(t, "It is big.", scrapertest.PropText(w.TitleProps, tags.TagPropertyTagline))
	assert.Equal(t, "121", scrapertest.PropText(w.TitleProps, tags.TagPropertyRuntime))
	assert.Equal(t, "603", scrapertest.PropText(w.TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "tt0133093", scrapertest.PropText(w.TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, scrapertest.PropText(w.TitleProps, tags.TagPropertyTVDBID), "not a TVDB ID")

	assert.Equal(t, []string{"4k"}, scrapertest.MediaTags(w, tags.TagTypeResolution), "the first picture only")
	assert.Equal(t, []string{"dolbyvision", "hdr10"}, scrapertest.MediaTags(w, tags.TagTypeHDR))
	assert.Equal(t, []string{"7-1", "5-1"}, scrapertest.MediaTags(w, tags.TagTypeAudioChannels))
	assert.Equal(t, []string{"dtshd"}, scrapertest.MediaTags(w, tags.TagTypeAudioCodec))
	assert.Equal(t, []string{"en", "de"}, scrapertest.MediaTags(w, tags.TagTypeAudioLang))
	assert.Equal(t, []string{"en", "fr"}, scrapertest.MediaTags(w, tags.TagTypeSubtitle))

	poster := scrapertest.PropText(w.MediaProps, tags.TagPropertyImagePoster)
	assert.True(t, strings.HasPrefix(poster, config.ImagePath(ImageDir)+"/"), poster)
	assert.NotEmpty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageFanart))
	assert.NotEmpty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageWheel))
	assert.Empty(t, scrapertest.PropText(w.MediaProps, tags.TagPropertyImageBanner),
		"banner is not in the default media list")
	images := h.jf.calls("image:")
	require.Len(t, images, 3)
	for _, call := range images {
		assert.True(t, strings.HasSuffix(call, " max=1280x1280"), "Jellyfin scales to max_image_size: %s", call)
	}
}

// Episodes inherit their series' genres, studio, rating and art, and share
// one file for it.
func TestScrapeEpisodesShareSeriesArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Series", map[string]any{
		"Id": gid(5), "Name": "The Show", "Type": "Series", "Genres": []string{"Drama", "Action & Adventure"},
		"Studios": []map[string]any{{"Name": "HBO"}}, "OfficialRating": "TV-MA",
		"ImageTags": map[string]string{"Primary": "sp"},
	})
	episode := func(n int) map[string]any {
		return map[string]any{
			"Id": gid(n), "Name": "Ep", "Type": "Episode", "SeriesId": id(5), "Overview": "Things happen.",
			"PremiereDate": "2011-04-17T00:00:00.0000000Z", "RunTimeTicks": 33_000_000_000,
			"People":                  []map[string]any{{"Name": "A Director", "Type": "Director"}},
			"ImageTags":               map[string]string{"Primary": "ep" + strconv.Itoa(n)},
			"SeriesPrimaryImageTag":   "sp",
			"ParentLogoItemId":        id(5),
			"ParentLogoImageTag":      "sl",
			"ParentBackdropItemId":    id(5),
			"ParentBackdropImageTags": []string{"sb"},
		}
	}
	h.jf.list("Episode", episode(1), episode(2))
	for _, ref := range []string{
		jellyfin.ImageRef(id(5), "Primary", 0, "sp"), jellyfin.ImageRef(id(5), "Logo", 0, "sl"),
		jellyfin.ImageRef(id(5), "Backdrop", 0, "sb"),
		jellyfin.ImageRef(gid(1), "Primary", 0, "ep1"), jellyfin.ImageRef(gid(2), "Primary", 0, "ep2"),
	} {
		h.jf.image(t, ref)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemTVEpisode, 1, path(shared.SchemeJellyfinEpisode, id(1), "The Show S01E01"))
	db.Add(systemdefs.SystemTVEpisode, 2, path(shared.SchemeJellyfinEpisode, id(2), "The Show S01E02"))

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

	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster))
	assert.Equal(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImagePoster), "one file for the series poster")
	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageWheel), "the series logo")
	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageFanart), "the series backdrop")
	assert.NotEqual(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageThumbnail),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Len(t, h.jf.calls("image:"), 5, "shared art is downloaded once")
}

func TestScrapeMusic(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Audio", map[string]any{
		"Id": gid(3), "Name": "Song", "Type": "Audio", "Artists": []string{"The Who"},
		"AlbumArtists": []map[string]any{{"Name": "The Who", "Id": gid(8)}}, "Album": "Who's Next",
		"AlbumId": gid(4), "AlbumPrimaryImageTag": "cover", "Genres": []string{"Rock"}, "ProductionYear": 1971,
		"ProviderIds": map[string]string{"MusicBrainzTrack": "6F9C9B63-1D5B-4A63-9E3D-1C2B3A4D5E6F"},
	})
	h.jf.list("MusicAlbum", map[string]any{
		"Id": gid(4), "Name": "Who's Next", "Type": "MusicAlbum", "Genres": []string{"Rock"},
		"AlbumArtists": []map[string]any{{"Name": "The Who"}}, "Studios": []map[string]any{{"Name": "Track Record"}},
		"Overview": "An album.", "CommunityRating": 9.0, "ProductionYear": 1971,
		"ProviderIds": map[string]string{"MusicBrainzAlbum": "5d4f3f8e-2a1b-4c3d-9e8f-7a6b5c4d3e2f"},
		"ImageTags":   map[string]string{"Primary": "cover", "BoxRear": "back"},
	})
	h.jf.list("MusicArtist", map[string]any{
		"Id": gid(8), "Name": "The Who", "Type": "MusicArtist", "Overview": "A band.",
		"ProviderIds": map[string]string{"MusicBrainzArtist": "9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"},
		"ImageTags":   map[string]string{"Primary": "face"},
	}, map[string]any{"Id": gid(9), "Name": "Various Artists", "Type": "MusicArtist"})
	h.jf.image(t, jellyfin.ImageRef(gid(4), "Primary", 0, "cover"))
	h.jf.image(t, jellyfin.ImageRef(gid(8), "Primary", 0, "face"))
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMusicTrack, 1, path(shared.SchemeJellyfinSong, id(3), "The Who - Song"))
	db.Add(systemdefs.SystemMusicAlbum, 2, path(shared.SchemeJellyfinAlbum, id(4), "Who's Next"))
	db.Add(systemdefs.SystemMusicArtist, 3, path(shared.SchemeJellyfinArtist, id(8), "The Who"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 3)

	song := writes[1]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeArtist))
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeAlbumArtist))
	assert.Equal(t, []string{"whos-next"}, scrapertest.TitleTags(song, tags.TagTypeAlbum))
	assert.Equal(t, []string{"pop-rock"}, scrapertest.TitleTags(song, tags.TagTypeMusicGenre))
	assert.Equal(t, []string{"1971"}, scrapertest.TitleTags(song, tags.TagTypeYear))
	assert.Equal(t, "6f9c9b63-1d5b-4a63-9e3d-1c2b3a4d5e6f",
		scrapertest.PropText(song.TitleProps, tags.TagPropertyMusicBrainzID))
	songCover := scrapertest.PropText(song.MediaProps, tags.TagPropertyImageBoxart)
	assert.NotEmpty(t, songCover, "the album's cover")

	album := writes[2]
	assert.Equal(t, "An album.", scrapertest.PropText(album.TitleProps, tags.TagPropertyDescription))
	assert.Equal(t, []string{"90"}, scrapertest.TitleTags(album, tags.TagTypeRating))
	assert.NotEmpty(t, scrapertest.TitleTags(album, tags.TagTypeCredit), "the record label")
	assert.Equal(t, songCover, scrapertest.PropText(album.MediaProps, tags.TagPropertyImageBoxart),
		"the song and album share one cover file")

	artist := writes[3]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(artist, tags.TagTypeArtist))
	assert.Equal(t, "9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa",
		scrapertest.PropText(artist.TitleProps, tags.TagPropertyMusicBrainzID))
	assert.NotEmpty(t, scrapertest.PropText(artist.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Len(t, h.jf.calls("image:"), 2)
}

func TestScrapeFillMissingSkipsUnchangedLibrary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Movie", richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film (2001)"))

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.Len(t, db.Writes, 1)
	require.NotEmpty(t, db.Fingerprints[systemdefs.SystemMovie])

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	assert.Len(t, db.Writes, 1, "an unchanged library is not written again")

	changed := richMovie()
	changed["Overview"] = "A new story."
	h.jf.list("Movie", changed)
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.Len(t, db.Writes, 2, "an edit on the server is read")
	assert.Equal(t, "A new story.", scrapertest.PropText(db.Writes[1].Write.TitleProps, tags.TagPropertyDescription))

	h.cfg.SetScraperJellyfinMedia([]string{"poster"})
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Len(t, db.Writes, 3, "another media list is read again")
}

// Art Jellyfin does not have is skipped; a refused download leaves the row
// to be retried and stops downloads for the section.
func TestScrapeArtworkFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	movie := richMovie()
	movie["BackdropImageTags"] = nil
	movie["ImageTags"] = map[string]string{"Primary": "missing"}
	other := richMovie()
	other["Id"] = gid(13)
	other["BackdropImageTags"] = nil
	other["ImageTags"] = map[string]string{"Primary": "refused"}
	h.jf.list("Movie", movie, other)
	h.jf.status[refPath(jellyfin.ImageRef(gid(13), "Primary", 0, "refused"))] = http.StatusUnauthorized
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemeJellyfinMovie, id(13), "Other Film"))

	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	assert.NotEmpty(t, writes[1].Sentinel.Type, "missing art is not retried")
	assert.Empty(t, scrapertest.PropText(writes[1].MediaProps, tags.TagPropertyImagePoster))
	assert.Empty(t, writes[2].Sentinel.Type, "refused art is retried")
	assert.NotEmpty(t, scrapertest.TitleTags(writes[2], tags.TagTypeFilmGenre), "the text still lands")
}

func TestScrapeUnreachableServer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.listErr = http.StatusServiceUnavailable
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr, "a server that is down is a warning")
	assert.Empty(t, db.Writes)
}

func TestScrapeCollectionListFailureWritesNoMovies(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Movie", richMovie())
	h.jf.status["list:BoxSet"] = http.StatusServiceUnavailable
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film (2001)"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{Force: true})
	require.NoError(t, updates[len(updates)-1].FatalErr, "a server that fails a read is a warning")
	assert.Empty(t, db.Writes, "films written without their collections would lose them")
}

func TestScrapeRejectedTokenIsAFault(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film"))
	updates := runScrape(t, h, db, scraper.ScrapeOptions{},
		func(*config.Instance, *platforms.Launcher) (*jellyfin.HTTPClient, error) {
			return jellyfin.NewClient(h.jf.srv.URL, "stale-token", "", "dev")
		})
	err := updates[len(updates)-1].FatalErr
	require.ErrorIs(t, err, jellyfin.ErrUnauthorized, "the user has to link the server again")
	assert.NotContains(t, err.Error(), "stale-token")
	assert.Empty(t, db.Writes)
}

// A server no longer set up or linked is passed over, as the launcher's
// scanner passes it over.
func TestNewClientNotLinkedIsUnreachable(t *testing.T) {
	t.Parallel()
	launcher := jellyfin.NewJellyfinMovieLauncher()

	_, err := newClient(nil, &launcher)
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	require.ErrorIs(t, err, jellyfin.ErrNotConfigured)

	defaults := config.BaseDefaults
	defaults.Launchers.Default = []config.LaunchersDefault{{
		Launcher: shared.LauncherGroupJellyfin, ServerURL: "http://jellyfin.invalid:8096",
	}}
	cfg, err := config.NewConfigWithFs(t.TempDir(), defaults, afero.NewMemMapFs())
	require.NoError(t, err)
	_, err = newClient(cfg, &launcher)
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	require.ErrorIs(t, err, jellyfin.ErrNotLinked)
}

func TestScrapeTokenStaysOutOfStoredPaths(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Movie", richMovie())
	h.jf.image(t, jellyfin.ImageRef(gid(12), "Primary", 0, "p1"))
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film"))
	h.scrape(t, db, scraper.ScrapeOptions{})
	require.Len(t, db.Writes, 1)
	for _, p := range db.Writes[0].Write.MediaProps {
		assert.NotContains(t, p.Text, testToken)
	}
	files, err := afero.Glob(h.fs, mediaDir+"/*/*/*")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		assert.NotContains(t, f, testToken)
	}
}

func TestScrapeScoped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.jf.list("Movie", richMovie())
	db := scrapertest.NewLibraryDB()
	p := path(shared.SchemeJellyfinMovie, id(12), "Big Film")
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

func TestScrapeOnlyRequestedSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemeJellyfinMovie, id(12), "Big Film"))
	db.Add(systemdefs.SystemMusicTrack, 2, path(shared.SchemeJellyfinSong, id(3), "Song"))
	h.scrape(t, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemMusicTrack}})
	assert.Equal(t, []string{"list:Audio"}, h.jf.calls("list:"))
}

func TestScrapeRejectsBadOptions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := NewPlatformScraper()
	ch := make(chan scraper.ScrapeUpdate, 1)
	db := &database.Database{MediaDB: scrapertest.NewLibraryDB()}
	err := s.Scrape(t.Context(), h.cfg, nil, h.fs, db,
		scraper.ScrapeOptions{Force: true, FillMissing: true}, platforms.ScraperCustomOptions{}, ch)
	require.Error(t, err)
	assert.NotErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
}

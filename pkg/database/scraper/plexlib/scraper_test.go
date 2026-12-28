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

package plexlib

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mediaDir  = "/images/plex"
	testToken = "secret-token-hunter2"
)

// Library sections of the fake server and the item types they hold.
const (
	movieSection = "1"
	showSection  = "2"
	musicSection = "3"
)

//nolint:gochecknoglobals // Fixed test tables.
var (
	sectionTypes = map[string]string{movieSection: "movie", showSection: "show", musicSection: "artist"}
	typeNumbers  = map[string]string{
		"movie": "1", "show": "2", "episode": "4", "artist": "8", "album": "9", "track": "10",
	}
)

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

// fakePlex is a Plex server whose section listings give short items, except
// tracks, and whose metadata endpoint gives full ones, as Plex does. Artwork
// is served through the photo transcoder by image path.
type fakePlex struct {
	srv      *httptest.Server
	listed   map[string][]map[string]any // section key -> listing items
	full     map[string]map[string]any   // rating key -> full item
	images   map[string][]byte           // image path -> body
	status   map[string]int              // image path -> status
	requests []string
	listErr  int
	mu       syncutil.Mutex
}

// newFakePlex starts a server. It holds no token for it; a test stores the
// one it needs.
func newFakePlex(t *testing.T) *fakePlex {
	t.Helper()
	f := &fakePlex{
		listed: map[string][]map[string]any{}, full: map[string]map[string]any{},
		images: map[string][]byte{}, status: map[string]int{},
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

// add puts items in a section, replacing any item with the same key.
func (f *fakePlex) add(section string, items ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, item := range items {
		key := fmt.Sprint(item["ratingKey"])
		listed := item
		if item["type"] != "track" {
			listed = map[string]any{"ratingKey": key, "type": item["type"], "title": item["title"]}
		}
		kept := f.listed[section][:0]
		for _, it := range f.listed[section] {
			if it["ratingKey"] != key {
				kept = append(kept, it)
			}
		}
		f.listed[section] = append(kept, listed)
		f.full[key] = item
	}
}

// image serves a picture at an image path.
func (f *fakePlex) image(t *testing.T, ref string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images[ref] = pngBytes(t)
}

func (f *fakePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Plex-Token") != testToken || r.URL.Query().Get("X-Plex-Token") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	if r.URL.Path == "/photo/:/transcode" {
		ref := q.Get("url")
		f.requests = append(f.requests,
			"image:"+ref+" size="+q.Get("width")+"x"+q.Get("height")+" format="+q.Get("format"))
		body, found := f.images[ref]
		switch {
		case f.status[ref] != 0:
			w.WriteHeader(f.status[ref])
		case !found:
			http.NotFound(w, r)
		default:
			_, _ = w.Write(body)
		}
		return
	}
	if f.listErr != 0 {
		w.WriteHeader(f.listErr)
		return
	}
	write := func(container map[string]any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": container})
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/library/sections":
		sections := make([]map[string]any, 0, len(sectionTypes))
		for _, key := range []string{movieSection, showSection, musicSection} {
			sections = append(sections, map[string]any{"key": key, "type": sectionTypes[key], "title": "S" + key})
		}
		write(map[string]any{"Directory": sections})
	case len(parts) == 4 && parts[1] == "sections" && parts[3] == "all":
		f.requests = append(f.requests, "list:"+parts[2]+":"+q.Get("type"))
		items := []map[string]any{}
		for _, it := range f.listed[parts[2]] {
			if typeNumbers[it["type"].(string)] == q.Get("type") {
				items = append(items, it)
			}
		}
		start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
		size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
		start = min(start, len(items))
		write(map[string]any{"Metadata": items[start:min(start+size, len(items))], "totalSize": len(items)})
	case len(parts) == 3 && parts[1] == "metadata":
		f.requests = append(f.requests, "metadata:"+parts[2])
		items := []map[string]any{}
		for _, key := range strings.Split(parts[2], ",") {
			if it, ok := f.full[key]; ok {
				items = append(items, it)
			}
		}
		write(map[string]any{"Metadata": items})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakePlex) calls(prefix string) []string {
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
	px   *fakePlex
	fs   afero.Fs
	cfg  *config.Instance
	free uint64
}

// newHarness starts a server and stores the token it accepts.
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := newBareHarness(t)
	t.Cleanup(config.AddAuthEntryForTesting(h.px.srv.URL, config.CredentialEntry{Bearer: testToken}))
	return h
}

// newBareHarness starts a server with no token stored for it.
func newBareHarness(t *testing.T) *harness {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	return &harness{px: newFakePlex(t), fs: afero.NewMemMapFs(), cfg: cfg, free: 1 << 40}
}

func (h *harness) scrape(t *testing.T, db *scrapertest.LibraryDB, opts scraper.ScrapeOptions) []scraper.ScrapeUpdate {
	t.Helper()
	s := libraryserver.NewScraper(definition, &libraryserver.Deps[*plex.Client]{
		Clock: clockwork.NewRealClock(), Dir: mediaDir,
		FreeSpace: func(string) (uint64, error) { return h.free, nil },
		Client: func(*config.Instance, *platforms.Launcher) (*plex.Client, error) {
			return plex.NewClient(h.px.srv.URL, "http://clients.invalid", "zaparoo-test", "", h.px.srv.Client()), nil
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

func path(scheme, ratingKey, name string) string {
	return virtualpath.CreateVirtualPath(scheme, ratingKey, name)
}

func ref(key, kind, version string) string {
	return "/library/metadata/" + key + "/" + kind + "/" + version
}

func tagList(names ...string) []map[string]any {
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"tag": n})
	}
	return out
}

func richMovie() map[string]any {
	roles := make([]string, 0, 20)
	for i := 1; i <= 20; i++ {
		roles = append(roles, "Actor "+strconv.Itoa(i))
	}
	return map[string]any{
		"ratingKey": "12", "type": "movie", "title": "Big Film", "summary": "A long story.",
		"tagline": "It is big.", "duration": 7_260_000, "year": 2001, "contentRating": "PG-13",
		"Genre":          tagList("Science Fiction", "Kitchen Sink"),
		"audienceRating": 7.46, "rating": 8.1, "ratingImage": "rottentomatoes://image.rating.ripe",
		"Rating": []map[string]any{
			{"image": "rottentomatoes://image.rating.ripe", "value": 8.1, "type": "critic"},
			{"image": "rottentomatoes://image.rating.upright", "value": 7.46, "type": "audience"},
		},
		"Director": tagList("Jane Doe"), "Writer": tagList("John Roe"), "Role": tagList(roles...),
		"studio": "Big Studio", "Country": tagList("United States of America"),
		"guid":  "plex://movie/5d776825880197001ec967c6",
		"Guid":  []map[string]any{{"id": "tmdb://603"}, {"id": "imdb://tt0133093"}, {"id": "tvdb://bad"}},
		"thumb": ref("12", "thumb", "100"), "art": ref("12", "art", "101"), "banner": ref("12", "banner", "102"),
		"Image": []map[string]any{
			{"type": "coverPoster", "url": ref("12", "thumb", "100")},
			{"type": "clearLogo", "url": ref("12", "clearLogo", "103")},
			{"type": "backgroundSquare", "url": ref("12", "squareArt", "104")},
		},
		"Media": []map[string]any{{"width": 3840, "height": 1600, "Part": []map[string]any{{"Stream": []map[string]any{
			{
				"streamType": 1, "width": 3840, "height": 1600, "colorTrc": "smpte2084",
				"DOVIPresent": true, "DOVIBLCompatID": 1,
			},
			{"streamType": 1, "width": 640, "height": 480},
			{"streamType": 2, "channels": 8, "languageCode": "eng", "codec": "dca", "profile": "ma"},
			{"streamType": 2, "channels": 6, "languageCode": "ger"},
			{"streamType": 3, "languageCode": "eng"},
			{"streamType": 3, "languageCode": "fre"},
		}}}}},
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
		shared.LauncherPlexMovie, shared.LauncherPlexTVShow, shared.LauncherPlexTVEpisode,
		shared.LauncherPlexAlbum, shared.LauncherPlexArtist, shared.LauncherPlexSong,
	}, s.AutoScrapeLaunchers)
	assert.ElementsMatch(t, []string{
		systemdefs.SystemMovie, systemdefs.SystemTVShow, systemdefs.SystemTVEpisode,
		systemdefs.SystemMusicAlbum, systemdefs.SystemMusicArtist, systemdefs.SystemMusicTrack,
	}, SupportedSystems())
}

func TestScrapeMovie(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.add(movieSection, richMovie())
	for _, r := range []string{ref("12", "thumb", "100"), ref("12", "art", "101"), ref("12", "clearLogo", "103")} {
		h.px.image(t, r)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film (2001)"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemePlexMovie, "99", "Gone Film"))
	db.Add(systemdefs.SystemMovie, 3, "/media/movies/Other.mkv")

	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	final := updates[len(updates)-1]
	require.NoError(t, final.FatalErr)
	assert.Equal(t, 1, final.Matched)
	assert.Equal(t, 1, final.Skipped, "the movie Plex no longer has")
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
	assert.ElementsMatch(t, []string{
		"image:" + ref("12", "thumb", "100") + " size=1280x1280 format=",
		"image:" + ref("12", "art", "101") + " size=1280x1280 format=",
		"image:" + ref("12", "clearLogo", "103") + " size=1280x1280 format=png",
	}, h.px.calls("image:"), "Plex scales to max_image_size and keeps logos PNG")
}

// Episodes take their show's genres, studio, content rating and art, and
// share one file for it.
func TestScrapeEpisodesShareShowArt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.add(showSection, map[string]any{
		"ratingKey": "5", "type": "show", "title": "The Show", "Genre": tagList("Drama", "Action & Adventure"),
		"studio": "HBO", "contentRating": "TV-MA", "Country": tagList("United Kingdom"),
		"thumb": ref("5", "thumb", "50"),
	})
	episode := func(n int) map[string]any {
		key := strconv.Itoa(n)
		return map[string]any{
			"ratingKey": key, "type": "episode", "title": "Ep", "grandparentRatingKey": "5",
			"grandparentTitle": "The Show", "summary": "Things happen.", "originallyAvailableAt": "2011-04-17",
			"year": 2012, "duration": 3_300_000, "contentRating": "TV-14",
			"Director":         tagList("A Director"),
			"thumb":            ref(key, "thumb", "1"+key),
			"grandparentThumb": ref("5", "thumb", "50"),
			"grandparentArt":   ref("5", "art", "51"),
			"Image":            []map[string]any{{"type": "clearLogo", "url": ref("5", "clearLogo", "52")}},
		}
	}
	h.px.add(showSection, episode(1), episode(2))
	for _, r := range []string{
		ref("5", "thumb", "50"), ref("5", "art", "51"), ref("5", "clearLogo", "52"),
		ref("1", "thumb", "11"), ref("2", "thumb", "12"),
	} {
		h.px.image(t, r)
	}
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemTVEpisode, 1, path(shared.SchemePlexEpisode, "1", "The Show S01E01"))
	db.Add(systemdefs.SystemTVEpisode, 2, path(shared.SchemePlexEpisode, "2", "The Show S01E02"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	one, two := writes[1], writes[2]
	assert.Equal(t, []string{"2011"}, scrapertest.TitleTags(one, tags.TagTypeYear), "the air date over the year")
	assert.Equal(t, []string{"drama", "action", "adventure"}, scrapertest.TitleTags(one, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"ustv:ma"}, scrapertest.TitleTags(one, tags.TagTypeAgeRating), "the show's rating")
	assert.Equal(t, []string{"gb"}, scrapertest.TitleTags(one, tags.TagTypeCountry))
	assert.Equal(t, []string{"a-director"}, scrapertest.TitleTags(one, tags.TagTypeDirector))
	assert.NotEmpty(t, scrapertest.TitleTags(one, tags.TagTypeCredit))
	assert.Equal(t, "55", scrapertest.PropText(one.TitleProps, tags.TagPropertyRuntime))
	assert.Equal(t, "Things happen.", scrapertest.PropText(one.TitleProps, tags.TagPropertyDescription))

	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster))
	assert.Equal(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImagePoster),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImagePoster), "one file for the show poster")
	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageWheel), "the show logo")
	assert.NotEmpty(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageFanart), "the show art")
	assert.NotEqual(t, scrapertest.PropText(one.MediaProps, tags.TagPropertyImageThumbnail),
		scrapertest.PropText(two.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Len(t, h.px.calls("image:"), 5, "shared art is downloaded once")
}

func TestScrapeMusic(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.add(musicSection, map[string]any{
		"ratingKey": "3", "type": "track", "title": "Song", "grandparentTitle": "The Who",
		"parentTitle": "Who's Next", "parentRatingKey": "4", "grandparentRatingKey": "8",
		"parentThumb": ref("4", "thumb", "40"),
		"guid":        "plex://track/5d07cdb6403c640290f6b2a1",
		"Guid":        []map[string]any{{"id": "mbid://6F9C9B63-1D5B-4A63-9E3D-1C2B3A4D5E6F"}},
	}, map[string]any{
		"ratingKey": "4", "type": "album", "title": "Who's Next", "parentTitle": "The Who",
		"Genre": tagList("Rock"), "Style": tagList("Hard Rock"), "Mood": tagList("Energetic"),
		"studio": "Track Record", "summary": "An album.", "rating": 9.0, "year": 1971,
		"thumb": ref("4", "thumb", "40"),
		"Guid":  []map[string]any{{"id": "mbid://5d4f3f8e-2a1b-4c3d-9e8f-7a6b5c4d3e2f"}},
	}, map[string]any{
		"ratingKey": "8", "type": "artist", "title": "The Who", "summary": "A band.",
		"Guid":  []map[string]any{{"id": "mbid://9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"}},
		"thumb": ref("8", "thumb", "80"),
	}, map[string]any{"ratingKey": "9", "type": "artist", "title": "Various Artists"})
	h.px.image(t, ref("4", "thumb", "40"))
	h.px.image(t, ref("8", "thumb", "80"))
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMusicTrack, 1, path(shared.SchemePlexSong, "3", "The Who - Song"))
	db.Add(systemdefs.SystemMusicAlbum, 2, path(shared.SchemePlexAlbum, "4", "Who's Next"))
	db.Add(systemdefs.SystemMusicArtist, 3, path(shared.SchemePlexArtist, "8", "The Who"))
	db.Add(systemdefs.SystemMusicArtist, 4, path(shared.SchemePlexArtist, "9", "Various Artists"))

	h.scrape(t, db, scraper.ScrapeOptions{})
	writes := db.ByMedia()
	require.Len(t, writes, 3, "compilation placeholders are left alone")

	song := writes[1]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeArtist))
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(song, tags.TagTypeAlbumArtist))
	assert.Equal(t, []string{"whos-next"}, scrapertest.TitleTags(song, tags.TagTypeAlbum))
	assert.Equal(t, []string{"pop-rock"}, scrapertest.TitleTags(song, tags.TagTypeMusicGenre), "the album's")
	assert.Equal(t, []string{"hard-rock"}, scrapertest.TitleTags(song, tags.TagTypeMusicStyle))
	assert.Equal(t, []string{"energetic"}, scrapertest.TitleTags(song, tags.TagTypeMusicMood))
	assert.Equal(t, []string{"1971"}, scrapertest.TitleTags(song, tags.TagTypeYear))
	assert.Equal(t, "6f9c9b63-1d5b-4a63-9e3d-1c2b3a4d5e6f",
		scrapertest.PropText(song.TitleProps, tags.TagPropertyMusicBrainzID))
	songCover := scrapertest.PropText(song.MediaProps, tags.TagPropertyImageBoxart)
	assert.NotEmpty(t, songCover, "the album's cover")

	album := writes[2]
	assert.Equal(t, "An album.", scrapertest.PropText(album.TitleProps, tags.TagPropertyDescription))
	assert.Equal(t, []string{"90"}, scrapertest.TitleTags(album, tags.TagTypeRating))
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(album, tags.TagTypeAlbumArtist))
	assert.NotEmpty(t, scrapertest.TitleTags(album, tags.TagTypeCredit), "the record label")
	assert.Equal(t, songCover, scrapertest.PropText(album.MediaProps, tags.TagPropertyImageBoxart),
		"the song and album share one cover file")

	artist := writes[3]
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(artist, tags.TagTypeArtist))
	assert.Equal(t, "9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa",
		scrapertest.PropText(artist.TitleProps, tags.TagPropertyMusicBrainzID))
	assert.NotEmpty(t, scrapertest.PropText(artist.MediaProps, tags.TagPropertyImageThumbnail))
	assert.Len(t, h.px.calls("image:"), 2)
	assert.Empty(t, h.px.calls("metadata:3"), "tracks are read from the listing")
}

func TestScrapeFillMissingSkipsUnchangedLibrary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.add(movieSection, richMovie())
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film (2001)"))

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.Len(t, db.Writes, 1)
	require.NotEmpty(t, db.Fingerprints[systemdefs.SystemMovie])

	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	assert.Len(t, db.Writes, 1, "an unchanged library is not written again")

	changed := richMovie()
	changed["summary"] = "A new story."
	h.px.add(movieSection, changed)
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.Len(t, db.Writes, 2, "an edit on the server is read")
	assert.Equal(t, "A new story.", scrapertest.PropText(db.Writes[1].Write.TitleProps, tags.TagPropertyDescription))

	h.cfg.SetScraperPlexMedia([]string{"poster"})
	h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true})
	assert.Len(t, db.Writes, 3, "another media list is read again")
}

// An edit to a show reaches its episodes on a fill-missing run.
func TestScrapeFillMissingSeesShowEdits(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	show := map[string]any{"ratingKey": "5", "type": "show", "title": "The Show", "Genre": tagList("Drama")}
	h.px.add(showSection, show, map[string]any{
		"ratingKey": "1", "type": "episode", "title": "Ep", "grandparentRatingKey": "5",
	})
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemTVEpisode, 1, path(shared.SchemePlexEpisode, "1", "The Show S01E01"))

	opts := scraper.ScrapeOptions{FillMissing: true, SkipImages: true}
	h.scrape(t, db, opts)
	require.Len(t, db.Writes, 1)
	h.scrape(t, db, opts)
	require.Len(t, db.Writes, 1)

	show["Genre"] = tagList("Western")
	h.px.add(showSection, show)
	h.scrape(t, db, opts)
	require.Len(t, db.Writes, 2)
	assert.Equal(t, []string{"western"}, scrapertest.TitleTags(db.Writes[1].Write, tags.TagTypeFilmGenre))
}

// Art Plex does not have is skipped; a refused download leaves the row to be
// retried and stops downloads for the section.
func TestScrapeArtworkFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	movie := richMovie()
	movie["art"], movie["Image"] = "", nil
	other := richMovie()
	other["ratingKey"] = "13"
	other["thumb"], other["art"], other["Image"] = ref("13", "thumb", "1"), "", nil
	h.px.add(movieSection, movie, other)
	h.px.status[ref("13", "thumb", "1")] = http.StatusUnauthorized
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	db.Add(systemdefs.SystemMovie, 2, path(shared.SchemePlexMovie, "13", "Other Film"))

	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	writes := db.ByMedia()
	require.Len(t, writes, 2)
	assert.NotEmpty(t, writes[1].Sentinel.Type, "missing art is not retried")
	assert.Empty(t, scrapertest.PropText(writes[1].MediaProps, tags.TagPropertyImagePoster))
	assert.Empty(t, writes[2].Sentinel.Type, "refused art is retried")
	assert.NotEmpty(t, scrapertest.TitleTags(writes[2], tags.TagTypeFilmGenre), "the text still lands")
}

// An image reference that is not a Plex image path is never requested.
func TestScrapeIgnoresForeignImageRefs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	movie := richMovie()
	movie["thumb"], movie["art"], movie["Image"] = "http://elsewhere.invalid/x.jpg", "/library/metadata/12/theme/1", nil
	h.px.add(movieSection, movie)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	assert.Empty(t, h.px.calls("image:"))
	require.Len(t, db.Writes, 1)
	assert.Empty(t, scrapertest.PropText(db.Writes[0].Write.MediaProps, tags.TagPropertyImagePoster))
}

func TestScrapeUnreachableServer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.listErr = http.StatusServiceUnavailable
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr, "a server that is down is a warning")
	assert.Empty(t, db.Writes)
}

func TestScrapeRejectedTokenIsAFault(t *testing.T) {
	t.Parallel()
	h := newBareHarness(t)
	t.Cleanup(config.AddAuthEntryForTesting(h.px.srv.URL, config.CredentialEntry{Bearer: "stale-token"}))
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	err := updates[len(updates)-1].FatalErr
	require.ErrorIs(t, err, plex.ErrUnauthorized, "the user has to link Plex again")
	require.NotErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	assert.NotContains(t, err.Error(), "stale-token")
	assert.Empty(t, db.Writes)
}

// A server Core holds no token for is passed over, as the launcher's scanner
// passes it over.
func TestScrapeNotLinkedIsAWarning(t *testing.T) {
	t.Parallel()
	h := newBareHarness(t)
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	updates := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, updates[len(updates)-1].FatalErr)
	assert.Empty(t, db.Writes)
}

func TestScrapeTokenStaysOutOfStoredPaths(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.px.add(movieSection, richMovie())
	h.px.image(t, ref("12", "thumb", "100"))
	db := scrapertest.NewLibraryDB()
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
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
	h.px.add(movieSection, richMovie())
	db := scrapertest.NewLibraryDB()
	p := path(shared.SchemePlexMovie, "12", "Big Film")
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
	db.Add(systemdefs.SystemMovie, 1, path(shared.SchemePlexMovie, "12", "Big Film"))
	db.Add(systemdefs.SystemMusicTrack, 2, path(shared.SchemePlexSong, "3", "Song"))
	h.scrape(t, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemMusicTrack}})
	assert.Equal(t, []string{"list:3:9", "list:3:10"}, h.px.calls("list:"), "the albums, then the tracks")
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
	require.NotErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
}

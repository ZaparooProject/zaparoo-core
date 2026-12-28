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

package plex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const libraryToken = "library-token-hunter2"

// fakeLibrary is a Plex server whose section listings give short items and
// whose metadata endpoint gives full ones, as Plex does.
type fakeLibrary struct {
	*httptest.Server
	listed   map[string][]map[string]any // section key -> listing items
	full     map[string]map[string]any   // rating key -> full item
	images   map[string][]byte           // request URI -> body
	status   map[string]int              // request URI -> status
	sections []Section
	requests []string
	mu       syncutil.Mutex
}

func newFakeLibrary(t *testing.T) *fakeLibrary {
	t.Helper()
	f := &fakeLibrary{
		listed: map[string][]map[string]any{}, full: map[string]map[string]any{},
		images: map[string][]byte{}, status: map[string]int{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	t.Cleanup(config.AddAuthEntryForTesting(f.URL, config.CredentialEntry{Bearer: libraryToken}))
	return f
}

func (f *fakeLibrary) client() *Client {
	return NewClient(f.URL, "http://clients.invalid", testClientID, "", f.Client())
}

// add puts an item in a section: listed with only a title, and full at the
// metadata endpoint.
func (f *fakeLibrary) add(section, sectionType string, item map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	known := false
	for _, s := range f.sections {
		known = known || s.Key == section
	}
	if !known {
		f.sections = append(f.sections, Section{Key: section, Type: sectionType, Title: "Section " + section})
	}
	key := fmt.Sprint(item["ratingKey"])
	f.listed[section] = append(f.listed[section], map[string]any{
		"ratingKey": key, "type": item["type"], "title": item["title"],
	})
	f.full[key] = item
}

func (f *fakeLibrary) calls(prefix string) []string {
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

func (f *fakeLibrary) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.URL.RequestURI())
	if r.Header.Get("X-Plex-Token") != libraryToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if code := f.status[r.URL.RequestURI()]; code != 0 {
		w.WriteHeader(code)
		return
	}
	if body, ok := f.images[r.URL.RequestURI()]; ok {
		_, _ = w.Write(body)
		return
	}
	q := r.URL.Query()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	write := func(items []map[string]any, total int) {
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{
			"Metadata": items, "totalSize": total, "Directory": f.sections,
		}})
	}
	switch {
	case r.URL.Path == "/library/sections":
		write(nil, 0)
	case len(parts) == 4 && parts[1] == "sections" && parts[3] == "all":
		var items []map[string]any
		for _, it := range f.listed[parts[2]] {
			if typeNumber(it["type"].(string)) == q.Get("type") {
				items = append(items, it)
			}
		}
		start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
		size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
		start = min(start, len(items))
		write(items[start:min(start+size, len(items))], len(items))
	case len(parts) == 3 && parts[1] == "metadata":
		var items []map[string]any
		for _, key := range strings.Split(parts[2], ",") {
			if it, ok := f.full[key]; ok {
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			http.NotFound(w, r)
			return
		}
		write(items, len(items))
	default:
		http.NotFound(w, r)
	}
}

func TestLibraryMoviesReadsFullMetadataInBatches(t *testing.T) {
	t.Parallel()
	f := newFakeLibrary(t)
	for i := 1; i <= 150; i++ {
		f.add("1", "movie", map[string]any{
			"ratingKey": strconv.Itoa(i), "type": "movie", "title": "Film " + strconv.Itoa(i),
			"summary": "full", "Genre": []map[string]string{{"tag": "Action"}},
		})
	}
	f.add("1", "movie", map[string]any{"ratingKey": "../9", "type": "movie", "title": "Bad key"})
	f.add("1", "movie", map[string]any{"ratingKey": "500", "type": "movie", "title": " "})
	f.add("2", "show", map[string]any{"ratingKey": "900", "type": "show", "title": "A Show"})

	items, err := f.client().LibraryMovies(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 150)
	assert.Equal(t, "full", items[0].Summary)
	assert.Equal(t, []Tag{{Tag: "Action"}}, items[0].Genre)

	batches := f.calls("/library/metadata/")
	require.Len(t, batches, 2)
	assert.Contains(t, batches[0], "skipRefresh=1")
	assert.Contains(t, batches[0], "includeGuids=1")
	assert.Equal(t, 100, strings.Count(strings.SplitN(batches[0], "?", 2)[0], ",")+1)
	assert.Empty(t, f.calls("/library/sections/2/"), "a show section is not read for movies")
}

func TestLibraryLeavesOutItemsRemovedSinceListing(t *testing.T) {
	t.Parallel()
	f := newFakeLibrary(t)
	f.add("1", "movie", map[string]any{"ratingKey": "1", "type": "movie", "title": "Kept"})
	f.add("1", "movie", map[string]any{"ratingKey": "2", "type": "movie", "title": "Gone"})
	f.mu.Lock()
	delete(f.full, "2")
	f.mu.Unlock()

	items, err := f.client().LibraryMovies(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "1", items[0].RatingKey)

	f.mu.Lock()
	delete(f.full, "1")
	f.mu.Unlock()
	items, err = f.client().LibraryMovies(t.Context())
	require.NoError(t, err, "a batch Plex answers 404 for holds no items")
	assert.Empty(t, items)
}

func TestLibraryTracksUseTheListing(t *testing.T) {
	t.Parallel()
	f := newFakeLibrary(t)
	f.add("3", "artist", map[string]any{"ratingKey": "10", "type": "artist", "title": "Various Artists"})
	f.add("3", "artist", map[string]any{"ratingKey": "11", "type": "artist", "title": "The Who"})
	f.add("3", "artist", map[string]any{"ratingKey": "20", "type": "track", "title": "Song"})

	tracks, err := f.client().LibraryTracks(t.Context())
	require.NoError(t, err)
	require.Len(t, tracks, 1)
	assert.Empty(t, f.calls("/library/metadata/"))

	artists, err := f.client().LibraryArtists(t.Context())
	require.NoError(t, err)
	require.Len(t, artists, 1, "the compilation placeholder is skipped")
	assert.Equal(t, "The Who", artists[0].Title)
}

func TestLibraryRejectedToken(t *testing.T) {
	t.Parallel()
	f := newFakeLibrary(t)
	c := f.client()
	f.mu.Lock()
	f.status["/library/sections"] = http.StatusUnauthorized
	f.mu.Unlock()

	_, err := c.LibraryMovies(t.Context())
	require.ErrorIs(t, err, ErrUnauthorized)
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	assert.NotContains(t, err.Error(), libraryToken)
}

func TestLibraryItemDecodesPlexShapes(t *testing.T) {
	t.Parallel()
	var it LibraryItem
	require.NoError(t, json.Unmarshal([]byte(`{
		"ratingKey": "5", "rating": "7.5", "audienceRating": 8.1, "year": "1999", "duration": 7260000,
		"Media": [{"width": 1920, "height": "1080", "Part": [{"Stream": [
			{"streamType": 1, "DOVIPresent": "1", "DOVIBLCompatID": 1},
			{"streamType": "2", "channels": 6, "languageCode": "eng"},
			{"streamType": 3, "DOVIPresent": true, "languageTag": "fr"}
		]}]}],
		"Image": [{"type": "clearLogo", "url": "/library/metadata/5/clearLogo/1"}]
	}`), &it))
	assert.InDelta(t, 7.5, float64(it.Rating), 0.001)
	assert.InDelta(t, 8.1, float64(it.AudienceRating), 0.001)
	assert.Equal(t, FlexInt(1999), it.Year)
	streams := it.Media[0].Part[0].Stream
	assert.True(t, bool(streams[0].DOVIPresent))
	assert.Equal(t, FlexInt(StreamAudio), streams[1].StreamType)
	assert.True(t, bool(streams[2].DOVIPresent))
	assert.Equal(t, "/library/metadata/5/clearLogo/1", it.ImageURL("clearlogo"))
	assert.Empty(t, it.ImageURL("banner"))

	var flags struct {
		A FlexBool  `json:"a"`
		B FlexBool  `json:"b"`
		C FlexBool  `json:"c"`
		D FlexFloat `json:"d"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"a": 0, "b": "false", "c": null, "d": ""}`), &flags))
	assert.False(t, bool(flags.A) || bool(flags.B) || bool(flags.C))
	assert.Zero(t, flags.D)
	require.Error(t, json.Unmarshal([]byte(`{"d": "high"}`), &flags))
}

func TestParseImageRef(t *testing.T) {
	t.Parallel()
	for ref, want := range map[string]string{
		"/library/metadata/12/thumb/1700000000":      "thumb",
		"/library/metadata/12/art/1":                 "art",
		"/library/metadata/12/banner/1":              "banner",
		"/library/metadata/12/clearLogo/1":           "clearLogo",
		"/library/metadata/12/squareArt/1":           "squareArt",
		"/library/metadata/12/theme/1":               "",
		"/library/metadata/12/thumb/1?url=x":         "",
		"/library/metadata/12/thumb/1/x":             "",
		"/library/metadata/../thumb/1":               "",
		"/library/metadata/12/thumb/":                "",
		"http://evil.example/library/metadata/1/a/1": "",
		"/photo/:/transcode?url=/library/metadata/1": "",
		"": "",
	} {
		got, ok := parseImageRef(ref)
		assert.Equal(t, want != "", ok, ref)
		assert.Equal(t, want, got, ref)
	}
}

func TestDownloadImage(t *testing.T) {
	t.Parallel()
	f := newFakeLibrary(t)
	c := f.client()
	body := bytes.Repeat([]byte{0x89}, 600)
	scaled := "/photo/:/transcode?height=500&minSize=0&upscale=0&url=%2Flibrary%2Fmetadata%2F7%2Fthumb%2F3&width=500"
	logo := "/photo/:/transcode?format=png&height=500&minSize=0&upscale=0" +
		"&url=%2Flibrary%2Fmetadata%2F7%2FclearLogo%2F3&width=500"
	f.mu.Lock()
	f.images[scaled] = body
	f.images[logo] = body[:10]
	f.images["/library/metadata/7/art/3"] = body[:20]
	f.mu.Unlock()

	var buf bytes.Buffer
	head, n, err := c.DownloadImage(t.Context(), "/library/metadata/7/thumb/3", 500, 1<<20, &buf)
	require.NoError(t, err)
	assert.Len(t, head, 512)
	assert.Equal(t, int64(600), n)
	assert.Equal(t, body, buf.Bytes())

	_, n, err = c.DownloadImage(t.Context(), "/library/metadata/7/clearLogo/3", 500, 1<<20, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, int64(10), n, "logos are asked for as PNG")

	_, n, err = c.DownloadImage(t.Context(), "/library/metadata/7/art/3", 0, 1<<20, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, int64(20), n, "with no size the original is fetched")

	_, _, err = c.DownloadImage(t.Context(), "/library/metadata/7/thumb/3", 500, 100, &bytes.Buffer{})
	require.Error(t, err, "a reply over the limit is refused")

	before := len(f.calls("/"))
	_, _, err = c.DownloadImage(t.Context(), "/library/metadata/7/theme/3", 500, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, ErrImageNotFound)
	assert.Len(t, f.calls("/"), before, "a bad reference is never requested")

	_, _, err = c.DownloadImage(t.Context(), "/library/metadata/8/thumb/3", 500, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, ErrImageNotFound)

	for code, unreachable := range map[int]bool{
		http.StatusUnauthorized: true, http.StatusForbidden: true,
		http.StatusBadGateway: true, http.StatusBadRequest: false,
	} {
		ref := "/library/metadata/9/thumb/" + strconv.Itoa(code)
		f.mu.Lock()
		f.status[ref] = code
		f.mu.Unlock()
		_, _, err = c.DownloadImage(t.Context(), ref, 0, 1<<20, &bytes.Buffer{})
		require.Error(t, err)
		assert.Equal(t, unreachable, errors.Is(err, platforms.ErrScannerSourceUnreachable), code)
		assert.NotContains(t, err.Error(), libraryToken)
	}

	for _, r := range f.calls("/") {
		assert.NotContains(t, r, libraryToken, "the token stays out of every URL")
	}
}

func TestDownloadImageUnreachableServer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c := NewClient(srv.URL, "http://clients.invalid", testClientID, "", nil)
	_, _, err := c.DownloadImage(t.Context(), "/library/metadata/7/thumb/3", 500, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
}

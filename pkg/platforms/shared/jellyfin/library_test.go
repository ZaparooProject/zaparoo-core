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

package jellyfin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// libraryServer is a Jellyfin server answering library reads from canned
// items and serving images by path.
type libraryServer struct {
	items    map[string][]map[string]any
	images   map[string][]byte
	srv      *httptest.Server
	requests []recordedRequest
	status   int
	mu       syncutil.Mutex
}

func newLibraryServer(t *testing.T) *libraryServer {
	t.Helper()
	s := &libraryServer{items: map[string][]map[string]any{}, images: map[string][]byte{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *libraryServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	s.requests = append(s.requests, recordedRequest{
		method: r.Method, path: r.URL.Path, query: q, auth: r.Header.Get("Authorization"),
	})
	if !strings.Contains(r.Header.Get("Authorization"), `Token="`+testToken+`"`) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	switch {
	case r.URL.Path == "/Users/Me":
		writeJSON(w, map[string]string{"Id": testUserID})
	case r.URL.Path == "/Items" || r.URL.Path == "/Artists/AlbumArtists":
		key := q.Get("IncludeItemTypes")
		if r.URL.Path == "/Artists/AlbumArtists" {
			key = typeArtist
		}
		all := s.items[key]
		start, _ := strconv.Atoi(q.Get("StartIndex"))
		limit, _ := strconv.Atoi(q.Get("Limit"))
		start = min(start, len(all))
		end := min(start+limit, len(all))
		writeJSON(w, map[string]any{"Items": all[start:end], "TotalRecordCount": len(all)})
	case strings.HasPrefix(r.URL.Path, "/Items/"):
		body, ok := s.images[r.URL.Path+"?tag="+r.URL.Query().Get("tag")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *libraryServer) recorded() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

func (s *libraryServer) client(t *testing.T) *HTTPClient {
	t.Helper()
	c, err := NewClient(s.srv.URL, testToken, "", "zaparoo-test-device")
	require.NoError(t, err)
	return c
}

func TestLibraryMoviesPagesAndDecodes(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	for i := range pageSize + 3 {
		s.items[typeMovie] = append(s.items[typeMovie],
			map[string]any{"Id": id(i + 1), "Name": "Film " + strconv.Itoa(i)})
	}
	s.items[typeMovie][0] = map[string]any{
		"Id": id(1), "Name": "Big Film", "Overview": "A story.", "RunTimeTicks": 72_600_000_000,
		"CommunityRating": 7.4, "CriticRating": 81, "Genres": []string{"Drama"},
		"People":       []map[string]any{{"Name": "Jane Doe", "Type": "Director", "Role": "Director"}},
		"Studios":      []map[string]any{{"Name": "Big Studio", "Id": id(900)}},
		"ProviderIds":  map[string]string{"Tmdb": "603"},
		"ImageTags":    map[string]string{"Primary": "abc123"},
		"MediaStreams": []map[string]any{{"Type": "Video", "Width": 3840, "Height": 1600, "VideoRangeType": "HDR10"}},
	}
	// A malformed ID is never handed on.
	s.items[typeMovie][1]["Id"] = "../../etc"

	items, err := s.client(t).LibraryMovies(t.Context())
	require.NoError(t, err)
	require.Len(t, items, pageSize+2)
	m := items[0]
	assert.Equal(t, "A story.", m.Overview)
	assert.Equal(t, int64(72_600_000_000), m.RunTimeTicks)
	require.NotNil(t, m.CommunityRating)
	assert.InDelta(t, 7.4, *m.CommunityRating, 0.001)
	assert.Equal(t, []Person{{Name: "Jane Doe", Type: "Director"}}, m.People)
	assert.Equal(t, "Big Studio", m.Studios[0].Name)
	assert.Equal(t, "abc123", m.ImageTags["Primary"])
	assert.Equal(t, "HDR10", m.MediaStreams[0].VideoRangeType)

	var pages int
	for _, r := range s.recorded() {
		if r.path != "/Items" {
			continue
		}
		pages++
		assert.Equal(t, testUserID, r.query.Get("userId"))
		assert.Equal(t, "false", r.query.Get("EnableUserData"))
		assert.Contains(t, r.query.Get("Fields"), "People")
		assert.Contains(t, r.query.Get("Fields"), "MediaStreams")
	}
	assert.Equal(t, 2, pages)
}

func TestLibraryArtistsSkipCompilations(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	s.items[typeArtist] = []map[string]any{
		{"Id": id(1), "Name": "The Who"}, {"Id": id(2), "Name": "Various Artists"},
	}
	items, err := s.client(t).LibraryArtists(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "The Who", items[0].Name)
	for _, r := range s.recorded() {
		if r.path == "/Artists/AlbumArtists" {
			assert.NotContains(t, r.query.Get("Fields"), "MediaStreams", "music has no streams to read")
		}
	}
}

func TestLibraryRejectedToken(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	c, err := NewClient(s.srv.URL, "wrong-token", "", "dev")
	require.NoError(t, err)
	_, err = c.LibrarySongs(t.Context())
	require.ErrorIs(t, err, ErrUnauthorized)
	assert.NotContains(t, err.Error(), "wrong-token")
}

func TestImageRef(t *testing.T) {
	t.Parallel()
	assert.Equal(t, id(1)+"/Primary/0/abc", ImageRef(id(1), "Primary", 0, "abc"))
	assert.Empty(t, ImageRef("", "Primary", 0, "abc"))
	assert.Empty(t, ImageRef(id(1), "Primary", 0, ""))
	assert.Empty(t, ImageRef(id(1), "Primary", -1, "abc"))
}

func TestParseImageRef(t *testing.T) {
	t.Parallel()
	imagePath, tag, ok := parseImageRef(id(7) + "/Backdrop/2/dead-beef")
	require.True(t, ok)
	assert.Equal(t, "/Items/"+id(7)+"/Images/Backdrop/2", imagePath)
	assert.Equal(t, "dead-beef", tag)
	for _, bad := range []string{
		"", id(7), id(7) + "/Primary/0", id(7) + "/Primary/0/abc/extra", "../x/Primary/0/abc",
		id(7) + "/Unknown/0/abc", id(7) + "/Primary/-1/abc", id(7) + "/Primary/01/abc",
		id(7) + "/Primary/100/abc", id(7) + "/Primary/0/a?b", id(7) + "/Primary/0/" + strings.Repeat("a", 65),
	} {
		_, _, ok := parseImageRef(bad)
		assert.False(t, ok, bad)
	}
}

func TestDownloadImage(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	body := bytes.Repeat([]byte{0xAB}, 1000)
	s.images["/Items/"+id(1)+"/Images/Primary/0?tag=abc"] = body
	c := s.client(t)

	var buf bytes.Buffer
	head, n, err := c.DownloadImage(t.Context(), ImageRef(id(1), "Primary", 0, "abc"), 0, 4096, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), n)
	assert.Len(t, head, 512)
	assert.Equal(t, body, buf.Bytes())
	reqs := s.recorded()
	require.Len(t, reqs, 1)
	assert.Contains(t, reqs[0].auth, `Token="`+testToken+`"`, "the token goes in a header")
	assert.Empty(t, reqs[0].query.Get("api_key"))
	assert.Empty(t, reqs[0].query.Get("maxWidth"), "0 asks for the original")
	assert.Empty(t, reqs[0].query.Get("quality"), "an original is not re-encoded")

	_, _, err = c.DownloadImage(t.Context(), ImageRef(id(1), "Primary", 0, "abc"), 0, 999, &bytes.Buffer{})
	require.Error(t, err, "a reply over the limit")
	require.NotErrorIs(t, err, platforms.ErrScannerSourceUnreachable)

	_, _, err = c.DownloadImage(t.Context(), ImageRef(id(1), "Primary", 0, "other"), 0, 4096, &bytes.Buffer{})
	require.ErrorIs(t, err, ErrImageNotFound)

	_, _, err = c.DownloadImage(t.Context(), "not/a/ref", 0, 4096, &bytes.Buffer{})
	require.ErrorIs(t, err, ErrImageNotFound)
	assert.Len(t, s.recorded(), 3, "a bad reference is never requested")
}

func TestDownloadImageScaledByServer(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	s.images["/Items/"+id(1)+"/Images/Primary/0?tag=abc"] = []byte("img")
	_, _, err := s.client(t).DownloadImage(t.Context(), ImageRef(id(1), "Primary", 0, "abc"), 640, 4096,
		&bytes.Buffer{})
	require.NoError(t, err)
	reqs := s.recorded()
	require.Len(t, reqs, 1)
	assert.Equal(t, "640", reqs[0].query.Get("maxWidth"))
	assert.Equal(t, "640", reqs[0].query.Get("maxHeight"))
	assert.Equal(t, "90", reqs[0].query.Get("quality"), "Jellyfin's default quality is lossless")
	assert.Equal(t, "abc", reqs[0].query.Get("tag"))
}

func TestDownloadImageServerRefusals(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusBadGateway} {
		s := newLibraryServer(t)
		s.status = status
		_, _, err := s.client(t).DownloadImage(t.Context(), ImageRef(id(1), "Logo", 0, "abc"), 0, 4096, &bytes.Buffer{})
		require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable, status)
		assert.NotContains(t, err.Error(), testToken)
	}
	s := newLibraryServer(t)
	s.status = http.StatusTeapot
	_, _, err := s.client(t).DownloadImage(t.Context(), ImageRef(id(1), "Logo", 0, "abc"), 0, 4096, &bytes.Buffer{})
	require.Error(t, err)
	assert.False(t, errors.Is(err, platforms.ErrScannerSourceUnreachable) || errors.Is(err, ErrImageNotFound))
}

func TestDownloadImageUnreachable(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	c := s.client(t)
	s.srv.Close()
	_, _, err := c.DownloadImage(t.Context(), ImageRef(id(1), "Primary", 0, "abc"), 0, 4096, &bytes.Buffer{})
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	assert.NotContains(t, err.Error(), testToken)
}

func TestLibraryItemDecodesNulls(t *testing.T) {
	t.Parallel()
	var item LibraryItem
	body := `{"Id":"x","CommunityRating":null,"People":null,"ImageTags":null}`
	require.NoError(t, json.Unmarshal([]byte(body), &item))
	assert.Nil(t, item.CommunityRating)
}

func TestLibraryCollectionsByTMDbID(t *testing.T) {
	t.Parallel()
	s := newLibraryServer(t)
	s.items["BoxSet"] = []map[string]any{
		{"Id": id(1), "Name": "Alien Collection", "ProviderIds": map[string]string{"Tmdb": "8091"}},
		{"Id": id(2), "Name": "My Favourites"},
		{"Id": id(3), "Name": "", "ProviderIds": map[string]string{"Tmdb": "1"}},
	}
	got, err := s.client(t).LibraryCollections(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"8091": "Alien Collection"}, got,
		"a collection without a TMDb ID cannot be matched to its films")
	for _, req := range s.recorded() {
		if req.path == "/Items" {
			assert.Equal(t, "BoxSet", req.query.Get("IncludeItemTypes"))
			assert.Equal(t, "ProviderIds", req.query.Get("Fields"))
		}
	}
}

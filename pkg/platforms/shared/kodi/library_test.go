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

package kodi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStringList_Unmarshal(t *testing.T) {
	t.Parallel()
	cases := map[string]kodi.StringList{
		`["Action","Drama"]`:       {"Action", "Drama"},
		`"Action / Drama / "`:      {"Action", "Drama"},
		`"Sci-Fi"`:                 {"Sci-Fi"},
		`null`:                     nil,
		`""`:                       nil,
		`[]`:                       {},
		`"AC/DC / The Who"`:        {"AC/DC", "The Who"},
		`["Tom Hanks","Meg Ryan"]`: {"Tom Hanks", "Meg Ryan"},
	}
	for in, want := range cases {
		var got kodi.StringList
		require.NoError(t, json.Unmarshal([]byte(in), &got), in)
		assert.Equal(t, want, got, in)
	}
	var bad kodi.StringList
	require.Error(t, json.Unmarshal([]byte(`{"a":1}`), &bad))
}

// pagedServer answers VideoLibrary.GetMovies with total movies, honouring
// the requested limits, and records each request's params.
func pagedServer(t *testing.T, total int, requests *[]map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Params map[string]any `json:"params"`
			ID     string         `json:"id"`
			Method string         `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		*requests = append(*requests, payload.Params)
		limits, ok := payload.Params["limits"].(map[string]any)
		if !ok {
			http.Error(w, "no limits", http.StatusBadRequest)
			return
		}
		start := int(limits["start"].(float64))
		end := min(int(limits["end"].(float64)), total)
		movies := []map[string]any{}
		for i := start; i < end; i++ {
			movies = append(movies, map[string]any{
				"movieid": i + 1,
				"title":   fmt.Sprintf("Movie %d", i+1),
				"genre":   []string{"Drama"},
				"cast":    []map[string]any{{"name": "A", "order": 0, "role": "R", "thumb": "x"}},
				"art":     map[string]string{"poster": fmt.Sprintf("image://p%d/", i+1)},
				"ratings": map[string]any{"imdb": map[string]any{"rating": 7.5, "votes": 10, "default": true}},
				"streamdetails": map[string]any{
					"video":    []map[string]any{{"codec": "h264", "width": 1920, "height": 1080, "hdrtype": ""}},
					"audio":    []map[string]any{{"codec": "ac3", "channels": 6, "language": "eng"}},
					"subtitle": []map[string]any{{"language": "eng"}},
				},
			})
		}
		result, _ := json.Marshal(map[string]any{
			"movies": movies,
			"limits": map[string]int{"start": start, "end": end, "total": total},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(kodi.APIResponse{JSONRPC: "2.0", ID: payload.ID, Result: result})
	}))
}

func TestLibraryMovies_Pages(t *testing.T) {
	t.Parallel()
	var requests []map[string]any
	srv := pagedServer(t, 1203, &requests)
	defer srv.Close()

	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")
	movies, err := client.LibraryMovies(context.Background())
	require.NoError(t, err)
	require.Len(t, movies, 1203)
	require.Len(t, requests, 3)
	assert.InDelta(t, 1000, requests[2]["limits"].(map[string]any)["start"], 0)
	assert.Contains(t, requests[0]["properties"], "streamdetails")

	m := movies[0]
	assert.Equal(t, 1, m.ID)
	assert.Equal(t, kodi.StringList{"Drama"}, m.Genre)
	assert.Equal(t, []kodi.CastMember{{Name: "A"}}, m.Cast)
	assert.Equal(t, "image://p1/", m.Art["poster"])
	assert.True(t, m.Ratings["imdb"].Default)
	assert.Equal(t, 1080, m.StreamDetails.Video[0].Height)
	assert.Equal(t, 6, m.StreamDetails.Audio[0].Channels)
	assert.Equal(t, "eng", m.StreamDetails.Subtitle[0].Language)
}

func TestLibraryMovies_EmptyLibrary(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"limits":{"start":0,"end":0,"total":0}}}`))
	}))
	defer srv.Close()
	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")
	movies, err := client.LibraryMovies(context.Background())
	require.NoError(t, err)
	assert.Empty(t, movies)
}

func TestLibraryEpisodes_AllShows(t *testing.T) {
	t.Parallel()
	var params map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		params = payload.Params
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"episodes":[` +
			`{"episodeid":4,"tvshowid":2,"title":"Pilot","writer":"A / B","firstaired":"2001-02-03"}` +
			`],"limits":{"start":0,"end":1,"total":1}}}`))
	}))
	defer srv.Close()
	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")
	eps, err := client.LibraryEpisodes(context.Background())
	require.NoError(t, err)
	require.Len(t, eps, 1)
	assert.NotContains(t, params, "tvshowid", "listing every episode must not name a show")
	assert.Equal(t, kodi.StringList{"A", "B"}, eps[0].Writer)
	assert.Equal(t, 2, eps[0].TVShowID)
}

func TestDownloadImage(t *testing.T) {
	t.Parallel()
	body := bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, 64)
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotAuth = r.Header.Get("Authorization")
		switch {
		case strings.Contains(r.URL.Path, "missing"):
			http.NotFound(w, r)
		case strings.Contains(r.URL.Path, "locked"):
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = w.Write(body)
		}
	}))
	defer srv.Close()
	t.Cleanup(config.AddAuthEntryForTesting(srv.URL, config.CredentialEntry{Bearer: "tok"}))

	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")
	ref := "image://smb%3a%2f%2fnas%2fposter.jpg/"

	var buf bytes.Buffer
	head, n, err := client.DownloadImage(context.Background(), ref, 0, 1<<20, &buf)
	require.NoError(t, err)
	assert.Equal(t, "/image/"+url.PathEscape(ref), gotPath)
	assert.Equal(t, "Bearer tok", gotAuth)
	assert.Equal(t, int64(len(body)), n)
	assert.Equal(t, body, buf.Bytes())
	assert.Equal(t, body[:min(len(body), 512)], head)

	_, _, err = client.DownloadImage(context.Background(), ref, 0, 100, &bytes.Buffer{})
	require.Error(t, err, "a reply over the limit is refused")

	_, _, err = client.DownloadImage(context.Background(), "image://missing/", 0, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, kodi.ErrImageNotFound)

	_, _, err = client.DownloadImage(context.Background(), "image://locked/", 0, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)

	_, _, err = client.DownloadImage(context.Background(), "", 0, 1<<20, &bytes.Buffer{})
	require.ErrorIs(t, err, kodi.ErrImageNotFound)
}

func TestLibraryClient_CredentialsStayOutOfErrors(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL("http://kodi:hunter2@" + addr + "/jsonrpc?token=s3cret")
	assert.Equal(t, "http://"+addr, client.ServerURL())
	assert.NotContains(t, client.ServerURL(), "hunter2")
	assert.NotContains(t, client.ServerURL(), "s3cret")

	_, err = client.LibraryMovies(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "s3cret")

	_, _, err = client.DownloadImage(context.Background(), "image://x/", 0, 1<<20, &bytes.Buffer{})
	require.Error(t, err)
	require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestLibraryClient_RedirectLoginStaysOutOfErrors(t *testing.T) {
	t.Parallel()
	var followed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/followed":
			followed = true
		case strings.HasPrefix(r.URL.Path, "/image/"):
			http.Redirect(w, r, "/followed?token=s3cret", http.StatusFound)
		default:
			// A Location Go cannot parse is quoted in its error.
			w.Header().Set("Location", "http://kodi:hunter2@[::1")
			w.WriteHeader(http.StatusFound)
		}
	}))
	defer srv.Close()
	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")

	_, err := client.LibraryMovies(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")

	_, _, err = client.DownloadImage(context.Background(), "image://x/", 0, 1<<20, &bytes.Buffer{})
	require.Error(t, err)
	assert.False(t, followed, "an image redirect is not followed")
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestDownloadImage_CanceledContext(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	client := kodi.NewLibraryClient(nil, "", nil)
	client.SetURL(srv.URL + "/jsonrpc")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := client.DownloadImage(ctx, "image://x/", 0, 1<<20, &bytes.Buffer{})
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

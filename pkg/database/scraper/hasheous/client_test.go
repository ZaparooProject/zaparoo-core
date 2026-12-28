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
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientKeyNeverFollowsRedirectToAnotherHost(t *testing.T) {
	t.Parallel()
	var mu syncutil.Mutex
	var otherKey string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherKey = r.Header.Get(keyHeader)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id": 1, "name": "Elsewhere"}`))
	}))
	t.Cleanup(other.Close)
	var ownKey string
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ownKey = r.Header.Get(keyHeader)
		mu.Unlock()
		http.Redirect(w, r, other.URL+"/moved", http.StatusFound)
	}))
	t.Cleanup(own.Close)

	c := newClient(nil, clockwork.NewRealClock(), own.URL, testKey, 0)
	var g igdbNamed
	require.NoError(t, c.igdb(t.Context(), "Company", 1, "", &g))
	assert.Equal(t, "Elsewhere", g.Name)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, testKey, ownKey)
	assert.Empty(t, otherKey)
}

func TestKeyTransportSafe(t *testing.T) {
	t.Parallel()
	for base, want := range map[string]bool{
		"https://hasheous.org":     true,
		"https://203.0.113.5:8443": true,
		"http://hasheous.org":      false,
		"http://203.0.113.5":       false,
		"http://127.0.0.1:5000":    true,
		"http://localhost:5000":    true,
		"http://10.0.0.5":          true,
		"http://192.168.1.20:8080": true,
		"ftp://hasheous.org":       false,
		"hasheous.org":             false,
		"":                         false,
	} {
		assert.Equal(t, want, keyTransportSafe(base), base)
	}
	assert.True(t, keyTransportSafe(" https://hasheous.org "), "a base URL is trimmed")
}

func TestClientDownloadSendsNoKey(t *testing.T) {
	t.Parallel()
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get(keyHeader) + "|" + r.Header.Get("Accept"))
		_, _ = w.Write([]byte("0123456789"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewRealClock(), srv.URL, testKey, 0)

	var buf bytes.Buffer
	head, n, err := c.download(t.Context(), "/api/v1/images/ABC", 10, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(10), n)
	assert.Equal(t, "0123456789", string(head))
	assert.Equal(t, "0123456789", buf.String())
	assert.Equal(t, "|*/*", got.Load())

	_, _, err = c.download(t.Context(), "/api/v1/images/ABC", 9, &bytes.Buffer{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than 9 bytes")
}

func TestClientWithoutKeySendsNothing(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewRealClock(), srv.URL, "", 0)
	require.ErrorIs(t, c.igdb(t.Context(), "Game", 1, "", &igdbGame{}), ErrBadClientKey)
	_, err := c.searchGames(t.Context(), 18, "Echo")
	require.ErrorIs(t, err, ErrBadClientKey)
	assert.Zero(t, calls.Load())
}

func TestClientRetriesRateLimit(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"id": 7, "name": "After"}`))
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, srv.URL, testKey, 0)

	done := make(chan error, 1)
	var g igdbNamed
	go func() { done <- c.igdb(t.Context(), "Company", 7, "", &g) }()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	clock.Advance(2 * time.Second)
	require.NoError(t, <-done)
	assert.Equal(t, "After", g.Name)
	assert.Equal(t, int32(2), calls.Load())
}

func TestClientPacesRequests(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, srv.URL, testKey, time.Second)

	require.NoError(t, c.igdb(t.Context(), "Company", 1, "", &igdbNamed{}), "the first request goes at once")
	done := make(chan error, 1)
	go func() { done <- c.igdb(t.Context(), "Company", 2, "", &igdbNamed{}) }()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	assert.Equal(t, int32(1), calls.Load())
	clock.Advance(time.Second)
	require.NoError(t, <-done)
	assert.Equal(t, int32(2), calls.Load())
}

func TestClientStatusErrors(t *testing.T) {
	t.Parallel()
	for code, want := range map[int]error{
		http.StatusNotFound:            ErrNotFound,
		http.StatusUnauthorized:        ErrBadClientKey,
		http.StatusForbidden:           ErrBadClientKey,
		http.StatusTooManyRequests:     ErrRateLimited,
		http.StatusBadGateway:          ErrBusy,
		http.StatusInternalServerError: ErrBusy,
	} {
		c := newClient(nil, clockwork.NewRealClock(), "http://x", testKey, 0)
		require.ErrorIs(t, c.statusError(code, nil), want, code)
	}
	c := newClient(nil, clockwork.NewRealClock(), "http://x", testKey, 0)
	err := c.statusError(http.StatusBadRequest, []byte("bad platform"))
	require.EqualError(t, err, "hasheous: HTTP 400: bad platform")
}

func TestClientErrorsNeverCarryKeyOrURL(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("key " + r.Header.Get(keyHeader) + " is wrong")) //nolint:gosec // test echo of the key
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewRealClock(), srv.URL, testKey, 0)
	err := c.igdb(t.Context(), "Game", 358, "", &igdbGame{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testKey)
	assert.NotContains(t, err.Error(), srv.URL)
	assert.Contains(t, err.Error(), "api/v1/MetadataProxy/IGDB/Game")

	assert.Equal(t, "error reply", c.errorText([]byte(strings.Repeat("x", 200)+testKey)))
	assert.Equal(t, "error reply", c.errorText([]byte("see https://example.com/help")))

	urlErr := &url.Error{Op: "Get", URL: srv.URL + "/?k=" + testKey, Err: errors.New("dial " + testKey)}
	stripped := c.stripURL(urlErr)
	assert.NotContains(t, stripped.Error(), testKey)
	assert.NotContains(t, stripped.Error(), srv.URL)

	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	c = newClient(nil, clockwork.NewRealClock(), closedURL, testKey, 0)
	err = c.igdb(t.Context(), "Game", 1, "", &igdbGame{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), closedURL)
}

func TestRequestLabel(t *testing.T) {
	t.Parallel()
	r := &request{path: "/api/v1/MetadataProxy/IGDB/Search/Platform/18/Game"}
	assert.Equal(t, "api/v1/MetadataProxy/IGDB/Search/Platform/N/Game", r.label())
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	assert.Equal(t, 7*time.Second, retryAfter("7", now))
	assert.Equal(t, defaultRetryWait, retryAfter("", now))
	assert.Equal(t, maxRetryWait, retryAfter("9999", now))
	assert.Equal(t, time.Duration(0), retryAfter("-4", now))
	assert.Equal(t, 30*time.Second, retryAfter(now.Add(30*time.Second).Format(http.TimeFormat), now))
}

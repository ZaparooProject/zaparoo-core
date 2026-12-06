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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedirectOffServerDropsKey(t *testing.T) {
	t.Parallel()
	var mu syncutil.Mutex
	var otherAuth []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth = append(otherAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		writeJSON(w, http.StatusOK, `{"success":true,"data":[]}`)
	}))
	t.Cleanup(other.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound) //nolint:gosec // G710: the test's own redirect
	}))
	t.Cleanup(api.Close)

	c := newClient(nil, clockwork.NewFakeClock(), api.URL+apiPath, "", testKey, 0)
	_, err := c.search(t.Context(), "Portal")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testKey)
	assert.NotContains(t, err.Error(), other.URL, "a transport error carries no address")
	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, otherAuth, "a redirect to another host is not followed with the key")
}

func TestRedirectOnServerKeepsWorking(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t)
	srv.searches["Portal"] = `[` + gameJSON(10, "Portal", 0) + `]`
	mux := http.NewServeMux()
	mux.Handle("/", srv)
	mux.HandleFunc("/old/", func(w http.ResponseWriter, r *http.Request) {
		//nolint:gosec // G710: the test's own redirect
		http.Redirect(w, r, strings.TrimPrefix(r.URL.Path, "/old"), http.StatusMovedPermanently)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	c := newClient(nil, clockwork.NewFakeClock(), ts.URL+"/old"+apiPath, "", testKey, 0)
	games, err := c.search(t.Context(), "Portal")
	require.NoError(t, err)
	require.Len(t, games, 1)
	assert.True(t, c.used())
}

func TestDoRefusesKeyOverPublicHTTP(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewFakeClock(), "http://steamgriddb.example/api/v2", "", testKey, 0)
	_, err := c.search(t.Context(), "Portal")
	require.ErrorIs(t, err, ErrInsecureServer)

	c = newClient(nil, clockwork.NewFakeClock(), "", "", "", 0)
	_, err = c.search(t.Context(), "Portal")
	require.ErrorIs(t, err, ErrNoLogin)

	assert.True(t, keyTransportSafe("https://www.steamgriddb.com/api/v2"))
	assert.True(t, keyTransportSafe("http://127.0.0.1:8080/api/v2"))
	assert.True(t, keyTransportSafe("http://192.168.1.4/api/v2"))
	assert.False(t, keyTransportSafe("http://steamgriddb.example"))
	assert.False(t, keyTransportSafe("ftp://127.0.0.1"))
	assert.False(t, keyTransportSafe("/api/v2"))
}

func TestPaceSpacesRequests(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, ts.URL+apiPath, "", testKey, time.Second)

	_, err := c.search(t.Context(), "A")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := c.search(t.Context(), "B")
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	assert.Empty(t, srv.calls(apiPath+"/search/autocomplete/B"), "the second request waits for the gap")
	clock.Advance(time.Second)
	require.NoError(t, <-done)
	assert.Len(t, srv.calls(apiPath+"/search/autocomplete/B"), 1)
}

func TestImageURL(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewFakeClock(), "", "https://cdn.example/img", testKey, 0)
	ok := []string{
		"https://cdn.example/img/grid/abc.png",
		" https://cdn.example/img/hero/1.jpg ",
	}
	for _, raw := range ok {
		got, valid := c.imageURL(raw)
		assert.True(t, valid, raw)
		assert.Equal(t, strings.TrimSpace(raw), got)
	}
	bad := []string{
		"",
		"http://cdn.example/img/grid/a.png",
		"https://other.example/img/grid/a.png",
		"https://cdn.example.evil/img/a.png",
		"https://cdn.example/imgx/a.png",
		"https://cdn.example/img",
		"https://cdn.example/img/../secret.png",
		"https://cdn.example/img/a/./b.png",
		"https://cdn.example/img//a.png",
		"https://u:p@cdn.example/img/a.png",
		"https://cdn.example/img/a.png?k=" + testKey,
		"https://cdn.example/img/a.png?",
		"https://cdn.example/img/a.png#x",
		"https://cdn.example/img/" + strings.Repeat("a", maxImagePathLen) + ".png",
		"mailto:x@cdn.example",
		"%zz",
	}
	for _, raw := range bad {
		_, valid := c.imageURL(raw)
		assert.False(t, valid, raw)
	}

	// An image host at the root of its domain.
	root := newClient(nil, clockwork.NewFakeClock(), "", "https://cdn2.example/", testKey, 0)
	_, valid := root.imageURL("https://cdn2.example/grid/a.png")
	assert.True(t, valid)

	none := newClient(nil, clockwork.NewFakeClock(), "", "not a url", testKey, 0)
	_, valid = none.imageURL("https://cdn.example/img/a.png")
	assert.False(t, valid, "an unreadable image host allows nothing")
}

func TestDownloadLimitAndNoKey(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t)
	srv.image = bytes.Repeat([]byte{0x89}, 2048)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewFakeClock(), ts.URL+apiPath, ts.URL+imgPath, testKey, 0)

	var buf bytes.Buffer
	head, n, err := c.download(t.Context(), ts.URL+imgPath+"/a.png", 4096, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(2048), n)
	assert.Len(t, head, 512)
	assert.Equal(t, 2048, buf.Len())

	_, _, err = c.download(t.Context(), ts.URL+imgPath+"/b.png", 1024, &bytes.Buffer{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than")

	for _, r := range srv.calls(imgPath + "/") {
		assert.Empty(t, r.auth)
	}

	srv.set(func() { srv.status[imgPath+"/gone.png"] = http.StatusForbidden })
	_, _, err = c.download(t.Context(), ts.URL+imgPath+"/gone.png", 4096, &bytes.Buffer{})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrBadLogin, "the image host cannot refuse the key it never got")
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, defaultRetryWait, retryAfter("", now))
	assert.Equal(t, defaultRetryWait, retryAfter("soon", now))
	assert.Equal(t, 5*time.Second, retryAfter(" 5 ", now))
	assert.Equal(t, time.Duration(0), retryAfter("-3", now))
	assert.Equal(t, maxRetryWait, retryAfter("86400", now))
	assert.Equal(t, 30*time.Second, retryAfter(now.Add(30*time.Second).Format(http.TimeFormat), now))
	assert.Equal(t, time.Duration(0), retryAfter(now.Add(-time.Hour).Format(http.TimeFormat), now))
}

func TestStatusError(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewFakeClock(), "", "", testKey, 0)
	require.ErrorIs(t, c.statusError(http.StatusNotFound, nil, true), ErrNotFound)
	require.ErrorIs(t, c.statusError(http.StatusUnauthorized, nil, true), ErrBadLogin)
	require.ErrorIs(t, c.statusError(http.StatusForbidden, nil, true), ErrBadLogin)
	require.NotErrorIs(t, c.statusError(http.StatusForbidden, nil, false), ErrBadLogin)
	require.ErrorIs(t, c.statusError(http.StatusTooManyRequests, nil, true), ErrRateLimited)
	require.ErrorIs(t, c.statusError(http.StatusBadGateway, nil, true), ErrBusy)

	err := c.statusError(http.StatusBadRequest, []byte(`{"success":false,"errors":["Bad dimensions"]}`), true)
	assert.Contains(t, err.Error(), "Bad dimensions")
	assert.True(t, fatal(ErrBadLogin))
	assert.True(t, fatal(ErrRateLimited))
	assert.False(t, fatal(ErrBusy))
	assert.False(t, fatal(ErrNotFound))
}

func TestErrorTextRedacts(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewFakeClock(), "", "", testKey, 0)
	// The key past the excerpt's cut is still caught.
	long := strings.Repeat("x", 150) + testKey
	for _, body := range []string{
		`{"success":false,"errors":["Bearer ` + testKey + `"]}`,
		long,
		"see https://www.steamgriddb.com/api/v2/x",
	} {
		got := c.errorText([]byte(body))
		assert.NotContains(t, got, testKey)
		assert.NotContains(t, got, "://")
	}
	assert.Equal(t, "plain", c.errorText([]byte(" plain ")))
	assert.LessOrEqual(t, len(c.errorText(bytes.Repeat([]byte("é"), 200))), 160)

	err := c.stripURL(errors.New("dial " + testKey))
	assert.NotContains(t, err.Error(), testKey)
}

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

package arcadedb

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseReply(t *testing.T) {
	t.Parallel()
	g, err := parseReply([]byte(`{"release":"6","result":[`+
		`{"game_name":"other"},{"game_name":"SF2","players":"2","rate":null,"input_buttons":6.0}]}`), "sf2")
	require.NoError(t, err)
	assert.Equal(t, "SF2", g.GameName, "the matching set is picked, ignoring case")
	assert.Equal(t, flexInt(2), g.Players)
	assert.Equal(t, flexInt(0), g.Rate)
	assert.Equal(t, flexInt(6), g.InputButtons)

	for _, body := range []string{
		"", "  ", "<html>Bad request</html>", `{"result":[]}`, `{"result":[{"game_name":"x"}]}`,
	} {
		_, parseErr := parseReply([]byte(body), "sf2")
		require.ErrorIs(t, parseErr, ErrNotFound, body)
	}
	_, err = parseReply([]byte(`{"result":`), "sf2")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFound)
	_, err = parseReply([]byte(`{"result":[{"game_name":"sf2","players":"two"}]}`), "sf2")
	require.Error(t, err)
}

func FuzzParseReply(f *testing.F) {
	for _, name := range []string{"1942", "sf2"} {
		f.Add(fixture(f, name), name)
	}
	f.Add([]byte(`{"result":[{"game_name":"a","players":1e99}]}`), "a")
	f.Add([]byte(`<html>`), "a")
	f.Fuzz(func(t *testing.T, body []byte, setName string) {
		g, err := parseReply(body, setName)
		if err != nil {
			return
		}
		require.NotNil(t, g)
		require.True(t, strings.EqualFold(strings.TrimSpace(g.GameName), setName))
		w := buildMetadata(g, setName, true, nil)
		require.NotNil(t, w)
		_ = assets(g)
	})
}

func TestFlexIntRejectsHugeValues(t *testing.T) {
	t.Parallel()
	var f flexInt
	require.Error(t, json.Unmarshal([]byte(`1e99`), &f))
	require.Error(t, json.Unmarshal([]byte(`"NaN"`), &f))
	require.NoError(t, json.Unmarshal([]byte(`" 7 "`), &f))
	assert.Equal(t, flexInt(7), f)
}

func TestMediaURL(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewFakeClock(), "https://adb.example.com/", 0)
	got, err := c.mediaURL(" https://ADB.example.com/media/mame/machines/1942/ingame#x ")
	require.NoError(t, err)
	assert.Equal(t, "https://ADB.example.com/media/mame/machines/1942/ingame", got)
	for _, raw := range []string{
		"",
		"http://adb.example.com/media/x",
		"https://other.example.com/media/x",
		"https://user:pass@adb.example.com/media/x",
		"file:///etc/passwd",
		"/media/x",
		"https://adb.example.com/" + strings.Repeat("a", 800),
	} {
		_, urlErr := c.mediaURL(raw)
		require.ErrorIs(t, urlErr, errForeignURL, raw)
	}
	plain := newClient(nil, clockwork.NewFakeClock(), "http://127.0.0.1:8080", 0)
	_, err = plain.mediaURL("http://127.0.0.1:8080/media/x")
	require.NoError(t, err, "a plain-http server may link plain-http media")
}

func TestStatusError(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, statusError(http.StatusBadRequest, nil), ErrNotFound)
	require.ErrorIs(t, statusError(http.StatusNotFound, nil), ErrNotFound)
	require.ErrorIs(t, statusError(http.StatusTooManyRequests, nil), ErrRateLimited)
	require.ErrorIs(t, statusError(http.StatusServiceUnavailable, nil), ErrMaintenance)
	require.ErrorIs(t, statusError(http.StatusBadGateway, nil), ErrBusy)
	assert.True(t, fatal(statusError(http.StatusServiceUnavailable, nil)))
	assert.False(t, fatal(statusError(http.StatusBadGateway, nil)))
	err := statusError(http.StatusForbidden, []byte(`<a href="https://adb.example.com/x?y=1">no</a>`))
	assert.NotContains(t, err.Error(), "adb.example.com")
	assert.Contains(t, statusError(http.StatusForbidden, []byte("denied")).Error(), "denied")
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, 3*time.Second, retryAfter("3", now))
	assert.Equal(t, defaultRetryWait, retryAfter("", now))
	assert.Equal(t, maxRetryWait, retryAfter("100000", now))
	assert.Equal(t, time.Duration(0), retryAfter("-5", now))
	assert.Equal(t, 10*time.Second, retryAfter(now.Add(10*time.Second).Format(http.TimeFormat), now))
}

// A transport failure names neither the server nor the set asked about.
func TestClientErrorsCarryNoURL(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.NotFoundHandler())
	base := ts.URL
	ts.Close()
	c := newClient(nil, clockwork.NewRealClock(), base, 0)
	_, err := c.query(t.Context(), "secretset")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), base)
	assert.NotContains(t, err.Error(), "secretset")
}

func TestQuerySendsSetName(t *testing.T) {
	t.Parallel()
	var got string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"result":[{"game_name":"1942"}]}`))
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)
	g, err := c.query(t.Context(), "1942")
	require.NoError(t, err)
	assert.Equal(t, "1942", g.GameName)
	assert.Equal(t, queryPath+"?ajax=query_mame&game_name=1942&lang=en", got)
}

func TestQueryRejectsOversizedReply(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), maxReplyBytes+1))
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)
	_, err := c.query(t.Context(), "1942")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFound)
}

func TestDownloadEnforcesLimit(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)
	var buf bytes.Buffer
	_, _, err := c.download(t.Context(), ts.URL+"/media/x", 1024, &buf)
	require.Error(t, err)
	buf.Reset()
	head, n, err := c.download(t.Context(), ts.URL+"/media/x", 4096, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(2048), n)
	assert.Len(t, head, 512)
	assert.Equal(t, 2048, buf.Len())
}

// Requests are spaced by the gap.
func TestClientPacesRequests(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[{"game_name":"a"}]}`))
	}))
	t.Cleanup(ts.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, ts.URL, time.Second)
	_, err := c.query(t.Context(), "a")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := c.query(t.Context(), "a")
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	clock.Advance(time.Second)
	require.NoError(t, <-done)
}

// A redirect may not leave the server: the media link checks apply to every
// hop, so a reply cannot reach another host through a redirect.
func TestClientRefusesForeignRedirect(t *testing.T) {
	t.Parallel()
	var foreignHit bool
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignHit = true
		_, _ = w.Write([]byte(`{"result":[{"game_name":"1942"}]}`))
	}))
	t.Cleanup(foreign.Close)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL+"/elsewhere", http.StatusFound)
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)

	var buf bytes.Buffer
	_, _, err := c.download(t.Context(), ts.URL+"/media/x", 1024, &buf)
	require.ErrorIs(t, err, errForeignURL)
	_, err = c.query(t.Context(), "1942")
	require.ErrorIs(t, err, errForeignURL)
	assert.False(t, foreignHit)
}

func TestClientFollowsSameServerRedirect(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/media/old" {
			http.Redirect(w, r, "/media/new", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("image"))
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)
	var buf bytes.Buffer
	_, n, err := c.download(t.Context(), ts.URL+"/media/old", 1024, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(5), n)
}

func TestClientStopsRedirectLoop(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/media/x", http.StatusFound)
	}))
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewRealClock(), ts.URL, 0)
	var buf bytes.Buffer
	_, _, err := c.download(t.Context(), ts.URL+"/media/x", 1024, &buf)
	require.ErrorIs(t, err, errTooManyRedirects)
}

// The caller's client is copied, not changed.
func TestNewClientKeepsCallerRedirectPolicy(t *testing.T) {
	t.Parallel()
	hc := &http.Client{}
	_ = newClient(hc, clockwork.NewRealClock(), "https://adb.example.com", 0)
	assert.Nil(t, hc.CheckRedirect)
}

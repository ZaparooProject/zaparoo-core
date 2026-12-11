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

package launchbox

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientRefusesForeignRedirect(t *testing.T) {
	t.Parallel()
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("leak"))
	}))
	t.Cleanup(foreign.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/local" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		target := foreign.URL + "/x"
		if r.URL.Path == "/same" {
			target = "/local"
		}
		http.Redirect(w, r, target, http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	c := newClient(nil, clockwork.NewRealClock(), srv.URL, 0)
	var buf bytes.Buffer
	_, _, err := c.download(t.Context(), "/away", "test", 100, &buf)
	require.ErrorIs(t, err, errForeignURL)
	assert.NotContains(t, err.Error(), foreign.URL)

	buf.Reset()
	_, n, err := c.download(t.Context(), "/same", "test", 100, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
}

func TestClientRefusesForeignPath(t *testing.T) {
	t.Parallel()
	c := newClient(nil, clockwork.NewRealClock(), "https://images.example.com", 0)
	_, err := c.get(t.Context(), "@evil.example.com/x", "test", nil) //nolint:bodyclose // never returned
	require.ErrorIs(t, err, errForeignURL)
	assert.True(t, c.onServer(mustURL(t, "https://IMAGES.example.com/a")))
	assert.False(t, c.onServer(mustURL(t, "http://images.example.com/a")), "no downgrade from https")
	assert.False(t, c.onServer(mustURL(t, "https://u:p@images.example.com/a")))
}

func TestClientRetriesRateLimit(t *testing.T) {
	t.Parallel()
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewRealClock(), srv.URL, 0)
	var buf bytes.Buffer
	_, _, err := c.download(t.Context(), "/x", "test", 100, &buf)
	require.NoError(t, err)
	assert.Equal(t, 3, hits)
	assert.Equal(t, "ok", buf.String())
}

func TestCopyLimited(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	head, n, err := copyLimited(strings.NewReader("hello"), "test", 5, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(5), n)
	assert.Equal(t, "hello", string(head))

	buf.Reset()
	_, _, err = copyLimited(strings.NewReader("hello!"), "test", 5, &buf)
	require.ErrorIs(t, err, errTooLarge)

	buf.Reset()
	big := strings.Repeat("x", 2000)
	head, n, err = copyLimited(strings.NewReader(big), "test", 4000, &buf)
	require.NoError(t, err)
	assert.Len(t, head, 512)
	assert.Equal(t, int64(2000), n)
	assert.Equal(t, big, buf.String())
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, 3*time.Second, retryAfter("3", now))
	assert.Equal(t, defaultRetryWait, retryAfter("", now))
	assert.Equal(t, maxRetryWait, retryAfter("100000", now))
	assert.Equal(t, maxRetryWait, retryAfter("9223372037", now), "too large to multiply into a Duration")
	assert.Equal(t, time.Duration(0), retryAfter("-5", now))
	assert.Equal(t, 10*time.Second, retryAfter(now.Add(10*time.Second).Format(http.TimeFormat), now))
}

func TestStatusError(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, statusError(http.StatusNotFound), ErrNotFound)
	require.ErrorIs(t, statusError(http.StatusForbidden), ErrNotFound)
	require.ErrorIs(t, statusError(http.StatusTooManyRequests), ErrRateLimited)
	require.ErrorIs(t, statusError(http.StatusBadGateway), ErrBusy)
	assert.True(t, fatal(statusError(http.StatusTooManyRequests)))
	assert.False(t, fatal(statusError(http.StatusBadGateway)))
	assert.Equal(t, "launchbox: HTTP 418", statusError(http.StatusTeapot).Error())
}

func TestClientPaces(t *testing.T) {
	t.Parallel()
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, "https://images.example.com", time.Second)
	require.NoError(t, c.pace(t.Context()))
	done := make(chan error, 1)
	go func() { done <- c.pace(t.Context()) }()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	select {
	case <-done:
		require.FailNow(t, "the second request did not wait")
	default:
	}
	clock.Advance(time.Second)
	require.NoError(t, <-done)
}

func TestClientFailsStalledDownload(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("partial"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, srv.URL, 0)
	done := make(chan error, 1)
	waitCtx, downloadEnded := context.WithCancel(t.Context())
	defer downloadEnded()
	go func() {
		_, _, err := c.download(t.Context(), "/file", "file", 1<<20, io.Discard)
		done <- err
		downloadEnded()
	}()
	// Each read arms the stall timer and stops it when data arrives, so the
	// read that receives "partial" can stop the timer seen here before the
	// clock moves. Advance whichever read is waiting until the download ends.
	for clock.BlockUntilContext(waitCtx, 1) == nil {
		clock.Advance(stallTimeout)
	}
	require.ErrorIs(t, <-done, errStalled)
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

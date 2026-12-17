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

package vps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withLogin puts a login in a server address, as a configured mirror might.
func withLogin(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	u.User = url.UserPassword("user", "secret-password")
	return u.String()
}

func TestClientRefusesRedirectOffServer(t *testing.T) {
	t.Parallel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("1"))
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/here" {
			_, _ = w.Write([]byte("2"))
			return
		}
		if r.URL.Path == "/same" {
			http.Redirect(w, r, "/here", http.StatusFound)
			return
		}
		http.Redirect(w, r, other.URL+"/away", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewFakeClock(), 0)

	body, err := c.readAll(t.Context(), srv.URL+"/same", "test", 64)
	require.NoError(t, err)
	assert.Equal(t, "2", string(body))

	_, err = c.readAll(t.Context(), withLogin(t, srv.URL)+"/elsewhere", "test", 64)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect off the configured server refused")
	assert.NotContains(t, err.Error(), "secret-password")
	assert.NotContains(t, err.Error(), other.URL)
}

func TestClientErrorsCarryNoURL(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := withLogin(t, srv.URL)
	srv.Close()
	c := newClient(nil, clockwork.NewFakeClock(), 0)
	_, err := c.readAll(t.Context(), addr+"/x", "test", 64)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-password")
}

func TestClientStatusErrors(t *testing.T) {
	t.Parallel()
	var code atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(code.Load()))
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewFakeClock(), 0)
	for status, want := range map[int32]error{
		http.StatusNotFound:            ErrNotFound,
		http.StatusBadGateway:          ErrBusy,
		http.StatusServiceUnavailable:  ErrBusy,
		http.StatusForbidden:           nil,
		http.StatusInternalServerError: ErrBusy,
	} {
		code.Store(status)
		_, err := c.readAll(t.Context(), srv.URL, "test", 64)
		require.Error(t, err, status)
		if want != nil {
			require.ErrorIs(t, err, want, status)
		}
		assert.False(t, fatal(err), status)
	}
}

func TestClientRetriesRateLimit(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, 0)
	done := make(chan error, 1)
	go func() {
		_, err := c.readAll(t.Context(), srv.URL, "test", 64)
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	clock.Advance(5 * time.Second)
	require.NoError(t, <-done)
	assert.Equal(t, int32(2), calls.Load())
}

func TestClientGivesUpOnRateLimit(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, 0)
	done := make(chan error, 1)
	go func() {
		_, err := c.readAll(t.Context(), srv.URL, "test", 64)
		done <- err
	}()
	for range maxRetries {
		require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
		clock.Advance(maxRetryWait)
	}
	err := <-done
	require.ErrorIs(t, err, ErrRateLimited)
	assert.True(t, fatal(err))
}

func TestClientPacesRequests(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, time.Second)
	_, err := c.readAll(t.Context(), srv.URL, "test", 64)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := c.readAll(t.Context(), srv.URL, "test", 64)
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1), "the second request waits for the gap")
	clock.Advance(time.Second)
	require.NoError(t, <-done)
}

func TestClientPacesRedirects(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/here" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.Redirect(w, r, "/here", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := c.readAll(t.Context(), srv.URL+"/there", "test", 64)
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1), "the redirect waits for the gap")
	clock.Advance(time.Second)
	require.NoError(t, <-done)
}

func TestClientCancelWhileWaiting(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	clock := clockwork.NewFakeClock()
	c := newClient(nil, clock, 0)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := c.readAll(ctx, srv.URL, "test", 64)
		done <- err
	}()
	require.NoError(t, clock.BlockUntilContext(t.Context(), 1))
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}

func TestClientLimits(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x", 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chunked" {
			// No length is sent, so only the read finds the size.
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewFakeClock(), 0)

	_, err := c.readAll(t.Context(), srv.URL, "test", 99)
	require.ErrorContains(t, err, "larger than")
	got, err := c.readAll(t.Context(), srv.URL, "test", 100)
	require.NoError(t, err)
	assert.Len(t, got, 100)

	for _, p := range []string{"/", "/chunked"} {
		var w bytes.Buffer
		_, _, err = c.download(t.Context(), srv.URL+p, "test", "*/*", 99, &w)
		require.ErrorContains(t, err, "larger than", p)
		w.Reset()
		head, n, err := c.download(t.Context(), srv.URL+p, "test", "*/*", 100, &w)
		require.NoError(t, err, p)
		assert.Equal(t, int64(100), n, p)
		assert.Equal(t, body, w.String(), p)
		assert.Equal(t, body, string(head), p)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestClientDownloadWriteError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("data"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(nil, clockwork.NewFakeClock(), 0)
	_, _, err := c.download(t.Context(), srv.URL, "test", "*/*", 100, failWriter{})
	require.ErrorContains(t, err, "disk full")
	_, _, err = c.download(t.Context(), srv.URL, "test", "*/*", 100, io.Discard)
	require.NoError(t, err)
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, 7*time.Second, retryAfter("7", now))
	assert.Equal(t, defaultRetryWait, retryAfter("", now))
	assert.Equal(t, defaultRetryWait, retryAfter("soon", now))
	assert.Equal(t, maxRetryWait, retryAfter("99999", now))
	assert.Equal(t, time.Duration(0), retryAfter("-5", now))
	assert.Equal(t, 30*time.Second, retryAfter(now.Add(30*time.Second).Format(http.TimeFormat), now))
}

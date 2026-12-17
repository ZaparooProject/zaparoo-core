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

package gentleman

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const statusSample = `{"app":"Gentleman","api":"Gentleman Remote API","version":"0.1.0","running":true,
 "remote_api_enabled":true,"host":"0.0.0.0","port":8755,
 "session":{"running":false,"type":null,"name":null,"emulator":null}}`

func newTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, srv.Client())
	require.NoError(t, err)
	return client
}

func TestNormalizeServerURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in    string
		want  string
		isErr bool
	}{
		{in: "127.0.0.1:8755", want: "http://127.0.0.1:8755"},
		{in: "https://example.com:8755/", want: "https://example.com:8755"},
		{in: "http://example.com/path/", want: "http://example.com/path"},
		{in: "ftp://x", isErr: true},
		{in: "http://u:p@x", isErr: true}, //nolint:gosec // test input, no real credential
		{in: "http://x?a=1", isErr: true},
		{in: "", isErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeServerURL(tt.in)
			if tt.isErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStatusDecodes(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(statusSample))
	}))

	s, err := client.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Gentleman", s.App)
	assert.Equal(t, "Gentleman Remote API", s.API)
	assert.Equal(t, "0.1.0", s.Version)
	assert.False(t, s.Session.Running)
	assert.NoError(t, VerifyStatus(&s))
}

func TestVerifyStatus(t *testing.T) {
	t.Parallel()

	const identity = "Gentleman Remote API"
	statusFor := func(app, version string) Status {
		return Status{App: app, API: identity, Version: version}
	}
	tests := []struct {
		wantErr error
		name    string
		status  Status
	}{
		{name: "0.1.0", status: statusFor("Gentleman", "0.1.0")},
		{name: "0.9", status: statusFor("Gentleman", "0.9")},
		{name: "1.0.0", status: statusFor("Gentleman", "1.0.0"), wantErr: ErrUnsupportedAPI},
		{name: "other app", status: statusFor("Other", "0.1.0"), wantErr: ErrNotGentleman},
		{name: "empty version", status: statusFor("Gentleman", ""), wantErr: ErrUnsupportedAPI},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := VerifyStatus(&tt.status)
			if tt.wantErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestLaunchersAndGames(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/launchers":
			_, _ = w.Write([]byte(`{"launchers":[{"name":"NES - Mesen","type":"launcher",
				"path":"Nintendo/NES - Mesen.json","system":"NES","emulator_name":"Mesen",
				"launcher_type":"standalone"}]}`))
		case "/api/games-by-system":
			assert.Equal(t, "Super Nintendo", r.URL.Query().Get("system"))
			_, _ = w.Write([]byte(`{"system":"Super Nintendo","view":"flat","items":[
				{"name":"Mario (USA).sfc","type":"game","launcher":"SNES/Mesen.json",
				 "launcher_name":"Mesen","system":"Super Nintendo","path":"Mario/Mario (USA).sfc"},
				{"name":"Fake App","type":"application","launcher":"Apps/Fake.json",
				 "launcher_name":"Fake","system":"Super Nintendo","path":"","game":""}
			]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))

	launchers, err := client.Launchers(context.Background())
	require.NoError(t, err)
	require.Len(t, launchers, 1)
	assert.Equal(t, "Nintendo/NES - Mesen.json", launchers[0].Path)
	assert.Equal(t, "standalone", launchers[0].LauncherType)

	items, err := client.GamesBySystem(context.Background(), "Super Nintendo")
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "Mario (USA).sfc", items[0].Name)
	assert.Equal(t, "application", items[1].Type)
}

func TestLaunch(t *testing.T) {
	t.Parallel()

	var (
		mu          syncutil.Mutex
		method      string
		contentType string
		body        []byte
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true,"launcher":"l","game":"g",
			"session":{"running":true,"type":"game","name":"Mario","emulator":"Mesen","pid":1234}}`))
	})

	client := newTestClient(t, handler)
	res, err := client.Launch(context.Background(), "NES.json", "Mario/Super.nes")
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, "application/json", contentType)
	var sent map[string]string
	require.NoError(t, json.Unmarshal(body, &sent))
	assert.Equal(t, "NES.json", sent["launcher"])
	assert.Equal(t, "Mario/Super.nes", sent["game"])
	assert.Equal(t, 1234, res.Session.PID)
	assert.True(t, res.OK)
}

func TestLaunchRejectedHidesBody(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"secret detail"}`))
	}))

	_, err := client.Launch(context.Background(), "NES.json", "x.nes")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrLaunchRejected)
	assert.NotContains(t, err.Error(), "secret detail")
}

func TestCloseSession(t *testing.T) {
	t.Parallel()

	var (
		mu    syncutil.Mutex
		paths []string
		state string
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		current := state
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch current {
		case "ok":
			_, _ = w.Write([]byte(`{"ok":true,"action":"close","session":{"running":true}}`))
		case "none":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"ok":false,"error":"no_active_session","session":{}}`))
		case "boom":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"ok":false,"error":"boom"}`))
		}
	})

	setState := func(v string) {
		mu.Lock()
		state = v
		mu.Unlock()
	}
	client := newTestClient(t, handler)
	ctx := context.Background()

	setState("ok")
	ok, err := client.CloseSession(ctx)
	require.NoError(t, err)
	assert.True(t, ok)

	setState("none")
	ok, err = client.CloseSession(ctx)
	require.NoError(t, err)
	assert.False(t, ok)

	setState("boom")
	ok, err = client.CloseSession(ctx)
	require.Error(t, err)
	assert.False(t, ok)

	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		assert.NotEqual(t, "/api/session/force-close", p)
	}
}

func TestOversizedBody(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, smallBodyLimit+1))
	}))

	_, err := client.Status(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrResponseTooLarge)
}

func TestUnreachableWhenServerClosed(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	client, err := NewClient(url, &http.Client{Timeout: 2 * time.Second})
	require.NoError(t, err)

	_, err = client.Status(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUnreachable)
}

func TestCancelDuringRequestReportsCancellation(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{})
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	})
	client := newTestClient(t, handler)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-entered
		cancel()
	}()

	_, err := client.Status(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrUnreachable, "a cancelled request is not an unreachable server")
}

func TestListsRequireTheirCollection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		wantLen int
		wantErr bool
	}{
		{name: "explicit empty list", body: `{"launchers":[],"items":[]}`, wantLen: 0},
		{name: "missing list", body: `{}`, wantErr: true},
		{name: "null list", body: `{"launchers":null,"items":null}`, wantErr: true},
		{name: "null body", body: `null`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tt.body))
			}))

			launchers, err := client.Launchers(context.Background())
			items, gamesErr := client.GamesBySystem(context.Background(), "NES")
			if tt.wantErr {
				require.ErrorIs(t, err, ErrBadResponse)
				require.ErrorIs(t, gamesErr, ErrBadResponse)
				return
			}
			require.NoError(t, err)
			require.NoError(t, gamesErr)
			assert.Len(t, launchers, tt.wantLen)
			assert.Len(t, items, tt.wantLen)
		})
	}
}

func TestSessionRequiresRunning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		body        string
		wantPID     int
		wantRunning bool
		wantErr     bool
	}{
		{
			name:        "running",
			body:        `{"running":true,"type":"game","name":"Mario","emulator":"Mesen","pid":1234}`,
			wantRunning: true,
			wantPID:     1234,
		},
		{name: "idle", body: `{"running":false,"type":null,"name":null,"emulator":null}`},
		{name: "empty object", body: `{}`, wantErr: true},
		{name: "null running", body: `{"running":null,"pid":1234}`, wantErr: true},
		{name: "null body", body: `null`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tt.body))
			}))

			session, err := client.Session(context.Background())
			if tt.wantErr {
				require.ErrorIs(t, err, ErrBadResponse)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantRunning, session.Running)
			assert.Equal(t, tt.wantPID, session.PID)
		})
	}
}

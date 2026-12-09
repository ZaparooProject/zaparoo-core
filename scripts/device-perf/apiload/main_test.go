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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPercentile(t *testing.T) {
	t.Parallel()
	ms := func(n ...int) []time.Duration {
		out := make([]time.Duration, len(n))
		for i, v := range n {
			out[i] = time.Duration(v) * time.Millisecond
		}
		return out
	}
	assert.Equal(t, time.Duration(0), percentile(nil, 50))
	samples := ms(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	assert.Equal(t, 5*time.Millisecond, percentile(samples, 50))
	assert.Equal(t, 10*time.Millisecond, percentile(samples, 95))
	assert.Equal(t, 1*time.Millisecond, percentile(samples, 0))
	assert.Equal(t, 7*time.Millisecond, percentile(ms(7), 99))
}

func TestRecorderSummaries(t *testing.T) {
	t.Parallel()
	r := newRecorder()
	r.record("browse", "media.browse", 10*time.Millisecond, 100, nil)
	r.record("browse", "media.browse", 30*time.Millisecond, 300, nil)
	r.record("browse", "media.browse", 0, 0, errors.New(`no image found for media: path="/a/b"`))
	r.record("browse", "media.browse", 0, 0, errors.New(`no image found for media: path="/c"`))
	r.record("search", "media.search", 5*time.Millisecond, 50, nil)

	sums := r.summaries()
	require.Len(t, sums, 2)
	assert.Equal(t, "browse", sums[0].Label, "labels keep the order they were first seen")
	assert.Equal(t, 2, sums[0].Count)
	assert.Equal(t, 2, sums[0].ErrCount)
	assert.Equal(t, map[string]int{`no image found for media: path="…"`: 2}, sums[0].Errors,
		"errors that differ only in the item they name are one kind")
	assert.InDelta(t, 10.0, sums[0].P50Ms, 0.01)
	assert.InDelta(t, 30.0, sums[0].MaxMs, 0.01)
	assert.Equal(t, int64(200), sums[0].AvgBytes)

	var buf bytes.Buffer
	writeTable(&buf, sums)
	assert.Contains(t, buf.String(), "media.search")
	assert.Contains(t, buf.String(), "error browse media.browse x2")
}

// fakeCore answers each request with its params echoed back, after first
// pushing a notification the client must not mistake for the response.
func fakeCore(t *testing.T) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				return
			}
			note := `{"jsonrpc":"2.0","method":"media.indexing","params":{}}`
			if conn.WriteMessage(websocket.TextMessage, []byte(note)) != nil {
				return
			}
			var resp string
			switch req.Method {
			case "fail":
				resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":1,"message":"nope"}}`
			case "hang":
				continue
			default:
				params := req.Params
				if len(params) == 0 {
					params = json.RawMessage("null")
				}
				resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":` + string(params) + `}`
			}
			if conn.WriteMessage(websocket.TextMessage, []byte(resp)) != nil {
				return
			}
		}
	}))
}

func TestClientCall(t *testing.T) {
	t.Parallel()
	srv := fakeCore(t)
	defer srv.Close()
	rec := newRecorder()
	ctx := context.Background()
	c, err := dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), "key", "", rec, 200*time.Millisecond)
	require.NoError(t, err)
	defer c.close()

	var out struct {
		Query string `json:"query"`
	}
	_, err = c.call(ctx, "search", "media.search", map[string]string{"query": "mario"}, &out)
	require.NoError(t, err)
	assert.Equal(t, "mario", out.Query)

	_, err = c.call(ctx, "search", "fail", nil, nil)
	var rpcErr *rpcError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, "nope", rpcErr.Message)

	_, err = c.call(ctx, "search", "hang", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no response")

	assert.EqualValues(t, 3, c.notes.Load(), "notifications are counted, not taken for responses")
	sums := rec.summaries()
	require.Len(t, sums, 3)
	assert.Equal(t, 1, sums[0].Count)
	assert.Equal(t, 1, sums[1].ErrCount)
	assert.Equal(t, 1, sums[2].ErrCount)
}

func TestCompareReports(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, p50 float64) string {
		data, err := json.Marshal(Report{Version: name, Results: []Summary{
			{Label: "discover", Method: "systems", P50Ms: 1},
			{Label: "search/keystroke", Method: "media.search", Count: 10, P50Ms: p50, P95Ms: p50 * 2},
		}})
		require.NoError(t, err)
		path := filepath.Join(dir, name+".json")
		require.NoError(t, os.WriteFile(path, data, 0o600))
		return path
	}
	base := write("base", 200)
	head := write("head", 50)

	var buf bytes.Buffer
	require.NoError(t, compareReports(&buf, base+","+head))
	out := buf.String()
	assert.Contains(t, out, "search/keystroke")
	assert.Contains(t, out, "-75%")
	assert.NotContains(t, out, "discover")
	require.Error(t, compareReports(&buf, base))
}

func TestBuildQueries(t *testing.T) {
	t.Parallel()
	media := []mediaRef{{name: "Super Mario World"}, {name: "Zelda"}, {name: "Street Fighter II"}, {name: "Q"}}
	qs := buildQueries(media, rand.New(rand.NewPCG(1, 1))) //nolint:gosec // test data
	assert.Equal(t, []string{"super", "the", "mar", "x"}, qs[:4], "the broad queries come first")
	assert.ElementsMatch(t, []string{"super mario", "zelda", "street fighter"}, qs[4:],
		"titles give their first two words; a name under four letters is skipped")
}

func TestCompareReportsWithoutAnsweredCalls(t *testing.T) {
	t.Parallel()
	b := &Summary{Count: 5, P50Ms: 100}
	h := &Summary{Count: 0, ErrCount: 5}
	assert.Equal(t, "N/A", change(b, h, b.P50Ms, h.P50Ms), "an all-error head has no latency")
	assert.Equal(t, "N/A", change(h, b, h.P50Ms, b.P50Ms))
	assert.Equal(t, "-50%", change(b, &Summary{Count: 1}, 100, 50))
}

func TestRandomPrefixKeepsWholeRunes(t *testing.T) {
	t.Parallel()
	for n := range 7 {
		got := randomPrefix("pokémon", func(int) int { return n })
		assert.True(t, utf8.ValidString(got), "%q", got)
		assert.Equal(t, n+1, utf8.RuneCountInString(got))
	}
	assert.Empty(t, randomPrefix("", func(int) int { return 0 }))
}

func TestUsedCoversRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "used.txt")
	used, err := readUsedCovers(path)
	require.NoError(t, err)
	assert.Empty(t, used, "a missing file is an empty list")

	require.NoError(t, appendUsedCovers(path, []mediaRef{{id: 3}, {id: 9}}))
	require.NoError(t, appendUsedCovers(path, []mediaRef{{id: 12}}))
	used, err = readUsedCovers(path)
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{3: true, 9: true, 12: true}, used)

	require.NoError(t, os.WriteFile(path, []byte("3\nx\n"), 0o600))
	_, err = readUsedCovers(path)
	require.Error(t, err)
}

// A call the step ended before it was answered is counted apart from the
// latency samples and the errors, and still puts its step in the report.
func TestRecorderCountsCancelledCalls(t *testing.T) {
	t.Parallel()
	r := newRecorder()
	r.cancel("stress-4", "media.search")
	r.cancel("stress-4", "media.search")
	sums := r.summaries()
	require.Len(t, sums, 1)
	assert.Equal(t, 2, sums[0].Cancelled)
	assert.Zero(t, sums[0].Count)
	assert.Zero(t, sums[0].ErrCount)
	var buf bytes.Buffer
	writeTable(&buf, sums)
	assert.Contains(t, buf.String(), "cancelled stress-4 media.search x2")
}

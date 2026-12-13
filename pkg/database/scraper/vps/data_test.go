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
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newDataStore(t *testing.T, srv *fakeServer) *dataStore {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &dataStore{
		fs: afero.NewMemMapFs(), client: newClient(nil, clockwork.NewFakeClock(), 0), dir: dataDir, base: ts.URL,
		freeSpace: func(string) (uint64, error) { return 1 << 40, nil },
	}
}

func gameIDs(games []rawGame) []string {
	out := make([]string, 0, len(games))
	for i := range games {
		out = append(out, games[i].ID)
	}
	return out
}

func TestDataStoreFollowsStamp(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t, afmJSON)
	d := newDataStore(t, srv)

	games, err := d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))
	stamp, err := afero.ReadFile(d.fs, filepath.Join(dataDir, stampName))
	require.NoError(t, err)
	assert.Equal(t, "1700000000000", string(stamp))

	srv.set(func() { srv.db = "[" + mmJSON + "]" })
	games, err = d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games), "an unchanged stamp keeps the stored copy")
	assert.Len(t, srv.calls(dbPath), 1)

	games, err = d.load(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, []string{"mm1"}, gameIDs(games), "force downloads again")

	srv.set(func() {
		srv.db = "[" + afmJSON + "," + mmJSON + "]"
		srv.stamp = " 1700000000001\n"
	})
	games, err = d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1", "mm1"}, gameIDs(games), "a new stamp downloads again")
	stamp, err = afero.ReadFile(d.fs, filepath.Join(dataDir, stampName))
	require.NoError(t, err)
	assert.Equal(t, "1700000000001", string(stamp))
}

func TestDataStoreKeepsStoredCopy(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t, afmJSON)
	d := newDataStore(t, srv)
	_, err := d.load(t.Context(), false)
	require.NoError(t, err)

	// The server is down.
	srv.set(func() { srv.status[stampPath] = http.StatusBadGateway })
	games, err := d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))

	// A broken new database never replaces the stored one.
	srv.set(func() {
		delete(srv.status, stampPath)
		srv.stamp = "1700000000005"
		srv.db = `[{"id":"x"`
	})
	games, err = d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))
	stamp, err := afero.ReadFile(d.fs, filepath.Join(dataDir, stampName))
	require.NoError(t, err)
	assert.Equal(t, "1700000000000", string(stamp))
	exists, err := afero.Exists(d.fs, filepath.Join(dataDir, dbName+".part"))
	require.NoError(t, err)
	assert.False(t, exists)

	// The download fails outright.
	srv.set(func() { srv.status[dbPath] = http.StatusServiceUnavailable })
	games, err = d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))

	// A forced run still falls back.
	games, err = d.load(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))
}

func TestDataStoreReplacesUnreadableCopy(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t, afmJSON)
	d := newDataStore(t, srv)
	_, err := d.load(t.Context(), false)
	require.NoError(t, err)
	require.NoError(t, afero.WriteFile(d.fs, filepath.Join(dataDir, dbName), []byte("garbage"), 0o600))
	games, err := d.load(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"afm1"}, gameIDs(games))
	assert.Len(t, srv.calls(dbPath), 2)
}

func TestDataStoreFailsWithoutCopy(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t, afmJSON)
	srv.status[stampPath] = http.StatusInternalServerError
	d := newDataStore(t, srv)
	_, err := d.load(t.Context(), false)
	require.ErrorIs(t, err, ErrBusy)

	srv.set(func() {
		delete(srv.status, stampPath)
		srv.stamp = "not a number"
	})
	_, err = d.load(t.Context(), false)
	require.ErrorContains(t, err, "change stamp is not a number")

	srv.set(func() { srv.stamp = "1" })
	d.freeSpace = func(string) (uint64, error) { return 1 << 20, nil }
	_, err = d.load(t.Context(), false)
	require.ErrorIs(t, err, errDBSpace)
	assert.Empty(t, srv.calls(dbPath))

	d.freeSpace = func(string) (uint64, error) { return 0, errors.New("unknown") }
	_, err = d.load(t.Context(), false)
	require.NoError(t, err, "unknown free space does not refuse")
}

func TestParseStamp(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"1700000000000":         "1700000000000",
		"\t42 \n":               "42",
		"0042":                  "42",
		"":                      "",
		"0":                     "",
		"-5":                    "",
		"1.5":                   "",
		"abc":                   "",
		"123456789012345678901": "",
	} {
		got, ok := parseStamp([]byte(in))
		assert.Equal(t, want, got, in)
		assert.Equal(t, want != "", ok, in)
	}
}

func TestParseGames(t *testing.T) {
	t.Parallel()
	games, err := parseGames(strings.NewReader(`[]`))
	require.NoError(t, err)
	assert.Empty(t, games)

	games, err = parseGames(strings.NewReader(
		`[{"id":"a","name":"A","year":"1990","players":null,"theme":"x","tableFiles":[{"updatedAt":"x"}]},` +
			`{"id":"b","name":"B","year":1991,"MPU":"Williams System 11"}]`))
	require.NoError(t, err, "a field of the wrong type is left empty")
	require.Len(t, games, 2)
	assert.Equal(t, "a", games[0].ID)
	assert.Zero(t, games[0].Year)
	assert.Equal(t, 1991, games[1].Year)
	assert.Equal(t, "Williams System 11", games[1].MPU)

	games, err = parseGames(strings.NewReader("[{\"id\":\"a\"}]\n \t"))
	require.NoError(t, err, "trailing white space is allowed")
	require.Len(t, games, 1)

	for _, bad := range []string{``, `{}`, `"x"`, `[1,`, `[{"id":`, `[{} {}]`, `[] garbage`, `[][]`, `[]{}`} {
		_, err = parseGames(strings.NewReader(bad))
		require.Error(t, err, bad)
	}

	var many strings.Builder
	many.WriteString(`[{"id":"a","tableFiles":[`)
	for i := range maxFiles + 10 {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"updatedAt":1}`)
	}
	many.WriteString(`]}]`)
	games, err = parseGames(strings.NewReader(many.String()))
	require.NoError(t, err)
	assert.Len(t, games[0].TableFiles, maxFiles)
}

func TestParseGamesRefusesTooMany(t *testing.T) {
	t.Parallel()
	body := "[" + strings.Repeat("{},", maxGames) + "{}]"
	_, err := parseGames(strings.NewReader(body))
	require.ErrorContains(t, err, "more than")
}

func FuzzParseGames(f *testing.F) {
	f.Add(`[` + afmJSON + `,` + mmJSON + `]`)
	f.Add(`[{"id":1,"name":["x"],"tableFiles":{}}]`)
	f.Add(`[`)
	f.Fuzz(func(t *testing.T, s string) {
		games, err := parseGames(strings.NewReader(s))
		if err != nil {
			return
		}
		require.LessOrEqual(t, len(games), maxGames)
		idx := newIndex(games)
		for id, g := range idx.byID {
			require.Equal(t, id, g.id)
			require.True(t, idPattern().MatchString(g.id))
			require.LessOrEqual(t, len(g.name), maxTextLen)
			require.LessOrEqual(t, len(g.themes), maxListLen)
			require.LessOrEqual(t, len(g.tableFiles), maxFiles)
		}
	})
}

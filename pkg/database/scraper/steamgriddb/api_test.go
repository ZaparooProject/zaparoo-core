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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeEnvelope(t *testing.T) {
	t.Parallel()
	data, err := decodeEnvelope([]byte(`{"success":true,"data":{"id":1}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1}`, string(data))

	_, err = decodeEnvelope([]byte(`{"success":false,"errors":["Game not found"]}`))
	require.ErrorIs(t, err, ErrNotFound)

	_, err = decodeEnvelope([]byte(`{"success":false,"errors":["nope ` + testKey + `"]}`))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testKey, "a refused reply's text is not echoed")

	_, err = decodeEnvelope([]byte(`<html>`))
	require.ErrorIs(t, err, errUnreadable)

	assert.Equal(t, "a; b", envelopeErrors([]byte(`{"errors":["a","b"]}`)))
	assert.Empty(t, envelopeErrors([]byte(`x`)))
}

func TestDecodeGameFlexibleFields(t *testing.T) {
	t.Parallel()
	g, err := decodeGame([]byte(`{"id":"42","name":"Portal","release_date":1191974400}`))
	require.NoError(t, err)
	assert.Equal(t, flexInt(42), g.ID)
	assert.Equal(t, 2007, g.year())

	g, err = decodeGame([]byte(`{"id":7.0,"name":"X","release_date":null}`))
	require.NoError(t, err)
	assert.Equal(t, flexInt(7), g.ID)
	assert.Zero(t, g.year())

	_, err = decodeGame([]byte(`{"id":0}`))
	require.ErrorIs(t, err, ErrNotFound)
	_, err = decodeGame([]byte(`{"id":{"x":1}}`))
	require.ErrorIs(t, err, ErrNotFound)
	_, err = decodeGame([]byte(`[]`))
	require.ErrorIs(t, err, errUnreadable)
}

func TestDecodeGamesAndAssets(t *testing.T) {
	t.Parallel()
	games, err := decodeGames([]byte(`[{"id":1,"name":"A"},{"name":"no id"},"junk",{"id":-2}]`))
	require.NoError(t, err)
	require.Len(t, games, 1)
	assert.Equal(t, "A", games[0].Name)

	games, err = decodeGames([]byte(`null`))
	require.NoError(t, err)
	assert.Empty(t, games)
	_, err = decodeGames([]byte(`{}`))
	require.ErrorIs(t, err, errUnreadable)

	list, err := decodeAssets([]byte(`[{"id":3,"score":"5","width":600,"height":"900","mime":"image/png",` +
		`"url":"u","nsfw":"0","humor":0,"epilepsy":"maybe"},{"id":0},7]`))
	require.NoError(t, err)
	require.Len(t, list, 1)
	a := list[0]
	assert.Equal(t, flexInt(5), a.Score)
	assert.Equal(t, flexInt(900), a.Height)
	assert.False(t, bool(a.NSFW))
	assert.False(t, bool(a.Humor))
	assert.True(t, bool(a.Epilepsy), "a flag in an unknown form counts as set")

	list, err = decodeAssets([]byte(`null`))
	require.NoError(t, err)
	assert.Empty(t, list)
	_, err = decodeAssets([]byte(`"x"`))
	require.ErrorIs(t, err, errUnreadable)
}

func TestSearchEscapesAndBoundsTerm(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	c := newClient(nil, clockwork.NewFakeClock(), ts.URL+apiPath, "", testKey, 0)

	_, err := c.search(t.Context(), "AC/DC: Live?#1")
	require.NoError(t, err)
	calls := srv.calls(apiPath + "/search/autocomplete/")
	require.Len(t, calls, 1)
	assert.Equal(t, apiPath+"/search/autocomplete/AC/DC: Live?#1", calls[0].path)
	assert.Empty(t, calls[0].query, "the title is escaped into the path")

	_, err = c.search(t.Context(), strings.Repeat("é", maxSearchTerm))
	require.NoError(t, err)
	calls = srv.calls(apiPath + "/search/autocomplete/")
	require.Len(t, calls, 2)
	assert.LessOrEqual(t, len(strings.TrimPrefix(calls[1].path, apiPath+"/search/autocomplete/")), maxSearchTerm)

	games, err := c.search(t.Context(), "  ")
	require.NoError(t, err)
	assert.Nil(t, games)
	assert.Len(t, srv.calls(apiPath+"/search/"), 2, "a blank title sends nothing")
}

func TestVerifyLogin(t *testing.T) {
	t.Parallel()
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	require.NoError(t, VerifyLogin(t.Context(), nil, ts.URL+apiPath, testKey))
	err := VerifyLogin(t.Context(), nil, ts.URL+apiPath, "wrong")
	require.ErrorIs(t, err, ErrBadLogin)
	require.ErrorIs(t, VerifyLogin(t.Context(), nil, ts.URL+apiPath, " "), ErrBadLogin)
	require.ErrorIs(t, VerifyLogin(t.Context(), nil, "http://steamgriddb.example", testKey), ErrInsecureServer)

	srv.set(func() { srv.status[apiPath+"/search/autocomplete/tetris"] = http.StatusServiceUnavailable })
	err = VerifyLogin(t.Context(), nil, ts.URL+apiPath, testKey)
	require.ErrorIs(t, err, ErrBusy)
	assert.NotContains(t, err.Error(), testKey)

	// A wrong base path answers 404, which is not a working login.
	require.Error(t, VerifyLogin(t.Context(), nil, ts.URL+"/wrong/api", testKey))
}

func TestSavedKey(t *testing.T) {
	t.Parallel()
	const base = "https://www.steamgriddb.com/api/v2"
	creds := map[string]config.CredentialEntry{
		"https://www.steamgriddb.com":        {Bearer: "online-token"},
		"https://www.steamgriddb.com/api":    {Username: "someone", Password: "site-password"},
		"https://www.steamgriddb.com/api/v2": {Password: "specific-key"},
		"www.steamgriddb.com":                {Password: "general-key"},
		"https://other.example":              {Password: "other-key"},
	}
	assert.Equal(t, []string{"https://www.steamgriddb.com/api/v2", "www.steamgriddb.com"},
		SavedKeyDomains(creds, base), "only key entries, the most specific first")
	assert.Equal(t, "specific-key", SavedKey(creds, base))
	assert.Len(t, creds, 5, "the caller's map is left alone")

	// A bearer token for the same host does not hide the key behind it.
	behind := map[string]config.CredentialEntry{
		"https://www.steamgriddb.com/api/v2": {Bearer: "online-token"},
		"www.steamgriddb.com":                {Password: "the-key"},
	}
	assert.Equal(t, "the-key", SavedKey(behind, base))

	assert.Empty(t, SavedKey(nil, base))
	assert.Empty(t, SavedKeyDomains(map[string]config.CredentialEntry{
		"https://www.steamgriddb.com": {Password: "x", LinkedVia: "online.example"},
	}, base))
}

func FuzzDecodeEnvelope(f *testing.F) {
	f.Add([]byte(`{"success":true,"data":[]}`))
	f.Add([]byte(`{"success":false,"errors":["Game not found"]}`))
	f.Add([]byte(`{"success":"yes"}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		data, err := decodeEnvelope(body)
		if err != nil && data != nil {
			t.Fatal("data with an error")
		}
		_ = envelopeErrors(body)
	})
}

func FuzzDecodeGames(f *testing.F) {
	f.Add([]byte(`[{"id":1,"name":"A","release_date":946684800}]`))
	f.Add([]byte(`[{"id":"7","release_date":"1e300"}]`))
	f.Add([]byte(`{"id":3}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		games, err := decodeGames(body)
		if err == nil {
			for _, g := range games {
				if g.ID <= 0 {
					t.Fatalf("kept a game without an ID: %+v", g)
				}
				_ = g.year()
			}
		}
		g, err := decodeGame(body)
		if err == nil && (g == nil || g.ID <= 0) {
			t.Fatalf("game without an ID and no error: %+v", g)
		}
	})
}

func FuzzDecodeAssets(f *testing.F) {
	f.Add([]byte(`[{"id":1,"score":3,"width":600,"height":900,"mime":"image/png","url":"https://c/i/a.png"}]`))
	f.Add([]byte(`[{"id":"2","nsfw":"true","humor":1,"epilepsy":null}]`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, body []byte) {
		list, err := decodeAssets(body)
		if err != nil {
			return
		}
		for _, a := range list {
			if a.ID <= 0 {
				t.Fatalf("kept an image without an ID: %+v", a)
			}
		}
	})
}

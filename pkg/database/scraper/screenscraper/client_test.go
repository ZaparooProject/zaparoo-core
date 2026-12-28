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

package screenscraper

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testDevID       = "test-dev-id"
	testDevPassword = "dev-secret-4b1f" //nolint:gosec // test fixture
	testUser        = "tester"
	testPassword    = "user-secret-9c2e" //nolint:gosec // test fixture
)

func TestMain(m *testing.M) {
	devID, devPassword = testDevID, testDevPassword
	m.Run()
}

// requireNoSecret fails when s carries any credential.
func requireNoSecret(t *testing.T, s string) {
	t.Helper()
	for _, secret := range []string{testDevPassword, testPassword, "devpassword", "sspassword"} {
		require.NotContains(t, s, secret)
	}
}

func TestStatusError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		want error
		body string
		code int
	}{
		{code: http.StatusOK, body: `{"response":{}}`},
		{code: http.StatusOK, body: "Erreur de login : Vérifier vos identifiants !", want: ErrBadLogin},
		{code: http.StatusUnauthorized, want: ErrBusy},
		{code: http.StatusForbidden, body: "Erreur de login", want: ErrBadLogin},
		{code: http.StatusForbidden, body: "nope", want: ErrBadDevCredentials},
		{code: http.StatusNotFound, want: ErrNotFound},
		{code: http.StatusLocked, want: ErrAPIClosed},
		{code: http.StatusUpgradeRequired, want: ErrBlacklisted},
		{code: http.StatusTooManyRequests, want: ErrRateLimited},
		{code: 430, want: ErrDailyQuota},
		{code: 431, want: ErrTooManyUnknown},
		{code: http.StatusBadGateway, want: ErrBusy},
	}
	for _, tt := range tests {
		err := statusError(tt.code, []byte(tt.body))
		if tt.want == nil {
			require.NoError(t, err, "HTTP %d", tt.code)
			continue
		}
		require.ErrorIs(t, err, tt.want, "HTTP %d", tt.code)
	}

	err := statusError(http.StatusBadRequest, []byte("Erreur : champ manquant"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "champ manquant")
}

func TestFatalErrors(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		ErrBadLogin, ErrBadDevCredentials, ErrAPIClosed, ErrBlacklisted,
		ErrDailyQuota, ErrTooManyUnknown, ErrNoDevCredentials,
	} {
		assert.True(t, fatal(err), "%v", err)
	}
	for _, err := range []error{ErrNotFound, ErrBusy, ErrRateLimited, mediastore.ErrBadMedia, errors.New("x")} {
		assert.False(t, fatal(err), "%v", err)
	}
}

func TestErrorTextRedacts(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		"see https://api.example/jeuInfos.php?devid=x",
		"bad devpassword=" + testDevPassword,
		"ssid=tester sspassword=" + testPassword,
	} {
		got := errorText([]byte(body))
		assert.Equal(t, "error reply", got)
	}
	assert.Equal(t, "error reply", errorText([]byte("Erreur : mot de passe "+testPassword)))
	assert.Equal(t, "error reply", errorText([]byte("Erreur : "+testPassword), testPassword))
	assert.Equal(t, "error reply", errorText([]byte("Erreur : "+testDevPassword)))
	assert.Equal(t, "error reply", errorText([]byte(strings.Repeat("a", 150)+testPassword), testPassword),
		"a secret the excerpt would cut in half is still caught")
	err := statusError(http.StatusBadRequest, []byte("Erreur : "+testPassword), testPassword)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testPassword)
	assert.Equal(t, "Erreur : Jeu non trouvée !", errorText([]byte(" Erreur : Jeu non trouvée ! ")))
	assert.Len(t, errorText([]byte(strings.Repeat("a", 500))), 160)
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection reset")
}

func TestGetTransportErrorHasNoCredentials(t *testing.T) {
	t.Parallel()
	c := newClient(&http.Client{Transport: failingTransport{}}, "http://ss.invalid/api2",
		Login{Username: testUser, Password: testPassword})
	_, err := c.get(t.Context(), "jeuInfos.php", nil, maxReplyBytes)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection reset")
	assert.Contains(t, err.Error(), "jeuInfos.php")
	requireNoSecret(t, err.Error())
	assert.NotContains(t, err.Error(), "ss.invalid")
}

func TestGetErrorReplyHasNoCredentials(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Echo the request back, as the server's error pages do.
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(r.URL.String())) //nolint:gosec // test echo
	}))
	t.Cleanup(ts.Close)
	c := newClient(ts.Client(), ts.URL, Login{Username: testUser, Password: testPassword})
	_, err := c.get(t.Context(), "jeuInfos.php", nil, maxReplyBytes)
	require.Error(t, err)
	requireNoSecret(t, err.Error())
}

func TestGetSendsCredentialsAndSoftname(t *testing.T) {
	t.Parallel()
	var got map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		got = map[string]string{}
		for k := range q {
			got[k] = q.Get(k)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(ts.Close)
	c := newClient(ts.Client(), ts.URL+"/", Login{Username: testUser, Password: testPassword})
	_, err := c.get(t.Context(), "ssuserInfos.php", nil, maxReplyBytes)
	require.NoError(t, err)
	assert.Equal(t, testDevID, got["devid"])
	assert.Equal(t, testDevPassword, got["devpassword"])
	assert.Equal(t, testUser, got["ssid"])
	assert.Equal(t, testPassword, got["sspassword"])
	assert.Equal(t, "json", got["output"])
	assert.True(t, strings.HasPrefix(got["softname"], "zaparoo-core-"))

	anon := newClient(ts.Client(), ts.URL, Login{})
	_, err = anon.get(t.Context(), "ssuserInfos.php", nil, maxReplyBytes)
	require.NoError(t, err)
	assert.NotContains(t, got, "ssid")
	assert.NotContains(t, got, "sspassword")
}

func TestGetRefusesOversizedReply(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
	}))
	t.Cleanup(ts.Close)
	c := newClient(ts.Client(), ts.URL, Login{})
	_, err := c.get(t.Context(), "mediaJeu.php", nil, 50)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than")
}

func TestDownloadStreamsWithinLimit(t *testing.T) {
	t.Parallel()
	bodies := map[string]struct {
		body string
		code int
	}{
		"/ok.php":    {strings.Repeat("x", 1000), http.StatusOK},
		"/big.php":   {strings.Repeat("x", 1001), http.StatusOK},
		"/login.php": {"Erreur de login : verifier vos identifiants !", http.StatusOK},
		"/echo.php":  {"Erreur : mot de passe " + testPassword, http.StatusBadRequest},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := bodies[r.URL.Path]
		w.WriteHeader(b.code)
		_, _ = w.Write([]byte(b.body))
	}))
	t.Cleanup(ts.Close)
	c := newClient(ts.Client(), ts.URL, Login{Username: testUser, Password: testPassword})

	var buf bytes.Buffer
	head, n, err := c.download(t.Context(), "ok.php", nil, 1000, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), n)
	assert.Len(t, head, 512)
	assert.Equal(t, 1000, buf.Len(), "the whole reply is written out")

	_, _, err = c.download(t.Context(), "big.php", nil, 1000, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than")

	_, _, err = c.download(t.Context(), "login.php", nil, 1000, io.Discard)
	require.ErrorIs(t, err, ErrBadLogin)

	_, _, err = c.download(t.Context(), "echo.php", nil, 1000, io.Discard)
	require.Error(t, err)
	requireNoSecret(t, err.Error())
}

func TestGameQueryValues(t *testing.T) {
	t.Parallel()
	q := &gameQuery{
		CRC: "abcd1234", MD5: "ff00", SHA1: "aa", RomName: "Game (USA).nes",
		RomType: "rom", SystemID: 3, Size: 40976,
	}
	v := q.values()
	assert.Equal(t, "ABCD1234", v.Get("crc"))
	assert.Equal(t, "FF00", v.Get("md5"))
	assert.Equal(t, "AA", v.Get("sha1"))
	assert.Equal(t, "Game (USA).nes", v.Get("romnom"))
	assert.Equal(t, "3", v.Get("systemeid"))
	assert.Equal(t, "40976", v.Get("romtaille"))
	assert.False(t, v.Has("gameid"))
	assert.False(t, v.Has("serialnum"))

	v = (&gameQuery{GameID: "12"}).values()
	assert.Equal(t, "12", v.Get("gameid"))
	assert.False(t, v.Has("systemeid"))
	assert.False(t, v.Has("romtaille"))
}

func TestDecodeReply(t *testing.T) {
	t.Parallel()
	reply, err := decodeReply([]byte(`{"response":{"jeu":{"id":"5","rotation":270}}}`))
	require.NoError(t, err)
	require.NotNil(t, reply.Response.Jeu)
	assert.Equal(t, "270", reply.Response.Jeu.Rotation)

	reply, err = decodeReply([]byte(`{"response":{"jeu":{"id":"5","rotation":"90"}}}`))
	require.NoError(t, err)
	assert.Equal(t, "90", reply.Response.Jeu.Rotation)

	_, err = decodeReply([]byte("Erreur : Rom/Iso/Dossier non trouvée !"))
	require.ErrorIs(t, err, ErrNotFound)

	_, err = decodeReply([]byte(`{"response":`))
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFound)
}

func FuzzDecodeReply(f *testing.F) {
	f.Add([]byte(`{"response":{"ssuser":{"id":"x","maxthreads":"2"},"jeu":{"id":"1","rotation":90,` +
		`"noms":[{"region":"us","text":"A"}],"medias":[{"type":"box-2D","url":"u"}]}}}`))
	f.Add([]byte(`{"response":{"jeux":[{"id":"1"},{}]}}`))
	f.Add([]byte("Erreur"))
	f.Add([]byte(`{"response":{"jeu":{"rotation":{}}}}`))
	f.Fuzz(func(_ *testing.T, body []byte) {
		reply, err := decodeReply(body)
		if err != nil {
			return
		}
		if u := reply.Response.SSUser; u != nil {
			q := u.quota()
			_ = q.RemainingToday()
		}
		if g := reply.Response.Jeu; g != nil {
			r := &run{unmapped: newUnmapped()}
			p := prefs{regions: []string{"us"}, langs: []string{"en"}}
			_ = r.buildMetadata(matched{game: g, byFile: true}, &p)
			for i := range g.Medias {
				_, _, _ = mediaRequest(g.Medias[i].URL)
			}
		}
	})
}

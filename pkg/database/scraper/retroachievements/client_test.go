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

package retroachievements

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedirectDropsReferer(t *testing.T) {
	t.Parallel()
	var mu syncutil.Mutex
	var referer string
	mux := http.NewServeMux()
	mux.HandleFunc("/API/API_GetUserProfile.php", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/moved", http.StatusFound)
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		referer = r.Header.Get("Referer")
		mu.Unlock()
		_, _ = io.WriteString(w, `{}`)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	c := newClient(ts.Client(), clockwork.NewRealClock(), ts.URL, ts.URL, testKey, 0)
	var out userProfile
	require.NoError(t, c.api(t.Context(), "API_GetUserProfile", url.Values{"u": {"player"}}, &out))
	mu.Lock()
	defer mu.Unlock()
	assert.NotContains(t, referer, testKey, "the redirected request must not carry the key in Referer")
	assert.Empty(t, referer)
}

func TestImageRefusalIsNotBadLogin(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(ts.Close)

	c := newClient(ts.Client(), clockwork.NewRealClock(), ts.URL, ts.URL, testKey, 0)
	_, _, err := c.download(t.Context(), "/Images/012345.png", imageMaxBytes, io.Discard)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrBadLogin, "the image host never sees the key")
	assert.False(t, fatal(err))
}

func TestStripURLKeepsCancellation(t *testing.T) {
	t.Parallel()
	c := &client{key: testKey}
	err := c.stripURL(&url.Error{
		Op: "Get", URL: "https://retroachievements.org/API/x.php?y=" + testKey, Err: context.Canceled,
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), testKey)
	assert.NotContains(t, err.Error(), "retroachievements.org")
}

func TestDownloadMediaReportsCancellationAfterError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Images/000100.png" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// The run is stopped while the second image is downloading.
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(ts.Close)

	fs := afero.NewMemMapFs()
	r := &run{
		fs:     fs,
		client: newClient(ts.Client(), clockwork.NewRealClock(), ts.URL, ts.URL, testKey, 0),
		store: mediastore.New(fs, mediaDir, ImageDir, func(string) (uint64, error) {
			return 1 << 40, nil
		}),
		mediaWanted: map[string]bool{
			config.ScraperMediaBoxart: true, config.ScraperMediaTitleshot: true,
		},
		maxImageSize: 512,
		opts:         scraper.ScrapeOptions{},
	}
	game := &gameDetails{ImageBoxArt: "/Images/000100.png", ImageTitle: "/Images/000101.png"}
	out := r.downloadMedia(ctx, "NES", 1, game)
	require.ErrorIs(t, out.err, context.Canceled, "a stopped run is reported as stopped")
	assert.Empty(t, out.props)
}

func TestGameListPathSeparatesServers(t *testing.T) {
	t.Parallel()
	public := &run{cacheDir: cacheDir, client: newClient(nil, nil, "", "", testKey, 0)}
	other := &run{cacheDir: cacheDir, client: newClient(nil, nil, "https://ra.example", "", testKey, 0)}
	another := &run{cacheDir: cacheDir, client: newClient(nil, nil, "https://ra2.example", "", testKey, 0)}
	assert.Equal(t, filepath.Join(cacheDir, "gamelist-7.json"), public.listPath(7),
		"the public server keeps its file name")
	assert.NotEqual(t, public.listPath(7), other.listPath(7))
	assert.NotEqual(t, other.listPath(7), another.listPath(7))
}

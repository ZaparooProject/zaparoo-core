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

package backup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRemoteObjectServer serves locate and pack download for one pack. locate
// is the response the server gives to every locate request.
func newRemoteObjectServer(
	t *testing.T, pack *testPackFixture, locate func(hashes []string) remoteLocateResponse,
) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/backup-objects/locate":
			var req remoteLocateRequest
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writeJSON(t, w, locate(req.Hashes))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/backup-packs/"+pack.packHash:
			_, _ = w.Write(pack.body)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func assertNoStagingLeft(t *testing.T, mgr *Manager) {
	t.Helper()
	staging, err := filepath.Glob(filepath.Join(mgr.backupDir(), remoteRestoreStagingPrefix+"*"))
	require.NoError(t, err)
	assert.Empty(t, staging, "remote object staging must be removed")
}

func TestFetchRemoteObjectWritesVerifiedObject(t *testing.T) {
	env := newBackupTestEnv(t, platformids.Mister)
	card := []byte("arcade-card-data")
	other := []byte("unrelated-object")
	hash := sha256Hex(card)
	pack := newTestPackFixture(t, other, card)
	server := newRemoteObjectServer(t, pack, pack.locateResponse)
	configureRemoteTestAuth(t, env.Manager, server.URL)

	destination := filepath.Join(env.DataDir, config.ArcadeCardsDir, hash+".bin")
	err := env.Manager.FetchRemoteObject(context.Background(), hash, int64(len(card)), destination)
	require.NoError(t, err)

	// #nosec G304 -- destination is inside the test's temporary directory.
	data, err := os.ReadFile(destination)
	require.NoError(t, err)
	assert.Equal(t, card, data)
	entries, err := os.ReadDir(filepath.Dir(destination))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "only the object itself is left in the destination directory")
	assertNoStagingLeft(t, env.Manager)
}

func TestFetchRemoteObjectReportsNotFound(t *testing.T) {
	env := newBackupTestEnv(t, platformids.Mister)
	pack := newTestPackFixture(t, []byte("something-else"))
	server := newRemoteObjectServer(t, pack, pack.locateResponse)
	configureRemoteTestAuth(t, env.Manager, server.URL)

	hash := sha256Hex([]byte("never-uploaded"))
	destination := filepath.Join(env.DataDir, config.ArcadeCardsDir, hash+".bin")
	err := env.Manager.FetchRemoteObject(context.Background(), hash, 14, destination)
	require.ErrorIs(t, err, ErrRemoteObjectNotFound)
	assert.False(t, IsRemoteUnlinkedError(err))
	_, statErr := os.Stat(destination)
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestFetchRemoteObjectRejectsHashMismatch(t *testing.T) {
	env := newBackupTestEnv(t, platformids.Mister)
	served := []byte("tampered-bytes")
	wanted := []byte("original-bytes")
	require.Len(t, served, len(wanted))
	pack := newTestPackFixture(t, served)
	hash := sha256Hex(wanted)
	// The server claims the pack holds the wanted object, but its bytes are
	// different. The pack itself is intact, so only the slice check fails.
	server := newRemoteObjectServer(t, pack, func([]string) remoteLocateResponse {
		return remoteLocateResponse{Packs: []remotePackObjects{{
			PackHash: pack.packHash, SizeBytes: int64(len(pack.body)),
			Objects: []remotePackObjectRef{{Hash: hash, Offset: 0, Length: int64(len(wanted))}},
		}}}
	})
	configureRemoteTestAuth(t, env.Manager, server.URL)

	destination := filepath.Join(env.DataDir, config.ArcadeCardsDir, hash+".bin")
	err := env.Manager.FetchRemoteObject(context.Background(), hash, int64(len(wanted)), destination)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hash mismatch")
	entries, readErr := os.ReadDir(filepath.Dir(destination))
	require.NoError(t, readErr)
	assert.Empty(t, entries, "a rejected object must leave no file behind")
	assertNoStagingLeft(t, env.Manager)
}

func TestFetchRemoteObjectUnlinked(t *testing.T) {
	env := newBackupTestEnv(t, platformids.Mister)
	config.ClearAuthCfgForTesting()
	t.Cleanup(config.ClearAuthCfgForTesting)

	hash := sha256Hex([]byte("card"))
	destination := filepath.Join(env.DataDir, config.ArcadeCardsDir, hash+".bin")
	err := env.Manager.FetchRemoteObject(context.Background(), hash, 4, destination)
	require.Error(t, err)
	assert.True(t, IsRemoteUnlinkedError(err))
	require.NotErrorIs(t, err, ErrRemoteObjectNotFound)
	_, statErr := os.Stat(filepath.Dir(destination))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestFetchRemoteObjectValidatesArguments(t *testing.T) {
	t.Parallel()
	env := newBackupTestEnv(t, platformids.Mister)
	destination := filepath.Join(env.DataDir, config.ArcadeCardsDir, "card.bin")
	valid := strings.Repeat("a", 64)

	tests := []struct {
		name string
		hash string
		size int64
	}{
		{name: "uppercase hash", hash: strings.Repeat("A", 64), size: 1},
		{name: "short hash", hash: strings.Repeat("a", 63), size: 1},
		{name: "non-hex hash", hash: strings.Repeat("g", 64), size: 1},
		{name: "path traversal hash", hash: "../" + strings.Repeat("a", 61), size: 1},
		{name: "zero size", hash: valid, size: 0},
		{name: "negative size", hash: valid, size: -1},
		{name: "oversized", hash: valid, size: MaxRemoteObjectFetchBytes + 1},
	}
	for _, tt := range tests {
		err := env.Manager.FetchRemoteObject(context.Background(), tt.hash, tt.size, destination)
		require.Error(t, err, tt.name)
		assert.False(t, IsRemoteUnlinkedError(err), tt.name)
	}
}

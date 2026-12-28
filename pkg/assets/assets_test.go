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

package assets

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppEmbedCompressedOnly(t *testing.T) {
	t.Parallel()
	err := fs.WalkDir(App, ".", func(name string, entry fs.DirEntry, err error) error {
		require.NoError(t, err)
		if entry.IsDir() || name == "_app/packed/placeholder" {
			return nil
		}
		require.True(t, strings.HasPrefix(name, "_app/packed/dist/"), "unexpected embedded file: %s", name)
		require.True(t, strings.HasSuffix(name, ".gz"), "raw embedded file: %s", name)
		data, readErr := App.ReadFile(name)
		require.NoError(t, readErr)
		reader, gzipErr := gzip.NewReader(bytes.NewReader(data))
		require.NoError(t, gzipErr)
		//nolint:gosec // Verify checksums of build-time embedded assets, not network input.
		_, copyErr := io.Copy(io.Discard, reader)
		require.NoError(t, copyErr, "invalid compressed asset: %s", name)
		require.NoError(t, reader.Close())
		return nil
	})
	require.NoError(t, err)
}

func resetSystemMetadataCache(t *testing.T) {
	t.Helper()
	systemMetadataCache = sync.Map{}
	systemMetadataLoads = sync.Map{}
	readSystemMetadataFile = Systems.ReadFile
	notifySystemMetadataLoad = nil
	t.Cleanup(func() {
		systemMetadataCache = sync.Map{}
		systemMetadataLoads = sync.Map{}
		readSystemMetadataFile = Systems.ReadFile
		notifySystemMetadataLoad = nil
	})
}

func gateSystemMetadataLoads(callers int) func() {
	entered := make(chan struct{}, callers)
	notifySystemMetadataLoad = func() {
		entered <- struct{}{}
	}
	return func() {
		for range callers {
			<-entered
		}
	}
}

func TestGetSystemMetadata_CanonicalAndAlias(t *testing.T) {
	resetSystemMetadataCache(t)

	canonical, err := GetSystemMetadata("Genesis")
	require.NoError(t, err)
	assert.Equal(t, SystemMetadata{
		ID:             "Genesis",
		Name:           "Genesis",
		Category:       "Console",
		ReleaseDate:    "1988-10-29",
		Manufacturer:   "Sega",
		ManufacturerID: "sega",
	}, canonical)

	alias, err := GetSystemMetadata("MegaDrive")
	require.NoError(t, err)
	assert.Equal(t, canonical, alias)
	_, cached := systemMetadataCache.Load("Genesis")
	assert.True(t, cached)
}

func TestGetSystemMetadata_UsesCanonicalCacheEntry(t *testing.T) {
	resetSystemMetadataCache(t)

	cached := SystemMetadata{ID: "cached", Name: "cached metadata"}
	systemMetadataCache.Store("Genesis", cached)

	got, err := GetSystemMetadata("MegaDrive")
	require.NoError(t, err)
	assert.Equal(t, cached, got)
}

func TestGetSystemMetadata_ConcurrentReadErrorIsShared(t *testing.T) {
	resetSystemMetadataCache(t)

	readErr := errors.New("metadata read failed")
	const callers = 32
	waitForCallers := gateSystemMetadataLoads(callers)
	var reads atomic.Int32
	readSystemMetadataFile = func(string) ([]byte, error) {
		reads.Add(1)
		waitForCallers()
		return nil, readErr
	}

	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := GetSystemMetadata("MegaDrive")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		require.ErrorIs(t, err, readErr)
	}
	assert.Equal(t, int32(1), reads.Load())
}

func TestGetSystemMetadata_ConcurrentCalls(t *testing.T) {
	resetSystemMetadataCache(t)

	const callers = 32
	waitForCallers := gateSystemMetadataLoads(callers)
	var reads atomic.Int32
	readSystemMetadataFile = func(name string) ([]byte, error) {
		reads.Add(1)
		waitForCallers()
		return Systems.ReadFile(name)
	}

	results := make(chan SystemMetadata, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			metadata, err := GetSystemMetadata("MegaDrive")
			results <- metadata
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	for metadata := range results {
		assert.Equal(t, "Genesis", metadata.ID)
	}
	assert.Equal(t, int32(1), reads.Load())

	lateMetadata, err := GetSystemMetadata("MegaDrive")
	require.NoError(t, err)
	assert.Equal(t, "Genesis", lateMetadata.ID)
	assert.Equal(t, int32(1), reads.Load())
}

func TestGetSystemMetadata_HandheldCategory(t *testing.T) {
	resetSystemMetadataCache(t)

	for _, id := range []string{"NDS", "3DS", "PSP", "Vita", "NGage", "GameCom"} {
		metadata, err := GetSystemMetadata(id)
		require.NoError(t, err)
		assert.Equal(t, "Handheld", metadata.Category, id)
	}
	metadata, err := GetSystemMetadata("VirtualBoy")
	require.NoError(t, err)
	assert.Equal(t, "Console", metadata.Category, "the Virtual Boy is a tabletop console")
}

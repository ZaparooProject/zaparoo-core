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

package librarysync_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/librarysync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// referenceFingerprints describes the library the slow, obvious way: every
// present row of a game system, one tag lookup per row.
func referenceFingerprints(t *testing.T, mediaDB database.MediaDBI) map[string]struct{} {
	t.Helper()
	ctx := context.Background()
	fingerprints := make(map[string]struct{})
	after := int64(0)
	for {
		page, err := mediaDB.LibraryMediaPage(ctx, after, 10_000)
		require.NoError(t, err)
		if len(page) == 0 {
			return fingerprints
		}
		after = page[len(page)-1].MediaDBID
		for i := range page {
			system, err := systemdefs.GetSystem(page[i].SystemID)
			require.NoError(t, err)
			if system.GetMediaType() != systemdefs.MediaTypeGame {
				continue
			}
			tags, err := mediaDB.GetMediaTagsByMediaDBID(ctx, page[i].MediaDBID)
			require.NoError(t, err)
			identity, err := database.BuildMediaIdentity(
				system.GetMediaType(), page[i].SystemID, page[i].Name, page[i].Slug, tags,
			)
			require.NoError(t, err)
			fingerprints[identity.ObservationFingerprint] = struct{}{}
		}
	}
}

// assertInventoryMatchesReference checks that the committed inventory is,
// byte for byte, the bitmap of the account's ordinals for exactly the
// reference fingerprints, and that every one of them is cached with that
// ordinal as met by generation.
func assertInventoryMatchesReference(
	t *testing.T, f *librarySyncBench, reference map[string]struct{}, generation int64,
) {
	t.Helper()
	expected := roaring.New()
	fingerprints := make([]string, 0, len(reference))
	f.online.mu.Lock()
	for fingerprint := range reference {
		ordinal, ok := f.online.ordinals[fingerprint]
		require.True(t, ok, "the account never resolved %s", fingerprint)
		expected.Add(ordinal)
		fingerprints = append(fingerprints, fingerprint)
	}
	held := f.online.held
	f.online.mu.Unlock()
	expected.RunOptimize()
	body, err := expected.MarshalBinary()
	require.NoError(t, err)
	sum := sha256.Sum256(body)
	require.NotNil(t, held)
	assert.Equal(t, hex.EncodeToString(sum[:]), held.sha, "uploaded bitmap bytes")

	cached, err := f.db.MediaDB.GetLibraryOrdinals(context.Background(), fingerprints)
	require.NoError(t, err)
	assert.Len(t, cached, len(reference))
	f.online.mu.Lock()
	defer f.online.mu.Unlock()
	for fingerprint, entry := range cached {
		assert.Equal(t, f.online.ordinals[fingerprint], entry.Ordinal)
		assert.Equal(t, generation, entry.SeenGeneration, "a cached answer the walk met is marked seen")
	}
}

// TestSyncInventory_MatchesReferenceAcrossPasses pins the committed inventory
// and the ordinal cache to an independent description of the library over a
// first sync, an update with new games spread through the library, and an
// update with nothing new. The library is large enough that the walk records
// met fingerprints more than once.
func TestSyncInventory_MatchesReferenceAcrossPasses(t *testing.T) {
	t.Cleanup(librarysync.SetSeenFlushSizeForTest(3000))
	f := newLibrarySyncBench(t, 1000)
	reference := referenceFingerprints(t, f.db.MediaDB)
	require.Greater(t, len(reference), 3*3000)

	result := f.sync(t)
	assert.Equal(t, len(reference), result.ItemCount)
	assert.Equal(t, len(reference), result.Resolved)
	generation, err := f.db.MediaDB.IndexGeneration()
	require.NoError(t, err)
	assertInventoryMatchesReference(t, f, reference, generation)

	batches := f.online.resolvedBatches()
	asked := make(map[string]bool, len(reference))
	for i := range batches {
		assert.LessOrEqual(t, len(batches[i]), 500)
		for j := range batches[i] {
			fingerprint := batches[i][j].ObservationFingerprint
			assert.False(t, asked[fingerprint], "an identity is asked about once per walk")
			asked[fingerprint] = true
		}
	}

	assert.Len(t, batches, (len(reference)+499)/500, "requests are filled before they are sent")

	f.online.resetCalls()
	forgetEveryNthOrdinal(t, f.db.MediaDB, 97, f.now)
	f.bumpGeneration(t)
	result = f.sync(t)
	assert.Equal(t, len(reference), result.ItemCount)
	assert.Positive(t, result.Resolved)
	assert.Equal(t, 1, f.online.count(postResolve), "new games across the library are asked about together")
	generation++
	assertInventoryMatchesReference(t, f, reference, generation)

	f.online.resetCalls()
	f.bumpGeneration(t)
	result = f.sync(t)
	assert.Equal(t, len(reference), result.ItemCount)
	assert.Zero(t, result.Resolved)
	assert.Zero(t, f.online.count(postResolve))
	generation++
	assertInventoryMatchesReference(t, f, reference, generation)
}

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

package mediadb

import (
	"cmp"
	"math/rand"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestEntryTrigramsMatchEncodeTrigramID checks the sliding-window trigram
// walk the index build uses against encodeTrigramID applied window by window,
// which is what search encodes query trigrams with.
func TestEntryTrigramsMatchEncodeTrigramID(t *testing.T) {
	t.Parallel()
	alphabet := []byte("abcxyz0189-_ .A\x00\xff")
	rng := rand.New(rand.NewSource(3)) //nolint:gosec // Deterministic test data.
	for round := range 500 {
		data := make([]byte, rng.Intn(20))
		for i := range data {
			data[i] = alphabet[rng.Intn(len(alphabet))]
		}

		want := make([]uint32, trigramCount)
		for i := 0; i+3 <= len(data); i++ {
			if id, ok := encodeTrigramID(data[i], data[i+1], data[i+2]); ok {
				want[id]++
			}
		}
		lastSeen := make([]int32, trigramCount)
		for i := range lastSeen {
			lastSeen[i] = -1
		}
		// Each window as its own entry counts every occurrence, so repeats
		// are compared too.
		got := make([]uint32, trigramCount)
		for i := 0; i+3 <= len(data); i++ {
			countEntryTrigrams(data[i:i+3], int32(i), lastSeen, got) //nolint:gosec // Short test data.
		}
		assert.Equal(t, want, got, "round %d: %q", round, data)

		// The whole slug as one entry counts each distinct trigram once.
		for id := range want {
			want[id] = min(want[id], 1)
		}
		whole := make([]uint32, trigramCount)
		for i := range lastSeen {
			lastSeen[i] = -1
		}
		countEntryTrigrams(data, 0, lastSeen, whole)
		assert.Equal(t, want, whole, "round %d whole entry: %q", round, data)
	}
}

// TestStableOrderBySystemMatchesStableSort checks the counting sort against a
// stable sort by system DBID, on dense and sparse IDs.
func TestStableOrderBySystemMatchesStableSort(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(5)) //nolint:gosec // Deterministic test data.
	for _, ids := range [][]int64{{1, 2, 3}, {7, 3, 900_000, 3, -2}} {
		for round := range 50 {
			systems := make([]int64, rng.Intn(200))
			for i := range systems {
				systems[i] = ids[rng.Intn(len(ids))]
			}
			want := make([]int32, len(systems))
			for i := range want {
				want[i] = int32(i) //nolint:gosec // Short test data.
			}
			slices.SortStableFunc(want, func(a, b int32) int { return cmp.Compare(systems[a], systems[b]) })
			assert.Equal(t, want, stableOrderBySystem(systems), "round %d", round)
		}
	}
}

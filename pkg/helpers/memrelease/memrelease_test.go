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

package memrelease

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReleaseReturnsFreedHeap(t *testing.T) {
	// Not parallel: it measures the whole process's heap.
	garbage := make([][]byte, 0, 64)
	for range 64 {
		garbage = append(garbage, make([]byte, 1<<20))
	}
	runtime.KeepAlive(garbage)
	garbage = nil //nolint:ineffassign,wastedassign // drop the only reference
	_ = garbage

	Release("test")

	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	assert.Less(t, stats.HeapIdle-stats.HeapReleased, uint64(16<<20),
		"freed heap is handed back rather than kept idle")
}

func TestTrimCHeapReportsAvailability(t *testing.T) {
	t.Parallel()
	trimmed := trimCHeap()
	if runtime.GOOS != "linux" {
		assert.False(t, trimmed)
	}
}

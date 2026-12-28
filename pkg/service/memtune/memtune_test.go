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

package memtune

import (
	"context"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLimitForStaysAboveTheDefaultHeapGoal(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int64(limitFloor), limitFor(0))
	assert.Equal(t, int64(limitFloor), limitFor(10<<20))
	for _, live := range []int64{30 << 20, 100 << 20, 300 << 20} {
		limit := limitFor(uint64(live)) //nolint:gosec // small positive test constants
		assert.Greater(t, limit, 2*live, "the limit never binds below GOGC=100's goal at the peak")
	}
}

func TestRunSwitchesGOGCAndRestoresOnStop(t *testing.T) {
	// Not parallel: GC settings are process-wide.
	busyInterval, idleInterval = 10*time.Millisecond, 10*time.Millisecond
	var busy atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		run(ctx, busy.Load)
		close(done)
	}()
	// Stops the policy and lets it reset the runtime even if an assertion
	// below fails first.
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.Eventually(t, func() bool { return gcPercent() == idleGOGC }, 2*time.Second, time.Millisecond)
	assert.Less(t, debug.SetMemoryLimit(-1), int64(math.MaxInt64), "a soft limit is set")

	busy.Store(true)
	require.Eventually(t, func() bool { return gcPercent() == busyGOGC }, 2*time.Second, time.Millisecond)

	cancel()
	<-done
	assert.Equal(t, busyGOGC, gcPercent())
	assert.Equal(t, int64(math.MaxInt64), debug.SetMemoryLimit(-1), "the limit is removed on stop")
}

// gcPercent reads GOGC without setting it, so it cannot race the policy.
func gcPercent() int {
	sample := []metrics.Sample{{Name: "/gc/gogc:percent"}}
	metrics.Read(sample)
	return int(sample[0].Value.Uint64()) //nolint:gosec // GOGC percentages are small
}

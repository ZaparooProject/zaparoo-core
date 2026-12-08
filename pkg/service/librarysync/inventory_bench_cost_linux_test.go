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
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// benchCost reports, per benchmark op, the process CPU time and the bytes the
// process sent to storage: on a device whose SD card costs milliseconds a
// write, those matter more than wall time on a fast disk.
type benchCost struct {
	cpu     time.Duration
	written int64
}

func readBenchCost(tb testing.TB) benchCost {
	tb.Helper()
	var usage syscall.Rusage
	require.NoError(tb, syscall.Getrusage(syscall.RUSAGE_SELF, &usage))
	cost := benchCost{
		cpu: time.Duration(usage.Utime.Nano() + usage.Stime.Nano()),
	}
	raw, err := os.ReadFile("/proc/self/io")
	require.NoError(tb, err)
	for line := range strings.Lines(string(raw)) {
		if value, ok := strings.CutPrefix(line, "write_bytes: "); ok {
			cost.written, err = strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			require.NoError(tb, err)
		}
	}
	return cost
}

func (c *benchCost) add(tb testing.TB, start benchCost) {
	tb.Helper()
	end := readBenchCost(tb)
	c.cpu += end.cpu - start.cpu
	c.written += end.written - start.written
}

func (c *benchCost) report(b *testing.B) {
	b.ReportMetric(float64(c.cpu.Nanoseconds())/float64(b.N), "cpu-ns/op")
	b.ReportMetric(float64(c.written)/float64(b.N), "disk-B/op")
}

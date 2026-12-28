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

// Package memtune is Core's memory policy on MiSTer, where the ARM side is
// shared with other programs. See Start for the policy and why it cannot
// thrash.
package memtune

import (
	"context"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const (
	// idleGOGC is the GC target while no media job runs. The idle heap
	// allocates slowly, so collecting at 1.5x live costs almost nothing
	// and keeps a third less dead heap resident than the default 2x.
	idleGOGC = 50
	// busyGOGC is Go's default, used while indexing, optimizing or
	// scraping, where allocation is fast and GC CPU matters.
	busyGOGC = 100
	// limitFloor is the smallest soft memory limit set.
	limitFloor = 64 << 20
	// limitHeadroom covers memory outside the heap that the limit counts:
	// stacks, runtime metadata and fragmentation.
	limitHeadroom = 16 << 20
	// busyLogEvery is how many busy samples go between logged deltas.
	busyLogEvery = 10
)

// busyInterval and idleInterval pace sampling; tests shorten them.
var (
	busyInterval = time.Second
	idleInterval = 10 * time.Second
)

var sampleNames = []string{
	"/gc/heap/live:bytes",
	"/cpu/classes/gc/total:cpu-seconds",
	"/cpu/classes/total:cpu-seconds",
	"/gc/cycles/total:gc-cycles",
	"/memory/classes/total:bytes",
	"/sched/gomaxprocs:threads",
}

type sample struct {
	live, total, cycles, gomaxprocs uint64
	gcCPU, allCPU                   float64
}

func read(samples []metrics.Sample) sample {
	metrics.Read(samples)
	var s sample
	for _, m := range samples {
		switch m.Name {
		case "/gc/heap/live:bytes":
			s.live = valueUint(m)
		case "/memory/classes/total:bytes":
			s.total = valueUint(m)
		case "/gc/cycles/total:gc-cycles":
			s.cycles = valueUint(m)
		case "/sched/gomaxprocs:threads":
			s.gomaxprocs = valueUint(m)
		case "/cpu/classes/gc/total:cpu-seconds":
			s.gcCPU = valueFloat(m)
		case "/cpu/classes/total:cpu-seconds":
			s.allCPU = valueFloat(m)
		}
	}
	return s
}

func valueUint(m metrics.Sample) uint64 {
	if m.Value.Kind() == metrics.KindUint64 {
		return m.Value.Uint64()
	}
	return 0
}

func valueFloat(m metrics.Sample) float64 {
	if m.Value.Kind() == metrics.KindFloat64 {
		return m.Value.Float64()
	}
	return 0
}

// limitFor is the soft memory limit for a peak live heap: twice the peak,
// which is the heap goal GOGC=100 sets at that peak, plus headroom for
// memory outside the heap, and never under limitFloor. Because the limit is
// always above what the default GC would let the heap reach, it never makes
// the GC run more often than GOGC=100 would; the death spiral of a fixed
// limit, where live heap nears the limit and the GC runs back to back,
// needs live heap near the limit, and the limit is raised with the peak.
func limitFor(peakLive uint64) int64 {
	limit := 2*peakLive + limitHeadroom
	if limit < limitFloor {
		limit = limitFloor
	}
	if limit > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(limit)
}

// Start applies the policy until ctx ends: GOGC 50 while idle and 100 while
// busy reports a media job, and a soft memory limit that follows the peak
// live heap seen (limitFor). While busy it samples every second, so the
// limit rises with a growing heap within a second, and logs the GC CPU and
// live heap deltas for each busy period at info level, for stress tests.
// It restores GOGC 100 and no limit when ctx ends.
func Start(ctx context.Context, busy func() bool) {
	go run(ctx, busy)
}

func run(ctx context.Context, busy func() bool) {
	samples := make([]metrics.Sample, len(sampleNames))
	for i, name := range sampleNames {
		samples[i].Name = name
	}
	defer func() {
		debug.SetGCPercent(busyGOGC)
		debug.SetMemoryLimit(math.MaxInt64)
	}()

	var peak uint64
	var limit int64
	gogc := -1
	wasBusy := false
	var start, last sample
	busyTicks := 0
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		now := read(samples)
		isBusy := busy()

		if now.live > peak {
			peak = now.live
		}
		if next := limitFor(peak); next != limit {
			limit = next
			debug.SetMemoryLimit(limit)
		}
		want := idleGOGC
		if isBusy {
			want = busyGOGC
		}
		if want != gogc {
			gogc = want
			debug.SetGCPercent(gogc)
		}

		switch {
		case isBusy && !wasBusy:
			start, last = now, now
			busyTicks = 0
			log.Debug().Uint64("live", now.live).Int64("limit", limit).Uint64("gomaxprocs", now.gomaxprocs).
				Msg("memtune: media job started")
		case isBusy:
			busyTicks++
			if busyTicks%busyLogEvery == 0 {
				logDelta(log.Debug(), "memtune: media job sample", last, now, limit)
				last = now
			}
		case wasBusy:
			logDelta(log.Info(), "memtune: media job finished", start, now, limit)
		}
		wasBusy = isBusy

		interval := idleInterval
		if isBusy {
			interval = busyInterval
		}
		timer.Reset(interval)
	}
}

func logDelta(event *zerolog.Event, msg string, from, to sample, limit int64) {
	gcCPU := to.gcCPU - from.gcCPU
	allCPU := to.allCPU - from.allCPU
	share := 0.0
	if allCPU > 0 {
		share = gcCPU / allCPU
	}
	event.
		Float64("gc_cpu_s", gcCPU).
		Float64("all_cpu_s", allCPU).
		Float64("gc_share", share).
		Uint64("gc_cycles", to.cycles-from.cycles).
		Uint64("live", to.live).
		Uint64("total_mapped", to.total).
		Int64("limit", limit).
		Uint64("gomaxprocs", to.gomaxprocs).
		Msg(msg)
}

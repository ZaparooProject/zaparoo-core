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

package main

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// series collects one label's round trips: a scenario step such as
// "browse/folder-open" with the method it called.
type series struct {
	errors    map[string]int
	label     string
	method    string
	samples   []time.Duration
	bytes     int64
	cancelled int
}

type recorder struct {
	series map[string]*series
	order  []string
	mu     syncutil.Mutex
}

func newRecorder() *recorder {
	return &recorder{series: make(map[string]*series)}
}

func (r *recorder) seriesLocked(label, method string) *series {
	key := label + "\x00" + method
	s, ok := r.series[key]
	if !ok {
		s = &series{label: label, method: method, errors: make(map[string]int)}
		r.series[key] = s
		r.order = append(r.order, key)
	}
	return s
}

// cancel counts a call the step ended before it was answered, such as one
// in flight when a stress level's time ran out. It is neither a latency
// sample nor an error.
func (r *recorder) cancel(label, method string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seriesLocked(label, method).cancelled++
}

func (r *recorder) record(label, method string, d time.Duration, size int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.seriesLocked(label, method)
	if err != nil {
		s.errors[errorKind(err)]++
		return
	}
	s.samples = append(s.samples, d)
	s.bytes += int64(size)
}

// Summary is one label's result, written to the JSON report.
type Summary struct {
	Errors    map[string]int `json:"errors,omitempty"`
	Label     string         `json:"label"`
	Method    string         `json:"method"`
	Count     int            `json:"count"`
	Cancelled int            `json:"cancelled,omitempty"`
	ErrCount  int            `json:"errCount"`
	P50Ms     float64        `json:"p50Ms"`
	P95Ms     float64        `json:"p95Ms"`
	P99Ms     float64        `json:"p99Ms"`
	MaxMs     float64        `json:"maxMs"`
	MeanMs    float64        `json:"meanMs"`
	AvgBytes  int64          `json:"avgBytes"`
}

func (r *recorder) summaries() []Summary {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Summary, 0, len(r.order))
	for _, key := range r.order {
		s := r.series[key]
		sum := Summary{Label: s.label, Method: s.method, Count: len(s.samples), Cancelled: s.cancelled}
		for _, n := range s.errors {
			sum.ErrCount += n
		}
		if sum.ErrCount > 0 {
			sum.Errors = s.errors
		}
		if len(s.samples) > 0 {
			sorted := slices.Clone(s.samples)
			slices.Sort(sorted)
			var total time.Duration
			for _, d := range sorted {
				total += d
			}
			sum.P50Ms = ms(percentile(sorted, 50))
			sum.P95Ms = ms(percentile(sorted, 95))
			sum.P99Ms = ms(percentile(sorted, 99))
			sum.MaxMs = ms(sorted[len(sorted)-1])
			sum.MeanMs = ms(total / time.Duration(len(sorted)))
			sum.AvgBytes = s.bytes / int64(len(sorted))
		}
		out = append(out, sum)
	}
	return out
}

// percentile returns the nearest-rank percentile of an ascending slice.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	rank = max(rank, 1)
	return sorted[min(rank, len(sorted))-1]
}

func ms(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Millisecond)*10) / 10
}

func writeTable(w io.Writer, sums []Summary) {
	_, _ = fmt.Fprintf(w, "%-34s %-22s %6s %4s %9s %9s %9s %9s %9s\n",
		"label", "method", "n", "err", "p50ms", "p95ms", "p99ms", "maxms", "avgKB")
	for _, s := range sums {
		_, _ = fmt.Fprintf(w, "%-34s %-22s %6d %4d %9.1f %9.1f %9.1f %9.1f %9.1f\n",
			truncate(s.Label, 34), truncate(s.Method, 22), s.Count, s.ErrCount,
			s.P50Ms, s.P95Ms, s.P99Ms, s.MaxMs, float64(s.AvgBytes)/1024)
	}
	for _, s := range sums {
		if s.Cancelled > 0 {
			_, _ = fmt.Fprintf(w, "  cancelled %s %s x%d: unanswered when the step ended\n",
				s.Label, s.Method, s.Cancelled)
		}
	}
	for _, s := range sums {
		if len(s.Errors) == 0 {
			continue
		}
		msgs := make([]string, 0, len(s.Errors))
		for m := range s.Errors {
			msgs = append(msgs, m)
		}
		sort.Strings(msgs)
		for _, m := range msgs {
			_, _ = fmt.Fprintf(w, "  error %s %s x%d: %s\n", s.Label, s.Method, s.Errors[m], m)
		}
	}
}

var quoted = regexp.MustCompile(`"[^"]*"`)

// errorKind folds errors that differ only in the item they name, so a
// report counts kinds of failure rather than listing every path.
func errorKind(err error) string {
	return truncate(quoted.ReplaceAllString(err.Error(), `"…"`), 120)
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n]
}

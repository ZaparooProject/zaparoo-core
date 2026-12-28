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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func readReport(path string) (Report, error) {
	var r Report
	data, err := os.ReadFile(path) //nolint:gosec // a report path the user named
	if err != nil {
		return r, fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("decode %s: %w", path, err)
	}
	return r, nil
}

// compareReports prints each label the head report shares with the base,
// with the change in median and p95.
func compareReports(w io.Writer, pair string) error {
	basePath, headPath, ok := strings.Cut(pair, ",")
	if !ok {
		return errors.New("-compare wants base.json,head.json")
	}
	base, err := readReport(basePath)
	if err != nil {
		return err
	}
	head, err := readReport(headPath)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "base %s (%s)\nhead %s (%s)\n", base.Version, basePath, head.Version, headPath)
	byKey := make(map[string]Summary, len(base.Results))
	for _, s := range base.Results {
		byKey[s.Label+"\x00"+s.Method] = s
	}
	_, _ = fmt.Fprintf(w, "%-30s %-20s %9s %9s %7s %9s %9s %7s %9s\n",
		"label", "method", "p50 base", "p50 head", "change", "p95 base", "p95 head", "change", "errors")
	for i := range head.Results {
		h := &head.Results[i]
		bs, found := byKey[h.Label+"\x00"+h.Method]
		b := &bs
		if !found || h.Label == "discover" {
			continue
		}
		_, _ = fmt.Fprintf(w, "%-30s %-20s %9.1f %9.1f %7s %9.1f %9.1f %7s %4d/%-4d\n",
			truncate(h.Label, 30), truncate(h.Method, 20),
			b.P50Ms, h.P50Ms, change(b, h, b.P50Ms, h.P50Ms), b.P95Ms, h.P95Ms, change(b, h, b.P95Ms, h.P95Ms),
			b.ErrCount, h.ErrCount)
	}
	return nil
}

// change is the head's latency against the base's. With no answered call on
// either side there is no latency to compare, whatever the errors were.
func change(b, h *Summary, base, head float64) string {
	if b.Count == 0 || h.Count == 0 {
		return "N/A"
	}
	if base == 0 {
		return "-"
	}
	return fmt.Sprintf("%+.0f%%", (head-base)/base*100)
}

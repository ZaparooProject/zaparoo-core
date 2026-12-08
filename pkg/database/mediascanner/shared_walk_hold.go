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

package mediascanner

import "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"

// sharedWalkHoldBudget caps the packed results a run holds for systems still
// waiting to reach a folder another system already walked for them. Shared
// folders on a real library hold a few thousand files each, a few hundred
// KiB packed, so the cap only bites on an unusually large shared folder, and
// then that system walks it again rather than the index holding it.
const sharedWalkHoldBudget = 2 << 20

// heldScanResults is a system's walk results packed while they wait: every
// path in one buffer, and the rare entry carrying more than a path kept
// whole. Held as ScanResult values each entry cost its struct and a path
// allocation of its own, several times the path's length.
type heldScanResults struct {
	extras map[int]platforms.ScanResult
	paths  []byte
	ends   []uint32
}

func packScanResults(results []platforms.ScanResult) heldScanResults {
	size := 0
	for i := range results {
		size += len(results[i].Path)
	}
	held := heldScanResults{
		paths: make([]byte, 0, size),
		ends:  make([]uint32, 0, len(results)),
	}
	for i := range results {
		r := &results[i]
		if r.Source != nil || r.Name != "" || r.UnicodeFileName != "" || r.LinkTarget != "" || r.NoExt {
			if held.extras == nil {
				held.extras = make(map[int]platforms.ScanResult)
			}
			held.extras[i] = *r
		}
		held.paths = append(held.paths, r.Path...)
		held.ends = append(held.ends, uint32(len(held.paths))) //nolint:gosec // Held results stay far below 4 GiB.
	}
	return held
}

// size is roughly what the packed results occupy.
func (h *heldScanResults) size() int {
	const extraEntryBytes = 160
	return cap(h.paths) + 4*cap(h.ends) + extraEntryBytes*len(h.extras)
}

func (h *heldScanResults) unpack() []platforms.ScanResult {
	all := string(h.paths)
	results := make([]platforms.ScanResult, len(h.ends))
	start := uint32(0)
	for i, end := range h.ends {
		if extra, ok := h.extras[i]; ok {
			results[i] = extra
		} else {
			results[i] = platforms.ScanResult{Path: all[start:end]}
		}
		start = end
	}
	return results
}

// sharedWalkHolds is the run's set of results waiting for systems that have
// not reached a shared folder yet, with the bytes they occupy.
type sharedWalkHolds struct {
	held  map[string]map[string]heldScanResults
	bytes int
}

func newSharedWalkHolds() *sharedWalkHolds {
	return &sharedWalkHolds{held: make(map[string]map[string]heldScanResults)}
}

// take hands over and forgets systemID's waiting results for path.
func (h *sharedWalkHolds) take(path, systemID string) ([]platforms.ScanResult, bool) {
	waiting, ok := h.held[path][systemID]
	if !ok {
		return nil, false
	}
	delete(h.held[path], systemID)
	if len(h.held[path]) == 0 {
		delete(h.held, path)
	}
	h.bytes -= waiting.size()
	return waiting.unpack(), true
}

// sharers returns the systems a walk of path by systemID should also collect
// for: those listing path that are still to run (pending reports it), have
// no results already waiting for path, and only while the budget has room.
// A source root is never shared: each system lists it through the platform
// separately anyway, and one system's listing failure must not discard
// another's results.
func (h *sharedWalkHolds) sharers(path, systemID string, listing []string, pending func(string) bool) []string {
	if h.bytes >= sharedWalkHoldBudget || platforms.IsSourcePath(path) {
		return nil
	}
	var out []string
	for _, other := range listing {
		if other == systemID || !pending(other) {
			continue
		}
		if _, waiting := h.held[path][other]; waiting {
			continue
		}
		out = append(out, other)
	}
	return out
}

// hold keeps results for systemID until it reaches path, unless they would
// take the held total past the budget; then it reports false and the system
// walks the folder itself.
func (h *sharedWalkHolds) hold(path, systemID string, results []platforms.ScanResult) bool {
	if _, waiting := h.held[path][systemID]; waiting {
		return false
	}
	packed := packScanResults(results)
	if h.bytes+packed.size() > sharedWalkHoldBudget {
		return false
	}
	if h.held[path] == nil {
		h.held[path] = make(map[string]heldScanResults)
	}
	h.held[path][systemID] = packed
	h.bytes += packed.size()
	return true
}

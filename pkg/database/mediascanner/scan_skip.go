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

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scummvmnames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// scanRulesVersion identifies the code that turns a walked entry into stored
// rows: filename, title, slug and tag parsing, and the reconcile that writes
// them. Bump it with any change to what a file is stored as, so the next
// index reconciles systems whose files did not change.
// TestScanRules_VersionCoversParsedOutput fails when the parsed form of its
// sample files changes without a bump.
//
// It is a variable so a test can stand in for a later release.
var scanRulesVersion = 4

// scanWalkMarker describes everything a system's reconcile is derived from:
// each walked entry as the scanners reported it, and the settings, code and
// name catalogs that turn an entry into rows. A system whose walk produces
// the marker its last reconcile stored has nothing for another reconcile to
// change.
//
// The catalogs carry their own versions and the code carries
// scanRulesVersion, so a Core upgrade that changes neither leaves unchanged
// systems alone.
//
// ok is false for a system the scanner must always reconcile: one with linked
// media, whose rows also follow their link targets' scraped data.
func scanWalkMarker(cfg *config.Instance, files []platforms.ScanResult) (marker string, ok bool) {
	// The marker hashes one record per entry, the entry's fields joined with
	// NUL, in sorted order. Building and sorting those records held a copy of
	// every path of the system at once, the largest live allocation of an
	// index on a big system. The records are instead sorted as indexes into
	// files, compared field by field the way the joined strings compare, and
	// written to the hash one at a time. The marker is byte for byte what the
	// joined form produced, so stored markers stay valid.
	var sources map[int]string
	for i := range files {
		file := &files[i]
		if file.LinkTarget != "" {
			return "", false
		}
		if file.Source != nil {
			if sources == nil {
				sources = make(map[int]string)
			}
			sources[i] = fmt.Sprintf("%+v", *file.Source)
		}
	}
	for i := range files {
		if walkMarkerFieldsHoldNUL(&files[i], sources[i]) {
			// Field-wise comparison only matches the joined order when no
			// field holds the separator itself.
			return joinedScanWalkMarker(cfg, files, sources), true
		}
	}

	order := make([]int32, len(files))
	for i := range order {
		order[i] = int32(i) //nolint:gosec // A system never holds 2^31 files.
	}
	slices.SortFunc(order, func(x, y int32) int {
		return compareWalkMarkerRecords(&files[x], &files[y], sources[int(x)], sources[int(y)])
	})

	digest := newWalkMarkerDigest(cfg, len(files))
	var buf []byte
	for _, idx := range order {
		file := &files[idx]
		buf = append(buf[:0], file.Path...)
		buf = append(buf, 0)
		buf = append(buf, file.Name...)
		buf = append(buf, 0)
		buf = append(buf, file.UnicodeFileName...)
		buf = append(buf, 0)
		buf = strconv.AppendBool(buf, file.NoExt)
		buf = append(buf, 0)
		buf = append(buf, sources[int(idx)]...)
		buf = append(buf, '\n')
		_, _ = digest.Write(buf)
	}
	return hex.EncodeToString(digest.Sum(nil)), true
}

func newWalkMarkerDigest(cfg *config.Instance, entries int) hash.Hash {
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "rules=%d\narcade=%s\nscummvm=%s\nfilenameTags=%t\nentries=%d\n",
		scanRulesVersion, arcadenames.Version(), scummvmnames.Version(),
		cfg != nil && cfg.FilenameTags(), entries)
	return digest
}

func walkMarkerFieldsHoldNUL(file *platforms.ScanResult, source string) bool {
	return strings.IndexByte(file.Path, 0) >= 0 || strings.IndexByte(file.Name, 0) >= 0 ||
		strings.IndexByte(file.UnicodeFileName, 0) >= 0 || strings.IndexByte(source, 0) >= 0
}

// joinedScanWalkMarker is the marker built from joined record strings, kept
// for the rare system whose fields hold a NUL.
func joinedScanWalkMarker(cfg *config.Instance, files []platforms.ScanResult, sources map[int]string) string {
	records := make([]string, 0, len(files))
	for i := range files {
		file := &files[i]
		records = append(records, strings.Join([]string{
			file.Path, file.Name, file.UnicodeFileName, strconv.FormatBool(file.NoExt), sources[i],
		}, "\x00"))
	}
	sort.Strings(records)
	digest := newWalkMarkerDigest(cfg, len(records))
	for _, record := range records {
		_, _ = digest.Write([]byte(record))
		_, _ = digest.Write([]byte{'\n'})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// compareWalkMarkerRecords orders two entries exactly as strings.Compare
// orders their marker fields joined with NUL, given that no field holds a
// NUL: a field that is a prefix of the other is followed by the separator in
// its joined record, which sorts before any other byte, just as the shorter
// string sorts first here. Paths are almost always distinct, so the later
// fields are rarely read.
func compareWalkMarkerRecords(a, b *platforms.ScanResult, sourceA, sourceB string) int {
	if c := strings.Compare(a.Path, b.Path); c != 0 {
		return c
	}
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	if c := strings.Compare(a.UnicodeFileName, b.UnicodeFileName); c != 0 {
		return c
	}
	if c := strings.Compare(strconv.FormatBool(a.NoExt), strconv.FormatBool(b.NoExt)); c != 0 {
		return c
	}
	return strings.Compare(sourceA, sourceB)
}

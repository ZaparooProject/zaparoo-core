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
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scummvmnames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// joinedWalkMarker is scanWalkMarker as it was first written: every record
// built as a joined string and the strings sorted. Markers already stored on
// devices were made this way, so the streaming form must match it exactly or
// every system would reconcile again after an upgrade.
func joinedWalkMarker(cfg *config.Instance, files []platforms.ScanResult) (string, bool) {
	records := make([]string, 0, len(files))
	for i := range files {
		file := &files[i]
		if file.LinkTarget != "" {
			return "", false
		}
		source := ""
		if file.Source != nil {
			source = fmt.Sprintf("%+v", *file.Source)
		}
		records = append(records, strings.Join([]string{
			file.Path, file.Name, file.UnicodeFileName, strconv.FormatBool(file.NoExt), source,
		}, "\x00"))
	}
	sort.Strings(records)
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "rules=%d\narcade=%s\nscummvm=%s\nfilenameTags=%t\nentries=%d\n",
		scanRulesVersion, arcadenames.Version(), scummvmnames.Version(),
		cfg != nil && cfg.FilenameTags(), len(records))
	for _, record := range records {
		_, _ = digest.Write([]byte(record))
		_, _ = digest.Write([]byte{'\n'})
	}
	return hex.EncodeToString(digest.Sum(nil)), true
}

func TestScanWalkMarker_MatchesJoinedRecordMarker(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewSource(7)) //nolint:gosec // Deterministic test data.
	pick := func(options ...string) string { return options[rng.Intn(len(options))] }
	for round := range 200 {
		n := rng.Intn(40)
		files := make([]platforms.ScanResult, n)
		for i := range files {
			// Short alphabets make shared prefixes, equal fields and fields
			// that are prefixes of each other common.
			files[i] = platforms.ScanResult{
				Path:            "/g/" + pick("a", "ab", "a b", "b", "a/b", "A", "a-") + pick("", ".nes", ".n"),
				Name:            pick("", "", "x", "xy", "x\x00y"),
				UnicodeFileName: pick("", "", "u"),
				NoExt:           rng.Intn(4) == 0,
			}
			if rng.Intn(8) == 0 {
				files[i].Source = &platforms.MediaSource{Path: pick("/s/a", "/s/ab"), Root: "/s"}
			}
		}
		want, wantOK := joinedWalkMarker(nil, files)
		got, gotOK := scanWalkMarker(nil, files)
		require.Equal(t, wantOK, gotOK, "round %d", round)
		assert.Equal(t, want, got, "round %d: %+v", round, files)
	}
}

// BenchmarkScanWalkMarker_50k compares the marker's cost on a 50,000-file
// system in the form that builds every record (joined) with the form that
// sorts indexes (streaming).
func BenchmarkScanWalkMarker_50k(b *testing.B) {
	names := buildSyntheticFilenames(50_000)
	files := make([]platforms.ScanResult, len(names))
	for i, name := range names {
		files[i] = platforms.ScanResult{Path: fmt.Sprintf("/media/fat/games/NES/%d/%s", i%97, name)}
	}
	b.Run("joined", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			joinedWalkMarker(nil, files)
		}
	})
	b.Run("streaming", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			scanWalkMarker(nil, files)
		}
	})
}

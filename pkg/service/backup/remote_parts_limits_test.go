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

package backup

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// indexedChunkedFile returns a file the index already holds as count parts
// of 1 KiB, so attachRemoteParts reuses the parts without reading it.
func indexedChunkedFile(
	index *remoteDeltaState, category, restorePath string, count int,
) FileRef {
	parts := make([]remoteManifestPart, count)
	for i := range parts {
		parts[i] = remoteManifestPart{
			SHA256: fmt.Sprintf("%032x%032x", len(index.Files[category])+1, i+1),
			Size:   1024,
		}
	}
	file := FileRef{
		Category:    category,
		RestorePath: restorePath,
		SHA256:      fmt.Sprintf("%064x", len(index.Files[category])+1),
		Size:        int64(count) * 1024,
	}
	index.Files[category] = append(index.Files[category], remoteManifestEntry{
		Path: restorePath, SHA256: file.SHA256, Size: file.Size, Parts: parts,
	})
	return file
}

func newPartsLimitIndex() *remoteDeltaState {
	return &remoteDeltaState{Files: make(map[string][]remoteManifestEntry)}
}

// partCounts maps each file's restore path to its part count, 0 for whole.
func partCounts(files []FileRef) map[string]int {
	counts := make(map[string]int, len(files))
	for i := range files {
		counts[files[i].RestorePath] = len(files[i].Parts)
	}
	return counts
}

func attachPartsForTest(t *testing.T, files []FileRef, index *remoteDeltaState) []FileRef {
	t.Helper()
	out, err := (&Manager{}).attachRemoteParts(context.Background(), nil, files, index, true)
	require.NoError(t, err)
	return out
}

func TestRemotePartsFit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		count  int
		budget int
		want   bool
	}{
		{name: "one part", count: 1, budget: remoteMaxFileParts, want: false},
		{name: "two parts", count: 2, budget: remoteMaxFileParts, want: true},
		{name: "file limit", count: remoteMaxFileParts, budget: remoteMaxFileParts, want: true},
		{name: "over file limit", count: remoteMaxFileParts + 1, budget: remoteMaxCommitParts, want: false},
		{name: "fills budget", count: 10, budget: 10, want: true},
		{name: "over budget", count: 11, budget: 10, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, remotePartsFit(tt.count, tt.budget))
		})
	}
}

func TestAttachRemotePartsCapsPartsPerCategory(t *testing.T) {
	t.Parallel()
	index := newPartsLimitIndex()
	files := []FileRef{
		indexedChunkedFile(index, CategorySaves, "saves/c.sav", 6000),
		indexedChunkedFile(index, CategorySaves, "saves/a.sav", 6000),
		indexedChunkedFile(index, CategorySaves, "saves/d.sav", 4000),
		indexedChunkedFile(index, CategorySaves, "saves/b.sav", 6000),
		indexedChunkedFile(index, CategorySettings, "settings/e.cfg", 6000),
	}

	out := attachPartsForTest(t, files, index)

	// a and b fill 12000 of the saves budget, c would take it to 18000 and
	// stays whole, and d still fits after it. settings has its own budget.
	assert.Equal(t, map[string]int{
		"saves/a.sav": 6000, "saves/b.sav": 6000, "saves/c.sav": 0, "saves/d.sav": 4000,
		"settings/e.cfg": 6000,
	}, partCounts(out))
}

func TestAttachRemotePartsCapIgnoresInputOrder(t *testing.T) {
	t.Parallel()
	index := newPartsLimitIndex()
	files := []FileRef{
		indexedChunkedFile(index, CategorySaves, "saves/a.sav", 9000),
		indexedChunkedFile(index, CategorySaves, "saves/b.sav", 9000),
		indexedChunkedFile(index, CategorySaves, "saves/c.sav", 5000),
	}
	reversed := slices.Clone(files)
	slices.Reverse(reversed)

	forward := partCounts(attachPartsForTest(t, files, index))
	backward := partCounts(attachPartsForTest(t, reversed, index))

	assert.Equal(t, map[string]int{"saves/a.sav": 9000, "saves/b.sav": 0, "saves/c.sav": 5000}, forward)
	assert.Equal(t, forward, backward)
}

func TestAttachRemotePartsCapsPartsPerCommit(t *testing.T) {
	t.Parallel()
	index := newPartsLimitIndex()
	files := []FileRef{
		indexedChunkedFile(index, CategoryInputs, "inputs/a.cfg", 16000),
		indexedChunkedFile(index, CategorySaves, "saves/a.sav", 16000),
		indexedChunkedFile(index, CategorySettings, "settings/a.cfg", 1000),
		indexedChunkedFile(index, CategorySettings, "settings/b.cfg", 700),
	}

	out := attachPartsForTest(t, files, index)

	// 32000 parts are taken before settings, so only 768 are left for it.
	assert.Equal(t, map[string]int{
		"inputs/a.cfg": 16000, "saves/a.sav": 16000, "settings/a.cfg": 0, "settings/b.cfg": 700,
	}, partCounts(out))
}

func TestAttachRemotePartsCountsUnchangedFilesAgainstCap(t *testing.T) {
	t.Parallel()
	index := newPartsLimitIndex()
	unchanged := indexedChunkedFile(index, CategorySaves, "saves/b.sav", remoteMaxFileParts-10)
	before := chunkedFixtureFile(t, CategorySaves, "saves/a.sav", cdcTestData(31, 2<<20))
	after := chunkedFixtureFile(t, CategorySaves, "saves/c.sav", cdcTestData(32, 2<<20))
	require.Greater(t, len(before.Parts), 10)
	before.Parts, after.Parts = nil, nil
	// Both changed since the index recorded them, so they are chunked again.
	for _, file := range []*FileRef{&before, &after} {
		index.Files[CategorySaves] = append(index.Files[CategorySaves], remoteManifestEntry{
			Path: file.RestorePath, SHA256: fmt.Sprintf("%064x", 999), Size: file.Size,
		})
	}

	out := attachPartsForTest(t, []FileRef{after, unchanged, before}, index)

	// The changed file ahead of the unchanged one by path claims its parts
	// first and pushes the unchanged one whole, which leaves room for the
	// changed file after it.
	counts := partCounts(out)
	assert.Positive(t, counts["saves/a.sav"])
	assert.Zero(t, counts["saves/b.sav"])
	assert.Positive(t, counts["saves/c.sav"])
	assert.LessOrEqual(t, counts["saves/a.sav"]+counts["saves/c.sav"], remoteMaxFileParts)
}

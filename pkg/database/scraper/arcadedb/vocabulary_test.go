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

package arcadedb

import (
	"bufio"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenreTableCoversCatver checks every category catver.ini uses is
// mapped, deliberately dropped or in a device family, so a category the
// table missed is caught here instead of being dropped at scrape time.
func TestGenreTableCoversCatver(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "catver-categories.txt"))
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		n++
		key, _ := categoryKey(line)
		_, known := genreTags(key)
		assert.True(t, known, "catver category %q (key %q) is not mapped or dropped", line, key)
	}
	require.NoError(t, sc.Err())
	assert.Greater(t, n, 600)
}

func TestGenreTableValuesAreCanonical(t *testing.T) {
	t.Parallel()
	for key, values := range genreTable() {
		assert.NotEmpty(t, values, key)
		for _, v := range values {
			assert.True(t, tags.IsCanonicalValue(tags.TagTypeGenre, v), "%s: %s", key, v)
		}
		_, dropped := notGenres()[key]
		assert.False(t, dropped, "%s is both mapped and dropped", key)
	}
	for key, reason := range notGenres() {
		assert.NotEmpty(t, reason, key)
	}
	assert.True(t, tags.IsCanonicalValue(tags.TagTypeTheme, themeErotic))
}

func TestCategoryKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in     string
		key    string
		mature bool
	}{
		{in: "Shooter / Flying Vertical", key: "shooter / flying vertical"},
		{in: "Tabletop / Mahjong * Mature *", key: "tabletop / mahjong", mature: true},
		{in: "TTL * Ball & Paddle / Pong", key: "ball & paddle / pong"},
		{in: "  Maze  /  Collect ", key: "maze / collect"},
		{in: "", key: ""},
	}
	for _, tt := range tests {
		key, mature := categoryKey(tt.in)
		assert.Equal(t, tt.key, key, tt.in)
		assert.Equal(t, tt.mature, mature, tt.in)
	}
}

func TestGenreTagsAddsParent(t *testing.T) {
	t.Parallel()
	got, known := genreTags("shooter / flying vertical")
	assert.True(t, known)
	assert.Equal(t, []tags.TagValue{tags.TagGameGenreShmupVertical, tags.TagGameGenreShmup}, got)

	got, known = genreTags("medal game / pinball")
	assert.True(t, known)
	assert.Equal(t, []tags.TagValue{tags.TagGameGenreParlor, tags.TagGameGenreParlorPinball}, got)

	got, known = genreTags("fighter / misc.")
	assert.True(t, known)
	assert.Empty(t, got)

	got, known = genreTags("computer / laptop")
	assert.True(t, known)
	assert.Empty(t, got)

	_, known = genreTags("maze / something new")
	assert.False(t, known)
}

func TestGenreTagsBoardGames(t *testing.T) {
	t.Parallel()
	for category, want := range map[string]tags.TagValue{
		"board game / checker machine":         tags.TagGameGenreBoardCheckers,
		"board game / chinese's chess machine": tags.TagGameGenreBoardXiangqi,
		"tabletop / chinese's chess machine":   tags.TagGameGenreBoardXiangqi,
		"tabletop / renju":                     tags.TagGameGenreBoardRenju,
		"gambling / bingo":                     tags.TagGameGenreBoardBingo,
		"medal game / bingo":                   tags.TagGameGenreBoardBingo,
	} {
		got, known := genreTags(category)
		assert.True(t, known, category)
		assert.Contains(t, got, want, category)
		assert.Contains(t, got, tags.TagGameGenreBoard, category)
	}
}

func TestCategoryThemesAreInTheVocabulary(t *testing.T) {
	t.Parallel()
	for category, name := range categoryThemes {
		_, found := tags.LookupTheme(name)
		assert.True(t, found, category)
		_, known := genreTags(category)
		assert.True(t, known, "%s is a known category", category)
	}
}

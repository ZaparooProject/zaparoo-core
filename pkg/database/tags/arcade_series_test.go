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

package tags

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skippedArcadeSeries are series.ini groupings that name no game series,
// with why.
var skippedArcadeSeries = map[string]string{
	"Animal Bonus":           "gambling machines",
	"Aristocrat MK Hardware": "a hardware family",
	"Cal Omega":              "gambling machines",
	"Casino Fever":           "gambling machines",
	"Casino Strip":           "gambling machines",
	"Champion Poker":         "gambling machines",
	"Crystal Maze":           "gambling machines",
	"Fantasia":               "gambling machines",
	"Fun Cube":               "gambling machines",
	"Galaxy Games":           "a hardware family",
	"Hunting":                "a generic grouping",
	"Joker Poker":            "gambling machines",
	"Long Hu Bang":           "gambling machines",
	"Lucky 8 Lines":          "gambling machines",
	"Magic Card":             "gambling machines",
	"Medal Mahjong":          "a generic grouping",
	"MegaTouch":              "a bar-top hardware line",
	"Multi Game":             "multi-game boards",
	"Neo Print":              "photo sticker booths",
	"Othello":                "a game, filed as genre board:othello",
	"Paradise":               "unclear what the grouping holds",
	"Pirate":                 "gambling machines",
	"Pit Boss":               "a bar-top hardware line",
	"Player's Edge":          "gambling machines",
	"Print Club":             "photo sticker booths",
	"Special Forces":         "unclear what the grouping holds",
	"Touchmaster":            "a bar-top hardware line",
	"Triv Quiz":              "a generic grouping",
	"Trivia":                 "a generic grouping",
	"Trivia ? Whiz":          "a generic grouping",
	"Victor":                 "gambling machines",
}

// Every MAME series with three or more parent sets is a franchise or is
// skipped on purpose. Slot and pinball groupings are not game series.
func TestArcadeSeriesAreMappedOrSkipped(t *testing.T) {
	t.Parallel()
	f, err := os.Open("testdata/arcade_series.tsv")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	checked := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		name, count, ok := strings.Cut(line, "\t")
		require.True(t, ok, line)
		parents, err := strconv.Atoi(count)
		require.NoError(t, err, line)
		if parents < 3 || strings.HasSuffix(name, "* Slot") || strings.HasSuffix(name, "* Pinball") {
			continue
		}
		checked++
		_, mapped := LookupFranchise(name)
		_, skipped := skippedArcadeSeries[name]
		assert.NotEqual(t, mapped, skipped, "%q must be a franchise or skipped, not both or neither", name)
	}
	require.NoError(t, sc.Err())
	assert.Greater(t, checked, 150, "snapshot looks truncated")
}

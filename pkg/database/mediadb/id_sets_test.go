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

package mediadb

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

func TestIDPairsRoundTrip(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.OneOf(rapid.Int64Range(0, 20), rapid.Int64Range(999_999_990, 1_000_000_010), rapid.Int64())
		count := rapid.IntRange(0, 5).Draw(t, "pairs")
		want := make([]idPair, 0, count)
		list := make([]string, 0, count)
		for range count {
			pair := idPair{left: id.Draw(t, "left"), right: id.Draw(t, "right")}
			want = append(want, pair)
			list = append(list, strconv.FormatInt(pair.left, 10)+":"+strconv.FormatInt(pair.right, 10))
		}
		got, err := parseIDPairs(strings.Join(list, ","))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("read %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("read %v, want %v", got, want)
			}
		}
	})
}

func TestParseIDPairs_RejectsOtherText(t *testing.T) {
	t.Parallel()
	for _, list := range []string{"x", "1", "1:", "1:x", ",", "99999999999999999999:1"} {
		_, err := parseIDPairs(list)
		assert.Error(t, err, "%q", list)
	}
}

func TestIDSet(t *testing.T) {
	t.Parallel()
	set := newIDSet(100, 300)
	for _, id := range []int64{100, 163, 164, 300, 99, 1000, math.MinInt64} {
		set.add(id)
	}
	for _, id := range []int64{100, 163, 164, 300} {
		assert.True(t, set.has(id), "%d", id)
	}
	for _, id := range []int64{99, 101, 165, 1000, math.MinInt64, math.MaxInt64} {
		assert.False(t, set.has(id), "%d", id)
	}
	assert.False(t, (&idSet{}).has(0))
}

// Separators, other scripts and an empty text all come back as they were.
func TestQueryIDTexts(t *testing.T) {
	t.Parallel()
	mediaDB, cleanup := setupTempMediaDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	conn := mediaDB.sql.Load()
	_, err := conn.ExecContext(ctx, "CREATE TABLE Texts (DBID INTEGER PRIMARY KEY, Value TEXT NOT NULL)")
	require.NoError(t, err)
	//nolint:gosmopolitan // Texts come in every script.
	want := map[int64]string{1: "12:34,5", 2: "", 3: "鉄拳 3", 4: "É:", 9: "left out"}
	for id, text := range want {
		_, err = conn.ExecContext(ctx, "INSERT INTO Texts VALUES (?, ?)", id, text)
		require.NoError(t, err)
	}
	delete(want, 9)

	texts, err := queryIDTexts(ctx, conn, "Texts", "Value", "DBID < ?", 9)
	require.NoError(t, err)
	got := make(map[int64]string)
	for texts.next() {
		got[texts.id] = texts.text
	}
	require.NoError(t, texts.err)
	assert.Equal(t, want, got)

	none, err := queryIDTexts(ctx, conn, "Texts", "Value", "DBID > ?", 9)
	require.NoError(t, err)
	assert.False(t, none.next())
	assert.NoError(t, none.err)
}

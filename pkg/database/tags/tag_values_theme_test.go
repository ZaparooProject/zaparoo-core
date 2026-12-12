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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var reHandWrittenValue = regexp.MustCompile(`^[a-z0-9]+(:[a-z0-9]+)?$`)

func TestThemeValuesAreTwoLevelsAndRunTogether(t *testing.T) {
	t.Parallel()
	seen := map[TagValue]bool{}
	for _, v := range themeValues() {
		assert.Regexp(t, reHandWrittenValue, string(v))
		assert.False(t, seen[v], "duplicate theme %s", v)
		seen[v] = true
		if parent, _, ok := strings.Cut(string(v), ":"); ok {
			assert.True(t, seen[TagValue(parent)], "%s listed before its parent", v)
		}
	}
	assert.Len(t, seen, len(CanonicalTagDefinitions()[TagTypeTheme]))
}

func TestThemeListedNamesDoNotCollide(t *testing.T) {
	t.Parallel()
	owner := map[string]string{}
	check := func(name, value string) {
		key := lookupKey(name)
		if prev, ok := owner[key]; ok {
			assert.Equal(t, prev, value, "name %q means two themes", name)
		}
		owner[key] = value
	}
	for _, n := range themeTree() {
		for _, name := range n.names {
			check(name, n.value)
		}
		for _, c := range n.children {
			for _, name := range c.names {
				check(name, n.value+":"+c.value)
			}
		}
	}
}

func TestLookupTheme(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]TagValue{
		"Golf":              "sports:golf",
		"Kung Fu":           "sports:martialarts",
		"Science Fiction":   "sciencefiction",
		"sci-fi":            "sciencefiction",
		"Outer Space":       "sciencefiction:space",
		"Space":             "sciencefiction:space",
		"Space Exploration": "nonfiction:space",
		"Solitaire":         "games:cards",
		"Cards":             "gambling:cards",
		"Games":             "games",
		"Children's Games":  "kids:games",
		"Adult":             "erotic",
		"Open World":        "openworld",
		"Horror":            "horror",
	} {
		got, ok := LookupTheme(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
		assert.True(t, IsCanonicalValue(TagTypeTheme, got), raw)
	}
	for _, raw := range []string{"", "Happiness", "Nostalgia", "Pinball"} {
		_, ok := LookupTheme(raw)
		assert.False(t, ok, raw)
	}
}

func TestWithThemeParent(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []TagValue{"sports", "sports:golf"}, WithThemeParent("sports:golf"))
	assert.Equal(t, []TagValue{"horror"}, WithThemeParent("horror"))
}

func TestLookupAgeRating(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ board, level, want string }{
		{"ESRB", "E10+", "esrb:e10plus"},
		{"ESRB", "KA", "esrb:e"},
		{"ESRB", "E", "esrb:e"},
		{"PEGI", "12", "pegi:12"},
		{"ACB", "MA15+", "acb:ma15plus"},
		{"OFLC", "R18+", "oflc:r18plus"},
		{"IARC", "3+", "iarc:3"},
		{"CSRR", "12+", "csrr:12"},
		{"ESRA", "+12", "esra:12"},
		{"JV", "+12 ans", "jv:12"},
		{"DJCTQ", "L", "classind:l"},
		{"GRB", "All", "grac:all"},
		{"GRAC", "19+", "grac:18"},
		{"CERO", "free", "cero:a"},
		{"MDA", "PG 13", "mda:pg-13"},
		{"MTRCB", "R-13", "mtrcb:r-13"},
		{"TIGRS", "Adult Content", "tigrs:adult-content"},
		{"Tectoy", "TI", "tectoy:ti"},
		{"VRC", "GA", "vrc:ga"},
	} {
		got, ok := LookupAgeRating(tc.board, tc.level)
		require.True(t, ok, "%s %s", tc.board, tc.level)
		assert.Equal(t, TagValue(tc.want), got)
	}
	for _, tc := range [][2]string{
		{"ESRB", "NOT RATED"},
		{"SS", "12"},
		{"SEGA", "Force02UK"},
		{"", "12"},
		{"PEGI", ""},
		{"PEGI", "99"},
	} {
		_, ok := LookupAgeRating(tc[0], tc[1])
		assert.False(t, ok, "%v", tc)
	}
}

func TestAgeRatingValuesAreCanonical(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(`^[a-z]+:[a-z0-9]+(-[a-z0-9]+)*$`)
	for _, v := range ageRatingValues() {
		assert.Regexp(t, re, string(v))
		assert.True(t, IsCanonicalValue(TagTypeAgeRating, v))
	}
	assert.False(t, IsExclusiveType(TagTypeAgeRating))
	assert.False(t, IsScannerOwnedType(TagTypeAgeRating))
	assert.False(t, IsScannerOwnedType(TagTypeTheme))
}

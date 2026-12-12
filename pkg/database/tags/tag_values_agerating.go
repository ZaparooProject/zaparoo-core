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
	"sync"
)

// ageRatingBoards lists each rating board's levels. A value is stored as
// "board:level" with no parent value. Levels keep the board's own code,
// lowercased: "+" becomes "plus" except an age's trailing or leading "+"
// ("3+", "+12"), which is dropped, and a space becomes a dash.
var ageRatingBoards = []struct {
	board  string
	levels []string
}{
	{"esrb", []string{"ec", "e", "e10plus", "t", "m", "ao"}},
	{"pegi", []string{"3", "7", "12", "16", "18"}},
	{"cero", []string{"a", "b", "c", "d", "z"}},
	{"usk", []string{"0", "6", "12", "16", "18"}},
	{"grac", []string{"all", "12", "15", "18"}},
	{"classind", []string{"l", "10", "12", "14", "16", "18"}},
	{"acb", []string{"g", "pg", "m", "ma15plus", "r18plus", "x18plus", "rc"}},
	{"iarc", []string{"3", "7", "12", "16", "18"}},
	{"bbfc", []string{"u", "pg", "12", "15", "18"}},
	{"oflc", []string{"g", "pg", "m", "ma15plus", "r13", "r15", "r16", "r18", "r18plus", "x18plus"}},
	{"elspa", []string{"3", "11", "15", "18"}},
	{"kmrb", []string{"a", "12", "15", "18"}},
	{"sell", []string{"tp", "12", "16", "18"}},
	{"jv", []string{"3", "4", "7", "9", "12", "16", "17", "18"}},
	{"vrc", []string{"ga", "13", "17"}},
	{"aama", []string{"green", "yellow", "red"}},
	{"fpb", []string{"a", "pg", "10", "10m", "13", "16", "18"}},
	{"mda", []string{"g", "pg", "pg-13", "nc-16", "m-18", "r"}},
	{"igac", []string{"4", "6", "12", "16", "18", "m"}},
	{"esra", []string{"3", "7", "12", "15", "18", "25"}},
	{"vet", []string{"3", "7", "12", "16", "18"}},
	{"mtrcb", []string{"g", "pg", "r-13", "r-16", "r-18"}},
	{"csrr", []string{"0", "6", "12", "15", "18"}},
	{"eocs", []string{"general", "12", "15", "18", "r"}},
	{"incaa", []string{"atp", "13", "16", "18"}},
	{"tigrs", []string{"family-friendly", "teen-content", "adult-content"}},
	{"tectoy", []string{"ti", "13", "18"}},
	{"hsrs", []string{"ga", "pg", "ad"}},
}

// ageRatingValues lists every age rating value.
var ageRatingValues = sync.OnceValue(func() []TagValue {
	var out []TagValue
	seen := make(map[TagValue]struct{})
	add := func(v TagValue) {
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	for _, b := range ageRatingBoards {
		for _, l := range b.levels {
			add(TagValue(b.board + ":" + l))
		}
	}
	// Film and TV ratings; see filmRatingCountries.
	for _, v := range filmRatings().values {
		add(v)
	}
	return out
})

// ageRatingBoardAliases folds boards that were renamed into the current one.
var ageRatingBoardAliases = map[string]string{
	"djctq": "classind", // Brazil's board before ClassInd
	"grb":   "grac",     // Korea's board before GRAC
}

// ageRatingLevelAliases maps retired levels onto the current one.
var ageRatingLevelAliases = map[string]string{
	"esrb:ka":   "esrb:e", // Kids to Adults, renamed Everyone in 1998
	"cero:free": "cero:a",
	"grac:19":   "grac:18", // the adults-only level, written 19+ after Korean law's age of majority
}

var reAgeLevelPlus = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^\+?(\d+)\+?$`)
})

// LookupAgeRating maps a board name and its level, as a source writes them
// ("ESRB", "E10+"; "JV", "+12 ans"), onto an age rating value. Levels that
// say nothing (not rated, pending) are refused.
func LookupAgeRating(board, level string) (value TagValue, ok bool) {
	b := strings.ToLower(strings.TrimSpace(board))
	if alias, found := ageRatingBoardAliases[b]; found {
		b = alias
	}
	l := strings.ToLower(strings.TrimSpace(level))
	l = strings.TrimSpace(strings.TrimSuffix(l, " ans"))
	if m := reAgeLevelPlus().FindStringSubmatch(l); m != nil {
		l = m[1]
	}
	l = strings.ReplaceAll(l, "+", "plus")
	l = strings.Join(strings.Fields(l), "-")
	if b == "" || l == "" {
		return "", false
	}
	v := b + ":" + l
	if alias, found := ageRatingLevelAliases[v]; found {
		v = alias
	}
	if !IsCanonicalValue(TagTypeAgeRating, TagValue(v)) {
		return "", false
	}
	return TagValue(v), true
}

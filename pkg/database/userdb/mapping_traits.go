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

package userdb

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/go-slugs"
	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/toys"
)

var errTraitsPatternEmpty = errors.New("a traits pattern must hold traits and nothing else, such as #toy=amiibo")

// traitsPatterns caches parsed traits patterns, which are matched against
// every scanned token.
var traitsPatterns sync.Map

// ParseTraitsPattern parses a traits mapping's pattern, written as ZapScript
// traits: #toy=amiibo #game_series="Super Smash Bros.". An array value, such
// as #name=[Mario,Luigi], matches any of its members.
func ParseTraitsPattern(pattern string) (map[string]any, error) {
	if cached, ok := traitsPatterns.Load(pattern); ok {
		if want, isMap := cached.(map[string]any); isMap {
			return want, nil
		}
	}
	script, err := gozapscript.NewParser(pattern).ParseScript()
	if err != nil {
		return nil, fmt.Errorf("invalid traits pattern: %w", err)
	}
	if len(script.Cmds) > 0 || len(script.Traits) == 0 {
		return nil, errTraitsPatternEmpty
	}
	want := make(map[string]any, len(script.Traits))
	for key, value := range script.Traits {
		want[gozapscript.NormalizeTraitKey(key)] = value
	}
	traitsPatterns.Store(pattern, want)
	return want, nil
}

// MatchesTraits reports whether the traits the reader identified on the token
// hold every trait in the mapping's pattern.
func MatchesTraits(m *database.Mapping, t *tokens.Token) bool {
	_, ok := traitsMatchKeys(m, t)
	return ok
}

// traitsMatchKeys returns how many traits the mapping's pattern names when
// the token matches it. A pattern naming more traits is the more specific
// mapping.
func traitsMatchKeys(m *database.Mapping, t *tokens.Token) (int, bool) {
	if len(t.ReaderTraits) == 0 {
		return 0, false
	}
	want, err := ParseTraitsPattern(m.Pattern)
	if err != nil {
		return 0, false
	}
	got := tokens.ResolveTokenTraits(t.ReaderTraits, nil).Values()
	for key, value := range want {
		have, ok := got[key]
		if !ok || !traitMatches(key, value, have) {
			return 0, false
		}
	}
	return len(want), true
}

// traitMatches compares one pattern value with the token's value. Either side
// may be an array, which matches when any member does.
func traitMatches(key string, want, have any) bool {
	if values, ok := want.([]any); ok {
		for _, v := range values {
			if traitMatches(key, v, have) {
				return true
			}
		}
		return false
	}
	if values, ok := have.([]any); ok {
		for _, v := range values {
			if traitMatches(key, want, v) {
				return true
			}
		}
		return false
	}
	return traitValueMatches(key, want, have)
}

// traitValueMatches compares two single values. Numbers compare by value,
// including a number written as text. An ID trait names one exact figure and
// compares as text without case. Any other text compares by its slug, so
// "Super Smash Bros." matches "super smash bros".
func traitValueMatches(key string, want, have any) bool {
	if _, isID := toys.IDTraits[key]; isID {
		return idTraitMatches(want, have)
	}
	wantNum, wantIsNum := traitNumber(want)
	haveNum, haveIsNum := traitNumber(have)
	if wantIsNum && haveIsNum {
		return wantNum == haveNum
	}

	wantStr, haveStr := traitString(want), traitString(have)
	if _, wantIsBool := want.(bool); wantIsBool {
		return strings.EqualFold(wantStr, haveStr)
	}
	wantSlug := slugs.Slugify(slugs.MediaTypeGame, wantStr)
	haveSlug := slugs.Slugify(slugs.MediaTypeGame, haveStr)
	if wantSlug == "" || haveSlug == "" {
		return strings.EqualFold(strings.TrimSpace(wantStr), strings.TrimSpace(haveStr))
	}
	return wantSlug == haveSlug
}

// idTraitMatches compares identifiers exactly: text against text ignoring
// case, otherwise as whole numbers. "2.0" is not ID 2.
func idTraitMatches(want, have any) bool {
	wantStr, wantIsStr := want.(string)
	haveStr, haveIsStr := have.(string)
	if wantIsStr && haveIsStr {
		return strings.EqualFold(strings.TrimSpace(wantStr), strings.TrimSpace(haveStr))
	}
	wantInt, wantIsInt := traitInteger(want)
	haveInt, haveIsInt := traitInteger(have)
	return wantIsInt && haveIsInt && wantInt == haveInt
}

func traitInteger(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case string:
		n = strings.TrimSpace(n)
		digits := strings.TrimPrefix(n, "-")
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			return 0, false
		}
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}

func traitNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case string:
		// Only plain decimal text counts, so a hex ID such as 00000000000001e5
		// is never read as a number.
		n = strings.TrimSpace(n)
		if !isDecimal(n) {
			return 0, false
		}
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func isDecimal(s string) bool {
	s = strings.TrimPrefix(s, "-")
	whole, frac, hasFrac := strings.Cut(s, ".")
	if whole == "" || (hasFrac && frac == "") {
		return false
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func traitString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}

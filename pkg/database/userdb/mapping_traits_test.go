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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func traitsMapping(pattern string) *database.Mapping {
	return &database.Mapping{Type: MappingTypeTraits, Match: MatchTypeExact, Pattern: pattern, Enabled: true}
}

func TestMatchesTraits(t *testing.T) {
	t.Parallel()

	mario := map[string]any{
		"toy":         "amiibo",
		"name":        "Mario",
		"game_series": "Super Mario",
		"series":      "Super Smash Bros.",
		"amiibo_id":   "0000000000000002",
		"character":   int64(0),
		"tags":        []any{"red", "plumber"},
	}

	tests := []struct {
		traits  map[string]any
		name    string
		pattern string
		want    bool
	}{
		{name: "one trait", pattern: "#toy=amiibo", traits: mario, want: true},
		{name: "every trait must match", pattern: "#toy=amiibo #name=Luigi", traits: mario, want: false},
		{name: "all traits match", pattern: "#toy=amiibo #name=Mario", traits: mario, want: true},
		{name: "missing trait", pattern: "#element=fire", traits: mario, want: false},
		{name: "text compares by slug", pattern: `#series="super smash bros"`, traits: mario, want: true},
		{name: "slug ignores case and punctuation", pattern: "#game_series=SUPER-MARIO", traits: mario, want: true},
		{name: "slug ignores underscores", pattern: "#series=super_smash_bros", traits: mario, want: true},
		{name: "different text", pattern: `#game_series="Mario Kart"`, traits: mario, want: false},
		{name: "array pattern is any of", pattern: "#name=[Luigi,Mario]", traits: mario, want: true},
		{name: "array pattern with no match", pattern: "#name=[Luigi,Peach]", traits: mario, want: false},
		{name: "array value is any of", pattern: "#tags=plumber", traits: mario, want: true},
		{name: "number matches number", pattern: "#character=0", traits: mario, want: true},
		{name: "number matches decimal text", pattern: `#character="0"`, traits: mario, want: true},
		{name: "ID ignores case", pattern: `#amiibo_id="0000000000000002"`, traits: mario, want: true},
		{name: "ID written as digits", pattern: "#amiibo_id=0000000000000002", traits: mario, want: true},
		{
			name: "hex ID is not a number", pattern: `#amiibo_id="00000000000001E5"`,
			traits: map[string]any{"amiibo_id": "00000000000001e5"}, want: true,
		},
		{
			name: "hex ID differs from its decimal reading", pattern: "#amiibo_id=100000",
			traits: map[string]any{"amiibo_id": "00000000000001e5"}, want: false,
		},
		{
			name: "ID text is not a decimal number", pattern: `#amiibo_id="2.0"`,
			traits: mario, want: false,
		},
		{
			name: "ID is not a fraction", pattern: "#skylander_id=112.0",
			traits: map[string]any{"skylander_id": int64(112)}, want: false,
		},
		{
			name: "numeric ID matches", pattern: "#skylander_id=112",
			traits: map[string]any{"skylander_id": int64(112)}, want: true,
		},
		{
			name: "numeric ID matches quoted digits", pattern: `#skylander_id="112"`,
			traits: map[string]any{"skylander_id": int64(112)}, want: true,
		},
		{
			name: "ID is exact, not a slug", pattern: `#amiibo_id="0000-0000-0000-0002"`,
			traits: mario, want: false,
		},
		{
			name: "reader trait keys are case-insensitive", pattern: "#toy=amiibo",
			traits: map[string]any{"TOY": "amiibo"}, want: true,
		},
		{name: "pattern keys are case-insensitive", pattern: "#TOY=amiibo", traits: mario, want: true},
		{name: "no reader traits", pattern: "#toy=amiibo", traits: nil, want: false},
		{name: "bool", pattern: "#shiny=true", traits: map[string]any{"shiny": true}, want: true},
		{name: "bool differs", pattern: "#shiny=false", traits: map[string]any{"shiny": true}, want: false},
		{name: "invalid pattern", pattern: "**launch:x", traits: mario, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tok := &tokens.Token{UID: "04aa", ReaderTraits: tt.traits}
			assert.Equal(t, tt.want, MappingMatches(traitsMapping(tt.pattern), tok))
		})
	}
}

// Script traits are the token's own, not what the reader identified, so a
// traits mapping does not see them.
func TestMatchesTraits_IgnoresScriptTraits(t *testing.T) {
	t.Parallel()
	tok := &tokens.Token{UID: "04aa", Text: "#toy=amiibo"}
	assert.False(t, MappingMatches(traitsMapping("#toy=amiibo"), tok))
}

func TestParseTraitsPattern(t *testing.T) {
	t.Parallel()

	want, err := ParseTraitsPattern(`#Toy=amiibo #game_series="Super Mario"`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"toy": "amiibo", "game_series": "Super Mario"}, want)

	for _, pattern := range []string{"", "amiibo", "**launch:x", "#toy=amiibo||**launch:x", "#toy=["} {
		_, err := ParseTraitsPattern(pattern)
		assert.Error(t, err, pattern)
	}
}

func TestFindMapping_TraitsPrecedence(t *testing.T) {
	t.Parallel()

	tok := &tokens.Token{
		UID:  "04aa",
		Text: "hello",
		ReaderTraits: map[string]any{
			"toy": "amiibo", "name": "Mario", "game_series": "Super Mario",
		},
	}
	broad := *traitsMapping("#toy=amiibo")
	broad.Override = "broad"
	narrow := *traitsMapping("#toy=amiibo #name=Mario")
	narrow.Override = "narrow"
	value := database.Mapping{
		Type: MappingTypeValue, Match: MatchTypeExact, Pattern: "hello", Override: "value", Enabled: true,
	}
	id := database.Mapping{
		Type: MappingTypeID, Match: MatchTypeExact, Pattern: "04aa", Override: "id", Enabled: true,
	}

	tests := []struct {
		name     string
		want     string
		mappings []database.Mapping
	}{
		{name: "more traits wins", mappings: []database.Mapping{broad, narrow}, want: "narrow"},
		{name: "more traits wins in either order", mappings: []database.Mapping{narrow, broad}, want: "narrow"},
		{name: "value beats traits", mappings: []database.Mapping{narrow, value}, want: "value"},
		{name: "ID beats value", mappings: []database.Mapping{value, id, narrow}, want: "id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			match, ok := FindMapping(fakeEnabledMappings{mappings: tt.mappings}, nil, tok)
			require.True(t, ok)
			assert.Equal(t, tt.want, match.Mapping.Override)
		})
	}

	t.Run("a tie goes to the database", func(t *testing.T) {
		t.Parallel()
		cfg := mappingConfig(t, `
[[mappings.entry]]
token_key = "traits"
match_pattern = "#toy=amiibo"
zapscript = "file"
`)
		match, ok := FindMapping(fakeEnabledMappings{mappings: []database.Mapping{broad}}, cfg, tok)
		require.True(t, ok)
		assert.Equal(t, MappingSourceDatabase, match.Source)

		match, ok = FindMapping(nil, cfg, tok)
		require.True(t, ok)
		assert.Equal(t, MappingSourceFile, match.Source)
		assert.Equal(t, "file", match.Mapping.Override)
		assert.Equal(t, MappingTypeTraits, match.Mapping.Type)
	})
}

func TestAddMapping_Traits(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	m := database.Mapping{
		Type: MappingTypeTraits, Match: MatchTypeRegex, Pattern: " #toy=skylanders ",
		Override: "**launch:x", Enabled: true,
	}
	require.NoError(t, db.AddMapping(&m))
	assert.Equal(t, MatchTypeExact, m.Match, "a traits mapping is always matched exactly")
	assert.Equal(t, "#toy=skylanders", m.Pattern)

	bad := database.Mapping{Type: MappingTypeTraits, Match: MatchTypeExact, Pattern: "**launch:x", Enabled: true}
	require.Error(t, db.AddMapping(&bad))

	all, err := db.GetAllMappings()
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.Error(t, db.UpdateMapping(all[0].DBID, &bad), "an update is checked too")
}

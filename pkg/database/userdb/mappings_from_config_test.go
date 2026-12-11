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
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMappingsFromConfig(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	mappingsDir := filepath.Join(configDir, config.MappingsDir)

	mappingTOML := `
[[mappings.entry]]
match_pattern = "exact-value"
zapscript = "**launch:exact"

[[mappings.entry]]
match_pattern = "prefix*"
zapscript = "**launch:partial"

[[mappings.entry]]
match_pattern = "/^abc[0-9]+$/"
zapscript = "**launch:regex"

[[mappings.entry]]
token_key = "value"
match_pattern = "hello"
zapscript = "**launch:value"

[[mappings.entry]]
token_key = "data"
match_pattern = "0401"
zapscript = "**launch:data"
`

	memFs := afero.NewMemMapFs()
	require.NoError(t, memFs.MkdirAll(mappingsDir, 0o750))
	require.NoError(t, afero.WriteFile(
		memFs, filepath.Join(mappingsDir, "test.toml"), []byte(mappingTOML), 0o600))

	cfg, err := config.NewConfigWithFs(configDir, config.BaseDefaults, memFs)
	require.NoError(t, err)
	require.NoError(t, cfg.LoadMappings(mappingsDir))

	mappings := MappingsFromConfig(cfg)
	require.Len(t, mappings, 5)

	for _, m := range mappings {
		assert.True(t, m.Enabled, "file mappings should be enabled")
		assert.Zero(t, m.DBID, "file mappings carry no database ID")
	}

	// exact: no wildcards, no regex delimiters
	assert.Equal(t, MappingTypeID, mappings[0].Type)
	assert.Equal(t, MatchTypeExact, mappings[0].Match)
	assert.Equal(t, "exact-value", mappings[0].Pattern)
	assert.Equal(t, "**launch:exact", mappings[0].Override)

	// a "*" wildcard is anchored: "prefix*" starts with prefix
	assert.Equal(t, MatchTypeRegex, mappings[1].Match)
	assert.Equal(t, "^(?s:prefix.*)$", mappings[1].Pattern)

	// "/.../" maps to regex with the delimiters stripped
	assert.Equal(t, MatchTypeRegex, mappings[2].Match)
	assert.Equal(t, "^abc[0-9]+$", mappings[2].Pattern)

	// token_key drives the mapping type
	assert.Equal(t, MappingTypeValue, mappings[3].Type)
	assert.Equal(t, MappingTypeData, mappings[4].Type)
}

func TestCfgWildcardMatchesLikeAGlob(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern string
		uid     string
		want    bool
	}{
		{"04*", "04:a1:b2", true},
		{"04*", "a1:04:b2", false},
		{"*b2", "04:a1:b2", true},
		{"*b2", "b2:a1:04", false},
		{"*a1*", "04:a1:b2", true},
		{"04*b2", "04:a1:b2", true},
		{"04*b2", "04:a1:b3", false},
		{"0.*", "0a", false},
	}
	for _, tt := range tests {
		match, pattern := cfgWildcard(tt.pattern, true)
		m := &database.Mapping{Type: MappingTypeID, Match: match, Pattern: pattern}
		assert.Equal(t, tt.want, MatchesID(m, &tokens.Token{UID: tt.uid}), "%s against %s", tt.pattern, tt.uid)
	}

	match, pattern := cfgWildcard("*a1*", true)
	assert.Equal(t, MatchTypePartial, match, "a contains pattern stays a partial match")
	assert.Equal(t, "a1", pattern)

	match, pattern = cfgWildcard("Hello*", false)
	m := &database.Mapping{Type: MappingTypeValue, Match: match, Pattern: pattern}
	assert.True(t, MatchesValue(m, &tokens.Token{Text: "Hello world"}))
	assert.True(t, MatchesValue(m, &tokens.Token{Text: "Hello\nworld"}), "a wildcard spans line breaks")
	assert.False(t, MatchesValue(m, &tokens.Token{Text: "Say Hello"}))
	assert.False(t, MatchesValue(m, &tokens.Token{Text: "Say\nHello"}), "still anchored at the start")

	match, pattern = cfgWildcard("*", false)
	m = &database.Mapping{Type: MappingTypeValue, Match: match, Pattern: pattern}
	assert.True(t, MatchesValue(m, &tokens.Token{Text: "two\nlines"}), "the catch-all matches any text")
}

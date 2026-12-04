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

package database

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowMigrationAllowed lists migrations that shipped before this check.
// Applied migrations are immutable, so they stay as they are. Never add to
// this list: put the slow work somewhere that does not block startup.
var slowMigrationAllowed = map[string]bool{
	"mediadb/migrations/20251001185734_optimize_schema.sql":                true,
	"mediadb/migrations/20260421120000_tag_counts.sql":                     true,
	"mediadb/migrations/20260430054834_browse_v2.sql":                      true,
	"mediadb/migrations/20260501135614_scraper_schema.sql":                 true,
	"mediadb/migrations/20260830140000_browse_sort_collation.sql":          true,
	"mediadb/migrations/20260902160000_purge_stale_slug_resolutions.sql":   true,
	"mediadb/migrations/20260919120000_purge_variant_slug_resolutions.sql": true,
	"mediadb/migrations/20260929120000_purge_sequel_slug_resolutions.sql":  true,
	"mediadb/migrations/20261111120000_purge_appledouble_properties.sql":   true,
	"userdb/migrations/20251122041921_enhance_history_schema.sql":          true,
	"userdb/migrations/20260923120000_media_history_name_backfill.sql":     true,
}

var (
	sqlWord          = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	sqlTriggerHeader = regexp.MustCompile(`(?i)^CREATE\s+(TEMP\s+|TEMPORARY\s+)?TRIGGER\b`)

	// slowMigrationWork is work whose cost grows with the data already in
	// the database. Statement starts are the start of the file or a `;`.
	slowMigrationWork = map[string]*regexp.Regexp{
		"VACUUM":                    regexp.MustCompile(`(?i)\bVACUUM\b`),
		"REINDEX":                   regexp.MustCompile(`(?i)\bREINDEX\b`),
		"INSERT ... SELECT copy":    regexp.MustCompile(`(?is)(^|;)\s*(INSERT|REPLACE)\b[^;]*?\bSELECT\b`),
		"UPDATE backfill":           regexp.MustCompile(`(?i)(^|;)\s*UPDATE\b`),
		"DELETE over existing rows": regexp.MustCompile(`(?i)(^|;)\s*DELETE\b`),
	}
)

// slowMigrationFindings names the slow work in a migration's SQL.
func slowMigrationFindings(sql string) []string {
	sql = blankTriggerBodies(blankCommentsAndLiterals(sql))
	var found []string
	for name, pattern := range slowMigrationWork {
		if pattern.MatchString(sql) {
			found = append(found, name)
		}
	}
	return found
}

// blankCommentsAndLiterals replaces comments and the contents of quoted
// strings and identifiers with spaces, so neither can hide or fake a
// statement. Quote characters stay, and `--` inside a literal is not a comment.
func blankCommentsAndLiterals(sql string) string {
	out := []byte(sql)
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == '-' && i+1 < len(out) && out[i+1] == '-':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '*':
			out[i], out[i+1] = ' ', ' '
			for i += 2; i < len(out); i++ {
				if out[i] == '*' && i+1 < len(out) && out[i+1] == '/' {
					out[i], out[i+1] = ' ', ' '
					i++
					break
				}
				out[i] = ' '
			}
		case out[i] == '\'' || out[i] == '"' || out[i] == '`' || out[i] == '[':
			closing := out[i]
			if closing == '[' {
				closing = ']'
			}
			for i++; i < len(out); i++ {
				if out[i] == closing {
					// A doubled quote is an escaped quote, still inside.
					if closing != ']' && i+1 < len(out) && out[i+1] == closing {
						out[i], out[i+1] = ' ', ' '
						i++
						continue
					}
					break
				}
				out[i] = ' '
			}
		}
	}
	return string(out)
}

// blankTriggerBodies replaces each trigger's BEGIN ... END body with spaces.
// The body runs later, on the rows each statement touches, not during the
// migration. CASE expressions inside it end in END too, so the body ends at
// the END that balances its BEGIN.
func blankTriggerBodies(sql string) string {
	out := []byte(sql)
	words := sqlWord.FindAllStringIndex(sql, -1)
	for w := 0; w < len(words); w++ {
		if !sqlTriggerHeader.MatchString(sql[words[w][0]:]) {
			continue
		}
		start, depth := -1, 0
		for ; w < len(words); w++ {
			switch strings.ToUpper(sql[words[w][0]:words[w][1]]) {
			case "BEGIN":
				if start < 0 {
					start = words[w][0]
				}
				depth++
			case "CASE":
				if start >= 0 {
					depth++
				}
			case "END":
				if start >= 0 {
					depth--
				}
			}
			if start >= 0 && depth == 0 {
				for i := start; i < words[w][1]; i++ {
					out[i] = ' '
				}
				break
			}
		}
	}
	return string(out)
}

// Migrations run at startup and block Core until they finish, so they must
// not do work that grows with the data. See AGENTS.md.
func TestMigrationsDoNoSlowWork(t *testing.T) {
	t.Parallel()
	checked := 0
	for _, dir := range []string{"userdb/migrations", "mediadb/migrations"} {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
				continue
			}
			name := dir + "/" + entry.Name()
			body, err := os.ReadFile(filepath.Clean(name))
			require.NoError(t, err)
			checked++
			found := slowMigrationFindings(string(body))
			if slowMigrationAllowed[name] {
				assert.NotEmpty(t, found, "%s does no slow work; remove it from slowMigrationAllowed", name)
				continue
			}
			assert.Empty(t, found, "%s does slow work in a migration; move it out of startup (AGENTS.md)", name)
		}
	}
	assert.Positive(t, checked, "no migrations found")
}

func TestSlowMigrationFindings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		sql  string
		want []string
	}{
		{name: "vacuum", sql: "-- +goose Up\nVACUUM;", want: []string{"VACUUM"}},
		{name: "reindex", sql: "REINDEX Media;", want: []string{"REINDEX"}},
		{
			name: "table rebuild",
			sql:  "CREATE TABLE b (id INTEGER);\nINSERT INTO b (id)\nSELECT id FROM a;\nDROP TABLE a;",
			want: []string{"INSERT ... SELECT copy"},
		},
		{
			name: "backfill",
			sql:  "ALTER TABLE a ADD COLUMN c TEXT;\nUPDATE a SET c = 'x';",
			want: []string{"UPDATE backfill"},
		},
		{name: "bulk delete", sql: "DELETE FROM a;", want: []string{"DELETE over existing rows"}},
		{name: "schema only", sql: "CREATE TABLE a (id INTEGER);\nCREATE INDEX a_id ON a (id);"},
		{name: "insert values", sql: "INSERT INTO a (id) VALUES (1);"},
		{name: "comments", sql: "-- run VACUUM later\n/* UPDATE a */\nCREATE TABLE a (id INTEGER);"},
		{
			name: "foreign key action",
			sql:  "CREATE TABLE a (b INTEGER REFERENCES b(id) ON UPDATE CASCADE ON DELETE CASCADE);",
		},
		{
			name: "trigger body",
			sql:  "CREATE TRIGGER t AFTER INSERT ON a BEGIN\n  UPDATE b SET n = n + 1;\n  DELETE FROM c;\nEND;",
		},
		{
			name: "trigger body with CASE",
			sql: "CREATE TRIGGER t AFTER INSERT ON a BEGIN\n" +
				"  UPDATE b SET n = CASE WHEN n IS NULL THEN 0 ELSE n END;\n  DELETE FROM c;\nEND;",
		},
		{
			name: "statement after a trigger",
			sql: "CREATE TRIGGER t AFTER INSERT ON a BEGIN\n" +
				"  UPDATE b SET n = CASE WHEN n IS NULL THEN 0 ELSE n END;\nEND;\nDELETE FROM c;",
			want: []string{"DELETE over existing rows"},
		},
		{
			name: "comment marker inside a literal",
			sql:  "INSERT INTO settings(value) VALUES ('--'); DELETE FROM history;",
			want: []string{"DELETE over existing rows"},
		},
		{
			name: "plain literal",
			sql:  "INSERT INTO settings(value) VALUES ('plain'); DELETE FROM history;",
			want: []string{"DELETE over existing rows"},
		},
		{
			name: "statement text inside a literal",
			sql:  "INSERT INTO settings(value) VALUES ('x; DELETE FROM a');",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.ElementsMatch(t, tt.want, slowMigrationFindings(tt.sql))
		})
	}
}

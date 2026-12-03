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

package i18n

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// translatedDirs holds the code that draws Core's own interface. Every
// msgid passed to T, Tf or Tn there must be in every catalog.
var translatedDirs = []string{
	"../tui",
	"../widgets",
	"../../platforms/mister",
}

const uiKeysFile = "../../api/models/ui_keys.go"

// msgidKind says how a msgid is used, which decides the catalog entry's
// shape: a string for T and Tf, plural forms for Tn.
type msgidKind int

const (
	kindText msgidKind = iota
	kindPlural
)

type msgidUse struct {
	pos    string
	plural string
	kind   msgidKind
}

// isI18nCall reports whether fun names a translating function: i18n.T,
// i18n.Tf, i18n.Tn, or one of those methods on a Localizer that comes
// straight from i18n.Load or i18n.LoadOrEnglish.
func isI18nCall(fun ast.Expr) (string, bool) {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	name := sel.Sel.Name
	if name != "T" && name != "Tf" && name != "Tn" {
		return "", false
	}
	switch x := sel.X.(type) {
	case *ast.Ident:
		return name, x.Name == "i18n"
	case *ast.CallExpr:
		inner, ok := x.Fun.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		pkg, ok := inner.X.(*ast.Ident)
		return name, ok && pkg.Name == "i18n"
	default:
		return "", false
	}
}

func stringLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// extractMsgids walks the translated code and returns every msgid it passes
// to a translating function.
func extractMsgids(t *testing.T) map[string]msgidUse {
	t.Helper()
	found := make(map[string]msgidUse)
	fset := token.NewFileSet()
	for _, dir := range translatedDirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				name, ok := isI18nCall(call.Fun)
				if !ok || len(call.Args) == 0 {
					return true
				}
				pos := fset.Position(call.Pos()).String()
				msgid, ok := stringLiteral(call.Args[0])
				if !ok {
					t.Errorf("%s: %s needs a string literal msgid so it can be extracted", pos, name)
					return true
				}
				use := msgidUse{pos: pos, kind: kindText}
				if name == "Tn" {
					if len(call.Args) < 2 {
						t.Errorf("%s: Tn needs singular and plural text", pos)
						return true
					}
					pluralText, ok := stringLiteral(call.Args[1])
					if !ok {
						t.Errorf("%s: Tn needs a string literal plural", pos)
						return true
					}
					use.kind = kindPlural
					use.plural = pluralText
				}
				if prev, seen := found[msgid]; seen && prev.kind != use.kind {
					t.Errorf("%s: %q is used both with and without plural forms (also %s)",
						pos, msgid, prev.pos)
				}
				found[msgid] = use
				return true
			})
			return nil
		})
		require.NoError(t, err)
	}
	return found
}

// uiEventKeys returns the values of the UIKey constants, which Core
// translates itself when it draws a UI event on the device.
func uiEventKeys(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), uiKeysFile, nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	var keys []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "UIKey") || i >= len(vs.Values) {
					continue
				}
				value, ok := stringLiteral(vs.Values[i])
				require.True(t, ok, "%s must be a string literal", name.Name)
				keys = append(keys, value)
			}
		}
	}
	require.NotEmpty(t, keys)
	return keys
}

func readCatalog(t *testing.T, tag string) map[string]json.RawMessage {
	t.Helper()
	data, err := catalogFS.ReadFile("catalogs/" + tag + ".json")
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}

var (
	printfVerb  = regexp.MustCompile(`%(?:\[\d+\])?[-+# 0]*\d*(?:\.\d+)?[a-zA-Z]`)
	markupTag   = regexp.MustCompile(`\[[^\[\]]*\]`)
	placeholder = regexp.MustCompile(`\{[a-z_]+\}`)
)

func verbCount(s string) int {
	return len(printfVerb.FindAllString(strings.ReplaceAll(s, "%%", ""), -1))
}

func sortedMatches(re *regexp.Regexp, s string) []string {
	m := re.FindAllString(s, -1)
	slices.Sort(m)
	return m
}

// markupTags returns s's tview markup tags, ignoring the argument indexes of
// printf verbs such as %[2]s.
func markupTags(s string) []string {
	return sortedMatches(markupTag, printfVerb.ReplaceAllString(s, ""))
}

// checkText compares a translation with its English source: the same number
// of printf verbs and the same tview markup tags, so neither formatting nor
// colours break.
func checkText(t *testing.T, tag, msgid, english, translated string) {
	t.Helper()
	assert.NotEmpty(t, translated, "%s: %q has an empty translation", tag, msgid)
	assert.Equal(t, verbCount(english), verbCount(translated),
		"%s: %q and its translation %q take different numbers of arguments", tag, english, translated)
	assert.Equal(t, markupTags(english), markupTags(translated),
		"%s: %q and its translation %q have different markup tags", tag, english, translated)
}

func TestCatalogsCoverEveryMsgid(t *testing.T) {
	t.Parallel()
	msgids := extractMsgids(t)
	require.NotEmpty(t, msgids)
	keys := uiEventKeys(t)

	// The placeholders of a key's first translation are the reference the
	// other catalogs must match.
	keyPlaceholders := make(map[string][]string)

	for _, option := range Options {
		if option.Tag == English {
			continue
		}
		catalog := readCatalog(t, option.Tag)

		for msgid, use := range msgids {
			raw, ok := catalog[msgid]
			if !assert.True(t, ok, "%s: missing %q (used at %s)", option.Tag, msgid, use.pos) {
				continue
			}
			var entry message
			require.NoError(t, json.Unmarshal(raw, &entry), "%s: %q", option.Tag, msgid)
			if use.kind == kindText {
				if assert.Empty(t, entry.forms, "%s: %q is used with T or Tf and needs a string", option.Tag, msgid) {
					checkText(t, option.Tag, msgid, msgid, entry.text)
				}
				continue
			}
			if !assert.NotEmpty(t, entry.forms, "%s: %q is used with Tn and needs plural forms", option.Tag, msgid) {
				continue
			}
			if assert.Contains(t, entry.forms, "other", "%s: %q has no other form", option.Tag, msgid) {
				for form, text := range entry.forms {
					assert.Contains(t, []string{"zero", "one", "two", "few", "many", "other"}, form,
						"%s: %q has an unknown plural form", option.Tag, msgid)
					checkText(t, option.Tag, msgid, use.plural, text)
				}
			}
		}

		for _, key := range keys {
			raw, ok := catalog[key]
			if !assert.True(t, ok, "%s: missing UI event key %q", option.Tag, key) {
				continue
			}
			var text string
			require.NoError(t, json.Unmarshal(raw, &text), "%s: %q needs a string", option.Tag, key)
			assert.NotEmpty(t, text, "%s: %q is empty", option.Tag, key)
			got := sortedMatches(placeholder, text)
			if want, seen := keyPlaceholders[key]; seen {
				assert.Equal(t, want, got, "%s: %q has different placeholders than other catalogs", option.Tag, key)
			} else {
				keyPlaceholders[key] = got
			}
		}

		for entry := range catalog {
			_, used := msgids[entry]
			assert.True(t, used || slices.Contains(keys, entry),
				"%s: %q is no longer used; remove it", option.Tag, entry)
		}
	}
}

func TestEveryOptionHasACatalog(t *testing.T) {
	t.Parallel()
	entries, err := catalogFS.ReadDir("catalogs")
	require.NoError(t, err)
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		files = append(files, strings.TrimSuffix(e.Name(), ".json"))
	}
	tags := make([]string, 0, len(Options))
	for _, option := range Options {
		if option.Tag != English {
			tags = append(tags, option.Tag)
		}
	}
	slices.Sort(files)
	slices.Sort(tags)
	assert.Equal(t, tags, files)
}

func TestMarkupTagsIgnoreVerbIndexes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"[-]", "[yellow]"}, markupTags("[yellow]%[2]s[-] %[1]d"))
	assert.Equal(t, markupTags("[red]%s on %s"), markupTags("%[2]s: [red]%[1]s"))
}

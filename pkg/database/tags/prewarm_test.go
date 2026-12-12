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
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lazyTables returns the package variables built with sync.OnceValue.
func lazyTables(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	var names []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, parseErr := parser.ParseFile(fset, file, nil, 0)
		require.NoError(t, parseErr)
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok || len(value.Names) != 1 || len(value.Values) != 1 {
					continue
				}
				call, ok := value.Values[0].(*ast.CallExpr)
				if !ok {
					continue
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "OnceValue" {
					names = append(names, value.Names[0].Name)
				}
			}
		}
	}
	return names
}

// Prewarm exists so the service can build the tables before the first scan
// needs them. A table it forgets would be built on that scan instead.
func TestPrewarmBuildsEveryLazyTable(t *testing.T) {
	t.Parallel()
	source, err := parser.ParseFile(token.NewFileSet(), "tags.go", nil, 0)
	require.NoError(t, err)
	warmed := map[string]bool{}
	for _, decl := range source.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Prewarm" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok {
					warmed[id.Name] = true
				}
			}
			return true
		})
	}
	tables := lazyTables(t)
	require.NotEmpty(t, tables)
	for _, name := range tables {
		assert.True(t, warmed[name], "Prewarm does not build %s", name)
	}
}

// The tables are read from many goroutines at once during an index; building
// them concurrently must be safe and give every caller the same table.
func TestPrewarmConcurrentWithReaders(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	results := make([][]CanonicalTag, 8)
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				Prewarm()
			}
			results[i] = ParseFilenameToCanonicalTags("Super Game (USA) (Rev 1) (Hack) [T+Fre v1.2] [!]")
		})
	}
	wg.Wait()
	for i := 1; i < len(results); i++ {
		assert.Equal(t, results[0], results[i])
	}
	assert.NotEmpty(t, results[0])
}

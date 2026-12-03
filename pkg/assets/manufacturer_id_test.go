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

package assets

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/unicode/norm"
)

// manufacturerSlug is how a manufacturer's English name becomes its key:
// accents dropped, lowercase, and every run of other characters an
// underscore.
func manufacturerSlug(name string) string {
	var b strings.Builder
	pendingSep := false
	for _, r := range norm.NFKD.String(name) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if pendingSep && b.Len() > 0 {
				b.WriteByte('_')
			}
			pendingSep = false
			b.WriteRune(unicode.ToLower(r))
		default:
			pendingSep = true
		}
	}
	return b.String()
}

// keptManufacturerKeys maps a corrected English manufacturer name to the key
// it was published under. A published key never changes, so when a name is
// corrected, add the new name here instead of changing its key.
var keptManufacturerKeys = map[string]string{}

// Every system with a manufacturer has the key clients translate it by, and
// the key follows from the name unless keptManufacturerKeys holds it, so two
// systems by one maker share it. A new system needs an entry in
// systemManufacturerIDs.
func TestSystemManufacturerIDs(t *testing.T) {
	t.Parallel()

	files, err := fs.Glob(Systems, "systems/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		data, err := fs.ReadFile(Systems, file)
		require.NoError(t, err)
		var metadata SystemMetadata
		require.NoError(t, json.Unmarshal(data, &metadata), file)
		system := strings.TrimSuffix(path.Base(file), ".json")
		seen[system] = true
		id, ok := systemManufacturerIDs[system]
		if metadata.Manufacturer == "" {
			assert.False(t, ok, "%s has a manufacturer key without a manufacturer", system)
			continue
		}
		want, kept := keptManufacturerKeys[metadata.Manufacturer]
		if !kept {
			want = manufacturerSlug(metadata.Manufacturer)
		}
		assert.Equal(t, want, id,
			"%s needs its manufacturer key in systemManufacturerIDs", system)
	}
	for system := range systemManufacturerIDs {
		assert.True(t, seen[system], "systemManufacturerIDs has %s, which is not a built-in system", system)
	}
}

func TestGetSystemMetadataFillsManufacturerID(t *testing.T) {
	t.Parallel()

	metadata, err := GetSystemMetadata("SNES")
	require.NoError(t, err)
	assert.Equal(t, "nintendo", metadata.ManufacturerID)
}

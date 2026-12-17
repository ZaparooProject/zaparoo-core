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

package filehash

import (
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	abcCRC  = "352441c2"
	abcMD5  = "900150983cd24fb0d6963f7d28e17f72"
	abcSHA1 = "a9993e364706816aba3e25717850c26c9cd0d89d"
)

func prop(v tags.TagValue, text string) database.MediaProperty {
	return database.MediaProperty{TypeTag: tags.PropertyTypeTag(v), Text: text}
}

func writeFile(t *testing.T, fs afero.Fs, p, body string) {
	t.Helper()
	require.NoError(t, afero.WriteFile(fs, p, []byte(body), 0o644))
	require.NoError(t, fs.Chtimes(p, time.Unix(100, 0), time.Unix(100, 0)))
}

func TestInspectHashesFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeFile(t, fs, "/roms/snes/Game (USA).sfc", "abc")

	info := Inspect(t.Context(), NewLocator(fs, nil), "/roms/snes/Game (USA).sfc", nil, true)

	assert.True(t, info.Found)
	assert.False(t, info.Dir)
	assert.Equal(t, "Game (USA).sfc", info.Name)
	assert.Equal(t, int64(3), info.Size)
	assert.Equal(t, "3:100000000000", info.Stat)
	assert.Equal(t, abcCRC, info.CRC)
	assert.Equal(t, abcMD5, info.MD5)
	assert.Equal(t, abcSHA1, info.SHA1)
	assert.True(t, info.Hashed)
	assert.Equal(t, []database.MediaProperty{
		prop(tags.TagPropertyHashCRC32, abcCRC),
		prop(tags.TagPropertyHashMD5, abcMD5),
		prop(tags.TagPropertyHashSHA1, abcSHA1),
		prop(tags.TagPropertyHashStat, "3:100000000000"),
	}, info.Props())
}

func TestInspectReusesStoredHashesForUnchangedFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeFile(t, fs, "/g.bin", "abc")
	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashStat, "3:100000000000"),
		prop(tags.TagPropertyHashCRC32, "11111111"),
		prop(tags.TagPropertyHashMD5, "22222222222222222222222222222222"),
		prop(tags.TagPropertyHashSHA1, "3333333333333333333333333333333333333333"),
	}

	info := Inspect(t.Context(), NewLocator(fs, nil), "/g.bin", stored, true)

	assert.Equal(t, "11111111", info.CRC)
	assert.False(t, info.Hashed)
	assert.Nil(t, info.Props())
}

func TestInspectRehashesChangedFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeFile(t, fs, "/g.bin", "abc")
	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashStat, "3:1"),
		prop(tags.TagPropertyHashCRC32, "11111111"),
		prop(tags.TagPropertyHashMD5, "22222222222222222222222222222222"),
		prop(tags.TagPropertyHashSHA1, "3333333333333333333333333333333333333333"),
	}

	info := Inspect(t.Context(), NewLocator(fs, nil), "/g.bin", stored, true)

	assert.Equal(t, abcCRC, info.CRC)
	assert.True(t, info.Hashed)
}

func TestInspectWithoutHashing(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	writeFile(t, fs, "/g.bin", "abc")

	info := Inspect(t.Context(), NewLocator(fs, nil), "/g.bin", nil, false)

	assert.True(t, info.Found)
	assert.Equal(t, int64(3), info.Size)
	assert.False(t, info.HasHashes())
	assert.Nil(t, info.Props())
}

func TestInspectMissingAndFolder(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, fs.MkdirAll("/games/Game", 0o755))

	missing := Inspect(t.Context(), NewLocator(fs, nil), "/games/none.bin", nil, true)
	assert.False(t, missing.Found)

	dir := Inspect(t.Context(), NewLocator(fs, nil), "/games/Game", nil, true)
	assert.True(t, dir.Found)
	assert.True(t, dir.Dir)
	assert.False(t, dir.HasHashes())
}

func TestPropText(t *testing.T) {
	t.Parallel()
	props := []database.MediaProperty{prop(tags.TagPropertyHashMD5, "  abc  ")}
	assert.Equal(t, "abc", PropText(props, tags.TagPropertyHashMD5))
	assert.Empty(t, PropText(props, tags.TagPropertyHashSHA1))
}

//go:build linux && !android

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

package cores

import (
	"path/filepath"
	"strconv"
	"testing"

	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ao486GameDir() string {
	return filepath.Join(misterconfig.SDRootDir, "games", "AO486")
}

func ao486Hook(t *testing.T, fs afero.Fs, mediaPath string) string {
	t.Helper()
	core, err := GetCore("ao486")
	require.NoError(t, err)
	override, err := hookAo486WithFS(fs, core, mediaPath)
	require.NoError(t, err)
	return override
}

func ao486File(index int, mediaPath string) string {
	return `<file delay="1" type="s" index="` + strconv.Itoa(index) +
		`" path="../../../../..` + mediaPath + `"/>`
}

// A hard disk image is mounted on IDE 0-0, with the CD image beside it on
// IDE 1-0.
func TestHookAo486MountsSiblingCD(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	dir := filepath.Join(ao486GameDir(), "Worms")
	vhd := filepath.Join(dir, "worms.vhd")
	chd := filepath.Join(dir, "worms.chd")
	intvWrite(t, fs, vhd, []byte("disk"))
	intvWrite(t, fs, chd, []byte("cd"))

	override := ao486Hook(t, fs, vhd)

	assert.Contains(t, override, ao486File(4, chd))
	assert.Contains(t, override, ao486File(2, vhd))
	assert.Contains(t, override, `<reset delay="1"/>`)
}

// MiSTer Main mounts ao486 images from inside a zip, so a disk image in a
// zip gets the CD image beside it in the same zip folder.
func TestHookAo486InsideZip(t *testing.T) {
	t.Parallel()
	zipPath := filepath.Join(ao486GameDir(), "Worms.zip")
	for _, tc := range []struct {
		name    string
		inner   string
		wantCD  string
		entries []string
	}{
		{
			name:    "cd beside the disk",
			inner:   "games/ao486/media/worms/worms.vhd",
			entries: []string{"games/ao486/media/worms/worms.vhd", "games/ao486/media/worms/worms.chd"},
			wantCD:  "games/ao486/media/worms/worms.chd",
		},
		{
			name:    "cd in another folder",
			inner:   "worms/worms.vhd",
			entries: []string{"worms/worms.vhd", "other/other.iso"},
		},
		{
			name:    "no cd",
			inner:   "worms.vhd",
			entries: []string{"worms.vhd", "readme.txt"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			intvWrite(t, fs, zipPath, intvZip(t, tc.entries...))
			mediaPath := zipPath + "/" + tc.inner

			override := ao486Hook(t, fs, mediaPath)

			assert.Contains(t, override, ao486File(2, mediaPath))
			if tc.wantCD == "" {
				assert.NotContains(t, override, `index="4"`)
				return
			}
			assert.Contains(t, override, ao486File(4, zipPath+"/"+tc.wantCD))
		})
	}
}

// A CD image launched on its own goes on IDE 1-0, the slot the core accepts
// ISO, CUE and CHD on, with no hook override.
func TestHookAo486CDImageUsesIDE10(t *testing.T) {
	t.Parallel()
	core, err := GetCore("ao486")
	require.NoError(t, err)
	for _, name := range []string{"Game.chd", "Game.ISO", "Game.cue", "Worms.zip/worms/worms.chd"} {
		mediaPath := filepath.Join(ao486GameDir(), name)
		def, err := PathToMGLDef(core, mediaPath)
		require.NoError(t, err, name)
		assert.Equal(t, 4, def.Index, name)
		assert.Equal(t, "s", def.Method, name)

		override, err := hookAo486WithFS(afero.NewMemMapFs(), core, mediaPath)
		require.NoError(t, err, name)
		assert.Empty(t, override, name)
	}
}

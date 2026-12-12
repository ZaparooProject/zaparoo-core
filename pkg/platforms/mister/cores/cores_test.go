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
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rejectedCD32ReplacementFS struct{ afero.Fs }

func (rejectedCD32ReplacementFS) Rename(string, string) error { return os.ErrPermission }

func TestPatchAmigaCD32PreservesOtherBytes(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	path := "AmigaCD32.cfg"
	original := bytes.Repeat([]byte{0x5a}, 4096)
	require.NoError(t, afero.WriteFile(fs, path, original, 0o640))
	result, err := patchAmigaCD32(fs, path, "/media/fat/games/test.chd")
	require.NoError(t, err)
	assert.Contains(t, result, "<setname>AmigaCD32</setname>")
	got, err := afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, original[:3100], got[:3100])
	assert.Equal(t, original[3208:], got[3208:])
	field := make([]byte, 108)
	copy(field, "../fat/games/test.chd")
	assert.Equal(t, field, got[3100:3208])
	info, err := fs.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	_, err = patchAmigaCD32(rejectedCD32ReplacementFS{fs}, path, "/media/fat/games/new.chd")
	require.ErrorIs(t, err, os.ErrPermission)
	after, err := afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, got, after)
	files, err := afero.ReadDir(fs, ".")
	require.NoError(t, err)
	require.Len(t, files, 1)
}

type countingCD32RenameFS struct {
	afero.Fs
	renames *int
}

func (c countingCD32RenameFS) Rename(oldname, newname string) error {
	*c.renames++
	return c.Fs.Rename(oldname, newname) //nolint:wrapcheck // test passthrough
}

func TestPatchAmigaCD32SkipsUnchangedDisc(t *testing.T) {
	t.Parallel()
	renames := 0
	fs := countingCD32RenameFS{Fs: afero.NewMemMapFs(), renames: &renames}
	path := "AmigaCD32.cfg"
	require.NoError(t, afero.WriteFile(fs, path, bytes.Repeat([]byte{0x5a}, 4096), 0o640))

	_, err := patchAmigaCD32(fs, path, "/media/fat/games/test.chd")
	require.NoError(t, err)
	require.Equal(t, 1, renames)
	result, err := patchAmigaCD32(fs, path, "/media/fat/games/test.chd")
	require.NoError(t, err)
	assert.Contains(t, result, "<setname>AmigaCD32</setname>")
	assert.Equal(t, 1, renames, "relaunching the same disc must not rewrite the config")
	_, err = patchAmigaCD32(fs, path, "/media/fat/games/other.chd")
	require.NoError(t, err)
	assert.Equal(t, 2, renames)
}

func TestFileHolds(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	want := []byte("Game\n")
	require.NoError(t, afero.WriteFile(fs, "match", want, 0o600))
	require.NoError(t, afero.WriteFile(fs, "same-size", []byte("Gamz\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, "larger", []byte("Game\nmore"), 0o600))
	require.NoError(t, fs.MkdirAll("dir", 0o750))

	assert.True(t, fileHolds(fs, "match", want))
	assert.False(t, fileHolds(fs, "same-size", want))
	assert.False(t, fileHolds(fs, "larger", want))
	assert.False(t, fileHolds(fs, "dir", want))
	assert.False(t, fileHolds(fs, "missing", want))
}

func TestPatchAmigaCD32RejectsInvalidFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	path := "AmigaCD32.cfg"
	_, err := patchAmigaCD32(fs, path, "game.chd")
	require.ErrorIs(t, err, os.ErrNotExist)
	original := []byte("truncated")
	require.NoError(t, afero.WriteFile(fs, path, original, 0o600))
	_, err = patchAmigaCD32(fs, path, "game.chd")
	require.ErrorContains(t, err, "invalid size")
	got, err := afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, original, got)
}

func TestHookAmiga_WritesBootFileToActiveInstall(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	stalePath := filepath.Join(root, "Amiga")
	validPath := filepath.Join(root, "games", "Amiga")
	writeAmigaVisionTestInstall(t, stalePath, "Stale Game", false)
	writeAmigaVisionTestInstall(t, validPath, "Valid Game", true)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{
			IndexRoot: []string{root, filepath.Join(root, "games")},
		},
	})
	require.NoError(t, err)

	_, err = hookAmiga(cfg, misterRoots{}, nil, filepath.Join(stalePath, "listings", "games.txt", "Valid Game"))
	require.NoError(t, err)

	bootFile, err := os.ReadFile(filepath.Join(validPath, "shared", "ags_boot")) //nolint:gosec // Test temp path
	require.NoError(t, err)
	assert.Equal(t, "Valid Game\n", string(bootFile))
	assert.NoFileExists(t, filepath.Join(stalePath, "shared", "ags_boot"))
}

func writeAmigaVisionTestInstall(t *testing.T, path, game string, withImage bool) {
	t.Helper()

	err := os.MkdirAll(filepath.Join(path, "listings"), 0o700)
	require.NoError(t, err)
	err = os.MkdirAll(filepath.Join(path, "shared"), 0o700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(path, "listings", "games.txt"), []byte(game+"\n"), 0o600)
	require.NoError(t, err)
	if withImage {
		err = os.WriteFile(filepath.Join(path, "AmigaVision.hdf"), []byte("test"), 0o600)
		require.NoError(t, err)
	}
}

func TestHookAmiga_LeavesMatchingBootFileAlone(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	validPath := filepath.Join(root, "games", "Amiga")
	writeAmigaVisionTestInstall(t, validPath, "Valid Game", true)
	bootPath := filepath.Join(validPath, "shared", "ags_boot")
	require.NoError(t, os.WriteFile(bootPath, []byte("Valid Game\n"), 0o600))
	old := time.Unix(1_000_000, 0)
	require.NoError(t, os.Chtimes(bootPath, old, old))

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{IndexRoot: []string{filepath.Join(root, "games")}},
	})
	require.NoError(t, err)

	override, err := hookAmiga(cfg, misterRoots{}, nil, filepath.Join(validPath, "listings", "games.txt", "Valid Game"))
	require.NoError(t, err)
	assert.Equal(t, "\t<setname>Amiga</setname>\n", override)
	info, err := os.Stat(bootPath)
	require.NoError(t, err)
	assert.True(t, info.ModTime().Equal(old), "an unchanged boot file must not be rewritten")

	_, err = hookAmiga(cfg, misterRoots{}, nil, filepath.Join(validPath, "listings", "games.txt", "Valid Game"))
	require.NoError(t, err)
}

func TestHookAmiga_WritesBootFileForVirtualBrowsePath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	validPath := filepath.Join(root, "games", "Amiga")
	writeAmigaVisionTestInstall(t, validPath, "Valid Game", true)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{
			IndexRoot: []string{root, filepath.Join(root, "games")},
		},
	})
	require.NoError(t, err)

	_, err = hookAmiga(cfg, misterRoots{}, nil, filepath.Join(validPath, "Games", "Valid Game"))
	require.NoError(t, err)

	bootFile, err := os.ReadFile(filepath.Join(validPath, "shared", "ags_boot")) //nolint:gosec // Test temp path
	require.NoError(t, err)
	assert.Equal(t, "Valid Game\n", string(bootFile))
}

func TestHookAmiga_WritesBootFileForDemosVirtualBrowsePath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	validPath := filepath.Join(root, "games", "Amiga")
	writeAmigaVisionTestInstall(t, validPath, "Valid Game", true)
	require.NoError(t, os.WriteFile(filepath.Join(validPath, "listings", "demos.txt"), []byte("Valid Demo\n"), 0o600))

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{
			IndexRoot: []string{root, filepath.Join(root, "games")},
		},
	})
	require.NoError(t, err)

	_, err = hookAmiga(cfg, misterRoots{}, nil, filepath.Join(validPath, "Demos", "Valid Demo"))
	require.NoError(t, err)

	bootFile, err := os.ReadFile(filepath.Join(validPath, "shared", "ags_boot")) //nolint:gosec // Test temp path
	require.NoError(t, err)
	assert.Equal(t, "Valid Demo\n", string(bootFile))
}

func TestHookAmiga_IgnoresNonAmigaVisionVirtualPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "games", "Amiga", "Games", "Other Game")

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{
			IndexRoot: []string{root, filepath.Join(root, "games")},
		},
	})
	require.NoError(t, err)

	override, err := hookAmiga(cfg, misterRoots{}, nil, path)
	require.NoError(t, err)
	assert.Empty(t, override)
	assert.NoFileExists(t, filepath.Join(root, "games", "Amiga", "shared", "ags_boot"))
}

func TestPathToMGLDef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		wantMgl    *MGLParams
		name       string
		systemID   string
		path       string
		wantErr    bool
		wantDirect bool
	}{
		{
			name:     "Exact extension match",
			systemID: "Atari5200",
			path:     "shooter_game.a52",
			wantMgl:  Systems()["Atari5200"].Slots[0].Mgl,
		},
		{
			name:     "Case-insensitive path",
			systemID: "NES",
			path:     "PLATFORMER_GAME.NES",
			wantMgl:  Systems()["NES"].Slots[0].Mgl,
		},
		// Regression test: N64 .v64 extension support
		{
			name:     "N64 .v64 extension (byte-swapped ROM format)",
			systemID: "Nintendo64",
			path:     "mario64.v64",
			wantMgl:  Systems()["Nintendo64"].Slots[0].Mgl,
		},
		{
			name:     "N64 .n64 extension (standard)",
			systemID: "Nintendo64",
			path:     "zelda.n64",
			wantMgl:  Systems()["Nintendo64"].Slots[0].Mgl,
		},
		{
			name:     "N64 .z64 extension (big-endian)",
			systemID: "Nintendo64",
			path:     "goldeneye.z64",
			wantMgl:  Systems()["Nintendo64"].Slots[0].Mgl,
		},
		{
			name:     "3DO CHD disk slot",
			systemID: "3DO",
			path:     "Need for Speed.chd",
			wantMgl: &MGLParams{
				Delay:  1,
				Method: "s",
				Index:  0,
			},
		},
		{
			// MiSTer opens .mra files itself, so the slot declares no MGL. That
			// has to stay distinct from an extension no slot claims.
			name:       "Arcade .mra launches directly",
			systemID:   "Arcade",
			path:       "maze_game.mra",
			wantDirect: true,
		},
		{
			name:     "Multiple extensions - first match wins",
			systemID: "Atari7800",
			path:     "game.bin",
			wantMgl:  Systems()["Atari7800"].Slots[0].Mgl,
		},
		{
			name:     "PSX CD format",
			systemID: "PSX",
			path:     "rpg_game.cue",
			wantMgl:  Systems()["PSX"].Slots[0].Mgl,
		},
		{
			name:     "PSX executable format",
			systemID: "PSX",
			path:     "homebrew.exe",
			wantMgl:  Systems()["PSX"].Slots[1].Mgl,
		},
		{
			name:     "Intellivision ROM",
			systemID: "Intellivision",
			path:     "Homebrew.ROM",
			wantMgl:  Systems()["Intellivision"].Slots[0].Mgl,
		},
		{
			name:     "PICO-8 PNG cart",
			systemID: "Pico8",
			path:     "celeste.p8.png",
			wantMgl:  Systems()["Pico8"].Slots[0].Mgl,
		},
		{
			name:     "OpenBOR PAK",
			systemID: "OpenBOR",
			path:     "Avengers.pak",
			wantMgl:  Systems()["OpenBOR"].Slots[0].Mgl,
		},
		{
			name:     "Apple IIGS hard disk",
			systemID: "AppleIIGS",
			path:     "GSOS.2mg",
			wantMgl:  Systems()["AppleIIGS"].Slots[0].Mgl,
		},
		{
			name:     "Apple IIGS 5.25-inch floppy",
			systemID: "AppleIIGS",
			path:     "game.dsk",
			wantMgl:  Systems()["AppleIIGS"].Slots[2].Mgl,
		},
		{
			name:     "Apple Lisa hard disk",
			systemID: "AppleLisa",
			path:     "profile.vhd",
			wantMgl:  Systems()["AppleLisa"].Slots[0].Mgl,
		},
		{
			name:     "MegaVGMDrive track",
			systemID: "MegaVGMDrive",
			path:     "Streets of Rage.vgm",
			wantMgl:  Systems()["MegaVGMDrive"].Slots[0].Mgl,
		},
		{
			name:     "NeoGeo .neo ROM set",
			systemID: "NeoGeo",
			path:     "mslug.neo",
			wantMgl:  Systems()["NeoGeo"].Slots[0].Mgl,
		},
		{
			name:     "NeoGeo uppercase .NEO ROM set",
			systemID: "NeoGeo",
			path:     "MSLUG.NEO",
			wantMgl:  Systems()["NeoGeo"].Slots[0].Mgl,
		},
		{
			name:     "NeoGeo .zip has no slot (system hook supplies the file tag)",
			systemID: "NeoGeo",
			path:     "mslug.zip",
			wantErr:  true,
		},
		{
			name:     "No matching extension returns error",
			systemID: "NES",
			path:     "unknown.zip",
			wantErr:  true,
		},
		{
			name:     "Empty path returns error",
			systemID: "NES",
			path:     "",
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sys := Systems()[tc.systemID] // Safe copy; map holds value not pointer.
			got, err := PathToMGLDef(&sys, tc.path)

			if tc.wantDirect {
				if !errors.Is(err, ErrLaunchesDirectly) {
					t.Fatalf("expected the direct-launch sentinel, got: %v", err)
				}
				return
			}

			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if errors.Is(err, ErrLaunchesDirectly) {
					t.Fatal("an unclaimed extension is not a direct launch")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tc.wantMgl == nil && got != nil {
				t.Fatalf("expected nil MGLParams, got %#v", got)
			}
			if tc.wantMgl != nil && (got == nil ||
				*got != *tc.wantMgl) {
				t.Fatalf("mismatch.\nwant: %#v\ngot:  %#v", tc.wantMgl, got)
			}
		})
	}
}

func TestGetCore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		id      string
		wantErr bool
	}{
		{
			name: "Known system",
			id:   "Genesis",
		},
		{
			name: "Another known system",
			id:   "NES",
		},
		{
			name:    "Unknown system",
			id:      "DoesNotExist",
			wantErr: true,
		},
		{
			name:    "Empty id",
			id:      "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := GetCore(tc.id)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil || got.ID != tc.id {
				t.Fatalf("unexpected core: %#v", got)
			}
		})
	}
}

func TestUnknownCoreError(t *testing.T) {
	t.Parallel()

	for _, id := range []string{systemdefs.SystemDreamcast, "TotallyUnknown", ""} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()

			for name, lookup := range map[string]func(string) (*Core, error){
				"exact":  GetCore,
				"lookup": LookupCore,
			} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					core, err := lookup(id)
					require.ErrorIs(t, err, systemdefs.ErrUnknownSystem)
					require.EqualError(t, err, "unknown system: "+id)
					assert.Nil(t, core)
				})
			}
		})
	}
}

func TestGetGroup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		groupID   string
		wantSlots int
		wantErr   bool
	}{
		{
			name:      "Two-system group (Atari7800)",
			groupID:   "Atari7800",
			wantSlots: len(Systems()["Atari7800"].Slots) + len(Systems()["Atari2600"].Slots),
		},
		{
			name:      "Two-system group (Gameboy)",
			groupID:   "Gameboy",
			wantSlots: len(Systems()["Gameboy"].Slots) + len(Systems()["GameboyColor"].Slots),
		},
		{
			name:      "Three-system group (NES)",
			groupID:   "NES",
			wantSlots: len(Systems()["NES"].Slots) + len(Systems()["NESMusic"].Slots) + len(Systems()["FDS"].Slots),
		},
		{
			name:      "Two-system group (SNES)",
			groupID:   "SNES",
			wantSlots: len(Systems()["SNES"].Slots) + len(Systems()["SNESMusic"].Slots),
		},
		{
			name:    "Unknown group id",
			groupID: "DoesNotExist",
			wantErr: true,
		},
		{
			name:    "Empty group id",
			groupID: "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			merged, err := GetGroup(tc.groupID)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := len(merged.Slots); got != tc.wantSlots {
				t.Fatalf("slot count mismatch: want %d, got %d", tc.wantSlots, got)
			}
		})
	}
}

func TestLookupCore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		query       string
		expectGroup bool
		wantErr     bool
	}{
		{
			name:        "Resolves to merged group when id appears in both maps",
			query:       "Atari7800",
			expectGroup: true,
		},
		{
			name:  "Case-insensitive system lookup",
			query: "neS",
		},
		{
			name:        "Case-insensitive group lookup",
			query:       "gameboy",
			expectGroup: true,
		},
		{
			name:  "Exact system match",
			query: "Genesis",
		},
		{
			name:        "Group with multiple systems",
			query:       "SNES",
			expectGroup: true,
		},
		{
			name:    "Unknown id",
			query:   "TotallyUnknown",
			wantErr: true,
		},
		{
			name:    "Empty id",
			query:   "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := LookupCore(tc.query)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tc.expectGroup {
				// For group result we expect the merged group behavior
				// Check that we have a valid group result
				if _, ok := CoreGroups()[got.ID]; !ok {
					t.Fatalf("expected a group core, got %+v", got)
				}
			} else {
				// For system result, verify it's a known system
				if _, ok := Systems()[got.ID]; !ok {
					t.Fatalf("expected a system core, got %+v", got)
				}
			}
		})
	}
}

func TestHookNeoGeo(t *testing.T) {
	t.Parallel()

	fileTag := func(path string) string {
		return "\t<file delay=\"1\" type=\"f\" index=\"1\" path=\"../../../../.." + path + "\"/>\n"
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "zip romset gets file tag",
			path: "/media/fat/games/NEOGEO/mslug.zip",
			want: fileTag("/media/fat/games/NEOGEO/mslug.zip"),
		},
		{
			name: "uppercase zip romset gets file tag",
			path: "/media/fat/games/NEOGEO/MSLUG.ZIP",
			want: fileTag("/media/fat/games/NEOGEO/MSLUG.ZIP"),
		},
		{
			name: "extracted romset folder gets file tag",
			path: "/media/fat/games/NEOGEO/mslug",
			want: fileTag("/media/fat/games/NEOGEO/mslug"),
		},
		{
			name: "neo file falls through to the core slot",
			path: "/media/fat/games/NEOGEO/mslug.neo",
			want: "",
		},
		{
			name: "uppercase neo file falls through to the core slot",
			path: "/media/fat/games/NEOGEO/MSLUG.NEO",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := hookNeoGeo(nil, nil, nil, tt.path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHookFDSCopiesBiosOnlyForOwnSetNameFolder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	nesDir := filepath.Join(root, "NES")
	require.NoError(t, os.MkdirAll(nesDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(nesDir, "boot0.rom"), []byte("bios"), 0o600))

	cfg, err := config.NewConfig(t.TempDir(), config.Values{
		Launchers: config.Launchers{IndexRoot: []string{root}},
	})
	require.NoError(t, err)

	// Without same_dir, Main loads the BIOS from games/<set name>.
	_, err = hookFDS(cfg, misterRoots{}, &Core{ID: systemdefs.SystemFDS, SetName: "FDS"}, "")
	require.NoError(t, err)
	copied, err := os.ReadFile(filepath.Join(root, "FDS", "boot0.rom")) //nolint:gosec // test temp dir
	require.NoError(t, err)
	assert.Equal(t, []byte("bios"), copied)

	// With same_dir, Main stays in games/NES, so no folder is created.
	_, err = hookFDS(cfg, misterRoots{}, &Core{ID: systemdefs.SystemFDS, SetName: "RA_FDS", SetNameSameDir: true}, "")
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(root, "RA_FDS"))
}

// misterRoots lists root dirs the way the MiSTer platform does.
type misterRoots struct{}

func (misterRoots) RootDirs(cfg *config.Instance) []string {
	return misterconfig.RootDirs(cfg)
}

// staticRoots is a fixed root dir list.
type staticRoots []string

func (r staticRoots) RootDirs(*config.Instance) []string {
	return r
}

func TestHookFDSSearchesThePlatformRootDirs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	nesDir := filepath.Join(root, "NES")
	require.NoError(t, os.MkdirAll(nesDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(nesDir, "boot0.rom"), []byte("bios"), 0o600))

	_, err := RunSystemHook(nil, staticRoots{root}, &Core{ID: systemdefs.SystemFDS, SetName: "FDS"}, "")
	require.NoError(t, err)
	copied, err := os.ReadFile(filepath.Join(root, "FDS", "boot0.rom")) //nolint:gosec // test temp dir
	require.NoError(t, err)
	assert.Equal(t, []byte("bios"), copied)
}

// A core whose games folder is not named after it still finds its BIOS.
func TestCopySetnameBiosUsesTheCoreFolders(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dir := filepath.Join(root, "Famicom")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "boot0.rom"), []byte("bios"), 0o600))

	orig := &Core{ID: "NESCore", Folders: []string{"NES", "Famicom"}}
	err := copySetnameBios(nil, staticRoots{root}, orig, &Core{ID: "FDS", SetName: "FDS"}, "boot0.rom")
	require.NoError(t, err)
	copied, err := os.ReadFile(filepath.Join(root, "FDS", "boot0.rom")) //nolint:gosec // test temp dir
	require.NoError(t, err)
	assert.Equal(t, []byte("bios"), copied)
}

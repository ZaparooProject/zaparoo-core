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

package container_test

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func media(dbid int64, path string) database.Media {
	return database.Media{DBID: dbid, Path: path, ParentDir: container.ParentDir(path)}
}

func titledMedia(dbid, mediaTitleDBID int64, path string) database.Media {
	row := media(dbid, path)
	row.MediaTitleDBID = mediaTitleDBID
	return row
}

// A row whose Path came from filepath.Join carries the host separator. Before
// this, ParentDir searched only for "/", returned empty, and Resolve then found
// no container at all — folder artwork was dropped on Windows.
func TestParentDirAcceptsHostSeparators(t *testing.T) {
	t.Parallel()

	joined := filepath.Join(string(filepath.Separator), "games", "psx", "Cool Game", "Disc 1.cue")
	parent := container.ParentDir(joined)

	require.NotEmpty(t, parent, "a host-separated path must still yield a parent")
	assert.Equal(t, filepath.ToSlash(filepath.Dir(joined))+"/", parent)
	assert.NotContains(t, parent, "\\", "the parent must be reported forward-slashed")
}

func TestSelectLaunchMedia(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		rows  []database.Media
		want  int64
		found bool
	}{
		{
			name: "empty directory",
			rows: nil,
		},
		{
			name:  "lone file is its own target",
			rows:  []database.Media{media(1, "/roms/PSX/Game/Game.chd")},
			want:  1,
			found: true,
		},
		{
			name: "cue sheet with bin tracks",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Game.cue"),
				media(2, "/roms/PSX/Game/Game (Track 1).bin"),
				media(3, "/roms/PSX/Game/Game (Track 2).bin"),
			},
			want:  1,
			found: true,
		},
		{
			name: "m3u playlist with discs",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Game.m3u"),
				media(2, "/roms/PSX/Game/Game (Disc 1).chd"),
				media(3, "/roms/PSX/Game/Game (Disc 2).chd"),
			},
			want:  1,
			found: true,
		},
		{
			name: "m3u wins over cue",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Game.m3u"),
				media(2, "/roms/PSX/Game/Game (Disc 1).cue"),
				media(3, "/roms/PSX/Game/Game (Disc 1).bin"),
			},
			want:  1,
			found: true,
		},
		{
			name: "two cue sheets are ambiguous",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Disc 1.cue"),
				media(2, "/roms/PSX/Game/Disc 2.cue"),
				media(3, "/roms/PSX/Game/Disc 1.bin"),
			},
		},
		{
			name: "discs without a playlist or title are ambiguous",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Game (Disc 1).chd"),
				media(2, "/roms/PSX/Game/Game (Disc 2).chd"),
			},
		},
		{
			name: "shared title disc set chooses lowest path regardless of input order",
			rows: []database.Media{
				titledMedia(2, 10, "/roms/PSX/Game/Game (Disc 2).chd"),
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).chd"),
			},
			want:  1,
			found: true,
		},
		{
			name: "shared title disc set accepts case insensitive extensions",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).IMG"),
				titledMedia(2, 10, "/roms/PSX/Game/Game (Disc 2).PBP"),
			},
			want:  1,
			found: true,
		},
		{
			name: "disc images with different titles are ambiguous",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).chd"),
				titledMedia(2, 11, "/roms/PSX/Game/Game (Disc 2).chd"),
			},
		},
		{
			name: "same title non-disc files are ambiguous",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/NES/Hacks/Game Hack 1.nes"),
				titledMedia(2, 10, "/roms/NES/Hacks/Game Hack 2.nes"),
			},
		},
		{
			name: "unrelated file beside the cue is ambiguous",
			rows: []database.Media{
				media(1, "/roms/PSX/Game/Game.cue"),
				media(2, "/roms/PSX/Game/Bonus.chd"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := container.SelectLaunchMedia(tt.rows)
			if !tt.found {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.DBID)
		})
	}
}

func TestLaunchSelectorMultiDisc(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		rows      []database.Media
		want      int64
		multiDisc bool
	}{
		{
			name: "two cue sheets of one title are a multi-disc set",
			rows: []database.Media{
				titledMedia(2, 10, "/roms/PSX/Game/Game (Disc 2).cue"),
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).cue"),
			},
			want:      1,
			multiDisc: true,
		},
		{
			name: "lone disc is not a set",
			rows: []database.Media{titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).cue")},
			want: 1,
		},
		{
			name: "playlist stands in for its discs",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).chd"),
				titledMedia(2, 10, "/roms/PSX/Game/Game (Disc 2).chd"),
				titledMedia(3, 10, "/roms/PSX/Game/Game.m3u"),
			},
			want: 3,
		},
		{
			name: "cue sheet stands in for its tracks",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/PSX/Game/Game.bin"),
				titledMedia(2, 10, "/roms/PSX/Game/Game.cue"),
			},
			want: 2,
		},
		{
			name: "ambiguous set is not a multi-disc set",
			rows: []database.Media{
				titledMedia(1, 10, "/roms/PSX/Game/Game (Disc 1).chd"),
				titledMedia(2, 11, "/roms/PSX/Game/Other (Disc 2).chd"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var sel container.LaunchSelector
			for i := range tt.rows {
				sel.Add(&tt.rows[i])
			}
			got := sel.Result()
			if tt.want == 0 {
				assert.Nil(t, got)
			} else {
				require.NotNil(t, got)
				assert.Equal(t, tt.want, got.DBID)
			}
			assert.Equal(t, tt.multiDisc, sel.MultiDisc())
		})
	}
}

func TestIndexResolvesDiscFolder(t *testing.T) {
	t.Parallel()

	idx := container.NewIndex([]database.Media{
		media(1, "/roms/PSX/Cool Game/Cool Game.cue"),
		media(2, "/roms/PSX/Cool Game/Cool Game.bin"),
		media(3, "/roms/PSX/Other.chd"),
	})

	got := idx.Resolve("/roms/PSX/Cool Game")
	require.NotNil(t, got)
	assert.Equal(t, int64(1), got.DBID)

	assert.Equal(t, got.DBID, idx.Resolve("/roms/PSX/Cool Game/").DBID,
		"a trailing slash must not change the result")
}

func TestIndexRejectsDirectoriesWithNestedMedia(t *testing.T) {
	t.Parallel()

	idx := container.NewIndex([]database.Media{
		media(1, "/roms/PSX/Collection/Cool Game/Cool Game.cue"),
		media(2, "/roms/PSX/Collection/Cool Game/Cool Game.bin"),
	})

	assert.Nil(t, idx.Resolve("/roms/PSX/Collection"),
		"a directory whose media lives in subdirectories is not a container")
	assert.True(t, idx.HasMedia("/roms/PSX/Collection"))

	got := idx.Resolve("/roms/PSX/Collection/Cool Game")
	require.NotNil(t, got)
	assert.Equal(t, int64(1), got.DBID)
}

func TestIndexSkipsMissingMedia(t *testing.T) {
	t.Parallel()

	missing := media(2, "/roms/PSX/Cool Game/Cool Game.bin")
	missing.IsMissing = true
	idx := container.NewIndex([]database.Media{
		media(1, "/roms/PSX/Cool Game/Cool Game.cue"),
		missing,
	})

	got := idx.Resolve("/roms/PSX/Cool Game")
	require.NotNil(t, got)
	assert.Equal(t, int64(1), got.DBID)
}

func TestIndexUnknownDirectory(t *testing.T) {
	t.Parallel()

	idx := container.NewIndex([]database.Media{media(1, "/roms/PSX/Other.chd")})

	assert.Nil(t, idx.Resolve("/roms/PSX/Nothing Here"))
	assert.False(t, idx.HasMedia("/roms/PSX/Nothing Here"))
	assert.Nil(t, idx.Resolve(""))
}

func TestIndexIgnoresVirtualSchemeRoots(t *testing.T) {
	t.Parallel()

	idx := container.NewIndex([]database.Media{
		media(1, "steam://run/12345"),
		media(2, "steam://run/67890"),
	})

	assert.Nil(t, idx.Resolve("steam://"), "a scheme root holding two entries is ambiguous")
	assert.True(t, idx.HasMedia("steam://"))
}

func TestParentDir(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/roms/PSX/", container.ParentDir("/roms/PSX/Game.chd"))
	assert.Equal(t, "steam://", container.ParentDir("steam://run/12345"))
	assert.Empty(t, container.ParentDir("Game.chd"))
}

// A source root path has real nested folders, unlike every other virtual
// scheme, so it gets a real hierarchical parent instead of collapsing to the
// bare scheme the way android:// (exactly one level, package:variant/Name)
// must keep doing: browseVirtual's flat BrowseFiles(ParentDir="android://")
// query depends on every app sharing that one exact parent.
func TestParentDirSourceRootsAreHierarchicalButOtherVirtualSchemesStayFlat(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "source://abc123/NES/sub/", container.ParentDir("source://abc123/NES/sub/game.nes"),
		"a nested source file gets its real parent directory")
	assert.Equal(t, "source://abc123/", container.ParentDir("source://abc123/game.nes"),
		"a root-level source file's parent is the root itself")
	assert.Equal(t, "source://", container.ParentDir("source://abc123"),
		"a bare source root (no segments) collapses to the scheme, same as any other virtual root")
	assert.Equal(t, "android://", container.ParentDir("android://com.example.game:variant/Name"),
		"android app paths stay flat: every app must share one exact parent for browseVirtual's flat listing")
	assert.Equal(t, "scummvm://", container.ParentDir("scummvm://monkey/Monkey%20Island"),
		"scummvm paths stay flat too")
}

func TestMediaExt(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ".cue", container.MediaExt("/roms/PSX/Game.CUE"))
	assert.Empty(t, container.MediaExt("/roms/PSX/Game"))
	assert.Empty(t, container.MediaExt("/roms/my.dir/Game"))
}

func TestMayHaveContainerTarget(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"/roms/PSX/Game/Game (Track 01).bin",
		"/roms/PSX/Game/Game (Track 01).WAV",
		"/roms/PSX/Game/Game.mp3",
		"/roms/PSX/Game/Game.ogg",
		"/roms/PSX/Game/Game.flac",
		"/roms/PSX/Game/Game.ape",
		"/roms/PSX/Game/Game.cue",
		"/roms/PSX/Game/Game (Disc 1).chd",
		"/roms/PSX/Game/Game.iso",
		"/roms/PSX/Game/Game.img",
		"/roms/PSX/Game/Game.pbp",
	} {
		assert.True(t, container.MayHaveContainerTarget(path), path)
	}

	for _, path := range []string{
		"/roms/NES/Mario.nes",
		"/roms/SNES/Mario.sfc",
		"/roms/Genesis/Sonic.md",
		"/roms/Arcade/game.zip",
		"/roms/PSX/Game",
		// A playlist is already a launch target, so promoting one could only
		// ever return itself.
		"/roms/PSX/Game/Game.m3u",
	} {
		assert.False(t, container.MayHaveContainerTarget(path), path)
	}
}

func TestContainerTargetExtsMatchesMayHaveContainerTarget(t *testing.T) {
	t.Parallel()

	listed := make(map[string]struct{})
	for _, ext := range container.ContainerTargetExts() {
		listed[ext] = struct{}{}
		assert.True(t, container.MayHaveContainerTarget("/roms/PSX/Game/Game"+ext), ext)
	}
	// Every extension the rules accept must be listed, or a count that tests
	// paths in SQL would miss a file a container can stand in for.
	for _, ext := range []string{
		".bin", ".wav", ".mp3", ".ogg", ".flac", ".ape", ".cue", ".chd", ".iso", ".img", ".pbp",
		".m3u", ".nes", ".zip", ".mra", ".txt", ".7z", ".gdi", ".cdi", ".ccd", ".sub",
	} {
		_, ok := listed[ext]
		assert.Equal(t, container.MayHaveContainerTarget("/roms/PSX/Game/Game"+ext), ok, ext)
	}
}

// Once Decided says no launch target is possible, adding rows must never
// produce one, and it must never be said of rows that still have one.
func TestLaunchSelectorDecidedIsFinal(t *testing.T) {
	t.Parallel()

	exts := []string{".m3u", ".cue", ".bin", ".chd", ".iso", ".d64", ".img", ".zip"}
	rng := rand.New(rand.NewPCG(7, 7)) //nolint:gosec // test data
	for range 20_000 {
		var sel container.LaunchSelector
		decided := false
		for i := range 1 + rng.IntN(8) {
			title := int64(1 + rng.IntN(2))
			path := fmt.Sprintf("/roms/X/Game/f%d%s", i, exts[rng.IntN(len(exts))])
			row := titledMedia(int64(i+1), title, path)
			sel.Add(&row)
			if decided {
				require.Nil(t, sel.Result(), "a decided directory found a target after more rows")
			}
			if sel.Decided() {
				require.Nil(t, sel.Result(), "decided while a target is still chosen")
				decided = true
			}
		}
	}
}

func TestNamedAfterMedia(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		dir       string
		file      string
		titleSlug string
		mediaType slugs.MediaType
		want      bool
	}{
		{name: "same name", dir: "Game", file: "Game.cue", want: true},
		{name: "case differs", dir: "GAME", file: "game.chd", want: true},
		{name: "folder has tags", dir: "Game (USA) (Rev 1)", file: "Game.chd", want: true},
		{name: "file has tags", dir: "Game", file: "Game (Japan) [!].chd", want: true},
		{name: "regions differ", dir: "Game (USA)", file: "Game (Europe).chd", want: true},
		{name: "disc number", dir: "Game (USA)", file: "Game (USA) (Disc 1).chd", want: true},
		{name: "trailing article", dir: "Legend of Zelda, The", file: "The Legend of Zelda.nes", want: true},
		{name: "punctuation differs", dir: "Samurai Spirits Zero", file: "Samurai Spirits - Zero.cue", want: true},
		{name: "dot in the name", dir: "Game 1.20 (USA)", file: "Game 1.20.chd", want: true},
		{name: "numbered folder", dir: "01 - Game", file: "Game.chd", want: true},
		{name: "folder has the extension", dir: "Game (USA).cue", file: "Game.CUE", want: true},
		{name: "number is the title", dir: "1942", file: "1942 (Japan).nes", want: true},
		{name: "non-Latin", dir: "ドラゴンクエスト", file: "ドラゴンクエスト (Japan).nes", want: true},
		{name: "whole name in brackets", dir: "[Game]", file: "[Game].nes", want: true},
		{name: "catalog title, file names match", dir: "dkong", file: "dkong.zip", titleSlug: "donkeykong", want: true},
		{
			name: "catalog title, folder has the title", dir: "Beneath a Steel Sky", file: "sky.scummvm",
			titleSlug: slugs.Slugify(slugs.MediaTypeGame, "Beneath a Steel Sky"), want: true,
		},
		{
			name: "movie release", dir: "The Matrix (1999)", file: "The Matrix (1999).mkv",
			mediaType: slugs.MediaTypeMovie, want: true,
		},

		{name: "bracketed genre", dir: "[Quiz]", file: "Quiz King of Fighters.cue"},
		{name: "bracketed genre, empty title slug", dir: "[Quiz]", file: "[Other].cue"},
		{name: "plain genre", dir: "RPG", file: "Shinsetsu Samurai Spirits.chd"},
		{name: "genre starts the title", dir: "Quiz", file: "Quiz King of Fighters.chd"},
		{name: "letter range", dir: "A-F", file: "Alpha Mission.chd"},
		{name: "abbreviation", dir: "FF7", file: "Final Fantasy VII.chd"},
		{name: "sequel", dir: "Game", file: "Game 2.chd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mediaType := tt.mediaType
			if mediaType == "" {
				mediaType = slugs.MediaTypeGame
			}
			dir := "/media/fat/games/NeoGeo-CD/" + tt.dir + "/"
			got := container.NamedAfterMedia(dir, dir+tt.file, tt.titleSlug, mediaType)
			assert.Equal(t, tt.want, got)
		})
	}

	assert.False(t, container.NamedAfterMedia("", "", "", slugs.MediaTypeGame))
}

// A source path escapes each segment, so its names are compared decoded. In a
// filesystem path the same characters are part of the name.
func TestNamedAfterMediaDecodesSourcePaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dir  string
		file string
		want bool
	}{
		{name: "source, tags differ", dir: "source://sd/My%20Game/", file: "My%20Game%20%28USA%29.sfc", want: true},
		{name: "source, bracketed genre", dir: "source://sd/%5BQuiz%5D/", file: "Quiz%20King.cue"},
		{name: "source, broken escape", dir: "source://sd/100%/", file: "100%.sfc", want: true},
		{name: "filesystem, literal escape", dir: "/games/SNES/Super%20Mario/", file: "Super Mario.sfc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := container.NamedAfterMedia(tt.dir, tt.dir+tt.file, "", slugs.MediaTypeGame)
			assert.Equal(t, tt.want, got)
		})
	}
}

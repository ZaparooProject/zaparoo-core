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

package zapscript

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// listingCountFs counts the directories opened for listing.
type listingCountFs struct {
	afero.Fs
	opened map[string]int
	mu     syncutil.Mutex
}

func (f *listingCountFs) Open(name string) (afero.File, error) {
	f.mu.Lock()
	f.opened[name]++
	f.mu.Unlock()
	return f.Fs.Open(name) //nolint:wrapcheck // test double passes the error through
}

func (f *listingCountFs) LstatIfPossible(name string) (info os.FileInfo, lstatCalled bool, err error) {
	return f.Fs.(afero.Lstater).LstatIfPossible(name) //nolint:wrapcheck,forcetypeassert // test double over MemMapFs
}

// A component spelled as it is on disk is found without reading its
// directory; only the directory holding a misspelled component is read.
func TestFindPathCaseInsensitive_ListsOnlyWhereCaseDiffers(t *testing.T) {
	t.Parallel()
	root := launchTestAbsPath("media")
	games := filepath.Join(root, "fat", "games", "NES")
	mem := afero.NewMemMapFs()
	require.NoError(t, mem.MkdirAll(games, 0o750))
	require.NoError(t, afero.WriteFile(mem, filepath.Join(games, "Game.nes"), nil, 0o600))
	fs := &listingCountFs{Fs: mem, opened: map[string]int{}}

	found, err := findPathCaseInsensitive(fs, filepath.Join(root, "fat", "games", "NES", "game.NES"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(games, "Game.nes"), found)
	assert.Equal(t, map[string]int{games: 1}, fs.opened)
}

// An entry spelled exactly as asked wins over others that differ only in
// case, so a folder with a near twin is not ambiguous.
func TestFindPathCaseInsensitive_ExactComponentWinsOverFoldMatches(t *testing.T) {
	t.Parallel()
	root := launchTestAbsPath("games")
	fs := afero.NewMemMapFs()
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "nes"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "NES"), 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(root, "NES", "Game.nes"), nil, 0o600))

	found, err := findPathCaseInsensitive(fs, filepath.Join(root, "NES", "game.nes"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "NES", "Game.nes"), found)
}

// Several entries that match only by case are reported, in name order.
func TestFindPathCaseInsensitive_AmbiguousMatchesNamedInOrder(t *testing.T) {
	t.Parallel()
	root := launchTestAbsPath("games")
	fs := afero.NewMemMapFs()
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "NeoGeo"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "NEOGEO"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "neoGeo"), 0o750))

	_, err := findPathCaseInsensitive(fs, filepath.Join(root, "neogeo", "game.zip"))
	require.ErrorIs(t, err, errAmbiguousPath)
	assert.Contains(t, err.Error(), "matches NEOGEO, NeoGeo, neoGeo")
}

// A link is not walked through, spelled as on disk or not, the way a
// directory listing reports it: the path is taken to run on past a file.
func TestFindPathCaseInsensitive_DoesNotFollowLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "real")
	require.NoError(t, os.MkdirAll(target, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(target, "Game.nes"), nil, 0o600))
	if err := os.Symlink(target, filepath.Join(root, "Link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	fs := afero.NewOsFs()

	for _, spelled := range []string{"Link", "link"} {
		found, err := findPathCaseInsensitive(fs, filepath.Join(root, spelled, "game.nes"))
		require.ErrorIs(t, err, os.ErrNotExist, spelled)
		assert.Equal(t, filepath.Join(root, "Link", "game.nes"), found, spelled)
	}
}

// A <system>/<title> card is looked for as a file under the games folders and
// again under its system's folders before it is taken as a title. The second
// pass asks about the same paths, and one launch reads each directory once.
func TestCmdLaunch_TitleLookupReadsEachDirectoryOnce(t *testing.T) {
	t.Parallel()
	root := launchTestAbsPath("games")
	game := filepath.Join(root, "NES", "Super Mario Bros (USA).nes")
	mem := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(mem, game, nil, 0o600))
	fs := &listingCountFs{Fs: mem, opened: map[string]int{}}

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "nes", SystemID: "NES", Folders: []string{"NES"}, Extensions: []string{".nes"}},
	})
	mockPlatform.On("RootDirs", cfg).Return([]string{root})
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: launchTestAbsPath("data")}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, game, mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("GetCachedSlugResolutionMedia", mock.Anything, "NES", "supermariobrothers", mock.Anything).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
	mockMediaDB.On("SearchMediaBySlug", mock.Anything, "NES", "supermariobrothers", mock.Anything).
		Return([]database.SearchResultWithCursor{{Path: game, SystemID: "NES", Name: "Super Mario Bros"}}, nil)
	mockMediaDB.On("SetCachedSlugResolution",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	env := platforms.CmdEnv{
		Cmd:      zapscript.Command{Name: "launch", Args: []string{"NES/Super Mario Bros"}},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}
	_, err := cmdLaunchWithFS(fs, mockPlatform, env)
	require.NoError(t, err)

	for dir, n := range fs.opened {
		assert.Equal(t, 1, n, "%s read more than once", dir)
	}
	assert.Equal(t, 1, fs.opened[filepath.Join(root, "NES")], "the system folder is read to rule out a file")
	mockPlatform.AssertExpectations(t)
}

// caseFoldFs looks names up without regard to case, as exFAT does, over a
// case-sensitive filesystem holding them as written.
type caseFoldFs struct {
	*listingCountFs
}

func (f caseFoldFs) resolve(name string) string {
	clean := filepath.Clean(name)
	vol := filepath.VolumeName(clean)
	parts := strings.Split(strings.TrimPrefix(clean, vol), string(filepath.Separator))
	current := vol + string(filepath.Separator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		next := filepath.Join(current, part)
		if names, err := listDirNames(f.Fs, current); err == nil {
			for _, n := range names {
				if strings.EqualFold(n, part) {
					next = filepath.Join(current, n)
					break
				}
			}
		}
		current = next
	}
	return current
}

func (f caseFoldFs) Open(name string) (afero.File, error) {
	return f.listingCountFs.Open(f.resolve(name))
}

func (f caseFoldFs) Stat(name string) (os.FileInfo, error) {
	return f.Fs.Stat(f.resolve(name)) //nolint:wrapcheck // test double passes the error through
}

func (f caseFoldFs) LstatIfPossible(name string) (info os.FileInfo, lstatCalled bool, err error) {
	return f.listingCountFs.LstatIfPossible(f.resolve(name))
}

// withFoldingFilesystem treats any two directories with the same name, case
// aside, as one directory on one filesystem, as they are on exFAT. Tests
// using it must not run in parallel.
func withFoldingFilesystem(t *testing.T) {
	t.Helper()
	original := sameDirOnOneFilesystem
	sameDirOnOneFilesystem = func(dir, swapped, _ os.FileInfo) bool {
		return strings.EqualFold(dir.Name(), swapped.Name())
	}
	t.Cleanup(func() { sameDirOnOneFilesystem = original })
}

// On a filesystem that looks names up without regard to case, a missing
// entry is missing under every spelling, so its folder of games is not read
// to look for another one.
func TestFindPathCaseInsensitive_DoesNotListFoldingDirectories(t *testing.T) {
	withFoldingFilesystem(t)
	root := launchTestAbsPath("media")
	games := filepath.Join(root, "fat", "games", "NES")
	mem := afero.NewMemMapFs()
	require.NoError(t, mem.MkdirAll(games, 0o750))
	require.NoError(t, afero.WriteFile(mem, filepath.Join(games, "Game.nes"), nil, 0o600))
	counting := &listingCountFs{Fs: mem, opened: map[string]int{}}
	fs := caseFoldFs{listingCountFs: counting}

	_, err := findPathCaseInsensitive(fs, filepath.Join(games, "Super Mario Bros"))
	require.ErrorIs(t, err, os.ErrNotExist)

	found, err := findPathCaseInsensitive(fs, filepath.Join(root, "FAT", "games", "nes", "game.NES"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "FAT", "games", "nes", "game.NES"), found,
		"found as asked, as the first stat finds it")

	assert.Zero(t, counting.opened[games], "a folding folder was read")
}

// A directory whose case-swapped name is some other directory is not taken
// for a folding one, and is read to find an entry spelled differently.
func TestFindPathCaseInsensitive_ListsWhenSwappedNameIsAnotherDirectory(t *testing.T) {
	withFoldingFilesystem(t)
	sameDirOnOneFilesystem = func(_, _, _ os.FileInfo) bool { return false }
	root := launchTestAbsPath("games")
	mem := afero.NewMemMapFs()
	require.NoError(t, mem.MkdirAll(filepath.Join(root, "NES"), 0o750))
	require.NoError(t, mem.MkdirAll(filepath.Join(root, "nes"), 0o750))
	require.NoError(t, afero.WriteFile(mem, filepath.Join(root, "NES", "Game.nes"), nil, 0o600))
	fs := &listingCountFs{Fs: mem, opened: map[string]int{}}

	found, err := findPathCaseInsensitive(fs, filepath.Join(root, "NES", "game.nes"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "NES", "Game.nes"), found)
}

// Two paths on one filesystem are on the same device; a file and the
// directory holding it are.
func TestSameDevice(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	dirInfo, err := os.Lstat(dir)
	require.NoError(t, err)
	fileInfo, err := os.Lstat(file)
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		assert.False(t, sameDevice(dirInfo, fileInfo), "never claimed where it cannot be told")
		return
	}
	assert.True(t, sameDevice(dirInfo, fileInfo))
}

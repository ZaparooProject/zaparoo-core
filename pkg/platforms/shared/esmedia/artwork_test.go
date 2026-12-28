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

package esmedia

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtworkFallbackNames_RootFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gamePath := filepath.Join(root, "Game.nes")

	assert.Equal(t, []string{
		"Game.png",
		"Game.jpg",
		"Game.jpeg",
		"Game.webp",
	}, ArtworkFallbackNames(gamePath, root))
}

func TestArtworkFallbackNames_NestedFileMirrorsThenFlat(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	gamePath := filepath.Join(root, "Subdir", "Game.nes")

	assert.Equal(t, []string{
		filepath.Join("Subdir", "Game.png"),
		filepath.Join("Subdir", "Game.jpg"),
		filepath.Join("Subdir", "Game.jpeg"),
		filepath.Join("Subdir", "Game.webp"),
		"Game.png",
		"Game.jpg",
		"Game.jpeg",
		"Game.webp",
	}, ArtworkFallbackNames(gamePath, root))
}

func TestArtworkFallbackNames_RejectsEscapedPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "Other", "Game.nes")

	assert.Nil(t, ArtworkFallbackNames(outside, root))
}

func TestFallbackArtworkNames(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"Game.png", "Game.jpg", "Game.jpeg", "Game.webp"}, FallbackArtworkNames("Game"))
	assert.Nil(t, FallbackArtworkNames(""))
	assert.Nil(t, FallbackArtworkNames("."))
}

func TestStatMediaDirsFS(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("roms", "nes")
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "boxart"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "screenshots"), 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(root, "media", "file.txt"), []byte("x"), 0o600))

	dirs := StatMediaDirsFS(fs, root)
	assert.Equal(t, filepath.Join(root, "media", "boxart"), dirs["boxart"])
	assert.Equal(t, filepath.Join(root, "media", "screenshots"), dirs["screenshots"])
	assert.NotContains(t, dirs, "file.txt")
}

func TestFindFileFS_UsesCandidateAndNameOrder(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("roms", "nes")
	boxartDir := filepath.Join(root, "media", "boxart")
	coverDir := filepath.Join(root, "media", "covers")
	require.NoError(t, fs.MkdirAll(boxartDir, 0o750))
	require.NoError(t, fs.MkdirAll(coverDir, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(boxartDir, "Game.jpg"), []byte("jpg"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(coverDir, "Game.png"), []byte("png"), 0o600))

	file := FindFileFS(
		fs,
		[]string{"Game.png", "Game.jpg"},
		[]string{"boxart", "covers"},
		map[string]string{"boxart": boxartDir, "covers": coverDir},
	)

	require.NotNil(t, file)
	assert.Equal(t, filepath.ToSlash(filepath.Join(boxartDir, "Game.jpg")), file.Path)
	assert.Equal(t, "image/jpeg", file.ContentType)
}

func TestFindFileFS_NotFound(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("roms", "nes")
	boxartDir := filepath.Join(root, "media", "boxart")
	require.NoError(t, fs.MkdirAll(boxartDir, 0o750))

	file := FindFileFS(fs, []string{"Missing.png"}, []string{"boxart"}, map[string]string{"boxart": boxartDir})

	assert.Nil(t, file)
}

func TestFindFileFS_RejectsTraversalNames(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	dir := filepath.Join("roms", "nes", "media", "boxart")
	require.NoError(t, fs.MkdirAll(dir, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dir, "Game.png"), []byte("png"), 0o600))

	file := FindFileFS(fs, []string{filepath.Join("..", "Game.png"), "Game.png"}, []string{"boxart"}, map[string]string{
		"boxart": dir,
	})

	require.NotNil(t, file)
	assert.Equal(t, filepath.ToSlash(filepath.Join(dir, "Game.png")), file.Path)
}

func TestFindFileAcrossRootsFS_FirstRootInOrderWins(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	rootA := filepath.Join("media", "usb0", "nes")
	rootB := filepath.Join("media", "fat", "nes")
	boxartA := filepath.Join(rootA, "media", "boxart")
	boxartB := filepath.Join(rootB, "media", "boxart")
	require.NoError(t, fs.MkdirAll(boxartA, 0o750))
	require.NoError(t, fs.MkdirAll(boxartB, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(boxartA, "Game.png"), []byte("a"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(boxartB, "Game.png"), []byte("b"), 0o600))

	file := FindFileAcrossRootsFS(
		fs,
		[]string{"Game.png"},
		[]string{"boxart"},
		[]map[string]string{
			{"boxart": boxartA},
			{"boxart": boxartB},
		},
	)

	require.NotNil(t, file)
	assert.Equal(t, filepath.ToSlash(filepath.Join(boxartA, "Game.png")), file.Path)
}

func TestFindFileAcrossRootsFS_FallsThroughToLaterRoot(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	romRoot := filepath.Join("media", "fat", "cifs", "nes")
	artRoot := filepath.Join("media", "fat", "nes")
	boxartArt := filepath.Join(artRoot, "media", "boxart")
	require.NoError(t, fs.MkdirAll(filepath.Join(romRoot, "media"), 0o750))
	require.NoError(t, fs.MkdirAll(boxartArt, 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(boxartArt, "Game.png"), []byte("art"), 0o600))

	file := FindFileAcrossRootsFS(
		fs,
		[]string{"Game.png"},
		[]string{"boxart"},
		[]map[string]string{
			StatMediaDirsFS(fs, romRoot),
			StatMediaDirsFS(fs, artRoot),
		},
	)

	require.NotNil(t, file)
	assert.Equal(t, filepath.ToSlash(filepath.Join(boxartArt, "Game.png")), file.Path)
}

func TestFindFileAcrossRootsFS_NotFound(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	boxart := filepath.Join("media", "fat", "nes", "media", "boxart")
	require.NoError(t, fs.MkdirAll(boxart, 0o750))

	file := FindFileAcrossRootsFS(
		fs,
		[]string{"Missing.png"},
		[]string{"boxart"},
		[]map[string]string{{"boxart": boxart}},
	)

	assert.Nil(t, file)
}

func TestResolvePath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	resolved := ResolvePath(filepath.Join("Subdir", "Game.nes"), root)
	assert.Equal(t, filepath.Join(root, "Subdir", "Game.nes"), resolved)

	escaped := ResolvePath(filepath.Join("..", "Other", "Game.nes"), root)
	assert.Empty(t, escaped)
}

func TestResolvePathAbs_Empty(t *testing.T) {
	t.Parallel()

	resolved, ok := ResolvePathAbs("", t.TempDir())
	assert.False(t, ok)
	assert.Empty(t, resolved)
}

func TestResolvePathAbs_Absolute(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "Assets", "Game.png")
	resolved, ok := ResolvePathAbs(path, t.TempDir())
	require.True(t, ok)
	assert.Equal(t, path, resolved)
}

func TestResolvePathAbs_Home(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	resolved, ok := ResolvePathAbs(filepath.Join("~", "Assets", "Game.png"), t.TempDir())
	require.True(t, ok)
	assert.Equal(t, filepath.Join(home, "Assets", "Game.png"), resolved)
}

func TestResolvePathAbs_HomeBackslash(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	resolved, ok := ResolvePathAbs(`~\Assets\Game.png`, t.TempDir())
	require.True(t, ok)
	expected := filepath.Clean(home + string(filepath.Separator) + `Assets\Game.png`)
	assert.Equal(t, expected, resolved)
	assert.True(t, IsHomeRelativePath(`~\Assets\Game.png`))
}

func TestResolvePath_HomeBackslashInsideRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	resolved := ResolvePath(`~\games\mario.nes`, home)
	expected := filepath.Clean(home + string(filepath.Separator) + `games\mario.nes`)
	assert.Equal(t, expected, resolved)
}

func TestPathWithinRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	assert.True(t, PathWithinRoot(filepath.Join(root, "Subdir", "Game.nes"), root))
	assert.False(t, PathWithinRoot(filepath.Join(filepath.Dir(root), "Other", "Game.nes"), root))
}

func TestMimeFromExt(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"Game.PNG":      "image/png",
		"Game.jpeg":     "image/jpeg",
		"Animation.gif": "image/gif",
		"Game.webp":     "image/webp",
		"Video.mp4":     "video/mp4",
		"Video.mkv":     "video/x-matroska",
		"Video.avi":     "video/avi",
		"Manual.pdf":    "application/pdf",
		"Song.mp3":      "audio/mpeg",
		"Song.m4a":      "audio/mp4",
		"Book.m4b":      "audio/mp4",
		"Video.mpg":     "video/mpeg",
		"Video.mpeg":    "video/mpeg",
		"Video.m4v":     "video/mp4",
		"Game.unknown":  "application/octet-stream",
	}
	for path, want := range cases {
		assert.Equal(t, want, MimeFromExt(path), path)
	}
}

func TestArtworkDirCandidates_ContainsExpectedESDirs(t *testing.T) {
	t.Parallel()

	assert.Contains(t, ArtworkDirCandidates[string(tags.TagPropertyImageBoxart)], "covers")
	assert.Contains(t, ArtworkDirCandidates[string(tags.TagPropertyImageBoxart3D)], "3dboxes")
	assert.Contains(t, ArtworkDirCandidates[string(tags.TagPropertyImageScreenshot)], "screenshots")
	assert.Contains(t, ArtworkDirCandidates[string(tags.TagPropertyImageTitleshot)], "titlescreens")
}

func TestDirectoryArtworkFallbackNames_MirrorsThenFallsBackFlat(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := DirectoryArtworkFallbackNames(filepath.Join(root, "RPGs", "Cool Game"), root)

	require.NotEmpty(t, names)
	assert.Equal(t, filepath.Join("RPGs", "Cool Game.png"), names[0])
	assert.Contains(t, names, "Cool Game.png")
	assert.Empty(t, DirectoryArtworkFallbackNames(root, root), "system root is not its own child directory")
}

func TestDirectoryArtworkFallbackNames_StripsAdditionalDiscExtensions(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, ext := range []string{".img", ".pbp"} {
		names := DirectoryArtworkFallbackNames(filepath.Join(root, "Cool Game"+ext), root)
		assert.Contains(t, names, "Cool Game"+ext+".png")
		assert.Contains(t, names, "Cool Game.png")
	}
}

func TestContainerArtworkFallbackNames_FlatDiscFolder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := ContainerArtworkFallbackNames(filepath.Join(root, "Cool Game", "Disc 1.cue"), root)

	assert.Contains(t, names, "Cool Game.png")
	assert.Contains(t, names, "Cool Game.jpg")
	assert.NotContains(t, names, "Disc 1.png", "the file's own names are not this helper's job")
}

// ES-DE names a disc folder with a ROM extension so it reads as one game, and
// stores its art under the extensionless stem.
func TestContainerArtworkFallbackNames_StripsFolderExtension(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := ContainerArtworkFallbackNames(filepath.Join(root, "Cool Game.cue", "Disc 1.cue"), root)

	assert.Contains(t, names, "Cool Game.png")
	require.Contains(t, names, "Cool Game.cue.png",
		"a folder name may legitimately contain a dot, so the raw name is offered too")
	assert.Less(t, slices.Index(names, "Cool Game.cue.png"), slices.Index(names, "Cool Game.png"),
		"the folder's own name must be tried before the stripped stem")
}

// EmulationStation names a ScummVM game folder with a .scummvm extension and
// stores its art under the extensionless stem.
func TestDirectoryArtworkFallbackNames_StripsScummVMExtension(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := DirectoryArtworkFallbackNames(filepath.Join(root, "Day of the Tentacle (CD).scummvm"), root)

	require.Contains(t, names, "Day of the Tentacle (CD).png")
	assert.Less(t, slices.Index(names, "Day of the Tentacle (CD).scummvm.png"),
		slices.Index(names, "Day of the Tentacle (CD).png"),
		"the folder's own name must be tried before the stripped stem")
}

// A dot in a folder name is usually part of the name, not an extension. Only a
// disc extension is stripped, or "Sonic 3.0" collects "Sonic 3"'s artwork.
func TestContainerArtworkFallbackNames_KeepsNonDiscFolderSuffixes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	names := ContainerArtworkFallbackNames(filepath.Join(root, "Sonic 3.0", "Disc 1.cue"), root)
	assert.Contains(t, names, "Sonic 3.0.png")
	assert.NotContains(t, names, "Sonic 3.png",
		"a version number is not an extension and must not match another game's art")

	names = ContainerArtworkFallbackNames(filepath.Join(root, "Mr. Do!", "Game.chd"), root)
	assert.Contains(t, names, "Mr. Do!.png")
	assert.NotContains(t, names, "Mr.png")

	names = ContainerArtworkFallbackNames(filepath.Join(root, "W.I.P", "Game.chd"), root)
	assert.Contains(t, names, "W.I.P.png")
	assert.NotContains(t, names, "W.I.png")
}

func TestContainerArtworkFallbackNames_MirrorsNestedPathFirst(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := ContainerArtworkFallbackNames(filepath.Join(root, "RPGs", "Cool Game", "Disc 1.cue"), root)

	require.NotEmpty(t, names)
	assert.Equal(t, filepath.Join("RPGs", "Cool Game.png"), names[0])
	assert.Contains(t, names, "Cool Game.png")
}

func TestContainerArtworkFallbackNames_IgnoresFilesAtTheRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	assert.Empty(t, ContainerArtworkFallbackNames(filepath.Join(root, "Game.chd"), root))
	assert.Empty(t, ContainerArtworkFallbackNames("", root))
	assert.Empty(t, ContainerArtworkFallbackNames(
		filepath.Join(filepath.Dir(root), "Other", "Game.chd"), root))
}

func TestFindFileIn_ListsEachDirectoryOnceAndKeepsTheFilesystemsAnswer(t *testing.T) {
	t.Parallel()
	base := afero.NewMemMapFs()
	media := filepath.Join("roms", "media")
	boxart := filepath.Join(media, "boxart")
	require.NoError(t, base.MkdirAll(filepath.Join(boxart, "RPGs"), 0o750))
	require.NoError(t, afero.WriteFile(base, filepath.Join(boxart, "Mario.png"), []byte("x"), 0o600))
	require.NoError(t, afero.WriteFile(base, filepath.Join(boxart, "RPGs", "Zelda.jpg"), []byte("x"), 0o600))
	fs := &countingFs{Fs: base}
	names := NewDirNames(fs)
	dirs := map[string]string{"boxart": boxart}
	candidates := []string{"boxart", "covers"}

	found := FindFileIn(fs, names, []string{"Mario.jpg", "Mario.png"}, candidates, dirs)
	require.NotNil(t, found)
	assert.Equal(t, filepath.ToSlash(filepath.Join(boxart, "Mario.png")), found.Path)
	assert.Equal(t, 1, fs.stats, "only the name the listing holds is confirmed")

	// A hundred misses in a listed directory cost no stat at all.
	fs.stats = 0
	for range 100 {
		assert.Nil(t, FindFileIn(fs, names, []string{"Missing.png", "Missing.jpg"}, candidates, dirs))
	}
	assert.Zero(t, fs.stats)
	assert.Equal(t, 1, fs.lists)

	// A mirrored subdirectory is listed on first use, and one that does not
	// exist rules everything in it out.
	nested := FindFileIn(fs, names, []string{filepath.Join("RPGs", "Zelda.jpg")}, candidates, dirs)
	require.NotNil(t, nested)
	assert.Nil(t, FindFileIn(fs, names, []string{filepath.Join("Absent", "Zelda.jpg")}, candidates, dirs))
	assert.Equal(t, 3, fs.lists)

	// A name that differs only in case is left for the filesystem to decide.
	fs.stats = 0
	assert.Nil(t, FindFileIn(fs, names, []string{"mario.png"}, candidates, dirs))
	assert.Equal(t, 1, fs.stats)

	// Without a cache the search is the plain one.
	plain := FindFileFS(fs, []string{"Mario.png"}, candidates, dirs)
	require.NotNil(t, plain)
	assert.Equal(t, found.Path, plain.Path)
}

// Names prepared once find what FindFileIn finds, for every candidate list
// they are searched in, mixed case and nested names included.
func TestFindPreparedIn_MatchesFindFileIn(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	media := filepath.Join("roms", "media")
	for _, file := range []string{
		filepath.Join("boxart", "Mario.png"), filepath.Join("snaps", "RPGs", "Zelda.JPG"),
		filepath.Join("wheel", "mario.png"),
	} {
		require.NoError(t, fs.MkdirAll(filepath.Dir(filepath.Join(media, file)), 0o750))
		require.NoError(t, afero.WriteFile(fs, filepath.Join(media, file), []byte("x"), 0o600))
	}
	dirs := map[string]string{
		"boxart": filepath.Join(media, "boxart"), "snaps": filepath.Join(media, "snaps"),
		"wheel": filepath.Join(media, "wheel"),
	}
	names := []string{"", "..", "Mario.png", filepath.Join("RPGs", "Zelda.JPG"), "Missing.png"}
	lookups := PrepareArtworkLookups(names)
	for _, candidates := range [][]string{{"boxart"}, {"snaps"}, {"wheel"}, {"covers"}, {"covers", "snaps", "boxart"}} {
		want := FindFileIn(fs, NewDirNames(fs), names, candidates, dirs)
		got := FindPreparedIn(fs, NewDirNames(fs), &lookups, candidates, dirs)
		assert.Equal(t, want, got, "candidates %v", candidates)
	}
	empty := PrepareArtworkLookups(nil)
	assert.Nil(t, FindPreparedIn(fs, nil, &empty, []string{"boxart"}, dirs))
}

// countingFs counts the stats and directory listings a search makes.
type countingFs struct {
	afero.Fs
	stats int
	lists int
}

func (c *countingFs) Stat(name string) (os.FileInfo, error) {
	c.stats++
	return c.Fs.Stat(name) //nolint:wrapcheck // test passthrough
}

func (c *countingFs) Open(name string) (afero.File, error) {
	c.lists++
	return c.Fs.Open(name) //nolint:wrapcheck // test passthrough
}

// People create media folders in whatever case their tools or habits give
// them, and on a case-sensitive card "Boxart" is not "boxart".
func TestStatMediaDirsFS_MatchesFolderNamesIgnoringCase(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("roms", "n64")
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "Boxart"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "SCREENSHOTS"), 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(root, "media", "Boxart", "Game.png"), []byte("x"), 0o600))

	dirs := StatMediaDirsFS(fs, root)

	assert.Equal(t, filepath.Join(root, "media", "Boxart"), dirs["boxart"], "the path keeps the on-disk spelling")
	assert.Equal(t, filepath.Join(root, "media", "SCREENSHOTS"), dirs["screenshots"])
	file := FindFileFS(fs, []string{"Game.png"}, ArtworkDirCandidates[string(tags.TagPropertyImageBoxart)], dirs)
	require.NotNil(t, file)
	assert.Equal(t, filepath.ToSlash(filepath.Join(root, "media", "Boxart", "Game.png")), file.Path)
}

func TestStatMediaDirsFS_PrefersTheLowercaseFolderWhenCasesCollide(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := filepath.Join("roms", "n64")
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "Boxart"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "media", "boxart"), 0o750))

	dirs := StatMediaDirsFS(fs, root)

	assert.Equal(t, filepath.Join(root, "media", "boxart"), dirs["boxart"])
}

// The folder names libretro and common scraper tools use for the same three
// pictures are read as well.
func TestArtworkDirCandidates_AcceptsLibretroAndCommonFolderNames(t *testing.T) {
	t.Parallel()

	for prop, names := range map[tags.TagValue][]string{
		tags.TagPropertyImageBoxart:     {"named_boxarts", "boxarts", "box"},
		tags.TagPropertyImageScreenshot: {"named_snaps", "snaps", "snap"},
		tags.TagPropertyImageTitleshot:  {"named_titles", "titles", "title"},
	} {
		for _, name := range names {
			assert.Contains(t, ArtworkDirCandidates[string(prop)], name, "%s for %s", name, prop)
		}
	}
}

// cleanRelativeSplit must agree with filepath.Clean, Dir and Base wherever it
// claims a path is already clean, since FindFileIn trusts it instead of them.
func TestCleanRelativeSplit_AgreesWithFilepath(t *testing.T) {
	t.Parallel()
	sep := string(filepath.Separator)
	names := []string{
		"cover.png", "a" + sep + "cover.png", "a" + sep + "b" + sep + "c.png", "1 US - A-M" + sep + "Game (USA).png",
		".hidden.png", "a.b" + sep + "c.d.png", "..png", "a" + sep + "..b",
		"", ".", "..", "." + sep + "cover.png", ".." + sep + "cover.png", "a" + sep + sep + "cover.png",
		"a" + sep + "." + sep + "cover.png", "a" + sep + ".." + sep + "cover.png", sep + "abs" + sep + "cover.png",
		"a" + sep, sep, "a" + sep + "b" + sep,
	}
	for _, name := range names {
		split := cleanRelativeSplit(name)
		if split == -2 {
			continue
		}
		require.Equal(t, name, filepath.Clean(name), "%q was reported clean", name)
		dir, base := ".", name
		if split >= 0 {
			dir, base = name[:split], name[split+1:]
		}
		assert.Equal(t, filepath.Dir(name), dir, "%q", name)
		assert.Equal(t, filepath.Base(name), base, "%q", name)
	}
	assert.Equal(t, -1, cleanRelativeSplit("cover.png"))
	assert.Equal(t, 1, cleanRelativeSplit("a"+sep+"cover.png"))
	for _, unclean := range []string{"", ".", "..", "." + sep + "x", "a" + sep + sep + "x", sep + "x", "a" + sep} {
		assert.Equal(t, -2, cleanRelativeSplit(unclean), "%q", unclean)
	}
}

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

// Package esmedia resolves local EmulationStation-style media folders and paths.
package esmedia

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/spf13/afero"
)

// File is a local media file discovered in an EmulationStation media folder.
type File struct {
	Path        string
	ContentType string
}

// ArtworkExtensions are checked in order when deriving artwork filenames.
//
//nolint:gochecknoglobals // Package-level EmulationStation media convention.
var ArtworkExtensions = []string{".png", ".jpg", ".jpeg", ".webp"}

// ArtworkDirCandidates maps each TagPropertyImage value to ordered media
// sub-directory names under <systemRootPath>/media/.
//
//nolint:gochecknoglobals // Package-level EmulationStation media convention.
var ArtworkDirCandidates = map[string][]string{
	string(tags.TagPropertyImageImage): {"image", "images", "miximages", "custom"},
	string(tags.TagPropertyImageBoxart): {
		"boxart", "boxart2d", "box2d", "boxart2dfront", "box2dfront", "cover", "covers",
		"boxarts", "box", "named_boxarts",
	},
	string(tags.TagPropertyImageBoxart3D):   {"boxart3d", "3dbox", "3dboxes"},
	string(tags.TagPropertyImageBoxartSide): {"boxart2dside"},
	string(tags.TagPropertyImageBoxartBack): {"boxart2dback", "backcover", "backcovers"},
	string(tags.TagPropertyImageScreenshot): {"screenshot", "screenshots", "snap", "snaps", "named_snaps"},
	string(tags.TagPropertyImageThumbnail): {
		"thumbnail", "thumbnails", "box2dfront", "boxart2dfront", "supporttexture",
	},
	string(tags.TagPropertyImageMarquee): {"marquee", "marquees"},
	string(tags.TagPropertyImageWheel):   {"wheel", "wheels", "logo", "logos"},
	string(tags.TagPropertyImageFanart):  {"fanart", "fanarts"},
	string(tags.TagPropertyImageTitleshot): {
		"titleshot", "titleshots", "titlescreen", "titlescreens", "screenshottitle",
		"title", "titles", "named_titles",
	},
	string(tags.TagPropertyImageMap): {"map", "maps"},
}

// DirectoryArtworkDirCandidates returns the ordered media sub-directory names
// searched for a directory's own artwork of the given TagPropertyImage value.
// A folders directory holds pictures of folders only, so it is searched here
// and never for a game file.
func DirectoryArtworkDirCandidates(propValue string) []string {
	candidates := ArtworkDirCandidates[propValue]
	if propValue != string(tags.TagPropertyImageImage) {
		return candidates
	}
	return append([]string{"folders", "folder"}, candidates...)
}

// StatMediaDirs reads <rootPath>/media and returns lowercased subdirectory
// name to path.
func StatMediaDirs(rootPath string) map[string]string {
	return StatMediaDirsFS(afero.NewOsFs(), rootPath)
}

// StatMediaDirsFS reads <rootPath>/media using fs and returns subdirectory
// name to path. Names are lowercased so they match ArtworkDirCandidates
// whatever case the folder was created in; the path keeps the on-disk
// spelling. When two folders differ only by case, the one already lowercase
// wins, otherwise the first listed does.
func StatMediaDirsFS(fs afero.Fs, rootPath string) map[string]string {
	mediaRoot := filepath.Join(rootPath, "media")
	entries, err := afero.ReadDir(fs, mediaRoot)
	if err != nil {
		return nil
	}
	dirs := make(map[string]string, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		key := strings.ToLower(e.Name())
		if _, taken := dirs[key]; taken && e.Name() != key {
			continue
		}
		dirs[key] = filepath.Join(mediaRoot, e.Name())
	}
	return dirs
}

// ArtworkFallbackNames returns candidate artwork filenames for gamePath under
// systemRootPath. For games in subdirectories, mirrored paths are checked before
// flat filenames.
func ArtworkFallbackNames(gamePath, systemRootPath string) []string {
	resolved := ResolvePath(gamePath, systemRootPath)
	if resolved == "" {
		return nil
	}

	rootAbs, err := filepath.Abs(systemRootPath)
	if err != nil {
		return nil
	}
	rel, err := filepath.Rel(filepath.Clean(rootAbs), filepath.Clean(resolved))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}

	stem := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	if stem == "" || stem == "." {
		return nil
	}

	flatNames := FallbackArtworkNames(stem)
	dir := filepath.Dir(rel)
	if dir == "." || dir == "" {
		return flatNames
	}

	fallbackNames := make([]string, 0, len(flatNames)*2)
	for _, flat := range flatNames {
		nested := filepath.Join(dir, flat)
		if nested != flat {
			fallbackNames = append(fallbackNames, nested)
		}
	}
	fallbackNames = append(fallbackNames, flatNames...)
	return fallbackNames
}

// ContainerArtworkFallbackNames returns candidate artwork filenames named after
// the directory holding gamePath rather than the file itself. EmulationStation
// stores art for a folder shown as one game under the folder's own name, so a
// disc folder whose inner file is named differently is only found this way.
//
// The folder's own name is always offered first. A folder named with a disc
// extension, which is how ES-DE makes a multi-disc folder read as one game,
// also answers to the extensionless stem. Any other dot belongs to the name:
// "Sonic 3.0" is a folder called that, not "Sonic 3" with an extension, and
// stripping it hands the folder a neighbouring game's artwork.
func ContainerArtworkFallbackNames(gamePath, systemRootPath string) []string {
	resolved := ResolvePath(gamePath, systemRootPath)
	if resolved == "" {
		return nil
	}
	return DirectoryArtworkFallbackNames(filepath.Dir(resolved), systemRootPath)
}

// DirectoryArtworkFallbackNames returns candidate artwork filenames named
// after directoryPath. Nested paths are checked before flat names, matching
// ArtworkFallbackNames and EmulationStation media-folder layouts.
func DirectoryArtworkFallbackNames(directoryPath, systemRootPath string) []string {
	resolved := ResolvePath(directoryPath, systemRootPath)
	if resolved == "" {
		return nil
	}

	rootAbs, err := filepath.Abs(systemRootPath)
	if err != nil {
		return nil
	}
	dir, err := filepath.Rel(filepath.Clean(rootAbs), filepath.Clean(resolved))
	if err != nil || dir == "." || dir == ".." || strings.HasPrefix(dir, ".."+string(filepath.Separator)) {
		return nil
	}

	base := filepath.Base(dir)
	if base == "." || base == "" {
		return nil
	}

	stems := []string{base}
	if ext := filepath.Ext(base); IsDiscFolderExt(ext) {
		if trimmed := strings.TrimSuffix(base, ext); trimmed != "" {
			stems = append(stems, trimmed)
		}
	}

	parent := filepath.Dir(dir)
	names := make([]string, 0, len(stems)*len(ArtworkExtensions)*2)
	for _, stem := range stems {
		flatNames := FallbackArtworkNames(stem)
		if parent == "." || parent == "" {
			names = append(names, flatNames...)
			continue
		}
		for _, flat := range flatNames {
			if nested := filepath.Join(parent, flat); nested != flat {
				names = append(names, nested)
			}
		}
		names = append(names, flatNames...)
	}
	return names
}

// IsDiscFolderExt reports whether ext is one EmulationStation uses to name a
// folder after the disc image or playlist it stands in for, or after the
// ScummVM game whose data it holds.
func IsDiscFolderExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".cue", ".m3u", ".chd", ".iso", ".bin", ".img", ".pbp", ".scummvm":
		return true
	default:
		return false
	}
}

// FallbackArtworkNames returns <stem> plus each supported artwork extension.
func FallbackArtworkNames(stem string) []string {
	if stem == "" || stem == "." {
		return nil
	}
	names := make([]string, 0, len(ArtworkExtensions))
	for _, ext := range ArtworkExtensions {
		names = append(names, stem+ext)
	}
	return names
}

// DirNames remembers which names each directory holds, from one listing per
// directory, so a search for many candidate filenames does not stat each one.
// It only ever rules a name out: a name the listing has, in any letter case,
// is still confirmed with a stat, which keeps the answer the filesystem's own
// on case-sensitive and case-insensitive storage alike. The zero value is not
// usable; a nil *DirNames rules nothing out.
type DirNames struct {
	fs   afero.Fs
	dirs map[string]map[string]struct{}
}

// NewDirNames returns an empty cache over fs. It is not safe for concurrent
// use, and holds every name it has listed until it is dropped.
func NewDirNames(fs afero.Fs) *DirNames {
	return &DirNames{fs: fs, dirs: make(map[string]map[string]struct{})}
}

// MayContain reports whether dir can hold an entry called name. It is false
// only when dir was listed, or does not exist, and has no such entry.
func (d *DirNames) MayContain(dir, name string) bool {
	return d.mayContainLower(dir, strings.ToLower(name))
}

// mayContainLower is MayContain for a name that is already lowercase.
func (d *DirNames) mayContainLower(dir, lowerName string) bool {
	if d == nil {
		return true
	}
	names, listed := d.dirs[dir]
	if !listed {
		names = d.list(dir)
		d.dirs[dir] = names
	}
	if names == nil {
		// The listing failed for a reason other than the directory being
		// absent, so nothing is known about it.
		return true
	}
	_, ok := names[lowerName]
	return ok
}

func (d *DirNames) list(dir string) map[string]struct{} {
	entries, err := afero.ReadDir(d.fs, dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]struct{}{}
		}
		return nil
	}
	names := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		names[strings.ToLower(entry.Name())] = struct{}{}
	}
	return names
}

// FindFileFS searches candidate directories for fallbackNames in order.
func FindFileFS(
	fs afero.Fs,
	fallbackNames []string,
	candidates []string,
	availableDirs map[string]string,
) *File {
	return FindFileIn(fs, nil, fallbackNames, candidates, availableDirs)
}

// cleanRelativeSplit reports where a relative path that filepath.Clean would
// return unchanged splits into directory and file name: the index of its last
// separator, or -1 when it has none. It returns -2 for any other path, which
// the caller then cleans the slow way.
func cleanRelativeSplit(name string) int {
	last := -1
	start := 0
	for i := 0; i <= len(name); i++ {
		if i < len(name) {
			if name[i] == '/' && filepath.Separator != '/' {
				return -2
			}
			if name[i] != filepath.Separator {
				continue
			}
		}
		segment := name[start:i]
		if segment == "" || segment == "." || segment == ".." {
			return -2
		}
		if i < len(name) {
			last = i
		}
		start = i + 1
	}
	if filepath.VolumeName(name) != "" {
		return -2
	}
	return last
}

// FindFileIn is FindFileFS with a directory name cache, for a caller that
// searches the same directories for many files. names may be nil.
func FindFileIn(
	fs afero.Fs,
	names *DirNames,
	fallbackNames []string,
	candidates []string,
	availableDirs map[string]string,
) *File {
	lookups := PrepareArtworkLookups(fallbackNames)
	return FindPreparedIn(fs, names, &lookups, candidates, availableDirs)
}

// ArtworkLookups is a list of fallback names taken apart once, so one game's
// names can be searched for in every artwork type's candidate directories
// without splitting and lowercasing them again for each type.
type ArtworkLookups struct {
	items []artworkLookup
}

type artworkLookup struct {
	name, dir, base, lowerBase string
}

// PrepareArtworkLookups takes fallbackNames apart for FindPreparedIn.
func PrepareArtworkLookups(fallbackNames []string) ArtworkLookups {
	// Each name is taken apart once. Joining and cleaning every name against
	// every candidate directory was a quarter of the artwork scraper's CPU
	// time on a first scrape of a large library.
	lookups := make([]artworkLookup, 0, len(fallbackNames))
	for _, name := range fallbackNames {
		if name == "" || name == "." || name == ".." {
			continue
		}
		// Callers build these names with filepath.Join, so nearly all of
		// them are already clean. Cleaning each one again, and again inside
		// filepath.Dir, was a third of the artwork scraper's CPU time.
		if sep := cleanRelativeSplit(name); sep >= -1 {
			if sep == -1 {
				lookups = append(lookups, artworkLookup{name: name, dir: ".", base: name})
			} else {
				lookups = append(lookups, artworkLookup{name: name, dir: name[:sep], base: name[sep+1:]})
			}
			continue
		}
		cleanName := filepath.Clean(name)
		if cleanName == "." || cleanName == ".." ||
			strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
			continue
		}
		lookups = append(lookups, artworkLookup{
			name: name, dir: filepath.Dir(cleanName), base: filepath.Base(cleanName),
		})
	}
	for i := range lookups {
		lookups[i].lowerBase = strings.ToLower(lookups[i].base)
	}
	return ArtworkLookups{items: lookups}
}

// FindPreparedIn is FindFileIn for names PrepareArtworkLookups took apart.
func FindPreparedIn(
	fs afero.Fs,
	names *DirNames,
	lookups *ArtworkLookups,
	candidates []string,
	availableDirs map[string]string,
) *File {
	items := lookups.items
	if len(items) == 0 {
		return nil
	}
	for _, dir := range candidates {
		dirPath, ok := availableDirs[dir]
		if !ok {
			continue
		}
		lastDir, lastJoined := "", ""
		for i := range items {
			if i == 0 || items[i].dir != lastDir {
				lastDir = items[i].dir
				lastJoined = filepath.Join(dirPath, lastDir)
			}
			if !names.mayContainLower(lastJoined, items[i].lowerBase) {
				continue
			}
			candidate := filepath.Join(dirPath, items[i].name)
			if exists, err := afero.Exists(fs, candidate); err == nil && exists {
				return &File{Path: filepath.ToSlash(candidate), ContentType: MimeFromExt(candidate)}
			}
		}
	}
	return nil
}

// FindFileAcrossRootsFS searches each root's media directories in order and
// returns the first matching file. orderedAvailableDirs must be in priority
// order (RootDirs order); the first root with a hit wins. Within a root the
// existing candidate-directory order applies.
func FindFileAcrossRootsFS(
	fs afero.Fs,
	fallbackNames []string,
	candidates []string,
	orderedAvailableDirs []map[string]string,
) *File {
	for _, availableDirs := range orderedAvailableDirs {
		if file := FindFileFS(fs, fallbackNames, candidates, availableDirs); file != nil {
			return file
		}
	}
	return nil
}

// MimeFromExt returns a MIME type based on file extension.
func MimeFromExt(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".mp4":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/avi"
	case ".pdf":
		return "application/pdf"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".mpg", ".mpeg":
		return "video/mpeg"
	case ".m4v":
		return "video/mp4"
	default:
		return "application/octet-stream"
	}
}

// ResolvePath converts an EmulationStation path to an absolute path under
// systemRootPath. Paths that cannot be resolved or escape systemRootPath return
// an empty string.
func ResolvePath(esPath, systemRootPath string) string {
	abs, ok := ResolvePathAbs(esPath, systemRootPath)
	if !ok || !PathWithinRoot(abs, systemRootPath) {
		return ""
	}
	return abs
}

// ResolvePathAbs converts an EmulationStation path to an absolute filesystem
// path without enforcing that the result stays inside systemRootPath.
func ResolvePathAbs(esPath, systemRootPath string) (string, bool) {
	if esPath == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(systemRootPath)
	if err != nil {
		return "", false
	}
	rootAbs = filepath.Clean(rootAbs)

	var abs string
	switch {
	case IsHomeRelativePath(esPath):
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return "", false
		}
		abs = filepath.Join(home, esPath[2:])
	case filepath.IsAbs(esPath):
		abs = filepath.Clean(esPath)
	default:
		rel := strings.TrimPrefix(esPath, "./")
		abs = filepath.Join(rootAbs, rel)
	}

	abs, err = filepath.Abs(abs)
	if err != nil || !filepath.IsAbs(abs) {
		return "", false
	}
	return filepath.Clean(abs), true
}

// IsHomeRelativePath reports whether an ES path starts with ~/ or ~\.
func IsHomeRelativePath(esPath string) bool {
	return strings.HasPrefix(esPath, "~/") || strings.HasPrefix(esPath, `~\`)
}

// PathWithinRoot reports whether path is inside root after absolute-path cleanup.
func PathWithinRoot(path, root string) bool {
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	pathAbs = filepath.Clean(pathAbs)
	rootAbs = filepath.Clean(rootAbs)
	rel, err := filepath.Rel(rootAbs, pathAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

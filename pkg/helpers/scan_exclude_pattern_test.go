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

package helpers

import (
	stdpath "path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// referenceScanExcludeMatch is how a scan exclude pattern was matched before
// patterns were prepared once: path.Match against the base name, or against
// every trailing run of path elements, rebuilt by splitting and joining, for
// a pattern that names a folder.
func referenceScanExcludeMatch(trimmedPath, base, rawPattern string) bool {
	pattern := NormalizePathForComparison(rawPattern)
	if pattern == "" || pattern == "." {
		return false
	}
	pattern = strings.TrimPrefix(pattern, "/")
	if !strings.Contains(pattern, "/") {
		matched, err := stdpath.Match(pattern, base)
		return err == nil && matched
	}
	parts := strings.Split(trimmedPath, "/")
	for i := range parts {
		matched, err := stdpath.Match(pattern, strings.Join(parts[i:], "/"))
		if err == nil && matched {
			return true
		}
	}
	return false
}

func compiledScanExcludeMatch(trimmedPath, base, rawPattern string) bool {
	compiled := compileScanExcludePatterns([]string{rawPattern})
	for i := range compiled {
		if compiled[i].matches(trimmedPath, base) {
			return true
		}
	}
	return false
}

func scanExcludeSubjects(path string) (trimmedPath, base string) {
	norm := NormalizePathForComparison(path)
	return strings.TrimPrefix(norm, "/"), stdpath.Base(norm)
}

var scanExcludeTestPatterns = []string{
	"boot.rom", "boot[0-9].rom", "boot.vhd", "boot[0-3].vhd", "boot.zip/boot.vhd",
	"blank.vhd", "blank.zip/blank.vhd", "empty_hdd.zip/boot.vhd", "sid_data.bin",
	"*.sav", "/boot.zip/boot.vhd", "media/*", "*/boot.vhd", "a//b", "[", "boot\\.rom",
	"", ".", "/", "BOOT.ROM", "games/*/boot.rom", "b?ot.rom", "[^a]oot.rom", "x[/]y",
}

var scanExcludeTestPaths = []string{
	"/media/fat/games/AO486/boot.rom",
	"/media/fat/games/AO486/boot1.rom",
	"/media/fat/games/AO486/boot.zip/boot.vhd",
	"/media/fat/games/AO486/xboot.zip/boot.vhd",
	"/media/fat/games/AO486/boot.zip/sub/boot.vhd",
	"/media/fat/games/Atari800/sid_data.bin",
	"/media/fat/games/NES/Super Mario Bros. (USA).nes",
	"/media/fat/games/SNES/media/boxart2d/Game.jpg",
	"/media/fat/games/PSX/Saves/Game.sav",
	"boot.zip/boot.vhd",
	"/boot.vhd",
	"/a//b",
	"/x/y",
	"/games/one/boot.rom",
	"/games/one/two/boot.rom",
	"/media/fat/games/AO486/BOOT.ROM",
	"/media/fat/games/AO486/empty_hdd.zip/boot.vhd",
	"/media/fat/games/AO486/blank.zip/blank.vhd/",
}

func TestScanExcludePatternMatchesReference(t *testing.T) {
	t.Parallel()
	for _, pattern := range scanExcludeTestPatterns {
		for _, path := range scanExcludeTestPaths {
			trimmedPath, base := scanExcludeSubjects(path)
			assert.Equal(t,
				referenceScanExcludeMatch(trimmedPath, base, pattern),
				compiledScanExcludeMatch(trimmedPath, base, pattern),
				"pattern %q path %q", pattern, path)
		}
	}
}

func TestScanExcludePatternFolderPattern(t *testing.T) {
	t.Parallel()
	trimmedPath, base := scanExcludeSubjects("/media/fat/games/AO486/boot.zip/boot.vhd")
	assert.True(t, compiledScanExcludeMatch(trimmedPath, base, "boot.zip/boot.vhd"))
	trimmedPath, base = scanExcludeSubjects("/media/fat/games/AO486/xboot.zip/boot.vhd")
	assert.False(t, compiledScanExcludeMatch(trimmedPath, base, "boot.zip/boot.vhd"))
	assert.True(t, compiledScanExcludeMatch(trimmedPath, base, "*/boot.vhd"))
}

func TestNormalizeLoweredPathMatchesNormalizePathForComparison(t *testing.T) {
	t.Parallel()
	for _, path := range append(scanExcludeTestPaths,
		"", ".", "..", "/", "//", "A/../B", "C:\\Games\\NES", "/Games/./NES/../SNES/X.SFC",
		"\xffBad/../UTF8", "/Ünïcödé/Spiel.ZIP", "/K\u212a/X") {
		assert.Equal(t, NormalizePathForComparison(path), normalizeLoweredPath(strings.ToLower(path)), "path %q", path)
	}
}

func FuzzScanExcludePatternMatches(f *testing.F) {
	for _, pattern := range scanExcludeTestPatterns {
		for _, path := range scanExcludeTestPaths[:4] {
			f.Add(path, pattern)
		}
	}
	f.Fuzz(func(t *testing.T, path, pattern string) {
		trimmedPath, base := scanExcludeSubjects(path)
		if got, want := compiledScanExcludeMatch(trimmedPath, base, pattern),
			referenceScanExcludeMatch(trimmedPath, base, pattern); got != want {
			t.Fatalf("pattern %q path %q: got %v, want %v", pattern, path, got, want)
		}
		if got, want := normalizeLoweredPath(strings.ToLower(path)), NormalizePathForComparison(path); got != want {
			t.Fatalf("normalize %q: got %q, want %q", path, got, want)
		}
	})
}

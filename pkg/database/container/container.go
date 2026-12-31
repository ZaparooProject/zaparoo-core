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

// Package container decides when a directory of indexed media collapses to a
// single logical launch target, such as a disc folder holding one cue sheet
// beside its bin tracks. The rule is shared by the MediaDB queries that resolve
// containers from SQL and by scrapers that resolve them from an in-memory media
// index, so both agree on what counts as one game.
package container

import (
	"net/url"
	"strings"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
)

// SelectLaunchMedia returns the single logical launch target for a directory's
// direct media rows, or nil when the set is ambiguous. A lone file is its own
// target; otherwise one m3u playlist or one cue sheet surrounded only by its
// companion files stands in for the set. A flat set of disc images also
// collapses when every row belongs to the same known media title.
func SelectLaunchMedia(rows []database.Media) *database.Media {
	var sel LaunchSelector
	for i := range rows {
		sel.addAt(&rows[i], i)
	}
	if _, idx := sel.choice(); idx >= 0 {
		return &rows[idx]
	}
	return nil
}

// NamedAfterMedia reports whether a directory carries the name of the media
// file in it, as "Game (USA)/Game.cue" does and "[Quiz]/Game.cue" does not. A
// listing uses it to tell a game's own folder from one that sorts games and
// happens to hold a single one.
//
// titleSlug is the media's indexed title slug. The file name is compared too,
// because an indexed title can come from a catalog instead: "dkong.zip" is
// titled "Donkey Kong". A directory whose name is all bracketed text has no
// title to compare, so it matches only a file with exactly its name.
func NamedAfterMedia(dirPath, mediaPath, titleSlug string, mediaType slugs.MediaType) bool {
	dirName := decodedBaseName(strings.TrimRight(dirPath, "/"))
	if dirName == "" {
		return false
	}
	fileName := decodedBaseName(mediaPath)
	ext := MediaExt(fileName)
	stem := fileName[:len(fileName)-len(ext)]
	// ES-DE names a game's folder with its file's extension: "Game.cue/Game.cue".
	if ext != "" && MediaExt(dirName) == ext {
		dirName = dirName[:len(dirName)-len(ext)]
	}
	if strings.EqualFold(dirName, stem) {
		return true
	}

	// The title parser strips what looks like a file extension. Both names are
	// bare here, so each gets one to lose, or "Game v1.20" would lose its end.
	slug := func(name string, stripNumbers bool) string {
		return slugs.Slugify(mediaType, filetitle.Parse(name+".rom", stripNumbers, mediaType))
	}
	fileSlug := slug(stem, false)
	// List numbering is often on the directory alone: "01 - Game/Game.chd".
	for _, stripNumbers := range []bool{false, true} {
		dirSlug := slug(dirName, stripNumbers)
		if dirSlug != "" && (dirSlug == titleSlug || dirSlug == fileSlug) {
			return true
		}
	}
	return false
}

// LaunchSelector applies SelectLaunchMedia's rule to rows added one at a time
// with a fixed amount of state, so a caller streaming a large system can answer
// for a few directories without holding every row. The zero value is an empty
// directory.
type LaunchSelector struct {
	first, m3u, cue, lowest database.Media

	firstIdx, m3uIdx, cueIdx, lowestIdx int
	count, m3uCount, cueCount           int
	// badForM3U and badForCue count rows that are neither the descriptor nor
	// one of its companions; any one of them stops that descriptor standing in.
	badForM3U, badForCue int
	// discSet holds while every row so far is a disc image of first's title.
	discSet bool
}

// Add records one direct media row of the directory.
func (s *LaunchSelector) Add(row *database.Media) {
	s.addAt(row, s.count)
}

// Result returns what SelectLaunchMedia would return for the rows added so
// far, or nil. The returned row is a copy owned by the selector.
func (s *LaunchSelector) Result() *database.Media {
	row, _ := s.choice()
	return row
}

// MultiDisc reports whether Result's row was chosen because the rows are
// several disc images of one title. It is false when a lone file, a playlist
// or a cue sheet stands in for the directory, and when nothing was chosen.
func (s *LaunchSelector) MultiDisc() bool {
	_, _, multiDisc := s.choose()
	return multiDisc
}

// Decided reports that no further row can give the directory a launch
// target, so a caller reading a large directory can stop. Every rule needs
// either a lone row, or no row outside a playlist's or cue sheet's set, or
// every row a disc image of one title; once rows have ruled all three out,
// more rows cannot bring one back.
func (s *LaunchSelector) Decided() bool {
	return s.count >= 2 &&
		(s.m3uCount > 1 || s.badForM3U > 0) &&
		(s.cueCount > 1 || s.badForCue > 0) &&
		!s.discSet
}

// DiscSetRuledOut reports that no further row can make the directory a
// multi-disc set. It settles far sooner than Decided: a folder of many games'
// disc images stays undecided, since a playlist could still stand in for all
// of them, but its second game already rules out a set.
func (s *LaunchSelector) DiscSetRuledOut() bool {
	return s.count > 0 && !s.discSet
}

// Count returns how many rows were added.
func (s *LaunchSelector) Count() int {
	return s.count
}

func (s *LaunchSelector) addAt(row *database.Media, idx int) {
	ext := MediaExt(row.Path)
	if s.count == 0 {
		s.first, s.firstIdx = *row, idx
		s.lowest, s.lowestIdx = *row, idx
		s.discSet = row.MediaTitleDBID > 0
	}
	s.count++

	if ext == ".m3u" {
		s.m3uCount++
		s.m3u, s.m3uIdx = *row, idx
	} else if !isM3UCompanionExt(ext) {
		s.badForM3U++
	}
	if ext == ".cue" {
		s.cueCount++
		s.cue, s.cueIdx = *row, idx
	} else if !isCueCompanionExt(ext) {
		s.badForCue++
	}

	if row.MediaTitleDBID != s.first.MediaTitleDBID || !isDiscSetExt(ext) {
		s.discSet = false
	}
	if row.Path < s.lowest.Path || (row.Path == s.lowest.Path && row.DBID < s.lowest.DBID) {
		s.lowest, s.lowestIdx = *row, idx
	}
}

// choice returns the chosen row and its position in add order, or nil and -1.
func (s *LaunchSelector) choice() (row *database.Media, idx int) {
	row, idx, _ = s.choose()
	return row, idx
}

// choose is choice plus whether the shared-title disc-set rule made the pick.
func (s *LaunchSelector) choose() (row *database.Media, idx int, multiDisc bool) {
	switch {
	case s.count == 0:
		return nil, -1, false
	case s.count == 1:
		return &s.first, s.firstIdx, false
	case s.m3uCount == 1 && s.badForM3U == 0:
		return &s.m3u, s.m3uIdx, false
	case s.cueCount == 1 && s.badForCue == 0:
		return &s.cue, s.cueIdx, false
	case s.discSet:
		return &s.lowest, s.lowestIdx, true
	default:
		return nil, -1, false
	}
}

// MediaExt returns the lowercased extension of a slash-separated media path,
// including the leading dot, or an empty string when there is none.
func MediaExt(mediaPath string) string {
	name := baseName(mediaPath)
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		return strings.ToLower(name[idx:])
	}
	return ""
}

// baseName returns the last element of a slash-separated path.
func baseName(mediaPath string) string {
	return mediaPath[strings.LastIndex(mediaPath, "/")+1:]
}

// decodedBaseName is baseName with the escaping of a source path's segments
// undone. A filesystem name is returned as it is: a "%20" in one is literal.
func decodedBaseName(mediaPath string) string {
	name := baseName(mediaPath)
	if !strings.HasPrefix(mediaPath, SourceVirtualScheme+"://") {
		return name
	}
	decoded, err := url.PathUnescape(name)
	if err != nil {
		return name
	}
	return decoded
}

// MayHaveContainerTarget reports whether a media path could sit in a directory
// whose launch target is a different file. Only extensions accepted by the cue,
// playlist, or shared-title disc-set rules qualify, so a caller holding an
// ordinary ROM can skip a container lookup entirely. An .m3u itself is excluded
// because promoting one could only return itself.
func MayHaveContainerTarget(mediaPath string) bool {
	ext := MediaExt(mediaPath)
	return isM3UCompanionExt(ext) || isDiscSetExt(ext)
}

// MayBeDisc reports whether a media path could be a disc of a multi-disc
// folder, so a caller holding any other file can skip the lookup entirely.
func MayBeDisc(mediaPath string) bool {
	return isDiscSetExt(MediaExt(mediaPath))
}

// ContainerTargetExts returns every extension MayHaveContainerTarget accepts,
// for a caller that has to test paths where a Go call cannot run, such as in
// SQL.
func ContainerTargetExts() []string {
	return []string{".bin", ".wav", ".mp3", ".ogg", ".flac", ".ape", ".cue", ".chd", ".iso", ".img", ".pbp"}
}

func isDiscSetExt(ext string) bool {
	switch ext {
	case ".cue", ".chd", ".iso", ".bin", ".img", ".pbp":
		return true
	default:
		return false
	}
}

func isCueCompanionExt(ext string) bool {
	switch ext {
	case ".bin", ".wav", ".mp3", ".ogg", ".flac", ".ape":
		return true
	default:
		return false
	}
}

func isM3UCompanionExt(ext string) bool {
	if isCueCompanionExt(ext) {
		return true
	}
	switch ext {
	case ".cue", ".chd", ".iso":
		return true
	default:
		return false
	}
}

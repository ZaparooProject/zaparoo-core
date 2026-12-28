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

package platforms_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSourceLocation(t *testing.T) {
	t.Parallel()
	root := platforms.SourceRootPath("tree")
	id, segments, err := platforms.SourceLocation(root)
	require.NoError(t, err)
	assert.Equal(t, strings.TrimPrefix(root, "source://"), id)
	assert.Empty(t, segments)

	path, err := virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, id,
		[]string{"NES", "Game (USA).nes"})
	require.NoError(t, err)
	gotID, gotSegments, err := platforms.SourceLocation(path)
	require.NoError(t, err)
	assert.Equal(t, id, gotID)
	assert.Equal(t, []string{"NES", "Game (USA).nes"}, gotSegments)

	_, _, err = platforms.SourceLocation("/roms/nes/game.nes")
	require.ErrorIs(t, err, platforms.ErrNotSourcePath)
	_, _, err = platforms.SourceLocation("source://")
	require.ErrorIs(t, err, platforms.ErrNotSourcePath)
	_, _, err = platforms.SourceLocation(root + "/NES/Game (USA).nes")
	require.Error(t, err, "a non-canonical spelling is rejected")
}

func TestIsSourceScheme(t *testing.T) {
	t.Parallel()

	assert.True(t, platforms.IsSourceScheme("source://"), "the bare scheme, media.browse's aggregated route")
	assert.True(t, platforms.IsSourceScheme("source://abc"))
	assert.True(t, platforms.IsSourceScheme("source://abc/NES/game.nes"))
	assert.False(t, platforms.IsSourceScheme(""))
	assert.False(t, platforms.IsSourceScheme("source:/"), "missing the second slash")
	assert.False(t, platforms.IsSourceScheme("android://pkg/Name"))

	// Unlike IsSourceScheme, IsSourcePath requires a root id: the bare
	// scheme is not a reference to any one root.
	assert.False(t, platforms.IsSourcePath("source://"))
	assert.True(t, platforms.IsSourcePath("source://abc"))
}

func TestSourcePathBeside(t *testing.T) {
	t.Parallel()

	const path = "source://root/Music/My%20Lists/Mix.m3u"
	for rel, want := range map[string]string{
		"01 Track.mp3":       "source://root/Music/My%20Lists/01%20Track.mp3",
		"./sub//50%.mp3":     "source://root/Music/My%20Lists/sub/50%25.mp3",
		"../Album/Track.mp3": "source://root/Music/Album/Track.mp3",
		"../../Track.mp3":    "source://root/Track.mp3",
	} {
		got, err := platforms.SourcePathBeside(path, rel)
		require.NoError(t, err, rel)
		assert.Equal(t, want, got)
	}
	for _, rel := range []string{"../../../Track.mp3", "../..", "a\\b.mp3"} {
		_, err := platforms.SourcePathBeside(path, rel)
		require.Error(t, err, rel)
	}
	for _, base := range []string{"/music/Mix.m3u", "source://root"} {
		_, err := platforms.SourcePathBeside(base, "Track.mp3")
		require.ErrorIs(t, err, platforms.ErrNotSourcePath, base)
	}
}

type listedSource map[string][]platforms.SourceEntry

func (listedSource) SourceRoots(context.Context) ([]string, error) { return nil, nil }

func (l listedSource) ReadSourceDir(_ context.Context, path string) ([]platforms.SourceEntry, error) {
	entries, ok := l[path]
	if !ok {
		return nil, errors.New("unreadable")
	}
	return entries, nil
}

func TestFindSourceFile(t *testing.T) {
	t.Parallel()

	tree := listedSource{
		"source://root":            {{Name: "Music", Dir: true}, {Name: "Broken", Dir: true}, {Name: "music"}},
		"source://root/Music":      {{Name: "A b.MP3"}, {Name: "a b.mp3"}, {Name: "Disc", Dir: true}},
		"source://root/Music/Disc": {},
	}
	for path, want := range map[string]string{
		"source://root/Music/a%20b.mp3": "source://root/Music/a%20b.mp3",
		"source://root/MUSIC/A%20B.mp3": "source://root/Music/A%20b.MP3",
		"source://root/Music/Disc":      "", // a folder is not a file
		"source://root/Music/gone.mp3":  "",
		"source://root/Gone/a.mp3":      "",
		"source://root":                 "",
	} {
		found, ok, err := platforms.FindSourceFile(t.Context(), tree, path)
		require.NoError(t, err, path)
		assert.Equal(t, want != "", ok, path)
		if ok {
			assert.Equal(t, want, found)
		}
	}
	_, _, err := platforms.FindSourceFile(t.Context(), tree, "source://root/Broken/a.mp3")
	require.Error(t, err)
	_, _, err = platforms.FindSourceFile(t.Context(), tree, "/music/a.mp3")
	require.ErrorIs(t, err, platforms.ErrNotSourcePath)
}

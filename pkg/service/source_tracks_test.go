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

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/cdda"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSourceCopier struct {
	err    error
	copied []string
}

func (f *fakeSourceCopier) CopySourceFile(_ context.Context, path, dest string) error {
	f.copied = append(f.copied, path)
	if f.err != nil {
		return f.err
	}
	if err := os.WriteFile(dest, []byte("track"), 0o600); err != nil {
		return fmt.Errorf("write copy: %w", err)
	}
	return nil
}

func TestSourceTrackResolverCopiesAndReleasesSourceTracks(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "tracks")
	stale := filepath.Join(dir, "play-old", "Old.flac")
	require.NoError(t, os.MkdirAll(filepath.Dir(stale), 0o700))
	require.NoError(t, os.WriteFile(stale, nil, 0o600))
	copier := &fakeSourceCopier{}

	resolve := sourceTrackResolver(t.Context(), copier, dir)
	_, err := os.Stat(stale)
	require.ErrorIs(t, err, os.ErrNotExist, "copies from a previous run are cleared")

	local, release, err := resolve(t.Context(), "/media/Music/Track.flac")
	require.NoError(t, err)
	assert.Equal(t, "/media/Music/Track.flac", local, "a local path is played as it is")
	release()
	assert.Empty(t, copier.copied)

	const track = "source://root/Music/Album/01%20Track.flac"
	local, release, err = resolve(t.Context(), track)
	require.NoError(t, err)
	assert.Equal(t, "01 Track.flac", filepath.Base(local), "the copy keeps the track's decoded name")
	content, err := os.ReadFile(filepath.Clean(local))
	require.NoError(t, err)
	assert.Equal(t, "track", string(content))
	assert.Equal(t, []string{track}, copier.copied)

	release()
	_, err = os.Stat(local)
	require.ErrorIs(t, err, os.ErrNotExist, "release removes the copy")

	copier.err = errors.New("host unavailable")
	_, _, err = resolve(t.Context(), track)
	require.Error(t, err)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "a failed copy leaves nothing behind")
}

// A name that does not decode to a single plain file name is kept escaped,
// so the copy never lands outside its own folder.
func TestSourceTrackCopyName(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]string{
		"source://root/Music/01%20Track.flac":   "01 Track.flac",
		"source://root/Music/Caf%C3%A9.mp3":     "Café.mp3",
		"source://root/Music/a%2F..%2Fb.flac":   "a%2F..%2Fb.flac",
		"source://root/Music/%2E%2E":            "%2E%2E",
		"source://root/Music/bad%ZZ.flac":       "bad%ZZ.flac",
		"source://root/Music/back%5Cslash.flac": "back%5Cslash.flac",
	} {
		assert.Equal(t, want, sourceTrackCopyName(path), path)
	}
}

// sourceTree is a source root whose files are held by decoded path.
type sourceTree map[string]string

func (t sourceTree) CopySourceFile(_ context.Context, path, dest string) error {
	_, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return fmt.Errorf("locate: %w", err)
	}
	content, ok := t[strings.Join(segments, "/")]
	if !ok {
		return os.ErrNotExist
	}
	if err := os.WriteFile(dest, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write copy: %w", err)
	}
	return nil
}

func (sourceTree) SourceRoots(context.Context) ([]string, error) { return nil, nil }

func (t sourceTree) ReadSourceDir(_ context.Context, path string) ([]platforms.SourceEntry, error) {
	_, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return nil, fmt.Errorf("locate: %w", err)
	}
	prefix := strings.Join(segments, "/")
	if prefix != "" {
		prefix += "/"
	}
	var entries []platforms.SourceEntry
	for file := range t {
		if rest, ok := strings.CutPrefix(file, prefix); ok {
			name, _, dir := strings.Cut(rest, "/")
			entries = append(entries, platforms.SourceEntry{Name: name, Dir: dir})
		}
	}
	return entries, nil
}

func cueSheet(files ...string) string {
	var b strings.Builder
	for i, file := range files {
		_, _ = fmt.Fprintf(&b, "FILE \"%s\" BINARY\n  TRACK %02d AUDIO\n    INDEX 01 00:00:00\n", file, i+1)
	}
	return b.String()
}

// A cue sheet plays from files beside it, so they are copied with it and
// released with it.
func TestSourceTrackResolverCopiesTheFilesOfACueSheet(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "tracks")
	sector := strings.Repeat("\x00", 2352*2)
	tree := sourceTree{
		"Music/Album/Disc 1.cue":        cueSheet("disc 1.bin", "extra/Track 2.bin"),
		"Music/Album/Disc 1.BIN":        sector,
		"Music/Album/extra/Track 2.bin": sector,
		"Music/Album/unrelated.bin":     sector,
	}
	resolve := sourceTrackResolver(t.Context(), tree, dir)

	local, release, err := resolve(t.Context(), "source://root/Music/Album/Disc%201.cue")
	require.NoError(t, err)
	album, _, err := cdda.ReadCue(nil, local)
	require.NoError(t, err, "the decoder finds every file the sheet names")
	assert.Len(t, album.Tracks, 2)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(local), "unrelated.bin"))

	release()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "release removes the sheet and its files")
}

func TestSourceTrackResolverRejectsBadCueSheets(t *testing.T) {
	t.Parallel()

	for name, sheet := range map[string]string{
		"missing file": cueSheet("missing.bin"),
		"climbs out":   cueSheet("../../secret.bin"),
		"names itself": cueSheet("Disc.cue"),
		"not a sheet":  "hello",
		"too large":    strings.Repeat("REM\n", cdda.MaxCueBytes),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "tracks")
			tree := sourceTree{"Music/Album/Disc.cue": sheet, "secret.bin": "secret"}
			_, _, err := sourceTrackResolver(t.Context(), tree, dir)(t.Context(), "source://root/Music/Album/Disc.cue")
			require.Error(t, err)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries, "a failed copy leaves nothing behind")
		})
	}
}

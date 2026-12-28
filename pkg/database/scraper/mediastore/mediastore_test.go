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

package mediastore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const root = "/images/test"

// pngBody is a PNG signature padded past MinBytes.
var pngBody = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)

func serve(body []byte) Fetch {
	return func(w io.Writer) ([]byte, int64, error) {
		n, err := w.Write(body)
		return body[:min(len(body), 512)], int64(n), err
	}
}

func plenty(string) (uint64, error) { return 1 << 40, nil }

func TestSaveStoresSniffedType(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)

	rel, err := s.Save("snes/12", "boxart-640", Image, serve(pngBody))
	require.NoError(t, err)
	assert.Equal(t, "snes/12/boxart-640.png", rel)
	got, err := afero.ReadFile(fs, filepath.Join(root, "snes", "12", "boxart-640.png"))
	require.NoError(t, err)
	assert.Equal(t, pngBody, got)
	assert.Equal(t, config.ImagePath("test/snes/12/boxart-640.png"), s.PropertyText(rel))

	cached, ok := s.Cached("snes/12", "boxart-640", Image)
	assert.True(t, ok)
	assert.Equal(t, rel, cached)
	_, ok = s.Cached("snes/12", "boxart-640", PDF)
	assert.False(t, ok)
}

func TestSaveRejectsBadReplies(t *testing.T) {
	t.Parallel()
	fetchErr := errors.New("connection reset")
	tests := []struct {
		fetch   Fetch
		accepts Accepts
		want    error
		name    string
	}{
		{name: "short", fetch: serve([]byte("NOMEDIA")), accepts: Image, want: ErrBadMedia},
		{
			name: "unknown type", fetch: serve([]byte(strings.Repeat("plain text ", 20))),
			accepts: Image, want: ErrBadMedia,
		},
		{name: "wrong kind", fetch: serve(pngBody), accepts: PDF, want: ErrBadMedia},
		{
			name: "fetch error", accepts: Image, want: fetchErr,
			fetch: func(io.Writer) ([]byte, int64, error) { return nil, 0, fetchErr },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			s := New(fs, root, "test", plenty)
			_, err := s.Save("snes/1", "boxart", tt.accepts, tt.fetch)
			require.ErrorIs(t, err, tt.want)
			entries, readErr := afero.ReadDir(fs, filepath.Join(root, "snes", "1"))
			require.NoError(t, readErr)
			assert.Empty(t, entries, "no partial file is left")
		})
	}
}

func TestSaveRefusesWhenLowOnSpace(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", func(string) (uint64, error) { return 0, nil })
	_, err := s.Save("snes/1", "boxart", Image, serve(pngBody))
	require.ErrorIs(t, err, ErrLowSpace)
	assert.False(t, s.HasSpace())
}

func TestCleanDirsRemovesOnlyUnusedFiles(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)
	keep, err := s.Save("snes/1", "boxart-new", Image, serve(pngBody))
	require.NoError(t, err)
	dir := filepath.Join(root, "snes", "1")
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dir, "boxart-old.png"), pngBody, 0o644))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dir, "x.part"), pngBody, 0o644))
	// A folder nothing was saved into this run is left alone.
	other := filepath.Join(root, "snes", "2", "boxart-old.png")
	require.NoError(t, afero.WriteFile(fs, other, pngBody, 0o644))

	db := helpers.NewMockMediaDBI()
	db.On("PropertyTextsWithPrefix", mock.Anything, config.ImagePath("test")+"/").
		Return([]string{s.PropertyText(keep)}, nil)
	s.CleanDirs(context.Background(), db)

	entries, err := afero.ReadDir(fs, dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "boxart-new.png", entries[0].Name())
	_, err = fs.Stat(other)
	require.NoError(t, err)

	// The folders are forgotten once cleaned.
	s.CleanDirs(context.Background(), db)
	db.AssertNumberOfCalls(t, "PropertyTextsWithPrefix", 1)
}

func TestCleanDirsKeepsFilesWhenLookupFails(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)
	_, err := s.Save("snes/1", "boxart", Image, serve(pngBody))
	require.NoError(t, err)
	stale := filepath.Join(root, "snes", "1", "boxart-old.png")
	require.NoError(t, afero.WriteFile(fs, stale, pngBody, 0o644))

	db := helpers.NewMockMediaDBI()
	db.On("PropertyTextsWithPrefix", mock.Anything, mock.Anything).Return(nil, errors.New("db closed"))
	s.CleanDirs(context.Background(), db)
	_, err = fs.Stat(stale)
	require.NoError(t, err)
}

func TestForgetSkipsCleanup(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)
	_, err := s.Save("snes/1", "boxart", Image, serve(pngBody))
	require.NoError(t, err)
	s.Forget()
	db := helpers.NewMockMediaDBI()
	s.CleanDirs(context.Background(), db)
	db.AssertNotCalled(t, "PropertyTextsWithPrefix", mock.Anything, mock.Anything)
}

func TestDroppingCleansTheDroppedFilesFolders(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)
	assert.Equal(t, config.ImagePath("test")+"/", s.Folder())

	dropped := filepath.Join(root, "lynx", "9", "wheel-1.png")
	require.NoError(t, afero.WriteFile(fs, dropped, pngBody, 0o644))
	outside := filepath.Join(filepath.Dir(root), "other", "a.png")
	require.NoError(t, afero.WriteFile(fs, outside, pngBody, 0o644))
	topLevel := filepath.Join(root, "b.png")
	require.NoError(t, afero.WriteFile(fs, topLevel, pngBody, 0o644))

	s.Dropping([]database.MediaProperty{
		{Text: s.PropertyText("lynx/9/wheel-1.png")},
		{Text: config.ImagePath("other/a.png")},
		{Text: s.Folder() + "../other/a.png"},
		{Text: s.Folder() + `..\other\a.png`},
		{Text: s.Folder() + "b.png"},
		{Text: "/media/fat/lynx/9/wheel-1.png"},
	})
	db := helpers.NewMockMediaDBI()
	db.On("PropertyTextsWithPrefix", mock.Anything, s.Folder()).Return([]string{}, nil)
	s.CleanDirs(context.Background(), db)

	_, err := fs.Stat(dropped)
	require.ErrorIs(t, err, os.ErrNotExist, "a dropped file nothing names any more is removed")
	for _, kept := range []string{outside, topLevel} {
		_, err = fs.Stat(kept)
		require.NoError(t, err, "%s is outside every folder a dropped property names", kept)
	}
}

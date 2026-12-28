//go:build linux || darwin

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

package daemon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// writeCountingFs counts the write calls made to the files it opens.
type writeCountingFs struct {
	afero.Fs
	writes atomic.Int32
}

func (f *writeCountingFs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	file, err := f.Fs.OpenFile(name, flag, perm)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	return &writeCountingFile{File: file, writes: &f.writes}, nil
}

type writeCountingFile struct {
	afero.File
	writes *atomic.Int32
}

func (f *writeCountingFile) Write(p []byte) (int, error) {
	f.writes.Add(1)
	n, err := f.File.Write(p)
	if err != nil {
		return n, fmt.Errorf("write: %w", err)
	}
	return n, nil
}

// On a sync-mounted SD card every write call is flushed on its own, so the
// service binary has to be copied in a few large writes, not thousands of
// small ones.
func TestCopyServiceBinary_WritesInLargeChunksToASyncMount(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "zaparoo.sh")
	data := bytes.Repeat([]byte("zaparoo!"), (2*serviceBinaryCopyChunk+1)/8+1)
	require.NoError(t, os.WriteFile(src, data, 0o600))

	fs := &writeCountingFs{Fs: afero.NewOsFs()}
	dst := filepath.Join(dir, "zaparoo.0123456789abcdef.sh")
	require.NoError(t, copyServiceBinary(fs, src, dst, true))

	copied, err := os.ReadFile(dst) //nolint:gosec // G304: test file
	require.NoError(t, err)
	assert.Equal(t, data, copied)
	assert.LessOrEqual(t, fs.writes.Load(), int32(3), "copied in at most three writes")

	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestCopyServiceBinary_CopiesExactlyWithoutASyncMount(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "zaparoo.sh")
	data := bytes.Repeat([]byte("zaparoo!"), 1<<17)
	require.NoError(t, os.WriteFile(src, data, 0o600))

	dst := filepath.Join(dir, "zaparoo.0123456789abcdef.sh")
	require.NoError(t, copyServiceBinary(afero.NewOsFs(), src, dst, false))

	copied, err := os.ReadFile(dst) //nolint:gosec // G304: test file
	require.NoError(t, err)
	assert.Equal(t, data, copied)
}

func TestStatfsWritesSync_DecodesSyncFlag(t *testing.T) {
	t.Parallel()

	// Statfs_t.Flags has a different integer type on each platform, so the
	// cases set flags from untyped constants.
	tests := []struct {
		name  string
		sync  bool
		other bool
		want  bool
	}{
		{name: "no flags", want: false},
		{name: "sync", sync: true, want: true},
		{name: "every other flag", other: true, want: false},
		{name: "sync among others", sync: true, other: true, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			statfs := func(path string, st *unix.Statfs_t) error {
				assert.Equal(t, "/data", path)
				if tt.sync {
					st.Flags |= syncMountFlag
				}
				if tt.other {
					st.Flags |= 0xffff &^ syncMountFlag
				}
				return nil
			}
			assert.Equal(t, tt.want, statfsWritesSync(statfs, "/data"))
		})
	}
}

func TestStatfsWritesSync_StatfsErrorIsNotSync(t *testing.T) {
	t.Parallel()
	statfs := func(_ string, st *unix.Statfs_t) error {
		st.Flags = syncMountFlag
		return unix.EACCES
	}
	assert.False(t, statfsWritesSync(statfs, "/data"))
}

func TestMountWritesSync_MissingPathIsNotSync(t *testing.T) {
	t.Parallel()
	assert.False(t, mountWritesSync(filepath.Join(t.TempDir(), "missing")))
}

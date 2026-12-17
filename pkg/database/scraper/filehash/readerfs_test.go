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

package filehash

import (
	"bytes"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReaderFsIsAReadOnlyFileSystem(t *testing.T) {
	t.Parallel()
	mod := time.Unix(100, 0)
	fs := &readerFs{files: map[string]readerEntry{"/dir/game.bin": {
		size: 11, modTime: mod,
		open: func() (io.ReaderAt, error) { return bytes.NewReader([]byte("hello world")), nil },
	}}}
	assert.Equal(t, "filehash-reader", fs.Name())

	st, err := fs.Stat("dir/./game.bin")
	require.NoError(t, err)
	assert.Equal(t, "game.bin", st.Name())
	assert.Equal(t, int64(11), st.Size())
	assert.Equal(t, mod, st.ModTime())
	assert.Equal(t, os.FileMode(0o444), st.Mode())
	assert.False(t, st.IsDir())
	assert.Nil(t, st.Sys())
	_, err = fs.Stat("/gone.bin")
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = fs.Open("/gone.bin")
	require.ErrorIs(t, err, os.ErrNotExist)

	for name, err := range map[string]error{
		"mkdir":     fs.Mkdir("/x", 0o755),
		"mkdirall":  fs.MkdirAll("/x/y", 0o755),
		"remove":    fs.Remove("/dir/game.bin"),
		"removeall": fs.RemoveAll("/dir"),
		"rename":    fs.Rename("/dir/game.bin", "/b"),
		"chmod":     fs.Chmod("/dir/game.bin", 0o644),
		"chown":     fs.Chown("/dir/game.bin", 0, 0),
		"chtimes":   fs.Chtimes("/dir/game.bin", mod, mod),
	} {
		require.ErrorIs(t, err, syscall.EPERM, name)
	}
	_, err = fs.Create("/new.bin")
	require.ErrorIs(t, err, syscall.EPERM)
	_, err = fs.OpenFile("/dir/game.bin", os.O_RDWR, 0)
	require.ErrorIs(t, err, syscall.EPERM)

	f, err := fs.OpenFile("/dir/game.bin", os.O_RDONLY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	assert.Equal(t, "game.bin", f.Name())
	fst, err := f.Stat()
	require.NoError(t, err)
	assert.Equal(t, int64(11), fst.Size())
	require.NoError(t, f.Sync())

	off, err := f.Seek(-5, io.SeekEnd)
	require.NoError(t, err)
	assert.Equal(t, int64(6), off)
	rest, err := io.ReadAll(f)
	require.NoError(t, err)
	assert.Equal(t, "world", string(rest))
	_, err = f.Seek(0, io.SeekStart)
	require.NoError(t, err)
	off, err = f.Seek(2, io.SeekCurrent)
	require.NoError(t, err)
	assert.Equal(t, int64(2), off)
	_, err = f.Seek(-1, io.SeekStart)
	require.ErrorIs(t, err, syscall.EINVAL)
	_, err = f.Seek(0, 9)
	require.ErrorIs(t, err, syscall.EINVAL)

	buf := make([]byte, 8)
	n, err := f.ReadAt(buf, 6)
	assert.Equal(t, 5, n)
	require.ErrorIs(t, err, io.EOF, "a read past the end stops at it")
	_, err = f.ReadAt(buf, 11)
	require.ErrorIs(t, err, io.EOF)

	_, err = f.Readdir(0)
	require.ErrorIs(t, err, syscall.ENOTDIR)
	_, err = f.Readdirnames(0)
	require.ErrorIs(t, err, syscall.ENOTDIR)
	_, err = f.Write(buf[:1])
	require.ErrorIs(t, err, syscall.EPERM)
	_, err = f.WriteAt(buf[:1], 0)
	require.ErrorIs(t, err, syscall.EPERM)
	_, err = f.WriteString("x")
	require.ErrorIs(t, err, syscall.EPERM)
	require.ErrorIs(t, f.Truncate(0), syscall.EPERM)
}

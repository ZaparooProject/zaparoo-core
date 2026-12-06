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
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/afero"
)

// readerEntry is one file of a readerFs.
type readerEntry struct {
	modTime time.Time
	open    func() (io.ReaderAt, error)
	size    int64
}

// readerFs is a read-only file system of files read at offsets, so the
// hashing rules read a zip member or a served file as they read a file on
// disk.
type readerFs struct {
	files map[string]readerEntry
}

var _ afero.Fs = (*readerFs)(nil)

func (*readerFs) Name() string { return "filehash-reader" }

func (z *readerFs) lookup(name string) (readerEntry, string, error) {
	clean := path.Clean("/" + strings.TrimPrefix(name, "/"))
	e, ok := z.files[clean]
	if !ok {
		return readerEntry{}, "", &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	return e, clean, nil
}

func (z *readerFs) Open(name string) (afero.File, error) {
	e, clean, err := z.lookup(name)
	if err != nil {
		return nil, err
	}
	ra, err := e.open()
	if err != nil {
		return nil, err
	}
	return &readerFile{ra: ra, info: readerInfo{name: path.Base(clean), size: e.size, mod: e.modTime}}, nil
}

func (z *readerFs) OpenFile(name string, flag int, _ os.FileMode) (afero.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EPERM}
	}
	return z.Open(name)
}

func (z *readerFs) Stat(name string) (os.FileInfo, error) {
	e, clean, err := z.lookup(name)
	if err != nil {
		return nil, err
	}
	return readerInfo{name: path.Base(clean), size: e.size, mod: e.modTime}, nil
}

func (*readerFs) Create(name string) (afero.File, error) { return nil, readOnly("create", name) }

func (*readerFs) Mkdir(name string, _ os.FileMode) error { return readOnly("mkdir", name) }

func (*readerFs) MkdirAll(p string, _ os.FileMode) error { return readOnly("mkdir", p) }

func (*readerFs) Remove(name string) error { return readOnly("remove", name) }

func (*readerFs) RemoveAll(p string) error { return readOnly("remove", p) }

func (*readerFs) Rename(oldname, _ string) error { return readOnly("rename", oldname) }

func (*readerFs) Chmod(name string, _ os.FileMode) error { return readOnly("chmod", name) }

func (*readerFs) Chown(name string, _, _ int) error { return readOnly("chown", name) }

func (*readerFs) Chtimes(name string, _, _ time.Time) error { return readOnly("chtimes", name) }

func readOnly(op, name string) error {
	return &os.PathError{Op: op, Path: name, Err: syscall.EPERM}
}

// readerInfo describes a readerFs file.
type readerInfo struct {
	mod  time.Time
	name string
	size int64
}

func (i readerInfo) Name() string       { return i.name }
func (i readerInfo) Size() int64        { return i.size }
func (readerInfo) Mode() os.FileMode    { return 0o444 }
func (i readerInfo) ModTime() time.Time { return i.mod }
func (readerInfo) IsDir() bool          { return false }
func (readerInfo) Sys() any             { return nil }

// readerFile is an open readerFs file.
type readerFile struct {
	ra   io.ReaderAt
	info readerInfo
	off  int64
}

var _ afero.File = (*readerFile)(nil)

func (f *readerFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.info.size {
		return 0, io.EOF
	}
	if rest := f.info.size - off; int64(len(p)) > rest {
		n, err := f.ra.ReadAt(p[:rest], off)
		if err == nil {
			err = io.EOF
		}
		return n, err //nolint:wrapcheck // io.ReaderAt contract
	}
	return f.ra.ReadAt(p, off) //nolint:wrapcheck // io.ReaderAt contract
}

func (f *readerFile) Read(p []byte) (int, error) {
	n, err := f.ReadAt(p, f.off)
	f.off += int64(n)
	if n > 0 && errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

func (f *readerFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.off
	case io.SeekEnd:
		offset += f.info.size
	default:
		return 0, syscall.EINVAL
	}
	if offset < 0 {
		return 0, syscall.EINVAL
	}
	f.off = offset
	return offset, nil
}

func (f *readerFile) Close() error {
	if c, ok := f.ra.(io.Closer); ok {
		return c.Close() //nolint:wrapcheck // closes the member stream
	}
	return nil
}

func (f *readerFile) Name() string               { return f.info.name }
func (f *readerFile) Stat() (os.FileInfo, error) { return f.info, nil }
func (*readerFile) Sync() error                  { return nil }
func (f *readerFile) Readdir(int) ([]os.FileInfo, error) {
	return nil, &os.PathError{Op: "readdir", Path: f.info.name, Err: syscall.ENOTDIR}
}

func (f *readerFile) Readdirnames(int) ([]string, error) {
	return nil, &os.PathError{Op: "readdir", Path: f.info.name, Err: syscall.ENOTDIR}
}

func (f *readerFile) Write([]byte) (int, error) { return 0, readOnly("write", f.info.name) }

func (f *readerFile) WriteAt([]byte, int64) (int, error) { return 0, readOnly("write", f.info.name) }

func (f *readerFile) WriteString(string) (int, error) { return 0, readOnly("write", f.info.name) }

func (f *readerFile) Truncate(int64) error { return readOnly("truncate", f.info.name) }

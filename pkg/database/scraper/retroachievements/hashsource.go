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

package retroachievements

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// zipRewinds is how many times a compressed zip member is read again from
// its start to go back to an earlier offset before hashing gives up on it.
const zipRewinds = 4

// hashTarget is the file a row's hash is read from: a file on the file
// system, a member of a zip the index lists as a folder, or a file a
// platform serves by its source path.
type hashTarget struct {
	// open returns a file system holding the file, its path there and its
	// size. It is only called when the hash has to be computed.
	open func() (fs afero.Fs, p string, size int64, err error)
	// stat is what a stored hash was computed for; a stored hash is reused
	// while it matches. Empty never matches.
	stat string
}

// locate finds the file a row's path names. ok is false when there is no
// file to hash.
func (r *run) locate(ctx context.Context, p string, method hashMethod) (hashTarget, bool) {
	if platforms.IsSourcePath(p) {
		return r.sourceTarget(ctx, p, method)
	}
	st, err := r.fs.Stat(p)
	if err != nil {
		if zipPath, inner, ok := helpers.SplitZipPath(p); ok {
			return r.zipTarget(zipPath, inner)
		}
		return hashTarget{}, false
	}
	if st.IsDir() || st.Size() <= 0 {
		return hashTarget{}, false
	}
	stat := statText(st)
	if strings.EqualFold(path.Ext(p), ".cue") {
		// The hash comes from the track the sheet names, so a changed track
		// must not reuse it.
		_, dataPath, cerr := cueData(r.fs, p)
		if cerr != nil {
			return hashTarget{}, false
		}
		dst, serr := r.fs.Stat(dataPath)
		if serr != nil || dst.IsDir() {
			return hashTarget{}, false
		}
		stat += "|" + statText(dst)
	}
	return hashTarget{
		stat: stat,
		open: func() (afero.Fs, string, int64, error) { return r.fs, p, st.Size(), nil },
	}, true
}

// zipTarget is a member of a zip. The archive's size and modification time
// stand for the member's, and for a cue sheet's track beside it.
func (r *run) zipTarget(zipPath, inner string) (hashTarget, bool) {
	st, err := r.fs.Stat(zipPath)
	if err != nil || st.IsDir() || inner == "" {
		return hashTarget{}, false
	}
	stat := "zip:" + statText(st)
	return hashTarget{
		stat: stat,
		open: func() (afero.Fs, string, int64, error) {
			zfs, err := r.openZip(zipPath, stat)
			if err != nil {
				return nil, "", 0, err
			}
			name := "/" + inner
			mst, err := zfs.Stat(name)
			if err != nil {
				return nil, "", 0, err
			}
			return zfs, name, mst.Size(), nil
		},
	}, true
}

// openedZip is the archive the run read last. Rows of one archive are
// scraped together, so its directory is read once for all of them.
type openedZip struct {
	file afero.File
	fs   *readerFs
	path string
	stat string
}

func (r *run) openZip(zipPath, stat string) (*readerFs, error) {
	if z := r.zip; z != nil && z.path == zipPath && z.stat == stat {
		return z.fs, nil
	}
	r.closeZip()
	f, err := r.fs.Open(zipPath)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat zip: %w", err)
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("read zip: %w", err)
	}
	zfs := &readerFs{files: make(map[string]readerEntry, len(zr.File))}
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || zf.UncompressedSize64 > 1<<40 {
			continue
		}
		member := zf
		zfs.files[path.Clean("/"+zf.Name)] = readerEntry{
			size:    int64(zf.UncompressedSize64), //nolint:gosec // bounded above
			modTime: zf.Modified,
			open:    func() (io.ReaderAt, error) { return memberReader(f, member) },
		}
	}
	r.zip = &openedZip{path: zipPath, stat: stat, file: f, fs: zfs}
	return zfs, nil
}

func (r *run) closeZip() {
	if r.zip == nil {
		return
	}
	if err := r.zip.file.Close(); err != nil {
		log.Debug().Err(err).Str("path", r.zip.path).Msg("retroachievements: close zip")
	}
	r.zip = nil
}

// memberReader reads a zip member at any offset. A stored member is read
// straight from the archive. A compressed one is read forward, and going
// back starts it again from the beginning, a few times at most.
func memberReader(archive io.ReaderAt, zf *zip.File) (io.ReaderAt, error) {
	if zf.Method == zip.Store {
		off, err := zf.DataOffset()
		if err != nil {
			return nil, fmt.Errorf("zip member offset: %w", err)
		}
		return io.NewSectionReader(archive, off, int64(zf.UncompressedSize64)), nil //nolint:gosec // bounded by caller
	}
	return &streamReader{zf: zf}, nil
}

// streamReader reads a compressed zip member forward.
type streamReader struct {
	zf      *zip.File
	rc      io.ReadCloser
	pos     int64
	rewinds int
}

func (s *streamReader) ReadAt(p []byte, off int64) (int, error) {
	if s.rc == nil || off < s.pos {
		if s.rc != nil {
			if s.rewinds >= zipRewinds {
				return 0, errNoHash
			}
			s.rewinds++
			_ = s.rc.Close()
		}
		rc, err := s.zf.Open()
		if err != nil {
			return 0, fmt.Errorf("open zip member: %w", err)
		}
		s.rc, s.pos = rc, 0
	}
	if skip := off - s.pos; skip > 0 {
		n, err := io.CopyN(io.Discard, s.rc, skip)
		s.pos += n
		if err != nil {
			return 0, eof(err)
		}
	}
	n, err := io.ReadFull(s.rc, p)
	s.pos += int64(n)
	if err != nil {
		return n, eof(err)
	}
	return n, nil
}

func (s *streamReader) Close() error {
	if s.rc == nil {
		return nil
	}
	err := s.rc.Close()
	s.rc = nil
	if err != nil {
		return fmt.Errorf("close zip member: %w", err)
	}
	return nil
}

// eof reports a short read the way io.ReaderAt does.
func eof(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return io.EOF
	}
	return err
}

// discMethod reports whether a file is hashed as a disc, which reads it
// at random offsets.
func discMethod(method hashMethod, ext string) bool {
	switch method {
	case hashPSX, hashPS2, hashSegaCD, hashNeoGeoCD:
		return true
	case hashPSP:
		return ext != ".pbp"
	default:
		return false
	}
}

// sourceTarget is a file a platform serves by its source path. Only its
// first 64 MiB can be read, so disc images are not hashed. A source file
// has no modification time, so its size alone stands for it.
func (r *run) sourceTarget(ctx context.Context, p string, method hashMethod) (hashTarget, bool) {
	if r.sourceFiles == nil || discMethod(method, strings.ToLower(path.Ext(p))) {
		return hashTarget{}, false
	}
	id, segments, err := platforms.SourceLocation(p)
	if err != nil || len(segments) == 0 {
		return hashTarget{}, false
	}
	name := segments[len(segments)-1]
	listed := r.sourceSize(ctx, id, segments)
	if listed == 0 {
		return hashTarget{}, false
	}
	stat := ""
	if listed > 0 {
		stat = "source:" + strconv.FormatInt(listed, 10)
	}
	return hashTarget{
		stat: stat,
		open: func() (afero.Fs, string, int64, error) {
			data, err := r.sourceFiles.ReadSourceFile(ctx, p, hashMaxBytes)
			if err != nil {
				return nil, "", 0, fmt.Errorf("read source file: %w", err)
			}
			size := int64(len(data))
			if size > hashMaxBytes {
				// Only the start was read; the rules that need the size
				// need the listed one.
				if listed < 0 {
					return nil, "", 0, errNoHash
				}
				data, size = data[:hashMaxBytes], listed
			}
			if size == 0 {
				return nil, "", 0, errNoHash
			}
			fp := "/" + name
			var rd io.ReaderAt = bytes.NewReader(data)
			if size > int64(len(data)) {
				rd = prefixReader(data)
			}
			return &readerFs{files: map[string]readerEntry{fp: {
				size: size,
				open: func() (io.ReaderAt, error) { return rd, nil },
			}}}, fp, size, nil
		},
	}, true
}

// prefixReader is the start of a longer file. A read past it has no data to
// return, so it declines the hash rather than reading as the file's end.
type prefixReader []byte

func (b prefixReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(b)) {
		return 0, errNoHash
	}
	n := copy(p, b[off:])
	if n < len(p) {
		return n, errNoHash
	}
	return n, nil
}

// sourceSize is a source file's size from its folder's listing, read once
// per folder for the run. It is -1 when the listing has no size for it, and
// 0 when the folder does not list it as a file.
func (r *run) sourceSize(ctx context.Context, id string, segments []string) int64 {
	if r.sourceDirs == nil {
		return -1
	}
	parent := segments[:len(segments)-1]
	dir := platforms.SourceScheme + "://" + id
	if len(parent) > 0 {
		var err error
		dir, err = virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, id, parent)
		if err != nil {
			return -1
		}
	}
	entries, ok := r.sourceListings[dir]
	if !ok {
		var err error
		entries, err = r.sourceDirs.ReadSourceDir(ctx, dir)
		if err != nil {
			log.Debug().Err(err).Msg("retroachievements: list source folder")
			entries = nil
		}
		if r.sourceListings == nil {
			r.sourceListings = make(map[string][]platforms.SourceEntry)
		}
		r.sourceListings[dir] = entries
	}
	if entries == nil {
		return -1
	}
	name := segments[len(segments)-1]
	for _, e := range entries {
		if e.Name == name && !e.Dir {
			return e.Size
		}
	}
	return 0
}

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

func (*readerFs) Name() string { return "retroachievements-reader" }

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

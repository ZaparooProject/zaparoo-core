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
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// SourceMaxBytes is the most of a file served by source path that is read.
// The platform returns a file's bytes in one piece, so a bigger file is
// only partly readable.
const SourceMaxBytes = 64 << 20

// zipRewinds is how many times a compressed zip member is read again from
// its start to go back to an earlier offset before the read gives up.
const zipRewinds = 4

// ErrUnreadable is a read of bytes a file has but that cannot be read: past
// the part of a served file that was read, or too far back in a compressed
// zip member.
var ErrUnreadable = errors.New("file bytes cannot be read")

// Kind is where a file a row names is read from.
type Kind int

const (
	// KindFile is a file on the file system.
	KindFile Kind = iota
	// KindZipMember is a member of a zip the index lists as a folder.
	KindZipMember
	// KindSource is a file a platform serves by its source path.
	KindSource
)

// Target is the file a row's path names.
type Target struct {
	open func() (*Opened, error)
	// Name is the file's base name.
	Name string
	// Stat is what a stored hash was computed for; a stored hash is reused
	// while it matches. Empty never matches.
	Stat string
	// Size is the file's size, -1 when unknown.
	Size int64
	Kind Kind
	Dir  bool
}

// Open opens the file for reading. The caller closes it.
func (t *Target) Open() (*Opened, error) {
	if t.open == nil {
		return nil, ErrUnreadable
	}
	return t.open()
}

// Opened is an open Target: a file system holding the file, its path there
// and its size.
type Opened struct {
	FS      afero.Fs
	release func()
	Path    string
	Size    int64
}

// Close releases what Open held.
func (o *Opened) Close() {
	if o.release != nil {
		o.release()
		o.release = nil
	}
}

// Locator finds the files rows name. It keeps the zip it read last open, so
// the rows of one archive read its directory once, and reads one served
// file at a time, so only one is held in memory. It is safe for concurrent
// use.
type Locator struct {
	fs       afero.Fs
	files    platforms.SourceFileReader
	dirs     platforms.SourceRootReader
	listings map[string][]platforms.SourceEntry
	zip      *openedZip
	mu       syncutil.Mutex
	sourceMu syncutil.Mutex
}

// NewLocator returns a Locator over fs and, when pl serves files by source
// path, over those too. pl may be nil.
func NewLocator(fs afero.Fs, pl platforms.Platform) *Locator {
	l := &Locator{fs: fs}
	if files, ok := pl.(platforms.SourceFileReader); ok {
		l.files = files
	}
	if dirs, ok := pl.(platforms.SourceRootReader); ok {
		l.dirs = dirs
	}
	return l
}

// Close closes the zip held open. A file still open closes it when it is
// closed.
func (l *Locator) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if z := l.zip; z != nil {
		l.zip = nil
		if z.refs == 0 {
			z.close()
		}
	}
}

// Locate finds the file p names. ok is false when there is none.
func (l *Locator) Locate(ctx context.Context, p string) (Target, bool) {
	if platforms.IsSourcePath(p) {
		return l.source(ctx, p)
	}
	st, err := l.fs.Stat(p)
	if err != nil {
		if zipPath, inner, ok := helpers.SplitZipPath(p); ok {
			return l.member(zipPath, inner)
		}
		return Target{}, false
	}
	t := Target{Name: path.Base(p), Kind: KindFile}
	if st.IsDir() {
		t.Dir = true
		return t, true
	}
	t.Size, t.Stat = st.Size(), StatText(st)
	t.open = func() (*Opened, error) { return &Opened{FS: l.fs, Path: p, Size: st.Size()}, nil }
	return t, true
}

// StatText is a file's size and modification time.
func StatText(st os.FileInfo) string {
	return strconv.FormatInt(st.Size(), 10) + ":" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
}

// member is a member of a zip. The archive's size and modification time
// stand for the member's.
func (l *Locator) member(zipPath, inner string) (Target, bool) {
	st, err := l.fs.Stat(zipPath)
	if err != nil || st.IsDir() || inner == "" {
		return Target{}, false
	}
	stat := "zip:" + StatText(st)
	z, err := l.acquireZip(zipPath, stat)
	if err != nil {
		log.Debug().Err(err).Str("path", zipPath).Msg("scraper: zip not read")
		return Target{}, false
	}
	name := path.Clean("/" + inner)
	e, ok := z.fs.files[name]
	l.releaseZip(z)
	if !ok {
		return Target{}, false
	}
	return Target{
		Name: path.Base(name), Stat: stat, Size: e.size, Kind: KindZipMember,
		open: func() (*Opened, error) {
			z, err := l.acquireZip(zipPath, stat)
			if err != nil {
				return nil, err
			}
			return &Opened{FS: z.fs, Path: name, Size: e.size, release: func() { l.releaseZip(z) }}, nil
		},
	}, true
}

// openedZip is an archive held open, closed once it is no longer the
// Locator's and nothing reads it.
type openedZip struct {
	file afero.File
	fs   *readerFs
	path string
	stat string
	refs int
}

func (z *openedZip) close() {
	if err := z.file.Close(); err != nil {
		log.Debug().Err(err).Str("path", z.path).Msg("scraper: close zip")
	}
}

func (l *Locator) acquireZip(zipPath, stat string) (*openedZip, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if z := l.zip; z != nil && z.path == zipPath && z.stat == stat {
		z.refs++
		return z, nil
	}
	z, err := openZip(l.fs, zipPath, stat)
	if err != nil {
		return nil, err
	}
	if old := l.zip; old != nil && old.refs == 0 {
		old.close()
	}
	z.refs = 1
	l.zip = z
	return z, nil
}

func (l *Locator) releaseZip(z *openedZip) {
	l.mu.Lock()
	defer l.mu.Unlock()
	z.refs--
	if z.refs == 0 && z != l.zip {
		z.close()
	}
}

func openZip(fs afero.Fs, zipPath, stat string) (*openedZip, error) {
	f, err := fs.Open(zipPath)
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
	return &openedZip{path: zipPath, stat: stat, file: f, fs: zfs}, nil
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
				return 0, ErrUnreadable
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

// source is a file a platform serves by its source path. Its size comes
// from its folder's listing, and a source file has no modification time, so
// its size alone stands for it.
func (l *Locator) source(ctx context.Context, p string) (Target, bool) {
	id, segments, err := platforms.SourceLocation(p)
	if err != nil || len(segments) == 0 {
		return Target{}, false
	}
	name := segments[len(segments)-1]
	listed, dir, ok := l.sourceEntry(ctx, id, segments)
	if !ok {
		return Target{}, false
	}
	t := Target{Name: name, Kind: KindSource, Size: listed, Dir: dir}
	if dir {
		t.Size = 0
		return t, true
	}
	if listed > 0 {
		t.Stat = "source:" + strconv.FormatInt(listed, 10)
	}
	if l.files == nil {
		return t, true
	}
	t.open = func() (*Opened, error) {
		l.sourceMu.Lock()
		o, err := l.readSource(ctx, p, name, listed)
		if err != nil {
			l.sourceMu.Unlock()
			return nil, err
		}
		o.release = l.sourceMu.Unlock
		return o, nil
	}
	return t, true
}

func (l *Locator) readSource(ctx context.Context, p, name string, listed int64) (*Opened, error) {
	data, err := l.files.ReadSourceFile(ctx, p, SourceMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("read source file: %w", err)
	}
	size := int64(len(data))
	if size > SourceMaxBytes {
		// Only the start was read; reads past it need the listed size.
		if listed < 0 {
			return nil, ErrUnreadable
		}
		data, size = data[:SourceMaxBytes], listed
	}
	if size == 0 {
		return nil, ErrUnreadable
	}
	fp := "/" + name
	var rd io.ReaderAt = bytes.NewReader(data)
	if size > int64(len(data)) {
		rd = prefixReader(data)
	}
	return &Opened{
		FS: &readerFs{files: map[string]readerEntry{fp: {
			size: size,
			open: func() (io.ReaderAt, error) { return rd, nil },
		}}},
		Path: fp,
		Size: size,
	}, nil
}

// prefixReader is the start of a longer file. A read past it has no data to
// return, so it fails rather than reading as the file's end.
type prefixReader []byte

func (b prefixReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(b)) {
		return 0, ErrUnreadable
	}
	n := copy(p, b[off:])
	if n < len(p) {
		return n, ErrUnreadable
	}
	return n, nil
}

// sourceEntry is a source file's size and whether it is a folder, from its
// folder's listing, read once per folder. The size is -1 when the listing
// has none for it, and ok is false when the folder does not list it.
func (l *Locator) sourceEntry(ctx context.Context, id string, segments []string) (size int64, dir, ok bool) {
	if l.dirs == nil {
		return -1, false, true
	}
	parent := segments[:len(segments)-1]
	folder := platforms.SourceScheme + "://" + id
	if len(parent) > 0 {
		var err error
		folder, err = virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, id, parent)
		if err != nil {
			return -1, false, true
		}
	}
	entries := l.listing(ctx, folder)
	if entries == nil {
		return -1, false, true
	}
	name := segments[len(segments)-1]
	for _, e := range entries {
		if e.Name != name {
			continue
		}
		if e.Dir {
			return 0, true, true
		}
		if e.Size == 0 {
			return 0, false, false
		}
		return max(e.Size, -1), false, true
	}
	return 0, false, false
}

func (l *Locator) listing(ctx context.Context, folder string) []platforms.SourceEntry {
	l.mu.Lock()
	entries, ok := l.listings[folder]
	l.mu.Unlock()
	if ok {
		return entries
	}
	entries, err := l.dirs.ReadSourceDir(ctx, folder)
	if err != nil {
		log.Debug().Err(err).Msg("scraper: list source folder")
		entries = nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listings == nil {
		l.listings = make(map[string][]platforms.SourceEntry)
	}
	l.listings[folder] = entries
	return entries
}

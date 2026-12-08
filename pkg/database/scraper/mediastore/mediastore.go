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

// Package mediastore keeps the artwork, videos and manuals a scraper
// downloads under its own folder of the image folder. A download streams to a
// temporary file that only becomes the stored file once its type is checked,
// and files no row points at any more are removed after the rows are saved.
package mediastore

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// MinBytes rejects the short text replies servers send in place of a file.
const MinBytes = 64

var (
	// ErrLowSpace stops downloads that would eat into the free-space reserve.
	ErrLowSpace = errors.New("scraper: image folder is low on space")
	// ErrBadMedia is a reply that is not the file it claims to be.
	ErrBadMedia = errors.New("scraper: unusable media")
)

// writeBufferSize is how much of a download is held before it is written. A
// reply arrives in network-sized pieces, a TLS record being at most 16 KiB,
// and writing each piece as it came made one write call per piece. On
// MiSTer's sync-mounted card every write call is flushed before it returns
// and costs about the same small or large, so a typical image now goes to
// the card in one or two writes instead of dozens.
const writeBufferSize = 256 << 10

//nolint:gochecknoglobals // reused download buffers
var writeBuffers = sync.Pool{New: func() any { return bufio.NewWriterSize(nil, writeBufferSize) }}

// writerOnly hides a file's ReadFrom from bufio.Writer, which hands a copy
// straight to the file's own ReadFrom once its buffer is empty: for a reply
// body that is a small-buffer copy again, one write per read.
type writerOnly struct{ io.Writer }

// FreeSpaceFloor is the free space a download must leave. A variable so
// tests can lower it.
var FreeSpaceFloor = uint64(config.MinFreeDiskBytes)

// fileTypes are the formats kept, by sniffed content type.
var fileTypes = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/webp":      ".webp",
	"image/gif":       ".gif",
	"video/mp4":       ".mp4",
	"video/webm":      ".webm",
	"application/pdf": ".pdf",
}

// Accepts reports whether a sniffed content type suits a media kind.
type Accepts func(mime string) bool

// Image accepts image files.
func Image(mime string) bool { return strings.HasPrefix(mime, "image/") }

// Video accepts video files.
func Video(mime string) bool { return strings.HasPrefix(mime, "video/") }

// PDF accepts PDF files.
func PDF(mime string) bool { return mime == "application/pdf" }

// Fetch downloads one file into w and returns its first bytes, for type
// sniffing, and the size written. On error w may hold a partial copy, which
// is discarded.
type Fetch func(w io.Writer) (head []byte, n int64, err error)

// Store is one scraper's media folder for one run.
type Store struct {
	fs        afero.Fs
	freeSpace func(string) (uint64, error)
	// touched holds the slash folders, under root, this run saved into.
	touched map[string]struct{}
	root    string
	dirName string
	mu      syncutil.Mutex
}

// New returns a store for files under root, the dirName folder of the image
// folder. A nil freeSpace skips the free-space check.
func New(fs afero.Fs, root, dirName string, freeSpace func(string) (uint64, error)) *Store {
	return &Store{fs: fs, root: root, dirName: dirName, freeSpace: freeSpace}
}

// PropertyText is the text a media property stores for a file at rel, the
// slash path Save or Cached returned.
func (s *Store) PropertyText(rel string) string {
	return config.ImagePath(s.dirName + "/" + rel)
}

// Folder is the images:// folder every PropertyText of the store is under,
// for ScrapeWrite.DropOwnArt.
func (s *Store) Folder() string {
	return config.ImagePath(s.dirName) + "/"
}

// Dropping records the folders of the store's files that props name, so
// CleanDirs also looks at them. A write that sets DropOwnArt passes the
// row's stored properties, so the files of the art it drops go too.
func (s *Store) Dropping(props []database.MediaProperty) {
	folder := s.Folder()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range props {
		rel, ok := strings.CutPrefix(props[i].Text, folder)
		if !ok {
			continue
		}
		// A stored path is not trusted to stay under the folder.
		relDir := path.Dir(rel)
		if relDir == "." || relDir != path.Clean(relDir) || strings.Contains(relDir, `\`) ||
			!filepath.IsLocal(filepath.FromSlash(relDir)) {
			continue
		}
		if s.touched == nil {
			s.touched = map[string]struct{}{}
		}
		s.touched[relDir] = struct{}{}
	}
}

// Cached returns the slash path of a stored file named stem, with an
// extension of an accepted type, in relDir.
func (s *Store) Cached(relDir, stem string, accepts Accepts) (string, bool) {
	dir := filepath.Join(s.root, filepath.FromSlash(relDir))
	for mime, ext := range fileTypes {
		if !accepts(mime) {
			continue
		}
		if st, err := s.fs.Stat(filepath.Join(dir, stem+ext)); err == nil && st.Size() > 0 {
			return relDir + "/" + stem + ext, true
		}
	}
	return "", false
}

// HasSpace reports whether the folder still keeps FreeSpaceFloor free. Once
// it does not, downloads stop for the run.
func (s *Store) HasSpace() bool {
	if s.freeSpace == nil {
		return true
	}
	free, err := s.freeSpace(s.root)
	if err != nil || free >= FreeSpaceFloor {
		return true
	}
	log.Warn().Uint64("freeMB", free/(1024*1024)).Msg("scraper: not enough free space for media")
	return false
}

// Save downloads a file into relDir as stem with the extension of its sniffed
// type and returns its slash path. A reply that is too short, of an unknown
// type or of a type accepts refuses is ErrBadMedia. An older file in relDir
// stays until CleanDirs, since another row may still point at it.
func (s *Store) Save(relDir, stem string, accepts Accepts, fetch Fetch) (string, error) {
	return s.store(relDir, stem, accepts, 0, fetch)
}

// SaveImage is Save for a server that only sends full-size images: an image
// larger than maxSide on either side is scaled down to fit before it is
// stored, in its own format. A maxSide of zero or less keeps every image as
// sent.
func (s *Store) SaveImage(relDir, stem string, maxSide int, fetch Fetch) (string, error) {
	return s.store(relDir, stem, Image, maxSide, fetch)
}

func (s *Store) store(relDir, stem string, accepts Accepts, maxSide int, fetch Fetch) (string, error) {
	if !s.HasSpace() {
		return "", ErrLowSpace
	}
	dir := filepath.Join(s.root, filepath.FromSlash(relDir))
	if err := s.fs.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmpFile, err := afero.TempFile(s.fs, dir, stem+".*.part")
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmp := tmpFile.Name()
	buffered, ok := writeBuffers.Get().(*bufio.Writer)
	if !ok {
		buffered = bufio.NewWriterSize(nil, writeBufferSize)
	}
	buffered.Reset(writerOnly{tmpFile})
	head, n, err := fetch(buffered)
	if flushErr := buffered.Flush(); err == nil && flushErr != nil {
		err = fmt.Errorf("write %s: %w", tmp, flushErr)
	}
	buffered.Reset(nil)
	writeBuffers.Put(buffered)
	if closeErr := tmpFile.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("write %s: %w", tmp, closeErr)
	}
	ext, err := s.check(accepts, head, n, err)
	if err == nil && maxSide > 0 {
		err = shrinkFile(s.fs, tmp, http.DetectContentType(head), maxSide)
	}
	if err != nil {
		_ = s.fs.Remove(tmp)
		return "", err
	}
	final := filepath.Join(dir, stem+ext)
	if err := s.fs.Rename(tmp, final); err != nil {
		_ = s.fs.Remove(tmp)
		return "", fmt.Errorf("replace %s: %w", final, err)
	}
	s.mu.Lock()
	if s.touched == nil {
		s.touched = map[string]struct{}{}
	}
	s.touched[relDir] = struct{}{}
	s.mu.Unlock()
	return relDir + "/" + stem + ext, nil
}

// check vets a finished download and returns its file extension. The file
// is already on disk, so the free-space check is that the reserve is still
// intact.
func (s *Store) check(accepts Accepts, head []byte, n int64, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if n < MinBytes {
		return "", fmt.Errorf("%w: short reply", ErrBadMedia)
	}
	mime := http.DetectContentType(head)
	ext, ok := fileTypes[mime]
	if !ok {
		return "", fmt.Errorf("%w: unsupported file type", ErrBadMedia)
	}
	if !accepts(mime) {
		return "", fmt.Errorf("%w: %s is not the kind asked for", ErrBadMedia, mime)
	}
	if !s.HasSpace() {
		return "", ErrLowSpace
	}
	return ext, nil
}

// Forget drops the record of the folders saved into, such as when the rows
// were not saved and no file may be cleaned up.
func (s *Store) Forget() {
	_ = s.takeDirs()
}

func (s *Store) takeDirs() map[string]struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirs := s.touched
	s.touched = nil
	return dirs
}

// CleanDirs removes the files no row points at from the folders saved into
// since the last call: copies a newer file or size replaced, and leftovers
// of an interrupted download. Call it only after the rows are saved. Two rows
// for one game can use different files, so a file is kept while any media,
// title or folder property names it.
func (s *Store) CleanDirs(ctx context.Context, db database.MediaDBI) {
	dirs := s.takeDirs()
	if len(dirs) == 0 {
		return
	}
	texts, err := db.PropertyTextsWithPrefix(ctx, config.ImagePath(s.dirName)+"/")
	if err != nil {
		log.Warn().Err(err).Str("dir", s.dirName).Msg("scraper: unused media not cleaned up")
		return
	}
	used := make(map[string]struct{}, len(texts))
	for _, t := range texts {
		used[t] = struct{}{}
	}
	for relDir := range dirs {
		dir := filepath.Join(s.root, filepath.FromSlash(relDir))
		entries, err := afero.ReadDir(s.fs, dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if _, ok := used[s.PropertyText(relDir+"/"+e.Name())]; ok {
				continue
			}
			if err := s.fs.Remove(filepath.Join(dir, e.Name())); err != nil {
				log.Debug().Err(err).Msg("scraper: unused media not removed")
			}
		}
	}
}

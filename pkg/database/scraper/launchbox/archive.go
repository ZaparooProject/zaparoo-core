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

package launchbox

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/rs/zerolog/log"
)

const (
	// archiveName is the database archive's name, on the server and on disk.
	archiveName = "Metadata.zip"
	// etagName holds the stored archive's ETag, so an unchanged archive is
	// not downloaded again.
	etagName = "Metadata.etag"
	// archiveMaxBytes bounds the downloaded archive.
	archiveMaxBytes int64 = 2 << 30
	// etagMaxBytes bounds a stored ETag.
	etagMaxBytes = 1024
)

// errArchiveSpace means the archive would not fit on disk.
var errArchiveSpace = errors.New("launchbox: not enough free space for the database archive")

// fetchArchive returns the path of an up-to-date archive. An archive already
// on disk is checked with its ETag and kept when unchanged. When the server
// cannot be reached, a stored archive is used as it is.
func (r *run) fetchArchive(ctx context.Context) (string, error) {
	if err := r.fs.MkdirAll(r.archiveDir, 0o750); err != nil {
		return "", fmt.Errorf("launchbox: create archive folder: %w", err)
	}
	archive := filepath.Join(r.archiveDir, archiveName)
	etagPath := filepath.Join(r.archiveDir, etagName)
	stored := r.exists(archive)
	header := http.Header{}
	if stored {
		if etag := r.readETag(etagPath); etag != "" {
			header.Set("If-None-Match", etag)
		}
	}
	resp, err := r.meta.get(ctx, "/"+archiveName, "database archive", header)
	if err != nil {
		if stored && ctx.Err() == nil {
			log.Warn().Err(err).Msg("launchbox: database archive not updated, using the stored copy")
			return archive, nil
		}
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		if stored {
			log.Debug().Msg("launchbox: database archive unchanged")
			return archive, nil
		}
		return "", errors.New("launchbox: database archive: unexpected HTTP 304")
	}
	if err := r.archiveSpace(resp.ContentLength); err != nil {
		if stored {
			log.Warn().Err(err).Msg("launchbox: database archive not updated, using the stored copy")
			return archive, nil
		}
		return "", err
	}
	part := archive + ".part"
	if err := r.writeArchive(resp, part); err != nil {
		_ = r.fs.Remove(part)
		if stored && ctx.Err() == nil {
			log.Warn().Err(err).Msg("launchbox: database archive not updated, using the stored copy")
			return archive, nil
		}
		return "", err
	}
	// The old ETag goes first, so a failed rename never pairs the old
	// archive with the new ETag.
	_ = r.fs.Remove(etagPath)
	if err := r.fs.Rename(part, archive); err != nil {
		_ = r.fs.Remove(part)
		return "", fmt.Errorf("launchbox: store database archive: %w", err)
	}
	if etag := strings.TrimSpace(resp.Header.Get("ETag")); validETag(etag) {
		if err := writeFile(r, etagPath, etag); err != nil {
			log.Debug().Err(err).Msg("launchbox: database archive ETag not stored")
		}
	}
	log.Info().Int64("bytes", resp.ContentLength).Msg("launchbox: database archive downloaded")
	return archive, nil
}

// archiveSpace checks that a download of size bytes, when the server says,
// leaves the free space floor.
func (r *run) archiveSpace(size int64) error {
	if size > archiveMaxBytes {
		return fmt.Errorf("%w (database archive, over %d bytes)", errTooLarge, archiveMaxBytes)
	}
	if size <= 0 || r.freeSpace == nil {
		return nil
	}
	free, err := r.freeSpace(r.archiveDir)
	if err != nil {
		// Unknown free space is not a reason to refuse.
		return nil //nolint:nilerr // the download itself still fails on a full disk
	}
	if free < uint64(size)+mediastore.FreeSpaceFloor {
		return errArchiveSpace
	}
	return nil
}

// writeArchive saves a reply to part and checks it is an archive with the
// database in it.
func (r *run) writeArchive(resp *http.Response, part string) error {
	f, err := r.fs.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("launchbox: create database archive: %w", err)
	}
	_, n, copyErr := copyLimited(resp.Body, "database archive", archiveMaxBytes, f)
	if closeErr := f.Close(); copyErr == nil && closeErr != nil {
		copyErr = fmt.Errorf("launchbox: write database archive: %w", closeErr)
	}
	if copyErr != nil {
		return copyErr
	}
	in, err := r.fs.Open(part)
	if err != nil {
		return fmt.Errorf("launchbox: check database archive: %w", err)
	}
	defer func() { _ = in.Close() }()
	zr, err := zip.NewReader(in, n)
	if err != nil {
		return fmt.Errorf("launchbox: database archive is not a zip file: %w", err)
	}
	rc, err := member(zr, metadataFile)
	if err != nil {
		return err
	}
	_ = rc.Close()
	return nil
}

// cleanArchive deletes the archive after a run on a platform with little
// storage to spare.
func (r *run) cleanArchive() {
	if !r.dropArchive {
		return
	}
	for _, name := range []string{archiveName, etagName, archiveName + ".part"} {
		if err := r.fs.Remove(filepath.Join(r.archiveDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Debug().Err(err).Str("file", name).Msg("launchbox: archive file not removed")
		}
	}
}

// forgetETag removes the stored ETag, so the next run downloads the archive
// whether or not the server's copy changed.
func (r *run) forgetETag() {
	p := filepath.Join(r.archiveDir, etagName)
	if err := r.fs.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Debug().Err(err).Msg("launchbox: archive ETag not removed")
	}
}

func (r *run) exists(p string) bool {
	st, err := r.fs.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func (r *run) readETag(p string) string {
	f, err := r.fs.Open(p)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, etagMaxBytes+1)
	n, _ := f.Read(buf)
	if n > etagMaxBytes {
		return ""
	}
	etag := strings.TrimSpace(string(buf[:n]))
	if !validETag(etag) {
		return ""
	}
	return etag
}

// validETag accepts a quoted or weak ETag of printable ASCII.
func validETag(etag string) bool {
	if etag == "" || len(etag) > etagMaxBytes {
		return false
	}
	for _, c := range etag {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func writeFile(r *run, p, content string) error {
	f, err := r.fs.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(p), err)
	}
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(p), err)
	}
	return nil
}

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

// Package filehash computes and stores the file hashes scrapers match by.
// Hashes are computed during a scrape, never while indexing, and are stored
// as properties with the file's size and modification time, so an unchanged
// file is not hashed again.
package filehash

import (
	"crypto/md5"  //nolint:gosec // game databases identify files by MD5
	"crypto/sha1" //nolint:gosec // game databases identify files by SHA1
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// MaxBytes is the largest file hashed. Bigger files match by name and size
// only.
const MaxBytes = 128 << 20

// Info is what a scraper knows about a row's file.
type Info struct {
	// Name is the file's base name.
	Name string
	// Stat is "size:unixnano", recorded with the hashes.
	Stat string
	// CRC, MD5 and SHA1 are lowercase hex, empty when not hashed.
	CRC  string
	MD5  string
	SHA1 string
	Size int64
	// Found is set when the file exists.
	Found bool
	// Dir is set when the path is a folder.
	Dir bool
	// Hashed is set when the hashes were computed now and need storing.
	Hashed bool
}

// HasHashes reports whether all three hashes are known.
func (info *Info) HasHashes() bool {
	return info.CRC != "" && info.MD5 != "" && info.SHA1 != ""
}

// PropText returns the text of the first property of one type.
func PropText(props []database.MediaProperty, value tags.TagValue) string {
	typeTag := tags.PropertyTypeTag(value)
	for i := range props {
		if props[i].TypeTag == typeTag {
			return strings.TrimSpace(props[i].Text)
		}
	}
	return ""
}

// Inspect stats a file and, when hashing is set, hashes it. Stored hashes
// are reused while the file's size and modification time are unchanged.
func Inspect(fs afero.Fs, p string, props []database.MediaProperty, hashing bool) Info {
	info := Info{Name: path.Base(p)}
	st, err := fs.Stat(p)
	if err != nil {
		return info
	}
	info.Found = true
	if st.IsDir() {
		info.Dir = true
		return info
	}
	info.Size = st.Size()
	info.Stat = strconv.FormatInt(st.Size(), 10) + ":" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	if !hashing || info.Size <= 0 || info.Size > MaxBytes {
		return info
	}
	if PropText(props, tags.TagPropertyHashStat) == info.Stat {
		info.CRC = PropText(props, tags.TagPropertyHashCRC32)
		info.MD5 = PropText(props, tags.TagPropertyHashMD5)
		info.SHA1 = PropText(props, tags.TagPropertyHashSHA1)
		if info.HasHashes() {
			return info
		}
	}
	if err := hashFile(fs, p, &info); err != nil {
		log.Debug().Err(err).Str("path", p).Msg("scraper: file not hashed")
		info.CRC, info.MD5, info.SHA1 = "", "", ""
	}
	return info
}

func hashFile(fs afero.Fs, p string, info *Info) error {
	f, err := fs.Open(p)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	c, m, s := crc32.NewIEEE(), md5.New(), sha1.New() //nolint:gosec // identification, not security
	n, err := io.Copy(io.MultiWriter(c, m, s), io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if n != info.Size {
		return errors.New("file changed while hashing")
	}
	info.CRC = hex.EncodeToString(c.Sum(nil))
	info.MD5 = hex.EncodeToString(m.Sum(nil))
	info.SHA1 = hex.EncodeToString(s.Sum(nil))
	info.Hashed = true
	return nil
}

// Props are the properties that record freshly computed hashes, nil when
// nothing was computed.
func (info *Info) Props() []database.MediaProperty {
	if !info.Hashed {
		return nil
	}
	prop := func(v tags.TagValue, text string) database.MediaProperty {
		return database.MediaProperty{TypeTag: tags.PropertyTypeTag(v), Text: text}
	}
	return []database.MediaProperty{
		prop(tags.TagPropertyHashCRC32, info.CRC),
		prop(tags.TagPropertyHashMD5, info.MD5),
		prop(tags.TagPropertyHashSHA1, info.SHA1),
		prop(tags.TagPropertyHashStat, info.Stat),
	}
}

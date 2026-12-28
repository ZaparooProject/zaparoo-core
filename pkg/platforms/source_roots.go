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

package platforms

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
)

// SourceScheme is the virtual path scheme of media in a source root: a media
// folder a host application granted to Core, which Core cannot open through
// the operating system. A path in one is source://<root id>/<dir>/.../<file>,
// the multi-segment virtual path form (see virtualpath.CreateVirtualPathSegments).
const SourceScheme = "source"

// SourceRootPath returns the path of the source root the host knows as
// reference, source://<id>. The ID is a hash of the reference, so it is
// stable for as long as the host keeps the same reference, including after
// access is lost and granted again, and it reveals nothing of the reference.
func SourceRootPath(reference string) string {
	sum := sha256.Sum256([]byte("zaparoo-host-source-v1\x00" + reference))
	return SourceScheme + "://" + hex.EncodeToString(sum[:])
}

// ErrNotSourcePath reports a path that is not a source root or a path below one.
var ErrNotSourcePath = errors.New("not a source root path")

// IsSourcePath reports whether path is a source root or a path below one.
func IsSourcePath(path string) bool {
	prefix := SourceScheme + "://"
	return len(path) > len(prefix) && strings.EqualFold(path[:len(prefix)], prefix)
}

// IsSourceScheme reports whether path is the bare source scheme or any path
// under it - unlike IsSourcePath, which requires a root id (a genuine
// reference), this also matches the bare scheme itself. media.browse's root
// discovery (BrowseVirtualSchemes) collapses every granted source root into
// one shared "source://" route the same way it already does for a flat
// virtual scheme, so the browse API needs to recognize that bare bucket as
// its own browsable path - an aggregated view across every granted root,
// not a reference to any one of them.
func IsSourceScheme(path string) bool {
	prefix := SourceScheme + "://"
	return len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix)
}

// SourceLocation splits a source root, or a path below one, into the root's
// ID and the decoded segments below it. A root has no segments. A path below
// a root must be in its canonical form.
func SourceLocation(path string) (id string, segments []string, err error) {
	if !IsSourcePath(path) {
		return "", nil, ErrNotSourcePath
	}
	rest := path[len(SourceScheme)+3:]
	if !strings.Contains(rest, "/") {
		return rest, nil, nil
	}
	parsed, err := virtualpath.ParseVirtualPathSegments(path)
	if err != nil {
		return "", nil, fmt.Errorf("parse source path %s: %w", path, err)
	}
	return parsed.ID, parsed.Segments, nil
}

// SourcePathBeside returns the path named by rel, a relative path of plain
// names, from the folder holding the file at path. A ".." part climbs, but
// never out of the root. Names are given decoded.
func SourcePathBeside(path, rel string) (string, error) {
	id, segments, err := SourceLocation(path)
	if err != nil {
		return "", err
	}
	if len(segments) == 0 {
		return "", ErrNotSourcePath
	}
	target := slices.Clone(segments[:len(segments)-1])
	for part := range strings.SplitSeq(rel, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(target) == 0 {
				return "", fmt.Errorf("%q climbs out of its source root: %w", rel, ErrNotSourcePath)
			}
			target = target[:len(target)-1]
		default:
			target = append(target, part)
		}
	}
	joined, err := virtualpath.CreateVirtualPathSegments(SourceScheme, id, target)
	if err != nil {
		return "", fmt.Errorf("join source path: %w", err)
	}
	return joined, nil
}

// FindSourceFile returns the path of the file at path as its folders spell
// it: a name that differs only in case is matched when there is no exact one.
// ok is false when there is no such file.
func FindSourceFile(ctx context.Context, reader SourceRootReader, path string) (found string, ok bool, err error) {
	id, segments, err := SourceLocation(path)
	if err != nil {
		return "", false, err
	}
	dir := SourceScheme + "://" + id
	for i, name := range segments {
		entries, readErr := reader.ReadSourceDir(ctx, dir)
		if readErr != nil {
			return "", false, fmt.Errorf("list source folder: %w", readErr)
		}
		wantDir := i < len(segments)-1
		match := ""
		for _, entry := range entries {
			if entry.Dir != wantDir {
				continue
			}
			if entry.Name == name {
				match = name
				break
			}
			if match == "" && strings.EqualFold(entry.Name, name) {
				match = entry.Name
			}
		}
		if match == "" {
			return "", false, nil
		}
		segments[i] = match
		if dir, err = virtualpath.CreateVirtualPathSegments(SourceScheme, id, segments[:i+1]); err != nil {
			return "", false, fmt.Errorf("join source path: %w", err)
		}
	}
	return dir, len(segments) > 0, nil
}

// SourceEntry is one entry of a source root directory.
type SourceEntry struct {
	// Name is the entry's own name, never a path.
	Name string
	// Size is the file size in bytes, or -1 when unknown.
	Size int64
	Dir  bool
}

// SourceRootReader is implemented by a platform whose media sits in source
// roots. Core treats a source root like a directory from RootDirs: it looks
// in it for the folders launchers declare, walks the matching system folders
// and indexes their files as source:// paths. The platform only lists and
// reads; it makes no decision about systems, media or identities.
//
// Launching is the platform's own: a launcher that matches a source:// path
// receives it and opens it through the host.
type SourceRootReader interface {
	// SourceRoots returns the source roots Core may index now, each made by
	// SourceRootPath. It is called once at the start of an index run.
	SourceRoots(ctx context.Context) ([]string, error)
	// ReadSourceDir lists one directory. path is a source root or a
	// directory below one, as a canonical multi-segment virtual path.
	ReadSourceDir(ctx context.Context, path string) ([]SourceEntry, error)
}

// SourceFileReader is implemented by a platform that can also return a source
// root file's bytes, not just list its directories: a separate, optional
// capability from SourceRootReader, since returning file content needs a real
// read of the host's data (e.g. through Binder on Android), not just a
// directory listing.
type SourceFileReader interface {
	// ReadSourceFile returns up to limit+1 bytes of the file at path (a
	// source root path below a root, never a bare root), so a caller can
	// detect an oversized file without reading all of it.
	ReadSourceFile(ctx context.Context, path string, limit int64) ([]byte, error)
}

// SourceFileCopier is implemented by a platform that can copy a whole source
// root file to a local file Core owns. It is for content Core must open by
// path itself, such as a music track played in-process, which is too large to
// return through ReadSourceFile.
type SourceFileCopier interface {
	// CopySourceFile writes the file at path (a source root path below a
	// root, never a bare root) to dest, replacing anything there. dest must
	// be a file in a directory Core owns.
	CopySourceFile(ctx context.Context, path, dest string) error
}

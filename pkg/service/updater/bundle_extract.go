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

// An app bundle cannot be pulled out member by member the way a lone binary
// is: the whole tree is what gets signed, so the whole tree has to land. The
// archive does decide names here, which is why every name is checked against
// a strict shape before any of it reaches the filesystem, and why the result
// is then judged by codesign rather than trusted for having unpacked cleanly.

package updater

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// maxBundleMembers bounds the walk. A Go app bundle has a handful of
	// entries; the limit is there so the walk terminates, not to fit closely.
	maxBundleMembers = 512

	// maxBundleSymlinkTarget caps a symlink's target, which is read into memory.
	maxBundleSymlinkTarget = 1024

	bundleDirPerm  = 0o755
	bundleFilePerm = 0o644
)

// bundleExtractLimits are the archive bounds, fields so tests can trip them
// without a fixture of the real size.
type bundleExtractLimits struct {
	members    int
	fileBytes  int64
	totalBytes int64
}

func defaultBundleExtractLimits() bundleExtractLimits {
	return bundleExtractLimits{
		members:    maxBundleMembers,
		fileBytes:  maxStagedFileBytes,
		totalBytes: maxArchiveInflatedBytes,
	}
}

type bundleMemberKind int

const (
	bundleMemberDir bundleMemberKind = iota
	bundleMemberFile
	bundleMemberSymlink
)

type bundleMember struct {
	file *zip.File
	// rel is the member's path below the bundle root, slash separated. The
	// root itself is "".
	rel  string
	kind bundleMemberKind
}

// extractBundleZip unpacks a bundle archive into dest, which must not exist
// yet. The archive must hold exactly one tree rooted at bundleDirName, and dest
// takes that root's place. On error dest may hold a partial tree; the caller
// removes it.
func extractBundleZip(
	ctx context.Context, r io.ReaderAt, size int64, dest string, limits bundleExtractLimits,
) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("%w: reading the update archive: %w", ErrArchiveRejected, err)
	}
	if len(zr.File) > limits.members {
		return fmt.Errorf("%w: more than %d members", ErrArchiveRejected, limits.members)
	}

	members, err := planBundleMembers(zr.File)
	if err != nil {
		return err
	}

	//nolint:gosec // dest is a sibling of the installed bundle, named by this package
	if mkErr := os.Mkdir(dest, bundleDirPerm); mkErr != nil {
		return fmt.Errorf("creating the staged app bundle: %w", mkErr)
	}

	remaining := limits.totalBytes
	var links []bundleMember
	for _, m := range members {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("unpacking the app bundle was cancelled: %w", ctxErr)
		}
		target := filepath.Join(dest, filepath.FromSlash(m.rel))
		switch m.kind {
		case bundleMemberDir:
			//nolint:gosec // rel passed validateBundleName, so target stays under dest
			if mkErr := os.MkdirAll(target, bundleDirPerm); mkErr != nil {
				return fmt.Errorf("creating %q in the staged app bundle: %w", m.rel, mkErr)
			}
		case bundleMemberFile:
			//nolint:gosec // rel passed validateBundleName, so target stays under dest
			if mkErr := os.MkdirAll(filepath.Dir(target), bundleDirPerm); mkErr != nil {
				return fmt.Errorf("creating the directory for %q: %w", m.rel, mkErr)
			}
			written, extractErr := extractBundleFile(ctx, m, target, min(limits.fileBytes, remaining))
			if extractErr != nil {
				return extractErr
			}
			remaining -= written
		case bundleMemberSymlink:
			links = append(links, m)
		}
	}

	// Links go last so no file is ever written through one, whatever order the
	// archive lists them in.
	for _, m := range links {
		linkTarget, linkErr := readBundleSymlink(m, remaining)
		if linkErr != nil {
			return linkErr
		}
		remaining -= int64(len(linkTarget))
		target := filepath.Join(dest, filepath.FromSlash(m.rel))
		//nolint:gosec // rel passed validateBundleName, so target stays under dest
		if mkErr := os.MkdirAll(filepath.Dir(target), bundleDirPerm); mkErr != nil {
			return fmt.Errorf("creating the directory for %q: %w", m.rel, mkErr)
		}
		if linkErr := os.Symlink(filepath.FromSlash(linkTarget), target); linkErr != nil {
			return fmt.Errorf("creating symlink %q in the staged app bundle: %w", m.rel, linkErr)
		}
	}

	exe := bundleExecutableIn(dest)
	info, err := os.Lstat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: no Contents/MacOS/%s file in it", ErrArchiveRejected, bundleExecutableName)
	}
	//nolint:gosec // the bundle's executable has to be executable
	if err := os.Chmod(exe, stagedBinaryPerm); err != nil {
		return fmt.Errorf("making the staged app executable: %w", err)
	}

	return syncBundleDirs(dest)
}

// syncBundleDirs flushes every directory in the staged tree, deepest first so
// each directory's entries are durable before its own entry in its parent is.
func syncBundleDirs(root string) error {
	var dirs []string
	//nolint:gosec // root is the staged bundle this package created and filled from validated names
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("listing the staged app bundle: %w", err)
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		if err := syncDir(dir); err != nil {
			return fmt.Errorf("flushing the staged app bundle: %w", err)
		}
	}
	return nil
}

// planBundleMembers checks every name before anything is written, so a bad
// member late in the archive cannot leave an early one on disk to be trusted.
func planBundleMembers(files []*zip.File) ([]bundleMember, error) {
	members := make([]bundleMember, 0, len(files))
	kinds := make(map[string]bundleMemberKind, len(files))
	// APFS is case-insensitive by default, so names that differ only in case
	// are the same file there.
	folded := make(map[string]string, len(files))
	for _, f := range files {
		name := f.Name
		mode := f.Mode()
		isDir := mode.IsDir() || strings.HasSuffix(name, "/")
		name = strings.TrimSuffix(name, "/")
		rel, err := validateBundleName(name)
		if err != nil {
			return nil, err
		}
		if isAppleDouble(rel) {
			// Extended attributes ditto carried along. They are not part of the
			// signed content, and codesign --strict refuses a bundle that has
			// them, so they are not recreated.
			continue
		}

		var kind bundleMemberKind
		switch {
		case isDir:
			kind = bundleMemberDir
		case mode&os.ModeSymlink != 0:
			kind = bundleMemberSymlink
		case mode.IsRegular():
			kind = bundleMemberFile
		default:
			return nil, fmt.Errorf("%w: %q is not a file, directory or symlink", ErrArchiveRejected, name)
		}
		if rel == "" && kind != bundleMemberDir {
			return nil, fmt.Errorf("%w: %q is not a directory", ErrArchiveRejected, bundleDirName)
		}

		key := strings.ToLower(rel)
		if previous, dup := folded[key]; dup {
			return nil, fmt.Errorf("%w: %q and %q name the same file", ErrArchiveRejected, previous, name)
		}
		folded[key] = name
		kinds[key] = kind
		members = append(members, bundleMember{file: f, rel: rel, kind: kind})
	}

	for _, m := range members {
		// Nothing may sit below a file or a symlink. Below a symlink it would be
		// written through the link; below a file it is simply contradictory.
		for parent := path.Dir(m.rel); parent != "." && parent != ""; parent = path.Dir(parent) {
			if kind, ok := kinds[strings.ToLower(parent)]; ok && kind != bundleMemberDir {
				return nil, fmt.Errorf("%w: %q is inside %q, which is not a directory",
					ErrArchiveRejected, m.rel, parent)
			}
		}
	}
	return members, nil
}

// validateBundleName checks an archive member name and returns its path below
// the bundle root. Names are printable ASCII in clean slash form, the first
// element is exactly bundleDirName, and nothing is absolute or climbs out.
func validateBundleName(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("%w: a member has no name", ErrArchiveRejected)
	}
	for i := range len(name) {
		if c := name[i]; c < 0x20 || c > 0x7e || c == '\\' {
			return "", fmt.Errorf("%w: member name %q has a character this build does not accept",
				ErrArchiveRejected, name)
		}
	}
	if strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return "", fmt.Errorf("%w: member name %q is not a clean relative path", ErrArchiveRejected, name)
	}
	for elem := range strings.SplitSeq(name, "/") {
		if elem == "." || elem == ".." {
			return "", fmt.Errorf("%w: member name %q is not a clean relative path", ErrArchiveRejected, name)
		}
	}
	if name == bundleDirName {
		return "", nil
	}
	rel, ok := strings.CutPrefix(name, bundleDirName+"/")
	if !ok {
		return "", fmt.Errorf("%w: %q is outside %s", ErrArchiveRejected, name, bundleDirName)
	}
	return rel, nil
}

func isAppleDouble(rel string) bool {
	return strings.HasPrefix(path.Base(rel), "._")
}

// extractBundleFile copies one regular file out of the archive. The archive
// chooses only whether it is executable; nothing else in its mode survives.
func extractBundleFile(ctx context.Context, m bundleMember, target string, limit int64) (int64, error) {
	if declared := m.file.FileInfo().Size(); declared > limit {
		return 0, fmt.Errorf("%w: %s declares %d bytes, over the %d byte limit",
			ErrArchiveRejected, m.rel, declared, limit)
	}
	perm := os.FileMode(bundleFilePerm)
	if m.file.Mode().Perm()&0o100 != 0 {
		perm = stagedBinaryPerm
	}

	rc, err := m.file.Open()
	if err != nil {
		return 0, fmt.Errorf("%w: reading %s: %w", ErrArchiveRejected, m.rel, err)
	}
	defer closeQuietly(rc, "app bundle archive member")

	//nolint:gosec // target is under the staged bundle; O_EXCL refuses anything already there
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return 0, fmt.Errorf("creating %q in the staged app bundle: %w", m.rel, err)
	}
	sink := &errWriter{dest: f}
	written, copyErr := io.Copy(sink, io.LimitReader(&ctxReader{ctx: ctx, source: rc}, limit+1))
	chmodErr := f.Chmod(perm)
	syncErr := f.Sync()
	closeErr := f.Close()
	switch {
	case copyErr != nil && ctx.Err() != nil:
		return 0, fmt.Errorf("unpacking the app bundle was cancelled: %w", ctx.Err())
	case copyErr != nil && sink.err != nil:
		return 0, fmt.Errorf("writing %q in the staged app bundle: %w", m.rel, sink.err)
	case copyErr != nil:
		return 0, fmt.Errorf("%w: extracting %s: %w", ErrArchiveRejected, m.rel, copyErr)
	case written > limit:
		return 0, fmt.Errorf("%w: %s is larger than the %d byte limit", ErrArchiveRejected, m.rel, limit)
	case chmodErr != nil:
		return 0, fmt.Errorf("setting permissions on %q in the staged app bundle: %w", m.rel, chmodErr)
	case syncErr != nil:
		return 0, fmt.Errorf("flushing %q in the staged app bundle: %w", m.rel, syncErr)
	case closeErr != nil:
		return 0, fmt.Errorf("closing %q in the staged app bundle: %w", m.rel, closeErr)
	}
	return written, nil
}

// readBundleSymlink reads a symlink member's target and refuses one that could
// lead anywhere but somewhere else inside the bundle.
//
// The check is lexical, which is exact here: no member may sit below a
// symlink, so every link's own parent is a real directory, and ".." is only
// allowed before the first ordinary element, so it only ever climbs real
// directories. Everything after that descends by name.
func readBundleSymlink(m bundleMember, remaining int64) (string, error) {
	limit := min(int64(maxBundleSymlinkTarget), remaining)
	if declared := m.file.FileInfo().Size(); declared > limit {
		return "", fmt.Errorf("%w: symlink %s declares a %d byte target", ErrArchiveRejected, m.rel, declared)
	}
	rc, err := m.file.Open()
	if err != nil {
		return "", fmt.Errorf("%w: reading %s: %w", ErrArchiveRejected, m.rel, err)
	}
	defer closeQuietly(rc, "app bundle archive member")
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return "", fmt.Errorf("%w: reading symlink %s: %w", ErrArchiveRejected, m.rel, err)
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("%w: symlink %s has an overlong target", ErrArchiveRejected, m.rel)
	}
	target := string(data)
	if err := checkBundleSymlinkTarget(m.rel, target); err != nil {
		return "", err
	}
	return target, nil
}

func checkBundleSymlinkTarget(rel, target string) error {
	reject := func(why string) error {
		return fmt.Errorf("%w: symlink %s -> %q %s", ErrArchiveRejected, rel, target, why)
	}
	if target == "" {
		return reject("is empty")
	}
	for i := range len(target) {
		if c := target[i]; c < 0x20 || c > 0x7e || c == '\\' {
			return reject("has a character this build does not accept")
		}
	}
	if strings.HasPrefix(target, "/") || path.Clean(target) != target {
		return reject("is not a clean relative path")
	}
	climbing := true
	for elem := range strings.SplitSeq(target, "/") {
		switch {
		case elem == ".":
			return reject("is not a clean relative path")
		case elem == ".." && !climbing:
			return reject("climbs after descending")
		case elem != "..":
			climbing = false
		}
	}
	// Resolved against the archive's own namespace, where the bundle root is
	// bundleDirName, so climbing past it is visible as leaving that prefix.
	resolved := path.Join(bundleDirName, path.Dir(rel), target)
	if !strings.HasPrefix(resolved, bundleDirName+"/") {
		return reject("leads outside the bundle")
	}
	return nil
}

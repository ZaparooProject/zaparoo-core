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

package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testBundleExe    = bundleDirName + "/Contents/MacOS/" + bundleExecutableName
	testBundlePlist  = bundleDirName + "/Contents/Info.plist"
	testBundleFwork  = bundleDirName + "/Contents/Frameworks/Lib.framework"
	testBundleFwLink = testBundleFwork + "/Versions/Current"
)

// bundleEntry is one member of a test bundle archive. A symlink carries its
// target as the body, which is how zip stores one.
type bundleEntry struct {
	name string
	body string
	mode fs.FileMode
}

func dirEntry(name string) bundleEntry {
	return bundleEntry{name: name + "/", mode: fs.ModeDir | 0o755}
}

func fileEntry(name, body string, mode fs.FileMode) bundleEntry {
	return bundleEntry{name: name, body: body, mode: mode}
}

func linkEntry(name, target string) bundleEntry {
	return bundleEntry{name: name, body: target, mode: fs.ModeSymlink | 0o755}
}

// minimalBundle is the smallest archive extraction accepts, with no symlinks so
// it runs the same on every host.
func minimalBundle(exe string) []bundleEntry {
	return []bundleEntry{
		dirEntry(bundleDirName),
		dirEntry(bundleDirName + "/Contents"),
		fileEntry(testBundlePlist, "<plist/>", 0o644),
		dirEntry(bundleDirName + "/Contents/MacOS"),
		fileEntry(testBundleExe, exe, 0o755),
	}
}

// fullBundle adds what a real signed bundle can carry: a framework with the
// usual Versions/Current links, resources, an AppleDouble file and _CodeSignature.
func fullBundle(exe string) []bundleEntry {
	return append(minimalBundle(exe),
		dirEntry(bundleDirName+"/Contents/Resources"),
		fileEntry(bundleDirName+"/Contents/Resources/icon.icns", "icon", 0o644),
		fileEntry(bundleDirName+"/Contents/Resources/._icon.icns", "xattr", 0o644),
		dirEntry(bundleDirName+"/Contents/_CodeSignature"),
		fileEntry(bundleDirName+"/Contents/_CodeSignature/CodeResources", "seal", 0o644),
		fileEntry(testBundleFwork+"/Versions/A/Lib", "lib", 0o755),
		linkEntry(testBundleFwLink, "A"),
		linkEntry(testBundleFwork+"/Lib", "Versions/Current/Lib"),
		linkEntry(bundleDirName+"/Contents/MacOS/helper", "../Frameworks/Lib.framework/Lib"),
	)
}

func bundleZipBytes(t testing.TB, entries []bundleEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		header := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		header.SetMode(e.mode)
		w, err := zw.CreateHeader(header)
		require.NoError(t, err)
		if e.body != "" {
			_, err = w.Write([]byte(e.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// extractBundleHarness puts dest beside a sentinel, so a write that escapes
// the bundle shows up as a change to the sentinel's directory.
type extractBundleHarness struct {
	root     string
	dest     string
	sentinel string
}

func newExtractBundleHarness(t *testing.T) *extractBundleHarness {
	t.Helper()
	root := t.TempDir()
	h := &extractBundleHarness{
		root:     root,
		dest:     filepath.Join(root, "Zaparoo Core.zaparoo-update-new.app"),
		sentinel: filepath.Join(root, "sentinel"),
	}
	require.NoError(t, os.WriteFile(h.sentinel, []byte("untouched"), 0o600))
	return h
}

func (h *extractBundleHarness) extract(t *testing.T, archive []byte, limits bundleExtractLimits) error {
	t.Helper()
	return extractBundleZip(context.Background(), bytes.NewReader(archive), int64(len(archive)), h.dest, limits)
}

// assertNothingEscaped checks the directory around dest holds only dest and
// the untouched sentinel.
func (h *extractBundleHarness) assertNothingEscaped(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(h.root)
	require.NoError(t, err)
	for _, e := range entries {
		switch e.Name() {
		case filepath.Base(h.dest), filepath.Base(h.sentinel):
		default:
			t.Errorf("extraction wrote %q outside the bundle", e.Name())
		}
	}
	assert.Equal(t, "untouched", readFileString(t, h.sentinel))
}

func TestExtractBundleZip_FullBundle(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("app bundles keep their symlinks, which Windows does not create unprivileged")
	}

	h := newExtractBundleHarness(t)
	require.NoError(t, h.extract(t, bundleZipBytes(t, fullBundle("new app")), defaultBundleExtractLimits()))
	h.assertNothingEscaped(t)

	exe := bundleExecutableIn(h.dest)
	assert.Equal(t, "new app", readFileString(t, exe))
	info, err := os.Lstat(exe)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	info, err = os.Lstat(filepath.Join(h.dest, "Contents", "Info.plist"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())

	lib := filepath.Join(h.dest, "Contents", "Frameworks", "Lib.framework", "Versions", "A", "Lib")
	info, err = os.Lstat(lib)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "an executable member keeps its execute bit")

	current := filepath.Join(h.dest, "Contents", "Frameworks", "Lib.framework", "Versions", "Current")
	target, err := os.Readlink(current)
	require.NoError(t, err)
	assert.Equal(t, "A", target)
	assert.Equal(t, "lib", readFileString(t, filepath.Join(h.dest, "Contents", "MacOS", "helper")),
		"a chain of links inside the bundle resolves")

	assert.NoFileExists(t, filepath.Join(h.dest, "Contents", "Resources", "._icon.icns"),
		"AppleDouble files are not part of the signed bundle")
}

func TestExtractBundleZip_MinimalBundleWithoutDirectoryEntries(t *testing.T) {
	t.Parallel()

	h := newExtractBundleHarness(t)
	archive := bundleZipBytes(t, []bundleEntry{
		fileEntry(testBundlePlist, "<plist/>", 0o644),
		fileEntry(testBundleExe, "new app", 0o600),
	})
	require.NoError(t, h.extract(t, archive, defaultBundleExtractLimits()))
	h.assertNothingEscaped(t)
	assert.Equal(t, "new app", readFileString(t, bundleExecutableIn(h.dest)))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(bundleExecutableIn(h.dest))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode().Perm()&0o100, "the bundle executable is always made executable")
	}
}

func TestExtractBundleZip_ModesAreNarrowed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}

	h := newExtractBundleHarness(t)
	archive := bundleZipBytes(t, append(minimalBundle("new app"),
		fileEntry(bundleDirName+"/Contents/Resources/setuid", "x", fs.ModeSetuid|0o4777),
		fileEntry(bundleDirName+"/Contents/Resources/world", "x", 0o666),
	))
	require.NoError(t, h.extract(t, archive, defaultBundleExtractLimits()))

	info, err := os.Lstat(filepath.Join(h.dest, "Contents", "Resources", "setuid"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky))
	info, err = os.Lstat(filepath.Join(h.dest, "Contents", "Resources", "world"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
}

func TestExtractBundleZip_Rejects(t *testing.T) {
	t.Parallel()

	withExtra := func(extra ...bundleEntry) []bundleEntry {
		return append(minimalBundle("new app"), extra...)
	}
	tests := map[string][]bundleEntry{
		"parent path":             withExtra(fileEntry("../evil", "x", 0o644)),
		"climb inside the bundle": withExtra(fileEntry(bundleDirName+"/../evil", "x", 0o644)),
		"dot element":             withExtra(fileEntry(bundleDirName+"/./Contents/x", "x", 0o644)),
		"double slash":            withExtra(fileEntry(bundleDirName+"//Contents/x", "x", 0o644)),
		"absolute path":           withExtra(fileEntry("/tmp/evil", "x", 0o644)),
		"backslash":               withExtra(fileEntry(bundleDirName+`\..\..\evil`, "x", 0o644)),
		"non-ascii name":          withExtra(fileEntry(bundleDirName+"/Contents/évil", "x", 0o644)),
		"control character":       withExtra(fileEntry(bundleDirName+"/Contents/a\nb", "x", 0o644)),
		"extra top-level dir":     withExtra(fileEntry("Other.app/Contents/MacOS/x", "x", 0o755)),
		"extra top-level file":    withExtra(fileEntry("README.txt", "x", 0o644)),
		"resource fork tree":      withExtra(fileEntry("__MACOSX/Zaparoo Core.app/._Contents", "x", 0o644)),
		"prefix lookalike":        withExtra(fileEntry(bundleDirName+"x/evil", "x", 0o644)),
		"wrong case root":         withExtra(fileEntry("zaparoo core.app/Contents/x", "x", 0o644)),
		"case duplicate":          withExtra(fileEntry(bundleDirName+"/Contents/info.plist", "x", 0o644)),
		"exact duplicate":         withExtra(fileEntry(testBundlePlist, "x", 0o644)),
		"named pipe": withExtra(
			bundleEntry{name: bundleDirName + "/Contents/fifo", mode: fs.ModeNamedPipe | 0o644},
		),
		"device": withExtra(
			bundleEntry{name: bundleDirName + "/Contents/dev", mode: fs.ModeDevice | 0o644},
		),
		"root is a file": {
			fileEntry(bundleDirName, "x", 0o644),
		},
		"root is a symlink": {
			linkEntry(bundleDirName, "/Applications"),
		},
		"file under a symlink": withExtra(
			linkEntry(bundleDirName+"/Contents/Res", "MacOS"),
			fileEntry(bundleDirName+"/Contents/Res/evil", "x", 0o644),
		),
		"file under a file": withExtra(
			fileEntry(bundleDirName+"/Contents/MacOS/Zaparoo Core/evil", "x", 0o644),
		),
		"symlink to an absolute path": withExtra(linkEntry(bundleDirName+"/Contents/evil", "/etc")),
		"symlink climbing out":        withExtra(linkEntry(bundleDirName+"/Contents/evil", "../..")),
		"symlink far out":             withExtra(linkEntry(bundleDirName+"/Contents/MacOS/evil", "../../../../etc")),
		"symlink to the bundle root":  withExtra(linkEntry(bundleDirName+"/Contents/evil", "..")),
		"symlink climbing after descending": withExtra(
			linkEntry(bundleDirName+"/Contents/evil", "MacOS/../../.."),
		),
		"symlink unclean":   withExtra(linkEntry(bundleDirName+"/Contents/evil", "MacOS/./x")),
		"symlink empty":     withExtra(linkEntry(bundleDirName+"/Contents/evil", "")),
		"symlink backslash": withExtra(linkEntry(bundleDirName+"/Contents/evil", `..\..\..`)),
		"symlink overlong": withExtra(
			linkEntry(bundleDirName+"/Contents/evil", strings.Repeat("a/", maxBundleSymlinkTarget)+"a"),
		),
		"no executable": {
			dirEntry(bundleDirName),
			fileEntry(testBundlePlist, "<plist/>", 0o644),
		},
		"executable is a directory": {
			dirEntry(bundleDirName),
			dirEntry(testBundleExe),
		},
		"executable is a symlink": {
			dirEntry(bundleDirName),
			fileEntry(bundleDirName+"/Contents/Resources/real", "x", 0o755),
			linkEntry(testBundleExe, "../Resources/real"),
		},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newExtractBundleHarness(t)
			err := h.extract(t, bundleZipBytes(t, entries), defaultBundleExtractLimits())
			require.ErrorIs(t, err, ErrArchiveRejected)
			h.assertNothingEscaped(t)
		})
	}
}

func TestExtractBundleZip_Limits(t *testing.T) {
	t.Parallel()

	archive := bundleZipBytes(t, append(minimalBundle(strings.Repeat("x", 4096)),
		fileEntry(bundleDirName+"/Contents/Resources/big", strings.Repeat("y", 4096), 0o644)))

	for name, limits := range map[string]bundleExtractLimits{
		"members":    {members: 3, fileBytes: 1 << 20, totalBytes: 1 << 20},
		"file bytes": {members: 100, fileBytes: 4095, totalBytes: 1 << 20},
		"total size": {members: 100, fileBytes: 1 << 20, totalBytes: 6000},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newExtractBundleHarness(t)
			require.ErrorIs(t, h.extract(t, archive, limits), ErrArchiveRejected)
			h.assertNothingEscaped(t)
		})
	}
}

func TestExtractBundleZip_RefusesAnExistingDestination(t *testing.T) {
	t.Parallel()

	h := newExtractBundleHarness(t)
	require.NoError(t, os.Mkdir(h.dest, 0o750))
	err := h.extract(t, bundleZipBytes(t, minimalBundle("new app")), defaultBundleExtractLimits())
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrArchiveRejected)
}

func TestExtractBundleZip_RefusesGarbage(t *testing.T) {
	t.Parallel()

	h := newExtractBundleHarness(t)
	require.ErrorIs(t, h.extract(t, []byte("not a zip"), defaultBundleExtractLimits()), ErrArchiveRejected)
	assert.NoDirExists(t, h.dest)
}

func TestExtractBundleZip_Cancelled(t *testing.T) {
	t.Parallel()

	h := newExtractBundleHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	archive := bundleZipBytes(t, minimalBundle("new app"))
	err := extractBundleZip(ctx, bytes.NewReader(archive), int64(len(archive)), h.dest, defaultBundleExtractLimits())
	require.ErrorIs(t, err, context.Canceled)
}

func TestCheckBundleSymlinkTarget(t *testing.T) {
	t.Parallel()

	for _, ok := range []struct{ rel, target string }{
		{"Contents/Frameworks/Lib.framework/Versions/Current", "A"},
		{"Contents/Frameworks/Lib.framework/Lib", "Versions/Current/Lib"},
		{"Contents/MacOS/helper", "../Frameworks/Lib.framework/Lib"},
		{"Contents/MacOS/helper", "../../Contents/Info.plist"},
	} {
		require.NoError(t, checkBundleSymlinkTarget(ok.rel, ok.target), "%s -> %s", ok.rel, ok.target)
	}
	for _, bad := range []struct{ rel, target string }{
		{"Contents/evil", "../.."},
		{"Contents/evil", ".."},
		{"evil", ".."},
		{"evil", "."},
		{"Contents/MacOS/evil", "../../../x"},
		{"Contents/evil", "MacOS/../../x"},
		{"Contents/evil", "/Applications"},
		{"Contents/evil", "./MacOS"},
		{"Contents/evil", "MacOS/"},
		{"Contents/evil", ""},
	} {
		require.ErrorIs(t, checkBundleSymlinkTarget(bad.rel, bad.target), ErrArchiveRejected,
			"%s -> %s", bad.rel, bad.target)
	}
}

// FuzzExtractBundleZip checks that whatever an archive holds, a successful
// extraction leaves every path inside the bundle, every symlink pointing
// inside it, and nothing at all beside it.
func FuzzExtractBundleZip(f *testing.F) {
	f.Add(bundleZipBytes(f, minimalBundle("new app")))
	f.Add(bundleZipBytes(f, fullBundle("new app")))
	f.Add(bundleZipBytes(f, append(minimalBundle("x"), linkEntry(bundleDirName+"/Contents/evil", "../.."))))
	f.Add(bundleZipBytes(f, append(minimalBundle("x"), fileEntry("../evil", "x", 0o644))))
	f.Add(bundleZipBytes(f, append(minimalBundle("x"),
		linkEntry(bundleDirName+"/Contents/Res", "MacOS"),
		fileEntry(bundleDirName+"/Contents/Res/evil", "x", 0o644))))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))

	f.Fuzz(func(t *testing.T, archive []byte) {
		h := newExtractBundleHarness(t)
		limits := bundleExtractLimits{members: 64, fileBytes: 1 << 16, totalBytes: 1 << 18}
		err := h.extract(t, archive, limits)
		h.assertNothingEscaped(t)
		if err != nil {
			return
		}

		root, rootErr := filepath.EvalSymlinks(h.dest)
		require.NoError(t, rootErr)
		walkErr := filepath.WalkDir(h.dest, func(p string, d fs.DirEntry, err error) error {
			require.NoError(t, err)
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			resolved, resolveErr := filepath.EvalSymlinks(p)
			if resolveErr != nil {
				// A dangling link inside the bundle is codesign's problem; one
				// that dangles outside it would still have resolved lexically.
				return nil //nolint:nilerr // only escapes matter here
			}
			rel, relErr := filepath.Rel(root, resolved)
			require.NoError(t, relErr)
			assert.False(t, rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)),
				"symlink %s resolves outside the bundle to %s", p, resolved)
			return nil
		})
		require.NoError(t, walkErr)
	})
}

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
	"crypto/md5" //nolint:gosec // test fixture
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type zipMember struct {
	name   string
	data   []byte
	stored bool
}

func zipBytes(t *testing.T, members ...zipMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, m := range members {
		method := zip.Deflate
		if m.stored {
			method = zip.Store
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: m.name, Method: method})
		require.NoError(t, err)
		_, err = w.Write(m.data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func writeZip(t *testing.T, fs afero.Fs, p string, members ...zipMember) {
	t.Helper()
	require.NoError(t, afero.WriteFile(fs, p, zipBytes(t, members...), 0o644))
	require.NoError(t, fs.Chtimes(p, time.Unix(100, 0), time.Unix(100, 0)))
}

func md5Of(b []byte) string {
	sum := md5.Sum(b) //nolint:gosec // test fixture
	return hex.EncodeToString(sum[:])
}

func TestInspectZipMembers(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	big := bytes.Repeat([]byte("rom bytes "), 1000)
	writeZip(t, fs, "/roms/nes/Games.zip",
		zipMember{name: "Mario.nes", data: big},
		zipMember{name: "./Zelda.nes", data: []byte("abc"), stored: true},
	)
	loc := NewLocator(fs, nil)
	t.Cleanup(loc.Close)

	info := Inspect(t.Context(), loc, "/roms/nes/Games.zip/Mario.nes", nil, true)
	assert.True(t, info.Found)
	assert.Equal(t, "Mario.nes", info.Name)
	assert.Equal(t, int64(len(big)), info.Size)
	assert.True(t, strings.HasPrefix(info.Stat, "zip:"), info.Stat)
	assert.Equal(t, md5Of(big), info.MD5)
	assert.True(t, info.Hashed)

	info = Inspect(t.Context(), loc, "/roms/nes/Games.zip/Zelda.nes", nil, true)
	assert.True(t, info.Found, "a member stored as ./ is found by its plain name")
	assert.Equal(t, abcMD5, info.MD5)
	assert.Equal(t, abcCRC, info.CRC)
	assert.Equal(t, abcSHA1, info.SHA1)

	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashStat, info.Stat),
		prop(tags.TagPropertyHashCRC32, "11111111"),
		prop(tags.TagPropertyHashMD5, "22222222222222222222222222222222"),
		prop(tags.TagPropertyHashSHA1, "3333333333333333333333333333333333333333"),
	}
	reused := Inspect(t.Context(), loc, "/roms/nes/Games.zip/Zelda.nes", stored, true)
	assert.Equal(t, "22222222222222222222222222222222", reused.MD5, "an unchanged archive reuses stored hashes")
	assert.False(t, reused.Hashed)

	plain := Inspect(t.Context(), loc, "/roms/nes/Games.zip/Zelda.nes", nil, false)
	assert.True(t, plain.Found)
	assert.Equal(t, int64(3), plain.Size, "a member's size is known without hashing")
	assert.Empty(t, plain.MD5)

	assert.False(t, Inspect(t.Context(), loc, "/roms/nes/Games.zip/Gone.nes", nil, true).Found)
	assert.False(t, Inspect(t.Context(), loc, "/roms/nes/Gone.zip/Mario.nes", nil, true).Found)
}

// countingFs counts the files it opened that are not yet closed.
type countingFs struct {
	afero.Fs
	open *int
	mu   *syncutil.Mutex
}

type countedFile struct {
	afero.File
	fs countingFs
}

func (f countedFile) Close() error {
	f.fs.mu.Lock()
	*f.fs.open--
	f.fs.mu.Unlock()
	return f.File.Close() //nolint:wrapcheck // test wrapper
}

func (c countingFs) Open(name string) (afero.File, error) {
	f, err := c.Fs.Open(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // test wrapper
	}
	c.mu.Lock()
	*c.open++
	c.mu.Unlock()
	return countedFile{File: f, fs: c}, nil
}

func (c countingFs) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.open
}

func TestLocatorKeepsZipOpenWhileRead(t *testing.T) {
	t.Parallel()
	base := afero.NewMemMapFs()
	writeZip(t, base, "/a.zip", zipMember{name: "a.bin", data: []byte("abc")})
	writeZip(t, base, "/b.zip", zipMember{name: "b.bin", data: []byte("abc")})
	fs := countingFs{Fs: base, open: new(int), mu: &syncutil.Mutex{}}
	loc := NewLocator(fs, nil)

	ta, ok := loc.Locate(t.Context(), "/a.zip/a.bin")
	require.True(t, ok)
	assert.Equal(t, 1, fs.count(), "the archive stays open for its next member")
	oa, err := ta.Open()
	require.NoError(t, err)
	assert.Equal(t, 1, fs.count(), "opening a member reuses the open archive")

	_, ok = loc.Locate(t.Context(), "/b.zip/b.bin")
	require.True(t, ok)
	assert.Equal(t, 2, fs.count(), "an archive being read is not closed under its reader")

	f, err := oa.FS.Open(oa.Path)
	require.NoError(t, err)
	body, err := io.ReadAll(f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.Equal(t, "abc", string(body))
	oa.Close()
	assert.Equal(t, 1, fs.count(), "it closes once its reader is done")

	loc.Close()
	assert.Zero(t, fs.count())
}

func TestLocatorConcurrentZipMembers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fs := afero.NewOsFs()
	paths := make([]string, 0, 12)
	want := map[string]string{}
	for z := range 3 {
		zp := filepath.Join(dir, fmt.Sprintf("set%d.zip", z))
		members := make([]zipMember, 0, 4)
		for m := range 4 {
			data := bytes.Repeat(fmt.Appendf(nil, "zip %d member %d ", z, m), 500)
			name := fmt.Sprintf("game%d.bin", m)
			members = append(members, zipMember{name: name, data: data, stored: m%2 == 0})
			p := pathutil.CanonicalMediaPath(zp) + "/" + name
			paths = append(paths, p)
			want[p] = md5Of(data)
		}
		require.NoError(t, afero.WriteFile(fs, zp, zipBytes(t, members...), 0o600))
	}
	loc := NewLocator(fs, nil)
	t.Cleanup(loc.Close)

	var wg sync.WaitGroup
	got := make([]string, len(paths)*4)
	for i := range got {
		wg.Go(func() {
			got[i] = Inspect(t.Context(), loc, paths[i%len(paths)], nil, true).MD5
		})
	}
	wg.Wait()
	for i, sum := range got {
		p := paths[i%len(paths)]
		assert.Equal(t, want[p], sum, p)
	}
}

func TestStreamReaderRewindsAFewTimes(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte("0123456789abcdef"), 0x100)
	archive := zipBytes(t, zipMember{name: "a", data: data})
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	ra, err := memberReader(nil, zr.File[0])
	require.NoError(t, err)
	s, ok := ra.(*streamReader)
	require.True(t, ok)
	t.Cleanup(func() { _ = s.Close() })

	buf := make([]byte, 16)
	for range zipRewinds + 1 {
		_, err = s.ReadAt(buf, 0x800)
		require.NoError(t, err)
		assert.Equal(t, data[0x800:0x810], buf)
		_, err = s.ReadAt(buf, 0x10)
		if err != nil {
			break
		}
		assert.Equal(t, data[0x10:0x20], buf)
	}
	require.ErrorIs(t, err, ErrUnreadable, "going back is bounded")

	_, err = (&streamReader{zf: zr.File[0]}).ReadAt(buf, int64(len(data)-8))
	require.ErrorIs(t, err, io.EOF)
}

// sourcePlatform serves files by source path, as Android does.
type sourcePlatform struct {
	*mocks.MockPlatform
	files map[string][]byte
	dirs  map[string][]platforms.SourceEntry
	reads int
	mu    syncutil.Mutex
}

func (*sourcePlatform) SourceRoots(context.Context) ([]string, error) { return nil, nil }

func (p *sourcePlatform) ReadSourceDir(_ context.Context, dir string) ([]platforms.SourceEntry, error) {
	return p.dirs[dir], nil
}

func (p *sourcePlatform) ReadSourceFile(_ context.Context, fp string, limit int64) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads++
	data := p.files[fp]
	if int64(len(data)) > limit+1 {
		data = data[:limit+1]
	}
	return data, nil
}

func (p *sourcePlatform) readCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads
}

// listingPlatform lists source folders but serves no files.
type listingPlatform struct {
	*mocks.MockPlatform
	dirs map[string][]platforms.SourceEntry
}

func (*listingPlatform) SourceRoots(context.Context) ([]string, error) { return nil, nil }

func (p *listingPlatform) ReadSourceDir(_ context.Context, dir string) ([]platforms.SourceEntry, error) {
	return p.dirs[dir], nil
}

func sourcePath(t *testing.T, segments ...string) string {
	t.Helper()
	p, err := virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, "0123abcd", segments)
	require.NoError(t, err)
	return p
}

func TestInspectSourceFiles(t *testing.T) {
	t.Parallel()
	game := sourcePath(t, "NES", "Mario & Luigi.nes")
	unlisted := sourcePath(t, "NES", "Gone.nes")
	unsized := sourcePath(t, "NES", "Unsized.nes")
	huge := sourcePath(t, "NES", "Huge.nes")
	folder := sourcePath(t, "NES", "Hacks")
	pl := &sourcePlatform{
		MockPlatform: mocks.NewMockPlatform(),
		files:        map[string][]byte{game: []byte("abc"), unlisted: []byte("abc"), unsized: []byte("abc")},
		dirs: map[string][]platforms.SourceEntry{sourcePath(t, "NES"): {
			{Name: "Mario & Luigi.nes", Size: 3},
			{Name: "Unsized.nes", Size: -1},
			{Name: "Huge.nes", Size: SourceMaxBytes + 1},
			{Name: "Hacks", Dir: true},
		}},
	}
	loc := NewLocator(afero.NewMemMapFs(), pl)

	info := Inspect(t.Context(), loc, game, nil, true)
	assert.True(t, info.Found)
	assert.Equal(t, "Mario & Luigi.nes", info.Name)
	assert.Equal(t, int64(3), info.Size)
	assert.Equal(t, "source:3", info.Stat)
	assert.Equal(t, abcMD5, info.MD5)
	assert.Equal(t, abcCRC, info.CRC)
	assert.Equal(t, abcSHA1, info.SHA1)
	assert.Equal(t, 1, pl.readCount())

	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashStat, "source:3"),
		prop(tags.TagPropertyHashCRC32, "11111111"),
		prop(tags.TagPropertyHashMD5, "22222222222222222222222222222222"),
		prop(tags.TagPropertyHashSHA1, "3333333333333333333333333333333333333333"),
	}
	reused := Inspect(t.Context(), loc, game, stored, true)
	assert.Equal(t, "22222222222222222222222222222222", reused.MD5, "a file of the same size is not read again")
	assert.Equal(t, 1, pl.readCount())

	assert.False(t, Inspect(t.Context(), loc, unlisted, nil, true).Found, "a file its folder does not list is gone")
	assert.False(t, Inspect(t.Context(), loc, unsized, nil, true).Found,
		"a file with no known size is not matched by size")
	h := Inspect(t.Context(), loc, huge, nil, true)
	assert.True(t, h.Found)
	assert.Empty(t, h.MD5, "a file too big to read is not hashed")
	assert.Equal(t, 1, pl.readCount())
	d := Inspect(t.Context(), loc, folder, nil, true)
	assert.True(t, d.Found)
	assert.True(t, d.Dir)

	listOnly := NewLocator(afero.NewMemMapFs(), &listingPlatform{MockPlatform: mocks.NewMockPlatform(), dirs: pl.dirs})
	l := Inspect(t.Context(), listOnly, game, nil, true)
	assert.True(t, l.Found, "a listed file is found by a platform that serves no files")
	assert.Equal(t, int64(3), l.Size)
	assert.Empty(t, l.MD5)

	none := NewLocator(afero.NewMemMapFs(), nil)
	assert.False(t, Inspect(t.Context(), none, game, nil, true).Found)
}

func TestSourceFileReadPastPrefix(t *testing.T) {
	t.Parallel()
	game := sourcePath(t, "PSP", "Game.pbp")
	data := bytes.Repeat([]byte{1}, SourceMaxBytes+8)
	pl := &sourcePlatform{
		MockPlatform: mocks.NewMockPlatform(),
		files:        map[string][]byte{game: data},
		dirs: map[string][]platforms.SourceEntry{sourcePath(t, "PSP"): {
			{Name: "Game.pbp", Size: int64(len(data))},
		}},
	}
	loc := NewLocator(afero.NewMemMapFs(), pl)
	tgt, ok := loc.Locate(t.Context(), game)
	require.True(t, ok)
	o, err := tgt.Open()
	require.NoError(t, err)
	t.Cleanup(o.Close)
	assert.Equal(t, int64(len(data)), o.Size, "the listed size stands for the file's")

	f, err := o.FS.Open(o.Path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	buf := make([]byte, 16)
	_, err = f.ReadAt(buf, 0)
	require.NoError(t, err)
	_, err = f.ReadAt(buf, SourceMaxBytes)
	require.ErrorIs(t, err, ErrUnreadable, "bytes past what was read are not zeros")
}

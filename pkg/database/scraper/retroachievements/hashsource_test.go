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
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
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

func zipMembers(t *testing.T, members ...zipMember) []byte {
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

func TestHashRowZipMember(t *testing.T) {
	t.Parallel()
	mario, marioSum := nesROM(string(filled(0x4000)))
	zelda, zeldaSum := nesROM("a zelda dump")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/roms/nes/Pack.zip", zipMembers(t,
		zipMember{name: "Mario.nes", data: mario},
		zipMember{name: "Sub/Zelda.nes", data: zelda, stored: true},
		zipMember{name: "./Dot.nes", data: zelda},
	), 0o600))
	mod := time.Unix(1_700_000_000, 0)
	require.NoError(t, fs.Chtimes("/roms/nes/Pack.zip", mod, mod))
	r := &run{fs: fs, hashing: true}
	t.Cleanup(r.closeZip)
	con := console{id: 7, hash: hashNES}

	h := r.hashRow(t.Context(), "/roms/nes/Pack.zip/Mario.nes", nil, con)
	assert.Equal(t, marioSum, h.md5, "a compressed member is hashed")
	assert.True(t, h.fresh)
	assert.Equal(t, zeldaSum, r.hashRow(t.Context(), "/roms/nes/Pack.zip/Sub/Zelda.nes", nil, con).md5,
		"a stored member in a folder of the archive is hashed")
	assert.Equal(t, zeldaSum, r.hashRow(t.Context(), "/roms/nes/Pack.zip/Dot.nes", nil, con).md5,
		"a member named from the archive's current folder is found by its plain name")
	assert.Empty(t, r.hashRow(t.Context(), "/roms/nes/Pack.zip/Missing.nes", nil, con).md5)

	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
		prop(tags.TagPropertyHashRetroAchievementsStat, h.stat),
	}
	assert.Equal(t, "0123456789abcdef0123456789abcdef",
		r.hashRow(t.Context(), "/roms/nes/Pack.zip/Mario.nes", stored, con).md5,
		"an unchanged archive is not read again")

	later := mod.Add(time.Hour)
	require.NoError(t, fs.Chtimes("/roms/nes/Pack.zip", later, later))
	changed := r.hashRow(t.Context(), "/roms/nes/Pack.zip/Mario.nes", stored, con)
	assert.Equal(t, marioSum, changed.md5, "a changed archive is read again")
	assert.True(t, changed.fresh)
}

func TestHashRowZipMemberDisc(t *testing.T) {
	t.Parallel()
	img, want := psxDisc(t)
	cue := []byte("FILE \"game.bin\" BINARY\r\n  TRACK 01 MODE2/2352\r\n    INDEX 01 00:00:00\r\n")
	for _, stored := range []bool{false, true} {
		fs := afero.NewMemMapFs()
		require.NoError(t, afero.WriteFile(fs, "/roms/psx/Game.zip", zipMembers(t,
			zipMember{name: "game.cue", data: cue, stored: stored},
			zipMember{name: "game.bin", data: toRaw(img), stored: stored},
		), 0o600))
		r := &run{fs: fs, hashing: true}
		h := r.hashRow(t.Context(), "/roms/psx/Game.zip/game.cue", nil, console{id: 12, hash: hashPSX})
		r.closeZip()
		assert.Equal(t, want, h.md5, "stored=%v", stored)
	}
}

func TestHashRowStandaloneZipStillHashed(t *testing.T) {
	t.Parallel()
	mario, marioSum := nesROM("mario rom bytes")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/roms/nes/Mario.zip",
		zipMembers(t, zipMember{name: "Mario.nes", data: mario}), 0o600))
	r := &run{fs: fs, hashing: true}
	assert.Equal(t, marioSum, r.hashRow(t.Context(), "/roms/nes/Mario.zip", nil, console{id: 7, hash: hashNES}).md5)
}

func TestStreamReaderRewindsAFewTimes(t *testing.T) {
	t.Parallel()
	data := filled(0x1000)
	zr, err := zip.NewReader(bytes.NewReader(zipMembers(t, zipMember{name: "a", data: data})), int64(len(
		zipMembers(t, zipMember{name: "a", data: data}))))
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
	require.ErrorIs(t, err, errNoHash, "going back is bounded")

	_, err = (&streamReader{zf: zr.File[0]}).ReadAt(buf, int64(len(data)-8))
	require.ErrorIs(t, err, io.EOF)
}

// sourcePlatform serves files by source path, as Android does.
type sourcePlatform struct {
	*mocks.MockPlatform
	files map[string][]byte
	dirs  map[string][]platforms.SourceEntry
	reads []string
	mu    syncutil.Mutex
}

func (*sourcePlatform) SourceRoots(context.Context) ([]string, error) { return nil, nil }

func (p *sourcePlatform) ReadSourceDir(_ context.Context, dir string) ([]platforms.SourceEntry, error) {
	return p.dirs[dir], nil
}

func (p *sourcePlatform) ReadSourceFile(_ context.Context, fp string, limit int64) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads = append(p.reads, fp)
	data := p.files[fp]
	if int64(len(data)) > limit+1 {
		data = data[:limit+1]
	}
	return data, nil
}

func (p *sourcePlatform) readCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.reads)
}

const sourceRoot = "0123abcd"

func sourcePath(t *testing.T, segments ...string) string {
	t.Helper()
	p, err := virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, sourceRoot, segments)
	require.NoError(t, err)
	return p
}

func newSourcePlatform(t *testing.T, files map[string][]byte) *sourcePlatform {
	t.Helper()
	pl := &sourcePlatform{
		MockPlatform: mocks.NewMockPlatform(),
		files:        files,
		dirs:         map[string][]platforms.SourceEntry{},
	}
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("ID").Return("mock").Maybe()
	return pl
}

func TestHashRowSourceFile(t *testing.T) {
	t.Parallel()
	mario, marioSum := nesROM("mario rom bytes")
	game := sourcePath(t, "NES", "Mario & Luigi.nes")
	pl := newSourcePlatform(t, map[string][]byte{game: mario})
	pl.dirs[sourcePath(t, "NES")] = []platforms.SourceEntry{
		{Name: "Mario & Luigi.nes", Size: int64(len(mario))},
	}
	r := &run{fs: afero.NewMemMapFs(), hashing: true, sourceFiles: pl, sourceDirs: pl}
	con := console{id: 7, hash: hashNES}

	h := r.hashRow(t.Context(), game, nil, con)
	assert.Equal(t, marioSum, h.md5)
	assert.True(t, h.fresh)
	assert.Equal(t, 1, pl.readCount())

	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
		prop(tags.TagPropertyHashRetroAchievementsStat, h.stat),
	}
	assert.Equal(t, "0123456789abcdef0123456789abcdef", r.hashRow(t.Context(), game, stored, con).md5,
		"a file of the same size is not read again")
	assert.Equal(t, 1, pl.readCount())

	pl.dirs[sourcePath(t, "NES")][0].Size++
	r.sourceListings = nil
	assert.Equal(t, marioSum, r.hashRow(t.Context(), game, stored, con).md5, "a resized file is read again")
	assert.Equal(t, 2, pl.readCount())
}

func TestHashRowSourceFileLimits(t *testing.T) {
	t.Parallel()
	cue := sourcePath(t, "PSX", "Game.cue")
	unlisted := sourcePath(t, "NES", "Gone.nes")
	unsized := sourcePath(t, "NES", "Unsized.nes")
	mario, marioSum := nesROM("mario rom bytes")
	pl := newSourcePlatform(t, map[string][]byte{cue: []byte("FILE"), unlisted: mario, unsized: mario})
	pl.dirs[sourcePath(t, "NES")] = []platforms.SourceEntry{{Name: "Unsized.nes", Size: -1}}
	r := &run{fs: afero.NewMemMapFs(), hashing: true, sourceFiles: pl, sourceDirs: pl}

	assert.Empty(t, r.hashRow(t.Context(), cue, nil, console{id: 12, hash: hashPSX}).md5,
		"a disc cannot be read at random offsets")
	assert.Empty(t, r.hashRow(t.Context(), unlisted, nil, console{id: 7, hash: hashNES}).md5,
		"a file its folder does not list is gone")
	assert.Zero(t, pl.readCount())

	h := r.hashRow(t.Context(), unsized, nil, console{id: 7, hash: hashNES})
	assert.Equal(t, marioSum, h.md5, "a file the listing has no size for is read whole")
	assert.Empty(t, h.stat, "and is never reused")

	none := &run{fs: afero.NewMemMapFs(), hashing: true}
	assert.Empty(t, none.hashRow(t.Context(), unsized, nil, console{id: 7, hash: hashNES}).md5,
		"a platform that serves no files hashes no source path")
}

func TestScrapeHashesSourceAndZipMembers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	mario, marioSum := nesROM("mario rom bytes")
	zelda, zeldaSum := nesROM("zelda rom bytes")
	h.srv.lists["7"] = `[
	  {"Title": "Something Else", "ID": 1446, "NumAchievements": 64, "Points": 500, "Hashes": ["` + marioSum + `"]},
	  {"Title": "Another Thing", "ID": 1447, "NumAchievements": 40, "Points": 400, "Hashes": ["` + zeldaSum + `"]}
	]`
	h.srv.games["1446"] = marioGame
	h.srv.games["1447"] = `{"Title": "Another Thing"}`
	require.NoError(t, afero.WriteFile(h.fs, "/roms/nes/Pack.zip",
		zipMembers(t, zipMember{name: "Zelda.nes", data: zelda}), 0o600))
	game := sourcePath(t, "NES", "Mario.nes")
	pl := newSourcePlatform(t, map[string][]byte{game: mario})
	pl.dirs[sourcePath(t, "NES")] = []platforms.SourceEntry{{Name: "Mario.nes", Size: int64(len(mario))}}

	src := row(1, "Mario.nes")
	src.Path = game
	zipped := row(2, "Zelda.nes")
	zipped.Path = "/roms/nes/Pack.zip/Zelda.nes"
	db := &fakeDB{media: []database.MediaWithFullPath{src, zipped}}

	last := h.scrape(t, db, pl, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 2, last.Matched, "both rows match by hash alone")
	writes := db.byMedia()
	assert.Equal(t, "1446", propMap(writes[1].MediaProps)[pt(tags.TagPropertyRetroAchievementsID)])
	assert.Equal(t, "1447", propMap(writes[2].MediaProps)[pt(tags.TagPropertyRetroAchievementsID)])
}

func TestHashNDSDeclinesIconPastReadPrefix(t *testing.T) {
	t.Parallel()
	img := make([]byte, 0x400)
	le := binary.LittleEndian
	le.PutUint32(img[0x20:], 0x200)
	le.PutUint32(img[0x2C:], 0x10)
	le.PutUint32(img[0x30:], 0x210)
	le.PutUint32(img[0x3C:], 0x20)
	le.PutUint32(img[0x68:], 0x300)
	copy(img[0x200:], filled(0x30))
	copy(img[0x300:], filled(0x100))

	_, err := hashNDSFile(prefixReader(img[:0x300]), int64(len(img)))
	require.ErrorIs(t, err, errNoHash, "an icon past the bytes read is not hashed as zeros")

	icon := make([]byte, 0xA00)
	copy(icon, img[0x300:])
	want := sumOf(bytes.Join([][]byte{img[:0x160], img[0x200:0x210], img[0x210:0x230], icon}, nil))
	got, err := hashNDSFile(bytes.NewReader(img), int64(len(img)))
	require.NoError(t, err)
	assert.Equal(t, want, got, "an icon cut short by the file's end still counts the rest as zeros")
}

func TestRowHashAddToWithdrawsStaleStat(t *testing.T) {
	t.Parallel()
	statTag := tags.PropertyTypeTag(tags.TagPropertyHashRetroAchievementsStat)
	before := slices.Clone(matchProps)

	unsized := &database.ScrapeWrite{DropMediaProps: matchProps}
	(&rowHash{md5: "0123456789abcdef0123456789abcdef", fresh: true}).addTo(unsized)
	assert.Contains(t, unsized.DropMediaProps, statTag, "a hash with no stat withdraws the old stat")
	assert.Equal(t, before, matchProps, "the shared list is not changed")

	sized := &database.ScrapeWrite{}
	(&rowHash{md5: "0123456789abcdef0123456789abcdef", stat: "source:10", fresh: true}).addTo(sized)
	assert.NotContains(t, sized.DropMediaProps, statTag)
	assert.Len(t, sized.MediaProps, 2)

	reused := &database.ScrapeWrite{}
	(&rowHash{md5: "0123456789abcdef0123456789abcdef"}).addTo(reused)
	assert.Empty(t, reused.MediaProps)
	assert.Empty(t, reused.DropMediaProps, "a reused hash changes nothing")
}

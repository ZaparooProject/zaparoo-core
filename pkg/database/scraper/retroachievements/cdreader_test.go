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
	"bytes"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelectCueTrackOneFile(t *testing.T) {
	t.Parallel()
	cue := []byte("FILE \"game.bin\" BINARY\r\n" +
		"  TRACK 01 MODE1/2352\r\n    INDEX 01 00:00:00\r\n" +
		"  TRACK 02 AUDIO\r\n    INDEX 00 10:00:00\r\n    INDEX 01 10:02:00\r\n" +
		"  TRACK 03 MODE1/2352\r\n    INDEX 00 20:00:00\r\n    INDEX 01 20:02:00\r\n")
	size := func(string) int64 { return 100000 * sectorRaw }

	e, ok := selectCueTrack(cue, 2, size)
	require.True(t, ok)
	assert.Equal(t, uint32(2), e.id)
	assert.Equal(t, "AUDIO", e.mode)
	assert.Equal(t, int64(45000*sectorRaw), e.fileTrackOffset, "a track starts at its INDEX 00 in the file")
	assert.Equal(t, int64(45000), e.firstSector)
	assert.Equal(t, int64(150), e.pregap)

	e, ok = selectCueTrack(cue, trackFirstData, size)
	require.True(t, ok)
	assert.Equal(t, uint32(1), e.id)
	assert.Equal(t, "MODE1/2352", e.mode)

	e, ok = selectCueTrack(cue, trackLast, size)
	require.True(t, ok)
	assert.Equal(t, uint32(3), e.id)
	assert.Equal(t, int64(90000*sectorRaw), e.fileTrackOffset)

	e, ok = selectCueTrack(cue, trackLargest, size)
	require.True(t, ok)
	assert.Equal(t, uint32(1), e.id, "track 1's 45000 sectors beat track 3's 10000")

	_, ok = selectCueTrack(cue, 4, size)
	assert.False(t, ok)
	_, ok = selectCueTrack(cue, trackSecondSession, size)
	assert.False(t, ok, "a sheet without sessions has no second session")
}

func TestSelectCueTrackFiles(t *testing.T) {
	t.Parallel()
	cue := []byte("REM SESSION 01\n" +
		"FILE \"Game (Track 1).bin\" BINARY\n  TRACK 01 AUDIO\n    INDEX 01 00:00:00\n" +
		"FILE game2.bin BINARY\n  TRACK 02 AUDIO\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n" +
		"REM SESSION 02\n" +
		"FILE \"game3.bin\" BINARY\n  TRACK 03 MODE2/2352\n    INDEX 01 00:00:00\n")
	sizes := map[string]int64{"Game (Track 1).bin": 1000 * sectorRaw, "game2.bin": 500 * sectorRaw}
	size := func(name string) int64 { return sizes[name] }

	e, ok := selectCueTrack(cue, 2, size)
	require.True(t, ok)
	assert.Equal(t, "game2.bin", e.file)
	assert.Equal(t, int64(1000), e.fileFirstSector, "a file's sectors follow the files before it")
	assert.Equal(t, int64(0), e.fileTrackOffset)
	assert.Equal(t, int64(150), e.pregap)

	e, ok = selectCueTrack(cue, trackFirstData, size)
	require.True(t, ok)
	assert.Equal(t, uint32(3), e.id, "audio tracks are skipped")
	assert.Equal(t, int64(1500), e.fileFirstSector)

	e, ok = selectCueTrack(cue, trackSecondSession, size)
	require.True(t, ok)
	assert.Equal(t, uint32(3), e.id)
	assert.Equal(t, "game3.bin", e.file)

	e, ok = selectCueTrack(cue, 1, size)
	require.True(t, ok)
	assert.Equal(t, "Game (Track 1).bin", e.file)
}

func TestOpenCueTrackReadsDiscSectors(t *testing.T) {
	t.Parallel()
	// Track 2's raw sectors carry their disc address, which numbers them.
	data := bytes.Repeat([]byte{0xAB}, sectorData)
	img := rcTo2352(append(rcISO(20, "T"), data...), 1150)
	cue := "FILE \"a.bin\" BINARY\n  TRACK 01 MODE1/2048\n    INDEX 01 00:00:00\n" +
		"FILE \"b.bin\" BINARY\n  TRACK 02 MODE1/2352\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n"
	fs := writeFiles(t, map[string][]byte{
		"/d/g.cue": []byte(cue),
		"/d/a.bin": make([]byte, 1000*sectorData),
		"/d/b.bin": append(make([]byte, 150*sectorRaw), img...),
	})
	tr, err := openCD(fs, "/d/g.cue", 2)
	require.NoError(t, err)
	defer tr.close()
	assert.Equal(t, uint32(1150), tr.firstSector())
	buf := make([]byte, 4)
	assert.Equal(t, 4, tr.read(1150+20, buf))
	assert.Equal(t, []byte{0xAB, 0xAB, 0xAB, 0xAB}, buf)
	assert.Zero(t, tr.read(999, buf), "a sector before the track reads nothing")

	_, err = openCD(fs, "/d/g.cue", 3)
	require.ErrorIs(t, err, errNoHash)
}

func TestOpenCDRefusesPathsOutsideItsFolder(t *testing.T) {
	t.Parallel()
	fs := writeFiles(t, map[string][]byte{"/secret.bin": rcISO(20, "T")})
	for _, name := range []string{"../secret.bin", "/secret.bin", `C:\secret.bin`, `..\secret.bin`} {
		require.NoError(t, afero.WriteFile(fs, "/roms/g.cue", cue1(name), 0o600))
		_, err := openCD(fs, "/roms/g.cue", 1)
		require.ErrorIs(t, err, errNoHash, name)
		require.NoError(t, afero.WriteFile(fs, "/roms/g.gdi", []byte("1\n1 0 4 2048 \""+name+"\" 0\n"), 0o600))
		_, err = openCD(fs, "/roms/g.gdi", 1)
		require.ErrorIs(t, err, errNoHash, name)
		require.NoError(t, afero.WriteFile(fs, "/roms/g.m3u", []byte(name+"\n"), 0o600))
		_, err = playlistDisc(fs, "/roms/g.m3u")
		require.ErrorIs(t, err, errNoHash, name)
	}
}

func TestSelectGDITrack(t *testing.T) {
	t.Parallel()
	gdi := []byte("4\r\n1 0 4 2352 \"Game (Track 1).bin\" 0\r\n2 600 0 2352 track02.raw 0\r\n" +
		"3 45000 4 2352 track03.bin 0\r\n\r\n4 50000 0 2352 track04.raw 0\r\n")
	l, ok := selectGDITrack(gdi, 3)
	require.True(t, ok)
	assert.Equal(t, gdiLine{num: 3, lba: 45000, kind: 4, sectorSize: "2352", file: "track03.bin"}, l)

	l, ok = selectGDITrack(gdi, trackFirstData)
	require.True(t, ok)
	assert.Equal(t, "Game (Track 1).bin", l.file)

	l, ok = selectGDITrack(gdi, trackLast)
	require.True(t, ok)
	assert.Equal(t, uint32(4), l.num)

	_, ok = selectGDITrack(gdi, trackLargest)
	assert.False(t, ok, "rcheevos never finds the largest track of a GDI file")
	_, ok = selectGDITrack([]byte("1\n1 0 4 2352 \"open.bin 0\n"), 1)
	assert.False(t, ok, "an unclosed quote")
}

func TestCHDTrackLayout(t *testing.T) {
	t.Parallel()
	tracks := []chdTrack{
		{kind: "MODE1_RAW", num: 1, frames: 1001},
		{kind: "AUDIO", num: 2, frames: 500, pregap: 150, pregapStored: true},
		{kind: "MODE1_RAW", num: 3, frames: 2000, pregap: 150},
		{kind: "MODE2", num: 4, frames: 10},
	}
	tr, ok := chdTrackLayout(tracks, 1)
	require.True(t, ok)
	assert.Equal(t, int64(1004*sectorRaw), tr.start, "track 1 is padded to a multiple of 4 frames")
	assert.Equal(t, int64(1001), tr.first)
	assert.Equal(t, int64(150), tr.pregap, "a stored pregap's frames come first")
	assert.Equal(t, uint32(1151), tr.firstSector())
	assert.Equal(t, int64(sectorRaw), tr.rawSize)
	assert.Equal(t, int64(500), tr.sectors)

	tr, ok = chdTrackLayout(tracks, 2)
	require.True(t, ok)
	assert.Equal(t, int64(1504*sectorRaw), tr.start)
	assert.Equal(t, int64(1651), tr.first, "a pregap that is not stored still takes its sectors")
	assert.Zero(t, tr.pregap)
	assert.Equal(t, int64(16), tr.header)

	_, ok = chdTrackLayout(tracks, 3)
	assert.False(t, ok, "MODE2 tracks are not read")

	assert.Equal(t, 2, pickCHDTrack(tracks, trackFirstData), "the largest data track, as RetroArch picks")
	assert.Equal(t, 2, pickCHDTrack(tracks, trackLargest))
	assert.Equal(t, 3, pickCHDTrack(tracks, trackLast))
	assert.Equal(t, 1, pickCHDTrack(tracks, 2))
	assert.Equal(t, -1, pickCHDTrack(tracks, 9))
	assert.Equal(t, -1, pickCHDTrack(tracks, trackSecondSession))
}

func TestParseCHT2Pregap(t *testing.T) {
	t.Parallel()
	num, stored := parseCHT2Pregap([]byte(
		"TRACK:2 TYPE:AUDIO SUBTYPE:NONE FRAMES:500 PREGAP:150 PGTYPE:VAUDIO PGSUB:RW POSTGAP:0\x00"))
	assert.Equal(t, 2, num)
	assert.True(t, stored)
	num, stored = parseCHT2Pregap([]byte("TRACK:3 TYPE:MODE1_RAW PREGAP:150 PGTYPE:MODE1 POSTGAP:0"))
	assert.Equal(t, 3, num)
	assert.False(t, stored)
}

func TestSwabReader(t *testing.T) {
	t.Parallel()
	r := swabReader{r: bytes.NewReader([]byte{1, 2, 3, 4, 5, 6})}
	b := make([]byte, 3)
	n, err := r.ReadAt(b, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, []byte{1, 4, 3}, b)
	b = make([]byte, 6)
	n, _ = r.ReadAt(b, 0)
	assert.Equal(t, 6, n)
	assert.Equal(t, []byte{2, 1, 4, 3, 6, 5}, b)
}

func TestPlaylistDisc(t *testing.T) {
	t.Parallel()
	fs := writeFiles(t, map[string][]byte{
		"/r/a.m3u":     []byte("#EXTM3U\r\n\r\n#EXTBYT:131072\r\nsub/Game (Disc 1).cue  \t  \r\nGame (Disc 2).cue\r\n"),
		"/r/empty.m3u": []byte("#EXTM3U\r\n\r\n#EXTBYT:131072\r\n"),
		"/r/nest.m3u":  []byte("a.m3u\n"),
	})
	disc, err := playlistDisc(fs, "/r/a.m3u")
	require.NoError(t, err)
	assert.Equal(t, "/r/sub/Game (Disc 1).cue", disc)
	_, err = playlistDisc(fs, "/r/empty.m3u")
	require.ErrorIs(t, err, errNoHash)
	_, err = hashFile(fs, "/r/nest.m3u", 6, hash3DO)
	require.ErrorIs(t, err, errNoHash, "a playlist naming a playlist is not followed")
	_, err = hashFile(fs, "/r/a.m3u", 6, hashWii)
	require.ErrorIs(t, err, errNoHash, "rcheevos follows playlists only for some consoles")
}

func TestHashRowRehashesWhenDiscFilesChange(t *testing.T) {
	t.Parallel()
	fs := writeFiles(t, map[string][]byte{
		"/roms/3do/game.bin": rc3DO(1, 9347),
		"/roms/3do/game.cue": cue1("game.bin"),
		"/roms/3do/game.m3u": []byte("game.cue\n"),
	})
	mod := time.Unix(1_700_000_000, 0)
	for _, p := range []string{"/roms/3do/game.bin", "/roms/3do/game.cue", "/roms/3do/game.m3u"} {
		require.NoError(t, fs.Chtimes(p, mod, mod))
	}
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	con := console{id: 43, hash: hash3DO}

	h := r.hashRow(t.Context(), "/roms/3do/game.m3u", nil, con)
	require.Equal(t, "257d1d19365a864266b236214dbea29c", h.md5)
	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
		prop(tags.TagPropertyHashRetroAchievementsStat, h.stat),
	}
	assert.Equal(t, "0123456789abcdef0123456789abcdef", r.hashRow(t.Context(), "/roms/3do/game.m3u", stored, con).md5,
		"unchanged files are not read again")

	later := mod.Add(time.Hour)
	require.NoError(t, fs.Chtimes("/roms/3do/game.bin", later, later))
	changed := r.hashRow(t.Context(), "/roms/3do/game.m3u", stored, con)
	assert.Equal(t, "257d1d19365a864266b236214dbea29c", changed.md5, "a changed track is hashed again")
	assert.True(t, changed.fresh)
}

func TestDiscMethodNewConsoles(t *testing.T) {
	t.Parallel()
	assert.True(t, discMethod(hash3DO, ".bin", 1<<20))
	assert.True(t, discMethod(hashWii, ".wad", 1<<20))
	assert.True(t, discMethod(hashFMTowns, ".cue", 100))
	assert.True(t, discMethod(hashFMTowns, ".bin", 3<<20))
	assert.False(t, discMethod(hashFMTowns, ".bin", 1<<20), "a small .bin is a floppy, read whole")
	assert.False(t, discMethod(hashFMTowns, ".hdm", 3<<20))
}

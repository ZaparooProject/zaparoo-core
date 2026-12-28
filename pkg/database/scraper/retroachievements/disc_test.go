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
	"encoding/binary"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isoFile is one file in a synthetic disc's root or a subdirectory.
type isoFile struct {
	name string
	data []byte
	lba  uint32
}

// dirRecord is an ISO 9660 directory record.
func dirRecord(name string, lba, size uint32, dir bool) []byte {
	n := 33 + len(name)
	if n%2 == 1 {
		n++
	}
	rec := make([]byte, n)
	rec[0] = byte(n) //nolint:gosec // records are under 256 bytes
	binary.LittleEndian.PutUint32(rec[2:], lba)
	binary.BigEndian.PutUint32(rec[6:], lba)
	binary.LittleEndian.PutUint32(rec[10:], size)
	binary.BigEndian.PutUint32(rec[14:], size)
	if dir {
		rec[25] = 2
	}
	rec[32] = byte(len(name)) //nolint:gosec // test names are short
	copy(rec[33:], name)
	return rec
}

// buildISO makes a 2048-byte-sector image with a primary volume descriptor
// at sector 16, a root directory at sector 20 and, when subdir is set, the
// files in that directory at sector 21. Files sit at their own sectors.
func buildISO(t *testing.T, sectors int, subdir string, files ...isoFile) []byte {
	t.Helper()
	img := make([]byte, sectors*sectorData)
	pvd := img[16*sectorData:]
	pvd[0] = 1
	copy(pvd[1:], "CD001")
	binary.LittleEndian.PutUint16(pvd[128:], sectorData)
	copy(pvd[156:], dirRecord("\x00", 20, sectorData, true))

	listing := make([]byte, 0, len(files)*64)
	for _, f := range files {
		size := uint32(len(f.data)) //nolint:gosec // test sizes
		listing = append(listing, dirRecord(f.name+";1", f.lba, size, false)...)
		copy(img[int(f.lba)*sectorData:], f.data)
	}
	root := img[20*sectorData:]
	off := copy(root, dirRecord("\x00", 20, sectorData, true))
	off += copy(root[off:], dirRecord("\x01", 20, sectorData, true))
	if subdir == "" {
		copy(root[off:], listing)
		return img
	}
	copy(root[off:], dirRecord(subdir, 21, sectorData, true))
	sub := img[21*sectorData:]
	off = copy(sub, dirRecord("\x00", 21, sectorData, true))
	off += copy(sub[off:], dirRecord("\x01", 20, sectorData, true))
	copy(sub[off:], listing)
	return img
}

// toRaw turns a 2048-byte-sector image into MODE2/2352 sectors.
func toRaw(img []byte) []byte {
	sync := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	var out bytes.Buffer
	for i := 0; i < len(img); i += sectorData {
		sector := make([]byte, 2352)
		copy(sector, sync)
		sector[15] = 2
		copy(sector[24:], img[i:i+sectorData])
		out.Write(sector)
	}
	return out.Bytes()
}

func psxDisc(t *testing.T) (img []byte, want string) {
	t.Helper()
	exe := append([]byte("PS-X EX"), filled(3000)...)
	binary.LittleEndian.PutUint32(exe[28:], 100)
	cnf := []byte("BOOT = cdrom:\\SLUS_000.01;1\r\nTCB = 4\r\n")
	img = buildISO(t, 26, "",
		isoFile{name: "SYSTEM.CNF", lba: 22, data: cnf},
		isoFile{name: "SLUS_000.01", lba: 23, data: exe},
	)
	want = sumOf(append([]byte("SLUS_000.01"), exe[:sectorData+100]...))
	return img, want
}

func TestHashPSXDisc(t *testing.T) {
	t.Parallel()
	img, want := psxDisc(t)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.iso", img, 0o600))
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.bin", toRaw(img), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.cue",
		[]byte("FILE \"game.bin\" BINARY\r\n  TRACK 01 MODE2/2352\r\n    INDEX 01 00:00:00\r\n"), 0o600))

	for _, p := range []string{"/roms/psx/game.iso", "/roms/psx/game.bin", "/roms/psx/game.cue"} {
		got, err := hashDisc(fs, p, hashPSX)
		require.NoError(t, err, p)
		assert.Equal(t, want, got, p)
	}
}

func TestHashPSXFallsBackToPSXEXE(t *testing.T) {
	t.Parallel()
	exe := filled(5000)
	img := buildISO(t, 27, "", isoFile{name: "PSX.EXE", lba: 22, data: exe})
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.iso", img, 0o600))
	got, err := hashDisc(fs, "/d/game.iso", hashPSX)
	require.NoError(t, err)
	assert.Equal(t, sumOf(append([]byte("PSX.EXE"), exe...)), got)
}

func TestHashPS2Disc(t *testing.T) {
	t.Parallel()
	exe := filled(4000)
	cnf := []byte("BOOT2 = cdrom0:\\SLUS_200.02;1\nVER = 1.00\n")
	img := buildISO(t, 26, "",
		isoFile{name: "SYSTEM.CNF", lba: 22, data: cnf},
		isoFile{name: "SLUS_200.02", lba: 23, data: exe},
	)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.iso", img, 0o600))
	got, err := hashDisc(fs, "/d/game.iso", hashPS2)
	require.NoError(t, err)
	assert.Equal(t, sumOf(append([]byte("SLUS_200.02"), exe...)), got)
}

func TestHashPSPDisc(t *testing.T) {
	t.Parallel()
	sfo, eboot := filled(300), filled(2500)
	// PSP_GAME at 21 holds PARAM.SFO and SYSDIR at 22, which holds EBOOT.BIN.
	img := buildISO(t, 30, "PSP_GAME", isoFile{name: "PARAM.SFO", lba: 24, data: sfo})
	sub := img[21*sectorData:]
	off := 0
	for sub[off] != 0 {
		off += int(sub[off])
	}
	copy(sub[off:], dirRecord("SYSDIR", 22, sectorData, true))
	sys := img[22*sectorData:]
	off = copy(sys, dirRecord("\x00", 22, sectorData, true))
	off += copy(sys[off:], dirRecord("\x01", 21, sectorData, true))
	copy(sys[off:], dirRecord("EBOOT.BIN;1", 25, uint32(len(eboot)), false)) //nolint:gosec // test size
	copy(img[25*sectorData:], eboot)

	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.iso", img, 0o600))
	got, err := hashDisc(fs, "/d/game.iso", hashPSP)
	require.NoError(t, err)
	assert.Equal(t, sumOf(append(append([]byte(nil), sfo...), eboot...)), got)

	missing := buildISO(t, 30, "PSP_GAME", isoFile{name: "PARAM.SFO", lba: 24, data: sfo})
	require.NoError(t, afero.WriteFile(fs, "/d/missing.iso", missing, 0o600))
	_, err = hashDisc(fs, "/d/missing.iso", hashPSP)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashSegaCDDisc(t *testing.T) {
	t.Parallel()
	img := make([]byte, 20*sectorData)
	copy(img, "SEGADISCSYSTEM  ")
	copy(img[16:], filled(1000))
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.iso", img, 0o600))
	got, err := hashDisc(fs, "/d/game.iso", hashSegaCD)
	require.NoError(t, err)
	assert.Equal(t, sumOf(img[:512]), got)

	require.NoError(t, afero.WriteFile(fs, "/d/other.iso", make([]byte, 20*sectorData), 0o600))
	_, err = hashDisc(fs, "/d/other.iso", hashSegaCD)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashNeoGeoCDDisc(t *testing.T) {
	t.Parallel()
	prg1, prg2 := filled(3000), filled(100)
	ipl := []byte("PROG1.PRG,0,00000000\r\nPROG2.PRG,0,00100000\r\nFIX.FIX,0,0\r\n")
	img := buildISO(t, 30, "",
		isoFile{name: "IPL.TXT", lba: 22, data: ipl},
		isoFile{name: "PROG1.PRG", lba: 23, data: prg1},
		isoFile{name: "PROG2.PRG", lba: 25, data: prg2},
	)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.iso", img, 0o600))
	got, err := hashDisc(fs, "/d/game.iso", hashNeoGeoCD)
	require.NoError(t, err)
	assert.Equal(t, sumOf(append(append([]byte(nil), prg1...), prg2...)), got)
}

func TestParseCue(t *testing.T) {
	t.Parallel()
	ct, err := parseCue(strings.NewReader(string(rune(0xFEFF)) +
		"REM test\nFILE \"Game (Track 1).bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 00 00:00:00\n" +
		"    INDEX 01 00:02:00\nFILE \"Game (Track 2).bin\" BINARY\n  TRACK 02 AUDIO\n"))
	require.NoError(t, err)
	assert.Equal(t, "Game (Track 1).bin", ct.file)
	assert.Equal(t, "MODE1/2352", ct.mode)
	assert.Equal(t, int64(150), ct.index)

	ct, err = parseCue(strings.NewReader("FILE game.bin BINARY\nTRACK 01 MODE2/2352\nINDEX 01 00:00:00\n"))
	require.NoError(t, err)
	assert.Equal(t, "game.bin", ct.file)

	for _, bad := range []string{
		"FILE \"a.bin\" BINARY\nTRACK 02 MODE1/2352\nINDEX 01 00:00:00\n",
		"FILE \"a.bin\" BINARY\nTRACK 01 MODE1/2352\n",
		"TRACK 01 MODE1/2352\nINDEX 01 00:00:00\n",
		"FILE \"a.bin\" BINARY\nTRACK 01 MODE1/2352\nINDEX 01 00:xx:00\n",
	} {
		_, err := parseCue(strings.NewReader(bad))
		require.ErrorIs(t, err, errNoHash, bad)
	}
}

func TestOpenCueRefusesPathsOutsideItsFolder(t *testing.T) {
	t.Parallel()
	img, _ := psxDisc(t)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/secret.bin", toRaw(img), 0o600))
	for _, name := range []string{
		"../secret.bin", "/secret.bin", `C:\secret.bin`, `..\secret.bin`, "a/../../secret.bin",
	} {
		cue := "FILE \"" + name + "\" BINARY\nTRACK 01 MODE2/2352\nINDEX 01 00:00:00\n"
		require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.cue", []byte(cue), 0o600))
		_, err := hashDisc(fs, "/roms/psx/game.cue", hashPSX)
		require.ErrorIs(t, err, errNoHash, name)
	}
	audio := "FILE \"game.bin\" BINARY\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n"
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.cue", []byte(audio), 0o600))
	_, err := hashDisc(fs, "/roms/psx/game.cue", hashPSX)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashDiscCHDNeedsRealFiles(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/d/game.chd", []byte("MComprHD"), 0o600))
	_, err := hashDisc(fs, "/d/game.chd", hashPSX)
	require.ErrorIs(t, err, errNoHash)
}

func FuzzHashDisc(f *testing.F) {
	f.Add([]byte("FILE \"g.bin\" BINARY\nTRACK 01 MODE2/2352\nINDEX 01 00:00:00\n"), []byte("BOOT = cdrom:\\A;1"))
	f.Add([]byte("REM SESSION 01\nFILE \"g.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 05:00:00\n"+
		"  TRACK 02 AUDIO\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\nREM SESSION 02\n"+
		"  TRACK 03 MODE1/2048\n    INDEX 01 00:00:10\n"), []byte("SEGA SEGAKATANA PC-FX:Hu_CD-ROM"))
	f.Add([]byte("3\n1 0 4 2048 g.bin 0\n3 45000 4 2352 \"g.bin\" 0\n"), []byte("PC Engine CD-ROM SYSTEM"))
	f.Add(cue1("g.bin"), rcPCECD(4))
	f.Add(cue1("g.bin"), rcPCFX(4))
	f.Fuzz(func(t *testing.T, cue, data []byte) {
		fs := afero.NewMemMapFs()
		if err := afero.WriteFile(fs, "/d/g.cue", cue, 0o600); err != nil {
			t.Skip()
		}
		img := make([]byte, 20*sectorData)
		copy(img[16*sectorData:], "\x01CD001")
		copy(img, data)
		if err := afero.WriteFile(fs, "/d/g.bin", img, 0o600); err != nil {
			t.Skip()
		}
		for _, m := range []hashMethod{hashPSX, hashPS2, hashSegaCD, hashPSP, hashNeoGeoCD} {
			_, _ = hashDisc(fs, "/d/g.cue", m)
			_, _ = hashDisc(fs, "/d/g.bin", m)
		}
		_ = afero.WriteFile(fs, "/d/g.gdi", cue, 0o600)
		_ = afero.WriteFile(fs, "/d/g.m3u", cue, 0o600)
		cds := []hashMethod{hashPCECD, hashPCFX, hash3DO, hashDreamcast, hashFMTowns, hashJaguarCD, hashPS3}
		for _, m := range cds {
			for _, p := range []string{"/d/g.cue", "/d/g.bin", "/d/g.gdi", "/d/g.m3u"} {
				_, _ = hashFile(fs, p, int64(len(img)), m)
			}
		}
		_, _ = hashFile(fs, "/d/g.bin", int64(len(img)), hashWii)
	})
}

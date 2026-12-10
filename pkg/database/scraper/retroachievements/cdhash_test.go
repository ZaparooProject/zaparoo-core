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
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The images and expected hashes in this file are rcheevos's own, from its
// test/hash/hash_data.c and test/hash/test_rc_hash_disc.c, so a passing test
// shows Core computes the hash rcheevos does.

// rcFill is rcheevos's fill_image: pseudo-random runs seeded by the size.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcFill(b []byte) {
	size := uint64(len(b))
	seed := int32(uint32(size ^ size>>8 ^ (size-1)*25387))
	i := 0
	for size > 0 {
		count, value := 1, byte(0)
		switch seed & 0xFF {
		case 0:
			count = int(uint64((seed>>8)&0x3F) &^ (size & 0x0F))
			if count == 0 {
				count = 1
			}
		case 1:
			count, value = int((seed>>8)&0x07)+1, byte(seed>>16)
		case 2:
			count, value = int((seed>>8)&0x03)+1, byte(seed>>16)^0xFF
		case 3:
			count, value = int((seed>>8)&0x03)+1, byte(seed>>16)^0xA5
		case 4:
			count, value = int((seed>>8)&0x03)+1, byte(seed>>16)^0xC3
		case 5:
			count, value = int((seed>>8)&0x03)+1, byte(seed>>16)^0x96
		case 6, 7:
			count, value = int((seed>>8)&0x03)+1, byte(seed>>16)^0x78
		default:
			value = byte((seed >> 8) ^ (seed >> 16))
		}
		for {
			b[i] = value
			i++
			size--
			count--
			if size == 0 || count == 0 {
				break
			}
		}
		seed = (seed*0x41C64E6D + 12345) & 0x7FFFFFFF
	}
}

func rcGeneric(n int) []byte {
	b := make([]byte, n)
	rcFill(b)
	return b
}

// rcISO is rcheevos's generate_iso9660_bin: a volume descriptor at sector
// 16 and a root directory at sector 17.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcISO(sectors int, label string) []byte {
	img := make([]byte, sectors*sectorData)
	vd := img[16*sectorData:]
	copy(vd, []byte{0x01, 'C', 'D', '0', '0', '1', 0x01, 0x00})
	copy(vd[40:], label)
	for i := range 4 {
		vd[80+i] = byte(sectors >> (8 * i))
		img[87-i] = byte(sectors >> (8 * i))
	}
	vd[128], vd[129] = 0x00, 0x08
	vd[158] = 17
	img[17*sectorData-4] = 18
	return img
}

// rcISOFile is rcheevos's generate_iso9660_file: it adds a file, and any
// directory on its backslash-separated path, at the next free sectors. nil
// contents are filled.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcISOFile(img []byte, name string, contents []byte, size int) []byte {
	const root = 17 * sectorData
	entry := root
	next := int(img[root-4]) | int(img[root-3])<<8 | int(img[root-2])<<16
	name = strings.TrimPrefix(name, `\`)
	for {
		sep := strings.IndexByte(name, '\\')
		if sep < 0 {
			break
		}
		dir := name[:sep]
		found := false
		for img[entry] != 0 {
			if img[entry+25] != 0 && img[entry+33+len(dir)] == 0 && string(img[entry+33:entry+33+len(dir)]) == dir {
				entry = int(img[entry+2]) * sectorData
				found = true
				break
			}
			entry += int(img[entry])
		}
		if !found {
			img[entry] = byte(len(dir) + 48)
			img[entry+2], img[entry+3] = byte(next), byte(next>>8)
			img[entry+25] = 2
			img[entry+32] = byte(len(dir))
			copy(img[entry+33:], dir)
			img[entry+33+len(dir)] = 0
			entry = next * sectorData
			next++
		}
		name = name[sep+1:]
	}
	for img[entry] != 0 {
		entry += int(img[entry])
	}
	img[entry] = byte(len(name) + 48)
	img[entry+2], img[entry+3] = byte(next), byte(next>>8)
	img[entry+10], img[entry+11], img[entry+12] = byte(size), byte(size>>8), byte(size>>16)
	img[entry+32] = byte(len(name) + 2)
	copy(img[entry+33:], name)
	img[entry+33+len(name)], img[entry+34+len(name)] = ';', '1'
	data := img[next*sectorData:]
	if contents != nil {
		copy(data, contents[:size])
	} else {
		rcFill(data[:size])
	}
	next += (size + sectorData - 1) / sectorData
	img[root-4], img[root-3], img[root-2] = byte(next), byte(next>>8), byte(next>>16)
	return data
}

// rc3DO is rcheevos's generate_3do_bin.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rc3DO(rootSectors, binary int) []byte {
	header := []byte{
		0x01, 0x5A, 0x5A, 0x5A, 0x5A, 0x5A, 0x01, 0x00,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		'C', 'D', '-', 'R', 'O', 'M', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0x2D, 0x79, 0x6E, 0x96,
		0x00, 0x00, 0x08, 0x00,
		0x00, 0x00, 0x05, 0x00,
		0x31, 0x5a, 0xf2, 0xe6,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x08, 0x00,
		0x00, 0x00, 0x00, 0x06,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
	}
	dir := []byte{
		0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0xA4, 0x00, 0x00, 0x00, 0x14,
		0x00, 0x00, 0x00, 0x07, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		'f', 'o', 'l', 'd', 'e', 'r', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		'L', 'a', 'u', 'n', 'c', 'h', 'M', 'e', 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02,
	}
	binSectors := (binary + sectorData - 1) / sectorData
	img := make([]byte, (rootSectors+1+binSectors)*sectorData)
	copy(img, header)
	img[0x5B] = byte(rootSectors)
	off := sectorData
	for i := range rootSectors {
		copy(img[off:], dir)
		e := img[off+0x14+0x48:]
		if i < rootSectors-1 {
			img[off], img[off+1], img[off+2], img[off+3] = 0, 0, 0, byte(i+1)
			copy(e[0x20:], "filename")
		} else {
			e[0x11], e[0x12], e[0x13] = byte(binary>>16), byte(binary>>8), byte(binary)
			e[0x16], e[0x17] = byte(binSectors>>8), byte(binSectors)
			e[0x47] = byte(i + 2)
		}
		if i > 0 {
			img[off+4], img[off+5], img[off+6], img[off+7] = 0, 0, 0, byte(i-1)
		}
		off += sectorData
	}
	rcFill(img[off : off+binary])
	return img
}

// rcDreamcast is rcheevos's generate_dreamcast_bin, whose boot file the
// directory places at firstSector+18.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcDreamcast(firstSector, binary int) []byte {
	ip := "SEGA SEGAKATANA SEGA ENTERPRISES5966 GD-ROM1/1   U      918FA01 X-1234N   V1.001" +
		"20200910        1ST_READ.BIN    RETROACHIEVEMENTUNIT TEST       " +
		strings.Repeat(" ", 7*16)
	dir := []byte{
		0x30, 0x00, 0xD9, 0xAF, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x0E,
		'1', 'S', 'T', '_', 'R', 'E', 'A', 'D', '.', 'B', 'I', 'N', ';', '1',
	}
	binSectors := (binary + sectorData - 1) / sectorData
	img := make([]byte, (binSectors+18)*sectorData)
	copy(img, ip)
	copy(img[16*sectorData:], "\x01CD001")
	vd := img[16*sectorData+156:]
	root := 45017
	vd[2], vd[3], vd[4] = byte(root), byte(root>>8), byte(root>>16)
	rec := img[17*sectorData:]
	copy(rec, dir)
	firstSector += 18
	rec[2], rec[3], rec[4] = byte(firstSector), byte(firstSector>>8), byte(firstSector>>16)
	rec[10], rec[11], rec[12], rec[13] = byte(binary), byte(binary>>8), byte(binary>>16), byte(binary>>24)
	rcFill(img[18*sectorData:])
	return img
}

// rcPCECD is rcheevos's generate_pce_cd_bin.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcPCECD(binSectors int) []byte {
	header := append([]byte{
		0x00, 0x00, 0x02, 0x14, 0x00, 0x40, 0x00, 0x40, 0, 1, 2, 3, 4, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	}, "PC Engine CD-ROM SYSTEM\x00Copyright HUDSON SOFT / NEC Home Electronics,Ltd.\x00GAMENAME              "...)
	img := make([]byte, (binSectors+2)*sectorData)
	copy(img[sectorData:], header)
	img[sectorData+3] = byte(binSectors)
	rcFill(img[2*sectorData:])
	return img
}

// rcPCFX is rcheevos's generate_pcfx_bin.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcPCFX(binSectors int) []byte {
	header := make([]byte, 0, 160)
	header = append(header, "GAMENAME"...)
	header = append(header, make([]byte, 24)...)
	header = append(header, 0x02, 0, 0, 0, 0x14, 0, 0, 0, 0x00, 0x80, 0, 0, 0x00, 0x80, 0, 0)
	header = append(header, "N/A\x00rcheevostest"...)
	header = append(header, make([]byte, 48)...)
	header = append(header, 0, 0, 0, 0, 0x00, 0x01, 0x01, 0x00)
	header = append(header, "2020XXXX"...)
	img := make([]byte, (binSectors+2)*sectorData)
	copy(img, "PC-FX:Hu_CD-ROM")
	copy(img[sectorData:], header)
	img[sectorData+0x24] = byte(binSectors)
	rcFill(img[2*sectorData:])
	return img
}

// rcJaguarCD is rcheevos's generate_jaguarcd_bin.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcJaguarCD(headerOffset, binary int, swapped bool) []byte {
	size := (binary + 64 + 32 + 8 + sectorRaw - 1) / sectorRaw * sectorRaw
	img := make([]byte, size)
	for i := 0; i < 64; i += 4 {
		copy(img[headerOffset+i:], "ATRI")
	}
	copy(img[headerOffset+64:], "ATARI APPROVED DATA HEADER ATRI ")
	img[headerOffset+64+32+2] = 0xA0
	img[headerOffset+64+32+5] = byte(binary >> 16)
	img[headerOffset+64+32+6] = byte(binary >> 8)
	img[headerOffset+64+32+7] = byte(binary)
	rcFill(img[headerOffset+64+32+8:])
	if swapped {
		swapPairs(img)
	}
	return img
}

// rcTo2352 is rcheevos's convert_to_2352: raw sectors with a sync pattern
// and the address of firstSector onwards.
//
//nolint:gosec // rcheevos's fixtures truncate to bytes as C does.
func rcTo2352(img []byte, firstSector int) []byte {
	sync := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	n := (len(img) + sectorData - 1) / sectorData
	out := make([]byte, n*sectorRaw)
	addr := firstSector + 150
	for i := range n {
		s := out[i*sectorRaw:]
		copy(s, sync)
		m, sec, f := addr/75/60, addr/75%60, addr%75
		s[12], s[13], s[14] = byte(m/10<<4|m%10), byte(sec/10<<4|sec%10), byte(f/10<<4|f%10)
		s[15] = 2
		copy(s[16:16+sectorData], img[i*sectorData:])
		addr++
	}
	return out
}

func writeFiles(t *testing.T, files map[string][]byte) afero.Fs {
	t.Helper()
	fs := afero.NewMemMapFs()
	for name, data := range files {
		require.NoError(t, afero.WriteFile(fs, name, data, 0o600))
	}
	return fs
}

func requireHash(t *testing.T, fs afero.Fs, p string, method hashMethod, want string) {
	t.Helper()
	st, err := fs.Stat(p)
	require.NoError(t, err)
	got, err := hashFile(fs, p, st.Size(), method)
	require.NoError(t, err, p)
	assert.Equal(t, want, got, p)
}

func requireNoHash(t *testing.T, fs afero.Fs, p string, method hashMethod) {
	t.Helper()
	st, err := fs.Stat(p)
	require.NoError(t, err)
	_, err = hashFile(fs, p, st.Size(), method)
	require.ErrorIs(t, err, errNoHash, p)
}

// cue1 is a cue sheet naming one 2048-byte-sector data track.
func cue1(bin string) []byte {
	return []byte("FILE \"" + bin + "\" BINARY\n  TRACK 01 MODE1/2048\n    INDEX 01 00:00:00\n")
}

func TestRcheevosFill(t *testing.T) {
	t.Parallel()
	// The GameCube image rcheevos hashes to c7803b704fa43d22d8f6e55f4789cb45
	// is filled the same way, which pins the port of fill_image.
	img := make([]byte, 32<<20)
	rcFill(img)
	copy(img[0x1C:], []byte{0xC2, 0x33, 0x9F, 0x3D})
	for i := range 8 {
		img[0x2440+0x14+i] = 0
		if i%4 == 3 {
			img[0x2440+0x14+i] = 0xFF
		}
	}
	copy(img[0x420:], []byte{0, 0, 0x30, 0})
	for i := range 18 * 4 {
		img[0x3000+i], img[0x3000+0x90+i] = 0, 0
		if i%4 == 2 {
			img[0x3000+i] = byte(0x30 + 1 + i/4)
		}
		if i%8 == 3 {
			img[0x3000+0x90+i] = 0xFF
		}
	}
	got, err := hashGameCubeFile(bytes.NewReader(img), int64(len(img)))
	require.NoError(t, err)
	assert.Equal(t, "c7803b704fa43d22d8f6e55f4789cb45", got)
}

func TestHash3DO(t *testing.T) {
	t.Parallel()
	lower := rc3DO(1, 6543)
	copy(lower[sectorData+0x14+0x48+0x20:], "launchme")
	noLaunch := rc3DO(1, 6543)
	copy(noLaunch[sectorData+0x14+0x48+0x20:], "filename")
	bad := rc3DO(1, 12)
	bad[3] = 0x34
	fs := writeFiles(t, map[string][]byte{
		"/d/big.bin":   rc3DO(1, 123456),
		"/d/game.bin":  rc3DO(1, 9347),
		"/d/game.iso":  rc3DO(1, 9347),
		"/d/game.cue":  cue1("game.bin"),
		"/d/long.bin":  rc3DO(3, 6543),
		"/d/game.m3u":  []byte("game.cue"),
		"/d/lower.bin": lower,
		"/d/nolm.bin":  noLaunch,
		"/d/bad.bin":   bad,
	})

	requireHash(t, fs, "/d/big.bin", hash3DO, "9b2266b8f5abed9c12cce780750e88d6")
	requireHash(t, fs, "/d/game.cue", hash3DO, "257d1d19365a864266b236214dbea29c")
	requireHash(t, fs, "/d/game.iso", hash3DO, "257d1d19365a864266b236214dbea29c")
	requireHash(t, fs, "/d/game.m3u", hash3DO, "257d1d19365a864266b236214dbea29c")
	requireHash(t, fs, "/d/lower.bin", hash3DO, "59622882e3261237e8a1e396825ae4f5")
	requireHash(t, fs, "/d/long.bin", hash3DO, "8979e876ae502e0f79218f7ff7bd8c2a")
	requireNoHash(t, fs, "/d/nolm.bin", hash3DO)
	requireNoHash(t, fs, "/d/bad.bin", hash3DO)
}

const jaguarCue = "REM SESSION 01\n" +
	"FILE \"track01.bin\" BINARY\n  TRACK 01 AUDIO\n    INDEX 01 00:00:00\n" +
	"REM SESSION 02\n" +
	"FILE \"track02.bin\" BINARY\n  TRACK 02 AUDIO\n    INDEX 01 00:00:00\n" +
	"FILE \"track03.bin\" BINARY\n  TRACK 03 AUDIO\n    INDEX 01 00:00:00\n"

const jaguarCueTrack3 = "REM SESSION 01\n" +
	"FILE \"track01.bin\" BINARY\n  TRACK 01 AUDIO\n    INDEX 01 00:00:00\n" +
	"FILE \"track02.bin\" BINARY\n  TRACK 02 AUDIO\n    INDEX 01 00:00:00\n" +
	"REM SESSION 02\n" +
	"FILE \"track03.bin\" BINARY\n  TRACK 03 AUDIO\n    INDEX 01 00:00:00\n"

func TestHashJaguarCD(t *testing.T) {
	t.Parallel()
	for _, swapped := range []bool{false, true} {
		fs := writeFiles(t, map[string][]byte{
			"/d/game.cue":    []byte(jaguarCue),
			"/d/track02.bin": rcJaguarCD(2, 60024, swapped),
		})
		requireHash(t, fs, "/d/game.cue", hashJaguarCD, "c324d95dc5831c2d5c470eefb18c346b")
	}

	fs := writeFiles(t, map[string][]byte{
		"/d/game.cue":    []byte(jaguarCueTrack3),
		"/d/track03.bin": rcJaguarCD(1470, 99200, true),
	})
	requireHash(t, fs, "/d/game.cue", hashJaguarCD, "060e9d223c584b581cf7d7ce17c0e5dc")

	noHeader := rcJaguarCD(2, 32768, true)
	noHeader[2+64+12] = 'B'
	fs = writeFiles(t, map[string][]byte{"/d/game.cue": []byte(jaguarCue), "/d/track02.bin": noHeader})
	requireNoHash(t, fs, "/d/game.cue", hashJaguarCD)

	noSessions := strings.ReplaceAll(strings.ReplaceAll(jaguarCue, "REM SESSION 01\n", ""), "REM SESSION 02\n", "")
	fs = writeFiles(t, map[string][]byte{
		"/d/game.cue": []byte(noSessions), "/d/track03.bin": rcJaguarCD(2, 99200, true),
	})
	requireNoHash(t, fs, "/d/game.cue", hashJaguarCD)
}

func TestHashJaguarCDHomebrew(t *testing.T) {
	t.Parallel()
	kart := rcJaguarCD(2, 986742, true)
	kart[0x60] = 0x21
	copy(kart[0xA2:], kart[0x62:0x6A])
	for _, at := range []int{0x62, 0x72, 0x82, 0x92} {
		copy(kart[at:], "RTKARTKARTKARTKA")
	}
	fs := writeFiles(t, map[string][]byte{
		"/d/game.cue":    []byte(jaguarCueTrack3),
		"/d/track02.bin": kart,
		"/d/track03.bin": rcJaguarCD(2, 45760, true),
	})
	// rcheevos's test stands its boot loader in for the homebrew one.
	got, err := hashJaguarCDDisc(fs, "/d/game.cue", "4e4114b2675eff21bb77dd41e141ddd6")
	require.NoError(t, err)
	assert.Equal(t, "3fdf70e362c845524c9e447aacaed0a9", got)
}

func TestHashDreamcastGDI(t *testing.T) {
	t.Parallel()
	single := rcDreamcast(45000, 1458208)
	fs := writeFiles(t, map[string][]byte{
		"/d/game.gdi": []byte("3\r\n1 0 4 2048 track01.bin 0\r\n2 450 0 2352 track02.raw 0\r\n" +
			"3 45000 4 2048 track03.bin 0\r\n"),
		"/d/track03.bin": single,
	})
	requireHash(t, fs, "/d/game.gdi", hashDreamcast, "2a550500caee9f06e5d061fe10a46f6e")

	// The boot file is on the last track when the first data track does not
	// reach it.
	split := rcDreamcast(548106, 1830912)
	fs = writeFiles(t, map[string][]byte{
		"/d/game.gdi": []byte("26\n1 0 4 2048 track01.bin 0\n2 450 0 2352 track02.raw 0\n" +
			"3 45000 4 2048 \"track03.bin\" 0\n25 548000 0 2352 track25.raw 0\n" +
			"26 548106 4 2048 track26.bin 0\n"),
		"/d/track03.bin": split,
		"/d/track26.bin": split,
	})
	requireHash(t, fs, "/d/game.gdi", hashDreamcast, "771e56aff169230ede4505013a4bcf9f")
}

func TestHashDreamcastCue(t *testing.T) {
	t.Parallel()
	img := rcTo2352(rcDreamcast(45000, 1697028), 45000)
	cue := "FILE \"track01.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n" +
		"FILE \"track02.bin\" BINARY\n  TRACK 02 AUDIO\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n" +
		"FILE \"track03.bin\" BINARY\n  TRACK 03 MODE1/2352\n    INDEX 01 00:00:00\n" +
		"FILE \"track04.bin\" BINARY\n  TRACK 04 AUDIO\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n" +
		"FILE \"track05.bin\" BINARY\n  TRACK 05 MODE1/2352\n    INDEX 00 00:00:00\n    INDEX 01 00:03:00\n"
	fs := writeFiles(t, map[string][]byte{
		"/d/game.cue":    []byte(cue),
		"/d/track01.bin": img[:1425312],
		"/d/track02.bin": img[:1589952],
		"/d/track03.bin": img,
		"/d/track04.bin": img[:1237152],
		"/d/track05.bin": img,
		"/d/game.m3u":    []byte("#EXTM3U\r\n\r\ngame.cue  \r\n"),
	})
	requireHash(t, fs, "/d/game.cue", hashDreamcast, "c952864c3364591d2a8793ce2cfbf3a0")
	requireHash(t, fs, "/d/game.m3u", hashDreamcast, "c952864c3364591d2a8793ce2cfbf3a0")
	requireNoHash(t, fs, "/d/track03.bin", hashDreamcast)
}

func TestHashFMTownsCD(t *testing.T) {
	t.Parallel()
	img := rcISO(256, "TEST")
	rcISOFile(img, "AUTOEXEC.BAT", rcGeneric(177), 177)
	rcISOFile(img, "MENU.EXP", rcGeneric(240602), 240602)
	rcISOFile(img, `GAME\GAME.EXP`, rcGeneric(203075), 203075)
	ipl := rcISO(1024, "TEST")
	copy(ipl, "IPL4")
	fs := writeFiles(t, map[string][]byte{
		"/d/game.iso": img,
		"/d/ipl4.iso": ipl,
		"/d/game.cue": cue1("game.iso"),
		"/d/none.iso": rcISO(64, "TEST"),
	})
	requireHash(t, fs, "/d/game.iso", hashFMTowns, "9f1cfd0565d4c5278b34f9fc3be60d5d")
	requireHash(t, fs, "/d/game.cue", hashFMTowns, "9f1cfd0565d4c5278b34f9fc3be60d5d")
	requireHash(t, fs, "/d/ipl4.iso", hashFMTowns, "a8068090b3da7c49847c8c45bf794ee2")
	requireNoHash(t, fs, "/d/none.iso", hashFMTowns)
}

func TestHashPCECD(t *testing.T) {
	t.Parallel()
	bad := rcPCECD(72)
	bad[sectorData+0x24] = 0x34
	fs := writeFiles(t, map[string][]byte{
		"/d/game.bin": rcPCECD(72),
		"/d/game.cue": cue1("game.bin"),
		"/d/bad.bin":  bad,
		"/d/bad.cue":  cue1("bad.bin"),
	})
	requireHash(t, fs, "/d/game.cue", hashPCECD, "6565819195a49323e080e7539b54f251")
	requireNoHash(t, fs, "/d/bad.cue", hashPCECD)
	// rcheevos hashes a PC Engine CD only through a cue sheet or CHD.
	requireNoHash(t, fs, "/d/game.bin", hashPCECD)
}

func TestHashPCFX(t *testing.T) {
	t.Parallel()
	bad := rcPCFX(72)
	bad[12] = 0x34
	fs := writeFiles(t, map[string][]byte{
		"/d/game.bin": rcPCFX(72),
		"/d/game.cue": cue1("game.bin"),
		"/d/bad.bin":  bad,
		"/d/bad.cue":  cue1("bad.bin"),
		// Battle Heat is formatted as a PC Engine CD.
		"/d/pce.bin":  rcPCECD(72),
		"/d/pce2.bin": rcPCECD(72),
		"/d/pce.cue": []byte("FILE \"pce.bin\" BINARY\n  TRACK 01 MODE1/2048\n    INDEX 01 00:00:00\n" +
			"FILE \"pce2.bin\" BINARY\n  TRACK 02 MODE1/2048\n    INDEX 01 00:00:00\n"),
	})
	requireHash(t, fs, "/d/game.cue", hashPCFX, "0a03af66559b8529c50c4e7788379598")
	requireNoHash(t, fs, "/d/bad.cue", hashPCFX)
	requireHash(t, fs, "/d/pce.cue", hashPCFX, "6565819195a49323e080e7539b54f251")
}

func ps3Disc(sfo, eboot bool) []byte {
	img := rcISO(160, "TEST")
	if sfo {
		rcISOFile(img, `PS3_GAME\PARAM.SFO`, rcGeneric(690), 690)
	}
	if eboot {
		rcISOFile(img, `PS3_GAME\USRDIR\EBOOT.BIN`, rcGeneric(273470), 273470)
	}
	return img
}

func TestHashPS3(t *testing.T) {
	t.Parallel()
	const want = "27ec2f9b7238b2ef29af31ddd254f201"
	sfo, eboot := rcGeneric(690), rcGeneric(273470)
	fs := writeFiles(t, map[string][]byte{
		"/d/game.iso":                       ps3Disc(true, true),
		"/d/game.m3u":                       []byte("game.iso"),
		"/d/nosfo.iso":                      ps3Disc(false, true),
		"/d/noeboot.iso":                    ps3Disc(true, false),
		"/x/Game/PS3_GAME/PARAM.SFO":        sfo,
		"/x/Game/PS3_GAME/USRDIR/EBOOT.BIN": eboot,
		"/p/NPUB30000/PARAM.SFO":            sfo,
		"/p/NPUB30000/USRDIR/EBOOT.BIN":     eboot,
		"/f/PARAM.SFO":                      sfo,
		"/f/EBOOT.BIN":                      eboot,
		"/n/EBOOT.BIN":                      eboot,
	})
	requireHash(t, fs, "/d/game.iso", hashPS3, want)
	requireHash(t, fs, "/d/game.m3u", hashPS3, want)
	requireNoHash(t, fs, "/d/nosfo.iso", hashPS3)
	requireNoHash(t, fs, "/d/noeboot.iso", hashPS3)
	requireHash(t, fs, "/x/Game/PS3_GAME/USRDIR/EBOOT.BIN", hashPS3, want)
	requireHash(t, fs, "/p/NPUB30000/USRDIR/EBOOT.BIN", hashPS3, want)
	requireHash(t, fs, "/f/EBOOT.BIN", hashPS3, want)
	requireNoHash(t, fs, "/n/EBOOT.BIN", hashPS3)
}

func TestPS3ParamPath(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "/g/PS3_GAME/PARAM.SFO", ps3ParamPath("/g/PS3_GAME/USRDIR/EBOOT.BIN"))
	assert.Equal(t, `C:\g\PS3_GAME\PARAM.SFO`, ps3ParamPath(`C:\g\PS3_GAME\USRDIR\EBOOT.BIN`))
	assert.Equal(t, "/g/BLUS1/PARAM.SFO", ps3ParamPath("/g/BLUS1/USRDIR/EBOOT.BIN"))
	assert.Equal(t, "/g/PARAM.SFO", ps3ParamPath("/g/game.elf"))
	assert.Equal(t, "PARAM.SFO", ps3ParamPath("EBOOT.BIN"))
}

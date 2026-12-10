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
	"crypto/md5" //nolint:gosec // RetroAchievements identifies files by MD5
	"fmt"
	"hash"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/spf13/afero"
)

// These ports of rcheevos's disc hashes keep its reads as they are,
// including a read past a track's end leaving the buffer as it was. Loops
// rcheevos does not bound are bounded here.

const (
	// cdFilesMax and cdPathsMax bound a disc file listing as rcheevos does.
	cdFilesMax = 64
	cdPathsMax = 2048
	// cdListDepth bounds how deep a disc file listing descends.
	cdListDepth = 64
	// fmTownsMaxBytes bounds how much an FM Towns disc's files add up to.
	fmTownsMaxBytes = 4 * hashMaxBytes
	// ps3MaxBytes bounds a PS3 executable read whole.
	ps3MaxBytes = 256 << 20
	// jaguarHomebrewHash is the hash of the boot loader Jaguar CD homebrew
	// shares, whose game is on track 2.
	jaguarHomebrewHash = "254487b59ab21bc005338e85cbf9fd2f"
)

// hashCD hashes a disc image, or a PS3 executable, by its console's rule.
func hashCD(fs afero.Fs, p string, method hashMethod) (string, error) {
	ext := strings.ToLower(path.Ext(p))
	switch method {
	case hashPCECD:
		if ext != ".cue" && ext != ".chd" {
			return "", errNoHash
		}
		return withCD(fs, p, trackFirstData, func(t *track) (string, error) { return t.hashPCE() })
	case hashPCFX:
		return hashPCFXDisc(fs, p)
	case hash3DO:
		return withCD(fs, p, 1, func(t *track) (string, error) { return t.hash3DO() })
	case hashDreamcast:
		return hashDreamcastDisc(fs, p)
	case hashFMTowns:
		return withCD(fs, p, 1, func(t *track) (string, error) { return t.hashFMTowns() })
	case hashJaguarCD:
		return hashJaguarCDDisc(fs, p, "")
	case hashPS3:
		if ext == ".iso" || ext == ".chd" {
			return withCD(fs, p, 1, func(t *track) (string, error) { return t.hashPS3() })
		}
		return hashPS3Files(fs, p)
	default:
		return "", errNoHash
	}
}

func withCD(fs afero.Fs, p string, sel uint32, fn func(*track) (string, error)) (string, error) {
	t, err := openCD(fs, p, sel)
	if err != nil {
		return "", err
	}
	defer t.close()
	return fn(t)
}

// hashPCE hashes a PC Engine CD track: its header's title and the boot
// program's sectors it names, or a GameExpress disc's BOOT.BIN.
func (t *track) hashPCE() (string, error) {
	buf := make([]byte, sectorData)
	first := t.firstSector()
	if t.read(first+1, buf[:128]) < 128 {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	if string(buf[32:55]) == "PC Engine CD-ROM SYSTEM" {
		_, _ = h.Write(buf[106:128])
		sector := uint32(buf[0])<<16 + uint32(buf[1])<<8 + uint32(buf[2]) + first
		for n := buf[3]; n > 0; n-- {
			t.read(sector, buf)
			_, _ = h.Write(buf)
			sector++
		}
		return md5Hex(h), nil
	}
	lba, size, ok := t.find("BOOT.BIN")
	if !ok || size >= hashMaxBytes {
		return "", errNoHash
	}
	for size > sectorData {
		t.read(lba, buf)
		_, _ = h.Write(buf)
		lba++
		size -= sectorData
	}
	if size > 0 {
		t.read(lba, buf[:size])
		_, _ = h.Write(buf[:size])
	}
	return md5Hex(h), nil
}

// hashPCFXDisc hashes a PC-FX disc: the boot header and program on its
// largest data track, else on track 2, else a disc formatted as a PC Engine
// CD.
func hashPCFXDisc(fs afero.Fs, p string) (string, error) {
	const marker = "PC-FX:Hu_CD-ROM"
	t, err := openCD(fs, p, trackLargest)
	if err != nil {
		return "", err
	}
	buf := make([]byte, sectorData)
	sector := t.firstSector()
	t.read(sector, buf[:32])
	if !bytes.HasPrefix(buf, []byte(marker)) {
		t.close()
		if t, err = openCD(fs, p, 2); err != nil {
			return "", err
		}
		sector = t.firstSector()
		t.read(sector, buf[:32])
	}
	defer t.close()
	if !bytes.HasPrefix(buf, []byte(marker)) {
		t.read(sector+1, buf[:128])
		if string(buf[32:55]) == "PC Engine CD-ROM SYSTEM" {
			return t.hashPCE()
		}
		return "", errNoHash
	}
	t.read(sector+1, buf[:128])
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(buf[:128])
	prog := uint32(buf[34])<<16 + uint32(buf[33])<<8 + uint32(buf[32]) + t.firstSector()
	n := uint32(buf[38])<<16 + uint32(buf[37])<<8 + uint32(buf[36])
	if n > hashMaxBytes/sectorData {
		return "", errNoHash
	}
	for ; n > 0; n-- {
		t.read(prog, buf)
		_, _ = h.Write(buf)
		prog++
	}
	return md5Hex(h), nil
}

func be24(b []byte) uint32 {
	return uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2])
}

// cString is b up to its first NUL.
func cString(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

// hash3DO hashes a 3DO disc: the Opera file system's volume header and the
// LaunchMe file in its root directory.
func (t *track) hash3DO() (string, error) {
	buf := make([]byte, sectorData)
	if t.read(0, buf[:132]) < 132 || !bytes.HasPrefix(buf, []byte{0x01, 0x5A, 0x5A, 0x5A, 0x5A, 0x5A, 0x01}) {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(buf[:132])
	blockSize := be24(buf[0x4D:])
	location := be24(buf[0x65:]) * blockSize
	sector := location / sectorData
	var size uint32
	for range dirMaxSectors {
		t.read(sector, buf)
		offset := uint32(buf[0x12])<<8 | uint32(buf[0x13])
		stop := be24(buf[0x0D:])
		if stop >= sectorData {
			break
		}
		for offset < stop && offset < sectorData-0x48 {
			e := buf[offset:]
			if e[0x03] == 0x02 && strings.EqualFold(string(cString(e[0x20:])), "LaunchMe") {
				blockSize = be24(e[0x0D:])
				location = be24(e[0x45:]) * blockSize
				size = be24(e[0x11:])
				break
			}
			offset += 0x48 + uint32(e[0x43])*4
		}
		if size != 0 {
			break
		}
		next := uint32(buf[2])<<8 | uint32(buf[3])
		if next == 0xFFFF {
			break
		}
		sector = (location + next*blockSize) / sectorData
	}
	if size == 0 {
		return "", errNoHash
	}
	sector = location / sectorData
	for ; size > sectorData; size -= sectorData {
		t.read(sector, buf)
		_, _ = h.Write(buf)
		sector++
	}
	t.read(sector, buf[:size])
	_, _ = h.Write(buf[:size])
	return md5Hex(h), nil
}

// hashDreamcastDisc hashes a Dreamcast disc: IP.BIN, on track 3 of a GD-ROM
// or the first data track of a CD, and the boot file it names, which is on
// that track or the last one.
func hashDreamcastDisc(fs afero.Fs, p string) (string, error) {
	const marker = "SEGA SEGAKATANA "
	buf := make([]byte, 256)
	t, err := openCD(fs, p, 3)
	if err == nil {
		t.read(t.firstSector(), buf)
	}
	if !bytes.HasPrefix(buf, []byte(marker)) {
		if t != nil {
			t.close()
		}
		if t, err = openCD(fs, p, trackFirstData); err != nil {
			return "", err
		}
		t.read(t.firstSector(), buf)
		if !bytes.HasPrefix(buf, []byte(marker)) {
			t.close()
			return "", errNoHash
		}
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(buf)
	n := 0
	for n < 16 && !isCSpace(buf[96+n]) {
		n++
	}
	if n == 0 {
		t.close()
		return "", errNoHash
	}
	exe := string(cString(buf[96 : 96+n]))
	lba, size, ok := t.find(exe)
	if !ok {
		t.close()
		return "", errNoHash
	}
	if t.read(lba, make([]byte, 1)) == 0 {
		t.close()
		if t, err = openCD(fs, p, trackLast); err != nil {
			return "", errNoHash
		}
	}
	defer t.close()
	if err := t.hashCDFile(h, lba, size); err != nil {
		return "", errNoHash
	}
	return md5Hex(h), nil
}

// cdFile is a file on a disc's ISO 9660 file system.
type cdFile struct {
	path         string
	sector, size uint32
}

// cdListing collects the files a disc listing keeps, within rcheevos's
// limits of 64 files and 2 KiB of paths.
type cdListing struct {
	keep  func(name []byte) bool
	files []cdFile
	used  int
}

// listFiles lists the files on a track's file system that keep accepts,
// as rcheevos does: each directory's files, without their version, before
// its subdirectories.
func (t *track) listFiles(keep func(name []byte) bool) []cdFile {
	pvd := make([]byte, 256)
	if t.read(t.firstSector()+16, pvd) < len(pvd) || !bytes.HasPrefix(pvd, []byte("\x01CD001")) {
		return nil
	}
	w := &dirWalk{
		t: t, ptr: -1,
		block:     uint32(pvd[128]) | uint32(pvd[129])<<8,
		sector:    uint32(pvd[158]) | uint32(pvd[159])<<8 | uint32(pvd[160])<<16,
		remaining: uint32(pvd[166]) | uint32(pvd[167])<<8 | uint32(pvd[168])<<16 | uint32(pvd[169])<<24,
	}
	l := &cdListing{keep: keep}
	l.walk(w, "", 0)
	return l.files
}

func (l *cdListing) walk(w *dirWalk, dir string, depth int) {
	type subdir struct {
		name         string
		sector, size uint32
	}
	if len(l.files) == cdFilesMax {
		return
	}
	var subs []subdir
	for w.next() {
		name := w.name
		if w.buf[w.rec+25]&2 != 0 {
			// rcheevos compares the first character as a signed char.
			if len(subs) < cdFilesMax && len(name) < 32 && len(name) > 0 && name[0] >= ' ' && name[0] < 0x80 {
				sector, size := w.entry()
				subs = append(subs, subdir{name: string(cString(name)), sector: sector, size: size})
			}
			continue
		}
		end := len(name) - 1
		for end > 0 && name[end] >= '0' && name[end] <= '9' {
			end--
		}
		if end < 0 || name[end] != ';' {
			end = len(name)
		}
		name = name[:end]
		if !l.keep(name) {
			continue
		}
		p := string(name)
		if dir != "" {
			p = dir + `\` + p
		}
		if l.used+len(dir)+len(name)+2 >= cdPathsMax {
			continue
		}
		sector, size := w.entry()
		l.files = append(l.files, cdFile{path: p, sector: sector, size: size})
		l.used += len(p) + 1
		if len(l.files) == cdFilesMax {
			return
		}
	}
	if depth >= cdListDepth {
		return
	}
	for _, s := range subs {
		p := s.name
		if dir != "" {
			p = dir + `\` + s.name
		}
		if len(p) > 255 {
			p = p[:255]
		}
		w.sector, w.remaining, w.ptr = s.sector, s.size, -1
		l.walk(w, p, depth+1)
		if len(l.files) == cdFilesMax {
			return
		}
	}
}

// fmTownsProgram reports whether an FM Towns disc's file is hashed: its
// executables and AUTOEXEC.BAT.
func fmTownsProgram(name []byte) bool {
	n := len(name)
	if n <= 5 || name[n-4] != '.' {
		return false
	}
	if n == 12 && strings.EqualFold(string(name), "AUTOEXEC.BAT") {
		return true
	}
	ext := string(name[n-3:])
	return strings.EqualFold(ext, "exp") || strings.EqualFold(ext, "exe")
}

// hashFMTowns hashes an FM Towns CD: its executables and AUTOEXEC.BAT in
// path order, or, with none, the first megabyte of a disc that boots from
// its first sectors.
func (t *track) hashFMTowns() (string, error) {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	files := t.listFiles(fmTownsProgram)
	if len(files) == 0 {
		head := make([]byte, 16)
		if t.read(0, head) != len(head) || string(head[:4]) != "IPL4" {
			return "", errNoHash
		}
		_ = t.hashCDFile(h, 0, 1<<20)
		return md5Hex(h), nil
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].path < files[j].path })
	var total int64
	for _, f := range files {
		total += int64(min(f.size, hashMaxBytes))
	}
	if total > fmTownsMaxBytes {
		return "", errNoHash
	}
	for _, f := range files {
		// rcheevos hashes the files it can read and skips the rest.
		_ = t.hashCDFile(h, f.sector, f.size)
	}
	return md5Hex(h), nil
}

// hashJaguarCDDisc hashes a Jaguar CD: the boot code the first track of the
// second session's header names. The homebrew boot loader hashes as the
// homebrew game on track 2 instead. homebrew is another hash treated as
// that loader's, for tests.
func hashJaguarCDDisc(fs afero.Fs, p, homebrew string) (string, error) {
	t, err := openCD(fs, p, trackSecondSession)
	if err != nil {
		return "", err
	}
	buf := make([]byte, sectorRaw)
	sector := t.firstSector()
	t.read(sector, buf)
	swapped := false
	var offset, size uint32
	for i := 64; i < len(buf)-32-12; i++ {
		switch string(buf[i : i+32]) {
		case "TARA IPARPVODED TA AEHDAREA RT I":
			swapped, offset = true, uint32(i)+36 //nolint:gosec // i is under 2352
			o := buf[offset:]
			size = uint32(o[0])<<16 | uint32(o[1])<<24 | uint32(o[2]) | uint32(o[3])<<8
		case "ATARI APPROVED DATA HEADER ATRI ":
			swapped, offset = false, uint32(i)+36 //nolint:gosec // i is under 2352
			o := buf[offset:]
			size = uint32(o[0])<<24 | uint32(o[1])<<16 | uint32(o[2])<<8 | uint32(o[3])
		default:
			continue
		}
		break
	}
	if size == 0 {
		t.close()
		return "", errNoHash
	}
	for pass := 0; ; pass++ {
		sum, err := t.hashJaguarBoot(buf, sector, offset+4, size, swapped)
		t.close()
		if err != nil {
			return "", err
		}
		if sum != jaguarHomebrewHash || !swapped {
			if homebrew == "" || sum != homebrew {
				return sum, nil
			}
		}
		if pass == 1 {
			return sum, nil
		}
		if t, err = openCD(fs, p, 2); err != nil {
			return "", err
		}
		sector = t.firstSector()
		t.read(sector, buf)
		if string(buf[0x5E:0x66]) != "RT!IRTKA" {
			t.close()
			return "", errNoHash
		}
		offset = 0xA6
		o := buf[offset:]
		size = uint32(o[0])<<16 | uint32(o[1])<<24 | uint32(o[2]) | uint32(o[3])<<8
	}
}

// hashJaguarBoot hashes size bytes from offset into the sector buf holds
// on, swapping byte pairs first when the disc is byte-swapped.
func (t *track) hashJaguarBoot(buf []byte, sector, offset, size uint32, swapped bool) (string, error) {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	size = min(size, hashMaxBytes)
	for {
		if swapped {
			swapPairs(buf)
		}
		remaining := uint32(len(buf)) - min(offset, uint32(len(buf))) //nolint:gosec // a sector's size
		if remaining >= size {
			_, _ = h.Write(buf[offset : offset+size])
			return md5Hex(h), nil
		}
		_, _ = h.Write(buf[offset:])
		size -= remaining
		offset = 0
		sector++
		if t.read(sector, buf) != len(buf) {
			return "", errNoHash
		}
	}
}

// hashPS3 hashes a PS3 disc's PARAM.SFO and boot executable.
func (t *track) hashPS3() (string, error) {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	for _, name := range []string{`PS3_GAME\PARAM.SFO`, `PS3_GAME\USRDIR\EBOOT.BIN`} {
		lba, size, ok := t.find(name)
		if !ok {
			return "", errNoHash
		}
		if err := t.hashCDFile(h, lba, size); err != nil {
			return "", errNoHash
		}
	}
	return md5Hex(h), nil
}

// ps3ParamPath is where the PARAM.SFO of a PS3 executable is: in the
// PS3_GAME folder of an extracted disc, the title folder of an installed
// package, or beside the executable.
func ps3ParamPath(p string) string {
	var dir int
	if i := strings.Index(p, "PS3_GAME/USRDIR/"); i >= 0 {
		dir = i + len("PS3_GAME/")
	} else if i := strings.Index(p, `PS3_GAME\USRDIR\`); i >= 0 {
		dir = i + len("PS3_GAME/")
	} else if i := strings.Index(p, "USRDIR/"); i >= 0 {
		dir = i
	} else if i := strings.Index(p, `USRDIR\`); i >= 0 {
		dir = i
	} else {
		dir = strings.LastIndexAny(p, `/\`) + 1
	}
	return p[:dir] + "PARAM.SFO"
}

// hashPS3Files hashes a PS3 executable outside a disc image: its PARAM.SFO
// and itself, whole.
func hashPS3Files(fs afero.Fs, p string) (string, error) {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	for _, name := range []string{ps3ParamPath(p), p} {
		if err := hashWholeFile(fs, name, h); err != nil {
			return "", err
		}
	}
	return md5Hex(h), nil
}

// hashWholeFile adds a whole file of at most ps3MaxBytes.
func hashWholeFile(fs afero.Fs, p string, h hash.Hash) error {
	f, err := fs.Open(p)
	if err != nil {
		return errNoHash
	}
	defer func() { _ = f.Close() }()
	n, err := io.Copy(h, io.LimitReader(f, ps3MaxBytes+1))
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if n > ps3MaxBytes {
		return errNoHash
	}
	return nil
}

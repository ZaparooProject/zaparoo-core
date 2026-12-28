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
	"bufio"
	"bytes"
	"crypto/md5" //nolint:gosec // RetroAchievements identifies files by MD5
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZaparooProject/go-gameid/chd"
	"github.com/spf13/afero"
)

const (
	sectorData = 2048
	// cueMaxBytes bounds a cue sheet read.
	cueMaxBytes = 64 << 10
	// dirMaxSectors bounds how many sectors one directory lookup reads, so a
	// damaged image cannot keep it reading.
	dirMaxSectors = 1 << 14
)

// track reads the user data of one track of a disc image the way rcheevos's
// CD reader does: sectors are numbered across the disc, and the track's
// first sector in the image is sector first.
type track struct {
	r      io.ReaderAt
	closer io.Closer
	// start is the byte offset of the track's first sector in the image,
	// stride a sector's size in the image and header the bytes before its
	// user data.
	start, stride, header int64
	// first is the disc sector the track's first sector is, and pregap how
	// many sectors come before its data. rawSize is how much of a sector
	// one read takes, 2048 unless set; an audio track's is 2352. sectors,
	// when set, is how many sectors the track has.
	first, pregap, rawSize, sectors int64
}

// read reads len(b) bytes of user data from sector on, continuing into
// the sectors after it, and returns how many it got. A sector before the
// track reads nothing.
func (t *track) read(sector uint32, b []byte) int {
	//nolint:gosec // rcheevos compares and subtracts the track's first sector as uint32
	first := uint32(t.first)
	if sector < first {
		return 0
	}
	rel := int64(sector - first)
	if t.sectors > 0 && rel >= t.sectors {
		return 0
	}
	raw := t.rawSize
	if raw == 0 {
		raw = sectorData
	}
	off := t.start + rel*t.stride + t.header
	total := 0
	for int64(len(b)) > raw {
		n := readAt(t.r, b[:raw], off)
		total += n
		if int64(n) < raw {
			return total
		}
		b = b[raw:]
		off += t.stride
	}
	return total + readAt(t.r, b, off)
}

// firstSector is the sector the track's data starts at.
func (t *track) firstSector() uint32 {
	return uint32(t.first + t.pregap) //nolint:gosec // rcheevos returns it as uint32
}

func (t *track) close() {
	if t.closer != nil {
		_ = t.closer.Close()
	}
}

// openTrack opens a disc image's first track: a bare image, the file a cue
// sheet names for track 1, or, when the files are on the real file system,
// a CHD's first data track.
func openTrack(fs afero.Fs, p string) (*track, error) {
	switch strings.ToLower(path.Ext(p)) {
	case ".iso", ".bin", ".img":
		f, err := fs.Open(p)
		if err != nil {
			return nil, fmt.Errorf("open: %w", err)
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("stat: %w", err)
		}
		t := &track{r: f, closer: f}
		if !detectSector(t, 0) && !sectorFromSize(t, st.Size()) {
			_ = f.Close()
			return nil, errNoHash
		}
		return t, nil
	case ".cue":
		return openCue(fs, p)
	case ".chd":
		if _, ok := fs.(*afero.OsFs); !ok {
			return nil, errNoHash
		}
		c, err := chd.Open(p)
		if err != nil {
			return nil, fmt.Errorf("open chd: %w", err)
		}
		return &track{r: c.DataTrackSectorReader(), closer: c, stride: sectorData}, nil
	default:
		return nil, errNoHash
	}
}

// detectSector finds the sector layout from sector 16, which holds the
// ISO 9660 volume descriptor, at start: a raw sector with a sync pattern,
// or a plain 2048-byte one.
func detectSector(t *track, start int64) bool {
	sync := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	buf := make([]byte, 32)
	for _, stride := range []int64{2352, 2336} {
		if readFull(t.r, buf, start+16*stride) != nil || !bytes.HasPrefix(buf, sync) {
			continue
		}
		t.start, t.stride, t.header = start, stride, 16
		if string(buf[25:30]) == "CD001" {
			t.header = 24
		}
		return true
	}
	if readFull(t.r, buf, start+16*sectorData) == nil && string(buf[1:6]) == "CD001" {
		t.start, t.stride, t.header = start, sectorData, 0
		return true
	}
	return false
}

// sectorFromSize guesses a bare image's layout from its size.
func sectorFromSize(t *track, size int64) bool {
	switch {
	case size%2352 == 0:
		t.stride, t.header = 2352, 24
	case size%sectorData == 0:
		t.stride, t.header = sectorData, 0
	case size%2336 == 0:
		t.stride, t.header = 2336, 8
	default:
		return false
	}
	return true
}

// cueTrack is track 1 of a cue sheet.
type cueTrack struct {
	file  string
	mode  string
	index int64
}

// cueData returns track 1 of a cue sheet and the path of the data file it
// names. Only files beside or below the sheet are named.
func cueData(fs afero.Fs, p string) (ct cueTrack, dataPath string, err error) {
	f, err := fs.Open(p)
	if err != nil {
		return ct, "", fmt.Errorf("open: %w", err)
	}
	ct, err = parseCue(io.LimitReader(f, cueMaxBytes))
	_ = f.Close()
	if err != nil {
		return ct, "", err
	}
	if strings.EqualFold(ct.mode, "AUDIO") {
		return ct, "", errNoHash
	}
	dataPath, ok := besidePath(p, ct.file)
	if !ok {
		return ct, "", errNoHash
	}
	return ct, dataPath, nil
}

// besidePath is the path of a file a sheet or playlist at p names, when
// the name is relative and stays beside or below it.
func besidePath(p, name string) (string, bool) {
	name = strings.ReplaceAll(name, `\`, "/")
	if name == "" || path.IsAbs(name) || filepath.IsAbs(name) || filepath.VolumeName(name) != "" ||
		strings.Contains(name, ":") || slicesContainsDotDot(name) {
		return "", false
	}
	return path.Join(path.Dir(p), name), true
}

// openCue opens the data file a cue sheet names for track 1.
func openCue(fs afero.Fs, p string) (*track, error) {
	ct, dataPath, err := cueData(fs, p)
	if err != nil {
		return nil, err
	}
	df, err := fs.Open(dataPath)
	if err != nil {
		return nil, fmt.Errorf("open track: %w", err)
	}
	t := &track{r: df, closer: df}
	layouts := map[string][2]int64{
		"MODE1/2048": {sectorData, 0}, "MODE1/2352": {2352, 16},
		"MODE2/2352": {2352, 24}, "MODE2/2336": {2336, 8},
	}
	layout, known := layouts[strings.ToUpper(ct.mode)]
	if !known {
		_ = df.Close()
		return nil, errNoHash
	}
	start := ct.index * layout[0]
	if !detectSector(t, start) {
		t.start, t.stride, t.header = start, layout[0], layout[1]
	}
	return t, nil
}

func slicesContainsDotDot(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// parseCue reads track 1's file, mode and INDEX 01 position in sectors.
func parseCue(rd io.Reader) (cueTrack, error) {
	var out cueTrack
	var file string
	inTrack1, found := false, false
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 4096), cueMaxBytes)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), string(rune(0xFEFF))))
		word, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		switch strings.ToUpper(word) {
		case "FILE":
			if inTrack1 {
				return out, finishCue(out, found)
			}
			file = cueFileName(rest)
		case "TRACK":
			if inTrack1 {
				return out, finishCue(out, found)
			}
			num, mode, _ := strings.Cut(rest, " ")
			if n, err := strconv.Atoi(num); err != nil || n != 1 {
				return out, errNoHash
			}
			inTrack1 = true
			out.file, out.mode = file, strings.TrimSpace(mode)
		case "INDEX":
			num, at, _ := strings.Cut(rest, " ")
			if !inTrack1 || strings.TrimSpace(num) != "01" {
				continue
			}
			frames, ok := cueFrames(strings.TrimSpace(at))
			if !ok {
				return out, errNoHash
			}
			out.index, found = frames, true
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("read cue: %w", err)
	}
	return out, finishCue(out, found)
}

func finishCue(ct cueTrack, found bool) error {
	if !found || ct.file == "" {
		return errNoHash
	}
	return nil
}

// cueFileName reads a FILE line's name, quoted or not, without its type.
func cueFileName(rest string) string {
	if strings.HasPrefix(rest, `"`) {
		if end := strings.IndexByte(rest[1:], '"'); end >= 0 {
			return rest[1 : end+1]
		}
		return ""
	}
	if i := strings.LastIndexByte(rest, ' '); i > 0 {
		return rest[:i]
	}
	return rest
}

// cueFrames reads an mm:ss:ff position as a sector count.
func cueFrames(s string) (int64, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	var v [3]int64
	for i, part := range parts {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || n < 0 || n > 9999 {
			return 0, false
		}
		v[i] = n
	}
	return (v[0]*60+v[1])*75 + v[2], true
}

// dirWalk steps through ISO 9660 directory records the way rcheevos does,
// including its quirk of keeping the root directory's size when it
// descends into a subdirectory.
type dirWalk struct {
	t         *track
	name      []byte
	buf       [sectorData]byte
	ptr       int
	rec       int
	sector    uint32
	remaining uint32
	block     uint32
	reads     int
}

func (w *dirWalk) load() bool {
	w.reads++
	if w.reads > dirMaxSectors {
		return false
	}
	n := w.t.read(w.sector, w.buf[:])
	clear(w.buf[n:])
	return n > 0
}

func (w *dirWalk) next() bool {
	if w.ptr < 0 {
		if !w.load() {
			return false
		}
		w.ptr = 0
	}
	for {
		if w.ptr >= sectorData-34 || w.buf[w.ptr] == 0 {
			if w.remaining > w.block {
				w.remaining -= w.block
				w.sector++
				if w.load() {
					w.ptr = 0
					continue
				}
			}
			return false
		}
		rec := w.ptr
		nameLen := int(w.buf[rec+32])
		w.ptr += int(w.buf[rec])
		if w.ptr > sectorData || rec+33+nameLen > sectorData {
			continue
		}
		w.rec, w.name = rec, w.buf[rec+33:rec+33+nameLen]
		return true
	}
}

func (w *dirWalk) entry() (lba, size uint32) {
	b := w.buf[w.rec:]
	return uint32(b[2]) | uint32(b[3])<<8 | uint32(b[4])<<16, binary.LittleEndian.Uint32(b[10:])
}

// find looks a file up by a backslash-separated path. Directory names
// match exactly and file names may carry a ";1" version, both ignoring
// case. A sector of 0 is not found.
func (t *track) find(p string) (lba, size uint32, ok bool) {
	pvd := make([]byte, 256)
	if t.read(t.firstSector()+16, pvd) < len(pvd) || !bytes.HasPrefix(pvd, []byte("\x01CD001")) {
		return 0, 0, false
	}
	w := &dirWalk{
		t: t, ptr: -1,
		block:     uint32(binary.LittleEndian.Uint16(pvd[128:])),
		sector:    uint32(pvd[158]) | uint32(pvd[159])<<8 | uint32(pvd[160])<<16,
		remaining: binary.LittleEndian.Uint32(pvd[166:]),
	}
	p = strings.TrimPrefix(p, `\`)
	parts := strings.Split(p, `\`)
	for _, dir := range parts[:len(parts)-1] {
		found := false
		for w.next() {
			if len(w.name) == len(dir) && strings.EqualFold(string(w.name), dir) {
				w.sector, _ = w.entry()
				w.ptr = -1
				found = true
				break
			}
		}
		if !found {
			return 0, 0, false
		}
	}
	file := parts[len(parts)-1]
	for w.next() {
		if len(w.name) < len(file) || len(w.name) > len(file) && w.name[len(file)] != ';' {
			continue
		}
		if strings.EqualFold(string(w.name[:len(file)]), file) {
			lba, size = w.entry()
			return lba, size, lba != 0
		}
	}
	return 0, 0, false
}

// hashCDFile adds the first 64 MiB of a file on the disc.
func (t *track) hashCDFile(h hash.Hash, lba, size uint32) error {
	buf := make([]byte, sectorData)
	n := t.read(lba, buf)
	if n < sectorData {
		return errors.New("short read on disc")
	}
	size = min(size, hashMaxBytes)
	if int64(size) < int64(n) {
		n = int(size)
	}
	for {
		_, _ = h.Write(buf[:n])
		if size <= uint32(n) {
			return nil
		}
		size -= uint32(n)
		lba++
		n = t.read(lba, buf[:min(size, sectorData)])
		if n == 0 {
			return nil
		}
	}
}

// hashDisc hashes a disc image by its console's rule.
func hashDisc(fs afero.Fs, p string, method hashMethod) (string, error) {
	t, err := openTrack(fs, p)
	if err != nil {
		return "", err
	}
	defer t.close()
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	switch method {
	case hashPSX, hashPS2:
		err = t.hashPlayStation(h, method == hashPSX)
	case hashSegaCD:
		buf := make([]byte, 512)
		if t.read(0, buf) < len(buf) ||
			!bytes.HasPrefix(buf, []byte("SEGADISCSYSTEM  ")) && !bytes.HasPrefix(buf, []byte("SEGA SEGASATURN ")) {
			return "", errNoHash
		}
		_, _ = h.Write(buf)
	case hashPSP:
		err = t.hashPSP(h)
	case hashNeoGeoCD:
		err = t.hashNeoGeoCD(h)
	default:
		return "", errNoHash
	}
	if err != nil {
		return "", err
	}
	return md5Hex(h), nil
}

// hashPlayStation hashes the boot executable SYSTEM.CNF names, its name
// first. The PlayStation falls back to PSX.EXE and reads the executable's
// size from its header.
func (t *track) hashPlayStation(h hash.Hash, psx bool) error {
	key, prefix := "BOOT2", "cdrom0:"
	if psx {
		key, prefix = "BOOT", "cdrom:"
	}
	var name string
	var lba, size uint32
	found := false
	if cnf, _, ok := t.find("SYSTEM.CNF"); ok {
		buf := make([]byte, sectorData-1)
		buf = buf[:t.read(cnf, buf)]
		if i := bytes.IndexByte(buf, 0); i >= 0 {
			buf = buf[:i]
		}
		if exe, ok := bootExe(buf, key, prefix); ok {
			name = exe
			lba, size, found = t.find(exe)
		}
	}
	if !found && psx {
		name = "PSX.EXE"
		lba, size, found = t.find(name)
	}
	if !found {
		return errNoHash
	}
	if psx {
		head := make([]byte, 32)
		if t.read(lba, head) < len(head) {
			return errors.New("short read on disc")
		}
		if bytes.HasPrefix(head, []byte("PS-X EX")) {
			size = binary.LittleEndian.Uint32(head[28:]) + sectorData
		}
	}
	_, _ = h.Write([]byte(name))
	return t.hashCDFile(h, lba, size)
}

// bootExe finds the executable a SYSTEM.CNF line "key = prefix\NAME;1"
// names. Only line starts are checked for the key.
func bootExe(b []byte, key, prefix string) (string, bool) {
	isSpace := func(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }
	for i := 0; i < len(b); i++ {
		if bytes.HasPrefix(b[i:], []byte(key)) {
			i += len(key)
			for i < len(b) && isSpace(b[i]) {
				i++
			}
			if i < len(b) && b[i] == '=' {
				i++
				for i < len(b) && isSpace(b[i]) {
					i++
				}
				if bytes.HasPrefix(b[i:], []byte(prefix)) {
					i += len(prefix)
				}
				for i < len(b) && b[i] == '\\' {
					i++
				}
				start := i
				for i < len(b) && !isSpace(b[i]) && b[i] != ';' {
					i++
				}
				exe := b[start:i]
				if len(exe) > 63 {
					exe = exe[:63]
				}
				return string(exe), len(exe) > 0
			}
		}
		for i < len(b) && b[i] != '\n' {
			i++
		}
	}
	return "", false
}

// hashPSP hashes a UMD image's PARAM.SFO and boot executable.
func (t *track) hashPSP(h hash.Hash) error {
	for _, name := range []string{`PSP_GAME\PARAM.SFO`, `PSP_GAME\SYSDIR\EBOOT.BIN`} {
		lba, size, ok := t.find(name)
		if !ok {
			return errNoHash
		}
		if err := t.hashCDFile(h, lba, size); err != nil {
			return err
		}
	}
	return nil
}

// hashNeoGeoCD hashes the program files IPL.TXT lists, in its order.
func (t *track) hashNeoGeoCD(h hash.Hash) error {
	lba, _, ok := t.find("IPL.TXT")
	if !ok {
		return errNoHash
	}
	buf := make([]byte, 1024)
	if t.read(lba, buf) == 0 {
		return errNoHash
	}
	buf[len(buf)-1] = 0
	at := func(i int) byte {
		if i < len(buf) {
			return buf[i]
		}
		return 0
	}
	i := 0
	for {
		start := i
		for at(i) != 0 && at(i) != '.' {
			i++
		}
		if i+4 <= len(buf) && strings.EqualFold(string(buf[i:i+4]), ".PRG") {
			name := string(buf[start : i+4])
			// rcheevos ends the name by overwriting the byte after it.
			i += 5
			flba, fsize, ok := t.find(name)
			if !ok {
				return errNoHash
			}
			if err := t.hashCDFile(h, flba, fsize); err != nil {
				return err
			}
		}
		for at(i) != 0 && at(i) != '\n' {
			i++
		}
		if at(i) != '\n' {
			return nil
		}
		i++
		if at(i) == 0 || at(i) == 0x1A {
			return nil
		}
	}
}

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
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/ZaparooProject/go-gameid/chd"
	"github.com/spf13/afero"
)

// The tracks a hash can ask for besides a numbered one, with rcheevos's
// values.
const (
	trackFirstData     = math.MaxUint32     // the first data track
	trackLast          = math.MaxUint32 - 1 // the last track
	trackLargest       = math.MaxUint32 - 2 // the largest data track
	trackSecondSession = math.MaxUint32 - 3 // the first track of the second session
)

const (
	sectorRaw = 2352
	// playlistMaxBytes is how much of an .m3u playlist rcheevos reads.
	playlistMaxBytes = 1023
	// chdTrackPad is the frame multiple chdman pads every track to.
	chdTrackPad = 4
	// chdTagCHT2 tags a CHD's CD track metadata.
	chdTagCHT2 = 0x43485432
	// chdMetaMaxEntries and chdMetaMaxBytes bound a CHD metadata walk.
	chdMetaMaxEntries = 512
	chdMetaMaxBytes   = 4096
)

// openCD opens one track of a disc image the way rcheevos's CD reader
// does: a track a cue sheet or GDI file lists, a CHD's track when the files
// are on the real file system, or, as track 1 only, a bare image.
func openCD(fs afero.Fs, p string, sel uint32) (*track, error) {
	switch strings.ToLower(path.Ext(p)) {
	case ".cue":
		return openCueTrack(fs, p, sel)
	case ".gdi":
		return openGDITrack(fs, p, sel)
	case ".chd":
		if _, ok := fs.(*afero.OsFs); !ok {
			return nil, errNoHash
		}
		return openCHDTrack(fs, p, sel)
	case ".iso", ".bin", ".img":
		return openBinTrack(fs, p, sel)
	default:
		return nil, errNoHash
	}
}

// openBinTrack opens a bare image, which has only track 1.
func openBinTrack(fs afero.Fs, p string, sel uint32) (*track, error) {
	if sel != 1 {
		return nil, errNoHash
	}
	f, err := fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	t := &track{r: f, closer: f}
	if t.probe() {
		return t, nil
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat: %w", err)
	}
	switch size := st.Size(); {
	case size%sectorRaw == 0:
		t.stride, t.header = sectorRaw, 24
	case size%sectorData == 0:
		t.stride, t.header = sectorData, 0
	case size%2336 == 0:
		t.stride, t.header = 2336, 8
	default:
		_ = f.Close()
		return nil, errNoHash
	}
	return t, nil
}

// readAt reads up to len(b) bytes at off and returns how many it got. A
// short read leaves the rest of b as it was, as rcheevos's reads do.
func readAt(r io.ReaderAt, b []byte, off int64) int {
	if off < 0 {
		return 0
	}
	n, _ := r.ReadAt(b, off)
	return n
}

// probe finds a track's sector layout from its sector 16 after the pregap,
// which holds an ISO 9660 descriptor, as rcheevos does: a raw 2352 or 2336
// byte sector with a sync pattern, whose address then numbers the track's
// sectors, or a 2048-byte one holding "CD001".
func (t *track) probe() bool {
	sync := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	t.stride, t.header, t.rawSize = 0, 0, sectorData
	toc := 16 + t.pregap
	var hdr [32]byte
	if readAt(t.r, hdr[:], toc*sectorRaw+t.start) < len(hdr) {
		return false
	}
	for _, stride := range []int64{sectorRaw, 2336} {
		if stride != sectorRaw {
			readAt(t.r, hdr[:], toc*stride+t.start)
		}
		if !bytes.HasPrefix(hdr[:], sync) {
			continue
		}
		t.stride, t.header = stride, 16
		if string(hdr[25:30]) == "CD001" {
			t.header = 24
		}
		t.first = msfSector(hdr[12:15]) - toc
		return true
	}
	readAt(t.r, hdr[:], toc*sectorData+t.start)
	if string(hdr[1:6]) == "CD001" {
		t.stride = sectorData
		return true
	}
	return false
}

// msfSector reads a raw sector's BCD minute, second and frame address as a
// sector number, where 00:02:00 is sector 0.
func msfSector(msf []byte) int64 {
	bcd := func(b byte) int64 { return int64(b>>4)*10 + int64(b&0x0F) }
	return (bcd(msf[0])*60+bcd(msf[1]))*75 + bcd(msf[2]) - 150
}

// layoutFromMode sets a track's layout from a cue sheet mode when probe
// could not find it.
func (t *track) layoutFromMode(mode string) bool {
	switch {
	case strings.HasPrefix(mode, "MODE2/2352"):
		t.stride, t.header = sectorRaw, 24
	case strings.HasPrefix(mode, "MODE1/2048"):
		t.stride, t.header = sectorData, 0
	case strings.HasPrefix(mode, "MODE2/2336"):
		t.stride, t.header = 2336, 8
	case strings.HasPrefix(mode, "MODE1/2352"):
		t.stride, t.header = sectorRaw, 16
	case strings.HasPrefix(mode, "AUDIO"):
		t.stride, t.header, t.rawSize = sectorRaw, 0, sectorRaw
	default:
		return false
	}
	return true
}

// readSmall reads at most limit bytes of a file.
func readSmall(fs afero.Fs, p string, limit int64) ([]byte, error) {
	f, err := fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return b, nil
}

// sheetLines splits a cue sheet or playlist into lines the way rcheevos
// walks it, where a NUL also ends a line.
func sheetLines(b []byte) []string {
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == 0 })
}

// cAtoi reads a leading decimal number as C's atoi does: white space, a
// sign and digits, 0 when there are none.
func cAtoi(s string) int64 {
	i := 0
	for i < len(s) && isCSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	var n int64
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		n = min(n*10+int64(s[i]-'0'), math.MaxInt32)
	}
	if neg {
		return -n
	}
	return n
}

func isCSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }

func isCSpaceRune(r rune) bool { return r == ' ' || r >= '\t' && r <= '\r' }

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// cueEntry is a cue sheet track as rcheevos's reader follows it. Sector
// counts and positions are in the track's own sectors.
type cueEntry struct {
	mode, file      string
	sectorSize      int64
	sectorCount     int64
	firstSector     int64
	pregap          int64
	fileTrackOffset int64
	fileFirstSector int64
	id              uint32
	isData          bool
}

// openCueTrack opens a track a cue sheet lists. Only files beside or below
// the sheet are read.
func openCueTrack(fs afero.Fs, p string, sel uint32) (*track, error) {
	text, err := readSmall(fs, p, cueMaxBytes)
	if err != nil {
		return nil, err
	}
	binSize := func(name string) int64 {
		bp, ok := besidePath(p, name)
		if !ok {
			return 0
		}
		st, serr := fs.Stat(bp)
		if serr != nil || st.IsDir() {
			return 0
		}
		return st.Size()
	}
	e, ok := selectCueTrack(text, sel, binSize)
	if !ok {
		return nil, errNoHash
	}
	dataPath, ok := besidePath(p, e.file)
	if !ok {
		return nil, errNoHash
	}
	f, err := fs.Open(dataPath)
	if err != nil {
		return nil, fmt.Errorf("open track: %w", err)
	}
	t := &track{
		r: f, closer: f, start: e.fileTrackOffset, pregap: e.pregap,
		first: e.fileFirstSector + e.firstSector,
	}
	if !t.probe() && !t.layoutFromMode(e.mode) {
		_ = f.Close()
		return nil, errNoHash
	}
	return t, nil
}

// selectCueTrack finds a track in a cue sheet the way rcheevos does,
// including how it sizes tracks from their files and counts sessions from
// "REM SESSION" lines. binSize is a named file's size, 0 when it is
// missing.
func selectCueTrack(text []byte, sel uint32, binSize func(string) int64) (cueEntry, bool) {
	var cur, prev, largest cueEntry
	session := int64(1)
	done := false
	for _, line := range sheetLines(text) {
		line = strings.TrimLeft(line, " ")
		switch {
		case hasPrefixFold(line, "INDEX "):
			rest := line[6:]
			index := cAtoi(rest)
			i := strings.IndexByte(rest, ' ')
			if i < 0 {
				i = len(rest)
			}
			at := strings.TrimLeft(rest[i:], " ")
			m, s, f := scanMSF(at)
			offset := (m*60+s)*75 + f
			if cur.firstSector == -1 {
				cur.firstSector = offset
				if cur.file == prev.file {
					prev.sectorCount = cur.firstSector - prev.firstSector
					cur.fileTrackOffset += prev.sectorCount * prev.sectorSize
				}
				if sel == trackLargest && prev.sectorCount > largest.sectorCount && prev.isData {
					largest = prev
				}
			}
			if index == 1 {
				cur.pregap = offset - cur.firstSector
				if end := strings.IndexFunc(cur.mode, isCSpaceRune); end >= 0 {
					cur.mode = cur.mode[:end]
				}
				switch {
				case cur.id == sel:
					done = true
				case sel == trackFirstData && cur.isData:
					sel, done = cur.id, true
				case sel == trackSecondSession && session == 2:
					sel, done = cur.id, true
				}
			}
		case hasPrefixFold(line, "TRACK "):
			if cur.sectorSize != 0 {
				prev = cur
			}
			rest := line[6:]
			cur.id = uint32(cAtoi(rest)) //nolint:gosec // rcheevos stores atoi's int as uint32
			cur.pregap, cur.firstSector = -1, -1
			i := strings.IndexByte(rest, ' ')
			if i < 0 {
				i = len(rest)
			}
			mode := strings.TrimLeft(rest[i:], " ")
			cur.isData = strings.HasPrefix(mode, "MODE")
			cur.sectorSize = sectorRaw
			if cur.isData {
				cur.sectorSize = 0
				if len(mode) > 6 {
					cur.sectorSize = cAtoi(mode[6:])
				}
			}
			cur.mode = mode[:min(len(mode), 16)]
		case hasPrefixFold(line, "FILE "):
			if cur.sectorSize != 0 {
				prev = cur
				if prev.sectorCount == 0 {
					prev.sectorCount = fileSectors(binSize(prev.file), prev.sectorSize) - prev.firstSector
				}
				if sel == trackLargest && prev.isData && prev.sectorCount > largest.sectorCount {
					largest = prev
				}
			}
			cur = cueEntry{fileFirstSector: prev.fileFirstSector + prev.firstSector + prev.sectorCount}
			cur.file = cueFileField(line[5:])
		case hasPrefixFold(line, "REM "):
			rest := strings.TrimLeft(line[4:], " ")
			if hasPrefixFold(rest, "SESSION ") {
				session = cAtoi(strings.TrimLeft(rest[8:], " "))
			}
		}
		if done {
			break
		}
	}
	switch {
	case sel == trackLargest:
		if cur.sectorSize != 0 && cur.isData {
			cur.sectorCount = fileSectors(binSize(cur.file), cur.sectorSize) - cur.firstSector
			if largest.sectorCount > cur.sectorCount {
				cur = largest
			}
		} else {
			cur = largest
		}
		sel = cur.id
	case sel == trackLast && !done:
		sel = cur.id
	}
	return cur, cur.id == sel
}

// fileSectors is how many whole sectors of sectorSize bytes a file of size
// bytes holds, in rcheevos's 32-bit unsigned arithmetic.
func fileSectors(size, sectorSize int64) int64 {
	//nolint:gosec // rcheevos divides the file size as uint32
	div := uint32(sectorSize)
	if div == 0 {
		return 0
	}
	return int64(uint32(size) / div) //nolint:gosec // as above
}

// scanMSF reads an "m:s:f" position as sscanf("%d:%d:%d") does, leaving 0
// for the parts it cannot read.
func scanMSF(s string) (m, sec, f int64) {
	vals := [3]int64{}
	for i := range vals {
		if i > 0 {
			if s == "" || s[0] != ':' {
				break
			}
			s = s[1:]
		}
		j := 0
		for j < len(s) && isCSpace(s[j]) {
			j++
		}
		k := j
		if k < len(s) && (s[k] == '-' || s[k] == '+') {
			k++
		}
		if k >= len(s) || s[k] < '0' || s[k] > '9' {
			break
		}
		for k < len(s) && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		vals[i] = cAtoi(s[j:k])
		s = s[k:]
	}
	return vals[0], vals[1], vals[2]
}

// cueFileField reads the name a FILE line gives: quoted, or up to the next
// space.
func cueFileField(rest string) string {
	var name string
	if strings.HasPrefix(rest, `"`) {
		name = rest[1:]
		if end := strings.IndexByte(name, '"'); end >= 0 {
			name = name[:end]
		}
	} else if rest != "" {
		end := strings.IndexByte(rest[1:], ' ')
		if end < 0 {
			name = rest
		} else {
			name = rest[:end+1]
		}
	}
	if len(name) >= 256 {
		return ""
	}
	return name
}

// gdiLine is one track line of a GDI file.
type gdiLine struct {
	sectorSize string
	file       string
	lba        int64
	kind       int64
	num        uint32
}

// parseGDILine reads a GDI track line, "number lba type sectorsize file
// offset", the way rcheevos does. ok is false for a quoted name with no
// closing quote or a name too long to keep.
func parseGDILine(s string) (gdiLine, bool) {
	var l gdiLine
	i := 0
	skipSpace := func() {
		for i < len(s) && isCSpace(s[i]) {
			i++
		}
	}
	skipNumber := func() {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		i = min(i+1, len(s))
	}
	skipSpace()
	l.num = uint32(cAtoi(s[i:])) //nolint:gosec // rcheevos stores atoi's int as uint32
	skipNumber()
	skipSpace()
	l.lba = cAtoi(s[i:])
	skipNumber()
	skipSpace()
	l.kind = cAtoi(s[i:])
	skipNumber()
	skipSpace()
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	l.sectorSize = s[start:i]
	i = min(i+1, len(s))
	skipSpace()
	if i < len(s) && s[i] == '"' {
		end := strings.IndexByte(s[i+1:], '"')
		if end < 0 {
			return l, false
		}
		l.file = s[i+1 : i+1+end]
	} else {
		end := strings.IndexAny(s[i:], " \r")
		if end < 0 {
			end = len(s) - i
		}
		l.file = s[i : i+end]
	}
	return l, len(l.file) < 256
}

// selectGDITrack finds a track in a GDI file the way rcheevos does. Its
// first line is the track count, which is also the last track's number.
// rcheevos never matches the largest track or a session in a GDI file.
func selectGDITrack(text []byte, sel uint32) (gdiLine, bool) {
	lines := strings.Split(string(text), "\n")
	if sel == trackLast {
		sel = uint32(cAtoi(lines[0])) //nolint:gosec // rcheevos stores atoi's int as uint32
	}
	for _, line := range lines[1:] {
		if strings.TrimLeftFunc(line, isCSpaceRune) == "" {
			continue
		}
		num := uint32(cAtoi(line)) //nolint:gosec // rcheevos stores atoi's int as uint32
		if num != sel && sel != trackFirstData {
			continue
		}
		l, ok := parseGDILine(line)
		if !ok {
			return l, false
		}
		if num == sel || sel == trackFirstData && l.kind == 4 {
			return l, true
		}
	}
	return gdiLine{}, false
}

// openGDITrack opens a track a GDI file lists, numbered from the sector
// the file gives it.
func openGDITrack(fs afero.Fs, p string, sel uint32) (*track, error) {
	text, err := readSmall(fs, p, cueMaxBytes)
	if err != nil {
		return nil, err
	}
	l, ok := selectGDITrack(text, sel)
	if !ok {
		return nil, errNoHash
	}
	dataPath, ok := besidePath(p, l.file)
	if !ok {
		return nil, errNoHash
	}
	f, err := fs.Open(dataPath)
	if err != nil {
		return nil, fmt.Errorf("open track: %w", err)
	}
	t := &track{r: f, closer: f}
	if !t.probe() && !t.layoutFromMode("MODE1/"+l.sectorSize) {
		_ = f.Close()
		return nil, errNoHash
	}
	t.first, t.pregap = l.lba, 0
	return t, nil
}

// chdTrack is a CD track a CHD's metadata describes. A stored pregap's
// frames come before the track's data and count in frames.
type chdTrack struct {
	kind                    string
	num                     int
	frames, pregap, postgap int64
	pregapStored            bool
}

// openCHDTrack opens a CHD's track. Selecting by number, the last track, or
// the largest data track for both the first data and the largest track
// follows RetroArch, whose CD reader is the one RetroAchievements emulators
// use for CHDs. A CHD has no sessions. One with no CD track metadata, a
// DVD, has only track 1; a GD-ROM's track metadata is not read.
func openCHDTrack(fs afero.Fs, p string, sel uint32) (*track, error) {
	c, err := chd.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open chd: %w", err)
	}
	metas := c.Tracks()
	if len(metas) == 0 {
		if sel != 1 {
			_ = c.Close()
			return nil, errNoHash
		}
		return &track{r: c.DataTrackSectorReader(), closer: c, stride: sectorData}, nil
	}
	stored := chdStoredPregaps(fs, p, c.Header().MetaOffset)
	tracks := make([]chdTrack, len(metas))
	for i, m := range metas {
		tracks[i] = chdTrack{
			kind: m.Type, num: m.Number, frames: int64(m.Frames), pregap: int64(m.Pregap),
			postgap: int64(m.Postgap), pregapStored: stored[m.Number] && m.Pregap > 0,
		}
	}
	i := pickCHDTrack(tracks, sel)
	if i < 0 {
		_ = c.Close()
		return nil, errNoHash
	}
	t, ok := chdTrackLayout(tracks, i)
	if !ok {
		_ = c.Close()
		return nil, errNoHash
	}
	t.r, t.closer = c.RawSectorReader(), c
	if t.rawSize == sectorRaw {
		t.r = swabReader{r: t.r}
	}
	if t.header != 0 {
		t.probeRaw()
	}
	return t, nil
}

// probeRaw checks a raw track's sector 16 after the pregap for a sync
// pattern, which gives the user data's offset and numbers the sectors.
func (t *track) probeRaw() {
	sync := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	var hdr [32]byte
	if readAt(t.r, hdr[:], (16+t.pregap)*sectorRaw+t.start) < len(hdr) || !bytes.HasPrefix(hdr[:], sync) {
		return
	}
	t.header = 16
	if string(hdr[25:30]) == "CD001" {
		t.header = 24
	}
	t.first = msfSector(hdr[12:15]) - 16 - t.pregap
}

// pickCHDTrack returns the index of the track sel names, or -1.
func pickCHDTrack(tracks []chdTrack, sel uint32) int {
	switch sel {
	case trackSecondSession:
		return -1
	case trackLast:
		return len(tracks) - 1
	case trackFirstData, trackLargest:
		best, frames := -1, int64(0)
		for i, tr := range tracks {
			if !strings.EqualFold(tr.kind, "AUDIO") && tr.frames > frames {
				best, frames = i, tr.frames
			}
		}
		return best
	default:
		for i, tr := range tracks {
			if tr.num == int(sel) {
				return i
			}
		}
		return -1
	}
}

// chdTrackLayout places track i of a CHD the way MAME's CD reader does:
// each track's frames start where the previous track's, padded to a
// multiple of four, end, and its sectors are numbered on from the previous
// track's, counting a pregap or postgap that is not stored.
func chdTrackLayout(tracks []chdTrack, i int) (*track, bool) {
	var frame, lba int64
	for _, tr := range tracks[:i] {
		if !tr.pregapStored {
			lba += tr.pregap
		}
		lba += tr.postgap + tr.frames
		frame += tr.frames + (chdTrackPad-tr.frames%chdTrackPad)%chdTrackPad
	}
	tr := tracks[i]
	t := &track{start: frame * sectorRaw, stride: sectorRaw, sectors: tr.frames, first: lba + tr.pregap}
	if tr.pregapStored {
		t.first, t.pregap = lba, tr.pregap
	}
	switch strings.ToUpper(tr.kind) {
	case "MODE1_RAW":
		t.header = 16
	case "MODE2_RAW":
		t.header = 24
	case "MODE1", "MODE2_FORM1":
	case "AUDIO":
		t.rawSize = sectorRaw
	default:
		return nil, false
	}
	return t, true
}

// chdStoredPregaps reports which tracks of a CHD keep their pregap's
// frames, which MAME marks with a PGTYPE starting with V in the track's
// metadata.
func chdStoredPregaps(fs afero.Fs, p string, metaOffset uint64) map[int]bool {
	out := make(map[int]bool)
	f, err := fs.Open(p)
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()
	seen := make(map[uint64]bool)
	for off := metaOffset; off != 0 && off <= math.MaxInt64-16 && len(seen) < chdMetaMaxEntries; {
		if seen[off] {
			break
		}
		seen[off] = true
		var hdr [16]byte
		if readFull(f, hdr[:], int64(off)) != nil {
			break
		}
		size := uint32(hdr[5])<<16 | uint32(hdr[6])<<8 | uint32(hdr[7])
		if binary.BigEndian.Uint32(hdr[:4]) == chdTagCHT2 && size <= chdMetaMaxBytes {
			data := make([]byte, size)
			if readFull(f, data, int64(off)+16) == nil {
				num, v := parseCHT2Pregap(data)
				out[num] = v
			}
		}
		off = binary.BigEndian.Uint64(hdr[8:])
	}
	return out
}

// parseCHT2Pregap reads a CD track metadata entry's track number and
// whether its PGTYPE marks a stored pregap.
func parseCHT2Pregap(data []byte) (num int, stored bool) {
	for _, field := range strings.Fields(string(bytes.TrimRight(data, "\x00"))) {
		key, val, ok := strings.Cut(field, ":")
		if !ok {
			continue
		}
		switch key {
		case "TRACK":
			num = int(cAtoi(val))
		case "PGTYPE":
			stored = strings.HasPrefix(val, "V")
		}
	}
	return num, stored
}

// swabReader swaps each pair of bytes, as a CHD keeps audio samples in the
// other byte order from a cue sheet's tracks.
type swabReader struct {
	r io.ReaderAt
}

func (s swabReader) ReadAt(b []byte, off int64) (int, error) {
	lead := off & 1
	buf := make([]byte, int64(len(b))+lead+1)
	n, err := s.r.ReadAt(buf, off-lead)
	swapPairs(buf[:n&^1])
	got := max(min(int64(n)-lead, int64(len(b))), 0)
	if int64(n)-lead > int64(len(b)) {
		err = nil
	}
	copy(b, buf[lead:lead+got])
	if err != nil {
		return int(got), fmt.Errorf("read: %w", err)
	}
	return int(got), nil
}

// playlistDisc is the disc an .m3u playlist names first, read as rcheevos
// reads it: the first line that is not empty or a comment, without its
// trailing white space. Only a file beside or below the playlist is used.
func playlistDisc(fs afero.Fs, p string) (string, error) {
	b, err := readSmall(fs, p, playlistMaxBytes)
	if err != nil {
		return "", err
	}
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	at := func(i int) byte {
		if i < len(b) {
			return b[i]
		}
		return 0
	}
	i := 0
	for {
		for at(i) == '#' || at(i) == '\r' || at(i) == '\n' {
			for at(i) != 0 && at(i) != '\n' {
				i++
			}
			if at(i) != 0 {
				i++
			}
		}
		start := i
		for at(i) != 0 && at(i) != '\n' {
			i++
		}
		next := i
		for i > start && isCSpace(b[i-1]) {
			i--
		}
		if i > start {
			disc, ok := besidePath(p, string(b[start:i]))
			if !ok {
				return "", errNoHash
			}
			return disc, nil
		}
		if at(next) == 0 {
			return "", errNoHash
		}
		i = next + 1
	}
}

// followsPlaylist reports whether rcheevos hashes an .m3u playlist by its
// first disc for a console.
func followsPlaylist(method hashMethod) bool {
	switch method {
	case hashPCECD, hashPCFX, hash3DO, hashDreamcast, hashFMTowns, hashPS3:
		return true
	default:
		return false
	}
}

// readsBeside reports whether a console's hash can read files beside the
// one a row names, which discFiles lists.
func readsBeside(method hashMethod) bool {
	return followsPlaylist(method) || method == hashJaguarCD
}

// discFiles lists the files besides p that its hash can read: a
// playlist's disc, the files a cue sheet or GDI file names, and a PS3
// executable's PARAM.SFO. An error means a playlist, cue sheet or GDI file
// could not be read, so the list is unknown.
func discFiles(fs afero.Fs, p string, method hashMethod) ([]string, error) {
	var names []string
	switch strings.ToLower(path.Ext(p)) {
	case ".m3u":
		if !followsPlaylist(method) {
			return nil, nil
		}
		disc, err := playlistDisc(fs, p)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(path.Ext(disc), ".m3u") {
			return nil, nil
		}
		deps, err := discFiles(fs, disc, method)
		if err != nil {
			return nil, err
		}
		return append([]string{disc}, deps...), nil
	case ".cue":
		text, err := readSmall(fs, p, cueMaxBytes)
		if err != nil {
			return nil, err
		}
		for _, line := range sheetLines(text) {
			if line = strings.TrimLeft(line, " "); hasPrefixFold(line, "FILE ") {
				names = append(names, cueFileField(line[5:]))
			}
		}
	case ".gdi":
		text, err := readSmall(fs, p, cueMaxBytes)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(text), "\n")[1:] {
			if l, ok := parseGDILine(line); ok && l.file != "" {
				names = append(names, l.file)
			}
		}
	case ".iso", ".chd":
	default:
		if method == hashPS3 {
			return []string{ps3ParamPath(p)}, nil
		}
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if bp, ok := besidePath(p, name); ok && !slices.Contains(out, bp) {
			out = append(out, bp)
		}
	}
	return out, nil
}

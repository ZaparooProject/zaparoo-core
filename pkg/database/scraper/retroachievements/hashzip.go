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
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	iofs "io/fs"
	"path"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/spf13/afero"
)

// MS-DOS and Zeebo games are identified by the directory of a zip: each
// file's name, CRC-32 and size, not its contents.

const (
	// zipEOCDSize is the size of a zip's end of central directory record.
	zipEOCDSize = 22
	// zipEntrySize is the fixed size of a central directory entry.
	zipEntrySize = 46
	// zipEOCDScan is how far from a zip's end rcheevos looks for the end of
	// central directory record: 2048-byte reads overlapping by 3 bytes, until
	// one starts 0xFFFF+22 bytes or more from the end.
	zipEOCDScan = 2048 + 32*(2048-3)
	// zipDirMaxBytes is the largest central directory read. rcheevos allows
	// 256 MiB; no game's comes near this.
	zipDirMaxBytes = 16 << 20
	// zeeboPathMax is the longest mod/<id>/<name>.mod or mif/<id>.mif path,
	// as rcheevos keeps it, including its terminator.
	zeeboPathMax = 64
)

// zipEntry is one file a zip's central directory lists.
type zipEntry struct {
	name []byte
	crc  uint32
	size uint64
}

// zipRecord is the text a file adds to a directory hash: its name in lower
// case with forward slashes and a terminating zero, then its CRC-32 and
// size, little-endian.
func zipRecord(name []byte, crc uint32, size uint64) []byte {
	rec := make([]byte, 0, len(name)+1+4+8)
	for _, c := range name {
		switch {
		case c == '\\':
			c = '/'
		case c >= 'A' && c <= 'Z':
			c |= 0x20
		}
		rec = append(rec, c)
	}
	rec = append(rec, 0)
	rec = binary.LittleEndian.AppendUint32(rec, crc)
	return binary.LittleEndian.AppendUint64(rec, size)
}

// zipFiles reads the files a zip's central directory lists, without its
// folders, in the directory's order.
func zipFiles(r io.ReaderAt, size int64) ([]zipEntry, error) {
	if size < zipEOCDSize {
		return nil, errNoHash
	}
	le := binary.LittleEndian
	// The tail is read once, as a compressed member read again from its
	// start costs as much as all of it.
	tailAt := size - min(size, zipEOCDScan)
	tail := make([]byte, size-tailAt)
	if err := readFull(r, tail, tailAt); err != nil {
		return nil, err
	}
	readAt := func(b []byte, off int64) error {
		if off >= tailAt && off <= size-int64(len(b)) {
			copy(b, tail[off-tailAt:])
			return nil
		}
		return readFull(r, b, off)
	}
	i := len(tail) - 4
	for ; i >= 0; i-- {
		if tail[i] == 'P' && le.Uint32(tail[i:]) == 0x06054b50 {
			break
		}
	}
	if i < 0 {
		return nil, errNoHash
	}
	eocd := tailAt + int64(i)
	usize := uint64(size) //nolint:gosec // checked positive above
	rec := make([]byte, 56)
	if err := readAt(rec[:zipEOCDSize], eocd); err != nil {
		return nil, errNoHash
	}
	total := uint64(le.Uint16(rec[0x0A:]))
	dirSize := uint64(le.Uint32(rec[0x0C:]))
	dirOff := uint64(le.Uint32(rec[0x10:]))
	if (dirOff == 0xFFFFFFFF || dirSize == 0xFFFFFFFF || total == 0xFFFF) && eocd >= 20+56 {
		if readAt(rec[:20], eocd-20) == nil && le.Uint32(rec) == 0x07064b50 {
			off := le.Uint64(rec[0x08:])
			ok := off <= usize-56 && readAt(rec, int64(off)) == nil //nolint:gosec // bounded by size
			if ok && le.Uint32(rec) == 0x06064b50 {
				total, dirSize, dirOff = le.Uint64(rec[0x20:]), le.Uint64(rec[0x28:]), le.Uint64(rec[0x30:])
			}
		}
	}
	if dirSize >= 0x10000000 || total > dirSize/zipEntrySize || dirOff > usize || dirSize > usize-dirOff {
		return nil, errNoHash
	}
	if dirSize > zipDirMaxBytes {
		return nil, errNoHash
	}
	dir := make([]byte, dirSize)
	if err := readAt(dir, int64(dirOff)); err != nil { //nolint:gosec // bounded above
		return nil, err
	}
	var files []zipEntry
	for i, pos := uint64(0), 0; i < total && pos+zipEntrySize <= len(dir); i++ {
		e := dir[pos:]
		if le.Uint32(e) != 0x02014b50 {
			break
		}
		method := le.Uint16(e[0x0A:])
		crc := le.Uint32(e[0x10:])
		sz := zipSizes{comp: uint64(le.Uint32(e[0x14:])), file: uint64(le.Uint32(e[0x18:]))}
		nameLen := int(le.Uint16(e[0x1C:]))
		extraLen := int(le.Uint16(e[0x1E:]))
		commentLen := int(le.Uint16(e[0x20:]))
		attr := le.Uint16(e[0x26:])
		sz.local = uint64(le.Uint32(e[0x2A:]))
		entryLen := zipEntrySize + nameLen + extraLen + commentLen
		if pos+zipEntrySize+nameLen+extraLen > len(dir) {
			return nil, errNoHash
		}
		pos += entryLen
		name := e[zipEntrySize : zipEntrySize+nameLen]
		if nameLen == 0 || name[nameLen-1] == '/' || name[nameLen-1] == '\\' || attr&0x10 != 0 {
			continue
		}
		if sz.file == 0xFFFFFFFF || sz.comp == 0xFFFFFFFF || sz.local == 0xFFFFFFFF {
			if !sz.readZip64(e[zipEntrySize+nameLen : zipEntrySize+nameLen+extraLen]) {
				return nil, errNoHash
			}
		}
		// The 30 bytes are the local header before the file's data.
		if (method == 0 && sz.file != sz.comp) || (sz.file != 0 && sz.comp == 0) ||
			sz.local > usize || sz.comp > usize-sz.local || usize-sz.local-sz.comp < 30 {
			return nil, errNoHash
		}
		files = append(files, zipEntry{name: name, crc: crc, size: sz.file})
	}
	return files, nil
}

// zipSizes are a directory entry's sizes and the offset of its local
// header.
type zipSizes struct {
	file, comp, local uint64
}

// readZip64 reads the values a directory entry stores in its Zip64 extra
// field, for those its fixed fields mark as stored there.
func (z *zipSizes) readZip64(extra []byte) bool {
	le := binary.LittleEndian
	for x := 0; x+4 < len(extra); {
		fieldEnd := x + 4 + int(le.Uint16(extra[x+2:]))
		if le.Uint16(extra[x:]) != 0x0001 || fieldEnd > len(extra) {
			x = fieldEnd
			continue
		}
		field := extra[x+4 : fieldEnd]
		for _, v := range []*uint64{&z.file, &z.comp, &z.local} {
			if *v != 0xFFFFFFFF {
				continue
			}
			if len(field) < 8 {
				return false
			}
			*v = le.Uint64(field)
			field = field[8:]
		}
		break
	}
	return true
}

// hashZipRecords adds the records of a zip's files to h, sorted.
func hashZipRecords(h hash.Hash, recs [][]byte) {
	slices.SortStableFunc(recs, func(a, b []byte) int {
		n := min(len(a), len(b))
		return bytes.Compare(a[:n], b[:n])
	})
	for _, rec := range recs {
		_, _ = h.Write(rec)
	}
}

// openZipFiles reads the directory of the zip at p.
func openZipFiles(fs afero.Fs, p string) ([]zipEntry, error) {
	f, err := fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}
	if st.IsDir() {
		return nil, errNoHash
	}
	return zipFiles(f, st.Size())
}

// msDOSGame is one zip of an MS-DOS game while its hash is built. A game
// can name a parent zip, such as a shared install, that it is layered on.
type msDOSGame struct {
	child    *msDOSGame
	path     string
	nparents int
}

// hashMSDOSFile hashes an MS-DOS game: the directory of its zip, after its
// parent's when it names one, and then of the .dosc overlay beside a .dosz.
func hashMSDOSFile(fs afero.Fs, p string) (string, error) {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	if err := hashDOSZ(fs, h, &msDOSGame{path: p}); err != nil {
		return "", err
	}
	return md5Hex(h), nil
}

func hashDOSZ(fs afero.Fs, h hash.Hash, g *msDOSGame) error {
	files, err := openZipFiles(fs, g.path)
	if err != nil {
		return err
	}
	recs := make([][]byte, 0, len(files))
	for _, f := range files {
		// An empty <parent>.parent file in the root names the parent, which
		// is hashed first. It is not hashed itself, so it and the parent can
		// be renamed.
		if isDOSParentLink(f) {
			n := len(f.name)
			g.nparents++
			if g.nparents > 1 || !msDOSNamesParent(g.path) {
				return errNoHash
			}
			if perr := hashDOSParent(fs, h, g, string(f.name[:n-7])); perr != nil {
				return perr
			}
			continue
		}
		recs = append(recs, zipRecord(f.name, f.crc, f.size))
	}
	hashZipRecords(h, recs)
	dosc := doscPath(g.path)
	if dosc == "" {
		return nil
	}
	st, err := fs.Stat(dosc)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat overlay: %w", err)
	}
	if st.IsDir() {
		return nil
	}
	files, err = openZipFiles(fs, dosc)
	if err != nil {
		return err
	}
	recs = recs[:0]
	for _, f := range files {
		recs = append(recs, zipRecord(f.name, f.crc, f.size))
	}
	hashZipRecords(h, recs)
	return nil
}

// isDOSParentLink reports whether a file is an empty <parent>.parent in a
// zip's root, which names the zip's parent.
func isDOSParentLink(f zipEntry) bool {
	n := len(f.name)
	return f.size == 0 && n > 7 && strings.EqualFold(string(f.name[n-7:]), ".parent") &&
		!bytes.ContainsAny(f.name, `/\`)
}

// hashDOSParent hashes the parent a game's zip names, from the zip's
// folder. A parent that names a parent of its own is not hashed.
func hashDOSParent(fs afero.Fs, h hash.Hash, child *msDOSGame, name string) error {
	parentPath := child.path[:strings.LastIndexAny(child.path, `/\`)+1] + name
	for c := child.child; c != nil; c = c.child {
		if c.path == parentPath {
			return errNoHash
		}
	}
	if !isFile(fs, parentPath) {
		return errNoHash
	}
	return hashDOSZ(fs, h, &msDOSGame{path: parentPath, child: child, nparents: child.nparents})
}

// doscPath is the overlay beside a .dosz, the same name ending in c for z,
// or "" for a file whose name does not end in z.
func doscPath(p string) string {
	switch {
	case strings.HasSuffix(p, "z"):
		return p[:len(p)-1] + "c"
	case strings.HasSuffix(p, "Z"):
		return p[:len(p)-1] + "C"
	default:
		return ""
	}
}

func isFile(fs afero.Fs, p string) bool {
	st, err := fs.Stat(p)
	return err == nil && !st.IsDir()
}

// msDOSNamesParent reports whether a game's zip at p is read for the parent
// it names. Only a .dosz or .zip is, so disk images are not read on every
// run; a zip of another name that names a parent is not hashed.
func msDOSNamesParent(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return ext == ".dosz" || ext == ".zip"
}

// msDOSCompanions are the files besides p that an MS-DOS game's hash reads:
// the .dosc overlay, and the parent named inside the zip with its overlay.
func msDOSCompanions(fs afero.Fs, p string) []string {
	var out []string
	if dosc := doscPath(p); dosc != "" {
		out = append(out, dosc)
	}
	if !msDOSNamesParent(p) {
		return out
	}
	files, err := openZipFiles(fs, p)
	if err != nil {
		return out
	}
	for _, f := range files {
		if !isDOSParentLink(f) {
			continue
		}
		parent := p[:strings.LastIndexAny(p, `/\`)+1] + string(f.name[:len(f.name)-7])
		out = append(out, parent)
		if dosc := doscPath(parent); dosc != "" {
			out = append(out, dosc)
		}
		break
	}
	return out
}

// companionStat is the stat of files a hash reads besides the row's own,
// with "-" for one that is missing.
func companionStat(fs afero.Fs, paths []string) string {
	var sb strings.Builder
	for _, p := range paths {
		sb.WriteByte('|')
		st, err := fs.Stat(p)
		if err != nil || st.IsDir() {
			sb.WriteByte('-')
			continue
		}
		sb.WriteString(filehash.StatText(st))
	}
	return sb.String()
}

// zeeboFile is a Zeebo module (mod/<id>/<name>.mod) or manifest
// (mif/<id>.mif): its path from the folder on, as a zip record holds it.
type zeeboFile struct {
	path   []byte
	size   uint64
	crc    uint32
	module bool
}

// parseZeeboPath finds a module's or manifest's layout at the end of p. It
// returns the offset of the mod or mif folder in p, or -1 when p does not
// follow the layout.
func parseZeeboPath(p []byte, module bool) (zf zeeboFile, folderAt int) {
	folder, ext, seps := "mif", ".mif", 1
	if module {
		folder, ext, seps = "mod", ".mod", 2
	}
	n := len(p)
	if n < 4 || !strings.EqualFold(string(p[n-4:]), ext) {
		return zeeboFile{}, -1
	}
	start := n
	for seps > 0 {
		if start == 0 {
			return zeeboFile{}, -1
		}
		start--
		if p[start] == '/' || p[start] == '\\' {
			seps--
		}
	}
	if start < 3 || !strings.EqualFold(string(p[start-3:start]), folder) {
		return zeeboFile{}, -1
	}
	if start > 3 && p[start-4] != '/' && p[start-4] != '\\' {
		return zeeboFile{}, -1
	}
	if p[start+1] == '/' || p[start+1] == '\\' || start+1 == n-4 {
		return zeeboFile{}, -1
	}
	start -= 3
	if n-start >= zeeboPathMax {
		return zeeboFile{}, -1
	}
	rec := zipRecord(p[start:], 0, 0)
	return zeeboFile{path: rec[:n-start], module: module}, start
}

// id is the id after the folder: mod/<id>/<name>.mod or mif/<id>.mif.
func (f *zeeboFile) id() []byte {
	rest := f.path[4:]
	if f.module {
		return rest[:bytes.IndexByte(rest, '/')]
	}
	return rest[:len(rest)-4]
}

// zeeboHash hashes a game's main module and its manifest as the records of
// a zip holding only those two files; mif/ sorts before mod/.
func zeeboHash(module, manifest *zeeboFile) string {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(zipRecord(manifest.path, manifest.crc, manifest.size))
	_, _ = h.Write(zipRecord(module.path, module.crc, module.size))
	return md5Hex(h)
}

// hashZeeboFile hashes a Zeebo game from a zip of it, or from its main
// module with the manifest in the mif folder beside the mod folder.
func hashZeeboFile(fs afero.Fs, p string) (string, error) {
	if strings.EqualFold(path.Ext(p), ".zip") {
		return hashZeeboZip(fs, p)
	}
	module, manifestPath := zeeboManifest(p)
	if manifestPath == "" {
		return "", errNoHash
	}
	manifest, _ := parseZeeboPath([]byte(manifestPath), false)
	if err := crcFile(fs, p, &module); err != nil {
		return "", err
	}
	if err := crcFile(fs, manifestPath, &manifest); err != nil {
		return "", err
	}
	return zeeboHash(&module, &manifest), nil
}

// zeeboManifest parses the module at p and finds its manifest, in the mif
// folder beside the mod folder: <root>/mif/<id>.mif. The path is "" when p
// does not follow the layout.
func zeeboManifest(p string) (module zeeboFile, manifestPath string) {
	module, folder := parseZeeboPath([]byte(p), true)
	if folder < 0 {
		return zeeboFile{}, ""
	}
	id := module.id()
	return module, p[:folder] + "mif" + p[folder+3:folder+4] + p[folder+4:folder+4+len(id)] + ".mif"
}

// crcFile reads a whole file for its CRC-32 and size. A file larger than
// hashMaxBytes is not read.
func crcFile(fs afero.Fs, p string, zf *zeeboFile) error {
	f, err := fs.Open(p)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}
	if st.IsDir() || st.Size() > hashMaxBytes {
		return errNoHash
	}
	c := crc32.NewIEEE()
	n, err := io.Copy(c, io.LimitReader(f, hashMaxBytes+1))
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if n > hashMaxBytes {
		return errNoHash
	}
	zf.crc, zf.size = c.Sum32(), uint64(n) //nolint:gosec // a byte count
	return nil
}

// hashZeeboZip hashes a zipped Zeebo game. A game can carry extension
// modules, such as a shared engine, whose manifests declare no applet; the
// main module is the one with the largest manifest.
func hashZeeboZip(fs afero.Fs, p string) (string, error) {
	entries, err := openZipFiles(fs, p)
	if err != nil {
		return "", err
	}
	files := make([]zeeboFile, 0, len(entries))
	for _, e := range entries {
		zf, at := parseZeeboPath(e.name, true)
		if at < 0 {
			zf, at = parseZeeboPath(e.name, false)
		}
		if at < 0 {
			continue
		}
		zf.crc, zf.size = e.crc, e.size
		files = append(files, zf)
	}
	manifests := make(map[string]*zeeboFile)
	for i := range files {
		if id := string(files[i].id()); !files[i].module && manifests[id] == nil {
			manifests[id] = &files[i]
		}
	}
	var module, manifest *zeeboFile
	for i := range files {
		if !files[i].module {
			continue
		}
		m := manifests[string(files[i].id())]
		if m == nil {
			continue
		}
		if module == nil || m.size > manifest.size ||
			(m.size == manifest.size && bytes.Compare(files[i].path, module.path) < 0) {
			module, manifest = &files[i], m
		}
	}
	if module == nil {
		return "", errNoHash
	}
	return zeeboHash(module, manifest), nil
}

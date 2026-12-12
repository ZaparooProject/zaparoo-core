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
	"crypto/md5" //nolint:gosec // RetroAchievements identifies files by MD5
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mra"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// The rules here follow rcheevos, the library RetroAchievements emulators
// use to identify the content they load, so a hash computed here is the one
// the server lists.

const (
	// hashMaxBytes is how much of a file, or of a file on a disc, is hashed.
	hashMaxBytes = 64 << 20
	// hashChunk is how much is read at a time while streaming.
	hashChunk = 64 << 10
)

// errNoHash means the file has no hash this package can compute.
var errNoHash = errors.New("retroachievements: no hash for this file")

// rowHash is a row's RetroAchievements hash.
type rowHash struct {
	md5  string
	stat string
	// fresh is set when the hash differs from the stored one, so it is
	// written.
	fresh bool
}

// props are the properties that record a freshly computed hash.
func (h *rowHash) props() []database.MediaProperty {
	if !h.fresh || h.md5 == "" {
		return nil
	}
	out := []database.MediaProperty{prop(tags.TagPropertyHashRetroAchievements, h.md5)}
	if h.stat != "" {
		out = append(out, prop(tags.TagPropertyHashRetroAchievementsStat, h.stat))
	}
	return out
}

// addTo records a freshly computed hash on a write. A hash with no stat
// withdraws the stored one, which belonged to the hash it replaces.
func (h *rowHash) addTo(w *database.ScrapeWrite) {
	hp := h.props()
	if len(hp) == 0 {
		return
	}
	w.MediaProps = append(w.MediaProps, hp...)
	if h.stat == "" {
		w.DropMediaProps = append(slices.Clip(w.DropMediaProps),
			tags.PropertyTypeTag(tags.TagPropertyHashRetroAchievementsStat))
	}
}

func md5Hex(h hash.Hash) string {
	return hex.EncodeToString(h.Sum(nil))
}

// hashRow returns a row's hash. Arcade sets are named, not read, so their
// hash is always computed. Other files, including a member of a zip the
// index lists as a folder and a file a platform serves by source path, are
// read only when hashing is on, and a stored hash is reused while the
// file's size and modification time are unchanged. No hash is an empty md5.
func (r *run) hashRow(ctx context.Context, p string, props []database.MediaProperty, con console) rowHash {
	stored := filehash.PropText(props, tags.TagPropertyHashRetroAchievements)
	switch {
	case con.hash == hashNone:
		return rowHash{}
	case con.hash == hashArcade && !strings.EqualFold(path.Ext(p), ".neo"):
		name := arcadeName(p)
		if strings.EqualFold(path.Ext(p), mra.Ext) {
			// A MiSTer descriptor is named for people; the set it loads is
			// named inside it.
			name = r.mraSetName(p)
			if name == "" {
				return rowHash{}
			}
		}
		h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
		_, _ = h.Write([]byte(name))
		sum := md5Hex(h)
		return rowHash{md5: sum, fresh: sum != stored}
	}
	if !r.hashing && !validMD5(stored) {
		// Locating a file can read beside it (a cue sheet, a zip's
		// directory), which a platform that does not hash should not pay for.
		return rowHash{}
	}
	tgt, stat, ok := r.locate(ctx, p, con.hash)
	if !ok {
		return rowHash{}
	}
	if stat != "" && validMD5(stored) && filehash.PropText(props, tags.TagPropertyHashRetroAchievementsStat) == stat {
		return rowHash{md5: stored, stat: stat}
	}
	if !r.hashing {
		return rowHash{}
	}
	o, err := tgt.Open()
	if err == nil {
		var sum string
		sum, err = hashFile(o.FS, o.Path, o.Size, con.hash)
		o.Close()
		if err == nil {
			return rowHash{md5: sum, stat: stat, fresh: true}
		}
	}
	if !errors.Is(err, errNoHash) && !errors.Is(err, filehash.ErrUnreadable) {
		log.Debug().Err(err).Str("path", p).Msg("retroachievements: file not hashed")
	}
	return rowHash{}
}

// hashFile hashes one file by its console's rule.
func hashFile(fs afero.Fs, p string, size int64, method hashMethod) (string, error) {
	ext := strings.ToLower(path.Ext(p))
	if ext == ".m3u" && followsPlaylist(method) {
		return hashPlaylist(fs, p, method)
	}
	switch method {
	case hashNone:
		return "", errNoHash
	case hashArcade:
		return withFile(fs, p, func(f afero.File) (string, error) { return hashNeo(f, size) })
	case hashNDS:
		return withFile(fs, p, func(f afero.File) (string, error) { return hashNDSFile(f, size) })
	case hashGameCube:
		if ext != ".iso" && ext != ".gcm" {
			return "", errNoHash
		}
		return withFile(fs, p, func(f afero.File) (string, error) { return hashGameCubeFile(f, size) })
	case hashArduboy:
		if ext != ".hex" {
			return "", errNoHash
		}
		return withFile(fs, p, func(f afero.File) (string, error) { return hashCart(f, size, method) })
	case hashFMTowns:
		// A .bin under 2 MB is a floppy image; anything larger is a CD.
		if ext != ".hdm" && ext != ".d88" && (ext != ".bin" || size >= 2<<20) {
			return hashCD(fs, p, method)
		}
		return withFile(fs, p, func(f afero.File) (string, error) { return hashCart(f, size, hashWhole) })
	case hashPCECD, hashPCFX, hash3DO, hashDreamcast, hashJaguarCD, hashPS3:
		return hashCD(fs, p, method)
	case hashWii:
		return withFile(fs, p, func(f afero.File) (string, error) { return hashWiiFile(f, size) })
	case hashPSP:
		if ext == ".pbp" {
			return withFile(fs, p, func(f afero.File) (string, error) { return hashCart(f, size, hashWhole) })
		}
		return hashDisc(fs, p, method)
	case hashPSX, hashPS2, hashSegaCD, hashNeoGeoCD:
		return hashDisc(fs, p, method)
	case hashMSDOS:
		return hashMSDOSFile(fs, p)
	case hashZeebo:
		return hashZeeboFile(fs, p)
	case hash3DS:
		return withFile(fs, p, func(f afero.File) (string, error) { return hash3DSFile(f, size) })
	case hashWhole, hashNES, hash7800, hashLynx, hashPCE, hashSNES, hashSCV, hashN64:
	}
	return withFile(fs, p, func(f afero.File) (string, error) {
		if ext != ".zip" {
			return hashCart(f, size, method)
		}
		return hashZipped(f, size, method)
	})
}

// hashPlaylist hashes an .m3u playlist by the first disc it names. A
// playlist naming another is not followed.
func hashPlaylist(fs afero.Fs, p string, method hashMethod) (string, error) {
	disc, err := playlistDisc(fs, p)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(path.Ext(disc), ".m3u") {
		return "", errNoHash
	}
	st, err := fs.Stat(disc)
	if err != nil {
		return "", fmt.Errorf("stat: %w", err)
	}
	if st.IsDir() {
		return "", errNoHash
	}
	return hashFile(fs, disc, st.Size(), method)
}

func withFile(fs afero.Fs, p string, fn func(afero.File) (string, error)) (string, error) {
	f, err := fs.Open(p)
	if err != nil {
		return "", fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	return fn(f)
}

// hashZipped hashes the one file in a zip, as emulators that load zips do.
// A zip holding more than one file is not hashed.
func hashZipped(f afero.File, size int64, method hashMethod) (string, error) {
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return "", fmt.Errorf("read zip: %w", err)
	}
	var only *zip.File
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		if only != nil {
			return "", errNoHash
		}
		only = zf
	}
	if only == nil || only.UncompressedSize64 == 0 || only.UncompressedSize64 > 1<<40 {
		return "", errNoHash
	}
	rc, err := only.Open()
	if err != nil {
		return "", fmt.Errorf("open zip entry: %w", err)
	}
	defer func() { _ = rc.Close() }()
	return hashCart(rc, int64(only.UncompressedSize64), method) //nolint:gosec // bounded above
}

// hashCart hashes the first 64 MiB of a cartridge image read from the
// start, without the copier or emulator header the console's rule skips.
func hashCart(rd io.Reader, size int64, method hashMethod) (string, error) {
	n := min(size, hashMaxBytes)
	if n <= 0 {
		return "", errNoHash
	}
	switch method {
	case hashN64:
		return hashN64Stream(rd, n)
	case hashArduboy:
		buf := make([]byte, n)
		if _, err := io.ReadFull(rd, buf); err != nil {
			return "", fmt.Errorf("read: %w", err)
		}
		return hashText(buf), nil
	default:
	}
	head := make([]byte, min(n, 512))
	if _, err := io.ReadFull(rd, head); err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(head[headerSkip(method, head, n):])
	if rest := n - int64(len(head)); rest > 0 {
		if _, err := io.CopyN(h, rd, rest); err != nil {
			return "", fmt.Errorf("read: %w", err)
		}
	}
	return md5Hex(h), nil
}

// headerSkip is how many leading bytes a console's rule leaves out. head is
// the start of the file and n how much of it is hashed.
func headerSkip(method hashMethod, head []byte, n int64) int {
	switch method {
	case hashNES:
		if n > 16 && (bytes.HasPrefix(head, []byte("NES\x1a")) || bytes.HasPrefix(head, []byte("FDS\x1a"))) {
			return 16
		}
	case hash7800:
		if n > 128 && len(head) >= 10 && string(head[1:10]) == "ATARI7800" {
			return 128
		}
	case hashLynx:
		if n > 64 && bytes.HasPrefix(head, []byte("LYNX\x00")) {
			return 64
		}
	case hashPCE:
		if n&512 != 0 {
			return 512
		}
	case hashSNES:
		if n%0x2000 == 512 {
			return 512
		}
	case hashSCV:
		if n > 32 && bytes.HasPrefix(head, []byte("EmuSCV")) {
			return 32
		}
	default:
	}
	return 0
}

// hashN64Stream hashes an N64 image in big-endian byte order, swapping
// byte-swapped and little-endian dumps first. The first byte tells them
// apart; anything else is not an N64 image.
func hashN64Stream(rd io.Reader, n int64) (string, error) {
	buf := make([]byte, hashChunk)
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	first := true
	var swap func([]byte)
	for n > 0 {
		chunk := buf[:min(n, int64(len(buf)))]
		if _, err := io.ReadFull(rd, chunk); err != nil {
			return "", fmt.Errorf("read: %w", err)
		}
		if first {
			first = false
			switch chunk[0] {
			case 0x80, 0xE8, 0x22:
			case 0x37:
				swap = swapPairs
			case 0x40:
				swap = reverseWords
			default:
				return "", errNoHash
			}
		}
		if swap != nil {
			swap(chunk)
		}
		_, _ = h.Write(chunk)
		n -= int64(len(chunk))
	}
	return md5Hex(h), nil
}

func swapPairs(b []byte) {
	for i := 0; i+1 < len(b); i += 2 {
		b[i], b[i+1] = b[i+1], b[i]
	}
}

func reverseWords(b []byte) {
	for i := 0; i+3 < len(b); i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
}

// hashText hashes text with each line ending, including a missing last
// one, as a single "\n".
func hashText(b []byte) string {
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	i := 0
	for {
		start := i
		for i < len(b) && b[i] != '\r' && b[i] != '\n' {
			i++
		}
		_, _ = h.Write(b[start:i])
		_, _ = h.Write([]byte{'\n'})
		if i < len(b) && b[i] == '\r' {
			i++
		}
		if i < len(b) && b[i] == '\n' {
			i++
		}
		if i >= len(b) {
			break
		}
	}
	return md5Hex(h)
}

// arcadeFolders are the parent folders FinalBurn Neo loads another
// system's games from; a set in one is hashed with the folder's name.
//
//nolint:gochecknoglobals // Static lookup table.
var arcadeFolders = sync.OnceValue(func() map[string]bool {
	return map[string]bool{
		"nes": true, "fds": true, "sms": true, "msx": true, "ngp": true, "pce": true, "chf": true,
		"sgx": true, "tg16": true, "msx1": true, "neocd": true, "coleco": true, "sg1000": true,
		"genesis": true, "gamegear": true, "megadriv": true, "pcengine": true, "channelf": true,
		"spectrum": true, "megadrive": true, "supergrafx": true, "zxspectrum": true,
		"mastersystem": true, "colecovision": true,
	}
})

// setNamePattern is a MAME set name.
//
//nolint:gochecknoglobals // Compiled once.
var setNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
})

// mraSetName is the MAME set a MiSTer descriptor loads, from the platform's
// cache or else the file. A descriptor naming no valid set returns "".
func (r *run) mraSetName(p string) string {
	var name string
	if r.setNames != nil {
		if cached, ok := r.setNames(p); ok {
			name = strings.ToLower(strings.TrimSpace(cached))
		}
	}
	if name == "" {
		name = mra.ReadSetName(r.fs, p)
	}
	if !setNamePattern().MatchString(name) {
		return ""
	}
	return name
}

// arcadeName is the text an arcade set's hash is computed from: its file
// name without the extension, prefixed by a FinalBurn Neo system folder. A
// name without an extension, such as an unpacked set's folder, is used
// whole.
func arcadeName(p string) string {
	sep := strings.LastIndexAny(p, `/\`)
	name := p[sep+1:]
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 || dot == len(name)-1 {
		return name
	}
	stem := name[:dot]
	if sep < 1 {
		return stem
	}
	parent := p[:sep]
	parent = parent[strings.LastIndexAny(parent, `/\`)+1:]
	if len(parent) >= 16 {
		return stem
	}
	parent = strings.ToLower(parent)
	if arcadeFolders()[parent] && len(parent)+len(stem)+1 < 128 {
		return parent + "_" + stem
	}
	return stem
}

// hashNeo hashes a .neo cartridge: the ROM data after its 4 KiB header,
// whose text fields differ between conversion tools.
func hashNeo(f afero.File, size int64) (string, error) {
	const header = 4096
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil || string(magic) != "NEO\x01" || size <= header {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	if _, err := io.CopyN(h, io.NewSectionReader(f, header, size-header), min(size-header, hashMaxBytes)); err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return md5Hex(h), nil
}

// readFull reads len(b) bytes at off; a short read is an error.
func readFull(r io.ReaderAt, b []byte, off int64) error {
	n, err := r.ReadAt(b, off)
	if n == len(b) {
		return nil
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("read at %d: %w", off, err)
}

// hashNDSFile hashes a DS image by its header, ARM9 and ARM7 code, and icon
// and labels, skipping a SuperCard header.
func hashNDSFile(r io.ReaderAt, size int64) (string, error) {
	header := make([]byte, 512)
	if err := readFull(r, header, 0); err != nil {
		return "", errNoHash
	}
	var offset int64
	if bytes.Equal(header[0:4], []byte{0x2E, 0x00, 0x00, 0xEA}) &&
		bytes.Equal(header[0xB0:0xB4], []byte{0x44, 0x46, 0x96, 0x00}) {
		offset = 512
		if err := readFull(r, header, offset); err != nil {
			return "", errNoHash
		}
	}
	le := binary.LittleEndian
	arm9Addr, arm9Size := le.Uint32(header[0x20:]), le.Uint32(header[0x2C:])
	arm7Addr, arm7Size := le.Uint32(header[0x30:]), le.Uint32(header[0x3C:])
	icon := le.Uint32(header[0x68:])
	const limit = 16 << 20
	if arm9Size > limit || arm7Size > limit || arm9Size+arm7Size > limit {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	_, _ = h.Write(header[:0x160])
	for _, part := range [][2]uint32{{arm9Addr, arm9Size}, {arm7Addr, arm7Size}} {
		start := int64(part[0]) + offset
		if start+int64(part[1]) > size {
			return "", errNoHash
		}
		if _, err := io.CopyN(h, io.NewSectionReader(r, start, int64(part[1])), int64(part[1])); err != nil {
			return "", fmt.Errorf("read: %w", err)
		}
	}
	// Some homebrew has a short icon block and nothing after it; the rest
	// counts as zeros.
	iconBuf := make([]byte, 0xA00)
	if _, err := r.ReadAt(iconBuf, int64(icon)+offset); err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read icon: %w", err)
	}
	_, _ = h.Write(iconBuf)
	return md5Hex(h), nil
}

// hashGameCubeFile hashes a GameCube disc image by its headers and the
// boot executable's segments.
func hashGameCubeFile(r io.ReaderAt, size int64) (string, error) {
	magic := make([]byte, 4)
	if err := readFull(r, magic, 0x1C); err != nil || !bytes.Equal(magic, []byte{0xC2, 0x33, 0x9F, 0x3D}) {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	if err := hashDiscPartition(h, r, size, 0, 0); err != nil {
		return "", err
	}
	return md5Hex(h), nil
}

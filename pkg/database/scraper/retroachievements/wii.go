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
	"fmt"
	"hash"
	"io"
	"math"
)

const (
	// wiiCluster is the user data of one 0x8000-byte encrypted cluster.
	wiiCluster = 0x7C00
	// wiiMaxClusters bounds how many clusters of a partition are hashed.
	wiiMaxClusters = 1024
	// wiiMaxPartitions is the most partitions a disc may list.
	wiiMaxPartitions = 16
)

// hashDiscPartition adds a GameCube-format partition at part: its headers
// and the boot executable's segments. A Wii partition stores its offsets
// and sizes shifted right by two. The sums wrap at 32 bits where rcheevos's
// do.
func hashDiscPartition(h hash.Hash, r io.ReaderAt, size int64, part uint32, shift uint) error {
	be := binary.BigEndian
	sizes := make([]byte, 8)
	if err := readFull(r, sizes, int64(part+0x2440+0x14)); err != nil {
		return errNoHash
	}
	headerSize := min(uint32(0x2440+0x20)+be.Uint32(sizes)+be.Uint32(sizes[4:]), 1<<20)
	if headerSize < 0x424 {
		// The sum wrapped past the boot executable's offset, which
		// rcheevos then reads past its buffer.
		return errNoHash
	}
	header := make([]byte, headerSize)
	if err := readFull(r, header, int64(part)); err != nil {
		return errNoHash
	}
	_, _ = h.Write(header)
	dol := make([]byte, 0xD8)
	dolAt := uint64(part) + uint64(be.Uint32(header[0x420:]))<<shift
	if dolAt > uint64(size) || readFull(r, dol, int64(dolAt)) != nil { //nolint:gosec // bounded by size
		return errNoHash
	}
	for i := range 18 {
		// The segment offsets are file offsets, as rcheevos reads them.
		off := uint64(part) + uint64(be.Uint32(dol[4*i:]))<<shift
		n := uint64(be.Uint32(dol[0x90+4*i:])) << shift
		if n == 0 {
			continue
		}
		if off+n > uint64(size) { //nolint:gosec // size is a file size
			return errNoHash
		}
		//nolint:gosec // bounded by size above
		if _, err := io.CopyN(h, io.NewSectionReader(r, int64(off), int64(n)), int64(n)); err != nil {
			return fmt.Errorf("read: %w", err)
		}
	}
	return nil
}

// hashWiiFile hashes a Wii disc image or a WiiWare WAD.
func hashWiiFile(r io.ReaderAt, size int64) (string, error) {
	magic := make([]byte, 4)
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	var err error
	switch {
	case readFull(r, magic, 0x18) == nil && bytes.Equal(magic, []byte{0x5D, 0x1C, 0x9E, 0xA3}):
		err = hashWiiDisc(h, r, size)
	case readFull(r, magic, 0x04) == nil && bytes.Equal(magic, []byte{'I', 's', 0, 0}):
		err = hashWiiWare(h, r)
	default:
		return "", errNoHash
	}
	if err != nil {
		return "", err
	}
	return md5Hex(h), nil
}

// wiiReader reads big-endian fields of a Wii image; the first failed read
// is kept and later reads do nothing.
type wiiReader struct {
	r   io.ReaderAt
	err error
}

func (w *wiiReader) bytes(off uint64, n uint32) []byte {
	b := make([]byte, n)
	if w.err == nil && n > 0 {
		if off > 1<<62 {
			w.err = errNoHash
		} else if err := readFull(w.r, b, int64(off)); err != nil {
			w.err = errNoHash
		}
	}
	return b
}

func (w *wiiReader) u32(off uint64) uint32 {
	return binary.BigEndian.Uint32(w.bytes(off, 4))
}

// hashWiiDisc adds a Wii disc's header, region code, and each partition
// but the update partition: its title metadata and either its first
// encrypted clusters or, on a decrypted image, its GameCube-format
// contents.
func hashWiiDisc(h hash.Hash, r io.ReaderAt, size int64) error {
	w := &wiiReader{r: r}
	encrypted := w.bytes(0x61, 1)[0] == 0
	_, _ = h.Write(w.bytes(0, 0x80))
	_, _ = h.Write(w.bytes(0x4E000, 4))
	var info [8]uint32
	var count uint64
	for i := range info {
		info[i] = w.u32(0x40000 + 4*uint64(i))
		if i%2 == 0 {
			count += uint64(info[i])
		}
	}
	if w.err != nil || count == 0 || count > wiiMaxPartitions {
		return errNoHash
	}
	type partition struct{ offset, kind uint32 }
	parts := make([]partition, 0, count)
	for j := 0; j+1 < len(info); j += 2 {
		base := uint64(info[j+1]) << 2
		for i := range uint64(info[j]) {
			parts = append(parts, partition{offset: w.u32(base + 8*i), kind: w.u32(base + 8*i + 4)})
		}
	}
	for _, part := range parts {
		if part.kind == 1 {
			continue
		}
		base := uint64(part.offset) << 2
		tmdSize := min(w.u32(base+0x2A4), wiiCluster)
		tmdOffset := uint64(w.u32(base+0x2A8)) << 2
		_, _ = h.Write(w.bytes(base+tmdOffset, tmdSize))
		dataOffset := uint64(w.u32(base+0x2B8)) << 2
		dataSize := uint64(w.u32(base+0x2BC)) << 2
		if w.err != nil {
			return w.err
		}
		if !encrypted {
			//nolint:gosec // rcheevos passes the partition offset as uint32
			if err := hashDiscPartition(h, r, size, uint32(dataOffset), 2); err != nil {
				return err
			}
			continue
		}
		clusters := min(dataSize/0x8000, wiiMaxClusters)
		for i := range clusters {
			_, _ = h.Write(w.bytes(dataOffset+i*0x8000+0x400, wiiCluster))
		}
		if w.err != nil {
			return w.err
		}
	}
	return nil
}

// hashWiiWare adds a WAD's title metadata and its contents, each to its
// 16-byte encrypted size.
func hashWiiWare(h hash.Hash, r io.ReaderAt) error {
	w := &wiiReader{r: r}
	align := func(v, a uint32) uint32 { return (v + a - 1) &^ (a - 1) }
	cert := align(w.u32(0x08), 0x40)
	ticket := align(w.u32(0x10), 0x40)
	tmdSize := min(align(w.u32(0x14), 0x40), hashMaxBytes)
	tmd := 0x40 + cert + ticket
	_, _ = h.Write(w.bytes(uint64(tmd), tmdSize))
	countBytes := w.bytes(uint64(tmd)+0x1DE, 2)
	count := uint32(countBytes[0])<<8 | uint32(countBytes[1])
	addr := tmd + tmdSize
	for i := range count {
		entry := uint64(tmd) + 0x1E4 + 8 + uint64(i*0x24)
		size := uint32(hashMaxBytes)
		if w.u32(entry) == 0 {
			size = align(w.u32(entry+4), 0x10)
		}
		_, _ = h.Write(w.bytes(uint64(addr), min(size, hashMaxBytes)))
		if w.err != nil {
			return w.err
		}
		if i+1 < count && uint64(addr)+uint64(size)+0x3F > math.MaxUint32 {
			// rcheevos's 32-bit address would wrap back over contents
			// already read, hashing up to 64 MiB again for each content.
			return errNoHash
		}
		addr = align(addr+size, 0x40)
	}
	return w.err
}

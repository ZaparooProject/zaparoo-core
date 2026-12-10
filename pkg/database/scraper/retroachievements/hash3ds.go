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
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5" //nolint:gosec // RetroAchievements identifies files by MD5
	"encoding/binary"
	"fmt"
	"hash"
	"io"
)

// A 3DS game is identified by its executable NCCH partition's header and
// ExeFS, decrypted. Only content that is not encrypted, or is encrypted
// with the fixed all-zero key, is hashed here: everything else needs the
// console's secret keys, so it matches by title only.

const (
	// mediaUnit is the unit NCSD and NCCH offsets and sizes are given in.
	mediaUnit = 0x200
	// ncchFlags is where an NCCH header's flags start.
	ncchFlags = 0x188
)

// hash3DSFile hashes a 3DS game: a cartridge image (NCSD), a lone
// partition (NCCH), an installable title (CIA), homebrew (3DSX) or an
// ELF.
func hash3DSFile(r io.ReaderAt, size int64) (string, error) {
	header := make([]byte, mediaUnit)
	if err := readFull(r, header, 0); err != nil {
		return "", errNoHash
	}
	h := md5.New() //nolint:gosec // RetroAchievements identifies files by MD5
	var ncchAt int64
	if string(header[0x100:0x104]) == "NCSD" {
		// The NCSD header is hashed too, so revisions that only change
		// another partition, such as the manual, hash differently.
		_, _ = h.Write(header)
		ncchAt = int64(binary.LittleEndian.Uint32(header[0x120:])) * mediaUnit
		if err := readFull(r, header, ncchAt); err != nil || string(header[0x100:0x104]) != "NCCH" {
			return "", errNoHash
		}
	}
	switch {
	case string(header[0x100:0x104]) == "NCCH":
		if err := hashNCCH(h, r, header, ncchAt); err != nil {
			return "", err
		}
	case bytes.HasPrefix(header, []byte{0x20, 0x20, 0x00, 0x00}):
		if err := hashCIA(h, r, header); err != nil {
			return "", err
		}
	case bytes.HasPrefix(header, []byte("3DSX")):
		le := binary.LittleEndian
		codeAt := int64(le.Uint16(header[4:])) + int64(le.Uint16(header[6:]))*3
		n := min(int64(le.Uint32(header[0x10:])), hashMaxBytes)
		if _, err := io.CopyN(h, io.NewSectionReader(r, codeAt, n), n); err != nil {
			return "", fmt.Errorf("read: %w", err)
		}
	case bytes.HasPrefix(header, []byte("\x7fELF")):
		return hashCart(io.NewSectionReader(r, 0, size), size, hashWhole)
	default:
		return "", errNoHash
	}
	return md5Hex(h), nil
}

// hashCIA hashes a CIA's main content. Content encrypted with a title key
// needs the console's common keys, so it is not hashed.
func hashCIA(h hash.Hash, r io.ReaderAt, header []byte) error {
	const align = 64
	le, be := binary.LittleEndian, binary.BigEndian
	alignUp := func(n int64) int64 { return (n + align - 1) &^ (align - 1) }
	certAt := alignUp(0x2020)
	tikAt := alignUp(certAt + int64(le.Uint32(header[0x08:])))
	tmdAt := alignUp(tikAt + int64(le.Uint32(header[0x0C:])))
	contentAt := alignUp(tmdAt + int64(le.Uint32(header[0x10:])))

	buf := make([]byte, 0x30)
	if err := readFull(r, buf[:4], tmdAt); err != nil {
		return errNoHash
	}
	sig := ciaSignatureSize(be.Uint32(buf))
	if sig == 0 {
		return errNoHash
	}
	pos := tmdAt + 4 + sig + 0x9E
	if err := readFull(r, buf[:2], pos); err != nil {
		return errNoHash
	}
	count := int(be.Uint16(buf))
	pos += 2 + 0x9C4 - 0x9E - 2
	i := 0
	for ; i < count; i++ {
		if err := readFull(r, buf, pos); err != nil {
			return errNoHash
		}
		pos += 0x30
		// Content index 0 is the executable.
		if be.Uint16(buf[4:]) == 0 {
			break
		}
		contentAt += int64(be.Uint32(buf[0x0C:]))
	}
	if i == count || buf[7]&1 != 0 {
		return errNoHash
	}
	if err := readFull(r, header, contentAt); err != nil || string(header[0x100:0x104]) != "NCCH" {
		return errNoHash
	}
	return hashNCCH(h, r, header, contentAt)
}

// ciaSignatureSize is the size of a CIA signature of a type, with its type
// and padding, or 0 for an unknown type.
func ciaSignatureSize(kind uint32) int64 {
	switch kind {
	case 0x010000, 0x010003:
		return 0x200 + 0x3C
	case 0x010001, 0x010004:
		return 0x100 + 0x3C
	case 0x010002, 0x010005:
		return 0x3C + 0x40
	default:
		return 0
	}
}

// hashNCCH hashes an NCCH partition at at, whose header is read: the
// header without its crypto flags, then the ExeFS, decrypted.
func hashNCCH(h hash.Hash, r io.ReaderAt, header []byte, at int64) error {
	le := binary.LittleEndian
	exefsAt := int64(le.Uint32(header[0x1A0:])) * mediaUnit
	exefsSize := int64(le.Uint32(header[0x1A4:])) * mediaUnit
	if exefsAt == 0 || exefsSize == 0 {
		return errNoHash
	}
	n := min(exefsSize, hashMaxBytes)
	flags := header[ncchFlags+7]
	encrypted := flags&0x04 == 0
	var iv [aes.BlockSize]byte
	if encrypted {
		// A normal key is derived from the console's secret keys. The fixed
		// key is all zeros.
		if flags&0x01 == 0 {
			return errNoHash
		}
		switch le.Uint16(header[0x112:]) {
		case 0, 2:
			for i := range 8 {
				iv[7-i] = header[0x108+i]
			}
			iv[8] = 2
		case 1:
			copy(iv[:8], header[0x108:0x110])
			binary.BigEndian.PutUint32(iv[12:], uint32(exefsAt)) //nolint:gosec // low 32 bits, as rcheevos
		default:
			return errNoHash
		}
	}
	// The crypto flags are cleared so a decrypted dump hashes as its
	// encrypted original does.
	clear(header[0x114:0x118])
	header[ncchFlags+3] = 0
	header[ncchFlags+7] &^= 0x20 | 0x04 | 0x01
	_, _ = h.Write(header)

	if !encrypted {
		if _, err := io.CopyN(h, io.NewSectionReader(r, at+exefsAt, n), n); err != nil {
			return fmt.Errorf("read: %w", err)
		}
		return nil
	}
	buf := make([]byte, n)
	if err := readFull(r, buf, at+exefsAt); err != nil {
		return err
	}
	if err := decryptExeFS(buf, exefsSize, iv); err != nil {
		return err
	}
	_, _ = h.Write(buf)
	return nil
}

// decryptExeFS decrypts an ExeFS read into buf with the fixed key, as
// rcheevos does: its header, then each file, with the padding after a file
// under the primary key. Both fixed keys are zero.
func decryptExeFS(buf []byte, exefsSize int64, iv [aes.BlockSize]byte) error {
	block, err := aes.NewCipher(make([]byte, 16))
	if err != nil {
		return fmt.Errorf("aes: %w", err)
	}
	ctx := &ctrState{block: block, iv: iv}
	if !ctx.xcrypt(buf, 0, mediaUnit) {
		return errNoHash
	}
	le := binary.LittleEndian
	size := int64(len(buf))
	for i := range 8 {
		entry := buf[i*16 : i*16+16]
		name := string(entry[:8])
		off := int64(le.Uint32(entry[8:]))
		n := int64(le.Uint32(entry[12:]))
		if n == 0 {
			continue
		}
		if off&0x1FF != 0 {
			return errNoHash
		}
		off += mediaUnit
		if off+((n+0x1FF)&^0x1FF) > exefsSize {
			return errNoHash
		}
		if name[:4] == "icon" || name[:6] == "banner" {
			n = (n + 0x1FF) &^ 0x1FF
		}
		if off+n > size {
			if off >= size {
				continue
			}
			n = size - off
		}
		if !ctx.xcrypt(buf, off, n&^0xF) {
			return errNoHash
		}
		if n&0x1FF == 0 {
			continue
		}
		off += n
		n = 0x200 - n&0x1FF
		if n&0xF != 0 {
			// The block the file ends in is undone and redone so the
			// padding in it is decrypted as the padding after it is. The
			// keys are the same, so only the counter moves.
			saved := ctx.iv
			off &^= 0xF
			part := 0x10 - n&0xF
			if !ctx.xcrypt(buf, off, part) {
				return errNoHash
			}
			ctx.iv = saved
			if !ctx.xcrypt(buf, off, part) {
				return errNoHash
			}
			ctx.iv = saved
			n += part
		}
		if !ctx.xcrypt(buf, off, n) {
			return errNoHash
		}
	}
	return nil
}

// ctrState is AES-CTR as rcheevos runs it: each call starts a new block
// from the counter, which carries over between calls and key changes.
type ctrState struct {
	block cipher.Block
	iv    [aes.BlockSize]byte
}

// xcrypt XORs n bytes of buf from off with the key stream. It reports false
// when they run past buf.
func (c *ctrState) xcrypt(buf []byte, off, n int64) bool {
	if off < 0 || n < 0 || off+n > int64(len(buf)) {
		return false
	}
	var stream [aes.BlockSize]byte
	b := buf[off : off+n]
	for i := range b {
		if i%aes.BlockSize == 0 {
			c.block.Encrypt(stream[:], c.iv[:])
			for j := aes.BlockSize - 1; j >= 0; j-- {
				c.iv[j]++
				if c.iv[j] != 0 {
					break
				}
			}
		}
		b[i] ^= stream[i%aes.BlockSize]
	}
	return true
}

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
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The expected hashes below were computed by rcheevos's
// rc_hash_generate_from_file for RC_CONSOLE_NINTENDO_3DS over these same
// images. rcheevos's own tests carry no 3DS images.

const (
	ncchNoCrypto = 0x04
	ncchFixedKey = 0x01
)

// exefsSection is one file an ExeFS header lists.
type exefsSection struct {
	name      string
	off, size uint32
}

// exefsDefault is a .code file whose end is not block aligned, so its
// padding is decrypted as rcheevos does, then an icon and a banner.
//
//nolint:gochecknoglobals // Test fixture.
var exefsDefault = []exefsSection{{".code", 0, 0x123}, {"icon", 0x200, 0x1F0}, {"banner", 0x400, 0x200}}

// exefsPlain is an ExeFS of four media units listing sections.
func exefsPlain(sections []exefsSection) []byte {
	b := filled(0x800)
	clear(b[:0x200])
	le := binary.LittleEndian
	for i, s := range sections {
		copy(b[i*16:], s.name)
		le.PutUint32(b[i*16+8:], s.off)
		le.PutUint32(b[i*16+12:], s.size)
	}
	return b
}

// ncchImage is an NCCH partition holding an ExeFS at media unit 2,
// encrypted with the fixed key unless flags say it is not encrypted.
func ncchImage(t *testing.T, flags byte, version uint16, sections []exefsSection) []byte {
	t.Helper()
	le := binary.LittleEndian
	header := filled(mediaUnit)
	copy(header[0x100:], "NCCH")
	copy(header[0x108:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	le.PutUint16(header[0x112:], version)
	copy(header[0x114:], []byte{0xAA, 0xBB, 0xCC, 0xDD})
	header[ncchFlags+3] = 0x01
	header[ncchFlags+7] = flags | 0x20
	le.PutUint32(header[0x1A0:], 2)
	le.PutUint32(header[0x1A4:], 4)
	exefs := exefsPlain(sections)
	if flags&ncchNoCrypto == 0 {
		var iv [16]byte
		if version == 1 {
			copy(iv[:8], header[0x108:0x110])
			binary.BigEndian.PutUint32(iv[12:], 2*mediaUnit)
		} else {
			for i := range 8 {
				iv[7-i] = header[0x108+i]
			}
			iv[8] = 2
		}
		block, err := aes.NewCipher(make([]byte, 16))
		require.NoError(t, err)
		cipher.NewCTR(block, iv[:]).XORKeyStream(exefs, exefs)
	}
	img := make([]byte, 0, 0x1000)
	img = append(img, header...)
	img = append(img, make([]byte, mediaUnit)...)
	img = append(img, exefs...)
	return append(img, filled(0x400)...)
}

// ncsdImage is a cartridge image whose first partition is part.
func ncsdImage(part []byte) []byte {
	header := filled(mediaUnit)
	copy(header[0x100:], "NCSD")
	binary.LittleEndian.PutUint32(header[0x120:], 4)
	img := make([]byte, 0, 4*mediaUnit+len(part))
	img = append(img, header...)
	img = append(img, make([]byte, 3*mediaUnit)...)
	return append(img, part...)
}

// ciaImage is an installable title whose content table lists a manual
// before the executable, part, whose content type is mainType.
func ciaImage(part []byte, mainType byte) []byte {
	le, be := binary.LittleEndian, binary.BigEndian
	const certSize, tikSize = 0xA00, 0x350
	const sig = 0x100 + 0x3C
	tmd := make([]byte, 4+sig+0x9C4+2*0x30)
	be.PutUint32(tmd, 0x010004)
	be.PutUint16(tmd[4+sig+0x9E:], 2)
	manual := tmd[4+sig+0x9C4:]
	be.PutUint16(manual[4:], 1)
	be.PutUint64(manual[8:], 0x400)
	main := manual[0x30:]
	main[7] = mainType
	be.PutUint64(main[8:], uint64(len(part)))

	header := make([]byte, 0x2020)
	le.PutUint32(header, 0x2020)
	le.PutUint32(header[0x08:], certSize)
	le.PutUint32(header[0x0C:], tikSize)
	le.PutUint32(header[0x10:], uint32(len(tmd))) //nolint:gosec // small test value
	pad := func(img []byte) []byte { return append(img, make([]byte, (len(img)+63)&^63-len(img))...) }
	img := pad(header)
	img = pad(append(img, filled(certSize)...))
	img = pad(append(img, filled(tikSize)...))
	img = pad(append(img, tmd...))
	img = append(img, filled(0x400)...)
	return append(img, part...)
}

// homebrewImage is a 3DSX with three relocation headers between its header
// and code.
func homebrewImage() []byte {
	le := binary.LittleEndian
	img := filled(0x2C + 3*8 + 0x300 + 0x100)
	copy(img, "3DSX")
	le.PutUint16(img[4:], 0x2C)
	le.PutUint16(img[6:], 8)
	le.PutUint32(img[0x10:], 0x300)
	return img
}

func TestHash3DS(t *testing.T) {
	t.Parallel()
	plain := ncchImage(t, ncchNoCrypto, 0, exefsDefault)
	fixed0 := ncchImage(t, ncchFixedKey, 0, exefsDefault)
	fixed1 := ncchImage(t, ncchFixedKey, 1, exefsDefault)
	elf := append([]byte("\x7fELF"), filled(0x900)...)
	for _, tc := range []struct {
		name string
		want string
		data []byte
	}{
		{name: "game.cxi", data: plain, want: "c5416ba5a3ca02f6c7ff6125171a88af"},
		{name: "game.app", data: fixed0, want: "c5416ba5a3ca02f6c7ff6125171a88af"},
		{name: "game.cxi", data: fixed1, want: "03a9d8b36c649b2a8300d018874a5f81"},
		{name: "game.3ds", data: ncsdImage(plain), want: "cb4e4cee6e561b4aa90599ea5f43dbf6"},
		{name: "game.cci", data: ncsdImage(fixed0), want: "cb4e4cee6e561b4aa90599ea5f43dbf6"},
		{name: "game.cia", data: ciaImage(plain, 0), want: "c5416ba5a3ca02f6c7ff6125171a88af"},
		{name: "game.cia", data: ciaImage(fixed1, 0), want: "03a9d8b36c649b2a8300d018874a5f81"},
		{name: "game.3dsx", data: homebrewImage(), want: "2f3e2c212934e0c02bf0bb473aa4e7ec"},
		{name: "game.elf", data: elf, want: "1715e427cb86301ecd3d9b7a562dc73c"},
		// Sections out of order: the counter carries on from the last one,
		// as in rcheevos, so this does not decrypt to the plain ExeFS.
		{name: "order.app", data: ncchImage(t, ncchFixedKey, 0, []exefsSection{
			{"icon", 0x200, 0x1F0}, {".code", 0, 0x123}, {"banner", 0x400, 0x200},
		}), want: "29dd6b05eb0c5d6eaf2cc727f49b204c"},
		{name: "aligned.app", data: ncchImage(t, ncchFixedKey, 2, []exefsSection{
			{".code", 0, 0x120}, {"logo", 0x200, 0x30}, {"banner", 0x400, 0x1FF},
		}), want: "bfd2028486be4dd74702df785b12df99"},
	} {
		sum, err := hashBytes(t, "/3ds/"+tc.name, tc.data, hash3DS)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, sum, tc.name)
	}
}

func TestHash3DSDeclines(t *testing.T) {
	t.Parallel()
	normal := ncchImage(t, 0, 0, exefsDefault)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "normal key", data: normal},
		{name: "normal key in NCSD", data: ncsdImage(normal)},
		{name: "title key", data: ciaImage(ncchImage(t, ncchNoCrypto, 0, exefsDefault), 1)},
		{name: "unknown", data: filled(0x1000)},
		{name: "misaligned section", data: ncchImage(t, ncchFixedKey, 0, []exefsSection{{".code", 0x10, 0x20}})},
		{name: "section past the ExeFS", data: ncchImage(t, ncchFixedKey, 0, []exefsSection{{".code", 0x400, 0x401}})},
		{name: "unknown NCCH version", data: ncchImage(t, ncchFixedKey, 3, exefsDefault)},
	} {
		_, err := hashBytes(t, "/3ds/game.3ds", tc.data, hash3DS)
		require.ErrorIs(t, err, errNoHash, tc.name)
	}
}

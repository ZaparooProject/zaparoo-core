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
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rcheevos has no Wii test images, so these check the parts of an image
// its Wii hash reads, not a hash rcheevos computed.

// wiiDisc is a one-partition Wii disc with an update partition the hash
// skips. Its data partition holds two clusters, or, decrypted, a
// GameCube-format partition at 0x80000.
func wiiDisc(encrypted bool) (img, want []byte) {
	be := binary.BigEndian
	img = rcGeneric(0x90000)
	copy(img[0x18:], []byte{0x5D, 0x1C, 0x9E, 0xA3})
	img[0x61] = 1
	if encrypted {
		img[0x61] = 0
	}
	be.PutUint32(img[0x40000:], 2)
	be.PutUint32(img[0x40004:], 0x40020>>2)
	for i := 2; i < 8; i++ {
		be.PutUint32(img[0x40000+4*i:], 0)
	}
	be.PutUint32(img[0x40020:], 0x50000>>2)
	be.PutUint32(img[0x40024:], 0)
	be.PutUint32(img[0x40028:], 0x60000>>2)
	be.PutUint32(img[0x4002C:], 1)
	part := img[0x50000:]
	be.PutUint32(part[0x2A4:], 0x100)
	be.PutUint32(part[0x2A8:], 0x2C0>>2)
	be.PutUint32(part[0x2B8:], 0x80000>>2)
	be.PutUint32(part[0x2BC:], 0x10000>>2)
	want = append(want, img[:0x80]...)
	want = append(want, img[0x4E000:0x4E004]...)
	want = append(want, img[0x502C0:0x503C0]...)
	if encrypted {
		want = append(want, img[0x80400:0x88000]...)
		want = append(want, img[0x88400:0x90000]...)
		return img, want
	}
	gc := img[0x80000:]
	be.PutUint32(gc[0x2454:], 0x10)
	be.PutUint32(gc[0x2458:], 0x10)
	be.PutUint32(gc[0x420:], 0x3000>>2)
	for i := range 18 {
		be.PutUint32(gc[0x3000+4*i:], 0)
		be.PutUint32(gc[0x3090+4*i:], 0)
	}
	be.PutUint32(gc[0x3000:], 0x100>>2)
	be.PutUint32(gc[0x3090:], 0x40>>2)
	want = append(want, gc[:0x2480]...)
	want = append(want, gc[0x100:0x140]...)
	return img, want
}

func TestHashWiiDisc(t *testing.T) {
	t.Parallel()
	for _, encrypted := range []bool{true, false} {
		img, want := wiiDisc(encrypted)
		got, err := hashWiiFile(bytes.NewReader(img), int64(len(img)))
		require.NoError(t, err)
		assert.Equal(t, sumOf(want), got, "encrypted=%v", encrypted)

		_, err = hashWiiFile(bytes.NewReader(img[:0x81000]), 0x81000)
		require.ErrorIs(t, err, errNoHash, "a truncated image")
	}
}

func TestHashWiiWare(t *testing.T) {
	t.Parallel()
	be := binary.BigEndian
	img := rcGeneric(0x700)
	copy(img[4:], "Is\x00\x00")
	be.PutUint32(img[0x08:], 0x30)
	be.PutUint32(img[0x10:], 0x2A4)
	be.PutUint32(img[0x14:], 0x208)
	const tmd = 0x40 + 0x40 + 0x2C0
	be.PutUint16(img[tmd+0x1DE:], 2)
	for i, size := range []uint32{0x100, 0x31} {
		entry := img[tmd+0x1E4+8+i*0x24:]
		be.PutUint32(entry, 0)
		be.PutUint32(entry[4:], size)
	}
	want := append(append([]byte{}, img[tmd:tmd+0x240]...), img[0x580:0x6C0]...)
	got, err := hashWiiFile(bytes.NewReader(img), int64(len(img)))
	require.NoError(t, err)
	assert.Equal(t, sumOf(want), got)

	_, err = hashWiiFile(bytes.NewReader(make([]byte, 0x100)), 0x100)
	require.ErrorIs(t, err, errNoHash, "not a Wii file")
}

func TestHashGameCubeWrappedHeaderSize(t *testing.T) {
	t.Parallel()
	be := binary.BigEndian
	img := make([]byte, 0x3000)
	copy(img[0x1C:], []byte{0xC2, 0x33, 0x9F, 0x3D})
	be.PutUint32(img[0x2454:], 0xFFFFDBA0)
	be.PutUint32(img[0x2458:], 0)
	_, err := hashGameCubeFile(bytes.NewReader(img), int64(len(img)))
	require.ErrorIs(t, err, errNoHash)
}

// sparseWAD serves a WAD's header and zeros up to its size. Reading more
// bytes in total than the file holds fails and sets over.
type sparseWAD struct {
	head []byte
	size int64
	read int64
	over bool
}

func (s *sparseWAD) ReadAt(b []byte, off int64) (int, error) {
	if off >= s.size {
		return 0, io.EOF
	}
	n := len(b)
	if int64(n) > s.size-off {
		n = int(s.size - off)
	}
	if s.read+int64(n) > s.size {
		s.over = true
		return 0, io.ErrUnexpectedEOF
	}
	clear(b[:n])
	if off < int64(len(s.head)) {
		copy(b[:n], s.head[off:])
	}
	s.read += int64(n)
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func TestHashWiiWareWrappedContentAddress(t *testing.T) {
	t.Parallel()
	be := binary.BigEndian
	const tmd = 0x40
	const tmdSize = 0x400000
	head := make([]byte, tmd+0x1E4+8+0xFFFF*0x24)
	copy(head[4:], "Is\x00\x00")
	be.PutUint32(head[0x14:], tmdSize)
	be.PutUint16(head[tmd+0x1DE:], 0xFFFF)
	for i := range 0xFFFF {
		entry := head[tmd+0x1E4+8+i*0x24:]
		be.PutUint32(entry, 0)
		be.PutUint32(entry[4:], 0xFFFFFFC0)
	}
	r := &sparseWAD{head: head, size: tmd + tmdSize + hashMaxBytes + 0x1000}
	_, err := hashWiiFile(r, r.size)
	require.ErrorIs(t, err, errNoHash)
	assert.False(t, r.over, "each byte is read at most once")
}

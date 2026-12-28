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

package mediastore

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"testing"

	"github.com/KarpelesLab/gowebp"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/webp"
)

func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0x80, A: 0xff}) //nolint:gosec // test pattern
		}
	}
	return img
}

func encodeTest(t *testing.T, kind string, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	var err error
	switch kind {
	case "png":
		err = png.Encode(&buf, img)
	case "jpg":
		err = jpeg.Encode(&buf, img, nil)
	case "webp":
		err = gowebp.Encode(&buf, img, &gowebp.Options{Lossy: true, Quality: 80})
	case "gif":
		err = gif.Encode(&buf, img, nil)
	}
	require.NoError(t, err)
	return buf.Bytes()
}

func TestSaveImageScalesDownInItsOwnFormat(t *testing.T) {
	t.Parallel()
	decoders := map[string]func([]byte) (image.Config, error){
		"png":  func(b []byte) (image.Config, error) { return png.DecodeConfig(bytes.NewReader(b)) },
		"jpg":  func(b []byte) (image.Config, error) { return jpeg.DecodeConfig(bytes.NewReader(b)) },
		"webp": func(b []byte) (image.Config, error) { return webp.DecodeConfig(bytes.NewReader(b)) },
	}
	for kind, config := range decoders {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			s := New(fs, root, "test", plenty)
			rel, err := s.SaveImage("snes/1", "boxart", 100, serve(encodeTest(t, kind, testImage(400, 200))))
			require.NoError(t, err)
			assert.Equal(t, "snes/1/boxart."+kind, rel)
			got, err := afero.ReadFile(fs, filepath.Join(root, "snes", "1", "boxart."+kind))
			require.NoError(t, err)
			cfg, err := config(got)
			require.NoError(t, err)
			assert.Equal(t, 100, cfg.Width)
			assert.Equal(t, 50, cfg.Height)
		})
	}
}

func TestSaveImageKeepsImagesThatFit(t *testing.T) {
	t.Parallel()
	for _, maxSide := range []int{0, 64, 500} {
		fs := afero.NewMemMapFs()
		s := New(fs, root, "test", plenty)
		body := encodeTest(t, "png", testImage(64, 32))
		rel, err := s.SaveImage("snes/1", "boxart", maxSide, serve(body))
		require.NoError(t, err)
		got, err := afero.ReadFile(fs, filepath.Join(root, filepath.FromSlash(rel)))
		require.NoError(t, err)
		assert.Equal(t, body, got, "maxSide %d", maxSide)
	}
}

func TestSaveImageLeavesGIFAlone(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	s := New(fs, root, "test", plenty)
	body := encodeTest(t, "gif", testImage(200, 200))
	rel, err := s.SaveImage("snes/1", "boxart", 50, serve(body))
	require.NoError(t, err)
	got, err := afero.ReadFile(fs, filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	assert.Equal(t, body, got)
}

// hugePNG is a valid PNG header declaring a frame past maxShrinkPixels with a
// single tiny data chunk: decoding it would allocate the whole frame.
func hugePNG() []byte {
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(data))) //nolint:gosec // test data
		buf.WriteString(kind)
		buf.Write(data)
		crc := crc32.NewIEEE()
		_, _ = crc.Write([]byte(kind))
		_, _ = crc.Write(data)
		_ = binary.Write(&buf, binary.BigEndian, crc.Sum32())
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 20000)
	binary.BigEndian.PutUint32(ihdr[4:], 20000)
	ihdr[8], ihdr[9] = 8, 6
	chunk("IHDR", ihdr)
	chunk("IDAT", make([]byte, 64))
	chunk("IEND", nil)
	return buf.Bytes()
}

func TestSaveImageRejectsOversizedAndBrokenFrames(t *testing.T) {
	t.Parallel()
	for name, body := range map[string][]byte{"huge": hugePNG(), "broken": pngBody} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			s := New(fs, root, "test", plenty)
			_, err := s.SaveImage("snes/1", "boxart", 100, serve(body))
			require.ErrorIs(t, err, ErrBadMedia)
			entries, err := afero.ReadDir(fs, filepath.Join(root, "snes", "1"))
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

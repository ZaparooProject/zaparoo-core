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
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"

	"github.com/KarpelesLab/gowebp"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/wuffspng"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// maxShrinkBytes bounds the file read for scaling down.
const maxShrinkBytes = 32 << 20

// maxShrinkPixels bounds the frame an image may declare. Decoders allocate
// the whole frame from the header, so a small file declaring a huge frame
// could otherwise take hundreds of megabytes.
const maxShrinkPixels = 4096 * 4096

const (
	shrinkJPEGQuality = 90
	shrinkWebPQuality = 90
)

// imageCodec decodes and encodes one image format.
type imageCodec struct {
	config func(io.Reader) (image.Config, error)
	decode func([]byte) (image.Image, error)
	encode func(io.Writer, image.Image) error
}

var imageCodecs = map[string]imageCodec{
	"image/jpeg": {
		config: jpeg.DecodeConfig,
		decode: func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) },
		encode: func(w io.Writer, img image.Image) error {
			return jpeg.Encode(w, img, &jpeg.Options{Quality: shrinkJPEGQuality})
		},
	},
	"image/png": {
		config: png.DecodeConfig,
		decode: func(b []byte) (image.Image, error) {
			// Wuffs is several times faster on ARM; anything it refuses still
			// gets image/png's verdict.
			if img, err := wuffspng.Decode(b); err == nil {
				return img, nil
			}
			return png.Decode(bytes.NewReader(b))
		},
		encode: png.Encode,
	},
	"image/webp": {
		config: webp.DecodeConfig,
		decode: func(b []byte) (image.Image, error) { return webp.Decode(bytes.NewReader(b)) },
		encode: func(w io.Writer, img image.Image) error {
			return gowebp.Encode(w, img, &gowebp.Options{Lossy: true, Quality: shrinkWebPQuality})
		},
	},
}

// shrinkFile scales the image at p down to fit maxSide, keeping its format.
// An image that already fits, or a format that cannot be scaled (GIF), is
// left alone. An image too large to decode safely is ErrBadMedia.
func shrinkFile(fs afero.Fs, p, mime string, maxSide int) error {
	codec, ok := imageCodecs[mime]
	if !ok {
		return nil
	}
	data, err := readLimited(fs, p, maxShrinkBytes)
	if err != nil {
		return err
	}
	cfg, err := codec.config(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: unreadable image header", ErrBadMedia)
	}
	if cfg.Width <= maxSide && cfg.Height <= maxSide {
		return nil
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxShrinkPixels {
		return fmt.Errorf("%w: image is %dx%d", ErrBadMedia, cfg.Width, cfg.Height)
	}
	src, err := codec.decode(data)
	if err != nil {
		return fmt.Errorf("%w: undecodable image", ErrBadMedia)
	}
	b := src.Bounds()
	scale := float64(maxSide) / float64(max(b.Dx(), b.Dy()))
	w := max(int(math.Round(float64(b.Dx())*scale)), 1)
	h := max(int(math.Round(float64(b.Dy())*scale)), 1)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var out bytes.Buffer
	if err := codec.encode(&out, dst); err != nil {
		return fmt.Errorf("encode scaled image: %w", err)
	}
	if err := afero.WriteFile(fs, p, out.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write scaled image: %w", err)
	}
	log.Debug().Int("width", b.Dx()).Int("height", b.Dy()).Int("maxSide", maxSide).
		Msg("scraper: scaled image down")
	return nil
}

func readLimited(fs afero.Fs, p string, limit int64) ([]byte, error) {
	f, err := fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	if int64(len(data)) > limit {
		return nil, errors.Join(ErrBadMedia, errors.New("image file too large to scale"))
	}
	return data, nil
}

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

package zapdisplay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// coverAssetID derives a stable, device-legal identifier for a cover.
//
// The checksum is part of the ID so that re-scraped artwork for the same media
// produces a different ID and is uploaded rather than silently re-selected. It is
// taken over the source image, so the full cover and the small one made from the
// same artwork share an ID and the device can tell they are one game.
func coverAssetID(systemID, path string, art []byte) string {
	digest := sha256.Sum256([]byte(systemID + "\x00" + path))
	id := fmt.Sprintf("c%s-%08x", hex.EncodeToString(digest[:6]), crc32.ChecksumIEEE(art))
	if len(id) > 47 {
		id = id[:47]
	}
	return id
}

// fitCover scales a source image's dimensions into the display's artwork box.
//
// Height is filled first, because the panel is short and wide and vertical
// space is what artwork is starved of. Anything that would then be too wide for
// the device's detail column is scaled down rather than cropped: the aspect the
// artwork was drawn at is the thing worth preserving, and the device lays out
// around whatever it is sent.
func fitCover(width, height int) (fittedWidth, fittedHeight int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	scaledW := (coverMaxHeight*width + height/2) / height
	if scaledW < 1 {
		scaledW = 1
	}
	if scaledW <= coverMaxWidth {
		return scaledW, coverMaxHeight
	}
	scaledH := (coverMaxWidth*height + width/2) / width
	if scaledH < 1 {
		scaledH = 1
	}
	return coverMaxWidth, scaledH
}

const (
	mimeRGB565 = "image/rgb565"
	mimeJPEG   = "image/jpeg"

	// jpegQuality is high enough that the panel's 16-bit color hides the loss.
	jpegQuality = 90
)

// encodedCover is artwork ready for the device: what is sent, its type, and the
// size it unpacks to. The size travels with the data because artwork is not a
// fixed slot, so ASSET_USE has to restate it.
type encodedCover struct {
	mime   string
	data   []byte
	width  int
	height int
}

// encodeCover scales artwork to the size the device shows it at and converts it to
// what gets sent, along with that size: a JPEG for a device that can unpack one, or
// the little-endian RGB565 pixels it renders.
//
// The device is told the size rather than assuming one, so box art keeps its
// own aspect: portrait for most console art, landscape for the roughly 4:3
// covers several systems use, and wider still for a marquee or a screenshot.
func encodeCover(data []byte, contentType string, asJPEG bool) (encodedCover, error) {
	src, err := decodeImage(data, contentType)
	if err != nil {
		return encodedCover{}, err
	}

	width, height := fitCover(src.Bounds().Dx(), src.Bounds().Dy())
	if width == 0 || height == 0 {
		return encodedCover{}, fmt.Errorf("cover has no pixels: %dx%d", src.Bounds().Dx(), src.Bounds().Dy())
	}

	return packCover(src, src.Bounds(), width, height, asJPEG)
}

// encodeRecentCover makes the small cover the attract screen uses. It is cropped
// to the slot around its middle, as the device would do, so only the pixels that
// end up on the panel are sent.
func encodeRecentCover(data []byte, contentType string, asJPEG bool) (encodedCover, error) {
	src, err := decodeImage(data, contentType)
	if err != nil {
		return encodedCover{}, err
	}
	crop := centerCrop(src.Bounds(), recentWidth, recentHeight)
	if crop.Empty() {
		return encodedCover{}, fmt.Errorf("cover has no pixels: %v", src.Bounds())
	}
	return packCover(src, crop, recentWidth, recentHeight, asJPEG)
}

// centerCrop returns the largest part of bounds with the aspect of width by
// height, taken from the middle.
func centerCrop(bounds image.Rectangle, width, height int) image.Rectangle {
	cropW, cropH := bounds.Dx(), bounds.Dy()
	if cropW*height > cropH*width {
		cropW = cropH * width / height
	} else {
		cropH = cropW * height / width
	}
	left := bounds.Min.X + (bounds.Dx()-cropW)/2
	top := bounds.Min.Y + (bounds.Dy()-cropH)/2
	return image.Rect(left, top, left+cropW, top+cropH)
}

// packCover scales part of an image to width by height and packs it for sending.
//
// A JPEG is about a sixth of the size of the pixels, which decides how long a cover
// takes to appear: MiSTer's USB host sends the display about 70 KB a second, so the
// pixels alone take up to four seconds.
func packCover(src image.Image, part image.Rectangle, width, height int, asJPEG bool) (encodedCover, error) {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, part, draw.Src, nil)

	if asJPEG {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return encodedCover{}, fmt.Errorf("encode JPEG cover: %w", err)
		}
		return encodedCover{mime: mimeJPEG, data: out.Bytes(), width: width, height: height}, nil
	}

	out := make([]byte, 0, width*height*2)
	for y := range height {
		for x := range width {
			// RGBA() returns 16-bit premultiplied channels; the high byte is
			// the 8-bit value RGB565 is packed from. Masking to a byte before
			// each conversion keeps every step provably in range.
			r, g, b, _ := dst.At(x, y).RGBA()
			r8 := uint16((r >> 8) & 0xFF)
			g8 := uint16((g >> 8) & 0xFF)
			b8 := uint16((b >> 8) & 0xFF)
			pixel := (r8&0xF8)<<8 | (g8&0xFC)<<3 | b8>>3
			out = append(out, byte(pixel&0xFF), byte((pixel>>8)&0xFF))
		}
	}
	if len(out) != width*height*2 {
		return encodedCover{}, fmt.Errorf("encoded cover is %d bytes, expected %d", len(out), width*height*2)
	}
	return encodedCover{mime: mimeRGB565, data: out, width: width, height: height}, nil
}

// maxSourcePixels bounds what is decoded. Core hands over a thumbnail, but falls
// back to the original file when it cannot make one, and a small file can declare a
// frame that would use up a MiSTer's memory.
const maxSourcePixels = 2048 * 2048

// imageFormat is one way artwork is stored.
type imageFormat struct {
	matches func([]byte) bool
	config  func(io.Reader) (image.Config, error)
	decode  func(io.Reader) (image.Image, error)
	name    string
}

var imageFormats = []imageFormat{
	{
		name:    "PNG",
		matches: func(data []byte) bool { return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) },
		config:  png.DecodeConfig,
		decode:  png.Decode,
	},
	{
		name:    "JPEG",
		matches: func(data []byte) bool { return bytes.HasPrefix(data, []byte{0xff, 0xd8}) },
		config:  jpeg.DecodeConfig,
		decode:  jpeg.Decode,
	},
	{
		name: "WebP",
		matches: func(data []byte) bool {
			return len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
		},
		config: webp.DecodeConfig,
		decode: webp.Decode,
	},
}

// decodeImage decodes the formats Core's artwork pipeline can produce. It goes by
// what the data is rather than by contentType, because a scraped file's recorded
// type is not always right.
func decodeImage(data []byte, contentType string) (image.Image, error) {
	for i := range imageFormats {
		format := &imageFormats[i]
		if !format.matches(data) {
			continue
		}
		cfg, err := format.config(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("read %s cover size: %w", format.name, err)
		}
		if int64(cfg.Width)*int64(cfg.Height) > maxSourcePixels {
			return nil, fmt.Errorf("%s cover is too large: %dx%d", format.name, cfg.Width, cfg.Height)
		}
		img, err := format.decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("decode %s cover: %w", format.name, err)
		}
		return img, nil
	}
	return nil, fmt.Errorf("unsupported cover image type %q", contentType)
}

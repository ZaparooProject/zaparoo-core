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

package methods

import (
	"image"
	"slices"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

const (
	// decodedFrameTTL is how long a decoded cover is kept for the next size
	// of the same cover. A client asks for its sizes back to back.
	decodedFrameTTL = 10 * time.Second
	// decodedFrameMaxBytes and decodedFramesMaxBytes bound one frame and all
	// of them. Typical scraped box art decodes to a few hundred kilobytes.
	decodedFrameMaxBytes  = 4 << 20
	decodedFramesMaxBytes = 8 << 20
)

// decodedFrames keeps the last few decoded cover images for a moment. The
// MiSTer frontend asks for a 32 px colour preview of every cover and then
// the grid size, and each used to decode the original again: about 90 ms of
// a MiSTer's single free core for every cover on a new screen, doubled.
var decodedFrames = &decodedFrameMemo{}

type decodedFrame struct {
	expires time.Time
	img     image.Image
	key     string
	bytes   int
}

type decodedFrameMemo struct {
	now    func() time.Time
	frames []decodedFrame // most recent last
	bytes  int
	mu     syncutil.Mutex
}

func (m *decodedFrameMemo) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// get returns the decoded image for a source key when it is still held. The
// image is shared and must not be modified.
func (m *decodedFrameMemo) get(key string) (image.Image, bool) {
	if key == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	for i := range m.frames {
		if m.frames[i].key == key {
			return m.frames[i].img, true
		}
	}
	return nil, false
}

func (m *decodedFrameMemo) put(key string, img image.Image) {
	size := decodedImageBytes(img)
	if key == "" || size <= 0 || size > decodedFrameMaxBytes {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	for i := range m.frames {
		if m.frames[i].key == key {
			return
		}
	}
	for m.bytes+size > decodedFramesMaxBytes && len(m.frames) > 0 {
		m.bytes -= m.frames[0].bytes
		// Delete clears the vacated slot, so the evicted image is not kept
		// alive by the backing array.
		m.frames = slices.Delete(m.frames, 0, 1)
	}
	m.frames = append(m.frames, decodedFrame{key: key, img: img, bytes: size, expires: m.clock().Add(decodedFrameTTL)})
	m.bytes += size
}

func (m *decodedFrameMemo) expireLocked() {
	now := m.clock()
	n := 0
	for _, f := range m.frames {
		if now.Before(f.expires) {
			m.frames[n] = f
			n++
		} else {
			m.bytes -= f.bytes
		}
	}
	clear(m.frames[n:])
	m.frames = m.frames[:n]
}

func (m *decodedFrameMemo) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frames = nil
	m.bytes = 0
}

// decodedImageBytes estimates the memory a decoded image holds.
func decodedImageBytes(img image.Image) int {
	switch v := img.(type) {
	case *image.YCbCr:
		return len(v.Y) + len(v.Cb) + len(v.Cr)
	case *image.RGBA:
		return len(v.Pix)
	case *image.NRGBA:
		return len(v.Pix)
	case *image.Gray:
		return len(v.Pix)
	case *image.Paletted:
		return len(v.Pix) + len(v.Palette)*4
	default:
		b := img.Bounds()
		return b.Dx() * b.Dy() * 4
	}
}

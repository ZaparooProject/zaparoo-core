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
	"bytes"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodedFrameMemo_ExpiresAndBounds(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	m := &decodedFrameMemo{now: func() time.Time { return now }}
	small := image.NewRGBA(image.Rect(0, 0, 100, 100)) // 40 KB

	m.put("a", small)
	got, ok := m.get("a")
	require.True(t, ok)
	assert.Same(t, small, got)
	_, ok = m.get("")
	assert.False(t, ok, "an image with no source key is never held")

	now = now.Add(decodedFrameTTL)
	_, ok = m.get("a")
	assert.False(t, ok, "a frame is dropped once its time is up")
	assert.Zero(t, m.bytes)

	huge := image.NewRGBA(image.Rect(0, 0, 1100, 1000)) // 4.4 MB
	m.put("huge", huge)
	_, ok = m.get("huge")
	assert.False(t, ok, "a frame over the per-frame limit is not held")

	big := image.NewRGBA(image.Rect(0, 0, 1000, 1000)) // 4 MB each
	m.put("b1", big)
	m.put("b2", big)
	m.put("b3", big)
	_, ok = m.get("b1")
	assert.False(t, ok, "the oldest frame makes room")
	_, ok = m.get("b3")
	assert.True(t, ok)
	assert.LessOrEqual(t, m.bytes, decodedFramesMaxBytes)
}

// The second size of a cover reuses the frame the first decoded, and gives
// the same thumbnail a fresh decode would.
func TestResizeSourceImage_ReusesDecodedFrame(t *testing.T) {
	decodedFrames.clear()
	t.Cleanup(decodedFrames.clear)
	img := image.NewRGBA(image.Rect(0, 0, 300, 400))
	for y := range 400 {
		for x := range 300 {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0x40, A: 0xff}) //nolint:gosec // test pattern
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))

	_, _, color32 := resizeSourceImage("f:key", buf.Bytes(), "image/png", 32)
	_, held := decodedFrames.get("f:key")
	require.True(t, held)

	reused, reusedType, color128 := resizeSourceImage("f:key", buf.Bytes(), "image/png", 128)
	decodedFrames.clear()
	fresh, freshType, _ := resizeSourceImage("", buf.Bytes(), "image/png", 128)
	assert.Equal(t, freshType, reusedType)
	assert.Equal(t, fresh, reused)
	require.NotNil(t, color32)
	require.NotNil(t, color128)
}

// An evicted frame is not kept alive by the memo: once evicted, its image can
// be collected.
func TestDecodedFrameMemo_EvictionReleasesFrame(t *testing.T) {
	t.Parallel()
	m := &decodedFrameMemo{}
	collected := make(chan struct{})
	func() {
		first := image.NewRGBA(image.Rect(0, 0, 1000, 1000)) // 4 MB each
		runtime.SetFinalizer(first, func(*image.RGBA) { close(collected) })
		m.put("b1", first)
	}()
	m.put("b2", image.NewRGBA(image.Rect(0, 0, 1000, 1000)))
	m.put("b3", image.NewRGBA(image.Rect(0, 0, 1000, 1000)))
	_, held := m.get("b1")
	require.False(t, held, "b1 was evicted")

	require.Eventually(t, func() bool {
		runtime.GC()
		select {
		case <-collected:
			return true
		default:
			return false
		}
	}, 5*time.Second, 10*time.Millisecond, "the evicted image is still referenced")
	runtime.KeepAlive(m)
}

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

package audio

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockReadCloser struct {
	reader    io.Reader
	closeErr  error
	readErr   error
	readCount int
	closed    bool
}

func (m *mockReadCloser) Read(p []byte) (n int, err error) {
	m.readCount++
	if m.readErr != nil {
		return 0, m.readErr
	}
	n, err = m.reader.Read(p)
	//nolint:wrapcheck // Mock pass-through in test code doesn't need error wrapping
	return n, err
}

func (m *mockReadCloser) Close() error {
	m.closed = true
	return m.closeErr
}

func validWAVHeader() []byte {
	// Minimal valid 44-byte WAV: RIFF header + fmt chunk + empty data chunk
	wav := []byte{
		// RIFF header
		'R', 'I', 'F', 'F',
		36, 0, 0, 0, // File size - 8
		'W', 'A', 'V', 'E',
		// fmt chunk
		'f', 'm', 't', ' ',
		16, 0, 0, 0, // fmt chunk size
		1, 0, // Audio format (PCM)
		1, 0, // Number of channels (mono)
		0x44, 0xAC, 0, 0, // Sample rate (44100)
		0x88, 0x58, 0x01, 0, // Byte rate
		2, 0, // Block align
		16, 0, // Bits per sample
		// data chunk
		'd', 'a', 't', 'a',
		0, 0, 0, 0, // Data size (empty)
	}
	return wav
}

func TestDetectAudioFormat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		expect string
		data   []byte
	}{
		{name: "wav riff", data: []byte("RIFF...."), expect: "wav"},
		{name: "ogg", data: []byte("OggS...."), expect: "ogg"},
		{name: "flac", data: []byte("fLaC...."), expect: "flac"},
		{name: "mp3 id3", data: []byte("ID3....."), expect: "mp3"},
		{name: "mp3 sync header", data: []byte{0xFF, 0xE0}, expect: "mp3"},
		{name: "mp3 sync header variant", data: []byte{0xFF, 0xFF}, expect: "mp3"},
		{name: "unknown", data: []byte("????...."), expect: ""},
		{name: "empty", data: []byte{}, expect: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expect, detectAudioFormat(tt.data))
		})
	}
}

func TestDecodeBytesByMagic_UnknownFormat(t *testing.T) {
	t.Parallel()
	_, err := decodeBytesByMagic([]byte("????not audio"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported audio format")
}

func TestDecodeBytesByExt_UnsupportedExtension(t *testing.T) {
	t.Parallel()
	_, err := decodeBytesByExt([]byte("data"), ".aac")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported audio format")
}

func TestPlayWAV(t *testing.T) {
	t.Parallel()

	tests := []struct {
		setupMock func() io.ReadCloser
		checkMock func(t *testing.T, mock *mockReadCloser)
		name      string
		wantErr   bool
	}{
		{
			name: "valid WAV data",
			setupMock: func() io.ReadCloser {
				return &mockReadCloser{
					reader: bytes.NewReader(validWAVHeader()),
				}
			},
			wantErr:   false,
			checkMock: nil,
		},
		{
			name: "invalid WAV data",
			setupMock: func() io.ReadCloser {
				return &mockReadCloser{
					reader: bytes.NewReader([]byte("not a wav file")),
				}
			},
			wantErr: true,
			checkMock: func(t *testing.T, mock *mockReadCloser) {
				assert.True(t, mock.closed, "reader should be closed on error")
			},
		},
		{
			name: "empty data",
			setupMock: func() io.ReadCloser {
				return &mockReadCloser{
					reader: bytes.NewReader([]byte{}),
				}
			},
			wantErr: true,
			checkMock: func(t *testing.T, mock *mockReadCloser) {
				assert.True(t, mock.closed, "reader should be closed on error")
			},
		},
		{
			name: "close error is handled gracefully",
			setupMock: func() io.ReadCloser {
				return &mockReadCloser{
					reader:   bytes.NewReader([]byte("invalid")),
					closeErr: errors.New("close error"),
				}
			},
			wantErr: true,
			checkMock: func(t *testing.T, mock *mockReadCloser) {
				assert.True(t, mock.closed, "close should be attempted")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewMalgoPlayer()
			//nolint:forcetypeassert,revive // Test code with known mock type
			mock := tt.setupMock().(*mockReadCloser)
			err := p.playWAV(mock)

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if tt.checkMock != nil {
				tt.checkMock(t, mock)
			}
		})
	}
}

func TestPlayBytes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		data    []byte
		wantErr bool
	}{
		{
			name:    "valid WAV bytes",
			data:    validWAVHeader(),
			wantErr: false,
		},
		{
			name:    "invalid WAV bytes",
			data:    []byte("not a wav file"),
			wantErr: true,
		},
		{
			name:    "empty bytes",
			data:    []byte{},
			wantErr: true,
		},
		{
			name:    "nil bytes",
			data:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewMalgoPlayer()
			err := p.PlayBytes(tt.data)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPlayFile_WAV(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	validWAVPath := filepath.Join(tmpDir, "valid.wav")
	err := os.WriteFile(validWAVPath, validWAVHeader(), 0o600)
	require.NoError(t, err)

	invalidWAVPath := filepath.Join(tmpDir, "invalid.wav")
	err = os.WriteFile(invalidWAVPath, []byte("not a wav file"), 0o600)
	require.NoError(t, err)

	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{
			name:    "valid WAV file",
			path:    validWAVPath,
			wantErr: false,
		},
		{
			name:    "invalid WAV file",
			path:    invalidWAVPath,
			wantErr: true,
		},
		{
			name:    "non-existent file",
			path:    filepath.Join(tmpDir, "nonexistent.wav"),
			wantErr: true,
		},
		{
			name:    "empty path",
			path:    "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewMalgoPlayer()
			err := p.PlayFile(tt.path)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPlayWAV_CancellationBehavior(t *testing.T) {
	t.Parallel()

	p := NewMalgoPlayer()

	p.playbackMu.Lock()
	initialGen := p.playbackGen
	p.playbackMu.Unlock()

	// Play first sound
	mock1 := &mockReadCloser{
		reader: bytes.NewReader(validWAVHeader()),
	}
	err := p.playWAV(mock1)
	require.NoError(t, err)

	p.playbackMu.Lock()
	gen1 := p.playbackGen
	p.playbackMu.Unlock()
	assert.Greater(t, gen1, initialGen, "first playback should increment generation")

	// Play second sound (should cancel first)
	mock2 := &mockReadCloser{
		reader: bytes.NewReader(validWAVHeader()),
	}
	err = p.playWAV(mock2)
	require.NoError(t, err)

	p.playbackMu.Lock()
	gen2 := p.playbackGen
	p.playbackMu.Unlock()
	assert.Greater(t, gen2, gen1, "second playback should increment generation")
}

func TestPlayBytes_CancellationBehavior(t *testing.T) {
	t.Parallel()

	p := NewMalgoPlayer()

	p.playbackMu.Lock()
	initialGen := p.playbackGen
	p.playbackMu.Unlock()

	err := p.PlayBytes(validWAVHeader())
	require.NoError(t, err)

	p.playbackMu.Lock()
	gen1 := p.playbackGen
	p.playbackMu.Unlock()
	assert.Greater(t, gen1, initialGen, "first playback should increment generation")

	err = p.PlayBytes(validWAVHeader())
	require.NoError(t, err)

	p.playbackMu.Lock()
	gen2 := p.playbackGen
	p.playbackMu.Unlock()
	assert.Greater(t, gen2, gen1, "second playback should increment generation")
}

func TestPlayFile_UnsupportedFormat(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	unsupportedPath := filepath.Join(tmpDir, "audio.aac")
	err := os.WriteFile(unsupportedPath, []byte("fake audio"), 0o600)
	require.NoError(t, err)

	p := NewMalgoPlayer()
	err = p.PlayFile(unsupportedPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported audio format")
}

func TestPCMCache_HitAndMiss(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	wavPath := filepath.Join(tmpDir, "test.wav")
	err := os.WriteFile(wavPath, validWAVHeader(), 0o600)
	require.NoError(t, err)

	p := NewMalgoPlayer()

	// First call: cache miss, decodes from disk.
	samples1, err := p.loadPCMFromFile(wavPath)
	require.NoError(t, err)

	// Verify it's cached.
	p.pcmCacheMu.RLock()
	cached, ok := p.pcmCache[wavPath]
	p.pcmCacheMu.RUnlock()
	assert.True(t, ok, "file should be in PCM cache after first load")
	assert.Equal(t, samples1, cached, "cached samples should match returned samples")

	// Delete the file — second call should still succeed from cache and
	// return the same underlying slice (no re-decode happens).
	require.NoError(t, os.Remove(wavPath))

	samples2, err := p.loadPCMFromFile(wavPath)
	require.NoError(t, err)
	require.Len(t, samples2, len(samples1))
	if len(samples1) > 0 {
		assert.Equal(t, samples1[0], samples2[0], "cached samples should match original")
	}
}

func TestPCMCache_BytesCachedByContent(t *testing.T) {
	t.Parallel()

	p := NewMalgoPlayer()

	// First decode populates the cache; second returns the cached samples.
	samples1, err := p.loadPCMFromBytes(validWAVHeader())
	require.NoError(t, err)
	samples2, err := p.loadPCMFromBytes(validWAVHeader())
	require.NoError(t, err)
	assert.Equal(t, samples1, samples2)

	p.pcmCacheMu.RLock()
	entries := len(p.pcmCache)
	p.pcmCacheMu.RUnlock()
	assert.Equal(t, 1, entries, "identical bytes must share one cache entry")

	// Different content gets its own entry.
	_, err = p.loadPCMFromBytes(wavWithSamples(100))
	require.NoError(t, err)

	p.pcmCacheMu.RLock()
	entries = len(p.pcmCache)
	p.pcmCacheMu.RUnlock()
	assert.Equal(t, 2, entries)

	// Decode errors are not cached.
	_, err = p.loadPCMFromBytes([]byte("not audio"))
	require.Error(t, err)

	p.pcmCacheMu.RLock()
	entries = len(p.pcmCache)
	p.pcmCacheMu.RUnlock()
	assert.Equal(t, 2, entries)
}

func TestPCMCache_Clear(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	wavPath := filepath.Join(tmpDir, "test.wav")
	err := os.WriteFile(wavPath, validWAVHeader(), 0o600)
	require.NoError(t, err)

	p := NewMalgoPlayer()

	// Populate cache.
	_, err = p.loadPCMFromFile(wavPath)
	require.NoError(t, err)

	// Clear cache.
	p.ClearFileCache()

	p.pcmCacheMu.RLock()
	assert.Empty(t, p.pcmCache, "cache should be empty after clear")
	p.pcmCacheMu.RUnlock()

	// Next read should hit disk again (file still exists).
	_, err = p.loadPCMFromFile(wavPath)
	require.NoError(t, err)

	p.pcmCacheMu.RLock()
	_, repopulated := p.pcmCache[wavPath]
	p.pcmCacheMu.RUnlock()
	assert.True(t, repopulated, "cache should be repopulated after re-read")
}

func TestPCMCache_NonExistentFile(t *testing.T) {
	t.Parallel()

	p := NewMalgoPlayer()

	_, err := p.loadPCMFromFile("/nonexistent/path.wav")
	require.Error(t, err)

	// Should not cache failed reads.
	p.pcmCacheMu.RLock()
	assert.Empty(t, p.pcmCache)
	p.pcmCacheMu.RUnlock()
}

func TestPCMCache_ConcurrentAccess(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	wavPath := filepath.Join(tmpDir, "test.wav")
	err := os.WriteFile(wavPath, validWAVHeader(), 0o600)
	require.NoError(t, err)

	p := NewMalgoPlayer()

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, loadErr := p.loadPCMFromFile(wavPath)
			assert.NoError(t, loadErr)
		}()
	}
	wg.Wait()

	p.pcmCacheMu.RLock()
	_, ok := p.pcmCache[wavPath]
	p.pcmCacheMu.RUnlock()
	assert.True(t, ok, "concurrent loads should populate cache exactly once")
}

func TestOneshotSource_MixAddAddsWithVolumeAndDrains(t *testing.T) {
	t.Parallel()

	s := &oneshotSource{
		samples: [][2]float32{{1, -1}, {0.5, 0.25}},
		volume:  0.5,
	}
	buf := [][2]float64{{0.25, 0.25}, {}, {9, 9}}

	n, drained := s.mixAdd(buf, 1)
	require.Equal(t, 1, n)
	assert.False(t, drained)
	assert.InDelta(t, 0.75, buf[0][0], 1e-9)
	assert.InDelta(t, -0.25, buf[0][1], 1e-9)

	n, drained = s.mixAdd(buf[1:], 2)
	require.Equal(t, 1, n)
	assert.True(t, drained)
	assert.InDelta(t, 0.25, buf[1][0], 1e-9)
	assert.InDelta(t, 0.125, buf[1][1], 1e-9)
	assert.Equal(t, [2]float64{9, 9}, buf[2], "mixAdd must not write beyond available samples")
}

func TestOneshotSource_CancelAndDrainCallback(t *testing.T) {
	t.Parallel()

	s := &oneshotSource{samples: [][2]float32{{1, 1}}, volume: 1}
	s.cancel()
	n, drained := s.mixAdd(make([][2]float64, 1), 1)
	assert.Equal(t, 0, n)
	assert.True(t, drained)

	// No callback: no panic.
	s.onDrained()

	called := false
	s.onDrain = func() { called = true }
	s.onDrained()
	assert.True(t, called)
}

func TestCompactPCMKeepsSamplesInExactSizedFloat32(t *testing.T) {
	t.Parallel()

	in := make([][2]float64, 3, 8)
	in[0] = [2]float64{1, -1}
	in[1] = [2]float64{0.123456789, -0.5}
	in[2] = [2]float64{1.25, 0} // resampler overshoot past full scale is kept

	out := compactPCM(in)
	require.Len(t, out, 3)
	assert.Equal(t, 3, cap(out), "no append slack is kept")
	for i := range in {
		for ch := range 2 {
			assert.InDelta(t, in[i][ch], float64(out[i][ch]), 1e-7)
		}
	}
}

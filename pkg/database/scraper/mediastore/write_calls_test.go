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
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingFs counts the write calls made to the files it opens. Its files
// also copy like *os.File does, a small buffer at a time, when handed a
// reader.
type countingFs struct {
	afero.Fs
	writes *atomic.Int64
}

func (f countingFs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	file, err := f.Fs.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err //nolint:wrapcheck // test double
	}
	return countingFile{File: file, writes: f.writes}, nil
}

type countingFile struct {
	afero.File
	writes *atomic.Int64
}

func (f countingFile) Write(p []byte) (int, error) {
	f.writes.Add(1)
	return f.File.Write(p) //nolint:wrapcheck // test double
}

func (f countingFile) ReadFrom(r io.Reader) (int64, error) {
	return io.CopyBuffer(struct{ io.Writer }{f}, r, make([]byte, 32<<10)) //nolint:wrapcheck // test double
}

// chunkReader hands out its data a network-sized piece at a time.
type chunkReader struct {
	data  []byte
	chunk int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data[:min(len(r.data), r.chunk, len(p))])
	r.data = r.data[n:]
	return n, nil
}

// A download that arrives in 16 KiB pieces reaches the file in buffer-sized
// writes, not one write per piece: on a sync-mounted card each write call is
// flushed before it returns.
func TestSaveWritesDownloadInFewCalls(t *testing.T) {
	t.Parallel()
	var writes atomic.Int64
	fs := countingFs{Fs: afero.NewMemMapFs(), writes: &writes}
	s := New(fs, root, "test", plenty)
	body := append(append([]byte(nil), pngBody...), bytes.Repeat([]byte{7}, 600<<10)...)
	fetch := func(w io.Writer) ([]byte, int64, error) {
		head := body[:512]
		if _, err := w.Write(head); err != nil {
			return nil, 0, err //nolint:wrapcheck // test double
		}
		rest, err := io.Copy(w, &chunkReader{data: body[512:], chunk: 16 << 10})
		return head, 512 + rest, err //nolint:wrapcheck // test double
	}

	rel, err := s.Save("snes/12", "boxart", Image, fetch)
	require.NoError(t, err)
	got, err := afero.ReadFile(fs, filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	assert.Equal(t, body, got)
	assert.Equal(t, int64((len(body)+writeBufferSize-1)/writeBufferSize), writes.Load())
}

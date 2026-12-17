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

package filehash

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
)

// BenchmarkHashFile_32MiB times the CRC32, MD5 and SHA-1 pass a downloading
// scraper makes over a ROM it has no stored hashes for, read from a file
// under TMPDIR.
func BenchmarkHashFile_32MiB(b *testing.B) {
	const size = 32 << 20
	p := filepath.Join(b.TempDir(), "game.bin")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 251)
	}
	require.NoError(b, os.WriteFile(p, data, 0o600))
	fs := afero.NewOsFs()
	target := Target{Size: size, open: func() (*Opened, error) {
		return &Opened{FS: fs, Path: p, Size: size}, nil
	}}
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		info := Info{Size: size}
		if err := hashFile(&target, &info); err != nil {
			b.Fatal(err)
		}
	}
}

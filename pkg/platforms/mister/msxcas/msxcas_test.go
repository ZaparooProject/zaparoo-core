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

package msxcas

import (
	"path/filepath"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tape(typeByte byte) []byte {
	img := append([]byte{}, header[:]...)
	for range typeBytes {
		img = append(img, typeByte)
	}
	return append(img, []byte("GAME  ")...)
}

func TestReadKind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		errIs error
		name  string
		data  []byte
		want  Kind
	}{
		{name: "tokenized basic", data: tape(0xD3), want: TokenizedBASIC},
		{name: "ascii basic", data: tape(0xEA), want: ASCIIBASIC},
		{name: "binary", data: tape(0xD0), want: Binary},
		{
			name:  "mixed type bytes",
			data:  append(tape(0xD0)[:len(header)+9], 0xD3),
			errIs: ErrUnknownFormat,
		},
		{name: "zero type bytes", data: tape(0x00), errIs: ErrUnknownFormat},
		{
			name:  "wrong header",
			data:  append([]byte{0x00}, tape(0xD3)[1:]...),
			errIs: ErrUnknownFormat,
		},
		{name: "short file", data: []byte{1, 2, 3, 4, 5}, errIs: ErrUnknownFormat},
		{name: "empty file", data: nil, errIs: ErrUnknownFormat},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			p := filepath.Join("t", "x.cas")
			require.NoError(t, afero.WriteFile(fs, p, tt.data, 0o644))

			got, err := ReadKind(fs, p)
			if tt.errIs != nil {
				require.ErrorIs(t, err, tt.errIs)
				assert.Zero(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReadKind_MissingFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()

	_, err := ReadKind(fs, filepath.Join("t", "missing.cas"))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUnknownFormat)
}

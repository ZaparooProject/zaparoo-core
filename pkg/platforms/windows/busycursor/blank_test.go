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

package busycursor

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMonoBlank(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		mask []byte
		want bool
	}{
		{"all transparent", []byte{0xFF, 0xFF, 0x00, 0x00}, true},
		{"one AND bit cleared", []byte{0xFE, 0xFF, 0x00, 0x00}, false},
		{"one XOR bit set", []byte{0xFF, 0xFF, 0x00, 0x01}, false},
		{"odd length", []byte{0xFF, 0xFF, 0x00}, false},
		{"empty", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, monoBlank(tt.mask))
		})
	}
}

func TestColorBlank(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		bgra []byte
		mask []byte
		want bool
	}{
		{
			name: "all alpha zero",
			bgra: []byte{0, 0, 0, 0, 0, 0, 0, 0},
			mask: nil,
			want: true,
		},
		{
			name: "one alpha non-zero",
			bgra: []byte{0, 0, 0, 0, 0, 0, 0, 0x80},
			mask: nil,
			want: false,
		},
		{
			name: "no alpha, mask set, BGR zero",
			bgra: []byte{0, 0, 0, 0, 0, 0, 0, 0},
			mask: []byte{0xFF, 0xFF},
			want: true,
		},
		{
			name: "no alpha, mask cleared",
			bgra: []byte{0, 0, 0, 0, 0, 0, 0, 0},
			mask: []byte{0x00, 0xFF},
			want: false,
		},
		{
			name: "empty",
			bgra: nil,
			mask: nil,
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, colorBlank(tt.bgra, tt.mask))
		})
	}
}

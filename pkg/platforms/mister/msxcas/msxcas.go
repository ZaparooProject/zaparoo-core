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

// Package msxcas reads the first file header from MSX cassette images.
package msxcas

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/afero"
)

// A CAS file starts with an 8-byte header, then 10 identical file-type bytes,
// then a 6-byte name. The file-type bytes say what the first file holds:
// 0xD3 is tokenized BASIC, 0xEA is ASCII BASIC and 0xD0 is binary.
var header = [8]byte{0x1F, 0xA6, 0xDE, 0xBA, 0xCC, 0x13, 0x7D, 0x74}

const typeBytes = 10

// ErrUnknownFormat is returned when the file is not an MSX CAS tape of a known kind.
var ErrUnknownFormat = errors.New("not an MSX CAS tape of a known kind")

// Kind is what the first file on an MSX tape holds, which decides the
// BASIC command that loads it.
type Kind int

const (
	TokenizedBASIC Kind = iota + 1 // CLOAD, then RUN
	ASCIIBASIC                     // RUN"CAS:"
	Binary                         // BLOAD"CAS:",R
)

// ReadKind classifies the tape image at path by its first file header.
func ReadKind(fs afero.Fs, path string) (Kind, error) {
	f, err := fs.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	var buf [len(header) + typeBytes]byte
	if _, err := io.ReadFull(f, buf[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return 0, ErrUnknownFormat
		}
		return 0, fmt.Errorf("read %s: %w", path, err)
	}

	if !bytes.Equal(buf[:len(header)], header[:]) {
		return 0, ErrUnknownFormat
	}
	t := buf[len(header)]
	for _, b := range buf[len(header) : len(header)+typeBytes] {
		if b != t {
			return 0, ErrUnknownFormat
		}
	}
	switch t {
	case 0xD3:
		return TokenizedBASIC, nil
	case 0xEA:
		return ASCIIBASIC, nil
	case 0xD0:
		return Binary, nil
	}
	return 0, ErrUnknownFormat
}

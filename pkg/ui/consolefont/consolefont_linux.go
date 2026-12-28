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

package consolefont

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"golang.org/x/sys/unix"
)

// Glyphs returns which characters the console font of terminal f can draw.
// It returns false when f is not a Linux text console, such as a terminal
// emulator, whose font is unknown.
func Glyphs(f *os.File) (i18n.CanDraw, bool) {
	set, err := unicodeMap(f.Fd())
	if err != nil {
		return nil, false
	}
	return func(r rune) bool {
		_, ok := set[r]
		return ok
	}, true
}

// DeviceGlyphs is Glyphs for the console device at path, such as /dev/tty7.
func DeviceGlyphs(path string) (i18n.CanDraw, bool) {
	f, err := openConsole(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	return Glyphs(f)
}

func errNotConsole(err error) error {
	return fmt.Errorf("not a Linux text console: %w", err)
}

// gioUnimap is the GIO_UNIMAP ioctl from linux/kd.h, which reads the console
// font's Unicode map.
const gioUnimap = 0x4B66

// unipair and unimapdesc mirror struct unipair and struct unimapdesc in
// linux/kd.h.
type unipair struct {
	unicode uint16
	fontpos uint16 //nolint:unused // keeps the C layout
}

//nolint:govet // fieldalignment: the field order must match the C struct
type unimapdesc struct {
	count   uint16
	entries *unipair
}

// unicodeMap returns the characters the font of console fd maps to a glyph.
func unicodeMap(fd uintptr) (map[rune]struct{}, error) {
	// The first call asks for the size: the kernel sets count to the number
	// of entries and fails with ENOMEM when the buffer is too small.
	var desc unimapdesc
	if err := ioctlUnimap(fd, &desc); err != nil && !errors.Is(err, unix.ENOMEM) {
		return nil, errNotConsole(err)
	}
	if desc.count == 0 {
		return nil, errNotConsole(errors.New("font has no Unicode map"))
	}

	entries := make([]unipair, desc.count)
	desc.entries = &entries[0]
	err := ioctlUnimap(fd, &desc)
	runtime.KeepAlive(entries)
	if err != nil {
		return nil, fmt.Errorf("read console Unicode map: %w", err)
	}

	set := make(map[rune]struct{}, desc.count)
	for _, entry := range entries[:min(int(desc.count), len(entries))] {
		set[rune(entry.unicode)] = struct{}{}
	}
	return set, nil
}

func ioctlUnimap(fd uintptr, desc *unimapdesc) error {
	//nolint:gosec // G103: GIO_UNIMAP takes a pointer to struct unimapdesc
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, gioUnimap, uintptr(unsafe.Pointer(desc)))
	if errno != 0 {
		return errno
	}
	return nil
}

func openConsole(path string) (*os.File, error) {
	//nolint:gosec // G304: path names a console device chosen by Core
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open console %s: %w", path, err)
	}
	return f, nil
}

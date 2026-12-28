//go:build windows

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

package helpers

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// ShellOpen hands target to the Windows shell the way a double-click does: a
// URL goes to its registered protocol handler and a file to its associated
// program. Nothing parses target as a command line, unlike "cmd /c start", so
// characters such as & | ^ < > in a URL or file name stay literal.
//
// dir is the working directory for the started program, or "" to inherit
// Core's. show is the SW_* value for the started program's window.
func ShellOpen(target, dir string, show int32) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return fmt.Errorf("encode shell verb: %w", err)
	}
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return fmt.Errorf("encode shell target: %w", err)
	}
	var cwd *uint16
	if dir != "" {
		cwd, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			return fmt.Errorf("encode working directory: %w", err)
		}
	}

	// Protocol handlers and shell extensions can be COM objects, so the
	// calling thread must have COM initialized for the call to be reliable.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE (1) means COM was already initialized on this thread; it still
	// needs a matching CoUninitialize.
	hr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if hr == nil || errors.Is(hr, syscall.Errno(1)) {
		defer windows.CoUninitialize()
	}

	if err := windows.ShellExecute(0, verb, file, nil, cwd, show); err != nil {
		return fmt.Errorf("shell open %q: %w", target, err)
	}
	return nil
}

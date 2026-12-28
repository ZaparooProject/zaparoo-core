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

package windows

import (
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"golang.org/x/sys/windows"
)

// openWithShell opens a URL, link or file through the Windows shell. Token
// text must never reach cmd.exe, which treats & | ^ < > as command syntax.
func (p *Platform) openWithShell(target, dir string, show int32) error {
	if p.shellOpen != nil {
		return p.shellOpen(target, dir, show)
	}
	return helpers.ShellOpen(target, dir, show) //nolint:wrapcheck // ShellOpen wraps its own errors
}

// scriptShowCmd keeps a batch file's console window hidden, as Core has always
// run them, and lets shortcuts and AutoIt/AutoHotkey scripts open their own
// windows normally.
func scriptShowCmd(path string) int32 {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd":
		return windows.SW_HIDE
	default:
		return windows.SW_SHOWNORMAL
	}
}

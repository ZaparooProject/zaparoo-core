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

//go:build !linux

package mediascanner

// direntTypesReportSymlinks reports whether readdir on the filesystem holding
// path fills in the symlink type for directory entries. Only Linux's FAT-family
// drivers are known to omit it, and only Linux is checked, so everywhere else
// keeps the dirent type and pays nothing.
func direntTypesReportSymlinks(_ string) bool {
	return true
}

// rootFilesystemTraits keeps the cautious answers off Linux: symlinks are
// possible and every stat is treated as able to hang.
func rootFilesystemTraits(_ string) (noSymlinks, local bool) {
	return false, false
}

//go:build linux || darwin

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

package daemon

import "golang.org/x/sys/unix"

// mountWritesSync reports whether dir is on a filesystem mounted sync, where
// every write call reaches the disk before it returns. A directory that
// cannot be checked is taken not to be.
func mountWritesSync(dir string) bool {
	return statfsWritesSync(unix.Statfs, dir)
}

func statfsWritesSync(statfs func(string, *unix.Statfs_t) error, dir string) bool {
	var st unix.Statfs_t
	if err := statfs(dir, &st); err != nil {
		return false
	}
	return st.Flags&syncMountFlag != 0
}

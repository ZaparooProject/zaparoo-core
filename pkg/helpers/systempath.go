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
	"path/filepath"
	"strings"
)

// CutSystemPath splits the <system>/<path> format at its first separator. The
// host's own separator counts as well as a forward slash, so a path typed with
// backslashes on Windows names the same file. Elsewhere a backslash is a
// filename character and only a forward slash splits. Either part may be
// empty; callers decide whether that is valid.
func CutSystemPath(path string) (systemPart, rest string, ok bool) {
	i := strings.IndexAny(path, "/"+string(filepath.Separator))
	if i < 0 {
		return "", "", false
	}
	return path[:i], path[i+1:], true
}

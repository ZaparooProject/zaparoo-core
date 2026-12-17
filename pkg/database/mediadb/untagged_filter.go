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

package mediadb

import (
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
)

// untaggedFilterSQL is the row predicate for an internal untagged filter: the
// media and its title carry no tag of the filter's type. A probe per row,
// because the opposite set (every media with a publisher, say) is most of the
// library, while the rows this runs over are a user's list or one folder.
func untaggedFilterSQL(f zapscript.TagFilter, mediaRef string) (clause string, args []any, ok bool) {
	if f.Type != filters.UntaggedFilterType {
		return "", nil, false
	}
	return "NOT " + candidateTagExistsSQL("TagTypes.Type = ?", mediaRef), []any{f.Value, f.Value}, true
}

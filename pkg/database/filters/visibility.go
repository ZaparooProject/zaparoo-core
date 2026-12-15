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

package filters

import (
	"slices"

	zapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// IncludesHidden identifies an explicit view of the user's own lists: a
// required user tag such as user:favorite, user:liked or user:hidden, or an
// OR group of user tags (~user:favorite ~user:liked). OR filters group by tag
// type, so every branch of a user OR group is itself one of the user's lists.
// Hidden entries stay in those lists, as they do in favorites. An excluded
// user tag does not qualify.
func IncludesHidden(filters []zapscript.TagFilter, includeHidden bool) bool {
	if includeHidden {
		return true
	}
	for _, filter := range filters {
		if filter.Type == string(tags.TagTypeUser) && filter.Operator != zapscript.TagOperatorNOT {
			return true
		}
	}
	return false
}

// ExcludeHidden adds discovery visibility to the query, before pagination or
// counts. It never mutates the caller's slice and is safe to apply repeatedly.
func ExcludeHidden(filters []zapscript.TagFilter) []zapscript.TagFilter {
	hidden := zapscript.TagFilter{
		Type: string(tags.TagTypeUser), Value: string(tags.TagUserHidden), Operator: zapscript.TagOperatorNOT,
	}
	if slices.Contains(filters, hidden) {
		return filters
	}
	return append(slices.Clone(filters), hidden)
}

// UntaggedFilterType marks the internal NOT filter that keeps media carrying
// no tag of one type, at media or title level. It is built only by Untagged:
// the NUL keeps it apart from anything ParseTagFilters can produce, so tag
// filter syntax stays the same as ZapScript's.
const UntaggedFilterType = "\x00untagged"

// Untagged is the filter that keeps media with no tag of tagType.
func Untagged(tagType string) zapscript.TagFilter {
	return zapscript.TagFilter{Type: UntaggedFilterType, Value: tagType, Operator: zapscript.TagOperatorNOT}
}

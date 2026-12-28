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

package playlists

import (
	"strings"
)

// ReadersScheme starts a playlist source made from the cards resting on a
// list of readers: readers://slot1,slot2,slot3.
const ReadersScheme = "readers://"

// ParseReadersSource returns the readers a readers:// source lists, in
// order, by name or reader ID. It reports false when arg is not one. Blank
// entries are dropped and a reader listed twice keeps its first place.
func ParseReadersSource(arg string) ([]string, bool) {
	if len(arg) < len(ReadersScheme) || !strings.EqualFold(arg[:len(ReadersScheme)], ReadersScheme) {
		return nil, false
	}
	parts := strings.Split(arg[len(ReadersScheme):], ",")
	refs := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		ref := strings.TrimSpace(part)
		if ref == "" {
			continue
		}
		key := strings.ToLower(ref)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		refs = append(refs, ref)
	}
	return refs, true
}

// ReaderItems builds the items of a readers:// playlist: the text of the card
// on each reader, in the order the readers are listed. cardText reports the
// card on a reader, false when it is empty or unknown. An empty reader, or a
// card with no text, adds nothing, and a game on two readers is listed once,
// at the first.
func ReaderItems(refs []string, cardText func(ref string) (string, bool)) []PlaylistItem {
	items := make([]PlaylistItem, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		text, ok := cardText(ref)
		if !ok {
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if _, dup := seen[text]; dup {
			continue
		}
		seen[text] = struct{}{}
		items = append(items, PlaylistItem{ZapScript: text})
	}
	return items
}

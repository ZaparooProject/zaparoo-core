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

package arcadecard

import (
	"path"
	"slices"
	"strings"
)

// Family is a group of games that read the same cards. A card saved by one
// game of a family loads in every other.
type Family struct {
	// ID is stored in every card of the family; it never changes.
	ID string
	// Name is how the family is shown to people.
	Name string
	// Systems are the Core systems the family's games are launched as.
	Systems []string
	// Games are the keys of the family's games: romset names for MAME-style
	// sets, and game codes for disc images. A key ending in "*" matches
	// every key it starts. Empty means every game of the systems.
	Games []string
	// Sizes are the lengths a card can have. Empty means any length.
	Sizes []int
	// Type is the kind of card.
	Type Type
}

// HasGame reports whether key, a romset name or game ID, is one of the
// family's games.
func (f *Family) HasGame(key string) bool {
	if len(f.Games) == 0 {
		return true
	}
	key = strings.ToLower(key)
	for _, g := range f.Games {
		if prefix, ok := strings.CutSuffix(g, "*"); ok {
			if strings.HasPrefix(key, prefix) {
				return true
			}
			continue
		}
		if g == key {
			return true
		}
	}
	return false
}

// ValidData reports whether data has the shape of one of the family's cards.
func (f *Family) ValidData(data []byte) bool {
	if len(data) == 0 || len(data) > MaxDataSize {
		return false
	}
	return len(f.Sizes) == 0 || slices.Contains(f.Sizes, len(data))
}

// MaxSize returns the largest card the family has, or MaxDataSize.
func (f *Family) MaxSize() int {
	if len(f.Sizes) == 0 {
		return MaxDataSize
	}
	return slices.Max(f.Sizes)
}

// Families returns every family the registry knows.
func Families() []*Family {
	return registry
}

// FamilyByID returns the family with the given ID.
func FamilyByID(id string) (*Family, bool) {
	for _, f := range registry {
		if f.ID == id {
			return f, true
		}
	}
	return nil, false
}

// Lookup returns the family of a game launched as systemID, named by key: a
// romset name or a game ID.
func Lookup(systemID, key string) (*Family, bool) {
	for _, f := range registry {
		if !hasSystem(f, systemID) {
			continue
		}
		if f.HasGame(key) {
			return f, true
		}
	}
	return nil, false
}

// RomsetKey returns the romset name of a MAME-style set path, such as
// "initdexp" for "roms/naomi2/initdexp.zip".
func RomsetKey(mediaPath string) string {
	base := path.Base(strings.ReplaceAll(mediaPath, "\\", "/"))
	if ext := path.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	return strings.ToLower(base)
}

func hasSystem(f *Family, systemID string) bool {
	for _, s := range f.Systems {
		if strings.EqualFold(s, systemID) {
			return true
		}
	}
	return false
}

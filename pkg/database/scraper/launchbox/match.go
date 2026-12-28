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

package launchbox

import (
	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
)

// slugger slugs a title the way the indexer slugs filenames. A platform's
// titles are slugged once per media type of the systems that use it.
type slugger struct {
	types map[string][]slugs.MediaType
}

func newSlugger() *slugger {
	return &slugger{types: make(map[string][]slugs.MediaType)}
}

// add records that a system of mediaType uses platform.
func (s *slugger) add(platform string, mediaType slugs.MediaType) {
	s.types[platform] = appendUnique(s.types[platform], mediaType)
}

// titleSlugs are one title's slugs for one media type: as the indexer slugs
// a filename, and as it slugs a title a launcher supplies, which skips
// filename parsing ("Agar.io" keeps its ".io").
func titleSlugs(out []string, mediaType slugs.MediaType, title string) []string {
	if title == "" {
		return out
	}
	for _, v := range []string{
		slugs.Slugify(mediaType, filetitle.Parse(title, false, mediaType)),
		slugs.Slugify(mediaType, title),
	} {
		if v != "" {
			out = appendUnique(out, v)
		}
	}
	return out
}

// slugs are a title's slugs on a platform, for each media type.
func (s *slugger) slugs(platform, title string) []string {
	types := s.types[platform]
	out := make([]string, 0, 2*len(types))
	for _, mediaType := range types {
		out = titleSlugs(out, mediaType, title)
	}
	return out
}

// target is what one row is matched by.
type target struct {
	// slug is the row's title slug.
	slug      string
	mediaType slugs.MediaType
	// stems are the row's Files.xml keys, lowercased: a MAME set name and
	// the filename stem.
	stems     []string
	platforms []string
}

// unique returns the only ID of a list, so an ambiguous name matches
// nothing.
func unique(ids []int64) (int64, bool) {
	if len(ids) != 1 {
		return 0, false
	}
	return ids[0], true
}

// match finds a row's game. Only an exact title on one of the row's
// platforms counts, tried in turn: the game's name, an alternate name, then
// the name Files.xml gives the row's file. Each step needs exactly one game;
// otherwise the next is tried, and a row nothing names alone is skipped.
func (c *catalog) match(t *target) (*game, bool) {
	if t.slug != "" {
		for _, platform := range t.platforms {
			if id, ok := unique(c.names[key(platform, t.slug)]); ok {
				return c.found(id)
			}
		}
		for _, platform := range t.platforms {
			if id, ok := unique(c.alts[key(platform, t.slug)]); ok {
				return c.found(id)
			}
		}
	}
	for _, platform := range t.platforms {
		for _, stem := range t.stems {
			name, ok := c.files[key(platform, stem)]
			if !ok {
				continue
			}
			for _, s := range titleSlugs(nil, t.mediaType, name) {
				if id, ok := unique(c.names[key(platform, s)]); ok {
					return c.found(id)
				}
				if id, ok := unique(c.alts[key(platform, s)]); ok {
					return c.found(id)
				}
			}
		}
	}
	return nil, false
}

func (c *catalog) found(id int64) (*game, bool) {
	g, ok := c.games[id]
	return g, ok
}

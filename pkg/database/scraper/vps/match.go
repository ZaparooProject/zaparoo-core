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

package vps

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
)

const (
	// maxTextLen bounds a name, manufacturer or other short text read from
	// the database.
	maxTextLen = 256
	// maxListLen bounds a game's theme and designer lists.
	maxListLen = 64
)

// idPattern is a VPS game ID: short and URL-safe.
var idPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
})

// fileNamePattern reads the name, manufacturer and year of a table file
// named the way virtual pinball tables are, such as
// "Attack from Mars (Bally 1995) VPW 2.0".
var fileNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(.+?)\s*\(([^()]+?)\s+((?:19|20)\d{2})\)`)
})

// game is one VPS game, its text cleaned.
type game struct {
	id           string
	name         string
	manufacturer string
	kind         string
	mpu          string
	ipdbURL      string
	imgURL       string
	themes       []string
	designers    []string
	tableFiles   []rawFile
	b2sFiles     []rawFile
	year         int
	players      int
}

// index finds games by ID, and by title, maker and year.
type index struct {
	byID map[string]*game
	// byKey maps a match key to its game; nil marks a key several games
	// share, which matches none of them.
	byKey map[string]*game
}

// matchKey joins the parts a game is matched on: the title's slug, the
// normalized maker and the year.
func matchKey(slug, maker string, year int) string {
	return slug + "|" + maker + "|" + strconv.Itoa(year)
}

// titleSlug is the slug a name matches on.
func titleSlug(name string) string {
	return slugs.Slugify(slugs.MediaTypeGame, filetitle.Parse(name, false, slugs.MediaTypeGame))
}

// makerKey is the form a manufacturer matches on.
func makerKey(raw string) string {
	return string(tags.NormalizeCompanyName(cleanText(raw)))
}

func newIndex(raw []rawGame) *index {
	idx := &index{byID: make(map[string]*game, len(raw)), byKey: make(map[string]*game, len(raw))}
	for i := range raw {
		g := cleanGame(&raw[i])
		if g == nil {
			continue
		}
		if _, dup := idx.byID[g.id]; dup {
			continue
		}
		idx.byID[g.id] = g
		slug, maker := titleSlug(g.name), makerKey(g.manufacturer)
		if slug == "" || maker == "" || g.year <= 0 {
			continue
		}
		key := matchKey(slug, maker, g.year)
		if _, taken := idx.byKey[key]; taken {
			idx.byKey[key] = nil
			continue
		}
		idx.byKey[key] = g
	}
	return idx
}

// cleanGame checks and trims a game read from the database; nil is a game
// with no usable ID or name.
func cleanGame(r *rawGame) *game {
	id := strings.TrimSpace(r.ID)
	name := cleanText(r.Name)
	if !idPattern().MatchString(id) || name == "" {
		return nil
	}
	g := &game{
		id: id, name: name, manufacturer: cleanText(r.Manufacturer), kind: cleanText(r.Type),
		mpu: cleanText(r.MPU), ipdbURL: strings.TrimSpace(r.IPDBURL), imgURL: strings.TrimSpace(r.ImgURL),
		themes: cleanList(r.Theme), designers: cleanList(r.Designers),
		tableFiles: r.TableFiles, b2sFiles: r.B2SFiles,
	}
	if r.Year > 0 && r.Year < 10000 {
		g.year = r.Year
	}
	if r.Players > 0 && r.Players < 100 {
		g.players = r.Players
	}
	return g
}

func cleanList(in []string) []string {
	var out []string
	for _, s := range in {
		if len(out) >= maxListLen {
			break
		}
		if s = cleanText(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cleanText collapses whitespace, drops control characters and invalid
// UTF-8, and bounds the length.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f
	})
	s = strings.Join(fields, " ")
	if len(s) > maxTextLen {
		s = strings.ToValidUTF8(s[:maxTextLen], "")
	}
	return strings.TrimSpace(s)
}

// rowFacts are what a row's stored data says about which game it is.
type rowFacts struct {
	// stored is the file's properties, so a write that drops its art can
	// have the dropped files cleaned up.
	stored []database.MediaProperty
	// vpsID is a VPS ID stored for the file or its title.
	vpsID string
	// makers are the row's normalized developer tags.
	makers []string
	// year is the row's year tag, 0 when there is none or more than one.
	year int
}

// readFacts reads a row's VPS ID, year and developers from its properties
// and tags. A file's own ID wins over its title's.
func readFacts(mediaProps, titleProps []database.MediaProperty, found []database.TagInfo) rowFacts {
	f := rowFacts{stored: mediaProps}
	for _, props := range [][]database.MediaProperty{mediaProps, titleProps} {
		for i := range props {
			if f.vpsID == "" && props[i].TypeTag == vpsIDProperty {
				if id := strings.TrimSpace(props[i].Text); idPattern().MatchString(id) {
					f.vpsID = id
				}
			}
		}
	}
	conflict := false
	for _, t := range found {
		switch t.Type {
		case string(tags.TagTypeYear):
			y, err := strconv.Atoi(t.Tag)
			if err != nil || y <= 0 || conflict {
				continue
			}
			if f.year != 0 && f.year != y {
				f.year, conflict = 0, true
				continue
			}
			f.year = y
		case string(tags.TagTypeDeveloper):
			if t.Tag != "" {
				f.makers = append(f.makers, t.Tag)
			}
		}
	}
	return f
}

// fileStem is the name a row's file name match reads: a virtual path's
// decoded name, such as a PinUP Popper game's, else the file's name without
// its extension.
func fileStem(p string) string {
	if v, err := virtualpath.ParseVirtualPathStr(p); err == nil {
		return v.Name
	}
	base := path.Base(p)
	if ext := path.Ext(base); len(ext) <= 5 {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

// match finds a row's game: by a stored VPS ID, then by the name,
// manufacturer and year in the file's name, then by the title's name with
// its year and developer tags. A title alone never matches: many tables
// share a name. nil is no match.
func (idx *index) match(row *pendingRow, facts *rowFacts) *game {
	if facts.vpsID != "" {
		if g := idx.byID[facts.vpsID]; g != nil {
			return g
		}
	}
	if m := fileNamePattern().FindStringSubmatch(fileStem(row.Path)); m != nil {
		year, err := strconv.Atoi(m[3])
		if err == nil {
			if g := idx.byKey[matchKey(titleSlug(m[1]), makerKey(m[2]), year)]; g != nil {
				return g
			}
		}
	}
	if facts.year <= 0 || len(facts.makers) == 0 {
		return nil
	}
	slug := row.TitleSlug
	if slug == "" {
		slug = titleSlug(row.name)
	}
	if slug == "" {
		return nil
	}
	var pick *game
	for _, maker := range facts.makers {
		g := idx.byKey[matchKey(slug, maker, facts.year)]
		if g == nil {
			continue
		}
		if pick != nil && pick != g {
			return nil
		}
		pick = g
	}
	return pick
}

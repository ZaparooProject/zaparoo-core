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

package screenscraper

import (
	"html"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/ssgenre"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// maxDescriptionLength bounds a stored description, in runes.
const maxDescriptionLength = 4000

// prefs orders the server's regions and languages for one row: the file
// name's own first, then the configured defaults, then the server's world
// and default entries.
type prefs struct {
	regions []string
	langs   []string
}

// ssRegionCodes maps Core region values whose ScreenScraper code differs.
var ssRegionCodes = map[string]string{
	string(tags.TagRegionWorld): "wor",
	string(tags.TagRegionGB):    "uk",
}

func toSSRegion(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if code, ok := ssRegionCodes[v]; ok {
		return code
	}
	return v
}

// fromSSRegion maps a ScreenScraper region code onto a Core region value.
// "ss" is the server's own default entry, not a region.
func fromSSRegion(code string) (tags.TagValue, bool) {
	code = strings.ToLower(strings.TrimSpace(code))
	switch code {
	case "", "ss":
		return "", false
	case "wor":
		return tags.TagRegionWorld, true
	}
	return tags.LookupRegionWord(code)
}

func appendNew(list []string, values ...string) []string {
	for _, v := range values {
		if v != "" && !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	return list
}

func (r *run) prefsFor(row *database.MediaWithFullPath) prefs {
	var p prefs
	for _, t := range tags.ParseFilenameToCanonicalTags(path.Base(row.Path)) {
		switch t.Type {
		case tags.TagTypeRegion:
			p.regions = appendNew(p.regions, toSSRegion(string(t.Value)))
		case tags.TagTypeLang:
			p.langs = appendNew(p.langs, string(t.Value))
		default:
		}
	}
	for _, v := range r.defaultRegions {
		p.regions = appendNew(p.regions, toSSRegion(v))
	}
	p.regions = appendNew(p.regions, "wor", "ss", "us", "eu", "jp")
	for _, v := range r.defaultLangs {
		p.langs = appendNew(p.langs, strings.ToLower(strings.TrimSpace(v)))
	}
	p.langs = appendNew(p.langs, "en")
	return p
}

// rank is a code's place in a preference list; codes not listed come after.
func rank(list []string, code string) int {
	if i := slices.Index(list, strings.ToLower(code)); i >= 0 {
		return i
	}
	return len(list)
}

// pickText returns the entry preferred by region, or by language when
// byLang is set.
func pickText(list []apiText, order []string, byLang bool) string {
	best, bestRank := "", -1
	for _, t := range list {
		text := cleanText(t.Text)
		if text == "" {
			continue
		}
		code := t.Region
		if byLang {
			code = t.Langue
		}
		if r := rank(order, code); bestRank < 0 || r < bestRank {
			best, bestRank = text, r
		}
	}
	return best
}

// englishName is a category's English name, the one Core's lookups read.
func englishName(c *apiCategory) string {
	for _, n := range c.Noms {
		if n.Langue == "en" {
			return cleanText(n.Text)
		}
	}
	return ""
}

func cleanText(s string) string {
	return strings.TrimSpace(html.UnescapeString(s))
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return strings.TrimSpace(string(runes[:n]))
}

// tagSet collects tags without repeats.
type tagSet struct {
	seen map[string]struct{}
	list []database.TagInfo
}

func (s *tagSet) add(t tags.TagType, v tags.TagValue, label string) {
	if v == "" {
		return
	}
	key := string(t) + ":" + string(v)
	if _, dup := s.seen[key]; dup {
		return
	}
	if s.seen == nil {
		s.seen = make(map[string]struct{})
	}
	s.seen[key] = struct{}{}
	s.list = append(s.list, database.TagInfo{Type: string(t), Tag: string(v), Label: label})
}

// maxNumber is the highest number in a text such as "1-4".
func maxNumber(s string) int {
	best := 0
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }) {
		if n, err := strconv.Atoi(part); err == nil && n > best {
			best = n
		}
	}
	return best
}

// modePlayers maps ScreenScraper play modes onto player values.
var modePlayers = map[string]tags.TagValue{
	"co-op":                    tags.TagPlayersCoop,
	"co-op multiplayer":        tags.TagPlayersCoop,
	"cooperative":              tags.TagPlayersCoop,
	"cooperation":              tags.TagPlayersCoop,
	"multiplayer versus":       tags.TagPlayersVS,
	"competitive multiplayer":  tags.TagPlayersVS,
	"versus":                   tags.TagPlayersVS,
	"split-screen multiplayer": tags.TagPlayersSplitscreen,
	"alternating":              tags.TagPlayersAlt,
	"alternate":                tags.TagPlayersAlt,
	"simultaneous":             tags.TagPlayersSimultaneous,
	"massively multiplayer":    tags.TagPlayersMMO,
	"mmo":                      tags.TagPlayersMMO,
}

// genreExtras maps ScreenScraper genres that ssgenre drops onto values of
// other tag types.
var genreExtras = map[string]struct {
	Type  tags.TagType
	Value tags.TagValue
}{
	"mmo":         {tags.TagTypePlayers, tags.TagPlayersMMO},
	"compilation": {tags.TagTypeMultigame, tags.TagMultigameCompilation},
}

// addRomFlags writes what the matched file's own rom block says it is.
func addRomFlags(media *tagSet, rom *apiRom) {
	for _, f := range []struct {
		typ   tags.TagType
		value tags.TagValue
		set   apiFlag
	}{
		{tags.TagTypeUnfinished, tags.TagUnfinishedBeta, rom.Beta},
		{tags.TagTypeUnfinished, tags.TagUnfinishedDemo, rom.Demo},
		{tags.TagTypeUnfinished, tags.TagUnfinishedProto, rom.Proto},
		{tags.TagTypeUnlicensed, tags.TagUnlicensedTranslation, rom.Trad},
		{tags.TagTypeUnlicensed, tags.TagUnlicensedHack, rom.Hack},
		{tags.TagTypeUnlicensed, tags.TagUnlicensed, rom.Unl},
		{tags.TagTypeAchievements, tags.TagAchievementsRetroAchievements, rom.RetroAchievement},
	} {
		if f.set {
			media.add(f.typ, f.value, "")
		}
	}
}

// buildMetadata maps a game's metadata onto title and media tags and
// properties. Images are added separately.
func (r *run) buildMetadata(m matched, p *prefs) *database.ScrapeWrite {
	g := m.game
	write := &database.ScrapeWrite{}
	var title, media tagSet
	note := func(t tags.TagType, raw string) { r.unmapped.Note(ScraperID, t, raw) }

	if year := earliestYear(g.Dates); year != "" {
		title.add(tags.TagTypeYear, tags.TagValue(year), "")
	}
	addCompany := func(t tags.TagType, raw string) {
		name := cleanText(raw)
		if name == "" {
			return
		}
		v := tags.NormalizeCompanyName(name)
		if tags.IsValidTagValue(t, string(v)) {
			title.add(t, v, name)
		}
	}
	addCompany(tags.TagTypeDeveloper, g.Developpeur.Text)
	addCompany(tags.TagTypePublisher, g.Editeur.Text)

	addTheme := func(name string) bool {
		v, ok := tags.LookupTheme(name)
		if ok {
			for _, tv := range tags.WithThemeParent(v) {
				title.add(tags.TagTypeTheme, tv, "")
			}
		}
		return ok
	}
	for i := range g.Genres {
		name := englishName(&g.Genres[i])
		if name == "" {
			continue
		}
		values, unmapped := ssgenre.Lookup(name)
		for _, v := range values {
			title.add(tags.TagTypeGenre, v, "")
		}
		if len(values) == 0 && len(unmapped) == 0 {
			// ssgenre drops names that are themes (Horror, Sandbox,
			// Stealth, Adults) or say nothing about play.
			// Family, Casual Game and Various name an audience or nothing,
			// and ssgenre drops them on purpose.
			if extra, ok := genreExtras[strings.ToLower(strings.TrimSpace(name))]; ok {
				title.add(extra.Type, extra.Value, "")
			} else if !addTheme(name) {
				note(tags.TagTypeGenre, name)
			}
		} else {
			// A compound such as "Action / Horror" keeps the theme pieces
			// ssgenre consumes without a genre value.
			for _, piece := range ssgenre.Pieces(name) {
				if pv, pu := ssgenre.Lookup(piece); len(pv) == 0 && len(pu) == 0 {
					addTheme(strings.TrimSpace(piece))
				}
			}
		}
		for _, piece := range unmapped {
			note(tags.TagTypeGenre, piece)
		}
	}
	for i := range g.Styles {
		if name := englishName(&g.Styles[i]); name != "" && !addTheme(name) {
			note(tags.TagTypeTheme, name)
		}
	}
	for i := range g.Themes {
		if name := englishName(&g.Themes[i]); name != "" && !addTheme(name) {
			note(tags.TagTypeTheme, name)
		}
	}

	if n := maxNumber(g.Joueurs.Text); n > 0 {
		v := tags.TagValue(strconv.Itoa(n))
		if tags.IsCanonicalValue(tags.TagTypePlayers, v) {
			title.add(tags.TagTypePlayers, v, "")
		} else {
			note(tags.TagTypePlayers, g.Joueurs.Text)
		}
	}
	for i := range g.Modes {
		name := englishName(&g.Modes[i])
		if v, ok := modePlayers[strings.ToLower(name)]; ok {
			title.add(tags.TagTypePlayers, v, "")
		} else if name != "" && !strings.HasPrefix(strings.ToLower(name), "single-player") &&
			!strings.HasPrefix(strings.ToLower(name), "multiplayer") {
			// Single-player and plain multiplayer modes add nothing the
			// player count does not. Other modes are noted as unmapped.
			note(tags.TagTypePlayers, name)
		}
	}
	if score := num(g.Note.Text); score > 0 && score <= 20 {
		v := strconv.Itoa(score * 5)
		if tags.IsValidTagValue(tags.TagTypeRating, v) {
			title.add(tags.TagTypeRating, tags.TagValue(v), "")
		}
	}
	// A later rating from the same board replaces an earlier one.
	byBoard := map[string]tags.TagValue{}
	var boards []string
	for _, c := range g.Classifications {
		v, ok := tags.LookupAgeRating(c.Type, c.Text)
		if !ok {
			// TODO: ScreenScraper's own SS ratings and the SEGA codes have
			// no board in the vocabulary.
			note(tags.TagTypeAgeRating, c.Type+":"+c.Text)
			continue
		}
		board, _, _ := strings.Cut(string(v), ":")
		if _, seen := byBoard[board]; !seen {
			boards = append(boards, board)
		}
		byBoard[board] = v
	}
	for _, b := range boards {
		title.add(tags.TagTypeAgeRating, byBoard[b], "")
	}
	for i := range g.Familles {
		name := englishName(&g.Familles[i])
		if name == "" {
			continue
		}
		if v, ok := tags.LookupFranchise(name); ok {
			title.add(tags.TagTypeSearch, v, "")
		} else {
			note(tags.TagTypeSearch, name)
		}
	}
	switch strings.TrimSpace(g.Rotation) {
	case "90":
		title.add(tags.TagTypeSearch, tags.TagSearchTateCW, "")
	case "270":
		title.add(tags.TagTypeSearch, tags.TagSearchTateCCW, "")
	default:
	}
	if v := strings.TrimSpace(g.NotGame); strings.EqualFold(v, "true") || v == "1" {
		title.add(tags.TagTypeGenre, tags.TagGameGenreNotAGame, "")
	}
	// TODO: cloneof, actions, tips and staff are not mapped.

	if !m.byFile || g.Rom == nil {
		// Region, language and the release flags come only from the
		// file's own rom block; without it, keep what an earlier file match
		// found.
		write.KeepMediaTagTypes = []string{
			string(tags.TagTypeRegion), string(tags.TagTypeLang), string(tags.TagTypeUnfinished),
			string(tags.TagTypeUnlicensed), string(tags.TagTypeAchievements),
		}
	} else {
		// A blank field is unknown, not an empty list: keep what an
		// earlier match found for it.
		if strings.TrimSpace(g.Rom.Regions) == "" {
			write.KeepMediaTagTypes = append(write.KeepMediaTagTypes, string(tags.TagTypeRegion))
		}
		if strings.TrimSpace(g.Rom.Langues) == "" {
			write.KeepMediaTagTypes = append(write.KeepMediaTagTypes, string(tags.TagTypeLang))
		}
		for _, code := range strings.Split(g.Rom.Regions, ",") {
			if v, ok := fromSSRegion(code); ok {
				media.add(tags.TagTypeRegion, v, "")
			} else if c := strings.TrimSpace(code); c != "" && c != "ss" {
				note(tags.TagTypeRegion, c)
			}
		}
		for _, code := range strings.Split(g.Rom.Langues, ",") {
			c := strings.TrimSpace(code)
			if c == "" {
				continue
			}
			if v, ok := tags.LookupLanguageWord(c); ok {
				media.add(tags.TagTypeLang, v, "")
			} else {
				note(tags.TagTypeLang, c)
			}
		}
		addRomFlags(&media, g.Rom)
	}

	if d := truncateRunes(pickText(g.Synopsis, p.langs, true), maxDescriptionLength); d != "" {
		write.TitleProps = append(write.TitleProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(tags.TagPropertyDescription), Text: d,
		})
	}
	// noms (localized titles) are not stored; titles come from the file name.
	if isDigits(g.ID) {
		write.MediaProps = append(write.MediaProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(tags.TagPropertyScreenScraperID), Text: g.ID,
		})
	}
	write.TitleTags = title.list
	write.MediaTags = media.list
	return write
}

// earliestYear is the first release year among the dates.
func earliestYear(dates []apiText) string {
	best := ""
	for _, d := range dates {
		s := strings.TrimSpace(d.Text)
		if len(s) < 4 {
			continue
		}
		y := s[:4]
		if !tags.IsValidTagValue(tags.TagTypeYear, y) {
			continue
		}
		if best == "" || y < best {
			best = y
		}
	}
	return best
}

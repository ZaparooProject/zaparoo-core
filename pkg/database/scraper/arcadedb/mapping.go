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

package arcadedb

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// maxDescriptionLength bounds a stored description, in runes, before the
// credit line is added.
const maxDescriptionLength = 4000

// maxPlayers bounds a parsed player count.
const maxPlayers = 16

//nolint:gochecknoglobals // Compiled once.
var (
	// yearPattern accepts only a plain four-digit year; MAME writes an
	// unknown one as "198?".
	yearPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\d{4}$`)
	})
	// rotationPattern reads the rotation MAME appends to a screen
	// resolution: "256x224px @59.63Hz R270".
	rotationPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\bR(90|180|270)\b`)
	})
	// playersPattern reads one nplayers.ini mode: "2P sim", "1P".
	playersPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d+)P(?:\s+(alt|sim))?$`)
	})
	// joystickPattern reads a MAME joystick control: "joystick (8-way)",
	// "double joystick (4-way)".
	joystickPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(double\s+)?joystick(?:\s*\((.+)\))?$`)
	})
	// historyLeadPattern matches the line the service starts every history
	// with, which names the hardware and the game's age: "Arcade Video game
	// published 35 years ago:", "Capcom CPS-II cart. published 32 years ago:".
	// The age goes stale, so the line is dropped.
	historyLeadPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^.{0,80}\bpublished \d+ years? ago:?$`)
	})
)

// joystickWays maps a joystick's ways, as MAME names them, to the input
// value naming that throw. Ways with no value, such as strange2 (two
// directions that are not opposite), write a plain joystick. MAME writes
// 1-way when a game reads a single direction, as guitar, drum and gear-lever
// games do; that is no joystick, so it writes nothing.
//
//nolint:gochecknoglobals // Static mapping table.
var joystickWays = map[string]tags.TagValue{
	"16":         tags.TagInputJoystick16,
	"8":          tags.TagInputJoystick8,
	"5 (half8)":  tags.TagInputJoystick5,
	"4":          tags.TagInputJoystick4,
	"3 (half4)":  tags.TagInputJoystick3,
	"2":          tags.TagInputJoystick2H,
	"vertical2":  tags.TagInputJoystick2V,
	"vertical 2": tags.TagInputJoystick2V,
	"1":          "",
}

// controlValues maps MAME's other control types, as the service spells
// them, to input values.
//
//nolint:gochecknoglobals // Static mapping table.
var controlValues = sync.OnceValue(func() map[string]tags.TagValue {
	return map[string]tags.TagValue{
		"stick":      tags.TagInputStick,
		"paddle":     tags.TagInputPaddle,
		"dial":       tags.TagInputDial,
		"trackball":  tags.TagInputTrackball,
		"lightgun":   tags.TagInputLightgun,
		"pedal":      tags.TagInputPedals1,
		"positional": tags.TagInputPositional,
		"mahjong":    tags.TagInputKeyboardMahjong,
		"keyboard":   tags.TagInputKeyboard,
		"keypad":     tags.TagInputKeypad,
		"mouse":      tags.TagInputMouse,
		"hanafuda":   tags.TagInputKeyboardHanafuda,
		"gambling":   tags.TagInputKeyboardGambling,
	}
})

// ignoredControls write nothing. "only buttons" says the machine has no
// stick, which the button count already covers.
//
//nolint:gochecknoglobals // Static lookup set.
var ignoredControls = map[string]struct{}{
	"only buttons": {},
	"only_buttons": {},
	"buttons only": {},
}

// statusValues maps MAME's driver status to its mamestatus value.
//
// TODO: TEST and UNKNOWN, which the service also reports, have no value.
//
//nolint:gochecknoglobals // Static mapping table.
var statusValues = map[string]tags.TagValue{
	"good":        tags.TagMameStatusGood,
	"imperfect":   tags.TagMameStatusImperfect,
	"preliminary": tags.TagMameStatusPreliminary,
	"test":        "",
	"unknown":     "",
}

// languageAliases are the service's language names the vocabulary spells
// differently.
//
//nolint:gochecknoglobals // Static mapping table.
var languageAliases = map[string]tags.TagValue{
	"brazilian portuguese": tags.TagLangPTBR,
}

// skipMakers are manufacturer values that name no company.
//
//nolint:gochecknoglobals // Static lookup set.
var skipMakers = map[string]struct{}{
	"<unknown>": {},
	"unknown":   {},
	"bootleg":   {},
}

// writeBuilder collects one row's tags, keeping each distinct. A value the
// vocabulary would refuse is reported rather than written.
type writeBuilder struct {
	write    *database.ScrapeWrite
	seen     map[string]struct{}
	unmapped *scraper.UnmappedValues
}

func (b *writeBuilder) note(tagType tags.TagType, raw string) {
	if b.unmapped != nil && raw != "" {
		b.unmapped.Note(ScraperID, tagType, raw)
	}
}

func (b *writeBuilder) add(target *[]database.TagInfo, tagType tags.TagType, value tags.TagValue, label string) {
	if value == "" {
		return
	}
	if !tags.IsValidTagValue(tagType, string(value)) {
		b.note(tagType, string(value))
		return
	}
	key := string(tagType) + ":" + string(value)
	if _, dup := b.seen[key]; dup {
		return
	}
	b.seen[key] = struct{}{}
	*target = append(*target, database.TagInfo{Type: string(tagType), Tag: string(value), Label: label})
}

func (b *writeBuilder) title(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.TitleTags, tagType, value, "")
}

func (b *writeBuilder) media(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.MediaTags, tagType, value, "")
}

// buildMetadata maps one set's reply onto a write. archive is true for a set
// archive MAME runs, false for a MiSTer descriptor, which names the set its
// core recreates and so says nothing of MAME's driver status.
//
// What the reply says about the game goes to the title, so every set of one
// game carries it; what it says about the set goes to the media row.
func buildMetadata(g *game, setName string, archive bool, unmapped *scraper.UnmappedValues) *database.ScrapeWrite {
	b := &writeBuilder{
		write:    &database.ScrapeWrite{TagSource: ScraperID},
		seen:     make(map[string]struct{}),
		unmapped: unmapped,
	}
	titleTags(b, g)
	setTags(b, g, setName, archive)
	if d := description(g); d != "" {
		b.write.TitleProps = append(b.write.TitleProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(tags.TagPropertyDescription), Text: d,
		})
	}
	b.write.MediaProps = append(b.write.MediaProps, database.MediaProperty{
		TypeTag: tags.PropertyTypeTag(tags.TagPropertyMAMESetName), Text: setName,
	})
	return b.write
}

func titleTags(b *writeBuilder, g *game) {
	if year := strings.TrimSpace(g.Year); yearPattern().MatchString(year) {
		b.title(tags.TagTypeYear, tags.TagValue(year))
	}
	if maker := companyName(g.Manufacturer); maker != "" {
		// Company names are free text, so they keep the source's spelling
		// as a label.
		b.add(&b.write.TitleTags, tags.TagTypeDeveloper, tags.NormalizeCompanyName(maker), maker)
	}
	key, mature := categoryKey(g.Genre)
	genres, known := genreTags(key)
	if !known {
		b.note(tags.TagTypeGenre, strings.TrimSpace(g.Genre))
	}
	for _, value := range genres {
		b.title(tags.TagTypeGenre, value)
	}
	if mature {
		b.title(tags.TagTypeTheme, themeErotic)
	}
	if name, ok := categoryThemes[key]; ok {
		if theme, found := tags.LookupTheme(name); found {
			for _, value := range tags.WithThemeParent(theme) {
				b.title(tags.TagTypeTheme, value)
			}
		}
	}
	if series := strings.TrimSpace(g.Serie); series != "" {
		if value, ok := tags.LookupFranchise(series); ok {
			b.title(tags.TagTypeSearch, value)
		} else {
			// TODO: series the franchise list lacks are not written.
			b.note(tags.TagTypeSearch, series)
		}
	}
	players, ok := playerTags(g.NPlayers, int(g.Players))
	if !ok {
		b.note(tags.TagTypePlayers, strings.TrimSpace(g.NPlayers))
	}
	for _, value := range players {
		b.title(tags.TagTypePlayers, value)
	}
	controls, unknown := controlTags(g.InputControls)
	for _, value := range controls {
		b.title(tags.TagTypeInput, value)
	}
	for _, phrase := range unknown {
		b.note(tags.TagTypeInput, phrase)
	}
	if n := int(g.InputButtons); n > 0 {
		value := tags.TagValue("buttons:" + strconv.Itoa(n))
		if tags.IsCanonicalValue(tags.TagTypeInput, value) {
			b.title(tags.TagTypeInput, value)
		} else {
			b.note(tags.TagTypeInput, string(value))
		}
	}
	b.title(tags.TagTypeSearch, tateValue(g.ScreenResolution))
	if rate := int(g.Rate); rate > 0 && rate <= 100 {
		b.title(tags.TagTypeRating, tags.TagValue(strconv.Itoa(rate)))
	}
}

func setTags(b *writeBuilder, g *game, setName string, archive bool) {
	if parent := strings.ToLower(strings.TrimSpace(g.CloneOf)); parent != "" && parent != setName {
		b.media(tags.TagTypeMameParent, tags.TagValue(parent))
	}
	for _, name := range strings.Split(g.Languages, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if value, ok := languageAliases[strings.ToLower(name)]; ok {
			b.media(tags.TagTypeLang, value)
		} else if value, ok := tags.LookupLanguageWord(name); ok {
			b.media(tags.TagTypeLang, value)
		} else {
			b.note(tags.TagTypeLang, name)
		}
	}
	status := strings.ToLower(strings.TrimSpace(g.Status))
	if !archive || status == "" {
		return
	}
	if value, ok := statusValues[status]; ok {
		b.media(tags.TagTypeMameStatus, value)
	} else {
		b.note(tags.TagTypeMameStatus, status)
	}
}

// companyName is the manufacturer a set names first, without MAME's licence
// note: "Capcom (Romstar license)" and "Capcom / Mitchell" are Capcom. It is
// empty for a bootleg or unknown maker.
func companyName(raw string) string {
	name, _, _ := strings.Cut(raw, " / ")
	if i := strings.Index(name, " ("); i > 0 {
		name = name[:i]
	}
	name = strings.TrimSpace(name)
	if _, skip := skipMakers[strings.ToLower(name)]; skip {
		return ""
	}
	return name
}

// playerTags reads nplayers.ini's modes ("2P sim", "4P alt / 2P sim"),
// writing each count and its play mode. Machines nplayers.ini files under a
// non-player entry ("BIOS", "Device", "Pinball", "???") write nothing. When
// the modes are missing or unreadable the plain player count is used, and ok
// is false so the caller reports the unreadable value.
func playerTags(nplayers string, players int) (values []tags.TagValue, ok bool) {
	raw := strings.TrimSpace(nplayers)
	ok = true
	if raw != "" {
		var parsed []tags.TagValue
		for _, part := range strings.Split(raw, "/") {
			m := playersPattern().FindStringSubmatch(strings.TrimSpace(part))
			if m == nil {
				parsed = nil
				break
			}
			count, err := strconv.Atoi(m[1])
			if err != nil || count <= 0 || count > maxPlayers {
				parsed = nil
				break
			}
			parsed = append(parsed, tags.TagValue(strconv.Itoa(count)))
			switch m[2] {
			case "alt":
				parsed = append(parsed, tags.TagPlayersAlt)
			case "sim":
				parsed = append(parsed, tags.TagPlayersSimultaneous)
			}
		}
		if parsed != nil {
			return dedupe(parsed), true
		}
		switch strings.ToLower(raw) {
		case "???", "bios", "device", "non-arcade", "pinball":
		default:
			ok = false
		}
	}
	if players > 0 && players <= maxPlayers {
		return []tags.TagValue{tags.TagValue(strconv.Itoa(players))}, ok
	}
	return nil, ok
}

// controlTags reads MAME's control list, comma separated. Unknown controls
// are returned for the caller to report.
func controlTags(raw string) (values []tags.TagValue, unknown []string) {
	for _, phrase := range strings.Split(raw, ",") {
		phrase = strings.ToLower(strings.Join(strings.Fields(phrase), " "))
		if phrase == "" {
			continue
		}
		if m := joystickPattern().FindStringSubmatch(phrase); m != nil {
			if m[1] != "" {
				values = append(values, tags.TagInputJoystickDouble)
			}
			ways := strings.TrimSuffix(strings.TrimSpace(m[2]), "-way")
			if value, ok := joystickWays[ways]; ok {
				if value != "" {
					values = append(values, value)
				}
			} else if m[1] == "" {
				values = append(values, tags.TagInputJoystick)
			}
			continue
		}
		if value, ok := controlValues()[phrase]; ok {
			values = append(values, value)
			continue
		}
		if _, ignored := ignoredControls[phrase]; !ignored {
			unknown = append(unknown, phrase)
		}
	}
	return dedupe(values), unknown
}

// tateValue reads the rotation MAME appends to a screen resolution. MAME
// turns a screen clockwise by 90 degrees and anticlockwise by 270.
//
// A 180-degree screen is a horizontal monitor mounted upside down, which
// emulators turn back, so it writes nothing. A vertical screen with no
// rotation in the resolution writes nothing since its direction is unknown.
func tateValue(resolution string) tags.TagValue {
	m := rotationPattern().FindStringSubmatch(resolution)
	if m == nil {
		return ""
	}
	switch m[1] {
	case "90":
		return tags.TagSearchTateCW
	case "270":
		return tags.TagSearchTateCCW
	default:
		return ""
	}
}

// contributeSection heads the part of a history that asks readers to edit
// the entry on arcade-history.com. It says nothing about the game.
const contributeSection = "- CONTRIBUTE -"

// dropSection removes one "- NAME -" section of a history, from its heading
// to the next heading or the end.
func dropSection(text, heading string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isSectionHeading(trimmed) {
			skipping = strings.EqualFold(trimmed, heading)
		}
		if !skipping {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// isSectionHeading reports a history heading such as "- TECHNICAL -".
func isSectionHeading(line string) bool {
	return len(line) > 4 && strings.HasPrefix(line, "- ") && strings.HasSuffix(line, " -") &&
		strings.ToUpper(line) == line
}

// truncateText cuts text to at most limit runes: at the last paragraph break
// in the second half, else at the last space there, else mid-word.
func truncateText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	cut := string(runes[:limit])
	half := len(string(runes[:limit/2]))
	if idx := strings.LastIndex(cut, "\n\n"); idx > half {
		cut = cut[:idx]
	} else if idx := strings.LastIndexAny(cut, " \n"); idx > half {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut)
}

// description is the set's history, cleaned and bounded, with the credit the
// service asks to be shown alongside it.
func description(g *game) string {
	text := strings.ReplaceAll(g.History, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimSpace(text)
	if first, rest, found := strings.Cut(text, "\n"); historyLeadPattern().MatchString(strings.TrimSpace(first)) {
		if !found {
			rest = ""
		}
		text = strings.TrimSpace(rest)
	}
	text = strings.TrimSpace(dropSection(strings.ToValidUTF8(text, ""), contributeSection))
	if text == "" {
		return ""
	}
	text = truncateText(text, maxDescriptionLength)
	if credit := strings.TrimSpace(g.HistoryCopyrightShort); credit != "" {
		text += "\n\n" + credit
	}
	return text
}

func dedupe(values []tags.TagValue) []tags.TagValue {
	out := values[:0]
	for _, v := range values {
		out = appendNew(out, v)
	}
	return out
}

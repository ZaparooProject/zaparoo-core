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
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

var (
	vpsIDProperty  = tags.PropertyTypeTag(tags.TagPropertyVPSID)
	ipdbIDProperty = tags.PropertyTypeTag(tags.TagPropertyIPDBID)
	// idProps are the properties a match stores other than art. A row that
	// stops matching, or whose game loses its IPDB link, withdraws them.
	idProps = []string{vpsIDProperty, ipdbIDProperty}
)

// ipdbIDPattern is an IPDB machine number.
var ipdbIDPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[1-9]\d{0,9}$`)
})

// originalMaker is the manufacturer VPS gives tables made for virtual
// pinball rather than copied from a real machine.
const originalMaker = "original"

// pinballTypes maps VPS's machine type onto the pinball tag.
var pinballTypes = map[string]tags.TagValue{
	"EM": tags.TagPinballElectromechanical,
	"SS": tags.TagPinballSolidState,
	"PM": tags.TagPinballMechanical,
	"DG": tags.TagPinballDigitalOnly,
}

// boards maps VPS's MPU names, folded by boardKey, onto arcade boards.
// "Intel Celeron" names a PC, not a pinball board, so it is left out.
var boards = sync.OnceValue(func() map[string]tags.TagValue {
	return map[string]tags.TagValue{
		"atari generation/system 1":        tags.TagArcadeBoardAtariPinballGen1,
		"atari generation/system 2":        tags.TagArcadeBoardAtariPinballGen2,
		"atari generation/system 3":        tags.TagArcadeBoardAtariPinballGen3,
		"bally mpu as-2518-17":             tags.TagArcadeBoardBallyAS251717,
		"bally mpu as-2518-35":             tags.TagArcadeBoardBallyAS251735,
		"bally mpu as-2518-133":            tags.TagArcadeBoardBallyAS2518133,
		"bally mpu a084-91786-ah06 (6803)": tags.TagArcadeBoardBally6803,
		"capcom a0015405":                  tags.TagArcadeBoardCapcomA0015405,
		"dataeast/sega version 1":          tags.TagArcadeBoardDataEastVersion1,
		"dataeast/sega version 2":          tags.TagArcadeBoardDataEastVersion2,
		"dataeast/sega version 3":          tags.TagArcadeBoardDataEastVersion3,
		"dataeast/sega version 3b":         tags.TagArcadeBoardDataEastVersion3B,
		"game plan mpu-2":                  tags.TagArcadeBoardGamePlanMPU2,
		"gottlieb system 1":                tags.TagArcadeBoardGottliebSystem1,
		"gottlieb system 80":               tags.TagArcadeBoardGottliebSystem80,
		"gottlieb system 80a":              tags.TagArcadeBoardGottliebSystem80A,
		"gottlieb system 80b":              tags.TagArcadeBoardGottliebSystem80B,
		"gottlieb system 3":                tags.TagArcadeBoardGottliebSystem3,
		"multimorphic p3-roc":              tags.TagArcadeBoardMultimorphicP3ROC,
		"pinheck system":                   tags.TagArcadeBoardPinheckSystem,
		"playmatic mpu 4":                  tags.TagArcadeBoardPlaymaticMPU4,
		"playmatic mpu 5":                  tags.TagArcadeBoardPlaymaticMPU5,
		"recel system iii":                 tags.TagArcadeBoardRecelSystem3,
		"sega/stern whitestar":             tags.TagArcadeBoardSegaWhitestar,
		"stern s.a.m. board system":        tags.TagArcadeBoardSternSAM,
		"stern spike system":               tags.TagArcadeBoardSternSPIKE,
		"stern spike 2 system":             tags.TagArcadeBoardSternSPIKE2,
		"stern whitestar (modified)":       tags.TagArcadeBoardSternWhitestar,
		"stern m-100 mpu":                  tags.TagArcadeBoardSternElectronicsM100,
		"stern m-200 mpu":                  tags.TagArcadeBoardSternElectronicsM200,
		"williams system 3":                tags.TagArcadeBoardWilliamsSystem3,
		"williams system 4":                tags.TagArcadeBoardWilliamsSystem4,
		"williams system 6":                tags.TagArcadeBoardWilliamsSystem6,
		"williams system 6a":               tags.TagArcadeBoardWilliamsSystem6A,
		"williams system 7":                tags.TagArcadeBoardWilliamsSystem7,
		"williams system 8":                tags.TagArcadeBoardWilliamsSystem8,
		"williams system 9":                tags.TagArcadeBoardWilliamsSystem9,
		"williams system 11":               tags.TagArcadeBoardWilliamsSystem11,
		"williams system 11a":              tags.TagArcadeBoardWilliamsSystem11A,
		"williams system 11b":              tags.TagArcadeBoardWilliamsSystem11B,
		"williams system 11c":              tags.TagArcadeBoardWilliamsSystem11C,
		"williams wpc (alpha numeric)":     tags.TagArcadeBoardWilliamsWPCAlpha,
		"williams wpc (dot matrix)":        tags.TagArcadeBoardWilliamsWPCDotMatrix,
		"williams wpc (fliptronics 1)":     tags.TagArcadeBoardWilliamsWPCFliptronics1,
		"williams wpc (fliptronics 2)":     tags.TagArcadeBoardWilliamsWPCFliptronics2,
		"williams wpc (dcs)":               tags.TagArcadeBoardWilliamsWPCDCS,
		"williams wpc security (wpc-s)":    tags.TagArcadeBoardWilliamsWPCS,
		"williams wpc-95":                  tags.TagArcadeBoardWilliamsWPC95,
		"zaccaria generation 1":            tags.TagArcadeBoardZaccariaGen1,
		"zaccaria generation 2":            tags.TagArcadeBoardZaccariaGen2,
	}
})

// boardKey folds case and spacing out of an MPU name.
func boardKey(raw string) string {
	return strings.ToLower(strings.Join(strings.Fields(raw), " "))
}

// tagValue is one tag a theme maps to.
type tagValue struct {
	t tags.TagType
	v tags.TagValue
}

// themeTags maps VPS themes, folded by lookupKey, that the vocabulary's own
// theme names do not cover. They are checked first. An empty list drops the
// theme: "Pinball" is every table.
// TODO: Recreation, Relaxation, Happiness, Fictional, People, Nostalgia,
// Hypergamy, Audiovisual Immersion and Activities have no value; a mood type
// would take Relaxation and Happiness.
var themeTags = sync.OnceValue(func() map[string][]tagValue {
	return map[string][]tagValue{
		"movie":               {{tags.TagTypeBased, tags.TagBasedMovie}},
		"tvshow":              {{tags.TagTypeBased, tags.TagBasedTV}},
		"televisionseries":    {{tags.TagTypeBased, tags.TagBasedTV}},
		"television":          {{tags.TagTypeBased, tags.TagBasedTV}},
		"videogame":           {{tags.TagTypeBased, tags.TagBasedVideoGame}},
		"gameconsole":         {{tags.TagTypeBased, tags.TagBasedVideoGame}},
		"animation":           {{tags.TagTypeBased, tags.TagBasedCartoon}},
		"cartoon":             {{tags.TagTypeBased, tags.TagBasedCartoon}},
		"comics":              {{tags.TagTypeBased, tags.TagBasedComics}},
		"anime":               {{tags.TagTypeBased, tags.TagBasedManganime}},
		"celebrities":         {{tags.TagTypeBased, tags.TagBasedCelebrity}},
		"toyfranchise":        {{tags.TagTypeBased, tags.TagBasedToy}},
		"licensedtheme":       {{tags.TagTypeBased, tags.TagBasedBased}},
		"licensed":            {{tags.TagTypeBased, tags.TagBasedBased}},
		"fictionalcharacters": {{tags.TagTypeBased, tags.TagBasedBased}},
		"tribute":             {{tags.TagTypeBased, tags.TagBasedBased}},
		"psychedelic":         {{tags.TagTypeArt, tags.TagArtPsychedelic}},
		"psychedelicart":      {{tags.TagTypeArt, tags.TagArtPsychedelic}},
		"flowerpower":         {{tags.TagTypeArt, tags.TagArtPsychedelic}},
		"lsd":                 {{tags.TagTypeArt, tags.TagArtPsychedelic}},
		"flipperless":         {{tags.TagTypePinball, tags.TagPinballFlipperless}},
		"bagatelle":           {{tags.TagTypePinball, tags.TagPinballFlipperless}},
		"testing": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameTest},
		},
		"calibration": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameTest},
		},
		"example": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameEducational},
		},
		"tutorial": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameEducational},
		},
		"educational": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameEducational},
		},
		"talkingclock": {
			{tags.TagTypeGenre, tags.TagGameGenreNotAGame}, {tags.TagTypeGenre, tags.TagGameGenreNotAGameApplication},
		},
		"pokemon": {{tags.TagTypeSearch, tags.TagSearchFranchisePokemon}},
		"pinball": {},
	}
})

// themeNames maps VPS themes, folded by lookupKey, that stand for several of
// the vocabulary's themes, each named as the vocabulary names it.
var themeNames = map[string][]string{
	"futuristicracing": {"Racing", "Science Fiction"},
	"chariotracing":    {"Racing", "Rome"},
	"lasvegas":         {"Las Vegas", "Gambling"},
}

// themeDesigners are VPS themes that name a designer.
var themeDesigners = map[string]bool{"harrymabs": true}

// lookupKey folds case, spacing and punctuation out of a name.
func lookupKey(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 0x7f {
			_, _ = b.WriteRune(r)
		}
	}
	return b.String()
}

// tagSet collects valid tags without repeats; a single-value type keeps its
// first value.
type tagSet struct {
	seen map[string]struct{}
	list []database.TagInfo
}

func (s *tagSet) add(t tags.TagType, v tags.TagValue, label string) {
	if v == "" || !tags.IsValidTagValue(t, string(v)) {
		return
	}
	key := string(t) + ":" + string(v)
	if _, dup := s.seen[key]; dup {
		return
	}
	if s.seen == nil {
		s.seen = make(map[string]struct{})
	}
	if tags.IsExclusiveType(t) {
		if _, taken := s.seen[string(t)]; taken {
			return
		}
		s.seen[string(t)] = struct{}{}
	}
	s.seen[key] = struct{}{}
	s.list = append(s.list, database.TagInfo{Type: string(t), Tag: string(v), Label: label})
}

// ipdbHosts are the hosts an IPDB machine link is read from.
var ipdbHosts = map[string]bool{"ipdb.org": true, "www.ipdb.org": true}

// ipdbID reads the machine number from an IPDB link, such as
// "https://www.ipdb.org/machine.cgi?id=4032".
func ipdbID(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		!ipdbHosts[strings.ToLower(u.Hostname())] || path.Base(u.Path) != "machine.cgi" {
		return ""
	}
	id := u.Query().Get("id")
	if !ipdbIDPattern().MatchString(id) {
		return ""
	}
	return id
}

// buildMetadata maps a game onto tags and properties. Images are added
// separately. The write carries everything VPS knows about the game, so it
// claims its tags for the scraper and withdraws earlier ones it no longer
// reports.
func (r *run) buildMetadata(g *game) *database.ScrapeWrite {
	write := &database.ScrapeWrite{
		FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages, TagSource: ScraperID,
		DropMediaProps: idProps,
	}
	var title, media tagSet
	note := func(t tags.TagType, raw string) { r.unmapped.Note(ScraperID, t, raw) }

	write.MediaProps = append(write.MediaProps, database.MediaProperty{TypeTag: vpsIDProperty, Text: g.id})
	if id := ipdbID(g.ipdbURL); id != "" {
		write.MediaProps = append(write.MediaProps, database.MediaProperty{TypeTag: ipdbIDProperty, Text: id})
	}

	if g.year > 0 {
		title.add(tags.TagTypeYear, tags.TagValue(strconv.Itoa(g.year)), "")
	}
	if g.players > 0 {
		players := tags.TagValue(strconv.Itoa(g.players))
		if tags.IsCanonicalValue(tags.TagTypePlayers, players) {
			title.add(tags.TagTypePlayers, players, "")
		} else {
			note(tags.TagTypePlayers, string(players))
		}
	}
	if g.manufacturer != "" {
		if strings.EqualFold(g.manufacturer, originalMaker) {
			media.add(tags.TagTypeRelease, tags.TagReleaseHomebrew, "")
		} else {
			title.add(tags.TagTypeDeveloper, tags.NormalizeCompanyName(g.manufacturer), g.manufacturer)
		}
	}
	title.add(tags.TagTypeGenre, tags.TagGameGenreParlorPinball, "")
	title.add(tags.TagTypeGenre, tags.TagGameGenreParlor, "")
	if g.kind != "" {
		if v, ok := pinballTypes[strings.ToUpper(g.kind)]; ok {
			title.add(tags.TagTypePinball, v, "")
		} else {
			note(tags.TagTypePinball, g.kind)
		}
	}
	if g.mpu != "" {
		if v, ok := boards()[boardKey(g.mpu)]; ok {
			title.add(tags.TagTypeArcadeBoard, v, "")
		} else {
			note(tags.TagTypeArcadeBoard, g.mpu)
		}
	}
	for _, name := range g.designers {
		title.add(tags.TagTypeDesigner, tags.NormalizePersonName(name), name)
	}
	for _, theme := range g.themes {
		r.addTheme(&title, theme)
	}
	write.TitleTags = title.list
	write.MediaTags = media.list
	return write
}

// addTheme maps one VPS theme onto tags.
func (r *run) addTheme(title *tagSet, theme string) {
	key := lookupKey(theme)
	if values, ok := themeTags()[key]; ok {
		for _, tv := range values {
			title.add(tv.t, tv.v, "")
		}
		return
	}
	if names, ok := themeNames[key]; ok {
		for _, name := range names {
			if v, found := tags.LookupTheme(name); found {
				for _, tv := range tags.WithThemeParent(v) {
					title.add(tags.TagTypeTheme, tv, "")
				}
			}
		}
		return
	}
	if themeDesigners[key] {
		title.add(tags.TagTypeDesigner, tags.NormalizePersonName(theme), theme)
		return
	}
	if v, found := tags.LookupTheme(theme); found {
		for _, tv := range tags.WithThemeParent(v) {
			title.add(tags.TagTypeTheme, tv, "")
		}
		return
	}
	// Themes in neither table nor the vocabulary are dropped.
	r.unmapped.Note(ScraperID, tags.TagTypeTheme, theme)
}

// markDone marks a row scraped, for the run too when it has an ID.
func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

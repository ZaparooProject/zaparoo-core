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
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

const (
	// maxDescriptionLength bounds a stored description, in runes.
	maxDescriptionLength = 4000
	// maxWikipediaLength bounds a stored Wikipedia link.
	maxWikipediaLength = 512
	// themeErotic is the theme a mature set states.
	themeErotic tags.TagValue = "erotic"
)

//nolint:gochecknoglobals // Compiled once.
var (
	// yearPattern accepts a plain four-digit year.
	yearPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\d{4}$`)
	})
	// datePattern reads the year of a YYYY-MM-DD release date.
	datePattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d{4})-\d{2}-\d{2}`)
	})
	// digitsPattern is a Steam app ID.
	digitsPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\d{1,12}$`)
	})
)

// genreTable maps LaunchBox genres onto genre values. A genre that is a
// subject rather than a kind of game maps to a theme in genreThemes.
//
//nolint:gochecknoglobals // Static mapping table.
var genreTable = sync.OnceValue(func() map[string][]tags.TagValue {
	return map[string][]tags.TagValue{
		"action":       {tags.TagGameGenreAction},
		"adventure":    {tags.TagGameGenreAdventure},
		"shooter":      {tags.TagGameGenreShooting},
		"platform":     {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"puzzle":       {tags.TagGameGenrePuzzle},
		"role-playing": {tags.TagGameGenreRPG},
		"strategy":     {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
		"sports":       {tags.TagGameGenreSports},
		"racing":       {tags.TagGameGenreRacing},
		"education":    {tags.TagGameGenreNotAGame, tags.TagGameGenreNotAGameEducational},
		"fighting":     {tags.TagGameGenreFighting},
		"board game":   {tags.TagGameGenreBoard},
		"construction and management simulation": {
			tags.TagGameGenreSim, tags.TagGameGenreSimManagement,
		},
		"visual novel":       {tags.TagGameGenreAdventure, tags.TagGameGenreAdventureVisualNovel},
		"casino":             {tags.TagGameGenreParlor, tags.TagGameGenreParlorCasino},
		"pinball":            {tags.TagGameGenreParlor, tags.TagGameGenreParlorPinball},
		"beat 'em up":        {tags.TagGameGenreBrawler},
		"life simulation":    {tags.TagGameGenreSim, tags.TagGameGenreSimLife},
		"music":              {tags.TagGameGenreRhythm},
		"flight simulator":   {tags.TagGameGenreSim, tags.TagGameGenreSimFlight},
		"quiz":               {tags.TagGameGenreQuiz},
		"vehicle simulation": {tags.TagGameGenreSim, tags.TagGameGenreSimVehicle},
		"party":              {tags.TagGameGenreBoard, tags.TagGameGenreBoardParty},
	}
})

// genreThemes are LaunchBox genres that name a subject.
//
//nolint:gochecknoglobals // Static mapping table.
var genreThemes = map[string]string{
	"horror":  "horror",
	"sandbox": "sandbox",
	"stealth": "stealth",
}

// releaseTypes maps a ReleaseType onto a tag. Released writes nothing.
//
//nolint:gochecknoglobals // Static mapping table.
var releaseTypes = map[string]tags.CanonicalTag{
	"released":     {},
	"homebrew":     {Type: tags.TagTypeRelease, Value: tags.TagReleaseHomebrew},
	"rom hack":     {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensedHack},
	"unlicensed":   {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensed},
	"unreleased":   {Type: tags.TagTypeRelease, Value: tags.TagReleaseUnreleased},
	"dlc":          {Type: tags.TagTypeSupplement, Value: tags.TagSupplementDLC},
	"early access": {Type: tags.TagTypeRelease, Value: tags.TagReleaseEarlyAccess},
}

// controllerValues maps Mame.xml's controller names onto input values.
//
// A flight stick is an analogue stick, as MAME files it.
//
//nolint:gochecknoglobals // Static mapping table.
var controllerValues = sync.OnceValue(func() map[string][]tags.TagValue {
	return map[string][]tags.TagValue{
		"8-way joystick":              {tags.TagInputJoystick8},
		"4-way joystick":              {tags.TagInputJoystick4},
		"horizontal joystick":         {tags.TagInputJoystick2H},
		"vertical joystick":           {tags.TagInputJoystick2V},
		"4-way diagonal joystick":     {tags.TagInputJoystick4},
		"16-way joystick":             {tags.TagInputJoystick16},
		"half 8-way joystick":         {tags.TagInputJoystick5},
		"double half 8-way joysticks": {tags.TagInputJoystickDouble, tags.TagInputJoystick5},
		"triple horizontal joystick":  {tags.TagInputJoystickTriple, tags.TagInputJoystick2H},
		"triple 16-way joysticks":     {tags.TagInputJoystickTriple, tags.TagInputJoystick16},
		"generic flight stick":        {tags.TagInputStick},
		"generic mouse":               {tags.TagInputMouse},
		"generic keypad":              {tags.TagInputKeypad},
		"half 4-way joystick":         {tags.TagInputJoystick3},
		"double 8-way joysticks":      {tags.TagInputJoystickDouble, tags.TagInputJoystick8},
		"double 4-way joysticks":      {tags.TagInputJoystickDouble, tags.TagInputJoystick4},
		"double horizontal joysticks": {tags.TagInputJoystickDouble, tags.TagInputJoystick2H},
		"double vertical joysticks":   {tags.TagInputJoystickDouble, tags.TagInputJoystick2V},
		"generic keyboard":            {tags.TagInputKeyboard},
		"generic paddle":              {tags.TagInputPaddle},
		"generic light gun":           {tags.TagInputLightgun},
		"generic trackball":           {tags.TagInputTrackball},
		"generic wheel":               {tags.TagInputWheel},
	}
})

// mameStatus maps a set's driver status onto its mamestatus value.
//
//nolint:gochecknoglobals // Static mapping table.
var mameStatus = map[string]tags.TagValue{
	"good":        tags.TagMameStatusGood,
	"imperfect":   tags.TagMameStatusImperfect,
	"preliminary": tags.TagMameStatusPreliminary,
}

// skipCompanies are company values that name no company.
//
//nolint:gochecknoglobals // Static lookup set.
var skipCompanies = map[string]struct{}{
	"<unknown>": {},
	"unknown":   {},
	"bootleg":   {},
}

// writeBuilder collects one row's tags, keeping each distinct. A value the
// vocabulary would refuse is reported rather than written.
type writeBuilder struct {
	write    *database.ScrapeWrite
	seen     map[string]struct{}
	types    map[tags.TagType]bool
	unmapped *scraper.UnmappedValues
}

func (b *writeBuilder) note(tagType tags.TagType, raw string) {
	if b.unmapped != nil && raw != "" {
		b.unmapped.Note(ScraperID, tagType, raw)
	}
}

func (b *writeBuilder) add(
	target *[]database.TagInfo, dest string, tagType tags.TagType, value tags.TagValue, label string,
) {
	if value == "" {
		return
	}
	if !tags.IsValidTagValue(tagType, string(value)) {
		b.note(tagType, string(value))
		return
	}
	// Title and media tags are stored apart, so each keeps its own copy.
	key := dest + "|" + string(tagType) + ":" + string(value)
	if _, dup := b.seen[key]; dup {
		return
	}
	b.seen[key] = struct{}{}
	b.types[tagType] = true
	*target = append(*target, database.TagInfo{Type: string(tagType), Tag: string(value), Label: label})
}

func (b *writeBuilder) title(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.TitleTags, "title", tagType, value, "")
}

func (b *writeBuilder) media(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.MediaTags, "media", tagType, value, "")
}

func (b *writeBuilder) titleProp(property tags.TagValue, text string) {
	if text == "" {
		return
	}
	b.write.TitleProps = append(b.write.TitleProps, database.MediaProperty{
		TypeTag: tags.PropertyTypeTag(property), Text: text,
	})
}

// buildMetadata maps a matched game, and an arcade row's MAME set when
// Mame.xml lists it, onto a write. archive is true for a set archive MAME
// runs, false for a MiSTer descriptor, whose driver status means nothing.
//
// What the record says about the game goes to the title; what the set says
// about itself goes to the media row.
func buildMetadata(
	g *game, set string, m *mameRec, archive bool, unmapped *scraper.UnmappedValues,
) *database.ScrapeWrite {
	b := &writeBuilder{
		write:    &database.ScrapeWrite{TagSource: ScraperID},
		seen:     make(map[string]struct{}),
		types:    make(map[tags.TagType]bool),
		unmapped: unmapped,
	}
	gameTags(b, &g.rec)
	if m != nil {
		mameTitleTags(b, m)
		mameSetTags(b, m, set, archive)
	}
	b.titleProp(tags.TagPropertyDescription, g.rec.Overview)
	b.titleProp(tags.TagPropertyLaunchBoxID, strconv.FormatInt(g.id, 10))
	if steam := strings.TrimSpace(g.rec.SteamAppID); digitsPattern().MatchString(steam) && steam != "0" {
		b.titleProp(tags.TagPropertySteamID, steam)
	}
	if link := strings.TrimSpace(g.rec.WikipediaURL); validWikipedia(link) {
		b.titleProp(tags.TagPropertyWikipedia, link)
	}
	if set != "" {
		b.write.MediaProps = append(b.write.MediaProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(tags.TagPropertyMAMESetName), Text: set,
		})
	}
	return b.write
}

func gameTags(b *writeBuilder, g *gameRec) {
	if year := releaseYear(g); year != "" {
		b.title(tags.TagTypeYear, tags.TagValue(year))
	}
	company(b, tags.TagTypeDeveloper, g.Developer)
	company(b, tags.TagTypePublisher, g.Publisher)
	for _, raw := range strings.Split(g.Genres, ";") {
		genre(b, strings.TrimSpace(raw))
	}
	players(b, g.MaxPlayers)
	if strings.EqualFold(strings.TrimSpace(g.Cooperative), "true") {
		b.title(tags.TagTypePlayers, tags.TagPlayersCoop)
	}
	if rel := strings.ToLower(strings.TrimSpace(g.ReleaseType)); rel != "" {
		if t, ok := releaseTypes[rel]; ok {
			b.title(t.Type, t.Value)
		} else {
			b.note(tags.TagTypeRelease, strings.TrimSpace(g.ReleaseType))
		}
	}
	ageRating(b, g.ESRB)
	if r, ok := rating(g.CommunityRating, g.CommunityRatingCount); ok {
		b.title(tags.TagTypeRating, tags.TagValue(strconv.Itoa(r)))
	}
}

// releaseYear is the year of the release date, else the release year.
func releaseYear(g *gameRec) string {
	if m := datePattern().FindStringSubmatch(strings.TrimSpace(g.ReleaseDate)); m != nil {
		return m[1]
	}
	if year := strings.TrimSpace(g.ReleaseYear); yearPattern().MatchString(year) {
		return year
	}
	return ""
}

// company writes a developer or publisher. Each field names one company;
// the source's spelling is kept as the label.
func company(b *writeBuilder, tagType tags.TagType, raw string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return
	}
	if _, skip := skipCompanies[strings.ToLower(name)]; skip {
		return
	}
	b.add(&b.write.TitleTags, "title", tagType, tags.NormalizeCompanyName(name), name)
}

func genre(b *writeBuilder, raw string) {
	if raw == "" {
		return
	}
	k := strings.ToLower(raw)
	if values, ok := genreTable()[k]; ok {
		for _, v := range values {
			b.title(tags.TagTypeGenre, v)
		}
		return
	}
	if name, ok := genreThemes[k]; ok {
		theme(b, name)
		return
	}
	if k == "compilation" {
		b.title(tags.TagTypeMultigame, tags.TagMultigameCompilation)
		return
	}
	if k == "mmo" {
		b.title(tags.TagTypePlayers, tags.TagPlayersMMO)
		return
	}
	b.note(tags.TagTypeGenre, raw)
}

func theme(b *writeBuilder, name string) {
	value, ok := tags.LookupTheme(name)
	if !ok {
		b.note(tags.TagTypeTheme, name)
		return
	}
	for _, v := range tags.WithThemeParent(value) {
		b.title(tags.TagTypeTheme, v)
	}
}

// players writes the most players a game takes.
func players(b *writeBuilder, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		b.note(tags.TagTypePlayers, raw)
		return
	}
	b.title(tags.TagTypePlayers, tags.TagValue(strconv.Itoa(n)))
}

// ageRating writes an ESRB rating, which LaunchBox spells "T - Teen".
// "Not Rated" and "RP - Rating Pending" say nothing.
func ageRating(b *writeBuilder, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "not rated") {
		return
	}
	code, _, _ := strings.Cut(raw, " - ")
	code = strings.TrimSpace(code)
	if strings.EqualFold(code, "RP") {
		return
	}
	if strings.EqualFold(code, "K-A") {
		code = "KA"
	}
	if value, ok := tags.LookupAgeRating("ESRB", code); ok {
		b.title(tags.TagTypeAgeRating, value)
		return
	}
	b.note(tags.TagTypeAgeRating, raw)
}

// rating turns a 0 to 5 community rating into a 1 to 100 rating. A game no
// one rated has none.
func rating(raw, count string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(count))
	if err != nil || n <= 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || v <= 0 || v > 5 {
		return 0, false
	}
	r := int(math.Round(v * 20))
	return min(max(r, 1), 100), true
}

// validWikipedia accepts an https link to a Wikipedia article.
func validWikipedia(link string) bool {
	if link == "" || len(link) > maxWikipediaLength {
		return false
	}
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "wikipedia.org" || strings.HasSuffix(host, ".wikipedia.org")
}

// mameTitleTags fills in what the game record left out from the set: its
// genre, players, year and companies, each only when the record gave none of
// that kind. A mature set always writes its theme.
func mameTitleTags(b *writeBuilder, m *mameRec) {
	hadGenre := b.types[tags.TagTypeGenre]
	genres, mature, known := arcadedb.CategoryGenres(m.Genre)
	if !known {
		b.note(tags.TagTypeGenre, strings.TrimSpace(m.Genre))
	}
	if !hadGenre {
		for _, v := range genres {
			b.title(tags.TagTypeGenre, v)
		}
	}
	if mature || strings.EqualFold(strings.TrimSpace(m.IsMature), "true") {
		b.title(tags.TagTypeTheme, themeErotic)
	}
	if !b.types[tags.TagTypePlayers] {
		values, ok := arcadedb.PlayerModes(m.PlayMode)
		if !ok {
			b.note(tags.TagTypePlayers, strings.TrimSpace(m.PlayMode))
		}
		for _, v := range values {
			b.title(tags.TagTypePlayers, v)
		}
	}
	if year := strings.TrimSpace(m.Year); !b.types[tags.TagTypeYear] && yearPattern().MatchString(year) {
		b.title(tags.TagTypeYear, tags.TagValue(year))
	}
	if !b.types[tags.TagTypeDeveloper] {
		company(b, tags.TagTypeDeveloper, m.Developer)
	}
	if !b.types[tags.TagTypePublisher] {
		company(b, tags.TagTypePublisher, m.Publisher)
	}
	if series := strings.TrimSpace(m.Series); series != "" {
		if value, ok := tags.LookupFranchise(series); ok {
			b.title(tags.TagTypeSearch, value)
		} else {
			// TODO: series the franchise list lacks are not written.
			b.note(tags.TagTypeSearch, series)
		}
	}
	for _, name := range m.controllers {
		values, ok := controllerValues()[strings.ToLower(name)]
		if !ok {
			b.note(tags.TagTypeInput, name)
			continue
		}
		for _, v := range values {
			b.title(tags.TagTypeInput, v)
		}
	}
}

// mameSetTags writes what a set says about itself: its parent, language,
// whether it is a bootleg or hack, and, for an archive MAME runs, its driver
// status.
func mameSetTags(b *writeBuilder, m *mameRec, set string, archive bool) {
	if parent := strings.ToLower(strings.TrimSpace(m.CloneOf)); parent != "" && parent != set {
		b.media(tags.TagTypeMameParent, tags.TagValue(parent))
	}
	for _, name := range strings.Split(m.Language, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if value, ok := tags.LookupLanguageWord(name); ok {
			b.media(tags.TagTypeLang, value)
		} else {
			b.note(tags.TagTypeLang, name)
		}
	}
	if strings.EqualFold(strings.TrimSpace(m.IsBootleg), "true") {
		b.media(tags.TagTypeUnlicensed, tags.TagUnlicensedBootleg)
	}
	if strings.EqualFold(strings.TrimSpace(m.IsHack), "true") {
		b.media(tags.TagTypeUnlicensed, tags.TagUnlicensedHack)
	}
	status := strings.ToLower(strings.TrimSpace(m.Status))
	if !archive || status == "" {
		return
	}
	if value, ok := mameStatus[status]; ok {
		b.media(tags.TagTypeMameStatus, value)
	} else {
		b.note(tags.TagTypeMameStatus, status)
	}
}

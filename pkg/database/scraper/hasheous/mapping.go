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

package hasheous

import (
	"html"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// maxDescriptionLength bounds a stored description, in runes.
const maxDescriptionLength = 4000

// igdbDetails is an IGDB game with its references resolved.
type igdbDetails struct {
	coverID      string
	screenshotID string
	artworkID    string
	developers   []string
	publishers   []string
	franchises   []string
	releases     []igdbRelease
	ageRatings   []ageRating
	game         igdbGame
	// platform is the IGDB platform of the system the file is in, which
	// picks its release year.
	platform int
}

// ageRating is an age rating's organization and level as IGDB names them.
type ageRating struct {
	org    string
	rating string
}

// IGDB genres mapped by genreContextTags, from the game's other facts.
const (
	igdbGenreRPG        = 12
	igdbGenreTactical   = 24
	igdbGenreBeatEmUp   = 25
	igdbGenreIndie      = 32
	igdbPerspectiveSide = 4
	igdbPerspective3rd  = 2
	igdbPerspectiveIso  = 3
)

// genreTags maps IGDB genre IDs onto genre values, parent first. MOBA came out
// of real-time strategy, and the vocabulary files strategy under sim.
var genreTags = map[int64][]tags.TagValue{
	2:  {tags.TagGameGenreAdventure, tags.TagGameGenreAdventurePointClick},
	4:  {tags.TagGameGenreFighting},
	5:  {tags.TagGameGenreShooting},
	7:  {tags.TagGameGenreRhythm},
	8:  {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
	9:  {tags.TagGameGenrePuzzle},
	10: {tags.TagGameGenreRacing},
	11: {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
	12: {tags.TagGameGenreRPG},
	13: {tags.TagGameGenreSim},
	14: {tags.TagGameGenreSports},
	15: {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
	16: {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
	26: {tags.TagGameGenreQuiz},
	30: {tags.TagGameGenreParlor, tags.TagGameGenreParlorPinball},
	31: {tags.TagGameGenreAdventure},
	33: {tags.TagGameGenreArcade},
	34: {tags.TagGameGenreAdventure, tags.TagGameGenreAdventureVisualNovel},
	35: {tags.TagGameGenreBoard},
	36: {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
}

// genreNames are IGDB's genre names, for the unmapped report.
var genreNames = map[int64]string{
	24: "Tactical",
}

// themeNames are IGDB's theme names, looked up in the theme vocabulary.
var themeNames = map[int64]string{
	17: "Fantasy", 18: "Science fiction", 19: "Horror", 20: "Thriller", 21: "Survival",
	22: "Historical", 23: "Stealth", 27: "Comedy", 28: "Business", 31: "Drama",
	32: "Non-fiction", 33: "Sandbox", 35: "Kids", 38: "Open world", 39: "Warfare",
	42: "Erotic", 43: "Mystery", 44: "Romance",
}

// themeGenres are IGDB themes that are genres in Core's vocabulary.
var themeGenres = map[int64][]tags.TagValue{
	1:  {tags.TagGameGenreAction},
	34: {tags.TagGameGenreNotAGame, tags.TagGameGenreNotAGameEducational},
	40: {tags.TagGameGenreBoard, tags.TagGameGenreBoardParty},
	41: {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
}

// modeTags maps IGDB game modes. Multiplayer (2) says nothing a player count
// does not, and adds nothing.
var modeTags = map[int64][]tagPair{
	1: {{Type: tags.TagTypePlayers, Value: tags.TagPlayers1}},
	3: {{Type: tags.TagTypePlayers, Value: tags.TagPlayersCoop}},
	4: {{Type: tags.TagTypePlayers, Value: tags.TagPlayersSplitscreen}},
	5: {{Type: tags.TagTypePlayers, Value: tags.TagPlayersMMO}},
	6: {
		{Type: tags.TagTypeGenre, Value: tags.TagGameGenreShooting},
		{Type: tags.TagTypeGenre, Value: tags.TagGameGenreShootingBattleRoyale},
	},
}

// perspectiveTags maps IGDB player perspectives.
var perspectiveTags = map[int64]tagPair{
	1: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveFirstperson},
	2: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveThirdperson},
	3: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveIsometric},
	4: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveSideview},
	5: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveText},
	6: {Type: tags.TagTypePerspective, Value: tags.TagPerspectiveAudio},
	7: {Type: tags.TagTypeSearch, Value: tags.TagSearchVR},
}

// datSources are the signature sources whose regions and languages describe
// the file, most trusted first.
var datSources = []string{"NoIntros", "Redump", "TOSEC", "MAMEArcade", "MAMEMess", "FBNeo", "WHDLoad"}

// idProperties maps a cross ID's source onto its property.
var idProperties = map[string]tags.TagValue{
	"IGDB":              tags.TagPropertyIGDBID,
	"TheGamesDb":        tags.TagPropertyTheGamesDBID,
	"RetroAchievements": tags.TagPropertyRetroAchievementsID,
	"GiantBomb":         tags.TagPropertyGiantBombID,
	"Steam":             tags.TagPropertySteamID,
	"GOG":               tags.TagPropertyGOGID,
	"EpicGameStore":     tags.TagPropertyEpicID,
	"Wikipedia":         tags.TagPropertyWikipedia,
	"SteamGridDb":       tags.TagPropertySteamGridDBID,
	"ScreenScraper":     tags.TagPropertyScreenScraperID,
	"LaunchBox":         tags.TagPropertyLaunchBoxID,
	"MobyGames":         tags.TagPropertyMobyGamesID,
}

// tagPair is one tag a table writes.
type tagPair struct {
	Type  tags.TagType
	Value tags.TagValue
}

// pendingRatings are age rating levels that say nothing yet.
var pendingRatings = map[string]bool{"rp": true, "testing": true, "": true}

// maxIDLength bounds a stored cross ID.
const maxIDLength = 128

// validID reports whether a cross ID is short and plain enough to store.
func validID(source, id string) bool {
	if source == "Wikipedia" {
		if len(id) > 512 {
			return false
		}
		u, err := url.Parse(id)
		return err == nil && u.Scheme == "https" && u.User == nil &&
			(u.Host == "wikipedia.org" || strings.HasSuffix(u.Host, ".wikipedia.org"))
	}
	if id == "" || len(id) > maxIDLength {
		return false
	}
	for _, c := range id {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("._:-", c) {
			return false
		}
	}
	return true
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

// tagSet collects tags without repeats. A single-value type keeps its first
// value: IGDB lists every developer and publisher, and the store refuses two
// values of such a type.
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
	if tags.IsExclusiveType(t) {
		if _, taken := s.seen[string(t)]; taken {
			return
		}
		s.seen[string(t)] = struct{}{}
	}
	s.seen[key] = struct{}{}
	s.list = append(s.list, database.TagInfo{Type: string(t), Tag: string(v), Label: label})
}

// propSet collects properties, one per type.
type propSet struct {
	seen map[string]struct{}
	list []database.MediaProperty
}

func (s *propSet) add(v tags.TagValue, text string) {
	typeTag := tags.PropertyTypeTag(v)
	if text == "" {
		return
	}
	if _, dup := s.seen[typeTag]; dup {
		return
	}
	if s.seen == nil {
		s.seen = make(map[string]struct{})
	}
	s.seen[typeTag] = struct{}{}
	s.list = append(s.list, database.MediaProperty{TypeTag: typeTag, Text: text})
}

// percent rounds a 0-100 score, reporting false outside that range.
func percent(v *float64) (string, bool) {
	if v == nil || math.IsNaN(*v) || *v <= 0 || *v > 100 {
		return "", false
	}
	return strconv.Itoa(int(math.Round(*v))), true
}

// sortedKeys returns a map's keys in order, so tags come out the same way
// every run.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// datRegion maps a DAT country entry, trying its name before its code:
// Hasheous writes Asia as "AS", which is also a country code.
func datRegion(code, name string) (tags.TagValue, bool) {
	if v, ok := tags.LookupRegionWord(name); ok {
		return v, true
	}
	if strings.EqualFold(code, "World") {
		return tags.TagRegionWorld, true
	}
	return tags.LookupRegionWord(code)
}

// buildMetadata maps a hash match and an IGDB game, either of which may be
// nil, onto title and media tags and properties. Images are added
// separately.
func (r *run) buildMetadata(reply *lookupReply, game *igdbDetails) *database.ScrapeWrite {
	write := &database.ScrapeWrite{}
	var title, media tagSet
	var props propSet
	note := func(t tags.TagType, raw string) { r.unmapped.Note(ScraperID, t, raw) }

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

	year := ""
	addYear := func(y string) {
		if len(y) < 4 {
			return
		}
		y = y[:4]
		if tags.IsValidTagValue(tags.TagTypeYear, y) && (year == "" || y < year) {
			year = y
		}
	}

	if reply != nil {
		if int64(reply.ID) > 0 {
			props.add(tags.TagPropertyHasheousID, strconv.FormatInt(int64(reply.ID), 10))
		}
		if reply.Publisher != nil {
			addCompany(tags.TagTypePublisher, reply.Publisher.Name)
		}
		for _, sigs := range reply.Signatures {
			for i := range sigs {
				addYear(strings.TrimSpace(sigs[i].Game.Year))
			}
		}
		if reply.Signature != nil {
			addYear(strings.TrimSpace(reply.Signature.Game.Year))
		}
		r.fileTags(reply, &media)
		for i := range reply.Metadata {
			m := &reply.Metadata[i]
			if !strings.EqualFold(m.ObjectType, "Game") || !m.mapped() {
				continue
			}
			id := strings.TrimSpace(string(m.ID))
			prop, known := idProperties[m.Source]
			switch {
			case known && validID(m.Source, id):
				props.add(prop, id)
			case known:
				note(tags.TagTypeSearch, m.Source+" ID")
			default:
				// Libretro's ID names an entry in its database files, with no
				// page to link to, so it and any new source are noted.
				note(tags.TagTypeSearch, m.Source+" ID")
			}
		}
		for i := range reply.Attributes {
			switch name := reply.Attributes[i].AttributeName; name {
			case "AIDescription", "LogoAttribution", "Logo":
				// AI descriptions are left out by decision; the logo is
				// downloaded with the media.
			case "VIMMManualId":
				// vimm.net blocks automated downloads, and ScreenScraper
				// supplies manuals.
			default:
				note(tags.TagTypeSearch, "attribute "+name)
			}
		}
	}

	if game != nil {
		g := &game.game
		if g.ID > 0 {
			props.add(tags.TagPropertyIGDBID, strconv.FormatInt(int64(g.ID), 10))
		}
		addYear(releaseYear(game, media.list, g.FirstReleaseDate.year()))
		for _, name := range game.developers {
			addCompany(tags.TagTypeDeveloper, name)
		}
		for _, name := range game.publishers {
			addCompany(tags.TagTypePublisher, name)
		}
		for _, id := range g.Genres.ids() {
			values, ok := genreTags[id]
			if !ok {
				var pairs []tagPair
				pairs, ok = genreContextTags(g, id)
				for _, p := range pairs {
					title.add(p.Type, p.Value, "")
				}
			}
			if !ok {
				note(tags.TagTypeGenre, igdbName(genreNames, id))
			}
			for _, v := range values {
				title.add(tags.TagTypeGenre, v, "")
			}
		}
		for _, id := range g.Themes.ids() {
			if values, ok := themeGenres[id]; ok {
				for _, v := range values {
					title.add(tags.TagTypeGenre, v, "")
				}
				continue
			}
			v, ok := tags.LookupTheme(themeNames[id])
			if !ok {
				note(tags.TagTypeTheme, igdbName(themeNames, id))
				continue
			}
			for _, tv := range tags.WithThemeParent(v) {
				title.add(tags.TagTypeTheme, tv, "")
			}
		}
		for _, id := range g.GameModes.ids() {
			if id == 2 {
				continue
			}
			list, ok := modeTags[id]
			if !ok {
				note(tags.TagTypePlayers, "game mode "+strconv.FormatInt(id, 10))
			}
			for _, t := range list {
				title.add(t.Type, t.Value, "")
			}
		}
		for _, id := range g.PlayerPerspectives.ids() {
			t, ok := perspectiveTags[id]
			if !ok {
				note(tags.TagTypePerspective, "perspective "+strconv.FormatInt(id, 10))
				continue
			}
			title.add(t.Type, t.Value, "")
		}
		if v, ok := percent(g.Rating); ok && tags.IsValidTagValue(tags.TagTypeRating, v) {
			title.add(tags.TagTypeRating, tags.TagValue(v), "")
		}
		if v, ok := percent(g.AggregatedRating); ok && tags.IsValidTagValue(tags.TagTypeCriticRating, v) {
			title.add(tags.TagTypeCriticRating, tags.TagValue(v), "")
		}
		r.ageRatingTags(game.ageRatings, &title)
		for _, name := range game.franchises {
			if v, ok := tags.LookupFranchise(name); ok {
				title.add(tags.TagTypeSearch, v, "")
			} else {
				note(tags.TagTypeSearch, name)
			}
		}
		// The storyline stands in for a missing summary; it is the game's
		// plot, often with spoilers, so the summary comes first.
		text := cleanText(g.Summary)
		if text == "" {
			text = cleanText(g.Storyline)
		}
		if d := truncateRunes(text, maxDescriptionLength); d != "" {
			write.TitleProps = append(write.TitleProps, database.MediaProperty{
				TypeTag: tags.PropertyTypeTag(tags.TagPropertyDescription), Text: d,
			})
		}
		// Keywords (user-submitted words), alternative names (they come
		// after the game is matched, too late to help), game engines and
		// websites other than the IDs the metadata items give are not
		// stored.
	}

	if year != "" {
		title.add(tags.TagTypeYear, tags.TagValue(year), "")
	}
	write.TitleTags = title.list
	write.MediaTags = media.list
	write.MediaProps = props.list
	return write
}

// igdbName is an IGDB ID's name for the unmapped report.
func igdbName(names map[int64]string, id int64) string {
	if name, ok := names[id]; ok {
		return name
	}
	return "IGDB " + strconv.FormatInt(id, 10)
}

// fileTags adds the regions and languages of the most trusted DAT that
// matched the file. The file names the DAT gives the matched ROM come
// first: a DAT's country and language lists can cover every release of the
// game rather than the matched file, so they are used only when no matched
// name carries a region or language.
func (r *run) fileTags(reply *lookupReply, media *tagSet) {
	var sigs []signature
	for _, source := range datSources {
		sigs = append(sigs, reply.Signatures[source]...)
		if len(sigs) > 0 {
			break
		}
	}
	if len(sigs) == 0 && reply.Signature != nil && isDATSource(reply.Signature.Rom.SignatureSource) {
		sigs = append(sigs, *reply.Signature)
	}
	if r.nameTags(sigs, media) {
		return
	}
	for i := range sigs {
		countries := sigs[i].Game.countries()
		for _, code := range sortedKeys(countries) {
			if v, ok := datRegion(code, countries[code]); ok {
				media.add(tags.TagTypeRegion, v, "")
			} else {
				r.unmapped.Note(ScraperID, tags.TagTypeRegion, code)
			}
		}
		languages := sigs[i].Game.languages()
		for _, code := range sortedKeys(languages) {
			if v, ok := tags.LookupLanguageWord(code); ok {
				media.add(tags.TagTypeLang, v, "")
			} else {
				r.unmapped.Note(ScraperID, tags.TagTypeLang, code)
			}
		}
	}
}

// nameTags adds the regions and languages the matched ROMs' DAT file names
// carry, and reports whether any did.
func (r *run) nameTags(sigs []signature, media *tagSet) bool {
	found := false
	for i := range sigs {
		name := sigs[i].Rom.Name
		name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
		if name == "" {
			continue
		}
		for _, t := range tags.ParseFilenameToCanonicalTagsForMedia(name, r.mediaType) {
			if t.Type == tags.TagTypeRegion || t.Type == tags.TagTypeLang {
				media.add(t.Type, t.Value, "")
				found = true
			}
		}
	}
	return found
}

func isDATSource(source string) bool {
	for _, s := range datSources {
		if strings.EqualFold(s, source) {
			return true
		}
	}
	return false
}

// ageRatingTags adds one rating per board; a later rating from the same
// board replaces an earlier one.
func (r *run) ageRatingTags(ratings []ageRating, title *tagSet) {
	byBoard := map[string]tags.TagValue{}
	var boards []string
	for _, a := range ratings {
		level := strings.ToLower(strings.TrimSpace(a.rating))
		if pendingRatings[level] {
			continue
		}
		// IGDB writes ClassInd as CLASS_IND.
		board := strings.ReplaceAll(strings.TrimSpace(a.org), "_", "")
		v, ok := tags.LookupAgeRating(board, a.rating)
		if !ok {
			r.unmapped.Note(ScraperID, tags.TagTypeAgeRating, a.org+":"+a.rating)
			continue
		}
		b, _, _ := strings.Cut(string(v), ":")
		if _, seen := byBoard[b]; !seen {
			boards = append(boards, b)
		}
		byBoard[b] = v
	}
	for _, b := range boards {
		title.add(tags.TagTypeAgeRating, byBoard[b], "")
	}
}

// genreContextTags maps the IGDB genres whose meaning depends on the rest of
// the game. A beat 'em up seen from the side is a brawler, one in third
// person or isometric a hack and slash, and any other only action. Tactical
// is a strategy RPG when the game is also an RPG; IGDB's strategy genres
// already say sim:strategy, so it adds nothing else. Indie is how the game
// was released, not a genre. It reports false for a genre it does not map.
func genreContextTags(g *igdbGame, id int64) ([]tagPair, bool) {
	genre := func(values ...tags.TagValue) []tagPair {
		out := make([]tagPair, 0, len(values))
		for _, v := range values {
			out = append(out, tagPair{Type: tags.TagTypeGenre, Value: v})
		}
		return out
	}
	switch id {
	case igdbGenreBeatEmUp:
		perspectives := g.PlayerPerspectives.ids()
		switch {
		case slices.Contains(perspectives, igdbPerspectiveSide):
			return genre(tags.TagGameGenreBrawler), true
		case slices.Contains(perspectives, igdbPerspective3rd), slices.Contains(perspectives, igdbPerspectiveIso):
			return genre(tags.TagGameGenreAction, tags.TagGameGenreActionHackAndSlash), true
		default:
			return genre(tags.TagGameGenreAction), true
		}
	case igdbGenreTactical:
		if slices.Contains(g.Genres.ids(), igdbGenreRPG) {
			return genre(tags.TagGameGenreRPG, tags.TagGameGenreRPGStrategy), true
		}
		return nil, false
	case igdbGenreIndie:
		return []tagPair{{Type: tags.TagTypeRelease, Value: tags.TagReleaseIndie}}, true
	default:
		return nil, false
	}
}

// igdbRegions maps a file's region values to IGDB's release regions.
//
//nolint:gochecknoglobals // Static mapping table.
var igdbRegions = map[tags.TagValue]int64{
	tags.TagRegionUS: 2, tags.TagRegionCA: 2, tags.TagRegionEU: 1, tags.TagRegionGB: 1,
	tags.TagRegionFR: 1, tags.TagRegionDE: 1, tags.TagRegionES: 1, tags.TagRegionIT: 1,
	tags.TagRegionNL: 1, tags.TagRegionSE: 1, tags.TagRegionScandinavia: 1, tags.TagRegionAU: 3,
	tags.TagRegionNZ: 4, tags.TagRegionJP: 5, tags.TagRegionCN: 6, tags.TagRegionAsia: 7,
	tags.TagRegionHK: 7, tags.TagRegionTW: 7, tags.TagRegionWorld: 8, tags.TagRegionKR: 9,
	tags.TagRegionBR: 10,
}

// releaseYear is the year a file's game came out: the earliest release on
// the file's platform in the file's regions, else on its platform anywhere,
// else IGDB's first release on any platform.
func releaseYear(game *igdbDetails, media []database.TagInfo, first string) string {
	regions := make(map[int64]bool)
	for _, t := range media {
		if t.Type == string(tags.TagTypeRegion) {
			if r, ok := igdbRegions[tags.TagValue(t.Tag)]; ok {
				regions[r] = true
			}
		}
	}
	best, bestAny := int64(0), int64(0)
	for _, rd := range game.releases {
		y := int64(rd.Year)
		if y <= 0 || game.platform == 0 || int(rd.Platform) != game.platform {
			continue
		}
		if bestAny == 0 || y < bestAny {
			bestAny = y
		}
		if regions[int64(rd.Region)] && (best == 0 || y < best) {
			best = y
		}
	}
	switch {
	case best > 0:
		return strconv.FormatInt(best, 10)
	case bestAny > 0:
		return strconv.FormatInt(bestAny, 10)
	default:
		return first
	}
}

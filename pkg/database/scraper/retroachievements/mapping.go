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

package retroachievements

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// genreTable maps RetroAchievements genres, which are free text, onto genre
// values. A game may list several, split on commas and slashes.
//
//nolint:gochecknoglobals // Static mapping table.
var genreTable = sync.OnceValue(func() map[string][]tags.TagValue {
	return map[string][]tags.TagValue{
		"action":                {tags.TagGameGenreAction},
		"action adventure":      {tags.TagGameGenreAction, tags.TagGameGenreAdventure},
		"action-adventure":      {tags.TagGameGenreAction, tags.TagGameGenreAdventure},
		"action rpg":            {tags.TagGameGenreRPG, tags.TagGameGenreRPGAction},
		"action role-playing":   {tags.TagGameGenreRPG, tags.TagGameGenreRPGAction},
		"adventure":             {tags.TagGameGenreAdventure},
		"point and click":       {tags.TagGameGenreAdventure, tags.TagGameGenreAdventurePointClick},
		"point-and-click":       {tags.TagGameGenreAdventure, tags.TagGameGenreAdventurePointClick},
		"visual novel":          {tags.TagGameGenreAdventure, tags.TagGameGenreAdventureVisualNovel},
		"survival horror":       {tags.TagGameGenreAdventure, tags.TagGameGenreAdventureSurvivalHorror},
		"text adventure":        {tags.TagGameGenreAdventure, tags.TagGameGenreAdventureText},
		"arcade":                {tags.TagGameGenreArcade},
		"beat 'em up":           {tags.TagGameGenreBrawler},
		"beat em up":            {tags.TagGameGenreBrawler},
		"brawler":               {tags.TagGameGenreBrawler},
		"board game":            {tags.TagGameGenreBoard},
		"card game":             {tags.TagGameGenreBoard, tags.TagGameGenreBoardCards},
		"chess":                 {tags.TagGameGenreBoard, tags.TagGameGenreBoardChess},
		"mahjong":               {tags.TagGameGenreBoard, tags.TagGameGenreBoardMahjong},
		"party":                 {tags.TagGameGenreBoard, tags.TagGameGenreBoardParty},
		"fighting":              {tags.TagGameGenreFighting},
		"minigames":             {tags.TagGameGenreMinigames},
		"mini-games":            {tags.TagGameGenreMinigames},
		"pinball":               {tags.TagGameGenreParlor, tags.TagGameGenreParlorPinball},
		"casino":                {tags.TagGameGenreParlor, tags.TagGameGenreParlorCasino},
		"gambling":              {tags.TagGameGenreParlor, tags.TagGameGenreParlorCasino},
		"platformer":            {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"platforming":           {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"platform":              {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"2d platforming":        {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"3d platforming":        {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"2d platformer":         {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"3d platformer":         {tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"metroidvania":          {tags.TagGameGenreAction, tags.TagGameGenreActionMetroidvania},
		"run and gun":           {tags.TagGameGenreAction, tags.TagGameGenreActionRunAndGun},
		"run 'n' gun":           {tags.TagGameGenreAction, tags.TagGameGenreActionRunAndGun},
		"hack and slash":        {tags.TagGameGenreAction, tags.TagGameGenreActionHackAndSlash},
		"maze":                  {tags.TagGameGenreAction, tags.TagGameGenreActionMaze},
		"breakout":              {tags.TagGameGenreAction, tags.TagGameGenreActionBlockbreaker},
		"roguelike":             {tags.TagGameGenreAction, tags.TagGameGenreActionRoguelite},
		"roguelite":             {tags.TagGameGenreAction, tags.TagGameGenreActionRoguelite},
		"puzzle":                {tags.TagGameGenrePuzzle},
		"quiz":                  {tags.TagGameGenreQuiz},
		"trivia":                {tags.TagGameGenreQuiz},
		"racing":                {tags.TagGameGenreRacing},
		"driving":               {tags.TagGameGenreRacing, tags.TagGameGenreRacingDriving},
		"kart racing":           {tags.TagGameGenreRacing, tags.TagGameGenreSportsKarting},
		"rpg":                   {tags.TagGameGenreRPG},
		"role-playing":          {tags.TagGameGenreRPG},
		"role-playing game":     {tags.TagGameGenreRPG},
		"role playing game":     {tags.TagGameGenreRPG},
		"jrpg":                  {tags.TagGameGenreRPG, tags.TagGameGenreRPGJapanese},
		"strategy rpg":          {tags.TagGameGenreRPG, tags.TagGameGenreRPGStrategy},
		"tactical rpg":          {tags.TagGameGenreRPG, tags.TagGameGenreRPGStrategy},
		"dungeon crawler":       {tags.TagGameGenreRPG, tags.TagGameGenreRPGDungeonCrawler},
		"rhythm":                {tags.TagGameGenreRhythm},
		"music":                 {tags.TagGameGenreRhythm},
		"shoot 'em up":          {tags.TagGameGenreShmup},
		"shoot em up":           {tags.TagGameGenreShmup},
		"shmup":                 {tags.TagGameGenreShmup},
		"shooter":               {tags.TagGameGenreShooting},
		"shooting":              {tags.TagGameGenreShooting},
		"first-person shooter":  {tags.TagGameGenreShooting, tags.TagGameGenreShootingFPS},
		"first person shooter":  {tags.TagGameGenreShooting, tags.TagGameGenreShootingFPS},
		"third-person shooter":  {tags.TagGameGenreShooting, tags.TagGameGenreShootingTPS},
		"light gun":             {tags.TagGameGenreShooting, tags.TagGameGenreShootingGallery},
		"lightgun":              {tags.TagGameGenreShooting, tags.TagGameGenreShootingGallery},
		"rail shooter":          {tags.TagGameGenreShooting, tags.TagGameGenreShootingRail},
		"simulation":            {tags.TagGameGenreSim},
		"strategy":              {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
		"real-time strategy":    {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
		"turn-based strategy":   {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
		"tactics":               {tags.TagGameGenreSim, tags.TagGameGenreSimStrategy},
		"flight simulator":      {tags.TagGameGenreSim, tags.TagGameGenreSimFlight},
		"flight simulation":     {tags.TagGameGenreSim, tags.TagGameGenreSimFlight},
		"life simulation":       {tags.TagGameGenreSim, tags.TagGameGenreSimLife},
		"dating sim":            {tags.TagGameGenreSim, tags.TagGameGenreSimDate},
		"fishing":               {tags.TagGameGenreSim, tags.TagGameGenreSimFishing},
		"management":            {tags.TagGameGenreSim, tags.TagGameGenreSimManagement},
		"god game":              {tags.TagGameGenreSim, tags.TagGameGenreSimGod},
		"vehicle simulation":    {tags.TagGameGenreSim, tags.TagGameGenreSimVehicle},
		"sports":                {tags.TagGameGenreSports},
		"baseball":              {tags.TagGameGenreSports, tags.TagGameGenreSportsBaseball},
		"basketball":            {tags.TagGameGenreSports, tags.TagGameGenreSportsBasketball},
		"boxing":                {tags.TagGameGenreSports, tags.TagGameGenreSportsBoxing},
		"football":              {tags.TagGameGenreSports, tags.TagGameGenreSportsFootball},
		"golf":                  {tags.TagGameGenreSports, tags.TagGameGenreSportsGolf},
		"hockey":                {tags.TagGameGenreSports, tags.TagGameGenreSportsHockey},
		"ice hockey":            {tags.TagGameGenreSports, tags.TagGameGenreSportsHockey},
		"soccer":                {tags.TagGameGenreSports, tags.TagGameGenreSportsSoccer},
		"tennis":                {tags.TagGameGenreSports, tags.TagGameGenreSportsTennis},
		"wrestling":             {tags.TagGameGenreSports, tags.TagGameGenreSportsWrestling},
		"skateboarding":         {tags.TagGameGenreSports, tags.TagGameGenreSportsSkateboarding},
		"snowboarding":          {tags.TagGameGenreSports, tags.TagGameGenreSportsSnowboarding},
		"educational":           {tags.TagGameGenreNotAGame, tags.TagGameGenreNotAGameEducational},
		"education":             {tags.TagGameGenreNotAGame, tags.TagGameGenreNotAGameEducational},
		"edutainment":           {tags.TagGameGenreNotAGame, tags.TagGameGenreNotAGameEducational},
		"compilation":           nil,
		"miscellaneous":         nil,
		"misc":                  nil,
		"other":                 nil,
		"n/a":                   nil,
		"none":                  nil,
		"unknown":               nil,
		"various":               nil,
		"puzzle-platformer":     {tags.TagGameGenrePuzzle, tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"puzzle platformer":     {tags.TagGameGenrePuzzle, tags.TagGameGenreAction, tags.TagGameGenreActionPlatformer},
		"vertical shmup":        {tags.TagGameGenreShmup, tags.TagGameGenreShmupVertical},
		"horizontal shmup":      {tags.TagGameGenreShmup, tags.TagGameGenreShmupHorizontal},
		"vertical shoot 'em up": {tags.TagGameGenreShmup, tags.TagGameGenreShmupVertical},
	}
})

// genreThemes are genres that name a subject rather than a kind of game.
//
//nolint:gochecknoglobals // Static mapping table.
var genreThemes = map[string]string{
	"horror":  "horror",
	"stealth": "stealth",
	"sandbox": "sandbox",
}

// titleLabel is a tilde-wrapped label RetroAchievements puts in a title,
// such as "~Hack~". Labels can stack and can appear anywhere in the title.
var titleLabel = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`~([^~]{1,32})~`)
})

// subsetPattern marks a subset, an extra achievement set for a game that is
// listed as its own entry: "Game [Subset - Bonus]".
var subsetPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)\[\s*subset\b[^\]]*\]`)
})

// homebrewConsoles are the consoles RetroAchievements counts every game of
// as homebrew: Arduboy, WASM-4 and Uzebox.
//
//nolint:gochecknoglobals // Static lookup set.
var homebrewConsoles = map[int]struct{}{71: {}, 72: {}, 80: {}}

// retiredLabel is the tilde label RetroAchievements gives a retired game
// page, to sort it last.
const retiredLabel = "z"

// prefixTags maps the tilde labels onto file tags.
//
//nolint:gochecknoglobals // Static mapping table.
var prefixTags = map[string]tags.CanonicalTag{
	"hack":       {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensedHack},
	"homebrew":   {Type: tags.TagTypeRelease, Value: tags.TagReleaseHomebrew},
	"prototype":  {Type: tags.TagTypeUnfinished, Value: tags.TagUnfinishedProto},
	"demo":       {Type: tags.TagTypeUnfinished, Value: tags.TagUnfinishedDemo},
	"unlicensed": {Type: tags.TagTypeUnlicensed, Value: tags.TagUnlicensed},
}

// yearPattern finds a four-digit year in a release date, which the server
// writes either as "1992-06-02" or as "June 2, 1992".
var yearPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`\b(1[89]\d\d|20\d\d)\b`)
})

// splitTitle returns a title, with HTML entities decoded, without its tilde
// labels, and the labels lowercased.
func splitTitle(raw string) (title string, labels []string) {
	raw = html.UnescapeString(raw)
	matches := titleLabel().FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return strings.TrimSpace(raw), nil
	}
	labels = make([]string, 0, len(matches))
	for _, m := range matches {
		labels = append(labels, strings.ToLower(strings.TrimSpace(m[1])))
	}
	return strings.Join(strings.Fields(titleLabel().ReplaceAllString(raw, " ")), " "), labels
}

// isSubset reports whether an entry is a subset, never matched by title.
func isSubset(title string) bool {
	return subsetPattern().MatchString(title)
}

func cleanText(s flexString) string {
	return strings.TrimSpace(html.UnescapeString(string(s)))
}

// tagSet collects tags without repeats; a single-value type keeps its first
// value.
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

// totalsProps are the achievement totals a match stores.
var totalsProps = []string{
	tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsCount),
	tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsPoints),
}

// matchProps are every property a match stores other than art and hashes.
var matchProps = append([]string{tags.PropertyTypeTag(tags.TagPropertyRetroAchievementsID)}, totalsProps...)

func prop(v tags.TagValue, text string) database.MediaProperty {
	return database.MediaProperty{TypeTag: tags.PropertyTypeTag(v), Text: text}
}

// buildMetadata maps a matched entry and its details, which may be nil when
// they could not be read, onto tags and properties. Images are added
// separately. No personal progress is stored: the counts are the set's.
func (r *run) buildMetadata(entry *listEntry, game *gameDetails) *database.ScrapeWrite {
	// The totals are withdrawn when the entry no longer has them, such as a
	// dump the set does not support.
	write := &database.ScrapeWrite{DropMediaProps: totalsProps}
	var title, media tagSet
	note := func(t tags.TagType, raw string) { r.unmapped.Note(ScraperID, t, raw) }

	write.MediaProps = append(write.MediaProps,
		prop(tags.TagPropertyRetroAchievementsID, strconv.FormatInt(int64(entry.ID), 10)))
	if entry.NumAchievements > 0 {
		media.add(tags.TagTypeAchievements, tags.TagAchievementsRetroAchievements, "")
		write.MediaProps = append(write.MediaProps,
			prop(tags.TagPropertyRetroAchievementsCount, strconv.FormatInt(int64(entry.NumAchievements), 10)))
		if entry.Points > 0 {
			write.MediaProps = append(write.MediaProps,
				prop(tags.TagPropertyRetroAchievementsPoints, strconv.FormatInt(int64(entry.Points), 10)))
		}
	}
	if _, ok := homebrewConsoles[int(entry.ConsoleID)]; ok {
		media.add(tags.TagTypeRelease, tags.TagReleaseHomebrew, "")
	}
	_, labels := splitTitle(string(entry.Title))
	for _, label := range labels {
		if label == "test kit" {
			// A test kit exercises hardware rather than being a game.
			title.add(tags.TagTypeGenre, tags.TagGameGenreNotAGame, "")
			title.add(tags.TagTypeGenre, tags.TagGameGenreNotAGameTest, "")
			continue
		}
		t, ok := prefixTags[label]
		if !ok {
			// "~Z~" marks a retired game page, which says nothing about the
			// game; RetroAchievements has no other labels.
			if label == retiredLabel {
				continue
			}
			note(tags.TagTypeRelease, "~"+label+"~")
			continue
		}
		media.add(t.Type, t.Value, "")
	}

	if game != nil {
		addCompany := func(t tags.TagType, raw flexString) {
			for _, name := range splitList(cleanText(raw)) {
				v := tags.NormalizeCompanyName(name)
				if tags.IsValidTagValue(t, string(v)) {
					title.add(t, v, name)
				}
			}
		}
		addCompany(tags.TagTypePublisher, game.Publisher)
		addCompany(tags.TagTypeDeveloper, game.Developer)
		for _, g := range splitList(cleanText(game.Genre)) {
			key := strings.ToLower(g)
			if values, ok := genreTable()[key]; ok {
				for _, v := range values {
					title.add(tags.TagTypeGenre, v, "")
				}
				continue
			}
			if theme, ok := genreThemes[key]; ok {
				if v, found := tags.LookupTheme(theme); found {
					for _, tv := range tags.WithThemeParent(v) {
						title.add(tags.TagTypeTheme, tv, "")
					}
					continue
				}
			}
			// Genres not in the table are dropped.
			note(tags.TagTypeGenre, g)
		}
		if m := yearPattern().FindString(cleanText(game.Released)); m != "" &&
			tags.IsValidTagValue(tags.TagTypeYear, m) {
			title.add(tags.TagTypeYear, tags.TagValue(m), "")
		}
	}
	write.TitleTags = title.list
	write.MediaTags = media.list
	return write
}

// splitList splits a free-text list on commas and slashes.
func splitList(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '/' })
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

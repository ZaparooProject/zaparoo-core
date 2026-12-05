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

package kodilib

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
)

const (
	// maxCastTags is how many billed actors become cast tags. The full cast
	// is kept in the cast property.
	maxCastTags = 15
	// maxDescriptionLength bounds a stored description, in bytes.
	maxDescriptionLength = 4000
	// maxCastPropertyLength bounds the stored cast list, in bytes.
	maxCastPropertyLength = 8000
)

// criticSources are Kodi rating sources that score critics' reviews, best
// first. Every Kodi rating is out of 10.
var criticSources = []string{"metacritic", "tomatometerallcritics", "tomatometertopcritics"}

// artRef is one artwork file an item offers: the media kind it is, the
// property it fills and Kodi's reference to it.
type artRef struct {
	kind     string
	property tags.TagValue
	ref      string
}

// artSlot names one key of a Kodi art map and what it becomes.
type artSlot struct {
	key      string
	kind     string
	property tags.TagValue
}

// Art keys per item kind, in download order.
//
// TODO: landscape, keyart and characterart (films and shows), season
// posters, and an album's 3D case art are not stored.
var (
	videoArt = []artSlot{
		{"poster", config.ScraperMediaPoster, tags.TagPropertyImagePoster},
		{"fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
		{"clearlogo", config.ScraperMediaWheel, tags.TagPropertyImageWheel},
		{"banner", config.ScraperMediaBanner, tags.TagPropertyImageBanner},
		{"clearart", config.ScraperMediaClearart, tags.TagPropertyImageClearart},
		{"discart", config.ScraperMediaPhysical, tags.TagPropertyImagePhysical},
	}
	// episodeArt is an episode's own still and the show art it shares.
	episodeArt = []artSlot{
		{"thumb", config.ScraperMediaThumbnail, tags.TagPropertyImageThumbnail},
		{"tvshow.poster", config.ScraperMediaPoster, tags.TagPropertyImagePoster},
		{"tvshow.fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
		{"tvshow.clearlogo", config.ScraperMediaWheel, tags.TagPropertyImageWheel},
	}
	songArt = []artSlot{
		{"thumb", config.ScraperMediaBoxart, tags.TagPropertyImageBoxart},
		{"album.thumb", config.ScraperMediaBoxart, tags.TagPropertyImageBoxart},
		{"fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
		{"artist.fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
	}
	albumArt = []artSlot{
		{"thumb", config.ScraperMediaBoxart, tags.TagPropertyImageBoxart},
		{"back", config.ScraperMediaBoxartBack, tags.TagPropertyImageBoxartBack},
		{"spine", config.ScraperMediaBoxartSide, tags.TagPropertyImageBoxartSide},
		{"discart", config.ScraperMediaPhysical, tags.TagPropertyImagePhysical},
		{"fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
		{"artist.fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
	}
	artistArt = []artSlot{
		{"thumb", config.ScraperMediaThumbnail, tags.TagPropertyImageThumbnail},
		{"fanart", config.ScraperMediaFanart, tags.TagPropertyImageFanart},
		{"clearlogo", config.ScraperMediaWheel, tags.TagPropertyImageWheel},
		{"banner", config.ScraperMediaBanner, tags.TagPropertyImageBanner},
		{"clearart", config.ScraperMediaClearart, tags.TagPropertyImageClearart},
	}
)

// artRefs lists an item's artwork in slot order. The first key that names a
// file fills a property; later keys for the same property are fallbacks.
func artRefs(art map[string]string, slots []artSlot) []artRef {
	var out []artRef
	for _, slot := range slots {
		ref := strings.TrimSpace(art[slot.key])
		if ref == "" || slices.ContainsFunc(out, func(a artRef) bool { return a.property == slot.property }) {
			continue
		}
		out = append(out, artRef{kind: slot.kind, property: slot.property, ref: ref})
	}
	return out
}

// writeBuilder collects one item's tags and properties. What describes the
// item goes to its title; what describes the file, its streams, goes to the
// media row.
type writeBuilder struct {
	write    *database.ScrapeWrite
	seen     map[string]struct{}
	unmapped *scraper.UnmappedValues
}

func newBuilder(unmapped *scraper.UnmappedValues) *writeBuilder {
	return &writeBuilder{
		write:    &database.ScrapeWrite{TagSource: ScraperID},
		seen:     make(map[string]struct{}),
		unmapped: unmapped,
	}
}

func (b *writeBuilder) note(tagType tags.TagType, raw string) {
	if b.unmapped != nil && strings.TrimSpace(raw) != "" {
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

// name adds a free-text tag, keeping the source's spelling as its label.
func (b *writeBuilder) name(tagType tags.TagType, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	value := tags.NormalizePersonName(raw)
	if value == "" {
		b.note(tagType, raw)
		return
	}
	b.add(&b.write.TitleTags, tagType, value, raw)
}

func (b *writeBuilder) names(tagType tags.TagType, raws []string) {
	for _, raw := range raws {
		b.name(tagType, raw)
	}
}

// company adds a studio or record label as a credit.
func (b *writeBuilder) company(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	value := tags.NormalizeCompanyName(raw)
	if value == "" {
		b.note(tags.TagTypeCredit, raw)
		return
	}
	b.add(&b.write.TitleTags, tags.TagTypeCredit, value, raw)
}

func (b *writeBuilder) titleProp(property tags.TagValue, text string) {
	if text = strings.TrimSpace(text); text != "" {
		b.write.TitleProps = append(b.write.TitleProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(property), Text: text,
		})
	}
}

func (b *writeBuilder) description(text string) {
	b.titleProp(tags.TagPropertyDescription, truncate(strings.TrimSpace(text), maxDescriptionLength))
}

func (b *writeBuilder) year(year int) {
	if year > 0 {
		b.title(tags.TagTypeYear, tags.TagValue(strconv.Itoa(year)))
	}
}

// dateYear reads the year of a "YYYY-MM-DD" date.
func (b *writeBuilder) dateYear(date string) {
	date = strings.TrimSpace(date)
	if len(date) < 4 {
		return
	}
	if y, err := strconv.Atoi(date[:4]); err == nil {
		b.year(y)
	}
}

func (b *writeBuilder) runtime(seconds int) {
	if minutes, ok := tags.RuntimeMinutes(seconds); ok {
		b.titleProp(tags.TagPropertyRuntime, minutes)
	}
}

func (b *writeBuilder) filmGenres(genres []string) {
	for _, g := range genres {
		values, ok := tags.LookupFilmGenre(g)
		if !ok {
			// Unlisted server genres are dropped.
			b.note(tags.TagTypeFilmGenre, g)
			continue
		}
		for _, v := range values {
			b.title(tags.TagTypeFilmGenre, v)
		}
	}
}

// musicGenres writes AllMusic's genres as musicgenre and every other genre
// or style as free-text musicstyle.
func (b *writeBuilder) musicGenres(genres []string) {
	for _, g := range genres {
		if v, ok := tags.LookupMusicGenre(g); ok {
			b.title(tags.TagTypeMusicGenre, v)
			continue
		}
		b.name(tags.TagTypeMusicStyle, g)
	}
}

func (b *writeBuilder) musicMoods(moods []string) {
	for _, m := range moods {
		if v, ok := tags.LookupMusicMood(m); ok {
			b.title(tags.TagTypeMusicMood, v)
			continue
		}
		// Unlisted file-tag moods are dropped.
		b.note(tags.TagTypeMusicMood, m)
	}
}

func (b *writeBuilder) musicThemes(themes []string) {
	for _, t := range themes {
		if v, ok := tags.LookupMusicTheme(t); ok {
			b.title(tags.TagTypeMusicTheme, v)
			continue
		}
		b.note(tags.TagTypeMusicTheme, t)
	}
}

func (b *writeBuilder) certification(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	values := tags.ParseCertification(raw)
	if len(values) == 0 {
		b.note(tags.TagTypeAgeRating, raw)
	}
	for _, v := range values {
		b.title(tags.TagTypeAgeRating, v)
	}
}

func (b *writeBuilder) countries(countries []string) {
	for _, c := range countries {
		if v, ok := tags.LookupCountry(c); ok {
			b.title(tags.TagTypeCountry, v)
			continue
		}
		b.note(tags.TagTypeCountry, c)
	}
}

// percent turns a Kodi score out of 10 into a 0-100 tag value.
func percent(score float64) (tags.TagValue, bool) {
	if score <= 0 || score > 10 {
		return "", false
	}
	return tags.TagValue(strconv.Itoa(int(score*10 + 0.5))), true
}

// ratings writes the audience rating, Kodi's default rating, and a critics'
// score when a critic source rated the item.
//
// TODO: vote counts are not stored.
func (b *writeBuilder) ratings(rating float64, all map[string]kodi.Rating) {
	if rating <= 0 {
		for _, r := range all {
			if r.Default {
				rating = r.Rating
				break
			}
		}
	}
	if v, ok := percent(rating); ok {
		b.title(tags.TagTypeRating, v)
	}
	for _, source := range criticSources {
		if r, ok := all[source]; ok {
			if v, ok := percent(r.Rating); ok {
				b.title(tags.TagTypeCriticRating, v)
				return
			}
		}
	}
}

// cast writes the first maxCastTags billed actors as tags and the whole
// billed cast, one name per line, as the cast property. Roles and photos are
// dropped.
func (b *writeBuilder) cast(members []kodi.CastMember) {
	sorted := slices.Clone(members)
	slices.SortStableFunc(sorted, func(x, y kodi.CastMember) int { return x.Order - y.Order })
	var lines []string
	seen := make(map[string]struct{}, len(sorted))
	for _, m := range sorted {
		name := strings.TrimSpace(strings.ReplaceAll(m.Name, "\n", " "))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		if len(lines) < maxCastTags {
			b.name(tags.TagTypeCast, name)
		}
		lines = append(lines, name)
	}
	if len(lines) > 0 {
		b.titleProp(tags.TagPropertyCast, truncateLines(lines, maxCastPropertyLength))
	}
}

// ids writes the provider IDs Kodi keeps for a film, show or episode.
//
// TODO: IDs from other providers (anidb, trakt) are not stored.
func (b *writeBuilder) ids(unique map[string]string) {
	if id := strings.TrimSpace(unique["tmdb"]); isDigits(id) {
		b.titleProp(tags.TagPropertyTMDBID, id)
	}
	if id := strings.TrimSpace(unique["imdb"]); strings.HasPrefix(id, "tt") && isDigits(id[2:]) {
		b.titleProp(tags.TagPropertyIMDBID, id)
	}
	if id := strings.TrimSpace(unique["tvdb"]); isDigits(id) {
		b.titleProp(tags.TagPropertyTVDBID, id)
	}
}

func (b *writeBuilder) musicBrainz(id string) {
	if id = strings.TrimSpace(id); isMusicBrainzID(id) {
		b.titleProp(tags.TagPropertyMusicBrainzID, strings.ToLower(id))
	}
}

// streams writes what Kodi read from the file: its picture's resolution and
// HDR format, each sound track's channel layout and language, and each
// subtitle's language.
//
// TODO: video and audio codecs are not stored.
func (b *writeBuilder) streams(s *kodi.StreamDetails) {
	if len(s.Video) > 0 {
		v := s.Video[0]
		if value, ok := tags.ResolutionFor(v.Width, v.Height); ok {
			b.media(tags.TagTypeResolution, value)
		}
		if hdr := strings.TrimSpace(v.HDRType); hdr != "" {
			if value, ok := tags.LookupHDR(hdr); ok {
				b.media(tags.TagTypeHDR, value)
			} else {
				b.note(tags.TagTypeHDR, hdr)
			}
		}
	}
	for _, a := range s.Audio {
		if value, ok := tags.AudioChannelsFor(a.Channels); ok {
			b.media(tags.TagTypeAudioChannels, value)
		} else if a.Channels > 0 {
			// TODO: channel counts with no common layout (3, 4, 5, 10+) are dropped.
			b.note(tags.TagTypeAudioChannels, strconv.Itoa(a.Channels))
		}
		b.language(tags.TagTypeAudioLang, a.Language)
	}
	for _, sub := range s.Subtitle {
		b.language(tags.TagTypeSubtitle, sub.Language)
	}
}

func (b *writeBuilder) language(tagType tags.TagType, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if value, ok := tags.LookupLanguageCode(raw); ok {
		b.media(tagType, value)
		return
	}
	switch strings.ToLower(raw) {
	case "und", "zxx", "mul", "mis":
		return
	}
	b.note(tagType, raw)
}

// movieWrite maps a library movie.
//
// TODO: sets (collections), tags, the trailer and the original title are
// not stored.
func movieWrite(m *kodi.MovieDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.description(m.Plot)
	b.titleProp(tags.TagPropertyTagline, m.Tagline)
	b.runtime(m.Runtime)
	if m.Year > 0 {
		b.year(m.Year)
	} else {
		b.dateYear(m.Premiered)
	}
	b.filmGenres(m.Genre)
	b.certification(m.MPAA)
	b.ratings(m.Rating, m.Ratings)
	b.names(tags.TagTypeDirector, m.Director)
	b.names(tags.TagTypeWriter, m.Writer)
	b.cast(m.Cast)
	for _, s := range m.Studio {
		b.company(s)
	}
	b.countries(m.Country)
	b.ids(m.UniqueIDs)
	b.streams(&m.StreamDetails)
	return b.write, artRefs(m.Art, videoArt)
}

// showFacts writes what a show says about itself, shared with its episodes.
func showFacts(b *writeBuilder, s *kodi.TVShowDetails) {
	b.filmGenres(s.Genre)
	for _, studio := range s.Studio {
		b.company(studio)
	}
	b.certification(s.MPAA)
}

// tvShowWrite maps a library show.
//
// TODO: the show's status, episode guide and tags are not stored.
func tvShowWrite(s *kodi.TVShowDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.description(s.Plot)
	b.runtime(s.Runtime)
	if s.Year > 0 {
		b.year(s.Year)
	} else {
		b.dateYear(s.Premiered)
	}
	showFacts(b, s)
	b.ratings(s.Rating, s.Ratings)
	b.cast(s.Cast)
	b.ids(s.UniqueIDs)
	return b.write, artRefs(s.Art, videoArt)
}

// episodeWrite maps a library episode, with its show's genres, studios,
// rating and artwork. show is nil when the show is not in the library.
//
// TODO: the season and episode numbers are not stored as tags; they are in
// the path.
func episodeWrite(
	e *kodi.EpisodeDetails, show *kodi.TVShowDetails, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.description(e.Plot)
	b.runtime(e.Runtime)
	b.dateYear(e.FirstAired)
	b.ratings(e.Rating, e.Ratings)
	b.names(tags.TagTypeDirector, e.Director)
	b.names(tags.TagTypeWriter, e.Writer)
	b.cast(e.Cast)
	b.ids(e.UniqueIDs)
	b.streams(&e.StreamDetails)
	art := e.Art
	if show != nil {
		showFacts(b, show)
		// Kodi names the show's art on the episode; a show's own art map
		// fills any key the episode lacks.
		art = make(map[string]string, len(e.Art)+3)
		for k, v := range e.Art {
			art[k] = v
		}
		for _, key := range []string{"poster", "fanart", "clearlogo"} {
			if art["tvshow."+key] == "" {
				art["tvshow."+key] = show.Art[key]
			}
		}
	}
	return b.write, artRefs(art, episodeArt)
}

// songWrite maps a library song.
//
// TODO: the song's comment, track and disc numbers and its length are not
// stored; whole minutes are too coarse for a song.
func songWrite(s *kodi.SongDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.year(s.Year)
	b.musicGenres(s.Genre)
	b.musicMoods(s.Mood)
	b.names(tags.TagTypeArtist, s.Artist)
	b.names(tags.TagTypeAlbumArtist, s.AlbumArtist)
	b.name(tags.TagTypeAlbum, s.Album)
	b.musicBrainz(s.MusicBrainzTrackID)
	return b.write, artRefs(s.Art, songArt)
}

// albumWrite maps a library album.
//
// TODO: the release type (album or single) is not stored.
func albumWrite(a *kodi.AlbumDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.description(a.Description)
	b.year(a.Year)
	b.musicGenres(a.Genre)
	for _, style := range a.Style {
		b.name(tags.TagTypeMusicStyle, style)
	}
	b.musicMoods(a.Mood)
	b.musicThemes(a.Theme)
	b.names(tags.TagTypeAlbumArtist, a.Artist)
	b.name(tags.TagTypeAlbum, a.Title)
	b.company(a.AlbumLabel)
	b.ratings(a.Rating, nil)
	b.musicBrainz(a.MusicBrainzAlbumID)
	return b.write, artRefs(a.Art, albumArt)
}

// artistWrite maps a library artist.
//
// TODO: birth, formation, death and disbandment dates are not stored.
func artistWrite(a *kodi.ArtistDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
	b := newBuilder(unmapped)
	b.description(a.Description)
	b.name(tags.TagTypeArtist, a.Artist)
	b.musicGenres(a.Genre)
	for _, style := range a.Style {
		b.name(tags.TagTypeMusicStyle, style)
	}
	b.musicMoods(a.Mood)
	if len(a.MusicBrainzArtistID) > 0 {
		b.musicBrainz(a.MusicBrainzArtistID[0])
	}
	return b.write, artRefs(a.Art, artistArt)
}

func isDigits(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isMusicBrainzID reports whether s is a MusicBrainz ID, a UUID.
func isMusicBrainzID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				return false
			}
		}
	}
	return true
}

// truncate cuts text to at most limit bytes on a character boundary.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

// truncateLines joins lines, keeping only whole lines within limit bytes.
func truncateLines(lines []string, limit int) string {
	var sb strings.Builder
	for _, line := range lines {
		if sb.Len()+len(line)+1 > limit {
			break
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(line)
	}
	return sb.String()
}

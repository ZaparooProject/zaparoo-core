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

package libraryserver

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

const (
	// MaxCastTags is how many billed actors become cast tags. The full cast
	// is kept in the cast property.
	MaxCastTags = 15
	// MaxDescriptionLength bounds a stored description, in bytes.
	MaxDescriptionLength = 4000
	// MaxCastPropertyLength bounds the stored cast list, in bytes.
	MaxCastPropertyLength = 8000
)

// Builder collects one item's tags and properties. What describes the item
// goes to its title; what describes the file, its streams, goes to the media
// row.
type Builder struct {
	write     *database.ScrapeWrite
	seen      map[string]struct{}
	unmapped  *scraper.UnmappedValues
	scraperID string
}

// NewBuilder starts a write tagged with scraperID, noting values it cannot
// map in unmapped.
func NewBuilder(scraperID string, unmapped *scraper.UnmappedValues) *Builder {
	return &Builder{
		write:     &database.ScrapeWrite{TagSource: scraperID},
		seen:      make(map[string]struct{}),
		unmapped:  unmapped,
		scraperID: scraperID,
	}
}

// Write is the write built so far.
func (b *Builder) Write() *database.ScrapeWrite { return b.write }

// Note records a source value no tag holds.
func (b *Builder) Note(tagType tags.TagType, raw string) {
	if b.unmapped != nil && strings.TrimSpace(raw) != "" {
		b.unmapped.Note(b.scraperID, tagType, raw)
	}
}

func (b *Builder) add(target *[]database.TagInfo, tagType tags.TagType, value tags.TagValue, label string) {
	if value == "" {
		return
	}
	if !tags.IsValidTagValue(tagType, string(value)) {
		b.Note(tagType, string(value))
		return
	}
	key := string(tagType) + ":" + string(value)
	if _, dup := b.seen[key]; dup {
		return
	}
	b.seen[key] = struct{}{}
	*target = append(*target, database.TagInfo{Type: string(tagType), Tag: string(value), Label: label})
}

// Title adds a tag that describes the item.
func (b *Builder) Title(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.TitleTags, tagType, value, "")
}

// Media adds a tag that describes the file.
func (b *Builder) Media(tagType tags.TagType, value tags.TagValue) {
	b.add(&b.write.MediaTags, tagType, value, "")
}

// Name adds a free-text tag, keeping the source's spelling as its label.
func (b *Builder) Name(tagType tags.TagType, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	value := tags.NormalizePersonName(raw)
	if value == "" {
		b.Note(tagType, raw)
		return
	}
	b.add(&b.write.TitleTags, tagType, value, raw)
}

// Names adds each of raws as a free-text tag.
func (b *Builder) Names(tagType tags.TagType, raws []string) {
	for _, raw := range raws {
		b.Name(tagType, raw)
	}
}

// Company adds a studio or record label as a credit.
func (b *Builder) Company(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	value := tags.NormalizeCompanyName(raw)
	if value == "" {
		b.Note(tags.TagTypeCredit, raw)
		return
	}
	b.add(&b.write.TitleTags, tags.TagTypeCredit, value, raw)
}

// TitleProp adds a property that describes the item.
func (b *Builder) TitleProp(property tags.TagValue, text string) {
	if text = strings.TrimSpace(text); text != "" {
		b.write.TitleProps = append(b.write.TitleProps, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(property), Text: text,
		})
	}
}

// Description stores the item's summary, cut to MaxDescriptionLength.
func (b *Builder) Description(text string) {
	b.TitleProp(tags.TagPropertyDescription, Truncate(strings.TrimSpace(text), MaxDescriptionLength))
}

// Year adds a release year and reports whether it was usable.
func (b *Builder) Year(year int) bool {
	if year <= 0 {
		return false
	}
	value := strconv.Itoa(year)
	b.Title(tags.TagTypeYear, tags.TagValue(value))
	return tags.IsValidTagValue(tags.TagTypeYear, value)
}

// Sequence adds a numbering tag that describes the file, such as a track,
// disc or season number. Sources write 0 for unknown, and season 0 holds
// specials, which have no season number, so only positive numbers are kept.
func (b *Builder) Sequence(tagType tags.TagType, n int) {
	if n > 0 {
		b.Media(tagType, tags.TagValue(strconv.Itoa(n)))
	}
}

// DateYear adds the year of a date that starts "YYYY" and reports whether
// it was usable.
func (b *Builder) DateYear(date string) bool {
	date = strings.TrimSpace(date)
	if len(date) < 4 {
		return false
	}
	y, err := strconv.Atoi(date[:4])
	return err == nil && b.Year(y)
}

// Runtime stores a running time given in seconds, in whole minutes.
func (b *Builder) Runtime(seconds int) {
	if minutes, ok := tags.RuntimeMinutes(seconds); ok {
		b.TitleProp(tags.TagPropertyRuntime, minutes)
	}
}

// FilmGenres adds film and TV genres. Unlisted genres are dropped.
func (b *Builder) FilmGenres(genres []string) {
	for _, g := range genres {
		values, ok := tags.LookupFilmGenre(g)
		if !ok {
			b.Note(tags.TagTypeFilmGenre, g)
			continue
		}
		for _, v := range values {
			b.Title(tags.TagTypeFilmGenre, v)
		}
	}
}

// MusicGenres writes AllMusic's genres as musicgenre and every other genre
// or style as free-text musicstyle.
func (b *Builder) MusicGenres(genres []string) {
	for _, g := range genres {
		if v, ok := tags.LookupMusicGenre(g); ok {
			b.Title(tags.TagTypeMusicGenre, v)
			continue
		}
		b.Name(tags.TagTypeMusicStyle, g)
	}
}

// MusicMoods adds music moods. Unlisted file-tag moods are dropped.
func (b *Builder) MusicMoods(moods []string) {
	for _, m := range moods {
		if v, ok := tags.LookupMusicMood(m); ok {
			b.Title(tags.TagTypeMusicMood, v)
			continue
		}
		b.Note(tags.TagTypeMusicMood, m)
	}
}

// MusicThemes adds music themes. Unlisted themes are dropped.
func (b *Builder) MusicThemes(themes []string) {
	for _, t := range themes {
		if v, ok := tags.LookupMusicTheme(t); ok {
			b.Title(tags.TagTypeMusicTheme, v)
			continue
		}
		b.Note(tags.TagTypeMusicTheme, t)
	}
}

// Certification adds an age rating such as "Rated PG-13", "TV-MA" or "GB-15".
func (b *Builder) Certification(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	values := tags.ParseCertification(raw)
	if len(values) == 0 {
		b.Note(tags.TagTypeAgeRating, raw)
	}
	for _, v := range values {
		b.Title(tags.TagTypeAgeRating, v)
	}
}

// Countries adds production countries.
func (b *Builder) Countries(countries []string) {
	for _, c := range countries {
		if v, ok := tags.LookupCountry(c); ok {
			b.Title(tags.TagTypeCountry, v)
			continue
		}
		b.Note(tags.TagTypeCountry, c)
	}
}

// Percent turns a score out of 10 into a 0-100 tag value.
func Percent(score float64) (tags.TagValue, bool) {
	if !(score > 0 && score <= 10) {
		return "", false
	}
	return tags.TagValue(strconv.Itoa(int(score*10 + 0.5))), true
}

// Score adds a rating or critic rating from a score out of 10. It reports
// whether the score was usable.
func (b *Builder) Score(tagType tags.TagType, score float64) bool {
	v, ok := Percent(score)
	if ok {
		b.Title(tagType, v)
	}
	return ok
}

// Cast writes the first MaxCastTags names as cast tags and every distinct
// name, one per line, as the cast property. names are in billing order.
func (b *Builder) Cast(names []string) {
	var lines []string
	seen := make(map[string]struct{}, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		if len(lines) < MaxCastTags {
			b.Name(tags.TagTypeCast, name)
		}
		lines = append(lines, name)
	}
	if len(lines) > 0 {
		b.TitleProp(tags.TagPropertyCast, TruncateLines(lines, MaxCastPropertyLength))
	}
}

// IDs writes the TMDB, IMDb, TVDB, AniDB and TVmaze IDs in unique, keyed
// "tmdb", "imdb", "tvdb", "anidb" and "tvmaze". Values that are not IDs of
// that provider are dropped.
func (b *Builder) IDs(unique map[string]string) {
	if id := strings.TrimSpace(unique["tmdb"]); IsDigits(id) {
		b.TitleProp(tags.TagPropertyTMDBID, id)
	}
	if id := strings.TrimSpace(unique["imdb"]); strings.HasPrefix(id, "tt") && IsDigits(id[2:]) {
		b.TitleProp(tags.TagPropertyIMDBID, id)
	}
	if id := strings.TrimSpace(unique["tvdb"]); IsDigits(id) {
		b.TitleProp(tags.TagPropertyTVDBID, id)
	}
	if id := strings.TrimSpace(unique["anidb"]); IsDigits(id) {
		b.TitleProp(tags.TagPropertyAniDBID, id)
	}
	if id := strings.TrimSpace(unique["tvmaze"]); IsDigits(id) {
		b.TitleProp(tags.TagPropertyTVmazeID, id)
	}
}

// MusicBrainz writes a MusicBrainz ID.
func (b *Builder) MusicBrainz(id string) {
	if id = strings.TrimSpace(id); IsMusicBrainzID(id) {
		b.TitleProp(tags.TagPropertyMusicBrainzID, strings.ToLower(id))
	}
}

// Streams is what a server read from a file: its picture, sound tracks and
// subtitles.
type Streams struct {
	// VideoCodec is the picture's codec, in a server's spelling.
	VideoCodec string
	// HDR lists the picture's HDR formats, in a server's spelling.
	HDR       []string
	Audio     []AudioStream
	Subtitles []string
	Width     int
	Height    int
}

// AudioStream is one sound track. Layout is FFmpeg's name for its channel
// layout ("5.1(side)"), when the server gives one.
type AudioStream struct {
	Language string
	Codec    string
	// Profile is the codec's profile, such as "DTS-HD MA" or "ma" for a
	// DTS-HD track reported as DTS.
	Profile  string
	Layout   string
	Channels int
}

// Streams writes the picture's resolution, codec and HDR formats, each sound
// track's codec, channel layout and language, and each subtitle's language.
func (b *Builder) Streams(s *Streams) {
	if value, ok := tags.ResolutionFor(s.Width, s.Height); ok {
		b.Media(tags.TagTypeResolution, value)
	}
	b.codec(tags.TagTypeVideoCodec, s.VideoCodec, tags.LookupVideoCodec)
	for _, hdr := range s.HDR {
		hdr = strings.TrimSpace(hdr)
		if hdr == "" {
			continue
		}
		if value, ok := tags.LookupHDR(hdr); ok {
			b.Media(tags.TagTypeHDR, value)
		} else {
			b.Note(tags.TagTypeHDR, hdr)
		}
	}
	for _, a := range s.Audio {
		b.audioChannels(&a)
		b.codec(tags.TagTypeAudioCodec, a.Codec, func(raw string) (tags.TagValue, bool) {
			value, ok := tags.LookupAudioCodec(raw)
			return tags.AudioCodecForProfile(value, a.Profile), ok
		})
		b.Language(tags.TagTypeAudioLang, a.Language)
	}
	for _, sub := range s.Subtitles {
		b.Language(tags.TagTypeSubtitle, sub)
	}
}

// audioChannels writes a sound track's channel layout: its layout name when
// the server gives one, else its channel count, which leaves 3, 4 and 5
// channels unnamed since each count is two layouts.
func (b *Builder) audioChannels(a *AudioStream) {
	if layout := strings.TrimSpace(a.Layout); layout != "" {
		if value, ok := tags.LookupAudioChannelLayout(layout); ok {
			b.Media(tags.TagTypeAudioChannels, value)
			return
		}
	}
	if value, ok := tags.AudioChannelsFor(a.Channels); ok {
		b.Media(tags.TagTypeAudioChannels, value)
	} else if a.Channels > 0 {
		b.Note(tags.TagTypeAudioChannels, strconv.Itoa(a.Channels))
	}
}

// codec writes a stream's codec, noting one the vocabulary lacks.
func (b *Builder) codec(tagType tags.TagType, raw string, lookup func(string) (tags.TagValue, bool)) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if value, ok := lookup(raw); ok {
		b.Media(tagType, value)
		return
	}
	b.Note(tagType, raw)
}

// Language adds a stream's language. Undetermined and multiple-language
// codes are skipped.
func (b *Builder) Language(tagType tags.TagType, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if value, ok := tags.LookupLanguageCode(raw); ok {
		b.Media(tagType, value)
		return
	}
	switch strings.ToLower(raw) {
	case "und", "zxx", "mul", "mis":
		return
	}
	b.Note(tagType, raw)
}

// IsDigits reports whether s is a short run of ASCII digits.
func IsDigits(s string) bool {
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

// IsMusicBrainzID reports whether s is a MusicBrainz ID, a UUID.
func IsMusicBrainzID(s string) bool {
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

// Truncate cuts text to at most limit bytes on a character boundary.
func Truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

// TruncateLines joins lines, keeping only whole lines within limit bytes.
func TruncateLines(lines []string, limit int) string {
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

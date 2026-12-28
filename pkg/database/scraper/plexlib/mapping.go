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

package plexlib

import (
	"strings"
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
)

// Art keys an item offers: its own images and those it shares with its
// show, album or artist.
const (
	artThumb            = "thumb"
	artArt              = "art"
	artBanner           = "banner"
	artClearLogo        = "clearlogo"
	artSquare           = "square"
	artParentThumb      = "parent.thumb"
	artGrandparentThumb = "grandparent.thumb"
	artGrandparentArt   = "grandparent.art"
)

// Plex's names for the colour transfer of HDR10 (PQ) and HLG pictures.
const (
	transferPQ  = "smpte2084"
	transferHLG = "arib-std-b67"
)

// Dolby Vision base layer compatibility IDs: the format a player without
// Dolby Vision falls back to.
const (
	doviCompatHDR10       = 1
	doviCompatHLG         = 4
	doviCompatBlurayHDR10 = 6
)

// Art slots per item kind, in download order. Square art is the image
// list's backgroundSquare, which Plex shows on square tiles. Theme music is
// not stored: no Zaparoo client plays it, and a media centre already does.
//
//nolint:gochecknoglobals // Fixed tables.
var (
	videoArt = []libraryserver.Slot{
		{Key: artThumb, Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: artArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artClearLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artBanner, Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
		{Key: artSquare, Kind: config.ScraperMediaSquare, Property: tags.TagPropertyImageSquare},
	}
	// episodeArt is an episode's own still and the show art it shares. An
	// episode's clear logo in the image list is its show's.
	episodeArt = []libraryserver.Slot{
		{Key: artThumb, Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: artGrandparentThumb, Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: artArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artGrandparentArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artClearLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
	}
	trackArt = []libraryserver.Slot{
		{Key: artThumb, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artParentThumb, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artGrandparentArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	albumArt = []libraryserver.Slot{
		{Key: artThumb, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	artistArt = []libraryserver.Slot{
		{Key: artThumb, Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: artArt, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artClearLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artBanner, Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
	}
)

// artMap names every image an item offers by art key. The references are
// the server's image paths, which change when the image does. A reference
// that is not a server image path is left out, so a fallback can take its
// slot.
func artMap(item *plex.LibraryItem) map[string]string {
	refs := map[string]string{
		artThumb:            item.Thumb,
		artArt:              item.Art,
		artBanner:           item.Banner,
		artClearLogo:        item.ImageURL("clearLogo"),
		artSquare:           item.ImageURL("backgroundSquare"),
		artParentThumb:      item.ParentThumb,
		artGrandparentThumb: item.GrandparentThumb,
		artGrandparentArt:   item.GrandparentArt,
	}
	for key, ref := range refs {
		if !plex.IsImageRef(ref) {
			delete(refs, key)
		}
	}
	return refs
}

func tagNames(list []plex.Tag) []string {
	out := make([]string, 0, len(list))
	for _, t := range list {
		out = append(out, t.Tag)
	}
	return out
}

// hdrFormats reads a video stream's HDR formats. Plex marks Dolby Vision
// with a flag and the format it falls back to with a compatibility ID, and
// has no field for HDR10+: only its display title names it.
func hdrFormats(s *plex.Stream) []string {
	if s.DOVIPresent {
		switch s.DOVIBLCompatID {
		case doviCompatHDR10, doviCompatBlurayHDR10:
			return []string{"dolbyvision", "hdr10"}
		case doviCompatHLG:
			return []string{"dolbyvision", "hlg"}
		default:
			return []string{"dolbyvision"}
		}
	}
	switch strings.ToLower(strings.TrimSpace(s.ColorTrc)) {
	case transferPQ:
		title := strings.ToLower(s.DisplayTitle + " " + s.ExtendedDisplayTitle)
		if strings.Contains(title, "hdr10+") {
			return []string{"hdr10plus"}
		}
		return []string{"hdr10"}
	case transferHLG:
		return []string{"hlg"}
	default:
		return nil
	}
}

func streamLanguage(s *plex.Stream) string {
	if s.LanguageCode != "" {
		return s.LanguageCode
	}
	return s.LanguageTag
}

// streams writes what Plex read from the item's first file. Only the first
// picture is read; a file Plex has not analysed falls back to the version's
// own size. Other versions and files of an item are not read.
func streams(b *libraryserver.Builder, media []plex.Media) {
	if len(media) == 0 {
		return
	}
	m := &media[0]
	out := libraryserver.Streams{Width: int(m.Width), Height: int(m.Height)}
	if len(m.Part) > 0 {
		video := false
		for i := range m.Part[0].Stream {
			s := &m.Part[0].Stream[i]
			switch s.StreamType {
			case plex.StreamVideo:
				if video {
					continue
				}
				video = true
				if s.Width > 0 && s.Height > 0 {
					out.Width, out.Height = int(s.Width), int(s.Height)
				}
				out.VideoCodec = s.Codec
				out.HDR = hdrFormats(s)
			case plex.StreamAudio:
				out.Audio = append(out.Audio, libraryserver.AudioStream{
					Language: streamLanguage(s), Codec: s.Codec, Profile: s.Profile,
					Layout: s.AudioChannelLayout, Channels: int(s.Channels),
				})
			case plex.StreamSubtitle:
				out.Subtitles = append(out.Subtitles, streamLanguage(s))
			}
		}
	}
	b.Streams(&out)
}

// people writes directors, writers, producers and the billed cast. Plex
// lists roles in billing order. Character names and actor photos are not
// stored: there is nothing to attach a photo to.
func people(b *libraryserver.Builder, item *plex.LibraryItem) {
	b.Names(tags.TagTypeDirector, tagNames(item.Director))
	b.Names(tags.TagTypeWriter, tagNames(item.Writer))
	b.Names(tags.TagTypeProducer, tagNames(item.Producer))
	b.Cast(tagNames(item.Role))
}

// ratings writes the audience rating and the critics' rating, both out of
// 10. Plex's rating is the critics' score when it comes from Rotten Tomatoes;
// from any other source it stands in for a missing audience rating. Plex
// sends no vote counts.
func ratings(b *libraryserver.Builder, item *plex.LibraryItem) {
	audience := float64(item.AudienceRating)
	critic := float64(item.Rating)
	hasAudience := b.Score(tags.TagTypeRating, audience)
	switch {
	case critic <= 0:
	case strings.Contains(strings.ToLower(item.RatingImage), "rottentomatoes"):
		b.Score(tags.TagTypeCriticRating, critic)
	case !hasAudience:
		b.Score(tags.TagTypeRating, critic)
	}
}

// guidIDs splits an item's external identities, such as tmdb://603, by
// provider.
func guidIDs(item *plex.LibraryItem) map[string]string {
	out := make(map[string]string, len(item.GUIDs))
	for _, g := range item.GUIDs {
		provider, id, ok := strings.Cut(strings.TrimSpace(g.ID), "://")
		if !ok || id == "" {
			continue
		}
		provider = strings.ToLower(provider)
		if _, dup := out[provider]; !dup {
			out[provider] = id
		}
	}
	return out
}

func ids(b *libraryserver.Builder, item *plex.LibraryItem) {
	found := guidIDs(item)
	b.IDs(found)
	b.MusicBrainz(found["mbid"])
}

// certification writes Plex's content rating. Plex writes ratings from
// boards outside the US as "gb/15"; the parser reads them as "GB-15".
func certification(b *libraryserver.Builder, raw string) {
	raw = strings.TrimSpace(raw)
	if country, value, ok := strings.Cut(raw, "/"); ok && len(country) == 2 && value != "" {
		raw = strings.ToUpper(country) + "-" + value
	}
	b.Certification(raw)
}

// year writes an item's year, else the year of its release date, and
// reports whether it wrote one.
func year(b *libraryserver.Builder, item *plex.LibraryItem) bool {
	return b.Year(int(item.Year)) || b.DateYear(item.OriginallyAvailableAt)
}

func runtime(b *libraryserver.Builder, item *plex.LibraryItem) {
	b.Runtime(int(item.Duration / 1000))
}

func newBuilder(unmapped *scraper.UnmappedValues) *libraryserver.Builder {
	return libraryserver.NewBuilder(ScraperID, unmapped)
}

// editionKeywords map words in a Plex edition title onto edition values,
// most specific first. A keyword matches the start of a word, so "Remastered"
// matches but "Despecialized" does not. Other editions, such as "Extended
// Cut", "Theatrical" or "IMAX", have no value and are noted.
//
//nolint:gochecknoglobals // Static mapping table.
var editionKeywords = []struct {
	word  string
	value tags.TagValue
}{
	{"director", tags.TagEditionDirectorsCut},
	{"anniversary", tags.TagEditionAnniversary},
	{"collector", tags.TagEditionCollectors},
	{"remaster", tags.TagEditionRemaster},
	{"ultimate", tags.TagEditionUltimate},
	{"special", tags.TagEditionSpecial},
	{"limited", tags.TagEditionLimited},
	{"deluxe", tags.TagEditionDeluxe},
	{"complete", tags.TagEditionComplete},
}

// edition writes the edition a movie's file holds.
func edition(b *libraryserver.Builder, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, k := range editionKeywords {
		for _, w := range words {
			if strings.HasPrefix(w, k.word) {
				b.Media(tags.TagTypeEdition, k.value)
				return
			}
		}
	}
	b.Note(tags.TagTypeEdition, title)
}

// movieWrite maps a library movie. Plex labels are left out: users set them
// to restrict sharing, and tools fill them with their own bookkeeping.
func movieWrite(m *plex.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(m.Summary)
	b.OriginalTitle(m.OriginalTitle, m.Title)
	b.Collection(tagNames(m.Collection)...)
	b.TitleProp(tags.TagPropertyTagline, m.Tagline)
	runtime(b, m)
	year(b, m)
	b.FilmGenres(tagNames(m.Genre))
	certification(b, m.ContentRating)
	ratings(b, m)
	people(b, m)
	b.Company(m.Studio)
	b.Countries(tagNames(m.Country))
	edition(b, m.EditionTitle)
	ids(b, m)
	streams(b, m.Media)
	return b.Write(), libraryserver.ArtRefs(artMap(m), videoArt)
}

// showFacts writes what a show says about itself, shared with its episodes.
// It reports whether the show has a content rating.
func showFacts(b *libraryserver.Builder, s *plex.LibraryItem) bool {
	b.FilmGenres(tagNames(s.Genre))
	b.Company(s.Studio)
	b.Countries(tagNames(s.Country))
	if strings.TrimSpace(s.ContentRating) == "" {
		return false
	}
	certification(b, s.ContentRating)
	return true
}

// showWrite maps a library show. Its network is a credit, as Kodi and
// Jellyfin write it. Plex labels are left out.
func showWrite(s *plex.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(s.Summary)
	b.OriginalTitle(s.OriginalTitle, s.Title)
	b.Collection(tagNames(s.Collection)...)
	b.Company(s.Network)
	b.TitleProp(tags.TagPropertyTagline, s.Tagline)
	runtime(b, s)
	year(b, s)
	showFacts(b, s)
	ratings(b, s)
	people(b, s)
	ids(b, s)
	return b.Write(), libraryserver.ArtRefs(artMap(s), videoArt)
}

// episodeWrite maps a library episode, with its show's genres, studio,
// content rating and countries. show is nil when the show is not in the
// library; the episode's own content rating is used when the show has none.
// The season and episode numbers come from the SxxEyy in the indexed name.
func episodeWrite(
	e, show *plex.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(e.Summary)
	runtime(b, e)
	if !b.DateYear(e.OriginallyAvailableAt) {
		b.Year(int(e.Year))
	}
	ratings(b, e)
	people(b, e)
	ids(b, e)
	streams(b, e.Media)
	if show == nil || !showFacts(b, show) {
		certification(b, e.ContentRating)
	}
	return b.Write(), libraryserver.ArtRefs(artMap(e), episodeArt)
}

// albumFacts writes what an album says about itself, shared with its
// tracks. Plex keeps an album's record label as its studio. It reports
// whether the album has a year.
func albumFacts(b *libraryserver.Builder, a *plex.LibraryItem) bool {
	hasYear := year(b, a)
	b.MusicGenres(tagNames(a.Genre))
	for _, style := range a.Style {
		b.Name(tags.TagTypeMusicStyle, style.Tag)
	}
	b.MusicMoods(tagNames(a.Mood))
	b.Company(a.Studio)
	return hasYear
}

// trackWrite maps a library track, with its album's genres, styles, moods,
// year and label. album is nil when the album is not in the library; the
// track's own year is used when the album has none. Plex
// sets a track's own artist only when it differs from the album's.
//
// The track's length is not stored; whole minutes are too coarse for a song.
// A track's own genres and moods would take a full read of every track, so
// it shares its album's.
func trackWrite(
	t, album *plex.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	artist := t.OriginalTitle
	if strings.TrimSpace(artist) == "" {
		artist = t.GrandparentTitle
	}
	b.Name(tags.TagTypeArtist, artist)
	b.Name(tags.TagTypeAlbumArtist, t.GrandparentTitle)
	b.Name(tags.TagTypeAlbum, t.ParentTitle)
	b.Sequence(tags.TagTypeTrack, int(t.Index))
	b.Sequence(tags.TagTypeDisc, int(t.ParentIndex))
	if album == nil || !albumFacts(b, album) {
		b.Year(int(t.Year))
	}
	b.MusicBrainz(guidIDs(t)["mbid"])
	return b.Write(), libraryserver.ArtRefs(artMap(t), trackArt)
}

// albumWrite maps a library album. Plex labels are left out.
func albumWrite(a *plex.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Summary)
	b.Collection(tagNames(a.Collection)...)
	b.AlbumTypes(tagNames(a.Format)...)
	b.AlbumTypes(tagNames(a.Subformat)...)
	albumFacts(b, a)
	b.Name(tags.TagTypeAlbumArtist, a.ParentTitle)
	b.Name(tags.TagTypeAlbum, a.Title)
	ratings(b, a)
	b.MusicBrainz(guidIDs(a)["mbid"])
	return b.Write(), libraryserver.ArtRefs(artMap(a), albumArt)
}

// artistWrite maps a library artist. Similar artists are not stored: they
// link items rather than describe one.
func artistWrite(a *plex.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Summary)
	b.Collection(tagNames(a.Collection)...)
	b.Name(tags.TagTypeArtist, a.Title)
	b.MusicGenres(tagNames(a.Genre))
	for _, style := range a.Style {
		b.Name(tags.TagTypeMusicStyle, style.Tag)
	}
	b.MusicMoods(tagNames(a.Mood))
	b.Countries(tagNames(a.Country))
	b.MusicBrainz(guidIDs(a)["mbid"])
	return b.Write(), libraryserver.ArtRefs(artMap(a), artistArt)
}

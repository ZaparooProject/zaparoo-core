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

package jellyfinlib

import (
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
)

// ticksPerSecond is how many Jellyfin run time ticks make a second.
const ticksPerSecond = 10_000_000

// Art keys an item offers: its own image types, lower-cased, and the
// images it inherits from its series, album or parent.
const (
	artPrimary        = "primary"
	artBackdrop       = "backdrop"
	artLogo           = "logo"
	artBanner         = "banner"
	artArt            = "art"
	artDisc           = "disc"
	artBoxRear        = "boxrear"
	artBox            = "box"
	artScreenshot     = "screenshot"
	artThumb          = "thumb"
	artParentBackdrop = "parent.backdrop"
	artParentLogo     = "parent.logo"
	artParentArt      = "parent.art"
	artSeriesPrimary  = "series.primary"
	artAlbumPrimary   = "album.primary"
)

// Art slots per item kind, in download order. A film's or series' Thumb is
// wide art with its title on it. Menu images, DVD menu art, are not read.
//
//nolint:gochecknoglobals // Fixed tables.
var (
	videoArt = []libraryserver.Slot{
		{Key: artPrimary, Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: artBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artBanner, Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
		{Key: artArt, Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
		{Key: artDisc, Kind: config.ScraperMediaPhysical, Property: tags.TagPropertyImagePhysical},
		{Key: artBox, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artScreenshot, Kind: config.ScraperMediaScreenshot, Property: tags.TagPropertyImageScreenshot},
		{Key: artThumb, Kind: config.ScraperMediaLandscape, Property: tags.TagPropertyImageLandscape},
	}
	// episodeArt is an episode's own still and the series art it shares.
	episodeArt = []libraryserver.Slot{
		{Key: artPrimary, Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: artSeriesPrimary, Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: artBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artParentBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artParentLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artArt, Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
		{Key: artParentArt, Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
	}
	songArt = []libraryserver.Slot{
		{Key: artPrimary, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artAlbumPrimary, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artParentBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	albumArt = []libraryserver.Slot{
		{Key: artPrimary, Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: artBoxRear, Kind: config.ScraperMediaBoxartBack, Property: tags.TagPropertyImageBoxartBack},
		{Key: artDisc, Kind: config.ScraperMediaPhysical, Property: tags.TagPropertyImagePhysical},
		{Key: artBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artParentBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	artistArt = []libraryserver.Slot{
		{Key: artPrimary, Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: artBackdrop, Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: artLogo, Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: artBanner, Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
		{Key: artArt, Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
	}
)

// artMap names every image an item offers by art key. Item IDs go through
// itemKey, so a series' art is one reference however each item spells its ID.
func artMap(item *jellyfin.LibraryItem) map[string]string {
	ref := func(id, imageType, tag string) string {
		return jellyfin.ImageRef(itemKey(id), imageType, 0, tag)
	}
	art := make(map[string]string, len(item.ImageTags)+6)
	for imageType, tag := range item.ImageTags {
		art[strings.ToLower(imageType)] = ref(item.ID, imageType, tag)
	}
	if len(item.BackdropImageTags) > 0 {
		art[artBackdrop] = ref(item.ID, "Backdrop", item.BackdropImageTags[0])
	}
	if len(item.ParentBackdropImageTags) > 0 {
		art[artParentBackdrop] = ref(item.ParentBackdropItemID, "Backdrop", item.ParentBackdropImageTags[0])
	}
	art[artParentLogo] = ref(item.ParentLogoItemID, "Logo", item.ParentLogoImageTag)
	art[artParentArt] = ref(item.ParentArtItemID, "Art", item.ParentArtImageTag)
	art[artSeriesPrimary] = ref(item.SeriesID, "Primary", item.SeriesPrimaryImageTag)
	art[artAlbumPrimary] = ref(item.AlbumID, "Primary", item.AlbumPrimaryImageTag)
	return art
}

// hdrFormats turns Jellyfin's VideoRangeType into the HDR formats it
// carries. A Dolby Vision file with a fallback layer carries both.
func hdrFormats(rangeType string) []string {
	switch rangeType {
	case "", "SDR", "Unknown":
		return nil
	case "DOVIInvalid":
		// Jellyfin plays this as HDR10 once the bad Dolby Vision metadata
		// is removed.
		return []string{"hdr10"}
	case "DOVI", "DOVIWithSDR", "DOVIWithEL":
		return []string{"dolbyvision"}
	case "DOVIWithHDR10":
		return []string{"dolbyvision", "hdr10"}
	case "DOVIWithHLG":
		return []string{"dolbyvision", "hlg"}
	case "DOVIWithHDR10Plus", "DOVIWithELHDR10Plus":
		return []string{"dolbyvision", "hdr10plus"}
	default:
		// HDR10, HDR10Plus and HLG resolve as they are; anything newer is
		// noted as unmapped.
		return []string{rangeType}
	}
}

// streams writes what Jellyfin read from the file. Only the first picture is
// read.
func streams(b *libraryserver.Builder, list []jellyfin.MediaStream) {
	var out libraryserver.Streams
	video := false
	for _, s := range list {
		switch s.Type {
		case "Video":
			if video {
				continue
			}
			video = true
			out.Width, out.Height = s.Width, s.Height
			out.VideoCodec = s.Codec
			out.HDR = hdrFormats(s.VideoRangeType)
		case "Audio":
			out.Audio = append(out.Audio, libraryserver.AudioStream{
				Language: s.Language, Codec: s.Codec, Profile: s.Profile, Layout: s.ChannelLayout, Channels: s.Channels,
			})
		case "Subtitle":
			out.Subtitles = append(out.Subtitles, s.Language)
		}
	}
	b.Streams(&out)
}

// people writes directors, writers and the billed cast. Jellyfin lists
// people in billing order.
//
// Producers and composers are kept; other crew is not.
func people(b *libraryserver.Builder, list []jellyfin.Person) {
	var cast []string
	for _, p := range list {
		switch p.Type {
		case "Actor", "GuestStar":
			cast = append(cast, p.Name)
		case "Director":
			b.Name(tags.TagTypeDirector, p.Name)
		case "Writer":
			b.Name(tags.TagTypeWriter, p.Name)
		case "Producer":
			b.Name(tags.TagTypeProducer, p.Name)
		case "Composer":
			b.Name(tags.TagTypeComposer, p.Name)
		}
	}
	b.Cast(cast)
}

// ratings writes the audience rating, out of 10, and the critics' rating,
// out of 100.
func ratings(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	if item.CommunityRating != nil {
		b.Score(tags.TagTypeRating, *item.CommunityRating)
	}
	if item.CriticRating != nil {
		b.Score(tags.TagTypeCriticRating, *item.CriticRating/10)
	}
}

// ids writes the TMDB, IMDb, TVDB, AniDB and TVmaze IDs. Jellyfin capitalises
// provider names, and some plugins write them in other cases. TVRage IDs are
// left out: the service shut down in 2015, so they lead nowhere.
func ids(b *libraryserver.Builder, providers map[string]string) {
	lower := make(map[string]string, len(providers))
	for k, v := range providers {
		lower[strings.ToLower(k)] = v
	}
	b.IDs(lower)
}

func providerID(providers map[string]string, name string) string {
	for k, v := range providers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func year(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	if item.ProductionYear > 0 {
		b.Year(item.ProductionYear)
	} else {
		b.DateYear(item.PremiereDate)
	}
}

func tagline(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	if len(item.Taglines) > 0 {
		b.TitleProp(tags.TagPropertyTagline, item.Taglines[0])
	}
}

func runtime(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	b.Runtime(int(item.RunTimeTicks / ticksPerSecond))
}

func studios(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	for _, s := range item.Studios {
		b.Company(s.Name)
	}
}

func newBuilder(unmapped *scraper.UnmappedValues) *libraryserver.Builder {
	return libraryserver.NewBuilder(ScraperID, unmapped)
}

// movieWrite maps a library movie with no collection names known.
func movieWrite(
	m *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	return movieWriteIn(m, nil, unmapped)
}

// movieWriteIn maps a library movie. collections names the library's TMDb
// collections by ID, which is all a film says of its collection. Its tags
// are left out: Jellyfin fills them with TMDb keywords and a user's labels.
func movieWriteIn(
	m *jellyfin.LibraryItem, collections map[string]string, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(m.Overview)
	b.OriginalTitle(m.OriginalTitle, m.Name)
	if name := collections[strings.TrimSpace(providerID(m.ProviderIDs, "TmdbCollection"))]; name != "" {
		b.Collection(name)
	}
	trailer(b, m)
	tagline(b, m)
	runtime(b, m)
	year(b, m)
	b.FilmGenres(m.Genres)
	b.Certification(m.OfficialRating)
	ratings(b, m)
	people(b, m.People)
	studios(b, m)
	b.Countries(m.ProductionLocations)
	ids(b, m.ProviderIDs)
	streams(b, m.MediaStreams)
	return b.Write(), libraryserver.ArtRefs(artMap(m), videoArt)
}

// showFacts writes what a series says about itself, shared with its
// episodes.
func showFacts(b *libraryserver.Builder, s *jellyfin.LibraryItem) {
	b.FilmGenres(s.Genres)
	studios(b, s)
	b.Certification(s.OfficialRating)
}

// showWrite maps a library series. Air days and times are left out: they
// carry no time zone and go stale once a series ends.
func showWrite(s *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(s.Overview)
	b.OriginalTitle(s.OriginalTitle, s.Name)
	b.ShowStatus(s.Status)
	trailer(b, s)
	tagline(b, s)
	runtime(b, s)
	year(b, s)
	showFacts(b, s)
	ratings(b, s)
	people(b, s.People)
	b.Countries(s.ProductionLocations)
	ids(b, s.ProviderIDs)
	return b.Write(), libraryserver.ArtRefs(artMap(s), videoArt)
}

// episodeWrite maps a library episode, with its series' genres, studios and
// rating. show is nil when the series is not in the library. The season and
// episode numbers come from the SxxEyy in the indexed name.
func episodeWrite(
	e, show *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(e.Overview)
	runtime(b, e)
	b.DateYear(e.PremiereDate)
	b.FilmGenres(e.Genres)
	ratings(b, e)
	people(b, e.People)
	ids(b, e.ProviderIDs)
	streams(b, e.MediaStreams)
	if show != nil {
		showFacts(b, show)
	}
	return b.Write(), libraryserver.ArtRefs(artMap(e), episodeArt)
}

// songWrite maps a library song.
//
// The song's length is not stored; whole minutes are too coarse for a song.
func songWrite(s *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Year(s.ProductionYear)
	b.MusicGenres(s.Genres)
	b.Names(tags.TagTypeArtist, s.Artists)
	for _, a := range s.AlbumArtists {
		b.Name(tags.TagTypeAlbumArtist, a.Name)
	}
	b.Name(tags.TagTypeAlbum, s.Album)
	if s.IndexNumber != nil {
		b.Sequence(tags.TagTypeTrack, *s.IndexNumber)
	}
	if s.ParentIndexNumber != nil {
		b.Sequence(tags.TagTypeDisc, *s.ParentIndexNumber)
	}
	b.MusicBrainz(providerID(s.ProviderIDs, "MusicBrainzTrack"))
	return b.Write(), libraryserver.ArtRefs(artMap(s), songArt)
}

// albumWrite maps a library album. Jellyfin keeps an album's record label
// among its studios.
func albumWrite(
	a *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Overview)
	year(b, a)
	b.MusicGenres(a.Genres)
	for _, artist := range a.AlbumArtists {
		b.Name(tags.TagTypeAlbumArtist, artist.Name)
	}
	b.Name(tags.TagTypeAlbum, a.Name)
	studios(b, a)
	ratings(b, a)
	b.MusicBrainz(providerID(a.ProviderIDs, "MusicBrainzAlbum"))
	return b.Write(), libraryserver.ArtRefs(artMap(a), albumArt)
}

// artistWrite maps a library artist.
func artistWrite(
	a *jellyfin.LibraryItem, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Overview)
	b.Name(tags.TagTypeArtist, a.Name)
	b.MusicGenres(a.Genres)
	b.MusicBrainz(providerID(a.ProviderIDs, "MusicBrainzArtist"))
	return b.Write(), libraryserver.ArtRefs(artMap(a), artistArt)
}

// trailer stores the first of an item's trailers a client can open.
func trailer(b *libraryserver.Builder, item *jellyfin.LibraryItem) {
	for _, t := range item.RemoteTrailers {
		if u, ok := libraryserver.TrailerURL(t.URL); ok {
			b.TitleProp(tags.TagPropertyTrailer, u)
			return
		}
	}
}

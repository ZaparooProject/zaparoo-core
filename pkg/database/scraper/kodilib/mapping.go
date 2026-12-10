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
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
)

// criticSources are Kodi rating sources that score critics' reviews, best
// first. Every Kodi rating is out of 10.
var criticSources = []string{"metacritic", "tomatometerallcritics", "tomatometertopcritics"}

// Art keys per item kind, in download order. Key art is a poster without
// text, so it stands in for a missing poster. An episode takes its season's
// poster before its show's. Character art is obsolete in Kodi and not read.
var (
	videoArt = []libraryserver.Slot{
		{Key: "poster", Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: "keyart", Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: "fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: "clearlogo", Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: "banner", Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
		{Key: "clearart", Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
		{Key: "discart", Kind: config.ScraperMediaPhysical, Property: tags.TagPropertyImagePhysical},
		{Key: "landscape", Kind: config.ScraperMediaLandscape, Property: tags.TagPropertyImageLandscape},
	}
	// episodeArt is an episode's own still and the season and show art it
	// shares.
	episodeArt = []libraryserver.Slot{
		{Key: "thumb", Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: "season.poster", Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: "tvshow.poster", Kind: config.ScraperMediaPoster, Property: tags.TagPropertyImagePoster},
		{Key: "tvshow.fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: "tvshow.clearlogo", Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
	}
	songArt = []libraryserver.Slot{
		{Key: "thumb", Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: "album.thumb", Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: "fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: "artist.fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	albumArt = []libraryserver.Slot{
		{Key: "thumb", Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart},
		{Key: "back", Kind: config.ScraperMediaBoxartBack, Property: tags.TagPropertyImageBoxartBack},
		{Key: "spine", Kind: config.ScraperMediaBoxartSide, Property: tags.TagPropertyImageBoxartSide},
		{Key: "3dcase", Kind: config.ScraperMediaBoxart3D, Property: tags.TagPropertyImageBoxart3D},
		{Key: "discart", Kind: config.ScraperMediaPhysical, Property: tags.TagPropertyImagePhysical},
		{Key: "fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: "artist.fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
	}
	artistArt = []libraryserver.Slot{
		{Key: "thumb", Kind: config.ScraperMediaThumbnail, Property: tags.TagPropertyImageThumbnail},
		{Key: "fanart", Kind: config.ScraperMediaFanart, Property: tags.TagPropertyImageFanart},
		{Key: "clearlogo", Kind: config.ScraperMediaWheel, Property: tags.TagPropertyImageWheel},
		{Key: "banner", Kind: config.ScraperMediaBanner, Property: tags.TagPropertyImageBanner},
		{Key: "clearart", Kind: config.ScraperMediaClearart, Property: tags.TagPropertyImageClearart},
	}
)

func newBuilder(unmapped *scraper.UnmappedValues) *libraryserver.Builder {
	return libraryserver.NewBuilder(ScraperID, unmapped)
}

// ratings writes the audience rating, Kodi's default rating, and a critics'
// score when a critic source rated the item. Vote counts are not stored.
func ratings(b *libraryserver.Builder, rating float64, all map[string]kodi.Rating) {
	if rating <= 0 {
		for _, r := range all {
			if r.Default {
				rating = r.Rating
				break
			}
		}
	}
	b.Score(tags.TagTypeRating, rating)
	for _, source := range criticSources {
		if r, ok := all[source]; ok && b.Score(tags.TagTypeCriticRating, r.Rating) {
			return
		}
	}
}

// cast writes the billed cast in Kodi's billing order. Roles and photos are
// dropped.
func cast(b *libraryserver.Builder, members []kodi.CastMember) {
	sorted := slices.Clone(members)
	slices.SortStableFunc(sorted, func(x, y kodi.CastMember) int { return x.Order - y.Order })
	names := make([]string, len(sorted))
	for i := range sorted {
		names[i] = sorted[i].Name
	}
	b.Cast(names)
}

// streams writes what Kodi read from the file. Kodi lists one HDR format per
// picture; only the first picture is read.
func streams(b *libraryserver.Builder, s *kodi.StreamDetails) {
	var out libraryserver.Streams
	if len(s.Video) > 0 {
		v := s.Video[0]
		out.Width, out.Height = v.Width, v.Height
		out.VideoCodec = v.Codec
		if hdr := strings.TrimSpace(v.HDRType); hdr != "" {
			out.HDR = []string{hdr}
		}
	}
	for _, a := range s.Audio {
		out.Audio = append(out.Audio, libraryserver.AudioStream{
			Language: a.Language, Codec: a.Codec, Channels: a.Channels,
		})
	}
	for _, sub := range s.Subtitle {
		out.Subtitles = append(out.Subtitles, sub.Language)
	}
	b.Streams(&out)
}

// movieWrite maps a library movie. Kodi's tags are left out: they are
// a user's own labels or keyword lists.
func movieWrite(m *kodi.MovieDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(m.Plot)
	b.OriginalTitle(m.OriginalTitle, m.Title)
	b.Collection(m.Set)
	b.Trailer(m.Trailer)
	b.TitleProp(tags.TagPropertyTagline, m.Tagline)
	b.Runtime(m.Runtime)
	if m.Year > 0 {
		b.Year(m.Year)
	} else {
		b.DateYear(m.Premiered)
	}
	b.FilmGenres(m.Genre)
	b.Certification(m.MPAA)
	ratings(b, m.Rating, m.Ratings)
	b.Names(tags.TagTypeDirector, m.Director)
	b.Names(tags.TagTypeWriter, m.Writer)
	cast(b, m.Cast)
	for _, s := range m.Studio {
		b.Company(s)
	}
	b.Countries(m.Country)
	b.IDs(m.UniqueIDs)
	streams(b, &m.StreamDetails)
	return b.Write(), libraryserver.ArtRefs(m.Art, videoArt)
}

// showFacts writes what a show says about itself, shared with its episodes.
func showFacts(b *libraryserver.Builder, s *kodi.TVShowDetails) {
	b.FilmGenres(s.Genre)
	for _, studio := range s.Studio {
		b.Company(studio)
	}
	b.Certification(s.MPAA)
}

// tvShowWrite maps a library show. Its episode guide (the IDs uniqueid
// already gives) and tags are left out.
func tvShowWrite(s *kodi.TVShowDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(s.Plot)
	b.OriginalTitle(s.OriginalTitle, s.Title)
	b.ShowStatus(s.Status)
	b.Trailer(s.Trailer)
	b.Runtime(s.Runtime)
	if s.Year > 0 {
		b.Year(s.Year)
	} else {
		b.DateYear(s.Premiered)
	}
	showFacts(b, s)
	ratings(b, s.Rating, s.Ratings)
	cast(b, s.Cast)
	b.IDs(s.UniqueIDs)
	return b.Write(), libraryserver.ArtRefs(s.Art, videoArt)
}

// episodeWrite maps a library episode, with its show's genres, studios,
// rating and artwork. show is nil when the show is not in the library.
func episodeWrite(
	e *kodi.EpisodeDetails, show *kodi.TVShowDetails, unmapped *scraper.UnmappedValues,
) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(e.Plot)
	b.Runtime(e.Runtime)
	b.DateYear(e.FirstAired)
	// Kodi's episode labels carry no SxxEyy for the indexer to read.
	b.Sequence(tags.TagTypeSeason, e.Season)
	b.Sequence(tags.TagTypeEpisode, e.Episode)
	ratings(b, e.Rating, e.Ratings)
	b.Names(tags.TagTypeDirector, e.Director)
	b.Names(tags.TagTypeWriter, e.Writer)
	cast(b, e.Cast)
	b.IDs(e.UniqueIDs)
	streams(b, &e.StreamDetails)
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
	return b.Write(), libraryserver.ArtRefs(art, episodeArt)
}

// songWrite maps a library song.
//
// The song's length is not stored; whole minutes are too coarse for a song.
// Its comment tag holds rip notes rather than a description and is not read.
func songWrite(s *kodi.SongDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Names(tags.TagTypeComposer, splitDisplay(s.DisplayComposer))
	b.Sequence(tags.TagTypeTrack, s.Track)
	b.Sequence(tags.TagTypeDisc, s.Disc)
	b.Year(s.Year)
	b.MusicGenres(s.Genre)
	b.MusicMoods(s.Mood)
	b.Names(tags.TagTypeArtist, s.Artist)
	b.Names(tags.TagTypeAlbumArtist, s.AlbumArtist)
	b.Name(tags.TagTypeAlbum, s.Album)
	b.MusicBrainz(s.MusicBrainzTrackID)
	return b.Write(), libraryserver.ArtRefs(s.Art, songArt)
}

// albumWrite maps a library album. Its type comes from the release group
// types its files are tagged with, else Kodi's album or single.
func albumWrite(a *kodi.AlbumDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Description)
	if strings.TrimSpace(a.Type) != "" {
		b.AlbumTypes(a.Type)
	} else {
		b.AlbumTypes(a.ReleaseType)
	}
	if a.Compilation {
		b.AlbumTypes(string(tags.TagAlbumTypeCompilation))
	}
	b.Year(a.Year)
	b.MusicGenres(a.Genre)
	for _, style := range a.Style {
		b.Name(tags.TagTypeMusicStyle, style)
	}
	b.MusicMoods(a.Mood)
	b.MusicThemes(a.Theme)
	b.Names(tags.TagTypeAlbumArtist, a.Artist)
	b.Name(tags.TagTypeAlbum, a.Title)
	b.Company(a.AlbumLabel)
	ratings(b, a.Rating, nil)
	b.MusicBrainz(a.MusicBrainzAlbumID)
	return b.Write(), libraryserver.ArtRefs(a.Art, albumArt)
}

// artistWrite maps a library artist. Birth, formation, death and
// disbandment dates are not stored; they are not release years.
func artistWrite(a *kodi.ArtistDetails, unmapped *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
	b := newBuilder(unmapped)
	b.Description(a.Description)
	b.Name(tags.TagTypeArtist, a.Artist)
	b.MusicGenres(a.Genre)
	for _, style := range a.Style {
		b.Name(tags.TagTypeMusicStyle, style)
	}
	b.MusicMoods(a.Mood)
	if len(a.MusicBrainzArtistID) > 0 {
		b.MusicBrainz(a.MusicBrainzArtistID[0])
	}
	return b.Write(), libraryserver.ArtRefs(a.Art, artistArt)
}

// splitDisplay splits a Kodi display string that joins several names with
// " / ", as in "Lennon / McCartney". A name with a bare slash, such as
// "AC/DC", stays whole.
func splitDisplay(s string) []string {
	parts := strings.Split(s, " / ")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, strings.Split(part, ";")...)
	}
	return out
}

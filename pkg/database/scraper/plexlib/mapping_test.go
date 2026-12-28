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
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeItem(t testing.TB, raw map[string]any) *plex.LibraryItem {
	t.Helper()
	body, err := json.Marshal(raw)
	require.NoError(t, err)
	var item plex.LibraryItem
	require.NoError(t, json.Unmarshal(body, &item))
	return &item
}

func artByProperty(art []libraryserver.Art) map[tags.TagValue]string {
	out := make(map[tags.TagValue]string, len(art))
	for _, a := range art {
		out[a.Property] = a.Ref
	}
	return out
}

func TestHDRFormats(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		want   []string
		stream plex.Stream
	}{
		"sdr":            {stream: plex.Stream{ColorTrc: "bt709"}},
		"no transfer":    {},
		"hdr10":          {stream: plex.Stream{ColorTrc: "smpte2084"}, want: []string{"hdr10"}},
		"hdr10 any case": {stream: plex.Stream{ColorTrc: " SMPTE2084 "}, want: []string{"hdr10"}},
		"hdr10plus": {
			stream: plex.Stream{ColorTrc: "smpte2084", DisplayTitle: "4K HDR10+ (HEVC Main 10)"},
			want:   []string{"hdr10plus"},
		},
		"hdr10plus extended": {
			stream: plex.Stream{ColorTrc: "smpte2084", ExtendedDisplayTitle: "4K HDR10+ (HEVC)"},
			want:   []string{"hdr10plus"},
		},
		"hlg":           {stream: plex.Stream{ColorTrc: "arib-std-b67"}, want: []string{"hlg"}},
		"dolby vision":  {stream: plex.Stream{DOVIPresent: true}, want: []string{"dolbyvision"}},
		"dovi with sdr": {stream: plex.Stream{DOVIPresent: true, DOVIBLCompatID: 2}, want: []string{"dolbyvision"}},
		"dovi and hdr10": {
			stream: plex.Stream{DOVIPresent: true, DOVIBLCompatID: 1}, want: []string{"dolbyvision", "hdr10"},
		},
		"dovi on uhd blu-ray": {
			stream: plex.Stream{DOVIPresent: true, DOVIBLCompatID: 6}, want: []string{"dolbyvision", "hdr10"},
		},
		"hdr10plus any case": {
			stream: plex.Stream{ColorTrc: "smpte2084", DisplayTitle: "4K hdr10+ (HEVC)"},
			want:   []string{"hdr10plus"},
		},
		"dovi and hlg": {
			stream: plex.Stream{DOVIPresent: true, DOVIBLCompatID: 4}, want: []string{"dolbyvision", "hlg"},
		},
		"dovi flag off": {stream: plex.Stream{DOVIBLCompatID: 1, ColorTrc: "bt709"}},
	} {
		assert.Equal(t, tc.want, hdrFormats(&tc.stream), name)
	}
}

func TestDOVIPresentForms(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`true`, `1`, `"1"`, `"true"`} {
		var s plex.Stream
		require.NoError(t, json.Unmarshal([]byte(`{"DOVIPresent":`+raw+`}`), &s), raw)
		assert.True(t, bool(s.DOVIPresent), raw)
	}
	for _, raw := range []string{`false`, `0`, `"0"`, `null`} {
		var s plex.Stream
		require.NoError(t, json.Unmarshal([]byte(`{"DOVIPresent":`+raw+`}`), &s), raw)
		assert.False(t, bool(s.DOVIPresent), raw)
	}
}

// A file Plex has not analysed has no streams; its version's size stands in.
func TestStreamsFallBackToVersionSize(t *testing.T) {
	t.Parallel()
	b := newBuilder(&scraper.UnmappedValues{})
	streams(b, []plex.Media{{Width: 1920, Height: 1080}})
	assert.Equal(t, []string{"1080p"}, scrapertest.MediaTags(b.Write(), tags.TagTypeResolution))

	b = newBuilder(&scraper.UnmappedValues{})
	streams(b, nil)
	assert.Empty(t, scrapertest.MediaTags(b.Write(), tags.TagTypeResolution))
}

func TestStreamLanguageFallsBackToTag(t *testing.T) {
	t.Parallel()
	b := newBuilder(&scraper.UnmappedValues{})
	streams(b, []plex.Media{{Part: []plex.Part{{Stream: []plex.Stream{
		{StreamType: plex.StreamAudio, Channels: 2, LanguageTag: "ja"},
		{StreamType: plex.StreamSubtitle, LanguageTag: "en"},
	}}}}})
	w := b.Write()
	assert.Equal(t, []string{"ja"}, scrapertest.MediaTags(w, tags.TagTypeAudioLang))
	assert.Equal(t, []string{"en"}, scrapertest.MediaTags(w, tags.TagTypeSubtitle))
}

func TestRatings(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rating, critic []string
		item           plex.LibraryItem
	}{
		"none": {},
		"rotten tomatoes critics": {
			item: plex.LibraryItem{
				Rating: 8.1, AudienceRating: 7.46, RatingImage: "rottentomatoes://image.rating.ripe",
			},
			rating: []string{"75"}, critic: []string{"81"},
		},
		"another source stands in for the audience": {
			item: plex.LibraryItem{Rating: 6.6, RatingImage: "imdb://image.rating"}, rating: []string{"66"},
		},
		"another source with an audience rating": {
			item:   plex.LibraryItem{Rating: 6.6, AudienceRating: 7, RatingImage: "imdb://image.rating"},
			rating: []string{"70"},
		},
		"out of range": {item: plex.LibraryItem{Rating: 11, AudienceRating: -1}},
		"another source stands in for an unusable audience rating": {
			item:   plex.LibraryItem{Rating: 6.6, AudienceRating: 12, RatingImage: "imdb://image.rating"},
			rating: []string{"66"},
		},
		"not a number": {
			item: plex.LibraryItem{Rating: plex.FlexFloat(math.NaN()), AudienceRating: plex.FlexFloat(math.NaN())},
		},
	} {
		b := newBuilder(&scraper.UnmappedValues{})
		ratings(b, &tc.item)
		w := b.Write()
		assert.Equal(t, tc.rating, scrapertest.TitleTags(w, tags.TagTypeRating), name)
		assert.Equal(t, tc.critic, scrapertest.TitleTags(w, tags.TagTypeCriticRating), name)
	}
}

func TestGUIDIDs(t *testing.T) {
	t.Parallel()
	item := &plex.LibraryItem{GUIDs: []plex.GUID{
		{ID: "TMDB://1"},
		{ID: "tmdb://2"},
		{ID: " imdb://tt2 "},
		{ID: "tvdb://"},
		{ID: "plex"},
		{ID: "anidb://9"},
	}}
	assert.Equal(t, map[string]string{"tmdb": "1", "imdb": "tt2", "anidb": "9"}, guidIDs(item))
	w, _ := movieWrite(item, &scraper.UnmappedValues{})
	assert.Equal(t, "1", scrapertest.PropText(w.TitleProps, tags.TagPropertyTMDBID), "the first of a provider")
	assert.Equal(t, "tt2", scrapertest.PropText(w.TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, scrapertest.PropText(w.TitleProps, tags.TagPropertyTVDBID))
}

// Plex writes ratings from boards outside the US as country/value.
func TestCertification(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string][]string{
		"PG-13":     {"mpa:pg-13"},
		"TV-MA":     {"ustv:ma"},
		"gb/15":     {"bbfc:15"},
		"de/12":     {"fsk:12"},
		"au/MA15+":  {"acb:ma15plus"},
		"\tgb/15\n": {"bbfc:15"},
		"":          nil,
	} {
		b := newBuilder(&scraper.UnmappedValues{})
		certification(b, raw)
		assert.Equal(t, want, scrapertest.TitleTags(b.Write(), tags.TagTypeAgeRating), raw)
	}
	unmapped := &scraper.UnmappedValues{}
	b := newBuilder(unmapped)
	certification(b, "zz/odd")
	assert.Empty(t, scrapertest.TitleTags(b.Write(), tags.TagTypeAgeRating))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAgeRating), "an unknown rating is noted")
}

func TestYearFallsBackToDate(t *testing.T) {
	t.Parallel()
	w, _ := movieWrite(&plex.LibraryItem{OriginallyAvailableAt: "1999-03-31"}, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"1999"}, scrapertest.TitleTags(w, tags.TagTypeYear))
}

func TestMovieArtSlots(t *testing.T) {
	t.Parallel()
	item := decodeItem(t, richMovie())
	_, art := movieWrite(item, &scraper.UnmappedValues{})
	assert.Equal(t, map[tags.TagValue]string{
		tags.TagPropertyImagePoster: ref("12", "thumb", "100"),
		tags.TagPropertyImageFanart: ref("12", "art", "101"),
		tags.TagPropertyImageWheel:  ref("12", "clearLogo", "103"),
		tags.TagPropertyImageBanner: ref("12", "banner", "102"),
		tags.TagPropertyImageSquare: ref("12", "squareArt", "104"),
	}, artByProperty(art))
}

func TestEpisodeArtFallsBackToShow(t *testing.T) {
	t.Parallel()
	e := &plex.LibraryItem{
		Thumb: ref("1", "thumb", "1"), GrandparentThumb: ref("5", "thumb", "2"), GrandparentArt: ref("5", "art", "3"),
	}
	_, art := episodeWrite(e, nil, &scraper.UnmappedValues{})
	assert.Equal(t, map[tags.TagValue]string{
		tags.TagPropertyImageThumbnail: ref("1", "thumb", "1"),
		tags.TagPropertyImagePoster:    ref("5", "thumb", "2"),
		tags.TagPropertyImageFanart:    ref("5", "art", "3"),
	}, artByProperty(art))

	e.Art = ref("1", "art", "4")
	_, art = episodeWrite(e, nil, &scraper.UnmappedValues{})
	assert.Equal(t, ref("1", "art", "4"), artByProperty(art)[tags.TagPropertyImageFanart],
		"the episode's own art first")
}

func TestEpisodeWithoutShow(t *testing.T) {
	t.Parallel()
	e := &plex.LibraryItem{Year: 2010, ContentRating: "TV-14"}
	w, _ := episodeWrite(e, nil, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"2010"}, scrapertest.TitleTags(w, tags.TagTypeYear))
	assert.Equal(t, []string{"ustv:14"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating), "its own rating")
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))
}

func TestEpisodeRatingFallsBackWhenShowHasNone(t *testing.T) {
	t.Parallel()
	e := &plex.LibraryItem{ContentRating: "TV-14"}
	show := &plex.LibraryItem{Genre: []plex.Tag{{Tag: "Drama"}}}
	w, _ := episodeWrite(e, show, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"ustv:14"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating))
	assert.Equal(t, []string{"drama"}, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))

	show.ContentRating = "TV-MA"
	w, _ = episodeWrite(e, show, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"ustv:ma"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating), "the show's rating first")
}

func TestEpisodeYearFallsBackWhenAirdateUnusable(t *testing.T) {
	t.Parallel()
	for _, airdate := range []string{"", " ", "TBA", "1900-01-01"} {
		e := &plex.LibraryItem{Year: 2010, OriginallyAvailableAt: airdate}
		w, _ := episodeWrite(e, nil, &scraper.UnmappedValues{})
		assert.Equal(t, []string{"2010"}, scrapertest.TitleTags(w, tags.TagTypeYear), airdate)
	}
	w, _ := episodeWrite(
		&plex.LibraryItem{Year: 2010, OriginallyAvailableAt: "2011-02-03"}, nil, &scraper.UnmappedValues{},
	)
	assert.Equal(t, []string{"2011"}, scrapertest.TitleTags(w, tags.TagTypeYear), "the airdate first")
}

func TestTrackYearFallsBackWhenAlbumHasNone(t *testing.T) {
	t.Parallel()
	track := &plex.LibraryItem{Year: 1971}
	album := &plex.LibraryItem{Genre: []plex.Tag{{Tag: "Rock"}}}
	w, _ := trackWrite(track, album, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"1971"}, scrapertest.TitleTags(w, tags.TagTypeYear))

	album.Year = 1939
	w, _ = trackWrite(track, album, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"1971"}, scrapertest.TitleTags(w, tags.TagTypeYear), "an album year the rules reject")

	album.OriginallyAvailableAt = "1969-08-01"
	w, _ = trackWrite(track, album, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"1969"}, scrapertest.TitleTags(w, tags.TagTypeYear), "the album's year first")
}

func TestArtSkipsForeignRefs(t *testing.T) {
	t.Parallel()
	e := &plex.LibraryItem{
		Art: "http://elsewhere.invalid/x.jpg", GrandparentArt: ref("5", "art", "3"),
	}
	_, art := episodeWrite(e, nil, &scraper.UnmappedValues{})
	assert.Equal(t, ref("5", "art", "3"), artByProperty(art)[tags.TagPropertyImageFanart],
		"the show's art fills a slot the episode's foreign ref would take")
}

func TestTrackArtist(t *testing.T) {
	t.Parallel()
	track := &plex.LibraryItem{GrandparentTitle: "Various Artists", OriginalTitle: "The Who", ParentTitle: "Hits"}
	w, _ := trackWrite(track, nil, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"the-who"}, scrapertest.TitleTags(w, tags.TagTypeArtist), "the track's own artist")
	assert.Equal(t, []string{"various-artists"}, scrapertest.TitleTags(w, tags.TagTypeAlbumArtist))

	track.OriginalTitle = " "
	w, _ = trackWrite(track, nil, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"various-artists"}, scrapertest.TitleTags(w, tags.TagTypeArtist))
}

func TestTrackArtFallsBackToAlbum(t *testing.T) {
	t.Parallel()
	track := &plex.LibraryItem{ParentThumb: ref("4", "thumb", "1"), GrandparentArt: ref("8", "art", "2")}
	_, art := trackWrite(track, nil, &scraper.UnmappedValues{})
	assert.Equal(t, map[tags.TagValue]string{
		tags.TagPropertyImageBoxart: ref("4", "thumb", "1"),
		tags.TagPropertyImageFanart: ref("8", "art", "2"),
	}, artByProperty(art))
}

func TestUnknownValuesAreNoted(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	item := &plex.LibraryItem{
		Genre: []plex.Tag{{Tag: "Kitchen Sink"}}, Country: []plex.Tag{{Tag: "Atlantis"}},
		Mood: []plex.Tag{{Tag: "Not A Mood"}},
	}
	movieWrite(item, unmapped)
	albumWrite(item, unmapped)
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeFilmGenre))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeCountry))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeMusicMood))
}

func FuzzItemWrites(f *testing.F) {
	movie, err := json.Marshal(richMovie())
	require.NoError(f, err)
	f.Add(movie)
	f.Add([]byte(`{"title":"x","Genre":[{"tag":"Rock / Pop"}],"Role":[{"tag":"\n"}],` +
		`"duration":-5,"year":99999,"contentRating":"/"}`))
	f.Add([]byte(`{"audienceRating":1e308,"rating":-1,"originallyAvailableAt":"0000","contentRating":"gb/"}`))
	f.Add([]byte(`{"Media":[{"width":-1,"Part":[{"Stream":[{"streamType":1,"width":-1,"height":99999999,` +
		`"DOVIPresent":"1","DOVIBLCompatID":"x"},{"streamType":2,"channels":-3}]}]}]}`))
	f.Add([]byte(`{"Guid":[{"id":"mbid://"},{"id":"x"}],"Style":[{"tag":"` + strings.Repeat("a", 300) + `"}]}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		var item plex.LibraryItem
		if json.Unmarshal(body, &item) != nil {
			return
		}
		unmapped := &scraper.UnmappedValues{}
		for _, write := range []mapper{movieWrite, showWrite, albumWrite, artistWrite} {
			w, _ := write(&item, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		for _, parent := range []*plex.LibraryItem{&item, nil} {
			w, _ := episodeWrite(&item, parent, unmapped)
			scrapertest.RequireValidWrite(t, w)
			w, _ = trackWrite(&item, parent, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
	})
}

func TestTrackNumbers(t *testing.T) {
	t.Parallel()
	track := decodeItem(t, map[string]any{"title": "Song", "index": 7, "parentIndex": "2"})
	w, _ := trackWrite(track, nil, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"7"}, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Equal(t, []string{"2"}, scrapertest.MediaTags(w, tags.TagTypeDisc))

	w, _ = trackWrite(&plex.LibraryItem{Title: "Song"}, nil, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeDisc))
}

func TestArtistCountry(t *testing.T) {
	t.Parallel()
	want, ok := tags.LookupCountry("Australia")
	require.True(t, ok)
	artist := decodeItem(t, map[string]any{"title": "Band", "Country": []map[string]any{{"tag": "Australia"}}})
	w, _ := artistWrite(artist, &scraper.UnmappedValues{})
	assert.Equal(t, []string{string(want)}, scrapertest.TitleTags(w, tags.TagTypeCountry))
}

func TestMovieEdition(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]tags.TagValue{
		"Director's Cut":              tags.TagEditionDirectorsCut,
		"25th Anniversary Edition":    tags.TagEditionAnniversary,
		"Collector's Edition":         tags.TagEditionCollectors,
		"Remastered":                  tags.TagEditionRemaster,
		"Ultimate Edition":            tags.TagEditionUltimate,
		"Special Edition":             tags.TagEditionSpecial,
		"Director's Cut (Remastered)": tags.TagEditionDirectorsCut,
	} {
		movie := decodeItem(t, map[string]any{"title": "Film", "editionTitle": title})
		w, _ := movieWrite(movie, &scraper.UnmappedValues{})
		assert.Equal(t, []string{string(want)}, scrapertest.MediaTags(w, tags.TagTypeEdition), title)
	}

	for _, title := range []string{"Extended Cut", "Despecialized Edition", "Unlimited Edition"} {
		unmapped := &scraper.UnmappedValues{}
		w, _ := movieWrite(&plex.LibraryItem{Title: "Film", EditionTitle: title}, unmapped)
		assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeEdition), title)
		assert.Equal(t, 1, unmapped.Count(tags.TagTypeEdition), "%s: an edition with no value is noted", title)
	}

	w, _ := movieWrite(&plex.LibraryItem{Title: "Film"}, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeEdition))
}

func TestMovieCollectionsProducersAndOriginalTitle(t *testing.T) {
	t.Parallel()
	movie := decodeItem(t, map[string]any{
		"title": "Spirited Away", "originalTitle": "Sen to Chihiro no Kamikakushi",
		"Collection": []map[string]any{{"tag": "Studio Ghibli"}},
		"Producer":   []map[string]any{{"tag": "Toshio Suzuki"}},
	})
	w, _ := movieWrite(movie, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"studio-ghibli"}, scrapertest.TitleTags(w, tags.TagTypeCollection))
	assert.Equal(t, []string{"toshio-suzuki"}, scrapertest.TitleTags(w, tags.TagTypeProducer))
	assert.Equal(t, "Sen to Chihiro no Kamikakushi", scrapertest.PropText(w.TitleProps, tags.TagPropertyOriginalTitle))
}

func TestShowNetworkIsACredit(t *testing.T) {
	t.Parallel()
	w, _ := showWrite(decodeItem(t, map[string]any{"title": "Show", "network": "HBO"}), &scraper.UnmappedValues{})
	assert.Contains(t, scrapertest.TitleTags(w, tags.TagTypeCredit), string(tags.NormalizeCompanyName("HBO")))
}

func TestAlbumFormats(t *testing.T) {
	t.Parallel()
	album := decodeItem(t, map[string]any{
		"title": "Live Hits", "Format": []map[string]any{{"tag": "Album"}},
		"Subformat": []map[string]any{{"tag": "Live"}, {"tag": "Compilation"}},
	})
	w, _ := albumWrite(album, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"album", "live", "compilation"}, scrapertest.TitleTags(w, tags.TagTypeAlbumType))
}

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
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeItem(t testing.TB, raw map[string]any) *jellyfin.LibraryItem {
	t.Helper()
	body, err := json.Marshal(raw)
	require.NoError(t, err)
	var item jellyfin.LibraryItem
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
	for rangeType, want := range map[string][]string{
		"":                    nil,
		"SDR":                 nil,
		"Unknown":             nil,
		"DOVIInvalid":         {"hdr10"},
		"HDR10":               {"HDR10"},
		"HDR10Plus":           {"HDR10Plus"},
		"HLG":                 {"HLG"},
		"DOVI":                {"dolbyvision"},
		"DOVIWithSDR":         {"dolbyvision"},
		"DOVIWithEL":          {"dolbyvision"},
		"DOVIWithHDR10":       {"dolbyvision", "hdr10"},
		"DOVIWithHLG":         {"dolbyvision", "hlg"},
		"DOVIWithHDR10Plus":   {"dolbyvision", "hdr10plus"},
		"DOVIWithELHDR10Plus": {"dolbyvision", "hdr10plus"},
	} {
		assert.Equal(t, want, hdrFormats(rangeType), rangeType)
	}
}

func TestStreamsUnknownHDRIsNoted(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := newBuilder(unmapped)
	streams(b, []jellyfin.MediaStream{{Type: "Video", Width: 1920, Height: 1080, VideoRangeType: "HDR12"}})
	w := b.Write()
	assert.Equal(t, []string{"1080p"}, scrapertest.MediaTags(w, tags.TagTypeResolution))
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeHDR))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeHDR))
}

func TestPeople(t *testing.T) {
	t.Parallel()
	b := newBuilder(&scraper.UnmappedValues{})
	people(b, []jellyfin.Person{
		{Name: "Guest One", Type: "GuestStar"},
		{Name: "Lead", Type: "Actor"},
		{Name: "Some Producer", Type: "Producer"},
		{Name: "Composer", Type: "Composer"},
		{Name: "Dir", Type: "Director"},
		{Name: "Pen", Type: "Writer"},
	})
	w := b.Write()
	assert.Equal(t, []string{"guest-one", "lead"}, scrapertest.TitleTags(w, tags.TagTypeCast))
	assert.Equal(t, []string{"dir"}, scrapertest.TitleTags(w, tags.TagTypeDirector))
	assert.Equal(t, []string{"pen"}, scrapertest.TitleTags(w, tags.TagTypeWriter))
}

func TestRatingsMissingAreNotZero(t *testing.T) {
	t.Parallel()
	w, _ := movieWrite(&jellyfin.LibraryItem{Name: "x"}, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeRating))
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeCriticRating))
}

func TestProviderIDsAnyCase(t *testing.T) {
	t.Parallel()
	w, _ := movieWrite(&jellyfin.LibraryItem{ProviderIDs: map[string]string{"TMDB": "1", "imdb": "tt2"}},
		&scraper.UnmappedValues{})
	assert.Equal(t, "1", scrapertest.PropText(w.TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "tt2", scrapertest.PropText(w.TitleProps, tags.TagPropertyIMDBID))
	assert.Equal(t, "x", providerID(map[string]string{"musicbrainzalbum": "x"}, "MusicBrainzAlbum"))
}

func TestYearFallsBackToPremiereDate(t *testing.T) {
	t.Parallel()
	w, _ := movieWrite(&jellyfin.LibraryItem{PremiereDate: "1999-03-31T00:00:00.0000000Z"},
		&scraper.UnmappedValues{})
	assert.Equal(t, []string{"1999"}, scrapertest.TitleTags(w, tags.TagTypeYear))
}

func TestMovieArtSlots(t *testing.T) {
	t.Parallel()
	_, art := movieWrite(decodeItem(t, richMovie()), &scraper.UnmappedValues{})
	got := artByProperty(art)
	assert.Equal(t, jellyfin.ImageRef(id(12), "Primary", 0, "p1"), got[tags.TagPropertyImagePoster])
	assert.Equal(t, jellyfin.ImageRef(id(12), "Backdrop", 0, "bd1"), got[tags.TagPropertyImageFanart],
		"the first backdrop")
	assert.Equal(t, jellyfin.ImageRef(id(12), "Logo", 0, "l1"), got[tags.TagPropertyImageWheel])
	assert.Equal(t, jellyfin.ImageRef(id(12), "Banner", 0, "b1"), got[tags.TagPropertyImageBanner])
	assert.Equal(t, config.ScraperMediaPoster, art[0].Kind)
}

// An episode's own art comes before its series', and the series' poster is
// the poster.
func TestEpisodeArtFallsBackToSeries(t *testing.T) {
	t.Parallel()
	e := &jellyfin.LibraryItem{
		ID: id(1), SeriesID: id(5), SeriesPrimaryImageTag: "sp",
		ImageTags:        map[string]string{"Primary": "still", "Logo": "own"},
		ParentLogoItemID: id(5), ParentLogoImageTag: "sl",
		ParentBackdropItemID: id(5), ParentBackdropImageTags: []string{"sb"},
	}
	_, art := episodeWrite(e, nil, &scraper.UnmappedValues{})
	got := artByProperty(art)
	assert.Equal(t, jellyfin.ImageRef(id(1), "Primary", 0, "still"), got[tags.TagPropertyImageThumbnail])
	assert.Equal(t, jellyfin.ImageRef(id(5), "Primary", 0, "sp"), got[tags.TagPropertyImagePoster])
	assert.Equal(t, jellyfin.ImageRef(id(1), "Logo", 0, "own"), got[tags.TagPropertyImageWheel])
	assert.Equal(t, jellyfin.ImageRef(id(5), "Backdrop", 0, "sb"), got[tags.TagPropertyImageFanart])
	_, hasClearart := got[tags.TagPropertyImageClearart]
	assert.False(t, hasClearart)
}

// An episode whose series is not in the library still maps its own facts.
func TestArtRefsIgnoreIDSpelling(t *testing.T) {
	t.Parallel()
	show := &jellyfin.LibraryItem{ID: gid(5), ImageTags: map[string]string{"Primary": "p1"}}
	episode := &jellyfin.LibraryItem{ID: gid(6), SeriesID: id(5), SeriesPrimaryImageTag: "p1"}
	assert.Equal(t, jellyfin.ImageRef(id(5), "Primary", 0, "p1"), artMap(show)["primary"])
	assert.Equal(t, artMap(show)["primary"], artMap(episode)[artSeriesPrimary],
		"one series image, whichever form of its ID each item carries")
}

func TestEpisodeWithoutSeries(t *testing.T) {
	t.Parallel()
	w, _ := episodeWrite(&jellyfin.LibraryItem{
		Overview: "Things.", Genres: []string{"Drama"}, PremiereDate: "2011-04-17",
	}, nil, &scraper.UnmappedValues{})
	assert.Equal(t, "Things.", scrapertest.PropText(w.TitleProps, tags.TagPropertyDescription))
	assert.Equal(t, []string{"drama"}, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"2011"}, scrapertest.TitleTags(w, tags.TagTypeYear))
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeAgeRating))
}

func TestSongArtFallsBackToAlbum(t *testing.T) {
	t.Parallel()
	_, art := songWrite(&jellyfin.LibraryItem{ID: id(3), AlbumID: id(4), AlbumPrimaryImageTag: "cover"},
		&scraper.UnmappedValues{})
	assert.Equal(t, jellyfin.ImageRef(id(4), "Primary", 0, "cover"), artByProperty(art)[tags.TagPropertyImageBoxart])

	_, art = songWrite(&jellyfin.LibraryItem{
		ID: id(3), ImageTags: map[string]string{"Primary": "own"}, AlbumID: id(4), AlbumPrimaryImageTag: "cover",
	}, &scraper.UnmappedValues{})
	assert.Equal(t, jellyfin.ImageRef(id(3), "Primary", 0, "own"), artByProperty(art)[tags.TagPropertyImageBoxart])
}

func TestAlbumArtSlots(t *testing.T) {
	t.Parallel()
	_, art := albumWrite(&jellyfin.LibraryItem{
		ID: id(4), ImageTags: map[string]string{"Primary": "front", "BoxRear": "back", "Disc": "cd"},
	}, &scraper.UnmappedValues{})
	got := artByProperty(art)
	assert.Equal(t, jellyfin.ImageRef(id(4), "Primary", 0, "front"), got[tags.TagPropertyImageBoxart])
	assert.Equal(t, jellyfin.ImageRef(id(4), "BoxRear", 0, "back"), got[tags.TagPropertyImageBoxartBack])
	assert.Equal(t, jellyfin.ImageRef(id(4), "Disc", 0, "cd"), got[tags.TagPropertyImagePhysical])
}

func TestMovieBoxAndScreenshotSlots(t *testing.T) {
	t.Parallel()
	_, art := movieWrite(&jellyfin.LibraryItem{
		ID: id(7), ImageTags: map[string]string{"Primary": "p", "Box": "case", "Screenshot": "shot"},
	}, &scraper.UnmappedValues{})
	got := artByProperty(art)
	assert.Equal(t, jellyfin.ImageRef(id(7), "Box", 0, "case"), got[tags.TagPropertyImageBoxart])
	assert.Equal(t, jellyfin.ImageRef(id(7), "Screenshot", 0, "shot"), got[tags.TagPropertyImageScreenshot])
}

func TestSongTrackAndDisc(t *testing.T) {
	t.Parallel()
	var song jellyfin.LibraryItem
	require.NoError(t, json.Unmarshal([]byte(`{"Id":"s","IndexNumber":7,"ParentIndexNumber":2}`), &song))
	w, _ := songWrite(&song, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"7"}, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Equal(t, []string{"2"}, scrapertest.MediaTags(w, tags.TagTypeDisc))

	w, _ = songWrite(&jellyfin.LibraryItem{ID: "s"}, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeDisc))
}

func FuzzItemWrites(f *testing.F) {
	movie, err := json.Marshal(richMovie())
	require.NoError(f, err)
	f.Add(movie)
	f.Add([]byte(`{"Name":"x","Genres":["Rock / Pop"],"People":[{"Name":"\n","Type":"Actor"}],` +
		`"RunTimeTicks":-5,"ProductionYear":99999}`))
	f.Add([]byte(`{"CommunityRating":1e308,"CriticRating":-1,"PremiereDate":"0000"}`))
	f.Add([]byte(`{"MediaStreams":[{"Type":"Video","Width":-1,"Height":99999999,"VideoRangeType":"DOVI"},` +
		`{"Type":"Audio","Channels":-3}]}`))
	f.Add([]byte(`{"ProviderIds":{"MusicBrainzArtist":"","x":"y"},"Genres":["` + strings.Repeat("a", 300) + `"]}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		var item jellyfin.LibraryItem
		if json.Unmarshal(body, &item) != nil {
			return
		}
		unmapped := &scraper.UnmappedValues{}
		for _, write := range []mapper{movieWrite, showWrite, songWrite, albumWrite, artistWrite} {
			w, _ := write(&item, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		w, _ := episodeWrite(&item, &item, unmapped)
		scrapertest.RequireValidWrite(t, w)
		w, _ = episodeWrite(&item, nil, unmapped)
		scrapertest.RequireValidWrite(t, w)
	})
}

func TestMovieCollectionTrailerOriginalTitleAndCrew(t *testing.T) {
	t.Parallel()
	m := &jellyfin.LibraryItem{
		ID: id(9), Name: "Alien", OriginalTitle: "Alien",
		ProviderIDs: map[string]string{"TmdbCollection": "8091"},
		RemoteTrailers: []jellyfin.RemoteTrailer{
			{URL: "http://insecure.example/t"}, {URL: "https://www.youtube.com/watch?v=LjLamj-b0I8"},
		},
		People: []jellyfin.Person{
			{Name: "Walter Hill", Type: "Producer"},
			{Name: "Jerry Goldsmith", Type: "Composer"},
			{Name: "Someone", Type: "Editor"},
		},
		ImageTags: map[string]string{"Thumb": "land"},
	}
	w, art := movieWriteIn(m, map[string]string{"8091": "Alien Collection"}, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"alien"}, scrapertest.TitleTags(w, tags.TagTypeCollection))
	assert.Equal(t, "https://www.youtube.com/watch?v=LjLamj-b0I8",
		scrapertest.PropText(w.TitleProps, tags.TagPropertyTrailer))
	assert.Empty(t, scrapertest.PropText(w.TitleProps, tags.TagPropertyOriginalTitle), "the same as the title")
	assert.Equal(t, []string{"walter-hill"}, scrapertest.TitleTags(w, tags.TagTypeProducer))
	assert.Equal(t, []string{"jerry-goldsmith"}, scrapertest.TitleTags(w, tags.TagTypeComposer))
	assert.Equal(t, jellyfin.ImageRef(id(9), "Thumb", 0, "land"), artByProperty(art)[tags.TagPropertyImageLandscape])

	w, _ = movieWrite(m, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeCollection), "no collection names known")
}

func TestShowStatus(t *testing.T) {
	t.Parallel()
	w, _ := showWrite(&jellyfin.LibraryItem{ID: id(5), Name: "Show", Status: "Ended"}, &scraper.UnmappedValues{})
	assert.Equal(t, []string{string(tags.TagShowStatusEnded)}, scrapertest.TitleTags(w, tags.TagTypeShowStatus))
}

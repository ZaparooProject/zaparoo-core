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
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtRefsFirstKeyWins(t *testing.T) {
	t.Parallel()
	refs := libraryserver.ArtRefs(
		map[string]string{"album.thumb": "image://album/", "thumb": " ", "fanart": "image://f/"}, songArt)
	require.Len(t, refs, 2)
	assert.Equal(t, libraryserver.Art{
		Kind: config.ScraperMediaBoxart, Property: tags.TagPropertyImageBoxart, Ref: "image://album/",
	}, refs[0],
		"a blank key falls through to the next one for the same property")
	assert.Equal(t, tags.TagPropertyImageFanart, refs[1].Property)

	refs = libraryserver.ArtRefs(map[string]string{"album.thumb": "image://album/", "thumb": "image://own/"}, songArt)
	require.Len(t, refs, 1)
	assert.Equal(t, "image://own/", refs[0].Ref)
}

func TestAlbumArtIncludes3DCase(t *testing.T) {
	t.Parallel()
	refs := libraryserver.ArtRefs(map[string]string{"3dcase": "image://case/"}, albumArt)
	require.Len(t, refs, 1)
	assert.Equal(t, libraryserver.Art{
		Kind: config.ScraperMediaBoxart3D, Property: tags.TagPropertyImageBoxart3D, Ref: "image://case/",
	}, refs[0])
}

func TestRatingsPreferAudienceThenDefault(t *testing.T) {
	t.Parallel()
	b := newBuilder(&scraper.UnmappedValues{})
	ratings(b, 0, map[string]kodi.Rating{
		"themoviedb":            {Rating: 6.04},
		"imdb":                  {Rating: 8.0, Default: true},
		"tomatometertopcritics": {Rating: 9.0},
		"tomatometerallcritics": {Rating: 0},
	})
	assert.Equal(t, []string{"80"}, scrapertest.TitleTags(b.Write(), tags.TagTypeRating),
		"the default source fills a missing rating")
	assert.Equal(t, []string{"90"}, scrapertest.TitleTags(b.Write(), tags.TagTypeCriticRating),
		"a zero critic score is skipped for the next source")

	b = newBuilder(&scraper.UnmappedValues{})
	ratings(b, 11, nil)
	assert.Empty(t, b.Write().TitleTags, "a score out of range is dropped")
}

func TestCastCapAndProperty(t *testing.T) {
	t.Parallel()
	members := make([]kodi.CastMember, 0, 34)
	members = append(members,
		kodi.CastMember{Name: "B", Order: 1}, kodi.CastMember{Name: "A", Order: 0},
		kodi.CastMember{Name: "A", Order: 2}, kodi.CastMember{Name: " "})
	for i := range 30 {
		members = append(members, kodi.CastMember{Name: "Extra " + strings.Repeat("x", i+1), Order: 10 + i})
	}
	b := newBuilder(&scraper.UnmappedValues{})
	cast(b, members)
	castTags := scrapertest.TitleTags(b.Write(), tags.TagTypeCast)
	require.Len(t, castTags, libraryserver.MaxCastTags)
	assert.Equal(t, []string{"a", "b"}, castTags[:2])
	lines := strings.Split(scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyCast), "\n")
	assert.Len(t, lines, 32, "every distinct billed name, without blanks")
	assert.Equal(t, "A", lines[0])

	long := make([]kodi.CastMember, 0, 2000)
	for i := range 2000 {
		long = append(long, kodi.CastMember{Name: "Somebody Name", Order: i})
	}
	b = newBuilder(&scraper.UnmappedValues{})
	cast(b, long)
	assert.Len(t, scrapertest.TitleTags(b.Write(), tags.TagTypeCast), 1, "one name, however often it is billed")

	for i := range long {
		long[i].Name = "Person " + strings.Repeat("n", i%50) + string(rune('a'+i%26)) + string(rune('A'+i/26%26))
	}
	b = newBuilder(&scraper.UnmappedValues{})
	cast(b, long)
	prop := scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyCast)
	assert.LessOrEqual(t, len(prop), libraryserver.MaxCastPropertyLength)
	assert.NotEmpty(t, prop)
}

func TestStreamsDropUnknownValues(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := newBuilder(unmapped)
	streams(b, &kodi.StreamDetails{
		Video:    []kodi.VideoStream{{Width: 1920, Height: 1080, HDRType: "hdr-future"}, {Width: 640, Height: 480}},
		Audio:    []kodi.AudioStream{{Channels: 2, Language: "und"}, {Channels: 2, Language: "klingon"}},
		Subtitle: []kodi.SubtitleStream{{Language: ""}},
	})
	assert.Equal(t, []string{"1080p"}, scrapertest.MediaTags(b.Write(), tags.TagTypeResolution),
		"the first picture only")
	assert.Empty(t, scrapertest.MediaTags(b.Write(), tags.TagTypeHDR))
	assert.Equal(t, []string{"2-0"}, scrapertest.MediaTags(b.Write(), tags.TagTypeAudioChannels),
		"one value per layout")
	assert.Empty(t, scrapertest.MediaTags(b.Write(), tags.TagTypeAudioLang))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeHDR))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAudioLang), "und is not a language to report")
}

func TestEpisodeWithoutShow(t *testing.T) {
	t.Parallel()
	w, art := episodeWrite(&kodi.EpisodeDetails{
		Title: "Ep", FirstAired: "not a date", Art: map[string]string{"thumb": "image://t/"},
	}, nil, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Empty(t, scrapertest.TitleTags(w, tags.TagTypeYear))
	require.Len(t, art, 1)
	assert.Equal(t, tags.TagPropertyImageThumbnail, art[0].Property)
}

func TestEpisodeWritesSeasonAndEpisode(t *testing.T) {
	t.Parallel()
	w, _ := episodeWrite(&kodi.EpisodeDetails{Season: 2, Episode: 15}, nil, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"2"}, scrapertest.MediaTags(w, tags.TagTypeSeason))
	assert.Equal(t, []string{"15"}, scrapertest.MediaTags(w, tags.TagTypeEpisode))

	unmapped := &scraper.UnmappedValues{}
	w, _ = episodeWrite(&kodi.EpisodeDetails{Season: 0, Episode: 3}, nil, unmapped)
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeSeason), "season 0 is specials")
	assert.Equal(t, []string{"3"}, scrapertest.MediaTags(w, tags.TagTypeEpisode))
	assert.Zero(t, unmapped.Count(tags.TagTypeSeason))
}

func TestSongWritesTrackAndDisc(t *testing.T) {
	t.Parallel()
	w, _ := songWrite(&kodi.SongDetails{Track: 7, Disc: 2}, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"7"}, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Equal(t, []string{"2"}, scrapertest.MediaTags(w, tags.TagTypeDisc))

	w, _ = songWrite(&kodi.SongDetails{}, &scraper.UnmappedValues{})
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeTrack))
	assert.Empty(t, scrapertest.MediaTags(w, tags.TagTypeDisc))
}

func TestTVShowWrite(t *testing.T) {
	t.Parallel()
	w, art := tvShowWrite(&kodi.TVShowDetails{
		Title: "Show", Plot: "About.", Premiered: "1999-01-10", MPAA: "TV-14",
		Genre: kodi.StringList{"Sci-Fi & Fantasy"},
		Art:   map[string]string{"poster": "image://p/", "banner": "image://b/"},
	}, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"1999"}, scrapertest.TitleTags(w, tags.TagTypeYear))
	assert.Equal(t, []string{"science-fiction", "fantasy"}, scrapertest.TitleTags(w, tags.TagTypeFilmGenre))
	assert.Equal(t, []string{"ustv:14"}, scrapertest.TitleTags(w, tags.TagTypeAgeRating))
	assert.Len(t, art, 2)
}

// FuzzItemWrites feeds library items from an untrusted server through every
// item mapping; each must give a write the database accepts.
func FuzzItemWrites(f *testing.F) {
	movie, err := json.Marshal(richMovie())
	require.NoError(f, err)
	f.Add(movie)
	f.Add([]byte(`{"title":"x","genre":"Rock / Pop","cast":[{"name":"\n","order":-1}],"runtime":-5,"year":99999}`))
	f.Add([]byte(`{"rating":1e308,"ratings":{"metacritic":{"rating":-1}},"firstaired":"2024","premiered":"0000"}`))
	f.Add([]byte(`{"streamdetails":{"video":[{"width":-1,"height":99999999}],"audio":[{"channels":-3}]}}`))
	f.Add([]byte(`{"musicbrainzartistid":["","x"],"mood":["` + strings.Repeat("a", 300) + `"]}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		unmapped := &scraper.UnmappedValues{}
		var m kodi.MovieDetails
		if json.Unmarshal(body, &m) == nil {
			w, _ := movieWrite(&m, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var s kodi.TVShowDetails
		if json.Unmarshal(body, &s) == nil {
			w, _ := tvShowWrite(&s, unmapped)
			scrapertest.RequireValidWrite(t, w)
			var e kodi.EpisodeDetails
			if json.Unmarshal(body, &e) == nil {
				w, _ = episodeWrite(&e, &s, unmapped)
				scrapertest.RequireValidWrite(t, w)
			}
		}
		var song kodi.SongDetails
		if json.Unmarshal(body, &song) == nil {
			w, _ := songWrite(&song, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var album kodi.AlbumDetails
		if json.Unmarshal(body, &album) == nil {
			w, _ := albumWrite(&album, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
		var artist kodi.ArtistDetails
		if json.Unmarshal(body, &artist) == nil {
			w, _ := artistWrite(&artist, unmapped)
			scrapertest.RequireValidWrite(t, w)
		}
	})
}

func TestMovieCollectionTrailerAndOriginalTitle(t *testing.T) {
	t.Parallel()
	w, _ := movieWrite(&kodi.MovieDetails{
		Title: "Spirited Away", OriginalTitle: "Sen to Chihiro no Kamikakushi", Set: "Ghibli Collection",
		Trailer: "plugin://plugin.video.youtube/play/?video_id=ByXuk9QqQkk",
	}, &scraper.UnmappedValues{})
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"ghibli"}, scrapertest.TitleTags(w, tags.TagTypeCollection))
	assert.Equal(t, "https://www.youtube.com/watch?v=ByXuk9QqQkk",
		scrapertest.PropText(w.TitleProps, tags.TagPropertyTrailer))
	assert.Equal(t, "Sen to Chihiro no Kamikakushi", scrapertest.PropText(w.TitleProps, tags.TagPropertyOriginalTitle))
}

func TestTVShowStatus(t *testing.T) {
	t.Parallel()
	w, _ := tvShowWrite(&kodi.TVShowDetails{Title: "Show", Status: "Returning Series"}, &scraper.UnmappedValues{})
	assert.Equal(t, []string{string(tags.TagShowStatusContinuing)}, scrapertest.TitleTags(w, tags.TagTypeShowStatus))
}

func TestAlbumTypes(t *testing.T) {
	t.Parallel()
	w, _ := albumWrite(&kodi.AlbumDetails{Title: "Hits", Type: "album; compilation", ReleaseType: "album"},
		&scraper.UnmappedValues{})
	assert.Equal(t, []string{"album", "compilation"}, scrapertest.TitleTags(w, tags.TagTypeAlbumType))

	w, _ = albumWrite(&kodi.AlbumDetails{Title: "Hit", ReleaseType: "single", Compilation: true},
		&scraper.UnmappedValues{})
	assert.Equal(t, []string{"single", "compilation"}, scrapertest.TitleTags(w, tags.TagTypeAlbumType),
		"without the files' types, Kodi's album or single, and the compilation flag")
}

func TestSongComposers(t *testing.T) {
	t.Parallel()
	w, _ := songWrite(&kodi.SongDetails{DisplayComposer: "John Lennon / Paul McCartney"}, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"john-lennon", "paul-mccartney"}, scrapertest.TitleTags(w, tags.TagTypeComposer))
	w, _ = songWrite(&kodi.SongDetails{DisplayComposer: "AC/DC"}, &scraper.UnmappedValues{})
	assert.Equal(t, []string{"ac-dc"}, scrapertest.TitleTags(w, tags.TagTypeComposer))
}

func TestArtFallbacks(t *testing.T) {
	t.Parallel()
	refs := libraryserver.ArtRefs(map[string]string{"keyart": "image://key/", "landscape": "image://land/"}, videoArt)
	got := map[tags.TagValue]string{}
	for _, r := range refs {
		got[r.Property] = r.Ref
	}
	assert.Equal(t, "image://key/", got[tags.TagPropertyImagePoster], "key art stands in for a missing poster")
	assert.Equal(t, "image://land/", got[tags.TagPropertyImageLandscape])

	refs = libraryserver.ArtRefs(map[string]string{
		"season.poster": "image://season/", "tvshow.poster": "image://show/",
	}, episodeArt)
	for _, r := range refs {
		if r.Property == tags.TagPropertyImagePoster {
			assert.Equal(t, "image://season/", r.Ref, "a season's poster before its show's")
		}
	}
}

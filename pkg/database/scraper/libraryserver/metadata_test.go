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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
)

func TestBuilderCollection(t *testing.T) {
	t.Parallel()
	b := NewBuilder("test", &scraper.UnmappedValues{})
	b.Collection("The Matrix Collection", " Alien ", "", "Collection")
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"the-matrix", "alien", "collection"}, scrapertest.TitleTags(w, tags.TagTypeCollection))
}

func TestBuilderOriginalTitle(t *testing.T) {
	t.Parallel()
	b := NewBuilder("test", &scraper.UnmappedValues{})
	b.OriginalTitle("Sen to Chihiro no Kamikakushi", "Spirited Away")
	assert.Equal(t, "Sen to Chihiro no Kamikakushi",
		scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyOriginalTitle))

	b = NewBuilder("test", &scraper.UnmappedValues{})
	b.OriginalTitle("ALIEN", "Alien")
	b.OriginalTitle(" ", "Alien")
	assert.Empty(t, b.Write().TitleProps, "an original title the same as the title is not stored")
}

func TestTrailerURL(t *testing.T) {
	t.Parallel()
	const watch = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	for raw, want := range map[string]string{
		watch: watch,
		"plugin://plugin.video.youtube/?action=play_video&videoid=dQw4w9WgXcQ": watch,
		"plugin://plugin.video.youtube/play/?video_id=dQw4w9WgXcQ":             watch,
		"plugin://plugin.video.youtube/play/?video_id=bad id":                  "",
		"plugin://plugin.video.other/play/?video_id=dQw4w9WgXcQ":               "",
		"smb://user:pass@nas/trailers/alien.mkv":                               "",
		"/storage/trailers/alien.mkv":                                          "",
		"http://example.com/trailer.mp4":                                       "",
		"https://user:pass@example.com/trailer.mp4":                            "",
		"": "",
	} {
		got, ok := TrailerURL(raw)
		assert.Equal(t, want, got, raw)
		assert.Equal(t, want != "", ok, raw)
	}
}

func TestBuilderShowStatus(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]tags.TagValue{
		"Continuing": tags.TagShowStatusContinuing, "returning series": tags.TagShowStatusContinuing,
		"Ended": tags.TagShowStatusEnded, "canceled": tags.TagShowStatusCancelled,
		"In Production": tags.TagShowStatusUpcoming, "Unreleased": tags.TagShowStatusUpcoming,
	} {
		b := NewBuilder("test", &scraper.UnmappedValues{})
		b.ShowStatus(raw)
		assert.Equal(t, []string{string(want)}, scrapertest.TitleTags(b.Write(), tags.TagTypeShowStatus), raw)
	}
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.ShowStatus("Hiatus")
	assert.Empty(t, b.Write().TitleTags)
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeShowStatus))
}

func TestBuilderAlbumTypes(t *testing.T) {
	t.Parallel()
	unmapped := &scraper.UnmappedValues{}
	b := NewBuilder("test", unmapped)
	b.AlbumTypes("album; compilation", "Album/Live", "Spoken Word", "EP", "bootleg")
	w := b.Write()
	scrapertest.RequireValidWrite(t, w)
	assert.Equal(t, []string{"album", "compilation", "live", "spokenword", "ep"},
		scrapertest.TitleTags(w, tags.TagTypeAlbumType))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeAlbumType), "a type MusicBrainz does not have is noted")
}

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

package tags

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// IsScannerOwnedType gates which tags enter a media identity observation, and
// those tags are hashed into the cross-service observation fingerprint: a type
// silently changing sides here re-fingerprints every affected media on every
// device. Pin both sides of the boundary.
func TestIsScannerOwnedType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		tagType TagType
		owned   bool
	}{
		{tagType: TagTypeRegion, owned: true},
		{tagType: TagTypeLang, owned: true},
		{tagType: TagTypeRev, owned: true},
		{tagType: TagTypeUnfinished, owned: true},
		{tagType: TagTypeExtension, owned: true},
		{tagType: TagTypeInput, owned: true},
		{tagType: TagTypePlayers, owned: true},
		// User intent, scraped metadata and bookkeeping are all excluded.
		{tagType: TagTypeUser, owned: false},
		{tagType: TagTypeProperty, owned: false},
		{tagType: TagTypeRating, owned: false},
		{tagType: TagTypeGenre, owned: false},
		{tagType: TagTypeMameParent, owned: false},
		{tagType: TagTypeMameStatus, owned: false},
		// Film, TV and music metadata and per-stream facts come from scrapers.
		{tagType: TagTypeFilmGenre, owned: false},
		{tagType: TagTypeMusicGenre, owned: false},
		{tagType: TagTypeMusicStyle, owned: false},
		{tagType: TagTypeMusicTheme, owned: false},
		{tagType: TagTypeMusicMood, owned: false},
		{tagType: TagTypeDirector, owned: false},
		{tagType: TagTypeWriter, owned: false},
		{tagType: TagTypeCast, owned: false},
		{tagType: TagTypeArtist, owned: false},
		{tagType: TagTypeAlbumArtist, owned: false},
		{tagType: TagTypeAlbum, owned: false},
		{tagType: TagTypeCountry, owned: false},
		{tagType: TagTypeResolution, owned: false},
		{tagType: TagTypeHDR, owned: false},
		{tagType: TagTypeAudioChannels, owned: false},
		{tagType: TagTypeAudioLang, owned: false},
		{tagType: TagTypeSubtitle, owned: false},
		{tagType: TagTypePinball, owned: false},
		{tagType: TagTypeDesigner, owned: false},
		{tagType: ScraperType("igdb"), owned: false},
		{tagType: ScraperRunType("igdb"), owned: false},
		// An unknown type is scanner-owned by default: new scanner tag types
		// must not silently vanish from identity snapshots.
		{tagType: TagType("brand-new-scanner-type"), owned: true},
	}
	for _, tt := range tests {
		t.Run(string(tt.tagType), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.owned, IsScannerOwnedType(tt.tagType))
		})
	}
}

func TestIsExclusiveType(t *testing.T) {
	t.Parallel()

	assert.True(t, IsExclusiveType(TagTypeYear), "one authoritative release year")
	assert.True(t, IsExclusiveType(TagTypeDeveloper))
	assert.True(t, IsExclusiveType(TagTypeMameStatus), "one MAME driver status per set")
	assert.False(t, IsExclusiveType(TagTypeRegion), "media can carry several regions")
	assert.False(t, IsExclusiveType(TagTypeLang))
	assert.True(t, IsExclusiveType(TagTypeResolution), "one picture size per file")
	assert.False(t, IsExclusiveType(TagTypeHDR), "a file can carry several HDR formats")
	assert.False(t, IsExclusiveType(TagTypeAudioChannels), "one layout per audio track")
	assert.False(t, IsExclusiveType(TagTypeCast))
	assert.False(t, IsExclusiveType(TagType("unknown-type")), "unknown types default to additive")
}

func TestSingleValueFamily(t *testing.T) {
	t.Parallel()
	cases := []struct {
		tagType TagType
		value   string
		family  string
	}{
		{TagTypeSearch, "tate:cw", "tate:"},
		{TagTypeSearch, "tate:ccw", "tate:"},
		{TagTypeInput, "buttons:0003", "buttons:"},
		{TagTypeSearch, "franchise:tate", ""},
		{TagTypeInput, "joystick:0008", ""},
		{TagTypePlayers, "tate:cw", ""},
	}
	for _, c := range cases {
		family, ok := SingleValueFamily(c.tagType, c.value)
		assert.Equal(t, c.family, family, "%s:%s", c.tagType, c.value)
		assert.Equal(t, c.family != "", ok, "%s:%s", c.tagType, c.value)
	}
}

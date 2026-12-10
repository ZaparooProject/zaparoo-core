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

import "strings"

// CanonicalIsExclusive maps each canonical tag type to its IsExclusive flag.
//
// IsExclusive = true  → single-value per entity; scrapers perform delete-then-insert.
// IsExclusive = false → additive; scrapers use INSERT OR IGNORE.
//
// Types absent from this map are considered non-exclusive (false) by default.
// This map is used both by SeedCanonicalTags (to set the flag at insert time) and
// by the indexing pipeline when creating dynamic tag types at runtime.
var CanonicalIsExclusive = map[TagType]bool{
	// Title-level metadata — one authoritative value per title
	TagTypeDeveloper:    true,
	TagTypePublisher:    true,
	TagTypeYear:         true,
	TagTypeRating:       true,
	TagTypeCriticRating: true,

	// File-level single-value types
	TagTypeRev:         true,
	TagTypeDisc:        true,
	TagTypeDiscTotal:   true,
	TagTypeExtension:   true,
	TagTypeMedia:       true,
	TagTypeArcadeBoard: true,
	TagTypeProtection:  true, // one copy-protection state per romset (cabinet stays additive)
	TagTypeMameStatus:  true, // one MAME driver status per set
	TagTypeResolution:  true, // one picture size per file
	TagTypeVideoCodec:  true, // one video codec per file
	TagTypeShowStatus:  true, // one status per show

	// Sequential ordering types
	TagTypeSeason:  true,
	TagTypeEpisode: true,
	TagTypeTrack:   true,
	TagTypeVolume:  true,
	TagTypeIssue:   true,

	// Single status types
	TagTypeUnfinished: true,
	TagTypeCopyright:  true,

	// One build/romset date per file
	TagTypeBuildDate: true,

	// Additive types — explicit false for documentation; these are the default
	TagTypeLang:          false,
	TagTypeRegion:        false,
	TagTypeDump:          false,
	TagTypeGenre:         false,
	TagTypeCompatibility: false,
}

// IsExclusiveType returns true if the given tag type is exclusive (single-value).
// Unknown types default to false (additive).
func IsExclusiveType(t TagType) bool {
	return CanonicalIsExclusive[t]
}

// singleValueFamilies lists the value families of additive types that state
// one fact, so a row holds one value of each: a screen is turned one way and
// a control panel has one button count. Sources disagree on these, and two
// values would answer filters for both.
var singleValueFamilies = map[TagType][]string{ //nolint:gochecknoglobals // Static lookup table.
	TagTypeSearch: {"tate:"},
	TagTypeInput:  {"buttons:"},
}

// SingleValueFamily returns the family a value belongs to when its type holds
// one value of that family per row. Fill-missing scrape writes leave the
// family alone once a row holds a value of it.
func SingleValueFamily(t TagType, value string) (string, bool) {
	for _, family := range singleValueFamilies[t] {
		if strings.HasPrefix(value, family) {
			return family, true
		}
	}
	return "", false
}

// IsUserOwnedType returns true for tag types that users can mutate directly.
// Scanner reconciliation must preserve these even when generated metadata changes.
func IsUserOwnedType(t TagType) bool {
	return t == TagTypeUser
}

// IsScannerOwnedType reports whether a file-level tag is produced and
// reconciled by media scanning. User intent, scraped metadata, properties, and
// scraper bookkeeping are excluded from scanner-derived identity snapshots.
func IsScannerOwnedType(t TagType) bool {
	switch t {
	case TagTypeUser, TagTypeProperty, TagTypeRating, TagTypeCriticRating, TagTypeGenre,
		TagTypeMameParent, TagTypeMameStatus, TagTypeAgeRating, TagTypeTheme,
		TagTypeFilmGenre, TagTypeMusicGenre, TagTypeMusicStyle, TagTypeMusicTheme,
		TagTypeMusicMood, TagTypeDirector, TagTypeWriter, TagTypeCast, TagTypeArtist,
		TagTypeAlbumArtist, TagTypeAlbum, TagTypeCountry, TagTypeResolution, TagTypeHDR,
		TagTypeAudioChannels, TagTypeVideoCodec, TagTypeAudioCodec, TagTypeAudioLang, TagTypeSubtitle,
		TagTypeAchievements,
		TagTypePinball, TagTypeDesigner, TagTypeCollection, TagTypeComposer, TagTypeProducer,
		TagTypeShowStatus, TagTypeAlbumType:
		return false
	default:
	}

	tagType := string(t)
	return !strings.HasPrefix(tagType, ScraperTypePrefix) &&
		!strings.HasPrefix(tagType, ScraperRunTypePrefix)
}

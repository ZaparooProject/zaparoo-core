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
	"net/url"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// maxTitleLength bounds a stored original title, in bytes.
const maxTitleLength = 500

// maxTrailerLength bounds a stored trailer address, in bytes.
const maxTrailerLength = 2048

// Collection adds the collections an item belongs to. TMDb names its
// collections "<Name> Collection", so that suffix is left off.
func (b *Builder) Collection(names ...string) {
	for _, raw := range names {
		raw = strings.TrimSpace(raw)
		if trimmed := strings.TrimSpace(strings.TrimSuffix(raw, " Collection")); trimmed != "" {
			raw = trimmed
		}
		b.Name(tags.TagTypeCollection, raw)
	}
}

// OriginalTitle stores an item's title in its original language when it
// differs from the title the item is listed under.
func (b *Builder) OriginalTitle(original, title string) {
	original = strings.TrimSpace(original)
	if original == "" || strings.EqualFold(original, strings.TrimSpace(title)) {
		return
	}
	b.TitleProp(tags.TagPropertyOriginalTitle, Truncate(original, maxTitleLength))
}

// Trailer stores an item's trailer when it is a web address a client can
// open. Kodi's YouTube add-on addresses become YouTube watch addresses;
// local, network-share and add-on paths are dropped, since a client cannot
// play them and a share path can hold a login.
func (b *Builder) Trailer(raw string) {
	if u, ok := TrailerURL(raw); ok {
		b.TitleProp(tags.TagPropertyTrailer, u)
	}
}

// TrailerURL returns raw as a trailer address worth storing.
func TrailerURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxTrailerLength {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		if u.User != nil || u.Host == "" {
			return "", false
		}
		return u.String(), true
	case "plugin":
		if !strings.EqualFold(u.Host, "plugin.video.youtube") {
			return "", false
		}
		q := u.Query()
		id := q.Get("video_id")
		if id == "" {
			id = q.Get("videoid")
		}
		if !youtubeID(id) {
			return "", false
		}
		return "https://www.youtube.com/watch?v=" + id, true
	default:
		return "", false
	}
}

// youtubeID reports whether id looks like a YouTube video ID.
func youtubeID(id string) bool {
	if len(id) < 6 || len(id) > 20 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// showStatuses maps the statuses Kodi (TMDb's wording) and Jellyfin report
// onto showstatus values.
//
//nolint:gochecknoglobals // Static mapping table.
var showStatuses = map[string]tags.TagValue{
	"continuing":       tags.TagShowStatusContinuing,
	"returning series": tags.TagShowStatusContinuing,
	"returning":        tags.TagShowStatusContinuing,
	"ended":            tags.TagShowStatusEnded,
	"cancelled":        tags.TagShowStatusCancelled,
	"canceled":         tags.TagShowStatusCancelled,
	"in production":    tags.TagShowStatusUpcoming,
	"planned":          tags.TagShowStatusUpcoming,
	"pilot":            tags.TagShowStatusUpcoming,
	"unreleased":       tags.TagShowStatusUpcoming,
	"upcoming":         tags.TagShowStatusUpcoming,
}

// ShowStatus adds whether a show is still being made.
func (b *Builder) ShowStatus(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if value, ok := showStatuses[strings.ToLower(raw)]; ok {
		b.Title(tags.TagTypeShowStatus, value)
		return
	}
	b.Note(tags.TagTypeShowStatus, raw)
}

// albumTypeAliases are other spellings of MusicBrainz's release group types.
//
//nolint:gochecknoglobals // Static mapping table.
var albumTypeAliases = map[string]tags.TagValue{
	"spoken word":     tags.TagAlbumTypeSpokenWord,
	"audio drama":     tags.TagAlbumTypeAudioDrama,
	"audiodrama":      tags.TagAlbumTypeAudioDrama,
	"dj mix":          tags.TagAlbumTypeDJMix,
	"djmix":           tags.TagAlbumTypeDJMix,
	"field recording": tags.TagAlbumTypeFieldRecording,
	"mixtape/street":  tags.TagAlbumTypeMixtape,
	"street":          tags.TagAlbumTypeMixtape,
}

// AlbumTypes adds an album's release group types. Each raw value may hold
// several, as MusicBrainz tags write them: "album; compilation",
// "Album/Live".
func (b *Builder) AlbumTypes(raws ...string) {
	for _, raw := range raws {
		if v, ok := albumTypeAliases[strings.ToLower(strings.TrimSpace(raw))]; ok {
			b.Title(tags.TagTypeAlbumType, v)
			continue
		}
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == '/' || r == ',' }) {
			key := strings.ToLower(strings.TrimSpace(part))
			if key == "" {
				continue
			}
			value, ok := albumTypeAliases[key]
			if !ok {
				value = tags.TagValue(key)
			}
			if tags.IsCanonicalValue(tags.TagTypeAlbumType, value) {
				b.Title(tags.TagTypeAlbumType, value)
			} else {
				b.Note(tags.TagTypeAlbumType, part)
			}
		}
	}
}

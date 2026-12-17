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

package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

const (
	// metadataBatch is how many items one full metadata request asks for.
	metadataBatch = 100
	// imageTimeout bounds one artwork download.
	imageTimeout = 60 * time.Second
)

// ErrImageNotFound is returned for artwork the server does not have, and
// for a reference that is not a Plex image path.
var ErrImageNotFound = errors.New("plex image not found")

// imageKinds are the image types an image reference may name.
//
//nolint:gochecknoglobals // A fixed set.
var imageKinds = map[string]struct{}{
	"thumb": {}, "art": {}, "banner": {}, "clearLogo": {}, "squareArt": {},
}

// Tag is one entry of a Plex tag list, such as a genre or a person.
type Tag struct {
	Tag string `json:"tag"`
}

// Stream is one stream of a media file.
//
//nolint:tagliatelle // Plex's JSON names these fields.
type Stream struct {
	Codec                string   `json:"codec"`
	Profile              string   `json:"profile"`
	AudioChannelLayout   string   `json:"audioChannelLayout"`
	LanguageCode         string   `json:"languageCode"`
	LanguageTag          string   `json:"languageTag"`
	ColorTrc             string   `json:"colorTrc"`
	DisplayTitle         string   `json:"displayTitle"`
	ExtendedDisplayTitle string   `json:"extendedDisplayTitle"`
	StreamType           FlexInt  `json:"streamType"`
	Channels             FlexInt  `json:"channels"`
	Width                FlexInt  `json:"width"`
	Height               FlexInt  `json:"height"`
	DOVIBLCompatID       FlexInt  `json:"DOVIBLCompatID"`
	DOVIPresent          FlexBool `json:"DOVIPresent"`
}

// Plex stream types.
const (
	StreamVideo    = 1
	StreamAudio    = 2
	StreamSubtitle = 3
)

// Part is one file of a media version.
//
//nolint:tagliatelle // Plex's JSON names these fields.
type Part struct {
	Stream []Stream `json:"Stream"`
}

// Media is one version of an item, such as a 4K and a 1080p copy.
//
//nolint:tagliatelle // Plex's JSON names these fields.
type Media struct {
	Part          []Part  `json:"Part"`
	Width         FlexInt `json:"width"`
	Height        FlexInt `json:"height"`
	AudioChannels FlexInt `json:"audioChannels"`
}

// Image is one entry of an item's image list, such as its clear logo.
type Image struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// LibraryItem is the part of a Plex item a library read uses. Viewing state
// is left out, so watching an item does not change what is stored.
//
//nolint:tagliatelle // Plex's JSON names these fields.
type LibraryItem struct {
	RatingKey             string `json:"ratingKey"`
	Type                  string `json:"type"`
	Title                 string `json:"title"`
	ParentTitle           string `json:"parentTitle"`
	GrandparentTitle      string `json:"grandparentTitle"`
	OriginalTitle         string `json:"originalTitle"`
	ParentRatingKey       string `json:"parentRatingKey"`
	GrandparentRatingKey  string `json:"grandparentRatingKey"`
	Summary               string `json:"summary"`
	Tagline               string `json:"tagline"`
	ContentRating         string `json:"contentRating"`
	EditionTitle          string `json:"editionTitle"`
	Studio                string `json:"studio"`
	OriginallyAvailableAt string `json:"originallyAvailableAt"`
	RatingImage           string `json:"ratingImage"`
	AudienceRatingImage   string `json:"audienceRatingImage"`
	Thumb                 string `json:"thumb"`
	Art                   string `json:"art"`
	Banner                string `json:"banner"`
	ParentThumb           string `json:"parentThumb"`
	GrandparentThumb      string `json:"grandparentThumb"`
	GrandparentArt        string `json:"grandparentArt"`
	Genre                 []Tag  `json:"Genre"`
	Director              []Tag  `json:"Director"`
	Writer                []Tag  `json:"Writer"`
	Role                  []Tag  `json:"Role"`
	Country               []Tag  `json:"Country"`
	Mood                  []Tag  `json:"Mood"`
	Style                 []Tag  `json:"Style"`
	Collection            []Tag  `json:"Collection"`
	Producer              []Tag  `json:"Producer"`
	// Format and Subformat are an album's release group types: Album, EP or
	// Single, then Compilation, Live, Soundtrack and the like.
	Format    []Tag  `json:"Format"`
	Subformat []Tag  `json:"Subformat"`
	Network   string `json:"network"`
	// GUID and Ratings are not read, but decoding needs them: Plex sends
	// "guid" beside "Guid" and "Rating" beside "rating", and without an
	// exact match Go's case-insensitive key matching would decode one into
	// the other's field and fail. Ratings repeats rating, audienceRating and
	// their images per source.
	GUID           string          `json:"guid"`
	Ratings        json.RawMessage `json:"Rating"`
	GUIDs          []GUID          `json:"Guid"`
	Media          []Media         `json:"Media"`
	Image          []Image         `json:"Image"`
	Rating         FlexFloat       `json:"rating"`
	AudienceRating FlexFloat       `json:"audienceRating"`
	Year           FlexInt         `json:"year"`
	Duration       FlexInt         `json:"duration"`
	// Index and ParentIndex number a track and its disc, or an episode and
	// its season.
	Index       FlexInt `json:"index"`
	ParentIndex FlexInt `json:"parentIndex"`
}

// ImageURL returns the path of the item's image of one type from its image
// list, or "".
func (it *LibraryItem) ImageURL(imageType string) string {
	for _, img := range it.Image {
		if strings.EqualFold(img.Type, imageType) {
			return img.URL
		}
	}
	return ""
}

// LibraryMovies lists every movie with what describes it.
func (c *Client) LibraryMovies(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindMovie, true)
}

// LibraryShows lists every show with what describes it.
func (c *Client) LibraryShows(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindShow, true)
}

// LibraryEpisodes lists every episode with what describes it.
func (c *Client) LibraryEpisodes(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindEpisode, true)
}

// LibraryArtists lists every artist but the compilation placeholders.
func (c *Client) LibraryArtists(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindArtist, true)
}

// LibraryAlbums lists every album with what describes it.
func (c *Client) LibraryAlbums(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindAlbum, true)
}

// LibraryTracks lists every track as the section listing gives it. Tracks
// are too many to read in full, and an album holds their genres and moods.
func (c *Client) LibraryTracks(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindTrack, false)
}

// library lists every item of a kind across the matching sections. With
// full set it reads each item's full metadata as well: a listing shortens
// tag lists and leaves out streams and the image list.
func (c *Client) library(ctx context.Context, kind *mediaKind, full bool) ([]LibraryItem, error) {
	sections, err := c.Sections(ctx)
	if err != nil {
		return nil, err
	}
	var items []LibraryItem
	for _, s := range sectionsOfType(sections, kind.sectionType) {
		if !validKey(s.Key) {
			continue
		}
		query := url.Values{}
		query.Set("type", strconv.Itoa(kind.plexType))
		query.Set("includeGuids", "1")
		err := pagedList(ctx, c, "/library/sections/"+s.Key+"/all", query,
			func(it *LibraryItem) string { return it.RatingKey },
			func(page []LibraryItem) error {
				for i := range page {
					if keepItem(kind, &page[i]) {
						items = append(items, page[i])
					}
				}
				return nil
			})
		if err != nil {
			return nil, fmt.Errorf("failed to list plex %ss in section %q: %w", kind.typeName, s.Title, err)
		}
	}
	if !full {
		return items, nil
	}
	return c.fullMetadata(ctx, kind, items)
}

func keepItem(kind *mediaKind, it *LibraryItem) bool {
	if !validKey(it.RatingKey) || strings.TrimSpace(it.Title) == "" {
		return false
	}
	return kind.plexType != plexTypeArtist || !isCompilationArtist(it.Title)
}

// fullMetadata reads the full metadata of listed items in batches. An item
// removed since it was listed is left out.
func (c *Client) fullMetadata(ctx context.Context, kind *mediaKind, listed []LibraryItem) ([]LibraryItem, error) {
	out := make([]LibraryItem, 0, len(listed))
	query := url.Values{}
	query.Set("includeGuids", "1")
	query.Set("skipRefresh", "1")
	for start := 0; start < len(listed); start += metadataBatch {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("plex listing cancelled: %w", err)
		}
		batch := listed[start:min(start+metadataBatch, len(listed))]
		keys := make([]string, len(batch))
		wanted := make(map[string]struct{}, len(batch))
		for i := range batch {
			keys[i] = batch[i].RatingKey
			wanted[batch[i].RatingKey] = struct{}{}
		}
		var resp listPage[LibraryItem]
		err := c.serverRequest(ctx, http.MethodGet, "/library/metadata/"+strings.Join(keys, ","), query, nil, &resp)
		switch {
		case errors.Is(err, ErrNotFound):
			continue
		case err != nil:
			return nil, fmt.Errorf("failed to read plex %s metadata: %w", kind.typeName, err)
		}
		for i := range resp.MediaContainer.Metadata {
			it := &resp.MediaContainer.Metadata[i]
			if _, ok := wanted[it.RatingKey]; !ok || !keepItem(kind, it) {
				continue
			}
			delete(wanted, it.RatingKey)
			out = append(out, *it)
		}
	}
	return out, nil
}

// parseImageRef checks that an image reference is a server image path,
// /library/metadata/<key>/<type>/<version>, so a value from the server
// cannot point a request anywhere else.
func parseImageRef(ref string) (imageType string, ok bool) {
	rest, found := strings.CutPrefix(ref, "/library/metadata/")
	if !found {
		return "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || !validKey(parts[0]) || !validKey(parts[2]) {
		return "", false
	}
	if _, known := imageKinds[parts[1]]; !known {
		return "", false
	}
	return parts[1], true
}

// IsImageRef reports whether ref is a server image path DownloadImage
// accepts.
func IsImageRef(ref string) bool {
	_, ok := parseImageRef(ref)
	return ok
}

// DownloadImage writes the image a server image path names to w, reading at
// most limit bytes. A maxSize above 0 has the server scale the image to fit
// in a maxSize square; it never scales up. Logos stay PNG to keep their
// transparency. It returns the first bytes and the size written. Art the
// server does not have, or a reference that is not an image path, is
// ErrImageNotFound; a server that cannot be reached or refuses the token
// wraps ErrScannerSourceUnreachable. The token goes in a header, never the
// URL.
func (c *Client) DownloadImage(
	ctx context.Context, ref string, maxSize int, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	imageType, ok := parseImageRef(ref)
	if !ok {
		return nil, 0, ErrImageNotFound
	}
	rawURL := c.serverURL + ref
	if maxSize > 0 {
		query := url.Values{}
		query.Set("url", ref)
		query.Set("width", strconv.Itoa(maxSize))
		query.Set("height", strconv.Itoa(maxSize))
		query.Set("minSize", "0")
		query.Set("upscale", "0")
		if imageType == "clearLogo" {
			query.Set("format", "png")
		}
		rawURL = c.serverURL + "/photo/:/transcode?" + query.Encode()
	}
	reqCtx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("plex image request: %w", stripURL(err))
	}
	for k, v := range plexHeaders(c.clientID, c.ServerToken()) {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/*;q=0.8")
	resp, err := c.http.Do(req) //nolint:gosec // G704: the URL is the configured Plex server
	if err != nil {
		return nil, 0, fmt.Errorf("%w: plex image: %w", platforms.ErrScannerSourceUnreachable, stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, 0, ErrImageNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden,
		resp.StatusCode >= http.StatusInternalServerError:
		return nil, 0, fmt.Errorf("%w: plex image: HTTP %d",
			platforms.ErrScannerSourceUnreachable, resp.StatusCode)
	case resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices:
		return nil, 0, fmt.Errorf("plex image: HTTP %d", resp.StatusCode)
	}
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("plex image: read reply: %w", err)
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("plex image: write: %w", writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("plex image: read reply: %w", err)
	}
	if n > limit {
		return nil, 0, fmt.Errorf("plex image: reply larger than %d bytes", limit)
	}
	return head, n, nil
}

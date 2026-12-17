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

package jellyfin

import (
	"context"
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
	// imageTimeout bounds one artwork download.
	imageTimeout = 60 * time.Second
	// imageQuality is the encoder quality a scaled image is asked for.
	// Jellyfin's default is 100, which makes WebP lossless and about four
	// times the size.
	imageQuality = 90
)

// libraryFields are the optional fields a library read asks for on top of
// itemFields, enough to describe an item.
const libraryFields = itemFields +
	",Genres,Overview,People,ProductionLocations,Studios,Taglines,PremiereDate,OfficialRating" +
	",OriginalTitle,RemoteTrailers"

// ErrImageNotFound is returned for artwork the server does not have.
var ErrImageNotFound = errors.New("jellyfin image not found")

// imageTypes are the Jellyfin image types an art reference may name.
var imageTypes = map[string]struct{}{
	"Primary": {}, "Art": {}, "Backdrop": {}, "Banner": {}, "Logo": {}, "Thumb": {},
	"Disc": {}, "Box": {}, "BoxRear": {}, "Screenshot": {}, "Menu": {},
}

// NameID is a Jellyfin NameGuidPair.
//
//nolint:tagliatelle // Jellyfin's API uses PascalCase JSON fields.
type NameID struct {
	Name string `json:"Name"`
	ID   string `json:"Id"`
}

// Person is a credited person: an actor, director, writer and so on.
//
//nolint:tagliatelle // Jellyfin's API uses PascalCase JSON fields.
type Person struct {
	Name string `json:"Name"`
	Type string `json:"Type"`
}

// MediaStream is one stream of an item's file.
//
//nolint:tagliatelle // Jellyfin's API uses PascalCase JSON fields.
type MediaStream struct {
	Type           string `json:"Type"`
	Codec          string `json:"Codec"`
	Profile        string `json:"Profile"`
	ChannelLayout  string `json:"ChannelLayout"`
	Language       string `json:"Language"`
	VideoRangeType string `json:"VideoRangeType"`
	Channels       int    `json:"Channels"`
	Width          int    `json:"Width"`
	Height         int    `json:"Height"`
}

// LibraryItem is the part of a Jellyfin BaseItemDto a library read uses.
//
//nolint:tagliatelle // Jellyfin's API uses PascalCase JSON fields.
type LibraryItem struct {
	ImageTags             map[string]string `json:"ImageTags"`
	ProviderIDs           map[string]string `json:"ProviderIds"`
	CommunityRating       *float64          `json:"CommunityRating"`
	CriticRating          *float64          `json:"CriticRating"`
	IndexNumber           *int              `json:"IndexNumber"`
	ParentIndexNumber     *int              `json:"ParentIndexNumber"`
	ParentBackdropItemID  string            `json:"ParentBackdropItemId"`
	SeriesPrimaryImageTag string            `json:"SeriesPrimaryImageTag"`
	ID                    string            `json:"Id"`
	Name                  string            `json:"Name"`
	OriginalTitle         string            `json:"OriginalTitle"`
	// Status is a series' status: Continuing, Ended or Unreleased.
	Status                  string          `json:"Status"`
	Type                    string          `json:"Type"`
	Overview                string          `json:"Overview"`
	PremiereDate            string          `json:"PremiereDate"`
	OfficialRating          string          `json:"OfficialRating"`
	Album                   string          `json:"Album"`
	AlbumID                 string          `json:"AlbumId"`
	AlbumPrimaryImageTag    string          `json:"AlbumPrimaryImageTag"`
	SeriesID                string          `json:"SeriesId"`
	ParentArtImageTag       string          `json:"ParentArtImageTag"`
	ParentLogoItemID        string          `json:"ParentLogoItemId"`
	ParentLogoImageTag      string          `json:"ParentLogoImageTag"`
	ParentArtItemID         string          `json:"ParentArtItemId"`
	ParentThumbItemID       string          `json:"ParentThumbItemId"`
	ParentThumbImageTag     string          `json:"ParentThumbImageTag"`
	BackdropImageTags       []string        `json:"BackdropImageTags"`
	ParentBackdropImageTags []string        `json:"ParentBackdropImageTags"`
	Genres                  []string        `json:"Genres"`
	Taglines                []string        `json:"Taglines"`
	ProductionLocations     []string        `json:"ProductionLocations"`
	Artists                 []string        `json:"Artists"`
	AlbumArtists            []NameID        `json:"AlbumArtists"`
	Studios                 []NameID        `json:"Studios"`
	People                  []Person        `json:"People"`
	MediaStreams            []MediaStream   `json:"MediaStreams"`
	RemoteTrailers          []RemoteTrailer `json:"RemoteTrailers"`
	RunTimeTicks            int64           `json:"RunTimeTicks"`
	ProductionYear          int             `json:"ProductionYear"`
}

type libraryPage struct {
	Items            []LibraryItem `json:"Items"`            //nolint:tagliatelle // Jellyfin's API
	TotalRecordCount int           `json:"TotalRecordCount"` //nolint:tagliatelle // Jellyfin's API
}

// RemoteTrailer is a trailer on another site, such as YouTube.
//
//nolint:tagliatelle // Jellyfin's API uses PascalCase JSON fields.
type RemoteTrailer struct {
	URL  string `json:"Url"`
	Name string `json:"Name"`
}

// LibraryCollections maps each TMDb collection ID a collection in the
// library carries to the collection's name. A film names its TMDb
// collection only by ID.
func (c *HTTPClient) LibraryCollections(ctx context.Context) (map[string]string, error) {
	q := url.Values{}
	q.Set("Recursive", "true")
	q.Set("IncludeItemTypes", "BoxSet")
	q.Set("Fields", "ProviderIds")
	q.Set("EnableUserData", "false")
	q.Set("EnableImages", "false")
	out := make(map[string]string)
	for start := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("jellyfin query cancelled: %w", err)
		}
		page := cloneValues(q)
		page.Set("StartIndex", strconv.Itoa(start))
		page.Set("Limit", strconv.Itoa(pageSize))
		userID, err := c.CurrentUserID(ctx)
		if err != nil {
			return nil, err
		}
		page.Set("userId", userID)
		var got libraryPage
		if err := c.do(ctx, http.MethodGet, "/Items", page, nil, &got); err != nil {
			return nil, fmt.Errorf("failed to list jellyfin collections: %w", err)
		}
		for i := range got.Items {
			item := &got.Items[i]
			for k, v := range item.ProviderIDs {
				if strings.EqualFold(k, "Tmdb") && strings.TrimSpace(v) != "" && strings.TrimSpace(item.Name) != "" {
					out[strings.TrimSpace(v)] = item.Name
				}
			}
		}
		start += len(got.Items)
		if len(got.Items) == 0 || start >= got.TotalRecordCount {
			return out, nil
		}
	}
}

// ServerURL is the server's base URL. It never holds the access token.
func (c *HTTPClient) ServerURL() string { return c.base.String() }

// LibraryMovies lists every movie with what describes it.
func (c *HTTPClient) LibraryMovies(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindMovie)
}

// LibraryShows lists every series with what describes it.
func (c *HTTPClient) LibraryShows(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindShow)
}

// LibraryEpisodes lists every episode that has a file.
func (c *HTTPClient) LibraryEpisodes(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindEpisode)
}

// LibrarySongs lists every song.
func (c *HTTPClient) LibrarySongs(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindSong)
}

// LibraryAlbums lists every album.
func (c *HTTPClient) LibraryAlbums(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindAlbum)
}

// LibraryArtists lists every album artist the index lists.
func (c *HTTPClient) LibraryArtists(ctx context.Context) ([]LibraryItem, error) {
	return c.library(ctx, kindArtist)
}

// library pages through every item of a kind, as the index lists them, with
// one image of each type and no per-user data.
func (c *HTTPClient) library(ctx context.Context, kind *mediaKind) ([]LibraryItem, error) {
	q := kindQuery(kind)
	fields := libraryFields
	if kind == kindMovie || kind == kindEpisode {
		fields += ",MediaStreams"
	}
	q.Set("Fields", fields)
	q.Set("EnableUserData", "false")
	q.Set("EnableImages", "true")
	q.Set("ImageTypeLimit", "1")
	path := "/Items"
	if kind == kindArtist {
		path = "/Artists/AlbumArtists"
	}
	var items []LibraryItem
	for start := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("jellyfin query cancelled: %w", err)
		}
		page := cloneValues(q)
		page.Set("StartIndex", strconv.Itoa(start))
		page.Set("Limit", strconv.Itoa(pageSize))
		userID, err := c.CurrentUserID(ctx)
		if err != nil {
			return nil, err
		}
		page.Set("userId", userID)
		var got libraryPage
		if err := c.do(ctx, http.MethodGet, path, page, nil, &got); err != nil {
			return nil, fmt.Errorf("failed to list jellyfin %ss: %w", kind.label, err)
		}
		for i := range got.Items {
			item := &got.Items[i]
			if validItemID(item.ID) && kindAccepts(kind, &Item{Name: item.Name}) {
				items = append(items, *item)
			}
		}
		start += len(got.Items)
		if len(got.Items) == 0 || start >= got.TotalRecordCount {
			return items, nil
		}
	}
}

// ImageRef is the art reference DownloadImage takes for one image of an
// item: its ID, image type, index and tag. The tag changes when the image
// does, so a changed image is a new reference. It is "" when any part is
// missing.
func ImageRef(itemID, imageType string, index int, tag string) string {
	if itemID == "" || tag == "" || index < 0 {
		return ""
	}
	return itemID + "/" + imageType + "/" + strconv.Itoa(index) + "/" + tag
}

// parseImageRef checks an ImageRef and splits it into the image's path
// under the server and its tag.
func parseImageRef(ref string) (imagePath, tag string, ok bool) {
	parts := strings.Split(ref, "/")
	if len(parts) != 4 || !validItemID(parts[0]) {
		return "", "", false
	}
	if _, known := imageTypes[parts[1]]; !known {
		return "", "", false
	}
	if n, err := strconv.Atoi(parts[2]); err != nil || n < 0 || n > 99 || strconv.Itoa(n) != parts[2] {
		return "", "", false
	}
	if parts[3] == "" || len(parts[3]) > 64 || strings.ContainsFunc(parts[3], func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-'
	}) {
		return "", "", false
	}
	return "/Items/" + parts[0] + "/Images/" + parts[1] + "/" + parts[2], parts[3], true
}

// DownloadImage writes the image an ImageRef names to w, reading at most
// limit bytes. A maxSize above 0 has Jellyfin scale the image to fit in a
// maxSize square; it never scales up. It returns the first bytes and the
// size written. Art the
// server does not have, or a reference that is not an ImageRef, is
// ErrImageNotFound; a server that cannot be reached or refuses the token
// wraps ErrScannerSourceUnreachable.
func (c *HTTPClient) DownloadImage(
	ctx context.Context, ref string, maxSize int, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	imagePath, tag, ok := parseImageRef(ref)
	if !ok {
		return nil, 0, ErrImageNotFound
	}
	u := *c.base
	u.Path = c.base.Path + imagePath
	u.RawPath = ""
	query := url.Values{"tag": {tag}}
	if maxSize > 0 {
		query.Set("maxWidth", strconv.Itoa(maxSize))
		query.Set("maxHeight", strconv.Itoa(maxSize))
		query.Set("quality", strconv.Itoa(imageQuality))
	}
	u.RawQuery = query.Encode()
	reqCtx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("jellyfin image request: %w", err)
	}
	req.Header.Set("Accept", "image/webp,image/jpeg,image/png,image/*;q=0.8")
	req.Header.Set("Authorization", authorizationHeader(c.deviceID, c.token))
	resp, err := c.http.Do(req) //nolint:gosec // G704: URL from user config, the client's purpose
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, 0, fmt.Errorf("%w: jellyfin image: %w", platforms.ErrScannerSourceUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, 0, ErrImageNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden,
		resp.StatusCode >= http.StatusInternalServerError:
		return nil, 0, fmt.Errorf("%w: jellyfin image: HTTP %d",
			platforms.ErrScannerSourceUnreachable, resp.StatusCode)
	case resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices:
		return nil, 0, fmt.Errorf("jellyfin image: HTTP %d", resp.StatusCode)
	}
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("jellyfin image: read reply: %w", err)
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("jellyfin image: write: %w", writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("jellyfin image: read reply: %w", err)
	}
	if n > limit {
		return nil, 0, fmt.Errorf("jellyfin image: reply larger than %d bytes", limit)
	}
	return head, n, nil
}

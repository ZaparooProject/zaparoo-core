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

package kodi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// libraryPageSize is how many items one library request asks for. Detail
// fields make each item large, so a big library is read in pages.
const libraryPageSize = 500

// imageTimeout bounds one artwork download.
const imageTimeout = 60 * time.Second

// ErrImageNotFound is artwork Kodi no longer has.
var ErrImageNotFound = errors.New("kodi: image not found")

// NewLibraryClient returns the client a launcher's settings name, for reading
// the library's metadata.
func NewLibraryClient(cfg *config.Instance, launcherID string, groups []string) *Client {
	c, ok := NewClientWithLauncherID(cfg, launcherID, groups).(*Client)
	if !ok {
		return nil
	}
	return c
}

// ServerURL is the server's address without the JSON-RPC path or any login,
// safe to log and to key stored files by.
func (c *Client) ServerURL() string {
	return strings.TrimSuffix(redactURL(c.url), "/jsonrpc")
}

// redactURL drops the login, query and fragment from an address.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "invalid URL"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// stripURL drops the request URL a transport error carries, which can hold
// a login. It keeps a network or context cause; any other cause, such as a
// redirect's unparsable Location, can quote a URL and is dropped.
func stripURL(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	var netErr net.Error
	if errors.As(urlErr.Err, &netErr) ||
		errors.Is(urlErr.Err, context.Canceled) || errors.Is(urlErr.Err, context.DeadlineExceeded) {
		return fmt.Errorf("%s request: %w", urlErr.Op, urlErr.Err)
	}
	return fmt.Errorf("%s request failed", urlErr.Op)
}

// StringList is a Kodi field sent as a list in current versions and as one
// " / "-joined string in older ones.
type StringList []string

// UnmarshalJSON accepts a list, a string or null.
func (l *StringList) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*l = nil
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("kodi: string list: %w", err)
		}
		*l = nil
		for _, part := range strings.Split(s, " / ") {
			if part = strings.TrimSpace(part); part != "" {
				*l = append(*l, part)
			}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("kodi: string list: %w", err)
	}
	*l = list
	return nil
}

// CastMember is one billed actor. Kodi also sends the role and a photo,
// which are not read.
type CastMember struct {
	Name  string `json:"name"`
	Order int    `json:"order"`
}

// Rating is one rating source's score, out of 10.
type Rating struct {
	Rating  float64 `json:"rating"`
	Votes   int     `json:"votes"`
	Default bool    `json:"default"`
}

// VideoStream is a file's picture stream.
type VideoStream struct {
	Codec   string `json:"codec"`
	HDRType string `json:"hdrtype"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

// AudioStream is one of a file's sound tracks.
type AudioStream struct {
	Codec    string `json:"codec"`
	Language string `json:"language"`
	Channels int    `json:"channels"`
}

// SubtitleStream is one of a file's subtitle tracks.
type SubtitleStream struct {
	Language string `json:"language"`
}

// StreamDetails are the streams Kodi read from a file.
type StreamDetails struct {
	Video    []VideoStream    `json:"video"`
	Audio    []AudioStream    `json:"audio"`
	Subtitle []SubtitleStream `json:"subtitle"`
}

// MovieDetails is a library movie with the fields a scrape reads.
type MovieDetails struct {
	Art           map[string]string `json:"art"`
	UniqueIDs     map[string]string `json:"uniqueid"`
	Ratings       map[string]Rating `json:"ratings"`
	Title         string            `json:"title"`
	OriginalTitle string            `json:"originaltitle"`
	Set           string            `json:"set"`
	Trailer       string            `json:"trailer"`
	Plot          string            `json:"plot"`
	Tagline       string            `json:"tagline"`
	Premiered     string            `json:"premiered"`
	MPAA          string            `json:"mpaa"`
	Genre         StringList        `json:"genre"`
	Director      StringList        `json:"director"`
	Writer        StringList        `json:"writer"`
	Studio        StringList        `json:"studio"`
	Country       StringList        `json:"country"`
	Cast          []CastMember      `json:"cast"`
	StreamDetails StreamDetails     `json:"streamdetails"`
	Rating        float64           `json:"rating"`
	Runtime       int               `json:"runtime"`
	Year          int               `json:"year"`
	ID            int               `json:"movieid"`
}

// TVShowDetails is a library show with the fields a scrape reads.
type TVShowDetails struct {
	Art       map[string]string `json:"art"`
	UniqueIDs map[string]string `json:"uniqueid"`
	Ratings   map[string]Rating `json:"ratings"`
	Title     string            `json:"title"`
	// OriginalTitle is sent by every version; Status and Trailer only by
	// JSON-RPC 14 (Kodi 22) and later.
	OriginalTitle string       `json:"originaltitle"`
	Status        string       `json:"status"`
	Trailer       string       `json:"trailer"`
	Plot          string       `json:"plot"`
	Premiered     string       `json:"premiered"`
	MPAA          string       `json:"mpaa"`
	Genre         StringList   `json:"genre"`
	Studio        StringList   `json:"studio"`
	Cast          []CastMember `json:"cast"`
	Rating        float64      `json:"rating"`
	Runtime       int          `json:"runtime"`
	Year          int          `json:"year"`
	ID            int          `json:"tvshowid"`
}

// EpisodeDetails is a library episode with the fields a scrape reads.
type EpisodeDetails struct {
	Art           map[string]string `json:"art"`
	UniqueIDs     map[string]string `json:"uniqueid"`
	Ratings       map[string]Rating `json:"ratings"`
	Title         string            `json:"title"`
	Plot          string            `json:"plot"`
	FirstAired    string            `json:"firstaired"`
	ShowTitle     string            `json:"showtitle"`
	Writer        StringList        `json:"writer"`
	Director      StringList        `json:"director"`
	Cast          []CastMember      `json:"cast"`
	StreamDetails StreamDetails     `json:"streamdetails"`
	Rating        float64           `json:"rating"`
	Runtime       int               `json:"runtime"`
	Season        int               `json:"season"`
	Episode       int               `json:"episode"`
	TVShowID      int               `json:"tvshowid"`
	ID            int               `json:"episodeid"`
}

// SongDetails is a library song with the fields a scrape reads.
type SongDetails struct {
	Art                map[string]string `json:"art"`
	Title              string            `json:"title"`
	Album              string            `json:"album"`
	DisplayComposer    string            `json:"displaycomposer"`
	MusicBrainzTrackID string            `json:"musicbrainztrackid"`
	Artist             StringList        `json:"artist"`
	AlbumArtist        StringList        `json:"albumartist"`
	Genre              StringList        `json:"genre"`
	Mood               StringList        `json:"mood"`
	Year               int               `json:"year"`
	Duration           int               `json:"duration"`
	AlbumID            int               `json:"albumid"`
	ID                 int               `json:"songid"`
	Track              int               `json:"track"`
	Disc               int               `json:"disc"`
}

// AlbumDetails is a library album with the fields a scrape reads.
type AlbumDetails struct {
	Art                map[string]string `json:"art"`
	Title              string            `json:"title"`
	Description        string            `json:"description"`
	AlbumLabel         string            `json:"albumlabel"`
	MusicBrainzAlbumID string            `json:"musicbrainzalbumid"`
	ReleaseType        string            `json:"releasetype"`
	// Type is the album's MusicBrainz release group types as its files tag
	// them, such as "album; compilation".
	Type        string     `json:"type"`
	Artist      StringList `json:"artist"`
	Genre       StringList `json:"genre"`
	Theme       StringList `json:"theme"`
	Mood        StringList `json:"mood"`
	Style       StringList `json:"style"`
	Rating      float64    `json:"rating"`
	Year        int        `json:"year"`
	ID          int        `json:"albumid"`
	Compilation bool       `json:"compilation"`
}

// ArtistDetails is a library artist with the fields a scrape reads.
type ArtistDetails struct {
	Art                 map[string]string `json:"art"`
	Artist              string            `json:"artist"`
	Description         string            `json:"description"`
	Born                string            `json:"born"`
	Formed              string            `json:"formed"`
	Genre               StringList        `json:"genre"`
	Style               StringList        `json:"style"`
	Mood                StringList        `json:"mood"`
	MusicBrainzArtistID StringList        `json:"musicbrainzartistid"`
	ID                  int               `json:"artistid"`
}

// Library fields asked for, per item kind.
var (
	movieFields = []string{
		"title", "plot", "tagline", "runtime", "year", "premiered", "genre", "director", "writer",
		"cast", "studio", "country", "mpaa", "rating", "ratings", "uniqueid", "art", "streamdetails",
		"originaltitle", "set", "trailer",
	}
	tvShowFields = []string{
		"title", "plot", "genre", "studio", "mpaa", "rating", "ratings", "year", "premiered", "cast",
		"art", "uniqueid", "runtime", "originaltitle",
	}
	// tvShowFieldsV14 are the show fields JSON-RPC 14 (Kodi 22) added. An
	// older server refuses a request that names them.
	tvShowFieldsV14 = []string{"status", "trailer"}
	episodeFields   = []string{
		"title", "plot", "rating", "ratings", "writer", "director", "firstaired", "runtime", "season",
		"episode", "showtitle", "cast", "streamdetails", "tvshowid", "uniqueid", "art",
	}
	songFields = []string{
		"title", "artist", "albumartist", "genre", "year", "album", "duration", "mood",
		"musicbrainztrackid", "art", "displaycomposer", "albumid", "track", "disc",
	}
	albumFields = []string{
		"title", "description", "artist", "genre", "theme", "mood", "style", "albumlabel", "rating",
		"year", "musicbrainzalbumid", "art", "releasetype", "type", "compilation",
	}
	artistFields = []string{
		"description", "genre", "style", "mood", "musicbrainzartistid", "art", "born", "formed",
	}
)

// listLimits is a page of a library list.
type listLimits struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// listParams are a library list request's parameters.
type listParams struct {
	Properties []string   `json:"properties"`
	Limits     listLimits `json:"limits"`
}

// libraryPage reads every page of one library list. key names the list in
// the reply.
func libraryPage[T any](ctx context.Context, c *Client, method APIMethod, fields []string, key string) ([]T, error) {
	var all []T
	for start := 0; ; {
		raw, err := c.APIRequest(ctx, method, listParams{
			Properties: fields,
			Limits:     listLimits{Start: start, End: start + libraryPageSize},
		})
		if err != nil {
			return nil, err
		}
		var reply map[string]json.RawMessage
		if err := json.Unmarshal(raw, &reply); err != nil {
			return nil, fmt.Errorf("kodi: read %s reply: %w", method, err)
		}
		var page []T
		if items, ok := reply[key]; ok {
			if err := json.Unmarshal(items, &page); err != nil {
				return nil, fmt.Errorf("kodi: read %s reply: %w", method, err)
			}
		}
		var limits struct {
			Total int `json:"total"`
		}
		if l, ok := reply["limits"]; ok {
			if err := json.Unmarshal(l, &limits); err != nil {
				return nil, fmt.Errorf("kodi: read %s limits: %w", method, err)
			}
		}
		all = append(all, page...)
		start += len(page)
		if len(page) == 0 || start >= limits.Total {
			return all, nil
		}
	}
}

// LibraryMovies lists every library movie with its details.
func (c *Client) LibraryMovies(ctx context.Context) ([]MovieDetails, error) {
	return libraryPage[MovieDetails](ctx, c, APIMethodVideoLibraryGetMovies, movieFields, "movies")
}

// LibraryTVShows lists every library show with its details. The fields
// JSON-RPC 14 added are asked for only when the server speaks it. A failed
// version check fails the listing, since shows listed without those fields
// would lose them.
func (c *Client) LibraryTVShows(ctx context.Context) ([]TVShowDetails, error) {
	major, err := c.apiMajorVersion(ctx)
	if err != nil {
		return nil, err
	}
	fields := tvShowFields
	if major >= 14 {
		fields = append(slices.Clone(tvShowFields), tvShowFieldsV14...)
	}
	return libraryPage[TVShowDetails](ctx, c, APIMethodVideoLibraryGetTVShows, fields, "tvshows")
}

// versionReply is JSONRPC.Version's reply.
type versionReply struct {
	Version apiVersion `json:"version"`
}

// apiVersion is a JSON-RPC version.
type apiVersion struct {
	Major int `json:"major"`
}

// apiMajorVersion asks the server for its JSON-RPC major version.
func (c *Client) apiMajorVersion(ctx context.Context) (int, error) {
	raw, err := c.APIRequest(ctx, APIMethodJSONRPCVersion, nil)
	if err != nil {
		return 0, err
	}
	var reply versionReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return 0, fmt.Errorf("kodi: read %s reply: %w", APIMethodJSONRPCVersion, err)
	}
	return reply.Version.Major, nil
}

// LibraryEpisodes lists every library episode, of every show, with its
// details.
func (c *Client) LibraryEpisodes(ctx context.Context) ([]EpisodeDetails, error) {
	return libraryPage[EpisodeDetails](ctx, c, APIMethodVideoLibraryGetEpisodes, episodeFields, "episodes")
}

// LibrarySongs lists every library song with its details.
func (c *Client) LibrarySongs(ctx context.Context) ([]SongDetails, error) {
	return libraryPage[SongDetails](ctx, c, APIMethodAudioLibraryGetSongs, songFields, "songs")
}

// LibraryAlbums lists every library album with its details.
func (c *Client) LibraryAlbums(ctx context.Context) ([]AlbumDetails, error) {
	return libraryPage[AlbumDetails](ctx, c, APIMethodAudioLibraryGetAlbums, albumFields, "albums")
}

// LibraryArtists lists the library artists the scanner indexes, with their
// details.
func (c *Client) LibraryArtists(ctx context.Context) ([]ArtistDetails, error) {
	return libraryPage[ArtistDetails](ctx, c, APIMethodAudioLibraryGetArtists, artistFields, "artists")
}

// DownloadImage streams one artwork file, named by the reference in an
// item's art map, into w. It returns the file's first bytes, for type
// sniffing, and its size. A reply larger than limit is an error. Kodi
// serves artwork at its stored size, so maxSize is not sent.
func (c *Client) DownloadImage(
	ctx context.Context, ref string, _ int, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	if ref == "" {
		return nil, 0, ErrImageNotFound
	}
	base, err := url.Parse(c.url)
	if err != nil {
		return nil, 0, fmt.Errorf("kodi: image: %w: invalid server URL", platforms.ErrScannerSourceUnreachable)
	}
	base.RawQuery = ""
	base.Fragment = ""
	base.Path = strings.TrimSuffix(strings.TrimSuffix(base.Path, "/"), "/jsonrpc")
	base.RawPath = ""
	target := base.String() + "/image/" + url.PathEscape(ref)
	reqCtx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("kodi: image request: %w", stripURL(err))
	}
	if auth := authorizationHeader(c.url); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	client := &http.Client{
		Transport: useragent.Transport(nil),
		// Kodi serves artwork itself; a redirect is answered as an error
		// rather than followed to another host with the login.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req) //nolint:gosec // G704: URL from user config, Kodi client's purpose
	if err != nil {
		return nil, 0, fmt.Errorf("kodi: image: %w: %w", platforms.ErrScannerSourceUnreachable, stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, 0, ErrImageNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, 0, fmt.Errorf("kodi: image: %w: HTTP %d", platforms.ErrScannerSourceUnreachable, resp.StatusCode)
	case resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices:
		return nil, 0, fmt.Errorf("kodi: image: HTTP %d", resp.StatusCode)
	}
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("kodi: image: read reply: %w", stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("kodi: image: write: %w", writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("kodi: image: read reply: %w", stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("kodi: image: reply larger than %d bytes", limit)
	}
	return head, n, nil
}

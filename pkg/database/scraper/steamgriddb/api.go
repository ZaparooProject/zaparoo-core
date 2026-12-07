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

package steamgriddb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxSearchTerm bounds the title sent to the search endpoint.
const maxSearchTerm = 200

// errUnreadable means a reply was not the JSON the API sends.
var errUnreadable = errors.New("unreadable reply")

// envelope is every API reply: success with data, or a list of errors.
type envelope struct {
	Data    json.RawMessage `json:"data"`
	Errors  []string        `json:"errors"`
	Success bool            `json:"success"`
}

// decodeEnvelope returns the data of a successful reply. A reply the server
// marks unsuccessful is ErrNotFound when it says so, else an error carrying
// no part of the reply.
func decodeEnvelope(body []byte) (json.RawMessage, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, errUnreadable
	}
	if !env.Success {
		for _, msg := range env.Errors {
			if strings.Contains(strings.ToLower(msg), "not found") {
				return nil, ErrNotFound
			}
		}
		return nil, errors.New("request refused")
	}
	return env.Data, nil
}

// envelopeErrors is the error messages of a refused reply, joined, or "".
func envelopeErrors(body []byte) string {
	var env envelope
	if json.Unmarshal(body, &env) != nil {
		return ""
	}
	return strings.Join(env.Errors, "; ")
}

// flexInt is a number the API may send as a number, a numeric string or
// null; anything else reads as 0.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 1 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return nil //nolint:nilerr // an odd value reads as zero
		}
		b = []byte(strings.TrimSpace(s))
	}
	if n, err := strconv.ParseInt(string(b), 10, 64); err == nil {
		*f = flexInt(n)
		return nil
	}
	if v, err := strconv.ParseFloat(string(b), 64); err == nil && v >= -1<<62 && v <= 1<<62 {
		*f = flexInt(int64(v))
		return nil
	}
	*f = 0
	return nil
}

// flexBool is a flag the API may send as a boolean, a number or a string.
// A value that is not plainly false reads as true, so a content warning in
// an unexpected form still excludes an image.
type flexBool bool

func (f *flexBool) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(string(b)), `"`)) {
	case "false", "0", "", "null":
		*f = false
	default:
		*f = true
	}
	return nil
}

// game is a SteamGridDB game.
//
//nolint:tagliatelle // the server's field names
type game struct {
	Name        string  `json:"name"`
	ID          flexInt `json:"id"`
	ReleaseDate flexInt `json:"release_date"`
}

// year is the game's release year, or 0 when the server has none.
func (g *game) year() int {
	if g.ReleaseDate <= 0 {
		return 0
	}
	return time.Unix(int64(g.ReleaseDate), 0).UTC().Year()
}

// asset is one image the server lists for a game.
type asset struct {
	URL      string   `json:"url"`
	Mime     string   `json:"mime"`
	ID       flexInt  `json:"id"`
	Score    flexInt  `json:"score"`
	Width    flexInt  `json:"width"`
	Height   flexInt  `json:"height"`
	NSFW     flexBool `json:"nsfw"`
	Humor    flexBool `json:"humor"`
	Epilepsy flexBool `json:"epilepsy"`
}

// decodeGame reads a single game reply.
func decodeGame(data json.RawMessage) (*game, error) {
	var g game
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, errUnreadable
	}
	if g.ID <= 0 {
		return nil, ErrNotFound
	}
	return &g, nil
}

// decodeGames reads a search reply, skipping entries without an ID.
func decodeGames(data json.RawMessage) ([]game, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			return nil, nil
		}
		return nil, errUnreadable
	}
	out := make([]game, 0, len(raw))
	for _, r := range raw {
		var g game
		if json.Unmarshal(r, &g) != nil || g.ID <= 0 {
			continue
		}
		out = append(out, g)
	}
	return out, nil
}

// decodeAssets reads an image list reply, skipping entries it cannot read.
func decodeAssets(data json.RawMessage) ([]asset, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
			return nil, nil
		}
		return nil, errUnreadable
	}
	out := make([]asset, 0, len(raw))
	for _, r := range raw {
		var a asset
		if json.Unmarshal(r, &a) != nil || a.ID <= 0 {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// gameBySteamID looks up the game for a Steam app ID.
func (c *client) gameBySteamID(ctx context.Context, appID int64) (*game, error) {
	data, err := c.api(ctx, "/games/steam/"+strconv.FormatInt(appID, 10), "game by Steam ID", nil)
	if err != nil {
		return nil, err
	}
	return decodeGame(data)
}

// gameByID looks up a game by its SteamGridDB ID.
func (c *client) gameByID(ctx context.Context, id int64) (*game, error) {
	data, err := c.api(ctx, "/games/id/"+strconv.FormatInt(id, 10), "game by ID", nil)
	if err != nil {
		return nil, err
	}
	return decodeGame(data)
}

// search finds games by name.
func (c *client) search(ctx context.Context, term string) ([]game, error) {
	term = strings.TrimSpace(term)
	if len(term) > maxSearchTerm {
		term = strings.ToValidUTF8(term[:maxSearchTerm], "")
	}
	if term == "" {
		return nil, nil
	}
	data, err := c.api(ctx, "/search/autocomplete/"+url.PathEscape(term), "search", nil)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeGames(data)
}

// assets lists a game's static, safe images of one endpoint: grids, heroes
// or logos.
func (c *client) assets(ctx context.Context, endpoint string, gameID int64, dimensions string) ([]asset, error) {
	q := url.Values{
		"types":    {"static"},
		"nsfw":     {"false"},
		"humor":    {"false"},
		"epilepsy": {"false"},
	}
	if dimensions != "" {
		q.Set("dimensions", dimensions)
	}
	data, err := c.api(ctx, "/"+endpoint+"/game/"+strconv.FormatInt(gameID, 10), endpoint, q)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeAssets(data)
}

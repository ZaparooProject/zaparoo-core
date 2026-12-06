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

package retroachievements

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// flexInt reads a JSON number, a numeric string or null as an integer, since
// the server writes some counts as strings. Anything else reads as 0.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	s := string(b)
	if b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			*f = 0
			return nil //nolint:nilerr // an unreadable count is no count
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		if fl, ferr := strconv.ParseFloat(strings.TrimSpace(s), 64); ferr == nil {
			n = int64(fl)
		}
	}
	*f = flexInt(n)
	return nil
}

// flexString reads a JSON string, a number or null as text.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) == 0 || bytes.Equal(b, []byte("null")):
		*f = ""
	case b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return fmt.Errorf("read text: %w", err)
		}
		*f = flexString(s)
	case b[0] == '{' || b[0] == '[':
		*f = ""
	default:
		*f = flexString(b)
	}
	return nil
}

// listEntry is one game of API_GetGameList with hashes.
//
//nolint:tagliatelle // the server's field names
type listEntry struct {
	Title           flexString `json:"Title"`
	Hashes          []string   `json:"Hashes"`
	ID              flexInt    `json:"ID"`
	ConsoleID       flexInt    `json:"ConsoleID"`
	NumAchievements flexInt    `json:"NumAchievements"`
	Points          flexInt    `json:"Points"`
}

// gameDetails is the part of API_GetGame the mapping reads.
//
//nolint:tagliatelle // the server's field names
type gameDetails struct {
	Title       flexString `json:"Title"`
	Publisher   flexString `json:"Publisher"`
	Developer   flexString `json:"Developer"`
	Genre       flexString `json:"Genre"`
	Released    flexString `json:"Released"`
	ImageTitle  flexString `json:"ImageTitle"`
	ImageIngame flexString `json:"ImageIngame"`
	ImageBoxArt flexString `json:"ImageBoxArt"`
	ConsoleID   flexInt    `json:"ConsoleID"`
}

// parseGameList reads an API_GetGameList reply, dropping entries without an
// ID or title.
func parseGameList(body []byte) ([]listEntry, error) {
	var list []listEntry
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, errors.New("retroachievements: GetGameList: unreadable reply")
	}
	out := list[:0]
	for i := range list {
		e := list[i]
		if e.ID <= 0 || strings.TrimSpace(string(e.Title)) == "" {
			continue
		}
		hashes := e.Hashes[:0]
		for _, h := range e.Hashes {
			h = strings.ToLower(strings.TrimSpace(h))
			if validMD5(h) {
				hashes = append(hashes, h)
			}
		}
		e.Hashes = hashes
		out = append(out, e)
	}
	return out, nil
}

// validMD5 reports whether s is 32 lowercase hex digits.
func validMD5(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// gameListBody fetches one console's game list with hashes, unparsed, so
// it can be kept on disk as the server sent it.
func (c *client) gameListBody(ctx context.Context, consoleID int) ([]byte, error) {
	var raw json.RawMessage
	q := url.Values{"i": {strconv.Itoa(consoleID)}, "h": {"1"}}
	if err := c.api(ctx, "API_GetGameList", q, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// game fetches one game's details.
func (c *client) game(ctx context.Context, id int64) (*gameDetails, error) {
	var raw json.RawMessage
	if err := c.api(ctx, "API_GetGame", url.Values{"i": {strconv.FormatInt(id, 10)}}, &raw); err != nil {
		return nil, err
	}
	return parseGame(raw)
}

// parseGame reads an API_GetGame reply. The server answers an unknown ID
// with an empty array.
func parseGame(body []byte) (*gameDetails, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] == '[' || bytes.Equal(body, []byte("null")) {
		return nil, ErrNotFound
	}
	var g gameDetails
	if err := json.Unmarshal(body, &g); err != nil {
		return nil, errors.New("retroachievements: GetGame: unreadable reply")
	}
	if strings.TrimSpace(string(g.Title)) == "" {
		return nil, ErrNotFound
	}
	return &g, nil
}

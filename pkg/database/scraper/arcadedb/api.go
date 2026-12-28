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

package arcadedb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// reply is the scraper service's answer: release is the API version and
// result holds the sets found, none for an unknown set.
type reply struct {
	Result  []game  `json:"result"`
	Release flexInt `json:"release"`
}

// game is one set as the service describes it. Fields the mapping does not
// read are left out.
//
//nolint:tagliatelle // the server's field names
type game struct {
	GameName              string  `json:"game_name"`
	Title                 string  `json:"title"`
	CloneOf               string  `json:"cloneof"`
	Manufacturer          string  `json:"manufacturer"`
	URLImageInGame        string  `json:"url_image_ingame"`
	URLImageTitle         string  `json:"url_image_title"`
	URLImageMarquee       string  `json:"url_image_marquee"`
	URLImageCabinet       string  `json:"url_image_cabinet"`
	URLImageFlyer         string  `json:"url_image_flyer"`
	Genre                 string  `json:"genre"`
	Year                  string  `json:"year"`
	Status                string  `json:"status"`
	History               string  `json:"history"`
	HistoryCopyrightShort string  `json:"history_copyright_short"`
	URLVideoShortplay     string  `json:"url_video_shortplay"`
	URLVideoShortplayHD   string  `json:"url_video_shortplay_hd"`
	Languages             string  `json:"languages"`
	NPlayers              string  `json:"nplayers"`
	InputControls         string  `json:"input_controls"`
	Serie                 string  `json:"serie"`
	ScreenOrientation     string  `json:"screen_orientation"`
	ScreenResolution      string  `json:"screen_resolution"`
	Players               flexInt `json:"players"`
	Rate                  flexInt `json:"rate"`
	InputButtons          flexInt `json:"input_buttons"`
	// TODO: buttons_colors (each control's colour and label),
	// youtube_video_id, url_icon and short_title are not mapped.
}

// flexInt reads a JSON number, a numeric string, or nothing as 0, since the
// service has changed field types between releases.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = 0
		return nil
	}
	if unq, err := strconv.Unquote(s); err == nil {
		s = strings.TrimSpace(unq)
	}
	if s == "" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		v, floatErr := strconv.ParseFloat(s, 64)
		if floatErr != nil || math.IsNaN(v) || v >= 1<<31 || v < -(1<<31) {
			return fmt.Errorf("arcadedb: not a number: %q", s[:min(len(s), 32)])
		}
		n = int64(v)
	}
	*f = flexInt(n)
	return nil
}

// parseReply reads a reply and returns the set it describes. An empty
// result, a reply about another set, or an HTML page in place of JSON is
// ErrNotFound.
func parseReply(body []byte, setName string) (*game, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] == '<' {
		return nil, ErrNotFound
	}
	var r reply
	if err := json.Unmarshal(trimmed, &r); err != nil {
		return nil, fmt.Errorf("arcadedb: query: unreadable reply: %w", err)
	}
	for i := range r.Result {
		if strings.EqualFold(strings.TrimSpace(r.Result[i].GameName), setName) {
			return &r.Result[i], nil
		}
	}
	return nil, ErrNotFound
}

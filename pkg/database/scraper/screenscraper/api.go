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

package screenscraper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The server sends every number as a string. Only the fields Core maps are
// declared.

type apiReply struct {
	Response apiResponse `json:"response"`
}

type apiResponse struct {
	SSUser *apiUser  `json:"ssuser"`
	Jeu    *apiGame  `json:"jeu"`
	Jeux   []apiGame `json:"jeux"`
}

type apiUser struct {
	ID                  string `json:"id"`
	Niveau              string `json:"niveau"`
	MaxThreads          string `json:"maxthreads"`
	RequestsToday       string `json:"requeststoday"`
	RequestsKOToday     string `json:"requestskotoday"`
	MaxRequestsPerMin   string `json:"maxrequestspermin"`
	MaxRequestsPerDay   string `json:"maxrequestsperday"`
	MaxRequestsKOPerDay string `json:"maxrequestskoperday"`
}

func (u *apiUser) quota() Quota {
	return Quota{
		Username:          u.ID,
		Level:             num(u.Niveau),
		MaxThreads:        num(u.MaxThreads),
		MaxRequestsPerMin: num(u.MaxRequestsPerMin),
		MaxRequestsPerDay: num(u.MaxRequestsPerDay),
		RequestsToday:     num(u.RequestsToday),
		MaxFailedPerDay:   num(u.MaxRequestsKOPerDay),
		FailedToday:       num(u.RequestsKOToday),
	}
}

type apiText struct {
	Region string `json:"region"`
	Langue string `json:"langue"`
	Text   string `json:"text"`
}

type apiIDText struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// apiCategory is a genre, mode, family, style or theme entry.
type apiCategory struct {
	ID   string    `json:"id"`
	Noms []apiText `json:"noms"`
}

type apiClassification struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type apiMedia struct {
	Type   string `json:"type"`
	Parent string `json:"parent"`
	URL    string `json:"url"`
	Region string `json:"region"`
	CRC    string `json:"crc"`
	MD5    string `json:"md5"`
	SHA1   string `json:"sha1"`
	Size   string `json:"size"`
	Format string `json:"format"`
	// Support numbers disc media for multi-disc games.
	Support string `json:"support"`
}

type apiGame struct {
	Rom             *apiRom             `json:"rom"`
	ID              string              `json:"id"`
	NotGame         string              `json:"notgame"`
	Noms            []apiText           `json:"noms"`
	Systeme         apiIDText           `json:"systeme"`
	Editeur         apiIDText           `json:"editeur"`
	Developpeur     apiIDText           `json:"developpeur"`
	Joueurs         apiIDText           `json:"joueurs"`
	Note            apiIDText           `json:"note"`
	Rotation        string              `json:"rotation"`
	Synopsis        []apiText           `json:"synopsis"`
	Classifications []apiClassification `json:"classifications"`
	Dates           []apiText           `json:"dates"`
	Genres          []apiCategory       `json:"genres"`
	Modes           []apiCategory       `json:"modes"`
	Familles        []apiCategory       `json:"familles"`
	Styles          []apiCategory       `json:"styles"`
	Themes          []apiCategory       `json:"themes"`
	Medias          []apiMedia          `json:"medias"`
}

// apiRom is the file the server matched, present when a lookup named one.
type apiRom struct {
	// Regions and Langues are comma-separated codes ("eu,us,wor", "en").
	Regions string `json:"romregions"`
	Langues string `json:"romlangues"`
	// The release flags say what the file is: a beta, demo, prototype,
	// fan translation, hack or unlicensed release, and whether
	// RetroAchievements has a set for it.
	Beta             apiFlag `json:"beta"`
	Demo             apiFlag `json:"demo"`
	Proto            apiFlag `json:"proto"`
	Trad             apiFlag `json:"trad"`
	Hack             apiFlag `json:"hack"`
	Unl              apiFlag `json:"unl"`
	RetroAchievement apiFlag `json:"retroachievement"`
}

// apiFlag is a "0" or "1" field, which the server may send as a string or a
// number.
type apiFlag bool

// UnmarshalJSON reads "1", 1 or true as set and anything else as unset.
func (f *apiFlag) UnmarshalJSON(data []byte) error {
	switch strings.Trim(strings.TrimSpace(string(data)), `"`) {
	case "1", "true":
		*f = true
	default:
		*f = false
	}
	return nil
}

// UnmarshalJSON accepts rotation as a string or a number; replies differ.
func (g *apiGame) UnmarshalJSON(data []byte) error {
	type plain apiGame
	var raw struct {
		plain
		Rotation json.RawMessage `json:"rotation"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("decode game: %w", err)
	}
	*g = apiGame(raw.plain)
	g.Rotation = strings.Trim(string(raw.Rotation), `"`)
	return nil
}

func decodeReply(body []byte, secrets ...string) (*apiReply, error) {
	var reply apiReply
	if err := json.Unmarshal(body, &reply); err != nil {
		// The server sometimes answers a miss with a text body and HTTP 200.
		if !strings.HasPrefix(strings.TrimSpace(string(body)), "{") {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, errorText(body, secrets...))
		}
		return nil, fmt.Errorf("screenscraper: decode reply: %w", err)
	}
	return &reply, nil
}

// userInfo asks for the caller's quota. The server does not count it
// against the quota.
func (c *client) userInfo(ctx context.Context) (Quota, error) {
	body, err := c.get(ctx, "ssuserInfos.php", nil, maxReplyBytes)
	if err != nil {
		return Quota{}, err
	}
	reply, err := decodeReply(body, c.secrets()...)
	if err != nil {
		return Quota{}, err
	}
	if reply.Response.SSUser == nil {
		return Quota{}, ErrBadLogin
	}
	return reply.Response.SSUser.quota(), nil
}

// VerifyLogin checks a ScreenScraper username and password and returns the
// account's quota. It stores no credential; a success is recorded for
// LastStatus.
func VerifyLogin(ctx context.Context, hc *http.Client, baseURL string, login Login) (Quota, error) {
	if login.Username == "" || login.Password == "" {
		return Quota{}, ErrBadLogin
	}
	c := newClient(hc, baseURL, login)
	quota, err := c.userInfo(ctx)
	if err != nil {
		return Quota{}, err
	}
	if !strings.EqualFold(quota.Username, login.Username) {
		return Quota{}, ErrBadLogin
	}
	recordNewLogin(time.Now(), &quota)
	return quota, nil
}

// gameQuery is one jeuInfos lookup. Empty fields are left out.
type gameQuery struct {
	GameID   string
	CRC      string
	MD5      string
	SHA1     string
	Serial   string
	RomName  string
	RomType  string
	SystemID int
	Size     int64
}

func (q *gameQuery) values() url.Values {
	v := url.Values{}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	set("gameid", q.GameID)
	set("crc", strings.ToUpper(q.CRC))
	set("md5", strings.ToUpper(q.MD5))
	set("sha1", strings.ToUpper(q.SHA1))
	set("serialnum", q.Serial)
	set("romnom", q.RomName)
	set("romtype", q.RomType)
	if q.SystemID > 0 {
		v.Set("systemeid", strconv.Itoa(q.SystemID))
	}
	if q.Size > 0 {
		v.Set("romtaille", strconv.FormatInt(q.Size, 10))
	}
	return v
}

// gameInfo looks one game up. A miss is ErrNotFound. The quota block in the
// reply is returned with it.
func (c *client) gameInfo(ctx context.Context, q *gameQuery) (*apiGame, *Quota, error) {
	body, err := c.get(ctx, "jeuInfos.php", q.values(), maxReplyBytes)
	if err != nil {
		return nil, nil, err
	}
	reply, err := decodeReply(body, c.secrets()...)
	if err != nil {
		return nil, nil, err
	}
	var quota *Quota
	if u := reply.Response.SSUser; u != nil {
		got := u.quota()
		quota = &got
	}
	if reply.Response.Jeu == nil || reply.Response.Jeu.ID == "" {
		return nil, quota, ErrNotFound
	}
	return reply.Response.Jeu, quota, nil
}

// search runs a title search on one system. The server ranks fuzzily, so
// callers must check every result themselves.
func (c *client) search(ctx context.Context, systemID int, title string) ([]apiGame, error) {
	v := url.Values{}
	v.Set("recherche", title)
	if systemID > 0 {
		v.Set("systemeid", strconv.Itoa(systemID))
	}
	body, err := c.get(ctx, "jeuRecherche.php", v, maxReplyBytes)
	if err != nil {
		return nil, err
	}
	reply, err := decodeReply(body, c.secrets()...)
	if err != nil {
		return nil, err
	}
	return reply.Response.Jeux, nil
}

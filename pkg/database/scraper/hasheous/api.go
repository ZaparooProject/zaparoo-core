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

package hasheous

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// lookupReply is a hash lookup's reply. With returnAllSources the matching
// signatures come per source in Signatures; without it, the best one alone
// in Signature.
type lookupReply struct {
	Platform   *namedObject           `json:"platform"`
	Publisher  *namedObject           `json:"publisher"`
	Signature  *signature             `json:"signature"`
	Signatures map[string][]signature `json:"signatures"`
	Name       string                 `json:"name"`
	Metadata   []metadataItem         `json:"metadata"`
	Attributes []attribute            `json:"attributes"`
	ID         flexInt                `json:"id"`
}

// namedObject is a platform or company with its cross IDs.
type namedObject struct {
	Name     string         `json:"name"`
	Metadata []metadataItem `json:"metadata"`
}

// metadataItem is one cross ID: the object's ID in another database.
type metadataItem struct {
	ObjectType string     `json:"objectType"`
	ID         flexString `json:"id"`
	Status     string     `json:"status"`
	Source     string     `json:"source"`
}

// mapped reports whether the item names an object in its source.
func (m *metadataItem) mapped() bool {
	return strings.EqualFold(m.Status, "Mapped") && strings.TrimSpace(string(m.ID)) != ""
}

// attribute is an extra fact about a game, such as its logo.
type attribute struct {
	Link          *string         `json:"link"`
	AttributeName string          `json:"attributeName"`
	AttributeType string          `json:"attributeType"`
	Value         json.RawMessage `json:"value"`
}

// signature is a DAT entry the hashes matched: the game and the file.
type signature struct {
	Game sigGame `json:"game"`
	Rom  sigRom  `json:"rom"`
}

// sigGame is a DAT game. Country and language maps are keyed by code.
type sigGame struct {
	Country   map[string]string `json:"country"`
	Countries map[string]string `json:"countries"`
	Language  map[string]string `json:"language"`
	Languages map[string]string `json:"languages"`
	Year      string            `json:"year"`
	Publisher string            `json:"publisher"`
}

// countries returns the country codes, from whichever field is filled.
func (g *sigGame) countries() map[string]string {
	if len(g.Country) > 0 {
		return g.Country
	}
	return g.Countries
}

// languages returns the language codes, from whichever field is filled.
func (g *sigGame) languages() map[string]string {
	if len(g.Language) > 0 {
		return g.Language
	}
	return g.Languages
}

// sigRom is a DAT file entry. Name is the file name the DAT gives it.
type sigRom struct {
	Name            string `json:"name"`
	SignatureSource string `json:"signatureSource"`
}

// igdbGame is an IGDB game from the proxy. Fields named in expandColumns
// arrive as objects; the rest as IDs. The proxy names fields in snake case.
//
//nolint:tagliatelle // the server's field names
type igdbGame struct {
	FirstReleaseDate   flexDate `json:"first_release_date"`
	Rating             *float64 `json:"rating"`
	AggregatedRating   *float64 `json:"aggregated_rating"`
	Name               string   `json:"name"`
	Summary            string   `json:"summary"`
	Genres             refList  `json:"genres"`
	Themes             refList  `json:"themes"`
	GameModes          refList  `json:"game_modes"`
	PlayerPerspectives refList  `json:"player_perspectives"`
	Platforms          refList  `json:"platforms"`
	AgeRatings         refList  `json:"age_ratings"`
	InvolvedCompanies  refList  `json:"involved_companies"`
	Screenshots        refList  `json:"screenshots"`
	Artworks           refList  `json:"artworks"`
	Franchises         refList  `json:"franchises"`
	Collections        refList  `json:"collections"`
	ReleaseDates       refList  `json:"release_dates"`
	Storyline          string   `json:"storyline"`
	Cover              ref      `json:"cover"`
	Franchise          ref      `json:"franchise"`
	ID                 flexInt  `json:"id"`
	GameType           flexInt  `json:"game_type"`
}

// igdbRelease is one of a game's release dates: its platform, its region
// (IGDB's enum: 1 Europe, 2 North America, 3 Australia, 4 New Zealand, 5
// Japan, 6 China, 7 Asia, 8 worldwide, 9 Korea, 10 Brazil) and its year.
type igdbRelease struct {
	Platform flexInt `json:"platform"`
	Region   flexInt `json:"region"`
	Year     flexInt `json:"y"`
}

// gameTypeMod is IGDB's game type for a mod, which on consoles is mostly a
// ROM hack.
const gameTypeMod = 5

// igdbImage is a cover, screenshot or artwork.
//
//nolint:tagliatelle // the server's field names
type igdbImage struct {
	ImageID string `json:"image_id"`
}

// igdbNamed is a company, franchise or age rating organization.
type igdbNamed struct {
	Name string `json:"name"`
}

type igdbInvolvedCompany struct {
	Developer *bool `json:"developer"`
	Publisher *bool `json:"publisher"`
	Company   ref   `json:"company"`
}

//nolint:tagliatelle // the server's field names
type igdbAgeRating struct {
	Organization   ref `json:"organization"`
	RatingCategory ref `json:"rating_category"`
}

type igdbAgeRatingCategory struct {
	Rating       string `json:"rating"`
	Organization ref    `json:"organization"`
}

// flexInt reads a number sent as a JSON number or a string.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		if fl, ferr := strconv.ParseFloat(s, 64); ferr == nil && fl >= 0 && fl < 1<<53 && fl == float64(int64(fl)) {
			*f = flexInt(int64(fl))
			return nil
		}
		return errors.New("not an integer")
	}
	*f = flexInt(n)
	return nil
}

// flexString reads a value sent as a JSON string or a number.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err //nolint:wrapcheck // reported by the caller's Unmarshal
		}
		*f = flexString(s)
		return nil
	}
	if string(b) == "null" {
		*f = ""
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err //nolint:wrapcheck // reported by the caller's Unmarshal
	}
	*f = flexString(n.String())
	return nil
}

// flexDate reads a date sent as an ISO 8601 string or as Unix seconds.
type flexDate struct {
	t time.Time
}

func (f *flexDate) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err //nolint:wrapcheck // reported by the caller's Unmarshal
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				f.t = t
				return nil
			}
		}
		return nil // an unreadable date is no date
	}
	var secs flexInt
	if err := secs.UnmarshalJSON(b); err != nil {
		return nil //nolint:nilerr // an unreadable date is no date
	}
	// Zero is IGDB's unknown; a negative count is a date before 1970.
	if secs != 0 {
		f.t = time.Unix(int64(secs), 0).UTC()
	}
	return nil
}

// year is the date's year, "" when unknown.
func (f *flexDate) year() string {
	if f.t.IsZero() {
		return ""
	}
	return strconv.Itoa(f.t.Year())
}

// ref is a reference the proxy may send as a bare ID or, expanded, as the
// object itself.
type ref struct {
	raw json.RawMessage
	id  int64
}

func (r *ref) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	*r = ref{}
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '{' {
		r.raw = append(json.RawMessage(nil), b...)
		var head struct {
			ID flexInt `json:"id"`
		}
		if err := json.Unmarshal(b, &head); err == nil {
			r.id = int64(head.ID)
		}
		return nil
	}
	var id flexInt
	if err := id.UnmarshalJSON(b); err != nil {
		return err
	}
	r.id = int64(id)
	return nil
}

// set reports whether the reference names anything.
func (r *ref) set() bool {
	return r.id > 0 || r.raw != nil
}

// decode reads an expanded reference into out. It reports false for a bare
// ID.
func (r *ref) decode(out any) bool {
	if r.raw == nil {
		return false
	}
	return json.Unmarshal(r.raw, out) == nil
}

// refList is a list of references. The proxy sends an unexpanded list as an
// array of IDs and an expanded one as an object keyed by ID; the object's
// order is kept.
type refList []ref

func (l *refList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	*l = nil
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '[' {
		var items []ref
		if err := json.Unmarshal(b, &items); err != nil {
			return err //nolint:wrapcheck // reported by the caller's Unmarshal
		}
		*l = items
		return nil
	}
	if b[0] != '{' {
		return errors.New("expected a list or an object")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if _, err := dec.Token(); err != nil {
		return err //nolint:wrapcheck // reported by the caller's Unmarshal
	}
	var out refList
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err //nolint:wrapcheck // reported by the caller's Unmarshal
		}
		key, isKey := tok.(string)
		if !isKey {
			return errors.New("expected an object key")
		}
		var item ref
		if err := dec.Decode(&item); err != nil {
			return err //nolint:wrapcheck // reported by the caller's Unmarshal
		}
		if item.id == 0 {
			if id, err := strconv.ParseInt(key, 10, 64); err == nil {
				item.id = id
			}
		}
		out = append(out, item)
	}
	*l = out
	return nil
}

// ids returns the list's IDs, skipping unset ones.
func (l refList) ids() []int64 {
	out := make([]int64, 0, len(l))
	for _, r := range l {
		if r.id > 0 {
			out = append(out, r.id)
		}
	}
	return out
}

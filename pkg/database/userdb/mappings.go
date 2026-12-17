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

package userdb

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

const (
	MappingTypeID    = "id"
	MappingTypeValue = "value"
	MappingTypeData  = "data"
	// MappingTypeTraits matches the traits a reader identified on a token,
	// such as a toy-to-life figure's. Its pattern is ZapScript traits and its
	// match type is always exact.
	MappingTypeTraits     = "traits"
	MatchTypeExact        = "exact"
	MatchTypePartial      = "partial"
	MatchTypeRegex        = "regex"
	LegacyMappingTypeUID  = "uid"
	LegacyMappingTypeText = "text"
)

var AllowedMappingTypes = []string{
	MappingTypeID,
	MappingTypeValue,
	MappingTypeData,
	MappingTypeTraits,
}

var AllowedMatchTypes = []string{
	MatchTypeExact,
	MatchTypePartial,
	MatchTypeRegex,
}

func NormalizeID(uid string) string {
	uid = strings.TrimSpace(uid)
	uid = strings.ToLower(uid)
	uid = strings.ReplaceAll(uid, ":", "")
	return uid
}

// normalizeMapping checks a mapping's pattern and puts it in the form it is
// matched in.
func normalizeMapping(m *database.Mapping) error {
	switch m.Type {
	case MappingTypeID:
		m.Pattern = NormalizeID(m.Pattern)
	case MappingTypeTraits:
		m.Pattern = strings.TrimSpace(m.Pattern)
		m.Match = MatchTypeExact
	}

	if m.Pattern == "" {
		return errors.New("missing pattern")
	}

	if m.Type == MappingTypeTraits {
		if _, err := ParseTraitsPattern(m.Pattern); err != nil {
			return err
		}
		return nil
	}

	if m.Match == MatchTypeRegex {
		_, err := regexp.Compile(m.Pattern)
		if err != nil {
			return fmt.Errorf("invalid regex pattern: %s", m.Pattern)
		}
	}
	return nil
}

func (db *UserDB) AddMapping(m *database.Mapping) error {
	if !helpers.Contains(AllowedMappingTypes, m.Type) {
		return fmt.Errorf("invalid mapping type: %s", m.Type)
	}

	if !helpers.Contains(AllowedMatchTypes, m.Match) {
		return fmt.Errorf("invalid match type: %s", m.Match)
	}

	if err := normalizeMapping(m); err != nil {
		return err
	}

	m.Added = time.Now().Unix()

	defer db.mappings.invalidate()
	return sqlAddMapping(db.ctx, db.sql.Load(), *m)
}

func (db *UserDB) GetMapping(id int64) (database.Mapping, error) {
	return sqlGetMapping(db.ctx, db.sql.Load(), id)
}

func (db *UserDB) DeleteMapping(id int64) error {
	defer db.mappings.invalidate()
	return sqlDeleteMapping(db.ctx, db.sql.Load(), id)
}

func (db *UserDB) UpdateMapping(id int64, m *database.Mapping) error {
	if !helpers.Contains(AllowedMappingTypes, m.Type) {
		return fmt.Errorf("invalid mapping type: %s", m.Type)
	}

	if !helpers.Contains(AllowedMatchTypes, m.Match) {
		return fmt.Errorf("invalid match type: %s", m.Match)
	}

	if err := normalizeMapping(m); err != nil {
		return err
	}

	defer db.mappings.invalidate()
	return sqlUpdateMapping(db.ctx, db.sql.Load(), id, *m)
}

func (db *UserDB) GetAllMappings() ([]database.Mapping, error) {
	return sqlGetAllMappings(db.ctx, db.sql.Load())
}

// GetEnabledMappings is read several times for every token scan, so the
// result is kept in memory until a mapping changes or the database handle is
// replaced.
func (db *UserDB) GetEnabledMappings() ([]database.Mapping, error) {
	handle := db.sql.Load()
	if list, ok := db.mappings.get(handle); ok {
		return list, nil
	}
	generation := db.mappings.generation()
	list, err := sqlGetEnabledMappings(db.ctx, handle)
	if err != nil {
		return list, err
	}
	db.mappings.put(handle, generation, list)
	return list, nil
}

// enabledMappingsCache holds the enabled mappings read through one database
// handle. A restore or recovery swaps the handle, which makes the entry stale
// without anyone having to invalidate it.
type enabledMappingsCache struct {
	handle *sql.DB
	list   []database.Mapping
	gen    uint64
	valid  bool
	mu     syncutil.Mutex
}

func (c *enabledMappingsCache) get(handle *sql.DB) ([]database.Mapping, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || handle == nil || c.handle != handle {
		return nil, false
	}
	return slices.Clone(c.list), true
}

func (c *enabledMappingsCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// put stores list unless a mapping changed after generation was read, so a
// read that raced a write cannot pin the rows from before it.
func (c *enabledMappingsCache) put(handle *sql.DB, generation uint64, list []database.Mapping) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != generation {
		return
	}
	c.handle = handle
	c.list = slices.Clone(list)
	c.valid = true
}

func (c *enabledMappingsCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.valid = false
	c.list = nil
	c.handle = nil
}

// cfgWildcard turns a mappings-file pattern with "*" wildcards into a match:
// "04*" starts with 04, "*04" ends with it, "0*4" has 0 then 4, and "*04*"
// contains it, which is a partial match. The rest of the pattern is literal,
// and a "*" spans line breaks too, since a token's text can hold several
// lines. An ID pattern is normalized as the UID it is matched against is.
func cfgWildcard(pattern string, isID bool) (match, out string) {
	parts := strings.Split(pattern, "*")
	if isID {
		for i := range parts {
			parts[i] = NormalizeID(parts[i])
		}
	}
	if len(parts) == 3 && parts[0] == "" && parts[2] == "" && parts[1] != "" {
		return MatchTypePartial, parts[1]
	}
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return MatchTypeRegex, "^(?s:" + strings.Join(parts, ".*") + ")$"
}

func isCfgRegex(s string) bool {
	return len(s) > 2 && s[0] == '/' && s[len(s)-1] == '/'
}

// MappingsFromConfig converts the file-based mappings loaded into config into
// the database.Mapping shape used for matching and API responses. The returned
// mappings are always enabled and carry no database ID, since they originate
// from the mappings folder rather than UserDB.
func MappingsFromConfig(cfg *config.Instance) []database.Mapping {
	cfgMappings := cfg.Mappings()
	mappings := make([]database.Mapping, 0, len(cfgMappings))

	for _, m := range cfgMappings {
		var dbm database.Mapping
		dbm.Enabled = true
		dbm.Override = m.ZapScript

		switch m.TokenKey {
		case "data":
			dbm.Type = MappingTypeData
		case "value":
			dbm.Type = MappingTypeValue
		case MappingTypeTraits:
			dbm.Type = MappingTypeTraits
		default:
			dbm.Type = MappingTypeID
		}

		switch {
		case dbm.Type == MappingTypeTraits:
			// A traits pattern is ZapScript, so it has no regex or wildcard
			// form.
			dbm.Match = MatchTypeExact
			dbm.Pattern = strings.TrimSpace(m.MatchPattern)
		case isCfgRegex(m.MatchPattern):
			dbm.Match = MatchTypeRegex
			dbm.Pattern = m.MatchPattern[1 : len(m.MatchPattern)-1]
		case strings.Contains(m.MatchPattern, "*"):
			dbm.Match, dbm.Pattern = cfgWildcard(m.MatchPattern, dbm.Type == MappingTypeID)
		default:
			dbm.Match = MatchTypeExact
			dbm.Pattern = m.MatchPattern
		}

		mappings = append(mappings, dbm)
	}

	return mappings
}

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

package mediadb

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// These helpers move whole sets of IDs between SQLite and Go as one value.
// Every row the driver hands over costs a cgo round trip, which a MiSTer feels
// from a few hundred rows on; group_concat has no such cost.

// idSet is a set of DBIDs between first and the last it was made for.
type idSet struct {
	bits  []uint64
	first int64
}

func newIDSet(first, last int64) idSet {
	return idSet{first: first, bits: make([]uint64, (last-first)/64+1)}
}

// add records id, which is ignored outside the set's range.
func (s *idSet) add(id int64) {
	if at := id - s.first; at >= 0 && at/64 < int64(len(s.bits)) {
		s.bits[at/64] |= 1 << (at % 64)
	}
}

func (s *idSet) has(id int64) bool {
	at := id - s.first
	return at >= 0 && at/64 < int64(len(s.bits)) && s.bits[at/64]&(1<<(at%64)) != 0
}

type idPair struct {
	left  int64
	right int64
}

func compareIDPairs(a, b idPair) int {
	return cmp.Or(cmp.Compare(a.left, b.left), cmp.Compare(a.right, b.right))
}

// joinIDs writes ids as an SQL list. They are integers, so they need no
// parameters, which a statement only has sqliteMaxParams of.
func joinIDs(ids []int64) string {
	list := make([]byte, 0, len(ids)*8)
	for i, id := range ids {
		if i > 0 {
			list = append(list, ',')
		}
		list = strconv.AppendInt(list, id, 10)
	}
	return string(list)
}

// queryJoined runs a query that returns one group_concat value, which is NULL
// over no rows.
func queryJoined(ctx context.Context, db sqlQueryable, query string, args ...any) (string, error) {
	var joined sql.NullString
	if err := db.QueryRowContext(ctx, query, args...).Scan(&joined); err != nil {
		return "", fmt.Errorf("read joined IDs: %w", err)
	}
	return joined.String, nil
}

// cutID reads the number at the start of list and returns what follows the
// separator after it.
func cutID(list string) (id int64, rest string, err error) {
	// Nine digits fit 32 bits, which a MiSTer's CPU multiplies far faster.
	var short uint32
	end := 0
	for end < len(list) && end < 9 && list[end] >= '0' && list[end] <= '9' {
		short = short*10 + uint32(list[end]-'0')
		end++
	}
	if end > 0 && (end == len(list) || list[end] < '0' || list[end] > '9') {
		return int64(short), list[min(end+1, len(list)):], nil
	}
	for end < len(list) && (list[end] >= '0' && list[end] <= '9' || list[end] == '-') {
		end++
	}
	id, err = strconv.ParseInt(list[:end], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("parse joined ID: %w", err)
	}
	return id, list[min(end+1, len(list)):], nil
}

func queryIDs(ctx context.Context, db sqlQueryable, query string, args ...any) ([]int64, error) {
	list, err := queryJoined(ctx, db, query, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for list != "" {
		var id int64
		if id, list, err = cutID(list); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func queryIDSet(
	ctx context.Context, db sqlQueryable, first, last int64, query string, args ...any,
) (idSet, error) {
	list, err := queryJoined(ctx, db, query, args...)
	if err != nil {
		return idSet{}, err
	}
	set := newIDSet(first, last)
	for list != "" {
		var id int64
		if id, list, err = cutID(list); err != nil {
			return idSet{}, err
		}
		set.add(id)
	}
	return set, nil
}

// parseIDPairs reads the pairs of a "left:right,left:right" list.
func parseIDPairs(list string) ([]idPair, error) {
	pairs := make([]idPair, 0, strings.Count(list, ":"))
	for list != "" {
		var pair idPair
		var err error
		if pair.left, list, err = cutID(list); err != nil {
			return nil, err
		}
		if pair.right, list, err = cutID(list); err != nil {
			return nil, err
		}
		pairs = append(pairs, pair)
	}
	return pairs, nil
}

func queryIDPairs(ctx context.Context, db sqlQueryable, query string, args ...any) ([]idPair, error) {
	list, err := queryJoined(ctx, db, query, args...)
	if err != nil {
		return nil, err
	}
	return parseIDPairs(list)
}

// idTexts walks the rows of queryIDTexts. text shares one string with the
// others, so a caller that keeps a few of many should clone them.
type idTexts struct {
	err  error
	rest string
	text string
	id   int64
}

// queryIDTexts reads the DBID and one text column of the rows of table that
// pass where. Each text is preceded by its length, so it may hold anything.
func queryIDTexts(
	ctx context.Context, db sqlQueryable, table, column, where string, args ...any,
) (*idTexts, error) {
	rest, err := queryJoined(ctx, db,
		"SELECT group_concat(DBID || ':' || octet_length("+column+") || ':' || "+column+", '') FROM "+
			table+" WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return &idTexts{rest: rest}, nil
}

// textBytes is an upper bound of the bytes of text left.
func (t *idTexts) textBytes() int {
	return len(t.rest)
}

func (t *idTexts) next() bool {
	if t.err != nil || t.rest == "" {
		return false
	}
	var length int64
	if t.id, t.rest, t.err = cutID(t.rest); t.err != nil {
		return false
	}
	if length, t.rest, t.err = cutID(t.rest); t.err != nil {
		return false
	}
	if length < 0 || length > int64(len(t.rest)) {
		t.err = fmt.Errorf("joined text of row %d is cut short", t.id)
		return false
	}
	t.text, t.rest = t.rest[:length], t.rest[length:]
	return true
}

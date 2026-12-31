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
	"maps"
	"slices"
	"strings"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// discSetProbeRows is how many rows of a folder the disc set probe reads. A
// folder with fewer rows is settled by the probe's own query; a fuller one is
// read on its own, only until its rows rule out a set.
const discSetProbeRows = 17

// discSetCacheFolders bounds discSetCache. Passing it starts the cache over,
// which costs a page or two of lookups.
const discSetCacheFolders = 4096

type discSetCacheKey struct {
	systemID string
	dir      string
}

// discSetCache remembers which folders are a disc set. A folder that is not
// one is kept too, as nil. invalidateCaches clears it with the other caches
// of what is indexed, and gen keeps a read that raced a clear out of it.
type discSetCache struct {
	folders map[discSetCacheKey][]database.Media
	gen     uint64
	mu      syncutil.Mutex
}

// get adds the sets it knows among dirs to sets, and returns the folders it
// does not know.
func (c *discSetCache) get(
	systemID string, dirs []string, sets map[string][]database.Media,
) (unknown []string, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, dir := range dirs {
		discs, ok := c.folders[discSetCacheKey{systemID: systemID, dir: dir}]
		switch {
		case !ok:
			unknown = append(unknown, dir)
		case discs != nil:
			sets[dir] = slices.Clone(discs)
		}
	}
	return unknown, c.gen
}

func (c *discSetCache) put(systemID string, dirs []string, found map[string][]database.Media, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	if c.folders == nil || len(c.folders)+len(dirs) > discSetCacheFolders {
		c.folders = make(map[discSetCacheKey][]database.Media)
	}
	for _, dir := range dirs {
		c.folders[discSetCacheKey{systemID: systemID, dir: dir}] = slices.Clone(found[dir])
	}
}

func (c *discSetCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.folders = nil
}

// FindSystemDiscSets implements MediaDBI.
func (db *MediaDB) FindSystemDiscSets(
	ctx context.Context, systemID string, dirs []string,
) (map[string][]database.Media, error) {
	childDirs := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir != "" {
			childDirs = append(childDirs, strings.TrimSuffix(dir, "/")+"/")
		}
	}
	sets := make(map[string][]database.Media)
	unknown, gen := db.discSets.get(systemID, childDirs, sets)
	if len(unknown) == 0 {
		return sets, nil
	}
	system, err := db.FindSystemBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve system %s: %w", systemID, err)
	}
	found, err := db.FindDiscSets(ctx, system.DBID, unknown)
	if err != nil {
		return nil, err
	}
	db.discSets.put(systemID, unknown, found, gen)
	maps.Copy(sets, found)
	return sets, nil
}

// FindDiscSets implements MediaDBI. A flat folder can hold thousands of disc
// images, so no folder is read in full before its first rows have shown they
// share a title. Only a folder whose rows form a disc set pays for the probe
// that rules out media further down.
func (db *MediaDB) FindDiscSets(
	ctx context.Context, systemDBID int64, dirs []string,
) (map[string][]database.Media, error) {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return nil, ErrNullSQL
	}
	childDirs := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if !strings.HasSuffix(dir, "/") {
			dir += "/"
		}
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		childDirs = append(childDirs, dir)
	}
	if len(childDirs) == 0 {
		return nil, nil //nolint:nilnil // no folder to look in
	}

	sets := make(map[string][]database.Media)
	keep := func(dir string, rows []database.Media) {
		slices.SortFunc(rows, func(a, b database.Media) int {
			return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.DBID, b.DBID))
		})
		sets[dir] = rows
	}
	for chunk := range slices.Chunk(childDirs, aliasCandidatesPerQuery) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("find disc sets interrupted: %w", ctxErr)
		}
		small, large, err := probeDiscSetDirs(ctx, sqlDB, systemDBID, chunk)
		if err != nil {
			return nil, err
		}
		for dir, rows := range small {
			var sel container.LaunchSelector
			for i := range rows {
				sel.Add(&rows[i])
			}
			if sel.MultiDisc() {
				keep(dir, rows)
			}
		}
		for _, dir := range large {
			rows, err := scanDiscSetDir(ctx, sqlDB, systemDBID, dir)
			if err != nil {
				return nil, err
			}
			if rows == nil {
				continue
			}
			nested, err := containerHasNestedMedia(ctx, sqlDB, systemDBID, dir)
			if err != nil {
				return nil, err
			}
			if !nested {
				keep(dir, rows)
			}
		}
	}
	return sets, nil
}

// probeDiscSetDirs reads the first rows of each of dirs. small holds the rows
// of each folder the probe saw all of, when they share a title and no media
// lies further down; large names the folders with more rows than it read. It
// is one query, since on a small device the round trip is most of the cost.
func probeDiscSetDirs(
	ctx context.Context, db sqlQueryable, systemDBID int64, dirs []string,
) (small map[string][]database.Media, large []string, err error) {
	args := make([]any, 0, len(dirs)*2+6)
	for _, dir := range dirs {
		args = append(args, dir, stringPrefixUpperBound(dir))
	}
	args = append(args,
		systemDBID, discSetProbeRows, discSetProbeRows, systemDBID, systemDBID, discSetProbeRows)
	//nolint:gosec // Safe: only placeholders are concatenated.
	rows, err := db.QueryContext(ctx, `
		WITH Dirs(Dir, High) AS (VALUES `+strings.TrimSuffix(strings.Repeat("(?, ?),", len(dirs)), ",")+`),
		Probe AS MATERIALIZED (
			SELECT Dir, High, (
				SELECT CASE WHEN COUNT(*) > 1 AND MIN(MediaTitleDBID) = MAX(MediaTitleDBID)
					THEN COUNT(*) ELSE 0 END
				FROM (
					SELECT MediaTitleDBID FROM Media
					WHERE ParentDir = Dirs.Dir AND SystemDBID = ? AND IsMissing = 0
					LIMIT ?
				)
			) AS Found
			FROM Dirs
		),
		Small AS MATERIALIZED (
			SELECT Dir FROM Probe
			WHERE CASE WHEN Found > 0 AND Found < ? THEN NOT EXISTS (
				SELECT 1 FROM Media
				WHERE SystemDBID = ? AND IsMissing = 0
					AND Path >= Probe.Dir AND Path < Probe.High AND ParentDir != Probe.Dir
			) ELSE 0 END
		)
		SELECT Small.Dir, Media.DBID, Media.MediaTitleDBID, Media.SystemDBID, Media.Path
		FROM Small CROSS JOIN Media
		WHERE Media.ParentDir = Small.Dir AND Media.SystemDBID = ? AND Media.IsMissing = 0
		UNION ALL
		SELECT Dir, 0, 0, 0, '' FROM Probe WHERE Found >= ?`, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to probe disc set folders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	small = make(map[string][]database.Media)
	for rows.Next() {
		var m database.Media
		if scanErr := rows.Scan(
			&m.ParentDir, &m.DBID, &m.MediaTitleDBID, &m.SystemDBID, &m.Path,
		); scanErr != nil {
			return nil, nil, fmt.Errorf("failed to scan disc set folder probe: %w", scanErr)
		}
		if m.DBID == 0 {
			large = append(large, m.ParentDir)
			continue
		}
		small[m.ParentDir] = append(small[m.ParentDir], m)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, nil, fmt.Errorf("failed to read disc set folder probe: %w", rowsErr)
	}
	return small, large, nil
}

// scanDiscSetDir reads one folder's direct media rows until they rule out a
// disc set. It returns nil when the folder is not one.
func scanDiscSetDir(
	ctx context.Context, db sqlQueryable, systemDBID int64, dir string,
) ([]database.Media, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND IsMissing = 0 AND ParentDir = ?`, systemDBID, dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read disc set folder: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []database.Media
	var sel container.LaunchSelector
	for rows.Next() {
		var m database.Media
		if scanErr := rows.Scan(
			&m.DBID, &m.MediaTitleDBID, &m.SystemDBID, &m.Path, &m.ParentDir, &m.IsMissing,
		); scanErr != nil {
			return nil, fmt.Errorf("failed to scan disc set folder: %w", scanErr)
		}
		sel.Add(&m)
		if sel.DiscSetRuledOut() {
			return nil, nil
		}
		out = append(out, m)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("failed to read disc set folder rows: %w", rowsErr)
	}
	// A cue sheet and its tracks share a title too, but the sheet stands for
	// them all, which only the whole folder shows.
	if !sel.MultiDisc() {
		return nil, nil
	}
	return out, nil
}

// MatchMediaTagFilters implements MediaDBI. It applies the same tag filter
// SQL as search and browse, so title tags, credit filters and deprecated tag
// spellings match here exactly as they do there.
func (db *MediaDB) MatchMediaTagFilters(
	ctx context.Context, mediaDBIDs []int64, filters []zapscript.TagFilter,
) (map[int64]struct{}, error) {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return nil, ErrNullSQL
	}
	ids := dedupeInt64s(mediaDBIDs)
	matched := make(map[int64]struct{}, len(ids))
	if len(ids) == 0 {
		return matched, nil
	}
	tagClauses, tagArgs := buildCandidateTagFilterSQL(filters)
	for chunk := range slices.Chunk(ids, batchLookupIDsPerQuery) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("match media tag filters interrupted: %w", ctxErr)
		}
		if err := matchMediaTagFiltersChunk(ctx, sqlDB, chunk, tagClauses, tagArgs, matched); err != nil {
			return nil, err
		}
	}
	return matched, nil
}

func matchMediaTagFiltersChunk(
	ctx context.Context, sqlDB *sql.DB, ids []int64, tagClauses []string, tagArgs []any,
	matched map[int64]struct{},
) error {
	clauses := make([]string, 0, len(tagClauses)+1)
	clauses = append(clauses, "Media.DBID IN ("+prepareVariadic("?", ",", len(ids))+")")
	clauses = append(clauses, tagClauses...)
	args := make([]any, 0, len(ids)+len(tagArgs))
	args = append(args, int64Args(ids)...)
	args = append(args, tagArgs...)
	//nolint:gosec // Safe: clauses hold only placeholders and fixed SQL.
	rows, err := sqlDB.QueryContext(ctx,
		"SELECT Media.DBID FROM Media WHERE "+strings.Join(clauses, " AND "), args...)
	if err != nil {
		return fmt.Errorf("failed to match media tag filters: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return fmt.Errorf("failed to scan matched media: %w", scanErr)
		}
		matched[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to read matched media: %w", err)
	}
	return nil
}

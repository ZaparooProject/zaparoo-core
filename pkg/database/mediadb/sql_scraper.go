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
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/rs/zerolog/log"
)

// FindMediaBySystemAndPath returns the Media row for the given system and path,
// or nil, nil when not found.
func (db *MediaDB) FindMediaBySystemAndPath(
	ctx context.Context, systemDBID int64, path string,
) (*database.Media, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	// Media.Path is stored canonically by the indexing pipeline
	// (pathutil.CanonicalMediaPath in mediascanner), so an exact match has to
	// normalize the caller's path too. On Windows a native path arrives with
	// backslashes and would never match.
	path = pathutil.CanonicalMediaPath(path)

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND Path = ?
		LIMIT 1
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare FindMediaBySystemAndPath: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var row database.Media
	err = stmt.QueryRowContext(ctx, systemDBID, path).Scan(
		&row.DBID,
		&row.MediaTitleDBID,
		&row.SystemDBID,
		&row.Path,
		&row.ParentDir,
		&row.IsMissing,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // sql.ErrNoRows means not found; nil result is the "not found" sentinel
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan FindMediaBySystemAndPath: %w", err)
	}
	return &row, nil
}

// FindMediaBySystemAndPaths returns the indexed media of one system for the
// given paths, keyed by path. The paths come from a user-sized list (every
// media user data row of a system, say), so they are queried in chunks that
// stay under SQLite's variable limit.
// FindMediaPathIgnoringCase implements MediaDBI. The Path indexes collate by
// byte, so this reads every path of the system (or of the library) from an
// index and compares each one; callers reach for it only after an exact
// lookup has missed.
func (db *MediaDB) FindMediaPathIgnoringCase(
	ctx context.Context, systemDBID int64, path string,
) (spelled string, found bool, err error) {
	conn := db.sql.Load()
	if conn == nil {
		return "", false, ErrNullSQL
	}
	path = pathutil.CanonicalMediaPath(path)
	query := `SELECT Path FROM Media WHERE IsMissing = 0 AND Path = ? COLLATE NOCASE LIMIT 2`
	args := []any{path}
	if systemDBID != 0 {
		query = `SELECT Path FROM Media WHERE SystemDBID = ? AND IsMissing = 0 AND Path = ? COLLATE NOCASE LIMIT 2`
		args = []any{systemDBID, path}
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return "", false, fmt.Errorf("failed to find media path ignoring case: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var matches []string
	for rows.Next() {
		var match string
		if scanErr := rows.Scan(&match); scanErr != nil {
			return "", false, fmt.Errorf("failed to scan media path: %w", scanErr)
		}
		matches = append(matches, match)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return "", false, fmt.Errorf("failed to read media paths: %w", rowsErr)
	}
	if len(matches) != 1 {
		return "", false, nil
	}
	return matches[0], true, nil
}

// FindMediaPathByPrefix implements MediaDBI. The prefix is an index range on
// Path, so the cost does not depend on the size of the library.
func (db *MediaDB) FindMediaPathByPrefix(ctx context.Context, prefix string) (path string, found bool, err error) {
	conn := db.sql.Load()
	if conn == nil {
		return "", false, ErrNullSQL
	}
	upper := stringPrefixUpperBound(prefix)
	if upper == "" {
		return "", false, nil
	}
	rows, err := conn.QueryContext(ctx,
		`SELECT Path FROM Media WHERE Path >= ? AND Path < ? AND IsMissing = 0 LIMIT 2`, prefix, upper)
	if err != nil {
		return "", false, fmt.Errorf("failed to find media path by prefix: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var matches []string
	for rows.Next() {
		var match string
		if scanErr := rows.Scan(&match); scanErr != nil {
			return "", false, fmt.Errorf("failed to scan media path: %w", scanErr)
		}
		matches = append(matches, match)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return "", false, fmt.Errorf("failed to read media paths: %w", rowsErr)
	}
	if len(matches) != 1 {
		return "", false, nil
	}
	return matches[0], true, nil
}

func (db *MediaDB) FindMediaBySystemAndPaths(
	ctx context.Context, systemDBID int64, paths []string,
) (map[string]database.Media, error) {
	results := make(map[string]database.Media, len(paths))
	if len(paths) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	// One placeholder is spent on the system, so the rest is what a chunk holds.
	chunkSize := sqliteMaxParams - 1
	for start := 0; start < len(paths); start += chunkSize {
		chunk := paths[start:min(start+chunkSize, len(paths))]
		if err := db.findMediaBySystemAndPathChunk(ctx, systemDBID, chunk, results); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (db *MediaDB) findMediaBySystemAndPathChunk(
	ctx context.Context, systemDBID int64, paths []string, results map[string]database.Media,
) error {
	// The caller chunks to this bound; checking it here keeps the allocation
	// and the placeholder count visibly within SQLite's limit.
	if len(paths) >= sqliteMaxParams {
		return fmt.Errorf("path chunk of %d exceeds %d parameters", len(paths), sqliteMaxParams-1)
	}
	args := make([]any, 0, len(paths)+1)
	args = append(args, systemDBID)
	for _, path := range paths {
		args = append(args, path)
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND Path IN (`+prepareVariadic("?", ",", len(paths))+`)
	`, args...)
	if err != nil {
		return fmt.Errorf("failed to query FindMediaBySystemAndPaths: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	for rows.Next() {
		var row database.Media
		if err := rows.Scan(
			&row.DBID,
			&row.MediaTitleDBID,
			&row.SystemDBID,
			&row.Path,
			&row.ParentDir,
			&row.IsMissing,
		); err != nil {
			return fmt.Errorf("failed to scan FindMediaBySystemAndPaths: %w", err)
		}
		results[row.Path] = row
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to read FindMediaBySystemAndPaths: %w", err)
	}
	return nil
}

func (db *MediaDB) FindMediaIDsByPaths(
	ctx context.Context, paths []string,
) ([]database.MediaPathID, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	uniquePaths := make([]string, 0, len(paths))
	seenPaths := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if _, ok := seenPaths[path]; ok {
			continue
		}
		seenPaths[path] = struct{}{}
		uniquePaths = append(uniquePaths, path)
	}

	results := make([]database.MediaPathID, 0, len(uniquePaths))
	for start := 0; start < len(uniquePaths); start += sqliteMaxParams {
		end := min(start+sqliteMaxParams, len(uniquePaths))
		batchResults, err := findMediaIDsByPathBatch(ctx, db.sql.Load(), uniquePaths[start:end])
		if err != nil {
			return nil, err
		}
		results = append(results, batchResults...)
	}
	return results, nil
}

func findMediaIDsByPathBatch(ctx context.Context, db sqlQueryable, paths []string) ([]database.MediaPathID, error) {
	args := make([]any, 0, len(paths))
	for _, path := range paths {
		args = append(args, path)
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.QueryContext(ctx, `
		SELECT s.SystemID, m.Path, m.DBID, m.MediaTitleDBID
		FROM Media m
		INNER JOIN Systems s ON m.SystemDBID = s.DBID
		WHERE m.Path IN (`+prepareVariadic("?", ",", len(paths))+`)
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query FindMediaIDsByPaths: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	results := make([]database.MediaPathID, 0, len(paths))
	for rows.Next() {
		var row database.MediaPathID
		if err := rows.Scan(&row.SystemID, &row.Path, &row.DBID, &row.MediaTitleDBID); err != nil {
			return nil, fmt.Errorf("failed to scan FindMediaIDsByPaths: %w", err)
		}
		results = append(results, row)
	}
	return results, rows.Err()
}

// FindSingleContainerLaunchMediaBySystemID implements MediaDBI. Title
// resolution holds a system ID rather than a system row, so it cannot call
// FindSingleContainerLaunchMedia directly. Doing the lookup here keeps that
// caller free of system rows entirely.
func (db *MediaDB) FindSingleContainerLaunchMediaBySystemID(
	ctx context.Context, systemID, containerPath string,
) (*database.Media, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	system, err := db.FindSystemBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up system %q: %w", systemID, err)
	}

	return db.FindSingleContainerLaunchMedia(ctx, system.DBID, containerPath)
}

func (db *MediaDB) FindSingleContainerLaunchMedia(
	ctx context.Context, systemDBID int64, containerPath string,
) (*database.Media, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	prefix := strings.TrimRight(containerPath, "/") + "/"
	hasNested, err := containerHasNestedMedia(ctx, db.sql.Load(), systemDBID, prefix)
	if err != nil {
		return nil, err
	}
	if hasNested {
		return nil, nil //nolint:nilnil // nested containers remain browseable, not launch aliases
	}

	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND IsMissing = 0 AND ParentDir = ?
		ORDER BY Path ASC, DBID ASC
	`, systemDBID, prefix)
	if err != nil {
		return nil, fmt.Errorf("failed to query FindSingleContainerLaunchMedia: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	var matches []database.Media
	for rows.Next() {
		var row database.Media
		if scanErr := rows.Scan(
			&row.DBID,
			&row.MediaTitleDBID,
			&row.SystemDBID,
			&row.Path,
			&row.ParentDir,
			&row.IsMissing,
		); scanErr != nil {
			return nil, fmt.Errorf("failed to scan FindSingleContainerLaunchMedia: %w", scanErr)
		}
		matches = append(matches, row)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("failed to iterate FindSingleContainerLaunchMedia: %w", rowsErr)
	}
	return container.SelectLaunchMedia(matches), nil
}

func containerHasNestedMedia(ctx context.Context, db sqlQueryable, systemDBID int64, prefix string) (bool, error) {
	upper := stringPrefixUpperBound(prefix)
	query := `
		SELECT 1
		FROM Media
		WHERE SystemDBID = ? AND IsMissing = 0 AND Path >= ? AND Path < ? AND ParentDir != ?
		LIMIT 1
	`
	args := []any{systemDBID, prefix, upper, prefix}
	if upper == "" {
		query = `
			SELECT 1
			FROM Media
			WHERE SystemDBID = ? AND IsMissing = 0 AND Path >= ?
				AND substr(Path, 1, length(?)) = ? AND ParentDir != ?
			LIMIT 1
		`
		args = []any{systemDBID, prefix, prefix, prefix, prefix}
	}

	var exists int
	err := db.QueryRowContext(ctx, query, args...).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to check nested container media: %w", err)
	}
	return true, nil
}

func stringPrefixUpperBound(prefix string) string {
	if prefix == "" {
		return ""
	}
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] != 0xff {
			b[i]++
			return string(b[:i+1])
		}
	}
	return ""
}

// FindMediaBySystemAndPathFold returns the Media row for the given system and
// path using a case-insensitive path comparison, or nil, nil when not found.
// LOWER() in SQLite covers ASCII only, which is sufficient for filesystem paths.
func (db *MediaDB) FindMediaBySystemAndPathFold(
	ctx context.Context, systemDBID int64, path string,
) (*database.Media, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	// Media.Path is stored canonically by the indexing pipeline
	// (pathutil.CanonicalMediaPath in mediascanner), so an exact match has to
	// normalize the caller's path too. On Windows a native path arrives with
	// backslashes and would never match.
	path = pathutil.CanonicalMediaPath(path)

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND LOWER(Path) = LOWER(?)
		LIMIT 1
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare FindMediaBySystemAndPathFold: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var row database.Media
	err = stmt.QueryRowContext(ctx, systemDBID, path).Scan(
		&row.DBID,
		&row.MediaTitleDBID,
		&row.SystemDBID,
		&row.Path,
		&row.ParentDir,
		&row.IsMissing,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // sql.ErrNoRows means not found; nil result is the "not found" sentinel
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan FindMediaBySystemAndPathFold: %w", err)
	}
	return &row, nil
}

// FindMediaBySystemAndPathSuffix returns all Media rows for the given system
// whose Path ends with "/" + filename. LIKE wildcards in the filename are
// escaped so a literal '%' or '_' in the name does not expand.
func (db *MediaDB) FindMediaBySystemAndPathSuffix(
	ctx context.Context, systemDBID int64, filename string,
) ([]database.Media, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filename)
	pattern := "%/" + escaped
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND Path LIKE ? ESCAPE '\'
	`, systemDBID, pattern)
	if err != nil {
		return nil, fmt.Errorf("failed to query FindMediaBySystemAndPathSuffix: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	var result []database.Media
	for rows.Next() {
		var row database.Media
		if err := rows.Scan(
			&row.DBID,
			&row.MediaTitleDBID,
			&row.SystemDBID,
			&row.Path,
			&row.ParentDir,
			&row.IsMissing,
		); err != nil {
			return nil, fmt.Errorf("failed to scan FindMediaBySystemAndPathSuffix: %w", err)
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// MediaHasTag returns true when the given Media record has a tag matching the
// "type:value" string tagValue. The string is split on the first colon: everything
// before the colon is matched against TagTypes.Type, everything after is matched
// against Tags.Tag (padded and unpadded forms are both checked).
func (db *MediaDB) MediaHasTag(ctx context.Context, mediaDBID int64, tagValue string) (bool, error) {
	if db.sql.Load() == nil {
		return false, ErrNullSQL
	}

	idx := strings.Index(tagValue, ":")
	if idx < 0 {
		return false, fmt.Errorf("MediaHasTag: tagValue %q is malformed — expected \"type:value\" format", tagValue)
	}

	tagType := tagValue[:idx]
	tagPart := tagValue[idx+1:]
	padded := tags.PadTagValue(tagPart)

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT 1
		FROM MediaTags mt
		JOIN Tags t ON mt.TagDBID = t.DBID
		JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		WHERE mt.MediaDBID = ?
		  AND tt.Type = ?
		  AND (t.Tag = ? OR t.Tag = ?)
		LIMIT 1
	`)
	if err != nil {
		return false, fmt.Errorf("failed to prepare MediaHasTag: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var found int
	err = stmt.QueryRowContext(ctx, mediaDBID, tagType, tagPart, padded).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to scan MediaHasTag: %w", err)
	}
	return found == 1, nil
}

// GetScrapedMediaCount returns the number of distinct media rows marked as
// successfully scraped by the given scraper.
func (db *MediaDB) GetScrapedMediaCount(ctx context.Context, scraperID string) (int, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}

	tagDBIDs, err := findScraperSentinelTagDBIDs(
		ctx, db.sql.Load(), string(tags.ScraperType(scraperID)), string(tags.TagScraperScraped),
	)
	if err != nil {
		return 0, fmt.Errorf("failed to find scraper sentinel tag for scraper %q: %w", scraperID, err)
	}
	count, err := countMediaTagsForTagDBIDs(ctx, db.sql.Load(), tagDBIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to count scraped media for scraper %q: %w", scraperID, err)
	}
	return count, nil
}

// GetTotalScrapedMediaCount returns the number of distinct media rows marked
// as successfully scraped by any scraper sentinel tag.
func (db *MediaDB) GetTotalScrapedMediaCount(ctx context.Context) (int, error) {
	if db.sql.Load() == nil {
		return 0, ErrNullSQL
	}

	tagDBIDs, err := findAllScraperSentinelTagDBIDs(ctx, db.sql.Load())
	if err != nil {
		return 0, fmt.Errorf("failed to find scraper sentinel tags: %w", err)
	}
	count, err := countMediaTagsForTagDBIDs(ctx, db.sql.Load(), tagDBIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to count scraped media: %w", err)
	}
	return count, nil
}

// GetStoredScrapedMediaCount returns the persisted scraped-media count for
// scraperID, or the total across scrapers when scraperID is empty. ok is false
// when no count has been stored yet. It reads one DBConfig row, so it cannot
// time out the way a live count can.
func (db *MediaDB) GetStoredScrapedMediaCount(ctx context.Context, scraperID string) (count int, ok bool, err error) {
	if db.sql.Load() == nil {
		return 0, false, ErrNullSQL
	}
	return sqlGetStoredScrapedCount(ctx, db.sql.Load(), scraperID)
}

// RefreshScrapedMediaCounts recomputes the scraped-media counts and persists
// them so they stay available across restarts and slow count queries.
func (db *MediaDB) RefreshScrapedMediaCounts(ctx context.Context) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	return sqlRefreshScrapedCounts(ctx, db.conn())
}

// GetScrapedMediaIDs returns media DBIDs in systemDBID already marked as scraped
// by scraperID.
func (db *MediaDB) GetScrapedMediaIDs(
	ctx context.Context, scraperID string, systemDBID int64,
) (map[int64]struct{}, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	tagDBIDs, err := findScraperSentinelTagDBIDs(
		ctx, db.sql.Load(), string(tags.ScraperType(scraperID)), string(tags.TagScraperScraped),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to find scraper sentinel tag for scraper %q: %w", scraperID, err)
	}
	mediaIDs, err := getMediaIDsForTagDBIDs(ctx, db.sql.Load(), systemDBID, tagDBIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to query scraped media IDs for scraper %q: %w", scraperID, err)
	}
	return mediaIDs, nil
}

// GetScrapeRunMediaIDs returns media DBIDs in systemDBID completed during a
// specific persisted scraper run.
func (db *MediaDB) GetScrapeRunMediaIDs(
	ctx context.Context, scraperID, runID string, systemDBID int64,
) (map[int64]struct{}, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	if runID == "" {
		return map[int64]struct{}{}, nil
	}

	tagDBIDs, err := findScraperSentinelTagDBIDs(ctx, db.sql.Load(), string(tags.ScraperRunType(scraperID)), runID)
	if err != nil {
		return nil, fmt.Errorf("failed to find scraper run tag for scraper %q run %q: %w", scraperID, runID, err)
	}
	mediaIDs, err := getMediaIDsForTagDBIDs(ctx, db.sql.Load(), systemDBID, tagDBIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to query scrape run media IDs for scraper %q run %q: %w", scraperID, runID, err)
	}
	return mediaIDs, nil
}

// ClearScrapeRunMarkers removes per-run completion markers after a scraper
// operation reaches a terminal state.
func (db *MediaDB) ClearScrapeRunMarkers(ctx context.Context, scraperID, runID string) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	if runID == "" {
		return nil
	}

	tagDBIDs, err := findScraperSentinelTagDBIDs(ctx, db.sql.Load(), string(tags.ScraperRunType(scraperID)), runID)
	if err != nil {
		return fmt.Errorf("failed to find scraper run tag for scraper %q run %q: %w", scraperID, runID, err)
	}
	if len(tagDBIDs) == 0 {
		return nil
	}
	// The markers are counted in SystemTagsCache like any other tag, so the
	// systems holding them need a tag cache refresh once they are gone.
	systemIDs, err := systemIDsForMediaTagDBIDs(ctx, db.sql.Load(), tagDBIDs)
	if err != nil {
		return fmt.Errorf("failed to find systems for scraper %q run %q markers: %w", scraperID, runID, err)
	}
	if err := clearMediaTagsForTagDBIDs(ctx, db.sql.Load(), tagDBIDs); err != nil {
		return err
	}
	db.addScrapeTagSystems(systemIDs)
	return nil
}

func systemIDsForMediaTagDBIDs(ctx context.Context, db *sql.DB, tagDBIDs []int64) ([]string, error) {
	args := make([]any, 0, len(tagDBIDs))
	for _, tagDBID := range tagDBIDs {
		args = append(args, tagDBID)
	}
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	rows, err := db.QueryContext(ctx, `
		SELECT SystemID FROM Systems
		WHERE DBID IN (
			SELECT m.SystemDBID
			FROM MediaTags mt
			JOIN Media m ON m.DBID = mt.MediaDBID
			WHERE mt.TagDBID IN (`+prepareVariadic("?", ",", len(tagDBIDs))+`)
		)`, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query systems for tag DBIDs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	systemIDs := make([]string, 0)
	for rows.Next() {
		var systemID string
		if err := rows.Scan(&systemID); err != nil {
			return nil, fmt.Errorf("failed to scan system for tag DBIDs: %w", err)
		}
		systemIDs = append(systemIDs, systemID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate systems for tag DBIDs: %w", err)
	}
	return systemIDs, nil
}

func getMediaIDsForTagDBIDs(
	ctx context.Context, db *sql.DB, systemDBID int64, tagDBIDs []int64,
) (map[int64]struct{}, error) {
	if len(tagDBIDs) == 0 {
		return map[int64]struct{}{}, nil
	}

	placeholders := prepareVariadic("?", ",", len(tagDBIDs))
	args := make([]any, 0, len(tagDBIDs)+1)
	args = append(args, systemDBID)
	for _, tagDBID := range tagDBIDs {
		args = append(args, tagDBID)
	}

	selectClause := "SELECT m.DBID"
	if len(tagDBIDs) > 1 {
		selectClause = "SELECT DISTINCT m.DBID"
	}
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	query := selectClause + `
		FROM Media m INDEXED BY sqlite_autoindex_Media_1
		CROSS JOIN MediaTags mt
		WHERE m.SystemDBID = ?
		  AND mt.MediaDBID = m.DBID
		  AND mt.TagDBID IN (` + placeholders + `)`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query media IDs for tag DBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	mediaIDs := make(map[int64]struct{})
	for rows.Next() {
		var mediaDBID int64
		if err := rows.Scan(&mediaDBID); err != nil {
			return nil, fmt.Errorf("failed to scan tagged media ID: %w", err)
		}
		mediaIDs[mediaDBID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate tagged media IDs: %w", err)
	}
	return mediaIDs, nil
}

func clearMediaTagsForTagDBIDs(ctx context.Context, db *sql.DB, tagDBIDs []int64) error {
	if len(tagDBIDs) == 0 {
		return nil
	}

	placeholders := prepareVariadic("?", ",", len(tagDBIDs))
	args := make([]any, 0, len(tagDBIDs))
	for _, tagDBID := range tagDBIDs {
		args = append(args, tagDBID)
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	if _, err := db.ExecContext(ctx, `DELETE FROM MediaTags WHERE TagDBID IN (`+placeholders+`)`, args...); err != nil {
		return fmt.Errorf("failed to delete media tag links: %w", err)
	}
	// The tags removed here are scrape run markers, which the canonical
	// vocabulary never holds, so its seeding stamp stays valid. Dropping it
	// after every scrape made the next index seed and prune the whole
	// vocabulary again: 6 s of each update on the MiSTer test device.
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	if _, err := db.ExecContext(ctx, `
		DELETE FROM Tags
		WHERE DBID IN (`+placeholders+`)
		  AND NOT EXISTS (SELECT 1 FROM MediaTags WHERE MediaTags.TagDBID = Tags.DBID)
	`, args...); err != nil {
		return fmt.Errorf("failed to delete unreferenced tags: %w", err)
	}
	return nil
}

func findScraperSentinelTagDBIDs(ctx context.Context, db sqlQueryable, scraperType, tagValue string) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT t.DBID
		FROM Tags t
		JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		WHERE tt.Type = ? AND t.Tag = ?
		ORDER BY t.DBID
	`, scraperType, tagValue)
	if err != nil {
		return nil, fmt.Errorf("failed to query scraper sentinel tag DBIDs: %w", err)
	}
	return scanInt64Rows(rows, "scraper sentinel tag DBID")
}

func findAllScraperSentinelTagDBIDs(ctx context.Context, db sqlQueryable) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT t.DBID
		FROM Tags t
		JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		WHERE tt.Type LIKE 'scraper.%' AND t.Tag = ?
		ORDER BY t.DBID
	`, string(tags.TagScraperScraped))
	if err != nil {
		return nil, fmt.Errorf("failed to query scraper sentinel tag DBIDs: %w", err)
	}
	return scanInt64Rows(rows, "scraper sentinel tag DBID")
}

func countMediaTagsForTagDBIDs(ctx context.Context, db sqlQueryable, tagDBIDs []int64) (int, error) {
	if len(tagDBIDs) == 0 {
		return 0, nil
	}
	if len(tagDBIDs) == 1 {
		var count int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM MediaTags WHERE TagDBID = ?`, tagDBIDs[0],
		).Scan(&count); err != nil {
			return 0, fmt.Errorf("failed to count media tag rows: %w", err)
		}
		return count, nil
	}

	placeholders := prepareVariadic("?", ",", len(tagDBIDs))
	args := make([]any, 0, len(tagDBIDs))
	for _, tagDBID := range tagDBIDs {
		args = append(args, tagDBID)
	}
	var count int
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	query := `SELECT COUNT(DISTINCT MediaDBID) FROM MediaTags WHERE TagDBID IN (` + placeholders + `)`
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count media tag rows: %w", err)
	}
	return count, nil
}

func forEachMediaTitleBySystemDBID(
	queryCtx, cancelCtx context.Context, db *sql.DB, systemDBID int64, fn func(*database.MediaTitle) error,
) error {
	linkFilter, err := titleLinkFilter(queryCtx, db, "MediaTitles")
	if err != nil {
		return err
	}
	//nolint:gosec // linkFilter is a fixed predicate.
	rows, err := db.QueryContext(queryCtx, `
		SELECT DBID, SystemDBID, Slug, Name
		FROM MediaTitles
		WHERE SystemDBID = ?`+linkFilter+`
	`, systemDBID)
	if err != nil {
		return fmt.Errorf("failed to query media titles by system DBID: %w", err)
	}
	return scanMediaTitleRows(cancelCtx, rows, fn)
}

// scanMediaTitleRows feeds (DBID, SystemDBID, Slug, Name) rows to fn, checking
// cancelCtx between rows, and closes rows.
func scanMediaTitleRows(cancelCtx context.Context, rows *sql.Rows, fn func(*database.MediaTitle) error) error {
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	var title database.MediaTitle
	for n := 1; rows.Next(); n++ {
		if n%streamCancelCheckInterval == 0 {
			if err := cancelCtx.Err(); err != nil {
				return err //nolint:wrapcheck // callers match context errors directly
			}
		}
		if err := rows.Scan(&title.DBID, &title.SystemDBID, &title.Slug, &title.Name); err != nil {
			return fmt.Errorf("failed to scan media title: %w", err)
		}
		if err := fn(&title); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate media titles: %w", err)
	}
	return nil
}

func scanInt64Rows(rows *sql.Rows, label string) ([]int64, error) {
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Str("label", label).Msg("failed to close rows")
		}
	}()
	var values []int64
	for rows.Next() {
		var value int64
		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("failed to scan %s: %w", label, err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate %s rows: %w", label, err)
	}
	return values, nil
}

// UpsertMediaTags writes tags to MediaTags for a specific Media row, respecting
// TagTypes.IsExclusive: exclusive types delete existing tags of that type first;
// additive types use INSERT OR IGNORE.
func (db *MediaDB) UpsertMediaTags(ctx context.Context, mediaDBID int64, tagInfos []database.TagInfo) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	err := upsertTags(ctx, db.sql.Load(), tagInfos, func(tx *sql.Tx, typeDBID int64) error {
		_, err := tx.ExecContext(ctx,
			`DELETE FROM MediaTags WHERE MediaDBID = ? AND TagDBID IN (SELECT DBID FROM Tags WHERE TypeDBID = ?)`,
			mediaDBID, typeDBID,
		)
		if err != nil {
			return fmt.Errorf("failed to delete media tags for type: %w", err)
		}
		return nil
	}, func(tx *sql.Tx, tagDBID int64) error {
		_, err := tx.ExecContext(ctx, insertMediaTagSQL, mediaDBID, tagDBID)
		if err != nil {
			return fmt.Errorf("failed to insert media tag link: %w", err)
		}
		return nil
	})
	if err == nil {
		db.browseListings.ClearTagFiltered()
	}
	return err
}

// UpsertMediaTitleTags writes tags to MediaTitleTags for a specific MediaTitle row.
func (db *MediaDB) UpsertMediaTitleTags(ctx context.Context, mediaTitleDBID int64, tagInfos []database.TagInfo) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	err := upsertTags(ctx, db.sql.Load(), tagInfos, func(tx *sql.Tx, typeDBID int64) error {
		const q = `DELETE FROM MediaTitleTags` +
			` WHERE MediaTitleDBID = ? AND TagDBID IN (SELECT DBID FROM Tags WHERE TypeDBID = ?)`
		_, err := tx.ExecContext(ctx, q, mediaTitleDBID, typeDBID)
		if err != nil {
			return fmt.Errorf("failed to delete media title tags for type: %w", err)
		}
		return nil
	}, func(tx *sql.Tx, tagDBID int64) error {
		_, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)`,
			mediaTitleDBID, tagDBID,
		)
		if err != nil {
			return fmt.Errorf("failed to insert media title tag link: %w", err)
		}
		return nil
	})
	if err == nil {
		db.browseListings.ClearTagFiltered()
	}
	return err
}

const (
	sqliteMaxParams            = 999
	bulkTagInsertRowsPerStmt   = 400
	bulkPropUpsertRowsPerStmt  = 200
	bulkDeleteEntityIDsPerStmt = sqliteMaxParams - 1
	// batchLookupIDsPerQuery bounds the IDs in one IN list for the shared
	// by-ID lookups, and aliasCandidatesPerQuery the candidate directories in
	// one ParentDir scan. A browse page size is client-supplied, so without
	// these a page of a thousand container directories builds a single query
	// that outlives the request budget.
	batchLookupIDsPerQuery  = 200
	aliasCandidatesPerQuery = 200
	// aliasStreamMinFiles is the file count above which a singleton alias
	// candidate is read on its own with an early stop.
	aliasStreamMinFiles = 32
)

// scrapeLinkStats counts the statements and rows of one tag link table.
type scrapeLinkStats struct {
	Deletes          int
	InsertRows       int
	InsertStatements int
}

// scrapePropStats counts the statements of one property table and the rows
// they changed.
type scrapePropStats struct {
	ChangedRows int
	Statements  int
}

// scrapeBatchSQLStats describes one ApplyScrapeResults call for the debug log:
// what it wrote, and where its time went, including the work that follows the
// commit.
type scrapeBatchSQLStats struct {
	// Duration is the time spent in the batch's statements.
	Duration       time.Duration
	Begin          time.Duration
	Commit         time.Duration
	ChangeTracking time.Duration
	Disambiguation time.Duration
	TitleTags      scrapeLinkStats
	MediaTags      scrapeLinkStats
	Sentinels      scrapeLinkStats
	TitleProps     scrapePropStats
	MediaProps     scrapePropStats
	Targets        int
	// ExistenceQueries counts the lookups a fill-missing batch makes for
	// exclusive tag types already stored.
	ExistenceQueries     int
	DisambiguationTitles int
	FillMissing          bool
	// PerTarget is set when a batch mixing fill-missing and ordinary writes
	// was applied one target at a time.
	PerTarget bool
}

type tagTypeEntry struct {
	dbid        int64
	isExclusive bool
}

type tagTypeGroup struct {
	tags        []database.TagInfo
	dbid        int64
	isExclusive bool
}

type tagCacheKey struct {
	tag      string
	typeDBID int64
}

type scrapeWriteTxContext struct {
	tx                        *sql.Tx
	tagTypes                  map[string]tagTypeEntry
	tags                      map[tagCacheKey]int64
	propertyTypeTags          map[string]int64
	changedImageMediaIDs      map[int64]struct{}
	changedImageMediaTitleIDs map[int64]struct{}
}

func newScrapeWriteTxContext(tx *sql.Tx) *scrapeWriteTxContext {
	return &scrapeWriteTxContext{
		tx:                        tx,
		tagTypes:                  make(map[string]tagTypeEntry),
		tags:                      make(map[tagCacheKey]int64),
		propertyTypeTags:          make(map[string]int64),
		changedImageMediaIDs:      make(map[int64]struct{}),
		changedImageMediaTitleIDs: make(map[int64]struct{}),
	}
}

func isImageProperty(typeTag string) bool {
	return strings.HasPrefix(typeTag, "property:image-")
}

func (c *scrapeWriteTxContext) resolveTagType(
	ctx context.Context, tagType string,
) (typeDBID int64, isExclusive bool, err error) {
	if cached, ok := c.tagTypes[tagType]; ok {
		return cached.dbid, cached.isExclusive, nil
	}
	if !tags.IsKnownType(tags.TagType(tagType)) {
		return 0, false, fmt.Errorf("%w: %q", tags.ErrUnknownTagType, tagType)
	}

	err = c.tx.QueryRowContext(ctx,
		`SELECT DBID, IsExclusive FROM TagTypes WHERE Type = ? LIMIT 1`,
		tagType,
	).Scan(&typeDBID, &isExclusive)
	if errors.Is(err, sql.ErrNoRows) {
		_, insertErr := c.tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO TagTypes (Type, IsExclusive) VALUES (?, 0)`,
			tagType,
		)
		if insertErr != nil {
			return 0, false, fmt.Errorf("failed to auto-create tag type %q: %w", tagType, insertErr)
		}
		err = c.tx.QueryRowContext(ctx,
			`SELECT DBID, IsExclusive FROM TagTypes WHERE Type = ? LIMIT 1`,
			tagType,
		).Scan(&typeDBID, &isExclusive)
	}
	if err != nil {
		return 0, false, fmt.Errorf("failed to look up tag type %q: %w", tagType, err)
	}

	c.tagTypes[tagType] = tagTypeEntry{dbid: typeDBID, isExclusive: isExclusive}
	return typeDBID, isExclusive, nil
}

func (c *scrapeWriteTxContext) resolveTag(
	ctx context.Context, typeDBID int64, typeName, tagValue, displayName string,
) (int64, error) {
	if err := tags.ValidateTagValue(tags.TagType(typeName), tagValue); err != nil {
		return 0, fmt.Errorf("resolve tag: %w", err)
	}
	key := tagCacheKey{typeDBID: typeDBID, tag: tagValue}
	if cached, ok := c.tags[key]; ok {
		if err := c.setTagDisplayName(ctx, cached, displayName); err != nil {
			return 0, err
		}
		return cached, nil
	}

	var tagDBID int64
	err := c.tx.QueryRowContext(ctx,
		`SELECT DBID FROM Tags WHERE TypeDBID = ? AND Tag = ? LIMIT 1`,
		typeDBID, tagValue,
	).Scan(&tagDBID)
	if errors.Is(err, sql.ErrNoRows) {
		if _, insertErr := c.tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO Tags (TypeDBID, Tag, DisplayName) VALUES (?, ?, ?)`,
			typeDBID, tagValue, displayName,
		); insertErr != nil {
			return 0, fmt.Errorf("failed to insert tag %q:%q: %w", typeName, tagValue, insertErr)
		}
		if err = c.tx.QueryRowContext(ctx,
			`SELECT DBID FROM Tags WHERE TypeDBID = ? AND Tag = ? LIMIT 1`,
			typeDBID, tagValue,
		).Scan(&tagDBID); err != nil {
			return 0, fmt.Errorf("failed to re-query tag DBID for %q:%q: %w", typeName, tagValue, err)
		}
	} else if err != nil {
		return 0, fmt.Errorf("failed to look up tag DBID for %q:%q: %w", typeName, tagValue, err)
	}

	if err := c.setTagDisplayName(ctx, tagDBID, displayName); err != nil {
		return 0, err
	}
	c.tags[key] = tagDBID
	return tagDBID, nil
}

func (c *scrapeWriteTxContext) setTagDisplayName(ctx context.Context, tagDBID int64, displayName string) error {
	if displayName == "" {
		return nil
	}
	if _, err := c.tx.ExecContext(ctx,
		`UPDATE Tags SET DisplayName = ? WHERE DBID = ? AND DisplayName = ''`, displayName, tagDBID,
	); err != nil {
		return fmt.Errorf("failed to update tag display name: %w", err)
	}
	return nil
}

func (c *scrapeWriteTxContext) resolvePropertyTypeTag(ctx context.Context, typeTag string) (int64, error) {
	if cached, ok := c.propertyTypeTags[typeTag]; ok {
		return cached, nil
	}
	tagDBID, err := ensurePropertyTypeTag(ctx, c.tx, typeTag)
	if err != nil {
		return 0, err
	}
	c.propertyTypeTags[typeTag] = tagDBID
	return tagDBID, nil
}

func preloadScrapeWriteLookupCache(
	ctx context.Context, writeCtx *scrapeWriteTxContext, targets []database.ScrapeWriteTarget,
) error {
	tagTypes := make(map[string]struct{})
	propertyTypeTags := make(map[string]struct{})
	for _, target := range targets {
		write := target.Write
		for _, tag := range write.MediaTags {
			tagTypes[tag.Type] = struct{}{}
		}
		for _, tag := range write.TitleTags {
			tagTypes[tag.Type] = struct{}{}
		}
		if write.Sentinel.Type != "" {
			tagTypes[write.Sentinel.Type] = struct{}{}
		}
		for _, prop := range write.MediaProps {
			propertyTypeTags[prop.TypeTag] = struct{}{}
		}
		for _, prop := range write.TitleProps {
			propertyTypeTags[prop.TypeTag] = struct{}{}
		}
	}
	for typeTag := range propertyTypeTags {
		idx := strings.Index(typeTag, ":")
		if idx < 0 {
			return fmt.Errorf("property type tag %q is not in type:value format", typeTag)
		}
		tagTypes[typeTag[:idx]] = struct{}{}
	}
	if err := preloadTagTypes(ctx, writeCtx, tagTypes); err != nil {
		return err
	}
	if err := preloadWriteTags(ctx, writeCtx, targets); err != nil {
		return err
	}
	return preloadPropertyTypeTags(ctx, writeCtx, propertyTypeTags)
}

func preloadTagTypes(ctx context.Context, writeCtx *scrapeWriteTxContext, tagTypes map[string]struct{}) error {
	missing := make([]string, 0, len(tagTypes))
	for tagType := range tagTypes {
		if _, ok := writeCtx.tagTypes[tagType]; !ok {
			missing = append(missing, tagType)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if err := queryTagTypesIntoCache(ctx, writeCtx, missing); err != nil {
		return err
	}
	inserted := false
	for _, tagType := range missing {
		if _, ok := writeCtx.tagTypes[tagType]; ok {
			continue
		}
		if !tags.IsKnownType(tags.TagType(tagType)) {
			return fmt.Errorf("%w: %q", tags.ErrUnknownTagType, tagType)
		}
		if _, err := writeCtx.tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO TagTypes (Type, IsExclusive) VALUES (?, 0)`, tagType,
		); err != nil {
			return fmt.Errorf("failed to auto-create tag type %q: %w", tagType, err)
		}
		inserted = true
	}
	if !inserted {
		return nil
	}
	return queryTagTypesIntoCache(ctx, writeCtx, missing)
}

func queryTagTypesIntoCache(ctx context.Context, writeCtx *scrapeWriteTxContext, tagTypes []string) error {
	const chunkSize = sqliteMaxParams
	for start := 0; start < len(tagTypes); start += chunkSize {
		end := start + chunkSize
		if end > len(tagTypes) {
			end = len(tagTypes)
		}
		chunk := tagTypes[start:end]
		args := make([]any, 0, len(chunk))
		for _, tagType := range chunk {
			args = append(args, tagType)
		}
		//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
		query := `SELECT DBID, Type, IsExclusive FROM TagTypes WHERE Type IN (` +
			prepareVariadic("?", ",", len(chunk)) + `)`
		if err := queryTagTypeChunk(ctx, writeCtx, query, args); err != nil {
			return err
		}
	}
	return nil
}

func queryTagTypeChunk(ctx context.Context, writeCtx *scrapeWriteTxContext, query string, args []any) error {
	rows, err := writeCtx.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to query tag types: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tag type rows")
		}
	}()
	for rows.Next() {
		var tagType string
		var entry tagTypeEntry
		if err := rows.Scan(&entry.dbid, &tagType, &entry.isExclusive); err != nil {
			return fmt.Errorf("failed to scan tag type: %w", err)
		}
		writeCtx.tagTypes[tagType] = entry
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate tag types: %w", err)
	}
	return nil
}

func preloadWriteTags(ctx context.Context, writeCtx *scrapeWriteTxContext, targets []database.ScrapeWriteTarget) error {
	valuesByType := make(map[int64]map[string]struct{})
	addTag := func(tag database.TagInfo) error {
		if tag.Type == "" {
			return nil
		}
		if err := tags.ValidateTagValue(tags.TagType(tag.Type), tag.Tag); err != nil {
			return fmt.Errorf("preload tag: %w", err)
		}
		typeEntry, ok := writeCtx.tagTypes[tag.Type]
		if !ok {
			return fmt.Errorf("tag type %q missing from preload cache", tag.Type)
		}
		if _, ok := valuesByType[typeEntry.dbid]; !ok {
			valuesByType[typeEntry.dbid] = make(map[string]struct{})
		}
		valuesByType[typeEntry.dbid][tags.PadTagValue(tag.Tag)] = struct{}{}
		return nil
	}
	for _, target := range targets {
		for _, tag := range target.Write.MediaTags {
			if err := addTag(tag); err != nil {
				return err
			}
		}
		for _, tag := range target.Write.TitleTags {
			if err := addTag(tag); err != nil {
				return err
			}
		}
		if err := addTag(target.Write.Sentinel); err != nil {
			return err
		}
	}
	return preloadTagsByType(ctx, writeCtx, valuesByType)
}

func preloadTagsByType(
	ctx context.Context, writeCtx *scrapeWriteTxContext, valuesByType map[int64]map[string]struct{},
) error {
	for typeDBID, values := range valuesByType {
		missing := make([]string, 0, len(values))
		for value := range values {
			key := tagCacheKey{typeDBID: typeDBID, tag: value}
			if _, ok := writeCtx.tags[key]; !ok {
				missing = append(missing, value)
			}
		}
		if len(missing) == 0 {
			continue
		}
		if err := queryTagsIntoCache(ctx, writeCtx, typeDBID, missing); err != nil {
			return err
		}
		inserted := false
		for _, value := range missing {
			key := tagCacheKey{typeDBID: typeDBID, tag: value}
			if _, ok := writeCtx.tags[key]; ok {
				continue
			}
			if _, err := writeCtx.tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO Tags (TypeDBID, Tag, DisplayName) VALUES (?, ?, '')`, typeDBID, value,
			); err != nil {
				return fmt.Errorf("failed to insert tag %q: %w", value, err)
			}
			inserted = true
		}
		if inserted {
			if err := queryTagsIntoCache(ctx, writeCtx, typeDBID, missing); err != nil {
				return err
			}
		}
	}
	return nil
}

func queryTagsIntoCache(ctx context.Context, writeCtx *scrapeWriteTxContext, typeDBID int64, values []string) error {
	const valuesPerQuery = sqliteMaxParams - 1
	for start := 0; start < len(values); start += valuesPerQuery {
		end := start + valuesPerQuery
		if end > len(values) {
			end = len(values)
		}
		chunk := values[start:end]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, typeDBID)
		for _, value := range chunk {
			args = append(args, value)
		}
		//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
		query := `SELECT DBID, Tag FROM Tags WHERE TypeDBID = ? AND Tag IN (` +
			prepareVariadic("?", ",", len(chunk)) + `)`
		if err := queryTagChunk(ctx, writeCtx, typeDBID, query, args); err != nil {
			return err
		}
	}
	return nil
}

func queryTagChunk(
	ctx context.Context, writeCtx *scrapeWriteTxContext, typeDBID int64, query string, args []any,
) error {
	rows, err := writeCtx.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to query tags: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tag rows")
		}
	}()
	for rows.Next() {
		var tagDBID int64
		var value string
		if err := rows.Scan(&tagDBID, &value); err != nil {
			return fmt.Errorf("failed to scan tag: %w", err)
		}
		writeCtx.tags[tagCacheKey{typeDBID: typeDBID, tag: value}] = tagDBID
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate tags: %w", err)
	}
	return nil
}

func preloadPropertyTypeTags(
	ctx context.Context, writeCtx *scrapeWriteTxContext, propertyTypeTags map[string]struct{},
) error {
	missing := make([]string, 0, len(propertyTypeTags))
	valuesByType := make(map[string]map[string]struct{})
	for typeTag := range propertyTypeTags {
		if _, ok := writeCtx.propertyTypeTags[typeTag]; ok {
			continue
		}
		idx := strings.Index(typeTag, ":")
		if idx < 0 {
			return fmt.Errorf("property type tag %q is not in type:value format", typeTag)
		}
		missing = append(missing, typeTag)
		typeName := typeTag[:idx]
		rawValue := typeTag[idx+1:]
		if _, ok := valuesByType[typeName]; !ok {
			valuesByType[typeName] = make(map[string]struct{})
		}
		valuesByType[typeName][rawValue] = struct{}{}
		valuesByType[typeName][tags.PadTagValue(rawValue)] = struct{}{}
	}
	if len(missing) == 0 {
		return nil
	}
	for typeName, values := range valuesByType {
		vals := make([]string, 0, len(values))
		for value := range values {
			vals = append(vals, value)
		}
		if err := queryPropertyTypeTagsIntoCache(ctx, writeCtx, typeName, vals, missing); err != nil {
			return err
		}
	}
	for _, typeTag := range missing {
		if _, ok := writeCtx.propertyTypeTags[typeTag]; ok {
			continue
		}
		if _, err := writeCtx.resolvePropertyTypeTag(ctx, typeTag); err != nil {
			return err
		}
	}
	return nil
}

func queryPropertyTypeTagsIntoCache(
	ctx context.Context, writeCtx *scrapeWriteTxContext, typeName string, values, requested []string,
) error {
	const valuesPerQuery = sqliteMaxParams - 1
	for start := 0; start < len(values); start += valuesPerQuery {
		end := start + valuesPerQuery
		if end > len(values) {
			end = len(values)
		}
		chunk := values[start:end]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, typeName)
		for _, value := range chunk {
			args = append(args, value)
		}
		//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
		query := `
			SELECT t.DBID, t.Tag
			FROM Tags t
			JOIN TagTypes tt ON t.TypeDBID = tt.DBID
			WHERE tt.Type = ? AND t.Tag IN (` + prepareVariadic("?", ",", len(chunk)) + `)
		`
		if err := queryPropertyTypeTagChunk(ctx, writeCtx, typeName, requested, query, args); err != nil {
			return err
		}
	}
	return nil
}

func queryPropertyTypeTagChunk(
	ctx context.Context,
	writeCtx *scrapeWriteTxContext,
	typeName string,
	requested []string,
	query string,
	args []any,
) error {
	rows, err := writeCtx.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to query property type tags: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close property type tag rows")
		}
	}()
	for rows.Next() {
		var tagDBID int64
		var value string
		if err := rows.Scan(&tagDBID, &value); err != nil {
			return fmt.Errorf("failed to scan property type tag: %w", err)
		}
		for _, typeTag := range requested {
			idx := strings.Index(typeTag, ":")
			if idx < 0 || typeTag[:idx] != typeName {
				continue
			}
			rawValue := typeTag[idx+1:]
			if value == rawValue || value == tags.PadTagValue(rawValue) {
				writeCtx.propertyTypeTags[typeTag] = tagDBID
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate property type tags: %w", err)
	}
	return nil
}

// upsertTags is the shared implementation for UpsertMediaTags and UpsertMediaTitleTags.
// deleteFn deletes existing tags of a type for the entity (called once per exclusive type).
// insertFn inserts the tag link for the entity.
// All operations run inside a single transaction for atomicity.
//
// Tags are grouped by type before processing. For each exclusive type the existing
// tags are deleted once (before any inserts for that type), preventing multiple tags
// of the same exclusive type from clobbering each other during the loop.
func upsertTags(
	ctx context.Context,
	db *sql.DB,
	tagInfos []database.TagInfo,
	deleteFn func(tx *sql.Tx, typeDBID int64) error,
	insertFn func(tx *sql.Tx, tagDBID int64) error,
) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("upsertTags: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := upsertTagsInTx(ctx, tx, tagInfos, deleteFn, insertFn); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("upsertTags: commit: %w", err)
	}
	committed = true
	return nil
}

func upsertTagsInTx(
	ctx context.Context,
	tx *sql.Tx,
	tagInfos []database.TagInfo,
	deleteFn func(tx *sql.Tx, typeDBID int64) error,
	insertFn func(tx *sql.Tx, tagDBID int64) error,
) error {
	return upsertTagsWithContext(ctx, newScrapeWriteTxContext(tx), tagInfos, deleteFn, insertFn)
}

func upsertTagsWithContext(
	ctx context.Context,
	writeCtx *scrapeWriteTxContext,
	tagInfos []database.TagInfo,
	deleteFn func(tx *sql.Tx, typeDBID int64) error,
	insertFn func(tx *sql.Tx, tagDBID int64) error,
) error {
	tx := writeCtx.tx
	tagInfos = acceptTagInfos("tag write", tagInfos)
	typeOrder := make([]string, 0, len(tagInfos)) // preserve insertion order
	byType := make(map[string]*tagTypeGroup, len(tagInfos))

	for _, ti := range tagInfos {
		e, exists := byType[ti.Type]
		if !exists {
			typeDBID, isExclusive, err := writeCtx.resolveTagType(ctx, ti.Type)
			if err != nil {
				return err
			}
			e = &tagTypeGroup{dbid: typeDBID, isExclusive: isExclusive}
			byType[ti.Type] = e
			typeOrder = append(typeOrder, ti.Type)
		}
		e.tags = append(e.tags, ti)
	}

	// Process each type: delete once for exclusive types, then insert all tags.
	for _, typeName := range typeOrder {
		e := byType[typeName]

		if e.isExclusive {
			seen := make(map[string]struct{}, len(e.tags))
			for _, ti := range e.tags {
				seen[tags.PadTagValue(ti.Tag)] = struct{}{}
			}
			if len(seen) > 1 {
				return fmt.Errorf("exclusive tag type %q received multiple values", typeName)
			}
		}

		// For exclusive types: delete all existing tags of this type for the entity once,
		// before inserting any new tags. This prevents subsequent tags of the same type
		// from clobbering each other within this call.
		if e.isExclusive {
			if err := deleteFn(tx, e.dbid); err != nil {
				return fmt.Errorf("failed to delete exclusive tags for type %q: %w", typeName, err)
			}
		}

		for _, ti := range e.tags {
			tagValue := tags.PadTagValue(ti.Tag)
			tagDBID, err := writeCtx.resolveTag(ctx, e.dbid, typeName, tagValue, ti.Label)
			if err != nil {
				return err
			}

			if err := insertFn(tx, tagDBID); err != nil {
				return fmt.Errorf("failed to insert tag link for %q:%q: %w", typeName, ti.Tag, err)
			}
		}
	}

	return nil
}

// UpsertMediaTitleProperties upserts properties into MediaTitleProperties.
// Conflicts on (MediaTitleDBID, TypeTagDBID) update data columns; DBID is preserved.
// p.TypeTag must be set to the full "type:value" string; TypeTagDBID is resolved
// from the Tags table automatically.
func (db *MediaDB) UpsertMediaTitleProperties(
	ctx context.Context, mediaTitleDBID int64, props []database.MediaProperty,
) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	invalidateCoverIndex := containsImageProperty(props)
	if invalidateCoverIndex {
		clearCoverAvailabilityCacheFor(db.sql.Load())
		defer clearCoverAvailabilityCacheFor(db.sql.Load())
	}
	tx, err := db.sql.Load().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("UpsertMediaTitleProperties: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := upsertMediaTitleProperties(ctx, tx, mediaTitleDBID, props); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("UpsertMediaTitleProperties: commit: %w", err)
	}
	committed = true
	return nil
}

func upsertMediaTitleProperties(
	ctx context.Context, q sqlQueryable, mediaTitleDBID int64, props []database.MediaProperty,
) error {
	for _, p := range props {
		typeTagDBID, err := ensurePropertyTypeTag(ctx, q, p.TypeTag)
		if err != nil {
			return fmt.Errorf("failed to resolve property type tag %q: %w", p.TypeTag, err)
		}
		if _, err := upsertMediaTitleProperty(ctx, q, mediaTitleDBID, typeTagDBID, &p); err != nil {
			return err
		}
	}
	return nil
}

func upsertMediaTitlePropertiesWithContext(
	ctx context.Context, writeCtx *scrapeWriteTxContext, mediaTitleDBID int64, props []database.MediaProperty,
) error {
	for _, p := range props {
		typeTagDBID, err := writeCtx.resolvePropertyTypeTag(ctx, p.TypeTag)
		if err != nil {
			return fmt.Errorf("failed to resolve property type tag %q: %w", p.TypeTag, err)
		}
		changed, err := upsertMediaTitleProperty(ctx, writeCtx.tx, mediaTitleDBID, typeTagDBID, &p)
		if err != nil {
			return err
		}
		if changed && isImageProperty(p.TypeTag) {
			writeCtx.changedImageMediaTitleIDs[mediaTitleDBID] = struct{}{}
		}
	}
	return nil
}

func upsertMediaTitleProperty(
	ctx context.Context, q sqlQueryable, mediaTitleDBID, typeTagDBID int64, p *database.MediaProperty,
) (bool, error) {
	result, err := q.ExecContext(ctx, `
		INSERT INTO MediaTitleProperties (MediaTitleDBID, TypeTagDBID, Text, BlobDBID)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(MediaTitleDBID, TypeTagDBID) DO UPDATE SET
			Text    = excluded.Text,
			BlobDBID = excluded.BlobDBID
		WHERE MediaTitleProperties.Text IS NOT excluded.Text
		   OR MediaTitleProperties.BlobDBID IS NOT excluded.BlobDBID
	`, mediaTitleDBID, typeTagDBID, p.Text, p.BlobDBID)
	if err != nil {
		return false, fmt.Errorf("failed to upsert MediaTitleProperty (typeTag=%q): %w", p.TypeTag, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read MediaTitleProperty upsert result (typeTag=%q): %w", p.TypeTag, err)
	}
	return rows > 0, nil
}

// UpsertMediaProperties upserts properties into MediaProperties.
// Conflicts on (MediaDBID, TypeTagDBID) update data columns; DBID is preserved.
// p.TypeTag must be set to the full "type:value" string; TypeTagDBID is resolved
// from the Tags table automatically.
//
// When called inside an open batch transaction, the write uses db.conn() instead
// of opening a second transaction. SQLite WAL allows one writer, so a nested
// BeginTx here would block behind the batch transaction until busy_timeout.
func (db *MediaDB) UpsertMediaProperties(ctx context.Context, mediaDBID int64, props []database.MediaProperty) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	invalidateCoverIndex := containsImageProperty(props)
	if invalidateCoverIndex {
		clearCoverAvailabilityCacheFor(db.sql.Load())
		defer clearCoverAvailabilityCacheFor(db.sql.Load())
	}
	if db.inTransaction {
		return upsertMediaProperties(ctx, db.conn(), mediaDBID, props)
	}
	tx, err := db.sql.Load().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("UpsertMediaProperties: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := upsertMediaProperties(ctx, tx, mediaDBID, props); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("UpsertMediaProperties: commit: %w", err)
	}
	committed = true
	return nil
}

// SearchMediaByProperty finds media whose stored property value matches value,
// optionally scoped to systemID. Empty systemID matches any system.
func (db *MediaDB) SearchMediaByProperty(
	ctx context.Context, systemID, property, value string,
) ([]database.SearchResult, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	typeTagDBID, err := resolvePropertyTypeTag(ctx, db.sql.Load(), tags.PropertyTypeTag(tags.TagValue(property)))
	if errors.Is(err, errPropertyTypeTagNotFound) {
		// Not seeded yet (first index after an upgrade), so no media holds it.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to resolve property %q: %w", property, err)
	}

	query := `
SELECT s.SystemID, mt.Name, m.Path, m.DBID
FROM Media m
JOIN Systems s ON s.DBID = m.SystemDBID
JOIN MediaTitles mt ON mt.DBID = m.MediaTitleDBID
JOIN MediaProperties mp ON mp.MediaDBID = m.DBID
WHERE mp.TypeTagDBID = ? AND mp.Text = ? AND m.IsMissing = 0`
	args := []any{typeTagDBID, value}
	if systemID != "" {
		query += " AND s.SystemID = ?"
		args = append(args, systemID)
	}
	query += " ORDER BY m.DBID"

	rows, err := db.sql.Load().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query media by property: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.SearchResult
	for rows.Next() {
		var result database.SearchResult
		if scanErr := rows.Scan(&result.SystemID, &result.Name, &result.Path, &result.MediaID); scanErr != nil {
			return nil, fmt.Errorf("scan media by property: %w", scanErr)
		}
		results = append(results, result)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("iterate media by property: %w", rowsErr)
	}
	return results, nil
}

// HasMediaPropertyForPath reports whether systemID/path already has property.
func (db *MediaDB) HasMediaPropertyForPath(ctx context.Context, systemID, path, property string) (bool, error) {
	if db.sql.Load() == nil {
		return false, ErrNullSQL
	}
	// Media.Path is stored canonically by the indexing pipeline
	// (pathutil.CanonicalMediaPath in mediascanner), so an exact match has to
	// normalize the caller's path too. On Windows a native path arrives with
	// backslashes and would never match.
	path = pathutil.CanonicalMediaPath(path)

	typeTagDBID, err := resolvePropertyTypeTag(ctx, db.conn(), tags.PropertyTypeTag(tags.TagValue(property)))
	if errors.Is(err, errPropertyTypeTagNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to resolve property %q: %w", property, err)
	}
	var exists int
	err = db.conn().QueryRowContext(ctx, `
SELECT 1
FROM Media m
JOIN Systems s ON s.DBID = m.SystemDBID
JOIN MediaProperties mp ON mp.MediaDBID = m.DBID
WHERE s.SystemID = ? AND m.Path = ? AND mp.TypeTagDBID = ?
LIMIT 1`, systemID, path, typeTagDBID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to check media property %q: %w", property, err)
	}
	return true, nil
}

// PropertyTextsWithPrefix returns every distinct media, title and directory
// property text that starts with prefix. A scraper uses it to find which of
// its stored files rows still point at. The texts have no index, so this
// scans the property tables; call it once per run, not per row.
func (db *MediaDB) PropertyTextsWithPrefix(ctx context.Context, prefix string) ([]string, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	if prefix == "" {
		return nil, errors.New("property text prefix is empty")
	}
	n := utf8.RuneCountInString(prefix)
	rows, err := db.conn().QueryContext(ctx, `
SELECT Text FROM MediaProperties WHERE substr(Text, 1, ?) = ?
UNION
SELECT Text FROM MediaTitleProperties WHERE substr(Text, 1, ?) = ?
UNION
SELECT Text FROM DirectoryProperties WHERE substr(Text, 1, ?) = ?`,
		n, prefix, n, prefix, n, prefix)
	if err != nil {
		return nil, fmt.Errorf("failed to list property texts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, fmt.Errorf("failed to scan property text: %w", err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate property texts: %w", err)
	}
	return out, nil
}

// deleteChangedCoverThumbRecords drops the cover thumbnail records of media
// whose images, or whose title's images, the write changed. media.image would
// already refuse such a record, whose source no longer matches, but its colour
// would keep being served as the placeholder until the cover is rebuilt.
func deleteChangedCoverThumbRecords(ctx context.Context, writeCtx *scrapeWriteTxContext) error {
	mediaIDs := make([]int64, 0, len(writeCtx.changedImageMediaIDs))
	for id := range writeCtx.changedImageMediaIDs {
		mediaIDs = append(mediaIDs, id)
	}
	for chunk := range slices.Chunk(mediaIDs, batchLookupIDsPerQuery) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
		if _, err := writeCtx.tx.ExecContext(ctx,
			`DELETE FROM MediaCoverThumbs WHERE MediaDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)`,
			args...,
		); err != nil {
			return fmt.Errorf("delete changed media cover thumbs: %w", err)
		}
	}
	titleIDs := make([]int64, 0, len(writeCtx.changedImageMediaTitleIDs))
	for id := range writeCtx.changedImageMediaTitleIDs {
		titleIDs = append(titleIDs, id)
	}
	for chunk := range slices.Chunk(titleIDs, batchLookupIDsPerQuery) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
		if _, err := writeCtx.tx.ExecContext(ctx, `
			DELETE FROM MediaCoverThumbs WHERE MediaDBID IN (
				SELECT DBID FROM Media WHERE MediaTitleDBID IN (`+prepareVariadic("?", ",", len(chunk))+`))`,
			args...,
		); err != nil {
			return fmt.Errorf("delete changed title cover thumbs: %w", err)
		}
	}
	return nil
}

func (db *MediaDB) requireFullScrapeImageInvalidation(err error, message string) {
	db.scrapeImageChangesMu.Lock()
	db.scrapeImageChangesAll = true
	db.scrapeImageChangesMu.Unlock()
	log.Warn().Err(err).Msg(message)
}

func (db *MediaDB) recordScrapeImageChanges(ctx context.Context, writeCtx *scrapeWriteTxContext) {
	if len(writeCtx.changedImageMediaIDs) == 0 && len(writeCtx.changedImageMediaTitleIDs) == 0 {
		return
	}

	// The committed write changed image properties, so the in-memory cover
	// availability index no longer matches the database. The systems recorded
	// below drive thumbnail invalidation, which is a separate cache; without
	// this, media.search and media.history keep answering hasCover=false for
	// artwork that has just been scraped, until a restart rebuilds the index.
	clearCoverAvailabilityCacheFor(db.sql.Load())

	changed, err := db.systemIDsForMediaOrTitles(ctx, writeCtx.changedImageMediaIDs, writeCtx.changedImageMediaTitleIDs)
	if err != nil {
		db.requireFullScrapeImageInvalidation(
			err, "failed to resolve systems with changed scrape images; full invalidation required")
		return
	}

	db.scrapeImageChangesMu.Lock()
	if db.scrapeImageSystems == nil {
		db.scrapeImageSystems = make(map[string]struct{})
	}
	for _, systemID := range changed {
		db.scrapeImageSystems[systemID] = struct{}{}
	}
	db.scrapeImageChangesMu.Unlock()
}

// systemIDsForMediaOrTitles returns the distinct system IDs owning any of the
// given Media or MediaTitle rows.
func (db *MediaDB) systemIDsForMediaOrTitles(
	ctx context.Context, mediaIDs, titleIDs map[int64]struct{},
) ([]string, error) {
	subqueries := make([]string, 0, 2)
	args := make([]any, 0, len(mediaIDs)+len(titleIDs))
	if len(mediaIDs) > 0 {
		subqueries = append(subqueries,
			"SELECT SystemDBID FROM Media WHERE DBID IN ("+prepareVariadic("?", ",", len(mediaIDs))+")")
		for id := range mediaIDs {
			args = append(args, id)
		}
	}
	if len(titleIDs) > 0 {
		subqueries = append(subqueries,
			"SELECT SystemDBID FROM MediaTitles WHERE DBID IN ("+prepareVariadic("?", ",", len(titleIDs))+")")
		for id := range titleIDs {
			args = append(args, id)
		}
	}
	if len(subqueries) == 0 {
		return nil, nil
	}

	//nolint:gosec // subqueries contain only generated placeholders
	rows, err := db.sql.Load().QueryContext(ctx,
		"SELECT SystemID FROM Systems WHERE DBID IN ("+strings.Join(subqueries, " UNION ")+")", args...)
	if err != nil {
		return nil, fmt.Errorf("query systems for scraped rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	systemIDs := make([]string, 0)
	for rows.Next() {
		var systemID string
		if err := rows.Scan(&systemID); err != nil {
			return nil, fmt.Errorf("scan system for scraped rows: %w", err)
		}
		systemIDs = append(systemIDs, systemID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate systems for scraped rows: %w", err)
	}
	return systemIDs, nil
}

// recordScrapeTagChanges marks the systems of committed scrape targets as
// needing a SystemTagsCache refresh. Every target rewrites tags (its sentinel at
// least), so the tag cache for its system is stale once the write commits.
func (db *MediaDB) recordScrapeTagChanges(ctx context.Context, targets []database.ScrapeWriteTarget) {
	mediaIDs := make(map[int64]struct{}, len(targets))
	titleIDs := make(map[int64]struct{}, len(targets))
	for i := range targets {
		if targets[i].MediaDBID != 0 {
			mediaIDs[targets[i].MediaDBID] = struct{}{}
		}
		if targets[i].MediaTitleDBID != 0 {
			titleIDs[targets[i].MediaTitleDBID] = struct{}{}
		}
	}
	systemIDs, err := db.systemIDsForMediaOrTitles(ctx, mediaIDs, titleIDs)
	if err != nil {
		log.Warn().Err(err).Msg("failed to resolve systems with changed scrape tags; full tag cache refresh required")
		db.browseListings.ClearTagFiltered()
		db.scrapeTagChangesMu.Lock()
		db.scrapeTagChangesAll = true
		db.scrapeTagChangesMu.Unlock()
		return
	}
	db.addScrapeTagSystems(systemIDs)
}

// addScrapeTagSystems records systems whose tags changed in committed writes.
// A tags filter lists by those tags, so its cached listings go at once rather
// than at the end of the run.
func (db *MediaDB) addScrapeTagSystems(systemIDs []string) {
	if len(systemIDs) == 0 {
		return
	}
	db.browseListings.ClearTagFiltered()
	db.scrapeTagChangesMu.Lock()
	defer db.scrapeTagChangesMu.Unlock()
	if db.scrapeTagSystems == nil {
		db.scrapeTagSystems = make(map[string]struct{}, len(systemIDs))
	}
	for _, systemID := range systemIDs {
		db.scrapeTagSystems[systemID] = struct{}{}
	}
}

// MarkScrapeTagCacheStale records systems whose tags changed in scrape writes
// this process did not track, such as a run interrupted by a restart. An empty
// list marks every system.
func (db *MediaDB) MarkScrapeTagCacheStale(systemIDs []string) {
	if len(systemIDs) == 0 {
		db.browseListings.ClearTagFiltered()
		db.scrapeTagChangesMu.Lock()
		db.scrapeTagChangesAll = true
		db.scrapeTagChangesMu.Unlock()
		return
	}
	db.addScrapeTagSystems(systemIDs)
}

// consumeScrapeTagChanges returns and clears systems whose tags changed in
// committed scrape writes. all is true when a targeted set could not be
// resolved and the whole cache must be rebuilt.
func (db *MediaDB) consumeScrapeTagChanges() (systemIDs []string, all bool) {
	db.scrapeTagChangesMu.Lock()
	defer db.scrapeTagChangesMu.Unlock()
	systemIDs = make([]string, 0, len(db.scrapeTagSystems))
	for systemID := range db.scrapeTagSystems {
		systemIDs = append(systemIDs, systemID)
	}
	sort.Strings(systemIDs)
	all = db.scrapeTagChangesAll
	db.scrapeTagSystems = nil
	db.scrapeTagChangesAll = false
	return systemIDs, all
}

// ConsumeScrapeImageChanges returns and clears systems whose image properties
// materially changed in committed scrape writes. all is true when tracking
// could not resolve a safe targeted set and callers must invalidate everything.
func (db *MediaDB) ConsumeScrapeImageChanges() (systems []string, all bool) {
	db.scrapeImageChangesMu.Lock()
	defer db.scrapeImageChangesMu.Unlock()
	systems = make([]string, 0, len(db.scrapeImageSystems))
	for systemID := range db.scrapeImageSystems {
		systems = append(systems, systemID)
	}
	sort.Strings(systems)
	all = db.scrapeImageChangesAll
	db.scrapeImageSystems = nil
	db.scrapeImageChangesAll = false
	return systems, all
}

// ApplyScrapeResult writes all scraper metadata for a match in one transaction.
// The sentinel tag is inserted last so interrupted writes remain retryable.
func (db *MediaDB) ApplyScrapeResult(
	ctx context.Context, mediaDBID, mediaTitleDBID int64, write *database.ScrapeWrite,
) (retErr error) {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	// A malformed-page error while writing scraped properties (the table this corruption
	// class targets) flags the database corrupt so recovery rebuilds it.
	defer func() { db.NoteCorruption(retErr) }()
	target := database.ScrapeWriteTarget{MediaDBID: mediaDBID, MediaTitleDBID: mediaTitleDBID, Write: write}
	if err := validateScrapeWriteTarget("ApplyScrapeResult", target); err != nil {
		return err
	}
	accepted, err := acceptScrapeTargets("ApplyScrapeResult", []database.ScrapeWriteTarget{target})
	if err != nil {
		return err
	}
	target = accepted[0]
	defer db.noteMetadataWrite()

	tx, err := db.sql.Load().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ApplyScrapeResult: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	writeCtx := newScrapeWriteTxContext(tx)
	dropped, err := applyWithScrapeTagClaims(ctx, writeCtx, []database.ScrapeWriteTarget{target}, func() error {
		return applyScrapeWriteTarget(ctx, writeCtx, target)
	})
	if err != nil {
		return err
	}
	if err := replaceScrapeVersionKeys(ctx, tx, []database.ScrapeWriteTarget{target}); err != nil {
		return fmt.Errorf("ApplyScrapeResult: %w", err)
	}
	if err := dropScrapeMediaProperties(ctx, tx, []database.ScrapeWriteTarget{target}); err != nil {
		return fmt.Errorf("ApplyScrapeResult: %w", err)
	}
	if err := dropScrapeOwnArt(ctx, writeCtx, []database.ScrapeWriteTarget{target}); err != nil {
		return fmt.Errorf("ApplyScrapeResult: %w", err)
	}
	if err := dropScrapeStaleArt(ctx, writeCtx, []database.ScrapeWriteTarget{target}); err != nil {
		return fmt.Errorf("ApplyScrapeResult: %w", err)
	}
	if err := deleteChangedCoverThumbRecords(ctx, writeCtx); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ApplyScrapeResult: commit: %w", err)
	}
	committed = true
	db.recordScrapeImageChanges(ctx, writeCtx)
	db.recordScrapeTagChanges(ctx, []database.ScrapeWriteTarget{target})
	// Scraped media tags can change which tags distinguish a title's variants
	// (see scrapeDisambiguationTitles). Refresh after commit (the scrape ran on
	// its own tx, not db.tx). Non-fatal.
	if !writesDisambiguatingTag(target.Write) && len(dropped) == 0 {
		return nil
	}
	if disErr := db.RecomputeTitleDisambiguation(ctx, []int64{mediaTitleDBID}); disErr != nil {
		log.Warn().Err(disErr).Int64("titleID", mediaTitleDBID).
			Msg("failed to recompute title disambiguation after scrape")
	}
	return nil
}

// ApplyScrapeResults writes multiple scraper payloads in one transaction.
// Each target's sentinel is written after its metadata, and the whole batch rolls
// back if any target fails.
func (db *MediaDB) ApplyScrapeResults(ctx context.Context, targets []database.ScrapeWriteTarget) (retErr error) {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer func() { db.NoteCorruption(retErr) }()
	for _, target := range targets {
		if err := validateScrapeWriteTarget("ApplyScrapeResults", target); err != nil {
			return err
		}
	}
	targets, err := acceptScrapeTargets("ApplyScrapeResults", targets)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}
	defer db.noteMetadataWrite()

	beginStart := time.Now()
	tx, err := db.sql.Load().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ApplyScrapeResults: begin transaction: %w", err)
	}
	beginDuration := time.Since(beginStart)
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	writeCtx := newScrapeWriteTxContext(tx)
	var stats scrapeBatchSQLStats
	dropped, err := applyWithScrapeTagClaims(ctx, writeCtx, targets, func() error {
		var applyErr error
		stats, applyErr = applyScrapeWriteTargetsBulk(ctx, writeCtx, targets)
		return applyErr
	})
	if err != nil {
		return err
	}
	if err := replaceScrapeVersionKeys(ctx, tx, targets); err != nil {
		return fmt.Errorf("ApplyScrapeResults: %w", err)
	}
	if err := dropScrapeMediaProperties(ctx, tx, targets); err != nil {
		return fmt.Errorf("ApplyScrapeResults: %w", err)
	}
	if err := dropScrapeOwnArt(ctx, writeCtx, targets); err != nil {
		return fmt.Errorf("ApplyScrapeResults: %w", err)
	}
	if err := dropScrapeStaleArt(ctx, writeCtx, targets); err != nil {
		return fmt.Errorf("ApplyScrapeResults: %w", err)
	}
	stats.Begin = beginDuration
	if err := deleteChangedCoverThumbRecords(ctx, writeCtx); err != nil {
		return err
	}

	commitStart := time.Now()
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ApplyScrapeResults: commit: %w", err)
	}
	committed = true
	stats.Commit = time.Since(commitStart)

	trackingStart := time.Now()
	db.recordScrapeImageChanges(ctx, writeCtx)
	db.recordScrapeTagChanges(ctx, targets)
	stats.ChangeTracking = time.Since(trackingStart)

	// Scraped media tags can change which tags distinguish a title's variants.
	// Refresh the affected titles after commit (the batch ran on its own tx).
	// Non-fatal.
	titleIDs := scrapeDisambiguationTitles(targets)
	for _, id := range dropped {
		if !slices.Contains(titleIDs, id) {
			titleIDs = append(titleIDs, id)
		}
	}
	stats.DisambiguationTitles = len(titleIDs)
	if len(titleIDs) > 0 {
		disambiguationStart := time.Now()
		if disErr := db.RecomputeTitleDisambiguation(ctx, titleIDs); disErr != nil {
			log.Warn().Err(disErr).Msg("failed to recompute title disambiguation after scrape batch")
		}
		stats.Disambiguation = time.Since(disambiguationStart)
	}
	stats.log()
	return nil
}

// scrapeDisambiguationTitles returns the titles whose stored disambiguation a
// batch can have changed. Disambiguation reads only the media-level tags of
// the types in database.ZapScriptTagTypes, so a target that writes none of
// them, such as one carrying only artwork, title metadata and its sentinel,
// leaves every title as it was.
func scrapeDisambiguationTitles(targets []database.ScrapeWriteTarget) []int64 {
	titleIDs := make([]int64, 0, len(targets))
	seen := make(map[int64]struct{}, len(targets))
	for i := range targets {
		id := targets[i].MediaTitleDBID
		if _, ok := seen[id]; ok || !writesDisambiguatingTag(targets[i].Write) {
			continue
		}
		seen[id] = struct{}{}
		titleIDs = append(titleIDs, id)
	}
	return titleIDs
}

func writesDisambiguatingTag(write *database.ScrapeWrite) bool {
	for i := range write.MediaTags {
		if slices.Contains(database.ZapScriptTagTypes, write.MediaTags[i].Type) {
			return true
		}
	}
	return false
}

func (s *scrapeBatchSQLStats) log() {
	log.Debug().
		Int("targets", s.Targets).
		Bool("fill_missing", s.FillMissing).
		Bool("per_target", s.PerTarget).
		Int("existence_queries", s.ExistenceQueries).
		Int("media_tag_deletes", s.MediaTags.Deletes).
		Int("media_tag_insert_rows", s.MediaTags.InsertRows).
		Int("media_tag_insert_statements", s.MediaTags.InsertStatements).
		Int("media_property_changed_rows", s.MediaProps.ChangedRows).
		Int("media_property_statements", s.MediaProps.Statements).
		Int("title_tag_deletes", s.TitleTags.Deletes).
		Int("title_tag_insert_rows", s.TitleTags.InsertRows).
		Int("title_tag_insert_statements", s.TitleTags.InsertStatements).
		Int("title_property_upsert_rows", s.TitleProps.ChangedRows).
		Int("title_property_upsert_statements", s.TitleProps.Statements).
		Int("sentinel_delete_statements", s.Sentinels.Deletes).
		Int("sentinel_insert_rows", s.Sentinels.InsertRows).
		Int("sentinel_insert_statements", s.Sentinels.InsertStatements).
		Int("disambiguation_titles", s.DisambiguationTitles).
		Dur("begin", s.Begin.Round(time.Microsecond)).
		Dur("duration", s.Duration.Round(time.Microsecond)).
		Dur("commit", s.Commit.Round(time.Microsecond)).
		Dur("change_tracking", s.ChangeTracking.Round(time.Microsecond)).
		Dur("disambiguation", s.Disambiguation.Round(time.Microsecond)).
		Msg("mediadb: applied scrape results bulk")
}

func applyScrapeWriteTargetsBulk(
	ctx context.Context, writeCtx *scrapeWriteTxContext, targets []database.ScrapeWriteTarget,
) (scrapeBatchSQLStats, error) {
	start := time.Now()
	stats := scrapeBatchSQLStats{Targets: len(targets)}
	fill := 0
	for i := range targets {
		if targets[i].Write.FillMissing {
			fill++
		}
	}
	var err error
	switch fill {
	case 0:
		err = applyOrdinaryScrapeTargetsBulk(ctx, writeCtx, targets, &stats)
	case len(targets):
		stats.FillMissing = true
		err = applyFillMissingScrapeTargetsBulk(ctx, writeCtx, targets, &stats)
	default:
		// No scraper mixes the two policies in one batch. Should one ever do
		// so, each target keeps its own policy, applied in input order.
		stats.PerTarget = true
		for _, item := range targets {
			if err = applyScrapeWriteTarget(ctx, writeCtx, item); err != nil {
				break
			}
		}
	}
	stats.Duration = time.Since(start)
	return stats, err
}

func applyOrdinaryScrapeTargetsBulk(
	ctx context.Context,
	writeCtx *scrapeWriteTxContext,
	targets []database.ScrapeWriteTarget,
	stats *scrapeBatchSQLStats,
) error {
	if err := preloadScrapeWriteLookupCache(ctx, writeCtx, targets); err != nil {
		return fmt.Errorf("preload scrape write lookups: %w", err)
	}
	if err := upsertScrapeTagsBulk(ctx, writeCtx, &scrapeMediaScope, targets, &stats.MediaTags); err != nil {
		return fmt.Errorf("upsert media tags: %w", err)
	}
	if err := upsertScrapeTagsBulk(ctx, writeCtx, &scrapeTitleScope, targets, &stats.TitleTags); err != nil {
		return fmt.Errorf("upsert title tags: %w", err)
	}
	if err := upsertScrapePropertiesBulk(ctx, writeCtx, &scrapeTitleScope, targets, &stats.TitleProps); err != nil {
		return fmt.Errorf("upsert title properties: %w", err)
	}
	if err := upsertScrapePropertiesBulk(ctx, writeCtx, &scrapeMediaScope, targets, &stats.MediaProps); err != nil {
		return fmt.Errorf("upsert media properties: %w", err)
	}
	if err := upsertScrapeSentinelsBulk(ctx, writeCtx, targets, &stats.Sentinels); err != nil {
		return fmt.Errorf("upsert sentinel tag: %w", err)
	}
	return nil
}

func validateScrapeWriteTarget(method string, target database.ScrapeWriteTarget) error {
	if target.Write == nil {
		return fmt.Errorf("%s: write is nil", method)
	}
	for _, typeTag := range target.Write.DropMediaProps {
		if tags.IsArtPropertyTypeTag(typeTag) {
			return fmt.Errorf("%s: cannot drop art property %q", method, typeTag)
		}
	}
	if p := target.Write.DropOwnArt; p != "" && !validOwnArtFolder(p) {
		return fmt.Errorf("%s: art folder %q is not images://<name>/", method, p)
	}
	for _, typeTag := range target.Write.DropOwnArtTypes {
		if !tags.IsArtPropertyTypeTag(typeTag) {
			return fmt.Errorf("%s: %q is not an art property", method, typeTag)
		}
	}
	for i := range target.Write.DropStaleArt {
		if typeTag := target.Write.DropStaleArt[i].TypeTag; !tags.IsArtPropertyTypeTag(typeTag) {
			return fmt.Errorf("%s: stale %q is not an art property", method, typeTag)
		}
	}
	return nil
}

// validOwnArtFolder reports whether p names one top-level images:// folder,
// so an own-art drop can never reach another source's files.
func validOwnArtFolder(p string) bool {
	name, ok := strings.CutSuffix(p, "/")
	if !ok {
		return false
	}
	name = strings.TrimPrefix(name, config.ImagePath(""))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return false
	}
	for _, c := range name {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return config.ImagePath(name)+"/" == p
}

// dropScrapeOwnArt deletes the art each target's write withdraws with
// DropOwnArt: art properties of the media row stored under the write's own
// folder, of a type in DropOwnArtTypes the write does not carry.
// FillMissing and SkipImages writes withdraw nothing.
func dropScrapeOwnArt(
	ctx context.Context, writeCtx *scrapeWriteTxContext, targets []database.ScrapeWriteTarget,
) error {
	byFolder := make(map[string][]int64)
	var order []string
	carried := make(map[int64]database.ScrapeWrite, len(targets))
	for i := range targets {
		mediaID, write := targets[i].MediaDBID, targets[i].Write
		if write == nil || write.DropOwnArt == "" || len(write.DropOwnArtTypes) == 0 ||
			write.FillMissing || write.SkipImages {
			continue
		}
		if _, seen := byFolder[write.DropOwnArt]; !seen {
			order = append(order, write.DropOwnArt)
		}
		byFolder[write.DropOwnArt] = append(byFolder[write.DropOwnArt], mediaID)
		carried[mediaID] = *write
	}
	type owned struct{ mediaID, typeID int64 }
	var drop []owned
	for _, folder := range order {
		err := forEachTitleChunk(byFolder[folder], func(chunk []int64) error {
			//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
			rows, err := writeCtx.tx.QueryContext(ctx, `
				SELECT mp.MediaDBID, mp.TypeTagDBID, tt.Type, t.Tag
				FROM MediaProperties mp
				JOIN Tags t ON t.DBID = mp.TypeTagDBID
				JOIN TagTypes tt ON tt.DBID = t.TypeDBID
				WHERE mp.MediaDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)
					AND substr(mp.Text, 1, ?) = ?`,
				append(int64Args(chunk), len(folder), folder)...)
			if err != nil {
				return fmt.Errorf("list own art under %q: %w", folder, err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var o owned
				var tagType, tag string
				if err := rows.Scan(&o.mediaID, &o.typeID, &tagType, &tag); err != nil {
					return fmt.Errorf("scan own art: %w", err)
				}
				typeTag := tagType + ":" + tag
				if !tags.IsArtPropertyTypeTag(typeTag) {
					continue
				}
				write := carried[o.mediaID]
				if write.DropOwnArt != folder || !slices.Contains(write.DropOwnArtTypes, typeTag) {
					continue
				}
				carries := func(p database.MediaProperty) bool { return p.TypeTag == typeTag }
				if slices.ContainsFunc(write.MediaProps, carries) {
					continue
				}
				drop = append(drop, o)
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate own art: %w", err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, o := range drop {
		if _, err := writeCtx.tx.ExecContext(ctx,
			`DELETE FROM MediaProperties WHERE MediaDBID = ? AND TypeTagDBID = ?`,
			o.mediaID, o.typeID,
		); err != nil {
			return fmt.Errorf("drop own art: %w", err)
		}
		writeCtx.changedImageMediaIDs[o.mediaID] = struct{}{}
	}
	return nil
}

// dropScrapeStaleArt deletes the art each target's write names in
// DropStaleArt, while the media row still stores that exact text, and marks
// the row's images changed so its cover caches follow.
func dropScrapeStaleArt(
	ctx context.Context, writeCtx *scrapeWriteTxContext, targets []database.ScrapeWriteTarget,
) error {
	var stmt *sql.Stmt
	defer func() {
		if stmt != nil {
			_ = stmt.Close()
		}
	}()
	typeIDs := make(map[string]int64)
	for i := range targets {
		mediaID, write := targets[i].MediaDBID, targets[i].Write
		if write == nil || write.FillMissing || write.SkipImages {
			continue
		}
		for _, stale := range write.DropStaleArt {
			carries := func(p database.MediaProperty) bool { return p.TypeTag == stale.TypeTag }
			if slices.ContainsFunc(write.MediaProps, carries) {
				continue
			}
			typeID, known := typeIDs[stale.TypeTag]
			if !known {
				var err error
				typeID, err = resolvePropertyTypeTag(ctx, writeCtx.tx, stale.TypeTag)
				if errors.Is(err, errPropertyTypeTagNotFound) {
					typeIDs[stale.TypeTag] = 0
					continue
				}
				if err != nil {
					return fmt.Errorf("resolve stale art %q: %w", stale.TypeTag, err)
				}
				typeIDs[stale.TypeTag] = typeID
			}
			if typeID == 0 {
				continue
			}
			if stmt == nil {
				var err error
				stmt, err = writeCtx.tx.PrepareContext(ctx,
					`DELETE FROM MediaProperties WHERE MediaDBID = ? AND TypeTagDBID = ? AND Text = ?`)
				if err != nil {
					return fmt.Errorf("prepare stale art drop: %w", err)
				}
			}
			res, err := stmt.ExecContext(ctx, mediaID, typeID, stale.Text)
			if err != nil {
				return fmt.Errorf("drop stale art %q: %w", stale.TypeTag, err)
			}
			if n, err := res.RowsAffected(); err == nil && n > 0 {
				writeCtx.changedImageMediaIDs[mediaID] = struct{}{}
			}
		}
	}
	return nil
}

// dropScrapeMediaProperties deletes the properties each target's write
// withdraws from its media row. A property the write also carries in
// MediaProps stays, and FillMissing writes withdraw nothing.
func dropScrapeMediaProperties(ctx context.Context, tx sqlQueryable, targets []database.ScrapeWriteTarget) error {
	media := make(map[string][]int64)
	var order []string
	for i := range targets {
		mediaID, write := targets[i].MediaDBID, targets[i].Write
		if write == nil || write.FillMissing {
			continue
		}
		for _, typeTag := range write.DropMediaProps {
			if slices.ContainsFunc(write.MediaProps, func(p database.MediaProperty) bool {
				return p.TypeTag == typeTag
			}) {
				continue
			}
			if _, seen := media[typeTag]; !seen {
				order = append(order, typeTag)
			}
			media[typeTag] = append(media[typeTag], mediaID)
		}
	}
	for _, typeTag := range order {
		typeDBID, err := resolvePropertyTypeTag(ctx, tx, typeTag)
		if errors.Is(err, errPropertyTypeTagNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("resolve dropped property %q: %w", typeTag, err)
		}
		err = forEachTitleChunk(media[typeTag], func(chunk []int64) error {
			_, execErr := tx.ExecContext(ctx,
				`DELETE FROM MediaProperties WHERE TypeTagDBID = ? AND MediaDBID IN (`+
					prepareVariadic("?", ",", len(chunk))+`)`,
				append([]any{typeDBID}, int64Args(chunk)...)...)
			if execErr != nil {
				return fmt.Errorf("drop property %q: %w", typeTag, execErr)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func applyScrapeWriteTarget(
	ctx context.Context, writeCtx *scrapeWriteTxContext, target database.ScrapeWriteTarget,
) error {
	write := target.Write
	if write.FillMissing {
		return fillMissingScrapeTarget(ctx, writeCtx, target)
	}
	if len(write.MediaTags) > 0 {
		if err := upsertMediaTagsWithContext(ctx, writeCtx, target.MediaDBID, write.MediaTags); err != nil {
			return fmt.Errorf("upsert media tags: %w", err)
		}
	}
	if len(write.TitleTags) > 0 {
		if err := upsertMediaTitleTagsWithContext(ctx, writeCtx, target.MediaTitleDBID, write.TitleTags); err != nil {
			return fmt.Errorf("upsert title tags: %w", err)
		}
	}
	if len(write.TitleProps) > 0 {
		err := upsertMediaTitlePropertiesWithContext(ctx, writeCtx, target.MediaTitleDBID, write.TitleProps)
		if err != nil {
			return fmt.Errorf("upsert title properties: %w", err)
		}
	}
	if len(write.MediaProps) > 0 {
		if err := upsertMediaPropertiesWithContext(ctx, writeCtx, target.MediaDBID, write.MediaProps); err != nil {
			return fmt.Errorf("upsert media properties: %w", err)
		}
	}
	if write.Sentinel.Type == "" {
		return nil
	}
	sentinel := []database.TagInfo{write.Sentinel}
	if err := upsertMediaTagsWithContext(ctx, writeCtx, target.MediaDBID, sentinel); err != nil {
		return fmt.Errorf("upsert sentinel tag: %w", err)
	}
	return nil
}

func upsertMediaTagsWithContext(
	ctx context.Context, writeCtx *scrapeWriteTxContext, mediaDBID int64, tagInfos []database.TagInfo,
) error {
	return upsertTagsWithContext(ctx, writeCtx, tagInfos, func(tx *sql.Tx, typeDBID int64) error {
		if err := sqlClearScanMarkersForScannerLinks(ctx, tx, "?", mediaDBID, typeDBID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`DELETE FROM MediaTags WHERE MediaDBID = ? AND TagDBID IN (SELECT DBID FROM Tags WHERE TypeDBID = ?)`,
			mediaDBID, typeDBID,
		)
		if err != nil {
			return fmt.Errorf("failed to delete media tags for type: %w", err)
		}
		return nil
	}, func(tx *sql.Tx, tagDBID int64) error {
		_, err := tx.ExecContext(ctx, insertScrapedMediaTagSQL, mediaDBID, tagDBID)
		if err != nil {
			return fmt.Errorf("failed to insert media tag link: %w", err)
		}
		return nil
	})
}

func upsertMediaTitleTagsWithContext(
	ctx context.Context, writeCtx *scrapeWriteTxContext, mediaTitleDBID int64, tagInfos []database.TagInfo,
) error {
	return upsertTagsWithContext(ctx, writeCtx, tagInfos, func(tx *sql.Tx, typeDBID int64) error {
		const q = `DELETE FROM MediaTitleTags` +
			` WHERE MediaTitleDBID = ? AND TagDBID IN (SELECT DBID FROM Tags WHERE TypeDBID = ?)`
		_, err := tx.ExecContext(ctx, q, mediaTitleDBID, typeDBID)
		if err != nil {
			return fmt.Errorf("failed to delete media title tags for type: %w", err)
		}
		return nil
	}, func(tx *sql.Tx, tagDBID int64) error {
		_, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO MediaTitleTags (MediaTitleDBID, TagDBID) VALUES (?, ?)`,
			mediaTitleDBID, tagDBID,
		)
		if err != nil {
			return fmt.Errorf("failed to insert media title tag link: %w", err)
		}
		return nil
	})
}

func upsertMediaProperties(ctx context.Context, q sqlQueryable, mediaDBID int64, props []database.MediaProperty) error {
	for _, p := range props {
		typeTagDBID, err := ensurePropertyTypeTag(ctx, q, p.TypeTag)
		if err != nil {
			return fmt.Errorf("failed to resolve property type tag %q: %w", p.TypeTag, err)
		}
		if _, err := upsertMediaProperty(ctx, q, mediaDBID, typeTagDBID, &p); err != nil {
			return err
		}
	}
	return nil
}

func upsertMediaPropertiesWithContext(
	ctx context.Context, writeCtx *scrapeWriteTxContext, mediaDBID int64, props []database.MediaProperty,
) error {
	for _, p := range props {
		typeTagDBID, err := writeCtx.resolvePropertyTypeTag(ctx, p.TypeTag)
		if err != nil {
			return fmt.Errorf("failed to resolve property type tag %q: %w", p.TypeTag, err)
		}
		changed, err := upsertMediaProperty(ctx, writeCtx.tx, mediaDBID, typeTagDBID, &p)
		if err != nil {
			return err
		}
		if changed && isImageProperty(p.TypeTag) {
			writeCtx.changedImageMediaIDs[mediaDBID] = struct{}{}
		}
	}
	return nil
}

func upsertMediaProperty(
	ctx context.Context, q sqlQueryable, mediaDBID, typeTagDBID int64, p *database.MediaProperty,
) (bool, error) {
	result, err := q.ExecContext(ctx, `
		INSERT INTO MediaProperties (MediaDBID, TypeTagDBID, Text, BlobDBID)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(MediaDBID, TypeTagDBID) DO UPDATE SET
			Text    = excluded.Text,
			BlobDBID = excluded.BlobDBID
		WHERE MediaProperties.Text IS NOT excluded.Text
		   OR MediaProperties.BlobDBID IS NOT excluded.BlobDBID
	`, mediaDBID, typeTagDBID, p.Text, p.BlobDBID)
	if err != nil {
		return false, fmt.Errorf("failed to upsert MediaProperty (typeTag=%q): %w", p.TypeTag, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read MediaProperty upsert result (typeTag=%q): %w", p.TypeTag, err)
	}
	return rows > 0, nil
}

// DeleteMediaTitleProperty removes the property row for (mediaTitleDBID, typeTagDBID)
// from MediaTitleProperties. It is a no-op when no matching row exists.
func (db *MediaDB) DeleteMediaTitleProperty(ctx context.Context, mediaTitleDBID, typeTagDBID int64) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	clearCoverAvailabilityCacheFor(db.sql.Load())
	defer clearCoverAvailabilityCacheFor(db.sql.Load())
	_, err := db.sql.Load().ExecContext(ctx,
		`DELETE FROM MediaTitleProperties WHERE MediaTitleDBID = ? AND TypeTagDBID = ?`,
		mediaTitleDBID, typeTagDBID,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to delete MediaTitleProperty (mediaTitleDBID=%d, typeTagDBID=%d): %w",
			mediaTitleDBID, typeTagDBID, err)
	}
	return nil
}

// DeleteMediaProperty removes the property row for (mediaDBID, typeTagDBID)
// from MediaProperties. It is a no-op when no matching row exists.
func (db *MediaDB) DeleteMediaProperty(ctx context.Context, mediaDBID, typeTagDBID int64) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}
	defer db.noteMetadataWrite()
	clearCoverAvailabilityCacheFor(db.sql.Load())
	defer clearCoverAvailabilityCacheFor(db.sql.Load())
	_, err := db.sql.Load().ExecContext(ctx,
		`DELETE FROM MediaProperties WHERE MediaDBID = ? AND TypeTagDBID = ?`,
		mediaDBID, typeTagDBID,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to delete MediaProperty (mediaDBID=%d, typeTagDBID=%d): %w",
			mediaDBID, typeTagDBID, err)
	}
	return nil
}

func containsImageProperty(props []database.MediaProperty) bool {
	for i := range props {
		if isImageProperty(props[i].TypeTag) {
			return true
		}
	}
	return false
}

// errPropertyTypeTagNotFound reports a property type tag the Tags table does
// not hold.
var errPropertyTypeTagNotFound = errors.New("property type tag not found")

// ensurePropertyTypeTag resolves a property type tag for a write, creating
// the Tags row when the value is canonical but not seeded yet. Seeding only
// runs at the start of an index, so a release that adds a property must not
// fail every write until the user reindexes. Unknown values stay errors.
func ensurePropertyTypeTag(ctx context.Context, q sqlQueryable, typeTag string) (int64, error) {
	tagDBID, err := resolvePropertyTypeTag(ctx, q, typeTag)
	if !errors.Is(err, errPropertyTypeTagNotFound) {
		return tagDBID, err
	}
	tagType, value, ok := strings.Cut(typeTag, ":")
	if !ok || tags.TagType(tagType) != tags.TagTypeProperty ||
		!tags.IsCanonicalValue(tags.TagTypeProperty, tags.TagValue(value)) {
		return 0, err
	}
	if _, insErr := q.ExecContext(ctx,
		`INSERT OR IGNORE INTO TagTypes (Type, IsExclusive) VALUES (?, ?)`,
		tagType, tags.IsExclusiveType(tags.TagTypeProperty),
	); insErr != nil {
		return 0, fmt.Errorf("failed to create tag type %q: %w", tagType, insErr)
	}
	if _, insErr := q.ExecContext(ctx, `
		INSERT INTO Tags (TypeDBID, Tag)
		SELECT tt.DBID, ? FROM TagTypes tt
		WHERE tt.Type = ?
		AND NOT EXISTS (SELECT 1 FROM Tags t WHERE t.TypeDBID = tt.DBID AND t.Tag = ?)`,
		tags.PadTagValue(value), tagType, tags.PadTagValue(value),
	); insErr != nil {
		return 0, fmt.Errorf("failed to create property type tag %q: %w", typeTag, insErr)
	}
	return resolvePropertyTypeTag(ctx, q, typeTag)
}

// resolvePropertyTypeTag looks up the DBID of the Tags row for the given full
// tag string (e.g. "property:description"). Returns a wrapped
// errPropertyTypeTagNotFound when the row does not exist; writes go through
// ensurePropertyTypeTag instead.

func resolvePropertyTypeTag(ctx context.Context, db sqlQueryable, typeTag string) (int64, error) {
	// typeTag format: "type:value" — split on first colon.
	idx := strings.Index(typeTag, ":")
	if idx < 0 {
		return 0, fmt.Errorf("property type tag %q is not in type:value format", typeTag)
	}
	tagType := typeTag[:idx]
	tagValue := tags.PadTagValue(typeTag[idx+1:])
	unpadded := typeTag[idx+1:]

	var tagDBID int64
	err := db.QueryRowContext(ctx, `
		SELECT t.DBID
		FROM Tags t
		JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		WHERE tt.Type = ? AND (t.Tag = ? OR t.Tag = ?)
		LIMIT 1
	`, tagType, tagValue, unpadded).Scan(&tagDBID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf(
			"property type tag %q not found in Tags table: %w",
			typeTag, errPropertyTypeTagNotFound,
		)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to resolve property type tag %q: %w", typeTag, err)
	}
	return tagDBID, nil
}

// FindMediaTitlesWithoutSentinel returns MediaTitle rows for the given system
// that have no Media row tagged with sentinelTag. sentinelTag must be in
// "type:value" format (e.g. "scraper.gamelist.xml:scraped").
func (db *MediaDB) FindMediaTitlesWithoutSentinel(
	ctx context.Context, systemDBID int64, sentinelTag string,
) ([]database.MediaTitle, error) {
	var titles []database.MediaTitle
	err := db.streamMediaTitlesWithoutSentinel(ctx, ctx, systemDBID, sentinelTag,
		func(t *database.MediaTitle) error {
			titles = append(titles, *t)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return titles, nil
}

// ForEachMediaTitleWithoutSentinel calls fn for every row
// FindMediaTitlesWithoutSentinel would return, in the same order, without
// holding them all. The row passed to fn is reused between calls.
//
// The query runs without cancellation (see GetTitlesBySystemID) and ctx is
// checked between rows instead.
func (db *MediaDB) ForEachMediaTitleWithoutSentinel(
	ctx context.Context, systemDBID int64, sentinelTag string, fn func(*database.MediaTitle) error,
) error {
	return db.streamMediaTitlesWithoutSentinel(context.WithoutCancel(ctx), ctx, systemDBID, sentinelTag, fn)
}

func (db *MediaDB) streamMediaTitlesWithoutSentinel(
	queryCtx, cancelCtx context.Context, systemDBID int64, sentinelTag string, fn func(*database.MediaTitle) error,
) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}

	idx := strings.Index(sentinelTag, ":")
	if idx < 0 {
		return fmt.Errorf("sentinelTag %q is not in type:value format", sentinelTag)
	}
	tagType := sentinelTag[:idx]
	tagPart := sentinelTag[idx+1:]
	tagDBIDs, err := findScraperSentinelTagDBIDs(cancelCtx, db.sql.Load(), tagType, tagPart)
	if err != nil {
		return fmt.Errorf("failed to find sentinel tag DBIDs: %w", err)
	}
	if len(tagDBIDs) == 0 {
		return forEachMediaTitleBySystemDBID(queryCtx, cancelCtx, db.sql.Load(), systemDBID, fn)
	}

	placeholders := prepareVariadic("?", ",", len(tagDBIDs))
	args := make([]any, 0, len(tagDBIDs)+1)
	args = append(args, systemDBID)
	for _, tagDBID := range tagDBIDs {
		args = append(args, tagDBID)
	}
	linkFilter, err := titleLinkFilter(queryCtx, db.sql.Load(), "mt")
	if err != nil {
		return err
	}
	// A link's sentinel is a copy of its target's, so only the title's own
	// media say whether the title was scraped.
	sentinelLinkFilter := ""
	if linkFilter != "" {
		sentinelLinkFilter = `
			  AND NOT EXISTS (SELECT 1 FROM MediaLinks ml WHERE ml.MediaDBID = m.DBID)`
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	stmt, err := db.sql.Load().PrepareContext(queryCtx, `
		SELECT mt.DBID, mt.SystemDBID, mt.Slug, mt.Name
		FROM MediaTitles mt
		WHERE mt.SystemDBID = ?`+linkFilter+`
		  AND NOT EXISTS (
			SELECT 1
			FROM Media m
			JOIN MediaTags mtag ON m.DBID = mtag.MediaDBID
			WHERE m.MediaTitleDBID = mt.DBID
			  AND mtag.TagDBID IN (`+placeholders+`)`+sentinelLinkFilter+`
		  )
	`)
	if err != nil {
		return fmt.Errorf("failed to prepare FindMediaTitlesWithoutSentinel: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(queryCtx, args...)
	if err != nil {
		return fmt.Errorf("failed to query FindMediaTitlesWithoutSentinel: %w", err)
	}
	return scanMediaTitleRows(cancelCtx, rows, fn)
}

// FindMediaTitleByDBID returns the MediaTitle with the given DBID, or nil, nil
// when not found.
func (db *MediaDB) FindMediaTitleByDBID(ctx context.Context, dbid int64) (*database.MediaTitle, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT DBID, SystemDBID, Slug, Name
		FROM MediaTitles
		WHERE DBID = ?
		LIMIT 1
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare FindMediaTitleByDBID: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var t database.MediaTitle
	err = stmt.QueryRowContext(ctx, dbid).Scan(&t.DBID, &t.SystemDBID, &t.Slug, &t.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // sql.ErrNoRows means not found; nil result is the "not found" sentinel
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan FindMediaTitleByDBID: %w", err)
	}
	return &t, nil
}

// FindMediaTitleBySystemAndSlug returns the MediaTitle matching systemDBID and
// slug, or nil, nil when not found.
func (db *MediaDB) FindMediaTitleBySystemAndSlug(
	ctx context.Context, systemDBID int64, slug string,
) (*database.MediaTitle, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT DBID, SystemDBID, Slug, Name
		FROM MediaTitles
		WHERE SystemDBID = ? AND Slug = ?
		LIMIT 1
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare FindMediaTitleBySystemAndSlug: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var t database.MediaTitle
	err = stmt.QueryRowContext(ctx, systemDBID, slug).Scan(&t.DBID, &t.SystemDBID, &t.Slug, &t.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // sql.ErrNoRows means not found; nil result is the "not found" sentinel
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan FindMediaTitleBySystemAndSlug: %w", err)
	}
	return &t, nil
}

// GetMediaTitleProperties returns all MediaTitleProperties rows for the given
// title. TypeTag is populated as "type:value" from the joined Tags/TagTypes rows.
func (db *MediaDB) GetMediaTitleProperties(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.MediaProperty, error) {
	return db.loadMediaTitleProperties(ctx, mediaTitleDBID)
}

func (db *MediaDB) loadMediaTitleProperties(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.MediaProperty, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	stmt, err := db.sql.Load().PrepareContext(ctx, mediaTitlePropertyQuery(
		"WHERE mtp.MediaTitleDBID = ?", propertyGroupOmit))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaTitleProperties: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaTitleDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitleProperties: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanProperties(rows)
}

// GetMediaTitlePropertiesByMediaTitleDBIDs returns properties grouped by
// MediaTitle DBID. Binary blobs are capped at MaxMediaPropertyBinaryBytes.
func (db *MediaDB) GetMediaTitlePropertiesByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	return db.loadMediaTitlePropertiesByMediaTitleDBIDs(ctx, mediaTitleDBIDs)
}

func (db *MediaDB) loadMediaTitlePropertiesByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	results := make(map[int64][]database.MediaProperty, len(mediaTitleDBIDs))
	if len(mediaTitleDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	args := int64Args(mediaTitleDBIDs)
	where := `WHERE mtp.MediaTitleDBID IN (` + prepareVariadic("?", ",", len(mediaTitleDBIDs)) + `)`
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(
		ctx, mediaTitlePropertyQuery(where, propertyGroupInclude), args...,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitlePropertiesByMediaTitleDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedProperties(rows)
}

func (db *MediaDB) GetMediaTitlePropertyMetadata(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.MediaProperty, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	stmt, err := db.sql.Load().PrepareContext(ctx, mediaTitlePropertyMetadataQuery(
		"WHERE mtp.MediaTitleDBID = ?", propertyGroupOmit,
	))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaTitlePropertyMetadata: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaTitleDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitlePropertyMetadata: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanPropertyMetadata(rows)
}

func (db *MediaDB) GetMediaTitlePropertyMetadataByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	results := make(map[int64][]database.MediaProperty, len(mediaTitleDBIDs))
	if len(mediaTitleDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	args := int64Args(mediaTitleDBIDs)
	where := `WHERE mtp.MediaTitleDBID IN (` + prepareVariadic("?", ",", len(mediaTitleDBIDs)) + `)`
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(
		ctx, mediaTitlePropertyMetadataQuery(where, propertyGroupInclude), args...,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitlePropertyMetadataByMediaTitleDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedPropertyMetadata(rows)
}

// GetMediaProperties returns all MediaProperties rows for the given Media record.
// TypeTag is populated as "type:value" from the joined Tags/TagTypes rows.
func (db *MediaDB) GetMediaProperties(ctx context.Context, mediaDBID int64) ([]database.MediaProperty, error) {
	return db.loadMediaProperties(ctx, mediaDBID)
}

func (db *MediaDB) loadMediaProperties(
	ctx context.Context, mediaDBID int64,
) ([]database.MediaProperty, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	stmt, err := db.sql.Load().PrepareContext(ctx, mediaPropertyQuery("WHERE mp.MediaDBID = ?", propertyGroupOmit))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaProperties: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaProperties: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanProperties(rows)
}

// GetMediaPropertiesByMediaDBIDs returns properties grouped by Media DBID.
// Binary blobs are capped at MaxMediaPropertyBinaryBytes.
func (db *MediaDB) GetMediaPropertiesByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	return db.loadMediaPropertiesByMediaDBIDs(ctx, mediaDBIDs)
}

func (db *MediaDB) loadMediaPropertiesByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	results := make(map[int64][]database.MediaProperty, len(mediaDBIDs))
	if len(mediaDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	args := int64Args(mediaDBIDs)
	where := `WHERE mp.MediaDBID IN (` + prepareVariadic("?", ",", len(mediaDBIDs)) + `)`
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(
		ctx, mediaPropertyQuery(where, propertyGroupInclude), args...,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaPropertiesByMediaDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedProperties(rows)
}

func (db *MediaDB) GetMediaPropertyMetadata(ctx context.Context, mediaDBID int64) ([]database.MediaProperty, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	query := mediaPropertyMetadataQuery("WHERE mp.MediaDBID = ?", propertyGroupOmit)
	stmt, err := db.sql.Load().PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaPropertyMetadata: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaPropertyMetadata: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanPropertyMetadata(rows)
}

func (db *MediaDB) GetMediaPropertyMetadataByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	results := make(map[int64][]database.MediaProperty, len(mediaDBIDs))
	if len(mediaDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	args := int64Args(mediaDBIDs)
	where := `WHERE mp.MediaDBID IN (` + prepareVariadic("?", ",", len(mediaDBIDs)) + `)`
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(
		ctx, mediaPropertyMetadataQuery(where, propertyGroupInclude), args...,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaPropertyMetadataByMediaDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedPropertyMetadata(rows)
}

// GetMediaWithTitleAndSystem fetches a Media record together with its parent
// MediaTitle and System via a single JOIN query. Returns nil, nil when the
// mediaDBID does not exist. IsMissing is NOT filtered.
func (db *MediaDB) GetMediaWithTitleAndSystem(ctx context.Context, mediaDBID int64) (*database.MediaFullRow, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT
			m.DBID, m.Path, m.ParentDir, m.SortName, m.IsMissing, m.MediaTitleDBID, m.SystemDBID,
			mt.DBID, mt.Slug, mt.SecondarySlug, mt.Name, mt.SlugLength, mt.SlugWordCount, mt.SystemDBID,
			mt.DisambiguationTypes,
			s.DBID, s.SystemID, s.Name
		FROM Media m
		INNER JOIN MediaTitles mt ON m.MediaTitleDBID = mt.DBID
		INNER JOIN Systems s ON mt.SystemDBID = s.DBID
		WHERE m.DBID = ?
		LIMIT 1
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaWithTitleAndSystem: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	var row database.MediaFullRow
	err = stmt.QueryRowContext(ctx, mediaDBID).Scan(
		&row.DBID, &row.Path, &row.ParentDir, &row.SortName, &row.IsMissing,
		&row.MediaTitleDBID, &row.SystemDBID,
		&row.Title.DBID, &row.Title.Slug, &row.Title.SecondarySlug, &row.Title.Name,
		&row.Title.SlugLength, &row.Title.SlugWordCount, &row.Title.SystemDBID,
		&row.Title.DisambiguationTypes,
		&row.System.DBID, &row.System.SystemID, &row.System.Name,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // sql.ErrNoRows means not found; nil result is the "not found" sentinel
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan GetMediaWithTitleAndSystem: %w", err)
	}
	return &row, nil
}

// GetMediaWithTitleAndSystemByIDs implements MediaDBI. The lookup runs in
// batchLookupIDsPerQuery-sized chunks: one IN list holding every requested ID,
// joined against MediaTitles and Systems, is what exceeded the browse request
// budget on a page of a thousand container directories.
func (db *MediaDB) GetMediaWithTitleAndSystemByIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64]database.MediaFullRow, error) {
	results := make(map[int64]database.MediaFullRow, len(mediaDBIDs))
	if len(mediaDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	for chunk := range slices.Chunk(dedupeInt64s(mediaDBIDs), batchLookupIDsPerQuery) {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("GetMediaWithTitleAndSystemByIDs interrupted: %w", err)
		}
		if err := db.appendMediaFullRowsByIDs(ctx, chunk, results); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (db *MediaDB) appendMediaFullRowsByIDs(
	ctx context.Context, mediaDBIDs []int64, results map[int64]database.MediaFullRow,
) error {
	args := int64Args(mediaDBIDs)
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT
			m.DBID, m.Path, m.ParentDir, m.SortName, m.IsMissing, m.MediaTitleDBID, m.SystemDBID,
			mt.DBID, mt.Slug, mt.SecondarySlug, mt.Name, mt.SlugLength, mt.SlugWordCount, mt.SystemDBID,
			mt.DisambiguationTypes,
			s.DBID, s.SystemID, s.Name
		FROM Media m
		INNER JOIN MediaTitles mt ON m.MediaTitleDBID = mt.DBID
		INNER JOIN Systems s ON mt.SystemDBID = s.DBID
		WHERE m.DBID IN (`+prepareVariadic("?", ",", len(mediaDBIDs))+`)
	`, args...)
	if err != nil {
		return fmt.Errorf("failed to query GetMediaWithTitleAndSystemByIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	for rows.Next() {
		var row database.MediaFullRow
		if err := rows.Scan(
			&row.DBID, &row.Path, &row.ParentDir, &row.SortName, &row.IsMissing,
			&row.MediaTitleDBID, &row.SystemDBID,
			&row.Title.DBID, &row.Title.Slug, &row.Title.SecondarySlug, &row.Title.Name,
			&row.Title.SlugLength, &row.Title.SlugWordCount, &row.Title.SystemDBID,
			&row.Title.DisambiguationTypes,
			&row.System.DBID, &row.System.SystemID, &row.System.Name,
		); err != nil {
			return fmt.Errorf("failed to scan GetMediaWithTitleAndSystemByIDs: %w", err)
		}
		results[row.DBID] = row
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate GetMediaWithTitleAndSystemByIDs: %w", err)
	}
	return nil
}

// GetMediaTagsByMediaDBID returns the file-level tags (MediaTags) for a single
// Media row, ordered by type then tag value.
func (db *MediaDB) GetMediaTagsByMediaDBID(ctx context.Context, mediaDBID int64) ([]database.TagInfo, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM MediaTags
		JOIN Tags ON MediaTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTags.MediaDBID = ?
		ORDER BY TagTypes.Type, Tags.Tag
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaTagsByMediaDBID: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTagsByMediaDBID: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanTagInfos(rows)
}

// GetMediaTagsByMediaDBIDs implements MediaDBI. Like the full-row lookup it
// queries in batchLookupIDsPerQuery-sized chunks, so a caller-sized ID list
// cannot build one oversized IN list.
func (db *MediaDB) GetMediaTagsByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	results := make(map[int64][]database.TagInfo, len(mediaDBIDs))
	if len(mediaDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	// Chunks are disjoint because the IDs are deduplicated first, so each media
	// row's tags are grouped by exactly one chunk and copying cannot double them.
	for chunk := range slices.Chunk(dedupeInt64s(mediaDBIDs), batchLookupIDsPerQuery) {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("GetMediaTagsByMediaDBIDs interrupted: %w", err)
		}
		chunkTags, err := db.mediaTagsForIDs(ctx, chunk)
		if err != nil {
			return nil, err
		}
		maps.Copy(results, chunkTags)
	}
	return results, nil
}

func (db *MediaDB) mediaTagsForIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	args := int64Args(mediaDBIDs)
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT MediaTags.MediaDBID, Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM MediaTags
		JOIN Tags ON MediaTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTags.MediaDBID IN (`+prepareVariadic("?", ",", len(mediaDBIDs))+`)
		ORDER BY MediaTags.MediaDBID, TagTypes.Type, Tags.Tag
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTagsByMediaDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedTagInfos(rows)
}

// GetMediaTitleTagsByMediaTitleDBID returns the title-level tags (MediaTitleTags)
// for a single MediaTitle row, ordered by type then tag value.
func (db *MediaDB) GetMediaTitleTagsByMediaTitleDBID(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.TagInfo, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	stmt, err := db.sql.Load().PrepareContext(ctx, `
		SELECT Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM MediaTitleTags
		JOIN Tags ON MediaTitleTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTitleTags.MediaTitleDBID = ?
		ORDER BY TagTypes.Type, Tags.Tag
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare GetMediaTitleTagsByMediaTitleDBID: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, mediaTitleDBID)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitleTagsByMediaTitleDBID: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanTagInfos(rows)
}

func (db *MediaDB) GetMediaTitleTagsByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	results := make(map[int64][]database.TagInfo, len(mediaTitleDBIDs))
	if len(mediaTitleDBIDs) == 0 {
		return results, nil
	}
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	args := int64Args(mediaTitleDBIDs)
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT MediaTitleTags.MediaTitleDBID, Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM MediaTitleTags
		JOIN Tags ON MediaTitleTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTitleTags.MediaTitleDBID IN (`+prepareVariadic("?", ",", len(mediaTitleDBIDs))+`)
		ORDER BY MediaTitleTags.MediaTitleDBID, TagTypes.Type, Tags.Tag
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query GetMediaTitleTagsByMediaTitleDBIDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	return scanGroupedTagInfos(rows)
}

// GetMediaTagsByMediaRefs returns the merged file-level and title-level tags
// for each referenced media row, keyed by MediaDBID, matching the tag view
// media.search attaches to results.
func (db *MediaDB) GetMediaTagsByMediaRefs(
	ctx context.Context, refs []database.MediaRef,
) (map[int64][]database.TagInfo, error) {
	if len(refs) == 0 {
		return map[int64][]database.TagInfo{}, nil
	}
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return nil, ErrNullSQL
	}
	merged, err := fetchTagsByRefs(ctx, sqlDB, refs)
	db.NoteCorruption(err)
	return merged, err
}

type propertyGroupMode int

const (
	propertyGroupOmit propertyGroupMode = iota
	propertyGroupInclude
)

func propertySelectColumns(entityIDColumn string, groupMode propertyGroupMode) string {
	parts := []string{}
	if groupMode == propertyGroupInclude {
		parts = append(parts, entityIDColumn)
	}
	dataColumn := fmt.Sprintf(
		"CASE WHEN mb.Data IS NOT NULL AND length(mb.Data) <= %d THEN mb.Data ELSE NULL END",
		database.MaxMediaPropertyBinaryBytes,
	)
	parts = append(parts,
		"tt.Type || ':' || t.Tag",
		"TypeTagDBID",
		"Text",
		"BlobDBID",
		"ContentType",
		"CASE WHEN mb.Data IS NOT NULL THEN length(mb.Data) ELSE NULL END",
		dataColumn,
	)
	return strings.Join(parts, ", ")
}

func propertyMetadataSelectColumns(entityIDColumn string, groupMode propertyGroupMode) string {
	parts := []string{}
	if groupMode == propertyGroupInclude {
		parts = append(parts, entityIDColumn)
	}
	parts = append(parts,
		"tt.Type || ':' || t.Tag",
		"TypeTagDBID",
		"Text",
		"BlobDBID",
		"ContentType",
		"CASE WHEN mb.Data IS NOT NULL THEN length(mb.Data) ELSE NULL END",
	)
	return strings.Join(parts, ", ")
}

// The property query builders below join with CROSS JOIN, which SQLite
// treats as an inner join whose nesting order is fixed left to right. Without
// it, and without fresh statistics on the property tables, the planner drives
// a lookup of many IDs from TagTypes outward and probes the property index
// once per tag per requested ID - a few thousand IDs then take minutes on a
// MiSTer. Starting from the property table keeps every lookup at one index
// search per requested ID whatever the statistics say.
func mediaTitlePropertyQuery(where string, groupMode propertyGroupMode) string {
	return `
		SELECT ` + propertySelectColumns("mtp.MediaTitleDBID", groupMode) + `
		FROM MediaTitleProperties mtp
		CROSS JOIN Tags t      ON mtp.TypeTagDBID = t.DBID
		CROSS JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		LEFT JOIN MediaBlobs mb ON mtp.BlobDBID = mb.DBID
		` + where
}

func mediaTitlePropertyMetadataQuery(where string, groupMode propertyGroupMode) string {
	return `
		SELECT ` + propertyMetadataSelectColumns("mtp.MediaTitleDBID", groupMode) + `
		FROM MediaTitleProperties mtp
		CROSS JOIN Tags t      ON mtp.TypeTagDBID = t.DBID
		CROSS JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		LEFT JOIN MediaBlobs mb ON mtp.BlobDBID = mb.DBID
		` + where
}

func mediaPropertyQuery(where string, groupMode propertyGroupMode) string {
	return `
		SELECT ` + propertySelectColumns("mp.MediaDBID", groupMode) + `
		FROM MediaProperties mp
		CROSS JOIN Tags t      ON mp.TypeTagDBID = t.DBID
		CROSS JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		LEFT JOIN MediaBlobs mb ON mp.BlobDBID = mb.DBID
		` + where
}

func mediaPropertyMetadataQuery(where string, groupMode propertyGroupMode) string {
	return `
		SELECT ` + propertyMetadataSelectColumns("mp.MediaDBID", groupMode) + `
		FROM MediaProperties mp
		CROSS JOIN Tags t      ON mp.TypeTagDBID = t.DBID
		CROSS JOIN TagTypes tt ON t.TypeDBID = tt.DBID
		LEFT JOIN MediaBlobs mb ON mp.BlobDBID = mb.DBID
		` + where
}

// tagInfoKey identifies a tag after unpadding. A database written before
// numeric values were padded can hold both "players:0002" and "players:2" as
// separate rows; both read back as "players:2", so they are one tag to a caller
// and must be returned once.
type tagInfoKey struct {
	typ string
	tag string
}

func scanTagInfos(rows *sql.Rows) ([]database.TagInfo, error) {
	result := make([]database.TagInfo, 0)
	seen := make(map[tagInfoKey]struct{})
	for rows.Next() {
		var t database.TagInfo
		if err := rows.Scan(&t.Tag, &t.Type, &t.Label); err != nil {
			return nil, fmt.Errorf("failed to scan TagInfo: %w", err)
		}
		t.Tag = tags.UnpadTagValue(t.Tag)
		key := tagInfoKey{typ: t.Type, tag: t.Tag}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, t)
	}
	return result, rows.Err()
}

type groupedTagInfoKey struct {
	tagInfoKey
	dbid int64
}

func scanGroupedTagInfos(rows *sql.Rows) (map[int64][]database.TagInfo, error) {
	result := make(map[int64][]database.TagInfo)
	seen := make(map[groupedTagInfoKey]struct{})
	for rows.Next() {
		var dbid int64
		var t database.TagInfo
		if err := rows.Scan(&dbid, &t.Tag, &t.Type, &t.Label); err != nil {
			return nil, fmt.Errorf("failed to scan grouped TagInfo: %w", err)
		}
		t.Tag = tags.UnpadTagValue(t.Tag)
		key := groupedTagInfoKey{tagInfoKey: tagInfoKey{typ: t.Type, tag: t.Tag}, dbid: dbid}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		result[dbid] = append(result[dbid], t)
	}
	return result, rows.Err()
}

func scanProperties(rows *sql.Rows) ([]database.MediaProperty, error) {
	var props []database.MediaProperty
	for rows.Next() {
		var p database.MediaProperty
		var blobDBID sql.NullInt64
		var contentType sql.NullString
		var blobSize sql.NullInt64
		var binary []byte
		if err := rows.Scan(
			&p.TypeTag, &p.TypeTagDBID, &p.Text,
			&blobDBID, &contentType, &blobSize, &binary,
		); err != nil {
			return nil, fmt.Errorf("failed to scan MediaProperty: %w", err)
		}
		setPropertyBlobFields(&p, blobDBID, contentType, blobSize, binary)
		props = append(props, p)
	}
	if props == nil {
		props = []database.MediaProperty{}
	}
	return props, rows.Err()
}

func scanPropertyMetadata(rows *sql.Rows) ([]database.MediaProperty, error) {
	var props []database.MediaProperty
	for rows.Next() {
		prop, err := scanPropertyMetadataRow(rows)
		if err != nil {
			return nil, err
		}
		props = append(props, prop)
	}
	if props == nil {
		props = []database.MediaProperty{}
	}
	return props, rows.Err()
}

func scanGroupedProperties(rows *sql.Rows) (map[int64][]database.MediaProperty, error) {
	result := make(map[int64][]database.MediaProperty)
	for rows.Next() {
		var dbid int64
		prop, err := scanPropertyWithDBID(rows, &dbid)
		if err != nil {
			return nil, err
		}
		result[dbid] = append(result[dbid], prop)
	}
	return result, rows.Err()
}

func scanGroupedPropertyMetadata(rows *sql.Rows) (map[int64][]database.MediaProperty, error) {
	result := make(map[int64][]database.MediaProperty)
	for rows.Next() {
		var dbid int64
		prop, err := scanPropertyMetadataWithDBID(rows, &dbid)
		if err != nil {
			return nil, err
		}
		result[dbid] = append(result[dbid], prop)
	}
	return result, rows.Err()
}

func scanPropertyWithDBID(rows *sql.Rows, dbid *int64) (database.MediaProperty, error) {
	var p database.MediaProperty
	var blobDBID sql.NullInt64
	var contentType sql.NullString
	var blobSize sql.NullInt64
	var binary []byte
	if err := rows.Scan(
		dbid, &p.TypeTag, &p.TypeTagDBID, &p.Text,
		&blobDBID, &contentType, &blobSize, &binary,
	); err != nil {
		return database.MediaProperty{}, fmt.Errorf("failed to scan grouped MediaProperty: %w", err)
	}
	setPropertyBlobFields(&p, blobDBID, contentType, blobSize, binary)
	return p, nil
}

func scanPropertyMetadataRow(rows *sql.Rows) (database.MediaProperty, error) {
	var p database.MediaProperty
	var blobDBID sql.NullInt64
	var contentType sql.NullString
	var blobSize sql.NullInt64
	if err := rows.Scan(
		&p.TypeTag, &p.TypeTagDBID, &p.Text,
		&blobDBID, &contentType, &blobSize,
	); err != nil {
		return database.MediaProperty{}, fmt.Errorf("failed to scan MediaProperty metadata: %w", err)
	}
	setPropertyBlobFields(&p, blobDBID, contentType, blobSize, nil)
	return p, nil
}

func scanPropertyMetadataWithDBID(rows *sql.Rows, dbid *int64) (database.MediaProperty, error) {
	var p database.MediaProperty
	var blobDBID sql.NullInt64
	var contentType sql.NullString
	var blobSize sql.NullInt64
	if err := rows.Scan(
		dbid, &p.TypeTag, &p.TypeTagDBID, &p.Text,
		&blobDBID, &contentType, &blobSize,
	); err != nil {
		return database.MediaProperty{}, fmt.Errorf("failed to scan grouped MediaProperty metadata: %w", err)
	}
	setPropertyBlobFields(&p, blobDBID, contentType, blobSize, nil)
	return p, nil
}

func setPropertyBlobFields(
	p *database.MediaProperty,
	blobDBID sql.NullInt64,
	contentType sql.NullString,
	blobSize sql.NullInt64,
	binary []byte,
) {
	if blobDBID.Valid {
		p.BlobDBID = &blobDBID.Int64
	}
	p.ContentType = contentType.String
	if blobSize.Valid {
		p.BlobSize = blobSize.Int64
	}
	p.Binary = binary
}

func int64Args(values []int64) []any {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	return args
}

// dedupeInt64s drops repeated IDs, keeping first-seen order. A chunked IN query
// needs this: one IN list returns a row once however many times its ID appears,
// but the same ID landing in two chunks would return its rows twice.
func dedupeInt64s(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// scanContainerDirRows appends the direct media rows of childDirs into
// childDirRows and reports how many it read.
func (db *MediaDB) scanContainerDirRows(
	ctx context.Context,
	systemDBID int64,
	childDirs []string,
	childDirRows map[string][]database.Media,
) (int, error) {
	args := make([]any, 0, 1+len(childDirs))
	args = append(args, systemDBID)
	for _, childDir := range childDirs {
		args = append(args, childDir)
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders.
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND IsMissing = 0 AND ParentDir IN (`+
		prepareVariadic("?", ",", len(childDirs))+`)`, args...)
	if err != nil {
		return 0, fmt.Errorf("resolve singleton aliases query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	scanned := 0
	for rows.Next() {
		var m database.Media
		if scanErr := rows.Scan(
			&m.DBID, &m.MediaTitleDBID, &m.SystemDBID, &m.Path, &m.ParentDir, &m.IsMissing,
		); scanErr != nil {
			return scanned, fmt.Errorf("resolve singleton aliases scan: %w", scanErr)
		}
		childDirRows[m.ParentDir] = append(childDirRows[m.ParentDir], m)
		scanned++
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return scanned, fmt.Errorf("resolve singleton aliases rows: %w", rowsErr)
	}
	return scanned, nil
}

// scanLargeContainerDir reads one candidate directory's direct media rows
// until they settle that it has no launch target, and returns nil then. A
// directory that may still be one game is read in full.
func (db *MediaDB) scanLargeContainerDir(
	ctx context.Context, systemDBID int64, childDir string,
) (dirRows []database.Media, read int, err error) {
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT DBID, MediaTitleDBID, SystemDBID, Path, ParentDir, IsMissing
		FROM Media
		WHERE SystemDBID = ? AND IsMissing = 0 AND ParentDir = ?`, systemDBID, childDir)
	if err != nil {
		return nil, 0, fmt.Errorf("resolve singleton aliases query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sel container.LaunchSelector
	for rows.Next() {
		var m database.Media
		if scanErr := rows.Scan(
			&m.DBID, &m.MediaTitleDBID, &m.SystemDBID, &m.Path, &m.ParentDir, &m.IsMissing,
		); scanErr != nil {
			return nil, read, fmt.Errorf("resolve singleton aliases scan: %w", scanErr)
		}
		read++
		sel.Add(&m)
		if sel.Decided() {
			return nil, read, nil
		}
		dirRows = append(dirRows, m)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, read, fmt.Errorf("resolve singleton aliases rows: %w", rowsErr)
	}
	return dirRows, read, nil
}

// ResolveSingletonContainerAliases implements MediaDBI.
// It fetches the direct media rows of the candidate child directories in
// aliasCandidatesPerQuery-sized ParentDir IN queries and returns one
// SingletonContainerAlias per candidate that collapses to a single logical
// launch target. Candidates whose recursive FileCount exceeds their direct row
// count contain nested subdirectories and are omitted, as are ambiguous file
// sets. Tags and ZapScriptTags are populated via two batch queries plus
// in-memory disambiguation — the same approach used by the search path.
func (db *MediaDB) ResolveSingletonContainerAliases(
	ctx context.Context,
	systemDBID int64,
	dirCandidates []database.SingletonAliasCandidate,
) ([]database.SingletonContainerAlias, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	if len(dirCandidates) == 0 {
		return nil, nil //nolint:nilnil // empty result is the "no aliases" sentinel, not an error
	}

	// Per-step timing, emitted once at debug level so the on-device breakdown of
	// a slow resolution is visible without changing behaviour.
	var inScanDur, fullRowsDur, tagsDur, zapDur, coverDur time.Duration
	var inScanRows, inScanChunks int
	defer func() {
		log.Debug().
			Int("candidates", len(dirCandidates)).
			Int("inScanChunks", inScanChunks).
			Int("inScanRows", inScanRows).
			Dur("inScanDuration", inScanDur).
			Dur("fullRowsDuration", fullRowsDur).
			Dur("tagsDuration", tagsDur).
			Dur("zapScriptDuration", zapDur).
			Dur("coverFlagsDuration", coverDur).
			Msg("resolve singleton aliases step timing")
	}()

	// Repeated candidates collapse to one entry so a directory's rows are never
	// scanned by two chunks and appended twice.
	expectedCounts := make(map[string]int, len(dirCandidates))
	preferredPaths := make(map[string]string)
	childDirs := make([]string, 0, len(dirCandidates))
	for _, c := range dirCandidates {
		childDir := c.ChildDir
		if !strings.HasSuffix(childDir, "/") {
			childDir += "/"
		}
		if _, seen := expectedCounts[childDir]; !seen {
			childDirs = append(childDirs, childDir)
		}
		expectedCounts[childDir] = c.FileCount
		if c.PreferredPath != "" {
			preferredPaths[childDir] = c.PreferredPath
		}
	}

	// The direct media rows of the candidate dirs, served by
	// idx_media_parentdir_system. The scan is chunked because a browse page size
	// is client-supplied: one IN list per page put a thousand seeks in a single
	// query and left no budget for the lookups that follow it.
	childDirRows := make(map[string][]database.Media, len(childDirs))
	inScanStart := time.Now()
	// A directory with many files is read on its own and only until its rows
	// rule out every launch target: a folder of 20,000 demo disks took about
	// 4.7 s to read in full on a MiSTer, every time its parent was browsed,
	// to learn that it is not one game.
	smallDirs := make([]string, 0, len(childDirs))
	for _, childDir := range childDirs {
		if expectedCounts[childDir] <= aliasStreamMinFiles {
			smallDirs = append(smallDirs, childDir)
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("resolve singleton aliases interrupted: %w", ctxErr)
		}
		dirRows, read, scanErr := db.scanLargeContainerDir(ctx, systemDBID, childDir)
		if scanErr != nil {
			return nil, scanErr
		}
		inScanRows += read
		inScanChunks++
		if dirRows != nil {
			childDirRows[childDir] = dirRows
		}
	}
	childDirs = smallDirs
	for chunk := range slices.Chunk(childDirs, aliasCandidatesPerQuery) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("resolve singleton aliases interrupted: %w", ctxErr)
		}
		chunkRows, scanErr := db.scanContainerDirRows(ctx, systemDBID, chunk, childDirRows)
		if scanErr != nil {
			return nil, scanErr
		}
		inScanRows += chunkRows
		inScanChunks++
	}
	inScanDur = time.Since(inScanStart)

	// For each candidate dir: skip if the recursive FileCount exceeds the
	// direct rows (media in nested subdirectories). Otherwise apply
	// container.SelectLaunchMedia's rule to pick the launch target (mirrors the
	// logic in FindSingleContainerLaunchMedia).
	type resolved struct {
		childDir  string
		discs     []database.Media
		media     database.Media
		multiDisc bool
	}
	candidates := make([]resolved, 0, len(childDirRows))
	for childDir, directRows := range childDirRows {
		if len(directRows) != expectedCounts[childDir] {
			continue
		}
		var sel container.LaunchSelector
		for i := range directRows {
			sel.Add(&directRows[i])
		}
		chosen := sel.Result()
		if chosen == nil {
			continue
		}
		multiDisc := sel.MultiDisc()
		// Only a disc set has a choice to make: a playlist or a cue sheet
		// stands in for its directory whatever was played.
		if preferred := preferredPaths[childDir]; multiDisc && preferred != "" {
			for i := range directRows {
				if directRows[i].Path == preferred {
					chosen = &directRows[i]
					break
				}
			}
		}
		c := resolved{childDir: childDir, media: *chosen, multiDisc: multiDisc}
		if multiDisc {
			c.discs = directRows
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		return nil, nil //nolint:nilnil // empty result is the "no aliases" sentinel, not an error
	}

	// Batch-fetch full rows (title + system) and file-level tags.
	mediaDBIDs := make([]int64, 0, len(candidates))
	for i := range candidates {
		c := &candidates[i]
		mediaDBIDs = append(mediaDBIDs, c.media.DBID)
	}
	// A disc set's entry shows the user flags of all its discs, so their
	// tags are read in the same query as the launch discs'.
	tagDBIDs := slices.Clone(mediaDBIDs)
	for i := range candidates {
		c := &candidates[i]
		for i := range c.discs {
			if c.discs[i].DBID != c.media.DBID {
				tagDBIDs = append(tagDBIDs, c.discs[i].DBID)
			}
		}
	}
	fullRowsStart := time.Now()
	fullRows, err := db.GetMediaWithTitleAndSystemByIDs(ctx, mediaDBIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve singleton aliases full rows: %w", err)
	}
	fullRowsDur = time.Since(fullRowsStart)
	tagsStart := time.Now()
	tagsMap, err := db.GetMediaTagsByMediaDBIDs(ctx, tagDBIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve singleton aliases tags: %w", err)
	}
	tagsDur = time.Since(tagsStart)

	// Build the alias list and a parallel synthetic results slice carrying each
	// title's stored DisambiguationTypes, which attachZapScriptTags reads to
	// populate ZapScriptTags (same path as the search/browse queries).
	aliases := make([]database.SingletonContainerAlias, 0, len(candidates))
	synthetic := make([]database.SearchResultWithCursor, 0, len(candidates))
	for i := range candidates {
		c := &candidates[i]
		row, ok := fullRows[c.media.DBID]
		if !ok {
			continue
		}
		mediaTags := tagsMap[c.media.DBID]
		if mediaTags == nil {
			mediaTags = []database.TagInfo{}
		}
		if c.multiDisc {
			discTags := make([][]database.TagInfo, 0, len(c.discs))
			for i := range c.discs {
				discTags = append(discTags, tagsMap[c.discs[i].DBID])
			}
			mediaTags = database.MergeDiscSetUserTags(mediaTags, discTags...)
		}
		aliases = append(aliases, database.SingletonContainerAlias{
			ChildDir:  c.childDir,
			Row:       row,
			Tags:      mediaTags,
			MultiDisc: c.multiDisc,
		})
		synthetic = append(synthetic, database.SearchResultWithCursor{
			SystemID:            row.System.SystemID,
			Name:                row.Title.Name,
			MediaID:             row.DBID,
			MediaTitleID:        row.Title.DBID,
			Tags:                mediaTags,
			DisambiguationTypes: row.Title.DisambiguationTypes,
		})
	}

	// Populate ZapScriptTags from each title's precomputed disambiguating types.
	zapStart := time.Now()
	if err := attachZapScriptTags(ctx, db.sql.Load(), synthetic); err != nil {
		return nil, fmt.Errorf("resolve singleton aliases disambiguation: %w", err)
	}
	zapDur = time.Since(zapStart)
	for i := range aliases {
		aliases[i].ZapScriptTags = synthetic[i].ZapScriptTags
	}

	// Batch cover-flag check: one indexed UNION ALL query for all alias media.
	// Populates HasCover so aliased directory entries show art in the grid.
	coverStart := time.Now()
	if err := fetchAndAttachCoverFlags(ctx, db.sql.Load(), synthetic); err != nil {
		return nil, fmt.Errorf("resolve singleton aliases cover flags: %w", err)
	}
	coverDur = time.Since(coverStart)
	for i := range aliases {
		aliases[i].HasCover = synthetic[i].HasCover
	}

	return aliases, nil
}

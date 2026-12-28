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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/rs/zerolog/log"
)

// generateSlugCacheKey creates a consistent hash for a slug resolution query.
// The cache key is based on systemID, slug, and sorted tag filters to ensure
// deterministic caching regardless of input order.
func generateSlugCacheKey(systemID, slug string, tagFilters []zapscript.TagFilter) (string, error) {
	// Normalize inputs to ensure consistent hashing
	type cacheKeyInput struct {
		SystemID string                `json:"systemId"`
		Slug     string                `json:"slug"`
		Tags     []zapscript.TagFilter `json:"tags"`
	}

	normalized := cacheKeyInput{
		SystemID: strings.ToLower(strings.TrimSpace(systemID)),
		Slug:     strings.ToLower(strings.TrimSpace(slug)),
		Tags:     make([]zapscript.TagFilter, len(tagFilters)),
	}

	// Copy and sort tags for consistent ordering (by Type, then Value, then Operator)
	copy(normalized.Tags, tagFilters)
	sort.Slice(normalized.Tags, func(i, j int) bool {
		if normalized.Tags[i].Type != normalized.Tags[j].Type {
			return normalized.Tags[i].Type < normalized.Tags[j].Type
		}
		if normalized.Tags[i].Value != normalized.Tags[j].Value {
			return normalized.Tags[i].Value < normalized.Tags[j].Value
		}
		return normalized.Tags[i].Operator < normalized.Tags[j].Operator
	})

	// Marshal to JSON with consistent ordering
	keyBytes, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("failed to marshal slug cache key: %w", err)
	}

	// Generate SHA256 hash
	hash := sha256.Sum256(keyBytes)
	return hex.EncodeToString(hash[:]), nil
}

// GetCachedSlugResolution retrieves a cached slug resolution result.
// Returns the resolution and true if found; otherwise the zero value and false.
func (db *MediaDB) GetCachedSlugResolution(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
) (database.SlugResolution, bool) {
	if db.sql.Load() == nil {
		return database.SlugResolution{}, false
	}

	cacheKey, err := generateSlugCacheKey(systemID, slug, tagFilters)
	if err != nil {
		log.Warn().Err(err).Msg("failed to generate slug cache key for lookup")
		return database.SlugResolution{}, false
	}

	var resolution database.SlugResolution
	err = db.sql.Load().QueryRowContext(ctx,
		"SELECT MediaDBID, Strategy, Confidence FROM SlugResolutionCache WHERE CacheKey = ?",
		cacheKey).Scan(&resolution.MediaDBID, &resolution.Strategy, &resolution.Confidence)
	if errors.Is(err, sql.ErrNoRows) {
		return database.SlugResolution{}, false
	}
	if err != nil {
		log.Warn().Err(err).Str("cacheKey", cacheKey).Msg("failed to get cached slug resolution")
		return database.SlugResolution{}, false
	}

	log.Debug().
		Str("system_id", systemID).
		Str("slug", slug).
		Int64("media_dbid", resolution.MediaDBID).
		Str("strategy", resolution.Strategy).
		Float64("confidence", resolution.Confidence).
		Msg("slug resolution cache hit")

	return resolution, true
}

// GetCachedSlugResolutionMedia reads a cached slug resolution and the media
// it names in one query, leaving out the media's tags. A launch needs only
// the media's path and system, and a cache hit is the common tap, so it is
// spared the tag query GetMediaByDBID makes. Missing media is not a hit.
func (db *MediaDB) GetCachedSlugResolutionMedia(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
) (database.SlugResolution, database.SearchResultWithCursor, bool) {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}

	cacheKey, err := generateSlugCacheKey(systemID, slug, tagFilters)
	if err != nil {
		log.Warn().Err(err).Msg("failed to generate slug cache key for lookup")
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}

	var resolution database.SlugResolution
	var media database.SearchResultWithCursor
	err = sqlDB.QueryRowContext(ctx, `
		SELECT
			SlugResolutionCache.MediaDBID,
			SlugResolutionCache.Strategy,
			SlugResolutionCache.Confidence,
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path
		FROM SlugResolutionCache
		INNER JOIN Media ON Media.DBID = SlugResolutionCache.MediaDBID
		INNER JOIN MediaTitles ON Media.MediaTitleDBID = MediaTitles.DBID
		INNER JOIN Systems ON MediaTitles.SystemDBID = Systems.DBID
		WHERE SlugResolutionCache.CacheKey = ? AND Media.IsMissing = 0
	`, cacheKey).Scan(
		&resolution.MediaDBID, &resolution.Strategy, &resolution.Confidence,
		&media.SystemID, &media.Name, &media.Path,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}
	if err != nil {
		log.Warn().Err(err).Str("cacheKey", cacheKey).Msg("failed to get cached slug resolution media")
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}
	media.MediaID = resolution.MediaDBID

	log.Debug().
		Str("system_id", systemID).
		Str("slug", slug).
		Int64("media_dbid", resolution.MediaDBID).
		Str("strategy", resolution.Strategy).
		Float64("confidence", resolution.Confidence).
		Msg("slug resolution cache hit")

	return resolution, media, true
}

// ErrUnscoredSlugResolution is returned when a resolution is offered to the
// cache without a usable confidence score.
var ErrUnscoredSlugResolution = errors.New("slug resolution has no usable confidence score")

// SetCachedSlugResolution stores a successful slug resolution in the cache.
// A resolution whose confidence is not a score between 0 and 1 is refused:
// the point of caching the score is that a hit reports what the match
// actually made, and a zero left behind by a caller that filled in every
// other field would be served as a confident-looking 0.00.
func (db *MediaDB) SetCachedSlugResolution(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter, resolution database.SlugResolution,
) error {
	if math.IsNaN(resolution.Confidence) || resolution.Confidence <= 0 || resolution.Confidence > 1 {
		return fmt.Errorf("%w: %v", ErrUnscoredSlugResolution, resolution.Confidence)
	}

	if !db.beginSlugCacheWrite() {
		return ErrNullSQL
	}
	defer db.endSlugCacheWrite()
	if db.sql.Load() == nil {
		return ErrNullSQL
	}

	cacheKey, err := generateSlugCacheKey(systemID, slug, tagFilters)
	if err != nil {
		return fmt.Errorf("failed to generate slug cache key: %w", err)
	}

	tagFiltersJSON, err := json.Marshal(tagFilters)
	if err != nil {
		return fmt.Errorf("failed to marshal tag filters: %w", err)
	}

	_, err = db.sql.Load().ExecContext(ctx, `
		INSERT OR REPLACE INTO SlugResolutionCache
		(CacheKey, SystemID, Slug, TagFilters, MediaDBID, Strategy, Confidence, LastUpdated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, cacheKey, systemID, slug, string(tagFiltersJSON),
		resolution.MediaDBID, resolution.Strategy, resolution.Confidence, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("failed to cache slug resolution: %w", err)
	}

	log.Debug().
		Str("system_id", systemID).
		Str("slug", slug).
		Int64("media_dbid", resolution.MediaDBID).
		Str("strategy", resolution.Strategy).
		Float64("confidence", resolution.Confidence).
		Msg("cached slug resolution")

	return nil
}

// InvalidateSlugCache clears all cached slug resolutions.
// This should be called after any operation that changes the media database content.
func (db *MediaDB) InvalidateSlugCache(ctx context.Context) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}

	_, err := db.conn().ExecContext(ctx, "DELETE FROM SlugResolutionCache")
	if err != nil {
		return fmt.Errorf("failed to invalidate slug resolution cache: %w", err)
	}

	log.Debug().Msg("invalidated slug resolution cache")
	return nil
}

// InvalidateSlugCacheForSystems clears cached slug resolutions for specific systems.
// This is used during selective system reindexing to avoid invalidating the entire cache.
func (db *MediaDB) InvalidateSlugCacheForSystems(ctx context.Context, systemIDs []string) error {
	if db.sql.Load() == nil {
		return ErrNullSQL
	}

	if len(systemIDs) == 0 {
		return nil // No-op for empty systems list
	}

	// Create placeholders for IN clause
	placeholders := prepareVariadic("?", ",", len(systemIDs))

	// Convert systemIDs to interface slice for query parameters
	args := make([]any, len(systemIDs))
	for i, id := range systemIDs {
		args[i] = id
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?", no user data interpolated
	deleteStmt := fmt.Sprintf("DELETE FROM SlugResolutionCache WHERE SystemID IN (%s)", placeholders)
	_, err := db.conn().ExecContext(ctx, deleteStmt, args...)
	if err != nil {
		return fmt.Errorf("failed to invalidate slug cache for systems: %w", err)
	}

	log.Debug().Int("system_count", len(systemIDs)).Msg("invalidated slug resolution cache for systems")
	return nil
}

// GetMediaByDBID retrieves a single SearchResultWithCursor by Media DBID.
// This is used to reconstruct the full result from a cached Media DBID.
func (db *MediaDB) GetMediaByDBID(ctx context.Context, mediaDBID int64) (database.SearchResultWithCursor, error) {
	if db.sql.Load() == nil {
		return database.SearchResultWithCursor{}, ErrNullSQL
	}

	result := database.SearchResultWithCursor{}

	// Query for media information from committed state. Foreground title
	// resolution must not read an active indexing transaction.
	err := db.sql.Load().QueryRowContext(ctx, `
		SELECT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID as MediaID
		FROM Media
		INNER JOIN MediaTitles ON Media.MediaTitleDBID = MediaTitles.DBID
		INNER JOIN Systems ON MediaTitles.SystemDBID = Systems.DBID
		WHERE Media.DBID = ? AND Media.IsMissing = 0
	`, mediaDBID).Scan(
		&result.SystemID,
		&result.Name,
		&result.Path,
		&result.MediaID,
	)
	if err != nil {
		return result, fmt.Errorf("failed to get media by DBID: %w", err)
	}

	// Fetch tags from both MediaTags (file-level) and MediaTitleTags (title-level)
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM MediaTags
		JOIN Tags ON MediaTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTags.MediaDBID = ?
		UNION
		SELECT Tags.Tag, TagTypes.Type, Tags.DisplayName
		FROM Media
		JOIN MediaTitleTags ON MediaTitleTags.MediaTitleDBID = Media.MediaTitleDBID
		JOIN Tags ON MediaTitleTags.TagDBID = Tags.DBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE Media.DBID = ?
		ORDER BY Type, Tag
	`, mediaDBID, mediaDBID)
	if err != nil {
		return result, fmt.Errorf("failed to query tags: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tags rows")
		}
	}()

	result.Tags = make([]database.TagInfo, 0)
	for rows.Next() {
		var tag database.TagInfo
		if scanErr := rows.Scan(&tag.Tag, &tag.Type, &tag.Label); scanErr != nil {
			return result, fmt.Errorf("failed to scan tag: %w", scanErr)
		}
		tag.Tag = tags.UnpadTagValue(tag.Tag)
		result.Tags = append(result.Tags, tag)
	}

	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("error iterating tags: %w", err)
	}

	return result, nil
}

// GetZapScriptTagsBySystemAndPath retrieves disambiguating tags for a media item.
// A tag is disambiguating when sibling media entries (same title) have different
// values for that tag type (e.g., 2-player vs 4-player variants of the same game).
// Returns only the target media's tags for tag types listed in the title's
// precomputed MediaTitles.DisambiguationTypes (see RecomputeTitleDisambiguation).
// Returns empty slice if no disambiguating tags exist or media not found.
func (db *MediaDB) GetZapScriptTagsBySystemAndPath(
	ctx context.Context, systemID, path string,
) ([]database.TagInfo, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}

	// Media.Path is stored canonically by the indexing pipeline
	// (pathutil.CanonicalMediaPath in mediascanner), so an exact match has to
	// normalize the caller's path too. On Windows a native path arrives with
	// backslashes and would never match.
	path = pathutil.CanonicalMediaPath(path)

	// The disambiguating types are precomputed per title, so this is a single
	// indexed lookup: return the target media's tags whose type is listed for its
	// title. The comma-boundary membership test never matches a type prefix.
	rows, err := db.sql.Load().QueryContext(ctx, `
		SELECT TagTypes.Type, Tags.Tag, Tags.DisplayName
		FROM Media
		JOIN MediaTitles ON Media.MediaTitleDBID = MediaTitles.DBID
		JOIN Systems ON MediaTitles.SystemDBID = Systems.DBID
		JOIN MediaTags ON MediaTags.MediaDBID = Media.DBID
		JOIN Tags ON Tags.DBID = MediaTags.TagDBID
		JOIN TagTypes ON TagTypes.DBID = Tags.TypeDBID
		WHERE Systems.SystemID = ? AND Media.Path = ? AND Media.IsMissing = 0
		  AND instr(',' || MediaTitles.DisambiguationTypes || ',', ',' || TagTypes.Type || ',') > 0
		ORDER BY TagTypes.Type, Tags.Tag
	`, systemID, path)
	if err != nil {
		return nil, fmt.Errorf("failed to get zapscript tags by system and path: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close rows")
		}
	}()

	resultTags := make([]database.TagInfo, 0)
	for rows.Next() {
		var tag database.TagInfo
		if scanErr := rows.Scan(&tag.Type, &tag.Tag, &tag.Label); scanErr != nil {
			return nil, fmt.Errorf("failed to scan tag: %w", scanErr)
		}
		tag.Tag = tags.UnpadTagValue(tag.Tag)
		resultTags = append(resultTags, tag)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration error: %w", err)
	}

	// Order by display importance so the written ZapScript matches the order shown to
	// users (variant flags, region, ... credit last); sort by value within a type.
	sort.SliceStable(resultTags, func(a, b int) bool {
		ra, rb := database.TagTypeDisplayRank(resultTags[a].Type), database.TagTypeDisplayRank(resultTags[b].Type)
		if ra != rb {
			return ra < rb
		}
		return resultTags[a].Tag < resultTags[b].Tag
	})

	return resultTags, nil
}

// GetTitleZapScriptsByMediaDBIDs builds the ZapScript title command for each
// media row, keyed by MediaDBID: the same @SystemID/Name (type:value) form the
// search and browse queries emit, including the title's disambiguating tags.
// IDs that match no non-missing media row are absent from the result.
func (db *MediaDB) GetTitleZapScriptsByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64]string, error) {
	scripts := make(map[int64]string, len(mediaDBIDs))
	if len(mediaDBIDs) == 0 {
		return scripts, nil
	}
	sqlDB, err := db.readConn()
	if err != nil {
		return nil, err
	}
	for chunk := range slices.Chunk(mediaDBIDs, batchLookupIDsPerQuery) {
		results, queryErr := queryTitleZapScriptRows(ctx, sqlDB, chunk)
		if queryErr != nil {
			db.NoteCorruption(queryErr)
			return nil, queryErr
		}
		if attachErr := attachZapScriptTags(ctx, sqlDB, results); attachErr != nil {
			db.NoteCorruption(attachErr)
			return nil, attachErr
		}
		for i := range results {
			scripts[results[i].MediaID] = results[i].ZapScript()
		}
	}
	return scripts, nil
}

func queryTitleZapScriptRows(
	ctx context.Context, sqlDB *sql.DB, ids []int64,
) (results []database.SearchResultWithCursor, err error) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?".
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT Media.DBID, Systems.SystemID, MediaTitles.Name, MediaTitles.DisambiguationTypes
		FROM Media
		JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID
		WHERE Media.IsMissing = 0 AND Media.DBID IN (`+prepareVariadic("?", ",", len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("get title zapscripts: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close title zapscripts: %w", closeErr)
		}
	}()
	results = make([]database.SearchResultWithCursor, 0, len(ids))
	for rows.Next() {
		var result database.SearchResultWithCursor
		if scanErr := rows.Scan(
			&result.MediaID, &result.SystemID, &result.Name, &result.DisambiguationTypes,
		); scanErr != nil {
			return nil, fmt.Errorf("scan title zapscript: %w", scanErr)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate title zapscripts: %w", err)
	}
	return results, nil
}

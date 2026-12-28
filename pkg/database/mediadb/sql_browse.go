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
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ZaparooProject/go-slugs/browseprefix"
	zapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// imagePropertyValuePrefix is the common prefix for all image property tag
// values stored in the Tags table (e.g. "image-boxart", "image-screenshot").
// The "property:" type part lives in TagTypes.Type; Tags.Tag holds only the
// value, so the LIKE filter uses this value-only prefix paired with a
// TagTypes join on tt.Type = tags.TagTypeProperty.
const imagePropertyValuePrefix = "image-"

type coverPropertyScope uint8

type coverAvailabilityIndex struct {
	mediaIDs []int64
	titleIDs []int64
}

type coverAvailabilityCacheEntry struct {
	index      *coverAvailabilityIndex
	generation uint64
	building   bool
}

const (
	coverPropertyScopeMedia coverPropertyScope = iota
	coverPropertyScopeTitle

	browseSortRankPrefixAsc  = "rank-prefix-asc"
	browseSortRankPrefixDesc = "rank-prefix-desc"
	browseSortDatePrefixAsc  = "date-prefix-asc"
	browseSortDatePrefixDesc = "date-prefix-desc"

	browseSlowCoverFlagsThreshold = 2 * time.Second
	browseSlowFilesThreshold      = 5 * time.Second
)

// browseCacheState describes whether the browse cache can serve a query and, if
// so, whether it is up to date. A populated cache is served even when stale (its
// counts may lag behind the latest media changes) because that is far cheaper than
// the full media scan the fallback performs on a large library, and a background
// refresh corrects the drift. Only an absent cache forces the fallback.
type browseCacheState int

const (
	// browseCacheAbsent means no cache rows exist (e.g. a brand-new DB mid first
	// index, or an unexpected version that predates the current table schema).
	// Callers must use the media-scan fallback.
	browseCacheAbsent browseCacheState = iota
	// browseCacheStale means cache rows exist but were invalidated by a media
	// change. Callers serve from the cache and a refresh should be scheduled.
	browseCacheStale
	// browseCacheFresh means cache rows exist and match the current schema
	// version. Callers serve from the cache with no refresh needed.
	browseCacheFresh
)

// browseRouteCountSubTimeout bounds each per-route COUNT(*) in the cache-absent
// media-scan fallback. A broad system root (e.g. one covering ~1M files) can
// exceed the whole request budget on a cold SD card; capping each route keeps
// one slow route from starving the rest or blowing the request deadline, and
// lets the route degrade to a cheap presence probe instead of failing the entire
// browse. browseRouteProbeSubTimeout bounds that presence probe. Both are vars
// (not consts) so tests can shrink them to force the degrade path deterministically.
var (
	browseRouteCountSubTimeout = 4 * time.Second
	browseRouteProbeSubTimeout = 2 * time.Second
)

// utilityTagCache memoises resolved utility tag DBIDs per DB connection so
// fetchAndAttachUtilityTags avoids 2 PK-lookup queries per browse page.
// Keyed by the db handle itself so closed handles cannot be confused with later
// handles that reuse the same pointer address. Cleared by clearUtilityTagCache
// when utility tag DBIDs can change.
var (
	utilityTagCacheMu  syncutil.RWMutex
	utilityTagCacheMap map[sqlQueryable]map[int64]database.TagInfo
)

func clearUtilityTagCache() {
	utilityTagCacheMu.Lock()
	defer utilityTagCacheMu.Unlock()
	utilityTagCacheMap = nil
}

func clearUtilityTagCacheFor(db sqlQueryable) {
	if db == nil {
		return
	}

	utilityTagCacheMu.Lock()
	defer utilityTagCacheMu.Unlock()
	if utilityTagCacheMap == nil {
		return
	}
	delete(utilityTagCacheMap, db)
	if len(utilityTagCacheMap) == 0 {
		utilityTagCacheMap = nil
	}
}

// imagePropertyTagCache memoises image property tag DBIDs per DB handle so
// fetchAndAttachCoverFlags avoids joining Tags/TagTypes and LIKE-scanning on
// every browse page. Cleared with utility tags because both depend on tag DBIDs.
var (
	imagePropertyTagCacheMu  syncutil.RWMutex
	imagePropertyTagCacheMap map[sqlQueryable][]int64
)

func clearImagePropertyTagCache() {
	imagePropertyTagCacheMu.Lock()
	defer imagePropertyTagCacheMu.Unlock()
	imagePropertyTagCacheMap = nil
}

func clearImagePropertyTagCacheFor(db sqlQueryable) {
	if db == nil {
		return
	}

	imagePropertyTagCacheMu.Lock()
	defer imagePropertyTagCacheMu.Unlock()
	if imagePropertyTagCacheMap == nil {
		return
	}
	delete(imagePropertyTagCacheMap, db)
	if len(imagePropertyTagCacheMap) == 0 {
		imagePropertyTagCacheMap = nil
	}
}

// coverAvailabilityCache stores immutable sorted ID sets per database handle.
// Production database handles are registered with an owner so first use can
// build in the background while the request uses the bounded SQL fallback.
var (
	coverAvailabilityCacheMu  syncutil.RWMutex
	coverAvailabilityCacheMap map[sqlQueryable]*coverAvailabilityCacheEntry
	coverAvailabilityOwnerMap map[sqlQueryable]*MediaDB
)

func clearCoverAvailabilityCache() {
	coverAvailabilityCacheMu.Lock()
	defer coverAvailabilityCacheMu.Unlock()
	coverAvailabilityCacheMap = nil
}

func clearCoverAvailabilityCacheFor(db sqlQueryable) {
	if db == nil {
		return
	}

	coverAvailabilityCacheMu.Lock()
	defer coverAvailabilityCacheMu.Unlock()
	entry := coverAvailabilityCacheMap[db]
	if entry == nil {
		return
	}
	entry.generation++
	entry.index = nil
}

func registerCoverAvailabilityCacheOwner(db sqlQueryable, owner *MediaDB) {
	if db == nil || owner == nil {
		return
	}
	coverAvailabilityCacheMu.Lock()
	defer coverAvailabilityCacheMu.Unlock()
	if coverAvailabilityOwnerMap == nil {
		coverAvailabilityOwnerMap = make(map[sqlQueryable]*MediaDB)
	}
	coverAvailabilityOwnerMap[db] = owner
}

func unregisterCoverAvailabilityCacheOwner(db sqlQueryable) {
	if db == nil {
		return
	}
	coverAvailabilityCacheMu.Lock()
	defer coverAvailabilityCacheMu.Unlock()
	delete(coverAvailabilityOwnerMap, db)
	delete(coverAvailabilityCacheMap, db)
}

func cachedCoverAvailabilityIndex(db sqlQueryable) *coverAvailabilityIndex {
	db = cacheHandle(db)
	coverAvailabilityCacheMu.RLock()
	defer coverAvailabilityCacheMu.RUnlock()
	entry := coverAvailabilityCacheMap[db]
	if entry == nil {
		return nil
	}
	return entry.index
}

func ensureCoverAvailabilityIndexBuild(db sqlQueryable, imageTagIDs []int64) {
	// Resolved before anything else: the build runs on a goroutine that outlives
	// the browse call, so it must hold the pool rather than that call's
	// connection, which is released as soon as the page is served.
	db = cacheHandle(db)
	coverAvailabilityCacheMu.Lock()
	owner := coverAvailabilityOwnerMap[db]
	if owner == nil {
		coverAvailabilityCacheMu.Unlock()
		return
	}
	// Avoid a full property-index scan while indexing or optimization owns the
	// database. Requests keep using the bounded SQL fallback and a later request
	// starts the build once background work is idle.
	if owner.HasBackgroundOperations() {
		coverAvailabilityCacheMu.Unlock()
		return
	}
	if coverAvailabilityCacheMap == nil {
		coverAvailabilityCacheMap = make(map[sqlQueryable]*coverAvailabilityCacheEntry)
	}
	entry := coverAvailabilityCacheMap[db]
	if entry == nil {
		entry = &coverAvailabilityCacheEntry{}
		coverAvailabilityCacheMap[db] = entry
	}
	if entry.index != nil || entry.building {
		coverAvailabilityCacheMu.Unlock()
		return
	}
	entry.building = true
	generation := entry.generation
	coverAvailabilityCacheMu.Unlock()

	tagIDs := append([]int64(nil), imageTagIDs...)
	owner.TrackBackgroundOperation()
	go func() {
		defer owner.BackgroundOperationDone()
		index, err := buildCoverAvailabilityIndex(context.WithoutCancel(owner.ctx), db, tagIDs)

		coverAvailabilityCacheMu.Lock()
		current := coverAvailabilityCacheMap[db]
		if current == entry {
			entry.building = false
			if err == nil && entry.generation == generation {
				entry.index = index
			}
		}
		coverAvailabilityCacheMu.Unlock()

		if err != nil {
			log.Debug().Err(err).Msg("cover availability index build failed; retaining SQL fallback")
		}
	}()
}

func (index *coverAvailabilityIndex) hasMedia(id int64) bool {
	return sortedInt64sContain(index.mediaIDs, id)
}

func (index *coverAvailabilityIndex) hasTitle(id int64) bool {
	return sortedInt64sContain(index.titleIDs, id)
}

func sortedInt64sContain(ids []int64, id int64) bool {
	if id <= 0 {
		return false
	}
	pos := sort.Search(len(ids), func(i int) bool { return ids[i] >= id })
	return pos < len(ids) && ids[pos] == id
}

// prefixPolicyCache memoises detected browse prefix policies per DB handle and
// directory. Detection reads every Media.Path in the directory, which costs
// 40-70ms per browse on SD-card hardware; the policy only changes when media
// is reindexed, so it is cached until invalidateCaches clears it. Keyed by the
// db handle itself for the same reason as utilityTagCacheMap.
var (
	prefixPolicyCacheMu  syncutil.RWMutex
	prefixPolicyCacheMap map[sqlQueryable]map[string]browseprefix.Policy
)

func clearPrefixPolicyCache() {
	prefixPolicyCacheMu.Lock()
	defer prefixPolicyCacheMu.Unlock()
	prefixPolicyCacheMap = nil
}

func clearPrefixPolicyCacheFor(db sqlQueryable) {
	if db == nil {
		return
	}

	prefixPolicyCacheMu.Lock()
	defer prefixPolicyCacheMu.Unlock()
	if prefixPolicyCacheMap == nil {
		return
	}
	delete(prefixPolicyCacheMap, db)
	if len(prefixPolicyCacheMap) == 0 {
		prefixPolicyCacheMap = nil
	}
}

func prefixPolicyCacheKey(pathPrefix string, systems []systemdefs.System) string {
	if len(systems) == 0 {
		return pathPrefix
	}
	ids := make([]string, len(systems))
	for i, sys := range systems {
		ids[i] = sys.ID
	}
	sort.Strings(ids)
	return pathPrefix + "\x00" + strings.Join(ids, "\x00")
}

func cachedPrefixPolicy(db sqlQueryable, key string) (browseprefix.Policy, bool) {
	db = cacheHandle(db)
	prefixPolicyCacheMu.RLock()
	defer prefixPolicyCacheMu.RUnlock()
	if prefixPolicyCacheMap == nil {
		return browseprefix.Policy{}, false
	}
	policy, ok := prefixPolicyCacheMap[db][key]
	return policy, ok
}

func storePrefixPolicy(db sqlQueryable, key string, policy browseprefix.Policy) {
	db = cacheHandle(db)
	prefixPolicyCacheMu.Lock()
	defer prefixPolicyCacheMu.Unlock()
	if prefixPolicyCacheMap == nil {
		prefixPolicyCacheMap = make(map[sqlQueryable]map[string]browseprefix.Policy)
	}
	if prefixPolicyCacheMap[db] == nil {
		prefixPolicyCacheMap[db] = make(map[string]browseprefix.Policy)
	}
	prefixPolicyCacheMap[db][key] = policy
}

// resolveUtilityTagDBIDs returns a map from DB tag DBID → TagInfo for each
// entry in tags.UtilityTags. Results are memoised per db handle so each
// MediaDB instance (or test mock) has its own cache slot, and
// clearUtilityTagCache clears all slots when utility tag DBIDs can change.
func resolveUtilityTagDBIDs(ctx context.Context, db sqlQueryable) (map[int64]database.TagInfo, error) {
	// Queries stay on the caller's handle so a browse keeps its one connection;
	// only the cache slot is looked up by pool.
	cacheKey := cacheHandle(db)
	utilityTagCacheMu.RLock()
	if utilityTagCacheMap != nil {
		if cached, ok := utilityTagCacheMap[cacheKey]; ok {
			utilityTagCacheMu.RUnlock()
			return cached, nil
		}
	}
	utilityTagCacheMu.RUnlock()

	tagInfoByDBID := make(map[int64]database.TagInfo, len(tags.UtilityTags))
	for _, ct := range tags.UtilityTags {
		tagTypeRow, err := sqlFindTagType(ctx, db, database.TagType{Type: string(ct.Type)})
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("browse utility tags: look up tag type %q: %w", ct.Type, err)
			}
			continue
		}
		tagRow, err := sqlFindTag(ctx, db, database.Tag{
			TypeDBID: tagTypeRow.DBID,
			Tag:      string(ct.Value),
		})
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("browse utility tags: look up tag %q: %w", ct.Value, err)
			}
			continue
		}
		tagInfoByDBID[tagRow.DBID] = database.TagInfo{
			Tag:  string(ct.Value),
			Type: string(ct.Type),
		}
	}

	utilityTagCacheMu.Lock()
	if utilityTagCacheMap == nil {
		utilityTagCacheMap = make(map[sqlQueryable]map[int64]database.TagInfo)
	}
	utilityTagCacheMap[cacheKey] = tagInfoByDBID
	utilityTagCacheMu.Unlock()
	return tagInfoByDBID, nil
}

func resolveImagePropertyTagDBIDs(ctx context.Context, db sqlQueryable) ([]int64, error) {
	cacheKey := cacheHandle(db)
	imagePropertyTagCacheMu.RLock()
	if imagePropertyTagCacheMap != nil {
		if cached, ok := imagePropertyTagCacheMap[cacheKey]; ok {
			imagePropertyTagCacheMu.RUnlock()
			return cached, nil
		}
	}
	imagePropertyTagCacheMu.RUnlock()

	rows, err := db.QueryContext(ctx, `
		SELECT t.DBID
		FROM Tags t
		JOIN TagTypes tt ON tt.DBID = t.TypeDBID
		WHERE tt.Type = ? AND t.Tag LIKE ?
		ORDER BY t.DBID`, string(tags.TagTypeProperty), imagePropertyValuePrefix+"%")
	if err != nil {
		return nil, fmt.Errorf("browse image property tags query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var tagIDs []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("browse image property tags scan: %w", scanErr)
		}
		tagIDs = append(tagIDs, id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse image property tags rows: %w", rowsErr)
	}

	// Never cache an empty result. The image-* property tags are seeded during
	// indexing (SeedCanonicalTags), so a browse that runs before they exist would
	// otherwise pin an empty set for the process lifetime — making every entry report
	// HasCover=false until the process restarts, since the scrape/index-completion
	// path does not invalidate this cache. Re-querying while empty is cheap; once the
	// tags exist the non-empty result is cached normally.
	if len(tagIDs) == 0 {
		return tagIDs, nil
	}

	imagePropertyTagCacheMu.Lock()
	if imagePropertyTagCacheMap == nil {
		imagePropertyTagCacheMap = make(map[sqlQueryable][]int64)
	}
	imagePropertyTagCacheMap[cacheKey] = tagIDs
	imagePropertyTagCacheMu.Unlock()
	return tagIDs, nil
}

func browseSystemFilterClause(column string, systems []systemdefs.System) (clause string, args []any) {
	if len(systems) == 0 {
		return "", nil
	}

	placeholders := make([]string, len(systems))
	args = make([]any, len(systems))
	for i := range systems {
		placeholders[i] = "?"
		args[i] = systems[i].ID
	}

	return column + " IN (" + strings.Join(placeholders, ",") + ")", args
}

// sqlBrowseCacheServeable reports whether the browse cache should be used to
// answer a query (either fresh or stale-but-present).
func sqlBrowseCacheServeable(state browseCacheState) bool {
	return state != browseCacheAbsent
}

// sqlBrowseCacheReady reports whether a browse query can be served from the cache.
// It returns true for both fresh and stale-but-present caches; see
// sqlBrowseCacheStatus for the finer-grained state used to trigger refreshes.
func sqlBrowseCacheReady(ctx context.Context, db sqlQueryable) (bool, error) {
	state, err := sqlBrowseCacheStatus(ctx, db)
	if err != nil {
		return false, err
	}
	return sqlBrowseCacheServeable(state), nil
}

// sqlBrowseCacheStatus resolves the current browse cache state. A cache is
// serveable only when its version is recognised (current schema version or the
// invalidation sentinel, which shares the same table schema) AND rows exist. Any
// other version value is treated as absent so the fallback rebuilds it rather than
// serving rows from a schema that may not match.
func sqlBrowseCacheStatus(ctx context.Context, db sqlQueryable) (browseCacheState, error) {
	var version string
	err := db.QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?",
		DBConfigBrowseIndexVersion,
	).Scan(&version)
	if err == sql.ErrNoRows {
		return browseCacheAbsent, nil
	}
	if err != nil {
		return browseCacheAbsent, fmt.Errorf("browse cache readiness query: %w", err)
	}
	if version != browseCacheSchemaVersion && version != browseCacheInvalidatedVersion {
		return browseCacheAbsent, nil
	}

	var exists int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM BrowseDirs LIMIT 1`).Scan(&exists)
	if err == sql.ErrNoRows {
		return browseCacheAbsent, nil
	}
	if err != nil {
		return browseCacheAbsent, fmt.Errorf("browse cache table readiness query: %w", err)
	}
	if version == browseCacheSchemaVersion {
		return browseCacheFresh, nil
	}
	return browseCacheStale, nil
}

// browseCacheDirKey converts a browse path into the key the cache builder
// stores it under. The path is normalized the way the builder normalizes media
// paths, so native backslash separators match, and browseCacheAncestorDirs
// hangs every filesystem directory under "/", so a Windows directory such as
// C:/roms/ is stored as /C:/roms/. Looking it up in the form callers hold
// never matched, which made every cache lookup on Windows a miss: the root
// listing then reported every filesystem root as empty and left it out.
func browseCacheDirKey(dirPath string) string {
	if dirPath == "" || strings.Contains(dirPath, "://") {
		return dirPath
	}
	key := browseRouteCacheKey(browseCacheNormalizePath(dirPath))
	if strings.HasPrefix(key, "/") {
		return key
	}
	return "/" + key
}

func sqlBrowseDirID(ctx context.Context, db sqlQueryable, dirPath string) (id int64, ok bool, err error) {
	err = db.QueryRowContext(ctx, `SELECT DBID FROM BrowseDirs WHERE Path = ?`, browseCacheDirKey(dirPath)).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("browse cache dir lookup: %w", err)
	}
	return id, true, nil
}

func splitBrowseSystemIDs(ids string) []string {
	if ids == "" {
		return nil
	}
	return uniqueBrowseSystemIDs(strings.Split(ids, ","))
}

func browseOverlaySources(overlay *database.BrowseOverlay) []database.BrowseSource {
	if overlay == nil {
		return nil
	}
	return overlay.Sources
}

// browseOverlaySoleSource returns the only route of a one-route overlay.
//
// A one-route overlay has nothing to merge, so every part of the merge costs
// without changing the answer. Priorities are the slice index, so the only route
// is priority 0 and no route can outrank it: the higher-priority checks
// (overlayHigherPriorityDirectoryCondition and the direct_files shadow) are
// constant-false. Media.Path is unique and ParentDir is fixed by the join, so
// the filename the merge partitions by is unique per row and every row is its
// own winner. What is left is a plain browse of that one prefix, which is the
// shape the browse cache can answer.
//
// This is what #1398 hit: a system with one route spent 30 s counting the files
// in its root through the merge query while the cache held the same number, and
// media.browse died on the 30 s API timeout.
func browseOverlaySoleSource(overlay *database.BrowseOverlay) (source database.BrowseSource, ok bool) {
	sources := browseOverlaySources(overlay)
	if len(sources) != 1 {
		return database.BrowseSource{}, false
	}
	return sources[0], true
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectories(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	// A page by position lists everything and slices it, because the rows have
	// to be settled against hidden folders before they can be numbered: a LIMIT
	// and OFFSET in the statement would count rows the listing goes on to drop.
	rowOpts := opts
	if opts.Offset > 0 {
		rowOpts.Limit = 0
	}
	results, err := sqlBrowseDirectoryRows(ctx, db, rowOpts)
	if err != nil {
		return nil, err
	}
	if opts.Offset > 0 {
		results = results[min(opts.Offset, len(results)):]
		results = browseTruncateDirectories(results, opts.Limit)
	}

	// Decorate what the caller will actually see. Attaching cover flags before
	// the hidden rows are dropped would query artwork for directories the page
	// is about to discard.
	if err := fetchAndAttachDirectoryCoverFlags(ctx, db, &opts, results); err != nil {
		return nil, fmt.Errorf("browse directory cover flags: %w", err)
	}
	return results, nil
}

// sqlBrowseDirectoryRows is the directory listing without its cover flags:
// the names, counts and order media.browse pages through, routed to the
// browse cache or Media exactly as the listing is. The directory facet reads
// it directly, since it needs every name in order and no artwork.
//
//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoryRows(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	hidden, err := loadHiddenMedia(ctx, db, opts.ExcludeHidden)
	if err != nil {
		return nil, err
	}

	var results []database.BrowseDirectoryResult
	if len(browseOverlaySources(opts.Overlay)) > 0 {
		results, err = sqlBrowseOverlayDirectories(ctx, db, opts, hidden)
		if err != nil {
			return nil, err
		}
	} else {
		ready, readyErr := sqlBrowseCacheReady(ctx, db)
		if readyErr != nil {
			return nil, readyErr
		}
		served := false
		if ready {
			// The cached aggregates count hidden children too, so the page has
			// to over-fetch by the number of candidates and be cut back once
			// they are removed.
			scoped := opts
			scoped.Limit = browseHiddenFetchLimit(
				opts.Limit, hidden.childNameCount([]string{opts.PathPrefix}, opts.Systems),
			)
			cached, parentFound, cacheErr := sqlBrowseDirectoriesFromCache(ctx, db, scoped)
			if cacheErr != nil {
				return nil, cacheErr
			}
			if parentFound {
				// Cut back below, after the path filter: a stale count can keep a
				// hidden folder that the filter then drops.
				results = applyHiddenToDirectories(cached, hidden, opts.PathPrefix, opts.Systems)
				served = true
			}
		}
		if !served {
			// Media counts no folder as hidden, so a hidden folder would take a
			// row of the page and its lookahead until it is dropped below.
			scoped := opts
			scoped.Limit = browseHiddenFetchLimit(
				opts.Limit, hidden.childNameCount([]string{opts.PathPrefix}, opts.Systems),
			)
			results, err = sqlBrowseDirectoriesFromMediaFallback(ctx, db, scoped)
			if err != nil {
				return nil, err
			}
			if ready && len(results) > 0 {
				log.Warn().
					Str("pathPrefix", opts.PathPrefix).
					Strs("systems", browseSystemIDsForLog(opts.Systems)).
					Int("directories", len(results)).
					Msg("browse cache returned no directories; using media fallback")
			}
		}
	}
	results, err = applyHiddenDirsToDirectories(ctx, db, opts, hidden, results)
	if err != nil {
		return nil, err
	}
	return browseTruncateDirectories(results, opts.Limit), nil
}

// applyHiddenDirsToDirectories settles the hidden folders among a listing's
// rows. A listing that excludes hidden entries drops them: the cached routes
// already have, by subtracting each folder's whole count, and this covers the
// Media fallbacks, which count from rows no folder filters. One that includes
// hidden entries keeps them and says which they are.
//
//nolint:gocritic // Value options preserve the browse contract.
func applyHiddenDirsToDirectories(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
	hidden *hiddenMedia,
	results []database.BrowseDirectoryResult,
) ([]database.BrowseDirectoryResult, error) {
	if len(results) == 0 {
		return results, nil
	}
	var dirs []hiddenDir
	if opts.ExcludeHidden {
		if hidden != nil {
			dirs = hidden.dirs
		}
	} else {
		var err error
		if dirs, err = loadHiddenDirs(ctx, db); err != nil {
			return nil, err
		}
	}
	if len(dirs) == 0 {
		return results, nil
	}
	kept := results[:0]
	for i := range results {
		prefix := results[i].Path
		if prefix == "" {
			prefix = opts.PathPrefix + results[i].Name
		}
		if hiddenDirCovers(dirs, hiddenDirPrefix(prefix), results[i].SystemIDs, opts.Systems) {
			if opts.ExcludeHidden {
				continue
			}
			results[i].Hidden = true
		}
		kept = append(kept, results[i])
	}
	return kept, nil
}

func browseDirectoryPropertyPath(
	opts *database.BrowseDirectoriesOptions, result *database.BrowseDirectoryResult,
) (string, error) {
	path := result.Path
	if path == "" {
		if platforms.IsSourceScheme(opts.PathPrefix) {
			// filepath.Join mangles "://"; parent and name already share "/"
			// as their only separator, so plain concatenation is correct.
			path = strings.TrimSuffix(opts.PathPrefix, "/") + "/" + result.Name
		} else {
			path = filepath.ToSlash(filepath.Join(opts.PathPrefix, result.Name))
		}
	}
	return normalizeDirectoryPropertyPath(path)
}

func fetchDirectoryCoverSystems(
	ctx context.Context,
	db sqlQueryable,
	paths []string,
	imageTagIDs []int64,
	covered map[string]map[string]struct{},
) error {
	pathPlaceholders := prepareVariadic("?", ",", len(paths))
	tagPlaceholders := prepareVariadic("?", ",", len(imageTagIDs))
	query := `SELECT DISTINCT dp.Path, s.SystemID
		FROM DirectoryProperties dp INDEXED BY directoryproperties_path_system_idx
		JOIN Systems s ON s.DBID = dp.SystemDBID
		WHERE dp.Path IN (` + pathPlaceholders + `)
		  AND dp.TypeTagDBID IN (` + tagPlaceholders + `)`
	args := make([]any, 0, len(paths)+len(imageTagIDs))
	for _, path := range paths {
		args = append(args, path)
	}
	for _, tagDBID := range imageTagIDs {
		args = append(args, tagDBID)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query directory covers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var path, systemID string
		if scanErr := rows.Scan(&path, &systemID); scanErr != nil {
			return fmt.Errorf("scan directory cover: %w", scanErr)
		}
		if covered[path] == nil {
			covered[path] = make(map[string]struct{})
		}
		covered[path][systemID] = struct{}{}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return fmt.Errorf("directory cover rows: %w", rowsErr)
	}
	return nil
}

func fetchAndAttachDirectoryCoverFlags(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseDirectoriesOptions,
	results []database.BrowseDirectoryResult,
) error {
	if len(results) == 0 {
		return nil
	}
	imageTagIDs, err := resolveImagePropertyTagDBIDs(ctx, db)
	if err != nil {
		return fmt.Errorf("resolve image property tags: %w", err)
	}
	if len(imageTagIDs) == 0 {
		return nil
	}

	paths := make([]string, 0, len(results))
	pathIndexes := make(map[string][]int, len(results))
	for i := range results {
		path, pathErr := browseDirectoryPropertyPath(opts, &results[i])
		if pathErr != nil {
			continue
		}
		if _, seen := pathIndexes[path]; !seen {
			paths = append(paths, path)
		}
		pathIndexes[path] = append(pathIndexes[path], i)
	}
	if len(paths) == 0 {
		return nil
	}

	requestedSystems := make(map[string]struct{}, len(opts.Systems))
	for i := range opts.Systems {
		requestedSystems[opts.Systems[i].ID] = struct{}{}
	}
	covered := make(map[string]map[string]struct{}, len(paths))
	chunkSize := sqliteMaxParams - len(imageTagIDs)
	if chunkSize <= 0 {
		return fmt.Errorf("too many image property tag IDs: %d", len(imageTagIDs))
	}
	for start := 0; start < len(paths); start += chunkSize {
		chunk := paths[start:min(start+chunkSize, len(paths))]
		if err := fetchDirectoryCoverSystems(ctx, db, chunk, imageTagIDs, covered); err != nil {
			return err
		}
	}

	for path, indexes := range pathIndexes {
		systems := covered[path]
		if len(systems) == 0 {
			continue
		}
		for _, idx := range indexes {
			allowed := results[idx].SystemIDs
			if len(allowed) == 0 && len(requestedSystems) > 0 {
				for systemID := range systems {
					if _, ok := requestedSystems[systemID]; ok {
						results[idx].HasCover = true
						break
					}
				}
				continue
			}
			if len(allowed) == 0 {
				results[idx].HasCover = true
				continue
			}
			for _, systemID := range allowed {
				if _, ok := systems[systemID]; ok {
					results[idx].HasCover = true
					break
				}
			}
		}
	}
	return nil
}

// browseOverlayDirectFilesCTE names the files sitting directly in each route, so
// a directory can be dropped when a higher-priority route already provides that
// name as a file. Shared by both overlay directory statements; the caller
// appends the system filter's args when systemClause is non-empty.
func browseOverlayDirectFilesCTE(systemClause string, excludeHidden bool) string {
	query := `direct_files AS (
			SELECT sources.priority,
				substr(m.Path, length(m.ParentDir) + 1) AS name
			FROM sources
			INNER JOIN ` + browseMediaSource(excludeHidden) + ` m
				ON m.ParentDir = sources.parent_dir
			INNER JOIN Systems s ON m.SystemDBID = s.DBID
			WHERE m.IsMissing = 0`
	if systemClause != "" {
		query += ` AND ` + systemClause
	}
	return query + `
		)`
}

// browseOverlayDirectoryTail collapses the candidate directories to one entry
// per name, letting the highest-priority route win, and drops any shadowed by a
// higher-priority route's direct file. Identical for both statements: only the
// directory_candidates CTE above it differs between them.
const browseOverlayDirectoryTail = `ranked AS (
			SELECT directory_candidates.*,
				ROW_NUMBER() OVER (PARTITION BY name ORDER BY priority ASC) AS source_rank
			FROM directory_candidates
			WHERE NOT EXISTS (
				SELECT 1 FROM direct_files
				WHERE direct_files.priority < directory_candidates.priority
					AND direct_files.name = directory_candidates.name
			)
		)
		SELECT name, file_count, system_ids, parent_dir || name
		FROM ranked
		WHERE source_rank = 1`

// browseOverlaySingleRouteDirectoryTail replaces browseOverlayDirectoryTail for
// a one-route overlay. Both merge steps are inert there: nothing outranks
// priority 0, so no candidate can be shadowed, and one route cannot list the
// same name twice, so every candidate is its own winner. Dropping them also
// drops the direct_files CTE, which reads every file sitting directly in the
// route just to compare names. See browseOverlaySoleSource.
const browseOverlaySingleRouteDirectoryTail = ` SELECT name, file_count, system_ids, parent_dir || name
		FROM directory_candidates
		WHERE TRUE`

// sqlBrowseOverlayDirectories lists the merged immediate subdirectories of an
// overlay's routes, preferring the browse cache and falling back to Media.
//
// The overlay branch used to go straight to Media while every other browse entry
// point routed through the cache. Recomputing a route's child directories means
// scanning every media row beneath it: on the #1279 device database that is
// 66,011 rows for C64, and BrowseDirCount runs the same statement a second time
// per page just to take len(dirs). BrowseDirCounts already holds those names and
// counts, built from the same IsMissing = 0 rows, so the two agree by
// construction.
//
//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseOverlayDirectories(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
	hidden *hiddenMedia,
) ([]database.BrowseDirectoryResult, error) {
	sources := browseOverlaySources(opts.Overlay)
	parentIDs, usable, err := browseOverlayCacheParents(ctx, db, sources, opts.Systems)
	if err != nil {
		return nil, err
	}
	if !usable {
		return sqlBrowseOverlayDirectoriesFromMedia(ctx, db, opts)
	}
	prefixes := make([]string, len(sources))
	for i := range sources {
		prefixes[i] = sources[i].PathPrefix
	}
	scoped := opts
	scoped.Limit = browseHiddenFetchLimit(opts.Limit, hidden.childNameCount(prefixes, opts.Systems))
	results, err := sqlBrowseOverlayDirectoriesFromCache(ctx, db, scoped, sources, parentIDs)
	if err != nil {
		return nil, err
	}
	// Overlay rows carry the winning route's path, so the empty pathPrefix here
	// is never consulted.
	return browseTruncateDirectories(
		applyHiddenToDirectories(results, hidden, "", opts.Systems), opts.Limit,
	), nil
}

// browseOverlayCacheParents resolves each directory-contributing route to its
// BrowseDirs row and reports whether the cache can answer the listing.
//
// A route missing from BrowseDirs does not mean "this route has no
// subdirectories" — it means the cache has never seen that path, and serving
// from it would silently drop directories Media still holds. Any such route
// sends the whole statement to the fallback, matching how
// sqlBrowseDirectories treats a parent it cannot find.
func browseOverlayCacheParents(
	ctx context.Context,
	db sqlQueryable,
	sources []database.BrowseSource,
	systems []systemdefs.System,
) (parentIDs []int64, usable bool, err error) {
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil || !ready {
		return nil, false, err
	}
	covered, err := sqlBrowseCacheCoversSystems(ctx, db, systems)
	if err != nil || !covered {
		return nil, false, err
	}

	parentIDs = make([]int64, len(sources))
	for i := range sources {
		if !sources[i].IncludeDirs {
			continue
		}
		id, ok, dirErr := sqlBrowseDirID(ctx, db, browseRouteCacheKey(sources[i].PathPrefix))
		if dirErr != nil {
			return nil, false, dirErr
		}
		if !ok {
			return nil, false, nil
		}
		parentIDs[i] = id
	}
	return parentIDs, true, nil
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseOverlayDirectoriesFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
	sources []database.BrowseSource,
	parentIDs []int64,
) ([]database.BrowseDirectoryResult, error) {
	query, args := browseOverlayDirectoriesCacheQuery(opts, sources, parentIDs)
	return runBrowseOverlayDirectories(ctx, db, query, args, opts)
}

// browseOverlayDirectoriesCacheQuery builds the cache-backed statement and its
// arguments. Separate from the exec so the query-plan regression test measures
// the statement production actually runs rather than a copy of it, matching
// browseOverlayFileCountQuery.
//
//nolint:gocritic // Value options preserve the browse contract.
func browseOverlayDirectoriesCacheQuery(
	opts database.BrowseDirectoriesOptions,
	sources []database.BrowseSource,
	parentIDs []int64,
) (query string, args []any) {
	values := make([]string, len(sources))
	args = make([]any, 0, len(sources)*4+16)
	for i := range sources {
		values[i] = "(?, ?, ?, ?)"
		args = append(args, sources[i].PathPrefix, parentIDs[i], i, sources[i].IncludeDirs)
	}

	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	query = `WITH sources(parent_dir, parent_id, priority, include_dirs) AS (VALUES ` +
		strings.Join(values, ",") + `),
		directory_candidates AS (
			SELECT sources.parent_dir,
				sources.priority,
				child.Name AS name,
				SUM(counts.FileCount) AS file_count,
				GROUP_CONCAT(DISTINCT s.SystemID) AS system_ids
			FROM sources
			INNER JOIN BrowseDirCounts counts
				ON counts.ParentDirDBID = sources.parent_id
				-- v3 self rows are the parent's own direct-file count, not a child.
				AND counts.ChildDirDBID != counts.ParentDirDBID
			INNER JOIN BrowseDirs child ON child.DBID = counts.ChildDirDBID
			INNER JOIN Systems s ON s.DBID = counts.SystemDBID
			WHERE sources.include_dirs = 1 AND child.IsVirtual = 0`
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += `
			GROUP BY sources.parent_dir, sources.priority, child.DBID, child.Name
		)`
	if len(sources) == 1 {
		return query + browseOverlaySingleRouteDirectoryTail, args
	}
	// direct_files reads Media even on the cache path, so hidden files can be
	// kept from shadowing a directory here without giving up the cached counts.
	query += `, ` + browseOverlayDirectFilesCTE(systemClause, opts.ExcludeHidden)
	if systemClause != "" {
		args = append(args, systemArgs...)
	}
	return query + `, ` + browseOverlayDirectoryTail, args
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseOverlayDirectoriesFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	query, args := browseOverlayDirectoriesMediaQuery(opts)
	return runBrowseOverlayDirectories(ctx, db, query, args, opts)
}

// browseOverlayDirectoriesMediaQuery builds the fallback statement, which
// derives the child directories by scanning every media row beneath each route.
// Factored out alongside browseOverlayDirectoriesCacheQuery so the plan test can
// compare the two shapes.
//
//nolint:gocritic // Value options preserve the browse contract.
func browseOverlayDirectoriesMediaQuery(
	opts database.BrowseDirectoriesOptions,
) (query string, args []any) {
	sources := browseOverlaySources(opts.Overlay)
	values := make([]string, len(sources))
	args = make([]any, 0, len(sources)*3+16)
	for i := range sources {
		values[i] = "(?, ?, ?)"
		args = append(args, sources[i].PathPrefix, i, sources[i].IncludeDirs)
	}

	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	query = `WITH sources(parent_dir, priority, include_dirs) AS (VALUES ` + strings.Join(values, ",") + `),
		matched_dirs AS (
			SELECT sources.parent_dir,
				sources.priority,
				substr(m.Path, length(sources.parent_dir) + 1) AS rest,
				s.SystemID
			FROM sources
			INNER JOIN ` + browseMediaSource(opts.ExcludeHidden) + ` m
				ON m.Path >= sources.parent_dir
				AND m.Path < sources.parent_dir || char(1114111)
			INNER JOIN Systems s ON m.SystemDBID = s.DBID
			WHERE sources.include_dirs = 1 AND m.IsMissing = 0`
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += `
		), directory_candidates AS (
			SELECT parent_dir,
				priority,
				substr(rest, 1, instr(rest, '/') - 1) AS name,
				COUNT(*) AS file_count,
				GROUP_CONCAT(DISTINCT SystemID) AS system_ids
			FROM matched_dirs
			WHERE instr(rest, '/') > 0
			GROUP BY parent_dir, priority, name
		)`
	if len(sources) == 1 {
		return query + browseOverlaySingleRouteDirectoryTail, args
	}
	query += `, ` + browseOverlayDirectFilesCTE(systemClause, opts.ExcludeHidden)
	if systemClause != "" {
		args = append(args, systemArgs...)
	}
	return query + `, ` + browseOverlayDirectoryTail, args
}

// runBrowseOverlayDirectories appends the paging clauses both overlay directory
// statements end with and reads the rows.
//
//nolint:gocritic // Value options preserve the browse contract.
func runBrowseOverlayDirectories(
	ctx context.Context,
	db sqlQueryable,
	query string,
	args []any,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	if opts.AfterName != "" {
		query += ` AND ` + browseNaturalSortExpr("name") + ` > ?`
		args = append(args, opts.AfterName)
	}
	query += ` ORDER BY ` + browseNaturalSortExpr("name") + ` ASC`
	if limitClause, limitArgs := browseDirLimitClause(opts.Limit); limitClause != "" {
		query += limitClause
		args = append(args, limitArgs...)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse overlay directories query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseDirectoryResult
	for rows.Next() {
		var result database.BrowseDirectoryResult
		var systemIDs string
		if scanErr := rows.Scan(&result.Name, &result.FileCount, &systemIDs, &result.Path); scanErr != nil {
			return nil, fmt.Errorf("browse overlay directories scan: %w", scanErr)
		}
		result.SystemIDs = splitBrowseSystemIDs(systemIDs)
		results = append(results, result)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse overlay directories rows: %w", rowsErr)
	}
	return results, nil
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoriesFromMediaFallback(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	if len(opts.Systems) > 0 {
		return sqlBrowseDirectoriesForSystemsFromMedia(ctx, db, opts)
	}
	return sqlBrowseDirectoriesFromMedia(ctx, db, opts)
}

// browseDirLimitClause returns a trailing LIMIT clause and its args for a
// directory listing. A limit of 0 means no limit (full listing).
func browseDirLimitClause(limit int) (clause string, args []any) {
	if limit > 0 {
		return " LIMIT ?", []any{limit}
	}
	return "", nil
}

func browseSystemIDsForLog(systems []systemdefs.System) []string {
	if len(systems) == 0 {
		return nil
	}
	systemIDs := make([]string, 0, len(systems))
	for i := range systems {
		systemIDs = append(systemIDs, systems[i].ID)
	}
	return systemIDs
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoriesFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, bool, error) {
	parentID, ok, err := sqlBrowseDirID(ctx, db, opts.PathPrefix)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	if len(opts.Systems) == 1 {
		results, cacheErr := sqlBrowseDirectoriesFromCacheForSingleSystem(ctx, db, parentID, opts)
		return results, true, cacheErr
	}

	args := []any{parentID}
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	query := `SELECT d.Name, SUM(c.FileCount), GROUP_CONCAT(DISTINCT s.SystemID)
		FROM BrowseDirCounts c
		INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ? AND c.ChildDirDBID != c.ParentDirDBID AND d.IsVirtual = 0`
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	if opts.AfterName != "" {
		query += ` AND ` + browseNaturalSortExpr("d.Name") + ` > ?`
		args = append(args, opts.AfterName)
	}
	query += ` GROUP BY d.DBID, d.Name ORDER BY ` + browseNaturalSortExpr("d.Name") + ` ASC`
	if limitClause, limitArgs := browseDirLimitClause(opts.Limit); limitClause != "" {
		query += limitClause
		args = append(args, limitArgs...)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, true, fmt.Errorf("browse cache directories query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseDirectoryResult
	for rows.Next() {
		var r database.BrowseDirectoryResult
		var systemIDs string
		if scanErr := rows.Scan(&r.Name, &r.FileCount, &systemIDs); scanErr != nil {
			return nil, true, fmt.Errorf("browse cache directories scan: %w", scanErr)
		}
		r.SystemIDs = splitBrowseSystemIDs(systemIDs)
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, true, fmt.Errorf("browse cache directories rows: %w", rowsErr)
	}
	return results, true, nil
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoriesFromCacheForSingleSystem(
	ctx context.Context,
	db sqlQueryable,
	parentID int64,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	systemID := opts.Systems[0].ID
	args := []any{parentID, systemID}
	query := `SELECT d.Name, c.FileCount
		FROM BrowseDirCounts c
		INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ?
			AND c.ChildDirDBID != c.ParentDirDBID
			AND d.IsVirtual = 0
			AND s.SystemID = ?`
	if opts.AfterName != "" {
		query += ` AND ` + browseNaturalSortExpr("d.Name") + ` > ?`
		args = append(args, opts.AfterName)
	}
	query += ` ORDER BY ` + browseNaturalSortExpr("d.Name") + ` ASC`
	if limitClause, limitArgs := browseDirLimitClause(opts.Limit); limitClause != "" {
		query += limitClause
		args = append(args, limitArgs...)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse cache single-system directories query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseDirectoryResult
	for rows.Next() {
		var r database.BrowseDirectoryResult
		if scanErr := rows.Scan(&r.Name, &r.FileCount); scanErr != nil {
			return nil, fmt.Errorf("browse cache single-system directories scan: %w", scanErr)
		}
		r.SystemIDs = []string{systemID}
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse cache single-system directories rows: %w", rowsErr)
	}
	return results, nil
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoriesFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	pathCondition, pathArgs := browsePathPrefixCondition("Path", opts.PathPrefix)
	args := append([]any{opts.PathPrefix}, pathArgs...)
	query := `WITH matched AS (
			 SELECT substr(Path, length(?) + 1) AS Rest
			 FROM ` + browseMediaSource(opts.ExcludeHidden) + `
			 WHERE IsMissing = 0 AND ` + pathCondition + `
		 )
		 SELECT substr(Rest, 1, instr(Rest, '/') - 1) AS Name,
			COUNT(*) AS FileCount
		 FROM matched
		 WHERE instr(Rest, '/') > 0
		 GROUP BY Name`
	if opts.AfterName != "" {
		query += ` HAVING ` + browseNaturalSortExpr("Name") + ` > ?`
		args = append(args, opts.AfterName)
	}
	query += ` ORDER BY ` + browseNaturalSortExpr("Name") + ` ASC`
	if limitClause, limitArgs := browseDirLimitClause(opts.Limit); limitClause != "" {
		query += limitClause
		args = append(args, limitArgs...)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse directories media query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseDirectoryResult
	for rows.Next() {
		var r database.BrowseDirectoryResult
		if scanErr := rows.Scan(&r.Name, &r.FileCount); scanErr != nil {
			return nil, fmt.Errorf("browse directories media scan: %w", scanErr)
		}
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse directories media rows: %w", rowsErr)
	}
	return results, nil
}

//nolint:gocritic // Value options preserve the browse contract.
func sqlBrowseDirectoriesForSystemsFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	pathCondition, pathArgs := browsePathPrefixCondition("m.Path", opts.PathPrefix)
	args := make([]any, 0, 1+len(pathArgs)+len(systemArgs))
	args = append(args, opts.PathPrefix)
	args = append(args, pathArgs...)
	args = append(args, systemArgs...)
	query := `WITH matched AS (
			 SELECT substr(m.Path, length(?) + 1) AS Rest, s.SystemID
			 FROM ` + browseMediaSource(opts.ExcludeHidden) + ` m
			 INNER JOIN Systems s ON m.SystemDBID = s.DBID
			 WHERE m.IsMissing = 0 AND ` + pathCondition + ` AND ` + systemClause + `
		 )
		 SELECT substr(Rest, 1, instr(Rest, '/') - 1) AS Name,
			COUNT(*) AS FileCount,
			GROUP_CONCAT(DISTINCT SystemID)
		 FROM matched
		 WHERE instr(Rest, '/') > 0
		 GROUP BY Name`
	if opts.AfterName != "" {
		query += ` HAVING ` + browseNaturalSortExpr("Name") + ` > ?`
		args = append(args, opts.AfterName)
	}
	query += ` ORDER BY ` + browseNaturalSortExpr("Name") + ` ASC`
	if limitClause, limitArgs := browseDirLimitClause(opts.Limit); limitClause != "" {
		query += limitClause
		args = append(args, limitArgs...)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse directories by system media query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseDirectoryResult
	for rows.Next() {
		var r database.BrowseDirectoryResult
		var systemIDs string
		if scanErr := rows.Scan(&r.Name, &r.FileCount, &systemIDs); scanErr != nil {
			return nil, fmt.Errorf("browse directories by system media scan: %w", scanErr)
		}
		r.SystemIDs = splitBrowseSystemIDs(systemIDs)
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse directories by system media rows: %w", rowsErr)
	}
	return results, nil
}

func browsePathPrefixCondition(column, pathPrefix string) (condition string, args []any) {
	if upper := stringPrefixUpperBound(pathPrefix); upper != "" {
		return column + ` >= ? AND ` + column + ` < ?`, []any{pathPrefix, upper}
	}
	return column + ` LIKE ? || '%'`, []any{pathPrefix}
}

// sqlBrowseScopeRows reports how many files a browse can read at most, summed
// over its routes from the cache, so a tag filter has something to be compared
// against. Reports ok=false when the cache cannot answer for every route.
func sqlBrowseScopeRows(
	ctx context.Context,
	db sqlQueryable,
	prefixes []string,
	systems []systemdefs.System,
) (rows int, ok bool, err error) {
	if len(prefixes) == 0 {
		return 0, false, nil
	}
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil || !ready {
		return 0, false, err
	}
	for _, prefix := range prefixes {
		count, usable, countErr := sqlBrowseDirectFileCountFromCache(ctx, db, database.BrowseFileCountOptions{
			PathPrefix: prefix,
			Systems:    systems,
		})
		if countErr != nil || !usable {
			return 0, false, countErr
		}
		rows += count
	}
	return rows, true, nil
}

// browseTagDriverCandidates returns the filters that could be resolved from the
// tag side. Only required filters qualify: NOT filters already resolve to a
// forward anti-set, OR filters are one clause per tag type, and credit filters match
// across three tag types, which the bounded count below does not model.
func browseTagDriverCandidates(filters []zapscript.TagFilter) []zapscript.TagFilter {
	candidates := make([]zapscript.TagFilter, 0, len(filters))
	for _, filter := range filters {
		if filter.Operator == zapscript.TagOperatorNOT || filter.Operator == zapscript.TagOperatorOR {
			continue
		}
		if filter.Type == string(tags.TagTypeCredit) {
			continue
		}
		candidates = append(candidates, filter)
	}
	return candidates
}

// sqlBrowseTagPlan picks the side a tag-filtered browse drives from, by finding
// the required filter carrying fewer rows than the browse will read.
//
// The count stops at the scope, so the worst case reads scopeRows entries of
// mediatags_tag_media_idx — one sequential pass over a covering index, to decide
// whether to avoid that many random probes into two tag tables. Title tags are
// counted as rows too, which overstates the media a tag covers and so errs
// toward the probing the browse would have done anyway.
func sqlBrowseTagPlan(
	ctx context.Context,
	db sqlQueryable,
	filters []zapscript.TagFilter,
	scopeRows int,
	scopeKnown bool,
) browseTagPlan {
	if !scopeKnown || scopeRows <= 0 || len(filters) == 0 {
		return browseTagPlan{}
	}

	var (
		best      zapscript.TagFilter
		bestRows  int
		bestFound bool
	)
	for _, filter := range browseTagDriverCandidates(filters) {
		tagType, tagValue := resolveFilter(filter.Type, filter.Value)
		var rows int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
			SELECT 1 FROM MediaTags
				INNER JOIN Tags ON MediaTags.TagDBID = Tags.DBID
				INNER JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
				WHERE TagTypes.Type = ? AND Tags.Tag = ?
			UNION ALL
			SELECT 1 FROM MediaTitleTags
				INNER JOIN Tags ON MediaTitleTags.TagDBID = Tags.DBID
				INNER JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
				WHERE TagTypes.Type = ? AND Tags.Tag = ?
			LIMIT ?
		)`, tagType, tagValue, tagType, tagValue, scopeRows).Scan(&rows)
		if err != nil {
			// A browse that still works is worth more than the faster shape.
			log.Debug().Err(err).Str("tag", tagType+":"+tagValue).
				Msg("browse tag cardinality probe failed; probing candidates instead")
			return browseTagPlan{}
		}
		if rows >= scopeRows {
			continue
		}
		if !bestFound || rows < bestRows {
			best, bestRows, bestFound = filter, rows, true
		}
	}
	if !bestFound {
		return browseTagPlan{}
	}
	return browseTagPlan{driveFromTag: &best}
}

// browsePrefixTagPlan plans a tag filter over one directory.
func browsePrefixTagPlan(
	ctx context.Context,
	db sqlQueryable,
	prefix string,
	systems []systemdefs.System,
	filters []zapscript.TagFilter,
) browseTagPlan {
	if len(filters) == 0 {
		return browseTagPlan{}
	}
	scope, known, err := sqlBrowseScopeRows(ctx, db, []string{prefix}, systems)
	if err != nil {
		log.Debug().Err(err).Str("pathPrefix", prefix).Msg("browse tag scope lookup failed")
		return browseTagPlan{}
	}
	return sqlBrowseTagPlan(ctx, db, filters, scope, known)
}

// browseOverlayTagPlan plans a tag filter over a merged root's routes.
func browseOverlayTagPlan(
	ctx context.Context, db sqlQueryable, opts *database.BrowseFilesOptions,
) browseTagPlan {
	return browseOverlayRoutesTagPlan(ctx, db, opts.Overlay, opts.Systems, opts.Tags)
}

func browseOverlayCountTagPlan(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // mirrors the caller's value options
) browseTagPlan {
	return browseOverlayRoutesTagPlan(ctx, db, opts.Overlay, opts.Systems, opts.Tags)
}

func browseOverlayRoutesTagPlan(
	ctx context.Context,
	db sqlQueryable,
	overlay *database.BrowseOverlay,
	systems []systemdefs.System,
	filters []zapscript.TagFilter,
) browseTagPlan {
	if len(filters) == 0 {
		return browseTagPlan{}
	}
	sources := browseOverlaySources(overlay)
	prefixes := make([]string, len(sources))
	for i := range sources {
		prefixes[i] = sources[i].PathPrefix
	}
	scope, known, err := sqlBrowseScopeRows(ctx, db, prefixes, systems)
	if err != nil {
		log.Debug().Err(err).Msg("browse overlay tag scope lookup failed")
		return browseTagPlan{}
	}
	return sqlBrowseTagPlan(ctx, db, filters, scope, known)
}

func browseFilesFilterCondition(
	opts *database.BrowseFilesOptions,
	includeParent bool,
	tagPlan browseTagPlan,
) (where string, args []any) {
	letterClauses, letterArgs := BuildLetterFilterSQL(opts.Letter, "m.SortName")
	// Which side a tag filter drives from depends on which is smaller; see
	// browseTagPlan.
	tagClauses, tagArgs := buildBrowseTagFilterSQL(opts.Tags, "m", tagPlan)
	conditions := make([]string, 0, 3+len(letterClauses)+len(tagClauses))
	if includeParent {
		conditions = append(conditions, `m.ParentDir = ?`)
		args = append(args, opts.PathPrefix)
	}
	conditions = append(conditions, `m.IsMissing = 0`)
	conditions = append(conditions, letterClauses...)

	args = append(args, letterArgs...)
	if systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems); systemClause != "" {
		conditions = append(conditions, systemClause)
		args = append(args, systemArgs...)
	}
	conditions = append(conditions, tagClauses...)
	args = append(args, tagArgs...)

	return strings.Join(conditions, " AND "), args
}

func browseFilesBaseCondition(
	opts *database.BrowseFilesOptions, tagPlan browseTagPlan,
) (where string, args []any) {
	return browseFilesFilterCondition(opts, true, tagPlan)
}

func browseFilenameExpr() string {
	return `substr(m.Path, length(m.ParentDir) + 1)`
}

func browseNaturalSortExpr(expr string) string {
	return expr + " COLLATE " + browseDirectoryCollationName
}

func browseTitleSortExpr() string {
	return "m.SortName COLLATE " + browseTitleCollationName
}

func browseRankPrefixSortExpr() string {
	filename := browseFilenameExpr()
	return `CASE WHEN substr(` + filename + `, 1, 1) BETWEEN '0' AND '9' ` +
		`THEN printf('%010d:%s', CAST(` + filename + ` AS INTEGER), ` + filename + `) ` +
		`ELSE 'zzzzzzzzzz:' || m.SortName END`
}

func browseSortExpr(sortOrder string) string {
	switch sortOrder {
	case "filename-asc", "filename-desc":
		return "m.Path"
	case browseSortRankPrefixAsc, browseSortRankPrefixDesc:
		return browseRankPrefixSortExpr()
	case browseSortDatePrefixAsc, browseSortDatePrefixDesc:
		return browseFilenameExpr()
	default:
		return browseTitleSortExpr()
	}
}

func browseSortClause(sortOrder string) string {
	expr := browseSortExpr(sortOrder)
	switch sortOrder {
	case "name-desc", "filename-desc", browseSortRankPrefixDesc, browseSortDatePrefixDesc:
		return expr + " DESC, m.DBID DESC"
	default:
		return expr + " ASC, m.DBID ASC"
	}
}

// browseCursorCondition is the keyset predicate for a cursor page, written so
// the planner can start the index scan at the cursor instead of filtering from
// the top of the partition.
//
// The obvious form is the row-value comparison (expr, m.DBID) > (?, ?), which
// says exactly the right thing but is not something SQLite turns into an index
// range: measured against idx_media_browse_sort it plans as
// (ParentDir=? AND IsMissing=?) and reads the partition from its first row on
// every page. Paging a folder was therefore quadratic in its size — the last
// page of a 7,000-file folder scanned all 7,000 index entries to return six
// rows (#1460).
//
// Splitting it into a redundant bound on the ordered column plus the tie-break
// gives the planner the bounds it needs, and plans as
// (ParentDir=? AND IsMissing=? AND SortName>?). The two forms select the same
// rows: expr >= ? admits the cursor's own value, and the disjunction then keeps
// only rows past it. This is the same reasoning as the redundant range in
// browseOverlayRouteSort: the bound is implied by the data either way, but only
// spelled out does the planner see it.
//
// The caller binds three values: the sort bound, the sort tie-break, and the
// last row's DBID.
func browseCursorCondition(sortOrder string) string {
	expr := browseSortExpr(sortOrder)
	switch sortOrder {
	case "name-desc", "filename-desc", browseSortRankPrefixDesc, browseSortDatePrefixDesc:
		return ` AND ` + expr + ` <= ? AND (` + expr + ` < ? OR m.DBID < ?)`
	default:
		return ` AND ` + expr + ` >= ? AND (` + expr + ` > ? OR m.DBID > ?)`
	}
}

// browseCursorArgs are the values browseCursorCondition binds, in order.
func browseCursorArgs(cursor *database.BrowseCursor) []any {
	return []any{cursor.SortValue, cursor.SortValue, cursor.LastID}
}

func resolveBrowseSortMode(ctx context.Context, db sqlQueryable, opts *database.BrowseFilesOptions) string {
	if opts.Cursor != nil && opts.Cursor.SortMode != "" {
		return opts.Cursor.SortMode
	}
	if opts.Letter != nil {
		return opts.Sort
	}
	if opts.Sort != "" && opts.Sort != "name-asc" && opts.Sort != "name-desc" {
		return opts.Sort
	}

	cacheKey := prefixPolicyCacheKey(opts.PathPrefix, opts.Systems)
	policy, cached := cachedPrefixPolicy(db, cacheKey)
	if !cached {
		var err error
		policy, err = detectBrowsePrefixPolicy(ctx, db, opts.PathPrefix, opts.Systems)
		if err != nil {
			log.Debug().Err(err).Str("path", opts.PathPrefix).Msg("browse prefix policy detection failed")
			return opts.Sort
		}
		storePrefixPolicy(db, cacheKey, policy)
	}
	if !policy.Enabled {
		return opts.Sort
	}
	desc := opts.Sort == "name-desc"
	switch policy.Kind {
	case browseprefix.KindRank:
		if desc {
			return browseSortRankPrefixDesc
		}
		return browseSortRankPrefixAsc
	case browseprefix.KindDate:
		if desc {
			return browseSortDatePrefixDesc
		}
		return browseSortDatePrefixAsc
	default:
		return opts.Sort
	}
}

func detectBrowsePrefixPolicy(
	ctx context.Context,
	db sqlQueryable,
	pathPrefix string,
	systems []systemdefs.System,
) (browseprefix.Policy, error) {
	conditions := []string{`m.ParentDir = ?`, `m.IsMissing = 0`}
	args := []any{pathPrefix}
	if systemClause, systemArgs := browseSystemFilterClause("s.SystemID", systems); systemClause != "" {
		conditions = append(conditions, systemClause)
		args = append(args, systemArgs...)
	}

	// Sample rather than scan: the policy is a fraction-vs-threshold heuristic, so a
	// bounded sample estimates the ratio without reading every path under a directory
	// that may hold ~1M files on large libraries. DBID is the rowid, so the ParentDir
	// index yields either DBID direction without sorting the partition, and each scan
	// stops at the limit.
	base := `SELECT m.DBID, m.Path
		FROM Media m
		INNER JOIN Systems s ON m.SystemDBID = s.DBID
		WHERE ` + strings.Join(conditions, " AND ")
	limit := fmt.Sprintf(" LIMIT %d", browseprefix.DefaultSampleLimit)

	ids, paths, err := queryBrowsePrefixSample(ctx, db, base+" ORDER BY m.DBID ASC"+limit, args)
	if err != nil {
		return browseprefix.Policy{}, err
	}
	// A truncated forward sample is order-biased: DBID order is insertion
	// (filesystem walk) order, and numbered-prefix files sort to the front of a
	// directory, so the head of a large mixed directory over-represents exactly
	// the pattern the heuristic looks for. Blend in an equally cheap sample from
	// the other end of the partition to decorrelate the estimate.
	if len(paths) == browseprefix.DefaultSampleLimit {
		tailIDs, tailPaths, tailErr := queryBrowsePrefixSample(ctx, db, base+" ORDER BY m.DBID DESC"+limit, args)
		if tailErr != nil {
			return browseprefix.Policy{}, tailErr
		}
		seen := make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			seen[id] = struct{}{}
		}
		for i, id := range tailIDs {
			if _, ok := seen[id]; !ok {
				paths = append(paths, tailPaths[i])
			}
		}
	}
	return browseprefix.DetectPolicyForPaths(paths, browseprefix.DefaultThreshold, browseprefix.DefaultMinFiles), nil
}

// queryBrowsePrefixSample runs one bounded sample scan for prefix-policy
// detection, returning the sampled media DBIDs (for overlap dedup between the
// forward and backward scans) alongside their paths.
func queryBrowsePrefixSample(
	ctx context.Context,
	db sqlQueryable,
	query string,
	args []any,
) (ids []int64, paths []string, err error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("browse prefix detection query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		var path string
		if scanErr := rows.Scan(&id, &path); scanErr != nil {
			return nil, nil, fmt.Errorf("browse prefix detection scan: %w", scanErr)
		}
		ids = append(ids, id)
		paths = append(paths, path)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, nil, fmt.Errorf("browse prefix detection rows: %w", rowsErr)
	}
	return ids, paths, nil
}

func sqlBrowseFiles(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseFilesOptions,
) ([]database.SearchResultWithCursor, error) {
	if len(browseOverlaySources(opts.Overlay)) > 0 {
		return sqlBrowseOverlayFilesFromMedia(ctx, db, opts)
	}
	return sqlBrowseFilesFromMedia(ctx, db, opts)
}

// overlayHigherPriorityDirectoryCondition drops a directory that a
// higher-priority route also provides, so an overlaid path shows one entry
// rather than one per route.
//
// INDEXED BY idx_media_browse_sort is load-bearing, not a hint. This runs as a
// correlated subquery once per candidate row, and its ParentDir bounds are
// built by concatenation from the outer row, so the planner cannot see them as
// a range at plan time. Left to choose, it picked media_missing_idx —
// IsMissing = 0 matches every row in the table, so each candidate scanned the
// whole of Media and only then filtered on ParentDir.
//
// Measured on the #1279 device database (229,553 rows): browsing a 4-file
// directory took 64 ms, and a 20,131-file directory did not finish in ten
// minutes. Against idx_media_browse_sort (ParentDir, IsMissing, ...) the same
// two are 0.6 ms and 22 ms, because the bounds become a covering range scan.
// The index is created by the base schema migration and recreated by
// CreateSecondaryIndexes, so it is always present.
func overlayHigherPriorityDirectoryCondition(excludeHidden bool) string {
	return `NOT EXISTS (
	SELECT 1
	FROM sources higher
	INNER JOIN Media descendant INDEXED BY idx_media_browse_sort ON descendant.IsMissing = 0
	WHERE higher.priority < sources.priority
		AND higher.include_dirs = 1
		AND descendant.ParentDir >= higher.parent_dir || substr(m.Path, length(m.ParentDir) + 1) || '/'
		AND descendant.ParentDir < higher.parent_dir ||
			substr(m.Path, length(m.ParentDir) + 1) || '/' || char(1114111)` +
		browseVisibilityCondition("descendant.DBID", excludeHidden) + `
)`
}

// browseOverlayPreferredRouteCondition drops a candidate whose filename a
// higher-priority route already supplies as a file.
//
// This is exactly what ROW_NUMBER() OVER (PARTITION BY <filename> ORDER BY
// priority) used to decide. A row ranked first precisely when no higher-priority
// route held its name: one route cannot hold a name twice, because Path is
// unique under a fixed ParentDir, and no two routes share a priority, because
// priority is the slice index. So the rank test and this predicate select the
// same rows.
//
// Ranking cost a temp B-tree sort of every direct file in every route before a
// single row could be emitted. Measured on the #1398 MiSTer corpus, two routes
// over 20,000 files: 8.7 s to count and 11.0 s to list. As a predicate the
// highest-priority route short-circuits on priority = 0 without probing at all,
// and every other route pays one equality lookup on media_path_idx per row.
//
// The rival must pass the same system filter as the candidate, because ranking
// partitioned only over rows that had already passed it.
func browseOverlayPreferredRouteCondition(
	systems []systemdefs.System, excludeHidden bool,
) (condition string, args []any) {
	condition = `(sources.priority = 0 OR NOT EXISTS (
		SELECT 1
		FROM sources preferred
		INNER JOIN Media rival
			ON rival.Path = preferred.parent_dir || substr(m.Path, length(m.ParentDir) + 1)
		WHERE preferred.priority < sources.priority
			AND rival.IsMissing = 0` + browseVisibilityCondition("rival.DBID", excludeHidden)
	if clause, systemArgs := browseSystemFilterClause("rs.SystemID", systems); clause != "" {
		condition += `
			AND rival.SystemDBID IN (SELECT rs.DBID FROM Systems rs WHERE ` + clause + `)`
		args = systemArgs
	}
	return condition + `
	))`, args
}

// browseOverlayShadowedByDirectoryCondition is the directory shadow rule under
// the same short-circuit: nothing outranks priority 0, so the first route never
// runs the correlated probe.
func browseOverlayShadowedByDirectoryCondition(excludeHidden bool) string {
	return `(sources.priority = 0 OR ` + overlayHigherPriorityDirectoryCondition(excludeHidden) + `)`
}

// browseOverlayMergeSource is the FROM clause both merge statements read
// candidates through, and browseOverlaySourcesCTE the routes it joins against.
const (
	browseOverlaySourcesCTE  = `WITH sources(parent_dir, priority, include_dirs) AS (VALUES `
	browseOverlayMergeSource = `FROM sources
		INNER JOIN Media m ON m.ParentDir = sources.parent_dir
		INNER JOIN Systems s ON m.SystemDBID = s.DBID`
)

// browseOverlaySourceValues renders the routes as the sources CTE's VALUES rows.
func browseOverlaySourceValues(sources []database.BrowseSource) (values string, args []any) {
	rows := make([]string, len(sources))
	args = make([]any, 0, len(sources)*3+16)
	for i := range sources {
		rows[i] = "(?, ?, ?)"
		args = append(args, sources[i].PathPrefix, i, sources[i].IncludeDirs)
	}
	return strings.Join(rows, ","), args
}

// browseOverlayRouteDedupeCondition drops a candidate whose filename one
// specific higher-priority route already supplies as a file. Takes the route's
// prefix as an argument so it can sit inside a per-route branch, where the
// candidate's own route is fixed and there is no sources CTE to join against.
const browseOverlayRouteDedupeCondition = `NOT EXISTS (
			SELECT 1 FROM Media rival
			WHERE rival.Path = ? || substr(m.Path, length(m.ParentDir) + 1)
				AND rival.IsMissing = 0`

// browseOverlayRouteShadowCondition is overlayHigherPriorityDirectoryCondition
// for one specific higher-priority route. Same reasoning, same load-bearing
// INDEXED BY: the ParentDir bounds are built by concatenation from the outer
// row, so without the hint the planner takes media_missing_idx and each
// candidate scans the whole of Media (#1279).
func browseOverlayRouteShadowCondition(excludeHidden bool) string {
	return `NOT EXISTS (
			SELECT 1 FROM Media descendant INDEXED BY idx_media_browse_sort
			WHERE descendant.IsMissing = 0
				AND descendant.ParentDir >= ? || substr(m.Path, length(m.ParentDir) + 1) || '/'
				AND descendant.ParentDir < ? || substr(m.Path, length(m.ParentDir) + 1) || '/' || char(1114111)` +
		browseVisibilityCondition("descendant.DBID", excludeHidden) + `
		)`
}

// browseOverlayRouteMergeConditions returns the merge predicates route i must
// pass, one pair per route the merge prefers, along with their arguments.
func browseOverlayRouteMergeConditions(
	sources []database.BrowseSource, index int, systems []systemdefs.System, excludeHidden bool,
) (conditions []string, args []any) {
	systemClause, systemArgs := browseSystemFilterClause("rs.SystemID", systems)
	for j := range index {
		dedupe := browseOverlayRouteDedupeCondition + browseVisibilityCondition("rival.DBID", excludeHidden)
		args = append(args, sources[j].PathPrefix)
		if systemClause != "" {
			dedupe += `
				AND rival.SystemDBID IN (SELECT rs.DBID FROM Systems rs WHERE ` + systemClause + `)`
			args = append(args, systemArgs...)
		}
		conditions = append(conditions, dedupe+`
		)`)
		if !sources[j].IncludeDirs {
			continue
		}
		conditions = append(conditions, browseOverlayRouteShadowCondition(excludeHidden))
		args = append(args, sources[j].PathPrefix, sources[j].PathPrefix)
	}
	return conditions, args
}

// browseOverlayRouteSort returns how one route's rows should be ordered and
// seeked, given the sort the caller asked for and the route's prefix.
//
// A filename sort orders by substr(m.Path, length(m.ParentDir) + 1), which no
// index can serve, so a route sorted that way has to be read in full. Within one
// route the prefix is constant, so that suffix and m.Path put the rows in the
// same order, and ordering by m.Path rides media_path_idx instead. The redundant
// range is what lets the planner see it: m.ParentDir = ? already implies it, but
// only as a fact about the data, not as bounds on the ordered column.
//
// The emitted SortValue stays the suffix either way, so cursors issued before
// this and the merge across routes both keep working on the same values.
func browseOverlayRouteSort(
	sortExpr, prefix string, cursor *database.BrowseCursor,
) browseRouteSort {
	route := browseRouteSort{orderExpr: sortExpr}
	if cursor != nil {
		route.cursorValue = cursor.SortValue
	}
	if sortExpr != browseFilenameExpr() {
		return route
	}
	route.orderExpr = "m.Path"
	route.rangeClause = ` AND m.Path >= ? AND m.Path < ? || char(1114111)`
	route.rangeArgs = []any{prefix, prefix}
	if cursor != nil {
		route.cursorValue = prefix + cursor.SortValue
	}
	return route
}

// browseOverlayCursorCondition is browseCursorCondition for a merge branch,
// where the ordered expression varies per route. Same reason for the redundant
// bound: a row-value comparison is not turned into an index range, so without
// it every branch re-read its route from the first row on every page.
func browseOverlayCursorCondition(orderExpr, cursorOp string) string {
	bound, tie := ">=", ">"
	if cursorOp == "<" {
		bound, tie = "<=", "<"
	}
	return `
			AND ` + orderExpr + ` ` + bound + ` ?
			AND (` + orderExpr + ` ` + tie + ` ? OR m.DBID ` + tie + ` ?)`
}

// browseRouteSort is how one route is ordered and seeked within the merge.
type browseRouteSort struct {
	cursorValue any
	orderExpr   string
	rangeClause string
	rangeArgs   []any
}

// browseOverlayMergedFilesQuery reads each route's own best rows and merges
// those, rather than reading every route in full and sorting the result.
//
// A merged root cannot ride one index the way a single directory can, so the
// flat statement had to read every direct file in every route and sort them for
// one page. On the #1398 device corpus, two routes over 20,000 files, that was
// 11.0 s a page. Each route on its own is an ordered range of
// idx_media_browse_sort, so a per-route branch stops as soon as it has Limit
// rows, and the outer query merges at most one page per route.
//
// Taking each route's top rows is safe because the merge predicates are applied
// inside the branch, before its LIMIT: a branch yields that route's best
// surviving rows, and the best surviving rows overall are among them, which is
// the ordinary k-way merge argument. Filtering after the LIMIT instead would
// not be safe, because a route whose leading rows are all dropped would hide
// the surviving rows behind them.
func browseOverlayMergedFilesQuery(
	opts *database.BrowseFilesOptions, sortExpr, direction, cursorOp string, tagPlan browseTagPlan,
) (query string, args []any) {
	sources := browseOverlaySources(opts.Overlay)
	branches := make([]string, len(sources))
	for i := range sources {
		routeOpts := *opts
		routeOpts.PathPrefix = sources[i].PathPrefix
		where, whereArgs := browseFilesFilterCondition(&routeOpts, true, tagPlan)
		args = append(args, whereArgs...)

		route := browseOverlayRouteSort(sortExpr, sources[i].PathPrefix, opts.Cursor)
		where += route.rangeClause
		args = append(args, route.rangeArgs...)

		mergeConditions, mergeArgs := browseOverlayRouteMergeConditions(sources, i, opts.Systems, opts.ExcludeHidden)
		if len(mergeConditions) > 0 {
			where += `
			AND ` + strings.Join(mergeConditions, `
			AND `)
		}
		args = append(args, mergeArgs...)

		if opts.Cursor != nil {
			where += browseOverlayCursorCondition(route.orderExpr, cursorOp)
			args = append(args, route.cursorValue, route.cursorValue, opts.Cursor.LastID)
		}
		branches[i] = `SELECT * FROM (
			SELECT m.DBID AS dbid, ` + sortExpr + ` AS sortval
			FROM Media m
			INNER JOIN Systems s ON m.SystemDBID = s.DBID
			WHERE ` + where + `
			ORDER BY ` + route.orderExpr + ` ` + direction + `, m.DBID ` + direction + `
			LIMIT ?
		)`
		// The rows a page skips can all come from one route, so each branch has
		// to reach past them.
		args = append(args, opts.Limit+opts.Offset)
	}

	// A subquery column carries no explicit collation, so the merge has to name
	// the same one again or it would order the branches by BINARY.
	mergeOrder := "candidates.sortval"
	if sortExpr == browseTitleSortExpr() {
		mergeOrder += " COLLATE " + browseTitleCollationName
	}
	return `WITH candidates AS (
		` + strings.Join(branches, `
		UNION ALL
		`) + `
	)
	SELECT s.SystemID, m.SortName, m.Path, m.DBID, m.MediaTitleDBID,
		mt.DisambiguationTypes, candidates.sortval AS SortValue
	FROM candidates
	INNER JOIN Media m ON m.DBID = candidates.dbid
	INNER JOIN Systems s ON m.SystemDBID = s.DBID
	INNER JOIN MediaTitles mt ON mt.DBID = m.MediaTitleDBID
	ORDER BY ` + mergeOrder + ` ` + direction + `, m.DBID ` + direction + `
	LIMIT ?` + browseOffsetClause(opts.Offset), append(append(args, opts.Limit), browseOffsetArgs(opts.Offset)...)
}

// browseOffsetClause is left out for an ordinary page, so its statement stays
// the one the query-plan tests measure.
func browseOffsetClause(offset int) string {
	if offset <= 0 {
		return ""
	}
	return " OFFSET ?"
}

func browseOffsetArgs(offset int) []any {
	if offset <= 0 {
		return nil
	}
	return []any{offset}
}

// browseOverlaySort maps a requested sort to the merge's ordered expression, its
// direction, and the comparison that seeks past a row in that direction.
func browseOverlaySort(sortOrder string) (sortExpr, direction, cursorOp string) {
	sortExpr = browseTitleSortExpr()
	if sortOrder == "filename-asc" || sortOrder == "filename-desc" {
		sortExpr = browseFilenameExpr()
	}
	if sortOrder == "name-desc" || sortOrder == "filename-desc" {
		return sortExpr, "DESC", "<"
	}
	return sortExpr, "ASC", ">"
}

// browseOverlayFilesQuery builds the overlay file-listing statement and its
// arguments. Separate from the exec so the query-plan regression test can
// measure the statement production actually runs, matching
// browseOverlayFileCountQuery.
func browseOverlayFilesQuery(
	opts *database.BrowseFilesOptions, tagPlan browseTagPlan,
) (query string, args []any) {
	sortExpr, direction, cursorOp := browseOverlaySort(opts.Sort)

	sole, single := browseOverlaySoleSource(opts.Overlay)
	if !single {
		return browseOverlayMergedFilesQuery(opts, sortExpr, direction, cursorOp, tagPlan)
	}

	// One route has nothing to merge, so it reads Media directly and the route
	// prefix is just the parent filter. See browseOverlaySoleSource.
	routeOpts := *opts
	routeOpts.PathPrefix = sole.PathPrefix
	where, args := browseFilesFilterCondition(&routeOpts, true, tagPlan)
	route := browseOverlayRouteSort(sortExpr, sole.PathPrefix, opts.Cursor)
	where += route.rangeClause
	args = append(args, route.rangeArgs...)
	query = ` SELECT s.SystemID, m.SortName, m.Path, m.DBID, m.MediaTitleDBID,
		mt.DisambiguationTypes, ` + sortExpr + ` AS SortValue
		FROM Media m
		INNER JOIN Systems s ON m.SystemDBID = s.DBID
		INNER JOIN MediaTitles mt ON mt.DBID = m.MediaTitleDBID
		WHERE ` + where
	if opts.Cursor != nil {
		query += browseOverlayCursorCondition(route.orderExpr, cursorOp)
		args = append(args, route.cursorValue, route.cursorValue, opts.Cursor.LastID)
	}
	query += ` ORDER BY ` + route.orderExpr + ` ` + direction + `, m.DBID ` + direction +
		` LIMIT ?` + browseOffsetClause(opts.Offset)
	return query, append(append(args, opts.Limit), browseOffsetArgs(opts.Offset)...)
}

func sqlBrowseOverlayFilesFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseFilesOptions,
) ([]database.SearchResultWithCursor, error) {
	query, args := browseOverlayFilesQuery(opts, browseOverlayTagPlan(ctx, db, opts))
	sortMode := opts.Sort

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse overlay files query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.SearchResultWithCursor
	for rows.Next() {
		var r database.SearchResultWithCursor
		if scanErr := rows.Scan(
			&r.SystemID, &r.Name, &r.Path, &r.MediaID, &r.MediaTitleID, &r.DisambiguationTypes, &r.SortValue,
		); scanErr != nil {
			return nil, fmt.Errorf("browse overlay files scan: %w", scanErr)
		}
		if r.Name == "" {
			base := filepath.Base(r.Path)
			if ext := filepath.Ext(base); ext != "" {
				base = base[:len(base)-len(ext)]
			}
			r.Name = base
		}
		r.SortMode = sortMode
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse overlay files rows: %w", rowsErr)
	}
	if err = fetchAndAttachUtilityTags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse overlay files tags: %w", err)
	}
	if err = fetchAndAttachCoverFlags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse overlay files cover flags: %w", err)
	}
	if err = attachZapScriptTags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse overlay files disambiguation: %w", err)
	}
	return results, nil
}

// browseFilesQuery builds the single-directory file-listing statement and its
// arguments. Separate from the exec so a query-plan test can measure the
// statement production actually runs rather than a copy of it, matching
// browseOverlayFilesQuery.
func browseFilesQuery(
	opts *database.BrowseFilesOptions, sortMode string, tagPlan browseTagPlan,
) (query string, args []any) {
	where, args := browseFilesBaseCondition(opts, tagPlan)
	query = `SELECT s.SystemID, m.SortName, m.Path, m.DBID, m.MediaTitleDBID, ` +
		`mt.DisambiguationTypes, ` + browseSortExpr(sortMode) + ` AS SortValue
		FROM Media m
		INNER JOIN Systems s ON m.SystemDBID = s.DBID
		INNER JOIN MediaTitles mt ON mt.DBID = m.MediaTitleDBID
		WHERE ` + where
	if opts.Cursor != nil {
		query += browseCursorCondition(sortMode)
		args = append(args, browseCursorArgs(opts.Cursor)...)
	}
	query += ` ORDER BY ` + browseSortClause(sortMode) + ` LIMIT ?` + browseOffsetClause(opts.Offset)
	return query, append(append(args, opts.Limit), browseOffsetArgs(opts.Offset)...)
}

func sqlBrowseFilesFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseFilesOptions,
) ([]database.SearchResultWithCursor, error) {
	tagPlan := browsePrefixTagPlan(ctx, db, opts.PathPrefix, opts.Systems, opts.Tags)
	sortModeStarted := time.Now()
	sortMode := resolveBrowseSortMode(ctx, db, opts)
	sortModeElapsed := time.Since(sortModeStarted)
	query, args := browseFilesQuery(opts, sortMode, tagPlan)

	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse files query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.SearchResultWithCursor
	for rows.Next() {
		var r database.SearchResultWithCursor
		if scanErr := rows.Scan(
			&r.SystemID, &r.Name, &r.Path, &r.MediaID, &r.MediaTitleID, &r.DisambiguationTypes, &r.SortValue,
		); scanErr != nil {
			return nil, fmt.Errorf("browse files scan: %w", scanErr)
		}
		// SortName is '' on rows that pre-date the migration; derive a display
		// name from the filename so the grid is never empty until reindex.
		if r.Name == "" {
			base := filepath.Base(r.Path)
			if ext := filepath.Ext(base); ext != "" {
				base = base[:len(base)-len(ext)]
			}
			r.Name = base
		}
		r.SortMode = sortMode
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse files rows: %w", rowsErr)
	}
	queryElapsed := time.Since(queryStarted)

	tagsStarted := time.Now()
	if err := fetchAndAttachUtilityTags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse files tags: %w", err)
	}
	tagsElapsed := time.Since(tagsStarted)

	coverFlagsStarted := time.Now()
	if err := fetchAndAttachCoverFlags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse files cover flags: %w", err)
	}
	coverFlagsElapsed := time.Since(coverFlagsStarted)

	// Populate ZapScriptTags from the title's precomputed disambiguating types
	// (single indexed lookup). Title-global, so it is correct regardless of how
	// siblings fall across pages or sort order.
	siblingsStarted := time.Now()
	if err := attachZapScriptTags(ctx, db, results); err != nil {
		return nil, fmt.Errorf("browse files disambiguation: %w", err)
	}
	siblingsElapsed := time.Since(siblingsStarted)
	browseElapsed := sortModeElapsed + queryElapsed + tagsElapsed + coverFlagsElapsed + siblingsElapsed

	logEvent := log.Debug()
	message := "browse files step timing"
	if coverFlagsElapsed >= browseSlowCoverFlagsThreshold || browseElapsed >= browseSlowFilesThreshold {
		logEvent = log.Warn()
		message = "slow browse files step timing"
	}
	logEvent.
		Str("pathPrefix", opts.PathPrefix).
		Strs("systems", browseSystemIDsForLog(opts.Systems)).
		Int("rows", len(results)).
		Dur("duration", browseElapsed).
		Dur("sortModeDuration", sortModeElapsed).
		Dur("queryDuration", queryElapsed).
		Dur("tagsDuration", tagsElapsed).
		Dur("coverFlagsDuration", coverFlagsElapsed).
		Dur("siblingsDuration", siblingsElapsed).
		Msg(message)
	return results, nil
}

// fetchAndAttachCoverFlags sets HasCover on each result based on whether the
// media or its title has at least one image property row. Image property tag
// DBIDs are resolved once per database handle, so every browse page can check
// MediaProperties/MediaTitleProperties directly without joining Tags/TagTypes
// or LIKE-scanning tag strings. Results with no image property get HasCover=false.
//
// The title-scope check keys off MediaTitleID. A caller that builds results
// without populating it (e.g. a synthetic singleton container alias) would
// otherwise silently skip title-scoped covers, blanking the grid for folder-based
// systems. backfillMissingTitleIDs resolves any missing IDs first, so cover flags
// are correct regardless of which fields the caller filled in.
func fetchAndAttachCoverFlags(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	if len(results) == 0 {
		return nil
	}

	imageTagIDs, err := resolveImagePropertyTagDBIDs(ctx, db)
	if err != nil {
		return fmt.Errorf("browse cover flags image tags: %w", err)
	}
	if len(imageTagIDs) == 0 {
		return nil
	}

	if err = backfillMissingTitleIDs(ctx, db, results); err != nil {
		return fmt.Errorf("browse cover flags backfill title ids: %w", err)
	}

	if coverIndex := cachedCoverAvailabilityIndex(db); coverIndex != nil {
		for i := range results {
			results[i].HasCover = coverIndex.hasTitle(results[i].MediaTitleID) ||
				coverIndex.hasMedia(results[i].MediaID)
		}
		return nil
	}
	ensureCoverAvailabilityIndexBuild(db, imageTagIDs)

	// Scrapers normally store artwork at title scope. Resolve title covers first,
	// then query media-scope properties only for entries that remain uncovered.
	// This preserves media-level overrides without probing both property tables
	// for every result.
	titleIDs := make([]int64, 0, len(results))
	titleIndex := make(map[int64][]int, len(results))
	for i := range results {
		if results[i].MediaTitleID == 0 {
			continue
		}
		if _, ok := titleIndex[results[i].MediaTitleID]; !ok {
			titleIDs = append(titleIDs, results[i].MediaTitleID)
		}
		titleIndex[results[i].MediaTitleID] = append(titleIndex[results[i].MediaTitleID], i)
	}

	if len(titleIDs) > 0 {
		coveredTitleIDs, queryErr := queryImagePropertyEntityIDs(
			ctx, db, coverPropertyScopeTitle, titleIDs, imageTagIDs,
		)
		if queryErr != nil {
			return fmt.Errorf("browse cover flags query: %w", queryErr)
		}
		for id := range coveredTitleIDs {
			for _, idx := range titleIndex[id] {
				results[idx].HasCover = true
			}
		}
	}

	mediaIDs := make([]int64, 0, len(results))
	mediaIndex := make(map[int64][]int, len(results))
	for i := range results {
		if results[i].HasCover || results[i].MediaID <= 0 {
			continue
		}
		if _, ok := mediaIndex[results[i].MediaID]; !ok {
			mediaIDs = append(mediaIDs, results[i].MediaID)
		}
		mediaIndex[results[i].MediaID] = append(mediaIndex[results[i].MediaID], i)
	}
	if len(mediaIDs) == 0 {
		return nil
	}

	coveredMediaIDs, err := queryImagePropertyEntityIDs(
		ctx, db, coverPropertyScopeMedia, mediaIDs, imageTagIDs,
	)
	if err != nil {
		return fmt.Errorf("browse cover flags query: %w", err)
	}
	for id := range coveredMediaIDs {
		for _, idx := range mediaIndex[id] {
			results[idx].HasCover = true
		}
	}
	return nil
}

func buildCoverAvailabilityIndex(
	ctx context.Context,
	db sqlQueryable,
	imageTagIDs []int64,
) (*coverAvailabilityIndex, error) {
	started := time.Now()
	titleIDs, err := queryAllImagePropertyEntityIDs(ctx, db, coverPropertyScopeTitle, imageTagIDs)
	if err != nil {
		return nil, fmt.Errorf("load title cover IDs: %w", err)
	}
	mediaIDs, err := queryAllImagePropertyEntityIDs(ctx, db, coverPropertyScopeMedia, imageTagIDs)
	if err != nil {
		return nil, fmt.Errorf("load media cover IDs: %w", err)
	}
	index := &coverAvailabilityIndex{
		titleIDs: sortAndCompactInt64s(titleIDs),
		mediaIDs: sortAndCompactInt64s(mediaIDs),
	}
	log.Debug().
		Int("titleIDs", len(index.titleIDs)).
		Int("mediaIDs", len(index.mediaIDs)).
		Int("bytes", (cap(index.titleIDs)+cap(index.mediaIDs))*8).
		Dur("duration", time.Since(started)).
		Msg("cover availability index built")
	return index, nil
}

func queryAllImagePropertyEntityIDs(
	ctx context.Context,
	db sqlQueryable,
	scope coverPropertyScope,
	imageTagIDs []int64,
) ([]int64, error) {
	tagPlaceholders := prepareVariadic("?", ",", len(imageTagIDs))
	var query string
	switch scope {
	case coverPropertyScopeMedia:
		query = `SELECT json_group_array(MediaDBID) FROM (
			SELECT mp.MediaDBID, mp.TypeTagDBID
			FROM MediaProperties mp
			WHERE mp.TypeTagDBID IN (` + tagPlaceholders + `)
			ORDER BY mp.MediaDBID, mp.TypeTagDBID)`
	case coverPropertyScopeTitle:
		query = `SELECT json_group_array(MediaTitleDBID) FROM (
			SELECT mtp.MediaTitleDBID, mtp.TypeTagDBID
			FROM MediaTitleProperties mtp
			WHERE mtp.TypeTagDBID IN (` + tagPlaceholders + `)
			ORDER BY mtp.MediaTitleDBID, mtp.TypeTagDBID)`
	default:
		return nil, fmt.Errorf("unknown cover property scope %d", scope)
	}

	args := make([]any, len(imageTagIDs))
	for i, id := range imageTagIDs {
		args[i] = id
	}
	// ORDER BY matches each table's unique covering index. SQLite scans that
	// compact index sequentially and returns one aggregate value, avoiding both
	// random table reads and one CGO row crossing per stored property.
	var rawIDs string
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	if err := db.QueryRowContext(ctx, query, args...).Scan(&rawIDs); err != nil {
		return nil, fmt.Errorf("query all cover IDs: %w", err)
	}
	var ids []int64
	if err := json.Unmarshal([]byte(rawIDs), &ids); err != nil {
		return nil, fmt.Errorf("decode cover IDs: %w", err)
	}
	return ids, nil
}

func sortAndCompactInt64s(ids []int64) []int64 {
	if len(ids) < 2 {
		return ids
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	write := 1
	for read := 1; read < len(ids); read++ {
		if ids[read] == ids[write-1] {
			continue
		}
		ids[write] = ids[read]
		write++
	}
	return ids[:write]
}

func queryImagePropertyEntityIDs(
	ctx context.Context,
	db sqlQueryable,
	scope coverPropertyScope,
	entityIDs []int64,
	imageTagIDs []int64,
) (map[int64]struct{}, error) {
	if len(entityIDs) == 0 || len(imageTagIDs) == 0 {
		return map[int64]struct{}{}, nil
	}

	var table, alias, entityColumn string
	switch scope {
	case coverPropertyScopeMedia:
		table, alias, entityColumn = "MediaProperties", "mp", "MediaDBID"
	case coverPropertyScopeTitle:
		table, alias, entityColumn = "MediaTitleProperties", "mtp", "MediaTitleDBID"
	default:
		return nil, fmt.Errorf("unknown cover property scope %d", scope)
	}

	chunkSize := sqliteMaxParams - len(imageTagIDs)
	if chunkSize <= 0 {
		return nil, fmt.Errorf("too many image property tag IDs: %d", len(imageTagIDs))
	}
	tagPlaceholders := prepareVariadic("?", ",", len(imageTagIDs))
	covered := make(map[int64]struct{})
	for start := 0; start < len(entityIDs); start += chunkSize {
		chunk := entityIDs[start:min(start+chunkSize, len(entityIDs))]
		entityPlaceholders := prepareVariadic("?", ",", len(chunk))
		query := `SELECT ` + alias + `.` + entityColumn + `
			FROM ` + table + ` ` + alias + `
			WHERE ` + alias + `.` + entityColumn + ` IN (` + entityPlaceholders + `)
			  AND ` + alias + `.TypeTagDBID IN (` + tagPlaceholders + `)`

		args := make([]any, 0, len(chunk)+len(imageTagIDs))
		for _, id := range chunk {
			args = append(args, id)
		}
		for _, id := range imageTagIDs {
			args = append(args, id)
		}

		if err := queryImagePropertyEntityIDChunk(ctx, db, query, args, covered); err != nil {
			return nil, err
		}
	}
	return covered, nil
}

func queryImagePropertyEntityIDChunk(
	ctx context.Context,
	db sqlQueryable,
	query string,
	args []any,
	covered map[int64]struct{},
) (err error) {
	//nolint:gosec // Caller selects table identifiers from fixed constants and generates placeholders internally.
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query cover entity IDs: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close cover entity ID rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return fmt.Errorf("scan cover entity ID: %w", scanErr)
		}
		covered[id] = struct{}{}
	}
	return rows.Err()
}

func fetchCoverStatuses(
	ctx context.Context, db sqlQueryable, refs []database.MediaRef,
) (map[int64]bool, error) {
	statuses := make(map[int64]bool, len(refs))
	results := make([]database.SearchResultWithCursor, 0, len(refs))
	seen := make(map[int64]struct{}, len(refs))
	for _, ref := range refs {
		if ref.MediaDBID <= 0 {
			continue
		}
		if _, ok := seen[ref.MediaDBID]; ok {
			continue
		}
		seen[ref.MediaDBID] = struct{}{}
		statuses[ref.MediaDBID] = false
		results = append(results, database.SearchResultWithCursor{
			MediaID:      ref.MediaDBID,
			MediaTitleID: ref.MediaTitleDBID,
		})
	}
	if err := fetchAndAttachCoverFlags(ctx, db, results); err != nil {
		return nil, err
	}
	for i := range results {
		statuses[results[i].MediaID] = results[i].HasCover
	}
	return statuses, nil
}

// backfillMissingTitleIDs populates MediaTitleID for any result that has a MediaID
// but no MediaTitleID, resolving it from the Media row (Media.MediaTitleDBID is NOT
// NULL). Callers that already set MediaTitleID — the file-browse path — pay nothing:
// the function returns before querying when no result is missing a title ID. The
// lookup is a single primary-key IN query, so it stays cheap for the alias path.
func backfillMissingTitleIDs(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	missing := make([]int64, 0)
	byMediaID := make(map[int64][]int)
	for i := range results {
		if results[i].MediaTitleID != 0 || results[i].MediaID == 0 {
			continue
		}
		if _, ok := byMediaID[results[i].MediaID]; !ok {
			missing = append(missing, results[i].MediaID)
		}
		byMediaID[results[i].MediaID] = append(byMediaID[results[i].MediaID], i)
	}
	if len(missing) == 0 {
		return nil
	}

	placeholders := prepareVariadic("?", ",", len(missing))
	args := make([]any, len(missing))
	for i, id := range missing {
		args[i] = id
	}
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	rows, err := db.QueryContext(ctx,
		`SELECT DBID, MediaTitleDBID FROM Media WHERE DBID IN (`+placeholders+`)`, args...)
	if err != nil {
		return fmt.Errorf("query media title ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var mediaID, titleID int64
		if scanErr := rows.Scan(&mediaID, &titleID); scanErr != nil {
			return fmt.Errorf("scan media title id: %w", scanErr)
		}
		for _, idx := range byMediaID[mediaID] {
			results[idx].MediaTitleID = titleID
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("media title id rows: %w", err)
	}
	return nil
}

// fetchAndAttachUtilityTags attaches every tag in tags.UtilityTags to any
// result that has one. A browse page normally has few or no utility-tagged
// entries, so the query returns near-zero rows against the composite PRIMARY
// KEY(MediaDBID, TagDBID) index on MediaTags. Full metadata tags are
// intentionally excluded from browse — the grid only needs utility tags; the
// detail pane fetches everything via media.meta.
//
// Utility tag DBID resolution is memoised in utilityTagCacheMap and only re-run
// when clearUtilityTagCache is called after tag dictionary changes.
//
// Assumption: utility tags are media-level user tags — no title-level join is
// needed. Add a title-level leg here if a future utility tag lives at the title
// level.
func fetchAndAttachUtilityTags(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	if len(results) == 0 {
		return nil
	}

	tagInfoByDBID, err := resolveUtilityTagDBIDs(ctx, db)
	if err != nil {
		return err
	}
	if len(tagInfoByDBID) == 0 {
		// None of the utility tags exist in the DB yet — nothing to attach.
		return nil
	}

	mediaIDs := make([]int64, len(results))
	for i := range results {
		mediaIDs[i] = results[i].MediaID
	}

	tagDBIDs := make([]int64, 0, len(tagInfoByDBID))
	for id := range tagInfoByDBID {
		tagDBIDs = append(tagDBIDs, id)
	}

	mediaPH := prepareVariadic("?", ",", len(mediaIDs))
	tagPH := prepareVariadic("?", ",", len(tagDBIDs))
	args := make([]any, 0, len(mediaIDs)+len(tagDBIDs))
	for _, id := range mediaIDs {
		args = append(args, id)
	}
	for _, id := range tagDBIDs {
		args = append(args, id)
	}

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	query := `SELECT mt.MediaDBID, mt.TagDBID FROM MediaTags mt
		WHERE mt.MediaDBID IN (` + mediaPH + `) AND mt.TagDBID IN (` + tagPH + `)`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("browse utility tags query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	toAttach := make(map[int64][]database.TagInfo)
	for rows.Next() {
		var mediaDBID, tagDBID int64
		if scanErr := rows.Scan(&mediaDBID, &tagDBID); scanErr != nil {
			return fmt.Errorf("browse utility tags scan: %w", scanErr)
		}
		if info, ok := tagInfoByDBID[tagDBID]; ok {
			toAttach[mediaDBID] = append(toAttach[mediaDBID], info)
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("browse utility tags rows: %w", err)
	}

	for i := range results {
		if infos, ok := toAttach[results[i].MediaID]; ok {
			results[i].Tags = append(results[i].Tags, infos...)
		}
	}
	return nil
}

func sqlBrowseFileCount(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // internal call mirrors MediaDBI value options
) (int, error) {
	if len(browseOverlaySources(opts.Overlay)) > 0 {
		sole, single := browseOverlaySoleSource(opts.Overlay)
		if !single {
			return sqlBrowseOverlayFileCount(ctx, db, opts)
		}
		// One route merges with nothing, so counting its direct files is a plain
		// count under that prefix. See browseOverlaySoleSource.
		opts.Overlay = nil
		opts.PathPrefix = sole.PathPrefix
	}

	// Letter and tag scopes need row-level predicates absent from compact cache.
	// Unfiltered directory totals can use v3's parent=self direct-file rows.
	if opts.Letter == nil && len(opts.Tags) == 0 && browseRouteCacheKey(opts.PathPrefix) != "/" {
		ready, err := sqlBrowseCacheReady(ctx, db)
		if err != nil {
			return 0, err
		}
		if ready {
			count, cacheUsable, cacheErr := sqlBrowseDirectFileCountFromCache(ctx, db, opts)
			if cacheErr != nil || cacheUsable {
				return count, cacheErr
			}
		}
	}
	return sqlBrowseFileCountFromMedia(ctx, db, opts)
}

// browseOverlayFileCountQuery builds the overlay file-count statement and its
// arguments. Separate from the exec so the query-plan regression test can
// measure the statement production actually runs rather than a copy of it.
func browseOverlayFileCountQuery(
	opts database.BrowseFileCountOptions, //nolint:gocritic // mirrors the caller's value options
	tagPlan browseTagPlan,
) (query string, args []any) {
	values, args := browseOverlaySourceValues(browseOverlaySources(opts.Overlay))

	// One flat statement: the merge is two predicates now, so there is no ranked
	// CTE to materialise and no second pass over Media to re-read the winners.
	where, filterArgs := browseFilesFilterCondition(&database.BrowseFilesOptions{
		Letter:  opts.Letter,
		Systems: opts.Systems,
		Tags:    opts.Tags,
	}, false, tagPlan)
	args = append(args, filterArgs...)

	preferred, preferredArgs := browseOverlayPreferredRouteCondition(opts.Systems, opts.ExcludeHidden)
	args = append(args, preferredArgs...)

	return browseOverlaySourcesCTE + values + `)
		SELECT COUNT(*)
		` + browseOverlayMergeSource + `
		WHERE ` + where + `
			AND ` + preferred + `
			AND ` + browseOverlayShadowedByDirectoryCondition(opts.ExcludeHidden), args
}

func sqlBrowseOverlayFileCount(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // internal call mirrors MediaDBI value options
) (int, error) {
	count, served, err := sqlBrowseTwoRouteFileCountFromCache(ctx, db, opts)
	if err != nil || served {
		return count, err
	}
	query, args := browseOverlayFileCountQuery(opts, browseOverlayCountTagPlan(ctx, db, opts))
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("browse overlay file count: %w", err)
	}
	return count, nil
}

// sqlBrowseTwoRouteFileCountFromCache totals a two-route merged root without
// reading either route's files.
//
// The statement below has to touch every direct file in every route, because
// each one has to be checked against the routes the merge prefers. On the #1398
// device corpus that was 7.8 s for two routes over 20,000 files, and the count
// runs on the merged root's first page, so it lands in every request.
//
// The cache already holds each route's direct-file total. What it cannot hold is
// which names the routes share, but that correction is bounded by the smaller
// route rather than by the larger:
//
//	total = |route 0| + |route 1| - |names in both| - |route 1 names shadowed by a route 0 directory|
//
// Both corrections are driven from the small side — the smaller route's files
// for the first, route 0's child directories for the second — so a big route
// paired with a small one costs a handful of lookups rather than 20,000.
//
// Only two routes: three or more needs inclusion-exclusion over every subset,
// and a system resolving to three roots is rare enough not to be worth that.
// Anything this cannot answer falls back to the statement.
func sqlBrowseTwoRouteFileCountFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // internal call mirrors MediaDBI value options
) (count int, served bool, err error) {
	sources := browseOverlaySources(opts.Overlay)
	// A letter or tag filter is a row-level predicate the cached totals know
	// nothing about.
	if len(sources) != 2 || opts.Letter != nil || len(opts.Tags) > 0 {
		return 0, false, nil
	}
	covered, err := sqlBrowseCacheCoversSystems(ctx, db, opts.Systems)
	if err != nil || !covered {
		return 0, false, err
	}
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil || !ready {
		return 0, false, err
	}

	totals := make([]int, len(sources))
	for i := range sources {
		routeOpts := opts
		routeOpts.Overlay = nil
		routeOpts.PathPrefix = sources[i].PathPrefix
		routeTotal, usable, cacheErr := sqlBrowseDirectFileCountFromCache(ctx, db, routeOpts)
		if cacheErr != nil || !usable {
			return 0, false, cacheErr
		}
		totals[i] = routeTotal
	}

	// Shared names are symmetric, so drive the scan from whichever route holds
	// fewer files and probe the other by path.
	driver, probed := 0, 1
	if totals[1] < totals[0] {
		driver, probed = 1, 0
	}
	shared, err := sqlBrowseRouteSharedNameCount(
		ctx, db, sources[driver].PathPrefix, sources[probed].PathPrefix, opts.Systems)
	if err != nil {
		return 0, false, err
	}

	shadowed := 0
	if sources[0].IncludeDirs {
		shadowed, served, err = sqlBrowseRouteShadowedNameCount(
			ctx, db, sources[0].PathPrefix, sources[1].PathPrefix, opts.Systems)
		if err != nil || !served {
			return 0, false, err
		}
	}
	return totals[0] + totals[1] - shared - shadowed, true, nil
}

// sqlBrowseRouteSharedNameCount counts the filenames both routes hold, scanning
// driverPrefix and probing probedPrefix by path.
func sqlBrowseRouteSharedNameCount(
	ctx context.Context,
	db sqlQueryable,
	driverPrefix, probedPrefix string,
	systems []systemdefs.System,
) (int, error) {
	args := []any{driverPrefix}
	query := `SELECT COUNT(*)
		FROM Media a
		INNER JOIN Systems sa ON a.SystemDBID = sa.DBID
		WHERE a.ParentDir = ? AND a.IsMissing = 0`
	systemClause, systemArgs := browseSystemFilterClause("sa.SystemID", systems)
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += `
		AND EXISTS (
			SELECT 1 FROM Media b
			INNER JOIN Systems sb ON b.SystemDBID = sb.DBID
			WHERE b.Path = ? || substr(a.Path, length(a.ParentDir) + 1)
				AND b.IsMissing = 0`
	args = append(args, probedPrefix)
	if clause, clauseArgs := browseSystemFilterClause("sb.SystemID", systems); clause != "" {
		query += ` AND ` + clause
		args = append(args, clauseArgs...)
	}
	query += `
		)`

	var count int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("browse route shared name count: %w", err)
	}
	return count, nil
}

// sqlBrowseRouteShadowedNameCount counts the files in lowerPrefix whose name the
// higher-priority route supplies as a directory, which the merge drops.
//
// The names come from the cache's child directories, which is why this is cheap:
// a route has a handful of directories and tens of thousands of files. They are
// deliberately not filtered by system, matching the statement's shadow rule,
// where any media beneath the directory makes it shadow. Names the higher route
// also holds as a file are excluded so they are not subtracted twice, once here
// and once as a shared name.
func sqlBrowseRouteShadowedNameCount(
	ctx context.Context,
	db sqlQueryable,
	higherPrefix, lowerPrefix string,
	systems []systemdefs.System,
) (count int, served bool, err error) {
	higherID, ok, err := sqlBrowseDirID(ctx, db, browseRouteCacheKey(higherPrefix))
	if err != nil || !ok {
		return 0, false, err
	}

	args := []any{higherID, lowerPrefix}
	query := `SELECT COUNT(*)
		FROM (
			SELECT DISTINCT d.Name AS name
			FROM BrowseDirCounts c
			INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
			WHERE c.ParentDirDBID = ? AND c.ChildDirDBID != c.ParentDirDBID AND d.IsVirtual = 0
		) dirs
		WHERE EXISTS (
			SELECT 1 FROM Media m
			INNER JOIN Systems s ON m.SystemDBID = s.DBID
			WHERE m.Path = ? || dirs.name AND m.IsMissing = 0`
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", systems)
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += `
		)
		AND NOT EXISTS (
			SELECT 1 FROM Media hm
			INNER JOIN Systems hs ON hm.SystemDBID = hs.DBID
			WHERE hm.Path = ? || dirs.name AND hm.IsMissing = 0`
	args = append(args, higherPrefix)
	if systemClause != "" {
		query += ` AND ` + strings.ReplaceAll(systemClause, "s.SystemID", "hs.SystemID")
		args = append(args, systemArgs...)
	}
	query += `
		)`

	if scanErr := db.QueryRowContext(ctx, query, args...).Scan(&count); scanErr != nil {
		return 0, false, fmt.Errorf("browse route shadowed name count: %w", scanErr)
	}
	return count, true, nil
}

func sqlBrowseDirectFileCountFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // internal call mirrors MediaDBI value options
) (count int, cacheUsable bool, err error) {
	covered, err := sqlBrowseCacheCoversSystems(ctx, db, opts.Systems)
	if err != nil || !covered {
		return 0, false, err
	}

	parentID, ok, err := sqlBrowseDirID(ctx, db, opts.PathPrefix)
	if err != nil || !ok {
		return 0, false, err
	}

	args := []any{parentID}
	query := `SELECT COALESCE(SUM(c.FileCount), 0)
		FROM BrowseDirCounts c
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ? AND c.ChildDirDBID = c.ParentDirDBID`
	if systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems); systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	if scanErr := db.QueryRowContext(ctx, query, args...).Scan(&count); scanErr != nil {
		return 0, true, fmt.Errorf("browse cache direct file count: %w", scanErr)
	}
	return count, true, nil
}

func sqlBrowseCacheCoversSystems(
	ctx context.Context,
	db sqlQueryable,
	systems []systemdefs.System,
) (bool, error) {
	var complete string
	err := db.QueryRowContext(ctx,
		"SELECT Value FROM DBConfig WHERE Name = ?",
		DBConfigBrowseIndexComplete,
	).Scan(&complete)
	if err != nil && err != sql.ErrNoRows {
		return false, fmt.Errorf("browse cache coverage query: %w", err)
	}
	if complete == "1" {
		return true, nil
	}
	if len(systems) == 0 {
		return false, nil
	}

	systemIDs := make([]string, len(systems))
	for i := range systems {
		systemIDs[i] = systems[i].ID
	}
	expected := len(uniqueBrowseSystemIDs(systemIDs))
	systemClause, args := browseSystemFilterClause("s.SystemID", systems)
	var covered int
	query := `SELECT COUNT(DISTINCT s.SystemID)
		FROM BrowseDirCounts c
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE ` + systemClause
	if scanErr := db.QueryRowContext(ctx, query, args...).Scan(&covered); scanErr != nil {
		return false, fmt.Errorf("browse cache system coverage query: %w", scanErr)
	}
	return covered == expected, nil
}

func sqlBrowseFileCountFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseFileCountOptions, //nolint:gocritic // internal call mirrors MediaDBI value options
) (int, error) {
	where, args := browseFilesBaseCondition(&database.BrowseFilesOptions{
		PathPrefix: opts.PathPrefix,
		Letter:     opts.Letter,
		Systems:    opts.Systems,
		Tags:       opts.Tags,
	}, browsePrefixTagPlan(ctx, db, opts.PathPrefix, opts.Systems, opts.Tags))
	query := `SELECT COUNT(*)
		FROM Media m
		INNER JOIN Systems s ON m.SystemDBID = s.DBID
		WHERE ` + where
	var count int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("browse file count: %w", err)
	}
	return count, nil
}

// sqlBrowseDirCount returns the total number of immediate child directories
// under a path prefix, routed the same way as the directory listing (cache when
// ready and the parent is present, media otherwise) so the count matches what
// the listing pages through.
func sqlBrowseDirCount(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirCountOptions,
) (int, error) {
	hidden, err := loadHiddenMedia(ctx, db, opts.ExcludeHidden)
	if err != nil {
		return 0, err
	}
	if len(browseOverlaySources(opts.Overlay)) > 0 {
		sole, single := browseOverlaySoleSource(opts.Overlay)
		if !single {
			dirs, overlayErr := sqlBrowseOverlayDirectories(ctx, db, database.BrowseDirectoriesOptions{
				Overlay:       opts.Overlay,
				Systems:       opts.Systems,
				ExcludeHidden: opts.ExcludeHidden,
			}, hidden)
			return len(dirs), overlayErr
		}
		// A route excluded from the directory listing contributes no directories
		// to count, matching the include_dirs = 1 filter the merge applies.
		if !sole.IncludeDirs {
			return 0, nil
		}
		// One route merges with nothing, so this is a plain child-directory count
		// under that prefix, and the cache can answer it without listing every
		// directory first. See browseOverlaySoleSource.
		opts.Overlay = nil
		opts.PathPrefix = sole.PathPrefix
	}

	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil {
		return 0, err
	}
	if ready {
		count, parentFound, cacheErr := sqlBrowseDirCountFromCache(ctx, db, opts)
		if cacheErr != nil {
			return count, cacheErr
		}
		if parentFound {
			emptied, emptyErr := sqlEmptiedChildDirCount(ctx, db, opts, hidden)
			if emptyErr != nil {
				return 0, emptyErr
			}
			return max(count-emptied, 0), nil
		}
	}
	count, err := sqlBrowseDirCountFromMedia(ctx, db, opts)
	if err != nil {
		return 0, err
	}
	dropped, err := sqlHiddenChildDirsInMedia(ctx, db, opts, hidden)
	if err != nil {
		return 0, err
	}
	return max(count-dropped, 0), nil
}

// sqlHiddenChildDirsInMedia counts the hidden child folders the Media
// fallback listing would show and then drop by path. Media counts no folder as
// hidden, so without this the count and the listing disagree about how many
// directories there are to page through. The hidden set is small, so this is a
// few ranged lookups rather than a listing of every sibling.
func sqlHiddenChildDirsInMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirCountOptions,
	hidden *hiddenMedia,
) (int, error) {
	names := hidden.hiddenChildDirNames(opts.PathPrefix, opts.Systems)
	if len(names) == 0 {
		return 0, nil
	}
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	dropped := 0
	for _, name := range names {
		childPrefix := opts.PathPrefix + name + "/"
		pathCondition, pathArgs := browsePathPrefixCondition("m.Path", childPrefix)
		args := append([]any{}, pathArgs...)
		query := `SELECT DISTINCT s.SystemID
			FROM ` + browseMediaSource(opts.ExcludeHidden) + ` m
			INNER JOIN Systems s ON m.SystemDBID = s.DBID
			WHERE m.IsMissing = 0 AND ` + pathCondition
		if systemClause != "" {
			query += ` AND ` + systemClause
			args = append(args, systemArgs...)
		}
		systemIDs, err := sqlQueryStrings(ctx, db, query, args...)
		if err != nil {
			return 0, fmt.Errorf("browse hidden child dir systems: %w", err)
		}
		if len(systemIDs) == 0 {
			continue
		}
		// The listing only carries row systems when it filters by system.
		var rowSystems []string
		if len(opts.Systems) > 0 {
			rowSystems = systemIDs
		}
		if hiddenDirCovers(hidden.dirs, childPrefix, rowSystems, opts.Systems) {
			dropped++
		}
	}
	return dropped, nil
}

func sqlQueryStrings(ctx context.Context, db sqlQueryable, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if scanErr := rows.Scan(&value); scanErr != nil {
			return nil, fmt.Errorf("scan: %w", scanErr)
		}
		values = append(values, value)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("rows: %w", rowsErr)
	}
	return values, nil
}

// sqlEmptiedChildDirCount reports how many immediate child directories hold
// nothing but hidden media, so the listing and its count agree on the pages a
// browse can turn. Only directories that hold hidden media can qualify, and
// that set is read from the small hidden index rather than from Media.
func sqlEmptiedChildDirCount(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirCountOptions,
	hidden *hiddenMedia,
) (int, error) {
	drops := hidden.childCounts(opts.PathPrefix, opts.Systems)
	if len(drops) == 0 {
		return 0, nil
	}
	parentID, ok, err := sqlBrowseDirID(ctx, db, opts.PathPrefix)
	if err != nil || !ok {
		return 0, err
	}
	names := make([]string, 0, len(drops))
	for name := range drops {
		names = append(names, name)
	}
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	emptied := 0
	for chunk := range slices.Chunk(names, hiddenChildDirNamesPerQuery) {
		batch, batchErr := sqlChildDirFileCounts(ctx, db, parentID, chunk, systemClause, systemArgs)
		if batchErr != nil {
			return 0, batchErr
		}
		for name, child := range batch {
			// The listing drops a folder hidden by path even when a stale count
			// still shows something left in it.
			if child.total-drops[name] <= 0 ||
				hiddenDirCovers(hidden.dirs, opts.PathPrefix+name+"/", child.systemIDs, opts.Systems) {
				emptied++
			}
		}
	}
	return emptied, nil
}

// hiddenChildDirNamesPerQuery bounds one IN list of child directory names. How
// many directories hold hidden media is user-driven, so without this a heavily
// curated library builds a single statement past SQLite's parameter cap.
const hiddenChildDirNamesPerQuery = 200

// childDirFileCount is one child directory's cached file count and the
// systems it holds, which decide whether a folder hidden by path covers it.
type childDirFileCount struct {
	systemIDs []string
	total     int
}

func sqlChildDirFileCounts(
	ctx context.Context,
	db sqlQueryable,
	parentID int64,
	names []string,
	systemClause string,
	systemArgs []any,
) (map[string]childDirFileCount, error) {
	placeholders := make([]string, len(names))
	args := make([]any, 0, len(names)+len(systemArgs)+1)
	args = append(args, parentID)
	for i, name := range names {
		placeholders[i] = "?"
		args = append(args, name)
	}
	query := `SELECT d.Name, SUM(c.FileCount), GROUP_CONCAT(DISTINCT s.SystemID)
		FROM BrowseDirCounts c
		INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ? AND c.ChildDirDBID != c.ParentDirDBID AND d.IsVirtual = 0
			AND d.Name IN (` + strings.Join(placeholders, ",") + `)`
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += ` GROUP BY d.DBID, d.Name`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse cache hidden child dir counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	counts := make(map[string]childDirFileCount, len(names))
	for rows.Next() {
		var name, systemIDs string
		var total int
		if scanErr := rows.Scan(&name, &total, &systemIDs); scanErr != nil {
			return nil, fmt.Errorf("browse cache hidden child dir scan: %w", scanErr)
		}
		counts[name] = childDirFileCount{total: total, systemIDs: splitBrowseSystemIDs(systemIDs)}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse cache hidden child dir rows: %w", rowsErr)
	}
	return counts, nil
}

func sqlBrowseDirCountFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirCountOptions,
) (count int, parentFound bool, err error) {
	parentID, ok, err := sqlBrowseDirID(ctx, db, opts.PathPrefix)
	if err != nil {
		return 0, false, err
	}
	if !ok {
		return 0, false, nil
	}

	args := []any{parentID}
	base := `FROM BrowseDirCounts c
		INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ? AND c.ChildDirDBID != c.ParentDirDBID AND d.IsVirtual = 0`
	if len(opts.Systems) == 1 {
		base += ` AND s.SystemID = ?`
		args = append(args, opts.Systems[0].ID)
		if scanErr := db.QueryRowContext(ctx, `SELECT COUNT(*) `+base, args...).Scan(&count); scanErr != nil {
			return 0, true, fmt.Errorf("browse cache single-system dir count: %w", scanErr)
		}
		return count, true, nil
	}

	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	if systemClause != "" {
		base += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	if scanErr := db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT d.DBID) `+base, args...).Scan(&count); scanErr != nil {
		return 0, true, fmt.Errorf("browse cache dir count: %w", scanErr)
	}
	return count, true, nil
}

func sqlBrowseDirCountFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseDirCountOptions,
) (int, error) {
	var (
		inner string
		args  []any
	)
	if len(opts.Systems) > 0 {
		systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
		pathCondition, pathArgs := browsePathPrefixCondition("m.Path", opts.PathPrefix)
		args = append(args, opts.PathPrefix)
		args = append(args, pathArgs...)
		args = append(args, systemArgs...)
		inner = `WITH matched AS (
				 SELECT substr(m.Path, length(?) + 1) AS Rest
				 FROM ` + browseMediaSource(opts.ExcludeHidden) + ` m
				 INNER JOIN Systems s ON m.SystemDBID = s.DBID
				 WHERE m.IsMissing = 0 AND ` + pathCondition + ` AND ` + systemClause + `
			 )
			 SELECT substr(Rest, 1, instr(Rest, '/') - 1) AS Name
			 FROM matched
			 WHERE instr(Rest, '/') > 0
			 GROUP BY Name`
	} else {
		pathCondition, pathArgs := browsePathPrefixCondition("Path", opts.PathPrefix)
		args = append(args, opts.PathPrefix)
		args = append(args, pathArgs...)
		inner = `WITH matched AS (
				 SELECT substr(Path, length(?) + 1) AS Rest
				 FROM ` + browseMediaSource(opts.ExcludeHidden) + `
				 WHERE IsMissing = 0 AND ` + pathCondition + `
			 )
			 SELECT substr(Rest, 1, instr(Rest, '/') - 1) AS Name
			 FROM matched
			 WHERE instr(Rest, '/') > 0
			 GROUP BY Name`
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+inner+`)`, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("browse dir count from media: %w", err)
	}
	return count, nil
}

const (
	browseIndexSchemeLatin = "latin"
	browseIndexSchemeNone  = "none"
)

// browseIndexFold turns an ordered (sortValue, dbid) stream into the
// first-character facet: one bucket per leading character in sort order, each
// with its count and the keyset a media.browse cursor seeks to.
//
// Both facet statements used to do this in SQL as three passes — a ROW_NUMBER
// window over the whole partition, a GROUP BY on the folded bucket, and a join
// back to recover each bucket's first row. None of that buys anything a single
// ordered read cannot: rows arrive in the order the buckets are wanted, so a
// bucket's first row is simply the first one seen with that key and its offset
// is the running position. Dropping them removes the transient b-tree the
// GROUP BY needed and the second pass over the rows. The facet measured
// 3.2-4.2s on a 7,000-file folder on MiSTer (#1460).
//
// BrowseNameFirstChar folds exactly as browseBucketKeyExpr did in SQL, and is
// already the twin the letter filter uses, so the facet and the filter still
// agree about which bucket a row belongs to.
// browseIndexBucketQuery wraps a projection of (bucket, sort_value, dbid) into
// one window pass that returns a single row per bucket: its size and its first row in
// sort order. Both window functions share one partition and one ordering, so
// SQLite computes them in the same pass, and only the ~38 bucket rows cross the
// driver. Folding the same partition in Go instead cost 43us a row on ARM,
// which is invisible on a laptop and 300ms on a 7,000-file folder.
func browseIndexBucketQuery(inner, sortValueExpr, direction string) string {
	order := sortValueExpr + " " + direction + ", dbid " + direction
	return `SELECT bucket, cnt, sort_value, dbid FROM (
			SELECT bucket, sort_value, dbid,
				COUNT(*) OVER (PARTITION BY bucket) AS cnt,
				ROW_NUMBER() OVER (PARTITION BY bucket ORDER BY ` + order + `) AS rn
			FROM (` + inner + `)
		) WHERE rn = 1
		ORDER BY ` + order
}

// browseIndexBucketSortValueExpr orders the bucket rows by the same collation
// the partition itself uses, so bucket order follows the browse order rather
// than the Latin vocabulary's own sequence.
func browseIndexBucketSortValueExpr() string {
	return "sort_value COLLATE " + browseTitleCollationName
}

// browseIndexReadBuckets turns the one-row-per-bucket result into the facet.
// Offset is the running total rather than a scanned row position, which is the
// same number without reading the partition in Go.
func browseIndexReadBuckets(
	rows *sql.Rows, sortMode string, desc bool,
) (database.BrowseIndexResult, error) {
	result := database.BrowseIndexResult{Scheme: browseIndexSchemeLatin, SortMode: sortMode}
	result.Buckets = make([]database.BrowseIndexBucket, 0, browseIndexBucketHint)

	total := 0
	for rows.Next() {
		var (
			key       string
			count     int
			sortValue string
			dbid      int64
		)
		if err := rows.Scan(&key, &count, &sortValue, &dbid); err != nil {
			return database.BrowseIndexResult{}, fmt.Errorf("browse index scan: %w", err)
		}
		// Nudge the tiebreaker so the strict keyset comparison includes this row:
		// ascending uses (>) so subtract one; descending uses (<) so add one.
		cursorID := dbid - 1
		if desc {
			cursorID = dbid + 1
		}
		result.Buckets = append(result.Buckets, database.BrowseIndexBucket{
			Key:       key,
			SortValue: sortValue,
			LastID:    cursorID,
			Count:     count,
			Offset:    total,
			AtStart:   len(result.Buckets) == 0,
		})
		total += count
	}
	if err := rows.Err(); err != nil {
		return database.BrowseIndexResult{}, fmt.Errorf("browse index rows: %w", err)
	}
	result.TotalFiles = total
	return result, nil
}

// browseIndexBucketHint is A-Z plus 0-9 plus the symbol bucket.
const browseIndexBucketHint = 38

// sqlBrowseIndex computes the first-character bucket facet for a browse scope:
// per-bucket counts plus each bucket's first-row keyset, from which a seek
// cursor is derived so a media.browse page lands on the bucket's first item.
// Buckets are returned in the active sort order (matching scroll order), not a
// hard-coded alphabet.
//
// The rail is only meaningful when rows are ordered alphabetically by SortName.
// When resolveBrowseSortMode picks a filename / rank-prefix / date-prefix
// ordering, the first-character mapping would not match the displayed order, so
// the result reports scheme "none" with no buckets.
//
// A scope that lists directories ahead of files and has no files to bucket
// gets the facet of its directories instead; see sqlBrowseDirectoryIndex.
func sqlBrowseIndex(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseIndexOptions,
) (database.BrowseIndexResult, error) {
	result, err := sqlBrowseFileIndex(ctx, db, opts)
	if err != nil || !opts.DirectoryFallback || result.TotalFiles > 0 {
		return result, err
	}
	directories, found, err := sqlBrowseDirectoryIndex(ctx, db, opts)
	if err != nil {
		return database.BrowseIndexResult{}, err
	}
	if !found {
		return result, nil
	}
	return directories, nil
}

// sqlBrowseDirectoryIndex computes the first-character facet over a scope's
// directory entries, for a folder whose games are each a folder of their own
// (most CD systems) and which therefore has no direct files to bucket. found
// is false when the scope has no directories either.
//
// It folds the same listing media.browse pages through rather than a second
// statement, so a bucket's offset is by construction the position
// media.browse returns that directory at, with the same system and hidden
// filtering, whichever of the cache or Media routes answered. Directories are
// never tag filtered and always ascend by name, whatever sort the files below
// them use, so neither Tags nor Sort is consulted.
//
// The listing comes from BrowseDirCounts on a ready cache, which holds one
// row per child directory, so this reads as many rows as the folder has
// directories and none of Media. The fold is done in Go because the listing
// has four statement shapes (cache, single-system cache, Media, overlay) and
// hidden rows are subtracted after the read; a folder of game directories is
// a few hundred to a few thousand names.
func sqlBrowseDirectoryIndex(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseIndexOptions,
) (result database.BrowseIndexResult, found bool, err error) {
	dirs, err := sqlBrowseDirectoryRows(ctx, db, database.BrowseDirectoriesOptions{
		ExcludeHidden: opts.ExcludeHidden,
		PathPrefix:    opts.PathPrefix,
		Overlay:       opts.Overlay,
		Systems:       opts.Systems,
	})
	if err != nil {
		return database.BrowseIndexResult{}, false, err
	}
	if len(dirs) == 0 {
		return database.BrowseIndexResult{}, false, nil
	}

	result = database.BrowseIndexResult{
		Scheme:      browseIndexSchemeLatin,
		Directories: true,
		TotalDirs:   len(dirs),
		Buckets:     make([]database.BrowseIndexBucket, 0, browseIndexBucketHint),
	}
	seen := make(map[string]struct{}, browseIndexBucketHint)
	for i := range dirs {
		key := browseDirectoryBucketKey(dirs[i].Name)
		if last := len(result.Buckets) - 1; last >= 0 && result.Buckets[last].Key == key {
			result.Buckets[last].Count++
			continue
		}
		if _, repeated := seen[key]; repeated {
			// The listing is not grouped by first character, so offsets could
			// not describe contiguous sections. No rail applies.
			return database.BrowseIndexResult{
				Scheme:      browseIndexSchemeNone,
				Directories: true,
				TotalDirs:   len(dirs),
			}, true, nil
		}
		seen[key] = struct{}{}
		bucket := database.BrowseIndexBucket{Key: key, Count: 1, Offset: i, AtStart: i == 0}
		if i > 0 {
			bucket.AfterDirName = dirs[i-1].Name
		}
		result.Buckets = append(result.Buckets, bucket)
	}
	return result, true, nil
}

// browseDirectoryBucketKey folds a directory name into its browse bucket. The
// directory collation orders by the name with its bracketed metadata removed,
// so the bucket is taken from that same stripped name: "[T-En]Mario" sorts,
// and is bucketed, under M.
func browseDirectoryBucketKey(name string) string {
	return BrowseNameFirstChar(stripBrowseDirectoryMetadata(name))
}

// sqlBrowseFileIndex is the facet over a scope's direct media files.
func sqlBrowseFileIndex(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseIndexOptions,
) (database.BrowseIndexResult, error) {
	if len(browseOverlaySources(opts.Overlay)) > 0 {
		return sqlBrowseOverlayIndex(ctx, db, opts)
	}

	filesOpts := &database.BrowseFilesOptions{
		PathPrefix: opts.PathPrefix,
		Sort:       opts.Sort,
		Systems:    opts.Systems,
		Tags:       opts.Tags,
	}
	sortMode := resolveBrowseSortMode(ctx, db, filesOpts)
	if browseSortExpr(sortMode) != browseTitleSortExpr() {
		total, err := sqlBrowseFileCount(ctx, db, database.BrowseFileCountOptions{
			PathPrefix: opts.PathPrefix,
			Systems:    opts.Systems,
			Tags:       opts.Tags,
		})
		if err != nil {
			return database.BrowseIndexResult{}, err
		}
		return database.BrowseIndexResult{
			Scheme:     browseIndexSchemeNone,
			SortMode:   sortMode,
			TotalFiles: total,
		}, nil
	}

	where, args := browseFilesBaseCondition(filesOpts,
		browsePrefixTagPlan(ctx, db, filesOpts.PathPrefix, filesOpts.Systems, filesOpts.Tags))
	// Only join Systems when a system filter is active; browseFilesBaseCondition
	// references s.SystemID solely for that filter, so an unfiltered facet would
	// otherwise pay one PK lookup per row for nothing.
	join := ""
	if len(opts.Systems) > 0 {
		join = " INNER JOIN Systems s ON m.SystemDBID = s.DBID"
	}
	// One pass over the partition, bucketed in SQL so only the bucket rows
	// cross the driver. idx_media_browse_sort already provides this order
	// (ParentDir and IsMissing equality, then naturally collated SortName,
	// DBID) and covers both projected columns, so the scan needs neither a sort
	// nor a table lookup.
	desc := sortMode == "name-desc"
	direction := "ASC"
	if desc {
		direction = "DESC"
	}

	// The rows are read in browse order straight off the index and bucketed
	// here. Grouping them with window functions in SQL sorted the whole
	// partition again through the Go title collation: about 300,000
	// collation calls for a 20,000-file folder, 3.9 s on a MiSTer.
	query := `SELECT ` + browseBucketKeyExpr("m.SortName") + ` AS bucket,
			m.SortName AS sort_value, m.DBID AS dbid
		FROM Media m` + join + `
		WHERE ` + where + `
		ORDER BY m.SortName COLLATE ` + browseTitleCollationName + ` ` + direction + `, m.DBID ` + direction

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return database.BrowseIndexResult{}, fmt.Errorf("browse index query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return browseIndexStreamBuckets(rows, sortMode, desc)
}

// browseIndexStreamBuckets builds the facet from a scope's rows in browse
// order: each bucket's count and its first row, with buckets in the order
// their first rows come. That is what browseIndexBucketQuery computes in
// SQL.
func browseIndexStreamBuckets(
	rows *sql.Rows, sortMode string, desc bool,
) (database.BrowseIndexResult, error) {
	type bucketRow struct {
		key       string
		sortValue string
		dbid      int64
		count     int
	}
	buckets := make([]bucketRow, 0, browseIndexBucketHint)
	index := make(map[string]int, browseIndexBucketHint)
	for rows.Next() {
		var key, sortValue string
		var dbid int64
		if err := rows.Scan(&key, &sortValue, &dbid); err != nil {
			return database.BrowseIndexResult{}, fmt.Errorf("browse index scan: %w", err)
		}
		if i, ok := index[key]; ok {
			buckets[i].count++
			continue
		}
		index[key] = len(buckets)
		buckets = append(buckets, bucketRow{key: key, sortValue: sortValue, dbid: dbid, count: 1})
	}
	if err := rows.Err(); err != nil {
		return database.BrowseIndexResult{}, fmt.Errorf("browse index rows: %w", err)
	}

	result := database.BrowseIndexResult{Scheme: browseIndexSchemeLatin, SortMode: sortMode}
	result.Buckets = make([]database.BrowseIndexBucket, 0, len(buckets))
	total := 0
	for _, b := range buckets {
		// Nudge the tiebreaker so the strict keyset comparison includes this
		// row, as browseIndexReadBuckets does.
		cursorID := b.dbid - 1
		if desc {
			cursorID = b.dbid + 1
		}
		result.Buckets = append(result.Buckets, database.BrowseIndexBucket{
			Key:       b.key,
			SortValue: b.sortValue,
			LastID:    cursorID,
			Count:     b.count,
			Offset:    total,
			AtStart:   len(result.Buckets) == 0,
		})
		total += b.count
	}
	result.TotalFiles = total
	return result, nil
}

func sqlBrowseOverlayIndex(
	ctx context.Context,
	db sqlQueryable,
	opts *database.BrowseIndexOptions,
) (database.BrowseIndexResult, error) {
	if opts.Sort == "filename-asc" || opts.Sort == "filename-desc" {
		// Through sqlBrowseFileCount, not the overlay statement directly, so the
		// total takes the same routing every other browse total does: collapsed
		// for one route, cached for two.
		total, err := sqlBrowseFileCount(ctx, db, database.BrowseFileCountOptions{
			ExcludeHidden: opts.ExcludeHidden,
			Overlay:       opts.Overlay,
			Systems:       opts.Systems,
			Tags:          opts.Tags,
		})
		if err != nil {
			return database.BrowseIndexResult{}, err
		}
		return database.BrowseIndexResult{
			Scheme:     browseIndexSchemeNone,
			SortMode:   opts.Sort,
			TotalFiles: total,
		}, nil
	}

	values, args := browseOverlaySourceValues(browseOverlaySources(opts.Overlay))
	// The merge is the same two predicates the other overlay statements use, so
	// a one-route overlay pays nothing for it and no route's files are sorted
	// just to rank them. The system filter has to sit in this WHERE: it used to
	// ride in the ranked CTE, which no longer exists.
	where, filterArgs := browseFilesFilterCondition(&database.BrowseFilesOptions{
		Systems: opts.Systems,
		Tags:    opts.Tags,
	}, false, browseOverlayRoutesTagPlan(ctx, db, opts.Overlay, opts.Systems, opts.Tags))
	args = append(args, filterArgs...)
	preferred, preferredArgs := browseOverlayPreferredRouteCondition(opts.Systems, opts.ExcludeHidden)
	args = append(args, preferredArgs...)

	desc := opts.Sort == "name-desc"
	direction := "ASC"
	if desc {
		direction = "DESC"
	}
	// One pass over the merged routes, bucketed in SQL. The merge still has to
	// sort, because no single index spans several routes, but the GROUP BY
	// b-tree and the join back to recover each bucket's first row are gone, and
	// only the bucket rows cross the driver instead of every file.
	inner := `SELECT ` + browseBucketKeyExpr("m.SortName") + ` AS bucket,
			m.SortName AS sort_value, m.DBID AS dbid
		` + browseOverlayMergeSource + `
		WHERE ` + where + `
			AND ` + preferred + `
			AND ` + browseOverlayShadowedByDirectoryCondition(opts.ExcludeHidden)
	query := browseOverlaySourcesCTE + values + `)
		` + browseIndexBucketQuery(inner, browseIndexBucketSortValueExpr(), direction)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return database.BrowseIndexResult{}, fmt.Errorf("browse overlay index query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return browseIndexReadBuckets(rows, opts.Sort, desc)
}

func sqlBrowseVirtualSchemes(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseVirtualSchemesOptions,
) ([]database.BrowseVirtualScheme, error) {
	hidden, err := loadHiddenMedia(ctx, db, opts.ExcludeHidden)
	if err != nil {
		return nil, err
	}
	schemes, err := sqlBrowseVisibleVirtualSchemes(ctx, db, opts)
	if err != nil {
		return nil, err
	}
	return applyHiddenToVirtualSchemes(schemes, hidden, opts.Systems), nil
}

func sqlBrowseVisibleVirtualSchemes(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseVirtualSchemesOptions,
) ([]database.BrowseVirtualScheme, error) {
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil {
		return nil, err
	}
	if ready {
		return sqlBrowseVirtualSchemesFromCache(ctx, db, opts)
	}
	if len(opts.Systems) > 0 {
		return sqlBrowseVirtualSchemesForSystemsFromMedia(ctx, db, opts)
	}
	return sqlBrowseVirtualSchemesFromMedia(ctx, db)
}

func sqlBrowseVirtualSchemesFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseVirtualSchemesOptions,
) ([]database.BrowseVirtualScheme, error) {
	// Virtual scheme dirs hang off the filesystem root, which BrowseDirs stores
	// as "/". Looking up "" instead found nothing, so a ready cache silently
	// dropped every virtual root from the pathless browse listing.
	rootID, ok, err := sqlBrowseDirID(ctx, db, "/")
	if err != nil || !ok {
		return nil, err
	}
	args := []any{rootID}
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	query := `SELECT d.Path, SUM(c.FileCount), GROUP_CONCAT(DISTINCT s.SystemID)
		FROM BrowseDirCounts c
		INNER JOIN BrowseDirs d ON c.ChildDirDBID = d.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE c.ParentDirDBID = ? AND d.IsVirtual = 1`
	if systemClause != "" {
		query += ` AND ` + systemClause
		args = append(args, systemArgs...)
	}
	query += ` GROUP BY d.DBID, d.Path ORDER BY d.Path ASC`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse cache virtual schemes query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseVirtualScheme
	for rows.Next() {
		var r database.BrowseVirtualScheme
		var systemIDs string
		if scanErr := rows.Scan(&r.Scheme, &r.FileCount, &systemIDs); scanErr != nil {
			return nil, fmt.Errorf("browse cache virtual schemes scan: %w", scanErr)
		}
		r.SystemIDs = splitBrowseSystemIDs(systemIDs)
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse cache virtual schemes rows: %w", rowsErr)
	}
	return results, nil
}

func sqlBrowseVirtualSchemesFromMedia(
	ctx context.Context, db sqlQueryable,
) ([]database.BrowseVirtualScheme, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT substr(Path, 1, instr(Path, '://') + 2) AS Scheme,
			COUNT(*) AS FileCount
		 FROM Media
		 WHERE IsMissing = 0 AND instr(Path, '://') > 0
		 GROUP BY Scheme
		 ORDER BY Scheme ASC`)
	if err != nil {
		return nil, fmt.Errorf("browse virtual schemes media query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseVirtualScheme
	for rows.Next() {
		var r database.BrowseVirtualScheme
		if scanErr := rows.Scan(&r.Scheme, &r.FileCount); scanErr != nil {
			return nil, fmt.Errorf("browse virtual schemes media scan: %w", scanErr)
		}
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse virtual schemes media rows: %w", rowsErr)
	}
	return results, nil
}

func sqlBrowseVirtualSchemesForSystemsFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseVirtualSchemesOptions,
) ([]database.BrowseVirtualScheme, error) {
	systemClause, args := browseSystemFilterClause("s.SystemID", opts.Systems)
	rows, err := db.QueryContext(ctx,
		`SELECT substr(m.Path, 1, instr(m.Path, '://') + 2) AS Scheme,
			COUNT(*) AS FileCount,
			GROUP_CONCAT(DISTINCT s.SystemID)
		 FROM Media m
		 INNER JOIN Systems s ON m.SystemDBID = s.DBID
		 WHERE m.IsMissing = 0 AND instr(m.Path, '://') > 0 AND `+systemClause+`
		 GROUP BY Scheme
		 ORDER BY Scheme ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("browse virtual schemes by system media query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []database.BrowseVirtualScheme
	for rows.Next() {
		var r database.BrowseVirtualScheme
		var systemIDs string
		if scanErr := rows.Scan(&r.Scheme, &r.FileCount, &systemIDs); scanErr != nil {
			return nil, fmt.Errorf("browse virtual schemes by system media scan: %w", scanErr)
		}
		r.SystemIDs = splitBrowseSystemIDs(systemIDs)
		results = append(results, r)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("browse virtual schemes by system media rows: %w", rowsErr)
	}
	return results, nil
}

func browseRouteCacheKey(route string) string {
	if strings.Contains(route, "://") || route == "" || strings.HasSuffix(route, "/") {
		return route
	}
	return route + "/"
}

func sqlBrowseRouteCounts(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseRouteCountsOptions,
) (map[string]database.BrowseRouteCount, error) {
	if len(opts.Routes) == 0 || len(opts.Systems) == 0 {
		return make(map[string]database.BrowseRouteCount), nil
	}
	hidden, err := loadHiddenMedia(ctx, db, opts.ExcludeHidden)
	if err != nil {
		return nil, err
	}
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil {
		return nil, err
	}
	var counts map[string]database.BrowseRouteCount
	if ready {
		counts, err = sqlBrowseRouteCountsFromCache(ctx, db, opts)
	} else {
		counts, err = sqlBrowseRouteCountsFromMedia(ctx, db, opts)
	}
	if err != nil {
		return nil, err
	}
	if !opts.ExcludeHidden {
		dirs, dirsErr := loadHiddenDirs(ctx, db)
		if dirsErr != nil {
			return nil, dirsErr
		}
		for route, count := range counts {
			if hiddenDirCovers(dirs, browseRouteCacheKey(route), count.SystemIDs, opts.Systems) {
				count.Hidden = true
				counts[route] = count
			}
		}
	}
	return applyHiddenToRouteCounts(counts, hidden, opts.Systems), nil
}

func sqlBrowseRouteCountsFromCache(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseRouteCountsOptions,
) (map[string]database.BrowseRouteCount, error) {
	counts := make(map[string]database.BrowseRouteCount, len(opts.Routes))
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	for _, route := range opts.Routes {
		dirID, ok, err := sqlBrowseDirID(ctx, db, browseRouteCacheKey(route))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		args := append([]any{dirID}, systemArgs...)
		var count int
		var systemIDs sql.NullString
		query := `SELECT COALESCE(SUM(c.FileCount), 0), GROUP_CONCAT(DISTINCT s.SystemID)
			 FROM BrowseDirCounts c
			 INNER JOIN Systems s ON c.SystemDBID = s.DBID
			 WHERE c.ChildDirDBID = ?`
		// v3 self rows are direct-file counts and would double-count a route's
		// parent→child subtree total. Root's historical self row is the global
		// filesystem total and remains authoritative for the root route.
		if browseRouteCacheKey(route) != "/" {
			query += ` AND c.ParentDirDBID != c.ChildDirDBID`
		}
		query += ` AND ` + systemClause
		err = db.QueryRowContext(ctx, query, args...).Scan(&count, &systemIDs)
		if err != nil {
			return nil, fmt.Errorf("browse cache route counts query: %w", err)
		}
		if count == 0 {
			continue
		}
		counts[route] = database.BrowseRouteCount{
			Path:      route,
			FileCount: count,
			SystemIDs: splitBrowseSystemIDs(systemIDs.String),
		}
	}
	return counts, nil
}

func sqlBrowseRouteCountsFromMedia(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseRouteCountsOptions,
) (map[string]database.BrowseRouteCount, error) {
	counts := make(map[string]database.BrowseRouteCount, len(opts.Routes))
	if len(opts.Routes) == 0 || len(opts.Systems) == 0 {
		return counts, nil
	}
	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	// The presence probe depends only on the system filter, so reuse its
	// outcome across every route count that times out during this call.
	var (
		probeAttempted bool
		probeHasMedia  bool
		probeErr       error
	)
	for _, route := range opts.Routes {
		prefix := browseRouteCacheKey(route)
		args := append([]any{prefix}, systemArgs...)

		routeCtx, cancel := context.WithTimeout(ctx, browseRouteCountSubTimeout)
		var count int
		var systemIDs sql.NullString
		err := db.QueryRowContext(routeCtx,
			`SELECT COUNT(*), GROUP_CONCAT(DISTINCT s.SystemID)
			 FROM Media m
			 INNER JOIN Systems s ON m.SystemDBID = s.DBID
			 WHERE m.IsMissing = 0 AND m.Path LIKE ? || '%' AND `+systemClause,
			args...,
		).Scan(&count, &systemIDs)
		// The driver may surface an expired sub-timeout as its own "interrupted"
		// error rather than the context error, so remember the deadline state
		// itself (before cancel() overwrites it) as the authoritative signal.
		timedOut := errors.Is(routeCtx.Err(), context.DeadlineExceeded)
		cancel()

		if err == nil {
			if count == 0 {
				continue
			}
			counts[route] = database.BrowseRouteCount{
				Path:      route,
				FileCount: count,
				SystemIDs: splitBrowseSystemIDs(systemIDs.String),
			}
			continue
		}

		// The caller's context (the whole request) is done: stop, don't degrade.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("browse route counts media scan: %w", ctxErr)
		}
		// A real error (not our sub-timeout) should surface.
		if !timedOut && !errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("browse route counts media scan: %w", err)
		}

		// The exact COUNT timed out for this route. Degrade, don't die: probe
		// cheaply whether the filtered systems have any media. Candidate routes
		// come from those systems' configured and indexed roots, so a positive
		// result keeps the route browsable without another path-prefix scan. If
		// the probe finds nothing (or itself times out), drop the route and keep
		// browsing the rest.
		if !probeAttempted {
			probeHasMedia, probeErr = sqlBrowseRouteHasMedia(ctx, db, systemClause, systemArgs)
			probeAttempted = true
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("browse route counts media scan: %w", ctxErr)
		}
		if probeErr != nil {
			log.Warn().Err(probeErr).Str("route", route).
				Msg("browse route count timed out and presence probe failed; skipping route")
			continue
		}
		if !probeHasMedia {
			continue
		}
		log.Warn().Str("route", route).
			Msg("browse route count timed out; serving route with unknown file count")
		degraded := database.BrowseRouteCount{
			Path:         route,
			CountUnknown: true,
		}
		// The timed-out query was what resolved the route's system membership.
		// With a single-system filter the membership is still exact — the probe
		// only matched media for that system — so keep the API's systemId intact.
		// With multiple filter systems the subset is unknowable here; leave it
		// empty rather than claiming systems the route may not contain.
		if len(opts.Systems) == 1 {
			degraded.SystemIDs = []string{opts.Systems[0].ID}
		}
		counts[route] = degraded
	}
	return counts, nil
}

// sqlBrowseRouteHasMedia is the cheap presence probe used when an exact route
// COUNT(*) exceeds its sub-timeout. Candidate routes are already scoped to the
// requested systems, so this probes those systems through Media.SystemDBID and
// avoids the case-insensitive path LIKE scan that caused the exact count to time
// out. It has its own short sub-timeout so a slow database still cannot block the
// whole browse.
func sqlBrowseRouteHasMedia(
	ctx context.Context,
	db sqlQueryable,
	systemClause string,
	systemArgs []any,
) (bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, browseRouteProbeSubTimeout)
	defer cancel()

	var one int
	err := db.QueryRowContext(probeCtx,
		`SELECT 1
		 FROM Media m
		 INNER JOIN Systems s ON m.SystemDBID = s.DBID
		 WHERE m.IsMissing = 0 AND `+systemClause+`
		 LIMIT 1`,
		systemArgs...,
	).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		// A probe sub-timeout is not a hard failure: report "unknown" as absent
		// so the caller drops just this route instead of failing the browse. The
		// driver may report the expired sub-timeout as its own "interrupted"
		// error, so check the probe context's deadline too, not just the error.
		timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded) ||
			errors.Is(err, context.DeadlineExceeded)
		if ctx.Err() == nil && timedOut {
			return false, nil
		}
		return false, fmt.Errorf("browse route presence probe: %w", err)
	}
	return true, nil
}

// sqlBrowseSystemRootCandidates resolves a list of filesystem roots
// against the BrowseDirCounts cache in two queries, regardless of how many
// roots the platform has.
//
// HasMedia[root] is true when the root has any media in its subtree (direct
// files or any descendant subdir) for the requested systems; Children[root]
// holds the immediate subdir names that themselves contain media. Roots
// absent from the cache (not indexed at all) are absent from both maps;
// callers should treat them as "no media" rather than "cache miss". The
// cacheReady return reflects only whether the BrowseDirs/BrowseDirCounts
// tables are populated.
func sqlBrowseSystemRootCandidates(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseSystemRootCandidatesOptions,
) (database.BrowseSystemRootCandidates, bool, error) {
	result := database.BrowseSystemRootCandidates{
		Children: make(map[string][]string),
		HasMedia: make(map[string]bool),
	}
	if len(opts.Roots) == 0 || len(opts.Systems) == 0 {
		return result, true, nil
	}
	hidden, err := loadHiddenMedia(ctx, db, opts.ExcludeHidden)
	if err != nil {
		return result, false, err
	}
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil {
		return result, false, err
	}
	if !ready {
		return result, false, nil
	}

	// Map cache-key path → original input root: BrowseDirs stores paths in
	// trailing-slash form, so we look up by that key but return results keyed
	// by the caller's input form. Callers should pre-normalize their roots
	// (e.g. via filepath.Clean): when two distinct input strings collide on
	// browseRouteCacheKey (such as "/media/fat" and "/media/fat/"), only the
	// first form is retained in the result map and the second is dropped.
	rootByKey := make(map[string]string, len(opts.Roots))
	rootKeyPlaceholders := make([]string, 0, len(opts.Roots))
	rootKeyArgs := make([]any, 0, len(opts.Roots))
	for _, root := range opts.Roots {
		key := browseRouteCacheKey(root)
		if _, dup := rootByKey[key]; dup {
			continue
		}
		rootByKey[key] = root
		rootKeyPlaceholders = append(rootKeyPlaceholders, "?")
		rootKeyArgs = append(rootKeyArgs, key)
	}
	rootIN := strings.Join(rootKeyPlaceholders, ",")

	systemClause, systemArgs := browseSystemFilterClause("s.SystemID", opts.Systems)
	systemWhere := ""
	if systemClause != "" {
		systemWhere = ` AND ` + systemClause
	}

	if err := loadBrowseSystemRootHasMedia(
		ctx, db, rootIN, rootKeyArgs, systemWhere, systemArgs, rootByKey, &result,
	); err != nil {
		return result, true, err
	}
	if err := loadBrowseSystemRootChildren(
		ctx, db, rootIN, rootKeyArgs, systemWhere, systemArgs, rootByKey, &result,
	); err != nil {
		return result, true, err
	}
	if err := applyHiddenToRootCandidates(ctx, db, opts, hidden, &result); err != nil {
		return result, true, err
	}
	for root := range result.Children {
		sort.Strings(result.Children[root])
	}
	return result, true, nil
}

// applyHiddenToRootCandidates drops roots and child directories whose media is
// entirely hidden. Only subtrees that actually hold hidden media are looked
// at, and each is answered from the browse cache: what the cache counts under
// the subtree less what is hidden there. A subtree the cache has no count for
// is probed row by row instead, which stops at the first visible row.
func applyHiddenToRootCandidates(
	ctx context.Context,
	db sqlQueryable,
	opts database.BrowseSystemRootCandidatesOptions,
	hidden *hiddenMedia,
	result *database.BrowseSystemRootCandidates,
) error {
	if hidden.empty() {
		return nil
	}
	hiddenUnder := make(map[string]int)
	var prefixes []string
	consider := func(prefix string) {
		if _, seen := hiddenUnder[prefix]; seen {
			return
		}
		count := hidden.countUnder(prefix, opts.Systems)
		hiddenUnder[prefix] = count
		if count > 0 {
			prefixes = append(prefixes, prefix)
		}
	}
	for root := range result.HasMedia {
		consider(browseRouteCacheKey(root))
	}
	for root, children := range result.Children {
		key := browseRouteCacheKey(root)
		for _, name := range children {
			consider(key + name + "/")
		}
	}
	cached, err := sqlBrowseRouteCountsFromCache(ctx, db, database.BrowseRouteCountsOptions{
		Routes: prefixes, Systems: opts.Systems,
	})
	if err != nil {
		return err
	}
	visible := func(prefix string) (bool, error) {
		if hiddenUnder[prefix] == 0 {
			return true, nil
		}
		if count, ok := cached[prefix]; ok {
			return count.FileCount > hiddenUnder[prefix], nil
		}
		return sqlAnyVisibleMedia(ctx, db, prefix, opts.Systems, hidden)
	}

	for root := range result.HasMedia {
		shown, visibleErr := visible(browseRouteCacheKey(root))
		if visibleErr != nil {
			return visibleErr
		}
		if !shown {
			delete(result.HasMedia, root)
		}
	}
	for root, children := range result.Children {
		key := browseRouteCacheKey(root)
		kept := children[:0]
		for _, name := range children {
			shown, visibleErr := visible(key + name + "/")
			if visibleErr != nil {
				return visibleErr
			}
			if shown {
				kept = append(kept, name)
			}
		}
		result.Children[root] = kept
	}
	return nil
}

// loadBrowseSystemRootHasMedia populates HasMedia[root] for any roots whose
// subtree contains media for the requested systems. For any indexed media
// file, every ancestor dir (including the root itself when it's an ancestor)
// is recorded as a CHILD in some (ancestor_parent, ancestor) pair, so a row
// with cd.Path = root means the root's subtree has media. The "/" root
// self-loop also matches.
func loadBrowseSystemRootHasMedia(
	ctx context.Context,
	db sqlQueryable,
	rootIN string,
	rootKeyArgs []any,
	systemWhere string,
	systemArgs []any,
	rootByKey map[string]string,
	result *database.BrowseSystemRootCandidates,
) error {
	args := make([]any, 0, len(rootKeyArgs)+len(systemArgs))
	args = append(args, rootKeyArgs...)
	args = append(args, systemArgs...)
	query := `SELECT DISTINCT cd.Path
		FROM BrowseDirs cd
		INNER JOIN BrowseDirCounts c ON c.ChildDirDBID = cd.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE cd.Path IN (` + rootIN + `)` + systemWhere
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("browse cache root has-media query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if scanErr := rows.Scan(&key); scanErr != nil {
			return fmt.Errorf("browse cache root has-media scan: %w", scanErr)
		}
		if root, ok := rootByKey[key]; ok {
			result.HasMedia[root] = true
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return fmt.Errorf("browse cache root has-media rows: %w", rowsErr)
	}
	return nil
}

// loadBrowseSystemRootChildren populates Children[root] with immediate
// non-virtual subdir names that themselves contain media for the requested
// systems. Excludes the "/" self-loop.
func loadBrowseSystemRootChildren(
	ctx context.Context,
	db sqlQueryable,
	rootIN string,
	rootKeyArgs []any,
	systemWhere string,
	systemArgs []any,
	rootByKey map[string]string,
	result *database.BrowseSystemRootCandidates,
) error {
	args := make([]any, 0, len(rootKeyArgs)+len(systemArgs))
	args = append(args, rootKeyArgs...)
	args = append(args, systemArgs...)
	query := `SELECT DISTINCT pd.Path, cd.Name
		FROM BrowseDirs pd
		INNER JOIN BrowseDirCounts c ON c.ParentDirDBID = pd.DBID
		INNER JOIN BrowseDirs cd ON c.ChildDirDBID = cd.DBID
		INNER JOIN Systems s ON c.SystemDBID = s.DBID
		WHERE pd.Path IN (` + rootIN + `)
			AND cd.IsVirtual = 0
			AND c.ChildDirDBID != c.ParentDirDBID` + systemWhere
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("browse cache root children query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var parentKey, name string
		if scanErr := rows.Scan(&parentKey, &name); scanErr != nil {
			return fmt.Errorf("browse cache root children scan: %w", scanErr)
		}
		root, ok := rootByKey[parentKey]
		if !ok || name == "" {
			continue
		}
		result.HasMedia[root] = true
		result.Children[root] = append(result.Children[root], name)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return fmt.Errorf("browse cache root children rows: %w", rowsErr)
	}
	return nil
}

func sqlBrowseRootCounts(
	ctx context.Context, db sqlQueryable, rootDirs []string, excludeHidden bool,
) (map[string]*int, error) {
	hidden, err := loadHiddenMedia(ctx, db, excludeHidden)
	if err != nil {
		return nil, err
	}
	counts, err := sqlBrowseRootCountsFromCache(ctx, db, rootDirs)
	if err != nil {
		return nil, err
	}
	if hidden.empty() {
		return counts, nil
	}
	for _, root := range rootDirs {
		if counts[root] == nil {
			continue
		}
		// Hidden rows carry Media.Path, which is the cleaned forward-slash
		// form; a root arrives as the platform reports it, which on Windows
		// has backslashes and would match nothing.
		prefix := browseRouteCacheKey(browseCacheNormalizePath(root))
		visible := max(*counts[root]-hidden.countUnder(prefix, nil), 0)
		counts[root] = &visible
	}
	return counts, nil
}

// A nil count means the cache cannot answer for that root yet; callers show the
// root without a count rather than treating it as empty.
func sqlBrowseRootCountsFromCache(
	ctx context.Context, db sqlQueryable, rootDirs []string,
) (map[string]*int, error) {
	counts := make(map[string]*int, len(rootDirs))
	for _, root := range rootDirs {
		counts[root] = nil
	}
	if len(rootDirs) == 0 {
		return counts, nil
	}
	ready, err := sqlBrowseCacheReady(ctx, db)
	if err != nil {
		return nil, err
	}
	if !ready {
		return counts, nil
	}
	for _, root := range rootDirs {
		count := 0
		counts[root] = &count
		// The platform reports roots in native form; the cache keys them
		// cleaned with forward slashes.
		key := browseRouteCacheKey(browseCacheNormalizePath(root))
		dirID, ok, lookupErr := sqlBrowseDirID(ctx, db, key)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if !ok {
			continue
		}
		var dbCount int
		query := `SELECT COALESCE(SUM(FileCount), 0) FROM BrowseDirCounts WHERE ChildDirDBID = ?`
		if key != "/" {
			query += ` AND ParentDirDBID != ChildDirDBID`
		}
		if scanErr := db.QueryRowContext(ctx, query, dirID).Scan(&dbCount); scanErr != nil {
			return nil, fmt.Errorf("browse cache root counts query: %w", scanErr)
		}
		c := dbCount
		counts[root] = &c
	}
	return counts, nil
}

func uniqueBrowseSystemIDs(systemIDs []string) []string {
	if len(systemIDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(systemIDs))
	unique := make([]string, 0, len(systemIDs))
	for _, systemID := range systemIDs {
		if _, ok := seen[systemID]; ok {
			continue
		}
		seen[systemID] = struct{}{}
		unique = append(unique, systemID)
	}
	sort.Strings(unique)
	return unique
}

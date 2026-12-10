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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	dbtags "github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/rs/zerolog/log"
)

const (
	largeCandidateScanFloor = 10_000
	maxScopedStreamSystems  = 4
	tagPreflightMaxResults  = 25
	// tagRefsPerQuery bounds one tag batch so its media and title ID lists
	// together stay under the SQLite parameter limit.
	tagRefsPerQuery = sqliteMaxParams / 2
)

var errSearchCandidateSetTooSparse = errors.New("large media search candidate set is too sparse to stream")

// fetchAndAttachTags fetches tags for a slice of search results and attaches them to the results.
// This helper consolidates duplicated tag-fetching logic across multiple search functions.
// Combines file-level (MediaTags) and title-level (MediaTitleTags) tags via UNION ALL
// (cheaper than UNION because it skips SQLite's sort/dedup pass) and dedupes in Go.
// Modifies results in-place.
func fetchAndAttachTags(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	if len(results) == 0 {
		return nil
	}
	if allResultsHaveTitleIDs(results) {
		return fetchAndAttachTagsByResultIDs(ctx, db, results)
	}

	mediaIDs := make([]int64, len(results))
	for i := range results {
		mediaIDs[i] = results[i].MediaID
	}

	// Two indexed queries combined with UNION ALL beat a single OR JOIN
	// (which SQLite can't optimise). Dedup happens in Go below.
	placeholders := prepareVariadic("?", ",", len(mediaIDs))
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	tagsQuery := `
		SELECT
			Media.DBID as MediaDBID,
			Tags.Tag,
			Tags.DisplayName,
			TagTypes.Type
		FROM Media
		JOIN MediaTags ON MediaTags.MediaDBID = Media.DBID
		JOIN Tags ON Tags.DBID = MediaTags.TagDBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE Media.DBID IN (` + placeholders + `)

		UNION ALL

		SELECT
			Media.DBID as MediaDBID,
			Tags.Tag,
			Tags.DisplayName,
			TagTypes.Type
		FROM Media
		JOIN MediaTitleTags ON MediaTitleTags.MediaTitleDBID = Media.MediaTitleDBID
		JOIN Tags ON Tags.DBID = MediaTitleTags.TagDBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE Media.DBID IN (` + placeholders + `)`

	// Each UNION ALL leg needs its own copy of the media ID list.
	tagsArgs := make([]any, 0, len(mediaIDs)*2)
	for _, id := range mediaIDs {
		tagsArgs = append(tagsArgs, id)
	}
	for _, id := range mediaIDs {
		tagsArgs = append(tagsArgs, id)
	}

	unionStarted := time.Now()
	tagsStmt, err := db.PrepareContext(ctx, tagsQuery)
	if err != nil {
		return fmt.Errorf("failed to prepare tags query: %w", err)
	}
	defer func() {
		if closeErr := tagsStmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tags statement")
		}
	}()

	tagsRows, err := tagsStmt.QueryContext(ctx, tagsArgs...)
	if err != nil {
		return fmt.Errorf("failed to execute tags query: %w", err)
	}
	defer func() {
		if closeErr := tagsRows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tags rows")
		}
	}()

	// Build per-mediaID tag lists. The same (Tag, Type) tuple can appear in
	// both UNION ALL legs (file-level and title-level), so dedupe with a set.
	tagsMap := make(map[int64][]database.TagInfo)
	seen := make(map[int64]map[tagKey]int)
	for tagsRows.Next() {
		tagRow, scanErr := scanMediaTagRow(tagsRows)
		if scanErr != nil {
			return fmt.Errorf("failed to scan tags result: %w", scanErr)
		}
		appendTagInfo(tagsMap, seen, tagRow.mediaID, tagRow.tag, tagRow.tagType, tagRow.label)
	}
	if err = tagsRows.Err(); err != nil {
		return fmt.Errorf("tags rows iteration error: %w", err)
	}

	finishAttachTags(results, tagsMap)
	logFetchAndAttachTagsTiming(results, len(tagsMap), unionStarted)
	return nil
}

func allResultsHaveTitleIDs(results []database.SearchResultWithCursor) bool {
	for i := range results {
		if results[i].MediaTitleID == 0 {
			return false
		}
	}
	return true
}

func fetchAndAttachTagsByResultIDs(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	tagIDs := collectResultTagIDs(results)
	unionStarted := time.Now()
	var preflightDuration time.Duration
	if len(results) <= tagPreflightMaxResults {
		preflightStarted := time.Now()
		hasTags, err := resultIDsHaveTags(ctx, db, tagIDs.mediaIDs, tagIDs.titleIDs)
		preflightDuration = time.Since(preflightStarted)
		if err != nil {
			return err
		}
		if !hasTags {
			finishAttachTags(results, nil)
			attachZapScriptTagsFromFetchedTags(results, nil)
			log.Debug().
				Int("rows", len(results)).
				Dur("preflightDuration", preflightDuration).
				Dur("duration", time.Since(unionStarted)).
				Msg("fetch and attach tags by result IDs timing")
			logFetchAndAttachTagsTiming(results, 0, unionStarted)
			return nil
		}
	}

	tagQueryStarted := time.Now()
	fetched, err := fetchTagsBySourceIDs(ctx, db, tagIDs)
	if err != nil {
		return err
	}

	finishAttachTags(results, fetched.tagsMap)
	attachZapScriptTagsFromFetchedTags(results, fetched.mediaTagKeys)
	log.Debug().
		Int("rows", len(results)).
		Int("tagPairs", len(fetched.tagsMap)).
		Dur("preflightDuration", preflightDuration).
		Dur("tagQueryDuration", time.Since(tagQueryStarted)).
		Dur("duration", time.Since(unionStarted)).
		Msg("fetch and attach tags by result IDs timing")
	logFetchAndAttachTagsTiming(results, len(fetched.tagsMap), unionStarted)
	return nil
}

// sourceTags is the result of one tag batch: tagsMap holds the merged
// file-level and title-level tags per media DBID (unsorted, deduplicated by
// type and tag), and mediaTagKeys records which of those pairs came from the
// file-level MediaTags table.
type sourceTags struct {
	tagsMap      map[int64][]database.TagInfo
	mediaTagKeys map[int64]map[tagKey]struct{}
}

// fetchTagsBySourceIDs runs the media-ID plus title-ID tag query for one
// batch and fans title-level tags out to every media row sharing the title.
func fetchTagsBySourceIDs(ctx context.Context, db sqlQueryable, tagIDs resultTagIDs) (sourceTags, error) {
	return fetchTagsBySourceIDsOfTypes(ctx, db, tagIDs, nil)
}

// fetchTagsBySourceIDsOfTypes is fetchTagsBySourceIDs reading only the given
// tag types, or every type when types is empty.
func fetchTagsBySourceIDsOfTypes(
	ctx context.Context, db sqlQueryable, tagIDs resultTagIDs, types []string,
) (sourceTags, error) {
	mediaPlaceholders := prepareVariadic("?", ",", len(tagIDs.mediaIDs))
	titlePlaceholders := prepareVariadic("?", ",", len(tagIDs.titleIDs))
	typeCondition := ""
	if len(types) > 0 {
		typeCondition = " AND TagTypes.Type IN (" + prepareVariadic("?", ",", len(types)) + ")"
	}
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	tagsQuery := `
		SELECT
			0 as SourceKind,
			MediaTags.MediaDBID as SourceDBID,
			Tags.Tag,
			Tags.DisplayName,
			TagTypes.Type
		FROM MediaTags
		JOIN Tags ON Tags.DBID = MediaTags.TagDBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTags.MediaDBID IN (` + mediaPlaceholders + `)` + typeCondition + `

		UNION ALL

		SELECT
			1 as SourceKind,
			MediaTitleTags.MediaTitleDBID as SourceDBID,
			Tags.Tag,
			Tags.DisplayName,
			TagTypes.Type
		FROM MediaTitleTags
		JOIN Tags ON Tags.DBID = MediaTitleTags.TagDBID
		JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE MediaTitleTags.MediaTitleDBID IN (` + titlePlaceholders + `)` + typeCondition

	tagsArgs := make([]any, 0, len(tagIDs.mediaIDs)+len(tagIDs.titleIDs)+2*len(types))
	for _, id := range tagIDs.mediaIDs {
		tagsArgs = append(tagsArgs, id)
	}
	for _, t := range types {
		tagsArgs = append(tagsArgs, t)
	}
	for _, id := range tagIDs.titleIDs {
		tagsArgs = append(tagsArgs, id)
	}
	for _, t := range types {
		tagsArgs = append(tagsArgs, t)
	}

	tagsStmt, err := db.PrepareContext(ctx, tagsQuery)
	if err != nil {
		return sourceTags{}, fmt.Errorf("failed to prepare tags query: %w", err)
	}
	defer func() {
		if closeErr := tagsStmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tags statement")
		}
	}()

	tagsRows, err := tagsStmt.QueryContext(ctx, tagsArgs...)
	if err != nil {
		return sourceTags{}, fmt.Errorf("failed to execute tags query: %w", err)
	}
	defer func() {
		if closeErr := tagsRows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close tags rows")
		}
	}()

	fetched := sourceTags{
		tagsMap:      make(map[int64][]database.TagInfo),
		mediaTagKeys: make(map[int64]map[tagKey]struct{}),
	}
	seen := make(map[int64]map[tagKey]int)
	for tagsRows.Next() {
		tagRow, scanErr := scanSourceTagRow(tagsRows)
		if scanErr != nil {
			return sourceTags{}, fmt.Errorf("failed to scan tags result: %w", scanErr)
		}

		mediaIDsForTag := []int64{tagRow.sourceID}
		if tagRow.sourceKind == 1 {
			mediaIDsForTag = tagIDs.titleToMediaIDs[tagRow.sourceID]
		} else {
			keys := fetched.mediaTagKeys[tagRow.sourceID]
			if keys == nil {
				keys = make(map[tagKey]struct{})
				fetched.mediaTagKeys[tagRow.sourceID] = keys
			}
			keys[tagKey{typ: tagRow.tagType, tag: dbtags.UnpadTagValue(tagRow.tag)}] = struct{}{}
		}
		for _, mediaID := range mediaIDsForTag {
			appendTagInfo(fetched.tagsMap, seen, mediaID, tagRow.tag, tagRow.tagType, tagRow.label)
		}
	}
	if err = tagsRows.Err(); err != nil {
		return sourceTags{}, fmt.Errorf("tags rows iteration error: %w", err)
	}
	return fetched, nil
}

// fetchTagsByRefs returns the merged file-level and title-level tags for each
// referenced media row, keyed by MediaDBID, through the same query path search
// results use. Refs are deduplicated by MediaDBID and queried in chunks that
// stay under the SQLite parameter limit. Untagged media have no map entry.
func fetchTagsByRefs(
	ctx context.Context, db sqlQueryable, refs []database.MediaRef,
) (map[int64][]database.TagInfo, error) {
	unique := make([]database.MediaRef, 0, len(refs))
	seen := make(map[int64]struct{}, len(refs))
	for _, ref := range refs {
		if ref.MediaDBID <= 0 {
			continue
		}
		if _, dup := seen[ref.MediaDBID]; dup {
			continue
		}
		seen[ref.MediaDBID] = struct{}{}
		unique = append(unique, ref)
	}

	tagsMap := make(map[int64][]database.TagInfo, len(unique))
	if len(unique) == 0 {
		return tagsMap, nil
	}
	if len(unique) <= tagPreflightMaxResults {
		tagIDs := collectRefTagIDs(unique)
		hasTags, err := resultIDsHaveTags(ctx, db, tagIDs.mediaIDs, tagIDs.titleIDs)
		if err != nil {
			return nil, err
		}
		if !hasTags {
			return tagsMap, nil
		}
	}

	for start := 0; start < len(unique); start += tagRefsPerQuery {
		chunk := unique[start:min(start+tagRefsPerQuery, len(unique))]
		fetched, err := fetchTagsBySourceIDs(ctx, db, collectRefTagIDs(chunk))
		if err != nil {
			return nil, err
		}
		// Each media DBID lives in exactly one chunk, so assignment is a merge.
		for mediaID, tags := range fetched.tagsMap {
			sortTagInfos(tags)
			tagsMap[mediaID] = tags
		}
	}
	return tagsMap, nil
}

type resultTagIDs struct {
	titleToMediaIDs map[int64][]int64
	mediaIDs        []int64
	titleIDs        []int64
}

// collectRefTagIDs builds the source ID sets for a batch of media refs that
// are already unique by MediaDBID. Title IDs are deduplicated and refs
// without a title only contribute their media ID.
func collectRefTagIDs(refs []database.MediaRef) resultTagIDs {
	tagIDs := resultTagIDs{
		mediaIDs:        make([]int64, 0, len(refs)),
		titleToMediaIDs: make(map[int64][]int64, len(refs)),
		titleIDs:        make([]int64, 0, len(refs)),
	}
	for _, ref := range refs {
		tagIDs.mediaIDs = append(tagIDs.mediaIDs, ref.MediaDBID)
		if ref.MediaTitleDBID <= 0 {
			continue
		}
		if _, ok := tagIDs.titleToMediaIDs[ref.MediaTitleDBID]; !ok {
			tagIDs.titleIDs = append(tagIDs.titleIDs, ref.MediaTitleDBID)
		}
		tagIDs.titleToMediaIDs[ref.MediaTitleDBID] = append(
			tagIDs.titleToMediaIDs[ref.MediaTitleDBID], ref.MediaDBID,
		)
	}
	return tagIDs
}

func collectResultTagIDs(results []database.SearchResultWithCursor) resultTagIDs {
	tagIDs := resultTagIDs{
		mediaIDs:        make([]int64, len(results)),
		titleToMediaIDs: make(map[int64][]int64, len(results)),
		titleIDs:        make([]int64, 0, len(results)),
	}
	seenTitles := make(map[int64]struct{}, len(results))
	for i := range results {
		result := &results[i]
		tagIDs.mediaIDs[i] = result.MediaID
		tagIDs.titleToMediaIDs[result.MediaTitleID] = append(
			tagIDs.titleToMediaIDs[result.MediaTitleID], result.MediaID,
		)
		if _, ok := seenTitles[result.MediaTitleID]; ok {
			continue
		}
		seenTitles[result.MediaTitleID] = struct{}{}
		tagIDs.titleIDs = append(tagIDs.titleIDs, result.MediaTitleID)
	}
	return tagIDs
}

func resultIDsHaveTags(ctx context.Context, db sqlQueryable, mediaIDs, titleIDs []int64) (bool, error) {
	mediaPlaceholders := prepareVariadic("?", ",", len(mediaIDs))
	titlePlaceholders := prepareVariadic("?", ",", len(titleIDs))
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	query := `SELECT EXISTS(SELECT 1 FROM MediaTags WHERE MediaDBID IN (` + mediaPlaceholders + `) LIMIT 1)
		OR EXISTS(SELECT 1 FROM MediaTitleTags WHERE MediaTitleDBID IN (` + titlePlaceholders + `) LIMIT 1)`

	args := make([]any, 0, len(mediaIDs)+len(titleIDs))
	for _, id := range mediaIDs {
		args = append(args, id)
	}
	for _, id := range titleIDs {
		args = append(args, id)
	}

	var hasTags bool
	if err := db.QueryRowContext(ctx, query, args...).Scan(&hasTags); err != nil {
		return false, fmt.Errorf("failed to check result tags: %w", err)
	}
	return hasTags, nil
}

func scanMediaTagRow(rows *sql.Rows) (tagScanValues, error) {
	dest, values, err := tagScanDest(rows)
	if err != nil {
		return tagScanValues{}, err
	}
	if err := rows.Scan(dest...); err != nil {
		return tagScanValues{}, fmt.Errorf("scan media tag row: %w", err)
	}
	return *values, nil
}

func scanSourceTagRow(rows *sql.Rows) (tagScanValues, error) {
	dest, values, err := tagScanDest(rows)
	if err != nil {
		return tagScanValues{}, err
	}
	if err := rows.Scan(dest...); err != nil {
		return tagScanValues{}, fmt.Errorf("scan source tag row: %w", err)
	}
	return *values, nil
}

type tagScanValues struct {
	tag        string
	tagType    string
	label      string
	mediaID    int64
	sourceID   int64
	sourceKind int
}

func tagScanDest(rows *sql.Rows) ([]any, *tagScanValues, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, fmt.Errorf("get tag row columns: %w", err)
	}
	values := &tagScanValues{}
	dest := make([]any, len(columns))
	hasTag := false
	hasType := false
	for i, column := range columns {
		switch column {
		case "MediaDBID":
			dest[i] = &values.mediaID
		case "SourceDBID":
			dest[i] = &values.sourceID
		case "SourceKind":
			dest[i] = &values.sourceKind
		case "Tag":
			hasTag = true
			dest[i] = &values.tag
		case "Type":
			hasType = true
			dest[i] = &values.tagType
		case "DisplayName":
			dest[i] = &values.label
		default:
			var ignored any
			dest[i] = &ignored
		}
	}
	if !hasTag || !hasType {
		return nil, nil, errors.New("tag rows missing Tag or Type column")
	}
	return dest, values, nil
}

func appendTagInfo(
	tagsMap map[int64][]database.TagInfo,
	seen map[int64]map[tagKey]int,
	mediaID int64,
	tag string,
	tagType string,
	label string,
) {
	tagInfo := database.TagInfo{
		Tag:   dbtags.UnpadTagValue(tag),
		Type:  tagType,
		Label: label,
	}
	key := tagKey{typ: tagInfo.Type, tag: tagInfo.Tag}
	mediaSeen, ok := seen[mediaID]
	if !ok {
		mediaSeen = make(map[tagKey]int)
		seen[mediaID] = mediaSeen
	}
	if index, dup := mediaSeen[key]; dup {
		if tagsMap[mediaID][index].Label == "" && label != "" {
			tagsMap[mediaID][index].Label = label
		}
		return
	}
	mediaSeen[key] = len(tagsMap[mediaID])
	tagsMap[mediaID] = append(tagsMap[mediaID], tagInfo)
}

// sortTagInfos orders tags by type then tag, the order every tag list in an
// API response uses.
func sortTagInfos(tags []database.TagInfo) {
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Type != tags[j].Type {
			return tags[i].Type < tags[j].Type
		}
		return tags[i].Tag < tags[j].Tag
	})
}

func finishAttachTags(results []database.SearchResultWithCursor, tagsMap map[int64][]database.TagInfo) {
	for mediaID := range tagsMap {
		sortTagInfos(tagsMap[mediaID])
	}

	for i := range results {
		if tagList, exists := tagsMap[results[i].MediaID]; exists {
			results[i].Tags = tagList
		} else {
			results[i].Tags = []database.TagInfo{}
		}
	}
}

func logFetchAndAttachTagsTiming(
	results []database.SearchResultWithCursor,
	tagPairs int,
	unionStarted time.Time,
) {
	log.Debug().
		Int("rows", len(results)).
		Int("tagPairs", tagPairs).
		Dur("unionDuration", time.Since(unionStarted)).
		Msg("fetch and attach tags timing")
}

// skipSearchTagsKey marks a context whose search reads no tags, set from
// SearchFilters.SkipTags so every search path honours it.
type skipSearchTagsKey struct{}

func withoutSearchTags(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipSearchTagsKey{}, true)
}

func searchTagsSkipped(ctx context.Context) bool {
	skipped, ok := ctx.Value(skipSearchTagsKey{}).(bool)
	return ok && skipped
}

// AttachSearchTagsOfTypes implements MediaDBI.
func (db *MediaDB) AttachSearchTagsOfTypes(
	ctx context.Context, results []database.SearchResultWithCursor, types []string,
) error {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return ErrNullSQL
	}
	if len(results) == 0 {
		return nil
	}
	if len(types) == 0 || !allResultsHaveTitleIDs(results) {
		return attachTagsAndDisambiguation(ctx, sqlDB, results)
	}
	chunkSize := max(sqliteMaxParams/2-len(types), 1)
	for chunk := range slices.Chunk(results, chunkSize) {
		fetched, err := fetchTagsBySourceIDsOfTypes(ctx, sqlDB, collectResultTagIDs(chunk), types)
		if err != nil {
			return err
		}
		finishAttachTags(chunk, fetched.tagsMap)
	}
	return nil
}

// AttachSearchTags implements MediaDBI.
func (db *MediaDB) AttachSearchTags(ctx context.Context, results []database.SearchResultWithCursor) error {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return ErrNullSQL
	}
	if len(results) == 0 {
		return nil
	}
	return attachTagsAndDisambiguation(ctx, sqlDB, results)
}

// attachTagsAndDisambiguation attaches all tags to the results and then populates
// ZapScriptTags from each title's precomputed disambiguating types. Search entry
// points use this; fetchAndAttachTags itself stays a pure tag-attach step.
func attachTagsAndDisambiguation(
	ctx context.Context,
	db sqlQueryable,
	results []database.SearchResultWithCursor,
) error {
	if searchTagsSkipped(ctx) {
		return nil
	}
	hasTitleIDs := allResultsHaveTitleIDs(results)
	if err := fetchAndAttachTags(ctx, db, results); err != nil {
		return err
	}
	if hasTitleIDs {
		return nil
	}
	return attachZapScriptTags(ctx, db, results)
}

func attachZapScriptTagsFromFetchedTags(
	results []database.SearchResultWithCursor,
	mediaTagKeys map[int64]map[tagKey]struct{},
) {
	for i := range results {
		result := &results[i]
		result.ZapScriptTags = []database.TagInfo{}
		if result.DisambiguationTypes == "" {
			continue
		}

		disambiguatingTypes := make(map[string]struct{})
		for tagType := range strings.SplitSeq(result.DisambiguationTypes, ",") {
			disambiguatingTypes[tagType] = struct{}{}
		}
		mediaKeys := mediaTagKeys[result.MediaID]
		for _, tag := range result.Tags {
			if _, ok := disambiguatingTypes[tag.Type]; !ok {
				continue
			}
			if _, ok := mediaKeys[tagKey{typ: tag.Type, tag: tag.Tag}]; !ok {
				continue
			}
			result.ZapScriptTags = append(result.ZapScriptTags, tag)
		}
		sortZapScriptTags(result.ZapScriptTags)
	}
}

func sortZapScriptTags(tags []database.TagInfo) {
	sort.SliceStable(tags, func(a, b int) bool {
		ra, rb := database.TagTypeDisplayRank(tags[a].Type), database.TagTypeDisplayRank(tags[b].Type)
		if ra != rb {
			return ra < rb
		}
		return tags[a].Tag < tags[b].Tag
	})
}

// attachZapScriptTags populates ZapScriptTags on each result with the tags that
// disambiguate it from its same-title siblings. Disambiguation is precomputed and
// stored per title in MediaTitles.DisambiguationTypes (see RecomputeTitleDisambiguation),
// so this is a single indexed lookup keyed by media ID — it is title-global and
// independent of pagination, sort order, or page-level grouping. A media's
// ZapScriptTags are exactly its MediaTags whose type is listed for its title.
//
// Callers MUST populate each result's DisambiguationTypes from the title's stored
// value (the main search/browse queries select it). An empty DisambiguationTypes is
// treated as "title has no variants" and skips the lookup, so a result left empty by
// mistake silently yields no ZapScriptTags.
func attachZapScriptTags(ctx context.Context, db sqlQueryable, results []database.SearchResultWithCursor) error {
	started := time.Now()
	for i := range results {
		if results[i].ZapScriptTags == nil {
			results[i].ZapScriptTags = []database.TagInfo{}
		}
	}
	if len(results) == 0 {
		return nil
	}

	// Only media whose title actually has variants need a lookup. Titles with no
	// variants have an empty DisambiguationTypes, so the common page (no variants)
	// issues zero queries.
	mediaIDs := make([]int64, 0, len(results))
	seen := make(map[int64]struct{}, len(results))
	for i := range results {
		id := results[i].MediaID
		if id == 0 || results[i].DisambiguationTypes == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		mediaIDs = append(mediaIDs, id)
	}
	if len(mediaIDs) == 0 {
		log.Debug().
			Int("rows", len(results)).
			Dur("duration", time.Since(started)).
			Msg("attach ZapScript tags timing")
		return nil
	}

	placeholders := prepareVariadic("?", ",", len(mediaIDs))
	args := make([]any, len(mediaIDs))
	for i, id := range mediaIDs {
		args[i] = id
	}

	// Comma-boundary membership test against the stored type list: a Type matches
	// only when delimited by commas on both sides, so "rev" never matches "revision".
	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?"
	query := `
		SELECT Media.DBID, TagTypes.Type, Tags.Tag, Tags.DisplayName
		FROM Media
		JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		JOIN MediaTags ON MediaTags.MediaDBID = Media.DBID
		JOIN Tags ON Tags.DBID = MediaTags.TagDBID
		JOIN TagTypes ON TagTypes.DBID = Tags.TypeDBID
		WHERE Media.DBID IN (` + placeholders + `)
		  AND instr(',' || MediaTitles.DisambiguationTypes || ',', ',' || TagTypes.Type || ',') > 0
		ORDER BY Media.DBID, TagTypes.Type, Tags.Tag`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to query disambiguating tags: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close disambiguating tags rows")
		}
	}()

	byMedia := make(map[int64][]database.TagInfo)
	for rows.Next() {
		var mediaID int64
		var tag database.TagInfo
		if scanErr := rows.Scan(&mediaID, &tag.Type, &tag.Tag, &tag.Label); scanErr != nil {
			return fmt.Errorf("failed to scan disambiguating tag: %w", scanErr)
		}
		tag.Tag = dbtags.UnpadTagValue(tag.Tag)
		byMedia[mediaID] = append(byMedia[mediaID], tag)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("disambiguating tags rows iteration error: %w", err)
	}

	for i := range results {
		if zapTags, ok := byMedia[results[i].MediaID]; ok {
			// Order by display importance (variant flags, region, ... credit last) so
			// clients can render left-to-right and truncate. Within a type, sort by value.
			sortZapScriptTags(zapTags)
			results[i].ZapScriptTags = zapTags
		}
	}
	log.Debug().
		Int("rows", len(results)).
		Int("queriedMedia", len(mediaIDs)).
		Int("tagPairs", len(byMedia)).
		Dur("duration", time.Since(started)).
		Msg("attach ZapScript tags timing")
	return nil
}

func sqlSearchMediaPathExact(
	ctx context.Context,
	db sqlQueryable,
	systems []systemdefs.System,
	path string,
) ([]database.SearchResult, error) {
	// query == path
	if len(systems) == 0 {
		return nil, errors.New("no systems provided for media search")
	}

	results := make([]database.SearchResult, 0, 1)
	args := make([]any, 0)
	for _, sys := range systems {
		args = append(args, sys.ID)
	}
	args = append(args, path)

	//nolint:gosec // Safe: prepareVariadic only generates SQL placeholders like "?, ?, ?", no user data interpolated
	stmt, err := db.PrepareContext(ctx, `
		select
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			MediaTitles.Slug,
			Media.DBID
		from Systems
		inner join MediaTitles
			on Systems.DBID = MediaTitles.SystemDBID
		inner join Media
			on MediaTitles.DBID = Media.MediaTitleDBID
		where Systems.SystemID IN (`+
		prepareVariadic("?", ",", len(systems))+
		`)
		and Media.Path = ?
		and Media.IsMissing = 0
		LIMIT 1
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media path exact search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx,
		args...,
	)
	if err != nil {
		return results, fmt.Errorf("failed to execute media path exact search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()
	for rows.Next() {
		result := database.SearchResult{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.Slug,
			&result.MediaID,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		results = append(results, result)
	}
	err = rows.Err()
	if err != nil {
		return results, err
	}
	return results, nil
}

func sqlSearchMediaPathParts(
	ctx context.Context,
	db sqlQueryable,
	systems []systemdefs.System,
	variantGroups [][]string,
) ([]database.SearchResult, error) {
	results := make([]database.SearchResult, 0, 250)

	if len(systems) == 0 {
		return nil, errors.New("no systems provided for media search")
	}

	// Build system ID args
	args := make([]any, 0)
	for _, sys := range systems {
		args = append(args, sys.ID)
	}

	// Build AND-of-ORs WHERE clause for variant groups
	groupClauses := make([]string, 0, len(variantGroups))
	variantArgs := make([]any, 0, len(variantGroups)*4)

	for _, variants := range variantGroups {
		if len(variants) == 0 {
			continue
		}

		orConditions := make([]string, 0, len(variants)*2)

		// Add OR conditions for each slug variant
		for _, variant := range variants {
			orConditions = append(orConditions, "MediaTitles.Slug LIKE ?")
			variantArgs = append(variantArgs, "%"+variant+"%")

			// Also search SecondarySlug
			orConditions = append(orConditions, "MediaTitles.SecondarySlug LIKE ?")
			variantArgs = append(variantArgs, "%"+variant+"%")
		}

		// Combine OR conditions for this part into a group
		groupClauses = append(groupClauses, "("+strings.Join(orConditions, " OR ")+")")
	}

	// If no variant groups (shouldn't happen), search for anything
	variantCondition := ""
	if len(groupClauses) > 0 {
		variantCondition = " AND " + strings.Join(groupClauses, " AND ")
	}

	//nolint:gosec // Safe: WHERE clause built from sanitized components
	stmt, err := db.PrepareContext(ctx, `
		select
			Systems.SystemID,
			Media.Path,
			Media.DBID
		from Systems
		inner join MediaTitles
			on Systems.DBID = MediaTitles.SystemDBID
		inner join Media
			on MediaTitles.DBID = Media.MediaTitleDBID
		where Systems.SystemID IN (`+
		prepareVariadic("?", ",", len(systems))+
		`)
		and Media.IsMissing = 0`+
		variantCondition+
		` LIMIT 250
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media path parts search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	// Assemble final args: systems → variants
	finalArgs := append([]any(nil), args...)      // System IDs
	finalArgs = append(finalArgs, variantArgs...) // Variant args

	rows, err := stmt.QueryContext(ctx, finalArgs...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media path parts search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()
	for rows.Next() {
		result := database.SearchResult{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Path,
			&result.MediaID,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		result.Name = helpers.FilenameFromPath(result.Path)
		results = append(results, result)
	}
	err = rows.Err()
	if err != nil {
		return results, err
	}
	return results, nil
}

func requestedAllSystems(systems []systemdefs.System) bool {
	requested := make(map[string]struct{}, len(systems))
	for _, sys := range systems {
		requested[sys.ID] = struct{}{}
	}
	for _, sys := range systemdefs.AllSystems() {
		if _, ok := requested[sys.ID]; !ok {
			return false
		}
	}
	return true
}

func searchSortExpr(sortOrder string) string {
	switch sortOrder {
	case "name-asc", "name-desc":
		return "MediaTitles.Name COLLATE NOCASE"
	case "filename-asc", "filename-desc":
		return "Media.Path"
	default:
		return "Media.DBID"
	}
}

func searchSortClause(sortOrder string) string {
	expr := searchSortExpr(sortOrder)
	switch sortOrder {
	case "name-desc", "filename-desc":
		return expr + " DESC, Media.DBID DESC"
	default:
		return expr + " ASC, Media.DBID ASC"
	}
}

// searchCursorPredicate is the keyset predicate for a search cursor page.
//
// Written as a bound on the sort column plus a tie-break rather than the
// row-value comparison it replaces, for the reason spelled out in
// browseCursorCondition: SQLite does not turn a row value into an index range,
// so the row-value form is evaluated per row and the cursor cannot narrow the
// scan at all. A filename sort now rides media_path_idx.
//
// A name sort still has nothing to ride — no index orders MediaTitles.Name —
// so it sorts the matched set on every page regardless of this predicate. That
// wants an index, not a rewrite, and is deliberately left alone here.
//
// The caller binds three values: the sort bound, the sort tie-break, and the
// last row's DBID.
func searchCursorPredicate(sortOrder string) string {
	expr := searchSortExpr(sortOrder)
	switch sortOrder {
	case "name-desc", "filename-desc":
		return expr + " <= ? AND (" + expr + " < ? OR Media.DBID < ?)"
	default:
		return expr + " >= ? AND (" + expr + " > ? OR Media.DBID > ?)"
	}
}

// searchCursorArgs are the values searchCursorPredicate binds, in order.
func searchCursorArgs(sortValue any, lastID int64) []any {
	return []any{sortValue, sortValue, lastID}
}

// searchSortFloorCondition is an always-true lower bound on a name sort's
// ordered column, emitted on the first page where there is no cursor to supply
// one.
//
// Without it the planner has nothing to enter mediatitles_name_sort_idx with, so
// it drives the join from media_missing_idx instead — IsMissing = 0 matches every
// present row — and sorts the entire matched set to return a page. That is the
// same trap overlayHigherPriorityDirectoryCondition documents for browse, and on
// the MiSTer test device it made a broad query exceed the request deadline
// outright rather than merely run slowly (#1460 audit).
//
// MediaTitles.Name is NOT NULL, so >= ” admits every row and the results are
// unchanged; it exists only so the ordering has a range the planner can see.
// Only name sorts need it: a filename sort already rides media_path_idx for its
// ordering, and the legacy unsorted path rides the rowid.
func searchSortFloorCondition(sortOrder string) (condition string, args []any) {
	switch sortOrder {
	case "name-asc", "name-desc":
		return " AND " + searchSortExpr(sortOrder) + " >= ? ", []any{""}
	default:
		return "", nil
	}
}

func searchCursorCondition(sortOrder string) string {
	return " AND " + searchCursorPredicate(sortOrder) + " "
}

func sqlSearchMediaWithFilters(
	ctx context.Context,
	db sqlQueryable,
	systems []systemdefs.System,
	variantGroups [][]string,
	rawWords []string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	limit int,
	includeName bool,
) ([]database.SearchResultWithCursor, error) {
	return sqlSearchMediaWithFiltersSorted(
		ctx, db, systems, variantGroups, rawWords, "", tags, letter, cursor, nil, "", limit, includeName)
}

// searchFilteredStatement is one media.search SQL statement and its bound
// arguments, built by searchFilteredQuery.
type searchFilteredStatement struct {
	query            string
	args             []any
	skipSystemFilter bool
}

// searchFilteredQuery builds the statement sqlSearchMediaWithFiltersSorted runs.
// It is separate so plan tests measure the production statement rather than a
// hand-written approximation of it.
func searchFilteredQuery(
	systems []systemdefs.System,
	variantGroups [][]string,
	rawWords []string,
	pathPrefix string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	sortCursor *database.SearchCursor,
	sortOrder string,
	limit int,
	includeName bool,
) (searchFilteredStatement, error) {
	// Tag-only browses (e.g. favorites: empty query + user:favorite) constrain
	// Media directly via the tag subquery's rowid IN-list. When the system list
	// covers every defined system the SystemID IN (...) clause filters nothing,
	// but its presence makes SQLite drive the join from Systems and scan every
	// title instead of the handful of tag matches. Omit it in that case.
	//
	// Extending this to explicit sorts was tried and measured worse: on the
	// MiSTer test device a "Mario" name-sorted search went from 705ms to 1182ms
	// per page, because without the system filter the planner reads titles it
	// would otherwise have skipped. The redundant-looking clause is still
	// earning its place for a sorted search.
	//
	// Only a positive tag gives that IN-list. A NOT tag excludes rows instead of
	// selecting them, so it constrains nothing and the join has to be driven the
	// ordinary way; counting it here would drop the system filter from a plain
	// search. Media visibility appends exactly such a tag to every search once
	// anything is hidden, which would otherwise hand every user the 705ms-to-
	// 1182ms regression measured above.
	selectingTags := 0
	for i := range tags {
		if tags[i].Operator != zapscript.TagOperatorNOT {
			selectingTags++
		}
	}
	skipSystemFilter := requestedAllSystems(systems) && (pathPrefix != "" ||
		(len(variantGroups) == 0 && !includeName && selectingTags > 0))

	// Build system ID args
	args := make([]any, 0)
	if !skipSystemFilter {
		for _, sys := range systems {
			args = append(args, sys.ID)
		}
	}

	// Build AND-of-ORs WHERE clause for variant groups
	// Each word gets OR'd across its slug variants (and optionally Name)
	// Then all words are AND'd together
	groupClauses := make([]string, 0, len(variantGroups))
	variantArgs := make([]any, 0, len(variantGroups)*4) // Estimate: ~4 variants per word

	for wordIdx, variants := range variantGroups {
		orConditions := make([]string, 0, len(variants)*2+1)

		// Add OR conditions for each slug variant
		for _, variant := range variants {
			orConditions = append(orConditions, "MediaTitles.Slug LIKE ?")
			variantArgs = append(variantArgs, "%"+variant+"%")

			// Also search SecondarySlug (already indexed, helps with title decomposition)
			orConditions = append(orConditions, "MediaTitles.SecondarySlug LIKE ?")
			variantArgs = append(variantArgs, "%"+variant+"%")
		}

		// Include Name search for this word if needed (non-Latin or includeName flag)
		if includeName && wordIdx < len(rawWords) && rawWords[wordIdx] != "" {
			orConditions = append(orConditions, "MediaTitles.Name LIKE ?")
			variantArgs = append(variantArgs, "%"+rawWords[wordIdx]+"%")
		}

		if len(orConditions) > 0 {
			// Combine OR conditions for this word into a group
			groupClauses = append(groupClauses, "("+strings.Join(orConditions, " OR ")+")")
		}
	}

	// If no variant groups (empty query), search for anything
	variantCondition := ""
	if len(groupClauses) > 0 {
		variantCondition = " AND " + strings.Join(groupClauses, " AND ")
	}

	// Add cursor condition if provided. Explicit sorts use their compound
	// sort-value/DBID keyset; legacy requests retain the DBID-only cursor.
	cursorCondition := ""
	var cursorArgs []any
	switch {
	case sortCursor != nil:
		if sortOrder == "" || sortCursor.Sort != sortOrder {
			return searchFilteredStatement{}, errors.New("search cursor sort does not match request")
		}
		cursorCondition = searchCursorCondition(sortOrder)
		cursorArgs = searchCursorArgs(sortCursor.SortValue, sortCursor.LastID)
	case cursor != nil:
		if sortOrder != "" {
			return searchFilteredStatement{}, errors.New("legacy search cursor cannot continue explicit sort")
		}
		cursorCondition = " AND Media.DBID > ? "
		cursorArgs = []any{*cursor}
	default:
		cursorCondition, cursorArgs = searchSortFloorCondition(sortOrder)
	}

	pathFilterCondition := ""
	var pathFilterArgs []any
	if pathPrefix != "" {
		pathClause, pathArgs := browsePathPrefixCondition(
			"Media.Path", mediaRecursivePathPrefix(pathPrefix))
		pathFilterCondition = " AND " + pathClause
		pathFilterArgs = pathArgs
	}

	tagFilterClauses, tagFilterArgs := BuildTagFilterSQL(tags)
	tagFilterCondition := ""
	if len(tagFilterClauses) > 0 {
		tagFilterCondition = " AND " + strings.Join(tagFilterClauses, " AND ")
	}

	// Add letter filtering condition
	letterFilterCondition := ""
	letterClauses, letterArgs := BuildLetterFilterSQL(letter, "MediaTitles.Name")
	if len(letterClauses) > 0 {
		letterFilterCondition = " AND " + strings.Join(letterClauses, " AND ")
	}

	systemCondition := ""
	if !skipSystemFilter {
		systemCondition = `Systems.SystemID IN (` +
			prepareVariadic("?", ",", len(systems)) + `) AND `
	}

	// Every query must use the requested cursor order because media-type-scoped
	// searches are merged in Go before applying the page limit.
	orderCondition := ` ORDER BY ` + searchSortClause(sortOrder)
	sortValueSelect := ""
	if sortOrder != "" {
		sortValueSelect = `, ` + searchSortExpr(sortOrder) + ` AS SortValue`
	}

	//nolint:gosec // Safe: WHERE clause built from sanitized components, no direct user input interpolation
	mediaQuery := `
		SELECT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID,
			MediaTitles.DBID,
			MediaTitles.DisambiguationTypes` + sortValueSelect + `
		FROM Systems
		INNER JOIN MediaTitles ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE ` + systemCondition +
		`Media.IsMissing = 0` +
		pathFilterCondition +
		variantCondition +
		cursorCondition +
		tagFilterCondition +
		letterFilterCondition +
		orderCondition +
		` LIMIT ?`

	// Assemble args in WHERE-clause order.
	mediaArgs := append([]any(nil), args...)         // System IDs
	mediaArgs = append(mediaArgs, pathFilterArgs...) // Recursive path range
	mediaArgs = append(mediaArgs, variantArgs...)    // Query variants
	mediaArgs = append(mediaArgs, cursorArgs...)     // Cursor keyset
	mediaArgs = append(mediaArgs, tagFilterArgs...)  // Tag filters
	mediaArgs = append(mediaArgs, letterArgs...)     // Letter filters
	mediaArgs = append(mediaArgs, limit)

	return searchFilteredStatement{
		query:            mediaQuery,
		args:             mediaArgs,
		skipSystemFilter: skipSystemFilter,
	}, nil
}

func sqlSearchMediaWithFiltersSorted(
	ctx context.Context,
	db sqlQueryable,
	systems []systemdefs.System,
	variantGroups [][]string,
	rawWords []string,
	pathPrefix string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	sortCursor *database.SearchCursor,
	sortOrder string,
	limit int,
	includeName bool,
) ([]database.SearchResultWithCursor, error) {
	results := make([]database.SearchResultWithCursor, 0, limit)
	if len(systems) == 0 {
		return nil, errors.New("no systems provided for media search")
	}

	stmt, err := searchFilteredQuery(systems, variantGroups, rawWords, pathPrefix, tags,
		letter, cursor, sortCursor, sortOrder, limit, includeName)
	if err != nil {
		return nil, err
	}
	mediaQuery, mediaArgs, skipSystemFilter := stmt.query, stmt.args, stmt.skipSystemFilter

	queryStarted := time.Now()
	mediaStmt, err := db.PrepareContext(ctx, mediaQuery)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media query: %w", err)
	}
	defer func() {
		if closeErr := mediaStmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close media statement")
		}
	}()

	mediaRows, err := mediaStmt.QueryContext(ctx, mediaArgs...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media query: %w", err)
	}
	defer func() {
		if closeErr := mediaRows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close media rows")
		}
	}()

	// Collect media items
	for mediaRows.Next() {
		result := database.SearchResultWithCursor{}
		var scanErr error
		if sortOrder == "" {
			scanErr = mediaRows.Scan(
				&result.SystemID,
				&result.Name,
				&result.Path,
				&result.MediaID,
				&result.MediaTitleID,
				&result.DisambiguationTypes,
			)
		} else {
			scanErr = mediaRows.Scan(
				&result.SystemID,
				&result.Name,
				&result.Path,
				&result.MediaID,
				&result.MediaTitleID,
				&result.DisambiguationTypes,
				&result.SortValue,
			)
		}
		if scanErr != nil {
			return results, fmt.Errorf("failed to scan media result: %w", scanErr)
		}
		result.SortMode = sortOrder
		results = append(results, result)
	}
	if err = mediaRows.Err(); err != nil {
		return results, fmt.Errorf("media rows iteration error: %w", err)
	}
	queryElapsed := time.Since(queryStarted)

	// Fetch and attach tags for all results
	tagsStarted := time.Now()
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return results, err
	}

	log.Debug().
		Int("systems", len(systems)).
		Str("pathPrefix", pathPrefix).
		Int("variantGroups", len(variantGroups)).
		Int("tagFilters", len(tags)).
		Str("sort", sortOrder).
		Bool("tagDriven", skipSystemFilter).
		Int("rows", len(results)).
		Dur("queryDuration", queryElapsed).
		Dur("tagsDuration", time.Since(tagsStarted)).
		Msg("search media filters step timing")

	return results, nil
}

func sqlSearchMediaByTitleDBIDs(
	ctx context.Context,
	db sqlQueryable,
	titleDBIDs []int64,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	limit int,
) ([]database.SearchResultWithCursor, error) {
	return sqlSearchMediaByTitleDBIDsSorted(
		ctx, db, titleDBIDs, "", tags, letter, cursor, nil, "", limit)
}

func sqlSearchMediaByTitleDBIDsSorted(
	ctx context.Context,
	db sqlQueryable,
	titleDBIDs []int64,
	pathPrefix string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	sortCursor *database.SearchCursor,
	sortOrder string,
	limit int,
) ([]database.SearchResultWithCursor, error) {
	return sqlSearchMediaRowsByTitleDBIDs(
		ctx, db, titleDBIDs, pathPrefix, tags, letter, cursor, sortCursor, sortOrder, limit, true)
}

// sqlSearchMediaRowsByTitleDBIDs reads the present media rows of the given
// titles. withTags attaches each row's tags and disambiguation; a caller that
// only counts or folds rows skips that second read.
func sqlSearchMediaRowsByTitleDBIDs(
	ctx context.Context,
	db sqlQueryable,
	titleDBIDs []int64,
	pathPrefix string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	sortCursor *database.SearchCursor,
	sortOrder string,
	limit int,
	withTags bool,
) ([]database.SearchResultWithCursor, error) {
	if len(titleDBIDs) == 0 {
		return []database.SearchResultWithCursor{}, nil
	}

	args := make([]any, 0, len(titleDBIDs)+10)
	for _, id := range titleDBIDs {
		args = append(args, id)
	}
	titleCondition := "MediaTitles.DBID IN (" +
		prepareVariadic("?", ",", len(titleDBIDs)) + ")"

	// Build additional filter conditions
	var extraConditions []string
	var extraArgs []any

	if pathPrefix != "" {
		pathClause, pathArgs := browsePathPrefixCondition(
			"Media.Path", mediaRecursivePathPrefix(pathPrefix))
		extraConditions = append(extraConditions, pathClause)
		extraArgs = append(extraArgs, pathArgs...)
	}

	switch {
	case sortCursor != nil:
		if sortOrder == "" || sortCursor.Sort != sortOrder {
			return nil, errors.New("search cursor sort does not match request")
		}
		extraConditions = append(extraConditions, searchCursorPredicate(sortOrder))
		extraArgs = append(extraArgs, searchCursorArgs(sortCursor.SortValue, sortCursor.LastID)...)
	case cursor != nil:
		if sortOrder != "" {
			return nil, errors.New("legacy search cursor cannot continue explicit sort")
		}
		extraConditions = append(extraConditions, "Media.DBID > ?")
		extraArgs = append(extraArgs, *cursor)
	}

	tagFilterClauses, tagFilterArgs := buildCandidateTagFilterSQL(tags)
	extraConditions = append(extraConditions, tagFilterClauses...)
	extraArgs = append(extraArgs, tagFilterArgs...)

	letterClauses, letterArgs := BuildLetterFilterSQL(letter, "MediaTitles.Name")
	extraConditions = append(extraConditions, letterClauses...)
	extraArgs = append(extraArgs, letterArgs...)

	whereExtra := ""
	if len(extraConditions) > 0 {
		whereExtra = " AND " + strings.Join(extraConditions, " AND ")
	}

	sortValueSelect := ""
	if sortOrder != "" {
		sortValueSelect = `, ` + searchSortExpr(sortOrder) + ` AS SortValue`
	}

	//nolint:gosec // Safe: WHERE clause built from sanitized components
	query := `
		SELECT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID,
			MediaTitles.DBID,
			MediaTitles.DisambiguationTypes` + sortValueSelect + `
		FROM MediaTitles
		INNER JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE ` + titleCondition + ` AND Media.IsMissing = 0` + whereExtra + `
		ORDER BY ` + searchSortClause(sortOrder) + `
		LIMIT ?`

	finalArgs := make([]any, 0, len(args)+len(extraArgs)+1)
	finalArgs = append(finalArgs, args...)
	finalArgs = append(finalArgs, extraArgs...)
	finalArgs = append(finalArgs, limit)

	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, query, finalArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to query by title DBIDs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]database.SearchResultWithCursor, 0, min(limit, 100))
	for rows.Next() {
		var r database.SearchResultWithCursor
		var scanErr error
		if sortOrder == "" {
			scanErr = rows.Scan(
				&r.SystemID,
				&r.Name,
				&r.Path,
				&r.MediaID,
				&r.MediaTitleID,
				&r.DisambiguationTypes,
			)
		} else {
			scanErr = rows.Scan(
				&r.SystemID,
				&r.Name,
				&r.Path,
				&r.MediaID,
				&r.MediaTitleID,
				&r.DisambiguationTypes,
				&r.SortValue,
			)
		}
		if scanErr != nil {
			return nil, fmt.Errorf("failed to scan result: %w", scanErr)
		}
		r.SortMode = sortOrder
		results = append(results, r)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration error: %w", err)
	}
	queryElapsed := time.Since(queryStarted)

	tagsStarted := time.Now()
	if !withTags {
		return results, nil
	}
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return nil, err
	}

	log.Debug().
		Int("titleDBIDs", len(titleDBIDs)).
		Int("tagFilters", len(tags)).
		Str("sort", sortOrder).
		Int("rows", len(results)).
		Dur("queryDuration", queryElapsed).
		Dur("tagsDuration", time.Since(tagsStarted)).
		Msg("search media by title DBIDs step timing")

	return results, nil
}

// sqlSearchMediaByLargeTitleDBIDSet streams Media in legacy DBID order and
// filters title candidates in memory. This avoids both SQLite's bind-variable
// limit and a full grouped LIKE scan. Streaming also stops as soon as the page
// is full, which is critical on SD-backed libraries.
func sqlSearchMediaByLargeTitleDBIDSet(
	ctx context.Context,
	db sqlQueryable,
	titleDBIDs []int64,
	pathPrefix string,
	tags []zapscript.TagFilter,
	letter *string,
	cursor *int64,
	limit int,
) ([]database.SearchResultWithCursor, error) {
	if len(titleDBIDs) == 0 || limit <= 0 {
		return []database.SearchResultWithCursor{}, nil
	}

	candidateSet := make(map[int64]struct{}, len(titleDBIDs))
	for _, titleDBID := range titleDBIDs {
		candidateSet[titleDBID] = struct{}{}
	}

	conditions := []string{"Media.IsMissing = 0"}
	args := make([]any, 0, 10)
	if pathPrefix != "" {
		pathClause, pathArgs := browsePathPrefixCondition(
			"Media.Path", mediaRecursivePathPrefix(pathPrefix))
		conditions = append(conditions, pathClause)
		args = append(args, pathArgs...)
	}
	if cursor != nil {
		conditions = append(conditions, "Media.DBID > ?")
		args = append(args, *cursor)
	}
	tagFilterClauses, tagFilterArgs := buildCandidateTagFilterSQL(tags)
	conditions = append(conditions, tagFilterClauses...)
	args = append(args, tagFilterArgs...)
	letterClauses, letterArgs := BuildLetterFilterSQL(letter, "MediaTitles.Name")
	conditions = append(conditions, letterClauses...)
	args = append(args, letterArgs...)

	//nolint:gosec // Safe: WHERE clause built from sanitized components
	query := `
		SELECT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID,
			MediaTitles.DisambiguationTypes,
			MediaTitles.DBID
		FROM Media
		CROSS JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		INNER JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID
		WHERE ` + strings.Join(conditions, " AND ") + `
		ORDER BY Media.DBID`

	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to stream media candidate set: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]database.SearchResultWithCursor, 0, min(limit, 100))
	scannedRows := 0
	scanLimit := max(largeCandidateScanFloor, limit*100)
	tooSparse := false
	for rows.Next() {
		scannedRows++
		var result database.SearchResultWithCursor
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
			&result.MediaTitleID,
		); scanErr != nil {
			return nil, fmt.Errorf("failed to scan streamed media candidate: %w", scanErr)
		}
		if _, ok := candidateSet[result.MediaTitleID]; ok {
			results = append(results, result)
			if len(results) == limit {
				break
			}
		}
		if scannedRows >= scanLimit {
			tooSparse = true
			break
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("streamed media candidate rows error: %w", err)
	}
	if err = rows.Close(); err != nil {
		return nil, fmt.Errorf("close streamed media candidate rows: %w", err)
	}
	queryElapsed := time.Since(queryStarted)
	if tooSparse {
		log.Debug().
			Int("titleDBIDs", len(titleDBIDs)).
			Int("scannedRows", scannedRows).
			Int("rows", len(results)).
			Dur("queryDuration", queryElapsed).
			Msg("search media large candidate set exceeded streaming scan limit")
		return nil, errSearchCandidateSetTooSparse
	}

	tagsStarted := time.Now()
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return nil, err
	}

	log.Debug().
		Int("titleDBIDs", len(titleDBIDs)).
		Int("scannedRows", scannedRows).
		Int("tagFilters", len(tags)).
		Int("rows", len(results)).
		Dur("queryDuration", queryElapsed).
		Dur("tagsDuration", time.Since(tagsStarted)).
		Msg("search media large candidate set step timing")

	return results, nil
}

func scopedCandidateStreamQuery(systemCount int, tagClauses []string) string {
	var tagConditions strings.Builder
	for _, clause := range tagClauses {
		_, _ = tagConditions.WriteString(" AND " + clause)
	}
	return `
		SELECT
			MediaTitles.Name,
			Media.Path,
			Media.DBID,
			MediaTitles.DisambiguationTypes,
			MediaTitles.DBID,
			Media.SystemDBID
		FROM Media NOT INDEXED
		INNER JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE Media.DBID BETWEEN ? AND ?
			AND Media.SystemDBID IN (` + prepareVariadic("?", ",", systemCount) + `)
			AND Media.IsMissing = 0` + tagConditions.String() + `
		ORDER BY Media.DBID`
}

// sqlSearchMediaByLargeTitleDBIDSetInSystems scans one bounded rowid window
// spanning a small requested system set. System rows are normally contiguous
// after indexing, so dense candidate sets fill a page without binding thousands
// of title IDs or sorting the full scoped result. A sparse window returns
// errSearchCandidateSetTooSparse so callers preserve correctness through the
// grouped SQL fallback. tags are row predicates only, such as the visibility
// filters discovery adds.
func sqlSearchMediaByLargeTitleDBIDSetInSystems(
	ctx context.Context,
	db sqlQueryable,
	titleDBIDs []int64,
	systemIDsByDBID map[int64]string,
	bounds mediaDBIDBounds,
	tags []zapscript.TagFilter,
	cursor *int64,
	limit int,
) ([]database.SearchResultWithCursor, error) {
	if len(titleDBIDs) == 0 || limit <= 0 {
		return []database.SearchResultWithCursor{}, nil
	}

	scanStart := bounds.first
	if cursor != nil {
		if *cursor >= bounds.last {
			return []database.SearchResultWithCursor{}, nil
		}
		scanStart = max(scanStart, *cursor+1)
	}
	scanEnd := bounds.last
	if bounds.last-scanStart >= largeCandidateScanFloor {
		scanEnd = scanStart + largeCandidateScanFloor - 1
	}

	candidateSet := make(map[int64]struct{}, len(titleDBIDs))
	for _, titleDBID := range titleDBIDs {
		candidateSet[titleDBID] = struct{}{}
	}
	systemDBIDs := make([]int64, 0, len(systemIDsByDBID))
	for systemDBID := range systemIDsByDBID {
		systemDBIDs = append(systemDBIDs, systemDBID)
	}
	sort.Slice(systemDBIDs, func(i, j int) bool { return systemDBIDs[i] < systemDBIDs[j] })

	// NOT INDEXED forces the integer primary-key range scan. Without it,
	// SQLite may choose a SystemDBID/path index and build a temporary B-tree
	// for ORDER BY Media.DBID, recreating the grouped search bottleneck.
	tagClauses, tagArgs := buildCandidateTagFilterSQL(tags)
	args := make([]any, 0, len(systemDBIDs)+2+len(tagArgs))
	args = append(args, scanStart, scanEnd)
	for _, systemDBID := range systemDBIDs {
		args = append(args, systemDBID)
	}
	args = append(args, tagArgs...)
	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, scopedCandidateStreamQuery(len(systemDBIDs), tagClauses), args...)
	if err != nil {
		return nil, fmt.Errorf("query scoped media candidate stream: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]database.SearchResultWithCursor, 0, min(limit, 100))
	scannedRows := 0
	for rows.Next() {
		scannedRows++
		var systemDBID int64
		result := database.SearchResultWithCursor{}
		if scanErr := rows.Scan(
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
			&result.MediaTitleID,
			&systemDBID,
		); scanErr != nil {
			return nil, fmt.Errorf("scan scoped media candidate: %w", scanErr)
		}
		if _, ok := candidateSet[result.MediaTitleID]; !ok {
			continue
		}
		result.SystemID = systemIDsByDBID[systemDBID]
		results = append(results, result)
		if len(results) == limit {
			break
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scoped media candidate rows: %w", err)
	}
	if err = rows.Close(); err != nil {
		return nil, fmt.Errorf("close scoped media candidate rows: %w", err)
	}
	queryElapsed := time.Since(queryStarted)

	if len(results) < limit && scanEnd < bounds.last {
		log.Debug().
			Int("systems", len(systemDBIDs)).
			Int("titleDBIDs", len(titleDBIDs)).
			Int64("scanStart", scanStart).
			Int64("scanEnd", scanEnd).
			Int("scannedRows", scannedRows).
			Int("rows", len(results)).
			Dur("queryDuration", queryElapsed).
			Msg("scoped search candidate set exceeded streaming DBID window")
		return nil, errSearchCandidateSetTooSparse
	}

	tagsStarted := time.Now()
	if attachErr := attachTagsAndDisambiguation(ctx, db, results); attachErr != nil {
		return nil, attachErr
	}

	log.Debug().
		Int("systems", len(systemDBIDs)).
		Int("titleDBIDs", len(titleDBIDs)).
		Int64("scanStart", scanStart).
		Int64("scanEnd", scanEnd).
		Int("scannedRows", scannedRows).
		Int("rows", len(results)).
		Dur("queryDuration", queryElapsed).
		Dur("tagsDuration", time.Since(tagsStarted)).
		Msg("search media scoped candidate set step timing")

	return results, nil
}

func sqlSearchMediaBySlug(
	ctx context.Context,
	db sqlQueryable,
	systemID string,
	slug string,
	tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	results := make([]database.SearchResultWithCursor, 0, 10)
	args := make([]any, 0, 2+len(tags)*2)

	// Lookup mediaType for the system to ensure consistent slugification
	mediaType := slugs.MediaTypeGame // Default
	if system, err := systemdefs.GetSystem(systemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}

	// Slugify the input slug to match how slugs are stored in the database
	slugified := slugs.Slugify(mediaType, slug)
	args = append(args, systemID, slugified)

	tagClauses, tagArgs := BuildTagFilterSQL(tags)
	whereConditions := make([]string, 0, 3+len(tagClauses))
	whereConditions = append(whereConditions, "Systems.SystemID = ?", "MediaTitles.Slug = ?", "Media.IsMissing = 0")
	whereConditions = append(whereConditions, tagClauses...)
	args = append(args, tagArgs...)

	//nolint:gosec // Safe: all user input goes through parameterized queries
	stmt, err := db.PrepareContext(ctx, `
		SELECT
			DISTINCT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID as MediaID,
			MediaTitles.DisambiguationTypes
		FROM Systems
		INNER JOIN MediaTitles ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE `+strings.Join(whereConditions, " AND ")+`
		ORDER BY MediaTitles.Name
		LIMIT `+strconv.Itoa(defaultSlugSearchLimit)+`
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media by slug search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media by slug search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()

	for rows.Next() {
		result := database.SearchResultWithCursor{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return results, err
	}

	// Fetch and attach tags for all results
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return results, err
	}

	return results, nil
}

func sqlSearchMediaBySecondarySlug(
	ctx context.Context,
	db sqlQueryable,
	systemID string,
	secondarySlug string,
	tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	results := make([]database.SearchResultWithCursor, 0, 10)
	args := make([]any, 0, 2+len(tags)*2)

	// Lookup mediaType for the system to ensure consistent slugification
	mediaType := slugs.MediaTypeGame // Default
	if system, err := systemdefs.GetSystem(systemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}

	// Slugify the input secondary slug to match how slugs are stored in the database
	slugified := slugs.Slugify(mediaType, secondarySlug)
	args = append(args, systemID, slugified)

	tagClauses, tagArgs := BuildTagFilterSQL(tags)
	whereConditions := make([]string, 0, 2+len(tagClauses))
	whereConditions = append(
		whereConditions,
		"Systems.SystemID = ?",
		"MediaTitles.SecondarySlug = ?",
		"Media.IsMissing = 0",
	)
	whereConditions = append(whereConditions, tagClauses...)
	args = append(args, tagArgs...)

	//nolint:gosec // Safe: all user input goes through parameterized queries
	stmt, err := db.PrepareContext(ctx, `
		SELECT
			DISTINCT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID as MediaID,
			MediaTitles.DisambiguationTypes
		FROM Systems
		INNER JOIN MediaTitles ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE `+strings.Join(whereConditions, " AND ")+`
		ORDER BY MediaTitles.Name
		LIMIT `+strconv.Itoa(defaultSlugSearchLimit)+`
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media by secondary slug search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media by secondary slug search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()

	for rows.Next() {
		result := database.SearchResultWithCursor{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return results, err
	}

	// Fetch and attach tags for all results
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return results, err
	}

	return results, nil
}

func sqlSearchMediaBySlugPrefix(
	ctx context.Context,
	db sqlQueryable,
	systemID string,
	slugPrefix string,
	tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	results := make([]database.SearchResultWithCursor, 0, 10)
	args := make([]any, 0, 2+len(tags)*2)

	// Lookup mediaType for the system to ensure consistent slugification
	mediaType := slugs.MediaTypeGame // Default
	if system, err := systemdefs.GetSystem(systemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}

	// Slugify the input slug prefix to match how slugs are stored in the database
	slugified := slugs.Slugify(mediaType, slugPrefix)
	args = append(args, systemID, slugified+"%")

	tagClauses, tagArgs := BuildTagFilterSQL(tags)
	whereConditions := make([]string, 0, 2+len(tagClauses))
	whereConditions = append(whereConditions, "Systems.SystemID = ?", "MediaTitles.Slug LIKE ?", "Media.IsMissing = 0")
	whereConditions = append(whereConditions, tagClauses...)
	args = append(args, tagArgs...)

	//nolint:gosec // Safe: all user input goes through parameterized queries
	stmt, err := db.PrepareContext(ctx, `
		SELECT
			DISTINCT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID as MediaID,
			MediaTitles.DisambiguationTypes
		FROM Systems
		INNER JOIN MediaTitles ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE `+strings.Join(whereConditions, " AND ")+`
		ORDER BY MediaTitles.Name
		LIMIT `+strconv.Itoa(defaultSlugSearchLimit)+`
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media by slug prefix search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media by slug prefix search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()

	for rows.Next() {
		result := database.SearchResultWithCursor{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return results, err
	}

	// Fetch and attach tags for all results
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return results, err
	}

	return results, nil
}

func sqlSearchMediaBySlugIn(
	ctx context.Context,
	db sqlQueryable,
	systemID string,
	slugList []string,
	tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	results := make([]database.SearchResultWithCursor, 0, 10)

	// Handle empty slugs slice
	if len(slugList) == 0 {
		return results, nil
	}

	// Lookup mediaType for the system to ensure consistent slugification
	mediaType := slugs.MediaTypeGame // Default
	if system, err := systemdefs.GetSystem(systemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}

	// Slugify all input slugs to match how slugs are stored in the database
	slugified := make([]string, 0, len(slugList))
	for _, slug := range slugList {
		s := slugs.Slugify(mediaType, slug)
		if s != "" {
			slugified = append(slugified, s)
		}
	}

	if len(slugified) == 0 {
		return results, nil
	}

	args := make([]any, 0, 1+len(slugified)+len(tags)*2)
	args = append(args, systemID)
	for _, slug := range slugified {
		args = append(args, slug)
	}

	tagClauses, tagArgs := BuildTagFilterSQL(tags)
	whereConditions := make([]string, 0, 2+len(tagClauses))
	whereConditions = append(whereConditions,
		"Systems.SystemID = ?",
		"MediaTitles.Slug IN ("+prepareVariadic("?", ",", len(slugified))+")",
		"Media.IsMissing = 0",
	)
	whereConditions = append(whereConditions, tagClauses...)
	args = append(args, tagArgs...)

	//nolint:gosec // Safe: all user input goes through parameterized queries
	stmt, err := db.PrepareContext(ctx, `
		SELECT
			DISTINCT
			Systems.SystemID,
			MediaTitles.Name,
			Media.Path,
			Media.DBID as MediaID,
			MediaTitles.DisambiguationTypes
		FROM Systems
		INNER JOIN MediaTitles ON Systems.DBID = MediaTitles.SystemDBID
		INNER JOIN Media ON MediaTitles.DBID = Media.MediaTitleDBID
		WHERE `+strings.Join(whereConditions, " AND ")+`
		ORDER BY MediaTitles.Name
		LIMIT `+strconv.Itoa(defaultSlugSearchLimit)+`
	`)
	if err != nil {
		return results, fmt.Errorf("failed to prepare media by slug IN search statement: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql statement")
		}
	}()

	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return results, fmt.Errorf("failed to execute media by slug IN search query: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close sql rows")
		}
	}()

	for rows.Next() {
		result := database.SearchResultWithCursor{}
		if scanErr := rows.Scan(
			&result.SystemID,
			&result.Name,
			&result.Path,
			&result.MediaID,
			&result.DisambiguationTypes,
		); scanErr != nil {
			return results, fmt.Errorf("failed to scan search result: %w", scanErr)
		}
		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return results, err
	}

	// Fetch and attach tags for all results
	if err := attachTagsAndDisambiguation(ctx, db, results); err != nil {
		return results, err
	}

	return results, nil
}

const (
	randomDenseRangeFactor   = 4
	randomExactProbeAttempts = 8
)

func sqlSelectRandomGameWithStats(
	ctx context.Context,
	db sqlQueryable,
	query *database.MediaQuery,
	stats MediaStats,
) (database.SearchResult, error) {
	return sqlSelectRandomGameWithStatsUsing(ctx, db, query, stats, helpers.RandomInt)
}

func sqlSelectRandomGameWithStatsUsing(
	ctx context.Context,
	db sqlQueryable,
	query *database.MediaQuery,
	stats MediaStats,
	randomInt func(int) (int, error),
) (database.SearchResult, error) {
	var row database.SearchResult
	if stats.Count <= 0 {
		return row, sql.ErrNoRows
	}

	whereClause, baseArgs := buildMediaQueryWhereClause(query)
	selectColumns := `
		SELECT Systems.SystemID, Media.Path, Media.DBID
		FROM Media
		INNER JOIN Systems ON Systems.DBID = Media.SystemDBID`
	if query.PathGlob != "" {
		selectColumns += "\n\t\tINNER JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID"
	}

	maxInt := int64(^uint(0) >> 1)
	var rangeSize int64
	if stats.MaxDBID >= stats.MinDBID {
		delta := stats.MaxDBID - stats.MinDBID
		if delta < maxInt {
			rangeSize = delta + 1
		}
	}

	// Exact rejection sampling is constant-time for dense DBID ranges and stays
	// uniform because misses are discarded rather than assigned to the next row.
	if rangeSize > 0 && rangeSize <= int64(stats.Count)*randomDenseRangeFactor {
		candidateWhereClause, candidateArgs := buildMediaCandidateQueryWhereClause(query)
		exactQuery := selectColumns + "\n" + candidateWhereClause + " AND Media.DBID = ? LIMIT 1"
		for range randomExactProbeAttempts {
			randomOffset, err := randomInt(int(rangeSize))
			if err != nil {
				return row, fmt.Errorf("failed to generate exact random DBID offset: %w", err)
			}
			args := append(append([]any(nil), candidateArgs...), stats.MinDBID+int64(randomOffset))
			err = db.QueryRowContext(ctx, exactQuery, args...).Scan(&row.SystemID, &row.Path, &row.MediaID)
			if err == nil {
				row.Name = helpers.FilenameFromPath(row.Path)
				return row, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return row, fmt.Errorf("failed exact random media probe: %w", err)
			}
		}
	}

	// Sparse scopes use a uniform ordinal over the exact matching set. This
	// scans only to the chosen matching row and avoids ORDER BY RANDOM's full
	// random-key sort.
	randomOrdinal, err := randomInt(stats.Count)
	if err != nil {
		return row, fmt.Errorf("failed to generate random media ordinal: %w", err)
	}
	offsetQuery := selectColumns + "\n" + whereClause + " ORDER BY Media.DBID ASC LIMIT 1 OFFSET ?"
	args := append(append([]any(nil), baseArgs...), randomOrdinal)
	if err = db.QueryRowContext(ctx, offsetQuery, args...).Scan(&row.SystemID, &row.Path, &row.MediaID); err != nil {
		return row, fmt.Errorf("failed to select random media ordinal: %w", err)
	}
	row.Name = helpers.FilenameFromPath(row.Path)
	return row, nil
}

// sqlRandomGameWithQueryAndStats returns a random game matching the query along with the computed statistics.
func sqlRandomGameWithQueryAndStats(
	ctx context.Context, db sqlQueryable, query *database.MediaQuery,
) (database.SearchResult, MediaStats, error) {
	var row database.SearchResult
	var stats MediaStats

	// Use shared helper to build WHERE clause and arguments
	whereClause, args := buildMediaQueryWhereClause(query)

	// System, path-prefix, and tag filters reference Media directly. Only title
	// glob matching needs the title table during the full-scope statistics scan.
	statsFrom := "FROM Media"
	if query.PathGlob != "" {
		statsFrom = `FROM Media
		INNER JOIN MediaTitles ON MediaTitles.DBID = Media.MediaTitleDBID`
	}

	// Step 1: Get count, min DBID, and max DBID for this query
	//nolint:gosec // clauses are selected internally; whereClause contains placeholders
	statsQuery := fmt.Sprintf(`
		SELECT COUNT(*), COALESCE(MIN(Media.DBID), 0), COALESCE(MAX(Media.DBID), 0)
		%s
		%s
	`, statsFrom, whereClause)

	err := db.QueryRowContext(ctx, statsQuery, args...).Scan(&stats.Count, &stats.MinDBID, &stats.MaxDBID)
	if err != nil {
		return row, stats, fmt.Errorf("failed to get media stats for query: %w", err)
	}

	if stats.Count == 0 {
		return row, stats, sql.ErrNoRows
	}

	row, err = sqlSelectRandomGameWithStats(ctx, db, query, stats)
	if err != nil {
		return row, stats, err
	}
	return row, stats, nil
}

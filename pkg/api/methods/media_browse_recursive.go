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

package methods

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/rs/zerolog/log"
)

// A recursive browse lists every matching game at or below a folder, one entry
// per title. Its titles are read and ordered once and kept in the media
// database's BrowseListingCache, so pages, totals, letter buckets and anchors
// all read positions of the same list. Each page then loads only its own rows.

// validateRecursiveBrowse rejects what a recursive listing cannot be combined
// with. It applies to media.browse and media.browse.index alike.
func validateRecursiveBrowse(params *models.BrowseParams) error {
	if !params.Recursive {
		return nil
	}
	if params.Live {
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "recursive cannot be combined with live")
	}
	if params.Sort != nil && strings.HasPrefix(*params.Sort, "filename-") {
		return models.ClientErrf(
			models.ErrorCategoryInvalidParams, "recursive cannot be combined with sort %s", *params.Sort)
	}
	if (params.Path == nil || *params.Path == "") &&
		(params.RootView == nil || *params.RootView != browseRootViewContents) {
		return models.ClientErrf(
			models.ErrorCategoryInvalidParams, "recursive requires a path or rootView contents")
	}
	return nil
}

// recursiveBrowse is one recursive listing: what it covers and where it is
// cached.
type recursiveBrowse struct {
	key         database.BrowseListingKey
	displayPath string
	revision    string
	opts        database.BrowseTitlesOptions
}

func newRecursiveBrowse(
	env *requests.RequestEnv,
	params *models.BrowseParams,
	systems []systemdefs.System,
	tags []zapscript.TagFilter,
	revision string,
) (*recursiveBrowse, error) {
	var prefix, displayPath, sortOrder string
	if params.Sort != nil {
		sortOrder = *params.Sort
	}
	if params.Path == nil || *params.Path == "" {
		if len(systems) != 1 {
			return nil, models.ClientErrf(
				models.ErrorCategoryInvalidParams, "rootView contents requires exactly one system")
		}
	} else {
		path := *params.Path
		if !strings.Contains(path, "://") {
			resolved, isRelative, err := resolveRelativeBrowsePath(env, path, systems)
			if err != nil {
				return nil, err
			}
			if isRelative {
				path = resolved
			}
		}
		var err error
		prefix, err = resolveBrowseIndexPrefix(env, path)
		if err != nil {
			return nil, err
		}
		displayPath = prefix
		if !strings.HasSuffix(prefix, "://") {
			displayPath = strings.TrimSuffix(prefix, "/")
		}
	}

	key := browseListingKey(
		&browseListingScope{prefix: prefix}, sortOrder, systems, tags, revision, env.ExcludeHidden)
	key.Recursive = true
	return &recursiveBrowse{
		displayPath: displayPath,
		revision:    revision,
		key:         key,
		opts: database.BrowseTitlesOptions{
			PathPrefix:    prefix,
			Sort:          sortOrder,
			Systems:       systems,
			Tags:          tags,
			ExcludeHidden: env.ExcludeHidden,
		},
	}, nil
}

// listing returns the whole listing, reading it once.
func (r *recursiveBrowse) listing(env *requests.RequestEnv) (*database.BrowseTitleListing, error) {
	cache := env.Database.MediaDB.BrowseListingCache()
	ticket := cache.Begin(r.revision)
	if cached, ok := cache.Titles(&r.key); ok {
		return cached, nil
	}
	started := time.Now()
	listing, err := env.Database.MediaDB.BrowseTitles(env.Context, &r.opts)
	if err != nil {
		return nil, fmt.Errorf("error browsing titles: %w", err)
	}
	logBrowseTiming("recursive_titles", r.opts.PathPrefix, started, len(listing.TitleDBIDs))
	cache.StoreTitles(&r.key, ticket, listing)
	return listing, nil
}

// anchor returns the position in ids of the title path belongs to.
func (r *recursiveBrowse) anchor(
	env *requests.RequestEnv, ids []int64, path string,
) (index int, found bool, err error) {
	titles, err := env.Database.MediaDB.BrowseTitlesAtPath(env.Context, r.opts.Systems, filepath.ToSlash(path))
	if err != nil {
		return 0, false, fmt.Errorf("error locating browse anchor: %w", err)
	}
	if len(titles) == 0 {
		return 0, false, nil
	}
	index = slices.IndexFunc(ids, func(id int64) bool { return slices.Contains(titles, id) })
	return index, index >= 0, nil
}

// recursiveCursorStart is where the page after cursor begins among the titles
// of listing from first up to end, counted from first. The listing may have
// been read again since the cursor was made, so its title decides over its
// offset, and the place the title would have when it is no longer listed.
func recursiveCursorStart(
	env *requests.RequestEnv, listing *database.BrowseTitleListing, first, end int, cursor *database.BrowseCursor,
) (int, error) {
	ids := listing.TitleDBIDs[first:end]
	offset := min(max(cursor.Offset, 0), len(ids))
	if cursor.LastID == 0 {
		return offset, nil
	}
	if offset > 0 && ids[offset-1] == cursor.LastID {
		return offset, nil
	}
	if index := slices.Index(ids, cursor.LastID); index >= 0 {
		return index + 1, nil
	}
	if cursor.SortValue == "" {
		return offset, nil
	}
	position, found, err := env.Database.MediaDB.BrowseTitlePosition(
		env.Context, listing, cursor.SortValue, cursor.LastID)
	if err != nil {
		return 0, fmt.Errorf("error locating browse cursor: %w", err)
	}
	if !found {
		return offset, nil
	}
	return min(max(position, first), end) - first, nil
}

// encodeRecursiveCursor makes the cursor of the page that begins at offset in
// ids. lastName is the name of the title before it.
func encodeRecursiveCursor(ids []int64, offset int, lastName string) (string, error) {
	return encodeCursorData(&browseCursorData{
		Recursive: true, Offset: offset, LastID: ids[offset-1], SortValue: lastName, TotalFiles: len(ids),
	})
}

// recursiveLetter returns where one letter's titles begin and end in listing.
func recursiveLetter(listing *database.BrowseTitleListing, letter string) (first, end int) {
	for i := range listing.Index.Buckets {
		bucket := &listing.Index.Buckets[i]
		if strings.EqualFold(bucket.Key, letter) {
			return bucket.Offset, bucket.Offset + bucket.Count
		}
	}
	return 0, 0
}

func browseRecursive(
	env *requests.RequestEnv,
	params *models.BrowseParams,
	cursor *database.BrowseCursor,
	systems []systemdefs.System,
	tags []zapscript.TagFilter,
	revision string,
	maxResults int,
) (any, error) {
	browse, err := newRecursiveBrowse(env, params, systems, tags, revision)
	if err != nil {
		return nil, err
	}
	listing, err := browse.listing(env)
	if err != nil {
		return nil, err
	}

	first, end := 0, len(listing.TitleDBIDs)
	if params.Letter != nil && *params.Letter != "" {
		first, end = recursiveLetter(listing, *params.Letter)
	}
	ids := listing.TitleDBIDs[first:end]
	start := 0
	var anchorIndex *int
	switch {
	case cursor != nil:
		start, err = recursiveCursorStart(env, listing, first, end, cursor)
		if err != nil {
			return nil, err
		}
	case params.Offset != nil:
		start = *params.Offset
	case params.AnchorPath != nil:
		index, found, anchorErr := browse.anchor(env, ids, *params.AnchorPath)
		if anchorErr != nil {
			return nil, anchorErr
		}
		if found {
			anchorIndex = &index
			start = index / maxResults * maxResults
		}
	}
	from := min(start, len(ids))
	to := min(from+maxResults, len(ids))

	files, err := recursiveRows(env, browse.opts.PathPrefix, listing, first+from, first+to)
	if err != nil {
		return nil, err
	}
	var next *string
	if to < len(ids) {
		lastName := ""
		if last := len(files) - 1; last >= 0 && files[last].MediaTitleID == ids[to-1] {
			lastName = files[last].Name
		}
		encoded, encErr := encodeRecursiveCursor(ids, to, lastName)
		if encErr != nil {
			return nil, fmt.Errorf("failed to encode cursor: %w", encErr)
		}
		next = &encoded
	}
	result, err := buildBrowseResponse(
		env, browse.displayPath, nil, files, maxResults, len(ids), 0, next, next != nil, systems, tags)
	if err != nil {
		return nil, err
	}
	response, ok := result.(models.BrowseResults)
	if !ok {
		return nil, fmt.Errorf("unexpected recursive browse response type %T", result)
	}
	markRecursiveDiscSets(env, response.Entries, files)
	positioned := cursor == nil && params.Letter == nil
	// A page can be empty with more after it, when its titles were removed
	// since the listing was read.
	if response.Pagination == nil && (positioned || next != nil) {
		response.Pagination = &models.PaginationInfo{
			PageSize: maxResults, NextCursor: next, HasNextPage: next != nil,
		}
	}
	if positioned {
		response.Pagination.Offset = &start
		response.Pagination.AnchorIndex = anchorIndex
	}
	return response, nil
}

// recursiveRows loads the row each title between two positions of listing
// shows: of its versions that match the request, the one a launch of the title
// prefers.
func recursiveRows(
	env *requests.RequestEnv, pathPrefix string, listing *database.BrowseTitleListing, from, to int,
) ([]database.SearchResultWithCursor, error) {
	if from >= to {
		return nil, nil
	}
	started := time.Now()
	groups, err := env.Database.MediaDB.BrowseTitleGroups(env.Context, listing, from, to)
	if err != nil {
		return nil, fmt.Errorf("error browsing title rows: %w", err)
	}
	targets, err := groupLinkTargets(env.Context, env.Database.MediaDB, groups)
	if err != nil {
		return nil, err
	}
	// A page of games can have ten times as many versions, so only the tags
	// that tell versions apart are read for those, and the rest for the rows
	// that are shown.
	var candidates []database.SearchResultWithCursor
	ends := make([]int, len(groups))
	for i := range groups {
		versions, foldErr := foldTitleVersions(env, groups[i].Rows, targets)
		if foldErr != nil {
			return nil, foldErr
		}
		if len(versions) > 1 {
			candidates = append(candidates, versions...)
		}
		ends[i] = len(candidates)
		groups[i].Rows = versions
	}
	if attachErr := env.Database.MediaDB.AttachSearchTagsOfTypes(
		env.Context, candidates, versionSelectionTagTypes); attachErr != nil {
		return nil, fmt.Errorf("error reading version tags: %w", attachErr)
	}
	rows := make([]database.SearchResultWithCursor, 0, len(groups))
	refs := make([]database.MediaRef, 0, len(groups))
	first := 0
	for i := range groups {
		versions := groups[i].Rows
		if len(versions) > 1 {
			versions = candidates[first:ends[i]]
		}
		first = ends[i]
		row := preferredVersion(env, versions)
		rows = append(rows, row)
		refs = append(refs, database.MediaRef{MediaDBID: row.MediaID, MediaTitleDBID: row.MediaTitleID})
	}
	if attachErr := env.Database.MediaDB.AttachSearchTags(env.Context, rows); attachErr != nil {
		return nil, fmt.Errorf("error reading title tags: %w", attachErr)
	}
	logBrowseTiming("recursive_rows", pathPrefix, started, len(rows))

	ctx, cancel := optionalDBEnrichmentContext(env.Context)
	defer cancel()
	covers, err := env.Database.MediaDB.GetMediaCoverStatus(ctx, refs)
	if err != nil {
		log.Debug().Err(err).Msg("could not enrich recursive browse cover status")
	}
	for i := range rows {
		// Unknown stays true, so a client still asks for the image.
		rows[i].HasCover = err != nil || covers[rows[i].MediaID]
	}
	return rows, nil
}

// markRecursiveDiscSets marks the entries whose file is one disc of a
// multi-disc folder and gives them the flags of the whole set.
func markRecursiveDiscSets(
	env *requests.RequestEnv, entries []models.BrowseEntry, files []database.SearchResultWithCursor,
) {
	discs := make([]discRow, 0, len(files))
	for i := range files {
		discs = append(discs, discRow{systemID: files[i].SystemID, path: files[i].Path})
	}
	ctx, cancel := optionalDBEnrichmentContext(env.Context)
	defer cancel()
	states := discSetStates(ctx, env, discs, false)
	for i := range entries {
		state := states[discs[i]]
		if state == nil {
			continue
		}
		entries[i].MultiDisc = true
		entries[i].Tags = state.entryTags(entries[i].Tags)
		entries[i].DisambiguatingTags = withoutDiscTags(entries[i].DisambiguatingTags)
	}
}

func browseRecursiveIndex(
	env *requests.RequestEnv,
	params *models.BrowseParams,
	systems []systemdefs.System,
	tags []zapscript.TagFilter,
	revision string,
) (any, error) {
	browse, err := newRecursiveBrowse(env, params, systems, tags, revision)
	if err != nil {
		return nil, err
	}
	listing, err := browse.listing(env)
	if err != nil {
		return nil, err
	}
	groups := make([]models.BrowseIndexGroup, 0, len(listing.Index.Buckets))
	for i := range listing.Index.Buckets {
		bucket := &listing.Index.Buckets[i]
		cursor := ""
		if !bucket.AtStart {
			cursor, err = encodeRecursiveCursor(listing.TitleDBIDs, bucket.Offset, bucket.SortValue)
			if err != nil {
				return nil, fmt.Errorf("failed to encode browse index cursor: %w", err)
			}
		}
		groups = append(groups, models.BrowseIndexGroup{
			Key:    bucket.Key,
			Label:  bucket.Key,
			Cursor: cursor,
			Count:  bucket.Count,
			Offset: bucket.Offset,
		})
	}
	return models.BrowseIndexResults{
		Scheme:     listing.Index.Scheme,
		EntryType:  models.BrowseIndexEntryTypeMedia,
		Groups:     groups,
		TotalFiles: len(listing.TitleDBIDs),
	}, nil
}

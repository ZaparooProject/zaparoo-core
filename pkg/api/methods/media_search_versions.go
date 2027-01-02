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
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
)

const (
	groupedSearchCursorVersion = 3
	searchGroupByTitle         = "title"
	// titleVersionsLimit bounds the rows read for one title's version list,
	// which is folded and paged in memory.
	titleVersionsLimit = 100_000
)

func encodeGroupedSearchCursor(
	group *database.SearchTitleGroup, sortOrder string, visibility searchVisibility,
) (string, error) {
	return encodeMediaSearchCursorData(cursorData{
		Version:             groupedSearchCursorVersion,
		Sort:                sortOrder,
		SortValue:           group.SortValue,
		LastID:              group.TitleDBID,
		IncludeHidden:       &visibility.IncludeHidden,
		PreferencesRevision: visibility.Revision,
	})
}

func decodeGroupedSearchCursor(cursor, sortOrder string) (*database.SearchCursor, error) {
	data, err := decodeCursorData(cursor)
	if err != nil || data == nil {
		return nil, err
	}
	if data.Version != groupedSearchCursorVersion || data.Sort != sortOrder {
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams, "cursor does not match grouped search sort %q", sortOrder,
		)
	}
	return &database.SearchCursor{
		SortValue: data.SortValue,
		Sort:      data.Sort,
		LastID:    data.LastID,
	}, nil
}

// foldContainerVersions collapses a title's rows that launch through one
// container, such as a .cue and its .bin tracks or a folder of discs, into
// the row the container launches. A title launch promotes a container's
// member to that same row, so the members are one version, not several.
// Rows keep their input order.
func foldContainerVersions(
	ctx context.Context, mediaDB database.MediaDBI, rows []database.SearchResultWithCursor,
) ([]database.SearchResultWithCursor, error) {
	type dirKey struct {
		systemID string
		dir      string
	}
	members := make(map[dirKey]int)
	for i := range rows {
		if !container.MayHaveContainerTarget(rows[i].Path) {
			continue
		}
		if dir := container.ParentDir(rows[i].Path); dir != "" {
			members[dirKey{systemID: rows[i].SystemID, dir: dir}]++
		}
	}

	present := make(map[int64]struct{}, len(rows))
	for i := range rows {
		present[rows[i].MediaID] = struct{}{}
	}
	launchByDir := make(map[dirKey]int64)
	for key, count := range members {
		if count < 2 {
			continue
		}
		launch, err := mediaDB.FindSingleContainerLaunchMediaBySystemID(ctx, key.systemID, key.dir)
		if err != nil {
			return nil, fmt.Errorf("look up container launch media for %s: %w", key.dir, err)
		}
		// A launch row the search filtered out (hidden, or outside the tag
		// filter) cannot stand for its members, so they stay apart.
		if launch == nil {
			continue
		}
		if _, ok := present[launch.DBID]; ok {
			launchByDir[key] = launch.DBID
		}
	}
	if len(launchByDir) == 0 {
		return rows, nil
	}

	folded := make([]database.SearchResultWithCursor, 0, len(rows))
	for i := range rows {
		if container.MayHaveContainerTarget(rows[i].Path) {
			key := dirKey{systemID: rows[i].SystemID, dir: container.ParentDir(rows[i].Path)}
			if launchID, ok := launchByDir[key]; ok && rows[i].MediaID != launchID {
				continue
			}
		}
		folded = append(folded, rows[i])
	}
	return folded, nil
}

func systemLaunchers(env *requests.RequestEnv, systemID string) []platforms.Launcher {
	if env.LauncherCache == nil {
		return nil
	}
	return env.LauncherCache.GetLaunchersBySystem(systemID)
}

// defaultTitleVersions folds each group's versions and picks the one a title
// launch would prefer. counts[i] is the number of versions behind results[i]:
// the title's own, and those of every title it shares a version group with
// that pass the search's visibility, tag and path filters.
func defaultTitleVersions(
	env *requests.RequestEnv, groups []database.SearchTitleGroup, filters *database.SearchFilters,
) (results []database.SearchResultWithCursor, counts []int, err error) {
	results = make([]database.SearchResultWithCursor, 0, len(groups))
	counts = make([]int, 0, len(groups))
	titleIDs := make([]int64, len(groups))
	for i := range groups {
		titleIDs[i] = groups[i].TitleDBID
	}
	linked, err := titleVersionCounts(env.Context, env.Database.MediaDB, titleIDs, filters, true)
	if err != nil {
		return nil, nil, err
	}
	targets, err := groupLinkTargets(env.Context, env.Database.MediaDB, groups)
	if err != nil {
		return nil, nil, err
	}
	for i := range groups {
		versions, foldErr := foldTitleVersions(env, groups[i].Rows, targets)
		if foldErr != nil {
			return nil, nil, foldErr
		}
		chosen := preferredVersion(env, versions)
		count := len(versions)
		if count > database.SlugSearchLimit {
			chosen, err = launchedTitleVersion(env, &chosen, versions)
			if err != nil {
				return nil, nil, err
			}
		}
		results = append(results, chosen)
		if groupCount, ok := linked[groups[i].TitleDBID]; ok {
			// The group read applies the same filters but not the search's
			// words, and folds every alias into its target. The rows the
			// words matched can hold an alias without its target, so they
			// do not count the game.
			count = groupCount
		}
		counts = append(counts, count)
	}
	return results, counts, nil
}

// groupLinkTargets reads the alias targets of every group's rows at once.
func groupLinkTargets(
	ctx context.Context, mediaDB database.MediaDBI, groups []database.SearchTitleGroup,
) (map[int64]int64, error) {
	var ids []int64
	for i := range groups {
		if len(groups[i].Rows) < 2 {
			continue
		}
		for j := range groups[i].Rows {
			ids = append(ids, groups[i].Rows[j].MediaID)
		}
	}
	if len(ids) == 0 {
		return map[int64]int64{}, nil
	}
	targets, err := mediaDB.GetMediaLinkTargets(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("look up media link targets: %w", err)
	}
	return targets, nil
}

// foldTitleVersions is foldVersions for one title of a page whose link targets
// were read by groupLinkTargets.
func foldTitleVersions(
	env *requests.RequestEnv, rows []database.SearchResultWithCursor, targets map[int64]int64,
) ([]database.SearchResultWithCursor, error) {
	versions, err := foldContainerVersions(env.Context, env.Database.MediaDB, rows)
	if err != nil {
		return nil, err
	}
	return foldAliasesOf(versions, targets), nil
}

// preferredVersion picks one of a title's versions, of which there is at least
// one, by a title launch's rules.
func preferredVersion(
	env *requests.RequestEnv, versions []database.SearchResultWithCursor,
) database.SearchResultWithCursor {
	if len(versions) == 1 {
		return versions[0]
	}
	return titles.SelectDefaultVersion(versions, env.Config, systemLaunchers(env, versions[0].SystemID))
}

// resolveTitle is the resolver a title launch uses, replaceable in tests.
var resolveTitle = titles.ResolveTitle

// launchedTitleVersion returns the version chosen's zapScript launches. A
// launch only weighs the first database.SlugSearchLimit rows of a title, so
// for a larger title it can settle on a different version than ranking every
// version does. The default must be the version its zapScript launches.
// When the zapScript resolves to nothing, a launch of it fails whichever
// version is shown, so the ranked pick stays.
func launchedTitleVersion(
	env *requests.RequestEnv, chosen *database.SearchResultWithCursor, versions []database.SearchResultWithCursor,
) (database.SearchResultWithCursor, error) {
	mediaType := slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(chosen.SystemID); err == nil {
		mediaType = system.GetMediaType()
	}
	resolved, err := resolveTitle(env.Context, &titles.ResolveParams{
		SystemID:  chosen.SystemID,
		GameName:  strings.TrimPrefix(chosen.ZapScript(), "@"+chosen.SystemID+"/"),
		MediaDB:   env.Database.MediaDB,
		Cfg:       env.Config,
		Launchers: systemLaunchers(env, chosen.SystemID),
		MediaType: mediaType,
	})
	if errors.Is(err, titles.ErrNoMatch) || errors.Is(err, titles.ErrLowConfidence) {
		return *chosen, nil
	}
	if err != nil {
		return database.SearchResultWithCursor{}, fmt.Errorf("resolve title default %q: %w", chosen.ZapScript(), err)
	}
	for i := range versions {
		if versions[i].MediaID == resolved.Result.MediaID {
			return versions[i], nil
		}
	}
	return *chosen, nil
}

// compareTitleVersions orders one title's versions the way the search SQL
// orders rows. Every version shares the title's name, so a name sort reduces
// to the DBID tie-break.
func compareTitleVersions(a, b *database.SearchResultWithCursor, sortOrder string) int {
	order := cmp.Compare(a.MediaID, b.MediaID)
	if sortOrder == "filename-asc" || sortOrder == "filename-desc" {
		order = cmp.Or(cmp.Compare(a.Path, b.Path), order)
	}
	if sortOrder == "name-desc" || sortOrder == "filename-desc" {
		return -order
	}
	return order
}

// pageTitleVersions returns the folded versions after the cursor, up to
// limit rows.
func pageTitleVersions(
	versions []database.SearchResultWithCursor,
	sortOrder string,
	cursor *int64,
	sortCursor *database.SearchCursor,
	limit int,
) []database.SearchResultWithCursor {
	slices.SortStableFunc(versions, func(a, b database.SearchResultWithCursor) int {
		return compareTitleVersions(&a, &b, sortOrder)
	})
	var after *database.SearchResultWithCursor
	switch {
	case sortCursor != nil:
		after = &database.SearchResultWithCursor{Path: sortCursor.SortValue, MediaID: sortCursor.LastID}
	case cursor != nil:
		after = &database.SearchResultWithCursor{MediaID: *cursor}
	}
	start := 0
	if after != nil {
		start = len(versions)
		for i := range versions {
			if compareTitleVersions(&versions[i], after, sortOrder) > 0 {
				start = i
				break
			}
		}
	}
	return versions[start:min(start+limit, len(versions))]
}

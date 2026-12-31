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
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/rs/zerolog/log"
)

// discSet is a multi-disc folder resolved the way browse lists it: its discs
// in path order and the entry that stands for them, launching the disc last
// played or else the first.
type discSet struct {
	discs []database.Media
	alias database.SingletonContainerAlias
}

func (s *discSet) members() []database.DiscSetMember {
	members := make([]database.DiscSetMember, 0, len(s.discs))
	for i := range s.discs {
		members = append(members, database.DiscSetMember{Path: s.discs[i].Path, MediaDBID: s.discs[i].DBID})
	}
	return members
}

func (s *discSet) mediaDBIDs() []int64 {
	ids := make([]int64, 0, len(s.discs))
	for i := range s.discs {
		ids = append(ids, s.discs[i].DBID)
	}
	return ids
}

// resolveDiscSets finds which of dirs are multi-disc folders of one system and
// resolves each to its browse entry. The map is keyed by folder with a
// trailing slash; folders that are not disc sets are absent.
func resolveDiscSets(
	env *requests.RequestEnv, systemID string, systemDBID int64, dirs []string,
) (map[string]*discSet, error) {
	if len(dirs) == 0 || env.Database == nil || env.Database.MediaDB == nil {
		return nil, nil //nolint:nilnil // no database holds no disc sets
	}
	found, err := env.Database.MediaDB.FindDiscSets(env.Context, systemDBID, dirs)
	if err != nil {
		return nil, fmt.Errorf("failed to find disc sets: %w", err)
	}
	if len(found) == 0 {
		return nil, nil //nolint:nilnil // none of dirs is a disc set
	}
	// Nested media was ruled out, so the direct discs are the whole folder.
	candidates := make([]database.SingletonAliasCandidate, 0, len(found))
	for dir, discs := range found {
		candidates = append(candidates, database.SingletonAliasCandidate{ChildDir: dir, FileCount: len(discs)})
	}
	slices.SortFunc(candidates, func(a, b database.SingletonAliasCandidate) int {
		return strings.Compare(a.ChildDir, b.ChildDir)
	})
	aliases, err := env.Database.MediaDB.ResolveSingletonContainerAliases(env.Context, systemDBID, candidates)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve disc sets: %w", err)
	}
	aliases = preferLastPlayedDiscs(env, systemID, systemDBID, candidates, aliases)
	sets := make(map[string]*discSet, len(aliases))
	for i := range aliases {
		discs, ok := found[aliases[i].ChildDir]
		if !ok || !aliases[i].MultiDisc {
			continue
		}
		sets[aliases[i].ChildDir] = &discSet{alias: aliases[i], discs: discs}
	}
	return sets, nil
}

// resolveDiscSetOf returns the disc set mediaPath is a disc of, or nil.
func resolveDiscSetOf(
	env *requests.RequestEnv, systemID string, systemDBID int64, mediaPath string,
) (*discSet, error) {
	if !container.MayHaveContainerTarget(mediaPath) {
		return nil, nil //nolint:nilnil // an ordinary ROM is no disc set
	}
	dir := container.ParentDir(mediaPath)
	sets, err := resolveDiscSets(env, systemID, systemDBID, []string{dir})
	if err != nil {
		return nil, err
	}
	set := sets[dir]
	if set == nil || !slices.ContainsFunc(set.discs, func(m database.Media) bool { return m.Path == mediaPath }) {
		return nil, nil //nolint:nilnil // mediaPath is not a disc of a set
	}
	return set, nil
}

// resolveFilteredDiscSetAliases collapses the disc set folders of a
// tag-filtered browse page. The page's folder counts are of matching files
// only, so unlike an unfiltered page they cannot rule out nested media and
// every candidate is checked as a disc set instead. A set collapses only when
// at least one of its discs matches the filter, the files the folder would
// list if opened; other folders stay folders, as they always have on a
// filtered page.
func resolveFilteredDiscSetAliases(
	env *requests.RequestEnv,
	path string,
	dirs []database.BrowseDirectoryResult,
	systems []systemdefs.System,
	tags []zapscript.TagFilter,
) map[string]database.SingletonContainerAlias {
	if len(dirs) == 0 || env.Database == nil || env.Database.MediaDB == nil {
		return nil
	}
	order, bySystem := groupSingletonAliasCandidates(path, dirs, systems)
	if len(order) == 0 || (len(systems) == 0 && len(order) > 1) {
		return nil
	}
	var aliases map[string]database.SingletonContainerAlias
	for _, systemID := range order {
		system, err := env.Database.MediaDB.FindSystemBySystemID(systemID)
		if err != nil {
			log.Debug().Err(err).Str("system", systemID).Msg("browse disc set system lookup failed")
			continue
		}
		childDirs := make([]string, 0, len(bySystem[systemID]))
		for _, candidate := range bySystem[systemID] {
			childDirs = append(childDirs, candidate.ChildDir)
		}
		sets, err := resolveDiscSets(env, systemID, system.DBID, childDirs)
		if err == nil && len(sets) > 0 {
			sets, err = filterDiscSetsByTags(env, sets, tags)
		}
		if err != nil {
			// One system failing leaves the rest of the page resolvable.
			log.Debug().Err(err).Str("path", path).Str("system", systemID).
				Msg("browse disc set resolution failed")
			continue
		}
		for dir, set := range sets {
			if aliases == nil {
				aliases = make(map[string]database.SingletonContainerAlias, len(sets))
			}
			aliases[dir] = set.alias
		}
	}
	return aliases
}

// filterDiscSetsByTags keeps the sets with a disc that matches tags.
func filterDiscSetsByTags(
	env *requests.RequestEnv, sets map[string]*discSet, tags []zapscript.TagFilter,
) (map[string]*discSet, error) {
	var ids []int64
	for _, set := range sets {
		ids = append(ids, set.mediaDBIDs()...)
	}
	matched, err := env.Database.MediaDB.MatchMediaTagFilters(env.Context, ids, tags)
	if err != nil {
		return nil, fmt.Errorf("failed to match disc set tags: %w", err)
	}
	kept := make(map[string]*discSet, len(sets))
	for dir, set := range sets {
		if slices.ContainsFunc(set.discs, func(m database.Media) bool {
			_, ok := matched[m.DBID]
			return ok
		}) {
			kept[dir] = set
		}
	}
	return kept, nil
}

// discRow is a media row that may be one disc of a multi-disc folder, by its
// canonical path.
type discRow struct {
	systemID string
	path     string
}

func (r discRow) folder() database.MediaUserRef {
	return database.MediaUserRef{
		SystemID: r.systemID, Path: strings.TrimSuffix(container.ParentDir(r.path), "/"),
	}
}

// discSetState is what a disc shares with the rest of its set.
type discSetState struct {
	// userTags are the user flags of each disc of the set.
	userTags [][]database.TagInfo
	// folderHidden reports that the set's folder is hidden as a whole.
	folderHidden bool
}

// mergeFlags returns a disc's tags with the flags of its whole set.
func (s *discSetState) mergeFlags(discTags []database.TagInfo) []database.TagInfo {
	if s == nil {
		return discTags
	}
	return database.MergeDiscSetUserTags(discTags, s.userTags...)
}

// entryTags is mergeFlags for an entry that stands for the whole set, which
// is also hidden when the set's folder is.
func (s *discSetState) entryTags(discTags []database.TagInfo) []database.TagInfo {
	if s == nil {
		return discTags
	}
	merged := s.mergeFlags(discTags)
	if s.folderHidden && !mediaTagsHidden(merged) {
		merged = append(merged, hiddenDirectoryTag())
	}
	return merged
}

// discSetStates returns the state of the set each of rows is a disc of; rows
// that are not a disc of a set are absent. It reads no play history, since the
// rows keep their own disc. With flaggedOnly it looks only at folders that
// hold a flagged file. What it reads is kept in memory, so a page asked for
// again costs no query. It is optional enrichment: a failure is logged and
// leaves rows as they are.
func discSetStates(
	ctx context.Context, env *requests.RequestEnv, rows []discRow, flaggedOnly bool,
) map[discRow]*discSetState {
	if env == nil || env.Database == nil || env.Database.MediaDB == nil || env.Database.UserDB == nil {
		return nil
	}
	folders := make([]database.MediaUserRef, 0, len(rows))
	seen := make(map[database.MediaUserRef]struct{}, len(rows))
	for _, row := range rows {
		if !container.MayBeDisc(row.path) {
			continue
		}
		folder := row.folder()
		if _, dup := seen[folder]; dup || folder.Path == "" {
			continue
		}
		seen[folder] = struct{}{}
		folders = append(folders, folder)
	}
	if len(folders) == 0 {
		return nil
	}
	started := time.Now()
	states, err := readDiscSetStates(ctx, env, folders, flaggedOnly)
	if err != nil {
		log.Debug().Err(err).Msg("could not resolve disc sets")
		return nil
	}
	log.Debug().Int("folders", len(folders)).Int("discs", len(states)).
		Dur("duration", time.Since(started)).Msg("disc set enrichment timing")
	return states
}

func readDiscSetStates(
	ctx context.Context, env *requests.RequestEnv, folders []database.MediaUserRef, flaggedOnly bool,
) (map[discRow]*discSetState, error) {
	flags, err := env.Database.UserDB.MediaUserFlagsInFolders(folders)
	if err != nil {
		return nil, fmt.Errorf("failed to read folder flags: %w", err)
	}
	bySystem := make(map[string][]string)
	for _, folder := range folders {
		if flaggedOnly && len(flags[folder].Files) == 0 {
			continue
		}
		bySystem[folder.SystemID] = append(bySystem[folder.SystemID], folder.Path+"/")
	}

	states := make(map[discRow]*discSetState)
	for systemID, dirs := range bySystem {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("disc set lookup interrupted: %w", ctxErr)
		}
		found, err := env.Database.MediaDB.FindSystemDiscSets(ctx, systemID, dirs)
		if err != nil {
			return nil, fmt.Errorf("failed to find disc sets: %w", err)
		}
		for dir, discs := range found {
			folder := flags[database.MediaUserRef{SystemID: systemID, Path: strings.TrimSuffix(dir, "/")}]
			state := &discSetState{folderHidden: folder.Hidden}
			for i := range discs {
				if tags := folder.Files[discs[i].Path]; len(tags) > 0 {
					state.userTags = append(state.userTags, tags)
				}
				states[discRow{systemID: systemID, path: discs[i].Path}] = state
			}
		}
	}
	return states, nil
}

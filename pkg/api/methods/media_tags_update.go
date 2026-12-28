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
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/rs/zerolog/log"
)

// HandleMediaTagsUpdate adds or removes the mutable user tags on one indexed
// file, recording them in UserDB before updating the MediaDB tags, and returns
// the file's tags afterwards.
func HandleMediaTagsUpdate(env requests.RequestEnv) (any, error) { //nolint:gocritic // API handler shape
	started := time.Now()
	log.Info().Msg("received media tags update request")

	var params models.MediaTagsUpdateParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	if len(params.Add) == 0 && len(params.Remove) == 0 {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: add or remove is required")
	}
	mediaRef := mediaRefParam{
		MediaID: params.MediaID,
		System:  params.System,
		Path:    params.Path,
	}
	if err := validateMediaRef(mediaRef); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	add, err := parseMutableUserTags(params.Add)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid add tags: %w", err)
	}
	remove, err := parseMutableUserTags(params.Remove)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid remove tags: %w", err)
	}

	// Record changed preferences before their disposable projection. Adds win
	// over removes, matching UpdateMediaTags; unrelated flags stay intact, and
	// UserDB clears a flag the model forbids beside a requested one.
	changes, err := requestedUserFlagChanges(add, remove)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	if response, handled, dirErr := updateHiddenDirectory(&env, mediaRef, changes); handled || dirErr != nil {
		return response, dirErr
	}
	if response, handled, setErr := updateDiscSetFolder(&env, mediaRef, changes); handled || setErr != nil {
		return response, setErr
	}

	resolveStarted := time.Now()
	resolved, err := resolveMediaRefs(&env, []mediaRefParam{mediaRef})
	if err != nil {
		return nil, err
	}
	if len(resolved) != 1 || resolved[0].Err != nil || resolved[0].Row == nil {
		if len(resolved) == 1 && resolved[0].Err != nil {
			return nil, resolved[0].Err
		}
		return nil, models.ClientErrf(models.ErrorCategoryMediaNotFound, "media not found")
	}

	row := resolved[0].Row
	// A disc of a multi-disc folder shares the folder's preferences: what it
	// turns off, or clears by its opposite, is turned off on every disc.
	set, err := resolveDiscSetOf(&env, row.System.SystemID, row.System.DBID, row.Path)
	if err != nil {
		return nil, err
	}
	if set != nil {
		setTags, setErr := applyDiscSetFlags(&env, row.System.SystemID, set, row.Path, changes)
		if setErr != nil {
			return nil, setErr
		}
		log.Debug().Int64("mediaDBID", row.DBID).Int("discs", len(set.discs)).
			Dur("totalDuration", time.Since(started)).Msg("media tags update applied to disc set")
		return models.TagsResponse{Tags: setTags}, nil
	}
	resolveDuration := time.Since(resolveStarted)

	updateStarted := time.Now()
	projected, applyErr := database.ApplyMediaUserFlags(
		env.Context, env.Database, row.System.SystemID, row.Path, row.DBID, changes,
	)
	// The snapshot never inserts, so it is safe even when the write failed,
	// and it keeps the identity of a recorded flag when only the projection did.
	snapshotMediaUserIdentity(&env, row.System.SystemID, row.Path)
	if applyErr != nil {
		return nil, mediaWriteClientError(
			fmt.Errorf("failed to apply media user flags: %w", applyErr), database.MediaWriteOperationNone,
		)
	}
	updateDuration := time.Since(updateStarted)
	_, hiddenRequested := changes[database.MediaUserFlagHidden]
	_, hiddenProjected := projected[database.MediaUserFlagHidden]
	if (hiddenRequested || hiddenProjected) && env.State != nil {
		notifications.MediaVisibility(env.State.Notifications)
	}
	if syncedFlagChanged(changes) {
		env.State.NotifyLibraryStateChanged()
	}

	fetchStarted := time.Now()
	fileTags, err := env.Database.MediaDB.GetMediaTagsByMediaDBID(env.Context, row.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get media tags: %w", err)
	}
	titleTags, err := env.Database.MediaDB.GetMediaTitleTagsByMediaTitleDBID(env.Context, row.Title.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get media title tags: %w", err)
	}
	fetchDuration := time.Since(fetchStarted)

	log.Debug().
		Int64("mediaDBID", row.DBID).
		Dur("resolveDuration", resolveDuration).
		Dur("updateDuration", updateDuration).
		Dur("fetchDuration", fetchDuration).
		Dur("totalDuration", time.Since(started)).
		Msg("media tags update timing")

	return models.TagsResponse{Tags: append(fileTags, titleTags...)}, nil
}

// parseMutableUserTags parses a request's tag list, refusing search operators,
// deck membership and any tag a client may not set.
func parseMutableUserTags(rawTags []string) ([]database.MediaTagRef, error) {
	if len(rawTags) == 0 {
		return nil, nil
	}
	for _, raw := range rawTags {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, errors.New("tag cannot be empty")
		}
		if strings.HasPrefix(trimmed, "+") || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "~") {
			return nil, fmt.Errorf("tag operators are not allowed for mutation: %q", raw)
		}
	}

	parsed, err := filters.ParseTagFilters(rawTags)
	if err != nil {
		return nil, fmt.Errorf("failed to parse tag filters: %w", err)
	}
	refs := make([]database.MediaTagRef, 0, len(parsed))
	for _, tag := range parsed {
		if tag.Type == string(tags.TagTypeUser) {
			if _, isDeck := tags.ParseDeckTag(tags.TagValue(tag.Value)); isDeck {
				return nil, errors.New("deck membership is managed through the decks methods")
			}
		}
		if tag.Type != string(tags.TagTypeUser) || !tags.IsMutableUserTag(tags.TagValue(tag.Value)) {
			return nil, fmt.Errorf("only these user tags can be mutated: %s", mutableUserTagList())
		}
		refs = append(refs, database.MediaTagRef{Type: tag.Type, Tag: tag.Value})
	}

	return refs, nil
}

// mutableUserTagList names the settable user tags for error messages.
func mutableUserTagList() string {
	names := make([]string, 0, len(tags.MutableUserTags))
	for _, v := range tags.MutableUserTags {
		names = append(names, string(tags.TagTypeUser)+":"+string(v))
	}
	return strings.Join(names, ", ")
}

// updateHiddenDirectory handles a request that hides or unhides a folder: a
// system and path that name no indexed file but do hold indexed media, with
// user:hidden as the only change. The hide is recorded against the folder's
// path, never against the files under it. handled is false for every other
// request, which then resolves to one media item as before; that includes a
// folder given any other tag, which still means its single launch target.
func updateHiddenDirectory(
	env *requests.RequestEnv, ref mediaRefParam, changes map[database.MediaUserFlag]bool,
) (response any, handled bool, err error) {
	hidden, onlyHidden := changes[database.MediaUserFlagHidden]
	if ref.MediaID != nil || !onlyHidden || len(changes) != 1 {
		return nil, false, nil
	}
	system, err := env.Database.MediaDB.FindSystemBySystemID(ref.System)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to resolve system: %w", err)
	}
	// Media paths are stored canonically, so a trailing slash or a backslash
	// in the request must not make an indexed file look like a folder.
	dirPath := pathutil.CanonicalMediaPath(ref.Path)
	exact, err := env.Database.MediaDB.FindMediaBySystemAndPaths(env.Context, system.DBID, []string{dirPath})
	if err != nil {
		return nil, false, fmt.Errorf("failed to find media: %w", err)
	}
	if _, isMedia := exact[dirPath]; isMedia {
		return nil, false, nil
	}

	isDir, err := env.Database.MediaDB.HasMediaUnderDirectory(env.Context, system.DBID, dirPath)
	if err != nil {
		return nil, false, fmt.Errorf("failed to probe directory: %w", err)
	}
	if !isDir {
		// A hidden path that has since left the index can still be unhidden.
		stored, found, readErr := env.Database.UserDB.GetMediaUserData(system.SystemID, dirPath)
		if readErr != nil {
			return nil, false, fmt.Errorf("failed to read media user data: %w", readErr)
		}
		isDir = !hidden && found && stored.IsHidden
	}
	if !isDir {
		return nil, false, nil
	}
	if hidden && !hiddenDirectoryIsListed(env, dirPath) {
		return nil, true, models.ClientErrf(
			models.ErrorCategoryInvalidParams, "folder is not inside a library folder: %s", ref.Path,
		)
	}

	changed, err := database.ApplyDirectoryHidden(env.Context, env.Database, system.SystemID, dirPath, hidden)
	if err != nil {
		return nil, true, mediaWriteClientError(
			fmt.Errorf("failed to apply hidden directory: %w", err), database.MediaWriteOperationNone,
		)
	}
	if changed && env.State != nil {
		notifications.MediaVisibility(env.State.Notifications)
	}
	log.Debug().Str("system", system.SystemID).Str("path", dirPath).Bool("hidden", hidden).
		Msg("media tags update applied to directory")
	folderTags := make([]database.TagInfo, 0, 1)
	if hidden {
		folderTags = append(folderTags, hiddenDirectoryTag())
	}
	return models.TagsResponse{Tags: folderTags}, true, nil
}

// updateDiscSetFolder handles a request that names a multi-disc folder by its
// path with a change other than user:hidden alone. The folder's preferences
// are its discs': a flag turned on goes to the disc the folder launches
// unless one already holds it, and a flag turned off is turned off on all.
// A user:hidden in the same request hides the folder itself, as it would on
// its own. handled is false for any other request.
func updateDiscSetFolder(
	env *requests.RequestEnv, ref mediaRefParam, changes map[database.MediaUserFlag]bool,
) (response any, handled bool, err error) {
	if ref.MediaID != nil {
		return nil, false, nil
	}
	system, err := env.Database.MediaDB.FindSystemBySystemID(ref.System)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to resolve system: %w", err)
	}
	dirPath := pathutil.CanonicalMediaPath(ref.Path)
	exact, err := env.Database.MediaDB.FindMediaBySystemAndPaths(env.Context, system.DBID, []string{dirPath})
	if err != nil {
		return nil, false, fmt.Errorf("failed to find media: %w", err)
	}
	if _, isMedia := exact[dirPath]; isMedia {
		return nil, false, nil
	}
	childDir := strings.TrimSuffix(dirPath, "/") + "/"
	sets, err := resolveDiscSets(env, system.SystemID, system.DBID, []string{childDir})
	if err != nil {
		return nil, false, err
	}
	set := sets[childDir]
	if set == nil {
		return nil, false, nil
	}

	setChanges := make(map[database.MediaUserFlag]bool, len(changes))
	for flag, value := range changes {
		if flag != database.MediaUserFlagHidden {
			setChanges[flag] = value
		}
	}
	hidden, hiddenRequested := changes[database.MediaUserFlagHidden]
	if hiddenRequested {
		hiddenOnly := map[database.MediaUserFlag]bool{database.MediaUserFlagHidden: hidden}
		if _, _, dirErr := updateHiddenDirectory(env, ref, hiddenOnly); dirErr != nil {
			return nil, true, dirErr
		}
	}
	setTags, err := applyDiscSetFlags(env, system.SystemID, set, set.alias.Row.Path, setChanges)
	if err != nil {
		return nil, true, err
	}
	if hiddenRequested && hidden && !mediaTagsHidden(setTags) {
		setTags = append(setTags, hiddenDirectoryTag())
	}
	log.Debug().Str("system", system.SystemID).Str("path", dirPath).Int("discs", len(set.discs)).
		Msg("media tags update applied to disc set folder")
	return models.TagsResponse{Tags: setTags}, true, nil
}

// applyDiscSetFlags records changes for a disc set, with launchPath taking a
// flag no disc holds yet, and returns the tags the set's entry shows: the
// launch disc's own with the user flags of every disc.
func applyDiscSetFlags(
	env *requests.RequestEnv,
	systemID string,
	set *discSet,
	launchPath string,
	changes map[database.MediaUserFlag]bool,
) ([]database.TagInfo, error) {
	var projected map[database.MediaUserFlag]bool
	if len(changes) > 0 {
		var applyErr error
		projected, applyErr = database.ApplyMediaUserFlagsToSet(
			env.Context, env.Database, systemID, set.members(), launchPath, changes,
		)
		// The snapshot never inserts, so it is safe even when the write failed.
		for i := range set.discs {
			snapshotMediaUserIdentity(env, systemID, set.discs[i].Path)
		}
		if applyErr != nil {
			return nil, mediaWriteClientError(
				fmt.Errorf("failed to apply media user flags: %w", applyErr), database.MediaWriteOperationNone,
			)
		}
	}
	_, hiddenRequested := changes[database.MediaUserFlagHidden]
	_, hiddenProjected := projected[database.MediaUserFlagHidden]
	if (hiddenRequested || hiddenProjected) && env.State != nil {
		notifications.MediaVisibility(env.State.Notifications)
	}
	if syncedFlagChanged(changes) && env.State != nil {
		env.State.NotifyLibraryStateChanged()
	}

	launch := slices.IndexFunc(set.discs, func(m database.Media) bool { return m.Path == launchPath })
	if launch < 0 {
		return nil, errors.New("launch disc is not one of the set's discs")
	}
	discTags, err := env.Database.MediaDB.GetMediaTagsByMediaDBIDs(env.Context, set.mediaDBIDs())
	if err != nil {
		return nil, fmt.Errorf("failed to get media tags: %w", err)
	}
	titleTags, err := env.Database.MediaDB.GetMediaTitleTagsByMediaTitleDBID(
		env.Context, set.discs[launch].MediaTitleDBID,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get media title tags: %w", err)
	}
	all := make([][]database.TagInfo, 0, len(set.discs))
	for i := range set.discs {
		all = append(all, discTags[set.discs[i].DBID])
	}
	merged := database.MergeDiscSetUserTags(discTags[set.discs[launch].DBID], all...)
	return append(merged, titleTags...), nil
}

// hiddenDirectoryIsListed reports whether a browse lists dirPath as an entry
// of its parent: a folder below one of the library's own folders. Those
// folders and everything above them hold indexed media as well, but nothing
// lists them, so a hide there would have no entry to be undone from. A virtual
// path has no such folder above it and is left to the index.
func hiddenDirectoryIsListed(env *requests.RequestEnv, dirPath string) bool {
	if strings.Contains(dirPath, "://") {
		return true
	}
	for _, root := range browseRootDirs(env) {
		if helpers.PathHasPrefix(dirPath, root) &&
			helpers.NormalizePathForComparison(dirPath) != helpers.NormalizePathForComparison(root) {
			return true
		}
	}
	return false
}

// hiddenDirectoryTag is how a hidden folder reports its state: the tag a
// hidden file carries.
func hiddenDirectoryTag() database.TagInfo {
	return database.TagInfo{Type: string(tags.TagTypeUser), Tag: string(tags.TagUserHidden)}
}

// requestedUserFlagChanges turns parsed add and remove tag lists into the
// flag changes to record. Adds win over removes. A request that adds both
// sides of a forbidden pair is contradictory and refused; adding one side
// alone is how a client switches a reaction, and UserDB clears the other.
func requestedUserFlagChanges(add, remove []database.MediaTagRef) (map[database.MediaUserFlag]bool, error) {
	changes := make(map[database.MediaUserFlag]bool, len(add)+len(remove))
	for _, tag := range remove {
		changes[database.MediaUserFlag(tag.Tag)] = false
	}
	for _, tag := range add {
		changes[database.MediaUserFlag(tag.Tag)] = true
	}
	if changes[database.MediaUserFlagDisliked] {
		if changes[database.MediaUserFlagLiked] {
			return nil, errors.New("a game cannot be liked and disliked at once")
		}
		if changes[database.MediaUserFlagFavorite] {
			return nil, errors.New("a favorite cannot be disliked")
		}
	}
	return changes, nil
}

// syncedFlagChanged reports whether a change touches a flag Library sync
// carries; hidden stays on the device.
func syncedFlagChanged(changes map[database.MediaUserFlag]bool) bool {
	for flag := range changes {
		if !tags.IsLocalOnlyUserTag(tags.TagValue(flag)) {
			return true
		}
	}
	return false
}

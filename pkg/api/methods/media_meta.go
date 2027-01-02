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
	"slices"
	"sort"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

// HandleMediaMeta returns the full metadata graph for a single Media record:
// the Media itself, its parent MediaTitle, System, level-separated Tags, and
// level-separated Properties. Binary payloads are not included; use media.image
// to fetch image bytes.
//
//nolint:gocritic // RequestEnv is copied once at the API handler boundary.
func HandleMediaMeta(env requests.RequestEnv) (result any, resultErr error) {
	started := time.Now()
	batch := false
	itemCount := 0
	defer func() {
		log.Debug().
			Dur("duration", time.Since(started)).
			Bool("batch", batch).
			Int("itemCount", itemCount).
			Bool("ok", resultErr == nil).
			Msg("media.meta handler timing")
	}()

	params, err := parseMediaRequest(env.Params, maxMediaMetaBatchItems)
	if err != nil {
		return nil, err
	}
	batch = params.Batch
	itemCount = len(params.Items)
	if !params.Batch && params.Items[0].MediaID == nil {
		return handleMediaMetaSinglePath(&env, params.Items[0], params.IncludeLauncher)
	}

	resolved, err := resolveMediaRefs(&env, params.Items)
	if err != nil {
		return nil, err
	}
	if !params.Batch && resolved[0].Err != nil {
		return nil, resolved[0].Err
	}

	mediaIDs, titleIDs := uniqueMediaAndTitleIDs(resolved)
	if params.Batch && len(mediaIDs) == 0 {
		return buildMediaMetaBatchErrorResponse(resolved), nil
	}

	db := env.Database.MediaDB
	mediaTagsByID, err := db.GetMediaTagsByMediaDBIDs(env.Context, mediaIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get media tags: %w", err)
	}
	titleTags, err := db.GetMediaTitleTagsByMediaTitleDBIDs(env.Context, titleIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get title tags: %w", err)
	}
	mediaPropsByID, err := db.GetMediaPropertyMetadataByMediaDBIDs(env.Context, mediaIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get media property metadata: %w", err)
	}
	titleProps, err := db.GetMediaTitlePropertyMetadataByMediaTitleDBIDs(env.Context, titleIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get title property metadata: %w", err)
	}
	zapScripts, err := db.GetTitleZapScriptsByMediaDBIDs(env.Context, mediaIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get media zapscripts: %w", err)
	}

	discSets := metaDiscSets(&env, resolved)

	if !params.Batch {
		mediaTags := mediaTagsByID[resolved[0].Row.DBID]
		mediaProps := mediaPropsByID[resolved[0].Row.DBID]
		ids, metaErr := equivalentMediaIDs(&env, resolved[0].Row)
		if metaErr != nil {
			return nil, metaErr
		}
		if len(ids) > 1 {
			mediaTags, mediaProps, metaErr = mergedMediaMeta(&env, resolved[0].Row)
			if metaErr != nil {
				return nil, metaErr
			}
		}
		directoryProps, metaErr := mediaMetaDirectoryProps(&env, params.Items[0], resolved[0].Row)
		if metaErr != nil {
			return nil, metaErr
		}
		response := buildMediaMetaResponse(
			&env, resolved[0].Row, zapScripts[resolved[0].Row.DBID],
			mediaTags, titleTags[resolved[0].Row.Title.DBID],
			mediaProps, titleProps[resolved[0].Row.Title.DBID], directoryProps,
			discSets[metaDiscRow(resolved[0].Row)],
		)
		if params.IncludeLauncher {
			setMediaMetaLaunchers(&env, resolved[0].Row, &response.Media)
		}
		return response, nil
	}

	items := make([]models.MediaMetaBatchItemResponse, len(resolved))
	for i, item := range resolved {
		if item.Err != nil {
			items[i] = batchItemError(item.Err)
			continue
		}
		mediaTags := mediaTagsByID[item.Row.DBID]
		mediaProps := mediaPropsByID[item.Row.DBID]
		ids, metaErr := equivalentMediaIDs(&env, item.Row)
		if metaErr != nil {
			return nil, metaErr
		}
		if len(ids) > 1 {
			mediaTags, mediaProps, metaErr = mergedMediaMeta(&env, item.Row)
			if metaErr != nil {
				return nil, metaErr
			}
		}
		directoryProps, metaErr := mediaMetaDirectoryProps(&env, params.Items[i], item.Row)
		if metaErr != nil {
			return nil, metaErr
		}
		response := buildMediaMetaResponse(
			&env, item.Row, zapScripts[item.Row.DBID],
			mediaTags, titleTags[item.Row.Title.DBID],
			mediaProps, titleProps[item.Row.Title.DBID], directoryProps,
			discSets[metaDiscRow(item.Row)],
		)
		items[i].Media = &response.Media
	}
	return models.MediaMetaBatchResponse{Items: items}, nil
}

func metaDiscRow(row *database.MediaFullRow) discRow {
	return discRow{systemID: row.System.SystemID, path: row.Path}
}

// metaDiscSets resolves which of the items are a disc of a multi-disc folder.
func metaDiscSets(env *requests.RequestEnv, items []resolvedMediaItem) map[discRow]*discSetState {
	rows := make([]discRow, 0, len(items))
	for i := range items {
		if items[i].Err == nil && items[i].Row != nil && !items[i].Row.IsMissing {
			rows = append(rows, metaDiscRow(items[i].Row))
		}
	}
	ctx, cancel := optionalDBEnrichmentContext(env.Context)
	defer cancel()
	return discSetStates(ctx, env, rows, false)
}

func buildMediaMetaBatchErrorResponse(resolved []resolvedMediaItem) models.MediaMetaBatchResponse {
	items := make([]models.MediaMetaBatchItemResponse, len(resolved))
	for i, item := range resolved {
		if item.Err == nil {
			continue
		}
		items[i] = batchItemError(item.Err)
	}
	return models.MediaMetaBatchResponse{Items: items}
}

// batchItemError is the batch response item of an item that failed.
func batchItemError(err error) models.MediaMetaBatchItemResponse {
	errText := err.Error()
	category := models.ErrorCategoryOf(err)
	return models.MediaMetaBatchItemResponse{Error: &errText, ErrorCategory: &category}
}

func mergedMediaMeta(
	env *requests.RequestEnv,
	row *database.MediaFullRow,
) ([]database.TagInfo, []database.MediaProperty, error) {
	ids, err := equivalentMediaIDs(env, row)
	if err != nil {
		return nil, nil, err
	}
	if len(ids) == 1 {
		mediaTags, tagsErr := env.Database.MediaDB.GetMediaTagsByMediaDBID(env.Context, row.DBID)
		if tagsErr != nil {
			return nil, nil, fmt.Errorf("failed to get media tags: %w", tagsErr)
		}
		mediaProps, propsErr := env.Database.MediaDB.GetMediaPropertyMetadata(env.Context, row.DBID)
		if propsErr != nil {
			return nil, nil, fmt.Errorf("failed to get media property metadata: %w", propsErr)
		}
		return mediaTags, mediaProps, nil
	}

	mediaTagsByID, err := env.Database.MediaDB.GetMediaTagsByMediaDBIDs(env.Context, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get media tags: %w", err)
	}
	mediaPropsByID, err := env.Database.MediaDB.GetMediaPropertyMetadataByMediaDBIDs(env.Context, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get media property metadata: %w", err)
	}

	aliasTags := make([][]database.TagInfo, 0, len(ids)-1)
	aliasProps := make([][]database.MediaProperty, 0, len(ids)-1)
	for _, id := range ids[1:] {
		aliasTags = append(aliasTags, mediaTagsByID[id])
		aliasProps = append(aliasProps, mediaPropsByID[id])
	}
	return mergeMediaTags(mediaTagsByID[row.DBID], aliasTags...),
		mergeMediaProperties(mediaPropsByID[row.DBID], aliasProps...), nil
}

func handleMediaMetaSinglePath(env *requests.RequestEnv, ref mediaRefParam, includeLauncher bool) (any, error) {
	db := env.Database.MediaDB
	row, err := resolveMediaBySystemAndPath(env, ref.System, ref.Path)
	if err != nil {
		return nil, err
	}

	ids, err := equivalentMediaIDs(env, row)
	if err != nil {
		return nil, err
	}
	mediaTags, err := db.GetMediaTagsByMediaDBID(env.Context, row.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get media tags: %w", err)
	}
	if len(ids) > 1 {
		mediaTagsByID, tagsErr := db.GetMediaTagsByMediaDBIDs(env.Context, ids[1:])
		if tagsErr != nil {
			return nil, fmt.Errorf("failed to get media tags: %w", tagsErr)
		}
		aliasTags := make([][]database.TagInfo, 0, len(ids)-1)
		for _, id := range ids[1:] {
			aliasTags = append(aliasTags, mediaTagsByID[id])
		}
		mediaTags = mergeMediaTags(mediaTags, aliasTags...)
	}
	titleTags, err := db.GetMediaTitleTagsByMediaTitleDBID(env.Context, row.Title.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get title tags: %w", err)
	}
	mediaProps, err := db.GetMediaPropertyMetadata(env.Context, row.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get media property metadata: %w", err)
	}
	if len(ids) > 1 {
		mediaPropsByID, propsErr := db.GetMediaPropertyMetadataByMediaDBIDs(env.Context, ids[1:])
		if propsErr != nil {
			return nil, fmt.Errorf("failed to get media property metadata: %w", propsErr)
		}
		aliasProps := make([][]database.MediaProperty, 0, len(ids)-1)
		for _, id := range ids[1:] {
			aliasProps = append(aliasProps, mediaPropsByID[id])
		}
		mediaProps = mergeMediaProperties(mediaProps, aliasProps...)
	}
	titleProps, err := db.GetMediaTitlePropertyMetadata(env.Context, row.Title.DBID)
	if err != nil {
		return nil, fmt.Errorf("failed to get title property metadata: %w", err)
	}

	zapScripts, err := db.GetTitleZapScriptsByMediaDBIDs(env.Context, []int64{row.DBID})
	if err != nil {
		return nil, fmt.Errorf("failed to get media zapscripts: %w", err)
	}
	directoryProps, err := mediaMetaDirectoryProps(env, ref, row)
	if err != nil {
		return nil, err
	}

	response := buildMediaMetaResponse(
		env, row, zapScripts[row.DBID], mediaTags, titleTags, mediaProps, titleProps, directoryProps,
		metaDiscSets(env, []resolvedMediaItem{{Row: row}})[metaDiscRow(row)],
	)
	if includeLauncher {
		setMediaMetaLaunchers(env, row, &response.Media)
	}
	return response, nil
}

// setMediaMetaLaunchers adds the launcher a launch of row would use now and
// the one it would use without the row's own override. Choosing one asks every
// launcher about the path and may read the media file, so only a single
// request that wants them gets them.
func setMediaMetaLaunchers(env *requests.RequestEnv, row *database.MediaFullRow, media *models.MediaMetaMediaResponse) {
	if env.Platform == nil || env.Config == nil {
		return
	}
	media.Launcher = mediaMetaLauncher(env, row, row.DBID)
	media.DefaultLauncher = media.Launcher
	if media.LauncherOverride != nil {
		// Without the row's ID the choice never sees its override.
		media.DefaultLauncher = mediaMetaLauncher(env, row, 0)
	}
}

func mediaMetaLauncher(
	env *requests.RequestEnv, row *database.MediaFullRow, mediaDBID int64,
) *models.MediaMetaLauncher {
	launcher, ok := zapscript.PreviewLauncher(
		env.Context, env.Platform, env.Config, env.Database, row.System.SystemID, row.Path, mediaDBID,
	)
	if !ok {
		return nil
	}
	return &models.MediaMetaLauncher{
		ID:   launcher.ID,
		Name: launcherName(&launcher),
		Runs: platforms.DescribeLauncher(env.Platform, env.Config, &launcher, row.Path).Runs,
	}
}

// mediaMetaDirectoryProps returns the directory's own properties when ref
// names a directory rather than the media row it resolved to, so the image
// types media.image serves for that directory are listed.
func mediaMetaDirectoryProps(
	env *requests.RequestEnv,
	ref mediaRefParam,
	row *database.MediaFullRow,
) ([]database.MediaProperty, error) {
	if ref.Path == "" || pathutil.CanonicalMediaPath(row.Path) == pathutil.CanonicalMediaPath(ref.Path) {
		return nil, nil
	}
	props, err := env.Database.MediaDB.GetDirectoryProperties(env.Context, row.System.DBID, ref.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to get directory properties: %w", err)
	}
	return props, nil
}

func buildMediaMetaResponse(
	env *requests.RequestEnv,
	row *database.MediaFullRow,
	zapScript string,
	mediaTags []database.TagInfo,
	titleTags []database.TagInfo,
	mediaProps []database.MediaProperty,
	titleProps []database.MediaProperty,
	directoryProps []database.MediaProperty,
	discSet *discSetState,
) models.MediaMetaResponse {
	var secondarySlug *string
	if row.Title.SecondarySlug.Valid {
		secondarySlug = &row.Title.SecondarySlug.String
	}
	// Guard nil slices so they marshal to [] not null. The grouped tag scanner
	// omits DBIDs with zero tags from its map, so callers may receive nil from
	// a map lookup when no tags exist.
	if mediaTags == nil {
		mediaTags = []database.TagInfo{}
	}
	mediaTags = discSet.entryTags(mediaTags)
	if titleTags == nil {
		titleTags = []database.TagInfo{}
	}

	versionArtwork, titleArtwork := mediaArtworkOverrides(env, row)
	if len(versionArtwork) != 0 {
		mediaProps = slices.Concat(mediaProps, versionArtwork)
	}
	if len(titleArtwork) != 0 {
		titleProps = slices.Concat(titleProps, titleArtwork)
	}
	properties := mapMediaProperties(mediaProps)
	launcherOverride := mediaLauncherOverride(properties)
	titleProperties := mapMediaProperties(titleProps)

	return models.MediaMetaResponse{Media: models.MediaMetaMediaResponse{
		Path:                row.Path,
		RelPath:             mediaResponseRelativePath(env, row.System.SystemID, row.Path),
		ZapScript:           zapScript,
		ParentDir:           row.ParentDir,
		IsMissing:           row.IsMissing,
		MultiDisc:           discSet != nil,
		Tags:                mediaTags,
		Properties:          properties,
		LauncherOverride:    launcherOverride,
		AvailableImageTypes: availableImageTypes(slices.Concat(mediaProps, directoryProps)),
		UserEdited:          takeUserEditedFields(properties),
		Title: models.MediaMetaTitleResponse{
			UserEdited:          takeUserEditedFields(titleProperties),
			Slug:                row.Title.Slug,
			SecondarySlug:       secondarySlug,
			Name:                row.Title.Name,
			SlugLength:          row.Title.SlugLength,
			SlugWordCount:       row.Title.SlugWordCount,
			AvailableImageTypes: availableImageTypes(titleProps),
			System: models.MediaMetaSystemResponse{
				ID:   row.System.SystemID,
				Name: row.System.Name,
			},
			Tags:       titleTags,
			Properties: titleProperties,
		},
	}}
}

func mediaLauncherOverride(props map[string]models.MediaMetaPropertyItem) *string {
	item, ok := props[launcherOverridePropertyTypeTag()]
	if !ok || item.Text == "" {
		return nil
	}
	return &item.Text
}

func availableImageTypes(props []database.MediaProperty) []string {
	typesByTag := make(map[string]string, len(imageTypeTags))
	for imageType, typeTag := range imageTypeTags {
		typesByTag[typeTag] = imageType
	}

	seen := make(map[string]struct{})
	for _, p := range props {
		if imageType, ok := typesByTag[p.TypeTag]; ok {
			seen[imageType] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return []string{}
	}

	result := make([]string, 0, len(seen))
	for _, imageType := range defaultImageTypes {
		if _, ok := seen[imageType]; ok {
			result = append(result, imageType)
			delete(seen, imageType)
		}
	}

	remaining := make([]string, 0, len(seen))
	for imageType := range seen {
		remaining = append(remaining, imageType)
	}
	sort.Strings(remaining)
	return append(result, remaining...)
}

// mapMediaProperties converts a []database.MediaProperty slice into a map keyed
// by TypeTag (e.g. "property:description"). Binary payloads are not included.
func mapMediaProperties(props []database.MediaProperty) map[string]models.MediaMetaPropertyItem {
	m := make(map[string]models.MediaMetaPropertyItem, len(props))
	for _, p := range props {
		contentType := mediaContentType(p.ContentType, p.Text)
		item := models.MediaMetaPropertyItem{
			Text:        p.Text,
			ContentType: contentType,
			Extension:   mediaContentExtension(contentType, p.Text),
			BlobSize:    p.BlobSize,
		}
		m[p.TypeTag] = item
	}
	return m
}

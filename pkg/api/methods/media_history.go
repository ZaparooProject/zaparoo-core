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
	"encoding/json"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/internal/apidiag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/rs/zerolog/log"
)

const defaultMediaHistoryLimit = 25

func HandleMediaHistory(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	limit := defaultMediaHistoryLimit
	var lastID int64
	var systemIDs []string
	var distinctMedia bool

	if len(env.Params) > 0 {
		var params models.MediaHistoryParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}
		if err := validation.DefaultValidator.Validate(&params); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}

		if params.Limit != nil {
			limit = *params.Limit
		}
		if params.DistinctMedia != nil {
			distinctMedia = *params.DistinctMedia
		}
		if params.Cursor != nil {
			cursor, err := decodeCursor(*params.Cursor)
			if err != nil {
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid cursor: %w", err)
			}
			if cursor != nil {
				lastID = *cursor
			}
		}

		if params.Systems != nil && len(*params.Systems) > 0 {
			fuzzy := params.FuzzySystem != nil && *params.FuzzySystem
			systems, err := resolveSystems(*params.Systems, fuzzy)
			if err != nil {
				return nil, err
			}
			systemIDs = make([]string, len(systems))
			for i, sys := range systems {
				systemIDs[i] = sys.ID
			}
		}
	}

	// Fetch one extra to detect next page.
	queryStarted := time.Now()
	var entries []database.MediaHistoryEntry
	var err error
	if distinctMedia {
		entries, err = env.Database.UserDB.GetDistinctMediaHistory(env.Context, systemIDs, lastID, limit+1)
	} else {
		entries, err = env.Database.UserDB.GetMediaHistory(systemIDs, lastID, limit+1)
	}
	if err != nil {
		if !apidiag.IsContextFailure(env.Context, err) {
			log.Error().Err(err).Bool("distinctMedia", distinctMedia).Msg("error getting media history")
		}
		return nil, fmt.Errorf("error getting media history: %w", err)
	}
	queryElapsed := time.Since(queryStarted)

	hasNextPage := len(entries) > limit
	if hasNextPage {
		entries = entries[:limit]
	}
	mediaRefs := make([]mediaPathRef, 0, len(entries))
	identityRefs := make([]identityRef, 0, len(entries))
	for i := range entries {
		ref := mediaPathRef{
			SystemID: entries[i].SystemID,
			Path:     entries[i].MediaPath,
		}
		mediaRefs = append(mediaRefs, ref)
		identityRefs = append(identityRefs, identityRef{Ref: ref, Identity: entries[i].MediaIdentity})
	}
	enrichStarted := time.Now()
	mediaIDs := make(map[mediaPathRef]int64)
	coverStatuses := make(map[int64]bool)
	// Unknown must remain true in the response so clients do not suppress a
	// valid image request merely because optional enrichment timed out.
	coverStatusesKnown := false
	var tagsByID map[int64][]database.TagInfo
	var coverColors map[int64]string
	var zapScripts map[int64]string
	var discSets map[mediaPathRef]*discSetState
	tagsKnown := false
	enrichCtx, cancelEnrichment := optionalDBEnrichmentContext(env.Context)
	defer cancelEnrichment()

	mediaRows, enrichErr := resolveMediaPathIDs(enrichCtx, env.Database.MediaDB, mediaRefs)
	if enrichErr != nil {
		log.Debug().Err(enrichErr).Msg("could not enrich media history from media database")
	} else {
		addMediaIdentityMatches(&env, mediaRows, identityRefs)
		// Identity matching may have used up the path lookup's deadline, so
		// the batch lookups get their own; indexed entries keep their metadata.
		batchCtx, cancelBatch := optionalDBEnrichmentContext(env.Context)
		defer cancelBatch()
		var resolvedRefs []database.MediaRef
		mediaIDs, resolvedRefs = resolvedMediaRefs(mediaRefs, mediaRows)
		if len(resolvedRefs) == 0 {
			coverStatusesKnown = true
		} else {
			resolvedCoverStatuses, coverErr := env.Database.MediaDB.GetMediaCoverStatus(batchCtx, resolvedRefs)
			if coverErr != nil {
				log.Debug().Err(coverErr).Msg("could not enrich media history cover status")
			} else {
				coverStatuses = resolvedCoverStatuses
				coverStatusesKnown = true
			}
		}
		tagsByID, tagsKnown = mediaTagsByRefs(batchCtx, env.Database.MediaDB, resolvedRefs)
		zapScripts = mediaTitleZapScripts(batchCtx, env.Database.MediaDB, resolvedRefs)
		coverIDs := make([]int64, 0, len(resolvedRefs))
		for _, ref := range resolvedRefs {
			coverIDs = append(coverIDs, ref.MediaDBID)
		}
		coverColors = mediaCoverColors(batchCtx, env.Database.MediaDB, coverIDs)
		discSets = historyDiscSets(batchCtx, &env, mediaRefs, mediaRows)
	}
	enrichElapsed := time.Since(enrichStarted)

	buildStarted := time.Now()
	live := liveMediaSession(env.State)
	liveApplied := false
	responseEntries := make([]models.MediaHistoryResponseEntry, 0, len(entries))
	for i := range entries {
		entry := &entries[i]
		startedAt := entry.StartTime.Format(time.RFC3339)
		ref := mediaPathRef{SystemID: entry.SystemID, Path: entry.MediaPath}

		var endedAt *string
		if entry.EndTime != nil {
			formatted := entry.EndTime.Format(time.RFC3339)
			endedAt = &formatted
		}
		mediaID := mediaIDs[ref]
		hasCover := true
		if coverStatusesKnown {
			hasCover = coverStatuses[mediaID]
		}

		responseEntries = append(responseEntries, models.MediaHistoryResponseEntry{
			MediaID:           mediaID,
			RelPath:           mediaResponseRelativePath(&env, entry.SystemID, entry.MediaPath),
			ZapScript:         zapScripts[mediaID],
			HasCover:          hasCover,
			CoverColor:        coverColors[mediaID],
			SystemID:          entry.SystemID,
			SystemName:        entry.SystemName,
			MediaName:         entry.MediaName,
			MediaPath:         entry.MediaPath,
			LauncherID:        entry.LauncherID,
			StartedAt:         startedAt,
			EndedAt:           endedAt,
			PlayTime:          historyPlayTime(entry, live, &liveApplied),
			SessionSource:     entry.SessionSource,
			SessionConfidence: entry.SessionConfidence,
			Tags:              historyEntryTags(mediaEntryTags(tagsKnown, mediaID, tagsByID), discSets[ref]),
			MultiDisc:         discSets[ref] != nil,
		})
	}

	log.Debug().
		Int("entries", len(responseEntries)).
		Int("taggedMedia", len(tagsByID)).
		Bool("distinctMedia", distinctMedia).
		Dur("queryDuration", queryElapsed).
		Dur("enrichDuration", enrichElapsed).
		Dur("buildDuration", time.Since(buildStarted)).
		Msg("media history handler step timing")

	var pagination *models.PaginationInfo
	if len(responseEntries) > 0 {
		var nextCursor *string
		if hasNextPage {
			lastEntry := entries[len(entries)-1]
			cursorStr, cursorErr := encodeCursor(lastEntry.DBID)
			if cursorErr != nil {
				log.Error().Err(cursorErr).Msg("failed to encode next cursor")
				return nil, fmt.Errorf("failed to generate next page cursor: %w", cursorErr)
			}
			nextCursor = &cursorStr
		}

		pagination = &models.PaginationInfo{
			NextCursor:  nextCursor,
			HasNextPage: hasNextPage,
			PageSize:    limit,
		}
	}

	return models.MediaHistoryResponse{
		Entries:    responseEntries,
		Pagination: pagination,
	}, nil
}

// activeMediaSessionSource is the SessionSource of rows Core's own media
// tracker records.
const activeMediaSessionSource = "active_media"

// liveMediaSession is the media running now with its play time so far, or
// nil. A running session's row only gets its play time committed when play
// sync uploads it (the play heartbeat file covers power loss), so the row
// alone can lag the session by its whole length.
func liveMediaSession(st *state.State) *database.LiveMediaSession {
	if st == nil {
		return nil
	}
	active := st.ActiveMedia()
	if active == nil || active.Started.IsZero() {
		return nil
	}
	// Started carries a monotonic reading, so a wall-clock jump such as a
	// MiSTer's first NTP sync cannot inflate this.
	return &database.LiveMediaSession{
		SystemID:  active.SystemID,
		MediaPath: active.Path,
		PlayTime:  max(0, int(time.Since(active.Started).Seconds())),
	}
}

// historyPlayTime is an entry's play time, counting up to now for the running
// session. Entries come newest first and only one tracked session is open at
// a time, so the first open row for the live media is the running one;
// applied marks it taken. The row's StartTime is not compared: timestamp
// healing rewrites it after a MiSTer's first NTP sync.
func historyPlayTime(entry *database.MediaHistoryEntry, live *database.LiveMediaSession, applied *bool) int {
	if live == nil || *applied || entry.EndTime != nil ||
		(entry.SessionSource != "" && entry.SessionSource != activeMediaSessionSource) ||
		entry.SystemID != live.SystemID || entry.MediaPath != live.MediaPath {
		return entry.PlayTime
	}
	*applied = true
	return max(entry.PlayTime, live.PlayTime)
}

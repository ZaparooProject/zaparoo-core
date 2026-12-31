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
	"github.com/rs/zerolog/log"
)

//nolint:gocritic // single-use parameter in API handler
func HandleMediaHistoryTop(env requests.RequestEnv) (any, error) {
	limit := defaultMediaHistoryLimit
	var systemIDs []string
	var since *time.Time

	if len(env.Params) > 0 {
		var params models.MediaHistoryTopParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}
		if err := validation.DefaultValidator.Validate(&params); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}

		if params.Limit != nil {
			limit = *params.Limit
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

		if params.Since != nil {
			t, err := time.Parse(time.RFC3339, *params.Since)
			if err != nil {
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid since timestamp: %w", err)
			}
			since = &t
		}
	}

	entries, err := env.Database.UserDB.GetMediaHistoryTop(systemIDs, since, limit, liveMediaSession(env.State))
	if err != nil {
		if !apidiag.IsContextFailure(env.Context, err) {
			log.Error().Err(err).Msg("error getting media history top")
		}
		return nil, fmt.Errorf("error getting media history top: %w", err)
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
	mediaIDs := make(map[mediaPathRef]int64)
	var tagsByID map[int64][]database.TagInfo
	var zapScripts map[int64]string
	var discSets map[mediaPathRef]*discSetState
	tagsKnown := false
	enrichCtx, cancelEnrichment := optionalDBEnrichmentContext(env.Context)
	defer cancelEnrichment()

	mediaRows, enrichErr := resolveMediaPathIDs(enrichCtx, env.Database.MediaDB, mediaRefs)
	if enrichErr != nil {
		log.Debug().Err(enrichErr).Msg("could not enrich media history top from media database")
	} else {
		addMediaIdentityMatches(&env, mediaRows, identityRefs)
		// Identity matching may have used up the path lookup's deadline, so
		// the batch lookups get their own; indexed entries keep their metadata.
		batchCtx, cancelBatch := optionalDBEnrichmentContext(env.Context)
		defer cancelBatch()
		var resolvedRefs []database.MediaRef
		mediaIDs, resolvedRefs = resolvedMediaRefs(mediaRefs, mediaRows)
		tagsByID, tagsKnown = mediaTagsByRefs(batchCtx, env.Database.MediaDB, resolvedRefs)
		zapScripts = mediaTitleZapScripts(batchCtx, env.Database.MediaDB, resolvedRefs)
		discSets = historyDiscSets(batchCtx, &env, mediaRefs, mediaRows)
	}

	responseEntries := make([]models.MediaHistoryTopEntry, 0, len(entries))
	for i := range entries {
		entry := &entries[i]
		ref := mediaPathRef{SystemID: entry.SystemID, Path: entry.MediaPath}
		responseEntries = append(responseEntries, models.MediaHistoryTopEntry{
			MediaID:       mediaIDs[ref],
			RelPath:       mediaResponseRelativePath(&env, entry.SystemID, entry.MediaPath),
			ZapScript:     zapScripts[mediaIDs[ref]],
			SystemID:      entry.SystemID,
			SystemName:    entry.SystemName,
			MediaName:     entry.MediaName,
			MediaPath:     entry.MediaPath,
			LastPlayedAt:  entry.LastPlayedAt.Format(time.RFC3339),
			TotalPlayTime: entry.TotalPlayTime,
			SessionCount:  entry.SessionCount,
			Tags:          historyEntryTags(mediaEntryTags(tagsKnown, mediaIDs[ref], tagsByID), discSets[ref]),
			MultiDisc:     discSets[ref] != nil,
		})
	}

	return models.MediaHistoryTopResponse{
		Entries: responseEntries,
	}, nil
}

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
	"errors"
	"fmt"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/internal/apidiag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/rs/zerolog/log"
)

func HandleSystems(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	started := time.Now()
	log.Debug().Msg("received systems request")

	var params models.SystemsParams
	if len(env.Params) > 0 {
		if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
	}

	tagged := params.Tags != nil && len(*params.Tags) > 0
	var tagFilters []zapscript.TagFilter
	if tagged {
		var err error
		tagFilters, err = filters.ParseTagFilters(*params.Tags)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "failed to parse tag filters: %w", err)
		}
		tagged = len(tagFilters) > 0
	}

	scope, kioskCapped := kioskScope(&env)
	excludeHidden := kioskCapped || !filters.IncludesHidden(tagFilters, params.IncludeHidden)
	countsStarted := time.Now()
	endCounts := apidiag.Begin(env.Context, apidiag.MediaCounts)
	defer endCounts()
	mediaCounts := make(map[string]int)
	mediaCountsAvailable := false
	var indexed []string
	if tagged {
		counts, err := env.Database.MediaDB.SystemMediaCounts(env.Context, tagFilters, excludeHidden)
		if err != nil {
			return nil, fmt.Errorf("error getting tagged system media counts: %w", err)
		}
		indexed = make([]string, 0, len(counts))
		for _, count := range counts {
			if count.SystemID == "" || count.Count <= 0 {
				continue
			}
			indexed = append(indexed, count.SystemID)
			mediaCounts[count.SystemID] = count.Count
		}
		mediaCountsAvailable = true
	} else {
		counts, err := env.Database.MediaDB.SystemMediaCounts(env.Context, nil, excludeHidden)
		if err == nil {
			indexed = make([]string, 0, len(counts))
			for _, count := range counts {
				if count.SystemID == "" || count.Count <= 0 {
					continue
				}
				indexed = append(indexed, count.SystemID)
				mediaCounts[count.SystemID] = count.Count
			}
			mediaCountsAvailable = true
		} else {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("error getting system media counts: %w", err)
			}
			log.WithLevel(database.UnavailableLevel(err)).Err(err).Msg("error getting system media counts")
			indexed, err = env.Database.MediaDB.IndexedSystems()
			if err != nil {
				log.WithLevel(database.UnavailableLevel(err)).Err(err).Msg("error getting indexed systems")
				indexed = []string{}
			}
		}
	}

	// Like the media counts, art counts that cannot be read are left out
	// rather than failing the list.
	var coverCounts map[string]int
	if params.Covers {
		counts, err := env.Database.MediaDB.SystemCoverCounts(env.Context)
		if err != nil {
			log.WithLevel(database.UnavailableLevel(err)).Err(err).Msg("error getting system cover counts")
		} else {
			coverCounts = make(map[string]int, len(counts))
			for _, count := range counts {
				coverCounts[count.SystemID] = count.Count
			}
		}
	}

	countsDuration := time.Since(countsStarted)
	endCounts()
	if len(indexed) == 0 {
		log.Debug().Msg("no indexed systems found")
	}

	assemblyStarted := time.Now()
	systemIDs := make([]string, 0, len(indexed))
	seenCandidates := make(map[string]struct{}, len(indexed))
	addSystemID := func(id string) {
		if id == "" {
			return
		}
		if tagged {
			if _, ok := mediaCounts[id]; !ok {
				return
			}
		}
		if _, ok := seenCandidates[id]; ok {
			return
		}
		seenCandidates[id] = struct{}{}
		systemIDs = append(systemIDs, id)
	}
	for _, id := range indexed {
		addSystemID(id)
	}

	if env.LauncherCache != nil {
		endCache := apidiag.Begin(env.Context, apidiag.LauncherCache)
		launchers := env.LauncherCache.GetAllLaunchers()
		endCache()
		for i := range launchers {
			if !params.All && !launchers[i].Available {
				continue
			}
			addSystemID(launchers[i].SystemID)
		}
	}

	categoryResolver := systemCategoryResolver(env.Config)
	respSystems := make([]models.System, 0, len(systemIDs))
	rendered := make(map[string]struct{}, len(systemIDs))
	for _, id := range systemIDs {
		system, systemErr := systemdefs.GetSystem(id)
		if systemErr != nil {
			log.Debug().Err(systemErr).Msgf("system has no static definition: %s", id)
			continue
		}

		sr := models.System{ID: system.ID}
		if mediaCountsAvailable {
			count := mediaCounts[id]
			sr.MediaCount = &count
		}
		if coverCounts != nil {
			count := coverCounts[id]
			sr.CoverCount = &count
		}
		sm, metadataErr := assets.GetSystemMetadata(id)
		if metadataErr != nil {
			log.Error().Err(metadataErr).Msgf("error getting system metadata: %s", id)
		} else {
			sr.Name = sm.Name
			sr.Category = sm.Category
			if sm.ReleaseDate != "" {
				sr.ReleaseDate = &sm.ReleaseDate
			}
			if sm.Manufacturer != "" {
				sr.Manufacturer = &sm.Manufacturer
			}
			if sm.ManufacturerID != "" {
				sr.ManufacturerID = &sm.ManufacturerID
			}
		}
		applyOrdinarySystemCategories(&sr, categoryResolver, system.ID)
		respSystems = append(respSystems, sr)
		rendered[id] = struct{}{}
	}

	if env.LauncherCache != nil {
		for _, system := range env.LauncherCache.GetLaunchableSystems() {
			id := launchables.EncodeID(system.ID)
			if _, ok := rendered[id]; ok {
				continue
			}
			var mediaCount *int
			if tagged {
				if _, ok := mediaCounts[id]; !ok {
					continue
				}
			}
			if mediaCountsAvailable {
				count := mediaCounts[id]
				mediaCount = &count
			}
			rendered[id] = struct{}{}
			responseSystem := models.System{
				MediaCount: mediaCount,
				ID:         id,
				Name:       system.Name,
				Category:   system.Category,
				ZapScript:  system.ZapScript(),
			}
			applyVirtualSystemCategories(&responseSystem, categoryResolver, system.Categories)
			respSystems = append(respSystems, responseSystem)
		}
	}

	if scope.Limited() {
		// A locked device lists only the systems the active profile may
		// open. Virtual systems have no place in a content rule, so a
		// scope limited to a list leaves them out with everything else.
		visible := respSystems[:0]
		for i := range respSystems {
			if scope.Permits(respSystems[i].ID) {
				visible = append(visible, respSystems[i])
			}
		}
		respSystems = visible
	}

	log.Debug().
		Bool("tagged", tagged).
		Int("indexedSystems", len(indexed)).
		Int("responseSystems", len(respSystems)).
		Dur("countsDuration", countsDuration).
		Dur("assemblyDuration", time.Since(assemblyStarted)).
		Dur("totalDuration", time.Since(started)).
		Msg("systems request completed")
	return models.SystemsResponse{Systems: respSystems}, nil
}

func systemCategoryResolver(cfg *config.Instance) config.CategoryResolver {
	if cfg == nil {
		return config.CategoryResolver{}
	}
	return cfg.SystemCategoryResolver()
}

func applyOrdinarySystemCategories(
	system *models.System,
	resolver config.CategoryResolver,
	systemID string,
) {
	system.Categories = resolver.ForSystem(systemID, system.Category)
	applySystemCategoryIDs(system)
}

func applyVirtualSystemCategories(
	system *models.System,
	resolver config.CategoryResolver,
	additional []string,
) {
	system.Category, system.Categories = resolver.VirtualSystem(system.Category, additional)
	applySystemCategoryIDs(system)
}

// applySystemCategoryIDs fills the translation keys for Category and
// Categories from their English names.
func applySystemCategoryIDs(system *models.System) {
	system.CategoryID = config.BuiltInCategoryID(system.Category)
	if len(system.Categories) == 0 {
		system.CategoryIDs = nil
		return
	}
	system.CategoryIDs = make([]string, len(system.Categories))
	for i, category := range system.Categories {
		system.CategoryIDs[i] = config.BuiltInCategoryID(category)
	}
}

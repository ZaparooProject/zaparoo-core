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
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

const (
	mappingSourceDatabase = "database"
	mappingSourceFile     = "file"
)

// toMappingResponse converts a mapping into its API response form, tagged with
// its source. Only database mappings carry an ID and timestamp; file mappings
// are read-only and have neither. The v0.1 legacy type names are applied here so
// both sources are reported consistently.
func toMappingResponse(m *database.Mapping, source string) models.MappingResponse {
	// keep compatibility for v0.1 api type names without mutating the source
	mappingType := m.Type
	switch mappingType {
	case userdb.MappingTypeID:
		mappingType = userdb.LegacyMappingTypeUID
	case userdb.MappingTypeValue:
		mappingType = userdb.LegacyMappingTypeText
	}

	mr := models.MappingResponse{
		Label:    m.Label,
		Enabled:  m.Enabled,
		Type:     mappingType,
		Match:    m.Match,
		Pattern:  m.Pattern,
		Override: m.Override,
		Source:   source,
		ReadOnly: source != mappingSourceDatabase,
	}

	if source == mappingSourceDatabase {
		mr.ID = strconv.FormatInt(m.DBID, 10)
		mr.Added = time.Unix(m.Added, 0).Format(time.RFC3339)
	}

	return mr
}

func HandleMappings(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received mappings request")

	var params models.AllMappingsParams
	if len(env.Params) > 0 {
		if err := json.Unmarshal(env.Params, &params); err != nil {
			log.Warn().Err(err).Msg("invalid params")
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
	}

	mappings, err := env.Database.UserDB.GetAllMappings()
	if err != nil {
		log.Error().Err(err).Msg("error getting mappings")
		return nil, errors.New("error getting mappings")
	}

	mrs := make([]models.MappingResponse, 0, len(mappings))
	for i := range mappings {
		mrs = append(mrs, toMappingResponse(&mappings[i], mappingSourceDatabase))
	}

	// File mappings (mappings folder) are read-only and only included when the
	// client opts in, so older clients keep receiving DB mappings only.
	if params.IncludeReadOnly {
		fileMappings := userdb.MappingsFromConfig(env.Config)
		for i := range fileMappings {
			mrs = append(mrs, toMappingResponse(&fileMappings[i], mappingSourceFile))
		}
	}

	return models.AllMappingsResponse{Mappings: mrs}, nil
}

func HandleAddMapping(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received add mapping request")

	var params models.AddMappingParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	// convert old type names
	switch params.Type {
	case userdb.LegacyMappingTypeUID:
		params.Type = userdb.MappingTypeID
	case userdb.LegacyMappingTypeText:
		params.Type = userdb.MappingTypeValue
	}

	// validate regex pattern compiles if match type is regex. A traits
	// pattern is ZapScript and is always matched exactly.
	switch {
	case params.Type == userdb.MappingTypeTraits:
		if _, err := userdb.ParseTraitsPattern(params.Pattern); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid pattern: %w", err)
		}
	case params.Match == userdb.MatchTypeRegex:
		if err := validation.ValidateRegexPattern(params.Pattern); err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid pattern: %w", err)
		}
	}

	// An override replaces the token's text after the token's own length was
	// checked, so it is the one script the queue's bound never sees.
	if err := zapscript.ValidateScriptLength(params.Override); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid override: %w", err)
	}

	m := database.Mapping{
		Label:    params.Label,
		Enabled:  params.Enabled,
		Type:     params.Type,
		Match:    params.Match,
		Pattern:  params.Pattern,
		Override: params.Override,
	}

	err := env.Database.UserDB.AddMapping(&m)
	if err != nil {
		return nil, fmt.Errorf("failed to add mapping: %w", err)
	}

	return NoContent{}, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleDeleteMapping(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received delete mapping request")

	var params models.DeleteMappingParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	err := env.Database.UserDB.DeleteMapping(int64(params.ID))
	if err != nil {
		return nil, fmt.Errorf("failed to delete mapping: %w", err)
	}

	return NoContent{}, nil
}

func validateUpdateMappingHasFields(params *models.UpdateMappingParams) error {
	if params.Label == nil && params.Enabled == nil && params.Type == nil &&
		params.Match == nil && params.Pattern == nil && params.Override == nil {
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "at least one field must be provided")
	}
	return nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleUpdateMapping(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received update mapping request")

	var params models.UpdateMappingParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	// check at least one field is provided
	if err := validateUpdateMappingHasFields(&params); err != nil {
		return nil, err
	}

	// convert old type names
	if params.Type != nil {
		switch *params.Type {
		case userdb.LegacyMappingTypeUID:
			*params.Type = userdb.MappingTypeID
		case userdb.LegacyMappingTypeText:
			*params.Type = userdb.MappingTypeValue
		}
	}

	oldMapping, err := env.Database.UserDB.GetMapping(int64(params.ID))
	if err != nil {
		return nil, fmt.Errorf("failed to get mapping: %w", err)
	}

	newMapping := oldMapping

	if params.Label != nil {
		newMapping.Label = *params.Label
	}

	if params.Enabled != nil {
		newMapping.Enabled = *params.Enabled
	}

	if params.Type != nil {
		newMapping.Type = *params.Type
	}

	if params.Match != nil {
		newMapping.Match = *params.Match
	}

	if params.Pattern != nil {
		newMapping.Pattern = *params.Pattern
	}

	if params.Override != nil {
		if lenErr := zapscript.ValidateScriptLength(*params.Override); lenErr != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid override: %w", lenErr)
		}
		newMapping.Override = *params.Override
	}

	// The mapping's type decides how its pattern is checked, and it may come
	// from the stored mapping. A traits pattern is ZapScript and is never a
	// regex; any other pattern must compile when the match is set to regex.
	switch {
	case newMapping.Type == userdb.MappingTypeTraits:
		if _, traitsErr := userdb.ParseTraitsPattern(newMapping.Pattern); traitsErr != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid pattern: %w", traitsErr)
		}
	case params.Match != nil && *params.Match == userdb.MatchTypeRegex:
		if params.Pattern == nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "pattern is required for regex match")
		}
		if regexErr := validation.ValidateRegexPattern(*params.Pattern); regexErr != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid pattern: %w", regexErr)
		}
	}

	err = env.Database.UserDB.UpdateMapping(int64(params.ID), &newMapping)
	if err != nil {
		return nil, fmt.Errorf("failed to update mapping: %w", err)
	}

	return NoContent{}, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleReloadMappings(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received reload mappings request")

	mapDir := filepath.Join(helpers.DataDir(env.Platform), config.MappingsDir)
	err := env.Config.LoadMappings(mapDir)
	if err != nil {
		log.Error().Err(err).Msg("error loading mappings")
		return nil, errors.New("error loading mappings")
	}

	return NoContent{}, nil
}

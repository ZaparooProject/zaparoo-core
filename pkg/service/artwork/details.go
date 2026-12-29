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

package artwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Details implements readers.ArtworkSource through the media.meta handler.
// Media Core knows nothing about is an ordinary answer, not an error.
func (s *Source) Details(ctx context.Context, systemID, path string) (*readers.MediaDetails, error) {
	if systemID == "" || path == "" {
		return &readers.MediaDetails{}, nil
	}
	raw, err := json.Marshal(models.MediaMetaParams{System: systemID, Path: path})
	if err != nil {
		return nil, fmt.Errorf("marshal media meta params: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, config.APIRequestTimeout)
	defer cancel()

	result, err := methods.HandleMediaMeta(requests.RequestEnv{
		Context:       ctx,
		Platform:      s.platform,
		Config:        s.cfg,
		Database:      s.db,
		LauncherCache: helpers.GlobalLauncherCache,
		Params:        raw,
	})
	if err != nil {
		var quietErr *models.QuietClientError
		var clientErr *models.ClientError
		if errors.As(err, &quietErr) || errors.As(err, &clientErr) {
			return &readers.MediaDetails{}, nil
		}
		return nil, fmt.Errorf("resolve media meta: %w", err)
	}

	response, ok := result.(models.MediaMetaResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected media meta result type %T", result)
	}
	// The file's own tags come first: they describe this version of the game.
	all := make([]database.TagInfo, 0, len(response.Media.Tags)+len(response.Media.Title.Tags))
	all = append(append(all, response.Media.Tags...), response.Media.Title.Tags...)
	return detailsFromTags(all), nil
}

func detailsFromTags(all []database.TagInfo) *readers.MediaDetails {
	return &readers.MediaDetails{
		Year:      firstTag(all, tags.TagTypeYear),
		Developer: firstTag(all, tags.TagTypeDeveloper),
		Genre:     firstTag(all, tags.TagTypeGenre),
		Players:   playerRange(all),
	}
}

// firstTag returns the first tag of a type in readable form: the label it was
// scraped with, or its value spelled out.
func firstTag(all []database.TagInfo, tagType tags.TagType) string {
	for i := range all {
		if all[i].Type != string(tagType) {
			continue
		}
		if all[i].Label != "" {
			return all[i].Label
		}
		// A nested value such as "action:platformer" reads best as its last part.
		value := all[i].Tag[strings.LastIndex(all[i].Tag, ":")+1:]
		if value != "" {
			return cases.Title(language.English).String(strings.ReplaceAll(value, "-", " "))
		}
	}
	return ""
}

// playerRange turns the player tags into one count. A game is tagged with each
// number it supports, beside modes such as co-op that carry none.
func playerRange(all []database.TagInfo) string {
	most := 0
	for i := range all {
		if all[i].Type != string(tags.TagTypePlayers) {
			continue
		}
		if n, err := strconv.Atoi(all[i].Tag); err == nil {
			most = max(most, n)
		}
	}
	switch most {
	case 0:
		return ""
	case 1:
		return "1"
	default:
		return "1-" + strconv.Itoa(most)
	}
}

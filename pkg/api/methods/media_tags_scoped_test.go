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
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func scopedTagsEnv(t *testing.T, mediaDB *helpers.MockMediaDBI, params any) requests.RequestEnv {
	t.Helper()
	paramsJSON, err := json.Marshal(params)
	require.NoError(t, err)
	platform := mocks.NewMockPlatform()
	appState, _ := state.NewState(platform, "test-boot-uuid")
	return requests.RequestEnv{
		Context:  context.Background(),
		Params:   paramsJSON,
		Database: &database.Database{UserDB: helpers.NewMockUserDBI(), MediaDB: mediaDB},
		Platform: platform,
		State:    appState,
		Config:   &config.Instance{},
		ClientID: "127.0.0.1:12345",
	}
}

func TestHandleMediaTags_ScopedByTagsIsUncapped(t *testing.T) {
	t.Parallel()

	mediaDB := helpers.NewMockMediaDBI()
	many := make([]database.TagInfo, 0, tagsPerCategoryLimit+1)
	for i := range tagsPerCategoryLimit + 1 {
		many = append(many, database.TagInfo{Type: "publisher", Tag: fmt.Sprintf("p%03d", i), Count: 1})
	}
	favorite := zapscript.TagFilter{Type: "user", Value: "favorite", Operator: zapscript.TagOperatorAND}
	mediaDB.On("ScopedTagCounts", mock.Anything, mock.MatchedBy(func(q *database.ScopedTagsQuery) bool {
		// A user list keeps its hidden entries, as a search of it does.
		return slices.Equal(q.Tags, []zapscript.TagFilter{favorite}) &&
			slices.Equal(q.Types, []string{"publisher"}) && !q.ExcludeHidden && q.Rollup && len(q.Systems) == 0
	})).Return(database.ScopedTags{Tags: many, Untagged: map[string]int{"publisher": 3}}, nil).Once()

	result, err := HandleMediaTags(scopedTagsEnv(t, mediaDB, models.MediaTagsParams{
		Tags:   &[]string{"user:favorite"},
		Types:  &[]string{"publisher"},
		Rollup: true,
	}))
	require.NoError(t, err)
	resp, ok := result.(models.TagsResponse)
	require.True(t, ok)
	assert.Len(t, resp.Tags, tagsPerCategoryLimit+1)
	assert.Equal(t, map[string]int{"publisher": 3}, resp.Untagged)
	mediaDB.AssertExpectations(t)
}

func TestHandleMediaTags_ScopedByUntaggedAlone(t *testing.T) {
	t.Parallel()

	mediaDB := helpers.NewMockMediaDBI()
	mediaDB.On("ScopedTagCounts", mock.Anything, mock.MatchedBy(func(q *database.ScopedTagsQuery) bool {
		return slices.Equal(q.Tags, []zapscript.TagFilter{filters.Untagged("genre")}) && q.ExcludeHidden
	})).Return(database.ScopedTags{}, nil).Once()

	_, err := HandleMediaTags(scopedTagsEnv(t, mediaDB, models.MediaTagsParams{
		Untagged: &[]string{"genre"},
	}))
	require.NoError(t, err)
	mediaDB.AssertExpectations(t)
}

func TestHandleMediaTags_RejectsBadScopedParams(t *testing.T) {
	t.Parallel()

	cases := map[string]models.MediaTagsParams{
		"unknown type":          {Tags: &[]string{"user:favorite"}, Types: &[]string{"nope"}},
		"unknown untagged type": {Untagged: &[]string{"nope"}},
		"rollup unscoped":       {Rollup: true},
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mediaDB := helpers.NewMockMediaDBI()
			_, err := HandleMediaTags(scopedTagsEnv(t, mediaDB, params))
			require.Error(t, err)
			mediaDB.AssertNotCalled(t, "ScopedTagCounts", mock.Anything, mock.Anything)
		})
	}
}

func TestHandleMediaTags_UnscopedTypesNarrowTheList(t *testing.T) {
	t.Parallel()

	mediaDB := helpers.NewMockMediaDBI()
	mediaDB.On("GetSystemTagsCached", mock.Anything, mock.Anything).Return([]database.TagInfo{
		{Type: "genre", Tag: "rpg", Count: 2},
		{Type: "year", Tag: "1994", Count: 1},
	}, nil).Once()

	result, err := HandleMediaTags(scopedTagsEnv(t, mediaDB, models.MediaTagsParams{
		Systems: &[]string{"NES"},
		Types:   &[]string{"year"},
	}))
	require.NoError(t, err)
	resp, ok := result.(models.TagsResponse)
	require.True(t, ok)
	assert.Equal(t, []database.TagInfo{{Type: "year", Tag: "1994", Count: 1}}, resp.Tags)
	assert.Nil(t, resp.Untagged)
}

func TestHandleMediaSearch_UntaggedAddsFilters(t *testing.T) {
	t.Parallel()

	mediaDB := helpers.NewMockMediaDBI()
	rpg := zapscript.TagFilter{Type: "genre", Value: "rpg", Operator: zapscript.TagOperatorAND}
	mediaDB.On("SearchMediaWithFilters", mock.Anything, mock.MatchedBy(func(f *database.SearchFilters) bool {
		return slices.Equal(f.Tags, []zapscript.TagFilter{rpg, filters.Untagged("publisher")})
	})).Return([]database.SearchResultWithCursor{}, nil).Once()

	_, err := HandleMediaSearch(scopedTagsEnv(t, mediaDB, models.SearchParams{
		Tags:     &[]string{"genre:rpg"},
		Untagged: &[]string{"publisher"},
	}))
	require.NoError(t, err)
	mediaDB.AssertExpectations(t)
}

func TestHandleMediaSearch_RejectsUnknownUntaggedType(t *testing.T) {
	t.Parallel()

	mediaDB := helpers.NewMockMediaDBI()
	_, err := HandleMediaSearch(scopedTagsEnv(t, mediaDB, models.SearchParams{
		Untagged: &[]string{"nope"},
	}))
	require.Error(t, err)
	mediaDB.AssertNotCalled(t, "SearchMediaWithFilters", mock.Anything, mock.Anything)
}

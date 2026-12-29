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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHandleSystems_IncludesIndexedAndAvailableLauncherSystems(t *testing.T) {
	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{{SystemID: "NES", Count: 12}}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "indexed", SystemID: "NES"},
		{ID: "available", SystemID: "SNES"},
		{
			ID:           "unavailable",
			SystemID:     "Genesis",
			Availability: func(*config.Instance) error { return errors.New("not installed") },
		},
	})

	result, err := HandleSystems(requests.RequestEnv{
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"NES", "SNES"}, systemResponseIDs(response))
	require.Len(t, response.Systems, 2)
	assert.Equal(t, []string{"Console"}, response.Systems[0].Categories)
	assert.Equal(t, []string{"Console"}, response.Systems[1].Categories)
	assert.Equal(t, map[string]int{"NES": 12, "SNES": 0}, systemResponseMediaCounts(response))
	mockMediaDB.AssertNotCalled(t, "IndexedSystems")
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_CountsCoversOnlyWhenAsked(t *testing.T) {
	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{
		{SystemID: "NES", Count: 12}, {SystemID: "SNES", Count: 3},
	}, nil)
	env := requests.RequestEnv{Database: &database.Database{MediaDB: mockMediaDB}}
	result, err := HandleSystems(env)
	require.NoError(t, err)
	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Nil(t, response.Systems[0].CoverCount)
	mockMediaDB.AssertNotCalled(t, "SystemCoverCounts", mock.Anything)

	mockMediaDB = testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{
		{SystemID: "NES", Count: 12}, {SystemID: "SNES", Count: 3},
	}, nil)
	mockMediaDB.On("SystemCoverCounts", mock.Anything).
		Return([]database.SystemMediaCount{{SystemID: "NES", Count: 7}}, nil)
	env.Database.MediaDB = mockMediaDB
	env.Params = []byte(`{"covers":true}`)
	result, err = HandleSystems(env)
	require.NoError(t, err)
	response, ok = result.(models.SystemsResponse)
	require.True(t, ok)
	require.Len(t, response.Systems, 2)
	assert.Equal(t, 7, *response.Systems[0].CoverCount)
	assert.Equal(t, 0, *response.Systems[1].CoverCount, "a system without art is counted, not left out")
}

func TestHandleSystems_IncludesLiteralCategoryMemberships(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.category]]
name = "Favorite Systems"
systems = ["SNES"]

[[systems.category]]
name = "Kids"
systems = ["SNES"]
`))
	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{{SystemID: "SNES", Count: 1}}, nil)

	result, err := HandleSystems(requests.RequestEnv{
		Config:   cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	require.Len(t, response.Systems, 1)
	assert.Equal(t, "Console", response.Systems[0].Category)
	assert.Equal(t, []string{"Console", "Favorite Systems", "Kids"}, response.Systems[0].Categories)
}

func TestHandleSystems_IncludesUnindexedAvailable3DO(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{ID: "3DO", SystemID: "3DO"}})

	result, err := HandleSystems(requests.RequestEnv{
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"3DO"}, systemResponseIDs(response))
	assert.Equal(t, map[string]int{"3DO": 0}, systemResponseMediaCounts(response))
	mockMediaDB.AssertNotCalled(t, "IndexedSystems")
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_AllIncludesUnavailableLauncherSystems(t *testing.T) {
	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{{SystemID: "NES", Count: 5}}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "available", SystemID: "SNES"},
		{
			ID:           "unavailable",
			SystemID:     "Genesis",
			Availability: func(*config.Instance) error { return errors.New("not installed") },
		},
	})

	result, err := HandleSystems(requests.RequestEnv{
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
		Params:        json.RawMessage(`{"all":true}`),
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"NES", "SNES", "Genesis"}, systemResponseIDs(response))
	assert.Equal(t, map[string]int{"NES": 5, "SNES": 0, "Genesis": 0}, systemResponseMediaCounts(response))
	mockMediaDB.AssertNotCalled(t, "IndexedSystems")
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_CountFailureFallsBackWithoutMediaCount(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, nil, errors.New("count failed"))
	mockMediaDB.On("IndexedSystems").Return([]string{"NES"}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{ID: "snes", SystemID: "SNES"}})

	result, err := HandleSystems(requests.RequestEnv{
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"NES", "SNES"}, systemResponseIDs(response))
	assert.Empty(t, systemResponseMediaCounts(response))
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_CountContextFailureDoesNotFallback(t *testing.T) {
	t.Parallel()
	for _, contextErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(contextErr.Error(), func(t *testing.T) {
			t.Parallel()
			wrapped := errors.Join(errors.New("failed to query system media counts"), contextErr)
			mockMediaDB := testhelpers.NewMockMediaDBI()
			expectUntaggedSystemMediaCounts(mockMediaDB, nil, wrapped)

			result, err := HandleSystems(requests.RequestEnv{
				Context:  context.Background(),
				Database: &database.Database{MediaDB: mockMediaDB},
			})

			assert.Nil(t, result)
			require.ErrorIs(t, err, contextErr)
			mockMediaDB.AssertNotCalled(t, "IndexedSystems")
			mockMediaDB.AssertExpectations(t)
		})
	}
}

func TestHandleSystems_TaggedReturnsMatchingCounts(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On(
		"SystemMediaCounts",
		mock.Anything,
		mock.MatchedBy(func(tagFilters []zapscript.TagFilter) bool {
			return len(tagFilters) == 1 &&
				tagFilters[0].Type == "user" &&
				tagFilters[0].Value == "favorite" &&
				tagFilters[0].Operator == zapscript.TagOperatorAND
		}),
	).Return([]database.SystemMediaCount{
		{SystemID: "NES", Count: 4},
		{SystemID: "SNES", Count: 7},
	}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "nes", SystemID: "NES"},
		{ID: "snes", SystemID: "SNES"},
		{ID: "genesis", SystemID: "Genesis"},
	})

	result, err := HandleSystems(requests.RequestEnv{
		Context:       context.Background(),
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
		Params:        json.RawMessage(`{"all":true,"tags":["user:favorite"]}`),
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"NES", "SNES"}, systemResponseIDs(response))
	require.Len(t, response.Systems, 2)
	require.NotNil(t, response.Systems[0].MediaCount)
	require.NotNil(t, response.Systems[1].MediaCount)
	assert.Equal(t, 4, *response.Systems[0].MediaCount)
	assert.Equal(t, 7, *response.Systems[1].MediaCount)
	mockMediaDB.AssertNotCalled(t, "IndexedSystems")
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_WhitespaceOnlyTagsUseUnfilteredBehavior(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, []database.SystemMediaCount{{SystemID: "NES", Count: 3}}, nil)

	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{{ID: "snes", SystemID: "SNES"}})

	result, err := HandleSystems(requests.RequestEnv{
		Context:       context.Background(),
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
		Params:        json.RawMessage(`{"tags":["   "]}`),
	})
	require.NoError(t, err)

	response, ok := result.(models.SystemsResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"NES", "SNES"}, systemResponseIDs(response))
	assert.Equal(t, map[string]int{"NES": 3, "SNES": 0}, systemResponseMediaCounts(response))
	mockMediaDB.AssertExpectations(t)
}

func TestHandleSystems_TaggedRejectsInvalidTag(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	result, err := HandleSystems(requests.RequestEnv{
		Database: &database.Database{MediaDB: mockMediaDB},
		Params:   json.RawMessage(`{"tags":["favorite"]}`),
	})

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse tag filters")
	mockMediaDB.AssertNotCalled(t, "SystemMediaCounts", mock.Anything, mock.Anything)
}

func TestHandleSystems_RejectsInvalidParams(t *testing.T) {
	result, err := HandleSystems(requests.RequestEnv{Params: json.RawMessage(`{"all":"yes"}`)})

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid params")
}

func expectUntaggedSystemMediaCounts(
	mockMediaDB *testhelpers.MockMediaDBI,
	counts []database.SystemMediaCount,
	err error,
) {
	mockMediaDB.On(
		"SystemMediaCounts",
		mock.Anything,
		mock.MatchedBy(func(tagFilters []zapscript.TagFilter) bool { return len(tagFilters) == 0 }),
	).Return(counts, err)
}

func systemResponseIDs(response models.SystemsResponse) []string {
	ids := make([]string, len(response.Systems))
	for i := range response.Systems {
		ids[i] = response.Systems[i].ID
	}
	return ids
}

func systemResponseMediaCounts(response models.SystemsResponse) map[string]int {
	counts := make(map[string]int)
	for i := range response.Systems {
		if response.Systems[i].MediaCount != nil {
			counts[response.Systems[i].ID] = *response.Systems[i].MediaCount
		}
	}
	return counts
}

func TestHandleSystems_VirtualSystemCategoriesFollowConfigReload(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.category]]
name = "Kids"

[[systems.category]]
name = "Favorites"

[[launchers.custom]]
id = "Tools"
kind = "virtual_system"
backend = "command"
name = "Tools"
category = "kids"
categories = ["FAVORITES", "Computer"]
execute = "echo tools"
`))
	platform := mocks.NewMockPlatform()
	platform.On("Launchers", cfg).Return([]platforms.Launcher{{
		ID: "Tools",
		Launch: func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
			return nil, errors.New("not launched in this test")
		},
	}})
	cache := &helpers.LauncherCache{}
	cache.Initialize(platform, cfg)

	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, nil, nil)
	env := requests.RequestEnv{
		Config:        cfg,
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: cache,
	}
	toolsSystem := func() models.System {
		result, err := HandleSystems(env)
		require.NoError(t, err)
		response, ok := result.(models.SystemsResponse)
		require.True(t, ok)
		for _, system := range response.Systems {
			if system.Name == "Tools" {
				return system
			}
		}
		require.FailNow(t, "Tools virtual system missing")
		return models.System{}
	}

	tools := toolsSystem()
	assert.Equal(t, "Kids", tools.Category)
	assert.Equal(t, []string{"Kids", "Favorites", "Computer"}, tools.Categories)

	// A settings reload removes both custom categories without refreshing launchers.
	require.NoError(t, cfg.LoadTOML(`
[systems]
category = []
`))
	tools = toolsSystem()
	assert.Equal(t, "Other", tools.Category)
	assert.Equal(t, []string{"Other", "Computer"}, tools.Categories)
}

// While a damaged media database is being replaced, every systems request
// failed its counts and was reported as an error, once per request.
func TestHandleSystems_UnavailableDatabaseIsNotAnError(t *testing.T) {
	// Serial: captures the package-global logger.
	var buf bytes.Buffer
	original := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = original })

	mockMediaDB := testhelpers.NewMockMediaDBI()
	expectUntaggedSystemMediaCounts(mockMediaDB, nil, errors.New("query hidden media: sql: database is closed"))
	mockMediaDB.On("IndexedSystems").Return([]string(nil),
		fmt.Errorf("indexed systems: %w", sqlite3.Error{Code: sqlite3.ErrCorrupt}))

	_, err := HandleSystems(requests.RequestEnv{
		Database:      &database.Database{MediaDB: mockMediaDB},
		LauncherCache: &helpers.LauncherCache{},
	})
	require.NoError(t, err)
	assert.Contains(t, buf.String(), `"level":"warn"`)
	assert.NotContains(t, buf.String(), `"level":"error"`)
}

func TestApplySystemCategoryIDs(t *testing.T) {
	t.Parallel()

	system := models.System{
		Category:   "Console",
		Categories: []string{"Console", "Favorite Systems", "handheld"},
	}
	applySystemCategoryIDs(&system)

	assert.Equal(t, "console", system.CategoryID)
	assert.Equal(t, []string{"console", "", "handheld"}, system.CategoryIDs)

	userOnly := models.System{Category: "Kids"}
	applySystemCategoryIDs(&userOnly)
	assert.Empty(t, userOnly.CategoryID)
	assert.Nil(t, userOnly.CategoryIDs)
}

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

package zapscript

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	titleshelper "github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// newMockPlatformWithLaunchers creates a mock platform with Launchers already configured.
func newMockPlatformWithLaunchers() *mocks.MockPlatform {
	mp := mocks.NewMockPlatform()
	mp.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	return mp
}

// waitForAsyncMockCall returns a function that blocks until call has been
// invoked. cacheSlugResolution (pkg/zapscript/titles/resolve.go) writes the
// slug-resolution cache from a detached goroutine, so tests with a strict
// (non-Maybe) expectation on it must wait for that goroutine to run before
// asserting mock expectations.
func waitForAsyncMockCall(call *mock.Call) (wait func()) {
	done := make(chan struct{})
	call.Run(func(mock.Arguments) { close(done) })
	return func() {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func TestCmdTitlePassesSlotToLaunchOptions(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := newMockPlatformWithLaunchers()
	mediaPath := filepath.Join(string(os.PathSeparator), "music", "F-Zero - Big Blue.mp3")
	cmd := zapscript.Command{
		Name: "launch.title",
		Args: []string{"Audio/F-Zero - Big Blue"},
		AdvArgs: zapscript.NewAdvArgs(map[string]string{
			string(zapscript.KeySlot): mediaslot.Background,
		}),
	}
	mockMediaDB.On("GetCachedSlugResolutionMedia", mock.Anything, "Audio", mock.Anything, []zapscript.TagFilter(nil)).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
	mockMediaDB.On("SearchMediaBySlug", mock.Anything, "Audio", mock.Anything, []zapscript.TagFilter(nil)).
		Return([]database.SearchResultWithCursor{{SystemID: "Audio", Name: "F-Zero - Big Blue", Path: mediaPath}}, nil)
	mockMediaDB.On("SetCachedSlugResolution", mock.Anything, "Audio", mock.Anything, []zapscript.TagFilter(nil),
		mock.AnythingOfType("database.SlugResolution")).Return(nil).Maybe()
	mockPlatform.On("LaunchMedia", mock.Anything, mediaPath, mock.Anything, mock.Anything, mock.MatchedBy(
		func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Slot == mediaslot.Background
		},
	)).Return(nil)

	result, err := cmdTitle(mockPlatform, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{},
		Cfg:      &config.Instance{},
		Database: &database.Database{MediaDB: mockMediaDB},
		Cmd:      cmd,
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// TestCmdTitleLaunchableIgnoresSystemLauncherPreference pins that a title
// resolving to a platform launchable (MiSTer's Paprium under Genesis) is left
// to the launchable's own launcher. launch.title applies the system's
// preferred launcher before it knows the path, and RAMegaDrive cannot start a
// zaparoo:// URI, so carrying it on failed the launch (#1683).
func TestCmdTitleLaunchableIgnoresSystemLauncherPreference(t *testing.T) {
	t.Parallel()

	paprium := launchables.VirtualMedia{ID: launchables.MisterGenesisPaprium, Name: "Paprium"}
	papriumPath := paprium.ZapScript()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{{
		ID: "RAMegaDrive", SystemID: "Genesis", Groups: []string{"RetroAchievements"},
	}}).Maybe()
	mockMediaDB.On("GetCachedSlugResolutionMedia", mock.Anything, "Genesis", mock.Anything, []zapscript.TagFilter(nil)).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
	mockMediaDB.On("SearchMediaBySlug", mock.Anything, "Genesis", mock.Anything, []zapscript.TagFilter(nil)).
		Return([]database.SearchResultWithCursor{{SystemID: "Genesis", Name: "Paprium", Path: papriumPath}}, nil)
	mockMediaDB.On("SetCachedSlugResolution", mock.Anything, "Genesis", mock.Anything, []zapscript.TagFilter(nil),
		mock.AnythingOfType("database.SlugResolution")).Return(nil).Maybe()
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, mock.Anything).
		Return([]database.MediaProperty{}, nil).Maybe()
	mockPlatform.On("LaunchMedia", mock.Anything, papriumPath, (*platforms.Launcher)(nil), mock.Anything,
		mock.Anything).Return(nil)

	cfg := &config.Instance{}
	cfg.SetLauncherPreference([]string{"RetroAchievements"})
	result, err := cmdTitle(mockPlatform, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
		Cmd:      zapscript.Command{Name: "launch.title", Args: []string{"Genesis/Paprium"}},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdTitle(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		expectedSystem string
		expectedSlug   string
		shouldError    bool
	}{
		{
			name:           "valid slug format",
			input:          "snes/Super Mario World",
			expectedSystem: "SNES",
			expectedSlug:   "supermarioworld",
			shouldError:    false,
		},
		{
			name:           "slug with special characters",
			input:          "genesis/Sonic & Knuckles",
			expectedSystem: "Genesis",
			expectedSlug:   "sonicandknuckles",
			shouldError:    false,
		},
		{
			name:           "slug with subtitle",
			input:          "n64/The Legend of Zelda: Ocarina of Time",
			expectedSystem: "Nintendo64",
			expectedSlug:   "legendofzeldaocarinaoftime",
			shouldError:    false,
		},
		{
			name:        "invalid format - no slash",
			input:       "Super Mario World",
			shouldError: true,
		},
		{
			name:           "multiple slashes in game title - valid (WCW/nWo)",
			input:          "ps1/WCW/nWo Thunder",
			expectedSystem: "PSX",
			expectedSlug:   "wcwnwothunder",
			shouldError:    false,
		},
		{
			name:           "has extension - passes slug format validation",
			input:          "snes/game.smc",
			expectedSystem: "SNES",
			expectedSlug:   "gamesmc",
			shouldError:    false,
		},
		{
			name:           "suffix wildcard - passes validation but no results",
			input:          "snes/game*",
			expectedSystem: "SNES",
			expectedSlug:   "game",
			shouldError:    true, // Will error when no results found
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := newMockPlatformWithLaunchers()
			mockPlaylistController := playlists.PlaylistController{}
			mockConfig := &config.Instance{}

			db := &database.Database{
				MediaDB: mockMediaDB,
			}

			cmd := zapscript.Command{
				Name:    "launch.title",
				Args:    []string{tt.input},
				AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
			}

			env := platforms.CmdEnv{
				Playlist: mockPlaylistController,
				Cfg:      mockConfig,
				Database: db,
				Cmd:      cmd,
			}

			if !tt.shouldError {
				// Mock cache miss
				mockMediaDB.On("GetCachedSlugResolutionMedia",
					mock.Anything, tt.expectedSystem, tt.expectedSlug, []zapscript.TagFilter(nil)).
					Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

				expectedResults := []database.SearchResultWithCursor{
					{
						SystemID: tt.expectedSystem,
						Name:     "Test Game",
						Path:     "/test/path",
					},
				}
				mockMediaDB.On("SearchMediaBySlug",
					mock.Anything, tt.expectedSystem, tt.expectedSlug, []zapscript.TagFilter(nil)).
					Return(expectedResults, nil)
				mockMediaDB.On("SetCachedSlugResolution",
					mock.Anything, tt.expectedSystem, tt.expectedSlug, []zapscript.TagFilter(nil),
					mock.AnythingOfType("database.SlugResolution")).
					Return(nil).Maybe()
				mockPlatform.On(
					"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
				).Return(nil)
			} else if tt.expectedSystem != "" && tt.expectedSlug != "" {
				// shouldError but validation passes - set up mocks to return no results
				mockMediaDB.On("GetCachedSlugResolutionMedia",
					mock.Anything, tt.expectedSystem, tt.expectedSlug, []zapscript.TagFilter(nil)).
					Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
				mockMediaDB.On("SearchMediaBySlug",
					mock.Anything, tt.expectedSystem, mock.AnythingOfType("string"), mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
				mockMediaDB.On("SearchMediaBySlugPrefix",
					mock.Anything, tt.expectedSystem, mock.AnythingOfType("string"), mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
				mockMediaDB.On("SearchMediaBySecondarySlug",
					mock.Anything, tt.expectedSystem, mock.AnythingOfType("string"), mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
			}

			result, err := cmdTitle(mockPlatform, env)

			if tt.shouldError {
				require.Error(t, err)
				if tt.expectedSystem == "" || tt.expectedSlug == "" {
					assert.Contains(t, err.Error(), "invalid title format")
				} else {
					require.ErrorIs(t, err, titleshelper.ErrNoMatch)
				}
			} else {
				require.NoError(t, err)
				mockMediaDB.AssertExpectations(t)
				if !tt.shouldError {
					mockPlatform.AssertExpectations(t)
				}
				assert.True(t, result.MediaChanged)
				assert.Equal(t, "strategy_exact_match", result.Strategy)
				assert.Greater(t, result.Confidence, 0.0, "confidence should be set")
			}
		})
	}
}

func TestExtractCanonicalTagsFromParens(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		input             string
		expectedRemaining string
		expectedTags      []zapscript.TagFilter
	}{
		{
			name:              "no canonical tags",
			input:             "Super Mario (USA) (1996)",
			expectedTags:      nil,
			expectedRemaining: "Super Mario (USA) (1996)",
		},
		{
			name:  "single canonical tag with AND operator",
			input: "Game (region:us)",
			expectedTags: []zapscript.TagFilter{
				{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND},
			},
			expectedRemaining: "Game",
		},
		{
			name:  "single canonical tag with NOT operator",
			input: "Game (-unfinished:beta)",
			expectedTags: []zapscript.TagFilter{
				{Type: "unfinished", Value: "beta", Operator: zapscript.TagOperatorNOT},
			},
			expectedRemaining: "Game",
		},
		{
			name:  "single canonical tag with OR operator",
			input: "Game (~lang:en)",
			expectedTags: []zapscript.TagFilter{
				{Type: "lang", Value: "en", Operator: zapscript.TagOperatorOR},
			},
			expectedRemaining: "Game",
		},
		{
			name:  "multiple canonical tags with operators",
			input: "Game (-unfinished:beta) (+region:us) (~lang:en)",
			expectedTags: []zapscript.TagFilter{
				{Type: "unfinished", Value: "beta", Operator: zapscript.TagOperatorNOT},
				{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND},
				{Type: "lang", Value: "en", Operator: zapscript.TagOperatorOR},
			},
			expectedRemaining: "Game",
		},
		{
			name:  "canonical tags mixed with filename metadata",
			input: "Game (-unfinished:beta) (USA) (year:1996)",
			expectedTags: []zapscript.TagFilter{
				{Type: "unfinished", Value: "beta", Operator: zapscript.TagOperatorNOT},
				{Type: "year", Value: "1996", Operator: zapscript.TagOperatorAND},
			},
			expectedRemaining: "Game (USA)",
		},
		{
			name:  "canonical tag without operator defaults to AND",
			input: "Game (year:1996)",
			expectedTags: []zapscript.TagFilter{
				{Type: "year", Value: "1996", Operator: zapscript.TagOperatorAND},
			},
			expectedRemaining: "Game",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tagFilters, remaining := titleshelper.ExtractCanonicalTagsFromParens(tt.input)

			assert.Equal(t, tt.expectedRemaining, remaining, "remaining string mismatch")
			assert.Len(t, tagFilters, len(tt.expectedTags), "number of extracted tags mismatch")

			if len(tt.expectedTags) > 0 {
				for i, expectedTag := range tt.expectedTags {
					assert.Equal(t, expectedTag.Type, tagFilters[i].Type, "tag type mismatch at index %d", i)
					assert.Equal(t, expectedTag.Value, tagFilters[i].Value, "tag value mismatch at index %d", i)
					assert.Equal(t, expectedTag.Operator, tagFilters[i].Operator,
						"tag operator mismatch at index %d", i)
				}
			}
		})
	}
}

func TestCmdTitleWithTags(t *testing.T) {
	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := newMockPlatformWithLaunchers()
	mockPlaylistController := playlists.PlaylistController{}
	mockConfig := &config.Instance{}

	db := &database.Database{
		MediaDB: mockMediaDB,
	}

	input := "snes/Super Mario World"
	expectedSystem := "SNES"
	expectedSlug := "supermarioworld"
	expectedTags := []zapscript.TagFilter{
		{Type: "region", Value: "usa", Operator: zapscript.TagOperatorAND},
		{Type: "type", Value: "game", Operator: zapscript.TagOperatorAND},
	}

	cmd := zapscript.Command{
		Name:    "launch.title",
		Args:    []string{input},
		AdvArgs: zapscript.NewAdvArgs(map[string]string{"tags": "region:usa,type:game"}),
	}

	env := platforms.CmdEnv{
		Playlist: mockPlaylistController,
		Cfg:      mockConfig,
		Database: db,
		Cmd:      cmd,
	}

	// Mock cache miss
	mockMediaDB.On("GetCachedSlugResolutionMedia",
		mock.Anything, expectedSystem, expectedSlug, expectedTags).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

	expectedResults := []database.SearchResultWithCursor{
		{
			SystemID: expectedSystem,
			Name:     "Super Mario World (USA)",
			Path:     "/test/path/super-mario-world.smc",
		},
	}
	mockMediaDB.On("SearchMediaBySlug", mock.Anything, expectedSystem, expectedSlug, expectedTags).
		Return(expectedResults, nil)
	mockMediaDB.On("SetCachedSlugResolution",
		mock.Anything, expectedSystem, expectedSlug, expectedTags,
		mock.AnythingOfType("database.SlugResolution")).
		Return(nil).Maybe()
	mockPlatform.On(
		"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	).Return(nil)

	result, err := cmdTitle(mockPlatform, env)

	require.NoError(t, err)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
	assert.True(t, result.MediaChanged)
	assert.Equal(t, "strategy_exact_match", result.Strategy)
	assert.Greater(t, result.Confidence, 0.0, "confidence should be set")
}

func TestCmdTitleWithSubtitleFallback(t *testing.T) {
	tests := []struct {
		name               string
		input              string
		systemID           string
		initialSearchSlug  string
		fallbackSearchSlug string
		expectedStrategy   string
		initialResults     []database.SearchResultWithCursor
		fallbackResults    []database.SearchResultWithCursor
		expectFallback     bool
		shouldError        bool
	}{
		{
			// Tests TrySharedSecondaryTitle: both query and DB have secondary titles, same subtitle,
			// different main titles that share the same first token.
			// "Quest 01: Ancient Temple" → secondary slug "ancienttemple"
			// DB "Quest Named: Ancient Temple" → same secondary slug, first token "quest" matches.
			name:               "subtitle fallback triggers when no initial results",
			input:              "snes/Quest 01: Ancient Temple",
			systemID:           "SNES",
			initialSearchSlug:  "quest01ancienttemple",
			fallbackSearchSlug: "ancienttemple", // Secondary title slug searched by TrySharedSecondaryTitle
			initialResults:     []database.SearchResultWithCursor{},
			fallbackResults: []database.SearchResultWithCursor{
				{SystemID: "snes", Name: "Quest Named: Ancient Temple", Path: "/test/quest-named.sfc"},
			},
			expectFallback:   true,
			shouldError:      false,
			expectedStrategy: "strategy_shared_secondary_title",
		},
		{
			// Tests TrySecondaryTitleExact Case 2 (asymmetric): query has no secondary title,
			// so the full slug is searched as a secondary slug against DB entries that have one.
			// "ocarina of time" → slug "ocarinaoftime" → found as secondary slug of "Zelda: Ocarina of Time".
			name:               "subtitle fallback asymmetric: query is subtitle only",
			input:              "snes/ocarina of time",
			systemID:           "SNES",
			initialSearchSlug:  "ocarinaoftime",
			fallbackSearchSlug: "ocarinaoftime",
			initialResults:     []database.SearchResultWithCursor{},
			fallbackResults: []database.SearchResultWithCursor{
				{SystemID: "snes", Name: "Zelda: Ocarina of Time", Path: "/test/zelda-ocarina.smc"},
			},
			expectFallback:   true,
			shouldError:      false,
			expectedStrategy: "strategy_secondary_title_exact",
		},
		{
			name:               "subtitle fallback with colon separator",
			input:              "genesis/sonic: the hedgehog",
			systemID:           "Genesis",
			initialSearchSlug:  "sonichedgehog",
			fallbackSearchSlug: "hedgehog", // Secondary title is now tried in Strategy 2
			initialResults:     []database.SearchResultWithCursor{},
			fallbackResults: []database.SearchResultWithCursor{
				{SystemID: "genesis", Name: "Sonic the Hedgehog", Path: "/test/sonic.bin"},
			},
			expectFallback:   true,
			shouldError:      false,
			expectedStrategy: "strategy_secondary_title_exact",
		},
		{
			name:               "subtitle fallback with dash separator",
			input:              "ps1/final fantasy - remake",
			systemID:           "PSX",
			initialSearchSlug:  "finalfantasyremake",
			fallbackSearchSlug: "remake", // Secondary title is now tried in Strategy 2
			initialResults:     []database.SearchResultWithCursor{},
			fallbackResults: []database.SearchResultWithCursor{
				{SystemID: "ps1", Name: "Final Fantasy VII Remake", Path: "/test/ff7remake.bin"},
			},
			expectFallback:   true,
			shouldError:      false,
			expectedStrategy: "strategy_secondary_title_exact",
		},
		{
			name:              "no fallback when initial search succeeds",
			input:             "n64/mario 64",
			systemID:          "Nintendo64",
			initialSearchSlug: "mario64",
			initialResults: []database.SearchResultWithCursor{
				{SystemID: "n64", Name: "Super Mario 64", Path: "/test/mario64.z64"},
			},
			expectFallback:   false,
			shouldError:      false,
			expectedStrategy: "strategy_exact_match",
		},
		{
			name:               "error when both searches fail",
			input:              "snes/nonexistent: game",
			systemID:           "SNES",
			initialSearchSlug:  "nonexistentgame",
			fallbackSearchSlug: "game", // Secondary title is now tried in Strategy 2
			initialResults:     []database.SearchResultWithCursor{},
			fallbackResults:    []database.SearchResultWithCursor{},
			expectFallback:     true,
			shouldError:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := newMockPlatformWithLaunchers()
			mockPlaylistController := playlists.PlaylistController{}
			mockConfig := &config.Instance{}

			db := &database.Database{
				MediaDB: mockMediaDB,
			}

			cmd := zapscript.Command{
				Name:    "launch.title",
				Args:    []string{tt.input},
				AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
			}

			env := platforms.CmdEnv{
				Playlist: mockPlaylistController,
				Cfg:      mockConfig,
				Database: db,
				Cmd:      cmd,
			}

			// Mock cache miss
			mockMediaDB.On("GetCachedSlugResolutionMedia",
				mock.Anything, tt.systemID, tt.initialSearchSlug, []zapscript.TagFilter(nil)).
				Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

			mockMediaDB.On("SearchMediaBySlug",
				mock.Anything, tt.systemID, tt.initialSearchSlug, []zapscript.TagFilter(nil)).
				Return(tt.initialResults, nil).Once()

			if len(tt.initialResults) == 0 && tt.expectFallback {
				// Strategy 2: Exact match without tags (same slug, different tag filter)
				// This is the new strategy that tries without tag filters
				mockMediaDB.On("SearchMediaBySlug",
					mock.Anything, tt.systemID, tt.initialSearchSlug, []zapscript.TagFilter(nil)).
					Return([]database.SearchResultWithCursor{}, nil).Once()

				// Strategy 3: Secondary title-only search (for titles with subtitles)
				// Exact match: Search DB's Slug column with secondary title slug
				mockMediaDB.On("SearchMediaBySlug",
					mock.Anything, tt.systemID, tt.fallbackSearchSlug, []zapscript.TagFilter(nil)).
					Return(tt.fallbackResults, nil).Maybe()

				// Partial match: Search DB's SecondarySlug column with secondary title slug
				mockMediaDB.On("SearchMediaBySecondarySlug",
					mock.Anything, tt.systemID, tt.fallbackSearchSlug, mock.Anything).
					Return(tt.fallbackResults, nil).Maybe()

				// Allow flexible mocking for remaining strategies that may be attempted
				mockMediaDB.On("SearchMediaBySlug",
					mock.Anything, tt.systemID, mock.AnythingOfType("string"), mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
				mockMediaDB.On("SearchMediaBySlugPrefix",
					mock.Anything, tt.systemID, mock.AnythingOfType("string"), mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
				mockMediaDB.On("SearchMediaBySlugIn",
					mock.Anything, tt.systemID, mock.Anything, mock.Anything).
					Return([]database.SearchResultWithCursor{}, nil).Maybe()
				mockMediaDB.On("GetTitlesWithPreFilter",
					mock.Anything, tt.systemID, mock.AnythingOfType("int"), mock.AnythingOfType("int"),
					mock.AnythingOfType("int"), mock.AnythingOfType("int")).
					Return([]database.MediaTitle{}, nil).Maybe()
			}

			if !tt.shouldError {
				mockMediaDB.On("SetCachedSlugResolution",
					mock.Anything, tt.systemID, mock.AnythingOfType("string"), []zapscript.TagFilter(nil),
					mock.AnythingOfType("database.SlugResolution")).
					Return(nil).Maybe()
				mockPlatform.On(
					"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
				).Return(nil)
			}

			result, err := cmdTitle(mockPlatform, env)

			if tt.shouldError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.True(t, result.MediaChanged)
				assert.Equal(t, tt.expectedStrategy, result.Strategy)
				assert.Greater(t, result.Confidence, 0.0, "confidence should be set")
				mockPlatform.AssertExpectations(t)
			}

			mockMediaDB.AssertExpectations(t)
		})
	}
}

// TestCmdTitleTokenMatching was removed because it tested Strategy 3 (Token Similarity)
// which has been removed from the codebase for performance reasons.
// Token-based word order matching is no longer supported.

func TestCmdTitleJaroWinklerFuzzy(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		systemID      string
		slug          string
		expectedMatch string
		allSlugs      []string
	}{
		{
			name:          "typo - missing character (zelad -> zelda)",
			input:         "nes/zelad",
			systemID:      "NES",
			slug:          "zelad",
			allSlugs:      []string{"zelda", "mario", "sonic"},
			expectedMatch: "zelda",
		},
		{
			name:          "typo - wrong character (sanic -> sonic)",
			input:         "genesis/sanic",
			systemID:      "Genesis",
			slug:          "sanic",
			allSlugs:      []string{"sonic", "sonicandknuckles", "streets"},
			expectedMatch: "sonic",
		},
		{
			name:          "typo - transposed characters (mraio -> mario)",
			input:         "snes/mraio",
			systemID:      "SNES",
			slug:          "mraio",
			allSlugs:      []string{"mario", "megaman", "metroid"},
			expectedMatch: "mario",
		},
		{
			name:          "spelling - british vs american (honour -> honor)",
			input:         "pc/honourguard",
			systemID:      "PC",
			slug:          "honourguard",
			allSlugs:      []string{"honorguard", "halflife", "halo"},
			expectedMatch: "honorguard",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := newMockPlatformWithLaunchers()
			mockPlaylistController := playlists.PlaylistController{}
			mockConfig := &config.Instance{}

			db := &database.Database{
				MediaDB: mockMediaDB,
			}

			cmd := zapscript.Command{
				Name:    "launch.title",
				Args:    []string{tt.input},
				AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
			}

			env := platforms.CmdEnv{
				Playlist: mockPlaylistController,
				Cfg:      mockConfig,
				Database: db,
				Cmd:      cmd,
			}

			// Mock cache miss
			mockMediaDB.On("GetCachedSlugResolutionMedia",
				mock.Anything, tt.systemID, tt.slug, []zapscript.TagFilter(nil)).
				Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

			// Strategy 1 (exact match) fails
			mockMediaDB.On("SearchMediaBySlug",
				mock.Anything, tt.systemID, tt.slug, []zapscript.TagFilter(nil)).
				Return([]database.SearchResultWithCursor{}, nil).Once()

			// Strategies 2-4 don't apply (no secondary title in these test queries)
			// Strategy 5 (Jaro-Winkler fuzzy) uses pre-filter to get candidate titles
			candidateTitles := make([]database.MediaTitle, len(tt.allSlugs))
			for i, slug := range tt.allSlugs {
				candidateTitles[i] = database.MediaTitle{
					// Name matches the slug (both are single, made-up "words" here,
					// not real multi-word titles): #1561's token-coverage check needs
					// the original name to tokenize, and a name that doesn't
					// correspond to its own slug isn't something a real indexed row
					// would ever have.
					Slug: slug,
					Name: slug,
				}
			}
			mockMediaDB.On("GetTitlesWithPreFilter",
				mock.Anything, tt.systemID, mock.AnythingOfType("int"), mock.AnythingOfType("int"),
				mock.AnythingOfType("int"), mock.AnythingOfType("int")).
				Return(candidateTitles, nil).Once()

			// Fuzzy match succeeds (MUST come before .Maybe() to take precedence)
			expectedResults := []database.SearchResultWithCursor{
				{
					SystemID: tt.systemID,
					Name:     tt.expectedMatch,
					Path:     "/test/" + tt.expectedMatch,
				},
			}
			mockMediaDB.On("SearchMediaBySlug",
				mock.Anything, tt.systemID, tt.expectedMatch, []zapscript.TagFilter(nil)).
				Return(expectedResults, nil).Once()

			// Secondary title searches also fail (no ':' or '-' in query)
			mockMediaDB.On("SearchMediaBySlug",
				mock.Anything, tt.systemID, mock.AnythingOfType("string"), mock.Anything).
				Return([]database.SearchResultWithCursor{}, nil).Maybe()
			mockMediaDB.On("SearchMediaBySecondarySlug",
				mock.Anything, tt.systemID, mock.AnythingOfType("string"), mock.Anything).
				Return([]database.SearchResultWithCursor{}, nil).Maybe()
			mockMediaDB.On("SearchMediaBySlugPrefix",
				mock.Anything, tt.systemID, mock.AnythingOfType("string"), mock.Anything).
				Return([]database.SearchResultWithCursor{}, nil).Maybe()
			mockMediaDB.On("SearchMediaBySlugIn",
				mock.Anything, tt.systemID, mock.Anything, mock.Anything).
				Return([]database.SearchResultWithCursor{}, nil).Maybe()
			mockMediaDB.On("GetTitlesWithPreFilter",
				mock.Anything, tt.systemID, mock.AnythingOfType("int"), mock.AnythingOfType("int"),
				mock.AnythingOfType("int"), mock.AnythingOfType("int")).
				Return([]database.MediaTitle{}, nil).Maybe()

			mockMediaDB.On("SetCachedSlugResolution",
				mock.Anything, tt.systemID, mock.AnythingOfType("string"), []zapscript.TagFilter(nil),
				mock.AnythingOfType("database.SlugResolution")).
				Return(nil).Maybe()
			mockPlatform.On(
				"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
			).Return(nil)

			result, err := cmdTitle(mockPlatform, env)

			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			assert.Equal(t, "strategy_jarowinkler_damerau", result.Strategy)
			assert.Greater(t, result.Confidence, 0.0, "confidence should be set")
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestCmdTitleEdgeCases(t *testing.T) {
	tests := []struct {
		name        string
		errorMsg    string
		args        []string
		shouldError bool
	}{
		{
			name:        "no arguments",
			args:        []string{},
			shouldError: true,
			errorMsg:    "invalid number of arguments",
		},
		{
			name:        "too many arguments",
			args:        []string{"snes/mario", "extra"},
			shouldError: true,
			errorMsg:    "invalid number of arguments",
		},
		{
			name:        "empty string argument",
			args:        []string{""},
			shouldError: true,
			errorMsg:    "required",
		},
		{
			name:        "only system no game",
			args:        []string{"snes/"},
			shouldError: true,
			errorMsg:    "invalid title format",
		},
		{
			name:        "only game no system",
			args:        []string{"/mario"},
			shouldError: true,
			errorMsg:    "invalid title format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockMediaDB := helpers.NewMockMediaDBI()
			mockPlatform := newMockPlatformWithLaunchers()
			mockPlaylistController := playlists.PlaylistController{}
			mockConfig := &config.Instance{}

			db := &database.Database{
				MediaDB: mockMediaDB,
			}

			cmd := zapscript.Command{
				Name:    "launch.title",
				Args:    tt.args,
				AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
			}

			env := platforms.CmdEnv{
				Playlist: mockPlaylistController,
				Cfg:      mockConfig,
				Database: db,
				Cmd:      cmd,
			}

			_, err := cmdTitle(mockPlatform, env)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errorMsg)
		})
	}
}

func TestMightBeTitle(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{
			name:     "valid slug",
			input:    "snes/Super Mario World",
			expected: true,
		},
		{
			name:     "valid slug with special chars",
			input:    "genesis/Sonic & Knuckles",
			expected: true,
		},
		{
			name:     "no slash - not slug",
			input:    "Super Mario World",
			expected: false,
		},
		{
			name:     "multiple slashes in game title - IS a slug (WCW/nWo)",
			input:    "ps1/WCW/nWo Thunder",
			expected: true,
		},
		{
			name:     "has valid file extension - is a path not title",
			input:    "snes/game.smc",
			expected: false,
		},
		{
			name:     "path with zip extension",
			input:    "MAME/games/mslug.zip",
			expected: false,
		},
		{
			name:     "complex path with valid extension - gbc",
			input:    "GameboyColor/@Game Boy Color SMDB 2022-05-12.zip/1 GBC US - A-L/Alone in the Dark (USA).gbc",
			expected: false,
		},
		{
			name:     "invalid extension with space - treated as title",
			input:    "System/file.other thing",
			expected: true,
		},
		{
			name:     "invalid extension with dash - treated as title",
			input:    "System/file.test-file",
			expected: true,
		},
		{
			name:     "has suffix wildcard - not slug",
			input:    "snes/game*",
			expected: false,
		},
		{
			name:     "has prefix wildcard - not slug",
			input:    "snes/*game",
			expected: false,
		},
		{
			name:     "asterisk in middle of title - not slug (Q*bert)",
			input:    "atari2600/Q*bert",
			expected: false,
		},
		{
			name:     "windows backslash path",
			input:    "SNES/roms\\mario.smc",
			expected: false,
		},
		{
			name:     "empty string",
			input:    "",
			expected: false,
		},
		{
			name:     "game with period in title - Ms. Pac-Man",
			input:    "arcade/Ms. Pac-Man",
			expected: true,
		},
		{
			name:     "game with Dr abbreviation",
			input:    "nes/Dr. Mario",
			expected: true,
		},
		{
			name:     "game with multiple periods",
			input:    "pc/S.T.A.L.K.E.R.",
			expected: true,
		},
		{
			name:     "game with period and subtitle",
			input:    "snes/Mega Man X2",
			expected: true,
		},
	}

	// A backslash separates the system on Windows only.
	tests = append(tests, struct {
		name     string
		input    string
		expected bool
	}{
		name:     "backslash system separator",
		input:    `snes\Super Mario World`,
		expected: runtime.GOOS == "windows",
	})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := MightBeTitle(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSlugGeneration(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple title",
			input:    "Super Mario World",
			expected: "supermarioworld",
		},
		{
			name:     "title with special characters",
			input:    "Sonic & Knuckles",
			expected: "sonicandknuckles",
		},
		{
			name:     "title with subtitle",
			input:    "The Legend of Zelda: Ocarina of Time",
			expected: "legendofzeldaocarinaoftime",
		},
		{
			name:     "title with leading article",
			input:    "The Simpsons",
			expected: "simpsons",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := slugs.Slugify(slugs.MediaTypeGame, tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestFilterByPreferredRegions(t *testing.T) {
	tests := []struct {
		name             string
		results          []database.SearchResultWithCursor
		preferredRegions []string
		expectedPaths    []string
		expectedCount    int
	}{
		{
			name: "no preferred regions returns all",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "region", Tag: "us"}}},
				{Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
			},
			preferredRegions: []string{},
			expectedCount:    2,
		},
		{
			name: "single preferred region filters correctly",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "region", Tag: "us"}}},
				{Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
				{Tags: []database.TagInfo{{Type: "region", Tag: "eu"}}},
			},
			preferredRegions: []string{"us"},
			expectedCount:    1,
		},
		{
			name: "multiple preferred regions",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "region", Tag: "us"}}},
				{Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
				{Tags: []database.TagInfo{{Type: "region", Tag: "world"}}},
			},
			preferredRegions: []string{"us", "world"},
			expectedCount:    2,
		},
		{
			name: "prefers tagged over untagged",
			results: []database.SearchResultWithCursor{
				{Path: "/untagged.rom", Tags: []database.TagInfo{{Type: "other", Tag: "test"}}},
				{Path: "/us.rom", Tags: []database.TagInfo{{Type: "region", Tag: "us"}}},
				{Path: "/jp.rom", Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
			},
			preferredRegions: []string{"us"},
			expectedCount:    1,
			expectedPaths:    []string{"/us.rom"},
		},
		{
			name: "prefers untagged over wrong region",
			results: []database.SearchResultWithCursor{
				{Path: "/untagged.rom", Tags: []database.TagInfo{{Type: "other", Tag: "test"}}},
				{Path: "/jp.rom", Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
				{Path: "/fr.rom", Tags: []database.TagInfo{{Type: "region", Tag: "fr"}}},
			},
			preferredRegions: []string{"us"},
			expectedCount:    1,
			expectedPaths:    []string{"/untagged.rom"},
		},
		{
			name: "returns all wrong regions if no matches",
			results: []database.SearchResultWithCursor{
				{Path: "/jp.rom", Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
				{Path: "/fr.rom", Tags: []database.TagInfo{{Type: "region", Tag: "fr"}}},
			},
			preferredRegions: []string{"us"},
			expectedCount:    2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered := titleshelper.FilterByPreferredRegions(tt.results, tt.preferredRegions)
			assert.Len(t, filtered, tt.expectedCount)
			if len(tt.expectedPaths) > 0 {
				paths := make([]string, len(filtered))
				for i, r := range filtered {
					paths[i] = r.Path
				}
				assert.Equal(t, tt.expectedPaths, paths)
			}
		})
	}
}

func TestFilterByPreferredLanguages(t *testing.T) {
	tests := []struct {
		name           string
		results        []database.SearchResultWithCursor
		preferredLangs []string
		expectedPaths  []string
		expectedCount  int
	}{
		{
			name: "no preferred languages returns all",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "lang", Tag: "en"}}},
				{Tags: []database.TagInfo{{Type: "lang", Tag: "ja"}}},
			},
			preferredLangs: []string{},
			expectedCount:  2,
		},
		{
			name: "single preferred language filters correctly",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "lang", Tag: "en"}}},
				{Tags: []database.TagInfo{{Type: "lang", Tag: "ja"}}},
				{Tags: []database.TagInfo{{Type: "lang", Tag: "fr"}}},
			},
			preferredLangs: []string{"en"},
			expectedCount:  1,
		},
		{
			name: "multiple preferred languages",
			results: []database.SearchResultWithCursor{
				{Tags: []database.TagInfo{{Type: "lang", Tag: "en"}}},
				{Tags: []database.TagInfo{{Type: "lang", Tag: "ja"}}},
				{Tags: []database.TagInfo{{Type: "lang", Tag: "es"}}},
			},
			preferredLangs: []string{"en", "es"},
			expectedCount:  2,
		},
		{
			name: "prefers tagged over untagged",
			results: []database.SearchResultWithCursor{
				{Path: "/untagged.rom", Tags: []database.TagInfo{{Type: "other", Tag: "test"}}},
				{Path: "/en.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "en"}}},
				{Path: "/de.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "de"}}},
			},
			preferredLangs: []string{"en"},
			expectedCount:  1,
			expectedPaths:  []string{"/en.rom"},
		},
		{
			name: "prefers untagged over wrong language",
			results: []database.SearchResultWithCursor{
				{Path: "/untagged.rom", Tags: []database.TagInfo{{Type: "other", Tag: "test"}}},
				{Path: "/de.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "de"}}},
				{Path: "/fr.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "fr"}}},
			},
			preferredLangs: []string{"en"},
			expectedCount:  1,
			expectedPaths:  []string{"/untagged.rom"},
		},
		{
			name: "returns all wrong languages if no matches",
			results: []database.SearchResultWithCursor{
				{Path: "/de.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "de"}}},
				{Path: "/fr.rom", Tags: []database.TagInfo{{Type: "lang", Tag: "fr"}}},
			},
			preferredLangs: []string{"en"},
			expectedCount:  2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered := titleshelper.FilterByPreferredLanguages(tt.results, tt.preferredLangs)
			assert.Len(t, filtered, tt.expectedCount)
			if len(tt.expectedPaths) > 0 {
				paths := make([]string, len(filtered))
				for i, r := range filtered {
					paths[i] = r.Path
				}
				assert.Equal(t, tt.expectedPaths, paths)
			}
		})
	}
}

func TestFilterOutVariants(t *testing.T) {
	tests := []struct {
		name          string
		description   string
		results       []database.SearchResultWithCursor
		expectedCount int
	}{
		{
			name: "filters out demos",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game Demo", Tags: []database.TagInfo{{Type: "unfinished", Tag: "demo"}}},
			},
			expectedCount: 1,
			description:   "should keep only main game",
		},
		{
			name: "filters out betas",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game Beta", Tags: []database.TagInfo{{Type: "unfinished", Tag: "beta"}}},
			},
			expectedCount: 1,
			description:   "should keep only main game",
		},
		{
			name: "filters out prototypes",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game Proto", Tags: []database.TagInfo{{Type: "unfinished", Tag: "proto"}}},
			},
			expectedCount: 1,
			description:   "should keep only main game",
		},
		{
			name: "filters out hacks",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game Hack", Tags: []database.TagInfo{{Type: "unlicensed", Tag: "hack"}}},
			},
			expectedCount: 1,
			description:   "should keep only main game",
		},
		{
			name: "filters out translations",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game (Translation)", Tags: []database.TagInfo{{Type: "unlicensed", Tag: "translation"}}},
			},
			expectedCount: 1,
			description:   "should keep only main game",
		},
		{
			name: "keeps all when no variants",
			results: []database.SearchResultWithCursor{
				{Name: "Game 1", Tags: []database.TagInfo{}},
				{Name: "Game 2", Tags: []database.TagInfo{}},
			},
			expectedCount: 2,
			description:   "should keep all games",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered := titleshelper.FilterOutVariants(tt.results)
			assert.Len(t, filtered, tt.expectedCount, tt.description)
		})
	}
}

func TestFilterOutRereleases(t *testing.T) {
	tests := []struct {
		name          string
		description   string
		results       []database.SearchResultWithCursor
		expectedCount int
	}{
		{
			name: "filters out rereleases",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game (Re-release)", Tags: []database.TagInfo{{Type: "rerelease", Tag: "true"}}},
			},
			expectedCount: 1,
			description:   "should keep only original",
		},
		{
			name: "filters out reboxed",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game (Reboxed)", Tags: []database.TagInfo{{Type: "reboxed", Tag: "true"}}},
			},
			expectedCount: 1,
			description:   "should keep only original",
		},
		{
			name: "keeps all originals",
			results: []database.SearchResultWithCursor{
				{Name: "Game 1", Tags: []database.TagInfo{}},
				{Name: "Game 2", Tags: []database.TagInfo{}},
			},
			expectedCount: 2,
			description:   "should keep all originals",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered := titleshelper.FilterOutRereleases(tt.results)
			assert.Len(t, filtered, tt.expectedCount, tt.description)
		})
	}
}

func TestSelectBestResult(t *testing.T) {
	tests := []struct {
		name         string
		expectedName string
		description  string
		results      []database.SearchResultWithCursor
		tagFilters   []zapscript.TagFilter
	}{
		{
			name: "single result returns that result",
			results: []database.SearchResultWithCursor{
				{Name: "Game 1", Path: "/test/game1.rom"},
			},
			expectedName: "Game 1",
			description:  "should return single result",
		},
		{
			name: "prefers user-specified tag filters",
			results: []database.SearchResultWithCursor{
				{Name: "Game (USA)", Tags: []database.TagInfo{{Type: "region", Tag: "us"}}},
				{Name: "Game (Japan)", Tags: []database.TagInfo{{Type: "region", Tag: "jp"}}},
			},
			tagFilters:   []zapscript.TagFilter{{Type: "region", Value: "jp"}},
			expectedName: "Game (Japan)",
			description:  "should prefer Japan region when specified",
		},
		{
			name: "prefers main game over demo",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game Demo", Tags: []database.TagInfo{{Type: "unfinished", Tag: "demo"}}},
			},
			expectedName: "Game",
			description:  "should filter out demo",
		},
		{
			name: "prefers original over rerelease",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Tags: []database.TagInfo{}},
				{Name: "Game (Re-release)", Tags: []database.TagInfo{{Type: "rerelease", Tag: "true"}}},
			},
			expectedName: "Game",
			description:  "should filter out rerelease",
		},
		{
			name: "alphabetical sorting as final tiebreaker",
			results: []database.SearchResultWithCursor{
				{Name: "Game", Path: "/test/z-game.rom"},
				{Name: "Game", Path: "/test/a-game.rom"},
			},
			expectedName: "Game",
			description:  "should pick alphabetically first filename",
		},
		{
			name: "year mismatch with region match has acceptable confidence",
			results: []database.SearchResultWithCursor{
				{Name: "Game (USA, 1992)", Tags: []database.TagInfo{
					{Type: "region", Tag: "us"},
					{Type: "year", Tag: "1992"},
				}},
			},
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND},
				{Type: "year", Value: "1991", Operator: zapscript.TagOperatorAND},
			},
			expectedName: "Game (USA, 1992)",
			description:  "year mismatch with matching region should have acceptable confidence (>0.40)",
		},
		{
			name: "exact year match preferred over mismatch",
			results: []database.SearchResultWithCursor{
				{Name: "Game (1992)", Tags: []database.TagInfo{{Type: "year", Tag: "1992"}}},
				{Name: "Game (1991)", Tags: []database.TagInfo{{Type: "year", Tag: "1991"}}},
			},
			tagFilters:   []zapscript.TagFilter{{Type: "year", Value: "1991", Operator: zapscript.TagOperatorAND}},
			expectedName: "Game (1991)",
			description:  "exact year match should be preferred",
		},
		{
			name: "region mismatch has harsh penalty vs year soft penalty",
			results: []database.SearchResultWithCursor{
				{Name: "Game (Japan, 1991)", Tags: []database.TagInfo{
					{Type: "region", Tag: "jp"},
					{Type: "year", Tag: "1991"},
				}},
			},
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us", Operator: zapscript.TagOperatorAND},
				{Type: "year", Value: "1991", Operator: zapscript.TagOperatorAND},
			},
			expectedName: "Game (Japan, 1991)",
			description:  "region mismatch with year match gets lower confidence than year mismatch with region match",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockConfig := &config.Instance{}
			const matchQuality = 1.0 // Exact match for test purposes
			emptyLaunchers := []platforms.Launcher{}
			result, confidence := titleshelper.SelectBestResult(
				tt.results, tt.tagFilters, mockConfig, matchQuality, emptyLaunchers)
			assert.Equal(t, tt.expectedName, result.Name, tt.description)
			// Verify that the result was actually selected (non-zero confidence)
			assert.Greater(t, confidence, 0.0, "%s: expected non-zero confidence", tt.description)
		})
	}
}

func TestHasAllTags(t *testing.T) {
	tests := []struct {
		name       string
		tagFilters []zapscript.TagFilter
		result     database.SearchResultWithCursor
		expected   bool
	}{
		{
			name: "has all required tags",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{
					{Type: "region", Tag: "us"},
					{Type: "lang", Tag: "en"},
				},
			},
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us"},
				{Type: "lang", Value: "en"},
			},
			expected: true,
		},
		{
			name: "missing one tag",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{
					{Type: "region", Tag: "us"},
				},
			},
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us"},
				{Type: "lang", Value: "en"},
			},
			expected: true, // missing tag type is neutral, not a conflict
		},
		{
			name: "wrong tag value",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{
					{Type: "region", Tag: "jp"},
				},
			},
			tagFilters: []zapscript.TagFilter{
				{Type: "region", Value: "us"},
			},
			expected: false,
		},
		{
			name: "no filters means match all",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{},
			},
			tagFilters: []zapscript.TagFilter{},
			expected:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := titleshelper.HasAllTags(&tt.result, tt.tagFilters)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsVariant(t *testing.T) {
	tests := []struct {
		name     string
		result   database.SearchResultWithCursor
		expected bool
	}{
		{
			name: "demo is variant",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeUnfinished), Tag: string(tags.TagUnfinishedDemo)}},
			},
			expected: true,
		},
		{
			name: "beta is variant",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeUnfinished), Tag: string(tags.TagUnfinishedBeta)}},
			},
			expected: true,
		},
		{
			name: "prototype is variant",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeUnfinished), Tag: string(tags.TagUnfinishedProto)}},
			},
			expected: true,
		},
		{
			name: "hack is variant",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeUnlicensed), Tag: string(tags.TagUnlicensedHack)}},
			},
			expected: true,
		},
		{
			name: "regular game is not variant",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: "region", Tag: "us"}},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := titleshelper.IsVariant(&tt.result)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsRerelease(t *testing.T) {
	tests := []struct {
		name     string
		result   database.SearchResultWithCursor
		expected bool
	}{
		{
			name: "rerelease tag marks as rerelease",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeRerelease), Tag: "true"}},
			},
			expected: true,
		},
		{
			name: "reboxed tag marks as rerelease",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: string(tags.TagTypeReboxed), Tag: "true"}},
			},
			expected: true,
		},
		{
			name: "original game is not rerelease",
			result: database.SearchResultWithCursor{
				Tags: []database.TagInfo{{Type: "region", Tag: "us"}},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := titleshelper.IsRerelease(&tt.result)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg := &config.Instance{}

	regions := cfg.DefaultRegions()
	langs := cfg.DefaultLangs()

	assert.Equal(t, []string{"us", "world"}, regions)
	assert.Equal(t, []string{"en"}, langs)
}

// TestCmdTitleCacheBehavior tests cache hit/miss scenarios
func TestCmdTitleCacheBehavior(t *testing.T) {
	t.Run("Cache hit - should not search database", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		systemID := "SNES"
		slug := "supermarioworld"

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		// Mock cache hit - the cached resolution and the media it names come
		// back from one read, which is all a launch needs.
		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, systemID, slug, []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{
				MediaDBID: 123, Strategy: "strategy_exact_match", Confidence: 0.65,
			}, database.SearchResultWithCursor{
				MediaID: 123, SystemID: systemID, Name: "Super Mario World", Path: "/cached/path.smc",
			}, true)
		mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
			Return([]database.MediaProperty{}, nil).Maybe()

		// Platform launch should be called with cached path
		mockPlatform.On(
			"LaunchMedia", mock.Anything, "/cached/path.smc", mock.Anything, mock.Anything, mock.Anything,
		).Return(nil)

		// SearchMediaBySlug should NOT be called when cache hits
		result, err := cmdTitle(mockPlatform, env)

		require.NoError(t, err)
		assert.True(t, result.MediaChanged)
		assert.Equal(t, "strategy_exact_match", result.Strategy)
		// The cached match scored below acceptable, and a cache hit must say so.
		assert.InDelta(t, 0.65, result.Confidence, 0.001)
		mockMediaDB.AssertExpectations(t)
		mockPlatform.AssertExpectations(t)

		// Verify SearchMediaBySlug was NOT called
		mockMediaDB.AssertNotCalled(t, "SearchMediaBySlug")
		mockMediaDB.AssertNotCalled(t, "GetMediaByDBID")
	})

	t.Run("Cache miss - should search and update cache", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		systemID := "SNES"
		slug := "supermarioworld"

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		// Mock cache miss
		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, systemID, slug, []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

		expectedResults := []database.SearchResultWithCursor{
			{
				MediaID:  123,
				SystemID: systemID,
				Name:     "Super Mario World",
				Path:     "/test/smw.smc",
			},
		}
		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, systemID, slug, []zapscript.TagFilter(nil)).
			Return(expectedResults, nil)

		// Should update cache after successful search
		waitCache := waitForAsyncMockCall(mockMediaDB.On("SetCachedSlugResolution",
			mock.Anything, systemID, slug, []zapscript.TagFilter(nil),
			helpers.SlugResolutionMatcher(123)).
			Return(nil).Once())

		mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
			Return([]database.MediaProperty{}, nil).Once()

		// The cache is written once the media has started, so the write does
		// not compete with the launch.
		cachedBeforeLaunch := true
		mockPlatform.On(
			"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		).Return(nil).Run(func(mock.Arguments) {
			cachedBeforeLaunch = slices.ContainsFunc(mockMediaDB.Calls, func(c mock.Call) bool {
				return c.Method == "SetCachedSlugResolution"
			})
		})

		result, err := cmdTitle(mockPlatform, env)

		require.NoError(t, err)
		assert.True(t, result.MediaChanged)
		assert.Equal(t, "strategy_exact_match", result.Strategy)
		assert.InDelta(t, 1.0, result.Confidence, 0.001)
		assert.False(t, cachedBeforeLaunch, "the resolution was cached before the launch")
		waitCache()
		mockMediaDB.AssertExpectations(t)
		mockPlatform.AssertExpectations(t)
	})

	t.Run("Cache with different tag filters", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		systemID := "SNES"
		slug := "supermarioworld"
		tags1 := []zapscript.TagFilter{{Type: "region", Value: "usa", Operator: zapscript.TagOperatorAND}}
		tags2 := []zapscript.TagFilter{{Type: "region", Value: "jp", Operator: zapscript.TagOperatorAND}}

		// First call with USA tag
		cmd1 := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{"tags": "region:usa"}),
		}

		env1 := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd1,
		}

		// Cache miss for USA version
		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, systemID, slug, tags1).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false).Once()

		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, systemID, slug, tags1).
			Return([]database.SearchResultWithCursor{
				{MediaID: 100, SystemID: systemID, Path: "/usa.smc"},
			}, nil).Once()

		waitCache1 := waitForAsyncMockCall(mockMediaDB.On("SetCachedSlugResolution",
			mock.Anything, systemID, slug, tags1, helpers.SlugResolutionMatcher(100)).
			Return(nil).Once())

		mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(100)).
			Return([]database.MediaProperty{}, nil).Once()

		mockPlatform.On(
			"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		).Return(nil).Once()

		_, err := cmdTitle(mockPlatform, env1)
		require.NoError(t, err)
		waitCache1()

		// Second call with different tags should not use same cache
		cmd2 := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{"tags": "region:jp"}),
		}

		env2 := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd2,
		}

		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, systemID, slug, tags2).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false).Once()

		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, systemID, slug, tags2).
			Return([]database.SearchResultWithCursor{
				{MediaID: 200, SystemID: systemID, Path: "/jp.smc"},
			}, nil).Once()

		waitCache2 := waitForAsyncMockCall(mockMediaDB.On("SetCachedSlugResolution",
			mock.Anything, systemID, slug, tags2, helpers.SlugResolutionMatcher(200)).
			Return(nil).Once())

		mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(200)).
			Return([]database.MediaProperty{}, nil).Once()

		mockPlatform.On(
			"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		).Return(nil).Once()

		_, err = cmdTitle(mockPlatform, env2)
		require.NoError(t, err)
		waitCache2()

		mockMediaDB.AssertExpectations(t)
		mockPlatform.AssertExpectations(t)
	})
}

// TestCmdTitleErrorHandling tests error scenarios
func TestCmdTitleErrorHandling(t *testing.T) {
	t.Run("Database search error", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, "SNES", "supermarioworld", []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, "SNES", "supermarioworld", []zapscript.TagFilter(nil)).
			Return([]database.SearchResultWithCursor{}, assert.AnError)

		_, err := cmdTitle(mockPlatform, env)

		require.Error(t, err)
		mockMediaDB.AssertExpectations(t)
	})

	t.Run("Platform launch error", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, "SNES", "supermarioworld", []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

		expectedResults := []database.SearchResultWithCursor{
			{MediaID: 123, SystemID: "SNES", Name: "Super Mario World", Path: "/test/smw.smc"},
		}
		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, "SNES", "supermarioworld", []zapscript.TagFilter(nil)).
			Return(expectedResults, nil)

		// Cache will be set before platform launch attempt
		mockMediaDB.On("SetCachedSlugResolution",
			mock.Anything, "SNES", "supermarioworld", []zapscript.TagFilter(nil),
			helpers.SlugResolutionMatcher(123)).
			Return(nil).Maybe()

		mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
			Return([]database.MediaProperty{}, nil).Once()

		// Platform launch fails
		mockPlatform.On("LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(assert.AnError)

		_, err := cmdTitle(mockPlatform, env)

		require.Error(t, err)
		mockMediaDB.AssertExpectations(t)
		mockPlatform.AssertExpectations(t)
	})

	t.Run("Invalid tag filter format", func(t *testing.T) {
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/Super Mario World"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{"tags": "invalid_format"}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: &database.Database{},
			Cmd:      cmd,
		}

		// With hard-fail validation, invalid tags should fail immediately
		_, err := cmdTitle(mockPlatform, env)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid advanced arguments")
	})

	t.Run("No results found", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/NonexistentGame12345"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, "SNES", "nonexistentgame12345", []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

		// All search strategies return empty
		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, "SNES", mock.AnythingOfType("string"), mock.Anything).
			Return([]database.SearchResultWithCursor{}, nil).Maybe()

		mockMediaDB.On("SearchMediaBySecondarySlug",
			mock.Anything, "SNES", mock.AnythingOfType("string"), mock.Anything).
			Return([]database.SearchResultWithCursor{}, nil).Maybe()

		mockMediaDB.On("SearchMediaBySlugPrefix",
			mock.Anything, "SNES", mock.AnythingOfType("string"), mock.Anything).
			Return([]database.SearchResultWithCursor{}, nil).Maybe()

		mockMediaDB.On("SearchMediaBySlugIn",
			mock.Anything, "SNES", mock.Anything, mock.Anything).
			Return([]database.SearchResultWithCursor{}, nil).Maybe()

		mockMediaDB.On("GetTitlesWithPreFilter",
			mock.Anything, "SNES", mock.AnythingOfType("int"), mock.AnythingOfType("int"),
			mock.AnythingOfType("int"), mock.AnythingOfType("int")).
			Return([]database.MediaTitle{}, nil).Maybe()

		_, err := cmdTitle(mockPlatform, env)

		require.Error(t, err)
		require.ErrorIs(t, err, titleshelper.ErrNoMatch)
		mockMediaDB.AssertExpectations(t)
	})
}

// TestCmdTitlePerformance tests performance-related scenarios
func TestCmdTitlePerformance(t *testing.T) {
	t.Run("Large result set filtering", func(t *testing.T) {
		mockMediaDB := helpers.NewMockMediaDBI()
		mockPlatform := newMockPlatformWithLaunchers()
		mockPlaylistController := playlists.PlaylistController{}
		mockConfig := &config.Instance{}

		db := &database.Database{
			MediaDB: mockMediaDB,
		}

		cmd := zapscript.Command{
			Name:    "launch.title",
			Args:    []string{"snes/mario"},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		}

		env := platforms.CmdEnv{
			Playlist: mockPlaylistController,
			Cfg:      mockConfig,
			Database: db,
			Cmd:      cmd,
		}

		// Create 100 results to test filtering performance
		results := make([]database.SearchResultWithCursor, 100)
		for i := range results {
			results[i] = database.SearchResultWithCursor{
				MediaID:  int64(i),
				SystemID: "SNES",
				Name:     "Mario Game",
				Path:     "/test/mario" + string(rune(i)) + ".smc",
				Tags: []database.TagInfo{
					{Type: "region", Tag: "usa"},
				},
			}
		}

		mockMediaDB.On("GetCachedSlugResolutionMedia",
			mock.Anything, "SNES", "mario", []zapscript.TagFilter(nil)).
			Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)

		mockMediaDB.On("SearchMediaBySlug",
			mock.Anything, "SNES", "mario", []zapscript.TagFilter(nil)).
			Return(results, nil)

		mockMediaDB.On("SetCachedSlugResolution",
			mock.Anything, "SNES", "mario", []zapscript.TagFilter(nil),
			mock.AnythingOfType("database.SlugResolution")).
			Return(nil).Maybe()

		mockPlatform.On(
			"LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		).Return(nil)

		result, err := cmdTitle(mockPlatform, env)

		require.NoError(t, err)
		assert.True(t, result.MediaChanged)
		assert.Equal(t, "strategy_exact_match", result.Strategy)
		assert.InDelta(t, 1.0, result.Confidence, 0.001)
		mockMediaDB.AssertExpectations(t)
		mockPlatform.AssertExpectations(t)
	})
}

// TestCmdTitleLaunchesContainerCueForTruncatedDiscFolder is the reported symptom
// end to end. Every file in a disc folder shares one MediaTitle and the slug
// search is capped, so the only candidate here is a bin track — exactly what the
// device returned when @PSX/B_064 booted "B_064 (Track 001).bin". The launcher
// must still be handed the cue sheet.
func TestCmdTitleLaunchesContainerCueForTruncatedDiscFolder(t *testing.T) {
	t.Parallel()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockPlatform := newMockPlatformWithLaunchers()

	discDir := "/games/PSX/B_064/"
	trackPath := discDir + "B_064 (Track 001).bin"
	cuePath := discDir + "B_064.cue"

	mockMediaDB.On("GetCachedSlugResolutionMedia", mock.Anything, "PSX", mock.Anything, []zapscript.TagFilter(nil)).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
	mockMediaDB.On("SearchMediaBySlug", mock.Anything, "PSX", mock.Anything, []zapscript.TagFilter(nil)).
		Return([]database.SearchResultWithCursor{{
			SystemID: "PSX", Name: "B_064", Path: trackPath, MediaID: 7,
		}}, nil)
	mockMediaDB.On("FindSingleContainerLaunchMediaBySystemID", mock.Anything, "PSX", discDir).
		Return(&database.Media{DBID: 99, Path: cuePath}, nil)
	mockMediaDB.On("GetMediaByDBID", mock.Anything, int64(99)).
		Return(database.SearchResultWithCursor{
			SystemID: "PSX", Name: "B_064", Path: cuePath, MediaID: 99,
		}, nil)
	mockMediaDB.On("SetCachedSlugResolution", mock.Anything, "PSX", mock.Anything, []zapscript.TagFilter(nil),
		mock.AnythingOfType("database.SlugResolution")).Return(nil).Maybe()
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, mock.AnythingOfType("int64")).
		Return([]database.MediaProperty{}, nil).Maybe()
	mockPlatform.On("LaunchMedia", mock.Anything, cuePath, mock.Anything, mock.Anything, mock.Anything).
		Return(nil)

	result, err := cmdTitle(mockPlatform, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{},
		Cfg:      &config.Instance{},
		Database: &database.Database{MediaDB: mockMediaDB},
		Cmd:      zapscript.Command{Name: "launch.title", Args: []string{"PSX/B_064"}},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
	mockPlatform.AssertNotCalled(t, "LaunchMedia",
		mock.Anything, trackPath, mock.Anything, mock.Anything, mock.Anything)
}

// fallbackTitleDB answers title searches for one system and finds nothing in
// any other.
func fallbackTitleDB(system, path string) *helpers.MockMediaDBI {
	db := helpers.NewMockMediaDBI()
	db.On("GetCachedSlugResolutionMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false).Maybe()
	db.On("SetCachedSlugResolution", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()
	db.On("SearchMediaBySlug", mock.Anything, system, mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{{SystemID: system, Name: "doom1_shareware", Path: path}}, nil).Maybe()
	db.On("SearchMediaBySlug", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil).Maybe()
	db.On("SearchMediaBySlugPrefix", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil).Maybe()
	db.On("SearchMediaBySecondarySlug", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil).Maybe()
	db.On("SearchMediaBySlugIn", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SearchResultWithCursor{}, nil).Maybe()
	db.On("GetTitlesWithPreFilter", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		mock.Anything).Return([]database.MediaTitle{}, nil).Maybe()
	db.On("GetMediaPropertyMetadata", mock.Anything, mock.Anything).
		Return([]database.MediaProperty{}, nil).Maybe()
	return db
}

// Batocera, 2026-10-26: Doom WADs moved from DOS to the new Doom system on the
// first reindex, and every @DOS/... card written for them found nothing. A
// title missing from its system is looked for in the system's fallbacks.
func TestCmdTitleFindsTitleInFallbackSystem(t *testing.T) {
	t.Parallel()

	wad := "/userdata/roms/prboom/doom1_shareware.wad"
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{
		{ID: "DOSBox", SystemID: "DOS"},
		{ID: "PRBoom", SystemID: "Doom"},
	}).Maybe()
	mockPlatform.On("LaunchMedia", mock.Anything, wad, mock.MatchedBy(func(l *platforms.Launcher) bool {
		return l == nil || l.ID != "DOSBox"
	}), mock.Anything, mock.Anything).Return(nil)

	cfg := &config.Instance{}
	cfg.SetLauncherPreference([]string{"DOSBox"})
	result, err := cmdTitle(mockPlatform, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: fallbackTitleDB("Doom", wad)},
		Cmd:      zapscript.Command{Name: "launch.title", Args: []string{"DOS/doom1_shareware"}},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

// A title the named system does have is never swapped for a fallback's.
func TestCmdTitlePrefersItsOwnSystem(t *testing.T) {
	t.Parallel()

	exe := "/games/dos/doom.exe"
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	mockPlatform.On("LaunchMedia", mock.Anything, exe, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	_, err := cmdTitle(mockPlatform, platforms.CmdEnv{
		Playlist: playlists.PlaylistController{},
		Cfg:      &config.Instance{},
		Database: &database.Database{MediaDB: fallbackTitleDB("DOS", exe)},
		Cmd:      zapscript.Command{Name: "launch.title", Args: []string{"DOS/doom1_shareware"}},
	})

	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

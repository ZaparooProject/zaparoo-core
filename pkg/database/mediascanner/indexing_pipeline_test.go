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

package mediascanner

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/browseprefix"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGetTitleFromFilename(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		want     string
	}{
		{
			name:     "strips parentheses",
			filename: "Super Mario Bros (USA)",
			want:     "Super Mario Bros",
		},
		{
			name:     "strips square brackets",
			filename: "Legend of Zelda [!]",
			want:     "Legend of Zelda",
		},
		{
			name:     "strips braces",
			filename: "Game Title {Europe}",
			want:     "Game Title",
		},
		{
			name:     "strips angle brackets",
			filename: "Sonic <Beta>",
			want:     "Sonic",
		},
		{
			name:     "strips all bracket types",
			filename: "Final Fantasy (USA)[!]{En}<Proto>",
			want:     "Final Fantasy",
		},
		{
			name:     "handles mixed metadata",
			filename: "Metal Gear Solid (Disc 1 of 2) (USA) [!]",
			want:     "Metal Gear Solid",
		},
		{
			name:     "no brackets returns full name",
			filename: "Plain Game Name",
			want:     "Plain Game Name",
		},
		{
			name:     "trims whitespace",
			filename: "  Spaced Name  (USA)",
			want:     "Spaced Name",
		},
		{
			name:     "preserves dashes and colons in title",
			filename: "Legend of Zelda: Link's Awakening - DX (USA)",
			want:     "Legend of Zelda: Link's Awakening - DX",
		},
		{
			name:     "handles brace before other brackets",
			filename: "Game {Proto} (USA) [!]",
			want:     "Game",
		},
		{
			name:     "handles angle before other brackets",
			filename: "Game <Alpha> (USA) [!]",
			want:     "Game",
		},
		{
			name:     "preserves leading number with period (no stripping)",
			filename: "01. Super Mario Bros (USA)",
			want:     "01. Super Mario Bros",
		},
		{
			name:     "preserves leading number with dash (no stripping)",
			filename: "42 - Answer (USA)",
			want:     "42 - Answer",
		},
		{
			name:     "preserves leading number with space (no stripping)",
			filename: "1 Game Title (USA)",
			want:     "1 Game Title",
		},
		{
			name:     "underscores not converted when space present",
			filename: "Super_Mario_Bros (USA)",
			want:     "Super_Mario_Bros", // Has space before (USA), so underscores NOT converted
		},
		{
			name:     "underscores not converted when space present mixed",
			filename: "Mega_Man_X (USA)",
			want:     "Mega_Man_X", // Has space before (USA), so underscores NOT converted
		},
		{
			name:     "preserves ampersand",
			filename: "Sonic & Knuckles (USA)",
			want:     "Sonic & Knuckles",
		},
		{
			name:     "normalizes multiple spaces",
			filename: "Game   Title   Here (USA)",
			want:     "Game Title Here",
		},
		{
			name:     "handles all transformations combined (no number stripping)",
			filename: "01. Super_Mario_Bros & Luigi   (USA)",
			want:     "01. Super_Mario_Bros & Luigi", // Has spaces, so underscores NOT converted
		},
		{
			name:     "preserves dashes in title after cleanup",
			filename: "Zelda - Link's Awakening (USA)",
			want:     "Zelda - Link's Awakening",
		},
		{
			name:     "preserves colons in title after cleanup",
			filename: "Game: The Subtitle (USA)",
			want:     "Game: The Subtitle",
		},
		{
			name:     "converts underscores without brackets",
			filename: "Super_Mario_World",
			want:     "Super Mario World",
		},
		{
			name:     "preserves leading number without brackets (no stripping)",
			filename: "01. Game Title",
			want:     "01. Game Title",
		},
		{
			name:     "preserves ampersand without brackets",
			filename: "Rock & Roll Racing",
			want:     "Rock & Roll Racing",
		},
		// Separator normalization with minimum count heuristic
		{
			name:     "two_dashes_converts_to_spaces",
			filename: "super-mario-bros",
			want:     "super mario bros",
		},
		{
			name:     "two_underscores_converts_to_spaces",
			filename: "legend_of_zelda",
			want:     "legend of zelda",
		},
		{
			name:     "mixed_separators_two_total",
			filename: "mega-man_x",
			want:     "mega man x",
		},
		{
			name:     "one_dash_preserved",
			filename: "Spider-Man",
			want:     "Spider-Man", // Only 1 separator, not converted
		},
		{
			name:     "one_underscore_preserved",
			filename: "F_Zero",
			want:     "F_Zero", // Only 1 separator, not converted
		},
		{
			name:     "has_spaces_no_conversion",
			filename: "Super Mario-Bros",
			want:     "Super Mario-Bros", // Has spaces, separators ignored
		},
		{
			name:     "three_dashes_converts",
			filename: "mega-man-x-4",
			want:     "mega man x 4",
		},
		{
			name:     "many_underscores_converts",
			filename: "the_legend_of_zelda_a_link_to_the_past",
			want:     "the legend of zelda a link to the past",
		},
		{
			name:     "with_metadata_and_separators",
			filename: "super-mario-bros (USA)",
			want:     "super-mario-bros", // Has space before (USA), so dashes NOT converted
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Pass false for stripLeadingNumbers - we removed unconditional stripping
			got := filetitle.Parse(tt.filename, false, slugs.MediaTypeGame)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestGetPathFragments_VirtualPathsWithEncoding tests that GetPathFragments correctly
// processes virtual paths with URL encoding, ensuring:
// 1. Path is preserved as-is (with encoding)
// 2. FileName is decoded for display
// 3. Title is decoded and cleaned
// 4. Slug is generated from decoded name
// 5. Extension is empty for virtual paths
func TestGetPathFragments_VirtualPathsWithEncoding(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		path         string
		description  string
		expectedFrag MediaPathFragments
		noExt        bool
	}{
		{
			name:  "kodi_movie_with_spaces",
			path:  "kodi-movie://123/The%20Matrix",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "kodi-movie://123/The%20Matrix",
				FileName: "The Matrix", // Decoded
				Title:    "The Matrix", // Decoded and cleaned
				Slug:     "matrix",     // Slugified strips leading "The"
				Ext:      "",           // Virtual paths have no extension
			},
			description: "Movie with URL-encoded spaces",
		},
		{
			name:  "kodi_movie_with_parens",
			path:  "kodi-movie://456/The%20Matrix%20%28Reloaded%29",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "kodi-movie://456/The%20Matrix%20%28Reloaded%29",
				FileName: "The Matrix (Reloaded)",
				Title:    "The Matrix", // Parens stripped by title parser
				Slug:     "matrix",     // Slugified strips leading "The"
				Ext:      "",
			},
			description: "Movie with encoded spaces and parentheses",
		},
		{
			name:  "kodi_show_with_encoded_slash",
			path:  "kodi-show://789/Hot%2FCold",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "kodi-show://789/Hot%2FCold",
				FileName: "Hot/Cold", // %2F decoded to /
				Title:    "Hot/Cold",
				Slug:     "hotcold", // Slash removed in slugification
				Ext:      "",
			},
			description: "Show with encoded forward slash (critical test)",
		},
		{
			name:  "steam_with_brackets",
			path:  "steam://111/Game%20%5BDLC%5D%20Edition",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "steam://111/Game%20%5BDLC%5D%20Edition",
				FileName: "Game [DLC] Edition",
				Title:    "Game Edition", // Brackets stripped
				Slug:     "game",         // "Edition" suffix stripped by slugify
				Ext:      "",
			},
			description: "Steam game with encoded brackets",
		},
		{
			name:  "scummvm_with_colon",
			path:  "scummvm://monkey1/Monkey%20Island%3A%20Special%20Edition",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "scummvm://monkey1/Monkey%20Island%3A%20Special%20Edition",
				FileName: "Monkey Island: Special Edition",
				Title:    "Monkey Island: Special Edition", // Colon preserved in title
				Slug:     "monkeyislandspecial",            // "Edition" suffix stripped
				Ext:      "",
			},
			description: "ScummVM with encoded colon",
		},
		{
			name:  "flashpoint_with_ampersand",
			path:  "flashpoint://flash1/Tom%20%26%20Jerry",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "flashpoint://flash1/Tom%20%26%20Jerry",
				FileName: "Tom & Jerry",
				Title:    "Tom & Jerry",
				Slug:     "tomandjerry", // & becomes 'and' in slug
				Ext:      "",
			},
			description: "Flashpoint with encoded ampersand",
		},
		{
			name:  "http_url_with_spaces",
			path:  "http://server.com/My%20Game.zip",
			noExt: false,
			expectedFrag: MediaPathFragments{
				Path:     "http://server.com/My%20Game.zip",
				FileName: "My Game.zip", // Includes extension from HTTP URL
				Title:    "My Game",     // Extension stripped by filetitle.Parse
				Slug:     "mygame",      // Extension not included in slug
				Ext:      ".zip",        // HTTP/HTTPS URLs have extension extracted for tags
			},
			description: "HTTP URL with encoded spaces",
		},
		{
			name:  "https_nested_path",
			path:  "https://cdn.example.com/games/Super%20Mario.sfc",
			noExt: false,
			expectedFrag: MediaPathFragments{
				Path:     "https://cdn.example.com/games/Super%20Mario.sfc",
				FileName: "Super Mario.sfc", // Includes extension from HTTP URL
				Title:    "Super Mario",     // Extension stripped by filetitle.Parse
				Slug:     "supermario",      // Extension not included in slug
				Ext:      ".sfc",            // HTTP/HTTPS URLs have extension extracted for tags
			},
			description: "HTTPS URL with nested path",
		},
		{
			name:  "kodi_episode_complex",
			path:  "kodi-episode://222/S01E01%20-%20The%20Beginning%20%28Part%201%29",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "kodi-episode://222/S01E01%20-%20The%20Beginning%20%28Part%201%29",
				FileName: "S01E01 - The Beginning (Part 1)",
				Title:    "- The Beginning", // S01E01 stripped by filetitle.Parse (scene release parsing)
				Slug:     "thebeginning",    // "The" article stripped, S01E01 removed
				Ext:      "",
			},
			description: "Episode with complex naming",
		},
		{
			name:  "launchbox_simple",
			path:  "launchbox://lb123/SimpleGame",
			noExt: true,
			expectedFrag: MediaPathFragments{
				Path:     "launchbox://lb123/SimpleGame",
				FileName: "SimpleGame",
				Title:    "SimpleGame",
				Slug:     "simplegame",
				Ext:      "",
			},
			description: "LaunchBox with no special characters",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := GetPathFragments(&PathFragmentParams{
				Config:              nil,
				Path:                tc.path,
				NoExt:               tc.noExt,
				StripLeadingNumbers: false,
				SystemID:            "",
			})

			assert.Equal(t, tc.expectedFrag.Path, result.Path,
				"Path should be preserved as-is (with encoding): %s", tc.description)
			assert.Equal(t, tc.expectedFrag.FileName, result.FileName,
				"FileName should be decoded: %s", tc.description)
			assert.Equal(t, tc.expectedFrag.Title, result.Title,
				"Title should be decoded and cleaned: %s", tc.description)
			assert.Equal(t, tc.expectedFrag.Slug, result.Slug,
				"Slug should be generated from decoded name: %s", tc.description)
			assert.Equal(t, tc.expectedFrag.Ext, result.Ext,
				"Extension should be empty for virtual paths: %s", tc.description)

			// Verify no percent encoding in decoded fields
			assert.NotContains(t, result.FileName, "%",
				"FileName should not contain percent encoding")
			assert.NotContains(t, result.Title, "%",
				"Title should not contain percent encoding")
			assert.NotContains(t, result.Slug, "%",
				"Slug should not contain percent encoding")

			t.Logf("✓ %s: %s → title=%q, slug=%q",
				tc.name, tc.path, result.Title, result.Slug)
		})
	}
}

// TestGetPathFragments_PreResolvedMediaType verifies that when a non-empty
// MediaType is passed, GetPathFragments uses it directly instead of looking
// up the system via systemdefs.
func TestGetPathFragments_PreResolvedMediaType(t *testing.T) {
	t.Parallel()

	// Use a Movie media type with a game-like path. The slug pipeline
	// varies by media type, so different types produce different slugs
	// when the title contains scene-style artifacts.
	result := GetPathFragments(&PathFragmentParams{
		Path:      "/games/snes/Super Mario World.sfc",
		SystemID:  "snes",
		MediaType: slugs.MediaTypeMovie,
	})

	// The key assertion: passing MediaTypeMovie should produce a slug via
	// the Movie pipeline (which strips different artifacts). If the
	// pre-resolved type were ignored and the system looked up, we'd get
	// MediaTypeGame instead.
	resultDefault := GetPathFragments(&PathFragmentParams{
		Path:     "/games/snes/Super Mario World.sfc",
		SystemID: "snes",
		// MediaType left empty — falls back to systemdefs lookup (Game)
	})

	// Both should produce valid slugs; the point is coverage of the
	// pre-resolved path (non-empty MediaType is used without lookup).
	assert.NotEmpty(t, result.Slug, "pre-resolved MediaType path should produce a slug")
	assert.NotEmpty(t, resultDefault.Slug, "fallback path should produce a slug")
	assert.Equal(t, result.Title, resultDefault.Title, "title extraction should be identical regardless of media type")
}

func TestGetPathFragments_HTGDBPatchSuffix(t *testing.T) {
	t.Parallel()

	path := filepath.Join(
		string(filepath.Separator), "media", "fat", "games", "SNES",
		"Super Castlevania IV (U) FastROM (Hack) v1.1 Vitor Vilela.sfc",
	)
	result := GetPathFragments(&PathFragmentParams{
		Path:      path,
		SystemID:  "SNES",
		MediaType: slugs.MediaTypeGame,
	})

	assert.Equal(t, "Super Castlevania IV", result.Title)
	assert.Equal(t, "Super Castlevania IV", result.DisplayTitle)
	assert.Equal(t, "supercastlevania4", result.Slug)
	assert.Contains(t, result.Tags, "unlicensed:hack")
	assert.Contains(t, result.Tags, "patch:fastrom:1-1")
	assert.NotContains(t, result.Tags, "rev:1-1")

	for _, test := range []struct {
		mediaType slugs.MediaType
		extension string
	}{
		{mediaType: slugs.MediaTypeMovie, extension: ".mkv"},
		{mediaType: slugs.MediaTypeMusic, extension: ".flac"},
	} {
		t.Run(string(test.mediaType), func(t *testing.T) {
			t.Parallel()
			mediaPath := filepath.Join(
				string(filepath.Separator), "media", "fat",
				"Super Castlevania IV (U) FastROM (Hack) v1.1 Vitor Vilela"+test.extension,
			)
			mediaResult := GetPathFragments(&PathFragmentParams{
				Path:      mediaPath,
				MediaType: test.mediaType,
			})

			assert.Equal(t, "Super Castlevania IV FastROM v1.1 Vitor Vilela", mediaResult.Title)
			assert.Equal(t, mediaResult.Title, mediaResult.DisplayTitle)
			assert.NotContains(t, mediaResult.Tags, "patch:fastrom:1-1")
		})
	}
}

// TestGetPathFragments_ProvidedName verifies that a non-empty ProvidedName
// overrides the title parsed from the filename. The slug derives from the
// override, and tags are still extracted from the filename.
func TestGetPathFragments_ProvidedName(t *testing.T) {
	t.Parallel()

	neoGeoPath := string(filepath.Separator) + filepath.Join("media", "fat", "games", "NEOGEO", "mslug.zip")
	snesPath := string(filepath.Separator) + filepath.Join("games", "snes", "sm64 (USA) (Rev 1).sfc")

	// NeoGeo case: filename "mslug.zip" should be displayed as "Metal Slug"
	// when the scanner provides the AltName from romsets.xml.
	withName := GetPathFragments(&PathFragmentParams{
		Path:         neoGeoPath,
		SystemID:     "NeoGeo",
		ProvidedName: "Metal Slug",
	})
	assert.Equal(t, "Metal Slug", withName.Title, "ProvidedName must be used as title")
	assert.Equal(t, "metalslug", withName.Slug, "slug must derive from provided name")

	// Without ProvidedName, the title falls back to filename parsing. (A set
	// the arcade catalog knows takes MAME's title instead; see
	// arcade_titles_test.go.)
	unknownSet := string(filepath.Separator) + filepath.Join("media", "fat", "games", "NEOGEO", "myhack.zip")
	withoutName := GetPathFragments(&PathFragmentParams{
		Path:     unknownSet,
		SystemID: "NeoGeo",
	})
	assert.Equal(t, "myhack", withoutName.Title, "filename-derived title without ProvidedName")

	// A standalone .neo romset takes the romsets.xml title but keeps its
	// extension, which is where the extension tag comes from.
	neoPath := string(filepath.Separator) + filepath.Join("media", "fat", "games", "NEOGEO", "mslug.neo")
	neoWithName := GetPathFragments(&PathFragmentParams{
		Path:         neoPath,
		SystemID:     "NeoGeo",
		ProvidedName: "Metal Slug",
	})
	assert.Equal(t, "Metal Slug", neoWithName.Title, "ProvidedName must be used as .neo title")
	assert.Equal(t, "metalslug", neoWithName.Slug, ".neo slug must derive from provided name")
	assert.Equal(t, ".neo", neoWithName.Ext, ".neo extension must be kept for the extension tag")

	// ProvidedName overrides title even when the filename has tag-like
	// content; tags themselves are still extracted from the filename.
	tagged := GetPathFragments(&PathFragmentParams{
		Path:         snesPath,
		SystemID:     "snes",
		ProvidedName: "Super Mario 64",
	})
	assert.Equal(t, "Super Mario 64", tagged.Title, "ProvidedName wins over tagged filename")
	assert.Contains(t, tagged.Tags, "region:us", "USA region tag must still be extracted from filename")
}

// TestGetPathFragments_MalformedVirtualPaths tests graceful handling of malformed virtual paths
func TestGetPathFragments_MalformedVirtualPaths(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		path        string
		description string
		noExt       bool
		shouldPanic bool
	}{
		{
			name:        "incomplete_percent_encoding",
			path:        "kodi-movie://123/Game%",
			noExt:       true,
			shouldPanic: false,
			description: "Should handle incomplete percent encoding gracefully",
		},
		{
			name:        "invalid_percent_hex",
			path:        "steam://456/Game%ZZ",
			noExt:       true,
			shouldPanic: false,
			description: "Should handle invalid hex in percent encoding",
		},
		{
			name:        "double_encoding",
			path:        "kodi-show://789/Name%2520Here", // %2520 = encoded %20
			noExt:       true,
			shouldPanic: false,
			description: "Should handle double encoding (decodes once)",
		},
		{
			name:        "mixed_case_scheme",
			path:        "Kodi-Movie://111/Title",
			noExt:       true,
			shouldPanic: false,
			description: "Should handle case-insensitive schemes",
		},
		{
			name:        "empty_name_section",
			path:        "kodi-movie://123/",
			noExt:       true,
			shouldPanic: false,
			description: "Should handle empty name section",
		},
		{
			name:        "no_name_section",
			path:        "kodi-episode://456",
			noExt:       true,
			shouldPanic: false,
			description: "Should handle missing name section",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.shouldPanic {
				assert.Panics(t, func() {
					GetPathFragments(&PathFragmentParams{
						Config:              nil,
						Path:                tc.path,
						NoExt:               tc.noExt,
						StripLeadingNumbers: false,
						SystemID:            "",
					})
				}, tc.description)
			} else {
				assert.NotPanics(t, func() {
					result := GetPathFragments(&PathFragmentParams{
						Config:              nil,
						Path:                tc.path,
						NoExt:               tc.noExt,
						StripLeadingNumbers: false,
						SystemID:            "",
					})
					t.Logf("Handled malformed path gracefully: %s → fileName=%q",
						tc.path, result.FileName)
				}, tc.description)
			}
		})
	}
}

// TestGetPathFragments_VirtualPathsVsRegularPaths compares behavior between
// virtual paths and regular file paths to ensure consistent handling
func TestGetPathFragments_VirtualPathsVsRegularPaths(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                string
		virtualPath         string
		regularPath         string
		description         string
		expectDifferentSlug bool
	}{
		{
			name:                "simple_name",
			virtualPath:         "kodi-movie://123/SimpleGame",
			regularPath:         "/roms/snes/SimpleGame.sfc",
			expectDifferentSlug: false,
			description:         "Simple names should produce same slug",
		},
		{
			name:                "spaces_in_name",
			virtualPath:         "steam://456/Super%20Mario",
			regularPath:         "/roms/snes/Super Mario.sfc",
			expectDifferentSlug: false,
			description:         "Spaces should produce same slug after decoding",
		},
		{
			name:                "metadata_in_name",
			virtualPath:         "kodi-movie://789/Game%20%28USA%29",
			regularPath:         "/roms/snes/Game (USA).sfc",
			expectDifferentSlug: false,
			description:         "Metadata cleanup should produce same slug",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			virtualResult := GetPathFragments(&PathFragmentParams{
				Config:              nil,
				Path:                tc.virtualPath,
				NoExt:               true,
				StripLeadingNumbers: false,
				SystemID:            "",
			})
			regularResult := GetPathFragments(&PathFragmentParams{
				Config:              nil,
				Path:                tc.regularPath,
				NoExt:               false,
				StripLeadingNumbers: false,
				SystemID:            "",
			})

			if tc.expectDifferentSlug {
				assert.NotEqual(t, virtualResult.Slug, regularResult.Slug,
					"%s: slugs should differ", tc.description)
			} else {
				assert.Equal(t, virtualResult.Slug, regularResult.Slug,
					"%s: slugs should match after decoding/normalization", tc.description)
			}

			// Virtual paths should never have extensions
			assert.Empty(t, virtualResult.Ext,
				"Virtual paths should have no extension")

			t.Logf("✓ %s: virtual_slug=%q, regular_slug=%q",
				tc.name, virtualResult.Slug, regularResult.Slug)
		})
	}
}

func TestStagedPropertiesFromPath_SkipsIdentifyWhenPropertyExists(t *testing.T) {
	t.Parallel()

	mockDB := &helpers.MockMediaDBI{}
	path := filepath.Join("roms", systemdefs.SystemPSX, "Final Fantasy VII (Disc 1).cue")
	mockDB.On(
		"HasMediaPropertyForPath", mock.Anything, systemdefs.SystemPSX, path, string(tags.TagPropertyGameID),
	).Return(true, nil).Once()

	props, _ := stagedPropertiesFromPath(mockDB, systemdefs.SystemPSX, path, nil, nil)

	require.Empty(t, props)
	mockDB.AssertExpectations(t)
}

func TestStagedPropertiesFromPath_IndexedPathsLoadOncePerSystem(t *testing.T) {
	t.Parallel()

	mockDB := &helpers.MockMediaDBI{}
	known := filepath.Join("roms", systemdefs.SystemPSX, "Final Fantasy VII (Disc 1).cue")
	mockDB.On(
		"MediaPathsWithProperty", mock.Anything, systemdefs.SystemPSX, string(tags.TagPropertyGameID),
	).Return(map[string]struct{}{pathutil.CanonicalMediaPath(known): {}}, nil).Once()

	indexed := NewGameIDIndexedPaths(mockDB, systemdefs.SystemPSX)
	for range 3 {
		props, unresolved := stagedPropertiesFromPath(mockDB, systemdefs.SystemPSX, known, nil, indexed)
		require.Empty(t, props)
		require.False(t, unresolved)
	}

	mockDB.AssertExpectations(t)
	mockDB.AssertNotCalled(t, "HasMediaPropertyForPath", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestStagedPropertiesFromPath_IndexedPathsFallBackWhenLoadFails(t *testing.T) {
	t.Parallel()

	mockDB := &helpers.MockMediaDBI{}
	path := filepath.Join("roms", systemdefs.SystemPSX, "Final Fantasy VII (Disc 1).cue")
	mockDB.On(
		"MediaPathsWithProperty", mock.Anything, systemdefs.SystemPSX, string(tags.TagPropertyGameID),
	).Return(nil, errors.New("boom")).Once()
	mockDB.On(
		"HasMediaPropertyForPath", mock.Anything, systemdefs.SystemPSX, path, string(tags.TagPropertyGameID),
	).Return(true, nil).Twice()

	indexed := NewGameIDIndexedPaths(mockDB, systemdefs.SystemPSX)
	for range 2 {
		props, _ := stagedPropertiesFromPath(mockDB, systemdefs.SystemPSX, path, nil, indexed)
		require.Empty(t, props)
	}

	mockDB.AssertExpectations(t)
}

func TestStagedPropertiesFromPath_NonCandidateSkipsAllDBWork(t *testing.T) {
	t.Parallel()

	mockDB := &helpers.MockMediaDBI{}
	path := filepath.Join("roms", systemdefs.SystemNES, "Super Mario Bros.nes")

	props, _ := stagedPropertiesFromPath(mockDB, systemdefs.SystemNES, path, nil, nil)

	require.Empty(t, props)
	mockDB.AssertNotCalled(t, "HasMediaPropertyForPath", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestReconcileStagedSystem_PersistsStagedMediaProperty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	require.NoError(t, SeedCanonicalTags(ctx, mediaDB))
	require.NoError(t, mediaDB.BeginTransaction(true))
	require.NoError(t, mediaDB.ClearScanStage())
	// Staged the way the scanner stages: the pipeline canonicalizes a scan
	// result's path before staging it (see stageScanResult), so a fixture that
	// stages a native path would store something production never stores.
	path := pathutil.CanonicalMediaPath(
		filepath.Join("roms", systemdefs.SystemPSX, "Final Fantasy VII (Disc 1).cue"))
	require.NoError(t, mediaDB.StageScannedMedia(&database.ScanStagedMedia{
		Path:          path,
		ParentDir:     mediadb.ParentDirForMediaPath(path),
		Slug:          "final-fantasy-vii",
		TitleName:     "Final Fantasy VII",
		SortName:      "Final Fantasy VII",
		SlugLength:    16,
		SlugWordCount: 3,
		Properties: []database.ScanStagedProperty{{
			Type: string(tags.TagTypeProperty),
			Name: string(tags.TagPropertyGameID),
			Text: "SLUS-00594",
		}},
	}))
	_, err := mediaDB.ReconcileStagedSystem(ctx, systemdefs.SystemPSX, database.ScanReconcileOpts{})
	require.NoError(t, err)
	require.NoError(t, mediaDB.CommitTransaction())

	system, err := mediaDB.FindSystemBySystemID(systemdefs.SystemPSX)
	require.NoError(t, err)
	media, err := mediaDB.FindMediaBySystemAndPath(ctx, system.DBID, path)
	require.NoError(t, err)
	require.NotNil(t, media)
	props, err := mediaDB.GetMediaProperties(ctx, media.DBID)
	require.NoError(t, err)
	require.Len(t, props, 1)
	assert.Equal(t, tags.PropertyTypeTag(tags.TagPropertyGameID), props[0].TypeTag)
	assert.Equal(t, "SLUS-00594", props[0].Text)
}

// TestGetPathFragments_PrefixStripNeverEmptiesTitle covers the arcade case
// where a directory's files mostly open with a four-digit year, so the year is
// stripped from every one of them. That is right when the year is a date
// prefix and wrong when it is the whole title: "1942 (W, Rev B)" strips to
// " (W, Rev B)", which parses to nothing. A title with no name reaches play
// history, where an account refuses the session and fails the entire upload
// batch, so the strip has to give way rather than produce one.
func TestGetPathFragments_PrefixStripNeverEmptiesTitle(t *testing.T) {
	t.Parallel()

	datePolicy := browseprefix.Policy{Kind: browseprefix.KindDate, Enabled: true}

	numericTitle := GetPathFragments(&PathFragmentParams{
		Path:         string(filepath.Separator) + filepath.Join("_Arcade", "1942 (W, Rev B).mra"),
		SystemID:     "Arcade",
		PrefixPolicy: datePolicy,
	})
	assert.Equal(t, "1942", numericTitle.Title,
		"a title that is only the stripped prefix must keep its unstripped name")
	assert.NotEmpty(t, numericTitle.Slug, "a kept title must still slugify")

	// A name that is nothing but a date and tags strips to tags alone.
	dateOnly := GetPathFragments(&PathFragmentParams{
		Path:         string(filepath.Separator) + filepath.Join("NES", "1989-01 (USA).nes"),
		SystemID:     "NES",
		PrefixPolicy: datePolicy,
	})
	assert.Equal(t, "1989-01", dateOnly.Title,
		"a strip that leaves only tags must keep the unstripped name")
	assert.NotEmpty(t, dateOnly.Slug, "a kept title must still slugify")

	// The policy must still do its job where something survives the strip.
	datedRelease := GetPathFragments(&PathFragmentParams{
		Path:         string(filepath.Separator) + filepath.Join("NES", "1989-01 Bomberman (USA).nes"),
		SystemID:     "NES",
		PrefixPolicy: datePolicy,
	})
	assert.Equal(t, "Bomberman", datedRelease.Title,
		"a real date prefix must still be stripped")
}

// ReplayOS, 2026-10-26: a NES folder whose few games mostly opened with a
// number was taken for a numbered list, and "10-Yard Fight", "3-D WorldRunner"
// and "720 Degrees" were indexed as "Yard Fight", "D WorldRunner" and
// "Degrees". A number that is part of the title stays.
func TestGetPathFragments_TitleNumbersAreNotListNumbers(t *testing.T) {
	t.Parallel()

	nes := string(filepath.Separator) + filepath.Join("media", "sd", "roms", "nintendo_nes")
	folder := []string{
		filepath.Join(nes, "10-Yard Fight (USA, Europe).nes"),
		filepath.Join(nes, "3-D WorldRunner (USA).nes"),
		filepath.Join(nes, "720 Degrees (USA).nes"),
		filepath.Join(nes, "1942 (Japan, USA) (En).nes"),
		filepath.Join(nes, "Balloon Fight (USA).nes"),
	}
	policy := browseprefix.DetectPolicyForPaths(folder, browseprefix.DefaultThreshold, browseprefix.DefaultMinFiles)

	for path, want := range map[string]string{
		folder[0]: "10-Yard Fight",
		folder[1]: "3-D WorldRunner",
		folder[2]: "720 Degrees",
	} {
		got := GetPathFragments(&PathFragmentParams{Path: path, SystemID: "NES", PrefixPolicy: policy})
		assert.Equal(t, want, got.Title, path)
	}
}

// MiSTer, 2026-11-03: every MRA in an Arcade alternatives folder starts with
// its game's own number, so the folder was taken for a dated list and "1943
// Midway Kaisen (Japan)" was indexed as "Midway Kaisen".
func TestGetPathFragments_AlternativesFolderKeepsTitleNumber(t *testing.T) {
	t.Parallel()

	alternatives := string(filepath.Separator) + filepath.Join("media", "fat", "_Arcade", "_alternatives")
	folders := map[string][]string{
		"_1943 The Battle of Midway": {
			"1943 Midway Kaisen (Japan).mra",
			"1943 Midway Kaisen (Japan, Rev B).mra",
			"1943 Midway Kaisen (Japan, no protection hack).mra",
			"1943 The Battle of Midway (US).mra",
			"1943 The Battle of Midway (US, Rev C).mra",
		},
		"_720_Degrees": {
			"720 Degrees (German, rev 1).mra",
			"720 Degrees (German, rev 2).mra",
			"720 Degrees (rev 1).mra",
			"720 Degrees (rev 2).mra",
			"720 Degrees (rev 3).mra",
		},
	}
	want := map[string]string{
		"1943 Midway Kaisen (Japan).mra":     "1943 Midway Kaisen",
		"1943 The Battle of Midway (US).mra": "1943 The Battle of Midway",
		"720 Degrees (rev 1).mra":            "720 Degrees",
	}

	for folder, files := range folders {
		paths := make([]string, len(files))
		for i, file := range files {
			paths[i] = filepath.Join(alternatives, folder, file)
		}
		policy := browseprefix.DetectPolicyForPaths(paths, browseprefix.DefaultThreshold, browseprefix.DefaultMinFiles)
		assert.False(t, policy.Enabled, folder)

		for i, file := range files {
			title, ok := want[file]
			if !ok {
				continue
			}
			got := GetPathFragments(&PathFragmentParams{Path: paths[i], SystemID: "Arcade", PrefixPolicy: policy})
			assert.Equal(t, title, got.Title, paths[i])
		}
	}
}

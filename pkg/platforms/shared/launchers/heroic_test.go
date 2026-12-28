//go:build linux && !android

/*
Zaparoo Core
Copyright (C) 2024, 2025 Callan Barrett

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package launchers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHeroicBuildLaunchCommandFlatpak(t *testing.T) {
	t.Parallel()

	opts := HeroicOptions{
		CheckFlatpak: true,
		lookPath: func(name string) (string, error) {
			if name == "flatpak" {
				return "/usr/bin/flatpak", nil
			}
			return "", os.ErrNotExist
		},
		isFlatpakInstalled: func(id string) bool { return id == FlatpakHeroicID },
		launchEnv:          func() []string { return []string{"WAYLAND_DISPLAY=wayland-1"} },
	}
	launcher := NewHeroicLauncher(opts)
	command, err := launcher.BuildLaunchCommand(nil, "heroic://legendary%3AQuail/Game", nil)
	require.NoError(t, err)
	assert.Equal(t, "/usr/bin/flatpak", command.Executable)
	assert.Equal(t, []string{
		"run", "--die-with-parent", "--command=sh", FlatpakHeroicID,
		"-c", `exec /app/bin/heroic-run --no-gui "$1"`, "zaparoo-heroic",
		"heroic://launch?appName=Quail&gui=false&runner=legendary",
	}, command.Args)
	assert.Equal(t, platforms.LifecycleBlocking, launcher.Lifecycle)
	assert.Equal(t, []string{"WAYLAND_DISPLAY=wayland-1"}, command.Env)
}

func TestHeroicBuildLaunchCommandLegacyPath(t *testing.T) {
	t.Parallel()

	opts := HeroicOptions{
		lookPath: func(name string) (string, error) {
			if name == "heroic" {
				return "/usr/bin/heroic", nil
			}
			return "", os.ErrNotExist
		},
		launchEnv: func() []string { return nil },
	}
	launcher := NewHeroicLauncher(opts)
	command, err := launcher.BuildLaunchCommand(nil, "heroic://Quail/Game", nil)
	require.NoError(t, err)
	assert.Equal(t, "/usr/bin/heroic", command.Executable)
	assert.Equal(t, []string{"--no-gui", "heroic://launch?appName=Quail&gui=false"}, command.Args)
}

func TestScanHeroicGamesIncludesNile(t *testing.T) {
	t.Parallel()

	storeCacheDir := t.TempDir()
	nileLibrary := `{"library":[{"app_name":"amazon-game","title":"Amazon Game","runner":"nile","is_installed":true}]}`
	require.NoError(t, os.WriteFile(
		filepath.Join(storeCacheDir, "nile_library.json"), []byte(nileLibrary), 0o600,
	))

	results, err := ScanHeroicGames(storeCacheDir)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "Amazon Game", results[0].Name)
	assert.Equal(t, "heroic://nile:amazon-game/Amazon%20Game", results[0].Path)
}

func TestScanHeroicGamesIncludesSideloads(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	storeCacheDir := filepath.Join(root, "store_cache")
	require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))
	sideloadDir := filepath.Join(root, "sideload_apps")
	require.NoError(t, os.MkdirAll(sideloadDir, 0o750))
	library := `{"games":[{"app_name":"zaparoo-openttd","title":"Zaparoo OpenTTD",` +
		`"runner":"sideload","is_installed":true}]}`
	require.NoError(t, os.WriteFile(filepath.Join(sideloadDir, "library.json"), []byte(library), 0o600))

	results, err := ScanHeroicGames(storeCacheDir)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "Zaparoo OpenTTD", results[0].Name)
	assert.Equal(t, "heroic://sideload:zaparoo-openttd/Zaparoo%20OpenTTD", results[0].Path)
}

// scanHeroicLibraryFile parses one library file without the GOG install record.
func scanHeroicLibraryFile(filePath, jsonKey string, defaultRunners ...string) ([]platforms.ScanResult, error) {
	defaultRunner := ""
	if len(defaultRunners) > 0 {
		defaultRunner = defaultRunners[0]
	}
	games, err := readHeroicLibraryFile(filePath, jsonKey)
	if err != nil {
		return nil, err
	}
	return heroicScanResults(games, defaultRunner), nil
}

// writeHeroicGOGInstalled writes Heroic's GOG install record, which sits
// beside the store cache.
func writeHeroicGOGInstalled(t *testing.T, storeCacheDir, content string) {
	t.Helper()
	gogStoreDir := filepath.Join(filepath.Dir(storeCacheDir), "gog_store")
	require.NoError(t, os.MkdirAll(gogStoreDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(gogStoreDir, "installed.json"), []byte(content), 0o600))
}

func TestScanHeroicGamesGOGInstallRecord(t *testing.T) {
	t.Parallel()

	// Heroic caches the GOG library with is_installed false for every game.
	const gogLibrary = `{"games":[
		{"runner":"gog","app_name":"1963513391","title":"Cuphead","install":{"is_dlc":false},"is_installed":false},
		{"runner":"gog","app_name":"2048763853","title":"Cuphead DLC","is_installed":false},
		{"runner":"gog","app_name":"1207658924","title":"Not Installed","is_installed":true}
	]}`
	const epicLibrary = `{"library":[{"app_name":"Hades","title":"Hades","runner":"legendary","is_installed":true}]}`

	tests := []struct {
		name      string
		installed string
		wantErr   string
		want      []string
	}{
		{
			name: "installed game is found",
			installed: `{"installed":[
				{"appName":"1963513391","is_dlc":false,"installedDLCs":["2048763853"]},
				{"appName":"2048763853","is_dlc":true},
				{"appName":"9999999999","is_dlc":false}
			]}`,
			want: []string{"Hades", "Cuphead"},
		},
		{name: "missing record", want: []string{"Hades"}},
		{name: "malformed record", installed: `{"installed":`, wantErr: "read Heroic GOG install record"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			storeCacheDir := filepath.Join(t.TempDir(), "store_cache")
			require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))
			require.NoError(t, os.WriteFile(
				filepath.Join(storeCacheDir, "gog_library.json"), []byte(gogLibrary), 0o600,
			))
			require.NoError(t, os.WriteFile(
				filepath.Join(storeCacheDir, "legendary_library.json"), []byte(epicLibrary), 0o600,
			))
			if tt.installed != "" {
				writeHeroicGOGInstalled(t, storeCacheDir, tt.installed)
			}

			results, err := ScanHeroicGames(storeCacheDir)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, results)
				return
			}
			require.NoError(t, err)

			names := make([]string, 0, len(results))
			for _, result := range results {
				names = append(names, result.Name)
			}
			assert.Equal(t, tt.want, names)
		})
	}
}

// A library that cannot be read must fail the scan, so the indexer keeps what
// it already has instead of treating those games as gone.
func TestScanHeroicGamesMalformedLibrary(t *testing.T) {
	t.Parallel()

	storeCacheDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(storeCacheDir, "nile_library.json"), []byte(`{"library":`), 0o600,
	))

	results, err := ScanHeroicGames(storeCacheDir)
	require.ErrorContains(t, err, "nile_library.json")
	assert.Empty(t, results)
}

func TestScanHeroicGames(t *testing.T) {
	t.Parallel()

	t.Run("directory_not_found", func(t *testing.T) {
		t.Parallel()

		results, err := ScanHeroicGames("/nonexistent/path/store_cache")
		require.NoError(t, err)
		assert.Empty(t, results)
	})

	t.Run("library_with_games", func(t *testing.T) {
		t.Parallel()

		// Create temporary directory structure
		tmpDir := t.TempDir()
		storeCacheDir := filepath.Join(tmpDir, "store_cache")
		require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))

		// Create Epic Games library file (legendary_library.json)
		epicLibrary := `{
			"library": [
				{
					"app_name": "Fortnite",
					"title": "Fortnite",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "RocketLeague",
					"title": "Rocket League",
					"is_installed": false,
					"runner": "legendary"
				},
				{
					"app_name": "Hades",
					"title": "Hades",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "",
					"title": "No App Name Game",
					"is_installed": true,
					"runner": "legendary"
				}
			]
		}`
		epicPath := filepath.Join(storeCacheDir, "legendary_library.json")
		require.NoError(t, os.WriteFile(epicPath, []byte(epicLibrary), 0o600))

		// Create GOG library file (gog_library.json)
		gogLibrary := `{
			"games": [
				{
					"app_name": "1207664543",
					"title": "Cyberpunk 2077",
					"is_installed": true,
					"runner": "gog"
				},
				{
					"app_name": "1207658924",
					"title": "The Witcher 3: Wild Hunt",
					"is_installed": false,
					"runner": "gog"
				},
				{
					"app_name": "1441974651",
					"title": "Stardew Valley",
					"is_installed": true,
					"runner": "gog"
				},
				{
					"app_name": "gog-redist",
					"title": "Galaxy Common Redistributables",
					"is_installed": true,
					"runner": "gog"
				}
			]
		}`
		gogPath := filepath.Join(storeCacheDir, "gog_library.json")
		require.NoError(t, os.WriteFile(gogPath, []byte(gogLibrary), 0o600))
		writeHeroicGOGInstalled(t, storeCacheDir, `{"installed":[
			{"appName":"1207664543"},{"appName":"1441974651"},{"appName":"gog-redist"}
		]}`)

		// Scan the library
		results, err := ScanHeroicGames(storeCacheDir)
		require.NoError(t, err)

		// Should find 4 installed games (2 Epic + 2 GOG)
		// Excludes: RocketLeague and Witcher 3 (not installed), No App Name Game (no app_name),
		// and Heroic's installed GOG redistributables package.
		assert.Len(t, results, 4)

		// Verify results
		expectedGames := map[string]string{
			"Fortnite":       "Fortnite",
			"Hades":          "Hades",
			"Cyberpunk 2077": "1207664543",
			"Stardew Valley": "1441974651",
		}

		foundGames := make(map[string]bool)
		for _, result := range results {
			expectedAppName, exists := expectedGames[result.Name]
			assert.True(t, exists, "unexpected game found: %s", result.Name)
			assert.False(t, foundGames[result.Name], "duplicate game found: %s", result.Name)
			foundGames[result.Name] = true

			// Verify path format: heroic://appName/title (with URL encoding)
			assert.True(t, strings.HasPrefix(result.Path, "heroic://"), "path should start with heroic://")
			assert.Contains(t, result.Path, expectedAppName, "path should contain app_name")
			assert.True(t, result.NoExt, "NoExt should be true for virtual paths")
		}

		// Verify all expected games were found
		for name := range expectedGames {
			assert.True(t, foundGames[name], "expected game not found: %s", name)
		}
	})

	t.Run("empty_library_files", func(t *testing.T) {
		t.Parallel()

		// Create temporary directory structure
		tmpDir := t.TempDir()
		storeCacheDir := filepath.Join(tmpDir, "store_cache")
		require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))

		// Create empty library files
		epicLibrary := `{"library": []}`
		epicPath := filepath.Join(storeCacheDir, "legendary_library.json")
		require.NoError(t, os.WriteFile(epicPath, []byte(epicLibrary), 0o600))

		gogLibrary := `{"games": []}`
		gogPath := filepath.Join(storeCacheDir, "gog_library.json")
		require.NoError(t, os.WriteFile(gogPath, []byte(gogLibrary), 0o600))

		// Scan should return empty results
		results, err := ScanHeroicGames(storeCacheDir)
		require.NoError(t, err)
		assert.Empty(t, results)
	})

	t.Run("missing_library_files", func(t *testing.T) {
		t.Parallel()

		// Create directory but no library files
		tmpDir := t.TempDir()
		storeCacheDir := filepath.Join(tmpDir, "store_cache")
		require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))

		// Scan should return empty results (no error for missing files)
		results, err := ScanHeroicGames(storeCacheDir)
		require.NoError(t, err)
		assert.Empty(t, results)
	})

	t.Run("only_epic_library", func(t *testing.T) {
		t.Parallel()

		// Create temporary directory structure
		tmpDir := t.TempDir()
		storeCacheDir := filepath.Join(tmpDir, "store_cache")
		require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))

		// Create only Epic Games library file
		epicLibrary := `{
			"library": [
				{
					"app_name": "Fortnite",
					"title": "Fortnite",
					"is_installed": true,
					"runner": "legendary"
				}
			]
		}`
		epicPath := filepath.Join(storeCacheDir, "legendary_library.json")
		require.NoError(t, os.WriteFile(epicPath, []byte(epicLibrary), 0o600))

		// Scan should find Epic game only
		results, err := ScanHeroicGames(storeCacheDir)
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "Fortnite", results[0].Name)
	})

	t.Run("only_gog_library", func(t *testing.T) {
		t.Parallel()

		// Create temporary directory structure
		tmpDir := t.TempDir()
		storeCacheDir := filepath.Join(tmpDir, "store_cache")
		require.NoError(t, os.MkdirAll(storeCacheDir, 0o750))

		// Create only GOG library file
		gogLibrary := `{
			"games": [
				{
					"app_name": "1207664543",
					"title": "Cyberpunk 2077",
					"is_installed": true,
					"runner": "gog"
				}
			]
		}`
		gogPath := filepath.Join(storeCacheDir, "gog_library.json")
		require.NoError(t, os.WriteFile(gogPath, []byte(gogLibrary), 0o600))
		writeHeroicGOGInstalled(t, storeCacheDir, `{"installed":[{"appName":"1207664543"}]}`)

		// Scan should find GOG game only
		results, err := ScanHeroicGames(storeCacheDir)
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "Cyberpunk 2077", results[0].Name)
	})
}

func TestScanHeroicLibraryFile(t *testing.T) {
	t.Parallel()

	t.Run("valid_epic_library", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "legendary_library.json")

		library := `{
			"library": [
				{
					"app_name": "TestGame",
					"title": "Test Game",
					"is_installed": true,
					"runner": "legendary"
				}
			]
		}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "Test Game", results[0].Name)
	})

	t.Run("valid_gog_library", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "gog_library.json")

		library := `{
			"games": [
				{
					"app_name": "1234567890",
					"title": "GOG Game",
					"is_installed": true,
					"runner": "gog"
				}
			]
		}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "games")
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "GOG Game", results[0].Name)
	})

	t.Run("file_not_found", func(t *testing.T) {
		t.Parallel()

		results, err := scanHeroicLibraryFile("/nonexistent/path/library.json", "library")
		require.NoError(t, err)
		assert.Empty(t, results)
	})

	t.Run("malformed_json", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "bad_library.json")

		// Invalid JSON
		require.NoError(t, os.WriteFile(filePath, []byte("{invalid json}"), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to parse Heroic library JSON")
		assert.Empty(t, results)
	})

	t.Run("missing_expected_key", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "library.json")

		// Valid JSON but wrong key
		library := `{"wrong_key": []}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.NoError(t, err)
		assert.Empty(t, results)
	})

	t.Run("filters_non_installed_games", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "library.json")

		library := `{
			"library": [
				{
					"app_name": "InstalledGame",
					"title": "Installed Game",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "NotInstalledGame",
					"title": "Not Installed Game",
					"is_installed": false,
					"runner": "legendary"
				}
			]
		}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "Installed Game", results[0].Name)
	})

	t.Run("filters_games_without_app_name", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "library.json")

		library := `{
			"library": [
				{
					"app_name": "ValidGame",
					"title": "Valid Game",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "",
					"title": "No App Name",
					"is_installed": true,
					"runner": "legendary"
				}
			]
		}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.NoError(t, err)
		assert.Len(t, results, 1)
		assert.Equal(t, "Valid Game", results[0].Name)
	})

	t.Run("filters_games_without_title", func(t *testing.T) {
		t.Parallel()

		filePath := filepath.Join(t.TempDir(), "library.json")
		library := `{
			"library": [
				{
					"app_name": "ValidGame",
					"title": "Valid Game",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "MissingTitle",
					"is_installed": true,
					"runner": "legendary"
				},
				{
					"app_name": "WhitespaceTitle",
					"title": "   ",
					"is_installed": true,
					"runner": "legendary"
				}
			]
		}`
		require.NoError(t, os.WriteFile(filePath, []byte(library), 0o600))

		results, err := scanHeroicLibraryFile(filePath, "library")
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "Valid Game", results[0].Name)
	})
}

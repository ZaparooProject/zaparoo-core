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
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	phelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// A library sorted into genre folders lists each genre as a folder, also one
// that holds a single game, while a game's own folder is listed as the game.
func TestMediaBrowseKeepsSortingFolders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)

	root := t.TempDir()
	system := filepath.Join(root, "NeoGeo-CD")
	scantest.IndexMediaPaths(t, mediaDB, "NeoGeoCD",
		filepath.Join(system, "[Fighter]", "Alpha Fight.chd"),
		filepath.Join(system, "[Fighter]", "Beta Fight.chd"),
		filepath.Join(system, "[Quiz]", "Quiz King (Japan).cue"),
		filepath.Join(system, "RPG", "Shinsetsu Spirits (Japan).chd"),
		filepath.Join(system, "Solo (USA)", "Solo.cue"),
		filepath.Join(system, "[Epic]", "Saga (Disc 1).chd"),
		filepath.Join(system, "[Epic]", "Saga (Disc 2).chd"),
		filepath.Join(system, "[Long]", "Quest.m3u"),
		filepath.Join(system, "[Long]", "Quest (Disc 1).chd"),
		filepath.Join(system, "[Long]", "Quest (Disc 2).chd"),
		filepath.Join(system, "pack.zip", "Zipped Game.chd"),
	)
	require.NoError(t, mediaDB.PopulateBrowseCache(ctx))

	platform := mocks.NewMockPlatform()
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Maybe()
	platform.On("RootDirs", mock.Anything).Return([]string{root})
	launchers := []platforms.Launcher{{ID: "NeoGeoCD", SystemID: "NeoGeoCD", Folders: []string{"NeoGeo-CD"}}}
	platform.On("Launchers", mock.Anything).Return(launchers).Maybe()
	cache := &phelpers.LauncherCache{}
	cache.InitializeFromSlice(launchers)
	env := requests.RequestEnv{
		Context:       ctx,
		Database:      &database.Database{MediaDB: mediaDB},
		Platform:      platform,
		Config:        &config.Instance{},
		LauncherCache: cache,
	}
	browse := func(path string) []models.BrowseEntry {
		raw, err := json.Marshal(map[string]any{"path": path, "systems": []string{"NeoGeoCD"}})
		require.NoError(t, err)
		result, err := HandleMediaBrowse(withParams(&env, string(raw)))
		require.NoError(t, err)
		browsed, ok := result.(models.BrowseResults)
		require.True(t, ok)
		return browsed.Entries
	}
	folder := func(name string) string {
		return pathutil.CanonicalMediaPath(filepath.Join(system, name))
	}

	entries := browse(system)
	require.Len(t, entries, 7)
	for _, name := range []string{"[Fighter]", "[Quiz]", "RPG"} {
		entry := browseEntryNamed(t, entries, folder(name))
		assert.Equal(t, "directory", entry.Type, name)
		assert.Equal(t, name, entry.Name)
		assert.Zero(t, entry.MediaID, name)
		assert.Nil(t, entry.ZapScript, name)
		assert.Empty(t, entry.Tags, name)
		require.NotNil(t, entry.RelPath, name)
		assert.Equal(t, "NeoGeoCD/"+name, *entry.RelPath)
	}
	for name, game := range map[string]string{
		"Solo (USA)": "Solo",
		"[Epic]":     "Saga",
		"[Long]":     "Quest",
		"pack.zip":   "Zipped Game",
	} {
		entry := browseEntryNamed(t, entries, folder(name))
		assert.Equal(t, "directory", entry.Type, name)
		assert.Equal(t, game, entry.Name)
		assert.NotZero(t, entry.MediaID, name)
		assert.NotNil(t, entry.ZapScript, name)
	}

	inside := browse(folder("[Quiz]"))
	require.Len(t, inside, 1)
	assert.Equal(t, "media", inside[0].Type)

	// A request for the folder's path still reaches its game.
	media, err := resolveSingletonMediaPath(&env, neoGeoCDSystem(t, mediaDB), folder("[Quiz]"))
	require.NoError(t, err)
	require.NotNil(t, media)
	assert.Equal(t, inside[0].MediaID, media.DBID)
}

func neoGeoCDSystem(t *testing.T, mediaDB database.MediaDBI) database.System {
	t.Helper()
	system, err := mediaDB.FindSystemBySystemID("NeoGeoCD")
	require.NoError(t, err)
	return system
}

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
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	pathhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestPreviewLauncherMatchesLaunch runs each case through a preview and
// through a real launch stopped just before it starts, which must agree.
func TestPreviewLauncherMatchesLaunch(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "game.sfc")
	launchers := []platforms.Launcher{
		{ID: "Stock", SystemID: "SNES", Folders: []string{root}, Extensions: []string{".sfc"}},
		{ID: "Preferred", SystemID: "SNES", Extensions: []string{".sfc"}},
		{ID: "Chosen", SystemID: "SNES", Extensions: []string{".sfc"}},
		{ID: "OtherFiles", SystemID: "SNES", Extensions: []string{".bin"}},
	}
	tests := []struct {
		name, override, systemDefault, want string
	}{
		{name: "system default", systemDefault: "Preferred", want: "Preferred"},
		{name: "override beats default", systemDefault: "Preferred", override: "Chosen", want: "Chosen"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Instance{}
			cfg.SetSystemDefaults([]config.SystemsDefault{{System: "SNES", Launcher: tt.systemDefault}})
			pl := mocks.NewMockPlatform()
			pl.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()}).Maybe()
			pl.On("RootDirs", cfg).Return([]string{root}).Maybe()
			pl.On("Launchers", cfg).Return(launchers)
			mediaDB := helpers.NewMockMediaDBI()
			props := []database.MediaProperty{}
			if tt.override != "" {
				props = append(props, database.MediaProperty{
					TypeTag: launcherOverridePropertyTypeTag(), Text: tt.override,
				})
			}
			mediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(7)).Return(props, nil)
			db := &database.Database{MediaDB: mediaDB}

			preview, ok := PreviewLauncher(t.Context(), pl, cfg, db, "SNES", path, 7)
			require.True(t, ok)
			assert.Equal(t, tt.want, preview.ID)

			launched := ""
			env := platforms.CmdEnv{
				Cfg: cfg, Database: db,
				Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)},
				SkipMediaLaunch: func(target platforms.ResolvedLaunch) bool {
					require.NotNil(t, target.Launcher)
					launched = target.Launcher.ID
					return true
				},
			}
			launch := getLaunchClosure(pl, &env, false)
			require.ErrorIs(t, launch(launchTarget{path: path, systemID: "SNES", mediaID: 7}), errMediaLaunchSkipped)
			assert.Equal(t, launched, preview.ID)
		})
	}
}

func TestPreviewLauncherLeavesRemoteGamesUnknown(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	// Neither a default nor the preference settles it: the file it installs
	// can have an override of its own.
	cfg.SetSystemDefaults([]config.SystemsDefault{{System: "SNES", Launcher: "Stock"}})
	pl := mocks.NewMockPlatform()
	pl.On("Launchers", cfg).Return([]platforms.Launcher{{ID: "Stock", SystemID: "SNES"}}).Maybe()

	_, ok := PreviewLauncher(t.Context(), pl, cfg, nil, "SNES", "romm://1/Game", 0)
	assert.False(t, ok)
}

// TestPreviewLauncherFindsTheFileInsideAZIP covers a scan-only default, whose
// real launcher depends on the kind of file: the game, not the ZIP around it.
func TestPreviewLauncherFindsTheFileInsideAZIP(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	launch := func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
		return nil, nil //nolint:nilnil // test stub
	}
	cfg := &config.Instance{}
	cfg.SetSystemDefaults([]config.SystemsDefault{{System: "NES", Launcher: "MoreNES"}})
	pl := &archivePlatform{MockPlatform: mocks.NewMockPlatform()}
	pl.On("Settings").Return(platforms.Settings{}).Maybe()
	pl.On("RootDirs", cfg).Return([]string{}).Maybe()
	pl.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "MoreNES", SystemID: "NES", Extensions: []string{".zip", ".nes"}, ScanOnly: true},
		{ID: "Archives", SystemID: "NES", Extensions: []string{".zip"}, Launch: launch},
		{ID: "Games", SystemID: "NES", Extensions: []string{".nes"}, Launch: launch},
	})
	original := pathhelpers.GlobalLauncherCache
	cache := &pathhelpers.LauncherCache{}
	cache.Initialize(pl, cfg)
	pathhelpers.GlobalLauncherCache = cache
	defer func() { pathhelpers.GlobalLauncherCache = original }()

	preview, ok := PreviewLauncher(t.Context(), pl, cfg, nil, "NES", "/games/NES/Mario.zip", 0)
	require.True(t, ok)
	assert.Equal(t, "Games", preview.ID)
}

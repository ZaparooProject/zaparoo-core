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
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	pathhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func launchTestAbsPath(parts ...string) string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	root := filepath.VolumeName(wd) + string(filepath.Separator)
	return filepath.Join(append([]string{root}, parts...)...)
}

func TestFindLauncherIn_CaseInsensitive(t *testing.T) {
	t.Parallel()

	cache := &pathhelpers.LauncherCache{}
	cache.InitializeFromSlice([]platforms.Launcher{
		{ID: "Cache-Only", SystemID: "Audio"},
	})
	platformLaunchers := []platforms.Launcher{
		{ID: "Platform-Launcher", SystemID: "PC"},
	}

	tests := []struct {
		name      string
		launcher  string
		wantID    string
		launchers []platforms.Launcher
	}{
		{
			name:      "platform launcher",
			launchers: platformLaunchers,
			launcher:  "PLATFORM-LAUNCHER",
			wantID:    "Platform-Launcher",
		},
		{
			name:     "cache-only launcher",
			launcher: "CACHE-ONLY",
			wantID:   "Cache-Only",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			launcher := findLauncherIn(tt.launchers, cache, tt.launcher)
			require.NotNil(t, launcher)
			assert.Equal(t, tt.wantID, launcher.ID)
		})
	}
}

func TestFindLauncherIn_CaseFoldCollisionIsAmbiguous(t *testing.T) {
	t.Parallel()

	cache := &pathhelpers.LauncherCache{}
	launchers := []platforms.Launcher{
		{ID: "Steam", SystemID: "PC"},
		{ID: "steam", SystemID: "PC"},
	}

	assert.Nil(t, findLauncherIn(launchers, cache, "STEAM"))
}

func TestMediaIDForHistoryEntry_ResolvesMedia(t *testing.T) {
	t.Parallel()

	mediaPath := filepath.Join("games", "mario.nes")
	entry := database.MediaHistoryEntry{SystemID: "nes", MediaPath: mediaPath}
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("FindSystemBySystemID", "nes").
		Return(database.System{DBID: 99, SystemID: "nes"}, nil)
	mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(99), mediaPath).
		Return(&database.Media{DBID: 123}, nil)
	env := platforms.CmdEnv{Database: &database.Database{MediaDB: mockMediaDB}}

	assert.Equal(t, int64(123), mediaIDForHistoryEntry(&env, &entry))
	mockMediaDB.AssertExpectations(t)
}

func TestMediaIDForHistoryEntry_ReturnsZeroWhenUnavailable(t *testing.T) {
	t.Parallel()

	mediaPath := filepath.Join("games", "mario.nes")
	entry := database.MediaHistoryEntry{SystemID: "nes", MediaPath: mediaPath}
	dbErr := errors.New("database unavailable")

	tests := []struct {
		env  func(t *testing.T) platforms.CmdEnv
		name string
	}{
		{
			name: "nil database",
			env: func(t *testing.T) platforms.CmdEnv {
				t.Helper()
				return platforms.CmdEnv{}
			},
		},
		{
			name: "system missing",
			env: func(t *testing.T) platforms.CmdEnv {
				t.Helper()
				mockMediaDB := helpers.NewMockMediaDBI()
				mockMediaDB.On("FindSystemBySystemID", "nes").
					Return(database.System{}, sql.ErrNoRows).Once()
				t.Cleanup(func() { mockMediaDB.AssertExpectations(t) })
				return platforms.CmdEnv{Database: &database.Database{MediaDB: mockMediaDB}}
			},
		},
		{
			name: "system lookup error",
			env: func(t *testing.T) platforms.CmdEnv {
				t.Helper()
				mockMediaDB := helpers.NewMockMediaDBI()
				mockMediaDB.On("FindSystemBySystemID", "nes").
					Return(database.System{}, dbErr).Once()
				t.Cleanup(func() { mockMediaDB.AssertExpectations(t) })
				return platforms.CmdEnv{Database: &database.Database{MediaDB: mockMediaDB}}
			},
		},
		{
			name: "media missing",
			env: func(t *testing.T) platforms.CmdEnv {
				t.Helper()
				mockMediaDB := helpers.NewMockMediaDBI()
				mockMediaDB.On("FindSystemBySystemID", "nes").
					Return(database.System{DBID: 99, SystemID: "nes"}, nil).Once()
				mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(99), mediaPath).
					Return(nil, nil).Once()
				t.Cleanup(func() { mockMediaDB.AssertExpectations(t) })
				return platforms.CmdEnv{Database: &database.Database{MediaDB: mockMediaDB}}
			},
		},
		{
			name: "media lookup error",
			env: func(t *testing.T) platforms.CmdEnv {
				t.Helper()
				mockMediaDB := helpers.NewMockMediaDBI()
				mockMediaDB.On("FindSystemBySystemID", "nes").
					Return(database.System{DBID: 99, SystemID: "nes"}, nil).Once()
				mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(99), mediaPath).
					Return(nil, dbErr).Once()
				t.Cleanup(func() { mockMediaDB.AssertExpectations(t) })
				return platforms.CmdEnv{Database: &database.Database{MediaDB: mockMediaDB}}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := tt.env(t)
			assert.Zero(t, mediaIDForHistoryEntry(&env, &entry))
		})
	}
}

func TestVirtualStatPath_PreservesAbsoluteRoot(t *testing.T) {
	t.Parallel()

	lookupPath := filepath.Join(launchTestAbsPath("games"), "neogeo", "NEOGEO.zip", "game.neo")
	parts := strings.Split(lookupPath, string(filepath.Separator))

	statPath := virtualStatPath(lookupPath, parts, len(parts)-1)

	assert.True(t, filepath.IsAbs(statPath))
	assert.Equal(t, filepath.Join(launchTestAbsPath("games"), "neogeo", "NEOGEO.zip"), statPath)
}

// TestApplyMediaLauncherOverride_SetsLauncherArg verifies that a media override sets the launcher AdvArg.
func TestApplyMediaLauncherOverride_SetsLauncherArg(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	cfg := &config.Instance{}
	launchers := []platforms.Launcher{
		{ID: "Default", SystemID: "NES"},
		{ID: "RetroArch", SystemID: "NES"},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
		Return([]database.MediaProperty{{
			TypeTag: launcherOverridePropertyTypeTag(),
			Text:    "retroarch",
		}}, nil).Once()

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch.title",
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	launcherID := applyMediaLauncherOverride(mockPlatform, &env, 123, "NES")

	assert.Equal(t, "RetroArch", launcherID)
	assert.Equal(t, "RetroArch", env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// A launch path carries the host's separators while the index stores forward
// slashes, so the row behind a backslash path is found by its indexed form.
func TestApplyMediaLauncherOverrideForPath_BackslashPathMatchesIndexedRow(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	cfg := &config.Instance{}
	indexedPath := "C:/roms/NES/game.nes"

	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()}).Maybe()
	mockPlatform.On("RootDirs", cfg).Return([]string{}).Maybe()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{{ID: "Override", SystemID: "NES"}})
	mockMediaDB.On("FindMediaIDsByPaths", mock.Anything, []string{indexedPath}).
		Return([]database.MediaPathID{{SystemID: "NES", Path: indexedPath, DBID: 123}}, nil).Once()
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
		Return([]database.MediaProperty{{
			TypeTag: launcherOverridePropertyTypeTag(),
			Text:    "Override",
		}}, nil).Once()

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	got := applyMediaLauncherOverrideForPath(mockPlatform, &env, `C:\roms\NES\game.nes`, false)

	assert.Equal(t, "Override", got)
	mockMediaDB.AssertExpectations(t)
}

func TestCmdLaunch_AbsolutePathAppliesMediaLauncherOverride(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	db := &database.Database{MediaDB: mockMediaDB}
	cfg := &config.Instance{}
	root := t.TempDir()
	absPath := filepath.Join(root, "game.nes")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))
	launchers := []platforms.Launcher{
		{ID: "Default", SystemID: "NES", Folders: []string{root}, Extensions: []string{".nes"}},
		{ID: "Override", SystemID: "NES"},
	}

	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()}).Maybe()
	mockPlatform.On("RootDirs", cfg).Return([]string{root}).Maybe()
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockMediaDB.On("FindSystemBySystemID", "NES").
		Return(database.System{DBID: 10, SystemID: "NES"}, nil)
	// The index stores forward slashes and is asked for the path in that form.
	indexedPath := pathutil.CanonicalMediaPath(absPath)
	mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(10), indexedPath).
		Return(&database.Media{DBID: 123, Path: indexedPath}, nil)
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
		Return([]database.MediaProperty{{
			TypeTag: launcherOverridePropertyTypeTag(),
			Text:    "Override",
		}}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, absPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "Override"
		}),
		db,
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
	// The row found while checking the path's spelling is the one the
	// override is read from; the launch does not look it up again.
	mockMediaDB.AssertNumberOfCalls(t, "FindSystemBySystemID", 1)
	mockMediaDB.AssertNumberOfCalls(t, "FindMediaBySystemAndPath", 1)
}

// A per-media override naming a launcher that cannot run right now must still
// reach the platform, so the failure is that launcher's own availability error
// rather than whatever automatic selection reports. The override is stored the
// way media.meta.update stores it.
func TestCmdLaunch_URIAppliesUnavailableMediaLauncherOverride(t *testing.T) {
	t.Parallel()

	mediaDB, mediaCleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(mediaCleanup)
	userDB, userCleanup := helpers.NewInMemoryUserDB(t)
	t.Cleanup(userCleanup)
	db := &database.Database{MediaDB: mediaDB, UserDB: userDB}

	// A custom scheme, like the ones launchers declare for media that is not
	// a filesystem path.
	uri := "custom://NES/game.nes"
	scantest.IndexMediaPaths(t, mediaDB, "NES", uri)
	rows, err := mediaDB.GetMediaBySystemID("NES")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, database.ApplyMediaUserLauncherOverride(
		context.Background(), db, "NES", uri, rows[0].DBID, "Custom.Override"))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	unavailable := errors.New("launcher is not installed")
	matchesSource := func(_ *config.Instance, path string) bool {
		return strings.HasPrefix(path, "custom://NES/")
	}
	launchers := []platforms.Launcher{
		{
			ID: "Custom.Default", SystemID: "NES", Schemes: []string{"custom"},
			Extensions: []string{".nes"}, Test: matchesSource,
			Availability: func(*config.Instance) error { return unavailable },
		},
		{
			ID: "Custom.Override", SystemID: "NES", Schemes: []string{"custom"},
			Extensions: []string{".nes"}, Test: matchesSource,
			Availability: func(*config.Instance) error { return unavailable },
		},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("LaunchMedia", cfg, uri,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "Custom.Override"
		}),
		db,
		(*platforms.LaunchOptions)(nil)).Return(unavailable)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{uri},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	_, err = cmdLaunch(mockPlatform, env)

	require.ErrorIs(t, err, unavailable)
	mockPlatform.AssertExpectations(t)
}

// A launcher of another system can also accept a path. Inference then names
// that system, where the media row does not live, and the row's own override
// must still be found and applied.
func TestCmdLaunch_URIFindsMediaOverrideInAnotherSystem(t *testing.T) {
	t.Parallel()

	mediaDB, mediaCleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(mediaCleanup)
	userDB, userCleanup := helpers.NewInMemoryUserDB(t)
	t.Cleanup(userCleanup)
	db := &database.Database{MediaDB: mediaDB, UserDB: userDB}

	uri := "custom://NES/game.nes"
	scantest.IndexMediaPaths(t, mediaDB, "NES", uri)
	rows, err := mediaDB.GetMediaBySystemID("NES")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, database.ApplyMediaUserLauncherOverride(
		context.Background(), db, "NES", uri, rows[0].DBID, "Custom.NESOverride"))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	matchesAny := func(_ *config.Instance, path string) bool {
		return strings.HasPrefix(path, "custom://")
	}
	launchers := []platforms.Launcher{
		{
			// Available, and first: inference picks this system.
			ID: "Custom.SNES", SystemID: "SNES", Schemes: []string{"custom"},
			Extensions: []string{".nes"}, Test: matchesAny,
		},
		{
			ID: "Custom.NESOverride", SystemID: "NES", Schemes: []string{"custom"},
			Extensions: []string{".nes"}, Test: matchesAny,
		},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("LaunchMedia", cfg, uri,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "Custom.NESOverride"
		}),
		db,
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{uri},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	_, err = cmdLaunch(mockPlatform, env)

	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_URIWithoutOverrideDoesNotSelectUnavailableLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	db := &database.Database{MediaDB: mockMediaDB}
	cfg := &config.Instance{}
	uri := "custom://NES/game.nes"
	launchers := []platforms.Launcher{{
		ID:           "Custom.Unavailable",
		SystemID:     "NES",
		Schemes:      []string{"custom"},
		Availability: func(*config.Instance) error { return errors.New("launcher is not installed") },
	}}

	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockMediaDB.On("FindSystemBySystemID", "NES").
		Return(database.System{DBID: 10, SystemID: "NES"}, nil)
	mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(10), uri).
		Return(&database.Media{DBID: 123, Path: uri}, nil)
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
		Return([]database.MediaProperty{}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, uri, (*platforms.Launcher)(nil), db,
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{uri},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.NoError(t, err)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// Windows, 2026-10-26: preferring LaunchBox for PC sent every steam:// link to
// LaunchBox, which failed it with "scheme mismatch". The preference is for the
// system's files; a link goes to the launcher that owns its scheme.
func TestCmdLaunch_GlobalPreferenceDoesNotTakeAnotherLaunchersLink(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	db := &database.Database{MediaDB: mockMediaDB}
	cfg := &config.Instance{}
	cfg.SetLauncherPreference([]string{"LaunchBox", "Steam"})
	uri := "steam://212680/FTL"
	launchers := []platforms.Launcher{
		{ID: "LaunchBox", SystemID: "PC", Schemes: []string{"launchbox"}},
		{ID: "Steam", SystemID: "PC", Schemes: []string{"steam"}},
	}

	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockMediaDB.On("FindMediaIDsByPaths", mock.Anything, []string{uri}).
		Return([]database.MediaPathID{}, nil).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "PC").
		Return(database.System{DBID: 10, SystemID: "PC"}, nil).Maybe()
	mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(10), uri).
		Return((*database.Media)(nil), nil).Maybe()
	mockPlatform.On("LaunchMedia", cfg, uri, (*platforms.Launcher)(nil), db,
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{uri},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

// A launcher the user set on the media itself is their choice for that link,
// and is not dropped for not owning its scheme.
func TestCmdLaunch_MediaOverrideKeepsLauncherForAnotherScheme(t *testing.T) {
	t.Parallel()

	mediaDB, mediaCleanup := helpers.NewInMemoryMediaDB(t)
	t.Cleanup(mediaCleanup)
	userDB, userCleanup := helpers.NewInMemoryUserDB(t)
	t.Cleanup(userCleanup)
	db := &database.Database{MediaDB: mediaDB, UserDB: userDB}

	uri := "steam://212680/FTL"
	scantest.IndexMediaPaths(t, mediaDB, "PC", uri)
	rows, err := mediaDB.GetMediaBySystemID("PC")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, database.ApplyMediaUserLauncherOverride(
		context.Background(), db, "PC", uri, rows[0].DBID, "LaunchBox"))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "LaunchBox", SystemID: "PC", Schemes: []string{"launchbox"}},
		{ID: "Steam", SystemID: "PC", Schemes: []string{"steam"}},
	})
	mockPlatform.On("LaunchMedia", cfg, uri,
		mock.MatchedBy(func(l *platforms.Launcher) bool { return l != nil && l.ID == "LaunchBox" }),
		db, (*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{uri},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:      cfg,
		Database: db,
	}

	_, err = cmdLaunch(mockPlatform, env)

	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

// The preferred launcher stays when it is the one that owns the link.
func TestDropLauncherForOtherScheme_KeepsTheLinksOwnLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "LaunchBox", SystemID: "PC", Schemes: []string{"launchbox"}},
		{ID: "Steam", SystemID: "PC", Schemes: []string{"steam"}},
	})
	env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{
		AdvArgs: zapscript.NewAdvArgs(map[string]string{string(zapscript.KeyLauncher): "Steam"}),
	}}

	dropLauncherForOtherScheme(mockPlatform, &env, "steam://212680/FTL")
	assert.Equal(t, "Steam", env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))

	env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, "LaunchBox")
	dropLauncherForOtherScheme(mockPlatform, &env, "/games/pc/ftl.exe")
	assert.Equal(t, "LaunchBox", env.Cmd.AdvArgs.Get(zapscript.KeyLauncher), "a file is not a link")
}

// A preferred launcher that names the file types it plays gives way on a
// file it cannot play, so an Audio default of a CD player leaves mp3s to
// native audio. One that names no file types, or accepts the file through its
// test, stays.
func TestDropLauncherForOtherFileType(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{
			ID: "PSXCDPlayer", SystemID: "Audio", Extensions: []string{".cue"},
			Test: func(_ *config.Instance, path string) bool { return strings.HasSuffix(path, ".cue/3") },
		},
		{ID: "Generic", SystemID: "Audio"},
	})
	tests := []struct {
		launcher string
		path     string
		want     string
	}{
		{launcher: "PSXCDPlayer", path: "/media/fat/Music/Song.mp3", want: ""},
		{launcher: "PSXCDPlayer", path: "/media/fat/Music/Album.CUE", want: "PSXCDPlayer"},
		{launcher: "PSXCDPlayer", path: "/media/fat/Music/Album.cue/3", want: "PSXCDPlayer"},
		{launcher: "PSXCDPlayer", path: "cdaudio://sr0", want: "PSXCDPlayer"},
		{launcher: "Generic", path: "/media/fat/Music/Song.mp3", want: "Generic"},
		{launcher: "Unknown", path: "/media/fat/Music/Song.mp3", want: "Unknown"},
	}
	for _, tt := range tests {
		env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{
			AdvArgs: zapscript.NewAdvArgs(map[string]string{string(zapscript.KeyLauncher): tt.launcher}),
		}}
		dropLauncherForOtherFileType(mockPlatform, &env, tt.path)
		assert.Equal(t, tt.want, env.Cmd.AdvArgs.Get(zapscript.KeyLauncher), tt.launcher+" "+tt.path)
	}
}

func TestCmdLaunch_AbsolutePathExplicitLauncherOverridesMediaOverride(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockMediaDB := helpers.NewMockMediaDBI()
	db := &database.Database{MediaDB: mockMediaDB}
	cfg := &config.Instance{}
	root := t.TempDir()
	absPath := filepath.Join(root, "game.nes")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))
	explicit := platforms.Launcher{ID: "Explicit", SystemID: "NES", Folders: []string{root}}

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{explicit})
	// The path is looked up in the index to settle its spelling; here the
	// index holds it exactly as given.
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockPlatform.On("RootDirs", cfg).Return([]string{}).Maybe()
	mockMediaDB.On("FindSystemBySystemID", "NES").Return(database.System{DBID: 1, SystemID: "NES"}, nil).Maybe()
	mockMediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(1), mock.Anything).
		Return(&database.Media{DBID: 5}, nil).Maybe()
	mockPlatform.On("LaunchMedia", cfg, absPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "Explicit"
		}),
		db,
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"launcher": "Explicit",
			}),
		},
		Cfg:      cfg,
		Database: db,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemArgAppliesDefaults(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-retroarch"
`))

	genesisLauncher := platforms.Launcher{
		ID:       "genesis-retroarch",
		SystemID: "genesis",
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return &os.Process{}, nil
		},
	}

	// Use a platform-specific absolute path
	absPath := filepath.Join(t.TempDir(), "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{genesisLauncher})
	mockPlatform.On("LaunchMedia", cfg, absPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-retroarch"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system": "genesis",
			}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err, "cmdLaunch should not return error with valid system arg")
	assert.True(t, result.MediaChanged, "MediaChanged should be true")
	mockPlatform.AssertExpectations(t)
}

// TestCmdLaunch_LauncherArgOverridesSystemArg verifies launcher arg takes precedence over system arg
func TestCmdLaunch_LauncherArgOverridesSystemArg(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-default"
`))

	explicitLauncher := platforms.Launcher{
		ID:       "genesis-explicit",
		SystemID: "genesis",
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return &os.Process{}, nil
		},
	}

	// Use a platform-specific absolute path
	absPath := filepath.Join(t.TempDir(), "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{explicitLauncher})
	mockPlatform.On("LaunchMedia", cfg, absPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-explicit"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system":   "genesis",
				"launcher": "genesis-explicit", // Explicit launcher should win
			}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err, "cmdLaunch should not return error")
	assert.True(t, result.MediaChanged, "MediaChanged should be true")
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_InheritsCurrentPlaylistBackgroundSlot(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	absPath := filepath.Join(t.TempDir(), "song.mp3")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockPlatform.On("LaunchMedia", cfg, absPath,
		(*platforms.Launcher)(nil),
		(*database.Database)(nil),
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Slot == mediaslot.Background
		}),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
		},
		Cfg: cfg,
		Playlist: playlists.PlaylistController{
			Current: &playlists.Playlist{Slot: mediaslot.Background},
		},
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_BackgroundSlotUsesNativeAudioOverAudioCore(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	rootDir := t.TempDir()
	songPath := filepath.Join(rootDir, "Music", "song.mp3")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, songPath, []byte("mp3"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "Audio"
launcher = "phosphor"
`))

	// An Audio core that plays mp3 files in the primary slot only, set as
	// the Audio default, and listed first.
	audioCore := platforms.Launcher{
		ID:         "phosphor",
		SystemID:   "Audio",
		Folders:    []string{"Music"},
		Extensions: []string{".mp3"},
	}
	native := platforms.NativeAudioLauncher(nil, nil, nil, nil)
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{audioCore, native})
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir}).Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: rootDir}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, songPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == platforms.NativeAudioLauncherID
		}),
		(*database.Database)(nil),
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Slot == mediaslot.Background
		}),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name:    "launch",
			Args:    []string{songPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{"slot": "background"}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)
	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_PrimarySlotKeepsAudioDefault(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	rootDir := t.TempDir()
	songPath := filepath.Join(rootDir, "Music", "song.mp3")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, songPath, []byte("mp3"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "Audio"
launcher = "phosphor"
`))

	audioCore := platforms.Launcher{
		ID:         "phosphor",
		SystemID:   "Audio",
		Folders:    []string{"Music"},
		Extensions: []string{".mp3"},
	}
	native := platforms.NativeAudioLauncher(nil, nil, nil, nil)
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{audioCore, native})
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir}).Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: rootDir}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, songPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "phosphor"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch", Args: []string{songPath}},
		Cfg: cfg,
	}

	_, err := cmdLaunchWithFS(fs, mockPlatform, env)
	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_AbsolutePathAppliesInferredSystemDefault(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	rootDir := t.TempDir()
	romPath := filepath.Join(rootDir, "GENESIS", "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, romPath, []byte("rom"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-alt"
`))

	baseLauncher := platforms.Launcher{
		ID:         "genesis-base",
		SystemID:   "genesis",
		Folders:    []string{"GENESIS"},
		Extensions: []string{".bin"},
	}
	altLauncher := platforms.Launcher{
		ID:         "genesis-alt",
		SystemID:   "genesis",
		Folders:    []string{"GENESIS"},
		Extensions: []string{".bin"},
	}
	launchers := []platforms.Launcher{baseLauncher, altLauncher}

	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: rootDir}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-alt"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{romPath},
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_AbsolutePathExplicitLauncherOverridesInferredDefault(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	rootDir := t.TempDir()
	romPath := filepath.Join(rootDir, "GENESIS", "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, romPath, []byte("rom"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-alt"
`))

	explicitLauncher := platforms.Launcher{
		ID:         "genesis-explicit",
		SystemID:   "genesis",
		Folders:    []string{"GENESIS"},
		Extensions: []string{".bin"},
	}
	altLauncher := platforms.Launcher{
		ID:         "genesis-alt",
		SystemID:   "genesis",
		Folders:    []string{"GENESIS"},
		Extensions: []string{".bin"},
	}
	launchers := []platforms.Launcher{explicitLauncher, altLauncher}

	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-explicit"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{romPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"launcher": "genesis-explicit",
			}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemDefaultGroupResolvesWithinTargetSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	rootDir := t.TempDir()
	romPath := filepath.Join(rootDir, "GENESIS", "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, romPath, []byte("rom"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "RA"
`))

	baseLauncher := platforms.Launcher{
		ID:         "genesis-base",
		SystemID:   "genesis",
		Folders:    []string{"GENESIS"},
		Extensions: []string{".bin"},
	}
	nesRALauncher := platforms.Launcher{ID: "RANES", SystemID: "nes", Groups: []string{"RA"}}
	genesisRALauncher := platforms.Launcher{ID: "RAGenesis", SystemID: "genesis", Groups: []string{"RA"}}
	launchers := []platforms.Launcher{baseLauncher, nesRALauncher, genesisRALauncher}

	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: rootDir}).Maybe()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "RAGenesis"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{romPath},
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestResolveLauncherRefForSystem_SkipsWrongSystemIDMatch(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	launchers := []platforms.Launcher{
		{ID: "shared-id", SystemID: "nes"},
		{ID: "other", SystemID: "genesis"},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)

	launcherID, found := resolveLauncherRefForSystem(mockPlatform, &platforms.CmdEnv{Cfg: cfg}, "shared-id", "genesis")

	assert.False(t, found)
	assert.Empty(t, launcherID)
	mockPlatform.AssertExpectations(t)
}

func TestApplySystemDefaultLauncher_UsesOrderedGlobalPreference(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[launchers]
preference = ["Native", "RetroDECK"]
`))
	launchers := []platforms.Launcher{
		{
			ID: "NativeSNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupNative},
			Availability: func(*config.Instance) error { return errors.New("unavailable") },
		},
		{ID: "RetroDECKSNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupRetroDECK}},
	}
	mockPlatform.On("Launchers", cfg).Once().Return(launchers)
	env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)}}

	launcherID := applySystemDefaultLauncher(mockPlatform, &env, "SNES")

	assert.Equal(t, "RetroDECKSNES", launcherID)
	assert.Equal(t, "RetroDECKSNES", env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))
	mockPlatform.AssertExpectations(t)
}

// TestApplySystemDefaultLauncher_SkipsUninstalledMisterCoreFamily is the
// MiSTer shape of an ordered preference: the device has LLAPI cores but no
// unstable nightlies, so the first entry must fall through instead of matching
// a family that is not installed.
func TestApplySystemDefaultLauncher_SkipsUninstalledMisterCoreFamily(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[launchers]
preference = ["Unstable", "LLAPI"]
`))
	launchers := []platforms.Launcher{
		{
			ID: "UnstableSNES", SystemID: "SNES",
			Groups:       []string{platformshared.LauncherGroupUnstable},
			Availability: func(*config.Instance) error { return errors.New("core not installed") },
		},
		{ID: "LLAPISNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupLLAPI}},
		{ID: "SNES", SystemID: "SNES"},
	}
	mockPlatform.On("Launchers", cfg).Once().Return(launchers)
	env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)}}

	launcherID := applySystemDefaultLauncher(mockPlatform, &env, "SNES")

	assert.Equal(t, "LLAPISNES", launcherID)
	mockPlatform.AssertExpectations(t)
}

func TestNGPCLegacyLauncherPreferences(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, toml, explicit string }{
		{
			name: "system default",
			toml: `[[systems.default]]
system = "NeoGeoPocketColor"
launcher = "NeoGeoPocketColor"`,
		},
		{
			name: "global preference",
			toml: `[launchers]
preference = ["NeoGeoPocketColor"]`,
		},
		{name: "explicit tag", explicit: "NeoGeoPocketColor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Instance{}
			require.NoError(t, cfg.LoadTOML(tc.toml))
			pl := mocks.NewMockPlatform()
			if tc.explicit == "" {
				pl.On("Launchers", cfg).Once().Return([]platforms.Launcher{
					{ID: "KitrinxNeoGeoPocketColor", SystemID: "NeoGeoPocketColor"},
					{ID: "NeoGeoPocketColor", SystemID: "NeoGeoPocketColor"},
				})
			}
			env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)}}
			if tc.explicit != "" {
				env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, tc.explicit)
			}
			assert.Equal(t, "NeoGeoPocketColor", applySystemDefaultLauncher(pl, &env, "NeoGeoPocketColor"))
			pl.AssertExpectations(t)
		})
	}
}

func TestApplySystemDefaultLauncher_SystemDefaultBeatsGlobalPreference(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[launchers]
preference = ["Native"]

[[systems.default]]
system = "SNES"
launcher = "RetroDECK"
`))
	launchers := []platforms.Launcher{
		{ID: "NativeSNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupNative}},
		{ID: "RetroDECKSNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupRetroDECK}},
	}
	mockPlatform.On("Launchers", cfg).Once().Return(launchers)
	env := platforms.CmdEnv{Cfg: cfg, Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)}}

	launcherID := applySystemDefaultLauncher(mockPlatform, &env, "SNES")

	assert.Equal(t, "RetroDECKSNES", launcherID)
	mockPlatform.AssertExpectations(t)
}

func TestLaunchClosurePreservesExplicitLauncher(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	launcher := platforms.Launcher{ID: "ExplicitSNES", SystemID: "SNES"}
	path := filepath.Join("games", "game.sfc")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Once().Return([]platforms.Launcher{launcher})
	mockPlatform.On("LaunchMedia", cfg, path,
		mock.MatchedBy(func(selected *platforms.Launcher) bool {
			return selected != nil && selected.ID == launcher.ID
		}), (*database.Database)(nil), (*platforms.LaunchOptions)(nil)).Return(nil)
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(map[string]string{
			string(zapscript.KeyLauncher): launcher.ID,
		})},
	}

	launch := getLaunchClosure(mockPlatform, &env, true)
	require.NoError(t, launch(launchTarget{path: path, systemID: "SNES"}))
	mockPlatform.AssertExpectations(t)
}

type normalizedLaunchPlatform struct {
	*mocks.MockPlatform
	path string
}

func (p *normalizedLaunchPlatform) NormalizeLaunchPath(string) string {
	return p.path
}

func TestLaunchClosureSkipsNormalizedTargetBeforeEffects(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	path := filepath.Join(t.TempDir(), "game.zip", "game.sfc")
	launcher := platforms.Launcher{ID: "SNES", SystemID: "SNES"}
	pl := &normalizedLaunchPlatform{MockPlatform: mocks.NewMockPlatform(), path: path}
	pl.On("Launchers", cfg).Return([]platforms.Launcher{launcher})
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(map[string]string{"launcher": launcher.ID})},
		SkipMediaLaunch: func(target platforms.ResolvedLaunch) bool {
			assert.Equal(t, path, target.Path)
			assert.Equal(t, launcher.ID, target.Launcher.ID)
			return true
		},
		PrepareMediaLaunch: func(platforms.ResolvedLaunch) (bool, error) {
			t.Fatal("a no-op must not prepare playback or prompt")
			return false, nil
		},
		BeforeExit: func() { t.Fatal("a no-op must not run before_exit") },
		AcquireLaunch: func() (func(), error) {
			t.Fatal("a no-op must not acquire the launch guard")
			return func() {}, nil
		},
	}
	launch := getLaunchClosure(pl, &env, true)
	require.ErrorIs(t, launch(launchTarget{path: filepath.Dir(path)}), errMediaLaunchSkipped)
	pl.AssertNotCalled(t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestLaunchClosurePreservesArchiveMediaOverride(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	root := t.TempDir()
	archive := filepath.Join(root, "game.zip")
	path := filepath.Join(archive, "game.sfc")
	pl := &normalizedLaunchPlatform{MockPlatform: mocks.NewMockPlatform(), path: path}
	pl.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()}).Maybe()
	pl.On("RootDirs", cfg).Return([]string{root}).Maybe()
	pl.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "Default", SystemID: "SNES", Folders: []string{root}, Extensions: []string{".zip"}},
		{ID: "Override", SystemID: "SNES"},
	})
	mediaDB := helpers.NewMockMediaDBI()
	mediaDB.On("FindSystemBySystemID", "SNES").
		Return(database.System{DBID: 10, SystemID: "SNES"}, nil).Once()
	indexedArchive := pathutil.CanonicalMediaPath(archive)
	mediaDB.On("FindMediaBySystemAndPath", mock.Anything, int64(10), indexedArchive).
		Return(&database.Media{DBID: 123, Path: indexedArchive}, nil).Once()
	mediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(123)).
		Return([]database.MediaProperty{{TypeTag: launcherOverridePropertyTypeTag(), Text: "Override"}}, nil).Once()
	env := platforms.CmdEnv{
		Cfg: cfg, Database: &database.Database{MediaDB: mediaDB},
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)},
		SkipMediaLaunch: func(target platforms.ResolvedLaunch) bool {
			assert.Equal(t, path, target.Path)
			require.NotNil(t, target.Launcher)
			assert.Equal(t, "Override", target.Launcher.ID)
			return true
		},
	}
	launch := getLaunchClosure(pl, &env, false)
	require.ErrorIs(t, launch(launchTarget{path: archive, resolveMediaByPath: true}), errMediaLaunchSkipped)
	mediaDB.AssertExpectations(t)
}

func TestLaunchClosureResolvesDefaultActionBeforeSuppression(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`[[launchers.default]]
launcher = "SNES"
action = "details"`))
	launcher := platforms.Launcher{ID: "SNES", SystemID: "SNES"}
	path := filepath.Join(t.TempDir(), "game.sfc")
	pl := mocks.NewMockPlatform()
	pl.On("Launchers", cfg).Return([]platforms.Launcher{launcher})
	pl.On("LaunchMedia", cfg, path, mock.Anything, (*database.Database)(nil),
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.Action == "details"
		})).Return(nil).Once()
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(map[string]string{"launcher": launcher.ID})},
		SkipMediaLaunch: func(target platforms.ResolvedLaunch) bool {
			return target.Options == nil || target.Options.Action != "details"
		},
	}
	launch := getLaunchClosure(pl, &env, true)
	require.NoError(t, launch(launchTarget{path: path}))
	pl.AssertExpectations(t)
}

// The allow list is user policy written against the requested path. Normalizing
// before the check tested a MiSTer ZIP as game.zip/game.sfc in tap mode and as
// game.zip everywhere else, so the same allow_file entry decided differently
// depending on scan mode.
func TestLaunchClosureChecksAllowListOnRequestedPath(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML("[launchers]\nallow_file = ['.*\\.zip']"))
	root := t.TempDir()
	archive := filepath.Join(root, "game.zip")
	child := filepath.Join(archive, "game.sfc")
	launcher := platforms.Launcher{ID: "SNES", SystemID: "SNES", AllowListOnly: true}
	pl := &normalizedLaunchPlatform{MockPlatform: mocks.NewMockPlatform(), path: child}
	pl.On("Launchers", cfg).Return([]platforms.Launcher{launcher})
	pl.On("LaunchMedia", cfg, child, mock.Anything, (*database.Database)(nil), mock.Anything).
		Return(nil).Once()
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(map[string]string{"launcher": launcher.ID})},
		// Non-nil so the path is normalized, but never suppressing, so the
		// launch runs through both allow-list checks.
		SkipMediaLaunch: func(platforms.ResolvedLaunch) bool { return false },
	}
	launch := getLaunchClosure(pl, &env, true)
	require.NoError(t, launch(launchTarget{path: archive}))
	pl.AssertExpectations(t)
}

func TestLaunchClosureHoldsMediaLaunchGate(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	path := filepath.Join("games", "game.sfc")
	mockPlatform := mocks.NewMockPlatform()
	gateHeld := false
	published := false
	mockPlatform.On(
		"LaunchMedia", cfg, path, (*platforms.Launcher)(nil),
		(*database.Database)(nil), mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil && opts.ActiveMediaPublisher != nil
		}),
	).Run(func(args mock.Arguments) {
		assert.True(t, gateHeld)
		opts, ok := args.Get(4).(*platforms.LaunchOptions)
		require.True(t, ok)
		opts.ActiveMediaPublisher(&models.ActiveMedia{SystemID: "SNES", Name: "Game"})
	}).Return(nil).Once()
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)},
		AcquireMediaLaunch: func() (platforms.MediaLaunchAccess, error) {
			gateHeld = true
			return platforms.MediaLaunchAccess{
				SetActiveMedia: func(*models.ActiveMedia) { published = true },
				Release:        func() { gateHeld = false },
			}, nil
		},
	}

	launch := getLaunchClosure(mockPlatform, &env, true)
	require.NoError(t, launch(launchTarget{path: path, systemID: "SNES"}))
	assert.True(t, published)
	assert.False(t, gateHeld)
	mockPlatform.AssertExpectations(t)
}

func TestLaunchClosureAppliesSystemDefault(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "SNES"
launcher = "Native"
`))
	launcher := platforms.Launcher{
		ID: "NativeSNES", SystemID: "SNES", Groups: []string{platformshared.LauncherGroupNative},
	}
	path := filepath.Join("games", "game.sfc")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Once().Return([]platforms.Launcher{launcher})
	mockPlatform.On("LaunchMedia", cfg, path,
		mock.MatchedBy(func(selected *platforms.Launcher) bool {
			return selected != nil && selected.ID == launcher.ID
		}), (*database.Database)(nil), (*platforms.LaunchOptions)(nil)).Return(nil)
	env := platforms.CmdEnv{
		Cfg:       cfg,
		Cmd:       zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)},
		Launchers: &platforms.LauncherSnapshot{},
	}

	launch := getLaunchClosure(mockPlatform, &env, false)
	require.NoError(t, launch(launchTarget{path: path, systemID: "SNES"}))
	assert.Equal(t, launcher.ID, env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))
	mockPlatform.AssertExpectations(t)
}

// A system default applied for a pick that found no launcher must not carry
// into the next pick a random launch retries with.
func TestLaunchClosureDropsDefaultAfterNoLauncher(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "GameboyColor"
launcher = "GBC"

[[systems.default]]
system = "SNES"
launcher = "SNES"
`))
	gbc := platforms.Launcher{ID: "GBC", SystemID: systemdefs.SystemGameboyColor}
	snes := platforms.Launcher{ID: "SNES", SystemID: systemdefs.SystemSNES}
	gbcPath := filepath.Join("games", "game.gbc")
	snesPath := filepath.Join("games", "game.sfc")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{gbc, snes})
	mockPlatform.On("LaunchMedia", cfg, gbcPath, mock.Anything, mock.Anything, mock.Anything).
		Return(fmt.Errorf("launch: %w", pathhelpers.ErrNoLauncher)).Once()
	mockPlatform.On("LaunchMedia", cfg, snesPath,
		mock.MatchedBy(func(selected *platforms.Launcher) bool {
			return selected != nil && selected.ID == snes.ID
		}), mock.Anything, mock.Anything).Return(nil).Once()
	env := platforms.CmdEnv{
		Cfg: cfg,
		Cmd: zapscript.Command{AdvArgs: zapscript.NewAdvArgs(nil)},
	}

	launch := getLaunchClosure(mockPlatform, &env, false)
	require.ErrorIs(t, launch(launchTarget{path: gbcPath, systemID: systemdefs.SystemGameboyColor}),
		pathhelpers.ErrNoLauncher)
	assert.Empty(t, env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))
	require.NoError(t, launch(launchTarget{path: snesPath, systemID: systemdefs.SystemSNES}))
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SetNameArgsPassedThrough(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	absPath := filepath.Join(t.TempDir(), "game.nes")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockPlatform.On("LaunchMedia", cfg, absPath,
		(*platforms.Launcher)(nil), (*database.Database)(nil),
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool {
			return opts != nil &&
				opts.SetName == "RA_NES" &&
				opts.SetNameSameDir == "notabool" &&
				opts.Action == ""
		})).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"set_name":          "RA_NES",
				"set_name_same_dir": "notabool",
			}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

// TestCmdLaunch_InvalidSystemArgReturnsError verifies invalid system returns validation error
func TestCmdLaunch_InvalidSystemArgReturnsError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}

	// Mock Launchers for advargs validation context
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	// Use a platform-specific absolute path
	absPath := filepath.Join(t.TempDir(), "game.bin")

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system": "invalidname", // Invalid system should return validation error
			}),
		},
		Cfg: cfg,
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.Error(t, err, "cmdLaunch should return error for invalid system")
	assert.Contains(t, err.Error(), "invalidname", "error should mention invalid system name")
}

// TestCmdLaunch_SystemArgWithNoDefaults verifies system with no configured defaults works
func TestCmdLaunch_SystemArgWithNoDefaults(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}

	// Mock Launchers for advargs validation context
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	// Use a platform-specific absolute path
	absPath := filepath.Join(t.TempDir(), "game.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, absPath, []byte("rom"), 0o600))
	mockPlatform.On("LaunchMedia", cfg, absPath,
		(*platforms.Launcher)(nil), (*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{absPath},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system": "genesis",
			}),
		},
		Cfg: cfg,
	}

	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err, "cmdLaunch should work with valid system but no defaults")
	assert.True(t, result.MediaChanged, "MediaChanged should be true")
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_DelegationToTitlePreservesLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "snes"
launcher = "snes-retroarch"
`))

	snesLauncher := platforms.Launcher{
		ID:       "snes-retroarch",
		SystemID: "SNES",
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return &os.Process{}, nil
		},
	}

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{snesLauncher})
	mockPlatform.On("RootDirs", cfg).Return([]string{})
	mockPlatform.On("LaunchMedia", cfg, mock.AnythingOfType("string"),
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "snes-retroarch"
		}),
		mock.Anything,
		mock.Anything,
	).Return(nil)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("GetCachedSlugResolutionMedia",
		mock.Anything, "SNES", "supermarioworld", mock.Anything).
		Return(database.SlugResolution{}, database.SearchResultWithCursor{}, false)
	mockMediaDB.On("SearchMediaBySlug",
		mock.Anything, "SNES", "supermarioworld", mock.Anything).
		Return([]database.SearchResultWithCursor{
			{Path: "/games/snes/Super Mario World.sfc", SystemID: "SNES", Name: "Super Mario World"},
		}, nil)
	mockMediaDB.On("SetCachedSlugResolution",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{"snes/Super Mario World"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdLaunch(mockPlatform, env)

	require.NoError(t, err, "cmdLaunch should not error for title format delegation")
	assert.True(t, result.MediaChanged, "MediaChanged should be true")
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemPathFormatUsesDefaultLauncher(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	// Create temp dir with a game file
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "game.sfc"), []byte("test"), 0o600))

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "snes"
launcher = "snes-retroarch"
`))

	snesLauncher := platforms.Launcher{
		ID:       "snes-retroarch",
		SystemID: "SNES",
		Folders:  []string{tmpDir},
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return &os.Process{}, nil
		},
	}

	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{snesLauncher})
	mockPlatform.On("RootDirs", cfg).Return([]string{})
	mockPlatform.On("LaunchMedia", cfg, mock.AnythingOfType("string"),
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "snes-retroarch"
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil)).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{"snes/game.sfc"},
		},
		Cfg: cfg,
	}

	result, err := cmdLaunch(mockPlatform, env)

	require.NoError(t, err, "cmdLaunch should not error for valid system/path format")
	assert.True(t, result.MediaChanged, "MediaChanged should be true")
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemPathFormatAcceptsHostSeparators(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rel  []string
	}{
		{name: "file in launcher folder", rel: []string{"snes", "game.sfc"}},
		{name: "file in subfolder", rel: []string{"snes", "Sub Dir", "game.sfc"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			want := filepath.Join(tmpDir, filepath.Join(tt.rel[1:]...))
			require.NoError(t, os.MkdirAll(filepath.Dir(want), 0o750))
			require.NoError(t, os.WriteFile(want, []byte("test"), 0o600))

			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "snes"
launcher = "snes-retroarch"
`))
			snesLauncher := platforms.Launcher{
				ID:       "snes-retroarch",
				SystemID: "SNES",
				Folders:  []string{tmpDir},
				Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
					return &os.Process{}, nil
				},
			}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{snesLauncher})
			mockPlatform.On("RootDirs", cfg).Return([]string{})
			mockPlatform.On("LaunchMedia", cfg, want,
				mock.MatchedBy(func(l *platforms.Launcher) bool {
					return l != nil && l.ID == "snes-retroarch"
				}),
				(*database.Database)(nil),
				(*platforms.LaunchOptions)(nil)).Return(nil)

			env := platforms.CmdEnv{
				Cmd: zapscript.Command{Name: "launch", Args: []string{filepath.Join(tt.rel...)}},
				Cfg: cfg,
			}

			result, err := cmdLaunch(mockPlatform, env)

			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestCmdLaunch_SystemPathFormatDoesNotLaunchADirectory(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "Game.chd"), 0o750))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{{
		ID: "snes-retroarch", SystemID: "SNES", Folders: []string{tmpDir},
	}})
	mockPlatform.On("RootDirs", cfg).Return([]string{})

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{filepath.Join("snes", "Game.chd")},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: helpers.NewMockMediaDBI()},
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.ErrorIs(t, err, ErrFileNotFound)
	mockPlatform.AssertNotCalled(
		t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	)
}

func TestCmdLaunch_SystemPathUsesPathRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		createDirectPath bool
	}{
		{
			name:             "direct relative path keeps precedence",
			createDirectPath: true,
		},
		{
			name: "launcher folder resolves from path root",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := helpers.NewMemoryFS()
			pathRoot := launchTestAbsPath("path-root")
			directPath := filepath.Join(pathRoot, "snes", "game.sfc")
			launcherPath := filepath.Join(pathRoot, "Console", "SNES", "game.sfc")
			require.NoError(t, fs.WriteFile(launcherPath, []byte("launcher"), 0o600))

			wantPath := launcherPath
			if tt.createDirectPath {
				require.NoError(t, fs.WriteFile(directPath, []byte("direct"), 0o600))
				wantPath = directPath
			}

			cfg := &config.Instance{}
			launcher := platforms.Launcher{
				ID:         "snes",
				SystemID:   "SNES",
				Folders:    []string{filepath.Join("Console", "SNES")},
				Extensions: []string{".sfc"},
			}
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{launcher})
			mockPlatform.On("RootDirs", cfg).Return([]string{})
			mockPlatform.On("Settings").Return(platforms.Settings{DataDir: launchTestAbsPath("data")}).Maybe()
			mockPlatform.On(
				"LaunchMedia",
				cfg,
				wantPath,
				// The direct path is outside every launcher folder, so its
				// system is guessed and its launcher chosen; the path is
				// what this test is about.
				mock.Anything,
				(*database.Database)(nil),
				(*platforms.LaunchOptions)(nil),
			).Return(nil).Once()

			env := platforms.CmdEnv{
				Cmd: zapscript.Command{
					Name: "launch",
					Args: []string{filepath.ToSlash(filepath.Join("snes", "game.sfc"))},
				},
				Cfg:      cfg,
				PathRoot: pathRoot,
			}

			result, err := cmdLaunchWithFS(fs.Fs, mockPlatform, env)

			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestCmdLaunch_SystemArgGuidesExternalRelativePath(t *testing.T) {
	t.Parallel()

	fs := helpers.NewMemoryFS()
	pathRoot := launchTestAbsPath("external-drive")
	resolvedPath := filepath.Join(pathRoot, "SomeGame.bin")
	require.NoError(t, fs.WriteFile(resolvedPath, []byte("game"), 0o600))

	cfg := &config.Instance{}
	genesisLauncher := platforms.Launcher{
		ID:         systemdefs.SystemGenesis,
		SystemID:   systemdefs.SystemGenesis,
		Folders:    []string{"Genesis"},
		Extensions: []string{".bin"},
	}
	psxLauncher := platforms.Launcher{
		ID:         systemdefs.SystemPSX,
		SystemID:   systemdefs.SystemPSX,
		Folders:    []string{"PSX"},
		Extensions: []string{".bin"},
	}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{genesisLauncher, psxLauncher})
	mockPlatform.On("RootDirs", cfg).Return([]string{})
	mockPlatform.On(
		"LaunchMedia",
		cfg,
		resolvedPath,
		mock.MatchedBy(func(launcher *platforms.Launcher) bool {
			return launcher != nil && launcher.ID == systemdefs.SystemGenesis
		}),
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	reader := zapscript.NewParser("SomeGame.bin?system=Genesis")
	script, err := reader.ParseScript()
	require.NoError(t, err)
	require.Len(t, script.Cmds, 1)

	env := platforms.CmdEnv{
		Cmd:      script.Cmds[0],
		Cfg:      cfg,
		PathRoot: pathRoot,
	}
	result, err := cmdLaunchWithFS(fs.Fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestInferLauncherForSystemPath_RejectsSameSystemAmbiguity(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "GenesisOne", SystemID: systemdefs.SystemGenesis, Extensions: []string{".bin"}},
		{ID: "GenesisTwo", SystemID: systemdefs.SystemGenesis, Extensions: []string{".bin"}},
	})

	launcher, found := inferLauncherForSystemPath(
		mockPlatform,
		&platforms.CmdEnv{Cfg: cfg},
		filepath.Join("games", "SomeGame.bin"),
		systemdefs.SystemGenesis,
	)

	assert.False(t, found)
	assert.Empty(t, launcher.ID)
	mockPlatform.AssertExpectations(t)
}

func TestInferLauncherForSystemPath_PrefersUniqueDetectedLauncher(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	detected, missing := true, false
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "GenesisMissing", SystemID: systemdefs.SystemGenesis, Extensions: []string{".bin"}, Detected: &missing},
		{ID: "GenesisInstalled", SystemID: systemdefs.SystemGenesis, Extensions: []string{".bin"}, Detected: &detected},
	})

	launcher, found := inferLauncherForSystemPath(
		mockPlatform,
		&platforms.CmdEnv{Cfg: cfg},
		filepath.Join("games", "SomeGame.bin"),
		systemdefs.SystemGenesis,
	)

	require.True(t, found)
	assert.Equal(t, "GenesisInstalled", launcher.ID)
	mockPlatform.AssertExpectations(t)
}

func TestInferLauncherForPath_SkipsKnownMissingLauncher(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	detected, missing := true, false
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "NESMissing", SystemID: systemdefs.SystemNES, Schemes: []string{"custom"}, Detected: &missing},
		{ID: "SNESInstalled", SystemID: systemdefs.SystemSNES, Schemes: []string{"custom"}, Detected: &detected},
		{ID: "SNESSecond", SystemID: systemdefs.SystemSNES, Schemes: []string{"custom"}, Detected: &detected},
	})

	launcher, found := inferLauncherForPath(mockPlatform, &platforms.CmdEnv{Cfg: cfg}, "custom://abc/game.bin")

	require.True(t, found)
	assert.Equal(t, "SNESInstalled", launcher.ID, "first registered launcher that is not known missing")
	mockPlatform.AssertExpectations(t)
}

func TestInferLauncherForPath_AllMissingKeepsFirst(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	missing := false
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "First", SystemID: systemdefs.SystemNES, Schemes: []string{"custom"}, Detected: &missing},
		{ID: "Second", SystemID: systemdefs.SystemNES, Schemes: []string{"custom"}, Detected: &missing},
	})

	launcher, found := inferLauncherForPath(mockPlatform, &platforms.CmdEnv{Cfg: cfg}, "custom://abc/game.nes")

	require.True(t, found)
	assert.Equal(t, "First", launcher.ID)
	mockPlatform.AssertExpectations(t)
}

// TestInferLauncherForSystemPath_SkipsScanOnly covers a custom launcher that
// only widens a system's media directories. It shares the stock launcher's
// extension, so counting it as a candidate would make every launch for that
// system ambiguous.
func TestInferLauncherForSystemPath_SkipsScanOnly(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{
			ID: "Famicom", SystemID: systemdefs.SystemNES,
			Folders:    []string{filepath.Join("games", "famicom")},
			Extensions: []string{".nes"}, ScanOnly: true,
		},
		{
			ID: systemdefs.SystemNES, SystemID: systemdefs.SystemNES,
			Folders: []string{"NES"}, Extensions: []string{".nes"},
		},
	})

	launcher, found := inferLauncherForSystemPath(
		mockPlatform,
		&platforms.CmdEnv{Cfg: cfg},
		filepath.Join("games", "famicom", "Rockman 4.nes"),
		systemdefs.SystemNES,
	)

	assert.True(t, found)
	assert.Equal(t, systemdefs.SystemNES, launcher.ID)
	mockPlatform.AssertExpectations(t)
}

// TestCmdLaunch_ExplicitScanOnlyLauncherDelegates covers naming a scan-only
// launcher in the launcher argument. It cannot start anything itself, so the
// launch has to go to the system's real launcher rather than being refused.
func TestCmdLaunch_ExplicitScanOnlyLauncherDelegates(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()
	mediaPath := filepath.Join(tmpDir, "Rockman 4.nes")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, mediaPath, []byte("rom"), 0o600))
	require.NoError(t, os.WriteFile(mediaPath, []byte("test"), 0o600))

	cfg := &config.Instance{}
	scanOnly := platforms.Launcher{
		ID: "Famicom", SystemID: systemdefs.SystemNES,
		Folders: []string{tmpDir}, Extensions: []string{".nes"}, ScanOnly: true,
	}
	systemLauncher := platforms.Launcher{
		ID: systemdefs.SystemNES, SystemID: systemdefs.SystemNES,
		Folders: []string{"NES"}, Extensions: []string{".nes"},
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return nil, nil //nolint:nilnil // test stub
		},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{scanOnly, systemLauncher})
	mockPlatform.On("RootDirs", cfg).Return([]string{}).Maybe()
	mockPlatform.On(
		"LaunchMedia", cfg, mediaPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == systemdefs.SystemNES
		}),
		(*database.Database)(nil), (*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	originalCache := pathhelpers.GlobalLauncherCache
	testCache := &pathhelpers.LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	pathhelpers.GlobalLauncherCache = testCache
	defer func() { pathhelpers.GlobalLauncherCache = originalCache }()

	reader := zapscript.NewParser(mediaPath + "?launcher=Famicom")
	script, err := reader.ParseScript()
	require.NoError(t, err)
	require.Len(t, script.Cmds, 1)

	env := platforms.CmdEnv{Cmd: script.Cmds[0], Cfg: cfg}
	result, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemDefaultDoesNotBypassLauncherAllowlist(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-restricted"
`))
	path := launchTestAbsPath("external-drive", "SomeGame.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, path, []byte("rom"), 0o600))
	launcher := platforms.Launcher{
		ID:            "genesis-restricted",
		SystemID:      systemdefs.SystemGenesis,
		Extensions:    []string{".bin"},
		AllowListOnly: true,
	}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{launcher})

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: zapscript.ZapScriptCmdLaunch,
			Args: []string{path},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system": systemdefs.SystemGenesis,
			}),
		},
		Cfg: cfg,
	}
	_, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.ErrorContains(t, err, "file not allowed")
	mockPlatform.AssertNotCalled(
		t,
		"LaunchMedia",
		cfg,
		path,
		mock.Anything,
		(*database.Database)(nil),
		(*platforms.LaunchOptions)(nil),
	)
	mockPlatform.AssertExpectations(t)
}

func TestCmdLaunch_SystemArgDoesNotBypassLauncherAllowlist(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	path := launchTestAbsPath("external-drive", "SomeGame.bin")
	// The launch checks an absolute path exists before launching it.
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, path, []byte("rom"), 0o600))
	launcher := platforms.Launcher{
		ID:            systemdefs.SystemGenesis,
		SystemID:      systemdefs.SystemGenesis,
		Extensions:    []string{".bin"},
		AllowListOnly: true,
	}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{launcher})

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: zapscript.ZapScriptCmdLaunch,
			Args: []string{path},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				"system": systemdefs.SystemGenesis,
			}),
		},
		Cfg: cfg,
	}
	_, err := cmdLaunchWithFS(fs, mockPlatform, env)

	require.ErrorContains(t, err, "file not allowed")
	mockPlatform.AssertExpectations(t)
}

func TestFindFile_ResolvesCaseInsensitiveVirtualZipPath(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := filepath.Join(t.TempDir(), "games")
	virtualGame := "Neo Turf Masters (turfmast).neo"
	zipPath := filepath.Join(rootDir, "NEOGEO", "NEOGEO.zip")
	relativePath := filepath.Join("NeoGeo", "NEOGEO.zip", virtualGame)
	expectedPath := filepath.Join(rootDir, "NEOGEO", "NEOGEO.zip", virtualGame)

	require.NoError(t, fs.MkdirAll(filepath.Dir(zipPath), 0o700))
	require.NoError(t, afero.WriteFile(fs, zipPath, []byte("test"), 0o600))
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})

	result, err := findFile(fs, mockPlatform, cfg, nil, relativePath)

	require.NoError(t, err)
	assert.Equal(t, expectedPath, result)
	mockPlatform.AssertExpectations(t)
}

func TestFindFile_ResolvesCaseInsensitiveAbsoluteVirtualZipPath(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	virtualGame := "Neo Turf Masters (turfmast).neo"
	zipPath := filepath.Join(rootDir, "NEOGEO", "NEOGEO.zip")
	absolutePath := filepath.Join(rootDir, "neogeo", "NEOGEO.zip", virtualGame)
	expectedPath := filepath.Join(rootDir, "NEOGEO", "NEOGEO.zip", virtualGame)

	require.NoError(t, fs.MkdirAll(filepath.Dir(zipPath), 0o700))
	require.NoError(t, afero.WriteFile(fs, zipPath, []byte("test"), 0o600))

	result, err := findFile(fs, mockPlatform, cfg, nil, absolutePath)

	require.NoError(t, err)
	assert.Equal(t, expectedPath, result)
	mockPlatform.AssertExpectations(t)
}

func TestFindFile_ResolvesAbsolute7zMemberPath(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	archive := filepath.Join(rootDir, "snes", "Pack.7z")
	require.NoError(t, fs.MkdirAll(filepath.Dir(archive), 0o700))
	require.NoError(t, afero.WriteFile(fs, archive, []byte("test"), 0o600))

	member := filepath.Join(archive, "B.sfc")
	result, err := findFile(fs, mockPlatform, cfg, nil, member)

	require.NoError(t, err)
	assert.Equal(t, member, result)
	mockPlatform.AssertExpectations(t)
}

// containerPlatform is a mock platform that declares its own container
// extensions.
type containerPlatform struct {
	*mocks.MockPlatform
	exts []string
}

func (p containerPlatform) ContainerExtensions() []string { return p.exts }

// An entry inside a file is found only when the file's extension is one of
// the platform's container extensions. A platform that declares none, such
// as MiSTer, gets zip, 7z, txt and vhd.
func TestFindFile_PlatformContainerExtensions(t *testing.T) {
	t.Parallel()

	containers := []string{"Pack.zip", "Pack.7z", "List.txt", "Disk.vhd"}
	tests := []struct {
		want     map[string]bool
		name     string
		declared []string
		declares bool
	}{
		{
			name: "default",
			want: map[string]bool{"Pack.zip": true, "Pack.7z": true, "List.txt": true, "Disk.vhd": true},
		},
		{
			name:     "zip only",
			declares: true,
			declared: []string{".zip"},
			want:     map[string]bool{"Pack.zip": true},
		},
		{
			name:     "none",
			declares: true,
			declared: []string{},
			want:     map[string]bool{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{}).Maybe()
			var pl platforms.Platform = mockPlatform
			if tt.declares {
				pl = containerPlatform{MockPlatform: mockPlatform, exts: tt.declared}
			}
			fs := afero.NewMemMapFs()
			rootDir := launchTestAbsPath("games")
			for _, name := range containers {
				container := filepath.Join(rootDir, "snes", name)
				require.NoError(t, fs.MkdirAll(filepath.Dir(container), 0o700))
				require.NoError(t, afero.WriteFile(fs, container, []byte("test"), 0o600))

				entry := filepath.Join(container, "Game.sfc")
				result, err := findFile(fs, pl, cfg, nil, entry)
				if tt.want[name] {
					require.NoError(t, err, name)
					assert.Equal(t, entry, result, name)
				} else {
					require.Error(t, err, name)
				}
			}
		})
	}
}

func TestFindFile_FolderNamedLikeArchiveIsLookedUpAsFolder(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	dir := filepath.Join(rootDir, "snes", "Pack.7z")
	game := filepath.Join(dir, "Game.sfc")
	require.NoError(t, fs.MkdirAll(dir, 0o700))
	require.NoError(t, afero.WriteFile(fs, game, []byte("test"), 0o600))
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	result, err := findFile(fs, mockPlatform, cfg, nil, filepath.Join(dir, "game.sfc"))
	require.NoError(t, err)
	assert.Equal(t, game, result, "the file's own spelling is found")

	_, err = findFile(fs, mockPlatform, cfg, nil, filepath.Join(dir, "Missing.sfc"))
	require.ErrorIs(t, err, ErrFileNotFound)
}

func TestFindFile_ParentAfterArchiveCannotLeaveRoot(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	archive := filepath.Join(rootDir, "Pack.7z")
	require.NoError(t, fs.MkdirAll(rootDir, 0o700))
	require.NoError(t, afero.WriteFile(fs, archive, []byte("test"), 0o600))
	outside := launchTestAbsPath("outside.sfc")
	require.NoError(t, afero.WriteFile(fs, outside, []byte("test"), 0o600))
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	result, err := findFile(fs, mockPlatform, cfg, nil, filepath.Join("Pack.7z", "..", "..", "outside.sfc"))
	require.ErrorIs(t, err, ErrFileNotFound)
	assert.NotEqual(t, outside, result)
}

func TestFindFile_ResolvesCaseInsensitiveVirtualTxtPath(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	virtualGame := "Favorite Game.sfc"
	txtPath := filepath.Join(rootDir, "SNES", "Favorites.txt")
	relativePath := filepath.Join("snes", "Favorites.txt", virtualGame)
	expectedPath := filepath.Join(rootDir, "SNES", "Favorites.txt", virtualGame)

	require.NoError(t, fs.MkdirAll(filepath.Dir(txtPath), 0o700))
	require.NoError(t, afero.WriteFile(fs, txtPath, []byte("test"), 0o600))
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})

	result, err := findFile(fs, mockPlatform, cfg, nil, relativePath)

	require.NoError(t, err)
	assert.Equal(t, expectedPath, result)
	mockPlatform.AssertExpectations(t)
}

func TestFindFile_ResolvesGameInsideDiskImage(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	imagePath := filepath.Join(rootDir, "AcornElectron", "boot.vhd")
	require.NoError(t, fs.MkdirAll(filepath.Dir(imagePath), 0o700))
	require.NoError(t, afero.WriteFile(fs, imagePath, []byte("test"), 0o600))

	inside := filepath.Join(rootDir, "acornelectron", "BOOT.VHD", "Elite")
	result, err := findFile(fs, mockPlatform, cfg, nil, inside)

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(imagePath, "Elite"), result)

	bare, err := findFile(fs, mockPlatform, cfg, nil, imagePath)

	require.NoError(t, err)
	assert.Equal(t, imagePath, bare)
	mockPlatform.AssertExpectations(t)
}

func TestFindFile_ReturnsAmbiguousCaseInsensitivePathError(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	fs := afero.NewMemMapFs()
	rootDir := launchTestAbsPath("games")
	relativePath := filepath.Join("neogeo", "game.zip")

	require.NoError(t, fs.MkdirAll(filepath.Join(rootDir, "NEOGEO"), 0o700))
	require.NoError(t, fs.MkdirAll(filepath.Join(rootDir, "NeoGeo"), 0o700))
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})

	result, err := findFile(fs, mockPlatform, cfg, nil, relativePath)

	require.Error(t, err)
	assert.Empty(t, result)
	assert.Contains(t, err.Error(), "ambiguous case-insensitive path")
	mockPlatform.AssertExpectations(t)
}

// TestCmdLaunch_FileNotFound verifies that ErrFileNotFound is returned when file doesn't exist
func TestCmdLaunch_FileNotFound(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}

	// Use empty folders so file lookup fails
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{
			ID:       "snes-launcher",
			SystemID: "SNES",
			Folders:  []string{}, // No folders = can't find files
		},
	})
	mockPlatform.On("RootDirs", cfg).Return([]string{})

	mockMediaDB := helpers.NewMockMediaDBI()
	// Return empty results for the media search
	mockMediaDB.On("SearchMediaPathExact", mock.Anything, mock.Anything, mock.Anything).
		Return([]database.SearchResult{}, nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			// Use system/path.ext format with file extension to skip title search
			Args: []string{"snes/nonexistent_game.sfc"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrFileNotFound, "should return ErrFileNotFound for missing file")
	mockPlatform.AssertExpectations(t)
}

func TestMediaDBLookupContext_UsesTimeoutWithoutServiceContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := mediaDBLookupContext(&platforms.CmdEnv{})
	defer cancel()

	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(mediaDBLookupTimeout), deadline, 200*time.Millisecond)
}

func TestRandomMediaDBLookupContext_UsesExtendedTimeout(t *testing.T) {
	t.Parallel()

	ctx, cancel := randomMediaDBLookupContext(&platforms.CmdEnv{})
	defer cancel()

	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(randomMediaDBLookupTimeout), deadline, 200*time.Millisecond)
	assert.Greater(t, randomMediaDBLookupTimeout, mediaDBLookupTimeout)
}

func TestMediaDBLookupContext_IgnoresCanceledLauncherContext(t *testing.T) {
	t.Parallel()

	launcherCtx, launcherCancel := context.WithCancel(context.Background())
	launcherCancel()
	serviceCtx, serviceCancel := context.WithCancel(context.Background())
	defer serviceCancel()

	env := platforms.CmdEnv{
		LauncherCtx: launcherCtx,
		ServiceCtx:  serviceCtx,
	}
	ctx, cancel := mediaDBLookupContext(&env)
	defer cancel()

	select {
	case <-ctx.Done():
		t.Fatal("MediaDB lookup context should not use canceled launcher context")
	default:
	}

	serviceCancel()
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("MediaDB lookup context should follow service context")
	}
}

func TestCmdLaunch_ExactFallbackMediaDBLookupUsesServiceContext(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "snes-launcher", SystemID: "snes", Folders: []string{}},
	})
	mockPlatform.On("RootDirs", cfg).Return([]string{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaPathExact", mock.Anything, mock.Anything, "Sonic\\Game").
		Run(func(args mock.Arguments) {
			ctx, ok := args.Get(0).(context.Context)
			require.True(t, ok)
			<-ctx.Done()
		}).
		Return([]database.SearchResult{}, context.DeadlineExceeded)

	serviceCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch",
			Args: []string{"snes/Sonic\\Game"},
		},
		Cfg:        cfg,
		ServiceCtx: serviceCtx,
		Database:   &database.Database{MediaDB: mockMediaDB},
	}

	started := time.Now()
	_, err := cmdLaunch(mockPlatform, env)

	require.Error(t, err)
	assert.Less(t, time.Since(started), 500*time.Millisecond)
	mockPlatform.AssertNotCalled(
		t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	)
	mockMediaDB.AssertExpectations(t)
}

func TestCmdSearch_MediaDBLookupUsesServiceContext(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) {
			ctx, ok := args.Get(0).(context.Context)
			require.True(t, ok)
			<-ctx.Done()
		}).
		Return([]database.SearchResultWithCursor{}, context.DeadlineExceeded)

	serviceCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.search",
			Args: []string{"sonic"},
		},
		Cfg:        cfg,
		ServiceCtx: serviceCtx,
		Database:   &database.Database{MediaDB: mockMediaDB},
	}

	started := time.Now()
	_, err := cmdSearch(mockPlatform, env)

	require.Error(t, err)
	assert.Less(t, time.Since(started), 500*time.Millisecond)
	mockPlatform.AssertNotCalled(
		t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	)
	mockMediaDB.AssertExpectations(t)
}

func TestCmdSearch_AppliesDefaultFromResultSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-alt"
`))

	altLauncher := platforms.Launcher{ID: "genesis-alt", SystemID: "genesis"}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{altLauncher})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return filters.Query == "sonic" && filters.Limit == 1
		}),
	).Return([]database.SearchResultWithCursor{
		{SystemID: "genesis", Path: filepath.Join(launchTestAbsPath("games"), "GENESIS", "Sonic.bin")},
	}, nil)

	romPath := filepath.Join(launchTestAbsPath("games"), "GENESIS", "Sonic.bin")
	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-alt"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.search",
			Args: []string{"sonic"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdSearch(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdSearch_AppliesMediaLauncherOverride(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	overrideLauncher := platforms.Launcher{ID: "genesis-override", SystemID: "genesis"}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{overrideLauncher})

	romPath := filepath.Join(launchTestAbsPath("games"), "GENESIS", "Sonic.bin")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return filters.Query == "sonic" && filters.Limit == 1
		}),
	).Return([]database.SearchResultWithCursor{
		{MediaID: 44, SystemID: "genesis", Path: romPath},
	}, nil).Once()
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(44)).
		Return([]database.MediaProperty{{
			TypeTag: launcherOverridePropertyTypeTag(),
			Text:    "genesis-override",
		}}, nil).Once()

	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-override"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.search",
			Args: []string{"sonic"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdSearch(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestOrderedSystemTiersPreservesFallbackOrder(t *testing.T) {
	t.Parallel()

	primary, err := systemdefs.GetSystem(systemdefs.SystemNeoGeoMVS)
	require.NoError(t, err)

	tiers := orderedSystemTiers([]systemdefs.System{*primary, *primary})
	require.Len(t, tiers, 3)
	require.Len(t, tiers[0], 1)
	assert.Equal(t, systemdefs.SystemNeoGeoMVS, tiers[0][0].ID)
	require.Len(t, tiers[1], 1)
	assert.Equal(t, systemdefs.SystemNeoGeo, tiers[1][0].ID)
	require.Len(t, tiers[2], 1)
	assert.Equal(t, systemdefs.SystemNeoGeoAES, tiers[2][0].ID)
	assert.Nil(t, orderedSystemTiers(nil))
}

func TestRandomGameBySystemTier_TriesFallbackAfterPrimaryMiss(t *testing.T) {
	t.Parallel()

	primary, err := systemdefs.GetSystem(systemdefs.SystemAmigaCD32)
	require.NoError(t, err)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemAmigaCD32
		}),
	).Return(database.SearchResult{}, sql.ErrNoRows).Once()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemAmiga
		}),
	).Return(database.SearchResult{SystemID: systemdefs.SystemAmiga, Path: "fallback.adf"}, nil).Once()

	result, err := randomGameBySystemTier(
		context.Background(), mockMediaDB, &database.MediaQuery{}, orderedSystemTiers([]systemdefs.System{*primary}),
	)

	require.NoError(t, err)
	assert.Equal(t, systemdefs.SystemAmiga, result.SystemID)
	mockMediaDB.AssertExpectations(t)
}

func TestRandomGameBySystemTierStopsOnDatabaseError(t *testing.T) {
	t.Parallel()

	primary, err := systemdefs.GetSystem(systemdefs.SystemAmigaCD32)
	require.NoError(t, err)

	dbErr := errors.New("database unavailable")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemAmigaCD32
		}),
	).Return(database.SearchResult{}, dbErr).Once()

	_, err = randomGameBySystemTier(
		context.Background(), mockMediaDB, &database.MediaQuery{}, orderedSystemTiers([]systemdefs.System{*primary}),
	)

	require.ErrorIs(t, err, dbErr)
	mockMediaDB.AssertNumberOfCalls(t, "RandomGameWithQuery", 1)
	mockMediaDB.AssertExpectations(t)
}

func TestSearchMediaBySystemTier_DoesNotCombineFallback(t *testing.T) {
	t.Parallel()

	primary, err := systemdefs.GetSystem(systemdefs.SystemAmigaCD32)
	require.NoError(t, err)

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemAmigaCD32
		}),
	).Return([]database.SearchResultWithCursor{}, nil).Once()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemAmiga
		}),
	).Return([]database.SearchResultWithCursor{{SystemID: systemdefs.SystemAmiga, Path: "fallback.adf"}}, nil).Once()

	results, err := searchMediaBySystemTier(
		context.Background(), mockMediaDB, &database.SearchFilters{Query: "fallback"},
		orderedSystemTiers([]systemdefs.System{*primary}),
	)

	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, systemdefs.SystemAmiga, results[0].SystemID)
	assert.Equal(t, "fallback.adf", results[0].Path)
	mockMediaDB.AssertExpectations(t)
}

func TestSearchMediaBySystemTierReturnsDatabaseError(t *testing.T) {
	t.Parallel()

	primary, err := systemdefs.GetSystem(systemdefs.SystemAmigaCD32)
	require.NoError(t, err)

	dbErr := errors.New("database unavailable")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemAmigaCD32
		}),
	).Return(nil, dbErr).Once()

	_, err = searchMediaBySystemTier(
		context.Background(), mockMediaDB, &database.SearchFilters{Query: "game"},
		orderedSystemTiers([]systemdefs.System{*primary}),
	)

	require.ErrorIs(t, err, dbErr)
	mockMediaDB.AssertNumberOfCalls(t, "SearchMediaWithFilters", 1)
	mockMediaDB.AssertExpectations(t)
}

func TestLaunchRandomGameWithRetry_StopContracts(t *testing.T) {
	t.Parallel()

	terminalErr := errors.New("terminal launch failure")
	selectionErr := errors.New("reselection failure")
	tests := []struct {
		launchErr      error
		selectErr      error
		wantErr        error
		name           string
		wantLaunches   int
		wantSelections int
	}{
		{
			name:         "terminal launch error",
			launchErr:    terminalErr,
			wantErr:      terminalErr,
			wantLaunches: 1,
		},
		{
			name:           "reselection error",
			launchErr:      pathhelpers.ErrNoLauncher,
			selectErr:      selectionErr,
			wantErr:        selectionErr,
			wantLaunches:   1,
			wantSelections: 1,
		},
		{
			name:           "retry limit",
			launchErr:      pathhelpers.ErrNoLauncher,
			wantErr:        pathhelpers.ErrNoLauncher,
			wantLaunches:   randomLaunchSelectionAttempts,
			wantSelections: randomLaunchSelectionAttempts - 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			launches := 0
			selections := 0
			_, err := launchRandomGameWithRetry(
				database.SearchResult{Path: filepath.Join("games", "first.rom")},
				func() (database.SearchResult, error) {
					selections++
					if tt.selectErr != nil {
						return database.SearchResult{}, tt.selectErr
					}
					return database.SearchResult{Path: filepath.Join("games", "next.rom")}, nil
				},
				func(database.SearchResult) error {
					launches++
					return tt.launchErr
				},
			)

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantLaunches, launches)
			assert.Equal(t, tt.wantSelections, selections)
		})
	}
}

func TestCmdRandomSystemWildcardUsesOrderedFallback(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	amigaLauncher := platforms.Launcher{
		ID: systemdefs.SystemAmiga, SystemID: systemdefs.SystemAmiga, Extensions: []string{".adf"},
	}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{amigaLauncher})

	romPath := filepath.Join(launchTestAbsPath("games"), "Amiga", "Fallback.adf")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemAmigaCD32 &&
				query.PathGlob == ""
		}),
	).Return(database.SearchResult{}, sql.ErrNoRows).Once()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemAmiga &&
				query.PathGlob == ""
		}),
	).Return(database.SearchResult{SystemID: systemdefs.SystemAmiga, Path: romPath}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	result, err := cmdRandom(mockPlatform, platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.random", Args: []string{systemdefs.SystemAmigaCD32 + "/*"}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdSearchUsesOrderedFallback(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	amigaLauncher := platforms.Launcher{
		ID: systemdefs.SystemAmiga, SystemID: systemdefs.SystemAmiga, Extensions: []string{".adf"},
	}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{amigaLauncher})

	romPath := filepath.Join(launchTestAbsPath("games"), "Amiga", "Fallback.adf")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemAmigaCD32 &&
				filters.Query == "fallback"
		}),
	).Return([]database.SearchResultWithCursor{}, nil).Once()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemAmiga &&
				filters.Query == "fallback"
		}),
	).Return([]database.SearchResultWithCursor{{SystemID: systemdefs.SystemAmiga, Path: romPath}}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	result, err := cmdSearch(mockPlatform, platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.search", Args: []string{systemdefs.SystemAmigaCD32 + "/fallback"}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// A backslash separates the system from the query on Windows, as it does for
// launch. Elsewhere it is part of the query.
func TestCmdRandom_BackslashSystemSeparatorOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a backslash only separates the system on Windows")
	}
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	romPath := filepath.Join(launchTestAbsPath("games"), "SNES", "Mario.sfc")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything,
		mock.MatchedBy(func(query *database.MediaQuery) bool {
			return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemSNES &&
				query.PathGlob == "mario*"
		}),
	).Return(database.SearchResult{SystemID: systemdefs.SystemSNES, Path: romPath}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	result, err := cmdRandom(mockPlatform, platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.random", Args: []string{systemdefs.SystemSNES + `\mario*`}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdSearch_BackslashSystemSeparator(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	romPath := filepath.Join(launchTestAbsPath("games"), "SNES", "Mario.sfc")
	onWindows := runtime.GOOS == "windows"
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaWithFilters", mock.Anything,
		mock.MatchedBy(func(filters *database.SearchFilters) bool {
			if onWindows {
				return len(filters.Systems) == 1 && filters.Systems[0].ID == systemdefs.SystemSNES &&
					filters.Query == "mario"
			}
			// Elsewhere the backslash is part of an all-systems query.
			return len(filters.Systems) > 1 && filters.Query == `snes\mario`
		}),
	).Return([]database.SearchResultWithCursor{{SystemID: systemdefs.SystemSNES, Path: romPath}}, nil).Once()
	mockPlatform.On("LaunchMedia", cfg, romPath,
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	result, err := cmdSearch(mockPlatform, platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.search", Args: []string{`SNES\mario`}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_RejectsEntirelyInvalidSystemList(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockMediaDB := helpers.NewMockMediaDBI()
	env := platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.random", Args: []string{"all**"}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	assert.Equal(t, platforms.CmdResult{}, result)
	require.ErrorIs(t, err, systemdefs.ErrUnknownSystem)
	assert.Contains(t, err.Error(), "all**")
	mockMediaDB.AssertNotCalled(t, "RandomGameWithQuery", mock.Anything, mock.Anything)
	mockPlatform.AssertNotCalled(t, "LaunchMedia", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything)
}

func TestCmdRandom_MixedSystemListKeepsValidSystems(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockMediaDB := helpers.NewMockMediaDBI()
	searchErr := errors.New("stop after query verification")
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.MatchedBy(func(query *database.MediaQuery) bool {
		return len(query.Systems) == 1 && query.Systems[0] == systemdefs.SystemNES
	})).Return(database.SearchResult{}, searchErr).Once()
	env := platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch.random", Args: []string{"bad-system", systemdefs.SystemNES}},
		Cfg: cfg, Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdRandom(mockPlatform, env)

	require.ErrorIs(t, err, searchErr)
	mockMediaDB.AssertExpectations(t)
}

func TestCmdRandom_MediaDBLookupUsesServiceContext(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) {
			ctx, ok := args.Get(0).(context.Context)
			require.True(t, ok)
			<-ctx.Done()
		}).
		Return(database.SearchResult{}, context.DeadlineExceeded)

	serviceCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{"all"},
		},
		Cfg:        cfg,
		ServiceCtx: serviceCtx,
		Database:   &database.Database{MediaDB: mockMediaDB},
	}

	started := time.Now()
	_, err := cmdRandom(mockPlatform, env)

	require.Error(t, err)
	assert.Less(t, time.Since(started), 500*time.Millisecond)
	mockPlatform.AssertNotCalled(
		t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	)
	mockMediaDB.AssertExpectations(t)
}

func TestCmdRandom_AppliesDefaultFromResultSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "genesis-alt"
`))

	altLauncher := platforms.Launcher{ID: "genesis-alt", SystemID: "genesis"}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{altLauncher})

	romPath := filepath.Join(launchTestAbsPath("games"), "GENESIS", "Sonic.bin")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{SystemID: "genesis", Path: romPath}, nil)

	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-alt"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{"all"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AppliesMediaLauncherOverride(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	overrideLauncher := platforms.Launcher{ID: "genesis-override", SystemID: "genesis"}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{overrideLauncher})

	romPath := filepath.Join(launchTestAbsPath("games"), "GENESIS", "Sonic.bin")
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{MediaID: 55, SystemID: "genesis", Path: romPath}, nil).Once()
	mockMediaDB.On("GetMediaPropertyMetadata", mock.Anything, int64(55)).
		Return([]database.MediaProperty{{
			TypeTag: launcherOverridePropertyTypeTag(),
			Text:    "genesis-override",
		}}, nil).Once()

	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "genesis-override"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{"all"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AbsolutePathDBBackedGroupDefaultWithinResultSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "RA"
`))

	launchers := []platforms.Launcher{
		{ID: "RA-NES", SystemID: "nes", Groups: []string{"RA"}},
		{ID: "genesis-explicit", SystemID: "genesis"},
		{ID: "RA-Genesis", SystemID: "genesis", Groups: []string{"RA"}},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)

	queryPath := filepath.Join(launchTestAbsPath("games"), "GENESIS")
	romPath := filepath.Join(queryPath, "Sonic.bin")
	wantPathPrefix := filepath.ToSlash(queryPath)
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery",
		mock.Anything,
		mock.MatchedBy(func(q *database.MediaQuery) bool {
			return q.PathPrefix == wantPathPrefix
		}),
	).Return(database.SearchResult{SystemID: "genesis", Path: romPath}, nil)

	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "RA-Genesis"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{queryPath},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AbsolutePathRetriesUnlaunchableMedia(t *testing.T) {
	t.Parallel()

	queryPath := filepath.Join(launchTestAbsPath("games"), "SNES")
	metadataPath := filepath.Join(queryPath, "gamelist.xml")
	gamePath := filepath.Join(queryPath, "Super Mario World.sfc")

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{SystemID: systemdefs.SystemSNES, Path: metadataPath}, nil).Once()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{SystemID: systemdefs.SystemSNES, Path: gamePath}, nil).Once()

	mockPlatform.On(
		"LaunchMedia", cfg, metadataPath, (*platforms.Launcher)(nil),
		mock.Anything, (*platforms.LaunchOptions)(nil),
	).Return(pathhelpers.ErrNoLauncher).Once()
	mockPlatform.On(
		"LaunchMedia", cfg, gamePath, (*platforms.Launcher)(nil),
		mock.Anything, (*platforms.LaunchOptions)(nil),
	).Return(nil).Once()

	result, err := cmdRandom(mockPlatform, platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{queryPath},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AbsolutePathFilesystemFallbackAppliesInferredGroupDefault(t *testing.T) {
	t.Parallel()

	rootDir := t.TempDir()
	dir := filepath.Join(rootDir, "GENESIS")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	romPath := filepath.Join(dir, "Sonic.bin")
	require.NoError(t, os.WriteFile(romPath, []byte("x"), 0o600))
	wantPathPrefix := filepath.ToSlash(dir)

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`
[[systems.default]]
system = "genesis"
launcher = "RA"
`))

	launchers := []platforms.Launcher{
		{ID: "genesis-base", SystemID: "genesis", Folders: []string{"GENESIS"}, Extensions: []string{".bin"}},
		{ID: "RA-NES", SystemID: "nes", Groups: []string{"RA"}},
		{ID: "genesis-explicit", SystemID: "genesis"},
		{ID: "RA-Genesis", SystemID: "genesis", Groups: []string{"RA"}},
	}
	mockPlatform.On("Launchers", cfg).Return(launchers)
	mockPlatform.On("RootDirs", cfg).Return([]string{rootDir})
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: rootDir}).Maybe()

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery",
		mock.Anything,
		mock.MatchedBy(func(q *database.MediaQuery) bool {
			return q.PathPrefix == wantPathPrefix
		}),
	).Return(database.SearchResult{}, sql.ErrNoRows)

	mockPlatform.On("LaunchMedia", cfg, romPath,
		mock.MatchedBy(func(l *platforms.Launcher) bool {
			return l != nil && l.ID == "RA-Genesis"
		}),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{dir},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_QueryContainingVirtualMarkerUsesLegacySystemSearch(t *testing.T) {
	t.Parallel()

	const query = "NES/title://cutscene"
	mediaPath := filepath.Join(launchTestAbsPath("games"), "NES", "Title Cutscene.nes")
	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.MatchedBy(func(mediaQuery *database.MediaQuery) bool {
		return mediaQuery.PathPrefix == "" &&
			mediaQuery.PathGlob == "title://cutscene" &&
			len(mediaQuery.Systems) == 1 &&
			mediaQuery.Systems[0] == systemdefs.SystemNES
	})).Return(database.SearchResult{
		Path:     mediaPath,
		SystemID: systemdefs.SystemNES,
	}, nil)
	mockPlatform.On(
		"LaunchMedia", cfg, mediaPath, (*platforms.Launcher)(nil),
		mock.Anything, (*platforms.LaunchOptions)(nil),
	).Return(nil)

	result, err := cmdRandom(mockPlatform, platforms.CmdEnv{
		Cmd:      zapscript.Command{Name: "launch.random", Args: []string{query}},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	})

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_VirtualPathUsesRecursivePrefixWithTags(t *testing.T) {
	t.Parallel()

	const virtualRoot = "steam://"
	const mediaPath = "steam://123/favorite"
	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.MatchedBy(func(query *database.MediaQuery) bool {
		return query.PathPrefix == virtualRoot &&
			len(query.Tags) == 1 &&
			query.Tags[0].Type == "user" &&
			query.Tags[0].Value == "favorite"
	})).Return(database.SearchResult{Path: mediaPath, SystemID: "Steam"}, nil)
	mockPlatform.On(
		"LaunchMedia", cfg, mediaPath, (*platforms.Launcher)(nil),
		mock.Anything, (*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{virtualRoot},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{
				string(zapscript.KeyTags): "user:favorite",
			}),
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// TestCmdRandom_DoubleSlashPathCleaned verifies that a double-slash prefix
// (e.g. from **launch.random://path) is normalized before querying the DB.
// On Windows, //media/fat is a UNC path and filepath.Clean preserves the double
// slash, so the collapse to single slash is POSIX-only behavior.
func TestCmdRandom_DoubleSlashPathCleaned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("//media/fat is a UNC path on Windows; double-slash collapse is POSIX-only filepath.Clean behavior")
	}
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	// Expect the cleaned path (single slash) in the PathPrefix
	mockMediaDB.On("RandomGameWithQuery",
		mock.Anything,
		mock.MatchedBy(func(q *database.MediaQuery) bool {
			return q.PathPrefix == "/media/fat/_#Insert-Coin/_#Essentials"
		}),
	).Return(database.SearchResult{
		Path:     "/media/fat/_#Insert-Coin/_#Essentials/game.zip",
		SystemID: "arcade",
	}, nil)

	mockPlatform.On("LaunchMedia", cfg,
		"/media/fat/_#Insert-Coin/_#Essentials/game.zip",
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			// Double slash — as parsed from **launch.random://media/fat/...
			Args: []string{"//media/fat/_#Insert-Coin/_#Essentials"},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
}

// TestCmdRandom_UNCPathPrefixPreserved is a regression test against PR #921's approach.
// On Windows, a UNC path such as \\server\share\games must be passed to the DB as
// //server/share/games (via filepath.ToSlash(filepath.Clean(...))), matching how the
// media scanner stores those paths. Collapsing the leading // to / would make the prefix
// never match any stored media and silently return no results.
func TestCmdRandom_UNCPathPrefixPreserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("UNC path handling is Windows-only")
	}
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	// The scanner stores UNC paths as //server/share/... (via filepath.ToSlash).
	// The DB prefix must preserve the leading // to match.
	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery",
		mock.Anything,
		mock.MatchedBy(func(q *database.MediaQuery) bool {
			return q.PathPrefix == "//server/share/games"
		}),
	).Return(database.SearchResult{
		Path:     "//server/share/games/game.zip",
		SystemID: "genesis",
	}, nil)

	mockPlatform.On("LaunchMedia", cfg,
		"//server/share/games/game.zip",
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{`\\server\share\games`},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

// TestCmdRandom_AbsolutePathFallbackToFilesystem is a regression test for #576.
// When an absolute path has no entries in the media database, launch.random
// should fall back to picking a random file directly from disk.
func TestCmdRandom_AbsolutePathFallbackToFilesystem(t *testing.T) {
	t.Parallel()

	// Create temp dir with some files and a subdirectory
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "game1.vhd"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "game2.vhd"), []byte("x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "subdir"), 0o750))
	wantPathPrefix := filepath.ToSlash(dir)

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	// Database has no entries for this path
	mockMediaDB.On("RandomGameWithQuery",
		mock.Anything,
		mock.MatchedBy(func(q *database.MediaQuery) bool {
			return q.PathPrefix == wantPathPrefix
		}),
	).Return(database.SearchResult{}, sql.ErrNoRows)

	// Accept launch of either file (but not the subdirectory)
	mockPlatform.On("LaunchMedia", cfg,
		mock.MatchedBy(func(path string) bool {
			return path == filepath.Join(dir, "game1.vhd") ||
				path == filepath.Join(dir, "game2.vhd")
		}),
		(*platforms.Launcher)(nil),
		mock.Anything,
		(*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{dir},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandom(mockPlatform, env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AbsolutePathTimeoutFallsBackToFilesystem(t *testing.T) {
	t.Parallel()

	fs := helpers.NewMemoryFS()
	dir := launchTestAbsPath("games")
	require.NoError(t, fs.Fs.MkdirAll(dir, 0o750))
	romPath := filepath.Join(dir, "game.mra")
	require.NoError(t, afero.WriteFile(fs.Fs, romPath, []byte("x"), 0o600))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{}, context.DeadlineExceeded)
	mockPlatform.On(
		"LaunchMedia", cfg, romPath, (*platforms.Launcher)(nil),
		mock.Anything, (*platforms.LaunchOptions)(nil),
	).Return(nil)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{dir},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	result, err := cmdRandomWithFS(fs.Fs, mockPlatform, &env)

	require.NoError(t, err)
	assert.True(t, result.MediaChanged)
	mockMediaDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestCmdRandom_AbsolutePathDatabaseMissWithTagsDoesNotFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		searchErr error
		name      string
	}{
		{name: "no rows", searchErr: sql.ErrNoRows},
		{name: "timeout", searchErr: context.DeadlineExceeded},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

			mockMediaDB := helpers.NewMockMediaDBI()
			mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
				Return(database.SearchResult{}, tt.searchErr)
			env := platforms.CmdEnv{
				Cmd: zapscript.Command{
					Name: "launch.random",
					Args: []string{launchTestAbsPath("games")},
					AdvArgs: zapscript.NewAdvArgs(map[string]string{
						string(zapscript.KeyTags): "genre:shmup",
					}),
				},
				Cfg:      cfg,
				Database: &database.Database{MediaDB: mockMediaDB},
			}

			_, err := cmdRandom(mockPlatform, env)

			require.ErrorIs(t, err, tt.searchErr)
			mockPlatform.AssertNotCalled(t, "LaunchMedia", mock.Anything, mock.Anything,
				mock.Anything, mock.Anything, mock.Anything)
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestCmdRandom_AbsolutePathFallback_NonExistentPath(t *testing.T) {
	t.Parallel()

	// Use a subdirectory of TempDir so the path is absolute on all platforms
	nonexistent := filepath.Join(t.TempDir(), "nonexistent")

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{}, sql.ErrNoRows)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{nonexistent},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdRandom(mockPlatform, env)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read path")
}

func TestCmdRandom_AbsolutePathFallback_OnlySubdirectories(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "subdir1"), 0o750))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "subdir2"), 0o750))

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{}, sql.ErrNoRows)

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{dir},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdRandom(mockPlatform, env)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no files found in")
}

func TestCmdRandom_AbsolutePathDBError_NoFallback(t *testing.T) {
	t.Parallel()

	// Use TempDir so the path is absolute on all platforms (including Windows)
	dir := t.TempDir()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
		Return(database.SearchResult{}, errors.New("connection lost"))

	env := platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.random",
			Args: []string{dir},
		},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdRandom(mockPlatform, env)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection lost")
}

// An absolute path is checked before anything is launched. A launcher handed a
// missing file stops what is running, loads its core, and reports success with
// nothing playing; the check turns that into file not found instead. A path
// inside a zip or virtual list is checked by the archive, as a relative one is.
func TestCmdLaunch_AbsolutePathMustExist(t *testing.T) {
	t.Parallel()

	root := launchTestAbsPath("games", "NES")
	zipPath := filepath.Join(root, "@NES - EverDrive.zip")
	listPath := filepath.Join(root, "favourites.txt")
	realGame := filepath.Join(root, "Lode Runner (USA).nes")

	tests := []struct {
		wantErr    error
		name       string
		path       string
		launched   string
		wantLaunch bool
	}{
		{name: "existing file", path: realGame, launched: realGame, wantLaunch: true},
		{name: "missing file", path: filepath.Join(root, "does-not-exist.nes"), wantErr: ErrFileNotFound},
		{
			name: "entry inside an existing zip", wantLaunch: true,
			path:     filepath.Join(zipPath, "1 US - G-Q", "Lode Runner (USA).nes"),
			launched: filepath.Join(zipPath, "1 US - G-Q", "Lode Runner (USA).nes"),
		},
		{
			name:    "entry inside a missing zip",
			path:    filepath.Join(root, "@Gone.zip", "Lode Runner (USA).nes"),
			wantErr: ErrFileNotFound,
		},
		{
			name: "entry in an existing virtual list", wantLaunch: true,
			path:     filepath.Join(listPath, "Lode Runner (USA).nes"),
			launched: filepath.Join(listPath, "Lode Runner (USA).nes"),
		},
		{
			// A wrong-case path finds its file, the way a relative lookup does,
			// so a card written on a case-insensitive filesystem still launches.
			name: "wrong case resolves to the file", wantLaunch: true,
			path:     filepath.Join(root, "lode runner (usa).NES"),
			launched: realGame,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			require.NoError(t, afero.WriteFile(fs, realGame, []byte("rom"), 0o600))
			require.NoError(t, afero.WriteFile(fs, zipPath, []byte("zip"), 0o600))
			require.NoError(t, afero.WriteFile(fs, listPath, []byte("list"), 0o600))

			cfg := &config.Instance{}
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{}).Maybe()
			mockPlatform.On("RootDirs", cfg).Return([]string{}).Maybe()
			if tt.wantLaunch {
				mockPlatform.On("LaunchMedia", cfg, tt.launched,
					(*platforms.Launcher)(nil), (*database.Database)(nil), mock.Anything).Return(nil).Once()
			}

			result, err := cmdLaunchWithFS(fs, mockPlatform, platforms.CmdEnv{
				Cmd: zapscript.Command{Name: "launch", Args: []string{tt.path}},
				Cfg: cfg,
			})

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.False(t, result.MediaChanged)
				mockPlatform.AssertNotCalled(t, "LaunchMedia",
					mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
				return
			}
			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			mockPlatform.AssertExpectations(t)
		})
	}
}

// explicitOnlySystemsQueried reports which ExplicitOnly systems a launch asked
// the media database about, and whether an ordinary system was asked for too.
func explicitOnlySystemsQueried(systemIDs []string) (explicitOnly []string, ordinary bool) {
	for _, id := range systemIDs {
		switch id {
		case systemdefs.SystemScript, systemdefs.SystemApplication:
			explicitOnly = append(explicitOnly, id)
		case systemdefs.SystemNES:
			ordinary = true
		}
	}
	return explicitOnly, ordinary
}

func TestAllSystemsLaunchesSkipExplicitOnlySystems(t *testing.T) {
	t.Parallel()

	tests := []struct {
		run   func(platforms.Platform, platforms.CmdEnv) (platforms.CmdResult, error)
		name  string
		cmd   string
		query string
	}{
		{name: "random all", run: cmdRandom, cmd: "launch.random", query: "all"},
		{name: "random all with query", run: cmdRandom, cmd: "launch.random", query: "all/update*"},
		{name: "unscoped search", run: cmdSearch, cmd: "launch.search", query: "update"},
		{name: "search all", run: cmdSearch, cmd: "launch.search", query: "all/update*"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var queried [][]string
			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
			mockMediaDB := helpers.NewMockMediaDBI()
			mockMediaDB.On("RandomGameWithQuery", mock.Anything, mock.Anything).
				Run(func(args mock.Arguments) {
					query, ok := args.Get(1).(*database.MediaQuery)
					require.True(t, ok)
					queried = append(queried, query.Systems)
				}).
				Return(database.SearchResult{}, sql.ErrNoRows).Maybe()
			mockMediaDB.On("SearchMediaWithFilters", mock.Anything, mock.Anything).
				Run(func(args mock.Arguments) {
					filters, ok := args.Get(1).(*database.SearchFilters)
					require.True(t, ok)
					ids := make([]string, len(filters.Systems))
					for i := range filters.Systems {
						ids[i] = filters.Systems[i].ID
					}
					queried = append(queried, ids)
				}).
				Return([]database.SearchResultWithCursor{}, nil).Maybe()

			_, err := tt.run(mockPlatform, platforms.CmdEnv{
				Cmd:      zapscript.Command{Name: tt.cmd, Args: []string{tt.query}},
				Cfg:      cfg,
				Database: &database.Database{MediaDB: mockMediaDB},
			})

			require.Error(t, err, "nothing matches, so nothing launches")
			require.NotEmpty(t, queried)
			for _, systemIDs := range queried {
				explicitOnly, ordinary := explicitOnlySystemsQueried(systemIDs)
				assert.Empty(t, explicitOnly)
				assert.True(t, ordinary)
			}
			mockPlatform.AssertNotCalled(
				t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
			)
		})
	}
}

func TestNamedExplicitOnlySystemIsStillLaunchable(t *testing.T) {
	t.Parallel()

	for _, systemID := range []string{systemdefs.SystemScript, systemdefs.SystemApplication} {
		t.Run(systemID, func(t *testing.T) {
			t.Parallel()

			const mediaPath = "/media/fat/Scripts/update_all.sh"
			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
			mockMediaDB := helpers.NewMockMediaDBI()
			mockMediaDB.On("RandomGameWithQuery", mock.Anything,
				mock.MatchedBy(func(query *database.MediaQuery) bool {
					return len(query.Systems) == 1 && query.Systems[0] == systemID
				}),
			).Return(database.SearchResult{Path: mediaPath, SystemID: systemID}, nil)
			mockPlatform.On(
				"LaunchMedia", cfg, mediaPath, (*platforms.Launcher)(nil),
				mock.Anything, (*platforms.LaunchOptions)(nil),
			).Return(nil)

			result, err := cmdRandom(mockPlatform, platforms.CmdEnv{
				Cmd:      zapscript.Command{Name: "launch.random", Args: []string{systemID}},
				Cfg:      cfg,
				Database: &database.Database{MediaDB: mockMediaDB},
			})

			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

// TestCmdLaunch_UnrecognisedTextIsInvalidLaunchFormat verifies launch text
// that is no path, URI, title or <system>/<path> value is reported as invalid
// arguments, an expected condition, rather than an unclassified failure.
func TestCmdLaunch_UnrecognisedTextIsInvalidLaunchFormat(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"sfiii2n", "1944", "https%3A%2F%2Fexample.com%2Fgame"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
			mockPlatform.On("RootDirs", cfg).Return([]string{})

			env := platforms.CmdEnv{
				Cmd:      zapscript.Command{Name: "launch", Args: []string{text}},
				Cfg:      cfg,
				Database: &database.Database{MediaDB: helpers.NewMockMediaDBI()},
			}

			_, err := cmdLaunch(mockPlatform, env)

			require.ErrorIs(t, err, ErrInvalidLaunchFormat)
			require.ErrorIs(t, err, ErrInvalidArguments)
			assert.Equal(t, "invalid launch format: "+text, err.Error())
			assert.True(t, IsExpectedRunError(err))
			mockPlatform.AssertNotCalled(
				t, "LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
			)
		})
	}
}

// TestCmdLaunch_NoExactPathResultIsNoMatch verifies an exact-path lookup with
// no result reports the no-match condition.
func TestCmdLaunch_NoExactPathResultIsNoMatch(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{
		{ID: "snes-launcher", SystemID: "snes", Folders: []string{}},
	})
	mockPlatform.On("RootDirs", cfg).Return([]string{})

	mockMediaDB := helpers.NewMockMediaDBI()
	mockMediaDB.On("SearchMediaPathExact", mock.Anything, mock.Anything, "Sonic\\Game").
		Return([]database.SearchResult{}, nil)

	env := platforms.CmdEnv{
		Cmd:      zapscript.Command{Name: "launch", Args: []string{"snes/Sonic\\Game"}},
		Cfg:      cfg,
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := cmdLaunch(mockPlatform, env)

	require.ErrorIs(t, err, titles.ErrNoMatch)
	assert.Contains(t, err.Error(), "no results found for: Sonic\\Game")
	mockMediaDB.AssertExpectations(t)
}

// TestCmdSearch_NoResultIsNoMatch verifies a search with no result, across
// all systems or within one, reports the no-match condition.
func TestCmdSearch_NoResultIsNoMatch(t *testing.T) {
	t.Parallel()

	for _, query := range []string{"sonic", "snes/sonic"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()

			mockPlatform := mocks.NewMockPlatform()
			cfg := &config.Instance{}
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{})
			mockMediaDB := helpers.NewMockMediaDBI()
			mockMediaDB.On("SearchMediaWithFilters", mock.Anything, mock.Anything).
				Return([]database.SearchResultWithCursor{}, nil)

			env := platforms.CmdEnv{
				Cmd:      zapscript.Command{Name: "launch.search", Args: []string{query}},
				Cfg:      cfg,
				Database: &database.Database{MediaDB: mockMediaDB},
			}

			_, err := cmdSearch(mockPlatform, env)

			require.ErrorIs(t, err, titles.ErrNoMatch)
			assert.Contains(t, err.Error(), "no results found for: sonic")
		})
	}
}

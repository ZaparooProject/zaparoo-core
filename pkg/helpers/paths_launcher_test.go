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

package helpers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// testLauncherCacheMutex protects GlobalLauncherCache modifications in tests
var testLauncherCacheMutex syncutil.Mutex

func TestGuessLauncherForPath(t *testing.T) {
	t.Parallel()

	launchers := []platforms.Launcher{
		{ID: "GameboyColor", SystemID: systemdefs.SystemGameboyColor, Extensions: []string{".gbc"}},
		{ID: "SNES", SystemID: systemdefs.SystemSNES, Extensions: []string{".sfc"}},
		{ID: "PSX", SystemID: systemdefs.SystemPSX, Extensions: []string{".bin"}},
		{ID: "MegaCD", SystemID: systemdefs.SystemMegaCD, Extensions: []string{".bin"}},
		{ID: "PCSX2", SystemID: systemdefs.SystemPS2, Extensions: []string{".iso"}},
		{ID: "Play", SystemID: systemdefs.SystemPS2, Extensions: []string{".iso"}},
	}
	root := string(filepath.Separator)

	tests := []struct {
		name       string
		path       string
		wantSystem string
		want       bool
	}{
		{
			name:       "folder and extension agree",
			path:       filepath.Join(root, "media", "fat", "hacks", "GBC", "Game.gbc"),
			wantSystem: systemdefs.SystemGameboyColor,
			want:       true,
		},
		{
			name:       "unique extension without alias",
			path:       filepath.Join(root, "media", "fat", "hacks", "Game.gbc"),
			wantSystem: systemdefs.SystemGameboyColor,
			want:       true,
		},
		{
			name:       "folder disambiguates shared extension",
			path:       filepath.Join(root, "media", "fat", "hacks", "PSX", "Game.bin"),
			wantSystem: systemdefs.SystemPSX,
			want:       true,
		},
		{
			name: "shared extension without alias is ambiguous",
			path: filepath.Join(root, "media", "fat", "hacks", "Game.bin"),
			want: false,
		},
		{
			name: "duplicate launchers for one system are ambiguous",
			path: filepath.Join(root, "media", "fat", "hacks", "Game.iso"),
			want: false,
		},
		{
			name: "folder alias does not resolve duplicate launchers",
			path: filepath.Join(root, "media", "fat", "hacks", "PS2", "Game.iso"),
			want: false,
		},
		{
			name: "conflicting folder and extension",
			path: filepath.Join(root, "media", "fat", "hacks", "SNES", "Game.gbc"),
			want: false,
		},
		{
			name: "unsupported extension",
			path: filepath.Join(root, "media", "fat", "hacks", "GBC", "notes.txt"),
			want: false,
		},
		{
			name: "missing extension",
			path: filepath.Join(root, "media", "fat", "hacks", "GBC", "README"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			launcher, ok := guessLauncherFromCandidates(tt.path, launchers)
			assert.Equal(t, tt.want, ok)
			if tt.want {
				assert.Equal(t, tt.wantSystem, launcher.SystemID)
			}
		})
	}
}

func TestGuessSystemForPath(t *testing.T) {
	t.Parallel()

	launchers := []platforms.Launcher{
		{ID: "GameboyColor", SystemID: systemdefs.SystemGameboyColor, Extensions: []string{".gbc"}},
		{ID: "SNES", SystemID: systemdefs.SystemSNES, Extensions: []string{".sfc"}},
		{ID: "PSX", SystemID: systemdefs.SystemPSX, Extensions: []string{".bin"}},
		{ID: "MegaCD", SystemID: systemdefs.SystemMegaCD, Extensions: []string{".bin"}},
		{ID: "PCSX2", SystemID: systemdefs.SystemPS2, Extensions: []string{".iso"}},
		{ID: "Play", SystemID: systemdefs.SystemPS2, Extensions: []string{".iso"}},
	}
	drive := filepath.Join(string(filepath.Separator), "run", "media", "user", "STICK")

	tests := []struct {
		name       string
		path       string
		wantSystem string
	}{
		{
			name: "folder and extension agree", path: filepath.Join(drive, "GBC", "Game.gbc"),
			wantSystem: systemdefs.SystemGameboyColor,
		},
		{
			name: "unique extension at the top level", path: filepath.Join(drive, "Game.gbc"),
			wantSystem: systemdefs.SystemGameboyColor,
		},
		{
			name: "folder disambiguates shared extension", path: filepath.Join(drive, "PSX", "Game.bin"),
			wantSystem: systemdefs.SystemPSX,
		},
		{
			name: "several launchers for one system", path: filepath.Join(drive, "Game.iso"),
			wantSystem: systemdefs.SystemPS2,
		},
		{
			name: "folder alias with several launchers", path: filepath.Join(drive, "PS2", "Game.iso"),
			wantSystem: systemdefs.SystemPS2,
		},
		{name: "shared extension without a folder", path: filepath.Join(drive, "Game.bin")},
		{name: "folder naming another system", path: filepath.Join(drive, "SNES", "Game.gbc")},
		{name: "unsupported extension", path: filepath.Join(drive, "GBC", "notes.txt")},
		{name: "missing extension", path: filepath.Join(drive, "GBC", "README")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			systemID, ok := GuessSystemForPath(tt.path, launchers)
			assert.Equal(t, tt.wantSystem != "", ok)
			assert.Equal(t, tt.wantSystem, systemID)
		})
	}
}

func TestPathIsLauncher_AbsoluteFolderNoRootDirs(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "game.iso")

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	// Empty root dirs — the absolute folder path in the launcher should still work
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	cfg := &config.Instance{}

	launcher := platforms.Launcher{
		ID:         "CustomPS2",
		SystemID:   "PS2",
		Folders:    []string{tmpDir},
		Extensions: []string{".iso", ".bin", ".chd"},
	}

	assert.True(t, PathIsLauncher(cfg, mockPlatform, &launcher, testFile),
		"file in absolute folder path should match even with empty RootDirs")
}

func TestPathIsLauncher_AbsoluteFolderWithExtensionMatch(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	cfg := &config.Instance{}

	launcher := platforms.Launcher{
		ID:         "CustomPS2",
		SystemID:   "PS2",
		Folders:    []string{tmpDir},
		Extensions: []string{".iso", ".bin", ".chd"},
	}

	tests := []struct {
		name    string
		path    string
		matches bool
	}{
		{
			name:    "matching extension .iso",
			path:    filepath.Join(tmpDir, "game.iso"),
			matches: true,
		},
		{
			name:    "matching extension .chd",
			path:    filepath.Join(tmpDir, "game.chd"),
			matches: true,
		},
		{
			name:    "matching extension .bin",
			path:    filepath.Join(tmpDir, "game.bin"),
			matches: true,
		},
		{
			name:    "non-matching extension",
			path:    filepath.Join(tmpDir, "game.txt"),
			matches: false,
		},
		{
			name:    "file outside folder",
			path:    filepath.Join(t.TempDir(), "game.iso"),
			matches: false,
		},
		{
			name:    "subdirectory file matches",
			path:    filepath.Join(tmpDir, "subdir", "game.iso"),
			matches: true,
		},
		{
			name:    "case insensitive extension",
			path:    filepath.Join(tmpDir, "game.ISO"),
			matches: true,
		},
		{
			name:    "dot file is ignored",
			path:    filepath.Join(tmpDir, ".hidden.iso"),
			matches: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := PathIsLauncher(cfg, mockPlatform, &launcher, tt.path)
			assert.Equal(t, tt.matches, result)
		})
	}
}

func TestPathIsLauncher_RelativeFolderWithRootDirs(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})

	cfg := &config.Instance{}

	launcher := platforms.Launcher{
		ID:         "NESLauncher",
		SystemID:   "NES",
		Folders:    []string{"nes"},
		Extensions: []string{".nes"},
	}

	assert.True(t, PathIsLauncher(cfg, mockPlatform, &launcher, "/roms/nes/mario.nes"),
		"file under root+folder should match")
	assert.False(t, PathIsLauncher(cfg, mockPlatform, &launcher, "/other/nes/mario.nes"),
		"file under wrong root should not match")
}

func TestMatchSystemFile_CustomLauncherAbsolutePath(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{
			ID:         "CustomPS2",
			SystemID:   "PS2",
			Folders:    []string{tmpDir},
			Extensions: []string{".iso", ".bin", ".chd"},
		},
	})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	assert.True(t, MatchSystemFile(cfg, mockPlatform, "PS2", filepath.Join(tmpDir, "game.iso")),
		"MatchSystemFile should find file via custom launcher with absolute path")
	assert.True(t, MatchSystemFile(cfg, mockPlatform, "PS2", filepath.Join(tmpDir, "game.chd")),
		"MatchSystemFile should match .chd extension")
	assert.False(t, MatchSystemFile(cfg, mockPlatform, "PS2", filepath.Join(tmpDir, "readme.txt")),
		"MatchSystemFile should not match unrelated extension")
	assert.False(t, MatchSystemFile(cfg, mockPlatform, "NES", filepath.Join(tmpDir, "game.iso")),
		"MatchSystemFile should not match wrong system ID")
}

func TestMatchSystemFile_CustomLauncherWithBuiltinLaunchers(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	// Simulate a platform that has both built-in launchers (with Test functions,
	// relative Folders) and a custom launcher with absolute path
	builtinLauncher := platforms.Launcher{
		ID:         "BuiltinPS2",
		SystemID:   "PS2",
		Folders:    []string{"PS2"},
		Extensions: []string{".iso"},
		Test: func(_ *config.Instance, _ string) bool {
			return false
		},
	}

	customLauncher := platforms.Launcher{
		ID:         "CustomPS2",
		SystemID:   "PS2",
		Folders:    []string{tmpDir},
		Extensions: []string{".iso", ".bin", ".chd"},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{builtinLauncher, customLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// File in the custom launcher's absolute path should match PS2
	assert.True(t, MatchSystemFile(cfg, mockPlatform, "PS2", filepath.Join(tmpDir, "game.chd")),
		"custom launcher should match file even when built-in launchers exist")

	// File in the built-in launcher's relative path should also match
	assert.True(t, MatchSystemFile(cfg, mockPlatform, "PS2", "/roms/PS2/game.iso"),
		"built-in launcher should still match via root+folder path")
}

func TestMatchSystemFile_EmptyFoldersLauncherWithTestFunc(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache

	// Launcher with no Folders but a Test function — acts as a generic matcher
	genericLauncher := platforms.Launcher{
		ID:       "GenericLauncher",
		SystemID: "Custom",
		Test: func(_ *config.Instance, p string) bool {
			return p == "/some/specific/file.rom"
		},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{genericLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	assert.True(t, MatchSystemFile(cfg, mockPlatform, "Custom", "/some/specific/file.rom"))
	assert.False(t, MatchSystemFile(cfg, mockPlatform, "Custom", "/some/other/file.rom"))
}

func TestGetSystemPaths_CustomLauncherAbsolutePath(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	// Create a real temp directory with a file so FindPath can resolve it
	tmpDir := t.TempDir()
	err := os.WriteFile(filepath.Join(tmpDir, "game.iso"), []byte("test"), 0o600)
	require.NoError(t, err)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{
		{
			ID:         "CustomPS2",
			SystemID:   "PS2",
			Folders:    []string{tmpDir},
			Extensions: []string{".iso"},
		},
	})

	cfg := &config.Instance{}

	// We need to import mediascanner's GetSystemPaths, but it's in another package.
	// Instead, test the underlying logic: LauncherCache returns the launcher with
	// absolute Folders, and the folder is valid on disk.

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// Verify the cache correctly stores the launcher with its absolute folder
	launchers := GlobalLauncherCache.GetLaunchersBySystem("PS2")
	assert.Len(t, launchers, 1)
	assert.Equal(t, []string{tmpDir}, launchers[0].Folders)
	assert.True(t, filepath.IsAbs(launchers[0].Folders[0]),
		"custom launcher folder should be absolute")

	// Verify PathIsLauncher works for a file in this directory
	assert.True(t, PathIsLauncher(cfg, mockPlatform, &launchers[0], filepath.Join(tmpDir, "game.iso")))
}

func TestLauncherSpecificity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		launcher platforms.Launcher
		want     int
	}{
		{
			name:     "generic: no schemes, folders, or system",
			path:     "game.sh",
			launcher: platforms.Launcher{ID: "Generic", Extensions: []string{".sh"}},
			want:     0,
		},
		{
			name:     "system only",
			path:     "game.sfc",
			launcher: platforms.Launcher{ID: "SNES", SystemID: "SNES", Extensions: []string{".sfc"}},
			want:     10,
		},
		{
			name:     "folders only",
			path:     "roms/game",
			launcher: platforms.Launcher{ID: "FolderOnly", Folders: []string{"roms"}},
			want:     100,
		},
		{
			name: "folders and system",
			path: "ports/game.sh",
			launcher: platforms.Launcher{
				ID: "Ports", SystemID: "Ports",
				Folders: []string{"ports"}, Extensions: []string{".sh"},
			},
			want: 110,
		},
		{
			name:     "scheme only",
			path:     "custom://thing",
			launcher: platforms.Launcher{ID: "SchemeOnly", Schemes: []string{"custom"}},
			want:     1000,
		},
		{
			name:     "scheme and system",
			path:     "STEAM://rungameid/1",
			launcher: platforms.Launcher{ID: "Steam", SystemID: "Steam", Schemes: []string{"steam"}},
			want:     1010,
		},
		{
			name:     "all criteria",
			path:     "x://thing",
			launcher: platforms.Launcher{ID: "Full", SystemID: "X", Folders: []string{"x"}, Schemes: []string{"x"}},
			want:     1110,
		},
		{
			name: "scheme launcher playing a file",
			path: "Music/song.vgm",
			launcher: platforms.Launcher{
				ID: "Player", SystemID: "Audio",
				Schemes: []string{"cdaudio"}, Extensions: []string{".vgm"},
			},
			want: 10,
		},
		{
			name:     "other scheme",
			path:     "steam://rungameid/1",
			launcher: platforms.Launcher{ID: "Player", Schemes: []string{"cdaudio"}},
			want:     0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := LauncherSpecificity(&tt.launcher, tt.path)
			assert.Equal(t, tt.want, got)
		})
	}
}

// A launcher that plays a scheme as well as files must not outrank a more
// specific file launcher for files, while still winning its own scheme.
func TestMostSpecificLauncher_SchemeCountsOnlyForItsPaths(t *testing.T) {
	t.Parallel()
	player := platforms.Launcher{
		ID:         "Player",
		SystemID:   "Audio",
		Schemes:    []string{"cdaudio"},
		Extensions: []string{".vgm"},
	}
	vgm := platforms.Launcher{
		ID:         "VGMCore",
		SystemID:   "Audio",
		Folders:    []string{"VGM"},
		Extensions: []string{".vgm"},
	}
	launchers := []platforms.Launcher{player, vgm}

	best, _ := mostSpecificLauncher(launchers, "/media/fat/games/VGM/song.vgm")
	assert.Equal(t, "VGMCore", launchers[best].ID)

	best, _ = mostSpecificLauncher(launchers, "cdaudio://sr0")
	assert.Equal(t, "Player", launchers[best].ID)
}

func TestPathIsLauncher_SchemeUsesTestFunction(t *testing.T) {
	t.Parallel()

	launcher := platforms.Launcher{
		ID:      "Virtual",
		Schemes: []string{"zaparoo"},
		Test: func(_ *config.Instance, path string) bool {
			return path == "zaparoo://expected/Game"
		},
	}

	assert.True(t, PathIsLauncher(nil, nil, &launcher, "zaparoo://expected/Game"))
	assert.False(t, PathIsLauncher(nil, nil, &launcher, "zaparoo://other/Game"))
}

func TestFindLauncher_SpecificOverGeneric(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/userdata/roms"})

	genericLauncher := platforms.Launcher{
		ID:         "Generic",
		Extensions: []string{".sh"},
	}
	portsLauncher := platforms.Launcher{
		ID:         "Ports",
		SystemID:   "Ports",
		Folders:    []string{"ports"},
		Extensions: []string{".sh"},
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{genericLauncher, portsLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	launcher, err := FindLauncher(cfg, mockPlatform, "/userdata/roms/ports/Stardew Valley.sh")
	require.NoError(t, err)
	assert.Equal(t, "Ports", launcher.ID, "specific Ports launcher should win over Generic")
}

func TestFindLauncher_SchemeHighestPriority(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	genericLauncher := platforms.Launcher{
		ID:         "Generic",
		Extensions: []string{".sh"},
	}
	steamLauncher := platforms.Launcher{
		ID:       "Steam",
		SystemID: "Steam",
		Schemes:  []string{"steam"},
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{genericLauncher, steamLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	launcher, err := FindLauncher(cfg, mockPlatform, "steam://rungameid/413150")
	require.NoError(t, err)
	assert.Equal(t, "Steam", launcher.ID, "scheme-based launcher should have highest priority")
}

func TestFindLauncher_FolderSystemOverSystemOnly(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})

	systemOnly := platforms.Launcher{
		ID:         "SystemOnly",
		SystemID:   "NES",
		Extensions: []string{".nes"},
	}
	folderAndSystem := platforms.Launcher{
		ID:         "FolderAndSystem",
		SystemID:   "NES",
		Folders:    []string{"nes"},
		Extensions: []string{".nes"},
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{systemOnly, folderAndSystem})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	launcher, err := FindLauncher(cfg, mockPlatform, "/roms/nes/mario.nes")
	require.NoError(t, err)
	assert.Equal(t, "FolderAndSystem", launcher.ID, "folder+system launcher should beat system-only")
}

func TestFindLauncher_GenericOutsideRootsBeatsFallbackCandidates(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	root := t.TempDir()
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})

	genericLauncher := platforms.Launcher{
		ID:         "Generic",
		Extensions: []string{".mgl"},
	}
	snesLauncher := platforms.Launcher{
		ID:         "SNES",
		SystemID:   systemdefs.SystemSNES,
		Folders:    []string{"SNES"},
		Extensions: []string{".mgl"},
	}
	psxLauncher := platforms.Launcher{
		ID:         "PSX",
		SystemID:   systemdefs.SystemPSX,
		Folders:    []string{"PSX"},
		Extensions: []string{".mgl"},
	}
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{genericLauncher, snesLauncher, psxLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	externalPath := filepath.Join(t.TempDir(), "Game.mgl")
	launcher, err := FindLauncher(cfg, mockPlatform, externalPath)
	require.NoError(t, err)
	assert.Equal(t, "Generic", launcher.ID)

	systemPath := filepath.Join(root, "SNES", "Game.mgl")
	launcher, err = FindLauncher(cfg, mockPlatform, systemPath)
	require.NoError(t, err)
	assert.Equal(t, "SNES", launcher.ID)
}

func TestFindLauncher_GenericAloneStillWorks(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	genericLauncher := platforms.Launcher{
		ID:         "Generic",
		Extensions: []string{".sh"},
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{genericLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	launcher, err := FindLauncher(cfg, mockPlatform, "/some/path/script.sh")
	require.NoError(t, err)
	assert.Equal(t, "Generic", launcher.ID, "generic launcher should work when it's the only match")
}

func TestFindLauncher_NoMatch(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{
			{ID: "NES", SystemID: "NES", Folders: []string{"nes"}, Extensions: []string{".nes"}},
		})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	_, err := FindLauncher(cfg, mockPlatform, "/some/random/file.xyz")
	require.Error(t, err, "should return error when no launcher matches")
	assert.ErrorIs(t, err, ErrNoLauncher)
}

func TestFindLauncher_AllowListBlocksAfterSpecificity(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})

	// AllowListOnly launcher wins by specificity but blocks due to allowlist
	launcher := platforms.Launcher{
		ID:            "Generic",
		Extensions:    []string{".sh"},
		AllowListOnly: true,
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{launcher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	_, err := FindLauncher(cfg, mockPlatform, "/path/script.sh")
	require.Error(t, err, "allowlist should block even after specificity selection")
	assert.Contains(t, err.Error(), "file not allowed")
}

func TestFindLauncher_TieBreaksToFirstMatch(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})

	// Two launchers with identical specificity (both have Folders+SystemID = 110)
	first := platforms.Launcher{
		ID:         "First",
		SystemID:   "NES",
		Folders:    []string{"nes"},
		Extensions: []string{".nes"},
	}
	second := platforms.Launcher{
		ID:         "Second",
		SystemID:   "NES",
		Folders:    []string{"nes"},
		Extensions: []string{".nes"},
	}

	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{first, second})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	launcher, err := FindLauncher(cfg, mockPlatform, "/roms/nes/mario.nes")
	require.NoError(t, err)
	assert.Equal(t, "First", launcher.ID, "on tie, first match should win")
}

// TestFindLauncher_SkipsKnownMissingLauncher covers several launchers serving
// one path where the platform checked which are installed. Registration order
// breaks the tie, but never in favour of a launcher known to be missing.
func TestFindLauncher_SkipsKnownMissingLauncher(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	found, missing := true, false
	tests := []struct {
		name      string
		want      string
		launchers []platforms.Launcher
	}{
		{
			name: "missing first yields to a detected launcher",
			want: "Second",
			launchers: []platforms.Launcher{
				{ID: "First", SystemID: "NES", Schemes: []string{"source"}, Detected: &missing},
				{ID: "Second", SystemID: "NES", Schemes: []string{"source"}, Detected: &found},
			},
		},
		{
			name: "missing first yields to an unscanned launcher",
			want: "Second",
			launchers: []platforms.Launcher{
				{ID: "First", SystemID: "NES", Schemes: []string{"source"}, Detected: &missing},
				{ID: "Second", SystemID: "NES", Schemes: []string{"source"}},
			},
		},
		{
			name: "missing yields even to a less specific launcher",
			want: "Generic",
			launchers: []platforms.Launcher{
				{ID: "Specific", SystemID: "NES", Schemes: []string{"source"}, Detected: &missing},
				{ID: "Generic", Schemes: []string{"source"}},
			},
		},
		{
			name: "registration order still decides between detected launchers",
			want: "First",
			launchers: []platforms.Launcher{
				{ID: "First", SystemID: "NES", Schemes: []string{"source"}, Detected: &found},
				{ID: "Second", SystemID: "NES", Schemes: []string{"source"}, Detected: &found},
			},
		},
		{
			name: "all missing keeps the first so its repair advice is reported",
			want: "First",
			launchers: []platforms.Launcher{
				{ID: "First", SystemID: "NES", Schemes: []string{"source"}, Detected: &missing},
				{ID: "Second", SystemID: "NES", Schemes: []string{"source"}, Detected: &missing},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("Settings").Return(platforms.Settings{})
			mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{})
			mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(tt.launchers)
			cfg := &config.Instance{}

			testLauncherCacheMutex.Lock()
			originalCache := GlobalLauncherCache
			testCache := &LauncherCache{}
			testCache.Initialize(mockPlatform, cfg)
			GlobalLauncherCache = testCache
			defer func() {
				GlobalLauncherCache = originalCache
				testLauncherCacheMutex.Unlock()
			}()

			launcher, err := FindLauncher(cfg, mockPlatform, "source://abc/nes/mario.nes")
			require.NoError(t, err)
			assert.Equal(t, tt.want, launcher.ID)

			matched, err := NewLauncherMatcher(cfg, mockPlatform).FindLauncher("source://abc/nes/mario.nes")
			require.NoError(t, err)
			assert.Equal(t, tt.want, matched.ID)
		})
	}
}

// TestMatchSystemFile_DuplicateLauncherIDs covers a custom launcher configured
// with the same ID as a built-in one. The matcher precomputes folder data into
// a map keyed by ID, so before the fix one entry answered for both and the
// other's directory silently matched nothing.
func TestMatchSystemFile_DuplicateLauncherIDs(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	duplicateID := "PS2"
	customLauncher := platforms.Launcher{
		ID:         duplicateID,
		SystemID:   "PS2",
		Folders:    []string{tmpDir},
		Extensions: []string{".chd"},
	}
	builtinLauncher := platforms.Launcher{
		ID:         duplicateID,
		SystemID:   "PS2",
		Folders:    []string{"PS2"},
		Extensions: []string{".iso"},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{customLauncher, builtinLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	// The scanner matches through LauncherMatcher, which is where the
	// per-launcher folder data is cached by ID.
	matcher := NewLauncherMatcher(cfg, mockPlatform)
	assert.True(t, matcher.MatchSystemFileForScan("PS2", filepath.Join(tmpDir, "game.chd")),
		"the absolute folder must still match when another launcher shares its ID")
	assert.True(t, matcher.MatchSystemFileForScan("PS2", "/roms/PS2/game.iso"),
		"the relative folder must still match when another launcher shares its ID")
	assert.False(t, matcher.MatchSystemFileForScan("PS2", filepath.Join(tmpDir, "readme.txt")),
		"an unrelated extension must not match either launcher")
}

func TestResolveLaunchableLauncher(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	launched := false
	realLauncher := platforms.Launcher{
		ID:         "NES",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{"NES"},
		Extensions: []string{".nes"},
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			launched = true
			return nil, nil //nolint:nilnil // test stub
		},
	}
	musicLauncher := platforms.Launcher{
		ID:         "NESMusic",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{"NES"},
		Extensions: []string{".nsf"},
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return nil, nil //nolint:nilnil // test stub
		},
	}
	scanOnly := platforms.Launcher{
		ID:         "Famicom",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{tmpDir},
		Extensions: []string{".nes"},
		ScanOnly:   true,
	}
	// More specific than the system launcher, but it runs only when named.
	explicitOnly := platforms.Launcher{
		ID:           "NESAlt",
		SystemID:     systemdefs.SystemNES,
		Folders:      []string{tmpDir},
		Extensions:   []string{".nes"},
		ExplicitOnly: true,
		Launch: func(_ *config.Instance, _ string, _ *platforms.LaunchOptions) (*os.Process, error) {
			return nil, nil //nolint:nilnil // test stub
		},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{scanOnly, explicitOnly, realLauncher, musicLauncher})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	mediaPath := filepath.Join(tmpDir, "Rockman 4.nes")

	t.Run("scan-only launcher resolves to the system launcher", func(t *testing.T) {
		resolved, err := ResolveLaunchableLauncher(&scanOnly, mediaPath)
		require.NoError(t, err)
		assert.Equal(t, "NES", resolved.ID)
		require.NotNil(t, resolved.Launch)
		_, launchErr := resolved.Launch(cfg, mediaPath, nil)
		require.NoError(t, launchErr)
		assert.True(t, launched, "the resolved launcher is the one that runs")
	})

	t.Run("a launchable launcher is returned unchanged", func(t *testing.T) {
		resolved, err := ResolveLaunchableLauncher(&realLauncher, mediaPath)
		require.NoError(t, err)
		assert.Equal(t, realLauncher.ID, resolved.ID)
	})

	t.Run("allow list restriction survives the swap", func(t *testing.T) {
		restricted := scanOnly
		restricted.AllowListOnly = true
		resolved, err := ResolveLaunchableLauncher(&restricted, mediaPath)
		require.NoError(t, err)
		assert.Equal(t, "NES", resolved.ID)
		assert.True(t, resolved.AllowListOnly)
	})

	t.Run("FindLauncher delegates for a path only the scan-only launcher matches", func(t *testing.T) {
		found, err := FindLauncher(cfg, mockPlatform, mediaPath)
		require.NoError(t, err)
		assert.Equal(t, "NES", found.ID)
	})
}

func TestResolveLaunchableLauncher_NoLaunchableLauncher(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	scanOnly := platforms.Launcher{
		ID:         "Famicom",
		SystemID:   systemdefs.SystemNES,
		Folders:    []string{tmpDir},
		Extensions: []string{".nes"},
		ScanOnly:   true,
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{scanOnly})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	_, err := ResolveLaunchableLauncher(&scanOnly, filepath.Join(tmpDir, "Rockman 4.nes"))
	require.ErrorIs(t, err, ErrNoLauncher)
}

// TestShouldSkipScanDirectory_DuplicateLauncherIDs covers the scan-exclude
// agreement when two launchers share an ID. The agreement is decided by what
// every launcher sharing a root asks for, so a launcher dropped from it because
// its cache entry was blanked would let an excluded directory be walked.
func TestShouldSkipScanDirectory_DuplicateLauncherIDs(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	tmpDir := t.TempDir()

	duplicateID := "PS2"
	excluding := platforms.Launcher{
		ID:                    duplicateID,
		SystemID:              "PS2",
		Folders:               []string{tmpDir},
		Extensions:            []string{".iso"},
		ScanDirectoryExcludes: []string{"updates"},
	}
	other := platforms.Launcher{
		ID:                    duplicateID,
		SystemID:              "PS2",
		Folders:               []string{tmpDir},
		Extensions:            []string{".chd"},
		ScanDirectoryExcludes: []string{"updates"},
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return(
		[]platforms.Launcher{excluding, other})

	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	matcher := NewLauncherMatcher(cfg, mockPlatform)
	assert.True(t, matcher.ShouldSkipScanDirectory("PS2", filepath.Join(tmpDir, "updates")),
		"an excluded directory must still be skipped when another launcher shares the ID")
	assert.False(t, matcher.ShouldSkipScanDirectory("PS2", filepath.Join(tmpDir, "games")),
		"a directory nothing excludes must still be scanned")
}

// MiSTer Main cannot load an MGL from inside a zip, so the scanner must not
// index one there; the same file on disk, and other files in the zip, still
// match.
func TestMatchSystemArchiveEntryForScan_NoArchiveExtensions(t *testing.T) {
	// Cannot use t.Parallel() - modifies shared GlobalLauncherCache
	launcher := platforms.Launcher{
		ID:                  "X68000",
		SystemID:            "X68000",
		Folders:             []string{"X68000"},
		Extensions:          []string{".hdf", ".mgl"},
		NoArchiveExtensions: []string{".MGL", ""},
	}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/roms"})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{launcher})
	cfg := &config.Instance{}

	testLauncherCacheMutex.Lock()
	originalCache := GlobalLauncherCache
	testCache := &LauncherCache{}
	testCache.Initialize(mockPlatform, cfg)
	GlobalLauncherCache = testCache
	defer func() {
		GlobalLauncherCache = originalCache
		testLauncherCacheMutex.Unlock()
	}()

	matcher := NewLauncherMatcher(cfg, mockPlatform)
	inZip := "/roms/X68000/Pack.zip/Game/Game"
	assert.False(t, matcher.MatchSystemArchiveEntryForScan("X68000", inZip+".mgl"))
	assert.True(t, matcher.MatchSystemArchiveEntryForScan("X68000", inZip+".hdf"))
	assert.True(t, matcher.MatchSystemFileForScan("X68000", "/roms/X68000/Game.mgl"))
}

// folderUnderRoot is how PathIsLauncher decided root folder membership
// before it skipped roots that do not hold the path: every root and folder
// pair, compared in full.
func folderUnderRoot(roots, folders []string, path string) bool {
	for _, root := range roots {
		for _, folder := range folders {
			if PathHasPrefix(path, filepath.Join(root, folder)) {
				return true
			}
		}
	}
	return false
}

// Skipping roots that do not hold the path changes no answer, including for
// a folder that climbs out of its root, a relative root and a root given in
// another case.
func TestPathIsLauncher_RootSkipKeepsEveryAnswer(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	rootSets := [][]string{
		{"/media/usb0/games", "/media/usb0", "/media/fat/games", "/media/fat"},
		{"/Media/FAT/Games/", "roms", "x/.."},
		{"/"},
	}
	folderSets := [][]string{
		{"NES"},
		{"NES/", "nes"},
		{""},
		{"../fat/games/NES"},
		{"./NES/", "SNES"},
		{"/abs/NES"},
		{"."},
	}
	paths := []string{
		"/media/fat/games/NES/Game.nes",
		"/media/fat/games/nes/game.nes",
		"/media/fat/NES/Game.nes",
		"/media/usb0/NES/Game.nes",
		"/abs/NES/Game.nes",
		"roms/NES/Game.nes",
		"NES/Game.nes",
		"/other/NES/Game.nes",
		"/media/fat/games/NES2/Game.nes",
	}
	for _, roots := range rootSets {
		pl := mocks.NewMockPlatform()
		pl.On("Settings").Return(platforms.Settings{})
		pl.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return(roots)
		for _, folders := range folderSets {
			launcher := platforms.Launcher{ID: "L", Folders: folders, Extensions: []string{".nes"}}
			for _, path := range paths {
				want := folderUnderRoot(roots, folders, path)
				if !want {
					for _, folder := range folders {
						if filepath.IsAbs(folder) && PathHasPrefix(path, folder) {
							want = true
						}
					}
				}
				assert.Equal(t, want, PathIsLauncher(cfg, pl, &launcher, path),
					"roots %v folders %v path %s", roots, folders, path)
			}
		}
	}
}

// A system's folder in the data dir's media folder is matched as before,
// whichever launcher asks.
func TestPathIsLauncher_MediaDirSkipKeepsEveryAnswer(t *testing.T) {
	t.Parallel()
	cfg := &config.Instance{}
	dataDir := filepath.Join(string(filepath.Separator)+"data", "zaparoo")
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{DataDir: dataDir, HostManagedPaths: true})
	pl.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{"/media/fat/games"})
	paths := []string{
		filepath.Join(dataDir, config.MediaDir, "NES", "Game.nes"),
		filepath.Join(dataDir, config.MediaDir, "nes", "game.nes"),
		filepath.Join(dataDir, config.MediaDir, "SNES", "Game.nes"),
		filepath.Join(dataDir, "other", "NES", "Game.nes"),
		"/media/fat/games/NES/Game.nes",
	}
	for _, systemID := range []string{"NES", "SNES"} {
		launcher := platforms.Launcher{
			ID: "L", SystemID: systemID, Folders: []string{systemID}, Extensions: []string{".nes"},
		}
		for _, path := range paths {
			want := PathHasPrefix(path, filepath.Join(dataDir, config.MediaDir, systemID)) ||
				PathHasPrefix(path, "/media/fat/games/"+systemID)
			assert.Equal(t, want, PathIsLauncher(cfg, pl, &launcher, path), "system %s path %s", systemID, path)
		}
	}
}

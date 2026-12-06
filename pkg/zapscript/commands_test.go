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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	apimodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestIsMediaLaunchingCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cmdName string
		want    bool
	}{
		// Launch commands - should be blocked
		{
			name:    "launch command",
			cmdName: zapscript.ZapScriptCmdLaunch,
			want:    true,
		},
		{
			name:    "launch.system command",
			cmdName: zapscript.ZapScriptCmdLaunchSystem,
			want:    true,
		},
		{
			name:    "launch.random command",
			cmdName: zapscript.ZapScriptCmdLaunchRandom,
			want:    true,
		},
		{
			name:    "launch.search command",
			cmdName: zapscript.ZapScriptCmdLaunchSearch,
			want:    true,
		},
		{
			name:    "launch.title command",
			cmdName: zapscript.ZapScriptCmdLaunchTitle,
			want:    true,
		},
		{
			name:    "launch.last command",
			cmdName: zapscript.ZapScriptCmdLaunchLast,
			want:    true,
		},

		// Playlist commands - should NOT be blocked (they queue state changes, actual launch happens asynchronously)
		{
			name:    "playlist.play command - queues state change",
			cmdName: zapscript.ZapScriptCmdPlaylistPlay,
			want:    false,
		},
		{
			name:    "playlist.next command - queues state change",
			cmdName: zapscript.ZapScriptCmdPlaylistNext,
			want:    false,
		},
		{
			name:    "playlist.previous command - queues state change",
			cmdName: zapscript.ZapScriptCmdPlaylistPrevious,
			want:    false,
		},
		{
			name:    "playlist.goto command - queues state change",
			cmdName: zapscript.ZapScriptCmdPlaylistGoto,
			want:    false,
		},
		{
			name:    "playlist.load command - loads without playing",
			cmdName: zapscript.ZapScriptCmdPlaylistLoad,
			want:    false,
		},
		{
			name:    "playlist.open command - shows picker UI",
			cmdName: zapscript.ZapScriptCmdPlaylistOpen,
			want:    false,
		},
		{
			name:    "playlist.stop command",
			cmdName: zapscript.ZapScriptCmdPlaylistStop,
			want:    false,
		},
		{
			name:    "playlist.pause command",
			cmdName: zapscript.ZapScriptCmdPlaylistPause,
			want:    false,
		},

		// MiSTer commands
		{
			name:    "mister.mgl command - should be blocked",
			cmdName: zapscript.ZapScriptCmdMisterMGL,
			want:    true,
		},
		{
			name:    "mister.core command - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdMisterCore,
			want:    false,
		},
		{
			name:    "mister.ini command - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdMisterINI,
			want:    false,
		},
		{
			name:    "mister.script command - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdMisterScript,
			want:    false,
		},
		{
			name:    "mister.wallpaper command - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdMisterWallpaper,
			want:    false,
		},

		// Utility commands - should NOT be blocked
		{
			name:    "execute command",
			cmdName: zapscript.ZapScriptCmdExecute,
			want:    false,
		},
		{
			name:    "delay command",
			cmdName: zapscript.ZapScriptCmdDelay,
			want:    false,
		},
		{
			name:    "stop command",
			cmdName: zapscript.ZapScriptCmdStop,
			want:    false,
		},
		{
			name:    "echo command",
			cmdName: zapscript.ZapScriptCmdEcho,
			want:    false,
		},
		{
			name:    "control command",
			cmdName: zapscript.ZapScriptCmdControl,
			want:    false,
		},

		// HTTP commands - should NOT be blocked
		{
			name:    "http.get command",
			cmdName: zapscript.ZapScriptCmdHTTPGet,
			want:    false,
		},
		{
			name:    "http.post command",
			cmdName: zapscript.ZapScriptCmdHTTPPost,
			want:    false,
		},

		// Screenshot command - should NOT be blocked
		{
			name:    "screenshot command",
			cmdName: zapscript.ZapScriptCmdScreenshot,
			want:    false,
		},

		// Input commands - should NOT be blocked
		{
			name:    "input.keyboard command",
			cmdName: zapscript.ZapScriptCmdInputKeyboard,
			want:    false,
		},
		{
			name:    "input.gamepad command",
			cmdName: zapscript.ZapScriptCmdInputGamepad,
			want:    false,
		},
		{
			name:    "input.coinp1 command",
			cmdName: zapscript.ZapScriptCmdInputCoinP1,
			want:    false,
		},
		{
			name:    "input.coinp2 command",
			cmdName: zapscript.ZapScriptCmdInputCoinP2,
			want:    false,
		},
		{
			name:    "input.coinp3 command",
			cmdName: zapscript.ZapScriptCmdInputCoinP3,
			want:    false,
		},
		{
			name:    "input.coinp4 command",
			cmdName: zapscript.ZapScriptCmdInputCoinP4,
			want:    false,
		},

		// Deprecated aliases
		{
			name:    "random (deprecated) - should be blocked",
			cmdName: zapscript.ZapScriptCmdRandom,
			want:    true,
		},
		{
			name:    "system (deprecated) - should be blocked",
			cmdName: zapscript.ZapScriptCmdSystem,
			want:    true,
		},
		{
			name:    "shell (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdShell,
			want:    false,
		},
		{
			name:    "command (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdCommand,
			want:    false,
		},
		{
			name:    "ini (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdINI,
			want:    false,
		},
		{
			name:    "get (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdGet,
			want:    false,
		},
		{
			name:    "input.key (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdInputKey,
			want:    false,
		},
		{
			name:    "key (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdKey,
			want:    false,
		},
		{
			name:    "coinp1 (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdCoinP1,
			want:    false,
		},
		{
			name:    "coinp2 (deprecated) - should NOT be blocked",
			cmdName: zapscript.ZapScriptCmdCoinP2,
			want:    false,
		},

		// Unknown command - should NOT be blocked
		{
			name:    "unknown command",
			cmdName: "unknown.command",
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := IsMediaLaunchingCommand(tt.cmdName)
			assert.Equal(t, tt.want, got, "IsMediaLaunchingCommand(%q) = %v, want %v", tt.cmdName, got, tt.want)
		})
	}
}

// TestIsMediaLaunchingCommand_ComprehensiveCoverage ensures all known commands are tested
func TestIsMediaLaunchingCommand_ComprehensiveCoverage(t *testing.T) {
	t.Parallel()

	// Commands that SHOULD be blocked
	blockedCommands := []string{
		zapscript.ZapScriptCmdLaunch,
		zapscript.ZapScriptCmdLaunchSystem,
		zapscript.ZapScriptCmdLaunchRandom,
		zapscript.ZapScriptCmdLaunchSearch,
		zapscript.ZapScriptCmdLaunchTitle,
		zapscript.ZapScriptCmdLaunchLast,
		zapscript.ZapScriptCmdMisterMGL,
		zapscript.ZapScriptCmdRandom, // deprecated
		zapscript.ZapScriptCmdSystem, // deprecated
	}

	// Commands that should NOT be blocked
	// Note: All playlist commands queue state changes - actual launch happens asynchronously
	allowedCommands := []string{
		zapscript.ZapScriptCmdExecute,
		zapscript.ZapScriptCmdDelay,
		zapscript.ZapScriptCmdStop,
		zapscript.ZapScriptCmdEcho,
		zapscript.ZapScriptCmdControl,
		zapscript.ZapScriptCmdPlaylistPlay,     // queues state change
		zapscript.ZapScriptCmdPlaylistNext,     // queues state change
		zapscript.ZapScriptCmdPlaylistPrevious, // queues state change
		zapscript.ZapScriptCmdPlaylistGoto,     // queues state change
		zapscript.ZapScriptCmdPlaylistStop,
		zapscript.ZapScriptCmdPlaylistPause,
		zapscript.ZapScriptCmdPlaylistLoad, // loads without playing
		zapscript.ZapScriptCmdPlaylistOpen, // shows picker UI
		zapscript.ZapScriptCmdMisterINI,
		zapscript.ZapScriptCmdMisterCore,
		zapscript.ZapScriptCmdMisterScript,
		zapscript.ZapScriptCmdMisterWallpaper,
		zapscript.ZapScriptCmdHTTPGet,
		zapscript.ZapScriptCmdHTTPPost,
		zapscript.ZapScriptCmdScreenshot,
		zapscript.ZapScriptCmdInputKeyboard,
		zapscript.ZapScriptCmdInputGamepad,
		zapscript.ZapScriptCmdInputCoinP1,
		zapscript.ZapScriptCmdInputCoinP2,
		zapscript.ZapScriptCmdInputCoinP3,
		zapscript.ZapScriptCmdInputCoinP4,
		zapscript.ZapScriptCmdShell,    // deprecated
		zapscript.ZapScriptCmdCommand,  // deprecated
		zapscript.ZapScriptCmdINI,      // deprecated
		zapscript.ZapScriptCmdGet,      // deprecated
		zapscript.ZapScriptCmdInputKey, // deprecated
		zapscript.ZapScriptCmdKey,      // deprecated
		zapscript.ZapScriptCmdCoinP1,   // deprecated
		zapscript.ZapScriptCmdCoinP2,   // deprecated
	}

	// Verify all blocked commands return true
	for _, cmd := range blockedCommands {
		assert.True(t, IsMediaLaunchingCommand(cmd),
			"Command %q should be blocked by playtime limits", cmd)
	}

	// Verify all allowed commands return false
	for _, cmd := range allowedCommands {
		assert.False(t, IsMediaLaunchingCommand(cmd),
			"Command %q should NOT be blocked by playtime limits", cmd)
	}
}

func TestIsMediaDisruptingCommand(t *testing.T) {
	t.Parallel()

	// Commands that disrupt media (launches + playlists + stop)
	disruptingCommands := []string{
		// All media-launching commands
		zapscript.ZapScriptCmdLaunch,
		zapscript.ZapScriptCmdLaunchSystem,
		zapscript.ZapScriptCmdLaunchRandom,
		zapscript.ZapScriptCmdLaunchSearch,
		zapscript.ZapScriptCmdLaunchTitle,
		zapscript.ZapScriptCmdLaunchLast,
		zapscript.ZapScriptCmdMisterMGL,
		zapscript.ZapScriptCmdRandom,
		zapscript.ZapScriptCmdSystem,
		// Playlist commands
		zapscript.ZapScriptCmdPlaylistPlay,
		zapscript.ZapScriptCmdPlaylistStop,
		zapscript.ZapScriptCmdPlaylistNext,
		zapscript.ZapScriptCmdPlaylistPrevious,
		zapscript.ZapScriptCmdPlaylistGoto,
		zapscript.ZapScriptCmdPlaylistPause,
		zapscript.ZapScriptCmdPlaylistLoad,
		zapscript.ZapScriptCmdPlaylistOpen,
		// Stop
		zapscript.ZapScriptCmdStop,
	}

	// Utility commands that should NOT be disrupting
	utilityCommands := []string{
		zapscript.ZapScriptCmdExecute,
		zapscript.ZapScriptCmdDelay,
		zapscript.ZapScriptCmdEcho,
		zapscript.ZapScriptCmdControl,
		zapscript.ZapScriptCmdHTTPGet,
		zapscript.ZapScriptCmdHTTPPost,
		zapscript.ZapScriptCmdScreenshot,
		zapscript.ZapScriptCmdInputKeyboard,
		zapscript.ZapScriptCmdInputGamepad,
		zapscript.ZapScriptCmdInputCoinP1,
		zapscript.ZapScriptCmdInputCoinP2,
		zapscript.ZapScriptCmdInputCoinP3,
		zapscript.ZapScriptCmdInputCoinP4,
		zapscript.ZapScriptCmdMisterINI,
		zapscript.ZapScriptCmdMisterCore,
		zapscript.ZapScriptCmdMisterScript,
		zapscript.ZapScriptCmdMisterWallpaper,
	}

	for _, cmd := range disruptingCommands {
		assert.True(t, IsMediaDisruptingCommand(cmd),
			"Command %q should be media-disrupting", cmd)
	}

	for _, cmd := range utilityCommands {
		assert.False(t, IsMediaDisruptingCommand(cmd),
			"Command %q should NOT be media-disrupting", cmd)
	}
}

func TestIsSensitiveCommand(t *testing.T) {
	t.Parallel()

	sensitiveCommands := []string{
		zapscript.ZapScriptCmdHTTPGet,
		zapscript.ZapScriptCmdHTTPPost,
		zapscript.ZapScriptCmdInputKeyboard,
		zapscript.ZapScriptCmdInputGamepad,
		zapscript.ZapScriptCmdExecute,
		zapscript.ZapScriptCmdWrite,
		zapscript.ZapScriptCmdInputKey, // deprecated
		zapscript.ZapScriptCmdKey,      // deprecated
		zapscript.ZapScriptCmdGet,      // deprecated
		zapscript.ZapScriptCmdShell,    // deprecated
		zapscript.ZapScriptCmdCommand,  // deprecated
	}

	nonSensitiveCommands := []string{
		zapscript.ZapScriptCmdLaunch,
		zapscript.ZapScriptCmdLaunchSystem,
		zapscript.ZapScriptCmdLaunchRandom,
		zapscript.ZapScriptCmdLaunchSearch,
		zapscript.ZapScriptCmdLaunchTitle,
		zapscript.ZapScriptCmdLaunchLast,
		zapscript.ZapScriptCmdDelay,
		zapscript.ZapScriptCmdStop,
		zapscript.ZapScriptCmdEcho,
		zapscript.ZapScriptCmdControl,
		zapscript.ZapScriptCmdScreenshot,
		zapscript.ZapScriptCmdPlaylistPlay,
		zapscript.ZapScriptCmdPlaylistStop,
		zapscript.ZapScriptCmdMisterINI,
		zapscript.ZapScriptCmdMisterCore,
		zapscript.ZapScriptCmdMisterScript,
		zapscript.ZapScriptCmdMisterMGL,
		zapscript.ZapScriptCmdMisterWallpaper,
	}

	for _, cmd := range sensitiveCommands {
		assert.True(t, isSensitiveCommand(cmd),
			"Command %q should be sensitive", cmd)
	}

	for _, cmd := range nonSensitiveCommands {
		assert.False(t, isSensitiveCommand(cmd),
			"Command %q should NOT be sensitive", cmd)
	}
}

// TestGetExprEnv_ScannedContext verifies that Scanned fields are populated.
func TestGetExprEnv_ScannedContext(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	scanned := &zapscript.ExprEnvScanned{
		ID:    "scanned-token-id",
		Value: "**launch:/games/sonic.bin",
		Data:  "NDEF-record-data",
	}

	env := GetExprEnv(mockPlatform, cfg, st, scanned, nil)

	assert.Equal(t, "scanned-token-id", env.Scanned.ID, "Scanned.ID should be populated")
	assert.Equal(t, "**launch:/games/sonic.bin", env.Scanned.Value, "Scanned.Value should be populated")
	assert.Equal(t, "NDEF-record-data", env.Scanned.Data, "Scanned.Data should be populated")
}

// TestGetExprEnv_LastScannedTraits verifies a toy's traits reach expressions.
func TestGetExprEnv_LastScannedTraits(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")
	traits := map[string]any{"toy": "amiibo", "game_series": "Super Mario"}
	st.SetActiveCard(tokens.Token{UID: "04aa", ScanTime: time.Now(), ReaderTraits: traits})

	env := GetExprEnv(mockPlatform, cfg, st, nil, nil)

	assert.Equal(t, traits, env.LastScanned.Traits)
}

// TestGetExprEnv_LaunchingContext verifies that Launching fields are populated.
func TestGetExprEnv_LaunchingContext(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	launching := &zapscript.ExprEnvLaunching{
		Path:       "/games/genesis/sonic.bin",
		SystemID:   "genesis",
		LauncherID: "retroarch",
	}

	env := GetExprEnv(mockPlatform, cfg, st, nil, launching)

	assert.Equal(t, "/games/genesis/sonic.bin", env.Launching.Path, "Launching.Path should be populated")
	assert.Equal(t, "genesis", env.Launching.SystemID, "Launching.SystemID should be populated")
	assert.Equal(t, "retroarch", env.Launching.LauncherID, "Launching.LauncherID should be populated")
}

// TestGetExprEnv_NilParams verifies that nil scanned/launching leaves those fields empty.
func TestGetExprEnv_NilParams(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	env := GetExprEnv(mockPlatform, cfg, st, nil, nil)

	assert.Empty(t, env.Scanned.ID, "Scanned.ID should be empty with nil params")
	assert.Empty(t, env.Scanned.Value, "Scanned.Value should be empty with nil params")
	assert.Empty(t, env.Scanned.Data, "Scanned.Data should be empty with nil params")
	assert.Empty(t, env.Launching.Path, "Launching.Path should be empty with nil params")
	assert.Empty(t, env.Launching.SystemID, "Launching.SystemID should be empty with nil params")
	assert.Empty(t, env.Launching.LauncherID, "Launching.LauncherID should be empty with nil params")
}

// TestGetExprEnv_BothContexts verifies both Scanned and Launching can be set simultaneously.
func TestGetExprEnv_BothContexts(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	scanned := &zapscript.ExprEnvScanned{
		ID:    "token-123",
		Value: "test-value",
		Data:  "test-data",
	}
	launching := &zapscript.ExprEnvLaunching{
		Path:       "/path/to/game",
		SystemID:   "snes",
		LauncherID: "mister",
	}

	env := GetExprEnv(mockPlatform, cfg, st, scanned, launching)

	// Verify Scanned
	assert.Equal(t, "token-123", env.Scanned.ID)
	assert.Equal(t, "test-value", env.Scanned.Value)
	assert.Equal(t, "test-data", env.Scanned.Data)

	// Verify Launching
	assert.Equal(t, "/path/to/game", env.Launching.Path)
	assert.Equal(t, "snes", env.Launching.SystemID)
	assert.Equal(t, "mister", env.Launching.LauncherID)
}

// TestGetExprEnv_ActiveMedia verifies ActiveMedia fields are populated when media is playing.
func TestGetExprEnv_ActiveMedia(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	// Set active media on state
	st.SetActiveMedia(&apimodels.ActiveMedia{
		LauncherID: "retroarch",
		SystemID:   "snes",
		SystemName: "Super Nintendo",
		Path:       "/games/snes/mario.sfc",
		Name:       "Super Mario World",
	})

	env := GetExprEnv(mockPlatform, cfg, st, nil, nil)

	assert.True(t, env.MediaPlaying, "MediaPlaying should be true when media is active")
	assert.Equal(t, "retroarch", env.ActiveMedia.LauncherID)
	assert.Equal(t, "snes", env.ActiveMedia.SystemID)
	assert.Equal(t, "Super Nintendo", env.ActiveMedia.SystemName)
	assert.Equal(t, "/games/snes/mario.sfc", env.ActiveMedia.Path)
	assert.Equal(t, "Super Mario World", env.ActiveMedia.Name)
}

// TestGetExprEnv_NoActiveMedia verifies MediaPlaying is false when no media is active.
func TestGetExprEnv_NoActiveMedia(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	cfg := &config.Instance{}
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	env := GetExprEnv(mockPlatform, cfg, st, nil, nil)

	assert.False(t, env.MediaPlaying, "MediaPlaying should be false when no media is active")
	assert.Empty(t, env.ActiveMedia.LauncherID)
	assert.Empty(t, env.ActiveMedia.SystemID)
	assert.Empty(t, env.ActiveMedia.Path)
}

func TestPathLookupRootsPrependsAndDeduplicatesRoot(t *testing.T) {
	t.Parallel()

	pathRoot := t.TempDir()
	normalRoot := t.TempDir()
	caseParent := t.TempDir()
	upperRoot := filepath.Join(caseParent, "USB")
	lowerRoot := filepath.Join(caseParent, "usb")
	platformRoots := []string{normalRoot, filepath.Join(pathRoot, "."), upperRoot, lowerRoot}

	roots := pathLookupRoots(platformRoots, filepath.Join("relative", "root"), pathRoot)

	assert.Equal(t, []string{
		filepath.Clean(pathRoot),
		filepath.Clean(normalRoot),
		upperRoot,
		lowerRoot,
	}, roots)
	assert.Equal(t, []string{normalRoot, filepath.Join(pathRoot, "."), upperRoot, lowerRoot}, platformRoots)
}

func TestRunCommandResolvesPathRootBeforePlatformRoots(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		scriptText      string
		createDriveFile bool
		wantDriveFile   bool
	}{
		{
			name:            "plain path prefers external root",
			scriptText:      "Game.mgl",
			createDriveFile: true,
			wantDriveFile:   true,
		},
		{
			name:          "explicit launch falls back to platform root",
			scriptText:    "**launch:Game.mgl",
			wantDriveFile: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pathRoot := t.TempDir()
			normalRoot := t.TempDir()
			drivePath := filepath.Join(pathRoot, "Game.mgl")
			normalPath := filepath.Join(normalRoot, "Game.mgl")
			require.NoError(t, os.WriteFile(normalPath, []byte("normal"), 0o600))
			if tt.createDriveFile {
				require.NoError(t, os.WriteFile(drivePath, []byte("drive"), 0o600))
			}

			wantPath := normalPath
			if tt.wantDriveFile {
				wantPath = drivePath
			}

			cfg := &config.Instance{}
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("RootDirs", cfg).Return([]string{normalRoot}).Once()
			// One command asks the platform for its launchers once, however
			// many resolution steps consult them.
			mockPlatform.On("Launchers", cfg).Return([]platforms.Launcher{}).Once()
			mockPlatform.On(
				"LaunchMedia",
				cfg,
				wantPath,
				(*platforms.Launcher)(nil),
				(*database.Database)(nil),
				(*platforms.LaunchOptions)(nil),
			).Return(nil).Once()

			script, err := zapscript.NewParser(tt.scriptText).ParseScript()
			require.NoError(t, err)
			require.Len(t, script.Cmds, 1)

			result, err := RunCommand(
				t.Context(),
				mockPlatform,
				cfg,
				playlists.PlaylistController{},
				tokens.Token{PathRoot: pathRoot},
				script.Cmds[0],
				1,
				0,
				nil,
				&RunCommandOptions{LauncherManager: state.NewLauncherManager()},
				&zapscript.ArgExprEnv{},
			)

			require.NoError(t, err)
			assert.True(t, result.MediaChanged)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestRunCommandInjectsUIService(t *testing.T) {
	t.Parallel()

	ui := uievents.New(nil, nil, nil)
	mockPlatform := mocks.NewMockPlatform()
	var receivedUI *uievents.Service
	mockPlatform.On("ForwardCmd", mock.MatchedBy(func(env *platforms.CmdEnv) bool {
		receivedUI = env.UI
		return true
	})).Return(platforms.CmdResult{}, nil).Once()

	_, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{},
		zapscript.Command{Name: zapscript.ZapScriptCmdMisterINI},
		1,
		0,
		&database.Database{},
		&RunCommandOptions{UI: ui},
		&zapscript.ArgExprEnv{},
	)
	require.NoError(t, err)
	assert.Same(t, ui, receivedUI)
	mockPlatform.AssertExpectations(t)
}

func TestRunCommandInjectsTokenPathRoot(t *testing.T) {
	t.Parallel()

	pathRoot := t.TempDir()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ForwardCmd", mock.MatchedBy(func(env *platforms.CmdEnv) bool {
		return env.PathRoot == pathRoot
	})).Return(platforms.CmdResult{}, nil).Once()

	_, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{PathRoot: pathRoot},
		zapscript.Command{Name: zapscript.ZapScriptCmdMisterINI},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.NoError(t, err)
	mockPlatform.AssertExpectations(t)
}

func TestIsValidCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cmdName string
		want    bool
	}{
		// Valid commands
		{name: "launch", cmdName: zapscript.ZapScriptCmdLaunch, want: true},
		{name: "launch.system", cmdName: zapscript.ZapScriptCmdLaunchSystem, want: true},
		{name: "launch.random", cmdName: zapscript.ZapScriptCmdLaunchRandom, want: true},
		{name: "launch.search", cmdName: zapscript.ZapScriptCmdLaunchSearch, want: true},
		{name: "launch.title", cmdName: zapscript.ZapScriptCmdLaunchTitle, want: true},
		{name: "launch.last", cmdName: zapscript.ZapScriptCmdLaunchLast, want: true},
		{name: "playlist.play", cmdName: zapscript.ZapScriptCmdPlaylistPlay, want: true},
		{name: "execute", cmdName: zapscript.ZapScriptCmdExecute, want: true},
		{name: "delay", cmdName: zapscript.ZapScriptCmdDelay, want: true},
		{name: "stop", cmdName: zapscript.ZapScriptCmdStop, want: true},
		{name: "http.get", cmdName: zapscript.ZapScriptCmdHTTPGet, want: true},
		{name: "input.keyboard", cmdName: zapscript.ZapScriptCmdInputKeyboard, want: true},
		{name: "input.coinp3", cmdName: zapscript.ZapScriptCmdInputCoinP3, want: true},
		{name: "input.coinp4", cmdName: zapscript.ZapScriptCmdInputCoinP4, want: true},
		{name: "control", cmdName: zapscript.ZapScriptCmdControl, want: true},
		{name: "screenshot", cmdName: zapscript.ZapScriptCmdScreenshot, want: true},
		{name: "mister.wallpaper", cmdName: zapscript.ZapScriptCmdMisterWallpaper, want: true},
		// Invalid commands
		{name: "unknown command", cmdName: "unknown.cmd", want: false},
		{name: "empty string", cmdName: "", want: false},
		{name: "typo", cmdName: "launh.system", want: false},
		{name: "random string", cmdName: "foobar", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := IsValidCommand(tt.cmdName)
			assert.Equal(t, tt.want, got, "IsValidCommand(%q) = %v, want %v", tt.cmdName, got, tt.want)
		})
	}
}

func TestRunCommandSystemErrorReporting(t *testing.T) {
	// This test replaces the global logger; keep it and its subtests serial.
	for _, tt := range []struct {
		err   error
		name  string
		level string
	}{
		{
			name:  "unsupported system remains an error without Sentry reporting",
			err:   fmt.Errorf("failed to lookup system GameCom: %w: GameCom", systemdefs.ErrUnknownSystem),
			level: "warn",
		},
		{
			name:  "script busy remains an error without Sentry reporting",
			err:   fmt.Errorf("forward: %w", platforms.ErrScriptAlreadyRunning),
			level: "warn",
		},
		{
			name:  "unsupported control action remains an error without Sentry reporting",
			err:   fmt.Errorf("wrapped: %w", ErrUnsupportedControlAction),
			level: "warn",
		},
		{
			name:  "no active playlist is expected",
			err:   fmt.Errorf("wrapped: %w", ErrNoPlaylistActive),
			level: "warn",
		},
		{
			name:  "invalid launch format is expected",
			err:   fmt.Errorf("%w: sfiii2n", ErrInvalidLaunchFormat),
			level: "warn",
		},
		{
			name:  "media with no launcher is expected",
			err:   fmt.Errorf("%w for: game.xyz", helpers.ErrNoLauncher),
			level: "warn",
		},
		{
			name: "console the device will not show is expected",
			err: fmt.Errorf("failed to forward command: failed to open console for script: %w",
				platforms.ErrConsoleUnavailable),
			level: "warn",
		},
		{
			name:  "unavailable launcher is expected",
			err:   fmt.Errorf("failed to send request: %w", platforms.ErrLauncherUnavailable),
			level: "warn",
		},
		{
			name:  "launcher given another scheme's path is expected",
			err:   fmt.Errorf("%w: expected launchbox, got steam", virtualpath.ErrSchemeMismatch),
			level: "warn",
		},
		{
			name:  "execute timeout is expected",
			err:   fmt.Errorf("%w after 2s", ErrExecuteTimeout),
			level: "warn",
		},
		{
			name:  "execute non-zero exit is expected",
			err:   fmt.Errorf("%w: exit status 1", ErrExecuteExitStatus),
			level: "warn",
		},
		{
			name:  "playtime limit is expected",
			err:   playtime.ErrLimitReached,
			level: "warn",
		},
		{
			name:  "launch blocked by hook is expected",
			err:   state.ErrLaunchBlockedByHook,
			level: "warn",
		},
		{
			name: "missing core repair error is expected",
			err: platforms.NewLaunchRepairErrorWithReason(
				platforms.LaunchRepairLauncherComponentMissing,
				map[string]string{platforms.LaunchRepairParamLauncher: "MiSTer"},
				"the MiSTer core PCFX is not installed",
			),
			level: "warn",
		},
		{
			name:  "malformed Kodi response stays reportable",
			err:   fmt.Errorf("control action stop failed: %w", &json.SyntaxError{}),
			level: "error",
		},
		{
			name:  "unexpected launch failure still reaches Sentry",
			err:   assert.AnError,
			level: "error",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
			t.Cleanup(func() { log.Logger = originalLogger })

			cfg := &config.Instance{}
			pl := mocks.NewMockPlatform()
			pl.On("LaunchSystem", cfg, "GameCom").Return(tt.err).Once()

			_, err := RunCommand(
				t.Context(), pl, cfg, playlists.PlaylistController{}, tokens.Token{},
				zapscript.Command{Name: zapscript.ZapScriptCmdLaunchSystem, Args: []string{"GameCom"}},
				1, 0, nil, &RunCommandOptions{LauncherManager: state.NewLauncherManager()},
				&zapscript.ArgExprEnv{},
			)

			require.ErrorIs(t, err, tt.err)
			require.EqualError(t, err, "failed to launch system 'GameCom': mock operation failed: "+tt.err.Error())
			var entry map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
			assert.Equal(t, tt.level, entry["level"])
			assert.Equal(t, err.Error(), entry["error"])
			pl.AssertExpectations(t)
		})
	}
}

// A failure before the command itself runs is logged by RunCommand too, once,
// so callers can rely on every RunCommand failure having been reported.
func TestRunCommandLogsEarlyFailureOnce(t *testing.T) {
	var buf bytes.Buffer
	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
	t.Cleanup(func() { log.Logger = originalLogger })

	_, err := RunCommand(
		t.Context(), mocks.NewMockPlatform(), &config.Instance{}, playlists.PlaylistController{}, tokens.Token{},
		zapscript.Command{Name: zapscript.ZapScriptCmdLaunchSystem, Args: []string{"GameCom"}},
		1, 0, nil, &RunCommandOptions{}, &zapscript.ArgExprEnv{},
	)
	require.Error(t, err)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 1, buf.String())
	var entry map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &entry))
	assert.Equal(t, "error", entry["level"])
	assert.Equal(t, err.Error(), entry["error"])
}

func TestRunCommandDelayCutShortIsNotLoggedAsAnError(t *testing.T) {
	var buf bytes.Buffer
	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
	t.Cleanup(func() { log.Logger = originalLogger })

	scan, supersede := context.WithCancel(t.Context())
	supersede()
	_, err := RunCommand(
		t.Context(), mocks.NewMockPlatform(), &config.Instance{}, playlists.PlaylistController{}, tokens.Token{},
		zapscript.Command{Name: zapscript.ZapScriptCmdDelay, Args: []string{"20000"}},
		1, 0, nil, &RunCommandOptions{LauncherManager: state.NewLauncherManager(), ScanCtx: scan},
		&zapscript.ArgExprEnv{},
	)
	require.ErrorIs(t, err, ErrDelaySuperseded)
	assert.Empty(t, buf.String())
}

// TestRunCommandSkippedWhenLogRedactsSensitiveCommand verifies that a command skipped
// by an unmet "when" condition logs only its name, not its full command text. Before
// this, the skip log ran before the isSensitiveCommand check and always logged the
// full command, including args like an http.get URL's query string.
func TestRunCommandSkippedWhenLogRedactsSensitiveCommand(t *testing.T) {
	//nolint:gosec // Test fixture URL, not a real credential.
	const secretURL = "http://example.com/path?api_key=SECRETVALUE"

	var buf bytes.Buffer
	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	defer func() { log.Logger = originalLogger }()

	mockPlatform := mocks.NewMockPlatform()

	result, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{},
		zapscript.Command{
			Name:    zapscript.ZapScriptCmdHTTPGet,
			Args:    []string{secretURL},
			AdvArgs: zapscript.NewAdvArgs(map[string]string{"when": "false"}),
		},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.NoError(t, err)
	assert.Empty(t, result.NewCommands)

	logOutput := buf.String()
	assert.Contains(t, logOutput, "does not meet when criteria: http.get")
	assert.NotContains(t, logOutput, secretURL)
	assert.NotContains(t, logOutput, "api_key")
	mockPlatform.AssertExpectations(t)
}

// TestRunCommandBoundedTokenRefusesCommandOutsidePolicy pins the bound a
// token carries. A remote operation may launch a ZapLink, so the link's body
// decides which command actually runs — the bound is what keeps that body
// inside the same capability the operation had. Without it a link would hand
// a remote caller the whole ZapScript language.
func TestRunCommandBoundedTokenRefusesCommandOutsidePolicy(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	_, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{
			Source:          tokens.SourceRemote,
			AllowedCommands: tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch),
		},
		zapscript.Command{
			Name: zapscript.ZapScriptCmdStop,
		},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrCommandNotPermitted)
}

// TestRunCommandUnboundedTokenRunsAnyCommand pins that the bound is opt-in:
// a reader scan, the run API and a hook carry no policy and are unaffected.
func TestRunCommandUnboundedTokenRunsAnyCommand(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()

	_, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{},
		zapscript.Command{
			Name: "zzz-test-nonexistent-command",
		},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrUnknownCommand)
	assert.NotErrorIs(t, err, ErrCommandNotPermitted)
}

// TestRunCommandWriteNotAlone pins that a write sharing a script with other
// commands says why it can't run instead of reporting an unknown command.
func TestRunCommandWriteNotAlone(t *testing.T) {
	t.Parallel()

	script, err := zapscript.NewParser("**write:hello||**stop").ParseScript()
	require.NoError(t, err)
	require.Len(t, script.Cmds, 2)

	_, err = RunCommand(
		t.Context(),
		mocks.NewMockPlatform(),
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{Source: tokens.SourceReader},
		script.Cmds[0],
		len(script.Cmds),
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.ErrorIs(t, err, ErrWriteNotAlone)
	require.NotErrorIs(t, err, ErrUnknownCommand)
	assert.True(t, IsExpectedRunError(err))
}

// TestRunCommandWriteOutsideToken pins that a write which is a script's only
// command, but reaches the runner because nothing armed it (a control script),
// is not blamed on other commands.
func TestRunCommandWriteOutsideToken(t *testing.T) {
	t.Parallel()

	_, err := RunCommand(
		t.Context(),
		mocks.NewMockPlatform(),
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{Source: tokens.SourceControl},
		zapscript.Command{Name: zapscript.ZapScriptCmdWrite, Args: []string{"hello"}},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.ErrorIs(t, err, ErrWriteUnsupported)
	require.NotErrorIs(t, err, ErrWriteNotAlone)
	assert.True(t, IsExpectedRunError(err))
}

// TestRunCommandCountsZapLinkExpansionInTotalCommands pins that a command
// which insists on being alone on the token sees the expanded script, not the
// single command printed on the card. A ZapLink resolving to
// "playtime.extend || launch" would otherwise slip a grant in ahead of the
// launch and past the pre-launch limit check.
func TestRunCommandCountsZapLinkExpansionInTotalCommands(t *testing.T) {
	t.Parallel()

	const linkURL = "https://zaplink.example.com/extend-then-launch"
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(true, true, nil)
	mockUserDB.On("GetZapLinkCache", linkURL).
		Return("**playtime.extend:1h?profile=switch-abc||**launch:/games/game.rom", nil)
	mockUserDB.On("UpdateZapLinkCache", mock.Anything, mock.Anything).Return(nil).Maybe()
	db := &database.Database{UserDB: mockUserDB}

	_, err := RunCommand(
		t.Context(),
		mocks.NewMockPlatform(),
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{Source: tokens.SourceReader},
		zapscript.Command{Name: "launch", Args: []string{linkURL}},
		1,
		0,
		db,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.ErrorIs(t, err, ErrExtendNotAlone)
}

// TestRunCommandAppliesZapLinkForNonRemoteSource pins that every other
// token source still goes through ZapLink resolution as before. The
// remote-source skip in RunCommand must not become a blanket skip.
// TestRunCommandZapLinkTrustFollowsTheOwnedAnswer pins that a link body runs
// untrusted unless a credentialed link service vouched for it as the user's
// own, in which case it runs trusted like a card the user wrote.
func TestRunCommandZapLinkTrustFollowsTheOwnedAnswer(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	var sendHeader atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", MIMEZaparooZapScript)
		if sendHeader.Load() {
			w.Header().Set(HeaderZaparooOwned, "1")
		}
		// A command skipped by its own condition answers with the trust it
		// would have run under, without running anything.
		_, _ = w.Write([]byte("**input.keyboard:a?when=false"))
	}))
	defer server.Close()
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "zpd1_test"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", server.URL).Return(true, true, nil)
	mockUserDB.On("UpdateZapLinkCache", server.URL+"/c1", mock.Anything).Return(nil)
	db := &database.Database{UserDB: mockUserDB}
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	run := func() platforms.CmdResult {
		result, err := RunCommand(
			t.Context(), mockPlatform, &config.Instance{}, playlists.PlaylistController{},
			tokens.Token{Source: tokens.SourceReader},
			zapscript.Command{Name: "launch", Args: []string{server.URL + "/c1"}},
			1, 0, db, &RunCommandOptions{}, &zapscript.ArgExprEnv{},
		)
		require.NoError(t, err)
		return result
	}
	assert.True(t, run().Unsafe, "a link body runs untrusted by default")
	sendHeader.Store(true)
	assert.False(t, run().Unsafe, "a link the account vouched for runs trusted")
}

func TestRunCommandAppliesZapLinkForNonRemoteSource(t *testing.T) {
	t.Parallel()

	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(false, true, nil)
	db := &database.Database{UserDB: mockUserDB}
	mockPlatform := mocks.NewMockPlatform()

	_, err := RunCommand(
		t.Context(),
		mockPlatform,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{Source: tokens.SourceReader},
		zapscript.Command{
			Name: "zzz-test-nonexistent-command",
			Args: []string{"https://zaplink.example.com/resolves-through-cache"},
		},
		1,
		0,
		db,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown command")
	mockUserDB.AssertCalled(t, "GetZapLinkHost", "https://zaplink.example.com")
}

// ownedLinkServer answers every request as a credentialed link service that
// vouches for the link, and registers the credential it is sent.
func ownedLinkServer(t *testing.T, body string) (link string, db *database.Database) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", MIMEZaparooZapScript)
		w.Header().Set(HeaderZaparooOwned, "1")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "zpd1_test"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	db, cleanup := testhelpers.NewTestDatabase(t)
	t.Cleanup(cleanup)
	require.NoError(t, db.UserDB.UpdateZapLinkHost(server.URL, 1))
	return server.URL + "/c1", db
}

// TestRunCommandOwnedZapLinkNeverRestoresTrust pins that the owned answer is
// one-way. It keeps a tap the user made trusted; it never makes trusted a
// token that was already untrusted, such as an item of somebody else's deck
// that names the user's own card. Owning a script says who wrote it, not who
// chose to run it.
func TestRunCommandOwnedZapLinkNeverRestoresTrust(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	link, db := ownedLinkServer(t, "**input.keyboard:a?when=false")
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	run := func(token tokens.Token) platforms.CmdResult {
		result, err := RunCommand(
			t.Context(), mockPlatform, &config.Instance{}, playlists.PlaylistController{}, token,
			zapscript.Command{Name: "launch", Args: []string{link}},
			1, 0, db, &RunCommandOptions{}, &zapscript.ArgExprEnv{},
		)
		require.NoError(t, err)
		return result
	}
	assert.False(t, run(tokens.Token{Source: tokens.SourceReader}).Unsafe,
		"the user's own tap on their own card runs trusted")
	assert.True(t, run(tokens.Token{Source: tokens.SourcePlaylist, Unsafe: true}).Unsafe,
		"an untrusted token stays untrusted whoever owns the link it names")
}

// TestRunCommandOwnedDeckZapLinkPlaysAsServed pins that a playlist the
// account vouched for runs trusted as it was served, and is not kept as a
// read-only copy beside the deck the user already holds.
func TestRunCommandOwnedDeckZapLinkPlaysAsServed(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	link, db := ownedLinkServer(t,
		`**playlist.open:{"id":"ZON-LHM6N9T8","name":"Mine","items":[{"name":"A","zapscript":"**input.keyboard:a"}]}`)

	queue := make(chan *playlists.Playlist, 1)
	result, err := RunCommand(
		t.Context(), newPlaylistTestPlatform(), &config.Instance{},
		playlists.PlaylistController{Queue: queue},
		tokens.Token{Source: tokens.SourceReader},
		zapscript.Command{Name: "launch", Args: []string{link}},
		1, 0, db, &RunCommandOptions{}, &zapscript.ArgExprEnv{},
	)
	require.NoError(t, err)
	assert.False(t, result.Unsafe)

	pls := <-queue
	assert.Equal(t, "ZON-LHM6N9T8", pls.ID)
	assert.Empty(t, pls.DeckID, "the served playlist runs as served")
	assert.False(t, pls.Unsafe, "the user's own deck runs its items trusted")
	all, err := db.UserDB.ListDecks()
	require.NoError(t, err)
	assert.Empty(t, all, "no read-only copy of the user's own deck is kept")
}

// A ZapLink that serves a plain stream URL keeps that URL's query string,
// the way the same URL written on a card does.
func TestRunCommandZapLinkStreamURLKeepsItsQuery(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	stream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(stream.Close)
	want := stream.URL + "/live?id=station"
	link, db := ownedLinkServer(t, want)

	pl := newPlaylistTestPlatform()
	pl.On("LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()
	_, err := RunCommand(
		t.Context(), pl, &config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{Source: tokens.SourceReader},
		zapscript.Command{Name: "launch", Args: []string{link}},
		1, 0, db, &RunCommandOptions{LauncherManager: state.NewLauncherManager()}, &zapscript.ArgExprEnv{},
	)
	require.NoError(t, err)
	assert.Equal(t, []string{want}, pl.GetLaunchedMedia())
}

// TestRunCommandZapLinkCannotWidenTokenPolicy is the point of the bound: a
// remote operation may launch a ZapLink, so the link's host chooses the
// command that actually runs. Without the bound travelling on the token, one
// hop would turn a three-verb remote allowlist into the whole ZapScript
// language, with the script coming from whatever host the caller named.
func TestRunCommandZapLinkCannotWidenTokenPolicy(t *testing.T) {
	t.Parallel()

	const linkURL = "https://zaplink.example.com/resolves-to-execute"
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(true, true, nil)
	mockUserDB.On("GetZapLinkCache", linkURL).Return("**execute:rm -rf /", nil)
	mockUserDB.On("UpdateZapLinkCache", mock.Anything, mock.Anything).Return(nil).Maybe()
	db := &database.Database{UserDB: mockUserDB}

	_, err := RunCommand(
		t.Context(),
		mocks.NewMockPlatform(),
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{
			Source:          tokens.SourceRemote,
			AllowedCommands: tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch),
		},
		zapscript.Command{Name: zapscript.ZapScriptCmdLaunch, Args: []string{linkURL}},
		1,
		0,
		db,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.ErrorIs(t, err, ErrCommandNotPermitted)
}

// TestRunCommandZapLinkInsidePolicyIsNotRefused is the other half: a link
// that resolves to a command the token already had is not blocked by the
// bound. It still fails for its own reasons — there is no such media here —
// but never with ErrCommandNotPermitted.
func TestRunCommandZapLinkInsidePolicyIsNotRefused(t *testing.T) {
	t.Parallel()

	const linkURL = "https://zaplink.example.com/resolves-to-launch"
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(true, true, nil)
	mockUserDB.On("GetZapLinkCache", linkURL).Return("**launch:/games/nothing-here.rom", nil)
	mockUserDB.On("UpdateZapLinkCache", mock.Anything, mock.Anything).Return(nil).Maybe()
	db := &database.Database{UserDB: mockUserDB}

	_, err := RunCommand(
		t.Context(),
		mocks.NewMockPlatform(),
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{
			Source:          tokens.SourceRemote,
			AllowedCommands: tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch),
		},
		zapscript.Command{Name: zapscript.ZapScriptCmdLaunch, Args: []string{linkURL}},
		1,
		0,
		db,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	assert.NotErrorIs(t, err, ErrCommandNotPermitted)
}

// deliveryPlatform is a platform a download-and-install launch can run
// against: the launch path asks it for launchers and root dirs, and the
// installer puts the file under its data directory.
func deliveryPlatform(t *testing.T) (pl *mocks.MockPlatform, dataDir string) {
	t.Helper()

	dataDir = t.TempDir()
	pl = mocks.NewMockPlatform()
	pl.On("ID").Return("test").Maybe()
	pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	pl.On("RootDirs", mock.Anything).Return([]string{}).Maybe()
	pl.On("Settings").Return(platforms.Settings{DataDir: dataDir}).Maybe()
	pl.On("LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()
	return pl, dataDir
}

// deliveryServer serves one ROM at /media/<name> and reports whether it was
// asked for. It stands in for the media CDN a delivery card points at.
func deliveryServer(t *testing.T, name string) (url string, hit *atomic.Bool) {
	t.Helper()

	var fetched atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetched.Store(true)
		_, _ = w.Write([]byte("ROMDATA"))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/media/" + name, &fetched
}

// runLinkBody resolves a ZapLink whose body is the caller's, through the
// offline cache so no link server is needed, and runs what it resolved to.
func runLinkBody(t *testing.T, pl platforms.Platform, token *tokens.Token, body string) error {
	t.Helper()

	const linkURL = "https://zaplink.example.com/resolves-to-body"
	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(true, true, nil)
	mockUserDB.On("GetZapLinkCache", linkURL).Return(body, nil)
	mockUserDB.On("UpdateZapLinkCache", mock.Anything, mock.Anything).Return(nil).Maybe()

	_, err := RunCommand(
		t.Context(),
		pl,
		&config.Instance{},
		playlists.PlaylistController{},
		*token,
		zapscript.Command{Name: zapscript.ZapScriptCmdLaunch, Args: []string{linkURL}},
		1,
		0,
		&database.Database{UserDB: mockUserDB},
		&RunCommandOptions{LauncherManager: state.NewLauncherManager()},
		&zapscript.ArgExprEnv{},
	)
	return err
}

// TestRunCommandBoundedTokenInstallsFromResolvedCardLink is the delivery
// feature on the remote path. A Zaparoo Online card link resolves to a bare
// media URL with a system, exactly as zpr.au serves one, and the device has to
// fetch it and keep it. The bound is over command names; it never had any
// business deciding that a launch value may not be a URL.
func TestRunCommandBoundedTokenInstallsFromResolvedCardLink(t *testing.T) {
	t.Parallel()

	pl, dataDir := deliveryPlatform(t)
	mediaURL, fetched := deliveryServer(t, "Downfall.rom")

	_ = runLinkBody(t, pl,
		&tokens.Token{
			Source:          tokens.SourceRemote,
			AllowedCommands: tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch),
		},
		mediaURL+"?system=Genesis",
	)

	assert.True(t, fetched.Load(), "the card's media was never fetched")
	assert.FileExists(t, filepath.Join(dataDir, "media", "Genesis", "Downfall.rom"))
}

// TestRunCommandBoundedPlaylistItemInstalls is the deck half, and the case
// that was broken outright: a deck link resolves to a served playlist whose
// every item is a bare media URL, and each item re-enters later as its own
// bounded token. Refusing a URL there refused the whole deck.
func TestRunCommandBoundedPlaylistItemInstalls(t *testing.T) {
	t.Parallel()

	pl, dataDir := deliveryPlatform(t)
	mediaURL, fetched := deliveryServer(t, "Biopede.rom")

	mockUserDB := &testhelpers.MockUserDBI{}
	mockUserDB.On("GetZapLinkHost", mock.Anything).Return(false, true, nil).Maybe()

	// What launchPlaylistMedia builds for one item of a bounded playlist.
	item, err := zapscript.NewParser(mediaURL + "?system=Genesis").ParseScript()
	require.NoError(t, err)
	require.Len(t, item.Cmds, 1)

	_, _ = RunCommand(
		t.Context(),
		pl,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{
			Source:          tokens.SourcePlaylist,
			AllowedCommands: tokens.NewCommandPolicy(zapscript.ZapScriptCmdLaunch),
		},
		item.Cmds[0],
		1,
		0,
		&database.Database{UserDB: mockUserDB},
		&RunCommandOptions{LauncherManager: state.NewLauncherManager()},
		&zapscript.ArgExprEnv{},
	)

	assert.True(t, fetched.Load(), "the deck item's media was never fetched")
	assert.FileExists(t, filepath.Join(dataDir, "media", "Genesis", "Biopede.rom"))
}

// TestRunCommandBoundedTokenAllowsArgumentlessCommand pins that the bound
// copes with a command that has no argument at all. stop is in every bound a
// card link runs under and takes none.
func TestRunCommandBoundedTokenAllowsArgumentlessCommand(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	pl.On("ReturnToMenu").Return(nil).Maybe()
	pl.On("StopActiveLauncher").Return(nil).Maybe()

	_, err := RunCommand(
		t.Context(),
		pl,
		&config.Instance{},
		playlists.PlaylistController{},
		tokens.Token{
			Source: tokens.SourceRemote,
			AllowedCommands: tokens.NewCommandPolicy(
				zapscript.ZapScriptCmdLaunch, zapscript.ZapScriptCmdStop),
		},
		zapscript.Command{Name: zapscript.ZapScriptCmdStop},
		1,
		0,
		nil,
		&RunCommandOptions{},
		&zapscript.ArgExprEnv{},
	)

	require.NoError(t, err)
}

func TestIsExpectedRunError_LaunchRepairError(t *testing.T) {
	t.Parallel()
	repair := platforms.NewLaunchRepairErrorWithReason(
		platforms.LaunchRepairLauncherComponentMissing, nil, "the MiSTer core NDS is not installed",
	)
	wrapped := fmt.Errorf("launch media: error launching: failed to launch: %w", repair)
	assert.True(t, IsExpectedRunError(wrapped))
}

func TestIsExpectedRunError_Nil(t *testing.T) {
	t.Parallel()
	assert.False(t, IsExpectedRunError(nil))
}

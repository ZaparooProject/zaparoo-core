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
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type launcherDiagnosticDeniedFS struct{ afero.Fs }

func (launcherDiagnosticDeniedFS) Stat(string) (os.FileInfo, error) {
	return nil, os.ErrPermission
}

func TestLauncherStartDiagnostics(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	dir := filepath.Join("private", "working")
	require.NoError(t, fs.MkdirAll(dir, 0o700))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dir, "program"), nil, 0o700))
	cmd := &exec.Cmd{Path: "program", Dir: dir}
	fields := launcherStartDiagnostics(fs, cmd, os.ErrNotExist)
	assert.Equal(t, map[string]string{
		"executable_lookup": "resolved", "executable_file": "present",
		"working_directory": "present", "launch_cause": "unresolved",
	}, fields)

	cmd.Path = "missing"
	assert.Equal(t, "missing", launcherStartDiagnostics(fs, cmd, os.ErrNotExist)["executable_file"])
	cmd.Dir = filepath.Join("missing", "directory")
	assert.Equal(t, "missing", launcherStartDiagnostics(fs, cmd, os.ErrNotExist)["working_directory"])
	cmd.Err = exec.ErrNotFound
	fields = launcherStartDiagnostics(fs, cmd, exec.ErrNotFound)
	assert.Equal(t, "failed", fields["executable_lookup"])
	assert.Equal(t, "not_checked", fields["executable_file"])
	assert.Nil(t, launcherStartDiagnostics(fs, cmd, os.ErrPermission))
	assert.Nil(t, launcherStartDiagnostics(fs, cmd, errors.New("no such file or directory")))

	cmd.Err = nil
	cmd.Dir = dir
	cmd.Path = "."
	assert.Equal(t, "wrong_type", launcherStartDiagnostics(fs, cmd, os.ErrNotExist)["executable_file"])
	fields = launcherStartDiagnostics(launcherDiagnosticDeniedFS{fs},
		&exec.Cmd{Path: "../outside", Dir: "."}, os.ErrNotExist)
	assert.Equal(t, "inspection_failed", fields["executable_file"])
}

func TestParseLifecycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected platforms.LauncherLifecycle
	}{
		{
			name:     "empty string defaults to blocking",
			input:    "",
			expected: platforms.LifecycleBlocking,
		},
		{
			name:     "blocking returns blocking",
			input:    "blocking",
			expected: platforms.LifecycleBlocking,
		},
		{
			name:     "background returns fire and forget",
			input:    "background",
			expected: platforms.LifecycleFireAndForget,
		},
		{
			name:     "Background (uppercase) returns fire and forget",
			input:    "Background",
			expected: platforms.LifecycleFireAndForget,
		},
		{
			name:     "BACKGROUND (all caps) returns fire and forget",
			input:    "BACKGROUND",
			expected: platforms.LifecycleFireAndForget,
		},
		{
			name:     "unknown value defaults to blocking",
			input:    "invalid",
			expected: platforms.LifecycleBlocking,
		},
		{
			name:     "tracked is not supported, defaults to blocking",
			input:    "tracked",
			expected: platforms.LifecycleBlocking,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := parseLifecycle(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestParseCustomLaunchers_NewFields(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	// Use t.TempDir() so paths are absolute on all platforms (including Windows)
	absDir := t.TempDir()
	mediaDir := filepath.Join(absDir, "media", "videos")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:         "TestLauncher",
			Execute:    "echo [[media_path]]",
			MediaDirs:  []string{mediaDir},
			FileExts:   []string{".mp4", ".mkv"},
			Groups:     []string{"Video", "MediaPlayers"},
			Schemes:    []string{"test", "mytest"},
			Restricted: true,
			Lifecycle:  "background",
		},
		{
			ID:        "BlockingLauncher",
			Execute:   "vlc [[media_path]]",
			Lifecycle: "blocking",
		},
		{
			ID:        "DefaultLifecycleLauncher",
			Execute:   "mpv [[media_path]]",
			Lifecycle: "", // empty should default to blocking
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	assert.Len(t, launchers, 3)

	// Test first launcher with all new fields
	launcher1 := launchers[0]
	assert.Equal(t, "TestLauncher", launcher1.ID)
	assert.Equal(t, []string{"Video", "MediaPlayers"}, launcher1.Groups)
	assert.Equal(t, []string{"test", "mytest"}, launcher1.Schemes)
	assert.True(t, launcher1.AllowListOnly)
	assert.Equal(t, platforms.LifecycleFireAndForget, launcher1.Lifecycle)
	assert.Equal(t, []string{mediaDir}, launcher1.Folders)
	assert.Equal(t, []string{".mp4", ".mkv"}, launcher1.Extensions)

	// Test second launcher with blocking lifecycle
	launcher2 := launchers[1]
	assert.Equal(t, "BlockingLauncher", launcher2.ID)
	assert.Equal(t, platforms.LifecycleBlocking, launcher2.Lifecycle)

	// Test third launcher with default (empty) lifecycle
	launcher3 := launchers[2]
	assert.Equal(t, "DefaultLifecycleLauncher", launcher3.ID)
	assert.Equal(t, platforms.LifecycleBlocking, launcher3.Lifecycle)
}

func TestParseCustomLaunchers_IncludesCommandVirtualSystemsAndSkipsNativeBackends(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	customLaunchers := []config.LaunchersCustom{
		{ID: "Command", Execute: "echo test"},
		{
			ID: "CommandVirtual", Kind: config.CustomLauncherKindVirtualSystem,
			Backend: config.CustomLauncherBackendCommand, Name: "Command Virtual",
			Category: "Other", Execute: "echo test",
		},
		{
			ID: "MisterSNES", Backend: config.CustomLauncherBackendMisterCore,
			System: "SNES", LoadPath: "_Console/SNES",
		},
		{
			ID: "MisterOtherArduboy", Kind: config.CustomLauncherKindVirtualSystem,
			Backend: config.CustomLauncherBackendMisterCore, Name: "Arduboy",
			Category: "Handheld", LoadPath: "_Other/Arduboy",
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	require.Len(t, launchers, 2)
	assert.Equal(t, "Command", launchers[0].ID)
	assert.Equal(t, "CommandVirtual", launchers[1].ID)
}

// A custom launcher cannot claim the scheme of host-granted media, in any
// case; its other schemes are kept.
func TestParseCustomLaunchers_IgnoresReservedSourceScheme(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	launchers := ParseCustomLaunchers(mockPlatform, []config.LaunchersCustom{
		{ID: "Mixed", Execute: "echo [[media_path]]", Schemes: []string{"mine", "source", "SOURCE"}},
		{ID: "OnlySource", Execute: "echo [[media_path]]", Schemes: []string{"source"}},
	})

	require.Len(t, launchers, 2)
	assert.Equal(t, []string{"mine"}, launchers[0].Schemes)
	assert.Empty(t, launchers[1].Schemes)
}

func TestParseCustomLaunchers_EmptyGroups(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:      "NoGroupsLauncher",
			Execute: "echo test",
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	assert.Len(t, launchers, 1)
	assert.Nil(t, launchers[0].Groups)
	assert.Nil(t, launchers[0].Schemes)
	assert.False(t, launchers[0].AllowListOnly) // maps from Restricted field
}

func TestParseCustomLaunchers_SkipsUnknownSystem(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:      "GoodLauncher",
			System:  "SNES",
			Execute: "echo good",
		},
		{
			ID:      "BadSystemLauncher",
			System:  "NonExistentSystem12345",
			Execute: "echo bad",
		},
		{
			ID:      "NoSystemLauncher",
			Execute: "echo nosystem",
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	// The launcher with the unknown system should be skipped
	assert.Len(t, launchers, 2)
	assert.Equal(t, "GoodLauncher", launchers[0].ID)
	assert.Equal(t, "SNES", launchers[0].SystemID)
	assert.Equal(t, "NoSystemLauncher", launchers[1].ID)
	assert.Empty(t, launchers[1].SystemID)
}

func TestParseCustomLaunchers_AllUnknownSystems(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:      "BadLauncher1",
			System:  "FakeSystem1",
			Execute: "echo bad1",
		},
		{
			ID:      "BadLauncher2",
			System:  "FakeSystem2",
			Execute: "echo bad2",
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)
	assert.Empty(t, launchers)
}

func TestParseCustomLaunchers_AbsolutePathWithSystemID(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	// Use t.TempDir() so paths are absolute on all platforms (including Windows)
	absDir := t.TempDir()
	romsDir := filepath.Join(absDir, "emulation", "roms", "ps2")
	gamesDir := filepath.Join(absDir, "mnt", "games", "ps2")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:        "ps2-custom",
			System:    "PS2",
			Execute:   "pcsx2 [[media_path]]",
			MediaDirs: []string{romsDir, gamesDir},
			FileExts:  []string{"iso", ".bin", "MDF", " .chd "},
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	require.Len(t, launchers, 1)
	l := launchers[0]

	assert.Equal(t, "ps2-custom", l.ID)
	assert.Equal(t, "PS2", l.SystemID, "SystemID should be the canonical ID from LookupSystem")
	assert.Equal(t, []string{romsDir, gamesDir}, l.Folders,
		"MediaDirs should map directly to Folders")
	assert.Equal(t, []string{".iso", ".bin", ".mdf", ".chd"}, l.Extensions,
		"FileExts should be dot-prefixed and lowercased")
	assert.NotNil(t, l.Launch, "Launch function should be set")
}

func TestParseCustomLaunchers_EmptyExecuteLeavesLaunchNil(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:        "movies",
			System:    "Video",
			MediaDirs: []string{"movies"},
			FileExts:  []string{".mp4", ".mkv"},
			// Execute intentionally empty — platform provides launch func
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)

	require.Len(t, launchers, 1)
	l := launchers[0]

	assert.Equal(t, "movies", l.ID)
	assert.Equal(t, "Video", l.SystemID)
	assert.Equal(t, []string{filepath.Join(ExeDir(), "movies")}, l.Folders)
	assert.Equal(t, []string{".mp4", ".mkv"}, l.Extensions)
	assert.Nil(t, l.Launch, "Launch should be nil when Execute is empty")
	assert.Nil(t, l.BuildLaunchCommand, "BuildLaunchCommand should be nil when Execute is empty")
	assert.True(t, l.ScanOnly, "an entry with no execute only widens its system's media")
}

func TestParseCustomLaunchers_BuildLaunchCommandDescribesExecute(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	launchers := ParseCustomLaunchers(mockPlatform, []config.LaunchersCustom{{
		ID:      "DolphinFixed",
		System:  "GameCube",
		Execute: `zaparoo-test-dolphin -b -e "[[media_path]]"`,
	}})
	require.Len(t, launchers, 1)
	require.NotNil(t, launchers[0].BuildLaunchCommand)
	require.NotNil(t, launchers[0].Launch)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	mediaPath := "roms/gc/Some Game (USA).rvz"
	spec, err := launchers[0].BuildLaunchCommand(cfg, mediaPath, nil)
	require.NoError(t, err)

	assert.Equal(t, "zaparoo-test-dolphin", spec.Executable)
	assert.Equal(t, []string{"-b", "-e", mediaPath}, spec.Args)
	assert.Equal(t, ExeDir(), spec.Dir)
	require.Len(t, spec.Env, 1, "Env holds only the variables Core adds")
	key, value, found := strings.Cut(spec.Env[0], "=")
	require.True(t, found)
	assert.Equal(t, "ZAPAROO_ENVIRONMENT", key)
	var env map[string]any
	require.NoError(t, json.Unmarshal([]byte(value), &env))
	assert.Equal(t, mediaPath, env["media_path"])
	assert.Equal(t, "GameCube", env["system_id"])
	assert.Equal(t, "DolphinFixed", env["launcher_id"])
}

//nolint:paralleltest // Sets PATH for the whole process.
func TestParseCustomLaunchers_BuildLaunchCommandResolvesBareNameInPATH(t *testing.T) {
	binDir := t.TempDir()
	name := "zaparoo-test-emulator"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	toolPath := filepath.Join(binDir, name)
	require.NoError(t, os.WriteFile(toolPath, []byte("#!/bin/sh\n"), 0o755)) //nolint:gosec // test executable
	t.Setenv("PATH", binDir)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	launchers := ParseCustomLaunchers(mockPlatform, []config.LaunchersCustom{
		{ID: "Bare", Execute: name + " [[media_path]]"},
		{ID: "Missing", Execute: "zaparoo-missing-emulator [[media_path]]"},
	})
	require.Len(t, launchers, 2)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	spec, err := launchers[0].BuildLaunchCommand(cfg, "game.rom", nil)
	require.NoError(t, err)
	assert.Equal(t, toolPath, spec.Executable)
	assert.Equal(t, []string{"game.rom"}, spec.Args)

	spec, err = launchers[1].BuildLaunchCommand(cfg, "game.rom", nil)
	require.NoError(t, err)
	assert.Equal(t, "zaparoo-missing-emulator", spec.Executable,
		"a name not found in PATH is left for the start to report")
}

func TestFilterConflictingLaunchers(t *testing.T) {
	t.Parallel()

	builtIn := []platforms.Launcher{
		{ID: "NES", SystemID: "NES", Folders: []string{"NES"}, Extensions: []string{".nes"}},
		{ID: "SNES", SystemID: "SNES", Folders: []string{"SNES"}, Extensions: []string{".sfc"}},
	}
	custom := []platforms.Launcher{
		{ID: "nes", SystemID: "NES", Folders: []string{"/games/famicom"}},
		{ID: "Famicom", SystemID: "NES", Folders: []string{"/games/famicom"}},
	}

	kept := FilterConflictingLaunchers(custom, builtIn)

	require.Len(t, kept, 1, "the entry colliding with a built-in ID is dropped")
	assert.Equal(t, "Famicom", kept[0].ID)
}

func TestCombineParsedLaunchers_KeepsBuiltInOnConflict(t *testing.T) {
	t.Parallel()

	builtIn := []platforms.Launcher{
		{ID: "NES", SystemID: "NES", Folders: []string{"NES"}, Extensions: []string{".nes"}},
	}
	custom := []platforms.Launcher{
		{ID: "NES", SystemID: "NES", Folders: []string{"/games/famicom"}},
	}

	combined := CombineParsedLaunchers(custom, builtIn)

	require.Len(t, combined, 1)
	assert.Equal(t, []string{"NES"}, combined[0].Folders,
		"the built-in launcher survives, not the custom entry shadowing it")
}

func TestParseCustomLaunchers_LaunchLogsArgvAndFailsOnMissingBinary(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	customLaunchers := []config.LaunchersCustom{
		{
			ID:      "TestExec",
			Execute: "nonexistent-binary-zaparoo-test [[media_path]]",
		},
	}

	launchers := ParseCustomLaunchers(mockPlatform, customLaunchers)
	require.Len(t, launchers, 1)

	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	// Calling Launch hits the argv log line then fails at cmd.Start because the
	// binary does not exist. The error confirms we reached the execution path.
	_, err = launchers[0].Launch(cfg, filepath.Join("some", "game.bin"), nil)
	assert.Error(t, err, "expected error for nonexistent binary")
}

func TestFormatExtensions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "empty list",
			input:    []string{},
			expected: []string{},
		},
		{
			name:     "extensions with dots",
			input:    []string{".mp4", ".mkv"},
			expected: []string{".mp4", ".mkv"},
		},
		{
			name:     "extensions without dots",
			input:    []string{"mp4", "mkv"},
			expected: []string{".mp4", ".mkv"},
		},
		{
			name:     "mixed extensions",
			input:    []string{".mp4", "mkv", ".AVI"},
			expected: []string{".mp4", ".mkv", ".avi"},
		},
		{
			name:     "empty strings are filtered",
			input:    []string{".mp4", "", ".mkv"},
			expected: []string{".mp4", ".mkv"},
		},
		{
			name:     "whitespace is trimmed",
			input:    []string{" .mp4 ", " mkv "},
			expected: []string{".mp4", ".mkv"},
		},
		{
			name:     "whitespace-only strings are filtered",
			input:    []string{".mp4", " ", "\t", ".mkv"},
			expected: []string{".mp4", ".mkv"},
		},
		{
			name:     "uppercase converted to lowercase",
			input:    []string{".MP4", ".MKV", ".AVI"},
			expected: []string{".mp4", ".mkv", ".avi"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := formatExtensions(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestCustomLauncherMissingExecutableIsUnavailable verifies a custom launcher
// whose program is not installed is the user's setup, logged at Warn and
// reported as an unavailable launcher, while other start failures stay errors.
func TestCustomLauncherMissingExecutableIsUnavailable(t *testing.T) {
	// Replaces the global logger; keep it and its subtests serial.
	notExecutable := filepath.Join(t.TempDir(), "launcher-script")
	require.NoError(t, os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o600))

	for _, tc := range []struct {
		name        string
		execute     string
		level       string
		unavailable bool
		skipWindows bool
	}{
		{name: "not on PATH", execute: "nonexistent-binary-zaparoo-test", level: "warn", unavailable: true},
		{
			name:        "absolute path missing",
			execute:     `"` + filepath.Join(t.TempDir(), "missing-launcher") + `"`,
			level:       "warn",
			unavailable: true,
		},
		{
			name: "exists but cannot run", execute: `"` + notExecutable + `"`,
			level: "error", unavailable: false, skipWindows: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skipWindows && runtime.GOOS == "windows" {
				t.Skip("file mode does not control execution on Windows")
			}
			var buf bytes.Buffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
			t.Cleanup(func() { log.Logger = originalLogger })

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("ID").Return("test")
			launchers := ParseCustomLaunchers(mockPlatform, []config.LaunchersCustom{
				{ID: "TestExec", Execute: tc.execute + " [[media_path]]"},
			})
			require.Len(t, launchers, 1)
			cfg, err := config.NewConfig(t.TempDir(), config.Values{})
			require.NoError(t, err)
			buf.Reset()

			_, err = launchers[0].Launch(cfg, filepath.Join("some", "game.bin"), nil)

			require.Error(t, err)
			assert.Equal(t, tc.unavailable, errors.Is(err, platforms.ErrLauncherUnavailable))
			var entry map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
			assert.Equal(t, tc.level, entry["level"])
			assert.Contains(t, entry["message"], "error running custom launcher")
		})
	}
}

// A file name is one argument however the template quotes it: an apostrophe
// used to fail as an unclosed quote, and spaces split an unquoted path.
func TestParseCustomLaunchers_MediaPathStaysOneArgument(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)

	mediaPath := `roms/amiga/The Bard's "Tale".mgl`
	tests := []struct {
		execute string
		want    []string
	}{
		{execute: "zaparoo-test-emu [[media_path]]", want: []string{mediaPath}},
		{execute: `zaparoo-test-emu "[[media_path]]"`, want: []string{mediaPath}},
		{execute: `zaparoo-test-emu '[[ media_path ]]'`, want: []string{mediaPath}},
		{execute: `zaparoo-test-emu --rom="[[media_path]]" -f`, want: []string{"--rom=" + mediaPath, "-f"}},
		{execute: `zaparoo-test-emu "a b" [[system_id]]`, want: []string{"a b", "Amiga"}},
		{execute: `zaparoo-test-emu ^[[media_path]]`, want: []string{"[[media_path]]"}},
		{execute: `zaparoo-test-emu ^^[[media_path]]`, want: []string{"^" + mediaPath}},
		{execute: `zaparoo-test-emu __ZAPAROO_MEDIA_PATH__`, want: []string{"__ZAPAROO_MEDIA_PATH__"}},
	}
	for _, tc := range tests {
		launchers := ParseCustomLaunchers(mockPlatform, []config.LaunchersCustom{{
			ID: "Custom", System: "Amiga", Execute: tc.execute,
		}})
		require.Len(t, launchers, 1)

		spec, err := launchers[0].BuildLaunchCommand(cfg, mediaPath, nil)
		require.NoError(t, err, tc.execute)
		assert.Equal(t, tc.want, spec.Args, tc.execute)
	}
}

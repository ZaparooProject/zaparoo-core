//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package steamtracker

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fixtures"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformIntegrationPreservesShortcutActiveMedia(t *testing.T) {
	t.Parallel()

	if strconv.IntSize < 64 {
		t.Skip("the process tracker represents App IDs as int")
	}
	appID := uint32(3873367041)
	launched := &models.ActiveMedia{
		Path:    "steam://16635984766532845568/Shortcut%20Title",
		Name:    "Shortcut Title",
		MediaID: 42,
	}
	active := launched
	integration := &PlatformIntegration{
		activeMedia:    func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
		activeGames:    make(map[int]int),
	}

	integration.onGameStart(int(appID), 100, "/games/shortcut")
	require.NotNil(t, active)
	assert.Equal(t, launched.Name, active.Name)
	assert.Same(t, launched, active)

	integration.onGameStop(int(appID), 100)
	assert.Nil(t, active)
	assert.Empty(t, integration.activeGames)
}

func shortcutIntegration(
	t *testing.T,
	fs afero.Fs,
	active **models.ActiveMedia,
) *PlatformIntegration {
	t.Helper()
	steamRoot := filepath.Join(string(filepath.Separator), "test-steam")
	path := filepath.Join(steamRoot, "userdata", "123", "config", "shortcuts.vdf")
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, afero.WriteFile(fs, path, fixtures.BuildShortcutsVDF([]fixtures.TestShortcut{{
		AppID: 3315164281, AppName: "Shortcut: A Game", Exe: `"/games/shortcut"`,
	}}), 0o600))
	return &PlatformIntegration{
		steamRoot:      steamRoot,
		shortcuts:      steam.NewShortcutLookup(fs),
		activeMedia:    func() *models.ActiveMedia { return *active },
		setActiveMedia: func(media *models.ActiveMedia) { *active = media },
		activeGames:    make(map[int]int),
	}
}

func TestPlatformIntegrationPublishesIndexedShortcutPath(t *testing.T) {
	t.Parallel()

	if strconv.IntSize < 64 {
		t.Skip("the process tracker represents App IDs as int")
	}
	var active *models.ActiveMedia
	integration := shortcutIntegration(t, afero.NewMemMapFs(), &active)

	integration.onGameStart(3315164281, 100, "/games/shortcut")
	require.NotNil(t, active)
	assert.Equal(t, "Shortcut: A Game", active.Name)
	assert.Equal(t, "steam://14238522167795908608/Shortcut:%20A%20Game", active.Path)
}

// hookFS runs onOpen before every open, so a test can change state while
// the tracker is in the middle of a shortcut lookup.
type hookFS struct {
	afero.Fs
	onOpen func()
}

func (f hookFS) Open(name string) (afero.File, error) {
	f.onOpen()
	file, err := f.Fs.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	return file, nil
}

func TestPlatformIntegrationKeepsMediaStartedDuringLookup(t *testing.T) {
	t.Parallel()

	if strconv.IntSize < 64 {
		t.Skip("the process tracker represents App IDs as int")
	}
	previous := &models.ActiveMedia{Path: "roms/snes/Previous.sfc", Name: "Previous"}
	newer := &models.ActiveMedia{Path: "roms/snes/Newer.sfc", Name: "Newer"}
	active := previous
	fs := hookFS{Fs: afero.NewMemMapFs(), onOpen: func() {}}
	integration := shortcutIntegration(t, fs.Fs, &active)
	fs.onOpen = func() { active = newer }
	integration.shortcuts = steam.NewShortcutLookup(fs)

	integration.onGameStart(3315164281, 100, "/games/shortcut")

	assert.Same(t, newer, active)
}

func TestPlatformIntegrationPublishesAfterMediaEndsDuringLookup(t *testing.T) {
	t.Parallel()

	if strconv.IntSize < 64 {
		t.Skip("the process tracker represents App IDs as int")
	}
	active := &models.ActiveMedia{Path: "roms/snes/Previous.sfc", Name: "Previous"}
	fs := hookFS{Fs: afero.NewMemMapFs(), onOpen: func() {}}
	integration := shortcutIntegration(t, fs.Fs, &active)
	fs.onOpen = func() { active = nil }
	integration.shortcuts = steam.NewShortcutLookup(fs)

	integration.onGameStart(3315164281, 100, "/games/shortcut")

	require.NotNil(t, active)
	assert.Equal(t, "Shortcut: A Game", active.Name)
}

func TestPlatformIntegrationOnGameStopPreservesOtherActiveMedia(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{Path: "steam://123"}
	expectedActive := active
	cleared := false
	integration := &PlatformIntegration{
		activeMedia: func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) {
			cleared = media == nil
			active = media
		},
		activeGames: map[int]int{456: 10},
	}

	integration.onGameStop(456, 10)

	assert.False(t, cleared)
	assert.Same(t, expectedActive, active)
	assert.Empty(t, integration.activeGames)
}

func TestPlatformIntegrationOnGameStopClearsOwnedActiveMedia(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{Path: "steam://123"}
	integration := &PlatformIntegration{
		activeMedia: func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) {
			active = media
		},
		activeGames: map[int]int{123: 10},
	}

	integration.onGameStop(123, 10)

	assert.Nil(t, active)
	assert.Empty(t, integration.activeGames)
}

func TestPlatformIntegrationOnGameStopIgnoresStalePID(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{Path: "steam://123"}
	integration := &PlatformIntegration{
		activeMedia:    func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
		activeGames:    map[int]int{123: 20},
	}

	integration.onGameStop(123, 10)

	assert.Equal(t, 20, integration.activeGames[123])
	assert.NotNil(t, active)
}

func TestPlatformIntegrationPublishActiveMediaIfActive(t *testing.T) {
	t.Parallel()

	var active *models.ActiveMedia
	integration := &PlatformIntegration{
		activeMedia:    func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
		activeGames:    map[int]int{123: 456},
	}
	expected := &models.ActiveMedia{Path: "steam://123"}

	assert.False(t, integration.publishActiveMediaIfActive(123, 457, nil, expected))
	assert.Nil(t, active)
	assert.True(t, integration.publishActiveMediaIfActive(123, 456, nil, expected))
	assert.Same(t, expected, active)

	newer := &models.ActiveMedia{Path: "steam://789"}
	active = newer
	assert.False(t, integration.publishActiveMediaIfActive(123, 456, expected, expected))
	assert.Same(t, newer, active)
}

func TestPlatformIntegrationGameIsActive(t *testing.T) {
	t.Parallel()

	integration := &PlatformIntegration{
		activeGames: map[int]int{123: 456},
	}

	assert.True(t, integration.gameIsActive(123, 456))
	assert.False(t, integration.gameIsActive(123, 457))
	assert.False(t, integration.gameIsActive(456, 123))
}

func TestPlatformIntegrationTracksSteamReaperForStop(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		// Wait releases the goroutine CommandContext starts to watch the
		// context; without it that goroutine outlives the test.
		_ = cmd.Wait()
	})

	base := linuxbase.NewBase(platformids.SteamOS)
	integration := &PlatformIntegration{
		base:        base,
		activeMedia: func() *models.ActiveMedia { return &models.ActiveMedia{Path: "steam://123"} },
		activeGames: make(map[int]int),
	}

	integration.onGameStart(123, cmd.Process.Pid, "/game")
	require.NoError(t, base.StopActiveLauncher(platforms.StopForPreemption))

	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(cmd.Process.Pid, 0), syscall.ESRCH)
	}, time.Second, 10*time.Millisecond)
}

// A Steam game that starts after a stop meant for it is declined by Core, so
// nothing is published for it. The tracker must stop it rather than leave it
// running with Core reporting nothing active.
func TestPlatformIntegrationStopsGameCoreDeclined(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, cmd.Start())
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	base := linuxbase.NewBase(platformids.SteamOS)
	integration := &PlatformIntegration{
		base:           base,
		activeMedia:    func() *models.ActiveMedia { return nil },
		setActiveMedia: func(*models.ActiveMedia) {}, // Core declines it
		activeGames:    make(map[int]int),
	}

	integration.onGameStart(123, cmd.Process.Pid, "/game")

	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the declined Steam game was left running")
	}
}

// Media Core accepted is tracked as before, not stopped.
func TestPlatformIntegrationLeavesPublishedGameRunning(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	var published *models.ActiveMedia
	integration := &PlatformIntegration{
		base:           linuxbase.NewBase(platformids.SteamOS),
		activeMedia:    func() *models.ActiveMedia { return published },
		setActiveMedia: func(media *models.ActiveMedia) { published = media },
		activeGames:    make(map[int]int),
	}

	integration.onGameStart(123, cmd.Process.Pid, "/game")

	require.NotNil(t, published)
	assert.NoError(t, syscall.Kill(cmd.Process.Pid, 0))
}

func TestPlatformIntegrationForgetsReaperAfterNormalExit(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sleep", "30")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		// Wait releases the goroutine CommandContext starts to watch the
		// context; without it that goroutine outlives the test.
		_ = cmd.Wait()
	})

	base := linuxbase.NewBase(platformids.SteamOS)
	integration := &PlatformIntegration{
		base:           base,
		activeMedia:    func() *models.ActiveMedia { return &models.ActiveMedia{Path: "steam://123"} },
		setActiveMedia: func(*models.ActiveMedia) {},
		activeGames:    make(map[int]int),
	}

	integration.onGameStart(123, cmd.Process.Pid, "/game")
	integration.onGameStop(123, cmd.Process.Pid)
	require.NoError(t, base.StopActiveLauncher(platforms.StopForPreemption))

	assert.NoError(t, syscall.Kill(cmd.Process.Pid, 0))
}

// Detection and host registration arrive in either order. Core restarting
// underneath a frontend that is already running detects the frontend as a
// Steam game first, and only learns it is the launch host when it registers a
// moment later. Left as it is, the user's own launcher sits in their play
// history and Resume points back at it.
func TestForgetIgnoredGamesDropsAGameThatTurnsOutToBeTheHost(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{Path: "steam://789"}
	integration := &PlatformIntegration{
		activeMedia:    func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
		activeGames:    map[int]int{789: 4242, 111: 5150},
	}

	// The host turns out to live in 4242's tree, and nothing else does.
	integration.IgnoreProcessTree(func(reaperPID int) bool { return reaperPID == 4242 })
	integration.ForgetIgnoredGames()

	assert.Nil(t, active, "ActiveMedia pointing at the host must be cleared")
	assert.Equal(t, map[int]int{111: 5150}, integration.activeGames,
		"only the host's game is forgotten")
}

// Someone else's game stays put even when it is the active one.
func TestForgetIgnoredGamesLeavesRealMediaAlone(t *testing.T) {
	t.Parallel()

	active := &models.ActiveMedia{Path: "steam://111"}
	expected := active
	integration := &PlatformIntegration{
		activeMedia:    func() *models.ActiveMedia { return active },
		setActiveMedia: func(media *models.ActiveMedia) { active = media },
		activeGames:    map[int]int{789: 4242, 111: 5150},
	}

	integration.IgnoreProcessTree(func(reaperPID int) bool { return reaperPID == 4242 })
	integration.ForgetIgnoredGames()

	assert.Same(t, expected, active)
	assert.Equal(t, map[int]int{111: 5150}, integration.activeGames)
}

// With no predicate installed there is nothing to reconsider.
func TestForgetIgnoredGamesIsANoopWithoutAPredicate(t *testing.T) {
	t.Parallel()

	integration := &PlatformIntegration{activeGames: map[int]int{789: 4242}}

	integration.ForgetIgnoredGames()

	assert.Equal(t, map[int]int{789: 4242}, integration.activeGames)
}

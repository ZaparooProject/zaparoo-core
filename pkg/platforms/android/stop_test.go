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

package android

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playingPlatform is a platform with a game running over Zaparoo.
func playingPlatform(t *testing.T, host *fakeHost) (platform *Platform, active func() *models.ActiveMedia) {
	t.Helper()
	platform, err := New(platforms.Settings{DataDir: "/data"}, host)
	require.NoError(t, err)
	var media *models.ActiveMedia
	active = func() *models.ActiveMedia { return media }
	require.NoError(t, platform.StartPost(t.Context(), nil, fixedContext{ctx: t.Context()},
		active, func(next *models.ActiveMedia) { media = next }, nil, nil))
	publish := platform.publishLaunch(platform.departures.Load())
	require.NoError(t, platform.leaveMenu(100, func() error { return nil }))
	publish(models.NewActiveMedia("Android", "Android", "android://game", "Game", installedAppsID))
	require.NotNil(t, active())
	return platform, active
}

func TestStopShowsZaparooAndEndsTheActiveMedia(t *testing.T) {
	t.Parallel()
	host := &fakeHost{}
	platform, active := playingPlatform(t, host)
	returns := 0
	platform.SetOnReturnToMenu(func() { returns++ })

	require.NoError(t, platform.StopActiveLauncher(platforms.StopForPreemption))
	assert.Zero(t, host.menus, "the next game comes up over this one")
	assert.NotNil(t, active())

	require.NoError(t, platform.ReturnToMenu())
	assert.Equal(t, 1, host.menus)
	assert.Nil(t, active())
	assert.True(t, platform.AtMenu())

	// Android reports the same return a moment later.
	platform.returnedToMenu(HostReturn{ReturnedElapsedMs: 200})
	assert.Equal(t, 1, returns)

	require.NoError(t, platform.StopActiveLauncher(platforms.StopForMenu))
	assert.Equal(t, 1, host.menus, "nothing is running")
}

func TestStopThatAndroidRefusesLeavesTheGameRunning(t *testing.T) {
	t.Parallel()
	platform, active := playingPlatform(t, &fakeHost{menuErr: &HostError{Reason: FailureForegroundRequired}})
	require.ErrorIs(t, platform.ReturnToMenu(), platforms.ErrStopFailed)
	assert.NotNil(t, active())
	assert.False(t, platform.AtMenu())
}

func TestReturningFromAGameEndsTheActiveMedia(t *testing.T) {
	t.Parallel()
	platform, active := playingPlatform(t, &fakeHost{})
	platform.returnedToMenu(HostReturn{ReturnedElapsedMs: 50})
	assert.NotNil(t, active(), "a return from before the launch")
	platform.returnedToMenu(HostReturn{ReturnedElapsedMs: 200})
	assert.Nil(t, active())
}

func TestReturningLeavesMediaCorePlaysAlone(t *testing.T) {
	t.Parallel()
	platform, active := playingPlatform(t, &fakeHost{})
	song := models.NewActiveMedia("Audio", "Audio", "a.mp3", "A", "NativeAudio")
	platform.publishLaunch(platform.departures.Load())(song)
	platform.returnedToMenu(HostReturn{ReturnedElapsedMs: 200})
	assert.NotNil(t, active())
}

// A game that closes at once can hand the user back before Core has published
// it, and it must not then be shown as running.
func TestLaunchAlreadyReturnedFromIsNotPublished(t *testing.T) {
	t.Parallel()
	platform, active := playingPlatform(t, &fakeHost{})
	require.NoError(t, platform.ReturnToMenu())
	publish := platform.publishLaunch(platform.departures.Load())
	require.NoError(t, platform.leaveMenu(300, func() error { return nil }))
	platform.returnedToMenu(HostReturn{ReturnedElapsedMs: 400})
	publish(models.NewActiveMedia("Android", "Android", "android://game", "Game", installedAppsID))
	assert.Nil(t, active())
}

func TestRecordsHistory(t *testing.T) {
	t.Parallel()
	platform, err := New(platforms.Settings{}, &fakeHost{})
	require.NoError(t, err)
	for _, id := range []string{
		installedAppsID, installedAppsNonGameID, scummVMStandaloneID, "GameNative.Steam", "RetroArch.SNES9x",
	} {
		assert.True(t, platform.RecordsHistory(&models.ActiveMedia{LauncherID: id}), id)
	}
	assert.False(t, platform.RecordsHistory(&models.ActiveMedia{LauncherID: "NativeAudio"}))
	assert.False(t, platform.RecordsHistory(nil))
}

func TestOnlyRetroArchQuitsForNewMedia(t *testing.T) {
	t.Parallel()
	entries, err := loadCatalog()
	require.NoError(t, err)
	for i := range entries {
		definition := &entries[i].definition
		assert.Equal(t, definition.Package == retroArchPackage, definition.QuitsForNewMedia, definition.ID)
	}
}

func TestSetAsleepRunsTheHook(t *testing.T) {
	t.Parallel()
	platform, err := New(platforms.Settings{}, &fakeHost{})
	require.NoError(t, err)
	platform.SetAsleep(true)
	var seen []bool
	platform.SetOnSleepChanged(func(asleep bool) { seen = append(seen, asleep) })
	platform.SetAsleep(true)
	platform.SetAsleep(false)
	assert.Equal(t, []bool{true, false}, seen)
}

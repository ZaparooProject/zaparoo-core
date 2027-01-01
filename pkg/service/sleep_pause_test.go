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

package service

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/stretchr/testify/assert"
)

func sleepTestEnv(t *testing.T, playing bool) (*exitTestEnv, *statefulPlaybackStub, *sleepPause) {
	t.Helper()
	env := setupExitTestEnv(t, "")
	pm := &statefulPlaybackStub{playing: map[string]bool{mediaslot.Background: playing}}
	env.svc.PlaybackManager = pm
	return env, pm, newSleepPause(env.svc)
}

func TestSleepPausesBackgroundMusicUntilTheDeviceWakes(t *testing.T) {
	t.Parallel()
	env, pm, sleep := sleepTestEnv(t, true)
	sleep.changed(true)
	sleep.changed(true)
	assert.False(t, pm.playing[mediaslot.Background])
	sleep.changed(false)
	assert.True(t, pm.playing[mediaslot.Background])
	assert.False(t, env.svc.State.BackgroundAutoPaused())
}

func TestWakingLeavesMusicTheUserPausedAlone(t *testing.T) {
	t.Parallel()
	_, pm, sleep := sleepTestEnv(t, false)
	sleep.changed(true)
	sleep.changed(false)
	assert.False(t, pm.playing[mediaslot.Background])
}

func TestWakingIntoAGameLeavesMusicPausedForIt(t *testing.T) {
	t.Parallel()
	env, pm, sleep := sleepTestEnv(t, false)
	env.setNESMediaRunning()
	env.svc.State.SetBackgroundAutoPaused(true)
	sleep.changed(true)
	sleep.changed(false)
	assert.False(t, pm.playing[mediaslot.Background])
	assert.True(t, env.svc.State.BackgroundAutoPaused(), "the end of the game still resumes it")
}

func TestMusicPlayingOverAGameComesBackWithIt(t *testing.T) {
	t.Parallel()
	env, pm, sleep := sleepTestEnv(t, true)
	env.setNESMediaRunning()
	sleep.changed(true)
	assert.False(t, pm.playing[mediaslot.Background])
	sleep.changed(false)
	assert.True(t, pm.playing[mediaslot.Background])
}

func TestGameStartedWhileAsleepKeepsMusicPaused(t *testing.T) {
	t.Parallel()
	env, pm, sleep := sleepTestEnv(t, true)
	sleep.changed(true)
	env.setNESMediaRunning()
	sleep.changed(false)
	assert.False(t, pm.playing[mediaslot.Background])
	assert.True(t, env.svc.State.BackgroundAutoPaused())
}

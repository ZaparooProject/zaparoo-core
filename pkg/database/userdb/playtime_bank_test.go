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

package userdb

import (
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addPlay records one play of a game. A zero playSec leaves the row open, as
// a game still being played is.
func addPlay(
	t *testing.T,
	db *UserDB,
	start time.Time,
	path string,
	playSec int,
	profileID *string,
	source string,
) int64 {
	t.Helper()
	entry := &database.MediaHistoryEntry{
		StartTime:     start,
		SystemID:      "SNES",
		SystemName:    "Super Nintendo",
		MediaPath:     path,
		MediaName:     path,
		LauncherID:    "test",
		CreatedAt:     start,
		UpdatedAt:     start,
		ProfileID:     profileID,
		SessionSource: source,
	}
	dbid, err := db.AddMediaHistory(entry)
	require.NoError(t, err)
	if playSec > 0 {
		require.NoError(t, db.CloseMediaHistory(dbid, start.Add(time.Duration(playSec)*time.Second), playSec))
	}
	return dbid
}

func TestCountMediaLaunchesForDay(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	now := time.Now()
	year, month, day := now.Date()
	dayStart := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
	kid := "kid"
	other := "other"

	// Yesterday's play is not today's launch.
	addPlay(t, db, dayStart.Add(-time.Hour), "snes/a.sfc", 60, &kid, "")
	// a, a again straight after (a restart), b, then a again: three games.
	addPlay(t, db, dayStart.Add(1*time.Hour), "snes/a.sfc", 60, &kid, "")
	addPlay(t, db, dayStart.Add(2*time.Hour), "snes/a.sfc", 60, &kid, "")
	addPlay(t, db, dayStart.Add(3*time.Hour), "snes/b.sfc", 60, &kid, "")
	// A game still running counts as started.
	addPlay(t, db, dayStart.Add(4*time.Hour), "snes/a.sfc", 0, &kid, "")
	// A session pieced together from another program's events is not a
	// launch Core made.
	addPlay(t, db, dayStart.Add(5*time.Hour), "snes/c.sfc", 60, &kid, "foreground_events")
	// Another profile's game.
	addPlay(t, db, dayStart.Add(6*time.Hour), "snes/d.sfc", 60, &other, "")

	count, err := db.CountMediaLaunchesForDay(dayStart, &kid)
	require.NoError(t, err)
	assert.Equal(t, 3, count, "a restart of the same game counts once")

	count, err = db.CountMediaLaunchesForDay(dayStart, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, count, "the shared profile counts every profile's games")
}

func TestSumMediaPlayTimeAfter(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	start := time.Now().Add(-time.Hour)
	kid := "kid"
	other := "other"

	first := addPlay(t, db, start, "snes/a.sfc", 60, &kid, "")
	second := addPlay(t, db, start.Add(time.Minute), "snes/b.sfc", 120, &other, "")
	running := addPlay(t, db, start.Add(2*time.Minute), "snes/c.sfc", 0, &kid, "")
	addPlay(t, db, start.Add(3*time.Minute), "snes/d.sfc", 30, &kid, "")

	playSec, last, err := db.SumMediaPlayTimeAfter(0, &kid)
	require.NoError(t, err)
	assert.Equal(t, int64(60), playSec, "the sum stops at the game still being played")
	assert.Equal(t, first, last)

	playSec, last, err = db.SumMediaPlayTimeAfter(0, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(180), playSec, "the device scope covers every profile")
	assert.Equal(t, second, last)

	require.NoError(t, db.CloseMediaHistory(running, start.Add(3*time.Minute), 45))
	playSec, last, err = db.SumMediaPlayTimeAfter(first, &kid)
	require.NoError(t, err)
	assert.Equal(t, int64(75), playSec, "once finished, the game and those after it are covered")
	assert.Greater(t, last, running)

	playSec, after, err := db.SumMediaPlayTimeAfter(last, &kid)
	require.NoError(t, err)
	assert.Equal(t, int64(0), playSec)
	assert.Equal(t, last, after, "nothing new leaves the checkpoint where it was")
}

func TestLastFinishedMediaHistoryDBID(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	last, err := db.LastFinishedMediaHistoryDBID()
	require.NoError(t, err)
	assert.Equal(t, int64(0), last)

	start := time.Now().Add(-time.Hour)
	finished := addPlay(t, db, start, "snes/a.sfc", 60, nil, "")
	addPlay(t, db, start.Add(time.Minute), "snes/b.sfc", 0, nil, "")

	last, err = db.LastFinishedMediaHistoryDBID()
	require.NoError(t, err)
	assert.Equal(t, finished, last, "a game still being played is left out")
}

func TestPlaytimeBank_SaveGetListAndProfileDelete(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	_, found, err := db.GetPlaytimeBank("")
	require.NoError(t, err)
	assert.False(t, found)

	profile := &database.Profile{
		ProfileID: "kid",
		Name:      "Kid",
		Role:      "member",
		SwitchID:  "switch-kid",
		CreatedAt: 1,
		UpdatedAt: 1,
	}
	require.NoError(t, db.CreateProfile(profile))
	// The first profile is always an admin; a second admin lets the kid's
	// profile be deleted.
	require.NoError(t, db.CreateProfile(&database.Profile{
		ProfileID: "parent", Name: "Parent", Role: "admin", SwitchID: "switch-parent",
		CreatedAt: 2, UpdatedAt: 2,
	}))

	shared := database.PlaytimeBank{ProfileID: "", BalanceSec: 600, CheckpointDBID: 3, UpdatedAt: 10}
	kid := database.PlaytimeBank{
		ProfileID: "kid", BalanceSec: 1800, CheckpointDBID: 7, LastDepositDay: "2026-12-20", UpdatedAt: 10,
	}
	require.NoError(t, db.SavePlaytimeBank(&shared))
	require.NoError(t, db.SavePlaytimeBank(&kid))

	kid.BalanceSec = 1200
	require.NoError(t, db.SavePlaytimeBank(&kid))

	got, found, err := db.GetPlaytimeBank("kid")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, kid, got, "a second save replaces the first")

	banks, err := db.ListPlaytimeBanks()
	require.NoError(t, err)
	assert.Equal(t, []database.PlaytimeBank{shared, kid}, banks)

	require.NoError(t, db.DeleteProfile("kid"))
	_, found, err = db.GetPlaytimeBank("kid")
	require.NoError(t, err)
	assert.False(t, found, "a deleted profile's bank goes with it")
}

func TestProfile_BankAndLaunchOverridesRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	bankOn := true
	deposit := "30m"
	bankMax := "3h"
	launches := 4
	p := &database.Profile{
		ProfileID:   "kid",
		Name:        "Kid",
		Role:        "admin",
		SwitchID:    "switch-kid",
		BankEnabled: &bankOn,
		BankDeposit: &deposit,
		BankMax:     &bankMax,
		LaunchLimit: &launches,
		CreatedAt:   1,
		UpdatedAt:   1,
	}
	require.NoError(t, db.CreateProfile(p))

	got, err := db.GetProfile("kid")
	require.NoError(t, err)
	require.NotNil(t, got.BankEnabled)
	assert.True(t, *got.BankEnabled)
	assert.Equal(t, &deposit, got.BankDeposit)
	assert.Equal(t, &bankMax, got.BankMax)
	assert.Equal(t, &launches, got.LaunchLimit)

	got.BankEnabled = nil
	got.BankDeposit = nil
	got.BankMax = nil
	none := 0
	got.LaunchLimit = &none
	require.NoError(t, db.UpdateProfile(got))

	updated, err := db.GetProfile("kid")
	require.NoError(t, err)
	assert.Nil(t, updated.BankEnabled, "a cleared override inherits again")
	assert.Nil(t, updated.BankDeposit)
	assert.Nil(t, updated.BankMax)
	require.NotNil(t, updated.LaunchLimit)
	assert.Equal(t, 0, *updated.LaunchLimit, "an explicit 0 is kept as no limit")
}

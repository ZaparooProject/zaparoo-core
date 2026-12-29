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

package artwork_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/artwork"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func statsSource(userDB *testhelpers.MockUserDBI, profile *models.ActiveProfile) *artwork.Source {
	return artwork.New(nil, nil, &database.Database{UserDB: userDB},
		func() *models.ActiveProfile { return profile })
}

func TestPlayStatsCountsTheRunningSessionOnce(t *testing.T) {
	t.Parallel()

	started := time.Now()
	for _, tt := range []struct {
		lastPlayed time.Time
		name       string
		path       string
		want       int
	}{
		{name: "running session not in history yet", path: "/a", lastPlayed: started.Add(-time.Hour), want: 5},
		{name: "running session already counted", path: "/a", lastPlayed: started.Truncate(time.Second), want: 4},
		{name: "first play", path: "/new", lastPlayed: started.Add(-time.Hour), want: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			userDB := testhelpers.NewMockUserDBI()
			userDB.On("GetMediaPlayTotals", mock.Anything, "p1", mock.Anything, mock.Anything, mock.Anything).
				Return([]database.MediaPlayTotal{
					{SystemID: "NES", MediaPath: "/a", SessionCount: 9, LastPlayedAt: started},
					{SystemID: "SNES", MediaPath: "/a", SessionCount: 4, LastPlayedAt: tt.lastPlayed},
				}, nil)
			userDB.On("SumMediaPlayTimeForDayByProfile", mock.Anything, "p1").Return(int64(3600), nil)

			source := statsSource(userDB, &models.ActiveProfile{ProfileID: "p1", Name: "Sam"})
			stats, err := source.PlayStats(t.Context(), "SNES", tt.path, started)
			require.NoError(t, err)
			assert.Equal(t, tt.want, stats.PlayCount)
			assert.Equal(t, "Sam", stats.Player)
			require.NotNil(t, stats.Today)
			assert.InDelta(t, time.Hour.Seconds(), stats.Today.Seconds(), 5)
		})
	}
}

func TestPlayStatsWithoutAProfile(t *testing.T) {
	t.Parallel()

	userDB := testhelpers.NewMockUserDBI()
	userDB.On("GetMediaPlayTotals", mock.Anything, "", mock.Anything, mock.Anything, mock.Anything).
		Return([]database.MediaPlayTotal{}, nil)
	userDB.On("SumMediaPlayTimeForDay", mock.Anything).Return(int64(60), nil)

	stats, err := statsSource(userDB, nil).PlayStats(t.Context(), "SNES", "/a", time.Now())
	require.NoError(t, err)
	assert.Empty(t, stats.Player)
	assert.Equal(t, 1, stats.PlayCount)
	require.NotNil(t, stats.Today)

	// A clock that was not set when the game started cannot say what today is.
	stats, err = statsSource(userDB, nil).PlayStats(t.Context(), "SNES", "/a", time.Unix(60, 0))
	require.NoError(t, err)
	assert.Nil(t, stats.Today)
}

func TestPlayStatsCountsOnlyTodaysPartOfALongSession(t *testing.T) {
	t.Parallel()

	userDB := testhelpers.NewMockUserDBI()
	userDB.On("SumMediaPlayTimeForDay", mock.Anything).Return(int64(0), nil)
	now := time.Now()
	stats, err := statsSource(userDB, nil).PlayStats(t.Context(), "SNES", "/a", now.Add(-48*time.Hour))
	require.NoError(t, err)
	require.NotNil(t, stats.Today)
	assert.LessOrEqual(t, *stats.Today, 25*time.Hour)
}

func TestPlayStatsReportsDatabaseErrors(t *testing.T) {
	t.Parallel()

	totalsFail := testhelpers.NewMockUserDBI()
	totalsFail.On("GetMediaPlayTotals", mock.Anything, "", mock.Anything, mock.Anything, mock.Anything).
		Return(nil, errors.New("locked"))
	_, err := statsSource(totalsFail, nil).PlayStats(t.Context(), "SNES", "/a", time.Now())
	require.Error(t, err)
	_, err = statsSource(totalsFail, nil).RecentMedia(t.Context(), 6)
	require.Error(t, err)

	sumFails := testhelpers.NewMockUserDBI()
	sumFails.On("SumMediaPlayTimeForDay", mock.Anything).Return(int64(0), errors.New("locked"))
	_, err = statsSource(sumFails, nil).PlayStats(t.Context(), "SNES", "/a", time.Now())
	require.Error(t, err)
}

func TestRecentMediaIsTheActiveProfilesOwn(t *testing.T) {
	t.Parallel()

	userDB := testhelpers.NewMockUserDBI()
	userDB.On("GetMediaPlayTotals", mock.Anything, "p1", mock.Anything, 0, 6).
		Return([]database.MediaPlayTotal{{SystemID: "SNES", MediaPath: "/b"}, {SystemID: "NES", MediaPath: "/a"}}, nil)

	source := statsSource(userDB, &models.ActiveProfile{ProfileID: "p1"})
	recent, err := source.RecentMedia(t.Context(), 6)
	require.NoError(t, err)
	assert.Equal(t, []readers.MediaRef{{SystemID: "SNES", Path: "/b"}, {SystemID: "NES", Path: "/a"}}, recent)

	empty, err := artwork.New(nil, nil, nil, nil).RecentMedia(t.Context(), 6)
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestDetailsOfUnknownMediaAreEmpty(t *testing.T) {
	t.Parallel()

	source, _ := newSource(t, nil)
	for _, system := range []string{"", "no-such-system"} {
		details, err := source.Details(t.Context(), system, "/games/missing.rom")
		require.NoError(t, err)
		assert.Equal(t, &readers.MediaDetails{}, details)
	}
}

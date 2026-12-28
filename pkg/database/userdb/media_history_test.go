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
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	testsqlmock "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSqlAddMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	entry := &database.MediaHistoryEntry{
		ID:             "test-uuid",
		StartTime:      now,
		SystemID:       "nes",
		SystemName:     "Nintendo Entertainment System",
		MediaPath:      "/games/mario.nes",
		MediaName:      "Super Mario Bros.",
		LauncherID:     "retroarch",
		PlayTime:       0,
		BootUUID:       "test-boot-uuid",
		MonotonicStart: 12345,
		DurationSec:    0,
		WallDuration:   0,
		TimeSkewFlag:   false,
		ClockReliable:  true,
		ClockSource:    helpers.ClockSourceSystem,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	expectedDBID := int64(42)
	mock.ExpectPrepare(`INSERT INTO MediaHistory.*VALUES`).
		ExpectExec().
		WithArgs(
			entry.ID,
			entry.StartTime.Unix(),
			entry.SystemID,
			entry.SystemName,
			entry.MediaPath,
			entry.MediaName,
			entry.LauncherID,
			entry.PlayTime,
			entry.BootUUID,
			entry.MonotonicStart,
			entry.DurationSec,
			entry.WallDuration,
			entry.TimeSkewFlag,
			entry.ClockReliable,
			entry.ClockSource,
			entry.CreatedAt.Unix(),
			entry.UpdatedAt.Unix(),
			nil,
			nil,
			database.EncodeTagStrings(entry.Tags),
			"",
			0,
			"active_media",
			"unspecified",
		).
		WillReturnResult(sqlmock.NewResult(expectedDBID, 1))

	dbid, err := sqlAddMediaHistory(context.Background(), db, entry)
	require.NoError(t, err)
	assert.Equal(t, expectedDBID, dbid)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlAddMediaHistory_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	entry := &database.MediaHistoryEntry{
		ID:             "test-uuid",
		StartTime:      now,
		SystemID:       "nes",
		SystemName:     "Nintendo Entertainment System",
		MediaPath:      "/games/mario.nes",
		MediaName:      "Super Mario Bros.",
		LauncherID:     "retroarch",
		PlayTime:       0,
		BootUUID:       "test-boot-uuid",
		MonotonicStart: 12345,
		DurationSec:    0,
		WallDuration:   0,
		TimeSkewFlag:   false,
		ClockReliable:  true,
		ClockSource:    helpers.ClockSourceSystem,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	mock.ExpectPrepare(`INSERT INTO MediaHistory.*VALUES`).
		ExpectExec().
		WithArgs(
			entry.ID,
			entry.StartTime.Unix(),
			entry.SystemID,
			entry.SystemName,
			entry.MediaPath,
			entry.MediaName,
			entry.LauncherID,
			entry.PlayTime,
			entry.BootUUID,
			entry.MonotonicStart,
			entry.DurationSec,
			entry.WallDuration,
			entry.TimeSkewFlag,
			entry.ClockReliable,
			entry.ClockSource,
			entry.CreatedAt.Unix(),
			entry.UpdatedAt.Unix(),
			nil,
			nil,
			database.EncodeTagStrings(entry.Tags),
			"",
			0,
			"active_media",
			"unspecified",
		).
		WillReturnError(sqlmock.ErrCancelled)

	dbid, err := sqlAddMediaHistory(context.Background(), db, entry)
	require.Error(t, err)
	assert.Equal(t, int64(0), dbid)
	assert.Contains(t, err.Error(), "failed to execute media history insert")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlUpdateMediaHistoryTime_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dbid := int64(42)
	playTime := 300 // 5 minutes

	mock.ExpectPrepare(`UPDATE MediaHistory SET PlayTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(playTime, playTime, sqlmock.AnyArg(), dbid).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = sqlUpdateMediaHistoryTime(context.Background(), db, dbid, playTime)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlUpdateMediaHistoryTime_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dbid := int64(42)
	playTime := 300

	mock.ExpectPrepare(`UPDATE MediaHistory SET PlayTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(playTime, playTime, sqlmock.AnyArg(), dbid).
		WillReturnError(sqlmock.ErrCancelled)

	err = sqlUpdateMediaHistoryTime(context.Background(), db, dbid, playTime)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to execute media history time update")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlUpdateMediaHistoryIdentity(t *testing.T) {
	t.Parallel()

	identity := database.MediaIdentity{
		MediaType:              "Game",
		CanonicalSystemID:      "SNES",
		DisplayName:            "Indexed Name",
		CoreSlug:               "indexedname",
		ObservationFingerprint: "sha256:test",
		Tags: []database.MediaIdentityTag{
			{Type: "region", Value: "us", Role: database.MediaIdentityTagRoleIdentity},
			{Type: "year", Value: "1990", Role: database.MediaIdentityTagRoleIdentity},
		},
		PolicyVersion: database.CurrentMediaIdentityPolicyVersion,
	}
	tests := []struct {
		execErr error
		name    string
	}{
		{name: "success"},
		{name: "database error", execErr: sqlmock.ErrCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, mockDB, err := testsqlmock.NewSQLMock()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			expectation := mockDB.ExpectExec(
				`UPDATE MediaHistory SET MediaName = COALESCE\(\?, MediaName\), Tags = \?, MediaIdentity = \?, `+
					`MediaIdentityPolicyVersion = \?, UpdatedAt = MAX\(\?, UpdatedAt \+ 1\), `+
					`SyncedAt = NULL WHERE DBID = \?.*MediaIdentityPolicyVersion < \?`,
			).WithArgs(
				identity.DisplayName,
				database.EncodeTagStrings(identity.LegacyTags()),
				database.EncodeMediaIdentity(&identity),
				identity.PolicyVersion,
				sqlmock.AnyArg(),
				int64(42),
				identity.PolicyVersion,
				identity.PolicyVersion,
			)
			if tt.execErr != nil {
				expectation.WillReturnError(tt.execErr)
			} else {
				expectation.WillReturnResult(sqlmock.NewResult(0, 1))
			}

			updated, updateErr := sqlUpdateMediaHistoryIdentity(context.Background(), db, 42, &identity)
			if tt.execErr != nil {
				require.Error(t, updateErr)
				assert.Contains(t, updateErr.Error(), "failed to execute media history identity update")
				assert.False(t, updated)
			} else {
				require.NoError(t, updateErr)
				assert.True(t, updated)
			}
			assert.NoError(t, mockDB.ExpectationsWereMet())
		})
	}
}

// A nil identity would otherwise blank MediaName and Tags while stamping a
// policy version, so the row reads as snapshotted with nothing in it.
func TestSqlUpdateMediaHistoryIdentity_RejectsNilIdentity(t *testing.T) {
	t.Parallel()
	db, mockDB, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	updated, err := sqlUpdateMediaHistoryIdentity(context.Background(), db, 42, nil)
	require.Error(t, err)
	assert.False(t, updated)
	assert.NoError(t, mockDB.ExpectationsWereMet(), "no statement may reach the database")
}

// A driver that cannot report affected rows must not be read as "row already
// current": the sweep would take that as a clean skip and stamp its marker
// over history it never enriched.
func TestSqlUpdateMediaHistoryIdentity_ReportsUncountableUpdate(t *testing.T) {
	t.Parallel()
	db, mockDB, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockDB.ExpectExec(`UPDATE MediaHistory SET MediaName`).
		WillReturnResult(sqlmock.NewErrorResult(sqlmock.ErrCancelled))

	identity := database.MediaIdentity{
		MediaType: "Game", CanonicalSystemID: "SNES", DisplayName: "Game",
		CoreSlug: "game", ObservationFingerprint: "sha256:test",
		PolicyVersion: database.CurrentMediaIdentityPolicyVersion,
	}
	updated, err := sqlUpdateMediaHistoryIdentity(context.Background(), db, 42, &identity)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to count media history identity update")
	assert.False(t, updated)
	assert.NoError(t, mockDB.ExpectationsWereMet())
}

func TestSqlUpdateMediaHistoryIdentityAndPath(t *testing.T) {
	t.Parallel()

	canonicalPath := filepath.Join("_Arcade", "Pooyan.mra")
	identity := database.MediaIdentity{
		MediaType:              "Arcade",
		CanonicalSystemID:      "Arcade",
		DisplayName:            "Pooyan",
		CoreSlug:               "pooyan",
		ObservationFingerprint: "sha256:test",
		Tags: []database.MediaIdentityTag{
			{Type: "region", Value: "us", Role: database.MediaIdentityTagRoleIdentity},
		},
		PolicyVersion: database.CurrentMediaIdentityPolicyVersion,
	}
	tests := []struct {
		execErr error
		name    string
	}{
		{name: "success"},
		{name: "database error", execErr: sqlmock.ErrCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, mockDB, err := testsqlmock.NewSQLMock()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			expectation := mockDB.ExpectExec(
				`UPDATE MediaHistory SET MediaPath = \?, MediaName = COALESCE\(\?, MediaName\), Tags = \?, `+
					`MediaIdentity = \?, MediaIdentityPolicyVersion = \?, UpdatedAt = MAX\(\?, UpdatedAt \+ 1\), `+
					`SyncedAt = NULL WHERE DBID = \?.*MediaIdentityPolicyVersion < \?`,
			).WithArgs(
				canonicalPath,
				identity.DisplayName,
				database.EncodeTagStrings(identity.LegacyTags()),
				database.EncodeMediaIdentity(&identity),
				identity.PolicyVersion,
				sqlmock.AnyArg(),
				int64(40),
				identity.PolicyVersion,
				identity.PolicyVersion,
				canonicalPath,
			)
			if tt.execErr != nil {
				expectation.WillReturnError(tt.execErr)
			} else {
				expectation.WillReturnResult(sqlmock.NewResult(0, 1))
			}

			updated, updateErr := sqlUpdateMediaHistoryIdentityAndPath(
				context.Background(), db, 40, canonicalPath, &identity,
			)
			if tt.execErr != nil {
				require.Error(t, updateErr)
				assert.Contains(t, updateErr.Error(), "failed to execute media history identity and path update")
				assert.False(t, updated)
			} else {
				require.NoError(t, updateErr)
				assert.True(t, updated)
			}
			assert.NoError(t, mockDB.ExpectationsWereMet())
		})
	}
}

func TestSqlUpdateMediaHistoryIdentityAndPath_RejectsNilIdentity(t *testing.T) {
	t.Parallel()
	db, mockDB, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	updated, err := sqlUpdateMediaHistoryIdentityAndPath(context.Background(), db, 40, "path.mra", nil)
	require.Error(t, err)
	assert.False(t, updated)
	assert.NoError(t, mockDB.ExpectationsWereMet(), "no statement may reach the database")
}

// An empty path would otherwise blank MediaPath on the row it is meant to
// correct, leaving the enriched session unlaunchable and unidentifiable.
func TestSqlUpdateMediaHistoryIdentityAndPath_RejectsEmptyPath(t *testing.T) {
	t.Parallel()
	db, mockDB, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	identity := database.MediaIdentity{
		MediaType: "Arcade", CanonicalSystemID: "Arcade", DisplayName: "Pooyan",
		CoreSlug: "pooyan", ObservationFingerprint: "sha256:test",
		PolicyVersion: database.CurrentMediaIdentityPolicyVersion,
	}
	updated, err := sqlUpdateMediaHistoryIdentityAndPath(context.Background(), db, 40, "", &identity)
	require.Error(t, err)
	assert.False(t, updated)
	assert.NoError(t, mockDB.ExpectationsWereMet(), "no statement may reach the database")
}

func TestSqlCloseMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dbid := int64(42)
	endTime := time.Now()
	playTime := 600 // 10 minutes

	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(endTime.Unix(), playTime, playTime, sqlmock.AnyArg(), endTime.Unix(), dbid).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = sqlCloseMediaHistory(context.Background(), db, dbid, endTime, playTime)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCloseMediaHistory_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dbid := int64(42)
	endTime := time.Now()
	playTime := 600

	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(endTime.Unix(), playTime, playTime, sqlmock.AnyArg(), endTime.Unix(), dbid).
		WillReturnError(sqlmock.ErrCancelled)

	err = sqlCloseMediaHistory(context.Background(), db, dbid, endTime, playTime)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to execute media history close")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCloseMediaHistory_MarksCorruption(t *testing.T) {
	t.Parallel()
	sqlDB, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	endTime := time.Now()
	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(endTime.Unix(), 600, 600, sqlmock.AnyArg(), endTime.Unix(), int64(42)).
		WillReturnError(errors.New("database disk image is malformed"))

	dataDir := t.TempDir()
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{DataDir: dataDir})
	dbPath := filepath.Join(dataDir, config.UserDbFile)
	db := &UserDB{ctx: t.Context(), pl: pl}
	db.sql.Store(sqlDB)

	err = db.CloseMediaHistory(42, endTime, 600)
	require.Error(t, err)
	_, markerErr := os.Stat(database.CorruptMarkerPath(dbPath))
	require.NoError(t, markerErr)
	pl.AssertExpectations(t)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCloseMediaHistory_DoesNotMarkOrdinaryError(t *testing.T) {
	t.Parallel()
	sqlDB, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	endTime := time.Now()
	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE DBID`).
		ExpectExec().
		WithArgs(endTime.Unix(), 600, 600, sqlmock.AnyArg(), endTime.Unix(), int64(42)).
		WillReturnError(errors.New("storage unavailable"))

	db := &UserDB{ctx: t.Context()}
	db.sql.Store(sqlDB)

	err = db.CloseMediaHistory(42, endTime, 600)
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var lastID int64
	limit := 10
	now := time.Now()
	startTime := now.Add(-1 * time.Hour).Unix()
	endTime := now.Unix()

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	}).
		AddRow(
			int64(1), "uuid-1", startTime, endTime, "nes", "Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "mario.nes"),
			"Super Mario Bros.", "retroarch", 3600,
			"boot-1", int64(1000), 3600, 3600, false,
			true, "system", startTime, startTime, nil, nil, `["region:us"]`, "", "active_media", "unspecified",
		).
		AddRow(
			int64(2), "uuid-2", startTime, endTime, "snes", "Super Nintendo",
			filepath.Join(string(filepath.Separator), "games", "zelda.sfc"),
			"The Legend of Zelda", "retroarch", 7200,
			"boot-1", int64(2000), 7200, 7200, false,
			true, "system", startTime, startTime, nil, nil, "", "", "active_media", "unspecified",
		)

	mock.ExpectPrepare(`SELECT.*FROM MediaHistory.*ORDER BY DBID DESC LIMIT`).
		ExpectQuery().
		WithArgs(int64(math.MaxInt64), limit). // lastID=0 becomes math.MaxInt64 in implementation
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, nil, nil, lastID, limit)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Equal(t, int64(1), entries[0].DBID)
	assert.Equal(t, "Super Mario Bros.", entries[0].MediaName)
	assert.Equal(t, 3600, entries[0].PlayTime)
	assert.Equal(t, []string{"region:us"}, entries[0].Tags)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_EmptyResult(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var lastID int64
	limit := 10

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	})

	mock.ExpectPrepare(`SELECT.*FROM MediaHistory.*ORDER BY DBID DESC LIMIT`).
		ExpectQuery().
		WithArgs(int64(math.MaxInt64), limit). // lastID=0 becomes math.MaxInt64 in implementation
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, nil, nil, lastID, limit)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetLatestMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	startTime := time.Unix(1_770_000_000, 0).Unix()
	mediaPath := filepath.ToSlash(filepath.Join("roms", "snes", "game.sfc"))
	rows := sqlmock.NewRows([]string{
		"DBID", "StartTime", "SystemID", "SystemName", "MediaPath", "MediaName", "LauncherID",
	}).AddRow(
		int64(9), startTime, "SNES", "Super Nintendo Entertainment System",
		mediaPath, "Game", "SNES",
	)

	mock.ExpectPrepare(`SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID.*`).
		ExpectQuery().
		WillReturnRows(rows)

	entry, found, err := sqlGetLatestMediaHistory(context.Background(), db)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(9), entry.DBID)
	assert.Equal(t, "SNES", entry.SystemID)
	assert.Equal(t, "Super Nintendo Entertainment System", entry.SystemName)
	assert.Equal(t, "Game", entry.MediaName)
	assert.Equal(t, mediaPath, entry.MediaPath)
	assert.Equal(t, "SNES", entry.LauncherID)
	assert.Equal(t, time.Unix(startTime, 0), entry.StartTime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetLatestMediaHistory_EmptyResult(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rows := sqlmock.NewRows([]string{
		"DBID", "StartTime", "SystemID", "SystemName", "MediaPath", "MediaName", "LauncherID",
	})

	mock.ExpectPrepare(`SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID.*`).
		ExpectQuery().
		WillReturnRows(rows)

	entry, found, err := sqlGetLatestMediaHistory(context.Background(), db)
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, entry)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetLatestMediaHistory_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectPrepare(`SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID.*`).
		WillReturnError(sqlmock.ErrCancelled)

	entry, found, err := sqlGetLatestMediaHistory(context.Background(), db)
	require.Error(t, err)
	assert.False(t, found)
	assert.Empty(t, entry)
	assert.Contains(t, err.Error(), "failed to prepare latest media history query statement")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGetLatestMediaHistory_MarksCorruption(t *testing.T) {
	t.Parallel()
	sqlDB, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	mock.ExpectPrepare(`SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID.*`).
		WillReturnError(errors.New("file is not a database"))

	dataDir := t.TempDir()
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{DataDir: dataDir})
	dbPath := filepath.Join(dataDir, config.UserDbFile)
	db := &UserDB{ctx: t.Context(), pl: pl}
	db.sql.Store(sqlDB)

	_, _, err = db.GetLatestMediaHistory()
	require.Error(t, err)
	_, markerErr := os.Stat(database.CorruptMarkerPath(dbPath))
	require.NoError(t, markerErr)
	pl.AssertExpectations(t)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGetLatestMediaHistory_DoesNotMarkOrdinaryError(t *testing.T) {
	t.Parallel()
	sqlDB, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	mock.ExpectPrepare(`SELECT DBID, StartTime, SystemID, SystemName, MediaPath, MediaName, LauncherID.*`).
		WillReturnError(errors.New("storage unavailable"))

	db := &UserDB{ctx: t.Context()}
	db.sql.Store(sqlDB)

	_, _, err = db.GetLatestMediaHistory()
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var lastID int64
	limit := 10

	mock.ExpectPrepare(`SELECT.*FROM MediaHistory.*ORDER BY DBID DESC LIMIT`).
		WillReturnError(sqlmock.ErrCancelled)

	entries, err := sqlGetMediaHistory(context.Background(), db, nil, nil, lastID, limit)
	require.Error(t, err)
	assert.NotNil(t, entries) // Returns empty slice, not nil
	assert.Empty(t, entries)
	assert.Contains(t, err.Error(), "failed to prepare media history query statement")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_SentinelUsesMaxInt64(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	})

	// Verify that lastID=0 uses math.MaxInt64 as sentinel, not the old MaxInt32
	mock.ExpectPrepare(`SELECT.*FROM MediaHistory.*ORDER BY DBID DESC LIMIT`).
		ExpectQuery().
		WithArgs(int64(math.MaxInt64), 10).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, nil, nil, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_LargeLastID(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Use a lastID larger than math.MaxInt32 to verify int64 handling
	lastID := int64(math.MaxInt32) + 100
	limit := 10

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	}).AddRow(
		int64(math.MaxInt32)+50, "uuid-1", time.Now().Unix(), nil, "nes", "NES",
		filepath.Join(string(filepath.Separator), "games", "mario.nes"), "Mario", "retroarch", 100,
		"boot-1", int64(1000), 100, 100, false,
		true, "system", time.Now().Unix(), time.Now().Unix(), nil, nil, "", "", "active_media", "unspecified",
	)

	mock.ExpectPrepare(`SELECT.*FROM MediaHistory.*ORDER BY DBID DESC LIMIT`).
		ExpectQuery().
		WithArgs(lastID, limit).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, nil, nil, lastID, limit)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, int64(math.MaxInt32)+50, entries[0].DBID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_SingleSystemFilter(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	startTime := now.Add(-1 * time.Hour).Unix()
	endTime := now.Unix()

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	}).
		AddRow(
			int64(1), "uuid-1", startTime, endTime, "SNES", "Super Nintendo",
			filepath.Join(string(filepath.Separator), "games", "zelda.sfc"),
			"The Legend of Zelda", "retroarch", 3600,
			"boot-1", int64(1000), 3600, 3600, false,
			true, "system", startTime, startTime, nil, nil, `["region:jp"]`, "", "active_media", "unspecified",
		)

	mock.ExpectPrepare(
		`WHERE DBID < \? AND COALESCE\(IsDeleted, 0\) = 0 AND SystemID = \?.*ORDER BY DBID DESC LIMIT`,
	).
		ExpectQuery().
		WithArgs(int64(math.MaxInt64), "SNES", 10).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, []string{"SNES"}, nil, 0, 10)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.Equal(t, []string{"region:jp"}, entries[0].Tags)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_MultipleSystemIDs(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	startTime := now.Add(-1 * time.Hour).Unix()
	endTime := now.Unix()

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	}).
		AddRow(
			int64(2), "uuid-2", startTime, endTime, "SNES", "Super Nintendo",
			filepath.Join(string(filepath.Separator), "games", "zelda.sfc"), "Zelda", "retroarch", 3600,
			"boot-1", int64(1000), 3600, 3600, false,
			true, "system", startTime, startTime, nil, nil, "", "", "active_media", "unspecified",
		).
		AddRow(
			int64(1), "uuid-1", startTime, endTime, "NES", "NES",
			filepath.Join(string(filepath.Separator), "games", "mario.nes"), "Mario", "retroarch", 1800,
			"boot-1", int64(2000), 1800, 1800, false,
			true, "system", startTime, startTime, nil, nil, "", "", "active_media", "unspecified",
		)

	mock.ExpectPrepare(
		`WHERE DBID < \? AND COALESCE\(IsDeleted, 0\) = 0 AND SystemID IN \(\?, \?\).*ORDER BY DBID DESC LIMIT`,
	).
		ExpectQuery().
		WithArgs(int64(math.MaxInt64), "SNES", "NES", 10).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, []string{"SNES", "NES"}, nil, 0, 10)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.Equal(t, "NES", entries[1].SystemID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistory_SystemFilterWithPagination(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	startTime := now.Add(-1 * time.Hour).Unix()
	endTime := now.Unix()

	rows := sqlmock.NewRows([]string{
		"DBID", "ID", "StartTime", "EndTime", "SystemID", "SystemName",
		"MediaPath", "MediaName", "LauncherID", "PlayTime",
		"BootUUID", "MonotonicStart", "DurationSec", "WallDuration", "TimeSkewFlag",
		"ClockReliable", "ClockSource", "CreatedAt", "UpdatedAt", "DeviceID", "ProfileID", "Tags",
		"MediaIdentity", "SessionSource", "SessionConfidence",
	}).
		AddRow(
			int64(8), "uuid-8", startTime, endTime, "SNES", "Super Nintendo",
			filepath.Join(string(filepath.Separator), "games", "zelda.sfc"), "Zelda", "retroarch", 3600,
			"boot-1", int64(1000), 3600, 3600, false,
			true, "system", startTime, startTime, nil, nil, "", "", "active_media", "unspecified",
		)

	// lastID=10 + SystemID filter — both conditions in WHERE clause
	mock.ExpectPrepare(
		`WHERE DBID < \? AND COALESCE\(IsDeleted, 0\) = 0 AND SystemID = \?.*ORDER BY DBID DESC LIMIT`,
	).
		ExpectQuery().
		WithArgs(int64(10), "SNES", 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistory(context.Background(), db, []string{"SNES"}, nil, 10, 25)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, int64(8), entries[0].DBID)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCloseHangingMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE EndTime IS NULL`).
		ExpectExec().
		WillReturnResult(sqlmock.NewResult(0, 2))

	err = sqlCloseHangingMediaHistory(context.Background(), db)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCloseHangingMediaHistory_NoHangingEntries(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE EndTime IS NULL`).
		ExpectExec().
		WillReturnResult(sqlmock.NewResult(0, 0))

	err = sqlCloseHangingMediaHistory(context.Background(), db)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCloseHangingMediaHistory_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectPrepare(`UPDATE MediaHistory SET EndTime.*WHERE EndTime IS NULL`).
		ExpectExec().
		WillReturnError(sqlmock.ErrCancelled)

	err = sqlCloseHangingMediaHistory(context.Background(), db)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to close hanging media entries")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCleanupMediaHistory_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	retentionDays := 365
	rowsDeleted := int64(10)

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM MediaHistory WHERE StartTime`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, rowsDeleted))
	mock.ExpectExec(`UPDATE PlaytimeBanks SET CheckpointDBID`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ExternalSessionSegments`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessionEvidence`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessions`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	rowsAffected, err := sqlCleanupMediaHistory(context.Background(), db, retentionDays, false)
	require.NoError(t, err)
	assert.Equal(t, rowsDeleted, rowsAffected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCleanupMediaHistory_RequiresSyncedRows(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	retentionDays := 365
	rowsDeleted := int64(4)

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM MediaHistory WHERE StartTime.*SyncedAt IS NOT NULL`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, rowsDeleted))
	mock.ExpectExec(`UPDATE PlaytimeBanks SET CheckpointDBID`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ExternalSessionSegments`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessionEvidence`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessions`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	rowsAffected, err := sqlCleanupMediaHistory(context.Background(), db, retentionDays, true)
	require.NoError(t, err)
	assert.Equal(t, rowsDeleted, rowsAffected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCleanupMediaHistory_NoRowsToDelete(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	retentionDays := 365

	// Nothing deleted leaves the time bank checkpoints alone.
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM MediaHistory WHERE StartTime`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ExternalSessionSegments`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessionEvidence`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ExternalSessions`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	rowsAffected, err := sqlCleanupMediaHistory(context.Background(), db, retentionDays, false)
	require.NoError(t, err)
	assert.Equal(t, int64(0), rowsAffected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCleanupMediaHistory_DeleteError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	retentionDays := 365

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM MediaHistory WHERE StartTime`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnError(sqlmock.ErrCancelled)
	mock.ExpectRollback()

	rowsAffected, err := sqlCleanupMediaHistory(context.Background(), db, retentionDays, false)
	require.Error(t, err)
	assert.Equal(t, int64(0), rowsAffected)
	assert.Contains(t, err.Error(), "failed to execute media history cleanup")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_MultipleSessionsAggregated(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	}).
		AddRow("SNES", "Super Mario World", 7200, 12, now.Unix(),
			"Super Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "snes", "smw.sfc"), "").
		AddRow("NES", "Super Mario Bros", 3600, 5, now.Add(-time.Hour).Unix(),
			"Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "nes", "smb.nes"),
			`{"canonical_system_id":"NES","core_slug":"supermariobros"}`)

	mock.ExpectPrepare(`SELECT.*sub\.SystemID.*FROM.*GROUP BY SystemID, MediaName.*ORDER BY sub\.TotalPlayTime DESC`).
		ExpectQuery().
		WithArgs(nil, nil, nil, 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, nil, nil, 25, nil)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Nil(t, entries[0].MediaIdentity)
	require.NotNil(t, entries[1].MediaIdentity)
	assert.Equal(t, "supermariobros", entries[1].MediaIdentity.CoreSlug)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.Equal(t, "Super Mario World", entries[0].MediaName)
	assert.Equal(t, 7200, entries[0].TotalPlayTime)
	assert.Equal(t, 12, entries[0].SessionCount)
	assert.Equal(t, "Super Nintendo Entertainment System", entries[0].SystemName)
	assert.Equal(t,
		filepath.Join(string(filepath.Separator), "games", "snes", "smw.sfc"), entries[0].MediaPath)

	assert.Equal(t, "NES", entries[1].SystemID)
	assert.Equal(t, 3600, entries[1].TotalPlayTime)
	assert.Equal(t, 5, entries[1].SessionCount)

	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_SystemFilter(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	}).
		AddRow("SNES", "Super Mario World", 7200, 12, now.Unix(),
			"Super Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "snes", "smw.sfc"), "")

	mock.ExpectPrepare(`SELECT.*WHERE COALESCE\(IsDeleted, 0\) = 0 AND SystemID = \?.*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, "SNES", 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, []string{"SNES"}, nil, 25, nil)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_SinceFilter(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	since := now.Add(-24 * time.Hour)

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	})

	mock.ExpectPrepare(`SELECT.*WHERE COALESCE\(IsDeleted, 0\) = 0 AND StartTime >= \?.*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, since.Unix(), 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, nil, &since, 25, nil)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_LimitCap(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	})

	// Limit of 200 should be capped to 100
	mock.ExpectPrepare(`SELECT.*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, 100).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, nil, nil, 200, nil)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_DefaultLimit(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	})

	// Limit of 0 should default to 25
	mock.ExpectPrepare(`SELECT.*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, nil, nil, 0, nil)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectPrepare(`SELECT.*GROUP BY`).
		WillReturnError(sqlmock.ErrCancelled)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, nil, nil, 25, nil)
	require.Error(t, err)
	assert.NotNil(t, entries)
	assert.Empty(t, entries)
	assert.Contains(t, err.Error(), "failed to prepare media history top query")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_BothFilters(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()
	since := now.Add(-7 * 24 * time.Hour)

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	}).
		AddRow("Genesis", "Sonic", 1800, 3, now.Unix(),
			"Sega Genesis", filepath.Join(string(filepath.Separator), "games", "gen", "sonic.md"), "")

	mock.ExpectPrepare(`SELECT.*WHERE COALESCE\(IsDeleted, 0\) = 0 AND SystemID = \? AND StartTime >= \?.*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, "Genesis", since.Unix(), 10).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, []string{"Genesis"}, &since, 10, nil)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, "Genesis", entries[0].SystemID)
	assert.Equal(t, "Sonic", entries[0].MediaName)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlGetMediaHistoryTop_MultipleSystemIDs(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Now()

	rows := sqlmock.NewRows([]string{
		"SystemID", "MediaName", "TotalPlayTime",
		"SessionCount", "LastPlayedAt",
		"SystemName", "MediaPath", "MediaIdentity",
	}).
		AddRow("SNES", "Super Mario World", 7200, 12, now.Unix(),
			"Super Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "snes", "smw.sfc"), "").
		AddRow("NES", "Super Mario Bros", 3600, 5, now.Add(-time.Hour).Unix(),
			"Nintendo Entertainment System",
			filepath.Join(string(filepath.Separator), "games", "nes", "smb.nes"), "")

	mock.ExpectPrepare(`SELECT.*WHERE COALESCE\(IsDeleted, 0\) = 0 AND SystemID IN \(\?, \?\).*GROUP BY`).
		ExpectQuery().
		WithArgs(nil, nil, nil, "SNES", "NES", 25).
		WillReturnRows(rows)

	entries, err := sqlGetMediaHistoryTop(context.Background(), db, []string{"SNES", "NES"}, nil, 25, nil)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.Equal(t, "SNES", entries[0].SystemID)
	assert.Equal(t, "NES", entries[1].SystemID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlSumMediaPlayTimeForDay_Success(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dayStart := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	dayStartUnix := dayStart.Unix()
	expectedTotal := int64(3600)

	rows := sqlmock.NewRows([]string{"total"}).AddRow(expectedTotal)
	mock.ExpectPrepare(`SELECT COALESCE\(SUM`).
		ExpectQuery().
		WithArgs(dayStartUnix, dayStartUnix, dayStartUnix).
		WillReturnRows(rows)

	total, err := sqlSumMediaPlayTimeForDay(context.Background(), db, dayStart, nil)
	require.NoError(t, err)
	assert.Equal(t, expectedTotal, total)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlSumMediaPlayTimeForDay_NoSessions(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dayStart := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	dayStartUnix := dayStart.Unix()

	// COALESCE returns 0 when no matching sessions exist.
	rows := sqlmock.NewRows([]string{"total"}).AddRow(int64(0))
	mock.ExpectPrepare(`SELECT COALESCE\(SUM`).
		ExpectQuery().
		WithArgs(dayStartUnix, dayStartUnix, dayStartUnix).
		WillReturnRows(rows)

	total, err := sqlSumMediaPlayTimeForDay(context.Background(), db, dayStart, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlSumMediaPlayTimeForDay_DatabaseError(t *testing.T) {
	t.Parallel()
	db, mock, err := testsqlmock.NewSQLMock()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	dayStart := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)

	mock.ExpectPrepare(`SELECT COALESCE\(SUM`).
		ExpectQuery().
		WillReturnError(sqlmock.ErrCancelled)

	total, err := sqlSumMediaPlayTimeForDay(context.Background(), db, dayStart, nil)
	require.Error(t, err)
	assert.Equal(t, int64(0), total)
	assert.Contains(t, err.Error(), "failed to scan daily play time sum")
	assert.NoError(t, mock.ExpectationsWereMet())
}

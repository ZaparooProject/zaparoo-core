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
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func addOpenHeartbeatSession(t *testing.T, db *UserDB, id string, start time.Time) int64 {
	t.Helper()
	dbid, err := db.AddMediaHistory(&database.MediaHistoryEntry{
		ID: id, StartTime: start, SystemID: "NES", SystemName: "Nintendo",
		MediaPath: filepath.ToSlash(filepath.Join("nes", "contra.nes")), MediaName: "Contra",
		LauncherID: "test", CreatedAt: start, UpdatedAt: start,
	})
	require.NoError(t, err)
	return dbid
}

func historyRow(t *testing.T, db *UserDB, dbid int64) database.MediaHistoryEntry {
	t.Helper()
	entries, err := db.GetMediaHistory(nil, 0, 100)
	require.NoError(t, err)
	for i := range entries {
		if entries[i].DBID == dbid {
			return entries[i]
		}
	}
	t.Fatalf("history row %d not found", dbid)
	return database.MediaHistoryEntry{}
}

// A session cut off by a power loss is closed at boot with the play time its
// heartbeat recorded, not the zero the row was created with.
func TestCloseHangingMediaHistoryWithHeartbeat_RecoversPowerLossSession(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := addOpenHeartbeatSession(t, db, id, start)

	applied, err := db.CloseHangingMediaHistoryWithHeartbeat(
		database.MediaHistoryHeartbeat{SessionID: id, DBID: dbid, PlayTime: 1800},
	)
	require.NoError(t, err)
	assert.True(t, applied)

	row := historyRow(t, db, dbid)
	assert.Equal(t, 1800, row.PlayTime)
	require.NotNil(t, row.EndTime)
	assert.Equal(t, start.Add(1800*time.Second).Unix(), row.EndTime.Unix())
}

func TestCloseHangingMediaHistoryWithHeartbeat_OnlyRaisesMatchingSession(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	tests := []struct {
		hb   func(dbid int64) database.MediaHistoryHeartbeat
		name string
	}{
		{
			name: "reused DBID from another session",
			hb: func(dbid int64) database.MediaHistoryHeartbeat {
				return database.MediaHistoryHeartbeat{SessionID: "another-session", DBID: dbid, PlayTime: 1800}
			},
		},
		{
			name: "older heartbeat than the row",
			hb: func(dbid int64) database.MediaHistoryHeartbeat {
				return database.MediaHistoryHeartbeat{SessionID: id, DBID: dbid, PlayTime: 300}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupTempUserDB(t)
			defer cleanup()
			dbid := addOpenHeartbeatSession(t, db, id, start)
			require.NoError(t, db.UpdateMediaHistoryTime(dbid, 600))

			applied, err := db.CloseHangingMediaHistoryWithHeartbeat(tt.hb(dbid))
			require.NoError(t, err)
			assert.False(t, applied)
			row := historyRow(t, db, dbid)
			assert.Equal(t, 600, row.PlayTime)
			require.NotNil(t, row.EndTime, "the hanging session still closes")
		})
	}
}

func TestCloseHangingMediaHistoryWithHeartbeat_LeavesClosedSessionAlone(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := addOpenHeartbeatSession(t, db, id, start)
	require.NoError(t, db.CloseMediaHistory(dbid, start.Add(time.Hour), 3600))

	applied, err := db.CloseHangingMediaHistoryWithHeartbeat(
		database.MediaHistoryHeartbeat{SessionID: id, DBID: dbid, PlayTime: 7200},
	)
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Equal(t, 3600, historyRow(t, db, dbid).PlayTime)
}

// A failed close must leave the heartbeat unapplied and the session open, so
// nothing is closed short.
func TestCloseHangingMediaHistoryWithHeartbeat_FailureLeavesSessionOpen(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := addOpenHeartbeatSession(t, db, id, start)

	// Make the close step fail after the heartbeat step has run.
	_, err := db.sql.Load().ExecContext(context.Background(), `
		CREATE TRIGGER fail_hanging_close BEFORE UPDATE OF EndTime ON MediaHistory
		BEGIN SELECT RAISE(ABORT, 'close failed'); END;
	`)
	require.NoError(t, err)

	_, err = db.CloseHangingMediaHistoryWithHeartbeat(
		database.MediaHistoryHeartbeat{SessionID: id, DBID: dbid, PlayTime: 1800},
	)
	require.Error(t, err)
	row := historyRow(t, db, dbid)
	assert.Nil(t, row.EndTime)
	assert.Equal(t, 0, row.PlayTime, "the heartbeat step must roll back with the failed close")
}

// A game that is running right now must rank by its play time so far: its
// row stays at 0 until it stops when play sync is off.
func TestGetMediaHistoryTop_CountsLiveSession(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

	other, err := db.AddMediaHistory(&database.MediaHistoryEntry{
		ID: "11111111-1111-4111-8111-111111111111", StartTime: start.Add(-time.Hour),
		SystemID: "SNES", SystemName: "Super Nintendo", MediaPath: "roms/snes/smw.sfc",
		MediaName: "Super Mario World", LauncherID: "test", CreatedAt: start, UpdatedAt: start,
	})
	require.NoError(t, err)
	require.NoError(t, db.CloseMediaHistory(other, start.Add(-50*time.Minute), 300))
	addOpenHeartbeatSession(t, db, "22222222-2222-4222-8222-222222222222", start)

	entries, err := db.GetMediaHistoryTop(nil, nil, 10, nil)
	require.NoError(t, err)
	require.Len(t, entries, 1, "without a live session the running game has no play time yet")

	live := &database.LiveMediaSession{SystemID: "NES", MediaPath: "nes/contra.nes", PlayTime: 600}
	entries, err = db.GetMediaHistoryTop(nil, nil, 10, live)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, "Contra", entries[0].MediaName)
	assert.Equal(t, 600, entries[0].TotalPlayTime)
	assert.Equal(t, 300, entries[1].TotalPlayTime)

	// A live session for other media does not boost the open row.
	entries, err = db.GetMediaHistoryTop(nil, nil, 10,
		&database.LiveMediaSession{SystemID: "NES", MediaPath: "nes/other.nes", PlayTime: 600})
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

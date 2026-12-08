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
func TestApplyMediaHistoryHeartbeat_RecoversPowerLossSession(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := addOpenHeartbeatSession(t, db, id, start)

	applied, err := db.ApplyMediaHistoryHeartbeat(dbid, id, 1800)
	require.NoError(t, err)
	assert.True(t, applied)
	require.NoError(t, db.CloseHangingMediaHistory())

	row := historyRow(t, db, dbid)
	assert.Equal(t, 1800, row.PlayTime)
	require.NotNil(t, row.EndTime)
	assert.Equal(t, start.Add(1800*time.Second).Unix(), row.EndTime.Unix())
}

func TestApplyMediaHistoryHeartbeat_OnlyMatchingOpenRowMovesForward(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := addOpenHeartbeatSession(t, db, id, start)
	require.NoError(t, db.UpdateMediaHistoryTime(dbid, 600))

	applied, err := db.ApplyMediaHistoryHeartbeat(dbid, "another-session", 1800)
	require.NoError(t, err)
	assert.False(t, applied, "a reused DBID from another session must not match")

	applied, err = db.ApplyMediaHistoryHeartbeat(dbid, id, 300)
	require.NoError(t, err)
	assert.False(t, applied, "an older heartbeat must not lower play time")
	assert.Equal(t, 600, historyRow(t, db, dbid).PlayTime)

	require.NoError(t, db.CloseMediaHistory(dbid, start.Add(time.Hour), 3600))
	applied, err = db.ApplyMediaHistoryHeartbeat(dbid, id, 7200)
	require.NoError(t, err)
	assert.False(t, applied, "a closed session must not change")
	assert.Equal(t, 3600, historyRow(t, db, dbid).PlayTime)
}

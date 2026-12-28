/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package service

import (
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playheartbeat"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recoveryHeartbeatPath = "/data/" + playheartbeat.FileName

func openRecoverySession(t *testing.T, db *database.Database, id string, start time.Time) int64 {
	t.Helper()
	dbid, err := db.UserDB.AddMediaHistory(&database.MediaHistoryEntry{
		ID: id, StartTime: start, SystemID: "NES", SystemName: "Nintendo",
		MediaPath: "roms/nes/contra.nes", MediaName: "Contra", LauncherID: "test",
		CreatedAt: start, UpdatedAt: start,
	})
	require.NoError(t, err)
	return dbid
}

func recoveredRow(t *testing.T, db *database.Database, dbid int64) database.MediaHistoryEntry {
	t.Helper()
	entries, err := db.UserDB.GetMediaHistory(nil, 0, 10)
	require.NoError(t, err)
	for i := range entries {
		if entries[i].DBID == dbid {
			return entries[i]
		}
	}
	t.Fatalf("history row %d not found", dbid)
	return database.MediaHistoryEntry{}
}

// A power pull 30 minutes into a game leaves the row at PlayTime 0, because
// the tracker no longer commits play time every minute. Boot recovery must
// close it with the heartbeat's 30 minutes.
func TestCloseHangingMediaHistoryOnStartup_AppliesPlayHeartbeat(t *testing.T) {
	t.Parallel()
	userDB, cleanup := testhelpers.NewInMemoryUserDB(t)
	defer cleanup()
	db := &database.Database{UserDB: userDB}
	fs := afero.NewMemMapFs()

	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const id = "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b"
	dbid := openRecoverySession(t, db, id, start)

	w := playheartbeat.NewWriter(fs, recoveryHeartbeatPath)
	require.NoError(t, w.Write(playheartbeat.Record{SessionID: id, DBID: dbid, PlayTime: 1740}))
	require.NoError(t, w.Write(playheartbeat.Record{SessionID: id, DBID: dbid, PlayTime: 1800}))
	require.NoError(t, w.Close())

	closeHangingMediaHistoryOnStartup(db, fs, recoveryHeartbeatPath)

	row := recoveredRow(t, db, dbid)
	assert.Equal(t, 1800, row.PlayTime)
	require.NotNil(t, row.EndTime)
	assert.Equal(t, start.Add(30*time.Minute).Unix(), row.EndTime.Unix())
}

func TestCloseHangingMediaHistoryOnStartup_WithoutHeartbeat(t *testing.T) {
	t.Parallel()
	userDB, cleanup := testhelpers.NewInMemoryUserDB(t)
	defer cleanup()
	db := &database.Database{UserDB: userDB}

	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	dbid := openRecoverySession(t, db, "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b", start)
	require.NoError(t, db.UserDB.UpdateMediaHistoryTime(dbid, 300))

	closeHangingMediaHistoryOnStartup(db, afero.NewMemMapFs(), recoveryHeartbeatPath)

	row := recoveredRow(t, db, dbid)
	assert.Equal(t, 300, row.PlayTime)
	require.NotNil(t, row.EndTime)
	assert.Equal(t, start.Add(5*time.Minute).Unix(), row.EndTime.Unix())
}

// A heartbeat left by a session that closed normally must not touch the next
// session, even when that one hangs too.
func TestCloseHangingMediaHistoryOnStartup_IgnoresStaleHeartbeat(t *testing.T) {
	t.Parallel()
	userDB, cleanup := testhelpers.NewInMemoryUserDB(t)
	defer cleanup()
	db := &database.Database{UserDB: userDB}
	fs := afero.NewMemMapFs()

	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const oldID = "11111111-1111-4111-8111-111111111111"
	oldDBID := openRecoverySession(t, db, oldID, start)
	w := playheartbeat.NewWriter(fs, recoveryHeartbeatPath)
	require.NoError(t, w.Write(playheartbeat.Record{SessionID: oldID, DBID: oldDBID, PlayTime: 3600}))
	require.NoError(t, w.Close())
	require.NoError(t, db.UserDB.CloseMediaHistory(oldDBID, start.Add(time.Hour), 3600))

	newDBID := openRecoverySession(t, db, "22222222-2222-4222-8222-222222222222", start.Add(2*time.Hour))

	closeHangingMediaHistoryOnStartup(db, fs, recoveryHeartbeatPath)

	assert.Equal(t, 3600, recoveredRow(t, db, oldDBID).PlayTime)
	assert.Equal(t, 0, recoveredRow(t, db, newDBID).PlayTime)
}

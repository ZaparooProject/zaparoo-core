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

package database_test

import (
	"errors"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLibraryRestorePendingRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := helpers.NewInMemoryUserDB(t)
	defer cleanup()

	_, found, err := database.LoadLibraryRestorePending(db)
	require.NoError(t, err)
	assert.False(t, found)

	want := database.LibraryRestorePending{
		Mode: database.LibraryRestoreModeBackup, BackupDeckIDs: []string{"aaaaaaaaaaaa"},
		BackupSyncedState: true, StateDone: true, Outcome: database.LibraryRestoreOutcome{Games: 2},
	}
	require.NoError(t, database.StoreLibraryRestorePending(db, &want))
	got, found, err := database.LoadLibraryRestorePending(db)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, want, got)
}

// A record this Core cannot read settles in favor of the account: the side
// that sends nothing.
func TestDecodeLibraryRestorePending_UnreadableFallsBackToTheAccount(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "not json", `{"mode":"merge"}`, `{}`} {
		assert.Equal(t, database.LibraryRestoreModeAccount, database.DecodeLibraryRestorePending(raw).Mode, raw)
	}
	assert.True(t, database.ValidLibraryRestoreMode(database.LibraryRestoreModeAccount))
	assert.True(t, database.ValidLibraryRestoreMode(database.LibraryRestoreModeBackup))
	assert.False(t, database.ValidLibraryRestoreMode(""))
}

func TestLibraryRestorePending_DatabaseErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	db := helpers.NewMockUserDBI()
	db.On("GetDeviceState", database.DeviceStateKeyLibraryRestorePending).Return("", false, boom)
	db.On("SetDeviceState", database.DeviceStateKeyLibraryRestorePending, "{\"mode\":\"account\",\"outcome\":{}}").
		Return(boom)

	_, _, err := database.LoadLibraryRestorePending(db)
	require.ErrorIs(t, err, boom)
	pending := database.LibraryRestorePending{Mode: database.LibraryRestoreModeAccount}
	err = database.StoreLibraryRestorePending(db, &pending)
	require.ErrorIs(t, err, boom)
}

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
	"database/sql"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A write waiting on the lock is found by name, so a report of "database is
// locked" can say which user database calls were in flight.
func TestUserDBCallsInFlightNamesBlockedWrite(t *testing.T) {
	t.Parallel()
	userDB, cleanup := helpers.NewUserDBInDataDir(t)
	defer cleanup()

	holder, err := sql.Open("sqlite3", userDB.GetDBPath()+"?_txlock=immediate")
	require.NoError(t, err)
	defer func() { require.NoError(t, holder.Close()) }()
	tx, err := holder.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		done <- userDB.AddHistory(&database.HistoryEntry{Time: time.Now()})
	}()

	assert.Eventually(t, func() bool {
		for _, call := range database.UserDBCallsInFlight() {
			if call == "(*UserDB).AddHistory" {
				return true
			}
		}
		return false
	}, 4*time.Second, 10*time.Millisecond)

	require.NoError(t, tx.Rollback())
	require.NoError(t, <-done)
}

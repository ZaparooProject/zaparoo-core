//go:build !deadlock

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

package mediadb

// These tests run in a synctest bubble, which cannot share a process with the
// deadlock build: its lock watcher keeps one global timer, and a bubble that
// creates it leaves every later lock outside the bubble panicking. The mocked
// query's delay is on the bubble's clock, and synctest.Wait shows when each
// caller is parked, so the in-flight window never depends on the runner's
// speed.

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	testsqlmock "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaSearchBounds_CoalescesSameSystem(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		db, mock, err := testsqlmock.NewSQLMock()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery("SELECT MIN\\(DBID\\), MAX\\(DBID\\).*FROM Media").
			WithArgs(int64(7)).
			WillDelayFor(100 * time.Millisecond).
			WillReturnRows(sqlmock.NewRows([]string{"min", "max"}).AddRow(100, 200))

		mediaDB := &MediaDB{}
		mediaDB.sql.Store(db)
		type boundsResult struct {
			err    error
			bounds mediaDBIDBounds
			found  bool
		}
		results := make(chan boundsResult, 2)
		load := func() {
			bounds, found, queryErr := mediaDB.getMediaSearchBounds(context.Background(), 7)
			results <- boundsResult{err: queryErr, bounds: bounds, found: found}
		}
		go load()
		synctest.Wait()
		mediaDB.mediaSearchBoundsMu.RLock()
		inFlight := mediaDB.mediaSearchBoundsLoads[7] != nil
		mediaDB.mediaSearchBoundsMu.RUnlock()
		require.True(t, inFlight, "the first caller should be running the query")
		go load()
		synctest.Wait()

		for range 2 {
			result := <-results
			require.NoError(t, result.err)
			assert.True(t, result.found)
			assert.Equal(t, mediaDBIDBounds{first: 100, last: 200}, result.bounds)
		}
		assert.NoError(t, mock.ExpectationsWereMet(), "same-system misses should share one SQL query")
	})
}

func TestMediaSearchBounds_CoalescesPerSystem(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		db, mock, err := testsqlmock.NewSQLMock()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(4)
		mock.MatchExpectationsInOrder(false)

		for _, systemDBID := range []int64{7, 8} {
			mock.ExpectQuery("SELECT MIN\\(DBID\\), MAX\\(DBID\\).*FROM Media").
				WithArgs(systemDBID).
				WillDelayFor(100 * time.Millisecond).
				WillReturnRows(sqlmock.NewRows([]string{"min", "max"}).AddRow(systemDBID*10, systemDBID*10+9))
		}

		mediaDB := &MediaDB{}
		mediaDB.sql.Store(db)
		type boundsResult struct {
			err    error
			bounds mediaDBIDBounds
			found  bool
		}
		results := make(chan boundsResult, 2)
		for _, systemDBID := range []int64{7, 8} {
			go func() {
				bounds, found, queryErr := mediaDB.getMediaSearchBounds(context.Background(), systemDBID)
				results <- boundsResult{err: queryErr, bounds: bounds, found: found}
			}()
		}

		synctest.Wait()
		mediaDB.mediaSearchBoundsMu.RLock()
		loads := len(mediaDB.mediaSearchBoundsLoads)
		mediaDB.mediaSearchBoundsMu.RUnlock()
		assert.Equal(t, 2, loads, "different systems should load concurrently")

		for range 2 {
			result := <-results
			require.NoError(t, result.err)
			assert.True(t, result.found)
			assert.Positive(t, result.bounds.first)
		}
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestMediaSearchBounds_InvalidatedLoadIsNotCached(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		db, mock, err := testsqlmock.NewSQLMock()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery("SELECT MIN\\(DBID\\), MAX\\(DBID\\).*FROM Media").
			WithArgs(int64(7)).
			WillDelayFor(100 * time.Millisecond).
			WillReturnRows(sqlmock.NewRows([]string{"min", "max"}).AddRow(100, 200))

		mediaDB := &MediaDB{}
		mediaDB.sql.Store(db)
		result := make(chan mediaDBIDBounds, 1)
		go func() {
			bounds, _, _ := mediaDB.getMediaSearchBounds(context.Background(), 7)
			result <- bounds
		}()

		synctest.Wait()
		mediaDB.mediaSearchBoundsMu.RLock()
		inFlight := mediaDB.mediaSearchBoundsLoads[7] != nil
		mediaDB.mediaSearchBoundsMu.RUnlock()
		require.True(t, inFlight, "the query should still be running")
		mediaDB.clearMediaSearchBounds()

		assert.Equal(t, mediaDBIDBounds{first: 100, last: 200}, <-result)
		mediaDB.mediaSearchBoundsMu.RLock()
		_, cached := mediaDB.mediaSearchBounds[7]
		mediaDB.mediaSearchBoundsMu.RUnlock()
		assert.False(t, cached, "an invalidated in-flight result must not be cached")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

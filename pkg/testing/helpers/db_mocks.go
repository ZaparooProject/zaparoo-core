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

// Package helpers provides testing utilities for database operations.
//
// This package includes mock implementations of database interfaces and helper
// functions for setting up test databases with sqlmock. It enables testing
// database operations without requiring a real SQLite database.
//
// Example usage:
//
//	func TestDatabaseOperations(t *testing.T) {
//		// Create mock database interfaces
//		userDB := helpers.NewMockUserDBI()
//		mediaDB := helpers.NewMockMediaDBI()
//
//		// Set up expectations
//		userDB.On("AddHistory", helpers.HistoryEntryMatcher()).Return(nil)
//
//		// Use in your code
//		err := MyFunction(userDB)
//
//		// Verify expectations were met
//		require.NoError(t, err)
//		userDB.AssertExpectations(t)
//	}
//
// For complete examples, see pkg/testing/examples/database_example_test.go
package helpers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/stretchr/testify/mock"
)

// MockUserDBI is a mock implementation of the UserDBI interface using testify/mock
type MockUserDBI struct {
	mock.Mock
	libraryStateGeneration atomic.Uint64
}

// GenericDBI methods
func (m *MockUserDBI) Open() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI open failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) UnsafeGetSQLDb() *sql.DB {
	args := m.Called()
	if db, ok := args.Get(0).(*sql.DB); ok {
		return db
	}
	return nil
}

func (m *MockUserDBI) Truncate() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI truncate failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) Allocate() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI allocate failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) MigrateUp() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI migrate up failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) Vacuum() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI vacuum failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) Close() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI close failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetDBPath() string {
	args := m.Called()
	return args.String(0)
}

// UserDBI specific methods
func (m *MockUserDBI) AddHistory(entry *database.HistoryEntry) error {
	args := m.Called(entry)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI add history failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetHistory(lastID int64) ([]database.HistoryEntry, error) {
	args := m.Called(lastID)
	if history, ok := args.Get(0).([]database.HistoryEntry); ok {
		if err := args.Error(1); err != nil {
			return history, fmt.Errorf("mock UserDBI get history failed: %w", err)
		}
		return history, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get history failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) CleanupHistory(retentionDays int) (int64, error) {
	args := m.Called(retentionDays)
	rowsDeleted, ok := args.Get(0).(int64)
	if !ok {
		rowsDeleted = 0
	}
	if err := args.Error(1); err != nil {
		return rowsDeleted, fmt.Errorf("mock UserDBI cleanup history failed: %w", err)
	}
	return rowsDeleted, nil
}

func (m *MockUserDBI) AddMapping(mapping *database.Mapping) error {
	args := m.Called(mapping)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI add mapping failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetMapping(id int64) (database.Mapping, error) {
	args := m.Called(id)
	if mapping, ok := args.Get(0).(database.Mapping); ok {
		if err := args.Error(1); err != nil {
			return mapping, fmt.Errorf("mock UserDBI get mapping failed: %w", err)
		}
		return mapping, nil
	}
	if err := args.Error(1); err != nil {
		return database.Mapping{}, fmt.Errorf("mock UserDBI get mapping failed: %w", err)
	}
	return database.Mapping{}, nil
}

func (m *MockUserDBI) DeleteMapping(id int64) error {
	args := m.Called(id)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete mapping failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) UpdateMapping(id int64, mapping *database.Mapping) error {
	args := m.Called(id, mapping)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI update mapping failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetAllMappings() ([]database.Mapping, error) {
	args := m.Called()
	if mappings, ok := args.Get(0).([]database.Mapping); ok {
		if err := args.Error(1); err != nil {
			return mappings, fmt.Errorf("mock UserDBI get all mappings failed: %w", err)
		}
		return mappings, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get all mappings failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) GetEnabledMappings() ([]database.Mapping, error) {
	args := m.Called()
	if mappings, ok := args.Get(0).([]database.Mapping); ok {
		if err := args.Error(1); err != nil {
			return mappings, fmt.Errorf("mock UserDBI get enabled mappings failed: %w", err)
		}
		return mappings, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get enabled mappings failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) GetMediaUserData(systemID, path string) (database.MediaUserData, bool, error) {
	args := m.Called(systemID, path)
	data, ok := args.Get(0).(database.MediaUserData)
	if !ok {
		data = database.MediaUserData{}
	}
	found := args.Bool(1)
	if err := args.Error(2); err != nil {
		return data, found, fmt.Errorf("mock UserDBI get media user data failed: %w", err)
	}
	return data, found, nil
}

func (m *MockUserDBI) SetMediaUserFavorite(systemID, path string, favorite bool) error {
	args := m.Called(systemID, path, favorite)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user favorite failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SetMediaUserHidden(systemID, path string, hidden bool) error {
	if err := m.Called(systemID, path, hidden).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user hidden failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SetMediaUserFlag(systemID, path string, flag database.MediaUserFlag, value bool) error {
	if err := m.Called(systemID, path, flag, value).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user flag failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SetMediaUserFlags(writes []database.MediaUserFlagWrite) error {
	if err := m.Called(writes).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user flags failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SetMediaUserLauncherOverride(systemID, path, launcherID string) error {
	args := m.Called(systemID, path, launcherID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user launcher override failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) UpsertMediaUserData(data *database.MediaUserData) error {
	args := m.Called(data)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI upsert media user data failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) DeleteMediaUserData(systemID, path string) error {
	args := m.Called(systemID, path)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete media user data failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) ListHiddenMediaUserData() ([]database.MediaUserData, error) {
	args := m.Called()
	data, ok := args.Get(0).([]database.MediaUserData)
	if !ok {
		data = nil
	}
	if err := args.Error(1); err != nil {
		return data, fmt.Errorf("mock UserDBI list hidden media user data failed: %w", err)
	}
	return data, nil
}

func (m *MockUserDBI) HasMediaUserData() (bool, error) {
	args := m.Called()
	if err := args.Error(1); err != nil {
		return args.Bool(0), fmt.Errorf("mock UserDBI has media user data failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockUserDBI) ListMediaUserData() ([]database.MediaUserData, error) {
	args := m.Called()
	if data, ok := args.Get(0).([]database.MediaUserData); ok {
		if err := args.Error(1); err != nil {
			return data, fmt.Errorf("mock UserDBI list media user data failed: %w", err)
		}
		return data, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list media user data failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) ListMediaUserFields() ([]database.MediaUserField, error) {
	args := m.Called()
	fields, ok := args.Get(0).([]database.MediaUserField)
	if !ok {
		fields = nil
	}
	if err := args.Error(1); err != nil {
		return fields, fmt.Errorf("mock UserDBI list media user fields failed: %w", err)
	}
	return fields, nil
}

func (m *MockUserDBI) GetMediaUserFieldsForTitle(
	systemID, slug string, paths []string,
) ([]database.MediaUserField, error) {
	args := m.Called(systemID, slug, paths)
	fields, ok := args.Get(0).([]database.MediaUserField)
	if !ok {
		fields = nil
	}
	if err := args.Error(1); err != nil {
		return fields, fmt.Errorf("mock UserDBI get media user fields for title failed: %w", err)
	}
	return fields, nil
}

func (m *MockUserDBI) SetMediaUserField(field *database.MediaUserField, titlePaths []string) error {
	args := m.Called(field, titlePaths)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user field failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) DeleteMediaUserField(systemID, slug string, paths []string, field string) error {
	args := m.Called(systemID, slug, paths, field)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete media user field failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) ListMediaUserFlagTimes(flag database.MediaUserFlag) ([]database.MediaUserFlagTime, error) {
	args := m.Called(flag)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list media user flag times failed: %w", err)
	}
	if data, ok := args.Get(0).([]database.MediaUserFlagTime); ok && data != nil {
		return data, nil
	}
	return []database.MediaUserFlagTime{}, nil
}

func (m *MockUserDBI) GetMediaUserDataForPaths(
	refs []database.MediaUserRef,
) (map[database.MediaUserRef]database.MediaUserData, error) {
	args := m.Called(refs)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get media user data for paths failed: %w", err)
	}
	if data, ok := args.Get(0).(map[database.MediaUserRef]database.MediaUserData); ok && data != nil {
		return data, nil
	}
	return map[database.MediaUserRef]database.MediaUserData{}, nil
}

func (m *MockUserDBI) MediaUserFlagsInFolders(
	folders []database.MediaUserRef,
) (map[database.MediaUserRef]database.MediaUserFolderFlags, error) {
	args := m.Called(folders)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI media user flags in folders failed: %w", err)
	}
	if found, ok := args.Get(0).(map[database.MediaUserRef]database.MediaUserFolderFlags); ok && found != nil {
		return found, nil
	}
	return map[database.MediaUserRef]database.MediaUserFolderFlags{}, nil
}

func (m *MockUserDBI) CreateDeck(deck *database.Deck) error {
	if err := m.Called(deck).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI create deck failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetDeck(deckID string) (*database.Deck, error) {
	args := m.Called(deckID)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get deck failed: %w", err)
	}
	if deck, ok := args.Get(0).(*database.Deck); ok {
		return deck, nil
	}
	return nil, nil //nolint:nilnil // a nil deck with no error is the mock's "not stubbed" answer
}

func (m *MockUserDBI) ListDecks() ([]database.Deck, error) {
	args := m.Called()
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list decks failed: %w", err)
	}
	if decks, ok := args.Get(0).([]database.Deck); ok {
		return decks, nil
	}
	return nil, nil
}

func (m *MockUserDBI) UpdateDeck(deckID string, edit func(deck *database.Deck) error) (*database.Deck, error) {
	args := m.Called(deckID, edit)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI update deck failed: %w", err)
	}
	if deck, ok := args.Get(0).(*database.Deck); ok {
		return deck, nil
	}
	return nil, nil //nolint:nilnil // a nil deck with no error is the mock's "not stubbed" answer
}

func (m *MockUserDBI) DeleteDeck(deckID string) (bool, error) {
	args := m.Called(deckID)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock UserDBI delete deck failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockUserDBI) UpsertRemoteDeck(deck *database.Deck) (bool, error) {
	args := m.Called(deck)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock UserDBI upsert remote deck failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockUserDBI) UpsertFetchedDeck(deck *database.Deck, maxCopies int) (database.FetchedDeckResult, error) {
	args := m.Called(deck, maxCopies)
	if err := args.Error(1); err != nil {
		return database.FetchedDeckResult{}, fmt.Errorf("mock UserDBI upsert fetched deck failed: %w", err)
	}
	if result, ok := args.Get(0).(database.FetchedDeckResult); ok {
		return result, nil
	}
	return database.FetchedDeckResult{}, nil
}

func (m *MockUserDBI) SetDeckSaved(deckID string, saved bool, ownerName string) error {
	if err := m.Called(deckID, saved, ownerName).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set deck saved failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SettleDeckCoverPush(deckID, pushedPending, pushedCoverFile, imageURL string) error {
	if err := m.Called(deckID, pushedPending, pushedCoverFile, imageURL).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI settle deck cover push failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) DiscardDeckCover(deckID, imageURL string) error {
	if err := m.Called(deckID, imageURL).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI discard deck cover failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) FindDeckItemsByAnchor(systemID, path string) (map[string][]int64, error) {
	args := m.Called(systemID, path)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI find deck items by anchor failed: %w", err)
	}
	if found, ok := args.Get(0).(map[string][]int64); ok && found != nil {
		return found, nil
	}
	return map[string][]int64{}, nil
}

func (m *MockUserDBI) SetDeckItemAnchor(itemDBID int64, anchor *database.DeckItemAnchor) error {
	if err := m.Called(itemDBID, anchor).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set deck item anchor failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) CountOwnedDecks() (int, error) {
	args := m.Called()
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock UserDBI count owned decks failed: %w", err)
	}
	return args.Int(0), nil
}

func (m *MockUserDBI) UpdateZapLinkHost(host string, isZapScript int) error {
	args := m.Called(host, isZapScript)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetZapLinkHost(host string) (found, zapScript bool, err error) {
	args := m.Called(host)
	return args.Bool(0), args.Bool(1), args.Error(2)
}

func (m *MockUserDBI) GetSupportedZapLinkHosts() ([]string, error) {
	args := m.Called()
	if hosts, ok := args.Get(0).([]string); ok {
		if err := args.Error(1); err != nil {
			return hosts, fmt.Errorf("mock operation failed: %w", err)
		}
		return hosts, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) PruneExpiredZapLinkHosts(olderThan time.Duration) (int64, error) {
	args := m.Called(olderThan)
	rowsDeleted, ok := args.Get(0).(int64)
	if !ok {
		rowsDeleted = 0
	}
	if err := args.Error(1); err != nil {
		return rowsDeleted, fmt.Errorf("mock operation failed: %w", err)
	}
	return rowsDeleted, nil
}

func (m *MockUserDBI) UpdateZapLinkCache(url, zs string) error {
	args := m.Called(url, zs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetZapLinkCache(url string) (string, error) {
	args := m.Called(url)
	return args.String(0), args.Error(1)
}

func (m *MockUserDBI) AddMediaHistory(entry *database.MediaHistoryEntry) (int64, error) {
	args := m.Called(entry)
	dbid, ok := args.Get(0).(int64)
	if !ok {
		dbid = 0
	}
	if err := args.Error(1); err != nil {
		return dbid, fmt.Errorf("mock UserDBI add media history failed: %w", err)
	}
	return dbid, nil
}

func (m *MockUserDBI) CloseHangingMediaHistoryWithHeartbeat(hb database.MediaHistoryHeartbeat) (bool, error) {
	args := m.Called(hb)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock UserDBI close hanging media history with heartbeat failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockUserDBI) UpdateMediaHistoryTime(dbid int64, playTime int) error {
	args := m.Called(dbid, playTime)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI update media history time failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) UpdateMediaHistoryIdentity(dbid int64, identity *database.MediaIdentity) (bool, error) {
	args := m.Called(dbid, identity)
	updated := args.Bool(0)
	if err := args.Error(1); err != nil {
		return updated, fmt.Errorf("mock UserDBI update media history identity failed: %w", err)
	}
	return updated, nil
}

func (m *MockUserDBI) UpdateMediaHistoryIdentityAndPath(
	dbid int64, path string, identity *database.MediaIdentity,
) (bool, error) {
	args := m.Called(dbid, path, identity)
	updated := args.Bool(0)
	if err := args.Error(1); err != nil {
		return updated, fmt.Errorf("mock UserDBI update media history identity and path failed: %w", err)
	}
	return updated, nil
}

func (m *MockUserDBI) CloseMediaHistory(dbid int64, endTime time.Time, playTime int) error {
	args := m.Called(dbid, endTime, playTime)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI close media history failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetMediaHistory(
	systemIDs []string, lastID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	args := m.Called(systemIDs, lastID, limit)
	history, ok := args.Get(0).([]database.MediaHistoryEntry)
	if !ok {
		history = []database.MediaHistoryEntry{}
	}
	if err := args.Error(1); err != nil {
		return history, fmt.Errorf("mock UserDBI get media history failed: %w", err)
	}
	return history, nil
}

func (m *MockUserDBI) GetDistinctMediaHistory(
	ctx context.Context, systemIDs []string, lastID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	args := m.Called(ctx, systemIDs, lastID, limit)
	history, ok := args.Get(0).([]database.MediaHistoryEntry)
	if !ok {
		history = []database.MediaHistoryEntry{}
	}
	if err := args.Error(1); err != nil {
		return history, fmt.Errorf("mock UserDBI get distinct media history failed: %w", err)
	}
	return history, nil
}

func (m *MockUserDBI) GetLatestMediaHistory() (database.MediaHistoryEntry, bool, error) {
	args := m.Called()
	entry, ok := args.Get(0).(database.MediaHistoryEntry)
	if !ok {
		entry = database.MediaHistoryEntry{}
	}
	found := args.Bool(1)
	if err := args.Error(2); err != nil {
		return entry, found, fmt.Errorf("mock UserDBI get latest media history failed: %w", err)
	}
	return entry, found, nil
}

func (m *MockUserDBI) GetMediaHistoryTop(
	systemIDs []string, since *time.Time, limit int, live *database.LiveMediaSession,
) ([]database.MediaHistoryTopEntry, error) {
	args := m.Called(systemIDs, since, limit, live)
	entries, ok := args.Get(0).([]database.MediaHistoryTopEntry)
	if !ok {
		entries = []database.MediaHistoryTopEntry{}
	}
	if err := args.Error(1); err != nil {
		return entries, fmt.Errorf("mock UserDBI get media history top failed: %w", err)
	}
	return entries, nil
}

func (m *MockUserDBI) hasExpectedCall(method string) bool {
	for _, call := range m.ExpectedCalls {
		if call.Method == method {
			return true
		}
	}
	return false
}

func (m *MockUserDBI) GetMediaPlayTotals(
	ctx context.Context, profileID string, since time.Time, minSessionSecs, limit int,
) ([]database.MediaPlayTotal, error) {
	if !m.hasExpectedCall("GetMediaPlayTotals") {
		return nil, nil
	}
	args := m.Called(ctx, profileID, since, minSessionSecs, limit)
	totals, ok := args.Get(0).([]database.MediaPlayTotal)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaPlayTotals returned %T, want []database.MediaPlayTotal", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get media play totals failed: %w", err)
	}
	return totals, nil
}

func (m *MockUserDBI) MediaHistoryVersion(ctx context.Context) (string, error) {
	if !m.hasExpectedCall("MediaHistoryVersion") {
		return "", nil
	}
	args := m.Called(ctx)
	if err := args.Error(1); err != nil {
		return "", fmt.Errorf("mock UserDBI media history version failed: %w", err)
	}
	return args.String(0), nil
}

func (m *MockUserDBI) CloseHangingMediaHistory() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI close hanging media history failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) CleanupMediaHistory(retentionDays int, requireSynced bool) (int64, error) {
	args := m.Called(retentionDays, requireSynced)
	rowsDeleted, ok := args.Get(0).(int64)
	if !ok {
		rowsDeleted = 0
	}
	if err := args.Error(1); err != nil {
		return rowsDeleted, fmt.Errorf("mock UserDBI cleanup media history failed: %w", err)
	}
	return rowsDeleted, nil
}

func (m *MockUserDBI) SetMediaUserSnapshot(systemID, path, mediaName, slug string, tags []string) error {
	args := m.Called(systemID, path, mediaName, slug, tags)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set media user snapshot failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) BackfillMediaHistoryUUIDs() (int64, error) {
	args := m.Called()
	backfilled, ok := args.Get(0).(int64)
	if !ok {
		backfilled = 0
	}
	if err := args.Error(1); err != nil {
		return backfilled, fmt.Errorf("mock UserDBI backfill media history uuids failed: %w", err)
	}
	return backfilled, nil
}

func (m *MockUserDBI) GetMediaHistoryIdentityBackfillBatch(
	afterDBID int64, policyVersion int, limit int,
) ([]database.MediaHistoryEntry, error) {
	args := m.Called(afterDBID, policyVersion, limit)
	entries, ok := args.Get(0).([]database.MediaHistoryEntry)
	if !ok {
		entries = nil
	}
	if err := args.Error(1); err != nil {
		return entries, fmt.Errorf("mock UserDBI get media history identity backfill batch failed: %w", err)
	}
	return entries, nil
}

func (m *MockUserDBI) ResetMediaHistorySyncAfter(watermark *time.Time) error {
	args := m.Called(watermark)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI reset media history sync state failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetMediaHistorySyncBatch(
	after time.Time, afterDBID int64, limit int,
) ([]database.MediaHistoryEntry, error) {
	args := m.Called(after, afterDBID, limit)
	entries, ok := args.Get(0).([]database.MediaHistoryEntry)
	if !ok {
		entries = nil
	}
	if err := args.Error(1); err != nil {
		return entries, fmt.Errorf("mock UserDBI get media history sync batch failed: %w", err)
	}
	return entries, nil
}

func (m *MockUserDBI) MarkMediaHistorySynced(refs []database.MediaHistorySyncRef, syncedAt time.Time) error {
	args := m.Called(refs, syncedAt)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI mark media history synced failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) HealTimestamps(bootUUID string, trueBootTime time.Time) (int64, error) {
	args := m.Called(bootUUID, trueBootTime)
	rowsHealed, ok := args.Get(0).(int64)
	if !ok {
		rowsHealed = 0
	}
	if err := args.Error(1); err != nil {
		return rowsHealed, fmt.Errorf("mock UserDBI heal timestamps failed: %w", err)
	}
	return rowsHealed, nil
}

func (m *MockUserDBI) SumMediaPlayTimeForDay(dayStart time.Time) (int64, error) {
	args := m.Called(dayStart)
	total, ok := args.Get(0).(int64)
	if !ok {
		total = 0
	}
	if err := args.Error(1); err != nil {
		return total, fmt.Errorf("mock UserDBI sum media play time for day failed: %w", err)
	}
	return total, nil
}

func (m *MockUserDBI) CountMediaLaunchesForDay(dayStart time.Time, profileID *string) (int, error) {
	args := m.Called(dayStart, profileID)
	count, ok := args.Get(0).(int)
	if !ok {
		count = 0
	}
	if err := args.Error(1); err != nil {
		return count, fmt.Errorf("mock UserDBI count media launches for day failed: %w", err)
	}
	return count, nil
}

func (m *MockUserDBI) SumBankPlayAfter(
	afterDBID int64, profileID *string, freeFrom, freeUntil int64,
) (database.BankPlay, error) {
	args := m.Called(afterDBID, profileID, freeFrom, freeUntil)
	play, ok := args.Get(0).(database.BankPlay)
	if !ok {
		play = database.BankPlay{LastDBID: afterDBID}
	}
	if err := args.Error(1); err != nil {
		return play, fmt.Errorf("mock UserDBI sum bank play after failed: %w", err)
	}
	return play, nil
}

func (m *MockUserDBI) LastFinishedMediaHistoryDBID() (int64, error) {
	args := m.Called()
	dbid, ok := args.Get(0).(int64)
	if !ok {
		dbid = 0
	}
	if err := args.Error(1); err != nil {
		return dbid, fmt.Errorf("mock UserDBI max media history dbid failed: %w", err)
	}
	return dbid, nil
}

func (m *MockUserDBI) GetPlaytimeBank(profileID string) (database.PlaytimeBank, bool, error) {
	args := m.Called(profileID)
	bank, ok := args.Get(0).(database.PlaytimeBank)
	if !ok {
		bank = database.PlaytimeBank{}
	}
	found := args.Bool(1)
	if err := args.Error(2); err != nil {
		return bank, found, fmt.Errorf("mock UserDBI get playtime bank failed: %w", err)
	}
	return bank, found, nil
}

func (m *MockUserDBI) ListPlaytimeBanks() ([]database.PlaytimeBank, error) {
	args := m.Called()
	banks, ok := args.Get(0).([]database.PlaytimeBank)
	if !ok {
		banks = nil
	}
	if err := args.Error(1); err != nil {
		return banks, fmt.Errorf("mock UserDBI list playtime banks failed: %w", err)
	}
	return banks, nil
}

func (m *MockUserDBI) SavePlaytimeGrant(bank *database.PlaytimeBank, key string, value *string) error {
	args := m.Called(bank, key, value)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI save playtime grant failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SavePlaytimeBank(bank *database.PlaytimeBank) error {
	args := m.Called(bank)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI save playtime bank failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) SumMediaPlayTimeForDayByProfile(dayStart time.Time, profileID string) (int64, error) {
	args := m.Called(dayStart, profileID)
	total, ok := args.Get(0).(int64)
	if !ok {
		total = 0
	}
	if err := args.Error(1); err != nil {
		return total, fmt.Errorf("mock UserDBI sum media play time for day by profile failed: %w", err)
	}
	return total, nil
}

func (m *MockUserDBI) AddInboxMessage(msg *database.InboxMessage) (*database.InboxMessage, error) {
	args := m.Called(msg)
	if result, ok := args.Get(0).(*database.InboxMessage); ok {
		if err := args.Error(1); err != nil {
			return nil, fmt.Errorf("mock UserDBI add inbox message failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI add inbox message failed: %w", err)
	}
	return nil, nil //nolint:nilnil // mock returns nil when no message is configured
}

func (m *MockUserDBI) GetInboxMessages() ([]database.InboxMessage, error) {
	args := m.Called()
	if messages, ok := args.Get(0).([]database.InboxMessage); ok {
		if err := args.Error(1); err != nil {
			return messages, fmt.Errorf("mock UserDBI get inbox messages failed: %w", err)
		}
		return messages, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get inbox messages failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) DeleteInboxMessage(id int64) error {
	args := m.Called(id)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete inbox message failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) PruneInboxMessages(olderThan time.Duration, keep int) (int64, error) {
	args := m.Called(olderThan, keep)
	rowsDeleted, ok := args.Get(0).(int64)
	if !ok {
		rowsDeleted = 0
	}
	if err := args.Error(1); err != nil {
		return rowsDeleted, fmt.Errorf("mock UserDBI prune inbox messages failed: %w", err)
	}
	return rowsDeleted, nil
}

func (m *MockUserDBI) DeleteAllInboxMessages() (int64, error) {
	args := m.Called()
	rowsDeleted, ok := args.Get(0).(int64)
	if !ok {
		rowsDeleted = 0
	}
	if err := args.Error(1); err != nil {
		return rowsDeleted, fmt.Errorf("mock UserDBI delete all inbox messages failed: %w", err)
	}
	return rowsDeleted, nil
}

func (m *MockUserDBI) CreateClient(c *database.Client) error {
	args := m.Called(c)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI create client failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetClientByToken(authToken string) (*database.Client, error) {
	args := m.Called(authToken)
	if result, ok := args.Get(0).(*database.Client); ok {
		if err := args.Error(1); err != nil {
			return nil, fmt.Errorf("mock UserDBI get client by token failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get client by token failed: %w", err)
	}
	return nil, nil //nolint:nilnil // mock returns nil when no client is configured
}

func (m *MockUserDBI) ListClients() ([]database.Client, error) {
	args := m.Called()
	if clients, ok := args.Get(0).([]database.Client); ok {
		if err := args.Error(1); err != nil {
			return clients, fmt.Errorf("mock UserDBI list clients failed: %w", err)
		}
		return clients, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list clients failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) ReplaceAllClients(clients []database.Client) error {
	args := m.Called(clients)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI replace all clients failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) DeleteClient(clientID string) error {
	args := m.Called(clientID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete client failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) UpdateClientLastSeen(authToken string, lastSeenAt int64) error {
	args := m.Called(authToken, lastSeenAt)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI update client last seen failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) CountClients() (int, error) {
	args := m.Called()
	count, ok := args.Get(0).(int)
	if !ok {
		count = 0
	}
	if err := args.Error(1); err != nil {
		return count, fmt.Errorf("mock UserDBI count clients failed: %w", err)
	}
	return count, nil
}

func (m *MockUserDBI) CreateProfile(p *database.Profile) error {
	args := m.Called(p)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI create profile failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetProfile(profileID string) (*database.Profile, error) {
	args := m.Called(profileID)
	if result, ok := args.Get(0).(*database.Profile); ok {
		if err := args.Error(1); err != nil {
			return nil, fmt.Errorf("mock UserDBI get profile failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get profile failed: %w", err)
	}
	return nil, nil //nolint:nilnil // mock returns nil when no profile is configured
}

func (m *MockUserDBI) GetProfileBySwitchID(switchID string) (*database.Profile, error) {
	args := m.Called(switchID)
	if result, ok := args.Get(0).(*database.Profile); ok {
		if err := args.Error(1); err != nil {
			return nil, fmt.Errorf("mock UserDBI get profile by switch ID failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI get profile by switch ID failed: %w", err)
	}
	return nil, nil //nolint:nilnil // mock returns nil when no profile is configured
}

func (m *MockUserDBI) ListProfiles() ([]database.Profile, error) {
	args := m.Called()
	if profiles, ok := args.Get(0).([]database.Profile); ok {
		if err := args.Error(1); err != nil {
			return profiles, fmt.Errorf("mock UserDBI list profiles failed: %w", err)
		}
		return profiles, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list profiles failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) UpdateProfile(p *database.Profile) error {
	args := m.Called(p)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI update profile failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) ActivateProfile(profileID string, lastUsedAt int64) error {
	args := m.Called(profileID, lastUsedAt)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI activate profile failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) DeleteProfile(profileID string) error {
	args := m.Called(profileID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete profile failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) RenameDeck(oldID, newID string) error {
	args := m.Called(oldID, newID)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) ListDeckSync() ([]database.DeckSyncRow, error) {
	args := m.Called()
	if rows, ok := args.Get(0).([]database.DeckSyncRow); ok {
		return rows, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) GetArcadeCard(key string) (database.ArcadeCard, bool, error) {
	args := m.Called(key)
	c, ok := args.Get(0).(database.ArcadeCard)
	if !ok {
		c = database.ArcadeCard{}
	}
	return c, args.Bool(1), args.Error(2) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) SetArcadeCard(card *database.ArcadeCard) error {
	args := m.Called(card)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) ArcadeCardHashInUse(hash string) (bool, error) {
	args := m.Called(hash)
	return args.Bool(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) GetDeckSync(deckID string) (database.DeckSyncRow, bool, error) {
	args := m.Called(deckID)
	row, ok := args.Get(0).(database.DeckSyncRow)
	if !ok {
		row = database.DeckSyncRow{}
	}
	return row, args.Bool(1), args.Error(2) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) UpsertDeckSync(rows []database.DeckSyncRow) error {
	args := m.Called(rows)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) DeleteDeckSync(deckIDs []string) error {
	args := m.Called(deckIDs)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) ClearDeckSync() error {
	args := m.Called()
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) ReplaceLibrarySyncBookkeeping(bookkeeping *database.LibrarySyncBookkeeping) error {
	args := m.Called(bookkeeping)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// LibraryStateGeneration returns the stubbed value when a test sets one.
// Otherwise it changes on every call, since a mock cannot tell when its
// rows change, so a state pass never keeps what it read from one.
func (m *MockUserDBI) LibraryStateGeneration() uint64 {
	if m.hasExpectedCall("LibraryStateGeneration") {
		args := m.Called()
		if generation, ok := args.Get(0).(uint64); ok {
			return generation
		}
		return 0
	}
	return m.libraryStateGeneration.Add(1)
}

func (m *MockUserDBI) ListLibraryStateSync() ([]database.LibraryStateSyncRow, error) {
	args := m.Called()
	if rows, ok := args.Get(0).([]database.LibraryStateSyncRow); ok {
		return rows, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) UpsertLibraryStateSync(rows []database.LibraryStateSyncRow) error {
	args := m.Called(rows)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) DeleteLibraryStateSync(identityKeys []string) error {
	args := m.Called(identityKeys)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) ClearLibraryStateSync() error {
	args := m.Called()
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockUserDBI) SetDeviceState(key, value string) error {
	args := m.Called(key, value)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI set device state failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetDeviceState(key string) (value string, found bool, err error) {
	args := m.Called(key)
	if v, ok := args.Get(0).(string); ok {
		value = v
	}
	found = args.Bool(1)
	if err := args.Error(2); err != nil {
		return value, found, fmt.Errorf("mock UserDBI get device state failed: %w", err)
	}
	return value, found, nil
}

func (m *MockUserDBI) DeleteDeviceState(key string) error {
	args := m.Called(key)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI delete device state failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) GetContentRule(profileID string) (database.ContentRule, error) {
	args := m.Called(profileID)
	var rule database.ContentRule
	if got, ok := args.Get(0).(database.ContentRule); ok {
		rule = got
	}
	if err := args.Error(1); err != nil {
		return rule, fmt.Errorf("mock UserDBI get content rule failed: %w", err)
	}
	return rule, nil
}

func (m *MockUserDBI) ReplaceContentRule(profileID string, rule *database.ContentRule) error {
	args := m.Called(profileID, rule)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI replace content rule failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) ClaimRemoteCommand(
	command *database.RemoteCommand,
) (*database.RemoteCommand, bool, error) {
	args := m.Called(command)
	stored, ok := args.Get(0).(*database.RemoteCommand)
	if !ok && args.Get(0) != nil {
		return nil, false, errors.New("mock UserDBI claim remote command returned invalid command")
	}
	if err := args.Error(2); err != nil {
		return stored, args.Bool(1), fmt.Errorf("mock UserDBI claim remote command failed: %w", err)
	}
	return stored, args.Bool(1), nil
}

func (m *MockUserDBI) TransitionRemoteCommand(
	commandID, fromState, toState string, executionExpiresAt *time.Time,
) (bool, error) {
	args := m.Called(commandID, fromState, toState, executionExpiresAt)
	return args.Bool(0), args.Error(1)
}

func (m *MockUserDBI) StoreRemoteCommandResult(
	commandID, fromState, status string, result json.RawMessage, errorCode string,
) (bool, error) {
	args := m.Called(commandID, fromState, status, result, errorCode)
	return args.Bool(0), args.Error(1)
}

func (m *MockUserDBI) MarkRemoteCommandResultReported(commandID string) error {
	if err := m.Called(commandID).Error(0); err != nil {
		return fmt.Errorf("mock UserDBI mark remote command result reported failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) ListUnreportedRemoteCommands(limit int) ([]database.RemoteCommand, error) {
	args := m.Called(limit)
	commands, ok := args.Get(0).([]database.RemoteCommand)
	if !ok && args.Get(0) != nil {
		return nil, errors.New("mock UserDBI list unreported remote commands returned invalid list")
	}
	if err := args.Error(1); err != nil {
		return commands, fmt.Errorf("mock UserDBI list unreported remote commands failed: %w", err)
	}
	return commands, nil
}

func (m *MockUserDBI) ListRecentRemoteCommands(limit int) ([]database.RemoteCommand, error) {
	args := m.Called(limit)
	commands, ok := args.Get(0).([]database.RemoteCommand)
	if !ok && args.Get(0) != nil {
		return nil, errors.New("mock UserDBI list recent remote commands returned invalid list")
	}
	if err := args.Error(1); err != nil {
		return commands, fmt.Errorf("mock UserDBI list recent remote commands failed: %w", err)
	}
	return commands, nil
}

func (m *MockUserDBI) PruneRemoteCommands(before time.Time) (int64, error) {
	args := m.Called(before)
	removed, ok := args.Get(0).(int64)
	if !ok {
		return 0, errors.New("mock UserDBI prune remote commands returned invalid count")
	}
	if err := args.Error(1); err != nil {
		return removed, fmt.Errorf("mock UserDBI prune remote commands failed: %w", err)
	}
	return removed, nil
}

func (m *MockUserDBI) Backup(reason string, manual bool) (database.BackupInfo, error) {
	args := m.Called(reason, manual)
	info, ok := args.Get(0).(database.BackupInfo)
	if !ok {
		return database.BackupInfo{}, errors.New("mock UserDBI backup returned invalid backup info")
	}
	if err := args.Error(1); err != nil {
		return info, fmt.Errorf("mock UserDBI backup failed: %w", err)
	}
	return info, nil
}

func (m *MockUserDBI) BackupForUpdate(
	targetVersion string,
) (database.BackupInfo, func() error, error) {
	args := m.Called(targetVersion)
	info, ok := args.Get(0).(database.BackupInfo)
	if !ok {
		return database.BackupInfo{}, nil, errors.New("mock UserDBI update backup returned invalid backup info")
	}
	resume, ok := args.Get(1).(func() error)
	if !ok {
		return info, nil, errors.New("mock UserDBI update backup returned invalid resume function")
	}
	if err := args.Error(2); err != nil {
		return info, resume, fmt.Errorf("mock UserDBI update backup failed: %w", err)
	}
	return info, resume, nil
}

func (m *MockUserDBI) BackupForTransfer(
	ctx context.Context, reason string,
) (database.BackupInfo, func() error, error) {
	args := m.Called(ctx, reason)
	info, ok := args.Get(0).(database.BackupInfo)
	if !ok {
		return database.BackupInfo{}, nil, errors.New("mock UserDBI transfer backup returned invalid backup info")
	}
	cleanup, ok := args.Get(1).(func() error)
	if !ok {
		return info, nil, errors.New("mock UserDBI transfer backup returned invalid cleanup")
	}
	if err := args.Error(2); err != nil {
		return info, cleanup, fmt.Errorf("mock UserDBI transfer backup failed: %w", err)
	}
	return info, cleanup, nil
}

func (m *MockUserDBI) EnsureRecentBackup(maxAge time.Duration) (database.BackupInfo, bool, error) {
	args := m.Called(maxAge)
	info, ok := args.Get(0).(database.BackupInfo)
	if !ok {
		return database.BackupInfo{}, false, errors.New(
			"mock UserDBI ensure recent backup returned invalid backup info",
		)
	}
	created, ok := args.Get(1).(bool)
	if !ok {
		return info, false, errors.New("mock UserDBI ensure recent backup returned invalid created flag")
	}
	if err := args.Error(2); err != nil {
		return info, created, fmt.Errorf("mock UserDBI ensure recent backup failed: %w", err)
	}
	return info, created, nil
}

func (m *MockUserDBI) ListBackups() ([]database.BackupInfo, error) {
	args := m.Called()
	if backups, ok := args.Get(0).([]database.BackupInfo); ok {
		if err := args.Error(1); err != nil {
			return backups, fmt.Errorf("mock UserDBI list backups failed: %w", err)
		}
		return backups, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock UserDBI list backups failed: %w", err)
	}
	return nil, nil
}

func (m *MockUserDBI) RestoreBackup(name string) (database.RestoreInfo, error) {
	args := m.Called(name)
	info, ok := args.Get(0).(database.RestoreInfo)
	if !ok {
		return database.RestoreInfo{}, errors.New("mock UserDBI restore backup returned invalid restore info")
	}
	if err := args.Error(1); err != nil {
		return info, fmt.Errorf("mock UserDBI restore backup failed: %w", err)
	}
	return info, nil
}

func (m *MockUserDBI) IntegrityReport() []string {
	args := m.Called()
	if report, ok := args.Get(0).([]string); ok {
		return report
	}
	return nil
}

func (m *MockUserDBI) MarkCorrupt(reason string) {
	m.Called(reason)
}

func (m *MockUserDBI) IsMarkedCorrupt() bool {
	args := m.Called()
	marked, ok := args.Get(0).(bool)
	return ok && marked
}

func (m *MockUserDBI) ClearCorruptMarker() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock UserDBI clear corrupt marker failed: %w", err)
	}
	return nil
}

func (m *MockUserDBI) NoteCorruption(err error) bool {
	args := m.Called(err)
	marked, ok := args.Get(0).(bool)
	return ok && marked
}

func (m *MockUserDBI) RecoverFromCorruption() (database.RestoreInfo, error) {
	args := m.Called()
	info, ok := args.Get(0).(database.RestoreInfo)
	if !ok {
		return database.RestoreInfo{}, errors.New("mock UserDBI recover returned invalid restore info")
	}
	if err := args.Error(1); err != nil {
		return info, fmt.Errorf("mock UserDBI recover from corruption failed: %w", err)
	}
	return info, nil
}

// MockMediaDBI is a mock implementation of the MediaDBI interface using testify/mock
type MockMediaDBI struct {
	mock.Mock
	mediaWriteArbiter       atomic.Pointer[database.MediaWriteArbiter]
	ScrapeImageSystems      []string
	browseListings          database.BrowseListingCache
	unstubbedMetadataWrites atomic.Uint64
	TransactionCount        int
	OperationsOutsideTxn    int
	ActiveTransaction       bool
	Optimizing              bool
	BrowseCacheRebuilding   bool
	ScrapeImageChangesAll   bool
}

// trackDatabaseOperation tracks whether operations happen inside or outside transactions
func (m *MockMediaDBI) trackDatabaseOperation() {
	if !m.ActiveTransaction {
		m.OperationsOutsideTxn++
	}
}

func (m *MockMediaDBI) hasExpectedCall(method string) bool {
	for _, call := range m.ExpectedCalls {
		if call.Method == method {
			return true
		}
	}
	return false
}

// GenericDBI methods
func (m *MockMediaDBI) Open() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UnsafeGetSQLDb() *sql.DB {
	// Unstubbed returns nil rather than panicking: callers are diagnostics that
	// already handle a database with no open handle, and a test that does not
	// care about them should not have to stub this.
	if !m.hasExpectation("UnsafeGetSQLDb") {
		return nil
	}
	args := m.Called()
	if db, ok := args.Get(0).(*sql.DB); ok {
		return db
	}
	return nil
}

func (m *MockMediaDBI) Truncate() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) Allocate() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) MigrateUp() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) Vacuum() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) Close() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

// GetMediaByText is a convenience method for testing - wraps SearchMediaPathExact
func (m *MockMediaDBI) GetMediaByText(query string) (database.Media, error) {
	args := m.Called(query)
	if media, ok := args.Get(0).(database.Media); ok {
		if err := args.Error(1); err != nil {
			return media, fmt.Errorf("mock operation failed: %w", err)
		}
		return media, nil
	}
	if err := args.Error(1); err != nil {
		return database.Media{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Media{}, nil
}

func (m *MockMediaDBI) GetDBPath() string {
	// Unstubbed returns "" rather than panicking, for the same reason as
	// UnsafeGetSQLDb above.
	if !m.hasExpectation("GetDBPath") {
		return ""
	}
	args := m.Called()
	return args.String(0)
}

// MediaDBI specific methods - Transaction handling
func (m *MockMediaDBI) BeginTransaction(batchEnabled bool) error {
	args := m.Called(batchEnabled)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	// Track transaction state for tests
	m.TransactionCount++
	m.ActiveTransaction = true
	return nil
}

func (m *MockMediaDBI) CommitTransaction() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	// Track transaction state for tests
	m.ActiveTransaction = false
	return nil
}

func (m *MockMediaDBI) CommitTransactionWithOptions(options database.TransactionOptions) error {
	args := m.Called(options)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	// Track transaction state for tests
	m.ActiveTransaction = false
	return nil
}

func (m *MockMediaDBI) FlushBatchInserters() error {
	// Infrastructure call during indexing; treat as a no-op unless a test sets
	// an explicit expectation, so callers don't have to wire it up everywhere.
	if !m.hasExpectedCall("FlushBatchInserters") {
		return nil
	}
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RollbackTransaction() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	// Track transaction state for tests
	m.ActiveTransaction = false
	return nil
}

func (m *MockMediaDBI) StageScannedMedia(media *database.ScanStagedMedia) error {
	// Per-file staging call during indexing; a no-op unless a test wires an
	// explicit expectation, mirroring FlushBatchInserters.
	if !m.hasExpectedCall("StageScannedMedia") {
		return nil
	}
	args := m.Called(media)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) ReconcileStagedSystem(
	ctx context.Context, systemID string, opts database.ScanReconcileOpts,
) (database.ScanReconcileStats, error) {
	// Default mirrors a system with no staged files and no DB rows: reconcile
	// is a no-op and the scanner marks the system complete without a commit.
	if !m.hasExpectedCall("ReconcileStagedSystem") {
		return database.ScanReconcileStats{}, nil
	}
	args := m.Called(ctx, systemID, opts)
	stats, ok := args.Get(0).(database.ScanReconcileStats)
	if !ok {
		stats = database.ScanReconcileStats{}
	}
	if err := args.Error(1); err != nil {
		return stats, fmt.Errorf("mock operation failed: %w", err)
	}
	return stats, nil
}

func (m *MockMediaDBI) ClearScanStage() error {
	if !m.hasExpectedCall("ClearScanStage") {
		return nil
	}
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) SeedCanonicalTagDefinitions(ctx context.Context) error {
	if !m.hasExpectedCall("SeedCanonicalTagDefinitions") {
		return nil
	}
	args := m.Called(ctx)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) Exists() bool {
	args := m.Called()
	return args.Bool(0)
}

func (m *MockMediaDBI) WALCheckpoint() error {
	if !m.hasExpectation("WALCheckpoint") {
		return nil
	}
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) QuickCheck() (bool, error) {
	if !m.hasExpectation("QuickCheck") {
		return true, nil
	}
	args := m.Called()
	if err := args.Error(1); err != nil {
		return args.Bool(0), fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockMediaDBI) IntegrityReport() []string {
	if !m.hasExpectation("IntegrityReport") {
		return []string{"ok"}
	}
	args := m.Called()
	if report, ok := args.Get(0).([]string); ok {
		return report
	}
	return nil
}

func (m *MockMediaDBI) MarkCorrupt(reason string) {
	if !m.hasExpectation("MarkCorrupt") {
		return
	}
	m.Called(reason)
}

func (m *MockMediaDBI) IsMarkedCorrupt() bool {
	if !m.hasExpectation("IsMarkedCorrupt") {
		return false
	}
	args := m.Called()
	return args.Bool(0)
}

func (m *MockMediaDBI) ClearCorruptMarker() error {
	if !m.hasExpectation("ClearCorruptMarker") {
		return nil
	}
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) NoteCorruption(err error) bool {
	if !m.hasExpectation("NoteCorruption") {
		return false
	}
	args := m.Called(err)
	return args.Bool(0)
}

func (m *MockMediaDBI) StoragePageSizeOutdated() bool {
	if !m.hasExpectation("StoragePageSizeOutdated") {
		return false
	}
	return m.Called().Bool(0)
}

func (m *MockMediaDBI) Recreate(keepBackup bool) error {
	if !m.hasExpectation("Recreate") {
		return nil
	}
	args := m.Called(keepBackup)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UpdateLastGenerated() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetLastGenerated() (time.Time, error) {
	args := m.Called()
	if t, ok := args.Get(0).(time.Time); ok {
		if err := args.Error(1); err != nil {
			return t, fmt.Errorf("mock operation failed: %w", err)
		}
		return t, nil
	}
	if err := args.Error(1); err != nil {
		return time.Time{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return time.Time{}, nil
}

// Search methods
func (m *MockMediaDBI) SearchMediaPathExact(
	ctx context.Context, systems []systemdefs.System, query string,
) ([]database.SearchResult, error) {
	args := m.Called(ctx, systems, query)
	if results, ok := args.Get(0).([]database.SearchResult); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaTitleGroups(
	ctx context.Context,
	filters *database.SearchFilters,
) ([]database.SearchTitleGroup, error) {
	args := m.Called(ctx, filters)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if groups, ok := args.Get(0).([]database.SearchTitleGroup); ok {
		return groups, nil
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaWithFilters(
	ctx context.Context,
	filters *database.SearchFilters,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, filters)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaBySlug(
	ctx context.Context, systemID string, slug string, tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, systemID, slug, tags)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaBySecondarySlug(
	ctx context.Context, systemID string, secondarySlug string, tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, systemID, secondarySlug, tags)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaBySlugPrefix(
	ctx context.Context, systemID string, slugPrefix string, tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, systemID, slugPrefix, tags)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SearchMediaBySlugIn(
	ctx context.Context, systemID string, slugs []string, tags []zapscript.TagFilter,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, systemID, slugs, tags)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) TitleCandidates(
	ctx context.Context, systemID, name string, limit int,
) ([]database.TitleCandidate, error) {
	args := m.Called(ctx, systemID, name, limit)
	var results []database.TitleCandidate
	if value, ok := args.Get(0).([]database.TitleCandidate); ok {
		results = value
	}
	if err := args.Error(1); err != nil {
		return results, fmt.Errorf("mock operation failed: %w", err)
	}
	return results, nil
}

func (m *MockMediaDBI) GetTitlesWithPreFilter(
	ctx context.Context, systemID string, minLength, maxLength, minWordCount, maxWordCount int,
) ([]database.MediaTitle, error) {
	args := m.Called(ctx, systemID, minLength, maxLength, minWordCount, maxWordCount)
	if results, ok := args.Get(0).([]database.MediaTitle); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) GetLaunchCommandForMedia(ctx context.Context, systemID, path string) (string, error) {
	args := m.Called(ctx, systemID, path)
	return args.String(0), args.Error(1)
}

func (m *MockMediaDBI) SearchMediaByProperty(
	ctx context.Context,
	systemID string,
	property string,
	value string,
) ([]database.SearchResult, error) {
	args := m.Called(ctx, systemID, property, value)
	if results, ok := args.Get(0).([]database.SearchResult); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) HasMediaPropertyForPath(ctx context.Context, systemID, path, property string) (bool, error) {
	args := m.Called(ctx, systemID, path, property)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockMediaDBI) MediaPathsWithProperty(
	ctx context.Context, systemID, property string,
) (map[string]struct{}, error) {
	args := m.Called(ctx, systemID, property)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if paths, ok := args.Get(0).(map[string]struct{}); ok {
		return paths, nil
	}
	return map[string]struct{}{}, nil
}

func (m *MockMediaDBI) PropertyTextsWithPrefix(ctx context.Context, prefix string) ([]string, error) {
	args := m.Called(ctx, prefix)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if texts, ok := args.Get(0).([]string); ok {
		return texts, nil
	}
	return nil, nil
}

func (m *MockMediaDBI) GetTags(
	ctx context.Context,
	systems []systemdefs.System,
) ([]database.TagInfo, error) {
	args := m.Called(ctx, systems)
	if results, ok := args.Get(0).([]database.TagInfo); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) GetAllUsedTags(ctx context.Context) ([]database.TagInfo, error) {
	args := m.Called(ctx)
	if results, ok := args.Get(0).([]database.TagInfo); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) PopulateSystemTagsCache(ctx context.Context) error {
	args := m.Called(ctx)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

// AnalyzeApproximate mock method
func (m *MockMediaDBI) AnalyzeApproximate() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetSystemTagsCached(
	ctx context.Context,
	systems []systemdefs.System,
) ([]database.TagInfo, error) {
	args := m.Called(ctx, systems)
	if results, ok := args.Get(0).([]database.TagInfo); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) InvalidateSystemTagsCache(
	ctx context.Context,
	systems []systemdefs.System,
) error {
	args := m.Called(ctx, systems)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) IndexedSystems() ([]string, error) {
	args := m.Called()
	if systems, ok := args.Get(0).([]string); ok {
		if err := args.Error(1); err != nil {
			return systems, fmt.Errorf("mock operation failed: %w", err)
		}
		return systems, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) ScopedTagCounts(
	ctx context.Context,
	query *database.ScopedTagsQuery,
) (database.ScopedTags, error) {
	args := m.Called(ctx, query)
	tags, ok := args.Get(0).(database.ScopedTags)
	if !ok {
		tags = database.ScopedTags{}
	}
	if err := args.Error(1); err != nil {
		return tags, fmt.Errorf("mock operation failed: %w", err)
	}
	return tags, nil
}

// SystemCoverCounts mocks counting the media with an image per system.
func (m *MockMediaDBI) SystemCoverCounts(ctx context.Context) ([]database.SystemMediaCount, error) {
	args := m.Called(ctx)
	counts, ok := args.Get(0).([]database.SystemMediaCount)
	if !ok {
		counts = nil
	}
	if err := args.Error(1); err != nil {
		return counts, fmt.Errorf("mock operation failed: %w", err)
	}
	return counts, nil
}

func (m *MockMediaDBI) SystemMediaCounts(
	ctx context.Context,
	tags []zapscript.TagFilter,
	_ bool,
) ([]database.SystemMediaCount, error) {
	args := m.Called(ctx, tags)
	if counts, ok := args.Get(0).([]database.SystemMediaCount); ok {
		if err := args.Error(1); err != nil {
			return counts, fmt.Errorf("mock operation failed: %w", err)
		}
		return counts, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) SystemIndexed(system *systemdefs.System) bool {
	args := m.Called(system)
	return args.Bool(0)
}

func (m *MockMediaDBI) RandomGame(ctx context.Context, systems []systemdefs.System) (database.SearchResult, error) {
	args := m.Called(ctx, systems)
	if result, ok := args.Get(0).(database.SearchResult); ok {
		if err := args.Error(1); err != nil {
			return result, fmt.Errorf("mock operation failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return database.SearchResult{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.SearchResult{}, nil
}

// System CRUD methods
func (m *MockMediaDBI) FindSystem(row database.System) (database.System, error) {
	args := m.Called(row)
	if system, ok := args.Get(0).(database.System); ok {
		if err := args.Error(1); err != nil {
			return system, fmt.Errorf("mock operation failed: %w", err)
		}
		return system, nil
	}
	if err := args.Error(1); err != nil {
		return database.System{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.System{}, nil
}

func (m *MockMediaDBI) FindSystemBySystemID(systemID string) (database.System, error) {
	args := m.Called(systemID)
	if system, ok := args.Get(0).(database.System); ok {
		if err := args.Error(1); err != nil {
			return system, fmt.Errorf("mock operation failed: %w", err)
		}
		return system, nil
	}
	if err := args.Error(1); err != nil {
		return database.System{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.System{}, nil
}

func (m *MockMediaDBI) InsertSystem(row database.System) (database.System, error) {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(row)
	if system, ok := args.Get(0).(database.System); ok {
		if err := args.Error(1); err != nil {
			return system, fmt.Errorf("mock operation failed: %w", err)
		}
		return system, nil
	}
	if err := args.Error(1); err != nil {
		return database.System{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.System{}, nil
}

func (m *MockMediaDBI) FindOrInsertSystem(row database.System) (database.System, error) {
	args := m.Called(row)
	if system, ok := args.Get(0).(database.System); ok {
		if err := args.Error(1); err != nil {
			return system, fmt.Errorf("mock operation failed: %w", err)
		}
		return system, nil
	}
	if err := args.Error(1); err != nil {
		return database.System{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.System{}, nil
}

// MediaTitle CRUD methods
func (m *MockMediaDBI) FindMediaTitle(row *database.MediaTitle) (database.MediaTitle, error) {
	args := m.Called(row)
	if mediaTitle, ok := args.Get(0).(database.MediaTitle); ok {
		if err := args.Error(1); err != nil {
			return mediaTitle, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTitle, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTitle{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTitle{}, nil
}

func (m *MockMediaDBI) InsertMediaTitle(row *database.MediaTitle) (database.MediaTitle, error) {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(row)
	if mediaTitle, ok := args.Get(0).(database.MediaTitle); ok {
		if err := args.Error(1); err != nil {
			return mediaTitle, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTitle, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTitle{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTitle{}, nil
}

func (m *MockMediaDBI) FindOrInsertMediaTitle(row *database.MediaTitle) (database.MediaTitle, error) {
	args := m.Called(row)
	if mediaTitle, ok := args.Get(0).(database.MediaTitle); ok {
		if err := args.Error(1); err != nil {
			return mediaTitle, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTitle, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTitle{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTitle{}, nil
}

// Media CRUD methods
//
//nolint:gocritic // matches MediaDBI value-parameter signature
func (m *MockMediaDBI) FindMedia(row database.Media) (database.Media, error) {
	args := m.Called(row)
	if media, ok := args.Get(0).(database.Media); ok {
		if err := args.Error(1); err != nil {
			return media, fmt.Errorf("mock operation failed: %w", err)
		}
		return media, nil
	}
	if err := args.Error(1); err != nil {
		return database.Media{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Media{}, nil
}

//nolint:gocritic // matches MediaDBI value-parameter signature
func (m *MockMediaDBI) InsertMedia(row database.Media) (database.Media, error) {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(row)
	if media, ok := args.Get(0).(database.Media); ok {
		if err := args.Error(1); err != nil {
			return media, fmt.Errorf("mock operation failed: %w", err)
		}
		return media, nil
	}
	if err := args.Error(1); err != nil {
		return database.Media{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Media{}, nil
}

//nolint:gocritic // matches MediaDBI value-parameter signature
func (m *MockMediaDBI) FindOrInsertMedia(row database.Media) (database.Media, error) {
	args := m.Called(row)
	if media, ok := args.Get(0).(database.Media); ok {
		if err := args.Error(1); err != nil {
			return media, fmt.Errorf("mock operation failed: %w", err)
		}
		return media, nil
	}
	if err := args.Error(1); err != nil {
		return database.Media{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Media{}, nil
}

func (m *MockMediaDBI) DeleteMediaTag(mediaDBID, tagDBID int64) error {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(mediaDBID, tagDBID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) SetMediaTagMembership(
	ctx context.Context, ref database.MediaTagRef, mediaDBIDs []int64,
) (bool, error) {
	args := m.Called(ctx, ref, mediaDBIDs)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock operation failed: %w", err)
	}
	// A change clears the listing cache, as MediaDB's does.
	if args.Bool(0) {
		m.browseListings.Clear()
	}
	return args.Bool(0), nil
}

func (m *MockMediaDBI) ListMediaTagValues(ctx context.Context, tagType, valuePrefix string) ([]string, error) {
	args := m.Called(ctx, tagType, valuePrefix)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if values, ok := args.Get(0).([]string); ok {
		return values, nil
	}
	return nil, nil
}

func (m *MockMediaDBI) UpdateMediaTags(
	ctx context.Context,
	mediaDBID int64,
	remove []database.MediaTagRef,
	add []database.MediaTagRef,
) error {
	args := m.Called(ctx, mediaDBID, remove, add)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

// TagType CRUD methods
func (m *MockMediaDBI) FindTagType(row database.TagType) (database.TagType, error) {
	args := m.Called(row)
	if tagType, ok := args.Get(0).(database.TagType); ok {
		if err := args.Error(1); err != nil {
			return tagType, fmt.Errorf("mock operation failed: %w", err)
		}
		return tagType, nil
	}
	if err := args.Error(1); err != nil {
		return database.TagType{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.TagType{}, nil
}

func (m *MockMediaDBI) InsertTagType(row database.TagType) (database.TagType, error) {
	args := m.Called(row)
	if tagType, ok := args.Get(0).(database.TagType); ok {
		if err := args.Error(1); err != nil {
			return tagType, fmt.Errorf("mock operation failed: %w", err)
		}
		return tagType, nil
	}
	if err := args.Error(1); err != nil {
		return database.TagType{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.TagType{}, nil
}

func (m *MockMediaDBI) FindOrInsertTagType(row database.TagType) (database.TagType, error) {
	args := m.Called(row)
	if tagType, ok := args.Get(0).(database.TagType); ok {
		if err := args.Error(1); err != nil {
			return tagType, fmt.Errorf("mock operation failed: %w", err)
		}
		return tagType, nil
	}
	if err := args.Error(1); err != nil {
		return database.TagType{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.TagType{}, nil
}

// Tag CRUD methods
func (m *MockMediaDBI) FindTag(row database.Tag) (database.Tag, error) {
	args := m.Called(row)
	if tag, ok := args.Get(0).(database.Tag); ok {
		if err := args.Error(1); err != nil {
			return tag, fmt.Errorf("mock operation failed: %w", err)
		}
		return tag, nil
	}
	if err := args.Error(1); err != nil {
		return database.Tag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Tag{}, nil
}

func (m *MockMediaDBI) InsertTag(row database.Tag) (database.Tag, error) {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(row)
	if tag, ok := args.Get(0).(database.Tag); ok {
		if err := args.Error(1); err != nil {
			return tag, fmt.Errorf("mock operation failed: %w", err)
		}
		return tag, nil
	}
	if err := args.Error(1); err != nil {
		return database.Tag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Tag{}, nil
}

func (m *MockMediaDBI) FindOrInsertTag(row database.Tag) (database.Tag, error) {
	args := m.Called(row)
	if tag, ok := args.Get(0).(database.Tag); ok {
		if err := args.Error(1); err != nil {
			return tag, fmt.Errorf("mock operation failed: %w", err)
		}
		return tag, nil
	}
	if err := args.Error(1); err != nil {
		return database.Tag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.Tag{}, nil
}

// MediaTag CRUD methods
func (m *MockMediaDBI) FindMediaTag(row database.MediaTag) (database.MediaTag, error) {
	args := m.Called(row)
	if mediaTag, ok := args.Get(0).(database.MediaTag); ok {
		if err := args.Error(1); err != nil {
			return mediaTag, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTag, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTag{}, nil
}

func (m *MockMediaDBI) InsertMediaTag(row database.MediaTag) (database.MediaTag, error) {
	m.trackDatabaseOperation() // Track if called outside transaction
	args := m.Called(row)
	if mediaTag, ok := args.Get(0).(database.MediaTag); ok {
		if err := args.Error(1); err != nil {
			return mediaTag, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTag, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTag{}, nil
}

func (m *MockMediaDBI) FindOrInsertMediaTag(row database.MediaTag) (database.MediaTag, error) {
	args := m.Called(row)
	if mediaTag, ok := args.Get(0).(database.MediaTag); ok {
		if err := args.Error(1); err != nil {
			return mediaTag, fmt.Errorf("mock operation failed: %w", err)
		}
		return mediaTag, nil
	}
	if err := args.Error(1); err != nil {
		return database.MediaTag{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.MediaTag{}, nil
}

func (m *MockMediaDBI) SetOptimizationStatus(status string) error {
	args := m.Called(status)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetOptimizationStatus() (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockMediaDBI) SetOptimizationStep(step string) error {
	args := m.Called(step)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetOptimizationStep() (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

// IsOptimizing backs the fields directly (no m.Called()) so the many callers of
// the media status query don't each need to stub it. Tests that care about a
// full RunBackgroundOptimization pass set Optimizing directly; tests exercising
// the browse-cache self-heal use BeginBrowseCacheRebuild/EndBrowseCacheRebuild.
func (m *MockMediaDBI) getMediaWriteArbiter() *database.MediaWriteArbiter {
	if arbiter := m.mediaWriteArbiter.Load(); arbiter != nil {
		return arbiter
	}
	arbiter := &database.MediaWriteArbiter{}
	if m.mediaWriteArbiter.CompareAndSwap(nil, arbiter) {
		return arbiter
	}
	return m.mediaWriteArbiter.Load()
}

func (m *MockMediaDBI) AcquireMediaWrite(
	operation database.MediaWriteOperation,
) (*database.MediaWriteLease, error) {
	lease, err := m.getMediaWriteArbiter().TryAcquire(operation)
	if err != nil {
		return nil, fmt.Errorf("mock acquire media database write operation: %w", err)
	}
	return lease, nil
}

func (m *MockMediaDBI) ActiveMediaWriteOperation() database.MediaWriteOperation {
	return m.getMediaWriteArbiter().Active()
}

func (m *MockMediaDBI) IsOptimizing() bool {
	return m.Optimizing || m.BrowseCacheRebuilding
}

func (m *MockMediaDBI) BeginBrowseCacheRebuild() {
	m.BrowseCacheRebuilding = true
}

func (m *MockMediaDBI) EndBrowseCacheRebuild() {
	m.BrowseCacheRebuilding = false
}

func (m *MockMediaDBI) RunBackgroundOptimization(
	statusCallback func(optimizing bool), pauser *syncutil.Pauser,
) {
	lease, err := m.AcquireMediaWrite(database.MediaWriteOperationOptimization)
	if err != nil {
		return
	}
	defer lease.Release()
	m.Called(statusCallback, pauser)
}

func (m *MockMediaDBI) RunBackgroundOptimizationWithLease(
	statusCallback func(optimizing bool), pauser *syncutil.Pauser, lease *database.MediaWriteLease,
) error {
	if !lease.ValidFor(database.MediaWriteOperationOptimization) {
		lease.Release()
		return database.ErrMediaWriteLease
	}
	defer lease.Release()
	args := m.Called(statusCallback, pauser, lease)
	if len(args) == 0 {
		return nil
	}
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock background optimization with lease failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) TemporaryRepairJobsPending(ctx context.Context) (bool, error) {
	args := m.Called(ctx)
	if err := args.Error(1); err != nil {
		return args.Bool(0), fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Bool(0), nil
}

func (m *MockMediaDBI) WaitForBackgroundOperations() {
	m.Called()
}

func (m *MockMediaDBI) BeginRecovery() {
	m.Called()
}

func (m *MockMediaDBI) EndRecovery() {
	m.Called()
}

func (m *MockMediaDBI) TrackBackgroundOperation() {
	m.Called()
}

func (m *MockMediaDBI) HasBackgroundOperations() bool {
	if !m.hasExpectation("HasBackgroundOperations") {
		return false
	}
	args := m.Called()
	return args.Bool(0)
}

func (m *MockMediaDBI) SetIndexingConnBoost(active bool) {
	m.Called(active)
}

func (m *MockMediaDBI) BackgroundOperationDone() {
	m.Called()
}

func (*MockMediaDBI) SetIndexingCacheSize(_ bool) {
	// No-op for mock — cache_size is a SQLite-specific optimization
}

func (*MockMediaDBI) SetWALAutoCheckpoint(_ int) {
	// No-op for mock — WAL autocheckpoint is a SQLite-specific optimization.
}

func (m *MockMediaDBI) DropSecondaryIndexes() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock drop indexes failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) CreateSecondaryIndexes() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock create indexes failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) SetIndexingStatus(status string) error {
	args := m.Called(status)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetIndexingStatus() (string, error) {
	if !m.hasExpectation("GetIndexingStatus") {
		return "", nil
	}
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockMediaDBI) GetIndexResumeAttempts() (int, error) {
	args := m.Called()
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Int(0), nil
}

func (m *MockMediaDBI) IncrementIndexResumeAttempts() (int, error) {
	args := m.Called()
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Int(0), nil
}

func (m *MockMediaDBI) ResetIndexResumeAttempts() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetIndexResumeCheckpoint() (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

// The indexing current/skipped system methods return zero values when a test
// sets no expectation, so indexing tests that do not exercise auto-resume
// skipping need not stub them.
func (m *MockMediaDBI) SetIndexingCurrentSystem(systemID string) error {
	if !m.hasExpectedCall("SetIndexingCurrentSystem") {
		return nil
	}
	args := m.Called(systemID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetIndexingCurrentSystem() (string, error) {
	if !m.hasExpectedCall("GetIndexingCurrentSystem") {
		return "", nil
	}
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockMediaDBI) SetIndexingSkippedSystems(systemIDs []string) error {
	if !m.hasExpectedCall("SetIndexingSkippedSystems") {
		return nil
	}
	args := m.Called(systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetIndexingSkippedSystems() ([]string, error) {
	if !m.hasExpectedCall("GetIndexingSkippedSystems") {
		return nil, nil
	}
	args := m.Called()
	systems, ok := args.Get(0).([]string)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetIndexingSkippedSystems returned %T, want []string", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return systems, nil
}

func (m *MockMediaDBI) SetIndexResumeCheckpoint(checkpoint string) error {
	args := m.Called(checkpoint)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) hasExpectation(method string) bool {
	for _, call := range m.ExpectedCalls {
		if call.Method == method {
			return true
		}
	}
	return false
}

func (m *MockMediaDBI) SetScrapingStatus(status string) error {
	if !m.hasExpectation("SetScrapingStatus") {
		return nil
	}
	args := m.Called(status)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetScrapingStatus() (string, error) {
	if !m.hasExpectation("GetScrapingStatus") {
		return "", nil
	}
	args := m.Called()
	return args.String(0), args.Error(1)
}

//nolint:gocritic // Implements the existing MediaDBI value-parameter contract.
func (m *MockMediaDBI) SetScrapingOperation(operation database.ScrapingOperation) error {
	if !m.hasExpectation("SetScrapingOperation") {
		return nil
	}
	args := m.Called(operation)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetScrapingOperation() (database.ScrapingOperation, bool, error) {
	if !m.hasExpectation("GetScrapingOperation") {
		return database.ScrapingOperation{}, false, nil
	}
	args := m.Called()
	operation, ok := args.Get(0).(database.ScrapingOperation)
	if !ok {
		operation = database.ScrapingOperation{}
	}
	return operation, args.Bool(1), args.Error(2)
}

func (m *MockMediaDBI) ClearScrapingOperation() error {
	if !m.hasExpectation("ClearScrapingOperation") {
		return nil
	}
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) SetLastIndexedSystem(systemID string) error {
	args := m.Called(systemID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetLastIndexedSystem() (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockMediaDBI) SetIndexingSystems(systemIDs []string) error {
	args := m.Called(systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetIndexingSystems() ([]string, error) {
	args := m.Called()
	if systems, ok := args.Get(0).([]string); ok {
		if err := args.Error(1); err != nil {
			return systems, fmt.Errorf("mock operation failed: %w", err)
		}
		return systems, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) TruncateSystems(systemIDs []string) error {
	args := m.Called(systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) CleanMediaOrphans(ctx context.Context) (int64, error) {
	args := m.Called(ctx)
	if id, ok := args.Get(0).(int64); ok {
		if err := args.Error(1); err != nil {
			return id, fmt.Errorf("mock operation failed: %w", err)
		}
		return id, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

// Batch insert control methods
func (m *MockMediaDBI) EnableBatchInserts(enable bool) {
	m.Called(enable)
}

func (m *MockMediaDBI) SetBatchSize(size int) {
	m.Called(size)
}

// GetAll* methods for populating scan state maps
func (m *MockMediaDBI) GetAllSystems() ([]database.System, error) {
	args := m.Called()
	if systems, ok := args.Get(0).([]database.System); ok {
		if err := args.Error(1); err != nil {
			return systems, fmt.Errorf("mock operation failed: %w", err)
		}
		return systems, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return []database.System{}, nil
}

func (m *MockMediaDBI) ReplaceHiddenDirectories(
	ctx context.Context, dirs []database.HiddenDirectory,
) (bool, error) {
	if !m.hasExpectedCall("ReplaceHiddenDirectories") {
		return false, nil // default mock behavior for tests that hide no folders
	}
	args := m.Called(ctx, dirs)
	if args.Bool(0) && args.Error(1) == nil {
		m.browseListings.Clear()
	}
	return args.Bool(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) HasMediaUnderDirectory(ctx context.Context, systemDBID int64, path string) (bool, error) {
	if !m.hasExpectedCall("HasMediaUnderDirectory") {
		return false, nil // default mock behavior for tests that address no folders
	}
	args := m.Called(ctx, systemDBID, path)
	return args.Bool(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) MediaPreferencesRevision(ctx context.Context) (string, error) {
	args := m.Called(ctx)
	if err := args.Error(1); err != nil {
		return "", fmt.Errorf("mock media preferences revision failed: %w", err)
	}
	return args.String(0), nil
}

func (m *MockMediaDBI) GetExistingMediaUserData(ctx context.Context) ([]database.MediaUserData, error) {
	args := m.Called(ctx)
	if data, ok := args.Get(0).([]database.MediaUserData); ok {
		if err := args.Error(1); err != nil {
			return data, fmt.Errorf("mock operation failed: %w", err)
		}
		return data, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return []database.MediaUserData{}, nil
}

// GetTitlesBySystemID mock method for per-system lazy loading during resume
func (m *MockMediaDBI) GetTitlesBySystemID(systemID string) ([]database.TitleWithSystem, error) {
	// Try to get mock expectations, but don't fail if none are set
	if len(m.ExpectedCalls) > 0 {
		for _, call := range m.ExpectedCalls {
			if call.Method == "GetTitlesBySystemID" {
				args := m.Called(systemID)
				if titles, ok := args.Get(0).([]database.TitleWithSystem); ok {
					if err := args.Error(1); err != nil {
						return titles, fmt.Errorf("mock operation failed: %w", err)
					}
					return titles, nil
				}
				if err := args.Error(1); err != nil {
					return nil, fmt.Errorf("mock operation failed: %w", err)
				}
				return []database.TitleWithSystem{}, nil
			}
		}
	}
	// Default behavior when no expectations are set - return empty slice
	return []database.TitleWithSystem{}, nil
}

// GetMediaBySystemID mock method for per-system lazy loading during resume
func (m *MockMediaDBI) GetScrapeMedia(
	ctx context.Context, scope database.ScrapeScope,
) ([]database.MediaFullRow, error) {
	args := m.Called(ctx, scope)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock scoped media: %w", err)
	}
	rows, ok := args.Get(0).([]database.MediaFullRow)
	if !ok {
		return nil, nil //nolint:nilnil // Mock nil represents no matching rows.
	}
	return rows, nil
}

func (m *MockMediaDBI) GetScopedScrapeMediaIDs(
	ctx context.Context, scope database.ScrapeScope, scraperID, runID string,
) (map[int64]struct{}, error) {
	args := m.Called(ctx, scope, scraperID, runID)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock scoped markers: %w", err)
	}
	ids, ok := args.Get(0).(map[int64]struct{})
	if !ok {
		return nil, nil //nolint:nilnil // Mock nil represents no matching markers.
	}
	return ids, nil
}

func (m *MockMediaDBI) GetMediaBySystemID(systemID string) ([]database.MediaWithFullPath, error) {
	// Try to get mock expectations, but don't fail if none are set
	if len(m.ExpectedCalls) > 0 {
		for _, call := range m.ExpectedCalls {
			if call.Method == "GetMediaBySystemID" {
				args := m.Called(systemID)
				if media, ok := args.Get(0).([]database.MediaWithFullPath); ok {
					if err := args.Error(1); err != nil {
						return media, fmt.Errorf("mock operation failed: %w", err)
					}
					return media, nil
				}
				if err := args.Error(1); err != nil {
					return nil, fmt.Errorf("mock operation failed: %w", err)
				}
				return []database.MediaWithFullPath{}, nil
			}
		}
	}
	// Default behavior when no expectations are set - return empty slice
	return []database.MediaWithFullPath{}, nil
}

// ForEachTitleBySystemID streams the mock's GetTitlesBySystemID result, so
// tests set expectations on that method either way.
func (m *MockMediaDBI) ForEachTitleBySystemID(
	ctx context.Context, systemID string, fn func(*database.TitleWithSystem) error,
) error {
	titles, err := m.GetTitlesBySystemID(systemID)
	if err != nil {
		return err
	}
	for i := range titles {
		if err := ctx.Err(); err != nil {
			return err //nolint:wrapcheck // mirrors the real stream's context error
		}
		if err := fn(&titles[i]); err != nil {
			return err
		}
	}
	return nil
}

// GetMediaPageBySystemID pages the mock's GetMediaBySystemID result in path
// order, so tests set expectations on that method either way.
func (m *MockMediaDBI) GetMediaPageBySystemID(
	_ context.Context, systemID, afterPath string, limit int,
) ([]database.MediaWithFullPath, error) {
	media, err := m.GetMediaBySystemID(systemID)
	if err != nil {
		return nil, err
	}
	sorted := slices.Clone(media)
	slices.SortStableFunc(sorted, func(a, b database.MediaWithFullPath) int {
		return strings.Compare(a.Path, b.Path)
	})
	page := make([]database.MediaWithFullPath, 0, limit)
	for i := range sorted {
		if sorted[i].Path <= afterPath {
			continue
		}
		if len(page) == limit {
			break
		}
		page = append(page, sorted[i])
	}
	return page, nil
}

// ForEachMediaBySystemID streams the mock's GetMediaBySystemID result, so
// tests set expectations on that method either way.
func (m *MockMediaDBI) ForEachMediaBySystemID(
	ctx context.Context, systemID string, fn func(*database.MediaWithFullPath) error,
) error {
	media, err := m.GetMediaBySystemID(systemID)
	if err != nil {
		return err
	}
	for i := range media {
		if err := ctx.Err(); err != nil {
			return err //nolint:wrapcheck // mirrors the real stream's context error
		}
		if err := fn(&media[i]); err != nil {
			return err
		}
	}
	return nil
}

func (m *MockMediaDBI) SyncLinkedMedia(
	ctx context.Context, systemIDs []string, scope *database.ScrapeScope,
) error {
	if !m.hasExpectedCall("SyncLinkedMedia") {
		return nil
	}
	if err := m.Called(ctx, systemIDs, scope).Error(0); err != nil {
		return fmt.Errorf("mock SyncLinkedMedia failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetMediaLinkTarget(
	ctx context.Context, mediaDBID int64,
) (targetDBID int64, linked bool, err error) {
	if !m.hasExpectedCall("GetMediaLinkTarget") {
		return 0, false, nil
	}
	args := m.Called(ctx, mediaDBID)
	targetDBID, ok := args.Get(0).(int64)
	if !ok && args.Get(0) != nil {
		return 0, false, fmt.Errorf("mock GetMediaLinkTarget returned %T, want int64", args.Get(0))
	}
	if err = args.Error(2); err != nil {
		return 0, false, fmt.Errorf("mock GetMediaLinkTarget failed: %w", err)
	}
	return targetDBID, args.Bool(1), nil
}

func (m *MockMediaDBI) GetMediaLinkTargets(ctx context.Context, mediaDBIDs []int64) (map[int64]int64, error) {
	if !m.hasExpectedCall("GetMediaLinkTargets") {
		return map[int64]int64{}, nil
	}
	args := m.Called(ctx, mediaDBIDs)
	targets, ok := args.Get(0).(map[int64]int64)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaLinkTargets returned %T, want map[int64]int64", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetMediaLinkTargets failed: %w", err)
	}
	return targets, nil
}

func (m *MockMediaDBI) RecomputeVersionGroups(ctx context.Context, systemIDs []string) error {
	if !m.hasExpectedCall("RecomputeVersionGroups") {
		return nil
	}
	if err := m.Called(ctx, systemIDs).Error(0); err != nil {
		return fmt.Errorf("mock RecomputeVersionGroups failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RecomputeVersionCounts(ctx context.Context, systemIDs []string) error {
	if !m.hasExpectedCall("RecomputeVersionCounts") {
		return nil
	}
	if err := m.Called(ctx, systemIDs).Error(0); err != nil {
		return fmt.Errorf("mock RecomputeVersionCounts failed: %w", err)
	}
	return nil
}

// MetadataWrites reads a new count on every call when unstubbed, so code that
// skips work when nothing was written still does it against the mock. A stub
// may return a uint64 or a func() uint64 read at each call.
func (m *MockMediaDBI) MetadataWrites() uint64 {
	if !m.hasExpectedCall("MetadataWrites") {
		return m.unstubbedMetadataWrites.Add(1)
	}
	switch count := m.Called().Get(0).(type) {
	case uint64:
		return count
	case func() uint64:
		return count()
	default:
		return 0
	}
}

// GetTitleVersionGroups answers every title as its own group when unstubbed,
// which is what a library with no linked titles returns.
func (m *MockMediaDBI) GetTitleFacetTags(
	ctx context.Context, titleDBIDs []int64, tagTypes []string,
) ([]database.TitleFacetTag, error) {
	if !m.hasExpectedCall("GetTitleFacetTags") {
		return nil, nil
	}
	args := m.Called(ctx, titleDBIDs, tagTypes)
	facets, ok := args.Get(0).([]database.TitleFacetTag)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetTitleFacetTags returned %T, want []database.TitleFacetTag", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetTitleFacetTags failed: %w", err)
	}
	return facets, nil
}

func (m *MockMediaDBI) CountTitlesByTag(ctx context.Context, tagDBIDs []int64, limit int) (map[int64]int, error) {
	if !m.hasExpectedCall("CountTitlesByTag") {
		return map[int64]int{}, nil
	}
	args := m.Called(ctx, tagDBIDs, limit)
	counts, ok := args.Get(0).(map[int64]int)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock CountTitlesByTag returned %T, want map[int64]int", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock CountTitlesByTag failed: %w", err)
	}
	return counts, nil
}

func (m *MockMediaDBI) FindTitlesSharingTags(
	ctx context.Context, tags []database.WeightedTag, excludeTitleDBIDs []int64, systemIDs []string, limit int,
) ([]database.TagSharingTitle, error) {
	if !m.hasExpectedCall("FindTitlesSharingTags") {
		return nil, nil
	}
	args := m.Called(ctx, tags, excludeTitleDBIDs, systemIDs, limit)
	candidates, ok := args.Get(0).([]database.TagSharingTitle)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock FindTitlesSharingTags returned %T, want []database.TagSharingTitle", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock FindTitlesSharingTags failed: %w", err)
	}
	return candidates, nil
}

func (m *MockMediaDBI) GetMediaTagsOfType(
	ctx context.Context, mediaDBIDs []int64, tagType string,
) (map[int64][]database.TagInfo, error) {
	if !m.hasExpectedCall("GetMediaTagsOfType") {
		return map[int64][]database.TagInfo{}, nil
	}
	args := m.Called(ctx, mediaDBIDs, tagType)
	tagged, ok := args.Get(0).(map[int64][]database.TagInfo)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaTagsOfType returned %T, want map[int64][]database.TagInfo", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetMediaTagsOfType failed: %w", err)
	}
	return tagged, nil
}

func (m *MockMediaDBI) GetMediaUserTags(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	if !m.hasExpectedCall("GetMediaUserTags") {
		return map[int64][]database.TagInfo{}, nil
	}
	args := m.Called(ctx, mediaDBIDs)
	tagged, ok := args.Get(0).(map[int64][]database.TagInfo)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaUserTags returned %T, want map[int64][]database.TagInfo", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetMediaUserTags failed: %w", err)
	}
	return tagged, nil
}

func (m *MockMediaDBI) GetUserTagMedia(ctx context.Context) ([]database.UserTagMedia, error) {
	if !m.hasExpectedCall("GetUserTagMedia") {
		return nil, nil
	}
	args := m.Called(ctx)
	tagged, ok := args.Get(0).([]database.UserTagMedia)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetUserTagMedia returned %T, want []database.UserTagMedia", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetUserTagMedia failed: %w", err)
	}
	return tagged, nil
}

func (m *MockMediaDBI) MediaTitleCountEstimate(ctx context.Context) (int64, error) {
	if !m.hasExpectedCall("MediaTitleCountEstimate") {
		return 0, nil
	}
	args := m.Called(ctx)
	count, ok := args.Get(0).(int64)
	if !ok {
		return 0, fmt.Errorf("mock MediaTitleCountEstimate returned %T, want int64", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock MediaTitleCountEstimate failed: %w", err)
	}
	return count, nil
}

func (m *MockMediaDBI) GetTitleVersionGroups(ctx context.Context, titleDBIDs []int64) (map[int64]int64, error) {
	if !m.hasExpectedCall("GetTitleVersionGroups") {
		groups := make(map[int64]int64, len(titleDBIDs))
		for _, id := range titleDBIDs {
			groups[id] = id
		}
		return groups, nil
	}
	args := m.Called(ctx, titleDBIDs)
	groups, ok := args.Get(0).(map[int64]int64)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetTitleVersionGroups returned %T, want map[int64]int64", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetTitleVersionGroups failed: %w", err)
	}
	return groups, nil
}

func (m *MockMediaDBI) GetVersionGroupMembers(ctx context.Context, titleDBIDs []int64) (map[int64][]int64, error) {
	if !m.hasExpectedCall("GetVersionGroupMembers") {
		return map[int64][]int64{}, nil
	}
	args := m.Called(ctx, titleDBIDs)
	members, ok := args.Get(0).(map[int64][]int64)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetVersionGroupMembers returned %T, want map[int64][]int64", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetVersionGroupMembers failed: %w", err)
	}
	return members, nil
}

func (m *MockMediaDBI) GetStoredVersionCounts(
	ctx context.Context, titleDBIDs []int64, excludeHidden bool,
) (database.StoredVersionCounts, error) {
	if !m.hasExpectedCall("GetStoredVersionCounts") {
		return database.StoredVersionCounts{Counts: map[int64]int{}}, nil
	}
	args := m.Called(ctx, titleDBIDs, excludeHidden)
	counts, ok := args.Get(0).(database.StoredVersionCounts)
	if !ok && args.Get(0) != nil {
		return database.StoredVersionCounts{}, fmt.Errorf(
			"mock GetStoredVersionCounts returned %T, want StoredVersionCounts", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return database.StoredVersionCounts{}, fmt.Errorf("mock GetStoredVersionCounts failed: %w", err)
	}
	return counts, nil
}

func (m *MockMediaDBI) GetVersionKeysByTitleDBIDs(
	ctx context.Context, titleDBIDs []int64,
) (map[int64][]database.VersionKey, error) {
	if !m.hasExpectedCall("GetVersionKeysByTitleDBIDs") {
		return map[int64][]database.VersionKey{}, nil
	}
	args := m.Called(ctx, titleDBIDs)
	keys, ok := args.Get(0).(map[int64][]database.VersionKey)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetVersionKeysByTitleDBIDs returned %T, want version key map", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetVersionKeysByTitleDBIDs failed: %w", err)
	}
	return keys, nil
}

// CountTitleVersionRows answers two foldable rows for every title when
// unstubbed, so a test that stubs only the version rows still has them read
// and counted.
func (m *MockMediaDBI) CountTitleVersionRows(
	ctx context.Context, titleDBIDs []int64, filters *database.SearchFilters,
) (map[int64]database.TitleVersionRowCount, error) {
	if !m.hasExpectedCall("CountTitleVersionRows") {
		counts := make(map[int64]database.TitleVersionRowCount, len(titleDBIDs))
		for _, id := range titleDBIDs {
			counts[id] = database.TitleVersionRowCount{Rows: 2, Foldable: 2}
		}
		return counts, nil
	}
	args := m.Called(ctx, titleDBIDs, filters)
	counts, ok := args.Get(0).(map[int64]database.TitleVersionRowCount)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock CountTitleVersionRows returned %T, want title row count map", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock CountTitleVersionRows failed: %w", err)
	}
	return counts, nil
}

func (m *MockMediaDBI) GetTitleVersionRows(
	ctx context.Context, titleDBIDs []int64, filters *database.SearchFilters,
) ([]database.SearchResultWithCursor, error) {
	if !m.hasExpectedCall("GetTitleVersionRows") {
		return nil, nil
	}
	args := m.Called(ctx, titleDBIDs, filters)
	rows, ok := args.Get(0).([]database.SearchResultWithCursor)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetTitleVersionRows returned %T, want search results", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetTitleVersionRows failed: %w", err)
	}
	return rows, nil
}

func (m *MockMediaDBI) GetMediaSourceRoots(ctx context.Context, systemID string) ([]string, error) {
	if !m.hasExpectedCall("GetMediaSourceRoots") {
		return nil, nil
	}
	args := m.Called(ctx, systemID)
	roots, ok := args.Get(0).([]string)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaSourceRoots returned %T, want []string", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetMediaSourceRoots failed: %w", err)
	}
	return roots, nil
}

func (m *MockMediaDBI) GetMediaSourcesForScrape(
	ctx context.Context, systemID string, scope *database.ScrapeScope,
) ([]database.MediaSource, error) {
	if !m.hasExpectedCall("GetMediaSourcesForScrape") {
		return nil, nil
	}
	args := m.Called(ctx, systemID, scope)
	sources, ok := args.Get(0).([]database.MediaSource)
	if !ok && args.Get(0) != nil {
		return nil, fmt.Errorf("mock GetMediaSourcesForScrape returned %T, want []database.MediaSource", args.Get(0))
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock GetMediaSourcesForScrape failed: %w", err)
	}
	return sources, nil
}

func (m *MockMediaDBI) GetMissingMediaCount() (int, error) {
	if !m.hasExpectedCall("GetMissingMediaCount") {
		return 0, nil
	}
	args := m.Called()
	count, ok := args.Get(0).(int)
	if !ok {
		count = 0
	}
	if err := args.Error(1); err != nil {
		return count, fmt.Errorf("mock operation failed: %w", err)
	}
	return count, nil
}

func (m *MockMediaDBI) GetTotalMediaCount() (int, error) {
	if !m.hasExpectedCall("GetTotalMediaCount") {
		return 0, nil
	}
	args := m.Called()
	if count, ok := args.Get(0).(int); ok {
		if err := args.Error(1); err != nil {
			return count, fmt.Errorf("mock operation failed: %w", err)
		}
		return count, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

func (m *MockMediaDBI) HasAnyMedia() (bool, error) {
	args := m.Called()
	if has, ok := args.Get(0).(bool); ok {
		if err := args.Error(1); err != nil {
			return has, fmt.Errorf("mock operation failed: %w", err)
		}
		return has, nil
	}
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock operation failed: %w", err)
	}
	return false, nil
}

func (m *MockMediaDBI) GetScrapedMediaCount(ctx context.Context, scraperID string) (int, error) {
	args := m.Called(ctx, scraperID)
	if count, ok := args.Get(0).(int); ok {
		if err := args.Error(1); err != nil {
			return count, fmt.Errorf("mock operation failed: %w", err)
		}
		return count, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

func (m *MockMediaDBI) GetTotalScrapedMediaCount(ctx context.Context) (int, error) {
	args := m.Called(ctx)
	if count, ok := args.Get(0).(int); ok {
		if err := args.Error(1); err != nil {
			return count, fmt.Errorf("mock operation failed: %w", err)
		}
		return count, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

func (m *MockMediaDBI) GetStoredScrapedMediaCount(
	ctx context.Context, scraperID string,
) (count int, ok bool, err error) {
	if !m.hasExpectedCall("GetStoredScrapedMediaCount") {
		return 0, false, nil
	}
	args := m.Called(ctx, scraperID)
	if v, isInt := args.Get(0).(int); isInt {
		count = v
	}
	if v, isBool := args.Get(1).(bool); isBool {
		ok = v
	}
	if err := args.Error(2); err != nil {
		return count, ok, fmt.Errorf("mock operation failed: %w", err)
	}
	return count, ok, nil
}

func (m *MockMediaDBI) RefreshScrapedMediaCounts(ctx context.Context) error {
	if !m.hasExpectedCall("RefreshScrapedMediaCounts") {
		return nil
	}
	args := m.Called(ctx)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) InvalidateCountCache() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RebuildSlugSearchCache() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock RebuildSlugSearchCache: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RebuildTagCache() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock RebuildTagCache: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) PersistTagCache() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock PersistTagCache: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) LoadCachedTagCache() (bool, error) {
	args := m.Called()
	loaded, ok := args.Get(0).(bool)
	if !ok {
		loaded = false
	}
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock LoadCachedTagCache: %w", err)
	}
	return loaded, nil
}

func (m *MockMediaDBI) PersistSlugSearchCache() error {
	args := m.Called()
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock PersistSlugSearchCache: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) LoadCachedSlugSearchCache() (bool, error) {
	args := m.Called()
	loaded, ok := args.Get(0).(bool)
	if !ok {
		loaded = false
	}
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock LoadCachedSlugSearchCache: %w", err)
	}
	return loaded, nil
}

func (m *MockMediaDBI) IndexGeneration() (int64, error) {
	args := m.Called()
	v, ok := args.Get(0).(int64)
	if !ok {
		v = 0
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock IndexGeneration: %w", err)
	}
	return v, nil
}

func (m *MockMediaDBI) LibraryMediaPage(
	ctx context.Context, afterMediaDBID int64, limit int,
) ([]database.LibraryMediaRow, error) {
	args := m.Called(ctx, afterMediaDBID, limit)
	if rows, ok := args.Get(0).([]database.LibraryMediaRow); ok {
		return rows, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) LibraryMediaIdentityTags(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	args := m.Called(ctx, mediaDBIDs)
	if tags, ok := args.Get(0).(map[int64][]database.TagInfo); ok {
		return tags, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetLibraryOrdinals(
	ctx context.Context, fingerprints []string,
) (map[string]database.LibraryOrdinal, error) {
	args := m.Called(ctx, fingerprints)
	if found, ok := args.Get(0).(map[string]database.LibraryOrdinal); ok {
		return found, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) PutLibraryOrdinals(ctx context.Context, ordinals []database.LibraryOrdinal) error {
	args := m.Called(ctx, ordinals)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) MarkLibraryOrdinalsSeen(ctx context.Context, fingerprints []string, generation int64) error {
	args := m.Called(ctx, fingerprints, generation)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) PruneLibraryOrdinals(ctx context.Context, generation int64) (int64, error) {
	args := m.Called(ctx, generation)
	removed, ok := args.Get(0).(int64)
	if !ok {
		removed = 0
	}
	return removed, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) ClearLibraryOrdinalCache(ctx context.Context) error {
	args := m.Called(ctx)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetLibraryInventoryState(ctx context.Context) (database.LibraryInventoryState, error) {
	args := m.Called(ctx)
	state, ok := args.Get(0).(database.LibraryInventoryState)
	if !ok {
		state = database.LibraryInventoryState{}
	}
	return state, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) SetLibraryInventoryState(ctx context.Context, state *database.LibraryInventoryState) error {
	args := m.Called(ctx, state)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) BumpIndexGeneration() (int64, error) {
	args := m.Called()
	v, ok := args.Get(0).(int64)
	if !ok {
		v = 0
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock BumpIndexGeneration: %w", err)
	}
	return v, nil
}

func (m *MockMediaDBI) PopulateSystemTagsCacheForSystems(ctx context.Context, systems []systemdefs.System) error {
	args := m.Called(ctx, systems)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock PopulateSystemTagsCacheForSystems: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RefreshSlugSearchCacheForSystems(ctx context.Context, systemIDs []string) error {
	args := m.Called(ctx, systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock RefreshSlugSearchCacheForSystems: %w", err)
	}
	return nil
}

// Slug resolution cache methods
func (m *MockMediaDBI) GetCachedSlugResolution(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
) (database.SlugResolution, bool) {
	args := m.Called(ctx, systemID, slug, tagFilters)
	if resolution, ok := args.Get(0).(database.SlugResolution); ok {
		return resolution, args.Bool(1)
	}
	return database.SlugResolution{}, false
}

func (m *MockMediaDBI) GetCachedSlugResolutionMedia(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
) (database.SlugResolution, database.SearchResultWithCursor, bool) {
	args := m.Called(ctx, systemID, slug, tagFilters)
	resolution, ok := args.Get(0).(database.SlugResolution)
	if !ok {
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}
	media, ok := args.Get(1).(database.SearchResultWithCursor)
	if !ok {
		return database.SlugResolution{}, database.SearchResultWithCursor{}, false
	}
	return resolution, media, args.Bool(2)
}

func (m *MockMediaDBI) SetCachedSlugResolution(
	ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter, resolution database.SlugResolution,
) error {
	args := m.Called(ctx, systemID, slug, tagFilters, resolution)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) InvalidateSlugCache(ctx context.Context) error {
	args := m.Called(ctx)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) InvalidateSlugCacheForSystems(ctx context.Context, systemIDs []string) error {
	args := m.Called(ctx, systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) GetMediaByDBID(ctx context.Context, mediaDBID int64) (database.SearchResultWithCursor, error) {
	args := m.Called(ctx, mediaDBID)
	if result, ok := args.Get(0).(database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return result, fmt.Errorf("mock operation failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return database.SearchResultWithCursor{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.SearchResultWithCursor{}, nil
}

func (m *MockMediaDBI) GetZapScriptTagsBySystemAndPath(
	ctx context.Context, systemID, path string,
) ([]database.TagInfo, error) {
	args := m.Called(ctx, systemID, path)
	if result, ok := args.Get(0).([]database.TagInfo); ok {
		if err := args.Error(1); err != nil {
			return result, fmt.Errorf("mock operation failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return nil, nil
}

func (m *MockMediaDBI) RandomGameWithQuery(
	ctx context.Context, query *database.MediaQuery,
) (database.SearchResult, error) {
	args := m.Called(ctx, query)
	if result, ok := args.Get(0).(database.SearchResult); ok {
		if err := args.Error(1); err != nil {
			return result, fmt.Errorf("mock operation failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return database.SearchResult{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.SearchResult{}, nil
}

func (m *MockMediaDBI) SampleArtworkMedia(
	ctx context.Context, query *database.ArtworkSampleQuery,
) ([]database.ArtworkSample, error) {
	args := m.Called(ctx, query)
	var result []database.ArtworkSample
	if samples, ok := args.Get(0).([]database.ArtworkSample); ok {
		result = samples
	}
	if err := args.Error(1); err != nil {
		return result, fmt.Errorf("mock operation failed: %w", err)
	}
	return result, nil
}

// ExpectHistoryInsert sets up expectations for history insertion
func ExpectHistoryInsert(mockDB sqlmock.Sqlmock, entry *database.HistoryEntry) {
	mockDB.ExpectExec(regexp.QuoteMeta("INSERT INTO history")).
		WithArgs(entry.Time, entry.Type, entry.TokenID, entry.TokenValue, entry.TokenData, entry.Success).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

// ExpectMappingQuery sets up expectations for mapping query
func ExpectMappingQuery(mockDB sqlmock.Sqlmock, id int64, mapping *database.Mapping) {
	rows := sqlmock.NewRows([]string{"label", "type", "match", "pattern", "override", "DBID", "added", "enabled"}).
		AddRow(mapping.Label, mapping.Type, mapping.Match, mapping.Pattern, mapping.Override,
			mapping.DBID, mapping.Added, mapping.Enabled)

	mockDB.ExpectQuery(regexp.QuoteMeta("SELECT * FROM mappings WHERE DBID = ?")).
		WithArgs(id).
		WillReturnRows(rows)
}

// ExpectMappingInsert sets up expectations for mapping insertion
func ExpectMappingInsert(mockDB sqlmock.Sqlmock, mapping *database.Mapping) {
	mockDB.ExpectExec(regexp.QuoteMeta("INSERT INTO mappings")).
		WithArgs(mapping.Label, mapping.Type, mapping.Match, mapping.Pattern, mapping.Override,
			mapping.Added, mapping.Enabled).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

// ExpectMediaSearch sets up expectations for media search queries
func ExpectMediaSearch(mockDB sqlmock.Sqlmock, results []database.SearchResult) {
	rows := sqlmock.NewRows([]string{"systemid", "name", "path"})
	for _, result := range results {
		rows.AddRow(result.SystemID, result.Name, result.Path)
	}

	mockDB.ExpectQuery(regexp.QuoteMeta("SELECT")).
		WillReturnRows(rows)
}

// ExpectTransactionBegin sets up expectations for transaction begin
func ExpectTransactionBegin(mockDB sqlmock.Sqlmock) {
	mockDB.ExpectBegin()
}

// ExpectTransactionCommit sets up expectations for transaction commit
func ExpectTransactionCommit(mockDB sqlmock.Sqlmock) {
	mockDB.ExpectCommit()
}

// ExpectTransactionRollback sets up expectations for transaction rollback
func ExpectTransactionRollback(mockDB sqlmock.Sqlmock) {
	mockDB.ExpectRollback()
}

// Constructor functions for mock database interfaces

// NewMockUserDBI creates a new mock UserDBI interface for testing.
//
// Example usage:
//
//	func TestUserOperations(t *testing.T) {
//		userDB := helpers.NewMockUserDBI()
//		userDB.On("AddHistory", mock.MatchedBy(func(he database.HistoryEntry) bool {
//			return he.TokenID != ""
//		})).Return(nil)
//
//		// Use userDB in your test
//		err := MyFunction(userDB)
//		require.NoError(t, err)
//		userDB.AssertExpectations(t)
//	}
func NewMockUserDBI() *MockUserDBI {
	m := &MockUserDBI{}
	// A reindex always lists media user data to re-materialize the media.db
	// projection. Default to an empty list so tests exercising NewNamesIndex
	// don't each need to stub it; tests can override with their own expectation.
	m.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	m.On("ListHiddenMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()
	m.On("HasMediaUserData").Return(false, nil).Maybe()
	m.On("ListMediaUserFlagTimes", mock.Anything).Return([]database.MediaUserFlagTime{}, nil).Maybe()
	m.On("ListMediaUserFields").Return([]database.MediaUserField{}, nil).Maybe()
	m.On("GetMediaUserDataForPaths", mock.Anything).
		Return(map[database.MediaUserRef]database.MediaUserData{}, nil).Maybe()
	m.On("MediaUserFlagsInFolders", mock.Anything).
		Return(map[database.MediaUserRef]database.MediaUserFolderFlags{}, nil).Maybe()
	m.On("GetDeviceState", database.DeviceStateKeyMediaPreferencesRevision).Return("", false, nil).Maybe()
	m.On("GetDeviceState", database.DeviceStateKeyKiosk).Return("", false, nil).Maybe()
	m.On("GetDeviceState", database.DeviceStateKeyQueuedMediaWork).Return("", false, nil).Maybe()
	m.On("SetDeviceState", database.DeviceStateKeyQueuedMediaWork, mock.Anything).Return(nil).Maybe()
	m.On("DeleteDeviceState", database.DeviceStateKeyQueuedMediaWork).Return(nil).Maybe()
	m.On("GetDeviceState", database.DeviceStateKeyPINAttempts).Return("", false, nil).Maybe()
	m.On("SetDeviceState", database.DeviceStateKeyPINAttempts, mock.Anything).Return(nil).Maybe()
	m.On("DeleteDeviceState", database.DeviceStateKeyPINAttempts).Return(nil).Maybe()
	// Startup checks for a reconcile left pending by a restore; default to none.
	m.On("GetDeviceState", database.DeviceStateKeyMediaUserDataReconcile).Return("", false, nil).Maybe()
	return m
}

// NewMockMediaDBI creates a new mock MediaDBI interface for testing.
//
// Example usage:
//
//	func TestMediaOperations(t *testing.T) {
//		mediaDB := helpers.NewMockMediaDBI()
//		mediaDB.On("GetMediaByText", "Game Name").Return(fixtures.SampleMedia()[0], nil)
//
//		// Use mediaDB in your test
//		media, err := mediaDB.GetMediaByText("Game Name")
//		require.NoError(t, err)
//		assert.Equal(t, "Game Name", media.Name)
//		mediaDB.AssertExpectations(t)
//	}
func NewMockMediaDBI() *MockMediaDBI {
	mockMediaDB := &MockMediaDBI{}
	// Set default expectation for PopulateSystemTagsCache to return success
	// This is called during media indexing completion and should succeed by default
	mockMediaDB.On("PopulateSystemTagsCache", mock.Anything).Return(nil).Maybe()
	// Planner-statistics refresh before cache builds; succeeds by default
	mockMediaDB.On("AnalyzeApproximate").Return(nil).Maybe()
	// Per-system browse cache refresh after each system commit during indexing
	mockMediaDB.On("PopulateBrowseCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
	// Connection pool widening around an index run
	mockMediaDB.On("SetIndexingConnBoost", mock.Anything).Maybe()
	// Set default expectation for InvalidateSystemTagsCache to return success
	// This is called during media inserts and should succeed by default
	mockMediaDB.On("InvalidateSystemTagsCache", mock.Anything, mock.Anything).Return(nil).Maybe()
	// Set default expectation for GetLaunchCommandForMedia to return empty string
	// This is called during media search and should succeed by default
	mockMediaDB.On("GetLaunchCommandForMedia", mock.Anything, mock.Anything, mock.Anything).Return("", nil).Maybe()
	mockMediaDB.On("RebuildSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("RebuildTagCache").Return(nil).Maybe()
	mockMediaDB.On("PersistTagCache").Return(nil).Maybe()
	mockMediaDB.On("LoadCachedTagCache").Return(false, nil).Maybe()
	mockMediaDB.On("PersistSlugSearchCache").Return(nil).Maybe()
	mockMediaDB.On("LoadCachedSlugSearchCache").Return(false, nil).Maybe()
	mockMediaDB.On("IndexGeneration").Return(int64(0), nil).Maybe()
	mockMediaDB.On("MediaPreferencesRevision", mock.Anything).Return("", nil).Maybe()
	mockMediaDB.On("BumpIndexGeneration").Return(int64(1), nil).Maybe()
	mockMediaDB.On("GetIndexResumeAttempts").Return(0, nil).Maybe()
	mockMediaDB.On("IncrementIndexResumeAttempts").Return(1, nil).Maybe()
	mockMediaDB.On("ResetIndexResumeAttempts").Return(nil).Maybe()
	mockMediaDB.On("GetIndexResumeCheckpoint").Return("", nil).Maybe()
	mockMediaDB.On("SetIndexResumeCheckpoint", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("SetIndexingCurrentSystem", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("GetIndexingCurrentSystem").Return("", nil).Maybe()
	mockMediaDB.On("SetIndexingSkippedSystems", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("GetIndexingSkippedSystems").Return([]string(nil), nil).Maybe()
	mockMediaDB.On("GetDBPath").Return("/tmp/mock-media.db").Maybe()
	mockMediaDB.On("HasAnyMedia").Return(false, nil).Maybe()
	mockMediaDB.On("DropSecondaryIndexes").Return(nil).Maybe()
	mockMediaDB.On("BulkSetMediaMissing", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("ResetMissingFlags", mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("UpdateMediaTitle", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("UpdateMediaTitleName", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("DeleteMediaTags", mock.Anything).Return(nil).Maybe()
	// Disambiguation refresh runs per system at the end of indexing.
	mockMediaDB.On("RecomputeSystemDisambiguation", mock.Anything, mock.Anything).Return(nil).Maybe()
	mockMediaDB.On("RecomputeTitleDisambiguation", mock.Anything, mock.Anything).Return(nil).Maybe()
	return mockMediaDB
}

// NewSQLMock creates a new sqlmock database and mock for raw SQL testing.
// This is an alias for SetupSQLMock for consistency with other constructor functions.
//
// Example usage:
//
//	func TestRawSQL(t *testing.T) {
//		db, mock, err := helpers.NewSQLMock()
//		require.NoError(t, err)
//		defer db.Close()
//
//		mock.ExpectQuery("SELECT (.+) FROM users").
//			WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(1, "Test"))
//
//		// Test your SQL code
//		rows, err := db.Query("SELECT id, name FROM users")
//		require.NoError(t, err)
//		defer rows.Close()
//
//		assert.NoError(t, mock.ExpectationsWereMet())
//	}
func NewSQLMock() (*sql.DB, sqlmock.Sqlmock, error) {
	return nil, nil, errors.New("NewSQLMock has been moved to pkg/testing/sqlmock package " +
		"to avoid import cycles - use testsqlmock.NewSQLMock() instead")
}

// Matcher functions for common database types

// HistoryEntryMatcher returns a testify matcher for database.HistoryEntry.
// This matcher can be used to verify that AddHistory is called with appropriate data.
//
// Example usage:
//
//	userDB.On("AddHistory", helpers.HistoryEntryMatcher()).Return(nil)
func HistoryEntryMatcher() any {
	return mock.MatchedBy(func(he *database.HistoryEntry) bool {
		if he == nil {
			return false
		}
		// Basic validation - entry has required fields
		return !he.Time.IsZero() && he.TokenID != ""
	})
}

// MappingMatcher returns a testify matcher for database.Mapping.
//
// Example usage:
//
//	userDB.On("AddMapping", helpers.MappingMatcher()).Return(nil)
func MappingMatcher() any {
	return mock.MatchedBy(func(m database.Mapping) bool {
		// Basic validation - mapping has required fields
		return m.Label != "" && m.Type != ""
	})
}

// MediaMatcher returns a testify matcher for database.Media.
//
// Example usage:
//
//	mediaDB.On("InsertMedia", helpers.MediaMatcher()).Return(fixtures.SampleMedia()[0], nil)
func MediaMatcher() any {
	return mock.MatchedBy(func(m database.Media) bool {
		// Basic validation - media has required fields
		return m.Path != ""
	})
}

// SystemMatcher returns a testify matcher for database.System.
//
// Example usage:
//
//	platform.On("LaunchMedia", helpers.MediaMatcher(), helpers.SystemMatcher()).Return(nil)
func SystemMatcher() any {
	return mock.MatchedBy(func(s database.System) bool {
		// Basic validation - system has required fields
		return s.Name != ""
	})
}

// SlugResolutionMatcher returns a testify matcher for a cached
// database.SlugResolution naming the given media.
//
// Example usage:
//
//	mediaDB.On("SetCachedSlugResolution", mock.Anything, "NES", "mario", mock.Anything,
//		helpers.SlugResolutionMatcher(1)).Return(nil)
func SlugResolutionMatcher(mediaDBID int64) any {
	return mock.MatchedBy(func(r database.SlugResolution) bool {
		return r.MediaDBID == mediaDBID
	})
}

// TextMatcher returns a testify matcher for string text matching.
// Useful for matching media names, token text, etc.
//
// Example usage:
//
//	mediaDB.On("GetMediaByText", helpers.TextMatcher()).Return(fixtures.SampleMedia()[0], nil)

// Browse methods

//nolint:gocritic // Match the value-options MediaDBI contract.
func (m *MockMediaDBI) BrowseDirectories(
	ctx context.Context, opts database.BrowseDirectoriesOptions,
) ([]database.BrowseDirectoryResult, error) {
	args := m.Called(ctx, opts)
	if results, ok := args.Get(0).([]database.BrowseDirectoryResult); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return []database.BrowseDirectoryResult{}, nil
}

func (m *MockMediaDBI) BrowseDirCount(
	ctx context.Context, opts database.BrowseDirCountOptions,
) (int, error) {
	args := m.Called(ctx, opts)
	if count, ok := args.Get(0).(int); ok {
		if err := args.Error(1); err != nil {
			return count, fmt.Errorf("mock operation failed: %w", err)
		}
		return count, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

func (m *MockMediaDBI) BrowseFiles(
	ctx context.Context, opts *database.BrowseFilesOptions,
) ([]database.SearchResultWithCursor, error) {
	args := m.Called(ctx, opts)
	if results, ok := args.Get(0).([]database.SearchResultWithCursor); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return []database.SearchResultWithCursor{}, nil
}

func (m *MockMediaDBI) GetMediaCoverStatus(
	ctx context.Context, refs []database.MediaRef,
) (map[int64]bool, error) {
	if !m.hasExpectedCall("GetMediaCoverStatus") {
		return map[int64]bool{}, nil
	}
	args := m.Called(ctx, refs)
	statuses, ok := args.Get(0).(map[int64]bool)
	if !ok {
		statuses = map[int64]bool{}
	}
	if err := args.Error(1); err != nil {
		return statuses, fmt.Errorf("mock get media cover status failed: %w", err)
	}
	return statuses, nil
}

// GetMediaCoverThumb reports no record unless a test sets an expectation.
// The expectation returns (database.MediaCoverThumb, bool, error).
func (m *MockMediaDBI) GetMediaCoverThumb(
	ctx context.Context, mediaDBID int64,
) (database.MediaCoverThumb, bool, error) {
	if !m.hasExpectedCall("GetMediaCoverThumb") {
		return database.MediaCoverThumb{}, false, nil
	}
	args := m.Called(ctx, mediaDBID)
	thumb, ok := args.Get(0).(database.MediaCoverThumb)
	if !ok {
		thumb = database.MediaCoverThumb{}
	}
	if err := args.Error(2); err != nil {
		return thumb, false, fmt.Errorf("mock get media cover thumb failed: %w", err)
	}
	return thumb, args.Bool(1), nil
}

// PutMediaCoverThumb succeeds silently unless a test sets an expectation.
func (m *MockMediaDBI) PutMediaCoverThumb(
	ctx context.Context, mediaDBID int64, typeTag, sourceKey string, color *uint32,
) error {
	if !m.hasExpectedCall("PutMediaCoverThumb") {
		return nil
	}
	args := m.Called(ctx, mediaDBID, typeTag, sourceKey, color)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// PutMediaCoverThumbs succeeds silently unless a test sets an expectation.
func (m *MockMediaDBI) PutMediaCoverThumbs(ctx context.Context, records []database.MediaCoverThumbRecord) error {
	if !m.hasExpectedCall("PutMediaCoverThumbs") {
		return nil
	}
	args := m.Called(ctx, records)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// GetTitleZapScriptsByMediaDBIDs returns no scripts unless a test sets an
// expectation.
func (m *MockMediaDBI) GetTitleZapScriptsByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64]string, error) {
	if !m.hasExpectedCall("GetTitleZapScriptsByMediaDBIDs") {
		return map[int64]string{}, nil
	}
	args := m.Called(ctx, mediaDBIDs)
	scripts, ok := args.Get(0).(map[int64]string)
	if !ok {
		scripts = map[int64]string{}
	}
	if err := args.Error(1); err != nil {
		return scripts, fmt.Errorf("mock get title zapscripts failed: %w", err)
	}
	return scripts, nil
}

// GetMediaCoverColors returns no colours unless a test sets an expectation.
func (m *MockMediaDBI) GetMediaCoverColors(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64]uint32, error) {
	if !m.hasExpectedCall("GetMediaCoverColors") {
		return map[int64]uint32{}, nil
	}
	args := m.Called(ctx, mediaDBIDs)
	colors, ok := args.Get(0).(map[int64]uint32)
	if !ok {
		colors = map[int64]uint32{}
	}
	if err := args.Error(1); err != nil {
		return colors, fmt.Errorf("mock get media cover colors failed: %w", err)
	}
	return colors, nil
}

func (m *MockMediaDBI) BrowseFileCount(
	ctx context.Context,
	opts database.BrowseFileCountOptions, //nolint:gocritic // interface keeps browse option values consistent
) (int, error) {
	args := m.Called(ctx, opts)
	if count, ok := args.Get(0).(int); ok {
		if err := args.Error(1); err != nil {
			return count, fmt.Errorf("mock operation failed: %w", err)
		}
		return count, nil
	}
	if err := args.Error(1); err != nil {
		return 0, fmt.Errorf("mock operation failed: %w", err)
	}
	return 0, nil
}

// BrowseListingCache is a real cache rather than a recorded call, so tests see
// the same reuse a MediaDB gives and only have to expect the queries it saves.
func (m *MockMediaDBI) BrowseListingCache() *database.BrowseListingCache {
	return &m.browseListings
}

func (m *MockMediaDBI) BrowseAnchorPosition(
	ctx context.Context, opts *database.BrowseAnchorOptions,
) (database.BrowseAnchorResult, error) {
	args := m.Called(ctx, opts)
	result, ok := args.Get(0).(database.BrowseAnchorResult)
	if !ok {
		result = database.BrowseAnchorResult{}
	}
	if err := args.Error(1); err != nil {
		return result, fmt.Errorf("mock operation failed: %w", err)
	}
	return result, nil
}

func (m *MockMediaDBI) BrowseTitles(
	ctx context.Context, opts *database.BrowseTitlesOptions,
) (*database.BrowseTitleListing, error) {
	args := m.Called(ctx, opts)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if listing, ok := args.Get(0).(*database.BrowseTitleListing); ok {
		return listing, nil
	}
	return &database.BrowseTitleListing{}, nil
}

func (m *MockMediaDBI) BrowseTitleGroups(
	ctx context.Context, listing *database.BrowseTitleListing, from, to int,
) ([]database.SearchTitleGroup, error) {
	args := m.Called(ctx, listing, from, to)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if groups, ok := args.Get(0).([]database.SearchTitleGroup); ok {
		return groups, nil
	}
	return nil, nil
}

func (m *MockMediaDBI) BrowseTitlePosition(
	ctx context.Context, listing *database.BrowseTitleListing, name string, titleDBID int64,
) (position int, found bool, err error) {
	args := m.Called(ctx, listing, name, titleDBID)
	if err := args.Error(2); err != nil {
		return 0, false, fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Int(0), args.Bool(1), nil
}

func (m *MockMediaDBI) BrowseTitlesAtPath(
	ctx context.Context, systems []systemdefs.System, path string,
) ([]int64, error) {
	args := m.Called(ctx, systems, path)
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	if ids, ok := args.Get(0).([]int64); ok {
		return ids, nil
	}
	return nil, nil
}

//nolint:gocritic // Value options preserve the established MediaDBI method contract.
func (m *MockMediaDBI) BrowseIndex(
	ctx context.Context, opts database.BrowseIndexOptions,
) (database.BrowseIndexResult, error) {
	args := m.Called(ctx, opts)
	if result, ok := args.Get(0).(database.BrowseIndexResult); ok {
		if err := args.Error(1); err != nil {
			return result, fmt.Errorf("mock operation failed: %w", err)
		}
		return result, nil
	}
	if err := args.Error(1); err != nil {
		return database.BrowseIndexResult{}, fmt.Errorf("mock operation failed: %w", err)
	}
	return database.BrowseIndexResult{}, nil
}

func (m *MockMediaDBI) BrowseVirtualSchemes(
	ctx context.Context, opts database.BrowseVirtualSchemesOptions,
) ([]database.BrowseVirtualScheme, error) {
	args := m.Called(ctx, opts)
	if results, ok := args.Get(0).([]database.BrowseVirtualScheme); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return []database.BrowseVirtualScheme{}, nil
}

func (m *MockMediaDBI) BrowseRouteCounts(
	ctx context.Context, opts database.BrowseRouteCountsOptions,
) (map[string]database.BrowseRouteCount, error) {
	args := m.Called(ctx, opts)
	if results, ok := args.Get(0).(map[string]database.BrowseRouteCount); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return map[string]database.BrowseRouteCount{}, nil
}

func (m *MockMediaDBI) BrowseSystemRootCandidates(
	ctx context.Context, opts database.BrowseSystemRootCandidatesOptions,
) (database.BrowseSystemRootCandidates, bool, error) {
	args := m.Called(ctx, opts)
	result, ok := args.Get(0).(database.BrowseSystemRootCandidates)
	if !ok {
		result = database.BrowseSystemRootCandidates{}
	}
	cacheReady, ok := args.Get(1).(bool)
	if !ok {
		cacheReady = false
	}
	if err := args.Error(2); err != nil {
		return result, cacheReady, fmt.Errorf("mock operation failed: %w", err)
	}
	return result, cacheReady, nil
}

func (m *MockMediaDBI) BrowseRootCounts(
	ctx context.Context, rootDirs []string, _ bool,
) (map[string]*int, error) {
	args := m.Called(ctx, rootDirs)
	if results, ok := args.Get(0).(map[string]*int); ok {
		if err := args.Error(1); err != nil {
			return results, fmt.Errorf("mock operation failed: %w", err)
		}
		return results, nil
	}
	if err := args.Error(1); err != nil {
		return nil, fmt.Errorf("mock operation failed: %w", err)
	}
	return map[string]*int{}, nil
}

func (m *MockMediaDBI) PopulateBrowseCache(
	ctx context.Context,
) error {
	args := m.Called(ctx)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) PopulateBrowseCacheForSystems(ctx context.Context, systemIDs []string) error {
	args := m.Called(ctx, systemIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) BrowseCacheNeedsRebuild(
	ctx context.Context,
) (bool, error) {
	args := m.Called(ctx)
	if err := args.Error(1); err != nil {
		return false, fmt.Errorf("mock operation failed: %w", err)
	}
	return args.Bool(0), nil
}

// --- Scraper support methods ---

func (m *MockMediaDBI) FindMediaBySystemAndPath(
	ctx context.Context, systemDBID int64, path string,
) (*database.Media, error) {
	args := m.Called(ctx, systemDBID, path)
	if result, ok := args.Get(0).(*database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaPathIgnoringCase(
	ctx context.Context, systemDBID int64, path string,
) (spelled string, found bool, err error) {
	args := m.Called(ctx, systemDBID, path)
	return args.String(0), args.Bool(1), args.Error(2) //nolint:wrapcheck // mock passes testify errors through
}

func (m *MockMediaDBI) FindMediaPathByPrefix(ctx context.Context, prefix string) (path string, found bool, err error) {
	args := m.Called(ctx, prefix)
	return args.String(0), args.Bool(1), args.Error(2) //nolint:wrapcheck // mock passes testify errors through
}

func (m *MockMediaDBI) FindMediaBySystemAndPaths(
	ctx context.Context, systemDBID int64, paths []string,
) (map[string]database.Media, error) {
	args := m.Called(ctx, systemDBID, paths)
	if result, ok := args.Get(0).(map[string]database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaIDsByPaths(
	ctx context.Context, paths []string,
) ([]database.MediaPathID, error) {
	if !m.hasExpectedCall("FindMediaIDsByPaths") {
		return nil, nil
	}
	args := m.Called(ctx, paths)
	if result, ok := args.Get(0).([]database.MediaPathID); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindSingleContainerLaunchMediaBySystemID(
	ctx context.Context, systemID, containerPath string,
) (*database.Media, error) {
	if !m.hasExpectedCall("FindSingleContainerLaunchMediaBySystemID") {
		return nil, nil //nolint:nilnil // default mock behavior for tests that do not exercise aliasing
	}
	args := m.Called(ctx, systemID, containerPath)
	if result, ok := args.Get(0).(*database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindSingleContainerLaunchMedia(
	ctx context.Context, systemDBID int64, containerPath string,
) (*database.Media, error) {
	if !m.hasExpectedCall("FindSingleContainerLaunchMedia") {
		return nil, nil //nolint:nilnil // default mock behavior for tests that do not exercise aliasing
	}
	args := m.Called(ctx, systemDBID, containerPath)
	if result, ok := args.Get(0).(*database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) ResolveSingletonContainerAliases(
	ctx context.Context, systemDBID int64, candidates []database.SingletonAliasCandidate,
) ([]database.SingletonContainerAlias, error) {
	if !m.hasExpectedCall("ResolveSingletonContainerAliases") {
		return nil, nil //nolint:nilnil // default mock behavior for tests that do not exercise batch aliasing
	}
	args := m.Called(ctx, systemDBID, candidates)
	if result, ok := args.Get(0).([]database.SingletonContainerAlias); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindSystemDiscSets(
	ctx context.Context, systemID string, dirs []string,
) (map[string][]database.Media, error) {
	if !m.hasExpectedCall("FindSystemDiscSets") {
		return nil, nil //nolint:nilnil // default mock behavior: no disc sets
	}
	args := m.Called(ctx, systemID, dirs)
	if result, ok := args.Get(0).(map[string][]database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindDiscSets(
	ctx context.Context, systemDBID int64, dirs []string,
) (map[string][]database.Media, error) {
	if !m.hasExpectedCall("FindDiscSets") {
		return nil, nil //nolint:nilnil // default mock behavior: no disc sets
	}
	args := m.Called(ctx, systemDBID, dirs)
	if result, ok := args.Get(0).(map[string][]database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) MatchMediaTagFilters(
	ctx context.Context, mediaDBIDs []int64, filters []zapscript.TagFilter,
) (map[int64]struct{}, error) {
	if !m.hasExpectedCall("MatchMediaTagFilters") {
		return map[int64]struct{}{}, nil
	}
	args := m.Called(ctx, mediaDBIDs, filters)
	if result, ok := args.Get(0).(map[int64]struct{}); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) AttachSearchTags(ctx context.Context, results []database.SearchResultWithCursor) error {
	if !m.hasExpectedCall("AttachSearchTags") {
		return nil
	}
	args := m.Called(ctx, results)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// AttachSearchTagsOfTypes succeeds silently unless a test sets an expectation.
func (m *MockMediaDBI) AttachSearchTagsOfTypes(
	ctx context.Context, results []database.SearchResultWithCursor, types []string,
) error {
	if !m.hasExpectedCall("AttachSearchTagsOfTypes") {
		return nil
	}
	args := m.Called(ctx, results, types)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaBySystemAndPathFold(
	ctx context.Context, systemDBID int64, path string,
) (*database.Media, error) {
	args := m.Called(ctx, systemDBID, path)
	if result, ok := args.Get(0).(*database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaBySystemAndPathSuffix(
	ctx context.Context, systemDBID int64, filename string,
) ([]database.Media, error) {
	args := m.Called(ctx, systemDBID, filename)
	if result, ok := args.Get(0).([]database.Media); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) MediaHasTag(ctx context.Context, mediaDBID int64, tagValue string) (bool, error) {
	args := m.Called(ctx, mediaDBID, tagValue)
	return args.Bool(0), args.Error(1)
}

func (m *MockMediaDBI) GetScrapedMediaIDs(
	ctx context.Context, scraperID string, systemDBID int64,
) (map[int64]struct{}, error) {
	args := m.Called(ctx, scraperID, systemDBID)
	if result, ok := args.Get(0).(map[int64]struct{}); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// GetTitlesByDBIDs answers from the mock's GetTitlesBySystemID results when no
// expectation is set, so a test that describes a system's titles once serves
// both the stream and the by-id lookup.
func (m *MockMediaDBI) GetTitlesByDBIDs(
	ctx context.Context, titleDBIDs []int64,
) ([]database.TitleWithSystem, error) {
	if m.hasExpectation("GetTitlesByDBIDs") {
		args := m.Called(ctx, titleDBIDs)
		if result, ok := args.Get(0).([]database.TitleWithSystem); ok {
			return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
		}
		return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	wanted := make(map[int64]struct{}, len(titleDBIDs))
	for _, id := range titleDBIDs {
		wanted[id] = struct{}{}
	}
	var titles []database.TitleWithSystem
	for _, call := range m.ExpectedCalls {
		if call.Method != "GetTitlesBySystemID" || len(call.ReturnArguments) == 0 {
			continue
		}
		rows, ok := call.ReturnArguments.Get(0).([]database.TitleWithSystem)
		if !ok {
			continue
		}
		for i := range rows {
			if _, want := wanted[rows[i].DBID]; want {
				titles = append(titles, rows[i])
				delete(wanted, rows[i].DBID)
			}
		}
	}
	return titles, nil
}

func (m *MockMediaDBI) LibraryRevision(ctx context.Context, systemID string) (int64, error) {
	if !m.hasExpectation("LibraryRevision") {
		return 0, nil
	}
	args := m.Called(ctx, systemID)
	if revision, ok := args.Get(0).(int64); ok {
		return revision, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return 0, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetScrapeFingerprint(ctx context.Context, scraperID, systemID string) (string, error) {
	if !m.hasExpectation("GetScrapeFingerprint") {
		return "", nil
	}
	args := m.Called(ctx, scraperID, systemID)
	return args.String(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) SetScrapeFingerprint(ctx context.Context, scraperID, systemID, fingerprint string) error {
	if !m.hasExpectation("SetScrapeFingerprint") {
		return nil
	}
	args := m.Called(ctx, scraperID, systemID, fingerprint)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) TouchLastGenerated() error {
	if !m.hasExpectation("TouchLastGenerated") {
		return nil
	}
	args := m.Called()
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) IndexCachesMissing(ctx context.Context) string {
	if !m.hasExpectation("IndexCachesMissing") {
		return "not checked"
	}
	args := m.Called(ctx)
	return args.String(0)
}

func (m *MockMediaDBI) ScanMarker(ctx context.Context, systemID string) (string, error) {
	if !m.hasExpectation("ScanMarker") {
		return "", nil
	}
	args := m.Called(ctx, systemID)
	return args.String(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) SetScanMarker(ctx context.Context, systemID, marker string) error {
	if !m.hasExpectation("SetScanMarker") {
		return nil
	}
	args := m.Called(ctx, systemID, marker)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) ScanGameIDMisses(ctx context.Context, systemID string) (string, error) {
	if !m.hasExpectation("ScanGameIDMisses") {
		return "", nil
	}
	args := m.Called(ctx, systemID)
	return args.String(0), args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) SetScanGameIDMisses(ctx context.Context, systemID, record string) error {
	if !m.hasExpectation("SetScanGameIDMisses") {
		return nil
	}
	args := m.Called(ctx, systemID, record)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetScrapeRunMediaIDs(
	ctx context.Context, scraperID, runID string, systemDBID int64,
) (map[int64]struct{}, error) {
	args := m.Called(ctx, scraperID, runID, systemDBID)
	if result, ok := args.Get(0).(map[int64]struct{}); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) ClearScrapeRunMarkers(ctx context.Context, scraperID, runID string) error {
	if !m.hasExpectation("ClearScrapeRunMarkers") {
		return nil
	}
	args := m.Called(ctx, scraperID, runID)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UpsertMediaTags(ctx context.Context, mediaDBID int64, tags []database.TagInfo) error {
	args := m.Called(ctx, mediaDBID, tags)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UpsertMediaTitleTags(ctx context.Context, mediaTitleDBID int64, tags []database.TagInfo) error {
	args := m.Called(ctx, mediaTitleDBID, tags)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RecomputeTitleDisambiguation(ctx context.Context, titleDBIDs []int64) error {
	args := m.Called(ctx, titleDBIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) RecomputeSystemDisambiguation(ctx context.Context, systemDBIDs []int64) error {
	args := m.Called(ctx, systemDBIDs)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UpsertMediaTitleProperties(
	ctx context.Context, mediaTitleDBID int64, props []database.MediaProperty,
) error {
	args := m.Called(ctx, mediaTitleDBID, props)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) UpsertMediaProperties(
	ctx context.Context, mediaDBID int64, props []database.MediaProperty,
) error {
	args := m.Called(ctx, mediaDBID, props)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) ReplaceDirectoryProperties(
	ctx context.Context, systemDBID int64, props []database.DirectoryProperty,
) (bool, error) {
	if !m.hasExpectedCall("ReplaceDirectoryProperties") {
		return false, nil
	}
	args := m.Called(ctx, systemDBID, props)
	return args.Bool(0), args.Error(1)
}

func (m *MockMediaDBI) GetDirectoryProperties(
	ctx context.Context, systemDBID int64, path string,
) ([]database.MediaProperty, error) {
	if !m.hasExpectedCall("GetDirectoryProperties") {
		return nil, nil
	}
	args := m.Called(ctx, systemDBID, path)
	if result, ok := args.Get(0).([]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) ApplyScrapeResult(
	ctx context.Context, mediaDBID, mediaTitleDBID int64, write *database.ScrapeWrite,
) error {
	args := m.Called(ctx, mediaDBID, mediaTitleDBID, write)
	if err := args.Error(0); err != nil {
		return fmt.Errorf("mock operation failed: %w", err)
	}
	return nil
}

func (m *MockMediaDBI) ConsumeScrapeImageChanges() ([]string, bool) {
	if m.hasExpectedCall("ConsumeScrapeImageChanges") {
		args := m.Called()
		systems, ok := args.Get(0).([]string)
		if !ok {
			return nil, args.Bool(1)
		}
		return systems, args.Bool(1)
	}
	systems := m.ScrapeImageSystems
	all := m.ScrapeImageChangesAll
	m.ScrapeImageSystems = nil
	m.ScrapeImageChangesAll = false
	return systems, all
}

func (m *MockMediaDBI) MarkScrapeTagCacheStale(systemIDs []string) {
	if m.hasExpectedCall("MarkScrapeTagCacheStale") {
		m.Called(systemIDs)
	}
}

func (m *MockMediaDBI) RefreshScrapeTagCache(ctx context.Context) error {
	if !m.hasExpectedCall("RefreshScrapeTagCache") {
		return nil
	}
	args := m.Called(ctx)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaTitlesWithoutSentinel(
	ctx context.Context, systemDBID int64, sentinelTag string,
) ([]database.MediaTitle, error) {
	args := m.Called(ctx, systemDBID, sentinelTag)
	if result, ok := args.Get(0).([]database.MediaTitle); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

// ForEachMediaTitleWithoutSentinel streams the mock's
// FindMediaTitlesWithoutSentinel result, so tests set expectations on that
// method either way.
func (m *MockMediaDBI) ForEachMediaTitleWithoutSentinel(
	ctx context.Context, systemDBID int64, sentinelTag string, fn func(*database.MediaTitle) error,
) error {
	titles, err := m.FindMediaTitlesWithoutSentinel(ctx, systemDBID, sentinelTag)
	if err != nil {
		return err
	}
	for i := range titles {
		if err := fn(&titles[i]); err != nil {
			return err
		}
	}
	return nil
}

func (m *MockMediaDBI) FindMediaTitleByDBID(ctx context.Context, dbid int64) (*database.MediaTitle, error) {
	args := m.Called(ctx, dbid)
	if result, ok := args.Get(0).(*database.MediaTitle); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) FindMediaTitleBySystemAndSlug(
	ctx context.Context, systemDBID int64, slug string,
) (*database.MediaTitle, error) {
	args := m.Called(ctx, systemDBID, slug)
	if result, ok := args.Get(0).(*database.MediaTitle); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitleProperties(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.MediaProperty, error) {
	args := m.Called(ctx, mediaTitleDBID)
	if result, ok := args.Get(0).([]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitlePropertiesByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	args := m.Called(ctx, mediaTitleDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitlePropertyMetadata(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.MediaProperty, error) {
	if !m.hasExpectedCall("GetMediaTitlePropertyMetadata") && m.hasExpectedCall("GetMediaTitleProperties") {
		return m.GetMediaTitleProperties(ctx, mediaTitleDBID)
	}
	args := m.Called(ctx, mediaTitleDBID)
	if result, ok := args.Get(0).([]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitlePropertyMetadataByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	if !m.hasExpectedCall("GetMediaTitlePropertyMetadataByMediaTitleDBIDs") &&
		m.hasExpectedCall("GetMediaTitlePropertiesByMediaTitleDBIDs") {
		return m.GetMediaTitlePropertiesByMediaTitleDBIDs(ctx, mediaTitleDBIDs)
	}
	args := m.Called(ctx, mediaTitleDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaProperties(ctx context.Context, mediaDBID int64) ([]database.MediaProperty, error) {
	args := m.Called(ctx, mediaDBID)
	if result, ok := args.Get(0).([]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaPropertiesByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	args := m.Called(ctx, mediaDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaPropertyMetadata(
	ctx context.Context, mediaDBID int64,
) ([]database.MediaProperty, error) {
	if !m.hasExpectedCall("GetMediaPropertyMetadata") && m.hasExpectedCall("GetMediaProperties") {
		return m.GetMediaProperties(ctx, mediaDBID)
	}
	args := m.Called(ctx, mediaDBID)
	if result, ok := args.Get(0).([]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaPropertyMetadataByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.MediaProperty, error) {
	if !m.hasExpectedCall("GetMediaPropertyMetadataByMediaDBIDs") &&
		m.hasExpectedCall("GetMediaPropertiesByMediaDBIDs") {
		return m.GetMediaPropertiesByMediaDBIDs(ctx, mediaDBIDs)
	}
	args := m.Called(ctx, mediaDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.MediaProperty); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) DeleteMediaTitleProperty(ctx context.Context, mediaTitleDBID, typeTagDBID int64) error {
	args := m.Called(ctx, mediaTitleDBID, typeTagDBID)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) DeleteMediaProperty(ctx context.Context, mediaDBID, typeTagDBID int64) error {
	args := m.Called(ctx, mediaDBID, typeTagDBID)
	return args.Error(0) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) UpsertMediaBlob(ctx context.Context, contentType string, data []byte) (int64, error) {
	args := m.Called(ctx, contentType, data)
	if id, ok := args.Get(0).(int64); ok {
		return id, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return 0, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaBlob(ctx context.Context, blobDBID int64) (*database.MediaBlob, error) {
	args := m.Called(ctx, blobDBID)
	if result, ok := args.Get(0).(*database.MediaBlob); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaBlobDataCapped(
	ctx context.Context, blobDBID int64, maxBytes int64,
) (data []byte, contentType string, err error) {
	args := m.Called(ctx, blobDBID, maxBytes)
	if result, ok := args.Get(0).([]byte); ok {
		data = result
	}
	if result, ok := args.Get(1).(string); ok {
		contentType = result
	}
	return data, contentType, args.Error(2) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) PruneOrphanedBlobs(ctx context.Context) (int64, error) {
	args := m.Called(ctx)
	if n, ok := args.Get(0).(int64); ok {
		return n, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return 0, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaWithTitleAndSystem(
	ctx context.Context, mediaDBID int64,
) (*database.MediaFullRow, error) {
	args := m.Called(ctx, mediaDBID)
	if result, ok := args.Get(0).(*database.MediaFullRow); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaWithTitleAndSystemByIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64]database.MediaFullRow, error) {
	args := m.Called(ctx, mediaDBIDs)
	if result, ok := args.Get(0).(map[int64]database.MediaFullRow); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTagsByMediaDBID(
	ctx context.Context, mediaDBID int64,
) ([]database.TagInfo, error) {
	args := m.Called(ctx, mediaDBID)
	if result, ok := args.Get(0).([]database.TagInfo); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTagsByMediaDBIDs(
	ctx context.Context, mediaDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	args := m.Called(ctx, mediaDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.TagInfo); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitleTagsByMediaTitleDBID(
	ctx context.Context, mediaTitleDBID int64,
) ([]database.TagInfo, error) {
	args := m.Called(ctx, mediaTitleDBID)
	if result, ok := args.Get(0).([]database.TagInfo); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTitleTagsByMediaTitleDBIDs(
	ctx context.Context, mediaTitleDBIDs []int64,
) (map[int64][]database.TagInfo, error) {
	args := m.Called(ctx, mediaTitleDBIDs)
	if result, ok := args.Get(0).(map[int64][]database.TagInfo); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func (m *MockMediaDBI) GetMediaTagsByMediaRefs(
	ctx context.Context, refs []database.MediaRef,
) (map[int64][]database.TagInfo, error) {
	if !m.hasExpectedCall("GetMediaTagsByMediaRefs") {
		return map[int64][]database.TagInfo{}, nil
	}
	args := m.Called(ctx, refs)
	if result, ok := args.Get(0).(map[int64][]database.TagInfo); ok {
		return result, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
	}
	return nil, args.Error(1) //nolint:wrapcheck // mock passes testify errors through unwrapped by design
}

func TextMatcher() any {
	return mock.MatchedBy(func(text string) bool {
		// Accept any non-empty string
		return text != ""
	})
}

// SearchResultMatcher returns a testify matcher for database.SearchResult.
//
// Example usage:
//
//	mediaDB.On("SearchMedia", helpers.TextMatcher()).
//		Return([]database.SearchResult{fixtures.SampleSearchResults()[0]}, nil)
func SearchResultMatcher() any {
	return mock.MatchedBy(func(sr database.SearchResult) bool {
		// Basic validation - search result has required fields
		return sr.Name != ""
	})
}

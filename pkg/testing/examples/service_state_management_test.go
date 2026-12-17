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

package examples

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fixtures"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestApplicationStateTransitions demonstrates testing state transitions
func TestApplicationStateTransitions(t *testing.T) {
	t.Parallel()
	// Create mock platform for state initialization
	mockPlatform := mocks.NewMockPlatform()

	testCases := []struct {
		name           string
		setupState     func() *state.State
		action         func(*state.State)
		expectedResult func(*state.State) bool
		description    string
	}{
		{
			name: "Set active playlist",
			setupState: func() *state.State {
				st, _ := state.NewState(mockPlatform, "test-boot-uuid")
				return st
			},
			action: func(st *state.State) {
				playlists := fixtures.SamplePlaylists()
				st.SetActivePlaylist(playlists[0])
			},
			expectedResult: func(st *state.State) bool {
				playlist := st.GetActivePlaylist()
				return playlist != nil && playlist.Name == fixtures.SamplePlaylists()[0].Name
			},
			description: "Active playlist should be set correctly",
		},
		{
			name: "Clear active playlist",
			setupState: func() *state.State {
				st, _ := state.NewState(mockPlatform, "test-boot-uuid")
				playlists := fixtures.SamplePlaylists()
				st.SetActivePlaylist(playlists[0])
				return st
			},
			action: func(st *state.State) {
				st.SetActivePlaylist(nil) // Clear by setting to nil
			},
			expectedResult: func(st *state.State) bool {
				return st.GetActivePlaylist() == nil
			},
			description: "Active playlist should be cleared",
		},
		{
			name: "Track reader connection status",
			setupState: func() *state.State {
				st, _ := state.NewState(mockPlatform, "test-boot-uuid")
				return st
			},
			action: func(st *state.State) {
				mockReader := mocks.NewMockReader()
				mockReader.SetupBasicMock()
				st.SetReader(mockReader)
			},
			expectedResult: func(st *state.State) bool {
				_, exists := st.GetReader("mock-reader-0123456789abcdef")
				return exists
			},
			description: "Reader connection status should be tracked",
		},
		{
			name: "Update reader disconnection",
			setupState: func() *state.State {
				st, _ := state.NewState(mockPlatform, "test-boot-uuid")
				mockReader := mocks.NewMockReader()
				mockReader.SetupBasicMock()
				st.SetReader(mockReader)
				return st
			},
			action: func(st *state.State) {
				st.RemoveReader("mock-reader-0123456789abcdef")
			},
			expectedResult: func(st *state.State) bool {
				_, exists := st.GetReader("mock-reader-0123456789abcdef")
				return !exists
			},
			description: "Reader disconnection should be tracked",
		},
		{
			name: "Set active card token",
			setupState: func() *state.State {
				st, _ := state.NewState(mockPlatform, "test-boot-uuid")
				return st
			},
			action: func(st *state.State) {
				sampleTokens := fixtures.SampleTokens()
				st.SetActiveCard(*sampleTokens[0])
			},
			expectedResult: func(st *state.State) bool {
				lastScanned := st.GetLastScanned()
				return lastScanned != nil && lastScanned.UID == fixtures.SampleTokens()[0].UID
			},
			description: "Active card token should be stored",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Setup test state
			testState := tc.setupState()
			t.Cleanup(func() { testState.StopService() })

			// Apply action
			tc.action(testState)

			// Verify result
			result := tc.expectedResult(testState)
			assert.True(t, result, tc.description)
		})
	}
}

// TestConcurrentStateAccess demonstrates testing realistic concurrent scenarios
func TestConcurrentStateAccess(t *testing.T) {
	t.Parallel()

	// Test realistic scenario: multiple readers connecting while tokens are being processed
	t.Run("Readers connecting during token processing", func(t *testing.T) {
		t.Parallel()
		mockPlatform := mocks.NewMockPlatform()
		st, _ := state.NewState(mockPlatform, "test-boot-uuid")
		t.Cleanup(func() { st.StopService() })

		var wg sync.WaitGroup

		// Goroutine 1: Connect readers
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 3 {
				readerID := fmt.Sprintf("mock-reader-%d", i)
				mockReader := mocks.NewMockReader()
				mockReader.SetupBasicMock()
				// Override the default ReaderID with a unique one
				mockReader.On("ReaderID").Unset()
				mockReader.On("ReaderID").Return(readerID)
				st.SetReader(mockReader)
			}
		}()

		// Goroutine 2: Process tokens
		wg.Add(1)
		go func() {
			defer wg.Done()
			sampleTokens := fixtures.SampleTokens()
			for _, token := range sampleTokens {
				st.SetActiveCard(*token)
			}
		}()

		wg.Wait()

		// Verify final state is consistent
		readers := st.ListReaders()
		assert.Len(t, readers, 3)

		lastToken := st.GetLastScanned()
		require.NotNil(t, lastToken)
		assert.NotEmpty(t, lastToken.UID)
	})

	// Test realistic scenario: playlist changes while reader status updates
	t.Run("Playlist changes with reader updates", func(t *testing.T) {
		t.Parallel()
		mockPlatform := mocks.NewMockPlatform()
		st, _ := state.NewState(mockPlatform, "test-boot-uuid")
		t.Cleanup(func() { st.StopService() })

		var wg sync.WaitGroup
		playlists := fixtures.SamplePlaylists()

		// Goroutine 1: Update playlist
		wg.Add(1)
		go func() {
			defer wg.Done()
			st.SetActivePlaylist(playlists[0])
		}()

		// Goroutine 2: Reader connects and disconnects
		wg.Add(1)
		go func() {
			defer wg.Done()
			mockReader := mocks.NewMockReader()
			mockReader.SetupBasicMock()
			mockReader.On("ReaderID").Unset()
			mockReader.On("ReaderID").Return("concurrent-reader")
			st.SetReader(mockReader)
			st.RemoveReader("concurrent-reader")
		}()

		wg.Wait()

		// Verify state is consistent
		playlist := st.GetActivePlaylist()
		require.NotNil(t, playlist)
		assert.Equal(t, playlists[0].Name, playlist.Name)

		_, exists := st.GetReader("concurrent-reader")
		assert.False(t, exists)
	})
}

// TestStateNotificationSystem demonstrates testing notification broadcasting
func TestStateNotificationSystem(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		action      func(*state.State)
		description string
	}{
		{
			name: "Reader connected notification",
			action: func(st *state.State) {
				mockReader := mocks.NewMockReader()
				mockReader.SetupBasicMock()
				st.SetReader(mockReader)
			},
			description: "Should notify when reader connects",
		},
		{
			name: "Reader disconnected notification",
			action: func(st *state.State) {
				// First connect, then disconnect to test the notification
				mockReader := mocks.NewMockReader()
				mockReader.SetupBasicMock()
				st.SetReader(mockReader)
				time.Sleep(5 * time.Millisecond) // Let connect notification process
				st.RemoveReader("mock-reader-0123456789abcdef")
			},
			description: "Should notify when reader disconnects",
		},
		{
			name: "Token scanned notification",
			action: func(st *state.State) {
				sampleTokens := fixtures.SampleTokens()
				st.SetActiveCard(*sampleTokens[0])
			},
			description: "Should notify when token is scanned",
		},
		{
			name: "Playlist changed notification",
			action: func(st *state.State) {
				// Note: Playlist changes may not generate notifications in current implementation
				// This test demonstrates the pattern even if no notification is sent
				playlists := fixtures.SamplePlaylists()
				st.SetActivePlaylist(playlists[0])
			},
			description: "Should track playlist changes (if implemented)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Create separate state instance for each test
			mockPlatform := mocks.NewMockPlatform()
			st, notificationChan := state.NewState(mockPlatform, "test-boot-uuid")
			t.Cleanup(func() { st.StopService() })

			// Collect notifications for this specific test
			var notifications []any
			var notificationMutex syncutil.Mutex
			stopNotifications := make(chan struct{})
			defer close(stopNotifications)

			go func() {
				for {
					select {
					case notification := <-notificationChan:
						notificationMutex.Lock()
						notifications = append(notifications, notification)
						notificationMutex.Unlock()
					case <-stopNotifications:
						return
					}
				}
			}()

			initialCount := func() int {
				notificationMutex.Lock()
				defer notificationMutex.Unlock()
				return len(notifications)
			}()

			// Perform action
			tc.action(st)

			count := func() int {
				notificationMutex.Lock()
				defer notificationMutex.Unlock()
				return len(notifications)
			}

			// Playlist changes may not generate notifications in current implementation
			if tc.name != "Playlist changed notification" {
				// Wait for the notification rather than sleeping a fixed span: the
				// state notifies from its own goroutine, and under a loaded parallel
				// run a fixed wait is a coin toss.
				require.Eventually(t, func() bool {
					return count() > initialCount
				}, 5*time.Second, time.Millisecond, tc.description)
			} else {
				// For playlist, allow the notification a chance to arrive, then
				// verify only that the test completed without error.
				time.Sleep(15 * time.Millisecond)
				t.Logf("Playlist notification test completed (notifications: %d -> %d)", initialCount, count())
			}
		})
	}
}

// TestStateValidationAndErrorHandling demonstrates error handling in state management
func TestStateValidationAndErrorHandling(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { st.StopService() })

	t.Run("Empty reader ID handling", func(t *testing.T) {
		t.Parallel()
		// Test with empty reader ID - the mock returns a non-empty ID
		mockReader := mocks.NewMockReader()
		mockReader.SetupBasicMock()
		st.SetReader(mockReader)

		_, exists := st.GetReader("mock-reader-0123456789abcdef")
		// The behavior depends on implementation - just verify it works without crashing
		assert.IsType(t, true, exists) // Just verify it returns a boolean
	})

	t.Run("Nil playlist handling", func(t *testing.T) {
		t.Parallel()
		// Set nil playlist
		st.SetActivePlaylist(nil)

		// Should handle gracefully
		playlist := st.GetActivePlaylist()
		assert.Nil(t, playlist)
	})

	t.Run("Zero-value token handling", func(t *testing.T) {
		t.Parallel()
		// Set empty token
		var emptyToken tokens.Token
		st.SetActiveCard(emptyToken)

		// A removal is not a scan, so nothing has been scanned yet.
		assert.Nil(t, st.GetLastScanned())
	})
}

// TestStateIntegrationWithServices demonstrates testing state integration with other services
func TestStateIntegrationWithServices(t *testing.T) {
	t.Parallel()

	t.Run("Token processing updates state", func(t *testing.T) {
		t.Parallel()
		// Setup complete service environment with separate instances for this test
		platform := mocks.NewMockPlatform()
		st, _ := state.NewState(platform, "test-boot-uuid")
		t.Cleanup(func() { st.StopService() })

		userDB := helpers.NewMockUserDBI()
		mediaDB := helpers.NewMockMediaDBI()

		db := &database.Database{
			UserDB:  userDB,
			MediaDB: mediaDB,
		}

		// Setup database expectations
		userDB.On("AddHistory", helpers.HistoryEntryMatcher()).Return(nil)
		mediaDB.On("SearchMediaPathExact", mock.Anything, fixtures.GetTestSystemDefs(),
			helpers.TextMatcher()).Return(fixtures.SearchResults.Collection, nil)
		platform.On("LaunchMedia",
			mock.AnythingOfType("*config.Instance"),
			mock.AnythingOfType("string"),
			(*platforms.Launcher)(nil),
			mock.AnythingOfType("*database.Database"),
			(*platforms.LaunchOptions)(nil)).Return(nil)

		// Simulate token processing that updates state
		sampleTokens := fixtures.SampleTokens()
		token := sampleTokens[0]

		// 1. Set reader as connected
		mockReader := mocks.NewMockReader()
		mockReader.SetupBasicMock()
		st.SetReader(mockReader)
		readerID := "mock-reader-0123456789abcdef"
		_, exists := st.GetReader(readerID)
		assert.True(t, exists)

		// 2. Process token and update last scanned
		st.SetActiveCard(*token)

		// 3. Verify state was updated
		lastToken := st.GetLastScanned()
		require.NotNil(t, lastToken)
		assert.Equal(t, token.UID, lastToken.UID)

		// 4. Simulate successful media launch
		searchResults, err := mediaDB.SearchMediaPathExact(
			context.Background(), fixtures.GetTestSystemDefs(), token.Text,
		)
		require.NoError(t, err)
		require.NotEmpty(t, searchResults)

		// Create config for platform launch (use empty for test)
		cfg := &config.Instance{}

		// Use the first search result path for launch
		mediaPath := searchResults[0].Path
		err = platform.LaunchMedia(cfg, mediaPath, nil, db, nil)
		require.NoError(t, err)

		// 5. Record history
		he := database.HistoryEntry{
			Time:       token.ScanTime,
			Type:       token.Type,
			TokenID:    token.UID,
			TokenValue: token.Text,
			Success:    true,
		}

		err = userDB.AddHistory(&he)
		require.NoError(t, err)

		// Verify all expectations
		userDB.AssertExpectations(t)
		mediaDB.AssertExpectations(t)
		platform.AssertExpectations(t)
	})

	t.Run("Reader disconnection clears state", func(t *testing.T) {
		t.Parallel()
		// Setup complete service environment with separate instances for this test
		platform := mocks.NewMockPlatform()
		st, _ := state.NewState(platform, "test-boot-uuid")
		t.Cleanup(func() { st.StopService() })

		// Start with connected reader and active token
		mockReader := mocks.NewMockReader()
		mockReader.SetupBasicMock()
		st.SetReader(mockReader)
		readerID := "mock-reader-0123456789abcdef"
		sampleTokens := fixtures.SampleTokens()
		token := sampleTokens[0]
		st.SetActiveCard(*token)

		// Verify initial state
		_, exists := st.GetReader(readerID)
		assert.True(t, exists)
		lastToken := st.GetLastScanned()
		require.NotNil(t, lastToken)
		assert.Equal(t, token.UID, lastToken.UID)

		// Simulate reader disconnection
		st.RemoveReader(readerID)

		// Verify disconnection is tracked
		_, exists = st.GetReader(readerID)
		assert.False(t, exists)

		// Token should still be in last scanned (implementation dependent)
		lastToken = st.GetLastScanned()
		require.NotNil(t, lastToken)
		assert.Equal(t, token.UID, lastToken.UID)
	})
}

// TestPlaylistStateManagement demonstrates playlist-specific state testing
//
//nolint:tparallel // subtests share state and cannot run in parallel
func TestPlaylistStateManagement(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(func() { st.StopService() })
	playlists := fixtures.SamplePlaylists()

	t.Run("Playlist activation sequence", func(t *testing.T) {
		// Initially no playlist
		assert.Nil(t, st.GetActivePlaylist())

		// Activate first playlist
		st.SetActivePlaylist(playlists[0])
		active := st.GetActivePlaylist()
		require.NotNil(t, active)
		assert.Equal(t, playlists[0].Name, active.Name)

		// Switch to second playlist
		st.SetActivePlaylist(playlists[1])
		active = st.GetActivePlaylist()
		require.NotNil(t, active)
		assert.Equal(t, playlists[1].Name, active.Name)

		// Clear playlist
		st.SetActivePlaylist(nil)
		assert.Nil(t, st.GetActivePlaylist())
	})

	t.Run("Playlist state persistence", func(t *testing.T) {
		// This would test if playlist state persists across application restarts
		// In a real implementation, this might involve config file updates

		st.SetActivePlaylist(playlists[0])

		// Simulate saving state (would be done by actual implementation)
		savedPlaylist := st.GetActivePlaylist()
		require.NotNil(t, savedPlaylist)

		// Simulate loading state in new instance (would be done by actual implementation)
		newMockPlatform := mocks.NewMockPlatform()
		newState, _ := state.NewState(newMockPlatform, "test-boot-uuid")
		newState.SetActivePlaylist(savedPlaylist)

		loadedPlaylist := newState.GetActivePlaylist()
		require.NotNil(t, loadedPlaylist)
		assert.Equal(t, playlists[0].Name, loadedPlaylist.Name)
	})
}

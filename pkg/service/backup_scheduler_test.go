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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	stateservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRemoteBackupDue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	unreliableNow := time.Date(1970, 1, 1, 12, 0, 0, 0, time.UTC)
	unreliableStored := time.Date(1970, 1, 1, 1, 0, 0, 0, time.UTC)

	tests := []struct {
		lastRun     *string
		lastSuccess *string
		now         time.Time
		schedule    string
		name        string
		want        bool
	}{
		{name: "unreliable now never due", now: unreliableNow, schedule: "daily", want: false},
		{name: "no run daily due", now: now, schedule: "daily", want: true},
		{name: "manual never due", now: now, schedule: "manual", want: false},
		{name: "invalid never due", now: now, schedule: "hourly", want: false},
		{
			name: "daily too recent", now: now, schedule: "daily",
			lastRun: backupTime(now.Add(-23 * time.Hour)), want: false,
		},
		{name: "daily due", now: now, schedule: "daily", lastRun: backupTime(now.Add(-24 * time.Hour)), want: true},
		{
			name: "weekly too recent", now: now, schedule: "weekly",
			lastRun: backupTime(now.AddDate(0, 0, -6)), want: false,
		},
		{name: "weekly due", now: now, schedule: "weekly", lastRun: backupTime(now.AddDate(0, 0, -7)), want: true},
		{name: "invalid timestamp due", now: now, schedule: "daily", lastRun: stringPtr("bad-time"), want: true},
		{
			name: "unreliable stored timestamp ignored", now: now, schedule: "daily",
			lastRun: backupTime(unreliableStored), want: true,
		},
		{
			name: "newer last success controls due check",
			now:  now, schedule: "daily",
			lastRun: backupTime(now.Add(-48 * time.Hour)), lastSuccess: backupTime(now.Add(-23 * time.Hour)),
			want: false,
		},
		{
			name: "newer last run controls due check",
			now:  now, schedule: "daily",
			lastRun: backupTime(now.Add(-23 * time.Hour)), lastSuccess: backupTime(now.Add(-48 * time.Hour)),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status := models.BackupStatusEntry{LastRunAt: tt.lastRun, LastSuccessAt: tt.lastSuccess}
			assert.Equal(t, tt.want, remoteBackupDue(tt.now, &status, tt.schedule))
		})
	}
}

func TestRemoteBackupDueRetriesSoonerAfterFailure(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)

	failedRecently := models.BackupStatusEntry{
		LastStatus: backupsvc.StatusFailed,
		LastRunAt:  backupTime(now.Add(-30 * time.Minute)),
	}
	assert.False(t, remoteBackupDue(now, &failedRecently, "daily"),
		"a failed run still backs off for the retry interval")

	failedAWhileAgo := models.BackupStatusEntry{
		LastStatus: backupsvc.StatusFailed,
		LastRunAt:  backupTime(now.Add(-2 * time.Hour)),
	}
	assert.True(t, remoteBackupDue(now, &failedAWhileAgo, "daily"),
		"a failed run retries after the failure interval, not the full schedule")

	succeededRecently := models.BackupStatusEntry{
		LastStatus: backupsvc.StatusSuccess,
		LastRunAt:  backupTime(now.Add(-2 * time.Hour)),
	}
	assert.False(t, remoteBackupDue(now, &succeededRecently, "daily"),
		"success resets to the normal schedule interval")
}

func TestOnlineFailureRequiresWarning(t *testing.T) {
	t.Parallel()

	failure := errors.New("remote request failed")
	tests := []struct {
		err      error
		name     string
		expected bool
		want     bool
	}{
		{name: "nil", want: false},
		{name: "expected inactivity", err: failure, expected: true, want: false},
		{name: "shutdown cancellation", err: context.Canceled, want: false},
		{name: "wrapped shutdown cancellation", err: errors.Join(failure, context.Canceled), want: false},
		{name: "actionable failure", err: failure, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, onlineFailureRequiresWarning(tt.err, tt.expected))
		})
	}
}

func TestRemoteHeartbeatStateBacksOffFailuresAndRecordsOnlySuccess(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	state := intervalState{backoff: remoteHeartbeatInitialBackoff}
	assert.True(t, state.due(now, remoteHeartbeatInterval))

	state.recordFailure(now, remoteHeartbeatInitialBackoff, remoteHeartbeatMaxBackoff)
	assert.True(t, state.lastSuccess.IsZero(), "failure must not advance heartbeat success time")
	assert.False(t, state.due(now.Add(30*time.Second), remoteHeartbeatInterval))
	assert.True(t, state.due(now.Add(remoteHeartbeatInitialBackoff), remoteHeartbeatInterval))
	assert.Equal(t, 2*remoteHeartbeatInitialBackoff, state.backoff)

	succeededAt := now.Add(remoteHeartbeatInitialBackoff)
	state.recordSuccess(succeededAt, remoteHeartbeatInitialBackoff)
	assert.Equal(t, succeededAt, state.lastSuccess)
	assert.False(t, state.due(succeededAt.Add(time.Hour), remoteHeartbeatInterval))
	assert.True(t, state.due(succeededAt.Add(remoteHeartbeatInterval), remoteHeartbeatInterval))
	assert.Equal(t, remoteHeartbeatInitialBackoff, state.backoff)
}

func TestPlaySyncDuePendingBypassesIntervalButHonorsBackoff(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	s := intervalState{lastSuccess: now.Add(-time.Minute)}

	assert.False(t, playSyncDue(&s, now, false), "periodic sync must honor the success interval")
	assert.True(t, playSyncDue(&s, now, true), "completed session must request an immediate sync")

	s.nextAttempt = now.Add(time.Minute)
	assert.False(t, playSyncDue(&s, now, true), "completed session must not bypass failure backoff")
	assert.True(t, playSyncDue(&s, now.Add(time.Minute), true))

	s.idle = true
	s.nextAttempt = time.Time{}
	assert.False(t, playSyncDue(&s, now.Add(time.Minute), true), "pending sync must remain idle while ineligible")
}

func TestRecordPlaySyncError_DoesNotBackoffExpectedInactivity(t *testing.T) {
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{})
	t.Cleanup(config.ClearAuthCfgForTesting)
	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	manager := backupsvc.NewManager(cfg, nil, nil)
	_, disabledErr := manager.SyncPlayHistory(t.Context())
	require.Error(t, disabledErr)
	require.True(t, backupsvc.IsPlaySyncDisabledError(disabledErr))
	cfg.SetPlaytimeSync(true)
	_, unlinkedErr := manager.SyncPlayHistory(t.Context())
	require.Error(t, unlinkedErr)
	require.True(t, backupsvc.IsRemoteUnlinkedError(unlinkedErr))

	now := time.Date(2026, 8, 8, 10, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		err  error
		name string
	}{
		{name: "disabled", err: disabledErr},
		{name: "unlinked", err: unlinkedErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state := intervalState{
				nextAttempt: now.Add(time.Hour),
				backoff:     remoteHeartbeatMaxBackoff,
			}

			assert.True(t, recordPlaySyncError(&state, now, tt.err))
			assert.True(t, state.idle)
			assert.True(t, state.nextAttempt.IsZero(), "eligibility change must allow the next request immediately")
			assert.Equal(t, remoteHeartbeatInitialBackoff, state.backoff)
		})
	}

	state := intervalState{backoff: remoteHeartbeatInitialBackoff}
	networkErr := errors.New("network unavailable")
	assert.False(t, recordPlaySyncError(&state, now, networkErr))
	assert.False(t, state.idle)
	assert.Equal(t, now.Add(remoteHeartbeatInitialBackoff), state.nextAttempt)
	assert.Equal(t, 2*remoteHeartbeatInitialBackoff, state.backoff)
}

func TestRemoteBackupScheduler_PlaySyncRequestBypassesSuccessInterval(t *testing.T) {
	rootDir := t.TempDir()
	var watermarkRequests atomic.Int32
	watermarkSeen := make(chan int32, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "device-1", "name": "test", "backup_active": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/play-sessions/watermark":
			count := watermarkRequests.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"watermark": nil})
			watermarkSeen <- count
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
	cfg.SetBackupRemoteEnabled(false)
	cfg.SetPlaytimeSync(true)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: rootDir, ConfigDir: rootDir,
	}).Maybe()
	st, _ := stateservice.NewState(mockPlatform, "test-boot")
	t.Cleanup(st.StopService)

	mockUserDB := testhelpers.NewMockUserDBI()
	syncFinished := make(chan struct{}, 2)
	mockUserDB.On("ResetMediaHistorySyncAfter", (*time.Time)(nil)).Return(nil).Twice()
	mockUserDB.On("GetMediaHistorySyncBatch", time.Time{}, int64(0), mock.Anything).
		Run(func(mock.Arguments) { syncFinished <- struct{}{} }).
		Return([]database.MediaHistoryEntry{}, nil).Twice()
	db := &database.Database{UserDB: mockUserDB}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	playSyncRequests := make(chan struct{}, 1)
	done := make(chan struct{})
	// Remote backup is disabled, so this loop exercises heartbeat and play
	// sync only; the idle scheduler must never be reached.
	go func() {
		remoteBackupSchedulerLoop(
			ctx, cfg, mockPlatform, db, st, nil, syncutil.NewPauser(), playSyncRequests,
			autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
			func(time.Duration) *time.Ticker { return time.NewTicker(time.Hour) },
		)
		close(done)
	}()

	waitForWatermark := func(want int32) {
		t.Helper()
		select {
		case got := <-watermarkSeen:
			assert.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for play sync request %d", want)
		}
	}
	waitForSync := func() {
		t.Helper()
		select {
		case <-syncFinished:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for play sync to finish")
		}
	}
	waitForWatermark(1)
	waitForSync()
	playSyncRequests <- struct{}{}
	waitForWatermark(2)
	waitForSync()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("backup scheduler did not stop after cancellation")
	}
	assert.Equal(t, int32(2), watermarkRequests.Load())
	mockUserDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestRemoteBackupScheduler_PlaySyncExpectedInactivityResumes(t *testing.T) {
	tests := []struct {
		name             string
		initiallyLinked  bool
		initiallyEnabled bool
	}{
		{name: "disabled", initiallyLinked: true, initiallyEnabled: false},
		{name: "unlinked", initiallyLinked: false, initiallyEnabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.SetAuthCfgForTesting(map[string]config.CredentialEntry{})
			t.Cleanup(config.ClearAuthCfgForTesting)
			rootDir := t.TempDir()
			watermarkSeen := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": "device-1", "name": "test", "backup_active": false,
					})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/device/play-sessions/watermark":
					_ = json.NewEncoder(w).Encode(map[string]any{"watermark": nil})
					watermarkSeen <- struct{}{}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
			require.NoError(t, err)
			require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
			cfg.SetBackupRemoteEnabled(false)
			cfg.SetPlaytimeSync(tt.initiallyEnabled)
			credentials := map[string]config.CredentialEntry{
				config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
			}
			if tt.initiallyLinked {
				config.SetAuthCfgForTesting(credentials)
			}

			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("ID").Return("test-platform").Maybe()
			mockPlatform.On("Settings").Return(platforms.Settings{
				DataDir: rootDir, ConfigDir: rootDir,
			}).Maybe()
			st, _ := stateservice.NewState(mockPlatform, "test-boot")
			t.Cleanup(st.StopService)

			mockUserDB := testhelpers.NewMockUserDBI()
			syncFinished := make(chan struct{}, 1)
			mockUserDB.On("ResetMediaHistorySyncAfter", (*time.Time)(nil)).Return(nil).Once()
			mockUserDB.On("GetMediaHistorySyncBatch", time.Time{}, int64(0), mock.Anything).
				Run(func(mock.Arguments) { syncFinished <- struct{}{} }).
				Return([]database.MediaHistoryEntry{}, nil).Once()
			db := &database.Database{UserDB: mockUserDB}

			ctx, cancel := context.WithCancel(t.Context())
			playSyncRequests := make(chan struct{}, 1)
			ready := make(chan struct{})
			done := make(chan struct{})
			go func() {
				remoteBackupSchedulerLoop(
					ctx, cfg, mockPlatform, db, st, nil, syncutil.NewPauser(), playSyncRequests,
					autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
					func(time.Duration) *time.Ticker {
						close(ready)
						return time.NewTicker(time.Hour)
					},
				)
				close(done)
			}()
			<-ready
			select {
			case <-watermarkSeen:
				t.Fatal("play sync ran while expected to remain idle")
			default:
			}

			cfg.SetPlaytimeSync(true)
			config.SetAuthCfgForTesting(credentials)
			playSyncRequests <- struct{}{}
			select {
			case <-watermarkSeen:
			case <-time.After(5 * time.Second):
				t.Fatal("play sync did not resume after becoming eligible")
			}
			select {
			case <-syncFinished:
			case <-time.After(5 * time.Second):
				t.Fatal("resumed play sync did not finish")
			}

			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("backup scheduler did not stop after cancellation")
			}
			mockUserDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func TestRemoteBackupScheduler_PlaySyncRemoteUnlinkedWaitsForCredentialChange(t *testing.T) {
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{})
	t.Cleanup(config.ClearAuthCfgForTesting)
	rootDir := t.TempDir()
	var watermarkRequests atomic.Int32
	watermarkSeen := make(chan int32, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/play-sessions/watermark":
			count := watermarkRequests.Add(1)
			watermarkSeen <- count
			if r.Header.Get("Authorization") == "Bearer stale-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"watermark": nil})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
	cfg.SetBackupRemoteEnabled(false)
	cfg.SetPlaytimeSync(true)
	lookupURL := config.RemoteAuthLookupURL(server.URL)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		lookupURL: {Bearer: "stale-token"},
	})

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: rootDir, ConfigDir: rootDir,
	}).Maybe()
	st, _ := stateservice.NewState(mockPlatform, "test-boot")
	t.Cleanup(st.StopService)

	mockUserDB := testhelpers.NewMockUserDBI()
	syncFinished := make(chan struct{}, 1)
	mockUserDB.On("ResetMediaHistorySyncAfter", (*time.Time)(nil)).Return(nil).Once()
	mockUserDB.On("GetMediaHistorySyncBatch", time.Time{}, int64(0), mock.Anything).
		Run(func(mock.Arguments) { syncFinished <- struct{}{} }).
		Return([]database.MediaHistoryEntry{}, nil).Once()
	db := &database.Database{UserDB: mockUserDB}

	ctx, cancel := context.WithCancel(t.Context())
	playSyncRequests := make(chan struct{}, 1)
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		remoteBackupSchedulerLoop(
			ctx, cfg, mockPlatform, db, st, nil, syncutil.NewPauser(), playSyncRequests,
			autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
			func(time.Duration) *time.Ticker {
				close(ready)
				return time.NewTicker(time.Hour)
			},
		)
		close(done)
	}()
	<-ready
	select {
	case count := <-watermarkSeen:
		assert.Equal(t, int32(1), count)
	case <-time.After(5 * time.Second):
		t.Fatal("initial play sync did not reach remote unlinked response")
	}

	playSyncRequests <- struct{}{}
	select {
	case <-watermarkSeen:
		t.Fatal("play sync retried without a bearer configuration change")
	case <-time.After(250 * time.Millisecond):
	}

	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		lookupURL: {Bearer: "linked-token"},
	})
	playSyncRequests <- struct{}{}
	select {
	case count := <-watermarkSeen:
		assert.Equal(t, int32(2), count)
	case <-time.After(5 * time.Second):
		t.Fatal("play sync did not resume after bearer configuration changed")
	}
	select {
	case <-syncFinished:
	case <-time.After(5 * time.Second):
		t.Fatal("resumed play sync did not finish")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("backup scheduler did not stop after cancellation")
	}
	assert.Equal(t, int32(2), watermarkRequests.Load())
	mockUserDB.AssertExpectations(t)
	mockPlatform.AssertExpectations(t)
}

func TestRemoteBackupScheduleInterval(t *testing.T) {
	t.Parallel()

	daily, ok := remoteBackupScheduleInterval("daily")
	require.True(t, ok)
	assert.Equal(t, 24*time.Hour, daily)

	weekly, ok := remoteBackupScheduleInterval("weekly")
	require.True(t, ok)
	assert.Equal(t, 7*24*time.Hour, weekly)

	_, ok = remoteBackupScheduleInterval("manual")
	assert.False(t, ok)
}

func TestStaleNoticeStateShouldNotify(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	var state staleNoticeState

	assert.False(t, state.shouldNotify(now, false))
	assert.True(t, state.shouldNotify(now, true))
	// Paced: not re-posted within the notice interval.
	assert.False(t, state.shouldNotify(now.Add(time.Hour), true))
	assert.True(t, state.shouldNotify(now.Add(remoteBackupStaleNoticeInterval), true))
	// Clearing staleness re-arms for the next episode.
	assert.False(t, state.shouldNotify(now.Add(25*time.Hour), false))
	assert.True(t, state.shouldNotify(now.Add(26*time.Hour), true))
}

func backupTime(t time.Time) *string {
	return stringPtr(t.Format(time.RFC3339Nano))
}

func stringPtr(s string) *string { return &s }

func TestScheduledRemoteBackupDueUsesAvailabilityFreshness(t *testing.T) {
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	rootDir := t.TempDir()
	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	cfg.SetBackupRemoteEnabled(true)
	cfg.SetBackupRemoteSchedule("daily")
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{DataDir: rootDir})

	statusPath := filepath.Join(rootDir, "backups", "status.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(statusPath), 0o750))
	writeUnavailableStatus := func(checkedAt time.Time) {
		t.Helper()
		data, marshalErr := json.Marshal(map[string]any{
			"remote": map[string]any{
				"lastStatus":            backupsvc.StatusNever,
				"availability":          backupsvc.RemoteAvailabilityUnavailable,
				"availabilityCheckedAt": checkedAt.Format(time.RFC3339Nano),
			},
		})
		require.NoError(t, marshalErr)
		require.NoError(t, os.WriteFile(statusPath, data, 0o600))
	}

	writeUnavailableStatus(now.Add(-time.Minute))
	assert.False(t, scheduledRemoteBackupDue(now, cfg, pl, nil),
		"fresh unavailable state must suppress scheduled work")

	writeUnavailableStatus(now.Add(-10 * time.Minute))
	assert.True(t, scheduledRemoteBackupDue(now, cfg, pl, nil),
		"stale unavailable state must schedule work so eligibility can refresh")
	pl.AssertExpectations(t)
}

func TestRunScheduledRemoteBackupSkipsWhilePaused(t *testing.T) {
	t.Parallel()
	pauser := syncutil.NewPauser()
	pauser.Pause()
	// The pause gate must be checked before anything else: the nil platform
	// and database would panic if the run proceeded past it.
	runScheduledRemoteBackup(context.Background(), nil, nil, nil, nil, pauser)
}

// TestRemoteHeartbeatResendsOnCapabilityChange pins that a consent switch the
// user just flipped reaches the account on the next scheduler pass. Waiting
// out the daily heartbeat interval would leave the account showing Library
// sync as on for up to a day after it was turned off.
func TestRemoteHeartbeatResendsOnCapabilityChange(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	rootDir := t.TempDir()
	heartbeats := make(chan map[string]any, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			var body struct {
				Capabilities map[string]any `json:"capabilities"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			heartbeats <- body.Capabilities
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "device-1", "name": "test", "backup_active": false,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
	cfg.SetBackupRemoteEnabled(false)
	cfg.SetPlaytimeSync(false)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test-platform").Maybe()
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: rootDir, ConfigDir: rootDir,
	}).Maybe()
	st, _ := stateservice.NewState(mockPlatform, "test-boot")
	t.Cleanup(st.StopService)
	db := &database.Database{UserDB: testhelpers.NewMockUserDBI()}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		remoteBackupSchedulerLoop(
			ctx, cfg, mockPlatform, db, st, nil, syncutil.NewPauser(), make(chan struct{}),
			autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
			func(time.Duration) *time.Ticker { return time.NewTicker(5 * time.Millisecond) },
		)
		close(done)
	}()

	waitForHeartbeat := func() map[string]any {
		t.Helper()
		select {
		case capabilities := <-heartbeats:
			return capabilities
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for heartbeat")
			return nil
		}
	}

	startup := waitForHeartbeat()
	assert.Equal(t, map[string]any{"version": float64(1), "enabled": false}, startup["library_sync"],
		"the startup heartbeat reports Library sync as off")

	// Many passes with nothing changed must not re-send: the daily interval
	// still holds while the capability document is the one already reported.
	require.Never(t, func() bool { return len(heartbeats) > 0 }, 200*time.Millisecond, 10*time.Millisecond,
		"an unchanged capability document is not re-sent every pass")

	cfg.SetLibrarySync(true)
	enabled := waitForHeartbeat()
	assert.Equal(t, map[string]any{"version": float64(1), "enabled": true}, enabled["library_sync"],
		"turning Library sync on is reported without waiting out the daily interval")

	cfg.SetLibrarySync(false)
	disabled := waitForHeartbeat()
	assert.Equal(t, map[string]any{"version": float64(1), "enabled": false}, disabled["library_sync"],
		"turning Library sync off is reported just as promptly")

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("backup scheduler did not stop after cancellation")
	}
}

// scheduledAttemptEnv runs scheduled backups against a test server and reads
// back the backup attempt report each one queued.
type scheduledAttemptEnv struct {
	cfg      *config.Instance
	platform *mocks.MockPlatform
	st       *stateservice.State
	db       *database.Database
	rootDir  string
}

func newScheduledAttemptEnv(t *testing.T, handler http.HandlerFunc) *scheduledAttemptEnv {
	t.Helper()
	rootDir := t.TempDir()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
	cfg.SetBackupRemoteEnabled(true)
	cfg.SetBackupRemoteSchedule("daily")
	cfg.SetPlaytimeSync(false)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)
	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("test-platform").Maybe()
	pl.On("Settings").Return(platforms.Settings{DataDir: rootDir, ConfigDir: rootDir}).Maybe()
	st, _ := stateservice.NewState(pl, "test-boot")
	t.Cleanup(st.StopService)
	return &scheduledAttemptEnv{
		cfg: cfg, platform: pl, st: st, rootDir: rootDir,
		db: &database.Database{UserDB: testhelpers.NewMockUserDBI()},
	}
}

func (e *scheduledAttemptEnv) pendingAttempt(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.rootDir, "backups", "status.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var status struct {
		PendingAttempt map[string]any `json:"pendingAttempt"`
	}
	require.NoError(t, json.Unmarshal(data, &status))
	return status.PendingAttempt
}

func deviceMeHandler(t *testing.T, meStatus int, backupActive bool, heartbeatStatus int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
			if meStatus != http.StatusOK {
				w.WriteHeader(meStatus)
				return
			}
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"id": "device-1", "name": "test", "backup_active": backupActive,
			}))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			w.WriteHeader(heartbeatStatus)
		default:
			http.NotFound(w, r)
		}
	}
}

// TestRunScheduledRemoteBackupReportsOutcomes pins which scheduled runs are
// reported to the service, and with which status and reason.
func TestRunScheduledRemoteBackupReportsOutcomes(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	tests := []struct {
		handler    func(t *testing.T) http.HandlerFunc
		name       string
		wantStatus string
		wantReason string
		busy       bool
	}{
		{
			name:    "busy",
			handler: func(t *testing.T) http.HandlerFunc { return deviceMeHandler(t, 200, true, 204) },
			busy:    true, wantStatus: backupsvc.AttemptStatusSkipped, wantReason: backupsvc.AttemptReasonBusy,
		},
		{
			name:       "service unreachable",
			handler:    func(t *testing.T) http.HandlerFunc { return deviceMeHandler(t, 503, true, 204) },
			wantStatus: backupsvc.AttemptStatusSkipped, wantReason: backupsvc.AttemptReasonOffline,
		},
		{
			name:       "not eligible",
			handler:    func(t *testing.T) http.HandlerFunc { return deviceMeHandler(t, 200, false, 204) },
			wantStatus: backupsvc.AttemptStatusSkipped, wantReason: backupsvc.AttemptReasonNotAvailable,
		},
		{
			name:       "run failed",
			handler:    func(t *testing.T) http.HandlerFunc { return deviceMeHandler(t, 200, true, 500) },
			wantStatus: backupsvc.AttemptStatusFailed, wantReason: backupsvc.AttemptReasonServerError,
		},
		{
			name:    "unlinked",
			handler: func(t *testing.T) http.HandlerFunc { return deviceMeHandler(t, 401, true, 204) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newScheduledAttemptEnv(t, tt.handler(t))
			if tt.busy {
				lease, err := env.st.BackupCoordinator().Begin(
					t.Context(), backupsvc.OperationLocalCreate, backupsvc.OperationWrite)
				require.NoError(t, err)
				defer lease.Release()
			}

			runScheduledRemoteBackup(t.Context(), env.cfg, env.platform, env.db, env.st, syncutil.NewPauser())

			report := env.pendingAttempt(t)
			if tt.wantStatus == "" {
				assert.Nil(t, report)
				return
			}
			require.NotNil(t, report)
			assert.Equal(t, tt.wantStatus, report["status"])
			assert.Equal(t, tt.wantReason, report["reason"])
			at, err := time.Parse(time.RFC3339, report["at"].(string))
			require.NoError(t, err)
			assert.WithinDuration(t, time.Now(), at, time.Minute)
		})
	}
}

// TestRemoteHeartbeatSendsPendingAttemptPromptly pins that a failed or
// skipped scheduled backup reaches the service on the next scheduler pass
// instead of waiting out the daily heartbeat interval, and only once.
func TestRemoteHeartbeatSendsPendingAttemptPromptly(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	heartbeats := make(chan map[string]any, 8)
	env := newScheduledAttemptEnv(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			heartbeats <- body
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "device-1", "name": "test", "backup_active": false,
			})
		default:
			http.NotFound(w, r)
		}
	})
	env.cfg.SetBackupRemoteEnabled(false)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		remoteBackupSchedulerLoop(
			ctx, env.cfg, env.platform, env.db, env.st, nil, syncutil.NewPauser(), make(chan struct{}),
			autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
			func(time.Duration) *time.Ticker { return time.NewTicker(5 * time.Millisecond) },
		)
		close(done)
	}()
	waitForHeartbeat := func() map[string]any {
		t.Helper()
		select {
		case body := <-heartbeats:
			return body
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for heartbeat")
			return nil
		}
	}

	startup := waitForHeartbeat()
	assert.NotContains(t, startup, "last_backup_attempt")

	backupsvc.NewManager(env.cfg, env.platform, env.db).
		RecordScheduledAttempt(backupsvc.AttemptStatusFailed, backupsvc.AttemptReasonQuotaExceeded, time.Now())
	reported := waitForHeartbeat()
	attempt, ok := reported["last_backup_attempt"].(map[string]any)
	require.True(t, ok, "the next pass carries the report")
	assert.Equal(t, backupsvc.AttemptReasonQuotaExceeded, attempt["reason"])

	require.Never(t, func() bool { return len(heartbeats) > 0 }, 200*time.Millisecond, 10*time.Millisecond,
		"an accepted report is not re-sent")
	assert.Nil(t, env.pendingAttempt(t))

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("backup scheduler did not stop after cancellation")
	}
}

// blockingPlaySyncEnv is a play-sync setup whose passes block in the user
// database until release is closed, so a test can act while one is in
// flight.
type blockingPlaySyncEnv struct {
	cfg        *config.Instance
	pl         *mocks.MockPlatform
	db         *database.Database
	st         *stateservice.State
	userDB     *testhelpers.MockUserDBI
	passes     chan struct{}
	release    chan struct{}
	watermarks *atomic.Int32
}

func newBlockingPlaySyncEnv(t *testing.T, passes int) *blockingPlaySyncEnv {
	t.Helper()
	rootDir := t.TempDir()
	env := &blockingPlaySyncEnv{
		passes:     make(chan struct{}, passes),
		release:    make(chan struct{}),
		watermarks: &atomic.Int32{},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/device/heartbeat":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "device-1", "name": "test", "backup_active": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/device/play-sessions/watermark":
			env.watermarks.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"watermark": nil})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	cfg, err := config.NewConfig(rootDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.SetOnlineBaseURL(server.URL))
	cfg.SetBackupRemoteEnabled(false)
	cfg.SetPlaytimeSync(true)
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	env.pl = mocks.NewMockPlatform()
	env.pl.On("ID").Return("test-platform").Maybe()
	env.pl.On("Settings").Return(platforms.Settings{DataDir: rootDir, ConfigDir: rootDir}).Maybe()
	env.st, _ = stateservice.NewState(env.pl, "test-boot")
	t.Cleanup(env.st.StopService)

	env.userDB = testhelpers.NewMockUserDBI()
	env.userDB.On("ResetMediaHistorySyncAfter", (*time.Time)(nil)).Return(nil).Times(passes)
	env.userDB.On("GetMediaHistorySyncBatch", time.Time{}, int64(0), mock.Anything).
		Run(func(mock.Arguments) {
			env.passes <- struct{}{}
			<-env.release
		}).
		Return([]database.MediaHistoryEntry{}, nil).Times(passes)
	env.db = &database.Database{UserDB: env.userDB}
	env.cfg = cfg
	return env
}

func (e *blockingPlaySyncEnv) waitForPass(t *testing.T) {
	t.Helper()
	select {
	case <-e.passes:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a play sync pass")
	}
}

func TestDrainPlaySyncRequest(t *testing.T) {
	t.Parallel()
	requests := make(chan struct{}, 1)
	assert.False(t, drainPlaySyncRequest(requests))
	requests <- struct{}{}
	assert.True(t, drainPlaySyncRequest(requests))
	assert.False(t, drainPlaySyncRequest(requests))
}

func TestPlaySyncRunnerKeepsRequestFromDuringAPass(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	env := newBlockingPlaySyncEnv(t, 2)
	runner := newPlaySyncRunner(env.cfg, env.pl, env.db, env.st)
	ctx := context.Background()

	firstDone := make(chan struct{})
	go func() {
		runner.run(ctx, false)
		close(firstDone)
	}()
	env.waitForPass(t)
	secondDone := make(chan struct{})
	go func() {
		// A session ends while the first pass is still running.
		runner.run(ctx, true)
		close(secondDone)
	}()
	require.Eventually(t, func() bool {
		runner.mu.Lock()
		defer runner.mu.Unlock()
		return runner.requested == 1
	}, 5*time.Second, 5*time.Millisecond)
	close(env.release)

	env.waitForPass(t)
	<-firstDone
	<-secondDone
	assert.Equal(t, int32(2), env.watermarks.Load(), "the request must get its own pass")
	runner.run(ctx, false)
	assert.Equal(t, int32(2), env.watermarks.Load(), "a served request must not run again")
	env.userDB.AssertExpectations(t)
}

func TestRemoteBackupScheduler_BackupRunWaitsForPlaySync(t *testing.T) {
	// No t.Parallel(): the auth config is global.
	env := newBlockingPlaySyncEnv(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		remoteBackupSchedulerLoop(
			ctx, env.cfg, env.pl, env.db, env.st, nil, syncutil.NewPauser(), make(chan struct{}, 1),
			autoBackupTiming{settle: time.Hour, retry: time.Hour}, make(chan struct{}),
			func(time.Duration) *time.Ticker { return time.NewTicker(time.Hour) },
		)
		close(done)
	}()
	// The startup pass is in flight and holds the play-sync gate.
	env.waitForPass(t)

	hookDone := make(chan struct{})
	go func() {
		env.st.BackupCoordinator().BeforeRemoteBackup(ctx)
		close(hookDone)
	}()
	require.Never(t, func() bool {
		select {
		case <-hookDone:
			return true
		default:
			return false
		}
	}, 200*time.Millisecond, 10*time.Millisecond, "a backup run must not collect while history is being marked synced")
	close(env.release)
	select {
	case <-hookDone:
	case <-time.After(5 * time.Second):
		t.Fatal("backup run did not continue after play sync finished")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("backup scheduler did not stop after cancellation")
	}
	env.userDB.AssertExpectations(t)
}

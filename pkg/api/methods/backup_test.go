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

package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	testinghelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	testifymock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type backupCapableTestPlatform struct {
	*mocks.MockPlatform
}

func (*backupCapableTestPlatform) BackupDefinitions() []platforms.BackupDefinition {
	return nil
}

func newBackupTestEnv(t *testing.T) requests.RequestEnv {
	t.Helper()
	rootDir := t.TempDir()
	configDir := filepath.Join(rootDir, "config")
	dataDir := filepath.Join(rootDir, "data")
	tempDir := filepath.Join(rootDir, "tmp")
	logDir := filepath.Join(rootDir, "logs")
	require.NoError(t, os.MkdirAll(configDir, 0o750))
	require.NoError(t, os.MkdirAll(dataDir, 0o750))
	require.NoError(t, os.MkdirAll(tempDir, 0o750))
	require.NoError(t, os.MkdirAll(logDir, 0o750))
	cfg, err := config.NewConfig(configDir, config.BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "frontend.toml"), []byte("enabled=true\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, config.TUIFile), []byte("theme=\"default\"\n"), 0o600))
	userDBPath := filepath.Join(dataDir, config.UserDbFile)
	require.NoError(t, os.WriteFile(userDBPath, []byte("test user db snapshot"), 0o600))
	mockUserDB := testinghelpers.NewMockUserDBI()
	mockUserDB.On(
		"BackupForTransfer", testifymock.Anything, testifymock.AnythingOfType("string"),
	).Return(database.BackupInfo{
		Name:  "backup-20260624-150405-000000001-auto.db",
		Path:  userDBPath,
		Valid: true,
	}, func() error { return nil }, nil)
	mockUserDB.On("Backup", "restore-rollback", false).Return(database.BackupInfo{
		Name: "backup-20260624-150405-000000002-auto.db", Path: userDBPath, Valid: true,
	}, nil).Maybe()
	mockUserDB.On("GetDBPath").Return(userDBPath)
	mockUserDB.On("RestoreBackup", testifymock.AnythingOfType("string")).Return(database.RestoreInfo{
		RestoredFrom: database.BackupInfo{Name: "staged.db", Valid: true},
	}, nil)
	mockUserDB.On("ListClients").Return([]database.Client{}, nil).Maybe()
	mockUserDB.On("ReplaceAllClients", testifymock.Anything).Return(nil).Maybe()
	mockUserDB.On("GetDeviceState", testifymock.AnythingOfType("string")).Return("", false, nil).Maybe()
	mockUserDB.On("ReplaceLibrarySyncBookkeeping", testifymock.Anything).Return(nil).Maybe()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("mock-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{
		DataDir: dataDir, ConfigDir: configDir, TempDir: tempDir, LogDir: logDir,
	})
	pl := &backupCapableTestPlatform{MockPlatform: mockPlatform}
	return requests.RequestEnv{
		Context:  context.Background(),
		Config:   cfg,
		Platform: pl,
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  true,
	}
}

func TestHandleBackup_SucceedsWithoutPlatformBackupProvider(t *testing.T) {
	env := newBackupTestEnv(t)
	platformWithBackup, ok := env.Platform.(*backupCapableTestPlatform)
	require.True(t, ok)
	env.Platform = platformWithBackup.MockPlatform

	result, err := HandleBackup(env)
	require.NoError(t, err)
	info, ok := result.(backupsvc.Info)
	require.True(t, ok)
	assert.NotZero(t, info.Categories[backupsvc.CategoryZaparoo].Files)
	assert.Zero(t, info.Categories[backupsvc.CategorySettings].Files)
	assert.Zero(t, info.Categories[backupsvc.CategoryInputs].Files)
	assert.Zero(t, info.Categories[backupsvc.CategorySaves].Files)
	assert.Zero(t, info.Categories[backupsvc.CategorySavestates].Files)
}

func TestHandleBackup_Success(t *testing.T) {
	env := newBackupTestEnv(t)

	result, err := HandleBackup(env)
	require.NoError(t, err)
	info, ok := result.(backupsvc.Info)
	require.True(t, ok)
	assert.Equal(t, backupsvc.IntegrityValid, info.Integrity)
	assert.Contains(t, info.Name, "backup-")
	assert.Contains(t, info.Name, ".zip")
	assert.NotZero(t, info.Categories[backupsvc.CategoryZaparoo].Files)
}

func TestHandleBackupList_Success(t *testing.T) {
	env := newBackupTestEnv(t)
	_, err := HandleBackup(env)
	require.NoError(t, err)

	result, err := HandleBackupList(env)
	require.NoError(t, err)
	backups, ok := result.([]backupsvc.ListInfo)
	require.True(t, ok)
	require.Len(t, backups, 1)
	assert.NotEmpty(t, backups[0].Name)
	assert.NotZero(t, backups[0].Size)
}

// A fresh install has no backup directory yet; the list is still an array
// rather than a null result (#1854).
func TestHandleBackupList_NoBackupsReturnsEmptyArray(t *testing.T) {
	env := newBackupTestEnv(t)

	result, err := HandleBackupList(env)
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, `[]`, string(raw))
}

func TestHandleBackupInspect_Success(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)

	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params

	result, err := HandleBackupInspect(env)
	require.NoError(t, err)
	inspected, ok := result.(backupsvc.Info)
	require.True(t, ok)
	assert.Equal(t, backupsvc.IntegrityUnchecked, inspected.Integrity)
	assert.NotEmpty(t, inspected.Categories)
}

func TestHandleBackupDelete_Success(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)

	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params

	result, err := HandleBackupDelete(env)
	require.NoError(t, err)
	assert.Equal(t, NoContent{}, result)

	_, err = backupsvc.NewManager(env.Config, env.Platform, env.Database).
		Inspect(context.Background(), backupInfo.Name)
	require.Error(t, err)
}

func TestHandleBackupRestore_Success(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)

	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params
	deckTags := &recordingDeckTags{}
	env.Database.DeckTags = deckTags
	mediaUserData := &recordingMediaUserDataReconciler{}
	env.Database.MediaUserData = mediaUserData

	result, err := HandleBackupRestore(env)
	require.NoError(t, err)
	info, ok := result.(backupsvc.RestoreInfo)
	require.True(t, ok)
	assert.Equal(t, backupInfo.Name, info.RestoredFrom.Name)
	require.NotNil(t, info.PreRestoreBackup)
	assert.Equal(t, backupsvc.IntegrityValid, info.PreRestoreBackup.Integrity)
	assert.Equal(t, int32(1), deckTags.all.Load(), "the restored decks are re-tagged")
	assert.Equal(t, int32(1), mediaUserData.queued.Load(), "the restored flags and overrides are re-projected")
}

// recordingMediaUserDataReconciler counts the reconciles queued through it.
type recordingMediaUserDataReconciler struct {
	queued atomic.Int32
}

func (r *recordingMediaUserDataReconciler) QueueMediaUserDataReconcile() { r.queued.Add(1) }

func TestHandleBackupRestore_FailureQueuesNothing(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Params = json.RawMessage(`{"name":"missing.zip"}`)
	mediaUserData := &recordingMediaUserDataReconciler{}
	env.Database.MediaUserData = mediaUserData

	_, err := HandleBackupRestore(env)
	require.Error(t, err)
	assert.Zero(t, mediaUserData.queued.Load(), "the user database was not replaced")
}

func TestHandleBackupRestore_RejectsActiveMedia(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)
	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params
	env.State, _ = state.NewState(env.Platform, "test-boot")
	env.State.SetActiveMedia(&models.ActiveMedia{})

	_, err = HandleBackupRestore(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "while media is active")
}

func TestHandleBackupRestore_RestartsAfterResponse(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)
	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params
	env.State, _ = state.NewState(env.Platform, "test-boot")

	result, err := HandleBackupRestore(env)
	require.NoError(t, err)
	response, ok := result.(models.ResponseWithCallback)
	require.True(t, ok)
	assert.False(t, env.State.RestartRequested())
	response.AfterWrite()
	assert.True(t, env.State.RestartRequested())
}

func TestHandleBackupRestore_MissingName(t *testing.T) {
	env := newBackupTestEnv(t)
	params, err := json.Marshal(map[string]string{})
	require.NoError(t, err)
	env.Params = params

	_, err = HandleBackupRestore(env)
	require.Error(t, err)
}

func TestHandleBackupRestore_ReportsTheLibrarySyncSideApplied(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]string
		want   string
	}{
		{name: "a client that does not send it gets the account", params: map[string]string{}, want: "account"},
		{name: "account", params: map[string]string{"librarySync": "account"}, want: "account"},
		{name: "backup", params: map[string]string{"librarySync": "backup"}, want: "backup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newBackupTestEnv(t)
			created, err := HandleBackup(env)
			require.NoError(t, err)
			backupInfo, ok := created.(backupsvc.Info)
			require.True(t, ok)
			tt.params["name"] = backupInfo.Name
			params, err := json.Marshal(tt.params)
			require.NoError(t, err)
			env.Params = params

			result, err := HandleBackupRestore(env)
			require.NoError(t, err)
			info, ok := result.(backupsvc.RestoreInfo)
			require.True(t, ok)
			assert.Equal(t, tt.want, info.LibrarySync)
			encoded, err := json.Marshal(info)
			require.NoError(t, err)
			assert.Contains(t, string(encoded), `"librarySync":"`+tt.want+`"`,
				"a client learns from the response whether this Core understood its choice")
		})
	}
}

func TestHandleBackupRestore_RefusesAnUnknownLibrarySyncSide(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)
	params, err := json.Marshal(map[string]string{"name": backupInfo.Name, "librarySync": "merge"})
	require.NoError(t, err)
	env.Params = params
	mediaUserData := &recordingMediaUserDataReconciler{}
	env.Database.MediaUserData = mediaUserData

	_, err = HandleBackupRestore(env)
	require.Error(t, err)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
	assert.Zero(t, mediaUserData.queued.Load(), "nothing is restored under a choice Core did not understand")
}

func TestHandleBackupRemoteRestore_RefusesAnUnknownLibrarySyncSide(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Params = json.RawMessage(`{"id":"backup-1","librarySync":"both"}`)

	_, err := HandleBackupRemoteRestore(env)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleBackupInspect_SaysWhyThereIsNoLibraryPreview(t *testing.T) {
	env := newBackupTestEnv(t)
	created, err := HandleBackup(env)
	require.NoError(t, err)
	backupInfo, ok := created.(backupsvc.Info)
	require.True(t, ok)
	params, err := json.Marshal(map[string]string{"name": backupInfo.Name})
	require.NoError(t, err)
	env.Params = params

	result, err := HandleBackupInspect(env)
	require.NoError(t, err)
	info, ok := result.(backupsvc.Info)
	require.True(t, ok)
	require.NotNil(t, info.LibrarySync)
	assert.False(t, info.LibrarySync.Available)
	assert.Equal(t, backupsvc.PreviewReasonSyncOff, info.LibrarySync.Reason)
}

func TestHandleBackupRemoteInspect_MissingID(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Params = json.RawMessage(`{}`)

	_, err := HandleBackupRemoteInspect(env)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInvalidParams, clientErr.Category)
}

func TestHandleBackupRemoteInspect_NotLinked(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Params = json.RawMessage(`{"id":"backup-1"}`)

	_, err := HandleBackupRemoteInspect(env)
	require.Error(t, err, "a device with no account has no remote backup to inspect")

	env.Params = json.RawMessage(`{`)
	_, err = HandleBackupRemoteInspect(env)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
}

func TestHandleBackupStatus_AllowsNonLocal(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false
	env.Database = nil

	result, err := HandleBackupStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.BackupStatusResponse)
	require.True(t, ok)
	assert.True(t, status.Local.Enabled)
	assert.Equal(t, config.DefaultBackupRemoteSchedule, status.Remote.Schedule)
}

func TestHandleOnlineStatus_UnlinkedShape(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false
	env.Database = nil

	result, err := HandleOnlineStatus(env)
	require.NoError(t, err)
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, `{"linked":false,"features":[],"featuresCheckedAt":null}`, string(encoded))
}

func TestHandleOnlineStatus_NonLocalDoesNotContactServer(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false
	var requestsSeen atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestsSeen.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	require.NoError(t, env.Config.SetOnlineBaseURL(server.URL))
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	result, err := HandleOnlineStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.OnlineStatusResponse)
	require.True(t, ok)
	assert.True(t, status.Linked)
	assert.Empty(t, status.Features)
	assert.Nil(t, status.FeaturesCheckedAt)
	assert.Never(t, func() bool { return requestsSeen.Load() > 0 },
		200*time.Millisecond, 20*time.Millisecond, "a non-local status read must not reach the server")
}

func TestHandleOnlineStatus_LocalRefreshesStaleFeatures(t *testing.T) {
	env := newBackupTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/device/me", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, writeErr := w.Write([]byte(
			`{"id":"dev-1","name":"Living Room","backup_active":false,"features":["custom_branding"]}`,
		))
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	require.NoError(t, env.Config.SetOnlineBaseURL(server.URL))
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	_, err := HandleOnlineStatus(env)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		result, statusErr := HandleOnlineStatus(env)
		if statusErr != nil {
			return false
		}
		status, ok := result.(models.OnlineStatusResponse)
		return ok && status.FeaturesCheckedAt != nil
	}, 5*time.Second, 20*time.Millisecond, "a local request refreshes stale state in the background")

	result, err := HandleOnlineStatus(env)
	require.NoError(t, err)
	status, ok := result.(models.OnlineStatusResponse)
	require.True(t, ok)
	assert.True(t, status.Linked)
	assert.Equal(t, []string{"custom_branding"}, status.Features)
}

func TestHandleBackupRemoteList_MapsOpaqueIDsAndSources(t *testing.T) {
	env := newBackupTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/v1/device/backups", r.URL.Path)
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, writeErr := w.Write([]byte(`{
			"items":[{
				"id":"save/a%b ?\u96ea",
				"backup_type":"manual",
				"schema_version":1,
				"created_at":"2026-07-10T12:00:00Z",
				"source_device":{"id":"dev-2","name":"Bedroom","linked":true,"current":false}
			}],
			"storage_used_bytes":42,
			"storage_quota_bytes":100
		}`))
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	require.NoError(t, env.Config.SetOnlineBaseURL(server.URL))
	config.SetAuthCfgForTesting(map[string]config.CredentialEntry{
		config.RemoteAuthLookupURL(server.URL): {Bearer: "test-token"},
	})
	t.Cleanup(config.ClearAuthCfgForTesting)

	result, err := HandleBackupRemoteList(env)
	require.NoError(t, err)
	list, ok := result.(backupsvc.RemoteListInfo)
	require.True(t, ok)
	require.Len(t, list.Items, 1)
	assert.Equal(t, "save/a%b ?\u96ea", list.Items[0].ID)
	require.NotNil(t, list.Items[0].SourceDevice)
	assert.Equal(t, "dev-2", list.Items[0].SourceDevice.ID)
	assert.Equal(t, int64(42), list.StorageUsedBytes)
}

func TestHandleBackupRemoteRestore_RequiresID(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Params = json.RawMessage(`{}`)

	_, err := HandleBackupRemoteRestore(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id is required")
}

func TestBackupMethodErrorMapsExpectedConditions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err      error
		contains string
		category string
		reason   string
	}{
		{err: backupsvc.ErrRestoreMediaActive, contains: "while media is active", category: models.ErrorCategoryBusy},
		{
			err:      backupsvc.ErrRestoreLaunchInProgress,
			contains: "media is launching or restart is pending",
			category: models.ErrorCategoryBusy,
		},
		{
			// Both arrive wrapped the way Manager.beginRestoreGate wraps them,
			// and each has to survive as its own message.
			err:      fmt.Errorf("%w: %w", backupsvc.ErrRestoreLaunchInProgress, state.ErrRestoreRestartRequired),
			contains: "until Zaparoo restarts to finish the previous restore",
			category: models.ErrorCategoryUnavailable,
			reason:   models.ErrorReasonRestartRequired,
		},
		{
			err:      fmt.Errorf("%w: %w", backupsvc.ErrRestoreLaunchInProgress, state.ErrRestoreGateBusy),
			contains: "busy with another request or a media launch",
			category: models.ErrorCategoryBusy,
		},
		{
			err:      &backupsvc.BusyError{Kind: backupsvc.OperationRemoteUpload},
			contains: "busy with remote-upload",
			category: models.ErrorCategoryBusy,
		},
		{
			err:      fmt.Errorf("%w: zzz-probe", backupsvc.ErrInvalidBackupName),
			contains: "invalid backup name: zzz-probe",
			category: models.ErrorCategoryInvalidParams,
		},
		{
			err:      fmt.Errorf("%w: zaparoo-backup.zip", backupsvc.ErrBackupNotFound),
			contains: "backup not found",
			category: models.ErrorCategoryNotFound,
		},
		{
			err:      fmt.Errorf("%w: schema 9 > supported 4", backupsvc.ErrRemoteNewerSchema),
			contains: "backup requires a newer Core version",
			category: models.ErrorCategoryUnsupported,
		},
		{
			err:      backupsvc.ErrRemoteNotAvailable,
			contains: "not available for this account",
			category: models.ErrorCategoryUnavailable,
		},
		{err: backupsvc.ErrRemoteUnlinked, contains: "unlinked", category: models.ErrorCategoryUnavailable},
		{err: backupsvc.ErrRemoteQuotaExceeded, contains: "quota exceeded", category: models.ErrorCategoryTooLarge},
		{err: backupsvc.ErrRemoteRateLimited, contains: "rate limited", category: models.ErrorCategoryBusy},
	}
	for _, tt := range tests {
		t.Run(tt.contains, func(t *testing.T) {
			t.Parallel()
			err := backupMethodError("test action", tt.err)
			assert.Contains(t, err.Error(), tt.contains)
			var catErr *models.CategorizedError
			if errors.As(err, &catErr) {
				assert.Equal(t, tt.category, catErr.Category)
				assert.Equal(t, tt.reason, catErr.Reason)
				return
			}
			var clientErr *models.ClientError
			require.ErrorAs(t, err, &clientErr)
			assert.Equal(t, tt.category, clientErr.Category)
			assert.Empty(t, tt.reason)
		})
	}
}

func TestHandleBackup_RejectsNonLocal(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false

	_, err := HandleBackup(env)
	require.Error(t, err)
}

func TestHandleBackupList_RejectsNonLocal(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false

	_, err := HandleBackupList(env)
	require.Error(t, err)
}

func TestHandleBackupRestore_RejectsNonLocal(t *testing.T) {
	env := newBackupTestEnv(t)
	env.IsLocal = false
	params, err := json.Marshal(map[string]string{"name": "backup-a-manual.zip"})
	require.NoError(t, err)
	env.Params = params

	_, err = HandleBackupRestore(env)
	require.Error(t, err)
}

func TestHandleBackup_RejectsUnavailableDatabase(t *testing.T) {
	env := newBackupTestEnv(t)
	env.Database = &database.Database{UserDB: nil}

	_, err := HandleBackup(env)
	require.Error(t, err)
}

func TestBackupHandlersRejectBadParamsAsInvalidParams(t *testing.T) {
	handlers := map[string]func(requests.RequestEnv) (any, error){
		"inspect":        HandleBackupInspect,
		"delete":         HandleBackupDelete,
		"restore":        HandleBackupRestore,
		"remote restore": HandleBackupRemoteRestore,
	}
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			env := newBackupTestEnv(t)
			env.Params = json.RawMessage(`not json`)
			_, err := handler(env)
			assertClientErrCategory(t, err, models.ErrorCategoryInvalidParams)

			// A missing name or id.
			env.Params = json.RawMessage(`{}`)
			_, err = handler(env)
			assertClientErrCategory(t, err, models.ErrorCategoryInvalidParams)
		})
	}
}

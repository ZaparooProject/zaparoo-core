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
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	backupsvc "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
)

func requireBackupAccess(env *requests.RequestEnv) error {
	if env.Database == nil || env.Database.UserDB == nil {
		return errors.New("database is not available")
	}
	if !isLocalOrAdmin(env) {
		return models.ClientErrf(models.ErrorCategoryForbidden, "backup actions require a local or admin client")
	}
	if env.Config == nil || env.Platform == nil {
		return errors.New("backup runtime is not available")
	}
	return nil
}

func requireBackupRuntime(env *requests.RequestEnv) error {
	if env.Config == nil || env.Platform == nil {
		return errors.New("backup runtime is not available")
	}
	return nil
}

func backupMethodError(action string, err error) error {
	if errors.Is(err, backupsvc.ErrRestoreMediaActive) {
		return models.ClientErrf(models.ErrorCategoryBusy, "cannot restore backup while media is active")
	}
	// These two arrive wrapped in ErrRestoreLaunchInProgress and used to share
	// one message, which told a user their media was launching when in fact
	// the previous restore was waiting on a restart, or something unrelated
	// was mid-request. Report the condition that actually fired.
	if errors.Is(err, state.ErrRestoreRestartRequired) {
		return models.CategorizedDetailErr(
			models.ErrorCategoryUnavailable,
			"cannot restore backup until Zaparoo restarts to finish the previous restore",
			models.ErrorReasonRestartRequired, nil, err,
		)
	}
	if errors.Is(err, state.ErrRestoreGateBusy) {
		return models.ClientErrf(
			models.ErrorCategoryBusy,
			"cannot restore backup while Zaparoo is busy with another request or a media launch",
		)
	}
	if errors.Is(err, backupsvc.ErrRestoreLaunchInProgress) {
		return models.ClientErrf(
			models.ErrorCategoryBusy, "cannot restore backup while media is launching or restart is pending",
		)
	}
	var busy *backupsvc.BusyError
	if errors.As(err, &busy) {
		return models.ClientErrf(models.ErrorCategoryBusy, "backup is busy with %s", busy.Kind)
	}
	// A name the client sent that is malformed, or names a backup that has
	// since been deleted, is the client's request, not a backup failure.
	if errors.Is(err, backupsvc.ErrInvalidBackupName) {
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "failed to %s: %w", action, err)
	}
	if errors.Is(err, backupsvc.ErrBackupNotFound) {
		return models.ClientErrf(models.ErrorCategoryNotFound, "failed to %s: %w", action, err)
	}
	// The account, the server or the backup refused: nothing failed in Core.
	if category := remoteBackupCategory(err); category != "" {
		return models.ClientErrf(category, "failed to %s: %w", action, err)
	}
	return fmt.Errorf("failed to %s: %w", action, err)
}

func remoteBackupCategory(err error) string {
	switch {
	case errors.Is(err, backupsvc.ErrRemoteNewerSchema):
		return models.ErrorCategoryUnsupported
	case errors.Is(err, backupsvc.ErrRemoteNotAvailable), errors.Is(err, backupsvc.ErrRemoteUnlinked):
		return models.ErrorCategoryUnavailable
	case errors.Is(err, backupsvc.ErrRemoteQuotaExceeded):
		return models.ErrorCategoryTooLarge
	case errors.Is(err, backupsvc.ErrRemoteRateLimited):
		return models.ErrorCategoryBusy
	default:
		return ""
	}
}

func backupRestoreResponse(env *requests.RequestEnv, result any) any {
	if env.State == nil {
		return result
	}
	return models.ResponseWithCallback{
		Result: result,
		AfterWrite: func() {
			env.State.RestartService()
		},
	}
}

func newBackupManager(env *requests.RequestEnv) *backupsvc.Manager {
	mgr := backupsvc.NewManager(env.Config, env.Platform, env.Database)
	if env.State != nil {
		mgr.WithCoordinator(env.State.BackupCoordinator()).
			WithInbox(env.State.Inbox()).
			WithActiveMedia(env.State.ActiveMedia).
			WithRestoreGate(env.State.BeginRestoreGate)
	}
	mgr.WithPauser(env.BackupPauser)
	return mgr
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackup(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	// Reconcile with current primary-media state before starting, clearing
	// stale pause state left by non-primary media events (same as indexing).
	if env.State != nil {
		syncMediaWorkPauserWithActiveMedia(env.Config, env.State.ActiveMedia(), env.BackupPauser)
	}
	backup, err := newBackupManager(&env).Create(env.Context)
	if err != nil {
		return nil, backupMethodError("create backup", err)
	}
	return backup, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupList(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	backups, err := newBackupManager(&env).List()
	if err != nil {
		return nil, fmt.Errorf("failed to list backups: %w", err)
	}
	return backups, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupInspect(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	var params models.BackupNameParams
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if params.Name == "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: name is required")
	}
	mgr := newBackupManager(&env)
	backup, err := mgr.Inspect(env.Context, params.Name)
	if err != nil {
		return nil, backupMethodError("inspect backup", err)
	}
	mgr.PreviewLibrarySync(env.Context, &backup)
	return backup, nil
}

// HandleBackupRemoteInspect returns one remote backup with how much the
// account's library has changed since it was taken, so a client can show what
// restoring it would have to settle before asking which side should win.
//
//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupRemoteInspect(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	var params models.BackupRemoteInspectParams
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if params.ID == "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: id is required")
	}
	backup, err := newBackupManager(&env).InspectRemote(env.Context, params.ID)
	if err != nil {
		return nil, backupMethodError("inspect remote backup", err)
	}
	return backup, nil
}

// libraryRestoreMode reads the side a restore settles account-owned library
// data in favor of. A value this Core does not know is refused rather than
// read as the default: a client asking for something else must not be told
// its restore went the way it wanted.
func libraryRestoreMode(raw string) (string, error) {
	if raw == "" {
		return database.LibraryRestoreModeAccount, nil
	}
	if !database.ValidLibraryRestoreMode(raw) {
		return "", models.ClientErrf(models.ErrorCategoryInvalidParams,
			"invalid params: librarySync must be %q or %q",
			database.LibraryRestoreModeAccount, database.LibraryRestoreModeBackup)
	}
	return raw, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupDelete(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	var params models.BackupNameParams
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if params.Name == "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: name is required")
	}
	if err := newBackupManager(&env).Delete(env.Context, params.Name); err != nil {
		return nil, backupMethodError("delete backup", err)
	}
	return NoContent{}, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupStatus(env requests.RequestEnv) (any, error) {
	if err := requireBackupRuntime(&env); err != nil {
		return nil, err
	}
	mgr := newBackupManager(&env)
	if isLocalOrAdmin(&env) {
		// Refresh in the background: a stale availability check is a network
		// round trip and must not block the status response.
		mgr.RefreshRemoteAvailabilityIfStaleAsync()
	}
	return mgr.Status(), nil
}

// HandleOnlineStatus returns the online account link state and the account
// features the Online service last reported. It answers from stored state;
// like settings.backup.status, local and admin requests may start a
// background refresh when the last check is stale.
//
//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleOnlineStatus(env requests.RequestEnv) (any, error) {
	if err := requireBackupRuntime(&env); err != nil {
		return nil, err
	}
	mgr := newBackupManager(&env)
	if isLocalOrAdmin(&env) {
		mgr.RefreshRemoteAvailabilityIfStaleAsync()
	}
	return mgr.OnlineStatus(), nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupRestore(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	var params models.BackupRestoreParams
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if params.Name == "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: name is required")
	}
	mode, err := libraryRestoreMode(params.LibrarySync)
	if err != nil {
		return nil, err
	}
	restore, err := newBackupManager(&env).WithLibraryRestoreMode(mode).Restore(env.Context, params.Name)
	if err != nil {
		return nil, backupMethodError("restore backup", err)
	}
	// The restored decks and media user data may differ from what the media
	// database holds. Both requests are kept in the restored user database,
	// so the restart below still runs them.
	env.Database.QueueAllDeckTags()
	env.Database.QueueMediaUserDataReconcile()
	return backupRestoreResponse(&env, restore), nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupRemoteRun(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	// Reconcile with current primary-media state before starting, clearing
	// stale pause state left by non-primary media events (same as indexing).
	if env.State != nil {
		syncMediaWorkPauserWithActiveMedia(env.Config, env.State.ActiveMedia(), env.BackupPauser)
		// Sync play history first, as a scheduled run does, so the history
		// it marks as synced is already in this snapshot.
		env.State.BackupCoordinator().BeforeRemoteBackup(env.Context)
	}
	mgr := newBackupManager(&env)
	backup, err := mgr.RunRemote(env.Context, backupsvc.RemoteBackupTypeManual)
	if err != nil {
		return nil, backupMethodError("run remote backup", err)
	}
	return backup, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupRemoteList(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	backups, err := newBackupManager(&env).ListRemote(env.Context)
	if err != nil {
		return nil, backupMethodError("list remote backups", err)
	}
	return backups, nil
}

//nolint:gocritic // API dispatch requires RequestEnv by value.
func HandleBackupRemoteRestore(env requests.RequestEnv) (any, error) {
	if err := requireBackupAccess(&env); err != nil {
		return nil, err
	}
	var params models.BackupRemoteRestoreParams
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if params.ID == "" {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: id is required")
	}
	mode, err := libraryRestoreMode(params.LibrarySync)
	if err != nil {
		return nil, err
	}
	restore, err := newBackupManager(&env).WithLibraryRestoreMode(mode).RestoreRemote(env.Context, params.ID)
	if err != nil {
		return nil, backupMethodError("restore remote backup", err)
	}
	env.Database.QueueAllDeckTags()
	env.Database.QueueMediaUserDataReconcile()
	return backupRestoreResponse(&env, restore), nil
}

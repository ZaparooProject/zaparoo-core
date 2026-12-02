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

package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

// installStagedBundle swaps a staged app bundle in for the running one. The
// staged bundle already sits at the candidate path, signature checked, so
// there is nothing to copy. The installed bundle is renamed to the backup path
// rather than copied, and that renamed bundle is the rollback target. Callers
// hold markerMu and have checked there is no unresolved marker.
func installStagedBundle(
	ctx context.Context, opts *installOptions, dir string, payloadOps payloadInstallOps,
) (retErr error) {
	staged := opts.Staged
	backupPath := installSidecarPath(opts.TargetPath, installBackupSuffix)
	candidatePath := installSidecarPath(opts.TargetPath, installCandidateSuffix)
	discard := func(reason string) {
		if err := removeTree(candidatePath); err != nil {
			log.Warn().Err(err).Str("path", candidatePath).Msg("could not remove the staged app bundle")
		}
		if err := removeStagingDir(ctx, staged.Dir); err != nil {
			log.Warn().Err(err).Str("dir", staged.Dir).Msg(reason)
		}
	}

	switch {
	case staged.BundlePath != candidatePath:
		discard("could not remove staging for a bundle staged in the wrong place")
		return fmt.Errorf("the staged app bundle is at %q, not the install candidate path %q",
			staged.BundlePath, candidatePath)
	case len(staged.payloadFiles) > 0:
		discard("could not remove staging for a bundle staged with payload files")
		return errors.New("an app bundle update cannot carry payload files")
	case opts.BundleExecutable != bundleExecutableIn(opts.TargetPath):
		discard("could not remove staging for a bundle with a mismatched executable")
		return fmt.Errorf("the bundle executable %q is not inside %q", opts.BundleExecutable, opts.TargetPath)
	}
	info, statErr := os.Lstat(candidatePath)
	if statErr != nil || !info.IsDir() {
		discard("could not remove staging for a missing staged bundle")
		if statErr == nil {
			statErr = errors.New("not a directory")
		}
		return fmt.Errorf("checking the staged app bundle: %w", statErr)
	}

	if err := removeOrphanedBundleBackup(opts.TargetPath, backupPath); err != nil {
		discard("could not remove staging after finding an unresolved bundle backup")
		return err
	}
	// Bundles moved aside by a previous swap or rollback are only safe to
	// delete once nothing runs from them, which is now.
	opts.binary.sweep(opts.TargetPath)

	if opts.PreQuiesce != nil {
		if err := opts.PreQuiesce(ctx); err != nil {
			discard("could not remove staging after the update was called off")
			return err
		}
	}

	opts.progress.stage(ProgressInstalling)
	snapshot, resumeUserDB, err := opts.UserDB.BackupForUpdate(staged.Version)
	if err != nil {
		discard("could not remove staging after the update snapshot failed")
		return fmt.Errorf("snapshotting the user database before update: %w", err)
	}
	resumeOnFailure := true
	defer func() {
		if resumeOnFailure && resumeUserDB != nil {
			if resumeErr := resumeUserDB(); resumeErr != nil {
				retErr = errors.Join(retErr,
					fmt.Errorf("reopening user database after failed update install: %w", resumeErr))
			}
		}
	}()

	m := &pendingMarker{
		InstalledAt:        time.Now().UTC(),
		State:              markerInstalling,
		Trigger:            opts.Trigger,
		TargetPath:         opts.TargetPath,
		BundleExecutable:   opts.BundleExecutable,
		BackupPath:         backupPath,
		StagingDir:         staged.Dir,
		PreviousVersion:    opts.PreviousVersion,
		TargetVersion:      staged.Version,
		PlatformID:         opts.PlatformID,
		UserDBSnapshotPath: snapshot.Path,
		ManifestGeneration: opts.ManifestGeneration,
	}
	if err := payloadOps.saveMarker(dir, m); err != nil {
		removeInstallArtifacts(ctx, m, candidatePath, opts.binary, payloadOps)
		return fmt.Errorf("recording the start of the update install: %w", err)
	}

	// The installed bundle moves to the backup name, which is both what keeps
	// it for rollback and what frees its name for the new one. Until the next
	// rename lands the bundle path is empty, and the marker saved above tells
	// the next boot to move the backup back.
	if err := opts.binary.replace(opts.TargetPath, backupPath); err != nil {
		return abortInstallAfterErrorWithOps(ctx, opts.DataDir, m, candidatePath, opts.binary, payloadOps,
			fmt.Errorf("moving the installed app bundle aside: %w", err))
	}
	if err := payloadOps.syncDirectory(filepath.Dir(opts.TargetPath)); err != nil {
		return abortInstallAfterErrorWithOps(ctx, opts.DataDir, m, candidatePath, opts.binary, payloadOps,
			fmt.Errorf("flushing the moved app bundle: %w", err))
	}
	if err := opts.binary.replace(candidatePath, opts.TargetPath); err != nil {
		return abortInstallAfterErrorWithOps(ctx, opts.DataDir, m, candidatePath, opts.binary, payloadOps,
			fmt.Errorf("installing the staged app bundle: %w", err))
	}
	m.BinaryReplaced = true
	if err := payloadOps.syncDirectory(filepath.Dir(opts.TargetPath)); err != nil {
		return abortInstallAfterErrorWithOps(ctx, opts.DataDir, m, candidatePath, opts.binary, payloadOps,
			fmt.Errorf("flushing the installed app bundle: %w", err))
	}

	m.State = markerInstalled
	if err := payloadOps.saveMarker(dir, m); err != nil {
		return abortInstallAfterErrorWithOps(ctx, opts.DataDir, m, candidatePath, opts.binary, payloadOps,
			fmt.Errorf("recording the completed update install: %w", err))
	}

	resumeOnFailure = false
	log.Info().
		Str("from", opts.PreviousVersion).
		Str("to", staged.Version).
		Str("target", opts.TargetPath).
		Msg("installed app bundle update and armed startup watchdog")
	return nil
}

// removeOrphanedBundleBackup clears a backup bundle no marker accounts for.
// It is only deleted while an installed bundle exists; with the install path
// empty the backup is the only copy of the app left.
func removeOrphanedBundleBackup(targetPath, backupPath string) error {
	if _, err := os.Lstat(backupPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("checking for an unresolved app bundle backup: %w", err)
	}
	if _, err := os.Stat(bundleExecutableIn(targetPath)); err != nil {
		return fmt.Errorf("an orphaned app bundle backup exists but the installed bundle is unavailable: %w", err)
	}
	if err := removeTree(backupPath); err != nil {
		return fmt.Errorf("removing an orphaned app bundle backup: %w", err)
	}
	if err := syncDir(filepath.Dir(targetPath)); err != nil {
		return fmt.Errorf("flushing removal of an orphaned app bundle backup: %w", err)
	}
	return nil
}

// restoreBundleAfterFailedInstall moves the original bundle back from its
// backup name. The backup only exists once the installed bundle was moved
// there, so whenever it exists it is the bundle to run, whatever has taken
// the install path since.
func restoreBundleAfterFailedInstall(m *pendingMarker, binary installBinaryOps) error {
	_, backupErr := os.Lstat(m.BackupPath)
	switch {
	case backupErr == nil:
		if err := binary.replace(m.BackupPath, m.TargetPath); err != nil {
			return fmt.Errorf("restoring the app bundle after a failed install: %w", err)
		}
		if err := syncDir(filepath.Dir(m.TargetPath)); err != nil {
			return fmt.Errorf("flushing the restored app bundle: %w", err)
		}
		return nil
	case !errors.Is(backupErr, os.ErrNotExist):
		return fmt.Errorf("checking the app bundle backup after a failed install: %w", backupErr)
	}
	if _, err := os.Lstat(m.TargetPath); err != nil {
		return fmt.Errorf("failed install has neither the app bundle nor its backup: %w", err)
	}
	return nil
}

// unusedBundleBackupRemover deletes a backup bundle only while the install
// path still holds one. A backup is the moved original, not a copy, so with
// the install path empty deleting it would leave no app at all.
func unusedBundleBackupRemover(targetPath string) func(string) error {
	return func(backupPath string) error {
		if _, err := os.Lstat(targetPath); err != nil {
			return fmt.Errorf("keeping app bundle backup %q while %q is unavailable: %w",
				backupPath, targetPath, err)
		}
		return removeTree(backupPath)
	}
}

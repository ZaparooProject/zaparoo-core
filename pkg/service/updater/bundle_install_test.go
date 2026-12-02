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
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bundleInstallFixture is an installed app bundle with a verified one staged
// beside it, laid out the way Apply leaves them for the install stage.
type bundleInstallFixture struct {
	backupper    *installTestBackupper
	dataDir      string
	dbPath       string
	target       string
	backup       string
	candidate    string
	snapshotPath string
	stagingDir   string
}

func writeTestBundle(t *testing.T, bundle, exe string) {
	t.Helper()
	path := bundleExecutableIn(bundle)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	//nolint:gosec // executable stand-in owned by this test
	require.NoError(t, os.WriteFile(path, []byte(exe), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(exe), 0o600))
}

func bundleExe(t *testing.T, bundle string) string {
	t.Helper()
	return readFileString(t, bundleExecutableIn(bundle))
}

func newBundleInstallFixture(t *testing.T) *bundleInstallFixture {
	t.Helper()

	dataDir := t.TempDir()
	target := filepath.Join(t.TempDir(), testBundleName)
	f := &bundleInstallFixture{
		dataDir:      dataDir,
		dbPath:       filepath.Join(dataDir, config.UserDbFile),
		target:       target,
		backup:       installSidecarPath(target, installBackupSuffix),
		candidate:    installSidecarPath(target, installCandidateSuffix),
		snapshotPath: filepath.Join(dataDir, "backups", "backup-20260818-043000-000000001-update.db"),
		stagingDir:   filepath.Join(stagingRootFor(dataDir), testStageVersion),
	}
	writeTestBundle(t, f.target, "old app")
	writeTestBundle(t, f.candidate, "new app")
	require.NoError(t, os.MkdirAll(f.stagingDir, stateDirPerm))
	writeTestDB(t, f.dbPath, "after the update")
	writeTestDB(t, f.snapshotPath, "before the update")
	f.backupper = &installTestBackupper{snapshot: database.BackupInfo{Path: f.snapshotPath}}
	return f
}

func (f *bundleInstallFixture) options() *installOptions {
	return &installOptions{
		Staged: &StagedUpdate{
			Dir:        f.stagingDir,
			BinaryPath: bundleExecutableIn(f.candidate),
			BundlePath: f.candidate,
			Version:    testStageVersion,
		},
		UserDB:           f.backupper,
		TargetPath:       f.target,
		BundleExecutable: bundleExecutableIn(f.target),
		DataDir:          f.dataDir,
		PreviousVersion:  testCurrentVersion,
		PlatformID:       "mac",
		Trigger:          triggerManual,
	}
}

// marker is the marker a completed bundle install leaves, with the fixture
// rearranged to match: the new bundle installed and the old one at the backup.
func (f *bundleInstallFixture) installedMarker(t *testing.T, state markerState) *pendingMarker {
	t.Helper()
	require.NoError(t, os.RemoveAll(f.target))
	require.NoError(t, os.Rename(f.candidate, f.target))
	writeTestBundle(t, f.backup, "old app")
	return &pendingMarker{
		State:              state,
		Trigger:            triggerManual,
		TargetPath:         f.target,
		BundleExecutable:   bundleExecutableIn(f.target),
		BackupPath:         f.backup,
		StagingDir:         f.stagingDir,
		PreviousVersion:    testPrevVersion,
		TargetVersion:      testTargetVersion,
		PlatformID:         "mac",
		UserDBSnapshotPath: f.snapshotPath,
		BinaryReplaced:     true,
	}
}

// assertInstallUndone checks a failed install left the old bundle installed
// and nothing of the update behind.
func (f *bundleInstallFixture) assertInstallUndone(t *testing.T) {
	t.Helper()
	assert.Equal(t, "old app", bundleExe(t, f.target))
	assert.NoDirExists(t, f.backup)
	assert.NoDirExists(t, f.candidate)
	assert.NoFileExists(t, f.snapshotPath)
	assert.NoDirExists(t, f.stagingDir)
	assert.NoFileExists(t, markerPath(stateDirFor(f.dataDir)))
	assertNoSupersededBundles(t, f.target)
}

func assertNoSupersededBundles(t *testing.T, target string) {
	t.Helper()
	for slot := range supersededSlots {
		assert.NoDirExists(t, supersededPathFor(target, slot))
	}
}

func TestInstallStagedBundle_SwapsTheBundleAndArmsTheWatchdog(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	opts := f.options()
	opts.ManifestGeneration = 77

	require.NoError(t, installStaged(t.Context(), opts))

	assert.Equal(t, "new app", bundleExe(t, f.target))
	assert.Equal(t, "old app", bundleExe(t, f.backup), "the old bundle is kept whole for rollback")
	assert.NoDirExists(t, f.candidate)
	assert.FileExists(t, f.snapshotPath)
	assert.DirExists(t, f.stagingDir)
	assert.False(t, f.backupper.resumed, "a successful install keeps the user database quiesced")

	m, err := loadMarker(stateDirFor(f.dataDir))
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.Equal(t, markerInstalled, m.State)
	assert.True(t, m.BinaryReplaced)
	assert.Equal(t, f.target, m.TargetPath)
	assert.Equal(t, f.backup, m.BackupPath)
	assert.Equal(t, bundleExecutableIn(f.target), m.BundleExecutable)
	assert.Equal(t, bundleExecutableIn(f.target), m.restartPath())
	assert.Equal(t, int64(77), m.ManifestGeneration)
}

func TestInstallStagedBundle_FailedSwapsPutTheOldBundleBack(t *testing.T) {
	t.Parallel()

	for name, failSource := range map[string]func(f *bundleInstallFixture) string{
		"moving the installed bundle aside": func(f *bundleInstallFixture) string { return f.target },
		"moving the staged bundle in":       func(f *bundleInstallFixture) string { return f.candidate },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newBundleInstallFixture(t)
			opts := f.options()
			failing := failSource(f)
			opts.binary.bundle = &bundleBinaryOps{replace: func(source, target string) error {
				if source == failing {
					return errors.New("rename refused")
				}
				return replaceBundleDir(source, target)
			}}

			err := installStaged(t.Context(), opts)
			require.ErrorContains(t, err, "rename refused")
			assert.True(t, f.backupper.resumed, "the user database was left closed")
			f.assertInstallUndone(t)
		})
	}
}

func TestInstallStagedBundle_SweepsBundlesEarlierSwapsMovedAside(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	superseded := supersededPathFor(f.target, 0)
	writeTestBundle(t, superseded, "older app")

	require.NoError(t, installStaged(t.Context(), f.options()))
	assert.NoDirExists(t, superseded)
	assert.Equal(t, "new app", bundleExe(t, f.target))
}

func TestInstallStagedBundle_ClearsAnOrphanedBackup(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	writeTestBundle(t, f.backup, "orphaned app")

	require.NoError(t, installStaged(t.Context(), f.options()))
	assert.Equal(t, "old app", bundleExe(t, f.backup), "the orphan was not replaced by the bundle just moved aside")
}

func TestInstallStagedBundle_KeepsAnOrphanedBackupWhenNothingIsInstalled(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	require.NoError(t, os.Rename(f.target, f.backup))

	err := installStaged(t.Context(), f.options())
	require.ErrorContains(t, err, "orphaned app bundle backup")
	assert.Equal(t, "old app", bundleExe(t, f.backup), "the only copy of the app was deleted")
	assert.NoDirExists(t, f.candidate)
	assert.False(t, f.backupper.called)
}

func TestInstallStagedBundle_RefusesInconsistentOptions(t *testing.T) {
	t.Parallel()

	tests := map[string]func(f *bundleInstallFixture, opts *installOptions){
		"bundle staged elsewhere": func(f *bundleInstallFixture, opts *installOptions) {
			opts.Staged.BundlePath = filepath.Join(filepath.Dir(f.target), "Elsewhere.app")
		},
		"executable outside the bundle": func(_ *bundleInstallFixture, opts *installOptions) {
			opts.BundleExecutable = filepath.Join(filepath.Dir(opts.TargetPath), "zaparoo")
		},
		"payload files": func(_ *bundleInstallFixture, opts *installOptions) {
			opts.Staged.payloadFiles = []stagedPayloadFile{{}}
		},
		"no staged bundle": func(f *bundleInstallFixture, _ *installOptions) {
			require.NoError(t, os.RemoveAll(f.candidate))
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newBundleInstallFixture(t)
			opts := f.options()
			mutate(f, opts)

			require.Error(t, installStaged(t.Context(), opts))
			assert.False(t, f.backupper.called, "the user database was touched")
			assert.Equal(t, "old app", bundleExe(t, f.target))
			assert.NoDirExists(t, f.candidate)
			assert.NoDirExists(t, f.stagingDir)
			assert.NoFileExists(t, markerPath(stateDirFor(f.dataDir)))
		})
	}
}

func TestConfirm_RemovesTheDisplacedBundle(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	dir := stateDirFor(f.dataDir)
	require.NoError(t, saveMarker(dir, f.installedMarker(t, markerConfirming)))

	version, err := Confirm(context.Background(), f.dataDir, testTargetVersion)
	require.NoError(t, err)
	assert.Equal(t, testTargetVersion, version)

	assert.Equal(t, "new app", bundleExe(t, f.target))
	assert.NoDirExists(t, f.backup)
	assert.NoFileExists(t, markerPath(dir))
	assert.NoDirExists(t, f.stagingDir)
}

func TestRunStartupWatchdog_RollsBackABundle(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	dir := stateDirFor(f.dataDir)
	require.NoError(t, saveMarker(dir, f.installedMarker(t, markerConfirming)))

	err := RunStartupWatchdog(context.Background(), f.dataDir, testTargetVersion)
	require.ErrorIs(t, err, ErrRolledBack)
	restart, ok := RollbackTargetPath(err)
	require.True(t, ok)
	assert.Equal(t, bundleExecutableIn(f.target), restart, "the restart has to exec the bundle's executable")

	assert.Equal(t, "old app", bundleExe(t, f.target))
	assert.NoDirExists(t, f.backup)
	assertNoSupersededBundles(t, f.target)
	assert.Equal(t, "before the update", readTestDBNote(t, f.dbPath))
	assert.NoFileExists(t, markerPath(dir))

	res := peekUpdateResult(dir)
	require.NotNil(t, res)
	assert.Equal(t, outcomeRolledBack, res.Outcome)
}

func TestRollBackFailedStart_RestartsTheBundleExecutable(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	require.NoError(t, saveMarker(stateDirFor(f.dataDir), f.installedMarker(t, markerConfirming)))

	err := RollBackFailedStart(context.Background(), f.dataDir, testTargetVersion)
	require.ErrorIs(t, err, ErrRolledBack)
	restart, ok := RollbackTargetPath(err)
	require.True(t, ok)
	assert.Equal(t, bundleExecutableIn(f.target), restart)
	assert.Equal(t, "old app", bundleExe(t, f.target))
}

func TestRunStartupWatchdog_AbortsABundleInstallCutBetweenRenames(t *testing.T) {
	t.Parallel()

	// Power was lost after the installed bundle moved to the backup name and
	// before the staged one took its place: the install path is empty.
	f := newBundleInstallFixture(t)
	m := f.installedMarker(t, markerInstalling)
	m.BinaryReplaced = false
	require.NoError(t, os.RemoveAll(f.target))
	require.NoError(t, saveMarker(stateDirFor(f.dataDir), m))

	require.NoError(t, RunStartupWatchdog(context.Background(), f.dataDir, testPrevVersion))

	assert.Equal(t, "old app", bundleExe(t, f.target))
	assert.NoDirExists(t, f.backup)
	assert.Equal(t, "after the update", readTestDBNote(t, f.dbPath), "an install that never ran restores nothing")
	assert.NoFileExists(t, markerPath(stateDirFor(f.dataDir)))
}

func TestRunStartupWatchdog_AbortsABundleInstallBeforeAnythingMoved(t *testing.T) {
	t.Parallel()

	f := newBundleInstallFixture(t)
	m := f.installedMarker(t, markerInstalling)
	m.BinaryReplaced = false
	// Undo the rearrangement: the old bundle never left the install path.
	require.NoError(t, os.RemoveAll(f.target))
	require.NoError(t, os.Rename(f.backup, f.target))
	require.NoError(t, saveMarker(stateDirFor(f.dataDir), m))

	require.NoError(t, RunStartupWatchdog(context.Background(), f.dataDir, testPrevVersion))
	assert.Equal(t, "old app", bundleExe(t, f.target))
	assert.NoDirExists(t, f.backup)
}

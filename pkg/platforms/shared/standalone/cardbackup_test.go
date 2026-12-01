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

package standalone

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCardBackupDefinitions(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	flycast := filepath.Join(root, "flycast")
	dolphin := filepath.Join(root, "dolphin")
	fs := afero.NewMemMapFs()
	require.NoError(t, fs.MkdirAll(flycast, 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(root, "other"), 0o750))
	require.NoError(t, fs.MkdirAll(filepath.Join(dolphin, "Triforce"), 0o750))
	// A fresh Dolphin profile has no Triforce folder yet.
	freshDolphin := filepath.Join(root, "dolphin-fresh")
	require.NoError(t, fs.MkdirAll(freshDolphin, 0o750))

	definitions := CardBackupDefinitions(fs, []CardBackupRoot{
		FlycastCardBackupRoot("flycast", flycast),
		FlycastCardBackupRoot("flycast-copy", flycast),
		FlycastCardBackupRoot("flycast", filepath.Join(root, "other")),
		FlycastCardBackupRoot("flycast-missing", filepath.Join(root, "missing")),
		FlycastCardBackupRoot("flycast-relative", "relative"),
		FlycastCardBackupRoot("", flycast),
		DolphinCardBackupRoot("dolphin", dolphin),
		DolphinCardBackupRoot("dolphin-fresh", freshDolphin),
		DolphinCardBackupRoot("dolphin-missing", filepath.Join(root, "no-dolphin")),
		// Flycast saving into Dolphin's card folder still leaves Dolphin's
		// cards backed up.
		FlycastCardBackupRoot("flycast-in-dolphin", filepath.Join(freshDolphin, "Triforce")),
	})
	freshTricard := filepath.Join(freshDolphin, "Triforce")

	tricard := filepath.Join(dolphin, "Triforce")
	assert.Equal(t, []platforms.BackupDefinition{
		{
			SourceRoot:         flycast,
			RestoreRoot:        filepath.Join("arcade-cards", "flycast"),
			RestoreTargetRoot:  flycast,
			Category:           "saves",
			Include:            []platforms.BackupPattern{{Glob: "*.card"}},
			SourceTrustedRoots: []string{flycast},
			NonRecursive:       true,
		},
		{
			SourceRoot:         tricard,
			RestoreRoot:        filepath.Join("arcade-cards", "dolphin"),
			RestoreTargetRoot:  tricard,
			Category:           "saves",
			Include:            []platforms.BackupPattern{{Glob: "tricard_*.bin"}},
			SourceTrustedRoots: []string{tricard},
			NonRecursive:       true,
		},
		{
			SourceRoot:         freshTricard,
			RestoreRoot:        filepath.Join("arcade-cards", "dolphin-fresh"),
			RestoreTargetRoot:  freshTricard,
			Category:           "saves",
			Include:            []platforms.BackupPattern{{Glob: "tricard_*.bin"}},
			SourceTrustedRoots: []string{freshTricard},
			NonRecursive:       true,
		},
	}, definitions)
}

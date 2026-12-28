//go:build linux && !android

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

package linux

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxCardBackupDefinitions(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	saves := filepath.Join(home, "saves")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(home, ".config", "flycast", "emu.cfg"),
		[]byte("[config]\nDreamcast.SavePath = "+saves+"\n"), 0o600))
	require.NoError(t, fs.MkdirAll(saves, 0o750))
	flatpakFlycast := filepath.Join(home, ".var", "app", "org.flycast.Flycast", "data", "flycast")
	require.NoError(t, fs.MkdirAll(flatpakFlycast, 0o750))
	portable := filepath.Join(home, "apps", "dolphin")
	require.NoError(t, afero.WriteFile(fs, filepath.Join(portable, "portable.txt"), nil, 0o600))
	dolphinCards := filepath.Join(portable, "user", "Triforce")
	require.NoError(t, fs.MkdirAll(dolphinCards, 0o750))

	getenv := func(string) string { return "" }
	lookPath := func(name string) (string, error) {
		if name == "dolphin-emu" {
			return filepath.Join(portable, "dolphin-emu"), nil
		}
		return "", errors.New("missing")
	}
	definitions := linuxCardBackupDefinitions(fs, home, getenv, lookPath)

	roots := make(map[string]string, len(definitions))
	for _, def := range definitions {
		assert.Equal(t, "saves", def.Category)
		assert.Equal(t, def.SourceRoot, def.RestoreTargetRoot)
		assert.True(t, def.NonRecursive)
		roots[def.RestoreRoot] = def.SourceRoot
	}
	assert.Equal(t, map[string]string{
		filepath.Join("arcade-cards", "flycast"):         saves,
		filepath.Join("arcade-cards", "flycast-flatpak"): flatpakFlycast,
		filepath.Join("arcade-cards", "dolphin"):         dolphinCards,
	}, roots, "missing Flatpak Dolphin folder is skipped")

	assert.Nil(t, linuxCardBackupDefinitions(fs, "relative", getenv, lookPath))
}

func TestLinuxPlatformProvidesCardBackups(t *testing.T) {
	t.Parallel()

	var p any = &Platform{}
	_, ok := p.(platforms.BackupProvider)
	assert.True(t, ok)
	_, ok = p.(platforms.BackupPlanningProvider)
	assert.True(t, ok)
}

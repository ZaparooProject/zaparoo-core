//go:build windows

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
package windows

import (
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/gentleman"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/playnite"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsHasGentlemanLauncher(t *testing.T) {
	t.Parallel()

	cfg, err := helpers.NewTestConfig(helpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)

	platform := &Platform{}
	defer platform.gentlemanIntegration().Stop()
	defer platform.popperIntegration().Stop()
	defer platform.playniteIntegration().Stop()

	var found *platforms.Launcher
	for _, launcher := range platform.Launchers(cfg) {
		if launcher.ID == gentleman.LauncherID {
			l := launcher
			found = &l
			break
		}
	}
	require.NotNil(t, found, "Gentleman launcher should be registered")
	assert.Empty(t, found.SystemID)
	assert.Equal(t, []string{shared.SchemeGentleman}, found.Schemes)
	assert.Equal(t, platforms.LifecycleExternal, found.Lifecycle)
	assert.NotNil(t, found.Kill, "hold mode needs a stop mechanism")
	assert.NotNil(t, found.Availability)
	assert.NotNil(t, found.Scanner)
	assert.NotNil(t, found.Preflight)
}

func TestWindowsGentlemanAfterPlayniteAndRetroBat(t *testing.T) {
	t.Parallel()

	cfg, err := helpers.NewTestConfig(helpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)

	platform := &Platform{}
	defer platform.gentlemanIntegration().Stop()
	defer platform.popperIntegration().Stop()
	defer platform.playniteIntegration().Stop()

	launchers := platform.Launchers(cfg)
	ids := make([]string, 0, len(launchers))
	for _, launcher := range launchers {
		ids = append(ids, launcher.ID)
	}

	index := func(id string) int {
		for i, have := range ids {
			if have == id {
				return i
			}
		}
		return -1
	}

	gentlemanIndex := index(gentleman.LauncherID)
	require.NotEqual(t, -1, gentlemanIndex, "Gentleman launcher should be registered")

	playniteIndex := index(playnite.LauncherID)
	require.NotEqual(t, -1, playniteIndex, "Playnite launcher should be registered")
	assert.Less(t, playniteIndex, gentlemanIndex, "Gentleman must come after Playnite")

	// The RetroBat set may be empty on CI; that is fine.
	for i, id := range ids {
		if strings.HasPrefix(id, "RetroBat") {
			assert.Less(t, i, gentlemanIndex, "Gentleman must come after %s", id)
		}
	}
}

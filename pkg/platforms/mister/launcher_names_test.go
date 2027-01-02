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

package mister

import (
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/stretchr/testify/assert"
)

// TestLauncherNamesTellASystemsLaunchersApart guards new launchers: one that
// shares its name with another of its system cannot be picked from a list.
func TestLauncherNamesTellASystemsLaunchersApart(t *testing.T) {
	t.Parallel()

	launchers, _ := NewPlatform().buildBuiltInLaunchers()
	seen := make(map[string]string)
	byID := make(map[string]string)
	for i := range launchers {
		l := &launchers[i]
		byID[l.ID] = l.Name
		name := l.Name
		if name == "" {
			name = l.ID
			if system, err := assets.GetSystemMetadata(l.SystemID); err == nil && l.ID == l.SystemID {
				name = system.Name
			}
		}
		key := l.SystemID + "\x00" + strings.ToLower(name)
		assert.Empty(t, seen[key], "%s is named %q like another launcher of %s", l.ID, name, l.SystemID)
		seen[key] = l.ID
	}

	assert.Equal(t, "DB9 + Dual RAM", byID["DB9DualRAMPSX"])
	assert.Equal(t, "RetroAchievements", byID["RASNES"])
	assert.Equal(t, "Physical disc", byID["PhysicalDiscPSX"])
	assert.Equal(t, "Macintosh LC", byID["MacLC"])
	assert.Empty(t, byID["SNES"], "a system's own launcher goes by the system's name")
	for id := range launcherNames {
		assert.Contains(t, byID, id, "launcherNames names a launcher that does not exist")
	}
}

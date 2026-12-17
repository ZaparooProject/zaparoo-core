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

package firmware

import (
	"os"
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/jellyfinlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/plexlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxemu"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaServerLaunchersAndScrapers(t *testing.T) {
	t.Parallel()
	cfg, err := testhelpers.NewTestConfig(testhelpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	options := linuxemu.NewOptions(t.TempDir(), applianceRetroArchOptions())
	options.IncludeRetroArch = false
	options.IsFlatpakInstalled = func(string) bool { return false }
	options.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	p := NewPlatform()
	p.emulationOptionsOverride = &options

	ids := make(map[string]bool)
	for _, l := range p.Launchers(cfg) {
		ids[l.ID] = true
	}
	for _, l := range slices.Concat(jellyfin.Launchers(), plex.Launchers()) {
		assert.True(t, ids[l.ID], "missing launcher %s", l.ID)
	}

	scrapers := p.Scrapers(cfg)
	assert.Contains(t, scrapers, jellyfinlib.ScraperID)
	assert.Contains(t, scrapers, plexlib.ScraperID)
}

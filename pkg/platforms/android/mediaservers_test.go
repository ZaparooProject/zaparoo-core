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

package android

import (
	"os"
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/jellyfinlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/plexlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaServerLaunchersAndScrapers(t *testing.T) {
	t.Parallel()
	p := startedPlatform(t.Context(), t, &fakeHost{})

	ids := make(map[string]bool)
	for _, l := range p.Launchers(nil) {
		ids[l.ID] = true
	}
	for _, l := range slices.Concat(jellyfin.Launchers(), plex.Launchers()) {
		assert.True(t, ids[l.ID], "missing launcher %s", l.ID)
	}

	scrapers := p.Scrapers(nil)
	assert.Contains(t, scrapers, jellyfinlib.ScraperID)
	assert.Contains(t, scrapers, plexlib.ScraperID)
}

// A media server launcher reaches its own launch, not the host, and a
// caller's launch function never runs in its place.
func TestLaunchMediaDispatchesMediaServerLaunchers(t *testing.T) {
	t.Parallel()
	host := &fakeHost{}
	p := startedPlatform(t.Context(), t, host)
	customRan := false
	custom := func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
		customRan = true
		return nil, nil //nolint:nilnil // a fire-and-forget launch has no process
	}

	jf := jellyfin.NewJellyfinMovieLauncher()
	err := p.LaunchMedia(&config.Instance{}, jf.Schemes[0]+"://item",
		&platforms.Launcher{ID: jf.ID, SystemID: jf.SystemID, Launch: custom}, nil, nil)
	require.ErrorIs(t, err, jellyfin.ErrNotConfigured, "Jellyfin's launch runs and finds no server")

	px := plex.NewPlexMovieLauncher()
	err = p.LaunchMedia(&config.Instance{}, px.Schemes[0]+"://not a key",
		&platforms.Launcher{ID: px.ID, SystemID: px.SystemID, Launch: custom}, nil, nil)
	require.Error(t, err, "Plex's launch runs and rejects the path")
	require.NotErrorIs(t, err, platforms.ErrNotSupported)

	assert.False(t, customRan)
	assert.Empty(t, host.dispatched)
}

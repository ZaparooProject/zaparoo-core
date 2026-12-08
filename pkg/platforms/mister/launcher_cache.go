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
	"context"
	"reflect"
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// launcherScanner is the type of a launcher's Scanner.
type launcherScanner = func(
	context.Context, *config.Instance, string, []platforms.ScanResult,
) ([]platforms.ScanResult, error)

// builtInLauncherCache holds MiSTer's built-in launchers between calls to
// Launchers, which every launch makes. They are built from static tables and
// the core index, so they are rebuilt only when the core index changes.
type builtInLauncherCache struct {
	neoGeoScan launcherScanner
	launchers  []platforms.Launcher
	generation uint64
	mu         syncutil.Mutex
	built      bool
}

// get returns a copy of the launchers built for generation, building them
// with build when the cache holds another generation or none.
func (c *builtInLauncherCache) get(
	generation uint64, build func() ([]platforms.Launcher, launcherScanner),
) []platforms.Launcher {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.built || c.generation != generation {
		c.launchers, c.neoGeoScan = build()
		c.generation = generation
		c.built = true
	}
	// A copy, so a caller reordering or changing its list cannot change
	// the next caller's.
	return slices.Clone(c.launchers)
}

// neoGeoBase returns the NeoGeo folder scanner of the cached build.
func (c *builtInLauncherCache) neoGeoBase() launcherScanner {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.neoGeoScan
}

// customLauncherCache holds the custom launchers parsed from the config, and
// parses them again only when the configured entries change.
type customLauncherCache struct {
	entries   []config.LaunchersCustom
	launchers []platforms.Launcher
	mu        syncutil.Mutex
	parsed    bool
}

func (c *customLauncherCache) get(pl platforms.Platform, entries []config.LaunchersCustom) []platforms.Launcher {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.parsed || !reflect.DeepEqual(c.entries, entries) {
		c.launchers = helpers.ParseCustomLaunchers(pl, entries)
		c.entries = slices.Clone(entries)
		c.parsed = true
	}
	return slices.Clone(c.launchers)
}

// launcherCaches is what Launchers keeps between calls.
type launcherCaches struct {
	custom  customLauncherCache
	builtIn builtInLauncherCache
}

// caches returns the platform's launcher caches, creating them on first use.
func (p *Platform) caches() *launcherCaches {
	if c := p.launcherCaches.Load(); c != nil {
		return c
	}
	p.launcherCaches.CompareAndSwap(nil, &launcherCaches{})
	return p.launcherCaches.Load()
}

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

//go:build linux && !android

package mister

import (
	"context"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// BenchmarkPlatformLaunchers builds MiSTer's launcher list, as every launch
// command does once.
func BenchmarkPlatformLaunchers(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })
	p := NewPlatform()
	cfg := &config.Instance{}
	b.ReportAllocs()
	for b.Loop() {
		_ = p.Launchers(cfg)
	}
}

func launcherIDs(ls []platforms.Launcher) []string {
	ids := make([]string, len(ls))
	for i := range ls {
		ids[i] = ls[i].ID
	}
	return ids
}

// Launchers built from the cache are the ones a fresh build gives, and a
// change to the core index or to the custom launchers is seen on the next
// call.
func TestLaunchersCacheFollowsCoresAndConfig(t *testing.T) {
	p := NewPlatform()
	cfg := &config.Instance{}

	first := p.Launchers(cfg)
	freshBuilt, _ := p.buildBuiltInLaunchers()
	fresh := helpers.CombineParsedLaunchers(nil, prioritizeNGPCCore(cfg, freshBuilt))
	assert.Equal(t, launcherIDs(fresh), launcherIDs(first))

	// A caller changing its copy does not change the next caller's.
	first[0].ID = "Changed"
	assert.NotEqual(t, "Changed", p.Launchers(cfg)[0].ID)

	builds := 0
	count := func() ([]platforms.Launcher, launcherScanner) { builds++; return p.buildBuiltInLaunchers() }
	gen := cores.GlobalRBFCache.Generation()
	p.caches().builtIn.get(gen, count)
	assert.Zero(t, builds, "rebuilt with the core index unchanged")
	p.caches().builtIn.get(gen+1, count)
	assert.Equal(t, 1, builds, "not rebuilt after the core index changed")

	require.NoError(t, cfg.LoadTOML(`
[[launchers.custom]]
id = "MyEmu"
system = "NES"
execute = "echo [[media_path]]"
`))
	withCustom := p.Launchers(cfg)
	assert.Equal(t, "MyEmu", withCustom[0].ID, "a new custom launcher was not picked up")
	assert.Len(t, withCustom, len(first)+1)
}

func launcherByID(t *testing.T, ls []platforms.Launcher, id string) platforms.Launcher {
	t.Helper()
	for i := range ls {
		if ls[i].ID == id {
			return ls[i]
		}
	}
	t.Fatalf("no launcher %s", id)
	return platforms.Launcher{}
}

// A NeoGeoMVS scan reuses the NeoGeo folder walk within one index run, but
// the next run, which asks for the launchers again, walks the folder anew
// even though the launcher list itself is cached.
func TestLaunchersCacheKeepsNoScanResultsBetweenRuns(t *testing.T) {
	p := NewPlatform()
	cfg := &config.Instance{}
	const generation = 7

	built, _ := p.buildBuiltInLaunchers()
	games := make([]platforms.ScanResult, 0, 2)
	games = append(games, platforms.ScanResult{Path: "/media/fat/games/NEOGEO/mslug.zip"})
	walks := 0
	walk := func(context.Context, *config.Instance, string, []platforms.ScanResult) ([]platforms.ScanResult, error) {
		walks++
		return append([]platforms.ScanResult(nil), games...), nil
	}
	p.caches().builtIn.get(generation, func() ([]platforms.Launcher, launcherScanner) {
		return built, walk
	})
	ctx := context.Background()

	first := launcherByID(t, p.launchersFor(cfg, generation), systemdefs.SystemNeoGeoMVS).Scanner
	got, err := first(ctx, cfg, systemdefs.SystemNeoGeoMVS, nil)
	require.NoError(t, err)
	assert.Len(t, got, 1)
	got, err = first(ctx, cfg, systemdefs.SystemNeoGeoMVS, nil)
	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, 1, walks, "one run walked the folder twice")

	games = append(games, platforms.ScanResult{Path: "/media/fat/games/NEOGEO/kof98.zip"})
	second := launcherByID(t, p.launchersFor(cfg, generation), systemdefs.SystemNeoGeoMVS).Scanner
	got, err = second(ctx, cfg, systemdefs.SystemNeoGeoMVS, nil)
	require.NoError(t, err)
	assert.Len(t, got, 2, "the next run was given the last run's games")
	assert.Equal(t, 2, walks)
}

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
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog"
)

// BenchmarkLaunchPathIntoZip_MiSTerShape resolves a launch of a game inside
// a zip, as an EverDrive pack on MiSTer is laid out, with MiSTer's own
// launchers, its games folders plus one real one, and a RetroAchievements
// launcher preference. It stops where the platform would be asked to start
// the game, so it times everything Core does before that.
func BenchmarkLaunchPathIntoZip_MiSTerShape(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	root := filepath.Join(b.TempDir(), "games")
	zipPath := filepath.Join(root, "NES", "@NES - EverDrive N8 2021-03-23.zip")
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o750); err != nil {
		b.Fatal(err)
	}
	member := "1 US - R-Z/Super Mario Bros. 3 (USA) (Rev 1).nes"
	f, err := os.Create(zipPath) //nolint:gosec // benchmark's own temporary file
	if err != nil {
		b.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{member, "1 US - A-F/Contra (USA).nes", "1 US - G-L/Kirby's Adventure (USA).nes"} {
		w, createErr := zw.Create(name)
		if createErr != nil {
			b.Fatal(createErr)
		}
		_, _ = w.Write([]byte("rom"))
	}
	if err = zw.Close(); err != nil {
		b.Fatal(err)
	}
	if err = f.Close(); err != nil {
		b.Fatal(err)
	}
	gamePath := filepath.Join(zipPath, filepath.FromSlash(member))

	cfg, err := testhelpers.NewTestConfig(nil, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	if err = cfg.LoadTOML(`[launchers]
index_root = ["` + root + `"]
preference = ["RetroAchievements"]
`); err != nil {
		b.Fatal(err)
	}

	p := NewPlatform()
	helpers.GlobalLauncherCache.Initialize(p, cfg)
	mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(b)
	b.Cleanup(cleanup)
	scantest.IndexMediaPaths(b, mediaDB, "NES", gamePath)
	db := &database.Database{MediaDB: mediaDB}
	lm := state.NewLauncherManager()
	// The launch stops where the platform would be asked to start the game.
	// Each run must get there, or a failure early on would time as a fast
	// launch.
	reached := 0
	opts := &zapscript.RunCommandOptions{
		LauncherManager: lm,
		SkipMediaLaunch: func(launch platforms.ResolvedLaunch) bool {
			if launch.Path != "" {
				reached++
			}
			return true
		},
	}
	token := tokens.Token{Text: gamePath, Source: tokens.SourceReader}
	run := func() {
		cmd := gozapscript.Command{
			Name: gozapscript.ZapScriptCmdLaunch, Args: []string{gamePath},
			AdvArgs: gozapscript.NewAdvArgs(map[string]string{}),
		}
		before := reached
		if _, runErr := zapscript.RunCommand(context.Background(), p, cfg, playlists.PlaylistController{}, token,
			cmd, 1, 0, db, opts, &gozapscript.ArgExprEnv{}); runErr != nil {
			b.Fatalf("launch failed: %v", runErr)
		}
		if reached == before {
			b.Fatal("launch never reached the platform")
		}
	}
	run()

	b.ReportAllocs()
	for b.Loop() {
		run()
	}
}

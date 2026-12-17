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

package localmedia

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/rs/zerolog"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
)

// seedWriteBenchSystem indexes rows NES media rows, each its own title, in a
// database under TMPDIR, and gives every one a box art and a screenshot in the
// system's media folder.
func seedWriteBenchSystem(
	b testing.TB, rows int,
) (database.MediaDBI, scraper.ScrapeSystem, []database.ScrapeWriteTarget) {
	b.Helper()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(b)
	b.Cleanup(cleanup)
	root := b.TempDir()
	for _, dir := range []string{"covers", "screenshots"} {
		require.NoError(b, os.MkdirAll(filepath.Join(root, "media", dir), 0o750))
	}

	require.NoError(b, mediaDB.BeginTransaction(false))
	system, err := mediaDB.InsertSystem(database.System{SystemID: "NES", Name: "NES"})
	require.NoError(b, err)
	ids := make([]database.ScrapeWriteTarget, 0, rows)
	for i := range rows {
		name := fmt.Sprintf("Game %06d", i)
		title, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: system.DBID, Slug: strings.ToLower(strings.ReplaceAll(name, " ", "")), Name: name,
		})
		require.NoError(b, insertErr)
		media, insertErr := mediaDB.InsertMedia(database.Media{
			SystemDBID: system.DBID, MediaTitleDBID: title.DBID,
			Path:      filepath.ToSlash(filepath.Join(root, name+".nes")),
			ParentDir: filepath.ToSlash(root) + "/",
		})
		require.NoError(b, insertErr)
		ids = append(ids, database.ScrapeWriteTarget{MediaDBID: media.DBID, MediaTitleDBID: title.DBID})
		for _, dir := range []string{"covers", "screenshots"} {
			require.NoError(b, os.WriteFile(filepath.Join(root, "media", dir, name+".png"), nil, 0o600))
		}
	}
	require.NoError(b, mediaDB.CommitTransaction())
	return mediaDB, scraper.ScrapeSystem{ID: "NES", DBID: system.DBID, ROMPaths: []string{root}}, ids
}

// BenchmarkScrapeLoopWrites_5k times a forced media-folder scrape of a
// 5,000-game system on a database under TMPDIR. "force" finds every row's
// art again; "force-stale" also finds a title screen stored for every row
// whose file has gone, which a forced run deletes. Set TMPDIR to real
// storage; on tmpfs a commit costs nothing and the number of transactions,
// which is what the MiSTer's sync-mounted card pays for, does not show.
func BenchmarkScrapeLoopWrites_5k(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	const rows = 5000
	for _, stale := range []bool{false, true} {
		name := map[bool]string{false: "force", true: "force-stale"}[stale]
		b.Run(name, func(b *testing.B) {
			mdb, system, ids := seedWriteBenchSystem(b, rows)
			s := &scraperImpl{db: mdb, fs: afero.NewOsFs()}
			opts := scraper.ScrapeOptions{Pauser: syncutil.NewPauser(), Force: true}
			run := func() {
				ch := make(chan scraper.ScrapeUpdate, 64)
				go s.scrapeLoop(context.Background(), opts, []scraper.ScrapeSystem{system}, ch)
				var last scraper.ScrapeUpdate
				for u := range ch {
					if u.Err != nil || u.FatalErr != nil {
						b.Fatalf("scrape failed: %v %v", u.Err, u.FatalErr)
					}
					last = u
				}
				if last.Matched != rows {
					b.Fatalf("matched %d of %d rows", last.Matched, rows)
				}
			}
			addStale := func() {
				titleShot := tags.PropertyTypeTag(tags.TagPropertyImageTitleshot)
				targets := make([]database.ScrapeWriteTarget, 0, len(ids))
				for i, id := range ids {
					targets = append(targets, database.ScrapeWriteTarget{
						MediaDBID: id.MediaDBID, MediaTitleDBID: id.MediaTitleDBID, Write: &database.ScrapeWrite{
							MediaProps: []database.MediaProperty{{
								TypeTag: titleShot,
								Text: filepath.ToSlash(filepath.Join(system.ROMPaths[0], "media", "titleshots",
									fmt.Sprintf("Game %06d.png", i))),
							}},
						},
					})
				}
				require.NoError(b, scraper.ApplyTargets(context.Background(), mdb, scraper.ScrapeOptions{},
					"bench", targets, nil))
			}
			run()
			b.ReportAllocs()
			for b.Loop() {
				if stale {
					b.StopTimer()
					addStale()
					b.StartTimer()
				}
				run()
			}
		})
	}
}

// BenchmarkScrapeRows_FewArtwork_20k times a first media-folder scrape of a
// 20,000-game system packed in one archive whose media folder holds art for
// one game in a hundred: what a first scrape after a first index spends on a
// large system, nearly all of it looking for art that is not there.
func BenchmarkScrapeRows_FewArtwork_20k(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	const rows = 20_000
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(b)
	b.Cleanup(cleanup)
	root := b.TempDir()
	for _, dir := range []string{"covers", "screenshots"} {
		require.NoError(b, os.MkdirAll(filepath.Join(root, "media", dir, "Pack.zip"), 0o750))
	}
	require.NoError(b, mediaDB.BeginTransaction(false))
	system, err := mediaDB.InsertSystem(database.System{SystemID: "NES", Name: "NES"})
	require.NoError(b, err)
	for i := range rows {
		name := fmt.Sprintf("Game %06d (USA)", i)
		folder := fmt.Sprintf("%c", 'A'+i%26)
		title, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: system.DBID, Slug: fmt.Sprintf("game%06d", i), Name: name,
		})
		require.NoError(b, insertErr)
		parent := filepath.ToSlash(filepath.Join(root, "Pack.zip", folder))
		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID: system.DBID, MediaTitleDBID: title.DBID,
			Path: parent + "/" + name + ".nes", ParentDir: parent + "/",
		})
		require.NoError(b, insertErr)
		if i%100 == 0 {
			art := filepath.Join(root, "media", "covers", "Pack.zip", folder, name+".png")
			require.NoError(b, os.MkdirAll(filepath.Dir(art), 0o750))
			require.NoError(b, os.WriteFile(art, nil, 0o600))
		}
	}
	require.NoError(b, mediaDB.CommitTransaction())
	scrapeSystem := scraper.ScrapeSystem{ID: "NES", DBID: system.DBID, ROMPaths: []string{root}}

	s := &scraperImpl{db: mediaDB, fs: afero.NewOsFs()}
	b.ReportAllocs()
	for b.Loop() {
		// Force finds the same art on every round; the rows' writes are
		// a hundredth of the work.
		opts := scraper.ScrapeOptions{Pauser: syncutil.NewPauser(), Force: true}
		ch := make(chan scraper.ScrapeUpdate, 64)
		go s.scrapeLoop(context.Background(), opts, []scraper.ScrapeSystem{scrapeSystem}, ch)
		var last scraper.ScrapeUpdate
		for u := range ch {
			if u.Err != nil || u.FatalErr != nil {
				b.Fatalf("scrape failed: %v %v", u.Err, u.FatalErr)
			}
			last = u
		}
		if last.Matched != rows/100 {
			b.Fatalf("matched %d rows, want %d", last.Matched, rows/100)
		}
	}
}

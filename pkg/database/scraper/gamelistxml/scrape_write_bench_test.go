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

package gamelistxml

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/rs/zerolog"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
)

// seedWriteBenchSystem indexes rows C64 media rows, each its own title, in a
// database under TMPDIR, and writes a gamelist describing every one of them
// with the fields a scraped EmulationStation list usually carries.
func seedWriteBenchSystem(b testing.TB, rows int) (database.MediaDBI, scraper.ScrapeSystem) {
	b.Helper()
	mediaDB, cleanup := helpers.NewInMemoryMediaDB(b)
	b.Cleanup(cleanup)
	root := b.TempDir()

	require.NoError(b, mediaDB.BeginTransaction(false))
	system, err := mediaDB.InsertSystem(database.System{SystemID: "C64", Name: "C64"})
	require.NoError(b, err)
	for i := range rows {
		name := fmt.Sprintf("Game %06d", i)
		title, insertErr := mediaDB.InsertMediaTitle(&database.MediaTitle{
			SystemDBID: system.DBID, Slug: strings.ToLower(strings.ReplaceAll(name, " ", "")), Name: name,
		})
		require.NoError(b, insertErr)
		_, insertErr = mediaDB.InsertMedia(database.Media{
			SystemDBID: system.DBID, MediaTitleDBID: title.DBID,
			Path:      filepath.ToSlash(filepath.Join(root, "games", name+".d64")),
			ParentDir: filepath.ToSlash(filepath.Join(root, "games")) + "/",
		})
		require.NoError(b, insertErr)
	}
	require.NoError(b, mediaDB.CommitTransaction())

	genres := []string{"Platform", "Shooter", "Puzzle", "Sports", "Racing"}
	var body strings.Builder
	_, _ = body.WriteString("<gameList>\n")
	for i := range rows {
		_, _ = fmt.Fprintf(&body, `<game><path>./games/Game %06d.d64</path><name>Game %06d</name>`+
			`<desc>Description of bench game %d.</desc><developer>Developer %d</developer>`+
			`<publisher>Publisher %d</publisher><genre>%s</genre><players>1-2</players>`+
			`<releasedate>1987%02d01T000000</releasedate><rating>0.%d</rating></game>`+"\n",
			i, i, i, i%50, i%20, genres[i%len(genres)], i%12+1, i%10)
	}
	_, _ = body.WriteString("</gameList>\n")
	require.NoError(b, os.WriteFile(filepath.Join(root, "gamelist.xml"), []byte(body.String()), 0o600))
	return mediaDB, scraper.ScrapeSystem{ID: "C64", DBID: system.DBID, ROMPaths: []string{root}}
}

// BenchmarkScrapeLoopWrites_5k times a forced gamelist.xml scrape of a
// 5,000-game system on a database under TMPDIR: loading, matching and every
// write. Set TMPDIR to real storage; on tmpfs a commit costs nothing and the
// number of transactions, which is what the MiSTer's sync-mounted card pays
// for, does not show.
func BenchmarkScrapeLoopWrites_5k(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	const rows = 5000
	mdb, system := seedWriteBenchSystem(b, rows)
	g := &GamelistXMLScraper{db: mdb, fs: afero.NewOsFs()}
	opts := scraper.ScrapeOptions{Pauser: syncutil.NewPauser(), Force: true}
	run := func() {
		ch := make(chan scraper.ScrapeUpdate, 64)
		go g.scrapeLoop(context.Background(), opts, []scraper.ScrapeSystem{system}, mdb, ch)
		var last scraper.ScrapeUpdate
		for u := range ch {
			last = u
		}
		if last.Matched != rows {
			b.Fatalf("matched %d of %d rows", last.Matched, rows)
		}
	}
	// The first run creates every tag; the timed runs replace stored values,
	// as a re-scrape does.
	run()
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
}

// BenchmarkReadDuringScrapeWrites_5k times GetMediaByDBID while forced
// gamelist.xml scrapes of a 5,000-game system run back to back, with a
// second reader keeping the other pooled connection busy, as a search and a
// browse from the app would. Writes hold a connection for a whole batch, so
// this is where longer transactions would show; p99 is the reader's tail.
func BenchmarkReadDuringScrapeWrites_5k(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	const rows = 5000
	mdb, system := seedWriteBenchSystem(b, rows)
	g := &GamelistXMLScraper{db: mdb, fs: afero.NewOsFs()}
	opts := scraper.ScrapeOptions{Pauser: syncutil.NewPauser(), Force: true}
	scrape := func(ctx context.Context) {
		ch := make(chan scraper.ScrapeUpdate, 64)
		go g.scrapeLoop(ctx, opts, []scraper.ScrapeSystem{system}, mdb, ch)
		for range ch { //nolint:revive // drain
		}
	}
	scrape(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{}, 2)
	go func() {
		defer func() { stopped <- struct{}{} }()
		for ctx.Err() == nil {
			scrape(ctx)
		}
	}()
	go func() {
		defer func() { stopped <- struct{}{} }()
		for i := int64(0); ctx.Err() == nil; i++ {
			_, _ = mdb.GetMediaByDBID(ctx, 1+(i*7919)%rows)
		}
	}()
	b.Cleanup(func() {
		cancel()
		<-stopped
		<-stopped
	})

	b.ReportAllocs()
	var latencies []time.Duration
	var i int64
	for b.Loop() {
		start := time.Now()
		if _, err := mdb.GetMediaByDBID(context.Background(), 1+(i*104729)%rows); err != nil {
			b.Fatal(err)
		}
		latencies = append(latencies, time.Since(start))
		i++
	}
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[len(latencies)*99/100].Nanoseconds()), "p99-ns")
}

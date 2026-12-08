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

package librarysync_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/librarysync"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/dbtemplate"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// benchLibrarySystems are the game systems of the synthetic library. Video
// files are indexed too, so the walk also meets rows it must leave out.
var benchLibrarySystems = []struct{ id, ext string }{
	{"NES", ".nes"},
	{"SNES", ".sfc"},
	{"Genesis", ".md"},
	{"GBA", ".gba"},
	{"Gameboy", ".gb"},
	{"PSX", ".chd"},
	{"Nintendo64", ".z64"},
	{"MasterSystem", ".sms"},
	{"TurboGrafx16", ".pce"},
	{"Atari2600", ".a26"},
}

var benchLibraryVariants = []string{
	" (USA)", " (Europe) (En,Fr,De)", " (Japan)", " (USA) (Rev 1)",
	" (World) (Beta)", " (USA, Europe)", " (Japan) (Proto)", " (Europe) (Rev A)",
}

// benchLibraryResults returns perSystem files for each game system plus a
// video folder. Every tenth game is a second copy of the one before it in
// another folder, so the walk meets the same identity on more than one row.
type benchSystemResults struct {
	systemID string
	results  []platforms.ScanResult
}

func benchLibraryResults(perSystem int) []benchSystemResults {
	out := make([]benchSystemResults, 0, len(benchLibrarySystems)+1)
	for _, system := range benchLibrarySystems {
		results := make([]platforms.ScanResult, 0, perSystem)
		for i := range perSystem {
			name := fmt.Sprintf("Game %05d%s%s", i, benchLibraryVariants[i%len(benchLibraryVariants)], system.ext)
			dir := filepath.Join("roms", system.id)
			if i%10 == 9 {
				variant := benchLibraryVariants[(i-1)%len(benchLibraryVariants)]
				name = fmt.Sprintf("Game %05d%s%s", i-1, variant, system.ext)
				dir = filepath.Join(dir, "copies")
			}
			results = append(results, platforms.ScanResult{Path: filepath.ToSlash(filepath.Join(dir, name))})
		}
		out = append(out, benchSystemResults{systemID: system.id, results: results})
	}
	videos := make([]platforms.ScanResult, 0, perSystem/2)
	for i := range perSystem / 2 {
		videos = append(videos, platforms.ScanResult{
			Path: filepath.ToSlash(filepath.Join("videos", fmt.Sprintf("Clip %05d.mp4", i))),
		})
	}
	out = append(out, benchSystemResults{systemID: "Video", results: videos})
	return out
}

func openBenchMediaDB(dataDir string) (*mediadb.MediaDB, error) {
	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	platform.On("Settings").Return(platforms.Settings{DataDir: dataDir})
	db, err := mediadb.OpenMediaDB(context.Background(), platform)
	if err != nil {
		return nil, fmt.Errorf("open bench MediaDB: %w", err)
	}
	return db, nil
}

// seededLibraryMediaDB opens an on-disk MediaDB holding the synthetic library
// of perSystem files a system. The library is indexed once per test binary
// and copied for each caller.
func seededLibraryMediaDB(tb testing.TB, perSystem int) *mediadb.MediaDB {
	tb.Helper()
	dir := tb.TempDir()
	dbtemplate.Seed(tb, fmt.Sprintf("librarysync-bench-%d", perSystem), dir, func(dir string) error {
		db, err := openBenchMediaDB(dir)
		if err != nil {
			return err
		}
		ctx := context.Background()
		for _, system := range benchLibraryResults(perSystem) {
			_, err = scantest.Index(ctx, db, system.systemID, database.ScanReconcileOpts{}, system.results...)
			if err != nil {
				_ = db.Close()
				return fmt.Errorf("index %s: %w", system.systemID, err)
			}
		}
		if err = scrapeBenchLibrary(ctx, db); err != nil {
			_ = db.Close()
			return err
		}
		if _, err = db.BumpIndexGeneration(); err != nil {
			_ = db.Close()
			return fmt.Errorf("bump generation: %w", err)
		}
		if err = db.Close(); err != nil {
			return fmt.Errorf("close bench MediaDB: %w", err)
		}
		return nil
	})
	db, err := openBenchMediaDB(dir)
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = db.Close() })
	return db
}

// scrapeBenchLibrary gives the games the kind of tags a scrape adds: genres,
// which identities leave out, and developers, players and years, which
// identities carry.
func scrapeBenchLibrary(ctx context.Context, db *mediadb.MediaDB) error {
	members := make(map[database.MediaTagRef][]int64)
	after := int64(0)
	n := 0
	for {
		page, err := db.LibraryMediaPage(ctx, after, 10_000)
		if err != nil {
			return fmt.Errorf("read bench library: %w", err)
		}
		if len(page) == 0 {
			break
		}
		after = page[len(page)-1].MediaDBID
		for i := range page {
			if page[i].SystemID == "Video" {
				continue
			}
			id := page[i].MediaDBID
			n++
			genres := []string{"action", "action:platformer", "adventure", "arcade", "board", "board:cards"}
			members[database.MediaTagRef{Type: "genre", Tag: genres[n%len(genres)]}] = append(
				members[database.MediaTagRef{Type: "genre", Tag: genres[n%len(genres)]}], id)
			if n%2 == 0 {
				ref := database.MediaTagRef{Type: "players", Tag: strconv.Itoa(1 + n%4)}
				members[ref] = append(members[ref], id)
			}
			if n%3 == 0 {
				ref := database.MediaTagRef{Type: "developer", Tag: fmt.Sprintf("studio-%03d", n%200)}
				members[ref] = append(members[ref], id)
				ref = database.MediaTagRef{Type: "year", Tag: strconv.Itoa(1980 + n%25)}
				members[ref] = append(members[ref], id)
			}
		}
	}
	for ref, ids := range members {
		if _, err := db.SetMediaTagMembership(ctx, ref, ids); err != nil {
			return fmt.Errorf("tag bench library %s:%s: %w", ref.Type, ref.Tag, err)
		}
	}
	return nil
}

type librarySyncBench struct {
	online *fakeOnline
	db     *database.Database
	svc    *librarysync.Service
	cfg    *config.Instance
	now    time.Time
}

func newLibrarySyncBench(tb testing.TB, perSystem int) *librarySyncBench {
	tb.Helper()
	mediaDB := seededLibraryMediaDB(tb, perSystem)
	cfg, err := testhelpers.NewTestConfig(nil, tb.TempDir())
	require.NoError(tb, err)
	f := &librarySyncBench{
		online: newFakeOnline(tb),
		db:     &database.Database{MediaDB: mediaDB},
		cfg:    cfg,
		now:    time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC),
	}
	require.NoError(tb, cfg.SetOnlineBaseURL(f.online.server.URL))
	cfg.SetLibrarySync(true)
	setFixtureAuth(f.online.server.URL, "library-token")
	tb.Cleanup(func() { setFixtureAuth(f.online.server.URL, "") })

	platform := mocks.NewMockPlatform()
	platform.On("ID").Return("test-platform")
	manager := backup.NewManager(cfg, platform, f.db).
		WithRateLimitWaits(time.Millisecond, time.Millisecond, 5*time.Millisecond)
	f.svc = librarysync.New(&librarysync.Options{
		Config:      cfg,
		DB:          f.db,
		NewClient:   manager.NewOnlineClient,
		Now:         func() time.Time { return f.now },
		ResolvePace: time.Nanosecond,
	})
	return f
}

func (f *librarySyncBench) sync(tb testing.TB) librarysync.InventoryResult {
	tb.Helper()
	result, err := f.svc.SyncInventory(context.Background(), false)
	require.NoError(tb, err)
	require.Equal(tb, librarysync.InventoryUploaded, result.Outcome)
	return result
}

func (f *librarySyncBench) bumpGeneration(tb testing.TB) {
	tb.Helper()
	_, err := f.db.MediaDB.BumpIndexGeneration()
	require.NoError(tb, err)
}

const benchLibraryPerSystem = 5500

// BenchmarkSyncInventory builds and commits the inventory of a 60,500-file
// library (55,000 games in ten systems, a tenth of them second copies, and
// 5,500 videos) against the offline fake account.
//
//   - warm: the index generation moved and every identity is cached, the walk
//     after every media update.
//   - cold: nothing is cached, the first sync after linking.
//   - new-1pct: one identity in a hundred is new, spread through the library,
//     like an update that found new games in many folders. Each resolve
//     request waits out the account's pace (6 s) on a device, so the
//     resolve-requests metric is the wall time that matters there.
func BenchmarkSyncInventory(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })
	b.Run("warm", func(b *testing.B) {
		f := newLibrarySyncBench(b, benchLibraryPerSystem)
		f.sync(b)
		var cost benchCost
		for b.Loop() {
			b.StopTimer()
			f.bumpGeneration(b)
			start := readBenchCost(b)
			b.StartTimer()
			f.sync(b)
			cost.add(b, start)
		}
		cost.report(b)
	})
	b.Run("cold", func(b *testing.B) {
		f := newLibrarySyncBench(b, benchLibraryPerSystem)
		var cost benchCost
		for b.Loop() {
			b.StopTimer()
			require.NoError(b, f.db.MediaDB.ClearLibraryOrdinalCache(context.Background()))
			f.bumpGeneration(b)
			f.online.resetCalls()
			start := readBenchCost(b)
			b.StartTimer()
			f.sync(b)
			cost.add(b, start)
		}
		cost.report(b)
		b.ReportMetric(float64(f.online.count(postResolve)), "resolve-requests/op")
	})
	b.Run("new-1pct", func(b *testing.B) {
		f := newLibrarySyncBench(b, benchLibraryPerSystem)
		f.sync(b)
		requests := 0
		var cost benchCost
		for b.Loop() {
			b.StopTimer()
			forgetEveryNthOrdinal(b, f.db.MediaDB, 100, f.now)
			f.bumpGeneration(b)
			f.online.resetCalls()
			start := readBenchCost(b)
			b.StartTimer()
			result := f.sync(b)
			b.StopTimer()
			cost.add(b, start)
			require.Positive(b, result.Resolved)
			requests += f.online.count(postResolve)
			b.StartTimer()
		}
		cost.report(b)
		b.ReportMetric(float64(requests)/float64(b.N), "resolve-requests/op")
	})
}

// forgetEveryNthOrdinal drops every nth cached answer, in library order, so
// the next walk has that many identities to resolve again.
func forgetEveryNthOrdinal(tb testing.TB, mediaDB database.MediaDBI, n int, now time.Time) {
	tb.Helper()
	ctx := context.Background()
	after := int64(0)
	var forget []string
	seen := 0
	for {
		page, err := mediaDB.LibraryMediaPage(ctx, after, 500)
		require.NoError(tb, err)
		if len(page) == 0 {
			break
		}
		after = page[len(page)-1].MediaDBID
		for i := range page {
			if page[i].SystemID == "Video" {
				continue
			}
			seen++
			if seen%n != 0 {
				continue
			}
			tags, err := mediaDB.GetMediaTagsByMediaDBID(ctx, page[i].MediaDBID)
			require.NoError(tb, err)
			identity, err := database.BuildMediaIdentity(
				slugs.MediaTypeGame, page[i].SystemID, page[i].Name, page[i].Slug, tags,
			)
			require.NoError(tb, err)
			forget = append(forget, identity.ObservationFingerprint)
		}
	}
	// A rejection older than the retry interval is asked about again, which
	// is the same walk as an identity the cache never held.
	stale := make([]database.LibraryOrdinal, 0, len(forget))
	for _, fingerprint := range forget {
		stale = append(stale, database.LibraryOrdinal{
			Fingerprint: fingerprint, Code: "stale", ResolvedAt: now.Add(-30 * 24 * time.Hour),
		})
	}
	require.NoError(tb, mediaDB.PutLibraryOrdinals(ctx, stale))
}

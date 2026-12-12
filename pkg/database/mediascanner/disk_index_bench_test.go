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

package mediascanner

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/perfmetrics"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
)

// BenchmarkMediaScanner_FirstIndex_Disk indexes one system into a new
// database file the way an index run does: staged in batches that commit at
// the file limit, then reconciled and committed. It reports the write calls and
// bytes of each part from /proc/self/io, which is what an index costs on a card
// mounted sync, such as MiSTer's, where every write call is flushed before it
// returns. Run it there with TMPDIR on the card; in tmpfs no write is paid.
func BenchmarkMediaScanner_FirstIndex_Disk(b *testing.B) {
	for _, n := range []int{5_000, 20_000, 60_000} {
		b.Run(fmt.Sprintf("%dk", n/1000), func(b *testing.B) {
			if n > 5_000 {
				skipUnlessLargeReconcileBench(b)
			}
			filenames := buildSyntheticFilenames(n)
			for i := range filenames {
				filenames[i] = fmt.Sprintf("/media/fat/games/NES/%c/%s",
					'A'+i%26, filenames[i][len("/roms/system/"):])
			}
			// The indexer stages a system's files in path order.
			slices.Sort(filenames)
			// Log lines are write calls too; Core logs at info by default.
			level := zerolog.GlobalLevel()
			zerolog.SetGlobalLevel(zerolog.InfoLevel)
			b.Cleanup(func() { zerolog.SetGlobalLevel(level) })
			ctx := context.Background()
			recorder := perfmetrics.NewRecorder("", nil)
			var stage, commit, reconcile, final phaseIO
			for b.Loop() {
				pl := mocks.NewMockPlatform()
				pl.On("Settings").Return(platforms.Settings{DataDir: b.TempDir()})
				db, err := mediadb.OpenMediaDB(ctx, pl)
				if err != nil {
					b.Fatal(err)
				}
				restore := configureIndexingPragmas(db)
				if err := SeedCanonicalTags(ctx, db); err != nil {
					b.Fatal(err)
				}
				if err := db.BeginTransaction(true); err != nil {
					b.Fatal(err)
				}
				mark := capture(ctx, recorder)
				for i, fn := range filenames {
					if err := stageBenchPath(db, fn); err != nil {
						b.Fatal(err)
					}
					if (i+1)%maxFilesPerTransaction != 0 {
						continue
					}
					mark = stage.add(capture(ctx, recorder), mark)
					if err := db.CommitTransaction(); err != nil {
						b.Fatal(err)
					}
					if err := db.BeginTransaction(true); err != nil {
						b.Fatal(err)
					}
					mark = commit.add(capture(ctx, recorder), mark)
				}
				mark = stage.add(capture(ctx, recorder), mark)
				if _, err := db.ReconcileStagedSystem(ctx, "nes", database.ScanReconcileOpts{}); err != nil {
					b.Fatal(err)
				}
				mark = reconcile.add(capture(ctx, recorder), mark)
				if err := db.CommitTransaction(); err != nil {
					b.Fatal(err)
				}
				final.add(capture(ctx, recorder), mark)
				restore()
				if err := db.Close(); err != nil {
					b.Fatal(err)
				}
			}
			iterations := float64(b.N)
			for _, p := range []struct {
				io   *phaseIO
				name string
			}{{&stage, "stage"}, {&commit, "commit"}, {&reconcile, "reconcile"}, {&final, "final"}} {
				b.ReportMetric(float64(p.io.writes)/iterations, p.name+"-writes/op")
				b.ReportMetric(float64(p.io.bytes)/iterations/(1<<20), p.name+"-MiB/op")
				b.ReportMetric(float64(p.io.elapsed.Milliseconds())/iterations, p.name+"-ms/op")
			}
		})
	}
}

type phaseIO struct {
	writes  int64
	bytes   int64
	elapsed time.Duration
}

// add counts the work between from and to, and returns to as the next mark.
func (p *phaseIO) add(to, from *perfmetrics.Snapshot) *perfmetrics.Snapshot {
	p.writes += to.IO.Syscw - from.IO.Syscw
	p.bytes += to.IO.WChar - from.IO.WChar
	p.elapsed += to.At.Sub(from.At)
	return to
}

func capture(ctx context.Context, recorder perfmetrics.Recorder) *perfmetrics.Snapshot {
	snapshot := recorder.Capture(ctx, false)
	return &snapshot
}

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


package mediadb

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/require"
)

// BenchmarkGameIDPropertyCheck_DiscSystem compares the two ways the indexer
// can learn which of a disc system's images already carry a game ID: one
// HasMediaPropertyForPath query per staged image, or one
// MediaPathsWithProperty load per system followed by map lookups.
func BenchmarkGameIDPropertyCheck_DiscSystem(b *testing.B) {
	const discs = 3000
	tempDir, err := os.MkdirTemp("", "zaparoo-bench-gameid-*")
	require.NoError(b, err)
	defer func() { _ = os.RemoveAll(tempDir) }()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: tempDir})
	mediaDB, err := OpenMediaDB(context.Background(), mockPlatform)
	require.NoError(b, err)
	defer func() { _ = mediaDB.Close() }()

	ctx := context.Background()
	_, err = mediaDB.sql.Load().ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO Systems (DBID, SystemID, Name) VALUES (1, 'PSX', 'PSX'), (2, 'PS2', 'PS2');
		INSERT INTO TagTypes (DBID, Type, IsExclusive) VALUES (1, '%[1]s', 0);
		INSERT INTO Tags (DBID, TypeDBID, Tag) VALUES (1, 1, '%[2]s');
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < %[3]d)
		INSERT INTO MediaTitles (DBID, SystemDBID, Slug, Name)
			SELECT i, 1 + (i %% 2), 'game-' || i, 'Game ' || i FROM seq;
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < %[3]d)
		INSERT INTO Media (DBID, MediaTitleDBID, SystemDBID, Path, IsMissing)
			SELECT i, i, 1 + (i %% 2), 'roms/disc/Game ' || i || ' (Disc 1).cue', 0 FROM seq;
		INSERT INTO MediaProperties (MediaDBID, TypeTagDBID, Text) SELECT DBID, 1, 'SLUS-' || DBID FROM Media;
	`, tags.TagTypeProperty, tags.TagPropertyGameID, discs*2))
	require.NoError(b, err)

	paths := make([]string, 0, discs)
	for i := 2; i <= discs*2; i += 2 {
		paths = append(paths, fmt.Sprintf("roms/disc/Game %d (Disc 1).cue", i))
	}
	property := string(tags.TagPropertyGameID)

	b.Run("per_file_query", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			for _, path := range paths {
				has, hasErr := mediaDB.HasMediaPropertyForPath(ctx, "PSX", path, property)
				if hasErr != nil || !has {
					b.Fatalf("has=%v err=%v", has, hasErr)
				}
			}
		}
	})
	b.Run("per_system_load", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			set, loadErr := mediaDB.MediaPathsWithProperty(ctx, "PSX", property)
			if loadErr != nil {
				b.Fatal(loadErr)
			}
			for _, path := range paths {
				if _, has := set[path]; !has {
					b.Fatalf("missing %s", path)
				}
			}
		}
	})
}

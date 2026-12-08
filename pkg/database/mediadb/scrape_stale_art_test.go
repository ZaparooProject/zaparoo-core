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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func storedBoxart(t *testing.T, db *MediaDB) []string {
	t.Helper()
	rows, err := db.sql.Load().QueryContext(context.Background(),
		`SELECT Text FROM MediaProperties WHERE MediaDBID = 1 AND TypeTagDBID = 2`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var texts []string
	for rows.Next() {
		var text string
		require.NoError(t, rows.Scan(&text))
		texts = append(texts, text)
	}
	require.NoError(t, rows.Err())
	return texts
}

func TestApplyScrapeResults_DropStaleArt(t *testing.T) {
	t.Parallel()
	boxart := func(text string) database.MediaProperty {
		return database.MediaProperty{TypeTag: "property:image-boxart", Text: text}
	}
	tests := []struct {
		name   string
		want   []string
		write  database.ScrapeWrite
		single bool
	}{
		{name: "matching text is dropped", write: database.ScrapeWrite{
			DropStaleArt: []database.MediaProperty{boxart("old.png")},
		}},
		{name: "matching text is dropped by a single write", single: true, write: database.ScrapeWrite{
			DropStaleArt: []database.MediaProperty{boxart("old.png")},
		}},
		{name: "art stored since stays", want: []string{"old.png"}, write: database.ScrapeWrite{
			DropStaleArt: []database.MediaProperty{boxart("other.png")},
		}},
		{name: "fill-missing keeps it", want: []string{"old.png"}, write: database.ScrapeWrite{
			FillMissing: true, DropStaleArt: []database.MediaProperty{boxart("old.png")},
		}},
		{name: "metadata-only keeps it", want: []string{"old.png"}, write: database.ScrapeWrite{
			SkipImages: true, DropStaleArt: []database.MediaProperty{boxart("old.png")},
		}},
		{name: "a carried type is replaced, not dropped", want: []string{"new.png"}, write: database.ScrapeWrite{
			MediaProps:   []database.MediaProperty{boxart("new.png")},
			DropStaleArt: []database.MediaProperty{boxart("old.png")},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, cleanup := setupScraperTestDB(t)
			defer cleanup()
			_, err := db.sql.Load().ExecContext(context.Background(),
				`INSERT INTO MediaProperties (MediaDBID, TypeTagDBID, Text) VALUES (1, 2, 'old.png')`)
			require.NoError(t, err)
			_, _ = db.ConsumeScrapeImageChanges()

			write := tt.write
			if tt.single {
				require.NoError(t, db.ApplyScrapeResult(context.Background(), 1, 1, &write))
			} else {
				require.NoError(t, db.ApplyScrapeResults(context.Background(), []database.ScrapeWriteTarget{
					{MediaDBID: 1, MediaTitleDBID: 1, Write: &write},
				}))
			}
			assert.Equal(t, tt.want, storedBoxart(t, db))
			systems, all := db.ConsumeScrapeImageChanges()
			if len(tt.want) == 0 || tt.want[0] != "old.png" {
				assert.Equal(t, []string{"NES"}, systems, "changed art must invalidate the system's covers")
			} else {
				assert.Empty(t, systems)
			}
			assert.False(t, all)
		})
	}
}

func TestApplyScrapeResults_DropStaleArtRejectsNonArt(t *testing.T) {
	t.Parallel()
	db, cleanup := setupScraperTestDB(t)
	defer cleanup()
	err := db.ApplyScrapeResults(context.Background(), []database.ScrapeWriteTarget{{
		MediaDBID: 1, MediaTitleDBID: 1, Write: &database.ScrapeWrite{
			DropStaleArt: []database.MediaProperty{{TypeTag: "property:description", Text: "x"}},
		},
	}})
	require.ErrorContains(t, err, "not an art property")
}

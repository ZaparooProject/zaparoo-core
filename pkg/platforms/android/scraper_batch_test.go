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
	"context"
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/stretchr/testify/require"
)

// batchAppScrapeDB records the batches it is given.
type batchAppScrapeDB struct {
	*appScrapeDB
	batchSizes []int
}

func (db *batchAppScrapeDB) ApplyScrapeResults(_ context.Context, targets []database.ScrapeWriteTarget) error {
	db.batchSizes = append(db.batchSizes, len(targets))
	db.writes = append(db.writes, targets...)
	return nil
}

// cancellingHost cancels the run when asked for the icon of cancelAt.
type cancellingHost struct {
	*fakeHost
	cancel   context.CancelFunc
	cancelAt string
}

func (h *cancellingHost) AppIcon(packageName string) (string, error) {
	if packageName == h.cancelAt {
		h.cancel()
	}
	return h.fakeHost.AppIcon(packageName)
}

func manyApps(count int) (media []database.MediaWithFullPath, icons map[string]string) {
	media = make([]database.MediaWithFullPath, 0, count)
	icons = make(map[string]string, count)
	for i := range count {
		pkg := fmt.Sprintf("com.example.game%03d", i)
		media = append(media, database.MediaWithFullPath{
			DBID: int64(i + 1), MediaTitleDBID: int64(i + 1001),
			Path: (AppIdentity{Package: pkg, Name: "Game"}).AppPath(),
		})
		icons[pkg] = "/private/" + pkg + ".png"
	}
	return media, icons
}

func TestAppScraperWritesIconsInBatches(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(150)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(t.Context(), &fakeHost{icons: icons}, db,
		scraper.ScrapeOptions{Systems: []string{systemdefs.SystemAndroid}}, ch)
	var last scraper.ScrapeUpdate
	for u := range ch {
		last = u
	}
	require.NoError(t, last.FatalErr)
	require.Equal(t, 150, last.Matched)
	require.Equal(t, []int{100, 50}, db.batchSizes)
	require.Len(t, db.writes, 150)
}

// A cancelled run keeps the icons it already fetched, as it did when each was
// written on its own.
func TestAppScraperCancelKeepsQueuedIcons(t *testing.T) {
	t.Parallel()
	media, icons := manyApps(150)
	db := &batchAppScrapeDB{appScrapeDB: &appScrapeDB{media: media}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host := &cancellingHost{fakeHost: &fakeHost{icons: icons}, cancel: cancel, cancelAt: "com.example.game119"}
	ch := make(chan scraper.ScrapeUpdate, 64)
	go scrapeApps(ctx, host, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemAndroid}}, ch)
	var last scraper.ScrapeUpdate
	for u := range ch {
		last = u
	}
	require.ErrorIs(t, last.FatalErr, context.Canceled)
	// The 120th icon was fetched as the run was cancelled, so it is kept too.
	require.Equal(t, 120, last.Matched)
	require.Equal(t, []int{100, 20}, db.batchSizes)
	require.Len(t, db.writes, 120)
}

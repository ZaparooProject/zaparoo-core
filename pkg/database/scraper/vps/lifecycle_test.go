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

package vps

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScrapeCompletedRowsStayDone runs the scraper against a real MediaDB:
// a match and a miss are both marked done, a second run looks at neither,
// and a forced run looks at both again.
func TestScrapeCompletedRowsStayDone(t *testing.T) {
	t.Parallel()
	db, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	scantest.IndexScanResults(t, db, systemdefs.SystemPinball, database.ScanReconcileOpts{},
		platforms.ScanResult{Path: "/pinball/Attack from Mars (Bally 1995).vpx"},
		platforms.ScanResult{Path: "/pinball/Nothing.vpx"})
	h := newHarness(t, afmJSON)

	first := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, first.FatalErr)
	assert.Equal(t, 2, first.Processed)
	assert.Equal(t, 1, first.Matched)

	rows, err := db.GetMediaBySystemID(systemdefs.SystemPinball)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	ids := make([]int64, 0, len(rows))
	var afm int64
	for i := range rows {
		ids = append(ids, rows[i].DBID)
		if rows[i].Path == "/pinball/Attack from Mars (Bally 1995).vpx" {
			afm = rows[i].DBID
		}
	}
	require.NotZero(t, afm)
	props, err := db.GetMediaPropertiesByMediaDBIDs(t.Context(), ids)
	require.NoError(t, err)
	got := propMap(props[afm])
	assert.Equal(t, "afm1", got[vpsIDProperty])
	assert.Contains(t, got, tags.PropertyTypeTag(tags.TagPropertyImageMarquee))
	images := len(h.srv.calls(imgPath + "/"))

	second := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, second.FatalErr)
	assert.Zero(t, second.Total, "both rows are done")
	assert.Len(t, h.srv.calls(imgPath+"/"), images)

	forced := h.scrape(t, db, scraper.ScrapeOptions{Force: true})
	require.NoError(t, forced.FatalErr)
	assert.Equal(t, 2, forced.Processed)
	assert.Equal(t, 1, forced.Matched)
}

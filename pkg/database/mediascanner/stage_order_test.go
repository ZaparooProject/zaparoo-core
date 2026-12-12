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
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// stageRecordingDB records the order media paths are staged in.
type stageRecordingDB struct {
	database.MediaDBI
	staged []string
}

func (d *stageRecordingDB) StageScannedMedia(media *database.ScanStagedMedia) error {
	d.staged = append(d.staged, media.Path)
	return d.MediaDBI.StageScannedMedia(media) //nolint:wrapcheck // passthrough
}

// A system's files are staged in path order whatever order its sources listed
// them in: the stage is keyed by path, and an archive's members arrive in the
// archive's own order.
func TestStagesFilesInPathOrder(t *testing.T) {
	cfg, err := testhelpers.NewTestConfig(testhelpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	listed := []string{"catalog://1/zeta", "catalog://1/alpha", "catalog://1/mu", "catalog://1/beta"}
	launchers := []platforms.Launcher{{
		ID: "catalog", SystemID: systemdefs.SystemNES,
		SkipFilesystemScan: true, Schemes: []string{"catalog"},
		Scanner: func(
			context.Context, *config.Instance, string, []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			results := make([]platforms.ScanResult, 0, len(listed))
			for _, path := range listed {
				results = append(results, platforms.ScanResult{Path: path, Name: path})
			}
			return results, nil
		},
	}}
	pl := mocks.NewMockPlatform()
	pl.On("ID").Return("test")
	pl.On("Settings").Return(platforms.Settings{})
	pl.On("RootDirs", mock.Anything).Return([]string{})
	pl.On("Launchers", mock.Anything).Return(launchers)
	db, cleanup := testhelpers.NewTestDatabase(t)
	defer cleanup()
	recorder := &stageRecordingDB{MediaDBI: db.MediaDB}
	db.MediaDB = recorder
	testLauncherCacheMutex.Lock()
	previous := helpers.GlobalLauncherCache
	cache := &helpers.LauncherCache{}
	cache.InitializeFromSlice(launchers)
	helpers.GlobalLauncherCache = cache
	defer func() { helpers.GlobalLauncherCache = previous; testLauncherCacheMutex.Unlock() }()

	indexed, err := NewNamesIndex(t.Context(), pl, cfg, []systemdefs.System{{ID: systemdefs.SystemNES}},
		db, func(IndexStatus) {}, nil)
	require.NoError(t, err)
	require.Equal(t, len(listed), indexed)

	want := slices.Clone(listed)
	slices.Sort(want)
	require.Equal(t, want, recorder.staged)
}

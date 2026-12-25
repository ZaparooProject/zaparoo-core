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

package helpers

import (
	"context"
	"os"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCombineLaunchersDerivesFromBase(t *testing.T) {
	t.Parallel()

	var launched []string
	var checked string
	builtIn := []platforms.Launcher{
		{
			ID: "Nintendo64", SystemID: "Nintendo64", Groups: []string{"Stock"},
			Folders: []string{"N64"}, Extensions: []string{".z64"},
			Scanner: func(
				context.Context, *config.Instance, string, []platforms.ScanResult,
			) ([]platforms.ScanResult, error) {
				return nil, nil
			},
			Launch: func(_ *config.Instance, _ string, opts *platforms.LaunchOptions) (*os.Process, error) {
				var loadPath string
				if opts != nil {
					loadPath = opts.LoadPath
				}
				launched = append(launched, loadPath)
				if loadPath != "" {
					assert.Equal(t, "Nintendo64", opts.LoadPathSystemID)
				}
				return nil, nil //nolint:nilnil // no process to track
			},
			LoadPathAvailability: func(_ *config.Instance, loadPath string) error {
				checked = loadPath
				return nil
			},
		},
		{ID: "Fixed", SystemID: "Nintendo64"},
	}
	custom := []platforms.Launcher{
		{ID: "Turbo", BaseID: "nintendo64", LoadPath: "_Other/N64_94MHz", Groups: []string{"Mine"}},
		{ID: "NoSuchBase", BaseID: "Missing", LoadPath: "_Other/X"},
		{ID: "Unswappable", BaseID: "Fixed", LoadPath: "_Other/X"},
		{ID: "Chained", BaseID: "Turbo", LoadPath: "_Other/X"},
		{ID: "Script", SystemID: "Nintendo64"},
	}

	combined := CombineParsedLaunchers(custom, builtIn)

	ids := make([]string, 0, len(combined))
	for i := range combined {
		ids = append(ids, combined[i].ID)
	}
	require.Equal(t, []string{"Script", "Nintendo64", "Fixed", "Turbo"}, ids)

	derived := combined[3]
	assert.Equal(t, "Nintendo64", derived.BaseID)
	assert.Equal(t, "Nintendo64", derived.SystemID)
	assert.Equal(t, []string{"Stock", "Mine"}, derived.Groups)
	assert.Equal(t, []string{".z64"}, derived.Extensions)
	assert.True(t, derived.ExplicitOnly, "a derived launcher must never be picked by path")
	assert.True(t, derived.SkipFilesystemScan)
	assert.Nil(t, derived.Scanner)

	require.NoError(t, derived.Availability(nil))
	assert.Equal(t, "_Other/N64_94MHz", checked)

	opts := &platforms.LaunchOptions{}
	_, err := derived.Launch(nil, "game.z64", opts)
	require.NoError(t, err)
	_, err = derived.Launch(nil, "game.z64", nil)
	require.NoError(t, err)
	_, err = combined[1].Launch(nil, "game.z64", opts)
	require.NoError(t, err)
	assert.Equal(t, []string{"_Other/N64_94MHz", "_Other/N64_94MHz", ""}, launched)
}

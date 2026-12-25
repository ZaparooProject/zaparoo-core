//go:build linux && !android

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

package cores

import (
	"testing"

	testinghelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolvePrefersLaunchLoadPath(t *testing.T) {
	t.Parallel()

	cache := &RBFCache{}
	cache.BuildFromRBFs([]RBFInfo{
		{Filename: "N64.rbf", ShortName: "N64", MglName: "_Console/N64"},
		{Filename: "N64_LLAPI.rbf", ShortName: "N64_LLAPI", MglName: "_LLAPI/N64_LLAPI"},
		{Filename: "N64_94MHz.rbf", ShortName: "N64_94MHz", MglName: "_Other/N64_94MHz"},
	})
	cfg, err := testinghelpers.NewTestConfig(testinghelpers.NewMemoryFS(), t.TempDir())
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(`
[[launchers.default]]
launcher = "Nintendo64"
load_path = "_LLAPI/N64_LLAPI"
`))

	info, err := cache.Resolve(cfg, &Core{ID: "Nintendo64", LoadPath: "_Other/N64_94MHz"})
	require.NoError(t, err)
	assert.Equal(t, "_Other/N64_94MHz", info.MglName)

	_, err = cache.Resolve(cfg, &Core{ID: "Nintendo64", LoadPath: "_Other/Missing"})
	require.Error(t, err, "a missing replacement core must not fall back")
}

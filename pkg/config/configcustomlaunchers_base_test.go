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

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCustomLauncher_Base(t *testing.T) {
	t.Parallel()

	entry := LaunchersCustom{
		ID: "N64Turbo", Base: "Nintendo64", LoadPath: "_Other/N64_94MHz", Groups: []string{"Turbo"},
	}
	require.NoError(t, validateCustomLauncher(&entry))
	assert.Equal(t, CustomLauncherKindLauncher, entry.Kind)
	assert.Empty(t, entry.Backend)

	tests := map[string]func(*LaunchersCustom){
		"no load_path":       func(e *LaunchersCustom) { e.LoadPath = "" },
		"escaping load_path": func(e *LaunchersCustom) { e.LoadPath = "../N64" },
		"rbf extension":      func(e *LaunchersCustom) { e.LoadPath = "_Other/N64.rbf" },
		"padded base":        func(e *LaunchersCustom) { e.Base = " Nintendo64" },
		"system":             func(e *LaunchersCustom) { e.System = "Nintendo64" },
		"execute":            func(e *LaunchersCustom) { e.Execute = "run" },
		"backend":            func(e *LaunchersCustom) { e.Backend = CustomLauncherBackendMisterCore },
		"media_dirs":         func(e *LaunchersCustom) { e.MediaDirs = []string{"N64"} },
		"virtual system":     func(e *LaunchersCustom) { e.Kind = CustomLauncherKindVirtualSystem },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			invalid := LaunchersCustom{ID: "N64Turbo", Base: "Nintendo64", LoadPath: "_Other/N64_94MHz"}
			mutate(&invalid)
			assert.Error(t, validateCustomLauncher(&invalid))
		})
	}
}

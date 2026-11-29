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

package advargs

import (
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func BenchmarkParse_GlobalArgs(b *testing.B) {
	b.ReportAllocs()
	raw := map[string]string{}
	for b.Loop() {
		var args zapscript.GlobalArgs
		_ = Parse(raw, &args, nil)
	}
}

func BenchmarkParse_LaunchArgs(b *testing.B) {
	b.ReportAllocs()
	ctx := NewParseContext([]string{"steam", "retroarch", "mister"})
	raw := map[string]string{
		"launcher": "steam",
		"system":   "NES",
		"action":   "run",
		"tags":     "genre:rpg,region:usa",
	}
	for b.Loop() {
		var args zapscript.LaunchRandomArgs
		_ = Parse(raw, &args, ctx)
	}
}

func BenchmarkParse_LaunchSearchArgs(b *testing.B) {
	b.ReportAllocs()
	ctx := NewParseContext([]string{"steam", "retroarch", "mister", "dolphin", "pcsx2"})
	raw := map[string]string{
		"launcher": "retroarch",
		"action":   "details",
		"tags":     "genre:rpg,region:usa,players:2",
	}
	for b.Loop() {
		var args zapscript.LaunchSearchArgs
		_ = Parse(raw, &args, ctx)
	}
}

func TestParse_GlobalArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		raw      map[string]string
		wantWhen string
		wantErr  bool
	}{
		{
			name:     "empty args",
			raw:      map[string]string{},
			wantWhen: "",
			wantErr:  false,
		},
		{
			name:     "when arg set",
			raw:      map[string]string{"when": "true"},
			wantWhen: "true",
			wantErr:  false,
		},
		{
			name:     "when arg with expression result",
			raw:      map[string]string{"when": "1"},
			wantWhen: "1",
			wantErr:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.GlobalArgs
			err := Parse(tt.raw, &args, nil)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantWhen, args.When)
		})
	}
}

func TestParse_LaunchRandomArgs(t *testing.T) {
	t.Parallel()

	ctx := NewParseContext([]string{"steam", "retroarch", "mister"})

	tests := []struct {
		raw        map[string]string
		check      func(t *testing.T, args *zapscript.LaunchRandomArgs)
		name       string
		errContain string
		wantErr    bool
	}{
		{
			name:    "empty args",
			raw:     map[string]string{},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				assert.Empty(t, args.Launcher)
				assert.Empty(t, args.Action)
				assert.Nil(t, args.Tags)
			},
		},
		{
			name:    "valid launcher",
			raw:     map[string]string{"launcher": "steam"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				assert.Equal(t, "steam", args.Launcher)
			},
		},
		{
			name:       "invalid launcher",
			raw:        map[string]string{"launcher": "nonexistent"},
			wantErr:    true,
			errContain: "launcher",
		},
		{
			name:    "valid action run",
			raw:     map[string]string{"action": "run"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				assert.Equal(t, "run", args.Action)
			},
		},
		{
			name:    "valid action details",
			raw:     map[string]string{"action": "details"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				assert.Equal(t, "details", args.Action)
			},
		},
		{
			name:       "invalid action",
			raw:        map[string]string{"action": "invalid"},
			wantErr:    true,
			errContain: "action must be one of",
		},
		{
			name:    "valid tags",
			raw:     map[string]string{"tags": "region:usa,type:game"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				require.Len(t, args.Tags, 2)
				assert.Equal(t, "region", args.Tags[0].Type)
				assert.Equal(t, "usa", args.Tags[0].Value)
			},
		},
		{
			name:       "invalid tags format",
			raw:        map[string]string{"tags": "invalid_format"},
			wantErr:    true,
			errContain: "invalid tags format",
		},
		{
			// The global args are embedded and read from the same keys.
			name:    "global args",
			raw:     map[string]string{"when": "true", "credits": "", "launcher": "steam"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchRandomArgs) {
				assert.Equal(t, "true", args.When)
				assert.Empty(t, args.Credits)
				assert.Equal(t, "steam", args.Launcher)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.LaunchRandomArgs
			err := Parse(tt.raw, &args, ctx)

			if tt.wantErr {
				require.Error(t, err)
				if tt.errContain != "" {
					assert.Contains(t, err.Error(), tt.errContain)
				}
				return
			}

			require.NoError(t, err)
			if tt.check != nil {
				tt.check(t, &args)
			}
		})
	}
}

func TestParse_InvalidLauncherIsTyped(t *testing.T) {
	t.Parallel()
	var args zapscript.LaunchRandomArgs

	err := Parse(map[string]string{"launcher": "N64"}, &args, NewParseContext([]string{"mister"}))

	require.ErrorIs(t, err, ErrInvalidArguments)
	assert.Contains(t, err.Error(), `launcher "N64" not found`)
}

func TestParse_LaunchArgs(t *testing.T) {
	t.Parallel()

	ctx := NewParseContext([]string{"steam"})

	tests := []struct {
		raw        map[string]string
		check      func(t *testing.T, args *zapscript.LaunchArgs)
		name       string
		errContain string
		wantErr    bool
	}{
		{
			name: "all fields",
			raw: map[string]string{
				"launcher": "steam", "system": "snes", "action": "run",
				"name": "test", "pre_notice": "notice",
			},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchArgs) {
				assert.Equal(t, "steam", args.Launcher)
				assert.Equal(t, "snes", args.System)
				assert.Equal(t, "run", args.Action)
				assert.Equal(t, "test", args.Name)
				assert.Equal(t, "notice", args.PreNotice)
			},
		},
		{
			name:       "invalid system",
			raw:        map[string]string{"system": "nonexistent_system_xyz"},
			wantErr:    true,
			errContain: "system",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.LaunchArgs
			err := Parse(tt.raw, &args, ctx)

			if tt.wantErr {
				require.Error(t, err)
				if tt.errContain != "" {
					assert.Contains(t, err.Error(), tt.errContain)
				}
				return
			}

			require.NoError(t, err)
			if tt.check != nil {
				tt.check(t, &args)
			}
		})
	}
}

func TestParse_PlaylistArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw        map[string]string
		name       string
		errContain string
		wantMode   string
		wantErr    bool
	}{
		{
			name:     "empty mode",
			raw:      map[string]string{},
			wantErr:  false,
			wantMode: "",
		},
		{
			name:     "shuffle mode",
			raw:      map[string]string{"mode": "shuffle"},
			wantErr:  false,
			wantMode: "shuffle",
		},
		{
			name:       "invalid mode",
			raw:        map[string]string{"mode": "random"},
			wantErr:    true,
			errContain: "mode must be one of",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.PlaylistArgs
			err := Parse(tt.raw, &args, nil)

			if tt.wantErr {
				require.Error(t, err)
				if tt.errContain != "" {
					assert.Contains(t, err.Error(), tt.errContain)
				}
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, args.Mode)
		})
	}
}

func TestParse_TagFiltersDecoding(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		tagsStr  string
		wantTags []zapscript.TagFilter
		wantErr  bool
		wantNil  bool
	}{
		{
			name:    "empty tags",
			tagsStr: "",
			wantErr: false,
			wantNil: true, // nil when not specified
		},
		{
			name:    "single tag",
			tagsStr: "region:usa",
			wantErr: false,
			wantTags: []zapscript.TagFilter{
				{Type: "region", Value: "usa", Operator: zapscript.TagOperatorAND},
			},
		},
		{
			name:    "multiple tags",
			tagsStr: "region:usa,type:game",
			wantErr: false,
			wantTags: []zapscript.TagFilter{
				{Type: "region", Value: "usa", Operator: zapscript.TagOperatorAND},
				{Type: "type", Value: "game", Operator: zapscript.TagOperatorAND},
			},
		},
		{
			// "+" prefix means AND (same as no prefix), "~" is OR
			name:    "tag with explicit AND prefix",
			tagsStr: "+region:usa",
			wantErr: false,
			wantTags: []zapscript.TagFilter{
				{Type: "region", Value: "usa", Operator: zapscript.TagOperatorAND},
			},
		},
		{
			name:    "tag with OR operator (tilde prefix)",
			tagsStr: "~region:usa",
			wantErr: false,
			wantTags: []zapscript.TagFilter{
				{Type: "region", Value: "usa", Operator: zapscript.TagOperatorOR},
			},
		},
		{
			name:    "tag with NOT operator",
			tagsStr: "-region:usa",
			wantErr: false,
			wantTags: []zapscript.TagFilter{
				{Type: "region", Value: "usa", Operator: zapscript.TagOperatorNOT},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw := map[string]string{}
			if tt.tagsStr != "" {
				raw["tags"] = tt.tagsStr
			}

			var args zapscript.LaunchRandomArgs
			err := Parse(raw, &args, nil)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			if tt.wantNil {
				assert.Nil(t, args.Tags)
			} else {
				assert.Equal(t, tt.wantTags, args.Tags)
			}
		})
	}
}

func TestParser_NewParser(t *testing.T) {
	t.Parallel()

	p := NewParser()
	require.NotNil(t, p)
	require.NotNil(t, p.validate)

	// Verify can parse successfully
	var args zapscript.GlobalArgs
	err := p.Parse(map[string]string{"when": "true"}, &args, nil)
	require.NoError(t, err)
	assert.Equal(t, "true", args.When)
}

func TestParseContext(t *testing.T) {
	t.Parallel()

	launchers := []string{"steam", "retroarch"}
	ctx := NewParseContext(launchers)

	assert.Equal(t, launchers, ctx.LauncherIDs)
}

func TestParse_LauncherValidation_CaseInsensitive(t *testing.T) {
	t.Parallel()

	// Launcher IDs are case-insensitive
	ctx := NewParseContext([]string{"Steam", "RetroArch"})

	tests := []struct {
		name     string
		launcher string
		wantErr  bool
	}{
		{name: "exact case match", launcher: "Steam", wantErr: false},
		{name: "lowercase match", launcher: "steam", wantErr: false},
		{name: "uppercase match", launcher: "STEAM", wantErr: false},
		{name: "mixed case match", launcher: "sTeAm", wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.LaunchRandomArgs
			err := Parse(map[string]string{"launcher": tt.launcher}, &args, ctx)

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.launcher, args.Launcher)
			}
		})
	}
}

func TestParse_LauncherValidation_NilContext(t *testing.T) {
	t.Parallel()

	// When no context is provided, launcher validation passes through
	// (will fail at runtime if invalid, but allows parsing to succeed)
	var args zapscript.LaunchRandomArgs
	err := Parse(map[string]string{"launcher": "any_launcher"}, &args, nil)

	require.NoError(t, err)
	assert.Equal(t, "any_launcher", args.Launcher)
}

func TestParse_UnknownArgument(t *testing.T) {
	t.Parallel()

	// Unknown arguments should fail with ErrorUnused
	var args zapscript.GlobalArgs
	err := Parse(map[string]string{"unknown_key": "value"}, &args, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to decode")
}

func TestParse_MisterScriptArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		raw        map[string]string
		wantHidden string
		wantErr    bool
	}{
		{
			name:       "empty hidden",
			raw:        map[string]string{},
			wantHidden: "",
			wantErr:    false,
		},
		{
			name:       "hidden true",
			raw:        map[string]string{"hidden": "true"},
			wantHidden: "true",
			wantErr:    false,
		},
		{
			name:       "hidden yes",
			raw:        map[string]string{"hidden": "yes"},
			wantHidden: "yes",
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.MisterScriptArgs
			err := Parse(tt.raw, &args, nil)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantHidden, args.Hidden)
		})
	}
}

// TestParse_LaunchTitleArgs_Action is a regression test for GitHub Issue 462.
// Before the fix, LaunchTitleArgs was missing the Action field, which caused
// parsing to fail with "unknown key" when using ?action=details with title format.
// Example: @PC/UFO 50?action=details would fail to parse.
func TestParse_LaunchTitleArgs_Action(t *testing.T) {
	t.Parallel()

	ctx := NewParseContext([]string{"Steam", "RetroArch"})

	tests := []struct {
		raw        map[string]string
		check      func(t *testing.T, args *zapscript.LaunchTitleArgs)
		name       string
		errContain string
		wantErr    bool
	}{
		{
			name:    "empty args",
			raw:     map[string]string{},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchTitleArgs) {
				assert.Empty(t, args.Launcher)
				assert.Empty(t, args.Action)
				assert.Nil(t, args.Tags)
			},
		},
		{
			// This is the exact scenario from GitHub Issue 462
			name:    "action=details (regression test for GH-462)",
			raw:     map[string]string{"action": "details"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchTitleArgs) {
				assert.Equal(t, "details", args.Action)
			},
		},
		{
			name:    "action=run",
			raw:     map[string]string{"action": "run"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchTitleArgs) {
				assert.Equal(t, "run", args.Action)
			},
		},
		{
			name:       "invalid action value",
			raw:        map[string]string{"action": "invalid"},
			wantErr:    true,
			errContain: "action must be one of",
		},
		{
			name:    "launcher with action",
			raw:     map[string]string{"launcher": "Steam", "action": "details"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchTitleArgs) {
				assert.Equal(t, "Steam", args.Launcher)
				assert.Equal(t, "details", args.Action)
			},
		},
		{
			name:    "all fields combined",
			raw:     map[string]string{"launcher": "Steam", "action": "details", "tags": "region:usa"},
			wantErr: false,
			check: func(t *testing.T, args *zapscript.LaunchTitleArgs) {
				assert.Equal(t, "Steam", args.Launcher)
				assert.Equal(t, "details", args.Action)
				require.Len(t, args.Tags, 1)
				assert.Equal(t, "region", args.Tags[0].Type)
				assert.Equal(t, "usa", args.Tags[0].Value)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var args zapscript.LaunchTitleArgs
			err := Parse(tt.raw, &args, ctx)

			if tt.wantErr {
				require.Error(t, err)
				if tt.errContain != "" {
					assert.Contains(t, err.Error(), tt.errContain)
				}
				return
			}

			require.NoError(t, err)
			if tt.check != nil {
				tt.check(t, &args)
			}
		})
	}
}

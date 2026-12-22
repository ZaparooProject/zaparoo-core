//go:build (linux && !android) || windows

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package steamtracker

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fixtures"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Steam reports a running shortcut by its 32-bit shortcut App ID on Linux
// and Windows; the lookup must name it with the path the library scan uses.
func TestLookupGameResolvesShortcut(t *testing.T) {
	t.Parallel()

	if strconv.IntSize < 64 {
		t.Skip("the trackers represent App IDs as int")
	}
	fs := afero.NewMemMapFs()
	steamRoot := filepath.Join(string(filepath.Separator), "steam")
	path := filepath.Join(steamRoot, "userdata", "123", "config", "shortcuts.vdf")
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, afero.WriteFile(fs, path, fixtures.BuildShortcutsVDF([]fixtures.TestShortcut{{
		AppID: 3134719973, AppName: "Shortcut Game", Exe: `"C:\Windows\System32\notepad.exe"`,
	}}), 0o600))

	name, mediaPath := lookupGame(steamRoot, steam.NewShortcutLookup(fs), 3134719973)

	assert.Equal(t, "Shortcut Game", name)
	assert.Equal(t, "steam://13463519766186557440/Shortcut%20Game", mediaPath)
}

func TestMediaChangedSince(t *testing.T) {
	t.Parallel()

	first := &models.ActiveMedia{Path: "steam://1/First"}
	enriched := &models.ActiveMedia{Path: "steam://1/First", MediaID: 7}
	second := &models.ActiveMedia{Path: "steam://2/Second"}

	assert.False(t, mediaChangedSince(nil, nil))
	assert.False(t, mediaChangedSince(first, nil), "media that ended is not newer")
	assert.False(t, mediaChangedSince(first, enriched), "the same media replaced in place is not newer")
	assert.True(t, mediaChangedSince(nil, first))
	assert.True(t, mediaChangedSince(first, second))
}

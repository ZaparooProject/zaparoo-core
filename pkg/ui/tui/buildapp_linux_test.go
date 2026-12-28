//go:build linux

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

package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScreenGlyphsAtUnknownWhenNotAConsole(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	notConsole := filepath.Join(dir, "tty")
	require.NoError(t, os.WriteFile(notConsole, nil, 0o600))
	missing := filepath.Join(dir, "missing")

	// A controlling terminal that is not a text console is a terminal
	// emulator, whose font is unknown.
	assert.Nil(t, screenGlyphsAt(notConsole, missing))
	// With no controlling terminal, the fallback console is probed instead.
	assert.Nil(t, screenGlyphsAt(missing, notConsole))
	assert.Nil(t, screenGlyphsAt(missing, missing))
}

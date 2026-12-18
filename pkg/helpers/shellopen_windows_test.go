//go:build windows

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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// A batch file whose folder and name hold cmd.exe syntax must run as that one
// file. Through "cmd /c <path>" the & split it into two commands.
func TestShellOpenRunsBatchWithShellSyntaxInPath(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "Tom & Jerry")
	require.NoError(t, os.Mkdir(dir, 0o750))
	marker := filepath.Join(dir, "ran.txt")
	script := filepath.Join(dir, "run & stop.bat")
	require.NoError(t, os.WriteFile(script, []byte("@echo ran> \"%~dp0ran.txt\"\r\n"), 0o600))

	require.NoError(t, ShellOpen(script, dir, windows.SW_HIDE))

	assert.Eventually(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
}

func TestShellOpenRejectsNUL(t *testing.T) {
	t.Parallel()
	require.Error(t, ShellOpen("https://example.com/\x00calc", "", windows.SW_SHOWNORMAL))
}

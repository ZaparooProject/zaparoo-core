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

package macapp

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testExe = "/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core"

func newTestLoginItem(fs afero.Fs, exe string) *LoginItem {
	return &LoginItem{Fs: fs, Home: "/Users/a", Exe: exe, DataDir: "/Users/a/data"}
}

type plistItem struct {
	XMLName xml.Name
	Value   string   `xml:",chardata"`
	Strings []string `xml:"string"`
}

type plistDict struct {
	Items []plistItem `xml:",any"`
}

type plistDoc struct {
	Dict plistDict `xml:"dict"`
}

// plistArgs decodes the label and ProgramArguments out of a LaunchAgent plist.
func plistArgs(t *testing.T, body []byte) (label string, args []string) {
	t.Helper()
	var doc plistDoc
	require.NoError(t, xml.Unmarshal(body, &doc))
	items := doc.Dict.Items
	for i := 0; i+1 < len(items); i++ {
		if items[i].XMLName.Local != "key" {
			continue
		}
		switch items[i].Value {
		case "Label":
			label = items[i+1].Value
		case "ProgramArguments":
			args = items[i+1].Strings
		}
	}
	return label, args
}

func TestLaunchAgentPlist_EscapesPath(t *testing.T) {
	t.Parallel()

	exe := "/Users/a & b/Applications/<Z>.app/Contents/MacOS/Zaparoo Core"
	body, err := LaunchAgentPlist(exe)
	require.NoError(t, err)

	label, args := plistArgs(t, body)
	assert.Equal(t, BundleID, label)
	assert.Equal(t, []string{exe, "-gui"}, args)
	assert.Contains(t, string(body), "<key>RunAtLoad</key>\n\t<true/>")
	assert.Contains(t, string(body), "<key>KeepAlive</key>\n\t<false/>")
	assert.Contains(t, string(body), "<string>Aqua</string>")
}

func TestLoginItem_Toggle(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	l := newTestLoginItem(fs, testExe)
	assert.Equal(t, filepath.Join(l.Home, "Library", "LaunchAgents", "org.zaparoo.core.plist"), l.PlistPath())

	on, err := l.Enabled()
	require.NoError(t, err)
	assert.False(t, on)

	require.NoError(t, l.SetEnabled(true))
	on, err = l.Enabled()
	require.NoError(t, err)
	assert.True(t, on)
	body, err := afero.ReadFile(fs, l.PlistPath())
	require.NoError(t, err)
	_, args := plistArgs(t, body)
	assert.Equal(t, []string{testExe, "-gui"}, args)

	require.NoError(t, l.SetEnabled(false))
	on, err = l.Enabled()
	require.NoError(t, err)
	assert.False(t, on)

	require.NoError(t, l.SetEnabled(false), "turning off twice is not an error")
}

func TestLoginItem_SetEnabledNeedsExe(t *testing.T) {
	t.Parallel()

	l := newTestLoginItem(afero.NewMemMapFs(), "")
	require.Error(t, l.SetEnabled(true))
	require.NoError(t, l.SetEnabled(false))
}

func TestLoginItem_SyncEnablesOnce(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	l := newTestLoginItem(fs, testExe)

	require.NoError(t, l.Sync())
	on, err := l.Enabled()
	require.NoError(t, err)
	assert.True(t, on, "first run turns the login item on")

	require.NoError(t, l.SetEnabled(false))
	require.NoError(t, l.Sync())
	on, err = l.Enabled()
	require.NoError(t, err)
	assert.False(t, on, "a login item the user turned off stays off")
}

func TestLoginItem_SyncRepointsMovedApp(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	require.NoError(t, newTestLoginItem(fs, testExe).Sync())

	moved := "/Users/a/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core"
	l := newTestLoginItem(fs, moved)
	require.NoError(t, l.Sync())

	body, err := afero.ReadFile(fs, l.PlistPath())
	require.NoError(t, err)
	_, args := plistArgs(t, body)
	assert.Equal(t, []string{moved, "-gui"}, args)
}

func TestLoginItem_SyncLeavesMatchingPlist(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	l := newTestLoginItem(fs, testExe)
	require.NoError(t, l.Sync())

	ro := newTestLoginItem(afero.NewReadOnlyFs(fs), testExe)
	require.NoError(t, ro.Sync(), "an up to date plist is not rewritten")
}

// failingDirFs refuses to create files inside dir.
type failingDirFs struct {
	afero.Fs
	dir string
}

func (f failingDirFs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	if flag&os.O_CREATE != 0 && filepath.Dir(name) == filepath.Clean(f.dir) {
		return nil, os.ErrPermission
	}
	return f.Fs.OpenFile(name, flag, perm) //nolint:wrapcheck // Test passthrough.
}

func TestLoginItem_SyncLeavesItemOffWhenMarkerFails(t *testing.T) {
	t.Parallel()

	mem := afero.NewMemMapFs()
	l := newTestLoginItem(mem, testExe)
	l.Fs = failingDirFs{Fs: mem, dir: l.DataDir}

	require.Error(t, l.Sync())
	on, err := l.Enabled()
	require.NoError(t, err)
	assert.False(t, on, "without a recorded first run the item is not turned on")
}

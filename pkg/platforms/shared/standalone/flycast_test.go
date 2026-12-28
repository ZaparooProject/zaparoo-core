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

package standalone

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cardTestRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "root")
}

func TestFlycastWindowsDirs(t *testing.T) {
	t.Parallel()

	dir := cardTestRoot(t)
	dirs := FlycastWindowsDirs(filepath.Join(dir, "flycast.exe"))
	assert.Equal(t, FlycastDirs{Config: dir, Data: filepath.Join(dir, "data")}, dirs)
}

func TestFlycastXDGDirs(t *testing.T) {
	t.Parallel()

	home := cardTestRoot(t)
	dirs := FlycastXDGDirs(home, func(string) string { return "" })
	assert.Equal(t, FlycastDirs{
		Config: filepath.Join(home, ".config", "flycast"),
		Data:   filepath.Join(home, ".local", "share", "flycast"),
	}, dirs)

	custom := cardTestRoot(t)
	env := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(custom, "cfg"),
		"XDG_DATA_HOME":   filepath.Join(custom, "data"),
	}
	dirs = FlycastXDGDirs(home, func(key string) string { return env[key] })
	assert.Equal(t, FlycastDirs{
		Config: filepath.Join(custom, "cfg", "flycast"),
		Data:   filepath.Join(custom, "data", "flycast"),
	}, dirs)
}

func TestFlycastFlatpakDirs(t *testing.T) {
	t.Parallel()

	home := cardTestRoot(t)
	app := filepath.Join(home, ".var", "app", FlycastFlatpakID)
	assert.Equal(t, FlycastDirs{
		Config: filepath.Join(app, "config", "flycast"),
		Data:   filepath.Join(app, "data", "flycast"),
	}, FlycastFlatpakDirs(home))
}

func TestFlycastCardRoot(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	dirs := FlycastDirs{Config: filepath.Join(root, "cfg"), Data: filepath.Join(root, "data")}
	savePath := filepath.Join(root, "saves")

	tests := []struct {
		name    string
		config  string
		want    string
		wantErr bool
		noFile  bool
	}{
		{name: "no config file", noFile: true, want: dirs.Data},
		{name: "no save path", config: "[config]\nDreamcast.Broadcast = 0\n", want: dirs.Data},
		{name: "empty save path", config: "[config]\nDreamcast.SavePath = \n", want: dirs.Data},
		{
			name: "save path",
			config: "; comment\n[window]\nDreamcast.SavePath = /elsewhere\n[config]\nDreamcast.SavePath = " +
				savePath + "\n",
			want: savePath,
		},
		{
			name:   "save path in another section",
			config: "[input]\nDreamcast.SavePath = " + savePath + "\n",
			want:   dirs.Data,
		},
		{name: "relative save path", config: "[config]\nDreamcast.SavePath = saves\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			if !tt.noFile {
				require.NoError(t, afero.WriteFile(fs, filepath.Join(dirs.Config, "emu.cfg"), []byte(tt.config), 0o600))
			}
			got, err := FlycastCardRoot(fs, dirs)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFlycastArcadeCards(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	dirs := FlycastDirs{Config: filepath.Join(root, "cfg"), Data: filepath.Join(root, "data")}
	known := func() (FlycastDirs, bool) { return dirs, true }
	fs := afero.NewMemMapFs()
	hook := FlycastArcadeCards(fs, systemdefs.SystemNAOMI, known)

	target, ok, err := hook(nil, "roms/naomi/initdexp.zip")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "initiald", target.Family.ID)
	assert.Equal(t, FlycastInsertHint, target.InsertHint)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(dirs.Data, "initdexp.zip.card")},
	}, target.Files)

	target, ok, err = hook(nil, "roms/naomi/vf4tuned.zip")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, FlycastInsertHint, target.InsertHint)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(dirs.Data, "vf4tuned.zip-p1.card"), Seat: 0},
		{Path: filepath.Join(dirs.Data, "vf4tuned.zip-p2.card"), Seat: 1},
	}, target.Files)

	_, ok, err = hook(nil, "roms/naomi/mvsc2.zip")
	require.NoError(t, err)
	assert.False(t, ok, "game without cards")

	unknown := FlycastArcadeCards(fs, systemdefs.SystemNAOMI, func() (FlycastDirs, bool) {
		return FlycastDirs{}, false
	})
	_, ok, err = unknown(nil, "roms/naomi/initdexp.zip")
	require.NoError(t, err)
	assert.False(t, ok, "unknown install folders")
}

func TestFlycastArcadeCardsUsesSavePath(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	dirs := FlycastDirs{Config: filepath.Join(root, "cfg"), Data: filepath.Join(root, "data")}
	savePath := filepath.Join(root, "saves")
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(dirs.Config, "emu.cfg"),
		[]byte("[config]\nDreamcast.SavePath = "+savePath+"\n"), 0o600))

	hook := FlycastArcadeCards(fs, systemdefs.SystemNAOMI, func() (FlycastDirs, bool) { return dirs, true })
	target, ok, err := hook(nil, "roms/naomi/clubkrt.zip")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{{Path: filepath.Join(savePath, "clubkrt.zip.card")}}, target.Files)

	require.NoError(t, afero.WriteFile(fs, filepath.Join(dirs.Config, "emu.cfg"),
		[]byte("[config]\nDreamcast.SavePath = saves\n"), 0o600))
	// A card game whose card folder cannot be found must not start without
	// its card, so this is an error rather than no card support.
	_, ok, err = hook(nil, "roms/naomi/clubkrt.zip")
	require.Error(t, err, "relative save path")
	assert.False(t, ok)

	require.NoError(t, afero.WriteFile(fs, filepath.Join(dirs.Config, "emu.cfg"),
		[]byte("[config]\nDreamcast.SavePath = "+savePath+"\n"), 0o600))
	unreadable := errOpenFs{Fs: fs, path: filepath.Join(dirs.Config, "emu.cfg")}
	hook = FlycastArcadeCards(unreadable, systemdefs.SystemNAOMI, func() (FlycastDirs, bool) { return dirs, true })
	_, ok, err = hook(nil, "roms/naomi/clubkrt.zip")
	require.ErrorIs(t, err, os.ErrPermission, "unreadable emu.cfg")
	assert.False(t, ok)
}

// errOpenFs fails to open one file with a permission error.
type errOpenFs struct {
	afero.Fs
	path string
}

func (f errOpenFs) Open(name string) (afero.File, error) {
	if name == f.path {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
	}
	return f.Fs.Open(name) //nolint:wrapcheck // test double
}

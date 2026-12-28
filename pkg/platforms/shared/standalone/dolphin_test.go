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
	"encoding/binary"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// triforceImage builds the smallest raw disc image whose file table has a
// boot.id for the given game code.
func triforceImage(code string) []byte {
	const (
		fstOff  = 0x500
		bootOff = 0x1000
	)
	img := make([]byte, bootOff+0x61)
	names := []byte("boot.id\x00")
	const fstSize = 2*12 + 8
	binary.BigEndian.PutUint32(img[0x424:], fstOff)
	binary.BigEndian.PutUint32(img[0x428:], fstSize)
	fst := img[fstOff:]
	fst[0] = 1
	binary.BigEndian.PutUint32(fst[8:], 2)
	binary.BigEndian.PutUint32(fst[16:], bootOff)
	binary.BigEndian.PutUint32(fst[20:], 0x61)
	copy(fst[24:], names)
	boot := img[bootOff:]
	copy(boot, "BTID")
	copy(boot[0x32:], code)
	boot[0x60] = 'S'
	return img
}

func TestDolphinWindowsUserDir(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	exeDir := filepath.Join(root, "Dolphin")
	docs := filepath.Join(root, "Documents")
	appData := filepath.Join(root, "AppData")
	registered := filepath.Join(root, "Registered")

	tests := []struct {
		setup func(fs afero.Fs)
		name  string
		want  string
		env   DolphinWindowsEnv
	}{
		{
			name: "local user config",
			env:  DolphinWindowsEnv{LocalUserConfig: true, UserConfigPath: registered, AppData: appData},
			want: filepath.Join(exeDir, "User"),
		},
		{
			name: "portable.txt",
			setup: func(fs afero.Fs) {
				require.NoError(t, afero.WriteFile(fs, filepath.Join(exeDir, "portable.txt"), nil, 0o600))
			},
			env:  DolphinWindowsEnv{UserConfigPath: registered, AppData: appData},
			want: filepath.Join(exeDir, "User"),
		},
		{
			name: "registry path",
			env:  DolphinWindowsEnv{UserConfigPath: registered, Documents: docs, AppData: appData},
			want: registered,
		},
		{
			name: "old documents folder",
			setup: func(fs afero.Fs) {
				require.NoError(t, fs.MkdirAll(filepath.Join(docs, "Dolphin Emulator"), 0o750))
			},
			env:  DolphinWindowsEnv{Documents: docs, AppData: appData},
			want: filepath.Join(docs, "Dolphin Emulator"),
		},
		{
			name: "app data",
			env:  DolphinWindowsEnv{Documents: docs, AppData: appData},
			want: filepath.Join(appData, "Dolphin Emulator"),
		},
		{
			name: "nothing known",
			want: filepath.Join(exeDir, "User"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			if tt.setup != nil {
				tt.setup(fs)
			}
			env := tt.env
			env.FS = fs
			env.ExeDir = exeDir
			assert.Equal(t, tt.want, DolphinWindowsUserDir(&env))
		})
	}
}

func TestDolphinLinuxUserDir(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	home := filepath.Join(root, "home")
	exeDir := filepath.Join(root, "opt", "dolphin")
	override := filepath.Join(root, "override")
	dataHome := filepath.Join(root, "xdg")

	tests := []struct {
		setup  func(fs afero.Fs)
		env    map[string]string
		name   string
		exeDir string
		want   string
	}{
		{
			name: "portable.txt",
			setup: func(fs afero.Fs) {
				require.NoError(t, afero.WriteFile(fs, filepath.Join(exeDir, "portable.txt"), nil, 0o600))
			},
			exeDir: exeDir,
			env:    map[string]string{"DOLPHIN_EMU_USERPATH": override},
			want:   filepath.Join(exeDir, "user"),
		},
		{
			name: "environment override",
			setup: func(fs afero.Fs) {
				require.NoError(t, fs.MkdirAll(filepath.Join(home, ".dolphin-emu"), 0o750))
			},
			exeDir: exeDir,
			env:    map[string]string{"DOLPHIN_EMU_USERPATH": override},
			want:   override,
		},
		{
			name: "legacy folder",
			setup: func(fs afero.Fs) {
				require.NoError(t, fs.MkdirAll(filepath.Join(home, ".dolphin-emu"), 0o750))
			},
			want: filepath.Join(home, ".dolphin-emu"),
		},
		{
			name: "xdg data home",
			env:  map[string]string{"XDG_DATA_HOME": dataHome},
			want: filepath.Join(dataHome, "dolphin-emu"),
		},
		{
			name: "relative xdg data home",
			env:  map[string]string{"XDG_DATA_HOME": "relative"},
			want: filepath.Join(home, ".local", "share", "dolphin-emu"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			if tt.setup != nil {
				tt.setup(fs)
			}
			got := DolphinLinuxUserDir(fs, tt.exeDir, home, func(key string) string { return tt.env[key] })
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDolphinFlatpakUserDir(t *testing.T) {
	t.Parallel()

	home := cardTestRoot(t)
	assert.Equal(t,
		filepath.Join(home, ".var", "app", DolphinFlatpakID, "data", "dolphin-emu"),
		DolphinFlatpakUserDir(home))
}

func TestDolphinTriforceArcadeCards(t *testing.T) {
	t.Parallel()

	root := cardTestRoot(t)
	userDir := filepath.Join(root, "dolphin")
	games := filepath.Join(root, "roms", "triforce")
	fs := afero.NewMemMapFs()
	fzero := filepath.Join(games, "fzeroax.iso")
	vs4 := filepath.Join(games, "vs4.gcm")
	other := filepath.Join(games, "other.bin")
	require.NoError(t, afero.WriteFile(fs, fzero, triforceImage("GG"), 0o600))
	require.NoError(t, afero.WriteFile(fs, vs4, triforceImage("HJ"), 0o600))
	require.NoError(t, afero.WriteFile(fs, other, make([]byte, 0x2000), 0o600))

	hook := DolphinTriforceArcadeCards(fs, systemdefs.SystemTriforce, func() (string, bool) {
		return userDir, true
	})
	cardDir := filepath.Join(userDir, "Triforce")

	target, ok, err := hook(nil, fzero)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "fzero-ax", target.Family.ID)
	assert.Empty(t, target.InsertHint)
	assert.Equal(t, []platforms.ArcadeCardFile{{Path: filepath.Join(cardDir, "tricard_GGGJ6E.bin")}}, target.Files)

	target, ok, err = hook(nil, vs4)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(cardDir, "tricard_GHJJ6E_slot1.bin"), Seat: 0},
		{Path: filepath.Join(cardDir, "tricard_GHJJ6E_slot2.bin"), Seat: 1},
	}, target.Files)

	_, ok, err = hook(nil, other)
	require.NoError(t, err)
	assert.False(t, ok, "not a Triforce image")

	_, ok, err = hook(nil, filepath.Join(games, "fzeroax.rvz"))
	require.NoError(t, err)
	assert.False(t, ok, "compressed image")

	_, _, err = hook(nil, filepath.Join(games, "missing.iso"))
	require.Error(t, err, "unreadable image")

	unknown := DolphinTriforceArcadeCards(fs, systemdefs.SystemTriforce, func() (string, bool) { return "", false })
	_, ok, err = unknown(nil, fzero)
	require.NoError(t, err)
	assert.False(t, ok, "unknown user folder")
}

func TestDolphinTriforceCardFiles(t *testing.T) {
	t.Parallel()
	dolphin := filepath.Join("saves", "dolphin-emu")
	mkgp, ok := arcadecard.FamilyByID("mkgp")
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(dolphin, "Triforce", "tricard_GKPJ8P.bin")},
	}, DolphinTriforceCardFiles(mkgp, dolphin, "GKPJ8P"))

	vs4, ok := arcadecard.FamilyByID("vs4")
	require.True(t, ok)
	assert.Equal(t, []platforms.ArcadeCardFile{
		{Path: filepath.Join(dolphin, "Triforce", "tricard_GHZJ8P_slot1.bin"), Seat: 0},
		{Path: filepath.Join(dolphin, "Triforce", "tricard_GHZJ8P_slot2.bin"), Seat: 1},
	}, DolphinTriforceCardFiles(vs4, dolphin, "GHZJ8P"))
}

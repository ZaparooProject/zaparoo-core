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

package mgls

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errorWriteCloser struct {
	err error
}

func (w errorWriteCloser) Write(_ []byte) (int, error) {
	return 0, w.err
}

func (errorWriteCloser) Close() error {
	return nil
}

func TestReadMRA(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		mraContent  string
		wantSetName string
		wantName    string
		wantRbf     string
		wantErr     bool
	}{
		{
			name: "valid MRA with all fields",
			mraContent: `<?xml version="1.0" encoding="UTF-8"?>
<misterromdescription>
	<setname>sf2</setname>
	<name>Street Fighter II - The World Warrior</name>
	<rbf>jt1943</rbf>
	<rom index="0" zip="sf2.zip" md5="none">
		<part name="sf2_23.8f" crc="3f846b74"/>
	</rom>
</misterromdescription>`,
			wantSetName: "sf2",
			wantName:    "Street Fighter II - The World Warrior",
			wantRbf:     "jt1943",
			wantErr:     false,
		},
		{
			name: "valid MRA with minimal fields",
			mraContent: `<?xml version="1.0" encoding="UTF-8"?>
<misterromdescription>
	<setname>pacman</setname>
	<name>Pac-Man</name>
</misterromdescription>`,
			wantSetName: "pacman",
			wantName:    "Pac-Man",
			wantRbf:     "",
			wantErr:     false,
		},
		{
			name: "MRA with only setname",
			mraContent: `<?xml version="1.0" encoding="UTF-8"?>
<misterromdescription>
	<setname>dkong</setname>
</misterromdescription>`,
			wantSetName: "dkong",
			wantName:    "",
			wantRbf:     "",
			wantErr:     false,
		},
		{
			name: "MRA with complex game name",
			mraContent: `<?xml version="1.0" encoding="UTF-8"?>
<misterromdescription>
	<setname>mk2</setname>
	<name>Mortal Kombat II (rev L3.1)</name>
	<rbf>midway</rbf>
</misterromdescription>`,
			wantSetName: "mk2",
			wantName:    "Mortal Kombat II (rev L3.1)",
			wantRbf:     "midway",
			wantErr:     false,
		},
		{
			name:        "invalid XML",
			mraContent:  `<misterromdescription><setname>broken`,
			wantSetName: "",
			wantName:    "",
			wantRbf:     "",
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Create temp file with MRA content
			tmpDir := t.TempDir()
			mraPath := filepath.Join(tmpDir, "test.mra")
			err := os.WriteFile(mraPath, []byte(tt.mraContent), 0o600)
			require.NoError(t, err)

			// Read MRA
			mra, err := ReadMRA(mraPath)

			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantSetName, mra.SetName)
			assert.Equal(t, tt.wantName, mra.Name)
			assert.Equal(t, tt.wantRbf, mra.Rbf)
		})
	}
}

func TestReadMRA_FileNotFound(t *testing.T) {
	t.Parallel()

	_, err := ReadMRA("/nonexistent/path/test.mra")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to stat MRA file")
}

func TestReadMRA_EmptyFile(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	mraPath := filepath.Join(tmpDir, "empty.mra")
	err := os.WriteFile(mraPath, []byte(""), 0o600)
	require.NoError(t, err)

	_, err = ReadMRA(mraPath)
	require.Error(t, err)
}

func TestValidateLoadCorePath(t *testing.T) {
	t.Parallel()

	basePath := filepath.Join("media", "fat", ".LASTLAUNCH.mgl")
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "valid path", path: basePath},
		{name: "newline rejected", path: basePath + "\nload_core " + filepath.Join("tmp", "evil.rbf"), wantErr: true},
		{name: "carriage return rejected", path: basePath + "\r", wantErr: true},
		{name: "tab rejected", path: basePath + "\t", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateLoadCorePath(tt.path)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestLaunchFileRejectsControlCharacters(t *testing.T) {
	t.Parallel()

	basePath := filepath.Join("media", "fat", ".LASTLAUNCH.mgl")
	for _, path := range []string{basePath + "\n", basePath + "\r", basePath + "\t"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			var command bytes.Buffer
			err := launchFile(afero.NewMemMapFs(), &command, path, true)
			require.EqualError(t, err, fmt.Sprintf("load_core path contains control character: %q", path))
		})
	}
}

func TestLaunchFileRejectsMissingTarget(t *testing.T) {
	t.Parallel()

	for _, ext := range []string{".mra", ".mgl", ".rbf"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join("media", "fat", "missing"+ext)
			var command bytes.Buffer
			err := launchFile(afero.NewMemMapFs(), &command, path, true)

			require.ErrorContains(t, err, "launch file not accessible")
			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorIs(t, err, zapscript.ErrFileNotFound)
			require.Empty(t, command.String())
		})
	}
}

type launchStatErrorFS struct {
	afero.Fs
	err error
}

func (fs launchStatErrorFS) Stat(path string) (os.FileInfo, error) {
	return nil, &os.PathError{Op: "stat", Path: path, Err: fs.err}
}

func TestLaunchFileErrorClassification(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		cause     error
		name      string
		requested bool
		expected  bool
	}{
		{name: "missing requested file", cause: os.ErrNotExist, requested: true, expected: true},
		{name: "missing generated MGL", cause: os.ErrNotExist},
		{name: "requested file permission denied", cause: os.ErrPermission, requested: true},
		{name: "requested file disk I/O error", cause: syscall.EIO, requested: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join("media", "fat", "game.mgl")
			fs := launchStatErrorFS{Fs: afero.NewMemMapFs(), err: tt.cause}
			var command bytes.Buffer
			err := launchFile(fs, &command, path, tt.requested)

			require.ErrorIs(t, err, tt.cause)
			if tt.expected {
				require.ErrorIs(t, err, zapscript.ErrFileNotFound)
			} else {
				require.NotErrorIs(t, err, zapscript.ErrFileNotFound)
			}
			var pathErr *os.PathError
			require.ErrorAs(t, err, &pathErr)
			require.EqualError(t, err, "launch file not accessible: "+pathErr.Error())
			assert.Empty(t, command.String())
		})
	}
}

// TestLaunchFileRejectsEntryInsideZip verifies an MGL, MRA or RBF inside a zip,
// which MiSTer Main cannot load, fails as media no launcher can run without
// writing to the command interface. A real directory named like a zip is
// still loaded.
func TestLaunchFileRejectsEntryInsideZip(t *testing.T) {
	t.Parallel()

	for _, ext := range []string{".mgl", ".MRA", ".rbf"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()

			// Stat through a zip file fails with ENOTDIR, as on the device.
			fs := launchStatErrorFS{Fs: afero.NewMemMapFs(), err: syscall.ENOTDIR}
			path := filepath.Join("media", "fat", "games", "X68000", "Final Fight.zip", "X68000", "Final Fight"+ext)

			var command bytes.Buffer
			err := launchFile(fs, &command, path, true)

			require.ErrorIs(t, err, ErrLaunchFileInZip)
			require.ErrorIs(t, err, helpers.ErrNoLauncher)
			require.NotErrorIs(t, err, syscall.ENOTDIR)
			assert.True(t, zapscript.IsExpectedRunError(err))
			assert.Empty(t, command.String())
		})
	}

	t.Run("other failure under a zip-named directory", func(t *testing.T) {
		t.Parallel()

		fs := launchStatErrorFS{Fs: afero.NewMemMapFs(), err: os.ErrPermission}
		path := filepath.Join("media", "fat", "games", "Pack.zip", "game.mgl")

		var command bytes.Buffer
		err := launchFile(fs, &command, path, true)

		require.ErrorIs(t, err, os.ErrPermission)
		require.NotErrorIs(t, err, ErrLaunchFileInZip)
		assert.Empty(t, command.String())
	})

	t.Run("directory named like a zip", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		path := filepath.Join("media", "fat", "games", "Pack.zip", "game.mgl")
		require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, afero.WriteFile(fs, path, nil, 0o600))

		var command bytes.Buffer
		err := launchFile(fs, &command, path, true)

		require.NoError(t, err)
		assert.Equal(t, "load_core "+path+"\n", command.String())
	})
}

func TestLaunchGeneratedFileMissingIsUnexpected(t *testing.T) {
	t.Parallel()

	err := launchGeneratedFile(filepath.Join(t.TempDir(), ".LASTLAUNCH.mgl"))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, zapscript.ErrFileNotFound)
}

func TestLaunchFileMissingCommandInterfaceIsUnexpected(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	path := filepath.Join("media", "fat", "game.mra")
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, afero.WriteFile(fs, path, nil, 0o600))

	err := launchFile(fs, newCommandInterfaceWriter(fs), path, true)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, zapscript.ErrFileNotFound)
	require.ErrorContains(t, err, "failed to open command interface")
}

func TestLaunchFileWritesCommand(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	path := filepath.Join("media", "fat", "game.mgl")
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, afero.WriteFile(fs, path, nil, 0o600))

	var command bytes.Buffer
	err := launchFile(fs, &command, path, true)

	require.NoError(t, err)
	require.Equal(t, "load_core "+path+"\n", command.String())
}

func TestLaunchGeneratedMGLForROMInsideZip(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	root := t.TempDir()
	zipPath := filepath.Join(root, "games", "NES", "collection.zip")
	romPath := filepath.Join(zipPath, "game.nes")
	mglPath := filepath.Join(root, ".LASTLAUNCH.mgl")
	require.NoError(t, fs.MkdirAll(filepath.Dir(zipPath), 0o755))
	require.NoError(t, afero.WriteFile(fs, zipPath, nil, 0o600))

	core, err := cores.GetCore("NES")
	require.NoError(t, err)
	mgl, err := GenerateMgl(core, "_Console/NES", romPath, "")
	require.NoError(t, err)
	assert.Contains(t, mgl, romPath)
	require.NoError(t, afero.WriteFile(fs, mglPath, []byte(mgl), 0o600))
	_, err = fs.Stat(romPath)
	require.Error(t, err, "archive members are not ordinary filesystem paths")

	var command bytes.Buffer
	err = launchFile(fs, &command, mglPath, false)
	require.NoError(t, err)
	assert.Equal(t, "load_core "+mglPath+"\n", command.String())
}

func TestCommandInterfaceWriter(t *testing.T) {
	t.Parallel()

	t.Run("successful write", func(t *testing.T) {
		t.Parallel()

		fs := afero.NewMemMapFs()
		require.NoError(t, fs.MkdirAll(filepath.Dir(misterconfig.CmdInterface), 0o755))
		require.NoError(t, afero.WriteFile(fs, misterconfig.CmdInterface, nil, 0o600))
		command := []byte("load_core " + filepath.Join("media", "fat", "game.mgl") + "\n")

		before := LoadsSent()
		n, err := newCommandInterfaceWriter(fs).Write(command)

		require.NoError(t, err)
		require.Equal(t, len(command), n)
		// Other tests can launch at the same time, so only growth is certain.
		require.Greater(t, LoadsSent(), before)
		got, err := afero.ReadFile(fs, misterconfig.CmdInterface)
		require.NoError(t, err)
		require.Equal(t, command, got)
	})

	t.Run("open failure", func(t *testing.T) {
		t.Parallel()

		var sent atomic.Uint64
		writer := commandInterfaceWriter{
			open: func() (io.WriteCloser, error) {
				return nil, assert.AnError
			},
			sent: &sent,
		}

		n, err := writer.Write([]byte("command"))

		require.Zero(t, n)
		require.Zero(t, sent.Load(), "a failed open sends nothing")
		require.ErrorContains(t, err, "failed to open command interface")
		require.ErrorIs(t, err, assert.AnError)
	})

	t.Run("write failure", func(t *testing.T) {
		t.Parallel()

		var sent atomic.Uint64
		writer := commandInterfaceWriter{
			open: func() (io.WriteCloser, error) {
				return errorWriteCloser{err: assert.AnError}, nil
			},
			sent: &sent,
		}

		n, err := writer.Write([]byte("command"))

		require.Zero(t, n)
		require.Zero(t, sent.Load(), "a failed write sends nothing")
		require.ErrorContains(t, err, "write command interface")
		require.ErrorIs(t, err, assert.AnError)
	})
}

func TestLaunchCoreRejectsControlCharacters(t *testing.T) {
	oldCache := cores.GlobalRBFCache
	t.Cleanup(func() {
		cores.GlobalRBFCache = oldCache
	})

	basePath := filepath.Join("media", "fat", "_Console", "NES.rbf")
	for _, path := range []string{basePath + "\n", basePath + "\r", basePath + "\t"} {
		t.Run(path, func(t *testing.T) {
			cache := &cores.RBFCache{}
			cache.BuildFromRBFs([]cores.RBFInfo{{
				Path:      path,
				Filename:  "NES.rbf",
				ShortName: "NES",
				MglName:   filepath.Join("_Console", "NES"),
			}})
			cores.GlobalRBFCache = cache

			err := LaunchCore(nil, nil, &cores.Core{ID: "NES"})
			require.EqualError(t, err, fmt.Sprintf("load_core path contains control character: %q", path))
		})
	}
}

func TestGenerateMgl(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		core     *cores.Core
		path     string
		rbfPath  string
		override string
		want     string
		wantErr  bool
	}{
		{
			name:    "nil core returns error",
			core:    nil,
			path:    "/path/to/game.nes",
			wantErr: true,
		},
		{
			name: "core only (no path)",
			core: &cores.Core{
				ID:  "NES",
				RBF: "_Console/NES",
			},
			path: "",
			want: "<mistergamedescription>\n\t<rbf>_Console/NES</rbf>\n</mistergamedescription>",
		},
		{
			name: "core with setname",
			core: &cores.Core{
				ID:      "FDS",
				SetName: "FDS",
				RBF:     "_Console/NES",
			},
			path: "",
			want: "<mistergamedescription>\n\t<rbf>_Console/NES</rbf>\n" +
				"\t<setname>FDS</setname>\n</mistergamedescription>",
		},
		{
			name: "core with escaped setname",
			core: &cores.Core{
				ID:      "Custom",
				SetName: "A&B",
				RBF:     "_Console/NES",
			},
			path: "",
			want: "<mistergamedescription>\n\t<rbf>_Console/NES</rbf>\n" +
				"\t<setname>A&amp;B</setname>\n</mistergamedescription>",
		},
		{
			name: "core with setname and same_dir",
			core: &cores.Core{
				ID:             "Atari2600",
				SetName:        "Atari2600",
				RBF:            "_Console/Atari7800",
				SetNameSameDir: true,
			},
			path: "",
			want: "<mistergamedescription>\n\t<rbf>_Console/Atari7800</rbf>\n" +
				"\t<setname same_dir=\"1\">Atari2600</setname>\n</mistergamedescription>",
		},
		{
			name: "resolved db9 core uses concrete rbf path",
			core: &cores.Core{
				ID:  "Genesis",
				RBF: "_Console/MegaDrive_*_DB9",
				Slots: []cores.Slot{
					{
						Exts: []string{".bin", ".gen", ".md"},
						Mgl: &cores.MGLParams{
							Delay:  1,
							Method: "f",
							Index:  1,
						},
					},
				},
			},
			path:    "/media/fat/games/Genesis/Sonic.bin",
			rbfPath: "_Console/MegaDrive_20260528_fef1285_DB9",
			want: `<mistergamedescription>
	<rbf>_Console/MegaDrive_20260528_fef1285_DB9</rbf>
	<file delay="1" type="f" index="1" path="../../../../../media/fat/games/Genesis/Sonic.bin"/>
</mistergamedescription>`,
		},
		{
			name: "standard game launch",
			core: &cores.Core{
				ID:  "NES",
				RBF: "_Console/NES",
				Slots: []cores.Slot{
					{
						Exts: []string{".nes"},
						Mgl: &cores.MGLParams{
							Delay:  2,
							Method: "f",
							Index:  1,
						},
					},
				},
			},
			path: "/media/fat/games/NES/Mario.nes",
			want: `<mistergamedescription>
	<rbf>_Console/NES</rbf>
	<file delay="2" type="f" index="1" path="../../../../../media/fat/games/NES/Mario.nes"/>
</mistergamedescription>`,
		},
		{
			name: "game launch with reset tag (Jaguar)",
			core: &cores.Core{
				ID:  "Jaguar",
				RBF: "_Console/Jaguar",
				Slots: []cores.Slot{
					{
						Exts: []string{".jag", ".j64", ".rom", ".bin"},
						Mgl: &cores.MGLParams{
							Delay:      1,
							Method:     "f",
							Index:      0,
							ResetDelay: 1,
							ResetHold:  1,
						},
					},
				},
			},
			path: "/media/fat/games/Jaguar/Tempest2000.jag",
			want: `<mistergamedescription>
	<rbf>_Console/Jaguar</rbf>
	<file delay="1" type="f" index="0" path="../../../../../media/fat/games/Jaguar/Tempest2000.jag"/>
	<reset delay="1" hold="1"/>
</mistergamedescription>`,
		},
		{
			name: "Saturn CHD with special characters in filename",
			core: &cores.Core{
				ID:  "Saturn",
				RBF: "_Console/Saturn",
				Slots: []cores.Slot{
					{
						Label: "Disk",
						Exts:  []string{".cue", ".chd"},
						Mgl: &cores.MGLParams{
							Delay:  2,
							Method: "s",
							Index:  0,
						},
					},
				},
			},
			path: filepath.Join(
				string(filepath.Separator),
				"media", "fat", "games", "Saturn", "America", "NiGHTS into Dreams... (USA, Brazil).chd",
			),
			want: "<mistergamedescription>\n\t<rbf>_Console/Saturn</rbf>\n" +
				"\t<file delay=\"2\" type=\"s\" index=\"0\" " +
				"path=\"../../../../../media/fat/games/Saturn/America/" +
				"NiGHTS into Dreams... (USA, Brazil).chd\"/>\n" +
				"</mistergamedescription>",
		},
		{
			name: "3DO CHD uses disk slot zero",
			core: &cores.Core{
				ID:  "3DO",
				RBF: "_Console/3DO",
				Slots: []cores.Slot{
					{
						Exts: []string{".iso", ".cue", ".chd"},
						Mgl: &cores.MGLParams{
							Delay:  1,
							Method: "s",
							Index:  0,
						},
					},
				},
			},
			path: filepath.Join(
				string(filepath.Separator),
				"media", "fat", "games", "3DO", "The Need for Speed.chd",
			),
			want: "<mistergamedescription>\n\t<rbf>_Console/3DO</rbf>\n" +
				"\t<file delay=\"1\" type=\"s\" index=\"0\" " +
				"path=\"../../../../../media/fat/games/3DO/The Need for Speed.chd\"/>\n" +
				"</mistergamedescription>",
		},
		{
			name: "path with XML-reserved characters is escaped",
			core: &cores.Core{
				ID:  "Genesis",
				RBF: "_Console/MegaDrive",
				Slots: []cores.Slot{
					{
						Exts: []string{".bin", ".gen", ".md"},
						Mgl: &cores.MGLParams{
							Delay:  1,
							Method: "f",
							Index:  1,
						},
					},
				},
			},
			path: `/media/fat/games/MegaDrive/Sonic & Knuckles "Lock-On".bin`,
			want: "<mistergamedescription>\n" +
				"\t<rbf>_Console/MegaDrive</rbf>\n" +
				"\t<file delay=\"1\" type=\"f\" index=\"1\" " +
				"path=\"../../../../../media/fat/games/MegaDrive/" +
				"Sonic &amp; Knuckles &quot;Lock-On&quot;.bin\"/>\n" +
				"</mistergamedescription>",
		},
		{
			name: "override takes precedence over path",
			core: &cores.Core{
				ID:  "NES",
				RBF: "_Console/NES",
				Slots: []cores.Slot{
					{
						Exts: []string{".nes"},
						Mgl: &cores.MGLParams{
							Delay:  2,
							Method: "f",
							Index:  1,
						},
					},
				},
			},
			path:     "/media/fat/games/NES/Mario.nes",
			override: "\t<custom>override</custom>\n",
			want: `<mistergamedescription>
	<rbf>_Console/NES</rbf>
	<custom>override</custom>
</mistergamedescription>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rbfPath := tt.rbfPath
			if tt.core != nil && rbfPath == "" {
				rbfPath = tt.core.RBF
			}
			got, err := GenerateMgl(tt.core, rbfPath, tt.path, tt.override)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestWriteCurrentPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		path            string
		wantCurrentPath string
		wantFullPath    string
	}{
		{
			name:            "standard arcade MRA path",
			path:            "/media/fat/_Arcade/Pac-Man.mra",
			wantCurrentPath: "Pac-Man.mra",
			wantFullPath:    "/media/fat/_Arcade/Pac-Man.mra",
		},
		{
			name:            "MRA in subdirectory",
			path:            "/media/fat/_Arcade/cores/jotego/Street Fighter II.mra",
			wantCurrentPath: "Street Fighter II.mra",
			wantFullPath:    "/media/fat/_Arcade/cores/jotego/Street Fighter II.mra",
		},
		{
			name:            "USB path",
			path:            "/media/usb0/games/_Arcade/Donkey Kong.mra",
			wantCurrentPath: "Donkey Kong.mra",
			wantFullPath:    "/media/usb0/games/_Arcade/Donkey Kong.mra",
		},
		{
			name:            "bare filename without directory",
			path:            "game.mra",
			wantCurrentPath: "game.mra",
			wantFullPath:    "game.mra",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			currentPathFile := filepath.Join(tmpDir, "CURRENTPATH")
			fullPathFile := filepath.Join(tmpDir, "FULLPATH")
			fileSelectFile := filepath.Join(tmpDir, "FILESELECT")

			writeCurrentPathTo(
				tt.path,
				currentPathFile,
				fullPathFile,
				fileSelectFile,
			)

			got, err := os.ReadFile(currentPathFile) //nolint:gosec // test file
			require.NoError(t, err)
			assert.Equal(t, tt.wantCurrentPath, string(got),
				"CURRENTPATH should be filename only, no trailing newline")

			got, err = os.ReadFile(fullPathFile) //nolint:gosec // test file
			require.NoError(t, err)
			assert.Equal(t, tt.wantFullPath, string(got),
				"FULLPATH should be the full path, no trailing newline")

			got, err = os.ReadFile(fileSelectFile) //nolint:gosec // test file
			require.NoError(t, err)
			assert.Equal(t, "selected", string(got),
				"FILESELECT should be exactly 'selected'")
		})
	}
}

func TestGenerateMgl_NoMatchingSlot(t *testing.T) {
	t.Parallel()

	core := &cores.Core{
		ID:  "NES",
		RBF: "_Console/NES",
		Slots: []cores.Slot{
			{
				Exts: []string{".nes"},
				Mgl: &cores.MGLParams{
					Delay:  2,
					Method: "f",
					Index:  1,
				},
			},
		},
	}

	// Try to launch a .sfc file with NES core - no matching slot
	_, err := GenerateMgl(core, core.RBF, "/media/fat/games/NES/game.sfc", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no matching mgl args")
}

// A romset-mapped .neo file is launched by its unchanged path, so it must
// produce the same MGL file tag as the equivalent .zip romset: .neo via the
// core's ROM set slot, .zip via the NeoGeo system hook.
func TestGenerateMgl_NeoGeoNeoMatchesZip(t *testing.T) {
	t.Parallel()

	core := cores.Systems()["NeoGeo"]
	paths := []string{
		"/media/fat/games/NEOGEO/mslug.neo",
		"/media/fat/games/NEOGEO/MSLUG.NEO",
		"/media/fat/games/NEOGEO/mslug.zip",
	}

	for _, path := range paths {
		override, err := cores.RunSystemHook(nil, nil, &core, path)
		require.NoError(t, err, path)

		mgl, err := GenerateMgl(&core, core.RBF, path, override)
		require.NoError(t, err, path)

		want := "<mistergamedescription>\n\t<rbf>_Console/NeoGeo</rbf>\n" +
			"\t<file delay=\"1\" type=\"f\" index=\"1\" path=\"../../../../.." + path + "\"/>\n" +
			"</mistergamedescription>"
		assert.Equal(t, want, mgl, path)
	}
}

// MGLs come from MiSTer and third-party scripts, so callers need to tell a
// file that does not decode apart from one they could not read at all.
func TestReadMglMalformed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tests := map[string]string{
		"truncated": "<mistergamedescription>\n\t<rbf>_Console/SNES</rbf>\n\t<file",
		"mra xml":   "<misterromdescription><name>Pooyan</name></misterromdescription>",
	}
	for name, content := range tests {
		path := filepath.Join(dir, name+".mgl")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		_, err := ReadMgl(path)
		require.ErrorIs(t, err, ErrMalformedMGL, name)
	}

	_, err := ReadMgl(filepath.Join(dir, "missing.mgl"))
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.NotErrorIs(t, err, ErrMalformedMGL)
}

func TestBuildLaunchMglNamesExactReleaseRBF(t *testing.T) {
	t.Parallel()

	rbf := func(name string) cores.RBFInfo {
		return cores.RBFInfo{
			Path:      "/media/fat/_Console/" + name + ".rbf",
			Filename:  name + ".rbf",
			ShortName: "PSX",
			MglName:   "_Console/PSX",
		}
	}
	unstable := cores.RBFInfo{
		Path:      "/media/fat/_Console/PSX_unstable_20250101_abc123.rbf",
		Filename:  "PSX_unstable_20250101_abc123.rbf",
		ShortName: "PSX_unstable_20250101_abc123",
		MglName:   "_Console/PSX_unstable_20250101_abc123",
	}
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{rbf("PSX_20240101"), rbf("PSX_20241010"), unstable})

	system, err := cores.GetCore("PSX")
	require.NoError(t, err)
	mgl, err := buildLaunchMgl(nil, nil, cache, system, "/media/fat/games/PSX/game.cue", nil)
	require.NoError(t, err)
	assert.Contains(t, mgl, "<rbf>_Console/PSX_20241010</rbf>")
}

func TestBuildLaunchMglErrors(t *testing.T) {
	t.Parallel()

	nes, err := cores.GetCore("NES")
	require.NoError(t, err)

	t.Run("core not installed", func(t *testing.T) {
		t.Parallel()
		_, err := buildLaunchMgl(nil, nil, &cores.RBFCache{}, nes, "/media/fat/games/NES/game.nes", nil)
		require.ErrorContains(t, err, "resolving core RBF")
	})

	t.Run("no slot for file", func(t *testing.T) {
		t.Parallel()
		cache := &cores.RBFCache{}
		cache.BuildFromRBFs([]cores.RBFInfo{{
			Path:      "/media/fat/_Console/NES_20241010.rbf",
			Filename:  "NES_20241010.rbf",
			ShortName: "NES",
			MglName:   "_Console/NES",
		}})
		_, err := buildLaunchMgl(nil, nil, cache, nes, "/media/fat/games/NES/game.sfc", nil)
		require.ErrorContains(t, err, "failed to generate MGL")
	})
}

func TestBuildLaunchMglAppliesSystemHook(t *testing.T) {
	t.Parallel()

	neoGeo, err := cores.GetCore("NeoGeo")
	require.NoError(t, err)
	cache := &cores.RBFCache{}
	cache.BuildFromRBFs([]cores.RBFInfo{{
		Path:      "/media/fat/_Console/NeoGeo_20241010.rbf",
		Filename:  "NeoGeo_20241010.rbf",
		ShortName: "NeoGeo",
		MglName:   "_Console/NeoGeo",
	}})

	mgl, err := buildLaunchMgl(nil, nil, cache, neoGeo, "/media/fat/games/NeoGeo/mslug.zip", nil)
	require.NoError(t, err)
	assert.Contains(t, mgl, "<rbf>_Console/NeoGeo_20241010</rbf>")
	assert.Contains(t, mgl, `path="../../../../../media/fat/games/NeoGeo/mslug.zip"`)
}

func TestLaunchTempMglReportsMissingCore(t *testing.T) {
	t.Parallel()

	err := launchTempMgl(nil, nil, &cores.Core{ID: "NotInstalled", RBF: "_Console/NotInstalled"}, "", nil)
	require.ErrorContains(t, err, "resolving core RBF")
}

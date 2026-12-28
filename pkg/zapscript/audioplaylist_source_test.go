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

package zapscript

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// sourceFilesPlatform is a platform with one source root, whose files are held
// by decoded path.
type sourceFilesPlatform struct {
	*mocks.MockPlatform
	files map[string]string
	lists map[string]int
}

func newSourceFilesPlatform(files map[string]string) *sourceFilesPlatform {
	mp := mocks.NewMockPlatform()
	mp.On("Launchers", mock.Anything).Return([]platforms.Launcher{}).Maybe()
	mp.On("RootDirs", mock.Anything).Return([]string{}).Maybe()
	mp.On("Settings").Return(platforms.Settings{}).Maybe()
	return &sourceFilesPlatform{MockPlatform: mp, files: files, lists: make(map[string]int)}
}

func (*sourceFilesPlatform) SourceRoots(context.Context) ([]string, error) {
	return []string{"source://root"}, nil
}

func (p *sourceFilesPlatform) ReadSourceDir(_ context.Context, path string) ([]platforms.SourceEntry, error) {
	p.lists[path]++
	_, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return nil, fmt.Errorf("locate: %w", err)
	}
	prefix := strings.Join(segments, "/")
	if prefix != "" {
		prefix += "/"
	}
	var entries []platforms.SourceEntry
	for file := range p.files {
		if rest, ok := strings.CutPrefix(file, prefix); ok {
			name, _, dir := strings.Cut(rest, "/")
			entries = append(entries, platforms.SourceEntry{Name: name, Dir: dir})
		}
	}
	return entries, nil
}

func (p *sourceFilesPlatform) ReadSourceFile(_ context.Context, path string, limit int64) ([]byte, error) {
	_, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return nil, fmt.Errorf("locate: %w", err)
	}
	content, ok := p.files[strings.Join(segments, "/")]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(content[:min(int64(len(content)), limit+1)]), nil
}

// A playlist in a source root is read through the platform, and its entries
// are the source root files it names.
func TestReadPlaylistFile_SourceRootM3U(t *testing.T) {
	pl := newSourceFilesPlatform(map[string]string{
		"Music/Lists/Mix.m3u": strings.Join([]string{
			"#EXTM3U",
			"#EXTINF:1,First",
			"01 First.mp3",
			`..\Album\Second.flac`,
			"../album/third.FLAC",
			"../Chip/game.nsf/3",
			"Nested.m3u",
			"../../../outside.mp3",
			"/storage/emulated/0/Music/Else.mp3",
			"gone.mp3",
			"https://example.com/radio",
		}, "\n"),
		"Music/Lists/Nested.m3u":   "Mix.m3u\n04 Fourth.mp3\n",
		"Music/Lists/01 First.mp3": "", "Music/Lists/04 Fourth.mp3": "",
		"Music/Album/Second.flac": "", "Music/Album/Third.flac": "",
		"Music/Chip/game.nsf": "",
	})

	const path = "source://root/Music/Lists/Mix.m3u"
	items, err := readPlaylistFile(pl, &platforms.CmdEnv{Cfg: &config.Instance{}, ServiceCtx: t.Context()}, path)
	require.NoError(t, err)
	got := make([]string, 0, len(items))
	for _, item := range items {
		got = append(got, item.ZapScript)
	}
	assert.Equal(t, "First", items[0].Name)
	assert.Equal(t, []string{
		literalLaunch("source://root/Music/Lists/01%20First.mp3"),
		literalLaunch("source://root/Music/Album/Second.flac"),
		literalLaunch("source://root/Music/Album/Third.flac"),
		literalLaunch("source://root/Music/Chip/game.nsf/3"),
		literalLaunch("source://root/Music/Lists/04%20Fourth.mp3"),
		literalLaunch("/storage/emulated/0/Music/Else.mp3"),
		literalLaunch("https://example.com/radio"),
	}, got)
	for dir, count := range pl.lists {
		assert.Equal(t, 1, count, "%s is listed once for the whole playlist", dir)
	}
}

func TestReadPlaylistFile_SourceRootPls(t *testing.T) {
	pl := newSourceFilesPlatform(map[string]string{
		"Music/Mix.pls": "[playlist]\nFile1=One.mp3\nTitle1=One\nFile2=Two.mp3?slot=background\n" +
			"File3=gone.mp3\nFile4=gone.mp3?slot=background\nFile5=**stop\nFile6=SNES/Some Game\n",
		"Music/One.mp3":    "",
		"Music/Two.mp3":    "",
		"Music/Large.pls":  "[playlist]\n" + strings.Repeat("x", maxPlaylistFileBytes),
		"Music/Unused.mp3": "",
	})

	items, err := readPlaylistFile(pl, nil, "source://root/Music/Mix.pls")
	require.NoError(t, err)
	require.Len(t, items, 4, "a missing file is left out rather than run as a title")
	assert.Equal(t, "source://root/Music/One.mp3", items[0].ZapScript)
	assert.Equal(t, "source://root/Music/Two.mp3?slot=background", items[1].ZapScript)
	assert.Equal(t, "**stop", items[2].ZapScript)
	assert.Equal(t, "SNES/Some Game", items[3].ZapScript)

	_, err = readPlaylistFile(pl, nil, "source://root/Music/Large.pls")
	require.ErrorIs(t, err, errPlaylistFileTooLarge)
	_, err = readPlaylistFile(pl, nil, "source://root/Music/Gone.pls")
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = readPlaylistFile(newPlaylistTestPlatform(), nil, "source://root/Music/Mix.pls")
	require.ErrorIs(t, err, platforms.ErrNotSupported)
}

func TestStartPlaylistFile_SourceRootNameIsDecoded(t *testing.T) {
	pl := newSourceFilesPlatform(map[string]string{"Music/Mix Tape.m3u": "One.mp3\n", "Music/One.mp3": ""})
	env := &platforms.CmdEnv{
		Cfg:        &config.Instance{},
		ServiceCtx: t.Context(),
		Playlist:   playlists.PlaylistController{Queue: make(chan *playlists.Playlist, 1)},
	}

	res, err := startPlaylistFile(pl, env, "source://root/Music/Mix%20Tape.m3u")
	require.NoError(t, err)
	assert.Equal(t, "Mix Tape", res.Playlist.Name)
}

func TestLaunch_PassesTheContextOfItsScan(t *testing.T) {
	const uri = "custom://NES/game.nes"
	scan, cancel := context.WithCancel(t.Context())
	defer cancel()
	mp := mocks.NewMockPlatform()
	mp.On("Launchers", mock.Anything).Return([]platforms.Launcher{})
	mp.On("LaunchMedia", mock.Anything, uri, mock.Anything, mock.Anything,
		mock.MatchedBy(func(opts *platforms.LaunchOptions) bool { return opts != nil && opts.Context == scan }),
	).Return(nil).Once()

	_, err := cmdLaunch(mp, platforms.CmdEnv{
		Cfg:     &config.Instance{},
		Cmd:     zapscript.Command{Name: "launch", Args: []string{uri}},
		ScanCtx: scan,
	})
	require.NoError(t, err)
	mp.AssertExpectations(t)
}

// A launch that takes a while to start is told when a newer scan supersedes
// it, but not by the launcher context, which the launch itself ends.
func TestSupersededContext(t *testing.T) {
	for name, test := range map[string]struct {
		scan, install bool
	}{
		"api run": {}, "scan": {scan: true}, "hold mode": {scan: true, install: true},
	} {
		t.Run(name, func(t *testing.T) {
			launcherCtx, cancelLauncher := context.WithCancel(t.Context())
			defer cancelLauncher()
			stop, cancel := context.WithCancel(t.Context())
			defer cancel()
			env := &platforms.CmdEnv{LauncherCtx: launcherCtx}
			if test.scan {
				env.ScanCtx = stop
			}
			if test.install {
				env.ScanCtx, env.InstallCtx = t.Context(), stop
			}

			got := supersededContext(env)
			if !test.scan {
				assert.Nil(t, got)
				return
			}
			cancelLauncher()
			require.NoError(t, got.Err())
			cancel()
			require.ErrorIs(t, got.Err(), context.Canceled)
		})
	}
}

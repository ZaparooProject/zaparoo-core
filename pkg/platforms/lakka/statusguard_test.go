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
package lakka

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	gwCore = "/tmp/cores/gw_libretro.so"
	// crashVersion is the last RetroArch release whose GET_STATUS crashes.
	crashVersion  = "1.22.2"
	retroArchMaps = "55d0c0000000-55d0c0100000 r-xp 00000000 07:00 12 /usr/bin/retroarch\n" +
		"7f0000000000-7f0000200000 r-xp 00000000 00:1f 34 " + gwCore + "\n" +
		"7f0000400000-7f0000401000 rw-p 00000000 00:00 0 \n"
)

func procWithRetroArch(t *testing.T, maps string) afero.Fs {
	t.Helper()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/proc/1/comm", []byte("systemd\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/proc/1/maps", []byte(retroArchMaps), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/proc/self/comm", []byte("retroarch\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/proc/42/comm", []byte("retroarch\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/proc/42/maps", []byte(maps), 0o600))
	return fs
}

func TestRunningCore(t *testing.T) {
	t.Parallel()
	assert.Equal(t, gwCore, runningCore(procWithRetroArch(t, retroArchMaps)))
	noCore := "55d0c0000000-55d0c0100000 r-xp 00000000 07:00 12 /usr/bin/retroarch\n"
	assert.Empty(t, runningCore(procWithRetroArch(t, noCore)), "RetroArch without a core loaded")
	assert.Empty(t, runningCore(afero.NewMemMapFs()))
}

// guardedFrontend is a frontend whose RetroArch reports version and has the
// gw core loaded.
func guardedFrontend(
	t *testing.T, version string, gwInfo string,
) (*frontend, *fakeRetroArch, *mocks.MockCommandExecutor) {
	t.Helper()
	fs := procWithRetroArch(t, retroArchMaps)
	if gwInfo != "" {
		require.NoError(t, afero.WriteFile(fs, filepath.Join(retroArchCoresDir, "gw_libretro.info"),
			[]byte(gwInfo), 0o600))
	}
	ra := newFakeRetroArch(t, (&retroArchState{status: playingGame, version: version}).handle)
	f, exec, _ := testFrontend(t, ra.addr())
	f.guard = retroarch.NewStatusGuard(retroarch.StatusGuardOptions{
		FS: fs, Addr: ra.addr(), InfoDirs: []string{retroArchCoresDir},
		Core: func() string { return runningCore(fs) },
	})
	return f, ra, exec
}

func TestGameRunning_UnsafeStatusUsesTransientUnit(t *testing.T) {
	t.Parallel()
	f, ra, exec := guardedFrontend(t, crashVersion, `corename = "Game & Watch"`+"\n")
	expectSystemctl(exec, nil, "is-active", "--quiet", transientUnit)

	running, err := f.gameRunning(context.Background())

	require.NoError(t, err)
	assert.True(t, running)
	assert.Zero(t, ra.count(commandGetStatus), "GET_STATUS must not reach a RetroArch it could crash")
}

func TestGameRunning_SafeCoreAsksForStatus(t *testing.T) {
	t.Parallel()
	f, ra, _ := guardedFrontend(t, crashVersion, `systemid = "game_and_watch"`+"\n")

	running, err := f.gameRunning(context.Background())

	require.NoError(t, err)
	assert.True(t, running)
	assert.Equal(t, 1, ra.count(commandGetStatus))
}

func TestGameRunning_FixedVersionAsksForStatus(t *testing.T) {
	t.Parallel()
	f, ra, _ := guardedFrontend(t, "1.23.0", "")

	running, err := f.gameRunning(context.Background())

	require.NoError(t, err)
	assert.True(t, running)
	assert.Equal(t, 1, ra.count(commandGetStatus))
}

func TestLaunch_UnsafeStatusStartsSeparateInstance(t *testing.T) {
	t.Parallel()
	f, ra, exec := guardedFrontend(t, crashVersion, "")
	expectSystemctl(exec, errInactive, "is-active", "--quiet", transientUnit)
	expectSystemctl(exec, nil, "stop", retroArchService)
	exec.On("Run", mock.Anything, "systemd-run", mock.Anything).Return(nil).Once()

	err := f.launch(context.Background(), []string{"retroarch", "-L", testCore, testContent}, testContent, testContent)

	require.NoError(t, err)
	assert.Equal(t, testContent, f.currentLaunch())
	assert.Zero(t, ra.count(commandGetStatus))
	for _, sent := range ra.sent() {
		assert.NotContains(t, sent, commandLoadContent)
	}
}

func TestStop_UnsafeStatusClosesWithoutAsking(t *testing.T) {
	t.Parallel()
	f, ra, exec := guardedFrontend(t, crashVersion, "")
	closed := make(chan struct{})
	ra.mu.Lock()
	ra.handle = func(msg string) (string, bool) {
		if msg == commandCloseContent {
			close(closed)
			return "", false
		}
		return crashVersion + "\n", msg == versionCommand
	}
	ra.mu.Unlock()
	expectSystemctl(exec, errInactive, "is-active", "--quiet", transientUnit)
	f.launchedPath = testContent

	require.NoError(t, f.stop(context.Background()))

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("CLOSE_CONTENT was not sent")
	}
	assert.Equal(t, 1, ra.count(commandCloseContent))
	assert.Zero(t, ra.count(commandGetStatus))
	assert.Empty(t, f.currentLaunch())
}

func TestTracker_UnsafeStatusIsNotPolled(t *testing.T) {
	t.Parallel()
	f, ra, _ := guardedFrontend(t, crashVersion, "")
	holder := &mediaHolder{}
	f.launchedPath = testContent
	holder.set(&models.ActiveMedia{Path: testContent})
	tr := &tracker{frontend: f, activeMedia: holder.get, setActiveMedia: holder.set}

	tr.poll(context.Background())

	assert.Zero(t, ra.count(commandGetStatus))
	assert.NotNil(t, holder.get(), "media is kept when its state cannot be read")
}

func TestNewPlatform_GuardsStatus(t *testing.T) {
	t.Parallel()
	p := newTestablePlatform(afero.NewMemMapFs(), &mocks.MockCommandExecutor{}, clockwork.NewFakeClock(), closedAddr(t))
	assert.NotNil(t, p.frontend.guard)
	assert.Same(t, p.frontend.guard, p.statusGuard())
}

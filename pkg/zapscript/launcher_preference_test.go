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
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errCoreMissing = errors.New("core not installed")

// misterShapedLaunchers is a launcher per system, as MiSTer has, whose
// availability looks at the card the way MiSTer's disc and core launchers
// do. NES has a RetroAchievements core in that group, which is not
// installed, and a second one that is. checks counts availability checks.
// missingCore names a file that does not exist, which the availability
// checks stat.
func misterShapedLaunchers(checks *atomic.Int64, missingCore string) []platforms.Launcher {
	statCard := func(*config.Instance) error {
		checks.Add(1)
		_, err := os.Stat(missingCore)
		if err != nil {
			return errCoreMissing
		}
		return nil
	}
	launchers := make([]platforms.Launcher, 0, 512)
	for _, system := range systemdefs.AllSystems() {
		launchers = append(launchers, platforms.Launcher{
			ID: system.ID, SystemID: system.ID, Folders: []string{system.ID}, Availability: statCard,
		}, platforms.Launcher{
			ID: "RA" + system.ID, SystemID: system.ID, Groups: []string{"RetroAchievements"},
			Availability: statCard,
		})
	}
	launchers = append(launchers, platforms.Launcher{
		ID: "RANES2", SystemID: systemdefs.SystemNES, Groups: []string{"RetroAchievements"},
		Availability: func(*config.Instance) error { checks.Add(1); return nil },
	})
	return launchers
}

// missingCorePath is a core file in a fresh directory, so it never exists.
func missingCorePath(tb testing.TB) string {
	tb.Helper()
	return filepath.Join(tb.TempDir(), "no-such-core.rbf")
}

func preferenceEnv(t testing.TB, launchers []platforms.Launcher) (*mocks.MockPlatform, *platforms.CmdEnv) {
	t.Helper()
	cfg := &config.Instance{}
	cfg.SetLauncherPreference([]string{"RetroAchievements"})
	pl := mocks.NewMockPlatform()
	pl.On("Launchers", mock.Anything).Return(launchers)
	return pl, &platforms.CmdEnv{
		Cfg:       cfg,
		Cmd:       zapscript.Command{Name: "launch.title", AdvArgs: zapscript.NewAdvArgs(map[string]string{})},
		Launchers: &platforms.LauncherSnapshot{},
	}
}

// The global preference picks the same launcher as before: the first
// available one in the preferred group for the system. Only the system's
// launchers in that group are asked whether they are available.
func TestApplyGlobalLauncherPreference_ChecksOnlyCandidates(t *testing.T) {
	t.Parallel()
	var checks atomic.Int64
	pl, env := preferenceEnv(t, misterShapedLaunchers(&checks, missingCorePath(t)))

	got := applyGlobalLauncherPreference(pl, env, systemdefs.SystemNES)

	assert.Equal(t, "RANES2", got)
	assert.Equal(t, "RANES2", env.Cmd.AdvArgs.Get(zapscript.KeyLauncher))
	// The ID match asks nothing (no launcher is called RetroAchievements);
	// the group match asks RANES, then RANES2.
	assert.Equal(t, int64(2), checks.Load())
}

// A system with no available launcher in the group gets no preference.
func TestApplyGlobalLauncherPreference_NoneAvailable(t *testing.T) {
	t.Parallel()
	var checks atomic.Int64
	pl, env := preferenceEnv(t, misterShapedLaunchers(&checks, missingCorePath(t)))

	got := applyGlobalLauncherPreference(pl, env, systemdefs.SystemSNES)

	require.Empty(t, got)
	assert.Equal(t, int64(1), checks.Load())
}

// BenchmarkApplyGlobalLauncherPreference_MiSTerShape resolves a preference
// group across a MiSTer-sized launcher set whose availability checks stat the
// card, as a title launch on a MiSTer with a preference configured does.
func BenchmarkApplyGlobalLauncherPreference_MiSTerShape(b *testing.B) {
	var checks atomic.Int64
	launchers := misterShapedLaunchers(&checks, missingCorePath(b))
	pl, env := preferenceEnv(b, launchers)
	b.ReportAllocs()
	for b.Loop() {
		env.Cmd.AdvArgs = zapscript.NewAdvArgs(map[string]string{})
		if got := applyGlobalLauncherPreference(pl, env, systemdefs.SystemNES); got != "RANES2" {
			b.Fatalf("chose %q", got)
		}
	}
}

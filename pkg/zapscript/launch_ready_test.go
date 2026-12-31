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
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// startingPlatform is never ready to launch: a launch waits until its
// context ends.
type startingPlatform struct {
	*mocks.MockPlatform
}

func (*startingPlatform) WaitForLaunchReady(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func endedContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func TestWaitForLaunchReady_StopsWithTheCommand(t *testing.T) {
	t.Parallel()
	pl := &startingPlatform{MockPlatform: mocks.NewMockPlatform()}

	tests := []struct {
		want error
		env  *platforms.CmdEnv
		name string
	}{
		{
			name: "a newer scan replaced it",
			env:  &platforms.CmdEnv{ServiceCtx: t.Context(), ScanCtx: endedContext(t)},
			want: state.ErrLaunchSuperseded,
		},
		{
			name: "its card was lifted",
			env:  &platforms.CmdEnv{ScanCtx: t.Context(), InstallCtx: endedContext(t)},
			want: context.Canceled,
		},
		{
			// Every scan ends with the service, so this is not a newer scan.
			name: "Core is shutting down",
			env:  &platforms.CmdEnv{ServiceCtx: endedContext(t), ScanCtx: endedContext(t)},
			want: context.Canceled,
		},
		{
			name: "Core is shutting down and the launch had no card",
			env:  &platforms.CmdEnv{ServiceCtx: endedContext(t)},
			want: context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, WaitForLaunchReady(pl, tt.env), tt.want)
		})
	}
}

func TestWaitForLaunchReady_OtherPlatformsDoNotWait(t *testing.T) {
	t.Parallel()
	require.NoError(t, WaitForLaunchReady(mocks.NewMockPlatform(), &platforms.CmdEnv{}))
}

func TestCmdSystem_ReplacedWhileThePlatformStartsLaunchesNothing(t *testing.T) {
	t.Parallel()
	pl := &startingPlatform{MockPlatform: mocks.NewMockPlatform()}

	result, err := cmdSystem(pl, platforms.CmdEnv{
		Cmd: zapscript.Command{
			Name: "launch.system", Args: []string{"NES"}, AdvArgs: zapscript.NewAdvArgs(map[string]string{}),
		},
		Cfg:     &config.Instance{},
		ScanCtx: endedContext(t),
	})

	require.ErrorIs(t, err, state.ErrLaunchSuperseded)
	assert.False(t, result.MediaChanged)
	pl.AssertNotCalled(t, "LaunchSystem", mock.Anything, mock.Anything)
}

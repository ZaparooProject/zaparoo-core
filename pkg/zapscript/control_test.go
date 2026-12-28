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
	"errors"
	"testing"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRunControlScript_ExecutePolicy(t *testing.T) {
	t.Parallel()

	for _, blocked := range []bool{false, true} {
		name := "without allowlist"
		if blocked {
			name = "explicitly blocked"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Instance{}
			if blocked {
				require.NoError(t, cfg.LoadTOML(`[zapscript]
block_commands = ["execute"]`))
			}
			// Expand to malformed shell quoting to reach command validation
			// without launching a process.
			exprEnv := &gozapscript.ArgExprEnv{Device: gozapscript.ExprEnvDevice{Hostname: "'"}}
			err := RunControlScript(
				t.Context(), mocks.NewMockPlatform(), cfg, nil, "**execute:[[device.hostname]]", exprEnv,
			)
			if blocked {
				require.ErrorIs(t, err, ErrCommandBlocked)
			} else {
				require.ErrorContains(t, err, "failed to parse execute command")
			}
		})
	}
}

func TestRunControlScript_ZapLinkCannotExecute(t *testing.T) {
	t.Parallel()

	const linkURL = "https://zaplink.example.com/control"
	userDB := &testhelpers.MockUserDBI{}
	userDB.On("GetZapLinkHost", "https://zaplink.example.com").Return(true, true, nil)
	userDB.On("GetZapLinkCache", linkURL).Return("**execute:[[device.hostname]]", nil)
	userDB.On("UpdateZapLinkCache", mock.Anything, mock.Anything).Return(nil).Maybe()
	db := &database.Database{UserDB: userDB}

	cfg := &config.Instance{}
	require.NoError(t, cfg.LoadTOML(`[zapscript]
allow_execute = [".*"]`))
	exprEnv := &gozapscript.ArgExprEnv{Device: gozapscript.ExprEnvDevice{Hostname: "'"}}
	err := RunControlScript(t.Context(), mocks.NewMockPlatform(), cfg, db, "**echo:"+linkURL, exprEnv)
	require.ErrorIs(t, err, ErrRemoteSource)
	userDB.AssertExpectations(t)
}

func TestRunControlScript_SingleCommand(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	mockPlatform.On("KeyboardPress", "{f2}").Return(nil)

	cfg := &config.Instance{}
	exprEnv := gozapscript.ArgExprEnv{Platform: "test"}

	err := RunControlScript(context.Background(), mockPlatform, cfg, nil, "**input.keyboard:{f2}", &exprEnv)
	require.NoError(t, err)
	mockPlatform.AssertCalled(t, "KeyboardPress", "{f2}")
}

func TestRunControlScript_MultiCommand(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	mockPlatform.On("KeyboardPress", "{f2}").Return(nil)
	mockPlatform.On("KeyboardPress", "{f5}").Return(nil)

	cfg := &config.Instance{}
	exprEnv := gozapscript.ArgExprEnv{Platform: "test"}

	err := RunControlScript(
		context.Background(), mockPlatform, cfg, nil,
		"**input.keyboard:{f2}||**input.keyboard:{f5}", &exprEnv,
	)
	require.NoError(t, err)
	mockPlatform.AssertCalled(t, "KeyboardPress", "{f2}")
	mockPlatform.AssertCalled(t, "KeyboardPress", "{f5}")
}

// A failing command has been logged by RunCommand, so the control script's
// error says so; a refused script never ran a command and does not.
func TestRunControlScript_CommandFailureIsLogged(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")
	keyErr := errors.New("no keyboard")
	mockPlatform.On("KeyboardPress", "{f2}").Return(keyErr)

	err := RunControlScript(context.Background(), mockPlatform, &config.Instance{}, nil, "**input.keyboard:{f2}", nil)
	require.ErrorIs(t, err, keyErr)
	assert.True(t, IsLoggedRunError(err))

	err = RunControlScript(context.Background(), mockPlatform, &config.Instance{}, nil, "**launch:/path/to/game", nil)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	assert.False(t, IsLoggedRunError(err))
}

func TestRunControlScript_RejectsLaunchCommands(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	err := RunControlScript(context.Background(), mockPlatform, &config.Instance{}, nil, "**launch:/path/to/game", nil)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	assert.Contains(t, err.Error(), "launch")
}

func TestRunControlScript_RejectsPlaylistCommands(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	err := RunControlScript(context.Background(), mockPlatform, &config.Instance{}, nil, "**playlist.play", nil)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	assert.Contains(t, err.Error(), "playlist.play")
}

func TestRunControlScript_EmptyScript(t *testing.T) {
	t.Parallel()

	err := RunControlScript(context.Background(), nil, &config.Instance{}, nil, "", nil)
	require.Error(t, err)
}

func TestRunControlScript_InvalidSyntax(t *testing.T) {
	t.Parallel()

	err := RunControlScript(context.Background(), nil, &config.Instance{}, nil, "**", nil)
	require.Error(t, err)
}

func TestRunControlScript_RejectsBeforeExecuting(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	// Valid command first, then a forbidden launch command.
	// The valid command must NOT execute.
	err := RunControlScript(
		context.Background(), mockPlatform, &config.Instance{}, nil,
		"**input.keyboard:{f2}||**launch:/path/to/game", nil,
	)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	mockPlatform.AssertNotCalled(t, "KeyboardPress", "{f2}")
}

func TestRunControlScript_RejectsPlaylistInMultiCommand(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	err := RunControlScript(
		context.Background(), mockPlatform, &config.Instance{}, nil,
		"**input.keyboard:{f2}||**playlist.play", nil,
	)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	mockPlatform.AssertNotCalled(t, "KeyboardPress", "{f2}")
}

func TestRunControlScript_RejectsControlCommand(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	err := RunControlScript(context.Background(), mockPlatform, &config.Instance{}, nil, "**control:toggle_pause", nil)
	require.ErrorIs(t, err, ErrControlCommandNotAllowed)
	assert.Contains(t, err.Error(), "control")
}

func TestRunControlScript_StopsWhenContextCanceled(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := RunControlScript(ctx, mockPlatform, &config.Instance{}, nil, "**input.keyboard:{f2}", nil)
	require.ErrorIs(t, err, context.Canceled)
	mockPlatform.AssertNotCalled(t, "KeyboardPress", "{f2}")
}

func TestRunControlScript_CancelsMidExecution(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("test")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mockPlatform.On("KeyboardPress", "{f2}").
		Run(func(_ mock.Arguments) { cancel() }).
		Return(nil)

	err := RunControlScript(
		ctx, mockPlatform, &config.Instance{}, nil,
		"**input.keyboard:{f2}||**input.keyboard:{f3}", nil,
	)
	require.ErrorIs(t, err, context.Canceled)
	mockPlatform.AssertCalled(t, "KeyboardPress", "{f2}")
	mockPlatform.AssertNotCalled(t, "KeyboardPress", "{f3}")
}

func TestIsControlCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cmdName string
		want    bool
	}{
		{name: "control", cmdName: gozapscript.ZapScriptCmdControl, want: true},
		{name: "launch is not control", cmdName: "launch", want: false},
		{name: "stop is not control", cmdName: "stop", want: false},
		{name: "empty string", cmdName: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsControlCommand(tt.cmdName))
		})
	}
}

// TestIsControlAllowed_BlocksMediaDBReadingCommands guards the media.control
// bypass in pkg/api/request_priority.go's isMediaDBFreeInstantMethod: that
// bypass skips wsMediaDBMu for media.control on the assumption that
// isControlAllowed rejects every command capable of reading MediaDB (only
// IsMediaLaunchingCommand's set does, via launch.go/titles.go/control_cmd.go).
// If a future MediaDB-reading command is ever added without being folded into
// IsMediaLaunchingCommand (or otherwise blocked here), it would run through
// media.control's uncontended path and could overlap an exclusive indexing or
// tag-update transaction. This test must keep failing for every such command.
func TestIsControlAllowed_BlocksMediaDBReadingCommands(t *testing.T) {
	t.Parallel()

	mediaDBReadingCommands := []string{
		gozapscript.ZapScriptCmdLaunch,
		gozapscript.ZapScriptCmdLaunchSystem,
		gozapscript.ZapScriptCmdLaunchRandom,
		gozapscript.ZapScriptCmdLaunchSearch,
		gozapscript.ZapScriptCmdLaunchTitle,
		gozapscript.ZapScriptCmdLaunchLast,
		gozapscript.ZapScriptCmdMisterMGL,
		gozapscript.ZapScriptCmdRandom, // deprecated alias for launch.random
		gozapscript.ZapScriptCmdSystem, // deprecated alias for launch.system
	}

	for _, cmdName := range mediaDBReadingCommands {
		t.Run(cmdName, func(t *testing.T) {
			t.Parallel()
			assert.False(t, isControlAllowed(cmdName),
				"%s reads MediaDB and must be rejected in control context", cmdName)
		})
	}
}

func TestIsPlaylistCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cmdName string
		want    bool
	}{
		{name: "playlist.play", cmdName: gozapscript.ZapScriptCmdPlaylistPlay, want: true},
		{name: "playlist.stop", cmdName: gozapscript.ZapScriptCmdPlaylistStop, want: true},
		{name: "playlist.next", cmdName: gozapscript.ZapScriptCmdPlaylistNext, want: true},
		{name: "playlist.previous", cmdName: gozapscript.ZapScriptCmdPlaylistPrevious, want: true},
		{name: "playlist.goto", cmdName: gozapscript.ZapScriptCmdPlaylistGoto, want: true},
		{name: "playlist.pause", cmdName: gozapscript.ZapScriptCmdPlaylistPause, want: true},
		{name: "playlist.load", cmdName: gozapscript.ZapScriptCmdPlaylistLoad, want: true},
		{name: "playlist.open", cmdName: gozapscript.ZapScriptCmdPlaylistOpen, want: true},
		{name: "launch is not playlist", cmdName: "launch", want: false},
		{name: "control is not playlist", cmdName: gozapscript.ZapScriptCmdControl, want: false},
		{name: "input.keyboard is not playlist", cmdName: "input.keyboard", want: false},
		{name: "empty string", cmdName: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsPlaylistCommand(tt.cmdName))
		})
	}
}

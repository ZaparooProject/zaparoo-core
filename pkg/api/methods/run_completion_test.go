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

package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runTestTimeout = 2 * time.Second

// runTestEnv stands in for the service worker: it owns the unbuffered token
// queue so a test can receive the token run queued and complete it however
// the case requires.
type runTestEnv struct {
	st      *state.State
	queue   chan *tokens.Token
	notifCh <-chan models.Notification
}

func newRunTestEnv(t *testing.T) *runTestEnv {
	t.Helper()

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	st, notifCh := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(func() {
		st.StopService()
		for {
			select {
			case <-notifCh:
			default:
				return
			}
		}
	})

	return &runTestEnv{st: st, queue: make(chan *tokens.Token), notifCh: notifCh}
}

func (e *runTestEnv) requestEnv(ctx context.Context, text string) requests.RequestEnv {
	return requests.RequestEnv{
		Context:    ctx,
		State:      e.st,
		TokenQueue: e.queue,
		Params:     []byte(fmt.Sprintf(`{"text":%q}`, text)),
	}
}

// runFailed returns the next run.failed notification.
func (e *runTestEnv) runFailed(t *testing.T) models.RunFailedParams {
	t.Helper()
	return nextRunFailed(t, e.notifCh)
}

func nextRunFailed(t *testing.T, ns <-chan models.Notification) models.RunFailedParams {
	t.Helper()
	deadline := time.After(runTestTimeout)
	for {
		select {
		case n := <-ns:
			if n.Method != models.NotificationRunFailed {
				continue
			}
			var params models.RunFailedParams
			require.NoError(t, json.Unmarshal(n.Params, &params))
			return params
		case <-deadline:
			t.Fatal("no run.failed notification")
			return models.RunFailedParams{}
		}
	}
}

func (e *runTestEnv) receiveToken(t *testing.T) tokens.Token {
	t.Helper()

	select {
	case tok := <-e.queue:
		require.NotNil(t, tok)
		require.Equal(t, tokens.SourceAPI, tok.Source)
		require.NotNil(t, tok.Completion, "API tokens must carry a completion")
		return *tok
	case <-time.After(runTestTimeout):
		t.Fatal("run handler did not queue a token")
		return tokens.Token{}
	}
}

type runOutcome struct {
	result any
	err    error
}

func startRun(env requests.RequestEnv) <-chan runOutcome { //nolint:gocritic // mirrors handler signature
	out := make(chan runOutcome, 1)
	go func() {
		result, err := HandleRun(env)
		out <- runOutcome{result: result, err: err}
	}()
	return out
}

func waitRun(t *testing.T, out <-chan runOutcome) runOutcome {
	t.Helper()

	select {
	case o := <-out:
		return o
	case <-time.After(runTestTimeout):
		t.Fatal("run handler did not return")
		return runOutcome{}
	}
}

func requireCategory(t *testing.T, err error, category string) {
	t.Helper()

	require.Error(t, err)
	var catErr *models.CategorizedError
	require.ErrorAs(t, err, &catErr)
	assert.Equal(t, category, catErr.Category)
}

func TestHandleRunWaitsForCompletionThenSucceeds(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	out := startRun(env.requestEnv(context.Background(), "**launch.system:snes"))
	tok := env.receiveToken(t)

	select {
	case o := <-out:
		t.Fatalf("run returned before execution completed: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}

	require.True(t, tok.Completion.Complete(nil))
	o := waitRun(t, out)
	require.NoError(t, o.err)
	assert.Equal(t, NoContent{}, o.result)
}

// Over-long text is rejected before it reaches the redaction in the debug
// log or the token queue, so neither the API goroutine nor the service worker
// ever parses it.
func TestHandleRunRejectsOversizedScript(t *testing.T) {
	t.Parallel()

	oversized := "**launch:" + strings.Repeat("A", zapscript.MaxScriptLength)

	t.Run("object params", func(t *testing.T) {
		t.Parallel()
		env := newRunTestEnv(t)
		o := waitRun(t, startRun(env.requestEnv(context.Background(), oversized)))

		require.ErrorIs(t, o.err, zapscript.ErrScriptTooLong)
		select {
		case tok := <-env.queue:
			t.Fatalf("run queued an over-long token: %d bytes", len(tok.Text))
		default:
		}
		// Refused before the queue, but still a failed run: clients are told,
		// without the oversized text.
		failed := env.runFailed(t)
		assert.Equal(t, tokens.SourceAPI, failed.Source)
		assert.Equal(t, models.ErrorCategoryInvalidScript, failed.Category)
		assert.Empty(t, failed.Script)
	})

	t.Run("bare string params", func(t *testing.T) {
		t.Parallel()
		env := newRunTestEnv(t)
		reqEnv := env.requestEnv(context.Background(), "")
		reqEnv.Params = []byte(fmt.Sprintf("%q", oversized))

		o := waitRun(t, startRun(reqEnv))

		require.ErrorIs(t, o.err, zapscript.ErrScriptTooLong)
		select {
		case tok := <-env.queue:
			t.Fatalf("run queued an over-long token: %d bytes", len(tok.Text))
		default:
		}
		// Refused before the queue, but still a failed run: clients are told,
		// without the oversized text.
		failed := env.runFailed(t)
		assert.Equal(t, tokens.SourceAPI, failed.Source)
		assert.Equal(t, models.ErrorCategoryInvalidScript, failed.Category)
		assert.Empty(t, failed.Script)
	})
}

func TestHandleRunReportsExecutionFailureByCategory(t *testing.T) {
	t.Parallel()

	const leakedPath = "/media/fat/games/SNES/Secret Game.sfc"

	tests := []struct {
		cause    error
		params   map[string]string
		name     string
		category string
		message  string
		reason   string
	}{
		{
			name:     "script already running",
			cause:    fmt.Errorf("failed to forward command: %w", platforms.ErrScriptAlreadyRunning),
			category: models.ErrorCategoryBusy,
			message:  "a script is already running",
		},
		{
			name:     "launch in progress",
			cause:    fmt.Errorf("launch guard: %w", state.ErrLaunchInProgress),
			category: models.ErrorCategoryBusy,
			message:  "another launch is in progress",
		},
		{
			name:     "media launch in progress",
			cause:    state.ErrMediaLaunchInProgress,
			category: models.ErrorCategoryBusy,
			message:  "another launch is in progress",
		},
		{
			name:     "file not found",
			cause:    fmt.Errorf("failed to run zapscript command: %w: %s", zapscript.ErrFileNotFound, leakedPath),
			category: models.ErrorCategoryMediaNotFound,
			message:  "file not found",
		},
		{
			name:     "no title match",
			cause:    fmt.Errorf("resolve %s: %w", leakedPath, titles.ErrNoMatch),
			category: models.ErrorCategoryMediaNotFound,
			message:  "no matching game found",
		},
		{
			name:     "low confidence match",
			cause:    titles.ErrLowConfidence,
			category: models.ErrorCategoryMediaNotFound,
			message:  "no matching game found",
		},
		{
			name:     "run zapscript disabled",
			cause:    state.ErrRunZapScriptDisabled,
			category: models.ErrorCategoryDisabled,
			message:  "ZapScript execution is disabled",
		},
		{
			name:     "parse failure",
			cause:    fmt.Errorf("failed to parse script: %w: parse error at 3", zapscript.ErrInvalidScript),
			category: models.ErrorCategoryInvalidScript,
			message:  "ZapScript is invalid",
		},
		{
			name:     "unknown command",
			cause:    fmt.Errorf("%w: nonexistent.cmd", zapscript.ErrUnknownCommand),
			category: models.ErrorCategoryInvalidScript,
			message:  "unknown command",
		},
		{
			name:     "unsupported control action",
			cause:    fmt.Errorf("wrapped: %w", zapscript.ErrUnsupportedControlAction),
			category: models.ErrorCategoryInvalidScript,
			message:  "ZapScript is invalid",
		},
		{
			name:     "unknown system",
			cause:    fmt.Errorf("%w: neo", systemdefs.ErrUnknownSystem),
			category: models.ErrorCategoryInvalidScript,
			message:  "unknown system",
		},
		{
			name:     "invalid next action",
			cause:    state.ErrInvalidNextAction,
			category: models.ErrorCategoryInvalidScript,
			message:  "ZapScript is invalid",
		},
		{
			name:     "command blocked",
			cause:    fmt.Errorf("%w: shell", zapscript.ErrCommandBlocked),
			category: models.ErrorCategoryBlocked,
			message:  "ZapScript execution was blocked",
		},
		{
			name:     "hook blocked launch",
			cause:    fmt.Errorf("%w: %w", state.ErrLaunchBlockedByHook, errors.New("hook exit 1")),
			category: models.ErrorCategoryBlocked,
			message:  "blocked by a launch hook",
		},
		{
			name:     "profile required",
			cause:    state.ErrLaunchRequiresProfile,
			category: models.ErrorCategoryBlocked,
			message:  "a profile must be chosen first",
		},
		{
			name:     "execute denied by allow_execute",
			cause:    fmt.Errorf("%w: %s", zapscript.ErrExecuteNotAllowed, leakedPath),
			category: models.ErrorCategoryBlocked,
			message:  "ZapScript execution was blocked",
		},
		{
			name:     "http denied by allow_http",
			cause:    fmt.Errorf("%w: %s", zapscript.ErrHTTPNotAllowed, "http://example.com/x"),
			category: models.ErrorCategoryBlocked,
			message:  "ZapScript execution was blocked",
		},
		{
			name:     "command refused for a remote source",
			cause:    zapscript.ErrRemoteSource,
			category: models.ErrorCategoryBlocked,
			message:  "ZapScript execution was blocked",
		},
		{
			name:     "playtime limit",
			cause:    fmt.Errorf("%w: daily (2h0m0s / 1h0m0s)", playtime.ErrLimitReached),
			category: models.ErrorCategoryPlaytimeLimit,
			message:  "playtime limit reached",
		},
		{
			name: "coded launcher repair carries its reason and names",
			cause: fmt.Errorf("launch failed for %s: %w", leakedPath,
				platforms.NewLaunchRepairErrorWithReason(platforms.LaunchRepairLauncherPluginMissing,
					map[string]string{"launcher": "RetroArch", "plugin": "Mesen"},
					"this launcher's plugin for this system is not installed")),
			category: models.ErrorCategoryLaunchRepair,
			message:  "this launcher's plugin for this system is not installed",
			reason:   "launcher_plugin_missing",
			params:   map[string]string{"launcher": "RetroArch", "plugin": "Mesen"},
		},
		{
			name: "a repair error with no code is unspecified",
			cause: fmt.Errorf("launch failed for %s: %w", leakedPath,
				platforms.NewLaunchRepairError("allow storage access in system settings")),
			category: models.ErrorCategoryLaunchRepair,
			message:  "allow storage access in system settings",
			reason:   "unspecified",
		},
		{
			name:     "invalid repair message stays generic",
			cause:    platforms.NewLaunchRepairError("invalid\nmessage"),
			category: models.ErrorCategoryLaunchRepair,
			message:  "launch request could not be completed",
			reason:   "unspecified",
		},
		{
			name:     "unclassified failure",
			cause:    errors.New("launcher exploded while opening " + leakedPath),
			category: models.ErrorCategoryExecutionFailed,
			message:  "ZapScript execution failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newRunTestEnv(t)
			out := startRun(env.requestEnv(context.Background(), "**launch:"+leakedPath))
			tok := env.receiveToken(t)
			require.True(t, tok.Completion.Complete(tt.cause))

			o := waitRun(t, out)
			assert.Nil(t, o.result)
			requireCategory(t, o.err, tt.category)
			assert.Equal(t, tt.message, o.err.Error())
			assert.NotContains(t, o.err.Error(), leakedPath)
			require.ErrorIs(t, o.err, tt.cause, "cause must stay reachable for logging")

			var catErr *models.CategorizedError
			require.ErrorAs(t, o.err, &catErr)
			assert.Equal(t, tt.reason, catErr.Reason, "only launch repair carries a reason")
			assert.Equal(t, tt.params, catErr.Params)
		})
	}
}

func TestHandleRunCancelledWhileWaiting(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := startRun(env.requestEnv(ctx, "**launch.system:snes"))
	tok := env.receiveToken(t)

	cancel()
	o := waitRun(t, out)
	requireCategory(t, o.err, models.ErrorCategoryCancelled)
	require.ErrorIs(t, o.err, context.Canceled)

	// The worker finishing later must neither block nor be double-counted.
	assert.True(t, tok.Completion.Complete(nil))
	assert.False(t, tok.Completion.Complete(nil))
}

func TestHandleRunTimesOutWhileWaiting(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	out := startRun(env.requestEnv(ctx, "**launch.system:snes"))
	tok := env.receiveToken(t)

	o := waitRun(t, out)
	requireCategory(t, o.err, models.ErrorCategoryTimeout)
	require.ErrorIs(t, o.err, context.DeadlineExceeded)

	assert.True(t, tok.Completion.Complete(nil))
}

func TestHandleRunReturnsUnavailableOnShutdown(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	// Production derives the request context from the service context, so a
	// shutdown cancels the request too; the handler must report shutdown,
	// not a plain cancellation.
	ctx, cancel := context.WithCancel(env.st.GetContext())
	defer cancel()
	out := startRun(env.requestEnv(ctx, "**launch.system:snes"))
	tok := env.receiveToken(t)

	env.st.StopService()
	o := waitRun(t, out)
	requireCategory(t, o.err, models.ErrorCategoryUnavailable)
	require.ErrorIs(t, o.err, context.Canceled)

	assert.True(t, tok.Completion.Complete(errors.New("service shutting down")))
}

// Shutdown stops a running script by cancelling the launcher context, so the
// completion carries whatever the command made of that cancellation. Reporting
// it verbatim would blame the caller's script for the service going away.
func TestHandleRunReportsUnavailableWhenExecutionFailsDuringShutdown(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	out := startRun(env.requestEnv(context.Background(), "**launch.system:snes"))
	tok := env.receiveToken(t)

	env.st.StopService()
	require.True(t, tok.Completion.Complete(
		fmt.Errorf("failed to run zapscript command: %w", context.Canceled)))

	o := waitRun(t, out)
	requireCategory(t, o.err, models.ErrorCategoryUnavailable)
	assert.Equal(t, "service is shutting down", o.err.Error())
}

func TestHandleRunReturnsUnavailableWhenShutdownPreemptsQueueing(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	env.st.StopService()
	// Nobody reads the queue, so only the cancelled context can release run.
	o := waitRun(t, startRun(env.requestEnv(env.st.GetContext(), "**launch.system:snes")))
	requireCategory(t, o.err, models.ErrorCategoryUnavailable)
}

func TestHandleRunPrefersCompletedResultOverCancellation(t *testing.T) {
	t.Parallel()

	env := newRunTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := startRun(env.requestEnv(ctx, "**launch.system:snes"))
	tok := env.receiveToken(t)

	require.True(t, tok.Completion.Complete(nil))
	cancel()

	o := waitRun(t, out)
	require.NoError(t, o.err, "a finished script must not be reported as cancelled")
	assert.Equal(t, NoContent{}, o.result)
}

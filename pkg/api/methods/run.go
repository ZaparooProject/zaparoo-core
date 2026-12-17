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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/middleware"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/runfailure"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"
	"golang.org/x/text/unicode/norm"
)

// ErrNotAllowed is returned when a run request is not allowed.
var ErrNotAllowed = errors.New("not allowed")

// NoContent is the success value for methods that return nothing. It marshals
// as JSON null so a void method's response carries "result": null, which is
// what the API docs publish and what these methods sent before this sentinel
// replaced a bare nil result.
type NoContent struct{}

// MarshalJSON must keep a value receiver: handlers return NoContent{} as an
// any, and encoding/json only finds a pointer-receiver marshaller on an
// addressable value.
func (NoContent) MarshalJSON() ([]byte, error) {
	return []byte("null"), nil
}

// runParamsForLog returns a copy of run params with any bearer credential in
// the ZapScript removed, so a profile card run through the API cannot leave
// its switch ID in the logs.
func runParamsForLog(params *models.RunParams) models.RunParams {
	safe := *params
	if safe.Text != nil {
		redacted := zapscript.RedactScript(*safe.Text)
		safe.Text = &redacted
	}
	if safe.Data != nil && safe.Text != nil && zapscript.HasSensitiveScript(*params.Text) {
		empty := ""
		safe.Data = &empty
	}
	return safe
}

func HandleRun(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received run request")

	if len(env.Params) == 0 {
		return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrMissingParams)
	}

	var t tokens.Token

	var params models.RunParams
	err := json.Unmarshal(env.Params, &params)
	if err == nil {
		// Validate the params
		if err := validation.DefaultValidator.Validate(&params); err != nil {
			log.Warn().Err(err).Msg("invalid params")
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}

		// Bound the text before anything parses it, including the redaction
		// below.
		if params.Text != nil {
			if lenErr := zapscript.ValidateScriptLength(*params.Text); lenErr != nil {
				return nil, rejectOversizedRun(env.State, lenErr)
			}
		}

		if e := log.Debug(); e.Enabled() {
			e.Msgf("unmarshalled run params: %+v", runParamsForLog(&params))
		}

		if params.Type != nil {
			t.Type = *params.Type
		}

		if params.UID != nil {
			t.UID = *params.UID
		}

		if params.Text != nil {
			t.Text = norm.NFC.String(*params.Text)
		}

		if params.Data != nil {
			t.Data = strings.ToLower(*params.Data)
			t.Data = strings.ReplaceAll(t.Data, " ", "")

			if _, err := hex.DecodeString(t.Data); err != nil {
				return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
			}
		}

		if t.UID == "" && t.Text == "" && t.Data == "" {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}

		if params.Unsafe {
			t.Unsafe = true
		}
	} else {
		log.Debug().Msg("could not unmarshal run params, trying string")

		var text string
		err := json.Unmarshal(env.Params, &text)
		if err != nil {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams)
		}

		if text == "" {
			return nil, models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrMissingParams)
		}

		if lenErr := zapscript.ValidateScriptLength(text); lenErr != nil {
			return nil, rejectOversizedRun(env.State, lenErr)
		}

		t.Text = norm.NFC.String(text)
	}

	t.ScanTime = time.Now()
	t.Source = tokens.SourceAPI
	t.Completion = tokens.NewCompletion()
	// Anyone but a paired admin is a caller the kiosk lock would cap, so
	// their script is card text as far as the lock goes. It is marked
	// whether or not the device is locked now: the lock is consulted as
	// each command runs, and may engage while this one waits its turn. A
	// paired admin's script runs as it would on an unlocked device, though
	// what it launches still answers to the content rule.
	if requestGrant(&env).Role != permissions.RoleAdmin {
		env.Kiosk.GuardToken(&t)
	}

	env.State.SetActiveCard(t)
	queued := t
	select {
	case env.TokenQueue <- &queued:
	case <-env.Context.Done():
		return nil, runContextError(&env, env.Context.Err())
	}

	// The worker completes every queued token exactly once (preflight
	// rejection, execution result, or recovered panic), so waiting here is
	// safe. Cancellation, timeout, or shutdown only stop the wait: the
	// worker's buffered completion still succeeds and execution that has
	// already started is not rolled back.
	select {
	case err := <-t.Completion.Done():
		return runResult(&env, err)
	case <-env.Context.Done():
		// A result that landed at the same instant wins, so the caller never
		// sees "cancelled" for a script that actually finished.
		select {
		case err := <-t.Completion.Done():
			return runResult(&env, err)
		default:
		}
		return nil, runContextError(&env, env.Context.Err())
	}
}

// runResult maps a terminal result onto the API response. Shutdown is checked
// before the error itself: cancelling the launcher context is how shutdown
// stops a running script, so the failure that surfaces is whatever the
// command made of the cancellation, and reporting that verbatim would tell
// the caller its script was broken rather than that the service went away.
func runResult(env *requests.RequestEnv, err error) (any, error) {
	if err == nil {
		return NoContent{}, nil
	}
	if env.State.GetContext().Err() != nil {
		return nil, models.CategorizedErr(models.ErrorCategoryUnavailable,
			"service is shutting down", err)
	}
	return nil, runError(err)
}

// runContextError explains why run stopped waiting. Shutdown is checked first
// because it also cancels the request context, and the caller should learn
// the service is going away rather than that its own request was cancelled.
func runContextError(env *requests.RequestEnv, ctxErr error) error {
	switch {
	case env.State.GetContext().Err() != nil:
		return models.CategorizedErr(models.ErrorCategoryUnavailable,
			"service is shutting down", ctxErr)
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return models.CategorizedErr(models.ErrorCategoryTimeout,
			"timed out waiting for ZapScript to complete; anything already started continues", ctxErr)
	default:
		return models.CategorizedErr(models.ErrorCategoryCancelled,
			"request cancelled; anything already started continues", ctxErr)
	}
}

// notifyOversizedRun reports a run request refused for its length. It never
// reached the queue, so nothing downstream reports it, and the script itself
// is left out: redacting it would mean parsing it.
func notifyOversizedRun(st *state.State, err error) {
	if st == nil {
		return
	}
	runfailure.Notify(st.Notifications, &tokens.Token{Source: tokens.SourceAPI}, err, nil)
}

// rejectOversizedRun reports the refused run and returns the error the
// caller gets.
func rejectOversizedRun(st *state.State, err error) error {
	notifyOversizedRun(st, err)
	return scriptTooLongErr(err)
}

// scriptTooLongErr categorizes the length rejection as an invalid script.
// Every other reason a script will not run reports that category, and reusing
// it means a client already branching on the category handles this without a
// change; the message says which limit was exceeded.
func scriptTooLongErr(err error) error {
	return models.CategorizedErr(models.ErrorCategoryInvalidScript, err.Error(), err)
}

// runError maps a terminal execution error onto a stable category with a
// message that carries no filesystem paths or token contents. The cause is
// kept for logging and errors.Is.
func runError(err error) error {
	category, message := runfailure.Classify(err)
	var repair *platforms.LaunchRepairError
	if category == models.ErrorCategoryLaunchRepair && errors.As(err, &repair) {
		// The reason and its bounded display names are the contract; the
		// message is the fallback for a client that only reads it.
		return models.CategorizedDetailErr(category, message,
			string(repair.Reason()), repair.Params(), err)
	}
	return models.CategorizedErr(category, message, err)
}

func isLocalRequest(r *http.Request) bool {
	return middleware.IsLocalRequest(r)
}

func HandleRunRest(
	cfg *config.Instance,
	st *state.State,
	itq chan<- *tokens.Token,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Info().Msg("received REST run request")

		text := chi.URLParam(r, "*")
		if r.URL.RawPath != "" {
			var err error
			text, err = url.PathUnescape(text)
			if err != nil {
				http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
				return
			}
		}

		// IsRunAllowed parses the text, so bound it first.
		if err := zapscript.ValidateScriptLength(text); err != nil {
			log.Warn().Err(err).Msg("rejecting over-long REST run request")
			notifyOversizedRun(st, err)
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}

		if !isLocalRequest(r) && !cfg.IsRunAllowed(text) {
			log.Warn().Msg("REST run not allowed")
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}

		log.Info().Msg("running token via REST")

		t := tokens.Token{
			Text:     norm.NFC.String(text),
			ScanTime: time.Now(),
			Source:   tokens.SourceAPI,
		}
		// The REST run endpoint carries no paired identity, so its text is
		// always held to the kiosk command policy.
		st.Kiosk().GuardToken(&t)

		st.SetActiveCard(t)
		select {
		case itq <- &t:
		case <-r.Context().Done():
			return
		case <-st.GetContext().Done():
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
	}
}

func HandleStop(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received stop request")

	// Call off a launch still settling before waiting for it: a launch that
	// is replacing a game waits on the launcher context before starting the
	// new one, and would otherwise start it only for this stop to end it a
	// moment later. Done before before_exit, so a launch that hook starts
	// gets the fresh context.
	env.State.LauncherManager().NewContext()

	// Deliberately before the media stop gate: a before_exit script may launch
	// media, which takes the read side of the same gate that AcquireMediaStop
	// holds exclusively. Firing this after the line below deadlocks.
	outgoingGen, hadMedia := env.State.ActiveMediaReadyGeneration()
	env.State.RunBeforeExitHook()

	release, err := env.State.AcquireMediaStop(env.Context)
	if err != nil {
		return nil, fmt.Errorf("wait for in-flight media launch: %w", err)
	}
	defer release()

	// The stop goes ahead without waiting for the media to be ready: a load
	// can take minutes, and a caller that gives up first loses its stop. A
	// game that appears after the stop has landed is stopped by state.

	// A before_exit script can launch media of its own. Stopping now would
	// kill what the hook just started instead of what the caller asked to stop.
	if env.State.ActiveMediaReplacedSince(outgoingGen, hadMedia) {
		log.Info().Msg("before_exit replaced the outgoing media, leaving it running")
		return NoContent{}, nil
	}

	// Native audio has no process or core for the platform to stop, so the
	// platform stop would clear its media and leave the track playing.
	if media := env.State.ActiveMedia(); media != nil &&
		media.LauncherID == platforms.NativeAudioLauncherID && env.PlaybackManager != nil {
		cancelStop := env.State.RecordMediaStop(models.MediaStopReasonStopped)
		if err := env.PlaybackManager.Stop(mediaslot.Primary); err != nil {
			cancelStop()
			return nil, fmt.Errorf("failed to stop native audio: %w", err)
		}
		env.State.ClearActiveMediaIf(func(m *models.ActiveMedia) bool {
			return m != nil && m.LauncherID == platforms.NativeAudioLauncherID
		})
		return NoContent{}, nil
	}

	// StopActiveLauncher reports a failure only when the media is known to
	// still be running; "nothing was active" is still a success.
	cancelStop := env.State.RecordMediaStop(models.MediaStopReasonStopped)
	if err := env.Platform.StopActiveLauncher(platforms.StopForMenu); err != nil {
		cancelStop()
		return nil, fmt.Errorf("failed to stop active launcher: %w", err)
	}
	return NoContent{}, nil
}

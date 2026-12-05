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
	"errors"
	"fmt"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/runfailure"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

func HandleMediaControl(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	var params models.MediaControlParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	slot, err := mediaslot.Normalize(params.Slot)
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid slot: %w", err)
	}

	media := env.State.ActiveMedia()
	if slot == mediaslot.Background {
		media = env.State.BackgroundMedia()
	}
	if media == nil {
		return nil, models.ClientErrf(models.ErrorCategoryNotFound, "no active media")
	}

	if env.LauncherCache == nil || media.LauncherID == "" {
		return nil, models.ClientErrf(models.ErrorCategoryUnsupported, "no launcher associated with active media")
	}

	launcher := env.LauncherCache.GetLauncherByID(media.LauncherID)
	if launcher == nil {
		return nil, fmt.Errorf("launcher not found: %s", media.LauncherID)
	}

	if len(launcher.Controls) == 0 {
		return nil, models.ClientErrf(models.ErrorCategoryUnsupported,
			"launcher %s: %w", media.LauncherID, zapscript.ErrNoControlCapabilities)
	}

	control, ok := launcher.Controls[params.Action]
	if !ok {
		return nil, models.ClientErrf(models.ErrorCategoryUnsupported,
			"action %q not supported by launcher %s", params.Action, media.LauncherID)
	}

	log.Info().Str("action", params.Action).Str("launcher", media.LauncherID).Msg("executing media control action")

	controlArgs := params.Args
	if media.LauncherID == platforms.NativeAudioLauncherID {
		controlArgs = make(map[string]string, len(params.Args)+1)
		for k, v := range params.Args {
			controlArgs[k] = v
		}
		controlArgs[string(gozapscript.KeySlot)] = slot
	}

	// A stop control ends the media from Core's side, so it is recorded here
	// once for every launcher instead of inside each launcher's control.
	cancelStop := func() {}
	if params.Action == platforms.ControlStop && slot == mediaslot.Primary {
		cancelStop = env.State.RecordMediaStop(models.MediaStopReasonStopped)
	}

	switch {
	case control.Func != nil:
		err = control.Func(env.Context, env.Config, platforms.ControlParams{Args: controlArgs})
	case control.Script != "":
		exprEnv := zapscript.GetExprEnv(env.Platform, env.Config, env.State, nil, nil)
		err = zapscript.RunControlScript(env.Context, env.Platform, env.Config, env.Database, control.Script, &exprEnv)
		// A control script is ZapScript run on the caller's behalf, so its
		// failure is reported like any other run, not only to the caller.
		if err != nil && env.Context.Err() == nil && env.State.GetContext().Err() == nil {
			runfailure.Notify(env.State.Notifications, &tokens.Token{
				Text: control.Script, Source: tokens.SourceControl,
			}, err, nil)
		}
	default:
		err = fmt.Errorf("control %q has no implementation", params.Action)
	}
	if err != nil {
		cancelStop()
		if errors.Is(err, platforms.ErrInvalidControlArg) {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"control action %q failed: %w", params.Action, err)
		}
		if zapscript.IsLoggedRunError(err) {
			// The command runner has reported this failure; the response keeps
			// its internal category, only the second log entry goes.
			return nil, &models.ClientError{
				Err: fmt.Errorf("control action %q failed: %w", params.Action, err),
			}
		}
		return nil, fmt.Errorf("control action %q failed: %w", params.Action, err)
	}
	// Media state is cleared by the launcher's own stop control, so the ZapScript
	// control command gets the same behaviour. The background playlist is service
	// state the launcher cannot reach, so a background stop clears it here.
	if params.Action == platforms.ControlStop && slot == mediaslot.Background {
		env.State.SetBackgroundMedia(nil)
		env.State.SetBackgroundPlaylist(nil)
	}
	if slot == mediaslot.Background {
		syncBackgroundPlaylistPlayback(&env, params.Action)
	}

	return NoContent{}, nil
}

// syncBackgroundPlaylistPlayback keeps the background playlist's playing
// state in step with a pause or resume of its track, so clients reading the
// playlist see what the slot is doing. The change goes through the playlist
// queue, the only writer of the playlists.
func syncBackgroundPlaylistPlayback(env *requests.RequestEnv, action string) {
	open := env.State.GetBackgroundPlaylist()
	if open == nil {
		return
	}
	var playing bool
	switch action {
	case platforms.ControlPause:
		playing = false
	case platforms.ControlResume:
		playing = true
	case platforms.ControlTogglePause:
		if env.PlaybackManager == nil {
			return
		}
		playing = !env.PlaybackManager.State(mediaslot.Background).Paused
	default:
		return
	}
	// Only the intent travels: the worker applies it to the playlist as it
	// is by then, so it cannot write an old index or loop setting back.
	update := playlists.IntentUpdate(mediaslot.Background, playing)
	if err := env.State.RequestPlaylistUpdate(env.Context, update); err != nil {
		log.Warn().Err(err).Str("action", action).Msg("failed to update background playlist playback")
	}
}

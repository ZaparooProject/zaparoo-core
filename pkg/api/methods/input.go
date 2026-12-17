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

	zapscriptlib "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/inputmacro"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

func hasPersistentInputTokens(args []string) bool {
	for _, token := range args {
		action := inputmacro.ClassifyControl(token).Action
		if action == inputmacro.ActionPress || action == inputmacro.ActionRelease {
			return true
		}
	}
	return false
}

// keyboardPressError marks a press the session refused for holding too many
// key combinations as the client's request, not a server fault.
func keyboardPressError(err error) error {
	if errors.Is(err, shared.ErrTooManyKeyboardHolds) {
		return models.ClientErrf(models.ErrorCategoryTooLarge, "keyboard press failed: %w", err)
	}
	return fmt.Errorf("keyboard press failed: %w", err)
}

// checkInputTokens applies the configured allow and block lists to a request's
// tokens. Admins and localhost are exempt: they can already change the config
// that defines the lists, so enforcing them there would only be theatre. A
// member holds CapInput so the app's remote keyboard works, and this is what
// stops that reaching {alt+f4} or {ctrl+alt+delete}. check is
// zapscript.CheckAPIInputKey for keys or zapscript.CheckAPIGamepadButton for
// buttons.
func checkInputTokens(
	env *requests.RequestEnv,
	args []string,
	check func(cfg *config.Instance, platformID, key string) error,
) error {
	if isLocalOrAdmin(env) {
		return nil
	}
	for _, arg := range args {
		if err := check(env.Config, env.PlatformID, arg); err != nil {
			return models.ClientErrf(models.ErrorCategoryForbidden, "%w", err)
		}
	}
	return nil
}

func parseInputMacro(cmdName, macro string) ([]string, error) {
	script, err := zapscriptlib.NewParser("**" + cmdName + ":" + macro).ParseScript()
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid input macro: %w", err)
	}
	if len(script.Cmds) == 0 {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid input macro: no commands parsed")
	}
	return script.Cmds[0].Args, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleInputKeyboard(env requests.RequestEnv) (any, error) {
	if err := requireCapability(&env, permissions.CapInput); err != nil {
		return nil, err
	}
	var params models.InputKeyboardParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	args, err := parseInputMacro(zapscriptlib.ZapScriptCmdInputKeyboard, params.Keys)
	if err != nil {
		return nil, err
	}

	if err := checkInputTokens(&env, args, zapscript.CheckAPIInputKey); err != nil {
		return nil, err
	}

	log.Info().Int("key_count", len(args)).Msg("keyboard input via API")

	if env.InputSession != nil {
		if err := env.InputSession.KeyboardPressSequence(env.Context, args, 0); err != nil {
			return nil, keyboardPressError(err)
		}
	} else {
		if hasPersistentInputTokens(args) {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"persistent keyboard input requires a supported WebSocket session")
		}
		if err := zapscript.PressKeyboardSequence(env.Platform, args, 0); err != nil {
			return nil, keyboardPressError(err)
		}
	}

	return NoContent{}, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleInputGamepad(env requests.RequestEnv) (any, error) {
	if err := requireCapability(&env, permissions.CapInput); err != nil {
		return nil, err
	}
	var params models.InputGamepadParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	args, err := parseInputMacro(zapscriptlib.ZapScriptCmdInputGamepad, params.Buttons)
	if err != nil {
		return nil, err
	}

	if err = checkInputTokens(&env, args, zapscript.CheckAPIGamepadButton); err != nil {
		return nil, err
	}

	target, err := platforms.ParseGamepadTarget(string(params.Player))
	if err != nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	log.Info().Int("button_count", len(args)).Int("target", int(target)).Msg("gamepad input via API")

	if env.InputSession != nil {
		if err := env.InputSession.GamepadPressSequence(env.Context, target, args, 0); err != nil {
			return nil, gamepadPressError(err)
		}
	} else {
		if hasPersistentInputTokens(args) {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"persistent gamepad input requires a supported WebSocket session")
		}
		if err := zapscript.PressGamepadSequence(env.Platform, target, args, 0); err != nil {
			return nil, gamepadPressError(err)
		}
	}

	return NoContent{}, nil
}

// gamepadPressError makes asking for a player on a device that cannot press
// as one the client's error.
func gamepadPressError(err error) error {
	if errors.Is(err, platforms.ErrPlayerInputUnsupported) {
		return models.ClientErrf(models.ErrorCategoryUnsupported, "gamepad press failed: %w", err)
	}
	return fmt.Errorf("gamepad press failed: %w", err)
}

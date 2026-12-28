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
	"fmt"
	"strconv"
	"strings"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
)

var (
	// ErrExtendSourceNotReader is returned when an extension is attempted
	// from anywhere but a physical reader.
	ErrExtendSourceNotReader = errors.New("playtime extensions can only be granted by scanning a card")
	// ErrExtendNotAlone is returned when an extension shares a script with
	// other commands.
	ErrExtendNotAlone = errors.New("playtime.extend must be the only command on a token")
	// ErrExtendProfileMissing is returned when the authorizing profile
	// argument is absent.
	ErrExtendProfileMissing = errors.New("playtime.extend requires a profile argument")
	// ErrExtendTodayLaunches is returned when a today card also asks for
	// launches, which today already lifts the limit on.
	ErrExtendTodayLaunches = errors.New("playtime.extend today already lifts the launch limit")
)

// cmdPlaytimeExtend handles
// **playtime.extend:<amount>?profile=<switchId>&launches=<n>.
//
// The amount is a Go duration, or "today" to lift the session limit, the
// launch limit and the time bank for the rest of the local day. launches adds
// that many launches to today's launch limit, alone or alongside a duration;
// with it the amount may be left out. The profile argument is the switch ID
// of the authorizing profile — the same bearer credential the profile
// command takes — and names who permits the grant, never who receives it.
// The recipient is always whoever playtime is being enforced against when
// the card is scanned, so a card cannot be aimed at a particular person.
//
// This layer resolves nothing and grants nothing. It validates the shape of
// the request and hands the service layer an intent, which verifies the
// credential belongs to an administrator before applying it.
//
//nolint:gocritic // single-use parameter in command handler
func cmdPlaytimeExtend(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	req, err := parsePlaytimeExtend(pl, &env)
	if err != nil {
		return platforms.CmdResult{}, err
	}
	return platforms.CmdResult{PlaytimeExtension: req}, nil
}

// parsePlaytimeExtend validates a playtime.extend command and returns the
// grant it asks for. It has no side effects, so a card paying with credits
// can be checked before the credit is taken.
func parsePlaytimeExtend(pl platforms.Platform, env *platforms.CmdEnv) (*platforms.PlaytimeExtensionRequest, error) {
	// A grant weakens somebody's limits, so it has to come from physical
	// possession of a card. Allowing the API, hooks, playlists or remote
	// sources here would turn any path that can run ZapScript into a way
	// around a limit.
	if env.Source != tokens.SourceReader {
		return nil, fmt.Errorf("%w: source %q", ErrExtendSourceNotReader, env.Source)
	}

	// Requiring the token to carry nothing else stops a combo card from
	// ordering an extension ahead of a launch to slip past the pre-launch
	// limit check.
	if env.TotalCommands != 1 {
		return nil, ErrExtendNotAlone
	}

	if len(env.Cmd.Args) > 1 {
		return nil, ErrArgCount
	}

	var args gozapscript.PlaytimeExtendArgs
	if err := ParseAdvArgs(pl, env, &args); err != nil {
		return nil, err
	}
	if args.Profile == "" {
		return nil, ErrExtendProfileMissing
	}

	req := &platforms.PlaytimeExtensionRequest{
		AuthorizerSwitchID: args.Profile,
		Paid:               HasCredits(&env.Cmd),
	}

	if args.Launches != "" {
		launches, err := strconv.Atoi(strings.TrimSpace(args.Launches))
		if err != nil || launches < 1 {
			return nil, fmt.Errorf("%w: launches must be a whole number of 1 or more, got %q",
				ErrInvalidArguments, args.Launches)
		}
		req.Launches = launches
	}

	amount := ""
	if len(env.Cmd.Args) == 1 {
		amount = env.Cmd.Args[0]
	}
	switch {
	case amount == "" && req.Launches > 0:
		req.Mode = models.PlaytimeExtendModeLaunches
	case amount == "":
		return nil, ErrArgCount
	case strings.EqualFold(amount, gozapscript.PlaytimeExtendToday):
		if req.Launches > 0 {
			return nil, ErrExtendTodayLaunches
		}
		req.Mode = models.PlaytimeExtendModeToday
	default:
		// A Go duration always ends in a unit, so it can never be confused
		// with the today keyword.
		parsed, err := time.ParseDuration(amount)
		if err != nil {
			return nil, fmt.Errorf(
				"invalid extension amount %q, expected a duration like 15m or %q: %w",
				amount, gozapscript.PlaytimeExtendToday, err,
			)
		}
		req.Mode = models.PlaytimeExtendModeDuration
		req.Duration = parsed
	}

	return req, nil
}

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
	"strings"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
)

// errProfilesUnavailable is returned when the profiles service was not
// wired into the request environment (should not happen in production).
var errProfilesUnavailable = errors.New("profiles service not available")

// canSeeSwitchIDs reports whether the requesting client may read profile
// switch IDs. Switch IDs are bearer credentials — presenting one authorizes
// a PIN-free switch on every path — so they are only exposed where the
// card-writing UX needs them.
func canSeeSwitchIDs(env *requests.RequestEnv) bool {
	grant := requestGrant(env)
	return (env.IsLocal && !grant.Capped()) || grant.Has(permissions.CapProfilesManage)
}

// profileResponse renders a profile for API responses. SwitchID is a
// bearer credential and is only included for privileged requesters.
func profileResponse(p *database.Profile, includeSwitchID bool) models.ProfileResponse {
	resp := models.ProfileResponse{
		ProfileID:     p.ProfileID,
		Name:          p.Name,
		Role:          p.Role,
		HasPIN:        p.PINHash != "",
		LimitsEnabled: p.LimitsEnabled,
		DailyLimit:    p.DailyLimit,
		SessionLimit:  p.SessionLimit,
		BankEnabled:   p.BankEnabled,
		BankDeposit:   p.BankDeposit,
		BankMax:       p.BankMax,
		LaunchLimit:   p.LaunchLimit,
		LastUsedAt:    p.LastUsedAt,
		CreatedAt:     p.CreatedAt,
		LastUpdatedAt: p.UpdatedAt,
	}
	if includeSwitchID {
		resp.SwitchID = p.SwitchID
	}
	return resp
}

// profileError maps service errors to client errors where the client is at
// fault (bad PIN, unknown profile), passing other errors through.
func profileError(err error) error {
	switch {
	case errors.Is(err, profiles.ErrPINRequired),
		errors.Is(err, profiles.ErrPINIncorrect),
		errors.Is(err, profiles.ErrPINRateLimited),
		errors.Is(err, profiles.ErrKioskLocked):
		return models.ClientErrf(models.ErrorCategoryForbidden, "%w", err)
	case errors.Is(err, profiles.ErrInvalidPINFormat),
		errors.Is(err, profiles.ErrAdminPINRequired),
		errors.Is(err, profiles.ErrInvalidRole):
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "%w", err)
	case errors.Is(err, profiles.ErrLastAdmin):
		return models.ClientErrf(models.ErrorCategoryConflict, "%w", err)
	case errors.Is(err, profiles.ErrNotFound):
		return models.ClientErrf(models.ErrorCategoryNotFound, "%w", err)
	default:
		return err
	}
}

// HandleProfiles lists all profiles.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfiles(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles list request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}

	list, err := env.Profiles.List()
	if err != nil {
		log.Error().Err(err).Msg("error listing profiles")
		return nil, errors.New("error listing profiles")
	}

	includeSwitchID := canSeeSwitchIDs(&env)
	resp := models.ProfilesResponse{
		Profiles: make([]models.ProfileResponse, len(list)),
	}
	for i := range list {
		resp.Profiles[i] = profileResponse(&list[i], includeSwitchID)
	}
	return resp, nil
}

// HandleProfilesNew creates a new profile.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesNew(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles new request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}

	var params models.NewProfileParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if err := requireProfileManagement(&env); err != nil {
		return nil, err
	}

	p, err := env.Profiles.Create(&params)
	if err != nil {
		return nil, profileError(err)
	}
	return profileResponse(p, canSeeSwitchIDs(&env)), nil
}

// HandleProfilesUpdate updates an existing profile.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesUpdate(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles update request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}

	var params models.UpdateProfileParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if err := requireProfileManagement(&env); err != nil {
		return nil, err
	}

	p, err := env.Profiles.Update(&params)
	if err != nil {
		return nil, profileError(err)
	}
	return profileResponse(p, canSeeSwitchIDs(&env)), nil
}

// HandleProfilesDelete removes a profile, deactivating it first if it is
// the active profile.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesDelete(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles delete request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}
	var params models.DeleteProfileParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	if err := requireProfileManagement(&env); err != nil {
		return nil, err
	}

	if err := env.Profiles.Delete(params.ProfileID); err != nil {
		return nil, profileError(err)
	}
	return NoContent{}, nil
}

// HandleProfilesActive returns the active profile, or null when none.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesActive(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles active request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}
	return env.Profiles.Active(), nil
}

// HandleProfilesVerify verifies a profile credential without switching:
// either a profile ID plus its PIN, or a switch ID (a bearer credential —
// resolving it is the verification). Success returns the profile's
// identity and grants nothing server-side; clients use this to gate their
// own ad-hoc UI items behind a credential. PIN attempts share the same
// rate limiter as switching.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesVerify(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles verify request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}

	var params models.VerifyProfileParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}

	pin := ""
	if params.PIN != nil {
		pin = *params.PIN
	}

	hasProfileID := params.ProfileID != nil && *params.ProfileID != ""
	hasSwitchID := params.SwitchID != nil && *params.SwitchID != ""

	var p *database.Profile
	var err error
	switch {
	case params.Scan && (hasProfileID || hasSwitchID):
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams, "provide exactly one of profileId, switchId or scan",
		)
	case params.Scan:
		// A scan holds the request open until a card is read, and legacy
		// clients cannot reach profiles.verify.cancel to end it, so the
		// newer scan form stays closed to them.
		if requestGrant(&env).Access() == permissions.AccessLegacy {
			return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", ErrForbidden)
		}
		p, err = verifyProfileByScan(&env)
	case hasProfileID && hasSwitchID:
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "provide exactly one of profileId or switchId")
	case hasProfileID:
		p, err = env.Profiles.VerifyByID(*params.ProfileID, pin)
	case hasSwitchID:
		p, err = env.Profiles.VerifyBySwitchID(*params.SwitchID)
	default:
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams, "one of profileId, switchId or scan is required",
		)
	}
	if err != nil {
		return nil, profileError(err)
	}

	return models.ProfileVerifyResponse{
		ProfileID: p.ProfileID,
		Name:      p.Name,
		Role:      p.Role,
		HasPIN:    p.PINHash != "",
	}, nil
}

// HandleProfilesSwitch switches the active profile. A switch ID is a
// bearer credential: presenting one authorizes the switch with no PIN on
// every path (card scan, run API, or here), exactly like scanning the
// card. Switching by profile ID — picked from the visible list — is what
// the PIN protects. Passing neither profileId nor switchId deactivates
// (switches to the shared profile), which is always free: PINs gate entry
// only.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesSwitch(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles switch request")
	if env.Profiles == nil {
		return nil, errProfilesUnavailable
	}

	var params models.SwitchProfileParams
	if len(env.Params) > 0 {
		if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
			log.Warn().Err(err).Msg("invalid params")
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
		}
	}

	pin := ""
	if params.PIN != nil {
		pin = *params.PIN
	}

	switch {
	case params.ProfileID != nil && *params.ProfileID != "" &&
		params.SwitchID != nil && *params.SwitchID != "":
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "provide exactly one of profileId or switchId")
	case params.ProfileID != nil && *params.ProfileID != "":
		active, err := env.Profiles.ActivateByID(*params.ProfileID, pin)
		if err != nil {
			return nil, profileError(err)
		}
		return active, nil
	case params.SwitchID != nil && *params.SwitchID != "":
		active, err := env.Profiles.ActivateBySwitchID(*params.SwitchID)
		if err != nil {
			return nil, profileError(err)
		}
		return active, nil
	default:
		if err := env.Profiles.Deactivate(); err != nil {
			return nil, profileError(err)
		}
		return (*models.ActiveProfile)(nil), nil
	}
}

// errNotSwitchCard is a scanned card that does not switch profile.
var errNotSwitchCard = errors.New("not a profile switch card")

// verifyProfileByScan waits for the next card a reader scans and verifies
// the switch ID on it. The card is claimed, so it does not run. The wait
// ends with the request: when it times out, when the connection closes or
// when profiles.verify.cancel is called from the same connection.
func verifyProfileByScan(env *requests.RequestEnv) (*database.Profile, error) {
	claim, release := env.State.ClaimNextScan(env.ClientID)
	defer release()

	var t tokens.Token
	select {
	case scanned, ok := <-claim.Scans():
		if !ok {
			//nolint:wrapcheck // QuietClientError is the intentional API boundary error.
			return nil, models.QuietClientErrf(models.ErrorCategoryCancelled, "scan cancelled")
		}
		t = scanned
	case <-env.Context.Done():
		//nolint:wrapcheck // QuietClientError is the intentional API boundary error.
		return nil, models.QuietClientErrf(
			contextErrorCategory(env.Context.Err()), "no card scanned: %w", env.Context.Err(),
		)
	}

	script, _ := resolveTokenScript(env, &t)
	switchID, ok := profileSwitchID(script)
	if !ok {
		return nil, models.ClientErr(models.ErrorCategoryInvalidParams, errNotSwitchCard)
	}
	p, err := env.Profiles.VerifyBySwitchID(switchID)
	if err != nil {
		return nil, fmt.Errorf("verify scanned card: %w", err)
	}
	return p, nil
}

// profileSwitchID returns the switch ID of a script's profile command.
func profileSwitchID(script string) (string, bool) {
	if strings.TrimSpace(script) == "" {
		return "", false
	}
	parsed, err := gozapscript.NewParser(script).ParseScript()
	if err != nil {
		return "", false
	}
	for _, cmd := range parsed.Cmds {
		if cmd.Name == gozapscript.ZapScriptCmdProfile && len(cmd.Args) > 0 && cmd.Args[0] != "" {
			return cmd.Args[0], true
		}
	}
	return "", false
}

// HandleProfilesVerifyCancel ends a profiles.verify scan the same connection
// is waiting on.
//
//nolint:gocritic // single-use parameter in API handler
func HandleProfilesVerifyCancel(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received profiles verify cancel request")
	if env.State.CancelScanClaims(env.ClientID) == 0 {
		//nolint:wrapcheck // QuietClientError is the intentional API boundary error.
		return nil, models.QuietClientErrf(models.ErrorCategoryConflict, "no scan in progress")
	}
	return NoContent{}, nil
}

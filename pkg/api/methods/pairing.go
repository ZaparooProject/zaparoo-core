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
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/rs/zerolog/log"
)

// PairingController is the subset of PairingManager needed by the RPC handlers.
type PairingController interface {
	StartPairing(role string) (pin string, expiresAt time.Time, err error)
	CountClients() (int, error)
	CancelPairing()
}

// HandleClientsPairStart returns a handler that initiates a new pairing flow.
// Localhost-only — the user must have physical access to the device. The
// optional role param decides the permission role the paired client will
// receive (default member); this is the approval step, so the person
// physically at the device makes the choice.
func HandleClientsPairStart(mgr PairingController) func(requests.RequestEnv) (any, error) {
	return func(env requests.RequestEnv) (any, error) {
		if !env.IsLocal {
			return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", ErrLocalhostOnly)
		}

		log.Info().Msg("received clients.pair.start request")

		var params models.ClientsPairStartParams
		if len(env.Params) > 0 {
			if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
				log.Warn().Err(err).Msg("invalid params")
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
			}
		}

		count, err := mgr.CountClients()
		if err != nil {
			return nil, fmt.Errorf("failed to count paired clients: %w", err)
		}
		role := params.Role
		if count == 0 {
			role = string(permissions.RoleAdmin)
		} else if role == "" {
			role = string(permissions.RoleMember)
		}
		if !permissions.ValidRole(role) {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid role: %s", role)
		}
		if count > 0 && role == string(permissions.RoleAdmin) {
			if authErr := requireProfileManagement(&env); authErr != nil {
				return nil, authErr
			}
		}

		pin, expiresAt, err := mgr.StartPairing(role)
		if err != nil {
			// The manager's errors carry their own category; anything else
			// is Core failing.
			return nil, models.ClientErrf(models.ErrorCategoryOf(err), "failed to start pairing: %w", err)
		}

		return models.ClientsPairStartResponse{
			PIN:       pin,
			ExpiresAt: expiresAt.Unix(),
		}, nil
	}
}

// HandleClientsPairCancel returns a handler that cancels the active pairing flow.
// Localhost-only.
func HandleClientsPairCancel(mgr PairingController) func(requests.RequestEnv) (any, error) {
	return func(env requests.RequestEnv) (any, error) {
		if !env.IsLocal {
			return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", ErrLocalhostOnly)
		}

		log.Info().Msg("received clients.pair.cancel request")
		mgr.CancelPairing()
		return NoContent{}, nil
	}
}

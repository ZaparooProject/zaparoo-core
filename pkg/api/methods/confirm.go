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
	"errors"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/rs/zerolog/log"
)

func HandleConfirm(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received confirm request")

	result := make(chan error, 1)

	select {
	case env.ConfirmQueue <- result:
	case <-env.Context.Done():
		return nil, models.ClientErrf(
			contextErrorCategory(env.Context.Err()), "confirm cancelled: %w", env.Context.Err(),
		)
	}

	select {
	case err := <-result:
		if err != nil {
			// The service shutting down ends the wait with its context error;
			// anything else means no token was staged for confirmation.
			category := models.ErrorCategoryConflict
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				category = models.ErrorCategoryUnavailable
			}
			return nil, models.ClientErrf(category, "confirm failed: %w", err)
		}
		return NoContent{}, nil
	case <-env.Context.Done():
		return nil, models.ClientErrf(
			contextErrorCategory(env.Context.Err()), "confirm cancelled: %w", env.Context.Err(),
		)
	}
}

// contextErrorCategory reports a request context ending as a timeout when its
// deadline passed and as a cancellation otherwise.
func contextErrorCategory(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return models.ErrorCategoryTimeout
	}
	return models.ErrorCategoryCancelled
}

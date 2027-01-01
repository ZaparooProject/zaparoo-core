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

package service

import (
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/rs/zerolog/log"
)

// sleepPause holds background music while the device is asleep, on a platform
// where Core and its music would play on through it. Music the user paused, or
// that a game had paused, is left as it was.
type sleepPause struct {
	svc *ServiceContext
	// overGame is whether the music was playing along with a game, which it
	// then goes back to.
	overGame bool
	paused   bool
	mu       syncutil.Mutex
}

func newSleepPause(svc *ServiceContext) *sleepPause {
	return &sleepPause{svc: svc}
}

func (s *sleepPause) changed(asleep bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.svc.PlaybackManager == nil {
		return
	}
	if asleep {
		if s.paused || !s.svc.PlaybackManager.State(mediaslot.Background).Playing {
			return
		}
		if err := s.svc.PlaybackManager.Pause(mediaslot.Background); err != nil {
			log.Warn().Err(err).Msg("failed to pause background audio for sleep")
			return
		}
		s.svc.State.SetBackgroundAutoPaused(true)
		s.paused, s.overGame = true, s.svc.State.ActiveMedia() != nil
		log.Info().Msg("background audio paused while the device sleeps")
		return
	}
	if !s.paused {
		return
	}
	s.paused = false
	if s.overGame {
		resumeAutoPausedBackground(s.svc)
		return
	}
	// A game started meanwhile keeps it paused, and its end resumes it.
	resumeBackgroundIfNoMedia(s.svc)
}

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

package artwork

import (
	"context"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
)

const (
	// minPlayedSecs is how long a session has to last to count as a play rather
	// than a launch someone backed out of.
	minPlayedSecs = 60
	// allMedia is SQLite's spelling of no limit.
	allMedia = -1
)

// PlayStats implements readers.ArtworkSource from the play history.
func (s *Source) PlayStats(
	ctx context.Context, systemID, path string, started time.Time,
) (*readers.PlayStats, error) {
	profileID, player := s.activeProfile()
	stats := &readers.PlayStats{Player: player, PlayCount: 1}
	if s.db == nil || s.db.UserDB == nil {
		return stats, nil
	}

	ctx, cancel := context.WithTimeout(ctx, config.APIRequestTimeout)
	defer cancel()

	totals, err := s.db.UserDB.GetMediaPlayTotals(ctx, profileID, time.Unix(0, 0), minPlayedSecs, allMedia)
	if err != nil {
		return nil, fmt.Errorf("get play totals: %w", err)
	}
	for i := range totals {
		if totals[i].SystemID != systemID || totals[i].MediaPath != path {
			continue
		}
		stats.PlayCount = totals[i].SessionCount
		// The running session is only in the history once it has lasted long
		// enough. History keeps whole seconds, so that is what is compared.
		if totals[i].LastPlayedAt.Unix() < started.Unix() {
			stats.PlayCount++
		}
		break
	}

	stats.Today, err = s.playedToday(profileID, started, time.Now())
	if err != nil {
		return nil, err
	}
	return stats, nil
}

// playedToday adds the running session to the finished ones since midnight.
func (s *Source) playedToday(profileID string, started, now time.Time) (*time.Duration, error) {
	if !helpers.IsClockReliable(now) || !helpers.IsClockReliable(started) {
		return nil, nil //nolint:nilnil // nil is the documented answer when today is unknown
	}

	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var finished int64
	var err error
	if profileID != "" {
		finished, err = s.db.UserDB.SumMediaPlayTimeForDayByProfile(midnight, profileID)
	} else {
		finished, err = s.db.UserDB.SumMediaPlayTimeForDay(midnight)
	}
	if err != nil {
		return nil, fmt.Errorf("sum play time today: %w", err)
	}

	running := now.Sub(started)
	if started.Before(midnight) {
		running = now.Sub(midnight)
	}
	today := time.Duration(finished)*time.Second + max(0, running)
	return &today, nil
}

// RecentMedia implements readers.ArtworkSource from the play history.
func (s *Source) RecentMedia(ctx context.Context, limit int) ([]readers.MediaRef, error) {
	if s.db == nil || s.db.UserDB == nil || limit <= 0 {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, config.APIRequestTimeout)
	defer cancel()

	profileID, _ := s.activeProfile()
	totals, err := s.db.UserDB.GetMediaPlayTotals(ctx, profileID, time.Unix(0, 0), 0, limit)
	if err != nil {
		return nil, fmt.Errorf("get recent media: %w", err)
	}
	recent := make([]readers.MediaRef, 0, len(totals))
	for i := range totals {
		recent = append(recent, readers.MediaRef{SystemID: totals[i].SystemID, Path: totals[i].MediaPath})
	}
	return recent, nil
}

func (s *Source) activeProfile() (id, name string) {
	if s.profile == nil {
		return "", ""
	}
	profile := s.profile()
	if profile == nil {
		return "", ""
	}
	return profile.ProfileID, profile.Name
}

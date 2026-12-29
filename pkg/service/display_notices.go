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
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/rs/zerolog/log"
)

const (
	failureNoticeDuration  = 5 * time.Second
	playtimeNoticeDuration = 10 * time.Second
)

// watchDisplayNotices shows the things a person at the console needs to know on
// any connected display: a card that did nothing, and playtime running out.
// Without it a failed scan looks the same as one that was never read.
func watchDisplayNotices(ctx context.Context, b *broker.Broker, listReaders func() []readers.Reader) {
	notifChan, subID := b.Subscribe(32,
		models.NotificationRunFailed,
		models.NotificationPlaytimeLimitWarning,
		models.NotificationPlaytimeLimitReached,
	)
	defer b.Unsubscribe(subID)
	for {
		select {
		case <-ctx.Done():
			return
		case notification, ok := <-notifChan:
			if !ok {
				return
			}
			text, duration := displayNotice(&notification)
			if text == "" {
				continue
			}
			for _, r := range listReaders() {
				if display, isDisplay := r.(readers.NoticeConsumer); isDisplay {
					display.ShowNotice(text, duration)
				}
			}
		}
	}
}

// displayNotice returns what to show for a notification, or an empty string for
// one that is not worth interrupting the screen for.
func displayNotice(notification *models.Notification) (text string, duration time.Duration) {
	switch notification.Method {
	case models.NotificationRunFailed:
		var payload models.RunFailedParams
		if err := json.Unmarshal(notification.Params, &payload); err != nil {
			log.Debug().Err(err).Msg("display notice: unreadable run.failed")
			return "", 0
		}
		switch payload.Category {
		case models.ErrorCategoryCancelled, models.ErrorCategoryPlaytimeLimit:
			// The first is what the user asked for. The second has a
			// notification of its own.
			return "", 0
		}
		return upperFirst(payload.Message), failureNoticeDuration
	case models.NotificationPlaytimeLimitWarning:
		var payload models.PlaytimeLimitWarningParams
		if err := json.Unmarshal(notification.Params, &payload); err != nil {
			log.Debug().Err(err).Msg("display notice: unreadable playtime warning")
			return "", 0
		}
		remaining, err := time.ParseDuration(payload.Remaining)
		if err != nil {
			return "Playtime is running out", playtimeNoticeDuration
		}
		return remainingText(remaining), playtimeNoticeDuration
	case models.NotificationPlaytimeLimitReached:
		return "Playtime limit reached", playtimeNoticeDuration
	default:
		return "", 0
	}
}

// remainingText rounds up, so a warning sent a moment after the five minute mark
// still says five minutes.
func remainingText(remaining time.Duration) string {
	minutes := int((remaining + time.Minute - 1) / time.Minute)
	switch {
	case minutes <= 0:
		return "Playtime is running out"
	case minutes == 1:
		return "1 minute of playtime left"
	default:
		return strconv.Itoa(minutes) + " minutes of playtime left"
	}
}

func upperFirst(text string) string {
	text = strings.TrimSpace(text)
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + text[size:]
}

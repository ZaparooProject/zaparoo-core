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
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func noticeFor(t *testing.T, method string, params any) string {
	t.Helper()
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	text, duration := displayNotice(&models.Notification{Method: method, Params: raw})
	if text != "" {
		assert.Positive(t, duration)
	}
	return text
}

func TestDisplayNoticeText(t *testing.T) {
	t.Parallel()

	failed := func(category, message string) string {
		return noticeFor(t, models.NotificationRunFailed, models.RunFailedParams{Category: category, Message: message})
	}
	warning := func(remaining string) string {
		return noticeFor(t, models.NotificationPlaytimeLimitWarning,
			models.PlaytimeLimitWarningParams{Interval: "5m0s", Remaining: remaining})
	}

	assert.Equal(t, "No matching game found", failed(models.ErrorCategoryMediaNotFound, "no matching game found"))
	assert.Empty(t, failed(models.ErrorCategoryCancelled, "cancelled"), "the user stopped it")
	assert.Empty(t, failed(models.ErrorCategoryPlaytimeLimit, "playtime limit reached"),
		"playtime.limit.reached already says so")
	assert.Empty(t, failed(models.ErrorCategoryInternal, " "))

	assert.Equal(t, "5 minutes of playtime left", warning("4m59.2s"))
	assert.Equal(t, "1 minute of playtime left", warning("60s"))
	assert.Equal(t, "Playtime is running out", warning("soon"))
	assert.Equal(t, "Playtime limit reached",
		noticeFor(t, models.NotificationPlaytimeLimitReached, models.PlaytimeLimitReachedParams{Reason: "daily"}))

	assert.Empty(t, noticeFor(t, models.NotificationStarted, struct{}{}))
	text, _ := displayNotice(&models.Notification{Method: models.NotificationRunFailed, Params: []byte("{")})
	assert.Empty(t, text)
}

type noticeDisplay struct {
	*mocks.MockReader
	shown chan string
}

func (d *noticeDisplay) ShowNotice(text string, _ time.Duration) { d.shown <- text }

func TestDisplayNoticesReachDisplaysOnly(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	source := make(chan models.Notification)
	b := broker.NewBroker(ctx, source)
	b.Start()
	display := &noticeDisplay{MockReader: mocks.NewMockReader(), shown: make(chan string, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchDisplayNotices(ctx, b, func() []readers.Reader {
			return []readers.Reader{mocks.NewMockReader(), display}
		})
	}()

	raw, err := json.Marshal(models.RunFailedParams{
		Category: models.ErrorCategoryMediaNotFound, Message: "file not found",
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		b.Publish(models.Notification{Method: models.NotificationRunFailed, Params: raw})
		select {
		case text := <-display.shown:
			return assert.Equal(t, "File not found", text)
		case <-time.After(20 * time.Millisecond):
			return false
		}
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	<-done
}

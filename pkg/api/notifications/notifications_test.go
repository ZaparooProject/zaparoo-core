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

package notifications

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testTimeout only separates "blocked forever" from "returned". It is generous
// because CI schedulers can stall a goroutine for longer than any tight bound.
const testTimeout = 5 * time.Second

// TestSendNotification_NonBlocking is a regression test for the deadlock fix.
// Previously, sendNotification used blocking sends which could freeze callers
// when the channel buffer was full. The fix uses select/default for non-blocking sends.
func TestSendNotification_NonBlocking(t *testing.T) {
	t.Parallel()

	// Create a channel with no buffer - any send would block without non-blocking logic
	ns := make(chan models.Notification)

	// This should return immediately, not block
	done := make(chan struct{})
	go func() {
		TokensAdded(ns, models.TokenResponse{UID: "test"})
		close(done)
	}()

	select {
	case <-done:
		// Success - didn't block
	case <-time.After(testTimeout):
		t.Fatal("sendNotification blocked on full channel - non-blocking fix has regressed")
	}
}

// TestSendNotification_SuccessfulSend verifies notifications are sent when channel has capacity.
func TestSendNotification_SuccessfulSend(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	TokensAdded(ns, models.TokenResponse{
		UID:  "ABC123",
		Text: "test-text",
	})

	select {
	case notification := <-ns:
		assert.Equal(t, models.NotificationTokensAdded, notification.Method)
		assert.Contains(t, string(notification.Params), "ABC123")
	case <-time.After(testTimeout):
		t.Fatal("expected notification was not sent")
	}
}

// TestSendNotification_NilPayload verifies notifications work without payload.
func TestSendNotification_NilPayload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	MediaHistoryChanged(ns)

	select {
	case notification := <-ns:
		assert.Equal(t, models.NotificationMediaHistoryChanged, notification.Method)
		assert.Nil(t, notification.Params)
	case <-time.After(testTimeout):
		t.Fatal("expected notification was not sent")
	}
}

// TestSendNotification_DropsWhenFull verifies notifications are dropped (not blocked)
// when the channel is full.
func TestSendNotification_DropsWhenFull(t *testing.T) {
	t.Parallel()

	// Buffer of 1, pre-fill it
	ns := make(chan models.Notification, 1)
	ns <- models.Notification{Method: "prefill"}

	// These should be dropped, not block
	done := make(chan struct{})
	go func() {
		for range 10 {
			TokensAdded(ns, models.TokenResponse{UID: "dropped"})
		}
		close(done)
	}()

	select {
	case <-done:
		// Success - all sends completed without blocking
	case <-time.After(testTimeout):
		t.Fatal("sendNotification blocked when channel was full")
	}

	// Verify only the prefill message is in the channel
	msg := <-ns
	assert.Equal(t, "prefill", msg.Method)
}

// TestMediaStarted_Payload verifies MediaStarted marshals payload correctly.
func TestMediaStarted_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	MediaStarted(ns, models.MediaStartedParams{
		SystemID:   "nes",
		SystemName: "Nintendo Entertainment System",
		MediaName:  "Super Mario Bros",
		MediaPath:  "/roms/nes/smb.nes",
	})

	notification := <-ns
	assert.Equal(t, models.NotificationStarted, notification.Method)
	assert.Contains(t, string(notification.Params), "nes")
	assert.Contains(t, string(notification.Params), "Super Mario Bros")
}

// TestMediaStopped verifies MediaStopped sends correctly with payload.
func TestMediaStopped(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	payload := models.MediaStoppedParams{
		SystemID:   "NES",
		SystemName: "Nintendo Entertainment System",
		MediaName:  "Super Mario Bros",
		MediaPath:  "/games/nes/smb.nes",
		LauncherID: "retroarch-nes",
		Elapsed:    120,
	}
	MediaStopped(ns, &payload)

	notification := <-ns
	assert.Equal(t, models.NotificationStopped, notification.Method)
	require.NotNil(t, notification.Params)

	var received models.MediaStoppedParams
	err := json.Unmarshal(notification.Params, &received)
	require.NoError(t, err)
	assert.Equal(t, "NES", received.SystemID)
	assert.Equal(t, "Super Mario Bros", received.MediaName)
	assert.Equal(t, 120, received.Elapsed)
}

// TestReadersAdded_Payload verifies ReadersAdded marshals payload correctly.
func TestReadersAdded_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	ReadersAdded(ns, models.ReaderResponse{
		Connected: true,
		Driver:    "pn532",
		Path:      "/dev/ttyUSB0",
	})

	notification := <-ns
	assert.Equal(t, models.NotificationReadersConnected, notification.Method)
	assert.Contains(t, string(notification.Params), "pn532")
}

// TestReadersRemoved_Payload verifies ReadersRemoved marshals payload correctly.
func TestReadersRemoved_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	ReadersRemoved(ns, models.ReaderResponse{
		Connected: false,
		Driver:    "pn532",
		Path:      "/dev/ttyUSB0",
	})

	notification := <-ns
	assert.Equal(t, models.NotificationReadersDisconnected, notification.Method)
}

// TestCriticalNotifications verifies the critical notification list is correct.
func TestCriticalNotifications(t *testing.T) {
	t.Parallel()

	// These should be marked as critical
	criticalMethods := []string{
		models.NotificationTokensAdded,
		models.NotificationTokensRemoved,
		models.NotificationReadersConnected,
		models.NotificationReadersDisconnected,
		models.NotificationStarted,
		models.NotificationStopped,
	}

	for _, method := range criticalMethods {
		assert.True(t, criticalNotifications[method], "%s should be marked as critical", method)
	}

	// MediaIndexing should NOT be critical (high-volume)
	assert.False(t, criticalNotifications[models.NotificationMediaIndexing],
		"MediaIndexing should not be critical")
}

// TestMediaIndexing_Payload verifies MediaIndexing marshals payload correctly.
func TestMediaIndexing_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	totalSteps := 5
	currentStep := 2
	totalMedia := 100
	MediaIndexing(ns, &models.IndexingStatusResponse{
		Indexing:    true,
		TotalSteps:  &totalSteps,
		CurrentStep: &currentStep,
		TotalMedia:  &totalMedia,
	})

	notification := <-ns
	assert.Equal(t, models.NotificationMediaIndexing, notification.Method)
	require.NotNil(t, notification.Params)
	assert.Contains(t, string(notification.Params), `"indexing":true`)
}

// TestMediaScraping_Payload verifies MediaScraping marshals payload correctly,
// mirroring the TestMediaIndexing_Payload pattern for the scraping notification.
func TestMediaScraping_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	totalSteps := 5
	currentStep := 2
	currentStepDisplay := "Nintendo Entertainment System"
	payload := models.ScrapingStatusResponse{
		ScraperID:          "gamelist.xml",
		SystemID:           "nes",
		State:              "running",
		Processed:          42,
		Total:              100,
		Matched:            38,
		Skipped:            4,
		Scraping:           true,
		TotalSteps:         &totalSteps,
		CurrentStep:        &currentStep,
		CurrentStepDisplay: &currentStepDisplay,
		CurrentSystem: &models.ScrapeSystemProgressResponse{
			SystemID:   "nes",
			SystemName: currentStepDisplay,
			Processed:  42,
			Total:      100,
			Matched:    38,
			Skipped:    4,
		},
	}
	MediaScraping(ns, &payload)

	notification := <-ns
	assert.Equal(t, models.NotificationMediaScraping, notification.Method)
	require.NotNil(t, notification.Params)

	var received models.ScrapingStatusResponse
	err := json.Unmarshal(notification.Params, &received)
	require.NoError(t, err)
	assert.Equal(t, payload.ScraperID, received.ScraperID)
	assert.Equal(t, payload.SystemID, received.SystemID)
	assert.Equal(t, payload.Processed, received.Processed)
	assert.Equal(t, payload.Total, received.Total)
	assert.Equal(t, payload.Matched, received.Matched)
	assert.Equal(t, payload.Skipped, received.Skipped)
	assert.Equal(t, payload.State, received.State)
	require.NotNil(t, received.TotalSteps)
	require.NotNil(t, received.CurrentStep)
	require.NotNil(t, received.CurrentStepDisplay)
	require.NotNil(t, received.CurrentSystem)
	assert.Equal(t, totalSteps, *received.TotalSteps)
	assert.Equal(t, currentStep, *received.CurrentStep)
	assert.Equal(t, currentStepDisplay, *received.CurrentStepDisplay)
	assert.Equal(t, "nes", received.CurrentSystem.SystemID)
	assert.True(t, received.Scraping)
}

// TestPlaytimeLimitReached_Payload verifies PlaytimeLimitReached marshals correctly.
func TestPlaytimeLimitReached_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	PlaytimeLimitReached(ns, models.PlaytimeLimitReachedParams{
		Reason: "daily_limit",
	})

	notification := <-ns
	assert.Equal(t, models.NotificationPlaytimeLimitReached, notification.Method)
	assert.Contains(t, string(notification.Params), "daily_limit")
}

// TestPlaytimeLimitWarning_Payload verifies PlaytimeLimitWarning marshals correctly.
func TestPlaytimeLimitWarning_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	PlaytimeLimitWarning(ns, models.PlaytimeLimitWarningParams{
		Interval:  "daily",
		Remaining: "5 minutes",
	})

	notification := <-ns
	assert.Equal(t, models.NotificationPlaytimeLimitWarning, notification.Method)
	assert.Contains(t, string(notification.Params), "5 minutes")
}

func TestUIUpdated_Payload(t *testing.T) {
	t.Parallel()

	var notification models.Notification
	pct := 45
	UIUpdated(func(published models.Notification) {
		notification = published
	}, &models.UIEvent{
		ID:   "event-1",
		Kind: models.UIEventKindLoader,
		Progress: &models.UIProgress{
			Stage:      models.UIProgressStageDownload,
			BytesDone:  45,
			BytesTotal: 100,
			Percent:    &pct,
		},
	})

	assert.Equal(t, models.NotificationUIUpdated, notification.Method)
	require.NotNil(t, notification.Params)
	assert.JSONEq(t, `{"event":{"createdAt":"0001-01-01T00:00:00Z","id":"event-1","kind":"loader",`+
		`"dismissible":false,"progress":{"stage":"download","bytesDone":45,"bytesTotal":100,"percent":45}}}`,
		string(notification.Params))
}

func TestUIUpdated_OmitsUnknownTotal(t *testing.T) {
	t.Parallel()

	var notification models.Notification
	UIUpdated(func(published models.Notification) {
		notification = published
	}, &models.UIEvent{
		ID:       "event-1",
		Kind:     models.UIEventKindLoader,
		Progress: &models.UIProgress{Stage: models.UIProgressStageDownload, BytesDone: 7},
	})

	var received map[string]map[string]any
	require.NoError(t, json.Unmarshal(notification.Params, &received))
	assert.Equal(t, map[string]any{"stage": "download", "bytesDone": float64(7)}, received["event"]["progress"])
}

func TestUIChanged_Payload(t *testing.T) {
	t.Parallel()

	var notification models.Notification
	UIChanged(func(published models.Notification) {
		notification = published
	}, models.UIStateResponse{
		Revision: 4,
		Events: []models.UIEvent{{
			ID:   "event-1",
			Kind: models.UIEventKindConfirm,
		}},
		Resolved: []models.UIResolution{},
	})

	assert.Equal(t, models.NotificationUIChanged, notification.Method)
	require.NotNil(t, notification.Params)

	var received models.UIStateResponse
	require.NoError(t, json.Unmarshal(notification.Params, &received))
	assert.Equal(t, uint64(4), received.Revision)
	require.Len(t, received.Events, 1)
	assert.Equal(t, "event-1", received.Events[0].ID)
}

func TestUpdateState_Payload(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	UpdateState(ns, models.UpdateStateNotification{
		Stage:           "downloading",
		Version:         "2.10.0",
		Trigger:         "manual",
		BytesDownloaded: 1024,
		BytesTotal:      8192,
	})

	notification := <-ns
	assert.Equal(t, models.NotificationUpdateState, notification.Method)
	require.NotNil(t, notification.Params)

	var payload models.UpdateStateNotification
	require.NoError(t, json.Unmarshal(notification.Params, &payload))
	assert.Equal(t, "downloading", payload.Stage)
	assert.Equal(t, "2.10.0", payload.Version)
	assert.Equal(t, "manual", payload.Trigger)
	assert.Equal(t, int64(1024), payload.BytesDownloaded)
	assert.Equal(t, int64(8192), payload.BytesTotal)
	// An update that is going fine must not carry an empty error field a
	// client could read as a failure.
	assert.NotContains(t, string(notification.Params), `"error"`)
}

func TestMediaHistoryChanged(t *testing.T) {
	t.Parallel()

	ns := make(chan models.Notification, 1)

	MediaHistoryChanged(ns)

	select {
	case notification := <-ns:
		assert.Equal(t, models.NotificationMediaHistoryChanged, notification.Method)
	case <-time.After(testTimeout):
		t.Fatal("expected notification was not sent")
	}
}

func TestPlaylistsChanged_Payload(t *testing.T) {
	t.Parallel()

	var notification models.Notification
	PlaylistsChanged(func(published models.Notification) {
		notification = published
	}, models.PlaylistsChangedParams{Playlists: []models.PlaylistState{{
		ID: "pl", Slot: "background", Repeat: "all", Shuffle: true, Items: []models.PlaylistItemInfo{},
	}}})

	assert.Equal(t, models.NotificationPlaylistsChanged, notification.Method)
	var received models.PlaylistsChangedParams
	require.NoError(t, json.Unmarshal(notification.Params, &received))
	require.Len(t, received.Playlists, 1)
	assert.Equal(t, "pl", received.Playlists[0].ID)
	assert.Equal(t, "background", received.Playlists[0].Slot)
	assert.True(t, received.Playlists[0].Shuffle)
}

func TestPlaylistsChanged_NoneOpenIsAnEmptyList(t *testing.T) {
	t.Parallel()

	var notification models.Notification
	PlaylistsChanged(func(published models.Notification) {
		notification = published
	}, models.PlaylistsChangedParams{})

	assert.Equal(t, models.NotificationPlaylistsChanged, notification.Method)
	assert.JSONEq(t, `{"playlists":[]}`, string(notification.Params))
}

func TestMediaPlayback_Payload(t *testing.T) {
	t.Parallel()

	position, duration := int64(20000), int64(180000)
	var notification models.Notification
	MediaPlayback(func(published models.Notification) {
		notification = published
	}, models.ActiveMediaResponse{
		ZapScript: "/music/01 Intro.mp3",
		ActiveMedia: models.ActiveMedia{
			LauncherID:    "native-audio",
			SystemID:      "Audio",
			SystemName:    "Audio",
			Path:          "/music/01 Intro.mp3",
			Name:          "01 Intro",
			Slot:          "background",
			PositionMs:    &position,
			DurationMs:    &duration,
			PlaybackState: models.MediaPlaybackStatePaused,
			Track:         &models.TrackInfo{Title: "Intro"},
		},
	})

	assert.Equal(t, models.NotificationMediaPlayback, notification.Method)
	assert.Equal(t, "background", notification.CoalesceKey, "merged per slot")
	var received map[string]any
	require.NoError(t, json.Unmarshal(notification.Params, &received))
	assert.Equal(t, "background", received["slot"])
	assert.Equal(t, "/music/01 Intro.mp3", received["zapScript"])
	assert.Equal(t, "paused", received["playbackState"])
	assert.InDelta(t, 20000, received["positionMs"], 0)
	assert.InDelta(t, 180000, received["durationMs"], 0)
	assert.Equal(t, map[string]any{"title": "Intro"}, received["track"])
	assert.NotContains(t, received, "CoalesceKey", "the coalesce key is never sent")

	// The envelope as published carries only the method and params.
	raw, err := json.Marshal(notification)
	require.NoError(t, err)
	var envelope map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &envelope))
	assert.Len(t, envelope, 2)
	assert.Contains(t, envelope, "method")
	assert.Contains(t, envelope, "params")
}

func TestIsPrimarySlot(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		params string
		want   bool
	}{
		{name: "no params", params: "", want: true},
		{name: "no slot", params: `{"systemId":"SNES"}`, want: true},
		{name: "primary", params: `{"slot":"primary"}`, want: true},
		{name: "background", params: `{"slot":"background"}`, want: false},
		{name: "background alias", params: `{"slot":"bg"}`, want: false},
		{name: "unreadable", params: `{"slot":`, want: true},
		{name: "unknown slot", params: `{"slot":"side"}`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			notif := models.Notification{Method: models.NotificationStarted}
			if tc.params != "" {
				notif.Params = json.RawMessage(tc.params)
			}
			assert.Equal(t, tc.want, IsPrimarySlot(notif))
		})
	}
}

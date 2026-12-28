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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/rs/zerolog/log"
)

// criticalNotifications are user-facing events that should never be silently dropped.
// These are logged at ERROR level if the channel is full.
var criticalNotifications = map[string]bool{
	models.NotificationTokensAdded:         true,
	models.NotificationTokensRemoved:       true,
	models.NotificationTokensModifiers:     true,
	models.NotificationTokensStaged:        true,
	models.NotificationTokensStagedReady:   true,
	models.NotificationReadersConnected:    true,
	models.NotificationReadersDisconnected: true,
	models.NotificationReadersTokens:       true,
	models.NotificationStarted:             true,
	models.NotificationStopped:             true,
}

// IsPrimarySlot reports whether a media.started or media.stopped
// notification is about the primary slot, where games and videos play,
// rather than background audio. A notification without a slot, or one that
// cannot be read, counts as primary, which was the only slot before slots
// existed.
func IsPrimarySlot(notif models.Notification) bool {
	if len(notif.Params) == 0 {
		return true
	}

	var payload struct {
		Slot string `json:"slot"`
	}
	if err := json.Unmarshal(notif.Params, &payload); err != nil {
		log.Warn().Err(err).Str("method", notif.Method).Msg("media notification has invalid payload")
		return true
	}

	slot, err := mediaslot.Normalize(payload.Slot)
	if err != nil {
		log.Warn().Err(err).Str("method", notif.Method).Str("slot", payload.Slot).
			Msg("media notification has invalid slot")
		return true
	}
	return slot == mediaslot.Primary
}

func newNotification(method string, payload any) (models.Notification, bool) {
	if payload == nil {
		return models.Notification{Method: method}, true
	}

	params, err := json.Marshal(payload)
	if err != nil {
		log.Error().Err(err).Msgf("error marshalling notification params: %s", method)
		return models.Notification{}, false
	}
	return models.Notification{
		Method: method,
		Params: params,
	}, true
}

func sendNotification(ns chan<- models.Notification, method string, payload any) {
	notification, ok := newNotification(method, payload)
	if !ok {
		return
	}

	// Use non-blocking send to prevent back-pressure from freezing callers.
	// If the buffer is full, the notification is dropped and logged.
	select {
	case ns <- notification:
		log.Debug().Msgf("notification sent: %s", method)
	default:
		// Log at ERROR level for critical user-facing notifications
		if criticalNotifications[method] {
			log.Error().Msgf("notification channel full, dropping CRITICAL: %s", method)
		} else {
			log.Warn().Msgf("notification channel full, dropping: %s", method)
		}
	}
}

// MediaVisibility asks clients to refresh discovery and hidden indicators.
func MediaVisibility(ns chan<- models.Notification) {
	sendNotification(ns, models.NotificationMediaVisibility, nil)
}

// MediaHistoryChanged asks clients to refetch play history that a platform
// recorded outside the media.started and media.stopped lifecycle.
func MediaHistoryChanged(ns chan<- models.Notification) {
	sendNotification(ns, models.NotificationMediaHistoryChanged, nil)
}

func MediaIndexing(ns chan<- models.Notification, payload *models.IndexingStatusResponse) {
	sendNotification(ns, models.NotificationMediaIndexing, payload)
}

func MediaScraping(ns chan<- models.Notification, payload *models.ScrapingStatusResponse) {
	sendNotification(ns, models.NotificationMediaScraping, payload)
}

func MediaStopped(ns chan<- models.Notification, payload *models.MediaStoppedParams) {
	sendNotification(ns, models.NotificationStopped, payload)
}

//nolint:gocritic // notification payload is copied before async send
func MediaStarted(ns chan<- models.Notification, payload models.MediaStartedParams) {
	sendNotification(ns, models.NotificationStarted, payload)
}

//nolint:gocritic // single-use parameter in notification
func TokensAdded(ns chan<- models.Notification, payload models.TokenResponse) {
	sendNotification(ns, models.NotificationTokensAdded, payload)
}

//nolint:gocritic // single-use parameter in notification
func TokensStaged(ns chan<- models.Notification, payload models.TokenResponse) {
	sendNotification(ns, models.NotificationTokensStaged, payload)
}

//nolint:gocritic // single-use parameter in notification
func TokensStagedReady(ns chan<- models.Notification, payload models.TokenResponse) {
	sendNotification(ns, models.NotificationTokensStagedReady, payload)
}

// TokensRemoved reports that the active card was removed. payload is the
// card that was removed.
//
//nolint:gocritic // single-use parameter in notification
func TokensRemoved(ns chan<- models.Notification, payload models.TokenResponse) {
	sendNotification(ns, models.NotificationTokensRemoved, payload)
}

// ReadersTokens reports the card now on a reader, or that it is empty.
func ReadersTokens(ns chan<- models.Notification, payload models.ReaderTokenParams) {
	sendNotification(ns, models.NotificationReadersTokens, payload)
}

// TokensModifiers reports the full set of armed launch modifiers.
func TokensModifiers(ns chan<- models.Notification, payload models.LaunchModifiersParams) {
	sendNotification(ns, models.NotificationTokensModifiers, payload)
}

func ReadersAdded(ns chan<- models.Notification, payload models.ReaderResponse) {
	sendNotification(ns, models.NotificationReadersConnected, payload)
}

func ReadersRemoved(ns chan<- models.Notification, payload models.ReaderResponse) {
	sendNotification(ns, models.NotificationReadersDisconnected, payload)
}

func PlaytimeLimitReached(ns chan<- models.Notification, payload models.PlaytimeLimitReachedParams) {
	sendNotification(ns, models.NotificationPlaytimeLimitReached, payload)
}

func PlaytimeLimitWarning(ns chan<- models.Notification, payload models.PlaytimeLimitWarningParams) {
	sendNotification(ns, models.NotificationPlaytimeLimitWarning, payload)
}

func RunFailed(ns chan<- models.Notification, payload *models.RunFailedParams) {
	sendNotification(ns, models.NotificationRunFailed, payload)
}

// ArcadeCard reports an arcade card waiting for, written to or refused by its
// Zaparoo card.
func ArcadeCard(ns chan<- models.Notification, payload *models.ArcadeCardParams) {
	sendNotification(ns, models.NotificationCardsArcade, payload)
}

func PlaytimeExtended(ns chan<- models.Notification, payload *models.PlaytimeExtendedParams) {
	sendNotification(ns, models.NotificationPlaytimeExtended, payload)
}

func KioskState(ns chan<- models.Notification, payload *models.KioskResponse) {
	sendNotification(ns, models.NotificationKioskState, payload)
}

func KioskLaunchRefused(ns chan<- models.Notification, payload *models.KioskLaunchRefusedParams) {
	sendNotification(ns, models.NotificationKioskLaunchRefused, payload)
}

func InboxAdded(ns chan<- models.Notification, payload *models.InboxMessage) {
	sendNotification(ns, models.NotificationInboxAdded, payload)
}

//nolint:gocritic // notification payload is copied before synchronous broker fan-out
func UIChanged(publish func(models.Notification), payload models.UIStateResponse) {
	notification, ok := newNotification(models.NotificationUIChanged, payload)
	if !ok {
		return
	}
	publish(notification)
}

// UIUpdated publishes the active UI event after a progress update. It goes to
// the broker directly, like UIChanged, and is latest-wins: only the newest
// progress matters.
func UIUpdated(publish func(models.Notification), event *models.UIEvent) {
	notification, ok := newNotification(models.NotificationUIUpdated, models.UIUpdatedParams{Event: *event})
	if !ok {
		return
	}
	publish(notification)
}

// PlaylistsChanged publishes the open playlists of every slot. It goes to the
// broker directly, like UIChanged, so a full source queue cannot drop the
// latest state.
func PlaylistsChanged(publish func(models.Notification), payload models.PlaylistsChangedParams) {
	if payload.Playlists == nil {
		payload.Playlists = []models.PlaylistState{}
	}
	notification, ok := newNotification(models.NotificationPlaylistsChanged, payload)
	if !ok {
		return
	}
	publish(notification)
}

// MediaPlayback publishes the playback state of native audio in one slot,
// shaped as media.active returns it for that slot. It goes to the broker
// directly, like PlaylistsChanged, and is merged per slot, so one slot's
// update never replaces the other's.
//
//nolint:gocritic // notification payload is copied before synchronous broker fan-out
func MediaPlayback(publish func(models.Notification), payload models.ActiveMediaResponse) {
	notification, ok := newNotification(models.NotificationMediaPlayback, payload)
	if !ok {
		return
	}
	notification.CoalesceKey = payload.Slot
	publish(notification)
}

func ClientsPaired(ns chan<- models.Notification, payload models.ClientsPairedNotification) {
	sendNotification(ns, models.NotificationClientsPaired, payload)
}

// ProfilesActiveChanged broadcasts a change of the device's active profile.
// The payload profile is null when the device deactivated to no profile.
func ProfilesActiveChanged(ns chan<- models.Notification, payload models.ProfilesActiveNotification) {
	sendNotification(ns, models.NotificationProfilesActive, payload)
}

// ProfilesDataChanged broadcasts the state of profile data swapping after
// a profile change (applied, deferred until media stops, failed, or
// unavailable on this platform/storage setup).
func ProfilesDataChanged(ns chan<- models.Notification, payload models.ProfilesDataNotification) {
	sendNotification(ns, models.NotificationProfilesData, payload)
}

// MediaTagsChanged broadcasts an item's user utility tags after they changed,
// so clients update what they show for it without searching again.
func MediaTagsChanged(ns chan<- models.Notification, payload models.MediaTagsChangedNotification) {
	sendNotification(ns, models.NotificationMediaTagsChanged, payload)
}

// DecksChanged broadcasts that a deck was created, updated, deleted or
// refreshed from its source, so clients refresh their deck lists.
func DecksChanged(ns chan<- models.Notification, payload models.DecksChangedNotification) {
	sendNotification(ns, models.NotificationDecksChanged, payload)
}

func AuthLinkStatus(ns chan<- models.Notification, payload *models.AuthLinkStatusResponse) {
	sendNotification(ns, models.NotificationAuthLinkStatus, payload)
}

// BackupState reports a running backup operation's pause/throttle state
// changing in response to a game starting or stopping.
func BackupState(ns chan<- models.Notification, payload models.BackupStateNotification) {
	sendNotification(ns, models.NotificationBackupState, payload)
}

// UpdateState reports how far an update being applied has got.
//
//nolint:gocritic // notification payload is copied before async send
func UpdateState(ns chan<- models.Notification, payload models.UpdateStateNotification) {
	sendNotification(ns, models.NotificationUpdateState, payload)
}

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
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
)

// readerCardText resolves a reader named in a readers:// playlist, by its
// readers.connect name or its reader ID, to the text of the card resting on
// it.
func readerCardText(svc *ServiceContext) func(ref string) (string, bool) {
	return func(ref string) (string, bool) {
		readerID := resolveReaderRef(svc, ref)
		if readerID == "" {
			return "", false
		}
		t, ok := svc.State.ReaderToken(readerID)
		if !ok {
			return "", false
		}
		return t.Text, true
	}
}

// resolveReaderRef returns the ID of the connected reader ref names, or ""
// when none does. A reader ID matches exactly; a name matches regardless of
// case.
func resolveReaderRef(svc *ServiceContext, ref string) string {
	if _, ok := svc.State.GetReader(ref); ok {
		return ref
	}
	for _, r := range svc.State.ListReaders() {
		if r == nil {
			continue
		}
		if strings.EqualFold(svc.Config.ReaderName(readers.DriverIDs(r), r.Path()), ref) {
			return r.ReaderID()
		}
	}
	return ""
}

// watchReadersForPlaylistRefresh keeps an open readers:// playlist in step
// with the cards on its readers: when a card is placed on or lifted off a
// reader, or a reader comes or goes, the playlist takes the new items in
// place, keeping its position and playback.
func watchReadersForPlaylistRefresh(ctx context.Context, b *broker.Broker, svc *ServiceContext) {
	notifChan, subID := b.Subscribe(32,
		models.NotificationReadersTokens,
		models.NotificationReadersConnected,
		models.NotificationReadersDisconnected,
		// A card can change while a readers playlist loads, before it is
		// open for an event to find, so opening one is checked too.
		models.NotificationPlaylistsChanged,
	)
	defer b.Unsubscribe(subID)
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-notifChan:
			if !ok {
				return
			}
			refreshOpenReadersPlaylists(ctx, svc)
		}
	}
}

// refreshOpenReadersPlaylists queues an in-place refresh for every open
// readers:// playlist whose items no longer match the cards on its readers.
func refreshOpenReadersPlaylists(ctx context.Context, svc *ServiceContext) {
	cardText := readerCardText(svc)
	for _, active := range []*playlists.Playlist{svc.State.GetActivePlaylist(), svc.State.GetBackgroundPlaylist()} {
		if active == nil || len(active.Readers) == 0 {
			continue
		}
		items := zapscript.ReaderItems(active.Readers, cardText)
		if sameItemSet(active, items) {
			continue
		}
		// Trust and repeat are left out on purpose, as for a deck refresh:
		// handlePlaylist keeps the open playlist's own.
		refreshed := &playlists.Playlist{
			ID: active.ID, Name: active.Name, Slot: active.Slot, Items: items,
			Readers: active.Readers, Refresh: true,
		}
		select {
		case svc.PlaylistQueue <- refreshed:
		case <-ctx.Done():
			return
		}
	}
}

// sameItemSet reports whether items are the scripts the open playlist holds,
// in the order they loaded, so a shuffled readers playlist is not refreshed
// by an event that changed nothing it lists.
func sameItemSet(active *playlists.Playlist, items []playlists.PlaylistItem) bool {
	current := active.Items
	if active.Original != nil {
		current = active.Original
	}
	if len(current) != len(items) {
		return false
	}
	for i := range items {
		if current[i].ZapScript != items[i].ZapScript {
			return false
		}
	}
	return true
}

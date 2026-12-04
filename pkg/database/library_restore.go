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

package database

import (
	"encoding/json"
	"fmt"
)

// DeviceState keys Library sync keeps its place under. They live here, apart
// from the sync service, so a restore can carry them across a user database
// swap without importing the service.
const (
	// DeviceStateKeyLibraryStateSince is the pull cursor for personal state.
	DeviceStateKeyLibraryStateSince = "library_state_since"
	// DeviceStateKeyLibraryStateLink records the endpoint and device link the
	// personal state bookkeeping belongs to.
	DeviceStateKeyLibraryStateLink = "library_state_link"
	// DeviceStateKeyLibraryStateMatchGeneration is the index generation the
	// last attempt to find copies of unmatched games ran against.
	DeviceStateKeyLibraryStateMatchGeneration = "library_state_match_generation"
	// DeviceStateKeyLibraryDecksSince is the pull cursor for decks.
	DeviceStateKeyLibraryDecksSince = "library_decks_since"
	// DeviceStateKeyLibraryDecksLink records the endpoint and device link the
	// deck bookkeeping belongs to.
	DeviceStateKeyLibraryDecksLink = "library_decks_link"
	// DeviceStateKeyLibrarySyncEnabledSeen records the Library sync setting
	// the last pass acted on.
	DeviceStateKeyLibrarySyncEnabledSeen = "library_sync_enabled_seen"
	// DeviceStateKeyLibraryRestorePending holds a LibraryRestorePending while
	// a restored backup still has to be settled against the account.
	DeviceStateKeyLibraryRestorePending = "library_restore_pending"
)

// Which side a restore settles account-owned library data in favor of.
const (
	// LibraryRestoreModeAccount replaces what the backup put back with the
	// account's copy.
	LibraryRestoreModeAccount = "account"
	// LibraryRestoreModeBackup sends what the backup put back to the account.
	LibraryRestoreModeBackup = "backup"
)

// ValidLibraryRestoreMode reports whether mode names a side.
func ValidLibraryRestoreMode(mode string) bool {
	return mode == LibraryRestoreModeAccount || mode == LibraryRestoreModeBackup
}

// LibrarySyncBookkeeping is everything Library sync remembers about what it
// last agreed with the account: the per-game and per-deck base rows and the
// DeviceState entries that say how far each pull has read and which link
// they belong to.
type LibrarySyncBookkeeping struct {
	// DeviceState maps each carried key to its value. A key held here with
	// an empty value was absent and is removed again.
	DeviceState map[string]string
	StateRows   []LibraryStateSyncRow
	DeckRows    []DeckSyncRow
}

// LibrarySyncBookkeepingKeys are the DeviceState entries that belong with the
// base rows.
func LibrarySyncBookkeepingKeys() []string {
	return []string{
		DeviceStateKeyLibraryStateSince,
		DeviceStateKeyLibraryStateLink,
		DeviceStateKeyLibraryStateMatchGeneration,
		DeviceStateKeyLibraryDecksSince,
		DeviceStateKeyLibraryDecksLink,
		DeviceStateKeyLibrarySyncEnabledSeen,
	}
}

// LibraryRestoreOutcome counts what settling a restore changed.
type LibraryRestoreOutcome struct {
	// Games is how many games had their favorite, reaction or play-later
	// state settled.
	Games int `json:"games,omitempty"`
	// Decks is how many decks were replaced or sent.
	Decks int `json:"decks,omitempty"`
	// DecksDeleted is how many decks were deleted on the losing side.
	DecksDeleted int `json:"decksDeleted,omitempty"`
	// DecksRevived is how many decks the account had deleted were brought
	// back from the backup.
	DecksRevived int `json:"decksRevived,omitempty"`
	// DecksWithoutImage is how many revived decks came back without the
	// image the account held for them.
	DecksWithoutImage int `json:"decksWithoutImage,omitempty"`
	// KeptAccount is how many decks kept the account's copy even though the
	// backup was chosen, because the account has them locked.
	KeptAccount int `json:"keptAccount,omitempty"`
	// Refused is how many games and decks the account would not take from
	// the backup. They stay on this device, marked as not synced.
	Refused int `json:"refused,omitempty"`
}

// LibraryRestorePending records a restore whose account-owned data has not
// been settled yet. Library sync runs nothing else until it is.
type LibraryRestorePending struct {
	// Mode is LibraryRestoreModeAccount or LibraryRestoreModeBackup.
	Mode string `json:"mode"`
	// BackupDeckIDs are the decks the backup had already agreed with an
	// account, so one the account no longer lists was deleted there rather
	// than never sent.
	BackupDeckIDs []string `json:"backupDeckIds,omitempty"`
	// Outcome accumulates across the state and deck halves.
	Outcome LibraryRestoreOutcome `json:"outcome"`
	// BackupSyncedState and BackupSyncedDecks report whether the backup was
	// taken while each half was syncing. Only then does what the backup
	// lacks mean it was removed, rather than never there.
	BackupSyncedState bool `json:"backupSyncedState,omitempty"`
	BackupSyncedDecks bool `json:"backupSyncedDecks,omitempty"`
	// StateDone and DecksDone mark the halves already settled.
	StateDone bool `json:"stateDone,omitempty"`
	DecksDone bool `json:"decksDone,omitempty"`
}

// Encode returns the record as stored in DeviceState.
func (p *LibraryRestorePending) Encode() (string, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode library restore record: %w", err)
	}
	return string(data), nil
}

// DecodeLibraryRestorePending reads a stored record. A record this Core
// cannot read settles in favor of the account, the choice that sends nothing.
func DecodeLibraryRestorePending(raw string) LibraryRestorePending {
	var pending LibraryRestorePending
	if err := json.Unmarshal([]byte(raw), &pending); err != nil || !ValidLibraryRestoreMode(pending.Mode) {
		pending.Mode = LibraryRestoreModeAccount
	}
	return pending
}

// LoadLibraryRestorePending returns the restore still to settle, if any.
func LoadLibraryRestorePending(db UserDBI) (pending LibraryRestorePending, found bool, err error) {
	raw, found, err := db.GetDeviceState(DeviceStateKeyLibraryRestorePending)
	if err != nil {
		return LibraryRestorePending{}, false, fmt.Errorf("read library restore record: %w", err)
	}
	if !found {
		return LibraryRestorePending{}, false, nil
	}
	return DecodeLibraryRestorePending(raw), true, nil
}

// StoreLibraryRestorePending saves the restore still to settle.
func StoreLibraryRestorePending(db UserDBI, pending *LibraryRestorePending) error {
	raw, err := pending.Encode()
	if err != nil {
		return err
	}
	if err := db.SetDeviceState(DeviceStateKeyLibraryRestorePending, raw); err != nil {
		return fmt.Errorf("store library restore record: %w", err)
	}
	return nil
}

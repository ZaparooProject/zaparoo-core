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

package backup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/rs/zerolog/log"
)

// WithLibraryRestoreMode sets which side a restore settles account-owned
// library data in favor of: database.LibraryRestoreModeAccount, the default,
// or database.LibraryRestoreModeBackup.
func (m *Manager) WithLibraryRestoreMode(mode string) *Manager {
	m.libraryRestoreMode = mode
	return m
}

// LibraryRestoreMode returns the side a restore by this manager settles
// account-owned library data in favor of.
func (m *Manager) LibraryRestoreMode() string {
	if database.ValidLibraryRestoreMode(m.libraryRestoreMode) {
		return m.libraryRestoreMode
	}
	return database.LibraryRestoreModeAccount
}

// snapshotLibrarySync reads what Library sync last agreed with the account,
// before a restore swaps the user database. It returns nil when this device
// has never synced under a link, which leaves nothing to carry.
//
// The bookkeeping describes this device's standing with the account, not the
// data a backup holds. Rolling it back with the data makes the device forget
// it ever disagreed: the restored flags match the restored bases, so nothing
// looks changed here, and the next pull quietly lays the account's copy over
// what was restored.
func (m *Manager) snapshotLibrarySync() (*database.LibrarySyncBookkeeping, error) {
	userDB := m.database.UserDB
	bookkeeping := &database.LibrarySyncBookkeeping{DeviceState: make(map[string]string)}
	for _, key := range database.LibrarySyncBookkeepingKeys() {
		value, _, err := userDB.GetDeviceState(key)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", key, err)
		}
		bookkeeping.DeviceState[key] = value
	}
	if bookkeeping.DeviceState[database.DeviceStateKeyLibraryStateLink] == "" &&
		bookkeeping.DeviceState[database.DeviceStateKeyLibraryDecksLink] == "" {
		return nil, nil //nolint:nilnil // no link means no bookkeeping to carry
	}
	var err error
	if bookkeeping.StateRows, err = userDB.ListLibraryStateSync(); err != nil {
		return nil, fmt.Errorf("reading library state bookkeeping: %w", err)
	}
	if bookkeeping.DeckRows, err = userDB.ListDeckSync(); err != nil {
		return nil, fmt.Errorf("reading deck bookkeeping: %w", err)
	}
	for i := range bookkeeping.DeckRows {
		// A refusal names deck items by their row IDs, which belong to the
		// database being replaced. The refusal itself is kept: it is how a
		// deck the account already turned down is told from one the restore
		// changed.
		bookkeeping.DeckRows[i].RejectedItems = nil
	}
	return bookkeeping, nil
}

// carryLibrarySync puts the live bookkeeping into the restored user database
// and records the restore as still to be settled against the account. It
// runs after the swap, against the migrated schema.
func (m *Manager) carryLibrarySync(live *database.LibrarySyncBookkeeping) error {
	userDB := m.database.UserDB
	if live == nil {
		// This device has never synced under a link, so there is no
		// standing with the account to settle against, and the choice of a
		// side has nothing to act on. What the backup carried describes
		// another time or another device: left in place it would be trusted
		// by the first pass, which would then lay the account's copy over
		// the restored one unasked. Without it the first pass meets the
		// account as a device new to it does, and keeps both sides.
		cleared := &database.LibrarySyncBookkeeping{DeviceState: map[string]string{
			database.DeviceStateKeyLibraryStateSince:           "",
			database.DeviceStateKeyLibraryStateLink:            "",
			database.DeviceStateKeyLibraryStateMatchGeneration: "",
			database.DeviceStateKeyLibraryDecksSince:           "",
			database.DeviceStateKeyLibraryDecksLink:            "",
			database.DeviceStateKeyLibraryRestorePending:       "",
		}}
		if err := userDB.ReplaceLibrarySyncBookkeeping(cleared); err != nil {
			return fmt.Errorf("clearing restored library sync bookkeeping: %w", err)
		}
		return nil
	}
	pending := database.LibraryRestorePending{Mode: m.LibraryRestoreMode()}
	stateRows, err := userDB.ListLibraryStateSync()
	if err != nil {
		return fmt.Errorf("reading restored library state bookkeeping: %w", err)
	}
	stateAgreed := false
	for i := range stateRows {
		if stateRows[i].Revision > 0 {
			stateAgreed = true
			break
		}
	}
	deckRows, err := userDB.ListDeckSync()
	if err != nil {
		return fmt.Errorf("reading restored deck bookkeeping: %w", err)
	}
	deckIDs := make([]string, 0, len(deckRows))
	for i := range deckRows {
		if deckRows[i].Revision > 0 {
			deckIDs = append(deckIDs, deckRows[i].DeckID)
		}
	}
	pending.BackupSyncedState, err = m.restoredHalfSynced(
		live, database.DeviceStateKeyLibraryStateLink, database.DeviceStateKeyLibraryStateSince, stateAgreed)
	if err != nil {
		return err
	}
	pending.BackupSyncedDecks, err = m.restoredHalfSynced(
		live, database.DeviceStateKeyLibraryDecksLink, database.DeviceStateKeyLibraryDecksSince, len(deckIDs) > 0)
	if err != nil {
		return err
	}
	if pending.BackupSyncedDecks {
		pending.BackupDeckIDs = deckIDs
	}
	raw, err := pending.Encode()
	if err != nil {
		return fmt.Errorf("recording the restore to settle: %w", err)
	}
	carried := *live
	carried.DeviceState = make(map[string]string, len(live.DeviceState)+1)
	for key, value := range live.DeviceState {
		carried.DeviceState[key] = value
	}
	carried.DeviceState[database.DeviceStateKeyLibraryRestorePending] = raw
	if err := userDB.ReplaceLibrarySyncBookkeeping(&carried); err != nil {
		return fmt.Errorf("replacing library sync bookkeeping: %w", err)
	}
	return nil
}

// restoredHalfSynced reports whether the restored database was syncing one
// half of the library under the link this device holds now. Only then does
// something the backup lacks mean it was removed before the backup was
// taken; a backup that was not syncing never knew the account's copy.
//
// The link alone is not enough: it is written before the first pull, so a
// backup can carry it having read nothing. Having read something shows as a
// cursor past the start, or as a row the account had agreed. A device that
// has only pushed still reads from the start, so the cursor alone would miss
// it.
func (m *Manager) restoredHalfSynced(
	live *database.LibrarySyncBookkeeping, linkKey, sinceKey string, agreedRows bool,
) (bool, error) {
	link := live.DeviceState[linkKey]
	if link == "" {
		return false, nil
	}
	restoredLink, _, err := m.database.UserDB.GetDeviceState(linkKey)
	if err != nil {
		return false, fmt.Errorf("reading restored %s: %w", linkKey, err)
	}
	if restoredLink != link {
		return false, nil
	}
	if agreedRows {
		return true, nil
	}
	raw, _, err := m.database.UserDB.GetDeviceState(sinceKey)
	if err != nil {
		return false, fmt.Errorf("reading restored %s: %w", sinceKey, err)
	}
	since, _ := strconv.ParseInt(raw, 10, 64)
	return since > 0, nil
}

// LibrarySyncPosition is how far a device had read the account's library
// when a backup was taken. Everything the account changed after it is what a
// restore of that backup has to settle, so a client can be shown how much
// that is before choosing a side.
type LibrarySyncPosition struct {
	// StateSince and DecksSince are the pull cursors for personal state and
	// decks. A half that was not syncing has none.
	StateSince *int64 `json:"stateSince,omitempty"`
	DecksSince *int64 `json:"decksSince,omitempty"`
	// Link names the endpoint and device link the cursors were read under.
	// They mean nothing against any other.
	Link string `json:"link,omitempty"`
}

// librarySyncPosition reads the position to record with a backup, or nil
// when this device is not syncing its library.
func (m *Manager) librarySyncPosition() *LibrarySyncPosition {
	if m.database == nil || m.database.UserDB == nil {
		return nil
	}
	read := func(key string) string {
		value, _, err := m.database.UserDB.GetDeviceState(key)
		if err != nil {
			return ""
		}
		return value
	}
	cursor := func(key string) *int64 {
		since, err := strconv.ParseInt(read(key), 10, 64)
		if err != nil || since <= 0 {
			return nil
		}
		return &since
	}
	position := &LibrarySyncPosition{Link: read(database.DeviceStateKeyLibraryStateLink)}
	if position.Link != "" {
		position.StateSince = cursor(database.DeviceStateKeyLibraryStateSince)
	}
	decksLink := read(database.DeviceStateKeyLibraryDecksLink)
	switch {
	case decksLink == "":
	case position.Link == "":
		position.Link = decksLink
		position.DecksSince = cursor(database.DeviceStateKeyLibraryDecksSince)
	case decksLink == position.Link:
		position.DecksSince = cursor(database.DeviceStateKeyLibraryDecksSince)
	}
	if position.StateSince == nil && position.DecksSince == nil {
		return nil
	}
	return position
}

// libraryLink names the endpoint and device link a client talks under, the
// same way Library sync labels its bookkeeping.
func (c *remoteClient) libraryLink() string {
	return c.baseURL + "#" + (&OnlineClient{client: c}).CredentialTag()
}

// remoteLibrarySyncPosition is the position to send with a snapshot commit:
// only cursors read under the link the snapshot is committed under, since
// the account they are sent to is the one that has to make sense of them.
func remoteLibrarySyncPosition(client *remoteClient, position *LibrarySyncPosition) (stateSince, decksSince *int64) {
	if position == nil || position.Link != client.libraryLink() {
		return nil, nil
	}
	return position.StateSince, position.DecksSince
}

// Why a restore preview is not available.
const (
	// PreviewReasonSyncOff: Library sync is off, so a restore settles nothing.
	PreviewReasonSyncOff = "sync_off"
	// PreviewReasonNotRecorded: the backup carries no library position.
	PreviewReasonNotRecorded = "not_recorded"
	// PreviewReasonOtherLink: the position was read under another link.
	PreviewReasonOtherLink = "other_link"
	// PreviewReasonUnlinked: the device is not linked to an account.
	PreviewReasonUnlinked = "unlinked"
	// PreviewReasonUnsupported: the account's endpoint cannot count changes.
	PreviewReasonUnsupported = "unsupported"
	// PreviewReasonAccountReset: the account erased its library after the
	// backup, so nothing in it can be compared.
	PreviewReasonAccountReset = "account_reset"
	// PreviewReasonUnreachable: the account could not be asked.
	PreviewReasonUnreachable = "unreachable"
)

const pathLibraryChanges = "/v1/device/library/changes"

// LibrarySyncPreview says how much the account's library has changed since
// a backup was taken: what a restore of it would have to settle one way or
// the other. It counts changes on the account, not differences from the
// backup's contents.
type LibrarySyncPreview struct {
	// Reason says why the counts are missing when Available is false.
	Reason       string `json:"reason,omitempty"`
	GamesChanged int    `json:"gamesChanged"`
	DecksChanged int    `json:"decksChanged"`
	DecksDeleted int    `json:"decksDeleted"`
	Available    bool   `json:"available"`
}

//nolint:tagliatelle // Remote API contract uses snake_case JSON fields.
type libraryChangesResponse struct {
	StateChanged int  `json:"state_changed"`
	DecksChanged int  `json:"decks_changed"`
	DecksDeleted int  `json:"decks_deleted"`
	StateReset   bool `json:"state_reset"`
}

// countLibraryChanges counts what the account changed after position. link is
// checked against the current link when it is known; a position the account
// itself returned needs no check.
func (m *Manager) countLibraryChanges(ctx context.Context, position *LibrarySyncPosition) *LibrarySyncPreview {
	unavailable := func(reason string) *LibrarySyncPreview { return &LibrarySyncPreview{Reason: reason} }
	if !m.cfg.LibrarySyncEnabled() {
		return unavailable(PreviewReasonSyncOff)
	}
	if position == nil || (position.StateSince == nil && position.DecksSince == nil) {
		return unavailable(PreviewReasonNotRecorded)
	}
	client, err := m.newAuthenticatedRemoteClient(m.cfg.OnlineBaseURL(), nil)
	if err != nil {
		if IsRemoteUnlinkedError(err) {
			return unavailable(PreviewReasonUnlinked)
		}
		return unavailable(PreviewReasonUnreachable)
	}
	if position.Link != "" && position.Link != client.libraryLink() {
		return unavailable(PreviewReasonOtherLink)
	}
	query := url.Values{}
	if position.StateSince != nil {
		query.Set("state_since", strconv.FormatInt(*position.StateSince, 10))
	}
	if position.DecksSince != nil {
		query.Set("decks_since", strconv.FormatInt(*position.DecksSince, 10))
	}
	var changes libraryChangesResponse
	err = client.retryRateLimited(ctx, func() error {
		changes = libraryChangesResponse{}
		return client.doJSON(ctx, http.MethodGet, pathLibraryChanges+"?"+query.Encode(), nil, &changes)
	})
	var apiErr *APIError
	switch {
	case err == nil:
	case IsRemoteUnlinkedError(err):
		return unavailable(PreviewReasonUnlinked)
	case errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound ||
		apiErr.Status == http.StatusMethodNotAllowed):
		return unavailable(PreviewReasonUnsupported)
	default:
		log.Debug().Err(err).Msg("library changes since a backup could not be counted")
		return unavailable(PreviewReasonUnreachable)
	}
	if changes.StateReset && position.StateSince != nil {
		return unavailable(PreviewReasonAccountReset)
	}
	preview := &LibrarySyncPreview{Available: true}
	if position.StateSince != nil {
		preview.GamesChanged = changes.StateChanged
	}
	if position.DecksSince != nil {
		preview.DecksChanged, preview.DecksDeleted = changes.DecksChanged, changes.DecksDeleted
	}
	return preview
}

// PreviewLibrarySync fills in how much the account's library changed since a
// local backup was taken.
func (m *Manager) PreviewLibrarySync(ctx context.Context, info *Info) {
	info.LibrarySync = m.countLibraryChanges(ctx, info.syncedTo)
}

// InspectRemote returns one remote backup with how much the account's
// library changed since it was taken.
func (m *Manager) InspectRemote(ctx context.Context, id string) (RemoteBackupInfo, error) {
	client, err := m.newRemoteClient()
	if err != nil {
		return RemoteBackupInfo{}, err
	}
	var resp remoteBackupResponse
	backupPath := remoteBackupPath(id)
	if err := client.retryRateLimited(ctx, func() error {
		resp = remoteBackupResponse{}
		return client.doJSONLimit(ctx, http.MethodGet, backupPath, nil, &resp, remoteManifestResponseLimit)
	}); err != nil {
		return RemoteBackupInfo{}, err
	}
	if resp.ID == "" || resp.ID != id {
		return RemoteBackupInfo{}, fmt.Errorf(
			"remote backup response ID %q does not match requested ID %q", resp.ID, id)
	}
	info := remoteBackupToInfo(&resp)
	// The file list is what a restore needs, not what a preview shows.
	info.Manifest = nil
	var position *LibrarySyncPosition
	if info.syncedState != nil || info.syncedDecks != nil {
		position = &LibrarySyncPosition{StateSince: info.syncedState, DecksSince: info.syncedDecks}
	}
	info.LibrarySync = m.countLibraryChanges(ctx, position)
	return info, nil
}

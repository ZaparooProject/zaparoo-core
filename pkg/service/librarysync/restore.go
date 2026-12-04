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

package librarysync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/rs/zerolog/log"
)

// A backup restore puts back the favorites, reactions, play-later flags and
// decks the backup held, while the sync bookkeeping stays as this device last
// agreed it with the account. The two then disagree wherever the account
// moved on after the backup was taken, and an ordinary pass would read every
// such difference as an edit made here and push it. So the first pass after a
// restore settles the whole library one way instead, the way the user chose
// when starting the restore: the account's copy replaces what was restored,
// or what was restored replaces the account's copy. Nothing else syncs until
// both halves are settled.

// RestorePending reports whether a restore is still to be settled, so the
// scheduler can run the pass that settles it without its startup delay.
func (s *Service) RestorePending() bool {
	_, found, err := database.LoadLibraryRestorePending(s.db.UserDB)
	return err == nil && found
}

// restoreToSettle returns the restore still to settle when the half the
// caller handles is not done yet.
func (s *Service) restoreToSettle(
	done func(*database.LibraryRestorePending) bool,
) (pending database.LibraryRestorePending, settling bool, err error) {
	pending, found, err := database.LoadLibraryRestorePending(s.db.UserDB)
	if err != nil {
		return database.LibraryRestorePending{}, false, fmt.Errorf("check for a restore to settle: %w", err)
	}
	if !found {
		return database.LibraryRestorePending{}, false, nil
	}
	if done(&pending) {
		// This half is settled and the other is not. Ordinary sync waits
		// for both, so that nothing is pushed or pulled around a library
		// that is only half decided.
		return database.LibraryRestorePending{}, false, ErrRestoreUnsettled
	}
	return pending, true, nil
}

// finishRestoreHalf records one settled half. The record is read again under
// a lock because the state and deck passes each hold a copy of their own.
// Once both halves are settled the record goes and the user is told what
// changed.
func (s *Service) finishRestoreHalf(mark func(*database.LibraryRestorePending)) error {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	pending, found, err := database.LoadLibraryRestorePending(s.db.UserDB)
	if err != nil {
		return fmt.Errorf("read the restore being settled: %w", err)
	}
	if !found {
		return nil
	}
	mark(&pending)
	if !pending.StateDone || !pending.DecksDone {
		if err := database.StoreLibraryRestorePending(s.db.UserDB, &pending); err != nil {
			return fmt.Errorf("record the settled half of a restore: %w", err)
		}
		return nil
	}
	if err := s.db.UserDB.DeleteDeviceState(database.DeviceStateKeyLibraryRestorePending); err != nil {
		return fmt.Errorf("clear library restore record: %w", err)
	}
	outcome := &pending.Outcome
	log.Info().Str("mode", pending.Mode).Int("games", outcome.Games).Int("decks", outcome.Decks).
		Int("decksDeleted", outcome.DecksDeleted).Int("decksRevived", outcome.DecksRevived).
		Int("decksWithoutImage", outcome.DecksWithoutImage).Int("keptAccount", outcome.KeptAccount).
		Int("refused", outcome.Refused).
		Msg("restored library settled with the account")
	s.notifyRestoreSettled(&pending)
	return nil
}

func plural(count int, one, many string) string {
	if count == 1 {
		return "1 " + one
	}
	return strconv.Itoa(count) + " " + many
}

// restoreSettledMessage words what settling a restore changed, or returns
// empty strings when the backup and the account already agreed.
func restoreSettledMessage(pending *database.LibraryRestorePending) (title, body string) {
	outcome := &pending.Outcome
	parts := make([]string, 0, 4)
	if outcome.Games > 0 {
		parts = append(parts, plural(outcome.Games, "game", "games"))
	}
	if outcome.Decks > 0 {
		parts = append(parts, plural(outcome.Decks, "deck", "decks"))
	}
	if pending.Mode != database.LibraryRestoreModeBackup {
		if outcome.DecksDeleted > 0 {
			parts = append(parts, plural(outcome.DecksDeleted, "deck removed", "decks removed"))
		}
		if len(parts) == 0 {
			return "", ""
		}
		return "Restore kept your account's library", "Favorites, likes, play later and decks in the backup " +
			"differed from your Zaparoo account (" + strings.Join(parts, ", ") + "), and this device now " +
			"matches the account. To use the backup's copy instead, restore it again and choose the backup."
	}
	if outcome.DecksDeleted > 0 {
		parts = append(parts, plural(outcome.DecksDeleted, "deck deleted from the account",
			"decks deleted from the account"))
	}
	if outcome.DecksRevived > 0 {
		revived := plural(outcome.DecksRevived, "deleted deck brought back", "deleted decks brought back")
		if outcome.DecksWithoutImage > 0 {
			revived += fmt.Sprintf(" (%d without its image)", outcome.DecksWithoutImage)
		}
		parts = append(parts, revived)
	}
	if len(parts) == 0 && outcome.KeptAccount == 0 && outcome.Refused == 0 {
		return "", ""
	}
	if len(parts) > 0 {
		body = "Favorites, likes, play later and decks from the backup were sent to your Zaparoo account (" +
			strings.Join(parts, ", ") + "), and your other devices will follow."
	} else {
		body = "Nothing from the backup changed your Zaparoo account."
	}
	if outcome.KeptAccount > 0 {
		body += " " + plural(outcome.KeptAccount, "deck is", "decks are") +
			" locked on the account and kept the account's copy."
	}
	if outcome.Refused > 0 {
		body += " The account did not take " + plural(outcome.Refused, "item", "items") +
			"; kept on this device only."
	}
	if len(parts) > 0 {
		body += " Restoring the backup made just before this restore, choosing the backup again, sends back " +
			"what this device held then."
	}
	return "Restore replaced your account's library", body
}

func (s *Service) notifyRestoreSettled(pending *database.LibraryRestorePending) {
	title, body := restoreSettledMessage(pending)
	if s.inbox == nil || title == "" {
		return
	}
	if err := s.inbox.Add(title, inbox.WithBody(body), inbox.WithSeverity(inbox.SeverityInfo),
		inbox.WithCategory(inbox.CategoryRestoreLibrarySyncAuthoritative)); err != nil {
		log.Warn().Err(err).Msg("failed to add restore library sync inbox message")
	}
}

// adoptBase takes a row from the account as the new base for its game and
// leaves this device's copies alone.
func (p *statePass) adoptBase(
	ctx context.Context, row *stateRow, identity *titleIdentity,
	base *database.LibraryStateSyncRow, game *localGame,
) error {
	key := identity.key()
	next := row.bookkeeping(identity)
	server := row.fields()
	switch {
	case base != nil:
		next.Unmatched = base.Unmatched && !server.isDefault()
		next.SentPreferredTags = base.SentPreferredTags
		next.RejectedCode, next.RejectedHash = base.RejectedCode, base.RejectedHash
	case game == nil:
		copies, err := p.findCopies(ctx, identity)
		if err != nil {
			return err
		}
		next.Unmatched = len(copies) == 0 && !server.isDefault()
	}
	p.bases[key] = next
	p.changed[key] = true
	return nil
}

// settleRestore settles restored personal state against the account.
func (p *statePass) settleRestore(ctx context.Context, pending *database.LibraryRestorePending) error {
	p.settling = true
	defer func() { p.settling = false }()
	// A game the account had already refused an edit for differs from its
	// base without the restore having made the difference. It is found
	// before the pull, while the refusal still describes the base it was
	// made against: dirtyItems leaves out exactly those games.
	_, dirtyKeys := p.dirtyItems()
	dirty := make(map[string]bool, len(dirtyKeys))
	for _, key := range dirtyKeys {
		dirty[key] = true
	}
	p.refused = make(map[string]bool)
	for key, base := range p.bases {
		if !dirty[key] && desiredFields(p.games[key], base) != baseFields(base) {
			p.refused[key] = true
		}
	}
	// Bring every base up to what the account holds now, so each game is
	// compared with the account and not with what this device last saw.
	if err := p.pull(ctx); err != nil {
		return err
	}
	backupWins := pending.Mode == database.LibraryRestoreModeBackup
	keys := make([]string, 0, len(p.bases))
	for key := range p.bases {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	games := 0
	for _, key := range keys {
		// A game with no base was never on the account, so there is no
		// account copy to weigh it against: it is this device's own and is
		// pushed as new by the next ordinary pass.
		base := p.bases[key]
		held := baseFields(base)
		desired := desiredFields(p.games[key], base)
		if desired == held || p.refused[key] {
			continue
		}
		games++
		target := held
		if backupWins {
			target = desired
			if !pending.BackupSyncedState {
				// The backup never knew the account's copy, so a flag it
				// lacks was not removed, only never set: add, do not clear.
				target = layerFields(held, desired)
			}
		}
		if target == desired {
			continue
		}
		identity := newTitleIdentity(base.MediaType, base.SystemID, base.CoreSlug, base.VariantTags)
		mask := fieldMask{
			Favorite: target.Favorite != desired.Favorite,
			Intent:   target.Intent != desired.Intent,
			Reaction: target.Reaction != desired.Reaction,
		}
		matched, starred, err := p.applyDelta(ctx, &identity, mask, target, base.PreferredTags)
		if err != nil {
			return err
		}
		base.Unmatched = !matched && !held.isDefault()
		if starred != nil {
			base.SentPreferredTags = starred
		}
		p.changed[key] = true
	}
	if err := p.flush(ctx); err != nil {
		return err
	}
	if backupWins {
		if err := p.push(ctx); err != nil {
			return err
		}
	}
	rejected := p.result.Rejected
	log.Info().Str("mode", pending.Mode).Int("games", games).Int("pushed", p.result.Pushed).
		Int("rejected", rejected).Msg("restored library state settled")
	return p.svc.finishRestoreHalf(func(record *database.LibraryRestorePending) {
		record.StateDone = true
		record.Outcome.Games += games
		record.Outcome.Refused += rejected
	})
}

// accountDecks is the account's decks as one settle pass read them.
type accountDecks struct {
	live map[string]*deckSync
	// deleted maps a deck the account deleted since this device last pulled
	// to the revision of its deletion.
	deleted map[string]int64
	cursor  int64
}

func (p *deckPass) fetchAccountDecks(ctx context.Context) (*accountDecks, error) {
	account := &accountDecks{live: make(map[string]*deckSync), deleted: make(map[string]int64)}
	collect := func(since int64, visit func(*deckSync)) error {
		for range deckPullMaxPages {
			page, err := fetchDeckPage(ctx, p.client, since)
			if err != nil {
				return err
			}
			for i := range page.Items {
				visit(&page.Items[i])
			}
			if page.NextSince > since {
				since = page.NextSince
			}
			if since > account.cursor {
				account.cursor = since
			}
			if !page.HasMore {
				return nil
			}
		}
		// A deck missing from a partial listing would pass for one the
		// account deleted.
		return errors.New("the account's deck list did not end within the page limit")
	}
	// A pull from the start lists every deck the account holds, in full,
	// and no deleted ones.
	if err := collect(0, func(remote *deckSync) {
		if deckID, err := database.NormalizeDeckID(remote.DeckID); err == nil && !remote.Deleted {
			account.live[deckID] = remote
		}
	}); err != nil {
		return nil, err
	}
	raw, _, err := p.userDB().GetDeviceState(DeviceStateKeyDecksSince)
	if err != nil {
		return nil, fmt.Errorf("read deck cursor: %w", err)
	}
	since, _ := strconv.ParseInt(raw, 10, 64)
	if since <= 0 {
		return account, nil
	}
	// The second read reaches past the first, so the cursor stored afterwards
	// is past it too. Whatever it returns replaces what the first read held:
	// a deck changed or deleted in between is settled as it stands now.
	if err := collect(since, func(remote *deckSync) {
		deckID, normErr := database.NormalizeDeckID(remote.DeckID)
		switch {
		case normErr != nil:
		case remote.Deleted:
			account.deleted[deckID] = remote.Revision
			delete(account.live, deckID)
		default:
			account.live[deckID] = remote
			delete(account.deleted, deckID)
		}
	}); err != nil {
		return nil, err
	}
	return account, nil
}

// settleRestore settles restored decks against the account.
func (p *deckPass) settleRestore(ctx context.Context, pending *database.LibraryRestorePending) error {
	account, err := p.fetchAccountDecks(ctx)
	if err != nil {
		return err
	}
	list, err := p.userDB().ListDecks()
	if err != nil {
		return fmt.Errorf("list decks: %w", err)
	}
	ids := make(map[string]struct{})
	foreign := make(map[string]bool)
	for i := range list {
		ids[list[i].DeckID] = struct{}{}
		foreign[list[i].DeckID] = !list[i].Owned
	}
	for deckID := range p.rows {
		ids[deckID] = struct{}{}
	}
	for deckID := range account.live {
		ids[deckID] = struct{}{}
	}
	inBackup := make(map[string]bool, len(pending.BackupDeckIDs))
	for _, deckID := range pending.BackupDeckIDs {
		inBackup[deckID] = true
	}
	sorted := make([]string, 0, len(ids))
	for deckID := range ids {
		if !foreign[deckID] {
			sorted = append(sorted, deckID)
		}
	}
	sort.Strings(sorted)

	settle := &deckSettle{pass: p, pending: pending, account: account, inBackup: inBackup}
	p.reviving = make(map[string]bool)
	for _, deckID := range sorted {
		if err := settle.deck(deckID); err != nil {
			return err
		}
	}
	if account.cursor > 0 {
		value := strconv.FormatInt(account.cursor, 10)
		if err := p.userDB().SetDeviceState(DeviceStateKeyDecksSince, value); err != nil {
			return fmt.Errorf("store deck cursor: %w", err)
		}
	}
	p.svc.lastDeckPull.Store(p.svc.now().UnixNano())
	if pending.Mode == database.LibraryRestoreModeBackup {
		if err := p.push(ctx); err != nil {
			return err
		}
	}
	outcome := settle.accepted()
	outcome.Refused += p.result.Rejected
	log.Info().Str("mode", pending.Mode).Int("decks", outcome.Decks).Int("deleted", outcome.DecksDeleted).
		Int("revived", outcome.DecksRevived).Int("rejected", p.result.Rejected).Msg("restored decks settled")
	return p.svc.finishRestoreHalf(func(record *database.LibraryRestorePending) {
		record.DecksDone = true
		record.Outcome.Decks += outcome.Decks
		record.Outcome.DecksDeleted += outcome.DecksDeleted
		record.Outcome.DecksRevived += outcome.DecksRevived
		record.Outcome.DecksWithoutImage += outcome.DecksWithoutImage
		record.Outcome.KeptAccount += outcome.KeptAccount
		record.Outcome.Refused += outcome.Refused
	})
}

// deckSettle decides, deck by deck, which side a restored deck takes.
type deckSettle struct {
	pass     *deckPass
	pending  *database.LibraryRestorePending
	account  *accountDecks
	inBackup map[string]bool
	noImage  map[string]bool
	sent     []string
	removed  []string
	revived  []string
	outcome  database.LibraryRestoreOutcome
}

// accepted returns the outcome with what the account took from the backup
// counted in, read from the bookkeeping the push left behind.
func (d *deckSettle) accepted() database.LibraryRestoreOutcome {
	p := d.pass
	outcome := d.outcome
	for _, deckID := range d.sent {
		if row := p.rows[deckID]; row != nil && row.RejectedCode == "" && !row.Locked {
			outcome.Decks++
		}
	}
	for _, deckID := range d.removed {
		// A delete the account applied leaves no row behind.
		if p.rows[deckID] == nil {
			outcome.DecksDeleted++
		}
	}
	for _, deckID := range d.revived {
		if p.reviving[deckID] {
			continue
		}
		outcome.DecksRevived++
		if d.noImage[deckID] {
			outcome.DecksWithoutImage++
		}
	}
	return outcome
}

func (d *deckSettle) backupWins() bool {
	return d.pending.Mode == database.LibraryRestoreModeBackup
}

func (d *deckSettle) deck(deckID string) error {
	p := d.pass
	local, err := p.userDB().GetDeck(deckID)
	if err != nil && !errors.Is(err, database.ErrDeckNotFound) {
		return fmt.Errorf("read deck %s: %w", deckID, err)
	}
	if errors.Is(err, database.ErrDeckNotFound) {
		local = nil
	}
	row := p.rows[deckID]
	if local != nil && row != nil && row.RejectedHash != "" {
		if content := localDeckContent(local); content.hash() == row.RejectedHash {
			// The account had already refused exactly this deck before the
			// restore, so the difference is not one the restore made. It
			// stays as it was, kept here and marked as not synced, whether
			// the account holds another copy of it or has deleted it.
			return nil
		}
	}
	if remote := d.account.live[deckID]; remote != nil {
		return d.held(deckID, local, remote)
	}
	if local == nil {
		if row != nil {
			return p.dropRow(deckID)
		}
		return nil
	}
	revision, deleted := d.account.deleted[deckID]
	if !deleted && !d.inBackup[deckID] && (row == nil || row.Revision == 0) {
		// Never on the account: the deck is this device's own, and the next
		// ordinary pass offers it as new.
		return nil
	}
	if !d.backupWins() {
		d.outcome.DecksDeleted++
		if err := p.deleteLocal(deckID); err != nil {
			return err
		}
		if row != nil {
			return p.dropRow(deckID)
		}
		return nil
	}
	return d.revive(deckID, local, row, revision)
}

// held settles a deck the account holds.
func (d *deckSettle) held(deckID string, local *database.Deck, remote *deckSync) error {
	p := d.pass
	server := serverDeckContent(remote)
	agreed := &database.DeckSyncRow{
		DeckID: deckID, Snapshot: server.encode(), Revision: remote.Revision, Locked: remote.IsLocked,
	}
	if local != nil && localDeckContent(local).encode() == agreed.Snapshot {
		if !d.backupWins() && local.CoverPending != "" {
			// The cover change is the backup's too, and the account was
			// chosen: the account's image stays.
			if err := p.discardCoverChange(deckID, remote); err != nil {
				return err
			}
		}
		return p.saveRow(agreed)
	}
	// The account keeps its copy when it was chosen, when it locked the
	// deck, and when the backup lacks the deck without ever having known
	// the account's decks: a deck never seen is not a deck deleted.
	keepAccount := !d.backupWins() || remote.IsLocked || (local == nil && !d.pending.BackupSyncedDecks)
	if !keepAccount {
		if local == nil {
			d.removed = append(d.removed, deckID)
		} else {
			d.sent = append(d.sent, deckID)
		}
		// With the account's current copy as the base, the push that follows
		// sends the backup's deck, or its absence, as a change made here.
		return p.saveRow(agreed)
	}
	if d.backupWins() && remote.IsLocked {
		d.outcome.KeptAccount++
	} else {
		d.outcome.Decks++
	}
	if err := p.writeLocal(deckID, remote, &server, local); err != nil {
		return err
	}
	if local != nil && local.CoverPending != "" {
		if err := p.discardCoverChange(deckID, remote); err != nil {
			return err
		}
	}
	return p.saveRow(agreed)
}

// revive sets a deck the account deleted up to be pushed back from the
// backup, under its own ID so the cards written for it keep working.
func (d *deckSettle) revive(deckID string, local *database.Deck, row *database.DeckSyncRow, revision int64) error {
	p := d.pass
	d.revived = append(d.revived, deckID)
	p.reviving[deckID] = true
	if err := d.reviveCover(local); err != nil {
		return err
	}
	if revision > 0 {
		// An update against the deletion's own revision brings the deck back.
		return p.saveRow(&database.DeckSyncRow{DeckID: deckID, Revision: revision})
	}
	if row == nil {
		return nil
	}
	// The deletion's revision is not known. Without a row the deck is
	// offered as new, the account answers with the deletion, and the deck
	// is pushed against that. A stale row would instead pass for an agreed
	// copy and have the deletion applied here.
	return p.dropRow(deckID)
}

// reviveCover queues a revived deck's cover to be sent again. The account
// dropped the image when it deleted the deck, so only a cover file this
// device still holds can bring it back.
func (d *deckSettle) reviveCover(local *database.Deck) error {
	p := d.pass
	hasFile := false
	if local.CoverFile != "" && p.svc.deckCovers != nil {
		_, readErr := p.svc.deckCovers.Read(local.CoverFile)
		hasFile = readErr == nil
	}
	if !hasFile {
		if local.RemoteImageURL() != "" || local.CoverFile != "" {
			d.markNoImage(local.DeckID)
		}
		return nil
	}
	if local.CoverPending == database.DeckCoverPendingSet {
		return nil
	}
	if _, err := p.userDB().UpdateDeck(local.DeckID, func(deck *database.Deck) error {
		deck.CoverPending = database.DeckCoverPendingSet
		return nil
	}); err != nil {
		// The deck still comes back; only its image stays behind.
		log.Warn().Err(err).Str("deck", local.DeckID).Msg("cover of a revived deck could not be queued")
		d.markNoImage(local.DeckID)
	}
	return nil
}

func (d *deckSettle) markNoImage(deckID string) {
	if d.noImage == nil {
		d.noImage = make(map[string]bool)
	}
	d.noImage[deckID] = true
}

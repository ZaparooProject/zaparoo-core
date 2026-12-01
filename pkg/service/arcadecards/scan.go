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

package arcadecards

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/rs/zerolog/log"
)

const (
	modelsPending = models.ArcadeCardPending
	modelsSaved   = models.ArcadeCardSaved
	modelsFailed  = models.ArcadeCardFailed
	// inlineLimit is the largest encoded card written into a Zaparoo card
	// before trying a reference; no NFC tag Core writes holds more.
	inlineLimit = 8 << 10
)

// ErrTooLarge is wrapped by Deps.Write when the text does not fit the card.
var ErrTooLarge = errors.New("the card is too small")

// update is a device copy to write to a Zaparoo card.
type update struct {
	family   *arcadecard.Family
	data     []byte
	revision uint64
}

// waiting returns the saves the device holds that the card text is behind
// on: each family with a newer device copy than the card's, or a blank card
// slot the device has filled.
func (m *Manager) waiting(uid, text string) ([]update, error) {
	script, err := zapscript.NewParser(text).ParseScript()
	if err != nil {
		return nil, fmt.Errorf("parse card: %w", err)
	}
	if !arcadecard.HasCards(script.Memory) {
		return nil, nil
	}
	mem := script.Memory
	var out []update
	for _, family := range arcadecard.Families() {
		rec, ok, err := m.d.Store.GetArcadeCard(recordKey(uid, family.ID))
		if err != nil {
			return nil, fmt.Errorf("read arcade card record: %w", err)
		}
		if !ok {
			continue
		}
		slot, err := arcadecard.Select(mem, family)
		if err != nil {
			continue
		}
		if !slot.Blank && slot.Card.Revision >= rec.Revision {
			continue
		}
		data, err := m.readCopy(rec.Hash, rec.Size)
		if err != nil {
			logErr(err, "device copy of an arcade card is missing")
			continue
		}
		out = append(out, update{family: family, data: data, revision: rec.Revision})
		// A filled blank is no longer blank for the next family.
		c := arcadecard.NewReference(family, data, rec.Revision)
		encoded, err := arcadecard.Encode(&c)
		if err != nil {
			return nil, fmt.Errorf("encode arcade card: %w", err)
		}
		if mem, err = arcadecard.Store(mem, &slot, encoded); err != nil {
			return nil, fmt.Errorf("store arcade card: %w", err)
		}
	}
	return out, nil
}

// buildText returns text with each update stored in its card slot, as the
// card's own data or, when refs is set or the data is too big for any card,
// as a reference to the device copy.
func buildText(text string, ups []update, refs bool) (string, error) {
	script, parseErr := zapscript.NewParser(text).ParseScript()
	if parseErr != nil {
		return "", fmt.Errorf("parse card: %w", parseErr)
	}
	mem := script.Memory
	for _, u := range ups {
		slot, err := arcadecard.Select(mem, u.family)
		if err != nil {
			return "", fmt.Errorf("choose arcade card: %w", err)
		}
		c := arcadecard.NewCard(u.family, u.data, u.revision)
		encoded, err := arcadecard.Encode(&c)
		if err != nil {
			return "", fmt.Errorf("encode arcade card: %w", err)
		}
		if refs || len(encoded) > inlineLimit {
			c = arcadecard.NewReference(u.family, u.data, u.revision)
			if encoded, err = arcadecard.Encode(&c); err != nil {
				return "", fmt.Errorf("encode arcade card: %w", err)
			}
		}
		if mem, err = arcadecard.Store(mem, &slot, encoded); err != nil {
			return "", fmt.Errorf("store arcade card: %w", err)
		}
	}
	out, err := zapscript.ReplaceMemory(text, mem)
	if err != nil {
		return "", fmt.Errorf("write card memory: %w", err)
	}
	return out, nil
}

// writeUpdates writes the updates to the card and returns its new text. A
// card too small for the data gets references to the device copies, which
// other devices fetch through Online backup.
func (m *Manager) writeUpdates(ctx context.Context, owner Owner, text string, ups []update) (string, error) {
	if m.d.Write == nil {
		return "", ErrNotWritable
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	newText, err := buildText(text, ups, false)
	if err != nil {
		return "", err
	}
	written, err := m.d.Write(ctx, owner.ReaderID, owner.UID, newText)
	if errors.Is(err, ErrTooLarge) {
		if newText, err = buildText(text, ups, true); err != nil {
			return "", err
		}
		written, err = m.d.Write(ctx, owner.ReaderID, owner.UID, newText)
	}
	if err != nil {
		return "", fmt.Errorf("write arcade card: %w", err)
	}
	if m.d.Supersede != nil {
		m.d.Supersede(owner.UID)
	}
	for _, u := range ups {
		log.Info().Str("family", u.family.ID).Uint64("revision", u.revision).Msg("arcade card written to its card")
	}
	return written, nil
}

// Scan is a tap of a Zaparoo card.
type Scan struct {
	Owner Owner
	Text  string
	// Writable is set when Core can write the card back.
	Writable bool
	// MediaActive is set when media is playing.
	MediaActive bool
}

// ScanResult says what became of a tap.
type ScanResult struct {
	// Text is the card's text after any save written to it.
	Text string
	// Consumed is set when the tap did its job and must not run.
	Consumed bool
}

// HandleScan writes any save waiting for the tapped card, and inserts a
// player card into the running game. A tap that saved while media plays is
// consumed; with nothing playing it goes on to run with the card's new text.
func (m *Manager) HandleScan(ctx context.Context, sc *Scan) (ScanResult, error) {
	res := ScanResult{Text: sc.Text}
	script, err := zapscript.NewParser(sc.Text).ParseScript()
	if err != nil || !arcadecard.HasCards(script.Memory) {
		return res, nil //nolint:nilerr // not an arcade card; the scan runs as usual
	}
	player := len(script.Cmds) == 0
	m.flushOwner(sc.Owner.UID)

	saved := false
	if sc.Writable {
		ups, err := m.waiting(sc.Owner.UID, sc.Text)
		if err != nil {
			logErr(err, "could not check arcade card saves")
		}
		if len(ups) > 0 {
			writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
			text, err := m.writeUpdates(writeCtx, sc.Owner, sc.Text, ups)
			cancel()
			if err != nil {
				m.notify(modelsFailed, ups[0].family, sc.Owner.ReaderID, err)
				return res, err
			}
			res.Text = text
			saved = true
			m.setOwnerText(sc.Owner.UID, text)
			for _, u := range ups {
				m.notify(modelsSaved, u.family, sc.Owner.ReaderID, nil)
			}
		}
	}

	if player {
		owner := sc.Owner
		owner.Text = res.Text
		newScript, err := zapscript.NewParser(res.Text).ParseScript()
		if err != nil {
			return res, fmt.Errorf("parse card: %w", err)
		}
		res.Consumed = true
		// A tap that only saved, with no game to insert the card into, did
		// its job.
		if saved && !m.Active() {
			return res, nil
		}
		if err := m.Insert(ctx, owner, newScript.Memory, sc.Writable); err != nil {
			if saved && errors.Is(err, ErrNoSession) {
				return res, nil
			}
			return res, err
		}
		return res, nil
	}
	res.Consumed = saved && sc.MediaActive
	return res, nil
}

// Insert puts a player card into the running game: into a free seat, or in
// place of the card already in, which is saved first.
func (m *Manager) Insert(ctx context.Context, owner Owner, memory zapscript.Memory, writable bool) error {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		m.notify(modelsFailed, nil, owner.ReaderID, ErrNoSession)
		return ErrNoSession
	}
	family := s.target.Family
	if !writable {
		m.notify(modelsFailed, family, owner.ReaderID, ErrNotWritable)
		return ErrNotWritable
	}
	slot, err := arcadecard.Select(memory, family)
	if err != nil {
		m.notify(modelsFailed, family, owner.ReaderID, err)
		return fmt.Errorf("choose arcade card: %w", err)
	}
	data, err := m.cardData(ctx, &slot, family)
	if err != nil {
		m.notify(modelsFailed, family, owner.ReaderID, err)
		return err
	}
	m.adopt(owner.UID, family, data, slot.Card.Revision)

	s.mu.Lock()
	seatIdx := -1
	for _, st := range s.seats {
		if st.owner.UID == owner.UID {
			// The card can be newer than the seat, when it was played on
			// another device meanwhile. The game's next save must still be
			// newer than the card, or it is never written to it.
			if slot.Card.Revision > st.revision {
				st.revision = slot.Card.Revision
				m.markPlaced(s, st)
			}
			s.mu.Unlock()
			log.Debug().Msg("arcade card already inserted")
			return nil
		}
	}
	for _, idx := range seatIndexes(s.target.Files) {
		if _, taken := s.seats[idx]; !taken {
			seatIdx = idx
			break
		}
	}
	s.mu.Unlock()

	if seatIdx < 0 {
		// Every seat is taken: the first card comes out, saved first.
		seatIdx = 0
		m.commit(s, true)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		m.notify(modelsFailed, family, owner.ReaderID, ErrNoSession)
		return ErrNoSession
	default:
	}
	// The new owner goes in the ledger with the placed files, so the ledger
	// never names one card's owner for another card's data.
	files := seatFiles(s.target.Files, seatIdx)
	prevOwners := slices.Clone(s.ledger.Owners)
	s.ledger.Owners = slices.DeleteFunc(s.ledger.Owners, func(o ledgerOwner) bool { return o.Seat == seatIdx })
	s.ledger.Owners = append(s.ledger.Owners, ledgerOwner{
		UID: owner.UID, ReaderID: owner.ReaderID, Seat: seatIdx, Revision: slot.Card.Revision,
	})
	if err := m.place(s.ledger, files, data); err != nil {
		s.ledger.Owners = prevOwners
		if prev := s.seats[seatIdx]; prev != nil {
			// The card that was in goes back in.
			if putErr := m.place(s.ledger, files, prev.current); putErr != nil {
				logErr(putErr, "could not put the arcade card back")
			}
			m.markPlaced(s, prev)
		}
		m.notify(modelsFailed, family, owner.ReaderID, err)
		return fmt.Errorf("place arcade card: %w", err)
	}
	s.seats[seatIdx] = newSeat(owner, files, data, slot.Card.Revision)
	log.Info().Str("family", family.ID).Int("seat", seatIdx).Msg("arcade card inserted")
	return nil
}

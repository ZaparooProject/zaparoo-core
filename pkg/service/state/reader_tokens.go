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

package state

import (
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
)

// TokenRedactor removes credentials from a token's text and data before they
// are sent to API clients.
type TokenRedactor func(text, data string) (redactedText, redactedData string)

// SetTokenRedactor sets how readers.tokens notifications redact a card's
// contents. Until one is set, those notifications carry no text or data.
func (s *State) SetTokenRedactor(fn TokenRedactor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenRedactor = fn
}

// readerTokenChange is a readers.tokens notification prepared under s.mu and
// sent after it is released.
type readerTokenChange struct {
	redact   TokenRedactor
	token    *tokens.Token
	readerID string
}

// readerTokenChangeLocked prepares the readers.tokens notification for the
// card now on readerID, nil when it is empty. Only readers that report
// removal are reported, as ReaderTokens lists only theirs. Requires s.mu.
func (s *State) readerTokenChangeLocked(readerID string, token *tokens.Token) *readerTokenChange {
	if !s.reportsRemovalLocked(readerID) {
		return nil
	}
	change := &readerTokenChange{readerID: readerID, redact: s.tokenRedactor}
	if token != nil {
		copied := *token
		change.token = &copied
	}
	return change
}

// send delivers a prepared readers.tokens notification. A nil change sends
// nothing.
func (c *readerTokenChange) send(ns chan<- models.Notification) {
	if c == nil {
		return
	}
	payload := models.ReaderTokenParams{ReaderID: c.readerID}
	if c.token != nil {
		resp := models.TokenResponse{
			Type:     c.token.Type,
			UID:      c.token.UID,
			ScanTime: c.token.ScanTime,
			ReaderID: c.readerID,
			Traits:   c.token.ReaderTraits,
		}
		if c.redact != nil {
			resp.Text, resp.Data = c.redact(c.token.Text, c.token.Data)
		}
		payload.Token = &resp
	}
	notifications.ReadersTokens(ns, payload)
}

// reportsRemovalLocked reports whether readerID is a connected reader that
// says when a card leaves it. Requires s.mu.
func (s *State) reportsRemovalLocked(readerID string) bool {
	r, ok := s.readers[readerID]
	return ok && r != nil && slices.Contains(r.Capabilities(), readers.CapabilityRemovable)
}

// ReaderToken returns the card resting on readerID. Like ReaderTokens, only a
// reader that reports removal has one.
func (s *State) ReaderToken(readerID string) (tokens.Token, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.reportsRemovalLocked(readerID) {
		return tokens.Token{}, false
	}
	t, ok := s.readerTokens[readerID]
	return t, ok
}

// RewriteReaderToken records that written is now the contents of the card
// resting on its reader. A reader reports a card once while it rests there,
// and a write suppresses the read it makes, so without this the card would
// be recorded with what it held before the write until it is lifted. It does
// nothing when another card, or none, rests on the reader.
func (s *State) RewriteReaderToken(written *tokens.Token) {
	if written == nil || written.ReaderID == "" || written.UID == "" {
		return
	}
	s.mu.Lock()
	present, ok := s.readerTokens[written.ReaderID]
	if !ok || present.UID != written.UID || (present.Text == written.Text && present.Data == written.Data) {
		s.mu.Unlock()
		return
	}
	present.Text = written.Text
	present.Data = written.Data
	s.readerTokens[written.ReaderID] = present
	tokenChange := s.readerTokenChangeLocked(written.ReaderID, &present)
	s.mu.Unlock()

	tokenChange.send(s.Notifications)
}

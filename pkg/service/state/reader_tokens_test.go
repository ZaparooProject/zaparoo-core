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
	"encoding/json"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTokenTestReader(readerID string, removable bool) *mocks.MockReader {
	r := mocks.NewMockReader()
	r.On("ReaderID").Return(readerID).Maybe()
	r.On("Path").Return("/dev/" + readerID).Maybe()
	r.On("Metadata").Return(readers.DriverMetadata{ID: "pn532"}).Maybe()
	r.On("Close").Return(nil).Maybe()
	caps := []readers.Capability{}
	if removable {
		caps = append(caps, readers.CapabilityRemovable)
	}
	r.On("Capabilities").Return(caps).Maybe()
	return r
}

// nextNotification returns the next notification with method, skipping any
// other kind.
func nextNotification(t *testing.T, ns <-chan models.Notification, method string) models.Notification {
	t.Helper()
	deadline := time.After(time.Second)
	for {
		select {
		case n := <-ns:
			if n.Method == method {
				return n
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", method)
			return models.Notification{}
		}
	}
}

// noNotification fails if a notification with method arrives soon.
func noNotification(t *testing.T, ns <-chan models.Notification, method string) {
	t.Helper()
	deadline := time.After(50 * time.Millisecond)
	for {
		select {
		case n := <-ns:
			if n.Method == method {
				t.Fatalf("unexpected %s: %s", method, string(n.Params))
			}
		case <-deadline:
			return
		}
	}
}

func decodeReaderToken(t *testing.T, n models.Notification) models.ReaderTokenParams {
	t.Helper()
	var p models.ReaderTokenParams
	require.NoError(t, json.Unmarshal(n.Params, &p))
	return p
}

func TestReadersTokens_ReportsPlacedSwappedAndLiftedCards(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetTokenRedactor(func(text, data string) (redactedText, redactedData string) {
		return "redacted:" + text, data
	})
	st.SetReader(newTokenTestReader("slot1", true))

	now := time.Now()
	first := &tokens.Token{UID: "a", Text: "game-a", ReaderID: "slot1", ScanTime: now}
	st.SetReaderToken("slot1", first, now)
	p := decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	assert.Equal(t, "slot1", p.ReaderID)
	require.NotNil(t, p.Token)
	assert.Equal(t, "a", p.Token.UID)
	assert.Equal(t, "slot1", p.Token.ReaderID)
	assert.Equal(t, "redacted:game-a", p.Token.Text)

	// The same card read again is not a change.
	st.SetReaderToken("slot1", first, now)
	st.KeepReaderToken("slot1", first)
	noNotification(t, ns, models.NotificationReadersTokens)

	second := &tokens.Token{UID: "b", Text: "game-b", ReaderID: "slot1", ScanTime: now}
	st.SetReaderToken("slot1", second, now)
	p = decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	require.NotNil(t, p.Token)
	assert.Equal(t, "b", p.Token.UID)

	got, ok := st.ReaderToken("slot1")
	require.True(t, ok)
	assert.Equal(t, "b", got.UID)

	st.ReleaseReaderToken("slot1", now, false)
	p = decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	assert.Equal(t, "slot1", p.ReaderID)
	assert.Nil(t, p.Token)
	_, ok = st.ReaderToken("slot1")
	assert.False(t, ok)

	// An empty reader lifted again reports nothing.
	st.ReleaseReaderToken("slot1", now, false)
	noNotification(t, ns, models.NotificationReadersTokens)
}

func TestReadersTokens_KeepReaderTokenReportsAReturningCard(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetReader(newTokenTestReader("slot1", true))

	st.KeepReaderToken("slot1", &tokens.Token{UID: "a", Text: "game-a", ReaderID: "slot1"})
	p := decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	require.NotNil(t, p.Token)
	assert.Equal(t, "a", p.Token.UID)
	assert.Empty(t, p.Token.Text, "without a redactor no contents are sent")
}

func TestReadersTokens_RemoveReaderReportsTheSlotEmpty(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetReader(newTokenTestReader("slot1", true))
	st.SetReaderToken("slot1", &tokens.Token{UID: "a", Text: "game-a", ReaderID: "slot1"}, time.Now())
	nextNotification(t, ns, models.NotificationReadersTokens)

	st.RemoveReader("slot1")
	p := decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	assert.Equal(t, "slot1", p.ReaderID)
	assert.Nil(t, p.Token)
}

// A reader that cannot report removal never says its card left, so its
// cards are not reported as resting on it.
func TestReadersTokens_IgnoresReadersWithoutRemoval(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetReader(newTokenTestReader("barcode", false))

	st.SetReaderToken("barcode", &tokens.Token{UID: "a", Text: "game-a", ReaderID: "barcode"}, time.Now())
	st.ReleaseReaderToken("barcode", time.Now(), false)
	st.SetReaderToken("barcode", &tokens.Token{UID: "b", Text: "game-b", ReaderID: "barcode"}, time.Now())
	st.RemoveReader("barcode")
	noNotification(t, ns, models.NotificationReadersTokens)

	_, ok := st.ReaderToken("barcode")
	assert.False(t, ok)
}

func TestActiveCardNotificationsCarryTheReader(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")

	first := tokens.Token{UID: "a", Text: "game-a", ReaderID: "reader-1", ScanTime: time.Now()}
	st.SetActiveCard(first)
	var added models.TokenResponse
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensAdded).Params, &added))
	assert.Equal(t, "reader-1", added.ReaderID)
	assert.Equal(t, "a", added.UID)

	// A removal reports the card that was active.
	st.SetActiveCard(tokens.Token{})
	var removed models.TokenResponse
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensRemoved).Params, &removed))
	assert.Equal(t, "a", removed.UID)
	assert.Equal(t, "reader-1", removed.ReaderID)

	st.SetActiveCard(tokens.Token{UID: "b", Text: "game-b", ReaderID: "reader-2", ScanTime: time.Now()})
	nextNotification(t, ns, models.NotificationTokensAdded)
	st.ClearActiveCardFrom("reader-2")
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensRemoved).Params, &removed))
	assert.Equal(t, "b", removed.UID)
	assert.Equal(t, "reader-2", removed.ReaderID)
}

// tokens.added and tokens.removed take credentials out of the card's
// contents the way the tokens method does.
func TestActiveCardNotificationsAreRedacted(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetTokenRedactor(func(text, _ string) (redactedText, redactedData string) {
		return "redacted:" + text, ""
	})

	st.SetActiveCard(tokens.Token{
		UID: "a", Text: "secret-a", Data: "raw-a", ReaderID: "reader-1", ScanTime: time.Now(),
	})
	var got models.TokenResponse
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensAdded).Params, &got))
	assert.Equal(t, "redacted:secret-a", got.Text)
	assert.Empty(t, got.Data)

	st.SetActiveCard(tokens.Token{})
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensRemoved).Params, &got))
	assert.Equal(t, "redacted:secret-a", got.Text)
	assert.Empty(t, got.Data)

	st.SetActiveCard(tokens.Token{
		UID: "b", Text: "secret-b", Data: "raw-b", ReaderID: "reader-2", ScanTime: time.Now(),
	})
	nextNotification(t, ns, models.NotificationTokensAdded)
	st.ClearActiveCardFrom("reader-2")
	require.NoError(t, json.Unmarshal(nextNotification(t, ns, models.NotificationTokensRemoved).Params, &got))
	assert.Equal(t, "redacted:secret-b", got.Text)
	assert.Empty(t, got.Data)
}

// A card written while it rests on a reader is recorded with what it holds
// now, because the reader never reports it again until it is lifted.
func TestRewriteReaderToken_RecordsTheWrittenContents(t *testing.T) {
	t.Parallel()
	st, ns := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	st.SetReader(newTokenTestReader("slot1", true))
	st.SetReaderToken("slot1", &tokens.Token{UID: "a", Text: "old", Data: "6f6c64", ReaderID: "slot1"}, time.Now())
	nextNotification(t, ns, models.NotificationReadersTokens)

	// Another card's write changes nothing here.
	st.RewriteReaderToken(&tokens.Token{UID: "b", Text: "other", ReaderID: "slot1"})
	noNotification(t, ns, models.NotificationReadersTokens)

	st.RewriteReaderToken(&tokens.Token{UID: "a", Text: "new", Data: "6e6577", ReaderID: "slot1"})
	p := decodeReaderToken(t, nextNotification(t, ns, models.NotificationReadersTokens))
	require.NotNil(t, p.Token)
	assert.Equal(t, "a", p.Token.UID)
	got, ok := st.ReaderToken("slot1")
	require.True(t, ok)
	assert.Equal(t, "new", got.Text)
	assert.Equal(t, "6e6577", got.Data)

	// The same contents again is not a change.
	st.RewriteReaderToken(&tokens.Token{UID: "a", Text: "new", Data: "6e6577", ReaderID: "slot1"})
	noNotification(t, ns, models.NotificationReadersTokens)

	// Nothing on the reader: nothing is recorded.
	st.ReleaseReaderToken("slot1", time.Now(), false)
	nextNotification(t, ns, models.NotificationReadersTokens)
	st.RewriteReaderToken(&tokens.Token{UID: "a", Text: "newer", ReaderID: "slot1"})
	_, ok = st.ReaderToken("slot1")
	assert.False(t, ok)
}

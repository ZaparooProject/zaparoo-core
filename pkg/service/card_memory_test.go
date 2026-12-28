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
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// untargetedReader hides the mock's WriteTarget, like a reader that can only
// write whatever card is presented next.
type untargetedReader struct {
	readers.Reader
}

func cardMemoryReader(id string, caps ...readers.Capability) *mocks.MockReader {
	r := mocks.NewMockReader()
	r.On("ReaderID").Return(id)
	r.On("Capabilities").Return(caps).Maybe()
	r.On("Metadata").Return(readers.DriverMetadata{ID: "mock"}).Maybe()
	r.On("Path").Return("").Maybe()
	return r
}

func TestCardMemoryLock(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	st, _ := state.NewState(pl, "test-boot-uuid")
	st.SetReader(cardMemoryReader("writer", readers.CapabilityWrite))
	st.SetReader(cardMemoryReader("readonly"))
	st.SetReader(untargetedReader{cardMemoryReader("untargeted", readers.CapabilityWrite)})
	svc := &ServiceContext{Platform: pl, State: st}

	card := func(readerID string) *tokens.Token {
		return &tokens.Token{Source: tokens.SourceReader, ReaderID: readerID, UID: "04aa11"}
	}

	require.NoError(t, cardMemoryLock(svc, card("writer"), false, false))

	unsafe := card("writer")
	unsafe.Unsafe = true
	api := card("writer")
	api.Source = tokens.SourceAPI
	noUID := card("writer")
	noUID.UID = ""

	locked := map[string]struct {
		token   *tokens.Token
		mapping bool
		hook    bool
	}{
		"hook":       {token: card("writer"), hook: true},
		"mapping":    {token: card("writer"), mapping: true},
		"api":        {token: api},
		"no uid":     {token: noUID},
		"unsafe":     {token: unsafe},
		"gone":       {token: card("missing")},
		"read-only":  {token: card("readonly")},
		"untargeted": {token: card("untargeted")},
	}
	for name, tc := range locked {
		err := cardMemoryLock(svc, tc.token, tc.mapping, tc.hook)
		assert.ErrorIs(t, err, cardmemory.ErrNotWritable, name)
	}
}

func TestHeldScanSoundPlaysOnce(t *testing.T) {
	t.Parallel()
	plays := 0
	h := &heldScanSound{play: func() { plays++ }}
	h.Play()
	h.Play()
	assert.Equal(t, 1, plays)

	cancelled := &heldScanSound{play: func() { plays++ }}
	cancelled.Cancel()
	cancelled.Play()
	assert.Equal(t, 1, plays)

	var none *heldScanSound
	none.Play()
	none.Cancel()
}

// A PN532 over UART needs about 11s to write and verify a full NTAG216, so a
// card memory write must be given longer than that before it is cut off.
func TestCardMemoryWriteAllowsASlowFullCard(t *testing.T) {
	t.Parallel()

	pl := mocks.NewMockPlatform()
	st, _ := state.NewState(pl, "test-boot-uuid")
	r := cardMemoryReader("pn532", readers.CapabilityWrite)
	r.On("Connected").Return(true)
	var left time.Duration
	r.On("WriteTarget", mock.Anything, mock.Anything, readers.WriteOptions{TargetUID: "04aa11"}).
		Run(func(args mock.Arguments) {
			ctx, ok := args.Get(0).(context.Context)
			require.True(t, ok)
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			left = time.Until(deadline)
		}).
		Return(&tokens.Token{UID: "04aa11"}, nil)
	st.SetReader(r)
	svc := &ServiceContext{Platform: pl, State: st}

	mem := cardmemory.New("**echo:x||$credits=2", nil, nil)
	require.NoError(t, mem.Set("credits", int64(1), false))
	text, err := writeCardMemory(context.Background(), svc, mem, "pn532", "04aa11")
	require.NoError(t, err)
	assert.Equal(t, "**echo:x||$credits=1", text)
	assert.Greater(t, left, 30*time.Second)
}

// Each run works from the text the card had when it was scanned, so only the
// newest run of a card may write it.
func TestCardRuns_OnlyNewestRunOfACardStaysCurrent(t *testing.T) {
	t.Parallel()
	var cards cardRuns
	first := cardmemory.New("", nil, nil)
	other := cardmemory.New("", nil, nil)
	second := cardmemory.New("", nil, nil)
	third := cardmemory.New("", nil, nil)

	scan := time.Now()
	releaseFirst := cards.claim("04aa", scan, first)
	cards.claim("04bb", scan, other)
	cards.claim("04aa", scan.Add(time.Millisecond), second)
	assert.True(t, first.Superseded())
	assert.False(t, second.Superseded())
	assert.False(t, other.Superseded(), "another card is not affected")

	// The older run ending does not forget the newer one.
	releaseFirst()
	cards.claim("04aa", scan.Add(2*time.Millisecond), third)
	assert.True(t, second.Superseded())
}

// Runs of two quick taps can start in either order, so the later scan wins
// even when its run claims the card first.
func TestCardRuns_LaterScanWinsWhicheverRunClaimsFirst(t *testing.T) {
	t.Parallel()
	var cards cardRuns
	earlier := cardmemory.New("", nil, nil)
	later := cardmemory.New("", nil, nil)
	scan := time.Now()

	releaseLater := cards.claim("04aa", scan.Add(time.Millisecond), later)
	cards.claim("04aa", scan, earlier)
	assert.True(t, earlier.Superseded())
	assert.False(t, later.Superseded())

	// It still loses once the later run has ended.
	releaseLater()
	late := cardmemory.New("", nil, nil)
	cards.claim("04aa", scan, late)
	assert.True(t, late.Superseded())
}

func TestWriteCardMemory_SupersededRunDoesNotWrite(t *testing.T) {
	t.Parallel()
	mem := cardmemory.New("**echo:hi||$credits=1", nil, nil)
	mem.Supersede()

	_, err := writeCardMemory(context.Background(), &ServiceContext{}, mem, "reader", "04aa")
	require.ErrorIs(t, err, cardmemory.ErrWrite)
}

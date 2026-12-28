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
	"errors"
	"fmt"
	"sync"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

// cardMemoryWriteTimeout bounds one write of card memory, from asking the
// reader for the card to the end of its verify. A PN532 over UART writes and
// verifies about 0.11s per page: 13s for a nearly full NTAG215 and about 25s
// for a full NTAG216. A card lifted before the write starts fails when this
// runs out.
const cardMemoryWriteTimeout = 40 * time.Second

// cardScanKept is how long a card's newest scan time is kept after its run
// ends, to turn away runs of earlier scans that reach claim late.
const cardScanKept = time.Minute

// cardMemoryLock returns why a run cannot change the memory of the card it
// was scanned from, or nil when it can. Memory belongs to the text stored on
// the card, so only a run of that exact text, read from a reader that can
// write it back, may change it.
func cardMemoryLock(
	svc *ServiceContext,
	token *tokens.Token,
	hasMapping bool,
	inHookContext bool,
) error {
	reason := ""
	switch {
	case inHookContext:
		reason = "a hook script"
	case hasMapping:
		reason = "the script comes from a mapping"
	case token.Source != tokens.SourceReader:
		reason = "the script was not scanned from a card"
	case token.ReaderID == "" || token.UID == "":
		reason = "the card has no reader or ID"
	case token.Unsafe:
		reason = "the script is untrusted"
	default:
		r, ok := svc.State.GetReader(token.ReaderID)
		if !ok {
			reason = "the reader is gone"
			break
		}
		if _, targeted := r.(readers.TargetWriter); !targeted ||
			!readers.HasCapability(r, readers.CapabilityWrite) {
			reason = "the reader cannot write cards"
		}
	}
	if reason == "" {
		return nil
	}
	return fmt.Errorf("%w: %s", cardmemory.ErrNotWritable, reason)
}

// cardRuns holds the newest run of each card, by UID. Each run works from the
// card's text as it was scanned, so only the newest one may write the card;
// otherwise two taps could both be paid for with the same credit.
type cardRuns struct {
	runs map[string]*cardmemory.Memory
	// scanned is when the newest claimed run of each card was scanned. It
	// outlives the run, so a run of an earlier scan that reaches claim after
	// the newer run ended still loses.
	scanned map[string]time.Time
	// texts is what card memory last wrote to each card.
	texts map[string]string
	mu    syncutil.Mutex
}

func (c *cardRuns) recordWrite(uid, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.texts == nil {
		c.texts = make(map[string]string)
	}
	c.texts[uid] = text
}

// wrote reports whether text is what card memory last wrote to the card.
func (c *cardRuns) wrote(uid, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	last, ok := c.texts[uid]
	return ok && last == text
}

// claim makes mem the card's newest run, superseding the one before it,
// unless a run of a later scan of the card already claimed it, in which case
// mem is superseded instead. Runs can reach claim out of scan order, so the
// scan time decides, not the order of the calls. The returned function forgets
// mem once its run has ended.
func (c *cardRuns) claim(uid string, scanned time.Time, mem *cardmemory.Memory) (release func()) {
	if scanned.IsZero() {
		scanned = time.Now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if latest, ok := c.scanned[uid]; ok && scanned.Before(latest) {
		mem.Supersede()
		return func() {}
	}
	if previous := c.runs[uid]; previous != nil {
		previous.Supersede()
	}
	if c.runs == nil {
		c.runs = make(map[string]*cardmemory.Memory)
		c.scanned = make(map[string]time.Time)
	}
	c.runs[uid] = mem
	c.scanned[uid] = scanned
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.runs[uid] == mem {
			delete(c.runs, uid)
		}
		for id, at := range c.scanned {
			if c.runs[id] == nil && time.Since(at) > cardScanKept {
				delete(c.scanned, id)
			}
		}
	}
}

// writeCardMemory writes the run's pending memory back to the card on the
// reader it was scanned from, and returns the text now on the card. The
// written token is recorded so the reader's next sight of the card is not
// taken for a new scan.
func writeCardMemory(
	runCtx context.Context,
	svc *ServiceContext,
	mem *cardmemory.Memory,
	readerID string,
	uid string,
) (string, error) {
	if mem.Superseded() {
		return "", fmt.Errorf("%w: the card was scanned again", cardmemory.ErrWrite)
	}
	text, err := mem.Text()
	if err != nil {
		return "", fmt.Errorf("%w: %w", cardmemory.ErrWrite, err)
	}
	if _, err := writeCardText(runCtx, svc, readerID, uid, text); err != nil {
		return "", err
	}
	mem.Written(text)
	log.Info().Str("readerID", readerID).Msg("card memory written")
	return text, nil
}

// writeCardText writes text to the card uid on the reader readerID and
// returns the token now on it. The written token is recorded so the reader's
// next sight of the card is not taken for a new scan.
func writeCardText(
	runCtx context.Context,
	svc *ServiceContext,
	readerID string,
	uid string,
	text string,
) (*tokens.Token, error) {
	r, err := readers.SelectWriterStrict(svc.State.ListReaders(), readerID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", cardmemory.ErrWrite, err)
	}
	w, ok := r.(readers.TargetWriter)
	if !ok {
		return nil, fmt.Errorf("%w: reader cannot write a chosen card", cardmemory.ErrWrite)
	}

	ctx, cancel := context.WithTimeout(runCtx, cardMemoryWriteTimeout)
	defer cancel()
	svc.State.SetReaderWriteActive(true, readerID)
	defer svc.State.SetReaderWriteActive(false, readerID)

	written, err := w.WriteTarget(ctx, text, readers.WriteOptions{TargetUID: uid})
	if err != nil {
		if errors.Is(err, nfctag.ErrTooLarge) {
			return nil, fmt.Errorf("%w: %w", cardmemory.ErrTooLarge, err)
		}
		return nil, fmt.Errorf("%w: %w", cardmemory.ErrWrite, err)
	}
	if written != nil {
		written.ReaderID = readerID
		svc.cards.recordWrite(written.UID, written.Text)
		svc.State.SetWroteToken(written)
	}
	return written, nil
}

// supersede stops the run of a card still going from writing the memory it
// read, after something else has written the card.
func (c *cardRuns) supersede(uid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if run := c.runs[uid]; run != nil {
		run.Supersede()
	}
}

// scriptUsesCardMemory reports whether any command of a script changes the
// card's memory.
func scriptUsesCardMemory(script *gozapscript.Script) bool {
	for i := range script.Cmds {
		if zapscript.UsesCardMemory(&script.Cmds[i]) {
			return true
		}
	}
	return false
}

// heldScanSound is a scan's success sound kept back until the scan has paid
// for what it does: the first write of card memory, or the end of a run that
// never wrote. Whichever comes first decides; a failed run cancels it.
type heldScanSound struct {
	play func()
	once sync.Once
}

// newHeldScanSound holds play back. A script can start a game before it writes
// the card, so whether the sound may be heard is decided when it is released.
func newHeldScanSound(svc *ServiceContext, play func()) *heldScanSound {
	return &heldScanSound{play: func() {
		if !gameHasSound(svc) {
			play()
		}
	}}
}

// Play plays the sound unless it has already played or been cancelled.
func (h *heldScanSound) Play() {
	if h == nil {
		return
	}
	h.once.Do(h.play)
}

// Cancel stops the sound from ever playing.
func (h *heldScanSound) Cancel() {
	if h == nil {
		return
	}
	h.once.Do(func() {})
}

type heldScanSoundKey struct{}

func withHeldScanSound(ctx context.Context, h *heldScanSound) context.Context {
	if h == nil {
		return ctx
	}
	return context.WithValue(ctx, heldScanSoundKey{}, h)
}

func heldScanSoundFrom(ctx context.Context) *heldScanSound {
	if h, ok := ctx.Value(heldScanSoundKey{}).(*heldScanSound); ok {
		return h
	}
	return nil
}

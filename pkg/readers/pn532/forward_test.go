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

package pn532

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	pn532 "github.com/ZaparooProject/go-pn532"
	"github.com/ZaparooProject/go-pn532/tagops"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag/tagsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanForwarder_KeepsOrderWithoutBlocking(t *testing.T) {
	t.Parallel()
	out := make(chan readers.Scan)
	f := newScanForwarder(out)
	t.Cleanup(f.close)

	// Nobody is reading out, so a blocking send would hang here.
	for _, id := range []string{"a", "b", "c"} {
		f.send(readers.Scan{ReaderID: id})
	}

	for _, want := range []string{"a", "b", "c"} {
		select {
		case scan := <-out:
			assert.Equal(t, want, scan.ReaderID)
		case <-time.After(2 * time.Second):
			t.Fatalf("scan %s was not forwarded", want)
		}
	}
}

func TestScanForwarder_CloseDropsPendingScans(t *testing.T) {
	t.Parallel()
	out := make(chan readers.Scan)
	f := newScanForwarder(out)
	f.send(readers.Scan{ReaderID: "a"})
	f.send(readers.Scan{ReaderID: "b"})

	done := make(chan struct{})
	go func() {
		f.close()
		f.close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close waited for the service to take a scan")
	}

	f.send(readers.Scan{ReaderID: "late"})
	select {
	case scan := <-out:
		t.Fatalf("scan forwarded after close: %+v", scan)
	case <-time.After(50 * time.Millisecond):
	}
}

// The service writes to a card from the goroutine that takes scans, and a
// go-pn532 write waits for the polling cycle, callbacks included. A callback
// must return while nobody is taking scans, or the two wait on each other.
func TestOpen_CallbacksDoNotWaitForTheService(t *testing.T) {
	t.Parallel()
	reader := NewReader(&config.Instance{})
	scanQueue := make(chan readers.Scan)
	session := &mockPollingSession{}
	openWithMocks(t, reader, "/dev/test-callback-no-block", &mockPN532Device{}, session, scanQueue)
	t.Cleanup(func() { assert.NoError(t, reader.Close()) })

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		tag := &pn532.DetectedTag{UID: "01", Type: pn532.TagTypeFeliCa}
		assert.NoError(t, session.onCardDetected(context.Background(), tag))
		session.onCardRemoved()
		assert.NoError(t, session.onCardChanged(context.Background(), tag))
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("a callback blocked on the scan queue")
	}

	for range 3 {
		select {
		case <-scanQueue:
		case <-time.After(2 * time.Second):
			t.Fatal("scan was not forwarded")
		}
	}
}

// A card flicked across the reader can leave partway through the read. It is
// read again instead of being reported by its UID alone, and a card that
// keeps failing the same way is reported after maxTagReadAttempts.
func TestProcessNewTag_RetriesFailedRead(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}, ndefErr: errors.New("tag left the field")}
	reader := &Reader{tagOps: ops}
	var sent []readers.Scan
	send := func(scan readers.Scan) { sent = append(sent, scan) }
	tag := ntagDetected(sim)

	for range maxTagReadAttempts - 1 {
		require.Error(t, reader.processNewTag(context.Background(), tag, send))
	}
	assert.Empty(t, sent, "a failed read gives no token while it can be read again")

	require.NoError(t, reader.processNewTag(context.Background(), tag, send))
	require.Len(t, sent, 1)
	require.NotNil(t, sent[0].Token, "a tag that keeps failing is still reported")
	assert.Equal(t, tag.UID, sent[0].Token.UID)

	// The count starts again for the next scan.
	require.Error(t, reader.processNewTag(context.Background(), tag, send))
}

func TestProcessNewTag_ReadAfterFailureSendsText(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	sim.SetUser(textTLV("**echo:hi"))
	ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}, ndefErr: errors.New("tag left the field")}
	reader := &Reader{tagOps: ops}
	var sent []readers.Scan
	send := func(scan readers.Scan) { sent = append(sent, scan) }
	tag := ntagDetected(sim)

	require.Error(t, reader.processNewTag(context.Background(), tag, send))
	ops.ndefErr = nil
	ops.msg = textMessage("**echo:hi")
	require.NoError(t, reader.processNewTag(context.Background(), tag, send))

	require.Len(t, sent, 1)
	require.NotNil(t, sent[0].Token)
	assert.Equal(t, "**echo:hi", sent[0].Token.Text)
	assert.Empty(t, reader.readFailUID, "a good read resets the failure count")
}

// A card at the edge of the reader's range is still detected but does not
// answer reads. It is never reported by its UID alone.
func TestProcessNewTag_NotAnsweringTagIsNeverReported(t *testing.T) {
	t.Parallel()
	for name, readErr := range map[string]error{
		"RF timeout":        fmt.Errorf("read: %w", pn532.NewPN532Error(0x01, "InDataExchange", "")),
		"deadline":          fmt.Errorf("read: %w", context.DeadlineExceeded),
		"transport timeout": fmt.Errorf("read: %w", pn532.ErrTransportTimeout),
		"no ACK":            fmt.Errorf("read: %w", pn532.ErrNoACK),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sim := tagsim.NewType2(tagsim.PagesNTAG215)
			reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, ndefErr: readErr}}
			send := func(readers.Scan) { assert.Fail(t, "no scan is expected") }

			for range maxTagReadAttempts * 3 {
				require.Error(t, reader.processNewTag(context.Background(), ntagDetected(sim), send))
			}
		})
	}
}

// A tag that does not answer while go-pn532 initializes it is reported as
// unsupported with the read error underneath, which still counts as not
// answering.
func TestProcessNewTag_TagNotAnsweringInitIsNeverReported(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	initErr := fmt.Errorf("%w: %w", tagops.ErrUnsupportedTag, pn532.ErrTransportTimeout)
	reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, initErr: initErr}}
	send := func(readers.Scan) { assert.Fail(t, "no scan is expected") }

	for range maxTagReadAttempts * 3 {
		require.Error(t, reader.processNewTag(context.Background(), ntagDetected(sim), send))
	}
}

// Only the same error in a row counts towards reporting a tag by UID, so the
// mixed errors of a badly placed card do not.
func TestProcessNewTag_DifferentErrorStartsTheCountAgain(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}}
	reader := &Reader{tagOps: ops}
	var sent []readers.Scan
	send := func(scan readers.Scan) { sent = append(sent, scan) }
	fail := func(readErr error) error {
		ops.ndefErr = readErr
		return reader.processNewTag(context.Background(), ntagDetected(sim), send)
	}
	locked := errors.New("page is locked")

	for _, other := range []error{errors.New("garbled"), context.DeadlineExceeded} {
		for range maxTagReadAttempts - 1 {
			require.Error(t, fail(locked))
		}
		require.Error(t, fail(other))
	}
	assert.Empty(t, sent)

	for range maxTagReadAttempts - 1 {
		require.Error(t, fail(locked))
	}
	require.NoError(t, fail(locked))
	require.Len(t, sent, 1)
}

// go-pn532 reports no removal for a card whose read failed, so a failed read
// of a new card removes the card the service last saw.
func TestProcessNewTag_FailedReadRemovesPreviousCard(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}, msg: textMessage("first")}
	reader := &Reader{tagOps: ops}
	var sent []readers.Scan
	send := func(scan readers.Scan) { sent = append(sent, scan) }

	require.NoError(t, reader.processNewTag(context.Background(), ntagDetected(sim), send))
	require.Len(t, sent, 1)
	require.NotNil(t, sent[0].Token)

	ops.ndefErr = errors.New("tag left the field")
	other := &pn532.DetectedTag{UID: "0499", UIDBytes: []byte{0x04, 0x99}, Type: pn532.TagTypeNTAG}
	require.Error(t, reader.processNewTag(context.Background(), other, send))
	require.Len(t, sent, 2)
	assert.Nil(t, sent[1].Token, "the previous card is reported removed")
	assert.Nil(t, reader.lastToken)

	require.Error(t, reader.processNewTag(context.Background(), other, send))
	assert.Len(t, sent, 2, "the removal is sent once")
}

// A blank tag is not a failed read and is reported at once.
func TestProcessNewTag_BlankTagIsReportedAtOnce(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, msg: &pn532.NDEFMessage{}}}
	var sent []readers.Scan

	require.NoError(t, reader.processNewTag(context.Background(), ntagDetected(sim), func(scan readers.Scan) {
		sent = append(sent, scan)
	}))
	require.Len(t, sent, 1)
	assert.NotNil(t, sent[0].Token)
}

func TestScanForwarder_SendWaitReturnsOnceTaken(t *testing.T) {
	t.Parallel()
	out := make(chan readers.Scan)
	f := newScanForwarder(out)
	t.Cleanup(f.close)
	f.send(readers.Scan{ReaderID: "token"})

	returned := make(chan struct{})
	go func() {
		f.sendWait(context.Background(), readers.Scan{ReaderID: "error"})
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("sendWait returned before the service took the scan")
	case <-time.After(50 * time.Millisecond):
	}

	assert.Equal(t, "token", (<-out).ReaderID, "scans queued earlier go first")
	assert.Equal(t, "error", (<-out).ReaderID)
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("sendWait did not return after the scan was taken")
	}
}

func TestScanForwarder_SendWaitStopsWithContext(t *testing.T) {
	t.Parallel()
	f := newScanForwarder(make(chan readers.Scan))
	t.Cleanup(f.close)
	ctx, cancel := context.WithCancel(context.Background())

	returned := make(chan struct{})
	go func() {
		f.sendWait(ctx, readers.Scan{ReaderID: "error"})
		close(returned)
	}()
	cancel()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("sendWait ignored its context")
	}
}

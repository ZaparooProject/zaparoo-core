/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

// Package playheartbeat records the running play session's elapsed time in a
// small fixed-size file, so a session cut off by a power loss can be closed
// with its real play time at the next boot.
//
// It replaces a database commit every minute. The file never changes size and
// each update overwrites one 512-byte slot in place, so an update is a single
// small block write. Updates alternate between two checksummed slots: a write
// torn by a power cut leaves the other slot intact.
package playheartbeat

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/spf13/afero"
)

// FileName is the heartbeat file's name inside the data directory.
const FileName = "playtime.hb"

const (
	slotSize   = 512
	slotCount  = 2
	fileSize   = slotSize * slotCount
	version    = 1
	maxIDBytes = 64

	offMagic    = 0
	offVersion  = 4
	offSeq      = 8
	offDBID     = 16
	offPlayTime = 24
	offIDLen    = 28
	offID       = 30
	offCRC      = offID + maxIDBytes
	recordSize  = offCRC + 4
)

var magic = [4]byte{'Z', 'P', 'H', 'B'}

// ErrIDTooLong is returned when a session ID does not fit in a slot.
var ErrIDTooLong = errors.New("play heartbeat: session ID too long")

// Record is one heartbeat: how long the session with this history row has
// been playing.
type Record struct {
	// SessionID is the history row's unique ID. Row DBIDs can be reused
	// after deletion, so recovery matches on both.
	SessionID string
	DBID      int64
	PlayTime  int
}

func encode(seq uint64, r Record) ([]byte, error) {
	if len(r.SessionID) > maxIDBytes {
		return nil, ErrIDTooLong
	}
	playTime := r.PlayTime
	if playTime < 0 {
		playTime = 0
	}
	buf := make([]byte, slotSize)
	copy(buf[offMagic:], magic[:])
	binary.LittleEndian.PutUint16(buf[offVersion:], version)
	binary.LittleEndian.PutUint64(buf[offSeq:], seq)
	binary.LittleEndian.PutUint64(buf[offDBID:], uint64(r.DBID)) //nolint:gosec // bit pattern round-trips
	// Capped to what an int holds on 32-bit ARM (the MiSTer), about 68 years.
	capped := uint32(min(playTime, math.MaxInt32)) //nolint:gosec // capped to the int32 range
	binary.LittleEndian.PutUint32(buf[offPlayTime:], capped)
	binary.LittleEndian.PutUint16(buf[offIDLen:], uint16(len(r.SessionID))) //nolint:gosec // bounded above
	copy(buf[offID:], r.SessionID)
	binary.LittleEndian.PutUint32(buf[offCRC:], crc32.ChecksumIEEE(buf[:offCRC]))
	return buf, nil
}

func decode(slot []byte) (seq uint64, r Record, ok bool) {
	if len(slot) < recordSize || !bytes.Equal(slot[offMagic:offMagic+4], magic[:]) {
		return 0, Record{}, false
	}
	if binary.LittleEndian.Uint16(slot[offVersion:]) != version {
		return 0, Record{}, false
	}
	if crc32.ChecksumIEEE(slot[:offCRC]) != binary.LittleEndian.Uint32(slot[offCRC:]) {
		return 0, Record{}, false
	}
	idLen := int(binary.LittleEndian.Uint16(slot[offIDLen:]))
	if idLen > maxIDBytes {
		return 0, Record{}, false
	}
	seq = binary.LittleEndian.Uint64(slot[offSeq:])
	r = Record{
		DBID:      int64(binary.LittleEndian.Uint64(slot[offDBID:])), //nolint:gosec // bit pattern round-trips
		PlayTime:  int(min(binary.LittleEndian.Uint32(slot[offPlayTime:]), math.MaxInt32)),
		SessionID: string(slot[offID : offID+idLen]),
	}
	return seq, r, true
}

// stored is a decoded slot and where it sits in the file.
type stored struct {
	rec  Record
	seq  uint64
	slot int
}

// latest returns the newest valid slot in data.
func latest(data []byte) (stored, bool) {
	var best stored
	found := false
	for i := range slotCount {
		start := i * slotSize
		if start+slotSize > len(data) {
			break
		}
		seq, rec, valid := decode(data[start : start+slotSize])
		if !valid || (found && seq <= best.seq) {
			continue
		}
		best, found = stored{rec: rec, seq: seq, slot: i}, true
	}
	return best, found
}

// Read returns the newest intact heartbeat in the file at path. A missing,
// empty or wholly corrupt file reports ok false with no error.
func Read(fs afero.Fs, path string) (Record, bool, error) {
	data, err := afero.ReadFile(fs, path)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("reading play heartbeat: %w", err)
	}
	newest, ok := latest(data)
	return newest.rec, ok, nil
}

// Writer overwrites the heartbeat file in place. It opens the file on first
// use and keeps it open; after a failed write it reopens on the next one.
type Writer struct {
	fs   afero.Fs
	file afero.File
	path string
	seq  uint64
	next int
	mu   syncutil.Mutex
}

// NewWriter returns a Writer for the heartbeat file at path. Nothing is
// opened or created until the first Write.
func NewWriter(fs afero.Fs, path string) *Writer {
	return &Writer{fs: fs, path: path}
}

// Write records r in the slot not holding the newest heartbeat and syncs it.
func (w *Writer) Write(r Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		if err := w.openLocked(); err != nil {
			return err
		}
	}
	buf, err := encode(w.seq+1, r)
	if err != nil {
		return err
	}
	if _, err := w.file.WriteAt(buf, int64(w.next*slotSize)); err != nil {
		w.closeLocked()
		return fmt.Errorf("writing play heartbeat: %w", err)
	}
	if err := w.file.Sync(); err != nil {
		w.closeLocked()
		return fmt.Errorf("syncing play heartbeat: %w", err)
	}
	w.seq++
	w.next = (w.next + 1) % slotCount
	return nil
}

// openLocked opens the file, sizes it once to its fixed length, and picks
// up the sequence from what is already there.
func (w *Writer) openLocked() error {
	f, err := w.fs.OpenFile(w.path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("opening play heartbeat: %w", err)
	}
	data := make([]byte, fileSize)
	n, readErr := f.ReadAt(data, 0)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		_ = f.Close()
		return fmt.Errorf("reading play heartbeat: %w", readErr)
	}
	if n < fileSize {
		// The file's only size change: later writes stay inside it.
		if _, err := f.WriteAt(make([]byte, fileSize-n), int64(n)); err != nil {
			_ = f.Close()
			return fmt.Errorf("sizing play heartbeat: %w", err)
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return fmt.Errorf("syncing play heartbeat: %w", err)
		}
	}
	w.file = f
	w.seq, w.next = 0, 0
	if newest, ok := latest(data[:n]); ok {
		w.seq = newest.seq
		w.next = (newest.slot + 1) % slotCount
	}
	return nil
}

func (w *Writer) closeLocked() {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
}

// Close closes the file if it is open. A later Write reopens it.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	if err != nil {
		return fmt.Errorf("closing play heartbeat: %w", err)
	}
	return nil
}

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

package playheartbeat

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPath = "/data/" + FileName

func readFile(t *testing.T, fs afero.Fs) []byte {
	t.Helper()
	data, err := afero.ReadFile(fs, testPath)
	require.NoError(t, err)
	return data
}

func TestReadMissingFile(t *testing.T) {
	t.Parallel()
	_, ok, err := Read(afero.NewMemMapFs(), testPath)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestWriteReadRoundTrip(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	want := Record{SessionID: "0b6f6c1e-6c39-4c39-9d65-8f3c0c9d1a2b", DBID: 42, PlayTime: 1800}
	require.NoError(t, w.Write(want))
	require.NoError(t, w.Close())

	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, want, got)
}

func TestWriteKeepsFixedSizeAndAlternatesSlots(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)

	require.NoError(t, w.Write(Record{SessionID: "a", DBID: 1, PlayTime: 60}))
	first := readFile(t, fs)
	require.Len(t, first, fileSize)
	assert.Equal(t, make([]byte, slotSize), first[slotSize:], "second slot untouched by first write")

	require.NoError(t, w.Write(Record{SessionID: "a", DBID: 1, PlayTime: 120}))
	second := readFile(t, fs)
	require.Len(t, second, fileSize)
	assert.Equal(t, first[:slotSize], second[:slotSize], "first slot untouched by second write")

	require.NoError(t, w.Write(Record{SessionID: "a", DBID: 1, PlayTime: 180}))
	third := readFile(t, fs)
	require.Len(t, third, fileSize)
	assert.Equal(t, second[slotSize:], third[slotSize:], "third write goes back to the first slot")

	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 180, got.PlayTime)
}

func TestReadFallsBackWhenNewestSlotIsTorn(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 7, PlayTime: 60}))
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 7, PlayTime: 120}))
	require.NoError(t, w.Close())

	// Tear the newest record (slot 1) as a power cut mid-write would.
	data := readFile(t, fs)
	data[slotSize+offPlayTime] ^= 0xFF
	require.NoError(t, afero.WriteFile(fs, testPath, data, 0o600))

	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 60, got.PlayTime)
}

func TestReadRejectsCorruptFile(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, testPath, []byte(strings.Repeat("x", fileSize)), 0o600))

	_, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestReadRejectsBadMagic(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: 60}))
	require.NoError(t, w.Close())

	data := readFile(t, fs)
	data[offMagic] = 'X'
	require.NoError(t, afero.WriteFile(fs, testPath, data, 0o600))

	_, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestNewWriterContinuesExistingSequence(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	require.NoError(t, w.Write(Record{SessionID: "old", DBID: 1, PlayTime: 600}))
	require.NoError(t, w.Close())

	// A new process must not overwrite the newest slot first, and its
	// records must outrank the ones already in the file.
	w2 := NewWriter(fs, testPath)
	require.NoError(t, w2.Write(Record{SessionID: "new", DBID: 2, PlayTime: 60}))
	require.NoError(t, w2.Close())

	data := readFile(t, fs)
	_, oldRec, ok := decode(data[:slotSize])
	require.True(t, ok)
	assert.Equal(t, "old", oldRec.SessionID)

	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "new", got.SessionID)
}

func TestWriteRejectsLongSessionID(t *testing.T) {
	t.Parallel()
	w := NewWriter(afero.NewMemMapFs(), testPath)
	err := w.Write(Record{SessionID: strings.Repeat("a", maxIDBytes+1)})
	require.ErrorIs(t, err, ErrIDTooLong)
}

func TestWriteReopensAfterClose(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: 60}))
	require.NoError(t, w.Close())
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: 120}))
	require.NoError(t, w.Close())

	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 120, got.PlayTime)
	assert.Len(t, readFile(t, fs), fileSize)
}

func TestWriteClampsPlayTime(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	w := NewWriter(fs, testPath)
	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: -5}))
	got, ok, err := Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 0, got.PlayTime)

	require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: math.MaxInt32}))
	got, ok, err = Read(fs, testPath)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, math.MaxInt32, got.PlayTime)

	// Above the int32 range only exists where int is 64 bits; the MiSTer's
	// 32-bit int cannot hold it.
	if strconv.IntSize == 64 {
		over := int64(math.MaxInt32) + 5
		require.NoError(t, w.Write(Record{SessionID: "s", DBID: 1, PlayTime: int(over)}))
		got, ok, err = Read(fs, testPath)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, math.MaxInt32, got.PlayTime)
	}
}

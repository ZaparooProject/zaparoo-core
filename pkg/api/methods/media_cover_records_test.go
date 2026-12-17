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

package methods

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Records queued together are written as one batch, one per media, and a
// later record without a colour keeps the colour of an earlier one for the
// same image, as the database upsert does.
func TestCoverThumbRecorder_BatchesAndMerges(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	r := &coverThumbRecorder{gather: func() { <-release }}
	// settle lets the writer collect its batch, then keeps releasing it until
	// it finds nothing more and stops.
	settle := func() {
		r.mu.Lock()
		done := r.done
		r.mu.Unlock()
		for {
			select {
			case release <- struct{}{}:
			case <-done:
				return
			}
		}
	}
	db := testhelpers.NewMockMediaDBI()
	var written [][]database.MediaCoverThumbRecord
	db.On("PutMediaCoverThumbs", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		recs, ok := args.Get(1).([]database.MediaCoverThumbRecord)
		require.True(t, ok)
		written = append(written, recs)
	}).Return(nil)

	red, blue := uint32(0xff0000), uint32(0x0000ff)
	r.add(db, database.MediaCoverThumbRecord{MediaDBID: 1, TypeTag: "box", SourceKey: "a", Color: &red})
	r.add(db, database.MediaCoverThumbRecord{MediaDBID: 1, TypeTag: "box", SourceKey: "a"})
	r.add(db, database.MediaCoverThumbRecord{MediaDBID: 2, TypeTag: "box", SourceKey: "b", Color: &blue})
	r.add(db, database.MediaCoverThumbRecord{MediaDBID: 2, TypeTag: "shot", SourceKey: "c"})
	settle()

	require.Len(t, written, 1, "one batch")
	byID := map[int64]database.MediaCoverThumbRecord{}
	for _, rec := range written[0] {
		byID[rec.MediaDBID] = rec
	}
	require.Len(t, byID, 2)
	require.NotNil(t, byID[1].Color)
	assert.Equal(t, red, *byID[1].Color, "the same image keeps its colour")
	assert.Nil(t, byID[2].Color, "a different image does not inherit one")
	assert.Equal(t, "shot", byID[2].TypeTag)

	// The writer stops when idle and starts again for the next record.
	r.add(db, database.MediaCoverThumbRecord{MediaDBID: 3, TypeTag: "box"})
	settle()
	require.Len(t, written, 2)
	assert.Equal(t, int64(3), written[1][0].MediaDBID)
}

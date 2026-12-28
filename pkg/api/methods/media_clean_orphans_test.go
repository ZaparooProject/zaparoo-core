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
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// recordingDeckTags counts the deck tag work queued through it.
type recordingDeckTags struct {
	decks atomic.Int64
	all   atomic.Int32
}

func (r *recordingDeckTags) QueueDeckTags(deckIDs ...string) { r.decks.Add(int64(len(deckIDs))) }

func (r *recordingDeckTags) QueueAllDeckTags() { r.all.Add(1) }

func TestHandleMediaCleanOrphans_Success(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(5), nil)

	deckTags := &recordingDeckTags{}
	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB, DeckTags: deckTags},
	}

	result, err := HandleMediaCleanOrphans(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaCleanOrphansResponse)
	require.True(t, ok)
	assert.Equal(t, int64(5), resp.Deleted)
	assert.Equal(t, int32(1), deckTags.all.Load(), "deck items linked to removed files are re-resolved")
	assert.Zero(t, deckTags.decks.Load())
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaCleanOrphans_NoneDeleted(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(0), nil)

	deckTags := &recordingDeckTags{}
	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB, DeckTags: deckTags},
	}

	result, err := HandleMediaCleanOrphans(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaCleanOrphansResponse)
	require.True(t, ok)
	assert.Equal(t, int64(0), resp.Deleted)
	assert.Zero(t, deckTags.all.Load(), "nothing removed, nothing to re-tag")
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaCleanOrphans_IndexingInProgress(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(0), mediadb.ErrIndexingInProgress)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := HandleMediaCleanOrphans(env)
	require.Error(t, err)

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr, "expected ClientError for indexing-in-progress guard")
	assert.Equal(t, models.ErrorCategoryBusy, clientErr.Category)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaCleanOrphans_OptimizationInProgress(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(0), mediadb.ErrOptimizationInProgress)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := HandleMediaCleanOrphans(env)
	require.Error(t, err)

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr, "expected ClientError for optimization-in-progress guard")
	assert.Equal(t, models.ErrorCategoryBusy, clientErr.Category)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaCleanOrphans_TransactionActive(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(0), mediadb.ErrTransactionActive)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := HandleMediaCleanOrphans(env)
	require.Error(t, err)

	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr, "expected ClientError for transaction-active guard")
	assert.Equal(t, models.ErrorCategoryBusy, clientErr.Category)
	mockMediaDB.AssertExpectations(t)
}

func TestHandleMediaCleanOrphans_UnexpectedError(t *testing.T) {
	t.Parallel()

	mockMediaDB := testhelpers.NewMockMediaDBI()
	mockMediaDB.On("CleanMediaOrphans", mock.Anything).Return(int64(0), errors.New("disk full"))

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
	}

	_, err := HandleMediaCleanOrphans(env)
	require.Error(t, err)

	var clientErr *models.ClientError
	assert.NotErrorAs(t, err, &clientErr, "unexpected errors should not be ClientError")
	mockMediaDB.AssertExpectations(t)
}

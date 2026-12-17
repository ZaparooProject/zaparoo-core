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

package events

import (
	"context"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingRenderer struct {
	updates []models.UIEvent
	mu      syncutil.Mutex
}

func (*recordingRenderer) PresentUI(context.Context, *models.UIEvent) (func() error, error) {
	return func() error { return nil }, nil
}

func (r *recordingRenderer) UpdateUI(_ context.Context, event *models.UIEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, *event)
	return nil
}

func (r *recordingRenderer) last() (event models.UIEvent, count int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.updates) == 0 {
		return models.UIEvent{}, 0
	}
	return r.updates[len(r.updates)-1], len(r.updates)
}

func TestProgressPublishesUIUpdatedWithoutRevision(t *testing.T) {
	t.Parallel()

	renderer := &recordingRenderer{}
	service, states := newTestService(clockwork.NewFakeClock(), renderer)
	var updates []models.UIEvent
	service.SetUpdatePublisher(func(event *models.UIEvent) {
		updates = append(updates, *event)
	})

	handle, err := service.Open(t.Context(), &Request{
		Kind:       models.UIEventKindLoader,
		Message:    "Downloading Game...",
		MessageKey: models.UIKeyDownloadingMessage,
		Params:     map[string]string{"name": "Game"},
	})
	require.NoError(t, err)
	opened := receiveState(t, states)

	require.NoError(t, handle.Progress(&ProgressUpdate{
		Progress:   models.UIProgress{Stage: models.UIProgressStageDownload, BytesDone: 45, BytesTotal: 100},
		Message:    "Downloading Game... 45% (0.0 / 0.0 MB)",
		MessageKey: models.UIKeyDownloadProgressMessage,
		Params:     map[string]string{"name": "Game", "percent": "45", "done": "0.0", "total": "0.0"},
	}))

	require.Len(t, updates, 1)
	got := updates[0]
	assert.Equal(t, handle.ID, got.ID)
	require.NotNil(t, got.Progress)
	assert.Equal(t, models.UIProgressStageDownload, got.Progress.Stage)
	assert.Equal(t, int64(45), got.Progress.BytesDone)
	assert.Equal(t, int64(100), got.Progress.BytesTotal)
	require.NotNil(t, got.Progress.Percent)
	assert.Equal(t, 45, *got.Progress.Percent)
	assert.Equal(t, models.UIKeyDownloadProgressMessage, got.MessageKey)

	select {
	case state := <-states:
		t.Fatalf("progress published ui.changed: %+v", state)
	default:
	}
	snapshot := service.State()
	assert.Equal(t, opened.Revision, snapshot.Revision, "progress is not a state transition")
	require.Len(t, snapshot.Events, 1)
	require.NotNil(t, snapshot.Events[0].Progress)
	assert.Equal(t, int64(45), snapshot.Events[0].Progress.BytesDone)

	rendered, n := renderer.last()
	assert.Equal(t, 1, n)
	assert.Equal(t, "Downloading Game... 45% (0.0 / 0.0 MB)", rendered.Message)
}

func TestProgressUnknownTotalHasNoPercent(t *testing.T) {
	t.Parallel()

	service, _ := newTestService(clockwork.NewFakeClock(), nil)
	var got models.UIEvent
	service.SetUpdatePublisher(func(event *models.UIEvent) { got = *event })
	handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader, Message: "Downloading"})
	require.NoError(t, err)

	require.NoError(t, handle.Progress(&ProgressUpdate{
		Progress: models.UIProgress{Stage: models.UIProgressStageDownload, BytesDone: 10},
	}))
	require.NotNil(t, got.Progress)
	assert.Nil(t, got.Progress.Percent)
	assert.Equal(t, "Downloading", got.Message, "an update without text keeps the event's text")
}

func TestProgressPercentIgnoresCallerAndCaps(t *testing.T) {
	t.Parallel()

	service, _ := newTestService(clockwork.NewFakeClock(), nil)
	handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader})
	require.NoError(t, err)
	bogus := 900
	require.NoError(t, handle.Progress(&ProgressUpdate{
		Progress: models.UIProgress{Stage: "download", BytesDone: 150, BytesTotal: 100, Percent: &bogus},
	}))
	progress := service.State().Events[0].Progress
	require.NotNil(t, progress)
	require.NotNil(t, progress.Percent)
	assert.Equal(t, 100, *progress.Percent)
}

func TestProgressPercentExactForHugeCounts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		done, total int64
		want        int
	}{
		{done: 45, total: 100, want: 45},
		{done: 1 << 60, total: 1 << 60, want: 100},
		{done: 1<<60 - 1, total: 1 << 60, want: 99},
		{done: 1 << 59, total: 1 << 60, want: 50},
	} {
		service, _ := newTestService(clockwork.NewFakeClock(), nil)
		handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader})
		require.NoError(t, err)
		require.NoError(t, handle.Progress(&ProgressUpdate{
			Progress: models.UIProgress{Stage: "download", BytesDone: tc.done, BytesTotal: tc.total},
		}))
		progress := service.State().Events[0].Progress
		require.NotNil(t, progress)
		require.NotNil(t, progress.Percent)
		assert.Equal(t, tc.want, *progress.Percent, "%d of %d", tc.done, tc.total)
	}
}

func TestProgressStaleHandle(t *testing.T) {
	t.Parallel()

	service, _ := newTestService(clockwork.NewFakeClock(), nil)
	first, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader})
	require.NoError(t, err)
	_, err = service.Open(t.Context(), &Request{Kind: models.UIEventKindNotice})
	require.NoError(t, err)

	err = first.Progress(&ProgressUpdate{Progress: models.UIProgress{Stage: "download"}})
	require.ErrorIs(t, err, ErrEventNotActive)

	var nilHandle *Handle
	require.ErrorIs(t, nilHandle.Progress(&ProgressUpdate{}), ErrEventNotActive)
}

func TestProgressValidation(t *testing.T) {
	t.Parallel()

	service, _ := newTestService(clockwork.NewFakeClock(), nil)
	handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader})
	require.NoError(t, err)

	for name, update := range map[string]*ProgressUpdate{
		"nil":            nil,
		"no stage":       {},
		"long stage":     {Progress: models.UIProgress{Stage: strings.Repeat("s", MaxProgressStageBytes+1)}},
		"negative done":  {Progress: models.UIProgress{Stage: "download", BytesDone: -1}},
		"negative total": {Progress: models.UIProgress{Stage: "download", BytesTotal: -1}},
		"long message": {
			Progress: models.UIProgress{Stage: "download"},
			Message:  strings.Repeat("m", MaxMessageBytes+1),
		},
	} {
		require.ErrorIs(t, service.Progress(handle.ID, update), ErrInvalidRequest, name)
	}
}

func TestProgressSkipsHostRendererForSkippedEvents(t *testing.T) {
	t.Parallel()

	renderer := &recordingRenderer{}
	service, _ := newTestService(clockwork.NewFakeClock(), renderer)
	handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader, SkipHostRenderer: true})
	require.NoError(t, err)
	require.NoError(t, handle.Progress(&ProgressUpdate{Progress: models.UIProgress{Stage: "download"}}))
	_, n := renderer.last()
	assert.Zero(t, n)
}

func TestProgressLocalizesForHostRenderer(t *testing.T) {
	t.Parallel()

	renderer := &recordingRenderer{}
	service, _ := newTestService(clockwork.NewFakeClock(), renderer)
	localizer, err := i18n.Load("de")
	require.NoError(t, err)
	service.SetHostLocalizer(func() *i18n.Localizer { return localizer })
	var published models.UIEvent
	service.SetUpdatePublisher(func(event *models.UIEvent) { published = *event })

	handle, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindLoader})
	require.NoError(t, err)
	require.NoError(t, handle.Progress(&ProgressUpdate{
		Progress:   models.UIProgress{Stage: models.UIProgressStageExtract, BytesDone: 1, BytesTotal: 2},
		Message:    "Extracting Game... 50%",
		MessageKey: models.UIKeyExtractingMessage,
		Params:     map[string]string{"name": "Game", "percent": "50"},
	}))

	rendered, _ := renderer.last()
	assert.Equal(t, "Game wird entpackt... 50%", rendered.Message)
	assert.Equal(t, "Extracting Game... 50%", published.Message, "API clients get the English text and key")
}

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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func germanLocalizer(t *testing.T) func() *i18n.Localizer {
	t.Helper()
	localizer, err := i18n.Load("de")
	require.NoError(t, err)
	return func() *i18n.Localizer { return localizer }
}

func TestHostRendererDrawsKeyedTextInTheHostLanguage(t *testing.T) {
	t.Parallel()

	renderer := &testRenderer{presented: make(chan models.UIEvent, 1)}
	service := New(clockwork.NewFakeClock(), renderer, nil)
	service.SetHostLocalizer(germanLocalizer(t))
	_, err := service.Open(t.Context(), &Request{
		Kind:     models.UIEventKindPicker,
		Title:    "Up next: Zelda",
		TitleKey: models.UIKeyPlaylistUpNextTitle,
		Params:   map[string]string{"item": "Zelda"},
		Choices: []Choice{
			{Value: "stop", Label: "Stop playlist", Key: models.UIKeyPlaylistStopChoice},
			{Value: "custom", Label: "Written by a script"},
		},
	})
	require.NoError(t, err)

	shown := <-renderer.presented
	assert.Equal(t, "Als Nächstes: Zelda", shown.Title)
	require.Len(t, shown.Choices, 2)
	assert.Equal(t, "Playlist beenden", shown.Choices[0].Label)
	assert.Equal(t, "Written by a script", shown.Choices[1].Label, "text without a key is drawn as written")

	state := service.State()
	require.Len(t, state.Events, 1)
	event := state.Events[0]
	assert.Equal(t, "Up next: Zelda", event.Title, "API clients get English and the key")
	assert.Equal(t, models.UIKeyPlaylistUpNextTitle, event.TitleKey)
	assert.Equal(t, map[string]string{"item": "Zelda"}, event.Params)
	assert.Equal(t, "Stop playlist", event.Choices[0].Label)
	assert.Equal(t, models.UIKeyPlaylistStopChoice, event.Choices[0].Key)
}

func TestHostNoticeIsDrawnInTheHostLanguage(t *testing.T) {
	t.Parallel()

	renderer := recordingNoticeRenderer{presented: make(chan models.UIEvent, 1)}
	service := New(clockwork.NewFakeClock(), renderer, nil)
	service.SetHostLocalizer(germanLocalizer(t))
	_, err := service.Open(t.Context(), &Request{
		Kind:          models.UIEventKindPicker,
		Title:         "Up next: Zelda",
		TitleKey:      models.UIKeyPlaylistUpNextTitle,
		Params:        map[string]string{"item": "Zelda", "seconds": "10"},
		Choices:       []Choice{{Value: "stop", Label: "Stop playlist", Key: models.UIKeyPlaylistStopChoice}},
		HostNotice:    "Up next: Zelda in 10s",
		HostNoticeKey: models.UIKeyPlaylistUpNextNotice,
	})
	require.NoError(t, err)

	shown := <-renderer.presented
	assert.Equal(t, models.UIEventKindNotice, shown.Kind)
	assert.Equal(t, "Als Nächstes: Zelda in 10 s", shown.Message)
}

func TestHostRendererWithoutLocalizerDrawsEnglish(t *testing.T) {
	t.Parallel()

	renderer := &testRenderer{presented: make(chan models.UIEvent, 1)}
	service := New(clockwork.NewFakeClock(), renderer, nil)
	service.SetHostLocalizer(func() *i18n.Localizer { return nil })
	_, err := service.Open(t.Context(), &Request{
		Kind:       models.UIEventKindNotice,
		Message:    "Downloading Zelda...",
		MessageKey: models.UIKeyDownloadingMessage,
		Params:     map[string]string{"name": "Zelda"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Downloading Zelda...", (<-renderer.presented).Message)
}

func TestUpdateClearsTheTranslationKeyOfReplacedText(t *testing.T) {
	t.Parallel()

	service := New(clockwork.NewFakeClock(), nil, nil)
	handle, err := service.Open(t.Context(), &Request{
		Kind:       models.UIEventKindLoader,
		Message:    "Downloading Zelda...",
		MessageKey: models.UIKeyDownloadingMessage,
		Params:     map[string]string{"name": "Zelda"},
	})
	require.NoError(t, err)
	message := "Almost done"
	require.NoError(t, service.Update(handle.ID, Update{Message: &message}))
	state := service.State()
	require.Len(t, state.Events, 1)
	assert.Equal(t, "Almost done", state.Events[0].Message)
	assert.Empty(t, state.Events[0].MessageKey)
}

func TestRequestRejectsTooManyParams(t *testing.T) {
	t.Parallel()

	params := make(map[string]string, MaxParams+1)
	for i := range MaxParams + 1 {
		params[string(rune('a'+i))] = "x"
	}
	service := New(clockwork.NewFakeClock(), nil, nil)
	_, err := service.Open(t.Context(), &Request{Kind: models.UIEventKindNotice, Message: "m", Params: params})
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = service.Open(t.Context(), &Request{
		Kind: models.UIEventKindNotice, Message: "m", Params: map[string]string{"": "x"},
	})
	require.ErrorIs(t, err, ErrInvalidRequest)
}

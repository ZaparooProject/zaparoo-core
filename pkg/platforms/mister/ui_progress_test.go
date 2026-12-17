//go:build linux && !android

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

package mister

import (
	"encoding/json"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	widgetmodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/widgets/models"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ uievents.UpdatingRenderer = (*Platform)(nil)

func readNoticeProgress(t *testing.T, fs afero.Fs, argsPath string) string {
	t.Helper()
	data, err := afero.ReadFile(fs, noticeProgressPath(argsPath))
	require.NoError(t, err)
	var progress widgetmodels.NoticeProgress
	require.NoError(t, json.Unmarshal(data, &progress))
	return progress.Text
}

func TestUpdateUIWritesLoaderProgress(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	p := NewPlatform()
	p.fs = fs
	argsPath := "/tmp/loader-abc.json"
	p.notice = shownNotice{eventID: "event-1", argsPath: argsPath}

	require.NoError(t, p.UpdateUI(t.Context(), &models.UIEvent{
		ID: "event-1", Kind: models.UIEventKindLoader,
		Message: "Downloading Super Metroid... 45% (12.3 / 27.0 MB)",
	}))
	assert.Equal(t, "Downloading Super Metroid... 45% (12.3 / 27.0 MB)", readNoticeProgress(t, fs, argsPath))

	require.NoError(t, p.UpdateUI(t.Context(), &models.UIEvent{
		ID: "event-1", Kind: models.UIEventKindLoader, Message: "Extracting Super Metroid... 10%",
	}))
	assert.Equal(t, "Extracting Super Metroid... 10%", readNoticeProgress(t, fs, argsPath))
	exists, err := afero.Exists(fs, noticeProgressPath(argsPath)+".tmp")
	require.NoError(t, err)
	assert.False(t, exists, "the text is renamed into place")
}

func TestUpdateUIIgnoresOtherEvents(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	p := NewPlatform()
	p.fs = fs
	argsPath := "/tmp/loader-abc.json"
	p.notice = shownNotice{eventID: "event-1", argsPath: argsPath}

	require.NoError(t, p.UpdateUI(t.Context(), &models.UIEvent{ID: "event-2", Message: "other"}))
	exists, err := afero.Exists(fs, noticeProgressPath(argsPath))
	require.NoError(t, err)
	assert.False(t, exists)

	p.notice = shownNotice{}
	require.NoError(t, p.UpdateUI(t.Context(), &models.UIEvent{ID: "", Message: "no loader on screen"}))
}

func TestHideNoticeRemovesProgress(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	argsPath := "/tmp/loader-abc.json"
	require.NoError(t, afero.WriteFile(fs, argsPath, []byte("{}"), 0o600))
	require.NoError(t, writeNoticeProgress(fs, argsPath, "Downloading..."))

	require.NoError(t, hideNotice(fs, argsPath))
	exists, err := afero.Exists(fs, noticeProgressPath(argsPath))
	require.NoError(t, err)
	assert.False(t, exists)
	exists, err = afero.Exists(fs, argsPath+".complete")
	require.NoError(t, err)
	assert.True(t, exists)
}

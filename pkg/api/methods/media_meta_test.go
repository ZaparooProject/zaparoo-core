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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	phelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func makeMediaMetaEnv(t *testing.T, mockMediaDB *testhelpers.MockMediaDBI, params string) requests.RequestEnv {
	t.Helper()
	return requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockMediaDB},
		Params:   []byte(params),
	}
}

func expectMediaMetaResolve(mockDB *testhelpers.MockMediaDBI, row *database.MediaFullRow) {
	mockDB.On("FindSystemBySystemID", row.System.SystemID).Return(row.System, nil)
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, row.System.DBID, row.Path).
		Return(&row.Media, nil)
	mockDB.On("GetMediaWithTitleAndSystem", mock.Anything, row.DBID).Return(row, nil)
}

func mediaMetaParams(row *database.MediaFullRow) string {
	return fmt.Sprintf(`{"system": %q, "path": %q}`, row.System.SystemID, row.Path)
}

func TestHandleMediaMeta_TimingLog(t *testing.T) {
	// Not parallel: captureHandlerLogEvent swaps process-wide logger.
	t.Run("single", func(t *testing.T) {
		mockDB := testhelpers.NewMockMediaDBI()
		row := makeMediaFullRow(9300, 9310)
		expectMediaMetaResolve(mockDB, row)
		mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, row.DBID).Return([]database.TagInfo{}, nil)
		mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, row.Title.DBID).
			Return([]database.TagInfo{}, nil)
		mockDB.On("GetMediaProperties", mock.Anything, row.DBID).Return([]database.MediaProperty{}, nil)
		mockDB.On("GetMediaTitleProperties", mock.Anything, row.Title.DBID).
			Return([]database.MediaProperty{}, nil)

		env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
		event := captureHandlerLogEvent(t, "media.meta handler timing", func() {
			_, err := HandleMediaMeta(env)
			require.NoError(t, err)
		})
		assert.Equal(t, false, event["batch"])
		assert.Equal(t, json.Number("1"), event["itemCount"])
		assert.Equal(t, true, event["ok"])
		assert.Contains(t, event, "duration")
		mockDB.AssertExpectations(t)
	})

	t.Run("batch", func(t *testing.T) {
		mockDB := testhelpers.NewMockMediaDBI()
		mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
			Return(map[int64]database.MediaFullRow{}, nil)
		env := makeMediaMetaEnv(t, mockDB, `{"items":[{"mediaId":9301},{"mediaId":9302}]}`)
		event := captureHandlerLogEvent(t, "media.meta handler timing", func() {
			_, err := HandleMediaMeta(env)
			require.NoError(t, err)
		})
		assert.Equal(t, true, event["batch"])
		assert.Equal(t, json.Number("2"), event["itemCount"])
		assert.Equal(t, true, event["ok"])
		assert.Contains(t, event, "duration")
		mockDB.AssertExpectations(t)
	})

	t.Run("parse error", func(t *testing.T) {
		env := makeMediaMetaEnv(t, testhelpers.NewMockMediaDBI(), `{`)
		event := captureHandlerLogEvent(t, "media.meta handler timing", func() {
			_, err := HandleMediaMeta(env)
			require.Error(t, err)
		})
		assert.Equal(t, false, event["batch"])
		assert.Equal(t, json.Number("0"), event["itemCount"])
		assert.Equal(t, false, event["ok"])
		assert.Contains(t, event, "duration")
	})

	t.Run("downstream error", func(t *testing.T) {
		mockDB := testhelpers.NewMockMediaDBI()
		row := makeMediaFullRow(9303, 9330)
		mockDB.On("FindSystemBySystemID", row.System.SystemID).Return(database.System{}, assert.AnError)
		env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
		event := captureHandlerLogEvent(t, "media.meta handler timing", func() {
			_, err := HandleMediaMeta(env)
			require.Error(t, err)
		})
		assert.Equal(t, false, event["batch"])
		assert.Equal(t, json.Number("1"), event["itemCount"])
		assert.Equal(t, false, event["ok"])
		assert.Contains(t, event, "duration")
		mockDB.AssertExpectations(t)
	})
}

func TestHandleMediaMeta_FullResult(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()

	mediaPath := filepath.Join("roms", "nes", "mario.nes")
	parentDir := filepath.Join("roms", "nes")
	row := &database.MediaFullRow{
		Media:  database.Media{DBID: 1, Path: mediaPath, ParentDir: parentDir},
		Title:  database.MediaTitle{DBID: 10, Slug: "super-mario-bros", Name: "Super Mario Bros"},
		System: database.System{DBID: 100, SystemID: "NES", Name: "NES"},
	}
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).
		Return([]database.TagInfo{{Tag: "platformer", Type: "genre", Label: "Platformer"}}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).
		Return([]database.TagInfo{{Tag: "nintendo", Type: "developer", Label: "Nintendo"}}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(1)).
		Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(10)).
		Return([]database.MediaProperty{
			{TypeTag: "property:description", Text: "A classic platformer"},
		}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, mediaPath, resp.Media.Path)
	assert.Equal(t, parentDir, resp.Media.ParentDir)
	assert.Equal(t, "NES", resp.Media.Title.System.ID)
	assert.Equal(t, "NES", resp.Media.Title.System.Name)
	assert.Equal(t, "super-mario-bros", resp.Media.Title.Slug)
	assert.Len(t, resp.Media.Tags, 1)
	assert.Equal(t, "platformer", resp.Media.Tags[0].Tag)
	assert.Equal(t, "Platformer", resp.Media.Tags[0].Label)
	assert.Len(t, resp.Media.Title.Tags, 1)
	assert.Equal(t, "nintendo", resp.Media.Title.Tags[0].Tag)
	assert.Equal(t, "Nintendo", resp.Media.Title.Tags[0].Label)
	assert.Contains(t, resp.Media.Title.Properties, "property:description")
	assert.Equal(t, "A classic platformer", resp.Media.Title.Properties["property:description"].Text)
	mockDB.AssertExpectations(t)
}

func TestMapMediaProperties_InfersPathContentType(t *testing.T) {
	t.Parallel()

	props := mapMediaProperties([]database.MediaProperty{{
		TypeTag: "property:image-boxart",
		Text:    filepath.Join("media", "boxart", "mario.png"),
	}})

	prop := props["property:image-boxart"]
	assert.Equal(t, "image/png", prop.ContentType)
	require.NotNil(t, prop.Extension)
	assert.Equal(t, "png", *prop.Extension)
}

func TestAvailableImageTypes_UsesDefaultOrder(t *testing.T) {
	t.Parallel()

	got := availableImageTypes([]database.MediaProperty{
		{TypeTag: "property:image-wheel"},
		{TypeTag: "property:image-boxart3d"},
		{TypeTag: "property:description"},
		{TypeTag: "property:image-boxart"},
		{TypeTag: "property:image-boxartback"},
	})

	assert.Equal(t, []string{"boxart", "boxart3d", "wheel", "boxartback"}, got)
}

func TestHandleMediaMeta_AvailableImageTypes(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(12, 120)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(12)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(120)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(12)).Return([]database.MediaProperty{
		{TypeTag: "property:image-screenshot"},
	}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(120)).Return([]database.MediaProperty{
		{TypeTag: "property:image-wheel"},
		{TypeTag: "property:image-boxart"},
	}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, []string{"screenshot"}, resp.Media.AvailableImageTypes)
	assert.Equal(t, []string{"boxart", "wheel"}, resp.Media.Title.AvailableImageTypes)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_SecondarySlug(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	mediaPath := filepath.Join("roms", "snes", "zelda.sfc")
	row := &database.MediaFullRow{
		Media: database.Media{DBID: 2, Path: mediaPath},
		Title: database.MediaTitle{
			DBID:          20,
			Slug:          "the-legend-of-zelda",
			SecondarySlug: sql.NullString{String: "zelda", Valid: true},
			Name:          "The Legend of Zelda",
		},
		System: database.System{DBID: 200, SystemID: "SNES", Name: "SNES"},
	}
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(2)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(20)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(2)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(20)).Return([]database.MediaProperty{}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	require.NotNil(t, resp.Media.Title.SecondarySlug)
	assert.Equal(t, "zelda", *resp.Media.Title.SecondarySlug)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_BinaryPropertyMetadataOnly(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	blobData := []byte{0x89, 0x50, 0x4E, 0x47} // PNG magic bytes

	row := makeMediaFullRow(3, 30)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(3)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(30)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaPropertyMetadata", mock.Anything, int64(3)).
		Return([]database.MediaProperty{
			{TypeTag: "property:image", ContentType: "image/png", BlobSize: int64(len(blobData))},
		}, nil)
	mockDB.On("GetMediaTitlePropertyMetadata", mock.Anything, int64(30)).Return([]database.MediaProperty{}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	require.Contains(t, resp.Media.Properties, "property:image")
	prop := resp.Media.Properties["property:image"]
	assert.Equal(t, int64(len(blobData)), prop.BlobSize)
	assert.Equal(t, "image/png", prop.ContentType)
	assert.NotNil(t, prop.Extension)
	assert.Equal(t, "png", *prop.Extension)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_OversizedBinaryPropertyMetadataOnly(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	blobID := int64(99)

	row := makeMediaFullRow(4, 40)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(4)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(40)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaPropertyMetadata", mock.Anything, int64(4)).
		Return([]database.MediaProperty{
			{
				TypeTag:     "property:image",
				ContentType: "image/png",
				BlobDBID:    &blobID,
				BlobSize:    database.MaxMediaPropertyBinaryBytes + 1,
			},
		}, nil)
	mockDB.On("GetMediaTitlePropertyMetadata", mock.Anything, int64(40)).Return([]database.MediaProperty{}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	require.Contains(t, resp.Media.Properties, "property:image")
	prop := resp.Media.Properties["property:image"]
	assert.Equal(t, int64(database.MaxMediaPropertyBinaryBytes+1), prop.BlobSize)
	assert.Equal(t, "image/png", prop.ContentType)
	assert.NotNil(t, prop.Extension)
	assert.Equal(t, "png", *prop.Extension)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_BatchByMediaIDPartialSuccess(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(3, 30)
	row.System = database.System{DBID: 100, SystemID: "NES", Name: "NES"}
	row.Title.Name = "Batch Game"
	mediaTags := map[int64][]database.TagInfo{
		row.DBID: {{Tag: "platformer", Type: "genre", Label: "Platformer"}},
	}
	titleTags := map[int64][]database.TagInfo{
		row.Title.DBID: {{Tag: "nintendo", Type: "publisher", Label: "Nintendo"}},
	}

	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
		Return(map[int64]database.MediaFullRow{row.DBID: *row}, nil)
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, mock.Anything).Return(mediaTags, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, mock.Anything).Return(titleTags, nil)
	mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, mock.Anything).
		Return(map[int64][]database.MediaProperty{
			row.DBID: {{TypeTag: "property:description", Text: "media desc"}},
		}, nil)
	mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, mock.Anything).
		Return(map[int64][]database.MediaProperty{}, nil)

	env := makeMediaMetaEnv(t, mockDB, `{"items":[{"mediaId":3},{"mediaId":999}]}`)
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaBatchResponse)
	require.True(t, ok)
	require.Len(t, resp.Items, 2)
	require.NotNil(t, resp.Items[0].Media)
	assert.Equal(t, row.Path, resp.Items[0].Media.Path)
	assert.Equal(t, "Batch Game", resp.Items[0].Media.Title.Name)
	require.Len(t, resp.Items[0].Media.Tags, 1)
	assert.Equal(t, "Platformer", resp.Items[0].Media.Tags[0].Label)
	require.Len(t, resp.Items[0].Media.Title.Tags, 1)
	assert.Equal(t, "Nintendo", resp.Items[0].Media.Title.Tags[0].Label)
	assert.Contains(t, resp.Items[0].Media.Properties, "property:description")
	require.NotNil(t, resp.Items[1].Error)
	assert.Contains(t, *resp.Items[1].Error, "mediaId 999")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_MediaIDSuccess(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(3, 30)
	row.System = database.System{DBID: 100, SystemID: "NES", Name: "NES"}
	row.Title.Name = "Media ID Game"
	mediaTags := map[int64][]database.TagInfo{
		row.DBID: {{Tag: "platformer", Type: "genre", Label: "Platformer"}},
	}
	titleTags := map[int64][]database.TagInfo{
		row.Title.DBID: {{Tag: "nintendo", Type: "publisher", Label: "Nintendo"}},
	}

	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
		Return(map[int64]database.MediaFullRow{row.DBID: *row}, nil)
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, mock.Anything).Return(mediaTags, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, mock.Anything).Return(titleTags, nil)
	mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, mock.Anything).
		Return(map[int64][]database.MediaProperty{
			row.DBID: {{TypeTag: "property:description", Text: "media desc"}},
		}, nil)
	mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, mock.Anything).
		Return(map[int64][]database.MediaProperty{
			row.Title.DBID: {{TypeTag: "property:description", Text: "title desc"}},
		}, nil)

	env := makeMediaMetaEnv(t, mockDB, `{"mediaId":3}`)
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, row.Path, resp.Media.Path)
	assert.Equal(t, "Media ID Game", resp.Media.Title.Name)
	require.Len(t, resp.Media.Tags, 1)
	assert.Equal(t, "platformer", resp.Media.Tags[0].Tag)
	assert.Equal(t, "Platformer", resp.Media.Tags[0].Label)
	require.Len(t, resp.Media.Title.Tags, 1)
	assert.Equal(t, "nintendo", resp.Media.Title.Tags[0].Tag)
	assert.Equal(t, "Nintendo", resp.Media.Title.Tags[0].Label)
	assert.Equal(t, "media desc", resp.Media.Properties["property:description"].Text)
	assert.Equal(t, "title desc", resp.Media.Title.Properties["property:description"].Text)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_MediaNotFound(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	system := database.System{DBID: 100, SystemID: "NES", Name: "NES"}
	mediaPath := filepath.ToSlash(filepath.Join("games", "missing.rom"))
	mockDB.On("FindSystemBySystemID", "NES").Return(system, nil)
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, system.DBID, mediaPath).
		Return((*database.Media)(nil), nil)

	env := makeMediaMetaEnv(t, mockDB, `{"system":"NES","path":"games/missing.rom"}`)
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "media not found")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_MediaIDNotFoundSkipsMetadataFetch(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
		Return(map[int64]database.MediaFullRow{}, nil)

	env := makeMediaMetaEnv(t, mockDB, `{"mediaId":999}`)
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mediaId 999")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_BatchPathMissesSkipMediaIDFetch(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	missingPath := filepath.Join("games", "missing.rom")
	mockDB.On("FindSystemBySystemID", "NES").Return(database.System{}, sql.ErrNoRows)

	env := makeMediaMetaEnv(t, mockDB, fmt.Sprintf(`{"items":[{"system":"NES","path":%q}]}`, missingPath))
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaBatchResponse)
	require.True(t, ok)
	require.Len(t, resp.Items, 1)
	require.NotNil(t, resp.Items[0].Error)
	assert.Contains(t, *resp.Items[0].Error, "system not found: NES")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_BatchAllMediaIDMissesSkipMetadataFetch(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
		Return(map[int64]database.MediaFullRow{}, nil)

	env := makeMediaMetaEnv(t, mockDB, `{"items":[{"mediaId":999},{"mediaId":1000}]}`)
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaBatchResponse)
	require.True(t, ok)
	require.Len(t, resp.Items, 2)
	require.NotNil(t, resp.Items[0].Error)
	require.NotNil(t, resp.Items[1].Error)
	assert.Contains(t, *resp.Items[0].Error, "mediaId 999")
	assert.Contains(t, *resp.Items[1].Error, "mediaId 1000")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_MediaIDMergesSingletonAliasMetadata(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	platform := mocks.NewMockPlatform()
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Twice()

	row := &database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join("roms", "Game.zip", "Game.nes")),
			ParentDir: filepath.ToSlash(filepath.Join("roms", "Game.zip")) + "/",
		},
		Title:  database.MediaTitle{DBID: 200, Name: "Game"},
		System: database.System{DBID: 1, SystemID: "NES", Name: "NES"},
	}
	parentPath := filepath.ToSlash(filepath.Join("roms", "Game.zip"))
	parent := &database.Media{DBID: 10, Path: parentPath}

	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, []int64{row.DBID}).
		Return(map[int64]database.MediaFullRow{row.DBID: *row}, nil).Once()
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, []int64{row.DBID}).
		Return(map[int64][]database.TagInfo{row.DBID: {{Type: "genre", Tag: "platformer"}}}, nil).Once()
	mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, []int64{row.Title.DBID}).
		Return(map[int64][]database.TagInfo{}, nil).Once()
	mockDB.On("GetMediaPropertyMetadataByMediaDBIDs", mock.Anything, []int64{row.DBID}).
		Return(map[int64][]database.MediaProperty{row.DBID: {{TypeTag: "property:description", Text: "child"}}}, nil).
		Once()
	mockDB.On("GetMediaTitlePropertyMetadataByMediaTitleDBIDs", mock.Anything, []int64{row.Title.DBID}).
		Return(map[int64][]database.MediaProperty{}, nil).Once()
	mockDB.On("FindSingleContainerLaunchMedia", mock.Anything, row.System.DBID, parentPath).
		Return(&row.Media, nil).Twice()
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, row.System.DBID, parentPath).
		Return(parent, nil).Twice()
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, []int64{20, 10}).Return(map[int64][]database.TagInfo{
		20: {{Type: "genre", Tag: "platformer"}},
		10: {{Type: "favorite", Tag: "true"}},
	}, nil).Once()
	mockDB.On("GetMediaPropertyMetadataByMediaDBIDs", mock.Anything, []int64{20, 10}).
		Return(map[int64][]database.MediaProperty{
			20: {{TypeTag: "property:description", Text: "child"}},
			10: {{TypeTag: "property:image-boxart", Text: "box.png"}},
		}, nil).Once()

	env := makeMediaMetaEnv(t, mockDB, `{"mediaId":20}`)
	env.Platform = platform
	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, row.Path, resp.Media.Path)
	assert.Equal(t, []database.TagInfo{
		{Type: "genre", Tag: "platformer"},
		{Type: "favorite", Tag: "true"},
	}, resp.Media.Tags)
	assert.Equal(t, "child", resp.Media.Properties["property:description"].Text)
	assert.Equal(t, "box.png", resp.Media.Properties["property:image-boxart"].Text)
	mockDB.AssertExpectations(t)
	platform.AssertExpectations(t)
}

func TestMergedMediaMeta_MergesSingletonAliasMetadata(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	platform := mocks.NewMockPlatform()
	platform.On("Settings").Return(platforms.Settings{ZipsAsDirs: true}).Once()

	row := &database.MediaFullRow{
		Media: database.Media{
			DBID:      20,
			Path:      filepath.ToSlash(filepath.Join("roms", "Game.zip", "Game.nes")),
			ParentDir: filepath.ToSlash(filepath.Join("roms", "Game.zip")) + "/",
		},
		Title:  database.MediaTitle{DBID: 200},
		System: database.System{DBID: 1, SystemID: "NES"},
	}
	parentPath := filepath.ToSlash(filepath.Join("roms", "Game.zip"))
	parent := &database.Media{DBID: 10, Path: parentPath}

	mockDB.On("FindSingleContainerLaunchMedia", mock.Anything, row.System.DBID, parentPath).
		Return(&row.Media, nil).Once()
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, row.System.DBID, parentPath).
		Return(parent, nil).Once()
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, []int64{20, 10}).Return(map[int64][]database.TagInfo{
		20: {{Type: "genre", Tag: "platformer"}},
		10: {{Type: "genre", Tag: "platformer"}, {Type: "favorite", Tag: "true"}},
	}, nil).Once()
	mockDB.On("GetMediaPropertyMetadataByMediaDBIDs", mock.Anything, []int64{20, 10}).
		Return(map[int64][]database.MediaProperty{
			20: {{TypeTag: "property:description", Text: "child"}},
			10: {
				{TypeTag: "property:description", Text: "parent"},
				{TypeTag: "property:image-boxart", Text: "box.png"},
			},
		}, nil).Once()

	env := &requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{MediaDB: mockDB},
		Platform: platform,
	}
	tags, props, err := mergedMediaMeta(env, row)
	require.NoError(t, err)

	assert.Equal(t, []database.TagInfo{
		{Type: "genre", Tag: "platformer"},
		{Type: "favorite", Tag: "true"},
	}, tags)
	assert.Equal(t, []database.MediaProperty{
		{TypeTag: "property:description", Text: "child"},
		{TypeTag: "property:image-boxart", Text: "box.png"},
	}, props)
	mockDB.AssertExpectations(t)
	platform.AssertExpectations(t)
}

func TestHandleMediaMeta_InvalidParams(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	// system and path are required.
	env := makeMediaMetaEnv(t, mockDB, `{}`)
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
}

func TestHandleMediaMeta_DBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(1, 10)
	mockDB.On("FindSystemBySystemID", row.System.SystemID).Return(row.System, nil)
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, row.System.DBID, row.Path).
		Return(&row.Media, nil)
	mockDB.On("GetMediaWithTitleAndSystem", mock.Anything, row.DBID).
		Return((*database.MediaFullRow)(nil), errors.New("connection reset"))

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get media")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_TagsDBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(1, 10)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).
		Return([]database.TagInfo{}, errors.New("tags query failed"))

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get media tags")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_TitleTagsDBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(1, 10)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).
		Return([]database.TagInfo{}, errors.New("title tags query failed"))

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get title tags")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_MediaPropertiesDBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(1, 10)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(1)).
		Return([]database.MediaProperty{}, errors.New("media properties query failed"))

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get media property metadata")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_TitlePropertiesDBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := makeMediaFullRow(1, 10)
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(1)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(10)).
		Return([]database.MediaProperty{}, errors.New("title properties query failed"))

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	_, err := HandleMediaMeta(env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get title property metadata")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_RelativePathAndZapScript(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	mockPlatform := mocks.NewMockPlatform()
	rootDir := filepath.Join(string(filepath.Separator), "mock", "roms")
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{rootDir})
	mockPlatform.On("Settings").Return(platforms.Settings{ZipsAsDirs: false})
	launcherCache := &phelpers.LauncherCache{}
	launcherCache.InitializeFromSlice([]platforms.Launcher{
		{ID: "nes", SystemID: "NES", Folders: []string{"NES"}},
	})

	mediaPath := filepath.ToSlash(filepath.Join(rootDir, "NES", "USA", "mario.nes"))
	row := &database.MediaFullRow{
		Media:  database.Media{DBID: 1, Path: mediaPath},
		Title:  database.MediaTitle{DBID: 10, Slug: "super-mario-bros", Name: "Super Mario Bros"},
		System: database.System{DBID: 100, SystemID: "NES", Name: "NES"},
	}
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(1)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(10)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetTitleZapScriptsByMediaDBIDs", mock.Anything, []int64{1}).
		Return(map[int64]string{1: "@NES/Super Mario Bros (region:us)"}, nil)

	env := makeMediaMetaEnv(t, mockDB, mediaMetaParams(row))
	env.Platform = mockPlatform
	env.Config = &config.Instance{}
	env.LauncherCache = launcherCache

	result, err := HandleMediaMeta(env)
	require.NoError(t, err)

	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	require.NotNil(t, resp.Media.RelPath)
	assert.Equal(t, "NES/USA/mario.nes", *resp.Media.RelPath)
	assert.Equal(t, "@NES/Super Mario Bros (region:us)", resp.Media.ZapScript)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_ZapScriptDBError(t *testing.T) {
	t.Parallel()

	mockDB := testhelpers.NewMockMediaDBI()
	row := &database.MediaFullRow{
		Media:  database.Media{DBID: 1, Path: filepath.Join("roms", "nes", "mario.nes")},
		Title:  database.MediaTitle{DBID: 10, Name: "Super Mario Bros"},
		System: database.System{DBID: 100, SystemID: "NES", Name: "NES"},
	}
	expectMediaMetaResolve(mockDB, row)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, int64(1)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, int64(10)).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, int64(1)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, int64(10)).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetTitleZapScriptsByMediaDBIDs", mock.Anything, []int64{1}).
		Return(map[int64]string(nil), errors.New("db busy"))

	_, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, mediaMetaParams(row)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get media zapscripts")
}

// A multi-disc folder's entry asked for with the disc it launches describes
// that disc, and lists the folder's own artwork among the media image types.
func TestHandleMediaMeta_DirectoryMediaRef(t *testing.T) {
	t.Parallel()

	f := newDirectoryMediaRefFixture()
	mockDB := testhelpers.NewMockMediaDBI()
	expectMediaByID(mockDB, f.disc2)
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, []int64{f.disc2.DBID}).
		Return(map[int64][]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, []int64{f.disc2.Title.DBID}).
		Return(map[int64][]database.TagInfo{}, nil)
	mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, []int64{f.disc2.DBID}).
		Return(map[int64][]database.MediaProperty{
			f.disc2.DBID: {{TypeTag: "property:image-boxart", Text: "disc2.png"}},
		}, nil)
	mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, []int64{f.disc2.Title.DBID}).
		Return(map[int64][]database.MediaProperty{}, nil)
	mockDB.On("GetDirectoryProperties", mock.Anything, f.system.DBID, f.directoryPath).
		Return([]database.MediaProperty{{TypeTag: "property:image-image", Text: "folder.png"}}, nil)

	result, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, string(f.request(f.disc2, ""))))
	require.NoError(t, err)
	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, f.disc2.Path, resp.Media.Path)
	assert.Equal(t, []string{"image", "boxart"}, resp.Media.AvailableImageTypes)
	assert.NotContains(t, resp.Media.Properties, "property:image-image")
	mockDB.AssertNotCalled(t, "FindSingleContainerLaunchMedia", mock.Anything, mock.Anything, mock.Anything)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_DirectoryPathListsFolderImageTypes(t *testing.T) {
	t.Parallel()

	f := newDirectoryMediaRefFixture()
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("FindSystemBySystemID", f.system.SystemID).Return(f.system, nil)
	mockDB.On("FindMediaBySystemAndPath", mock.Anything, f.system.DBID, f.directoryPath).
		Return((*database.Media)(nil), nil)
	mockDB.On("FindSingleContainerLaunchMedia", mock.Anything, f.system.DBID, f.directoryPath).
		Return(&f.disc1.Media, nil)
	mockDB.On("GetMediaWithTitleAndSystem", mock.Anything, f.disc1.DBID).Return(f.disc1, nil)
	mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, f.disc1.DBID).Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, f.disc1.Title.DBID).
		Return([]database.TagInfo{}, nil)
	mockDB.On("GetMediaProperties", mock.Anything, f.disc1.DBID).Return([]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitleProperties", mock.Anything, f.disc1.Title.DBID).
		Return([]database.MediaProperty{}, nil)
	mockDB.On("GetDirectoryProperties", mock.Anything, f.system.DBID, f.directoryPath).
		Return([]database.MediaProperty{{TypeTag: "property:image-thumbnail", Text: "folder.png"}}, nil)

	result, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, fmt.Sprintf(
		`{"system":%q,"path":%q}`, f.system.SystemID, f.directoryPath)))
	require.NoError(t, err)
	resp, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Equal(t, f.disc1.Path, resp.Media.Path)
	assert.Equal(t, []string{"thumbnail"}, resp.Media.AvailableImageTypes)
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_BatchDirectoryMediaRef(t *testing.T) {
	t.Parallel()

	f := newDirectoryMediaRefFixture()
	other := makeMediaFullRow(40, 41)
	other.System = f.system
	mockDB := testhelpers.NewMockMediaDBI()
	mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
		Return(map[int64]database.MediaFullRow{f.disc2.DBID: *f.disc2, other.DBID: *other}, nil)
	mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, []int64{f.disc2.DBID}).
		Return(map[int64][]database.TagInfo{}, nil)
	mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, []int64{f.disc2.Title.DBID}).
		Return(map[int64][]database.TagInfo{}, nil)
	mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, []int64{f.disc2.DBID}).
		Return(map[int64][]database.MediaProperty{}, nil)
	mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, []int64{f.disc2.Title.DBID}).
		Return(map[int64][]database.MediaProperty{}, nil)
	mockDB.On("GetDirectoryProperties", mock.Anything, f.system.DBID, f.directoryPath).
		Return([]database.MediaProperty{{TypeTag: "property:image-image", Text: "folder.png"}}, nil)

	result, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, fmt.Sprintf(
		`{"items":[%s,%s]}`, f.request(f.disc2, ""), f.request(other, ""))))
	require.NoError(t, err)
	resp, ok := result.(models.MediaMetaBatchResponse)
	require.True(t, ok)
	require.Len(t, resp.Items, 2)
	require.NotNil(t, resp.Items[0].Media)
	assert.Equal(t, f.disc2.Path, resp.Items[0].Media.Path)
	assert.Equal(t, []string{"image"}, resp.Items[0].Media.AvailableImageTypes)
	require.NotNil(t, resp.Items[1].Error)
	assert.Contains(t, *resp.Items[1].Error, "media not in path")
	mockDB.AssertExpectations(t)
}

func TestHandleMediaMeta_DirectoryPropertiesDBError(t *testing.T) {
	t.Parallel()

	f := newDirectoryMediaRefFixture()
	expectMediaIDMeta := func(mockDB *testhelpers.MockMediaDBI) {
		expectMediaByID(mockDB, f.disc2)
		mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.TagInfo{}, nil)
		mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.TagInfo{}, nil)
		mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.MediaProperty{}, nil)
		mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.MediaProperty{}, nil)
		mockDB.On("GetDirectoryProperties", mock.Anything, f.system.DBID, f.directoryPath).
			Return([]database.MediaProperty(nil), assert.AnError)
	}

	for name, params := range map[string]string{
		"single": string(f.request(f.disc2, "")),
		"batch":  fmt.Sprintf(`{"items":[%s]}`, f.request(f.disc2, "")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mockDB := testhelpers.NewMockMediaDBI()
			expectMediaIDMeta(mockDB)
			_, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, params))
			require.ErrorIs(t, err, assert.AnError)
		})
	}

	t.Run("path", func(t *testing.T) {
		t.Parallel()
		mockDB := testhelpers.NewMockMediaDBI()
		mockDB.On("FindSystemBySystemID", f.system.SystemID).Return(f.system, nil)
		mockDB.On("FindMediaBySystemAndPath", mock.Anything, f.system.DBID, f.directoryPath).
			Return((*database.Media)(nil), nil)
		mockDB.On("FindSingleContainerLaunchMedia", mock.Anything, f.system.DBID, f.directoryPath).
			Return(&f.disc1.Media, nil)
		mockDB.On("GetMediaWithTitleAndSystem", mock.Anything, f.disc1.DBID).Return(f.disc1, nil)
		mockDB.On("GetMediaTagsByMediaDBID", mock.Anything, f.disc1.DBID).Return([]database.TagInfo{}, nil)
		mockDB.On("GetMediaTitleTagsByMediaTitleDBID", mock.Anything, f.disc1.Title.DBID).
			Return([]database.TagInfo{}, nil)
		mockDB.On("GetMediaProperties", mock.Anything, f.disc1.DBID).Return([]database.MediaProperty{}, nil)
		mockDB.On("GetMediaTitleProperties", mock.Anything, f.disc1.Title.DBID).
			Return([]database.MediaProperty{}, nil)
		mockDB.On("GetDirectoryProperties", mock.Anything, f.system.DBID, f.directoryPath).
			Return([]database.MediaProperty(nil), assert.AnError)

		_, err := HandleMediaMeta(makeMediaMetaEnv(t, mockDB, fmt.Sprintf(
			`{"system":%q,"path":%q}`, f.system.SystemID, f.directoryPath)))
		require.ErrorIs(t, err, assert.AnError)
	})
}

func TestHandleMediaMeta_LauncherAndWhatItRuns(t *testing.T) {
	t.Parallel()

	launcher := platforms.Launcher{
		ID: "RetroArchNES", Name: "RetroArch (Nestopia)", SystemID: "NES",
		Runs: func(_ *config.Instance, _ *platforms.Launcher, path string) (models.LauncherRuns, bool) {
			return models.LauncherRuns{Name: "nestopia", File: "nestopia_libretro.so"}, path != ""
		},
	}
	standard := platforms.Launcher{ID: "Mesen", SystemID: "NES"}
	newEnv := func(t *testing.T, params string) requests.RequestEnv {
		t.Helper()
		row := makeMediaFullRow(3, 30)
		row.System = database.System{DBID: 100, SystemID: "NES", Name: "NES"}
		mockDB := testhelpers.NewMockMediaDBI()
		mockDB.On("GetMediaWithTitleAndSystemByIDs", mock.Anything, mock.Anything).
			Return(map[int64]database.MediaFullRow{row.DBID: *row}, nil)
		mockDB.On("GetMediaTagsByMediaDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.TagInfo{}, nil)
		mockDB.On("GetMediaTitleTagsByMediaTitleDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.TagInfo{}, nil)
		override := []database.MediaProperty{{TypeTag: launcherOverridePropertyTypeTag(), Text: launcher.ID}}
		mockDB.On("GetMediaPropertiesByMediaDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.MediaProperty{row.DBID: override}, nil)
		mockDB.On("GetMediaTitlePropertiesByMediaTitleDBIDs", mock.Anything, mock.Anything).
			Return(map[int64][]database.MediaProperty{}, nil)
		mockDB.On("GetMediaPropertyMetadata", mock.Anything, row.DBID).Return(override, nil).Maybe()

		env := makeMediaMetaEnv(t, mockDB, params)
		env.Config = &config.Instance{}
		pl := mocks.NewMockPlatform()
		pl.On("Settings").Return(platforms.Settings{}).Maybe()
		pl.On("RootDirs", mock.Anything).Return([]string{}).Maybe()
		pl.On("Launchers", mock.Anything).Return([]platforms.Launcher{standard, launcher}).Maybe()
		env.Config.SetSystemDefaults([]config.SystemsDefault{{System: "NES", Launcher: standard.ID}})
		env.Platform = pl
		return env
	}

	result, err := HandleMediaMeta(newEnv(t, `{"mediaId":3,"includeLauncher":true}`))
	require.NoError(t, err)
	single, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	require.NotNil(t, single.Media.Launcher)
	assert.Equal(t, "RetroArchNES", single.Media.Launcher.ID)
	assert.Equal(t, "RetroArch (Nestopia)", single.Media.Launcher.Name)
	require.NotNil(t, single.Media.DefaultLauncher)
	assert.Equal(t, "Mesen", single.Media.DefaultLauncher.ID, "what clearing the override goes back to")
	assert.Equal(t, "Mesen", single.Media.DefaultLauncher.Name)
	assert.Equal(t, &models.LauncherRuns{Name: "nestopia", File: "nestopia_libretro.so"}, single.Media.Launcher.Runs)

	result, err = HandleMediaMeta(newEnv(t, `{"mediaId":3}`))
	require.NoError(t, err)
	plain, ok := result.(models.MediaMetaResponse)
	require.True(t, ok)
	assert.Nil(t, plain.Media.Launcher, "a request that does not ask must not pay for the launcher")

	result, err = HandleMediaMeta(newEnv(t, `{"items":[{"mediaId":3,"includeLauncher":true}]}`))
	require.NoError(t, err)
	batch, ok := result.(models.MediaMetaBatchResponse)
	require.True(t, ok)
	require.NotNil(t, batch.Items[0].Media)
	assert.Nil(t, batch.Items[0].Media.Launcher, "a batch must not resolve a launcher per item")
}

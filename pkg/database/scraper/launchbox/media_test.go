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

package launchbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kindNamed(t *testing.T, name string) *kind {
	t.Helper()
	for i := range kinds {
		if kinds[i].name == name {
			return &kinds[i]
		}
	}
	require.FailNow(t, "no kind "+name)
	return nil
}

// pickFirst is the image a kind downloads first.
func pickFirst(images []image, k *kind, rowRegions, defaults []tags.TagValue) (image, bool) {
	c := candidates(images, k, rowRegions, defaults)
	if len(c) == 0 {
		return image{}, false
	}
	return c[0], true
}

func TestCandidatesOrderEveryImage(t *testing.T) {
	t.Parallel()
	boxart := kindNamed(t, config.ScraperMediaBoxart)
	images := []image{
		{fileName: "r.png", kind: "Box - Front - Reconstructed"},
		{fileName: "a.png", kind: "Box - Front", region: "Japan"},
		{fileName: "b.png", kind: "Box - Front"},
		{fileName: "c.png", kind: "Box - Front", region: "North America"},
	}
	got := candidates(images, boxart, []tags.TagValue{tags.TagRegionUS}, nil)
	names := make([]string, 0, len(got))
	for _, im := range got {
		names = append(names, im.fileName)
	}
	assert.Equal(t, []string{"c.png", "b.png", "a.png", "r.png"}, names)
}

func TestPickRanksRegions(t *testing.T) {
	t.Parallel()
	boxart := kindNamed(t, config.ScraperMediaBoxart)
	images := []image{
		{fileName: "a.png", kind: "Box - Front", region: "Oceania"},
		{fileName: "b.png", kind: "Box - Front"},
		{fileName: "c.png", kind: "Box - Front", region: "Europe"},
		{fileName: "d.png", kind: "Box - Front", region: "Japan"},
	}
	pickName := func(row, defaults []tags.TagValue) string {
		im, ok := pickFirst(images, boxart, row, defaults)
		require.True(t, ok)
		return im.fileName
	}
	assert.Equal(t, "d.png", pickName([]tags.TagValue{tags.TagRegionJP}, []tags.TagValue{tags.TagRegionEU}))
	assert.Equal(t, "c.png", pickName(nil, []tags.TagValue{tags.TagRegionUS, tags.TagRegionEU}))
	assert.Equal(t, "b.png", pickName(nil, []tags.TagValue{tags.TagRegionUS}), "no region beats another region")
	assert.Equal(t, "b.png", pickName(nil, nil))
}

func TestPickFallsBackToReconstructedBox(t *testing.T) {
	t.Parallel()
	boxart := kindNamed(t, config.ScraperMediaBoxart)
	images := []image{
		{fileName: "r.png", kind: "Box - Front - Reconstructed", region: "North America"},
		{fileName: "s.png", kind: "Box - Front", region: "Japan"},
	}
	im, ok := pickFirst(images, boxart, []tags.TagValue{tags.TagRegionUS}, nil)
	require.True(t, ok)
	assert.Equal(t, "s.png", im.fileName, "a scanned box of any region beats a reconstructed one")

	im, ok = pickFirst(images[:1], boxart, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "r.png", im.fileName)
}

func TestPickFallsBackToFanArt(t *testing.T) {
	t.Parallel()
	boxart := kindNamed(t, config.ScraperMediaBoxart)
	images := []image{
		{fileName: "f.png", kind: "Fanart - Box - Front"},
		{fileName: "r.png", kind: "Box - Front - Reconstructed"},
	}
	im, ok := pickFirst(images, boxart, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "r.png", im.fileName, "a reconstructed box beats fan art")
	im, ok = pickFirst(images[:1], boxart, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "f.png", im.fileName)

	physical := kindNamed(t, config.ScraperMediaPhysical)
	im, ok = pickFirst([]image{{fileName: "c.png", kind: "Fanart - Cart - Front"}}, physical, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "c.png", im.fileName)

	back := kindNamed(t, config.ScraperMediaBoxartBack)
	im, ok = pickFirst([]image{{fileName: "b.png", kind: "Fanart - Box - Back"}}, back, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "b.png", im.fileName)
}

func TestPickSkipsUnsafeNames(t *testing.T) {
	t.Parallel()
	wheel := kindNamed(t, config.ScraperMediaWheel)
	for _, name := range []string{"../x.png", "a/b.png", "x.exe", ".png", "", "-x.png", "x.png?y"} {
		_, ok := pickFirst([]image{{fileName: name, kind: "Clear Logo"}}, wheel, nil, nil)
		assert.False(t, ok, name)
	}
	_, ok := pickFirst([]image{{fileName: "0a1b-2c3d.JPG", kind: "clear logo"}}, wheel, nil, nil)
	assert.True(t, ok)
}

func TestUnusableImageErrors(t *testing.T) {
	t.Parallel()
	for _, err := range []error{ErrNotFound, mediastore.ErrBadMedia, errTooLarge, errForeignURL} {
		assert.True(t, unusable(fmt.Errorf("wrapped: %w", err)), err.Error())
	}
	for _, err := range []error{ErrBusy, ErrRateLimited, mediastore.ErrLowSpace, context.Canceled} {
		assert.False(t, unusable(err), err.Error())
	}
}

func TestDownloadMediaCancelWinsOverEarlierError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "box") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	r := &run{
		images: newClient(nil, clockwork.NewRealClock(), srv.URL, 0),
		store: mediastore.New(afero.NewMemMapFs(), "/m", ImageDir, func(string) (uint64, error) {
			return 1 << 40, nil
		}),
		mediaWanted:  map[string]bool{config.ScraperMediaBoxart: true, config.ScraperMediaScreenshot: true},
		maxImageSize: 64,
	}
	images := []image{
		{fileName: "box.png", kind: "Box - Front"},
		{fileName: "shot.png", kind: "Screenshot - Gameplay"},
	}
	got := r.downloadMedia(ctx, "NES/1", images, nil)
	require.ErrorIs(t, got.err, context.Canceled, "the row is left as interrupted")
}

func TestKindsAreKnownMediaKinds(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, k := range kinds {
		assert.False(t, seen[k.name], k.name)
		seen[k.name] = true
		assert.NotEmpty(t, k.types, k.name)
		assert.NotEmpty(t, k.property, k.name)
	}
}

func TestRowRegions(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []tags.TagValue{tags.TagRegionUS, tags.TagRegionEU}, rowRegions("Game (USA, Europe).nes"))
	assert.Empty(t, rowRegions("sf2.zip"))
}

func TestImageStem(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "1234", imageStem(&image{fileName: "ab.png", crc: "1234"}))
	assert.Equal(t, "ab-cd", imageStem(&image{fileName: "AB-CD.png", crc: "x"}))
}

func TestSquareAndIconKinds(t *testing.T) {
	t.Parallel()
	square := kindNamed(t, config.ScraperMediaSquare)
	im, ok := pickFirst([]image{{fileName: "s.png", kind: "Square"}}, square, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "s.png", im.fileName)
	assert.Equal(t, tags.TagPropertyImageSquare, square.property)

	icon := kindNamed(t, config.ScraperMediaIcon)
	im, ok = pickFirst([]image{{fileName: "i.png", kind: "Icon"}}, icon, nil, nil)
	require.True(t, ok)
	assert.Equal(t, "i.png", im.fileName)
	assert.Equal(t, tags.TagPropertyImageIcon, icon.property)
}

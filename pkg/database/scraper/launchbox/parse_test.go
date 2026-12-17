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
	"archive/zip"
	"context"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	platformNES    = "Nintendo Entertainment System"
	platformArcade = "Arcade"
)

// testWants asks for the sample library's titles, stems and sets.
func testWants() *wants {
	w := &wants{
		keys:      map[string]struct{}{},
		slugger:   newSlugger(),
		stems:     map[string]struct{}{"sf2": {}, "super mario bros. (usa)": {}},
		sets:      map[string]struct{}{"sf2": {}},
		platforms: map[string]struct{}{platformNES: {}, platformArcade: {}},
	}
	w.slugger.add(platformNES, slugs.MediaTypeGame)
	w.slugger.add(platformArcade, slugs.MediaTypeGame)
	for _, title := range []string{"Super Mario Bros.", "Rockman", "Tetris"} {
		w.keys[key(platformNES, slug(slugs.MediaTypeGame, title))] = struct{}{}
	}
	return w
}

func readAll(t *testing.T, zr *zip.Reader) *catalog {
	t.Helper()
	w := testWants()
	cat := newCatalog()
	var err error
	cat.files, err = readFiles(t.Context(), zr, w)
	require.NoError(t, err)
	require.NoError(t, readMetadata(t.Context(), zr, w, cat))
	cat.mame, err = readMame(t.Context(), zr, w.sets)
	require.NoError(t, err)
	return cat
}

func TestReadCatalogSameInAnyOrder(t *testing.T) {
	t.Parallel()
	ordered := readAll(t, openZip(t, sampleArchive(t)))
	disordered := readAll(t, openZip(t, buildZip(t,
		zipMember{name: mameFile, body: mameXML},
		zipMember{name: filesFile, body: filesXML},
		zipMember{name: metadataFile, body: disorderedMetadata()},
	)))

	assert.ElementsMatch(t, keysOf(ordered.games), keysOf(disordered.games))
	assert.ElementsMatch(t, []int64{140, 2, 3, 60, 50}, keysOf(ordered.games))
	assert.Equal(t, ordered.names, disordered.names)
	assert.Equal(t, ordered.alts, disordered.alts)
	assert.Equal(t, ordered.files, disordered.files)
	for id, images := range ordered.images {
		assert.ElementsMatch(t, images, disordered.images[id], "images of %d", id)
	}
	assert.Len(t, ordered.images[140], 3)
	assert.Len(t, ordered.images[60], 1)
	assert.NotContains(t, ordered.images, int64(900), "another platform's images are not kept")
}

func keysOf[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestReadMetadataKeepsAlternateNameOnlyGames(t *testing.T) {
	t.Parallel()
	cat := readAll(t, openZip(t, sampleArchive(t)))
	g, ok := cat.games[60]
	require.True(t, ok, "a game only an alternate name matched still has its record")
	assert.Equal(t, "Mega Man", g.rec.Name)
	assert.Equal(t, []int64{60}, cat.alts[key(platformNES, slug(slugs.MediaTypeGame, "Rockman"))])
	assert.Equal(t, []int64{2, 3}, cat.names[key(platformNES, slug(slugs.MediaTypeGame, "Tetris"))])
}

func TestReadFilesAddsGameNamesToWants(t *testing.T) {
	t.Parallel()
	w := testWants()
	files, err := readFiles(t.Context(), openZip(t, sampleArchive(t)), w)
	require.NoError(t, err)
	name := "Street Fighter II: The World Warrior (World 910522)"
	assert.Equal(t, map[string]string{key(platformArcade, "sf2"): name}, files)
	assert.Contains(t, w.keys, key(platformArcade, slug(slugs.MediaTypeGame, name)))
}

func TestReadMameJoinsControllersInAnyOrder(t *testing.T) {
	t.Parallel()
	sets, err := readMame(t.Context(), openZip(t, sampleArchive(t)), map[string]struct{}{"sf2": {}})
	require.NoError(t, err)
	m := sets["sf2"]
	require.NotNil(t, m)
	assert.Equal(t, "Good", m.Status)
	assert.Equal(t, "Street Fighter", m.Series)
	assert.Equal(t, []string{"8-Way Joystick", "Generic Mouse"}, m.controllers)
}

func TestReadOptionalMembersMayBeMissing(t *testing.T) {
	t.Parallel()
	zr := openZip(t, buildZip(t, zipMember{name: metadataFile, body: orderedMetadata()}))
	cat := readAll(t, zr)
	assert.Empty(t, cat.files)
	assert.Empty(t, cat.mame)
	assert.Contains(t, cat.games, int64(140))
}

func TestReadMetadataRequiresMember(t *testing.T) {
	t.Parallel()
	zr := openZip(t, buildZip(t, zipMember{name: filesFile, body: filesXML}))
	err := readMetadata(t.Context(), zr, testWants(), newCatalog())
	require.ErrorIs(t, err, errMissingMember)
}

func TestReadRejectsOversizedElement(t *testing.T) {
	t.Parallel()
	// Past the decoder's read-ahead, which the previous element pays for.
	huge := "<Game><Name>" + strings.Repeat("a", elementMaxBytes+64<<10) + "</Name></Game>"
	zr := openZip(t, buildZip(t, zipMember{name: metadataFile, body: metadataXML(huge)}))
	err := readMetadata(t.Context(), zr, testWants(), newCatalog())
	require.ErrorIs(t, err, errElementTooLarge)
}

func TestReadRejectsMalformedXML(t *testing.T) {
	t.Parallel()
	zr := openZip(t, buildZip(t, zipMember{name: metadataFile, body: "<LaunchBox><Game><Name>x</Game>"}))
	require.Error(t, readMetadata(t.Context(), zr, testWants(), newCatalog()))
}

func TestReadStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := readMetadata(ctx, openZip(t, sampleArchive(t)), testWants(), newCatalog())
	require.ErrorIs(t, err, context.Canceled)
}

func TestReadSkipsBadIDs(t *testing.T) {
	t.Parallel()
	bad := `<Game><Name>Tetris</Name><DatabaseID>-4</DatabaseID>` +
		`<Platform>Nintendo Entertainment System</Platform></Game>` +
		`<Game><Name>Tetris</Name><DatabaseID>x</DatabaseID>` +
		`<Platform>Nintendo Entertainment System</Platform></Game>`
	cat := readAll(t, openZip(t, buildZip(t, zipMember{name: metadataFile, body: metadataXML(bad)})))
	assert.Empty(t, cat.games)
}

func TestTruncateRunes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "héll", truncateRunes("héllo", 4))
	assert.Equal(t, "héllo", truncateRunes("héllo", 5))
	assert.Equal(t, "ab", truncateRunes("ab cd", 3))
}

func FuzzReadArchive(f *testing.F) {
	f.Add(orderedMetadata(), filesXML, mameXML)
	f.Add(disorderedMetadata(), "", "")
	f.Add("<LaunchBox><Game><DatabaseID>1", "<Files><File>", "<Mame><MameFile>")
	f.Fuzz(func(t *testing.T, metadata, files, mame string) {
		zr := openZip(t, buildZip(t,
			zipMember{name: metadataFile, body: metadata},
			zipMember{name: filesFile, body: files},
			zipMember{name: mameFile, body: mame},
		))
		w := testWants()
		cat := newCatalog()
		if got, err := readFiles(t.Context(), zr, w); err == nil {
			cat.files = got
		}
		_ = readMetadata(t.Context(), zr, w, cat)
		_, _ = readMame(t.Context(), zr, w.sets)
		for k, ids := range cat.names {
			for _, id := range ids {
				assert.Contains(t, cat.games, id, k)
			}
		}
	})
}

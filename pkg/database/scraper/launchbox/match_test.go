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
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gameSlug(title string) string {
	return slug(slugs.MediaTypeGame, title)
}

// matchCatalog has one game per way of matching, and a name two games share.
func matchCatalog() *catalog {
	c := newCatalog()
	for id, name := range map[int64]string{1: "Name Game", 2: "Alt Game", 3: "Files Game", 4: "Twin", 5: "Twin"} {
		c.games[id] = &game{id: id, rec: gameRec{Name: name}}
	}
	c.names[key(platformNES, gameSlug("Name Game"))] = []int64{1}
	c.names[key(platformNES, gameSlug("Files Game"))] = []int64{3}
	c.names[key(platformNES, gameSlug("Twin"))] = []int64{4, 5}
	c.alts[key(platformNES, gameSlug("Other Name"))] = []int64{2}
	c.alts[key(platformNES, gameSlug("Twin"))] = []int64{2}
	c.files[key(platformNES, "dump")] = "Files Game (USA)"
	return c
}

func TestMatchOrder(t *testing.T) {
	t.Parallel()
	c := matchCatalog()
	tests := []struct {
		name   string
		target target
		want   int64
	}{
		{name: "by name", target: target{slug: gameSlug("Name Game"), stems: []string{"dump"}}, want: 1},
		{name: "by alternate name", target: target{slug: gameSlug("Other Name")}, want: 2},
		{name: "an ambiguous name falls through to the alternate", target: target{slug: gameSlug("Twin")}, want: 2},
		{name: "by Files.xml", target: target{slug: gameSlug("Nothing"), stems: []string{"dump"}}, want: 3},
		{name: "by Files.xml with no title", target: target{stems: []string{"dump"}}, want: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.target.platforms = []string{platformNES}
			tt.target.mediaType = slugs.MediaTypeGame
			g, ok := c.match(&tt.target)
			require.True(t, ok)
			assert.Equal(t, tt.want, g.id)
		})
	}
}

func TestMatchNothingAlone(t *testing.T) {
	t.Parallel()
	c := matchCatalog()
	delete(c.alts, key(platformNES, gameSlug("Twin")))
	for _, tgt := range []target{
		{slug: gameSlug("Twin"), platforms: []string{platformNES}},
		{slug: gameSlug("Nothing"), stems: []string{"other"}, platforms: []string{platformNES}},
		{slug: gameSlug("Name Game"), platforms: []string{platformArcade}},
		{slug: gameSlug("Name Game")},
	} {
		_, ok := c.match(&tgt)
		assert.False(t, ok, "%+v", tgt)
	}
}

func TestMatchTriesPlatformsInOrder(t *testing.T) {
	t.Parallel()
	c := newCatalog()
	c.games[1] = &game{id: 1}
	c.games[2] = &game{id: 2}
	c.names[key("Nintendo 64", gameSlug("Same"))] = []int64{1}
	c.names[key("Nintendo 64DD", gameSlug("Same"))] = []int64{2}
	g, ok := c.match(&target{slug: gameSlug("Same"), platforms: []string{"Nintendo 64", "Nintendo 64DD"}})
	require.True(t, ok)
	assert.Equal(t, int64(1), g.id)
}

func TestSluggerSlugsOncePerMediaType(t *testing.T) {
	t.Parallel()
	s := newSlugger()
	s.add(platformNES, slugs.MediaTypeGame)
	s.add(platformNES, slugs.MediaTypeGame)
	assert.Equal(t, []string{gameSlug("Super Mario Bros.")}, s.slugs(platformNES, "Super Mario Bros."))
	assert.Empty(t, s.slugs("Unknown", "Super Mario Bros."))
	assert.Empty(t, s.slugs(platformNES, ""))
}

func TestTitleSlugsKeepASuppliedTitle(t *testing.T) {
	t.Parallel()
	got := titleSlugs(nil, slugs.MediaTypeGame, "Agar.io")
	require.Len(t, got, 2, "filename parsing drops the .io")
	assert.Contains(t, got, slugs.Slugify(slugs.MediaTypeGame, "Agar.io"), "a launcher's title is slugged as it is")
	assert.Contains(t, got, gameSlug("Agar.io"))
}

func TestFileStem(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "super mario bros. (usa)", fileStem("/roms/NES/Super Mario Bros. (USA).nes"))
	assert.Equal(t, "sf2", fileStem("C:/roms/mame/SF2.ZIP"))
	assert.Equal(t, "rockman (japan)", fileStem(sourceRow(t, "NES", "Rockman (Japan).nes")))
}

func sourceRow(t *testing.T, segments ...string) string {
	t.Helper()
	p, err := virtualpath.CreateVirtualPathSegments(platforms.SourceScheme, "sd", segments)
	require.NoError(t, err)
	return p
}

func TestRowFileNameDecodesSourcePaths(t *testing.T) {
	t.Parallel()
	p := sourceRow(t, "NES", "Rockman (Japan).nes")
	require.NotContains(t, p, "(", "the stored path is escaped")
	assert.Equal(t, "Rockman (Japan).nes", rowFileName(p))
	assert.Equal(t, []tags.TagValue{tags.TagRegionJP}, rowRegions(rowFileName(p)))
	assert.Equal(t, "Game.nes", rowFileName("/roms/NES/Game.nes"))
}

func TestSetNameFromSourcePath(t *testing.T) {
	t.Parallel()
	r := &run{}
	name, archive := r.setName(sourceRow(t, "arcade", "sf2.zip"))
	assert.Equal(t, "sf2", name)
	assert.True(t, archive)
}

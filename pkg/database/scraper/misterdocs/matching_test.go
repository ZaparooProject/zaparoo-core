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

package misterdocs

import (
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testSystemIndex() systemIndex {
	return newSystemIndex(
		[]database.TitleWithSystem{
			{DBID: 10, Slug: "game", Name: "The Game", SystemID: "SNES"},
			{DBID: 20, Slug: "other", Name: "Other", SystemID: "SNES"},
		},
		[]database.MediaWithFullPath{
			{DBID: 100, MediaTitleDBID: 10, Path: "/games/SNES/Game (USA).sfc"},
			{DBID: 200, MediaTitleDBID: 20, Path: "/games/SNES/Other.sfc"},
		},
	)
}

// buildValidWrites builds the writes for records against testSystemIndex and
// checks every one against the tag vocabulary.
func buildValidWrites(t testing.TB, records []sourceRecords, runID string) matchResult {
	t.Helper()
	matched := buildPendingWrites(
		testSystemIndex(), records, scraper.ScrapeOptions{RunID: runID}, &scraper.UnmappedValues{},
	)
	for _, target := range matched.Targets {
		scrapertest.RequireValidWrite(t, target.Write)
	}
	return matched
}

func titleTagValues(write *database.ScrapeWrite, tagType tags.TagType) []string {
	var values []string
	for _, tag := range write.TitleTags {
		if tag.Type == string(tagType) {
			values = append(values, tag.Tag)
		}
	}
	return values
}

func TestBuildPendingWrites_StoresEachPackUnderItsOwnImageType(t *testing.T) {
	t.Parallel()

	boxPath := filepath.Join("docs", "SNES", "Artwork", "Game.jpg")
	screenPath := filepath.Join("docs", "SNES", "Screenshots", "Game.png")
	titlePath := filepath.Join("docs", "SNES", "Titles", "Game.png")
	record := func(path string) []artworkRecord {
		return []artworkRecord{{Name: "Game (USA)", Key: "Game", ImagePath: path}}
	}
	matched := buildValidWrites(t, []sourceRecords{
		{Image: tags.TagPropertyImageBoxart, Artwork: record(boxPath)},
		{Image: tags.TagPropertyImageScreenshot, Artwork: record(screenPath)},
		{Image: tags.TagPropertyImageTitleshot, Artwork: record(titlePath)},
	}, "")

	require.Len(t, matched.Targets, 1)
	assert.Equal(t, matchStats{Processed: 3, Matched: 3}, matched.Stats)
	got := make(map[string]string)
	for _, prop := range matched.Targets[0].Write.MediaProps {
		got[prop.TypeTag] = prop.Text
	}
	assert.Equal(t, map[string]string{
		tags.PropertyTypeTag(tags.TagPropertyImageBoxart):     filepath.ToSlash(boxPath),
		tags.PropertyTypeTag(tags.TagPropertyImageScreenshot): filepath.ToSlash(screenPath),
		tags.PropertyTypeTag(tags.TagPropertyImageTitleshot):  filepath.ToSlash(titlePath),
	}, got)
}

func TestBuildPendingWrites_MarksFillMissingWrites(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{Artwork: []artworkRecord{{
		Name: "Game (USA)", Key: "Game", ImagePath: filepath.Join("docs", "SNES", "Artwork", "Game.jpg"),
	}}}}
	filled := buildPendingWrites(
		testSystemIndex(), records, scraper.ScrapeOptions{FillMissing: true}, &scraper.UnmappedValues{},
	)
	require.Len(t, filled.Targets, 1)
	assert.True(t, filled.Targets[0].Write.FillMissing, "an index-triggered run never replaces existing art")

	manual := buildValidWrites(t, records, "")
	require.Len(t, manual.Targets, 1)
	assert.False(t, manual.Targets[0].Write.FillMissing)
}

func TestBuildPendingWrites_MapsExactArtworkMetadataAndManual(t *testing.T) {
	t.Parallel()

	artPath := filepath.Join("docs", "SNES", "Artwork", "Game.jpg")
	manualPath := filepath.Join("docs", "SNES", "Manuals", "Game, The.pdf")
	records := []sourceRecords{{
		Artwork: []artworkRecord{{Name: "Game (USA)", Key: "Game", ImagePath: artPath}},
		GameInfo: map[string]gameInfoRecord{
			"Game": {Year: "1994", Genre: "Platform", Developer: "Studio", Players: "1-4"},
		},
		Synopsis: map[string]string{"Game": "A &amp; B\n adventure"},
		Manuals:  []string{manualPath},
	}}

	matched := buildValidWrites(t, records, "run-1")
	targets, stats, found := matched.Targets, matched.Stats, matched.Found
	require.Len(t, targets, 1)
	assert.Equal(t, matchStats{Processed: 2, Matched: 2}, stats)
	assert.Contains(t, found, filepath.Clean(artPath))
	assert.Contains(t, found, filepath.Clean(manualPath))

	write := targets[0].Write
	require.Len(t, write.MediaProps, 1)
	assert.Equal(t, tags.PropertyTypeTag(tags.TagPropertyImageBoxart), write.MediaProps[0].TypeTag)
	assert.Equal(t, filepath.ToSlash(artPath), write.MediaProps[0].Text)

	props := make(map[string]database.MediaProperty)
	for _, prop := range write.TitleProps {
		props[prop.TypeTag] = prop
	}
	assert.Equal(t, filepath.ToSlash(manualPath), props[tags.PropertyTypeTag(tags.TagPropertyManual)].Text)
	assert.Equal(t, "A & B adventure", props[tags.PropertyTypeTag(tags.TagPropertyDescription)].Text)

	tagValues := make(map[string]string)
	for _, tag := range write.TitleTags {
		tagValues[tag.Type] = tag.Tag
	}
	assert.Equal(t, "1994", tagValues[string(tags.TagTypeYear)])
	assert.Equal(t, "4", tagValues[string(tags.TagTypePlayers)])
	assert.Equal(t, []string{"action", "action:platformer"}, titleTagValues(write, tags.TagTypeGenre))
	assert.Equal(t, "studio", tagValues[string(tags.TagTypeDeveloper)])
	assert.Contains(t, write.TitleTags, database.TagInfo{
		Type: string(tags.TagTypeDeveloper), Tag: "studio", Label: "Studio",
	})
	// A run over whole systems never reads a run marker back, so it writes none.
	assert.NotContains(t, write.MediaTags, scraper.RunTagInfo(scraperID, "run-1"))
	assert.Equal(t, scraperID, write.TagSource)
}

func TestBuildPendingWrites_FailedGameInfoClaimsNoTags(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork: []artworkRecord{{
			Name: "Game (USA)", Key: "Game", ImagePath: filepath.Join("docs", "SNES", "Artwork", "Game.jpg"),
		}},
		GameInfoFailed: true,
	}}

	matched := buildValidWrites(t, records, "")
	require.Len(t, matched.Targets, 1)
	assert.Empty(t, matched.Targets[0].Write.TagSource,
		"a pack whose gameinfo failed to load must not withdraw the tags it gave before")
}

func TestBuildPendingWrites_SkipImagesStagesMetadataOnly(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork: []artworkRecord{{
			Name: "Game (USA)", Key: "Game", ImagePath: filepath.Join("docs", "SNES", "Artwork", "Game.jpg"),
		}},
		GameInfo: map[string]gameInfoRecord{"Game": {Year: "1994", Developer: "Studio"}},
		Synopsis: map[string]string{"Game": "An adventure"},
		Manuals:  []string{filepath.Join("docs", "SNES", "Manuals", "Game.pdf")},
	}}

	matched := buildPendingWrites(
		testSystemIndex(), records, scraper.ScrapeOptions{SkipImages: true}, &scraper.UnmappedValues{},
	)
	require.Len(t, matched.Targets, 1)
	write := matched.Targets[0].Write
	scrapertest.RequireValidWrite(t, write)
	assert.True(t, write.SkipImages)
	assert.Empty(t, write.MediaProps)
	require.Len(t, write.TitleProps, 1, "only the description is kept")
	assert.Equal(t, tags.PropertyTypeTag(tags.TagPropertyDescription), write.TitleProps[0].TypeTag)
	assert.Equal(t, []string{"1994"}, titleTagValues(write, tags.TagTypeYear))
	assert.Equal(t, []string{"studio"}, titleTagValues(write, tags.TagTypeDeveloper))
	assert.Equal(t, matchStats{Processed: 2, Matched: 1, Skipped: 1}, matched.Stats,
		"the manual is counted as skipped")
}

func TestBuildPendingWrites_MarksOnlyScopedRuns(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{Artwork: []artworkRecord{{
		Name: "Game (USA)", Key: "Game", ImagePath: filepath.Join("docs", "SNES", "Artwork", "Game.jpg"),
	}}}}
	scoped := buildPendingWrites(
		testSystemIndex(), records,
		scraper.ScrapeOptions{RunID: "run-1", Scope: &database.ScrapeScope{}}, &scraper.UnmappedValues{},
	)
	require.Len(t, scoped.Targets, 1)
	// A scoped force run resumes from its markers (scraper.LoadScopedSelection).
	assert.Contains(t, scoped.Targets[0].Write.MediaTags, scraper.RunTagInfo(scraperID, "run-1"))
}

func TestBuildPendingWrites_SkipsDuplicateArtworkForMedia(t *testing.T) {
	t.Parallel()

	firstPath := filepath.Join("docs", "SNES", "Artwork", "Game.jpg")
	secondPath := filepath.Join("docs", "SNES", "Artwork", "Game.png")
	records := []sourceRecords{{Artwork: []artworkRecord{
		{Name: "Game (USA)", Key: "Game", ImagePath: firstPath},
		{Name: "Game (USA)", Key: "Game", ImagePath: secondPath},
	}}}

	matched := buildValidWrites(t, records, "")
	targets, stats := matched.Targets, matched.Stats
	require.Len(t, targets, 1)
	assert.Equal(t, matchStats{Processed: 2, Matched: 1, Skipped: 1}, stats)
	require.Len(t, targets[0].Write.MediaProps, 1)
	assert.Equal(t, filepath.ToSlash(firstPath), targets[0].Write.MediaProps[0].Text)
}

func TestMatchArtwork_UsesUniqueTitleFallbackAtTitleScope(t *testing.T) {
	t.Parallel()

	record := artworkRecord{Name: "The Game", Key: "Game", ImagePath: "Game.jpg", SlugUnique: true}
	media, title, exact := matchArtwork(testSystemIndex(), record)
	require.NotNil(t, media)
	require.NotNil(t, title)
	assert.False(t, exact)
	assert.Equal(t, int64(10), title.DBID)
}

func TestMatchArtwork_DisambiguatesSharedMediaBaseByTitleSlug(t *testing.T) {
	t.Parallel()

	idx := newSystemIndex(
		[]database.TitleWithSystem{
			{DBID: 10, Slug: "game", Name: "Game"},
			{DBID: 20, Slug: "other", Name: "Other"},
		},
		[]database.MediaWithFullPath{
			{DBID: 100, MediaTitleDBID: 10, Path: filepath.Join("games", "Game.sfc")},
			{DBID: 200, MediaTitleDBID: 20, Path: filepath.Join("games", "Game.zip")},
		},
	)

	media, title, exact := matchArtwork(idx, artworkRecord{Name: "Game"})
	require.NotNil(t, media)
	require.NotNil(t, title)
	assert.Equal(t, int64(100), media.DBID)
	assert.Equal(t, int64(10), title.DBID)
	assert.True(t, exact)
}

func TestMatchArtwork_RejectsAmbiguousSharedMediaBase(t *testing.T) {
	t.Parallel()

	idx := newSystemIndex(
		[]database.TitleWithSystem{
			{DBID: 10, Slug: "game", Name: "Game"},
			{DBID: 20, Slug: "game", Name: "Game"},
		},
		[]database.MediaWithFullPath{
			{DBID: 100, MediaTitleDBID: 10, Path: filepath.Join("games", "Game.sfc")},
			{DBID: 200, MediaTitleDBID: 20, Path: filepath.Join("games", "Game.zip")},
		},
	)

	media, title, exact := matchArtwork(idx, artworkRecord{Name: "Game"})
	assert.Nil(t, media)
	assert.Nil(t, title)
	assert.False(t, exact)
}

func TestMatchArtwork_TitleFallbackPrefersPresentMedia(t *testing.T) {
	t.Parallel()

	idx := newSystemIndex(
		[]database.TitleWithSystem{{DBID: 10, Slug: "game", Name: "Game"}},
		[]database.MediaWithFullPath{
			{DBID: 100, MediaTitleDBID: 10, Path: "Missing.sfc", IsMissing: true},
			{DBID: 200, MediaTitleDBID: 10, Path: "Present.sfc"},
		},
	)

	media, title, exact := matchArtwork(idx, artworkRecord{Name: "Game", SlugUnique: true})
	require.NotNil(t, media)
	require.NotNil(t, title)
	assert.Equal(t, int64(200), media.DBID)
	assert.False(t, exact)
}

func TestMatchManualTitle_RejectsUnknown(t *testing.T) {
	t.Parallel()

	assert.Nil(t, matchManualTitle(testSystemIndex(), "System Manual.pdf"))
}

func TestMatchManualTitle_SharedSlugUsesUniqueNormalizedName(t *testing.T) {
	t.Parallel()

	unique := newSystemIndex([]database.TitleWithSystem{
		{DBID: 10, Slug: "game", Name: "Game"},
		{DBID: 20, Slug: "game", Name: "Game II"},
	}, nil)
	matched := matchManualTitle(unique, "Game.pdf")
	require.NotNil(t, matched)
	assert.Equal(t, int64(10), matched.DBID)

	ambiguous := newSystemIndex([]database.TitleWithSystem{
		{DBID: 10, Slug: "game", Name: "Game"},
		{DBID: 20, Slug: "game", Name: "Game"},
	}, nil)
	assert.Nil(t, matchManualTitle(ambiguous, "Game.pdf"))
}

func TestNormalizedYear(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "1994", normalizedYear("1994-01-01"))
	assert.Empty(t, normalizedYear("unknown"))
}

func TestMatchArtwork_ResolvesArcadeBySetName(t *testing.T) {
	t.Parallel()

	idx := newSystemIndex(
		[]database.TitleWithSystem{{DBID: 10, Slug: "streetfighteralpha3", Name: "Street Fighter Alpha 3"}},
		[]database.MediaWithFullPath{{
			DBID: 100, MediaTitleDBID: 10, Path: "/games/_Arcade/Street Fighter Alpha 3.mra",
		}},
	)
	idx.mediaBySetName["sfa3"] = []database.MediaWithFullPath{{
		DBID: 100, MediaTitleDBID: 10, Path: "/games/_Arcade/Street Fighter Alpha 3.mra",
	}}

	media, title, exact := matchArtwork(idx, artworkRecord{Name: "SFA3", Key: "sfa3", ImagePath: "sfa3.jpg"})
	require.NotNil(t, media)
	require.NotNil(t, title)
	assert.True(t, exact)
	assert.Equal(t, int64(100), media.DBID)
}

func TestMatchArtwork_ResolvesTrailingTagOnlyWhenItIsAKey(t *testing.T) {
	t.Parallel()

	idx := newSystemIndex(
		[]database.TitleWithSystem{
			{DBID: 10, Slug: "shocktroopers", Name: "Shock Troopers"},
			{DBID: 20, Slug: "sonicthehedgehog", Name: "Sonic The Hedgehog"},
		},
		[]database.MediaWithFullPath{
			{DBID: 100, MediaTitleDBID: 10, Path: "/games/NEOGEO/Shock Troopers (set 1) (shocktro).zip"},
			{DBID: 200, MediaTitleDBID: 20, Path: "/games/Genesis/Sonic The Hedgehog (USA, Europe).md"},
		},
	)

	media, title, exact := matchArtwork(idx, artworkRecord{Name: "shocktro", Key: "shocktro", ImagePath: "x.jpg"})
	require.NotNil(t, media)
	require.NotNil(t, title)
	assert.True(t, exact)
	assert.Equal(t, int64(100), media.DBID)

	// A region tag is a trailing tag too, but no pack key is a region, so it
	// must never fire; with no unique bare title either, nothing matches.
	media, title, _ = matchArtwork(idx, artworkRecord{
		Name: "Sonic The Hedgehog 2 (USA, Europe)", Key: "Sonic The Hedgehog 2 (USA, Europe)", ImagePath: "y.jpg",
	})
	assert.Nil(t, media)
	assert.Nil(t, title)
}

func TestMatchArtwork_RefusesTitleFallbackForNonUniqueSlug(t *testing.T) {
	t.Parallel()

	record := artworkRecord{Name: "The Game", Key: "Game", ImagePath: "Game.jpg", SlugUnique: false}
	media, title, exact := matchArtwork(testSystemIndex(), record)
	assert.Nil(t, media)
	assert.Nil(t, title)
	assert.False(t, exact)
}

func TestBuildPendingWrites_WritesMetadataWithoutImage(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork:  []artworkRecord{{Name: "Game (USA)", Key: "Game (USA)"}},
		GameInfo: map[string]gameInfoRecord{"Game (USA)": {Year: "1994", Genre: "Platform"}},
		Synopsis: map[string]string{"Game (USA)": "Details without a box."},
	}}

	matched := buildValidWrites(t, records, "")
	targets, stats, found := matched.Targets, matched.Stats, matched.Found
	require.Len(t, targets, 1)
	assert.Equal(t, matchStats{Processed: 1, Matched: 1}, stats)
	assert.Empty(t, found)
	write := targets[0].Write
	assert.Empty(t, write.MediaProps)
	require.Len(t, write.TitleProps, 1)
	assert.Equal(t, tags.PropertyTypeTag(tags.TagPropertyDescription), write.TitleProps[0].TypeTag)
	tagValues := make(map[string]string, len(write.TitleTags))
	for _, tag := range write.TitleTags {
		tagValues[tag.Type] = tag.Tag
	}
	assert.Equal(t, "1994", tagValues[string(tags.TagTypeYear)])
}

func TestTrailingParenTag(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "shocktro", trailingParenTag("shock troopers (set 1) (shocktro)"))
	assert.Equal(t, "usa, europe", trailingParenTag("Sonic (USA, Europe)"))
	assert.Empty(t, trailingParenTag("plain name"))
	assert.Empty(t, trailingParenTag("(unbalanced"))
	assert.Empty(t, trailingParenTag("unbalanced)"))
}

func TestBuildPendingWrites_FirstRecordWinsTitleMetadata(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork: []artworkRecord{
			{Name: "Game (USA)", Key: "Game", ImagePath: filepath.Join("docs", "SNES", "Artwork", "Game.jpg")},
			{Name: "Game (USA) (Demo)", Key: "Game (USA) (Demo)", SlugUnique: true},
		},
		GameInfo: map[string]gameInfoRecord{
			"Game":              {Year: "1994", Genre: "Platform"},
			"Game (USA) (Demo)": {Year: "1993", Genre: "Demo"},
		},
		Synopsis: map[string]string{"Game": "Full release.", "Game (USA) (Demo)": "Demo disc."},
	}}

	matched := buildValidWrites(t, records, "")
	targets, stats := matched.Targets, matched.Stats
	require.Len(t, targets, 1)
	assert.Equal(t, matchStats{Processed: 2, Matched: 2}, stats)
	tagValues := make(map[string]string, len(targets[0].Write.TitleTags))
	for _, tag := range targets[0].Write.TitleTags {
		tagValues[tag.Type] = tag.Tag
	}
	assert.Equal(t, "1994", tagValues[string(tags.TagTypeYear)])
	assert.Equal(t, []string{"action", "action:platformer"}, titleTagValues(targets[0].Write, tags.TagTypeGenre),
		"a later record must not add its genre to the title")
	require.Len(t, targets[0].Write.TitleProps, 1)
	assert.Equal(t, "Full release.", targets[0].Write.TitleProps[0].Text)
}

// TestBuildPendingWrites_GenreHierarchyMapsBothLevels covers the pack's
// "/"-separated genre hierarchy: each level maps onto the vocabulary, so a
// vertical shoot'em up is both shmup:v and shmup, with no label on either.
func TestBuildPendingWrites_GenreHierarchyMapsBothLevels(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork: []artworkRecord{{Name: "Game (USA)", Key: "Game"}},
		GameInfo: map[string]gameInfoRecord{
			"Game": {Genre: "Shoot'em Up / Vertical/Shoot'em Up", Year: "1991"},
		},
	}}

	matched := buildValidWrites(t, records, "")
	require.Len(t, matched.Targets, 1)
	write := matched.Targets[0].Write
	assert.Equal(t, []string{"shmup", "shmup:v"}, titleTagValues(write, tags.TagTypeGenre))
	for _, tag := range write.TitleTags {
		assert.Emptyf(t, tag.Label, "closed-type tag %s:%s carries a label", tag.Type, tag.Tag)
	}
}

func TestBuildPendingWrites_GenreTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		genre string
		want  []string
	}{
		{genre: "Platform", want: []string{"action", "action:platformer"}},
		{genre: "Sports / Football (Soccer)/Sports", want: []string{"sports", "sports:soccer"}},
		{genre: "Mahjong/Asiatic board game", want: []string{"board", "board:mahjong"}},
		{genre: "Racing, Driving/Racing TPV", want: []string{"racing"}},
		{genre: "Action/Platform / Run & Jump/Platform", want: []string{"action", "action:platformer"}},
		{genre: "Casino/Casino / Slot machine", want: []string{"parlor", "parlor:jackpot"}},
		{genre: "Educational", want: []string{"notagame", "notagame:educational"}},
		{genre: "Demo", want: []string{"notagame", "notagame:demoscene"}},
		{genre: "Various/Compilation"},
	}
	for _, tt := range tests {
		t.Run(tt.genre, func(t *testing.T) {
			t.Parallel()
			records := []sourceRecords{{
				Artwork:  []artworkRecord{{Name: "Game (USA)", Key: "Game"}},
				GameInfo: map[string]gameInfoRecord{"Game": {Genre: tt.genre, Year: "1990"}},
			}}
			matched := buildValidWrites(t, records, "")
			require.Len(t, matched.Targets, 1)
			assert.Equal(t, tt.want, titleTagValues(matched.Targets[0].Write, tags.TagTypeGenre))
		})
	}
}

// A pack value with no mapping is dropped rather than written, since the
// write path would refuse it, and noted so the table can grow.
func TestBuildPendingWrites_UnmappedValuesDroppedAndNoted(t *testing.T) {
	t.Parallel()

	records := []sourceRecords{{
		Artwork: []artworkRecord{{Name: "Game (USA)", Key: "Game"}},
		GameInfo: map[string]gameInfoRecord{
			"Game": {Genre: "Gardening/Platform", Players: "1-128", Year: "1850", Developer: "Studio"},
		},
	}}

	unmapped := &scraper.UnmappedValues{}
	matched := buildPendingWrites(testSystemIndex(), records, scraper.ScrapeOptions{}, unmapped)
	require.Len(t, matched.Targets, 1)
	write := matched.Targets[0].Write
	scrapertest.RequireValidWrite(t, write)
	assert.Equal(t, []string{"action", "action:platformer"}, titleTagValues(write, tags.TagTypeGenre))
	assert.Empty(t, titleTagValues(write, tags.TagTypePlayers))
	assert.Empty(t, titleTagValues(write, tags.TagTypeYear))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeGenre))
	assert.Equal(t, 1, unmapped.Count(tags.TagTypePlayers))
}

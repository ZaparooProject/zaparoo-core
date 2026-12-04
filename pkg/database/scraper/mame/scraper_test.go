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

package mame

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the scraper against the embedded catalog, or a stand-in
// for it, and a real media database indexed through the production scan
// pipeline.

// absPath returns an absolute path in the slash form the index stores. On
// Windows that needs a drive, or a scope on the path is rejected as relative.
func absPath(parts ...string) string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	root := filepath.VolumeName(wd) + string(filepath.Separator)
	return filepath.ToSlash(filepath.Join(append([]string{root}, parts...)...))
}

func rom(parts ...string) string {
	return absPath(append([]string{"roms", "arcade"}, parts...)...)
}

func newLibrary(t *testing.T) *mediadb.MediaDB {
	t.Helper()
	db, cleanup := testhelpers.NewInMemoryMediaDB(t)
	t.Cleanup(cleanup)
	return db
}

func collect(t *testing.T, ch <-chan scraper.ScrapeUpdate) scraper.ScrapeUpdate {
	t.Helper()
	var last scraper.ScrapeUpdate
	for update := range ch {
		last = update
	}
	require.True(t, last.Done)
	return last
}

func runWith(
	t *testing.T, s *platforms.Scraper, db database.MediaDBI, fs afero.Fs, opts scraper.ScrapeOptions,
) scraper.ScrapeUpdate {
	t.Helper()
	ch := make(chan scraper.ScrapeUpdate, 32)
	require.NoError(t, s.Scrape(
		context.Background(), nil, nil, fs, &database.Database{MediaDB: db}, opts, nil, ch,
	))
	last := collect(t, ch)
	require.NoError(t, last.FatalErr)
	return last
}

func runScraper(
	t *testing.T, db database.MediaDBI, fs afero.Fs, cache SetNameCache, opts scraper.ScrapeOptions,
) scraper.ScrapeUpdate {
	t.Helper()
	s := NewPlatformScraper(cache)
	return runWith(t, &s, db, fs, opts)
}

// fakeCatalog stands in for the embedded catalog.
func fakeCatalog(details map[string]arcadenames.Details) loadDetails {
	return func() (map[string]arcadenames.Details, string, error) {
		return details, "test", nil
	}
}

// library reads back what the scraper stored.
type library struct {
	t     *testing.T
	db    *mediadb.MediaDB
	media map[string]database.MediaWithFullPath
}

func read(t *testing.T, db *mediadb.MediaDB) *library {
	t.Helper()
	rows, err := db.GetMediaBySystemID(systemdefs.SystemArcade)
	require.NoError(t, err)
	lib := &library{t: t, db: db, media: make(map[string]database.MediaWithFullPath, len(rows))}
	for i := range rows {
		lib.media[rows[i].Path] = rows[i]
	}
	return lib
}

func (l *library) row(path string) database.MediaWithFullPath {
	l.t.Helper()
	row, ok := l.media[path]
	require.True(l.t, ok, "%s is not indexed", path)
	return row
}

func values(infos []database.TagInfo, tagType tags.TagType) []string {
	var out []string
	for i := range infos {
		if infos[i].Type == string(tagType) {
			out = append(out, infos[i].Tag)
		}
	}
	slices.Sort(out)
	return out
}

func tagStrings(infos []database.TagInfo) []string {
	out := make([]string, 0, len(infos))
	for i := range infos {
		out = append(out, infos[i].Type+":"+infos[i].Tag)
	}
	return out
}

// title returns the title-level tags of the title a path belongs to.
func (l *library) title(path string, tagType tags.TagType) []string {
	l.t.Helper()
	infos, err := l.db.GetMediaTitleTagsByMediaTitleDBID(context.Background(), l.row(path).MediaTitleDBID)
	require.NoError(l.t, err)
	return values(infos, tagType)
}

// file returns the media-level tags of a path.
func (l *library) file(path string, tagType tags.TagType) []string {
	l.t.Helper()
	row := l.row(path)
	byMedia, err := l.db.GetMediaTagsByMediaDBIDs(context.Background(), []int64{row.DBID})
	require.NoError(l.t, err)
	return values(byMedia[row.DBID], tagType)
}

// scraped reports whether a path carries the scraper's sentinel.
func (l *library) scraped(path string) bool {
	l.t.Helper()
	sentinel := scraper.SentinelTagInfo(scraperID)
	return slices.Contains(l.file(path, tags.TagType(sentinel.Type)), sentinel.Tag)
}

func (l *library) setName(path string) string {
	l.t.Helper()
	row := l.row(path)
	props, err := l.db.GetMediaPropertiesByMediaDBIDs(context.Background(), []int64{row.DBID})
	require.NoError(l.t, err)
	for _, prop := range props[row.DBID] {
		if prop.TypeTag == tags.PropertyTypeTag(tags.TagPropertyMAMESetName) {
			return prop.Text
		}
	}
	return ""
}

func TestScraperFillsInAfterEveryIndexOnArcadeSystems(t *testing.T) {
	t.Parallel()
	s := NewPlatformScraper(nil)
	assert.Equal(t, ID, s.ID)
	assert.True(t, s.SupportsFillMissing)
	assert.True(t, s.AutoScrapeAllLaunchers)
	assert.Equal(t, scraper.AutoOrderReference, s.AutoScrapeOrder)
	assert.Contains(t, s.SupportedSystemIDs, systemdefs.SystemArcade)
	assert.NotContains(t, s.SupportedSystemIDs, systemdefs.SystemSNES)
	assert.True(t, slices.IsSorted(s.SupportedSystemIDs))
	for _, id := range s.SupportedSystemIDs {
		assert.True(t, arcadenames.IsArcadeSystem(id), id)
	}
}

func TestScrapeDescribesArcadeArchivesBySetName(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	tenYard := rom("10yard.zip")
	galaga := rom("galaga.7z")
	outrun := rom("outrun.zip")
	unlisted := rom("notamameset.zip")
	readme := rom("readme.txt")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, tenYard, galaga, outrun, unlisted, readme)

	last := runScraper(t, db, nil, nil, scraper.ScrapeOptions{})
	assert.Equal(t, 3, last.Matched)

	lib := read(t, db)
	assert.Equal(t, "10yard", lib.setName(tenYard))
	assert.Empty(t, lib.file(tenYard, tags.TagTypeMameParent), "a parent set has no parent")
	assert.Equal(t, []string{"good"}, lib.file(tenYard, tags.TagTypeMameStatus))
	assert.Equal(t, []string{"2"}, lib.title(tenYard, tags.TagTypePlayers))
	assert.Equal(t, []string{"buttons:2", "joystick:8"}, lib.title(tenYard, tags.TagTypeInput))
	assert.Empty(t, lib.title(tenYard, tags.TagTypeSearch), "a horizontal screen is not tagged")

	assert.Equal(t, []string{"buttons:1", "joystick:2h"}, lib.title(galaga, tags.TagTypeInput))
	assert.Equal(t, []string{"tate:cw"}, lib.title(galaga, tags.TagTypeSearch))

	assert.Equal(t, []string{"1"}, lib.title(outrun, tags.TagTypePlayers))
	assert.Equal(t, []string{"buttons:1", "paddle", "pedals:1"}, lib.title(outrun, tags.TagTypeInput))

	assert.False(t, lib.scraped(unlisted))
	assert.Empty(t, lib.title(unlisted, tags.TagTypePlayers))
}

func TestScrapeTagsACloneWithItsParent(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	clone := rom("10yardj.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, clone)

	runScraper(t, db, nil, nil, scraper.ScrapeOptions{})

	lib := read(t, db)
	assert.Equal(t, "10yardj", lib.setName(clone))
	assert.Equal(t, []string{"10yard"}, lib.file(clone, tags.TagTypeMameParent))
}

func TestScrapeTakesATitlesTagsFromItsParentSet(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	// The clone sorts first by path, but the parent describes the game.
	clone := rom("a", "10yardj.zip")
	parent := rom("b", "10yard.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, clone, parent)
	lib := read(t, db)
	require.Equal(t, lib.row(clone).MediaTitleDBID, lib.row(parent).MediaTitleDBID, "both sets are one title")

	s := newScraper(nil, fakeCatalog(map[string]arcadenames.Details{
		"10yard":  {Players: 2, Controls: []string{"joy:8"}, Status: "good"},
		"10yardj": {Parent: "10yard", Players: 1, Controls: []string{"joy:4"}, Status: "imperfect"},
	}))
	last := runWith(t, &s, db, nil, scraper.ScrapeOptions{})
	assert.Equal(t, 2, last.Matched)

	assert.Equal(t, []string{"2"}, lib.title(clone, tags.TagTypePlayers))
	assert.Equal(t, []string{"joystick:8"}, lib.title(clone, tags.TagTypeInput))
	assert.Equal(t, []string{"imperfect"}, lib.file(clone, tags.TagTypeMameStatus), "status stays with its set")
	assert.Equal(t, []string{"good"}, lib.file(parent, tags.TagTypeMameStatus))

	var claimers int
	require.NoError(t, db.UnsafeGetSQLDb().QueryRowContext(context.Background(),
		`SELECT COUNT(DISTINCT MediaDBID) FROM MediaTitleTagWriters WHERE MediaTitleDBID = ?`,
		lib.row(parent).MediaTitleDBID).Scan(&claimers))
	assert.Equal(t, 2, claimers, "each file claims the title's tags, so neither write withdraws them")

	runWith(t, &s, db, nil, scraper.ScrapeOptions{Force: true})
	assert.Equal(t, []string{"2"}, lib.title(parent, tags.TagTypePlayers))
	assert.Equal(t, []string{"joystick:8"}, lib.title(parent, tags.TagTypeInput))
}

func TestScrapeReadsADescriptorsSetNameAndLeavesOutDriverStatus(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	fs := afero.NewMemMapFs()
	cached := absPath("media", "fat", "_Arcade", "Ten Yard Fight (Japan).mra")
	onDisk := absPath("media", "fat", "_Arcade", "Versus Ten Yard Fight.mra")
	unreadable := absPath("media", "fat", "_Arcade", "Missing.mra")
	require.NoError(t, fs.MkdirAll(filepath.Dir(onDisk), 0o750))
	require.NoError(t, afero.WriteFile(fs, onDisk, []byte(
		"<misterromdescription><name>Vs</name><setname>vs10yard</setname>"+
			"<rom index=\"0\"><part>AAAA</part></rom></misterromdescription>"), 0o600))
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, cached, onDisk, unreadable)

	cache := func(path string) (string, bool) {
		if path == cached {
			return "10YardJ", true
		}
		return "", false
	}
	last := runScraper(t, db, fs, cache, scraper.ScrapeOptions{})
	assert.Equal(t, 2, last.Matched)

	lib := read(t, db)
	assert.Equal(t, "10yardj", lib.setName(cached), "the platform's cache answers without a file read")
	assert.Equal(t, "vs10yard", lib.setName(onDisk), "a cache miss reads the descriptor")
	assert.Equal(t, []string{"10yard"}, lib.file(onDisk, tags.TagTypeMameParent))
	assert.Equal(t, []string{"2"}, lib.title(onDisk, tags.TagTypePlayers))
	assert.Empty(t, lib.file(cached, tags.TagTypeMameStatus), "a core is not MAME's driver")
	assert.Empty(t, lib.file(onDisk, tags.TagTypeMameStatus), "a core is not MAME's driver")
	assert.False(t, lib.scraped(unreadable))
}

func TestFillMissingKeepsWhatAnEarlierSourceWrote(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	path := rom("galaga.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, path)
	lib := read(t, db)
	row := lib.row(path)
	require.NoError(t, db.UpsertMediaTitleTags(context.Background(), row.MediaTitleDBID, []database.TagInfo{
		{Type: string(tags.TagTypePlayers), Tag: "vs"},
	}))
	require.NoError(t, db.UpsertMediaTags(context.Background(), row.DBID, []database.TagInfo{
		{Type: string(tags.TagTypeMameStatus), Tag: string(tags.TagMameStatusImperfect)},
	}))

	runScraper(t, db, nil, nil, scraper.ScrapeOptions{FillMissing: true})

	assert.Equal(t, []string{"imperfect"}, lib.file(path, tags.TagTypeMameStatus),
		"a single-valued field is not replaced")
	assert.Equal(t, []string{"2", "vs"}, lib.title(path, tags.TagTypePlayers), "an additive field gains values")
	assert.Equal(t, []string{"tate:cw"}, lib.title(path, tags.TagTypeSearch), "an empty field is filled")
}

func TestFillMissingSkipsASystemUntilItsLibraryChanges(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	first := rom("galaga.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, first)

	opts := scraper.ScrapeOptions{FillMissing: true}
	assert.Equal(t, 1, runScraper(t, db, nil, nil, opts).Matched)
	assert.Equal(t, 0, runScraper(t, db, nil, nil, opts).Processed, "nothing changed, so nothing is read")

	second := rom("dkong.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, first, second)
	last := runScraper(t, db, nil, nil, opts)
	assert.Equal(t, 2, last.Processed, "an index that changed the system is scraped again")
	assert.Equal(t, []string{"tate:ccw"}, read(t, db).title(second, tags.TagTypeSearch))
}

// An ordinary run passes over rows it already wrote, so it must not record the
// system as complete: after newer data ships, the next fill-missing run would
// then skip the rows that still need it.
func TestOrdinaryRunLeavesTheNextFillMissingRunToReadEveryRow(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, rom("galaga.zip"))

	assert.Equal(t, 1, runScraper(t, db, nil, nil, scraper.ScrapeOptions{}).Matched)
	assert.Equal(t, 1, runScraper(t, db, nil, nil, scraper.ScrapeOptions{FillMissing: true}).Processed)
}

func TestOrdinaryRunSkipsWhatItAlreadyScraped(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, rom("galaga.zip"))

	assert.Equal(t, 1, runScraper(t, db, nil, nil, scraper.ScrapeOptions{}).Matched)
	assert.Equal(t, 0, runScraper(t, db, nil, nil, scraper.ScrapeOptions{}).Processed)
	assert.Equal(t, 1, runScraper(t, db, nil, nil, scraper.ScrapeOptions{Force: true}).Matched)
}

func TestScopedScrapeWritesOnlyTheSelectedFile(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	selected := rom("galaga.zip")
	other := rom("dkong.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, selected, other)

	lib := read(t, db)
	last := runScraper(t, db, nil, nil, scraper.ScrapeOptions{
		Scope: &database.ScrapeScope{
			SystemID: systemdefs.SystemArcade, Path: selected, MediaID: lib.row(selected).DBID,
		},
	})
	assert.Equal(t, 1, last.Matched)
	assert.True(t, lib.scraped(selected))
	assert.Equal(t, []string{"tate:cw"}, lib.title(selected, tags.TagTypeSearch))
	assert.False(t, lib.scraped(other))
	assert.Empty(t, lib.title(other, tags.TagTypeSearch))
}

func TestScrapeLeavesSystemsItDoesNotCoverAlone(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	snes := absPath("roms", "SNES", "galaga.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemSNES, snes)

	last := runScraper(t, db, nil, nil, scraper.ScrapeOptions{})
	assert.Equal(t, 0, last.Processed)
	rows, err := db.GetMediaBySystemID(systemdefs.SystemSNES)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	byMedia, err := db.GetMediaTagsByMediaDBIDs(context.Background(), []int64{rows[0].DBID})
	require.NoError(t, err)
	assert.Empty(t, values(byMedia[rows[0].DBID], tags.TagType(scraper.SentinelTagInfo(scraperID).Type)))
}

func TestScrapeReportsACatalogThatWillNotLoad(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, rom("galaga.zip"))

	broken := errors.New("corrupt")
	s := newScraper(nil, func() (map[string]arcadenames.Details, string, error) { return nil, "", broken })
	ch := make(chan scraper.ScrapeUpdate, 32)
	require.NoError(t, s.Scrape(context.Background(), nil, nil, nil, &database.Database{MediaDB: db},
		scraper.ScrapeOptions{}, nil, ch))
	require.ErrorIs(t, collect(t, ch).FatalErr, broken)
}

func TestScrapeStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	db := newLibrary(t)
	path := rom("galaga.zip")
	scantest.IndexMediaPaths(t, db, systemdefs.SystemArcade, path)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := NewPlatformScraper(nil)
	ch := make(chan scraper.ScrapeUpdate, 32)
	require.NoError(t, s.Scrape(ctx, nil, nil, nil, &database.Database{MediaDB: db}, scraper.ScrapeOptions{}, nil, ch))
	require.ErrorIs(t, collect(t, ch).FatalErr, context.Canceled)
	assert.False(t, read(t, db).scraped(path))
}

func TestScrapeRefusesFillMissingWithForce(t *testing.T) {
	t.Parallel()
	s := NewPlatformScraper(nil)
	err := s.Scrape(context.Background(), nil, nil, nil, &database.Database{MediaDB: newLibrary(t)},
		scraper.ScrapeOptions{FillMissing: true, Force: true}, nil, make(chan scraper.ScrapeUpdate, 1))
	require.Error(t, err)
}

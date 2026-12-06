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
	"bytes"
	"context"
	goimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mediaDir   = "/images/launchbox"
	archiveDir = "/data/launchbox"
	testETag   = `"v1"`
)

func pngBytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

// fakeServer plays both the metadata and the image server.
type fakeServer struct {
	// bitmaps are image paths served as a bitmap whatever their name says.
	bitmaps     map[string]bool
	url         string
	archive     []byte
	png         []byte
	requests    []string
	conditional []string
	// archiveStatus and imageStatus force a reply status when set.
	archiveStatus int
	imageStatus   int
	mu            syncutil.Mutex
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{archive: sampleArchive(t), png: pngBytes(t)}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeServer) set(fn func(f *fakeServer)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.URL.Path)
	archive, img, archiveStatus, imageStatus := f.archive, f.png, f.archiveStatus, f.imageStatus
	if f.bitmaps[r.URL.Path] {
		img = append([]byte("BM"), make([]byte, 4096)...)
	}
	if r.URL.Path == "/meta/"+archiveName {
		f.conditional = append(f.conditional, r.Header.Get("If-None-Match"))
	}
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/meta/"+archiveName:
		if archiveStatus != 0 {
			w.WriteHeader(archiveStatus)
			return
		}
		if r.Header.Get("If-None-Match") == testETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", testETag)
		_, _ = w.Write(archive)
	case strings.HasPrefix(r.URL.Path, "/img/"):
		if imageStatus != 0 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(imageStatus)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(img)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeServer) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			out = append(out, r)
		}
	}
	return out
}

type fakeDB struct {
	database.MediaDBI
	media  map[string][]database.MediaWithFullPath
	titles map[string][]database.TitleWithSystem
	writes []database.ScrapeWriteTarget
	mu     syncutil.Mutex
}

func (db *fakeDB) IndexedSystems() ([]string, error) {
	out := make([]string, 0, len(db.media))
	for id := range db.media {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

func (*fakeDB) FindSystemBySystemID(string) (database.System, error) {
	return database.System{DBID: 7}, nil
}

func (db *fakeDB) GetMediaBySystemID(systemID string) ([]database.MediaWithFullPath, error) {
	return append([]database.MediaWithFullPath(nil), db.media[systemID]...), nil
}

func (db *fakeDB) GetTitlesBySystemID(systemID string) ([]database.TitleWithSystem, error) {
	return append([]database.TitleWithSystem(nil), db.titles[systemID]...), nil
}

func (*fakeDB) GetScrapedMediaIDs(context.Context, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (*fakeDB) GetScrapeRunMediaIDs(context.Context, string, string, int64) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

func (db *fakeDB) ApplyScrapeResults(_ context.Context, targets []database.ScrapeWriteTarget) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.writes = append(db.writes, targets...)
	return nil
}

func (db *fakeDB) PropertyTextsWithPrefix(_ context.Context, prefix string) ([]string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	var out []string
	for _, w := range db.writes {
		for _, p := range w.Write.MediaProps {
			if strings.HasPrefix(p.Text, prefix) {
				out = append(out, p.Text)
			}
		}
	}
	return out, nil
}

func (db *fakeDB) byMedia() map[int64]*database.ScrapeWrite {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := map[int64]*database.ScrapeWrite{}
	for _, w := range db.writes {
		out[w.MediaDBID] = w.Write
	}
	return out
}

// add adds an indexed file, its title slugged the way the indexer slugs it.
func (db *fakeDB) add(systemID string, id int64, file string) {
	if db.media == nil {
		db.media = map[string][]database.MediaWithFullPath{}
		db.titles = map[string][]database.TitleWithSystem{}
	}
	mediaType := slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		mediaType = system.GetMediaType()
	}
	name := strings.TrimSuffix(file, path.Ext(file))
	titleID := id + 100
	db.media[systemID] = append(db.media[systemID], database.MediaWithFullPath{
		DBID: id, MediaTitleDBID: titleID, Path: "/roms/" + systemID + "/" + file,
	})
	db.titles[systemID] = append(db.titles[systemID], database.TitleWithSystem{
		DBID: titleID, SystemID: systemID, Name: name, Slug: slug(mediaType, name),
	})
}

// sampleLibrary is a NES and an arcade library: a title match, an
// alternate name, an ambiguous name, a game on no platform of the system,
// and an arcade set only Files.xml names.
func sampleLibrary() *fakeDB {
	db := &fakeDB{}
	db.add(systemdefs.SystemNES, 1, "Super Mario Bros. (USA).nes")
	db.add(systemdefs.SystemNES, 2, "Rockman (Japan).nes")
	db.add(systemdefs.SystemNES, 3, "Tetris (USA).nes")
	db.add(systemdefs.SystemNES, 4, "Nothing Like It (USA).nes")
	db.add(systemdefs.SystemArcade, 5, "sf2.zip")
	return db
}

type harness struct {
	srv       *fakeServer
	fs        afero.Fs
	cfg       *config.Instance
	pl        platforms.Platform
	clock     clockwork.Clock
	baseURL   string
	freeSpace uint64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.Values{})
	require.NoError(t, err)
	srv := newFakeServer(t)
	return &harness{
		srv: srv, fs: afero.NewMemMapFs(), cfg: cfg, baseURL: srv.url + "/meta",
		clock: clockwork.NewRealClock(), freeSpace: 1 << 40,
	}
}

func (h *harness) scraper() platforms.Scraper {
	return newScraper(&deps{
		clock: h.clock, baseURL: h.baseURL, imagesURL: h.srv.url + "/img",
		dir: mediaDir, archiveDir: archiveDir,
		freeSpace: func(string) (uint64, error) { return h.freeSpace, nil },
	})
}

func (h *harness) start(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) <-chan scraper.ScrapeUpdate {
	t.Helper()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, h.scraper().Scrape(t.Context(), h.cfg, h.pl, h.fs, &database.Database{MediaDB: db}, opts,
		platforms.ScraperCustomOptions{}, updates))
	return updates
}

// scrape runs to the end and returns the last update and every row error.
func (h *harness) scrape(t *testing.T, db *fakeDB, opts scraper.ScrapeOptions) (scraper.ScrapeUpdate, []error) {
	t.Helper()
	var last scraper.ScrapeUpdate
	var rowErrs []error
	for u := range h.start(t, db, opts) {
		if u.Err != nil {
			rowErrs = append(rowErrs, u.Err)
		}
		last = u
	}
	require.True(t, last.Done)
	return last, rowErrs
}

func hasTag(list []database.TagInfo, tagType tags.TagType, value tags.TagValue) bool {
	for _, ti := range list {
		if ti.Type == string(tagType) && ti.Tag == string(value) {
			return true
		}
	}
	return false
}

func prop(list []database.MediaProperty, property tags.TagValue) (string, bool) {
	for _, p := range list {
		if p.TypeTag == tags.PropertyTypeTag(property) {
			return p.Text, true
		}
	}
	return "", false
}

func TestScrapeMatchesTitlesAlternateNamesAndFiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := sampleLibrary()

	last, rowErrs := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Empty(t, rowErrs)
	assert.Equal(t, 5, last.Processed)
	assert.Equal(t, 3, last.Matched)
	assert.Equal(t, 2, last.Skipped)

	writes := db.byMedia()
	require.Len(t, writes, 5)
	for _, w := range writes {
		scrapertest.RequireValidWrite(t, w)
		assert.Equal(t, scraper.SentinelTagInfo(ScraperID), w.Sentinel, "every finished row is marked done")
	}

	smb := writes[1]
	assert.Equal(t, ScraperID, smb.TagSource)
	assert.True(t, hasTag(smb.TitleTags, tags.TagTypeYear, "1985"))
	assert.True(t, hasTag(smb.TitleTags, tags.TagTypeDeveloper, tags.NormalizeCompanyName("Nintendo")))
	assert.True(t, hasTag(smb.TitleTags, tags.TagTypeGenre, tags.TagGameGenreActionPlatformer))
	assert.True(t, hasTag(smb.TitleTags, tags.TagTypePlayers, tags.TagPlayers2))
	assert.True(t, hasTag(smb.TitleTags, tags.TagTypeRating, "90"))
	id, ok := prop(smb.TitleProps, tags.TagPropertyLaunchBoxID)
	require.True(t, ok)
	assert.Equal(t, "140", id)
	desc, _ := prop(smb.TitleProps, tags.TagPropertyDescription)
	assert.Equal(t, "A plumber saves a princess.", desc)
	boxart, ok := prop(smb.MediaProps, tags.TagPropertyImageBoxart)
	require.True(t, ok)
	assert.Contains(t, boxart, "1111", "the row's own region wins")
	_, ok = prop(smb.MediaProps, tags.TagPropertyImageWheel)
	assert.False(t, ok, "an image name with a path is never fetched")

	rockman := writes[2]
	id, _ = prop(rockman.TitleProps, tags.TagPropertyLaunchBoxID)
	assert.Equal(t, "60", id, "an alternate name matches")
	boxart, ok = prop(rockman.MediaProps, tags.TagPropertyImageBoxart)
	require.True(t, ok, "a reconstructed box stands in when no scanned box is listed")
	assert.Contains(t, boxart, "4444")
	_, ok = prop(rockman.TitleProps, tags.TagPropertySteamID)
	assert.False(t, ok, "a zero Steam ID is no ID")

	for _, skipped := range []int64{3, 4} {
		w := writes[skipped]
		assert.Empty(t, w.TitleTags, "row %d matches nothing alone", skipped)
		assert.Empty(t, w.TitleProps)
	}

	sf2 := writes[5]
	id, _ = prop(sf2.TitleProps, tags.TagPropertyLaunchBoxID)
	assert.Equal(t, "50", id, "Files.xml names the set's game")
	set, _ := prop(sf2.MediaProps, tags.TagPropertyMAMESetName)
	assert.Equal(t, "sf2", set)
	assert.True(t, hasTag(sf2.MediaTags, tags.TagTypeMameStatus, tags.TagMameStatusGood))
	assert.True(t, hasTag(sf2.TitleTags, tags.TagTypeInput, tags.TagInputJoystick8))
	assert.True(t, hasTag(sf2.TitleTags, tags.TagTypeSearch, tags.TagSearchFranchiseStreetFighter))
	assert.True(t, hasTag(sf2.TitleTags, tags.TagTypeYear, "1991"), "the set fills in what the game left out")
	assert.True(t, hasTag(sf2.TitleTags, tags.TagTypeGenre, tags.TagGameGenreFighting))

	assert.Empty(t, h.srv.calls("/img/dddd"), "another platform's images are never fetched")
	exists, err := afero.Exists(h.fs, archiveDir+"/"+archiveName)
	require.NoError(t, err)
	assert.True(t, exists, "the archive is kept between runs")
}

func TestScrapeUnusableImageFallsBackToNextImage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.set(func(f *fakeServer) { f.bitmaps = map[string]bool{"/img/aaaa-1111.png": true} })
	db := sampleLibrary()

	last, rowErrs := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Empty(t, rowErrs)
	smb := db.byMedia()[1]
	boxart, ok := prop(smb.MediaProps, tags.TagPropertyImageBoxart)
	require.True(t, ok, "the next image stands in for one the store refuses")
	assert.Contains(t, boxart, "2222")
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), smb.Sentinel)
}

func TestScrapeDisorderedArchiveMatchesTheSame(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.set(func(f *fakeServer) {
		f.archive = buildZip(t,
			zipMember{name: mameFile, body: mameXML},
			zipMember{name: metadataFile, body: disorderedMetadata()},
			zipMember{name: filesFile, body: filesXML},
		)
	})
	db := sampleLibrary()
	last, _ := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 3, last.Matched)
	writes := db.byMedia()
	boxart, ok := prop(writes[1].MediaProps, tags.TagPropertyImageBoxart)
	require.True(t, ok)
	assert.Contains(t, boxart, "1111")
	_, ok = prop(writes[2].MediaProps, tags.TagPropertyImageBoxart)
	assert.True(t, ok, "an alternate-name game's images are read even when listed first")
}

func TestScrapeUnchangedArchiveIsNotDownloadedAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)

	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	last, _ = h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 3, last.Matched)

	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	assert.Equal(t, []string{"", testETag}, h.srv.conditional, "the second run asks only for a change")
}

func TestScrapeUsesStoredArchiveWhenServerFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)

	h.srv.set(func(f *fakeServer) { f.archiveStatus = http.StatusInternalServerError })
	last, _ = h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 3, last.Matched)
}

func TestScrapeBadDownloadKeepsStoredArchive(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	// A changed archive that is not one.
	require.NoError(t, h.fs.Remove(archiveDir+"/"+etagName))
	h.srv.set(func(f *fakeServer) { f.archive = []byte("not a zip file") })

	last, _ = h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 3, last.Matched)
	exists, err := afero.Exists(h.fs, archiveDir+"/"+archiveName+".part")
	require.NoError(t, err)
	assert.False(t, exists, "a failed download leaves nothing behind")
}

func TestScrapeFailsWithoutAnyArchive(t *testing.T) {
	t.Parallel()
	tests := []struct {
		setup func(h *harness)
		want  error
		name  string
	}{
		{name: "not found", setup: func(h *harness) {
			h.srv.set(func(f *fakeServer) { f.archiveStatus = http.StatusNotFound })
		}, want: ErrNotFound},
		{name: "not a zip", setup: func(h *harness) {
			h.srv.set(func(f *fakeServer) { f.archive = []byte("nope") })
		}},
		{name: "no database inside", setup: func(h *harness) {
			h.srv.set(func(f *fakeServer) {
				f.archive = buildZip(t, zipMember{name: filesFile, body: filesXML})
			})
		}, want: errMissingMember},
		{name: "no room", setup: func(h *harness) { h.freeSpace = 1 }, want: errArchiveSpace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			tt.setup(h)
			db := sampleLibrary()
			last, _ := h.scrape(t, db, scraper.ScrapeOptions{})
			require.Error(t, last.FatalErr)
			if tt.want != nil {
				require.ErrorIs(t, last.FatalErr, tt.want)
			}
			assert.Empty(t, db.writes, "no row is marked when the database cannot be read")
		})
	}
}

func TestScrapeDropsUnreadableArchiveOnConstrainedPlatform(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true}).Maybe()
	h.pl = pl
	h.srv.set(func(f *fakeServer) {
		f.archive = buildZip(t, zipMember{name: metadataFile, body: "<LaunchBox><Game><Name>x</Game>"})
	})

	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.Error(t, last.FatalErr)
	for _, name := range []string{archiveName, etagName} {
		exists, err := afero.Exists(h.fs, archiveDir+"/"+name)
		require.NoError(t, err)
		assert.False(t, exists, name)
	}
}

func TestScrapeUnreadableArchiveIsDownloadedAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	good := sampleArchive(t)
	h.srv.set(func(f *fakeServer) {
		f.archive = buildZip(t, zipMember{name: metadataFile, body: "<LaunchBox><Game><Name>x</Game>"})
	})
	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.Error(t, last.FatalErr)
	exists, err := afero.Exists(h.fs, archiveDir+"/"+etagName)
	require.NoError(t, err)
	assert.False(t, exists, "an unreadable archive keeps no ETag")

	h.srv.set(func(f *fakeServer) { f.archive = good })
	last, _ = h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, []string{"", ""}, h.srv.conditional, "the second run downloads unconditionally")
	assert.Equal(t, 3, last.Matched)
}

func TestScrapeDropsArchiveOnConstrainedPlatform(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	pl := mocks.NewMockPlatform()
	pl.On("Settings").Return(platforms.Settings{ResourceConstrained: true}).Maybe()
	h.pl = pl

	last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 3, last.Matched)
	for _, name := range []string{archiveName, etagName} {
		exists, err := afero.Exists(h.fs, archiveDir+"/"+name)
		require.NoError(t, err)
		assert.False(t, exists, name)
	}
}

func TestScrapeSkipImagesFetchesNoMedia(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := sampleLibrary()
	last, _ := h.scrape(t, db, scraper.ScrapeOptions{SkipImages: true})
	require.NoError(t, last.FatalErr)
	assert.Empty(t, h.srv.calls("/img/"))
	for _, w := range db.byMedia() {
		assert.True(t, w.SkipImages)
		for _, p := range w.MediaProps {
			for i := range kinds {
				assert.NotEqual(t, tags.PropertyTypeTag(kinds[i].property), p.TypeTag)
			}
		}
	}
}

func TestScrapeFillMissingPassesThrough(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := sampleLibrary()
	last, _ := h.scrape(t, db, scraper.ScrapeOptions{FillMissing: true, SkipImages: true})
	require.NoError(t, last.FatalErr)
	for _, w := range db.byMedia() {
		assert.True(t, w.FillMissing)
	}
}

func TestScrapeRejectsFillMissingWithForce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	err := h.scraper().Scrape(t.Context(), h.cfg, nil, h.fs, &database.Database{MediaDB: &fakeDB{}},
		scraper.ScrapeOptions{FillMissing: true, Force: true}, platforms.ScraperCustomOptions{},
		make(chan scraper.ScrapeUpdate, 1))
	require.Error(t, err)
}

func TestScrapeRateLimitedImagesStopRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.set(func(f *fakeServer) { f.imageStatus = http.StatusTooManyRequests })
	db := sampleLibrary()
	last, _ := h.scrape(t, db, scraper.ScrapeOptions{})
	require.ErrorIs(t, last.FatalErr, ErrRateLimited)
	smb := db.byMedia()[1]
	require.NotNil(t, smb, "the row keeps its metadata")
	assert.Empty(t, smb.Sentinel.Type, "a row that lost its media is looked at again")
	assert.NotEmpty(t, smb.TitleTags)
}

func TestScrapeImageServerErrorLeavesRowForLater(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.srv.set(func(f *fakeServer) { f.imageStatus = http.StatusInternalServerError })
	db := sampleLibrary()
	last, rowErrs := h.scrape(t, db, scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.NotEmpty(t, rowErrs)
	assert.Equal(t, 3, last.Matched)
	assert.Empty(t, db.byMedia()[1].Sentinel.Type)
	assert.Equal(t, scraper.SentinelTagInfo(ScraperID), db.byMedia()[3].Sentinel, "an unmatched row is done")
}

func TestScrapeErrorsNeverCarryCredentials(t *testing.T) {
	t.Parallel()
	const secret = "hunter2"

	t.Run("userinfo in the address", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.baseURL = strings.Replace(h.srv.url, "://", "://user:"+secret+"@", 1) + "/meta"
		last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{})
		require.Error(t, last.FatalErr)
		assert.NotContains(t, last.FatalErr.Error(), secret)
		assert.Empty(t, h.srv.calls("/"), "no request carries the login")
	})

	t.Run("unreachable server", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		dead := httptest.NewServer(http.NotFoundHandler())
		addr := dead.URL
		dead.Close()
		h.baseURL = addr + "/meta/" + secret
		last, _ := h.scrape(t, sampleLibrary(), scraper.ScrapeOptions{})
		require.Error(t, last.FatalErr)
		assert.NotContains(t, last.FatalErr.Error(), secret)
		assert.NotContains(t, last.FatalErr.Error(), h.baseURL)
	})
}

func TestScrapeCancelledRunStops(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	updates := make(chan scraper.ScrapeUpdate, 256)
	require.NoError(t, h.scraper().Scrape(ctx, h.cfg, nil, h.fs, &database.Database{MediaDB: sampleLibrary()},
		scraper.ScrapeOptions{}, platforms.ScraperCustomOptions{}, updates))
	var last scraper.ScrapeUpdate
	for u := range updates {
		last = u
	}
	require.True(t, last.Done)
	require.ErrorIs(t, last.FatalErr, context.Canceled)
}

func TestScrapeOnlySupportedSystems(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := sampleLibrary()
	last, _ := h.scrape(t, db, scraper.ScrapeOptions{Systems: []string{systemdefs.SystemArcade}})
	require.NoError(t, last.FatalErr)
	assert.Equal(t, 1, last.Processed)
	assert.Contains(t, db.byMedia(), int64(5))
}

func TestScrapeNothingPendingDownloadsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	last, _ := h.scrape(t, &fakeDB{media: map[string][]database.MediaWithFullPath{systemdefs.SystemNES: nil}},
		scraper.ScrapeOptions{})
	require.NoError(t, last.FatalErr)
	assert.Empty(t, h.srv.calls("/"))
}

func TestSupportedSystemsAreKnown(t *testing.T) {
	t.Parallel()
	ids := SupportedSystems()
	require.NotEmpty(t, ids)
	assert.True(t, slices.IsSorted(ids))
	for _, id := range ids {
		_, err := systemdefs.GetSystem(id)
		require.NoError(t, err, id)
	}
	assert.Contains(t, ids, systemdefs.SystemArcade)
	assert.Contains(t, ids, systemdefs.SystemNES)
}

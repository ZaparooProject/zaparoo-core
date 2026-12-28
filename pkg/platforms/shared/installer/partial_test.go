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

package installer

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testURL = "https://romm.local/api/roms/1/content/game.bin?purpose=play"

func writePartial(t *testing.T, partPath string, size int, sc *sidecar) {
	t.Helper()
	require.NoError(t, os.WriteFile(partPath, make([]byte, size), 0o600))
	if sc != nil {
		require.NoError(t, writeSidecar(sidecarPath(partPath), sc))
	}
}

func goodSidecar() *sidecar {
	return &sidecar{
		Version: sidecarVersion, URLHash: urlHash(testURL), ETag: `"abc"`,
		Total: 100, Updated: time.Now(),
	}
}

func TestLoadPartialResumesMatchingSidecar(t *testing.T) {
	t.Parallel()

	partPath := filepath.Join(t.TempDir(), "game.bin.part")
	writePartial(t, partPath, 40, goodSidecar())

	p := loadPartial(partPath, testURL)
	assert.Equal(t, int64(40), p.offset)
	assert.Equal(t, int64(100), p.total)
	assert.Equal(t, `"abc"`, p.v.ETag)
	assert.FileExists(t, partPath)
}

func TestLoadPartialDiscardsWhatItCannotTrust(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		edit    func(*sidecar)
		raw     string
		size    int
		noSide  bool
		useEdit bool
	}{
		"no sidecar": {size: 10, noSide: true},
		"other url": {
			size: 10, useEdit: true,
			edit: func(s *sidecar) { s.URLHash = urlHash("https://x/y") },
		},
		"weak etag only":     {size: 10, useEdit: true, edit: func(s *sidecar) { s.ETag = `W/"abc"` }},
		"no validator":       {size: 10, useEdit: true, edit: func(s *sidecar) { s.ETag = "" }},
		"partial past total": {size: 101, useEdit: true, edit: func(*sidecar) {}},
		"wrong version":      {size: 10, useEdit: true, edit: func(s *sidecar) { s.Version = 2 }},
		"corrupt json":       {size: 10, raw: "{not json"},
		"oversized sidecar":  {size: 10, raw: `{"v":1,"pad":"` + strings.Repeat("x", maxSidecarSize) + `"}`},
		"total out of range": {size: 10, useEdit: true, edit: func(s *sidecar) { s.Total = maxDownloadSize + 1 }},
		"etag with newline":  {size: 10, useEdit: true, edit: func(s *sidecar) { s.ETag = "\"a\nb\"" }},
		"unparsable lastmod": {
			size: 10, useEdit: true,
			edit: func(s *sidecar) { s.ETag = ""; s.LastModified = "yesterday" },
		},
		"missing update time":   {size: 10, useEdit: true, edit: func(s *sidecar) { s.Updated = time.Time{} }},
		"malformed url hash":    {size: 10, useEdit: true, edit: func(s *sidecar) { s.URLHash = "../../etc" }},
		"negative total below1": {size: 10, useEdit: true, edit: func(s *sidecar) { s.Total = -2 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			partPath := filepath.Join(t.TempDir(), "game.bin.part")
			require.NoError(t, os.WriteFile(partPath, make([]byte, tc.size), 0o600))
			switch {
			case tc.raw != "":
				require.NoError(t, os.WriteFile(sidecarPath(partPath), []byte(tc.raw), 0o600))
			case tc.useEdit:
				sc := goodSidecar()
				tc.edit(sc)
				require.NoError(t, writeSidecar(sidecarPath(partPath), sc))
			}

			p := loadPartial(partPath, testURL)
			assert.Zero(t, p.offset)
			assert.Equal(t, int64(-1), p.total)
			assert.NoFileExists(t, partPath)
			assert.NoFileExists(t, sidecarPath(partPath))
		})
	}
}

func TestLoadPartialAcceptsLastModified(t *testing.T) {
	t.Parallel()

	partPath := filepath.Join(t.TempDir(), "game.bin.part")
	sc := goodSidecar()
	sc.ETag = `W/"weak"`
	sc.LastModified = "Wed, 21 Oct 2026 07:28:00 GMT"
	writePartial(t, partPath, 10, sc)

	p := loadPartial(partPath, testURL)
	assert.Equal(t, int64(10), p.offset)
	assert.Equal(t, sc.LastModified, p.v.ifRange(), "a weak ETag cannot guard a range; the date can")
}

func TestLoadPartialRemovesOrphanSidecar(t *testing.T) {
	t.Parallel()

	partPath := filepath.Join(t.TempDir(), "game.bin.part")
	require.NoError(t, writeSidecar(sidecarPath(partPath), goodSidecar()))
	loadPartial(partPath, testURL)
	assert.NoFileExists(t, sidecarPath(partPath))
}

func TestLoadPartialLeavesDirectoryInItsPlace(t *testing.T) {
	t.Parallel()

	p := newDLPaths(t)
	require.NoError(t, os.MkdirAll(filepath.Join(p.part, "x"), 0o750))
	part := loadPartial(p.part, testURL)
	assert.Zero(t, part.offset)
	assert.DirExists(t, filepath.Join(p.part, "x"), "a folder under the partial's name is not deleted")

	content := testContent(100)
	server := httptest.NewServer(&rangeServer{content: content, etag: `"v1"`})
	defer server.Close()
	require.Error(t, DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", p, instantRetries())))
	assert.DirExists(t, filepath.Join(p.part, "x"), "nor when the download gives up")
}

func TestSidecarKeepsNoURL(t *testing.T) {
	t.Parallel()

	partPath := filepath.Join(t.TempDir(), "game.bin.part")
	writePartial(t, partPath, 1, goodSidecar())
	data, err := os.ReadFile(sidecarPath(partPath))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "romm.local",
		"the URL may carry a token and must not be written beside the game")
}

func TestCleanAbandonedPartials(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	mk := func(name string, updated time.Time) string {
		p := filepath.Join(dir, name)
		sc := goodSidecar()
		sc.Updated = updated
		writePartial(t, p, 5, sc)
		return p
	}
	old := mk("Old.iso.part", now.Add(-partialMaxAge-time.Hour))
	fresh := mk("Fresh.iso.part", now.Add(-time.Hour))
	keep := mk("Current.iso.part", now.Add(-30*24*time.Hour))
	oldZip := mk(".Game.zip.part", now.Add(-partialMaxAge-time.Minute))

	// Not ours: a JSON file that does not sit beside a .part name, and a
	// .part with no sidecar.
	other := filepath.Join(dir, "notes.json")
	require.NoError(t, os.WriteFile(other, []byte("{}"), 0o600))
	bare := filepath.Join(dir, "Bare.iso.part")
	require.NoError(t, os.WriteFile(bare, []byte("x"), 0o600))
	// A sidecar that does not read as ours is someone else's, however old.
	corrupt := filepath.Join(dir, "Corrupt.iso.part")
	require.NoError(t, os.WriteFile(corrupt, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(sidecarPath(corrupt), []byte("{"), 0o600))
	stamp := now.Add(-partialMaxAge - time.Hour)
	require.NoError(t, os.Chtimes(sidecarPath(corrupt), stamp, stamp))

	cleanAbandonedPartials(dir, keep, now)

	assert.NoFileExists(t, old)
	assert.NoFileExists(t, sidecarPath(old))
	assert.NoFileExists(t, oldZip)
	assert.FileExists(t, corrupt)
	assert.FileExists(t, sidecarPath(corrupt))
	assert.FileExists(t, fresh)
	assert.FileExists(t, sidecarPath(fresh))
	assert.FileExists(t, keep, "the download about to run decides about its own partial")
	assert.FileExists(t, other)
	assert.FileExists(t, bare)
}

func TestParseContentRange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in                 string
		first, last, total int64
		ok                 bool
	}{
		{in: "bytes 0-99/100", first: 0, last: 99, total: 100, ok: true},
		{in: "bytes 100-199/*", first: 100, last: 199, total: -1, ok: true},
		{in: " bytes 5-5/6 ", first: 5, last: 5, total: 6, ok: true},
		{in: "bytes 5-4/10"},
		{in: "bytes 0-100/100"},
		{in: "bytes -1-5/10"},
		{in: "bytes +1-5/10"},
		{in: "bytes 0x1-5/10"},
		{in: "items 0-5/10"},
		{in: "bytes 0-5"},
		{in: "bytes 0/10"},
		{in: "bytes 0-1099511627777/1099511627778"},
		{in: "bytes 0-5/9999999999999999999999"},
		{in: ""},
	} {
		got, err := parseContentRange(tc.in)
		if !tc.ok {
			require.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		assert.Equal(t, contentRange{first: tc.first, last: tc.last, complete: tc.total}, got, tc.in)
	}
}

func TestParseUnsatisfiedRange(t *testing.T) {
	t.Parallel()

	n, err := parseUnsatisfiedRange("bytes */12345")
	require.NoError(t, err)
	assert.Equal(t, int64(12345), n)
	for _, bad := range []string{"bytes 0-1/2", "bytes */", "bytes */-1", "*/5", ""} {
		_, err = parseUnsatisfiedRange(bad)
		require.Error(t, err, bad)
	}
}

func TestValidETag(t *testing.T) {
	t.Parallel()

	assert.True(t, validETag(`"abc"`))
	assert.True(t, validETag(`W/"abc"`))
	assert.True(t, validETag(`""`))
	assert.False(t, strongETag(`W/"abc"`))
	long := `"` + strings.Repeat("a", maxValidatorLen) + `"`
	for _, bad := range []string{`abc`, `"abc`, `"a"b"`, "\"a b\"", "\"a\x00\"", long} {
		assert.False(t, validETag(bad), bad)
	}
}

func TestProgressThrottle(t *testing.T) {
	t.Parallel()

	clock := clockwork.NewFakeClock()
	type report struct{ done, total int64 }
	var got []report
	th := newProgressThrottle(clock, func(done, total int64) { got = append(got, report{done, total}) })

	th.report(0, 1000)   // first report always goes
	th.report(500, 1000) // too soon
	clock.Advance(time.Second)
	th.report(9, 1000)  // a second on, but still 0%
	th.report(10, 1000) // 1%
	clock.Advance(500 * time.Millisecond)
	th.report(900, 1000) // too soon
	clock.Advance(500 * time.Millisecond)
	th.report(900, 1000)
	assert.Equal(t, []report{{0, 1000}, {10, 1000}, {900, 1000}}, got)

	got = nil
	unknown := newProgressThrottle(clock, func(done, total int64) { got = append(got, report{done, total}) })
	unknown.report(0, -1)
	clock.Advance(2 * time.Second)
	unknown.report(progressUnknownStep-1, -1) // not a meaningful step yet
	unknown.report(progressUnknownStep, -1)
	assert.Equal(t, []report{{0, -1}, {progressUnknownStep, -1}}, got)

	var nilThrottle *progressThrottle
	nilThrottle.report(1, 1)
}

func TestProgressText(t *testing.T) {
	t.Parallel()

	msg, key, params := progressText("Super Metroid", models.UIProgressStageDownload, 12_897_485, 28_311_552)
	assert.Equal(t, "Downloading Super Metroid... 45% (12.3 / 27.0 MB)", msg)
	assert.Equal(t, models.UIKeyDownloadProgressMessage, key)
	assert.Equal(t, map[string]string{
		"name": "Super Metroid", "percent": "45", "done": "12.3", "total": "27.0",
	}, params)

	msg, key, params = progressText("Super Metroid", models.UIProgressStageDownload, 12_897_485, -1)
	assert.Equal(t, "Downloading Super Metroid... 12.3 MB", msg)
	assert.Equal(t, models.UIKeyDownloadProgressUnknownMessage, key)
	assert.Equal(t, map[string]string{"name": "Super Metroid", "done": "12.3"}, params)

	msg, key, params = progressText("Game", models.UIProgressStageExtract, 1, 4)
	assert.Equal(t, "Extracting Game... 25%", msg)
	assert.Equal(t, models.UIKeyExtractingMessage, key)
	assert.Equal(t, map[string]string{"name": "Game", "percent": "25"}, params)
}

func TestSMBResumeStart(t *testing.T) {
	t.Parallel()

	mod := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	current := smbValidator(1000, mod)
	assert.True(t, strongETag(current.ETag), "kept and compared like an HTTP ETag")
	assert.Equal(t, int64(400), smbResumeStart(400, current, current, 1000))
	assert.Zero(t, smbResumeStart(400, smbValidator(1000, mod.Add(time.Second)), current, 1000), "file changed")
	assert.Zero(t, smbResumeStart(400, smbValidator(999, mod), current, 1000), "size changed")
	assert.Zero(t, smbResumeStart(1001, current, current, 1000), "partial past the end")
	assert.Zero(t, smbResumeStart(400, validator{}, current, 1000), "nothing to compare")
	assert.Zero(t, smbResumeStart(0, current, current, 1000))
}

func TestParseSMBURL(t *testing.T) {
	t.Parallel()

	target, err := parseSMBURL("smb://nas/games/PSX/Game.chd")
	require.NoError(t, err)
	assert.Equal(t, smbTarget{server: "nas:445", shareName: "games", filePath: "PSX/Game.chd"}, target)

	target, err = parseSMBURL("smb://nas:1445/games/Game.chd")
	require.NoError(t, err)
	assert.Equal(t, "nas:1445", target.server)

	_, err = parseSMBURL("smb://nas/onlyshare")
	require.Error(t, err)
}

func TestDownloadSMBFileRejectsBadPath(t *testing.T) {
	t.Parallel()

	p := newDLPaths(t)
	err := DownloadSMBFile(DownloaderArgs{
		ctx: t.Context(), url: "smb://nas/onlyshare", finalPath: p.final,
		tempPath: p.part, fetch: &fetchOptions{deps: instantRetries()},
	})
	require.ErrorContains(t, err, "invalid SMB path format")
	assert.NoFileExists(t, p.part)
}

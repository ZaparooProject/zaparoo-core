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
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSource serves content without a network, resuming from an offset when
// resumable, and cuts each attempt where cut says.
type fakeSource struct {
	// cut returns the absolute offset the nth attempt (from 1) stops at,
	// or -1 to serve to the end.
	cut func(attempt int, start int64) int64
	// onOpen runs as each attempt opens, before anything is read.
	onOpen  func(attempt int, offset int64)
	readErr error
	etag    string
	content []byte
	offsets []int64
	mu      syncutil.Mutex
	// resumable makes the source honour an offset when the validator matches.
	resumable bool
}

func (s *fakeSource) open(_ context.Context, offset int64, v validator) (*opened, error) {
	s.mu.Lock()
	s.offsets = append(s.offsets, offset)
	attempt := len(s.offsets)
	s.mu.Unlock()
	if s.onOpen != nil {
		s.onOpen(attempt, offset)
	}
	start := int64(0)
	if s.resumable && offset > 0 && v.ETag == s.etag {
		start = offset
	}
	end := int64(len(s.content))
	var err error
	if s.cut != nil {
		if at := s.cut(attempt, start); at >= 0 && at < end {
			end = at
			err = s.readErr
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
		}
	}
	return &opened{
		body:  io.NopCloser(&cutReader{data: s.content[start:end], err: err}),
		start: start,
		total: int64(len(s.content)),
		v:     validator{ETag: s.etag},
	}, nil
}

func (s *fakeSource) opens() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.offsets...)
}

// cutReader returns data and then err, or io.EOF when err is nil.
type cutReader struct {
	err  error
	data []byte
}

func (r *cutReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func fakeArgs(t *testing.T, p dlPaths) *DownloaderArgs {
	t.Helper()
	return &DownloaderArgs{
		ctx: t.Context(), url: "https://example.com/g", finalPath: p.final, tempPath: p.part,
		fetch: &fetchOptions{deps: instantRetries()},
	}
}

func readFinal(t *testing.T, p dlPaths) []byte {
	t.Helper()
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	return got
}

// A resumed partial is hashed before the request goes out, never while a
// server waits on an open connection.
func TestFetchHashesPartialBeforeOpening(t *testing.T) {
	t.Parallel()

	content := testContent(50_000)
	p := newDLPaths(t)
	a := fakeArgs(t, p)
	require.NoError(t, os.WriteFile(p.part, content[:20_000], 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(a.url), ETag: `"v1"`, Total: 50_000, Updated: time.Now(),
	}))

	part := loadPartial(p.part, a.url)
	part.check = newHashCheck(FileHash{SHA1: sha1Hex(content)})
	src := &fakeSource{content: content, etag: `"v1"`, resumable: true}
	src.onOpen = func(_ int, offset int64) {
		assert.Equal(t, offset, part.check.covered, "the partial is hashed before the request")
	}
	require.NoError(t, fetchOnce(t.Context(), a, (&downloadDeps{freeSpace: plentySpace}).withDefaults(), src, part))
	assert.Equal(t, content, readFinal(t, p))
}

func TestHashCatchUpStopsWithContext(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "g.part")
	require.NoError(t, os.WriteFile(path, testContent(1000), 0o600))
	c := newHashCheck(FileHash{CRC32: "00000000"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.catchUp(ctx, path, 1000), context.Canceled)
	assert.Zero(t, c.covered)
}

// A retry carries on from the digest the earlier attempt left: it never
// reads back what it already wrote.
func TestFetchRetryDoesNotRehashWrittenBytes(t *testing.T) {
	t.Parallel()

	content := testContent(300_000)
	p := newDLPaths(t)
	a := fakeArgs(t, p)
	a.fetch.hash = FileHash{SHA1: sha1Hex(content)}
	src := &fakeSource{
		content: content, etag: `"v1"`, resumable: true,
		cut: func(attempt int, _ int64) int64 {
			if attempt == 1 {
				return 120_000
			}
			return -1
		},
	}
	// The partial is swapped for garbage between attempts: had the retry
	// hashed it back from disk, the digest would no longer match.
	src.onOpen = func(attempt int, _ int64) {
		if attempt == 2 {
			require.NoError(t, os.WriteFile(p.part, make([]byte, 120_000), 0o600))
		}
	}
	require.NoError(t, fetch(a, src))
	assert.Equal(t, []int64{0, 120_000}, src.opens())
	got := readFinal(t, p)
	assert.Equal(t, content[120_000:], got[120_000:])
}

func TestFetchRetriesSourceReadPathErrors(t *testing.T) {
	t.Parallel()

	content := testContent(80_000)
	p := newDLPaths(t)
	// go-smb2 reports a dropped share as *os.PathError, the type a failed
	// disk write also has.
	src := &fakeSource{
		content: content, etag: `"v1"`, resumable: true,
		readErr: &os.PathError{Op: "read", Path: "share/game.bin", Err: errors.New("connection reset")},
		cut: func(attempt int, _ int64) int64 {
			if attempt == 1 {
				return 30_000
			}
			return -1
		},
	}
	require.NoError(t, fetch(fakeArgs(t, p), src))
	assert.Equal(t, []int64{0, 30_000}, src.opens())
	assert.Equal(t, content, readFinal(t, p))
}

func TestDiskWriteErrorIsNotRetried(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "g.part")) //nolint:gosec // Test file path from t.TempDir()
	require.NoError(t, err)
	require.NoError(t, f.Close())
	w := &diskWriter{file: f}
	_, err = w.Write([]byte("x"))
	var writeErr *diskWriteError
	require.ErrorAs(t, err, &writeErr, "a write to a closed file is a disk failure")
}

// A server that cannot resume and a link that drops at the same point every
// time must not be retried forever.
func TestFetchGivesUpWhenNoAttemptGetsFurther(t *testing.T) {
	t.Parallel()

	content := testContent(3 << 20)
	p := newDLPaths(t)
	src := &fakeSource{
		content: content, etag: `"v1"`,
		cut: func(int, int64) int64 { return 2 << 20 },
	}
	err := fetch(fakeArgs(t, p), src)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Len(t, src.opens(), len(defaultBackoff)+1)
	assert.NoFileExists(t, p.final)
}

func TestFetchCapsAttemptsEvenWhenEachGetsFurther(t *testing.T) {
	t.Parallel()

	content := testContent(100_000)
	p := newDLPaths(t)
	src := &fakeSource{
		content: content, etag: `"v1"`, resumable: true,
		cut: func(_ int, start int64) int64 { return start + 1000 },
	}
	err := fetch(fakeArgs(t, p), src)
	require.Error(t, err)
	assert.Len(t, src.opens(), maxAttempts)
	info, statErr := os.Stat(p.part)
	require.NoError(t, statErr, "what was fetched is kept")
	assert.Equal(t, int64(maxAttempts*1000), info.Size())
}

func TestOpenPartialFileNeverPads(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.part")
	_, err := openPartialFile(missing, 500)
	require.ErrorIs(t, err, errPartialShort)
	assert.NoFileExists(t, missing, "resuming never creates the partial")

	short := filepath.Join(dir, "short.part")
	require.NoError(t, os.WriteFile(short, make([]byte, 100), 0o600))
	_, err = openPartialFile(short, 500)
	require.ErrorIs(t, err, errPartialShort)
	info, err := os.Stat(short)
	require.NoError(t, err)
	assert.Equal(t, int64(100), info.Size(), "a short partial is not grown")

	long := filepath.Join(dir, "long.part")
	require.NoError(t, os.WriteFile(long, make([]byte, 900), 0o600))
	f, err := openPartialFile(long, 500)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	info, err = os.Stat(long)
	require.NoError(t, err)
	assert.Equal(t, int64(500), info.Size())
}

func TestFetchRestartsWhenPartialVanishesMidResume(t *testing.T) {
	t.Parallel()

	content := testContent(60_000)
	p := newDLPaths(t)
	a := fakeArgs(t, p)
	require.NoError(t, os.WriteFile(p.part, content[:25_000], 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(a.url), ETag: `"v1"`, Total: 60_000, Updated: time.Now(),
	}))
	src := &fakeSource{content: content, etag: `"v1"`, resumable: true}
	src.onOpen = func(attempt int, _ int64) {
		if attempt == 1 {
			require.NoError(t, os.Remove(p.part))
		}
	}
	require.NoError(t, fetch(a, src))
	assert.Equal(t, []int64{25_000, 0}, src.opens())
	assert.Equal(t, content, readFinal(t, p), "no zeros stand in for the vanished bytes")
}

func TestCleanAbandonedPartialsSkipsDownloadsInProgress(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	now := time.Now()
	old := now.Add(-partialMaxAge - time.Hour)
	file := filepath.Join(dir, "Busy.iso")
	archive := filepath.Join(dir, "BusyGame")
	for _, part := range []string{partPathFor(file, false), partPathFor(archive, true)} {
		sc := goodSidecar()
		sc.Updated = old
		writePartial(t, part, 5, sc)
	}
	unlockFile, err := lockPath(t.Context(), file)
	require.NoError(t, err)
	defer unlockFile()
	unlockArchive, err := lockPath(t.Context(), archive)
	require.NoError(t, err)
	defer unlockArchive()

	cleanAbandonedPartials(dir, "", now)
	assert.FileExists(t, partPathFor(file, false))
	assert.FileExists(t, partPathFor(archive, true))
}

func TestPartialResumedFromLastModifiedRejectsChangedDate(t *testing.T) {
	t.Parallel()

	content := testContent(4000)
	stored := "Wed, 21 Oct 2026 07:28:00 GMT"
	var ranges []string
	var mu syncutil.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("Date", "Fri, 11 Dec 2026 12:00:00 GMT")
		if r.Header.Get("Range") != "" {
			// A server that ignores If-Range: a part of a newer file.
			w.Header().Set("Last-Modified", "Thu, 10 Dec 2026 07:28:00 GMT")
			w.Header().Set("Content-Range", "bytes 1000-3999/4000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(content[1000:])
			return
		}
		_, _ = w.Write(content)
	}))
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/g"
	require.NoError(t, os.WriteFile(p.part, make([]byte, 1000), 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), LastModified: stored, Total: 4000, Updated: time.Now(),
	}))

	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), rawURL, p, instantRetries())))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got, "the old bytes are not spliced onto a newer file")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"bytes=1000-", ""}, ranges)
}

func TestResponseValidatorNeedsAStrongDate(t *testing.T) {
	t.Parallel()

	lm := "Wed, 21 Oct 2026 07:28:00 GMT"
	for _, tc := range []struct {
		date string
		want string
	}{
		{date: "Wed, 21 Oct 2026 07:28:01 GMT", want: lm},
		{date: "Wed, 21 Oct 2026 07:28:00 GMT"},
		{date: ""},
		{date: "garbage"},
	} {
		h := http.Header{}
		h.Set("Last-Modified", lm)
		if tc.date != "" {
			h.Set("Date", tc.date)
		}
		assert.Equal(t, tc.want, responseValidator(h).LastModified, tc.date)
	}
}

func TestDiscardNeverRemovesADirectory(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "g.part")
	require.NoError(t, os.MkdirAll(filepath.Join(path, "keep"), 0o750))
	(&partial{path: path}).discard("test")
	assert.DirExists(t, filepath.Join(path, "keep"))
}

func TestDownloadSMBFileCancelledIsCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := newDLPaths(t)
	err := DownloadSMBFile(DownloaderArgs{
		ctx: ctx, url: "smb://127.0.0.1:1/share/game.bin", finalPath: p.final, tempPath: p.part,
		fetch: &fetchOptions{deps: instantRetries()},
	})
	require.ErrorIs(t, err, ErrCancelled)
}

func TestCheckFreeSpaceSaturatesHostileSizes(t *testing.T) {
	t.Parallel()

	deps := instantRetries()
	deps.freeSpace = func(string) (uint64, error) { return 1 << 62, nil }
	err := checkFreeSpace(t.TempDir(), &RemoteMedia{Size: math.MaxInt64, Archive: true}, "", deps)
	require.ErrorIs(t, err, ErrInsufficientSpace)
	assert.Equal(t, uint64(math.MaxUint64), addSaturating(math.MaxUint64-1, 5))
}

// A resumed download that fails its hash is fetched once more from zero.
func TestFetchHashMismatchAfterResumeRefetchesOnce(t *testing.T) {
	t.Parallel()

	good := testContent(40_000)
	p := newDLPaths(t)
	a := fakeArgs(t, p)
	a.fetch.hash = FileHash{SHA1: sha1Hex(good)}
	// The bytes on disk are corrupt; the source serves the good file.
	corrupt := append([]byte(nil), good[:10_000]...)
	corrupt[5] ^= 0xFF
	require.NoError(t, os.WriteFile(p.part, corrupt, 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(a.url), ETag: `"v1"`, Total: 40_000, Updated: time.Now(),
	}))
	src := &fakeSource{content: good, etag: `"v1"`, resumable: true}

	require.NoError(t, fetch(a, src))
	assert.Equal(t, []int64{10_000, 0}, src.opens())
	assert.Equal(t, good, readFinal(t, p))
}

// After the one fetch from zero, a mismatch installs anyway: it can never
// loop.
func TestFetchHashMismatchNeverLoops(t *testing.T) {
	t.Parallel()

	content := testContent(40_000)
	p := newDLPaths(t)
	a := fakeArgs(t, p)
	a.fetch.hash = FileHash{SHA1: sha1Hex([]byte("stale"))}
	src := &fakeSource{
		content: content, etag: `"v1"`, resumable: true,
		cut: func(attempt int, _ int64) int64 {
			// Every from-zero fetch drops halfway, so every copy is spliced.
			if attempt%2 == 1 {
				return 20_000
			}
			return -1
		},
	}

	require.NoError(t, fetch(a, src))
	assert.Equal(t, []int64{0, 20_000, 0, 20_000}, src.opens(),
		"one fetch again from zero after the resumed mismatch, then installed")
	assert.Equal(t, content, readFinal(t, p))
}

func TestInstallMediaHashMismatchStillLaunches(t *testing.T) {
	t.Parallel()

	content := testContent(5000)
	server := httptest.NewServer(&rangeServer{content: content, etag: `"v1"`})
	defer server.Close()
	pl, dir := psxPlatform(t)
	got, err := installMedia(t.Context(), &config.Instance{}, pl, nil, &RemoteMedia{
		URL: server.URL + "/Game.chd", SystemID: "psx", Hash: FileHash{MD5: "00000000000000000000000000000000"},
	}, DownloadHTTPFile, instantRetries())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Game.chd"), got)
}

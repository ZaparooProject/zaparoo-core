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
	"bytes"
	"context"
	"crypto/md5"  //nolint:gosec // matches the digest a source publishes
	"crypto/sha1" //nolint:gosec // matches the digest a source publishes
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plentySpace(string) (uint64, error) { return 1 << 50, nil }

// instantRetries retries without waiting and reports plenty of space.
func instantRetries() *downloadDeps {
	return &downloadDeps{
		freeSpace: plentySpace,
		sleep:     func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
}

// recordedRetries is instantRetries that records each backoff it waited.
func recordedRetries(waits *[]time.Duration) *downloadDeps {
	var mu syncutil.Mutex
	d := instantRetries()
	d.sleep = func(ctx context.Context, dur time.Duration) error {
		mu.Lock()
		*waits = append(*waits, dur)
		mu.Unlock()
		return ctx.Err()
	}
	return d
}

func testContent(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

// rangeServer serves content with http.ServeContent, so Range, If-Range and
// 416 behave as a real server's do. Each request can be cut short.
type rangeServer struct {
	etag string
	// dropAfter cuts the nth request's body after that many bytes; -1
	// serves it whole.
	dropAfter   []int
	content     []byte
	requests    []http.Header
	mu          syncutil.Mutex
	ignoreRange bool
}

func (s *rangeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	idx := len(s.requests)
	s.requests = append(s.requests, r.Header.Clone())
	drop := -1
	if idx < len(s.dropAfter) {
		drop = s.dropAfter[idx]
	}
	content := s.content
	etag := s.etag
	s.mu.Unlock()

	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	if s.ignoreRange {
		r.Header.Del("Range")
	}
	if drop >= 0 {
		w = &droppingWriter{ResponseWriter: w, left: drop}
	}
	http.ServeContent(w, r, "game.bin", time.Time{}, bytes.NewReader(content))
}

func (s *rangeServer) requestHeaders() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.requests...)
}

// droppingWriter sends left bytes of the body and then drops the
// connection, as a network failure mid-download does.
type droppingWriter struct {
	http.ResponseWriter
	left int
}

func (w *droppingWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		n, _ := w.ResponseWriter.Write(p[:w.left])
		w.left -= n
		if f, ok := w.ResponseWriter.(http.Flusher); ok {
			f.Flush()
		}
		panic(http.ErrAbortHandler)
	}
	n, err := w.ResponseWriter.Write(p)
	w.left -= n
	return n, err //nolint:wrapcheck // test writer
}

type dlPaths struct {
	final string
	part  string
}

func newDLPaths(t *testing.T) dlPaths {
	t.Helper()
	dir := t.TempDir()
	final := filepath.Join(dir, "game.bin")
	return dlPaths{final: final, part: final + partSuffix}
}

func httpArgs(ctx context.Context, rawURL string, p dlPaths, deps *downloadDeps) DownloaderArgs {
	return DownloaderArgs{ctx: ctx, url: rawURL, finalPath: p.final, tempPath: p.part, fetch: &fetchOptions{deps: deps}}
}

func sha1Hex(b []byte) string {
	sum := sha1.Sum(b) //nolint:gosec // matches the digest a source publishes
	return hex.EncodeToString(sum[:])
}

func TestFetchResumesAfterDroppedConnection(t *testing.T) {
	t.Parallel()

	content := testContent(300_000)
	srv := &rangeServer{content: content, etag: `"v1"`, dropAfter: []int{100_000}}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)

	args := httpArgs(t.Context(), server.URL+"/game.bin", p, instantRetries())
	args.fetch.hash = FileHash{SHA1: sha1Hex(content)}
	require.NoError(t, DownloadHTTPFile(args))

	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
	assert.NoFileExists(t, p.part)
	assert.NoFileExists(t, sidecarPath(p.part))

	reqs := srv.requestHeaders()
	require.Len(t, reqs, 2)
	assert.Empty(t, reqs[0].Get("Range"))
	assert.Equal(t, "bytes=100000-", reqs[1].Get("Range"))
	assert.Equal(t, `"v1"`, reqs[1].Get("If-Range"))
}

func TestFetchRestartsWhenServerIgnoresRange(t *testing.T) {
	t.Parallel()

	content := testContent(200_000)
	srv := &rangeServer{content: content, etag: `"v1"`, dropAfter: []int{50_000}, ignoreRange: true}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)

	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/game.bin", p, instantRetries())))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got, "a 200 to a range request restarts from zero, not appends")
	assert.Len(t, srv.requestHeaders(), 2)
}

func TestFetchRestartsWhenRemoteFileChanged(t *testing.T) {
	t.Parallel()

	newContent := testContent(120_000)
	srv := &rangeServer{content: newContent, etag: `"v2"`}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/game.bin"

	// A partial of an older version of the file, made by an earlier run.
	stale := bytes.Repeat([]byte{0xAA}, 40_000)
	require.NoError(t, os.WriteFile(p.part, stale, 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), ETag: `"v1"`,
		Total: 120_000, Updated: time.Now(),
	}))

	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), rawURL, p, instantRetries())))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, newContent, got)
	reqs := srv.requestHeaders()
	require.Len(t, reqs, 1)
	assert.Equal(t, `"v1"`, reqs[0].Get("If-Range"), "the stale validator guards the range")
}

func TestFetchCompletePartialFinishesOn416(t *testing.T) {
	t.Parallel()

	content := testContent(50_000)
	srv := &rangeServer{content: content, etag: `"v1"`}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/game.bin"
	require.NoError(t, os.WriteFile(p.part, content, 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), ETag: `"v1"`,
		Total: int64(len(content)), Updated: time.Now(), Complete: true,
	}))

	args := httpArgs(t.Context(), rawURL, p, instantRetries())
	args.fetch.hash = FileHash{SHA1: sha1Hex(content)}
	require.NoError(t, DownloadHTTPFile(args))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
	assert.Len(t, srv.requestHeaders(), 1)
}

func TestFetchRetriesServerErrorsWithBackoff(t *testing.T) {
	t.Parallel()

	content := testContent(1000)
	var calls int
	var mu syncutil.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(content)
	}))
	defer server.Close()
	p := newDLPaths(t)

	var waits []time.Duration
	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", p, recordedRetries(&waits))))
	assert.Equal(t, []time.Duration{2 * time.Second, 5 * time.Second}, waits)
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
}

func TestFetchGivesUpAfterRetries(t *testing.T) {
	t.Parallel()

	var calls int
	var mu syncutil.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	var waits []time.Duration
	err := DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", newDLPaths(t), recordedRetries(&waits)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid status code: 502")
	assert.Equal(t, defaultBackoff, waits)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, len(defaultBackoff)+1, calls)
}

func TestFetchStatusRetryPolicy(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status int
		retry  bool
	}{
		{http.StatusNotFound, false},
		{http.StatusForbidden, false},
		{http.StatusUnauthorized, false},
		{http.StatusGone, false},
		{http.StatusRequestTimeout, true},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			t.Parallel()
			var calls int
			var mu syncutil.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				calls++
				mu.Unlock()
				w.WriteHeader(tc.status)
			}))
			defer server.Close()

			var waits []time.Duration
			err := DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", newDLPaths(t), recordedRetries(&waits)))
			require.Error(t, err)
			mu.Lock()
			defer mu.Unlock()
			if tc.retry {
				assert.Equal(t, len(defaultBackoff)+1, calls)
			} else {
				assert.Equal(t, 1, calls, "a client error is not retried")
				assert.Empty(t, waits)
			}
		})
	}
}

func TestFetchStallIsRetriedByResuming(t *testing.T) {
	t.Parallel()

	content := testContent(80_000)
	half := 30_000
	var calls int
	var mu syncutil.Mutex
	sent := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		w.Header().Set("ETag", `"v1"`)
		if n == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			_, _ = w.Write(content[:half])
			w.(http.Flusher).Flush()
			close(sent)
			// Never send the rest: only the idle timeout ends this.
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "g", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()

	clock := clockwork.NewFakeClock()
	deps := instantRetries()
	deps.clock = clock
	p := newDLPaths(t)
	args := httpArgs(t.Context(), server.URL+"/g", p, deps)
	var read syncutil.Mutex
	var maxRead int64
	reachedHalf := make(chan struct{})
	var once sync.Once
	args.fetch.progress = func(done, _ int64) {
		read.Lock()
		maxRead = max(maxRead, done)
		read.Unlock()
		if done >= int64(half) {
			once.Do(func() { close(reachedHalf) })
		}
	}

	errCh := make(chan error, 1)
	go func() { errCh <- DownloadHTTPFile(args) }()

	<-sent
	<-reachedHalf
	// Short of the idle timeout nothing happens.
	clock.Advance(defaultIdleTimeout - time.Second)
	select {
	case err := <-errCh:
		t.Fatalf("download ended before the idle timeout: %v", err)
	default:
	}
	clock.Advance(time.Second)

	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("stalled download was not retried")
	}
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, calls)
}

// blockingServer sends the first half of content and then waits for the
// client to go away, until released.
type blockingServer struct {
	sent    chan struct{}
	content []byte
	ranges  []string
	half    int
	mu      syncutil.Mutex
	block   bool
}

func (s *blockingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.ranges = append(s.ranges, r.Header.Get("Range"))
	block := s.block
	s.block = false
	s.mu.Unlock()
	w.Header().Set("ETag", `"v1"`)
	if block {
		w.Header().Set("Content-Length", strconv.Itoa(len(s.content)))
		_, _ = w.Write(s.content[:s.half])
		w.(http.Flusher).Flush()
		close(s.sent)
		<-r.Context().Done()
		return
	}
	http.ServeContent(w, r, "g", time.Time{}, bytes.NewReader(s.content))
}

func (s *blockingServer) seenRanges() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ranges...)
}

func TestFetchCancelKeepsPartialAndResumes(t *testing.T) {
	t.Parallel()

	content := testContent(90_000)
	srv := &blockingServer{content: content, half: 40_000, block: true, sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)

	ctx, cancel := context.WithCancel(t.Context())
	args := httpArgs(ctx, server.URL+"/g", p, instantRetries())
	reached := make(chan struct{})
	var once sync.Once
	args.fetch.progress = func(done, _ int64) {
		if done >= 40_000 {
			once.Do(func() { close(reached) })
		}
	}
	errCh := make(chan error, 1)
	go func() { errCh <- DownloadHTTPFile(args) }()
	<-reached
	cancel()
	err := <-errCh
	require.ErrorIs(t, err, context.Canceled)

	info, statErr := os.Stat(p.part)
	require.NoError(t, statErr, "a cancelled download keeps its partial")
	assert.Equal(t, int64(40_000), info.Size())
	sc, scErr := readSidecar(sidecarPath(p.part))
	require.NoError(t, scErr)
	assert.Equal(t, int64(len(content)), sc.Total)
	assert.Equal(t, `"v1"`, sc.ETag)
	assert.NoFileExists(t, p.final)

	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", p, instantRetries())))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
	assert.Equal(t, []string{"", "bytes=40000-"}, srv.seenRanges())
}

func TestFetchHashMismatchInOnePieceInstallsAnyway(t *testing.T) {
	t.Parallel()

	content := testContent(10_000)
	srv := &rangeServer{content: content, etag: `"v1"`}
	server := httptest.NewServer(srv)
	defer server.Close()
	p := newDLPaths(t)

	args := httpArgs(t.Context(), server.URL+"/g", p, instantRetries())
	args.fetch.hash = FileHash{SHA1: sha1Hex([]byte("a stale published hash"))}
	require.NoError(t, DownloadHTTPFile(args),
		"a whole download of the right size is kept: the published hash is the likelier fault")
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got)
	assert.Len(t, srv.requestHeaders(), 1, "nothing is fetched again")
}

func TestHashCheckPicksStrongestWellFormedDigest(t *testing.T) {
	t.Parallel()

	content := testContent(10_000)
	md5Sum := md5.Sum(content) //nolint:gosec // matches the digest a source publishes
	md5Hex := hex.EncodeToString(md5Sum[:])
	crcHex := fmt.Sprintf("%08X", crc32.ChecksumIEEE(content))

	for _, tc := range []struct {
		hash FileHash
		name string
		algo string
		ok   bool
	}{
		{name: "sha1", hash: FileHash{SHA1: sha1Hex(content), MD5: "x"}, algo: "sha1", ok: true},
		{name: "md5", hash: FileHash{MD5: md5Hex}, algo: "md5", ok: true},
		{name: "uppercase crc32", hash: FileHash{CRC32: crcHex}, algo: "crc32", ok: true},
		{name: "malformed sha1 falls back", hash: FileHash{SHA1: "zz", CRC32: crcHex}, algo: "crc32", ok: true},
		{name: "strongest is checked", hash: FileHash{SHA1: sha1Hex([]byte("x")), MD5: md5Hex}, algo: "sha1"},
		{name: "wrong crc32", hash: FileHash{CRC32: "00000000"}, algo: "crc32"},
	} {
		c := newHashCheck(tc.hash)
		require.NotNil(t, c, tc.name)
		assert.Equal(t, tc.algo, c.algo, tc.name)
		c.add(content)
		_, ok := c.matches()
		assert.Equal(t, tc.ok, ok, tc.name)
	}
	assert.Nil(t, newHashCheck(FileHash{SHA1: "not hex at all"}), "only malformed digests check nothing")
	assert.Nil(t, newHashCheck(FileHash{}))
}

func TestFetchRefusesWhenDiskTooSmall(t *testing.T) {
	t.Parallel()

	content := testContent(10_000)
	server := httptest.NewServer(&rangeServer{content: content, etag: `"v1"`})
	defer server.Close()

	for _, tc := range []struct {
		name    string
		free    uint64
		archive bool
		ok      bool
	}{
		{name: "file fits", free: 10_000 + downloadHeadroom, ok: true},
		{name: "file short", free: 10_000 + downloadHeadroom - 1},
		{name: "archive fits", free: 20_000 + downloadHeadroom, archive: true, ok: true},
		{name: "archive needs room to extract", free: 20_000 + downloadHeadroom - 1, archive: true},
	} {
		p := newDLPaths(t)
		deps := instantRetries()
		deps.freeSpace = func(string) (uint64, error) { return tc.free, nil }
		args := httpArgs(t.Context(), server.URL+"/g", p, deps)
		args.fetch.archive = tc.archive
		err := DownloadHTTPFile(args)
		if tc.ok {
			require.NoError(t, err, tc.name)
			continue
		}
		require.ErrorIs(t, err, ErrInsufficientSpace, tc.name)
		assert.NoFileExists(t, p.part, tc.name)
		assert.NoFileExists(t, sidecarPath(p.part), "no sidecar is left without a partial")
	}
}

func TestFetchUnknownSizeStopsBeforeHeadroom(t *testing.T) {
	t.Parallel()

	content := testContent(64 * 1024)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Written in pieces with flushes, so no Content-Length is sent.
		for i := 0; i < len(content); i += 4096 {
			_, _ = w.Write(content[i : i+4096])
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()

	var checks int
	var mu syncutil.Mutex
	deps := instantRetries()
	deps.spaceCheckEvery = 16 * 1024
	deps.freeSpace = func(string) (uint64, error) {
		mu.Lock()
		defer mu.Unlock()
		checks++
		return downloadHeadroom + 16*1024 - 1, nil
	}
	p := newDLPaths(t)
	err := DownloadHTTPFile(httpArgs(t.Context(), server.URL+"/g", p, deps))
	require.ErrorIs(t, err, ErrInsufficientSpace)
	assert.NoFileExists(t, p.final)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, checks, "stopped at the first check")
}

func TestFetchRejectsBodyLongerThanDeclared(t *testing.T) {
	t.Parallel()

	content := testContent(1000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 500-999/1000")
		w.WriteHeader(http.StatusPartialContent)
		// Flushed in pieces so no Content-Length is sent, and then more
		// than the range holds.
		for range 4 {
			_, _ = w.Write(content[500:700])
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/g"
	require.NoError(t, os.WriteFile(p.part, content[:500], 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), ETag: `"v1"`, Total: 1000, Updated: time.Now(),
	}))

	err := DownloadHTTPFile(httpArgs(t.Context(), rawURL, p, instantRetries()))
	require.ErrorIs(t, err, errTooLong)
	assert.NoFileExists(t, p.final)
	assert.NoFileExists(t, p.part, "an overlong body is not kept to resume from")
	assert.NoFileExists(t, sidecarPath(p.part))
}

func TestFetchRejectsWrongResumeOffset(t *testing.T) {
	t.Parallel()

	content := testContent(1000)
	var calls int
	var mu syncutil.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		w.Header().Set("ETag", `"v1"`)
		if n == 1 {
			// Asked for 500 onward, answers from 400.
			w.Header().Set("Content-Range", "bytes 400-999/1000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(content[400:])
			return
		}
		http.ServeContent(w, r, "g", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/g"
	require.NoError(t, os.WriteFile(p.part, content[:500], 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), ETag: `"v1"`, Total: 1000, Updated: time.Now(),
	}))

	require.NoError(t, DownloadHTTPFile(httpArgs(t.Context(), rawURL, p, instantRetries())))
	got, err := os.ReadFile(p.final)
	require.NoError(t, err)
	assert.Equal(t, content, got, "a misplaced range is discarded and the file fetched whole")
}

func TestCopyFilledWritesWholeBuffers(t *testing.T) {
	t.Parallel()

	src := iotestOneKReader{data: testContent(10 * 1024)}
	var sizes []int
	dst := writerFunc(func(p []byte) (int, error) {
		sizes = append(sizes, len(p))
		return len(p), nil
	})
	var reads []int64
	n, err := copyFilled(dst, &src, make([]byte, 4096), func(r int64) { reads = append(reads, r) }, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(10*1024), n)
	assert.Equal(t, []int{4096, 4096, 2048}, sizes)
	assert.Len(t, reads, 10, "progress sees every read")
}

func TestCopyFilledFlushesBeforeReadError(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection reset")
	src := io.MultiReader(bytes.NewReader(testContent(1500)), errReader{err: boom})
	var buf bytes.Buffer
	n, err := copyFilled(&buf, src, make([]byte, 4096), nil, nil)
	require.ErrorIs(t, err, boom)
	assert.Equal(t, int64(1500), n, "bytes already read are kept")
	assert.Equal(t, 1500, buf.Len())
}

type iotestOneKReader struct {
	data []byte
}

func (r *iotestOneKReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), 1024)], r.data)
	r.data = r.data[n:]
	return n, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

type errReader struct {
	err error
}

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestLockPathSerializesDestinations(t *testing.T) {
	t.Parallel()

	p := filepath.Join(t.TempDir(), "game.bin")
	unlock, err := lockPath(t.Context(), p)
	require.NoError(t, err)

	other, err := lockPath(t.Context(), p+".other")
	require.NoError(t, err, "another destination is not blocked")
	other()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = lockPath(ctx, p)
	require.ErrorIs(t, err, context.Canceled)

	got := make(chan func(), 1)
	go func() {
		u, lockErr := lockPath(t.Context(), p)
		if lockErr == nil {
			got <- u
		}
	}()
	select {
	case <-got:
		t.Fatal("lock taken while held")
	default:
	}
	unlock()
	select {
	case u := <-got:
		u()
	case <-time.After(5 * time.Second):
		t.Fatal("lock not handed over on release")
	}
}

func TestCancelledErrorMatchesSentinelAndCause(t *testing.T) {
	t.Parallel()
	// Guards the wording callers and logs match on.
	assert.Equal(t, "download cancelled: context canceled",
		(&cancelledError{err: context.Canceled}).Error())
	require.ErrorIs(t, &cancelledError{err: fmt.Errorf("x: %w", context.Canceled)}, ErrCancelled)
	require.ErrorIs(t, &cancelledError{err: fmt.Errorf("x: %w", context.Canceled)}, context.Canceled)
}

func TestTransientRetriesOnlyNetworkFailures(t *testing.T) {
	t.Parallel()

	var retry *retryableError
	for name, tc := range map[string]struct {
		err   error
		retry bool
	}{
		"refused":        {err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}, retry: true},
		"dns":            {err: &net.DNSError{Err: "no such host", Name: "nas"}, retry: true},
		"dropped":        {err: fmt.Errorf("read: %w", io.ErrUnexpectedEOF), retry: true},
		"untrusted cert": {err: fmt.Errorf("get: %w", x509.UnknownAuthorityError{})},
		"wrong host":     {err: x509.HostnameError{Host: "x"}},
		"not found":      {err: fmt.Errorf("open: %w", os.ErrNotExist)},
		"logon refused":  {err: errors.New("STATUS_LOGON_FAILURE")},
	} {
		got := transient(t.Context(), tc.err)
		assert.Equal(t, tc.retry, errors.As(got, &retry), name)
		require.ErrorIs(t, got, tc.err, name)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.NotErrorAs(t, transient(ctx, &net.OpError{Op: "read", Err: context.Canceled}), &retry,
		"a cancelled attempt is not retried")
}

func TestFetchRestartNeverKeepsOldBytesUnderNewValidator(t *testing.T) {
	t.Parallel()

	newContent := testContent(10_000)
	server := httptest.NewServer(&rangeServer{content: newContent, etag: `"v2"`})
	defer server.Close()
	p := newDLPaths(t)
	rawURL := server.URL + "/g"
	require.NoError(t, os.WriteFile(p.part, bytes.Repeat([]byte{0xAA}, 4000), 0o600))
	require.NoError(t, writeSidecar(sidecarPath(p.part), &sidecar{
		Version: sidecarVersion, URLHash: urlHash(rawURL), ETag: `"v1"`, Total: 10_000, Updated: time.Now(),
	}))

	// The server answers with the whole new file, and the disk is too full
	// to take it.
	deps := instantRetries()
	deps.freeSpace = func(string) (uint64, error) { return 1, nil }
	require.ErrorIs(t, DownloadHTTPFile(httpArgs(t.Context(), rawURL, p, deps)), ErrInsufficientSpace)
	assert.NoFileExists(t, p.part, "the old version's bytes are gone")
	assert.NoFileExists(t, sidecarPath(p.part))
}

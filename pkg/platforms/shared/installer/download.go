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
	"crypto/md5"  //nolint:gosec // checks a digest the server publishes, not a security boundary
	"crypto/sha1" //nolint:gosec // checks a digest the server publishes, not a security boundary
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

const (
	// writeBufferSize is how much is written to disk at a time. On MiSTer the
	// SD card is mounted sync, so every write call costs milliseconds
	// whatever its size, and io.Copy's 32 KiB writes cap a download far
	// below what the network delivers.
	writeBufferSize = 4 << 20
	// defaultIdleTimeout is how long a download may go without receiving a
	// byte before it is treated as stalled and retried.
	defaultIdleTimeout = 60 * time.Second
	// spaceCheckInterval is how many bytes are written between free space
	// checks while downloading.
	spaceCheckInterval = 32 << 20
	// maxAttempts caps the attempts at one download, however many of them
	// got further than the last.
	maxAttempts = 10
)

// defaultBackoff is the wait before each retry of a download that failed in a
// way a retry can get past. Its length is the number of retries.
var defaultBackoff = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}

var (
	// ErrCancelled is a download stopped before it finished: dismissed, or
	// its run was cancelled. Its partial is kept to resume from when the
	// source can resume it.
	ErrCancelled = errors.New("download cancelled")

	errStalled        = errors.New("download stalled: nothing received")
	errResumeRejected = errors.New("server did not resume from the requested offset")
	errTooLong        = errors.New("server sent more than the size it declared")
	errPartialShort   = errors.New("partial download is shorter than recorded")
	errPartialNotFile = errors.New("partial download is not a regular file")
	// errRestartForHash fetches a resumed download again from zero after it
	// failed its hash check.
	errRestartForHash = errors.New("download restarted after a hash mismatch")
)

// cancelledError marks a download stopped by cancellation. It matches
// ErrCancelled and still unwraps to the cause, such as context.Canceled.
type cancelledError struct {
	err error
}

func (e *cancelledError) Error() string { return "download cancelled: " + e.err.Error() }

func (e *cancelledError) Unwrap() error { return e.err }

func (*cancelledError) Is(target error) bool { return target == ErrCancelled }

// retryableError is a failure that resuming the download may get past: a
// dropped connection, a stall or a server error.
type retryableError struct {
	err error
}

func (e *retryableError) Error() string { return e.err.Error() }

func (e *retryableError) Unwrap() error { return e.err }

func retryable(err error) error {
	return &retryableError{err: err}
}

// transient marks err retryable when it is a network failure a retry may get
// past: a dropped or refused connection, a timeout or a failed lookup. An
// error after ctx ended is the cancellation reaching the network call, and a
// certificate the device does not trust stays untrusted, so neither is.
func transient(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	var certErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	if errors.As(err, &certErr) || errors.As(err, &unknownAuthority) ||
		errors.As(err, &hostname) || errors.As(err, &invalid) {
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return retryable(err)
	}
	return err
}

// rangeNotSatisfiableError is a 416: the server has no bytes past the
// offset asked for, which is the whole file when it is the file's size.
type rangeNotSatisfiableError struct {
	total int64
}

func (e *rangeNotSatisfiableError) Error() string {
	return fmt.Sprintf("range not satisfiable, file is %d bytes", e.total)
}

// FileHash is a digest of a remote file published by its source, as hex.
// The strongest one set is checked after the download.
type FileHash struct {
	SHA1  string
	MD5   string
	CRC32 string
}

// pick returns a hasher for the strongest well-formed digest in h, the
// digest it must produce and its name, or a nil hasher when there is none.
func (h FileHash) pick() (hasher hash.Hash, want, algorithm string) {
	candidates := []struct {
		newFn func() hash.Hash
		value string
		name  string
		size  int
	}{
		{value: h.SHA1, name: "sha1", size: sha1.Size, newFn: sha1.New},
		{value: h.MD5, name: "md5", size: md5.Size, newFn: md5.New},
		{value: h.CRC32, name: "crc32", size: crc32.Size, newFn: func() hash.Hash { return crc32.NewIEEE() }},
	}
	for _, c := range candidates {
		want := strings.ToLower(strings.TrimSpace(c.value))
		if want == "" {
			continue
		}
		if decoded, err := hex.DecodeString(want); err != nil || len(decoded) != c.size {
			log.Warn().Str("algorithm", c.name).Msg("ignoring malformed published hash")
			continue
		}
		return c.newFn(), want, c.name
	}
	return nil, "", ""
}

// downloadDeps are the clock, disk and timing a download runs against, so
// tests can drive them.
type downloadDeps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	// sleep waits out a retry backoff; nil waits on the clock.
	sleep       func(context.Context, time.Duration) error
	backoff     []time.Duration
	idleTimeout time.Duration
	// spaceCheckEvery is how many bytes are written between free space
	// checks.
	spaceCheckEvery int64
}

// withDefaults returns d with every unset field filled in.
func (d *downloadDeps) withDefaults() *downloadDeps {
	out := downloadDeps{}
	if d != nil {
		out = *d
	}
	if out.clock == nil {
		out.clock = clockwork.NewRealClock()
	}
	if out.freeSpace == nil {
		out.freeSpace = helpers.FreeDiskSpace
	}
	if out.backoff == nil {
		out.backoff = defaultBackoff
	}
	if out.idleTimeout <= 0 {
		out.idleTimeout = defaultIdleTimeout
	}
	if out.spaceCheckEvery <= 0 {
		out.spaceCheckEvery = spaceCheckInterval
	}
	return &out
}

func (d *downloadDeps) wait(ctx context.Context, dur time.Duration) error {
	if d.sleep != nil {
		return d.sleep(ctx, dur)
	}
	timer := d.clock.NewTimer(dur)
	defer timer.Stop()
	select {
	case <-timer.Chan():
		return nil
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // bare ctx.Err is the contract
	}
}

// opened is a source's answer to a request for the file from an offset.
type opened struct {
	body io.ReadCloser
	v    validator
	// start is the offset body begins at: the one asked for, or 0 when the
	// source could not resume and sends the whole file.
	start int64
	// end is the offset the body stops at when the source declared the span
	// it sends, else 0.
	end int64
	// total is the size of the whole file, -1 when unknown.
	total int64
}

// source fetches a remote file, from an offset when resuming. It returns a
// retryableError for failures worth trying again, errResumeRejected or a
// rangeNotSatisfiableError when the resume cannot go ahead, and an opened
// with a start of either 0 or offset.
type source interface {
	open(ctx context.Context, offset int64, v validator) (*opened, error)
}

// fetch downloads a.url through src into a.tempPath, resuming a matching
// partial, retrying failures a retry can get past, and moves the finished
// file to a.finalPath. When finalPath is tempPath the finished file stays as
// a complete partial, so a later step that is cut short can resume from it.
func fetch(a *DownloaderArgs, src source) error {
	if a.fetch == nil {
		a.fetch = &fetchOptions{}
	}
	d := a.fetch.deps.withDefaults()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	p := loadPartial(a.tempPath, a.url)
	p.check = newHashCheck(a.fetch.hash)
	// highWater is the furthest any attempt got. Only getting past it is
	// progress: a server that cannot resume and a link that drops at the
	// same point would otherwise reset the retries forever.
	highWater := p.offset
	retries := 0
	for attempt := 1; ; attempt++ {
		err := fetchOnce(ctx, a, d, src, p)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			p.keepOrDiscard(d.clock.Now())
			if errors.Is(ctx.Err(), context.Canceled) {
				return &cancelledError{err: errors.Join(err, ctx.Err())}
			}
			return fmt.Errorf("%w (%w)", err, ctx.Err())
		}
		if errors.Is(err, errRestartForHash) {
			// Once only: the check that sent it here never sends it again.
			highWater = 0
			continue
		}
		var retry *retryableError
		if !errors.As(err, &retry) {
			p.keepOrDiscard(d.clock.Now())
			return err
		}
		if p.offset > highWater {
			highWater = p.offset
			retries = 0
		}
		if retries >= len(d.backoff) || attempt >= maxAttempts {
			p.keepOrDiscard(d.clock.Now())
			return err
		}
		wait := d.backoff[retries]
		retries++
		log.Warn().Err(err).Int("retry", retries).Int("attempt", attempt).Dur("wait", wait).
			Msgf("download interrupted, retrying: %s", filepath.Base(a.finalPath))
		if waitErr := d.wait(ctx, wait); waitErr != nil {
			p.keepOrDiscard(d.clock.Now())
			if errors.Is(waitErr, context.Canceled) {
				return &cancelledError{err: errors.Join(err, waitErr)}
			}
			return fmt.Errorf("%w (retry abandoned: %w)", err, waitErr)
		}
	}
}

// fetchOnce makes one attempt at the download.
func fetchOnce(ctx context.Context, a *DownloaderArgs, d *downloadDeps, src source, p *partial) error {
	offset := int64(0)
	if p.v.resumable() {
		offset = p.offset
	}
	// The bytes already on disk are hashed before the request goes out: on
	// a slow card that takes minutes, and a server left waiting that long
	// closes the connection.
	if err := p.check.catchUp(ctx, p.path, offset); err != nil {
		if errors.Is(err, errPartialShort) {
			p.discard(err.Error())
			return retryable(err)
		}
		return err
	}

	attemptCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	res, err := src.open(attemptCtx, offset, p.v)
	if err != nil {
		if unsat, ok := errors.AsType[*rangeNotSatisfiableError](err); ok {
			if offset > 0 && unsat.total == offset && (p.total < 0 || p.total == offset) {
				p.total = offset
				return finish(a, d, p)
			}
			p.discard("server refused the resume range")
			return retryable(err)
		}
		if errors.Is(err, errResumeRejected) {
			p.discard(err.Error())
			return retryable(err)
		}
		return err
	}
	defer func() {
		if closeErr := res.body.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("error closing download body")
		}
	}()

	if res.start != 0 && res.start != offset {
		p.discard("source resumed from the wrong offset")
		return retryable(errResumeRejected)
	}
	if res.start > 0 && p.total >= 0 && res.total >= 0 && res.total != p.total {
		p.discard("remote file changed size")
		return retryable(errResumeRejected)
	}
	if res.start > 0 && res.total < 0 {
		// A range of a file of unknown size cannot show where the file
		// ends, so the size saved with the partial has to, or it starts over.
		if p.total < 0 {
			p.discard("server did not say how big the file is")
			return retryable(errResumeRejected)
		}
		res.total = p.total
	}
	if res.end > 0 && res.total >= 0 && res.end > res.total {
		p.discard("server sent a range past the end of the file")
		return retryable(errResumeRejected)
	}
	if res.total > maxDownloadSize {
		return fmt.Errorf("server claims %d bytes, more than any download may be", res.total)
	}
	if res.start == 0 && offset > 0 {
		// The bytes on disk are of another version of the file, or the
		// server cannot resume; they must go before a validator for the new
		// version could ever be saved beside them.
		p.discard("server sent the whole file")
	}
	if res.start > 0 {
		p.spliced = true
	}
	p.offset = res.start
	p.total = res.total
	p.v = res.v
	p.complete = false

	dir := filepath.Dir(p.path)
	if spaceErr := checkDownloadSpace(dir, a.fetch.archive, p, d); spaceErr != nil {
		return spaceErr
	}

	file, err := openPartialFile(p.path, res.start)
	if errors.Is(err, errPartialShort) {
		p.discard(err.Error())
		return retryable(err)
	}
	if err != nil {
		return err
	}
	p.save(d.clock.Now())

	report := func(done int64) {
		if a.fetch.progress != nil {
			a.fetch.progress(done, p.total)
		}
	}
	report(res.start)
	idle := d.clock.AfterFunc(d.idleTimeout, func() { cancel(errStalled) })
	defer idle.Stop()

	// limit is as far as the body may take the partial: the end of the span
	// the source declared, else the end of the file, -1 when unknown.
	limit := p.total
	if res.end > 0 {
		limit = res.end
	}
	var sinceCheck, accepted int64
	dst := &diskWriter{file: file, check: p.check}
	written, copyErr := copyFilled(dst, res.body, make([]byte, writeBufferSize),
		func(read int64) {
			idle.Reset(d.idleTimeout)
			report(res.start + read)
		},
		func(chunk []byte) error {
			accepted += int64(len(chunk))
			if limit >= 0 && res.start+accepted > limit {
				return errTooLong
			}
			if p.total < 0 {
				// No room was set aside for a download of unknown size, so
				// every write has to leave the headroom.
				return checkRoom(dir, d, uint64(len(chunk)))
			}
			sinceCheck += int64(len(chunk))
			if sinceCheck >= d.spaceCheckEvery {
				sinceCheck = 0
				return checkRoom(dir, d, 0)
			}
			return nil
		})
	closeErr := file.Close()
	p.offset = res.start + written

	if copyErr != nil {
		var writeErr *diskWriteError
		switch {
		case errors.Is(copyErr, errTooLong):
			p.discard(copyErr.Error())
			return fmt.Errorf("error downloading file: %w", copyErr)
		case errors.Is(copyErr, ErrInsufficientSpace):
			return copyErr
		case errors.As(copyErr, &writeErr):
			// The disk refused the bytes, which a retry will not fix.
			return fmt.Errorf("error writing file: %w", copyErr)
		case ctx.Err() != nil:
			return fmt.Errorf("error downloading file: %w", ctx.Err())
		case errors.Is(context.Cause(attemptCtx), errStalled):
			return retryable(fmt.Errorf("error downloading file: %w", errStalled))
		}
		return retryable(fmt.Errorf("error downloading file: %w", copyErr))
	}
	if closeErr != nil {
		return fmt.Errorf("error closing file: %w", closeErr)
	}
	if p.total >= 0 && p.offset != p.total {
		return retryable(fmt.Errorf("error downloading file: %w: got %d of %d bytes",
			io.ErrUnexpectedEOF, p.offset, p.total))
	}
	if p.total < 0 {
		p.total = p.offset
	}
	return finish(a, d, p)
}

// finish checks a complete partial and moves it into place.
func finish(a *DownloaderArgs, d *downloadDeps, p *partial) error {
	info, err := os.Stat(p.path)
	if err != nil {
		return fmt.Errorf("error checking download: %w", err)
	}
	if info.Size() != p.total {
		p.discard("size does not match")
		return fmt.Errorf("download incomplete: expected %d bytes, got %d", p.total, info.Size())
	}
	if p.check != nil {
		if err := p.check.catchUp(a.ctxOrBackground(), p.path, p.total); err != nil {
			return err
		}
		if got, ok := p.check.matches(); !ok {
			if p.spliced && !p.check.retriedClean {
				// Bytes from more than one attempt are the likelier fault,
				// so the file is fetched once more in one piece.
				p.check.retriedClean = true
				log.Warn().Str("algorithm", p.check.algo).Str("got", got).Str("published", p.check.want).
					Msgf("resumed download does not match its published hash, fetching it again: %s",
						filepath.Base(a.finalPath))
				p.discard("hash mismatch after resuming")
				p.spliced = false
				p.check.reset()
				return errRestartForHash
			}
			// The size matched and the bytes came in one piece, so the
			// published hash is the likelier thing to be wrong: a server
			// whose file changed without being hashed again.
			log.Warn().Str("algorithm", p.check.algo).Str("got", got).Str("published", p.check.want).
				Msgf("download does not match its published hash, installing it anyway: %s",
					filepath.Base(a.finalPath))
		} else {
			log.Debug().Str("algorithm", p.check.algo).Msgf("download matches published hash: %s", a.finalPath)
		}
	}
	if a.finalPath == a.tempPath {
		p.complete = true
		p.save(d.clock.Now())
		return nil
	}
	if err := os.Rename(a.tempPath, a.finalPath); err != nil {
		p.discard("could not be moved into place")
		return fmt.Errorf("error renaming temp file: %w", err)
	}
	p.discardSidecar()
	return nil
}

func (a *DownloaderArgs) ctxOrBackground() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

// openPartialFile opens the partial for writing at start, dropping anything
// past it. Resuming never creates the file or grows it: a partial that went
// missing or shrank since it was loaded returns errPartialShort, since
// padding it would put zeros in the game. Only a regular file in the
// partial's own folder is opened; a link or anything else under its name is
// refused before a byte of it is touched.
func openPartialFile(path string, start int64) (*os.File, error) {
	what := "error resuming file"
	flag := os.O_WRONLY
	if start == 0 {
		what = "error creating file"
		flag |= os.O_CREATE
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	if info, statErr := root.Lstat(name); statErr == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", what, errPartialNotFile)
	}
	file, err := root.OpenFile(name, flag, 0o644)
	if start > 0 && errors.Is(err, fs.ErrNotExist) {
		return nil, errPartialShort
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	// What was opened must still be the regular file under the name, not
	// one a link swapped in between the check and the open led to.
	if named, statErr := root.Lstat(name); statErr != nil || !named.Mode().IsRegular() || !os.SameFile(info, named) {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", what, errPartialNotFile)
	}
	if info.Size() < start {
		_ = file.Close()
		return nil, errPartialShort
	}
	if info.Size() > start {
		if err := file.Truncate(start); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("%s: %w", what, err)
		}
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return file, nil
}

// diskWriteError is a write to the partial that failed, as opposed to a
// failure reading from the source, so it is told apart from a dropped
// connection whatever error type the source returns.
type diskWriteError struct {
	err error
}

func (e *diskWriteError) Error() string { return e.err.Error() }

func (e *diskWriteError) Unwrap() error { return e.err }

// diskWriter writes to the partial and feeds the hash check exactly the
// bytes that landed, so the check always covers the file up to its end.
type diskWriter struct {
	file  *os.File
	check *hashCheck
}

func (w *diskWriter) Write(b []byte) (int, error) {
	n, err := w.file.Write(b)
	w.check.add(b[:n])
	if err != nil {
		return n, &diskWriteError{err: err}
	}
	return n, nil
}

// hashCheck is the running digest of a download, checked against the one its
// source published. It lives as long as the download, across attempts, so a
// retry never hashes again what an earlier attempt already covered.
type hashCheck struct {
	h     hash.Hash
	newFn func() hash.Hash
	want  string
	algo  string
	// covered is how many bytes from the start of the partial h has seen.
	covered int64
	// retriedClean is set once the download was fetched again from zero
	// after a mismatch.
	retriedClean bool
}

func newHashCheck(published FileHash) *hashCheck {
	h, want, algo := published.pick()
	if h == nil {
		return nil
	}
	return &hashCheck{h: h, want: want, algo: algo, newFn: hashFactory(algo)}
}

func hashFactory(algo string) func() hash.Hash {
	switch algo {
	case "sha1":
		return sha1.New
	case "md5":
		return md5.New
	default:
		return func() hash.Hash { return crc32.NewIEEE() }
	}
}

func (c *hashCheck) reset() {
	if c == nil {
		return
	}
	c.h = c.newFn()
	c.covered = 0
}

func (c *hashCheck) add(b []byte) {
	if c == nil {
		return
	}
	_, _ = c.h.Write(b)
	c.covered += int64(len(b))
}

func (c *hashCheck) matches() (got string, ok bool) {
	got = hex.EncodeToString(c.h.Sum(nil))
	return got, got == c.want
}

// catchUp brings the digest up to offset by reading the partial from where
// it last got to. A digest past offset, after the partial was cut back or
// restarted, starts again from zero. It stops when ctx ends.
func (c *hashCheck) catchUp(ctx context.Context, path string, offset int64) error {
	if c == nil {
		return nil
	}
	if c.covered > offset {
		c.reset()
	}
	if c.covered == offset {
		return nil
	}
	f, err := os.Open(path) //nolint:gosec // the checked partial path
	if errors.Is(err, fs.ErrNotExist) {
		return errPartialShort
	}
	if err != nil {
		return fmt.Errorf("error reading partial download: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(c.covered, io.SeekStart); err != nil {
		return fmt.Errorf("error reading partial download: %w", err)
	}
	buf := make([]byte, writeBufferSize)
	for c.covered < offset {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("hashing partial download: %w", err)
		}
		n, readErr := f.Read(buf[:min(int64(len(buf)), offset-c.covered)])
		c.add(buf[:n])
		if errors.Is(readErr, io.EOF) && c.covered < offset {
			return errPartialShort
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("error reading partial download: %w", readErr)
		}
	}
	return nil
}

// checkDownloadSpace refuses a download of known size that would leave less
// than downloadHeadroom free. An archive also needs room for what it expands
// to, estimated as its own size; extraction enforces the real figure.
func checkDownloadSpace(dir string, archive bool, p *partial, d *downloadDeps) error {
	if p.total < 0 {
		return nil
	}
	free, err := d.freeSpace(dir)
	if err != nil {
		log.Warn().Err(err).Msgf("could not read free space for %s", dir)
		return nil
	}
	need := addSaturating(uint64(p.total-p.offset), downloadHeadroom) //nolint:gosec // offset never passes total
	if archive {
		need = addSaturating(need, uint64(p.total))
	}
	if free < need {
		return fmt.Errorf("%w: %d MB free in %s, need %d MB",
			ErrInsufficientSpace, free/(1024*1024), dir, need/(1024*1024))
	}
	return nil
}

// checkRoom refuses a write of n bytes that would leave less than
// downloadHeadroom free. Without a reading the write goes ahead.
func checkRoom(dir string, d *downloadDeps, n uint64) error {
	free, err := d.freeSpace(dir)
	if err != nil {
		return nil //nolint:nilerr // an unreadable disk is not a full one
	}
	if free < addSaturating(downloadHeadroom, n) {
		return fmt.Errorf("%w: %d MB free in %s", ErrInsufficientSpace, free/(1024*1024), dir)
	}
	return nil
}

// copyFilled copies src to dst through buf, writing only full buffers, or
// what is left at the end or when reading fails. read gets the running count
// of bytes read after each read. wrote sees each chunk before it is written
// and stops the copy by returning an error. It returns the bytes written.
func copyFilled(
	dst io.Writer,
	src io.Reader,
	buf []byte,
	read func(int64),
	wrote func([]byte) error,
) (int64, error) {
	var written int64
	for {
		filled := 0
		var readErr error
		for filled < len(buf) && readErr == nil {
			var n int
			n, readErr = src.Read(buf[filled:])
			if n > 0 {
				filled += n
				if read != nil {
					read(written + int64(filled))
				}
			}
		}
		if filled > 0 {
			chunk := buf[:filled]
			if wrote != nil {
				if err := wrote(chunk); err != nil {
					return written, err
				}
			}
			n, err := dst.Write(chunk)
			written += int64(n)
			if err != nil {
				return written, err //nolint:wrapcheck // callers wrap with what was being written
			}
		}
		if errors.Is(readErr, io.EOF) {
			return written, nil
		}
		if readErr != nil {
			return written, readErr //nolint:wrapcheck // callers wrap with what was being read
		}
	}
}

// pathLocks are the destinations a download is working on, each with a
// channel closed when it is released.
//
//nolint:gochecknoglobals // one table for the process, like the disk it guards
var pathLocks = struct {
	held map[string]chan struct{}
	mu   syncutil.Mutex
}{held: make(map[string]chan struct{})}

// lockPath waits until no other download holds p, or ctx ends, and takes it.
// The returned func releases it.
func lockPath(ctx context.Context, p string) (func(), error) {
	for {
		pathLocks.mu.Lock()
		busy, held := pathLocks.held[p]
		if !held {
			release := make(chan struct{})
			pathLocks.held[p] = release
			pathLocks.mu.Unlock()
			return func() {
				pathLocks.mu.Lock()
				delete(pathLocks.held, p)
				pathLocks.mu.Unlock()
				close(release)
			}, nil
		}
		pathLocks.mu.Unlock()
		log.Debug().Msgf("waiting for an earlier download of %s to stop", p)
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for an earlier download: %w", ctx.Err())
		}
	}
}

// tryLockPaths takes every path in paths at once, without waiting. It returns
// false, taking none, when another download holds any of them.
func tryLockPaths(paths []string) (release func(), ok bool) {
	pathLocks.mu.Lock()
	defer pathLocks.mu.Unlock()
	for _, p := range paths {
		if _, held := pathLocks.held[p]; held {
			return nil, false
		}
	}
	taken := make(map[string]chan struct{}, len(paths))
	for _, p := range paths {
		ch := make(chan struct{})
		pathLocks.held[p] = ch
		taken[p] = ch
	}
	return func() {
		pathLocks.mu.Lock()
		for p := range taken {
			delete(pathLocks.held, p)
		}
		pathLocks.mu.Unlock()
		for _, ch := range taken {
			close(ch)
		}
	}, true
}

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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/jonboulle/clockwork"
)

const (
	// errorBodyMax caps how much of a refused reply is read.
	errorBodyMax = 64 << 10
	// maxRetries is how many times a rate-limited or unavailable reply is
	// retried.
	maxRetries = 3
	// maxRetryWait caps the wait a Retry-After header may ask for.
	maxRetryWait = 60 * time.Second
	// defaultRetryWait is the wait when Retry-After is missing.
	defaultRetryWait = 5 * time.Second
	// imageGap is the pause between image requests, to keep the load on the
	// image server polite.
	imageGap = 250 * time.Millisecond
	// maxRedirects caps the redirects one request may follow.
	maxRedirects = 5
	// headerTimeout bounds the wait for a reply's headers.
	headerTimeout = 30 * time.Second
	// stallTimeout ends a download when one read waits this long, so a
	// stalled transfer fails while a slow one that keeps moving does not.
	stallTimeout = 60 * time.Second
)

var (
	// ErrNotFound means the server has no such file.
	ErrNotFound = errors.New("launchbox: not found")
	// ErrRateLimited means the server kept refusing for too many requests.
	ErrRateLimited = errors.New("launchbox: rate limited")
	// ErrBusy means the server failed one request.
	ErrBusy = errors.New("launchbox: server unavailable")
	// errForeignURL means a request would leave the configured server or
	// drop to a weaker scheme.
	errForeignURL = errors.New("launchbox: link is not on the server")
	// errTooManyRedirects means a request kept being redirected.
	errTooManyRedirects = errors.New("launchbox: too many redirects")
	// errTooLarge means a reply was larger than its limit.
	errTooLarge = errors.New("launchbox: reply too large")
	// errStalled means a reply stopped sending for stallTimeout.
	errStalled = errors.New("launchbox: transfer stalled")
)

// fatal reports whether an error ends the whole run rather than one row.
func fatal(err error) bool {
	return errors.Is(err, ErrRateLimited)
}

// client sends requests to one server, one at a time. It never puts a
// request URL in an error.
type client struct {
	last   time.Time
	hc     *http.Client
	clock  clockwork.Clock
	base   string
	host   string
	scheme string
	gap    time.Duration
	mu     syncutil.Mutex
}

func newClient(hc *http.Client, clock clockwork.Clock, base string, gap time.Duration) *client {
	if hc == nil {
		// No overall timeout: the metadata archive is large and a slow link
		// takes minutes. The headers and each read are bounded instead.
		var base http.RoundTripper
		if t, ok := http.DefaultTransport.(*http.Transport); ok {
			t = t.Clone()
			t.ResponseHeaderTimeout = headerTimeout
			base = t
		}
		hc = &http.Client{Transport: useragent.Transport(base)}
	}
	base = strings.TrimRight(base, "/")
	c := &client{clock: clock, base: base, gap: gap}
	if u, err := url.Parse(base); err == nil {
		c.host, c.scheme = strings.ToLower(u.Host), u.Scheme
	}
	// A copy, so a caller's client keeps its own redirect policy.
	own := *hc
	own.CheckRedirect = c.checkRedirect
	c.hc = &own
	return c
}

// checkRedirect holds every redirect to the configured server, so a reply
// cannot send the client to another host or a weaker scheme.
func (c *client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errTooManyRedirects
	}
	if !c.onServer(req.URL) {
		return errForeignURL
	}
	return nil
}

// onServer reports whether u is on the configured server: the same host,
// no credentials, and https unless the server itself is plain http.
func (c *client) onServer(u *url.URL) bool {
	if u.User != nil || !strings.EqualFold(u.Host, c.host) {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && c.scheme == "http")
}

// pace waits until the gap since the last request has passed.
func (c *client) pace(ctx context.Context) error {
	if c.gap <= 0 {
		return nil
	}
	c.mu.Lock()
	now := c.clock.Now()
	next := c.last.Add(c.gap)
	if next.Before(now) {
		next = now
	}
	c.last = next
	c.mu.Unlock()
	if wait := next.Sub(now); wait > 0 {
		return c.sleep(ctx, wait)
	}
	return nil
}

func (c *client) sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("launchbox: %w", ctx.Err())
	case <-c.clock.After(d):
		return nil
	}
}

// get sends a GET for path on the server, retrying a rate-limited or
// unavailable reply. It returns the open reply for a 200 or a 304; the
// caller closes the body. label names the request in an error.
func (c *client) get(ctx context.Context, path, label string, header http.Header) (*http.Response, error) {
	reqURL := c.base + path
	u, err := url.Parse(reqURL)
	if err != nil || !c.onServer(u) {
		return nil, errForeignURL
	}
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		reqCtx, cancel := context.WithCancelCause(ctx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, http.NoBody)
		if err != nil {
			cancel(nil)
			return nil, fmt.Errorf("launchbox: %s: build request failed", label)
		}
		for k, v := range header {
			req.Header[k] = v
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			cancel(nil)
			return nil, fmt.Errorf("launchbox: %s: %w", label, stripURL(err))
		}
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotModified {
			resp.Body = c.watch(reqCtx, cancel, resp.Body)
			return resp, nil
		}
		_, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		cancel(nil)
		if readErr != nil {
			return nil, fmt.Errorf("launchbox: %s: read reply: %w", label, stripURL(readErr))
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusServiceUnavailable
		if retryable && attempt < maxRetries {
			if err := c.sleep(ctx, retryAfter(resp.Header.Get("Retry-After"), c.clock.Now())); err != nil {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%w (%s)", statusError(resp.StatusCode), label)
	}
}

// stallBody fails a read that waits longer than stallTimeout by cancelling
// its request.
type stallBody struct {
	rc     io.ReadCloser
	ctx    context.Context //nolint:containedctx // the request's own context
	timer  clockwork.Timer
	cancel context.CancelCauseFunc
}

func (c *client) watch(ctx context.Context, cancel context.CancelCauseFunc, rc io.ReadCloser) *stallBody {
	timer := c.clock.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	timer.Stop()
	return &stallBody{rc: rc, ctx: ctx, timer: timer, cancel: cancel}
}

func (b *stallBody) Read(p []byte) (int, error) {
	b.timer.Reset(stallTimeout)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	if err != nil && errors.Is(context.Cause(b.ctx), errStalled) {
		return n, errStalled
	}
	return n, err //nolint:wrapcheck // the caller labels it
}

func (b *stallBody) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel(nil)
	return err //nolint:wrapcheck // closing a reply
}

// download streams a reply into w, so a large file is never held in memory,
// and returns its first bytes for type sniffing and the size written. A
// reply over limit is an error; w then holds a partial copy the caller
// discards.
func (c *client) download(
	ctx context.Context, path, label string, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	resp, err := c.get(ctx, path, label, nil)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("launchbox: %s: unexpected HTTP %d", label, resp.StatusCode)
	}
	return copyLimited(resp.Body, label, limit, w)
}

// copyLimited copies at most limit bytes of r into w, returning the first
// bytes and the size. More than limit bytes is errTooLarge.
func copyLimited(r io.Reader, label string, limit int64, w io.Writer) (head []byte, n int64, err error) {
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(r, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("launchbox: %s: read reply: %w", label, stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("launchbox: %s: write reply: %w", label, writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(r, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("launchbox: %s: read reply: %w", label, stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("%w (%s, over %d bytes)", errTooLarge, label, limit)
	}
	return head, n, nil
}

// retryAfter reads a Retry-After header, in seconds or as a date, capped at
// maxRetryWait.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	wait := defaultRetryWait
	if secs, err := strconv.Atoi(v); err == nil {
		wait = time.Duration(min(secs, int(maxRetryWait/time.Second))) * time.Second
	} else if at, err := http.ParseTime(v); err == nil {
		wait = at.Sub(now)
	}
	return min(max(wait, 0), maxRetryWait)
}

// stripURL drops the request URL a transport error carries, keeping the
// cause.
func stripURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return errors.New("request timed out")
		}
		return fmt.Errorf("%s failed: %w", urlErr.Op, stripURL(urlErr.Err))
	}
	return err
}

// statusError maps a refused reply to an error. The body is never quoted:
// it can echo the request.
func statusError(code int) error {
	switch {
	case code == http.StatusNotFound || code == http.StatusGone || code == http.StatusForbidden:
		return ErrNotFound
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	default:
		return fmt.Errorf("launchbox: HTTP %d", code)
	}
}

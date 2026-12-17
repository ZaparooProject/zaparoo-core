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

// Package vps matches pinball tables to the Virtual Pinball Spreadsheet, a
// public database of real and original pinball machines, and stores their
// metadata, backglass and playfield images. The database is one JSON file,
// downloaded again only when the server says it changed.
package vps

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

// ScraperID names this scraper in media.scrape and its status.
const ScraperID = "vps"

const (
	// errorBodyMax caps how much of a refused reply is read.
	errorBodyMax = 4 << 10
	// maxRetries is how many times a rate-limited request is retried.
	maxRetries = 3
	// maxRetryWait caps the wait a Retry-After header may ask for.
	maxRetryWait = 60 * time.Second
	// defaultRetryWait is the wait when Retry-After is missing.
	defaultRetryWait = 10 * time.Second
	// defaultGap is the pause between requests, so a large library's images
	// are fetched without hammering the server.
	defaultGap = 200 * time.Millisecond
	// maxRedirects bounds a redirect chain.
	maxRedirects = 10
)

var (
	// ErrNotFound means the server has no such file.
	ErrNotFound = errors.New("vps: not found")
	// ErrRateLimited means the server kept refusing for too many requests.
	ErrRateLimited = errors.New("vps: rate limited")
	// ErrBusy means the server failed; a later run may succeed.
	ErrBusy = errors.New("vps: server unavailable")
)

// fatal reports whether an error ends the whole run rather than one table.
func fatal(err error) bool {
	return errors.Is(err, ErrRateLimited)
}

// client sends requests one at a time. It never puts a request URL in an
// error, since a configured mirror's address may carry a login.
type client struct {
	last  time.Time
	hc    *http.Client
	clock clockwork.Clock
	gap   time.Duration
	mu    syncutil.Mutex
	// sending serialises requests: one connection at a time.
	sending syncutil.Mutex
}

func newClient(hc *http.Client, clock clockwork.Clock, gap time.Duration) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Minute, Transport: useragent.Transport(nil)}
	}
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	// A copy, so the caller's client keeps its own redirect policy.
	own := *hc
	c := &client{hc: &own, clock: clock, gap: gap}
	own.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		// A reply may only be sent on within the server first asked, and
		// never down from https to plain http.
		first := via[0].URL
		if !strings.EqualFold(req.URL.Host, first.Host) || (first.Scheme == "https" && req.URL.Scheme != "https") {
			return errors.New("redirect off the configured server refused")
		}
		// A followed redirect is another request, so it keeps the gap too.
		return c.pace(req.Context())
	}
	return c
}

// pace waits until the gap since the last request was sent has passed. The
// caller holds sending.
func (c *client) pace(ctx context.Context) error {
	if c.gap <= 0 {
		return nil
	}
	c.mu.Lock()
	wait := c.last.Add(c.gap).Sub(c.clock.Now())
	c.mu.Unlock()
	if wait > 0 {
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.last = c.clock.Now()
	c.mu.Unlock()
	return nil
}

func (c *client) sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("vps: %w", ctx.Err())
	case <-c.clock.After(d):
		return nil
	}
}

// get sends a request, retrying a rate-limited one, and returns the open
// reply for a 200. The caller closes its body. label names the request in
// errors.
func (c *client) get(ctx context.Context, reqURL, label, accept string) (*http.Response, error) {
	c.sending.Lock()
	defer c.sending.Unlock()
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("vps: %s: build request failed", label)
		}
		req.Header.Set("Accept", accept)
		resp, err := c.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("vps: %s: %w", label, stripURL(err))
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRetries {
			_ = resp.Body.Close()
			if err := c.sleep(ctx, retryAfter(resp.Header.Get("Retry-After"), c.clock.Now())); err != nil {
				return nil, err
			}
			continue
		}
		// The body is drained a little so the connection can be reused; its
		// text is not kept, since nothing in it is needed.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w (%s)", statusError(resp.StatusCode), label)
	}
}

// readAll reads a whole reply of at most limit bytes.
func (c *client) readAll(ctx context.Context, reqURL, label string, limit int64) ([]byte, error) {
	resp, err := c.get(ctx, reqURL, label, "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("vps: %s: read reply: %w", label, stripURL(err))
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("vps: %s: reply larger than %d bytes", label, limit)
	}
	return body, nil
}

// download streams a reply into w, so a large file is never held in memory,
// and returns its first bytes for type sniffing and the size written. A
// reply over limit is an error; w then holds a partial copy the caller
// discards.
func (c *client) download(
	ctx context.Context, reqURL, label, accept string, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	resp, err := c.get(ctx, reqURL, label, accept)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > limit {
		return nil, 0, fmt.Errorf("vps: %s: reply larger than %d bytes", label, limit)
	}
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("vps: %s: read reply: %w", label, stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("vps: %s: write reply: %w", label, writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("vps: %s: read reply: %w", label, stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("vps: %s: reply larger than %d bytes", label, limit)
	}
	return head, n, nil
}

// retryAfter reads a Retry-After header, in seconds or as a date, capped at
// maxRetryWait.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	wait := defaultRetryWait
	if secs, err := strconv.Atoi(v); err == nil {
		wait = time.Duration(secs) * time.Second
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
		// The cause is kept in the chain, so a cancellation is still seen as
		// one; it carries no URL.
		return fmt.Errorf("%s failed: %w", urlErr.Op, stripURL(urlErr.Err))
	}
	return err
}

// statusError maps a refused reply to an error.
func statusError(code int) error {
	switch {
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	default:
		return fmt.Errorf("vps: HTTP %d", code)
	}
}

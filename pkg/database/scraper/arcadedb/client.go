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

// Package arcadedb scrapes arcade metadata and artwork from the Arcade
// Database (adb.arcadeitalia.net). Rows are matched by MAME set name only, one
// set per request, so a file the set names do not describe is left alone. It
// talks to a public server, so it only runs when asked.
package arcadedb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/jonboulle/clockwork"
)

// ScraperID names this scraper in media.scrape and its status.
const ScraperID = "arcadedb"

// DefaultBaseURL is the public Arcade Database server.
const DefaultBaseURL = config.DefaultArcadeDBBaseURL

const (
	// queryPath is the scraper service. It answers one set per request.
	queryPath = "/service_scraper.php"
	// maxReplyBytes bounds a JSON reply. One set's reply is a few KB; the
	// longest histories stay well under 1 MB.
	maxReplyBytes = 4 << 20
	// errorBodyMax caps how much of a refused reply is read.
	errorBodyMax = 64 << 10
	// maxRetries is how many times a rate-limited or maintenance reply is
	// retried.
	maxRetries = 3
	// maxRetryWait caps the wait a Retry-After header may ask for.
	maxRetryWait = 60 * time.Second
	// defaultRetryWait is the wait when Retry-After is missing.
	defaultRetryWait = 5 * time.Second
	// defaultGap is the pause between requests. The service asks scrapers
	// to keep to one connection; a short gap keeps the load polite.
	defaultGap = 500 * time.Millisecond
	// maxRedirects caps the redirects one request may follow.
	maxRedirects = 5
)

var (
	// ErrNotFound means the server knows no such set or file.
	ErrNotFound = errors.New("arcadedb: not found")
	// ErrRateLimited means the server kept refusing for too many requests.
	ErrRateLimited = errors.New("arcadedb: rate limited")
	// ErrMaintenance means the server is down for maintenance; a later run
	// may succeed.
	ErrMaintenance = errors.New("arcadedb: server under maintenance")
	// ErrBusy means the server failed one request.
	ErrBusy = errors.New("arcadedb: server unavailable")
	// ErrUnreachable is a request that got no reply: the connection failed
	// or timed out.
	ErrUnreachable = errors.New("arcadedb: server unreachable")
	// errForeignURL means a reply linked a file somewhere other than the
	// configured server, or over a weaker scheme.
	errForeignURL = errors.New("arcadedb: media link is not on the server")
	// errTooManyRedirects means a request kept being redirected.
	errTooManyRedirects = errors.New("arcadedb: too many redirects")
)

// fatal reports whether an error ends the whole run rather than one set.
func fatal(err error) bool {
	return errors.Is(err, ErrRateLimited) || errors.Is(err, ErrMaintenance)
}

// client sends requests one at a time. It never puts a request URL in an
// error.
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
		hc = &http.Client{Timeout: 60 * time.Second, Transport: useragent.Transport(nil)}
	}
	if base == "" {
		base = DefaultBaseURL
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

// checkRedirect holds every redirect to the rules a media link must meet,
// so a reply cannot send the client to another host or a weaker scheme.
func (c *client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errTooManyRedirects
	}
	if !c.onServer(req.URL) {
		return errForeignURL
	}
	return nil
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
		return fmt.Errorf("arcadedb: %w", ctx.Err())
	case <-c.clock.After(d):
		return nil
	}
}

// do sends a GET, retrying a rate-limited or maintenance reply, and returns
// the open reply for a 200. label names the request in an error. The caller
// closes the body.
func (c *client) do(ctx context.Context, reqURL, label, accept string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("arcadedb: %s: build request failed", label)
		}
		req.Header.Set("Accept", accept)
		resp, err := c.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, errForeignURL) || errors.Is(err, errTooManyRedirects) {
				return nil, fmt.Errorf("arcadedb: %s: %w", label, stripURL(err))
			}
			return nil, fmt.Errorf("%w (%s): %w", ErrUnreachable, label, stripURL(err))
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		excerpt, readErr := io.ReadAll(io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("arcadedb: %s: read reply: %w", label, stripURL(readErr))
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusServiceUnavailable
		if retryable && attempt < maxRetries {
			if err := c.sleep(ctx, retryAfter(resp.Header.Get("Retry-After"), c.clock.Now())); err != nil {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%w (%s)", statusError(resp.StatusCode, excerpt), label)
	}
}

// query reads one set's reply. A set the server does not know is
// ErrNotFound.
func (c *client) query(ctx context.Context, setName string) (*game, error) {
	q := url.Values{"ajax": {"query_mame"}, "lang": {"en"}, "game_name": {setName}}
	resp, err := c.do(ctx, c.base+queryPath+"?"+q.Encode(), "query", "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("arcadedb: query: read reply: %w", stripURL(err))
	}
	if len(body) > maxReplyBytes {
		return nil, fmt.Errorf("arcadedb: query: reply larger than %d bytes", maxReplyBytes)
	}
	return parseReply(body, setName)
}

// mediaURL checks a reply's media link and returns it in a form fit to
// request: on the configured server's host, over https unless the server
// itself is plain http.
func (c *client) mediaURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 800 {
		return "", errForeignURL
	}
	u, err := url.Parse(raw)
	if err != nil || !c.onServer(u) {
		return "", errForeignURL
	}
	u.Fragment = ""
	return u.String(), nil
}

// onServer reports whether u is on the configured server: the same host,
// no credentials, and https unless the server itself is plain http.
func (c *client) onServer(u *url.URL) bool {
	if u.User != nil || !strings.EqualFold(u.Host, c.host) {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && c.scheme == "http")
}

// download streams a media reply into w, so a large file is never held in
// memory, and returns its first bytes for type sniffing and the size
// written. A reply over limit is an error; w then holds a partial copy the
// caller discards.
func (c *client) download(
	ctx context.Context, rawURL string, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	target, err := c.mediaURL(rawURL)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.do(ctx, target, "media", "*/*")
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("arcadedb: media: read reply: %w", stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("arcadedb: media: write reply: %w", writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("arcadedb: media: read reply: %w", stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("arcadedb: media: reply larger than %d bytes", limit)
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
		return fmt.Errorf("%s failed: %w", urlErr.Op, stripURL(urlErr.Err))
	}
	return err
}

// statusError maps a refused reply to an error. The service answers an
// unknown or malformed set name with 400 and an HTML page.
func statusError(code int, body []byte) error {
	switch {
	case code == http.StatusNotFound || code == http.StatusBadRequest:
		return ErrNotFound
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code == http.StatusServiceUnavailable:
		return ErrMaintenance
	case code >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	default:
		return fmt.Errorf("arcadedb: HTTP %d: %s", code, errorText(body))
	}
}

// errorText is a short excerpt of an error body, without links or markup.
func errorText(body []byte) string {
	s := strings.TrimSpace(string(body[:min(len(body), 160)]))
	if strings.Contains(s, "://") || bytes.ContainsAny(body[:min(len(body), 160)], "<>") {
		return "error reply"
	}
	return strings.ToValidUTF8(s, "")
}

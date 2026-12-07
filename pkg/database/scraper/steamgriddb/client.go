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

// Package steamgriddb downloads game art from SteamGridDB. It needs the
// user's own API key, saved with settings.auth.login. The key travels in the
// Authorization header to the configured server only, never to the image
// host, and never appears in a stored value, an error or a log.
package steamgriddb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/jonboulle/clockwork"
)

// ScraperID names this scraper in media.scrape and its status.
const ScraperID = "steamgriddb"

const (
	// maxReplyBytes bounds a JSON reply. A popular game's image list is a
	// few hundred kilobytes.
	maxReplyBytes = 8 << 20
	// errorBodyMax caps how much of a refused reply is read for its error.
	errorBodyMax = 64 << 10
	// maxRetries is how many times a rate-limited request is retried.
	maxRetries = 3
	// maxRetryWait caps the wait a Retry-After header may ask for.
	maxRetryWait = 60 * time.Second
	// defaultRetryWait is the wait when Retry-After is missing.
	defaultRetryWait = 10 * time.Second
	// defaultGap is the pause between requests, so a large library is
	// fetched over one connection without hammering the server.
	defaultGap = 500 * time.Millisecond
	// maxImagePathLen bounds an image address's path.
	maxImagePathLen = 512
)

var (
	// ErrNotFound means the server knows no such game or image.
	ErrNotFound = errors.New("steamgriddb: not found")
	// ErrRateLimited means the server kept refusing for too many requests.
	ErrRateLimited = errors.New("steamgriddb: rate limited")
	// ErrBadLogin means the server refused the API key.
	ErrBadLogin = errors.New("steamgriddb: API key refused")
	// ErrNoLogin means no API key is saved.
	ErrNoLogin = errors.New("steamgriddb: no API key saved; add one with settings.auth.login")
	// ErrInsecureServer means the configured server is plain http to a
	// public host, so the key is not sent.
	ErrInsecureServer = errors.New(
		"steamgriddb: base_url is plain http to a public host; the API key is not sent")
	// ErrBusy means the server failed; a later run may succeed.
	ErrBusy = errors.New("steamgriddb: server unavailable")
)

// fatal reports whether an error ends the whole run rather than one game.
func fatal(err error) bool {
	return errors.Is(err, ErrRateLimited) || errors.Is(err, ErrBadLogin)
}

// client sends requests one at a time. It never puts a request URL in an
// error, and sends the key only to the configured server.
type client struct {
	last   time.Time
	hc     *http.Client
	clock  clockwork.Clock
	images *url.URL
	base   string
	host   string
	key    string
	gap    time.Duration
	mu     syncutil.Mutex
	// sending serialises requests: one connection at a time.
	sending syncutil.Mutex
	// keyAccepted is set once the server answered a request carrying the key.
	keyAccepted atomic.Bool
}

// used reports whether the server has accepted the key during this run.
func (c *client) used() bool {
	return c.keyAccepted.Load()
}

func newClient(hc *http.Client, clock clockwork.Clock, base, images, key string, gap time.Duration) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second, Transport: useragent.Transport(nil)}
	}
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	if base == "" {
		base = config.DefaultSteamGridDBBaseURL
	}
	if images == "" {
		images = config.DefaultSteamGridDBImagesURL
	}
	base = strings.TrimRight(base, "/")
	host := ""
	if u, err := url.Parse(base); err == nil {
		host = u.Host
	}
	imagesURL, err := url.Parse(strings.TrimRight(images, "/"))
	if err != nil || imagesURL.Host == "" {
		imagesURL = nil
	}
	// A copy, so the caller's client keeps its own redirect policy.
	own := *hc
	own.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		// The key is in a header, so a redirect that would carry it to another
		// host or down to plain http is refused rather than followed.
		if via[0].Header.Get("Authorization") != "" {
			downgrade := req.URL.Scheme == "http" && slices.ContainsFunc(via,
				func(r *http.Request) bool { return r.URL.Scheme == "https" })
			if req.URL.Host != host || !keyURLSafe(req.URL) || downgrade {
				return errors.New("redirect off the configured server refused")
			}
			return nil
		}
		// An image download may only be sent on within the image server.
		if imagesURL == nil || req.URL.Scheme != imagesURL.Scheme || !strings.EqualFold(req.URL.Host, imagesURL.Host) {
			return errors.New("redirect off the image server refused")
		}
		return nil
	}
	return &client{hc: &own, clock: clock, base: base, host: host, images: imagesURL, key: key, gap: gap}
}

// keyURLSafe reports whether the key may travel to u: https to any host, or
// plain http only to localhost or a private IP literal, the same rule as the
// other remote services.
func keyURLSafe(u *url.URL) bool {
	return u.Scheme == "https" || (u.Scheme == "http" && config.IsAllowedHTTPRemoteHost(u.Hostname()))
}

// keyTransportSafe is keyURLSafe for a base URL.
func keyTransportSafe(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	return err == nil && u.Host != "" && keyURLSafe(u)
}

// pace waits until the gap since the last request was sent has passed. The
// caller holds sending, so the gap is measured from when the wait ended, not
// from when it was due, and a late wake cannot shorten the next gap.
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
		return fmt.Errorf("steamgriddb: %w", ctx.Err())
	case <-c.clock.After(d):
		return nil
	}
}

// do sends a request, retrying a rate-limited one, and returns the open reply
// for a 200. The caller closes its body. withKey adds the key; label names
// the request in errors.
func (c *client) do(ctx context.Context, reqURL, label string, withKey bool, accept string) (*http.Response, error) {
	if withKey {
		if c.key == "" {
			return nil, ErrNoLogin
		}
		if !keyTransportSafe(c.base) {
			return nil, ErrInsecureServer
		}
	}
	c.sending.Lock()
	defer c.sending.Unlock()
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("steamgriddb: %s: build request failed", label)
		}
		req.Header.Set("Accept", accept)
		if withKey {
			req.Header.Set("Authorization", "Bearer "+c.key)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("steamgriddb: %s: %w", label, c.stripURL(err))
		}
		if resp.StatusCode == http.StatusOK {
			if withKey {
				c.keyAccepted.Store(true)
			}
			return resp, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRetries {
			// The status and header are all a retry needs.
			_ = resp.Body.Close()
			if err := c.sleep(ctx, retryAfter(resp.Header.Get("Retry-After"), c.clock.Now())); err != nil {
				return nil, err
			}
			continue
		}
		excerpt, readErr := io.ReadAll(io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("steamgriddb: %s: read reply: %w", label, c.stripURL(readErr))
		}
		return nil, fmt.Errorf("%w (%s)", c.statusError(resp.StatusCode, excerpt, withKey), label)
	}
}

// api calls one endpoint with the key and returns the data of its reply.
// endpoint is a path under the base URL, already escaped.
func (c *client) api(ctx context.Context, endpoint, label string, q url.Values) (json.RawMessage, error) {
	reqURL := c.base + endpoint
	if len(q) > 0 {
		reqURL += "?" + q.Encode()
	}
	resp, err := c.do(ctx, reqURL, label, true, "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("steamgriddb: %s: read reply: %w", label, c.stripURL(err))
	}
	if len(body) > maxReplyBytes {
		return nil, fmt.Errorf("steamgriddb: %s: reply larger than %d bytes", label, maxReplyBytes)
	}
	data, err := decodeEnvelope(body)
	if err != nil {
		return nil, fmt.Errorf("steamgriddb: %s: %w", label, err)
	}
	return data, nil
}

// imageURL checks an image address the server gave: it must be on the
// configured image host, with no login, query or dot segments, so a reply
// cannot send downloads anywhere else.
func (c *client) imageURL(raw string) (string, bool) {
	if c.images == nil {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	if u.Scheme != c.images.Scheme || !strings.EqualFold(u.Host, c.images.Host) || len(u.Path) > maxImagePathLen {
		return "", false
	}
	if !strings.HasPrefix(u.Path, c.images.Path+"/") || path.Clean(u.Path) != u.Path {
		return "", false
	}
	return u.String(), true
}

// download streams an image into w, so a large file is never held in
// memory, and returns its first bytes for type sniffing and the size
// written. It never sends the key. A reply over limit is an error; w then
// holds a partial copy the caller discards.
func (c *client) download(
	ctx context.Context, imageURL string, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	const label = "image"
	resp, err := c.do(ctx, imageURL, label, false, "image/*")
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("steamgriddb: %s: read reply: %w", label, c.stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("steamgriddb: %s: write reply: %w", label, writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("steamgriddb: %s: read reply: %w", label, c.stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("steamgriddb: %s: reply larger than %d bytes", label, limit)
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
// cause, and any text that holds the key.
func (c *client) stripURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return errors.New("request timed out")
		}
		// The cause is kept in the chain, so a cancellation is still seen as
		// one; it carries no URL.
		return fmt.Errorf("%s failed: %w", urlErr.Op, c.stripURL(urlErr.Err))
	}
	if c.key != "" && strings.Contains(err.Error(), c.key) {
		return errors.New("request failed")
	}
	return err
}

// statusError maps a refused reply to an error. Only a request that carried
// the key can have the key refused.
func (c *client) statusError(code int, body []byte, withKey bool) error {
	switch {
	case code == http.StatusNotFound:
		return ErrNotFound
	case withKey && (code == http.StatusUnauthorized || code == http.StatusForbidden):
		return ErrBadLogin
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	default:
		return fmt.Errorf("steamgriddb: HTTP %d: %s", code, c.errorText(body))
	}
}

// errorText is a short, key-free excerpt of an error body: the server's
// error messages when it sent them, else the start of the body. The whole
// body is checked, since the excerpt could cut the key in half.
func (c *client) errorText(body []byte) string {
	if c.key != "" && bytes.Contains(body, []byte(c.key)) {
		return "error reply"
	}
	s := envelopeErrors(body)
	if s == "" {
		s = string(body)
	}
	// The decoded messages are checked too, since JSON escapes can hide the
	// key in the raw body.
	if c.key != "" && strings.Contains(s, c.key) {
		return "error reply"
	}
	s = strings.TrimSpace(s[:min(len(s), 160)])
	if strings.Contains(strings.ToLower(s), "://") {
		return "error reply"
	}
	return strings.ToValidUTF8(s, "")
}

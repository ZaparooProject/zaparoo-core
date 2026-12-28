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

// Package hasheous scrapes game metadata from Hasheous. A file's hashes are
// looked up for free; with the application's client key, injected at build
// time, IGDB metadata and artwork come through the Hasheous IGDB proxy. The
// key travels in a header only, never to an image host, and never appears in
// an error or a log.
package hasheous

import (
	"bytes"
	"context"
	"encoding/json"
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
const ScraperID = "hasheous"

// DefaultBaseURL is the public Hasheous server.
const DefaultBaseURL = config.DefaultHasheousBaseURL

// clientKey is set at build time with -ldflags -X from a CI secret. A build
// from source has none and gets only the free hash lookup.
var clientKey string

// HasClientKey reports whether this build carries a Hasheous client key.
func HasClientKey() bool {
	return clientKey != ""
}

// keyHeader carries the client key.
const keyHeader = "X-Client-API-Key"

const (
	// maxReplyBytes bounds a JSON reply. An expanded IGDB game is well under
	// 1 MB.
	maxReplyBytes = 8 << 20
	// errorBodyMax caps how much of a refused reply is read for its error.
	errorBodyMax = 64 << 10
	// maxRetries is how many times a rate-limited request is retried.
	maxRetries = 3
	// maxRetryWait caps the wait a Retry-After header may ask for.
	maxRetryWait = 60 * time.Second
	// defaultRetryWait is the wait when Retry-After is missing.
	defaultRetryWait = 5 * time.Second
	// defaultGap is the pause between requests. The public server allows
	// 60 requests a minute by default.
	defaultGap = time.Second
)

var (
	// ErrNotFound means the server knows no such game or image.
	ErrNotFound = errors.New("hasheous: not found")
	// ErrRateLimited means the server kept refusing for too many requests.
	ErrRateLimited = errors.New("hasheous: rate limited")
	// ErrBadClientKey means the server refused this build's client key.
	ErrBadClientKey = errors.New("hasheous: client key refused")
	// ErrBusy means the server failed; a later run may succeed.
	ErrBusy = errors.New("hasheous: server unavailable")
)

// fatal reports whether an error ends the whole run rather than one game.
func fatal(err error) bool {
	return errors.Is(err, ErrRateLimited)
}

// client sends requests. It never puts a request URL in an error, and sends
// the client key only to the configured server's IGDB proxy.
type client struct {
	last  time.Time
	hc    *http.Client
	clock clockwork.Clock
	base  string
	host  string
	key   string
	gap   time.Duration
	mu    syncutil.Mutex
}

func newClient(hc *http.Client, clock clockwork.Clock, base, key string, gap time.Duration) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second, Transport: useragent.Transport(nil)}
	}
	if base == "" {
		base = DefaultBaseURL
	}
	base = strings.TrimRight(base, "/")
	host := ""
	if u, err := url.Parse(base); err == nil {
		host = u.Host
	}
	// A copy, so the caller's client keeps its own redirect policy.
	own := *hc
	own.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		// Image replies redirect to object storage: the key never follows a
		// request to another host, nor one downgraded to plain http.
		if req.URL.Host != host || !keyURLSafe(req.URL) {
			req.Header.Del(keyHeader)
		}
		return nil
	}
	return &client{hc: &own, clock: clock, base: base, host: host, key: key, gap: gap}
}

// keyURLSafe reports whether the client key may travel to u: https to any
// host, or plain http only to localhost or a private IP literal, the same
// rule as the other remote services.
func keyURLSafe(u *url.URL) bool {
	return u.Scheme == "https" || (u.Scheme == "http" && config.IsAllowedHTTPRemoteHost(u.Hostname()))
}

// keyTransportSafe is keyURLSafe for a base URL.
func keyTransportSafe(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	return err == nil && keyURLSafe(u)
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
		return fmt.Errorf("hasheous: %w", ctx.Err())
	case <-c.clock.After(d):
		return nil
	}
}

// request is one call to the server. withKey sends the client key; file asks
// for a file rather than JSON.
type request struct {
	query   url.Values
	method  string
	path    string
	body    []byte
	withKey bool
	file    bool
}

// label names the endpoint in an error: the path without its IDs.
func (r *request) label() string {
	parts := strings.Split(strings.Trim(r.path, "/"), "/")
	for i, p := range parts {
		if _, err := strconv.ParseInt(p, 10, 64); err == nil {
			parts[i] = "N"
		}
	}
	return strings.Join(parts, "/")
}

// do sends a request, retrying a rate-limited one, and returns the open reply
// for a 200. The caller closes its body.
func (c *client) do(ctx context.Context, r *request) (*http.Response, error) {
	if r.withKey && c.key == "" {
		return nil, ErrBadClientKey
	}
	reqURL := c.base + r.path
	if len(r.query) > 0 {
		reqURL += "?" + r.query.Encode()
	}
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		var body io.Reader = http.NoBody
		if r.body != nil {
			body = bytes.NewReader(r.body)
		}
		req, err := http.NewRequestWithContext(ctx, r.method, reqURL, body)
		if err != nil {
			return nil, fmt.Errorf("hasheous: %s: build request failed", r.label())
		}
		if r.file {
			req.Header.Set("Accept", "*/*")
		} else {
			req.Header.Set("Accept", "application/json")
		}
		if r.body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if r.withKey {
			req.Header.Set(keyHeader, c.key)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("hasheous: %s: %w", r.label(), c.stripURL(err))
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		excerpt, readErr := io.ReadAll(io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("hasheous: %s: read reply: %w", r.label(), c.stripURL(readErr))
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRetries {
			if err := c.sleep(ctx, retryAfter(resp.Header.Get("Retry-After"), c.clock.Now())); err != nil {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%w (%s)", c.statusError(resp.StatusCode, excerpt), r.label())
	}
}

// getJSON decodes a JSON reply into out.
func (c *client) getJSON(ctx context.Context, r *request, out any) error {
	resp, err := c.do(ctx, r)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return fmt.Errorf("hasheous: %s: read reply: %w", r.label(), c.stripURL(err))
	}
	if len(body) > maxReplyBytes {
		return fmt.Errorf("hasheous: %s: reply larger than %d bytes", r.label(), maxReplyBytes)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("hasheous: %s: unreadable reply: %w", r.label(), err)
	}
	return nil
}

// download streams a file reply into w, so a large file is never held in
// memory, and returns its first bytes for type sniffing and the size
// written. It never sends the client key. A reply over limit is an error; w
// then holds a partial copy the caller discards.
func (c *client) download(
	ctx context.Context, path string, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	r := &request{method: http.MethodGet, path: path, file: true}
	resp, err := c.do(ctx, r)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("hasheous: %s: read reply: %w", r.label(), c.stripURL(err))
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("hasheous: %s: write reply: %w", r.label(), writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("hasheous: %s: read reply: %w", r.label(), c.stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("hasheous: %s: reply larger than %d bytes", r.label(), limit)
	}
	return head, n, nil
}

// hashQuery is a hash lookup's body. Hashes are lowercase hex.
type hashQuery struct {
	MD5  string `json:"md5,omitempty"`
	SHA1 string `json:"sha1,omitempty"`
	CRC  string `json:"crc,omitempty"`
}

// lookupHash finds the game a file's hashes belong to. It needs no key.
func (c *client) lookupHash(ctx context.Context, q hashQuery) (*lookupReply, error) {
	body, err := json.Marshal(q)
	if err != nil {
		return nil, fmt.Errorf("hasheous: encode hash lookup: %w", err)
	}
	var out lookupReply
	err = c.getJSON(ctx, &request{
		method: http.MethodPost, path: "/api/v1/Lookup/ByHash",
		query: url.Values{"returnAllSources": {"true"}}, body: body,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// igdb reads one IGDB object through the proxy, expanding the named list
// fields into their objects.
func (c *client) igdb(ctx context.Context, typ string, id int64, expand string, out any) error {
	q := url.Values{"Id": {strconv.FormatInt(id, 10)}}
	if expand != "" {
		q.Set("expandColumns", expand)
	}
	return c.getJSON(ctx, &request{
		method: http.MethodGet, path: "/api/v1/MetadataProxy/IGDB/" + typ, query: q, withKey: true,
	}, out)
}

// searchGames searches IGDB for games on one platform. No result is
// ErrNotFound.
func (c *client) searchGames(ctx context.Context, platform int, title string) ([]igdbGame, error) {
	var out []igdbGame
	err := c.getJSON(ctx, &request{
		method: http.MethodGet,
		path:   "/api/v1/MetadataProxy/IGDB/Search/Platform/" + strconv.Itoa(platform) + "/Game",
		// The server pastes the text into a quoted IGDB query.
		query:   url.Values{"SearchString": {strings.ReplaceAll(title, `"`, "")}},
		withKey: true,
	}, &out)
	return out, err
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
		return errors.New(urlErr.Op + " failed: " + c.stripURL(urlErr.Err).Error())
	}
	if c.key != "" && strings.Contains(err.Error(), c.key) {
		return errors.New("request failed")
	}
	return err
}

// statusError maps a refused reply to an error.
func (c *client) statusError(code int, body []byte) error {
	switch {
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrBadClientKey
	case code == http.StatusTooManyRequests:
		return ErrRateLimited
	case code >= 500:
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	default:
		return fmt.Errorf("hasheous: HTTP %d: %s", code, c.errorText(body))
	}
}

// errorText is a short, key-free excerpt of an error body. The whole body is
// checked, since the excerpt could cut the key in half.
func (c *client) errorText(body []byte) string {
	if c.key != "" && bytes.Contains(body, []byte(c.key)) {
		return "error reply"
	}
	s := strings.TrimSpace(string(body[:min(len(body), 160)]))
	if strings.Contains(strings.ToLower(s), "://") {
		return "error reply"
	}
	return strings.ToValidUTF8(s, "")
}

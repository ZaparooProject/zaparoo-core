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

// Package screenscraper scrapes game metadata and artwork from
// ScreenScraper. Requests carry the application's developer credentials,
// injected at build time, and the user's own login when one is set. The
// server echoes every credential back in its replies and media URLs, so no
// URL it returns is ever stored or logged, and every error leaves the
// request URL out.
package screenscraper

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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
)

// ScraperID names this scraper in media.scrape and its status. It is also
// the provider name settings.auth.login takes.
const ScraperID = "screenscraper"

// DefaultBaseURL is the ScreenScraper API. The user's login is stored in
// auth.toml under the configured base URL.
const DefaultBaseURL = config.DefaultScreenScraperBaseURL

// Developer credentials are set at build time with -ldflags -X from CI
// secrets. A build from source has none, and the scraper refuses to run.
var (
	devID       string
	devPassword string
)

// HasDevCredentials reports whether this build carries developer
// credentials.
func HasDevCredentials() bool {
	return devID != "" && devPassword != ""
}

// maxReplyBytes bounds a JSON reply. A detailed game reply is about 500 KB.
const maxReplyBytes = 16 << 20

var (
	// ErrNoDevCredentials means this build has no developer credentials.
	ErrNoDevCredentials = errors.New("screenscraper: this build has no developer credentials")
	// ErrBadLogin means the user's username or password was refused.
	ErrBadLogin = errors.New("screenscraper: username or password refused")
	// ErrBadDevCredentials means the developer credentials were refused.
	ErrBadDevCredentials = errors.New("screenscraper: developer credentials refused")
	// ErrNotFound means the game or media does not exist.
	ErrNotFound = errors.New("screenscraper: not found")
	// ErrBusy means the server is too busy or closed to non-members for now.
	ErrBusy = errors.New("screenscraper: server busy, try again later")
	// ErrAPIClosed means the API is closed.
	ErrAPIClosed = errors.New("screenscraper: API closed")
	// ErrBlacklisted means the server refuses this Core version.
	ErrBlacklisted = errors.New("screenscraper: this Core version was refused, update Core")
	// ErrRateLimited means the per-minute or thread limit was hit.
	ErrRateLimited = errors.New("screenscraper: rate limited")
	// ErrDailyQuota means the daily request quota is used up. It resets at
	// midnight in France.
	ErrDailyQuota = errors.New("screenscraper: daily quota used up")
	// ErrTooManyUnknown means too many unrecognised files were sent today.
	ErrTooManyUnknown = errors.New("screenscraper: too many unrecognised files today")
)

// fatal reports whether an error ends the whole run rather than one game.
func fatal(err error) bool {
	return errors.Is(err, ErrBadLogin) || errors.Is(err, ErrBadDevCredentials) ||
		errors.Is(err, ErrAPIClosed) || errors.Is(err, ErrBlacklisted) ||
		errors.Is(err, ErrDailyQuota) || errors.Is(err, ErrTooManyUnknown) ||
		errors.Is(err, ErrNoDevCredentials)
}

// Login is the user's ScreenScraper account. Both empty means anonymous.
type Login struct {
	Username string
	Password string
}

// Quota is the request allowance the server reports for the caller.
type Quota struct {
	Username          string
	Level             int
	MaxThreads        int
	MaxRequestsPerMin int
	MaxRequestsPerDay int
	RequestsToday     int
	MaxFailedPerDay   int
	FailedToday       int
}

// RemainingToday is how many requests are left today, never negative.
func (q *Quota) RemainingToday() int {
	return max(q.MaxRequestsPerDay-q.RequestsToday, 0)
}

// client sends requests. It never puts a request URL in an error.
type client struct {
	hc    *http.Client
	base  string
	login Login
	// soft is the softname the server knows this build by.
	soft string
}

func newClient(hc *http.Client, base string, login Login) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second, Transport: useragent.Transport(nil)}
	}
	if base == "" {
		base = DefaultBaseURL
	}
	return &client{
		hc: hc, base: strings.TrimRight(base, "/"), login: login,
		soft: "zaparoo-core-" + config.AppVersion,
	}
}

func (c *client) params(extra url.Values) url.Values {
	v := url.Values{}
	v.Set("devid", devID)
	v.Set("devpassword", devPassword)
	v.Set("softname", c.soft)
	v.Set("output", "json")
	if c.login.Username != "" {
		v.Set("ssid", c.login.Username)
		v.Set("sspassword", c.login.Password)
	}
	for k, vals := range extra {
		v[k] = vals
	}
	return v
}

// get requests endpoint and returns the reply body. Errors name the
// endpoint only.
func (c *client) get(ctx context.Context, endpoint string, extra url.Values, limit int64) ([]byte, error) {
	if !HasDevCredentials() {
		return nil, ErrNoDevCredentials
	}
	reqURL := c.base + "/" + endpoint + "?" + c.params(extra).Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("screenscraper: %s: build request failed", endpoint)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("screenscraper: %s: %w", endpoint, stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("screenscraper: %s: read reply: %w", endpoint, stripURL(err))
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("screenscraper: %s: reply larger than %d bytes", endpoint, limit)
	}
	if err := statusError(resp.StatusCode, body, c.secrets()...); err != nil {
		return nil, fmt.Errorf("%w (%s)", err, endpoint)
	}
	return body, nil
}

// errorBodyMax caps how much of a refused reply is read for its error text.
const errorBodyMax = 64 << 10

// download streams a file reply into w, so a large file is never held in
// memory, and returns the first bytes for type sniffing and the size
// written. A reply over limit, or one that is a login error in place of a
// file, is an error; w then holds a partial copy the caller discards.
func (c *client) download(
	ctx context.Context, endpoint string, extra url.Values, limit int64, w io.Writer,
) (head []byte, n int64, err error) {
	if !HasDevCredentials() {
		return nil, 0, ErrNoDevCredentials
	}
	reqURL := c.base + "/" + endpoint + "?" + c.params(extra).Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("screenscraper: %s: build request failed", endpoint)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("screenscraper: %s: %w", endpoint, stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, errorBodyMax))
		if readErr != nil {
			return nil, 0, fmt.Errorf("screenscraper: %s: read reply: %w", endpoint, stripURL(readErr))
		}
		if statusErr := statusError(resp.StatusCode, body, c.secrets()...); statusErr != nil {
			return nil, 0, fmt.Errorf("%w (%s)", statusErr, endpoint)
		}
		return nil, 0, fmt.Errorf("screenscraper: %s: HTTP %d", endpoint, resp.StatusCode)
	}
	head = make([]byte, min(limit+1, 512))
	read, err := io.ReadFull(resp.Body, head)
	head = head[:read]
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, fmt.Errorf("screenscraper: %s: read reply: %w", endpoint, stripURL(err))
	}
	if looksLikeLoginError(head) {
		return nil, 0, fmt.Errorf("%w (%s)", ErrBadLogin, endpoint)
	}
	if _, writeErr := w.Write(head); writeErr != nil {
		return nil, 0, fmt.Errorf("screenscraper: %s: write reply: %w", endpoint, writeErr)
	}
	rest, err := io.Copy(w, io.LimitReader(resp.Body, limit+1-int64(read)))
	n = int64(read) + rest
	if err != nil {
		return nil, 0, fmt.Errorf("screenscraper: %s: read reply: %w", endpoint, stripURL(err))
	}
	if n > limit {
		return nil, 0, fmt.Errorf("screenscraper: %s: reply larger than %d bytes", endpoint, limit)
	}
	return head, n, nil
}

// secrets are the credential values an error excerpt must never carry.
func (c *client) secrets() []string {
	return []string{c.login.Password}
}

// stripURL drops the request URL a transport error carries, keeping the
// cause. The URL holds every credential.
func stripURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return errors.New("request timed out")
		}
		return errors.New(urlErr.Op + " failed: " + stripURL(urlErr.Err).Error())
	}
	return err
}

// statusError maps a reply to an error. The server answers errors with a
// French text body, and a refused login sometimes with HTTP 200.
func statusError(code int, body []byte, secrets ...string) error {
	switch code {
	case http.StatusOK:
		if looksLikeLoginError(body) {
			return ErrBadLogin
		}
		return nil
	case http.StatusBadRequest:
		return fmt.Errorf("screenscraper: request refused: %s", errorText(body, secrets...))
	case http.StatusUnauthorized:
		return ErrBusy
	case http.StatusForbidden:
		if looksLikeLoginError(body) {
			return ErrBadLogin
		}
		return ErrBadDevCredentials
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusLocked:
		return ErrAPIClosed
	case http.StatusUpgradeRequired:
		return ErrBlacklisted
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case 430:
		return ErrDailyQuota
	case 431:
		return ErrTooManyUnknown
	default:
		if code >= 500 {
			return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
		}
		return fmt.Errorf("screenscraper: HTTP %d: %s", code, errorText(body, secrets...))
	}
}

// looksLikeLoginError spots the text the server sends for a refused user
// login. JSON replies start with "{" and never carry it at the top.
func looksLikeLoginError(body []byte) bool {
	trimmed := strings.TrimSpace(string(body[:min(len(body), 512)]))
	if strings.HasPrefix(trimmed, "{") {
		return false
	}
	s := strings.ToLower(trimmed)
	return strings.Contains(s, "erreur de login") || strings.Contains(s, "identifiants")
}

// errorText is a short, credential-free excerpt of an error body. Error
// bodies are plain sentences; anything that looks like it carries a URL or a
// credential, or holds a developer credential or one of secrets, is replaced.
// The whole body is checked, since the excerpt could cut a secret in half.
func errorText(body []byte, secrets ...string) string {
	full := string(body)
	for _, secret := range append([]string{devID, devPassword}, secrets...) {
		if secret != "" && strings.Contains(full, secret) {
			return "error reply"
		}
	}
	s := strings.TrimSpace(string(body[:min(len(body), 160)]))
	lower := strings.ToLower(s)
	if strings.Contains(lower, "://") || strings.Contains(lower, "password") ||
		strings.Contains(lower, "passe") || strings.Contains(lower, "devid") ||
		strings.Contains(lower, "ssid") {
		return "error reply"
	}
	return s
}

// num reads one of the server's numbers, which arrive as strings.
func num(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

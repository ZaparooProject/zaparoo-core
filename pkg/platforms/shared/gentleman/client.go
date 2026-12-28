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

// The client speaks the Gentleman frontend's local remote API, verified
// against upstream v1.6.4 (API version 0.1.0). The API is unauthenticated and
// bound to 0.0.0.0 on the port from Gentleman's settings (default 8755); every
// response is JSON. Core identifies the server with GET /api/status before
// using it, launches through POST /api/launch, and stops a game with a normal
// POST /api/session/close. Core never calls /api/session/force-close. The
// close endpoint returns before the process exits, so callers must poll
// /api/session until it is no longer running.
package gentleman

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPDoer is the part of http.Client the Gentleman client needs.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

const (
	requestTimeout     = 5 * time.Second
	launchTimeout      = 15 * time.Second
	smallBodyLimit     = 256 << 10 // status, session, launch, close
	launchersBodyLimit = 8 << 20
	gamesBodyLimit     = 64 << 20
)

var (
	// ErrUnreachable reports the Gentleman API is not answering.
	ErrUnreachable = errors.New("gentleman API is not answering")
	// ErrNotGentleman reports the server is not the Gentleman Remote API.
	ErrNotGentleman = errors.New("server is not the Gentleman Remote API")
	// ErrUnsupportedAPI reports the server's API major version is unsupported.
	ErrUnsupportedAPI = errors.New("unsupported Gentleman API version")
	// ErrBadResponse reports an unexpected Gentleman API response.
	ErrBadResponse = errors.New("unexpected Gentleman API response")
	// ErrLaunchRejected reports Gentleman refused the launch.
	ErrLaunchRejected = errors.New("gentleman refused the launch")
	// ErrResponseTooLarge reports a response exceeded its size limit.
	ErrResponseTooLarge = errors.New("gentleman API response too large")
)

// Session is the running (or last) Gentleman session.
type Session struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Emulator string `json:"emulator"`
	PID      int    `json:"pid"`
	Running  bool   `json:"running"`
}

// Status is the GET /api/status response.
type Status struct {
	App     string  `json:"app"`
	API     string  `json:"api"`
	Version string  `json:"version"`
	Session Session `json:"session"`
}

// LauncherInfo is one entry from GET /api/launchers. Path is the menu-relative
// launcher .json file and is the launcher's identity.
type LauncherInfo struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	System       string `json:"system"`
	LauncherType string `json:"launcher_type"` //nolint:tagliatelle // upstream field name
}

// GameEntry is one item from GET /api/games-by-system.
type GameEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Launcher string `json:"launcher"`
	Path     string `json:"path"`
}

// LaunchResult is the POST /api/launch response.
type LaunchResult struct {
	Session Session `json:"session"`
	OK      bool    `json:"ok"`
}

// Client talks to one Gentleman remote API.
type Client struct {
	http    HTTPDoer
	baseURL string
}

// NormalizeServerURL turns a user-entered server address into the base URL
// requests are built from: an http or https URL with no query, fragment,
// credentials or trailing slash. An address without a scheme is taken as http,
// the way the local Gentleman server is usually reached.
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("gentleman server URL must not be empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid Gentleman server url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("gentleman server URL must be http or https: %q", u.Scheme)
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("gentleman server URL must be a plain http(s) address")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// NewClient validates the base URL and returns a client for it.
func NewClient(baseURL string, doer HTTPDoer) (*Client, error) {
	normalized, err := NormalizeServerURL(baseURL)
	if err != nil {
		return nil, err
	}
	if doer == nil {
		return nil, errors.New("gentleman client needs an HTTP client")
	}
	return &Client{http: doer, baseURL: normalized}, nil
}

// BaseURL returns the normalised server URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// Status fetches GET /api/status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var out Status
	if err := c.getJSON(ctx, "/api/status", smallBodyLimit, &out); err != nil {
		return Status{}, err
	}
	return out, nil
}

// VerifyStatus reports whether a status response really is the Gentleman
// Remote API at a supported major version.
func VerifyStatus(s *Status) error {
	if s == nil || s.App != appName || s.API != apiName {
		return ErrNotGentleman
	}
	major, _, _ := strings.Cut(s.Version, ".")
	if major != supportedMajor {
		return ErrUnsupportedAPI
	}
	return nil
}

// Launchers fetches GET /api/launchers.
func (c *Client) Launchers(ctx context.Context) ([]LauncherInfo, error) {
	// A missing or null list is an error, not an empty menu, so a scan keeps
	// the media it already indexed.
	var out struct {
		Launchers *[]LauncherInfo `json:"launchers"`
	}
	if err := c.getJSON(ctx, "/api/launchers", launchersBodyLimit, &out); err != nil {
		return nil, err
	}
	if out.Launchers == nil {
		return nil, fmt.Errorf("%w: launchers missing", ErrBadResponse)
	}
	return *out.Launchers, nil
}

// GamesBySystem fetches GET /api/games-by-system for one Gentleman system
// string.
func (c *Client) GamesBySystem(ctx context.Context, system string) ([]GameEntry, error) {
	var out struct {
		Items *[]GameEntry `json:"items"`
	}
	path := "/api/games-by-system?system=" + url.QueryEscape(system)
	if err := c.getJSON(ctx, path, gamesBodyLimit, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return nil, fmt.Errorf("%w: items missing", ErrBadResponse)
	}
	return *out.Items, nil
}

// Launch posts POST /api/launch. The response carries the session Gentleman
// started, with the child process PID.
func (c *Client) Launch(ctx context.Context, launcher, game string) (LaunchResult, error) {
	body, err := json.Marshal(map[string]string{"launcher": launcher, "game": game})
	if err != nil {
		return LaunchResult{}, fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	status, data, err := c.do(ctx, http.MethodPost, "/api/launch", body, launchTimeout, smallBodyLimit)
	if err != nil {
		return LaunchResult{}, err
	}
	if status != http.StatusOK {
		return LaunchResult{}, fmt.Errorf("%w: status %d", ErrLaunchRejected, status)
	}
	var out LaunchResult
	if err := json.Unmarshal(data, &out); err != nil {
		return LaunchResult{}, fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	if !out.OK {
		return LaunchResult{}, ErrLaunchRejected
	}
	return out, nil
}

// Session fetches GET /api/session. The running field is required: a body
// without it says nothing about the game, and reading it as stopped would end
// a stop or a watch while the game still runs.
func (c *Client) Session(ctx context.Context) (Session, error) {
	var out struct {
		Running *bool `json:"running"`
		Session
	}
	if err := c.getJSON(ctx, "/api/session", smallBodyLimit, &out); err != nil {
		return Session{}, err
	}
	if out.Running == nil {
		return Session{}, fmt.Errorf("%w: session state missing", ErrBadResponse)
	}
	out.Session.Running = *out.Running
	return out.Session, nil
}

// CloseSession posts POST /api/session/close (a normal close, never a
// force-close). It reports whether a session was active; a 409 no_active_session
// answer is not an error.
func (c *Client) CloseSession(ctx context.Context) (bool, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/api/session/close", []byte("{}"), requestTimeout, smallBodyLimit)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		var out struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(data, &out); err != nil {
			return false, fmt.Errorf("%w: %w", ErrBadResponse, err)
		}
		if out.OK {
			return true, nil
		}
		return false, fmt.Errorf("%w: status %d", ErrBadResponse, status)
	case http.StatusConflict:
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &out)
		if out.Error == "no_active_session" {
			return false, nil
		}
		return false, fmt.Errorf("%w: status %d", ErrBadResponse, status)
	default:
		return false, fmt.Errorf("%w: status %d", ErrBadResponse, status)
	}
}

// do runs one request with a timeout and a bounded body read. A transport
// failure reports the caller's context error when that context was done
// before or during the request, otherwise ErrUnreachable. The response body is
// never included in errors.
func (c *Client) do(
	parent context.Context, method, path string, body []byte, timeout time.Duration, limit int64,
) (statusCode int, payload []byte, err error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("build Gentleman request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if parentErr := parent.Err(); parentErr != nil {
			return 0, nil, fmt.Errorf("gentleman request: %w", parentErr)
		}
		return 0, nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if int64(len(data)) > limit {
		return 0, nil, fmt.Errorf("%w: %d bytes", ErrResponseTooLarge, limit)
	}
	return resp.StatusCode, data, nil
}

// getJSON runs a GET and decodes the 200 body into into.
func (c *Client) getJSON(ctx context.Context, path string, limit int64, into any) error {
	status, data, err := c.do(ctx, http.MethodGet, path, nil, requestTimeout, limit)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("%w: status %d", ErrBadResponse, status)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	return nil
}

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

package esapi

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // EmulationStation names games by the MD5 of their path.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

const apiURL = "http://localhost:1234"

var ErrInvalidRunningGameResponse = errors.New("invalid running game response")

// ErrRouteUnsupported reports that this EmulationStation has no such API
// route, as older forks lack /runningGame.
var ErrRouteUnsupported = errors.New("EmulationStation API route not supported")

// ErrUnexpectedStatus reports that EmulationStation answered with a status
// other than success, so the request did not do what was asked.
var ErrUnexpectedStatus = errors.New("unexpected EmulationStation API status")

func APIRequest(path, body string, timeout time.Duration) ([]byte, error) {
	return sendAPIRequest(apiURL, path, body, timeout)
}

func sendAPIRequest(baseURL, path, body string, timeout time.Duration) ([]byte, error) {
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	client := &http.Client{Transport: useragent.Transport(nil)}

	var req *http.Request
	var err error
	if body != "" {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewBuffer([]byte(body)))
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "text/plain")
		log.Trace().
			Str("method", "POST").
			Str("url", baseURL+path).
			Str("contentType", "text/plain").
			Str("body", body).
			Msg("ES API request")
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		log.Trace().
			Str("method", "GET").
			Str("url", baseURL+path).
			Msg("ES API request")
	}

	resp, err := client.Do(req) //nolint:gosec // G704: URL from user config
	if err != nil {
		if isConnectionRefused(err) {
			// EmulationStation is not running, so there is nothing to send to.
			return nil, fmt.Errorf("failed to send request: %w: %w", platforms.ErrLauncherUnavailable, err)
		}
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	if resp == nil {
		return nil, errors.New("received nil response")
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("error closing response body")
		}
	}()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	log.Trace().
		Str("path", path).
		Int("statusCode", resp.StatusCode).
		Str("status", resp.Status).
		Str("responseBody", string(respBody)).
		Int("bodyLength", len(respBody)).
		Msg("ES API response")

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s: %w", path, ErrRouteUnsupported)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("%s: %w: %s", path, ErrUnexpectedStatus, resp.Status)
	}

	return respBody, nil
}

func APIEmuKill() error {
	_, err := APIRequest("/emukill", "", 1*time.Second)
	if err != nil {
		return fmt.Errorf("failed to kill emulator: %w", err)
	}
	return nil
}

func APILaunch(path string) error {
	_, err := APIRequest("/launch", path, 0)
	if err != nil {
		return fmt.Errorf("failed to launch game at path %s: %w", path, err)
	}
	return nil
}

// GameID is how EmulationStation's API names the game at path: the MD5 of
// the path as ES lists it.
func GameID(path string) string {
	sum := md5.Sum([]byte(path)) //nolint:gosec // an identifier ES chose, not a security check
	return hex.EncodeToString(sum[:])
}

// APIGameKnown reports whether EmulationStation lists the game at path in
// systemName. ES launches only games it lists, and a file added since it
// last loaded its game lists is not among them. An ES without the systems
// routes answers ErrRouteUnsupported.
func APIGameKnown(systemName, path string) (bool, error) {
	return gameKnown(apiURL, systemName, path)
}

func gameKnown(baseURL, systemName, path string) (bool, error) {
	system := "/systems/" + url.PathEscape(systemName)
	_, err := sendAPIRequest(baseURL, system+"/games/"+GameID(path), "", 2*time.Second)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, ErrRouteUnsupported) {
		return false, fmt.Errorf("failed to look up game %s: %w", path, err)
	}
	// An unknown game, a system ES hides because it had no games, and a
	// missing route all answer 404. The systems list tells a missing route
	// apart from the others.
	if _, listErr := sendAPIRequest(baseURL, "/systems", "", 2*time.Second); listErr != nil {
		return false, fmt.Errorf("failed to list systems: %w", listErr)
	}
	return false, nil
}

// GameSelectedOnLaunchCap is the capability an EmulationStation reports in
// /caps when its launch API fires the game-selected event itself.
const GameSelectedOnLaunchCap = "GameSelectedOnLaunch"

// APICaps returns the capabilities EmulationStation reports in /caps, such
// as its version and the features its API has.
func APICaps() (map[string]any, error) {
	return readCaps(apiURL)
}

func readCaps(baseURL string) (map[string]any, error) {
	resp, err := sendAPIRequest(baseURL, "/caps", "", 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("failed to read capabilities: %w", err)
	}
	var caps map[string]any
	if err := json.Unmarshal(resp, &caps); err != nil {
		return nil, fmt.Errorf("failed to parse capabilities: %w", err)
	}
	return caps, nil
}

// APIGameName returns the name EmulationStation shows for the game at path
// in systemName.
func APIGameName(systemName, path string) (string, error) {
	return gameName(apiURL, systemName, path)
}

func gameName(baseURL, systemName, path string) (string, error) {
	route := "/systems/" + url.PathEscape(systemName) + "/games/" + GameID(path)
	resp, err := sendAPIRequest(baseURL, route, "", 2*time.Second)
	if err != nil {
		return "", fmt.Errorf("failed to look up game %s: %w", path, err)
	}
	var game struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(resp, &game); err != nil {
		return "", fmt.Errorf("failed to parse game %s: %w", path, err)
	}
	return game.Name, nil
}

// APIReloadGames asks EmulationStation to reload its game lists. It answers
// at once; the reload runs after.
func APIReloadGames() error {
	return reloadGames(apiURL)
}

func reloadGames(baseURL string) error {
	if _, err := sendAPIRequest(baseURL, "/reloadgames", "", 5*time.Second); err != nil {
		return fmt.Errorf("failed to reload games: %w", err)
	}
	return nil
}

func APINotify(msg string) error {
	_, err := APIRequest("/notify", msg, 0)
	if err != nil {
		return fmt.Errorf("failed to send notification: %w", err)
	}
	return nil
}

const noGameRunningMsg = "NO GAME RUNNING"

type apiMessageResponse struct {
	Msg string `json:"msg"`
}

type RunningGameResponse struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	SystemName  string `json:"systemName"`
	Desc        string `json:"desc"`
	Image       string `json:"image"`
	Video       string `json:"video"`
	Marquee     string `json:"marquee"`
	Thumbnail   string `json:"thumbnail"`
	Rating      string `json:"rating"`
	ReleaseDate string `json:"releaseDate"`
	Developer   string `json:"developer"`
	Genre       string `json:"genre"`
	Genres      string `json:"genres"`
	Players     string `json:"players"`
	Favorite    string `json:"favorite"`
	KidGame     string `json:"kidgame"`
	LastPlayed  string `json:"lastplayed"`
	CRC32       string `json:"crc32"`
	MD5         string `json:"md5"`
	GameTime    string `json:"gametime"`
	Lang        string `json:"lang"`
	CheevosHash string `json:"cheevosHash"`
}

func APIRunningGame() (RunningGameResponse, bool, error) {
	// for some reason this is more accurate if we do a fake request first
	_, _ = APIRequest("/runningGame", "", 500*time.Millisecond)

	resp, err := APIRequest("/runningGame", "", 1*time.Second)
	if err != nil {
		return RunningGameResponse{}, false, fmt.Errorf("failed to check running game: %w", err)
	}

	return parseRunningGameResponse(resp)
}

func parseRunningGameResponse(resp []byte) (RunningGameResponse, bool, error) {
	var msg apiMessageResponse
	if err := json.Unmarshal(resp, &msg); err == nil && msg.Msg == noGameRunningMsg {
		return RunningGameResponse{}, false, nil
	}

	var game RunningGameResponse
	err := json.Unmarshal(resp, &game)
	if err != nil {
		return RunningGameResponse{}, false, fmt.Errorf(
			"%w: failed to unmarshal running game response: %w",
			ErrInvalidRunningGameResponse,
			err,
		)
	}
	if !game.hasIdentity() {
		return RunningGameResponse{}, false, fmt.Errorf(
			"%w: running game response did not include game identity: %s",
			ErrInvalidRunningGameResponse,
			resp,
		)
	}

	return game, true, nil
}

func (r *RunningGameResponse) hasIdentity() bool {
	return r.ID != "" || r.Path != "" || r.Name != "" || r.SystemName != ""
}

// IsAvailable checks if the EmulationStation API server is running
func IsAvailable() bool {
	_, err := APIRequest("/runningGame", "", 1*time.Second)
	return err == nil
}

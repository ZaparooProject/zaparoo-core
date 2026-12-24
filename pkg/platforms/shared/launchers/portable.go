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

package launchers

// This file holds the parts of the Heroic and Moonlight launchers that do not
// depend on Linux, so other desktop platforms can build their own launchers
// from them.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog/log"
)

// heroicGameInfo represents a game entry in Heroic's library JSON files.
type heroicGameInfo struct {
	AppName     string `json:"app_name"` //nolint:tagliatelle // External JSON format from Heroic
	Title       string `json:"title"`
	Runner      string `json:"runner"`
	IsInstalled bool   `json:"is_installed"` //nolint:tagliatelle // External JSON format from Heroic
}

// heroicGOGInstall is one entry in Heroic's record of installed GOG games.
type heroicGOGInstall struct {
	AppName string `json:"appName"`
	IsDLC   bool   `json:"is_dlc"` //nolint:tagliatelle // External JSON format from Heroic
}

// heroicGOGInstalled is Heroic's record of installed GOG games.
type heroicGOGInstalled struct {
	Installed []heroicGOGInstall `json:"installed"`
}

const (
	maxHeroicLibrarySize = 16 << 20
	maxHeroicGames       = 100_000
	maxHeroicFieldLength = 4096
)

// ScanHeroicGames scans Heroic Games Launcher library files for installed games.
// Missing files are skipped. A file that cannot be read fails the whole scan, so
// the indexer does not treat the games it lists as removed.
func ScanHeroicGames(storeCacheDir string) ([]platforms.ScanResult, error) {
	info, err := os.Stat(storeCacheDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat Heroic store cache: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("heroic store cache path is not a directory")
	}

	libraries := []struct {
		path    string
		jsonKey string
		runner  string
		label   string
	}{
		{
			path:    filepath.Join(storeCacheDir, "legendary_library.json"),
			jsonKey: "library", runner: "legendary", label: "legendary_library.json",
		},
		{
			path:    filepath.Join(storeCacheDir, "gog_library.json"),
			jsonKey: "games", runner: "gog", label: "gog_library.json",
		},
		{
			path:    filepath.Join(storeCacheDir, "nile_library.json"),
			jsonKey: "library", runner: "nile", label: "nile_library.json",
		},
		{
			path:    filepath.Join(filepath.Dir(storeCacheDir), "sideload_apps", "library.json"),
			jsonKey: "games", runner: "sideload", label: "sideload_apps/library.json",
		},
	}
	results := make([]platforms.ScanResult, 0)
	for _, library := range libraries {
		games, scanErr := readHeroicLibraryFile(library.path, library.jsonKey)
		if scanErr != nil {
			return nil, fmt.Errorf("read Heroic library %s: %w", library.label, scanErr)
		}
		// Heroic never writes GOG install state to its library cache, so
		// is_installed there is meaningless for GOG.
		if library.runner == "gog" && len(games) > 0 {
			installed, installedErr := readHeroicGOGInstalled(
				filepath.Join(filepath.Dir(storeCacheDir), "gog_store", "installed.json"),
			)
			if installedErr != nil {
				return nil, fmt.Errorf("read Heroic GOG install record: %w", installedErr)
			}
			for i := range games {
				_, games[i].IsInstalled = installed[strings.TrimSpace(games[i].AppName)]
			}
		}
		items := heroicScanResults(games, library.runner)
		if len(results)+len(items) > maxHeroicGames {
			return nil, errors.New("heroic game library exceeds entry limit")
		}
		results = append(results, items...)
	}
	log.Debug().Int("count", len(results)).Msg("found Heroic games")
	return results, nil
}

// readHeroicGOGInstalled returns the app names of installed GOG games. A
// missing record means none are installed.
func readHeroicGOGInstalled(filePath string) (map[string]struct{}, error) {
	data, err := readLimitedApplicationFile(filePath, maxHeroicLibrarySize)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]struct{}{}, nil
	}
	if err != nil {
		return nil, err
	}
	var record heroicGOGInstalled
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("parse Heroic GOG install record: %w", err)
	}
	if len(record.Installed) > maxHeroicGames {
		return nil, errors.New("heroic GOG install record exceeds entry limit")
	}
	installed := make(map[string]struct{}, len(record.Installed))
	for _, game := range record.Installed {
		if !game.IsDLC {
			installed[strings.TrimSpace(game.AppName)] = struct{}{}
		}
	}
	return installed, nil
}

func readHeroicLibraryFile(filePath, jsonKey string) ([]heroicGameInfo, error) {
	//nolint:gosec // filePath is constructed from a known Heroic cache directory.
	file, err := os.Open(filePath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open Heroic library file: %w", err)
	}
	defer file.Close() //nolint:errcheck // Read-only file.
	data, err := io.ReadAll(io.LimitReader(file, maxHeroicLibrarySize+1))
	if err != nil {
		return nil, fmt.Errorf("read Heroic library file: %w", err)
	}
	if len(data) > maxHeroicLibrarySize {
		return nil, errors.New("heroic library file exceeds size limit")
	}

	var libraryData map[string]json.RawMessage
	if err := json.Unmarshal(data, &libraryData); err != nil {
		return nil, fmt.Errorf("failed to parse Heroic library JSON: %w", err)
	}
	rawGames, ok := libraryData[jsonKey]
	if !ok {
		return nil, nil
	}
	var games []heroicGameInfo
	if err := json.Unmarshal(rawGames, &games); err != nil {
		return nil, fmt.Errorf("failed to parse Heroic game entries: %w", err)
	}
	if len(games) > maxHeroicGames {
		return nil, errors.New("heroic game library exceeds entry limit")
	}
	return games, nil
}

func heroicScanResults(games []heroicGameInfo, defaultRunner string) []platforms.ScanResult {
	results := make([]platforms.ScanResult, 0, len(games))
	for _, game := range games {
		if !game.IsInstalled {
			continue
		}
		appName := strings.TrimSpace(game.AppName)
		title := strings.TrimSpace(game.Title)
		runner := strings.ToLower(strings.TrimSpace(game.Runner))
		if runner == "" {
			runner = defaultRunner
		}
		if !validHeroicRunner(runner) || appName == "" || title == "" || len(appName) > maxHeroicFieldLength ||
			len(title) > maxHeroicFieldLength || virtualpath.ContainsControlChar(appName) ||
			virtualpath.ContainsControlChar(title) ||
			(runner == "gog" && strings.EqualFold(appName, "gog-redist")) {
			continue
		}
		results = append(results, platforms.ScanResult{
			Name: title, Path: virtualpath.CreateVirtualPath(
				shared.SchemeHeroic, runner+":"+appName, title,
			), NoExt: true,
		})
	}
	return results
}

func validHeroicRunner(runner string) bool {
	switch runner {
	case "legendary", "gog", "nile", "sideload":
		return true
	default:
		return false
	}
}

// HeroicLaunchURL turns a heroic:// media path into the heroic://launch URL
// that starts the game without Heroic's window.
func HeroicLaunchURL(path string) (string, error) {
	id, err := virtualpath.ExtractSchemeID(path, shared.SchemeHeroic)
	if err != nil {
		return "", fmt.Errorf("extract Heroic game ID: %w", err)
	}
	runner := ""
	appName := id
	if candidate, value, found := strings.Cut(id, ":"); found && validHeroicRunner(candidate) {
		runner = candidate
		appName = value
	}
	if appName == "" || len(appName) > maxHeroicFieldLength || virtualpath.ContainsControlChar(appName) {
		return "", errors.New("invalid Heroic game ID")
	}
	query := url.Values{"appName": []string{appName}, "gui": []string{"false"}}
	if runner != "" {
		query.Set("runner", runner)
	}
	launchURL := (&url.URL{Scheme: "heroic", Host: "launch", RawQuery: query.Encode()}).String()
	return launchURL, nil
}

const (
	maxMoonlightTargetSize  = 16 << 10
	maxMoonlightFieldLength = 4096
)

type moonlightTarget struct {
	Host string `json:"host"`
	App  string `json:"app"`
}

// MoonlightStreamArgs reads a .moonlight target file and returns the
// Moonlight arguments that stream it.
func MoonlightStreamArgs(path string) ([]string, error) {
	target, err := readMoonlightTarget(path)
	if err != nil {
		return nil, err
	}
	return []string{"stream", target.Host, target.App}, nil
}

func readMoonlightTarget(path string) (moonlightTarget, error) {
	if !strings.EqualFold(filepath.Ext(path), ".moonlight") {
		return moonlightTarget{}, errors.New("moonlight target requires a .moonlight file")
	}
	data, err := readLimitedApplicationFile(path, maxMoonlightTargetSize)
	if err != nil {
		return moonlightTarget{}, err
	}
	return parseMoonlightTargetData(data)
}

func parseMoonlightTargetData(data []byte) (moonlightTarget, error) {
	var target moonlightTarget
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &target); err != nil {
			return moonlightTarget{}, fmt.Errorf("parse Moonlight target: %w", err)
		}
	} else {
		lines := strings.Split(string(trimmed), "\n")
		if len(lines) != 2 {
			return moonlightTarget{}, errors.New("moonlight target must contain host and app")
		}
		target.Host = lines[0]
		target.App = lines[1]
	}
	target.Host = strings.TrimSpace(target.Host)
	target.App = strings.TrimSpace(target.App)
	if !validApplicationField(target.Host, maxMoonlightFieldLength) ||
		!validApplicationField(target.App, maxMoonlightFieldLength) {
		return moonlightTarget{}, errors.New("invalid Moonlight target")
	}
	return target, nil
}

func readLimitedApplicationFile(path string, maxSize int64) ([]byte, error) {
	//nolint:gosec // Caller supplies a discovered per-user application path.
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open application file: %w", err)
	}
	defer file.Close() //nolint:errcheck // Read-only file.
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("read application file: %w", err)
	}
	if int64(len(data)) > maxSize {
		return nil, errors.New("application file exceeds size limit")
	}
	return data, nil
}

func validApplicationField(value string, maxLength int) bool {
	return value != "" && len(value) <= maxLength && !strings.HasPrefix(value, "-") &&
		!virtualpath.ContainsControlChar(value)
}

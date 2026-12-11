//go:build linux && !android

/*
Zaparoo Core
Copyright (C) 2024, 2025 Callan Barrett

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package chimeraos

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog/log"
)

const chimeraContentPath = ".local/share/chimera/content"

// Common executable names to look for in Chimera game directories.
var chimeraExecutableNames = []string{
	"start.sh",
	"start",
	"run.sh",
	"launch.sh",
}

// NewChimeraGOGLauncher creates a launcher for GOG games installed via Chimera.
// Uses the universal gog:// scheme with GOG product IDs.
func NewChimeraGOGLauncher() platforms.Launcher {
	return platforms.Launcher{
		ID:       "ChimeraGOG",
		SystemID: systemdefs.SystemPC,
		Schemes:  []string{shared.SchemeGOG},
		Test:     shared.SchemeIDTest(shared.SchemeGOG),
		Scanner: func(
			_ context.Context,
			_ *config.Instance,
			_ string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			home, homeErr := os.UserHomeDir()
			if homeErr != nil {
				log.Debug().Err(homeErr).Msg("failed to get user home directory")
				return results, nil
			}

			gogPath := filepath.Join(home, chimeraContentPath, "gog")
			if _, statErr := os.Stat(gogPath); os.IsNotExist(statErr) {
				log.Debug().Msg("Chimera GOG content directory not found")
				return results, nil
			}

			games := scanChimeraGOGGames(gogPath)
			log.Debug().Msgf("found %d Chimera GOG games", len(games))
			return append(results, games...), nil
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			// Extract game ID from gog://game_id
			gameID, err := virtualpath.ExtractSchemeID(path, shared.SchemeGOG)
			if err != nil {
				return nil, fmt.Errorf("failed to extract GOG game ID: %w", err)
			}

			// Sanitize gameID to prevent path traversal - reject any input
			// containing path separators or traversal sequences
			if gameID != filepath.Base(gameID) || gameID == "." || gameID == ".." ||
				strings.Contains(gameID, string(filepath.Separator)) {
				return nil, fmt.Errorf("invalid GOG game ID: %s", gameID)
			}

			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("failed to get home directory: %w", err)
			}

			gamePath := filepath.Join(home, chimeraContentPath, "gog", gameID)
			startScript := findChimeraExecutable(gamePath)

			if startScript == "" {
				return nil, fmt.Errorf("no executable found for GOG game: %s", gameID)
			}

			//nolint:gosec // Path constructed from known base directory
			cmd := exec.CommandContext(context.Background(), startScript)
			if err := command.StartAndReap(cmd); err != nil {
				return nil, fmt.Errorf("failed to launch GOG game: %w", err)
			}
			return nil, nil
		},
	}
}

func scanChimeraGOGGames(gogPath string) []platforms.ScanResult {
	entries, err := os.ReadDir(gogPath)
	if err != nil {
		log.Warn().Err(err).Msg("failed to read Chimera GOG directory")
		return nil
	}
	results := make([]platforms.ScanResult, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		gameID := entry.Name()
		gamePath := filepath.Join(gogPath, gameID)
		if findChimeraExecutable(gamePath) == "" {
			continue
		}
		results = append(results, platforms.ScanResult{
			Name: chimeraGOGName(gamePath, gameID),
			Path: virtualpath.CreateVirtualPath(shared.SchemeGOG, gameID, gameID),
			Source: &platforms.MediaSource{
				Path: gamePath, Root: gogPath, Kind: platforms.MediaSourceDirectory,
			},
			NoExt: true,
		})
	}
	return results
}

// findChimeraExecutable looks for common executable names in a game directory.
// gogInfoMaxBytes bounds the GOG info files read for a game's name.
const gogInfoMaxBytes = 64 << 10

// chimeraGOGName is an installed GOG game's name: the first line of the
// gameinfo file a native Linux install keeps, else the name in a Windows
// install's goggame-<id>.info, else its folder name.
func chimeraGOGName(gamePath, gameID string) string {
	if data, err := readLimited(filepath.Join(gamePath, "gameinfo")); err == nil {
		first, _, _ := strings.Cut(string(data), "\n")
		if name := strings.TrimSpace(first); name != "" {
			return name
		}
	}
	// Match file names rather than globbing the whole path: a folder name such
	// as "Game [GOG]" would be read as a pattern.
	entries, _ := os.ReadDir(gamePath)
	for _, entry := range entries {
		if ok, _ := path.Match("goggame-*.info", entry.Name()); !ok || entry.IsDir() {
			continue
		}
		data, err := readLimited(filepath.Join(gamePath, entry.Name()))
		if err != nil {
			continue
		}
		var info struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &info) == nil && strings.TrimSpace(info.Name) != "" {
			return strings.TrimSpace(info.Name)
		}
	}
	return gameID
}

// readLimited reads at most gogInfoMaxBytes of a small text file.
func readLimited(p string) ([]byte, error) {
	f, err := os.Open(p) //nolint:gosec // a file in a game's install folder
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, gogInfoMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return data, nil
}

func findChimeraExecutable(gamePath string) string {
	for _, name := range chimeraExecutableNames {
		execPath := filepath.Join(gamePath, name)
		if info, err := os.Stat(execPath); err == nil && !info.IsDir() {
			return execPath
		}
	}
	return ""
}

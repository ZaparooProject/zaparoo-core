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

package launchers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

// Common Flatpak app IDs.
const (
	flatpakInfoTimeout = 2 * time.Second
	FlatpakSteamID     = "com.valvesoftware.Steam"
	FlatpakLutrisID    = "net.lutris.Lutris"
	FlatpakHeroicID    = "com.heroicgameslauncher.hgl"
	FlatpakBottlesID   = "com.usebottles.bottles"
	FlatpakFaugusID    = "io.github.Faugus.faugus-launcher"
	FlatpakMoonlightID = "com.moonlight_stream.Moonlight"
)

// IsFlatpakInstalled checks if a Flatpak application is installed by querying flatpak info.
func IsFlatpakInstalled(appID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), flatpakInfoTimeout)
	defer cancel()
	//nolint:gosec // G204: appID from hardcoded constants
	cmd := exec.CommandContext(ctx, "flatpak", "info", appID)
	return cmd.Run() == nil
}

// FlatpakBasePath returns the base path for Flatpak app data.
func FlatpakBasePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".var", "app")
}

// FlatpakAppPath returns the data path for a specific Flatpak app.
func FlatpakAppPath(appID string) string {
	return filepath.Join(FlatpakBasePath(), appID)
}

// FlatpakFilesPaths returns where a Flatpak app's own files, mounted at /app
// inside its sandbox, live on the host: the system-wide installation first,
// then the user's.
func FlatpakFilesPaths(appID string) []string {
	paths := []string{"/var/lib/flatpak/app/" + appID + "/current/active/files"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, ".local", "share", "flatpak", "app", appID,
			"current", "active", "files"))
	}
	return paths
}

// HasFlatpakAppData checks if a Flatpak app has a data directory.
// Note: This directory is created when the app is first run, not when installed.
func HasFlatpakAppData(appID string) bool {
	path := FlatpakAppPath(appID)
	if _, err := os.Stat(path); err != nil {
		log.Debug().
			Str("appID", appID).
			Msg("Flatpak data dir not found; if installed, run the app once to generate configs")
		return false
	}
	return true
}

// FindLutrisDB finds the Lutris pga.db database file.
// Checks native path first, then Flatpak path if enabled.
func FindLutrisDB(checkFlatpak bool) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}

	// Native path (default on Bazzite and most distros)
	nativePath := filepath.Join(home, ".local", "share", "lutris", "pga.db")
	if _, err := os.Stat(nativePath); err == nil {
		return nativePath, true
	}

	if checkFlatpak {
		flatpakPath := filepath.Join(
			FlatpakAppPath(FlatpakLutrisID),
			"data", "lutris", "pga.db",
		)
		if _, err := os.Stat(flatpakPath); err == nil {
			return flatpakPath, true
		}
	}

	return "", false
}

// FindHeroicStoreCache finds the Heroic store_cache directory.
// Checks native path first, then Flatpak path if enabled.
func FindHeroicStoreCache(checkFlatpak bool) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}

	// Native path
	nativePath := filepath.Join(home, ".config", "heroic", "store_cache")
	if _, err := os.Stat(nativePath); err == nil {
		return nativePath, true
	}

	if checkFlatpak {
		flatpakPath := filepath.Join(
			FlatpakAppPath(FlatpakHeroicID),
			"config", "heroic", "store_cache",
		)
		if _, err := os.Stat(flatpakPath); err == nil {
			return flatpakPath, true
		}
	}

	return "", false
}

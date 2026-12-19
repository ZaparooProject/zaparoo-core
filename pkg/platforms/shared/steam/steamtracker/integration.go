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

package steamtracker

import (
	"fmt"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase/procscanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
	"github.com/rs/zerolog/log"
)

// PlatformIntegration provides common game tracking integration for Steam-based platforms.
// It handles game start/stop callbacks and ActiveMedia management.
type PlatformIntegration struct {
	tracker        *Tracker
	base           *linuxbase.Base
	activeMedia    func() *models.ActiveMedia
	setActiveMedia func(*models.ActiveMedia)
	scanShortcuts  func(string) ([]platforms.ScanResult, error)
	activeGames    map[int]int
	ignoredPaths   map[string]struct{}
	ignoredTree    func(reaperPID int) bool
	steamRoot      string
	mu             syncutil.Mutex
}

// NewPlatformIntegration creates a new platform integration for game tracking.
func NewPlatformIntegration(
	scanner *procscanner.Scanner,
	base *linuxbase.Base,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	steamRoots ...string,
) *PlatformIntegration {
	steamRoot := ""
	if len(steamRoots) > 0 {
		steamRoot = steamRoots[0]
	}

	pi := &PlatformIntegration{
		base:           base,
		activeMedia:    activeMedia,
		setActiveMedia: setActiveMedia,
		scanShortcuts:  steam.ScanSteamShortcuts,
		steamRoot:      steamRoot,
		activeGames:    make(map[int]int),
		ignoredPaths:   make(map[string]struct{}),
	}
	pi.tracker = New(scanner, pi.onGameStart, pi.onGameStop)
	return pi
}

// IgnoreProcessTree prevents a Steam game from becoming user-visible
// ActiveMedia when its reaper owns a process Core has a use for.
//
// The frontend is the case: Steam starts it like any other app, but it is a
// launcher, not something the user played, so recording it would put "Steam
// Game <id>" in their history and point Resume back at their own frontend.
// Matched by process rather than by path because a frontend started through a
// wrapper script reports the interpreter as its executable.
//
// The predicate is called with the tracker lock held, so it must not reach
// back into the tracker.
func (pi *PlatformIntegration) IgnoreProcessTree(owns func(reaperPID int) bool) {
	pi.mu.Lock()
	pi.ignoredTree = owns
	pi.mu.Unlock()
}

// ForgetIgnoredGames re-tests the games being tracked against the ignore
// predicate and drops the ones that now match.
//
// Core can learn that a Steam game is really its own frontend after the fact.
// The frontend registers as a launch host a moment after Steam starts it, and
// Core restarting underneath a frontend that is already running reverses the
// order entirely: the game is detected first and the registration arrives
// second. Without this the frontend lands in the user's play history and
// Resume points back at their own launcher.
func (pi *PlatformIntegration) ForgetIgnoredGames() {
	pi.mu.Lock()
	if pi.ignoredTree == nil {
		pi.mu.Unlock()
		return
	}
	forget := make(map[int]int, len(pi.activeGames))
	for appID, reaperPID := range pi.activeGames {
		if pi.ignoredTree(reaperPID) {
			forget[appID] = reaperPID
		}
	}
	for appID := range forget {
		delete(pi.activeGames, appID)
	}
	pi.mu.Unlock()

	for appID, reaperPID := range forget {
		if pi.base != nil && reaperPID != 0 {
			pi.base.ClearTrackedProcessAndLauncherPID(reaperPID)
		}
		log.Info().Int("appID", appID).Int("reaperPID", reaperPID).
			Msg("forgetting a Steam game that is Core's own launch host")
		if pi.activeMedia == nil || pi.setActiveMedia == nil {
			continue
		}
		current := pi.activeMedia()
		if current == nil {
			continue
		}
		if id, ok := steam.ExtractAppIDFromPath(current.Path); ok && id == appID {
			pi.setActiveMedia(nil)
		}
	}
}

// IgnoreExecutable prevents an internal Steam-owned helper shortcut from
// becoming user-visible ActiveMedia. Matching is exact after path cleaning.
func (pi *PlatformIntegration) IgnoreExecutable(path string) {
	if path == "" {
		return
	}
	pi.mu.Lock()
	if pi.ignoredPaths == nil {
		pi.ignoredPaths = make(map[string]struct{})
	}
	pi.ignoredPaths[steam.NormalizeShortcutExecutable(path)] = struct{}{}
	pi.mu.Unlock()
}

// Start begins monitoring for Steam games.
func (pi *PlatformIntegration) Start() {
	pi.tracker.Start()
}

// Stop stops the game tracker.
func (pi *PlatformIntegration) Stop() {
	if pi.tracker != nil {
		pi.tracker.Stop()
	}
	pi.mu.Lock()
	clear(pi.activeGames)
	pi.mu.Unlock()
}

// onGameStart is called when a Steam game starts (detected via reaper process).
func (pi *PlatformIntegration) onGameStart(appID, reaperPID int, gamePath string) {
	pi.mu.Lock()
	_, ignored := pi.ignoredPaths[steam.NormalizeShortcutExecutable(gamePath)]
	if !ignored && pi.ignoredTree != nil {
		ignored = pi.ignoredTree(reaperPID)
	}
	if !ignored {
		pi.activeGames[appID] = reaperPID
	}
	pi.mu.Unlock()
	if ignored {
		log.Debug().Int("appID", appID).Str("gamePath", gamePath).
			Msg("ignoring internal Steam helper shortcut")
		return
	}

	alreadyTracked := false
	current := pi.activeMedia()
	if current != nil {
		if existingAppID, ok := steam.ExtractAppIDFromPath(current.Path); ok {
			if existingAppID == appID {
				log.Debug().Int("appID", appID).Msg("game already tracked via Zaparoo launch")
				alreadyTracked = true
			}
		}
	}

	if alreadyTracked {
		pi.trackReaperProcess(appID, reaperPID)
		return
	}

	gameName, mediaPath := pi.lookupGame(appID)

	log.Info().
		Int("appID", appID).
		Int("reaperPID", reaperPID).
		Str("gamePath", gamePath).
		Str("name", gameName).
		Msg("detected external Steam game start")

	systemMeta, err := assets.GetSystemMetadata(systemdefs.SystemPC)
	if err != nil {
		log.Warn().Err(err).Msg("failed to get PC system metadata")
	}

	activeMedia := models.NewActiveMedia(
		systemdefs.SystemPC,
		systemMeta.Name,
		mediaPath,
		gameName,
		"Steam",
	)
	if !pi.publishActiveMediaIfActive(appID, reaperPID, activeMedia) {
		log.Debug().Int("appID", appID).Int("reaperPID", reaperPID).
			Msg("discarding stale Steam game start")
		return
	}

	pi.trackReaperProcess(appID, reaperPID)
	if publishDeclined(pi.activeMedia()) && pi.base != nil {
		log.Info().Int("appID", appID).Msg("Steam game started after a stop meant for it, stopping it")
		if err := pi.base.StopActiveLauncher(platforms.StopForMenu); err != nil {
			log.Warn().Err(err).Int("appID", appID).Msg("failed to stop a Steam game a stop was meant for")
		}
	}
}

// lookupGame uses the same paths as the library scanner, so external starts
// can resolve indexed metadata for both official apps and non-Steam shortcuts.
func (pi *PlatformIntegration) lookupGame(appID int) (name, path string) {
	if name, found := steam.LookupAppNameInSteamDir(pi.steamRoot, appID); found {
		return name, steam.MediaPath(appID, name)
	}
	if pi.steamRoot != "" {
		shortcuts, err := pi.scanShortcuts(pi.steamRoot)
		if err != nil {
			log.Debug().Err(err).Msg("failed to look up Steam shortcuts")
		}
		for _, shortcut := range shortcuts {
			if id, ok := steam.ExtractAppIDFromPath(shortcut.Path); ok && id == appID {
				return shortcut.Name, shortcut.Path
			}
		}
	}
	if name, found := steam.FindAppNameByAppID(appID); found {
		return name, steam.MediaPath(appID, name)
	}
	return steam.FormatGameName(appID, ""), fmt.Sprintf("steam://%d", appID)
}

func (pi *PlatformIntegration) publishActiveMediaIfActive(
	appID, reaperPID int,
	activeMedia *models.ActiveMedia,
) bool {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	if pi.activeGames[appID] != reaperPID {
		return false
	}
	pi.setActiveMedia(activeMedia)
	return true
}

// trackReaperProcess uses Steam's per-game reaper as lifecycle root. Steam
// runtime and Proton processes remain descendants even when launcher wrappers
// replace themselves, so stopping this tree is more reliable than guessing one
// game executable.
func (pi *PlatformIntegration) trackReaperProcess(appID, reaperPID int) {
	if pi.base == nil || !pi.gameIsActive(appID, reaperPID) {
		return
	}

	proc, err := os.FindProcess(reaperPID)
	if err != nil {
		log.Warn().Err(err).Int("appID", appID).Int("reaperPID", reaperPID).
			Msg("failed to open Steam reaper process")
		return
	}

	pi.base.SetTrackedProcess(proc)
	log.Debug().Int("appID", appID).Int("reaperPID", reaperPID).
		Msg("tracking Steam reaper process")
}

func (pi *PlatformIntegration) gameIsActive(appID, reaperPID int) bool {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	return pi.activeGames[appID] == reaperPID
}

// onGameStop is called when a Steam game exits (reaper process terminated).
func (pi *PlatformIntegration) onGameStop(appID, reaperPID int) {
	pi.mu.Lock()
	if pi.activeGames[appID] != reaperPID {
		pi.mu.Unlock()
		log.Debug().Int("appID", appID).Int("reaperPID", reaperPID).
			Msg("ignoring stale Steam game exit")
		return
	}
	delete(pi.activeGames, appID)
	pi.mu.Unlock()

	if pi.base != nil && reaperPID != 0 {
		pi.base.ClearTrackedProcessPID(reaperPID)
	}

	log.Info().Int("appID", appID).Msg("detected Steam game exit")
	current := pi.activeMedia()
	if current == nil {
		return
	}

	currentAppID, ok := steam.ExtractAppIDFromPath(current.Path)
	if !ok || currentAppID != appID {
		log.Debug().Int("appID", appID).Msg("preserving ActiveMedia owned by another launch")
		return
	}
	pi.setActiveMedia(nil)
}

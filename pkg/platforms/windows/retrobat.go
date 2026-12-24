//go:build windows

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

package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
	"golang.org/x/sys/windows"
)

const (
	retroBatKillRetries        = 5
	retroBatKillRetryDelay     = 500 * time.Millisecond
	retroBatKillVerifyDelay    = 500 * time.Millisecond
	retroBatProcessKillTimeout = 5 * time.Second
	maxWindowsProcessPath      = uint32(32768)
	// retroBatMediaPollInterval is how often the ES API is asked whether the
	// launched game is still running.
	retroBatMediaPollInterval = 2 * time.Second
)

var retroBatFrontendProcesses = map[string]struct{}{
	"emulationstation.exe": {},
	"emulatorlauncher.exe": {},
	"retrobat.exe":         {},
}

var (
	retroBatAPIRunningGame = esapi.APIRunningGame
	retroBatAPIEmuKill     = esapi.APIEmuKill
	retroBatFindDir        = findRetroBatDir
	retroBatListProcesses  = listWindowsProcesses
	retroBatKillPIDTree    = killWindowsProcessTree
	retroBatProcessPath    = windowsProcessImagePath
	retroBatRunTaskKill    = runTaskKillPIDTree
	retroBatSleep          = time.Sleep
)

type windowsProcessInfo struct {
	ExePath string
	PID     uint32
}

// findRetroBatDir attempts to locate the RetroBat installation directory
// and returns the path with the actual filesystem case to prevent case-sensitivity
// issues with EmulationStation's path comparisons.
func findRetroBatDir(cfg *config.Instance) (string, error) {
	// Common RetroBat installation paths
	paths := []string{
		`C:\RetroBat`,
		`D:\RetroBat`,
		`E:\RetroBat`,
		`C:\Program Files\RetroBat`,
		`C:\Program Files (x86)\RetroBat`,
		`C:\Games\RetroBat`,
	}

	return findRetroBatDirFS(afero.NewOsFs(), cfg.LookupLauncherDefaults("RetroBat", nil).InstallDir,
		paths, func(path string) (string, error) {
			return mediascanner.FindPath(context.Background(), path)
		})
}

var errRetroBatNotInstalled = errors.New("RetroBat installation directory not found")

// findRetroBatDirFS preserves discovery failures and filesystem casing. Only
// absent automatic candidates produce errRetroBatNotInstalled; configured
// paths and I/O failures remain distinguishable from an optional installation.
func findRetroBatDirFS(
	fs afero.Fs, configured string, candidates []string, normalize func(string) (string, error),
) (string, error) {
	var failures []error
	if configured != "" {
		info, err := fs.Stat(configured)
		if err == nil && !info.IsDir() {
			err = errors.New("installation path is not a directory")
		}
		if err == nil {
			var path string
			path, err = normalize(configured)
			if err == nil {
				return path, nil
			}
		}
		failures = append(failures, fmt.Errorf("configured RetroBat directory: %w", err))
		log.Warn().Err(err).Msg("configured RetroBat directory unavailable; trying automatic discovery")
	}
	for _, candidate := range candidates {
		info, err := fs.Stat(candidate)
		if err != nil {
			// A built-in candidate on an empty removable or optical drive is
			// as absent as a missing folder.
			if !os.IsNotExist(err) && !errors.Is(err, windows.ERROR_NOT_READY) {
				failures = append(failures, fmt.Errorf("probe RetroBat directory: %w", err))
			}
			continue
		}
		if !info.IsDir() {
			continue
		}
		info, err = fs.Stat(filepath.Join(candidate, "retrobat.exe"))
		if err != nil {
			if !os.IsNotExist(err) {
				failures = append(failures, fmt.Errorf("probe RetroBat executable: %w", err))
			}
			continue
		}
		if info.IsDir() {
			continue
		}
		path, err := normalize(candidate)
		if err == nil {
			return path, nil
		}
		failures = append(failures, fmt.Errorf("normalize RetroBat directory: %w", err))
	}
	if len(failures) > 0 {
		return "", fmt.Errorf("RetroBat installation discovery failed: %w", errors.Join(failures...))
	}
	return "", errRetroBatNotInstalled
}

func killRetroBatGame(cfg *config.Instance) error {
	log.Debug().Msg("killing game via EmulationStation API")

	running, err := killRetroBatViaESAPI()
	if err == nil {
		return nil
	}
	if !running {
		return err
	}

	log.Debug().Err(err).Msg("RetroBat ES API kill failed, trying path-scoped process fallback")
	retroBatDir, dirErr := retroBatFindDir(cfg)
	if dirErr != nil {
		return fmt.Errorf(
			"RetroBat ES API kill failed and install directory was not found: %w",
			errors.Join(err, dirErr),
		)
	}

	killed, fallbackErr := killRetroBatEmulatorProcesses(retroBatDir)
	if fallbackErr != nil {
		return fmt.Errorf("RetroBat ES API kill failed and process fallback failed: %w", fallbackErr)
	}
	if killed == 0 {
		return fmt.Errorf("RetroBat ES API kill failed and no RetroBat emulator process was found: %w", err)
	}

	retroBatSleep(retroBatKillVerifyDelay)
	_, running, checkErr := retroBatAPIRunningGame()
	if checkErr != nil {
		// ES answered but not with a usable game state, so the stop cannot be
		// confirmed. Only an unreachable ES counts as the game being gone.
		if errors.Is(checkErr, esapi.ErrInvalidRunningGameResponse) ||
			errors.Is(checkErr, esapi.ErrUnexpectedStatus) ||
			errors.Is(checkErr, esapi.ErrRouteUnsupported) {
			return fmt.Errorf("failed to verify RetroBat process fallback: %w", checkErr)
		}
		log.Debug().Err(checkErr).Msg("ES API unavailable while verifying process fallback")
		return nil
	}
	if !running {
		log.Info().Int("processes", killed).Msg("game stopped after RetroBat process fallback")
		return nil
	}

	return fmt.Errorf("game still running after RetroBat process fallback killed %d process(es)", killed)
}

func killRetroBatViaESAPI() (bool, error) {
	sawRunning := false
	for i := range retroBatKillRetries {
		_, running, err := retroBatAPIRunningGame()
		switch {
		case err != nil:
			log.Debug().Err(err).Msg("ES API unavailable while checking running game")
		case !running:
			log.Info().Msg("game no longer running")
			return false, nil
		default:
			sawRunning = true
		}

		log.Debug().Msgf("game still running, attempting ES API kill: %d/%d", i+1, retroBatKillRetries)
		err = retroBatAPIEmuKill()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			log.Debug().Err(err).Msg("ES API kill attempt failed")
		}

		if i < retroBatKillRetries-1 {
			retroBatSleep(retroBatKillRetryDelay)
		}
	}

	_, running, err := retroBatAPIRunningGame()
	if err == nil && !running {
		log.Info().Msg("game stopped after retries")
		return false, nil
	}
	if err == nil {
		sawRunning = true
	}
	if !sawRunning {
		return false, fmt.Errorf(
			"failed to verify running game via RetroBat ES API after %d retries",
			retroBatKillRetries,
		)
	}

	return true, fmt.Errorf("failed to kill game via RetroBat ES API after %d retries", retroBatKillRetries)
}

func killRetroBatEmulatorProcesses(retroBatDir string) (int, error) {
	processes, err := retroBatListProcesses()
	if err != nil {
		return 0, err
	}

	emulatorsDir := filepath.Join(retroBatDir, "emulators")
	killed := 0
	var killErrs []error
	for _, proc := range processes {
		if !isRetroBatEmulatorProcess(emulatorsDir, proc) {
			continue
		}

		log.Debug().Uint32("pid", proc.PID).Str("path", proc.ExePath).Msg("killing RetroBat emulator process")
		ctx, cancel := context.WithTimeout(context.Background(), retroBatProcessKillTimeout)
		err := retroBatKillPIDTree(ctx, proc.PID, emulatorsDir)
		cancel()
		if err != nil {
			killErrs = append(killErrs, fmt.Errorf("kill pid %d: %w", proc.PID, err))
			continue
		}

		killed++
	}

	if killed == 0 && len(killErrs) > 0 {
		return 0, errors.Join(killErrs...)
	}
	return killed, nil
}

func isRetroBatEmulatorProcess(emulatorsDir string, proc windowsProcessInfo) bool {
	if proc.PID == 0 || proc.ExePath == "" {
		return false
	}
	if _, excluded := retroBatFrontendProcesses[strings.ToLower(filepath.Base(proc.ExePath))]; excluded {
		return false
	}
	return helpers.PathHasPrefix(proc.ExePath, emulatorsDir)
}

func listWindowsProcesses() ([]windowsProcessInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("creating process snapshot: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if firstErr := windows.Process32First(snap, &entry); firstErr != nil {
		return nil, fmt.Errorf("enumerating processes: %w", firstErr)
	}

	var processes []windowsProcessInfo
	for {
		if entry.ProcessID != 0 {
			if exePath, pathErr := windowsProcessImagePath(entry.ProcessID); pathErr == nil {
				processes = append(processes, windowsProcessInfo{
					PID:     entry.ProcessID,
					ExePath: exePath,
				})
			}
		}

		err = windows.Process32Next(snap, &entry)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, fmt.Errorf("enumerating processes: %w", err)
		}
	}

	return processes, nil
}

func windowsProcessImagePath(pid uint32) (string, error) {
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err //nolint:wrapcheck // Access denied is expected for some system processes.
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	buf := make([]uint16, int(maxWindowsProcessPath))
	size := maxWindowsProcessPath
	if err := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); err != nil {
		return "", err //nolint:wrapcheck // Preserve Windows error for diagnostics.
	}

	return windows.UTF16ToString(buf[:size]), nil
}

func killWindowsProcessTree(ctx context.Context, pid uint32, emulatorsDir string) error {
	exePath, err := retroBatProcessPath(pid)
	if err != nil {
		return fmt.Errorf("revalidating process path for pid %d: %w", pid, err)
	}
	if !isRetroBatEmulatorProcess(emulatorsDir, windowsProcessInfo{PID: pid, ExePath: exePath}) {
		return fmt.Errorf("process pid %d no longer matches RetroBat emulator path", pid)
	}
	return retroBatRunTaskKill(ctx, pid)
}

const retroBatLauncherPrefix = "RetroBat"

func isRetroBatLauncher(launcher *platforms.Launcher) bool {
	return launcher != nil && strings.HasPrefix(launcher.ID, retroBatLauncherPrefix)
}

// createRetroBatLauncher creates a launcher for a specific RetroBat system.
func createRetroBatLauncher(systemFolder string, info esde.SystemInfo) platforms.Launcher {
	launcherID := info.GetLauncherID()
	systemID := info.SystemID
	return platforms.Launcher{
		ID:                 "RetroBat" + launcherID,
		SystemID:           systemID,
		SkipFilesystemScan: true, // Use gamelist.xml via Scanner
		Test: func(cfg *config.Instance, path string) bool {
			retroBatDir, err := findRetroBatDir(cfg)
			if err != nil {
				return false
			}

			systemDir := filepath.Join(retroBatDir, "roms", systemFolder)

			// Use helper to safely check if path is within systemDir
			// Handles Windows slash normalization and prevents "roms" matching "roms2"
			if helpers.PathHasPrefix(path, systemDir) {
				// Don't match directories or .txt files
				if filepath.Ext(path) == "" || strings.EqualFold(filepath.Ext(path), ".txt") {
					return false
				}
				return true
			}
			return false
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			log.Debug().Str("path", path).Msg("launching game via EmulationStation API")
			err := esapi.APILaunch(path)
			if err != nil {
				return nil, fmt.Errorf("RetroBat ES API launch failed: %w", err)
			}

			log.Info().Str("path", path).Msg("game launched successfully via ES API")
			return nil, nil //nolint:nilnil // API launches don't return a process handle
		},
		Kill: killRetroBatGame,
		Scanner: func(
			_ context.Context,
			cfg *config.Instance,
			_ string,
			_ []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			retroBatDir, err := findRetroBatDir(cfg)
			if err != nil {
				if err == errRetroBatNotInstalled { //nolint:errorlint // Only exact absence, never joined failures.
					return nil, platforms.ErrScannerUnavailable
				}
				return nil, err
			}

			var results []platforms.ScanResult
			gameListPath := filepath.Join(retroBatDir, "roms", systemFolder, "gamelist.xml")

			gameList, err := esapi.ReadGameListXML(gameListPath)
			if err != nil {
				log.Debug().Msgf("error reading gamelist.xml for %s: %s", systemFolder, err)
				return results, nil // Return empty results, don't error
			}

			for i := range gameList.Games {
				results = append(results, platforms.ScanResult{
					Name: gameList.Games[i].Name,
					Path: filepath.Join(retroBatDir, "roms", systemFolder, gameList.Games[i].Path),
				})
			}

			return results, nil
		},
	}
}

// getRetroBatLaunchers returns RetroBat launchers for all known ES-DE systems.
// Launchers are registered statically; the Test function handles runtime detection.
func getRetroBatLaunchers() []platforms.Launcher {
	launchers := make([]platforms.Launcher, 0, len(esde.SystemMap))
	for folder, info := range esde.SystemMap {
		launchers = append(launchers, createRetroBatLauncher(folder, info))
	}
	return launchers
}

const (
	// retroBatReadyPoll is how often a readiness probe asks EmulationStation
	// and the process list.
	retroBatReadyPoll = 250 * time.Millisecond
	// retroBatReadySettle is how long after the emulator's window appears the
	// game is given to start running. EmulationStation reports a game several
	// seconds before its emulator exists, and RetroArch opens its window once
	// it has loaded the content.
	retroBatReadySettle = 500 * time.Millisecond
)

// retroBatLaunchers returns the RetroBat launchers with their readiness probe.
func (p *Platform) retroBatLaunchers() []platforms.Launcher {
	launchers := getRetroBatLaunchers()
	for i := range launchers {
		launchers[i].WaitForReady = p.waitForRetroBatGame
	}
	return launchers
}

// waitForRetroBatGame is the readiness probe for RetroBat games: EmulationStation
// must report the launched game running and the emulator it started must have a
// window. Neither alone is enough: ES announces the game before the emulator
// exists, and a window left over from the previous game must not count.
func (p *Platform) waitForRetroBatGame(ctx context.Context, cfg *config.Instance, media *models.ActiveMedia) error {
	dir, err := retroBatFindDir(cfg)
	if err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrReadinessUnavailable, err)
	}
	emulatorsDir := filepath.Join(dir, "emulators")
	clock := p.clockForReadiness()

	err = platforms.PollReady(ctx, clock, retroBatReadyPoll, func(context.Context) (bool, error) {
		game, running, apiErr := retroBatAPIRunningGame()
		if apiErr != nil {
			return false, fmt.Errorf("%w: %w", platforms.ErrReadinessUnavailable, apiErr)
		}
		if !running || !sameRetroBatPath(game.Path, media.Path) {
			return false, nil
		}
		procs, listErr := retroBatListProcesses()
		if listErr != nil {
			return false, fmt.Errorf("%w: %w", platforms.ErrReadinessUnavailable, listErr)
		}
		for i := range procs {
			if isRetroBatEmulatorProcess(emulatorsDir, procs[i]) && p.processHasWindow(int(procs[i].PID)) {
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("wait for RetroBat game: %w", err)
	}

	select {
	case <-ctx.Done():
		return fmt.Errorf("settle after the RetroBat game window: %w", ctx.Err())
	case <-clock.After(retroBatReadySettle):
		return nil
	}
}

// sameRetroBatPath compares the path EmulationStation reports with the path
// Core launched, which may differ in slash direction and case. A path that
// differs further, such as a relative path or another root, still counts when
// the file name is the same: the probe would otherwise wait out its timeout
// on a game that is running.
func sameRetroBatPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(filepath.ToSlash(filepath.Clean(a)), filepath.ToSlash(filepath.Clean(b))) {
		return true
	}
	nameA, nameB := retroBatFileName(a), retroBatFileName(b)
	if nameA == "" || !strings.EqualFold(nameA, nameB) {
		return false
	}
	log.Debug().Str("reported", a).Str("launched", b).Msg("RetroBat game matched by file name")
	return true
}

// retroBatFileName returns the last element of a path written with either
// slash direction.
func retroBatFileName(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// startRetroBatMediaWatch follows media, a RetroBat game just published as the
// active media. EmulationStation starts the game, so Core holds no process to
// wait on and the ES API is the only signal that it ended. The poller runs only
// while media stays the active media; the returned cancel ends it earlier.
func startRetroBatMediaWatch(
	clock clockwork.Clock,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	media *models.ActiveMedia,
) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	go runRetroBatMediaWatch(ctx, clock, activeMedia, setActiveMedia, media)
	return cancel
}

func sameRetroBatMedia(current, watched *models.ActiveMedia) bool {
	return current != nil && watched != nil &&
		current.LauncherID == watched.LauncherID &&
		current.Path == watched.Path &&
		current.Started.Equal(watched.Started)
}

// runRetroBatMediaWatch clears watched once the ES API reports no running game
// after having reported one. An unreachable ES API says nothing about the game,
// and a game that was never seen running is left alone, since it may simply not
// have started yet.
func runRetroBatMediaWatch(
	ctx context.Context,
	clock clockwork.Clock,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	watched *models.ActiveMedia,
) {
	ticker := clock.NewTicker(retroBatMediaPollInterval)
	defer ticker.Stop()

	seenRunning := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.Chan():
		}

		if !sameRetroBatMedia(activeMedia(), watched) {
			return
		}

		_, running, err := retroBatAPIRunningGame()
		if err != nil {
			log.Debug().Err(err).Msg("RetroBat ES API unavailable while watching running game")
			continue
		}
		if running {
			seenRunning = true
			continue
		}
		if !seenRunning {
			continue
		}

		// Recheck after the API call so media that was replaced meanwhile is
		// never cleared.
		if ctx.Err() != nil || !sameRetroBatMedia(activeMedia(), watched) {
			return
		}
		log.Info().Str("path", watched.Path).Msg("RetroBat game ended, clearing active media")
		setActiveMedia(nil)
		return
	}
}

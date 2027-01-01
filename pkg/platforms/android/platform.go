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

// Package android is the Android platform. It is ordinary Go: everything that
// needs the Android framework goes through the Host the embedding host supplies.
package android

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamedatabase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/hasheous"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/jellyfinlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/launchbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libretrothumbs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/localmedia"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/plexlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/retroachievements"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/rommlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/steamgriddb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/vps"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
)

// errFolderUnavailable reports media in a folder the host no longer lists.
var errFolderUnavailable = errors.New("media folder is no longer granted")

// errNotAFile reports a source path with no segments below its root, which
// names a folder, not a file whose content could be read.
var errNotAFile = errors.New("source path names no file")

// Platform implements platforms.Platform for Android. Input and screenshots
// have no host capability yet and report ErrNotSupported.
type Platform struct {
	// MenuReturn tells the service when the user is back from a launched app.
	platforms.MenuReturn
	// away is the launch the user has not returned from, or nil when Zaparoo
	// itself is in front.
	away             atomic.Pointer[departure]
	snapshotAt       time.Time
	launcherContexts platforms.LauncherContextManager
	activeMedia      func() *models.ActiveMedia
	setActiveMedia   func(*models.ActiveMedia)
	host             Host
	historyHooks     platforms.MediaHistoryHooks
	deviceChanged    func()
	folders          map[string]string
	clock            func() time.Time
	snapshot         *hostSnapshot
	entryByID        map[string]*catalogEntry
	deviceStatus     *DeviceStatus
	db               *database.Database
	settings         platforms.Settings
	usb              *usbhost.Bus
	usbDetach        func()
	sleepChanged     func(asleep bool)
	entries          []catalogEntry
	mu               syncutil.RWMutex
	deviceMu         syncutil.RWMutex
	snapshotMu       syncutil.Mutex
	// departures counts the launches that took the user out of Zaparoo.
	departures atomic.Uint64
}

var (
	_ platforms.Platform             = (*Platform)(nil)
	_ platforms.SourceRootReader     = (*Platform)(nil)
	_ platforms.SourceFileReader     = (*Platform)(nil)
	_ platforms.SourceFileCopier     = (*Platform)(nil)
	_ platforms.MediaHistoryRecorder = (*Platform)(nil)
	_ platforms.MenuReporter         = (*Platform)(nil)
	_ platforms.SleepReporter        = (*Platform)(nil)
)

// New builds the platform over the directories the host owns. A nil host
// yields a platform with no launchers and no media.
func New(settings platforms.Settings, host Host) (*Platform, error) {
	entries, err := loadCatalog()
	if err != nil {
		return nil, fmt.Errorf("load launcher catalog: %w", err)
	}
	entryByID := make(map[string]*catalogEntry, len(entries))
	folders := make(map[string][]string)
	for i := range entries {
		system := entries[i].definition.System
		if _, ok := folders[system]; !ok {
			folders[system] = systemFolders(system)
		}
		entries[i].folders = folders[system]
		entryByID[entries[i].definition.ID] = &entries[i]
	}
	if err := validateBuiltEntries(entryByID); err != nil {
		return nil, err
	}
	p := &Platform{
		host:      host,
		settings:  settings,
		entries:   entries,
		entryByID: entryByID,
	}
	if host != nil {
		p.usb = usbhost.New(host.OpenUSB)
	}
	return p, nil
}

// systemFolders is every folder name a system's media may sit in, directly
// below a media folder: its EmulationStation folders, its ID and its aliases.
// Matching is case-insensitive, so names differing only in case are listed
// once.
func systemFolders(systemID string) []string {
	names := esde.GetFoldersForSystemID(systemID)
	names = append(names, systemID)
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		names = append(names, system.Aliases...)
	}
	slices.Sort(names)
	folders := make([]string, 0, len(names))
	for _, name := range names {
		if !slices.ContainsFunc(folders, func(folder string) bool { return strings.EqualFold(folder, name) }) {
			folders = append(folders, name)
		}
	}
	return folders
}

// validateBuiltEntries checks the templates of the launchers Core builds
// rather than reads from the catalog, and that none shares an ID with a
// catalog launcher or the generic installed-apps launcher, as loadCatalog
// does for its own.
func validateBuiltEntries(catalog map[string]*catalogEntry) error {
	entries := make([]*catalogEntry, 0, 1+len(gameNativeEntries))
	entries = append(entries, &scummVMEntry)
	for i := range gameNativeEntries {
		entries = append(entries, &gameNativeEntries[i].catalogEntry)
	}
	for _, entry := range entries {
		id := entry.definition.ID
		if _, clash := catalog[id]; clash || id == installedAppsID || id == installedAppsNonGameID {
			return fmt.Errorf("built launcher %s clashes with a registered launcher: %w", id, ErrLaunchDefinition)
		}
		if err := entry.definition.Validate(); err != nil {
			return fmt.Errorf("built launcher %s: %w", id, err)
		}
	}
	return nil
}

func (*Platform) ID() string { return platformids.Android }

func (p *Platform) StartPre(*config.Instance) error {
	p.attachUSB()
	return nil
}

func (p *Platform) StartPost(
	ctx context.Context,
	_ *config.Instance,
	launcherContexts platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	db *database.Database,
	_ *idle.Scheduler,
) error {
	p.mu.Lock()
	p.launcherContexts = launcherContexts
	p.activeMedia = activeMedia
	p.setActiveMedia = setActiveMedia
	p.db = db
	p.mu.Unlock()
	go func() {
		if err := p.ReconcileExternalSessions(ctx); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Msg("Android startup session reconciliation deferred")
		}
	}()
	return nil
}

// Stop drops the launcher contexts StartPost supplied. A host reuses one
// Platform across starts, and the manager from the previous run holds a
// cancelled context: leaving it in place makes launcherContext's readiness
// check pass with a dead context instead of refusing the launch.
func (p *Platform) Stop() error {
	p.detachUSB()
	p.mu.Lock()
	p.launcherContexts = nil
	p.activeMedia = nil
	p.setActiveMedia = nil
	p.db = nil
	p.mu.Unlock()
	return nil
}

// RecordsHistory reports whether this platform writes the play history of
// media itself: everything that runs in another app. Media Core plays, such as
// music, is left to the service.
func (p *Platform) RecordsHistory(media *models.ActiveMedia) bool {
	if media == nil {
		return false
	}
	switch media.LauncherID {
	case installedAppsID, installedAppsNonGameID, scummVMStandaloneID:
		return true
	}
	_, registered := p.entryByID[media.LauncherID]
	return registered || gameNativeEntryByID(media.LauncherID) != nil
}

// endGame ends the active media of a game the user has left and tells the
// service Zaparoo is in front again.
func (p *Platform) endGame() {
	p.mu.RLock()
	active, set := p.activeMedia, p.setActiveMedia
	p.mu.RUnlock()
	if active != nil && set != nil && p.RecordsHistory(active()) {
		set(nil)
	}
	p.ReturnedToMenu()
}

// publishLaunch passes launched media on as the active media, unless the user
// was already back from it by then.
func (p *Platform) publishLaunch(departuresBefore uint64) func(*models.ActiveMedia) {
	return func(media *models.ActiveMedia) {
		p.mu.RLock()
		set := p.setActiveMedia
		p.mu.RUnlock()
		if set == nil || (media != nil && p.departures.Load() != departuresBefore && p.AtMenu()) {
			return
		}
		set(media)
	}
}

// SetMediaHistoryHooks receives the service's profile and history
// notification hooks. Android history for a game in another app comes from
// session reconciliation, not the active-media tracker.
func (p *Platform) SetMediaHistoryHooks(hooks platforms.MediaHistoryHooks) {
	p.mu.Lock()
	p.historyHooks = hooks
	p.mu.Unlock()
}

func (p *Platform) mediaHistoryHooks() platforms.MediaHistoryHooks {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.historyHooks
}

func (p *Platform) database() *database.Database {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.db
}

// hostSnapshot returns the memoised host report, asking the host again once
// it is older than hostSnapshotTTL or was invalidated. Launcher listing and
// launch both read the same report instead of each sweeping the host.
func (p *Platform) hostSnapshot() *hostSnapshot {
	p.snapshotMu.Lock()
	defer p.snapshotMu.Unlock()
	now := p.now()
	if p.snapshot != nil && now.Sub(p.snapshotAt) < hostSnapshotTTL && !now.Before(p.snapshotAt) {
		return p.snapshot
	}
	p.snapshot = newHostSnapshot(p.host)
	p.snapshotAt = now
	return p.snapshot
}

// InvalidateHostSnapshot drops the memoised host report so the next launcher
// listing or launch asks the host again. An embedding host calls it when
// packages are installed, removed or changed, and when the RetroArch core
// list changes.
func (p *Platform) InvalidateHostSnapshot() {
	p.snapshotMu.Lock()
	defer p.snapshotMu.Unlock()
	p.snapshot = nil
}

// RefreshLauncherDependencies drops the memoised host report, so an explicit
// launchers.refresh sees a RetroArch core install without waiting out
// hostSnapshotTTL.
func (p *Platform) RefreshLauncherDependencies() error {
	p.InvalidateHostSnapshot()
	return nil
}

func (p *Platform) now() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

func (p *Platform) Settings() platforms.Settings { return p.settings }

// Interactive reports whether the display is interactive right now, for
// platforms.InteractivityReader. A platform with no host yet defaults to
// interactive, the same as the normal, safe-by-default answer every other
// nil-host query on this type gives: never silently treat a background
// feature as ineligible just because the host has not connected yet.
func (p *Platform) Interactive() bool {
	if p.host == nil {
		return true
	}
	return p.host.Interactive()
}

// SetOnSleepChanged registers the hook SetAsleep runs.
func (p *Platform) SetOnSleepChanged(hook func(asleep bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sleepChanged = hook
}

// SetAsleep records that the device went to sleep or woke. The host calls it
// as the display goes off, and once it is on again and unlocked. Nothing else
// would stop Core there: music it plays keeps the device running.
func (p *Platform) SetAsleep(asleep bool) {
	p.mu.RLock()
	hook := p.sleepChanged
	p.mu.RUnlock()
	if hook != nil {
		hook(asleep)
	}
}

func (*Platform) ScanHook(*tokens.Token) error { return nil }

// RootDirs is empty: media comes from the host's media folders, which Core
// indexes as source roots.
func (*Platform) RootDirs(*config.Instance) []string { return nil }

// StopActiveLauncher ends the running game as far as Android allows, which is
// to bring Zaparoo back in front of it. An app may not close another one: the
// game stays paused in the background until Android needs the memory.
//
// Nothing is done ahead of another launch. The new game comes up in front of
// the old one, and an app that runs one game at a time replaces it by itself.
func (p *Platform) StopActiveLauncher(intent platforms.StopIntent) error {
	if intent == platforms.StopForPreemption || p.AtMenu() {
		return nil
	}
	if p.host == nil {
		return unsupported("stop launcher")
	}
	if err := p.host.ShowMenu(); err != nil {
		// The game is still in front.
		return fmt.Errorf("%w: show Zaparoo: %w", platforms.ErrStopFailed, err)
	}
	if left := p.away.Swap(nil); left != nil {
		p.endGame()
	}
	return nil
}

// AtMenu reports whether Zaparoo itself is in front, rather than an app a
// launch started.
func (p *Platform) AtMenu() bool { return p.away.Load() == nil }

// ReturnToMenu brings Zaparoo back in front of the running game.
func (p *Platform) ReturnToMenu() error { return p.StopActiveLauncher(platforms.StopForMenu) }

func (*Platform) SetTrackedProcess(*os.Process) {}

func (*Platform) LaunchSystem(*config.Instance, string) error { return unsupported("launch system") }

func (*Platform) KeyboardPress(string) error { return unsupported("keyboard input") }

func (*Platform) GamepadPress(string) error { return unsupported("gamepad input") }

func (*Platform) Screenshot() (*platforms.ScreenshotResult, error) {
	return nil, unsupported("screenshot")
}

func (*Platform) ForwardCmd(*platforms.CmdEnv) (platforms.CmdResult, error) {
	return platforms.CmdResult{}, unsupported("platform command")
}

func (*Platform) LookupMapping(*tokens.Token) (string, bool) { return "", false }

func (*Platform) ConsoleManager() platforms.ConsoleManager { return platforms.NoOpConsoleManager{} }

// ManagedByPackageManager is true: the host's package is the only update path.
func (*Platform) ManagedByPackageManager() bool { return true }

// Scrapers offers the libretro thumbnail scraper (box art, screenshots and
// title screens for indexed media, matched by libretro's own sanitised name;
// it never runs automatically after indexing, since it downloads from a
// public server), the embedded game catalog, the RomM scraper and, once a
// host is present, an app icon scraper for installed apps offered as media.
func (p *Platform) Scrapers(cfg *config.Instance) map[string]platforms.Scraper {
	rommServer := rommlib.NewPlatformScraper(cfg)
	jellyfinServer := jellyfinlib.NewPlatformScraper()
	plexServer := plexlib.NewPlatformScraper()
	thumbnails := libretrothumbs.NewPlatformScraper()
	screenScraper := screenscraper.NewPlatformScraper()
	hasheousScraper := hasheous.NewPlatformScraper()
	folderCovers := localmedia.NewPlatformScraper()
	catalog := gamedatabase.NewPlatformScraper(nil)
	mameData := mame.NewPlatformScraper(nil)
	arcadeDB := arcadedb.NewPlatformScraper(nil)
	launchBox := launchbox.NewPlatformScraper(nil)
	retroAchievements := retroachievements.NewPlatformScraper(nil)
	steamGridDB := steamgriddb.NewPlatformScraper()
	vpsScraper := vps.NewPlatformScraper()
	scrapers := map[string]platforms.Scraper{
		thumbnails.ID:        thumbnails,
		screenScraper.ID:     screenScraper,
		hasheousScraper.ID:   hasheousScraper,
		folderCovers.ID:      folderCovers,
		catalog.ID:           catalog,
		mameData.ID:          mameData,
		arcadeDB.ID:          arcadeDB,
		launchBox.ID:         launchBox,
		retroAchievements.ID: retroAchievements,
		steamGridDB.ID:       steamGridDB,
		vpsScraper.ID:        vpsScraper,
		rommServer.ID:        rommServer,
		jellyfinServer.ID:    jellyfinServer,
		plexServer.ID:        plexServer,
	}
	if p.host != nil {
		apps := p.appScraper()
		scrapers[apps.ID] = apps
	}
	return scrapers
}

// SourceRoots lists the media folders the user granted to the host.
func (p *Platform) SourceRoots(ctx context.Context) ([]string, error) {
	if p.host == nil {
		return nil, nil
	}
	references, err := p.host.MediaFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list host media folders: %w", err)
	}
	folders := make(map[string]string, len(references))
	roots := make([]string, 0, len(references))
	for _, reference := range references {
		if reference == "" {
			continue
		}
		root := platforms.SourceRootPath(reference)
		id := strings.TrimPrefix(root, platforms.SourceScheme+"://")
		if _, duplicate := folders[id]; duplicate {
			continue
		}
		folders[id] = reference
		roots = append(roots, root)
	}
	p.mu.Lock()
	p.folders = folders
	p.mu.Unlock()
	return roots, nil
}

// ReadSourceDir lists a directory in one of the host's media folders.
func (p *Platform) ReadSourceDir(ctx context.Context, path string) ([]platforms.SourceEntry, error) {
	if p.host == nil {
		return nil, unsupported("read media without a host")
	}
	id, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return nil, fmt.Errorf("read media directory: %w", err)
	}
	reference, err := p.folderReference(ctx, id)
	if err != nil {
		return nil, err
	}
	entries, err := p.host.ReadMediaDir(ctx, reference, segments)
	if err != nil {
		return nil, fmt.Errorf("read host media directory: %w", err)
	}
	return entries, nil
}

// ReadSourceFile returns up to limit+1 bytes of the file at path, so an
// oversized file is detectable. Unlike SourceRoots/ReadSourceDir, this is not
// part of platforms.SourceRootReader (indexing never calls it) - it satisfies
// the separate platforms.SourceFileReader capability instead, used at launch
// time by ScummVM/GameNative and to serve a scraped folder cover's bytes.
func (p *Platform) ReadSourceFile(ctx context.Context, path string, limit int64) ([]byte, error) {
	if p.host == nil {
		return nil, unsupported("read media without a host")
	}
	id, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return nil, fmt.Errorf("read media file: %w", err)
	}
	if len(segments) == 0 {
		return nil, errNotAFile
	}
	reference, err := p.folderReference(ctx, id)
	if err != nil {
		return nil, err
	}
	content, err := p.host.ReadFile(ctx, reference, segments, limit)
	if err != nil {
		return nil, fmt.Errorf("read host media file: %w", err)
	}
	return content, nil
}

// CopySourceFile writes the whole file at path to dest, for content Core opens
// by path itself, such as a music track played in-process.
func (p *Platform) CopySourceFile(ctx context.Context, path, dest string) error {
	if p.host == nil {
		return unsupported("copy media without a host")
	}
	id, segments, err := platforms.SourceLocation(path)
	if err != nil {
		return fmt.Errorf("copy media file: %w", err)
	}
	if len(segments) == 0 {
		return errNotAFile
	}
	reference, err := p.folderReference(ctx, id)
	if err != nil {
		return err
	}
	if err := p.host.CopyFile(ctx, reference, segments, dest); err != nil {
		return fmt.Errorf("copy host media file: %w", err)
	}
	return nil
}

// folderReference returns the host reference of the source root id. A root
// not seen since the last listing, as after a restart, lists the folders
// again before giving up.
func (p *Platform) folderReference(ctx context.Context, id string) (string, error) {
	p.mu.RLock()
	reference, ok := p.folders[id]
	p.mu.RUnlock()
	if ok {
		return reference, nil
	}
	if _, err := p.SourceRoots(ctx); err != nil {
		return "", err
	}
	p.mu.RLock()
	reference, ok = p.folders[id]
	p.mu.RUnlock()
	if !ok {
		return "", errFolderUnavailable
	}
	return reference, nil
}

func (p *Platform) launcherContext() context.Context {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.launcherContexts == nil {
		return nil
	}
	return p.launcherContexts.GetContext()
}

func unsupported(operation string) error {
	return fmt.Errorf("%s on Android: %w", operation, platforms.ErrNotSupported)
}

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

package mediascanner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/browseprefix"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/perfmetrics"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/gameid"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/romm"
	"github.com/charlievieth/fastwalk"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Batch configuration for transaction optimization
const (
	maxFilesPerTransaction = 5000
	// throttledMaxFilesPerTransaction is used instead of maxFilesPerTransaction
	// while background indexing is explicitly throttled or paused.
	throttledMaxFilesPerTransaction = 500
	disabledWALAutoCheckpoint       = 0
	defaultWALAutoCheckpoint        = 1000
	mediaDatabaseCorruptMessage     = "media database is corrupt; manual repair or rebuild required; " +
		"original database left untouched"
	// walkEntryWaitInterval is how often (in scanned filesystem entries) the
	// parallel directory walk checks the pauser, besides walkWaitInterval.
	// Short enough that a throttled walk still yields promptly even on a
	// directory with few matched files.
	walkEntryWaitInterval = 200
	// rootValidationConcurrency bounds the goroutines probing root folders in
	// parallel. Probes are independent metadata reads; running a few at once
	// hides the per-root latency of cold or slow storage without stampeding it.
	rootValidationConcurrency = 4
	slowZIPListingThreshold   = 5 * time.Second
)

// logIndexingEnvironment records the storage and version context for an
// indexing run once, up front: the effective pragmas (logged separately,
// after configureIndexingPragmas applies them) tell us what SQLite is doing;
// this tells us what it's doing it on. Best-effort — a lookup failure logs a
// warning and indexing proceeds regardless.
func logIndexingEnvironment(db database.MediaDBI, platform platforms.Platform) {
	dbPath := db.GetDBPath()
	event := log.Info().
		Str("version", config.AppVersion).
		Str("platform", platform.ID()).
		Str("dbPath", dbPath)

	if storage, ok := helpers.StorageInfoForPath(dbPath); ok {
		event = event.
			Str("fsType", storage.FSType).
			Str("mountPoint", storage.Mountpoint).
			Str("mountSource", storage.Source).
			Str("mountOptions", storage.Options)
	}

	if freeBytes, freeErr := helpers.FreeDiskSpace(dbPath); freeErr != nil {
		log.Warn().Err(freeErr).Msg("failed to determine free disk space before indexing")
	} else {
		event = event.Uint64("freeDiskBytes", freeBytes)
	}

	event.Msg("media indexing environment")
}

// logEffectiveIndexingPragmas reads back the pragmas actually applied to the
// pool after configureIndexingPragmas ran, rather than trusting the request —
// SetWALAutoCheckpoint (mediadb.go) skips a connection it cannot acquire
// within its timeout, so a value set there can silently fail to reach every
// physical connection. Best-effort, like logIndexingEnvironment above.
func logEffectiveIndexingPragmas(ctx context.Context, db database.MediaDBI) {
	database.LogEffectivePragmasForDB(
		ctx, db.UnsafeGetSQLDb(), "media-indexing", database.SynchronousNormal, database.UnsetPageSize,
	)
}

// checkWALJournalMode reports a clear error when the media database is not in
// WAL journal mode, instead of the silent mid-index hang a rollback journal
// would otherwise cause (see the caller's comment for why). Verification
// itself is best-effort: an inability to check — no open handle, connection
// acquire failure, or pragma read failure — logs a warning and lets indexing
// proceed, the same tolerance every other diagnostic in this file applies.
// Only a definite non-WAL journal mode returns an error.
func checkWALJournalMode(ctx context.Context, db database.MediaDBI) error {
	sqlDB := db.UnsafeGetSQLDb()
	if sqlDB == nil {
		log.Warn().Msg("no database handle available to verify WAL journal mode before indexing; continuing")
		return nil
	}

	journalConn, connErr := sqlDB.Conn(ctx)
	if connErr != nil {
		log.Warn().Err(connErr).Msg("failed to verify WAL journal mode before indexing; continuing")
		return nil
	}
	pragmas, pragmaErr := database.ReadEffectivePragmas(ctx, journalConn)
	if closeErr := journalConn.Close(); closeErr != nil {
		log.Warn().Err(closeErr).Msg("failed to release WAL journal mode verification connection")
	}
	switch {
	case pragmaErr != nil:
		log.Warn().Err(pragmaErr).Msg("failed to verify WAL journal mode before indexing; continuing")
		return nil
	case pragmas.JournalMode != "wal":
		return fmt.Errorf(
			"media database is not in WAL journal mode (got %q); indexing requires WAL for its "+
				"batched per-system transactions and would hang under a rollback journal instead of failing",
			pragmas.JournalMode)
	default:
		return nil
	}
}

// batchCommitLimit returns the file-count threshold for committing an
// indexing batch. Explicitly throttled or paused work uses smaller commits so
// each fsync burst yields sooner to foreground activity. Baseline pacing does
// not change transaction size.
func batchCommitLimit(pauser *syncutil.Pauser) int {
	if pauser.IsThrottled() || pauser.IsPaused() {
		return throttledMaxFilesPerTransaction
	}
	return maxFilesPerTransaction
}

type indexingPragmaDB interface {
	SetIndexingCacheSize(enable bool)
	SetWALAutoCheckpoint(pages int)
}

// configureIndexingPragmas disables SQLite's automatic WAL checkpointing for the
// duration of indexing, on every platform (not just resource-constrained ones):
// device measurement on #1279 showed automatic checkpointing running inside
// tx.Commit at the previous constrained 128-page threshold produced worse commit
// stalls than the original report it was meant to fix (up to 29.5s, vs 16.6s
// before), while checkpointLargeWAL's own explicit, logged checkpoint never once
// fired because its threshold was unreachable. checkpointLargeWAL (now at a
// reachable threshold — mediaWALCheckpointThreshold, mediadb.go) replaces it as
// the sole, deliberate, measured checkpoint mechanism during indexing.
func configureIndexingPragmas(db indexingPragmaDB) func() {
	db.SetIndexingCacheSize(true)
	db.SetWALAutoCheckpoint(disabledWALAutoCheckpoint)
	return func() {
		db.SetWALAutoCheckpoint(defaultWALAutoCheckpoint)
		db.SetIndexingCacheSize(false)
	}
}

// maxReconcileRowsPerTransaction is kept for tests that exercise historical
// reconcile-volume commits. Production now commits at every system boundary;
// only the file-limit path can still commit mid-system.
var maxReconcileRowsPerTransaction int64 = 50000

// Producer IDs for the sources that are not launcher scanners. Launcher
// scanners use their launcher ID. The prefix keeps them apart from any
// launcher ID.
const (
	scanProducerFilesystem  = "core:filesystem"
	scanProducerLaunchables = "core:launchables"
)

// scanProducers tracks which sources reported each scan result of one
// system, keyed by scanResultIdentity so coalesced duplicates share one set.
type scanProducers map[string][]string

func (p scanProducers) add(files []platforms.ScanResult, producer string) {
	// Most results have a single producer, so they share one list instead of
	// each allocating its own. Its capacity is its length, so appending a
	// second producer to it copies rather than writing into the shared list.
	only := []string{producer}
	for i := range files {
		key := scanResultIdentity(files[i].Path)
		existing := p[key]
		switch {
		case len(existing) == 0:
			p[key] = only
		case !slices.Contains(existing, producer):
			p[key] = append(existing, producer)
		}
	}
}

// piped returns the producers after a pipeline scanner replaced the result
// list with out. A result that was already in the list keeps the sources that
// reported it; a result the scanner added is attributed to the scanner.
func (p scanProducers) piped(out []platforms.ScanResult, producer string) scanProducers {
	next := make(scanProducers, len(out))
	for i := range out {
		key := scanResultIdentity(out[i].Path)
		if _, done := next[key]; done {
			continue
		}
		if existing, ok := p[key]; ok {
			next[key] = existing
		} else {
			next[key] = []string{producer}
		}
	}
	return next
}

func (p scanProducers) of(path string) []string {
	return p[scanResultIdentity(path)]
}

func scanResultIdentity(path string) string {
	if schemeEnd := strings.Index(path, "://"); schemeEnd > 0 {
		return strings.ToLower(path[:schemeEnd]) + path[schemeEnd:]
	}
	return helpers.NormalizePathForComparison(path)
}

func coalesceScanResults(systemID string, files []platforms.ScanResult) []platforms.ScanResult {
	if len(files) < 2 {
		return files
	}

	result := files[:0]
	positions := make(map[string]int, len(files))
	sourceConflicts := make(map[string]bool)
	linkConflicts := make(map[string]bool)
	for _, file := range files {
		key := scanResultIdentity(file.Path)
		position, found := positions[key]
		if !found {
			positions[key] = len(result)
			result = append(result, file)
			continue
		}

		existing := &result[position]
		if existing.Name == "" {
			existing.Name = file.Name
		} else if file.Name != "" && file.Name != existing.Name {
			log.Debug().
				Str("system", systemID).
				Str("path", existing.Path).
				Str("keptName", existing.Name).
				Str("ignoredName", file.Name).
				Msg("coalesced scan result with conflicting name")
		}
		if existing.UnicodeFileName == "" {
			existing.UnicodeFileName = file.UnicodeFileName
		}
		if !sourceConflicts[key] {
			switch {
			case existing.Source == nil:
				existing.Source = file.Source
			case file.Source != nil && *existing.Source != *file.Source:
				existing.Source = nil
				sourceConflicts[key] = true
				log.Warn().Str("system", systemID).Str("path", existing.Path).
					Msg("coalesced scan result with conflicting media source provenance")
			}
		}
		if !linkConflicts[key] {
			switch {
			case existing.LinkTarget == "":
				existing.LinkTarget = file.LinkTarget
			case file.LinkTarget != "" && existing.LinkTarget != file.LinkTarget:
				existing.LinkTarget = ""
				linkConflicts[key] = true
			}
		}
		existing.NoExt = existing.NoExt || file.NoExt
	}
	return result
}

func detectBrowsePrefixPolicy(files []platforms.ScanResult, threshold float64, minFiles int) browseprefix.Policy {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	return browseprefix.DetectPolicyForPaths(paths, threshold, minFiles)
}

// detectNumberingPattern returns true when a directory looks like a ranked list.
// Kept for focused scanner tests; production code uses detectBrowsePrefixPolicy.
func detectNumberingPattern(files []platforms.ScanResult, threshold float64, minFiles int) bool {
	return detectBrowsePrefixPolicy(files, threshold, minFiles).Kind == browseprefix.KindRank
}

func isSQLiteDatabaseCorrupt(err error) bool {
	return database.IsCorruptionError(err)
}

// noteIndexingCorruption flags the media database corrupt during indexing so the
// recovery flow rebuilds it: it logs an integrity fingerprint, writes the durable
// corrupt marker, persists the corrupt status, and clears the last-indexed-system
// pointer. It must run after any active transaction has been rolled back so the
// terminal status is not rolled back with the failed indexing transaction.
func noteIndexingCorruption(db database.MediaDBI, reason string) {
	log.Error().Strs("integrity", db.IntegrityReport()).
		Msg("media database integrity check after corruption detected during indexing")
	db.MarkCorrupt(reason)
	if setErr := db.SetIndexingStatus(mediadb.IndexingStatusCorrupt); setErr != nil {
		logPostCorruptionStateError(setErr, "failed to mark media database as corrupt")
	}
	if setErr := db.SetLastIndexedSystem(""); setErr != nil {
		logPostCorruptionStateError(setErr, "failed to clear last indexed system after corrupt database detection")
	}
}

func logPostCorruptionStateError(err error, msg string) {
	if isSQLiteDatabaseCorrupt(err) {
		log.Debug().Err(err).Msg(msg)
		return
	}
	log.Error().Err(err).Msg(msg)
}

func finalizeIndexingError(db database.MediaDBI, err error) {
	switch {
	case err == nil:
		return
	case err.Error() == mediaDatabaseCorruptMessage:
		// Preserve corruption status discovered before this run.
		return
	case isSQLiteDatabaseCorrupt(err):
		// Corruption wins over cancellation when joined cleanup errors contain both.
		noteIndexingCorruption(db, fmt.Sprintf("media indexing failed: %v", err))
	case errors.Is(err, context.Canceled):
		if setErr := db.SetIndexingStatus(mediadb.IndexingStatusCancelled); setErr != nil {
			logMaintenanceError(setErr, "failed to set indexing status to cancelled after cancellation")
		}
	case errors.Is(err, context.DeadlineExceeded):
		return
	default:
		if setErr := db.SetIndexingStatus(mediadb.IndexingStatusFailed); setErr != nil {
			logMaintenanceError(setErr, "failed to set indexing status to failed after error")
		}
	}
}

// bestEffortMaintenanceError preserves self-healing behavior for ordinary cache
// and status failures while ensuring corruption and cancellation abort the run.
// Callers must return the wrapped error so finalizeIndexingError can persist the
// terminal status after transaction cleanup.
func bestEffortMaintenanceError(err error, msg string) error {
	if err == nil {
		return nil
	}
	if isSQLiteDatabaseCorrupt(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", msg, err)
	}
	logMaintenanceError(err, msg)
	return nil
}

// logMaintenanceError logs an indexing maintenance failure (status writes, cache
// population). When the failure is just the service context being cancelled
// mid-index — an expected shutdown condition — it logs at Debug; a failing,
// read-only or full disk logs at Warn; any other failure logs at Error so
// genuine problems stay visible in Sentry.
func logMaintenanceError(err error, msg string) {
	if errors.Is(err, context.Canceled) {
		log.Debug().Err(err).Msg(msg)
		return
	}
	log.WithLevel(database.StorageFailureLevel(err)).Err(err).Msg(msg)
}

type PathResult struct {
	Path   string
	System systemdefs.System
}

type indexingPlanStore interface {
	SetIndexingPlanSystems(systemIDs []string) error
	GetIndexingPlanSystems() ([]string, error)
}

func systemIDsFromDefs(systems []systemdefs.System) []string {
	systemIDs := make([]string, 0, len(systems))
	for _, system := range systems {
		systemIDs = append(systemIDs, system.ID)
	}
	return systemIDs
}

func systemDefsFromIDs(systemIDs []string) (systems []systemdefs.System, missing []string) {
	systems = make([]systemdefs.System, 0, len(systemIDs))
	missing = make([]string, 0)
	for _, systemID := range systemIDs {
		system, err := systemdefs.GetSystem(systemID)
		if err != nil || system == nil {
			missing = append(missing, systemID)
			continue
		}
		systems = append(systems, *system)
	}
	return systems, missing
}

func incompleteIndexedSystems(systems []systemdefs.System, completedSystems map[string]bool) []string {
	missing := make([]string, 0)
	for _, system := range systems {
		if !completedSystems[system.ID] {
			missing = append(missing, system.ID)
		}
	}
	return missing
}

// FindPath case-insensitively finds a file/folder at a path and returns the actual filesystem case.
// On case-insensitive filesystems (Windows, macOS), this ensures we get the real case from the filesystem
// rather than preserving the input case, which prevents case-mismatch issues during string comparisons.
//
// This function recursively normalizes the entire path from root to leaf to ensure all components
// match the actual filesystem case.
//
// Special handling:
//   - Linux: Prefers exact match before case-insensitive match (handles File.txt vs file.txt)
//   - Windows: Handles 8.3 short names (PROGRA~1) via fallback to os.Stat
//   - All platforms: Works with symlinks, UNC paths, network drives
func FindPath(ctx context.Context, path string) (string, error) {
	return findPathWithReadDir(ctx, path, readDirWithContext, false)
}

// findPathWithReadDir is FindPath's implementation with the directory-listing
// function injected, so a discovery pass can share memoized listings across
// many probes (see pathResolver) while one-off callers read directly.
//
// When foldMissing is set and the exact path does not exist, the component walk
// still runs and matches each component case-insensitively, so a case-sensitive
// filesystem holding roms/SNES satisfies a probe for roms/snes. Only the
// discovery pass sets it: its listings are memoized, so the walk adds no
// directory reads per probe. One-off callers keep the exact-existence check.
func findPathWithReadDir(
	ctx context.Context,
	path string,
	readDir func(ctx context.Context, path string) ([]os.DirEntry, error),
	foldMissing bool,
) (string, error) {
	folding := false
	if _, err := statWithContext(ctx, path); err != nil {
		if !foldMissing || ctx.Err() != nil || errors.Is(err, ErrFsTimeout) {
			return "", fmt.Errorf("path does not exist: %s", path)
		}
		folding = true
	}

	// Get absolute path to ensure we have a complete path
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("failed to get absolute path: %w", err)
	}

	// Extract volume (Windows: "C:", UNC: "\\server\share", Unix: "")
	volume := filepath.VolumeName(absPath)

	// Start building result from volume/root
	currentPath := volume
	if currentPath == "" {
		// Unix absolute path - start from root
		if filepath.IsAbs(absPath) {
			currentPath = string(filepath.Separator)
		}
	} else {
		// Windows: ensure volume ends with separator (C: -> C:\)
		// filepath.Join("C:", "Users") -> "C:Users" (relative, wrong!)
		// filepath.Join("C:\", "Users") -> "C:\Users" (absolute, correct!)
		if !strings.HasSuffix(currentPath, string(filepath.Separator)) {
			currentPath += string(filepath.Separator)
		}
	}

	// Get relative path (everything after volume)
	relPath := absPath[len(volume):]

	// Clean leading separators to ensure clean split
	// Handles both "\" from "C:\Users" and "/" from mixed-slash paths
	relPath = strings.TrimLeft(relPath, "/\\")

	// Split into components and normalize each
	parts := strings.Split(relPath, string(filepath.Separator))

	for _, part := range parts {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		if part == "" || part == "." {
			continue
		}

		entries, err := readDir(ctx, currentPath)
		if err != nil {
			return "", fmt.Errorf("failed to read directory %s: %w", currentPath, err)
		}

		found := false

		// On case-sensitive filesystems (Linux), prefer exact match first
		// This prevents File.txt and file.txt ambiguity. A folding walk can
		// meet a case-sensitive volume on any OS, so it always prefers exact.
		if runtime.GOOS == "linux" || folding {
			for _, entry := range entries {
				if entry.Name() == part {
					currentPath = filepath.Join(currentPath, entry.Name())
					found = true
					break
				}
			}
		}

		// Fallback to case-insensitive match (or first attempt on Windows/macOS).
		// Several case variants of one name can coexist on a case-sensitive
		// filesystem; take the byte-wise smallest so the choice does not depend
		// on listing order.
		if !found {
			match := ""
			for _, entry := range entries {
				name := entry.Name()
				if strings.EqualFold(name, part) && (!found || name < match) {
					match = name
					found = true
				}
			}
			if found {
				currentPath = filepath.Join(currentPath, match)
			}
		}

		// Handle 8.3 short names on Windows (PROGRA~1)
		// If component not found via ReadDir but path exists via Stat,
		// it might be a short name or special filesystem entry. A folding
		// walk skips this: the exact path already failed to stat, and the
		// extra stat would cost every missing probe a syscall.
		if !found && !folding {
			targetCheck := filepath.Join(currentPath, part)
			if _, err := statWithContext(ctx, targetCheck); err == nil {
				// Path exists but wasn't found in directory listing
				// Accept the component as-is (likely 8.3 short name)
				currentPath = targetCheck
				found = true
			}
		}

		if !found {
			return "", fmt.Errorf("component %s not found in %s", part, currentPath)
		}
	}

	return currentPath, nil
}

func GetSystemPaths(
	ctx context.Context,
	cfg *config.Instance,
	platform platforms.Platform,
	rootFolders []string,
	systems []systemdefs.System,
) []PathResult {
	launcherCache := &helpers.LauncherCache{}
	launcherCache.InitializeFromSlice(platform.Launchers(cfg))

	return getSystemPathsForLauncherCache(ctx, rootFolders, systems, launcherCache)
}

func getSystemPathsForLauncherCache(
	ctx context.Context,
	rootFolders []string,
	systems []systemdefs.System,
	launcherCache *helpers.LauncherCache,
) []PathResult {
	var matches []PathResult

	log.Info().
		Int("rootFolders", len(rootFolders)).
		Int("systems", len(systems)).
		Msg("starting path discovery")

	// One resolver for the whole pass: root validation and every system-folder
	// probe below share directory listings, so large parents (e.g. the SD
	// root) are read once instead of once per probe.
	resolver := newPathResolver()

	// Validate root folders ONCE before iterating systems
	// This prevents logging the same error 200+ times (once per system)
	resolvedRoots := make([]string, len(rootFolders))
	rootErrs := make([]error, len(rootFolders))
	var wg sync.WaitGroup
	sem := make(chan struct{}, rootValidationConcurrency)
	for i, folder := range rootFolders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			resolvedRoots[i], rootErrs[i] = resolver.findPath(ctx, folder)
		}()
	}
	wg.Wait()

	validRootFolders := make([]string, 0, len(rootFolders))
	for i, folder := range rootFolders {
		if err := rootErrs[i]; err != nil {
			switch {
			case errors.Is(err, ErrFsTimeout):
				log.Warn().Str("path", folder).Dur("timeout", defaultFsTimeout).
					Msg("root folder timed out (possible stale mount)")
			case ctx.Err() != nil:
				log.Info().Msg("path discovery cancelled")
				return matches
			default:
				log.Debug().Err(err).Str("path", folder).Msg("skipping root folder - not found or inaccessible")
			}
			continue
		}
		validRootFolders = append(validRootFolders, resolvedRoots[i])
	}

	log.Info().
		Int("validRoots", len(validRootFolders)).
		Int("totalRoots", len(rootFolders)).
		Msg("root folder validation complete")

	for _, system := range systems {
		select {
		case <-ctx.Done():
			log.Info().Msg("path discovery cancelled")
			return matches
		default:
		}

		// Availability describes whether media can launch right now. Indexing
		// still needs every platform launcher so users can discover media before
		// installing or configuring its runtime dependency.
		launchers := launcherCache.GetLaunchersBySystem(system.ID)

		var folders []string
		for j := range launchers {
			// Skip filesystem scanning for launchers that don't need it
			if launchers[j].SkipFilesystemScan {
				log.Trace().
					Str("launcher", launchers[j].ID).
					Str("system", system.ID).
					Msg("skipping filesystem scan for launcher")
				continue
			}
			for _, folder := range launchers[j].Folders {
				if !helpers.Contains(folders, folder) {
					folders = append(folders, folder)
				}
			}
		}

		log.Trace().
			Str("system", system.ID).
			Int("launchers", len(launchers)).
			Strs("folders", folders).
			Strs("rootFolders", validRootFolders).
			Msg("resolving system paths")

		for _, gf := range validRootFolders {
			for _, folder := range folders {
				if filepath.IsAbs(folder) {
					continue // handled separately below
				}

				systemFolder := filepath.Join(gf, folder)
				path, err := resolver.findPath(ctx, systemFolder)
				if err != nil {
					if ctx.Err() != nil {
						return matches
					}
					continue
				}

				matches = append(matches, PathResult{
					System: system,
					Path:   path,
				})
			}
		}

		for _, folder := range folders {
			if !filepath.IsAbs(folder) {
				continue
			}

			path, err := resolver.findPath(ctx, folder)
			if err != nil {
				if ctx.Err() != nil {
					return matches
				}
				continue
			}
			matches = append(matches, PathResult{
				System: system,
				Path:   path,
			})
		}
	}

	// Deduplicate by (SystemID, resolved Path) to prevent UNIQUE constraint
	// failures when multiple root folders resolve to the same directory
	seen := make(map[string]bool)
	deduplicated := make([]PathResult, 0, len(matches))
	for i := range matches {
		m := &matches[i]
		key := m.System.ID + ":" + m.Path
		if !seen[key] {
			seen[key] = true
			deduplicated = append(deduplicated, *m)
		}
	}

	log.Info().
		Int("matches", len(deduplicated)).
		Int("duplicatesRemoved", len(matches)-len(deduplicated)).
		Msg("path discovery complete")

	return deduplicated
}

func filterRunnableSystems(
	systems []systemdefs.System,
	systemPaths map[string][]string,
	systemsWithScanners map[string]bool,
	existingSystemIDs map[string]bool,
	hasAnyScanner bool,
) []systemdefs.System {
	filtered := make([]systemdefs.System, 0, len(systems))
	for _, system := range systems {
		if len(systemPaths[system.ID]) > 0 {
			filtered = append(filtered, system)
			continue
		}

		if systemsWithScanners[system.ID] {
			filtered = append(filtered, system)
			continue
		}

		if existingSystemIDs[system.ID] {
			filtered = append(filtered, system)
			continue
		}

		if hasAnyScanner {
			filtered = append(filtered, system)
		}
	}

	return filtered
}

func directoryWalkWorkers(resourceConstrained bool, pauser *syncutil.Pauser) int {
	if resourceConstrained || pauser.HasBaselineThrottle() || pauser.IsThrottled() || pauser.IsPaused() {
		return 1
	}
	return 0
}

// shouldSkipExcludedSymlink reports whether an excluded symlink must be kept
// out of the walk. A timeout means its target type is unknown, but allowing
// fastwalk to follow it would immediately repeat the blocking stat without a
// timeout. Context cancellation takes precedence so callers can stop the walk.
func shouldSkipExcludedSymlink(
	ctx context.Context,
	path string,
	stat func(context.Context, string) (os.FileInfo, error),
) (bool, error) {
	targetInfo, err := stat(ctx, path)
	if err == nil {
		return targetInfo.IsDir(), nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if errors.Is(err, ErrFsTimeout) {
		return true, nil
	}
	return false, nil
}

// entryIsSymlink reports whether a walked entry is a symlink.
//
// The dirent type is trusted wherever readdir fills it in. Where it does not —
// the FAT family, which is what MiSTer's /media/fat is — every symlink arrives
// looking like an ordinary file, which silently disables both the excluded
// directory and the alias exclusion below it. lstat is the only way to tell
// there, and it is a plain call rather than a timeout-wrapped one because it
// runs per entry against a directory that was just read; the timeout-wrapped
// calls stay on the symlink branches, which only a real link reaches. A failed
// lstat leaves the entry as the dirent described it.
//
// Directories are left alone: a directory entry is reported as one on every
// filesystem here, and a link to a directory is exactly the case the dirent
// type gets wrong, so it arrives as a non-directory and is checked.
func entryIsSymlink(
	d fs.DirEntry,
	direntTypesReliable bool,
	lstat func() (os.FileInfo, error),
) bool {
	if d.Type()&os.ModeSymlink != 0 {
		return true
	}
	if direntTypesReliable || d.IsDir() {
		return false
	}
	info, err := lstat()
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// skipEntry returns the sentinel that actually skips this entry, and nothing
// more. fastwalk only honours filepath.SkipDir for an entry it typed as a
// directory (enqueued, so the callback runs from walker.walk, which swallows
// the sentinel) or as a symlink (walker.onDirEnt has an explicit escape
// hatch). Returned for anything else, the sentinel escapes readDir and aborts
// iteration of the whole containing directory, dropping every entry after this
// one.
//
// That is not hypothetical on exFAT and FAT: the dirent carries no symlink
// bit there, so direntTypesReportSymlinks is false and entryIsSymlink finds
// links by lstat while fastwalk still sees a regular file. A MiSTer log
// carried 1450 truncated directories under _Arcade/_alternatives from exactly
// this. Returning nil is the correct skip in that case, because fastwalk never
// descends into an entry it typed as a regular file.
func skipEntry(d fs.DirEntry) error {
	if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
		return filepath.SkipDir
	}
	return nil
}

// shouldSkipSymlinkAlias reports whether a symlink must be kept out of the
// walk because it aliases media already scanned under its target path. A
// timeout while reading the link leaves its target unknown, but letting
// fastwalk continue would immediately repeat the blocking call without a
// timeout, so the link is skipped. Any other read error keeps the link in the
// walk so ordinary handling applies. Context cancellation takes precedence.
func shouldSkipSymlinkAlias(ctx context.Context, check func() (bool, error)) (bool, error) {
	skip, err := check()
	// Checked before the success return too: a link read that lands after
	// cancellation still answers, and returning it would let the walk carry on
	// as though nothing had been interrupted.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if err == nil {
		return skip, nil
	}
	if errors.Is(err, ErrFsTimeout) {
		return true, nil
	}
	return false, nil
}

// scanLinkTarget asks the matcher which media a symlink is a link to, keeping
// cancellation distinguishable the same way shouldSkipSymlinkAlias does. A
// target that cannot be read leaves the entry indexed as its own media.
func scanLinkTarget(ctx context.Context, path string, check func() (string, bool, error)) (string, error) {
	target, linked, err := check()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		log.Debug().Err(err).Str("path", path).Msg("unable to read scan symlink target")
		return "", nil
	}
	if !linked {
		return "", nil
	}
	return target, nil
}

// shouldSkipBrokenAlias asks the matcher whether a symlink is a dead alias,
// keeping cancellation distinguishable from a filesystem answer the same way
// shouldSkipSymlinkAlias does. Any other error keeps the entry: a scan must
// never drop media because a stat was unlucky.
func shouldSkipBrokenAlias(ctx context.Context, check func() (bool, error)) (bool, error) {
	skip, err := check()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if err == nil {
		return skip, nil
	}
	return false, nil
}

// symlinkTargetExists reports whether a symlink still resolves to something.
// Only a definite "not found" answers false: a timeout, a permission error or
// any other stat failure keeps the entry, so a slow or flaky mount never drops
// media that is really there.
func symlinkTargetExists(ctx context.Context, path string) (bool, error) {
	if _, err := statWithContext(ctx, path); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		return !errors.Is(err, fs.ErrNotExist), nil
	}
	return true, nil
}

// GetFiles searches for all valid games in a given path and returns a list of
// files. Uses fastwalk for parallel directory traversal with built-in symlink
// cycle detection. Deep searches .zip files when ZipsAsDirs is enabled.
func GetFiles(
	ctx context.Context,
	cfg *config.Instance,
	platform platforms.Platform,
	systemID string,
	path string,
	pauser *syncutil.Pauser,
) ([]string, error) {
	results, err := getScanResultsReporting(ctx, cfg, platform, systemID, path, pauser, nil)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(results))
	for i := range results {
		files = append(files, results[i].Path)
	}
	return files, nil
}

// getScanResultsReporting is GetFiles reporting the walk as it runs through
// onWalk, which may be called from several walk workers at once. Its results
// also carry the target of every symlink indexed as a link to other media.
func getScanResultsReporting(
	ctx context.Context,
	cfg *config.Instance,
	platform platforms.Platform,
	systemID string,
	path string,
	pauser *syncutil.Pauser,
	onWalk func(walkUpdate),
) ([]platforms.ScanResult, error) {
	results, err := getSharedRootScanResults(ctx, cfg, platform, []string{systemID}, path, pauser, onWalk)
	if err != nil {
		return nil, err
	}
	return results[systemID], nil
}

// maxSharedRootSystems is how many systems one walk can serve; each takes a
// bit of the per-directory mask.
const maxSharedRootSystems = 64

// getSharedRootScanResults walks path once on behalf of every system in
// systemIDs, returning each system's results as getScanResultsReporting would
// have for it alone. Systems that share a folder used to walk it once each.
//
// Everything a walk decides per system (launcher-excluded directories, symlink
// aliases, broken aliases, link targets, which files match) is decided per
// system here too: a directory one system excludes is still walked for the
// others, and the per-directory mask records which systems are still
// collecting beneath it. Decisions that do not depend on the system (hidden
// and metadata directories, .zaparooignore markers, AppleDouble files, the
// pauser, cancellation) are made once.
func getSharedRootScanResults(
	ctx context.Context,
	cfg *config.Instance,
	platform platforms.Platform,
	systemIDs []string,
	path string,
	pauser *syncutil.Pauser,
	onWalk func(walkUpdate),
) (map[string][]platforms.ScanResult, error) {
	return walkSharedRoot(ctx, cfg, platform, nil, systemIDs, path, pauser, onWalk)
}

// walkSharedRoot is getSharedRootScanResults with the launcher matcher an
// index run built once. A nil matcher is built for this walk alone: building
// one prepares every launcher's folders, which an index run of 168 systems
// would otherwise repeat for each folder it walks.
func walkSharedRoot(
	ctx context.Context,
	cfg *config.Instance,
	platform platforms.Platform,
	matcher *helpers.LauncherMatcher,
	systemIDs []string,
	path string,
	pauser *syncutil.Pauser,
	onWalk func(walkUpdate),
) (map[string][]platforms.ScanResult, error) {
	if len(systemIDs) == 0 {
		return map[string][]platforms.ScanResult{}, nil
	}
	if len(systemIDs) > maxSharedRootSystems {
		merged := make(map[string][]platforms.ScanResult, len(systemIDs))
		for start := 0; start < len(systemIDs); start += maxSharedRootSystems {
			chunk := systemIDs[start:min(start+maxSharedRootSystems, len(systemIDs))]
			part, err := walkSharedRoot(ctx, cfg, platform, matcher, chunk, path, pauser, onWalk)
			if err != nil {
				return nil, err
			}
			maps.Copy(merged, part)
		}
		return merged, nil
	}

	systems := make([]*systemdefs.System, len(systemIDs))
	for i, systemID := range systemIDs {
		system, err := systemdefs.GetSystem(systemID)
		if err != nil {
			return nil, fmt.Errorf("failed to get system %s: %w", systemID, err)
		}
		systems[i] = system
	}
	logSystems := strings.Join(systemIDs, ",")

	if platforms.IsSourcePath(path) {
		reader, ok := platform.(platforms.SourceRootReader)
		if !ok {
			return nil, fmt.Errorf("platform cannot read source root path %s", path)
		}
		out := make(map[string][]platforms.ScanResult, len(systems))
		for _, system := range systems {
			files, sourceErr := getSourceFiles(ctx, cfg, platform, reader, system.ID, path, pauser)
			if sourceErr != nil {
				return nil, sourceErr
			}
			results := make([]platforms.ScanResult, 0, len(files))
			for _, f := range files {
				results = append(results, platforms.ScanResult{Path: f})
			}
			out[system.ID] = results
		}
		return out, nil
	}

	var entriesScanned atomic.Int64
	var symlinksEncountered atomic.Int64
	var directoriesExcluded atomic.Int64
	var symlinkAliasesSkipped atomic.Int64
	var brokenAliasesSkipped atomic.Int64
	walkStartTime := time.Now()
	progress := newWalkProgress(logSystems, path, walkStartTime, onWalk)

	var mu syncutil.Mutex
	results := make([][]platforms.ScanResult, len(systems))
	allSystems := uint64(1)<<len(systems) - 1
	// dirMasks holds, for each directory the walk entered, the systems still
	// collecting beneath it. A single-system walk never narrows the mask, so
	// it keeps none.
	var dirMasks map[string]uint64
	if len(systems) > 1 {
		dirMasks = make(map[string]uint64)
	}
	maskFor := func(p string) uint64 {
		if dirMasks == nil || p == path {
			return allSystems
		}
		mu.Lock()
		defer mu.Unlock()
		mask, ok := dirMasks[filepath.Dir(p)]
		if !ok {
			return allSystems
		}
		return mask
	}
	setMask := func(p string, mask uint64) {
		if dirMasks == nil {
			return
		}
		mu.Lock()
		dirMasks[p] = mask
		mu.Unlock()
	}

	conf := &fastwalk.Config{
		Follow:     true,
		NumWorkers: directoryWalkWorkers(platform.Settings().ResourceConstrained, pauser),
	}

	if matcher == nil {
		matcher = helpers.NewLauncherMatcher(cfg, platform)
	}

	// Resolved once per root rather than per entry: one statfs, and the answer
	// cannot change under the walk.
	direntSymlinkTypes := direntTypesReportSymlinks(path)
	noSymlinks, localFilesystem := rootFilesystemTraits(path)
	if !direntSymlinkTypes {
		// Where the dirent cannot say, finding links costs an lstat per
		// entry. That is only worth paying when a link can exist at all and
		// some system here treats a link differently from its target.
		needSymlinks := false
		for _, system := range systems {
			if matcher.ScanNeedsSymlinks(system.ID) {
				needSymlinks = true
				break
			}
		}
		if noSymlinks || !needSymlinks {
			direntSymlinkTypes = true
		}
	}
	// The marker stat runs once per directory. On a local filesystem it is a
	// plain lstat; elsewhere it keeps the timeout against a hung network
	// mount. A marker that is itself a symlink may point anywhere, including
	// a stalled mount, so it is followed with the timeout as before.
	statMarker := statWithContext
	if localFilesystem {
		statMarker = statMarkerLocal
	}

	log.Debug().Str("system", logSystems).Str("path", path).
		Bool("direntSymlinkTypes", direntSymlinkTypes).Msg("starting directory walk")
	err := fastwalk.Walk(conf, path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// fastwalk reports a directory read failure by re-invoking this
			// callback with the error an entry callback returned (see
			// walker.walk in fastwalk.go), which is also how our own
			// pauser.Wait/ctx cancellation below reaches here. A real
			// filesystem error is logged and skipped so the walk continues;
			// our own cancellation must propagate, not be swallowed as if
			// it were a bad directory.
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			log.Warn().Err(err).Str("path", p).Msg("walk error")
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n := entriesScanned.Add(1)
		now := time.Now()
		progress.observe(now, n, p)
		isSymlink := entryIsSymlink(d, direntSymlinkTypes, func() (os.FileInfo, error) {
			return os.Lstat(p)
		})
		if isSymlink {
			symlinksEncountered.Add(1)
		}
		mask := maskFor(p)
		if d.IsDir() || isSymlink {
			// The target's type is the same for every system, so it is
			// stat'ed at most once.
			var excludedLinkChecked, excludedLinkIsDir bool
			for i, system := range systems {
				if mask&(1<<i) == 0 || !matcher.ShouldSkipScanDirectory(system.ID, p) {
					continue
				}
				shouldSkip := d.IsDir()
				if isSymlink {
					if !excludedLinkChecked {
						var skipErr error
						excludedLinkIsDir, skipErr = shouldSkipExcludedSymlink(ctx, p, statWithContext)
						if skipErr != nil {
							return skipErr
						}
						excludedLinkChecked = true
					}
					shouldSkip = excludedLinkIsDir
				}
				if shouldSkip {
					mask &^= 1 << i
					directoriesExcluded.Add(1)
					log.Info().
						Str("system", system.ID).
						Str("path", p).
						Msg("skipping launcher-excluded scan directory")
				}
			}
			if mask == 0 {
				return skipEntry(d)
			}
		}

		var linkTargets []string
		if isSymlink {
			for i, system := range systems {
				if mask&(1<<i) == 0 {
					continue
				}
				skip, skipErr := shouldSkipSymlinkAlias(ctx, func() (bool, error) {
					return matcher.ShouldSkipScanSymlink(system.ID, p, func() (string, error) {
						return readlinkWithContext(ctx, p)
					})
				})
				if skipErr != nil {
					return skipErr
				}
				if skip {
					mask &^= 1 << i
					symlinkAliasesSkipped.Add(1)
					log.Debug().
						Str("system", system.ID).
						Str("path", p).
						Msg("skipping symlink alias of scanned media")
					continue
				}

				broken, brokenErr := shouldSkipBrokenAlias(ctx, func() (bool, error) {
					return matcher.ShouldSkipBrokenScanSymlink(system.ID, p, func() (bool, error) {
						return symlinkTargetExists(ctx, p)
					})
				})
				if brokenErr != nil {
					return brokenErr
				}
				if broken {
					mask &^= 1 << i
					brokenAliasesSkipped.Add(1)
					log.Debug().
						Str("system", system.ID).
						Str("path", p).
						Msg("skipping symlink whose target no longer exists")
					continue
				}

				if !d.IsDir() {
					linkTarget, linkErr := scanLinkTarget(ctx, p, func() (string, bool, error) {
						return matcher.ScanDuplicateLinkTarget(system.ID, p, func() (string, error) {
							return readlinkWithContext(ctx, p)
						})
					})
					if linkErr != nil {
						return linkErr
					}
					if linkTarget != "" {
						if linkTargets == nil {
							linkTargets = make([]string, len(systems))
						}
						linkTargets[i] = linkTarget
					}
				}
			}
			if mask == 0 {
				return skipEntry(d)
			}
			// A followed link to a directory is walked under the link's own
			// path, so its children look their mask up here.
			setMask(p, mask)
		}

		if n%5000 == 0 {
			log.Debug().
				Str("system", logSystems).
				Str("path", p).
				Int64("entriesScanned", n).
				Dur("elapsed", time.Since(walkStartTime)).
				Msg("directory walk progress")
		}

		if progress.waitDue(now, n) {
			if waitErr := pauser.Wait(ctx); waitErr != nil {
				return fmt.Errorf("directory walk cancelled while throttled: %w", waitErr)
			}
			progress.waited(now, time.Now())
		}

		if d.IsDir() {
			dirName := filepath.Base(p)
			// Skip macOS metadata directories and hidden directories.
			// __MACOSX contains Apple resource fork files that are not
			// real archives. Dot-prefixed directories are OS metadata
			// that never contain game ROMs. The walk root is exempt so
			// that a user-configured dot-prefixed folder still works.
			if p != path && (dirName == "__MACOSX" || dirName[0] == '.') {
				return filepath.SkipDir
			}

			markerPath := filepath.Join(p, ".zaparooignore")
			if _, statErr := statMarker(ctx, markerPath); statErr == nil {
				log.Info().Str("path", p).Msg("skipping directory with .zaparooignore marker")
				return filepath.SkipDir
			}
			setMask(p, mask)
			return nil
		}

		// Skip macOS AppleDouble resource fork files before the zip
		// check — they carry valid-looking extensions (.zip etc.) but
		// are not real archives.
		baseName := filepath.Base(p)
		if len(baseName) >= 2 && baseName[0] == '.' && baseName[1] == '_' {
			return nil
		}

		if helpers.IsZip(p) && platform.Settings().ZipsAsDirs {
			log.Trace().Str("path", p).Msg("opening zip file for indexing")
			zipStarted := time.Now()
			zipFiles, unicodeNames, zipErr := helpers.ListZipWithUnicodeNames(
				ctx, p, func() error { return pauser.Wait(ctx) },
			)
			zipElapsed := time.Since(zipStarted)
			if zipErr != nil {
				if errors.Is(zipErr, context.Canceled) || errors.Is(zipErr, context.DeadlineExceeded) {
					return fmt.Errorf("ZIP listing stopped: %w", zipErr)
				}
				log.Warn().Err(zipErr).Str("path", p).Dur("elapsed", zipElapsed).Msg("error listing zip")
				return nil
			}
			if zipElapsed > slowZIPListingThreshold {
				log.Warn().
					Str("path", p).
					Int("entries", len(zipFiles)).
					Dur("elapsed", zipElapsed).
					Msg("zip listing took longer than expected")
			}

			mu.Lock()
			for i := range zipFiles {
				abs := filepath.Join(p, zipFiles[i])
				for s, system := range systems {
					if mask&(1<<s) != 0 && matcher.MatchSystemArchiveEntryForScan(system.ID, abs) {
						results[s] = append(results[s], platforms.ScanResult{
							Path:            abs,
							UnicodeFileName: unicodeNames[zipFiles[i]],
						})
					}
				}
			}
			mu.Unlock()
			return nil
		}
		for s, system := range systems {
			if mask&(1<<s) == 0 || !matcher.MatchSystemFileForScan(system.ID, p) {
				continue
			}
			result := platforms.ScanResult{Path: p}
			if linkTargets != nil {
				result.LinkTarget = linkTargets[s]
			}
			mu.Lock()
			results[s] = append(results[s], result)
			mu.Unlock()
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk directory %s: %w", path, err)
	}
	// The callback checks the context per entry, so cancellation during the
	// last one leaves the walk finishing normally. Reporting a partial file
	// list as a complete scan is worse than losing a cancelled run's work.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("directory walk cancelled: %w", ctxErr)
	}

	scanned := entriesScanned.Load()
	walkElapsed := time.Since(walkStartTime)
	if onWalk != nil {
		onWalk(walkUpdate{dir: path, entries: scanned})
	}

	out := make(map[string][]platforms.ScanResult, len(systems))
	for i, system := range systems {
		out[system.ID] = results[i]
		log.Debug().
			Str("system", system.ID).
			Str("path", path).
			Int64("entriesScanned", scanned).
			Int64("symlinksEncountered", symlinksEncountered.Load()).
			Int64("directoriesExcluded", directoriesExcluded.Load()).
			Int64("symlinkAliasesSkipped", symlinkAliasesSkipped.Load()).
			Int64("brokenAliasesSkipped", brokenAliasesSkipped.Load()).
			Int("filesFound", len(results[i])).
			Int("systemsSharingWalk", len(systems)).
			Dur("elapsed", walkElapsed).
			Msg("completed directory walk")

		if scanned > 0 && len(results[i]) == 0 {
			log.Info().
				Str("system", system.ID).
				Str("path", path).
				Int64("entriesScanned", scanned).
				Msg("directory walk found entries but no files matched any launcher")
		}
	}

	// Warn when the walk rate is slow rather than when absolute elapsed
	// time is high, unless the walk already said so while it ran.
	if walkElapsed > minSlowWalkElapsed && scanned > 0 && !progress.warnedSlow.Load() {
		rate := float64(scanned) / walkElapsed.Seconds()
		if rate < minWalkEntriesPerSec {
			log.Warn().
				Str("system", logSystems).
				Str("path", path).
				Int64("entriesScanned", scanned).
				Dur("elapsed", walkElapsed).
				Float64("entriesPerSec", rate).
				Msg("directory walk is slow - possible stale mount or degraded storage")
		}
	}

	return out, nil
}

// statMarkerLocal stats a .zaparooignore marker under a local root: lstat,
// which cannot hang there, and the cancellable stat only when the marker is
// a symlink whose target could be anywhere.
func statMarkerLocal(ctx context.Context, name string) (os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return statWithContext(ctx, name)
	}
	return info, err //nolint:wrapcheck // The caller only tests for success.
}

// handleCancellation performs cleanup when media indexing is cancelled
func handleCancellation(ctx context.Context, db database.MediaDBI, message string) (int, error) {
	log.Info().Msg(message)
	terminalErr := ctx.Err()
	if setErr := db.SetIndexingStatus(mediadb.IndexingStatusCancelled); setErr != nil {
		logMaintenanceError(setErr, "failed to set indexing status to cancelled")
		terminalErr = errors.Join(terminalErr, fmt.Errorf("failed to set indexing status to cancelled: %w", setErr))
	}
	return 0, terminalErr
}

// refreshMidScanCaches makes just-committed systems fully usable while the
// rest of the scan continues: the slug search cache serves fast search, the
// system tags cache serves tag filters, and the browse cache serves directory
// listings. Best-effort — a failure only means those systems stay on the SQL
// fallback paths until the end-of-run rebuild.
// populateTagsCache is false on runs big enough that every commit invalidates
// all systems, which drops SystemTagsCache wholesale — see
// mediadb.MidScanSystemTagsCacheSurvivesCommit. Populating it there is pure
// cost: the rows are deleted by the next system's commit.
func refreshMidScanCaches(
	ctx context.Context, db database.MediaDBI, systemIDs []string, populateTagsCache bool,
) error {
	started := time.Now()
	if err := bestEffortMaintenanceError(
		db.RefreshSlugSearchCacheForSystems(ctx, systemIDs),
		"mid-scan slug search cache refresh failed",
	); err != nil {
		return err
	}
	if populateTagsCache {
		sysDefs := make([]systemdefs.System, 0, len(systemIDs))
		for _, id := range systemIDs {
			if sys, err := systemdefs.GetSystem(id); err == nil && sys != nil {
				sysDefs = append(sysDefs, *sys)
			}
		}
		if len(sysDefs) > 0 {
			if err := bestEffortMaintenanceError(
				db.PopulateSystemTagsCacheForSystems(ctx, sysDefs),
				"mid-scan system tags cache refresh failed",
			); err != nil {
				return err
			}
		}
	}
	if err := bestEffortMaintenanceError(
		db.PopulateBrowseCacheForSystems(ctx, systemIDs),
		"mid-scan browse cache refresh failed",
	); err != nil {
		return err
	}
	log.Debug().
		Strs("systems", systemIDs).
		Bool("tagsCache", populateTagsCache).
		Dur("elapsed", time.Since(started)).
		Msg("mid-scan cache refresh complete")
	return nil
}

// handleCancellationWithRollback performs cleanup when media indexing is cancelled after transaction begins
func handleCancellationWithRollback(ctx context.Context, db database.MediaDBI, message string) (int, error) {
	log.Info().Msg(message)
	terminalErr := ctx.Err()
	if rbErr := db.RollbackTransaction(); rbErr != nil {
		// Cancellation can close the writer connection under the transaction
		// before this rollback reaches it; that is the shutdown, not a fault.
		level := database.StorageFailureLevel(rbErr)
		if errors.Is(rbErr, context.Canceled) || errors.Is(rbErr, sql.ErrConnDone) {
			level = zerolog.DebugLevel
		}
		log.WithLevel(level).Err(rbErr).Msg("failed to rollback transaction after cancellation")
		terminalErr = errors.Join(terminalErr, fmt.Errorf("failed to rollback after cancellation: %w", rbErr))
	}
	if setErr := db.SetIndexingStatus(mediadb.IndexingStatusCancelled); setErr != nil {
		logMaintenanceError(setErr, "failed to set indexing status to cancelled")
		terminalErr = errors.Join(terminalErr, fmt.Errorf("failed to set indexing status to cancelled: %w", setErr))
	}
	return 0, terminalErr
}

const (
	PhaseDiscovering     = "discovering"
	PhaseInitializing    = "initializing"
	PhaseCreatingIndexes = "creating_indexes"
	PhaseBuildingCaches  = "building_caches"
)

type IndexStatus struct {
	SystemID string
	Phase    string // PhaseDiscovering, PhaseInitializing, or empty during indexing
	// WalkPath is the folder a running folder scan is reading, empty outside
	// a scan.
	WalkPath string
	Total    int
	Step     int
	Files    int
	// WalkEntries counts the filesystem entries this system's folder scan has
	// read so far, zero outside a scan.
	WalkEntries int
	// WalkStalled is set on the one update that finds the scan stalled.
	WalkStalled bool
}

// NewNamesIndex takes a list of systems, indexes all valid game files on disk
// and writes a name index to the DB.
//
// Overwrites any existing names index but does not clean up old missing files.
//
// Takes a function which will be called with the current status of the index
// during key steps.
//
// Returns the total number of files indexed.
func newIndexLauncherCache(
	cfg *config.Instance,
	platform platforms.Platform,
) (*helpers.LauncherCache, []platforms.Launcher) {
	allLaunchers := platform.Launchers(cfg)
	allLaunchers = append(allLaunchers, launchables.Launchers(cfg, platform)...)
	// Only with a server set: an any-scanner makes every system runnable,
	// so an idle one would walk systems that have nothing to index.
	if romm.ServerURL(cfg) != "" {
		allLaunchers = append(allLaunchers, romm.NewLauncher(platform))
	}
	// Native audio is in every platform's runtime launcher set, and its
	// folders are how Audio media is found. The index only needs its folders
	// and extensions, never playback, so it is built without a player.
	if !slices.ContainsFunc(allLaunchers, func(l platforms.Launcher) bool {
		return strings.EqualFold(l.ID, platforms.NativeAudioLauncherID)
	}) {
		allLaunchers = append(allLaunchers, platforms.NativeAudioLauncher(nil, nil, nil, nil))
	}
	launcherCache := &helpers.LauncherCache{}
	launcherCache.InitializeFromSlice(allLaunchers)
	return launcherCache, allLaunchers
}

func NewNamesIndex(
	ctx context.Context,
	platform platforms.Platform,
	cfg *config.Instance,
	systems []systemdefs.System,
	fdb *database.Database,
	update func(IndexStatus),
	pauser *syncutil.Pauser,
) (indexedFiles int, err error) {
	return NewNamesIndexWithSources(ctx, platform, cfg, systems, fdb, update, pauser, nil)
}

// NewNamesIndexWithSources reports selected successful launcher contributions
// without changing the existing filesystem or custom scanner contracts.
func NewNamesIndexWithSources(
	ctx context.Context, platform platforms.Platform, cfg *config.Instance,
	systems []systemdefs.System, fdb *database.Database, update func(IndexStatus),
	pauser *syncutil.Pauser, sourceOptions *IndexSourceOptions,
) (indexedFiles int, err error) {
	db := fdb.MediaDB
	sourceCollector := newIndexSourceCollector(cfg, platform, sourceOptions)
	indexStartTime := time.Now()
	logIndexingEnvironment(db, platform)
	metrics := perfmetrics.NewRecorderForDB(db)
	runMetricsStart := metrics.Capture(ctx, true)
	phaseMetricsStart := runMetricsStart
	logPhaseMetrics := func(phase string) {
		phaseMetricsEnd := metrics.Capture(ctx, true)
		perfmetrics.AddDelta(log.Info().Str("phase", phase), &phaseMetricsStart, &phaseMetricsEnd).
			Msg("media indexing phase metrics")
		phaseMetricsStart = phaseMetricsEnd
	}

	// Activate the NormalizeTag cache for the duration of this indexing run.
	// The bracket vocabulary is small (~200–400 unique strings), so the cache
	// stabilises early and collapses the repeated regex cost across 100k+ files.
	tags.SetNormalizeTagCache(make(map[string]string))
	defer tags.SetNormalizeTagCache(nil)
	filetitle.SetNormalizeCache(make(map[string]string))
	defer filetitle.SetNormalizeCache(nil)

	// Same lifecycle for company-name normalization, which runs the slug word
	// pipeline per developer/publisher paren tag and repeats heavily.
	tags.SetCompanyNameCache(make(map[string]tags.TagValue))
	defer tags.SetCompanyNameCache(nil)

	// Temporarily increase SQLite cache to 32MB for bulk indexing and disable
	// automatic WAL checkpointing, with both settings restored on every return path.
	cleanupPragmas := configureIndexingPragmas(db)
	defer cleanupPragmas()
	logEffectiveIndexingPragmas(ctx, db)

	log.Info().
		Int("systemCount", len(systems)).
		Msg("starting media indexing")

	// Track requested systems for resume validation before platform/path filtering.
	requestedSystemIDs := systemIDsFromDefs(systems)
	allSystemIDs := systemIDsFromDefs(systemdefs.AllSystems())
	fullRun := helpers.EqualStringSlices(requestedSystemIDs, allSystemIDs)
	// Decided once: the invalidation scope depends on the run's system count,
	// which does not change while the run is in flight.
	midScanTagsCache := mediadb.MidScanSystemTagsCacheSurvivesCommit(len(requestedSystemIDs))

	// Register terminal classification before readiness reads so corruption from
	// either status query is persisted after transaction cleanup.
	defer func() {
		terminalErr := err
		if rbErr := db.RollbackTransaction(); rbErr != nil {
			terminalErr = errors.Join(terminalErr, fmt.Errorf("failed to rollback indexing transaction: %w", rbErr))
			log.Error().Err(rbErr).Msg("failed to rollback transaction after indexing")
		}
		finalizeIndexingError(db, terminalErr)
	}()

	// 1. Check for database locks or issues before starting
	log.Info().Msg("checking database readiness for indexing")
	// Quick database health check - try to read a simple value
	_, checkErr := db.GetIndexingStatus()
	if checkErr != nil {
		return 0, fmt.Errorf("database not ready for indexing (possible lock or corruption): %w", checkErr)
	}

	// Indexing batches one write transaction per system while the next
	// system's state load reads on a separate pool connection
	// (PopulatePersistentScanStateForSystem). Under WAL that read sees the
	// last committed snapshot while the writer transaction is still open;
	// under a rollback journal the writer holds an exclusive lock for the
	// whole transaction, so the separate-connection read blocks until
	// commit — which never comes, because the read is on the critical path
	// to reaching the next commit. Fail loudly here instead of hanging
	// silently mid-index.
	if walErr := checkWALJournalMode(ctx, db); walErr != nil {
		return 0, walErr
	}

	// 2. Determine resume state
	log.Info().Msg("determining indexing resume state")
	indexingStatus, getStatusErr := db.GetIndexingStatus()
	if getStatusErr != nil {
		return 0, fmt.Errorf("failed to get indexing status: %w", getStatusErr)
	}

	lastIndexedSystemID := ""
	shouldResume := false
	var storedPlanSystemIDs []string

	switch indexingStatus {
	case "":
		log.Info().Msg("starting fresh indexing (no previous indexing status)")
	case mediadb.IndexingStatusRunning, mediadb.IndexingStatusPending:
		log.Warn().Str("status", indexingStatus).
			Msg("previous indexing was interrupted, attempting to resume")
		var getSystemErr error
		lastIndexedSystemID, getSystemErr = db.GetLastIndexedSystem()
		if getSystemErr != nil {
			return 0, fmt.Errorf("failed to get last indexed system during resume: %w", getSystemErr)
		} else if lastIndexedSystemID != "" {
			// Validate that we can resume with the current configuration
			// Always check if we're indexing the same systems
			storedSystems, getStoredErr := db.GetIndexingSystems()

			switch {
			case getStoredErr != nil:
				if maintenanceErr := bestEffortMaintenanceError(
					getStoredErr, "failed to get stored indexing configuration; assuming fresh start",
				); maintenanceErr != nil {
					return 0, maintenanceErr
				}
			case !helpers.EqualStringSlices(storedSystems, requestedSystemIDs):
				log.Warn().Msg("system list changed from previous indexing, reverting to fresh index")
			default:
				log.Info().Msgf("previous indexing interrupted. attempting to resume from system: %s",
					lastIndexedSystemID)
				shouldResume = true
				if planStore, ok := db.(indexingPlanStore); ok {
					var getPlanErr error
					storedPlanSystemIDs, getPlanErr = planStore.GetIndexingPlanSystems()
					if getPlanErr != nil {
						if maintenanceErr := bestEffortMaintenanceError(
							getPlanErr, "failed to get stored indexing plan; recomputing runnable systems",
						); maintenanceErr != nil {
							return 0, maintenanceErr
						}
						storedPlanSystemIDs = nil
					} else if len(storedPlanSystemIDs) == 0 {
						log.Warn().Msg("stored indexing plan missing; recomputing runnable systems")
					}
				}
			}
		}
	case mediadb.IndexingStatusFailed:
		log.Info().Msg("previous indexing run failed, starting fresh index")
		// Explicitly clear status for a fresh start after a failure
		if setErr := bestEffortMaintenanceError(
			db.SetLastIndexedSystem(""), "failed to clear last indexed system after failed run",
		); setErr != nil {
			return 0, setErr
		}
		if setErr := bestEffortMaintenanceError(
			db.SetIndexingStatus(""), "failed to clear indexing status after failed run",
		); setErr != nil {
			return 0, setErr
		}
	case mediadb.IndexingStatusCorrupt:
		return 0, errors.New(mediaDatabaseCorruptMessage)
	}

	// Build launcher metadata once so runnable-system filtering and scanner
	// execution both use the same launcher set even when the global cache is stale.
	launcherCache, allLaunchers := newIndexLauncherCache(cfg, platform)

	// Get the ordered list of systems for this run (deterministic by ID)
	update(IndexStatus{Phase: PhaseDiscovering})
	systemPaths := make(map[string][]string)
	discovered := getSystemPathsForLauncherCache(ctx, platform.RootDirs(cfg), systems, launcherCache)
	for i := range discovered {
		v := &discovered[i]
		systemPaths[v.System.ID] = append(systemPaths[v.System.ID], v.Path)
	}
	// Seeded only when one or more source roots fail to read below: the
	// systems a source root could have held media for, so the per-system loop
	// starts them already incomplete instead of treating a root's failure to
	// answer as "this system has no source media".
	sourceScanIncomplete := make(map[string]bool)
	if reader, ok := platform.(platforms.SourceRootReader); ok {
		// A host that cannot list its roots at all fails the run: the host
		// itself is unreachable, not just one root of it. A root that is
		// listed but fails to read does not; see source_roots.go.
		roots, rootsErr := reader.SourceRoots(ctx)
		if rootsErr != nil {
			return 0, fmt.Errorf("list source roots: %w", rootsErr)
		}
		sourcePaths, failedRoots, sourceErr := getSourceSystemPaths(ctx, reader, roots, systems, launcherCache)
		if sourceErr != nil {
			return 0, fmt.Errorf("discover source root systems: %w", sourceErr)
		}
		for i := range sourcePaths {
			v := &sourcePaths[i]
			systemPaths[v.System.ID] = append(systemPaths[v.System.ID], v.Path)
		}
		if len(failedRoots) > 0 {
			log.Warn().Int("failedRoots", len(failedRoots)).
				Msg("one or more source roots failed to read; affected systems marked incomplete")
			sourceScanIncomplete = sourceRootSystems(systems, launcherCache)
		}
	}
	logPhaseMetrics("path_discovery")
	update(IndexStatus{Phase: PhaseInitializing})

	systemsWithScanners := make(map[string]bool, len(allLaunchers))
	// Build any-scanner list once so runnable-system filtering can preserve
	// platforms that intentionally discover media via scanner-only sources.
	var anyScanners []*platforms.Launcher
	for i := range allLaunchers {
		if allLaunchers[i].SystemID != "" && allLaunchers[i].Scanner != nil {
			systemsWithScanners[allLaunchers[i].SystemID] = true
		}
		if allLaunchers[i].SystemID == "" && allLaunchers[i].Scanner != nil {
			anyScanners = append(anyScanners, &allLaunchers[i])
		}
	}
	// Virtual media is evaluated once per run: deciding what is available can
	// list core folders, and doing that again for every system cost about 8%
	// of an unchanged update's CPU on the MiSTer test device.
	launchableMedia := make(map[string][]launchables.VirtualMedia)
	for _, item := range launchables.Media(cfg, platform) {
		systemsWithScanners[item.SystemID] = true
		launchableMedia[item.SystemID] = append(launchableMedia[item.SystemID], item)
	}

	existingSystems, getExistingSystemsErr := db.GetAllSystems()
	if getExistingSystemsErr != nil {
		return 0, fmt.Errorf("failed to load existing systems for runnable-system filtering: %w", getExistingSystemsErr)
	}
	existingSystemIDs := make(map[string]bool, len(existingSystems))
	for _, system := range existingSystems {
		existingSystemIDs[system.SystemID] = true
	}

	systems = filterRunnableSystems(systems, systemPaths, systemsWithScanners, existingSystemIDs, len(anyScanners) > 0)
	if shouldResume && len(storedPlanSystemIDs) > 0 {
		planSystems, missingPlanSystems := systemDefsFromIDs(storedPlanSystemIDs)
		if len(missingPlanSystems) > 0 {
			log.Warn().Strs("systems", missingPlanSystems).
				Msg("stored indexing plan references unknown systems; reverting to fresh index")
			shouldResume = false
		} else {
			// Resume the exact runnable plan that was persisted when indexing started.
			// Recomputing it after a reboot can silently shrink the plan if media paths
			// or cached system rows are temporarily unavailable, which could otherwise
			// let a partial index reach the completion block and clear resume metadata.
			systems = planSystems
		}
	}
	currentSystemIDs := systemIDsFromDefs(systems)

	// Check for cancellation or pause
	select {
	case <-ctx.Done():
		return handleCancellation(ctx, db, "Media indexing cancelled during initialization")
	default:
	}
	if waitErr := pauser.Wait(ctx); waitErr != nil {
		return handleCancellation(ctx, db, "Media indexing cancelled while paused during initialization")
	}

	// Validate resume point against current system list
	if shouldResume && lastIndexedSystemID != "" {
		foundLastIndexed := false
		// Check against the provided systems list, not just sysPathIDs (which depends on paths)
		for _, system := range systems {
			if system.ID == lastIndexedSystemID {
				foundLastIndexed = true
				break
			}
		}
		if !foundLastIndexed {
			log.Warn().Msgf("last indexed system '%s' not found in current system list, reverting to full re-index",
				lastIndexedSystemID)
			shouldResume = false // Cannot resume reliably, force full re-index
			// Clear state for a fresh start
			if setErr := bestEffortMaintenanceError(
				db.SetLastIndexedSystem(""), "failed to clear last indexed system after unresumable state",
			); setErr != nil {
				return 0, setErr
			}
			if setErr := bestEffortMaintenanceError(
				db.SetIndexingStatus(""), "failed to clear indexing status after unresumable state",
			); setErr != nil {
				return 0, setErr
			}
		}
	}

	// 3. Record the requested system set and exact runnable plan for resume validation.
	if setErr := db.SetIndexingSystems(requestedSystemIDs); setErr != nil {
		return 0, fmt.Errorf("failed to set indexing systems: %w", setErr)
	}
	if planStore, ok := db.(indexingPlanStore); ok {
		if setErr := planStore.SetIndexingPlanSystems(currentSystemIDs); setErr != nil {
			return 0, fmt.Errorf("failed to set indexing plan systems: %w", setErr)
		}
	}
	log.Info().Msgf("starting indexing for requested systems: %v (runnable: %v)", requestedSystemIDs, currentSystemIDs)

	// Clear the resume marker before the status says a run is under way, so a
	// crash in between cannot make the next boot resume from the previous run's
	// last system.
	if !shouldResume {
		if setErr := bestEffortMaintenanceError(
			db.SetLastIndexedSystem(""), "failed to clear last indexed system",
		); setErr != nil {
			return 0, setErr
		}
	}

	// Leave out the systems auto-resume found repeatedly stopping the run.
	// The list survives until a run completes or the user starts indexing,
	// because a system stuck before the first commit restarts the run fresh
	// rather than resuming it.
	skippedSystems := make(map[string]bool)
	skippedIDs, skipErr := db.GetIndexingSkippedSystems()
	if skipErr != nil {
		log.Warn().Err(skipErr).Msg("failed to read systems skipped by indexing resume")
	}
	for _, id := range skippedIDs {
		skippedSystems[id] = true
	}

	// Mark the run before it commits anything. MediaDB picks its cache
	// invalidation scope on every commit by reading this status: a commit made
	// while it still reads "completed" is an ordinary write, so it drops the
	// whole in-memory slug search cache and the tag list, while a commit made
	// during a run keeps both and lets the scanner invalidate per system as it
	// goes.
	//
	// SeedCanonicalTags commits, so with the status written after it the first
	// commit of every run threw both caches away. On the #1279 device that left
	// media.search on the grouped SQL LIKE path and made media.tags re-aggregate
	// 731,332 rows per call, and both hit the 30s API timeout.
	if setErr := bestEffortMaintenanceError(
		db.SetIndexingStatus(mediadb.IndexingStatusRunning),
		"failed to set indexing status to running",
	); setErr != nil {
		return 0, setErr
	}

	// Ensure the canonical tag vocabulary exists before any system reconciles
	// against it. Set-based: no existing rows are read into memory.
	if err = SeedCanonicalTags(ctx, db); err != nil {
		if errors.Is(err, context.Canceled) {
			return handleCancellation(ctx, db, "Media indexing cancelled during canonical tag seeding")
		}
		if isSQLiteDatabaseCorrupt(err) {
			return 0, fmt.Errorf("%s during canonical tag seeding: %w", mediaDatabaseCorruptMessage, err)
		}
		return 0, fmt.Errorf("failed to seed canonical tags: %w", err)
	}

	logPhaseMetrics("seed_canonical_tags")

	// Build sorted system list as the single loop driver. This covers all three
	// previous sources: sysPathIDs (systems with paths), launcher-specific
	// systems that may have no paths (was loop 2), and all systems for
	// any-scanners (was loop 3).
	sortedSystems := make([]systemdefs.System, len(systems))
	copy(sortedSystems, systems)
	sort.Slice(sortedSystems, func(i, j int) bool {
		return sortedSystems[i].ID < sortedSystems[j].ID
	})

	status := IndexStatus{
		Total: len(sortedSystems) + 1, // +1 for final "Writing database" step
		Step:  0,
	}

	// Track which launchers have already been scanned to prevent double-execution
	scannedLaunchers := make(map[string]bool)
	// This map tracks systems that have been fully processed and committed
	completedSystems := make(map[string]bool)

	// Populate completedSystems if resuming — use sortedSystems for consistent ordering
	if shouldResume {
		for _, sys := range sortedSystems {
			if sys.ID == lastIndexedSystemID {
				// DO NOT mark the last indexed system as completed - we need to resume from it
				// Only mark systems BEFORE the last indexed system as completed
				break
			}
			completedSystems[sys.ID] = true
		}
	}

	// Batch tracking variables for adaptive transaction management. One
	// A transaction is committed at each system boundary. Earlier builds batched
	// multiple small systems into one transaction, but crash logs repeatedly ended
	// at the next system's status update while that cross-system transaction was
	// still open. Keep the mid-system file-limit commit for memory safety, then
	// finalize each system before moving on.
	filesInBatch := 0
	rowsInBatch := int64(0)
	batchStarted := false
	pendingSystems := make([]string, 0)

	// Sub-phase wall-time accumulators across the systems loop, logged once after
	// it so the monolithic "systems" phase can be attributed to its parts:
	// file collection (filesystem scan + scanners), staging row inserts,
	// per-system reconcile (set-based merge + missing flags + disambiguation),
	// and transaction commits (the fsync + checkpoint cost).
	var (
		collectDur   time.Duration
		insertDur    time.Duration
		reconcileDur time.Duration
		commitDur    time.Duration
		// Everything below was previously untimed. Round 7 measured
		// elapsed - (collect+insert+reconcile+commit) at 11.87 min (18.3% of the
		// run) with no log line accounting for any of it, so the largest single
		// item in a reindex could not be worked on. See #1279.
		//
		// throttleDur is deliberately separate from the work phases: on a
		// resource-constrained platform the scanner sleeps between work windows
		// by design, and that time must never be mistaken for work being slow.
		throttleDur     time.Duration
		analyzeDur      time.Duration
		cacheRefreshDur time.Duration
	)

	// timedWait accounts for time spent blocked in the pauser — throttle sleeps
	// on constrained platforms, or an unbounded pause while a game is running.
	timedWait := func(wait func() error) error {
		start := time.Now()
		err := wait()
		throttleDur += time.Since(start)
		return err
	}

	// An unchanged system is still walked; only its staging and reconciliation
	// are skipped, when the walk matches its stored scan marker. A stored
	// fingerprint that skipped the walk too was not adopted: on a 229k item
	// MiSTer library, hashing cost more than the skip saved (see #1317).
	//
	// Unified loop: each system is processed exactly once regardless of source.
	// Filesystem scan, per-system launcher scanners, and any-scanners are all
	// collected before the AddMediaPath phase. Populate* and FlushScanStateMaps
	// are called for every system, fixing the stale-state gaps that existed in
	// the previous loop 2 and loop 3.
	// Set once any system's reconcile writes a library row. A run that never
	// does leaves the library exactly as the caches were built from it.
	runChanged := false
	// batchChanged is the same question for the systems waiting on the next
	// commit: a batch that changed nothing leaves nothing to refresh.
	batchChanged := false
	// Folders listed by more than one system are walked once, by the first
	// of them to run, on behalf of every system still to come that lists it.
	// Their results wait here, packed, until each of those systems reaches its
	// walk. What waits is capped at sharedWalkHoldBudget: a system whose
	// results would not fit walks the folder again itself, as it did before
	// walks were shared. A failed or cancelled shared walk stores nothing.
	pathSystems := make(map[string][]string)
	for _, sys := range sortedSystems {
		for _, systemPath := range systemPaths[sys.ID] {
			pathSystems[systemPath] = append(pathSystems[systemPath], sys.ID)
		}
	}
	visitedSystems := make(map[string]bool, len(sortedSystems))
	sharedWalks := newSharedWalkHolds()
	pendingSharer := func(other string) bool {
		return !visitedSystems[other] && !completedSystems[other] && !skippedSystems[other]
	}
	// One matcher serves every walk of the run, as the run's launcher cache does.
	var walkMatcher *helpers.LauncherMatcher
	walkSystemPath := func(systemID, systemPath string, onWalk func(walkUpdate)) ([]platforms.ScanResult, error) {
		if waiting, ok := sharedWalks.take(systemPath, systemID); ok {
			return waiting, nil
		}
		others := sharedWalks.sharers(systemPath, systemID, pathSystems[systemPath], pendingSharer)
		walkFor := append([]string{systemID}, others...)
		if walkMatcher == nil {
			walkMatcher = helpers.NewLauncherMatcher(cfg, platform)
		}
		byID, walkErr := walkSharedRoot(ctx, cfg, platform, walkMatcher, walkFor, systemPath, pauser, onWalk)
		if walkErr != nil {
			return nil, walkErr
		}
		for _, other := range others {
			// A system left out by the budget walks the folder itself.
			sharedWalks.hold(systemPath, other, byID[other])
			delete(byID, other)
		}
		return byID[systemID], nil
	}
	for _, sys := range sortedSystems {
		visitedSystems[sys.ID] = true
		// Starts the iteration, not the collect phase: the pauser wait, status
		// update, slug cache drop and scan-stage clear below all cost real time
		// and used to fall outside the measured window entirely, so a system
		// could report an elapsed far smaller than the wall time it consumed.
		systemStartTime := time.Now()

		// Check for cancellation or pause
		select {
		case <-ctx.Done():
			return handleCancellationWithRollback(ctx, db, "Media indexing cancelled")
		default:
		}
		if waitErr := timedWait(func() error { return pauser.Wait(ctx) }); waitErr != nil {
			return handleCancellationWithRollback(ctx, db, "Media indexing cancelled while paused")
		}
		// Setup is measured from after the wait above, not from systemStartTime:
		// that wait is already counted in throttle, and measuring setup from the
		// top of the loop would count it in both, inflating the named phases and
		// shrinking unattributed by the same amount. elapsed still spans the whole
		// iteration — throttle owns the wait, setup owns what follows it.
		systemSetupStart := time.Now()

		systemMetricsStart := metrics.Capture(ctx, false)
		// Snapshot the run-level sub-phase accumulators so this system's own
		// share can be reported when it finishes. Without per-system figures a
		// system that runs long can only be attributed to "the systems phase";
		// the whole-run breakdown logged after the loop cannot say whether the
		// time went to walking, staging, reconciling or committing. See #1279.
		systemCollectStart := collectDur
		systemInsertStart := insertDur
		systemReconcileStart := reconcileDur
		systemCommitStart := commitDur
		systemThrottleStart := throttleDur
		systemAnalyzeStart := analyzeDur
		systemCacheRefreshStart := cacheRefreshDur
		systemID := sys.ID
		status.SystemID = systemID
		status.Step++
		update(status)

		// Resolve media type once per system to avoid repeated map lookups
		mediaType := slugs.MediaTypeGame
		if system, sysErr := systemdefs.GetSystem(systemID); sysErr == nil && system != nil {
			mediaType = system.GetMediaType()
		}

		if completedSystems[systemID] {
			log.Debug().Msgf("skipping already indexed system: %s", systemID)
			continue
		}
		if skippedSystems[systemID] {
			// Its media stays as the last completed index left it.
			log.Warn().Str("system", systemID).
				Msg("skipping system that repeatedly stopped indexing from progressing")
			completedSystems[systemID] = true
			continue
		}
		if setErr := db.SetIndexingCurrentSystem(systemID); setErr != nil {
			log.Warn().Err(setErr).Str("system", systemID).Msg("failed to record indexing current system")
		}

		// The slug search cache deliberately keeps this system's previous
		// entries while it is rescanned; refreshMidScanCaches replaces them
		// once the system commits. Nothing is served wrongly in the meantime:
		// the cache only nominates candidate title IDs, and the rows come from
		// a live query, so entries whose rows have gone simply return nothing.
		// Only files added since the last run are missing, and only until this
		// system finishes.
		//
		// Evicting up front instead cost far more than it protected. A search
		// naming an evicted system cannot be answered from memory, so a
		// library-wide search — which names every system — fell back to the
		// grouped SQL LIKE path for whichever systems were in flight. Measured
		// on the #1279 device mid-index, the same query took 242 ms across 28
		// covered systems and 27,205 ms across all of them; the difference was
		// entirely the fallback for the four in flight.

		// Drop any staged rows a crashed run left behind (a mid-system commit
		// makes staged rows durable); this system re-stages from scratch.
		if clearErr := db.ClearScanStage(); clearErr != nil {
			if isSQLiteDatabaseCorrupt(clearErr) {
				return 0, fmt.Errorf("%s while clearing scan stage for %s: %w",
					mediaDatabaseCorruptMessage, systemID, clearErr)
			}
			return 0, fmt.Errorf("failed to clear scan staging tables for %s: %w", systemID, clearErr)
		}

		files := make([]platforms.ScanResult, 0)
		collectStart := time.Now()
		// Per-system setup: the pauser wait, status update, slug cache drop and
		// scan-stage clear that ran before collection could start.
		systemSetupDur := collectStart.Sub(systemSetupStart)
		// Sources that failed for this system. The staged set then lacks what
		// they would have reported, so the reconcile must not treat absence of
		// their media as evidence it is gone. Media from sources that
		// succeeded is still judged. The filesystem starts failed when a
		// source root this system could use failed to read above.
		var failedProducers []string
		producers := make(scanProducers)
		filesystemIncomplete := sourceScanIncomplete[systemID]
		var successfulSources map[string]bool
		if sourceCollector != nil {
			successfulSources = make(map[string]bool)
		}

		log.Info().
			Str("system", systemID).
			Int("step", status.Step).
			Int("total", status.Total).
			Int("paths", len(systemPaths[systemID])).
			Msg("indexing system")

		// 1. Filesystem scan (no-op if this system has no configured paths).
		// Walk workers report concurrently; walkMu keeps status updates in
		// order and walkBase carries the count across this system's paths.
		var walkMu syncutil.Mutex
		walkBase := 0
		onWalk := func(u walkUpdate) {
			walkMu.Lock()
			defer walkMu.Unlock()
			status.WalkEntries = walkBase + int(u.entries)
			status.WalkPath = u.dir
			status.WalkStalled = u.stalled
			update(status)
			status.WalkStalled = false
		}
		for _, systemPath := range systemPaths[systemID] {
			pathFiles, pathErr := walkSystemPath(systemID, systemPath, onWalk)
			walkMu.Lock()
			walkBase = status.WalkEntries
			walkMu.Unlock()
			if pathErr != nil {
				if errors.Is(pathErr, context.Canceled) {
					return handleCancellationWithRollback(ctx, db, "Media indexing cancelled during file scanning")
				}
				log.Error().Err(pathErr).Msgf("error getting files for system: %s", systemID)
				filesystemIncomplete = true
				continue
			}
			files = append(files, pathFiles...)
		}
		producers.add(files, scanProducerFilesystem)
		if filesystemIncomplete {
			failedProducers = append(failedProducers, scanProducerFilesystem)
		}
		if status.WalkEntries > 0 {
			status.WalkEntries = 0
			status.WalkPath = ""
			update(status)
		}

		// 2. Per-system launcher scanners.
		//
		// SkipFilesystemScan launchers (e.g. RetroBat, Kodi) generate results
		// independently — they don't filter/enrich the shared file list, so they
		// receive empty input and their results are *appended* to files.
		//
		// Non-skip launchers (e.g. Batocera gamelist.xml enrichment) act as a
		// pipeline: they receive the current files and their output *replaces*
		// files, allowing them to filter, reorder, or add metadata.
		//
		// GetLaunchersBySystem returns nil for systems with no registered
		// launchers, making this loop a no-op for those systems. This also
		// replaces the previous loop 2 (launchers with a specific SystemID but
		// no filesystem paths) since all systems are now visited.
		sysLaunchers := launcherCache.GetLaunchersBySystem(systemID)
		for i := range sysLaunchers {
			l := &sysLaunchers[i]
			if l.Scanner == nil {
				continue
			}
			log.Debug().Msgf("running %s scanner for system: %s", l.ID, systemID)
			var scanErr error
			produced := 0
			if l.SkipFilesystemScan {
				// Isolated: scanner gets empty input, results accumulated
				var independent []platforms.ScanResult
				independent, scanErr = l.Scanner(ctx, cfg, systemID, nil)
				if scanErr == nil {
					produced = len(independent)
					files = append(files, independent...)
					producers.add(independent, l.ID)
				}
			} else {
				// Pipeline: scanner filters/enriches existing files. Replace the
				// collected list only on success — a failing scanner must not
				// clobber it, or every file already collected would go missing.
				var piped []platforms.ScanResult
				piped, scanErr = l.Scanner(ctx, cfg, systemID, files)
				if scanErr == nil {
					produced = len(piped)
					files = piped
					producers = producers.piped(piped, l.ID)
				}
			}
			if scanErr != nil {
				failedProducers = append(failedProducers, l.ID)
				if errors.Is(scanErr, context.Canceled) {
					return handleCancellationWithRollback(ctx, db, "Media indexing cancelled during custom scanner")
				}
				if scannerSourceUnavailable(scanErr) {
					// The scanner's backing service (e.g. Kodi) is not running or
					// not reachable. Expected on devices without it; keep out of
					// Sentry.
					log.Warn().Err(scanErr).Msgf("skipping %s scanner: service unavailable", l.ID)
					continue
				}
				// Only the platform's exact unavailable result is expected. A joined
				// failure must remain reportable; the producer is already failed.
				if scanErr == platforms.ErrScannerUnavailable { //nolint:errorlint // Do not hide joined I/O failures.
					log.Warn().Err(scanErr).Msgf("skipping %s scanner: optional installation unavailable", l.ID)
					continue
				}
				log.Error().Err(scanErr).Msgf("error running %s scanner for system: %s", l.ID, systemID)
				continue
			}
			scannedLaunchers[l.ID] = true
			if sourceCollector != nil && produced > 0 {
				successfulSources[l.ID] = true
			}
		}

		// 3. Any-scanners — no SystemID, run for every system. Like the
		//    pipeline scanners above they receive the files collected so far
		//    and return them with their own results added, so a source can
		//    leave out media the device already has. Their output replaces
		//    files only on success.
		for i := range anyScanners {
			log.Debug().Msgf("running %s 'any' scanner for system: %s", anyScanners[i].ID, systemID)
			before := len(files)
			results, scanErr := anyScanners[i].Scanner(ctx, cfg, systemID, slices.Clip(files))
			if scanErr != nil {
				failedProducers = append(failedProducers, anyScanners[i].ID)
				if errors.Is(scanErr, context.Canceled) {
					return handleCancellationWithRollback(ctx, db, "Media indexing cancelled during 'any' scanner")
				}
				if scannerSourceUnavailable(scanErr) {
					log.Warn().Err(scanErr).Msgf("skipping %s 'any' scanner: service unavailable",
						anyScanners[i].ID)
					continue
				}
				// An any-scanner runs for every system, so an absent optional
				// source would otherwise be reported once per system.
				if scanErr == platforms.ErrScannerUnavailable { //nolint:errorlint // Do not hide joined I/O failures.
					log.Debug().Msgf("skipping %s 'any' scanner for system %s: optional installation unavailable",
						anyScanners[i].ID, systemID)
					continue
				}
				log.Error().Err(scanErr).Msgf("error running %s 'any' scanner for system: %s",
					anyScanners[i].ID, systemID)
				continue
			}
			files = results
			producers = producers.piped(results, anyScanners[i].ID)
			if sourceCollector != nil && len(results) > before {
				successfulSources[anyScanners[i].ID] = true
			}
		}

		// 4. Platform-defined virtual media. These are indexed as normal MediaDB
		// rows with zaparoo:// paths, so search, browse, paging, and missing-state
		// handling stay in one place.
		launchableStart := len(files)
		for _, item := range launchableMedia[systemID] {
			files = append(files, platforms.ScanResult{
				Path:  item.ZapScript(),
				Name:  item.Name,
				NoExt: true,
			})
		}
		producers.add(files[launchableStart:], scanProducerLaunchables)

		files = coalesceScanResults(systemID, files)
		if sourceCollector != nil {
			sourceLaunchers := make([]*platforms.Launcher, 0, len(sysLaunchers)+len(anyScanners))
			for i := range sysLaunchers {
				sourceLaunchers = append(sourceLaunchers, &sysLaunchers[i])
			}
			sourceLaunchers = append(sourceLaunchers, anyScanners...)
			sourceCollector.record(systemID, files, sourceLaunchers, successfulSources, filesystemIncomplete)
		}

		if len(files) == 0 {
			log.Debug().Msgf("no files found for system: %s", systemID)
		} else {
			status.Files += len(files)
			log.Debug().Msgf("scanned %d files for system: %s", len(files), systemID)
		}

		// A system whose walk matches the record its last reconcile stored
		// is left as it is: staging and reconciling it would write nothing.
		// An incomplete walk proves nothing either way, so it never matches
		// and is never recorded.
		walkMarker, markerUsable := "", false
		storedMarker := ""
		if len(failedProducers) == 0 {
			walkMarker, markerUsable = scanWalkMarker(cfg, files)
		}
		if stored, markerErr := db.ScanMarker(ctx, systemID); markerErr != nil {
			log.Debug().Err(markerErr).Str("system", systemID).Msg("scan marker unreadable, reconciling system")
			markerUsable = false
		} else {
			storedMarker = stored
		}
		// Disc images that were read and carry no game ID are part of what
		// the stored marker stands for, so they are loaded before deciding.
		var discMisses *gameIDMisses
		if _, hasGameIDs := gameid.ConsoleForSystem(systemID); hasGameIDs {
			listing := ""
			if markerUsable {
				listing = walkMarker
			}
			discMisses = loadGameIDMisses(ctx, db, systemID, listing)
		}
		if markerUsable && storedMarker != "" && storedMarker == walkMarker+discMisses.currentMarkerSuffix() {
			collectDur += time.Since(collectStart)
			completedSystems[systemID] = true
			log.Info().
				Str("system", systemID).
				Int("files", len(files)).
				Dur("elapsed", time.Since(systemSetupStart)).
				Msg("system unchanged since its last index, skipped")
			continue
		}
		gameIDUnresolved := 0
		gameIDIndexed := NewGameIDIndexedPaths(db, systemID)

		// Group files by directory and determine stripping policy per directory
		filesByDir := make(map[string][]platforms.ScanResult)
		for _, file := range files {
			dir := filepath.Dir(file.Path)
			filesByDir[dir] = append(filesByDir[dir], file)
		}
		if len(files) >= 1000 {
			log.Debug().
				Str("system", systemID).
				Int("files", len(files)).
				Int("directories", len(filesByDir)).
				Msg("grouped scanned files by directory")
		}

		prefixPolicyByDir := make(map[string]browseprefix.Policy)
		for dir, dirFiles := range filesByDir {
			// Use 50% threshold and require at least 5 files to apply heuristic
			prefixPolicyByDir[dir] = detectBrowsePrefixPolicy(
				dirFiles, browseprefix.DefaultThreshold, browseprefix.DefaultMinFiles,
			)
		}
		if len(files) >= 1000 {
			log.Debug().
				Str("system", systemID).
				Int("directories", len(prefixPolicyByDir)).
				Msg("calculated directory prefix policies")
		}

		// Staged rows are keyed by path, so they are staged in path order.
		// Walk order is folder by folder, but the members of an archive come
		// in whatever order the archive lists them, and inserting those at
		// random spots of a staging table larger than its page cache wrote
		// each page to disk many times over: 25 times the write calls for
		// 20,000 unordered archive members in a disk-backed test, and 17 KiB
		// written per file for the archive-packed C64 folder on the MiSTer
		// test device against 7 KiB elsewhere. Reconcile reads the stage in
		// path order whatever order it was written in.
		slices.SortFunc(files, func(a, b platforms.ScanResult) int { return strings.Compare(a.Path, b.Path) })

		collectDur += time.Since(collectStart)

		for fileIdx, file := range files {
			// Check for cancellation or pause between file processing
			select {
			case <-ctx.Done():
				return handleCancellationWithRollback(ctx, db, "Media indexing cancelled during file processing")
			default:
			}
			if waitErr := timedWait(func() error { return pauser.Wait(ctx) }); waitErr != nil {
				return handleCancellationWithRollback(ctx, db,
					"Media indexing cancelled while paused during file processing")
			}

			// Start transaction if needed (at start of system OR after mid-system commit)
			if !batchStarted {
				if len(files) >= 1000 {
					log.Debug().
						Str("system", systemID).
						Int("processed", fileIdx).
						Int("remaining", len(files)-fileIdx).
						Msg("beginning media indexing transaction")
				}
				if beginErr := db.BeginTransaction(true); beginErr != nil {
					return 0, fmt.Errorf("failed to begin new transaction: %w", beginErr)
				}
				batchStarted = true
			}

			// Look up stripping policy for this file's directory
			dir := filepath.Dir(file.Path)
			prefixPolicy := prefixPolicyByDir[dir]

			insertStart := time.Now()
			addErr := StageMediaPath(&StageMediaPathParams{
				Config:          cfg,
				DB:              db,
				Path:            file.Path,
				SystemID:        systemID,
				MediaType:       mediaType,
				ProvidedName:    file.Name,
				UnicodeFileName: file.UnicodeFileName,
				PrefixPolicy:    prefixPolicy,
				Source:          file.Source,
				LinkTarget:      file.LinkTarget,
				NoExt:           file.NoExt,
				Producers:       producers.of(file.Path),

				GameIDUnresolved: &gameIDUnresolved,
				GameIDMisses:     discMisses,
				GameIDIndexed:    gameIDIndexed,
			})
			insertDur += time.Since(insertStart)
			if addErr != nil {
				if isSQLiteDatabaseCorrupt(addErr) {
					return 0, fmt.Errorf("%s while staging media for %s: %w",
						mediaDatabaseCorruptMessage, systemID, addErr)
				}
				return 0, fmt.Errorf("unrecoverable error staging media path %q: %w", file.Path, addErr)
			}
			filesInBatch++
			if len(files) >= 1000 && (fileIdx+1)%1000 == 0 {
				log.Debug().
					Str("system", systemID).
					Int("processed", fileIdx+1).
					Int("total", len(files)).
					Msg("processed media paths")
			}

			// Commit if we hit file limit (memory safety - even mid-system). The
			// current system is only partially processed here, so it is NOT marked
			// complete; on resume the cursor points at it and it is re-indexed from
			// scratch (idempotent). Systems fully processed earlier in this batch are
			// now durable and marked complete.
			if filesInBatch >= batchCommitLimit(pauser) {
				log.Debug().
					Str("system", systemID).
					Int("files", filesInBatch).
					Int("batchedSystems", len(pendingSystems)).
					Msg("committing media indexing batch (file limit)")
				commitStart := time.Now()
				if commitErr := db.CommitTransaction(); commitErr != nil {
					return 0, fmt.Errorf("failed to commit batch transaction (file limit): %w", commitErr)
				}
				commitElapsed := time.Since(commitStart)
				commitDur += commitElapsed
				log.Debug().
					Str("system", systemID).
					Int("files", filesInBatch).
					Dur("commitTime", commitElapsed).
					Msg("committed batch (file limit)")
				if commitElapsed > 5*time.Second {
					log.Warn().
						Int("files", filesInBatch).
						Dur("commitTime", commitElapsed).
						Msg("database commit took longer than expected")
				}
				// Resume cursor points at the in-progress system so it is redone;
				// systems sorted before it (including the batched, fully-processed
				// ones) are treated as complete on resume.
				if setErr := bestEffortMaintenanceError(
					db.SetLastIndexedSystem(systemID),
					fmt.Sprintf("failed to set last indexed system to %s after file limit commit", systemID),
				); setErr != nil {
					return 0, setErr
				}
				for _, s := range pendingSystems {
					completedSystems[s] = true
				}
				pendingSystems = pendingSystems[:0]
				// Staged rows for this system are now durable; the reconcile at
				// system end still sees them (staging is a real table, not
				// transaction-local state), so a mid-system commit is safe.
				filesInBatch = 0
				rowsInBatch = 0
				batchStarted = false

				// Give a throttled/paused foreground consumer a window right
				// after the commit's fsync burst, before starting the next batch.
				if waitErr := timedWait(func() error { return pauser.Wait(ctx) }); waitErr != nil {
					return handleCancellationWithRollback(ctx, db, "Media indexing cancelled after file-limit commit")
				}
			}
		}

		// Reconcile this system's staged rows into the media tables inside the
		// currently open transaction, which is shared across batched systems.
		// The set-based merge computes new/changed/missing rows, tag links, and
		// the touched-title disambiguation recompute entirely in SQL; the commit
		// itself is deferred to a batch boundary below so the fsync + checkpoint
		// cost is amortised.
		reconcileStart := time.Now()
		// A mid-system file-limit commit may have closed the transaction on the
		// final file; reopen one so the reconcile writes have a home.
		if !batchStarted {
			if beginErr := db.BeginTransaction(true); beginErr != nil {
				return 0, fmt.Errorf("failed to begin transaction to reconcile system %s: %w", systemID, beginErr)
			}
			batchStarted = true
		}
		if len(failedProducers) > 0 {
			log.Warn().
				Str("system", systemID).
				Strs("failedSources", failedProducers).
				Msg("file collection hit errors; keeping missing-media state for media those sources reported")
		}
		// WaitForPacing, not Wait: reconcile holds the open write transaction
		// (see ReconcileStagedSystem), so honoring a full pause here would
		// hold it for as long as the pause lasts (a whole gameplay session
		// under the pause-during-media policy) instead of pacing between
		// statements.
		reconcileStats, reconcileErr := db.ReconcileStagedSystem(
			ctx, systemID, database.ScanReconcileOpts{
				Yield:           func() error { return pauser.WaitForPacing(ctx) },
				FailedProducers: failedProducers,
			},
		)
		if reconcileErr != nil {
			if errors.Is(reconcileErr, context.Canceled) {
				return handleCancellationWithRollback(ctx, db, "Media indexing cancelled during system reconcile")
			}
			if isSQLiteDatabaseCorrupt(reconcileErr) {
				return 0, fmt.Errorf("%s while reconciling staged system %s: %w",
					mediaDatabaseCorruptMessage, systemID, reconcileErr)
			}
			return 0, fmt.Errorf("failed to reconcile staged system %s: %w", systemID, reconcileErr)
		}
		if reconcileStats.SystemKnown {
			log.Debug().
				Str("system", systemID).
				Int64("titlesInserted", reconcileStats.TitlesInserted).
				Int64("titlesRenamed", reconcileStats.TitlesRenamed).
				Int64("mediaUpserted", reconcileStats.MediaUpserted).
				Int64("mediaMissing", reconcileStats.MediaMissing).
				Int64("tagsInserted", reconcileStats.TagsInserted).
				Int64("tagLinksAdded", reconcileStats.TagLinksAdded).
				Int64("tagLinksDeleted", reconcileStats.TagLinksDeleted).
				Int64("mediaLinksDeleted", reconcileStats.MediaLinksDeleted).
				Int64("touchedTitles", reconcileStats.TouchedTitles).
				Msg("reconciled staged system")
			if reconcileStats.LibraryRowsChanged > 0 {
				runChanged = true
				batchChanged = true
			}
			// Record what this reconcile was derived from, in the same
			// transaction as its rows. A system that still has files to
			// identify keeps none, so the next index reads them again.
			if missErr := discMisses.save(ctx, db, systemID); missErr != nil {
				return 0, missErr
			}
			nextMarker := ""
			if markerUsable && gameIDUnresolved == 0 {
				nextMarker = walkMarker + discMisses.nextMarkerSuffix()
			}
			if nextMarker != storedMarker {
				if markerErr := db.SetScanMarker(ctx, systemID, nextMarker); markerErr != nil {
					return 0, fmt.Errorf("failed to record scan marker for %s: %w", systemID, markerErr)
				}
			}
			pendingSystems = append(pendingSystems, systemID)
			// Track reconcile write volume so a run of low-file/high-reconcile
			// systems still commits regularly, bounding WAL growth.
			rowsInBatch += reconcileStats.MediaMissing + reconcileStats.MediaUpserted +
				reconcileStats.TitlesInserted + reconcileStats.TouchedTitles
		} else {
			// System has no DB row and produced no files — nothing to commit.
			// Its empty walk is recorded all the same, so the next index
			// leaves it alone instead of opening a transaction to find that
			// out again.
			completedSystems[systemID] = true
			if missErr := discMisses.save(ctx, db, systemID); missErr != nil {
				return 0, missErr
			}
			if markerUsable && walkMarker != storedMarker {
				if markerErr := db.SetScanMarker(ctx, systemID, walkMarker); markerErr != nil {
					return 0, fmt.Errorf("failed to record scan marker for %s: %w", systemID, markerErr)
				}
			}
		}
		reconcileDur += time.Since(reconcileStart)

		// Apply only bounded pacing before commit. A full pause is honored
		// immediately after commit so it cannot pin the writer transaction.
		if waitErr := timedWait(func() error { return pauser.WaitForPacing(ctx) }); waitErr != nil {
			return handleCancellationWithRollback(ctx, db, "Media indexing cancelled after system reconcile")
		}

		// Commit at every system boundary so no transaction spans the next
		// system's staging clear or filesystem scan. This keeps the resume cursor
		// current and avoids carrying uncommitted WAL across many small systems.
		if batchStarted {
			log.Debug().
				Str("system", systemID).
				Int("files", filesInBatch).
				Int64("reconcileRows", rowsInBatch).
				Int("batchedSystems", len(pendingSystems)).
				Msg("committing media indexing batch")
			commitStart := time.Now()
			if commitErr := db.CommitTransaction(); commitErr != nil {
				return 0, fmt.Errorf("failed to commit batch transaction: %w", commitErr)
			}
			commitElapsed := time.Since(commitStart)
			commitDur += commitElapsed
			log.Debug().
				Str("system", systemID).
				Int("files", filesInBatch).
				Int("batchedSystems", len(pendingSystems)).
				Dur("commitTime", commitElapsed).
				Msg("committed batch")
			if commitElapsed > 5*time.Second {
				log.Warn().
					Int("files", filesInBatch).
					Dur("commitTime", commitElapsed).
					Msg("database commit took longer than expected")
			}
			// The cursor points at the last fully-finalized system; systems before
			// it are complete and it is redone on resume (idempotent).
			var justCommitted []string
			if len(pendingSystems) > 0 {
				lastDone := pendingSystems[len(pendingSystems)-1]
				if setErr := bestEffortMaintenanceError(
					db.SetLastIndexedSystem(lastDone),
					fmt.Sprintf("failed to set last indexed system to %s after batch commit", lastDone),
				); setErr != nil {
					return 0, setErr
				}
				for _, s := range pendingSystems {
					completedSystems[s] = true
				}
				justCommitted = append(justCommitted, pendingSystems...)
				pendingSystems = pendingSystems[:0]
			}
			filesInBatch = 0
			rowsInBatch = 0
			batchStarted = false

			// Give a throttled/paused foreground consumer a window right
			// after the commit's fsync burst, before analyze/cache refresh.
			if waitErr := timedWait(func() error { return pauser.Wait(ctx) }); waitErr != nil {
				return handleCancellationWithRollback(ctx, db, "Media indexing cancelled after system boundary commit")
			}

			if len(justCommitted) > 0 {
				// Refresh query planner statistics after every system boundary
				// commit, not just the first: a fresh database has an empty
				// sqlite_stat1 until the end-of-run ANALYZE, and stats captured
				// once early (when Media holds only the first system's rows)
				// stay frozen for the rest of a long run otherwise — the
				// planner keeps believing a SystemDBID filter is unselective
				// long after Media has grown far past that. PRAGMA optimize
				// only re-analyzes a table whose size has changed >10x (or
				// that lacks stats) since its last analysis, so this becomes
				// a cheap no-op on most calls once table sizes stabilize
				// relative to their last analysis. See #1279.
				//
				// Timed because it is not free when a table does qualify: this
				// call sat in the untimed window and PRAGMA optimize used a mask
				// that omitted SQLite's analysis limit, so a qualifying table got
				// a full unbounded ANALYZE. The mask is fixed (see
				// AnalyzeApproximate), and this timer is what proves it stays
				// cheap on the device rather than assuming it.
				//
				// A batch that changed no rows changed no table's size, which
				// is all PRAGMA optimize reacts to, so it is skipped there.
				if batchChanged {
					analyzeStart := time.Now()
					analyzeErr := bestEffortMaintenanceError(
						db.AnalyzeApproximate(), "approximate ANALYZE after system commit failed",
					)
					analyzeDur += time.Since(analyzeStart)
					if analyzeErr != nil {
						return 0, analyzeErr
					}
				}
				cacheRefreshStart := time.Now()
				var cacheErr error
				if batchChanged {
					cacheErr = refreshMidScanCaches(ctx, db, justCommitted, midScanTagsCache)
				}
				batchChanged = false
				cacheRefreshDur += time.Since(cacheRefreshStart)
				if cacheErr != nil {
					return 0, cacheErr
				}

				// Cache refresh (slug search, tags, browse) is read-heavy SQL
				// work; give the foreground another window before the next
				// system starts.
				if waitErr := timedWait(func() error { return pauser.Wait(ctx) }); waitErr != nil {
					return handleCancellationWithRollback(ctx, db, "Media indexing cancelled after cache refresh")
				}
			}
		}

		systemElapsed := time.Since(systemStartTime)
		systemCollect := collectDur - systemCollectStart
		systemInsert := insertDur - systemInsertStart
		systemReconcile := reconcileDur - systemReconcileStart
		systemCommit := commitDur - systemCommitStart
		systemThrottle := throttleDur - systemThrottleStart
		systemAnalyze := analyzeDur - systemAnalyzeStart
		systemCacheRefresh := cacheRefreshDur - systemCacheRefreshStart
		// Whatever the named phases do not account for. Logged directly so the
		// residue is visible without arithmetic across eight fields, and so a
		// future regression in an untimed path shows up as a number rather than
		// as a system that is mysteriously slow. Round 7 measured this at 18.3%
		// of the run with nothing reporting it at all.
		systemUnattributed := systemElapsed - systemSetupDur - systemCollect - systemInsert -
			systemReconcile - systemCommit - systemThrottle - systemAnalyze - systemCacheRefresh

		systemMetricsEnd := metrics.Capture(ctx, false)
		perfmetrics.AddDelta(
			log.Info().
				Str("system", systemID).
				Int("files", len(files)).
				Dur("elapsed", systemElapsed).
				Dur("setup", systemSetupDur).
				Dur("collect", systemCollect).
				Dur("insert", systemInsert).
				Dur("reconcile", systemReconcile).
				Dur("commit", systemCommit).
				Dur("throttle", systemThrottle).
				Dur("analyze", systemAnalyze).
				Dur("cacheRefresh", systemCacheRefresh).
				Dur("unattributed", systemUnattributed),
			&systemMetricsStart,
			&systemMetricsEnd,
		).Msg("completed system indexing")

		if systemElapsed > 30*time.Second {
			log.Warn().
				Str("system", systemID).
				Int("files", len(files)).
				Dur("elapsed", systemElapsed).
				Msg("system indexing took longer than expected - check for slow storage or large directories")
		}
	}

	log.Info().
		Dur("collect", collectDur).
		Dur("insert", insertDur).
		Dur("reconcile", reconcileDur).
		Dur("commit", commitDur).
		Dur("throttle", throttleDur).
		Dur("analyze", analyzeDur).
		Dur("cacheRefresh", cacheRefreshDur).
		Msg("media indexing systems sub-phase breakdown")
	logPhaseMetrics("systems")

	if missingSystems := incompleteIndexedSystems(sortedSystems, completedSystems); len(missingSystems) > 0 {
		return 0, fmt.Errorf("media indexing stopped before completing all planned systems: %v", missingSystems)
	}

	status.Step++
	status.SystemID = ""
	update(status)

	status.Phase = PhaseCreatingIndexes
	update(status)

	// Rebuild all secondary indexes before marking indexing as complete.
	// This ensures the database is fully searchable when indexing finishes.
	t0 := time.Now()
	if idxErr := db.CreateSecondaryIndexes(); idxErr != nil {
		return 0, fmt.Errorf("failed to create secondary indexes: %w", idxErr)
	}
	log.Info().Dur("elapsed", time.Since(t0)).Msg("CreateSecondaryIndexes complete")
	logPhaseMetrics("create_secondary_indexes")

	// Mark database as complete and ready for use. UpdateLastGenerated clears
	// SystemTagsCache and SlugResolutionCache via invalidateCaches, so cache
	// population must happen after this call.
	//
	// A run that changed no library row, on a database whose caches are all
	// present and current, only moves the timestamp: rebuilding them cost
	// about four minutes of an unchanged rescan on the MiSTer test device.
	unchangedRun := false
	if !runChanged {
		missing := db.IndexCachesMissing(ctx)
		unchangedRun = missing == ""
		if !unchangedRun {
			log.Info().Str("missing", missing).Msg("media index unchanged, but caches need rebuilding")
		}
	}
	var updateErr error
	if unchangedRun {
		updateErr = db.TouchLastGenerated()
	} else {
		updateErr = db.UpdateLastGenerated()
	}
	if updateErr != nil {
		return 0, fmt.Errorf("failed to update last generated timestamp: %w", updateErr)
	}
	logPhaseMetrics("update_last_generated")

	// Re-materialize user-owned data (favourites, launcher overrides) from UserDB
	// onto the freshly built media.db, before the caches below are populated so
	// they reflect it. Best-effort: a failure here only means the projection is
	// stale until the next reindex; the truth in UserDB is unaffected.
	t0 = time.Now()
	if applied, tagWrites, reapplyErr := reapplyMediaUserDataCountingWrites(ctx, db, fdb.UserDB); reapplyErr != nil {
		if maintenanceErr := bestEffortMaintenanceError(
			reapplyErr, "failed to re-apply media user data",
		); maintenanceErr != nil {
			return 0, maintenanceErr
		}
	} else {
		log.Info().Dur("elapsed", time.Since(t0)).Int("applied", applied).Msg("re-apply media user data complete")
		if unchangedRun && tagWrites > 0 {
			// A user flag had to be written onto the library after all, so
			// the caches that show it have to be rebuilt in the usual way.
			log.Info().Int("tagWrites", tagWrites).Msg("media index unchanged, but user flags were re-applied")
			unchangedRun = false
			if lateErr := db.UpdateLastGenerated(); lateErr != nil {
				return 0, fmt.Errorf("failed to update last generated timestamp: %w", lateErr)
			}
		}
	}
	// The fields the user edited by hand: the scan rewrote every title's name
	// from its filename, and a rebuilt database holds none of them.
	if _, fieldsErr := database.ReapplyMediaUserFields(ctx, fdb); fieldsErr != nil {
		if maintenanceErr := bestEffortMaintenanceError(
			fieldsErr, "failed to re-apply media user fields",
		); maintenanceErr != nil {
			return 0, maintenanceErr
		}
	}
	// Hidden folders are projected whole, so one already in line writes nothing.
	if syncErr := database.SyncHiddenDirectories(ctx, fdb.UserDB, db); syncErr != nil {
		if maintenanceErr := bestEffortMaintenanceError(
			syncErr, "failed to re-apply hidden directories",
		); maintenanceErr != nil {
			return 0, maintenanceErr
		}
	}
	logPhaseMetrics("reapply_media_user_data")

	// Files that came or went change which titles are versions of one game.
	// Best-effort: a stale group only affects version lists until the next run.
	groupSystems := make([]string, 0, len(completedSystems))
	for systemID, completed := range completedSystems {
		if completed {
			groupSystems = append(groupSystems, systemID)
		}
	}
	if len(groupSystems) > 0 {
		t0 = time.Now()
		if groupErr := db.RecomputeVersionGroups(ctx, groupSystems); groupErr != nil {
			if maintenanceErr := bestEffortMaintenanceError(
				groupErr, "failed to regroup versions",
			); maintenanceErr != nil {
				return 0, maintenanceErr
			}
		} else {
			log.Info().Dur("elapsed", time.Since(t0)).Msg("version regroup complete")
		}
	}
	logPhaseMetrics("version_groups")

	status.Phase = PhaseBuildingCaches
	update(status)

	indexedSystems := make([]string, 0)
	log.Debug().Msgf("processed systems: %v", completedSystems)
	for k, v := range completedSystems {
		if v {
			indexedSystems = append(indexedSystems, k)
		}
	}
	sort.Strings(indexedSystems)
	log.Debug().Msgf("indexed systems: %v", indexedSystems)

	// UpdateLastGenerated (above) invalidated the SystemTagsCache rows for every
	// indexed system, so all of them must be repopulated here. Restricting this to
	// only the systems that changed would leave the preserved systems with no cache
	// rows, and GetSystemTagsCached — which checks the in-memory cache first and
	// never self-heals on a hit — would then return empty tags for them.
	indexedSystemDefs := make([]systemdefs.System, 0, len(indexedSystems))
	for _, systemID := range indexedSystems {
		system, getSystemErr := systemdefs.GetSystem(systemID)
		if getSystemErr != nil {
			log.Warn().Err(getSystemErr).Str("system", systemID).Msg("skipping scoped cache rebuild for unknown system")
			continue
		}
		indexedSystemDefs = append(indexedSystemDefs, *system)
	}

	selectiveRun := len(requestedSystemIDs) > 0 && !fullRun

	// Refresh planner statistics before the synchronous cache builds: their
	// aggregate queries otherwise plan against stats from before the bulk
	// (re)index, since the full ANALYZE only runs later in background
	// optimization.
	t0 = time.Now()
	if analyzeErr := bestEffortMaintenanceError(
		db.AnalyzeApproximate(), "failed to refresh planner statistics before cache builds",
	); analyzeErr != nil {
		return 0, analyzeErr
	}
	log.Info().Dur("elapsed", time.Since(t0)).Msg("PragmaOptimize complete")
	logPhaseMetrics("pragma_optimize")

	// Populate caches after UpdateLastGenerated. For selective scans we rebuild the
	// persisted per-system SQL cache for the indexed systems, refresh in-memory slug
	// coverage for them, and rebuild the in-memory tag cache from the SystemTagsCache
	// table so first-entry requests for those systems stay warm too.
	if unchangedRun {
		log.Info().Msg("media index unchanged, caches kept as they are")
	} else {
		t0 = time.Now()
		if selectiveRun {
			if cacheErr := bestEffortMaintenanceError(
				db.PopulateSystemTagsCacheForSystems(ctx, indexedSystemDefs),
				"failed to populate system tags cache for indexed systems",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().
				Dur("elapsed", time.Since(t0)).
				Int("systems", len(indexedSystemDefs)).
				Msg("PopulateSystemTagsCacheForSystems complete")
			logPhaseMetrics("populate_system_tags_cache")

			t0 = time.Now()
			if cacheErr := bestEffortMaintenanceError(
				db.RebuildTagCache(), "failed to rebuild tag cache after selective indexing",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().Dur("elapsed", time.Since(t0)).Msg("RebuildTagCache complete")
			logPhaseMetrics("rebuild_tag_cache")

			t0 = time.Now()
			if cacheErr := bestEffortMaintenanceError(
				db.RefreshSlugSearchCacheForSystems(ctx, indexedSystems),
				"failed to refresh slug search cache for indexed systems",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().
				Dur("elapsed", time.Since(t0)).
				Int("systems", len(indexedSystems)).
				Msg("RefreshSlugSearchCacheForSystems complete")
			logPhaseMetrics("refresh_slug_search_cache")
		} else {
			if cacheErr := bestEffortMaintenanceError(
				db.PopulateSystemTagsCache(ctx), "failed to populate system tags cache",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().Dur("elapsed", time.Since(t0)).Msg("PopulateSystemTagsCache complete")
			logPhaseMetrics("populate_system_tags_cache")

			t0 = time.Now()
			if cacheErr := bestEffortMaintenanceError(
				db.RebuildSlugSearchCache(), "failed to rebuild slug search cache",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().Dur("elapsed", time.Since(t0)).Msg("RebuildSlugSearchCache complete")
			logPhaseMetrics("rebuild_slug_search_cache")

			t0 = time.Now()
			if cacheErr := bestEffortMaintenanceError(
				db.RebuildTagCache(), "failed to rebuild tag cache",
			); cacheErr != nil {
				return 0, cacheErr
			}
			log.Info().Dur("elapsed", time.Since(t0)).Msg("RebuildTagCache complete")
			logPhaseMetrics("rebuild_tag_cache")
		}

		// Bump the index generation counter so persisted cache files written
		// below carry the new value. Boot-time loads compare this against the
		// DB to detect stale cache files from a previous run.
		_, bumpErr := db.BumpIndexGeneration()
		if maintenanceErr := bestEffortMaintenanceError(
			bumpErr, "failed to bump index generation",
		); maintenanceErr != nil {
			return 0, maintenanceErr
		}

		// Persist the rebuilt in-memory caches to disk so a subsequent cold
		// boot can skip the SQL rebuild path. Best-effort: a write failure
		// just means next boot pays the rebuild cost, no correctness impact.
		// Skip if the bump failed: the persisted file would embed a generation
		// the DB doesn't agree with, and the next boot would load it as fresh.
		if bumpErr != nil {
			log.Warn().Msg("skipping cache persist because index generation bump failed")
		} else {
			if persistErr := bestEffortMaintenanceError(
				db.PersistTagCache(), "failed to persist tag cache to disk",
			); persistErr != nil {
				return 0, persistErr
			}
			if persistErr := bestEffortMaintenanceError(
				db.PersistSlugSearchCache(), "failed to persist slug search cache to disk",
			); persistErr != nil {
				return 0, persistErr
			}
		}
		logPhaseMetrics("persist_caches")
	}

	// Clear resume metadata and prepare background optimization before publishing
	// Completed. Completed is the final database write, so no later maintenance
	// failure can turn a corrupt run into a transient success.
	if setErr := bestEffortMaintenanceError(
		db.SetLastIndexedSystem(""), "failed to clear last indexed system on completion",
	); setErr != nil {
		return 0, setErr
	}
	if setErr := bestEffortMaintenanceError(
		db.SetIndexingSystems(nil), "failed to clear indexing systems on completion",
	); setErr != nil {
		return 0, setErr
	}
	if planStore, ok := db.(indexingPlanStore); ok {
		if setErr := bestEffortMaintenanceError(
			planStore.SetIndexingPlanSystems(nil), "failed to clear indexing plan systems on completion",
		); setErr != nil {
			return 0, setErr
		}
	}
	if setErr := bestEffortMaintenanceError(
		db.SetIndexingCurrentSystem(""), "failed to clear indexing current system on completion",
	); setErr != nil {
		return 0, setErr
	}
	if setErr := bestEffortMaintenanceError(
		db.SetIndexingSkippedSystems(nil), "failed to clear systems skipped by indexing resume on completion",
	); setErr != nil {
		return 0, setErr
	}
	if cacheErr := bestEffortMaintenanceError(
		invalidateCountCacheUnlessUnchanged(db, unchangedRun), "failed to invalidate media count cache after indexing",
	); cacheErr != nil {
		return 0, cacheErr
	}

	// Background optimization handles cache population and WAL housekeeping.
	// Background optimization rebuilds what a change to the library made
	// stale, so an unchanged run leaves its status where it was.
	if unchangedRun {
		log.Debug().Msg("media index unchanged, background optimization not scheduled")
	} else if optimizationErr := db.SetOptimizationStatus(mediadb.IndexingStatusPending); optimizationErr != nil {
		return 0, fmt.Errorf("failed to set optimization status to pending: %w", optimizationErr)
	}
	if setErr := db.SetIndexingStatus(mediadb.IndexingStatusCompleted); setErr != nil {
		return 0, fmt.Errorf("failed to set indexing status to completed: %w", setErr)
	}

	indexedFiles = status.Files
	indexElapsed := time.Since(indexStartTime)
	indexMetricsEnd := metrics.Capture(ctx, true)
	perfmetrics.AddDelta(
		log.Info().
			Int("files", indexedFiles).
			Int("systemsCompleted", len(indexedSystems)).
			Dur("elapsed", indexElapsed),
		&runMetricsStart,
		&indexMetricsEnd,
	).Msg("media indexing resource summary")

	log.Info().
		Int("files", indexedFiles).
		Int("systemsCompleted", len(indexedSystems)).
		Dur("elapsed", indexElapsed).
		Msg("media indexing completed successfully")

	if sourceCollector != nil {
		sourceOptions.Completed(sourceCollector.sources)
	}
	return indexedFiles, nil
}

// scannerSourceUnavailable reports a scanner whose backing service is down or
// unreachable, which is the user's setup rather than a Core fault.
func scannerSourceUnavailable(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, platforms.ErrScannerSourceUnreachable)
}

// invalidateCountCacheUnlessUnchanged drops the cached media counts after an
// index, except when the index changed nothing they count.
func invalidateCountCacheUnlessUnchanged(db database.MediaDBI, unchanged bool) error {
	if unchanged {
		return nil
	}
	//nolint:wrapcheck // the caller adds the context
	return db.InvalidateCountCache()
}

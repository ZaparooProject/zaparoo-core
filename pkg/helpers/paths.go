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

package helpers

import (
	"errors"
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformsshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog/log"
)

// ErrNoLauncher indicates that no configured launcher can handle a media path.
var ErrNoLauncher = errors.New("no launcher found")

// NormalizePathForComparison normalizes a path for cross-platform case-insensitive comparison.
// Converts to forward slashes and lowercases for consistent matching across all platforms.
// This handles paths from databases (forward slashes) vs filepath.Join (OS-specific slashes),
// and ensures case-insensitive matching works for FAT32/exFAT filesystems on all platforms.
func NormalizePathForComparison(path string) string {
	p := filepath.ToSlash(filepath.Clean(path))
	return strings.ToLower(p)
}

// PathHasPrefix checks if path is within root directory, handling separator boundaries correctly.
// This avoids the prefix bug where "c:/roms2/game.bin" would incorrectly match root "c:/roms".
func PathHasPrefix(path, root string) bool {
	normPath := NormalizePathForComparison(path)
	normRoot := NormalizePathForComparison(root)

	// Handle exact match
	if normPath == normRoot {
		return true
	}

	// Handle empty root - only match if both are empty
	if normRoot == "" {
		return false
	}

	// Ensure root ends with separator to avoid "roms" matching "roms2"
	if !strings.HasSuffix(normRoot, "/") {
		normRoot += "/"
	}

	return strings.HasPrefix(normPath, normRoot)
}

// sourceRelativePath returns the path of a source:// path below its source
// root, decoded and normalized for comparison ("nes/sub/game.nes"), and
// whether path is a canonical source path. A source root is matched like a
// directory from RootDirs: its launcher folders are relative to the root.
func sourceRelativePath(path string) (string, bool) {
	prefix := platforms.SourceScheme + "://"
	if len(path) <= len(prefix) || !strings.EqualFold(path[:len(prefix)], prefix) {
		return "", false
	}
	parsed, err := virtualpath.ParseVirtualPathSegments(path)
	if err != nil || !strings.EqualFold(parsed.Scheme, platforms.SourceScheme) {
		return "", false
	}
	return strings.ToLower(strings.Join(parsed.Segments, "/")), true
}

// normalizedRelativeFolders returns a launcher's relative folders normalized
// for comparison, which is how they apply inside a source root.
func normalizedRelativeFolders(folders []string, normFolder func(string) string) []string {
	var normalized []string
	for _, folder := range folders {
		if !filepath.IsAbs(folder) {
			normalized = append(normalized, normFolder(folder))
		}
	}
	return normalized
}

// inAnyFolder reports whether normPath lies in one of the normalized folders.
func inAnyFolder(normPath string, folders []string) bool {
	for _, folder := range folders {
		if pathHasPrefixNormalized(normPath, folder) {
			return true
		}
	}
	return false
}

// rootDirNorms remembers the normalized form of the last root folder list
// PathIsLauncher saw. A launch asks about one path against every launcher, and
// every one of those questions would otherwise normalize every root again.
var rootDirNorms struct {
	raw  []string
	norm []string
	mu   syncutil.Mutex
}

// mediaDirNorm remembers the normalized media folder of the last data dir
// PathIsLauncher saw.
var mediaDirNorm struct {
	dataDir string
	norm    string
	mu      syncutil.Mutex
}

// normalizedMediaDir returns dataDir's media folder normalized for
// comparison.
func normalizedMediaDir(dataDir string) string {
	mediaDirNorm.mu.Lock()
	defer mediaDirNorm.mu.Unlock()
	if mediaDirNorm.norm == "" || mediaDirNorm.dataDir != dataDir {
		mediaDirNorm.dataDir = dataDir
		mediaDirNorm.norm = NormalizePathForComparison(filepath.Join(dataDir, config.MediaDir))
	}
	return mediaDirNorm.norm
}

// folderNorms remembers launcher folders normalized for comparison. Launcher
// folders are a fixed set of short names, so it stays small.
var folderNorms sync.Map

// plainFolderNorm returns a relative launcher folder normalized for
// comparison, and false for a folder that is absolute, empty, the current
// directory or climbs with "..": joining one of those with a root does not
// simply append it.
func plainFolderNorm(folder string) (string, bool) {
	if cached, ok := folderNorms.Load(folder); ok {
		norm, ok := cached.(string)
		return norm, ok && norm != ""
	}
	norm := ""
	clean := filepath.Clean(folder)
	if folder != "" && !filepath.IsAbs(folder) && filepath.VolumeName(folder) == "" &&
		clean != "." && !strings.Contains(folder, "..") {
		norm = NormalizePathForComparison(clean)
	}
	folderNorms.Store(folder, norm)
	return norm, norm != ""
}

// normalizedRootDirs returns roots normalized for comparison, in order.
func normalizedRootDirs(roots []string) []string {
	rootDirNorms.mu.Lock()
	defer rootDirNorms.mu.Unlock()
	if slices.Equal(rootDirNorms.raw, roots) && rootDirNorms.norm != nil {
		return rootDirNorms.norm
	}
	norm := make([]string, len(roots))
	for i, root := range roots {
		norm[i] = NormalizePathForComparison(root)
	}
	rootDirNorms.raw = slices.Clone(roots)
	rootDirNorms.norm = norm
	return norm
}

// PathIsLauncher returns true if a given path matches against any of the
// criteria defined in a launcher.
func PathIsLauncher(
	cfg *config.Instance,
	pl platforms.Platform,
	l *platforms.Launcher,
	path string,
) bool {
	if path == "" || l.ExplicitOnly {
		return false
	}

	lp := strings.ToLower(path)

	// Get base once for dot file check
	base := filepath.Base(lp)

	// ignore dot files
	if base != "" && base[0] == '.' {
		return false
	}

	// check uri scheme
	for _, scheme := range l.Schemes {
		// scheme is already lowercase in launcher definitions
		if strings.HasPrefix(lp, scheme+":") {
			if l.Test != nil {
				return l.Test(cfg, path)
			}
			return true
		}
	}

	// A source root is matched like a root directory: the path below it must
	// sit in one of the launcher's relative folders.
	sourceRel, isSource := sourceRelativePath(path)
	if isSource && len(l.Folders) > 0 &&
		!inAnyFolder(sourceRel, normalizedRelativeFolders(l.Folders, NormalizePathForComparison)) {
		log.Trace().
			Str("launcher", l.ID).
			Str("path", path).
			Strs("folders", l.Folders).
			Msg("source path not in any launcher folder")
		return false
	}

	normPath := NormalizePathForComparison(path)

	// check for data dir media folder
	inDataDir := false
	if l.SystemID != "" && !isSource {
		// Cache DataDir result
		dataDir := DataDir(pl)
		// A path outside the media folder is outside every system's folder
		// in it, so most launchers are answered without building theirs.
		if pathHasPrefixNormalized(normPath, normalizedMediaDir(dataDir)) {
			zaparooMedia := filepath.Join(dataDir, config.MediaDir, l.SystemID)
			if PathHasPrefix(path, zaparooMedia) {
				inDataDir = true
			}
		}
	}

	// check root folder if it's not a generic launcher
	if !isSource && !inDataDir && len(l.Folders) > 0 {
		inRoot := false
		isAbs := false

		rootDirs := pl.RootDirs(cfg)
		normRoots := normalizedRootDirs(rootDirs)

		for i, root := range rootDirs {
			if inRoot {
				break
			}
			// A folder below a root that does not hold the path cannot hold
			// it either, which saves building every root and folder pair. A
			// relative root, or a folder climbing out with "..", is checked
			// in full.
			outsideRoot := filepath.IsAbs(root) && !pathHasPrefixNormalized(normPath, normRoots[i])
			for _, folder := range l.Folders {
				if outsideRoot && !strings.Contains(folder, "..") {
					continue
				}
				var fullPath string
				if normFolder, ok := plainFolderNorm(folder); ok && !outsideRoot && filepath.IsAbs(root) {
					// Joining a root with a plain relative folder and
					// normalizing gives the normalized root, a slash and
					// the normalized folder.
					fullPath = strings.TrimSuffix(normRoots[i], "/") + "/" + normFolder
				} else {
					fullPath = NormalizePathForComparison(filepath.Join(root, folder))
				}
				if pathHasPrefixNormalized(normPath, fullPath) {
					inRoot = true
					break
				}
			}
		}

		if !inRoot {
			for _, folder := range l.Folders {
				if filepath.IsAbs(folder) {
					if PathHasPrefix(path, folder) {
						isAbs = true
						break
					}
				}
			}
		}

		if !inRoot && !isAbs {
			log.Trace().
				Str("launcher", l.ID).
				Str("path", path).
				Strs("folders", l.Folders).
				Strs("rootDirs", rootDirs).
				Msg("path not in any launcher folder (root or absolute)")
			return false
		}
	}

	// check file extension (if declared)
	if len(l.Extensions) > 0 {
		for _, e := range l.Extensions {
			if strings.HasSuffix(lp, strings.ToLower(e)) {
				return true
			}
		}
		// Extension didn't match - if there's a Test function, let it decide
		if l.Test != nil {
			return l.Test(cfg, path)
		}
		log.Trace().
			Str("launcher", l.ID).
			Str("path", path).
			Strs("extensions", l.Extensions).
			Msg("path extension did not match any launcher extension")
		return false
	}

	// finally, launcher's test func (if no extensions were specified)
	if l.Test != nil {
		return l.Test(cfg, path)
	}
	return false
}

// MatchSystemFile returns true if a given path is for a given system.
func MatchSystemFile(
	cfg *config.Instance,
	pl platforms.Platform,
	systemID string,
	path string,
) bool {
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	for i := range launchers {
		if PathIsLauncher(cfg, pl, &launchers[i], path) {
			return true
		}
	}

	log.Trace().
		Str("system", systemID).
		Str("path", path).
		Int("launchersChecked", len(launchers)).
		Msg("no launcher matched file")

	return false
}

// pathHasPrefixNormalized checks if normPath is within normRoot directory.
// Both arguments must already be normalized via NormalizePathForComparison.
func pathHasPrefixNormalized(normPath, normRoot string) bool {
	if normPath == normRoot {
		return true
	}
	if normRoot == "" {
		return false
	}
	if !strings.HasPrefix(normPath, normRoot) {
		return false
	}
	// Ensure the match is at a directory boundary, not a partial name match
	// (e.g., "/roms" should not match "/roms2/game.nes")
	if normRoot[len(normRoot)-1] == '/' {
		return true
	}
	return len(normPath) > len(normRoot) && normPath[len(normRoot)] == '/'
}

// launcherPrecomp holds per-launcher precomputed values to eliminate repeated
// string allocations inside the hot pathIsLauncher loop.
type launcherPrecomp struct {
	normMediaPath         string               // normDataDir + "/media/" + lower(SystemID), empty when SystemID is ""
	rootPairs             []string             // normRoot + "/" + normFolder for each root and relative folder
	relFolders            []string             // normalized relative folders, as they apply inside a source root
	absFolders            []string             // normalized absolute folder paths (already normalized from folderCache)
	extensions            []string             // pre-lowercased extensions
	scanExcludes          []scanExcludePattern // pre-normalized scan-only file exclude patterns
	scanDirectoryExcludes []scanExcludePattern // pre-normalized scan-only directory exclude patterns
	skipInternalSymlinks  bool                 // skip symlinks whose target is inside this launcher's roots
	scanDuplicates        bool                 // launcher opted into indexing its own alias trees
	linkInternalSymlinks  bool                 // index internal symlinks as links to their target's row
}

// LauncherMatcher provides optimized path matching with pre-normalized paths.
// All data is immutable after construction, making it safe for concurrent use
// from fastwalk callbacks.
type LauncherMatcher struct {
	cfg             *config.Instance
	normFolderCache map[string]string
	precomp         map[string]*launcherPrecomp
	// launchers, when set, replaces the global launcher cache as the list
	// PathToLaunchers matches against.
	launchers       []platforms.Launcher
	scanDuplicates  map[string]bool
	normDataDir     string
	normMediaPrefix string
	normRootDirs    []string
	rawRootDirs     []string
}

// launcherPaths returns a launcher's normalized paths, computing them when a
// duplicate ID left the cache entry blank. Skipping such a launcher instead
// would drop it from the scan-exclude agreements, which are decided by what
// every launcher sharing a root asks for.
func (m *LauncherMatcher) launcherPaths(l *platforms.Launcher) *launcherPrecomp {
	if lc := m.precomp[l.ID]; lc != nil {
		return lc
	}
	// This runs inside the walk callback, so the scan_duplicates answer comes
	// from the map built at construction rather than a config lock per entry.
	return newLauncherPrecomp(
		l, m.normRootDirs, m.normFolderCache, m.normMediaPrefix,
		m.scanDuplicates[strings.ToLower(l.ID)],
	)
}

// newLauncherPrecomp normalizes everything path matching needs from a single
// launcher. folderCache only saves repeated work; a folder it does not hold is
// normalized on the spot.
func newLauncherPrecomp(
	l *platforms.Launcher,
	normRoots []string,
	folderCache map[string]string,
	normMediaPrefix string,
	scanDuplicates bool,
) *launcherPrecomp {
	lp := &launcherPrecomp{}

	normFolder := func(folder string) string {
		if cached, ok := folderCache[folder]; ok {
			return cached
		}
		return NormalizePathForComparison(folder)
	}

	if l.SystemID != "" && normMediaPrefix != "" {
		lp.normMediaPath = NormalizePathForComparison(filepath.Join(normMediaPrefix, strings.ToLower(l.SystemID)))
	}

	for _, normRoot := range normRoots {
		for _, folder := range l.Folders {
			if !filepath.IsAbs(folder) {
				lp.rootPairs = append(
					lp.rootPairs,
					NormalizePathForComparison(filepath.Join(normRoot, normFolder(folder))),
				)
			}
		}
	}

	for _, folder := range l.Folders {
		if filepath.IsAbs(folder) {
			lp.absFolders = append(lp.absFolders, normFolder(folder))
		}
	}
	lp.relFolders = normalizedRelativeFolders(l.Folders, normFolder)

	for _, e := range l.Extensions {
		lp.extensions = append(lp.extensions, strings.ToLower(e))
	}
	// scan_duplicates only drops the two exclusions that suppress copies of
	// media the launcher already indexes. ScanExcludes names files that are not
	// media at all, so it holds either way.
	lp.scanExcludes = compileScanExcludePatterns(l.ScanExcludes)
	if !scanDuplicates {
		lp.scanDirectoryExcludes = compileScanExcludePatterns(l.ScanDirectoryExcludes)
	}
	lp.skipInternalSymlinks = l.ScanSkipInternalSymlinks && !scanDuplicates
	lp.scanDuplicates = scanDuplicates
	lp.linkInternalSymlinks = l.ScanSkipInternalSymlinks && scanDuplicates

	return lp
}

// NewLauncherMatcher creates a matcher with pre-normalized root dirs and folder paths.
// Call once before a file walk and reuse for all files to avoid redundant normalization.
func NewLauncherMatcher(cfg *config.Instance, pl platforms.Platform) *LauncherMatcher {
	return buildLauncherMatcher(cfg, pl, GlobalLauncherCache.GetAllLaunchers())
}

// NewLauncherMatcherForLaunchers is NewLauncherMatcher over an explicit
// launcher list. PathToLaunchers and ForDirectory then match against that
// list instead of the global launcher cache.
func NewLauncherMatcherForLaunchers(
	cfg *config.Instance, pl platforms.Platform, launchers []platforms.Launcher,
) *LauncherMatcher {
	m := buildLauncherMatcher(cfg, pl, launchers)
	m.launchers = launchers
	return m
}

func buildLauncherMatcher(
	cfg *config.Instance, pl platforms.Platform, allLaunchers []platforms.Launcher,
) *LauncherMatcher {
	needsRoots := false
	needsDataDir := false
	for i := range allLaunchers {
		if allLaunchers[i].SystemID != "" {
			needsDataDir = true
		}
		for _, f := range allLaunchers[i].Folders {
			if !filepath.IsAbs(f) {
				needsRoots = true
				break
			}
		}
	}

	var rawRoots []string
	if needsRoots && pl != nil {
		rawRoots = pl.RootDirs(cfg)
	}
	normRoots := make([]string, len(rawRoots))
	for i, r := range rawRoots {
		normRoots[i] = NormalizePathForComparison(r)
	}

	folderCache := make(map[string]string)
	for i := range allLaunchers {
		for _, f := range allLaunchers[i].Folders {
			if _, ok := folderCache[f]; !ok {
				folderCache[f] = NormalizePathForComparison(f)
			}
		}
	}

	normDataDir := ""
	if needsDataDir && pl != nil {
		normDataDir = NormalizePathForComparison(DataDir(pl))
	}
	normMediaPrefix := ""
	if normDataDir != "" {
		normMediaPrefix = NormalizePathForComparison(filepath.Join(normDataDir, config.MediaDir))
	}

	// Only launchers that suppress duplicates can be affected, so the config
	// lookup is skipped for the rest. Only enabled entries are stored, leaving
	// the map empty for every ordinary setup.
	var scanDuplicates map[string]bool
	for i := range allLaunchers {
		l := &allLaunchers[i]
		if len(l.ScanDirectoryExcludes) == 0 && !l.ScanSkipInternalSymlinks {
			continue
		}
		if cfg == nil {
			continue
		}
		defaults := cfg.LookupLauncherDefaults(l.ID, l.Groups)
		if !defaults.ScanDuplicatesEnabled() {
			continue
		}
		if scanDuplicates == nil {
			scanDuplicates = make(map[string]bool)
		}
		scanDuplicates[strings.ToLower(l.ID)] = true
		log.Info().Str("launcherID", l.ID).
			Msg("launcher configured to scan duplicate media")
	}

	precomp := make(map[string]*launcherPrecomp, len(allLaunchers))
	for i := range allLaunchers {
		l := &allLaunchers[i]

		// Two launchers sharing an ID cannot share one cache entry: whichever
		// was precomputed last would answer for both and silently match the
		// wrong folders. Blank the entry instead, so every lookup for that ID
		// computes from the launcher in hand.
		if _, duplicate := precomp[l.ID]; duplicate {
			log.Error().Str("launcherID", l.ID).
				Msg("duplicate launcher ID, matching without precomputed paths")
			precomp[l.ID] = nil
			continue
		}
		precomp[l.ID] = newLauncherPrecomp(
			l, normRoots, folderCache, normMediaPrefix,
			scanDuplicates[strings.ToLower(l.ID)],
		)
	}

	return &LauncherMatcher{
		cfg:             cfg,
		normRootDirs:    normRoots,
		rawRootDirs:     rawRoots,
		normDataDir:     normDataDir,
		normMediaPrefix: normMediaPrefix,
		normFolderCache: folderCache,
		precomp:         precomp,
		scanDuplicates:  scanDuplicates,
	}
}

// MatchSystemFile returns true if path matches a launcher for the given system.
// The file path is normalized once and compared against pre-normalized roots.
func (m *LauncherMatcher) MatchSystemFile(systemID, path string) bool {
	lowerPath := strings.ToLower(path)
	normPath := NormalizePathForComparison(path)

	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	for i := range launchers {
		if m.pathIsLauncher(&launchers[i], path, lowerPath, normPath) {
			return true
		}
	}

	log.Trace().
		Str("system", systemID).
		Str("path", path).
		Int("launchersChecked", len(launchers)).
		Msg("no launcher matched file")

	return false
}

// MatchLauncherFileForScan uses the same matching and exclusion rules as a
// system scan when identifying one launcher's indexed contribution.
func (m *LauncherMatcher) MatchLauncherFileForScan(l *platforms.Launcher, path string) bool {
	sp := NewScanPath(path)
	return m.MatchLauncherScanPath(l, &sp)
}

// ScanPath is a path prepared once for matching against several launchers,
// so its lowercased and normalized forms are not derived again for each one.
type ScanPath struct {
	path           string
	lower          string
	norm           string
	excludeSubject string
}

// NewScanPath prepares path for MatchLauncherScanPath.
func NewScanPath(path string) ScanPath {
	lower := strings.ToLower(path)
	norm := normalizeLoweredPath(lower)
	return ScanPath{path: path, lower: lower, norm: norm, excludeSubject: scanExcludeSubject(path, norm)}
}

// MatchLauncherScanPath is MatchLauncherFileForScan for a prepared path.
func (m *LauncherMatcher) MatchLauncherScanPath(l *platforms.Launcher, sp *ScanPath) bool {
	return m.pathIsLauncher(l, sp.path, sp.lower, sp.norm) &&
		!m.pathIsExcludedFromScan(l, sp.excludeSubject)
}

// normalizeLoweredPath is NormalizePathForComparison for a path that is
// already lowercased. Cleaning and slash conversion only look at separators
// and dots, which lowercasing never adds or removes, so the two orders give
// the same result and the path is only lowercased once.
func normalizeLoweredPath(lower string) string {
	return filepath.ToSlash(filepath.Clean(lower))
}

// scanExcludeSubject is the path scan exclude patterns are matched against: the
// normalized path, or for a source path its decoded path below the source root,
// so patterns see real names rather than escaped ones.
func scanExcludeSubject(path, normPath string) string {
	if rel, ok := sourceRelativePath(path); ok {
		return rel
	}
	return normPath
}

// hasExtension reports whether lowerPath ends in any of exts, compared without
// case.
func hasExtension(lowerPath string, exts []string) bool {
	for _, ext := range exts {
		if ext != "" && strings.HasSuffix(lowerPath, strings.ToLower(ext)) {
			return true
		}
	}
	return false
}

// MatchSystemFileForScan returns true if path matches a launcher for the given
// system and is not blocked by that launcher's scan-only exclude patterns.
func (m *LauncherMatcher) MatchSystemFileForScan(systemID, path string) bool {
	return m.matchScanFile(systemID, path, false)
}

// MatchSystemArchiveEntryForScan is MatchSystemFileForScan for a path naming
// an entry inside an archive. It also skips launchers that list the entry's
// extension in NoArchiveExtensions.
func (m *LauncherMatcher) MatchSystemArchiveEntryForScan(systemID, path string) bool {
	return m.matchScanFile(systemID, path, true)
}

func (m *LauncherMatcher) matchScanFile(systemID, path string, inArchive bool) bool {
	lowerPath := strings.ToLower(path)
	normPath := normalizeLoweredPath(lowerPath)

	excludeSubject := scanExcludeSubject(path, normPath)

	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	matchedExcluded := false
	for i := range launchers {
		launcher := &launchers[i]
		if !m.pathIsLauncher(launcher, path, lowerPath, normPath) {
			continue
		}
		if inArchive && hasExtension(lowerPath, launcher.NoArchiveExtensions) {
			matchedExcluded = true
			continue
		}
		if m.pathIsExcludedFromScan(launcher, excludeSubject) {
			matchedExcluded = true
			continue
		}
		return true
	}

	if matchedExcluded {
		log.Trace().
			Str("system", systemID).
			Str("path", path).
			Msg("file matched launcher but was excluded from media scan")
		return false
	}

	log.Trace().
		Str("system", systemID).
		Str("path", path).
		Int("launchersChecked", len(launchers)).
		Msg("no launcher matched file")

	return false
}

// ShouldSkipScanDirectory reports whether every launcher scanning path for the
// given system excludes that directory. Requiring agreement preserves files
// needed by another launcher that shares the same scan root.
func (m *LauncherMatcher) ShouldSkipScanDirectory(systemID, path string) bool {
	normPath := NormalizePathForComparison(path)
	sourceRel, isSource := sourceRelativePath(path)
	if isSource {
		normPath = sourceRel
	}
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	matched := false

	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SkipFilesystemScan {
			continue
		}
		lc := m.launcherPaths(launcher)

		scanRoots := [][]string{lc.rootPairs, lc.absFolders}
		if isSource {
			scanRoots = [][]string{lc.relFolders}
		}
		for _, roots := range scanRoots {
			for _, root := range roots {
				if !pathHasPrefixNormalized(normPath, root) {
					continue
				}
				relPath := strings.TrimPrefix(normPath, root)
				relPath = strings.TrimPrefix(relPath, "/")
				if relPath == "" {
					return false
				}

				matched = true
				if !scanDirectoryExcludeMatches(relPath, lc.scanDirectoryExcludes) {
					return false
				}
			}
		}
	}

	return matched
}

// ShouldSkipScanSymlink reports whether a symlink found under a launcher scan
// root should be skipped because its target resolves inside that launcher's
// folders. Such an alias only duplicates media indexed under the target's own
// path. Every filesystem-scanning launcher whose root contains the link must
// opt in through ScanSkipInternalSymlinks, so a launcher sharing the root
// keeps the aliases it needs. readTarget is only called once that agreement
// holds, so systems without the flag pay no filesystem cost.
func (m *LauncherMatcher) ShouldSkipScanSymlink(
	systemID, linkPath string,
	readTarget func() (string, error),
) (bool, error) {
	normLink := NormalizePathForComparison(linkPath)
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	var candidateRoots []string

	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SkipFilesystemScan {
			continue
		}
		lc := m.launcherPaths(launcher)

		contains := false
		for _, roots := range [][]string{lc.rootPairs, lc.absFolders} {
			for _, root := range roots {
				if !pathHasPrefixNormalized(normLink, root) {
					continue
				}
				if normLink == root {
					return false, nil
				}
				contains = true
			}
		}
		if !contains {
			continue
		}
		if !lc.skipInternalSymlinks {
			return false, nil
		}
		candidateRoots = append(candidateRoots, lc.rootPairs...)
		candidateRoots = append(candidateRoots, lc.absFolders...)
	}
	if len(candidateRoots) == 0 {
		return false, nil
	}

	target, err := readTarget()
	if err != nil {
		return false, err
	}
	normTarget := NormalizePathForComparison(resolveSymlinkTargetLexically(linkPath, target))
	for _, root := range candidateRoots {
		if pathHasPrefixNormalized(normTarget, root) {
			return true, nil
		}
	}
	return false, nil
}

// ScanNeedsSymlinks reports whether a scan for systemID treats a symlink any
// differently from what it points at: a launcher with scan directory
// excludes, internal-symlink skipping or linking, or duplicate scanning. A
// system without any of these indexes a link exactly as the file or folder it
// reaches, so a walk need not find out which entries are links.
func (m *LauncherMatcher) ScanNeedsSymlinks(systemID string) bool {
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SkipFilesystemScan {
			continue
		}
		lc := m.launcherPaths(launcher)
		if len(lc.scanDirectoryExcludes) > 0 || lc.skipInternalSymlinks || lc.scanDuplicates ||
			lc.linkInternalSymlinks {
			return true
		}
	}
	return false
}

// ShouldSkipBrokenScanSymlink reports whether a symlink under a launcher scan
// root should be skipped because its target no longer exists. Only a launcher
// that opted into scanning duplicates asks for this. Indexing its own alias
// trees otherwise indexes every alias left behind by media that has since been
// deleted, and those rows can be browsed but never launched. An alias tree that
// has outlived some of its media carries thousands. targetExists is only called
// once such a launcher owns the link, so every ordinary scan pays nothing.
func (m *LauncherMatcher) ShouldSkipBrokenScanSymlink(
	systemID, linkPath string,
	targetExists func() (bool, error),
) (bool, error) {
	if !m.scanDuplicatesCoversLink(systemID, linkPath) {
		return false, nil
	}
	exists, err := targetExists()
	if err != nil {
		return false, err
	}
	return !exists, nil
}

// ScanDuplicateLinkTarget returns the absolute path a symlink points at when
// the link is an alias the launcher would have skipped, but indexes because it
// opted into scan_duplicates. Such a row is the same media as its target's, so
// the index links the two and scrape data follows the target. Only launchers
// declaring ScanSkipInternalSymlinks qualify, and the target must lie inside
// the launcher's own folders. readTarget is only called once such a launcher
// owns the link, so every ordinary scan pays nothing.
func (m *LauncherMatcher) ScanDuplicateLinkTarget(
	systemID, linkPath string,
	readTarget func() (string, error),
) (target string, linked bool, err error) {
	if len(m.scanDuplicates) == 0 {
		return "", false, nil
	}

	normLink := NormalizePathForComparison(linkPath)
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	var candidateRoots []string
	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SkipFilesystemScan {
			continue
		}
		lc := m.launcherPaths(launcher)
		if !lc.linkInternalSymlinks {
			continue
		}
		if lc.ownsPath(normLink) {
			candidateRoots = append(candidateRoots, lc.rootPairs...)
			candidateRoots = append(candidateRoots, lc.absFolders...)
		}
	}
	if len(candidateRoots) == 0 {
		return "", false, nil
	}

	raw, err := readTarget()
	if err != nil {
		return "", false, err
	}
	resolved := resolveSymlinkTargetLexically(linkPath, raw)
	normTarget := NormalizePathForComparison(resolved)
	for _, root := range candidateRoots {
		if normTarget != root && pathHasPrefixNormalized(normTarget, root) {
			return resolved, true, nil
		}
	}
	return "", false, nil
}

// scanDuplicatesCoversLink reports whether a launcher scanning duplicates owns
// the given path. The empty-map check keeps this free for every setup without
// the opt-in, which is the only reason it can sit in the walk's symlink branch.
func (m *LauncherMatcher) scanDuplicatesCoversLink(systemID, linkPath string) bool {
	if len(m.scanDuplicates) == 0 {
		return false
	}

	normLink := NormalizePathForComparison(linkPath)
	launchers := GlobalLauncherCache.GetLaunchersBySystem(systemID)
	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SkipFilesystemScan {
			continue
		}
		lc := m.launcherPaths(launcher)
		if !lc.scanDuplicates {
			continue
		}
		for _, roots := range [][]string{lc.rootPairs, lc.absFolders} {
			for _, root := range roots {
				if normLink != root && pathHasPrefixNormalized(normLink, root) {
					return true
				}
			}
		}
	}
	return false
}

// ownsPath reports whether a normalized path lies strictly inside one of the
// launcher's folders.
func (lp *launcherPrecomp) ownsPath(normPath string) bool {
	for _, roots := range [][]string{lp.rootPairs, lp.absFolders} {
		for _, root := range roots {
			if normPath != root && pathHasPrefixNormalized(normPath, root) {
				return true
			}
		}
	}
	return false
}

// resolveSymlinkTargetLexically turns a raw symlink target into an absolute
// path without touching the filesystem: relative targets are joined to the
// link's directory. The result is only compared against scan roots, so
// symlinked ancestors in the path do not need resolving.
func resolveSymlinkTargetLexically(linkPath, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Join(filepath.Dir(linkPath), target)
}

func scanDirectoryExcludeMatches(relPath string, patterns []scanExcludePattern) bool {
	base := stdpath.Base(relPath)
	for i := range patterns {
		if patterns[i].matches(relPath, base) {
			return true
		}
	}
	return false
}

func (m *LauncherMatcher) pathIsExcludedFromScan(l *platforms.Launcher, normPath string) bool {
	excludes := m.launcherPaths(l).scanExcludes
	if len(excludes) == 0 {
		return false
	}

	base := stdpath.Base(normPath)
	trimmedPath := strings.TrimPrefix(normPath, "/")
	for i := range excludes {
		if excludes[i].matches(trimmedPath, base) {
			log.Trace().
				Str("launcher", l.ID).
				Str("path", normPath).
				Str("pattern", excludes[i].pattern).
				Msg("file excluded from media scan")
			return true
		}
	}
	return false
}

// scanExcludePattern is one scan exclude pattern, prepared once per matcher.
// A walk checks every file against every pattern of the launcher that
// accepts it, so the per-file cost is what matters: on the MiSTer test
// device, splitting and re-joining each path for the patterns that name a
// folder took a fifth of an unchanged update's CPU.
type scanExcludePattern struct {
	// pattern is the normalized pattern without its leading slash.
	pattern string
	// prefix is the pattern's text before its first wildcard, which a
	// matching name has to start with.
	prefix string
	// literal marks a pattern with no wildcard, which only matches itself.
	literal bool
	// hasSlash marks a pattern that names a folder: it is matched against
	// every trailing run of path elements instead of the base name.
	hasSlash bool
}

func compileScanExcludePatterns(patterns []string) []scanExcludePattern {
	var compiled []scanExcludePattern
	for _, raw := range patterns {
		normalized := NormalizePathForComparison(raw)
		if normalized == "" || normalized == "." {
			continue
		}
		pattern := strings.TrimPrefix(normalized, "/")
		meta := strings.IndexAny(pattern, `*?[\`)
		p := scanExcludePattern{
			pattern:  pattern,
			literal:  meta < 0,
			hasSlash: strings.Contains(pattern, "/"),
		}
		if meta >= 0 {
			p.prefix = pattern[:meta]
		}
		compiled = append(compiled, p)
	}
	return compiled
}

// matches reports whether the pattern excludes a path. trimmedPath is the
// normalized path without a leading slash and base its last element. It
// gives the same answer as path.Match over the base name, or over each
// trailing run of elements for a pattern naming a folder.
func (p *scanExcludePattern) matches(trimmedPath, base string) bool {
	if !p.hasSlash {
		return p.matchOne(base)
	}
	if p.literal {
		// A pattern without wildcards matches a trailing run of elements
		// only when the path is the pattern or ends in "/" and the pattern.
		if !strings.HasSuffix(trimmedPath, p.pattern) {
			return false
		}
		rest := len(trimmedPath) - len(p.pattern)
		return rest == 0 || trimmedPath[rest-1] == '/'
	}
	for suffix := trimmedPath; ; {
		if p.matchOne(suffix) {
			return true
		}
		slash := strings.IndexByte(suffix, '/')
		if slash < 0 {
			return false
		}
		suffix = suffix[slash+1:]
	}
}

func (p *scanExcludePattern) matchOne(name string) bool {
	if p.literal {
		return name == p.pattern
	}
	if !strings.HasPrefix(name, p.prefix) {
		return false
	}
	matched, err := stdpath.Match(p.pattern, name)
	return err == nil && matched
}

// launcherSchemeMatches reports whether the lowercased path lp uses one of
// l's schemes.
func launcherSchemeMatches(l *platforms.Launcher, lp string) bool {
	for _, scheme := range l.Schemes {
		if strings.HasPrefix(lp, scheme+":") {
			return true
		}
	}
	return false
}

func (m *LauncherMatcher) pathIsLauncher(
	l *platforms.Launcher,
	path, lp, normPath string,
) bool {
	if path == "" || l.ExplicitOnly {
		return false
	}

	base := filepath.Base(lp)
	if base != "" && base[0] == '.' {
		return false
	}

	if launcherSchemeMatches(l, lp) {
		if l.Test != nil {
			return l.Test(m.cfg, path)
		}
		return true
	}

	lc := m.launcherPaths(l)
	return m.folderAllows(l, lc, path, normPath) && m.fileAllows(l, lc, path, lp)
}

// folderAllows reports whether path sits where l accepts media: inside one of
// its folders under a root, an absolute folder, a source root folder or the
// data dir media folder. A launcher with no folders accepts any location.
func (m *LauncherMatcher) folderAllows(
	l *platforms.Launcher, lc *launcherPrecomp, path, normPath string,
) bool {
	sourceRel, isSource := sourceRelativePath(path)
	if isSource && len(l.Folders) > 0 && !inAnyFolder(sourceRel, lc.relFolders) {
		log.Trace().
			Str("launcher", l.ID).
			Str("path", path).
			Strs("folders", l.Folders).
			Msg("source path not in any launcher folder")
		return false
	}

	inDataDir := !isSource && lc.normMediaPath != "" && pathHasPrefixNormalized(normPath, lc.normMediaPath)

	if !isSource && !inDataDir && len(l.Folders) > 0 {
		inRoot := false
		isAbs := false

		for _, normFull := range lc.rootPairs {
			if pathHasPrefixNormalized(normPath, normFull) {
				inRoot = true
				break
			}
		}
		if !inRoot {
			for _, normFolder := range lc.absFolders {
				if pathHasPrefixNormalized(normPath, normFolder) {
					isAbs = true
					break
				}
			}
		}

		if !inRoot && !isAbs {
			log.Trace().
				Str("launcher", l.ID).
				Str("path", path).
				Strs("folders", l.Folders).
				Strs("rootDirs", m.rawRootDirs).
				Msg("path not in any launcher folder (root or absolute)")
			return false
		}
	}
	return true
}

// fileAllows reports whether l accepts the file itself, by extension or its
// Test function. lp is path lowercased.
func (m *LauncherMatcher) fileAllows(l *platforms.Launcher, lc *launcherPrecomp, path, lp string) bool {
	if len(lc.extensions) > 0 {
		for _, e := range lc.extensions {
			if strings.HasSuffix(lp, e) {
				return true
			}
		}
		if l.Test != nil {
			return l.Test(m.cfg, path)
		}
		log.Trace().
			Str("launcher", l.ID).
			Str("path", path).
			Strs("extensions", l.Extensions).
			Msg("path extension did not match any launcher extension")
		return false
	}

	if l.Test != nil {
		return l.Test(m.cfg, path)
	}
	return false
}

// DirLauncherMatcher matches files below one directory. Whether a launcher's
// folders allow a location depends only on the directory, so it is decided
// once for the directory, and each file then only checks extensions and Test
// functions. Results are the same as LauncherMatcher.PathToLaunchers for any
// path below the directory.
type DirLauncherMatcher struct {
	m       *LauncherMatcher
	entries []dirLauncherEntry
}

type dirLauncherEntry struct {
	launcher *platforms.Launcher
	lc       *launcherPrecomp
	// full marks a launcher whose scheme check the directory cannot settle,
	// so each file runs the whole match.
	full bool
	// scheme marks a launcher whose scheme the directory already matches.
	scheme bool
}

// ForDirectory returns a matcher for the files below dir.
func (m *LauncherMatcher) ForDirectory(dir string) *DirLauncherMatcher {
	allLaunchers := m.launchers
	if allLaunchers == nil {
		allLaunchers = GlobalLauncherCache.GetAllLaunchers()
	}
	lowerDir := strings.ToLower(dir)
	normDir := NormalizePathForComparison(dir)
	d := &DirLauncherMatcher{m: m}
	for i := range allLaunchers {
		l := &allLaunchers[i]
		if l.ExplicitOnly {
			continue
		}
		decided, matched := true, false
		for _, scheme := range l.Schemes {
			prefix := scheme + ":"
			if len(lowerDir) < len(prefix) {
				decided = false
				break
			}
			if strings.HasPrefix(lowerDir, prefix) {
				matched = true
				break
			}
		}
		switch {
		case !decided:
			d.entries = append(d.entries, dirLauncherEntry{launcher: l, full: true})
		case matched:
			d.entries = append(d.entries, dirLauncherEntry{launcher: l, scheme: true})
		default:
			lc := m.launcherPaths(l)
			if m.folderAllows(l, lc, dir, normDir) {
				d.entries = append(d.entries, dirLauncherEntry{launcher: l, lc: lc})
			}
		}
	}
	return d
}

// BestLauncher returns the launcher that would be inferred for path, a file
// below the matcher's directory: the most specific match, as FindLauncher
// picks it. It reports false when no launcher matches, and does not log the
// miss.
func (d *DirLauncherMatcher) BestLauncher(path string) (platforms.Launcher, bool) {
	if path == "" {
		return platforms.Launcher{}, false
	}
	lp := strings.ToLower(path)
	if base := filepath.Base(lp); base != "" && base[0] == '.' {
		return platforms.Launcher{}, false
	}
	var matches []platforms.Launcher
	for i := range d.entries {
		e := &d.entries[i]
		var ok bool
		switch {
		case e.full:
			ok = d.m.pathIsLauncher(e.launcher, path, lp, NormalizePathForComparison(path))
		case e.scheme:
			ok = e.launcher.Test == nil || e.launcher.Test(d.m.cfg, path)
		default:
			ok = d.m.fileAllows(e.launcher, e.lc, path, lp)
		}
		if ok {
			matches = append(matches, *e.launcher)
		}
	}
	if len(matches) == 0 {
		return platforms.Launcher{}, false
	}
	best, _ := mostSpecificLauncher(matches, path)
	return matches[best], true
}

// PathToLaunchers is a reverse lookup to match a given path against all
// possible launchers in a platform. Returns all matched launchers.
func PathToLaunchers(
	cfg *config.Instance,
	pl platforms.Platform,
	path string,
) []platforms.Launcher {
	var launchers []platforms.Launcher
	allLaunchers := GlobalLauncherCache.GetAllLaunchers()
	for i := range allLaunchers {
		if PathIsLauncher(cfg, pl, &allLaunchers[i], path) {
			launchers = append(launchers, allLaunchers[i])
		}
	}
	return launchers
}

// PathToLaunchers returns all launchers matching path using precomputed matcher state.
func (m *LauncherMatcher) PathToLaunchers(path string) []platforms.Launcher {
	var launchers []platforms.Launcher
	lowerPath := strings.ToLower(path)
	normPath := NormalizePathForComparison(path)
	allLaunchers := m.launchers
	if allLaunchers == nil {
		allLaunchers = GlobalLauncherCache.GetAllLaunchers()
	}
	for i := range allLaunchers {
		if m.pathIsLauncher(&allLaunchers[i], path, lowerPath, normPath) {
			launchers = append(launchers, allLaunchers[i])
		}
	}
	return launchers
}

// FindLauncher returns the most specific launcher for path using precomputed matcher state.
func (m *LauncherMatcher) FindLauncher(path string) (platforms.Launcher, error) {
	launchers := m.PathToLaunchers(path)
	if len(launchers) == 0 {
		log.Debug().Str("path", path).Int("launchersChecked", len(GlobalLauncherCache.GetAllLaunchers())).
			Msg("no launcher matched path")
		return platforms.Launcher{}, fmt.Errorf("%w for: %s", ErrNoLauncher, path)
	}

	best, bestScore := mostSpecificLauncher(launchers, path)
	launcher := launchers[best]

	log.Debug().
		Str("path", path).
		Str("launcher", launcher.ID).
		Int("specificity", bestScore).
		Int("candidates", len(launchers)).
		Msg("selected launcher by specificity")

	launcher, err := ResolveLaunchableLauncher(&launcher, path)
	if err != nil {
		return platforms.Launcher{}, err
	}

	if launcher.AllowListOnly && !m.cfg.IsLauncherFileAllowed(path) {
		return platforms.Launcher{}, errors.New("file not allowed: " + path)
	}

	return launcher, nil
}

func ExeDir() string {
	return pathutil.ExeDir()
}

// ResolveRelativePath resolves a path relative to ExeDir if it is not
// absolute. Absolute and empty paths are returned unchanged.
func ResolveRelativePath(path string) string {
	return pathutil.ResolveRelativePath(path)
}

type PathInfo struct {
	Path      string
	Filename  string
	Extension string
	Name      string
}

func GetPathInfo(path string) PathInfo {
	var info PathInfo
	info.Path = path

	// Use custom path parsing to preserve original path format
	// instead of filepath functions which are OS-specific

	// For URIs (containing ://), check if they need special handling
	if strings.Contains(path, "://") {
		// Extract scheme manually to avoid url.Parse dependency
		schemeEnd := strings.Index(path, "://")
		if schemeEnd >= 0 {
			scheme := strings.ToLower(path[:schemeEnd])

			// For custom Zaparoo schemes and standard web schemes, use FilenameFromPath
			// which properly handles URL decoding via ParseVirtualPathStr
			if platformsshared.ShouldDecodeURIScheme(scheme) {
				decodedFilename := FilenameFromPath(path) // URL-decoded filename

				switch {
				case platformsshared.IsStandardSchemeForDecoding(scheme):
					// For http/https, only parse extension if there's a path component
					// (URLs without paths like "https://example.com" shouldn't have .com treated as extension)
					info.Filename = decodedFilename
					rest := path[schemeEnd+3:] // Skip "://"
					if strings.Contains(rest, "/") {
						// Has path component - parse extension from filename
						info.Extension = getPathExt(decodedFilename)
						info.Name = strings.TrimSuffix(decodedFilename, info.Extension)
					} else {
						// No path component (bare domain) - no extension
						info.Extension = ""
						info.Name = decodedFilename
					}
				case platformsshared.IsFileBackedScheme(scheme):
					// A file-backed scheme names a file: split its decoded last
					// segment exactly as a filesystem path's base name.
					info.Filename = virtualPathLeaf(path)
					info.Extension = getPathExt(info.Filename)
					info.Name = strings.TrimSuffix(info.Filename, info.Extension)
				default:
					// For custom Zaparoo schemes (steam://, kodi-*://, etc.), no extension
					info.Filename = decodedFilename
					info.Extension = ""
					info.Name = decodedFilename
				}
				return info
			}
		}
	}

	// Regular file paths or URIs that don't need decoding
	info.Filename = getPathBase(path)
	info.Extension = getPathExt(path)
	info.Name = strings.TrimSuffix(info.Filename, info.Extension)
	return info
}

// GetPathName returns just the name portion (filename without extension) from a path.
// This is a convenience wrapper around GetPathInfo for use with platforms.DoLaunch.
func GetPathName(path string) string {
	return GetPathInfo(path).Name
}

// getPathDir returns the directory portion of a path, preserving the original separator style
func getPathDir(path string) string {
	if path == "" {
		return "."
	}
	if !utf8.ValidString(path) {
		return "."
	}

	// Remove trailing separators first
	cleanPath := path
	for len(cleanPath) > 1 && (cleanPath[len(cleanPath)-1] == '/' || cleanPath[len(cleanPath)-1] == '\\') {
		cleanPath = cleanPath[:len(cleanPath)-1]
	}

	// Find the last separator (either / or \)
	lastSlash := -1
	for i := len(cleanPath) - 1; i >= 0; i-- {
		if cleanPath[i] == '/' || cleanPath[i] == '\\' {
			lastSlash = i
			break
		}
	}

	if lastSlash == -1 {
		return "."
	}

	if lastSlash == 0 {
		return cleanPath[:1] // Return "/" or "\"
	}

	return cleanPath[:lastSlash]
}

// getPathBase returns the last element of a path
func getPathBase(path string) string {
	if path == "" {
		return "."
	}
	if !utf8.ValidString(path) {
		return "."
	}

	// Find the last separator (either / or \)
	lastSlash := -1
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			lastSlash = i
			break
		}
	}

	if lastSlash == -1 {
		return path
	}

	return path[lastSlash+1:]
}

// getPathExt returns the file extension
func getPathExt(path string) string {
	if !utf8.ValidString(path) {
		return ""
	}
	base := getPathBase(path)

	// Special cases that should return empty extension
	if base == "" || base == "." || base == ".." {
		return ""
	}

	// Find the last dot
	lastDot := strings.LastIndex(base, ".")
	if lastDot == -1 {
		return ""
	}

	// If the dot is at the beginning (hidden file without extension), return empty
	if lastDot == 0 {
		return ""
	}

	return base[lastDot:]
}

// LauncherSpecificity scores how specific a launcher's matching criteria are
// for path. Higher scores indicate more specific matches which should take
// priority. Schemes only count when path uses one of them, so a launcher that
// plays both files and a scheme does not outrank file launchers for files.
func LauncherSpecificity(l *platforms.Launcher, path string) int {
	score := 0
	if launcherSchemeMatches(l, strings.ToLower(path)) {
		score += 1000
	}
	if len(l.Folders) > 0 {
		score += 100
	}
	if l.SystemID != "" {
		score += 10
	}
	return score
}

// mostSpecificLauncher picks the launcher to infer for a path from a non-empty
// list of matches. The highest specificity wins and registration order breaks
// ties, but a launcher known to be missing is only chosen when
// every match is: it still explains what to install.
func mostSpecificLauncher(launchers []platforms.Launcher, path string) (best, bestScore int) {
	best, bestScore = -1, -1
	bestMissing := true
	for i := range launchers {
		missing := LauncherKnownMissing(&launchers[i])
		score := LauncherSpecificity(&launchers[i], path)
		if best == -1 || (bestMissing && !missing) || (bestMissing == missing && score > bestScore) {
			best, bestScore, bestMissing = i, score, missing
		}
	}
	return best, bestScore
}

func folderTrailSystem(path string) (string, bool) {
	segments := strings.Split(filepath.ToSlash(filepath.Clean(filepath.Dir(path))), "/")
	for i := len(segments) - 1; i >= 0; i-- {
		segment := strings.TrimSpace(segments[i])
		if segment == "" || segment == "." {
			continue
		}
		system, err := systemdefs.LookupSystem(segment)
		if err == nil {
			return system.ID, true
		}
	}
	return "", false
}

func launcherHasExtension(launcher *platforms.Launcher, ext string) bool {
	for _, supported := range launcher.Extensions {
		if strings.EqualFold(ext, supported) {
			return true
		}
	}
	return false
}

func guessLauncherFromCandidates(
	path string, launchers []platforms.Launcher,
) (platforms.Launcher, bool) {
	ext := filepath.Ext(path)
	if ext == "" {
		return platforms.Launcher{}, false
	}

	candidates := make([]platforms.Launcher, 0, len(launchers))
	for i := range launchers {
		if launchers[i].SystemID != "" && !launchers[i].ExplicitOnly && launcherHasExtension(&launchers[i], ext) {
			candidates = append(candidates, launchers[i])
		}
	}
	if len(candidates) == 0 {
		return platforms.Launcher{}, false
	}

	if folderSystem, ok := folderTrailSystem(path); ok {
		match := -1
		for i := range candidates {
			if !strings.EqualFold(candidates[i].SystemID, folderSystem) {
				continue
			}
			if match != -1 {
				return platforms.Launcher{}, false
			}
			match = i
		}
		if match != -1 {
			return candidates[match], true
		}
		return platforms.Launcher{}, false
	}

	if len(candidates) != 1 {
		return platforms.Launcher{}, false
	}
	return candidates[0], true
}

// GuessLauncherForPath conservatively infers a launcher when normal folder
// matching fails. A recognized folder alias must identify exactly one matching
// launcher; without one, the extension must match exactly one launcher.
func GuessLauncherForPath(path string) (platforms.Launcher, bool) {
	launcher, ok := guessLauncherFromCandidates(path, GlobalLauncherCache.GetAllLaunchers())
	if ok {
		log.Info().
			Str("path", path).
			Str("launcher", launcher.ID).
			Str("system", launcher.SystemID).
			Msg("guessed launcher from folder trail and file extension")
	}
	return launcher, ok
}

// GuessSystemForPath infers the system of a file no launcher's folders claim,
// such as one on a removable drive. It uses the evidence GuessLauncherForPath
// does: a recognized system folder name in the path, or else an extension
// that only one system's launchers take. It names a system rather than a
// launcher, so a system with several launchers is still recognized and its
// launcher can be chosen the way a ?system= argument chooses one.
func GuessSystemForPath(path string, launchers []platforms.Launcher) (string, bool) {
	ext := filepath.Ext(path)
	if ext == "" {
		return "", false
	}

	systems := make(map[string]struct{})
	for i := range launchers {
		if launchers[i].SystemID != "" && launcherHasExtension(&launchers[i], ext) {
			systems[launchers[i].SystemID] = struct{}{}
		}
	}
	if len(systems) == 0 {
		return "", false
	}

	if folderSystem, ok := folderTrailSystem(path); ok {
		if _, takesExt := systems[folderSystem]; takesExt {
			return folderSystem, true
		}
		return "", false
	}

	if len(systems) != 1 {
		return "", false
	}
	for systemID := range systems {
		return systemID, true
	}
	return "", false
}

// LauncherCanLaunch reports whether a launcher is able to start media itself.
func LauncherCanLaunch(l *platforms.Launcher) bool {
	return l.Launch != nil || l.BuildLaunchCommand != nil
}

// ResolveLaunchableLauncher returns a launcher able to start path. A scan-only
// launcher only widens the media its system indexes, so the system's real
// launcher takes over, keeping any allow list the scan-only entry asked for.
// Every other launcher is returned unchanged.
func ResolveLaunchableLauncher(
	launcher *platforms.Launcher,
	path string,
) (platforms.Launcher, error) {
	if !launcher.ScanOnly {
		return *launcher, nil
	}

	ext := filepath.Ext(path)
	candidates := GlobalLauncherCache.GetAvailableLaunchersBySystem(launcher.SystemID)
	best := -1
	bestScore := -1
	for i := range candidates {
		candidate := &candidates[i]
		if candidate.ScanOnly || candidate.ExplicitOnly || !LauncherCanLaunch(candidate) {
			continue
		}
		// An extension match beats every structural signal: it is the only
		// evidence that this launcher handles this kind of file, rather than
		// merely belonging to the same system.
		score := LauncherSpecificity(candidate, path)
		if ext != "" && launcherHasExtension(candidate, ext) {
			score += 10000
		}
		if score > bestScore {
			best = i
			bestScore = score
		}
	}

	if best == -1 {
		log.Debug().Str("launcher", launcher.ID).Str("system", launcher.SystemID).
			Str("path", path).Msg("no launchable launcher for scan-only launcher's system")
		return platforms.Launcher{}, fmt.Errorf("%w for: %s", ErrNoLauncher, path)
	}

	resolved := candidates[best]
	resolved.AllowListOnly = resolved.AllowListOnly || launcher.AllowListOnly
	log.Debug().Str("scanOnlyLauncher", launcher.ID).Str("launcher", resolved.ID).
		Str("path", path).Msg("resolved scan-only launcher to system launcher")
	return resolved, nil
}

// FindLauncher takes a path and tries to find the best possible match for a
// launcher, taking into account specificity and allowlist restrictions.
func FindLauncher(
	cfg *config.Instance,
	pl platforms.Platform,
	path string,
) (platforms.Launcher, error) {
	launchers := PathToLaunchers(cfg, pl, path)
	var launcher platforms.Launcher
	if len(launchers) == 0 {
		var guessed bool
		launcher, guessed = GuessLauncherForPath(path)
		if !guessed {
			log.Debug().Str("path", path).Int("launchersChecked", len(GlobalLauncherCache.GetAllLaunchers())).
				Msg("no launcher matched path")
			return platforms.Launcher{}, fmt.Errorf("%w for: %s", ErrNoLauncher, path)
		}
	} else {
		best, bestScore := mostSpecificLauncher(launchers, path)
		launcher = launchers[best]
		log.Debug().
			Str("path", path).
			Str("launcher", launcher.ID).
			Int("specificity", bestScore).
			Int("candidates", len(launchers)).
			Msg("selected launcher by specificity")
	}

	launcher, resolveErr := ResolveLaunchableLauncher(&launcher, path)
	if resolveErr != nil {
		return platforms.Launcher{}, resolveErr
	}

	if launcher.AllowListOnly && !cfg.IsLauncherFileAllowed(path) {
		return platforms.Launcher{}, errors.New("file not allowed: " + path)
	}

	return launcher, nil
}

// userDirCache caches the result of HasUserDir to avoid repeated filesystem checks
var (
	userDirCache       string
	userDirCacheExists bool
	userDirOnce        sync.Once
)

// HasUserDir checks if a "user" directory exists next to the Zaparoo binary
// and returns true and the absolute path to it. This directory is used as a
// parent for all platform directories if it exists, for a portable install.
// The result is cached after the first call for better performance.
// This function is safe for concurrent use.
func HasUserDir() (string, bool) {
	userDirOnce.Do(func() {
		exeDir := ""
		envExe := os.Getenv(config.AppEnv)
		var err error

		if envExe != "" {
			exeDir = envExe
		} else {
			exeDir, err = os.Executable()
			if err != nil {
				userDirCacheExists = false
				return
			}
		}

		parent := filepath.Dir(exeDir)
		userDir := filepath.Join(parent, config.UserDir)

		info, err := os.Stat(userDir) //nolint:gosec // G703: userDir built from filepath.Join with constant
		if err != nil {
			userDirCacheExists = false
			return
		}
		if !info.IsDir() {
			userDirCacheExists = false
			return
		}

		// Cache the result
		userDirCache = userDir
		userDirCacheExists = true
	})

	return userDirCache, userDirCacheExists
}

func ConfigDir(pl platforms.Platform) string {
	settings := pl.Settings()
	return resolvePlatformDir(settings.HostManagedPaths, settings.ConfigDir, HasUserDir)
}

func DataDir(pl platforms.Platform) string {
	settings := pl.Settings()
	return resolvePlatformDir(settings.HostManagedPaths, settings.DataDir, HasUserDir)
}

func resolvePlatformDir(hostManaged bool, configured string, portable func() (string, bool)) string {
	if hostManaged {
		return configured
	}
	if path, ok := portable(); ok {
		return path
	}
	return configured
}

var ReURI = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*)://(.+)$`)

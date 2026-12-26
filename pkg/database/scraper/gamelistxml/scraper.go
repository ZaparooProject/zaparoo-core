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

// Package gamelistxml implements a scraper that reads EmulationStation
// gamelist.xml files to enrich the Zaparoo MediaDB with developer, publisher,
// genre, rating, year, artwork paths, and descriptions.
package gamelistxml

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/perfmetrics"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/ssgenre"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esmedia"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// GamelistRecord is one matched gamelist.xml entry, bundled with the filesystem
// root path and the DB identifiers of the matched MediaTitle and one of its
// Media rows (used as the sentinel write target).
type GamelistRecord struct {
	MediaDirsByRoot      []map[string]string
	SourceDirectory      string
	SystemRootPath       string
	ROMRootPath          string
	AssetRootPath        string
	MatchKind            gamelistMatchKind
	Game                 esapi.Game
	MatchedMediaDBID     int64
	MatchedTitleDBID     int64
	MediaLevelWriteSafe  bool
	RequireExistingImage bool
}

type gamelistMatchKind string

const (
	gamelistMatchSlugPath     gamelistMatchKind = "slug_path"
	gamelistMatchSlugOnly     gamelistMatchKind = "slug_only"
	gamelistMatchSlugConflict gamelistMatchKind = "slug_conflict"
	gamelistMatchPathOnly     gamelistMatchKind = "path_only"
	gamelistMatchArcadeSet    gamelistMatchKind = "arcade_setname"
	gamelistMatchSource       gamelistMatchKind = "source_directory"
)

type slugMediaSelection struct {
	matchKind      gamelistMatchKind
	key            string
	media          database.Media
	mediaLevelSafe bool
}

// errRunEnded stops a wait whose run ended while reporting its last writes.
var errRunEnded = errors.New("scrape run ended")

// GamelistXMLScraper loads and maps EmulationStation gamelist.xml records.
// Use [NewPlatformScraper] to obtain a configured [platforms.Scraper].
type GamelistXMLScraper struct {
	db database.MediaDBI
	fs afero.Fs
	// clock times how long queued records wait for their batch; nil is the
	// real clock.
	clock clockwork.Clock
	cfg   *config.Instance
	scope *database.ScrapeScope
	// dataDir resolves a relative custom_path.
	dataDir string
	// unmapped collects the source values this run had no tag mapping for.
	unmapped           scraper.UnmappedValues
	externalAssetRoots []string
	gamelistDirs       []string
	maxGamelistBytes   int64
	matchArcadeSets    bool
	// skipArt leaves images, videos and manuals out of MapToDB, sparing
	// the file lookups a metadata-only run has no use for.
	skipArt bool
	// progressInterval overrides how often the record loop reports progress;
	// zero means scrapeProgressInterval. Tests shorten it to report every
	// record.
	progressInterval time.Duration
}

// now is the time on the scraper's clock, the real one unless a test set it.
func (g *GamelistXMLScraper) now() time.Time {
	if g.clock != nil {
		return g.clock.Now()
	}
	return time.Now()
}

func (g *GamelistXMLScraper) recordProgressInterval() time.Duration {
	if g.progressInterval > 0 {
		return g.progressInterval
	}
	return scrapeProgressInterval
}

// maxGamelistFileBytes is the size limit for one gamelist.xml on this
// platform. A zero field means the limit was not resolved from a platform, so
// the default applies.
func (g *GamelistXMLScraper) maxGamelistFileBytes() int64 {
	if g.maxGamelistBytes <= 0 {
		return esapi.MaxGameListXMLSize
	}
	return g.maxGamelistBytes
}

// maxGamelistBytesForPlatform keeps memory-constrained platforms on the
// smaller limit. Their scrape holds every decoded entry for the run, so a list
// sized for a desktop would cost more memory than the device has.
func maxGamelistBytesForPlatform(pl platforms.Platform) int64 {
	if pl != nil && pl.Settings().ResourceConstrained {
		return esapi.MaxGameListXMLSizeConstrained
	}
	return esapi.MaxGameListXMLSize
}

type companionStats struct {
	WriteStats             scrapeWriteStats
	Processed              int
	Matched                int
	Skipped                int
	MissingTitleSlugs      int
	MissingTitleMedia      int
	AmbiguousFilenames     int
	UnmatchedFilenames     int
	UniqueTitleWrites      int
	DuplicateTitles        int
	ConflictingTitleWrites int
	ConflictingChildSlugs  int
}

type scrapeWriteStats struct {
	UniqueTitleDBIDs map[int64]struct{}
	TotalDuration    time.Duration
	MaxDuration      time.Duration
	TitleTags        int
	MediaTags        int
	TitleProps       int
	MediaProps       int
	Sentinels        int
	Writes           int
	Batches          int
	BatchFallbacks   int
}

func (s *scrapeWriteStats) recordWrite(target database.ScrapeWriteTarget, duration time.Duration) {
	s.recordDuration(duration)
	s.recordTarget(target)
}

func (s *scrapeWriteStats) recordBatch(targets []database.ScrapeWriteTarget, duration time.Duration) {
	s.Batches++
	s.recordDuration(duration)
	for _, target := range targets {
		s.recordTarget(target)
	}
}

func (s *scrapeWriteStats) recordDuration(duration time.Duration) {
	if duration <= 0 {
		return
	}
	s.TotalDuration += duration
	if duration > s.MaxDuration {
		s.MaxDuration = duration
	}
}

func (s *scrapeWriteStats) recordTarget(target database.ScrapeWriteTarget) {
	s.Writes++
	s.Sentinels++
	if target.Write == nil {
		return
	}
	s.MediaTags += len(target.Write.MediaTags)
	s.TitleTags += len(target.Write.TitleTags)
	s.MediaProps += len(target.Write.MediaProps)
	s.TitleProps += len(target.Write.TitleProps)
	if s.UniqueTitleDBIDs != nil {
		s.UniqueTitleDBIDs[target.MediaTitleDBID] = struct{}{}
	}
}

func (s *scrapeWriteStats) averageDuration() time.Duration {
	if s.Writes == 0 {
		return 0
	}
	return s.TotalDuration / time.Duration(s.Writes)
}

type loadRecordIndexes struct {
	TitlesBySlug     map[string]database.MediaTitle
	AllTitlesBySlug  map[string]database.MediaTitle
	MediaByPathFold  map[string]database.Media
	MediaByTitleDBID map[int64][]database.Media
	MediaByFilename  map[string][]database.Media
	ArcadeBySetName  map[string][]database.Media
	// Containers resolves directory paths to the single media row they collapse
	// to, matching what browse shows for the same folder. It is built over every
	// indexed row, including already-scraped ones, because a directory holding
	// nested media is not a container regardless of scrape state.
	Containers scraper.ContainerResolver
	Scoped     bool
}

// plannedIndexes is what a planned load knows beyond the indexes it built.
type plannedIndexes struct {
	// Sources are the system's indexed media sources, already read.
	Sources []database.MediaSource
	// UnretainedMedia counts unscraped rows left out because no lookup can
	// reach them. They still count toward the system's candidates.
	UnretainedMedia int
	Stats           plannedLoadStats
}

func (p *plannedIndexes) unretainedMedia() int {
	if p == nil {
		return 0
	}
	return p.UnretainedMedia
}

func (g *GamelistXMLScraper) filesystem() afero.Fs {
	if g == nil || g.fs == nil {
		return afero.NewOsFs()
	}
	return g.fs
}

func externalAssetRootsForPlatform(cfg *config.Instance, pl platforms.Platform) []string {
	if pl == nil {
		return nil
	}
	switch pl.ID() {
	case ids.Mister, ids.Mistex:
		return pl.RootDirs(cfg)
	default:
		return nil
	}
}

// Option adjusts a scraper built by [NewPlatformScraper].
type Option func(*GamelistXMLScraper)

// WithGamelistDirs adds folders that hold one <system folder>/gamelist.xml
// per system, checked in order when a ROM folder has no gamelist.xml of its
// own. This is EmulationStation's fallback; RetroPie keeps its lists in
// ~/.emulationstation/gamelists. Absolute and ~/ asset paths may point
// anywhere under each folder's parent, where ES keeps downloaded media.
func WithGamelistDirs(dirs ...string) Option {
	return func(g *GamelistXMLScraper) {
		for _, dir := range dirs {
			dir = filepath.Clean(dir)
			g.gamelistDirs = append(g.gamelistDirs, dir)
			g.externalAssetRoots = append(g.externalAssetRoots, filepath.Dir(dir))
		}
	}
}

// NewPlatformScraper returns a [platforms.Scraper] backed by EmulationStation
// gamelist.xml files. Systems are resolved at scrape time from the platform
// and media database; no state is captured at construction.
func NewPlatformScraper(options ...Option) platforms.Scraper {
	return platforms.Scraper{
		ID:                 "gamelist.xml",
		Name:               "ES gamelist.xml",
		SupportedSystemIDs: []string{},
		SupportsSkipImages: true,
		Scrape: func(
			ctx context.Context,
			cfg *config.Instance,
			pl platforms.Platform,
			fs afero.Fs,
			db *database.Database,
			opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			systems, err := resolveSystemsFromPlatform(ctx, cfg, pl, fs, db.MediaDB, opts.SystemIDs())
			if err != nil {
				return fmt.Errorf("gamelistxml: resolve systems: %w", err)
			}
			s := &GamelistXMLScraper{
				db:                 db.MediaDB,
				fs:                 fs,
				cfg:                cfg,
				scope:              opts.Scope,
				dataDir:            helpers.DataDir(pl),
				externalAssetRoots: externalAssetRootsForPlatform(cfg, pl),
				maxGamelistBytes:   maxGamelistBytesForPlatform(pl),
				matchArcadeSets:    arcadeSetMatchingEnabled(pl),
				skipArt:            opts.SkipImages,
			}
			for _, option := range options {
				option(s)
			}
			go s.scrapeLoop(ctx, opts, systems, db.MediaDB, ch)
			return nil
		},
	}
}

func orderedScrapeSystemIDs(indexed, requested []string) []string {
	indexedSet := make(map[string]struct{}, len(indexed))
	for _, id := range indexed {
		indexedSet[id] = struct{}{}
	}

	candidateIDs := indexed
	if len(requested) > 0 {
		candidateIDs = requested
	}

	seen := make(map[string]struct{}, len(candidateIDs))
	ordered := make([]string, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		if _, ok := indexedSet[id]; !ok {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ordered = append(ordered, id)
	}
	return ordered
}

// arcadeSetMatchingEnabled reports whether set-name matching applies. It reads
// MRA descriptors off the scrape path, so it is limited to the platforms that
// index `_Arcade` in the first place.
func arcadeSetMatchingEnabled(pl platforms.Platform) bool {
	return pl.ID() == ids.Mister || pl.ID() == ids.Mistex
}

// customBundleExists reports whether a per-system metadata bundle is installed
// for systemID. It is only consulted for systems whose launchers scan no
// folders, so an ordinary scrape pays one stat at most per such system.
func customBundleExists(fs afero.Fs, customBase, systemID string) bool {
	if customBase == "" {
		return false
	}
	exists, err := afero.Exists(fs, filepath.Join(customBase, systemID, "gamelist.xml"))
	return err == nil && exists
}

// resolveSystemsFromPlatform builds the list of ScrapeSystem values by
// querying the indexed systems from mdb, looking up their definitions, and
// resolving ROM root paths via the platform launcher configuration.
func resolveSystemsFromPlatform(
	ctx context.Context,
	cfg *config.Instance,
	pl platforms.Platform,
	fs afero.Fs,
	mdb database.MediaDBI,
	systemIDs []string,
) ([]scraper.ScrapeSystem, error) {
	indexed, err := mdb.IndexedSystems()
	if err != nil {
		return nil, fmt.Errorf("resolveSystemsFromPlatform: list indexed systems: %w", err)
	}

	wantedIDs := orderedScrapeSystemIDs(indexed, systemIDs)

	dbSystems := make(map[string]database.System, len(wantedIDs))
	sysDefs := make([]systemdefs.System, 0, len(wantedIDs))
	for _, sysID := range wantedIDs {
		sys, err := mdb.FindSystemBySystemID(sysID)
		if err != nil {
			return nil, fmt.Errorf("resolveSystemsFromPlatform: look up system %q: %w", sysID, err)
		}
		systemDef, err := systemdefs.GetSystem(sysID)
		if err != nil {
			log.Debug().Err(err).Str("system", sysID).
				Msg("resolveSystemsFromPlatform: unknown system definition, skipping")
			continue
		}
		dbSystems[sysID] = sys
		sysDefs = append(sysDefs, *systemDef)
	}

	pathsBySystem := make(map[string][]string, len(sysDefs))
	systemPaths := mediascanner.GetSystemPaths(ctx, cfg, pl, pl.RootDirs(cfg), sysDefs)
	for i := range systemPaths {
		pathResult := &systemPaths[i]
		pathsBySystem[pathResult.System.ID] = append(pathsBySystem[pathResult.System.ID], pathResult.Path)
	}
	launchers := pl.Launchers(cfg)
	extsBySystem := indexedExtensionsBySystem(launchers)
	virtualSystems := virtualLauncherSystems(launchers)

	customBase := cfg.ScraperGamelistXMLCustomPath()
	if customBase != "" {
		customBase = cfg.ScraperGamelistXMLCustomDir(helpers.DataDir(pl))
	}
	result := make([]scraper.ScrapeSystem, 0, len(sysDefs))
	for _, sys := range sysDefs {
		romPaths := pathsBySystem[sys.ID]
		sourceRoots, sourceErr := mdb.GetMediaSourceRoots(ctx, sys.ID)
		if sourceErr != nil {
			return nil, fmt.Errorf("resolve indexed media source roots for %s: %w", sys.ID, sourceErr)
		}
		for _, root := range sourceRoots {
			if !slices.Contains(romPaths, root) {
				romPaths = append(romPaths, root)
			}
		}
		if len(romPaths) == 0 && !customBundleExists(fs, customBase, sys.ID) {
			// A system indexed by a launcher with no scan folders of its own,
			// such as the granular MiSTer arcade systems, still has media rows
			// worth enriching from a custom bundle.
			if _, virtual := virtualSystems[sys.ID]; virtual {
				log.Warn().Str("system", sys.ID).
					Msg("virtual media has no indexed metadata sources; reindex this system before scraping")
			} else {
				log.Debug().Str("system", sys.ID).
					Msg("resolveSystemsFromPlatform: no launcher paths found, skipping")
			}
			continue
		}
		result = append(result, scraper.ScrapeSystem{
			DBID:       dbSystems[sys.ID].DBID,
			ID:         sys.ID,
			ROMPaths:   romPaths,
			Extensions: extsBySystem[sys.ID],
		})
	}
	return result, nil
}

func virtualLauncherSystems(launchers []platforms.Launcher) map[string]struct{} {
	result := make(map[string]struct{})
	for i := range launchers {
		if launchers[i].SystemID != "" && len(launchers[i].Schemes) > 0 {
			result[launchers[i].SystemID] = struct{}{}
		}
	}
	return result
}

// indexedExtensionsBySystem collects, per system, the extensions its launchers
// accept. A launcher with a Test function can accept a file its extension list
// does not name, so any such launcher makes the system's set unknown and the
// entry is left out rather than reported as a partial list.
func indexedExtensionsBySystem(launchers []platforms.Launcher) map[string][]string {
	unknown := make(map[string]struct{})
	seen := make(map[string]map[string]struct{})
	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SystemID == "" {
			continue
		}
		if launcher.Test != nil {
			unknown[launcher.SystemID] = struct{}{}
			continue
		}
		for _, ext := range launcher.Extensions {
			normalized := strings.ToLower(ext)
			if normalized == "" {
				continue
			}
			if seen[launcher.SystemID] == nil {
				seen[launcher.SystemID] = make(map[string]struct{})
			}
			seen[launcher.SystemID][normalized] = struct{}{}
		}
	}

	result := make(map[string][]string, len(seen))
	for systemID, exts := range seen {
		if _, skip := unknown[systemID]; skip {
			continue
		}
		ordered := make([]string, 0, len(exts))
		for ext := range exts {
			ordered = append(ordered, ext)
		}
		slices.Sort(ordered)
		result[systemID] = ordered
	}
	return result
}

type parsedGamelistFile struct {
	RootPath      string
	AssetRootPath string
	GamelistPath  string
	Games         []esapi.Game
	Folders       []esapi.Folder
	// keys, when set, holds each game's resolved path and slug as
	// buildLookupPlan computed them, so matching does not repeat the work.
	keys []entryKeys
	// companionDropped counts companion games dropCompanionGames removed.
	companionDropped     int
	RequireExistingImage bool
}

// entryKeys is one gamelist game's resolved ROM path, the root that holds it
// and, for a regular entry with a path, its title slug.
type entryKeys struct {
	resolved string
	romRoot  string
	// key is pathFoldKey(resolved).
	key  string
	slug string
}

// gameKeys resolves game i of file, from the plan's cache when there is one.
func (f *parsedGamelistFile) gameKeys(i int, system *scraper.ScrapeSystem) (resolved, romRoot string) {
	if len(f.keys) > i {
		return f.keys[i].resolved, f.keys[i].romRoot
	}
	return resolveGamelistROMPath(f.Games[i].Path, f.RootPath, system.ROMPaths)
}

type parsedGamelistSystem struct {
	Files []parsedGamelistFile
	// SourceErrors holds gamelist files that exist but could not be loaded.
	SourceErrors []*scraper.SourceError
}

// dropCompanionGames removes every companion game from the parsed files,
// keeping keys aligned. The kept games move to exactly sized slices so the
// originals can be collected.
func (p *parsedGamelistSystem) dropCompanionGames() {
	for fi := range p.Files {
		file := &p.Files[fi]
		kept := 0
		for i := range file.Games {
			if !isCompanionGame(&file.Games[i]) {
				kept++
			}
		}
		if kept == len(file.Games) {
			continue
		}
		games := make([]esapi.Game, 0, kept)
		var keys []entryKeys
		if file.keys != nil {
			keys = make([]entryKeys, 0, kept)
		}
		for i := range file.Games {
			if isCompanionGame(&file.Games[i]) {
				continue
			}
			games = append(games, file.Games[i])
			if keys != nil {
				keys = append(keys, file.keys[i])
			}
		}
		file.companionDropped += len(file.Games) - kept
		file.Games, file.keys = games, keys
	}
}

// findGamelist returns the gamelist EmulationStation reads for a ROM folder:
// its own gamelist.xml, else the first one in the configured gamelist dirs.
func (g *GamelistXMLScraper) findGamelist(rootPath string) (path string, found bool, err error) {
	candidates := make([]string, 0, 1+len(g.gamelistDirs))
	candidates = append(candidates, filepath.Join(rootPath, "gamelist.xml"))
	for _, dir := range g.gamelistDirs {
		candidates = append(candidates, filepath.Join(dir, filepath.Base(rootPath), "gamelist.xml"))
	}
	for _, candidate := range candidates {
		exists, existsErr := afero.Exists(g.filesystem(), candidate)
		if existsErr != nil {
			return candidate, false, fmt.Errorf("checking for gamelist %s: %w", candidate, existsErr)
		}
		if exists {
			return candidate, true, nil
		}
	}
	return candidates[0], false, nil
}

func (g *GamelistXMLScraper) loadParsedGamelistSystem(
	ctx context.Context,
	system scraper.ScrapeSystem,
) (parsedGamelistSystem, error) {
	var parsed parsedGamelistSystem
	for _, rootPath := range system.ROMPaths {
		select {
		case <-ctx.Done():
			return parsed, ctx.Err()
		default:
		}

		gamelistPath, exists, statErr := g.findGamelist(rootPath)
		if statErr != nil {
			log.Warn().Err(statErr).Str("path", gamelistPath).Msg("gamelistxml: failed to stat gamelist.xml, skipping")
			parsed.SourceErrors = append(parsed.SourceErrors, &scraper.SourceError{Path: gamelistPath, Err: statErr})
			continue
		}
		if !exists {
			continue
		}

		gl, err := esapi.ReadGameListXMLLimitFSContext(ctx, g.filesystem(), gamelistPath, g.maxGamelistFileBytes())
		if ctxErr := ctx.Err(); ctxErr != nil {
			return parsed, ctxErr
		}
		if err != nil {
			log.Warn().Err(err).Str("path", gamelistPath).Msg("gamelistxml: failed to read gamelist.xml, skipping")
			parsed.SourceErrors = append(parsed.SourceErrors, &scraper.SourceError{Path: gamelistPath, Err: err})
			continue
		}

		log.Info().
			Str("path", gamelistPath).
			Int("entries", len(gl.Games)).
			Int("folder_entries", len(gl.Folders)).
			Int("skipped_entries", gl.Skipped).
			Msg("gamelistxml: loaded gamelist.xml")
		parsed.Files = append(parsed.Files, parsedGamelistFile{
			RootPath:     rootPath,
			GamelistPath: gamelistPath,
			Games:        gl.Games,
			Folders:      gl.Folders,
		})
	}

	select {
	case <-ctx.Done():
		return parsed, ctx.Err()
	default:
	}
	customFile, ok, customErr := g.loadCustomGamelistFile(ctx, system)
	if err := ctx.Err(); err != nil {
		return parsed, err
	}
	if customErr != nil {
		parsed.SourceErrors = append(parsed.SourceErrors, customErr)
	}
	if ok {
		parsed.Files = append(parsed.Files, customFile)
	}

	if g.matchArcadeSets {
		mameFiles, mameErrs := g.loadMameGamelistFiles(ctx, system)
		if err := ctx.Err(); err != nil {
			return parsed, err
		}
		parsed.SourceErrors = append(parsed.SourceErrors, mameErrs...)
		parsed.Files = append(parsed.Files, mameFiles...)
	}
	return parsed, nil
}

// loadCustomGamelistFile loads the optional per-system metadata bundle. ROM
// paths remain relative to the system's first ROM root, while asset paths are
// relative to the bundle's system directory. Bundle image references are
// treated as optional and only mapped when their files currently exist.
func (g *GamelistXMLScraper) loadCustomGamelistFile(
	ctx context.Context, system scraper.ScrapeSystem,
) (parsedGamelistFile, bool, *scraper.SourceError) {
	customBase := g.cfg.ScraperGamelistXMLCustomDir(g.dataDir)
	if customBase == "" {
		return parsedGamelistFile{}, false, nil
	}

	customSystemDir := filepath.Join(customBase, system.ID)
	gamelistPath := filepath.Join(customSystemDir, "gamelist.xml")
	exists, statErr := afero.Exists(g.filesystem(), gamelistPath)
	if statErr != nil {
		log.Warn().Err(statErr).Str("path", gamelistPath).
			Msg("gamelistxml: failed to stat custom gamelist.xml, skipping")
		return parsedGamelistFile{}, false, &scraper.SourceError{Path: gamelistPath, Err: statErr}
	}
	if !exists {
		return parsedGamelistFile{}, false, nil
	}

	gl, err := esapi.ReadGameListXMLLimitFSContext(ctx, g.filesystem(), gamelistPath, g.maxGamelistFileBytes())
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// Not a broken bundle: the caller checks the context next and
		// reports the cancellation.
		return parsedGamelistFile{}, false, nil
	}
	if err != nil {
		log.Warn().Err(err).Str("path", gamelistPath).
			Msg("gamelistxml: failed to read custom gamelist.xml, skipping")
		return parsedGamelistFile{}, false, &scraper.SourceError{Path: gamelistPath, Err: err}
	}

	rootPath := customSystemDir
	if len(system.ROMPaths) > 0 {
		rootPath = system.ROMPaths[0]
	}
	log.Info().
		Str("path", gamelistPath).
		Int("entries", len(gl.Games)).
		Int("folder_entries", len(gl.Folders)).
		Int("skipped_entries", gl.Skipped).
		Msg("gamelistxml: loaded custom gamelist.xml")
	return parsedGamelistFile{
		RootPath:             rootPath,
		AssetRootPath:        customSystemDir,
		GamelistPath:         gamelistPath,
		Games:                gl.Games,
		Folders:              gl.Folders,
		RequireExistingImage: true,
	}, true, nil
}

// loadMameGamelistFiles auto-discovers MiSTer Companion ZapScraper's Arcade
// output: a gamelist.xml written to games/mame beside each configured
// _Arcade root, rather than into _Arcade itself. Its game paths name MAME
// ZIPs, which never resolve under _Arcade (Core indexes .mra descriptors
// there, not ROMs), so these files are only useful through the MRA set-name
// fallback in loadRecordsFromParsed — the same fallback already used for
// foreign or sibling ROM paths in an ordinary or custom-bundle gamelist.
// Image references are treated as optional, like a custom bundle's, since
// Core does not control when ZapScraper last wrote this file.
func (g *GamelistXMLScraper) loadMameGamelistFiles(
	ctx context.Context, system scraper.ScrapeSystem,
) ([]parsedGamelistFile, []*scraper.SourceError) {
	var files []parsedGamelistFile
	var sourceErrors []*scraper.SourceError
	for _, mameDir := range mameGamelistDirs(system.ROMPaths) {
		select {
		case <-ctx.Done():
			return files, sourceErrors
		default:
		}

		gamelistPath := filepath.Join(mameDir, "gamelist.xml")
		exists, statErr := afero.Exists(g.filesystem(), gamelistPath)
		if statErr != nil {
			log.Warn().Err(statErr).Str("path", gamelistPath).
				Msg("gamelistxml: failed to stat games/mame gamelist.xml, skipping")
			sourceErrors = append(sourceErrors, &scraper.SourceError{Path: gamelistPath, Err: statErr})
			continue
		}
		if !exists {
			continue
		}

		gl, err := esapi.ReadGameListXMLLimitFSContext(ctx, g.filesystem(), gamelistPath, g.maxGamelistFileBytes())
		if ctxErr := ctx.Err(); ctxErr != nil {
			return files, sourceErrors
		}
		if err != nil {
			log.Warn().Err(err).Str("path", gamelistPath).
				Msg("gamelistxml: failed to read games/mame gamelist.xml, skipping")
			sourceErrors = append(sourceErrors, &scraper.SourceError{Path: gamelistPath, Err: err})
			continue
		}

		log.Info().
			Str("path", gamelistPath).
			Int("entries", len(gl.Games)).
			Int("folder_entries", len(gl.Folders)).
			Int("skipped_entries", gl.Skipped).
			Msg("gamelistxml: loaded games/mame gamelist.xml")
		files = append(files, parsedGamelistFile{
			RootPath:             mameDir,
			AssetRootPath:        mameDir,
			GamelistPath:         gamelistPath,
			Games:                gl.Games,
			Folders:              gl.Folders,
			RequireExistingImage: true,
		})
	}
	return files, sourceErrors
}

// LoadRecords iterates gamelist.xml files found under each ROM root path for
// the given system. It prefers the original slug/title match, uses the XML path
// to select the concrete Media row for that title when possible, and falls back
// to path-only matching for records whose slug is not indexed.
func (g *GamelistXMLScraper) LoadRecords(
	ctx context.Context,
	system scraper.ScrapeSystem,
	indexes loadRecordIndexes,
) ([]*GamelistRecord, error) {
	parsed, err := g.loadParsedGamelistSystem(ctx, system)
	if err != nil {
		return nil, err
	}
	return g.loadRecordsFromParsed(ctx, system, indexes, parsed, nil)
}

// arcadeSetOutranks reports whether a MiSTer arcade set name is better evidence
// for a media row than the record already holding it. It beats a title guess
// and nothing else: a path match, a slug match the entry's own path confirmed,
// and another set name all named the row directly. Without this, the clone
// entries in an arcade gamelist, which routinely share one display name, take
// the canonical MRA from the entry that identified it exactly and then write
// less to it than that entry would have.
func arcadeSetOutranks(record *GamelistRecord) bool {
	return record.MatchKind == gamelistMatchSlugOnly || record.MatchKind == gamelistMatchSlugConflict
}

// loadRecordsFromParsed pairs every gamelist <game> and <folder> entry with the
// media row it should write to. An entry that names the row directly wins it:
// an indexed path, the container a directory entry collapses to, or a slug
// whose own path agrees. A MiSTer arcade set name comes next, and a title slug
// alone last. Each row is claimed once, and set-name records are held back
// until every file has been walked, so neither of those two rankings depends
// on the order the entries happen to appear in.
//
// planned is nil unless indexes came from loadPlannedIndexes.
func (g *GamelistXMLScraper) loadRecordsFromParsed(
	ctx context.Context,
	system scraper.ScrapeSystem,
	indexes loadRecordIndexes,
	parsed parsedGamelistSystem,
	planned *plannedIndexes,
) ([]*GamelistRecord, error) {
	var records []*GamelistRecord
	var arcadeRecords []*GamelistRecord
	mediaDirsByRoot := g.orderedMediaDirsForSystem(system)
	var indexedSources []database.MediaSource
	if planned != nil {
		indexedSources = planned.Sources
	} else if g.db != nil {
		var err error
		indexedSources, err = g.db.GetMediaSourcesForScrape(ctx, system.ID, g.scope)
		if err != nil {
			return nil, fmt.Errorf("load indexed media sources for %s: %w", system.ID, err)
		}
	}
	var sourceRecords *sourceRecordIndex
	if len(indexedSources) > 0 {
		sources := scraper.NewSourceIndex(indexedSources)
		sourceRecords = &sourceRecordIndex{sources: sources, dirs: make(map[string]map[string]string)}
		for i, root := range system.ROMPaths {
			sourceRecords.dirs[root] = mediaDirsByRoot[i]
		}
		indexes.MediaByTitleDBID = withoutSourceTitleMatches(indexes.MediaByTitleDBID, sources)
	}
	candidateMedia := len(indexes.MediaByPathFold) + planned.unretainedMedia()
	candidateTitles := len(indexes.TitlesBySlug)
	var gamelistFiles, gamelistEntries, companionEntriesSkipped, invalidPaths int
	var slugMatches, slugPathSelections, slugFirstMediaFallbacks, pathOnlyFallbacks, unmatchedRecords int
	var containerPathResolutions, folderEntries, folderMatches, folderUnmatched int
	var arcadeSetsUnresolved, arcadeSetsSuperseded int
	var sourceParentEntries, sourceInheritedMatches, sourceGroupEntries, sourceGroupMatches int
	var parentEntries, groupEntries []folderEntry

outer:
	for fi := range parsed.Files {
		file := &parsed.Files[fi]
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		fileMediaDirsByRoot := mediaDirsByRoot
		if file.AssetRootPath != "" {
			fileMediaDirsByRoot = make([]map[string]string, 0, len(mediaDirsByRoot)+1)
			fileMediaDirsByRoot = append(fileMediaDirsByRoot, statMediaDirsFS(g.filesystem(), file.AssetRootPath))
			fileMediaDirsByRoot = append(fileMediaDirsByRoot, mediaDirsByRoot...)
			if sourceRecords != nil {
				sourceRecords.dirs[file.AssetRootPath] = fileMediaDirsByRoot[0]
			}
		}
		gamelistFiles++
		gamelistEntries += len(file.Games) + file.companionDropped
		companionEntriesSkipped += file.companionDropped
		folderEntries += len(file.Folders)

		for i := range file.Games {
			game := &file.Games[i]
			if isCompanionGame(game) {
				companionEntriesSkipped++
				continue
			}

			resolved, romRoot := file.gameKeys(i, &system)
			holdsSources := sourceRecords.hasChildren(resolved)
			if holdsSources {
				parentEntries = append(parentEntries, folderEntry{file: file, directory: resolved, game: *game})
			}
			if record := g.matchSourceRecord(indexes, sourceRecords, file, game, resolved); record != nil {
				records = append(records, record)
				continue
			}
			if sourceRecords.isGroup(resolved) {
				groupEntries = append(groupEntries, folderEntry{file: file, directory: resolved, game: *game})
				continue
			}
			if holdsSources {
				continue
			}
			var pathMedia database.Media
			var matchedPathKey string
			var pathOK bool
			if resolved != "" {
				pathMedia, matchedPathKey, pathOK = g.canonicalMediaForResolvedPath(
					indexes, resolved, entryFoldKey(file, i, resolved))
				if !pathOK {
					// ES-DE writes <game> entries whose path is a directory when the
					// folder name carries a ROM extension, so a disc folder reads as
					// one game. Resolve those through the same container rule browse
					// uses, otherwise the entry falls back to a slug-only match and
					// its artwork is dropped as unsafe for media scope.
					pathMedia, matchedPathKey, pathOK = containerMediaForDir(indexes, resolved)
					if pathOK {
						containerPathResolutions++
					}
				}
			}
			if !pathOK {
				if media, known := arcadeMediaForSet(indexes, game.Path); known {
					if media.DBID == 0 {
						// The set exists but has no single writable row, so the
						// entry is dropped rather than guessed at by title.
						arcadeSetsUnresolved++
						unmatchedRecords++
						continue
					}
					arcadeRecords = append(arcadeRecords, &GamelistRecord{
						SystemRootPath: file.RootPath, ROMRootPath: romRoot, AssetRootPath: file.AssetRootPath,
						MediaDirsByRoot: fileMediaDirsByRoot, Game: *game,
						MatchKind: gamelistMatchArcadeSet, MatchedTitleDBID: media.MediaTitleDBID,
						MatchedMediaDBID: media.DBID, MediaLevelWriteSafe: true,
						RequireExistingImage: file.RequireExistingImage,
					})
					continue
				}
			}
			if resolved == "" {
				invalidPaths++
				continue
			}

			slug := entrySlug(g.cfg, file, i, &system, resolved)

			// main resolves the path above, before the arcade-set fallback, so
			// only the scoped guard belongs here: a scoped run must not fall
			// through to the slug match, which reaches across the system.
			if indexes.Scoped && !pathOK {
				continue
			}

			title, titleOK := indexes.TitlesBySlug[slug]
			if indexes.Scoped && title.DBID != pathMedia.MediaTitleDBID {
				titleOK = false
			}
			switch {
			case titleOK:
				if pathOK && pathMedia.MediaTitleDBID == title.DBID {
					slugMatches++
					slugPathSelections++
					records = append(records, &GamelistRecord{
						SystemRootPath:       file.RootPath,
						ROMRootPath:          romRoot,
						AssetRootPath:        file.AssetRootPath,
						MediaDirsByRoot:      fileMediaDirsByRoot,
						Game:                 *game,
						MatchKind:            gamelistMatchSlugPath,
						MatchedTitleDBID:     title.DBID,
						MatchedMediaDBID:     pathMedia.DBID,
						MediaLevelWriteSafe:  true,
						RequireExistingImage: file.RequireExistingImage,
					})
					delete(indexes.MediaByPathFold, matchedPathKey)
					continue
				}

				selection := selectMediaForSlugMatch(
					indexes, title.DBID, resolved, entryFoldKey(file, i, resolved), system.Extensions)
				if selection.media.DBID == 0 {
					log.Debug().
						Str("system", system.ID).
						Str("slug", slug).
						Int64("mediaTitleDBID", title.DBID).
						Msg("gamelistxml: slug matched title but no compatible media row found, skipping")
					unmatchedRecords++
					if len(indexes.MediaByTitleDBID[title.DBID]) == 0 {
						delete(indexes.TitlesBySlug, slug)
					}
					continue
				}

				slugMatches++
				mediaLevelWriteSafe := false
				if selection.key != "" && selection.matchKind == gamelistMatchSlugPath {
					slugPathSelections++
					mediaLevelWriteSafe = true
					delete(indexes.MediaByPathFold, selection.key)
				} else {
					slugFirstMediaFallbacks++
					mediaLevelWriteSafe = selection.mediaLevelSafe
				}
				records = append(records, &GamelistRecord{
					SystemRootPath:       file.RootPath,
					ROMRootPath:          romRoot,
					AssetRootPath:        file.AssetRootPath,
					MediaDirsByRoot:      fileMediaDirsByRoot,
					Game:                 *game,
					MatchKind:            selection.matchKind,
					MatchedTitleDBID:     title.DBID,
					MatchedMediaDBID:     selection.media.DBID,
					MediaLevelWriteSafe:  mediaLevelWriteSafe,
					RequireExistingImage: file.RequireExistingImage,
				})
				delete(indexes.TitlesBySlug, slug)
			case pathOK:
				pathOnlyFallbacks++
				log.Debug().
					Str("system", system.ID).
					Str("path", game.Path).
					Str("resolved", resolved).
					Str("name", game.Name).
					Str("slug", slug).
					Int64("mediaDBID", pathMedia.DBID).
					Int64("mediaTitleDBID", pathMedia.MediaTitleDBID).
					Msg("gamelistxml: path-only fallback matched record")
				records = append(records, &GamelistRecord{
					SystemRootPath:       file.RootPath,
					ROMRootPath:          romRoot,
					AssetRootPath:        file.AssetRootPath,
					MediaDirsByRoot:      fileMediaDirsByRoot,
					Game:                 *game,
					MatchKind:            gamelistMatchPathOnly,
					MatchedTitleDBID:     pathMedia.MediaTitleDBID,
					MatchedMediaDBID:     pathMedia.DBID,
					MediaLevelWriteSafe:  true,
					RequireExistingImage: file.RequireExistingImage,
				})
				delete(indexes.MediaByPathFold, matchedPathKey)
			case titleSlugKnown(indexes, slug):
				unmatchedRecords++
				log.Debug().
					Str("system", system.ID).
					Str("path", game.Path).
					Str("resolved", resolved).
					Str("name", game.Name).
					Str("slug", slug).
					Msg("gamelistxml: slug exists for another or already-scraped title, skipping path-only fallback")
			default:
				unmatchedRecords++
			}

			if len(indexes.TitlesBySlug) == 0 && len(indexes.MediaByPathFold) == 0 &&
				planned.unretainedMedia() == 0 {
				break outer
			}
		}

		// Folder entries run after this file's games so a real <game> pointing at
		// the folder's launch target always wins the row.
		for i := range file.Folders {
			folder := &file.Folders[i]
			resolved, romRoot := resolveGamelistROMPath(folder.Path, file.RootPath, system.ROMPaths)
			if resolved == "" {
				invalidPaths++
				continue
			}
			game := folderAsGame(folder)
			holdsSources := sourceRecords.hasChildren(resolved)
			if holdsSources {
				parentEntries = append(parentEntries, folderEntry{file: file, directory: resolved, game: game})
			}
			if record := g.matchSourceRecord(indexes, sourceRecords, file, &game, resolved); record != nil {
				records = append(records, record)
				continue
			}
			if sourceRecords.isGroup(resolved) {
				groupEntries = append(groupEntries, folderEntry{file: file, directory: resolved, game: game})
				continue
			}
			if holdsSources {
				continue
			}
			folderMedia, matchedPathKey, ok := containerMediaForDir(indexes, resolved)
			if !ok {
				// Ordinary collections have no row to carry their metadata.
				folderUnmatched++
				continue
			}
			folderMatches++
			records = append(records, &GamelistRecord{
				SystemRootPath:       file.RootPath,
				ROMRootPath:          romRoot,
				AssetRootPath:        file.AssetRootPath,
				MediaDirsByRoot:      fileMediaDirsByRoot,
				Game:                 folderAsGame(folder),
				MatchKind:            gamelistMatchPathOnly,
				MatchedTitleDBID:     folderMedia.MediaTitleDBID,
				MatchedMediaDBID:     folderMedia.DBID,
				MediaLevelWriteSafe:  true,
				RequireExistingImage: file.RequireExistingImage,
			})
			delete(indexes.MediaByPathFold, matchedPathKey)
		}
	}

	// An entry naming the folder a group is configured on outranks one naming
	// the folder that holds it.
	if len(groupEntries) > 0 {
		grouped := sourceRecords.claimFolders(indexes, groupEntries, sourceRecords.sources.Group)
		sourceGroupEntries, sourceGroupMatches = len(groupEntries), len(grouped)
		records = append(records, grouped...)
	}
	if len(parentEntries) > 0 {
		inherited := sourceRecords.claimFolders(indexes, parentEntries, sourceRecords.sources.UnderParent)
		sourceParentEntries, sourceInheritedMatches = len(parentEntries), len(inherited)
		records = append(records, inherited...)
	}

	// Identity fallbacks are resolved last so an entry that named the row by
	// path wins it regardless of XML ordering, and so a set name outranks a
	// title guess whichever order the two entries appear in.
	claimedBy := make(map[int64]int, len(records))
	for i, record := range records {
		claimedBy[record.MatchedMediaDBID] = i
	}
	var arcadeSetMatches int
	for _, record := range arcadeRecords {
		if i, exists := claimedBy[record.MatchedMediaDBID]; exists {
			if !arcadeSetOutranks(records[i]) {
				arcadeSetsSuperseded++
				continue
			}
			records[i] = record
			arcadeSetMatches++
			continue
		}
		claimedBy[record.MatchedMediaDBID] = len(records)
		records = append(records, record)
		arcadeSetMatches++
	}

	log.Info().
		Str("system", system.ID).
		Int("arcade_set_matches", arcadeSetMatches).
		Int("arcade_sets_unresolved", arcadeSetsUnresolved).
		Int("arcade_sets_superseded", arcadeSetsSuperseded).
		Int("candidate_titles", candidateTitles).
		Int("candidate_media", candidateMedia).
		Int("gamelist_files", gamelistFiles).
		Int("gamelist_entries", gamelistEntries).
		Int("companion_entries_skipped", companionEntriesSkipped).
		Int("invalid_paths", invalidPaths).
		Int("slug_matches", slugMatches).
		Int("slug_path_selections", slugPathSelections).
		Int("slug_first_media_fallbacks", slugFirstMediaFallbacks).
		Int("path_only_fallbacks", pathOnlyFallbacks).
		Int("container_path_resolutions", containerPathResolutions).
		Int("folder_entries", folderEntries).
		Int("folder_matches", folderMatches).
		Int("folder_unmatched", folderUnmatched).
		Int("source_parent_entries", sourceParentEntries).
		Int("source_inherited_matches", sourceInheritedMatches).
		Int("source_group_entries", sourceGroupEntries).
		Int("source_group_matches", sourceGroupMatches).
		Int("unmatched_records", unmatchedRecords).
		Int("matched_records", len(records)).
		Int("remaining_unmatched_titles", len(indexes.TitlesBySlug)).
		Int("remaining_unmatched_media", len(indexes.MediaByPathFold)+planned.unretainedMedia()).
		Int("total_records", len(records)).
		Msg("gamelistxml: finished loading records for system")

	return records, nil
}

const (
	scrapeProgressInterval = 250 * time.Millisecond
	// companionWriteBatchSize is how many matched files one write transaction
	// carries. Ten spent most of a scrape in commits: forcing two systems
	// (15,363 matches) on the MiSTer test device took 547 s and wrote 700 MB,
	// against 224 s and 259 MB here. The writer is held for about half a
	// second per batch, as it is by the other scrapers.
	companionWriteBatchSize = scraper.WriteBatchSize
)

func shouldUseRunMarker(opts scraper.ScrapeOptions) bool {
	return opts.Force && opts.RunID != ""
}

// applyRunOptions carries the run's per-write policy onto write: the run
// marker for a forced run, and the metadata-only flag.
func applyRunOptions(scraperID string, opts scraper.ScrapeOptions, write *database.ScrapeWrite) {
	if write == nil {
		return
	}
	write.SkipImages = opts.SkipImages
	if !shouldUseRunMarker(opts) {
		return
	}
	write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(scraperID, opts.RunID))
}

// scrapeLoop runs the full load→match→write cycle for all systems, emitting
// progress updates on ch. It closes ch when done.
func (g *GamelistXMLScraper) scrapeLoop(
	ctx context.Context,
	opts scraper.ScrapeOptions,
	systems []scraper.ScrapeSystem,
	mdb database.MediaDBI,
	ch chan<- scraper.ScrapeUpdate,
) {
	defer close(ch)
	defer g.unmapped.LogSummary(unmappedScraperID)

	// Lowest CPU/IO priority for the whole scrape run; the locked thread
	// dies with this goroutine so the change never leaks.
	bgpriority.Apply()

	if opts.Scope != nil {
		g.scrapeScoped(ctx, opts, systems, mdb, ch)
		return
	}

	const id = "gamelist.xml"
	metrics := perfmetrics.NewRecorderForDB(mdb)
	var totalProcessed, totalMatched, totalSkipped int
	// pendingRelease is set once a system starts loading and cleared when its
	// memory is released, so a cancelled or failed system still hands it back.
	var pendingRelease bool
	defer func() {
		if pendingRelease {
			debug.FreeOSMemory()
		}
	}()
	totalSteps := len(systems)

	waitForResume := func(systemID string, currentStep, processed, matched, skipped int) bool {
		if waitErr := opts.Pauser.Wait(ctx); waitErr != nil {
			ch <- scraper.ScrapeUpdate{
				SystemID:    systemID,
				Processed:   processed,
				Matched:     matched,
				Skipped:     skipped,
				TotalSteps:  totalSteps,
				CurrentStep: currentStep,
				Done:        true,
			}
			return false
		}
		return true
	}

	for i, system := range systems {
		currentStep := i + 1
		systemStart := time.Now()
		systemMetricsStart := metrics.Capture(ctx, false)
		var titleLoadDuration, allTitlesLoadDuration, mediaLoadDuration time.Duration
		var scrapedIDsLoadDuration, parseDuration, recordLoadDuration time.Duration
		sendUpdate := func(update scraper.ScrapeUpdate) {
			update.TotalSteps = totalSteps
			update.CurrentStep = currentStep
			ch <- update
		}
		if !waitForResume(system.ID, currentStep, totalProcessed, totalMatched, totalSkipped) {
			return
		}

		select {
		case <-ctx.Done():
			ch <- scraper.ScrapeUpdate{
				Processed: totalProcessed, Matched: totalMatched, Skipped: totalSkipped,
				TotalSteps: totalSteps, CurrentStep: currentStep, Done: true,
			}
			return
		case ch <- scraper.ScrapeUpdate{
			SystemID: system.ID, Total: 0, TotalSteps: totalSteps, CurrentStep: currentStep,
		}:
		}

		// Parse first: the entries decide which rows the matchers can reach,
		// and a system without any needs no rows at all. A large gamelist is
		// tens of MB parsed, so from here the system's exit releases memory.
		pendingRelease = true
		parseStart := time.Now()
		parsed, parseErr := g.loadParsedGamelistSystem(ctx, system)
		parseDuration = time.Since(parseStart)
		if parseErr != nil {
			if errors.Is(parseErr, context.Canceled) || errors.Is(parseErr, context.DeadlineExceeded) {
				sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, Done: true})
				return
			}
			sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, FatalErr: parseErr, Done: true})
			return
		}
		for _, sourceErr := range parsed.SourceErrors {
			sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, Err: sourceErr})
		}
		plan := buildLookupPlan(g.cfg, system, &parsed)
		if plan.entries == 0 {
			log.Debug().Str("system", system.ID).Msg("gamelistxml: no gamelist entries for system, skipping")
			continue
		}

		var sources []database.MediaSource
		if g.db != nil {
			var sourcesErr error
			sources, sourcesErr = g.db.GetMediaSourcesForScrape(ctx, system.ID, g.scope)
			if sourcesErr != nil {
				if errors.Is(sourcesErr, context.Canceled) || errors.Is(sourcesErr, context.DeadlineExceeded) {
					sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, Done: true})
					return
				}
				sendUpdate(scraper.ScrapeUpdate{
					SystemID: system.ID, Done: true,
					FatalErr: fmt.Errorf("load indexed media sources for %s: %w", system.ID, sourcesErr),
				})
				return
			}
			plan.addSources(sources)
		}

		indexes, planned, loadIndexesErr := g.loadPlannedIndexes(ctx, opts, id, system, mdb, plan, &parsed)
		if loadIndexesErr != nil {
			if errors.Is(loadIndexesErr, context.Canceled) || errors.Is(loadIndexesErr, context.DeadlineExceeded) {
				sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, Done: true})
				return
			}
			sendUpdate(scraper.ScrapeUpdate{SystemID: system.ID, FatalErr: loadIndexesErr, Done: true})
			return
		}
		planned.Sources = sources
		loadStats := planned.Stats
		titleLoadDuration = loadStats.titleLoad
		allTitlesLoadDuration = loadStats.allTitleLoad
		mediaLoadDuration = loadStats.mediaLoad
		scrapedIDsLoadDuration = loadStats.scrapedIDsLoad
		log.Debug().
			Str("system", system.ID).
			Int("entries", plan.entries).
			Int("system_media", loadStats.systemMedia).
			Int("retained_media", loadStats.retainedMedia).
			Int("retained_titles", len(indexes.TitlesBySlug)).
			Int("passes", loadStats.passes).
			Msg("gamelistxml: loaded rows the gamelist can reach")

		// The companion entries are copied out, so the parsed list stops
		// holding them: a Companion list is mostly companion entries, and the
		// writes that follow can take the rest of the system's run.
		parents, children := companionEntriesFromParsed(ctx, system, parsed)
		parsed.dropCompanionGames()
		companion := g.writeCompanionEntries(
			ctx, opts, system, mdb, indexes, parents, children, ch, totalSteps, currentStep,
		)
		if !waitForResume(system.ID, currentStep, companion.Processed, companion.Matched, companion.Skipped) {
			return
		}

		// Nothing the gamelist can reach is left unscraped, so no record can
		// match.
		if len(indexes.TitlesBySlug) == 0 && len(indexes.MediaByPathFold) == 0 {
			if companion.Processed > 0 {
				ch <- scraper.ScrapeUpdate{
					SystemID:    system.ID,
					Total:       companion.Processed,
					Processed:   companion.Processed,
					Matched:     companion.Matched,
					Skipped:     companion.Skipped,
					TotalSteps:  totalSteps,
					CurrentStep: currentStep,
				}
			}
			totalProcessed += companion.Processed
			totalMatched += companion.Matched
			totalSkipped += companion.Skipped
			debug.FreeOSMemory()
			pendingRelease = false
			continue
		}

		recordLoadStart := time.Now()
		records, loadErr := g.loadRecordsFromParsed(ctx, system, indexes, parsed, planned)
		recordLoadDuration = time.Since(recordLoadStart)
		if loadErr != nil {
			if errors.Is(loadErr, context.Canceled) || errors.Is(loadErr, context.DeadlineExceeded) {
				sendUpdate(scraper.ScrapeUpdate{
					SystemID: system.ID, Done: true, Processed: companion.Processed, Matched: companion.Matched,
					Skipped: companion.Skipped,
				})
				return
			}
			sendUpdate(scraper.ScrapeUpdate{
				SystemID: system.ID, FatalErr: loadErr,
				Done: true, Processed: companion.Processed, Matched: companion.Matched, Skipped: companion.Skipped,
			})
			return
		}

		var processed, matched, skipped int
		regularWriteStats := scrapeWriteStats{UniqueTitleDBIDs: make(map[int64]struct{})}
		totalRecords := len(records)
		systemTotal := companion.Processed + totalRecords

		select {
		case <-ctx.Done():
			ch <- scraper.ScrapeUpdate{
				Processed: totalProcessed, Matched: totalMatched, Skipped: totalSkipped,
				TotalSteps: totalSteps, CurrentStep: currentStep, Done: true,
			}
			return
		case ch <- scraper.ScrapeUpdate{
			SystemID:    system.ID,
			Total:       systemTotal,
			Processed:   companion.Processed,
			Matched:     companion.Matched,
			Skipped:     companion.Skipped,
			TotalSteps:  totalSteps,
			CurrentStep: currentStep,
		}:
		}
		if !waitForResume(
			system.ID,
			currentStep,
			companion.Processed+processed,
			companion.Matched+matched,
			companion.Skipped+skipped,
		) {
			return
		}

		lastProgress := time.Now()
		// flushWrites commits the record writes queued below; a cancelled run
		// still keeps them.
		var flushWrites func() []error
		emitProgress := func(update scraper.ScrapeUpdate, force bool) bool {
			if !force && time.Since(lastProgress) < g.recordProgressInterval() {
				return true
			}
			update.SystemID = system.ID
			update.Total = systemTotal
			update.Processed += companion.Processed
			update.Matched += companion.Matched
			update.Skipped += companion.Skipped
			update.TotalSteps = totalSteps
			update.CurrentStep = currentStep
			select {
			case <-ctx.Done():
				if flushWrites != nil {
					_ = flushWrites()
				}
				ch <- scraper.ScrapeUpdate{
					SystemID:    system.ID,
					Processed:   companion.Processed + processed,
					Matched:     companion.Matched + matched,
					Skipped:     companion.Skipped + skipped,
					TotalSteps:  totalSteps,
					CurrentStep: currentStep,
					Done:        true,
				}
				return false
			case ch <- update:
				lastProgress = time.Now()
				return true
			}
		}

		// Matched records are written WriteBatchSize at a time, one transaction
		// each, instead of one transaction per record: on a sync-mounted card
		// every commit is several flushed writes. A record counts as matched
		// once its batch commits, and a record that fails to write is still
		// skipped on its own.
		pending := make([]database.ScrapeWriteTarget, 0, scraper.WriteBatchSize)
		var pendingSince time.Time
		// flushWrites commits the queued writes and returns the errors of the
		// records that failed. Finished work is kept even when the run is
		// being cancelled, as it was when each record committed on its own.
		flushWrites = func() []error {
			if len(pending) == 0 {
				return nil
			}
			var errs []error
			succeeded, failed := applyWriteTargets(context.WithoutCancel(ctx), mdb, pending, &regularWriteStats,
				"gamelistxml", func(target database.ScrapeWriteTarget, err error) {
					log.Warn().Err(err).
						Int64("mediaTitleDBID", target.MediaTitleDBID).
						Str("system", system.ID).
						Msg("gamelistxml: write failed")
					errs = append(errs, err)
				})
			matched += succeeded
			skipped += failed
			pending = pending[:0]
			return errs
		}
		// flushAndReport commits the queued writes and reports each failed
		// record. It returns false when the run ended while reporting.
		flushAndReport := func() bool {
			for _, err := range flushWrites() {
				update := scraper.ScrapeUpdate{Processed: processed, Matched: matched, Skipped: skipped, Err: err}
				if !emitProgress(update, true) {
					return false
				}
			}
			return true
		}
		// endCancelled ends a cancelled run, keeping the queued writes.
		endCancelled := func() {
			_ = flushWrites()
			ch <- scraper.ScrapeUpdate{
				SystemID:    system.ID,
				Processed:   companion.Processed + processed,
				Matched:     companion.Matched + matched,
				Skipped:     companion.Skipped + skipped,
				TotalSteps:  totalSteps,
				CurrentStep: currentStep,
				Done:        true,
			}
		}
		// waitInLoop yields to the pauser, first committing the queued writes
		// when the run is about to stop for a while.
		waitInLoop := func() bool {
			ended := false
			waitErr := opts.Pauser.WaitPrepared(ctx, func() error {
				if !flushAndReport() {
					ended = true
					return errRunEnded
				}
				return nil
			})
			if ended {
				return false
			}
			if waitErr != nil {
				endCancelled()
				return false
			}
			return true
		}

		for _, record := range records {
			if !waitInLoop() {
				return
			}
			if ctx.Err() != nil {
				endCancelled()
				return
			}

			processed++
			if record.MatchedMediaDBID == 0 || record.MatchedTitleDBID == 0 {
				log.Debug().
					Int64("mediaTitleDBID", record.MatchedTitleDBID).
					Msg("gamelistxml: no matched DB IDs, skipping")
				skipped++
				update := scraper.ScrapeUpdate{Processed: processed, Matched: matched, Skipped: skipped}
				if !emitProgress(update, false) {
					return
				}
				continue
			}

			mapped := g.MapToDB(record)
			if !record.MediaLevelWriteSafe {
				if len(mapped.MediaTags) > 0 || len(mapped.MediaProps) > 0 {
					log.Debug().
						Str("system", system.ID).
						Str("path", record.Game.Path).
						Str("matchKind", string(record.MatchKind)).
						Int64("mediaDBID", record.MatchedMediaDBID).
						Int64("mediaTitleDBID", record.MatchedTitleDBID).
						Msg("gamelistxml: omitting media-level metadata for slug-only match")
				}
				mapped.MediaTags = nil
				mapped.MediaProps = nil
			}
			if !waitInLoop() {
				return
			}

			write := &database.ScrapeWrite{
				Sentinel:   scraper.SentinelTagInfo(id),
				MediaTags:  mapped.MediaTags,
				MediaProps: mapped.MediaProps,
				TitleTags:  mapped.TitleTags,
				TitleProps: mapped.TitleProps,
			}
			if record.MediaLevelWriteSafe {
				// A match that keeps the entry's media tags out must not
				// withdraw the ones an earlier write claimed.
				write.TagSource = id
			}
			applyRunOptions(id, opts, write)
			if len(pending) == 0 {
				pendingSince = g.now()
			}
			pending = append(pending, database.ScrapeWriteTarget{
				MediaDBID:      record.MatchedMediaDBID,
				MediaTitleDBID: record.MatchedTitleDBID,
				Write:          write,
			})
			if len(pending) >= scraper.WriteBatchSize || g.now().Sub(pendingSince) >= scraper.BatchInterval {
				if !flushAndReport() {
					return
				}
			}

			if !emitProgress(scraper.ScrapeUpdate{Processed: processed, Matched: matched, Skipped: skipped}, false) {
				return
			}
		}
		if !flushAndReport() {
			return
		}

		if !emitProgress(scraper.ScrapeUpdate{Processed: processed, Matched: matched, Skipped: skipped}, true) {
			return
		}
		logScrapeWriteStats("gamelistxml: regular write stats", system.ID, &regularWriteStats)
		systemMetricsEnd := metrics.Capture(ctx, false)
		perfmetrics.AddDelta(
			log.Info().
				Str("scraper", id).
				Str("system", system.ID).
				Int("records", totalRecords).
				Int("companionProcessed", companion.Processed).
				Int("processed", companion.Processed+processed).
				Int("matched", companion.Matched+matched).
				Int("skipped", companion.Skipped+skipped).
				Int("titleCandidates", len(indexes.TitlesBySlug)).
				Int("mediaCandidates", len(indexes.MediaByPathFold)+planned.unretainedMedia()).
				Int("retainedMedia", loadStats.retainedMedia).
				Dur("elapsed", time.Since(systemStart)).
				Dur("titleLoadDuration", titleLoadDuration).
				Dur("allTitlesLoadDuration", allTitlesLoadDuration).
				Dur("mediaLoadDuration", mediaLoadDuration).
				Dur("scrapedIDsLoadDuration", scrapedIDsLoadDuration).
				Dur("parseDuration", parseDuration).
				Dur("recordLoadDuration", recordLoadDuration).
				Dur("writeDuration", regularWriteStats.TotalDuration).
				Dur("avgWriteDuration", regularWriteStats.averageDuration()).
				Dur("maxWriteDuration", regularWriteStats.MaxDuration).
				Int("writes", regularWriteStats.Writes),
			&systemMetricsStart,
			&systemMetricsEnd,
		).Msg("gamelistxml: completed system scrape")
		totalProcessed += companion.Processed + processed
		totalMatched += companion.Matched + matched
		totalSkipped += companion.Skipped + skipped

		// Hand this system's working set back to the OS before starting the
		// next one. The load keeps only rows the gamelist can reach, but the
		// parsed entries and parent metadata still follow the gamelist's size —
		// tens of MB for a Companion-generated C64 list — and Go does not
		// return that on its own, so without this RSS ratchets from system to
		// system.
		//
		// On the #1279 device (492 MB, no swap) that ratchet is what turns a
		// large system into an outage: measured mid-scrape, concurrent API
		// traffic took RSS from 222 MB to 325 MB, MemFree to 4 MB and page
		// cache from 139 MB to 85 MB. With nothing left to evict the box
		// thrashes on major faults — scrape throughput fell from ~250 children
		// per 15s to 44 in 48s, and sshd could not complete a banner exchange.
		// Releasing per system keeps the peak to one system rather than the run.
		debug.FreeOSMemory()
		pendingRelease = false
	}

	ch <- scraper.ScrapeUpdate{
		Done: true, Processed: totalProcessed, Total: totalProcessed, Matched: totalMatched, Skipped: totalSkipped,
		TotalSteps: totalSteps, CurrentStep: totalSteps,
	}
}

// MapToDB converts a GamelistRecord into the tag and property writes to apply
// to the matched Media and MediaTitle rows.
func (g *GamelistXMLScraper) MapToDB(record *GamelistRecord) scraper.MapResult {
	var mediaTags []database.TagInfo
	var titleTags []database.TagInfo
	var titleProps []database.MediaProperty
	var mediaProps []database.MediaProperty
	game := record.Game

	// Normalise all string fields before mapping: unescape HTML entities,
	// collapse control whitespace to spaces, and trim surrounding whitespace.
	game.Developer = cleanField(game.Developer)
	game.Publisher = cleanField(game.Publisher)
	game.ReleaseDate = cleanField(game.ReleaseDate)
	game.Rating = cleanField(game.Rating)
	game.Genre = cleanField(game.Genre)
	game.Players = cleanField(game.Players)
	game.ArcadeSystemName = cleanField(game.ArcadeSystemName)
	game.Family = cleanField(game.Family)
	game.Region = cleanField(game.Region)
	game.Lang = cleanField(game.Lang)
	game.Desc = cleanField(game.Desc)
	game.Image = cleanField(game.Image)
	game.Thumbnail = cleanField(game.Thumbnail)
	game.Video = cleanField(game.Video)
	game.Marquee = cleanField(game.Marquee)
	game.Wheel = cleanField(game.Wheel)
	game.FanArt = cleanField(game.FanArt)
	game.TitleShot = cleanField(game.TitleShot)
	game.Map = cleanField(game.Map)
	game.Manual = cleanField(game.Manual)
	game.Screenshot = cleanField(game.Screenshot)
	game.TitleScreen = cleanField(game.TitleScreen)
	game.Boxart2D = cleanField(game.Boxart2D)
	game.Boxart3D = cleanField(game.Boxart3D)
	game.Logo = cleanField(game.Logo)

	// --- MediaTags: ROM-level variant metadata ---

	mediaTags = g.appendRegionTags(mediaTags, game.Region)
	mediaTags = g.appendLangTags(mediaTags, game.Lang)

	// --- MediaTitleTags: title-level, shared across all ROMs ---

	titleTags = appendCompanyTag(titleTags, tags.TagTypeDeveloper, game.Developer)
	titleTags = appendCompanyTag(titleTags, tags.TagTypePublisher, game.Publisher)
	titleTags = g.appendFormatTag(titleTags, tags.TagTypeYear, extractYear(game.ReleaseDate), game.ReleaseDate)
	titleTags = g.appendFormatTag(titleTags, tags.TagTypeRating, normalizeRating(game.Rating), game.Rating)
	titleTags = g.appendGenreTags(titleTags, game.Genre, game.GenreID)
	// Players: title-level because it describes the game, not a per-ROM
	// variant. Only the highest count in the field is kept.
	if p := normalizePlayers(game.Players); p != "" && tags.IsCanonicalValue(tags.TagTypePlayers, tags.TagValue(p)) {
		titleTags = append(titleTags, database.TagInfo{Type: string(tags.TagTypePlayers), Tag: p})
	} else if strings.TrimSpace(game.Players) != "" {
		g.unmapped.Note(unmappedScraperID, tags.TagTypePlayers, game.Players)
	}
	if game.ArcadeSystemName != "" {
		if board, ok := tags.LookupArcadeBoard(game.ArcadeSystemName); ok {
			titleTags = append(titleTags, database.TagInfo{Type: string(tags.TagTypeArcadeBoard), Tag: string(board)})
		} else {
			g.unmapped.Note(unmappedScraperID, tags.TagTypeArcadeBoard, game.ArcadeSystemName)
		}
	}
	if game.Family != "" {
		if franchise, ok := tags.LookupFranchise(game.Family); ok {
			titleTags = append(titleTags, database.TagInfo{Type: string(tags.TagTypeSearch), Tag: string(franchise)})
		} else {
			g.unmapped.Note(unmappedScraperID, tags.TagTypeSearch, game.Family)
		}
	}

	// --- MediaTitleProperties: title-level shared static content ---

	propType := string(tags.TagTypeProperty)
	root := record.SystemRootPath
	assetRoot := record.AssetRootPath
	if assetRoot == "" {
		assetRoot = root
	}

	// fallbackNames are ROM-relative artwork filenames used to locate matching
	// files under media/ sub-directories.
	fallbackNames := artworkFallbackNames(game.Path, record.SystemRootPath)
	if record.ROMRootPath != "" && record.ROMRootPath != record.SystemRootPath {
		resolved, ok := esmedia.ResolvePathAbs(game.Path, record.SystemRootPath)
		if ok {
			fallbackNames = artworkFallbackNames(resolved, record.ROMRootPath)
		}
	}
	if record.SourceDirectory != "" {
		fallbackNames = esmedia.DirectoryArtworkFallbackNames(record.SourceDirectory, record.ROMRootPath)
	}
	if record.MatchKind == gamelistMatchArcadeSet {
		// Set-name entries commonly carry a foreign or sibling ROM path that
		// resolves to nothing, leaving no ROM-relative names at all. Artwork a
		// scraper wrote for those is named after the set, in whichever case it
		// used.
		if stem := arcadeSetStem(game.Path); stem != "" {
			names := fallbackArtworkNames(stem)
			if lower := strings.ToLower(stem); lower != stem {
				names = append(names, fallbackArtworkNames(lower)...)
			}
			fallbackNames = append(names, fallbackNames...)
		}
	}

	if game.Desc != "" {
		titleProps = append(titleProps,
			textProp(propType+":"+string(tags.TagPropertyDescription), game.Desc))
	}

	if game.ScreenScraperIDAttr != "" && game.ScreenScraperIDAttr != "0" {
		titleProps = append(titleProps,
			textProp(propType+":"+string(tags.TagPropertyXMLGameID), game.ScreenScraperIDAttr))
	} else if game.ScreenScraperID != 0 {
		titleProps = append(titleProps,
			textProp(propType+":"+string(tags.TagPropertyXMLGameID), strconv.Itoa(game.ScreenScraperID)))
	}

	if g.skipArt {
		return scraper.MapResult{
			MediaTags:  mediaTags,
			TitleTags:  titleTags,
			TitleProps: titleProps,
		}
	}

	// For each image property: use the XML path when present, otherwise scan
	// the pre-stated media sub-directories for a matching <stem>.png file.
	appendImageProp := func(propValue tags.TagValue, xmlPath string) {
		key := propType + ":" + string(propValue)
		p := pathPropFS(
			g.filesystem(), key, xmlPath, assetRoot, g.externalAssetRoots, record.RequireExistingImage,
		)
		if p == nil {
			p = findMediaFilePropAcrossRootsFS(
				g.filesystem(), key, fallbackNames,
				esmedia.ArtworkDirCandidates[string(propValue)], record.MediaDirsByRoot,
			)
		}
		if p != nil {
			mediaProps = append(mediaProps, *p)
		}
	}

	appendImageProp(tags.TagPropertyImageImage, game.Image)
	appendImageProp(tags.TagPropertyImageBoxart, game.Boxart2D)
	appendImageProp(tags.TagPropertyImageBoxart3D, game.Boxart3D)
	appendImageProp(tags.TagPropertyImageBoxartSide, "")
	appendImageProp(tags.TagPropertyImageBoxartBack, "")
	appendImageProp(tags.TagPropertyImageScreenshot, game.Screenshot)
	// game.Thumbnail in most ES forks (RPI, Sky, Batocera, ES-DE) holds cover art.
	// See esapi/gamelist.go for field-level fork documentation.
	appendImageProp(tags.TagPropertyImageThumbnail, game.Thumbnail)
	appendImageProp(tags.TagPropertyImageMarquee, game.Marquee)
	wheelXML := game.Logo
	if wheelXML == "" {
		wheelXML = game.Wheel
	}
	appendImageProp(tags.TagPropertyImageWheel, wheelXML)
	appendImageProp(tags.TagPropertyImageFanart, game.FanArt)
	titleshotXML := game.TitleScreen
	if titleshotXML == "" {
		titleshotXML = game.TitleShot
	}
	appendImageProp(tags.TagPropertyImageTitleshot, titleshotXML)
	appendImageProp(tags.TagPropertyImageMap, game.Map)

	if p := pathPropFS(
		g.filesystem(), propType+":"+string(tags.TagPropertyVideo), game.Video,
		assetRoot, g.externalAssetRoots, false,
	); p != nil {
		mediaProps = append(mediaProps, *p)
	}
	if p := pathPropFS(
		g.filesystem(), propType+":"+string(tags.TagPropertyManual), game.Manual,
		assetRoot, g.externalAssetRoots, false,
	); p != nil {
		mediaProps = append(mediaProps, *p)
	}

	return scraper.MapResult{
		MediaTags:  mediaTags,
		MediaProps: mediaProps,
		TitleTags:  titleTags,
		TitleProps: titleProps,
	}
}

// normalizePlayers extracts the maximum player count from an ES players string.
//
//	"1"   → "1"
//	"1-4" → "4"
//	"1, 2, 4" → "4"
//	"2-4" → "4"
//	""    → ""
func normalizePlayers(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	var maxVal int
	// Split on commas and hyphens to extract all numeric tokens.
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '-' || unicode.IsSpace(r)
	}) {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		if n > maxVal {
			maxVal = n
		}
	}
	if maxVal == 0 {
		return ""
	}
	return strconv.Itoa(maxVal)
}

// normalizeRating converts an ES float rating string ("0.75") to an integer
// percentage string ("75"). Returns "" for empty or unparseable input.
func normalizeRating(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return ""
	}
	return strconv.Itoa(int(math.Round(f * 100)))
}

// extractYear parses an ES date string and returns the 4-digit year.
// Handles formats: "YYYYMMDDTHHMMSS", "YYYY-MM-DD", "YYYY".
// Returns "" for empty or unparseable input.
func extractYear(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return ""
	}
	year := s[:4]
	for _, r := range year {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return year
}

// cleanField normalises a raw string value from a gamelist.xml field:
//  1. Unescapes HTML entities (e.g. &amp; → &, &lt; → <).
//  2. Replaces tab, newline, and carriage-return characters with a single space.
//  3. Trims leading and trailing whitespace.
func cleanField(s string) string {
	s = html.UnescapeString(s)
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// splitCSV splits a comma-separated string and trims each element.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			result = append(result, t)
		}
	}
	return result
}

// appendCompanyTag adds a developer or publisher. Company names are free
// text, so the source spelling is kept as the label.
func appendCompanyTag(tagInfos []database.TagInfo, tagType tags.TagType, raw string) []database.TagInfo {
	if raw == "" {
		return tagInfos
	}
	normalized := tags.NormalizeCompanyName(raw)
	if !tags.IsValidTagValue(tagType, string(normalized)) {
		return tagInfos
	}
	return append(tagInfos, database.TagInfo{Type: string(tagType), Tag: string(normalized), Label: raw})
}

// appendFormatTag adds a value its type's format rule accepts and drops any
// other: a year outside the rule's range, a rating above 100.
// appendFormatTag adds a format-rule value derived from a source field, and
// notes the source field when it is present but yields no value the rule
// accepts ("18990101", a rating of "1.5").
func (g *GamelistXMLScraper) appendFormatTag(
	tagInfos []database.TagInfo, tagType tags.TagType, value, source string,
) []database.TagInfo {
	if value == "" || !tags.IsValidTagValue(tagType, value) {
		if strings.TrimSpace(source) != "" {
			g.unmapped.Note(unmappedScraperID, tagType, source)
		}
		return tagInfos
	}
	return append(tagInfos, database.TagInfo{Type: string(tagType), Tag: value})
}

// appendRegionTags maps a comma-separated region field. ScreenScraper's
// region codes come first, then the region words filenames use.
func (g *GamelistXMLScraper) appendRegionTags(tagInfos []database.TagInfo, raw string) []database.TagInfo {
	for _, word := range splitCSV(raw) {
		value, ok := screenScraperRegions[strings.ToLower(word)]
		if !ok {
			value, ok = tags.LookupRegionWord(word)
		}
		if !ok {
			g.unmapped.Note(unmappedScraperID, tags.TagTypeRegion, word)
			continue
		}
		tagInfos = appendUniqueTag(tagInfos, database.TagInfo{Type: string(tags.TagTypeRegion), Tag: string(value)})
	}
	return tagInfos
}

// appendLangTags maps a comma-separated language field.
func (g *GamelistXMLScraper) appendLangTags(tagInfos []database.TagInfo, raw string) []database.TagInfo {
	for _, word := range splitCSV(raw) {
		value, ok := tags.LookupLanguageWord(word)
		if !ok {
			g.unmapped.Note(unmappedScraperID, tags.TagTypeLang, word)
			continue
		}
		tagInfos = appendUniqueTag(tagInfos, database.TagInfo{Type: string(tags.TagTypeLang), Tag: string(value)})
	}
	return tagInfos
}

// appendGenreTags maps the genre text and, when present, the numeric genre
// id Recalbox writes. Both are used: the text is often in the scraping
// language, which the table does not cover, while the id is not.
func (g *GamelistXMLScraper) appendGenreTags(
	tagInfos []database.TagInfo, genre, genreID string,
) []database.TagInfo {
	values, unmapped := ssgenre.Lookup(genre)
	for _, piece := range unmapped {
		g.unmapped.Note(unmappedScraperID, tags.TagTypeGenre, piece)
	}
	if genreID = strings.TrimSpace(genreID); genreID != "" && genreID != "0" {
		if byID, ok := recalboxGenreIDs[genreID]; ok {
			values = append(values, byID...)
		} else {
			g.unmapped.Note(unmappedScraperID, tags.TagTypeGenre, "genreid:"+genreID)
		}
	}
	for _, value := range values {
		tagInfos = appendUniqueTag(tagInfos, database.TagInfo{Type: string(tags.TagTypeGenre), Tag: string(value)})
	}
	return tagInfos
}

func appendUniqueTag(tagInfos []database.TagInfo, tag database.TagInfo) []database.TagInfo {
	for _, existing := range tagInfos {
		if existing.Type == tag.Type && existing.Tag == tag.Tag {
			return tagInfos
		}
	}
	return append(tagInfos, tag)
}

// resolveGamelistROMPath allows a gamelist to refer to another configured ROM
// root of the same system, but never to an arbitrary sibling directory. Asset
// paths keep their separate policy and remain relative to the gamelist root.
func resolveGamelistROMPath(esPath, root string, romRoots []string) (path, matchedRoot string) {
	resolved, ok := esmedia.ResolvePathAbs(esPath, root)
	if !ok {
		return "", ""
	}
	// Configured roots may nest, so the first container is not necessarily the
	// right one. The most specific root owns the ROM: artwork fallback names are
	// relative to it, and an outer root would prefix them with the nested
	// directory and miss the media/ directory beside the ROM.
	depth := -1
	consider := func(candidate string) {
		if candidate == "" || !esmedia.PathWithinRoot(resolved, candidate) {
			return
		}
		if abs, err := filepath.Abs(candidate); err == nil && len(filepath.Clean(abs)) > depth {
			depth = len(filepath.Clean(abs))
			matchedRoot = candidate
		}
	}
	consider(root)
	for _, romRoot := range romRoots {
		consider(romRoot)
	}
	if matchedRoot == "" {
		return "", ""
	}
	return resolved, matchedRoot
}

// pathPropFS resolves esPath to an absolute path and returns a MediaProperty
// for typeTag. When requireExists is true, unresolved and missing paths are
// skipped so another artwork source can provide the property.
func pathPropFS(
	fs afero.Fs,
	typeTag, esPath, systemRootPath string,
	externalAssetRoots []string,
	requireExists bool,
) *database.MediaProperty {
	if esPath == "" {
		return nil
	}
	resolved := resolveESAssetPath(esPath, systemRootPath, externalAssetRoots)
	if resolved == "" {
		return nil
	}
	if requireExists {
		exists, err := afero.Exists(fs, resolved)
		if err != nil || !exists {
			return nil
		}
	}
	abs := filepath.ToSlash(resolved)
	return &database.MediaProperty{
		TypeTag:     typeTag,
		Text:        abs,
		ContentType: mimeFromExt(abs),
	}
}

// resolveESAssetPath resolves a gamelist asset path. Relative asset paths stay
// bound to the system ROM root. Absolute paths can also resolve under configured
// external asset roots for platforms whose storage routes intentionally overlap.
func resolveESAssetPath(esPath, systemRootPath string, externalAssetRoots []string) string {
	abs, ok := esmedia.ResolvePathAbs(esPath, systemRootPath)
	if !ok {
		return ""
	}
	if esmedia.PathWithinRoot(abs, systemRootPath) {
		return abs
	}
	if filepath.IsAbs(esPath) || esmedia.IsHomeRelativePath(esPath) {
		for _, root := range externalAssetRoots {
			if esmedia.PathWithinRoot(abs, root) {
				return abs
			}
		}
	}
	return ""
}

// textProp creates a plain-text MediaProperty.
func textProp(typeTag, text string) database.MediaProperty {
	return database.MediaProperty{
		TypeTag:     typeTag,
		Text:        text,
		ContentType: "text/plain",
	}
}

// statMediaDirs reads the media/ directory under rootPath and returns a map of
// directory name → absolute path for every sub-directory found. Returns nil
// when media/ does not exist or cannot be read — callers treat nil as empty.
func statMediaDirs(rootPath string) map[string]string {
	return esmedia.StatMediaDirs(rootPath)
}

func statMediaDirsFS(fs afero.Fs, rootPath string) map[string]string {
	return esmedia.StatMediaDirsFS(fs, rootPath)
}

// orderedMediaDirsForSystem returns the media/ subdirectories of every ROM root
// for the system, in RootDirs order (system.ROMPaths order). The filesystem
// fallback searches these in order so artwork can live on a different root than
// the rom; the first root with a match wins.
func (g *GamelistXMLScraper) orderedMediaDirsForSystem(system scraper.ScrapeSystem) []map[string]string {
	dirs := make([]map[string]string, 0, len(system.ROMPaths))
	for _, root := range system.ROMPaths {
		dirs = append(dirs, statMediaDirsFS(g.filesystem(), root))
	}
	return dirs
}

// findMediaFileProp searches for <stem>.png inside the first candidate
// directory (from candidates) that appears in availableDirs. Returns a
// MediaProperty for the file when found, nil otherwise.
func findMediaFileProp(
	typeTag, stem string,
	candidates []string,
	availableDirs map[string]string,
) *database.MediaProperty {
	if stem == "" || stem == "." {
		return nil
	}
	return findMediaFilePropFS(afero.NewOsFs(), typeTag, fallbackArtworkNames(stem), candidates, availableDirs)
}

func artworkFallbackNames(gamePath, systemRootPath string) []string {
	return esmedia.ArtworkFallbackNames(gamePath, systemRootPath)
}

func fallbackArtworkNames(stem string) []string {
	return esmedia.FallbackArtworkNames(stem)
}

func findMediaFilePropFS(
	fs afero.Fs,
	typeTag string,
	fallbackNames []string,
	candidates []string,
	availableDirs map[string]string,
) *database.MediaProperty {
	file := esmedia.FindFileFS(fs, fallbackNames, candidates, availableDirs)
	if file == nil {
		return nil
	}
	return &database.MediaProperty{
		TypeTag:     typeTag,
		Text:        file.Path,
		ContentType: file.ContentType,
	}
}

// findMediaFilePropAcrossRootsFS searches each root's media directories in
// RootDirs order and returns a property for the first match. This lets artwork
// live on a different root than the rom.
func findMediaFilePropAcrossRootsFS(
	fs afero.Fs,
	typeTag string,
	fallbackNames []string,
	candidates []string,
	mediaDirsByRoot []map[string]string,
) *database.MediaProperty {
	file := esmedia.FindFileAcrossRootsFS(fs, fallbackNames, candidates, mediaDirsByRoot)
	if file == nil {
		return nil
	}
	return &database.MediaProperty{
		TypeTag:     typeTag,
		Text:        file.Path,
		ContentType: file.ContentType,
	}
}

func titleSlugKnown(indexes loadRecordIndexes, slug string) bool {
	if indexes.AllTitlesBySlug != nil {
		_, ok := indexes.AllTitlesBySlug[slug]
		return ok
	}
	_, ok := indexes.TitlesBySlug[slug]
	return ok
}

func selectMediaForSlugMatch(
	indexes loadRecordIndexes,
	mediaTitleDBID int64,
	resolved, key string,
	systemExtensions []string,
) slugMediaSelection {
	media, matchedKey, ok := matchMediaByResolvedKey(indexes, resolved, key)
	if ok && media.MediaTitleDBID == mediaTitleDBID {
		return slugMediaSelection{media: media, matchKind: gamelistMatchSlugPath, key: matchedKey}
	}

	matchKind := gamelistMatchSlugOnly
	if ok {
		matchKind = gamelistMatchSlugConflict
		log.Warn().
			Str("resolved", resolved).
			Int64("pathMediaDBID", media.DBID).
			Int64("pathMediaTitleDBID", media.MediaTitleDBID).
			Int64("slugMediaTitleDBID", mediaTitleDBID).
			Msg("gamelistxml: slug match path points at different title, writing title metadata only")
	}

	if !systemIndexesExtension(systemExtensions, resolved) {
		return slugMediaSelection{matchKind: matchKind}
	}

	mediaRows := indexes.MediaByTitleDBID[mediaTitleDBID]
	if len(mediaRows) == 0 {
		return slugMediaSelection{matchKind: matchKind}
	}
	// A pure slug-only match with exactly one media row is unambiguous: there is
	// only one place the artwork can go, so media-level writes are safe.
	// slug_conflict (path points at a different title) and multi-row titles stay
	// unsafe to avoid attaching art to the wrong regional variant.
	mediaLevelSafe := matchKind == gamelistMatchSlugOnly && len(mediaRows) == 1
	return slugMediaSelection{media: mediaRows[0], matchKind: matchKind, mediaLevelSafe: mediaLevelSafe}
}

// systemIndexesExtension reports whether resolved names a file this system's
// launchers would index. MiSTer systems share ROM folders with siblings that use
// a different format — GAMEBOY holds .gb, .gbc and MegaDuck .bin; SMS holds
// .sms, .gg and .sg; NES holds .nes, .fds and .nsf — so one system's gamelist
// routinely describes another's ROMs. Those entries must not reach the name
// based fallback, or the sibling's metadata and artwork land on this system's
// media row. An exact path match is checked before this and still wins, so a
// launcher that deliberately indexes several formats is unaffected.
func systemIndexesExtension(systemExtensions []string, resolved string) bool {
	if len(systemExtensions) == 0 {
		return true
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == "" {
		return true
	}
	return slices.Contains(systemExtensions, ext)
}

// containerMediaForDir resolves a directory path to the unscraped media row it
// collapses to, using the same rule browse applies to folder entries. Missing
// from MediaByPathFold means the row was already scraped this run, so the entry
// is left alone.
func containerMediaForDir(indexes loadRecordIndexes, resolved string) (database.Media, string, bool) {
	target := indexes.Containers.Resolve(filepath.ToSlash(resolved))
	if target == nil {
		return database.Media{}, "", false
	}
	key := pathFoldKey(target.Path)
	media, ok := indexes.MediaByPathFold[key]
	if !ok {
		return database.Media{}, "", false
	}
	return media, key, true
}

// folderAsGame projects the smaller <folder> metadata set onto the <game> shape
// so folder entries reuse the existing field mapping and artwork fallbacks. The
// folder path is kept so ES folder artwork such as media/boxart/<folder>.png is
// found by the same stem-based search games use.
func folderAsGame(folder *esapi.Folder) esapi.Game {
	return esapi.Game{
		Path:      folder.Path,
		Name:      folder.Name,
		Desc:      folder.Desc,
		Image:     folder.Image,
		Thumbnail: folder.Thumbnail,
		Video:     folder.Video,
		Marquee:   folder.Marquee,
	}
}

func (g *GamelistXMLScraper) canonicalMediaForResolvedPath(
	indexes loadRecordIndexes,
	resolved, key string,
) (database.Media, string, bool) {
	media, matchedKey, ok := matchMediaByResolvedKey(indexes, resolved, key)
	if ok {
		return media, matchedKey, true
	}
	if !isCDTrackLikePath(resolved) {
		return database.Media{}, "", false
	}
	return g.matchCanonicalCDMedia(indexes, resolved)
}

func (g *GamelistXMLScraper) matchCanonicalCDMedia(
	indexes loadRecordIndexes,
	resolved string,
) (database.Media, string, bool) {
	m3uMatches := make(map[string]database.Media)
	cueMatches := make(map[string]database.Media)
	for key, media := range indexes.MediaByPathFold {
		switch strings.ToLower(filepath.Ext(media.Path)) {
		case ".m3u":
			if g.m3uReferencesPath(media.Path, resolved) {
				m3uMatches[key] = media
			}
		case ".cue":
			if g.cueReferencesPath(media.Path, resolved) {
				cueMatches[key] = media
			}
		}
	}

	if len(m3uMatches) == 1 {
		for key, media := range m3uMatches {
			return media, key, true
		}
	}
	if len(m3uMatches) > 1 {
		log.Debug().Str("path", resolved).Int("matches", len(m3uMatches)).
			Msg("gamelistxml: track path matched multiple m3u media rows, skipping canonical match")
		return database.Media{}, "", false
	}

	if len(cueMatches) == 1 {
		for key, media := range cueMatches {
			return media, key, true
		}
	}
	if len(cueMatches) > 1 {
		log.Debug().Str("path", resolved).Int("matches", len(cueMatches)).
			Msg("gamelistxml: track path matched multiple cue media rows, skipping canonical match")
	}
	return database.Media{}, "", false
}

func isCDTrackLikePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bin", ".iso", ".wav", ".flac", ".mp3", ".ogg", ".raw", ".img":
		return true
	default:
		return false
	}
}

func (g *GamelistXMLScraper) m3uReferencesPath(m3uPath, resolved string) bool {
	data, err := afero.ReadFile(g.filesystem(), m3uPath)
	if err != nil {
		log.Debug().Err(err).Str("path", m3uPath).Msg("gamelistxml: failed to read m3u for canonical match")
		return false
	}
	baseDir := filepath.Dir(m3uPath)
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entryPath := g.caseInsensitiveExistingPath(resolveReferencedPath(baseDir, line))
		if samePath(entryPath, resolved) {
			return true
		}
		if strings.EqualFold(filepath.Ext(entryPath), ".cue") && g.cueReferencesPath(entryPath, resolved) {
			return true
		}
	}
	return false
}

func (g *GamelistXMLScraper) cueReferencesPath(cuePath, resolved string) bool {
	data, err := afero.ReadFile(g.filesystem(), cuePath)
	if err != nil {
		log.Debug().Err(err).Str("path", cuePath).Msg("gamelistxml: failed to read cue for canonical match")
		return false
	}
	baseDir := filepath.Dir(cuePath)
	for _, rawLine := range strings.Split(string(data), "\n") {
		entry := parseCueFileEntry(rawLine)
		if entry == "" {
			continue
		}
		if samePath(resolveReferencedPath(baseDir, entry), resolved) {
			return true
		}
	}
	return false
}

func parseCueFileEntry(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(strings.ToUpper(line), "FILE ") {
		return ""
	}
	rest := strings.TrimSpace(line[len("FILE "):])
	if rest == "" {
		return ""
	}
	if strings.HasPrefix(rest, "\"") {
		rest = rest[1:]
		end := strings.Index(rest, "\"")
		if end <= 0 {
			return ""
		}
		return strings.TrimSpace(rest[:end])
	}

	upper := strings.ToUpper(rest)
	for _, token := range []string{" BINARY", " WAVE", " MP3", " AIFF", " MOTOROLA"} {
		if idx := strings.LastIndex(upper, token); idx > 0 {
			return strings.TrimSpace(rest[:idx])
		}
	}
	return strings.TrimSpace(rest)
}

func (g *GamelistXMLScraper) caseInsensitiveExistingPath(path string) string {
	path = filepath.Clean(path)
	if path == "." || path == "" {
		return path
	}
	if exists, err := afero.Exists(g.filesystem(), path); err == nil && exists {
		return path
	}

	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	actualParent := g.caseInsensitiveExistingPath(parent)
	entries, err := afero.ReadDir(g.filesystem(), actualParent)
	if err != nil {
		return path
	}
	base := filepath.Base(path)
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), base) {
			return filepath.Join(actualParent, entry.Name())
		}
	}
	return path
}

func resolveReferencedPath(baseDir, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if filepath.IsAbs(ref) {
		return filepath.Clean(ref)
	}
	return filepath.Clean(filepath.Join(baseDir, ref))
}

func samePath(a, b string) bool {
	return pathFoldKey(a) == pathFoldKey(b)
}

func matchMediaByResolvedPath(
	indexes loadRecordIndexes,
	resolved string,
) (database.Media, string, bool) {
	return matchMediaByResolvedKey(indexes, resolved, pathFoldKey(resolved))
}

// matchMediaByResolvedKey is matchMediaByResolvedPath for a caller that
// already holds key, which must be pathFoldKey(resolved).
func matchMediaByResolvedKey(
	indexes loadRecordIndexes,
	resolved, key string,
) (database.Media, string, bool) {
	if media, ok := indexes.MediaByPathFold[key]; ok {
		return media, key, true
	}

	if indexes.Scoped {
		return database.Media{}, "", false
	}

	// A directory the container index knows about is only ever resolved there,
	// against every row. Prefix matching sees just the rows still unscraped
	// this run, so a directory holding several children starts to look
	// unambiguous once the others have been consumed.
	if indexes.Containers.HasMedia(filepath.ToSlash(resolved)) {
		return database.Media{}, "", false
	}

	prefix := key + "/"
	var matchedMedia database.Media
	var matchedKey string
	matches := 0
	for mediaKey, media := range indexes.MediaByPathFold {
		if !strings.HasPrefix(mediaKey, prefix) {
			continue
		}
		matches++
		if matches == 1 {
			matchedMedia = media
			matchedKey = mediaKey
		}
	}

	if matches == 1 {
		return matchedMedia, matchedKey, true
	}
	if matches > 1 {
		log.Warn().Str("path", resolved).Int("matches", matches).
			Msg("gamelistxml: container path matched multiple indexed media rows, skipping")
	}
	return database.Media{}, "", false
}

func pathFoldKey(path string) string {
	return strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
}

func mediaFilenameKey(path string) string {
	filename := filepath.Base(filepath.ToSlash(path))
	if filename == "." || filename == string(filepath.Separator) {
		return ""
	}
	return strings.ToLower(filename)
}

// companionSource is the XML source attribute value that marks ZaparooCompanion entries.
const companionSource = "ZaparooCompanion"

func isCompanionGame(game *esapi.Game) bool {
	return game != nil && (game.Source == companionSource || game.SourceAttr == companionSource)
}

// companionParent holds a ZaparooCompanion parent meta record parsed from a gamelist.xml.
// Parent records carry full metadata but no ROM path; they represent the canonical game
// title shared by multiple regional ROM releases.
type companionParent struct {
	SystemRootPath       string
	AssetRootPath        string
	GameID               string
	Game                 esapi.Game
	RequireExistingImage bool
}

// companionChild holds a ZaparooCompanion ROM child record parsed from a gamelist.xml.
// Child records carry only a path and optional region/lang; their metadata is inherited
// from the parent via the parentid → id link.
type companionChild struct {
	ResolvedPath string
	ParentGameID string // value of the XML parentid attribute
	Region       string
	Lang         string
}

type companionMediaMatch struct {
	Media               []database.Media
	MediaLevelWriteSafe bool
}

// loadCompanionEntries scans all gamelist.xml files for the system and separates
// entries with source="ZaparooCompanion" into parent records (id attr, no path) and
// child records (parentid attr, has path).
func (g *GamelistXMLScraper) loadCompanionEntries(
	ctx context.Context,
	system scraper.ScrapeSystem,
) (parents []companionParent, children []companionChild) {
	parsed, err := g.loadParsedGamelistSystem(ctx, system)
	if err != nil {
		return nil, nil
	}
	return companionEntriesFromParsed(ctx, system, parsed)
}

func companionEntriesFromParsed(
	ctx context.Context,
	system scraper.ScrapeSystem,
	parsed parsedGamelistSystem,
) (parents []companionParent, children []companionChild) {
	var skippedNonCompanion int
	var skippedMalformed int
	var unresolvedChildPaths int
	for fi := range parsed.Files {
		file := &parsed.Files[fi]
		for i := range file.Games {
			select {
			case <-ctx.Done():
				return parents, children
			default:
			}
			game := file.Games[i]
			if !isCompanionGame(&game) {
				skippedNonCompanion++
				continue
			}
			switch {
			case game.ScreenScraperIDAttr != "" && game.Path == "":
				parents = append(parents, companionParent{
					Game:                 game,
					SystemRootPath:       file.RootPath,
					AssetRootPath:        file.AssetRootPath,
					GameID:               game.ScreenScraperIDAttr,
					RequireExistingImage: file.RequireExistingImage,
				})
			case game.ParentIDAttr != "" && game.Path != "":
				resolved, _ := file.gameKeys(i, &system)
				if resolved == "" {
					unresolvedChildPaths++
					continue
				}
				children = append(children, companionChild{
					ResolvedPath: resolved,
					ParentGameID: game.ParentIDAttr,
					Region:       cleanField(game.Region),
					Lang:         cleanField(game.Lang),
				})
			default:
				skippedMalformed++
			}
		}
	}
	log.Debug().
		Str("system", system.ID).
		Int("parents", len(parents)).
		Int("children", len(children)).
		Int("skipped_non_companion", skippedNonCompanion).
		Int("skipped_malformed", skippedMalformed).
		Int("unresolved_child_paths", unresolvedChildPaths).
		Msg("gamelistxml: companion: loaded entries")
	return parents, children
}

// companionSlugStem returns the lowercased slug stem of a companion child whose path is a
// "<slug>.slug" reference, matching the lookup key used by matchCompanionChildMedia. The
// second return is false for children matched by a real path/filename instead.
func companionSlugStem(resolvedPath string) (string, bool) {
	base := filepath.Base(resolvedPath)
	if !strings.EqualFold(filepath.Ext(base), ".slug") {
		return "", false
	}
	return strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base))), true
}

func companionSlugMediaType(systemID string) slugs.MediaType {
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		return system.GetMediaType()
	}
	return slugs.MediaTypeGame
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

// stripASCIIDigits removes every ASCII digit from a slug.
func stripASCIIDigits(slug string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, slug)
}

// companionParentNameScore rates how consistent a parent's display name is with a child
// slug stem. A ZaparooCompanion gamelist can erroneously list one slug under multiple
// parents (e.g. "phantasystar4" under both "Phantasy Star 4" and "Phantasy Star 3"); the
// score picks the parent whose name actually matches the slug. 3 = exact slug match, 2 =
// the parent slug is the child slug with a series number added, 1 = one slug extends the
// other at a non-digit boundary (a subtitle or hack suffix), 0 = no relation. The
// non-digit boundary stops "phantasystar1" from matching "phantasystar12".
//
// Tier 2 exists because a ROM filename often omits the series number the canonical name
// carries: "Crash Bandicoot - Warped" (the US title) against parent "Crash Bandicoot 3 -
// Warped". Without it the true parent scores 0 while unrelated parent "Crash Bandicoot"
// scores 1 on the prefix rule and wins outright. Digits are only stripped from the parent
// side, never the child, because a number the child carries and the parent lacks means
// they are different entries in a series ("crashbandicoot2" is not "Crash Bandicoot").
func companionParentNameScore(mediaType slugs.MediaType, childSlug, parentName string) int {
	parentSlug := slugs.Slugify(mediaType, parentName)
	switch {
	case parentSlug == "" || childSlug == "":
		return 0
	case parentSlug == childSlug:
		return 3
	case stripASCIIDigits(parentSlug) == childSlug:
		return 2
	case strings.HasPrefix(parentSlug, childSlug) && !isASCIIDigit(parentSlug[len(childSlug)]):
		return 1
	case strings.HasPrefix(childSlug, parentSlug) && !isASCIIDigit(childSlug[len(parentSlug)]):
		return 1
	default:
		return 0
	}
}

// resolveCompanionSlugConflicts drops companion child records whose ".slug" stem is claimed
// by more than one parent ID. The correct parent is chosen by name consistency
// (companionParentNameScore); when no parent's name relates to the slug, every conflicting
// child for that slug is dropped rather than risk writing the wrong parent's metadata onto a
// title. Children matched by real path/filename, slugs claimed by a single parent, and
// ties between exactly-named parents are left untouched (the latter preserves the prior
// first-wins behavior, since equally-named parents carry equivalent metadata). Ties below
// an exact match are dropped, because differently-named parents do not share metadata.
func resolveCompanionSlugConflicts(
	systemID string,
	parents []companionParent,
	children []companionChild,
	stats *companionStats,
) []companionChild {
	parentIDsByStem := make(map[string]map[string]struct{})
	for i := range children {
		stem, ok := companionSlugStem(children[i].ResolvedPath)
		if !ok {
			continue
		}
		pids := parentIDsByStem[stem]
		if pids == nil {
			pids = make(map[string]struct{})
			parentIDsByStem[stem] = pids
		}
		pids[children[i].ParentGameID] = struct{}{}
	}

	parentNameByID := make(map[string]string, len(parents))
	for i := range parents {
		parentNameByID[parents[i].GameID] = parents[i].Game.Name
	}
	mediaType := companionSlugMediaType(systemID)

	type resolution struct {
		winner string
		drop   bool
	}
	conflicts := make(map[string]resolution)
	for stem, pids := range parentIDsByStem {
		if len(pids) < 2 {
			continue
		}
		bestScore := -1
		scores := make(map[string]int, len(pids))
		for id := range pids {
			s := companionParentNameScore(mediaType, stem, parentNameByID[id])
			scores[id] = s
			if s > bestScore {
				bestScore = s
			}
		}
		if bestScore <= 0 {
			conflicts[stem] = resolution{drop: true}
			continue
		}
		winner, winnerCount := "", 0
		for id, s := range scores {
			if s == bestScore {
				winner, winnerCount = id, winnerCount+1
			}
		}
		switch {
		case winnerCount == 1:
			conflicts[stem] = resolution{winner: winner}
		case bestScore < 3:
			// Tie below an exact name match: the parents are differently named (e.g.
			// "Mega" vs "Megaman X" both weakly matching "megaman", or "Final Fantasy 4"
			// vs "Final Fantasy 6" both reducing to "finalfantasy"), so their metadata is
			// not equivalent. Drop rather than risk writing the wrong parent's metadata.
			conflicts[stem] = resolution{drop: true}
		}
		// winnerCount > 1 && bestScore == 3: tie among exact-name matches; leave unmanaged
		// (equally-named parents carry equivalent metadata, preserving first-wins behavior).
	}
	if len(conflicts) == 0 {
		return children
	}

	filtered := children[:0]
	for i := range children {
		if stem, ok := companionSlugStem(children[i].ResolvedPath); ok {
			if res, conflicted := conflicts[stem]; conflicted &&
				(res.drop || children[i].ParentGameID != res.winner) {
				if stats != nil {
					stats.ConflictingChildSlugs++
				}
				log.Warn().
					Str("system", systemID).
					Str("slug", stem).
					Str("parentGameID", children[i].ParentGameID).
					Str("chosenParentGameID", res.winner).
					Bool("dropped", res.drop).
					Msg("gamelistxml: companion: conflicting child slug, skipping ambiguous parent mapping")
				continue
			}
		}
		filtered = append(filtered, children[i])
	}
	return filtered
}

// mapCompanionParentToResult builds the tag and property writes for a companion parent
// record. Parent records carry no ROM path, so the filesystem artwork fallback is
// skipped cleanly (the stem becomes "." and no fallback names are produced); media
// dirs are therefore not needed here.
func (g *GamelistXMLScraper) mapCompanionParentToResult(p *companionParent) scraper.MapResult {
	result := g.MapToDB(&GamelistRecord{
		SystemRootPath:       p.SystemRootPath,
		AssetRootPath:        p.AssetRootPath,
		Game:                 p.Game,
		RequireExistingImage: p.RequireExistingImage,
	})
	result.TitleProps = append(result.TitleProps, result.MediaProps...)
	result.MediaProps = nil
	return result
}

// processCompanionEntries handles ZaparooCompanion-sourced entries in gamelist.xml.
//
// Phase 1 — parent metadata map: entries with an id attribute and no path are mapped
// to their tags and properties using MapToDB. No new MediaTitle rows are created.
//
// Phase 2 — child enrichment: entries with a parentid attribute and a path are resolved
// to their indexed Media row. The parent's metadata (tags + properties) is upserted
// onto the child's existing MediaTitle. Optional region and lang tags are also written
// to the child Media row.
func (g *GamelistXMLScraper) processCompanionEntries(
	ctx context.Context,
	opts scraper.ScrapeOptions,
	system scraper.ScrapeSystem,
	mdb database.MediaDBI,
	indexes loadRecordIndexes,
	ch chan<- scraper.ScrapeUpdate,
) companionStats {
	parsed, err := g.loadParsedGamelistSystem(ctx, system)
	if err != nil {
		return companionStats{}
	}
	return g.processCompanionEntriesFromParsed(ctx, opts, system, mdb, indexes, parsed, ch, 0, 0)
}

func (g *GamelistXMLScraper) processCompanionEntriesFromParsed(
	ctx context.Context,
	opts scraper.ScrapeOptions,
	system scraper.ScrapeSystem,
	mdb database.MediaDBI,
	indexes loadRecordIndexes,
	parsed parsedGamelistSystem,
	ch chan<- scraper.ScrapeUpdate,
	totalSteps int,
	currentStep int,
) companionStats {
	parents, children := companionEntriesFromParsed(ctx, system, parsed)
	return g.writeCompanionEntries(ctx, opts, system, mdb, indexes, parents, children, ch, totalSteps, currentStep)
}

// writeCompanionEntries writes the parents' metadata to the rows their
// children reach.
func (g *GamelistXMLScraper) writeCompanionEntries(
	ctx context.Context,
	opts scraper.ScrapeOptions,
	system scraper.ScrapeSystem,
	mdb database.MediaDBI,
	indexes loadRecordIndexes,
	parents []companionParent,
	children []companionChild,
	ch chan<- scraper.ScrapeUpdate,
	totalSteps int,
	currentStep int,
) companionStats {
	if len(parents) == 0 && len(children) == 0 {
		log.Debug().Msg("gamelistxml: companion entries not found")
		return companionStats{}
	}

	log.Info().
		Str("system", system.ID).
		Int("parents", len(parents)).
		Int("children", len(children)).
		Msg("gamelistxml: companion: processing entries")

	parentMeta := make(map[string]scraper.MapResult, len(parents))
	for i := range parents {
		p := &parents[i]
		parentMeta[p.GameID] = g.mapCompanionParentToResult(p)
	}
	if len(children) == 0 {
		return companionStats{}
	}

	sentinel := scraper.SentinelTagInfo("gamelist.xml")
	stats := companionStats{WriteStats: scrapeWriteStats{UniqueTitleDBIDs: make(map[int64]struct{})}}
	children = resolveCompanionSlugConflicts(system.ID, parents, children, &stats)

	// Past this point only parentMeta and children are read, so drop the parsed
	// parent entries rather than holding them for the whole loop — 17,418 of
	// them on C64. resolveCompanionSlugConflicts keeps nothing that points at
	// the slice: it copies the names it needs into a local map.
	parentCount := len(parents)
	parents = nil
	lastProgress := time.Now().Add(-scrapeProgressInterval)
	emitProgress := func(force bool) bool {
		if ch == nil {
			return true
		}
		if !force && time.Since(lastProgress) < scrapeProgressInterval {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case ch <- scraper.ScrapeUpdate{
			SystemID:    system.ID,
			Total:       len(children),
			Processed:   stats.Processed,
			Matched:     stats.Matched,
			Skipped:     stats.Skipped,
			TotalSteps:  totalSteps,
			CurrentStep: currentStep,
		}:
			lastProgress = time.Now()
			return true
		}
	}

	defer func() {
		log.Info().
			Str("system", system.ID).
			Int("parents", parentCount).
			Int("children", len(children)).
			Int("processed", stats.Processed).
			Int("matched", stats.Matched).
			Int("skipped", stats.Skipped).
			Int("missing_title_slugs", stats.MissingTitleSlugs).
			Int("missing_title_media", stats.MissingTitleMedia).
			Int("ambiguous_filenames", stats.AmbiguousFilenames).
			Int("unmatched_filenames", stats.UnmatchedFilenames).
			Int("unique_title_writes", stats.UniqueTitleWrites).
			Int("duplicate_title_writes", stats.DuplicateTitles).
			Int("conflicting_title_writes", stats.ConflictingTitleWrites).
			Int("conflicting_child_slugs", stats.ConflictingChildSlugs).
			Bool("force", opts.Force).
			Msg("gamelistxml: companion: finished entries")
		logScrapeWriteStats("gamelistxml: companion write stats", system.ID, &stats.WriteStats)
	}()

	if !emitProgress(true) {
		return stats
	}
	titlePayloadByTitleDBID := make(map[int64]string)
	pendingWrites := make([]database.ScrapeWriteTarget, 0, companionWriteBatchSize)
	flushWrites := func(force bool) bool {
		if len(pendingWrites) == 0 || (!force && len(pendingWrites) < companionWriteBatchSize) {
			return true
		}
		if !emitProgress(force) {
			return false
		}
		succeeded, failed := applyCompanionWriteTargets(ctx, mdb, pendingWrites, &stats.WriteStats)
		stats.Matched += succeeded
		stats.Skipped += failed
		pendingWrites = pendingWrites[:0]
		return emitProgress(force)
	}
	for _, c := range children {
		if waitErr := opts.Pauser.Wait(ctx); waitErr != nil {
			return stats
		}
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		stats.Processed++
		meta, ok := parentMeta[c.ParentGameID]
		if !ok {
			stats.Skipped++
			if !emitProgress(false) {
				return stats
			}
			continue
		}

		matched := matchCompanionChildMedia(system, c, indexes, &stats)
		if len(matched.Media) == 0 {
			stats.Skipped++
			if !emitProgress(false) {
				return stats
			}
			continue
		}
		consumeCompanionMediaMatches(indexes, matched.Media)

		for _, media := range matched.Media {
			write := &database.ScrapeWrite{
				Sentinel:   sentinel,
				TitleTags:  meta.TitleTags,
				TitleProps: meta.TitleProps,
			}
			if matched.MediaLevelWriteSafe {
				write.MediaTags = g.companionChildTags(c)
				write.TagSource = "gamelist.xml"
			}
			applyRunOptions("gamelist.xml", opts, write)
			titlePayloadKey := companionTitlePayloadKey(write)
			if existingKey, ok := titlePayloadByTitleDBID[media.MediaTitleDBID]; !ok {
				titlePayloadByTitleDBID[media.MediaTitleDBID] = titlePayloadKey
				stats.UniqueTitleWrites++
			} else if existingKey == titlePayloadKey {
				// A claiming write keeps its title tags: it claims them for
				// its media row, and leaving them out would withdraw them.
				if write.TagSource == "" {
					write.TitleTags = nil
				}
				write.TitleProps = nil
				stats.DuplicateTitles++
			} else {
				stats.ConflictingTitleWrites++
			}
			pendingWrites = append(pendingWrites, database.ScrapeWriteTarget{
				MediaDBID:      media.DBID,
				MediaTitleDBID: media.MediaTitleDBID,
				Write:          write,
			})
			if !flushWrites(false) {
				return stats
			}
		}
		if !emitProgress(false) {
			return stats
		}
	}
	if !flushWrites(true) {
		return stats
	}
	_ = emitProgress(true)
	return stats
}

func companionTitlePayloadKey(write *database.ScrapeWrite) string {
	if write == nil {
		return ""
	}
	var b strings.Builder
	_, _ = b.WriteString("tags:")
	_, _ = b.WriteString(strconv.Itoa(len(write.TitleTags)))
	for _, tag := range write.TitleTags {
		appendKeyPart(&b, tag.Type)
		appendKeyPart(&b, tag.Tag)
	}
	_, _ = b.WriteString("props:")
	_, _ = b.WriteString(strconv.Itoa(len(write.TitleProps)))
	for _, prop := range write.TitleProps {
		appendKeyPart(&b, prop.TypeTag)
		appendKeyPart(&b, prop.Text)
		appendKeyPart(&b, prop.ContentType)
		if prop.BlobDBID == nil {
			_, _ = b.WriteString("nil;")
			continue
		}
		appendKeyPart(&b, strconv.FormatInt(*prop.BlobDBID, 10))
	}
	return b.String()
}

func appendKeyPart(b *strings.Builder, value string) {
	_, _ = b.WriteString(strconv.Itoa(len(value)))
	_ = b.WriteByte(':')
	_, _ = b.WriteString(value)
	_ = b.WriteByte(';')
}

func applyCompanionWriteTargets(
	ctx context.Context,
	mdb database.MediaDBI,
	targets []database.ScrapeWriteTarget,
	writeStats *scrapeWriteStats,
) (succeeded, failed int) {
	return applyWriteTargets(ctx, mdb, targets, writeStats, "gamelistxml: companion", nil)
}

// applyWriteTargets writes targets in one transaction. When that fails, each
// target is written on its own so one bad row costs only itself; onFailed,
// when set, receives each target that still failed.
func applyWriteTargets(
	ctx context.Context,
	mdb database.MediaDBI,
	targets []database.ScrapeWriteTarget,
	writeStats *scrapeWriteStats,
	label string,
	onFailed func(target database.ScrapeWriteTarget, err error),
) (succeeded, failed int) {
	if len(targets) == 0 {
		return 0, 0
	}
	if batcher, ok := mdb.(database.ScrapeResultBatchApplier); ok {
		writeStart := time.Now()
		err := batcher.ApplyScrapeResults(ctx, targets)
		if err == nil {
			writeStats.recordBatch(targets, time.Since(writeStart))
			return len(targets), 0
		}
		writeStats.BatchFallbacks++
		log.Warn().Err(err).
			Int("targets", len(targets)).
			Msg(label + ": batch write failed, falling back to per-target writes")
	}

	for _, target := range targets {
		writeStart := time.Now()
		err := mdb.ApplyScrapeResult(ctx, target.MediaDBID, target.MediaTitleDBID, target.Write)
		writeStats.recordWrite(target, time.Since(writeStart))
		if err != nil {
			log.Warn().Err(err).
				Int64("mediaDBID", target.MediaDBID).
				Int64("mediaTitleDBID", target.MediaTitleDBID).
				Msg(label + ": write failed")
			failed++
			if onFailed != nil {
				onFailed(target, err)
			}
			continue
		}
		succeeded++
	}
	return succeeded, failed
}

func logScrapeWriteStats(message, systemID string, stats *scrapeWriteStats) {
	log.Info().
		Str("system", systemID).
		Int("writes", stats.Writes).
		Int("batches", stats.Batches).
		Int("batch_fallbacks", stats.BatchFallbacks).
		Dur("total_write_duration", stats.TotalDuration).
		Dur("avg_write_duration", stats.averageDuration()).
		Dur("max_write_duration", stats.MaxDuration).
		Int("media_tag_writes", stats.MediaTags).
		Int("title_tag_writes", stats.TitleTags).
		Int("media_property_writes", stats.MediaProps).
		Int("title_property_writes", stats.TitleProps).
		Int("sentinel_writes", stats.Sentinels).
		Int("unique_title_writes", len(stats.UniqueTitleDBIDs)).
		Int("duplicate_title_writes", stats.Writes-len(stats.UniqueTitleDBIDs)).
		Msg(message)
}

// matchCompanionChildMedia resolves a companion child reference to the media
// rows its parent's metadata should be written to. A ".slug" reference selects
// every row of the named title; otherwise an indexed path, a MiSTer arcade set
// name and finally a unique filename are tried in that order. An empty result
// means the child is unmatched or too ambiguous to write.
func matchCompanionChildMedia(
	system scraper.ScrapeSystem,
	child companionChild,
	indexes loadRecordIndexes,
	stats *companionStats,
) companionMediaMatch {
	filename := filepath.Base(child.ResolvedPath)
	if strings.EqualFold(filepath.Ext(filename), ".slug") {
		slug := strings.ToLower(strings.TrimSuffix(filename, filepath.Ext(filename)))
		title, ok := indexes.AllTitlesBySlug[slug]
		if !ok {
			title, ok = indexes.TitlesBySlug[slug]
		}
		if !ok {
			if stats != nil {
				stats.MissingTitleSlugs++
			}
			return companionMediaMatch{}
		}
		mediaRows := indexes.MediaByTitleDBID[title.DBID]
		if len(mediaRows) == 0 {
			if stats != nil {
				stats.MissingTitleMedia++
			}
			return companionMediaMatch{}
		}
		return companionMediaMatch{Media: cloneMediaRows(mediaRows)}
	}

	if media, _, ok := matchMediaByResolvedPath(indexes, child.ResolvedPath); ok {
		return companionMediaMatch{Media: []database.Media{media}, MediaLevelWriteSafe: true}
	}

	if media, known := arcadeMediaForSet(indexes, child.ResolvedPath); known {
		if media.DBID == 0 {
			return companionMediaMatch{}
		}
		return companionMediaMatch{Media: []database.Media{media}, MediaLevelWriteSafe: true}
	}

	// A scoped run must not reach the filename fallback below: it matches by
	// name across the system, which is outside the requested scope.
	if indexes.Scoped {
		return companionMediaMatch{}
	}

	filenameKey := mediaFilenameKey(child.ResolvedPath)
	matched := indexes.MediaByFilename[filenameKey]
	if len(matched) == 0 {
		if stats != nil {
			stats.UnmatchedFilenames++
		}
		return companionMediaMatch{}
	}
	if len(matched) > 1 {
		if stats != nil {
			stats.AmbiguousFilenames++
		}
		log.Warn().
			Str("system", system.ID).
			Str("path", child.ResolvedPath).
			Str("filename", filename).
			Str("parentGameID", child.ParentGameID).
			Int("matches", len(matched)).
			Msg("gamelistxml: companion: ambiguous child filename matches, skipping")
		return companionMediaMatch{}
	}
	return companionMediaMatch{Media: cloneMediaRows(matched), MediaLevelWriteSafe: true}
}

func cloneMediaRows(rows []database.Media) []database.Media {
	return append([]database.Media(nil), rows...)
}

func consumeCompanionMediaMatches(indexes loadRecordIndexes, mediaRows []database.Media) {
	for _, media := range mediaRows {
		delete(indexes.MediaByPathFold, pathFoldKey(media.Path))
		filenameKey := mediaFilenameKey(media.Path)
		if filenameKey != "" {
			indexes.MediaByFilename[filenameKey] = removeMediaByDBID(indexes.MediaByFilename[filenameKey], media.DBID)
		}
		indexes.MediaByTitleDBID[media.MediaTitleDBID] = removeMediaByDBID(
			indexes.MediaByTitleDBID[media.MediaTitleDBID], media.DBID,
		)
	}
}

func removeMediaByDBID(rows []database.Media, dbid int64) []database.Media {
	for i, row := range rows {
		if row.DBID != dbid {
			continue
		}
		copy(rows[i:], rows[i+1:])
		var zero database.Media
		rows[len(rows)-1] = zero
		return rows[:len(rows)-1]
	}
	return rows
}

func (g *GamelistXMLScraper) companionChildTags(c companionChild) []database.TagInfo {
	var childTags []database.TagInfo
	childTags = g.appendRegionTags(childTags, c.Region)
	childTags = g.appendLangTags(childTags, c.Lang)
	return childTags
}

// mimeFromExt returns a MIME type based on file extension.
func mimeFromExt(path string) string {
	return esmedia.MimeFromExt(path)
}

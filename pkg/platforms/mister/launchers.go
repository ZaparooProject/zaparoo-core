//go:build linux && !android

package mister

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/boolutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/catalog"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgls"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mistermain"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker/activegame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog/log"
)

const (
	f9ConsoleVT             = "1"
	armLauncherVT           = "3"
	scriptConsoleVT         = "2"
	frontendConsoleVT       = "7"
	videoRenderScale        = 33
	scummVMRenderResolution = "640x480"
)

type framebufferMode struct {
	width   int
	height  int
	divisor int
}

var hybridDVDCore = cores.Core{
	ID:         systemdefs.SystemDVDPlayer,
	LauncherID: "HybridDVDPlayer",
	RBF:        "DVD_Player",
	SetName:    "DVD-Player",
	Slots: []cores.Slot{{
		Label: "DVD image",
		Exts:  []string{".iso"},
		Mgl:   &cores.MGLParams{Method: "f", Delay: 2, Index: 0},
	}},
}

var kitrinxNGPCCore = cores.Core{
	ID:         systemdefs.SystemNeoGeoPocketColor,
	LauncherID: "KitrinxNeoGeoPocketColor",
	RBF:        "_Console/NGPC",
	SetName:    "NGPC",
	Slots: []cores.Slot{{
		Label: "ROM",
		Exts:  []string{".ngp", ".ngc", ".npc"},
		Mgl:   &cores.MGLParams{Method: "f", Delay: 2, Index: 1},
	}},
}

var mglIndexingSkippedLaunchers = map[string]struct{}{
	"GenericVideo":             {},
	"MediaCenter":              {},
	"ScummVM":                  {},
	"KitrinxNeoGeoPocketColor": {},
	scriptsLauncherID:          {},
}

// misterDefaultScanExcludes names files MiSTer Main auto-loads or auto-mounts
// by fixed name from a core's games folder, rather than media the user chose:
// numbered boot ROMs/VHDs for cores that load a multipart BIOS, and
// Atari800's SID patch data.
var misterDefaultScanExcludes = []string{
	"boot.rom",
	"boot[0-9].rom",
	"boot.vhd",
	"boot[0-3].vhd",
	"boot.zip/boot.vhd",
	"blank.vhd",
	"blank.zip/blank.vhd",
	"empty_hdd.zip/boot.vhd",
	"sid_data.bin",
}

// misterNoArchiveExtensions are the files MiSTer Main loads through load_core,
// which reads them from disk and cannot reach inside a zip.
var misterNoArchiveExtensions = []string{".mgl", ".mra", ".rbf"}

// arcadeScanFolders are the folders indexed as Arcade media, as declared by
// the catalog. _Utility holds MRAs for test and streaming tools such as
// MiSTercade and Groovy setups.
func arcadeScanFolders() []string {
	definition, err := catalog.Get(systemdefs.SystemArcade)
	if err != nil || len(definition.Folders) == 0 {
		return []string{"_Arcade"}
	}
	return definition.Folders
}

// arcadeOrganizerScanDirectoryExcludes are the directories the MiSTer Arcade
// Organizer script generates: its ORGDIR_DIRECTORIES category folders plus the
// default _Organized container. They hold symlinks (or copies, with
// NO_SYMLINKS) of MRAs that are already indexed under _Arcade. The script can
// write the category folders straight into _Arcade instead of under
// _Organized, so the container name alone is not enough.
var arcadeOrganizerScanDirectoryExcludes = []string{
	"_Organized",
	"_1 0-9",
	"_1 A-E",
	"_1 F-K",
	"_1 L-Q",
	"_1 R-T",
	"_1 U-Z",
	"_2 Region",
	"_3 Collections",
	"_4 Video & Inputs",
	"_5 Extra Software",
}

func checkInZip(path string) string {
	if !strings.HasSuffix(strings.ToLower(path), ".zip") {
		return path
	}

	fileInfo, err := os.Stat(path)
	if err != nil {
		// A token pointing to a zip that isn't present is a user/data condition,
		// not a code fault; keep it out of Sentry. Other stat errors stay visible.
		if os.IsNotExist(err) {
			log.Warn().Err(err).Msgf("zip file not found at path: %s", path)
		} else {
			log.Error().Err(err).Msgf("failed to access the zip file at path: %s", path)
		}
		return path
	}
	if fileInfo.IsDir() {
		log.Error().Msgf("expected a zip file but found a directory: %s", path)
		return path
	}

	zipReader, err := zip.OpenReader(path)
	if err != nil {
		log.Error().Err(err).Msgf("failed to open zip file: %s", path)
		return path
	}
	defer func(zipReader *zip.ReadCloser) {
		err := zipReader.Close()
		if err != nil {
			log.Error().Err(err).Msgf("failed to close zip file: %s", path)
		}
	}(zipReader)

	var firstFilePath string
	matchingFilePath := ""
	zipName := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	for _, file := range zipReader.File {
		if file.FileInfo().IsDir() {
			continue
		}

		if firstFilePath == "" {
			firstFilePath = file.Name
		}

		if strings.EqualFold(strings.TrimSuffix(filepath.Base(file.Name), filepath.Ext(file.Name)), zipName) {
			matchingFilePath = file.Name
			break
		}
	}

	if matchingFilePath != "" {
		log.Debug().Msgf("found matching file: %s", matchingFilePath)
		result := filepath.Join(path, matchingFilePath)
		log.Debug().
			Str("zip", path).
			Str("selected", matchingFilePath).
			Int("total_files", len(zipReader.File)).
			Msg("zip file processed successfully")
		return result
	} else if firstFilePath != "" && len(zipReader.File) == 1 {
		log.Debug().Msgf("found single file in zip archive: %s", firstFilePath)
		result := filepath.Join(path, firstFilePath)
		log.Debug().Str("zip", path).Str("selected", firstFilePath).Msg("single-file zip processed")
		return result
	}

	log.Warn().Str("zip", path).Int("files", len(zipReader.File)).Msgf("no suitable file found in zip archive")
	return path
}

func resolveAmigaVisionVirtualMGLPath(path string) string {
	if filepath.Ext(strings.ToLower(path)) != ".mgl" {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}

	base := filepath.Base(path)
	for _, mglPath := range amigaVisionMGLPaths {
		if !strings.EqualFold(base, filepath.Base(mglPath)) {
			continue
		}
		if _, err := os.Stat(mglPath); err == nil {
			return mglPath
		}
	}
	return path
}

func isAmigaVisionVirtualMGLPath(path string) bool {
	if filepath.Ext(strings.ToLower(path)) != ".mgl" {
		return false
	}
	if !hasAmigaVisionImage(filepath.Dir(path)) {
		return false
	}
	return resolveAmigaVisionVirtualMGLPath(path) != path
}

func launchAmiga(pl platforms.Platform) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	genericLaunch := launch(pl, systemdefs.SystemAmiga)
	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		return genericLaunch(cfg, resolveAmigaVisionVirtualMGLPath(path), opts)
	}
}

func launch(
	pl platforms.Platform, coreID string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchWithOptions(pl, coreID, nil)
}

// launchWithOptions is launch for media that needs OSD options set on the core.
func launchWithOptions(
	pl platforms.Platform, coreID string, options []mgls.Setting,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		// Close console if needed - FPGA cores take over display
		if err := pl.ConsoleManager().Close(); err != nil {
			log.Warn().Err(err).Msg("failed to close console before FPGA launch")
		}

		if filepath.Ext(strings.ToLower(path)) == ".mgl" {
			err := mgls.LaunchBasicFile(path)
			if err != nil {
				return nil, fmt.Errorf("failed to launch generic file: %w", err)
			}
			err = activegame.SetActiveGame(path)
			if err != nil {
				return nil, fmt.Errorf("failed to set active game: %w", err)
			}
			return nil, nil
		}

		s, err := cores.GetCore(coreID)
		if err != nil {
			return nil, fmt.Errorf("failed to get system %s: %w", coreID, err)
		}

		path = checkInZip(path)

		if opts != nil && (opts.SetName != "" || opts.SetNameSameDir != "") {
			sn := *s
			if setNameErr := applySetNameOptions(&sn, opts); setNameErr != nil {
				return nil, setNameErr
			}
			s = &sn
		}

		err = launchGame(cfg, pl, s, path, opts, options...)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		log.Debug().Msgf("setting active game: %s", path)
		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

// arcadePlatform is a small interface for platforms that support arcade setname caching.
type arcadePlatform interface {
	SetArcadeCardLaunch(setname string)
}

// launchArcade provides a specialized launch function for the Arcade system.
// It handles MRA file parsing and setname caching before delegating to the generic launch logic.
func launchArcade(
	pl platforms.Platform, coreID string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	genericLauncher := launch(pl, coreID)

	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		if strings.HasSuffix(strings.ToLower(path), ".mra") {
			if arcadePl, ok := pl.(arcadePlatform); ok {
				mra, err := mgls.ReadMRA(path)
				if err != nil {
					log.Warn().Err(err).Str("path", path).Msg("failed to parse MRA for setname caching")
				} else {
					if mra.SetName != "" {
						arcadePl.SetArcadeCardLaunch(mra.SetName)
					}
					rbf := strings.TrimSpace(mra.Rbf)
					resolved, resolveErr := resolveArcadeMRAPath(path, rbf, pl.RootDirs(cfg))
					if resolveErr != nil {
						log.Warn().Err(resolveErr).Str("path", path).Msg("arcade core not installed")
						return nil, errMissingCore(rbf)
					}
					if resolved != path {
						log.Info().Str("from", path).Str("to", resolved).
							Msg("arcade core missing beside MRA, using copy with core")
						path = resolved
						if opts != nil {
							opts.LaunchedPath = resolved
						}
					}
				}
			}
		}

		return genericLauncher(cfg, path, opts)
	}
}

func launchSinden(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfName string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	// Modern setups (update_all / MrLightgun) deploy Sinden cores to
	// "Light Gun/<Core>-Sinden", older ones to "_Sinden/<Core>_Sinden".
	// Register both; the modern path is preferred when present.
	newRBF := "Light Gun/" + rbfName + "-Sinden"
	oldRBF := "_Sinden/" + rbfName + "_Sinden"
	setName := rbfName + "_Sinden"
	cores.GlobalRBFCache.RegisterAltCore(launcherID, newRBF, oldRBF)

	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		s, err := cores.GetCore(systemID)
		if err != nil {
			return nil, fmt.Errorf("failed to get system %s: %w", systemID, err)
		}
		path = checkInZip(path)

		sn := *s
		if setNameErr := configureAltCoreWithDefaultSetName(
			&sn, launcherID, newRBF, setName, true, opts,
		); setNameErr != nil {
			return nil, setNameErr
		}

		log.Debug().Str("rbf", sn.RBF).Str("launcher", launcherID).Msgf("launching Sinden: %v", sn)

		err = launchGame(cfg, pl, &sn, path, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

// gameAndWatchLauncherID is agg23's Game & Watch core, which plays .gnw files
// from its own RBF rather than the GameNWatch system's stock core.
const (
	gameAndWatchLauncherID = "GameAndWatch"
	gameAndWatchRBF        = "_Console/GameAndWatch"
)

// launchAggGnw registers the core's own RBF. Without it, availability and RBF
// resolution fall back to the GameNWatch system core (_Console/GnW).
func launchAggGnw(pl platforms.Platform) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	cores.GlobalRBFCache.RegisterAltCore(gameAndWatchLauncherID, gameAndWatchRBF)
	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		return launchAggGnwPath(cfg, pl, path, opts)
	}
}

// gameAndWatchCore is the GameNWatch system pointed at agg23's core and its
// .gnw slot.
func gameAndWatchCore() (*cores.Core, error) {
	s, err := cores.GetCore(systemdefs.SystemGameNWatch)
	if err != nil {
		return nil, fmt.Errorf("failed to get GameNWatch system: %w", err)
	}
	sn := *s
	sn.LauncherID = gameAndWatchLauncherID
	sn.RBF = gameAndWatchRBF
	sn.Slots = []cores.Slot{
		{
			Exts: []string{".gnw"},
			Mgl: &cores.MGLParams{
				Delay:  1,
				Method: "f",
				Index:  0,
			},
		},
	}
	return &sn, nil
}

func launchAggGnwPath(
	cfg *config.Instance, pl platforms.Platform, path string, opts *platforms.LaunchOptions,
) (*os.Process, error) {
	sn, err := gameAndWatchCore()
	if err != nil {
		return nil, err
	}
	path = checkInZip(path)

	err = launchGame(cfg, pl, sn, path, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to launch game: %w", err)
	}

	err = activegame.SetActiveGame(path)
	if err != nil {
		return nil, fmt.Errorf("failed to set active game: %w", err)
	}
	return nil, nil //nolint:nilnil // MiSTer launches don't return a process handle
}

func validSetName(name string) bool {
	if name == "" || len(name) > 31 {
		return false
	}
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		if i > 0 && (r == '_' || r == '-' || r == ' ') {
			continue
		}
		return false
	}
	return true
}

func parseSetNameSameDir(value string) (bool, error) {
	sameDir, ok := boolutil.Parse(value)
	if !ok {
		return false, fmt.Errorf("invalid set_name_same_dir value %q", value)
	}
	return sameDir, nil
}

// launchGameFn is replaced by tests to see the core a launcher loads.
var launchGameFn = mgls.LaunchGameWithOptions

// customCoreExpecter is told which system a launch is loading a replacement
// core for, since that core may report a name nothing knows. An empty system
// means the launch loads no replacement.
type customCoreExpecter interface {
	expectCustomCore(systemID string)
}

// launchGame is how every MiSTer launcher loads a game, so that a derived
// launcher's replacement core reaches all of them.
func launchGame(
	cfg *config.Instance,
	pl platforms.Platform,
	core *cores.Core,
	path string,
	opts *platforms.LaunchOptions,
	settings ...mgls.Setting,
) error {
	if opts != nil && opts.LoadPath != "" {
		if _, rbfs := cores.GlobalRBFCache.Count(); rbfs > 0 {
			if _, ok := cores.GlobalRBFCache.GetByMglPath(opts.LoadPath); !ok {
				return errMissingCore(opts.LoadPath)
			}
		}
		custom := *core
		custom.LoadPath = opts.LoadPath
		core = &custom
	}
	// Every launch replaces the expectation, so an older one cannot claim the
	// core this launch loads.
	var systemID string
	if core.LoadPath != "" {
		systemID = opts.LoadPathSystemID
	}
	expectCustomCore(pl, systemID)
	if err := launchGameFn(cfg, pl, core, path, settings); err != nil {
		expectCustomCore(pl, "")
		return err
	}
	return nil
}

func expectCustomCore(pl platforms.Platform, systemID string) {
	if expecter, ok := pl.(customCoreExpecter); ok {
		expecter.expectCustomCore(systemID)
	}
}

func applySetNameOptions(core *cores.Core, opts *platforms.LaunchOptions) error {
	if opts == nil {
		return nil
	}

	var sameDir bool
	if opts.SetNameSameDir != "" {
		var err error
		sameDir, err = parseSetNameSameDir(opts.SetNameSameDir)
		if err != nil {
			return err
		}
	}

	if opts.SetName != "" {
		if !validSetName(opts.SetName) {
			return fmt.Errorf("invalid set_name %q", opts.SetName)
		}
		core.SetName = opts.SetName
		core.SetNameSameDir = false
	}
	if opts.SetNameSameDir != "" {
		core.SetNameSameDir = sameDir
	}
	return nil
}

func launchAltCore(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfPath string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchAltCoreCandidates(pl, launcherID, systemID, rbfPath)
}

func launchAltCoreCandidates(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfPath string,
	fallbackRBFPaths ...string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchAltCoreWithDefaultSetName(
		pl, launcherID, systemID, rbfPath, "", false, fallbackRBFPaths...,
	)
}

func launchDB9Core(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfName string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchAltCore(pl, launcherID, systemID, "_Console/"+rbfName+"_<date>_<hash>_DB9")
}

func retroAchievementsSetName(launcherID string) (string, bool) {
	switch launcherID {
	case "RAAtari2600", "RAAtari7800":
		return "RA_Atari7800", true
	case "RAFDS":
		return "RA_FDS", true
	case "RAGameboy":
		return "RA_Gameboy", true
	case "RAGameboyColor":
		return "RA_GBC", true
	case "RAGameGear":
		return "RA_GameGear", true
	case "RASuperGameboy":
		return "RA_SGB", true
	case "RAGBA":
		return "RA_GBA", true
	case "RAMegaCD":
		return "RA_MegaCD", true
	case "RAMegaDrive":
		return "RA_MegaDrive", true
	case "RANeoGeo":
		return "RA_NeoGeo", true
	case "RANeoGeoCD":
		return "RA_NeoGeoCD", true
	case "RANES":
		return "RA_NES", true
	case "RANintendo64":
		return "RA_N64", true
	case "RAPSX":
		return "RA_PSX", true
	case "RAS32X":
		return "RA_S32X", true
	case "RASMS":
		return "RA_SMS", true
	case "RASNES":
		return "RA_SNES", true
	case "RASaturn":
		return "RA_Saturn", true
	case "RATurboGrafx16":
		return "RA_TurboGrafx16", true
	case "RATurboGrafx16CD":
		return "RA_TurboGrafx16CD", true
	default:
		return "", false
	}
}

// altCorePath is a registered alt core RBF path split for classification.
// lowerName is precomputed because most rules need a case-insensitive check
// and CreateLaunchers reruns on every Launchers call.
type altCorePath struct {
	dir       string
	lowerName string
}

func newAltCorePath(rbfPath string) altCorePath {
	dir, shortName := splitAltCorePath(rbfPath)
	return altCorePath{dir: dir, lowerName: strings.ToLower(shortName)}
}

// altCoreGroupRule classifies a launcher by the RBF paths it registers with the
// global cache. Paths are ground truth: the launcher ID is not, because IDs
// like DB9DualRAMPSX and PWM2XPSX belong to more than one family and no prefix
// rule can express that.
type altCoreGroupRule struct {
	match func(p altCorePath) bool
	group string
}

// altCoreGroupRules is ordered. Primary families (the distribution a core came
// from) come first so Groups[0] identifies the family; secondary attributes
// like dual-SDRAM follow. Callers such as the browse scheme map read Groups[0].
var altCoreGroupRules = []altCoreGroupRule{
	{
		group: shared.LauncherGroupRetroAchievements,
		match: func(p altCorePath) bool { return dirWithin(p.dir, "_RA_Cores/Cores") },
	},
	{
		group: shared.LauncherGroupLLAPI,
		match: func(p altCorePath) bool { return dirWithin(p.dir, "_LLAPI") },
	},
	{
		group: shared.LauncherGroupSinden,
		match: func(p altCorePath) bool {
			return dirWithin(p.dir, "Light Gun") || dirWithin(p.dir, "_Sinden")
		},
	},
	{
		// The PWM database sorts overclocked builds into a _Turbo subfolder.
		group: shared.LauncherGroupPWM,
		match: func(p altCorePath) bool { return dirWithin(p.dir, "_ConsolePWM") },
	},
	{
		group: shared.LauncherGroupUnstable,
		match: func(p altCorePath) bool { return strings.Contains(p.lowerName, "_unstable_") },
	},
	{
		group: shared.LauncherGroupDB9,
		match: func(p altCorePath) bool { return strings.HasSuffix(p.lowerName, "_db9") },
	},
	{
		group: shared.LauncherGroupDualRAM,
		match: func(p altCorePath) bool {
			return dirWithin(p.dir, "_Console (Dual SDRAM)") ||
				strings.Contains(p.lowerName, "_dualsdram")
		},
	},
}

func splitAltCorePath(rbfPath string) (dir, shortName string) {
	if idx := strings.LastIndex(rbfPath, "/"); idx >= 0 {
		return rbfPath[:idx], rbfPath[idx+1:]
	}
	return "", rbfPath
}

// dirWithin reports whether dir is want or a folder inside it.
func dirWithin(dir, want string) bool {
	if strings.EqualFold(dir, want) {
		return true
	}
	return len(dir) > len(want) && strings.EqualFold(dir[:len(want)+1], want+"/")
}

// altCoreGroups returns the config groups a launcher belongs to, derived from
// every RBF path it registered. A launcher with no registered paths is a stock
// core launcher and gets no group.
func altCoreGroups(launcherID string, scratch []altCorePath) ([]string, []altCorePath) {
	rbfPaths := cores.GlobalRBFCache.AltCorePaths(launcherID)
	if len(rbfPaths) == 0 {
		return nil, scratch
	}

	paths := scratch[:0]
	for _, rbfPath := range rbfPaths {
		paths = append(paths, newAltCorePath(rbfPath))
	}

	var groups []string
	for _, rule := range altCoreGroupRules {
		for _, path := range paths {
			if rule.match(path) {
				groups = append(groups, rule.group)
				break
			}
		}
	}
	return groups, paths
}

// applyAltCoreLauncherGroups tags every alt core launcher with the groups its
// registered RBF paths imply. Must run after the launcher slice is built, since
// the launch constructors are what register those paths.
func applyAltCoreLauncherGroups(launchers []platforms.Launcher) []platforms.Launcher {
	var scratch []altCorePath
	for i := range launchers {
		var groups []string
		groups, scratch = altCoreGroups(launchers[i].ID, scratch)
		if len(groups) == 0 {
			continue
		}
		launchers[i].Groups = append(launchers[i].Groups, groups...)
	}
	return launchers
}

func launchRetroAchievementsCore(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfPath string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchAltCoreWithDefinition(pl, retroAchievementsCore(launcherID, systemID, rbfPath))
}

// retroAchievementsCore keeps the RA core's settings and saves under its own
// set name. same_dir is required even for systems sharing another core's RBF:
// without it Main's home folder becomes games/<set name>, which does not
// exist, and the relative MGL file path cannot be resolved through it.
func retroAchievementsCore(launcherID, systemID, rbfPath string) *cores.Core {
	setName, ok := retroAchievementsSetName(launcherID)
	if !ok {
		log.Warn().Str("launcher", launcherID).Msg("missing RetroAchievements set name")
	}
	return &cores.Core{
		ID: systemID, LauncherID: launcherID, RBF: rbfPath,
		SetName: setName, SetNameSameDir: true,
	}
}

func configureAltCoreWithDefaultSetName(
	core *cores.Core,
	launcherID string,
	rbfPath string,
	setName string,
	setNameSameDir bool,
	opts *platforms.LaunchOptions,
) error {
	core.LauncherID = launcherID
	core.RBF = rbfPath
	if setName != "" {
		core.SetName = setName
		core.SetNameSameDir = setNameSameDir
	}
	return applySetNameOptions(core, opts)
}

func launchAltCoreWithDefaultSetName(
	pl platforms.Platform,
	launcherID string,
	systemID string,
	rbfPath string,
	setName string,
	setNameSameDir bool,
	fallbackRBFPaths ...string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return launchAltCoreWithDefinition(pl, &cores.Core{
		ID: systemID, LauncherID: launcherID, RBF: rbfPath,
		SetName: setName, SetNameSameDir: setNameSameDir,
	}, fallbackRBFPaths...)
}

func configureAltCoreDefinition(core, definition *cores.Core, opts *platforms.LaunchOptions) error {
	// Alternate implementations can use a different file-transfer protocol or
	// accept extensions the primary core does not support.
	if definition.Slots != nil {
		core.Slots = definition.Slots
	}
	return configureAltCoreWithDefaultSetName(
		core, definition.LauncherID, definition.RBF, definition.SetName, definition.SetNameSameDir, opts,
	)
}

func launchAltCoreWithDefinition(
	pl platforms.Platform,
	definition *cores.Core,
	fallbackRBFPaths ...string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	// Register alt core during launcher creation.
	rbfPaths := make([]string, 0, 1+len(fallbackRBFPaths))
	rbfPaths = append(rbfPaths, definition.RBF)
	rbfPaths = append(rbfPaths, fallbackRBFPaths...)
	cores.GlobalRBFCache.RegisterAltCore(definition.LauncherID, rbfPaths...)

	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		s, err := cores.GetCore(definition.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get system %s: %w", definition.ID, err)
		}
		path = checkInZip(path)

		sn := *s
		if setNameErr := configureAltCoreDefinition(&sn, definition, opts); setNameErr != nil {
			return nil, setNameErr
		}

		// A different media protocol cannot safely fall back to the primary RBF.
		if definition.Slots != nil && (opts == nil || opts.LoadPath == "") {
			if _, ok := cores.GlobalRBFCache.ResolveLauncherStrict(cfg, definition.LauncherID, definition.ID); !ok {
				corePath := misterExpectedCorePath(cfg, definition.LauncherID, definition.ID)
				log.Warn().Str("launcher", definition.LauncherID).Str("rbf", corePath).
					Msg("alternate core not installed")
				return nil, errMissingCore(corePath)
			}
		}

		log.Debug().Str("rbf", sn.RBF).Str("launcher", definition.LauncherID).Msgf("launching alt core: %v", sn)

		err = launchGame(cfg, pl, &sn, path, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

func launchDOS(pl platforms.Platform) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		if filepath.Ext(strings.ToLower(path)) == ".mgl" {
			err := mgls.LaunchBasicFile(path)
			if err != nil {
				return nil, fmt.Errorf("failed to launch generic file: %w", err)
			}
			err = activegame.SetActiveGame(path)
			if err != nil {
				return nil, fmt.Errorf("failed to set active game: %w", err)
			}
			return nil, nil
		}

		s, err := cores.GetCore("ao486")
		if err != nil {
			return nil, fmt.Errorf("failed to get ao486 system: %w", err)
		}

		path = checkInZip(path)

		err = launchGame(cfg, pl, s, path, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		log.Debug().Msgf("setting active game: %s", path)
		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

func pico8CartTest(_ *config.Instance, path string) bool {
	lowerPath := strings.ToLower(path)
	return strings.HasSuffix(lowerPath, ".p8") || strings.HasSuffix(lowerPath, ".p8.png")
}

func atari2600BinTest(_ *config.Instance, path string) bool {
	lowerPath := strings.ToLower(path)
	// Path matching checks the launcher's folders under the root dirs before
	// it consults this test. Both Atari 2600 launchers also list ATARI7800,
	// so this only tells a 2600 .bin apart by its Atari 2600 folder.
	if (strings.Contains(lowerPath, "/atari2600/") ||
		strings.Contains(lowerPath, "/atari 2600/")) &&
		filepath.Ext(lowerPath) == ".bin" {
		return true
	}
	return false
}

func applyAtari2600Slots(core *cores.Core) {
	core.Slots = []cores.Slot{
		{
			Exts: []string{".a26", ".bin"},
			Mgl: &cores.MGLParams{
				Delay:  1,
				Method: "f",
				Index:  1,
			},
		},
	}
}

func configureAtari2600AltCore(
	core *cores.Core,
	launcherID string,
	rbfPath string,
	opts *platforms.LaunchOptions,
) error {
	core.LauncherID = launcherID
	core.RBF = rbfPath
	if setName, ok := retroAchievementsSetName(launcherID); ok {
		core.SetName = setName
		core.SetNameSameDir = true
	}
	if setNameErr := applySetNameOptions(core, opts); setNameErr != nil {
		return setNameErr
	}
	applyAtari2600Slots(core)
	return nil
}

func launchAtari2600(
	pl platforms.Platform,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		s, err := cores.GetCore(systemdefs.SystemAtari2600)
		if err != nil {
			return nil, fmt.Errorf("failed to get Atari2600 system: %w", err)
		}
		path = checkInZip(path)

		sn := *s
		if setNameErr := applySetNameOptions(&sn, opts); setNameErr != nil {
			return nil, setNameErr
		}
		applyAtari2600Slots(&sn)

		err = launchGame(cfg, pl, &sn, path, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

func launchAtari2600AltCore(
	pl platforms.Platform,
	launcherID string,
	rbfPath string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	cores.GlobalRBFCache.RegisterAltCore(launcherID, rbfPath)

	return func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		s, err := cores.GetCore(systemdefs.SystemAtari2600)
		if err != nil {
			return nil, fmt.Errorf("failed to get Atari2600 system: %w", err)
		}
		path = checkInZip(path)

		sn := *s
		if configureErr := configureAtari2600AltCore(&sn, launcherID, rbfPath, opts); configureErr != nil {
			return nil, configureErr
		}

		err = launchGame(cfg, pl, &sn, path, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to launch game: %w", err)
		}

		err = activegame.SetActiveGame(path)
		if err != nil {
			return nil, fmt.Errorf("failed to set active game: %w", err)
		}
		return nil, nil
	}
}

func resolveFramebufferMode(
	opts *platforms.LaunchOptions,
	defaultScale int,
	defaultResolution string,
) (framebufferMode, error) {
	var renderScale *int
	renderResolution := ""
	if opts != nil {
		renderScale = opts.RenderScale
		renderResolution = opts.RenderResolution
	}
	if renderScale != nil && renderResolution != "" {
		return framebufferMode{}, errors.New("render_scale and render_resolution are mutually exclusive")
	}
	if renderScale == nil && renderResolution == "" {
		if defaultScale > 0 {
			renderScale = &defaultScale
		} else {
			renderResolution = defaultResolution
		}
	}

	if renderScale != nil {
		divisors := map[int]int{100: 1, 50: 2, 33: 3, 25: 4}
		divisor, ok := divisors[*renderScale]
		if !ok {
			return framebufferMode{}, fmt.Errorf(
				"unsupported MiSTer render_scale %d: use 25, 33, 50, or 100", *renderScale,
			)
		}
		return framebufferMode{divisor: divisor}, nil
	}

	width, height, err := config.ValidateRenderResolution(renderResolution)
	if err != nil {
		return framebufferMode{}, fmt.Errorf("validate MiSTer render_resolution: %w", err)
	}
	return framebufferMode{width: width, height: height}, nil
}

func applyFramebufferMode(mode framebufferMode, format string) error {
	if mode.divisor > 0 {
		if err := mistermain.SetFramebufferScaled(mode.divisor, format); err != nil {
			return fmt.Errorf("set scaled framebuffer: %w", err)
		}
		return nil
	}
	if err := mistermain.SetFramebufferExact(mode.width, mode.height, format); err != nil {
		return fmt.Errorf("set exact framebuffer: %w", err)
	}
	return nil
}

// buildFvpCommand constructs the command for launching fvp video player.
func buildFvpCommand(ctx context.Context, path string) *exec.Cmd {
	fvpBinary := filepath.Join(misterconfig.LinuxDir, "fvp")
	cmd := exec.CommandContext( //nolint:gosec // Path comes from internal launcher system, not user input
		ctx,
		fvpBinary,
		"-f", // Fullscreen mode
		// "-j", "1", // Jump every 1 video frame for slow machines
		"-u", // Record A/V diff after first few frames
		"-s", // Always synchronize audio/video
		path,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true, // Create new session for proper TTY control
	}
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+misterconfig.LinuxDir)
	return cmd
}

func launchVideo(pl *Platform) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return func(_ *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		return playWithFvp(pl, path, opts, tracker.VideoLauncherID)
	}
}

// playWithFvp plays path with fvp. launcherID is the launcher the active
// media was recorded under, so the process exit clears the right media when
// MediaCenter hands a file to fvp.
func playWithFvp(
	pl *Platform, path string, opts *platforms.LaunchOptions, launcherID string,
) (*os.Process, error) {
	if path == "" {
		return nil, errors.New("no path specified")
	}

	framebuffer, err := resolveFramebufferMode(opts, videoRenderScale, "")
	if err != nil {
		return nil, fmt.Errorf("resolve video render size: %w", err)
	}

	log.Info().Str("path", path).Msg("video playback starting")

	// Capture launcher context for staleness detection and cancellation
	launcherCtx := pl.launcherManager.GetContext()

	// Setup console environment (FPGA check, console switch, cleanup)
	cm, err := setupConsoleEnvironment(launcherCtx, pl)
	if err != nil {
		return nil, err
	}

	if modeErr := applyFramebufferMode(framebuffer, mistermain.VideoModeFormatRGB32); modeErr != nil {
		_ = cm.Close()
		return nil, fmt.Errorf("failed to set video render size: %w", modeErr)
	}

	log.Info().Str("path", path).Msg("launching video with fvp")

	var finished func()
	if opts != nil {
		finished = opts.MediaFinished
	}

	cmd := buildFvpCommand(launcherCtx, path)

	// Build cleanup function that will be called on completion/crash
	restoreFunc := createConsoleRestoreFunc(cm)

	// Start process and manage lifecycle
	return runTrackedProcess(pl, cmd, restoreFunc, "fvp", trackedExit{
		launcherID:    launcherID,
		mediaFinished: finished,
	})
}

// buildScummVMCommand constructs the command for launching ScummVM.
func buildScummVMCommand(ctx context.Context, scummvmBinary, targetID string) *exec.Cmd {
	cmd := exec.CommandContext( //nolint:gosec // G204: launcher's purpose is to execute content
		ctx,
		"taskset", "03", // CPU affinity: cores 0-1
		scummvmBinary,
		"--opl-driver=db",
		"--output-rate=48000",
		targetID,
	)

	// ScummVM's SDL VT backend requires the inherited session. Unlike FVP,
	// starting it in a new session causes an immediate SIGHUP on MiSTer. A
	// separate process group preserves that session while allowing descendant cleanup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		"HOME="+scummvmBaseDir,
		"LD_LIBRARY_PATH="+filepath.Join(scummvmBaseDir, "arm-linux-gnueabihf")+":"+
			filepath.Join(scummvmBaseDir, "arm-linux-gnueabihf", "pulseaudio"),
	)

	// Set working directory to ScummVM base
	cmd.Dir = scummvmBaseDir

	return cmd
}

// launchScummVM returns a launcher function for ScummVM games on MiSTer.
func launchScummVM(pl *Platform) func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
	return func(_ *config.Instance, path string, opts *platforms.LaunchOptions) (*os.Process, error) {
		if path == "" {
			return nil, errors.New("no path specified")
		}

		// Extract game target ID from virtual path: scummvm://targetid/Game Name
		targetID, err := virtualpath.ExtractSchemeID(path, shared.SchemeScummVM)
		if err != nil {
			return nil, fmt.Errorf("failed to extract ScummVM target ID from path: %w", err)
		}

		if targetID == "" {
			return nil, errors.New("no ScummVM target ID specified in path")
		}

		framebuffer, err := resolveFramebufferMode(opts, 0, scummVMRenderResolution)
		if err != nil {
			return nil, fmt.Errorf("resolve ScummVM render size: %w", err)
		}

		log.Info().Str("target", targetID).Msg("ScummVM game launching")

		// Find ScummVM binary
		scummvmBinary, err := findScummVMBinary()
		if err != nil {
			return nil, fmt.Errorf("failed to find ScummVM binary: %w", err)
		}

		// Capture launcher context for staleness detection and cancellation
		launcherCtx := pl.launcherManager.GetContext()

		// Setup console environment (FPGA check, console switch, cleanup)
		cm, err := setupConsoleEnvironment(launcherCtx, pl)
		if err != nil {
			return nil, err
		}

		if modeErr := applyFramebufferMode(framebuffer, mistermain.VideoModeFormatRGB16); modeErr != nil {
			_ = cm.Close()
			return nil, fmt.Errorf("failed to set ScummVM render size: %w", modeErr)
		}

		// Start MIDIMeister if available
		midiStarted := false
		if err := startMIDIMeister(); err != nil {
			log.Warn().Err(err).Msg("failed to start MIDIMeister, continuing without MIDI support")
		} else if shouldStartMIDIMeister() {
			midiStarted = true
		}

		log.Info().Str("binary", scummvmBinary).Str("target", targetID).Msg("launching ScummVM")

		cmd := buildScummVMCommand(launcherCtx, scummvmBinary, targetID)

		// Build cleanup function that will be called on completion/crash
		restoreFunc := createConsoleRestoreFunc(cm)

		// Wrap restore to also stop MIDI if we started it
		restoreWithMIDI := func() {
			if midiStarted {
				stopMIDIMeister()
			}
			restoreFunc()
		}

		// Start process and manage lifecycle (wraps with nice/setsid)
		return runTrackedProcess(pl, cmd, restoreWithMIDI, "scummvm", trackedExit{
			launcherID: tracker.ScummVMLauncherID,
		})
	}
}

func scummVMKill(keyboardPress func(string) error) func(*config.Instance) error {
	return func(_ *config.Instance) error {
		if err := keyboardPress("{ctrl+q}"); err != nil {
			return fmt.Errorf("failed to send ctrl+q: %w", err)
		}
		return nil
	}
}

// createScummVMLauncher creates a Launcher definition for ScummVM games.
func createScummVMLauncher(pl *Platform) platforms.Launcher {
	return platforms.Launcher{
		ID:                 tracker.ScummVMLauncherID,
		SystemID:           systemdefs.SystemScummVM,
		Schemes:            []string{shared.SchemeScummVM},
		Test:               shared.SchemeIDTest(shared.SchemeScummVM),
		SkipFilesystemScan: true,
		Lifecycle:          platforms.LifecycleTracked,
		Scanner:            scanScummVMGames,
		Launch:             launchScummVM(pl),
		// ScummVM needs a keyboard-triggered graceful exit to avoid VT locks.
		// Shared process lifecycle code owns waiting and timeout escalation.
		Kill: scummVMKill(pl.KeyboardPress),
	}
}

// createVideoLauncher creates a Launcher definition for fvp video playback.
// fvpExtensions are the video files fvp plays.
var fvpExtensions = []string{".mp4", ".mkv", ".avi", ".mov", ".webm"}

func createVideoLauncher(pl *Platform) platforms.Launcher {
	return platforms.Launcher{
		ID:         tracker.VideoLauncherID,
		SystemID:   systemdefs.SystemVideo,
		Folders:    []string{"Video", "Movies", "TV"},
		Extensions: fvpExtensions,
		Lifecycle:  platforms.LifecycleTracked,
		Launch:     launchVideo(pl),
	}
}

func enableMGLIndexing(launchers []platforms.Launcher) []platforms.Launcher {
	for i := range launchers {
		launcher := &launchers[i]
		if !launcherSupportsFolderMGL(launcher) || launcherHasExtension(launcher, ".mgl") {
			continue
		}
		launcher.Extensions = append(launcher.Extensions, ".mgl")
	}

	return launchers
}

func applyCatalogScanMetadata(launchers []platforms.Launcher) []platforms.Launcher {
	for i := range launchers {
		definition, err := catalog.Get(launchers[i].ID)
		if err != nil {
			continue
		}
		launchers[i].Folders = definition.Folders
		launchers[i].Extensions = definition.Extensions
	}
	return launchers
}

func applyDefaultScanExcludes(launchers []platforms.Launcher) []platforms.Launcher {
	for i := range launchers {
		launcher := &launchers[i]
		if launcher.SystemID == "" || len(launcher.Folders) == 0 || launcher.SkipFilesystemScan {
			continue
		}
		launcher.ScanExcludes = append(launcher.ScanExcludes, misterDefaultScanExcludes...)
	}
	return launchers
}

func applyNoArchiveExtensions(launchers []platforms.Launcher) []platforms.Launcher {
	for i := range launchers {
		launchers[i].NoArchiveExtensions = misterNoArchiveExtensions
	}
	return launchers
}

func launcherSupportsFolderMGL(launcher *platforms.Launcher) bool {
	if _, skipped := mglIndexingSkippedLaunchers[launcher.ID]; skipped {
		return false
	}
	return launcher.SystemID != "" && len(launcher.Folders) > 0 &&
		!launcher.SkipFilesystemScan && launcher.Launch != nil
}

func launcherHasExtension(launcher *platforms.Launcher, extension string) bool {
	for _, ext := range launcher.Extensions {
		if strings.EqualFold(ext, extension) {
			return true
		}
	}
	return false
}

// Prefer the installed stable implementation without changing either launcher's
// identity. Explicit launcher selections and their setnames remain untouched.
func prioritizeNGPCCore(cfg *config.Instance, launchers []platforms.Launcher) []platforms.Launcher {
	kitrinx, jotego := -1, -1
	for i := range launchers {
		switch launchers[i].ID {
		case kitrinxNGPCCore.LauncherID:
			kitrinx = i
		case systemdefs.SystemNeoGeoPocketColor:
			jotego = i
		}
	}
	if kitrinx >= 0 && jotego >= 0 {
		_, installed := cores.GlobalRBFCache.ResolveLauncherStrict(cfg, kitrinxNGPCCore.LauncherID, kitrinxNGPCCore.ID)
		if (installed && kitrinx > jotego) || (!installed && jotego > kitrinx) {
			launchers[kitrinx], launchers[jotego] = launchers[jotego], launchers[kitrinx]
		}
	}
	return launchers
}

// CreateLaunchers creates all standard MiSTer launchers for the given platform.
// This is exported for use by MiSTeX and other MiSTer variants.
func CreateLaunchers(pl platforms.Platform) []platforms.Launcher {
	launchers := []platforms.Launcher{
		// Consoles
		{
			ID:         systemdefs.System3DO,
			SystemID:   systemdefs.System3DO,
			Folders:    []string{"3DO"},
			Extensions: []string{".iso", ".cue", ".chd"},
			Launch:     launch(pl, systemdefs.System3DO),
		},
		{
			ID:       "DualRAM3DO",
			SystemID: systemdefs.System3DO,
			Launch:   launchAltCore(pl, "DualRAM3DO", systemdefs.System3DO, "_Console (Dual SDRAM)/3DO"),
		},
		{
			ID:         systemdefs.SystemAdventureVision,
			SystemID:   systemdefs.SystemAdventureVision,
			Folders:    []string{"AVision"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemAdventureVision),
		},
		{
			ID:       "DB9AdventureVision",
			SystemID: systemdefs.SystemAdventureVision,
			Launch:   launchDB9Core(pl, "DB9AdventureVision", systemdefs.SystemAdventureVision, "AdventureVision"),
		},
		{
			ID:         systemdefs.SystemArcadia,
			SystemID:   systemdefs.SystemArcadia,
			Folders:    []string{"Arcadia"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemArcadia),
		},
		{
			ID:         systemdefs.SystemAmigaCD32,
			SystemID:   systemdefs.SystemAmigaCD32,
			Folders:    []string{"AmigaCD32"},
			Extensions: []string{".cue", ".chd", ".iso"},
			Launch:     launch(pl, systemdefs.SystemAmigaCD32),
		},
		{
			ID:         systemdefs.SystemAstrocade,
			SystemID:   systemdefs.SystemAstrocade,
			Folders:    []string{"Astrocade"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemAstrocade),
		},
		{
			ID:       "DB9Astrocade",
			SystemID: systemdefs.SystemAstrocade,
			Launch:   launchDB9Core(pl, "DB9Astrocade", systemdefs.SystemAstrocade, "Astrocade"),
		},
		{
			ID:         systemdefs.SystemAtari2600,
			SystemID:   systemdefs.SystemAtari2600,
			Folders:    []string{"ATARI7800", "Atari2600"},
			Extensions: []string{".a26"},
			Launch:     launchAtari2600(pl),
			Test:       atari2600BinTest,
		},
		{
			ID:         "RAAtari2600",
			SystemID:   systemdefs.SystemAtari2600,
			Folders:    []string{"ATARI7800", "Atari2600"},
			Extensions: []string{".a26"},
			Launch:     launchAtari2600AltCore(pl, "RAAtari2600", "_RA_Cores/Cores/Atari7800"),
			Test:       atari2600BinTest,
		},
		{
			ID:       "LLAPIAtari2600",
			SystemID: systemdefs.SystemAtari2600,
			Launch:   launchAltCore(pl, "LLAPIAtari2600", systemdefs.SystemAtari2600, "_LLAPI/Atari7800_LLAPI"),
		},
		{
			ID:         systemdefs.SystemAtari5200,
			SystemID:   systemdefs.SystemAtari5200,
			Folders:    []string{"ATARI5200"},
			Extensions: []string{".car", ".a52", ".bin", ".rom"},
			Launch:     launch(pl, systemdefs.SystemAtari5200),
		},
		{
			ID:       "DB9Atari5200",
			SystemID: systemdefs.SystemAtari5200,
			Launch:   launchDB9Core(pl, "DB9Atari5200", systemdefs.SystemAtari5200, "Atari5200"),
		},
		{
			ID:         systemdefs.SystemAtari7800,
			SystemID:   systemdefs.SystemAtari7800,
			Folders:    []string{"ATARI7800"},
			Extensions: []string{".a78", ".bin"},
			Launch:     launch(pl, systemdefs.SystemAtari7800),
		},
		{
			ID:       "RAAtari7800",
			SystemID: systemdefs.SystemAtari7800,
			Launch: launchRetroAchievementsCore(pl,
				"RAAtari7800", systemdefs.SystemAtari7800, "_RA_Cores/Cores/Atari7800",
			),
		},
		{
			ID:       "DB9Atari7800",
			SystemID: systemdefs.SystemAtari7800,
			Launch:   launchDB9Core(pl, "DB9Atari7800", systemdefs.SystemAtari7800, "Atari7800"),
		},
		{
			ID:       "LLAPIAtari7800",
			SystemID: systemdefs.SystemAtari7800,
			Launch:   launchAltCore(pl, "LLAPIAtari7800", systemdefs.SystemAtari7800, "_LLAPI/Atari7800_LLAPI"),
		},
		{
			ID:         systemdefs.SystemAtariLynx,
			SystemID:   systemdefs.SystemAtariLynx,
			Folders:    []string{"AtariLynx"},
			Extensions: []string{".lnx"},
			Launch:     launch(pl, systemdefs.SystemAtariLynx),
		},
		{
			ID:       "DB9AtariLynx",
			SystemID: systemdefs.SystemAtariLynx,
			Launch:   launchDB9Core(pl, "DB9AtariLynx", systemdefs.SystemAtariLynx, "AtariLynx"),
		},
		{
			ID:         systemdefs.SystemCasioPV1000,
			SystemID:   systemdefs.SystemCasioPV1000,
			Folders:    []string{"Casio_PV-1000"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemCasioPV1000),
		},
		{
			ID:       "DB9CasioPV1000",
			SystemID: systemdefs.SystemCasioPV1000,
			Launch:   launchDB9Core(pl, "DB9CasioPV1000", systemdefs.SystemCasioPV1000, "Casio_PV-1000"),
		},
		{
			ID:         systemdefs.SystemCDI,
			SystemID:   systemdefs.SystemCDI,
			Folders:    []string{"CD-i"},
			Extensions: []string{".cue", ".chd"},
			Launch:     launch(pl, systemdefs.SystemCDI),
		},
		{
			ID:       "DB9CDI",
			SystemID: systemdefs.SystemCDI,
			Launch:   launchDB9Core(pl, "DB9CDI", systemdefs.SystemCDI, "CDi"),
		},
		{
			ID:         systemdefs.SystemChannelF,
			SystemID:   systemdefs.SystemChannelF,
			Folders:    []string{"ChannelF"},
			Extensions: []string{".rom", ".bin"},
			Launch:     launch(pl, systemdefs.SystemChannelF),
		},
		{
			ID:         systemdefs.SystemColecoVision,
			SystemID:   systemdefs.SystemColecoVision,
			Folders:    []string{"Coleco"},
			Extensions: []string{".col", ".bin", ".rom"},
			Launch:     launch(pl, systemdefs.SystemColecoVision),
		},
		{
			ID:       "DB9ColecoVision",
			SystemID: systemdefs.SystemColecoVision,
			Launch:   launchDB9Core(pl, "DB9ColecoVision", systemdefs.SystemColecoVision, "ColecoVision"),
		},
		{
			ID:         systemdefs.SystemCreatiVision,
			SystemID:   systemdefs.SystemCreatiVision,
			Folders:    []string{"CreatiVision"},
			Extensions: []string{".rom", ".bin", ".bas"},
			Launch:     launch(pl, systemdefs.SystemCreatiVision),
		},
		{
			ID:       "DB9CreatiVision",
			SystemID: systemdefs.SystemCreatiVision,
			Launch:   launchDB9Core(pl, "DB9CreatiVision", systemdefs.SystemCreatiVision, "CreatiVision"),
		},
		{
			ID:         systemdefs.SystemFDS,
			SystemID:   systemdefs.SystemFDS,
			Folders:    []string{"NES", "FDS"},
			Extensions: []string{".fds"},
			Launch:     launch(pl, systemdefs.SystemFDS),
		},
		{
			ID:       "RAFDS",
			SystemID: systemdefs.SystemFDS,
			Launch: launchRetroAchievementsCore(pl,
				"RAFDS", systemdefs.SystemFDS, "_RA_Cores/Cores/NES",
			),
		},
		{
			ID:         systemdefs.SystemGamate,
			SystemID:   systemdefs.SystemGamate,
			Folders:    []string{"Gamate"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemGamate),
		},
		{
			ID:         systemdefs.SystemGameboy,
			SystemID:   systemdefs.SystemGameboy,
			Folders:    []string{"GAMEBOY"},
			Extensions: []string{".gb"},
			Launch:     launch(pl, systemdefs.SystemGameboy),
		},
		{
			ID:       "LLAPIGameboy",
			SystemID: systemdefs.SystemGameboy,
			Launch:   launchAltCore(pl, "LLAPIGameboy", systemdefs.SystemGameboy, "_LLAPI/Gameboy_LLAPI"),
		},
		{
			ID:       "RAGameboy",
			SystemID: systemdefs.SystemGameboy,
			Launch: launchRetroAchievementsCore(pl,
				"RAGameboy", systemdefs.SystemGameboy, "_RA_Cores/Cores/Gameboy",
			),
		},
		{
			ID:       "DB9Gameboy",
			SystemID: systemdefs.SystemGameboy,
			Launch:   launchDB9Core(pl, "DB9Gameboy", systemdefs.SystemGameboy, "Gameboy"),
		},
		{
			ID:         systemdefs.SystemGameboyColor,
			SystemID:   systemdefs.SystemGameboyColor,
			Folders:    []string{"GAMEBOY", "GBC"},
			Extensions: []string{".gbc"},
			Launch:     launch(pl, systemdefs.SystemGameboyColor),
		},
		{
			ID:       "RAGameboyColor",
			SystemID: systemdefs.SystemGameboyColor,
			Launch: launchRetroAchievementsCore(pl,
				"RAGameboyColor", systemdefs.SystemGameboyColor, "_RA_Cores/Cores/Gameboy",
			),
		},
		{
			ID:         systemdefs.SystemGameboy2P,
			SystemID:   systemdefs.SystemGameboy2P,
			Folders:    []string{"GAMEBOY2P"},
			Extensions: []string{".gb", ".gbc"},
			Launch:     launch(pl, systemdefs.SystemGameboy2P),
		},
		{
			ID:       "DB9Gameboy2P",
			SystemID: systemdefs.SystemGameboy2P,
			Launch:   launchDB9Core(pl, "DB9Gameboy2P", systemdefs.SystemGameboy2P, "Gameboy2P"),
		},
		{
			ID:         systemdefs.SystemGameGear,
			SystemID:   systemdefs.SystemGameGear,
			Folders:    []string{"SMS", "GameGear"},
			Extensions: []string{".gg"},
			Launch:     launch(pl, systemdefs.SystemGameGear),
		},
		{
			ID:       "RAGameGear",
			SystemID: systemdefs.SystemGameGear,
			Launch: launchRetroAchievementsCore(pl,
				"RAGameGear", systemdefs.SystemGameGear, "_RA_Cores/Cores/SMS",
			),
		},
		{
			ID:         systemdefs.SystemGameGear2P,
			SystemID:   systemdefs.SystemGameGear2P,
			Folders:    []string{"GameGear2P"},
			Extensions: []string{".gg"},
			Launch:     launch(pl, systemdefs.SystemGameGear2P),
		},
		{
			ID:         systemdefs.SystemGameNWatch,
			SystemID:   systemdefs.SystemGameNWatch,
			Folders:    []string{"GameNWatch"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemGameNWatch),
		},
		{
			ID:         gameAndWatchLauncherID,
			SystemID:   systemdefs.SystemGameNWatch,
			Folders:    []string{"Game and Watch"},
			Extensions: []string{".gnw"},
			Launch:     launchAggGnw(pl),
		},
		{
			ID:       "DB9GameNWatch",
			SystemID: systemdefs.SystemGameNWatch,
			Launch:   launchDB9Core(pl, "DB9GameNWatch", systemdefs.SystemGameNWatch, "GnW"),
		},
		{
			ID:         systemdefs.SystemGBA,
			SystemID:   systemdefs.SystemGBA,
			Folders:    []string{"GBA"},
			Extensions: []string{".gba"},
			Launch:     launch(pl, systemdefs.SystemGBA),
		},
		{
			ID:       "LLAPIGBA",
			SystemID: systemdefs.SystemGBA,
			Launch:   launchAltCore(pl, "LLAPIGBA", systemdefs.SystemGBA, "_LLAPI/GBA_LLAPI"),
		},
		{
			ID:       "RAGBA",
			SystemID: systemdefs.SystemGBA,
			Launch:   launchRetroAchievementsCore(pl, "RAGBA", systemdefs.SystemGBA, "_RA_Cores/Cores/GBA"),
		},
		{
			ID:       "DB9GBA",
			SystemID: systemdefs.SystemGBA,
			Launch:   launchDB9Core(pl, "DB9GBA", systemdefs.SystemGBA, "GBA"),
		},
		{
			ID:       "DB9GBAAccuracy",
			SystemID: systemdefs.SystemGBA,
			Launch:   launchDB9Core(pl, "DB9GBAAccuracy", systemdefs.SystemGBA, "GBA_accuracy"),
		},
		{
			ID:         systemdefs.SystemGBA2P,
			SystemID:   systemdefs.SystemGBA2P,
			Folders:    []string{"GBA2P"},
			Extensions: []string{".gba"},
			Launch:     launch(pl, systemdefs.SystemGBA2P),
		},
		{
			ID:       "DB9GBA2P",
			SystemID: systemdefs.SystemGBA2P,
			Launch:   launchDB9Core(pl, "DB9GBA2P", systemdefs.SystemGBA2P, "GBA2P"),
		},
		{
			ID:         systemdefs.SystemGenesis,
			SystemID:   systemdefs.SystemGenesis,
			Folders:    []string{"MegaDrive", "Genesis"},
			Extensions: []string{".gen", ".bin", ".md"},
			Launch:     launch(pl, systemdefs.SystemGenesis),
		},
		{
			ID:       "SindenGenesis",
			SystemID: systemdefs.SystemGenesis,
			Launch:   launchSinden(pl, "SindenGenesis", systemdefs.SystemGenesis, "Genesis"),
		},
		{
			ID:       "SindenMegaDrive",
			SystemID: systemdefs.SystemGenesis,
			Launch:   launchSinden(pl, "SindenMegaDrive", systemdefs.SystemGenesis, "MegaDrive"),
		},
		{
			ID:       "LLAPIMegaDrive",
			SystemID: systemdefs.SystemGenesis,
			Launch:   launchAltCore(pl, "LLAPIMegaDrive", systemdefs.SystemGenesis, "_LLAPI/MegaDrive_LLAPI"),
		},
		{
			ID:       "RAMegaDrive",
			SystemID: systemdefs.SystemGenesis,
			Launch: launchRetroAchievementsCore(pl,
				"RAMegaDrive", systemdefs.SystemGenesis, "_RA_Cores/Cores/MegaDrive",
			),
		},
		{
			ID:       "DB9MegaDrive",
			SystemID: systemdefs.SystemGenesis,
			Launch:   launchDB9Core(pl, "DB9MegaDrive", systemdefs.SystemGenesis, "MegaDrive"),
		},
		{
			ID:       "DB9Genesis",
			SystemID: systemdefs.SystemGenesis,
			Launch:   launchDB9Core(pl, "DB9Genesis", systemdefs.SystemGenesis, "Genesis"),
		},
		{
			ID:         systemdefs.SystemIntellivision,
			SystemID:   systemdefs.SystemIntellivision,
			Folders:    []string{"Intellivision"},
			Extensions: []string{".rom", ".int", ".bin"},
			Launch:     launch(pl, systemdefs.SystemIntellivision),
		},
		{
			ID:         systemdefs.SystemJaguar,
			SystemID:   systemdefs.SystemJaguar,
			Folders:    []string{"Jaguar"},
			Extensions: []string{".jag", ".j64", ".rom", ".bin"},
			Launch:     launch(pl, systemdefs.SystemJaguar),
		},
		{
			ID:       "DualRAMJaguar",
			SystemID: systemdefs.SystemJaguar,
			Launch:   launchAltCore(pl, "DualRAMJaguar", systemdefs.SystemJaguar, "_Console (Dual SDRAM)/Jaguar"),
		},
		{
			ID:         systemdefs.SystemJaguarCD,
			SystemID:   systemdefs.SystemJaguarCD,
			Folders:    []string{"Jaguar"},
			Extensions: []string{".cdi"},
			Launch:     launch(pl, systemdefs.SystemJaguarCD),
		},
		{
			ID:         systemdefs.SystemMasterSystem,
			SystemID:   systemdefs.SystemMasterSystem,
			Folders:    []string{"SMS"},
			Extensions: []string{".sms"},
			Launch:     launch(pl, systemdefs.SystemMasterSystem),
		},
		{
			ID:       "SindenSMS",
			SystemID: systemdefs.SystemMasterSystem,
			Launch:   launchSinden(pl, "SindenSMS", systemdefs.SystemMasterSystem, "SMS"),
		},
		{
			ID:       "LLAPISMS",
			SystemID: systemdefs.SystemMasterSystem,
			Launch:   launchAltCore(pl, "LLAPISMS", systemdefs.SystemMasterSystem, "_LLAPI/SMS_LLAPI"),
		},
		{
			ID:       "RASMS",
			SystemID: systemdefs.SystemMasterSystem,
			Launch: launchRetroAchievementsCore(pl,
				"RASMS", systemdefs.SystemMasterSystem, "_RA_Cores/Cores/SMS",
			),
		},
		{
			ID:       "DB9SMS",
			SystemID: systemdefs.SystemMasterSystem,
			Launch:   launchDB9Core(pl, "DB9SMS", systemdefs.SystemMasterSystem, "SMS"),
		},
		{
			ID:         systemdefs.SystemMegaCD,
			SystemID:   systemdefs.SystemMegaCD,
			Folders:    []string{"MegaCD"},
			Extensions: []string{".cue", ".chd"},
			Launch:     launch(pl, systemdefs.SystemMegaCD),
		},
		{
			ID:       "SindenMegaCD",
			SystemID: systemdefs.SystemMegaCD,
			Launch:   launchSinden(pl, "SindenMegaCD", systemdefs.SystemMegaCD, "MegaCD"),
		},
		{
			ID:       "LLAPIMegaCD",
			SystemID: systemdefs.SystemMegaCD,
			Launch:   launchAltCore(pl, "LLAPIMegaCD", systemdefs.SystemMegaCD, "_LLAPI/MegaCD_LLAPI"),
		},
		{
			ID:       "RAMegaCD",
			SystemID: systemdefs.SystemMegaCD,
			Launch: launchRetroAchievementsCore(pl,
				"RAMegaCD", systemdefs.SystemMegaCD, "_RA_Cores/Cores/MegaCD",
			),
		},
		{
			ID:       "DB9MegaCD",
			SystemID: systemdefs.SystemMegaCD,
			Launch:   launchDB9Core(pl, "DB9MegaCD", systemdefs.SystemMegaCD, "MegaCD"),
		},
		{
			ID:         systemdefs.SystemMegaDuck,
			SystemID:   systemdefs.SystemMegaDuck,
			Folders:    []string{"GAMEBOY", "MegaDuck"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemMegaDuck),
		},
		{
			ID:       "LLAPINeoGeo",
			SystemID: systemdefs.SystemNeoGeo,
			Launch:   launchAltCore(pl, "LLAPINeoGeo", systemdefs.SystemNeoGeo, "_LLAPI/NeoGeo_LLAPI"),
		},
		{
			ID:       "RANeoGeo",
			SystemID: systemdefs.SystemNeoGeo,
			Launch: launchRetroAchievementsCore(pl,
				"RANeoGeo", systemdefs.SystemNeoGeo, "_RA_Cores/Cores/NeoGeo",
			),
		},
		{
			ID:       "DB9NeoGeo",
			SystemID: systemdefs.SystemNeoGeo,
			Launch:   launchDB9Core(pl, "DB9NeoGeo", systemdefs.SystemNeoGeo, "NeoGeo"),
		},
		{
			ID:       "DB9NeoGeo24MHz",
			SystemID: systemdefs.SystemNeoGeo,
			Launch:   launchDB9Core(pl, "DB9NeoGeo24MHz", systemdefs.SystemNeoGeo, "NeoGeo_24MHz_cpu_only"),
		},
		{
			ID:         systemdefs.SystemNeoGeoCD,
			SystemID:   systemdefs.SystemNeoGeoCD,
			Folders:    []string{"NeoGeo-CD", "NEOGEO"},
			Extensions: []string{".cue", ".chd"},
			Launch:     launch(pl, systemdefs.SystemNeoGeoCD),
		},
		{
			ID:       "RANeoGeoCD",
			SystemID: systemdefs.SystemNeoGeoCD,
			Launch: launchRetroAchievementsCore(pl,
				"RANeoGeoCD", systemdefs.SystemNeoGeoCD, "_RA_Cores/Cores/NeoGeo",
			),
		},
		{
			ID:         systemdefs.SystemNeoGeoPocket,
			SystemID:   systemdefs.SystemNeoGeoPocket,
			Folders:    []string{"NGP"},
			Extensions: []string{".ngp"},
			Launch:     launch(pl, systemdefs.SystemNeoGeoPocket),
		},
		{
			ID:         kitrinxNGPCCore.LauncherID,
			SystemID:   systemdefs.SystemNeoGeoPocketColor,
			Folders:    []string{"NGPC"},
			Extensions: []string{".ngc", ".npc"},
			Launch:     launchAltCoreWithDefinition(pl, &kitrinxNGPCCore),
		},
		{
			ID:         systemdefs.SystemNeoGeoPocketColor,
			SystemID:   systemdefs.SystemNeoGeoPocketColor,
			Folders:    []string{"NGPC"},
			Extensions: []string{".ngc"},
			Launch:     launch(pl, systemdefs.SystemNeoGeoPocketColor),
		},
		{
			ID:         systemdefs.SystemNES,
			SystemID:   systemdefs.SystemNES,
			Folders:    []string{"NES"},
			Extensions: []string{".nes"},
			Launch:     launch(pl, systemdefs.SystemNES),
		},
		{
			ID:       "SindenNES",
			SystemID: systemdefs.SystemNES,
			Launch:   launchSinden(pl, "SindenNES", systemdefs.SystemNES, "NES"),
		},
		{
			ID:         systemdefs.SystemNESMusic,
			SystemID:   systemdefs.SystemNESMusic,
			Folders:    []string{"NES"},
			Extensions: []string{".nsf"},
			Launch:     launch(pl, systemdefs.SystemNESMusic),
		},
		{
			ID:       "LLAPINES",
			SystemID: systemdefs.SystemNES,
			Launch:   launchAltCore(pl, "LLAPINES", systemdefs.SystemNES, "_LLAPI/NES_LLAPI"),
		},
		{
			ID:       "RANES",
			SystemID: systemdefs.SystemNES,
			Launch:   launchRetroAchievementsCore(pl, "RANES", systemdefs.SystemNES, "_RA_Cores/Cores/NES"),
		},
		{
			ID:       "DB9NES",
			SystemID: systemdefs.SystemNES,
			Launch:   launchDB9Core(pl, "DB9NES", systemdefs.SystemNES, "NES"),
		},
		{
			ID:         systemdefs.SystemNintendo64,
			SystemID:   systemdefs.SystemNintendo64,
			Folders:    []string{"N64"},
			Extensions: []string{".n64", ".z64", ".v64", ".ndd"},
			Launch:     launch(pl, systemdefs.SystemNintendo64),
		},
		{
			ID:       "LLAPINintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch:   launchAltCore(pl, "LLAPINintendo64", systemdefs.SystemNintendo64, "_LLAPI/N64_LLAPI"),
		},
		{
			ID:       "LLAPI80MHzNintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch:   launchAltCore(pl, "LLAPI80MHzNintendo64", systemdefs.SystemNintendo64, "_LLAPI/N64_80MHz_LLAPI"),
		},
		{
			ID:       "80MHzNintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch:   launchAltCore(pl, "80MHzNintendo64", systemdefs.SystemNintendo64, "_Other/N64_80MHz"),
		},
		{
			ID:       "94MHzNintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch: launchAltCoreCandidates(
				pl, "94MHzNintendo64", systemdefs.SystemNintendo64,
				"_Other/N64_94MHz", "_Console/N64_94MHz",
			),
		},
		{
			ID:       "PWMNintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch:   launchAltCore(pl, "PWMNintendo64", systemdefs.SystemNintendo64, "_ConsolePWM/N64_PWM"),
		},
		{
			ID:       "PWM80MHzNintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch: launchAltCore(pl,
				"PWM80MHzNintendo64", systemdefs.SystemNintendo64, "_ConsolePWM/_Turbo/N64_80MHz_PWM",
			),
		},
		{
			ID:       "RANintendo64",
			SystemID: systemdefs.SystemNintendo64,
			Launch: launchRetroAchievementsCore(pl,
				"RANintendo64", systemdefs.SystemNintendo64, "_RA_Cores/Cores/N64",
			),
		},
		{
			ID:         systemdefs.SystemOdyssey2,
			SystemID:   systemdefs.SystemOdyssey2,
			Folders:    []string{"ODYSSEY2"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemOdyssey2),
		},
		{
			ID:       "DB9Odyssey2",
			SystemID: systemdefs.SystemOdyssey2,
			Launch:   launchDB9Core(pl, "DB9Odyssey2", systemdefs.SystemOdyssey2, "Odyssey2"),
		},
		{
			ID:         systemdefs.SystemPocketChallengeV2,
			SystemID:   systemdefs.SystemPocketChallengeV2,
			Folders:    []string{"WonderSwan", "PocketChallengeV2"},
			Extensions: []string{".pc2"},
			Launch:     launch(pl, systemdefs.SystemPocketChallengeV2),
		},
		{
			ID:         systemdefs.SystemPokemonMini,
			SystemID:   systemdefs.SystemPokemonMini,
			Folders:    []string{"PokemonMini"},
			Extensions: []string{".min"},
			Launch:     launch(pl, systemdefs.SystemPokemonMini),
		},
		{
			ID:         systemdefs.SystemPSX,
			SystemID:   systemdefs.SystemPSX,
			Folders:    []string{"PSX"},
			Extensions: []string{".cue", ".chd", ".exe"},
			Launch:     launch(pl, systemdefs.SystemPSX),
		},
		{
			ID:       "LLAPIPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchAltCore(pl, "LLAPIPSX", systemdefs.SystemPSX, "_LLAPI/PSX_LLAPI"),
		},
		{
			ID:       "SindenPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchSinden(pl, "SindenPSX", systemdefs.SystemPSX, "PSX"),
		},
		{
			ID:       "2XPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchAltCore(pl, "2XPSX", systemdefs.SystemPSX, "_Other/PSX2XCPU"),
		},
		{
			ID:       "PWMPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchAltCore(pl, "PWMPSX", systemdefs.SystemPSX, "_ConsolePWM/PSX_PWM"),
		},
		{
			ID:       "PWM2XPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchAltCore(pl, "PWM2XPSX", systemdefs.SystemPSX, "_ConsolePWM/_Turbo/PSX2XCPU_PWM"),
		},
		{
			ID:       "DualRAMPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchAltCore(pl, "DualRAMPSX", systemdefs.SystemPSX, "_Console (Dual SDRAM)/PSX"),
		},
		{
			ID:       "RAPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchRetroAchievementsCore(pl, "RAPSX", systemdefs.SystemPSX, "_RA_Cores/Cores/PSX"),
		},
		{
			ID:       "DB9PSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchDB9Core(pl, "DB9PSX", systemdefs.SystemPSX, "PSX"),
		},
		{
			ID:       "DB9DualRAMPSX",
			SystemID: systemdefs.SystemPSX,
			Launch:   launchDB9Core(pl, "DB9DualRAMPSX", systemdefs.SystemPSX, "PSX_DualSDRAM"),
		},
		{
			ID:         systemdefs.SystemSega32X,
			SystemID:   systemdefs.SystemSega32X,
			Folders:    []string{"S32X"},
			Extensions: []string{".32x"},
			Launch:     launch(pl, systemdefs.SystemSega32X),
		},
		{
			ID:       "LLAPIS32X",
			SystemID: systemdefs.SystemSega32X,
			Launch:   launchAltCore(pl, "LLAPIS32X", systemdefs.SystemSega32X, "_LLAPI/S32X_LLAPI"),
		},
		{
			ID:       "RAS32X",
			SystemID: systemdefs.SystemSega32X,
			Launch: launchRetroAchievementsCore(pl,
				"RAS32X", systemdefs.SystemSega32X, "_RA_Cores/Cores/S32X",
			),
		},
		{
			ID:       "DB9Sega32X",
			SystemID: systemdefs.SystemSega32X,
			Launch:   launchDB9Core(pl, "DB9Sega32X", systemdefs.SystemSega32X, "S32X"),
		},
		{
			ID:         systemdefs.SystemSG1000,
			SystemID:   systemdefs.SystemSG1000,
			Folders:    []string{"SG1000", "Coleco", "SMS"},
			Extensions: []string{".sg"},
			Launch:     launch(pl, systemdefs.SystemSG1000),
		},
		{
			ID:         systemdefs.SystemSuperGameboy,
			SystemID:   systemdefs.SystemSuperGameboy,
			Folders:    []string{"SGB"},
			Extensions: []string{".sgb", ".gb", ".gbc"},
			Launch:     launch(pl, systemdefs.SystemSuperGameboy),
		},
		{
			ID:       "RASuperGameboy",
			SystemID: systemdefs.SystemSuperGameboy,
			Launch: launchRetroAchievementsCore(pl,
				"RASuperGameboy", systemdefs.SystemSuperGameboy, "_RA_Cores/Cores/Gameboy",
			),
		},
		{
			ID:       "DB9SuperGameboy",
			SystemID: systemdefs.SystemSuperGameboy,
			Launch:   launchDB9Core(pl, "DB9SuperGameboy", systemdefs.SystemSuperGameboy, "SGB"),
		},
		{
			ID:       "LLAPISuperGameboy",
			SystemID: systemdefs.SystemSuperGameboy,
			Launch:   launchAltCore(pl, "LLAPISuperGameboy", systemdefs.SystemSuperGameboy, "_LLAPI/SGB_LLAPI"),
		},
		{
			ID:         systemdefs.SystemSuperVision,
			SystemID:   systemdefs.SystemSuperVision,
			Folders:    []string{"SuperVision"},
			Extensions: []string{".bin", ".sv"},
			Launch:     launch(pl, systemdefs.SystemSuperVision),
		},
		{
			ID:         systemdefs.SystemSaturn,
			SystemID:   systemdefs.SystemSaturn,
			Folders:    []string{"Saturn"},
			Extensions: []string{".cue", ".chd"},
			Launch:     launch(pl, systemdefs.SystemSaturn),
		},
		{
			ID:       "RASaturn",
			SystemID: systemdefs.SystemSaturn,
			Launch: launchRetroAchievementsCore(pl,
				"RASaturn", systemdefs.SystemSaturn, "_RA_Cores/Cores/Saturn",
			),
		},
		{
			ID:       "LLAPISaturn",
			SystemID: systemdefs.SystemSaturn,
			Launch:   launchAltCore(pl, "LLAPISaturn", systemdefs.SystemSaturn, "_LLAPI/Saturn_LLAPI"),
		},
		{
			ID:       "PWMSaturn",
			SystemID: systemdefs.SystemSaturn,
			Launch:   launchAltCore(pl, "PWMSaturn", systemdefs.SystemSaturn, "_ConsolePWM/Saturn_PWM"),
		},
		{
			ID:       "DualRAMSaturn",
			SystemID: systemdefs.SystemSaturn,
			Launch:   launchAltCore(pl, "DualRAMSaturn", systemdefs.SystemSaturn, "_Console (Dual SDRAM)/Saturn"),
		},
		{
			ID:       "DB9Saturn",
			SystemID: systemdefs.SystemSaturn,
			Launch:   launchDB9Core(pl, "DB9Saturn", systemdefs.SystemSaturn, "Saturn"),
		},
		{
			ID:       "DB9DualRAMSaturn",
			SystemID: systemdefs.SystemSaturn,
			Launch:   launchDB9Core(pl, "DB9DualRAMSaturn", systemdefs.SystemSaturn, "Saturn_DualSDRAM"),
		},
		{
			ID:         systemdefs.SystemSNES,
			SystemID:   systemdefs.SystemSNES,
			Folders:    []string{"SNES"},
			Extensions: []string{".sfc", ".smc", ".bin", ".bs"},
			Launch:     launch(pl, systemdefs.SystemSNES),
		},
		{
			ID:       "LLAPISNES",
			SystemID: systemdefs.SystemSNES,
			Launch:   launchAltCore(pl, "LLAPISNES", systemdefs.SystemSNES, "_LLAPI/SNES_LLAPI"),
		},
		{
			ID:       "RASNES",
			SystemID: systemdefs.SystemSNES,
			Launch:   launchRetroAchievementsCore(pl, "RASNES", systemdefs.SystemSNES, "_RA_Cores/Cores/SNES"),
		},
		{
			ID:       "DB9SNES",
			SystemID: systemdefs.SystemSNES,
			Launch:   launchDB9Core(pl, "DB9SNES", systemdefs.SystemSNES, "SNES"),
		},
		{
			ID:       "SindenSNES",
			SystemID: systemdefs.SystemSNES,
			Launch:   launchSinden(pl, "SindenSNES", systemdefs.SystemSNES, "SNES"),
		},
		{
			ID:         systemdefs.SystemSNESMusic,
			SystemID:   systemdefs.SystemSNESMusic,
			Folders:    []string{"SNES"},
			Extensions: []string{".spc"},
			Launch:     launch(pl, systemdefs.SystemSNESMusic),
		},
		{
			ID:         systemdefs.SystemSuperGrafx,
			SystemID:   systemdefs.SystemSuperGrafx,
			Folders:    []string{"TGFX16"},
			Extensions: []string{".sgx"},
			Launch:     launch(pl, systemdefs.SystemSuperGrafx),
		},
		{
			ID:       "LLAPISuperGrafx",
			SystemID: systemdefs.SystemSuperGrafx,
			Launch:   launchAltCore(pl, "LLAPISuperGrafx", systemdefs.SystemSuperGrafx, "_LLAPI/TurboGrafx16_LLAPI"),
		},
		{
			ID:         systemdefs.SystemTurboGrafx16,
			SystemID:   systemdefs.SystemTurboGrafx16,
			Folders:    []string{"TGFX16"},
			Extensions: []string{".pce", ".bin"},
			Launch:     launch(pl, systemdefs.SystemTurboGrafx16),
		},
		{
			ID:       "LLAPITurboGrafx16",
			SystemID: systemdefs.SystemTurboGrafx16,
			Launch: launchAltCore(
				pl, "LLAPITurboGrafx16", systemdefs.SystemTurboGrafx16, "_LLAPI/TurboGrafx16_LLAPI",
			),
		},
		{
			ID:       "RATurboGrafx16",
			SystemID: systemdefs.SystemTurboGrafx16,
			Launch: launchRetroAchievementsCore(pl,
				"RATurboGrafx16", systemdefs.SystemTurboGrafx16, "_RA_Cores/Cores/TurboGrafx16",
			),
		},
		{
			ID:       "DB9TurboGrafx16",
			SystemID: systemdefs.SystemTurboGrafx16,
			Launch:   launchDB9Core(pl, "DB9TurboGrafx16", systemdefs.SystemTurboGrafx16, "TurboGrafx16"),
		},
		{
			ID:         systemdefs.SystemTurboGrafx16CD,
			SystemID:   systemdefs.SystemTurboGrafx16CD,
			Folders:    []string{"TGFX16-CD"},
			Extensions: []string{".cue", ".chd"},
			Launch:     launch(pl, systemdefs.SystemTurboGrafx16CD),
		},
		{
			ID:       "RATurboGrafx16CD",
			SystemID: systemdefs.SystemTurboGrafx16CD,
			Launch: launchRetroAchievementsCore(pl,
				"RATurboGrafx16CD", systemdefs.SystemTurboGrafx16CD, "_RA_Cores/Cores/TurboGrafx16",
			),
		},
		{
			ID:         systemdefs.SystemVC4000,
			SystemID:   systemdefs.SystemVC4000,
			Folders:    []string{"VC4000"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemVC4000),
		},
		// The core loads a game's .art overlay from beside its ROM by itself,
		// so overlays are not games.
		{
			ID:         systemdefs.SystemVectrex,
			SystemID:   systemdefs.SystemVectrex,
			Folders:    []string{"VECTREX"},
			Extensions: []string{".vec", ".bin", ".rom"},
			Launch:     launch(pl, systemdefs.SystemVectrex),
		},
		{
			ID:       "DB9Vectrex",
			SystemID: systemdefs.SystemVectrex,
			Launch:   launchDB9Core(pl, "DB9Vectrex", systemdefs.SystemVectrex, "Vectrex"),
		},
		{
			ID:         systemdefs.SystemVirtualBoy,
			SystemID:   systemdefs.SystemVirtualBoy,
			Folders:    []string{"VirtualBoy"},
			Extensions: []string{".vb"},
			Launch:     launch(pl, systemdefs.SystemVirtualBoy),
		},
		{
			ID:         systemdefs.SystemWonderSwan,
			SystemID:   systemdefs.SystemWonderSwan,
			Folders:    []string{"WonderSwan"},
			Extensions: []string{".ws"},
			Launch:     launch(pl, systemdefs.SystemWonderSwan),
		},
		{
			ID:         systemdefs.SystemWonderSwanColor,
			SystemID:   systemdefs.SystemWonderSwanColor,
			Folders:    []string{"WonderSwan", "WonderSwanColor"},
			Extensions: []string{".wsc"},
			Launch:     launch(pl, systemdefs.SystemWonderSwanColor),
		},
		{
			ID:         systemdefs.SystemGameCom,
			SystemID:   systemdefs.SystemGameCom,
			Folders:    []string{"GameCom"},
			Extensions: []string{".tgc"},
			Launch:     launch(pl, systemdefs.SystemGameCom),
		},
		{
			ID:         systemdefs.SystemSuperACan,
			SystemID:   systemdefs.SystemSuperACan,
			Folders:    []string{"SuperAcan"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemSuperACan),
		},
		{
			ID:         systemdefs.SystemCasioLoopy,
			SystemID:   systemdefs.SystemCasioLoopy,
			Folders:    []string{"Loopy"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemCasioLoopy),
		},
		{
			ID:         systemdefs.SystemSuperCassetteVision,
			SystemID:   systemdefs.SystemSuperCassetteVision,
			Folders:    []string{"SCV"},
			Extensions: []string{".rom", ".bin"},
			Launch:     launch(pl, systemdefs.SystemSuperCassetteVision),
		},
		{
			ID:         systemdefs.SystemPocketStation,
			SystemID:   systemdefs.SystemPocketStation,
			Folders:    []string{"PocketStation"},
			Extensions: []string{".gme", ".mcs", ".sav", ".bin"},
			Launch:     launch(pl, systemdefs.SystemPocketStation),
		},
		{
			ID:         systemdefs.SystemFMTowns,
			SystemID:   systemdefs.SystemFMTowns,
			Folders:    []string{"Marty"},
			Extensions: []string{".cue", ".chd", ".iso", ".d88", ".d77", ".hdm", ".icm", ".vhd", ".hdd", ".h0"},
			Launch:     launch(pl, systemdefs.SystemFMTowns),
		},
		{
			ID:         systemdefs.SystemPCFX,
			SystemID:   systemdefs.SystemPCFX,
			Folders:    []string{"PCFX"},
			Extensions: []string{".cue", ".chd", ".iso"},
			Launch:     launch(pl, systemdefs.SystemPCFX),
		},
		{
			ID:         systemdefs.SystemGameKing,
			SystemID:   systemdefs.SystemGameKing,
			Folders:    []string{"GameKing"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemGameKing),
		},
		{
			ID:         systemdefs.SystemMyVision,
			SystemID:   systemdefs.SystemMyVision,
			Folders:    []string{"MyVision"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemMyVision),
		},
		{
			ID:         systemdefs.SystemSuperVision8000,
			SystemID:   systemdefs.SystemSuperVision8000,
			Folders:    []string{"SuperVision8000"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemSuperVision8000),
		},
		{
			ID:         systemdefs.SystemStudioII,
			SystemID:   systemdefs.SystemStudioII,
			Folders:    []string{"Studio-II"},
			Extensions: []string{".st2", ".bin", ".ch8"},
			Launch:     launch(pl, systemdefs.SystemStudioII),
		},
		{
			ID:         systemdefs.SystemBBCBridgeCompanion,
			SystemID:   systemdefs.SystemBBCBridgeCompanion,
			Folders:    []string{"BBCBridgeCompanion"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemBBCBridgeCompanion),
		},
		{
			ID:         systemdefs.SystemGameTank,
			SystemID:   systemdefs.SystemGameTank,
			Folders:    []string{"GameTank"},
			Extensions: []string{".gtr"},
			Launch:     launch(pl, systemdefs.SystemGameTank),
		},
		{
			ID:         systemdefs.SystemDataRover840,
			SystemID:   systemdefs.SystemDataRover840,
			Folders:    []string{"DataRover840"},
			Extensions: []string{".rom", ".ima", ".bin", ".pkg", ".mc2", ".img"},
			Launch:     launch(pl, systemdefs.SystemDataRover840),
		},
		{
			ID:         systemdefs.SystemAtariLynx2P,
			SystemID:   systemdefs.SystemAtariLynx2P,
			Folders:    []string{"AtariLynx2P"},
			Extensions: []string{".lnx", ".lyx"},
			Launch:     launch(pl, systemdefs.SystemAtariLynx2P),
		},
		{
			ID:         systemdefs.SystemTI89,
			SystemID:   systemdefs.SystemTI89,
			Folders:    []string{"TI89"},
			Extensions: []string{".89u"},
			Launch:     launch(pl, systemdefs.SystemTI89),
		},
		{
			ID:         systemdefs.SystemVSmile,
			SystemID:   systemdefs.SystemVSmile,
			Folders:    []string{"VSmile"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemVSmile),
		},
		{
			ID:         systemdefs.SystemNDS,
			SystemID:   systemdefs.SystemNDS,
			Folders:    []string{"NDS"},
			Extensions: []string{".nds"},
			Launch:     launch(pl, systemdefs.SystemNDS),
		},
		{
			ID:         "Atari2600ARM",
			SystemID:   systemdefs.SystemAtari2600,
			Folders:    []string{"ATARI2600"},
			Extensions: []string{".a26", ".bin"},
			Launch:     launch(pl, "Atari2600ARM"),
		},
		// Computers
		{
			ID:         systemdefs.SystemAcornAtom,
			SystemID:   systemdefs.SystemAcornAtom,
			Folders:    []string{"AcornAtom"},
			Extensions: []string{".vhd"},
			Launch:     launch(pl, systemdefs.SystemAcornAtom),
		},
		{
			ID:         systemdefs.SystemAcornElectron,
			SystemID:   systemdefs.SystemAcornElectron,
			Folders:    []string{"AcornElectron"},
			Extensions: []string{".vhd"},
			Launch:     launch(pl, systemdefs.SystemAcornElectron),
		},
		{
			ID:         systemdefs.SystemAliceMC10,
			SystemID:   systemdefs.SystemAliceMC10,
			Folders:    []string{"AliceMC10"},
			Extensions: []string{".c10"},
			Launch:     launch(pl, systemdefs.SystemAliceMC10),
		},
		// .eXX files are expansion ROM pages the core loads into the system,
		// not games.
		{
			ID:         systemdefs.SystemAmstrad,
			SystemID:   systemdefs.SystemAmstrad,
			Folders:    []string{"Amstrad"},
			Extensions: []string{".dsk", ".cdt", ".sna"},
			Launch:     launch(pl, systemdefs.SystemAmstrad),
		},
		{
			ID:         systemdefs.SystemAmstradPCW,
			SystemID:   systemdefs.SystemAmstradPCW,
			Folders:    []string{"Amstrad PCW"},
			Extensions: []string{".dsk"},
			Launch:     launch(pl, systemdefs.SystemAmstradPCW),
		},
		{
			ID:         systemdefs.SystemDOS,
			SystemID:   systemdefs.SystemDOS,
			Folders:    []string{"AO486", "/media/fat/_DOS Games"},
			Extensions: []string{".mgl", ".vhd", ".img", ".ima", ".vfd", ".iso", ".cue", ".chd"},
			Launch:     launchDOS(pl),
		},
		{
			ID:         systemdefs.SystemApogee,
			SystemID:   systemdefs.SystemApogee,
			Folders:    []string{"APOGEE"},
			Extensions: []string{".rka", ".rkr", ".gam"},
			Launch:     launch(pl, systemdefs.SystemApogee),
		},
		{
			ID:         systemdefs.SystemAppleI,
			SystemID:   systemdefs.SystemAppleI,
			Folders:    []string{"Apple-I"},
			Extensions: []string{".txt"},
			Launch:     launch(pl, systemdefs.SystemAppleI),
		},
		{
			ID:         systemdefs.SystemAppleII,
			SystemID:   systemdefs.SystemAppleII,
			Folders:    []string{"Apple-II"},
			Extensions: []string{".dsk", ".do", ".po", ".nib", ".woz", ".hdv"},
			Launch:     launch(pl, systemdefs.SystemAppleII),
		},
		{
			ID:         systemdefs.SystemAppleIIGS,
			SystemID:   systemdefs.SystemAppleIIGS,
			Folders:    []string{"Apple-IIgs"},
			Extensions: []string{".hdv", ".po", ".2mg", ".woz", ".dsk", ".do", ".nib"},
			Launch:     launch(pl, systemdefs.SystemAppleIIGS),
		},
		{
			ID:         systemdefs.SystemAppleLisa,
			SystemID:   systemdefs.SystemAppleLisa,
			Folders:    []string{"LISA"},
			Extensions: []string{".img", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemAppleLisa),
		},
		{
			ID:         systemdefs.SystemAquarius,
			SystemID:   systemdefs.SystemAquarius,
			Folders:    []string{"AQUARIUS"},
			Extensions: []string{".bin", ".caq"},
			Launch:     launch(pl, systemdefs.SystemAquarius),
		},
		{
			ID:         systemdefs.SystemAtari800,
			SystemID:   systemdefs.SystemAtari800,
			Folders:    []string{"ATARI800"},
			Extensions: []string{".atr", ".xex", ".xfd", ".atx", ".car", ".rom", ".bin"},
			Launch:     launch(pl, systemdefs.SystemAtari800),
		},
		{
			ID:         systemdefs.SystemBBCMicro,
			SystemID:   systemdefs.SystemBBCMicro,
			Folders:    []string{"BBCMicro"},
			Extensions: []string{".ssd", ".dsd", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemBBCMicro),
		},
		{
			ID:         systemdefs.SystemBK0011M,
			SystemID:   systemdefs.SystemBK0011M,
			Folders:    []string{"BK0011M"},
			Extensions: []string{".bin", ".dsk", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemBK0011M),
		},
		{
			ID:         systemdefs.SystemC16,
			SystemID:   systemdefs.SystemC16,
			Folders:    []string{"C16"},
			Extensions: []string{".d64", ".g64", ".prg", ".tap", ".bin"},
			Launch:     launch(pl, systemdefs.SystemC16),
		},
		{
			ID:         systemdefs.SystemC64,
			SystemID:   systemdefs.SystemC64,
			Folders:    []string{"C64"},
			Extensions: []string{".d64", ".g64", ".t64", ".d81", ".prg", ".crt", ".reu", ".tap"},
			Launch:     launch(pl, systemdefs.SystemC64),
		},
		{
			ID:         systemdefs.SystemCasioPV2000,
			SystemID:   systemdefs.SystemCasioPV2000,
			Folders:    []string{"Casio_PV-2000"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemCasioPV2000),
		},
		{
			ID:         systemdefs.SystemCoCo2,
			SystemID:   systemdefs.SystemCoCo2,
			Folders:    []string{"CoCo2"},
			Extensions: []string{".dsk", ".cas", ".ccc", ".rom"},
			Launch:     launch(pl, systemdefs.SystemCoCo2),
		},
		{
			ID:         systemdefs.SystemEDSAC,
			SystemID:   systemdefs.SystemEDSAC,
			Folders:    []string{"EDSAC"},
			Extensions: []string{".tap"},
			Launch:     launch(pl, systemdefs.SystemEDSAC),
		},
		{
			ID:         systemdefs.SystemGalaksija,
			SystemID:   systemdefs.SystemGalaksija,
			Folders:    []string{"Galaksija"},
			Extensions: []string{".tap"},
			Launch:     launch(pl, systemdefs.SystemGalaksija),
		},
		{
			ID:         systemdefs.SystemInteract,
			SystemID:   systemdefs.SystemInteract,
			Folders:    []string{"Interact"},
			Extensions: []string{".cin", ".k7"},
			Launch:     launch(pl, systemdefs.SystemInteract),
		},
		{
			ID:         systemdefs.SystemJupiter,
			SystemID:   systemdefs.SystemJupiter,
			Folders:    []string{"Jupiter"},
			Extensions: []string{".ace"},
			Launch:     launch(pl, systemdefs.SystemJupiter),
		},
		{
			ID:         systemdefs.SystemLaser,
			SystemID:   systemdefs.SystemLaser,
			Folders:    []string{"Laser"},
			Extensions: []string{".vz"},
			Launch:     launch(pl, systemdefs.SystemLaser),
		},
		{
			ID:         systemdefs.SystemLynx48,
			SystemID:   systemdefs.SystemLynx48,
			Folders:    []string{"Lynx48"},
			Extensions: []string{".tap"},
			Launch:     launch(pl, systemdefs.SystemLynx48),
		},
		{
			ID:         systemdefs.SystemMacPlus,
			SystemID:   systemdefs.SystemMacPlus,
			Folders:    []string{"MACPLUS"},
			Extensions: []string{".dsk", ".img", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemMacPlus),
		},
		{
			ID:         systemdefs.SystemMSX,
			SystemID:   systemdefs.SystemMSX,
			Folders:    []string{"MSX"},
			Extensions: []string{".dsk", ".rom", ".cas", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemMSX),
		},
		{
			ID:         "MSX1",
			SystemID:   systemdefs.SystemMSX1,
			Folders:    []string{"MSX1"},
			Extensions: []string{".dsk", ".rom"},
			Launch:     launch(pl, systemdefs.SystemMSX1),
		},
		{
			ID:         systemdefs.SystemMultiComp,
			SystemID:   systemdefs.SystemMultiComp,
			Folders:    []string{"MultiComp"},
			Extensions: []string{".img"},
			Launch:     launch(pl, systemdefs.SystemMultiComp),
		},
		{
			ID:         systemdefs.SystemOrao,
			SystemID:   systemdefs.SystemOrao,
			Folders:    []string{"ORAO"},
			Extensions: []string{".tap"},
			Launch:     launch(pl, systemdefs.SystemOrao),
		},
		{
			ID:         systemdefs.SystemOric,
			SystemID:   systemdefs.SystemOric,
			Folders:    []string{"Oric"},
			Extensions: []string{".dsk"},
			Launch:     launch(pl, systemdefs.SystemOric),
		},
		{
			ID:         systemdefs.SystemPCXT,
			SystemID:   systemdefs.SystemPCXT,
			Folders:    []string{"PCXT"},
			Extensions: []string{".img", ".vhd", ".ima", ".vfd"},
			Launch:     launch(pl, systemdefs.SystemPCXT),
		},
		{
			ID:         systemdefs.SystemPDP1,
			SystemID:   systemdefs.SystemPDP1,
			Folders:    []string{"PDP1"},
			Extensions: []string{".bin", ".rim", ".pdp"},
			Launch:     launch(pl, systemdefs.SystemPDP1),
		},
		{
			ID:         systemdefs.SystemPET2001,
			SystemID:   systemdefs.SystemPET2001,
			Folders:    []string{"PET2001"},
			Extensions: []string{".prg", ".tap"},
			Launch:     launch(pl, systemdefs.SystemPET2001),
		},
		{
			ID:         systemdefs.SystemPMD85,
			SystemID:   systemdefs.SystemPMD85,
			Folders:    []string{"PMD85"},
			Extensions: []string{".rmm"},
			Launch:     launch(pl, systemdefs.SystemPMD85),
		},
		{
			ID:         systemdefs.SystemQL,
			SystemID:   systemdefs.SystemQL,
			Folders:    []string{"QL"},
			Extensions: []string{".mdv", ".win"},
			Launch:     launch(pl, systemdefs.SystemQL),
		},
		{
			ID:         systemdefs.SystemRX78,
			SystemID:   systemdefs.SystemRX78,
			Folders:    []string{"RX78"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemRX78),
		},
		{
			ID:         systemdefs.SystemSAMCoupe,
			SystemID:   systemdefs.SystemSAMCoupe,
			Folders:    []string{"SAMCOUPE"},
			Extensions: []string{".dsk", ".mgt", ".img"},
			Launch:     launch(pl, systemdefs.SystemSAMCoupe),
		},
		{
			ID:         systemdefs.SystemSordM5,
			SystemID:   systemdefs.SystemSordM5,
			Folders:    []string{"Sord M5"},
			Extensions: []string{".bin", ".rom", ".cas"},
			Launch:     launch(pl, systemdefs.SystemSordM5),
		},
		{
			ID:         systemdefs.SystemSpecialist,
			SystemID:   systemdefs.SystemSpecialist,
			Folders:    []string{"SPMX"},
			Extensions: []string{".rks", ".odi"},
			Launch:     launch(pl, systemdefs.SystemSpecialist),
		},
		{
			ID:         systemdefs.SystemSVI328,
			SystemID:   systemdefs.SystemSVI328,
			Folders:    []string{"SVI328"},
			Extensions: []string{".cas", ".bin", ".rom"},
			Launch:     launch(pl, systemdefs.SystemSVI328),
		},
		{
			ID:         systemdefs.SystemTatungEinstein,
			SystemID:   systemdefs.SystemTatungEinstein,
			Folders:    []string{"TatungEinstein"},
			Extensions: []string{".dsk"},
			Launch:     launch(pl, systemdefs.SystemTatungEinstein),
		},
		{
			ID:         systemdefs.SystemTI994A,
			SystemID:   systemdefs.SystemTI994A,
			Folders:    []string{"TI-99_4A"},
			Extensions: []string{".bin", ".m99"},
			Launch:     launch(pl, systemdefs.SystemTI994A),
		},
		{
			ID:         systemdefs.SystemTomyTutor,
			SystemID:   systemdefs.SystemTomyTutor,
			Folders:    []string{"TomyTutor"},
			Extensions: []string{".bin", ".cas"},
			Launch:     launch(pl, systemdefs.SystemTomyTutor),
		},
		{
			ID:         systemdefs.SystemTRS80,
			SystemID:   systemdefs.SystemTRS80,
			Folders:    []string{"TRS-80"},
			Extensions: []string{".dsk", ".jvi", ".cmd", ".cas"},
			Launch:     launch(pl, systemdefs.SystemTRS80),
		},
		{
			ID:         systemdefs.SystemTSConf,
			SystemID:   systemdefs.SystemTSConf,
			Folders:    []string{"TSConf"},
			Extensions: []string{".vhd"},
			Launch:     launch(pl, systemdefs.SystemTSConf),
		},
		{
			ID:         systemdefs.SystemUK101,
			SystemID:   systemdefs.SystemUK101,
			Folders:    []string{"UK101"},
			Extensions: []string{".txt", ".bas", ".lod"},
			Launch:     launch(pl, systemdefs.SystemUK101),
		},
		{
			ID:         systemdefs.SystemVector06C,
			SystemID:   systemdefs.SystemVector06C,
			Folders:    []string{"VECTOR06"},
			Extensions: []string{".rom", ".com", ".c00", ".edd", ".fdd"},
			Launch:     launch(pl, systemdefs.SystemVector06C),
		},
		{
			ID:         systemdefs.SystemVIC20,
			SystemID:   systemdefs.SystemVIC20,
			Folders:    []string{"VIC20"},
			Extensions: []string{".d64", ".g64", ".prg", ".tap", ".crt"},
			Launch:     launch(pl, systemdefs.SystemVIC20),
		},
		{
			ID:         systemdefs.SystemX68000,
			SystemID:   systemdefs.SystemX68000,
			Folders:    []string{"X68000"},
			Extensions: []string{".d88", ".hdf", ".mgl"},
			Launch:     launch(pl, systemdefs.SystemX68000),
		},
		{
			ID:         systemdefs.SystemZX81,
			SystemID:   systemdefs.SystemZX81,
			Folders:    []string{"ZX81"},
			Extensions: []string{".p", ".0"},
			Launch:     launch(pl, systemdefs.SystemZX81),
		},
		{
			ID:         systemdefs.SystemZXSpectrum,
			SystemID:   systemdefs.SystemZXSpectrum,
			Folders:    []string{"Spectrum"},
			Extensions: []string{".tap", ".csw", ".tzx", ".sna", ".z80", ".trd", ".img", ".dsk", ".mgt", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemZXSpectrum),
		},
		{
			ID:         systemdefs.SystemZXNext,
			SystemID:   systemdefs.SystemZXNext,
			Folders:    []string{"ZXNext"},
			Extensions: []string{".vhd", ".tzx", ".csw"},
			Launch:     launch(pl, systemdefs.SystemZXNext),
		},
		{
			ID:         systemdefs.SystemColecoAdam,
			SystemID:   systemdefs.SystemColecoAdam,
			Folders:    []string{"Adam"},
			Extensions: []string{".col", ".bin", ".rom", ".dsk", ".ddp"},
			Launch:     launch(pl, systemdefs.SystemColecoAdam),
		},
		{
			ID:         systemdefs.SystemFM7,
			SystemID:   systemdefs.SystemFM7,
			Folders:    []string{"FM-7"},
			Extensions: []string{".t77", ".d77", ".d88"},
			Launch:     launch(pl, systemdefs.SystemFM7),
		},
		{
			ID:         systemdefs.SystemPC88,
			SystemID:   systemdefs.SystemPC88,
			Folders:    []string{"PC8801"},
			Extensions: []string{".d88"},
			Launch:     launch(pl, systemdefs.SystemPC88),
		},
		{
			ID:         systemdefs.SystemThomson,
			SystemID:   systemdefs.SystemThomson,
			Folders:    []string{"TOMO"},
			Extensions: []string{".rom", ".bin", ".wav", ".fd"},
			Launch:     launch(pl, systemdefs.SystemThomson),
		},
		{
			ID:         systemdefs.SystemC128,
			SystemID:   systemdefs.SystemC128,
			Folders:    []string{"C128"},
			Extensions: []string{".d64", ".g64", ".d71", ".g71", ".d81", ".t64", ".prg", ".crt", ".reu", ".tap"},
			Launch:     launch(pl, systemdefs.SystemC128),
		},
		{
			ID:         systemdefs.SystemCBMII,
			SystemID:   systemdefs.SystemCBMII,
			Folders:    []string{"CBM-II"},
			Extensions: []string{".d80", ".d82", ".d64", ".prg"},
			Launch:     launch(pl, systemdefs.SystemCBMII),
		},
		{
			ID:         systemdefs.SystemEnterprise,
			SystemID:   systemdefs.SystemEnterprise,
			Folders:    []string{"Enterprise"},
			Extensions: []string{".vhd", ".img", ".dsk", ".rom"},
			Launch:     launch(pl, systemdefs.SystemEnterprise),
		},
		{
			ID:         systemdefs.SystemJR100,
			SystemID:   systemdefs.SystemJR100,
			Folders:    []string{"JR100"},
			Extensions: []string{".prg", ".bas", ".cmt"},
			Launch:     launch(pl, systemdefs.SystemJR100),
		},
		{
			ID:         systemdefs.SystemTK2000,
			SystemID:   systemdefs.SystemTK2000,
			Folders:    []string{"TK2000"},
			Extensions: []string{".nib", ".dsk", ".do", ".po"},
			Launch:     launch(pl, systemdefs.SystemTK2000),
		},
		{
			ID:         systemdefs.SystemIQ151,
			SystemID:   systemdefs.SystemIQ151,
			Folders:    []string{"IQ151"},
			Extensions: []string{".iqd"},
			Launch:     launch(pl, systemdefs.SystemIQ151),
		},
		{
			ID:         systemdefs.SystemEG2000,
			SystemID:   systemdefs.SystemEG2000,
			Folders:    []string{"eg2000"},
			Extensions: []string{".cas"},
			Launch:     launch(pl, systemdefs.SystemEG2000),
		},
		{
			ID:         systemdefs.SystemHomelab,
			SystemID:   systemdefs.SystemHomelab,
			Folders:    []string{"Homelab"},
			Extensions: []string{".htp"},
			Launch:     launch(pl, systemdefs.SystemHomelab),
		},
		{
			ID:         systemdefs.SystemAltair8800,
			SystemID:   systemdefs.SystemAltair8800,
			Folders:    []string{"Altair8800"},
			Extensions: []string{".rom"},
			Launch:     launch(pl, systemdefs.SystemAltair8800),
		},
		{
			ID:         systemdefs.SystemNeXT,
			SystemID:   systemdefs.SystemNeXT,
			Folders:    []string{"NeXT"},
			Extensions: []string{".vhd", ".img", ".iso", ".cue", ".bin", ".chd"},
			Launch:     launch(pl, systemdefs.SystemNeXT),
		},
		{
			ID:         systemdefs.SystemSGIIndy,
			SystemID:   systemdefs.SystemSGIIndy,
			Folders:    []string{"SGIIndy"},
			Extensions: []string{".img", ".iso", ".chd"},
			Launch:     launch(pl, systemdefs.SystemSGIIndy),
		},
		{
			ID:         "MacLC",
			SystemID:   systemdefs.SystemMacOS,
			Folders:    []string{"MacLC"},
			Extensions: []string{".dsk", ".img", ".vhd", ".hda", ".iso", ".toast", ".cue", ".bin", ".chd"},
			Launch:     launch(pl, "MacLC"),
		},
		{
			ID:         "MacQuadra800",
			SystemID:   systemdefs.SystemMacOS,
			Folders:    []string{"MacQuadra800"},
			Extensions: []string{".hda", ".vhd", ".iso", ".toast", ".cue", ".bin", ".chd"},
			Launch:     launch(pl, "MacQuadra800"),
		},
		{
			ID:         systemdefs.SystemPCjr,
			SystemID:   systemdefs.SystemPCjr,
			Folders:    []string{"PCjr"},
			Extensions: []string{".img", ".ima", ".vfd", ".jrc", ".jrt"},
			Launch:     launch(pl, systemdefs.SystemPCjr),
		},
		{
			ID:         systemdefs.SystemTandy1000,
			SystemID:   systemdefs.SystemTandy1000,
			Folders:    []string{"Tandy1000"},
			Extensions: []string{".img", ".ima", ".vfd", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemTandy1000),
		},
		{
			ID:         "PCXTEGA",
			SystemID:   systemdefs.SystemPCXT,
			Folders:    []string{"PCXT-EGA"},
			Extensions: []string{".img", ".ima", ".vfd", ".vhd"},
			Launch:     launch(pl, "PCXTEGA"),
		},
		{
			ID:         systemdefs.SystemAppleIII,
			SystemID:   systemdefs.SystemAppleIII,
			Folders:    []string{"Apple-III"},
			Extensions: []string{".woz", ".dsk", ".do", ".po", ".nib", ".2mg", ".hdv"},
			Launch:     launch(pl, systemdefs.SystemAppleIII),
		},
		{
			ID:         systemdefs.SystemVideoBrain,
			SystemID:   systemdefs.SystemVideoBrain,
			Folders:    []string{"VideoBrain"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemVideoBrain),
		},
		{
			ID:         systemdefs.SystemTVC,
			SystemID:   systemdefs.SystemTVC,
			Folders:    []string{"TVC"},
			Extensions: []string{".cas"},
			Launch:     launch(pl, systemdefs.SystemTVC),
		},
		{
			ID:         systemdefs.SystemAmstradNC,
			SystemID:   systemdefs.SystemAmstradNC,
			Folders:    []string{"AmstradNC"},
			Extensions: []string{".rom", ".zip", ".dsk", ".img"},
			Launch:     launch(pl, systemdefs.SystemAmstradNC),
		},
		{
			ID:         systemdefs.SystemMicroBee,
			SystemID:   systemdefs.SystemMicroBee,
			Folders:    []string{"MicroBee"},
			Extensions: []string{".dsk", ".ss8", ".ds8", ".tap"},
			Launch:     launch(pl, systemdefs.SystemMicroBee),
		},
		{
			ID:         "PETUniversal",
			SystemID:   systemdefs.SystemPET2001,
			Folders:    []string{"PET_Universal"},
			Extensions: []string{".prg", ".tap", ".d64", ".d80", ".d82"},
			Launch:     launch(pl, "PETUniversal"),
		},
		{
			ID:         systemdefs.SystemCoCo3,
			SystemID:   systemdefs.SystemCoCo3,
			Folders:    []string{"COCO3"},
			Extensions: []string{".ccc", ".cas", ".dsk", ".vhd"},
			Launch:     launch(pl, systemdefs.SystemCoCo3),
		},
		{
			ID:         "MacIIvi",
			SystemID:   systemdefs.SystemMacOS,
			Folders:    []string{"MacIIvi"},
			Extensions: []string{".dsk", ".img", ".vhd", ".hda", ".iso", ".toast", ".cue", ".bin", ".chd"},
			Launch:     launch(pl, "MacIIvi"),
		},
		{
			ID:         "MacLCII",
			SystemID:   systemdefs.SystemMacOS,
			Folders:    []string{"MacLCii"},
			Extensions: []string{".dsk", ".img", ".vhd", ".hda"},
			Launch:     launch(pl, "MacLCII"),
		},
		{
			ID:         systemdefs.SystemSparcStation,
			SystemID:   systemdefs.SystemSparcStation,
			Folders:    []string{"SparcStation"},
			Extensions: []string{".raw", ".iso"},
			Launch:     launch(pl, systemdefs.SystemSparcStation),
		},
		{
			ID:         "SparcStation20",
			SystemID:   systemdefs.SystemSparcStation,
			Folders:    []string{"SparcStation"},
			Extensions: []string{".raw", ".iso"},
			Launch:     launch(pl, "SparcStation20"),
		},
		{
			ID:         systemdefs.SystemND120,
			SystemID:   systemdefs.SystemND120,
			Folders:    []string{"ND120"},
			Extensions: []string{".img", ".bpu", ".tap"},
			Launch:     launch(pl, systemdefs.SystemND120),
		},
		{
			ID:         systemdefs.SystemSBC7,
			SystemID:   systemdefs.SystemSBC7,
			Folders:    []string{"SBC7"},
			Extensions: []string{".h7x", ".pr7", ".img", ".dsk"},
			Launch:     launch(pl, systemdefs.SystemSBC7),
		},
		{
			ID:         systemdefs.SystemCommanderX16,
			SystemID:   systemdefs.SystemCommanderX16,
			Folders:    []string{"X16"},
			Extensions: []string{".img", ".crt", ".bin", ".rom"},
			Launch:     launch(pl, systemdefs.SystemCommanderX16),
		},
		{
			ID:       systemdefs.SystemPC98,
			SystemID: systemdefs.SystemPC98,
			Folders:  []string{"PC98"},
			Extensions: []string{
				".d88", ".hdm", ".fdi", ".vhd", ".hdi", ".hdf", ".img", ".ima", ".iso", ".bin", ".pcd",
			},
			Launch: launch(pl, systemdefs.SystemPC98),
		},
		{
			ID:         "System80",
			SystemID:   systemdefs.SystemTRS80,
			Folders:    []string{"System80"},
			Extensions: []string{".dsk", ".jv1", ".dmk", ".cas"},
			Launch:     launch(pl, "System80"),
		},
		{
			ID:         "Z486",
			SystemID:   systemdefs.SystemDOS,
			Folders:    []string{"Z486"},
			Extensions: []string{".img", ".ima", ".vfd", ".vhd", ".iso", ".cue", ".chd"},
			Launch:     launch(pl, "Z486"),
		},
		{
			ID:         "PC110",
			SystemID:   systemdefs.SystemDOS,
			Folders:    []string{"PC110"},
			Extensions: []string{".img", ".ima", ".vfd", ".vhd", ".iso", ".cue", ".chd"},
			Launch:     launch(pl, "PC110"),
		},
		// Other
		{
			ID:                       systemdefs.SystemArcade,
			SystemID:                 systemdefs.SystemArcade,
			Folders:                  arcadeScanFolders(),
			Extensions:               []string{".mra", ".mgl"},
			ScanDirectoryExcludes:    arcadeOrganizerScanDirectoryExcludes,
			ScanSkipInternalSymlinks: true,
			Launch:                   launchArcade(pl, systemdefs.SystemArcade),
			Runs:                     arcadeRuns(pl),
		},
		{
			ID:         systemdefs.SystemArduboy,
			SystemID:   systemdefs.SystemArduboy,
			Folders:    []string{"Arduboy"},
			Extensions: []string{".hex", ".bin"},
			Launch:     launch(pl, systemdefs.SystemArduboy),
		},
		{
			ID:         systemdefs.SystemChip8,
			SystemID:   systemdefs.SystemChip8,
			Folders:    []string{"Chip8"},
			Extensions: []string{".ch8"},
			Launch:     launch(pl, systemdefs.SystemChip8),
		},
		{
			ID:         "MegaVGMDrive",
			SystemID:   systemdefs.SystemAudio,
			Folders:    []string{"MegaVGMDrive"},
			Extensions: []string{".vgm"},
			Launch:     launch(pl, "MegaVGMDrive"),
		},
		{
			ID:         systemdefs.SystemOpenBOR,
			SystemID:   systemdefs.SystemOpenBOR,
			Folders:    []string{"OpenBOR"},
			Extensions: []string{".pak"},
			Launch: launchAltCoreCandidates(pl,
				systemdefs.SystemOpenBOR,
				systemdefs.SystemOpenBOR,
				filepath.Join("_Other", "OpenBOR_4086"),
				filepath.Join("_Other", "OpenBOR_7533"),
			),
		},
		{
			ID:         "OpenBOR7533",
			SystemID:   systemdefs.SystemOpenBOR,
			Extensions: []string{".pak"},
			Launch: launchAltCore(pl,
				"OpenBOR7533", systemdefs.SystemOpenBOR, filepath.Join("_Other", "OpenBOR_7533"),
			),
		},
		{
			ID:         systemdefs.SystemPico8,
			SystemID:   systemdefs.SystemPico8,
			Folders:    []string{"PICO-8"},
			Extensions: []string{".p8"},
			Test:       pico8CartTest,
			Launch:     launch(pl, systemdefs.SystemPico8),
		},
		{
			ID:         systemdefs.SystemGroovy,
			SystemID:   systemdefs.SystemGroovy,
			Folders:    []string{"Groovy"},
			Extensions: []string{".gmc"},
			Launch:     launch(pl, systemdefs.SystemGroovy),
		},
		{
			ID:       systemdefs.SystemCommodoreCDTV,
			SystemID: systemdefs.SystemCommodoreCDTV,
			Launch:   launch(pl, systemdefs.SystemCommodoreCDTV),
		},
		{
			ID:       systemdefs.SystemDVDPlayer,
			SystemID: systemdefs.SystemDVDPlayer,
			Launch:   launch(pl, systemdefs.SystemDVDPlayer),
		},
		{
			ID:       hybridDVDCore.LauncherID,
			SystemID: systemdefs.SystemDVDPlayer,
			Launch:   launchAltCoreWithDefinition(pl, &hybridDVDCore, "_Other/DVD_Player"),
		},
		{
			ID:         systemdefs.SystemTamagotchi,
			SystemID:   systemdefs.SystemTamagotchi,
			Folders:    []string{"Tamagotchi"},
			Extensions: []string{".bin"},
			Launch:     launch(pl, systemdefs.SystemTamagotchi),
		},
		{
			ID:         systemdefs.SystemSolarus,
			SystemID:   systemdefs.SystemSolarus,
			Folders:    []string{"Solarus"},
			Extensions: []string{".sol"},
			Launch:     launch(pl, systemdefs.SystemSolarus),
		},
		{
			ID:         systemdefs.SystemBennuGD,
			SystemID:   systemdefs.SystemBennuGD,
			Folders:    []string{"BennuGD"},
			Extensions: []string{".dat", ".dcb"},
			Launch:     launch(pl, systemdefs.SystemBennuGD),
		},
		{
			ID:         "Raster",
			SystemID:   systemdefs.SystemVideo,
			Folders:    []string{"Raster"},
			Extensions: []string{".mpg", ".tar"},
			Launch:     launch(pl, "Raster"),
		},
		{
			ID:         "Phosphor",
			SystemID:   systemdefs.SystemAudio,
			Folders:    []string{"Phosphor"},
			Extensions: []string{".mp3", ".wav", ".flac", ".ogg", ".tar"},
			Launch:     launch(pl, "Phosphor"),
		},
		{
			ID:         "Generic",
			Extensions: []string{".mgl", ".rbf", ".mra"},
			Launch: launchReadiness.noteMGLGames(func(
				_ *config.Instance, path string, _ *platforms.LaunchOptions,
			) (*os.Process, error) {
				err := mgls.LaunchBasicFile(path)
				if err != nil {
					return nil, fmt.Errorf("failed to launch generic file: %w", err)
				}
				log.Debug().Msgf("setting active game: %s", path)
				err = activegame.SetActiveGame(path)
				if err != nil {
					return nil, fmt.Errorf("failed to set active game: %w", err)
				}
				return nil, nil //nolint:nilnil // MiSTer launches don't return a process handle
			}),
		},
	}

	unstable := createUnstableLaunchers(pl)
	all := make([]platforms.Launcher, 0, len(launchers)+len(unstable))
	all = append(all, launchers...)
	all = append(all, unstable...)

	return prioritizeNGPCCore(nil, applyDefaultScanExcludes(enableMGLIndexing(applyCatalogScanMetadata(
		applyAltCoreLauncherGroups(withCoreReadiness(pl, withLoadPlans(pl, withCoreControls(pl, all)))),
	))))
}

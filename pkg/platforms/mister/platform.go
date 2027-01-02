//go:build linux && !android

package mister

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediascanner"
	adbscraper "github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamedatabase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamelistxml"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/hasheous"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/jellyfinlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/launchbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libretrothumbs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/localmedia"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/misterdocs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/plexlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/retroachievements"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/rommlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/steamgriddb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/vps"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/tlsroots"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/arcadedb"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgls"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mistermain"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/installer"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/ccid"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/externaldrive"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/file"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/libnfc"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/mqtt"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/opticaldrive"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/pn532"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/rs232barcode"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserial"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserialble"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/tty2oled"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/zapdisplay"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/consolefont"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	widgetmodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/widgets/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	misterNamesFile           = "names.txt"
	amigaVisionGamesListing   = "listings/games.txt"
	amigaVisionDemosListing   = "listings/demos.txt"
	amigaVisionGamesBrowseDir = "Games"
	amigaVisionDemosBrowseDir = "Demos"
)

type amigaVisionListing struct {
	Path      string
	BrowseDir string
}

type amigaVisionVirtualPath struct {
	InstallPath string
	ListingName string
	GameName    string
}

type launcherRBFCache interface {
	SetFilesystem(afero.Fs)
	SetPersistPath(string)
	ForceRefresh() error
}

var (
	amigaVisionListings = []amigaVisionListing{
		{Path: amigaVisionGamesListing, BrowseDir: amigaVisionGamesBrowseDir},
		{Path: amigaVisionDemosListing, BrowseDir: amigaVisionDemosBrowseDir},
	}
	amigaVisionMGLPaths = []string{
		filepath.Join(misterconfig.SDRootDir, "_Computer", "Amiga.mgl"),
		filepath.Join(misterconfig.SDRootDir, "_Computer", "Amiga 500.mgl"),
	}
)

// arcadeCardLaunchCache stores the last arcade game launched via card to prevent duplicate tracker notifications.
type arcadeCardLaunchCache struct {
	timestamp time.Time
	setname   string
	mu        syncutil.RWMutex
}

// shownNotice is the notice or loader widget on screen and the event it
// shows.
type shownNotice struct {
	eventID  string
	argsPath string
}

type Platform struct {
	dbLoadTime   time.Time
	lastUIHidden time.Time
	// customCoreAt and customCoreSystem are the last launch of a replacement
	// core, guarded by processMu.
	customCoreAt     time.Time
	customCoreSystem string
	// notice is the notice or loader on screen, guarded by platformMu.
	notice           shownNotice
	launcherRBFCache launcherRBFCache
	// launcherCaches holds the launcher lists kept between Launchers calls.
	launcherCaches      atomic.Pointer[launcherCaches]
	ctx                 context.Context
	fs                  afero.Fs
	launcherManager     platforms.LauncherContextManager
	activeMedia         func() *models.ActiveMedia
	profileData         *profileDataManager
	processDone         chan struct{}
	tracker             *tracker.Tracker
	uidMap              map[string]string
	stopMappingsWatcher func() error
	// tlsDone is closed once StartPre's CA bundle load has finished.
	tlsDone           chan struct{}
	cmdMappings       map[string]func(platforms.Platform, *platforms.CmdEnv) (platforms.CmdResult, error)
	lastScan          *tokens.Token
	stopTracker       func() error
	setActiveMedia    func(*models.ActiveMedia)
	trackedProcess    *os.Process
	textMap           map[string]string
	consoleManager    *MiSTerConsoleManager
	stopRequestedProc *os.Process
	battery           *batteryBoard
	launchShortCore   func(string) error
	launchBasicFile   func(string) error
	launchCoreAtRBF   func(cores.RBFInfo) error
	launchSystemCore  func(*config.Instance, platforms.Platform, *cores.Core) error
	closeConsole      func() error
	// consoleGlyphs caches what the widget console's font can draw, once
	// it has been read.
	consoleGlyphs i18n.CanDraw
	// uiReturnToMenu ends running media so the frontend can draw a UI
	// event; nil stops the active launcher for the menu.
	uiReturnToMenu func() error
	// uiFrontendRunning reports whether the frontend process is up and
	// holding its activity lease; nil means probe the lease file. Tests
	// replace it.
	uiFrontendRunning func() bool
	// uiReloadWait replaces frontendReloadWait; tests shorten it.
	uiReloadWait *time.Duration
	lastLauncher platforms.Launcher
	platforms.MenuReturn
	shared.InputManager
	playerInput      *mainPlayerInput
	arcadeCardLaunch arcadeCardLaunchCache
	coreLoads        coreLoadStops
	stopIntent       platforms.StopIntent
	processMu        syncutil.RWMutex
	platformMu       syncutil.Mutex
	consoleGlyphsMu  syncutil.Mutex
	// uiAbandonedPID is the orphaned status file pid HandOffUI last gave up
	// waiting on.
	uiAbandonedPID      atomic.Int64
	trackedProcessGroup bool
}

func NewPlatform() *Platform {
	p := &Platform{
		platformMu:       syncutil.Mutex{},
		fs:               afero.NewOsFs(),
		launchShortCore:  mgls.LaunchShortCore,
		launchBasicFile:  mgls.LaunchBasicFile,
		launchCoreAtRBF:  mgls.LaunchCoreAtRBF,
		launchSystemCore: mgls.LaunchCore,
	}
	p.consoleManager = newConsoleManager(p)
	p.playerInput = newMainPlayerInput(p.fs)
	p.PlayerGamepad = p.playerInput
	p.profileData = newProfileDataManager(p.fs)
	p.battery = newBatteryBoard()
	return p
}

// ContainerExtensions are the files MiSTer opens as folders in a launch
// path: zip and 7z archives, .txt game lists and .vhd disk images.
func (*Platform) ContainerExtensions() []string {
	return []string{".zip", ".7z", ".txt", ".vhd"}
}

func (p *Platform) setLastLauncher(l *platforms.Launcher) {
	p.platformMu.Lock()
	defer p.platformMu.Unlock()
	p.lastLauncher = *l
}

type oldDb struct {
	Uids  map[string]string
	Texts map[string]string
}

func (p *Platform) getDB() oldDb {
	p.platformMu.Lock()
	defer p.platformMu.Unlock()
	return oldDb{
		Uids:  p.uidMap,
		Texts: p.textMap,
	}
}

func (p *Platform) GetDBLoadTime() time.Time {
	p.platformMu.Lock()
	defer p.platformMu.Unlock()
	return p.dbLoadTime
}

func (p *Platform) SetDB(uidMap, textMap map[string]string) {
	p.platformMu.Lock()
	defer p.platformMu.Unlock()
	p.dbLoadTime = time.Now()
	p.uidMap = uidMap
	p.textMap = textMap
}

func (*Platform) ID() string {
	return platformids.Mister
}

func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	allReaders := []readers.Reader{
		tty2oled.NewReader(cfg, p),
		pn532.NewReader(cfg),
		ccid.NewReader(cfg),
		libnfc.NewACR122Reader(cfg),
		libnfc.NewLegacyUARTReader(cfg),
		libnfc.NewLegacyI2CReader(cfg),
		file.NewReader(cfg),
		newOperatorReader(cfg, p.fs),
		simpleserial.NewReader(cfg),
		simpleserialble.NewReader(cfg),
		rs232barcode.NewReader(cfg),
		opticaldrive.NewReader(cfg),
		mqtt.NewReader(cfg),
		externaldrive.NewReader(cfg),
		zapdisplay.NewReaderWithDefaults(cfg, true),
	}

	var enabled []readers.Reader
	for _, r := range allReaders {
		metadata := r.Metadata()
		driver := config.DriverInfo{
			ID:                metadata.ID,
			DefaultEnabled:    metadata.DefaultEnabled,
			DefaultAutoDetect: metadata.DefaultAutoDetect,
		}
		if cfg.IsReaderEnabled(driver, config.ReaderEnableContextCandidate) {
			enabled = append(enabled, r)
		}
	}
	return enabled
}

func (p *Platform) StartPre(cfg *config.Instance) error {
	startPreStart := time.Now()
	p.coreLoads.noteMainStarting(startPreStart)
	// Loading the CA bundles takes about half a second of CPU here and
	// creating the uinput devices is mostly a fixed wait. Both run while the
	// service opens its databases, and FinishStartPre waits for them before
	// anything can use the network or press input.
	p.StartDevices(cfg, true)
	tlsDone := make(chan struct{})
	p.tlsDone = tlsDone
	go func() {
		defer close(tlsDone)
		configureTLSRootFallback()
	}()
	// A previous Core run may have exited with a player button pressed.
	if p.playerInput.Available() {
		if err := p.playerInput.ReleaseAll(); err != nil {
			log.Warn().Err(err).Msg("failed to release player input")
		}
	}

	p.cmdMappings = map[string]func(platforms.Platform, *platforms.CmdEnv) (platforms.CmdResult, error){
		"mister.ini":       CmdIni,
		"mister.core":      CmdLaunchCore,
		"mister.script":    cmdMisterScript(p),
		"mister.mgl":       CmdMisterMgl,
		"mister.wallpaper": CmdWallpaper,

		"ini": CmdIni, // DEPRECATED
	}

	// Load CSV mappings synchronously: the API begins accepting scans before
	// deferredStartPre runs, and a token scanned in that window would miss
	// any user-configured nfc.csv override. The load is cheap (no-op fast
	// path when nfc.csv is absent; <10ms parse otherwise).
	uids, texts, err := LoadCsvMappings()
	if err != nil {
		// A malformed nfc.csv is user-supplied data, not a code fault; log at
		// Warn so it stays out of Sentry while remaining visible locally.
		log.Warn().Msgf("error loading mappings: %s", err)
	} else {
		p.SetDB(uids, texts)
		log.Info().Int("uid_count", len(uids)).Int("text_count", len(texts)).Msg("CSV mappings loaded")
	}

	// Start the watcher synchronously so its stopper is committed to the
	// platform before StartPre returns. If we deferred this into a goroutine,
	// a fast Stop() could read p.stopMappingsWatcher == nil and miss the
	// close, leaking the watcher's listener goroutine.
	closeMappingsWatcher, err := StartCsvMappingsWatcher(
		p.GetDBLoadTime,
		p.SetDB,
	)
	if err != nil {
		log.Error().Msgf("error starting mappings watcher: %s", err)
	}
	p.platformMu.Lock()
	p.stopMappingsWatcher = closeMappingsWatcher
	p.platformMu.Unlock()

	log.Info().Int64("duration_ms", time.Since(startPreStart).Milliseconds()).
		Msg("StartPre finished")
	return nil
}

var configureTLSDefaults = tlsroots.ConfigureDefaults

var configureZapLinkHTTPTransport = zapscript.ConfigureHTTPTransport

var configureInstallerHTTPTransport = installer.ConfigureHTTPTransport

func configureTLSRootFallback() {
	fallbackPaths := []string{
		misterconfig.UpdateAllDownloaderCACert,
		misterconfig.SystemCACert,
	}

	usedPath, err := configureTLSDefaults(fallbackPaths)
	if err != nil {
		log.Warn().Err(err).Msg("failed to configure MiSTer TLS CA fallback")
		return
	}

	configureZapLinkHTTPTransport()
	configureInstallerHTTPTransport()

	if usedPath == "" {
		log.Debug().Msg("no MiSTer TLS CA fallback bundle found")
		return
	}

	log.Info().Str("path", usedPath).Msg("configured MiSTer TLS CA fallback bundle")
}

// FinishStartPre waits for the CA bundles and input devices StartPre began
// loading and creating.
func (p *Platform) FinishStartPre() error {
	if p.tlsDone != nil {
		<-p.tlsDone
	}
	if err := p.WaitDevices(); err != nil {
		return fmt.Errorf("failed to initialize input devices: %w", err)
	}
	return nil
}

func (p *Platform) StartPost(
	ctx context.Context,
	cfg *config.Instance,
	launcherManager platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	db *database.Database,
	scheduler *idle.Scheduler,
) error {
	p.ctx = ctx
	p.launcherManager = launcherManager
	p.activeMedia = activeMedia
	p.setActiveMedia = setActiveMedia
	StartResourceTopologyManager(ctx)

	tr, stopTr, err := tracker.StartTracker(
		ctx,
		cfg,
		p,
		activeMedia,
		setActiveMedia,
		db,
	)
	if err != nil {
		return fmt.Errorf("failed to start tracker: %w", err)
	}

	p.tracker = tr
	p.stopTracker = stopTr

	// Defer the arcade DB update to the idle scheduler so it doesn't
	// compete with the launcher's first request for the network or the
	// single ARM core. Production always supplies a scheduler; the nil
	// branch is reached only in tests where the network task is unwanted,
	// and we skip rather than spawn a goroutine that could outlive Stop().
	arcadeDBTask := func(ctx context.Context) {
		haveInternet := helpers.WaitForInternetContext(ctx, 30)
		if !haveInternet {
			log.Warn().Msg("no internet connection, skipping network tasks")
			return
		}

		arcadeDbUpdated, err := arcadedb.UpdateArcadeDb(p)
		switch {
		case err != nil:
			// Non-fatal: an embedded arcade database is used as a fallback. Download
			// failures are usually network/rate-limit issues, not code faults.
			log.Warn().Msgf("failed to download arcade database: %s", err)
		case arcadeDbUpdated:
			log.Info().Msg("arcade database updated")
			tr.ReloadNameMap()
		default:
			log.Info().Msg("arcade database is up to date")
		}

		m, err := arcadedb.ReadArcadeDb(p)
		if err != nil {
			log.Error().Msgf("failed to read arcade database: %s", err)
		} else {
			log.Info().Msgf("arcade database has %d entries", len(m))
		}
	}
	if scheduler != nil {
		scheduler.Schedule(
			ctx, "arcade-db-update",
			5*time.Second, 300*time.Second,
			arcadeDBTask,
		)
	} else {
		// No scheduler — only happens in tests where the network task is
		// unwanted. Skip rather than spawning a goroutine that could
		// outlive Stop() and race shutdown.
		log.Debug().Msg("no idle scheduler; skipping arcade DB update")
	}

	// Keep the early start init script in place. It needs a remount of the
	// root filesystem, so it waits for the idle scheduler like the other
	// background work rather than adding to startup.
	if scheduler != nil {
		scheduler.Schedule(
			ctx, "mister-init-script",
			5*time.Second, 300*time.Second,
			installInitScript,
		)
	}

	// One-time cleanup: resolve legacy MediaHistory rows recorded under a
	// bare arcade set name (from before the tracker could canonicalize
	// externally detected arcade launches) to their real .mra path and
	// identity. Deferred to the idle scheduler for the same reason as the
	// arcade DB update; the task itself retries internally until it
	// succeeds, since Schedule only runs it once.
	if scheduler != nil {
		scheduler.Schedule(
			ctx, "arcade-history-backfill",
			5*time.Second, 300*time.Second,
			func(ctx context.Context) { tracker.RunArcadeHistoryBackfill(ctx, db, tr) },
		)
	} else {
		log.Debug().Msg("no idle scheduler; skipping arcade history backfill")
	}

	// If the RBF cache loaded from disk but its shallow manifest drifted,
	// the persisted entries are still serving requests but a rescan is
	// needed to pick up any added/removed cores. Defer the rescan to the
	// idle scheduler so it doesn't compete with the launcher's first
	// requests for the single ARM core or the SQLite file lock.
	switch {
	case scheduler == nil && cores.GlobalRBFCache.NeedsRescan():
		log.Debug().Msg("no idle scheduler; skipping RBF rescan")
	case scheduler != nil && cores.GlobalRBFCache.NeedsRescan():
		scheduler.Schedule(
			ctx, "rbf-rescan",
			5*time.Second, 60*time.Second,
			func(_ context.Context) {
				cores.GlobalRBFCache.Refresh()
				// The launcher cache's Available/AvailabilityReason and
				// LauncherRuntime detail were computed against the RBF
				// cache as it stood before this rescan; rebuild it so a
				// core added or removed since boot is reflected without
				// requiring a manual launchers.refresh call.
				helpers.GlobalLauncherCache.Refresh(p, cfg)
			},
		)
	}

	return nil
}

func (p *Platform) Stop() error {
	if p.stopTracker != nil {
		err := p.stopTracker()
		if err != nil {
			return err
		}
	}

	p.CloseDevices()

	p.platformMu.Lock()
	stopWatcher := p.stopMappingsWatcher
	p.platformMu.Unlock()
	if stopWatcher != nil {
		if err := stopWatcher(); err != nil {
			return err
		}
	}

	return nil
}

func (p *Platform) SetTrackedProcess(proc *os.Process) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	if p.trackedProcess != proc {
		p.processDone = nil
		p.trackedProcessGroup = false
	}
	p.trackedProcess = proc
}

// setTrackedProcessWithCleanup sets tracked process lifecycle state.
func (p *Platform) setTrackedProcessWithCleanup(proc *os.Process, done chan struct{}, processGroup bool) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	p.trackedProcess = proc
	p.processDone = done
	p.trackedProcessGroup = processGroup
}

// hasTrackedProcess reports whether a launched process is still tracked.
func (p *Platform) hasTrackedProcess() bool {
	p.processMu.RLock()
	defer p.processMu.RUnlock()
	return p.trackedProcess != nil
}

// clearTrackedProcess clears lifecycle state when proc is still current.
func (p *Platform) clearTrackedProcess(proc *os.Process) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	if p.trackedProcess != proc {
		return
	}
	p.trackedProcess = nil
	p.processDone = nil
	p.trackedProcessGroup = false
	if p.stopRequestedProc == proc {
		p.stopRequestedProc = nil
	}
}

// clearMediaAfterProcessExit clears the active media once a console launcher
// process has ended on its own. It does nothing when Core stopped the process
// (the stop path clears media itself), when a newer process is tracked, or when
// the active media belongs to a different launcher.
func (p *Platform) clearMediaAfterProcessExit(proc *os.Process, launcherID string) bool {
	p.processMu.RLock()
	current := p.trackedProcess == proc
	stoppedByCore := p.stopRequestedProc == proc
	p.processMu.RUnlock()
	if !current || stoppedByCore || p.setActiveMedia == nil {
		return false
	}
	if p.activeMedia != nil {
		media := p.activeMedia()
		if media == nil || media.LauncherID != launcherID {
			return false
		}
	}
	p.setActiveMedia(nil)
	return true
}

// processStoppedByCore reports whether Core asked proc to stop.
func (p *Platform) processStoppedByCore(proc *os.Process) bool {
	p.processMu.RLock()
	defer p.processMu.RUnlock()
	return p.stopRequestedProc == proc
}

// processPreempted reports whether Core stopped proc so another launch could
// start, which then sets up the screen it needs itself.
func (p *Platform) processPreempted(proc *os.Process) bool {
	p.processMu.RLock()
	defer p.processMu.RUnlock()
	return p.stopRequestedProc == proc && p.stopIntent == platforms.StopForPreemption
}

func (p *Platform) ScanHook(token *tokens.Token) error {
	f, err := os.Create(misterconfig.TokenReadFile)
	if err != nil {
		return fmt.Errorf("unable to create scan result file %s: %w", misterconfig.TokenReadFile, err)
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)

	_, err = fmt.Fprintf(f, "%s,%s", token.UID, token.Text)
	if err != nil {
		return fmt.Errorf("unable to write scan result file %s: %w", misterconfig.TokenReadFile, err)
	}

	p.lastScan = token

	// stop SAM from playing anything else
	if _, err := os.Stat("/tmp/.SAM_tmp/SAM_Joy_Activity"); err == nil {
		//nolint:gosec // SAM integration temp file
		err = os.WriteFile("/tmp/.SAM_tmp/SAM_Joy_Activity", []byte("zaparoo"), 0o644)
		if err != nil {
			log.Error().Msgf("error writing to SAM_Joy_Activity: %s", err)
		}
	}

	return nil
}

func (*Platform) RootDirs(cfg *config.Instance) []string {
	// Shared with MiSTeX, so the list itself lives in misterconfig.
	return misterconfig.RootDirs(cfg)
}

func (p *Platform) filesystem() afero.Fs {
	if p.fs != nil {
		return p.fs
	}
	return afero.NewOsFs()
}

func (*Platform) Settings() platforms.Settings {
	return platforms.Settings{
		DataDir:               misterconfig.DataDir,
		ConfigDir:             misterconfig.DataDir,
		TempDir:               misterconfig.TempDir,
		LogDir:                misterconfig.TempDir,
		ZipsAsDirs:            true,
		DisableZapScriptInTUI: true,
		ResourceConstrained:   true,
	}
}

func signalTrackedProcess(proc *os.Process, processGroup bool, signal syscall.Signal) error {
	if processGroup {
		if err := syscall.Kill(-proc.Pid, signal); err != nil {
			return fmt.Errorf("signal process group: %w", err)
		}
		return nil
	}
	if err := proc.Signal(signal); err != nil {
		return fmt.Errorf("signal process: %w", err)
	}
	return nil
}

func trackedProcessGroupAlive(proc *os.Process, processGroup bool) bool {
	if !processGroup {
		return false
	}
	return !errors.Is(syscall.Kill(-proc.Pid, 0), syscall.ESRCH)
}

func killRemainingProcessGroup(proc *os.Process, processGroup bool) {
	if !trackedProcessGroupAlive(proc, processGroup) {
		return
	}

	log.Warn().Msg("tracked process group still alive after leader exit, sending SIGKILL")
	if err := signalTrackedProcess(proc, true, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		log.Warn().Err(err).Msg("failed to SIGKILL remaining process group")
		return
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for trackedProcessGroupAlive(proc, true) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForTrackedProcess(proc *os.Process, done chan struct{}) chan struct{} {
	if done != nil {
		return done
	}

	waitDone := make(chan struct{})
	go func() {
		_, _ = proc.Wait()
		close(waitDone)
	}()
	return waitDone
}

func stopTrackedProcess(proc *os.Process, done chan struct{}, processGroup bool, gracefulStop func() error) {
	const (
		gracefulTimeout = 5 * time.Second
		termTimeout     = 2 * time.Second
		killTimeout     = 500 * time.Millisecond
	)

	waitDone := waitForTrackedProcess(proc, done)
	gracefulSent := false
	if gracefulStop != nil {
		log.Debug().Msg("using custom Kill function for launcher")
		if err := gracefulStop(); err != nil {
			log.Warn().Err(err).Msg("custom Kill function failed, falling back to SIGTERM")
		} else {
			gracefulSent = true
		}
	}
	if !gracefulSent {
		log.Debug().Msg("sending SIGTERM to tracked process")
		if err := signalTrackedProcess(proc, processGroup, syscall.SIGTERM); err != nil &&
			!errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			log.Warn().Err(err).Msg("failed to SIGTERM tracked process")
		}
	}

	stopped := false
	select {
	case <-waitDone:
		stopped = true
		log.Debug().Msg("tracked process cleanup completed")
	case <-time.After(gracefulTimeout):
	}

	if !stopped && gracefulSent {
		log.Warn().Msg("custom graceful stop timed out, sending SIGTERM")
		if err := signalTrackedProcess(proc, processGroup, syscall.SIGTERM); err != nil &&
			!errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			log.Warn().Err(err).Msg("failed to SIGTERM tracked process")
		}
		select {
		case <-waitDone:
			stopped = true
			log.Debug().Msg("tracked process cleanup completed after SIGTERM")
		case <-time.After(termTimeout):
		}
	}

	if !stopped {
		log.Warn().Msg("tracked process stop timed out, sending SIGKILL")
		if err := signalTrackedProcess(proc, processGroup, syscall.SIGKILL); err != nil &&
			!errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			log.Warn().Err(err).Msg("failed to SIGKILL tracked process")
		}
		select {
		case <-waitDone:
			log.Debug().Msg("tracked process cleanup completed after SIGKILL")
		case <-time.After(killTimeout):
			log.Warn().Msg("tracked process cleanup timed out after SIGKILL")
		}
	}

	killRemainingProcessGroup(proc, processGroup)
}

func (p *Platform) BackupDefinitions() []platforms.BackupDefinition {
	return BackupDefinitions(p.Settings())
}

func (p *Platform) PrepareBackup() (platforms.BackupPlan, func() error, error) {
	definitions := BackupDefinitions(p.Settings())
	if p.profileData == nil {
		return platforms.BackupPlan{Definitions: definitions}, func() error { return nil }, nil
	}
	return p.profileData.prepareBackup(p.Settings(), definitions)
}

func (p *Platform) PrepareBackupRestore() (func(bool) error, error) {
	if p.profileData == nil {
		return func(bool) error { return nil }, nil
	}
	return p.profileData.prepareBackupRestore()
}

func (p *Platform) BackupRestoreRoot() string {
	return BackupRestoreRoot(p.Settings())
}

func BackupRestoreRoot(settings platforms.Settings) string {
	return filepath.Dir(settings.DataDir)
}

func BackupDefinitions(settings platforms.Settings) []platforms.BackupDefinition {
	root := BackupRestoreRoot(settings)
	return []platforms.BackupDefinition{
		{
			Category:     "settings",
			SourceRoot:   root,
			RestoreRoot:  "",
			NonRecursive: true,
			Include: []platforms.BackupPattern{
				{Glob: "MiSTer.ini"},
				{Glob: "MiSTer_alt_*.ini"},
				{Glob: "MiSTer_*.ini"},
				{Glob: "MiSTer.ini.*"},
				{Glob: "downloader.ini"},
				{Glob: filepath.Base(misterconfig.LegacyMappingsPath)},
				{Glob: misterNamesFile},
			},
			Exclude: []platforms.BackupPattern{{Glob: "MiSTer_example.ini"}},
		},
		{
			Category:    "settings",
			SourceRoot:  filepath.Join(root, "config"),
			RestoreRoot: "config",
			Include: []platforms.BackupPattern{
				{Glob: "*.cfg"},
				{Glob: "*.dat"},
				{Glob: "*.f2"},
			},
			Exclude: []platforms.BackupPattern{{Contains: "_recent"}},
		},
		{
			Category:     "inputs",
			SourceRoot:   root,
			RestoreRoot:  "",
			NonRecursive: true,
			Include: []platforms.BackupPattern{
				{Glob: "gamecontrollerdb_user.txt"},
			},
		},
		{
			Category:     "inputs",
			SourceRoot:   filepath.Join(root, "linux"),
			RestoreRoot:  "linux",
			NonRecursive: true,
			Include: []platforms.BackupPattern{
				{Glob: "gamecontrollerdb_user.txt"},
			},
		},
		{
			Category:    "inputs",
			SourceRoot:  filepath.Join(root, "config", "inputs"),
			RestoreRoot: filepath.Join("config", "inputs"),
			Include: []platforms.BackupPattern{
				{Glob: "*.map"},
				{Glob: "*.zip"},
			},
			Exclude: []platforms.BackupPattern{{Glob: filepath.Join("renamed", "*")}},
		},
		{
			Category:    "saves",
			SourceRoot:  filepath.Join(root, "zaparoo", "profiles"),
			RestoreRoot: filepath.Join("zaparoo", "profiles"),
			Include: []platforms.BackupPattern{
				{Contains: "/saves/"},
				{Glob: profileNameFile},
			},
		},
		{
			Category:    "savestates",
			SourceRoot:  filepath.Join(root, "zaparoo", "profiles"),
			RestoreRoot: filepath.Join("zaparoo", "profiles"),
			Include:     []platforms.BackupPattern{{Contains: "/savestates/"}},
		},
		{
			Category:    "saves",
			SourceRoot:  filepath.Join(root, "saves"),
			RestoreRoot: "saves",
			Include:     []platforms.BackupPattern{{All: true}},
		},
		{
			Category:    "savestates",
			SourceRoot:  filepath.Join(root, "savestates"),
			RestoreRoot: "savestates",
			Include:     []platforms.BackupPattern{{All: true}},
		},
	}
}

// AtMenu reports whether the menu core is running and no core Core launched
// is still loading, which a core launched without a game never reports
// through active media.
func (p *Platform) AtMenu() bool {
	return p.tracker == nil || p.tracker.AtMenu()
}

func (p *Platform) clearTrackedActiveGame() {
	if p.tracker != nil {
		if err := p.tracker.ClearActiveGame(); err != nil {
			log.Warn().Err(err).Msg("failed to clear MiSTer active-game tracker")
		}
		return
	}
	if p.setActiveMedia != nil {
		p.setActiveMedia(nil)
	}
}

// InsertCoin inserts a coin for player in the running core. It is the
// insert_coin control of every core launcher, and what input.coinpN uses when
// the running launcher defines no insert_coin control of its own.
func (p *Platform) InsertCoin(ctx context.Context, player int) error {
	return insertCoin(ctx, p.playerInput, p.KeyboardPress, player)
}

// KeyboardPressSequence primes Main's virtual keyboard when a core has loaded
// since the last sequence, so the first typed keys are not lost.
func (p *Platform) KeyboardPressSequence(args []string, interKeyDelay time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), readyPrimeSettle*5)
	defer cancel()
	if err := launchReadiness.primeForInput(ctx); err != nil {
		log.Debug().Err(err).Msg("keyboard priming cut short; continuing")
	}
	if err := p.InputManager.KeyboardPressSequence(args, interKeyDelay); err != nil {
		return fmt.Errorf("keyboard sequence: %w", err)
	}
	return nil
}

func (p *Platform) StopActiveLauncher(intent platforms.StopIntent) error {
	p.processMu.Lock()
	p.stopIntent = intent
	proc := p.trackedProcess
	done := p.processDone
	processGroup := p.trackedProcessGroup
	if proc != nil {
		p.stopRequestedProc = proc
	}
	p.processMu.Unlock()

	if proc == nil && intent == platforms.StopForPreemption && p.launcherManager != nil {
		p.launcherManager.NewContext()
	}

	// Capture the current launcher cleanup before clearing it. Script-tracked
	// processes do not set lastLauncher and must not inherit a stale Kill hook.
	p.platformMu.Lock()
	customKill := p.lastLauncher.Kill
	if proc != nil {
		p.lastLauncher = platforms.Launcher{}
	}
	p.platformMu.Unlock()

	if proc != nil {
		if intent == platforms.StopForMenu {
			// A tracked launcher can load its own core, as Moonlight loads
			// H264. Main drops a menu request sent while that core loads, so
			// record the stop for the core to be stopped once it is up. Done
			// before the process stops so a core arriving meanwhile is caught.
			p.coreLoads.stopWhenLoaded(time.Now())
		}
		var gracefulStop func() error
		if customKill != nil {
			gracefulStop = func() error {
				return customKill(&config.Instance{})
			}
		}
		stopTrackedProcess(proc, done, processGroup, gracefulStop)
		if done == nil {
			p.clearTrackedProcess(proc)
		}
	}

	p.clearTrackedActiveGame()

	if proc == nil && intent == platforms.StopForMenu && p.idleOnMenu() {
		// Reloading the menu would only restart it, and Main drops a launch
		// sent while the menu core loads.
		log.Debug().Msg("no tracked process and already on the menu, not reloading it")
	} else if proc == nil && (intent == platforms.StopForMenu || intent == platforms.StopForConsoleReset) {
		log.Debug().Msg("no tracked process - calling ReturnToMenu directly")
		if err := p.loadMenu(intent == platforms.StopForMenu); err != nil {
			log.Warn().Err(err).Msg("failed to return to menu after stopping launcher")
			// The core is still running, so callers must not treat it as stopped.
			return fmt.Errorf("%w: %w", platforms.ErrStopFailed, err)
		}
	}

	if intent == platforms.StopForPreemption && proc != nil && p.launcherManager != nil {
		p.launcherManager.NewContext()
	}

	return nil
}

// idleOnMenu reports whether Main shows the menu with no launched core still
// on its way, so there is nothing for a stop to return from.
func (p *Platform) idleOnMenu() bool {
	// Loading first: a core that comes up after this read is then seen by
	// the core name read below.
	if p.coreLoads.loading(time.Now()) {
		return false
	}
	return stopCoreName() == misterconfig.MenuCore
}

// ReturnToMenu stops what is running and loads the menu core. A core still
// being loaded for a launch is stopped once it is up: Main drops the menu
// request it gets while loading a core.
func (p *Platform) ReturnToMenu() error {
	return p.loadMenu(true)
}

func (p *Platform) loadMenu(stopLoadingCore bool) error {
	p.processMu.Lock()
	hasTrackedProcess := p.trackedProcess != nil
	p.processMu.Unlock()
	if hasTrackedProcess {
		return p.StopActiveLauncher(platforms.StopForMenu)
	}

	// Restore console cursor state on both TTYs
	if err := p.consoleManager.Restore(f9ConsoleVT); err != nil {
		log.Warn().Err(err).Msg("failed to restore tty1 cursor")
	}
	if armLauncherVT != f9ConsoleVT {
		if err := p.consoleManager.Restore(armLauncherVT); err != nil {
			log.Warn().Err(err).Msgf("failed to restore tty%s cursor", armLauncherVT)
		}
	}

	time.Sleep(p.coreLoads.commandsReadIn(time.Now()))
	undoStop := func() {}
	if stopLoadingCore {
		// Before the request, so a core coming up meanwhile is caught.
		undoStop = p.coreLoads.stopWhenLoaded(time.Now())
	}
	err := p.coreLoads.requestMenu(mistermain.LaunchMenu)
	if err != nil {
		undoStop()
		log.Error().Err(err).Msg("failed to launch menu")
		return fmt.Errorf("failed to launch menu: %w", err)
	}
	p.clearTrackedActiveGame()

	// Wait for menu transition to settle
	time.Sleep(300 * time.Millisecond)

	// Clear console active flag - we're back in FPGA mode
	p.consoleManager.mu.Lock()
	p.consoleManager.active = false
	p.consoleManager.mu.Unlock()

	return nil
}

// isFPGAActive checks if an FPGA core is currently running (not menu).
// This reads the CORENAME file which MiSTer updates whenever cores change.
// Returns true when a game/system core is active, false when in menu or on error.
// This detects ALL active cores, even those launched outside Zaparoo.
func (*Platform) isFPGAActive() bool {
	coreName := mistermain.GetActiveCoreName()
	return coreName != "" && coreName != misterconfig.MenuCore
}

func (p *Platform) LaunchSystem(cfg *config.Instance, id string) error {
	// Handle menu specially - launch menu core directly
	if strings.EqualFold(id, platforms.SystemMenu) {
		if err := p.coreLoads.requestMenu(mistermain.LaunchMenu); err != nil {
			return fmt.Errorf("failed to launch menu: %w", err)
		}
		p.clearTrackedActiveGame()
		return nil
	}

	system, err := cores.LookupCore(id)
	if err != nil {
		return fmt.Errorf("failed to lookup system %s: %w", id, err)
	}
	p.coreLoads.waitForMain()
	// A stop sent while this core loads must still reach it.
	p.coreLoads.launched(time.Now())

	// The bare Minimig core boots without AmigaVision's settings, to a black
	// screen. With AmigaVision installed, the menu's Amiga entry is its MGL.
	if system.ID == systemdefs.SystemAmiga {
		if mglPath, ok := installedAmigaVisionMGL(); ok {
			if launchErr := p.launchBasicFilePath(mglPath); launchErr != nil {
				return fmt.Errorf("failed to launch AmigaVision: %w", launchErr)
			}
			p.clearTrackedActiveGame()
			return nil
		}
	}

	launchCore := p.launchSystemCore
	if launchCore == nil {
		launchCore = mgls.LaunchCore
	}
	if err = launchCore(cfg, p, system); err != nil {
		// The system's own core is not installed, but an alternate
		// implementation of it may be. Launchers are already ordered by
		// preference, so the first core-backed one that resolves is the one a
		// media launch for this system would have used: an install carrying
		// only the alternate should not be told the system has no core.
		if launcher, ok := p.installedAltSystemLauncher(cfg, id); ok {
			return p.LaunchSystemLauncher(cfg, id, launcher)
		}
		return fmt.Errorf("failed to launch core: %w", err)
	}
	p.clearTrackedActiveGame()
	return nil
}

// installedAltSystemLauncher finds an installed alternate core for a system,
// in the launcher list's own preference order.
func (p *Platform) installedAltSystemLauncher(
	cfg *config.Instance, systemID string,
) (*platforms.Launcher, bool) {
	launchers := p.Launchers(cfg)
	for i := range launchers {
		l := &launchers[i]
		// A derived launcher only runs when named.
		if l.SystemID != systemID || l.ID == systemID || l.BaseID != "" ||
			!misterCoreBacked(l.ID, systemID) {
			continue
		}
		if _, ok := cores.GlobalRBFCache.ResolveLauncherStrict(cfg, l.ID, systemID); ok {
			return l, true
		}
	}
	return nil, false
}

// LaunchSystemLauncher implements platforms.SystemLauncherSelector, loading
// the specific core a launcher maps to (e.g. an alt core) instead of the
// system's default. The caller (cmdSystem) has already verified launcher
// belongs to systemID.
func (p *Platform) LaunchSystemLauncher(cfg *config.Instance, systemID string, launcher *platforms.Launcher) error {
	if launcher.BaseID == "" && !misterCoreBacked(launcher.ID, systemID) {
		return fmt.Errorf("launcher has no selectable core: %s", launcher.ID)
	}
	rbfInfo, ok := resolveLauncherCore(cfg, launcher, systemID)
	if !ok {
		corePath := launcher.LoadPath
		if corePath == "" {
			corePath = misterExpectedCorePath(cfg, launcher.ID, systemID)
		}
		log.Warn().Str("launcher", launcher.ID).Str("rbf", corePath).Msg("core not installed")
		return errMissingCore(corePath)
	}
	launch := p.launchCoreAtRBF
	if launch == nil {
		launch = mgls.LaunchCoreAtRBF
	}
	p.coreLoads.waitForMain()
	p.coreLoads.launched(time.Now())
	var expected string
	if launcher.LoadPath != "" {
		expected = systemID
	}
	p.expectCustomCore(expected)
	if err := launch(rbfInfo); err != nil {
		p.expectCustomCore("")
		return fmt.Errorf("failed to launch core: %w", err)
	}
	p.clearTrackedActiveGame()
	return nil
}

func (*Platform) NormalizeLaunchPath(path string) string {
	return checkInZip(path)
}

func (p *Platform) LaunchMedia(
	cfg *config.Instance, path string, launcher *platforms.Launcher, db *database.Database,
	opts *platforms.LaunchOptions,
) error {
	log.Info().Msgf("launch media: %s", path)
	// Main drops a load sent while it brings up a menu just asked for.
	p.coreLoads.waitForMain()
	p.coreLoads.launched(time.Now())
	path = p.NormalizeLaunchPath(path)

	if launcher == nil {
		foundLauncher, err := helpers.FindLauncher(cfg, p, path)
		if err != nil {
			return fmt.Errorf("launch media: error finding launcher: %w", err)
		}
		launcher = &foundLauncher
	}

	// Counting every launcher that matches the path asks all of them, so it
	// is only done when debug logging would show it.
	if e := log.Debug(); e.Enabled() {
		e.Int("available_launchers", len(helpers.PathToLaunchers(cfg, p, path))).
			Str("path", path).Msg("launchers matching media")
	}
	log.Info().
		Str("launcher", launcher.ID).
		Str("path", path).
		Msg("launching media")
	err := platforms.DoLaunch(&platforms.LaunchParams{
		Context:        p.ctx,
		Config:         cfg,
		Platform:       p,
		SetActiveMedia: p.setActiveMedia,
		Launcher:       launcher,
		Path:           path,
		DB:             db,
		Options:        opts,
	}, helpers.GetPathName)
	if err != nil {
		return fmt.Errorf("launch media: error launching: %w", err)
	}

	// The core is left to settle before another launch is sent, but this
	// one returns now: the next launch waits out what is left.
	p.coreLoads.settleAfterLaunch(time.Now())

	p.setLastLauncher(launcher)
	return nil
}

// WaitForLaunchReady implements platforms.LaunchReadyWaiter: a launch made
// while MiSTer is still starting waits until Main takes commands.
func (p *Platform) WaitForLaunchReady(ctx context.Context) error {
	return p.coreLoads.waitForMainStart(ctx)
}

// WaitForLaunchSettle implements platforms.LaunchSettler: a command that
// follows a launch in the same script waits, as the next launch does, for the
// launched core to settle.
func (p *Platform) WaitForLaunchSettle(ctx context.Context) error {
	return p.coreLoads.waitSettled(ctx)
}

func (p *Platform) ForwardCmd(env *platforms.CmdEnv) (platforms.CmdResult, error) {
	if f, ok := p.cmdMappings[env.Cmd.Name]; ok {
		return f(p, env)
	}
	return platforms.CmdResult{}, fmt.Errorf("command not supported on mister: %s", env.Cmd)
}

func (p *Platform) LookupMapping(t *tokens.Token) (string, bool) {
	oldDb := p.getDB()

	// check nfc.csv uids
	if v, ok := oldDb.Uids[t.UID]; ok {
		log.Info().Msg("launching with csv uid match override")
		return v, true
	}

	// check nfc.csv texts
	for pattern, cmd := range oldDb.Texts {
		// check if pattern is a regex
		re, err := helpers.CachedCompile(pattern)
		// not a regex
		if err != nil {
			if pattern, ok := oldDb.Texts[t.Text]; ok {
				log.Info().Msg("launching with csv text match override")
				return pattern, true
			}

			return "", false
		}

		// regex
		if re.MatchString(t.Text) {
			log.Info().Msg("launching with csv regex text match override")
			return cmd, true
		}
	}

	return "", false
}

type Romset struct {
	Name    string `xml:"name,attr"`
	AltName string `xml:"altname,attr"`
}

type Romsets struct {
	XMLName xml.Name `xml:"romsets"`
	Romsets []Romset `xml:"romset"`
}

func readRomsets(filePath string) ([]Romset, error) {
	f, err := os.Open(filePath) //nolint:gosec // Internal romset file path
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer func(f *os.File) {
		err := f.Close()
		if err != nil {
			log.Warn().Err(err).Msg("failed to close file")
		}
	}(f)

	var romsets Romsets
	if err := xml.NewDecoder(f).Decode(&romsets); err != nil {
		return nil, fmt.Errorf("failed to decode XML: %w", err)
	}

	return romsets.Romsets, nil
}

// isInsideGameFolder checks if a path is a file inside an extracted game folder.
// A game folder is any directory under a NEOGEO path that matches romsets.xml.
//
// Example: /media/fat/games/NEOGEO/ct2k3sa/crom0
//   - NEOGEO path: /media/fat/games/NEOGEO
//   - Directory segment: ct2k3sa (matches romsets -> game folder)
//   - File inside: crom0
//   - Returns true
//
// Example: /media/fat/games/NEOGEO/favorites/ct2k3sa/crom0
//   - NEOGEO path: /media/fat/games/NEOGEO
//   - Directory segment: ct2k3sa (matches romsets -> game folder)
//   - File inside: crom0
//   - Returns true
//
// Example: /media/fat/games/NEOGEO/collection/game.neo
//   - NEOGEO path: /media/fat/games/NEOGEO
//   - Directory segment: collection (not in romsets -> not a game folder)
//   - Returns false
func isInsideGameFolder(
	lowerPath string,
	romsetNames map[string]string,
	normalizedNeogeoPaths []string,
) bool {
	for _, neoPath := range normalizedNeogeoPaths {
		// Ensure neoPath ends with separator for correct prefix matching
		neoPathWithSep := neoPath
		if !strings.HasSuffix(neoPathWithSep, string(filepath.Separator)) {
			neoPathWithSep += string(filepath.Separator)
		}

		if !strings.HasPrefix(lowerPath, neoPathWithSep) {
			continue
		}

		// Get the relative path after NEOGEO folder
		relPath := lowerPath[len(neoPathWithSep):]
		if relPath == "" {
			continue // Path is the NEOGEO folder itself
		}

		// Split into components
		parts := strings.Split(relPath, string(filepath.Separator))
		if len(parts) < 2 {
			continue // Not deep enough to be inside a folder
		}

		// Any directory segment before the file can be the game folder.
		for _, dir := range parts[:len(parts)-1] {
			if _, isGame := romsetNames[dir]; isGame {
				return true
			}
		}
	}
	return false
}

func collectNeoGeoRomsetEntries(
	ctx context.Context,
	fs afero.Fs,
	root string,
	romsetNames map[string]string,
	seen map[string]struct{},
) ([]platforms.ScanResult, error) {
	results := make([]platforms.ScanResult, 0)
	cleanRoot := filepath.Clean(root)

	err := afero.Walk(fs, cleanRoot, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			log.Warn().Err(walkErr).Str("path", path).Msg("unable to read neogeo entry")
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if path == cleanRoot {
			return nil
		}

		base := info.Name()
		isDirectory := info.IsDir()
		if info.Mode()&os.ModeSymlink != 0 {
			targetInfo, statErr := fs.Stat(path)
			isDirectory = statErr == nil && targetInfo.IsDir()
			log.Debug().Str("path", path).Bool("directory", isDirectory).
				Msg("neogeo symlink candidate found")
		}
		if isDirectory {
			if base == "__MACOSX" || strings.HasPrefix(base, ".") {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			markerPath := filepath.Join(path, ".zaparooignore")
			if _, statErr := fs.Stat(markerPath); statErr == nil {
				log.Info().Str("path", path).Msg("skipping directory with .zaparooignore marker")
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		lowerBase := strings.ToLower(base)
		candidateID := lowerBase
		isZip := filepath.Ext(lowerBase) == ".zip"
		if isZip {
			candidateID = strings.TrimSuffix(lowerBase, filepath.Ext(lowerBase))
		} else if !isDirectory {
			// Plain files such as .neo are already in the walked results;
			// applyNeoGeoRomsetNames names those in place.
			return nil
		}

		altName, ok := romsetNames[candidateID]
		if !ok {
			return nil
		}

		cleanPath := filepath.Clean(path)
		if _, ok := seen[cleanPath]; ok {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		seen[cleanPath] = struct{}{}

		results = append(results, platforms.ScanResult{
			Path:  cleanPath,
			Name:  altName,
			NoExt: true,
		})

		if info.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return results, fmt.Errorf("failed to walk neogeo romsets: %w", err)
	}

	return results, nil
}

// filterNeoGeoGameContents filters out scan results that are inside games
// (matching entries in the romsets map), whether those games are:
// - Zip files: paths containing ".zip/" where zip name matches romsets
// - Extracted folders: paths where immediate child of NEOGEO folder matches romsets
//
// Examples of filtered paths:
//   - /NEOGEO/mslug.zip/internal -> filtered (zip game)
//   - /NEOGEO/mslug/crom0 -> filtered (folder game)
//
// Examples of kept paths:
//   - /NEOGEO/mslug.zip -> kept (zip file itself)
//   - /NEOGEO/mslug/ -> kept (folder itself, if indexed)
//   - /NEOGEO/collection.zip/game.neo -> kept (zip is not a game)
//   - /NEOGEO/collection/game.neo -> kept (folder is not a game)
func filterNeoGeoGameContents(
	results []platforms.ScanResult,
	romsetNames map[string]string,
	neogeoPaths []string,
) []platforms.ScanResult {
	filtered := make([]platforms.ScanResult, 0, len(results))

	// Normalize NEOGEO paths for case-insensitive comparison
	normalizedNeogeoPaths := make([]string, len(neogeoPaths))
	for i, p := range neogeoPaths {
		normalizedNeogeoPaths[i] = strings.ToLower(filepath.Clean(p))
	}

	for _, r := range results {
		lowerPath := strings.ToLower(r.Path)

		// Filter paths inside game zips
		if idx := strings.Index(lowerPath, ".zip/"); idx != -1 {
			zipPath := r.Path[:idx+4]
			zipName := strings.TrimSuffix(filepath.Base(zipPath), filepath.Ext(zipPath))
			if _, isGame := romsetNames[strings.ToLower(zipName)]; isGame {
				continue
			}
		}

		// Filter paths inside game folders
		if isInsideGameFolder(lowerPath, romsetNames, normalizedNeogeoPaths) {
			continue
		}

		filtered = append(filtered, r)
	}
	return filtered
}

// applyNeoGeoRomsetNames sets Name on .neo results whose filename stem
// matches a romsets.xml entry, so a standalone mslug.neo gets the same
// title as mslug.zip. It must run after filterNeoGeoGameContents so .neo
// files inside romset zips and folders are already gone. NoExt is left
// false so the extension tag is kept, and Path is never changed. Results
// are updated in place; the return value is the number of entries named.
func applyNeoGeoRomsetNames(results []platforms.ScanResult, romsetNames map[string]string) int {
	named := 0
	for i := range results {
		if results[i].Name != "" {
			continue
		}
		base := filepath.Base(results[i].Path)
		ext := filepath.Ext(base)
		if !strings.EqualFold(ext, ".neo") {
			continue
		}
		altName, ok := romsetNames[strings.ToLower(strings.TrimSuffix(base, ext))]
		if !ok {
			continue
		}
		results[i].Name = altName
		named++
	}
	return named
}

// filterNeoGeoZipToNeoOnly filters results when no romsets.xml is available.
// Only keeps:
// - Files NOT inside zips (top-level .neo files, folders)
// - Files inside zips that end with .neo extension
// - Zip files themselves if they contain no .neo files (likely game ROM sets)
//
// This provides graceful degradation when romsets.xml is missing or invalid.
func filterNeoGeoZipToNeoOnly(results []platforms.ScanResult) []platforms.ScanResult {
	// First pass: identify which zips contain .neo files
	zipsWithNeo := make(map[string]bool)
	allZips := make(map[string]bool)

	for _, r := range results {
		lowerPath := strings.ToLower(r.Path)
		if idx := strings.Index(lowerPath, ".zip/"); idx != -1 {
			zipPath := r.Path[:idx+4]
			allZips[zipPath] = true
			if strings.HasSuffix(lowerPath, ".neo") {
				zipsWithNeo[zipPath] = true
			}
		}
	}

	// Second pass: filter and collect results
	filtered := make([]platforms.ScanResult, 0, len(results))
	for _, r := range results {
		lowerPath := strings.ToLower(r.Path)

		if idx := strings.Index(lowerPath, ".zip/"); idx != -1 {
			zipPath := r.Path[:idx+4]
			if zipsWithNeo[zipPath] && strings.HasSuffix(lowerPath, ".neo") {
				filtered = append(filtered, r)
			}
			continue
		}

		filtered = append(filtered, r)
	}

	// Add zips that don't contain .neo files as launchable games
	for zipPath := range allZips {
		if !zipsWithNeo[zipPath] {
			filtered = append(filtered, platforms.ScanResult{Path: zipPath})
		}
	}

	return filtered
}

func splitAmigaVisionInstallPaths(paths []mediascanner.PathResult) (
	preferred []mediascanner.PathResult,
	other []mediascanner.PathResult,
) {
	preferred = make([]mediascanner.PathResult, 0, len(paths))
	other = make([]mediascanner.PathResult, 0, len(paths))

	for i := range paths {
		path := &paths[i]
		if !hasAmigaVisionImage(path.Path) {
			log.Debug().Str("path", path.Path).Msg("skipping AmigaVision path without boot image")
			continue
		}
		if isPreferredAmigaVisionPath(path.Path) {
			preferred = append(preferred, *path)
			continue
		}
		other = append(other, *path)
	}

	return preferred, other
}

func hasAmigaVisionImage(path string) bool {
	for _, image := range []string{"AmigaVision.hdf", "MegaAGS.hdf"} {
		if _, err := os.Stat(filepath.Join(path, image)); err == nil {
			return true
		}
	}
	return false
}

func isPreferredAmigaVisionPath(path string) bool {
	return strings.HasSuffix(strings.ToLower(filepath.Clean(path)), filepath.Join("games", "amiga"))
}

func isAmigaVisionListingFile(path string) bool {
	cleanPath := filepath.ToSlash(strings.ToLower(filepath.Clean(path)))
	for _, listing := range amigaVisionListings {
		if strings.HasSuffix(cleanPath, "/"+filepath.ToSlash(listing.Path)) {
			return true
		}
	}
	return false
}

func filterAmigaVisionListingFiles(results []platforms.ScanResult) []platforms.ScanResult {
	filtered := make([]platforms.ScanResult, 0, len(results))
	for _, result := range results {
		if isAmigaVisionListingFile(result.Path) {
			continue
		}
		filtered = append(filtered, result)
	}
	return filtered
}

func amigaVisionVirtualPathParts(path string) (amigaVisionVirtualPath, bool) {
	dir := filepath.Dir(path)
	switch strings.ToLower(filepath.Base(dir)) {
	case strings.ToLower(amigaVisionGamesBrowseDir):
		return amigaVisionVirtualPath{
			InstallPath: filepath.Clean(filepath.Join(dir, "..")),
			ListingName: "games.txt",
			GameName:    filepath.Base(path),
		}, true
	case strings.ToLower(amigaVisionDemosBrowseDir):
		return amigaVisionVirtualPath{
			InstallPath: filepath.Clean(filepath.Join(dir, "..")),
			ListingName: "demos.txt",
			GameName:    filepath.Base(path),
		}, true
	default:
		return amigaVisionVirtualPath{}, false
	}
}

func amigaVisionListingContainsGame(installPath, listingName, gameName string) bool {
	f, err := os.Open(filepath.Join(installPath, "listings", listingName)) //nolint:gosec // Internal amiga listing path
	if err != nil {
		return false
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("unable to close amiga txt")
		}
	}()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if scanner.Text() == gameName {
			return true
		}
	}
	return false
}

// amigaVisionVirtualEntryExists reports whether a Games or Demos path names a
// game in the listing of an install with a boot image, which is how the
// scanner built the path.
func amigaVisionVirtualEntryExists(path string) bool {
	virtualPath, ok := amigaVisionVirtualPathParts(path)
	if !ok || !hasAmigaVisionImage(virtualPath.InstallPath) {
		return false
	}
	return amigaVisionListingContainsGame(virtualPath.InstallPath, virtualPath.ListingName, virtualPath.GameName)
}

func isAmigaVisionVirtualPath(path string) bool {
	virtualPath, ok := amigaVisionVirtualPathParts(path)
	if !ok {
		return false
	}
	return hasAmigaVisionImage(virtualPath.InstallPath) ||
		amigaVisionListingContainsGame(virtualPath.InstallPath, virtualPath.ListingName, virtualPath.GameName)
}

func scanAmigaVisionListingFile(path, installPath string, listing amigaVisionListing) []platforms.ScanResult {
	f, err := os.Open(path) //nolint:gosec // Internal amiga games/demos path
	if err != nil {
		log.Warn().Err(err).Str("path", path).Msg("unable to open amiga txt")
		return nil
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Str("path", path).Msg("unable to close amiga txt")
		}
	}()

	var results []platforms.ScanResult
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		name := strings.TrimSpace(scanner.Text())
		if name == "" {
			continue
		}
		results = append(results, platforms.ScanResult{
			Path:  filepath.Join(installPath, listing.BrowseDir, name),
			NoExt: true,
		})
	}
	if err := scanner.Err(); err != nil {
		log.Warn().Err(err).Str("path", path).Msg("unable to scan amiga txt")
	}
	return results
}

// installedAmigaVisionMGL returns the first AmigaVision MGL on the SD card.
func installedAmigaVisionMGL() (string, bool) {
	for _, mglPath := range amigaVisionMGLPaths {
		if _, err := os.Stat(mglPath); err == nil {
			return mglPath, true
		}
	}
	return "", false
}

func amigaVisionMGLScanResults(installPath string, mglPaths []string) []platforms.ScanResult {
	results := make([]platforms.ScanResult, 0, len(mglPaths))
	for _, mglPath := range mglPaths {
		if _, err := os.Stat(mglPath); err != nil {
			continue
		}
		name := filepath.Base(mglPath)
		results = append(results, platforms.ScanResult{
			Path: filepath.Join(installPath, name),
			Name: strings.TrimSuffix(name, filepath.Ext(name)),
		})
	}
	return results
}

func (p *Platform) RefreshLauncherDependencies() error {
	cache := p.launcherRBFCache
	if cache == nil {
		cache = cores.GlobalRBFCache
	}
	cache.SetFilesystem(p.filesystem())
	cache.SetPersistPath(filepath.Join(helpers.DataDir(p), config.CacheDir, cores.RBFCacheFileName))
	if err := cache.ForceRefresh(); err != nil {
		return fmt.Errorf("force refresh RBF cache: %w", err)
	}
	return nil
}

// misterCoreBacked reports whether a launcher is backed by an FPGA core:
// either a registered alt core, or its system has a default RBF.
func misterCoreBacked(launcherID, systemID string) bool {
	if cores.GlobalRBFCache.AltCorePaths(launcherID) != nil {
		return true
	}
	system, ok := cores.Systems()[systemID]
	return ok && system.RBF != ""
}

// errMissingCore is the client-facing error for a launch whose MiSTer core
// is not on the SD card. corePath is the expected core relative to the SD
// root, such as "_Console/SNES". Only its base name is reported, in the
// message and the plugin parameter, so the user knows what to install
// without the message carrying a path. The date and hash placeholders of a
// registered pattern are dropped, so "SNES_<date>_<hash>_DB9" is reported as
// "SNES_DB9". A name outside the core naming charset gets the generic message.
func errMissingCore(corePath string) error {
	message := "the MiSTer core for this system is not installed"
	params := map[string]string{platforms.LaunchRepairParamLauncher: "MiSTer"}
	name := corePlaceholders.Replace(pathpkg.Base(corePath))
	if corePath != "" && !pathpkg.IsAbs(corePath) && validCoreName(name) {
		message = "the MiSTer core " + name + " is not installed"
		params[platforms.LaunchRepairParamPlugin] = name
	}
	//nolint:wrapcheck // the repair error is the whole message; a wrapper would only prefix it
	return platforms.NewLaunchRepairErrorWithReason(
		platforms.LaunchRepairLauncherComponentMissing, params, message,
	)
}

// corePlaceholders drops the placeholders a registered core pattern stands
// in for its build date and hash with.
var corePlaceholders = strings.NewReplacer("_<date>", "", "_<hash>", "")

// validCoreName reports whether name is a short core name made of the
// characters core file names use.
func validCoreName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("_-.", r):
		default:
			return false
		}
	}
	return true
}

// customCoreWait bounds how long after a launch a new core name is taken to be
// the replacement core that launch loaded.
const customCoreWait = 30 * time.Second

func (p *Platform) expectCustomCore(systemID string) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	p.customCoreSystem = systemID
	p.customCoreAt = time.Now()
}

// TakeExpectedCustomCore returns, once, the system a recent launch loaded a
// replacement core for.
func (p *Platform) TakeExpectedCustomCore() (string, bool) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	systemID := p.customCoreSystem
	p.customCoreSystem = ""
	return systemID, systemID != "" && time.Since(p.customCoreAt) <= customCoreWait
}

// resolveLauncherCore is ResolveLauncher for a launcher value, which may be a
// derived one naming its own core.
func resolveLauncherCore(
	cfg *config.Instance, l *platforms.Launcher, systemID string,
) (cores.RBFInfo, bool) {
	if l.LoadPath != "" {
		return cores.GlobalRBFCache.GetByMglPath(l.LoadPath)
	}
	return cores.GlobalRBFCache.ResolveLauncher(cfg, l.ID, systemID)
}

// setLoadPathSupport lets custom launchers be based on these, which must all
// load their games through launchGame. An arcade .mra names its own core.
func setLoadPathSupport(launchers []platforms.Launcher) {
	for i := range launchers {
		l := &launchers[i]
		if l.Launch == nil || l.SystemID == "" || l.SystemID == systemdefs.SystemArcade {
			continue
		}
		l.LoadPathAvailability = loadPathAvailability
	}
}

func loadPathAvailability(_ *config.Instance, loadPath string) error {
	// An empty cache has not been scanned yet, so nothing is known missing.
	if _, rbfs := cores.GlobalRBFCache.Count(); rbfs == 0 {
		return nil
	}
	if _, ok := cores.GlobalRBFCache.GetByMglPath(loadPath); ok {
		return nil
	}
	return errMissingCore(loadPath)
}

// misterExpectedCorePath names the RBF a core-backed launcher looks for,
// used to explain an unavailable launcher. It follows the resolver: a
// configured load_path comes first, then the launcher's registered paths,
// then the system's core.
func misterExpectedCorePath(cfg *config.Instance, launcherID, systemID string) string {
	key := launcherID
	if key == "" {
		key = systemID
	}
	if cfg != nil {
		if lp := cfg.LookupLauncherDefaults(key, nil).LoadPath; lp != "" {
			return lp
		}
	}
	if paths := cores.GlobalRBFCache.AltCorePaths(launcherID); len(paths) > 0 {
		return paths[0]
	}
	if system, ok := cores.Systems()[systemID]; ok {
		return system.RBF
	}
	return systemID
}

// LauncherRuntime implements platforms.LauncherRuntimeProvider, reporting
// the FPGA core a launcher loads. It never rescans the filesystem — it only
// reads whatever the RBF cache currently holds, which Launchers keeps fresh.
func (*Platform) LauncherRuntime(cfg *config.Instance, l *platforms.Launcher) models.LauncherRuntime {
	// A derived launcher is named for its own core but behaves as its base.
	id := l.ID
	if l.BaseID != "" {
		id = l.BaseID
	}
	systemID := launcherCoreSystem(id, l.SystemID)
	if l.LoadPath == "" && !misterCoreBacked(id, systemID) {
		return models.LauncherRuntime{}
	}
	runtime := models.LauncherRuntime{Backend: models.LauncherBackendMisterCore}
	resolved := *l
	if l.LoadPath == "" {
		resolved.ID = id
	}
	if info, ok := resolveLauncherCore(cfg, &resolved, systemID); ok {
		coreName := info.ShortName
		if setName, found := retroAchievementsSetName(id); found {
			coreName = setName
		} else if id == hybridDVDCore.LauncherID {
			coreName = hybridDVDCore.SetName
		}
		runtime.MisterCore = &models.MisterCoreInfo{
			Name:    coreName,
			File:    info.Filename,
			MGLPath: info.MglName,
		}
		runtime.Runs = &models.LauncherRuns{Name: coreName, File: info.Filename}
	}
	return runtime
}

// launcherCoreSystem returns the key of the core table entry a launcher loads.
// Some launchers of a system load a core of their own, listed under their own
// ID: Z486 and PC110 are both DOS launchers, and neither loads ao486. Others
// load one listed under another name, as the DOS launcher does ao486.
func launcherCoreSystem(launcherID, systemID string) string {
	if core, ok := cores.Systems()[launcherID]; ok && core.RBF != "" {
		return launcherID
	}
	if alias, ok := coreAliases[launcherID]; ok {
		return alias
	}
	return systemID
}

// setCoreAvailability wires an Availability check onto every core-backed
// launcher that doesn't already define one, so Available/AvailabilityReason
// reflect whether the launcher's RBF is actually installed on the SD card.
// Only called over the built-in launcher set, never over user-configured
// custom launchers, whose SystemID may coincide with a core-backed system
// without the launcher itself being core-backed.
func setCoreAvailability(launchers []platforms.Launcher) {
	for i := range launchers {
		l := &launchers[i]
		if l.Availability != nil || !misterCoreBacked(l.ID, l.SystemID) {
			continue
		}
		launcherID, systemID := l.ID, l.SystemID
		l.Availability = func(cfg *config.Instance) error {
			// An empty cache means the RBF scan hasn't populated yet (e.g.
			// at boot, before the deferred rescan completes), not that no
			// cores are installed. Fail open rather than reporting every
			// core-backed launcher unavailable.
			if systems, _ := cores.GlobalRBFCache.Count(); systems == 0 {
				return nil
			}
			// Strict: an alt core launcher whose own RBF is missing falls
			// back to the stock core at launch time, but reporting that as
			// available makes every uninstalled family (LLAPI, DB9, ...) look
			// installed and lets an ordered launchers.preference match a group
			// the device does not have.
			if _, ok := cores.GlobalRBFCache.ResolveLauncherStrict(cfg, launcherID, systemID); ok {
				return nil
			}
			return errMissingCore(misterExpectedCorePath(cfg, launcherID, systemID))
		}
	}
}

func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	// Launchers is invoked from many hot paths (token scans, RPC handlers,
	// indexing). The Refresh fast path stats only the snapshot directories
	// and returns early when nothing has changed, so the syscall cost per
	// call is bounded to ~one readdir plus one stat per top-level _* dir.
	cores.GlobalRBFCache.SetFilesystem(p.filesystem())
	cores.GlobalRBFCache.SetPersistPath(filepath.Join(helpers.DataDir(p), config.CacheDir, cores.RBFCacheFileName))
	cores.GlobalRBFCache.Refresh()

	// The built-in launchers depend only on the core index, so they are
	// built again only when it changes. The parts that read the config are
	// applied on every call, so a reloaded config is always seen.
	return p.launchersFor(cfg, cores.GlobalRBFCache.Generation())
}

// launchersFor returns the launcher list for the core index generation.
func (p *Platform) launchersFor(cfg *config.Instance, generation uint64) []platforms.Launcher {
	caches := p.caches()
	built := caches.builtIn.get(generation, p.buildBuiltInLaunchers)
	// Scanners that remember what they found keep it for one index run, as
	// they did when every call built its own list, so each call gets its own.
	bindScanState(p, built, caches.builtIn.neoGeoBase())
	custom := caches.custom.get(p, cfg.CustomLaunchers())
	return helpers.CombineParsedLaunchers(custom, prioritizeNGPCCore(cfg, built))
}

// bindScanState gives the launchers whose scanners share results within an
// index run new shared state: the arcade systems' classification and the
// NeoGeo folder walk NeoGeoMVS reuses.
func bindScanState(p *Platform, ls []platforms.Launcher, neoGeoBase launcherScanner) {
	bindArcadeSystemScanners(p, ls)
	if neoGeoBase == nil {
		return
	}
	neo, mvs := neoGeoMVSScanners(neoGeoBase)
	for i := range ls {
		switch ls[i].ID {
		case systemdefs.SystemNeoGeo:
			ls[i].Scanner = neo
		case systemdefs.SystemNeoGeoMVS:
			ls[i].Scanner = mvs
		}
	}
}

// buildBuiltInLaunchers builds MiSTer's own launchers from the core index,
// and returns the NeoGeo folder scanner before NeoGeoMVS shares it.
func (p *Platform) buildBuiltInLaunchers() (launchers []platforms.Launcher, neoGeoScan launcherScanner) {
	amiga := platforms.Launcher{
		ID:         systemdefs.SystemAmiga,
		SystemID:   systemdefs.SystemAmiga,
		Folders:    []string{"Amiga"},
		Extensions: []string{".adf"},
		Test: func(_ *config.Instance, path string) bool {
			// The listing files under listings/ are this launcher's scanner
			// input, not media. Matching them made them launch targets that
			// could only ever fail.
			if isAmigaVisionVirtualMGLPath(path) {
				return true
			}

			return isAmigaVisionVirtualPath(path)
		},
		VirtualPathExists: func(_ *config.Instance, path string) bool {
			return isAmigaVisionVirtualMGLPath(path) || amigaVisionVirtualEntryExists(path)
		},
		Launch: launchAmiga(p),
		Scanner: func(
			ctx context.Context,
			cfg *config.Instance,
			_ string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			select {
			case <-ctx.Done():
				return results, ctx.Err()
			default:
			}

			log.Info().Msg("starting amigavision scan")

			results = filterAmigaVisionListingFiles(results)

			s, err := systemdefs.GetSystem(systemdefs.SystemAmiga)
			if err != nil {
				return results, fmt.Errorf("failed to get Amiga system: %w", err)
			}

			sfs := mediascanner.GetSystemPaths(ctx, cfg, p, p.RootDirs(cfg), []systemdefs.System{*s})
			log.Debug().Int("paths", len(sfs)).Msg("amigavision scan paths found")

			preferredPaths, otherPaths := splitAmigaVisionInstallPaths(sfs)
			validPaths := make([]mediascanner.PathResult, 0, len(preferredPaths)+len(otherPaths))
			validPaths = append(validPaths, preferredPaths...)
			validPaths = append(validPaths, otherPaths...)

			for pathIdx := range validPaths {
				sf := &validPaths[pathIdx]
				select {
				case <-ctx.Done():
					return results, ctx.Err()
				default:
				}

				for _, listing := range amigaVisionListings {
					tp, err := mediascanner.FindPath(ctx, filepath.Join(sf.Path, listing.Path))
					if err != nil {
						continue
					}
					results = append(results, scanAmigaVisionListingFile(tp, sf.Path, listing)...)
				}
				results = append(results, amigaVisionMGLScanResults(sf.Path, amigaVisionMGLPaths)...)
			}

			log.Debug().Int("results", len(results)).Msg("amigavision scan completed")

			return results, nil
		},
	}

	neogeo := platforms.Launcher{
		ID:         systemdefs.SystemNeoGeo,
		SystemID:   systemdefs.SystemNeoGeo,
		Folders:    []string{"NEOGEO"},
		Extensions: []string{".neo"},
		Test: func(_ *config.Instance, path string) bool {
			if strings.EqualFold(filepath.Ext(path), ".zip") {
				return true
			}
			if filepath.Ext(path) == "" {
				return true
			}
			return false
		},
		Launch: launch(p, systemdefs.SystemNeoGeo),
		Scanner: func(
			ctx context.Context,
			cfg *config.Instance,
			_ string,
			results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			select {
			case <-ctx.Done():
				return results, ctx.Err()
			default:
			}

			log.Info().Msg("starting neogeo scan")
			inputResultCount := len(results)
			filteredResultCount := 0
			namedResultCount := 0
			addedResultCount := 0
			romsetDefinitionCount := 0
			romsetsFilename := "romsets.xml"
			names := make(map[string]string)

			s, err := systemdefs.GetSystem(systemdefs.SystemNeoGeo)
			if err != nil {
				return results, fmt.Errorf("failed to get NeoGeo system: %w", err)
			}

			sfs := mediascanner.GetSystemPaths(ctx, cfg, p, p.RootDirs(cfg), []systemdefs.System{*s})

			// Collect NEOGEO paths for filtering
			neogeoPaths := make([]string, len(sfs))
			for i := range sfs {
				neogeoPaths[i] = sfs[i].Path
			}
			log.Debug().Int("paths", len(sfs)).Strs("roots", neogeoPaths).Msg("neogeo scan paths found")

			// First pass: load all romsets from all directories
			for pathIdx := range sfs {
				sf := &sfs[pathIdx]
				select {
				case <-ctx.Done():
					return results, ctx.Err()
				default:
				}

				expectedRomsetsPath := filepath.Join(sf.Path, romsetsFilename)
				rsf, findErr := mediascanner.FindPath(ctx, expectedRomsetsPath)
				if findErr != nil {
					log.Debug().Err(findErr).Str("path", expectedRomsetsPath).Msg("neogeo romsets not found")
					continue
				}

				romsets, readErr := readRomsets(rsf)
				if readErr != nil {
					log.Warn().Err(readErr).Str("path", rsf).Msg("unable to read neogeo romsets")
					continue
				}

				romsetDefinitionCount += len(romsets)
				for _, romset := range romsets {
					// Handle comma-separated romset name aliases
					for _, name := range strings.Split(romset.Name, ",") {
						names[strings.ToLower(strings.TrimSpace(name))] = romset.AltName
					}
				}
				log.Debug().Str("path", rsf).Int("romsets", len(romsets)).Int("totalAliases", len(names)).
					Msg("neogeo romsets loaded")
			}

			resultsBeforeFilter := len(results)
			if len(names) == 0 {
				log.Warn().Strs("roots", neogeoPaths).
					Msg("no valid romsets.xml found, applying fallback filter for zip contents")
				results = filterNeoGeoZipToNeoOnly(results)
			} else {
				results = filterNeoGeoGameContents(results, names, neogeoPaths)
				namedResultCount = applyNeoGeoRomsetNames(results, names)
			}
			if removed := resultsBeforeFilter - len(results); removed > 0 {
				filteredResultCount = removed
			}

			// Second pass: read directories recursively and add launchable romset entries.
			if len(names) == 0 {
				log.Debug().Msg("skipping neogeo recursive scan without romsets")
			} else {
				osFs := afero.NewOsFs()
				seenNeoGeoEntries := make(map[string]struct{})
				for pathIdx := range sfs {
					sf := &sfs[pathIdx]
					select {
					case <-ctx.Done():
						return results, ctx.Err()
					default:
					}

					entries, scanErr := collectNeoGeoRomsetEntries(ctx, osFs, sf.Path, names, seenNeoGeoEntries)
					if scanErr != nil {
						if ctx.Err() != nil {
							return results, ctx.Err()
						}
						log.Warn().Err(scanErr).Str("path", sf.Path).Msg("unable to scan neogeo directory")
						continue
					}
					results = append(results, entries...)
					addedResultCount += len(entries)
					log.Debug().Str("path", sf.Path).Int("matches", len(entries)).
						Msg("neogeo romset root scanned")
				}
			}

			log.Debug().Int("roots", len(sfs)).Int("romsets", romsetDefinitionCount).
				Int("aliases", len(names)).Int("input", inputResultCount).Int("filtered", filteredResultCount).
				Int("named", namedResultCount).Int("added", addedResultCount).Int("results", len(results)).
				Msg("neogeo scan completed")

			return results, nil
		},
	}

	neoGeoBase := neogeo.Scanner
	neogeo, neogeoMVS := addNeoGeoMVSLauncher(p, &neogeo)
	coreLaunchers := CreateLaunchers(p)
	setLoadPathSupport(coreLaunchers)
	ls := withCoreReadiness(p, withCoreControls(p, addArcadeSystemLaunchers(p, coreLaunchers)))
	neoGeoLaunchers := []platforms.Launcher{neogeo, neogeoMVS}
	setLoadPathSupport(neoGeoLaunchers)
	ls = append(ls, withCoreReadiness(p, withCoreControls(
		p, append([]platforms.Launcher{amiga}, neoGeoLaunchers...),
	))...)
	ls = append(
		ls,
		createMediaCenterLauncher(p), createVideoLauncher(p), createScummVMLauncher(p),
		createMoonlightLauncher(p), createAudioScannerLauncher(p),
		createScriptsLauncher(p),
	)
	ls = append(ls, createDiscLaunchers(p)...)
	ls = append(ls, jellyfin.Launchers()...)
	ls = append(ls, plex.Launchers()...)
	ls = applyNoArchiveExtensions(ls)
	setCoreAvailability(ls)
	nameLaunchers(ls)
	return ls, neoGeoBase
}

func (*Platform) MinimumUIDisplay(kind models.UIEventKind) time.Duration {
	if kind == models.UIEventKindNotice {
		return preNoticeTime()
	}
	return 0
}

// RendersUIKind reports the events PresentUI can show, which is every kind.
func (*Platform) RendersUIKind(kind models.UIEventKind) bool {
	switch kind {
	case models.UIEventKindNotice, models.UIEventKindLoader,
		models.UIEventKindPicker, models.UIEventKindConfirm:
		return true
	default:
		return false
	}
}

// Glyphs returns which characters the console the widgets draw on can show.
// Its font has no glyphs for Chinese, Japanese or Korean, so events in those
// languages are drawn in English. It is nil when the console cannot be read.
func (p *Platform) Glyphs() i18n.CanDraw {
	p.consoleGlyphsMu.Lock()
	defer p.consoleGlyphsMu.Unlock()
	if p.consoleGlyphs == nil {
		if canDraw, ok := consolefont.DeviceGlyphs("/dev/tty" + frontendConsoleVT); ok {
			p.consoleGlyphs = canDraw
		}
	}
	return p.consoleGlyphs
}

// RendersOverMedia is false: the MiSTer menu widget replaces the running core,
// so an event shown while a game runs ends that game.
func (*Platform) RendersOverMedia() bool { return false }

func (p *Platform) PresentUI(
	ctx context.Context,
	event *models.UIEvent,
) (func() error, error) {
	const orphanTimeoutSeconds = int(time.Hour / time.Second)

	p.platformMu.Lock()
	needsDelay := time.Since(p.lastUIHidden) < 2*time.Second
	p.platformMu.Unlock()
	if needsDelay {
		log.Debug().Msg("waiting for previous UI event to finish")
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	closeEvent := func(argsPath string) func() error {
		return func() error {
			p.platformMu.Lock()
			defer p.platformMu.Unlock()
			p.lastUIHidden = time.Now()
			if p.notice.argsPath == argsPath {
				p.notice = shownNotice{}
			}
			return hideNotice(p.filesystem(), argsPath)
		}
	}

	switch event.Kind {
	case models.UIEventKindNotice, models.UIEventKindLoader:
		text := event.Message
		if text == "" {
			text = event.Title
		}
		argsPath, err := showNotice(p, &widgetmodels.NoticeArgs{
			Text:        text,
			EventID:     event.ID,
			Timeout:     orphanTimeoutSeconds,
			Dismissible: event.Dismissible,
		}, event.Kind == models.UIEventKindLoader)
		if err != nil {
			return nil, err
		}
		if event.Kind == models.UIEventKindLoader {
			p.platformMu.Lock()
			p.notice = shownNotice{eventID: event.ID, argsPath: argsPath}
			p.platformMu.Unlock()
		}
		return closeEvent(argsPath), nil
	case models.UIEventKindPicker, models.UIEventKindConfirm:
		items := make([]widgetmodels.PickerItem, 0, len(event.Choices))
		selected := -1
		if event.Kind == models.UIEventKindConfirm {
			items = append(items, widgetmodels.PickerItem{
				Name: i18n.LoadOrEnglish(i18n.DrawableLanguage(
					config.ReadTUILanguage(helpers.ConfigDir(p)), p.Glyphs())).T("Confirm"),
				Action: models.UIResponseActionConfirm,
			})
			selected = 0
		} else {
			for i, choice := range event.Choices {
				name := choice.Label
				if choice.Current {
					name = "> " + name
				}
				items = append(items, widgetmodels.PickerItem{
					ID:     choice.ID,
					Name:   name,
					Action: models.UIResponseActionSelect,
				})
				if choice.ID == event.SelectedChoiceID {
					selected = i
				}
			}
		}
		argsPath, err := showPicker(p, &widgetmodels.PickerArgs{
			Title:       event.Title,
			Message:     event.Message,
			EventID:     event.ID,
			Items:       items,
			Selected:    selected,
			Timeout:     orphanTimeoutSeconds,
			Dismissible: event.Dismissible,
		})
		if err != nil {
			return nil, err
		}
		return closeEvent(argsPath), nil
	default:
		return nil, platforms.ErrNotSupported
	}
}

// UpdateUI shows new text on the loader on screen, as a download behind it
// reports progress. The widget runs in its own process and picks the text up
// from a file beside its arguments. An event that is not the loader on screen
// is ignored.
func (p *Platform) UpdateUI(_ context.Context, event *models.UIEvent) error {
	text := event.Message
	if text == "" {
		text = event.Title
	}
	p.platformMu.Lock()
	defer p.platformMu.Unlock()
	if text == "" || p.notice.eventID == "" || p.notice.eventID != event.ID {
		return nil
	}
	return writeNoticeProgress(p.filesystem(), p.notice.argsPath, text)
}

func (p *Platform) ConsoleManager() platforms.ConsoleManager {
	return p.consoleManager
}

// ManagedByPackageManager checks if this install is managed by MiSTer
// Downloader or update_all by looking for known database entries in
// the downloader configuration file.
func (*Platform) ManagedByPackageManager() bool {
	path := filepath.Join(
		misterconfig.ScriptsDir,
		".config", "downloader", "downloader.json",
	)

	data, err := os.ReadFile(path) //nolint:gosec // Internal config path
	if err != nil {
		return false
	}

	var cfg struct {
		Dbs map[string]json.RawMessage `json:"dbs"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false
	}

	// MiSTer Downloader database IDs for Zaparoo (mrext/tapto) and
	// the full mrext suite (mrext/all) which includes Zaparoo.
	_, hasTapto := cfg.Dbs["mrext/tapto"]
	_, hasAll := cfg.Dbs["mrext/all"]
	return hasTapto || hasAll
}

func (p *Platform) Scrapers(cfg *config.Instance) map[string]platforms.Scraper {
	rommServer := rommlib.NewPlatformScraper(cfg)
	jellyfinServer := jellyfinlib.NewPlatformScraper()
	plexServer := plexlib.NewPlatformScraper()
	gamelist := gamelistxml.NewPlatformScraper()
	media := localmedia.NewPlatformScraper()
	docs := misterdocs.NewPlatformScraper(misterdocs.SetNameCache(NewArcadeSetNameCache(p)))
	arcade := NewArcadeScraper(p, ArcadeSystemIDs())
	thumbnails := libretrothumbs.NewPlatformScraper()
	screenScraper := screenscraper.NewPlatformScraper()
	hasheousScraper := hasheous.NewPlatformScraper()
	catalog := gamedatabase.NewPlatformScraper(gamedatabase.SetNameCache(NewArcadeSetNameCache(p)))
	mameData := mame.NewPlatformScraper(mame.SetNameCache(NewArcadeSetNameCache(p)))
	arcadeDB := adbscraper.NewPlatformScraper(adbscraper.SetNameCache(NewArcadeSetNameCache(p)))
	launchBox := launchbox.NewPlatformScraper(launchbox.SetNameCache(NewArcadeSetNameCache(p)))
	retroAchievements := retroachievements.NewPlatformScraper(retroachievements.SetNameCache(NewArcadeSetNameCache(p)))
	steamGridDB := steamgriddb.NewPlatformScraper()
	vpsScraper := vps.NewPlatformScraper()
	return map[string]platforms.Scraper{
		gamelist.ID: gamelist, media.ID: media, docs.ID: docs, arcade.ID: arcade, thumbnails.ID: thumbnails,
		screenScraper.ID: screenScraper, hasheousScraper.ID: hasheousScraper,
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
}

// SetArcadeCardLaunch caches the arcade setname when launching via card.
func (p *Platform) SetArcadeCardLaunch(setname string) {
	p.arcadeCardLaunch.mu.Lock()
	defer p.arcadeCardLaunch.mu.Unlock()
	p.arcadeCardLaunch.setname = setname
	p.arcadeCardLaunch.timestamp = time.Now()
	log.Debug().
		Str("setname", setname).
		Msg("cached arcade card launch")
}

// CheckAndClearArcadeCardLaunch checks if the setname was recently launched via card.
// Returns true if there's a match within the last 15 seconds, false otherwise.
// Clears the cache after checking to prevent stale suppressions.
func (p *Platform) CheckAndClearArcadeCardLaunch(setname string) bool {
	p.arcadeCardLaunch.mu.Lock()
	defer p.arcadeCardLaunch.mu.Unlock()

	// Check if cache is empty
	if p.arcadeCardLaunch.setname == "" {
		return false
	}

	// Check if setnames match
	if p.arcadeCardLaunch.setname != setname {
		return false
	}

	// Check if within time window (15 seconds)
	elapsed := time.Since(p.arcadeCardLaunch.timestamp)
	if elapsed > 15*time.Second {
		// Cache is stale, clear it
		p.arcadeCardLaunch.setname = ""
		return false
	}

	// Match found - clear cache and return true
	log.Debug().
		Str("setname", setname).
		Dur("elapsed", elapsed).
		Msg("suppressing duplicate arcade notification")
	p.arcadeCardLaunch.setname = ""
	return true
}

// isTrackedProcess reports whether proc is the currently tracked process.
func (p *Platform) isTrackedProcess(proc *os.Process) bool {
	p.processMu.RLock()
	defer p.processMu.RUnlock()
	return p.trackedProcess == proc
}

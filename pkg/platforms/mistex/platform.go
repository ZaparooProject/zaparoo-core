//go:build linux && !android

package mistex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	adbscraper "github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamedatabase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamelistxml"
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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/arcadedb"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgls"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mistermain"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/ccid"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/externaldrive"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/file"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/libnfc"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/mqtt"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/pn532"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/rs232barcode"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserial"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserialble"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/tty2oled"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/zapdisplay"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
	"gopkg.in/ini.v1"
)

// arcadeCardLaunchCache stores the last arcade game launched via card to prevent duplicate tracker notifications.
type arcadeCardLaunchCache struct {
	timestamp time.Time
	setname   string
	mu        syncutil.RWMutex
}

type Platform struct {
	shared.InputManager // Embedded for keyboard/gamepad support
	platforms.MenuReturn
	tr             *tracker.Tracker
	stopTr         func() error
	activeMedia    func() *models.ActiveMedia
	setActiveMedia func(*models.ActiveMedia)
	trackedProcess *os.Process
	// cmdPath and iniPath override Main's command interface and MiSTer.ini in
	// tests. Empty means the real paths.
	cmdPath          string
	iniPath          string
	arcadeCardLaunch arcadeCardLaunchCache
	processMu        syncutil.RWMutex
}

func (*Platform) ID() string {
	return platformids.Mistex
}

func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	allReaders := []readers.Reader{
		pn532.NewReader(cfg),
		ccid.NewReader(cfg),
		libnfc.NewACR122Reader(cfg),
		libnfc.NewLegacyUARTReader(cfg),
		libnfc.NewLegacyI2CReader(cfg),
		file.NewReader(cfg),
		simpleserial.NewReader(cfg),
		simpleserialble.NewReader(cfg),
		rs232barcode.NewReader(cfg),
		tty2oled.NewReader(cfg, p),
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
	err := os.MkdirAll(misterconfig.TempDir, 0o750)
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}

	err = os.MkdirAll(helpers.DataDir(p), 0o750)
	if err != nil {
		return fmt.Errorf("failed to create data directory: %w", err)
	}

	if err := p.InitDevices(cfg, true); err != nil {
		return fmt.Errorf("failed to initialize input devices: %w", err)
	}

	return nil
}

func (p *Platform) StartPost(
	ctx context.Context,
	cfg *config.Instance,
	_ platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	db *database.Database,
	scheduler *idle.Scheduler,
) error {
	p.activeMedia = activeMedia
	p.setActiveMedia = setActiveMedia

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

	p.tr = tr
	p.stopTr = stopTr

	// attempt arcadedb update
	go func() {
		haveInternet := helpers.WaitForInternet(30)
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
	}()

	// One-time cleanup: resolve legacy MediaHistory rows recorded under a
	// bare arcade set name (from before the tracker could canonicalize
	// externally detected arcade launches) to their real .mra path and
	// identity. Track the task through the idle scheduler so shutdown waits
	// for cancellation before closing the databases.
	if scheduler != nil {
		scheduler.Schedule(
			ctx, "arcade-history-backfill",
			5*time.Second, 300*time.Second,
			func(ctx context.Context) { tracker.RunArcadeHistoryBackfill(ctx, db, tr) },
		)
	} else {
		log.Debug().Msg("no idle scheduler; skipping arcade history backfill")
	}

	return nil
}

func (p *Platform) Stop() error {
	var err error
	if p.stopTr != nil {
		err = p.stopTr()
	}

	p.CloseDevices()

	return err
}

func (p *Platform) SetTrackedProcess(proc *os.Process) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	p.trackedProcess = proc
}

func (*Platform) ScanHook(token *tokens.Token) error {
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

	return nil
}

func (*Platform) RootDirs(cfg *config.Instance) []string {
	return misterconfig.RootDirs(cfg)
}

func (*Platform) Settings() platforms.Settings {
	return platforms.Settings{
		DataDir:    misterconfig.DataDir,
		ConfigDir:  misterconfig.DataDir,
		TempDir:    misterconfig.TempDir,
		LogDir:     misterconfig.TempDir,
		ZipsAsDirs: true,
	}
}

func (p *Platform) BackupDefinitions() []platforms.BackupDefinition {
	return mister.BackupDefinitions(p.Settings())
}

func (p *Platform) BackupRestoreRoot() string {
	return mister.BackupRestoreRoot(p.Settings())
}

// menuCoreName returns the file name Main_MiSTeX knows its menu core by:
// "menu" plus BITSTREAM_EXTENSION from MiSTer.ini.
func (p *Platform) menuCoreName() string {
	const defaultName = "menu.rbf"

	path := p.iniPath
	if path == "" {
		path = filepath.Join(misterconfig.SDRootDir, misterconfig.DefaultIniFilename)
	}

	settings, err := ini.LoadSources(ini.LoadOptions{
		Insensitive:             true,
		SkipUnrecognizableLines: true,
	}, path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn().Err(err).Msg("failed to read MiSTer.ini, assuming default menu core")
		}
		return defaultName
	}

	// Main limits the extension to four characters, including the dot.
	ext := settings.Section("MiSTer").Key("BITSTREAM_EXTENSION").String()
	if len(ext) < 2 || len(ext) > 4 || ext[0] != '.' {
		return defaultName
	}

	return "menu" + ext
}

func (p *Platform) launchMenu() error {
	path := p.cmdPath
	if path == "" {
		path = misterconfig.CmdInterface
	}

	//nolint:gosec // G304: Main's command interface, overridden only in tests
	cmd, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("failed to open command interface: %w", err)
	}
	defer func() {
		if err := cmd.Close(); err != nil {
			log.Warn().Err(err).Msg("failed to close command interface")
		}
	}()

	// A bare name, so Main finds the menu core on its storage device.
	if _, err := fmt.Fprintf(cmd, "load_core %s\n", p.menuCoreName()); err != nil {
		return fmt.Errorf("failed to write to command interface: %w", err)
	}

	return nil
}

// AtMenu reports whether the menu core is running and no core Core launched
// is still loading.
func (p *Platform) AtMenu() bool {
	return p.tr == nil || p.tr.AtMenu()
}

func (p *Platform) StopActiveLauncher(_ platforms.StopIntent) error {
	// Kill tracked process if it exists
	p.processMu.Lock()
	if p.trackedProcess != nil {
		if err := p.trackedProcess.Kill(); err != nil {
			log.Warn().Err(err).Msg("failed to kill tracked process")
		} else {
			log.Debug().Msg("killed tracked process")
		}
		p.trackedProcess = nil
	}
	p.processMu.Unlock()

	if err := p.launchMenu(); err != nil {
		// The core is still running, so callers must not treat it as stopped.
		return fmt.Errorf("%w: %w", platforms.ErrStopFailed, err)
	}
	// A run dispatched before StartPost has no setter yet.
	if p.setActiveMedia != nil {
		p.setActiveMedia(nil)
	}
	return nil
}

func (*Platform) GetActiveLauncher() string {
	core := mistermain.GetActiveCoreName()

	if core == misterconfig.MenuCore {
		return ""
	}

	return core
}

func (p *Platform) ReturnToMenu() error {
	return p.StopActiveLauncher(platforms.StopForMenu)
}

func (p *Platform) ActiveSystem() string {
	return p.tr.ActiveSystem
}

func (p *Platform) ActiveGame() string {
	return p.tr.ActiveGameID
}

func (p *Platform) ActiveGameName() string {
	return p.tr.ActiveGameName
}

func (p *Platform) ActiveGamePath() string {
	return p.tr.ActiveGamePath
}

func (p *Platform) LaunchSystem(cfg *config.Instance, id string) error {
	// Handle menu specially - launch menu core directly
	if strings.EqualFold(id, platforms.SystemMenu) {
		if err := p.launchMenu(); err != nil {
			return fmt.Errorf("failed to launch menu: %w", err)
		}
		return nil
	}

	system, err := cores.LookupCore(id)
	if err != nil {
		return fmt.Errorf("failed to lookup system %s: %w", id, err)
	}

	err = mgls.LaunchCore(cfg, p, system)
	if err != nil {
		return fmt.Errorf("failed to launch core: %w", err)
	}
	return nil
}

func (p *Platform) LaunchMedia(
	cfg *config.Instance, path string, launcher *platforms.Launcher, db *database.Database,
	opts *platforms.LaunchOptions,
) error {
	log.Info().Msgf("launch media: %s", path)

	if launcher == nil {
		foundLauncher, err := helpers.FindLauncher(cfg, p, path)
		if err != nil {
			return fmt.Errorf("launch media: error finding launcher: %w", err)
		}
		launcher = &foundLauncher
	}

	log.Info().Msgf("launch media: using launcher %s for: %s", launcher.ID, path)
	err := platforms.DoLaunch(&platforms.LaunchParams{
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

	return nil
}

func (*Platform) Screenshot() (*platforms.ScreenshotResult, error) {
	return nil, platforms.ErrNotSupported
}

func (p *Platform) ForwardCmd(env *platforms.CmdEnv) (platforms.CmdResult, error) {
	if f, ok := commandsMappings[env.Cmd.Name]; ok {
		return f(p, env)
	}
	return platforms.CmdResult{}, fmt.Errorf("command not supported on mister: %s", env.Cmd)
}

func (*Platform) LookupMapping(_ *tokens.Token) (string, bool) {
	return "", false
}

func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	ls := mister.CreateLaunchers(p)
	ls = append(ls, jellyfin.Launchers()...)
	ls = append(ls, plex.Launchers()...)
	return helpers.CombineLaunchers(cfg, p, ls)
}

func (*Platform) ConsoleManager() platforms.ConsoleManager {
	return platforms.NoOpConsoleManager{}
}

func (*Platform) ManagedByPackageManager() bool {
	return false
}

func (p *Platform) Scrapers(cfg *config.Instance) map[string]platforms.Scraper {
	rommServer := rommlib.NewPlatformScraper(cfg)
	jellyfinServer := jellyfinlib.NewPlatformScraper()
	plexServer := plexlib.NewPlatformScraper()
	gamelist := gamelistxml.NewPlatformScraper()
	media := localmedia.NewPlatformScraper()
	// MiSTeX reuses MiSTer's launchers but not its granular arcade
	// classification, so every descriptor it indexes is an Arcade row.
	arcade := mister.NewArcadeScraper(p, []string{systemdefs.SystemArcade})
	thumbnails := libretrothumbs.NewPlatformScraper()
	screenScraper := screenscraper.NewPlatformScraper()
	hasheousScraper := hasheous.NewPlatformScraper()
	catalog := gamedatabase.NewPlatformScraper(gamedatabase.SetNameCache(mister.NewArcadeSetNameCache(p)))
	mameData := mame.NewPlatformScraper(mame.SetNameCache(mister.NewArcadeSetNameCache(p)))
	arcadeDB := adbscraper.NewPlatformScraper(adbscraper.SetNameCache(mister.NewArcadeSetNameCache(p)))
	launchBox := launchbox.NewPlatformScraper(launchbox.SetNameCache(mister.NewArcadeSetNameCache(p)))
	retroAchievements := retroachievements.NewPlatformScraper(
		retroachievements.SetNameCache(mister.NewArcadeSetNameCache(p)))
	steamGridDB := steamgriddb.NewPlatformScraper()
	vpsScraper := vps.NewPlatformScraper()
	return map[string]platforms.Scraper{
		gamelist.ID: gamelist, media.ID: media, arcade.ID: arcade, thumbnails.ID: thumbnails,
		screenScraper.ID: screenScraper, hasheousScraper.ID: hasheousScraper, catalog.ID: catalog,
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

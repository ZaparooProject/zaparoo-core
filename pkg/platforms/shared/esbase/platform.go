//go:build linux && !android

package esbase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamedatabase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/gamelistxml"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/hasheous"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/jellyfinlib"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/kodilib"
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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esapi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/gamehandoff"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/updatepayload"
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
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

// Platform is a platform built on Batocera's EmulationStation. Build it with
// New; the options decide what differs between operating systems.
type Platform struct {
	clock           clockwork.Clock
	launcherManager platforms.LauncherContextManager
	esConfigCache   *ESSystemConfig
	setActiveMedia  func(*models.ActiveMedia)
	trackedProcess  *os.Process
	stopTracker     func() error
	cfg             *config.Instance
	lastKnownGame   *models.ActiveMedia
	// lastKodiProbe is when the idle tracker last probed Kodi.
	lastKodiProbe time.Time
	launchLog     *gamehandoff.LaunchLog
	watchGame     func(ctx context.Context, path string) (<-chan gamehandoff.Kind, error)
	activeMedia   func() *models.ActiveMedia
	opts          Options
	shared.InputManager
	maxStartupRetries int
	processMu         syncutil.RWMutex
	trackerMu         syncutil.RWMutex
	esConfigMu        syncutil.RWMutex
	launchLogMu       syncutil.Mutex
	kodiActive        bool
}

// New returns a platform for the operating system opts describes.
func New(opts *Options) *Platform {
	return &Platform{opts: *opts}
}

func (p *Platform) ID() string {
	return p.opts.ID
}

func (p *Platform) api() API {
	if p.opts.API == nil {
		return httpAPI{}
	}
	return p.opts.API
}

// killGame is the stop fallback repeated while EmulationStation still
// reports a game.
func (p *Platform) killGame() error {
	if p.opts.KillGame != nil {
		return p.opts.KillGame()
	}
	return p.api().EmuKill() //nolint:wrapcheck // the ES API client error is descriptive
}

// controls builds the controls of an EmulationStation system launcher.
func (p *Platform) controls() map[string]platforms.Control {
	stop := func() error {
		return p.StopActiveLauncher(platforms.StopForMenu)
	}
	if p.opts.Controls != nil {
		return p.opts.Controls(stop)
	}
	return map[string]platforms.Control{
		platforms.ControlStop: {
			Func: func(context.Context, *config.Instance, platforms.ControlParams) error {
				return stop()
			},
		},
	}
}

// controlNames lists the controls a game found running can be sent.
func (p *Platform) controlNames() []string {
	if p.opts.ControlNames != nil {
		return p.opts.ControlNames()
	}
	return []string{platforms.ControlStop}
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
		opticaldrive.NewReader(cfg),
		mqtt.NewReader(cfg),
		externaldrive.NewReader(cfg),
		tty2oled.NewReader(cfg, p),
		// The display is a first-party accessory only on Batocera.
		zapdisplay.NewReaderWithDefaults(cfg, p.ID() == ids.Batocera),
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
	if p.clock == nil {
		p.clock = clockwork.NewRealClock()
	}

	// The virtual gamepad is off by default on EmulationStation systems, as
	// emulators can give it the player 1 slot ahead of the real controllers.
	// input.gamepad_enabled turns it on.
	if err := p.InitDevices(cfg, false); err != nil {
		return fmt.Errorf("failed to initialize input devices: %w", err)
	}

	return nil
}

func (p *Platform) StartPost(
	_ context.Context,
	cfg *config.Instance,
	launcherManager platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	_ *database.Database,
	_ *idle.Scheduler,
) error {
	p.cfg = cfg
	p.launcherManager = launcherManager
	p.activeMedia = activeMedia
	p.setActiveMedia = setActiveMedia

	// Try to check for running game with retries during startup
	maxRetries := p.maxStartupRetries
	if maxRetries == 0 {
		maxRetries = 10 // Default: 10 retries for production
	}
	baseDelay := 100 * time.Millisecond
	var game *models.ActiveMedia
	running := false

	for attempt := 0; attempt <= maxRetries; attempt++ {
		gameResp, isRunning, err := p.api().RunningGame()
		if errors.Is(err, esapi.ErrRouteUnsupported) {
			log.Error().Err(err).Msg("this EmulationStation is too old to report the running game, " +
				"so games cannot be tracked or switched cleanly; update the operating system")
			break
		}
		if err != nil {
			if attempt == maxRetries {
				log.Warn().Err(err).Msg("ES API unavailable after retries, continuing without active media detection")
				// Don't return: the background tracker (started below) keeps
				// polling and detects games once the ES API becomes available.
				break
			}

			delay := time.Duration(1<<attempt) * baseDelay
			if delay > 5*time.Second {
				delay = 5 * time.Second
			}

			log.Debug().Msgf("ES API check failed during startup (attempt %d/%d), retrying in %v: %v",
				attempt+1, maxRetries+1, delay, err)
			p.clock.Sleep(delay)
			continue
		}

		// Success - process the result
		if isRunning {
			systemID, err := p.fromESSystem(gameResp.SystemName)
			if err != nil {
				log.Warn().Err(err).Msgf("failed to convert system %s, setting no active media", gameResp.SystemName)
				break
			}

			systemMeta, err := assets.GetSystemMetadata(systemID)
			if err != nil {
				log.Warn().Err(err).Msgf("failed to get system metadata for %s, setting no active media", systemID)
				break
			}

			game = models.NewActiveMedia(
				systemID,
				systemMeta.Name,
				gameResp.Path,
				gameResp.Name,
				"", // LauncherID unknown when detecting already-running game
			)
			running = true
		}
		break
	}

	if running {
		p.setActiveMedia(game)
		// Initialize lastKnownGame with startup state
		p.trackerMu.Lock()
		p.lastKnownGame = game
		p.trackerMu.Unlock()
	} else {
		p.setActiveMedia(nil)
	}

	// Start background game tracker
	stopTracker, err := p.startGameTracker(setActiveMedia)
	if err != nil {
		log.Warn().Err(err).Msg("failed to start background game tracker")
	} else {
		p.stopTracker = stopTracker
		log.Info().Msg("background game tracker started")
	}

	return nil
}

func (p *Platform) Stop() error {
	// Stop the background tracker if running
	if p.stopTracker != nil {
		if err := p.stopTracker(); err != nil {
			log.Warn().Err(err).Msg("error stopping game tracker")
		}
	}

	p.CloseDevices()

	return nil
}

func (p *Platform) SetTrackedProcess(proc *os.Process) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	p.trackedProcess = proc
}

func (*Platform) ScanHook(_ *tokens.Token) error {
	return nil
}

func (p *Platform) RootDirs(cfg *config.Instance) []string {
	roots := cfg.IndexRoots()

	// Auto-discover ROM paths from EmulationStation config
	esConfig := p.getESConfig()
	if esConfig != nil {
		roots = append(roots, esConfig.GetROMPaths(p.opts.DefaultROMRoot, p.opts.NonGameSystems...)...)
	}

	if p.opts.DefaultROMRoot != "" {
		roots = append(roots, p.opts.DefaultROMRoot)
	}

	// Deduplicate paths, preserving order of first occurrence. A symlink to
	// another root (AmberELEC's /roms) would index every game twice, so the
	// two count as one, spelled without the symlink when it is listed.
	seen := make(map[string]int)
	result := make([]string, 0, len(roots))
	for _, path := range roots {
		normalized := filepath.Clean(path)
		key := normalized
		if resolved, err := filepath.EvalSymlinks(normalized); err == nil {
			key = resolved
		}
		if i, exists := seen[key]; exists {
			if normalized == key {
				result[i] = normalized
			}
			continue
		}
		seen[key] = len(result)
		result = append(result, normalized)
	}

	return result
}

// RefreshLauncherDependencies invalidates external EmulationStation config so
// the following launcher rebuild reparses current system paths and extensions.
func (p *Platform) RefreshLauncherDependencies() error {
	p.esConfigMu.Lock()
	defer p.esConfigMu.Unlock()
	p.esConfigCache = nil
	return nil
}

// getESConfig returns cached ES system config, parsing it on first access.
func (p *Platform) getESConfig() *ESSystemConfig {
	p.esConfigMu.RLock()
	cached := p.esConfigCache
	p.esConfigMu.RUnlock()

	if cached != nil {
		return cached
	}

	p.esConfigMu.Lock()
	defer p.esConfigMu.Unlock()

	// Double-check after acquiring write lock
	if p.esConfigCache != nil {
		return p.esConfigCache
	}

	esCfg := &ESSystemConfig{Systems: make(map[string]ESSystem)}
	for _, dir := range p.opts.ESConfigDirs {
		dirCfg, err := ParseESSystemsConfig(dir)
		if err != nil {
			log.Warn().Err(err).Str("dir", dir).Msg("failed to parse ES systems config")
			continue
		}
		for name, sys := range dirCfg.Systems {
			esCfg.Systems[name] = sys
		}
	}

	p.esConfigCache = esCfg
	return esCfg
}

func (p *Platform) UpdatePayload() []updatepayload.File {
	if p.opts.UpdatePayload == nil {
		return nil
	}
	return p.opts.UpdatePayload()
}

func (p *Platform) Settings() platforms.Settings {
	return platforms.Settings{
		DataDir:               p.opts.DataDir,
		ConfigDir:             p.opts.ConfigDir,
		TempDir:               filepath.Join(os.TempDir(), config.AppName),
		LogDir:                p.opts.LogDir,
		ZipsAsDirs:            false,
		DisableZapScriptInTUI: true,
	}
}

// dropPyGameModules leaves out the .py files that sit beside a .pygame file:
// the .pygame file is the game, and the .py files beside it are its modules.
// Indexed, they turned up as games of their own, and launch.random:DOS fell
// back to one of them. A .py file with no .pygame beside it is a game.
func dropPyGameModules(results []platforms.ScanResult) []platforms.ScanResult {
	gameDirs := map[string]bool{}
	for i := range results {
		if strings.EqualFold(filepath.Ext(results[i].Path), ".pygame") {
			gameDirs[filepath.Dir(results[i].Path)] = true
		}
	}
	if len(gameDirs) == 0 {
		return results
	}
	kept := results[:0]
	for i := range results {
		if strings.EqualFold(filepath.Ext(results[i].Path), ".py") && gameDirs[filepath.Dir(results[i].Path)] {
			continue
		}
		kept = append(kept, results[i])
	}
	return kept
}

// esGameRunning reports whether EmulationStation is running a game. It is
// unknown, and an error, when ES's API cannot be reached.
func (p *Platform) esGameRunning(context.Context, *config.Instance, *models.ActiveMedia) (bool, error) {
	_, running, err := p.api().RunningGame()
	if err != nil {
		return false, fmt.Errorf("ask EmulationStation for its running game: %w", err)
	}
	return running, nil
}

// stopHasTarget reports whether a stop has anything to act on. A game the
// tracker has seen running counts even with no media published for it: Core
// declines to publish a game that ES started after a stop that landed too
// early, and the stop that follows is for that game.
func stopHasTarget(activeMedia *models.ActiveMedia, kodiActive, hasTrackedProcess, trackedGame bool) bool {
	return activeMedia != nil || kodiActive || hasTrackedProcess || trackedGame
}

func (p *Platform) StopActiveLauncher(reason platforms.StopIntent) error {
	log.Info().Msg("stopping active launcher")

	// Any stop that is not a launch replacing its predecessor cancels the
	// launcher context, even with nothing running: a launch still settling
	// after its own preemption has nothing for this stop to act on, and must
	// learn it was stopped instead of starting the next game unattended.
	if reason != platforms.StopForPreemption && p.launcherManager != nil {
		p.launcherManager.NewContext()
	}

	// Check if Kodi is the active launcher (either launched via Zaparoo or detected externally)
	activeMedia := p.activeMedia()
	p.trackerMu.RLock()
	kodiActive := p.kodiActive
	trackedGame := p.lastKnownGame != nil
	p.trackerMu.RUnlock()

	// Media playing on a remote server's client has nothing running here, so
	// signalling EmulationStation, or stopping a Kodi that happens to be
	// running, would only disturb it.
	if activeMedia != nil && isRemoteServerLauncher(activeMedia.LauncherID) {
		p.setActiveMedia(nil)
		return nil
	}

	if activeMedia != nil && (isKodiLauncher(activeMedia.LauncherID) || kodiActive) {
		// Use Kodi-specific stopping mechanism with reason-based behavior
		return p.stopKodi(p.cfg, reason)
	}

	// Nothing active to stop — avoid sending an exit signal to ES, which
	// interferes with its UI state when nothing is running.
	p.processMu.RLock()
	hasTrackedProcess := p.trackedProcess != nil
	p.processMu.RUnlock()

	if !stopHasTarget(activeMedia, kodiActive, hasTrackedProcess, trackedGame) {
		log.Debug().Msg("no active launcher to stop, skipping exit signal")
		return nil
	}

	if p.opts.ExitGame != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := p.opts.ExitGame(ctx); err != nil {
			log.Debug().Err(err).Msg("exit signal failed, will verify and fall back to killing the game")
		} else {
			log.Debug().Msg("exit signal sent successfully")
		}
		cancel()

		// Wait for exit signal to propagate
		time.Sleep(500 * time.Millisecond)
	}

	// Verify with ES API and fall back to killing the game if still running
	tries := 0
	maxTries := 10

	killed := false
	for tries < maxTries {
		if tries > 0 && p.opts.KillRetryDelay > 0 {
			time.Sleep(p.opts.KillRetryDelay)
		}
		_, running, err := p.api().RunningGame()
		if errors.Is(err, esapi.ErrRouteUnsupported) {
			// This ES cannot say whether a game is running, so asking again
			// tells nothing. Kill once and treat the stop as done.
			if killErr := p.killGame(); killErr != nil && !errors.Is(killErr, context.DeadlineExceeded) {
				log.Warn().Err(killErr).Msg("failed to kill the running game")
			}
			killed = true
			break
		}
		if err != nil {
			// ES API is unavailable - assume kill succeeded
			log.Warn().Err(err).Msg("ES API unavailable, assuming kill succeeded")
			killed = true
			break
		} else if !running {
			killed = true
			break
		}

		// Game still running, try ES API kill as fallback
		log.Debug().Msgf("game still running, trying to kill it: try #%d", tries+1)
		err = p.killGame()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			log.Debug().Err(err).Msg("failed to kill the running game")
		}

		tries++
	}

	if killed {
		log.Info().Msg("stopped active launcher")

		// Also kill tracked process if it exists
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

		// Clear tracking state
		p.trackerMu.Lock()
		p.kodiActive = false
		p.lastKnownGame = nil
		p.trackerMu.Unlock()

		p.setActiveMedia(nil)
		return nil
	}
	return errors.New("stop active launcher: failed to stop launcher")
}

func (p *Platform) ReturnToMenu() error {
	// Stop the active launcher (Kodi, game, or emulator) to return to EmulationStation menu
	return p.StopActiveLauncher(platforms.StopForMenu)
}

func (p *Platform) LaunchSystem(_ *config.Instance, systemID string) error {
	if strings.EqualFold(systemID, platforms.SystemMenu) {
		return p.ReturnToMenu()
	}

	return errors.New("launching systems is not supported")
}

// shouldKeepRunningInstance checks if we should preserve the currently running application
// when launching new media. Returns true if both current and new launchers use the same
// running instance identifier (e.g., both use "kodi"), meaning they communicate with the
// same persistent application.
func (p *Platform) shouldKeepRunningInstance(cfg *config.Instance, newLauncher *platforms.Launcher) bool {
	// If new launcher doesn't use a running instance, always kill current app
	if newLauncher.UsesRunningInstance == "" {
		return false
	}

	// Get currently active media
	activeMedia := p.activeMedia()
	if activeMedia == nil {
		return false
	}

	// Find the current launcher to check if it shares the same running instance
	launchers := p.Launchers(cfg)
	for i := range launchers {
		if launchers[i].ID == activeMedia.LauncherID {
			// Keep running if both launchers use the same instance identifier
			if launchers[i].UsesRunningInstance == newLauncher.UsesRunningInstance {
				log.Info().Msgf("keeping running %s instance for launcher transition: %s -> %s",
					newLauncher.UsesRunningInstance, launchers[i].ID, newLauncher.ID)
				return true
			}
			// Found the launcher but it uses a different instance, don't keep running
			break
		}
	}

	return false
}

// isRemoteServerLauncher reports a launcher that plays on a media server's
// own client device rather than on this machine.
func isRemoteServerLauncher(launcherID string) bool {
	return slices.Contains([]string{
		shared.LauncherJellyfinMovie, shared.LauncherJellyfinTVEpisode, shared.LauncherJellyfinTVShow,
		shared.LauncherJellyfinSong, shared.LauncherJellyfinAlbum, shared.LauncherJellyfinArtist,
		shared.LauncherPlexMovie, shared.LauncherPlexTVEpisode, shared.LauncherPlexTVShow,
		shared.LauncherPlexSong, shared.LauncherPlexAlbum, shared.LauncherPlexArtist,
	}, launcherID)
}

// isKodiLauncher reports a launcher that plays through a running Kodi.
func isKodiLauncher(launcherID string) bool {
	return slices.Contains([]string{
		shared.LauncherKodiLocalVideo, shared.LauncherKodiMovie, shared.LauncherKodiTVEpisode,
		shared.LauncherKodiTVShow, shared.LauncherKodiLocalAudio, shared.LauncherKodiSong,
		shared.LauncherKodiAlbum, shared.LauncherKodiArtist,
	}, launcherID)
}

// stopKodi stops Kodi based on the stop intent:
// - StopForMenu: Stop playback only, keep Kodi running (return to Kodi main menu)
// - StopForPreemption: Quit Kodi entirely (launching a game or different app)
func (p *Platform) stopKodi(cfg *config.Instance, reason platforms.StopIntent) error {
	client := kodi.NewClient(cfg)

	// If stopping to return to menu (e.g., stop command or launch.system:menu),
	// just stop playback but keep Kodi running ("Kodi mode" stays active)
	if reason == platforms.StopForMenu {
		log.Info().Msg("stopping Kodi playback (Kodi mode stays active)")
		if err := client.Stop(context.Background()); err != nil {
			return fmt.Errorf("failed to stop Kodi playback: %w", err)
		}
		// Don't clear activeMedia - Kodi is still running and we're still in "Kodi mode"
		log.Info().Msg("Kodi playback stopped, returned to Kodi main menu")
		return nil
	}

	// StopForPreemption: Launching a game or different app, quit Kodi entirely
	log.Info().Msg("quitting Kodi (exiting Kodi mode)")

	// Try graceful quit via JSON-RPC with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Quit(ctx); err == nil {
		log.Debug().Msg("Kodi quit command sent successfully, verifying process termination")

		// Verify the process has actually terminated by polling
		const pollInterval = 250 * time.Millisecond
		const maxAttempts = 20 // 20 * 250ms = 5 seconds
		processTerminated := false

		for attempt := range maxAttempts {
			p.processMu.RLock()
			trackedProc := p.trackedProcess
			p.processMu.RUnlock()

			if !helpers.IsProcessRunning(trackedProc) {
				processTerminated = true
				log.Debug().Msgf("Kodi process terminated after %d polling attempts", attempt+1)
				break
			}

			log.Debug().Msgf("Kodi process still running, polling attempt %d/%d", attempt+1, maxAttempts)
			time.Sleep(pollInterval)
		}

		if !processTerminated {
			return errors.New("kodi process did not terminate within 5 seconds after quit command")
		}

		log.Info().Msg("Kodi stopped gracefully via JSON-RPC")

		// Clear tracking state since Kodi is fully quitting
		p.trackerMu.Lock()
		p.kodiActive = false
		p.lastKnownGame = nil
		p.trackerMu.Unlock()

		p.setActiveMedia(nil)

		// Also clear the tracked process since Kodi exited gracefully
		p.processMu.Lock()
		p.trackedProcess = nil
		p.processMu.Unlock()

		return nil
	}

	log.Debug().Msg("JSON-RPC quit failed, attempting process kill")

	// Fallback: kill the tracked process
	p.processMu.Lock()
	defer p.processMu.Unlock()

	if p.trackedProcess != nil {
		if err := p.trackedProcess.Kill(); err != nil {
			log.Warn().Err(err).Msg("failed to kill Kodi process")
			return fmt.Errorf("failed to stop Kodi: %w", err)
		}
		log.Info().Msg("Kodi process killed")
		p.trackedProcess = nil
	}

	// Clear tracking state since Kodi is fully quitting
	p.trackerMu.Lock()
	p.kodiActive = false
	p.lastKnownGame = nil
	p.trackerMu.Unlock()

	p.setActiveMedia(nil)
	return nil
}

// esSettleDelay is how long EmulationStation needs to settle around a launch.
const esSettleDelay = 2 * time.Second

// settle waits d on the platform clock, returning early with the context's
// error when the launch is stopped meanwhile.
func (p *Platform) settle(ctx context.Context, d time.Duration) error {
	clock := p.clock
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("settle interrupted: %w", ctx.Err())
	case <-clock.After(d):
		return nil
	}
}

// unpublishedGameWait bounds how long to wait for EmulationStation to report
// a game whose launch a stop overtook, and unpublishedGamePoll is how often it
// asks. EmulationStation takes a few seconds to start an emulator.
const (
	unpublishedGameWait = 10 * time.Second
	unpublishedGamePoll = 500 * time.Millisecond
)

func (p *Platform) hasActiveMedia() bool {
	return p.activeMedia != nil && p.activeMedia() != nil
}

// stopUnpublishedGame stops the game a launch started after a stop overtook
// it. The game may not be running yet, so it waits for EmulationStation to
// report one, up to unpublishedGameWait.
func (p *Platform) stopUnpublishedGame() {
	clock := p.clock
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	deadline := clock.Now().Add(unpublishedGameWait)
	for {
		_, running, err := p.api().RunningGame()
		if errors.Is(err, esapi.ErrRouteUnsupported) {
			// This ES cannot report the game starting. Give it the whole
			// window to start, then kill whatever it started.
			clock.Sleep(deadline.Sub(clock.Now()))
			if killErr := p.killGame(); killErr != nil {
				log.Warn().Err(killErr).Msg("failed to stop a game that a stop overtook")
			}
			return
		}
		if err == nil && running {
			log.Info().Msg("a stop came while the game was starting, stopping it")
			if killErr := p.killGame(); killErr != nil {
				log.Warn().Err(killErr).Msg("failed to stop a game that a stop overtook")
			}
			return
		}
		if !clock.Now().Before(deadline) {
			return
		}
		clock.Sleep(unpublishedGamePoll)
	}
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

	// A stop that arrives while this launch is settling cancels this context.
	// The preemption stop issued below does not.
	launchCtx := context.Background()
	if p.launcherManager != nil {
		launchCtx = p.launcherManager.GetContext()
	}

	// exit current media if one is running
	_, running, err := p.api().RunningGame()
	if err != nil {
		// ES API is unavailable - log warning and assume nothing is running
		log.Warn().Err(err).Msg("ES API unavailable, assuming no game is running")
		running = false
	}

	if running {
		// Check if we should preserve the running app (e.g., both launchers use same Kodi instance)
		if !p.shouldKeepRunningInstance(cfg, launcher) {
			log.Info().Msg("exiting current media")
			cancelStop := opts.RecordStop(models.MediaStopReasonReplaced)
			err = p.StopActiveLauncher(platforms.StopForPreemption)
			if err != nil {
				cancelStop()
				return fmt.Errorf("failed to stop active launcher: %w", err)
			}
			// Delay to allow EmulationStation to settle
			// (Kodi stop already includes process verification polling)
			if settleErr := p.settle(launchCtx, esSettleDelay); settleErr != nil {
				return fmt.Errorf("launch media: stopped while replacing running media: %w", settleErr)
			}
		} else {
			// We're keeping the running instance (e.g., switching between Kodi movies)
			// Clear the old activeMedia first to trigger media.stopped, then DoLaunch will set the new one
			log.Info().Msg("keeping running instance, clearing old active media before switching")
			opts.RecordStop(models.MediaStopReasonReplaced)
			p.setActiveMedia(nil)
		}
	}

	if ctxErr := launchCtx.Err(); ctxErr != nil {
		return fmt.Errorf("launch media: stopped before launch: %w", ctxErr)
	}

	log.Info().Msgf("launch media: using launcher %s for: %s", launcher.ID, path)
	err = platforms.DoLaunch(&platforms.LaunchParams{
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

	// A stop that came while the game was starting overtook this launch. Core
	// then published no media for the game, so that stop found nothing to
	// stop and the game would keep running unnoticed.
	launchedHere := !isKodiLauncher(launcher.ID) && !isRemoteServerLauncher(launcher.ID)
	if launchCtx.Err() != nil && launchedHere && !p.hasActiveMedia() {
		p.stopUnpublishedGame()
	}

	// Delay for launches ES runs itself (ES API needs settling time)
	if launchedHere {
		if settleErr := p.settle(launchCtx, esSettleDelay); settleErr != nil {
			log.Debug().Err(settleErr).Msg("stopped while EmulationStation settled after launch")
		}
	}

	// Update Kodi tracking state for background tracker
	p.trackerMu.Lock()
	p.kodiActive = isKodiLauncher(launcher.ID)
	p.trackerMu.Unlock()

	return nil
}

func (*Platform) Screenshot() (*platforms.ScreenshotResult, error) {
	return nil, platforms.ErrNotSupported
}

func (p *Platform) ForwardCmd(env *platforms.CmdEnv) (platforms.CmdResult, error) {
	return platforms.CmdResult{}, fmt.Errorf("command not supported on %s: %s", p.opts.ID, env.Cmd)
}

func (*Platform) LookupMapping(_ *tokens.Token) (string, bool) {
	return "", false
}

// esAPILaunch launches path through EmulationStation's API, which returns no
// process handle.
func (p *Platform) esAPILaunch(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
	esPath := p.esPath(path)
	ctx := context.Background()
	if p.launcherManager != nil {
		ctx = p.launcherManager.GetContext()
	}
	p.awaitESGame(ctx, esPath)
	// A stop while waiting for ES to list the game cancels the launch; a
	// lookup or reload failure still launches.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("stopped before launch: %w", err)
	}
	if err := p.api().Launch(esPath); err != nil {
		return nil, fmt.Errorf("failed to launch via API: %w", err)
	}
	if p.opts.AfterLaunch != nil {
		p.opts.AfterLaunch(p.esSystemName(esPath), esPath)
	}
	return nil, nil //nolint:nilnil // API launches don't return a process handle
}

// esReloadWait bounds how long a launch waits for EmulationStation to list a
// game after asking it to reload its game lists, and esReloadPoll is how
// often it asks. A reload walks every system's ROM folder.
const (
	esReloadWait = 60 * time.Second
	esReloadPoll = 250 * time.Millisecond
)

// awaitESGame makes sure EmulationStation lists the game at esPath before it
// is launched. ES ignores a launch for a file it has not loaded, such as one
// Core has just downloaded or one copied in since ES started, so such a game
// has ES reload its game lists first. Any doubt, such as an ES without the
// routes to ask, leaves the launch to go ahead as before.
func (p *Platform) awaitESGame(ctx context.Context, esPath string) {
	system := p.esSystemName(esPath)
	if system == "" {
		return
	}
	api := p.api()
	known, err := api.GameKnown(system, esPath)
	if err != nil {
		log.Debug().Err(err).Str("path", esPath).Msg("could not ask EmulationStation whether it lists the game")
		return
	}
	if known {
		return
	}
	log.Info().Str("path", esPath).Msg("EmulationStation does not list the game yet, reloading its game lists")
	if reloadErr := api.ReloadGames(); reloadErr != nil {
		log.Warn().Err(reloadErr).Msg("failed to have EmulationStation reload its game lists")
		return
	}
	clock := p.clock
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	deadline := clock.Now().Add(esReloadWait)
	for clock.Now().Before(deadline) {
		if p.settle(ctx, esReloadPoll) != nil {
			return
		}
		known, err = api.GameKnown(system, esPath)
		if err == nil && known {
			return
		}
	}
	log.Warn().Str("path", esPath).Msg("EmulationStation still does not list the game after reloading")
}

// esSystemName returns the EmulationStation system whose ROM folder holds
// esPath, the deepest one when systems nest. Without a system list naming
// it, such as Batocera's, which Core does not read, the folder under the
// default ROM root names the system, as ES names its systems by folder. It
// returns "" for a path outside them all.
func (p *Platform) esSystemName(esPath string) string {
	best, bestPath := "", ""
	var systems map[string]ESSystem
	if esCfg := p.getESConfig(); esCfg != nil {
		systems = esCfg.Systems
	}
	for key, sys := range systems {
		sysPath := expandPath(sys.Path, p.opts.DefaultROMRoot)
		if sysPath == "" || !strings.HasPrefix(esPath, sysPath+string(filepath.Separator)) {
			continue
		}
		name := sys.Name
		if name == "" {
			name = key
		}
		if len(sysPath) > len(bestPath) || (len(sysPath) == len(bestPath) && name < best) {
			best, bestPath = name, sysPath
		}
	}
	if best != "" || p.opts.DefaultROMRoot == "" {
		return best
	}
	rel, err := filepath.Rel(p.opts.DefaultROMRoot, esPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	folder, _, nested := strings.Cut(rel, string(filepath.Separator))
	if !nested {
		return ""
	}
	return folder
}

// esPath spells path the way EmulationStation knows the game. Its launch API
// compares paths as text, so a game indexed through a symlinked root, such
// as AmberELEC's /roms for /storage/roms, must use the system's own path.
func (p *Platform) esPath(path string) string {
	esCfg := p.getESConfig()
	if esCfg == nil {
		return path
	}
	systemPaths := make([]string, 0, len(esCfg.Systems))
	for _, sys := range esCfg.Systems {
		sysPath := expandPath(sys.Path, p.opts.DefaultROMRoot)
		if sysPath == "" {
			continue
		}
		if strings.HasPrefix(path, sysPath+string(filepath.Separator)) {
			return path
		}
		systemPaths = append(systemPaths, sysPath)
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	// Systems can nest, such as one at the ROM root and one in a folder
	// under it. The deepest system holding the game is the one ES launches
	// it from, and the comparison must not depend on map order.
	best, bestReal := "", ""
	for _, sysPath := range systemPaths {
		realSys, evalErr := filepath.EvalSymlinks(sysPath)
		if evalErr != nil {
			continue
		}
		rel, relErr := filepath.Rel(realSys, realPath)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(realSys) > len(bestReal) || (len(realSys) == len(bestReal) && sysPath < best) {
			best, bestReal = sysPath, realSys
		}
	}
	if best == "" {
		return path
	}
	rel, err := filepath.Rel(bestReal, realPath)
	if err != nil {
		return path
	}
	return filepath.Join(best, rel)
}

// hasESSystem reports whether ES has a system for an ES-DE folder, under
// its own name or one of this platform's aliases for it.
func (p *Platform) hasESSystem(esSystems map[string]ESSystem, folder string) bool {
	if _, ok := esSystems[folder]; ok {
		return true
	}
	for _, alias := range p.aliasesOf(folder) {
		if _, ok := esSystems[alias]; ok {
			return true
		}
	}
	return false
}

func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	launchers := make([]platforms.Launcher, 0, 21+len(esde.SystemMap))
	if p.opts.HasKodi == nil || p.opts.HasKodi() {
		launchers = append(launchers,
			kodi.NewKodiLocalLauncher(),
			kodi.NewKodiMovieLauncher(),
			kodi.NewKodiTVLauncher(),
			kodi.NewKodiMusicLauncher(),
			kodi.NewKodiSongLauncher(),
			kodi.NewKodiAlbumLauncher(),
			kodi.NewKodiArtistLauncher(),
			kodi.NewKodiTVShowLauncher(),
		)
	}
	// Remote media servers play on their own clients, so they do not depend
	// on Kodi being installed here.
	launchers = append(launchers, jellyfin.Launchers()...)
	launchers = append(launchers, plex.Launchers()...)

	var esSystems map[string]ESSystem
	if p.opts.OnlyESSystems {
		esSystems = p.getESConfig().Systems
	}

	for folder, info := range esde.SystemMap {
		if _, missing := p.opts.ExcludedSystems[folder]; missing {
			continue
		}
		if len(esSystems) > 0 && !p.hasESSystem(esSystems, folder) {
			continue
		}
		launchers = append(launchers, platforms.Launcher{
			ID:           info.GetLauncherID(),
			SystemID:     info.SystemID,
			Extensions:   info.Extensions,
			Folders:      append([]string{folder}, p.aliasesOf(folder)...),
			FixedFolders: true,
			ScanExcludes: esde.ScanExcludes(info.SystemID),
			Controls:     p.controls(),
			// SkipFilesystemScan defaults to false - built-in scanner will find all ROM files
			// Scanner function adds metadata from gamelist.xml
			Launch:       p.noteLaunches(p.esAPILaunch),
			WaitForReady: p.waitForGame,
			GameRunning:  p.esGameRunning,
			Scanner: func(
				ctx context.Context,
				cfg *config.Instance,
				systemID string,
				results []platforms.ScanResult,
			) ([]platforms.ScanResult, error) {
				// Filter out metadata files as a defensive guard
				metadataDirs := []string{"images", "videos", "manuals", "marquees", "thumbnails", "wheels", "fanart"}
				filteredResults := make([]platforms.ScanResult, 0, len(results))
				for _, result := range results {
					// Skip gamelist.xml files
					if strings.HasSuffix(strings.ToLower(result.Path), "gamelist.xml") {
						continue
					}

					// Skip files in metadata directories
					pathLower := strings.ToLower(result.Path)
					inMetadataDir := false
					for _, metaDir := range metadataDirs {
						// Check if path contains /metadatadir/ (with separator on both sides)
						if strings.Contains(pathLower, string(filepath.Separator)+metaDir+string(filepath.Separator)) {
							inMetadataDir = true
							break
						}
					}
					if inMetadataDir {
						continue
					}

					filteredResults = append(filteredResults, result)
				}
				results = dropPyGameModules(filteredResults)

				batSysNames := p.toESSystems(systemID)

				// Create map of existing results for quick lookup
				resultMap := make(map[string]*platforms.ScanResult)
				for i := range results {
					resultMap[results[i].Path] = &results[i]
				}

				// Process each ES system name for this Zaparoo system
				for _, batSysName := range batSysNames {
					// Check for cancellation
					select {
					case <-ctx.Done():
						return results, ctx.Err()
					default:
					}

					// Try each root directory
					for _, rootDir := range p.RootDirs(cfg) {
						systemDir := filepath.Join(rootDir, batSysName)
						gameListPath := filepath.Join(systemDir, "gamelist.xml")

						// Read gamelist.xml for metadata
						gameList, err := esapi.ReadGameListXML(gameListPath)
						if err != nil {
							log.Debug().Err(err).Msgf("no gamelist.xml for %s", batSysName)
							continue // No gamelist.xml is fine - use filesystem names
						}

						// Update names from gamelist.xml metadata
						for i := range gameList.Games {
							game := &gameList.Games[i]
							// Clean the game path (remove leading ./)
							gamePath := filepath.Clean(game.Path)
							fullPath := filepath.Join(systemDir, gamePath)

							// If this game was found by filesystem scanner, update its name
							if result, exists := resultMap[fullPath]; exists {
								result.Name = game.Name
							}
						}
					}
				}

				return results, nil
			},
		})
	}

	launchers = append(launchers, platforms.Launcher{
		ID:            "Generic",
		Extensions:    []string{".sh"},
		AllowListOnly: true,
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			err := command.StartAndReap(exec.CommandContext(context.Background(), path))
			if err != nil {
				return nil, fmt.Errorf("failed to start command: %w", err)
			}
			return nil, nil //nolint:nilnil // Command launches don't return a process handle
		},
	})

	customLaunchers := helpers.ParseCustomLaunchers(p, cfg.CustomLaunchers())
	esCfg := p.getESConfig()
	for i := range customLaunchers {
		cl := &customLaunchers[i]

		// Fill in missing extensions from ES overlay config. When a custom
		// launcher's folder matches an ES system name, use that system's
		// extensions so the user doesn't have to duplicate them.
		if len(cl.Extensions) == 0 && esCfg != nil {
			for _, folder := range cl.Folders {
				// Try exact folder name first, then fall back to basename
				// to handle absolute paths like "/userdata/roms/movies".
				esSys, ok := esCfg.Systems[folder]
				if !ok {
					esSys, ok = esCfg.Systems[filepath.Base(folder)]
				}
				if ok {
					if exts := esSys.ParseExtensions(); len(exts) > 0 {
						cl.Extensions = exts
						log.Debug().Str("launcherID", cl.ID).Str("esSystem", folder).
							Strs("extensions", exts).
							Msg("enriched custom launcher extensions from ES overlay")
						break
					}
				}
			}
		}

		// When no execute command was defined, use the ES API to launch.
		// This integrates with EmulationStation's game tracking and exit
		// handling. Lifecycle must be FireAndForget since ES API returns no
		// process handle — the background tracker manages active media state.
		if cl.Launch == nil {
			cl.Lifecycle = platforms.LifecycleFireAndForget
			cl.Launch = p.esAPILaunch
			// It can launch now, so it is no longer a scan-only entry that
			// has to defer to another launcher for its system.
			cl.ScanOnly = false
			log.Debug().Str("launcherID", cl.ID).Msg("custom launcher using ES API launch")
		}
	}

	return helpers.CombineParsedLaunchers(customLaunchers, launchers)
}

// RendersUIKind reports the events PresentUI can show: only notices and
// loaders, which are shown as EmulationStation notifications.
func (*Platform) RendersUIKind(kind models.UIEventKind) bool {
	return kind == models.UIEventKindNotice || kind == models.UIEventKindLoader
}

func (p *Platform) PresentUI(
	_ context.Context,
	event *models.UIEvent,
) (func() error, error) {
	if event.Kind != models.UIEventKindNotice && event.Kind != models.UIEventKindLoader {
		return nil, platforms.ErrNotSupported
	}
	text := event.Message
	if text == "" {
		text = event.Title
	}
	if err := p.api().Notify(text); err != nil {
		return nil, fmt.Errorf("failed to present UI event: %w", err)
	}
	return func() error { return nil }, nil
}

func (*Platform) ConsoleManager() platforms.ConsoleManager {
	return platforms.NoOpConsoleManager{}
}

func (p *Platform) ManagedByPackageManager() bool {
	return p.opts.ManagedByPackageManager != nil && p.opts.ManagedByPackageManager()
}

func (*Platform) Scrapers(cfg *config.Instance) map[string]platforms.Scraper {
	rommServer := rommlib.NewPlatformScraper(cfg)
	kodiServer := kodilib.NewPlatformScraper()
	jellyfinServer := jellyfinlib.NewPlatformScraper()
	plexServer := plexlib.NewPlatformScraper()
	gamelist := gamelistxml.NewPlatformScraper()
	media := localmedia.NewPlatformScraper()
	thumbnails := libretrothumbs.NewPlatformScraper()
	screenScraper := screenscraper.NewPlatformScraper()
	hasheousScraper := hasheous.NewPlatformScraper()
	catalog := gamedatabase.NewPlatformScraper(nil)
	mameData := mame.NewPlatformScraper(nil)
	arcadeDB := arcadedb.NewPlatformScraper(nil)
	launchBox := launchbox.NewPlatformScraper(nil)
	retroAchievements := retroachievements.NewPlatformScraper(nil)
	steamGridDB := steamgriddb.NewPlatformScraper()
	vpsScraper := vps.NewPlatformScraper()
	return map[string]platforms.Scraper{
		gamelist.ID: gamelist, media.ID: media, thumbnails.ID: thumbnails,
		screenScraper.ID: screenScraper, hasheousScraper.ID: hasheousScraper, catalog.ID: catalog,
		mameData.ID:          mameData,
		arcadeDB.ID:          arcadeDB,
		launchBox.ID:         launchBox,
		retroAchievements.ID: retroAchievements,
		steamGridDB.ID:       steamGridDB,
		vpsScraper.ID:        vpsScraper,
		rommServer.ID:        rommServer,
		kodiServer.ID:        kodiServer,
		jellyfinServer.ID:    jellyfinServer,
		plexServer.ID:        plexServer,
	}
}

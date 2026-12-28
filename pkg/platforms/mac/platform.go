//go:build darwin

package mac

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam/steamtracker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/ccid"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/externaldrive"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/file"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/mqtt"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/pn532"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/rs232barcode"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserial"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/simpleserialble"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/tty2oled"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/zapdisplay"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/adrg/xdg"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

type browserCommandFactory func(context.Context, string, ...string) *exec.Cmd

type Platform struct {
	launcherManager platforms.LauncherContextManager
	steamTracker    *steamtracker.DarwinPlatformIntegration
	shared.InputManager
	processTracker
}

func openBrowserURL(path string, newCommand browserCommandFactory) error {
	//nolint:gosec // G204: launcher only matches http and https URLs
	cmd := newCommand(context.Background(), "open", path)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start macOS browser command: %w", err)
	}
	return nil
}

func newWebBrowserLauncher(openURL func(string) error) platforms.Launcher {
	return platforms.Launcher{
		ID:        "WebBrowser",
		Schemes:   []string{"http", "https"},
		Lifecycle: platforms.LifecycleFireAndForget,
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			if err := openURL(path); err != nil {
				return nil, fmt.Errorf("failed to open URL in browser: %w", err)
			}
			return nil, nil //nolint:nilnil // Browser launches don't return a process handle
		},
	}
}

func (*Platform) ID() string {
	return platformids.Mac
}

func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	allReaders := []readers.Reader{
		pn532.NewReader(cfg),
		ccid.NewReader(cfg),
		file.NewReader(cfg),
		simpleserial.NewReader(cfg),
		simpleserialble.NewReader(cfg),
		rs232barcode.NewReader(cfg),
		tty2oled.NewReader(cfg, p),
		mqtt.NewReader(cfg),
		externaldrive.NewReader(cfg),
		zapdisplay.NewReader(cfg),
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
	// macOS has no virtual gamepad, so only the keyboard is set up. Key
	// presses need the Accessibility permission, which is checked per press.
	if err := p.InitDevices(cfg, false); err != nil {
		return fmt.Errorf("failed to initialize input devices: %w", err)
	}
	return nil
}

func (p *Platform) StartPost(
	_ context.Context,
	_ *config.Instance,
	launcherManager platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	_ *database.Database,
	_ *idle.Scheduler,
) error {
	p.launcherManager = launcherManager
	p.activeMedia = activeMedia
	p.setActiveMedia = setActiveMedia

	// Start Steam game tracker
	p.steamTracker = steamtracker.NewDarwinPlatformIntegration(
		p.SetTrackedProcess,
		activeMedia,
		setActiveMedia,
	)
	p.steamTracker.SetStopGame(func() {
		if err := p.StopActiveLauncher(platforms.StopForMenu); err != nil {
			log.Warn().Err(err).Msg("failed to stop a Steam game a stop was meant for")
		}
	})
	if err := p.steamTracker.Start(); err != nil {
		log.Warn().Err(err).Msg("failed to start Steam game tracker")
	}

	return nil
}

func (p *Platform) Stop() error {
	p.CloseDevices()
	if p.launcherManager != nil {
		p.launcherManager.NewContext()
	}
	if p.steamTracker != nil {
		p.steamTracker.Stop()
	}
	return nil
}

func (*Platform) ScanHook(_ *tokens.Token) error {
	return nil
}

func (*Platform) RootDirs(cfg *config.Instance) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Debug().Err(err).Msg("no home directory for the default ROMs folder")
		home = ""
	}
	return rootDirs(cfg.IndexRoots(), home)
}

func (*Platform) Settings() platforms.Settings {
	return platforms.Settings{
		DataDir:    filepath.Join(xdg.DataHome, config.AppName),
		ConfigDir:  filepath.Join(xdg.ConfigHome, config.AppName),
		TempDir:    filepath.Join(os.TempDir(), config.AppName),
		LogDir:     filepath.Join(xdg.DataHome, config.AppName, config.LogsDir),
		ZipsAsDirs: false,
	}
}

func (p *Platform) StopActiveLauncher(_ platforms.StopIntent) error {
	if p.launcherManager != nil {
		p.launcherManager.NewContext()
	}
	return p.stop()
}

func (p *Platform) ReturnToMenu() error {
	// Emulators and frontends return to their own menu when the game stops.
	return p.StopActiveLauncher(platforms.StopForMenu)
}

func (*Platform) LaunchSystem(_ *config.Instance, _ string) error {
	return errors.New("launching systems is not supported")
}

func (p *Platform) LaunchMedia(
	cfg *config.Instance, path string, launcher *platforms.Launcher,
	db *database.Database, opts *platforms.LaunchOptions,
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

	p.setLastLauncher(launcher, cfg)
	return nil
}

func (*Platform) Screenshot() (*platforms.ScreenshotResult, error) {
	return nil, platforms.ErrNotSupported
}

func (*Platform) ForwardCmd(_ *platforms.CmdEnv) (platforms.CmdResult, error) {
	return platforms.CmdResult{}, platforms.ErrNotSupported
}

func (*Platform) LookupMapping(_ *tokens.Token) (string, bool) {
	return "", false
}

func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	launchers := []platforms.Launcher{
		kodi.NewKodiLocalLauncher(),
		kodi.NewKodiMovieLauncher(),
		kodi.NewKodiTVLauncher(),
		kodi.NewKodiMusicLauncher(),
		kodi.NewKodiSongLauncher(),
		kodi.NewKodiAlbumLauncher(),
		kodi.NewKodiArtistLauncher(),
		kodi.NewKodiTVShowLauncher(),
		jellyfin.NewJellyfinMovieLauncher(),
		jellyfin.NewJellyfinTVEpisodeLauncher(),
		jellyfin.NewJellyfinTVShowLauncher(),
		jellyfin.NewJellyfinSongLauncher(),
		jellyfin.NewJellyfinAlbumLauncher(),
		jellyfin.NewJellyfinArtistLauncher(),
		plex.NewPlexMovieLauncher(),
		plex.NewPlexTVLauncher(),
		plex.NewPlexTVShowLauncher(),
		plex.NewPlexSongLauncher(),
		plex.NewPlexAlbumLauncher(),
		plex.NewPlexArtistLauncher(),
		newSteamLauncher(),
		newWebBrowserLauncher(func(path string) error {
			return openBrowserURL(path, exec.CommandContext)
		}),
		{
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
		},
	}

	// A custom launcher keeps an ID an app launcher would also use, so
	// installing an emulator never removes a launcher the user wrote.
	custom := helpers.ParseCustomLaunchers(p, cfg.CustomLaunchers())
	home, err := os.UserHomeDir()
	if err != nil {
		log.Warn().Err(err).Msg("no home directory, skipping app launchers")
	} else {
		launchers = append(launchers, installedLaunchers(&catalogEnv{
			fs: afero.NewOsFs(),
			configured: func(id string) string {
				return cfg.LookupLauncherDefaults(id, nil).InstallDir
			},
			taken:   customIDTaken(custom),
			home:    home,
			dataDir: helpers.DataDir(p),
			roots:   p.RootDirs(cfg),
		})...)
	}

	return helpers.CombineParsedLaunchers(custom, launchers)
}

func (*Platform) ConsoleManager() platforms.ConsoleManager {
	return platforms.NoOpConsoleManager{}
}

func (*Platform) ManagedByPackageManager() bool {
	return config.IsPackageManaged()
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

// newSteamLauncher builds the Steam launcher with external lifecycle
// tracking. Steam owns the game process, so active media comes from the
// tracker seeing the game start rather than from opening the steam:// URL.
func newSteamLauncher() platforms.Launcher {
	launcher := steam.NewSteamLauncher(steam.DefaultDarwinOptions())
	launcher.Lifecycle = platforms.LifecycleExternal
	return launcher
}

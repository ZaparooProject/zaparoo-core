//go:build linux && !android

/*
Zaparoo Core
Copyright (C) 2024, 2025 Callan Barrett

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package linux

import (
	"context"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/launchers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase/procscanner"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxemu"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam/steamtracker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/rs/zerolog/log"
)

// Platform implements the generic Linux platform.
// This is the reference implementation for Linux-family platforms with
// full launcher support including Kodi, Steam, Lutris, and Heroic.
type Platform struct {
	*linuxbase.Base
	procScanner              *procscanner.Scanner
	steamTracker             *steamtracker.PlatformIntegration
	emulationOptionsOverride *linuxemu.Options
}

// NewPlatform creates a new Linux platform instance.
func NewPlatform() *Platform {
	return &Platform{
		Base: linuxbase.NewBase(platformids.Linux),
	}
}

// SupportedReaders returns the list of enabled readers for Linux.
func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	return linuxbase.SupportedReaders(cfg, p)
}

// Settings returns XDG-based settings for Linux.
func (*Platform) Settings() platforms.Settings {
	return linuxbase.Settings()
}

// StartPost initializes the platform after service startup.
// Starts the Steam tracker if Steam is installed.
func (p *Platform) StartPost(
	ctx context.Context,
	cfg *config.Instance,
	launcherManager platforms.LauncherContextManager,
	activeMedia func() *models.ActiveMedia,
	setActiveMedia func(*models.ActiveMedia),
	db *database.Database,
	scheduler *idle.Scheduler,
) error {
	// Initialize base platform
	//nolint:wrapcheck // Pass-through to base implementation
	if err := p.Base.StartPost(ctx, cfg, launcherManager, activeMedia, setActiveMedia, db, scheduler); err != nil {
		return err
	}

	steamClient := steam.NewClient(steam.DefaultLinuxOptions())
	if !steamClient.IsSteamInstalled(cfg) {
		log.Debug().Msg("Steam not installed, skipping process scanner")
		return nil
	}

	p.procScanner = procscanner.New()
	if err := p.procScanner.Start(); err != nil {
		log.Warn().Err(err).Msg("process scanner failed to start")
		return nil
	}
	p.steamTracker = steamtracker.NewPlatformIntegration(
		p.procScanner, p.Base, activeMedia, setActiveMedia, steamClient.FindSteamDir(cfg),
	)
	p.steamTracker.Start()

	return nil
}

// Stop stops the platform and cleans up resources.
func (p *Platform) Stop() error {
	if p.steamTracker != nil {
		p.steamTracker.Stop()
	}
	if p.procScanner != nil {
		p.procScanner.Stop()
	}
	//nolint:wrapcheck // Pass-through to base implementation
	return p.Base.Stop()
}

// ReturnToMenu stops the active media on desktop Linux.
// Desktop Linux has no menu concept, so this just stops any running game/media.
func (p *Platform) ReturnToMenu() error {
	//nolint:wrapcheck // Pass-through to base implementation
	return p.StopActiveLauncher(platforms.StopForMenu)
}

// LaunchMedia launches media using the appropriate launcher.
func (p *Platform) LaunchMedia(
	cfg *config.Instance,
	path string,
	launcher *platforms.Launcher,
	db *database.Database,
	opts *platforms.LaunchOptions,
) error {
	//nolint:wrapcheck // Pass-through to base implementation
	return p.Base.LaunchMedia(cfg, path, launcher, db, opts, p)
}

// Launchers returns the available launchers for Linux.
// Linux supports Kodi, Steam, native/Flatpak game stores, web URLs,
// generic scripts, and discovered emulator integrations.
func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	steamLauncher := steam.NewSteamLauncher(steam.DefaultLinuxOptions())
	steamLauncher.Lifecycle = platforms.LifecycleExternal
	ls := make([]platforms.Launcher, 0, 64)
	ls = append(ls, []platforms.Launcher{
		// Kodi launchers (8 types)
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

		// Steam - support native, Flatpak, and Snap
		steamLauncher,

		// Lutris - check both native and Flatpak
		launchers.NewLutrisLauncher(launchers.LutrisOptions{
			CheckFlatpak: true,
		}),

		// Heroic - check both native and Flatpak
		launchers.NewHeroicLauncher(launchers.HeroicOptions{
			CheckFlatpak: true,
		}),

		// Additional Linux game managers and remote streaming
		launchers.NewBottlesLauncher(),
		launchers.NewFaugusLauncher(),
		launchers.NewMoonlightLauncher(),

		// Web browser for URLs
		launchers.NewWebBrowserLauncher(),

		// Generic scripts
		launchers.NewGenericLauncher(),
	}...)

	custom := helpers.ParseCustomLaunchers(p, cfg.CustomLaunchers())
	existing := append(append(make([]platforms.Launcher, 0, len(custom)+len(ls)), custom...), ls...)
	emuOpts := p.emulationOptions()
	ls = append(ls, linuxemu.Launchers(cfg, emuOpts, existing)...)
	linuxemu.AttachPlainESDEScanners(cfg, emuOpts, ls)
	return helpers.CombineParsedLaunchers(custom, ls)
}

func (p *Platform) emulationOptions() linuxemu.Options {
	if p.emulationOptionsOverride != nil {
		return *p.emulationOptionsOverride
	}
	options := linuxemu.DesktopEmulationOptions(nil, linuxRetroArchOptions())
	options.CardsDir = filepath.Join(helpers.DataDir(p), config.ArcadeCardsDir)
	return options
}

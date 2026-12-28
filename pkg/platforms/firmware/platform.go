//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

// Package firmware implements the Zaparoo Firmware appliance platform.
package firmware

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxbase"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/linuxemu"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
)

const retroArchNetworkAddr = "127.0.0.1:55355"

// Platform implements Zaparoo Firmware support.
type Platform struct {
	*linuxbase.Base
	emulationOptionsOverride *linuxemu.Options
}

// NewPlatform creates a Zaparoo Firmware platform.
func NewPlatform() *Platform {
	return &Platform{Base: linuxbase.NewBase(platformids.Firmware)}
}

var (
	_ platforms.KioskHost          = (*Platform)(nil)
	_ platforms.ExclusiveAudioHost = (*Platform)(nil)
)

// KioskUnsealed implements platforms.KioskHost. The appliance boots straight
// into the frontend from a read-only image, with no shell, desktop or host
// menu behind it, so a locked device has nothing else to reach.
func (*Platform) KioskUnsealed() []string {
	return []string{}
}

// SetKioskLocked implements platforms.KioskHost. The appliance has no lock
// of its own to keep in step.
func (*Platform) SetKioskLocked(bool) error {
	return nil
}

// Settings returns appliance-specific persistent paths.
func (*Platform) Settings() platforms.Settings {
	return platforms.Settings{
		ConfigDir: userdataPath("config", config.AppName),
		DataDir:   userdataPath("data", config.AppName),
		LogDir:    logDir(),
		TempDir:   filepath.Join(os.TempDir(), config.AppName),
	}
}

// RootDirs returns configured roots or the appliance media root.
func (*Platform) RootDirs(cfg *config.Instance) []string {
	if roots := cfg.IndexRoots(); len(roots) > 0 {
		return roots
	}
	return []string{userdataPath(config.MediaDir)}
}

// SupportedReaders returns the standard Linux reader set.
func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	return linuxbase.SupportedReaders(cfg, p)
}

// ExclusiveAudio implements platforms.ExclusiveAudioHost. HDMI audio has no
// mixer, so whoever opens it first keeps everyone else out. The runtime pack's
// RetroArch waits for a scan sound that is still playing.
func (*Platform) ExclusiveAudio() bool { return true }

// ReturnToMenu stops the running game. The frontend is always running behind
// it and takes the screen back once nothing is active.
func (p *Platform) ReturnToMenu() error {
	return p.StopActiveLauncher(platforms.StopForMenu) //nolint:wrapcheck // Pass-through to base implementation.
}

// LaunchSystem returns to the frontend for the menu system.
func (p *Platform) LaunchSystem(_ *config.Instance, systemID string) error {
	if strings.EqualFold(systemID, platforms.SystemMenu) {
		return p.ReturnToMenu()
	}
	return errors.New("launching systems is not supported")
}

// LaunchMedia launches media through the shared Linux implementation.
func (p *Platform) LaunchMedia(
	cfg *config.Instance,
	path string,
	launcher *platforms.Launcher,
	db *database.Database,
	opts *platforms.LaunchOptions,
) error {
	return p.Base.LaunchMedia(cfg, path, launcher, db, opts, p) //nolint:wrapcheck // Base error already has context.
}

// Launchers returns custom launchers followed by curated appliance launchers.
func (p *Platform) Launchers(cfg *config.Instance) []platforms.Launcher {
	builtIn := retroarch.NewLaunchers(
		applianceRetroArchOptions(),
		retroarch.CoreLaunches(retroarch.ProfileApplianceARM),
	)
	builtIn = append(builtIn, jellyfin.Launchers()...)
	builtIn = append(builtIn, plex.Launchers()...)
	custom := helpers.ParseCustomLaunchers(p, cfg.CustomLaunchers())
	existing := append(append(make([]platforms.Launcher, 0, len(custom)+len(builtIn)), custom...), builtIn...)
	builtIn = append(builtIn, linuxemu.Launchers(cfg, p.emulationOptions(), existing)...)
	linuxemu.AttachPlainESDEScanners(cfg, p.emulationOptions(), builtIn)
	return helpers.CombineParsedLaunchers(custom, builtIn)
}

func (p *Platform) emulationOptions() linuxemu.Options {
	if p.emulationOptionsOverride != nil {
		return *p.emulationOptionsOverride
	}
	options := linuxemu.NewOptions("", applianceRetroArchOptions())
	options.IncludeRetroArch = false
	return options
}

func applianceRetroArchOptions() retroarch.Options {
	pack := userdataPath("runtime", "retroarch")
	return retroarch.Options{
		Exec:       []string{filepath.Join(pack, "retroarch")},
		VTWrap:     []string{"openvt", "-c", "2", "-s", "-w", "--"},
		CoresDir:   filepath.Join(pack, "cores"),
		ConfigPath: filepath.Join(pack, "retroarch.cfg"),
		LibDir:     filepath.Join(pack, "lib"),
		Home:       userdataPath("home"),
		InfoDirs:   []string{filepath.Join(pack, "info"), userdataPath("home", ".config", "retroarch", "cores")},
		// RetroArch runs as the service user, which cannot create files in the
		// root-owned /userdata top level; log next to the service's own logs.
		ExtraArgs:      []string{"-v", "--log-file", filepath.Join(logDir(), "retroarch.log")},
		NetworkCmdAddr: retroArchNetworkAddr,
	}
}

func logDir() string {
	return filepath.Join(userdataPath("data", config.AppName), config.LogsDir)
}

func userdataPath(elements ...string) string {
	parts := make([]string, 0, len(elements)+2)
	parts = append(parts, string(filepath.Separator), "userdata")
	parts = append(parts, elements...)
	return filepath.Join(parts...)
}

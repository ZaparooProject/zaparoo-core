//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package linuxemu

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/esde"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

type standaloneDef struct {
	args standalone.ArgsFunc
	// cards builds the launcher's arcade card hook. Nil, or a nil result,
	// means no card support.
	cards func(options *Options, installation standaloneInstallation, systemID string) func(
		*config.Instance, string,
	) (platforms.ArcadeCardTarget, bool, error)
	id string
	// name is the emulator's name, when the launcher ID is not it.
	name             string
	systemID         string
	flatpakID        string
	flatpakCommand   string
	folder           string
	extraFolders     []string
	executables      []string
	appImagePrefixes []string
	scan             bool
	// mameConfig reads the rompath from the user's mame.ini.
	mameConfig bool
}

//nolint:gochecknoglobals // Static launcher data.
var nativeStandaloneDefs = []standaloneDef{
	{
		id: "XeniaCanary", name: "Xenia Canary", systemID: systemdefs.SystemXbox360,
		executables:      []string{"xenia_canary", "xenia-canary", "XeniaCanary"},
		appImagePrefixes: []string{"xenia_canary", "xenia-canary", "XeniaCanary"},
		folder:           "xbox360", scan: true, args: standalone.Batch(),
	},
	{
		id: "Ryubing", systemID: systemdefs.SystemSwitch, flatpakID: "io.github.ryubing.Ryujinx",
		executables:      []string{"Ryujinx", "ryujinx", "Ryubing"},
		appImagePrefixes: []string{"ryujinx", "Ryubing"},
		folder:           "switch", scan: true, args: standalone.Batch("--fullscreen"),
	},
	{
		id: "ShadPS4", systemID: systemdefs.SystemPS4, flatpakID: "net.shadps4.shadPS4",
		flatpakCommand: "shadps4",
		executables:    []string{"shadps4"}, appImagePrefixes: []string{"shadps4"},
		folder: "ps4", scan: true, args: standalone.ShadPS4Args,
	},
	{
		id: "PCSX2", systemID: systemdefs.SystemPS2, flatpakID: "net.pcsx2.PCSX2",
		executables: []string{"pcsx2-qt", "pcsx2"}, appImagePrefixes: []string{"pcsx2-Qt", "PCSX2", "ARMSX2"},
		folder: "ps2", scan: true, args: standalone.Batch("-fullscreen", "-batch"),
	},
	{
		id: "Cemu", systemID: systemdefs.SystemWiiU, flatpakID: "info.cemu.Cemu",
		executables: []string{"cemu", "Cemu"}, appImagePrefixes: []string{"Cemu"},
		folder: "wiiu", scan: true, args: standalone.CemuArgs,
	},
	{
		id: "Azahar", systemID: systemdefs.System3DS, flatpakID: "org.azahar_emu.Azahar",
		executables: []string{"azahar"}, appImagePrefixes: []string{"Azahar"},
		folder: "3ds", scan: true, args: standalone.Batch("-f"),
	},
	{
		id: "Vita3K", systemID: systemdefs.SystemVita, executables: []string{"Vita3K"},
		appImagePrefixes: []string{"Vita3K"}, folder: "psvita", scan: true, args: standalone.Vita3KArgs,
	},
	{
		id: "RPCS3", systemID: systemdefs.SystemPS3, flatpakID: "net.rpcs3.RPCS3",
		executables: []string{"rpcs3"}, appImagePrefixes: []string{"rpcs3", "RPCS3"},
		folder: "ps3", scan: true, args: standalone.RPCS3Args,
	},
	{
		id: "DuckStation", systemID: systemdefs.SystemPSX, flatpakID: "org.duckstation.DuckStation",
		executables: []string{"duckstation-qt", "duckstation"}, appImagePrefixes: []string{"DuckStation"},
		folder: "psx", scan: true, args: standalone.Batch("-batch", "-fullscreen"),
	},
	{
		id: "PPSSPP", systemID: systemdefs.SystemPSP, flatpakID: "org.ppsspp.PPSSPP",
		executables:      []string{"PPSSPPSDL", "PPSSPPQt", "ppsspp-qt", "ppsspp"},
		appImagePrefixes: []string{"PPSSPP"},
		folder:           "psp", scan: true, args: standalone.Batch("--fullscreen"),
	},
	{
		id: "DolphinGameCube", name: "Dolphin", systemID: systemdefs.SystemGameCube,
		flatpakID:   "org.DolphinEmu.dolphin-emu",
		executables: []string{"dolphin-emu", "dolphin-emu-qt"},
		folder:      "gamecube", scan: true, args: standalone.Batch("-b", "-f", "-e"),
	},
	{
		id: "DolphinWii", name: "Dolphin", systemID: systemdefs.SystemWii,
		flatpakID:   "org.DolphinEmu.dolphin-emu",
		executables: []string{"dolphin-emu", "dolphin-emu-qt"},
		folder:      "wii", scan: true, args: standalone.Batch("-b", "-f", "-e"),
	},
	{
		id: "DolphinTriforce", name: "Dolphin", systemID: systemdefs.SystemTriforce,
		flatpakID:   standalone.DolphinFlatpakID,
		executables: []string{"dolphin-emu", "dolphin-emu-qt"},
		folder:      "triforce", scan: true, args: standalone.Batch("-b", "-f", "-e"),
		cards: dolphinTriforceCards,
	},
	{
		id: "MelonDS", systemID: systemdefs.SystemNDS, flatpakID: "net.kuribo64.melonDS",
		executables: []string{"melonDS"}, appImagePrefixes: []string{"melonDS"},
		folder: "nds", scan: true, args: standalone.Batch("--fullscreen"),
	},
	{
		id: "ScummVMStandalone", name: "ScummVM", systemID: systemdefs.SystemScummVM,
		flatpakID:   "org.scummvm.ScummVM",
		executables: []string{"scummvm"}, folder: "scummvm", args: standalone.ScummVMArgs,
	},
	{
		id: "Supermodel", systemID: systemdefs.SystemModel3, flatpakID: "com.supermodel3.Supermodel",
		executables: []string{"supermodel", "Supermodel"}, appImagePrefixes: []string{"Supermodel"},
		folder: "model3", scan: true, args: standalone.Batch("-fullscreen"),
	},
	{
		id: "Xemu", systemID: systemdefs.SystemXbox, flatpakID: "app.xemu.xemu",
		executables: []string{"xemu"}, appImagePrefixes: []string{"xemu", "Xemu"},
		folder: "xbox", scan: true, args: standalone.Batch("-full-screen", "-dvd_path"),
	},
	{
		id: "GroovyMAME", systemID: systemdefs.SystemArcade,
		executables: []string{"groovymame"}, folder: "arcade", extraFolders: []string{"mame"},
		scan: true, mameConfig: true, args: standalone.MAMEArgs, cards: mameCards,
	},
	{
		id: "MAME", systemID: systemdefs.SystemArcade, flatpakID: "org.mamedev.MAME",
		executables: []string{"mame", "mame64"}, folder: "arcade", extraFolders: []string{"mame"},
		scan: true, mameConfig: true, args: standalone.MAMEArgs, cards: mameCards,
	},
	{
		id: "FlycastDreamcast", name: "Flycast", systemID: systemdefs.SystemDreamcast,
		flatpakID:   "org.flycast.Flycast",
		executables: []string{"flycast"}, appImagePrefixes: []string{"flycast"},
		folder: "dreamcast", scan: true, args: standalone.Batch("-config", "window:fullscreen=yes"),
	},
	{
		id: "FlycastNaomi", name: "Flycast", systemID: systemdefs.SystemNAOMI,
		flatpakID:   "org.flycast.Flycast",
		executables: []string{"flycast"}, appImagePrefixes: []string{"flycast"},
		folder: "naomi", scan: true, args: standalone.Batch("-config", "window:fullscreen=yes"),
		cards: flycastCards,
	},
	{
		id: "FlycastAtomiswave", name: "Flycast", systemID: systemdefs.SystemAtomiswave,
		flatpakID:   "org.flycast.Flycast",
		executables: []string{"flycast"}, appImagePrefixes: []string{"flycast"},
		folder: "atomiswave", scan: true, args: standalone.Batch("-config", "window:fullscreen=yes"),
	},
	{
		id: "RMG", systemID: systemdefs.SystemNintendo64, flatpakID: "com.github.Rosalie241.RMG",
		executables: []string{"RMG"}, appImagePrefixes: []string{"RMG"},
		folder: "n64", scan: true, args: standalone.Batch("--fullscreen", "--quit-after-emulation"),
	},
	{
		id: "mGBAGBA", name: "mGBA", systemID: systemdefs.SystemGBA,
		flatpakID:   "io.mgba.mGBA",
		executables: []string{"mgba-qt", "mgba"}, folder: "gba", scan: true, args: standalone.Batch("-f"),
	},
	{
		id: "mGBAGB", name: "mGBA", systemID: systemdefs.SystemGameboy,
		flatpakID:   "io.mgba.mGBA",
		executables: []string{"mgba-qt", "mgba"}, folder: "gb", scan: true, args: standalone.Batch("-f"),
	},
	{
		id: "mGBAGBC", name: "mGBA", systemID: systemdefs.SystemGameboyColor,
		flatpakID:   "io.mgba.mGBA",
		executables: []string{"mgba-qt", "mgba"}, folder: "gbc", scan: true, args: standalone.Batch("-f"),
	},
	{
		id: "Ruffle", systemID: systemdefs.SystemPC, flatpakID: "rs.ruffle.Ruffle",
		executables: []string{"ruffle", "ruffle_desktop"}, appImagePrefixes: []string{"ruffle"},
		folder: "flash", scan: true, args: standalone.Batch("--fullscreen"),
	},
	{
		id: "PrimeHackGameCube", name: "PrimeHack", systemID: systemdefs.SystemGameCube,
		flatpakID:   "io.github.shiiion.primehack",
		executables: []string{"primehack"}, folder: "gamecube", args: standalone.Batch("-b", "-f", "-e"),
	},
	{
		id: "PrimeHackWii", name: "PrimeHack", systemID: systemdefs.SystemWii,
		flatpakID:   "io.github.shiiion.primehack",
		executables: []string{"primehack"}, folder: "wii", args: standalone.Batch("-b", "-f", "-e"),
	},
}

// emulatorName is the name of the emulator itself, without the system a
// launcher ID may carry.
func (d *standaloneDef) emulatorName() string {
	return cmp.Or(d.name, d.id)
}

// StandaloneName names the emulator a Flatpak ID belongs to, or returns
// nothing for one the table does not have.
func StandaloneName(flatpakID string) string {
	for i := range nativeStandaloneDefs {
		if nativeStandaloneDefs[i].flatpakID == flatpakID {
			return nativeStandaloneDefs[i].emulatorName()
		}
	}
	return ""
}

func flatpakRunArgs(flatpakID, mediaPath string, emulatorArgs []string) ([]string, error) {
	return flatpakRunArgsWithCommand(flatpakID, "", mediaPath, emulatorArgs)
}

// flatpakRunArgsWithCommand runs flatpakID with the media folder exposed
// read-only and each writable folder exposed read-write.
func flatpakRunArgsWithCommand(
	flatpakID, command, mediaPath string, emulatorArgs []string, writable ...string,
) ([]string, error) {
	mediaDir := filepath.Dir(mediaPath)
	if !flatpakExposable(mediaDir) {
		return nil, errors.New("media path cannot be exposed safely to Flatpak")
	}
	args := make([]string, 0, 5+len(writable)+len(emulatorArgs))
	args = append(args, "run", "--filesystem="+mediaDir+":ro")
	for _, dir := range writable {
		if !flatpakExposable(dir) {
			return nil, errors.New("folder cannot be exposed safely to Flatpak")
		}
		args = append(args, "--filesystem="+dir)
	}
	args = append(args, "--die-with-parent")
	if command != "" {
		args = append(args, "--command="+command)
	}
	args = append(args, flatpakID)
	return append(args, emulatorArgs...), nil
}

func flatpakExposable(dir string) bool {
	return filepath.IsAbs(dir) && dir != string(filepath.Separator) && !strings.Contains(dir, ":")
}

const maxStandaloneAppImages = 1024

type standaloneInstallation struct {
	executable string
	flatpakID  string
}

func nativeStandaloneLaunchers(options *Options) []platforms.Launcher {
	appImages := discoverStandaloneAppImages(options.HomeDir)
	result := make([]platforms.Launcher, 0, len(nativeStandaloneDefs))
	for i := range nativeStandaloneDefs {
		installation, err := resolveStandaloneInstallation(options, &nativeStandaloneDefs[i], appImages)
		if err != nil {
			continue
		}
		result = append(result, newNativeStandaloneLauncher(options, &nativeStandaloneDefs[i], installation))
	}
	return result
}

func discoverStandaloneAppImages(homeDir string) []string {
	if homeDir == "" {
		return nil
	}
	//nolint:gosec // Fixed per-user EmuDeck AppImage directory.
	directory, err := os.Open(filepath.Join(homeDir, "Applications"))
	if err != nil {
		return nil
	}
	defer directory.Close() //nolint:errcheck // Read-only directory handle.
	result := make([]string, 0, 32)
	for {
		entries, readErr := directory.ReadDir(128)
		for _, entry := range entries {
			if len(result) >= maxStandaloneAppImages {
				return result
			}
			if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() ||
				!strings.EqualFold(filepath.Ext(entry.Name()), ".AppImage") {
				continue
			}
			path := filepath.Join(homeDir, "Applications", entry.Name())
			info, statErr := entry.Info()
			if statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
				result = append(result, path)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil
		}
	}
	sort.Strings(result)
	return result
}

func resolveStandaloneInstallation(
	options *Options,
	def *standaloneDef,
	appImages []string,
) (standaloneInstallation, error) {
	for _, name := range def.executables {
		if path, err := options.LookPath(name); err == nil {
			return standaloneInstallation{executable: path}, nil
		}
		if options.HomeDir != "" {
			path := filepath.Join(options.HomeDir, ".local", "bin", name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
				return standaloneInstallation{executable: path}, nil
			}
		}
	}
	for _, prefix := range def.appImagePrefixes {
		for _, path := range appImages {
			if strings.HasPrefix(strings.ToLower(filepath.Base(path)), strings.ToLower(prefix)) {
				return standaloneInstallation{executable: path}, nil
			}
		}
	}
	if def.flatpakID != "" && options.IsFlatpakInstalled(def.flatpakID) {
		return standaloneInstallation{executable: "flatpak", flatpakID: def.flatpakID}, nil
	}
	//nolint:wrapcheck // the repair error is the whole message; a wrapper would only prefix it
	return standaloneInstallation{}, platforms.NewEmulatorNotInstalledError(def.id)
}

func standaloneInstallationAvailable(options *Options, installation standaloneInstallation) bool {
	if installation.flatpakID != "" {
		return options.IsFlatpakInstalled(installation.flatpakID)
	}
	info, err := os.Stat(installation.executable)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func buildStandaloneLaunchCommand(options *Options, def *standaloneDef, path string) (*platforms.LaunchCommand, error) {
	installation, err := resolveStandaloneInstallation(
		options, def, discoverStandaloneAppImages(options.HomeDir),
	)
	if err != nil {
		log.Warn().Str("launcher", def.id).Msg("standalone emulator not installed")
		return nil, err
	}
	return buildStandaloneLaunchCommandForInstallation(options, def, installation, path)
}

func buildStandaloneLaunchCommandForInstallation(
	options *Options,
	def *standaloneDef,
	installation standaloneInstallation,
	path string,
) (*platforms.LaunchCommand, error) {
	if err := standalone.ValidateMediaFile(path); err != nil {
		return nil, fmt.Errorf("launch %s: %w", def.id, err)
	}
	ctx := &standalone.Context{Path: path, CardsDir: options.CardsDir}
	var writable []string
	if def.mameConfig {
		if _, card, ok := standalone.MAMECardFile(options.CardsDir, path); ok {
			writable = append(writable, filepath.Dir(card))
		}
		ctx.MAMEConfig = func() ([]byte, error) {
			command, err := mameShowConfigCommand(options, def, installation, path)
			if err != nil {
				return nil, err
			}
			if options.MAMEShowConfig == nil {
				return runMAMEShowConfig(command)
			}
			return options.MAMEShowConfig(command)
		}
	}
	args, err := def.args(ctx)
	if err != nil {
		return nil, err
	}
	commandArgs := args
	if installation.flatpakID != "" {
		commandArgs, err = flatpakRunArgsWithCommand(
			installation.flatpakID, def.flatpakCommand, path, args, writable...,
		)
		if err != nil {
			return nil, err
		}
	}
	var env []string
	if options.LaunchEnv != nil {
		env = options.LaunchEnv()
	}
	return &platforms.LaunchCommand{Executable: installation.executable, Args: commandArgs, Env: env}, nil
}

func newNativeStandaloneLauncher(
	options *Options,
	def *standaloneDef,
	installation standaloneInstallation,
) platforms.Launcher {
	launcher := platforms.Launcher{
		ID: def.id, Name: def.emulatorName(), SystemID: def.systemID,
		Groups:    []string{platformshared.LauncherGroupNative},
		Lifecycle: platforms.LifecycleBlocking, SkipFilesystemScan: !def.scan,
		Runs: platforms.StaticRuns(def.emulatorName()),
		Availability: func(*config.Instance) error {
			if !standaloneInstallationAvailable(options, installation) {
				return platforms.NewEmulatorNotInstalledError(def.id)
			}
			return nil
		},
		BuildLaunchCommand: func(
			_ *config.Instance,
			path string,
			_ *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return buildStandaloneLaunchCommandForInstallation(options, def, installation, path)
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			commandSpec, err := buildStandaloneLaunchCommandForInstallation(options, def, installation, path)
			if err != nil {
				return nil, err
			}
			//nolint:gosec // Executable, Flatpak ID, and fixed arguments come from built-in definitions.
			cmd := exec.CommandContext(context.Background(), commandSpec.Executable, commandSpec.Args...)
			cmd.Env = helpers.MergeEnviron(os.Environ(), commandSpec.Env)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				return nil, fmt.Errorf("launch %s: %w", def.id, err)
			}
			return cmd.Process, nil
		},
	}
	if def.scan {
		if info, ok := esde.LookupByFolderName(def.folder); ok {
			launcher.Folders = standalone.LauncherFolders(&standalone.WindowsSystem{
				SystemID: def.systemID,
				Folders:  append([]string{def.folder}, def.extraFolders...),
			})
			launcher.Extensions = append([]string(nil), info.Extensions...)
			switch def.id {
			case "Ryubing":
				launcher.Extensions = append(launcher.Extensions, ".nro")
			case "ShadPS4":
				launcher.Extensions = []string{".ps4"}
			case "PCSX2":
				launcher.Extensions = append(launcher.Extensions, ".elf")
			case "Azahar":
				launcher.Extensions = append(launcher.Extensions, ".3dsx")
			case "Vita3K":
				launcher.Extensions = []string{".psvita"}
			case "RPCS3":
				launcher.Extensions = []string{".ps3"}
			case "MAME", "GroovyMAME":
				launcher.Extensions = []string{".zip", ".7z"}
			case "DolphinTriforce":
				launcher.Extensions = append(launcher.Extensions, ".gcm", ".rvz")
			}
		}
	}
	if def.cards != nil {
		launcher.ArcadeCards = def.cards(options, installation, def.systemID)
	}
	wrapGameMode(options, &launcher)
	return launcher
}

func flycastCards(options *Options, installation standaloneInstallation, systemID string) func(
	*config.Instance, string,
) (platforms.ArcadeCardTarget, bool, error) {
	if options.HomeDir == "" {
		return nil
	}
	dirs := standalone.FlycastXDGDirs(options.HomeDir, options.Getenv)
	if installation.flatpakID != "" {
		dirs = standalone.FlycastFlatpakDirs(options.HomeDir)
	}
	return standalone.FlycastArcadeCards(afero.NewOsFs(), systemID, func() (standalone.FlycastDirs, bool) {
		return dirs, true
	})
}

func dolphinTriforceCards(options *Options, installation standaloneInstallation, systemID string) func(
	*config.Instance, string,
) (platforms.ArcadeCardTarget, bool, error) {
	if options.HomeDir == "" {
		return nil
	}
	fs := afero.NewOsFs()
	userDir := func() (string, bool) {
		if installation.flatpakID != "" {
			return standalone.DolphinFlatpakUserDir(options.HomeDir), true
		}
		return standalone.DolphinLinuxUserDir(
			fs, filepath.Dir(installation.executable), options.HomeDir, options.Getenv,
		), true
	}
	return standalone.DolphinTriforceArcadeCards(fs, systemID, userDir)
}

func mameCards(options *Options, _ standaloneInstallation, _ string) func(
	*config.Instance, string,
) (platforms.ArcadeCardTarget, bool, error) {
	if options.CardsDir == "" {
		return nil
	}
	return standalone.MAMEArcadeCards(options.CardsDir)
}

// mameShowConfigCommand returns the command that prints the configuration of
// the MAME installation, run the same way as a launch.
func mameShowConfigCommand(
	options *Options,
	def *standaloneDef,
	installation standaloneInstallation,
	path string,
) (*platforms.LaunchCommand, error) {
	args := []string{"-showconfig"}
	if installation.flatpakID != "" {
		var err error
		args, err = flatpakRunArgsWithCommand(installation.flatpakID, def.flatpakCommand, path, args)
		if err != nil {
			return nil, err
		}
	}
	var env []string
	if options.LaunchEnv != nil {
		env = options.LaunchEnv()
	}
	return &platforms.LaunchCommand{Executable: installation.executable, Args: args, Env: env}, nil
}

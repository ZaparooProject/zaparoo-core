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

package standalone

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// FlycastFlatpakID is the Flathub ID of standalone Flycast.
	FlycastFlatpakID = "org.flycast.Flycast"
	// FlycastInsertHint tells the player how a card placed mid-game reaches
	// Flycast.
	FlycastInsertHint = "press the emulator's Insert Card button"

	flycastConfigFile    = "emu.cfg"
	flycastSavePathKey   = "Dreamcast.SavePath"
	flycastConfigSection = "config"
	maxFlycastConfigSize = 1 << 20
)

// FlycastDirs are the folders a standalone Flycast install uses.
type FlycastDirs struct {
	// Config holds emu.cfg.
	Config string
	// Data holds the arcade flash and card files unless emu.cfg sets a save
	// path.
	Data string
}

// FlycastWindowsDirs returns the folders of the Flycast at exe. On Windows
// Flycast keeps emu.cfg beside its executable and its data in a data folder
// there.
func FlycastWindowsDirs(exe string) FlycastDirs {
	dir := filepath.Dir(exe)
	return FlycastDirs{Config: dir, Data: filepath.Join(dir, "data")}
}

// FlycastXDGDirs returns the folders of a native or AppImage Flycast on
// Linux, which follows the XDG base directories.
func FlycastXDGDirs(home string, getenv func(string) string) FlycastDirs {
	configHome := getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	dataHome := getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	return FlycastDirs{
		Config: filepath.Join(configHome, "flycast"),
		Data:   filepath.Join(dataHome, "flycast"),
	}
}

// FlycastFlatpakDirs returns the folders of the Flatpak Flycast, whose XDG
// directories live in its sandbox folder.
func FlycastFlatpakDirs(home string) FlycastDirs {
	app := filepath.Join(home, ".var", "app", FlycastFlatpakID)
	return FlycastDirs{
		Config: filepath.Join(app, "config", "flycast"),
		Data:   filepath.Join(app, "data", "flycast"),
	}
}

// FlycastCardRoot returns the folder Flycast keeps arcade flash and card
// files in: the save path set in emu.cfg, otherwise the data folder. A save
// path that is not absolute depends on Flycast's working directory, so it is
// reported as an error rather than guessed.
func FlycastCardRoot(fs afero.Fs, dirs FlycastDirs) (string, error) {
	savePath, err := flycastSavePath(fs, filepath.Join(dirs.Config, flycastConfigFile))
	if err != nil {
		return "", err
	}
	if savePath == "" {
		return dirs.Data, nil
	}
	if !filepath.IsAbs(savePath) {
		return "", fmt.Errorf("flycast save path is not absolute: %s", savePath)
	}
	return filepath.Clean(savePath), nil
}

// flycastSavePath reads Dreamcast.SavePath from the [config] section of
// emu.cfg. A missing file means Flycast has never saved its settings, so the
// default applies.
func flycastSavePath(fs afero.Fs, path string) (string, error) {
	file, err := fs.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open Flycast config: %w", err)
	}
	defer func() { _ = file.Close() }()
	return flycastConfigValue(file, flycastConfigSection, flycastSavePathKey)
}

func flycastConfigValue(r io.Reader, section, key string) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, maxFlycastConfigSize))
	scanner.Buffer(make([]byte, 0, 4096), maxFlycastConfigSize)
	current := ""
	value := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		name, rest, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(current, section) || !strings.EqualFold(strings.TrimSpace(name), key) {
			continue
		}
		value = strings.TrimSpace(rest)
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read Flycast config: %w", err)
	}
	return value, nil
}

// FlycastCardFiles returns the card files Flycast keeps beside a game's
// flash file: one per seat for the RFID cards of Virtua Fighter 4,
// otherwise one magnetic card.
func FlycastCardFiles(family *arcadecard.Family, flashPath string) []platforms.ArcadeCardFile {
	if family.Type == arcadecard.TypeRFID {
		return []platforms.ArcadeCardFile{
			{Path: flashPath + "-p1.card", Seat: 0},
			{Path: flashPath + "-p2.card", Seat: 1},
		}
	}
	return []platforms.ArcadeCardFile{{Path: flashPath + ".card"}}
}

// FlycastArcadeCards returns a Launcher.ArcadeCards hook for a standalone
// Flycast launcher of systemID. Flycast names a game's flash file after the
// ROM file, extension included, and its card files after the flash file.
// dirs returns the install's folders, or false when they are unknown.
func FlycastArcadeCards(
	fs afero.Fs, systemID string, dirs func() (FlycastDirs, bool),
) func(*config.Instance, string) (platforms.ArcadeCardTarget, bool, error) {
	return func(_ *config.Instance, mediaPath string) (platforms.ArcadeCardTarget, bool, error) {
		family, ok := arcadecard.Lookup(systemID, arcadecard.RomsetKey(mediaPath))
		if !ok {
			return platforms.ArcadeCardTarget{}, false, nil
		}
		flycastDirs, ok := dirs()
		if !ok {
			return platforms.ArcadeCardTarget{}, false, nil
		}
		root, err := FlycastCardRoot(fs, flycastDirs)
		if err != nil {
			log.Debug().Err(err).Str("path", mediaPath).Msg("no arcade card support for this Flycast install")
			return platforms.ArcadeCardTarget{}, false, nil
		}
		flash := filepath.Join(root, filepath.Base(mediaPath))
		// Flycast's magnetic and RFID readers both load the card file on its
		// Insert Card input.
		return platforms.ArcadeCardTarget{
			Family:     family,
			Files:      FlycastCardFiles(family, flash),
			InsertHint: FlycastInsertHint,
		}, true, nil
	}
}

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
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// DolphinFlatpakID is the Flathub ID of Dolphin.
	DolphinFlatpakID = "org.DolphinEmu.dolphin-emu"
	// DolphinTriforceDir is the folder of Dolphin's user directory that
	// holds Triforce card files.
	DolphinTriforceDir = "Triforce"

	dolphinPortableFile = "portable.txt"
)

// DolphinWindowsEnv is what Dolphin reads on Windows to pick its user
// directory.
type DolphinWindowsEnv struct {
	FS afero.Fs
	// ExeDir is the folder holding Dolphin.exe.
	ExeDir string
	// UserConfigPath is the UserConfigPath value under
	// HKCU\Software\Dolphin Emulator, empty when unset.
	UserConfigPath string
	// Documents is the user's Documents folder, empty when unknown.
	Documents string
	// AppData is the user's roaming AppData folder, empty when unknown.
	AppData string
	// LocalUserConfig is the LocalUserConfig value under
	// HKCU\Software\Dolphin Emulator.
	LocalUserConfig bool
}

// DolphinWindowsUserDir returns the user directory of the Dolphin in
// env.ExeDir, following Dolphin's own order: portable, the registry path,
// the Documents folder older builds used, then AppData.
func DolphinWindowsUserDir(env *DolphinWindowsEnv) string {
	portable := filepath.Join(env.ExeDir, "User")
	if env.LocalUserConfig || fileExists(env.FS, filepath.Join(env.ExeDir, dolphinPortableFile)) {
		return portable
	}
	if env.UserConfigPath != "" {
		return filepath.Clean(env.UserConfigPath)
	}
	if env.Documents != "" {
		old := filepath.Join(env.Documents, "Dolphin Emulator")
		if dirExists(env.FS, old) {
			return old
		}
	}
	if env.AppData != "" {
		return filepath.Join(env.AppData, "Dolphin Emulator")
	}
	return portable
}

// DolphinLinuxUserDir returns the user directory of a native Dolphin on
// Linux whose executable is in exeDir, following Dolphin's own order:
// portable, $DOLPHIN_EMU_USERPATH, ~/.dolphin-emu, then the XDG data folder.
func DolphinLinuxUserDir(fs afero.Fs, exeDir, home string, getenv func(string) string) string {
	if exeDir != "" && fileExists(fs, filepath.Join(exeDir, dolphinPortableFile)) {
		return filepath.Join(exeDir, "user")
	}
	if env := getenv("DOLPHIN_EMU_USERPATH"); env != "" {
		return filepath.Clean(env)
	}
	legacy := filepath.Join(home, ".dolphin-emu")
	if fileExists(fs, legacy) {
		return legacy
	}
	dataHome := getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(dataHome) {
		dataHome = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dataHome, "dolphin-emu")
}

// DolphinFlatpakUserDir returns the user directory of the Flatpak Dolphin,
// which always uses the XDG data folder of its sandbox.
func DolphinFlatpakUserDir(home string) string {
	return filepath.Join(home, ".var", "app", DolphinFlatpakID, "data", "dolphin-emu")
}

// DolphinTriforceCardFiles returns the card files Dolphin keeps in its user
// directory for the Triforce game gameID: one per slot for IC cards,
// otherwise one magnetic card.
func DolphinTriforceCardFiles(
	family *arcadecard.Family, userDir, gameID string,
) []platforms.ArcadeCardFile {
	dir := filepath.Join(userDir, DolphinTriforceDir)
	if family.Type == arcadecard.TypeICCard {
		return []platforms.ArcadeCardFile{
			{Path: filepath.Join(dir, "tricard_"+gameID+"_slot1.bin"), Seat: 0},
			{Path: filepath.Join(dir, "tricard_"+gameID+"_slot2.bin"), Seat: 1},
		}
	}
	return []platforms.ArcadeCardFile{{Path: filepath.Join(dir, "tricard_"+gameID+".bin")}}
}

// dolphinRawImageExtensions are the Triforce image formats whose file table
// Core reads directly. Compressed formats would need decoding first.
var dolphinRawImageExtensions = []string{".iso", ".gcm", ".bin"}

// DolphinTriforceArcadeCards returns a Launcher.ArcadeCards hook for a
// Dolphin Triforce launcher. Dolphin names card files after the game ID it
// reads from the disc, so the image itself is read. userDir returns
// Dolphin's user directory, or false when it is unknown.
func DolphinTriforceArcadeCards(
	fs afero.Fs, systemID string, userDir func() (string, bool),
) func(*config.Instance, string) (platforms.ArcadeCardTarget, bool, error) {
	return func(_ *config.Instance, mediaPath string) (platforms.ArcadeCardTarget, bool, error) {
		if !hasExtension(mediaPath, dolphinRawImageExtensions) {
			log.Debug().Str("path", mediaPath).Msg("no arcade card support for this Triforce image format")
			return platforms.ArcadeCardTarget{}, false, nil
		}
		game, err := readTriforceImage(fs, mediaPath)
		if errors.Is(err, arcadecard.ErrNotTriforce) {
			log.Debug().Err(err).Str("path", mediaPath).Msg("no arcade card support for this image")
			return platforms.ArcadeCardTarget{}, false, nil
		}
		if err != nil {
			return platforms.ArcadeCardTarget{}, false, err
		}
		family, ok := arcadecard.Lookup(systemID, game.Code)
		if !ok {
			return platforms.ArcadeCardTarget{}, false, nil
		}
		dir, ok := userDir()
		if !ok {
			return platforms.ArcadeCardTarget{}, false, nil
		}
		return platforms.ArcadeCardTarget{
			Family: family,
			Files:  DolphinTriforceCardFiles(family, dir, game.GameID),
		}, true, nil
	}
}

func readTriforceImage(fs afero.Fs, mediaPath string) (arcadecard.TriforceGame, error) {
	file, err := fs.Open(mediaPath)
	if err != nil {
		return arcadecard.TriforceGame{}, fmt.Errorf("open disc image: %w", err)
	}
	defer func() { _ = file.Close() }()
	game, err := arcadecard.ReadTriforceGame(file)
	if err != nil {
		return arcadecard.TriforceGame{}, fmt.Errorf("read disc image: %w", err)
	}
	return game, nil
}

func hasExtension(path string, extensions []string) bool {
	ext := filepath.Ext(path)
	for _, candidate := range extensions {
		if strings.EqualFold(ext, candidate) {
			return true
		}
	}
	return false
}

func fileExists(fs afero.Fs, path string) bool {
	_, err := fs.Stat(path)
	return err == nil
}

func dirExists(fs afero.Fs, path string) bool {
	info, err := fs.Stat(path)
	return err == nil && info.IsDir()
}

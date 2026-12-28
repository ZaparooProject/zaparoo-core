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

package esbase

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/standalone"
	"github.com/rs/zerolog/log"
)

// flycastInsertHint tells the player how a card placed mid-game reaches
// Flycast, which reads it only when the game's card slot is used.
const flycastInsertHint = "press the emulator's Insert Card button"

// BatoceraArcadeCards returns where the emulators of a Batocera-style
// system keep the arcade card of the game at mediaPath. userdata is the
// system's /userdata directory and romRoot its ROM directory. Batocera picks
// the emulator per game in its own config, so every emulator's file is
// listed.
func BatoceraArcadeCards(
	userdata, romRoot string, launcher *platforms.Launcher, mediaPath string,
) (platforms.ArcadeCardTarget, bool, error) {
	if launcher == nil {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	saves := filepath.Join(userdata, "saves")
	switch launcher.SystemID {
	case systemdefs.SystemNAOMI, systemdefs.SystemNAOMI2:
		return flycastCards(saves, romRoot, launcher.SystemID, mediaPath)
	case systemdefs.SystemTriforce:
		return dolphinTriforceCards(filepath.Join(saves, "dolphin-emu"), launcher.SystemID, mediaPath)
	case systemdefs.SystemLindbergh:
		return lindberghCards(filepath.Join(saves, "lindbergh"), launcher.SystemID, mediaPath)
	default:
		return platforms.ArcadeCardTarget{}, false, nil
	}
}

// flycastCards lists the card files of standalone Flycast, which keeps them
// in saves/dreamcast, and of the Flycast libretro core, which keeps them in
// saves/<system>/reicast. Both name them after the ROM file, extension
// included.
func flycastCards(
	saves, romRoot, systemID, mediaPath string,
) (platforms.ArcadeCardTarget, bool, error) {
	family, ok := arcadecard.Lookup(systemID, arcadecard.RomsetKey(mediaPath))
	if !ok {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	name := filepath.Base(mediaPath)
	flashPaths := []string{
		filepath.Join(saves, "dreamcast", name),
		filepath.Join(saves, romSystemFolder(romRoot, mediaPath), "reicast", name),
	}
	target := platforms.ArcadeCardTarget{Family: family, InsertHint: flycastInsertHint}
	for _, flash := range flashPaths {
		target.Files = append(target.Files, standalone.FlycastCardFiles(family, flash)...)
	}
	return target, true, nil
}

// romSystemFolder returns the system folder of a game under the ROM
// directory, such as "naomi" for /userdata/roms/naomi/initd.zip. A game
// outside it uses its own folder's name.
func romSystemFolder(romRoot, mediaPath string) string {
	if rel, err := filepath.Rel(romRoot, mediaPath); err == nil && !strings.HasPrefix(rel, "..") {
		if first, _, found := strings.Cut(filepath.ToSlash(rel), "/"); found && first != "" {
			return first
		}
	}
	return filepath.Base(filepath.Dir(mediaPath))
}

// dolphinTriforceCards lists the card files Dolphin keeps for a Triforce
// game, named after the game ID it reads from the disc image.
func dolphinTriforceCards(
	dolphinUser, systemID, mediaPath string,
) (platforms.ArcadeCardTarget, bool, error) {
	game, err := readTriforceImage(mediaPath)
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
	return platforms.ArcadeCardTarget{
		Family: family,
		Files:  standalone.DolphinTriforceCardFiles(family, dolphinUser, game.GameID),
	}, true, nil
}

func readTriforceImage(mediaPath string) (arcadecard.TriforceGame, error) {
	f, err := os.Open(mediaPath) //nolint:gosec // the path is a launched game
	if err != nil {
		return arcadecard.TriforceGame{}, fmt.Errorf("open disc image: %w", err)
	}
	defer func() { _ = f.Close() }()
	game, err := arcadecard.ReadTriforceGame(f)
	if err != nil {
		return arcadecard.TriforceGame{}, fmt.Errorf("read disc image: %w", err)
	}
	return game, nil
}

// lindberghCards lists the card files lindbergh-loader reads. Initial D 4
// and 5 load the first card file of the right size in the card folder, so
// the player's own cards there are moved aside. Virtua Tennis 3 and R-Tuned
// read Card_01.crd and Card_02.crd beside the game.
func lindberghCards(cardDir, systemID, mediaPath string) (platforms.ArcadeCardTarget, bool, error) {
	family, ok := arcadecard.Lookup(systemID, arcadecard.RomsetKey(mediaPath))
	if !ok {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	target := platforms.ArcadeCardTarget{Family: family}
	switch family.ID {
	case "vtennis3":
		dir := filepath.Dir(mediaPath)
		target.Files = []platforms.ArcadeCardFile{
			{Path: filepath.Join(dir, "Card_01.crd"), Seat: 0},
			{Path: filepath.Join(dir, "Card_02.crd"), Seat: 1},
		}
		return target, true, nil
	case "rtuned":
		target.Files = []platforms.ArcadeCardFile{
			{Path: filepath.Join(filepath.Dir(mediaPath), "Card_02.crd")},
		}
		return target, true, nil
	}
	target.Files = []platforms.ArcadeCardFile{
		{Path: filepath.Join(cardDir, "InidCrd000.crd")},
		{Path: filepath.Join(cardDir, "InidCard00.crd")},
	}
	entries, err := os.ReadDir(cardDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return platforms.ArcadeCardTarget{}, false, fmt.Errorf("read Lindbergh card folder: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".crd") ||
			(!strings.HasPrefix(name, "InidCrd") && !strings.HasPrefix(name, "InidCard")) {
			continue
		}
		target.MoveAside = append(target.MoveAside, filepath.Join(cardDir, name))
	}
	return target, true, nil
}

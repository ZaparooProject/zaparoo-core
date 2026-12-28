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

package platforms

import (
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
)

// ArcadeCardFile is one file an emulator reads an arcade card from.
type ArcadeCardFile struct {
	// Region is set when the card is only part of the file, such as the
	// memory card inside a Neo Geo save. Nil means the whole file is the
	// card.
	Region *arcadecard.Region
	// Path is the file, with the host's separators.
	Path string
	// Seat is the player position the file belongs to, from 0. A game with
	// one card reader has every file on seat 0.
	Seat int
}

// ArcadeCardTarget is where the emulator of one launch keeps its arcade
// cards.
type ArcadeCardTarget struct {
	Family     *arcadecard.Family
	InsertHint string
	Files      []ArcadeCardFile
	MoveAside  []string
}

// ArcadeCardLocator is implemented by platforms whose launchers run
// emulators with arcade card support.
type ArcadeCardLocator interface {
	// ArcadeCardTarget returns where the emulator launching path with
	// launcher keeps its arcade card, and false when the game has no card
	// support there.
	ArcadeCardTarget(cfg *config.Instance, launcher *Launcher, path string) (ArcadeCardTarget, bool, error)
}

// LocateArcadeCard returns where the emulator launching path keeps its
// arcade card: the launcher's own ArcadeCards first, then the platform's
// ArcadeCardLocator.
func LocateArcadeCard(
	pl Platform, cfg *config.Instance, launcher *Launcher, path string,
) (ArcadeCardTarget, bool, error) {
	if launcher != nil && launcher.ArcadeCards != nil {
		return launcher.ArcadeCards(cfg, path)
	}
	if loc, ok := pl.(ArcadeCardLocator); ok {
		target, found, err := loc.ArcadeCardTarget(cfg, launcher, path)
		if err != nil {
			return ArcadeCardTarget{}, false, fmt.Errorf("locate arcade card: %w", err)
		}
		return target, found, nil
	}
	return ArcadeCardTarget{}, false, nil
}

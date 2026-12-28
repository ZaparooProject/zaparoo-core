//go:build linux && !android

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

package sim

import (
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// neoGeoCardOffset is where the sim keeps the memory card in a Neo Geo
// save, after its backup RAM, as MiSTer's Neo Geo core does.
const neoGeoCardOffset = 0x10000

// ArcadeCardsDir returns the folder the sim's emulators keep arcade cards
// in, under the sim root.
func (l *Layout) ArcadeCardsDir() string {
	return filepath.Join(l.Root, "emulator", "cards")
}

// ArcadeCardTarget returns where the sim emulator of a launch keeps its
// arcade card: <romset>.card in the emulator's card folder, one per seat for
// two-seat games, or the memory card part of <romset>.sav for Neo Geo.
func (p *Platform) ArcadeCardTarget(
	_ *config.Instance, launcher *platforms.Launcher, path string,
) (platforms.ArcadeCardTarget, bool, error) {
	if launcher == nil {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	key := arcadecard.RomsetKey(path)
	family, ok := arcadecard.Lookup(launcher.SystemID, key)
	if !ok {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	dir := p.layout.ArcadeCardsDir()
	target := platforms.ArcadeCardTarget{Family: family}
	switch family.Type {
	case arcadecard.TypeNeoGeo:
		target.Files = []platforms.ArcadeCardFile{{
			Path: filepath.Join(dir, key+".sav"),
			Region: &arcadecard.Region{
				Offset:   neoGeoCardOffset,
				Size:     arcadecard.NeoGeoSize,
				FileSize: neoGeoCardOffset + arcadecard.NeoGeoSize,
			},
		}}
	case arcadecard.TypeRFID, arcadecard.TypeICCard, arcadecard.TypeLindbergh:
		target.Files = []platforms.ArcadeCardFile{
			{Path: filepath.Join(dir, key+"-p1.card"), Seat: 0},
			{Path: filepath.Join(dir, key+"-p2.card"), Seat: 1},
		}
	default:
		target.Files = []platforms.ArcadeCardFile{{Path: filepath.Join(dir, key+".card")}}
	}
	return target, true, nil
}

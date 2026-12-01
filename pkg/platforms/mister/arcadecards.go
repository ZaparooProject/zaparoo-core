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

package mister

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
)

const (
	// neoGeoSaveDir is the save folder of the Neo Geo core.
	neoGeoSaveDir = "NEOGEO"
	// neoGeoCardOffset is where the memory card starts in a Neo Geo save,
	// after the 64KB of backup RAM.
	neoGeoCardOffset = 0x10000
	// neoGeoSaveSize is a whole Neo Geo save: backup RAM, then memory card.
	neoGeoSaveSize = neoGeoCardOffset + arcadecard.NeoGeoSize
	// neoGeoInsertHint tells the player how the Neo Geo core reads a card
	// placed while a game runs.
	neoGeoInsertHint = "open the OSD and choose Reload Memory Card"
)

// ArcadeCardTarget returns where the core of a launch keeps its arcade
// card. Only the Neo Geo core has one: the memory card part of the game's
// save, which the core reads when the game loads.
func (*Platform) ArcadeCardTarget(
	_ *config.Instance, launcher *platforms.Launcher, mediaPath string,
) (platforms.ArcadeCardTarget, bool, error) {
	return neoGeoCardTarget(misterconfig.SDRootDir, launcher, mediaPath)
}

func neoGeoCardTarget(
	root string, launcher *platforms.Launcher, mediaPath string,
) (platforms.ArcadeCardTarget, bool, error) {
	if launcher == nil {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	switch launcher.SystemID {
	case systemdefs.SystemNeoGeo, systemdefs.SystemNeoGeoMVS, systemdefs.SystemNeoGeoAES:
	default:
		return platforms.ArcadeCardTarget{}, false, nil
	}
	family, ok := arcadecard.Lookup(launcher.SystemID, "")
	if !ok {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	name := neoGeoSaveName(mediaPath)
	if name == "" {
		return platforms.ArcadeCardTarget{}, false, nil
	}
	return platforms.ArcadeCardTarget{
		Family: family,
		Files: []platforms.ArcadeCardFile{{
			Path: filepath.Join(root, "saves", neoGeoSaveDir, name),
			Region: &arcadecard.Region{
				Offset:   neoGeoCardOffset,
				Size:     arcadecard.NeoGeoSize,
				FileSize: neoGeoSaveSize,
			},
		}},
		InsertHint: neoGeoInsertHint,
	}, true, nil
}

// neoGeoSaveName names a game's save as MiSTer's Main does: the last part
// of the loaded path with its extension replaced by .sav.
func neoGeoSaveName(mediaPath string) string {
	base := path.Base(strings.TrimRight(filepath.ToSlash(mediaPath), "/"))
	if base == "." || base == "/" || base == "" {
		return ""
	}
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[:i]
	}
	return base + ".sav"
}

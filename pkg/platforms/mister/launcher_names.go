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
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
)

// launcherNames names the launchers a system's own name and their groups do
// not tell apart from the others of that system.
//
//nolint:gosec // Launcher IDs and names, not credentials.
var launcherNames = map[string]string{
	"2XPSX":                       "2x CPU",
	"80MHzNintendo64":             "80 MHz",
	"94MHzNintendo64":             "94 MHz",
	"Atari2600ARM":                "Atari 2600 ARM",
	"DB9GBAAccuracy":              "DB9 + Accuracy",
	"DB9Genesis":                  "DB9 (Genesis core)",
	"DB9MegaDrive":                "DB9 (MegaDrive core)",
	"DB9NeoGeo24MHz":              "DB9 + 24 MHz",
	gameAndWatchLauncherID:        "Game & Watch (agg23)",
	tracker.VideoLauncherID:       "fvp",
	tracker.MediaCenterLauncherID: "MiSTer MediaCenter",
	"HybridDVDPlayer":             "Hybrid",
	"KitrinxNeoGeoPocketColor":    "Kitrinx",
	"LLAPI80MHzNintendo64":        "LLAPI + 80 MHz",
	"MacIIvi":                     "Macintosh IIvi",
	"MacLC":                       "Macintosh LC",
	"MacLCII":                     "Macintosh LC II",
	"MacQuadra800":                "Macintosh Quadra 800",
	"OpenBOR7533":                 "OpenBOR 7533",
	"PCXTEGA":                     "PC/XT EGA",
	"PETUniversal":                "PET Universal",
	"PWM2XPSX":                    "PWM + 2x CPU",
	"PWM80MHzNintendo64":          "PWM + 80 MHz",
	"SindenGenesis":               "Sinden (Genesis core)",
	"SindenMegaDrive":             "Sinden (MegaDrive core)",
	"SparcStation20":              "SPARCstation 20",
	"System80":                    "System 80",
	MiSTerHiFiLauncherID:          "MiSTer Hi-Fi",
	PSXCDPlayerLauncherID:         "PlayStation CD player",
	misterAudioScannerLauncherID:  "MiSTer music folders",
}

// launcherGroupNames words the groups whose ID is not already their name.
var launcherGroupNames = map[string]string{
	platformshared.LauncherGroupDualRAM: "Dual RAM",
}

// nameLaunchers gives the built-in launchers the names a list shows them by.
// An alternate core is named for what sets it apart: its families, or its
// entry in launcherNames. A launcher left without one is listed by its ID, or
// by its system's name when it is that system's own launcher.
func nameLaunchers(ls []platforms.Launcher) {
	for i := range ls {
		l := &ls[i]
		if l.Name != "" {
			continue
		}
		if name, ok := launcherNames[l.ID]; ok {
			l.Name = name
			continue
		}
		if strings.HasPrefix(l.ID, PhysicalDiscLauncherPrefix) {
			l.Name = "Physical disc"
			continue
		}
		names := make([]string, 0, len(l.Groups))
		for _, group := range l.Groups {
			if name, ok := launcherGroupNames[group]; ok {
				group = name
			}
			names = append(names, group)
		}
		l.Name = strings.Join(names, " + ")
	}
}

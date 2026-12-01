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

package arcadecard

import "github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"

// Card sizes.
const (
	// TrackSize is one track of a magnetic card.
	TrackSize = 0x45
	// MagneticSize is a Sanwa magnetic card of three tracks.
	MagneticSize = 3 * TrackSize
	// RFIDSize is a Saxa RFID card.
	RFIDSize = 128
	// ICCardSize is a Sega IC card.
	ICCardSize = 2048
	// PGM2Size is a PGM2 IC memory card.
	PGM2Size = 0x108
	// NeoGeoSize is the Neo Geo memory card in a MiSTer save file.
	NeoGeoSize = 0x2000
	// LindberghHW210Size is a card file of the Lindbergh HW210 card reader.
	LindberghHW210Size = 2048
)

var (
	naomi    = []string{systemdefs.SystemNAOMI, systemdefs.SystemNAOMI2}
	triforce = []string{systemdefs.SystemTriforce}
	lindb    = []string{systemdefs.SystemLindbergh}
	pgm2     = []string{systemdefs.SystemPGM2, systemdefs.SystemArcade}
)

// registry lists every family. Lookup takes the first match, so a family
// whose keys are prefixes of another's comes after it. The order and IDs
// never change: IDs are stored in cards.
var registry = []*Family{
	// NAOMI, by romset; Flycast reads the card on its Insert Card button.
	{
		ID: "initiald", Name: "Initial D Arcade Stage", Systems: naomi,
		Games: []string{"initd", "initdo", "initdexp", "initdexpo"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "initiald2", Name: "Initial D Arcade Stage Ver. 2", Systems: naomi,
		Games: []string{"initdv2j", "initdv2jo", "initdv2ja", "initdv2e"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "initiald3", Name: "Initial D Arcade Stage Ver. 3", Systems: naomi,
		Games: []string{"initdv3j", "initdv3jb", "initdv3e", "inidv3cy", "inidv3ca"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "derby", Name: "Derby Owners Club", Systems: naomi,
		Games: []string{"derbyoc", "derbyo2k"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "derby-we", Name: "Derby Owners Club World Edition", Systems: naomi,
		Games: []string{"derbyocw", "drbyocwa", "drbyocwb", "drbyocwc", "drbyocwt"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "derby2", Name: "Derby Owners Club II", Systems: naomi,
		Games: []string{"derbyoc2"},
		Sizes: []int{MagneticSize}, Type: TypeMagnetic,
	},
	{
		ID: "clubkart", Name: "Club Kart", Systems: naomi,
		Games: []string{"clubkrt", "clubkrto", "clubkrta", "clubkrtc"},
		Sizes: []int{TrackSize}, Type: TypeMagneticTrack,
	},
	// Only the Japanese sets of Virtua Fighter 4 have a card reader.
	{
		ID: "vf4", Name: "Virtua Fighter 4", Systems: naomi,
		Games: []string{"vf4"}, Sizes: []int{RFIDSize}, Type: TypeRFID,
	},
	{
		ID: "vf4evo", Name: "Virtua Fighter 4 Evolution", Systems: naomi,
		Games: []string{"vf4evo"}, Sizes: []int{RFIDSize}, Type: TypeRFID,
	},
	{
		ID: "vf4tuned", Name: "Virtua Fighter 4 Final Tuned", Systems: naomi,
		Games: []string{"vf4tuned"}, Sizes: []int{RFIDSize}, Type: TypeRFID,
	},

	// Triforce, by the two-letter code of the game's Dolphin game ID.
	{
		ID: "fzero-ax", Name: "F-Zero AX", Systems: triforce,
		Games: []string{"gg"}, Sizes: triforceMagnetic, Type: TypeTriforce,
	},
	{
		ID: "mkgp", Name: "Mario Kart Arcade GP", Systems: triforce,
		Games: []string{"kp", "kz"}, Sizes: triforceMagnetic, Type: TypeTriforce,
	},
	{
		ID: "mkgp2", Name: "Mario Kart Arcade GP 2", Systems: triforce,
		Games: []string{"nj", "nl"}, Sizes: triforceMagnetic, Type: TypeTriforce,
	},
	{
		ID: "vs4", Name: "Virtua Striker 4", Systems: triforce,
		Games: []string{"hj", "hn", "hz", "ja", "jj"}, Sizes: []int{ICCardSize}, Type: TypeICCard,
	},
	{
		ID: "vs4-2006", Name: "Virtua Striker 4 Ver.2006", Systems: triforce,
		Games: []string{"lj", "lk", "ll"}, Sizes: []int{ICCardSize}, Type: TypeICCard,
	},
	{
		ID: "gekitou", Name: "Gekitou Pro Yakyuu", Systems: triforce,
		Games: []string{"gx"}, Sizes: []int{ICCardSize}, Type: TypeICCard,
	},

	// Lindbergh, by the name of the game's .game file.
	{
		ID: "initiald4-export", Name: "Initial D Arcade Stage 4 Export", Systems: lindb,
		Games: []string{"initiad4ex*"}, Sizes: []int{1824, 1828}, Type: TypeLindbergh,
	},
	{
		ID: "initiald4", Name: "Initial D Arcade Stage 4", Systems: lindb,
		Games: []string{"initiad4*"}, Sizes: []int{1824, 1828}, Type: TypeLindbergh,
	},
	{
		ID: "initiald5-export", Name: "Initial D Arcade Stage 5 Export", Systems: lindb,
		Games: []string{"initiad5ex*"}, Sizes: []int{1354}, Type: TypeLindbergh,
	},
	{
		ID: "initiald5", Name: "Initial D Arcade Stage 5", Systems: lindb,
		Games: []string{"initiad5*"}, Sizes: []int{1354}, Type: TypeLindbergh,
	},
	{
		ID: "vtennis3", Name: "Virtua Tennis 3", Systems: lindb,
		Games: []string{"vtennis3*"}, Sizes: []int{LindberghHW210Size}, Type: TypeLindbergh,
	},
	{
		ID: "rtuned", Name: "R-Tuned: Ultimate Street Racing", Systems: lindb,
		Games: []string{"rtuned*"}, Sizes: []int{LindberghHW210Size}, Type: TypeLindbergh,
	},

	// PGM2, by romset. Each game keeps its own cards.
	{
		ID: "orleg2", Name: "Oriental Legend 2", Systems: pgm2,
		Games: []string{"orleg2*"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},
	{
		ID: "kov2nl", Name: "Knights of Valour 2 New Legend", Systems: pgm2,
		Games: []string{"kov2nl*"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},
	{
		ID: "kov3", Name: "Knights of Valour 3", Systems: pgm2,
		Games: []string{"kov3*"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},
	{
		ID: "ddpdojt", Name: "DoDonPachi Dai-Ou-Jou Tamashii", Systems: pgm2,
		Games: []string{"ddpdojt"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},
	{
		ID: "kof98umh", Name: "The King of Fighters '98: Ultimate Match HERO", Systems: pgm2,
		Games: []string{"kof98umh"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},
	{
		ID: "bubucar", Name: "Bubu Car", Systems: pgm2,
		Games: []string{"bubucar"}, Sizes: []int{PGM2Size}, Type: TypePGM2,
	},

	// Neo Geo: one memory card for every game, as on the real system.
	{
		ID: "neogeo", Name: "Neo Geo Memory Card",
		Systems: []string{
			systemdefs.SystemNeoGeo, systemdefs.SystemNeoGeoMVS,
			systemdefs.SystemNeoGeoAES, systemdefs.SystemNeoGeoCD,
		},
		Sizes: []int{NeoGeoSize}, Type: TypeNeoGeo,
	},
}

var triforceMagnetic = []int{TrackSize, 2 * TrackSize, MagneticSize}

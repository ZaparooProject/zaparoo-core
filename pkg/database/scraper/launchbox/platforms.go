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

package launchbox

import (
	"maps"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
)

// systemPlatforms maps each Core system to the one LaunchBox platform that
// names it. A platform appears once, so the map also reads back from a
// platform name to its system.
//
//nolint:gochecknoglobals // Static mapping table.
var systemPlatforms = sync.OnceValue(func() map[string]string {
	return map[string]string{
		systemdefs.System3DO:                    "3DO Interactive Multiplayer",
		systemdefs.SystemAcornAtom:              "Acorn Atom",
		systemdefs.SystemAcornElectron:          "Acorn Electron",
		systemdefs.SystemArchimedes:             "Acorn Archimedes",
		systemdefs.SystemAPF:                    "APF Imagination Machine",
		systemdefs.SystemAamberPegasus:          "Aamber Pegasus",
		systemdefs.SystemAliceMC10:              "Matra and Hachette Alice",
		systemdefs.SystemAmiga:                  "Commodore Amiga",
		systemdefs.SystemAmigaCD32:              "Commodore Amiga CD32",
		systemdefs.SystemAmstrad:                "Amstrad CPC",
		systemdefs.SystemAmstradGX4000:          "Amstrad GX4000",
		systemdefs.SystemAndroid:                "Android",
		systemdefs.SystemApogee:                 "Apogee BK-01",
		systemdefs.SystemAppleII:                "Apple II",
		systemdefs.SystemAppleIIGS:              "Apple IIGS",
		systemdefs.SystemIOS:                    "Apple iOS",
		systemdefs.SystemMacOS:                  "Apple Mac OS",
		systemdefs.SystemAquarius:               "Mattel Aquarius",
		systemdefs.SystemArcade:                 "Arcade",
		systemdefs.SystemArduboy:                "Arduboy",
		systemdefs.SystemAtari2600:              "Atari 2600",
		systemdefs.SystemAtari5200:              "Atari 5200",
		systemdefs.SystemAtari7800:              "Atari 7800",
		systemdefs.SystemAtari800:               "Atari 800",
		systemdefs.SystemJaguar:                 "Atari Jaguar",
		systemdefs.SystemJaguarCD:               "Atari Jaguar CD",
		systemdefs.SystemAtariLynx:              "Atari Lynx",
		systemdefs.SystemAtariST:                "Atari ST",
		systemdefs.SystemAtariXEGS:              "Atari XEGS",
		systemdefs.SystemAstrocade:              "Bally Astrocade",
		systemdefs.SystemSuperVision8000:        "Bandai Super Vision 8000",
		systemdefs.SystemBBCMicro:               "BBC Microcomputer System",
		systemdefs.SystemLynx48:                 "Camputers Lynx",
		systemdefs.SystemCasioPV1000:            "Casio PV-1000",
		systemdefs.SystemCasioLoopy:             "Casio Loopy",
		systemdefs.SystemColecoAdam:             "Coleco ADAM",
		systemdefs.SystemColecoVision:           "ColecoVision",
		systemdefs.SystemC64:                    "Commodore 64",
		systemdefs.SystemC128:                   "Commodore 128",
		systemdefs.SystemCommodoreCDTV:          "Commodore CDTV",
		systemdefs.SystemPET2001:                "Commodore PET",
		systemdefs.SystemCommodorePlus4:         "Commodore Plus 4",
		systemdefs.SystemVIC20:                  "Commodore VIC-20",
		systemdefs.SystemDragon32:               "Dragon 32/64",
		systemdefs.SystemEG2000:                 "EACA EG2000 Colour Genie",
		systemdefs.SystemElektorTVGamesComputer: "Elektor TV Games Computer",
		systemdefs.SystemBK0011M:                "Elektronika BK",
		systemdefs.SystemArcadia:                "Emerson Arcadia 2001",
		systemdefs.SystemEnterprise:             "Enterprise",
		systemdefs.SystemAdventureVision:        "Entex Adventure Vision",
		systemdefs.SystemSuperCassetteVision:    "Epoch Super Cassette Vision",
		systemdefs.SystemGamePocket:             "Epoch Game Pocket Computer",
		systemdefs.SystemEXL100:                 "Exelvision EXL 100",
		systemdefs.SystemExidySorcerer:          "Exidy Sorcerer",
		systemdefs.SystemChannelF:               "Fairchild Channel F",
		systemdefs.SystemFM7:                    "Fujitsu FM-7",
		systemdefs.SystemFMTowns:                "Fujitsu FM Towns Marty",
		systemdefs.SystemSuperACan:              "Funtech Super Acan",
		systemdefs.SystemGameWave:               "Game Wave Family Entertainment System",
		systemdefs.SystemGP32:                   "GamePark GP32",
		systemdefs.SystemVectrex:                "GCE Vectrex",
		systemdefs.SystemGameMaster:             "Hartung Game Master",
		systemdefs.SystemHector:                 "Hector HRX",
		systemdefs.SystemVC4000:                 "Interton VC 4000",
		systemdefs.SystemJupiter:                "Jupiter Ace",
		systemdefs.SystemLinux:                  "Linux",
		systemdefs.SystemOdyssey2:               "Magnavox Odyssey 2",
		systemdefs.SystemMagnavoxOdyssey:        "Magnavox Odyssey",
		systemdefs.SystemHyperScan:              "Mattel HyperScan",
		systemdefs.SystemIntellivision:          "Mattel Intellivision",
		systemdefs.SystemMegaDuck:               "Mega Duck",
		systemdefs.SystemMemotechMTX:            "Memotech MTX512",
		systemdefs.SystemDOS:                    "MS-DOS",
		systemdefs.SystemMSX:                    "Microsoft MSX",
		systemdefs.SystemMSX2:                   "Microsoft MSX2",
		systemdefs.SystemMSX2Plus:               "Microsoft MSX2+",
		systemdefs.SystemXbox:                   "Microsoft Xbox",
		systemdefs.SystemXbox360:                "Microsoft Xbox 360",
		systemdefs.SystemXboxOne:                "Microsoft Xbox One",
		systemdefs.SystemSeriesXS:               "Microsoft Xbox Series X/S",
		systemdefs.SystemMUGEN:                  "MUGEN",
		systemdefs.SystemNamco22:                "Namco System 22",
		systemdefs.SystemPC88:                   "NEC PC-8801",
		systemdefs.SystemPC98:                   "NEC PC-9801",
		systemdefs.SystemPCFX:                   "NEC PC-FX",
		systemdefs.SystemTurboGrafx16:           "NEC TurboGrafx-16",
		systemdefs.SystemTurboGrafx16CD:         "NEC TurboGrafx-CD",
		systemdefs.System3DS:                    "Nintendo 3DS",
		systemdefs.SystemNintendo64:             "Nintendo 64",
		systemdefs.SystemNDS:                    "Nintendo DS",
		systemdefs.SystemNES:                    "Nintendo Entertainment System",
		systemdefs.SystemFDS:                    "Nintendo Famicom Disk System",
		systemdefs.SystemGameboy:                "Nintendo Game Boy",
		systemdefs.SystemGBA:                    "Nintendo Game Boy Advance",
		systemdefs.SystemGameboyColor:           "Nintendo Game Boy Color",
		systemdefs.SystemGameNWatch:             "Nintendo Game & Watch",
		systemdefs.SystemGameCube:               "Nintendo GameCube",
		systemdefs.SystemPokemonMini:            "Nintendo Pokemon Mini",
		systemdefs.SystemSwitch:                 "Nintendo Switch",
		systemdefs.SystemNintendoSwitch2:        "Nintendo Switch 2",
		systemdefs.SystemVirtualBoy:             "Nintendo Virtual Boy",
		systemdefs.SystemWii:                    "Nintendo Wii",
		systemdefs.SystemWiiU:                   "Nintendo Wii U",
		systemdefs.SystemNGage:                  "Nokia N-Gage",
		systemdefs.SystemNuon:                   "Nuon",
		systemdefs.SystemOpenBOR:                "OpenBOR",
		systemdefs.SystemOric:                   "Oric Atmos",
		systemdefs.SystemMultivision:            "Othello Multivision",
		systemdefs.SystemOuya:                   "Ouya",
		systemdefs.SystemSuperGrafx:             "PC Engine SuperGrafx",
		systemdefs.SystemCDI:                    "Philips CD-i",
		systemdefs.SystemVideopacPlus:           "Philips Videopac+",
		systemdefs.SystemVG5000:                 "Philips VG 5000",
		systemdefs.SystemPico8:                  "PICO-8",
		systemdefs.SystemPinball:                "Pinball",
		systemdefs.SystemLaserActive:            "Pioneer LaserActive",
		systemdefs.SystemStudioII:               "RCA Studio II",
		systemdefs.SystemSAMCoupe:               "SAM Coupé",
		systemdefs.SystemAtomiswave:             "Sammy Atomiswave",
		systemdefs.SystemScummVM:                "ScummVM",
		systemdefs.SystemSega32X:                "Sega 32X",
		systemdefs.SystemMegaCD:                 "Sega CD",
		systemdefs.SystemSegaCD32X:              "Sega CD 32X",
		systemdefs.SystemDreamcast:              "Sega Dreamcast",
		systemdefs.SystemVMU:                    "Sega Dreamcast VMU",
		systemdefs.SystemGameGear:               "Sega Game Gear",
		systemdefs.SystemGenesis:                "Sega Genesis",
		systemdefs.SystemHikaru:                 "Sega Hikaru",
		systemdefs.SystemMasterSystem:           "Sega Master System",
		systemdefs.SystemModel1:                 "Sega Model 1",
		systemdefs.SystemModel2:                 "Sega Model 2",
		systemdefs.SystemModel3:                 "Sega Model 3",
		systemdefs.SystemNAOMI:                  "Sega Naomi",
		systemdefs.SystemNAOMI2:                 "Sega Naomi 2",
		systemdefs.SystemSegaPico:               "Sega Pico",
		systemdefs.SystemSaturn:                 "Sega Saturn",
		systemdefs.SystemSG1000:                 "Sega SG-1000",
		systemdefs.SystemSegaSTV:                "Sega ST-V",
		systemdefs.SystemSegaSystem16:           "Sega System 16",
		systemdefs.SystemTriforce:               "Sega Triforce",
		systemdefs.SystemX1:                     "Sharp X1",
		systemdefs.SystemMZ2500:                 "Sharp MZ-2500",
		systemdefs.SystemX68000:                 "Sharp X68000",
		systemdefs.SystemZX81:                   "Sinclair ZX-81",
		systemdefs.SystemZXSpectrum:             "Sinclair ZX Spectrum",
		systemdefs.SystemNeoGeoAES:              "SNK Neo Geo AES",
		systemdefs.SystemNeoGeoMVS:              "SNK Neo Geo MVS",
		systemdefs.SystemNeoGeoCD:               "SNK Neo Geo CD",
		systemdefs.SystemNeoGeoPocket:           "SNK Neo Geo Pocket",
		systemdefs.SystemNeoGeoPocketColor:      "SNK Neo Geo Pocket Color",
		systemdefs.SystemSordM5:                 "Sord M5",
		systemdefs.SystemPSX:                    "Sony Playstation",
		systemdefs.SystemPS2:                    "Sony Playstation 2",
		systemdefs.SystemPS3:                    "Sony Playstation 3",
		systemdefs.SystemPS4:                    "Sony Playstation 4",
		systemdefs.SystemPS5:                    "Sony Playstation 5",
		systemdefs.SystemVita:                   "Sony Playstation Vita",
		systemdefs.SystemPocketStation:          "Sony PocketStation",
		systemdefs.SystemPSP:                    "Sony PSP",
		systemdefs.SystemSpectravideo:           "Spectravideo",
		systemdefs.SystemSNES:                   "Super Nintendo Entertainment System",
		systemdefs.SystemTaitoTypeX:             "Taito Type X",
		systemdefs.SystemTRS80:                  "Tandy TRS-80",
		systemdefs.SystemTapwaveZodiac:          "Tapwave Zodiac",
		systemdefs.SystemTI994A:                 "Texas Instruments TI 99/4A",
		systemdefs.SystemGameCom:                "Tiger Game.com",
		systemdefs.SystemTomyTutor:              "Tomy Tutor",
		systemdefs.SystemCoCo2:                  "TRS-80 Color Computer",
		systemdefs.SystemUzebox:                 "Uzebox",
		systemdefs.SystemVector06C:              "Vector-06C",
		systemdefs.SystemCreatiVision:           "VTech CreatiVision",
		systemdefs.SystemSocrates:               "VTech Socrates",
		systemdefs.SystemVSmile:                 "VTech V.Smile",
		systemdefs.SystemWASM4:                  "WASM-4",
		systemdefs.SystemSuperVision:            "Watara Supervision",
		systemdefs.SystemWebBrowser:             "Web Browser",
		systemdefs.SystemPC:                     "Windows",
		systemdefs.SystemWonderSwan:             "WonderSwan",
		systemdefs.SystemWonderSwanColor:        "WonderSwan Color",
	}
})

// extraPlatforms lists further LaunchBox platforms whose games a system's
// files may hold, searched after the system's own platform.
//
//nolint:gochecknoglobals // Static mapping table.
var extraPlatforms = sync.OnceValue(func() map[string][]string {
	return map[string][]string{
		systemdefs.SystemC64:        {"Commodore MAX Machine"},
		systemdefs.SystemGameWave:   {"GameWave"},
		systemdefs.SystemSinge:      {"WoW Action Max"},
		systemdefs.SystemPlugNPlay:  {"XaviXPORT"},
		systemdefs.SystemNintendo64: {"Nintendo 64DD"},
		systemdefs.SystemPSP:        {"Sony PSP Minis"},
		systemdefs.SystemCoCo3:      {"TRS-80 Color Computer"},
		systemdefs.SystemSNES:       {"Nintendo Satellaview"},
		systemdefs.SystemSG1000:     {"Sega SC-3000"},
		systemdefs.SystemPC:         {"Windows 3.X"},
		systemdefs.SystemWindows:    {"Windows", "Windows 3.X"},
		// MAME runs both boards, so their sets sit with the other arcade games.
		systemdefs.SystemArcade: {"Sega System 32", "ZiNc"},
	}
})

// SystemPlatforms returns a copy of the map from Core system to LaunchBox
// platform name. Each platform name appears once.
func SystemPlatforms() map[string]string {
	return maps.Clone(systemPlatforms())
}

// platformsFor lists the LaunchBox platforms a system's games may be listed
// under, its own platform first. An arcade system Core splits out of MAME
// is searched under LaunchBox's single Arcade platform.
func platformsFor(systemID string) []string {
	var out []string
	if p, ok := systemPlatforms()[systemID]; ok {
		out = append(out, p)
	}
	out = append(out, extraPlatforms()[systemID]...)
	if systemID != systemdefs.SystemArcade && arcadenames.IsArcadeSystem(systemID) {
		out = append(out, systemPlatforms()[systemdefs.SystemArcade])
	}
	return out
}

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

package screenscraper

import (
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
)

// systemIDs maps Core system IDs to ScreenScraper system IDs (systemeid), as
// listed by systemesListe.php. Variants that run the same games as another
// system (2-player cores, Genesis Plus) share that system's ID.
var systemIDs = map[string]int{
	// Consoles and handhelds
	systemdefs.System3DO:                 29,
	systemdefs.System3DS:                 17,
	systemdefs.SystemAdventureVision:     78,
	systemdefs.SystemAmigaCD32:           130,
	systemdefs.SystemAmstradGX4000:       87,
	systemdefs.SystemArcadia:             94,
	systemdefs.SystemAstrocade:           44,
	systemdefs.SystemAtari2600:           26,
	systemdefs.SystemAtari5200:           40,
	systemdefs.SystemAtari7800:           41,
	systemdefs.SystemAtariLynx:           28,
	systemdefs.SystemAtariLynx2P:         28,
	systemdefs.SystemAtariXEGS:           43,
	systemdefs.SystemCasioLoopy:          98,
	systemdefs.SystemCasioPV1000:         74,
	systemdefs.SystemCassetteVision:      300,
	systemdefs.SystemCDI:                 133,
	systemdefs.SystemChannelF:            80,
	systemdefs.SystemColecoVision:        48,
	systemdefs.SystemCommodoreCDTV:       129,
	systemdefs.SystemCreatiVision:        241,
	systemdefs.SystemDreamcast:           23,
	systemdefs.SystemFDS:                 106,
	systemdefs.SystemGamate:              266,
	systemdefs.SystemGameboy:             9,
	systemdefs.SystemSuperGameboy:        9,
	systemdefs.SystemSGBMSU1:             9,
	systemdefs.SystemGameboy2P:           9,
	systemdefs.SystemGameboyColor:        10,
	systemdefs.SystemGameCom:             121,
	systemdefs.SystemGameCube:            13,
	systemdefs.SystemGameGear:            21,
	systemdefs.SystemGameGear2P:          21,
	systemdefs.SystemGameMaster:          103,
	systemdefs.SystemGameNWatch:          52,
	systemdefs.SystemGamePocket:          95,
	systemdefs.SystemGBA:                 12,
	systemdefs.SystemGBA2P:               12,
	systemdefs.SystemGenesis:             1,
	systemdefs.SystemGenesisPlus:         1,
	systemdefs.SystemGenesisMSU:          301,
	systemdefs.SystemGP32:                101,
	systemdefs.SystemIntellivision:       115,
	systemdefs.SystemJaguar:              27,
	systemdefs.SystemJaguarCD:            171,
	systemdefs.SystemMasterSystem:        2,
	systemdefs.SystemMegaCD:              20,
	systemdefs.SystemMegaDuck:            90,
	systemdefs.SystemMultivision:         109,
	systemdefs.SystemMyVision:            305,
	systemdefs.SystemNDS:                 15,
	systemdefs.SystemNeoGeoCD:            70,
	systemdefs.SystemNeoGeoPocket:        25,
	systemdefs.SystemNeoGeoPocketColor:   82,
	systemdefs.SystemNES:                 3,
	systemdefs.SystemNGage:               30,
	systemdefs.SystemNintendo64:          14,
	systemdefs.SystemNintendoEReader:     119,
	systemdefs.SystemNintendoSwitch2:     296,
	systemdefs.SystemOdyssey2:            104,
	systemdefs.SystemPCFX:                72,
	systemdefs.SystemPocketChallengeV2:   237,
	systemdefs.SystemPokemonMini:         211,
	systemdefs.SystemPS2:                 58,
	systemdefs.SystemPS3:                 59,
	systemdefs.SystemPS4:                 60,
	systemdefs.SystemPS5:                 284,
	systemdefs.SystemPSP:                 61,
	systemdefs.SystemPSX:                 57,
	systemdefs.SystemSaturn:              22,
	systemdefs.SystemSega32X:             19,
	systemdefs.SystemSegaPico:            250,
	systemdefs.SystemSG1000:              109,
	systemdefs.SystemSNES:                4,
	systemdefs.SystemSNESMSU1:            210,
	systemdefs.SystemSuperACan:           100,
	systemdefs.SystemSuperCassetteVision: 67,
	systemdefs.SystemSufami:              108,
	systemdefs.SystemSuperGrafx:          105,
	systemdefs.SystemSuperVision:         207,
	systemdefs.SystemSwitch:              225,
	systemdefs.SystemTurboGrafx16:        31,
	systemdefs.SystemTurboGrafx16CD:      114,
	systemdefs.SystemUzebox:              216,
	systemdefs.SystemVC4000:              281,
	systemdefs.SystemVectrex:             102,
	systemdefs.SystemVideopacPlus:        104,
	systemdefs.SystemVirtualBoy:          11,
	systemdefs.SystemVita:                62,
	systemdefs.SystemVSmile:              120,
	systemdefs.SystemWii:                 16,
	systemdefs.SystemWiiU:                18,
	systemdefs.SystemWonderSwan:          45,
	systemdefs.SystemWonderSwanColor:     46,
	systemdefs.SystemXbox:                32,
	systemdefs.SystemXbox360:             33,
	systemdefs.SystemXboxOne:             34,

	// Computers
	systemdefs.SystemAcornAtom:      36,
	systemdefs.SystemAcornElectron:  85,
	systemdefs.SystemAliceMC10:      311,
	systemdefs.SystemAmiga:          64,
	systemdefs.SystemAmiga1200:      64,
	systemdefs.SystemAmiga500:       64,
	systemdefs.SystemAmstrad:        65,
	systemdefs.SystemAppleII:        86,
	systemdefs.SystemAppleIIGS:      217,
	systemdefs.SystemArchimedes:     84,
	systemdefs.SystemAtari800:       43,
	systemdefs.SystemAtariST:        42,
	systemdefs.SystemBBCMicro:       37,
	systemdefs.SystemBK0011M:        93,
	systemdefs.SystemC16:            99,
	systemdefs.SystemC64:            66,
	systemdefs.SystemCoCo2:          144,
	systemdefs.SystemCoCo3:          144,
	systemdefs.SystemColecoAdam:     89,
	systemdefs.SystemCommodorePlus4: 99,
	systemdefs.SystemDOS:            135,
	systemdefs.SystemPC:             138,
	systemdefs.SystemPCXT:           135,
	systemdefs.SystemMZ2200:         314,
	systemdefs.SystemMZ2500:         314,
	systemdefs.SystemAamberPegasus:  83,
	systemdefs.SystemDoom:           135,
	systemdefs.SystemDragon32:       91,
	systemdefs.SystemEG2000:         92,
	systemdefs.SystemEXL100:         96,
	systemdefs.SystemFM7:            97,
	systemdefs.SystemFMTowns:        253,
	systemdefs.SystemJupiter:        126,
	systemdefs.SystemLaser:          320,
	systemdefs.SystemLinux:          145,
	systemdefs.SystemLynx48:         88,
	systemdefs.SystemMacOS:          146,
	systemdefs.SystemMacPlus:        146,
	systemdefs.SystemMSX:            113,
	systemdefs.SystemMSX1:           113,
	systemdefs.SystemMSX2:           116,
	systemdefs.SystemMSX2Plus:       117,
	systemdefs.SystemOric:           131,
	systemdefs.SystemP2000T:         287,
	systemdefs.SystemPC88:           221,
	systemdefs.SystemPC98:           208,
	systemdefs.SystemPET2001:        240,
	systemdefs.SystemSAMCoupe:       213,
	systemdefs.SystemSordM5:         323,
	systemdefs.SystemSpectravideo:   218,
	systemdefs.SystemSVI328:         218,
	systemdefs.SystemThomson:        141,
	systemdefs.SystemTI994A:         205,
	systemdefs.SystemTomyTutor:      317,
	systemdefs.SystemVG5000:         261,
	systemdefs.SystemVIC20:          73,
	systemdefs.SystemWindows:        138,
	systemdefs.SystemX1:             220,
	systemdefs.SystemX68000:         79,
	systemdefs.SystemZX81:           77,
	systemdefs.SystemZXSpectrum:     76,

	// Arcade
	systemdefs.SystemArcade: 75,
	// Boards with no entry of their own are MAME sets, as Arcade is.
	systemdefs.SystemDICE:              75,
	systemdefs.SystemIremM72:           75,
	systemdefs.SystemIremM92:           75,
	systemdefs.SystemJalecoMegaSystem1: 75,
	systemdefs.SystemNamcoSystem1:      75,
	systemdefs.SystemPGM:               75,
	systemdefs.SystemPGM2:              75,
	systemdefs.SystemSegaSystem16:      75,
	systemdefs.SystemSegaSystem18:      75,
	systemdefs.SystemTaitoF2:           75,
	systemdefs.SystemAtomiswave:        53,
	systemdefs.SystemCave68000:         47,
	systemdefs.SystemCPS1:              6,
	systemdefs.SystemCPS2:              7,
	systemdefs.SystemCPS3:              8,
	systemdefs.SystemDAPHNE:            49,
	systemdefs.SystemGaelco:            194,
	systemdefs.SystemHikaru:            258,
	systemdefs.SystemModel2:            54,
	systemdefs.SystemModel3:            55,
	systemdefs.SystemNAOMI:             56,
	systemdefs.SystemNAOMI2:            230,
	systemdefs.SystemNamco22:           156,
	systemdefs.SystemNeoGeo:            142,
	systemdefs.SystemNeoGeoAES:         142,
	systemdefs.SystemNeoGeoMVS:         68,
	systemdefs.SystemSegaSTV:           69,
	systemdefs.SystemTaitoTypeX:        112,
	systemdefs.SystemSinge:             170,

	// Other
	systemdefs.SystemAndroid:    63,
	systemdefs.SystemArduboy:    263,
	systemdefs.SystemJ2ME:       302,
	systemdefs.SystemOpenBOR:    214,
	systemdefs.SystemPalmOS:     219,
	systemdefs.SystemPico8:      234,
	systemdefs.SystemScummVM:    123,
	systemdefs.SystemSolarus:    223,
	systemdefs.SystemTamagotchi: 293,
	systemdefs.SystemTIC80:      222,
	systemdefs.SystemWASM4:      262,
	systemdefs.SystemPinball:    198,
	systemdefs.SystemZMachine:   215,
}

// TSConf is left out: its launcher takes a whole SD-card image, which no
// per-game lookup can match. Singe uses 170 (American Laser Games), which
// holds most Singe games, and Pinball uses 198 (Visual Pinball), which holds
// .vpx and .vpt tables.

// TODO: no ScreenScraper system: 1292APVS, AdvancedPICOBeena, AirConsole,
// Altair8800, AmstradNC, AmstradPCW, APF, Apogee, AppleI, AppleIII, AppleLisa,
// ApplePippin, Aquarius, BBCBridgeCompanion, BennuGD, BlackBerryOS,
// BluRayPlayer, C128, CasioPV2000, CBMII, Chip8, CommanderX16, DataRover840,
// Daydream, DigiBlast, DVDPlayer, EDSAC, ElektorTVGamesComputer, Enterprise,
// Evercade, ExidySorcerer, FireTV, Galaksija, GameKing, GameTank, GameWave,
// GearVR, GoogleStadia, HandheldElectronicLCD, Hector, Homelab, HyperScan,
// IntellivisionAmico, Interact, iOS, IQ151, JR100, LaserActive, Leapster,
// LeapsterExplorer, LeapTV, LegacyComputer, LegacyMobileDevice,
// MagnavoxOdyssey, MemotechMTX, MetaQuest2, MetaQuest3, MicroBee, Microvision,
// MUGEN, MultiComp, ND120, NESMusic, NeXT, Nuon, OculusGo, OculusQuest,
// OculusRift, OculusVR, Orao, Ouya, PanasonicJungle, PanasonicM2, PC50XFamily,
// PC6000, PCjr, PDP1, PDP10, PLATO, Playdate, Playdia, PlayStationVR,
// PlayStationVR2, PlugNPlay, PMD85, PocketStation, Polymega, QL, RX78, RZone,
// SBC7, SegaCD32X, SeriesXS, SGIIndy, SNESMusic, Socrates, SparcStation,
// Specialist, SteamVR, StudioII, SuperVision8000, Tandy1000, TapwaveZodiac,
// TatungEinstein, Terebikko, TI89, TK2000, TRS80, TVC, UK101, Vector06C,
// VideoBrain, visionOS, VMU, WebBrowser, WindowsMixedReality, WindowsMobile,
// WindowsPhone, Zeebo, ZXNext.
// Arcade boards with no entry of their own (only 75, MAME, would fit):
// Chihiro, HyperNeoGeo64, Lindbergh, Model1, Namco2X6, Triforce.
// Not games: Application, Audio, Audiobook, DevErr, Groovy, Image, Movie,
// MusicAlbum, MusicArtist, MusicTrack, MusicVideo, PodcastEpisode, PodcastSeries,
// Script, TVEpisode, TVSeason, TVShow, Video.

// SupportedSystems returns the Core system IDs that have a ScreenScraper
// system, sorted.
func SupportedSystems() []string {
	ids := make([]string, 0, len(systemIDs))
	for id := range systemIDs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// ssSystemID returns the ScreenScraper system ID for a Core system ID.
func ssSystemID(coreID string) (int, bool) {
	id, ok := systemIDs[coreID]
	return id, ok
}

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

package hasheous

import (
	"slices"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
)

// platformIDs maps Core system IDs to IGDB platform IDs, used for title
// searches through the Hasheous IGDB proxy. Variants that run the same games
// as another system (2-player cores, MSU-1 and Genesis Plus cores, clones)
// share that system's ID. IGDB files every arcade board's games under one
// Arcade platform, so the boards share it.
var platformIDs = sync.OnceValue(func() map[string]int {
	return map[string]int{
		// Consoles and handhelds
		systemdefs.System1292APVS:            139,
		systemdefs.System3DO:                 50,
		systemdefs.System3DS:                 37,
		systemdefs.SystemAdvancedPICOBeena:   507,
		systemdefs.SystemAmigaCD32:           114,
		systemdefs.SystemAmstradGX4000:       506,
		systemdefs.SystemApplePippin:         476,
		systemdefs.SystemArcadia:             473,
		systemdefs.SystemAstrocade:           91,
		systemdefs.SystemAtari2600:           59,
		systemdefs.SystemAtari5200:           66,
		systemdefs.SystemAtari7800:           60,
		systemdefs.SystemAtariLynx:           61,
		systemdefs.SystemAtariLynx2P:         61,
		systemdefs.SystemAtariXEGS:           65,
		systemdefs.SystemCasioLoopy:          380,
		systemdefs.SystemCassetteVision:      375,
		systemdefs.SystemCDI:                 117,
		systemdefs.SystemChannelF:            127,
		systemdefs.SystemColecoVision:        68,
		systemdefs.SystemCommodoreCDTV:       158,
		systemdefs.SystemDigiBlast:           486,
		systemdefs.SystemDreamcast:           23,
		systemdefs.SystemEvercade:            309,
		systemdefs.SystemFDS:                 51,
		systemdefs.SystemGamate:              378,
		systemdefs.SystemGameboy:             33,
		systemdefs.SystemGameboy2P:           33,
		systemdefs.SystemGameboyColor:        22,
		systemdefs.SystemGameCom:             379,
		systemdefs.SystemGameCube:            21,
		systemdefs.SystemGameGear:            35,
		systemdefs.SystemGameGear2P:          35,
		systemdefs.SystemGameNWatch:          307,
		systemdefs.SystemGBA:                 24,
		systemdefs.SystemGBA2P:               24,
		systemdefs.SystemGearVR:              388,
		systemdefs.SystemGenesis:             29,
		systemdefs.SystemGenesisMSU:          29,
		systemdefs.SystemGenesisPlus:         29,
		systemdefs.SystemHandheldLCD:         411,
		systemdefs.SystemHyperScan:           407,
		systemdefs.SystemIntellivision:       67,
		systemdefs.SystemIntellivisionAmico:  382,
		systemdefs.SystemJaguar:              62,
		systemdefs.SystemJaguarCD:            410,
		systemdefs.SystemLaserActive:         487,
		systemdefs.SystemLeapster:            412,
		systemdefs.SystemLeapsterExplorer:    413,
		systemdefs.SystemLeapTV:              414,
		systemdefs.SystemMagnavoxOdyssey:     88,
		systemdefs.SystemMasterSystem:        64,
		systemdefs.SystemMegaCD:              78,
		systemdefs.SystemMegaDuck:            408,
		systemdefs.SystemMetaQuest2:          386,
		systemdefs.SystemMetaQuest3:          471,
		systemdefs.SystemMicrovision:         89,
		systemdefs.SystemMultivision:         84,
		systemdefs.SystemNDS:                 20,
		systemdefs.SystemNeoGeoCD:            136,
		systemdefs.SystemNeoGeoPocket:        119,
		systemdefs.SystemSufami:              58,
		systemdefs.SystemNeoGeoPocketColor:   120,
		systemdefs.SystemNES:                 18,
		systemdefs.SystemNGage:               42,
		systemdefs.SystemNintendo64:          4,
		systemdefs.SystemNintendoEReader:     510,
		systemdefs.SystemNintendoSwitch2:     508,
		systemdefs.SystemNuon:                122,
		systemdefs.SystemOculusGo:            387,
		systemdefs.SystemOculusQuest:         384,
		systemdefs.SystemOculusRift:          385,
		systemdefs.SystemOdyssey2:            133,
		systemdefs.SystemOuya:                72,
		systemdefs.SystemPanasonicJungle:     477,
		systemdefs.SystemPanasonicM2:         478,
		systemdefs.SystemPC50XFamily:         142,
		systemdefs.SystemPCFX:                274,
		systemdefs.SystemPlaydate:            381,
		systemdefs.SystemPlaydia:             308,
		systemdefs.SystemPlayStationVR:       165,
		systemdefs.SystemPlayStationVR2:      390,
		systemdefs.SystemPocketStation:       441,
		systemdefs.SystemPokemonMini:         166,
		systemdefs.SystemPolymega:            509,
		systemdefs.SystemPS2:                 8,
		systemdefs.SystemPS3:                 9,
		systemdefs.SystemPS4:                 48,
		systemdefs.SystemPS5:                 167,
		systemdefs.SystemPSP:                 38,
		systemdefs.SystemPSX:                 7,
		systemdefs.SystemRZone:               475,
		systemdefs.SystemSaturn:              32,
		systemdefs.SystemSega32X:             30,
		systemdefs.SystemSegaCD32X:           482,
		systemdefs.SystemSegaPico:            339,
		systemdefs.SystemSeriesXS:            169,
		systemdefs.SystemSG1000:              84,
		systemdefs.SystemSGBMSU1:             33,
		systemdefs.SystemSNES:                19,
		systemdefs.SystemSNESMSU1:            19,
		systemdefs.SystemSuperACan:           480,
		systemdefs.SystemSuperCassetteVision: 376,
		systemdefs.SystemSuperGameboy:        33,
		systemdefs.SystemSuperGrafx:          128,
		systemdefs.SystemSuperVision:         415,
		systemdefs.SystemSwitch:              130,
		systemdefs.SystemTapwaveZodiac:       44,
		systemdefs.SystemTerebikko:           479,
		systemdefs.SystemTurboGrafx16:        86,
		systemdefs.SystemTurboGrafx16CD:      150,
		systemdefs.SystemUzebox:              504,
		systemdefs.SystemVC4000:              138,
		systemdefs.SystemVectrex:             70,
		systemdefs.SystemVideopacPlus:        133,
		systemdefs.SystemVirtualBoy:          87,
		systemdefs.SystemVita:                46,
		systemdefs.SystemVMU:                 440,
		systemdefs.SystemVSmile:              439,
		systemdefs.SystemWii:                 5,
		systemdefs.SystemWiiU:                41,
		systemdefs.SystemWonderSwan:          57,
		systemdefs.SystemWonderSwanColor:     123,
		systemdefs.SystemXbox:                11,
		systemdefs.SystemXbox360:             12,
		systemdefs.SystemXboxOne:             49,
		systemdefs.SystemZeebo:               240,

		// Computers
		systemdefs.SystemAcornElectron:          134,
		systemdefs.SystemAmiga:                  16,
		systemdefs.SystemAmiga1200:              16,
		systemdefs.SystemAmiga500:               16,
		systemdefs.SystemAmstrad:                25,
		systemdefs.SystemAmstradPCW:             154,
		systemdefs.SystemAppleII:                75,
		systemdefs.SystemAppleIIGS:              115,
		systemdefs.SystemArchimedes:             116,
		systemdefs.SystemAtari800:               65,
		systemdefs.SystemAtariST:                63,
		systemdefs.SystemBBCMicro:               69,
		systemdefs.SystemC128:                   15,
		systemdefs.SystemC16:                    93,
		systemdefs.SystemC64:                    15,
		systemdefs.SystemCoCo2:                  151,
		systemdefs.SystemCoCo3:                  151,
		systemdefs.SystemCommodorePlus4:         94,
		systemdefs.SystemDOS:                    13,
		systemdefs.SystemPC:                     6,
		systemdefs.SystemPCXT:                   13,
		systemdefs.SystemThomson:                156,
		systemdefs.SystemExidySorcerer:          236,
		systemdefs.SystemDoom:                   13,
		systemdefs.SystemDragon32:               153,
		systemdefs.SystemEDSAC:                  102,
		systemdefs.SystemElektorTVGamesComputer: 505,
		systemdefs.SystemFM7:                    152,
		systemdefs.SystemFMTowns:                118,
		systemdefs.SystemLegacyComputer:         409,
		systemdefs.SystemLinux:                  3,
		systemdefs.SystemMacOS:                  14,
		systemdefs.SystemMacPlus:                14,
		systemdefs.SystemMSX:                    27,
		systemdefs.SystemMSX1:                   27,
		systemdefs.SystemMSX2:                   53,
		systemdefs.SystemMSX2Plus:               53,
		systemdefs.SystemMZ2200:                 374,
		systemdefs.SystemPC6000:                 157,
		systemdefs.SystemPC88:                   125,
		systemdefs.SystemPC98:                   149,
		systemdefs.SystemPDP1:                   95,
		systemdefs.SystemPDP10:                  96,
		systemdefs.SystemPET2001:                90,
		systemdefs.SystemPLATO:                  110,
		systemdefs.SystemQL:                     406,
		systemdefs.SystemTatungEinstein:         155,
		systemdefs.SystemTI994A:                 129,
		systemdefs.SystemTomyTutor:              481,
		systemdefs.SystemTRS80:                  126,
		systemdefs.SystemVIC20:                  71,
		systemdefs.SystemWindows:                6,
		systemdefs.SystemX1:                     77,
		systemdefs.SystemX68000:                 121,
		systemdefs.SystemZX81:                   373,
		systemdefs.SystemZXSpectrum:             26,

		// Arcade
		systemdefs.SystemArcade:            52,
		systemdefs.SystemAtomiswave:        52,
		systemdefs.SystemCave68000:         52,
		systemdefs.SystemChihiro:           52,
		systemdefs.SystemCPS1:              52,
		systemdefs.SystemCPS2:              52,
		systemdefs.SystemCPS3:              52,
		systemdefs.SystemDAPHNE:            52,
		systemdefs.SystemDICE:              52,
		systemdefs.SystemGaelco:            52,
		systemdefs.SystemHikaru:            52,
		systemdefs.SystemHyperNeoGeo64:     135,
		systemdefs.SystemIremM72:           52,
		systemdefs.SystemIremM92:           52,
		systemdefs.SystemJalecoMegaSystem1: 52,
		systemdefs.SystemLindbergh:         52,
		systemdefs.SystemModel1:            52,
		systemdefs.SystemModel2:            52,
		systemdefs.SystemModel3:            52,
		systemdefs.SystemNamco22:           52,
		systemdefs.SystemNamco2X6:          52,
		systemdefs.SystemNamcoSystem1:      52,
		systemdefs.SystemNAOMI:             52,
		systemdefs.SystemNAOMI2:            52,
		systemdefs.SystemNeoGeo:            80,
		systemdefs.SystemNeoGeoAES:         80,
		systemdefs.SystemNeoGeoMVS:         80,
		systemdefs.SystemTaitoTypeX:        52,
		systemdefs.SystemPGM:               52,
		systemdefs.SystemPGM2:              52,
		systemdefs.SystemSegaSTV:           52,
		systemdefs.SystemSegaSystem16:      52,
		systemdefs.SystemSegaSystem18:      52,
		systemdefs.SystemSinge:             52,
		systemdefs.SystemTaitoF2:           52,
		systemdefs.SystemTriforce:          52,

		// Other
		systemdefs.SystemAirConsole:          389,
		systemdefs.SystemAndroid:             34,
		systemdefs.SystemArduboy:             438,
		systemdefs.SystemBlackBerryOS:        73,
		systemdefs.SystemBluRayPlayer:        239,
		systemdefs.SystemDaydream:            164,
		systemdefs.SystemDVDPlayer:           238,
		systemdefs.SystemFireTV:              132,
		systemdefs.SystemGoogleStadia:        170,
		systemdefs.SystemIOS:                 39,
		systemdefs.SystemLegacyMobile:        55,
		systemdefs.SystemJ2ME:                55,
		systemdefs.SystemOculusVR:            162,
		systemdefs.SystemPalmOS:              417,
		systemdefs.SystemPlugNPlay:           377,
		systemdefs.SystemSteamVR:             163,
		systemdefs.SystemVisionOS:            472,
		systemdefs.SystemWebBrowser:          82,
		systemdefs.SystemWindowsMixedReality: 161,
		systemdefs.SystemWindowsMobile:       405,
		systemdefs.SystemWindowsPhone:        74,

		// Neo Geo games sit under 80 (Neo Geo AES) and Arcade on IGDB, which
		// files Neo Geo MVS only as an engine tag, so every Neo Geo system uses 80.
		// IGDB has no Sufami Turbo platform; its games are under 58 (Super
		// Famicom). 156 (Thomson MO5) is IGDB's only Thomson platform, and 55
		// (Legacy Mobile Device) holds old phone games. TSConf is left out: its
		// launcher takes a whole SD-card image, which no per-game lookup can
		// match. Pinball is left out: IGDB has no pinball platform.
		//
		// TODO: no IGDB platform: AamberPegasus, AcornAtom, AdventureVision,
		// AliceMC10, Altair8800, AmstradNC, APF, Apogee, AppleI, AppleIII,
		// AppleLisa, Aquarius, BBCBridgeCompanion, BennuGD, BK0011M, CasioPV1000,
		// CasioPV2000, CBMII, Chip8, ColecoAdam, CommanderX16, CreatiVision,
		// DataRover840, EG2000, Enterprise, EXL100, Galaksija, GameKing, GameMaster,
		// GamePocket, GameTank, GameWave, GP32, Hector, Homelab, Interact, IQ151,
		// JR100, Jupiter, Laser, Lynx48, MemotechMTX, MicroBee, MUGEN, MultiComp,
		// MyVision, MZ2500, ND120, NeXT, OpenBOR, Orao, Oric, P2000T, PCjr, Pico8,
		// PMD85, PocketChallengeV2, RX78, SAMCoupe, SBC7, ScummVM, SGIIndy,
		// Socrates, Solarus, SordM5, SparcStation, Specialist, Spectravideo,
		// StudioII, SuperVision8000, SVI328, Tamagotchi, Tandy1000, TI89, TIC80,
		// TK2000, TVC, UK101, Vector06C, VG5000, VideoBrain, WASM4, ZMachine,
		// ZXNext.
		// Not games: Application, Audio, Audiobook, DevErr, Groovy, Image, Movie,
		// MusicAlbum, MusicArtist, MusicTrack, MusicVideo, NESMusic, PodcastEpisode,
		// PodcastSeries, Script, SNESMusic, TVEpisode, TVSeason, TVShow, Video.
	}
})

// platformID returns the IGDB platform ID for a Core system ID.
func platformID(system string) (int, bool) {
	id, ok := platformIDs()[system]
	return id, ok
}

// SupportedSystems returns the Core system IDs Hasheous covers, sorted.
func SupportedSystems() []string {
	ids := make([]string, 0, len(platformIDs()))
	for id := range platformIDs() {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

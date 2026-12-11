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

package tags

// This file contains constants for all canonical tag values.
// Use these constants when referring to specific tags in code for type safety.

// Scraper tag values
const (
	TagScraperScraped TagValue = "scraped"
)

// Input tag values
const (
	TagInputJoystick2H            TagValue = "joystick:2h"
	TagInputJoystick2V            TagValue = "joystick:2v"
	TagInputJoystick3             TagValue = "joystick:3"
	TagInputJoystick4             TagValue = "joystick:4"
	TagInputJoystick8             TagValue = "joystick:8"
	TagInputJoystickDouble        TagValue = "joystick:double"
	TagInputJoystickRotary        TagValue = "joystick:rotary"
	TagInputStickTwin             TagValue = "stick:twin"
	TagInputTrackball             TagValue = "trackball"
	TagInputPaddle                TagValue = "paddle"
	TagInputSpinner               TagValue = "spinner"
	TagInputWheel                 TagValue = "wheel"
	TagInputDial                  TagValue = "dial"
	TagInputLightgun              TagValue = "lightgun"
	TagInputOptical               TagValue = "optical"
	TagInputPositional2           TagValue = "positional:2"
	TagInputPositional3           TagValue = "positional:3"
	TagInputPositional4           TagValue = "positional:4"
	TagInputButtons1              TagValue = "buttons:1"
	TagInputButtons2              TagValue = "buttons:2"
	TagInputButtons3              TagValue = "buttons:3"
	TagInputButtons4              TagValue = "buttons:4"
	TagInputButtons5              TagValue = "buttons:5"
	TagInputButtons6              TagValue = "buttons:6"
	TagInputButtons7              TagValue = "buttons:7"
	TagInputButtons8              TagValue = "buttons:8"
	TagInputButtons10             TagValue = "buttons:10"
	TagInputButtons11             TagValue = "buttons:11"
	TagInputButtons12             TagValue = "buttons:12"
	TagInputButtons13             TagValue = "buttons:13"
	TagInputButtons14             TagValue = "buttons:14"
	TagInputButtons15             TagValue = "buttons:15"
	TagInputButtons16             TagValue = "buttons:16"
	TagInputButtons19             TagValue = "buttons:19"
	TagInputButtons20             TagValue = "buttons:20"
	TagInputButtons23             TagValue = "buttons:23"
	TagInputButtons27             TagValue = "buttons:27"
	TagInputButtonsPneumatic      TagValue = "buttons:pneumatic"
	TagInputPedals1               TagValue = "pedals:1"
	TagInputPedals2               TagValue = "pedals:2"
	TagInputPuncher               TagValue = "puncher"
	TagInputMotion                TagValue = "motion"
	TagInputKeyboard              TagValue = "keyboard"
	TagInputKeyboardMahjong       TagValue = "keyboard:mahjong"
	TagInputTouchscreen           TagValue = "touchscreen"
	TagInputTouchscreenResistive  TagValue = "touchscreen:resistive"
	TagInputTouchscreenCapacitive TagValue = "touchscreen:capacitive"
	TagInputAccelerometer         TagValue = "accelerometer"
	TagInputButtons               TagValue = "buttons"
	TagInputButtons9              TagValue = "buttons:9"
	TagInputDDRPad                TagValue = "ddrpad"
	TagInputHRM                   TagValue = "hrm"
	TagInputJoystick              TagValue = "joystick"
	TagInputPedals                TagValue = "pedals"
	TagInputPedals3               TagValue = "pedals:3"
	TagInputPositional            TagValue = "positional"
	TagInputPuncher6              TagValue = "puncher:6"
	TagInputPuncher7              TagValue = "puncher:7"
	TagInputStick                 TagValue = "stick"
	// TagInputJoystick16 is MAME's 16-way: any combination of directions,
	// opposite ones included, as dance pads and the separate direction
	// buttons of LCD handhelds allow.
	TagInputJoystick16       TagValue = "joystick:16"
	TagInputJoystick5        TagValue = "joystick:5" // half 8-way
	TagInputJoystickTriple   TagValue = "joystick:triple"
	TagInputMouse            TagValue = "mouse"
	TagInputKeypad           TagValue = "keypad"
	TagInputKeyboardHanafuda TagValue = "keyboard:hanafuda"
	TagInputKeyboardGambling TagValue = "keyboard:gambling"
)

// Players tag values
const (
	TagPlayers1    TagValue = "1"
	TagPlayers2    TagValue = "2"
	TagPlayers3    TagValue = "3"
	TagPlayers4    TagValue = "4"
	TagPlayers5    TagValue = "5"
	TagPlayers6    TagValue = "6"
	TagPlayers7    TagValue = "7"
	TagPlayers8    TagValue = "8"
	TagPlayers9    TagValue = "9"
	TagPlayers10   TagValue = "10"
	TagPlayers12   TagValue = "12"
	TagPlayers16   TagValue = "16"
	TagPlayers32   TagValue = "32"
	TagPlayers64   TagValue = "64"
	TagPlayersMMO  TagValue = "mmo"
	TagPlayersVS   TagValue = "vs"
	TagPlayersCoop TagValue = "coop"
	TagPlayersAlt  TagValue = "alt"
	// Simultaneous play, as distinct from alternating turns
	TagPlayersSimultaneous TagValue = "simultaneous"
	// Several players on one screen split into views
	TagPlayersSplitscreen TagValue = "splitscreen"
)

// Game genre tag values
const (
	TagGameGenreAction                  TagValue = "action"
	TagGameGenreActionPlatformer        TagValue = "action:platformer"
	TagGameGenreActionMaze              TagValue = "action:maze"
	TagGameGenreActionBlockbreaker      TagValue = "action:blockbreaker"
	TagGameGenreActionRunAndGun         TagValue = "action:runandgun"
	TagGameGenreActionHackAndSlash      TagValue = "action:hackandslash"
	TagGameGenreActionMetroidvania      TagValue = "action:metroidvania"
	TagGameGenreActionRoguelite         TagValue = "action:roguelite"
	TagGameGenreAdventure               TagValue = "adventure"
	TagGameGenreArcade                  TagValue = "arcade"
	TagGameGenreAdventurePointClick     TagValue = "adventure:pointandclick"
	TagGameGenreAdventureVisualNovel    TagValue = "adventure:visualnovel"
	TagGameGenreAdventureSurvivalHorror TagValue = "adventure:survivalhorror"
	TagGameGenreAdventureText           TagValue = "adventure:text"
	TagGameGenreBoard                   TagValue = "board"
	TagGameGenreBoardCards              TagValue = "board:cards"
	TagGameGenreBoardHanafuda           TagValue = "board:hanafuda"
	TagGameGenreBoardChess              TagValue = "board:chess"
	TagGameGenreBoardShougi             TagValue = "board:shougi"
	TagGameGenreBoardGo                 TagValue = "board:go"
	TagGameGenreBoardMahjong            TagValue = "board:mahjong"
	TagGameGenreBoardReversi            TagValue = "board:reversi"
	TagGameGenreBoardOthello            TagValue = "board:othello"
	TagGameGenreBoardBackgammon         TagValue = "board:backgammon"
	TagGameGenreBoardParty              TagValue = "board:party"
	TagGameGenreBoardJankenpon          TagValue = "board:jankenpon"
	TagGameGenreBrawler                 TagValue = "brawler"
	TagGameGenreFighting                TagValue = "fighting"
	TagGameGenreFightingMelee           TagValue = "fighting:melee"
	TagGameGenreMinigames               TagValue = "minigames"
	TagGameGenreParlor                  TagValue = "parlor"
	TagGameGenreParlorPinball           TagValue = "parlor:pinball"
	TagGameGenreParlorJackpot           TagValue = "parlor:jackpot"
	TagGameGenreParlorPachinko          TagValue = "parlor:pachinko"
	TagGameGenreParlorDarts             TagValue = "parlor:darts"
	TagGameGenreParlorBowling           TagValue = "parlor:bowling"
	TagGameGenreParlorBilliards         TagValue = "parlor:billiards"
	TagGameGenreParlorMogurataiji       TagValue = "parlor:mogurataiji"
	TagGameGenreParlorKiddieride        TagValue = "parlor:kiddieride"
	TagGameGenreParlorMechanical        TagValue = "parlor:mechanical"
	TagGameGenreQuiz                    TagValue = "quiz"
	TagGameGenreRacing                  TagValue = "racing"
	TagGameGenreRacingCombat            TagValue = "racing:combat"
	TagGameGenreRacingDriving           TagValue = "racing:driving"
	TagGameGenreRPG                     TagValue = "rpg"
	TagGameGenreRPGAction               TagValue = "rpg:a"
	TagGameGenreRPGJapanese             TagValue = "rpg:j"
	TagGameGenreRPGStrategy             TagValue = "rpg:s"
	TagGameGenreRPGDungeonCrawler       TagValue = "rpg:dungeoncrawler"
	TagGameGenreRPGMMO                  TagValue = "rpg:mmo"
	TagGameGenreRhythm                  TagValue = "rhythm"
	TagGameGenreRhythmKaraoke           TagValue = "rhythm:karaoke"
	TagGameGenreRhythmDance             TagValue = "rhythm:dance"
	TagGameGenreShmup                   TagValue = "shmup"
	TagGameGenreShmupHorizontal         TagValue = "shmup:h"
	TagGameGenreShmupVertical           TagValue = "shmup:v"
	TagGameGenreShmupIsometric          TagValue = "shmup:i"
	TagGameGenreShmupDanmaku            TagValue = "shmup:danmaku"
	TagGameGenreShooting                TagValue = "shooting"
	TagGameGenreShootingGallery         TagValue = "shooting:gallery"
	TagGameGenreShootingRail            TagValue = "shooting:rail"
	TagGameGenreShootingFPS             TagValue = "shooting:fps"
	TagGameGenreShootingTPS             TagValue = "shooting:tps"
	TagGameGenreShootingBattleRoyale    TagValue = "shooting:battleroyale"
	TagGameGenrePuzzle                  TagValue = "puzzle"
	TagGameGenrePuzzleDrop              TagValue = "puzzle:drop"
	TagGameGenrePuzzleMind              TagValue = "puzzle:mind"
	TagGameGenreSim                     TagValue = "sim"
	TagGameGenreSimStrategy             TagValue = "sim:strategy"
	TagGameGenreSimCardgame             TagValue = "sim:cardgame"
	TagGameGenreSimFlight               TagValue = "sim:flight"
	TagGameGenreSimTrain                TagValue = "sim:train"
	TagGameGenreSimDate                 TagValue = "sim:date"
	TagGameGenreSimOtome                TagValue = "sim:otome"
	TagGameGenreSimLife                 TagValue = "sim:life"
	TagGameGenreSimFarm                 TagValue = "sim:farm"
	TagGameGenreSimPet                  TagValue = "sim:pet"
	TagGameGenreSimFishing              TagValue = "sim:fishing"
	TagGameGenreSimGod                  TagValue = "sim:god"
	TagGameGenreSimDerby                TagValue = "sim:derby"
	TagGameGenreSimBuilding             TagValue = "sim:building"
	TagGameGenreSimCooking              TagValue = "sim:cooking"
	TagGameGenreSports                  TagValue = "sports"
	TagGameGenreSportsSoccer            TagValue = "sports:soccer"
	TagGameGenreSportsBasketball        TagValue = "sports:basketball"
	TagGameGenreSportsBaseball          TagValue = "sports:baseball"
	TagGameGenreSportsVolleyball        TagValue = "sports:volleyball"
	TagGameGenreSportsRugby             TagValue = "sports:rugby"
	TagGameGenreSportsFootball          TagValue = "sports:football"
	TagGameGenreSportsDodgeball         TagValue = "sports:dodgeball"
	TagGameGenreSportsHockey            TagValue = "sports:hockey"
	TagGameGenreSportsSkiing            TagValue = "sports:skiing"
	TagGameGenreSportsSkateboarding     TagValue = "sports:skateboarding"
	TagGameGenreSportsSnowboarding      TagValue = "sports:snowboarding"
	TagGameGenreSportsTennis            TagValue = "sports:tennis"
	TagGameGenreSportsPingpong          TagValue = "sports:pingpong"
	TagGameGenreSportsPaddle            TagValue = "sports:paddle"
	TagGameGenreSportsSquash            TagValue = "sports:squash"
	TagGameGenreSportsBadminton         TagValue = "sports:badminton"
	TagGameGenreSportsFlyingdisc        TagValue = "sports:flyingdisc"
	TagGameGenreSportsCycling           TagValue = "sports:cycling"
	TagGameGenreSportsFormula1          TagValue = "sports:formula1"
	TagGameGenreSportsRally             TagValue = "sports:rally"
	TagGameGenreSportsNascar            TagValue = "sports:nascar"
	TagGameGenreSportsMotoGP            TagValue = "sports:motogp"
	TagGameGenreSportsMotocross         TagValue = "sports:motocross"
	TagGameGenreSportsKarting           TagValue = "sports:karting"
	TagGameGenreSportsJetski            TagValue = "sports:jetski"
	TagGameGenreSportsGolf              TagValue = "sports:golf"
	TagGameGenreSportsCricket           TagValue = "sports:cricket"
	TagGameGenreSportsBoxing            TagValue = "sports:boxing"
	TagGameGenreSportsKickboxing        TagValue = "sports:kickboxing"
	TagGameGenreSportsWrestling         TagValue = "sports:wrestling"
	TagGameGenreSportsSumo              TagValue = "sports:sumo"
	TagGameGenreSportsKarate            TagValue = "sports:karate"
	TagGameGenreSportsJudo              TagValue = "sports:judo"
	TagGameGenreSportsKendo             TagValue = "sports:kendo"
	TagGameGenreSportsTaekwondo         TagValue = "sports:taekwondo"
	TagGameGenreSportsMMA               TagValue = "sports:mma"
	TagGameGenreSportsDecathlon         TagValue = "sports:decathlon"
	TagGameGenreSportsRunning           TagValue = "sports:running"
	TagGameGenreSportsArchery           TagValue = "sports:archery"
	TagGameGenreSportsSwimming          TagValue = "sports:swimming"
	TagGameGenreSportsRowing            TagValue = "sports:rowing"
	TagGameGenreSportsKayak             TagValue = "sports:kayak"
	TagGameGenreSportsSurf              TagValue = "sports:surf"
	TagGameGenreNotAGame                TagValue = "notagame"
	TagGameGenreNotAGameEducational     TagValue = "notagame:educational"
	TagGameGenreNotAGameDrawing         TagValue = "notagame:drawing"
	TagGameGenreNotAGamePopcorn         TagValue = "notagame:popcorn"
	TagGameGenreNotAGamePurikura        TagValue = "notagame:purikura"
	TagGameGenreNotAGameRedemption      TagValue = "notagame:redemption"
	TagGameGenreNotAGameMedia           TagValue = "notagame:media"
	TagGameGenreNotAGameMagazine        TagValue = "notagame:magazine"
	TagGameGenreNotAGameApplication     TagValue = "notagame:application"
	TagGameGenreNotAGameTest            TagValue = "notagame:test"
	TagGameGenreNotAGameSDK             TagValue = "notagame:sdk"
	TagGameGenreNotAGameSlideshow       TagValue = "notagame:slideshow"
	TagGameGenreNotAGameSound           TagValue = "notagame:sound"
	TagGameGenreSimManagement           TagValue = "sim:management"
	TagGameGenreSportsRoller            TagValue = "sports:roller"
	TagGameGenreParlorCasino            TagValue = "parlor:casino"
	TagGameGenreSimVehicle              TagValue = "sim:vehicle"
	TagGameGenreBoardCheckers           TagValue = "board:checkers"
	TagGameGenreBoardXiangqi            TagValue = "board:xiangqi"
	TagGameGenreBoardRenju              TagValue = "board:renju"
	TagGameGenreBoardBingo              TagValue = "board:bingo"
	TagGameGenreNotAGameDemoscene       TagValue = "notagame:demoscene"
)

// Save tag values
const (
	TagSaveBackup   TagValue = "backup"
	TagSavePassword TagValue = "password"
)

// Region tag values
const (
	TagRegionWorld       TagValue = "world"
	TagRegionUS          TagValue = "us"
	TagRegionEU          TagValue = "eu"
	TagRegionJP          TagValue = "jp"
	TagRegionAsia        TagValue = "asia"
	TagRegionAU          TagValue = "au"
	TagRegionBR          TagValue = "br"
	TagRegionCA          TagValue = "ca"
	TagRegionCN          TagValue = "cn"
	TagRegionFR          TagValue = "fr"
	TagRegionDE          TagValue = "de"
	TagRegionHK          TagValue = "hk"
	TagRegionIT          TagValue = "it"
	TagRegionKR          TagValue = "kr"
	TagRegionNL          TagValue = "nl"
	TagRegionES          TagValue = "es"
	TagRegionSE          TagValue = "se"
	TagRegionPL          TagValue = "pl"
	TagRegionFI          TagValue = "fi"
	TagRegionDK          TagValue = "dk"
	TagRegionPT          TagValue = "pt"
	TagRegionNO          TagValue = "no"
	TagRegionScandinavia TagValue = "scandinavia"
	// TOSEC regions
	TagRegionAE TagValue = "ae"
	TagRegionAL TagValue = "al"
	TagRegionAS TagValue = "as"
	TagRegionAT TagValue = "at"
	TagRegionBA TagValue = "ba"
	TagRegionBE TagValue = "be"
	TagRegionBG TagValue = "bg"
	TagRegionCH TagValue = "ch"
	TagRegionCL TagValue = "cl"
	TagRegionCS TagValue = "cs"
	TagRegionCY TagValue = "cy"
	TagRegionCZ TagValue = "cz"
	TagRegionEE TagValue = "ee"
	TagRegionEG TagValue = "eg"
	TagRegionGB TagValue = "gb"
	TagRegionGR TagValue = "gr"
	TagRegionHR TagValue = "hr"
	TagRegionHU TagValue = "hu"
	TagRegionID TagValue = "id"
	TagRegionIE TagValue = "ie"
	TagRegionIL TagValue = "il"
	TagRegionIN TagValue = "in"
	TagRegionIR TagValue = "ir"
	TagRegionIS TagValue = "is"
	TagRegionJO TagValue = "jo"
	TagRegionLT TagValue = "lt"
	TagRegionLU TagValue = "lu"
	TagRegionLV TagValue = "lv"
	TagRegionAR TagValue = "ar"
	TagRegionMN TagValue = "mn"
	TagRegionMX TagValue = "mx"
	TagRegionMY TagValue = "my"
	TagRegionNP TagValue = "np"
	TagRegionNZ TagValue = "nz"
	TagRegionOM TagValue = "om"
	TagRegionPE TagValue = "pe"
	TagRegionPH TagValue = "ph"
	TagRegionQA TagValue = "qa"
	TagRegionRO TagValue = "ro"
	TagRegionRU TagValue = "ru"
	TagRegionSG TagValue = "sg"
	TagRegionSI TagValue = "si"
	TagRegionSK TagValue = "sk"
	TagRegionTH TagValue = "th"
	TagRegionTR TagValue = "tr"
	TagRegionTW TagValue = "tw"
	TagRegionVN TagValue = "vn"
	TagRegionYU TagValue = "yu"
	TagRegionZA TagValue = "za"
)

// Language tag values
const (
	TagLangEN TagValue = "en"
	TagLangES TagValue = "es"
	TagLangFR TagValue = "fr"
	TagLangPT TagValue = "pt"
	TagLangDE TagValue = "de"
	TagLangIT TagValue = "it"
	TagLangSV TagValue = "sv"
	TagLangNL TagValue = "nl"
	TagLangDA TagValue = "da"
	TagLangNO TagValue = "no"
	TagLangFI TagValue = "fi"
	TagLangCS TagValue = "cs"
	TagLangSL TagValue = "sl"
	TagLangRU TagValue = "ru"
	TagLangPL TagValue = "pl"
	TagLangJA TagValue = "ja"
	TagLangZH TagValue = "zh"
	TagLangCH TagValue = "ch"
	TagLangKO TagValue = "ko"
	TagLangAR TagValue = "ar"
	TagLangBG TagValue = "bg"
	TagLangBS TagValue = "bs"
	TagLangCA TagValue = "ca"
	TagLangCY TagValue = "cy"
	TagLangEL TagValue = "el"
	TagLangEO TagValue = "eo"
	TagLangET TagValue = "et"
	TagLangFA TagValue = "fa"
	TagLangGA TagValue = "ga"
	TagLangGU TagValue = "gu"
	TagLangHE TagValue = "he"
	TagLangHI TagValue = "hi"
	TagLangHR TagValue = "hr"
	TagLangHU TagValue = "hu"
	TagLangIS TagValue = "is"
	TagLangLT TagValue = "lt"
	TagLangLV TagValue = "lv"
	TagLangMS TagValue = "ms"
	TagLangRO TagValue = "ro"
	TagLangSK TagValue = "sk"
	TagLangSQ TagValue = "sq"
	TagLangSR TagValue = "sr"
	TagLangTH TagValue = "th"
	TagLangTR TagValue = "tr"
	TagLangUR TagValue = "ur"
	TagLangVI TagValue = "vi"
	TagLangYI TagValue = "yi"
)

// Video tag values
const (
	TagVideoNTSC    TagValue = "ntsc"
	TagVideoPAL     TagValue = "pal"
	TagVideoPAL60   TagValue = "pal-60"
	TagVideoNTSCPAL TagValue = "ntsc-pal"
	TagVideoPALNTSC TagValue = "pal-ntsc"
	TagVideoCGA     TagValue = "cga"
	TagVideoEGA     TagValue = "ega"
	TagVideoHGC     TagValue = "hgc"
	TagVideoMCGA    TagValue = "mcga"
	TagVideoMDA     TagValue = "mda"
	TagVideoSVGA    TagValue = "svga"
	TagVideoVGA     TagValue = "vga"
	TagVideoXGA     TagValue = "xga"
	// Arcade monitor scan rates, from the MiSTer arcade catalog
	TagVideo15KHz TagValue = "15khz"
	TagVideo31KHz TagValue = "31khz"
)

// Media tag values
const (
	TagMediaDisc  TagValue = "disc"
	TagMediaDisk  TagValue = "disk"
	TagMediaFile  TagValue = "file"
	TagMediaPart  TagValue = "part"
	TagMediaSide  TagValue = "side"
	TagMediaSideA TagValue = "side-a"
	TagMediaSideB TagValue = "side-b"
	TagMediaSideC TagValue = "side-c"
	TagMediaSideD TagValue = "side-d"
	TagMediaTape  TagValue = "tape"
)

// Revision tag values
const (
	TagRev1 TagValue = "1"
	TagRev2 TagValue = "2"
	TagRev3 TagValue = "3"
	TagRev4 TagValue = "4"
	TagRev5 TagValue = "5"
	TagRevA TagValue = "a"
	TagRevB TagValue = "b"
	TagRevC TagValue = "c"
	TagRevD TagValue = "d"
	TagRevE TagValue = "e"
	TagRevF TagValue = "f"
	TagRevG TagValue = "g"
)

// Unfinished tag values
const (
	TagUnfinishedAlpha       TagValue = "alpha"
	TagUnfinishedBeta        TagValue = "beta"
	TagUnfinishedBeta1       TagValue = "beta:1"
	TagUnfinishedBeta2       TagValue = "beta:2"
	TagUnfinishedBeta3       TagValue = "beta:3"
	TagUnfinishedBeta4       TagValue = "beta:4"
	TagUnfinishedBeta5       TagValue = "beta:5"
	TagUnfinishedProto       TagValue = "proto"
	TagUnfinishedProto1      TagValue = "proto:1"
	TagUnfinishedProto2      TagValue = "proto:2"
	TagUnfinishedProto3      TagValue = "proto:3"
	TagUnfinishedProto4      TagValue = "proto:4"
	TagUnfinishedDemo        TagValue = "demo"
	TagUnfinishedDemo1       TagValue = "demo:1"
	TagUnfinishedDemo2       TagValue = "demo:2"
	TagUnfinishedDemoAuto    TagValue = "demo:auto"
	TagUnfinishedDemoKiosk   TagValue = "demo:kiosk"
	TagUnfinishedSample      TagValue = "sample"
	TagUnfinishedDebug       TagValue = "debug"
	TagUnfinishedCompetition TagValue = "competition"
	TagUnfinishedPreview     TagValue = "preview"
	TagUnfinishedPrerelease  TagValue = "prerelease"
	TagUnfinishedFinal       TagValue = "final"
	TagUnfinishedWIP         TagValue = "wip"
)

// Unlicensed tag values
const (
	TagUnlicensed               TagValue = "unlicensed"
	TagUnlicensedBootleg        TagValue = "bootleg"
	TagUnlicensedHack           TagValue = "hack"
	TagUnlicensedClone          TagValue = "clone"
	TagUnlicensedPirate         TagValue = "pirate"
	TagUnlicensedTranslation    TagValue = "translation"
	TagUnlicensedTranslationOld TagValue = "translation:old"
	TagUnlicensedAftermarket    TagValue = "aftermarket"
)

// Release tag values
const (
	TagReleaseHomebrew     TagValue = "homebrew"
	TagReleaseUnreleased   TagValue = "unreleased"
	TagReleasePublicDomain TagValue = "public-domain"
	TagReleaseReissue      TagValue = "reissue"
	TagReleaseClassics     TagValue = "classics"
	TagReleasePromo        TagValue = "promo"
	TagReleaseNotForResale TagValue = "not-for-resale"
	TagReleaseKiosk        TagValue = "kiosk"
	TagReleaseIndie        TagValue = "indie"
	TagReleaseEarlyAccess  TagValue = "early-access"
)

// Dump tag values
const (
	TagDumpCracked    TagValue = "cracked"
	TagDumpFixed      TagValue = "fixed"
	TagDumpHacked     TagValue = "hacked"
	TagDumpModified   TagValue = "modified"
	TagDumpPirated    TagValue = "pirated"
	TagDumpTrained    TagValue = "trained"
	TagDumpTranslated TagValue = "translated"
	TagDumpOverdump   TagValue = "overdump"
	TagDumpUnderdump  TagValue = "underdump"
	TagDumpVirus      TagValue = "virus"
	TagDumpBad        TagValue = "bad"
	TagDumpAlternate  TagValue = "alternate"
	TagDumpVerified   TagValue = "verified"
)

// Copyright tag values
const (
	TagCopyrightCW  TagValue = "cw"
	TagCopyrightCWR TagValue = "cw-r"
	TagCopyrightFW  TagValue = "fw"
	TagCopyrightGW  TagValue = "gw"
	TagCopyrightGWR TagValue = "gw-r"
	TagCopyrightLW  TagValue = "lw"
	TagCopyrightPD  TagValue = "pd"
	TagCopyrightSW  TagValue = "sw"
	TagCopyrightSWR TagValue = "sw-r"
)

// Addon tag values - External peripherals and add-ons
const (
	// Peripherals
	TagAddonPeripheralMegaCD     TagValue = "peripheral:megacd"
	TagAddonPeripheralSuper32X   TagValue = "peripheral:super32x"
	TagAddonPeripheralDisksystem TagValue = "peripheral:disksystem"
	TagAddonPeripheralSufami     TagValue = "peripheral:sufami"
	TagAddonPeripheral64DD       TagValue = "peripheral:64dd"
	TagAddonPeripheralCDROMROM   TagValue = "peripheral:cdromrom"

	// Controllers
	TagAddonControllerBikehandle       TagValue = "controller:bikehandle"
	TagAddonControllerPaddlecontrol    TagValue = "controller:paddlecontrol"
	TagAddonControllerSportspad        TagValue = "controller:sportspad"
	TagAddonController6Button          TagValue = "controller:6button"
	TagAddonControllerActivator        TagValue = "controller:activator"
	TagAddonController3DPad            TagValue = "controller:3dpad"
	TagAddonControllerMissionstick     TagValue = "controller:missionstick"
	TagAddonControllerTwinstick        TagValue = "controller:twinstick"
	TagAddonControllerArcaderacer      TagValue = "controller:arcaderacer"
	TagAddonControllerXE1AP            TagValue = "controller:xe1ap"
	TagAddonControllerAvenuepad3       TagValue = "controller:avenuepad3"
	TagAddonControllerAvenuepad6       TagValue = "controller:avenuepad6"
	TagAddonController10Key            TagValue = "controller:10key"
	TagAddonControllerSBOM             TagValue = "controller:sbom"
	TagAddonControllerArkanoid         TagValue = "controller:arkanoid"
	TagAddonControllerFamilytrainerA   TagValue = "controller:familytrainera"
	TagAddonControllerFamilytrainerB   TagValue = "controller:familytrainerb"
	TagAddonControllerReeladapter      TagValue = "controller:reeladapter"
	TagAddonControllerPowerglove       TagValue = "controller:powerglove"
	TagAddonControllerMahjong          TagValue = "controller:mahjong"
	TagAddonControllerHypershot        TagValue = "controller:hypershot"
	TagAddonControllerDDR              TagValue = "controller:ddr"
	TagAddonControllerTaikanfamicom    TagValue = "controller:taikanfamicom"
	TagAddonControllerHardwarebike     TagValue = "controller:hardwarebike"
	TagAddonControllerPachinko         TagValue = "controller:pachinko"
	TagAddonControllerHissatsupachinko TagValue = "controller:hissatsupachinko"
	TagAddonControllerPashislot        TagValue = "controller:pashislot"
	TagAddonControllerSankyoff         TagValue = "controller:sankyoff"
	TagAddonControllerHoritrack        TagValue = "controller:horitrack"
	TagAddonControllerUforce           TagValue = "controller:uforce"
	TagAddonControllerSmash            TagValue = "controller:smash"
	TagAddonControllerDenshadego       TagValue = "controller:denshadego"
	TagAddonControllerComputrainer     TagValue = "controller:computrainer"
	TagAddonControllerLifefitness      TagValue = "controller:lifefitness"
	TagAddonControllerTaptapmat        TagValue = "controller:taptapmat"
	TagAddonControllerTeevgolf         TagValue = "controller:teevgolf"
	TagAddonControllerLasabirdie       TagValue = "controller:lasabirdie"
	TagAddonControllerGrip             TagValue = "controller:grip"
	TagAddonControllerTsurikon64       TagValue = "controller:tsurikon64"
	TagAddonControllerPartytap         TagValue = "controller:partytap"
	TagAddonControllerClimberstick     TagValue = "controller:climberstick"
	TagAddonControllerJuujikeycover    TagValue = "controller:juujikeycover"
	TagAddonControllerDDRGB            TagValue = "controller:ddrgb"
	TagAddonControllerFullchanger      TagValue = "controller:fullchanger"

	// Light guns
	TagAddonLightgunLightphaser     TagValue = "lightgun:lightphaser"
	TagAddonLightgunMenacer         TagValue = "lightgun:menacer"
	TagAddonLightgunVirtuagun       TagValue = "lightgun:virtuagun"
	TagAddonLightgunZapper          TagValue = "lightgun:zapper"
	TagAddonLightgunSuperscope      TagValue = "lightgun:superscope"
	TagAddonLightgunJustifier       TagValue = "lightgun:justifier"
	TagAddonLightgunLaserscope      TagValue = "lightgun:laserscope"
	TagAddonLightgunBandaihypershot TagValue = "lightgun:bandaihypershot"
	TagAddonLightgunGamegun         TagValue = "lightgun:gamegun"
	TagAddonLightgunAP74            TagValue = "lightgun:ap74"

	// Mouse
	TagAddonMouseMD     TagValue = "mouse:md"
	TagAddonMouseSaturn TagValue = "mouse:saturn"
	TagAddonMouseSFC    TagValue = "mouse:sfc"
	TagAddonMousePCE    TagValue = "mouse:pce"
	TagAddonMousePCFX   TagValue = "mouse:pcfx"
	TagAddonMouseN64    TagValue = "mouse:n64"

	// Keyboard
	TagAddonKeyboardSaturn  TagValue = "keyboard:saturn"
	TagAddonKeyboardFC      TagValue = "keyboard:fc"
	TagAddonKeyboardN64     TagValue = "keyboard:n64"
	TagAddonKeyboardWorkboy TagValue = "keyboard:workboy"

	// Multitap
	TagAddonMultitapSegatap         TagValue = "multitap:segatap"
	TagAddonMultitap6Player         TagValue = "multitap:6player"
	TagAddonMultitap4PlayersAdaptor TagValue = "multitap:4playersadaptor"
	TagAddonMultitapSuper           TagValue = "multitap:super"
	TagAddonMultitapPCE             TagValue = "multitap:pce"
	TagAddonMultitap4WayPlay        TagValue = "multitap:4wayplay"

	// Link cables
	TagAddonLinkTaisencable       TagValue = "link:taisencable"
	TagAddonLinkTaisensaturn      TagValue = "link:taisensaturn"
	TagAddonLinkGamelinkcable     TagValue = "link:gamelinkcable"
	TagAddonLinkFourplayeradapter TagValue = "link:fourplayeradapter"
	TagAddonLinkComcable          TagValue = "link:comcable"
	TagAddonLinkLinkup            TagValue = "link:linkup"
	TagAddonLinkNGPLink           TagValue = "link:ngplink"
	TagAddonLinkRadiounitwireless TagValue = "link:radiounitwireless"
	TagAddonLinkSetsuzoku         TagValue = "link:setsuzoku"
	TagAddonLinkSenyoucord        TagValue = "link:senyoucord"
	TagAddonLinkBB2Interface      TagValue = "link:bb2interface"
	TagAddonLinkVoicerkun         TagValue = "link:voicerkun"
	TagAddonLinkMidiinterface     TagValue = "link:midiinterface"

	// Expansion
	TagAddonExpansionFMSoundunit      TagValue = "expansion:fmsoundunit"
	TagAddonExpansionROMCartridge     TagValue = "expansion:romcartridge"
	TagAddonExpansionRAMCartridge1M   TagValue = "expansion:ramcartridge1m"
	TagAddonExpansionRAMCartridge4M   TagValue = "expansion:ramcartridge4m"
	TagAddonExpansionMoviecard        TagValue = "expansion:moviecard"
	TagAddonExpansionMemorypak        TagValue = "expansion:memorypak"
	TagAddonExpansionSamegame         TagValue = "expansion:samegame"
	TagAddonExpansionExpansionpak     TagValue = "expansion:expansionpak"
	TagAddonExpansionMegaLD           TagValue = "expansion:megald"
	TagAddonExpansionLDROMROM         TagValue = "expansion:ldromrom"
	TagAddonExpansionSupersystemcard  TagValue = "expansion:supersystemcard"
	TagAddonExpansionArcadecard       TagValue = "expansion:arcadecard"
	TagAddonExpansionGamesexpresscard TagValue = "expansion:gamesexpresscard"

	// Lock-on
	TagAddonLockonSupergameboy  TagValue = "lockon:supergameboy"
	TagAddonLockonTransferpak   TagValue = "lockon:transferpak"
	TagAddonLockonDatach        TagValue = "lockon:datach"
	TagAddonLockonDeckenhancer  TagValue = "lockon:deckenhancer"
	TagAddonLockonOyagame       TagValue = "lockon:oyagame"
	TagAddonLockonQtai          TagValue = "lockon:qtai"
	TagAddonLockonKaraokestudio TagValue = "lockon:karaokestudio"
	TagAddonLockonSXT2          TagValue = "lockon:sxt2"
	TagAddonLockonTristar       TagValue = "lockon:tristar"

	// Backup
	TagAddonBackupBackupramcart  TagValue = "backup:backupramcart"
	TagAddonBackupPowermemory    TagValue = "backup:powermemory"
	TagAddonBackupFDDSaturn      TagValue = "backup:fddsaturn"
	TagAddonBackupControllerpak  TagValue = "backup:controllerpak"
	TagAddonBackupSmartmediacard TagValue = "backup:smartmediacard"
	TagAddonBackupDatarecorder   TagValue = "backup:datarecorder"
	TagAddonBackupBattlebox      TagValue = "backup:battlebox"
	TagAddonBackupTennokoe       TagValue = "backup:tennokoe"
	TagAddonBackupMemorybase128  TagValue = "backup:memorybase128"
	TagAddonBackupTurbofile      TagValue = "backup:turbofile"

	// Online
	TagAddonOnlineMegamodem     TagValue = "online:megamodem"
	TagAddonOnlineMegaanser     TagValue = "online:megaanser"
	TagAddonOnlineToshokan      TagValue = "online:toshokan"
	TagAddonOnlineSegachannel   TagValue = "online:segachannel"
	TagAddonOnlineSaturnmodem   TagValue = "online:saturnmodem"
	TagAddonOnlineNetlink       TagValue = "online:netlink"
	TagAddonOnlineXband         TagValue = "online:xband"
	TagAddonOnlineMeganet       TagValue = "online:meganet"
	TagAddonOnlineTeleplay      TagValue = "online:teleplay"
	TagAddonOnlineNetworksystem TagValue = "online:networksystem"
	TagAddonOnlineNDM24         TagValue = "online:ndm24"
	TagAddonOnlineSatellaview   TagValue = "online:satellaview"
	TagAddonOnlineNintendopower TagValue = "online:nintendopower"
	TagAddonOnlineSeganet       TagValue = "online:seganet"
	TagAddonOnlineRandnetmodem  TagValue = "online:randnetmodem"

	// Other addons
	TagAddonVibrationRumblepak   TagValue = "vibration:rumblepak"
	TagAddonGlasses3DGlasses     TagValue = "glasses:3dglasses"
	TagAddonGlassesSegaVR        TagValue = "glasses:segavr"
	TagAddonGlasses3DSystem      TagValue = "glasses:3dsystem"
	TagAddonGlasses3DGoggle      TagValue = "glasses:3dgoggle"
	TagAddonMicFC                TagValue = "mic:fc"
	TagAddonMicN64               TagValue = "mic:n64"
	TagAddonMicVRS               TagValue = "mic:vrs"
	TagAddonDrawingGraphicboard  TagValue = "drawing:graphicboard"
	TagAddonDrawingIllustbooster TagValue = "drawing:illustbooster"
	TagAddonDrawingOekakids      TagValue = "drawing:oekakids"
	TagAddonHealthCatalyst       TagValue = "health:catalyst"
	TagAddonHealthBiosensor      TagValue = "health:biosensor"
	TagAddonMidiMiracle          TagValue = "midi:miracle"
	TagAddonMidiPianokeyboard    TagValue = "midi:pianokeyboard"
	TagAddonMidiMT32             TagValue = "midi:mt32"
	TagAddonRobGyro              TagValue = "rob:gyro"
	TagAddonRobBlock             TagValue = "rob:block"
	TagAddonPrinterPocketprinter TagValue = "printer:pocketprinter"
	TagAddonPrinterPrintbooster  TagValue = "printer:printbooster"

	// Barcode readers
	TagAddonBarcodeBarcodeboy    TagValue = "barcode:barcodeboy"
	TagAddonBarcodeBarcodereader TagValue = "barcode:barcodereader"

	// Link cables
	TagAddonLinkMobileadaptergb TagValue = "link:mobileadaptergb"

	// 3D glasses
	TagAddonGlassesMVD TagValue = "glasses:mvd"

	// LED accessories
	TagAddonLEDPowerantenna TagValue = "led:powerantenna"
	TagAddonLEDBugsensor    TagValue = "led:bugsensor"

	// Misc
	TagAddonPocketsakura          TagValue = "pocketsakura"
	TagAddonSpectrumcommunicator  TagValue = "spectrumcommunicator"
	TagAddonRSS                   TagValue = "rss"
	TagAddonPocketcamera          TagValue = "pocketcamera"
	TagAddonCapturecassette       TagValue = "capturecassette"
	TagAddonPhotoreader           TagValue = "photoreader"
	TagAddonDevelobox             TagValue = "develobox"
	TagAddonTeststation           TagValue = "teststation"
	TagAddonBackup                TagValue = "backup"
	TagAddonController            TagValue = "controller"
	TagAddonDrawing               TagValue = "drawing"
	TagAddonExpansion             TagValue = "expansion"
	TagAddonGlasses               TagValue = "glasses"
	TagAddonHealth                TagValue = "health"
	TagAddonKeyboard              TagValue = "keyboard"
	TagAddonLED                   TagValue = "led"
	TagAddonLightgun              TagValue = "lightgun"
	TagAddonLink                  TagValue = "link"
	TagAddonLinkGbacable          TagValue = "link:gbacable"
	TagAddonLinkGbalinkcable      TagValue = "link:gbalinkcable"
	TagAddonLinkJoycarry          TagValue = "link:joycarry"
	TagAddonLinkWirelessadapter   TagValue = "link:wirelessadapter"
	TagAddonLockon                TagValue = "lockon"
	TagAddonMic                   TagValue = "mic"
	TagAddonMIDI                  TagValue = "midi"
	TagAddonMouse                 TagValue = "mouse"
	TagAddonMultitap              TagValue = "multitap"
	TagAddonOnline                TagValue = "online"
	TagAddonOnlineNetcard         TagValue = "online:netcard"
	TagAddonPeripheral            TagValue = "peripheral"
	TagAddonPrinter               TagValue = "printer"
	TagAddonReader                TagValue = "reader"
	TagAddonReaderBattlechip      TagValue = "reader:battlechip"
	TagAddonReaderCardereader     TagValue = "reader:cardereader"
	TagAddonReaderCardereaderplus TagValue = "reader:cardereaderplus"
	TagAddonReaderMultipluston    TagValue = "reader:multipluston"
	TagAddonROB                   TagValue = "rob"
	TagAddonVibration             TagValue = "vibration"
)

// Embedded tag values - Internal cartridge hardware
const (
	// Backup systems
	TagEmbeddedBackupBattery  TagValue = "backup:battery"
	TagEmbeddedBackupFlashRAM TagValue = "backup:flashram"
	TagEmbeddedBackupFeRAM    TagValue = "backup:feram"
	TagEmbeddedBackupEEPROM   TagValue = "backup:eeprom"

	// Enhancement chips
	TagEmbeddedChipRAM     TagValue = "chip:ram"
	TagEmbeddedChipRTC     TagValue = "chip:rtc"
	TagEmbeddedChipSVP     TagValue = "chip:svp"
	TagEmbeddedChipMMC5    TagValue = "chip:mmc5"
	TagEmbeddedChipDSP1    TagValue = "chip:dsp1"
	TagEmbeddedChipDSP1A   TagValue = "chip:dsp1a"
	TagEmbeddedChipDSP1B   TagValue = "chip:dsp1b"
	TagEmbeddedChipDSP2    TagValue = "chip:dsp2"
	TagEmbeddedChipDSP3    TagValue = "chip:dsp3"
	TagEmbeddedChipDSP4    TagValue = "chip:dsp4"
	TagEmbeddedChipSA1     TagValue = "chip:sa1"
	TagEmbeddedChipSDD1    TagValue = "chip:sdd1"
	TagEmbeddedChipSFX1    TagValue = "chip:sfx1"
	TagEmbeddedChipSFX2    TagValue = "chip:sfx2"
	TagEmbeddedChipOBC1    TagValue = "chip:obc1"
	TagEmbeddedChipVRC6    TagValue = "chip:vrc6"
	TagEmbeddedChipVRC7    TagValue = "chip:vrc7"
	TagEmbeddedChipN163    TagValue = "chip:n163"
	TagEmbeddedChipFME7    TagValue = "chip:fme7"
	TagEmbeddedChip5A      TagValue = "chip:5a"
	TagEmbeddedChip5B      TagValue = "chip:5b"
	TagEmbeddedChipM50805  TagValue = "chip:m50805"
	TagEmbeddedChip7755    TagValue = "chip:7755"
	TagEmbeddedChip7756    TagValue = "chip:7756"
	TagEmbeddedChipCX4     TagValue = "chip:cx4"
	TagEmbeddedChipSPC7110 TagValue = "chip:spc7110"
	TagEmbeddedChipST010   TagValue = "chip:st010"
	TagEmbeddedChipST011   TagValue = "chip:st011"
	TagEmbeddedChipST018   TagValue = "chip:st018"

	// Slots
	TagEmbeddedSlotRJ11       TagValue = "slot:rj11"
	TagEmbeddedSlotJCart      TagValue = "slot:jcart"
	TagEmbeddedSlotLockon     TagValue = "slot:lockon"
	TagEmbeddedSlotKogame     TagValue = "slot:kogame"
	TagEmbeddedSlotGameboy    TagValue = "slot:gameboy"
	TagEmbeddedSlotGamelink   TagValue = "slot:gamelink"
	TagEmbeddedSlotSmartmedia TagValue = "slot:smartmedia"

	// Vibration
	TagEmbeddedVibrationRumble TagValue = "vibration:rumble"

	// Motion
	TagEmbeddedAccelerometer TagValue = "accelerometer"

	// Other embedded hardware
	TagEmbeddedLED                TagValue = "led"
	TagEmbeddedGBKiss             TagValue = "gbkiss"
	TagEmbeddedPocketsonar        TagValue = "pocketsonar"
	TagEmbeddedBackup             TagValue = "backup"
	TagEmbeddedChip               TagValue = "chip"
	TagEmbeddedChipFlashdacs      TagValue = "chip:flashdacs"
	TagEmbeddedHealth             TagValue = "health"
	TagEmbeddedHealthBloodglucose TagValue = "health:bloodglucose"
	TagEmbeddedMotion             TagValue = "motion"
	TagEmbeddedMotionGyroscope    TagValue = "motion:gyroscope"
	TagEmbeddedSlot               TagValue = "slot"
	TagEmbeddedSlotAAABattery     TagValue = "slot:aaabattery"
	TagEmbeddedSlotCompactflash   TagValue = "slot:compactflash"
	TagEmbeddedUVSensor           TagValue = "uvsensor"
	TagEmbeddedVibration          TagValue = "vibration"
)

// Cabinet orientation tag values (arcade)
const (
	TagCabinetUpright  TagValue = "upright"
	TagCabinetCocktail TagValue = "cocktail"
	TagCabinetCabaret  TagValue = "cabaret"
	TagCabinetSitdown  TagValue = "sitdown"
)

// Protection tag values (arcade copy-protection state; chip family only, no serial)
const (
	TagProtectionNone      TagValue = "no-protection"
	TagProtectionFD1094    TagValue = "fd1094"
	TagProtectionFD1089    TagValue = "fd1089"
	TagProtection8751      TagValue = "8751"
	TagProtectionMC8123    TagValue = "mc-8123"
	TagProtectionEncrypted TagValue = "encrypted"
	TagProtectionDecrypted TagValue = "decrypted"
)

// MAME status tag values (MAME's driver status for a set)
const (
	TagMameStatusGood        TagValue = "good"
	TagMameStatusImperfect   TagValue = "imperfect"
	TagMameStatusPreliminary TagValue = "preliminary"
)

// Arcade board tag values
const (
	// CAPCOM
	TagArcadeBoardCapcomCPS        TagValue = "capcom:cps"
	TagArcadeBoardCapcomCPSDash    TagValue = "capcom:cpsdash"
	TagArcadeBoardCapcomCPSChanger TagValue = "capcom:cpschanger"
	TagArcadeBoardCapcomCPS2       TagValue = "capcom:cps2"
	TagArcadeBoardCapcomCPS3       TagValue = "capcom:cps3"

	// SEGA
	TagArcadeBoardSegaVicDual   TagValue = "sega:vicdual"
	TagArcadeBoardSegaG80       TagValue = "sega:g80"
	TagArcadeBoardSegaH1        TagValue = "sega:h1"
	TagArcadeBoardSegaVCO       TagValue = "sega:vco"
	TagArcadeBoardSegaSystem1   TagValue = "sega:system1"
	TagArcadeBoardSegaSystem2   TagValue = "sega:system2"
	TagArcadeBoardSegaSystem16  TagValue = "sega:system16"
	TagArcadeBoardSegaSystem16A TagValue = "sega:system16a"
	TagArcadeBoardSegaSystem16B TagValue = "sega:system16b"
	TagArcadeBoardSegaSystem16C TagValue = "sega:system16c"
	TagArcadeBoardSegaSystem18  TagValue = "sega:system18"
	TagArcadeBoardSegaSystem24  TagValue = "sega:system24"
	TagArcadeBoardSegaSystem32  TagValue = "sega:system32"
	TagArcadeBoardSegaMulti32   TagValue = "sega:multi32"
	TagArcadeBoardSegaSystemC   TagValue = "sega:systemc"
	TagArcadeBoardSegaSystemC2  TagValue = "sega:systemc2"
	TagArcadeBoardSegaSystemE   TagValue = "sega:systeme"
	TagArcadeBoardSegaXBoard    TagValue = "sega:xboard"
	TagArcadeBoardSegaYBoard    TagValue = "sega:yboard"
	TagArcadeBoardSegaSTV       TagValue = "sega:stv"
	TagArcadeBoardSegaModel1    TagValue = "sega:model1"
	TagArcadeBoardSegaModel2A   TagValue = "sega:model2a"
	TagArcadeBoardSegaModel2B   TagValue = "sega:model2b"
	TagArcadeBoardSegaModel2C   TagValue = "sega:model2c"
	TagArcadeBoardSegaModel3    TagValue = "sega:model3"
	TagArcadeBoardSegaModel3S15 TagValue = "sega:model3s15"
	TagArcadeBoardSegaModel3S2  TagValue = "sega:model3s2"
	TagArcadeBoardSegaModel3S21 TagValue = "sega:model3s21"
	TagArcadeBoardSegaNaomi     TagValue = "sega:naomi"

	// Irem
	TagArcadeBoardIremM10  TagValue = "irem:m10"
	TagArcadeBoardIremM15  TagValue = "irem:m15"
	TagArcadeBoardIremM27  TagValue = "irem:m27"
	TagArcadeBoardIremM52  TagValue = "irem:m52"
	TagArcadeBoardIremM57  TagValue = "irem:m57"
	TagArcadeBoardIremM58  TagValue = "irem:m58"
	TagArcadeBoardIremM62  TagValue = "irem:m62"
	TagArcadeBoardIremM63  TagValue = "irem:m63"
	TagArcadeBoardIremM72  TagValue = "irem:m72"
	TagArcadeBoardIremM75  TagValue = "irem:m75"
	TagArcadeBoardIremM77  TagValue = "irem:m77"
	TagArcadeBoardIremM81  TagValue = "irem:m81"
	TagArcadeBoardIremM82  TagValue = "irem:m82"
	TagArcadeBoardIremM84  TagValue = "irem:m84"
	TagArcadeBoardIremM85  TagValue = "irem:m85"
	TagArcadeBoardIremM90  TagValue = "irem:m90"
	TagArcadeBoardIremM92  TagValue = "irem:m92"
	TagArcadeBoardIremM97  TagValue = "irem:m97"
	TagArcadeBoardIremM107 TagValue = "irem:m107"

	// SNK
	TagArcadeBoardSNKMVS TagValue = "snk:mvs"

	// Taito
	TagArcadeBoardTaitoXSystem  TagValue = "taito:xsystem"
	TagArcadeBoardTaitoBSystem  TagValue = "taito:bsystem"
	TagArcadeBoardTaitoHSystem  TagValue = "taito:hsystem"
	TagArcadeBoardTaitoLSystem  TagValue = "taito:lsystem"
	TagArcadeBoardTaitoZSystem  TagValue = "taito:zsystem"
	TagArcadeBoardTaitoOSystem  TagValue = "taito:osystem"
	TagArcadeBoardTaitoF1System TagValue = "taito:f1system"
	TagArcadeBoardTaitoF2System TagValue = "taito:f2system"
	TagArcadeBoardTaitoF3System TagValue = "taito:f3system"
	TagArcadeBoardTaitoLGSystem TagValue = "taito:lgsystem"

	// Toaplan
	TagArcadeBoardToaplanVersion1 TagValue = "toaplan:version1"
	TagArcadeBoardToaplanVersion2 TagValue = "toaplan:version2"

	// Jaleco
	TagArcadeBoardJalecoMegaSystem1 TagValue = "jaleco:megasystem1"

	// Nichibutsu
	TagArcadeBoardNichibutsu TagValue = "nichibutsu"

	// Taiyo
	TagArcadeBoardTaiyo TagValue = "taiyo"

	// Tecfri
	TagArcadeBoardTecfriAmbush TagValue = "tecfri:ambush"

	// Tourvision
	TagArcadeBoardTourvision TagValue = "tourvision"
)

// Compatibility tag values
const (
	// SEGA systems
	TagCompatibilitySG1000                TagValue = "sg1000"
	TagCompatibilitySG1000SC3000          TagValue = "sg1000:sc3000"
	TagCompatibilitySG1000Othello         TagValue = "sg1000:othello"
	TagCompatibilityMark3                 TagValue = "mark3"
	TagCompatibilityMark3MyCard           TagValue = "mark3:mycard"
	TagCompatibilityMark3EPMyCard         TagValue = "mark3:epmycard"
	TagCompatibilityMark3TheSegaCard      TagValue = "mark3:thesegacard"
	TagCompatibilityMark3TheMegaCartridge TagValue = "mark3:themegacartridge"
	TagCompatibilityMark3SilverCartridge  TagValue = "mark3:silvercartridge"
	TagCompatibilityMark3GoldCartridge1   TagValue = "mark3:goldcartridge1"
	TagCompatibilityMark3GoldCartridge2   TagValue = "mark3:goldcartridge2"
	TagCompatibilityMark3GoldCartridge4   TagValue = "mark3:goldcartridge4"

	// Nintendo systems
	TagCompatibilityFamicom               TagValue = "famicom"
	TagCompatibilityFamicomPegasus        TagValue = "famicom:pegasus"
	TagCompatibilityDisksystem            TagValue = "disksystem"
	TagCompatibilityDisksystemDW          TagValue = "disksystem:dw"
	TagCompatibilityGameboy               TagValue = "gameboy"
	TagCompatibilityGameboyMono           TagValue = "gameboy:mono"
	TagCompatibilityGameboyColor          TagValue = "gameboy:color"
	TagCompatibilityGameboySGB            TagValue = "gameboy:sgb"
	TagCompatibilityGameboyNP             TagValue = "gameboy:np"
	TagCompatibilityGameboyInfrared       TagValue = "gameboy:infrared"
	TagCompatibilityGameboyGBA            TagValue = "gameboy:gba"
	TagCompatibilityDSi                   TagValue = "dsi"
	TagCompatibilitySuperfamicom          TagValue = "superfamicom"
	TagCompatibilitySuperfamicomHiROM     TagValue = "superfamicom:hirom"
	TagCompatibilitySuperfamicomLoROM     TagValue = "superfamicom:lorom"
	TagCompatibilitySuperfamicomExHiROM   TagValue = "superfamicom:exhirom"
	TagCompatibilitySuperfamicomExLoROM   TagValue = "superfamicom:exlorom"
	TagCompatibilitySuperfamicomNSS       TagValue = "superfamicom:nss"
	TagCompatibilitySuperfamicomSoundlink TagValue = "superfamicom:soundlink"
	TagCompatibilitySuperfamicomNP        TagValue = "superfamicom:np"
	TagCompatibilitySuperfamicomGS        TagValue = "superfamicom:gs"

	// NEC
	TagCompatibilityPCEngine           TagValue = "pcengine"
	TagCompatibilityPCEngineSupergrafx TagValue = "pcengine:supergrafx"

	// SNK
	TagCompatibilityNeogeoPocket      TagValue = "neogeopocket"
	TagCompatibilityNeogeoPocketMono  TagValue = "neogeopocket:mono"
	TagCompatibilityNeogeoPocketColor TagValue = "neogeopocket:color"

	// Amiga
	TagCompatibilityAmigaA500     TagValue = "amiga:a500"
	TagCompatibilityAmigaA1000    TagValue = "amiga:a1000"
	TagCompatibilityAmigaA1200    TagValue = "amiga:a1200"
	TagCompatibilityAmigaA2000    TagValue = "amiga:a2000"
	TagCompatibilityAmigaA3000    TagValue = "amiga:a3000"
	TagCompatibilityAmigaA4000    TagValue = "amiga:a4000"
	TagCompatibilityAmigaA500Plus TagValue = "amiga:a500plus"
	TagCompatibilityAmigaA600     TagValue = "amiga:a600"
	TagCompatibilityAmigaCD32     TagValue = "amiga:cd32"
	TagCompatibilityAmigaCDTV     TagValue = "amiga:cdtv"
	TagCompatibilityAmigaOCS      TagValue = "amiga:ocs"
	TagCompatibilityAmigaECS      TagValue = "amiga:ecs"
	TagCompatibilityAmigaAGA      TagValue = "amiga:aga"

	// Atari
	TagCompatibilityAtariST        TagValue = "atari:st"
	TagCompatibilityAtariSTE       TagValue = "atari:ste"
	TagCompatibilityAtariTT        TagValue = "atari:tt"
	TagCompatibilityAtariMegaST    TagValue = "atari:megast"
	TagCompatibilityAtariMegaSTE   TagValue = "atari:megaste"
	TagCompatibilityAtari130XE     TagValue = "atari:130xe"
	TagCompatibilityAtariExecutive TagValue = "atari:executive"

	// MSX
	TagCompatibilityMSXTurboRGT TagValue = "msx:turbor-gt"
	TagCompatibilityMSXTurboRST TagValue = "msx:turbor-st"

	// Commodore
	TagCompatibilityCommodorePlus4 TagValue = "commodore:plus4"

	// Primo
	TagCompatibilityPrimoPrimoA   TagValue = "primo:primoa"
	TagCompatibilityPrimoPrimoA64 TagValue = "primo:primoa64"
	TagCompatibilityPrimoPrimoB   TagValue = "primo:primob"
	TagCompatibilityPrimoPrimoB64 TagValue = "primo:primob64"
	TagCompatibilityPrimoProprimo TagValue = "primo:proprimo"

	// Other
	TagCompatibilityIBMPCDoctorPCJr   TagValue = "ibmpc:doctorpcjr"
	TagCompatibilityOsbourneOsbourne1 TagValue = "osbourne:osbourne1"
	TagCompatibilityMiscOrch80        TagValue = "misc:orch80"
	TagCompatibilityMiscPiano90       TagValue = "misc:piano90"

	// Arcade
	TagCompatibilityNintendoPlaychoice10 TagValue = "nintendo:playchoice10"
	TagCompatibilityNintendoVSDualsystem TagValue = "nintendo:vsdualsystem"
	TagCompatibilityNintendoVSUnisystem  TagValue = "nintendo:vsunisystem"
)

// Disc tag values
const (
	TagDisc1  TagValue = "1"
	TagDisc2  TagValue = "2"
	TagDisc3  TagValue = "3"
	TagDisc4  TagValue = "4"
	TagDisc5  TagValue = "5"
	TagDisc6  TagValue = "6"
	TagDisc7  TagValue = "7"
	TagDisc8  TagValue = "8"
	TagDisc9  TagValue = "9"
	TagDisc10 TagValue = "10"
)

// Disc total tag values
const (
	TagDiscTotal2  TagValue = "2"
	TagDiscTotal3  TagValue = "3"
	TagDiscTotal4  TagValue = "4"
	TagDiscTotal5  TagValue = "5"
	TagDiscTotal6  TagValue = "6"
	TagDiscTotal7  TagValue = "7"
	TagDiscTotal8  TagValue = "8"
	TagDiscTotal9  TagValue = "9"
	TagDiscTotal10 TagValue = "10"
)

// Based tag values
const (
	TagBasedManganime      TagValue = "manganime"
	TagBasedMovie          TagValue = "movie"
	TagBasedDisney         TagValue = "disney"
	TagBasedDND            TagValue = "dnd"
	TagBasedJurassicpark   TagValue = "jurassicpark"
	TagBasedLooneytunes    TagValue = "looneytunes"
	TagBasedMarvel         TagValue = "marvel"
	TagBasedSimpsons       TagValue = "simpsons"
	TagBasedSmurfs         TagValue = "smurfs"
	TagBasedStarwars       TagValue = "starwars"
	TagBasedTMNT           TagValue = "tmnt"
	TagBasedCartoonnetwork TagValue = "cartoonnetwork"
	TagBasedHannabarbera   TagValue = "hannabarbera"
	TagBasedNickelodeon    TagValue = "nickelodeon"
	TagBasedTV             TagValue = "tv"
	TagBasedComics         TagValue = "comics"
	TagBasedVideoGame      TagValue = "videogame"
	TagBasedToy            TagValue = "toy"
	TagBasedCelebrity      TagValue = "celebrity"
	TagBasedCartoon        TagValue = "cartoon"
	TagBasedBased          TagValue = "based"
)

// Search tag values
const (
	// Franchises
	TagSearchFranchiseCastlevania  TagValue = "franchise:castlevania"
	TagSearchFranchiseDragonslayer TagValue = "franchise:dragonslayer"
	TagSearchFranchiseWonderboy    TagValue = "franchise:wonderboy"

	// Franchises named by arcade and frontend sources
	TagSearchFranchise19XX                      TagValue = "franchise:19xx"
	TagSearchFranchiseAirDuel                   TagValue = "franchise:airduel"
	TagSearchFranchiseAlien                     TagValue = "franchise:alien"
	TagSearchFranchiseAllJapanProWrestling      TagValue = "franchise:alljapanprowrestling"
	TagSearchFranchiseAlpineSki                 TagValue = "franchise:alpineski"
	TagSearchFranchiseArkanoid                  TagValue = "franchise:arkanoid"
	TagSearchFranchiseAsteroids                 TagValue = "franchise:asteroids"
	TagSearchFranchiseBankPanic                 TagValue = "franchise:bankpanic"
	TagSearchFranchiseBaraduke                  TagValue = "franchise:baraduke"
	TagSearchFranchiseBattlezone                TagValue = "franchise:battlezone"
	TagSearchFranchiseBattletoads               TagValue = "franchise:battletoads"
	TagSearchFranchiseBioAttack                 TagValue = "franchise:bioattack"
	TagSearchFranchiseBladeMaster               TagValue = "franchise:blademaster"
	TagSearchFranchiseBlockBlock                TagValue = "franchise:blockblock"
	TagSearchFranchiseBlockBuster               TagValue = "franchise:blockbuster"
	TagSearchFranchiseBomberman                 TagValue = "franchise:bomberman"
	TagSearchFranchiseBosconian                 TagValue = "franchise:bosconian"
	TagSearchFranchiseBoulderDash               TagValue = "franchise:boulderdash"
	TagSearchFranchiseBreakout                  TagValue = "franchise:breakout"
	TagSearchFranchiseBubbleBobble              TagValue = "franchise:bubblebobble"
	TagSearchFranchiseCentipede                 TagValue = "franchise:centipede"
	TagSearchFranchiseChelnov                   TagValue = "franchise:chelnov"
	TagSearchFranchiseChukaTaisen               TagValue = "franchise:chukataisen"
	TagSearchFranchiseColumns                   TagValue = "franchise:columns"
	TagSearchFranchiseCombatHawk                TagValue = "franchise:combathawk"
	TagSearchFranchiseCommando                  TagValue = "franchise:commando"
	TagSearchFranchiseCongoBongo                TagValue = "franchise:congobongo"
	TagSearchFranchiseContra                    TagValue = "franchise:contra"
	TagSearchFranchiseCosmicGuerilla            TagValue = "franchise:cosmicguerilla"
	TagSearchFranchiseCotton                    TagValue = "franchise:cotton"
	TagSearchFranchiseCrayonShinChan            TagValue = "franchise:crayonshinchan"
	TagSearchFranchiseCrazyBlocks               TagValue = "franchise:crazyblocks"
	TagSearchFranchiseCrazyClimber              TagValue = "franchise:crazyclimber"
	TagSearchFranchiseCrimeFighters             TagValue = "franchise:crimefighters"
	TagSearchFranchiseCrystalCastles            TagValue = "franchise:crystalcastles"
	TagSearchFranchiseDarkstalkers              TagValue = "franchise:darkstalkers"
	TagSearchFranchiseDemonsWorld               TagValue = "franchise:demonsworld"
	TagSearchFranchiseDigDug                    TagValue = "franchise:digdug"
	TagSearchFranchiseDokaben                   TagValue = "franchise:dokaben"
	TagSearchFranchiseDonkeyKong                TagValue = "franchise:donkeykong"
	TagSearchFranchiseDonPachi                  TagValue = "franchise:donpachi"
	TagSearchFranchiseDrToppel                  TagValue = "franchise:drtoppel"
	TagSearchFranchiseDragonSpirit              TagValue = "franchise:dragonspirit"
	TagSearchFranchiseDreamSoccer               TagValue = "franchise:dreamsoccer"
	TagSearchFranchiseDriftOut                  TagValue = "franchise:driftout"
	TagSearchFranchiseDungeonsDragons           TagValue = "franchise:dungeonsanddragons"
	TagSearchFranchiseDynamiteDeka              TagValue = "franchise:dynamitedeka"
	TagSearchFranchiseDynastyWars               TagValue = "franchise:dynastywars"
	TagSearchFranchiseElevatorAction            TagValue = "franchise:elevatoraction"
	TagSearchFranchiseEnigma                    TagValue = "franchise:enigma"
	TagSearchFranchiseExerion                   TagValue = "franchise:exerion"
	TagSearchFranchiseExpressRaider             TagValue = "franchise:expressraider"
	TagSearchFranchiseExtermination             TagValue = "franchise:extermination"
	TagSearchFranchiseFantasyZone               TagValue = "franchise:fantasyzone"
	TagSearchFranchiseFinalFight                TagValue = "franchise:finalfight"
	TagSearchFranchiseFootballChamp             TagValue = "franchise:footballchamp"
	TagSearchFranchiseFreeze                    TagValue = "franchise:freeze"
	TagSearchFranchiseGalaga                    TagValue = "franchise:galaga"
	TagSearchFranchiseGalaxian                  TagValue = "franchise:galaxian"
	TagSearchFranchiseGalivan                   TagValue = "franchise:galivan"
	TagSearchFranchiseGangWars                  TagValue = "franchise:gangwars"
	TagSearchFranchiseGauntlet                  TagValue = "franchise:gauntlet"
	TagSearchFranchiseGeminiWing                TagValue = "franchise:geminiwing"
	TagSearchFranchiseGetStar                   TagValue = "franchise:getstar"
	TagSearchFranchiseGhostsNGoblins            TagValue = "franchise:ghostsngoblins"
	TagSearchFranchiseGingaNinkyouden           TagValue = "franchise:ginganinkyouden"
	TagSearchFranchiseGoldMedalist              TagValue = "franchise:goldmedalist"
	TagSearchFranchiseGoldenAxe                 TagValue = "franchise:goldenaxe"
	TagSearchFranchiseGolfingGreats             TagValue = "franchise:golfinggreats"
	TagSearchFranchiseGradius                   TagValue = "franchise:gradius"
	TagSearchFranchiseGreenBeret                TagValue = "franchise:greenberet"
	TagSearchFranchiseGunFrontier               TagValue = "franchise:gunfrontier"
	TagSearchFranchiseGunForce                  TagValue = "franchise:gunforce"
	TagSearchFranchiseHangOn                    TagValue = "franchise:hangon"
	TagSearchFranchiseHayaoshiQuiz              TagValue = "franchise:hayaoshiquiz"
	TagSearchFranchiseHelloKitty                TagValue = "franchise:hellokitty"
	TagSearchFranchiseHighImpactFootball        TagValue = "franchise:highimpactfootball"
	TagSearchFranchiseHighWayRace               TagValue = "franchise:highwayrace"
	TagSearchFranchiseHook                      TagValue = "franchise:hook"
	TagSearchFranchiseIkariWarriors             TagValue = "franchise:ikariwarriors"
	TagSearchFranchiseInTheHunt                 TagValue = "franchise:inthehunt"
	TagSearchFranchiseIndianaJones              TagValue = "franchise:indianajones"
	TagSearchFranchiseInferno                   TagValue = "franchise:inferno"
	TagSearchFranchiseInsectorX                 TagValue = "franchise:insectorx"
	TagSearchFranchiseJackTheGiantkiller        TagValue = "franchise:jackthegiantkiller"
	TagSearchFranchiseJoust                     TagValue = "franchise:joust"
	TagSearchFranchiseJungleKing                TagValue = "franchise:jungleking"
	TagSearchFranchiseJunoFirst                 TagValue = "franchise:junofirst"
	TagSearchFranchiseKageki                    TagValue = "franchise:kageki"
	TagSearchFranchiseKarateChamp               TagValue = "franchise:karatechamp"
	TagSearchFranchiseKarnov                    TagValue = "franchise:karnov"
	TagSearchFranchiseKickAndRun                TagValue = "franchise:kickandrun"
	TagSearchFranchiseKiKiKaiKai                TagValue = "franchise:kikikaikai"
	TagSearchFranchiseLethalThunder             TagValue = "franchise:lethalthunder"
	TagSearchFranchiseLodeRunner                TagValue = "franchise:loderunner"
	TagSearchFranchiseMajorLeague               TagValue = "franchise:majorleague"
	TagSearchFranchiseMajorTitle                TagValue = "franchise:majortitle"
	TagSearchFranchiseMappy                     TagValue = "franchise:mappy"
	TagSearchFranchiseMarbleMadness             TagValue = "franchise:marblemadness"
	TagSearchFranchiseMario                     TagValue = "franchise:mario"
	TagSearchFranchiseMazingerZ                 TagValue = "franchise:mazingerz"
	TagSearchFranchiseMegaMan                   TagValue = "franchise:megaman"
	TagSearchFranchiseMegaTwins                 TagValue = "franchise:megatwins"
	TagSearchFranchiseMoonQuasar                TagValue = "franchise:moonquasar"
	TagSearchFranchiseMortalKombat              TagValue = "franchise:mortalkombat"
	TagSearchFranchiseMrDo                      TagValue = "franchise:mrdo"
	TagSearchFranchiseMrJong                    TagValue = "franchise:mrjong"
	TagSearchFranchiseMysticRiders              TagValue = "franchise:mysticriders"
	TagSearchFranchiseNinjaBaseballBatMan       TagValue = "franchise:ninjabaseballbatman"
	TagSearchFranchiseNinjaKid                  TagValue = "franchise:ninjakid"
	TagSearchFranchiseNova2001                  TagValue = "franchise:nova2001"
	TagSearchFranchiseOutRun                    TagValue = "franchise:outrun"
	TagSearchFranchiseOutZone                   TagValue = "franchise:outzone"
	TagSearchFranchiseP47                       TagValue = "franchise:p47"
	TagSearchFranchisePOW                       TagValue = "franchise:pow"
	TagSearchFranchisePacMan                    TagValue = "franchise:pacman"
	TagSearchFranchisePaddleMania               TagValue = "franchise:paddlemania"
	TagSearchFranchisePang                      TagValue = "franchise:pang"
	TagSearchFranchiseParodius                  TagValue = "franchise:parodius"
	TagSearchFranchisePerforman                 TagValue = "franchise:performan"
	TagSearchFranchisePeterPackRat              TagValue = "franchise:peterpackrat"
	TagSearchFranchisePipiBibis                 TagValue = "franchise:pipiandbibis"
	TagSearchFranchisePiratePete                TagValue = "franchise:piratepete"
	TagSearchFranchisePitfall                   TagValue = "franchise:pitfall"
	TagSearchFranchisePlumpPop                  TagValue = "franchise:plumppop"
	TagSearchFranchisePortMan                   TagValue = "franchise:portman"
	TagSearchFranchisePowerInstinct             TagValue = "franchise:powerinstinct"
	TagSearchFranchisePrehistoricIsle           TagValue = "franchise:prehistoricisle"
	TagSearchFranchiseProMahjongKiwame          TagValue = "franchise:promahjongkiwame"
	TagSearchFranchisePuyoPuyo                  TagValue = "franchise:puyopuyo"
	TagSearchFranchisePuzzLoop                  TagValue = "franchise:puzzloop"
	TagSearchFranchisePuzzleAction              TagValue = "franchise:puzzleandaction"
	TagSearchFranchiseQBert                     TagValue = "franchise:qbert"
	TagSearchFranchiseQuartet                   TagValue = "franchise:quartet"
	TagSearchFranchiseRType                     TagValue = "franchise:rtype"
	TagSearchFranchiseRadiantSilvergun          TagValue = "franchise:radiantsilvergun"
	TagSearchFranchiseRaiders5                  TagValue = "franchise:raiders5"
	TagSearchFranchiseRallyX                    TagValue = "franchise:rallyx"
	TagSearchFranchiseRedBaron                  TagValue = "franchise:redbaron"
	TagSearchFranchiseRoadBlasters              TagValue = "franchise:roadblasters"
	TagSearchFranchiseRoadRunner                TagValue = "franchise:roadrunner"
	TagSearchFranchiseRoboCop                   TagValue = "franchise:robocop"
	TagSearchFranchiseRobotron                  TagValue = "franchise:robotron"
	TagSearchFranchiseRodLand                   TagValue = "franchise:rodland"
	TagSearchFranchiseRollingThunder            TagValue = "franchise:rollingthunder"
	TagSearchFranchiseRunAndGun                 TagValue = "franchise:runandgun"
	TagSearchFranchiseRygar                     TagValue = "franchise:rygar"
	TagSearchFranchiseSAR                       TagValue = "franchise:sar"
	TagSearchFranchiseScramble                  TagValue = "franchise:scramble"
	TagSearchFranchiseSeaWolf                   TagValue = "franchise:seawolf"
	TagSearchFranchiseShanghai                  TagValue = "franchise:shanghai"
	TagSearchFranchiseShinobi                   TagValue = "franchise:shinobi"
	TagSearchFranchiseSilkworm                  TagValue = "franchise:silkworm"
	TagSearchFranchiseSkyAdventure              TagValue = "franchise:skyadventure"
	TagSearchFranchiseSkyKid                    TagValue = "franchise:skykid"
	TagSearchFranchiseSkySoldiers               TagValue = "franchise:skysoldiers"
	TagSearchFranchiseSlamMasters               TagValue = "franchise:slammasters"
	TagSearchFranchiseSlapFight                 TagValue = "franchise:slapfight"
	TagSearchFranchiseSnowBros                  TagValue = "franchise:snowbros"
	TagSearchFranchiseSoldam                    TagValue = "franchise:soldam"
	TagSearchFranchiseSonSon                    TagValue = "franchise:sonson"
	TagSearchFranchiseSpaceCruiser              TagValue = "franchise:spacecruiser"
	TagSearchFranchiseSpaceInvaders             TagValue = "franchise:spaceinvaders"
	TagSearchFranchiseSpaceSeeker               TagValue = "franchise:spaceseeker"
	TagSearchFranchiseSpelunker                 TagValue = "franchise:spelunker"
	TagSearchFranchiseSprint                    TagValue = "franchise:sprint"
	TagSearchFranchiseStarForce                 TagValue = "franchise:starforce"
	TagSearchFranchiseStreetFighter             TagValue = "franchise:streetfighter"
	TagSearchFranchiseStreetSmart               TagValue = "franchise:streetsmart"
	TagSearchFranchiseStrider                   TagValue = "franchise:strider"
	TagSearchFranchiseSubs                      TagValue = "franchise:subs"
	TagSearchFranchiseSunsetRiders              TagValue = "franchise:sunsetriders"
	TagSearchFranchiseSuperCasino               TagValue = "franchise:supercasino"
	TagSearchFranchiseSuperChampionBaseball     TagValue = "franchise:superchampionbaseball"
	TagSearchFranchiseSuperiorSoldiers          TagValue = "franchise:superiorsoldiers"
	TagSearchFranchiseTankBattalion             TagValue = "franchise:tankbattalion"
	TagSearchFranchiseTarg                      TagValue = "franchise:targ"
	TagSearchFranchiseTecmoWorldCup             TagValue = "franchise:tecmoworldcup"
	TagSearchFranchiseTeenageMutantNinjaTurtles TagValue = "franchise:tmnt"
	TagSearchFranchiseTetris                    TagValue = "franchise:tetris"
	TagSearchFranchiseTheNewZealandStory        TagValue = "franchise:newzealandstory"
	TagSearchFranchiseTheNextSpace              TagValue = "franchise:nextspace"
	TagSearchFranchiseThunderCross              TagValue = "franchise:thundercross"
	TagSearchFranchiseTigerHeli                 TagValue = "franchise:tigerheli"
	TagSearchFranchiseTimePilot                 TagValue = "franchise:timepilot"
	TagSearchFranchiseTimeSoldiers              TagValue = "franchise:timesoldiers"
	TagSearchFranchiseTimeTunnel                TagValue = "franchise:timetunnel"
	TagSearchFranchiseTheTowerOfDruaga          TagValue = "franchise:druaga"
	TagSearchFranchiseTriPool                   TagValue = "franchise:tripool"
	TagSearchFranchiseTron                      TagValue = "franchise:tron"
	TagSearchFranchiseTropicalAngel             TagValue = "franchise:tropicalangel"
	TagSearchFranchiseTruxton                   TagValue = "franchise:truxton"
	TagSearchFranchiseTwinBee                   TagValue = "franchise:twinbee"
	TagSearchFranchiseTwinCobra                 TagValue = "franchise:twincobra"
	TagSearchFranchiseUNSquadron                TagValue = "franchise:unsquadron"
	TagSearchFranchiseUFORoboDangar             TagValue = "franchise:uforobodangar"
	TagSearchFranchiseUltraman                  TagValue = "franchise:ultraman"
	TagSearchFranchiseUndercoverCops            TagValue = "franchise:undercovercops"
	TagSearchFranchiseVindicators               TagValue = "franchise:vindicators"
	TagSearchFranchiseViolenceFight             TagValue = "franchise:violencefight"
	TagSearchFranchiseVirtuaFighter             TagValue = "franchise:virtuafighter"
	TagSearchFranchiseVirtualMahjong            TagValue = "franchise:virtualmahjong"
	TagSearchFranchiseWaterSki                  TagValue = "franchise:waterski"
	TagSearchFranchiseWildWestern               TagValue = "franchise:wildwestern"
	TagSearchFranchiseWonderPlanet              TagValue = "franchise:wonderplanet"
	TagSearchFranchiseWorldCourt                TagValue = "franchise:worldcourt"
	TagSearchFranchiseWorldStadium              TagValue = "franchise:worldstadium"
	TagSearchFranchiseWWF                       TagValue = "franchise:wwf"
	TagSearchFranchiseXMen                      TagValue = "franchise:xmen"
	TagSearchFranchiseXaindSleena               TagValue = "franchise:xaindsleena"
	TagSearchFranchiseZaxxon                    TagValue = "franchise:zaxxon"
	TagSearchFranchiseZzyzzyxx                  TagValue = "franchise:zzyzzyxx"
	TagSearchFranchiseAdventureCanoe            TagValue = "franchise:adventurecanoe"
	TagSearchFranchiseDarius                    TagValue = "franchise:darius"
	TagSearchFranchiseDragonWorld               TagValue = "franchise:dragonworld"
	TagSearchFranchiseFrontLine                 TagValue = "franchise:frontline"
	TagSearchFranchiseFunkyFish                 TagValue = "franchise:funkyfish"
	TagSearchFranchiseKangaroo                  TagValue = "franchise:kangaroo"
	TagSearchFranchiseKnightsOfValour           TagValue = "franchise:knightsofvalour"
	TagSearchFranchiseOrientalLegend            TagValue = "franchise:orientallegend"
	TagSearchFranchiseQix                       TagValue = "franchise:qix"
	TagSearchFranchiseSeaFighterPoseidon        TagValue = "franchise:seafighterposeidon"
	TagSearchFranchiseTheTinStar                TagValue = "franchise:tinstar"

	// Featured characters
	TagSearchFeatureAlien       TagValue = "feature:alien"
	TagSearchFeatureAsterix     TagValue = "feature:asterix"
	TagSearchFeatureBatman      TagValue = "feature:batman"
	TagSearchFeatureCompatihero TagValue = "feature:compatihero"
	TagSearchFeatureDracula     TagValue = "feature:dracula"
	TagSearchFeatureDonald      TagValue = "feature:donald"
	TagSearchFeatureGundam      TagValue = "feature:gundam"
	TagSearchFeatureKuniokun    TagValue = "feature:kuniokun"
	TagSearchFeatureMario       TagValue = "feature:mario"
	TagSearchFeatureMickey      TagValue = "feature:mickey"
	TagSearchFeaturePacman      TagValue = "feature:pacman"
	TagSearchFeatureSherlock    TagValue = "feature:sherlock"
	TagSearchFeatureSonic       TagValue = "feature:sonic"
	TagSearchFeatureSpiderman   TagValue = "feature:spiderman"
	TagSearchFeatureSuperman    TagValue = "feature:superman"
	TagSearchFeatureXMen        TagValue = "feature:xmen"

	// Screen orientation
	TagSearchTateCW  TagValue = "tate:cw"
	TagSearchTateCCW TagValue = "tate:ccw"

	// 3D effects
	TagSearch3DStereo   TagValue = "3d:stereo"
	TagSearch3DAnaglyph TagValue = "3d:anaglyph"

	// VR
	TagSearchVR TagValue = "vr"

	// Keywords
	TagSearchKeywordStrip    TagValue = "keyword:strip"
	TagSearchKeywordPromo    TagValue = "keyword:promo"
	TagSearchKeywordQSound   TagValue = "keyword:qsound"
	TagSearchKeywordDolby    TagValue = "keyword:dolby"
	TagSearchKeywordRS       TagValue = "keyword:rs"
	TagSearchKeywordOfficial TagValue = "keyword:official"
	TagSearchKeywordEndorsed TagValue = "keyword:endorsed"
	TagSearchKeywordBrand    TagValue = "keyword:brand"
	TagSearchKeywordUbikey   TagValue = "keyword:ubikey"
	TagSearchKeywordFlip     TagValue = "keyword:flip" // Cabinet screen-flip support

	// Franchises from MAME series.ini (progetto-SNAPS) with three or more
	// parent sets, which ArcadeDB and LaunchBox name
	TagSearchFranchiseAceDriver                 TagValue = "franchise:acedriver"
	TagSearchFranchiseAeroFighters              TagValue = "franchise:aerofighters"
	TagSearchFranchiseArtOfFighting             TagValue = "franchise:artoffighting"
	TagSearchFranchiseAshitaNoJoe               TagValue = "franchise:ashitanojoe"
	TagSearchFranchiseBaseballStars             TagValue = "franchise:baseballstars"
	TagSearchFranchiseBattleGear                TagValue = "franchise:battlegear"
	TagSearchFranchiseBeatmania                 TagValue = "franchise:beatmania"
	TagSearchFranchiseBigBuckHunter             TagValue = "franchise:bigbuckhunter"
	TagSearchFranchiseBirdieKing                TagValue = "franchise:birdieking"
	TagSearchFranchiseBishiBashi                TagValue = "franchise:bishibashi"
	TagSearchFranchiseBlockade                  TagValue = "franchise:blockade"
	TagSearchFranchiseBloodyRoar                TagValue = "franchise:bloodyroar"
	TagSearchFranchiseBombJack                  TagValue = "franchise:bombjack"
	TagSearchFranchiseBurgerTime                TagValue = "franchise:burgertime"
	TagSearchFranchiseChaseHQ                   TagValue = "franchise:chasehq"
	TagSearchFranchiseClubKart                  TagValue = "franchise:clubkart"
	TagSearchFranchiseCookieBibi                TagValue = "franchise:cookiebibi"
	TagSearchFranchiseCosmicMonsters            TagValue = "franchise:cosmicmonsters"
	TagSearchFranchiseCrownGolf                 TagValue = "franchise:crowngolf"
	TagSearchFranchiseCruisnUSA                 TagValue = "franchise:cruisnusa"
	TagSearchFranchiseDanceDanceRevolution      TagValue = "franchise:dancedancerevolution"
	TagSearchFranchiseDanceManiax               TagValue = "franchise:dancemaniax"
	TagSearchFranchiseDarwin                    TagValue = "franchise:darwin"
	TagSearchFranchiseDaytonaUSA                TagValue = "franchise:daytonausa"
	TagSearchFranchiseDeadOrAlive               TagValue = "franchise:deadoralive"
	TagSearchFranchiseDefender                  TagValue = "franchise:defender"
	TagSearchFranchiseDenshaDeGO                TagValue = "franchise:denshadego"
	TagSearchFranchiseDerbyOwnersClub           TagValue = "franchise:derbyownersclub"
	TagSearchFranchiseDinosaurKing              TagValue = "franchise:dinosaurking"
	TagSearchFranchiseDoubleDragon              TagValue = "franchise:doubledragon"
	TagSearchFranchiseDragonBallZ               TagValue = "franchise:dragonballz"
	TagSearchFranchiseDragonTreasure            TagValue = "franchise:dragontreasure"
	TagSearchFranchiseDrumMania                 TagValue = "franchise:drummania"
	TagSearchFranchiseDynamiteBaseball          TagValue = "franchise:dynamitebaseball"
	TagSearchFranchiseESPRaDe                   TagValue = "franchise:esprade"
	TagSearchFranchiseETouchMahjong             TagValue = "franchise:etouchmahjong"
	TagSearchFranchiseF355Challenge             TagValue = "franchise:f355challenge"
	TagSearchFranchiseFishermansBait            TagValue = "franchise:fishermansbait"
	TagSearchFranchiseFlyingShark               TagValue = "franchise:flyingshark"
	TagSearchFranchiseGallopRacer               TagValue = "franchise:gallopracer"
	TagSearchFranchiseGalsPanic                 TagValue = "franchise:galspanic"
	TagSearchFranchiseGeeBee                    TagValue = "franchise:geebee"
	TagSearchFranchiseGoldenTee                 TagValue = "franchise:goldentee"
	TagSearchFranchiseGuiltyGear                TagValue = "franchise:guiltygear"
	TagSearchFranchiseHardDrivin                TagValue = "franchise:harddrivin"
	TagSearchFranchiseHeadOn                    TagValue = "franchise:headon"
	TagSearchFranchiseHiddenCatch               TagValue = "franchise:hiddencatch"
	TagSearchFranchiseIbara                     TagValue = "franchise:ibara"
	TagSearchFranchiseIdolJanshiSuchiPai        TagValue = "franchise:idoljanshisuchipai"
	TagSearchFranchiseInitialD                  TagValue = "franchise:initiald"
	TagSearchFranchiseInvinco                   TagValue = "franchise:invinco"
	TagSearchFranchiseJanputer                  TagValue = "franchise:janputer"
	TagSearchFranchiseJikkyouPowerfulProYakyuu  TagValue = "franchise:jikkyoupowerfulproyakyuu"
	TagSearchFranchiseJoeMac                    TagValue = "franchise:joemac"
	TagSearchFranchiseJurassicPark              TagValue = "franchise:jurassicpark"
	TagSearchFranchiseKeyOfAvalon               TagValue = "franchise:keyofavalon"
	TagSearchFranchiseKeyboardmania             TagValue = "franchise:keyboardmania"
	TagSearchFranchiseKillerInstinct            TagValue = "franchise:killerinstinct"
	TagSearchFranchiseKosodateQuizMyAngel       TagValue = "franchise:kosodatequizmyangel"
	TagSearchFranchiseLaserQuiz                 TagValue = "franchise:laserquiz"
	TagSearchFranchiseLastFortress              TagValue = "franchise:lastfortress"
	TagSearchFranchiseLogicPro                  TagValue = "franchise:logicpro"
	TagSearchFranchiseMagicalDrop               TagValue = "franchise:magicaldrop"
	TagSearchFranchiseMahjongCafe               TagValue = "franchise:mahjongcafe"
	TagSearchFranchiseMahjongHourouki           TagValue = "franchise:mahjonghourouki"
	TagSearchFranchiseMahjongTripleWars         TagValue = "franchise:mahjongtriplewars"
	TagSearchFranchiseMayjinsen                 TagValue = "franchise:mayjinsen"
	TagSearchFranchiseMeltyBlood                TagValue = "franchise:meltyblood"
	TagSearchFranchiseMidnightLanding           TagValue = "franchise:midnightlanding"
	TagSearchFranchiseMoonCresta                TagValue = "franchise:mooncresta"
	TagSearchFranchiseMrDriller                 TagValue = "franchise:mrdriller"
	TagSearchFranchiseMushihimeSama             TagValue = "franchise:mushihimesama"
	TagSearchFranchiseMushiking                 TagValue = "franchise:mushiking"
	TagSearchFranchiseNBAJam                    TagValue = "franchise:nbajam"
	TagSearchFranchiseNightGal                  TagValue = "franchise:nightgal"
	TagSearchFranchiseOjankoYakata              TagValue = "franchise:ojankoyakata"
	TagSearchFranchiseOperationWolf             TagValue = "franchise:operationwolf"
	TagSearchFranchisePacaPacaPassion           TagValue = "franchise:pacapacapassion"
	TagSearchFranchiseParaParaParadise          TagValue = "franchise:paraparaparadise"
	TagSearchFranchisePointBlank                TagValue = "franchise:pointblank"
	TagSearchFranchisePolePosition              TagValue = "franchise:poleposition"
	TagSearchFranchisePopnMusic                 TagValue = "franchise:popnmusic"
	TagSearchFranchisePsyvariar                 TagValue = "franchise:psyvariar"
	TagSearchFranchisePumpItUp                  TagValue = "franchise:pumpitup"
	TagSearchFranchisePunchOut                  TagValue = "franchise:punchout"
	TagSearchFranchisePuzzleBobble              TagValue = "franchise:puzzlebobble"
	TagSearchFranchisePuzzleDama                TagValue = "franchise:puzzledama"
	TagSearchFranchiseQuarterback               TagValue = "franchise:quarterback"
	TagSearchFranchiseQuizard                   TagValue = "franchise:quizard"
	TagSearchFranchiseRaiden                    TagValue = "franchise:raiden"
	TagSearchFranchiseRastan                    TagValue = "franchise:rastan"
	TagSearchFranchiseRayforce                  TagValue = "franchise:rayforce"
	TagSearchFranchiseRealMahjongHaihai         TagValue = "franchise:realmahjonghaihai"
	TagSearchFranchiseRidgeRacer                TagValue = "franchise:ridgeracer"
	TagSearchFranchiseRocknTread                TagValue = "franchise:rockntread"
	TagSearchFranchiseSNKVsCapcom               TagValue = "franchise:snkvscapcom"
	TagSearchFranchiseSegaNetworkTaisenMahjong  TagValue = "franchise:seganetworktaisenmahjong"
	TagSearchFranchiseSengoku                   TagValue = "franchise:sengoku"
	TagSearchFranchiseShakattoTambourine        TagValue = "franchise:shakattotambourine"
	TagSearchFranchiseShimasho                  TagValue = "franchise:shimasho"
	TagSearchFranchiseShootoutPool              TagValue = "franchise:shootoutpool"
	TagSearchFranchiseSilentScope               TagValue = "franchise:silentscope"
	TagSearchFranchiseSorcerStriker             TagValue = "franchise:sorcerstriker"
	TagSearchFranchiseSoulCalibur               TagValue = "franchise:soulcalibur"
	TagSearchFranchiseSpaceHarrier              TagValue = "franchise:spaceharrier"
	TagSearchFranchiseSpikeout                  TagValue = "franchise:spikeout"
	TagSearchFranchiseStarHorse                 TagValue = "franchise:starhorse"
	TagSearchFranchiseStrikers1945              TagValue = "franchise:strikers1945"
	TagSearchFranchiseSuperRealMahjong          TagValue = "franchise:superrealmahjong"
	TagSearchFranchiseSuperSidekicks            TagValue = "franchise:supersidekicks"
	TagSearchFranchiseSuperVolleyball           TagValue = "franchise:supervolleyball"
	TagSearchFranchiseTaikoNoTatsujin           TagValue = "franchise:taikonotatsujin"
	TagSearchFranchiseTaisenHotGimmick          TagValue = "franchise:taisenhotgimmick"
	TagSearchFranchiseTaisenMahjongFinalRomance TagValue = "franchise:taisenmahjongfinalromance"
	TagSearchFranchiseTank                      TagValue = "franchise:tank"
	TagSearchFranchiseThunderLightning          TagValue = "franchise:thunderlightning"
	TagSearchFranchiseTimeCrisis                TagValue = "franchise:timecrisis"
	TagSearchFranchiseTornadoBaseball           TagValue = "franchise:tornadobaseball"
	TagSearchFranchiseTrackField                TagValue = "franchise:trackfield"
	TagSearchFranchiseTrivialPursuit            TagValue = "franchise:trivialpursuit"
	TagSearchFranchiseVaporTrail                TagValue = "franchise:vaportrail"
	TagSearchFranchiseVirtuaCop                 TagValue = "franchise:virtuacop"
	TagSearchFranchiseVirtuaStriker             TagValue = "franchise:virtuastriker"
	TagSearchFranchiseVirtualOn                 TagValue = "franchise:virtualon"
	TagSearchFranchiseWanganMidnight            TagValue = "franchise:wanganmidnight"
	TagSearchFranchiseWinningRun                TagValue = "franchise:winningrun"
	TagSearchFranchiseWonderLeague              TagValue = "franchise:wonderleague"
	TagSearchFranchiseWorldClubChampionFootball TagValue = "franchise:worldclubchampionfootball"
	TagSearchFranchiseWorldHeroes               TagValue = "franchise:worldheroes"
	TagSearchFranchiseWorldSeries               TagValue = "franchise:worldseries"
	TagSearchFranchiseXevious                   TagValue = "franchise:xevious"
)

// Multigame tag values
const (
	TagMultigameCompilation TagValue = "compilation"
)

// Reboxed tag values
const (
	TagReboxedBIOS              TagValue = "bios"
	TagReboxedBluebox           TagValue = "bluebox"
	TagReboxedPurplebox         TagValue = "purplebox"
	TagReboxedClassicedition    TagValue = "classicedition"
	TagReboxedSegaclassic       TagValue = "segaclassic"
	TagReboxedKixxedition       TagValue = "kixxedition"
	TagReboxedSatakore          TagValue = "satakore"
	TagReboxedGenteiban         TagValue = "genteiban"
	TagReboxedMegadrive3        TagValue = "megadrive3"
	TagReboxedMegadrive4        TagValue = "megadrive4"
	TagReboxedReactor           TagValue = "reactor"
	TagReboxedGopher            TagValue = "gopher"
	TagReboxedMeisaku           TagValue = "meisaku"
	TagReboxedMajesco           TagValue = "majesco"
	TagReboxedMegahit           TagValue = "megahit"
	TagReboxedKonamiclassics    TagValue = "konamiclassics"
	TagReboxedEAclassics        TagValue = "eaclassics"
	TagReboxedVideogameclassics TagValue = "videogameclassics"
	TagReboxedKoeibest          TagValue = "koeibest"
	TagReboxedGamenokanzume     TagValue = "gamenokanzume"
	TagReboxedSoundware         TagValue = "soundware"
	TagReboxedPlayerschoice     TagValue = "playerschoice"
	TagReboxedClassicserie      TagValue = "classicserie"
	TagReboxedKousenjuu         TagValue = "kousenjuu"
	TagReboxedDisneysclassic    TagValue = "disneysclassic"
	TagReboxedSNKBestcollection TagValue = "snkbestcollection"
	TagReboxedXeye              TagValue = "xeye"
	TagReboxedLimitedrun        TagValue = "limitedrun"
	TagReboxedFamicombox        TagValue = "famicombox"
	TagReboxedSuperfamicombox   TagValue = "superfamicombox"
	TagReboxedComicclassics     TagValue = "comicclassics"
	TagReboxedSeganet           TagValue = "seganet"
)

// Port tag values
const (
	TagPortArcade               TagValue = "arcade"
	TagPortCommodoreC64         TagValue = "commodore:c64"
	TagPortCommodoreAmiga       TagValue = "commodore:amiga"
	TagPortAppleApple2          TagValue = "apple:apple2"
	TagPortAppleMac             TagValue = "apple:mac"
	TagPortBBCMicro             TagValue = "bbcmicro"
	TagPortDragon32             TagValue = "dragon32"
	TagPortElektronika60        TagValue = "elektronika60"
	TagPortSpectrum             TagValue = "spectrum"
	TagPortAmstrad              TagValue = "amstrad"
	TagPortAtariAtari400        TagValue = "atari:atari400"
	TagPortAtariAtariST         TagValue = "atari:atarist"
	TagPortAtariAtari2600       TagValue = "atari:atari2600"
	TagPortAtariLynx            TagValue = "atari:lynx"
	TagPortAtariJaguar          TagValue = "atari:jaguar"
	TagPortNECPC88              TagValue = "nec:pc88"
	TagPortNECPC98              TagValue = "nec:pc98"
	TagPortNECPCEngine          TagValue = "nec:pcengine"
	TagPortNECCDROMROM          TagValue = "nec:cdromrom"
	TagPortNECPCFX              TagValue = "nec:pcfx"
	TagPortMSX                  TagValue = "msx"
	TagPortMSX2                 TagValue = "msx:2"
	TagPortSharpX1              TagValue = "sharp:x1"
	TagPortSharpMZ700           TagValue = "sharp:mz700"
	TagPortSharpX68000          TagValue = "sharp:x68000"
	TagPortPC                   TagValue = "pc"
	TagPortSegaSG1000           TagValue = "sega:sg1000"
	TagPortSegaMark3            TagValue = "sega:mark3"
	TagPortSegaGameGear         TagValue = "sega:gamegear"
	TagPortSegaMegadrive        TagValue = "sega:megadrive"
	TagPortSegaMegaCD           TagValue = "sega:megacd"
	TagPortSegaSaturn           TagValue = "sega:saturn"
	TagPortSegaDreamcast        TagValue = "sega:dreamcast"
	TagPortNintendoFamicom      TagValue = "nintendo:famicom"
	TagPortNintendoSuperfamicom TagValue = "nintendo:superfamicom"
	TagPortNintendoN64          TagValue = "nintendo:n64"
	TagPortNintendoGameboy      TagValue = "nintendo:gameboy"
	TagPortNintendoGBC          TagValue = "nintendo:gbc"
	TagPortNintendoGBA          TagValue = "nintendo:gba"
	TagPortNintendoDiskSystem   TagValue = "nintendo:disksystem"
	TagPortNintendoGameAndWatch TagValue = "nintendo:gameandwatch"
	TagPortSonyPlayStation      TagValue = "sony:playstation"
	TagPort3DO                  TagValue = "3do"
	TagPortCDI                  TagValue = "cdi"
	TagPortLaseractive          TagValue = "laseractive"
	TagPortFMTowns              TagValue = "fmtowns"
	TagPortArchimedes           TagValue = "archimedes"
	TagPortAtariFalcon          TagValue = "atari:falcon"
	TagPortSega32X              TagValue = "sega:32x"
	TagPortWonderSwan           TagValue = "wonderswan"
	TagPortApple                TagValue = "apple"
	TagPortAtari                TagValue = "atari"
	TagPortCommodore            TagValue = "commodore"
	TagPortGP32                 TagValue = "gp32"
	TagPortNEC                  TagValue = "nec"
	TagPortNintendo             TagValue = "nintendo"
	TagPortNintendoGamecube     TagValue = "nintendo:gamecube"
	TagPortSega                 TagValue = "sega"
	TagPortSharp                TagValue = "sharp"
	TagPortSony                 TagValue = "sony"
	TagPortSonyPlaystation2     TagValue = "sony:playstation2"
	TagPortXbox                 TagValue = "xbox"
)

// Rerelease tag values
const (
	// Nintendo
	TagRereleaseVirtualconsoleWii  TagValue = "virtualconsole:wii"
	TagRereleaseVirtualconsoleWiiU TagValue = "virtualconsole:wiiu"
	TagRereleaseVirtualconsole3DS  TagValue = "virtualconsole:3ds"
	TagRereleaseSwitchonline       TagValue = "switchonline"
	TagRereleaseEreader            TagValue = "ereader"
	TagRereleaseAnimalcrossing     TagValue = "animalcrossing"
	TagRereleaseSupermario25       TagValue = "supermario25"

	// Publisher collections
	TagRereleaseCapcomtown               TagValue = "capcomtown"
	TagRereleaseNamcoanthology1          TagValue = "namcoanthology:1"
	TagRereleaseNamcoanthology2          TagValue = "namcoanthology:2"
	TagRereleaseNamcot1                  TagValue = "namcot:1"
	TagRereleaseNamcot2                  TagValue = "namcot:2"
	TagRereleaseCastlevaniaanniversary   TagValue = "castlevaniaanniversary"
	TagRereleaseCastlevaniaadvance       TagValue = "castlevaniaadvance"
	TagRereleaseContraanniversary        TagValue = "contraanniversary"
	TagRereleaseCowabunga                TagValue = "cowabunga"
	TagRereleaseKonamicollectors         TagValue = "konamicollectors"
	TagRereleaseDariuscozmic             TagValue = "dariuscozmic"
	TagRereleaseRockmanclassic1          TagValue = "rockmanclassic:1"
	TagRereleaseRockmanclassic2          TagValue = "rockmanclassic:2"
	TagRereleaseRockmanclassicX          TagValue = "rockmanclassic:x"
	TagRereleaseRockmanclassicX2         TagValue = "rockmanclassic:x2"
	TagRereleaseSeikendensetsu           TagValue = "seikendensetsu"
	TagRereleaseDisneyclassic            TagValue = "disneyclassic"
	TagRereleaseBubsytwofur              TagValue = "bubsytwofur"
	TagRereleaseBlizzardarcadecollection TagValue = "blizzardarcadecollection"
	TagRereleaseQubyte                   TagValue = "qubyte"
	TagRereleaseProjectegg               TagValue = "projectegg"
	TagRereleaseLimitedrun               TagValue = "limitedrun"
	TagRereleaseIam8bit                  TagValue = "iam8bit"
	TagRereleaseEvercadeOlivertwins      TagValue = "evercade:olivertwins"
	TagRereleaseSteam                    TagValue = "steam"
	TagRereleaseSonicclassic             TagValue = "sonicclassic"
	TagRereleaseSonicmegacollection      TagValue = "sonicmegacollection"
	TagRereleaseMDClassics               TagValue = "mdclassics"
	TagRereleaseSmashpack                TagValue = "smashpack"
	TagRereleaseSegaages                 TagValue = "segaages"
	TagRereleaseSegaages2500             TagValue = "segaages:2500"
	TagRerelease3DFukkoku                TagValue = "3dfukkoku"
	TagRerelease3DFukkoku1               TagValue = "3dfukkoku:1"
	TagRerelease3DFukkoku2               TagValue = "3dfukkoku:2"
	TagRereleaseMDMini1                  TagValue = "mdmini:1"
	TagRereleaseMDMini2                  TagValue = "mdmini:2"
	TagRereleaseSFCMini                  TagValue = "sfcmini"
	TagRereleaseGamenokanzume1           TagValue = "gamenokanzume:1"
	TagRereleaseGamenokanzume2           TagValue = "gamenokanzume:2"
	TagRereleaseFightnightround2         TagValue = "fightnightround2"
	TagRereleaseNinjajajamaru            TagValue = "ninjajajamaru"
	TagRereleaseZeldacollection          TagValue = "zeldacollection"
	TagRereleasePCEMini                  TagValue = "pcemini"
	TagRereleaseEvercade                 TagValue = "evercade"
	TagRereleaseGamenokanzume            TagValue = "gamenokanzume"
	TagRereleaseMdclassics3              TagValue = "mdclassics:3"
	TagRereleaseMdmini                   TagValue = "mdmini"
	TagRereleaseNamcoanthology           TagValue = "namcoanthology"
	TagRereleaseNamcot                   TagValue = "namcot"
	TagRereleaseRockmanclassic           TagValue = "rockmanclassic"
	TagRereleaseRockmanexeadvance        TagValue = "rockmanexeadvance"
	TagRereleaseSmashpack1               TagValue = "smashpack:1"
	TagRereleaseSmashpack3               TagValue = "smashpack:3"
	TagRereleaseVirtualconsole           TagValue = "virtualconsole"
)

// Set tag values
const (
	TagSet1  TagValue = "1"
	TagSet2  TagValue = "2"
	TagSet3  TagValue = "3"
	TagSet4  TagValue = "4"
	TagSet5  TagValue = "5"
	TagSet6  TagValue = "6"
	TagSet7  TagValue = "7"
	TagSet8  TagValue = "8"
	TagSetF1 TagValue = "f1"
	TagSetF2 TagValue = "f2"
)

// Alt tag values
const (
	TagAlt  TagValue = "alt" // Generic alternate version
	TagAlt1 TagValue = "1"
	TagAlt2 TagValue = "2"
	TagAlt3 TagValue = "3"
	TagAlt4 TagValue = "4"
	TagAlt5 TagValue = "5"
	TagAlt6 TagValue = "6"
)

// Language variant tag values (specific regional variants)
const (
	TagLangZHTrad TagValue = "zh-trad" // Traditional Chinese
	TagLangZHHans TagValue = "zh-hans" // Simplified Chinese (Hans)
	TagLangPTBR   TagValue = "pt-br"   // Brazilian Portuguese
	TagLangFremen TagValue = "fremen"
)

// Program revision tag values (NES-specific)
const (
	TagRevPRG       TagValue = "prg"
	TagRevPRG0      TagValue = "prg:0"
	TagRevPRG1      TagValue = "prg:1"
	TagRevPRG2      TagValue = "prg:2"
	TagRevPRG3      TagValue = "prg:3"
	TagRevNobattery TagValue = "nobattery"
)

// Unfinished (demo) variant tag values
const (
	TagUnfinishedDemoPlayable  TagValue = "demo:playable"
	TagUnfinishedDemoRolling   TagValue = "demo:rolling"
	TagUnfinishedDemoSlideshow TagValue = "demo:slideshow"
)

// Dump variant tag values
const (
	TagDumpPending          TagValue = "pending"              // Pending verification (GoodTools)
	TagDumpChecksumBad      TagValue = "checksum-bad"         // Bad checksum but good dump (GoodTools)
	TagDumpChecksumUnknown  TagValue = "checksum-unknown"     // Unknown checksum status (GoodTools)
	TagDumpBIOS             TagValue = "bios"                 // BIOS dump
	TagDumpHackedFFE        TagValue = "hacked:ffe"           // Far East Copier hack
	TagDumpHackedIntro      TagValue = "hacked:intro"         // Hacked intro (TOSEC [hI])
	TagDumpHackedIntroRemov TagValue = "hacked:intro-removed" // Hacked intro removed
	TagDumpNoBoot           TagValue = "no-boot"              // Dump does not boot
)

// Amiga compatibility combination tag values
const (
	TagCompatibilityAmigaPlus2               TagValue = "amiga:plus2"
	TagCompatibilityAmigaPlus2A              TagValue = "amiga:plus2a"
	TagCompatibilityAmigaPlus3               TagValue = "amiga:plus3"
	TagCompatibilityAmigaA1200A4000          TagValue = "amiga:a1200-a4000"
	TagCompatibilityAmigaA2000A3000          TagValue = "amiga:a2000-a3000"
	TagCompatibilityAmigaA2024               TagValue = "amiga:a2024"
	TagCompatibilityAmigaA2500A3000UX        TagValue = "amiga:a2500-a3000ux"
	TagCompatibilityAmigaA4000T              TagValue = "amiga:a4000t"
	TagCompatibilityAmigaA500A1000A2000      TagValue = "amiga:a500-a1000-a2000"
	TagCompatibilityAmigaA500A1000A2000CDTV  TagValue = "amiga:a500-a1000-a2000-cdtv"
	TagCompatibilityAmigaA500A1200           TagValue = "amiga:a500-a1200"
	TagCompatibilityAmigaA500A1200A2000A4000 TagValue = "amiga:a500-a1200-a2000-a4000"
	TagCompatibilityAmigaA500A2000           TagValue = "amiga:a500-a2000"
	TagCompatibilityAmigaA500A600A2000       TagValue = "amiga:a500-a600-a2000"
	TagCompatibilityAmigaA570                TagValue = "amiga:a570"
	TagCompatibilityAmigaA600HD              TagValue = "amiga:a600hd"
	TagCompatibilityAmigaAGACD32             TagValue = "amiga:aga-cd32"
	TagCompatibilityAmigaECSAGA              TagValue = "amiga:ecs-aga"
	TagCompatibilityAmigaOCSAGA              TagValue = "amiga:ocs-aga"
)

// Atari compatibility combination tag values
const (
	TagCompatibilityAtariSTEFalcon TagValue = "atari:ste-falcon"
)

// ColecoVision compatibility tag values
const (
	TagCompatibilityColecoAdam TagValue = "coleco:adam"
)

// Arcade board tag values (Nintendo/Sega)
const (
	TagArcadeBoardNintendoVS   TagValue = "nintendo:vs"
	TagArcadeBoardNintendoNSS  TagValue = "nintendo:nss"
	TagArcadeBoardSegaMegaplay TagValue = "sega:megaplay"
)

// Arcade board tag values (hardware families named by arcade catalogs)
const (
	// Alpha Denshi
	TagArcadeBoardAlphaDenshiChampionBaseBall TagValue = "alphadenshi:championbaseball"

	// Atari
	TagArcadeBoardAtariBattleZone     TagValue = "atari:battlezone"
	TagArcadeBoardAtariCentipede      TagValue = "atari:centipede"
	TagArcadeBoardAtariGauntlet       TagValue = "atari:gauntlet"
	TagArcadeBoardAtariKlax           TagValue = "atari:klax"
	TagArcadeBoardAtariMissileCommand TagValue = "atari:missilecommand"
	TagArcadeBoardAtariSystem1        TagValue = "atari:system1"
	TagArcadeBoardAtariSystem2        TagValue = "atari:system2"

	// Blue Print
	TagArcadeBoardBluePrint TagValue = "blueprint"

	// Capcom
	TagArcadeBoardCapcomMitchell TagValue = "capcom:mitchell"

	// Cave
	TagArcadeBoardCave68000 TagValue = "cave:68000"

	// Cinematronics
	TagArcadeBoardCinematronicsJackTheGiantkiller TagValue = "cinematronics:jackthegiantkiller"
	TagArcadeBoardCinematronicsLaserdisc          TagValue = "cinematronics:laserdisc"

	// Data East
	TagArcadeBoardDataEastActFancer       TagValue = "dataeast:actfancer"
	TagArcadeBoardDataEastBurgerTime      TagValue = "dataeast:burgertime"
	TagArcadeBoardDataEastCavemanNinja    TagValue = "dataeast:cavemanninja"
	TagArcadeBoardDataEastCrudeBuster     TagValue = "dataeast:crudebuster"
	TagArcadeBoardDataEastDarkSeal        TagValue = "dataeast:darkseal"
	TagArcadeBoardDataEastDE0359          TagValue = "dataeast:de0359"
	TagArcadeBoardDataEastDE0379          TagValue = "dataeast:de0379"
	TagArcadeBoardDataEastDE0397          TagValue = "dataeast:de0397"
	TagArcadeBoardDataEastDEC8            TagValue = "dataeast:dec8"
	TagArcadeBoardDataEastDECOCassette    TagValue = "dataeast:decocassette"
	TagArcadeBoardDataEastDietGoGo        TagValue = "dataeast:dietgogo"
	TagArcadeBoardDataEastDoubleWings     TagValue = "dataeast:doublewings"
	TagArcadeBoardDataEastKarnov          TagValue = "dataeast:karnov"
	TagArcadeBoardDataEastMECM1           TagValue = "dataeast:mecm1"
	TagArcadeBoardDataEastPocketGal       TagValue = "dataeast:pocketgal"
	TagArcadeBoardDataEastRohga           TagValue = "dataeast:rohga"
	TagArcadeBoardDataEastSuperBurgerTime TagValue = "dataeast:superburgertime"
	TagArcadeBoardDataEastThunderZone     TagValue = "dataeast:thunderzone"
	TagArcadeBoardDataEastTumblePop       TagValue = "dataeast:tumblepop"
	TagArcadeBoardDataEastVaporTrail      TagValue = "dataeast:vaportrail"

	// Exidy
	TagArcadeBoardExidyUniversalGameBoard2 TagValue = "exidy:universalgameboard2"

	// Gaelco
	TagArcadeBoardGaelcoBigKarnak TagValue = "gaelco:bigkarnak"

	// Game Plan
	TagArcadeBoardGamePlan TagValue = "gameplan"

	// IGS
	TagArcadeBoardIGSPGM TagValue = "igs:pgm"

	// Jaleco
	TagArcadeBoardJalecoExerion         TagValue = "jaleco:exerion"
	TagArcadeBoardJalecoGingaNinkyouden TagValue = "jaleco:ginganinkyouden"
	TagArcadeBoardJalecoNaughtyBoy      TagValue = "jaleco:naughtyboy"
	TagArcadeBoardJalecoPsychic5        TagValue = "jaleco:psychic5"

	// Kaneko
	TagArcadeBoardKanekoGalsPanic TagValue = "kaneko:galspanic"

	// Kiwako
	TagArcadeBoardKiwakoMrJong TagValue = "kiwako:mrjong"

	// Konami
	TagArcadeBoardKonamiAjax           TagValue = "konami:ajax"
	TagArcadeBoardKonamiAliens         TagValue = "konami:aliens"
	TagArcadeBoardKonamiAsterix        TagValue = "konami:asterix"
	TagArcadeBoardKonamiContra         TagValue = "konami:contra"
	TagArcadeBoardKonamiDoubleDribble  TagValue = "konami:doubledribble"
	TagArcadeBoardKonamiGIJoe          TagValue = "konami:gijoe"
	TagArcadeBoardKonamiGradius3       TagValue = "konami:gradius3"
	TagArcadeBoardKonamiGreenBeret     TagValue = "konami:greenberet"
	TagArcadeBoardKonamiGX400          TagValue = "konami:gx400"
	TagArcadeBoardKonamiJunoFirst      TagValue = "konami:junofirst"
	TagArcadeBoardKonamiRunAndGun      TagValue = "konami:runandgun"
	TagArcadeBoardKonamiScramble       TagValue = "konami:scramble"
	TagArcadeBoardKonamiSimpsons       TagValue = "konami:simpsons"
	TagArcadeBoardKonamiSurpriseAttack TagValue = "konami:surpriseattack"
	TagArcadeBoardKonamiThunderX       TagValue = "konami:thunderx"
	TagArcadeBoardKonamiTMNT           TagValue = "konami:tmnt"
	TagArcadeBoardKonamiTMNT2          TagValue = "konami:tmnt2"
	TagArcadeBoardKonamiTutankham      TagValue = "konami:tutankham"
	TagArcadeBoardKonamiTwin16         TagValue = "konami:twin16"
	TagArcadeBoardKonamiVendetta       TagValue = "konami:vendetta"
	TagArcadeBoardKonamiXMen           TagValue = "konami:xmen"

	// Kyugo
	TagArcadeBoardKyugo TagValue = "kyugo"

	// Midway
	TagArcadeBoardMidway8080      TagValue = "midway:8080"
	TagArcadeBoardMidwayAstrocade TagValue = "midway:astrocade"
	TagArcadeBoardMidwayMCR       TagValue = "midway:mcr"
	TagArcadeBoardMidwayMCR1      TagValue = "midway:mcr1"
	TagArcadeBoardMidwayMCR2      TagValue = "midway:mcr2"
	TagArcadeBoardMidwayMCR3      TagValue = "midway:mcr3"
	TagArcadeBoardMidwayYUnit     TagValue = "midway:yunit"

	// Namco
	TagArcadeBoardNamcoBaraduke    TagValue = "namco:baraduke"
	TagArcadeBoardNamcoGalaga      TagValue = "namco:galaga"
	TagArcadeBoardNamcoGalaxian    TagValue = "namco:galaxian"
	TagArcadeBoardNamcoPacMan      TagValue = "namco:pacman"
	TagArcadeBoardNamcoSuperPacMan TagValue = "namco:superpacman"
	TagArcadeBoardNamcoSystem1     TagValue = "namco:system1"
	TagArcadeBoardNamcoSystem86    TagValue = "namco:system86"

	// Nichibutsu
	TagArcadeBoardNichibutsuArmedF      TagValue = "nichibutsu:armedf"
	TagArcadeBoardNichibutsuGalivan     TagValue = "nichibutsu:galivan"
	TagArcadeBoardNichibutsuTerraCresta TagValue = "nichibutsu:terracresta"

	// Nintendo
	TagArcadeBoardNintendoAleck64    TagValue = "nintendo:aleck64"
	TagArcadeBoardNintendoDonkeyKong TagValue = "nintendo:donkeykong"
	TagArcadeBoardNintendoMarioBros  TagValue = "nintendo:mariobros"

	// Orca
	TagArcadeBoardOrcaVastar TagValue = "orca:vastar"

	// VEB Polytechnik
	TagArcadeBoardPolyPlay TagValue = "polyplay"

	// Psikyo
	TagArcadeBoardPsikyoSH2 TagValue = "psikyo:sh2"

	// Sega
	TagArcadeBoardSegaBlockade   TagValue = "sega:blockade"
	TagArcadeBoardSegaDottoriKun TagValue = "sega:dottorikun"
	TagArcadeBoardSegaOutRun     TagValue = "sega:outrun"
	TagArcadeBoardSegaZaxxon     TagValue = "sega:zaxxon"

	// Seibu Kaihatsu
	TagArcadeBoardSeibuBloodBros   TagValue = "seibu:bloodbros"
	TagArcadeBoardSeibuCabal       TagValue = "seibu:cabal"
	TagArcadeBoardSeibuDCon        TagValue = "seibu:dcon"
	TagArcadeBoardSeibuLegionnaire TagValue = "seibu:legionnaire"
	TagArcadeBoardSeibuRaiden      TagValue = "seibu:raiden"
	TagArcadeBoardSeibuRaiden2     TagValue = "seibu:raiden2"
	TagArcadeBoardSeibuToki        TagValue = "seibu:toki"

	// SNK
	TagArcadeBoardSNK6502      TagValue = "snk:6502"
	TagArcadeBoardSNK68000     TagValue = "snk:68000"
	TagArcadeBoardSNKAlpha68K  TagValue = "snk:alpha68k"
	TagArcadeBoardSNKTripleZ80 TagValue = "snk:triplez80"

	// Stern
	TagArcadeBoardSternBerzerk TagValue = "stern:berzerk"
)

// Pinball machine boards, by the CPU board (MPU) a machine runs on. Stern
// Pinball's boards are stern:; Stern Electronics, the earlier company, is
// sternelectronics:. Atari's pinball generations are kept apart from its
// video boards.
const (
	TagArcadeBoardAtariPinballGen1        TagValue = "atari:gen1"
	TagArcadeBoardAtariPinballGen2        TagValue = "atari:gen2"
	TagArcadeBoardAtariPinballGen3        TagValue = "atari:gen3"
	TagArcadeBoardBallyAS251717           TagValue = "bally:as2518-17"
	TagArcadeBoardBallyAS251735           TagValue = "bally:as2518-35"
	TagArcadeBoardBallyAS2518133          TagValue = "bally:as2518-133"
	TagArcadeBoardBally6803               TagValue = "bally:6803"
	TagArcadeBoardCapcomA0015405          TagValue = "capcom:a0015405"
	TagArcadeBoardDataEastVersion1        TagValue = "dataeast:version1"
	TagArcadeBoardDataEastVersion2        TagValue = "dataeast:version2"
	TagArcadeBoardDataEastVersion3        TagValue = "dataeast:version3"
	TagArcadeBoardDataEastVersion3B       TagValue = "dataeast:version3b"
	TagArcadeBoardGamePlanMPU2            TagValue = "gameplan:mpu2"
	TagArcadeBoardGottliebSystem1         TagValue = "gottlieb:system1"
	TagArcadeBoardGottliebSystem80        TagValue = "gottlieb:system80"
	TagArcadeBoardGottliebSystem80A       TagValue = "gottlieb:system80a"
	TagArcadeBoardGottliebSystem80B       TagValue = "gottlieb:system80b"
	TagArcadeBoardGottliebSystem3         TagValue = "gottlieb:system3"
	TagArcadeBoardMultimorphicP3ROC       TagValue = "multimorphic:p3roc"
	TagArcadeBoardPinheckSystem           TagValue = "pinheck:system"
	TagArcadeBoardPlaymaticMPU4           TagValue = "playmatic:mpu4"
	TagArcadeBoardPlaymaticMPU5           TagValue = "playmatic:mpu5"
	TagArcadeBoardRecelSystem3            TagValue = "recel:system3"
	TagArcadeBoardSegaWhitestar           TagValue = "sega:whitestar"
	TagArcadeBoardSternSAM                TagValue = "stern:sam"
	TagArcadeBoardSternSPIKE              TagValue = "stern:spike"
	TagArcadeBoardSternSPIKE2             TagValue = "stern:spike2"
	TagArcadeBoardSternWhitestar          TagValue = "stern:whitestar"
	TagArcadeBoardSternElectronicsM100    TagValue = "sternelectronics:m100"
	TagArcadeBoardSternElectronicsM200    TagValue = "sternelectronics:m200"
	TagArcadeBoardWilliamsSystem3         TagValue = "williams:system3"
	TagArcadeBoardWilliamsSystem4         TagValue = "williams:system4"
	TagArcadeBoardWilliamsSystem6         TagValue = "williams:system6"
	TagArcadeBoardWilliamsSystem6A        TagValue = "williams:system6a"
	TagArcadeBoardWilliamsSystem7         TagValue = "williams:system7"
	TagArcadeBoardWilliamsSystem8         TagValue = "williams:system8"
	TagArcadeBoardWilliamsSystem9         TagValue = "williams:system9"
	TagArcadeBoardWilliamsSystem11        TagValue = "williams:system11"
	TagArcadeBoardWilliamsSystem11A       TagValue = "williams:system11a"
	TagArcadeBoardWilliamsSystem11B       TagValue = "williams:system11b"
	TagArcadeBoardWilliamsSystem11C       TagValue = "williams:system11c"
	TagArcadeBoardWilliamsWPCAlpha        TagValue = "williams:wpcalphanumeric"
	TagArcadeBoardWilliamsWPCDotMatrix    TagValue = "williams:wpcdotmatrix"
	TagArcadeBoardWilliamsWPCFliptronics1 TagValue = "williams:wpcfliptronics1"
	TagArcadeBoardWilliamsWPCFliptronics2 TagValue = "williams:wpcfliptronics2"
	TagArcadeBoardWilliamsWPCDCS          TagValue = "williams:wpcdcs"
	TagArcadeBoardWilliamsWPCS            TagValue = "williams:wpcs"
	TagArcadeBoardWilliamsWPC95           TagValue = "williams:wpc95"
	TagArcadeBoardZaccariaGen1            TagValue = "zaccaria:gen1"
	TagArcadeBoardZaccariaGen2            TagValue = "zaccaria:gen2"

	// Sun Electronics
	TagArcadeBoardSunElectronicsArabian  TagValue = "sunelectronics:arabian"
	TagArcadeBoardSunElectronicsKangaroo TagValue = "sunelectronics:kangaroo"

	// Taito
	TagArcadeBoardTaito8080            TagValue = "taito:8080"
	TagArcadeBoardTaitoArkanoid        TagValue = "taito:arkanoid"
	TagArcadeBoardTaitoBubbleBobble    TagValue = "taito:bubblebobble"
	TagArcadeBoardTaitoDarius          TagValue = "taito:darius"
	TagArcadeBoardTaitoFairylandStory  TagValue = "taito:fairylandstory"
	TagArcadeBoardTaitoKickAndRun      TagValue = "taito:kickandrun"
	TagArcadeBoardTaitoNewZealandStory TagValue = "taito:newzealandstory"
	TagArcadeBoardTaitoNinjaWarriors   TagValue = "taito:ninjawarriors"
	TagArcadeBoardTaitoNYCaptor        TagValue = "taito:nycaptor"
	TagArcadeBoardTaitoQix             TagValue = "taito:qix"
	TagArcadeBoardTaitoSJSystem        TagValue = "taito:sjsystem"
	TagArcadeBoardTaitoVolfied         TagValue = "taito:volfied"
	TagArcadeBoardTaitoWarriorBlade    TagValue = "taito:warriorblade"

	// Technos
	TagArcadeBoardTechnosBlockOut    TagValue = "technos:blockout"
	TagArcadeBoardTechnosMatMania    TagValue = "technos:matmania"
	TagArcadeBoardTechnosXaindSleena TagValue = "technos:xaindsleena"

	// Tecmo
	TagArcadeBoardTecmoNinjaGaiden    TagValue = "tecmo:ninjagaiden"
	TagArcadeBoardTecmoRygar          TagValue = "tecmo:rygar"
	TagArcadeBoardTecmoSenjyo         TagValue = "tecmo:senjyo"
	TagArcadeBoardTecmoSolomonsKey    TagValue = "tecmo:solomonskey"
	TagArcadeBoardTecmoTehkanWorldCup TagValue = "tecmo:tehkanworldcup"
	TagArcadeBoardTehkanBombJack      TagValue = "tehkan:bombjack"

	// TIA-MC-1
	TagArcadeBoardTIAMC1 TagValue = "tiamc1"

	// Toaplan
	TagArcadeBoardToaplanSlapFight TagValue = "toaplan:slapfight"
	TagArcadeBoardToaplanSnowBros  TagValue = "toaplan:snowbros"
	TagArcadeBoardToaplanTwinCobra TagValue = "toaplan:twincobra"

	// Universal
	TagArcadeBoardUniversalCosmic         TagValue = "universal:cosmic"
	TagArcadeBoardUniversalCosmicGuerilla TagValue = "universal:cosmicguerilla"
	TagArcadeBoardUniversalLadyBug        TagValue = "universal:ladybug"
	TagArcadeBoardUniversalMrDo           TagValue = "universal:mrdo"

	// Williams
	TagArcadeBoardWilliamsGen1         TagValue = "williams:gen1"
	TagArcadeBoardWilliamsGen2         TagValue = "williams:gen2"
	TagArcadeBoardCapcom               TagValue = "capcom"
	TagArcadeBoardIrem                 TagValue = "irem"
	TagArcadeBoardJaleco               TagValue = "jaleco"
	TagArcadeBoardKonami               TagValue = "konami"
	TagArcadeBoardKonami573            TagValue = "konami:573"
	TagArcadeBoardKonami573A           TagValue = "konami:573a"
	TagArcadeBoardKonamiBubble         TagValue = "konami:bubble"
	TagArcadeBoardKonamiCobra          TagValue = "konami:cobra"
	TagArcadeBoardKonamiDJMain         TagValue = "konami:djmain"
	TagArcadeBoardKonamiGV             TagValue = "konami:gv"
	TagArcadeBoardKonamiGX             TagValue = "konami:gx"
	TagArcadeBoardKonamiGX330          TagValue = "konami:gx330"
	TagArcadeBoardKonamiGX361          TagValue = "konami:gx361"
	TagArcadeBoardKonamiHornet         TagValue = "konami:hornet"
	TagArcadeBoardKonamiM2             TagValue = "konami:m2"
	TagArcadeBoardKonamiNWKTR          TagValue = "konami:nwktr"
	TagArcadeBoardKonamiPolygonet      TagValue = "konami:polygonet"
	TagArcadeBoardKonamiUltra          TagValue = "konami:ultra"
	TagArcadeBoardKonamiViper          TagValue = "konami:viper"
	TagArcadeBoardKonamiZR107          TagValue = "konami:zr107"
	TagArcadeBoardMidway               TagValue = "midway"
	TagArcadeBoardNamco                TagValue = "namco"
	TagArcadeBoardNintendo             TagValue = "nintendo"
	TagArcadeBoardSega                 TagValue = "sega"
	TagArcadeBoardSNK                  TagValue = "snk"
	TagArcadeBoardStern                TagValue = "stern"
	TagArcadeBoardTaito                TagValue = "taito"
	TagArcadeBoardTecfri               TagValue = "tecfri"
	TagArcadeBoardToaplan              TagValue = "toaplan"
	TagArcadeBoardVectorbeam           TagValue = "vectorbeam"
	TagArcadeBoardNintendoPlaychoice10 TagValue = "nintendo:playchoice10"
)

// Unlicensed publisher tag values
const (
	TagUnlicensedSachen TagValue = "unlicensed:sachen"
)

// Media type tag values
const (
	TagMediaCart      TagValue = "cart"
	TagMediaN64DD     TagValue = "n64dd"
	TagMediaFDS       TagValue = "fds"
	TagMediaEReader   TagValue = "ereader"
	TagMediaMultiboot TagValue = "multiboot"
	TagMediaKFile     TagValue = "k-file" // Atari 8-bit K-File disk image
	TagMediaLNX       TagValue = "lnx"    // C64 Lynx archive
)

// Multigame tag values (volume numbers and menu)
const (
	TagMultigameVol1 TagValue = "vol:1"
	TagMultigameVol2 TagValue = "vol:2"
	TagMultigameVol3 TagValue = "vol:3"
	TagMultigameVol4 TagValue = "vol:4"
	TagMultigameVol5 TagValue = "vol:5"
	TagMultigameVol6 TagValue = "vol:6"
	TagMultigameVol7 TagValue = "vol:7"
	TagMultigameVol8 TagValue = "vol:8"
	TagMultigameVol9 TagValue = "vol:9"
	TagMultigameMenu TagValue = "menu"
)

// Reboxed (bundle) tag values
const (
	TagReboxedBundle         TagValue = "bundle"
	TagReboxedBundleGenesis  TagValue = "bundle:genesis"
	TagReboxedBanprestobest  TagValue = "banprestobest"
	TagReboxedBestprice      TagValue = "bestprice"
	TagReboxedEbikore        TagValue = "ebikore"
	TagReboxedHudsonthebest  TagValue = "hudsonthebest"
	TagReboxedKikangentei    TagValue = "kikangentei"
	TagReboxedKonamithebest  TagValue = "konamithebest"
	TagReboxedOkaidokuban    TagValue = "okaidokuban"
	TagReboxedValueselection TagValue = "valueselection"
)

// Year tag values
const (
	TagYear1970 TagValue = "1970"
	TagYear1971 TagValue = "1971"
	TagYear1972 TagValue = "1972"
	TagYear1973 TagValue = "1973"
	TagYear1974 TagValue = "1974"
	TagYear1975 TagValue = "1975"
	TagYear1976 TagValue = "1976"
	TagYear1977 TagValue = "1977"
	TagYear1978 TagValue = "1978"
	TagYear1979 TagValue = "1979"
	TagYear1980 TagValue = "1980"
	TagYear1981 TagValue = "1981"
	TagYear1982 TagValue = "1982"
	TagYear1983 TagValue = "1983"
	TagYear1984 TagValue = "1984"
	TagYear1985 TagValue = "1985"
	TagYear1986 TagValue = "1986"
	TagYear1987 TagValue = "1987"
	TagYear1988 TagValue = "1988"
	TagYear1989 TagValue = "1989"
	TagYear1990 TagValue = "1990"
	TagYear1991 TagValue = "1991"
	TagYear1992 TagValue = "1992"
	TagYear1993 TagValue = "1993"
	TagYear1994 TagValue = "1994"
	TagYear1995 TagValue = "1995"
	TagYear1996 TagValue = "1996"
	TagYear1997 TagValue = "1997"
	TagYear1998 TagValue = "1998"
	TagYear1999 TagValue = "1999"
	TagYear2000 TagValue = "2000"
	TagYear2001 TagValue = "2001"
	TagYear2002 TagValue = "2002"
	TagYear2003 TagValue = "2003"
	TagYear2004 TagValue = "2004"
	TagYear2005 TagValue = "2005"
	TagYear2006 TagValue = "2006"
	TagYear2007 TagValue = "2007"
	TagYear2008 TagValue = "2008"
	TagYear2009 TagValue = "2009"
	TagYear2010 TagValue = "2010"
	TagYear2011 TagValue = "2011"
	TagYear2012 TagValue = "2012"
	TagYear2013 TagValue = "2013"
	TagYear2014 TagValue = "2014"
	TagYear2015 TagValue = "2015"
	TagYear2016 TagValue = "2016"
	TagYear2017 TagValue = "2017"
	TagYear2018 TagValue = "2018"
	TagYear2019 TagValue = "2019"
	TagYear2020 TagValue = "2020"
	TagYear2021 TagValue = "2021"
	TagYear2022 TagValue = "2022"
	TagYear2023 TagValue = "2023"
	TagYear2024 TagValue = "2024"
	TagYear2025 TagValue = "2025"
	TagYear2026 TagValue = "2026"
	TagYear2027 TagValue = "2027"
	TagYear2028 TagValue = "2028"
	TagYear2029 TagValue = "2029"
	TagYear19XX TagValue = "19xx"
	TagYear197X TagValue = "197x"
	TagYear198X TagValue = "198x"
	TagYear199X TagValue = "199x"
	TagYear20XX TagValue = "20xx"
	TagYear200X TagValue = "200x"
	TagYear201X TagValue = "201x"
	TagYear202X TagValue = "202x"
)

// Edition tag values
const (
	TagEditionVersion      TagValue = "version"
	TagEditionEdition      TagValue = "edition"
	TagEditionRemaster     TagValue = "remaster"
	TagEditionRemake       TagValue = "remake"
	TagEditionRemix        TagValue = "remix"
	TagEditionCut          TagValue = "cut"
	TagEditionSpecial      TagValue = "special"
	TagEditionCollectors   TagValue = "collectors"
	TagEditionLimited      TagValue = "limited"
	TagEditionDeluxe       TagValue = "deluxe"
	TagEditionUltimate     TagValue = "ultimate"
	TagEditionComplete     TagValue = "complete"
	TagEditionAnniversary  TagValue = "anniversary"
	TagEditionGoty         TagValue = "goty"
	TagEditionDirectorsCut TagValue = "directors-cut"
)

// Perspective tag values
const (
	TagPerspectiveFirstperson          TagValue = "firstperson"
	TagPerspectiveThirdperson          TagValue = "thirdperson"
	TagPerspectiveTopdown              TagValue = "topdown"
	TagPerspectiveIsometric            TagValue = "isometric"
	TagPerspectiveFixedcamera          TagValue = "fixedcamera"
	TagPerspectiveSidescrollHorizontal TagValue = "sidescroll:horizontal"
	TagPerspectiveSidescrollVertical   TagValue = "sidescroll:vertical"
	TagPerspectiveSideview             TagValue = "sideview"
	TagPerspectiveText                 TagValue = "text"
	TagPerspectiveAudio                TagValue = "audio"
)

// Art style tag values
const (
	// Base dimensions
	TagArt2D TagValue = "2d"
	TagArt3D TagValue = "3d"

	// Art styles
	TagArtPixelart  TagValue = "pixelart"
	TagArtCelshaded TagValue = "celshaded"
	TagArtVector    TagValue = "vector"
	TagArtDigitized TagValue = "digitized"
	TagArtHanddrawn TagValue = "handdrawn"

	// Artwork themes
	TagArtPsychedelic TagValue = "psychedelic"
)

// Accessibility tag values
const (
	// Visual accessibility
	TagAccessibilityVisualColorblindMode TagValue = "visual:colorblindmode"
	TagAccessibilityVisualHighContrast   TagValue = "visual:highcontrast"
	TagAccessibilityVisualTextSizeAdjust TagValue = "visual:textsizeadjust"

	// Audio accessibility
	TagAccessibilityAudioSubtitles  TagValue = "audio:subtitles"
	TagAccessibilityAudioMonoAudio  TagValue = "audio:monoaudio"
	TagAccessibilityAudioVisualCues TagValue = "audio:visualcues"

	// Input accessibility
	TagAccessibilityInputRemappableControls TagValue = "input:remappablecontrols"
	TagAccessibilityInputOneButtonMode      TagValue = "input:onebuttonmode"
)

// Supplement tag values
const (
	TagSupplementDLC       TagValue = "dlc"
	TagSupplementUpdate    TagValue = "update"
	TagSupplementExpansion TagValue = "expansion"
	TagSupplementTheme     TagValue = "theme"
	TagSupplementAvatar    TagValue = "avatar"
)

// Distribution platform tag values
const (
	TagDistributionVirtualConsole TagValue = "virtual-console"
	TagDistributionWiiWare        TagValue = "wiiware"
	TagDistributionXBLIG          TagValue = "xblig"
	TagDistributionDSiWare        TagValue = "dsiware"
	TagDistributionGameCube       TagValue = "gamecube"
	TagDistributionSwitchOnline   TagValue = "switch-online"
	TagDistributionDiskWriter     TagValue = "disk-writer"
	TagDistributionSteam          TagValue = "steam"
	TagDistributionSegaChannel    TagValue = "sega-channel"
	TagDistributionGenesisMini    TagValue = "genesis-mini"
	TagDistributionSegaAges       TagValue = "sega-ages"
	TagDistributionSegaSmashPack  TagValue = "sega-smash-pack"
	TagDistributionWii            TagValue = "wii"
	TagDistributionClubNintendo   TagValue = "club-nintendo"
	TagDistributionGBAEReader     TagValue = "gba-e-reader"
	TagDistributionCompilation    TagValue = "compilation"
	TagDistributionTypeIn         TagValue = "type-in" // Magazine type-in listing
)

// Apple II compatibility tag values
const (
	TagCompatibilityApple2Plus TagValue = "apple2:plus"
	TagCompatibilityApple2E    TagValue = "apple2:e"
)

// Memory compatibility tag values
const (
	TagCompatibilityMemory3K      TagValue = "memory:3k"
	TagCompatibilityMemory4K      TagValue = "memory:4k"
	TagCompatibilityMemory8K      TagValue = "memory:8k"
	TagCompatibilityMemory16K     TagValue = "memory:16k"
	TagCompatibilityMemory19K     TagValue = "memory:19k"
	TagCompatibilityMemory64K     TagValue = "memory:64k"
	TagCompatibilityMemory128K    TagValue = "memory:128k"
	TagCompatibilityMemory48K128K TagValue = "memory:48k-128k"
	TagCompatibilityLoadA000      TagValue = "load:a000"  // VIC-20 8K block at $A000
	TagCompatibilityBasic         TagValue = "basic"      // Requires a BASIC interpreter
	TagCompatibilityPascal        TagValue = "pascal"     // Requires UCSD/Apple Pascal
	TagCompatibilityCPM           TagValue = "os:cpm"     // Requires CP/M
	TagCompatibilityRDOS          TagValue = "os:rdos"    // Atari RDOS
	TagCompatibilityOSB           TagValue = "os:os-b"    // Atari OS-B
	TagCompatibilitySedoric       TagValue = "os:sedoric" // Oric Sedoric DOS
)

// Property tag values — referenced by scrapers for static content properties.
// TypeTagDBID for each property is the DBID of the Tags row with Tag = "property:<value>".
const (
	TagPropertyDescription     TagValue = "description"      // Plain text description
	TagPropertyImageImage      TagValue = "image-image"      // Generic image with no assumed context (filesystem path)
	TagPropertyImageBoxart     TagValue = "image-boxart"     // 2D front box art image (filesystem path)
	TagPropertyImageBoxart3D   TagValue = "image-boxart3d"   // 3D box art render (filesystem path)
	TagPropertyImageBoxartSide TagValue = "image-boxartside" // 2D side box art image (filesystem path)
	TagPropertyImageBoxartBack TagValue = "image-boxartback" // 2D back box art image (filesystem path)
	TagPropertyImageScreenshot TagValue = "image-screenshot" // Screenshot image (filesystem path)
	// TagPropertyImageThumbnail maps to ES <thumbnail>, which in most ES forks
	// (RPI, Sky, Batocera, ES-DE) stores cover art, not a screenshot.
	// See esapi/gamelist.go for field-level fork documentation.
	TagPropertyImageThumbnail   TagValue = "image-thumbnail"   // Thumbnail / cover image (filesystem path)
	TagPropertyImageMarquee     TagValue = "image-marquee"     // Cabinet marquee / logo image (filesystem path)
	TagPropertyImageWheel       TagValue = "image-wheel"       // Wheel / die-cut logo image (filesystem path)
	TagPropertyImageFanart      TagValue = "image-fanart"      // Fan art / background image (filesystem path)
	TagPropertyImageTitleshot   TagValue = "image-titleshot"   // Title screen image (filesystem path)
	TagPropertyImageMap         TagValue = "image-map"         // In-game world/level map image (filesystem path)
	TagPropertyVideo            TagValue = "video"             // Video clip (filesystem path)
	TagPropertyManual           TagValue = "manual"            // Game manual PDF (filesystem path)
	TagPropertyXMLGameID        TagValue = "xml-game-id"       // game node ID (ScreenScraper Game ID for instance)
	TagPropertyGameID           TagValue = "hash-gameid"       // go-gameid disc identity
	TagPropertyLauncherOverride TagValue = "launcher-override" // Per-media launcher override (launcher ID)
	TagPropertyMAMESetName      TagValue = "mame-setname"      // MAME/MRA romset identity
	TagPropertyImageBezel       TagValue = "image-bezel"       // Bezel overlay framing the screen (filesystem path)
	TagPropertyImageMix         TagValue = "image-mix"         // Box, screenshot and logo composite (filesystem path)
	TagPropertyImagePhysical    TagValue = "image-physical"    // Cartridge, disc or tape label art (filesystem path)
	TagPropertyImageFlyer       TagValue = "image-flyer"       // Promotional flyer (filesystem path)
	TagPropertyImageCabinet     TagValue = "image-cabinet"     // Arcade cabinet photo or artwork (filesystem path)
	TagPropertyImagePoster      TagValue = "image-poster"      // Film, show or season poster (filesystem path)
	TagPropertyImageBanner      TagValue = "image-banner"      // Wide banner (filesystem path)
	TagPropertyImageClearart    TagValue = "image-clearart"    // Transparent character art (filesystem path)
	TagPropertyImageSquare      TagValue = "image-square"      // Square art for square tiles (filesystem path)
	TagPropertyImageIcon        TagValue = "image-icon"        // Small square icon (filesystem path)
	TagPropertyImageLandscape   TagValue = "image-landscape"   // Wide art with the title on it (filesystem path)
	TagPropertyTagline          TagValue = "tagline"           // One-line tagline of a film or show
	TagPropertyRuntime          TagValue = "runtime"           // Running time in whole minutes
	TagPropertyCast             TagValue = "cast"              // Full billed cast, one name per line
	// File hashes, lowercase hex, computed during a scrape that matches by
	// hash. TagPropertyHashStat records the file size and modification time
	// they were computed for ("size:unixnano"), so an unchanged file is not
	// hashed again.
	TagPropertyHashCRC32 TagValue = "hash-crc32"
	TagPropertyHashMD5   TagValue = "hash-md5"
	TagPropertyHashSHA1  TagValue = "hash-sha1"
	TagPropertyHashStat  TagValue = "hash-stat"
	// TagPropertyHashRetroAchievements is the hash RetroAchievements
	// identifies a file by, computed with its per-system rules.
	// TagPropertyHashRetroAchievementsStat records the "size:unixnano" it was
	// computed for. It is separate from TagPropertyHashStat, which other
	// scrapers rewrite whenever they hash the file.
	TagPropertyHashRetroAchievements     TagValue = "hash-retroachievements"
	TagPropertyHashRetroAchievementsStat TagValue = "hash-retroachievements-stat"
	// TagPropertyUserFields records, on a title or a file, which of its
	// fields hold a value the user edited (JSON). Internal: never a client's
	// property.
	TagPropertyUserFields TagValue = "user-fields"
)

// Catalog identifiers are title properties, not user-facing tags.
const (
	TagPropertyGameDatabaseID       TagValue = "gamedatabase-id"       // GameDataBase title identity
	TagPropertyGameDatabaseContains TagValue = "gamedatabase-contains" // JSON array of raw compilation member IDs
	TagPropertyScreenScraperID      TagValue = "screenscraper-id"      // ScreenScraper game ID
	TagPropertyHasheousID           TagValue = "hasheous-id"           // Hasheous game ID
	TagPropertyIGDBID               TagValue = "igdb-id"               // IGDB game ID
	TagPropertyRetroAchievementsID  TagValue = "retroachievements-id"  // RetroAchievements game ID
	// RetroAchievements set size: how many achievements it has and their
	// total points, decimal. Never a player's own progress.
	TagPropertyRetroAchievementsCount  TagValue = "retroachievements-count"
	TagPropertyRetroAchievementsPoints TagValue = "retroachievements-points"
	TagPropertySteamGridDBID           TagValue = "steamgriddb-id" // SteamGridDB game ID
	TagPropertyVPSID                   TagValue = "vps-id"         // Virtual Pinball Spreadsheet game ID
	TagPropertyIPDBID                  TagValue = "ipdb-id"        // Internet Pinball Database machine ID
	TagPropertyLaunchBoxID             TagValue = "launchbox-id"   // LaunchBox Games Database ID
	TagPropertyTheGamesDBID            TagValue = "thegamesdb-id"  // TheGamesDB game ID
	TagPropertyGiantBombID             TagValue = "giantbomb-id"   // Giant Bomb game ID
	TagPropertyMobyGamesID             TagValue = "mobygames-id"   // MobyGames game ID
	TagPropertySteamID                 TagValue = "steam-id"       // Steam app ID
	TagPropertyGOGID                   TagValue = "gog-id"         // GOG product ID
	TagPropertyEpicID                  TagValue = "epic-id"        // Epic Games Store ID
	TagPropertyWikipedia               TagValue = "wikipedia"      // Wikipedia article URL
	TagPropertyTMDBID                  TagValue = "tmdb-id"        // TMDB film or show ID
	TagPropertyIMDBID                  TagValue = "imdb-id"        // IMDb title ID (tt...)
	TagPropertyTVDBID                  TagValue = "tvdb-id"        // TheTVDB show or episode ID
	TagPropertyAniDBID                 TagValue = "anidb-id"       // AniDB anime ID
	TagPropertyTVmazeID                TagValue = "tvmaze-id"      // TVmaze show or episode ID
	TagPropertyOriginalTitle           TagValue = "original-title" // Title in its original language
	TagPropertyTrailer                 TagValue = "trailer"        // Trailer web address (https)
	TagPropertyMusicBrainzID           TagValue = "musicbrainz-id" // MusicBrainz recording, release or artist ID
)

// Patch labels, the canonical names for the patch families ROM-hack
// collections use (see patchLabelAliases in filename_parser.go).
const (
	TagPatchBugfix              TagValue = "bugfix"
	TagPatchColor               TagValue = "color"
	TagPatchFastROM             TagValue = "fastrom"
	TagPatchFix                 TagValue = "fix"
	TagPatchFont                TagValue = "font"
	TagPatchHack                TagValue = "hack"
	TagPatchMSU1                TagValue = "msu1"
	TagPatchMusic               TagValue = "music"
	TagPatchNoSRAM              TagValue = "no-sram"
	TagPatchOverhaul            TagValue = "overhaul"
	TagPatchPerformance         TagValue = "performance"
	TagPatchQoL                 TagValue = "qol"
	TagPatchRedux               TagValue = "redux"
	TagPatchRelocalized         TagValue = "relocalized"
	TagPatchRestoration         TagValue = "restoration"
	TagPatchRetouch             TagValue = "retouch"
	TagPatchSA1                 TagValue = "sa1"
	TagPatchScriptPort          TagValue = "script-port"
	TagPatchSlowROM             TagValue = "slowrom"
	TagPatchSplashScreenRemoved TagValue = "splash-screen-removed"
	TagPatchSRAM                TagValue = "sram"
	TagPatchTweak               TagValue = "tweak"
	TagPatchUncensored          TagValue = "uncensored"
	TagPatchWidescreen          TagValue = "widescreen"
)

// TagUnknown is the single value of the unknown type, which marks media whose
// filename carried a token the parser could not classify.
const TagUnknown TagValue = "unknown"

// Franchises named by console-era gamelist family fields, curated from the
// series an ES-DE library actually carries.
const (
	TagSearchFranchiseAceCombat             TagValue = "franchise:acecombat"
	TagSearchFranchiseAfterBurner           TagValue = "franchise:afterburner"
	TagSearchFranchiseAnimalCrossing        TagValue = "franchise:animalcrossing"
	TagSearchFranchiseApeEscape             TagValue = "franchise:apeescape"
	TagSearchFranchiseArmyMen               TagValue = "franchise:armymen"
	TagSearchFranchiseAsphalt               TagValue = "franchise:asphalt"
	TagSearchFranchiseAstroBoy              TagValue = "franchise:astroboy"
	TagSearchFranchiseBaldursGate           TagValue = "franchise:baldursgate"
	TagSearchFranchiseBatman                TagValue = "franchise:batman"
	TagSearchFranchiseBen10                 TagValue = "franchise:ben10"
	TagSearchFranchiseBreathOfFire          TagValue = "franchise:breathoffire"
	TagSearchFranchiseBurnout               TagValue = "franchise:burnout"
	TagSearchFranchiseBuzz                  TagValue = "franchise:buzz"
	TagSearchFranchiseCabelas               TagValue = "franchise:cabelas"
	TagSearchFranchiseCallOfDuty            TagValue = "franchise:callofduty"
	TagSearchFranchiseCapcomVsSNK           TagValue = "franchise:capcomvssnk"
	TagSearchFranchiseCrashBandicoot        TagValue = "franchise:crashbandicoot"
	TagSearchFranchiseDaisenryaku           TagValue = "franchise:daisenryaku"
	TagSearchFranchiseDaveMirra             TagValue = "franchise:davemirra"
	TagSearchFranchiseDefJam                TagValue = "franchise:defjam"
	TagSearchFranchiseDigimon               TagValue = "franchise:digimon"
	TagSearchFranchiseDungeonExplorer       TagValue = "franchise:dungeonexplorer"
	TagSearchFranchiseEccoTheDolphin        TagValue = "franchise:eccothedolphin"
	TagSearchFranchiseEverybodysGolf        TagValue = "franchise:everybodysgolf"
	TagSearchFranchiseFZero                 TagValue = "franchise:fzero"
	TagSearchFranchiseFIFA                  TagValue = "franchise:fifa"
	TagSearchFranchiseFatalFury             TagValue = "franchise:fatalfury"
	TagSearchFranchiseFinalFantasy          TagValue = "franchise:finalfantasy"
	TagSearchFranchiseGrandTheftAuto        TagValue = "franchise:grandtheftauto"
	TagSearchFranchiseSegaBassFishing       TagValue = "franchise:segabassfishing"
	TagSearchFranchiseGodOfWar              TagValue = "franchise:godofwar"
	TagSearchFranchiseHakuoki               TagValue = "franchise:hakuoki"
	TagSearchFranchiseHarvestMoon           TagValue = "franchise:harvestmoon"
	TagSearchFranchiseHeroesOfMightAndMagic TagValue = "franchise:heroesofmightandmagic"
	TagSearchFranchiseHouseOfTheDead        TagValue = "franchise:houseofthedead"
	TagSearchFranchiseJakAndDaxter          TagValue = "franchise:jakanddaxter"
	TagSearchFranchiseJamesBond             TagValue = "franchise:jamesbond"
	TagSearchFranchiseKingdomHearts         TagValue = "franchise:kingdomhearts"
	TagSearchFranchiseLemmings              TagValue = "franchise:lemmings"
	TagSearchFranchiseLittleBigPlanet       TagValue = "franchise:littlebigplanet"
	TagSearchFranchiseLooneyTunes           TagValue = "franchise:looneytunes"
	TagSearchFranchiseLordOfTheRings        TagValue = "franchise:lordoftherings"
	TagSearchFranchiseMacross               TagValue = "franchise:macross"
	TagSearchFranchiseMaddenNFL             TagValue = "franchise:maddennfl"
	TagSearchFranchiseMarvelVsCapcom        TagValue = "franchise:marvelvscapcom"
	TagSearchFranchiseMetalGear             TagValue = "franchise:metalgear"
	TagSearchFranchiseMetalSlug             TagValue = "franchise:metalslug"
	TagSearchFranchiseMetroid               TagValue = "franchise:metroid"
	TagSearchFranchiseMicroMachines         TagValue = "franchise:micromachines"
	TagSearchFranchiseGundam                TagValue = "franchise:gundam"
	TagSearchFranchiseMonacoGP              TagValue = "franchise:monacogp"
	TagSearchFranchiseMonkeyIsland          TagValue = "franchise:monkeyisland"
	TagSearchFranchiseNASCAR                TagValue = "franchise:nascar"
	TagSearchFranchiseNCAAFootball          TagValue = "franchise:ncaafootball"
	TagSearchFranchiseNFLBlitz              TagValue = "franchise:nflblitz"
	TagSearchFranchiseNFLQuarterbackClub    TagValue = "franchise:nflquarterbackclub"
	TagSearchFranchiseNHL                   TagValue = "franchise:nhl"
	TagSearchFranchiseNaruto                TagValue = "franchise:naruto"
	TagSearchFranchiseNeedForSpeed          TagValue = "franchise:needforspeed"
	TagSearchFranchisePGATour               TagValue = "franchise:pgatour"
	TagSearchFranchiseParasiteEve           TagValue = "franchise:parasiteeve"
	TagSearchFranchisePikmin                TagValue = "franchise:pikmin"
	TagSearchFranchisePokemon               TagValue = "franchise:pokemon"
	TagSearchFranchisePowerStone            TagValue = "franchise:powerstone"
	TagSearchFranchisePrinceOfPersia        TagValue = "franchise:princeofpersia"
	TagSearchFranchiseProjectDiva           TagValue = "franchise:projectdiva"
	TagSearchFranchiseQuake                 TagValue = "franchise:quake"
	TagSearchFranchiseRayman                TagValue = "franchise:rayman"
	TagSearchFranchiseReady2Rumble          TagValue = "franchise:ready2rumble"
	TagSearchFranchiseResidentEvil          TagValue = "franchise:residentevil"
	TagSearchFranchiseSSX                   TagValue = "franchise:ssx"
	TagSearchFranchiseSaintsRow             TagValue = "franchise:saintsrow"
	TagSearchFranchiseSambaDeAmigo          TagValue = "franchise:sambadeamigo"
	TagSearchFranchiseSamuraiShodown        TagValue = "franchise:samuraishodown"
	TagSearchFranchiseScoobyDoo             TagValue = "franchise:scoobydoo"
	TagSearchFranchiseSegaRally             TagValue = "franchise:segarally"
	TagSearchFranchiseSegaWorldwideSoccer   TagValue = "franchise:segaworldwidesoccer"
	TagSearchFranchiseShining               TagValue = "franchise:shining"
	TagSearchFranchiseSonic                 TagValue = "franchise:sonic"
	TagSearchFranchiseSouthPark             TagValue = "franchise:southpark"
	TagSearchFranchiseSpectralSouls         TagValue = "franchise:spectralsouls"
	TagSearchFranchiseSpiderMan             TagValue = "franchise:spiderman"
	TagSearchFranchiseStarWars              TagValue = "franchise:starwars"
	TagSearchFranchiseStreetsOfRage         TagValue = "franchise:streetsofrage"
	TagSearchFranchiseSuperSmashBros        TagValue = "franchise:supersmashbros"
	TagSearchFranchiseTales                 TagValue = "franchise:tales"
	TagSearchFranchiseTekken                TagValue = "franchise:tekken"
	TagSearchFranchiseTenchu                TagValue = "franchise:tenchu"
	TagSearchFranchiseTestDrive             TagValue = "franchise:testdrive"
	TagSearchFranchiseKingOfFighters        TagValue = "franchise:kingoffighters"
	TagSearchFranchiseZelda                 TagValue = "franchise:zelda"
	TagSearchFranchiseSimpsons              TagValue = "franchise:simpsons"
	TagSearchFranchiseSims                  TagValue = "franchise:sims"
	TagSearchFranchiseTombRaider            TagValue = "franchise:tombraider"
	TagSearchFranchiseTonyHawk              TagValue = "franchise:tonyhawk"
	TagSearchFranchiseValhallaKnights       TagValue = "franchise:valhallaknights"
	TagSearchFranchiseValkyriaChronicles    TagValue = "franchise:valkyriachronicles"
	TagSearchFranchiseViewtifulJoe          TagValue = "franchise:viewtifuljoe"
	TagSearchFranchiseVirtuaTennis          TagValue = "franchise:virtuatennis"
	TagSearchFranchiseWarhammer             TagValue = "franchise:warhammer"
	TagSearchFranchiseWipeout               TagValue = "franchise:wipeout"
	TagSearchFranchiseWorms                 TagValue = "franchise:worms"
	TagSearchFranchiseXyanide               TagValue = "franchise:xyanide"
	TagSearchFranchiseYs                    TagValue = "franchise:ys"
	TagSearchFranchiseYuGiOh                TagValue = "franchise:yugioh"
	TagSearch3D                             TagValue = "3d"
	TagSearchFeature                        TagValue = "feature"
	TagSearchFranchise                      TagValue = "franchise"
	TagSearchKeyword                        TagValue = "keyword"
	TagSearchSoftware                       TagValue = "software"
	TagSearchSoftwareADX                    TagValue = "software:adx"
	TagSearchSoftwareCinepak                TagValue = "software:cinepak"
	TagSearchSoftwareCybersound             TagValue = "software:cybersound"
	TagSearchSoftwareGAX                    TagValue = "software:gax"
	TagSearchSoftwareGEMS                   TagValue = "software:gems"
	TagSearchSoftwareKrisalis               TagValue = "software:krisalis"
	TagSearchSoftwareMusyx                  TagValue = "software:musyx"
	TagSearchSoftwareSegasound              TagValue = "software:segasound"
	TagSearchSoftwareSofdec                 TagValue = "software:sofdec"
	TagSearchSoftwareTruemotion             TagValue = "software:truemotion"
	TagSearchTate                           TagValue = "tate"
)

// TagAchievementsRetroAchievements marks a file RetroAchievements has an
// achievement set for.
const TagAchievementsRetroAchievements TagValue = "retroachievements"

// Pinball machine types. A machine has one, apart from flipperless, which is
// written beside it.
const (
	TagPinballElectromechanical TagValue = "electromechanical"
	TagPinballSolidState        TagValue = "solidstate"
	TagPinballMechanical        TagValue = "mechanical"
	TagPinballDigitalOnly       TagValue = "digitalonly"
	TagPinballFlipperless       TagValue = "flipperless"
)

// Show status values: whether a TV show is still being made.
const (
	TagShowStatusContinuing TagValue = "continuing"
	TagShowStatusEnded      TagValue = "ended"
	TagShowStatusCancelled  TagValue = "cancelled"
	TagShowStatusUpcoming   TagValue = "upcoming"
)

// Album type values: MusicBrainz's release group types, primary and
// secondary.
const (
	TagAlbumTypeAlbum          TagValue = "album"
	TagAlbumTypeSingle         TagValue = "single"
	TagAlbumTypeEP             TagValue = "ep"
	TagAlbumTypeBroadcast      TagValue = "broadcast"
	TagAlbumTypeOther          TagValue = "other"
	TagAlbumTypeCompilation    TagValue = "compilation"
	TagAlbumTypeSoundtrack     TagValue = "soundtrack"
	TagAlbumTypeSpokenWord     TagValue = "spokenword"
	TagAlbumTypeInterview      TagValue = "interview"
	TagAlbumTypeAudiobook      TagValue = "audiobook"
	TagAlbumTypeAudioDrama     TagValue = "audio-drama"
	TagAlbumTypeLive           TagValue = "live"
	TagAlbumTypeRemix          TagValue = "remix"
	TagAlbumTypeDJMix          TagValue = "dj-mix"
	TagAlbumTypeMixtape        TagValue = "mixtape"
	TagAlbumTypeDemo           TagValue = "demo"
	TagAlbumTypeFieldRecording TagValue = "field-recording"
)

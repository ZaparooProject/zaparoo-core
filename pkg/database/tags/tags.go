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

import (
	"strings"
	"sync"

	"github.com/ZaparooProject/go-zapscript"
)

// This tag system is inspired by the GameDataBase project's hierarchical
// tag taxonomy. Reference: https://github.com/PigSaint/GameDataBase/blob/main/tags.yml

// TagType represents a top-level tag category
type TagType string

// TagValue represents a canonical tag value
type TagValue string

// TagSource indicates where a tag was extracted from during parsing
type TagSource uint8

const (
	// TagSourceUnknown is the zero-value, indicating an uninitialized or indeterminate source
	TagSourceUnknown TagSource = iota

	// TagSourceBracketed indicates a tag extracted from brackets: (), {}, <>, or []
	TagSourceBracketed

	// TagSourceInferred indicates a tag inferred from patterns in plain text (e.g., "Edition", "T+Eng", "v1.0")
	TagSourceInferred
)

// CanonicalTag represents a pre-split canonical tag for efficient processing
type CanonicalTag struct {
	Type   TagType
	Value  TagValue
	Source TagSource // Where the tag was extracted from during parsing
}

// String returns the full tag in "type:value" format
func (t CanonicalTag) String() string {
	if t.Value == "" {
		return string(t.Type)
	}
	return string(t.Type) + ":" + string(t.Value)
}

// PropertyTypeTag returns the canonical TypeTag string for a property tag value.
func PropertyTypeTag(value TagValue) string {
	return string(TagTypeProperty) + ":" + string(value)
}

// IsArtPropertyTypeTag reports whether a property TypeTag points at a media
// file shown alongside a game: an image, a video or a manual. Descriptions and
// identifiers are not art.
func IsArtPropertyTypeTag(typeTag string) bool {
	return strings.HasPrefix(typeTag, PropertyTypeTag("image-")) ||
		typeTag == PropertyTypeTag(TagPropertyVideo) ||
		typeTag == PropertyTypeTag(TagPropertyManual)
}

// Dynamic scraper tag-type prefixes. IsScannerOwnedType matches on these, so
// they are named rather than reconstructed from empty-ID type calls.
const (
	ScraperTypePrefix    = "scraper."
	ScraperRunTypePrefix = "scraper-run."
)

// ScraperType returns the dynamic tag type used by a scraper's sentinel tag.
func ScraperType(scraperID string) TagType {
	return TagType(ScraperTypePrefix + scraperID)
}

// ScraperTypeTag returns the full sentinel TypeTag string for a scraper.
func ScraperTypeTag(scraperID string) string {
	return CanonicalTag{Type: ScraperType(scraperID), Value: TagScraperScraped}.String()
}

// ScraperRunType returns the dynamic tag type used to mark media completed
// during one persisted scraper run.
func ScraperRunType(scraperID string) TagType {
	return TagType(ScraperRunTypePrefix + scraperID)
}

// ScraperRunTypeTag returns the full run marker TypeTag string for a scraper run.
func ScraperRunTypeTag(scraperID, runID string) string {
	return CanonicalTag{Type: ScraperRunType(scraperID), Value: TagValue(runID)}.String()
}

// Tag type constants - these define the top-level categories for our hierarchical tag system
// Format: Type defines the category, tags within each type use colon-separated hierarchies
const (
	TagTypeInput         TagType = "input"         // Input devices and controls
	TagTypePlayers       TagType = "players"       // Player count and modes
	TagTypeGenre         TagType = "genre"         // Game genre and subgenres
	TagTypeAddon         TagType = "addon"         // External peripherals and add-ons
	TagTypeEmbedded      TagType = "embedded"      // Embedded chips and internal hardware
	TagTypeSave          TagType = "save"          // Save mechanism
	TagTypeArcadeBoard   TagType = "arcadeboard"   // Arcade board types
	TagTypeCabinet       TagType = "cabinet"       // Arcade cabinet orientation
	TagTypeProtection    TagType = "protection"    // Arcade copy-protection state
	TagTypeCompatibility TagType = "compatibility" // System compatibility tags
	TagTypeSupplement    TagType = "supplement"    // Supplementary content (dlc, update, expansion, theme, avatar)
	TagTypeDistribution  TagType = "distribution"  // Digital distribution platform (virtual-console, wiiware, xblig)
	TagTypeDisc          TagType = "disc"          // Disc number for multi-disc games
	TagTypeDiscTotal     TagType = "disctotal"     // Total number of discs in a multi-disc set
	TagTypeBased         TagType = "based"         // Based on (movie, manga, etc.)
	TagTypeSearch        TagType = "search"        // Search metadata (franchises, features, orientation)
	TagTypeMultigame     TagType = "multigame"     // Multi-game compilations
	TagTypeReboxed       TagType = "reboxed"       // Re-releases and special editions
	TagTypePort          TagType = "port"          // Ported from other platforms
	TagTypeLang          TagType = "lang"          // Language
	TagTypeUnfinished    TagType = "unfinished"    // Development status (alpha, beta, demo, proto)
	TagTypeRerelease     TagType = "rerelease"     // Digital re-releases and collections
	TagTypeRev           TagType = "rev"           // Revision/version number
	TagTypeSet           TagType = "set"           // Set number
	TagTypeAlt           TagType = "alt"           // Alternate version
	TagTypeUnlicensed    TagType = "unlicensed"    // Unlicensed/bootleg/hacks
	TagTypePatch         TagType = "patch"         // Applied ROM patches and modifications
	TagTypeMameParent    TagType = "mameparent"    // MAME parent ROM relationship
	TagTypeMameStatus    TagType = "mamestatus"    // MAME's driver status for a set (good, imperfect, preliminary)
	TagTypeRegion        TagType = "region"        // Release region
	TagTypeYear          TagType = "year"          // Release year
	TagTypeBuildDate     TagType = "builddate"     // Romset/build date (YYYY-MM-DD); MiSTer arcade YYMMDD
	TagTypeSeason        TagType = "season"        // TV show season number
	TagTypeEpisode       TagType = "episode"       // TV show episode number
	TagTypeTrack         TagType = "track"         // Music track number
	TagTypeIssue         TagType = "issue"         // Comic/magazine issue number
	TagTypeVolume        TagType = "volume"        // Comic/manga/book volume number
	TagTypeVideo         TagType = "video"         // Video format (NTSC, PAL, etc.)
	TagTypeCopyright     TagType = "copyright"     // Copyright status (TOSEC)
	TagTypeDump          TagType = "dump"          // Dump quality/status
	TagTypeMedia         TagType = "media"         // Media type (disc, disk, tape, etc.)
	TagTypeExtension     TagType = "extension"     // File extension
	TagTypeEdition       TagType = "edition"       // Edition markers (version/edition words)
	TagTypePerspective   TagType = "perspective"   // Camera perspective and view angle
	TagTypeArt           TagType = "art"           // Art style and visual presentation
	TagTypeAccessibility TagType = "accessibility" // Accessibility features
	TagTypeUnknown       TagType = "unknown"       // Unknown tags
	TagTypeDeveloper     TagType = "developer"     // Game developer (studio that made the game)
	TagTypePublisher     TagType = "publisher"     // Game publisher (company that released the game)
	TagTypeCredit        TagType = "credit"        // Company credit with unspecified developer/publisher role
	TagTypeRelease       TagType = "release"       // Distribution/release status (homebrew, unreleased, reissue, etc.)
	TagTypeProperty      TagType = "property"      // Static content property (description, artwork paths, video paths)
	TagTypeRating        TagType = "rating"        // Numeric rating (scraped, stored as integer 0-100)
	TagTypeCriticRating  TagType = "criticrating"  // Critics' aggregate score (scraped, integer 0-100)
	TagTypeAgeRating     TagType = "agerating"     // Content rating board and level (esrb:t, pegi:12)
	TagTypeTheme         TagType = "theme"         // Subject (sports:golf, horror); parent written with child

	// Films, TV and music. A type that only fits one medium carries its
	// prefix (filmgenre, musicgenre); a media-neutral one is shared.
	TagTypeFilmGenre     TagType = "filmgenre"     // Film and TV genre (TMDB and TheTVDB genres)
	TagTypeMusicGenre    TagType = "musicgenre"    // AllMusic's top-level music genre
	TagTypeMusicStyle    TagType = "musicstyle"    // Any other music genre or style, free text
	TagTypeMusicTheme    TagType = "musictheme"    // AllMusic theme (road-trip, heartbreak)
	TagTypeMusicMood     TagType = "musicmood"     // AllMusic mood (laid-back-mellow)
	TagTypeDirector      TagType = "director"      // Film or episode director, free text
	TagTypeWriter        TagType = "writer"        // Film or episode writer, free text
	TagTypeCast          TagType = "cast"          // Billed actor, free text; the first 15 only
	TagTypeArtist        TagType = "artist"        // Performing artist of a song or album, free text
	TagTypeAlbumArtist   TagType = "albumartist"   // Album's credited artist, free text
	TagTypeAlbum         TagType = "album"         // Album a song is on, free text
	TagTypeCountry       TagType = "country"       // Country of production, ISO 3166-1 (or 3166-3) code
	TagTypeResolution    TagType = "resolution"    // Video resolution class of a file (1080p, 4k)
	TagTypeHDR           TagType = "hdr"           // HDR format of a file's video (hdr10, dolbyvision)
	TagTypeAudioChannels TagType = "audiochannels" // Channel layout of a file's audio tracks (5-1)
	TagTypeVideoCodec    TagType = "videocodec"    // Codec of a file's video (h264, hevc)
	TagTypeAudioCodec    TagType = "audiocodec"    // Codec of a file's audio tracks (aac, truehd)
	TagTypeAudioLang     TagType = "audiolang"     // Language of a file's audio tracks, as lang values
	TagTypeSubtitle      TagType = "subtitle"      // Subtitle language of a file, as lang values
	TagTypeAchievements  TagType = "achievements"  // Achievement service with a set for the file
	TagTypePinball       TagType = "pinball"       // Pinball machine type (electromechanical, solidstate)
	TagTypeDesigner      TagType = "designer"      // Game designer, free text
	TagTypeCollection    TagType = "collection"    // Film, show or music collection, free text
	TagTypeComposer      TagType = "composer"      // Composer of a song or score, free text
	TagTypeProducer      TagType = "producer"      // Producer of a film, show or song, free text
	TagTypeShowStatus    TagType = "showstatus"    // Whether a TV show is continuing, ended or cancelled
	TagTypeAlbumType     TagType = "albumtype"     // MusicBrainz release group type (album, ep, live)
	TagTypeUser          TagType = "user"
)

const (
	TagUserFavorite  TagValue = "favorite"
	TagUserHidden    TagValue = "hidden"
	TagUserLiked     TagValue = "liked"
	TagUserDisliked  TagValue = "disliked"
	TagUserPlayLater TagValue = "playlater"
	// TagUserDeckPrefix leads a deck membership tag: user:deck:<deck id>.
	TagUserDeckPrefix = "deck:"
)

// UtilityTags are non-metadata tags the browse grid renders directly (the
// user's flags on an entry) and are therefore always attached to browse
// results. All other (metadata) tags are excluded from browse and fetched on
// demand via media.meta. Add an entry here when the grid renders a new tag.
// Deck membership tags are an unbounded set and are read through filters or
// media.meta instead.
var UtilityTags = []CanonicalTag{
	{Type: TagTypeUser, Value: TagUserFavorite},
	{Type: TagTypeUser, Value: TagUserHidden},
	{Type: TagTypeUser, Value: TagUserLiked},
	{Type: TagTypeUser, Value: TagUserDisliked},
	{Type: TagTypeUser, Value: TagUserPlayLater},
}

// MutableUserTags are the user tags a client may add or remove directly.
// Deck membership is managed through the decks methods.
var MutableUserTags = []TagValue{
	TagUserFavorite, TagUserHidden, TagUserLiked, TagUserDisliked, TagUserPlayLater,
}

// LocalOnlyUserTags are user tags that describe this device only and are
// never sent to a linked online account.
var LocalOnlyUserTags = []TagValue{TagUserHidden}

// IsMutableUserTag reports whether a user tag value may be set by a client.
func IsMutableUserTag(value TagValue) bool {
	for _, v := range MutableUserTags {
		if v == value {
			return true
		}
	}
	return false
}

// IsLocalOnlyUserTag reports whether a user tag value stays on this device.
func IsLocalOnlyUserTag(value TagValue) bool {
	for _, v := range LocalOnlyUserTags {
		if v == value {
			return true
		}
	}
	return false
}

// DeckTag returns the user tag value that marks membership of one deck.
func DeckTag(deckID string) TagValue {
	return TagValue(TagUserDeckPrefix + deckID)
}

// ParseDeckTag returns the deck ID a user tag value names, if it is a deck
// membership tag.
func ParseDeckTag(value TagValue) (deckID string, ok bool) {
	after, found := strings.CutPrefix(string(value), TagUserDeckPrefix)
	if !found || after == "" {
		return "", false
	}
	return after, true
}

// Tag Format:
//   - Flat tags: Just the value (e.g., "trackball", "quiz")
//   - Hierarchical tags: Colon-separated (e.g., "joystick:4", "sports:wrestling")
//   - All values are normalized (lowercase, spaces→dashes, no periods)
//
// Multi-language tags:
//   Filenames can specify multiple languages using either comma or plus separators:
//   - No-Intro format: "(En,Fr,De)" → generates lang:en, lang:fr, lang:de
//   - TOSEC format:    "(En+Fr+De)" → generates lang:en, lang:fr, lang:de
//   Both formats are dynamically parsed and produce individual language tags.
//   Minimum 2 languages required for multi-language detection.
//
// Our format differs from GameDataBase (#type:subtag>value) by using colons throughout
// for simplicity, but the taxonomy and tag values are directly inspired by their work.

// NormalizeTag normalizes a tag string for consistent querying and storage.
// Delegates to go-zapscript's implementation.
var NormalizeTag = zapscript.NormalizeTag

var CanonicalTagDefinitions = sync.OnceValue(func() map[TagType][]TagValue {
	return map[TagType][]TagValue{
		TagTypeInput: {
			// Joystick types
			// - 2h/2v: 2-way horizontal/vertical (e.g., Pong paddles)
			// - 3/4/8: Number of directional positions
			// - double: Two joysticks (e.g., twin-stick shooters)
			// - rotary: Rotates continuously (e.g., Tempest spinner)
			TagInputJoystick2H, TagInputJoystick2V, TagInputJoystick3, TagInputJoystick4, TagInputJoystick8,
			TagInputJoystickDouble, TagInputJoystickRotary,

			// Other input devices
			TagInputStickTwin, TagInputTrackball, TagInputPaddle, TagInputSpinner, TagInputWheel, TagInputDial,
			TagInputLightgun, TagInputOptical,

			// Positional controls - crank-based controls with fixed positions
			TagInputPositional2, TagInputPositional3, TagInputPositional4,

			// Buttons - number of in-game action buttons
			// Note: pneumatic = air-pressure activated button (arcade boxing games)
			TagInputButtons1, TagInputButtons2, TagInputButtons3, TagInputButtons4, TagInputButtons5, TagInputButtons6,
			TagInputButtons7, TagInputButtons8, TagInputButtons10, TagInputButtons11, TagInputButtons12,
			TagInputButtons13, TagInputButtons14, TagInputButtons15, TagInputButtons16, TagInputButtons19,
			TagInputButtons20, TagInputButtons23, TagInputButtons27, TagInputButtonsPneumatic,

			// Pedals - foot controls
			TagInputPedals1, TagInputPedals2,

			// Keyboard input
			TagInputKeyboard, TagInputKeyboardMahjong,

			// Touchscreen input
			TagInputTouchscreen, TagInputTouchscreenResistive, TagInputTouchscreenCapacitive,

			// Other input types
			TagInputPuncher, // Physical punching bag input
			TagInputMotion,  // Motion detection/accelerometer,
			TagInputAccelerometer, TagInputButtons, TagInputButtons9,
			TagInputDDRPad, TagInputHRM, TagInputJoystick,
			TagInputPedals, TagInputPedals3, TagInputPositional,
			TagInputPuncher6, TagInputPuncher7, TagInputStick,
			TagInputJoystick16, TagInputJoystick5, TagInputJoystickTriple,
			TagInputMouse, TagInputKeypad, TagInputKeyboardHanafuda, TagInputKeyboardGambling,
		},
		TagTypePlayers: {
			// Player counts
			TagPlayers1, TagPlayers2, TagPlayers3, TagPlayers4, TagPlayers5, TagPlayers6,
			TagPlayers7, TagPlayers8, TagPlayers9, TagPlayers10, TagPlayers12, TagPlayers16,
			TagPlayers32, TagPlayers64,

			// Player modes
			TagPlayersMMO,          // Massively multiplayer online
			TagPlayersVS,           // Versus/competitive
			TagPlayersCoop,         // Cooperative
			TagPlayersAlt,          // Alternating turns
			TagPlayersSimultaneous, // Simultaneous play
			TagPlayersSplitscreen,  // Split screen
		},

		TagTypeGenre: {
			// Genre hierarchy uses 1-2 levels: "genre" or "genre:subgenre"
			// Examples: "action", "action:platformer", "sports:wrestling"
			// Action
			TagGameGenreAction, TagGameGenreActionPlatformer, TagGameGenreActionMaze,
			TagGameGenreActionBlockbreaker, TagGameGenreActionRunAndGun, TagGameGenreActionHackAndSlash,
			TagGameGenreActionMetroidvania, TagGameGenreActionRoguelite,
			// Arcade-style games, IGDB's Arcade genre
			TagGameGenreArcade,
			// Adventure
			TagGameGenreAdventure, TagGameGenreAdventurePointClick, TagGameGenreAdventureVisualNovel,
			TagGameGenreAdventureSurvivalHorror, TagGameGenreAdventureText,
			// Board games - digital versions of classic board/card games
			TagGameGenreBoard, TagGameGenreBoardCards, TagGameGenreBoardHanafuda,
			TagGameGenreBoardChess, TagGameGenreBoardShougi,
			TagGameGenreBoardGo, TagGameGenreBoardMahjong, TagGameGenreBoardReversi, TagGameGenreBoardOthello,
			TagGameGenreBoardBackgammon, TagGameGenreBoardParty, TagGameGenreBoardJankenpon,

			// Fighting
			TagGameGenreBrawler,       // Beat'em up (Streets of Rage, Double Dragon)
			TagGameGenreFighting,      // Fighting games
			TagGameGenreFightingMelee, // Close-quarters fighting

			// Minigames
			TagGameGenreMinigames,

			// Parlor games - arcade/amusement games
			TagGameGenreParlor, TagGameGenreParlorPinball, TagGameGenreParlorJackpot, TagGameGenreParlorPachinko,
			TagGameGenreParlorDarts, TagGameGenreParlorBowling, TagGameGenreParlorBilliards,
			TagGameGenreParlorMogurataiji, // Whac-A-Mole
			TagGameGenreParlorKiddieride,  // Coin-operated kiddie rides
			TagGameGenreParlorMechanical,  // Mechanical arcade games
			// Quiz
			TagGameGenreQuiz,

			// Racing
			TagGameGenreRacing, TagGameGenreRacingCombat, TagGameGenreRacingDriving,

			// RPG - Role-Playing Game
			TagGameGenreRPG,
			TagGameGenreRPGAction,         // Action RPG
			TagGameGenreRPGJapanese,       // JRPG (Japanese RPG)
			TagGameGenreRPGStrategy,       // Strategy RPG / Tactical RPG
			TagGameGenreRPGDungeonCrawler, // Dungeon crawler
			TagGameGenreRPGMMO,            // MMO RPG

			// Rhythm
			TagGameGenreRhythm, TagGameGenreRhythmKaraoke, TagGameGenreRhythmDance,

			// Shoot'em up (shmup)
			TagGameGenreShmup,
			TagGameGenreShmupHorizontal, // Horizontal scrolling
			TagGameGenreShmupVertical,   // Vertical scrolling
			TagGameGenreShmupIsometric,  // Isometric
			TagGameGenreShmupDanmaku,    // Bullet hell
			// Shooting
			TagGameGenreShooting, TagGameGenreShootingGallery, TagGameGenreShootingRail,
			TagGameGenreShootingFPS, TagGameGenreShootingTPS, TagGameGenreShootingBattleRoyale,
			// Puzzle
			TagGameGenrePuzzle, TagGameGenrePuzzleDrop, TagGameGenrePuzzleMind,
			// Simulation
			TagGameGenreSim, TagGameGenreSimStrategy, TagGameGenreSimCardgame,
			TagGameGenreSimFlight, TagGameGenreSimTrain, TagGameGenreSimDate, TagGameGenreSimOtome,
			TagGameGenreSimLife, TagGameGenreSimFarm, TagGameGenreSimPet, TagGameGenreSimFishing,
			TagGameGenreSimGod, TagGameGenreSimDerby, TagGameGenreSimBuilding, TagGameGenreSimCooking,
			// Sports
			TagGameGenreSports, TagGameGenreSportsSoccer, TagGameGenreSportsBasketball,
			TagGameGenreSportsBaseball, TagGameGenreSportsVolleyball, TagGameGenreSportsRugby,
			TagGameGenreSportsFootball, TagGameGenreSportsDodgeball, TagGameGenreSportsHockey,
			TagGameGenreSportsSkiing, TagGameGenreSportsSkateboarding, TagGameGenreSportsSnowboarding,
			TagGameGenreSportsTennis, TagGameGenreSportsPingpong, TagGameGenreSportsPaddle,
			TagGameGenreSportsSquash, TagGameGenreSportsBadminton, TagGameGenreSportsFlyingdisc,
			TagGameGenreSportsCycling, TagGameGenreSportsFormula1,
			TagGameGenreSportsRally, TagGameGenreSportsNascar, TagGameGenreSportsMotoGP, TagGameGenreSportsMotocross,
			TagGameGenreSportsKarting, TagGameGenreSportsJetski, TagGameGenreSportsGolf, TagGameGenreSportsCricket,
			TagGameGenreSportsBoxing, TagGameGenreSportsKickboxing, TagGameGenreSportsWrestling, TagGameGenreSportsSumo,
			TagGameGenreSportsKarate, TagGameGenreSportsJudo, TagGameGenreSportsKendo, TagGameGenreSportsTaekwondo,
			TagGameGenreSportsMMA, TagGameGenreSportsDecathlon, TagGameGenreSportsRunning, TagGameGenreSportsArchery,
			TagGameGenreSportsSwimming, TagGameGenreSportsRowing, TagGameGenreSportsKayak, TagGameGenreSportsSurf,
			// Not a game - software/applications that aren't games
			TagGameGenreNotAGame,
			TagGameGenreNotAGameEducational, // Educational software
			TagGameGenreNotAGameDrawing,     // Drawing/paint programs
			TagGameGenreNotAGamePopcorn,     // Popcorn vending machines (arcade)
			TagGameGenreNotAGamePurikura,    // Photo sticker booths
			TagGameGenreNotAGameRedemption,  // Ticket redemption games
			TagGameGenreNotAGameMedia,       // Media playback
			TagGameGenreNotAGameMagazine,    // Digital magazines
			TagGameGenreNotAGameApplication, // General applications
			TagGameGenreNotAGameTest,        // Test/diagnostic software
			TagGameGenreNotAGameSDK,         // Software development kits
			TagGameGenreNotAGameSlideshow,   // Picture slideshows
			TagGameGenreNotAGameSound,       // Audio-only content,
			TagGameGenreSimManagement, TagGameGenreSportsRoller,
			TagGameGenreParlorCasino, TagGameGenreSimVehicle,
			TagGameGenreBoardCheckers, TagGameGenreBoardXiangqi, TagGameGenreBoardRenju, TagGameGenreBoardBingo,
			TagGameGenreNotAGameDemoscene, // Tech and scene demos
		},

		TagTypeAddon: {
			// External peripherals and add-ons recommended or required for gameplay.
			// Organized by: peripheral, controller, lightgun, mouse, keyboard, multitap,
			// link (cables), expansion, lockon, backup, online, and miscellaneous.
			// Peripherals
			TagAddonPeripheralMegaCD, TagAddonPeripheralSuper32X, TagAddonPeripheralDisksystem,
			TagAddonPeripheralSufami, TagAddonPeripheral64DD, TagAddonPeripheralCDROMROM,
			// Controllers
			TagAddonControllerBikehandle, TagAddonControllerPaddlecontrol, TagAddonControllerSportspad,
			TagAddonController6Button, TagAddonControllerActivator, TagAddonController3DPad,
			TagAddonControllerMissionstick, TagAddonControllerTwinstick, TagAddonControllerArcaderacer,
			TagAddonControllerXE1AP, TagAddonControllerAvenuepad3, TagAddonControllerAvenuepad6,
			TagAddonController10Key, TagAddonControllerSBOM, TagAddonControllerArkanoid,
			TagAddonControllerFamilytrainerA, TagAddonControllerFamilytrainerB, TagAddonControllerReeladapter,
			TagAddonControllerPowerglove, TagAddonControllerMahjong, TagAddonControllerHypershot,
			TagAddonControllerDDR, TagAddonControllerTaikanfamicom, TagAddonControllerHardwarebike,
			TagAddonControllerPachinko, TagAddonControllerHissatsupachinko, TagAddonControllerPashislot,
			TagAddonControllerSankyoff, TagAddonControllerHoritrack, TagAddonControllerUforce,
			TagAddonControllerSmash, TagAddonControllerDenshadego, TagAddonControllerComputrainer,
			TagAddonControllerLifefitness, TagAddonControllerTaptapmat, TagAddonControllerTeevgolf,
			TagAddonControllerLasabirdie, TagAddonControllerGrip, TagAddonControllerTsurikon64,
			TagAddonControllerPartytap, TagAddonControllerClimberstick, TagAddonControllerJuujikeycover,
			TagAddonControllerDDRGB, TagAddonControllerFullchanger,
			// Light guns
			TagAddonLightgunLightphaser, TagAddonLightgunMenacer, TagAddonLightgunVirtuagun,
			TagAddonLightgunZapper, TagAddonLightgunSuperscope, TagAddonLightgunJustifier,
			TagAddonLightgunLaserscope, TagAddonLightgunBandaihypershot, TagAddonLightgunGamegun,
			TagAddonLightgunAP74,
			// Mouse
			TagAddonMouseMD, TagAddonMouseSaturn, TagAddonMouseSFC, TagAddonMousePCE, TagAddonMousePCFX,
			TagAddonMouseN64,
			// Keyboard
			TagAddonKeyboardSaturn, TagAddonKeyboardFC, TagAddonKeyboardN64, TagAddonKeyboardWorkboy,
			// Multitap
			TagAddonMultitapSegatap, TagAddonMultitap6Player, TagAddonMultitap4PlayersAdaptor,
			TagAddonMultitapSuper, TagAddonMultitapPCE, TagAddonMultitap4WayPlay,
			// Link cables
			TagAddonLinkTaisencable, TagAddonLinkTaisensaturn, TagAddonLinkGamelinkcable,
			TagAddonLinkFourplayeradapter, TagAddonLinkComcable, TagAddonLinkLinkup,
			TagAddonLinkNGPLink, TagAddonLinkRadiounitwireless, TagAddonLinkSetsuzoku,
			TagAddonLinkSenyoucord, TagAddonLinkBB2Interface, TagAddonLinkVoicerkun,
			TagAddonLinkMidiinterface,
			// Expansion
			TagAddonExpansionFMSoundunit, TagAddonExpansionROMCartridge, TagAddonExpansionRAMCartridge1M,
			TagAddonExpansionRAMCartridge4M, TagAddonExpansionMoviecard, TagAddonExpansionMemorypak,
			TagAddonExpansionSamegame, TagAddonExpansionExpansionpak, TagAddonExpansionMegaLD,
			TagAddonExpansionLDROMROM, TagAddonExpansionSupersystemcard, TagAddonExpansionArcadecard,
			TagAddonExpansionGamesexpresscard,
			// Lock-on
			TagAddonLockonSupergameboy, TagAddonLockonTransferpak, TagAddonLockonDatach,
			TagAddonLockonDeckenhancer, TagAddonLockonOyagame, TagAddonLockonQtai,
			TagAddonLockonKaraokestudio, TagAddonLockonSXT2, TagAddonLockonTristar,
			// Backup
			TagAddonBackupBackupramcart, TagAddonBackupPowermemory, TagAddonBackupFDDSaturn,
			TagAddonBackupControllerpak, TagAddonBackupSmartmediacard, TagAddonBackupDatarecorder,
			TagAddonBackupBattlebox, TagAddonBackupTennokoe, TagAddonBackupMemorybase128,
			TagAddonBackupTurbofile,
			// Online
			TagAddonOnlineMegamodem, TagAddonOnlineMegaanser, TagAddonOnlineToshokan,
			TagAddonOnlineSegachannel, TagAddonOnlineSaturnmodem, TagAddonOnlineNetlink,
			TagAddonOnlineXband, TagAddonOnlineMeganet, TagAddonOnlineTeleplay,
			TagAddonOnlineNetworksystem, TagAddonOnlineNDM24, TagAddonOnlineSatellaview,
			TagAddonOnlineNintendopower, TagAddonOnlineSeganet, TagAddonOnlineRandnetmodem,
			// Other addons
			TagAddonVibrationRumblepak,
			TagAddonGlasses3DGlasses, TagAddonGlassesSegaVR, TagAddonGlasses3DSystem, TagAddonGlasses3DGoggle,
			TagAddonMicFC, TagAddonMicN64, TagAddonMicVRS,
			TagAddonDrawingGraphicboard, TagAddonDrawingIllustbooster, TagAddonDrawingOekakids,
			TagAddonHealthCatalyst, TagAddonHealthBiosensor,
			TagAddonMidiMiracle, TagAddonMidiPianokeyboard, TagAddonMidiMT32,
			TagAddonRobGyro, TagAddonRobBlock,
			TagAddonPrinterPocketprinter, TagAddonPrinterPrintbooster,
			TagAddonBarcodeBarcodeboy, TagAddonBarcodeBarcodereader,
			TagAddonLinkMobileadaptergb,
			TagAddonGlassesMVD,
			TagAddonLEDPowerantenna, TagAddonLEDBugsensor,
			TagAddonPocketsakura, TagAddonSpectrumcommunicator,
			TagAddonRSS, TagAddonPocketcamera, TagAddonCapturecassette,
			TagAddonPhotoreader, TagAddonDevelobox, TagAddonTeststation,
			TagAddonBackup, TagAddonController, TagAddonDrawing,
			TagAddonExpansion, TagAddonGlasses, TagAddonHealth,
			TagAddonKeyboard, TagAddonLED, TagAddonLightgun,
			TagAddonLink, TagAddonLinkGbacable, TagAddonLinkGbalinkcable,
			TagAddonLinkJoycarry, TagAddonLinkWirelessadapter, TagAddonLockon,
			TagAddonMic, TagAddonMIDI, TagAddonMouse,
			TagAddonMultitap, TagAddonOnline, TagAddonOnlineNetcard,
			TagAddonPeripheral, TagAddonPrinter, TagAddonReader,
			TagAddonReaderBattlechip, TagAddonReaderCardereader, TagAddonReaderCardereaderplus,
			TagAddonReaderMultipluston, TagAddonROB, TagAddonVibration,
		},
		TagTypeEmbedded: {
			// Embedded extra hardware inside the cartridge itself.
			// Includes backup systems (save memory), enhancement chips, and special slots.

			// Backup systems - save memory types
			TagEmbeddedBackupBattery, TagEmbeddedBackupFlashRAM, TagEmbeddedBackupFeRAM, TagEmbeddedBackupEEPROM,

			// Enhancement chips - extra processors/coprocessors
			TagEmbeddedChipRAM, TagEmbeddedChipRTC, TagEmbeddedChipSVP, TagEmbeddedChipMMC5,
			TagEmbeddedChipDSP1, TagEmbeddedChipDSP1A, TagEmbeddedChipDSP1B, TagEmbeddedChipDSP2,
			TagEmbeddedChipDSP3, TagEmbeddedChipDSP4,
			TagEmbeddedChipSA1, TagEmbeddedChipSDD1, TagEmbeddedChipSFX1, TagEmbeddedChipSFX2,
			TagEmbeddedChipOBC1,
			TagEmbeddedChipVRC6, TagEmbeddedChipVRC7, TagEmbeddedChipN163, TagEmbeddedChipFME7,
			TagEmbeddedChip5A, TagEmbeddedChip5B,
			TagEmbeddedChipM50805, TagEmbeddedChip7755, TagEmbeddedChip7756, TagEmbeddedChipCX4,
			TagEmbeddedChipSPC7110,
			TagEmbeddedChipST010, TagEmbeddedChipST011, TagEmbeddedChipST018,

			// Slots - physical connectors/ports built into the cartridge
			TagEmbeddedSlotRJ11,       // RJ-11 telephone port (Xband modem)
			TagEmbeddedSlotJCart,      // Codemasters J-Cart (controller ports on cart)
			TagEmbeddedSlotLockon,     // Sonic & Knuckles lock-on technology
			TagEmbeddedSlotKogame,     // Sunsoft child cartridge slot
			TagEmbeddedSlotGameboy,    // GameBoy cartridge slot
			TagEmbeddedSlotGamelink,   // Link cable port
			TagEmbeddedSlotSmartmedia, // SmartMedia card slot

			// Vibration - built into the cartridge
			TagEmbeddedVibrationRumble,

			// Motion
			TagEmbeddedAccelerometer,

			// Other embedded hardware
			TagEmbeddedLED,         // LED indicator
			TagEmbeddedGBKiss,      // Hudson GB Kiss (IR communication)
			TagEmbeddedPocketsonar, // Bandai Pocket Sonar (fishing game sonar),
			TagEmbeddedBackup, TagEmbeddedChip, TagEmbeddedChipFlashdacs,
			TagEmbeddedHealth, TagEmbeddedHealthBloodglucose, TagEmbeddedMotion,
			TagEmbeddedMotionGyroscope, TagEmbeddedSlot, TagEmbeddedSlotAAABattery,
			TagEmbeddedSlotCompactflash, TagEmbeddedUVSensor, TagEmbeddedVibration,
		},
		TagTypeSave: {
			TagSaveBackup,   // Battery/memory-based save system
			TagSavePassword, // Password-based progression (no save memory)
		},

		TagTypeCabinet: {
			// Arcade cabinet orientation
			TagCabinetUpright, TagCabinetCocktail, TagCabinetCabaret, TagCabinetSitdown,
		},

		TagTypeProtection: {
			// Arcade copy-protection state (chip family only)
			TagProtectionNone, TagProtectionFD1094, TagProtectionFD1089, TagProtection8751,
			TagProtectionMC8123, TagProtectionEncrypted, TagProtectionDecrypted,
		},

		TagTypeArcadeBoard: {
			// Arcade system boards - specific hardware platforms for arcade games
			// CAPCOM
			TagArcadeBoardCapcomCPS, TagArcadeBoardCapcomCPSDash, TagArcadeBoardCapcomCPSChanger,
			TagArcadeBoardCapcomCPS2, TagArcadeBoardCapcomCPS3,
			// SEGA
			TagArcadeBoardSegaVicDual, TagArcadeBoardSegaG80, TagArcadeBoardSegaH1,
			TagArcadeBoardSegaVCO, TagArcadeBoardSegaSystem1, TagArcadeBoardSegaSystem2,
			TagArcadeBoardSegaSystem16,
			TagArcadeBoardSegaSystem16A, TagArcadeBoardSegaSystem16B, TagArcadeBoardSegaSystem16C,
			TagArcadeBoardSegaSystem18,
			TagArcadeBoardSegaSystem24, TagArcadeBoardSegaSystem32, TagArcadeBoardSegaMulti32,
			TagArcadeBoardSegaSystemC,
			TagArcadeBoardSegaSystemC2, TagArcadeBoardSegaSystemE, TagArcadeBoardSegaXBoard,
			TagArcadeBoardSegaYBoard, TagArcadeBoardSegaSTV,
			TagArcadeBoardSegaModel1,
			TagArcadeBoardSegaModel2A, TagArcadeBoardSegaModel2B, TagArcadeBoardSegaModel2C,
			TagArcadeBoardSegaModel3,
			TagArcadeBoardSegaModel3S15, TagArcadeBoardSegaModel3S2, TagArcadeBoardSegaModel3S21,
			TagArcadeBoardSegaNaomi,
			TagArcadeBoardSegaMegaplay, // Sega MegaPlay
			// Irem
			TagArcadeBoardIremM10, TagArcadeBoardIremM15, TagArcadeBoardIremM27, TagArcadeBoardIremM52,
			TagArcadeBoardIremM57, TagArcadeBoardIremM58,
			TagArcadeBoardIremM62, TagArcadeBoardIremM63, TagArcadeBoardIremM72, TagArcadeBoardIremM75,
			TagArcadeBoardIremM77, TagArcadeBoardIremM81,
			TagArcadeBoardIremM82, TagArcadeBoardIremM84, TagArcadeBoardIremM85, TagArcadeBoardIremM90,
			TagArcadeBoardIremM92, TagArcadeBoardIremM97, TagArcadeBoardIremM107,
			// SNK
			TagArcadeBoardSNKMVS,
			// Taito
			TagArcadeBoardTaitoXSystem, TagArcadeBoardTaitoBSystem, TagArcadeBoardTaitoHSystem,
			TagArcadeBoardTaitoLSystem,
			TagArcadeBoardTaitoZSystem, TagArcadeBoardTaitoOSystem, TagArcadeBoardTaitoF1System,
			TagArcadeBoardTaitoF2System,
			TagArcadeBoardTaitoF3System, TagArcadeBoardTaitoLGSystem,
			// Toaplan
			TagArcadeBoardToaplanVersion1, TagArcadeBoardToaplanVersion2,
			// Jaleco
			TagArcadeBoardJalecoMegaSystem1,
			// Nichibutsu
			TagArcadeBoardNichibutsu,
			// Taiyo
			TagArcadeBoardTaiyo,
			// Tecfri
			TagArcadeBoardTecfriAmbush,
			// Tourvision
			TagArcadeBoardTourvision,
			// Nintendo
			TagArcadeBoardNintendoVS, TagArcadeBoardNintendoNSS,
			// Hardware families named by arcade catalogs
			// Alpha Denshi
			TagArcadeBoardAlphaDenshiChampionBaseBall,
			// Atari
			TagArcadeBoardAtariBattleZone, TagArcadeBoardAtariCentipede, TagArcadeBoardAtariGauntlet,
			TagArcadeBoardAtariKlax, TagArcadeBoardAtariMissileCommand, TagArcadeBoardAtariSystem1,
			TagArcadeBoardAtariSystem2,
			// Blue Print
			TagArcadeBoardBluePrint,
			// Capcom
			TagArcadeBoardCapcomMitchell,
			// Cave
			TagArcadeBoardCave68000,
			// Cinematronics
			TagArcadeBoardCinematronicsJackTheGiantkiller, TagArcadeBoardCinematronicsLaserdisc,
			// Data East
			TagArcadeBoardDataEastActFancer, TagArcadeBoardDataEastBurgerTime, TagArcadeBoardDataEastCavemanNinja,
			TagArcadeBoardDataEastCrudeBuster, TagArcadeBoardDataEastDarkSeal, TagArcadeBoardDataEastDE0359,
			TagArcadeBoardDataEastDE0379, TagArcadeBoardDataEastDE0397, TagArcadeBoardDataEastDEC8,
			TagArcadeBoardDataEastDECOCassette, TagArcadeBoardDataEastDietGoGo, TagArcadeBoardDataEastDoubleWings,
			TagArcadeBoardDataEastKarnov, TagArcadeBoardDataEastMECM1, TagArcadeBoardDataEastPocketGal,
			TagArcadeBoardDataEastRohga, TagArcadeBoardDataEastSuperBurgerTime, TagArcadeBoardDataEastThunderZone,
			TagArcadeBoardDataEastTumblePop, TagArcadeBoardDataEastVaporTrail,
			// Exidy
			TagArcadeBoardExidyUniversalGameBoard2,
			// Gaelco
			TagArcadeBoardGaelcoBigKarnak,
			// Game Plan
			TagArcadeBoardGamePlan,
			// IGS
			TagArcadeBoardIGSPGM,
			// Jaleco
			TagArcadeBoardJalecoExerion, TagArcadeBoardJalecoGingaNinkyouden, TagArcadeBoardJalecoNaughtyBoy,
			TagArcadeBoardJalecoPsychic5,
			// Kaneko
			TagArcadeBoardKanekoGalsPanic,
			// Kiwako
			TagArcadeBoardKiwakoMrJong,
			// Konami
			TagArcadeBoardKonamiAjax, TagArcadeBoardKonamiAliens, TagArcadeBoardKonamiAsterix,
			TagArcadeBoardKonamiContra, TagArcadeBoardKonamiDoubleDribble, TagArcadeBoardKonamiGIJoe,
			TagArcadeBoardKonamiGradius3, TagArcadeBoardKonamiGreenBeret, TagArcadeBoardKonamiGX400,
			TagArcadeBoardKonamiJunoFirst, TagArcadeBoardKonamiRunAndGun, TagArcadeBoardKonamiScramble,
			TagArcadeBoardKonamiSimpsons, TagArcadeBoardKonamiSurpriseAttack, TagArcadeBoardKonamiThunderX,
			TagArcadeBoardKonamiTMNT, TagArcadeBoardKonamiTMNT2, TagArcadeBoardKonamiTutankham,
			TagArcadeBoardKonamiTwin16, TagArcadeBoardKonamiVendetta, TagArcadeBoardKonamiXMen,
			// Kyugo
			TagArcadeBoardKyugo,
			// Midway
			TagArcadeBoardMidway8080, TagArcadeBoardMidwayAstrocade, TagArcadeBoardMidwayMCR,
			TagArcadeBoardMidwayMCR1, TagArcadeBoardMidwayMCR2, TagArcadeBoardMidwayMCR3, TagArcadeBoardMidwayYUnit,
			// Namco
			TagArcadeBoardNamcoBaraduke, TagArcadeBoardNamcoGalaga, TagArcadeBoardNamcoGalaxian,
			TagArcadeBoardNamcoPacMan, TagArcadeBoardNamcoSuperPacMan, TagArcadeBoardNamcoSystem1,
			TagArcadeBoardNamcoSystem86,
			// Nichibutsu
			TagArcadeBoardNichibutsuArmedF, TagArcadeBoardNichibutsuGalivan, TagArcadeBoardNichibutsuTerraCresta,
			// Nintendo
			TagArcadeBoardNintendoAleck64, TagArcadeBoardNintendoDonkeyKong, TagArcadeBoardNintendoMarioBros,
			// Orca
			TagArcadeBoardOrcaVastar,
			// VEB Polytechnik
			TagArcadeBoardPolyPlay,
			// Psikyo
			TagArcadeBoardPsikyoSH2,
			// Sega
			TagArcadeBoardSegaBlockade, TagArcadeBoardSegaDottoriKun, TagArcadeBoardSegaOutRun,
			TagArcadeBoardSegaZaxxon,
			// Seibu Kaihatsu
			TagArcadeBoardSeibuBloodBros, TagArcadeBoardSeibuCabal, TagArcadeBoardSeibuDCon,
			TagArcadeBoardSeibuLegionnaire, TagArcadeBoardSeibuRaiden, TagArcadeBoardSeibuRaiden2,
			TagArcadeBoardSeibuToki,
			// SNK
			TagArcadeBoardSNK6502, TagArcadeBoardSNK68000, TagArcadeBoardSNKAlpha68K, TagArcadeBoardSNKTripleZ80,
			// Stern
			TagArcadeBoardSternBerzerk,
			// Pinball machine boards (MPUs)
			TagArcadeBoardAtariPinballGen1, TagArcadeBoardAtariPinballGen2, TagArcadeBoardAtariPinballGen3,
			TagArcadeBoardBallyAS251717, TagArcadeBoardBallyAS251735, TagArcadeBoardBallyAS2518133,
			TagArcadeBoardBally6803, TagArcadeBoardCapcomA0015405, TagArcadeBoardDataEastVersion1,
			TagArcadeBoardDataEastVersion2, TagArcadeBoardDataEastVersion3, TagArcadeBoardDataEastVersion3B,
			TagArcadeBoardGamePlanMPU2, TagArcadeBoardGottliebSystem1, TagArcadeBoardGottliebSystem80,
			TagArcadeBoardGottliebSystem80A, TagArcadeBoardGottliebSystem80B, TagArcadeBoardGottliebSystem3,
			TagArcadeBoardMultimorphicP3ROC, TagArcadeBoardPinheckSystem, TagArcadeBoardPlaymaticMPU4,
			TagArcadeBoardPlaymaticMPU5, TagArcadeBoardRecelSystem3, TagArcadeBoardSegaWhitestar,
			TagArcadeBoardSternSAM, TagArcadeBoardSternSPIKE, TagArcadeBoardSternSPIKE2,
			TagArcadeBoardSternWhitestar, TagArcadeBoardSternElectronicsM100, TagArcadeBoardSternElectronicsM200,
			TagArcadeBoardWilliamsSystem3, TagArcadeBoardWilliamsSystem4, TagArcadeBoardWilliamsSystem6,
			TagArcadeBoardWilliamsSystem6A, TagArcadeBoardWilliamsSystem7, TagArcadeBoardWilliamsSystem8,
			TagArcadeBoardWilliamsSystem9, TagArcadeBoardWilliamsSystem11, TagArcadeBoardWilliamsSystem11A,
			TagArcadeBoardWilliamsSystem11B, TagArcadeBoardWilliamsSystem11C, TagArcadeBoardWilliamsWPCAlpha,
			TagArcadeBoardWilliamsWPCDotMatrix, TagArcadeBoardWilliamsWPCFliptronics1,
			TagArcadeBoardWilliamsWPCFliptronics2, TagArcadeBoardWilliamsWPCDCS, TagArcadeBoardWilliamsWPCS,
			TagArcadeBoardWilliamsWPC95, TagArcadeBoardZaccariaGen1, TagArcadeBoardZaccariaGen2,
			// Sun Electronics
			TagArcadeBoardSunElectronicsArabian, TagArcadeBoardSunElectronicsKangaroo,
			// Taito
			TagArcadeBoardTaito8080, TagArcadeBoardTaitoArkanoid, TagArcadeBoardTaitoBubbleBobble,
			TagArcadeBoardTaitoDarius, TagArcadeBoardTaitoFairylandStory, TagArcadeBoardTaitoKickAndRun,
			TagArcadeBoardTaitoNewZealandStory, TagArcadeBoardTaitoNinjaWarriors, TagArcadeBoardTaitoNYCaptor,
			TagArcadeBoardTaitoQix, TagArcadeBoardTaitoSJSystem, TagArcadeBoardTaitoVolfied,
			TagArcadeBoardTaitoWarriorBlade,
			// Technos
			TagArcadeBoardTechnosBlockOut, TagArcadeBoardTechnosMatMania, TagArcadeBoardTechnosXaindSleena,
			// Tecmo
			TagArcadeBoardTecmoNinjaGaiden, TagArcadeBoardTecmoRygar, TagArcadeBoardTecmoSenjyo,
			TagArcadeBoardTecmoSolomonsKey, TagArcadeBoardTecmoTehkanWorldCup, TagArcadeBoardTehkanBombJack,
			// TIA-MC-1
			TagArcadeBoardTIAMC1,
			// Toaplan
			TagArcadeBoardToaplanSlapFight, TagArcadeBoardToaplanSnowBros, TagArcadeBoardToaplanTwinCobra,
			// Universal
			TagArcadeBoardUniversalCosmic, TagArcadeBoardUniversalCosmicGuerilla, TagArcadeBoardUniversalLadyBug,
			TagArcadeBoardUniversalMrDo,
			// Williams
			TagArcadeBoardWilliamsGen1, TagArcadeBoardWilliamsGen2,
			TagArcadeBoardCapcom, TagArcadeBoardIrem, TagArcadeBoardJaleco,
			TagArcadeBoardKonami, TagArcadeBoardKonami573, TagArcadeBoardKonami573A,
			TagArcadeBoardKonamiBubble, TagArcadeBoardKonamiCobra, TagArcadeBoardKonamiDJMain,
			TagArcadeBoardKonamiGV, TagArcadeBoardKonamiGX, TagArcadeBoardKonamiGX330,
			TagArcadeBoardKonamiGX361, TagArcadeBoardKonamiHornet, TagArcadeBoardKonamiM2,
			TagArcadeBoardKonamiNWKTR, TagArcadeBoardKonamiPolygonet, TagArcadeBoardKonamiUltra,
			TagArcadeBoardKonamiViper, TagArcadeBoardKonamiZR107, TagArcadeBoardMidway,
			TagArcadeBoardNamco, TagArcadeBoardNintendo, TagArcadeBoardSega,
			TagArcadeBoardSNK, TagArcadeBoardStern, TagArcadeBoardTaito,
			TagArcadeBoardTecfri, TagArcadeBoardToaplan, TagArcadeBoardVectorbeam,
			TagArcadeBoardNintendoPlaychoice10,
		},

		TagTypeCompatibility: {
			// SEGA systems
			TagCompatibilitySG1000, TagCompatibilitySG1000SC3000, TagCompatibilitySG1000Othello,
			TagCompatibilityMark3, TagCompatibilityMark3MyCard, TagCompatibilityMark3EPMyCard,
			TagCompatibilityMark3TheSegaCard,
			TagCompatibilityMark3TheMegaCartridge, TagCompatibilityMark3SilverCartridge,
			TagCompatibilityMark3GoldCartridge1,
			TagCompatibilityMark3GoldCartridge2, TagCompatibilityMark3GoldCartridge4,
			// Nintendo systems
			TagCompatibilityFamicom, TagCompatibilityFamicomPegasus,
			TagCompatibilityDisksystem, TagCompatibilityDisksystemDW,
			TagCompatibilityGameboy, TagCompatibilityGameboyMono, TagCompatibilityGameboyColor,
			TagCompatibilityGameboySGB, TagCompatibilityGameboyNP,
			TagCompatibilityGameboyInfrared, TagCompatibilityGameboyGBA,
			TagCompatibilityDSi,
			TagCompatibilitySuperfamicom, TagCompatibilitySuperfamicomHiROM, TagCompatibilitySuperfamicomLoROM,
			TagCompatibilitySuperfamicomExHiROM, TagCompatibilitySuperfamicomExLoROM, TagCompatibilitySuperfamicomNSS,
			TagCompatibilitySuperfamicomSoundlink, TagCompatibilitySuperfamicomNP, TagCompatibilitySuperfamicomGS,
			// NEC
			TagCompatibilityPCEngine, TagCompatibilityPCEngineSupergrafx,
			// SNK
			TagCompatibilityNeogeoPocket, TagCompatibilityNeogeoPocketMono, TagCompatibilityNeogeoPocketColor,
			// Amiga
			TagCompatibilityAmigaA500, TagCompatibilityAmigaA1000, TagCompatibilityAmigaA1200,
			TagCompatibilityAmigaA2000, TagCompatibilityAmigaA3000,
			TagCompatibilityAmigaA4000, TagCompatibilityAmigaA500Plus, TagCompatibilityAmigaA600,
			TagCompatibilityAmigaCD32, TagCompatibilityAmigaCDTV,
			TagCompatibilityAmigaOCS, TagCompatibilityAmigaECS, TagCompatibilityAmigaAGA,
			// Amiga combinations
			TagCompatibilityAmigaPlus2, TagCompatibilityAmigaPlus2A, TagCompatibilityAmigaPlus3,
			TagCompatibilityAmigaA1200A4000, TagCompatibilityAmigaA2000A3000, TagCompatibilityAmigaA2024,
			TagCompatibilityAmigaA2500A3000UX,
			TagCompatibilityAmigaA4000T, TagCompatibilityAmigaA500A1000A2000, TagCompatibilityAmigaA500A1000A2000CDTV,
			TagCompatibilityAmigaA500A1200, TagCompatibilityAmigaA500A1200A2000A4000, TagCompatibilityAmigaA500A2000,
			TagCompatibilityAmigaA500A600A2000, TagCompatibilityAmigaA570, TagCompatibilityAmigaA600HD,
			TagCompatibilityAmigaAGACD32, TagCompatibilityAmigaECSAGA, TagCompatibilityAmigaOCSAGA,
			// Atari
			TagCompatibilityAtariST, TagCompatibilityAtariSTE, TagCompatibilityAtariTT,
			TagCompatibilityAtariMegaST, TagCompatibilityAtariMegaSTE,
			TagCompatibilityAtari130XE, TagCompatibilityAtariExecutive,
			TagCompatibilityAtariSTEFalcon, // Atari combinations
			// MSX
			TagCompatibilityMSXTurboRGT, TagCompatibilityMSXTurboRST,
			// Commodore
			TagCompatibilityCommodorePlus4,
			// Primo
			TagCompatibilityPrimoPrimoA, TagCompatibilityPrimoPrimoA64, TagCompatibilityPrimoPrimoB,
			TagCompatibilityPrimoPrimoB64, TagCompatibilityPrimoProprimo,
			// ColecoVision
			TagCompatibilityColecoAdam,
			// Apple II
			TagCompatibilityApple2Plus, TagCompatibilityApple2E,
			// Memory requirements
			TagCompatibilityMemory3K, TagCompatibilityMemory4K, TagCompatibilityMemory8K,
			TagCompatibilityMemory16K, TagCompatibilityMemory19K, TagCompatibilityMemory64K,
			TagCompatibilityMemory128K, TagCompatibilityMemory48K128K,
			TagCompatibilityLoadA000, TagCompatibilityBasic, TagCompatibilityPascal,
			TagCompatibilityCPM, TagCompatibilityRDOS, TagCompatibilityOSB, TagCompatibilitySedoric,
			// Other
			TagCompatibilityIBMPCDoctorPCJr, TagCompatibilityOsbourneOsbourne1,
			TagCompatibilityMiscOrch80, TagCompatibilityMiscPiano90,
			// Arcade
			TagCompatibilityNintendoPlaychoice10, TagCompatibilityNintendoVSDualsystem,
			TagCompatibilityNintendoVSUnisystem,
		},
		TagTypeSupplement: {
			// Supplementary content for DLC, updates, and expansions (post-release content)
			TagSupplementDLC, TagSupplementUpdate, TagSupplementExpansion,
			TagSupplementTheme, TagSupplementAvatar,
		},
		TagTypeDistribution: {
			// Digital distribution platforms and sourced releases
			TagDistributionVirtualConsole, TagDistributionWiiWare, TagDistributionXBLIG, TagDistributionDSiWare,
			TagDistributionGameCube, TagDistributionSwitchOnline, TagDistributionDiskWriter, TagDistributionSteam,
			TagDistributionSegaChannel, TagDistributionGenesisMini, TagDistributionSegaAges,
			TagDistributionSegaSmashPack,
			TagDistributionWii, TagDistributionClubNintendo, TagDistributionGBAEReader,
			TagDistributionCompilation, TagDistributionTypeIn,
		},
		TagTypeDisc: {
			// Disc number for multi-disc games (which disc this file is)
			TagDisc1, TagDisc2, TagDisc3, TagDisc4, TagDisc5,
			TagDisc6, TagDisc7, TagDisc8, TagDisc9, TagDisc10,
		},

		TagTypeDiscTotal: {
			// Total number of discs in the complete set
			// Example: Final Fantasy VII disc 2 would have both disc:2 and disctotal:3
			TagDiscTotal2, TagDiscTotal3, TagDiscTotal4, TagDiscTotal5,
			TagDiscTotal6, TagDiscTotal7, TagDiscTotal8, TagDiscTotal9, TagDiscTotal10,
		},

		TagTypeBased: {
			// Games based on other media (movies, comics, TV shows)
			TagBasedManganime, TagBasedMovie, TagBasedDisney, TagBasedDND, TagBasedJurassicpark,
			TagBasedLooneytunes, TagBasedMarvel, TagBasedSimpsons, TagBasedSmurfs, TagBasedStarwars, TagBasedTMNT,
			TagBasedCartoonnetwork, TagBasedHannabarbera, TagBasedNickelodeon,
			TagBasedTV, TagBasedComics, TagBasedVideoGame, TagBasedToy, TagBasedCelebrity, TagBasedCartoon,
			TagBasedBased,
		},
		TagTypeSearch: {
			// Search metadata - franchises, featured characters, technical features, and keywords
			// that aid in game discovery

			// Franchises - game series
			TagSearchFranchiseCastlevania, TagSearchFranchiseDragonslayer, TagSearchFranchiseWonderboy,
			TagSearchFranchise19XX, TagSearchFranchiseAirDuel, TagSearchFranchiseAlien,
			TagSearchFranchiseAllJapanProWrestling, TagSearchFranchiseAlpineSki, TagSearchFranchiseArkanoid,
			TagSearchFranchiseAsteroids, TagSearchFranchiseBankPanic, TagSearchFranchiseBaraduke,
			TagSearchFranchiseBattlezone, TagSearchFranchiseBattletoads, TagSearchFranchiseBioAttack,
			TagSearchFranchiseBladeMaster, TagSearchFranchiseBlockBlock, TagSearchFranchiseBlockBuster,
			TagSearchFranchiseBomberman, TagSearchFranchiseBosconian, TagSearchFranchiseBoulderDash,
			TagSearchFranchiseBreakout, TagSearchFranchiseBubbleBobble, TagSearchFranchiseCentipede,
			TagSearchFranchiseChelnov, TagSearchFranchiseChukaTaisen, TagSearchFranchiseColumns,
			TagSearchFranchiseCombatHawk, TagSearchFranchiseCommando, TagSearchFranchiseCongoBongo,
			TagSearchFranchiseContra, TagSearchFranchiseCosmicGuerilla, TagSearchFranchiseCotton,
			TagSearchFranchiseCrayonShinChan, TagSearchFranchiseCrazyBlocks, TagSearchFranchiseCrazyClimber,
			TagSearchFranchiseCrimeFighters, TagSearchFranchiseCrystalCastles, TagSearchFranchiseDarkstalkers,
			TagSearchFranchiseDemonsWorld, TagSearchFranchiseDigDug, TagSearchFranchiseDokaben,
			TagSearchFranchiseDonkeyKong, TagSearchFranchiseDonPachi, TagSearchFranchiseDrToppel,
			TagSearchFranchiseDragonSpirit, TagSearchFranchiseDreamSoccer, TagSearchFranchiseDriftOut,
			TagSearchFranchiseDungeonsDragons, TagSearchFranchiseDynamiteDeka, TagSearchFranchiseDynastyWars,
			TagSearchFranchiseElevatorAction, TagSearchFranchiseEnigma, TagSearchFranchiseExerion,
			TagSearchFranchiseExpressRaider, TagSearchFranchiseExtermination, TagSearchFranchiseFantasyZone,
			TagSearchFranchiseFinalFight, TagSearchFranchiseFootballChamp, TagSearchFranchiseFreeze,
			TagSearchFranchiseGalaga, TagSearchFranchiseGalaxian, TagSearchFranchiseGalivan,
			TagSearchFranchiseGangWars, TagSearchFranchiseGauntlet, TagSearchFranchiseGeminiWing,
			TagSearchFranchiseGetStar, TagSearchFranchiseGhostsNGoblins, TagSearchFranchiseGingaNinkyouden,
			TagSearchFranchiseGoldMedalist, TagSearchFranchiseGoldenAxe, TagSearchFranchiseGolfingGreats,
			TagSearchFranchiseGradius, TagSearchFranchiseGreenBeret, TagSearchFranchiseGunFrontier,
			TagSearchFranchiseGunForce, TagSearchFranchiseHangOn, TagSearchFranchiseHayaoshiQuiz,
			TagSearchFranchiseHelloKitty, TagSearchFranchiseHighImpactFootball, TagSearchFranchiseHighWayRace,
			TagSearchFranchiseHook, TagSearchFranchiseIkariWarriors, TagSearchFranchiseInTheHunt,
			TagSearchFranchiseIndianaJones, TagSearchFranchiseInferno, TagSearchFranchiseInsectorX,
			TagSearchFranchiseJackTheGiantkiller, TagSearchFranchiseJoust, TagSearchFranchiseJungleKing,
			TagSearchFranchiseJunoFirst, TagSearchFranchiseKageki, TagSearchFranchiseKarateChamp,
			TagSearchFranchiseKarnov, TagSearchFranchiseKickAndRun, TagSearchFranchiseKiKiKaiKai,
			TagSearchFranchiseLethalThunder, TagSearchFranchiseLodeRunner, TagSearchFranchiseMajorLeague,
			TagSearchFranchiseMajorTitle, TagSearchFranchiseMappy, TagSearchFranchiseMarbleMadness,
			TagSearchFranchiseMario, TagSearchFranchiseMazingerZ, TagSearchFranchiseMegaMan,
			TagSearchFranchiseMegaTwins, TagSearchFranchiseMoonQuasar, TagSearchFranchiseMortalKombat,
			TagSearchFranchiseMrDo, TagSearchFranchiseMrJong, TagSearchFranchiseMysticRiders,
			TagSearchFranchiseNinjaBaseballBatMan, TagSearchFranchiseNinjaKid, TagSearchFranchiseNova2001,
			TagSearchFranchiseOutRun, TagSearchFranchiseOutZone, TagSearchFranchiseP47, TagSearchFranchisePOW,
			TagSearchFranchisePacMan, TagSearchFranchisePaddleMania, TagSearchFranchisePang,
			TagSearchFranchiseParodius, TagSearchFranchisePerforman, TagSearchFranchisePeterPackRat,
			TagSearchFranchisePipiBibis, TagSearchFranchisePiratePete, TagSearchFranchisePitfall,
			TagSearchFranchisePlumpPop, TagSearchFranchisePortMan, TagSearchFranchisePowerInstinct,
			TagSearchFranchisePrehistoricIsle, TagSearchFranchiseProMahjongKiwame, TagSearchFranchisePuyoPuyo,
			TagSearchFranchisePuzzLoop, TagSearchFranchisePuzzleAction, TagSearchFranchiseQBert,
			TagSearchFranchiseQuartet, TagSearchFranchiseRType, TagSearchFranchiseRadiantSilvergun,
			TagSearchFranchiseRaiders5, TagSearchFranchiseRallyX, TagSearchFranchiseRedBaron,
			TagSearchFranchiseRoadBlasters, TagSearchFranchiseRoadRunner, TagSearchFranchiseRoboCop,
			TagSearchFranchiseRobotron, TagSearchFranchiseRodLand, TagSearchFranchiseRollingThunder,
			TagSearchFranchiseRunAndGun, TagSearchFranchiseRygar, TagSearchFranchiseSAR, TagSearchFranchiseScramble,
			TagSearchFranchiseSeaWolf, TagSearchFranchiseShanghai, TagSearchFranchiseShinobi,
			TagSearchFranchiseSilkworm, TagSearchFranchiseSkyAdventure, TagSearchFranchiseSkyKid,
			TagSearchFranchiseSkySoldiers, TagSearchFranchiseSlamMasters, TagSearchFranchiseSlapFight,
			TagSearchFranchiseSnowBros, TagSearchFranchiseSoldam, TagSearchFranchiseSonSon,
			TagSearchFranchiseSpaceCruiser, TagSearchFranchiseSpaceInvaders, TagSearchFranchiseSpaceSeeker,
			TagSearchFranchiseSpelunker, TagSearchFranchiseSprint, TagSearchFranchiseStarForce,
			TagSearchFranchiseStreetFighter, TagSearchFranchiseStreetSmart, TagSearchFranchiseStrider,
			TagSearchFranchiseSubs, TagSearchFranchiseSunsetRiders, TagSearchFranchiseSuperCasino,
			TagSearchFranchiseSuperChampionBaseball, TagSearchFranchiseSuperiorSoldiers,
			TagSearchFranchiseTankBattalion, TagSearchFranchiseTarg, TagSearchFranchiseTecmoWorldCup,
			TagSearchFranchiseTeenageMutantNinjaTurtles, TagSearchFranchiseTetris,
			TagSearchFranchiseTheNewZealandStory, TagSearchFranchiseTheNextSpace, TagSearchFranchiseThunderCross,
			TagSearchFranchiseTigerHeli, TagSearchFranchiseTimePilot, TagSearchFranchiseTimeSoldiers,
			TagSearchFranchiseTimeTunnel, TagSearchFranchiseTheTowerOfDruaga, TagSearchFranchiseTriPool,
			TagSearchFranchiseTron, TagSearchFranchiseTropicalAngel, TagSearchFranchiseTruxton,
			TagSearchFranchiseTwinBee, TagSearchFranchiseTwinCobra, TagSearchFranchiseUNSquadron,
			TagSearchFranchiseUFORoboDangar, TagSearchFranchiseUltraman, TagSearchFranchiseUndercoverCops,
			TagSearchFranchiseVindicators, TagSearchFranchiseViolenceFight, TagSearchFranchiseVirtuaFighter,
			TagSearchFranchiseVirtualMahjong, TagSearchFranchiseWaterSki, TagSearchFranchiseWildWestern,
			TagSearchFranchiseWonderPlanet, TagSearchFranchiseWorldCourt, TagSearchFranchiseWorldStadium,
			TagSearchFranchiseWWF, TagSearchFranchiseXMen, TagSearchFranchiseXaindSleena, TagSearchFranchiseZaxxon,
			TagSearchFranchiseZzyzzyxx,
			TagSearchFranchiseAdventureCanoe, TagSearchFranchiseDarius, TagSearchFranchiseDragonWorld,
			TagSearchFranchiseFrontLine, TagSearchFranchiseFunkyFish, TagSearchFranchiseKangaroo,
			TagSearchFranchiseKnightsOfValour, TagSearchFranchiseOrientalLegend, TagSearchFranchiseQix,
			TagSearchFranchiseSeaFighterPoseidon, TagSearchFranchiseTheTinStar,
			TagSearchFranchiseAceCombat, TagSearchFranchiseAfterBurner, TagSearchFranchiseAnimalCrossing,
			TagSearchFranchiseApeEscape, TagSearchFranchiseArmyMen, TagSearchFranchiseAsphalt,
			TagSearchFranchiseAstroBoy, TagSearchFranchiseBaldursGate, TagSearchFranchiseBatman,
			TagSearchFranchiseBen10, TagSearchFranchiseBreathOfFire, TagSearchFranchiseBurnout, TagSearchFranchiseBuzz,
			TagSearchFranchiseCabelas, TagSearchFranchiseCallOfDuty, TagSearchFranchiseCapcomVsSNK,
			TagSearchFranchiseCrashBandicoot, TagSearchFranchiseDaisenryaku, TagSearchFranchiseDaveMirra,
			TagSearchFranchiseDefJam, TagSearchFranchiseDigimon, TagSearchFranchiseDungeonExplorer,
			TagSearchFranchiseEccoTheDolphin, TagSearchFranchiseEverybodysGolf, TagSearchFranchiseFZero,
			TagSearchFranchiseFIFA, TagSearchFranchiseFatalFury, TagSearchFranchiseFinalFantasy,
			TagSearchFranchiseGrandTheftAuto, TagSearchFranchiseSegaBassFishing, TagSearchFranchiseGodOfWar,
			TagSearchFranchiseHakuoki, TagSearchFranchiseHarvestMoon, TagSearchFranchiseHeroesOfMightAndMagic,
			TagSearchFranchiseHouseOfTheDead, TagSearchFranchiseJakAndDaxter, TagSearchFranchiseJamesBond,
			TagSearchFranchiseKingdomHearts, TagSearchFranchiseLemmings, TagSearchFranchiseLittleBigPlanet,
			TagSearchFranchiseLooneyTunes, TagSearchFranchiseLordOfTheRings, TagSearchFranchiseMacross,
			TagSearchFranchiseMaddenNFL, TagSearchFranchiseMarvelVsCapcom, TagSearchFranchiseMetalGear,
			TagSearchFranchiseMetalSlug, TagSearchFranchiseMetroid, TagSearchFranchiseMicroMachines,
			TagSearchFranchiseGundam,
			TagSearchFranchiseMonacoGP, TagSearchFranchiseMonkeyIsland, TagSearchFranchiseNASCAR,
			TagSearchFranchiseNCAAFootball, TagSearchFranchiseNFLBlitz, TagSearchFranchiseNFLQuarterbackClub,
			TagSearchFranchiseNHL, TagSearchFranchiseNaruto, TagSearchFranchiseNeedForSpeed, TagSearchFranchisePGATour,
			TagSearchFranchiseParasiteEve, TagSearchFranchisePikmin, TagSearchFranchisePokemon,
			TagSearchFranchisePowerStone, TagSearchFranchisePrinceOfPersia, TagSearchFranchiseProjectDiva,
			TagSearchFranchiseQuake, TagSearchFranchiseRayman, TagSearchFranchiseReady2Rumble,
			TagSearchFranchiseResidentEvil, TagSearchFranchiseSSX, TagSearchFranchiseSaintsRow,
			TagSearchFranchiseSambaDeAmigo, TagSearchFranchiseSamuraiShodown, TagSearchFranchiseScoobyDoo,
			TagSearchFranchiseSegaRally, TagSearchFranchiseSegaWorldwideSoccer, TagSearchFranchiseShining,
			TagSearchFranchiseSonic, TagSearchFranchiseSouthPark, TagSearchFranchiseSpectralSouls,
			TagSearchFranchiseSpiderMan, TagSearchFranchiseStarWars, TagSearchFranchiseStreetsOfRage,
			TagSearchFranchiseSuperSmashBros, TagSearchFranchiseTales, TagSearchFranchiseTekken,
			TagSearchFranchiseTenchu,
			TagSearchFranchiseTestDrive, TagSearchFranchiseKingOfFighters, TagSearchFranchiseZelda,
			TagSearchFranchiseSimpsons, TagSearchFranchiseSims, TagSearchFranchiseTombRaider,
			TagSearchFranchiseTonyHawk, TagSearchFranchiseValhallaKnights, TagSearchFranchiseValkyriaChronicles,
			TagSearchFranchiseViewtifulJoe, TagSearchFranchiseVirtuaTennis, TagSearchFranchiseWarhammer,
			TagSearchFranchiseWipeout, TagSearchFranchiseWorms, TagSearchFranchiseXyanide, TagSearchFranchiseYs,
			TagSearchFranchiseYuGiOh,
			TagSearchFranchiseAceDriver, TagSearchFranchiseAeroFighters, TagSearchFranchiseArtOfFighting,
			TagSearchFranchiseAshitaNoJoe, TagSearchFranchiseBaseballStars, TagSearchFranchiseBattleGear,
			TagSearchFranchiseBeatmania, TagSearchFranchiseBigBuckHunter, TagSearchFranchiseBirdieKing,
			TagSearchFranchiseBishiBashi, TagSearchFranchiseBlockade, TagSearchFranchiseBloodyRoar,
			TagSearchFranchiseBombJack, TagSearchFranchiseBurgerTime, TagSearchFranchiseChaseHQ,
			TagSearchFranchiseClubKart, TagSearchFranchiseCookieBibi, TagSearchFranchiseCosmicMonsters,
			TagSearchFranchiseCrownGolf, TagSearchFranchiseCruisnUSA, TagSearchFranchiseDanceDanceRevolution,
			TagSearchFranchiseDanceManiax, TagSearchFranchiseDarwin, TagSearchFranchiseDaytonaUSA,
			TagSearchFranchiseDeadOrAlive, TagSearchFranchiseDefender, TagSearchFranchiseDenshaDeGO,
			TagSearchFranchiseDerbyOwnersClub, TagSearchFranchiseDinosaurKing, TagSearchFranchiseDoubleDragon,
			TagSearchFranchiseDragonBallZ, TagSearchFranchiseDragonTreasure, TagSearchFranchiseDrumMania,
			TagSearchFranchiseDynamiteBaseball, TagSearchFranchiseESPRaDe, TagSearchFranchiseETouchMahjong,
			TagSearchFranchiseF355Challenge, TagSearchFranchiseFishermansBait, TagSearchFranchiseFlyingShark,
			TagSearchFranchiseGallopRacer, TagSearchFranchiseGalsPanic, TagSearchFranchiseGeeBee,
			TagSearchFranchiseGoldenTee, TagSearchFranchiseGuiltyGear, TagSearchFranchiseHardDrivin,
			TagSearchFranchiseHeadOn, TagSearchFranchiseHiddenCatch, TagSearchFranchiseIbara,
			TagSearchFranchiseIdolJanshiSuchiPai, TagSearchFranchiseInitialD, TagSearchFranchiseInvinco,
			TagSearchFranchiseJanputer, TagSearchFranchiseJikkyouPowerfulProYakyuu, TagSearchFranchiseJoeMac,
			TagSearchFranchiseJurassicPark, TagSearchFranchiseKeyOfAvalon, TagSearchFranchiseKeyboardmania,
			TagSearchFranchiseKillerInstinct, TagSearchFranchiseKosodateQuizMyAngel, TagSearchFranchiseLaserQuiz,
			TagSearchFranchiseLastFortress, TagSearchFranchiseLogicPro, TagSearchFranchiseMagicalDrop,
			TagSearchFranchiseMahjongCafe, TagSearchFranchiseMahjongHourouki, TagSearchFranchiseMahjongTripleWars,
			TagSearchFranchiseMayjinsen, TagSearchFranchiseMeltyBlood, TagSearchFranchiseMidnightLanding,
			TagSearchFranchiseMoonCresta, TagSearchFranchiseMrDriller, TagSearchFranchiseMushihimeSama,
			TagSearchFranchiseMushiking, TagSearchFranchiseNBAJam, TagSearchFranchiseNightGal,
			TagSearchFranchiseOjankoYakata, TagSearchFranchiseOperationWolf, TagSearchFranchisePacaPacaPassion,
			TagSearchFranchiseParaParaParadise, TagSearchFranchisePointBlank, TagSearchFranchisePolePosition,
			TagSearchFranchisePopnMusic, TagSearchFranchisePsyvariar, TagSearchFranchisePumpItUp,
			TagSearchFranchisePunchOut, TagSearchFranchisePuzzleBobble, TagSearchFranchisePuzzleDama,
			TagSearchFranchiseQuarterback, TagSearchFranchiseQuizard, TagSearchFranchiseRaiden,
			TagSearchFranchiseRastan, TagSearchFranchiseRayforce, TagSearchFranchiseRealMahjongHaihai,
			TagSearchFranchiseRidgeRacer, TagSearchFranchiseRocknTread, TagSearchFranchiseSNKVsCapcom,
			TagSearchFranchiseSegaNetworkTaisenMahjong, TagSearchFranchiseSengoku,
			TagSearchFranchiseShakattoTambourine, TagSearchFranchiseShimasho, TagSearchFranchiseShootoutPool,
			TagSearchFranchiseSilentScope, TagSearchFranchiseSorcerStriker, TagSearchFranchiseSoulCalibur,
			TagSearchFranchiseSpaceHarrier, TagSearchFranchiseSpikeout, TagSearchFranchiseStarHorse,
			TagSearchFranchiseStrikers1945, TagSearchFranchiseSuperRealMahjong, TagSearchFranchiseSuperSidekicks,
			TagSearchFranchiseSuperVolleyball, TagSearchFranchiseTaikoNoTatsujin, TagSearchFranchiseTaisenHotGimmick,
			TagSearchFranchiseTaisenMahjongFinalRomance, TagSearchFranchiseTank, TagSearchFranchiseThunderLightning,
			TagSearchFranchiseTimeCrisis, TagSearchFranchiseTornadoBaseball, TagSearchFranchiseTrackField,
			TagSearchFranchiseTrivialPursuit, TagSearchFranchiseVaporTrail, TagSearchFranchiseVirtuaCop,
			TagSearchFranchiseVirtuaStriker, TagSearchFranchiseVirtualOn, TagSearchFranchiseWanganMidnight,
			TagSearchFranchiseWinningRun, TagSearchFranchiseWonderLeague, TagSearchFranchiseWorldClubChampionFootball,
			TagSearchFranchiseWorldHeroes, TagSearchFranchiseWorldSeries, TagSearchFranchiseXevious,

			// Featured characters - notable characters appearing in the game
			TagSearchFeatureAlien, TagSearchFeatureAsterix, TagSearchFeatureBatman, TagSearchFeatureCompatihero,
			TagSearchFeatureDracula, TagSearchFeatureDonald, TagSearchFeatureGundam, TagSearchFeatureKuniokun,
			TagSearchFeatureMario, TagSearchFeatureMickey, TagSearchFeaturePacman, TagSearchFeatureSherlock,
			TagSearchFeatureSonic, TagSearchFeatureSpiderman, TagSearchFeatureSuperman, TagSearchFeatureXMen,

			// Screen orientation - vertical monitor games (TATE mode)
			TagSearchTateCW,  // Clockwise rotation
			TagSearchTateCCW, // Counter-clockwise rotation

			// 3D effects
			TagSearch3DStereo,   // Stereoscopic 3D (requires 3D glasses)
			TagSearch3DAnaglyph, // Anaglyph 3D (red/blue glasses)

			// VR
			TagSearchVR,

			// Keywords - special features and attributes
			TagSearchKeywordStrip,    // Adult content (strip rewards)
			TagSearchKeywordPromo,    // Promotional/not-for-sale release
			TagSearchKeywordQSound,   // QSound audio system
			TagSearchKeywordDolby,    // Dolby Surround sound
			TagSearchKeywordRS,       // Response Sound System
			TagSearchKeywordOfficial, // Official licensed sports game
			TagSearchKeywordEndorsed, // Endorsed by public figure
			TagSearchKeywordBrand,    // Branded by company/product
			TagSearchKeywordUbikey,   // Ubikey protection
			TagSearchKeywordFlip,     // Cabinet screen-flip support,
			TagSearch3D, TagSearchFeature, TagSearchFranchise,
			TagSearchKeyword, TagSearchSoftware, TagSearchSoftwareADX,
			TagSearchSoftwareCinepak, TagSearchSoftwareCybersound, TagSearchSoftwareGAX,
			TagSearchSoftwareGEMS, TagSearchSoftwareKrisalis, TagSearchSoftwareMusyx,
			TagSearchSoftwareSegasound, TagSearchSoftwareSofdec, TagSearchSoftwareTruemotion,
			TagSearchTate,
		},
		TagTypeMultigame: {
			TagMultigameCompilation, // Compilation of multiple games in one title
			// Volume numbers and menu
			TagMultigameVol1, TagMultigameVol2, TagMultigameVol3, TagMultigameVol4, TagMultigameVol5,
			TagMultigameVol6, TagMultigameVol7, TagMultigameVol8, TagMultigameVol9, TagMultigameMenu,
		},

		TagTypeReboxed: {
			// Re-releases and special editions with different packaging/branding
			TagReboxedBIOS, TagReboxedBluebox, TagReboxedPurplebox, TagReboxedClassicedition, TagReboxedSegaclassic,
			TagReboxedKixxedition, TagReboxedSatakore, TagReboxedGenteiban, TagReboxedMegadrive3, TagReboxedMegadrive4,
			TagReboxedReactor, TagReboxedGopher, TagReboxedMeisaku, TagReboxedMajesco, TagReboxedMegahit,
			TagReboxedKonamiclassics, TagReboxedEAclassics, TagReboxedVideogameclassics, TagReboxedKoeibest,
			TagReboxedGamenokanzume, TagReboxedSoundware, TagReboxedPlayerschoice, TagReboxedClassicserie,
			TagReboxedKousenjuu, TagReboxedDisneysclassic, TagReboxedSNKBestcollection, TagReboxedXeye,
			TagReboxedLimitedrun, TagReboxedFamicombox, TagReboxedSuperfamicombox,
			TagReboxedComicclassics, TagReboxedSeganet,
			// Bundles
			TagReboxedBundle, TagReboxedBundleGenesis,
			TagReboxedBanprestobest, TagReboxedBestprice, TagReboxedEbikore,
			TagReboxedHudsonthebest, TagReboxedKikangentei, TagReboxedKonamithebest,
			TagReboxedOkaidokuban, TagReboxedValueselection,
		},
		TagTypePort: {
			TagPortArcade,
			TagPortCommodoreC64, TagPortCommodoreAmiga,
			TagPortAppleApple2, TagPortAppleMac,
			TagPortBBCMicro, TagPortDragon32, TagPortElektronika60, TagPortSpectrum, TagPortAmstrad,
			TagPortAtariAtari400, TagPortAtariAtariST, TagPortAtariAtari2600, TagPortAtariLynx, TagPortAtariJaguar,
			TagPortNECPC88, TagPortNECPC98, TagPortNECPCEngine, TagPortNECCDROMROM, TagPortNECPCFX,
			TagPortMSX, TagPortMSX2,
			TagPortSharpX1, TagPortSharpMZ700, TagPortSharpX68000,
			TagPortPC,
			TagPortSegaSG1000, TagPortSegaMark3, TagPortSegaGameGear, TagPortSegaMegadrive,
			TagPortSegaMegaCD, TagPortSegaSaturn, TagPortSegaDreamcast,
			TagPortNintendoFamicom, TagPortNintendoSuperfamicom, TagPortNintendoN64,
			TagPortNintendoGameboy, TagPortNintendoGBC, TagPortNintendoGBA,
			TagPortNintendoDiskSystem, TagPortNintendoGameAndWatch,
			TagPortSonyPlayStation,
			TagPort3DO, TagPortCDI, TagPortLaseractive, TagPortFMTowns,
			TagPortArchimedes, TagPortAtariFalcon, TagPortSega32X, TagPortWonderSwan,
			TagPortApple, TagPortAtari, TagPortCommodore,
			TagPortGP32, TagPortNEC, TagPortNintendo,
			TagPortNintendoGamecube, TagPortSega, TagPortSharp,
			TagPortSony, TagPortSonyPlaystation2, TagPortXbox,
		},
		TagTypeLang: langValues,
		TagTypeUnfinished: {
			// Development status - pre-release or incomplete builds
			TagUnfinishedAlpha, // Alpha version
			// Beta versions
			TagUnfinishedBeta, TagUnfinishedBeta1, TagUnfinishedBeta2, TagUnfinishedBeta3,
			TagUnfinishedBeta4, TagUnfinishedBeta5,
			// Prototype builds
			TagUnfinishedProto, TagUnfinishedProto1, TagUnfinishedProto2, TagUnfinishedProto3,
			TagUnfinishedProto4,
			TagUnfinishedDemo, TagUnfinishedDemo1, TagUnfinishedDemo2, // Demo versions
			TagUnfinishedDemoAuto,    // Auto-playing demo
			TagUnfinishedDemoKiosk,   // Kiosk demo (store display)
			TagUnfinishedSample,      // Sample version
			TagUnfinishedDebug,       // Debug build
			TagUnfinishedCompetition, // Competition version
			TagUnfinishedPreview,     // Preview version (our addition)
			TagUnfinishedPrerelease,  // Pre-release version (our addition)
			TagUnfinishedFinal,       // Final release (TOSEC/demo-scene: completed version)
			TagUnfinishedWIP,         // Work-in-progress build
			// Demo variants
			TagUnfinishedDemoPlayable, TagUnfinishedDemoRolling, TagUnfinishedDemoSlideshow,
		},
		TagTypeRerelease: {
			// Digital re-releases and collections on modern platforms
			// Nintendo
			TagRereleaseVirtualconsoleWii, TagRereleaseVirtualconsoleWiiU, TagRereleaseVirtualconsole3DS,
			TagRereleaseSwitchonline, TagRereleaseEreader, TagRereleaseAnimalcrossing, TagRereleaseSupermario25,

			// Publisher collections
			TagRereleaseCapcomtown,
			TagRereleaseNamcoanthology1, TagRereleaseNamcoanthology2,
			TagRereleaseNamcot1, TagRereleaseNamcot2,
			TagRereleaseCastlevaniaanniversary, TagRereleaseCastlevaniaadvance, TagRereleaseContraanniversary,
			TagRereleaseCowabunga, TagRereleaseKonamicollectors, TagRereleaseDariuscozmic,
			TagRereleaseRockmanclassic1, TagRereleaseRockmanclassic2, TagRereleaseRockmanclassicX,
			TagRereleaseRockmanclassicX2,
			TagRereleaseSeikendensetsu, TagRereleaseDisneyclassic, TagRereleaseBubsytwofur,
			TagRereleaseBlizzardarcadecollection,
			TagRereleaseQubyte, TagRereleaseProjectegg, TagRereleaseLimitedrun, TagRereleaseIam8bit,
			TagRereleaseEvercadeOlivertwins,
			TagRereleaseSteam, TagRereleaseSonicclassic, TagRereleaseSonicmegacollection,
			TagRereleaseMDClassics, TagRereleaseSmashpack,
			TagRereleaseSegaages, TagRereleaseSegaages2500,
			TagRerelease3DFukkoku, TagRerelease3DFukkoku1, TagRerelease3DFukkoku2,
			TagRereleaseMDMini1, TagRereleaseMDMini2,
			TagRereleaseSFCMini,
			TagRereleaseGamenokanzume1, TagRereleaseGamenokanzume2,
			TagRereleaseFightnightround2,
			TagRereleaseNinjajajamaru, TagRereleaseZeldacollection, TagRereleasePCEMini,
			TagRereleaseEvercade, TagRereleaseGamenokanzume, TagRereleaseMdclassics3,
			TagRereleaseMdmini, TagRereleaseNamcoanthology, TagRereleaseNamcot,
			TagRereleaseRockmanclassic, TagRereleaseRockmanexeadvance, TagRereleaseSmashpack1,
			TagRereleaseSmashpack3, TagRereleaseVirtualconsole,
		},
		TagTypeRev: {
			TagRev1, TagRev2, TagRev3, TagRev4, TagRev5,
			TagRevA, TagRevB, TagRevC, TagRevD, TagRevE, TagRevF, TagRevG,
			// Program revisions (NES-specific)
			TagRevPRG, TagRevPRG0, TagRevPRG1, TagRevPRG2, TagRevPRG3,
			// Note: Dotted versions (v1.0, v1.2.3, etc.) are handled dynamically
			// by the parser and do not need hardcoded constants.
			TagRevNobattery,
		},
		TagTypeSet: {
			TagSet1, TagSet2, TagSet3, TagSet4, TagSet5, TagSet6, TagSet7, TagSet8,
			TagSetF1, TagSetF2,
		},
		TagTypeAlt: {
			TagAlt, TagAlt1, TagAlt2, TagAlt3, TagAlt4, TagAlt5, TagAlt6,
		},
		TagTypeUnlicensed: {
			// Unofficial/unlicensed releases
			// Note: Use flat "unlicensed" when specific type is unknown
			TagUnlicensed,               // Generic unlicensed (specific type unknown)
			TagUnlicensedBootleg,        // Unauthorized copy/pirate
			TagUnlicensedPirate,         // Pirate/unauthorized release
			TagUnlicensedHack,           // ROM hack/modification
			TagUnlicensedClone,          // Hardware clone system
			TagUnlicensedTranslation,    // Fan translation (current/generic)
			TagUnlicensedTranslationOld, // Outdated fan translation (T-)
			TagUnlicensedAftermarket,    // Made after original market cycle ended
			// Publisher-specific
			TagUnlicensedSachen, // Sachen unlicensed (NES)
		},

		TagTypePatch: {
			// Patch labels. A stored value may carry a version (patch:fastrom:1-1),
			// and font patches name their language (patch:font:en); see isPatch.
			TagPatchBugfix, TagPatchColor, TagPatchFastROM, TagPatchFix, TagPatchScriptPort,
			TagPatchHack, TagPatchMSU1, TagPatchMusic, TagPatchNoSRAM, TagPatchOverhaul,
			TagPatchPerformance, TagPatchQoL, TagPatchRedux, TagPatchRelocalized,
			TagPatchRestoration, TagPatchRetouch, TagPatchSA1, TagPatchSlowROM,
			TagPatchSplashScreenRemoved, TagPatchSRAM, TagPatchTweak, TagPatchUncensored,
			TagPatchWidescreen,
		},

		TagTypeMameParent: {
			// MAME parent setnames; format rule, no list.
		},

		TagTypeMameStatus: {
			// MAME's driver status for a set; describes MAME's emulation, so it is
			// written only on set archives, never on a MiSTer .mra.
			TagMameStatusGood, TagMameStatusImperfect, TagMameStatusPreliminary,
		},

		TagTypeDeveloper: {
			// Free text: company names, normalised by NormalizeCompanyName.
		},

		TagTypePublisher: {
			// Free text: company names, normalised by NormalizeCompanyName.
		},

		TagTypeCredit: {
			// Free text: company credits where the developer/publisher role is unspecified.
		},

		TagTypeMusicStyle: {
			// Free text: music genres and styles beyond AllMusic's 21 genres,
			// normalised by NormalizePersonName.
		},

		TagTypeDirector: {
			// Free text: people, normalised by NormalizePersonName.
		},

		TagTypeWriter: {
			// Free text: people, normalised by NormalizePersonName.
		},

		TagTypeCast: {
			// Free text: people, normalised by NormalizePersonName.
		},

		TagTypeArtist: {
			// Free text: artist names, normalised by NormalizePersonName.
		},

		TagTypeAlbumArtist: {
			// Free text: artist names, normalised by NormalizePersonName.
		},

		TagTypeAlbum: {
			// Free text: album titles, normalised by NormalizePersonName.
		},
		TagTypeCollection: {
			// Free text: collection names, normalised by NormalizePersonName.
		},
		TagTypeComposer: {
			// Free text: people, normalised by NormalizePersonName.
		},
		TagTypeProducer: {
			// Free text: people, normalised by NormalizePersonName.
		},
		TagTypeShowStatus: {
			TagShowStatusContinuing, TagShowStatusEnded, TagShowStatusCancelled, TagShowStatusUpcoming,
		},
		TagTypeAlbumType: {
			// MusicBrainz primary types
			TagAlbumTypeAlbum, TagAlbumTypeSingle, TagAlbumTypeEP, TagAlbumTypeBroadcast, TagAlbumTypeOther,
			// MusicBrainz secondary types
			TagAlbumTypeCompilation, TagAlbumTypeSoundtrack, TagAlbumTypeSpokenWord, TagAlbumTypeInterview,
			TagAlbumTypeAudiobook, TagAlbumTypeAudioDrama, TagAlbumTypeLive, TagAlbumTypeRemix,
			TagAlbumTypeDJMix, TagAlbumTypeMixtape, TagAlbumTypeDemo, TagAlbumTypeFieldRecording,
		},

		TagTypeBuildDate: {
			// Format rule: romset/build dates as YYYY-MM-DD.
		},

		TagTypeRelease: {
			// Closed canonical type. Filename values come from allTagMappings or
			// classifyUnmappedParen; indie comes only from scrapers.
			TagReleaseHomebrew, TagReleaseUnreleased, TagReleasePublicDomain,
			TagReleaseReissue, TagReleaseClassics, TagReleasePromo,
			TagReleaseNotForResale, TagReleaseKiosk, TagReleaseIndie,
			TagReleaseEarlyAccess,
		},

		TagTypeRegion: {
			// Release regions - mix of No-Intro and TOSEC conventions
			TagRegionWorld, TagRegionUS, TagRegionEU, TagRegionJP, TagRegionAsia, TagRegionAU,
			TagRegionBR, TagRegionCA, TagRegionCN,
			TagRegionFR, TagRegionDE, TagRegionHK, TagRegionIT, TagRegionKR, TagRegionNL, TagRegionES,
			TagRegionSE, TagRegionPL, TagRegionFI,
			TagRegionDK, TagRegionPT, TagRegionNO, TagRegionScandinavia,
			// TOSEC regions
			TagRegionAE, TagRegionAL, TagRegionAS, TagRegionAT, TagRegionBA, TagRegionBE, TagRegionBG,
			TagRegionCH, TagRegionCL, TagRegionCS,
			TagRegionCY, TagRegionCZ, TagRegionEE, TagRegionEG, TagRegionGB, TagRegionGR, TagRegionHR,
			TagRegionHU, TagRegionID, TagRegionIE,
			TagRegionIL, TagRegionIN, TagRegionIR, TagRegionIS, TagRegionJO, TagRegionLT, TagRegionLU,
			TagRegionAR, TagRegionLV, TagRegionMN, TagRegionMX,
			TagRegionMY, TagRegionNP, TagRegionNZ, TagRegionOM, TagRegionPE, TagRegionPH, TagRegionQA,
			TagRegionRO, TagRegionRU, TagRegionSG,
			TagRegionSI, TagRegionSK, TagRegionTH, TagRegionTR, TagRegionTW, TagRegionVN, TagRegionYU,
			TagRegionZA,
		},
		TagTypeYear: {
			// Release year - supports exact years and wildcards (e.g., "198x" for 1980-1989)
			TagYear1970, TagYear1971, TagYear1972, TagYear1973, TagYear1974, TagYear1975, TagYear1976,
			TagYear1977, TagYear1978, TagYear1979,
			TagYear1980, TagYear1981, TagYear1982, TagYear1983, TagYear1984, TagYear1985, TagYear1986,
			TagYear1987, TagYear1988, TagYear1989,
			TagYear1990, TagYear1991, TagYear1992, TagYear1993, TagYear1994, TagYear1995, TagYear1996,
			TagYear1997, TagYear1998, TagYear1999,
			TagYear2000, TagYear2001, TagYear2002, TagYear2003, TagYear2004, TagYear2005, TagYear2006,
			TagYear2007, TagYear2008, TagYear2009,
			TagYear2010, TagYear2011, TagYear2012, TagYear2013, TagYear2014, TagYear2015, TagYear2016,
			TagYear2017, TagYear2018, TagYear2019,
			TagYear2020, TagYear2021, TagYear2022, TagYear2023, TagYear2024, TagYear2025, TagYear2026,
			TagYear2027, TagYear2028, TagYear2029,
			TagYear19XX, TagYear197X, TagYear198X, TagYear199X, TagYear20XX, TagYear200X, TagYear201X,
			TagYear202X,
		},
		TagTypeVideo: {
			// Video formats and display standards
			// TV standards
			TagVideoNTSC, TagVideoPAL, TagVideoPAL60,
			TagVideoNTSCPAL, TagVideoPALNTSC, // Dual-region support

			// PC graphics standards
			TagVideoCGA, TagVideoEGA, TagVideoHGC, TagVideoMCGA, TagVideoMDA, TagVideoSVGA, TagVideoVGA, TagVideoXGA,

			// Arcade monitor scan rates
			TagVideo15KHz, TagVideo31KHz,
		},

		TagTypeCopyright: {
			// TOSEC copyright status codes
			// Format: <type>-<restriction> where restriction can be 'r' (registered trademark)
			TagCopyrightCW,  // Cardware
			TagCopyrightCWR, // Cardware (registered)
			TagCopyrightFW,  // Freeware
			TagCopyrightGW,  // Giftware
			TagCopyrightGWR, // Giftware (registered)
			TagCopyrightLW,  // Linkware
			TagCopyrightPD,  // Public domain
			TagCopyrightSW,  // Shareware
			TagCopyrightSWR, // Shareware (registered)
		},

		TagTypeDump: {
			// ROM dump quality and status (TOSEC)
			TagDumpCracked,    // Copy protection removed
			TagDumpFixed,      // Bug fixes applied
			TagDumpHacked,     // Modified/hacked
			TagDumpModified,   // Modified from original
			TagDumpPirated,    // Pirated copy
			TagDumpTrained,    // Trainer added (cheats)
			TagDumpTranslated, // Language translation applied
			TagDumpOverdump,   // Dump contains extra data
			TagDumpUnderdump,  // Incomplete dump
			TagDumpVirus,      // Contains virus
			TagDumpBad,        // Bad/corrupt dump
			TagDumpAlternate,  // Alternate version
			TagDumpVerified,   // Verified good dump
			// Dump variants
			TagDumpPending, TagDumpChecksumBad, TagDumpChecksumUnknown, TagDumpBIOS,
			TagDumpHackedFFE, TagDumpHackedIntro, TagDumpHackedIntroRemov, TagDumpNoBoot,
		},

		TagTypeMedia: {
			// Media type - physical format
			TagMediaDisc,  // Optical disc (CD, DVD, etc.)
			TagMediaDisk,  // Magnetic disk (floppy)
			TagMediaFile,  // File-based
			TagMediaPart,  // Multi-part file
			TagMediaSide,  // Side of disk/tape (generic)
			TagMediaSideA, // Side A
			TagMediaSideB, // Side B
			TagMediaSideC, // Side C
			TagMediaSideD, // Side D
			TagMediaTape,  // Cassette tape
			// Additional media types
			TagMediaCart, TagMediaN64DD, TagMediaFDS, TagMediaEReader, TagMediaMultiboot,
			TagMediaKFile, TagMediaLNX,
		},

		TagTypeTrack: {
			// Format rule: track numbers.
		},

		TagTypeExtension: {
			// Format rule: file extensions, from the systems' supported extensions.
		},

		TagTypeEdition: {
			// Generic suffix markers (fallback for unrecognized qualifiers)
			TagEditionVersion,  // "Version" or equivalent in any language
			TagEditionEdition,  // unknown "X Edition" qualifier
			TagEditionRemaster, // "Remaster" or "Remastered"
			TagEditionRemake,   // unknown "X Remake" qualifier
			TagEditionRemix,    // unknown "X Remix" qualifier
			TagEditionCut,      // unknown "X Cut" qualifier (not Director's)
			// Specific well-known edition types
			TagEditionSpecial,
			TagEditionCollectors,
			TagEditionLimited,
			TagEditionDeluxe,
			TagEditionUltimate,
			TagEditionComplete,
			TagEditionAnniversary,
			TagEditionGoty,
			TagEditionDirectorsCut,
		},

		TagTypePerspective: {
			// Camera perspective and view angle
			// Describes how the player views the game world
			TagPerspectiveFirstperson, TagPerspectiveThirdperson, TagPerspectiveTopdown,
			TagPerspectiveIsometric, TagPerspectiveFixedcamera,
			// Sidescrolling with sub-categories
			TagPerspectiveSidescrollHorizontal, TagPerspectiveSidescrollVertical,
			// Side view without scrolling, text-only and audio-only games
			TagPerspectiveSideview, TagPerspectiveText, TagPerspectiveAudio,
		},

		TagTypeArt: {
			// Art style and visual presentation
			// Base dimensions - games can have both a dimension tag and a style tag
			TagArt2D, TagArt3D,
			// Art styles
			TagArtPixelart, TagArtCelshaded, TagArtVector, TagArtDigitized, TagArtHanddrawn,
			TagArtPsychedelic,
		},

		TagTypeAccessibility: {
			// Accessibility features for players with disabilities
			// Hierarchical structure: accessibility:category:feature
			// Visual accessibility
			TagAccessibilityVisualColorblindMode, TagAccessibilityVisualHighContrast,
			TagAccessibilityVisualTextSizeAdjust,
			// Audio accessibility
			TagAccessibilityAudioSubtitles, TagAccessibilityAudioMonoAudio,
			TagAccessibilityAudioVisualCues,
			// Input accessibility
			TagAccessibilityInputRemappableControls, TagAccessibilityInputOneButtonMode,
		},

		// Property type tags are referenced by scrapers for static content (descriptions,
		// artwork paths, video paths). They use the "property" tag type. Properties are
		// one-per-type per entity (UNIQUE constraint); scrapers upsert on conflict.
		TagTypeProperty: {
			TagPropertyDescription,
			TagPropertyImageImage,
			TagPropertyImageBoxart,
			TagPropertyImageBoxart3D,
			TagPropertyImageBoxartSide,
			TagPropertyImageBoxartBack,
			TagPropertyImageScreenshot,
			TagPropertyImageThumbnail,
			TagPropertyImageMarquee,
			TagPropertyImageWheel,
			TagPropertyImageFanart,
			TagPropertyImageTitleshot,
			TagPropertyImageMap,
			TagPropertyVideo,
			TagPropertyManual,
			TagPropertyXMLGameID,
			TagPropertyGameDatabaseID,
			TagPropertyGameDatabaseContains,
			TagPropertyGameID,
			TagPropertyScreenScraperID,
			TagPropertyHasheousID,
			TagPropertyIGDBID,
			TagPropertyRetroAchievementsID,
			TagPropertyRetroAchievementsCount,
			TagPropertyRetroAchievementsPoints,
			TagPropertySteamGridDBID,
			TagPropertyVPSID,
			TagPropertyIPDBID,
			TagPropertyLaunchBoxID,
			TagPropertyTheGamesDBID,
			TagPropertyGiantBombID,
			TagPropertyMobyGamesID,
			TagPropertySteamID,
			TagPropertyGOGID,
			TagPropertyEpicID,
			TagPropertyWikipedia,
			TagPropertyHashCRC32,
			TagPropertyHashMD5,
			TagPropertyHashSHA1,
			TagPropertyHashStat,
			TagPropertyHashRetroAchievements,
			TagPropertyHashRetroAchievementsStat,
			TagPropertyImageBezel,
			TagPropertyImageMix,
			TagPropertyImagePhysical,
			TagPropertyImageFlyer,
			TagPropertyImageCabinet,
			TagPropertyLauncherOverride,
			TagPropertyMAMESetName,
			TagPropertyUserFields,
			TagPropertyTagline,
			TagPropertyRuntime,
			TagPropertyCast,
			TagPropertyTMDBID,
			TagPropertyIMDBID,
			TagPropertyTVDBID, TagPropertyAniDBID, TagPropertyTVmazeID,
			TagPropertyOriginalTitle, TagPropertyTrailer,
			TagPropertyMusicBrainzID,
			TagPropertyImagePoster,
			TagPropertyImageBanner,
			TagPropertyImageClearart, TagPropertyImageSquare, TagPropertyImageIcon, TagPropertyImageLandscape,
		},

		// Age ratings: board:level, no parent value. A source's newer rating from
		// one board replaces its older one.
		TagTypeAgeRating: ageRatingValues(),

		// Themes: two levels like genre; see themeTree.
		TagTypeTheme: themeValues(),

		TagTypeFilmGenre:     filmGenreValues,
		TagTypeMusicGenre:    musicGenreValues,
		TagTypeMusicTheme:    musicThemeValues,
		TagTypeMusicMood:     musicMoodValues,
		TagTypeCountry:       countryValues(),
		TagTypeResolution:    resolutionValues,
		TagTypeHDR:           hdrValues,
		TagTypeAudioChannels: audioChannelValues,
		TagTypeVideoCodec:    videoCodecValues,
		TagTypeAudioCodec:    audioCodecValues,
		// Audio track and subtitle languages share lang's values.
		TagTypeAudioLang: langValues,
		TagTypeSubtitle:  langValues,

		TagTypeAchievements: {TagAchievementsRetroAchievements},

		TagTypePinball: {
			TagPinballElectromechanical, TagPinballSolidState, TagPinballMechanical,
			TagPinballDigitalOnly, TagPinballFlipperless,
		},

		TagTypeDesigner: {
			// Free text: people, normalised by NormalizePersonName.
		},

		// Types with a format rule and no list. Listed so seeding creates them.
		TagTypeRating:       {},
		TagTypeCriticRating: {},
		TagTypeSeason:       {},
		TagTypeEpisode:      {},
		TagTypeIssue:        {},
		TagTypeVolume:       {},
		TagTypeUser:         {},

		TagTypeUnknown: {TagUnknown},
	}
})

// langValues are the language codes, shared by lang and subtitle.
var langValues = []TagValue{
	TagLangEN, TagLangES, TagLangFR, TagLangPT, TagLangDE, TagLangIT, TagLangSV, TagLangNL,
	TagLangDA, TagLangNO, TagLangFI,
	TagLangCS, TagLangSL, TagLangRU, TagLangPL, TagLangJA, TagLangZH, TagLangCH,
	TagLangKO,
	TagLangCA,
	TagLangAR, TagLangBG, TagLangBS, TagLangCY, TagLangEL, TagLangEO, TagLangET, TagLangFA, TagLangGA, TagLangGU,
	TagLangHE, TagLangHI, TagLangHR, TagLangHU, TagLangIS, TagLangLT, TagLangLV, TagLangMS, TagLangRO, TagLangSK,
	TagLangSQ, TagLangSR, TagLangTH, TagLangTR, TagLangUR, TagLangVI, TagLangYI,
	// Language variants
	TagLangZHTrad, TagLangZHHans, TagLangPTBR,
	TagLangFremen,
}

// Prewarm builds every lookup table and pattern this package builds on first
// use. They used to be package variables, which every process built before
// main at a cost of about 80 ms on a MiSTer, including the short-lived
// launcher process that never reads them. The service calls Prewarm once its
// API is up, so the first scan or index finds them ready as before.
func Prewarm() {
	_ = CanonicalTagDefinitions()
	_ = canonicalValueSets()
	_ = allTagMappings()
	_ = arcadeBoardSpellings()
	_ = arcadeBoardAliases()
	_ = franchiseSpellings()
	_ = franchiseAliases()
	_ = patchLabelAliases()
	_ = editionQualifiers()
	_ = structuralPrefixes()
	_ = langMap()
	_ = dumpFlagValues()
	_ = filmGenreAliases()
	_ = musicGenreAliases()
	_ = videoCodecNames()
	_ = audioCodecNames()
	_ = iso6392()
	_ = countryNames()
	_ = countryAliases()
	_ = countryValues()
	_ = countryByName()
	_ = themeTree()
	_ = themeValues()
	_ = themeNames()
	_ = filmRatingCountries()
	_ = filmRatings()
	_ = ageRatingValues()
	_ = reExtension()
	_ = reSetname()
	_ = reVersion()
	_ = reScraperID()
	_ = reScrapeRun()
	_ = reDeckTagID()
	_ = reYearDigits()
	_ = reTransBracketed()
	_ = reSquareBracket()
	_ = rePatchVersion()
	_ = reFontPatch()
	_ = reHTGDBHackMarker()
	_ = reHTGDBPatchVersion()
	_ = reHTGDBPatchLabel()
	_ = reSideOf()
	_ = reDumpFlag()
	_ = reIssueNumber()
	_ = reTrackNumber()
	_ = catalogNumberRE()
	_ = reAgeLevelPlus()
}

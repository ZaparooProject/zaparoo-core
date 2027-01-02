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

//nolint:revive // custom validation tags (letter, duration, etc.) are unknown to revive
package models

import (
	"encoding/json"
	"fmt"

	"github.com/ZaparooProject/go-zapscript"
)

type SearchParams struct {
	Systems     *[]string `json:"systems" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	PathPrefix  *string   `json:"pathPrefix,omitempty"`
	MaxResults  *int      `json:"maxResults" validate:"omitempty,gt=0,max=1000"`
	Cursor      *string   `json:"cursor,omitempty"`
	Tags        *[]string `json:"tags,omitempty" validate:"omitempty,dive,min=1"`
	Letter      *string   `json:"letter,omitempty" validate:"omitempty,letter"`
	Sort        *string   `json:"sort,omitempty" validate:"omitempty,oneof=name-asc name-desc filename-asc filename-desc added-desc"`
	Query       *string   `json:"query"`
	GroupBy     *string   `json:"groupBy,omitempty" validate:"omitempty,oneof=title"`
	TitleID     *int64    `json:"titleId,omitempty" validate:"omitempty,gt=0"`
	// Untagged keeps media carrying no tag of each listed type, at media or
	// title level. It combines with Tags as one more AND filter.
	Untagged      *[]string `json:"untagged,omitempty" validate:"omitempty,dive,min=1"`
	IncludeHidden bool      `json:"includeHidden,omitempty"`
}

// MediaTagsParams lists the tags in use. With Tags or Untagged set, it
// lists the tags of the media those filters match instead, counted per media.
type MediaTagsParams struct {
	Systems     *[]string `json:"systems" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	Tags        *[]string `json:"tags,omitempty" validate:"omitempty,dive,min=1"`
	Untagged    *[]string `json:"untagged,omitempty" validate:"omitempty,dive,min=1"`
	// Types narrows the tags returned to these types.
	Types *[]string `json:"types,omitempty" validate:"omitempty,dive,min=1"`
	// Rollup counts each value under its first segment. Needs Tags or
	// Untagged.
	Rollup        bool `json:"rollup,omitempty"`
	IncludeHidden bool `json:"includeHidden,omitempty"`
}

type BrowseParams struct {
	Systems     *[]string `json:"systems" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	Path        *string   `json:"path,omitempty"`
	RootView    *string   `json:"rootView,omitempty" validate:"omitempty,oneof=routes contents"`
	MaxResults  *int      `json:"maxResults,omitempty" validate:"omitempty,gt=0,max=1000"`
	Cursor      *string   `json:"cursor,omitempty"`
	Tags        *[]string `json:"tags,omitempty" validate:"omitempty,dive,min=1"`
	Letter      *string   `json:"letter,omitempty" validate:"omitempty,letter"`
	Sort        *string   `json:"sort,omitempty" validate:"omitempty,oneof=name-asc name-desc filename-asc filename-desc"`
	// Offset starts the page at this absolute position in the listing,
	// directories first, then files.
	Offset *int `json:"offset,omitempty" validate:"omitempty,gte=0"`
	// AnchorPath returns the page holding this path, starting at the largest
	// multiple of the page size that is not after the path's position.
	AnchorPath    *string `json:"anchorPath,omitempty" validate:"omitempty,min=1"`
	IncludeHidden bool    `json:"includeHidden,omitempty"`
	// Live lists Path straight from disk instead of from the media index,
	// for folders the index does not cover.
	Live bool `json:"live,omitempty"`
	// Recursive lists every matching game at or below Path, or in the whole
	// system without one, as one flat list with an entry per title.
	Recursive bool `json:"recursive,omitempty"`
}

type SystemsParams struct {
	Tags          *[]string `json:"tags,omitempty" validate:"omitempty,dive,min=1"`
	All           bool      `json:"all,omitempty"`
	IncludeHidden bool      `json:"includeHidden,omitempty"`
	// Covers adds how many of each system's media have a cover.
	Covers bool `json:"covers,omitempty"`
}

// LaunchersParams filters the launchers list. Systems is intentionally not
// validated against known system IDs: launcher system IDs can be launchable
// or virtual systems outside systemdefs, and an unmatched filter value should
// return an empty list rather than a validation error.
type LaunchersParams struct {
	Systems     *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
}

// RemoteActivityParams requests recent entries from the remote operations
// ledger. Limit defaults to 20 and is capped at 100.
type RemoteActivityParams struct {
	Limit *int `json:"limit,omitempty" validate:"omitempty,gt=0,max=100"`
}

type MediaIndexParams struct {
	Systems     *[]string `json:"systems" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	// Rebuild discards the media database entirely and indexes from scratch.
	// Scraped metadata is lost and must be re-scraped; user data (favourites,
	// launcher overrides) lives in UserDB and is re-applied after indexing.
	// Incompatible with a systems filter: a fresh database indexed selectively
	// would silently drop every other system's media.
	Rebuild *bool `json:"rebuild,omitempty"`
	// Queue runs the index after the media job that is running instead of
	// refusing it. A running scrape steps aside for it.
	Queue bool `json:"queue,omitempty"`
}

type RunParams struct {
	Type   *string `json:"type"`
	UID    *string `json:"uid"`
	Text   *string `json:"text"`
	Data   *string `json:"data" validate:"omitempty,hexdata"`
	Unsafe bool    `json:"unsafe"`
}

type UIRespondParams struct {
	ID       string           `json:"id" validate:"required"`
	Action   UIResponseAction `json:"action" validate:"required,oneof=dismiss select confirm"`
	ChoiceID string           `json:"choiceId,omitempty"`
}

type UIShownParams struct {
	ID string `json:"id" validate:"required"`
}

type RunScriptParams struct {
	Name      *string                  `json:"name"`
	Cmds      []zapscript.ZapScriptCmd `json:"cmds"`
	ZapScript int                      `json:"zapscript"`
	Unsafe    bool                     `json:"unsafe"`
}

type AllMappingsParams struct {
	// IncludeReadOnly also returns read-only mappings loaded from the mappings
	// folder. Defaults to false so older clients keep receiving DB mappings only.
	IncludeReadOnly bool `json:"includeReadOnly,omitempty"`
}

type AddMappingParams struct {
	Label    string `json:"label" validate:"max=255"`
	Type     string `json:"type" validate:"required,oneof=id value data traits uid text"`
	Match    string `json:"match" validate:"required,oneof=exact partial regex"`
	Pattern  string `json:"pattern" validate:"required"`
	Override string `json:"override"`
	Enabled  bool   `json:"enabled"`
}

type DeleteMappingParams struct {
	ID int `json:"id" validate:"gt=0"`
}

type UpdateMappingParams struct {
	Label    *string `json:"label" validate:"omitempty,max=255"`
	Enabled  *bool   `json:"enabled"`
	Type     *string `json:"type" validate:"omitempty,oneof=id value data traits uid text"`
	Match    *string `json:"match" validate:"omitempty,oneof=exact partial regex"`
	Pattern  *string `json:"pattern" validate:"omitempty,min=1"`
	Override *string `json:"override"`
	ID       int     `json:"id" validate:"gt=0"`
}

type ReaderWriteParams struct {
	ReaderID *string `json:"readerId,omitempty"`
	Text     string  `json:"text" validate:"required"`
}

type BackupNameParams struct {
	Name string `json:"name" validate:"required"`
}

// BackupRestoreParams names a local backup to restore and which side keeps
// account-owned library data where the backup and the linked account differ.
type BackupRestoreParams struct {
	Name string `json:"name" validate:"required"`
	// LibrarySync is "account" (the default) or "backup".
	LibrarySync string `json:"librarySync,omitempty"`
}

type BackupRemoteRestoreParams struct {
	ID string `json:"id" validate:"required"`
	// LibrarySync is "account" (the default) or "backup".
	LibrarySync string `json:"librarySync,omitempty"`
}

type BackupRemoteInspectParams struct {
	ID string `json:"id" validate:"required"`
}

type SettingsAuthStatusParams struct {
	URL string `json:"url,omitempty" validate:"omitempty,url"`
	// Provider asks for a login-based provider's state instead of a URL
	// probe. Only "screenscraper", "retroachievements" and "steamgriddb" are
	// accepted.
	Provider string `json:"provider,omitempty"`
}

// SettingsAuthLoginParams saves a username and password for a service that
// has no link flow. The password is write-only: no method returns it.
type SettingsAuthLoginParams struct {
	Provider string `json:"provider"`
	Username string `json:"username"`
	Password string `json:"password"` //nolint:gosec // G117: write-only credential param
}

// SettingsAuthUnlinkParams selects what settings.auth.unlink removes. An
// empty provider, or "zaparoo", unlinks the Online account as before.
type SettingsAuthUnlinkParams struct {
	Provider string `json:"provider,omitempty"`
}

type SettingsAuthLinkParams struct {
	// URL overrides the auth server base URL; defaults to the official
	// Zaparoo API. It is required for the romm and jellyfin providers. For
	// plex it may be omitted when the account owns one server with a direct
	// connection, shared servers aside; otherwise it must be an address Plex
	// lists for the server.
	URL string `json:"url,omitempty" validate:"omitempty,url"`
	// Provider is the service the device links to: zaparoo (the default),
	// romm, a RomM server Core then uses as a game library, or plex or
	// jellyfin, a media server whose library Core indexes and plays.
	Provider string `json:"provider,omitempty" validate:"omitempty,oneof=zaparoo romm plex jellyfin"`
}

type ReaderWriteCancelParams struct {
	ReaderID *string `json:"readerId,omitempty"`
}

// ReadersPortsParams names the driver to list candidate paths for.
type ReadersPortsParams struct {
	Driver string `json:"driver" validate:"required,min=1"`
}

// TokensResolveParams optionally limits tokens.resolve to the last token
// read on one reader.
type TokensResolveParams struct {
	ReaderID *string `json:"readerId,omitempty"`
}

type ReaderConnection struct {
	Enabled  *bool     `json:"enabled,omitempty"`
	Features *[]string `json:"features,omitempty"`
	Name     *string   `json:"name,omitempty"`
	// ReceiverGain is a PN532 reader's receiver gain in dB. Left as it is
	// when omitted; 0 goes back to the driver's.
	ReceiverGain *int   `json:"receiverGain,omitempty" validate:"omitempty,oneof=0 18 23 33 38 43 48"`
	Driver       string `json:"driver" validate:"required,min=1"`
	Path         string `json:"path"`
	IDSource     string `json:"idSource,omitempty"`
	ScanMode     string `json:"scanMode,omitempty"`
}

type SystemDefault struct {
	// PauseOnLaunch is left as it is when omitted, so a client that does not
	// know the field keeps the value config.toml holds.
	PauseOnLaunch *bool  `json:"pauseOnLaunch,omitempty"`
	System        string `json:"system" validate:"required,system"`
	Launcher      string `json:"launcher,omitempty"`
	BeforeExit    string `json:"beforeExit,omitempty" validate:"omitempty,max=4096"`
}

// IsEnabled returns whether this connection is enabled.
// nil (omitted) and true both mean enabled; only explicit false disables.
func (r ReaderConnection) IsEnabled() bool { //nolint:gocritic // hugeParam
	return r.Enabled == nil || *r.Enabled
}

// ConnectionLabel names this connection for an error message, in the same
// driver:path form the config file and logs use.
func (r ReaderConnection) ConnectionLabel() string { //nolint:gocritic // hugeParam
	return r.Driver + ":" + r.Path
}

type UpdateSettingsParams struct {
	RunZapScript            *bool     `json:"runZapScript"`
	DebugLogging            *bool     `json:"debugLogging"`
	AudioScanFeedback       *bool     `json:"audioScanFeedback"`
	ReadersAutoDetect       *bool     `json:"readersAutoDetect"`
	ErrorReporting          *bool     `json:"errorReporting"`
	Encryption              *bool     `json:"encryption"`
	BLEEnabled              *bool     `json:"bleEnabled"`
	BackupRemoteEnabled     *bool     `json:"backupRemoteEnabled"`
	PlaytimeSyncEnabled     *bool     `json:"playtimeSyncEnabled"`
	LibrarySyncEnabled      *bool     `json:"librarySyncEnabled"`
	RemoteControlEnabled    *bool     `json:"remoteControlEnabled"`
	UpdateChannel           *string   `json:"updateChannel" validate:"omitempty,oneof=stable beta"`
	BackupRemoteSchedule    *string   `json:"backupRemoteSchedule" validate:"omitempty,oneof=daily weekly manual"`
	BackupRemoteAutoBackup  *bool     `json:"backupRemoteAutoBackup"`
	ReadersScanMode         *string   `json:"readersScanMode" validate:"omitempty,oneof=tap hold"`
	AudioMidiSoundFont      *string   `json:"audioMidiSoundFont" validate:"omitempty,max=4096"`
	ReadersScanExitDelay    *float32  `json:"readersScanExitDelay" validate:"omitempty,gte=0"`
	ReadersScanIgnoreSystem *[]string `json:"readersScanIgnoreSystems" validate:"omitempty,dive,system"`
	// dive is what makes the tags on ReaderConnection run at all: without it
	// the validator stops at the slice and every element goes unchecked.
	ReadersConnect            *[]ReaderConnection `json:"readersConnect,omitempty" validate:"omitempty,dive"`
	SystemDefaults            *[]SystemDefault    `json:"systemDefaults,omitempty" validate:"omitempty,dive"`
	LauncherPreference        *[]string           `json:"launcherPreference,omitempty" validate:"omitempty,dive,required"`
	AudioVolume               *int                `json:"audioVolume" validate:"omitempty,gte=0,lte=200"`
	AudioMusicVolume          *int                `json:"audioMusicVolume" validate:"omitempty,gte=0,lte=200"`
	AudioMusicAutoplay        *bool               `json:"audioMusicAutoplay"`
	AudioNormalize            *bool               `json:"audioNormalize"`
	AudioMusicPauseOnLaunch   *bool               `json:"audioMusicPauseOnLaunch"`
	LaunchGuardEnabled        *bool               `json:"launchGuardEnabled"`
	LaunchGuardTimeout        *float32            `json:"launchGuardTimeout" validate:"omitempty,gte=-1"`
	LaunchGuardDelay          *float32            `json:"launchGuardDelay" validate:"omitempty,gte=0"`
	LaunchGuardRequireConfirm *bool               `json:"launchGuardRequireConfirm"`
	ProfilesRequireForLaunch  *bool               `json:"profilesRequireForLaunch"`
	ProfilesSwapData          *bool               `json:"profilesSwapData"`
	UpdateCheck               *bool               `json:"updateCheck"`
	UpdateInstall             *bool               `json:"updateInstall"`
	// MediaImageDir is [media] image_dir; "" restores the default.
	MediaImageDir *string `json:"mediaImageDir" validate:"omitempty,max=4096"`
	// MediaThumbCacheMaxMB is [media] thumb_cache_max_mb; 0 restores the default.
	MediaThumbCacheMaxMB *int `json:"mediaThumbCacheMaxMb" validate:"omitempty,gte=0,lte=1048576"`
	// ScraperMedia is [scraper] media, the kinds downloading scrapers fetch.
	// An empty list downloads nothing.
	ScraperMedia *[]string `json:"scraperMedia,omitempty" validate:"omitempty,max=32,dive,required,max=32"`
	// ScraperMediaReset restores the default [scraper] media when true.
	ScraperMediaReset *bool `json:"scraperMediaReset,omitempty"`
	// ScraperMaxImageSize is [scraper] max_image_size in pixels, 64-4096; 0
	// restores the default.
	ScraperMaxImageSize *int `json:"scraperMaxImageSize,omitempty" validate:"omitempty,gte=0,lte=4096"`
	AdminSettingsParams
}

type UpdatePlaytimeLimitsParams struct {
	Enabled      *bool     `json:"enabled"`
	Daily        *string   `json:"daily" validate:"omitempty,duration"`
	Session      *string   `json:"session" validate:"omitempty,duration"`
	SessionReset *string   `json:"sessionReset" validate:"omitempty,duration"`
	Warnings     *[]string `json:"warnings" validate:"omitempty,dive,duration"`
	Retention    *int      `json:"retention" validate:"omitempty,gte=0"`
	// Launches is how many games can be started each day; 0 for no limit.
	Launches *int `json:"launches" validate:"omitempty,gte=0,lte=1000"`
	// Bank turns the time bank on or off.
	Bank *bool `json:"bank"`
	// BankDeposit is added to the time bank each day; "" for none.
	BankDeposit *string `json:"bankDeposit" validate:"omitempty,duration"`
	// BankMax is the most the time bank can hold; "" for no cap.
	BankMax *string `json:"bankMax" validate:"omitempty,duration"`
}

// SetPlaytimeBankParams sets a time bank's balance.
type SetPlaytimeBankParams struct {
	// ProfileID is the profile whose bank is set; omitted or "" is the
	// shared profile.
	ProfileID string `json:"profileId" validate:"omitempty,max=128"`
	// Balance is the new balance, in Go duration format.
	Balance string `json:"balance" validate:"required,duration"`
}

// ExtendPlaytimeParams asks for extra time on the session currently being
// limited. The recipient is never named by the caller: a grant always
// applies to the profile governing playtime right now, so it cannot be
// aimed at somebody else's session.
type ExtendPlaytimeParams struct {
	// Duration is the time to add, in Go duration format. Required for
	// mode "duration" and ignored otherwise.
	Duration *string `json:"duration" validate:"omitempty,duration"`
	// Launches adds launches for today. Required for mode "launches",
	// optional for "duration" and not allowed for "today".
	Launches *int `json:"launches" validate:"omitempty,min=1,max=100"`
	// RequestID makes a grant idempotent across retries. Repeating a
	// request ID reports the original grant instead of adding more time.
	RequestID string `json:"requestId" validate:"omitempty,max=128"`
	// Mode is "duration", "today" or "launches".
	Mode string `json:"mode" validate:"required,oneof=duration today launches"`
}

type NewClientParams struct {
	Name string `json:"name" validate:"required,min=1,max=255"`
}

type DeleteClientParams struct {
	ID string `json:"id" validate:"required,min=1"`
}

// ClientsPairStartParams configures a new pairing flow. Role is the
// permission role the paired client will receive ("admin" or "member");
// empty defaults to member.
type ClientsPairStartParams struct {
	Role string `json:"role" validate:"omitempty,oneof=admin member"`
}

// NewProfileParams creates a profile. Nil limit fields inherit the global
// config; a "0" duration means explicitly unlimited.
type NewProfileParams struct {
	PIN           *string `json:"pin" validate:"omitempty,numeric,min=4,max=8"`
	LimitsEnabled *bool   `json:"limitsEnabled"`
	DailyLimit    *string `json:"dailyLimit" validate:"omitempty,duration"`
	SessionLimit  *string `json:"sessionLimit" validate:"omitempty,duration"`
	BankEnabled   *bool   `json:"bankEnabled"`
	BankDeposit   *string `json:"bankDeposit" validate:"omitempty,duration"`
	BankMax       *string `json:"bankMax" validate:"omitempty,duration"`
	LaunchLimit   *int    `json:"launchLimit" validate:"omitempty,min=0,max=1000"`
	Name          string  `json:"name" validate:"required,min=1,max=255"`
	Role          string  `json:"role" validate:"omitempty,oneof=admin member"`
}

// UpdateProfileParams updates a profile. Omitted fields are unchanged; an
// empty duration string clears that override back to inheriting global
// config. ClearPIN removes the PIN; ClearLimits resets all limit overrides
// back to inheriting global config before any limit fields in the same
// request are applied (clear-then-set); RegenerateSwitchID issues a new
// switch ID (lost-card replacement).
type UpdateProfileParams struct {
	Name               *string `json:"name" validate:"omitempty,min=1,max=255"`
	PIN                *string `json:"pin" validate:"omitempty,numeric,min=4,max=8"`
	LimitsEnabled      *bool   `json:"limitsEnabled"`
	DailyLimit         *string `json:"dailyLimit" validate:"omitempty,duration"`
	SessionLimit       *string `json:"sessionLimit" validate:"omitempty,duration"`
	BankEnabled        *bool   `json:"bankEnabled"`
	BankDeposit        *string `json:"bankDeposit" validate:"omitempty,duration"`
	BankMax            *string `json:"bankMax" validate:"omitempty,duration"`
	LaunchLimit        *int    `json:"launchLimit" validate:"omitempty,min=0,max=1000"`
	Role               *string `json:"role" validate:"omitempty,oneof=admin member"`
	ProfileID          string  `json:"profileId" validate:"required,min=1"`
	ClearPIN           bool    `json:"clearPin"`
	ClearLimits        bool    `json:"clearLimits"`
	RegenerateSwitchID bool    `json:"regenerateSwitchId"`
}

type DeleteProfileParams struct {
	ProfileID string `json:"profileId" validate:"required,min=1"`
}

// DeckItemInput names one deck member as a client supplies it. kind "media"
// names an indexed game by mediaId or system plus path and is stored as a
// script item Core composes; "script" carries a name and ZapScript; "card"
// names an online card by ID with its scripts and metadata as pulled. In the
// items of decks.update, an input with only an id instead keeps that existing
// item as it is.
type DeckItemInput struct {
	ID        *int64                `json:"id,omitempty"`
	MediaID   *int64                `json:"mediaId,omitempty"`
	Metadata  json.RawMessage       `json:"metadata,omitempty"`
	Kind      string                `json:"kind" validate:"omitempty,oneof=media script card"`
	Name      string                `json:"name" validate:"max=100"`
	ZapScript string                `json:"zapscript" validate:"max=5000"`
	CardID    string                `json:"cardId" validate:"max=64"`
	System    string                `json:"system"`
	Path      string                `json:"path"`
	Scripts   []DeckCardScriptInput `json:"scripts,omitempty" validate:"omitempty,dive"`
}

// DeckCardScriptInput is one script of a card item.
type DeckCardScriptInput struct {
	Name      string `json:"name"`
	ZapScript string `json:"zapscript" validate:"required,max=5000"`
}

// DecksParams lists decks. System and Path name one game, both or neither;
// when given, every deck reports which of its items are linked to it.
type DecksParams struct {
	System *string `json:"system" validate:"omitempty,min=1"`
	Path   *string `json:"path" validate:"omitempty,min=1"`
}

// DecksImageParams asks for a deck's cover, or for a card item's art when
// ItemID is set. MaxSize and Delivery work as in media.image.
type DecksImageParams struct {
	ItemID   *int64 `json:"itemId,omitempty"`
	MaxSize  *int32 `json:"maxSize,omitempty" validate:"omitempty,gt=0,max=8192"`
	DeckID   string `json:"deckId" validate:"required,min=1"`
	Delivery string `json:"delivery,omitempty" validate:"omitempty,oneof=inline localPath"`
}

// Deck cover kinds for decks.update.
const (
	DeckCoverKindMedia  = "media"
	DeckCoverKindFile   = "file"
	DeckCoverKindBrowse = "browse"
	DeckCoverKindUpload = "upload"
	DeckCoverKindNone   = "none"
)

// DeckCoverInput sets or removes a deck's cover: a game's art (system and
// path), an image file on the Core host (path), an image picked with
// files.browse (root and path), a finished upload (uploadId), or none.
type DeckCoverInput struct {
	Kind     string `json:"kind" validate:"required,oneof=media file browse upload none"`
	System   string `json:"system,omitempty"`
	Path     string `json:"path,omitempty"`
	Root     string `json:"root,omitempty"`
	UploadID string `json:"uploadId,omitempty"`
}

type DecksGetParams struct {
	DeckID string `json:"deckId" validate:"required,min=1"`
}

type DecksNewParams struct {
	Name        string          `json:"name" validate:"required,min=1,max=100"`
	Description string          `json:"description" validate:"max=1000"`
	Items       []DeckItemInput `json:"items" validate:"max=120,dive"`
}

// DecksUpdateParams edits a deck. items replaces the whole list and may keep
// existing items by id; addItems appends; removeItemIds drops members by
// their item id. They are applied as remove, replace, then append.
type DecksUpdateParams struct {
	Name          *string          `json:"name" validate:"omitempty,min=1,max=100"`
	Description   *string          `json:"description" validate:"omitempty,max=1000"`
	Items         *[]DeckItemInput `json:"items" validate:"omitempty,max=120,dive"`
	Cover         *DeckCoverInput  `json:"cover"`
	DeckID        string           `json:"deckId" validate:"required,min=1"`
	AddItems      []DeckItemInput  `json:"addItems" validate:"omitempty,max=120,dive"`
	RemoveItemIDs []int64          `json:"removeItemIds"`
}

type DecksDeleteParams struct {
	DeckID string `json:"deckId" validate:"required,min=1"`
}

// DecksOpenParams opens a deck as the active playlist. Slot selects the
// media slot, as the playlist commands' slot argument does.
type DecksOpenParams struct {
	DeckID string `json:"deckId" validate:"required,min=1"`
	Slot   string `json:"slot"`
}

// SwitchProfileParams switches the device's active profile. Exactly one of
// ProfileID or SwitchID selects the target; both omitted (or null) means
// deactivate. PIN is required when the target profile has one set.
type SwitchProfileParams struct {
	ProfileID *string `json:"profileId"`
	SwitchID  *string `json:"switchId"`
	PIN       *string `json:"pin"`
}

// VerifyProfileParams verifies a profile credential without switching.
// Exactly one of ProfileID (with PIN when the profile has one), SwitchID
// (a bearer credential) or Scan must be given. Scan waits for the next card
// a reader scans and verifies the switch ID on it; the card does not run.
type VerifyProfileParams struct {
	ProfileID *string `json:"profileId"`
	SwitchID  *string `json:"switchId"`
	PIN       *string `json:"pin"`
	Scan      bool    `json:"scan,omitempty"`
}

type MediaStartedParams struct {
	SystemID   string `json:"systemId" validate:"required"`
	SystemName string `json:"systemName" validate:"required"`
	MediaPath  string `json:"mediaPath" validate:"required"`
	MediaName  string `json:"mediaName" validate:"required"`
	Slot       string `json:"slot,omitempty"`
}

// ActiveMediaQueryParams holds the optional filter parameters for the media.active method.
// Slot selects which slot to read; defaults to primary when empty.
type ActiveMediaQueryParams struct {
	Slot string `json:"slot,omitempty"`
}

type UpdateActiveMediaParams struct {
	SystemID  string `json:"systemId" validate:"required"`
	MediaPath string `json:"mediaPath" validate:"required"`
	MediaName string `json:"mediaName" validate:"required"`
}

type MediaStoppedParams struct {
	SystemID   string `json:"systemId"`
	SystemName string `json:"systemName"`
	MediaName  string `json:"mediaName"`
	MediaPath  string `json:"mediaPath"`
	LauncherID string `json:"launcherId"`
	Slot       string `json:"slot,omitempty"`
	// Reason says why the media stopped; see the MediaStopReason constants.
	// Clients written before it existed ignore the field.
	Reason  string `json:"reason,omitempty"`
	Elapsed int    `json:"elapsed"`
}

// MediaStopReason values for MediaStoppedParams.Reason.
const (
	// MediaStopReasonFinished means the media reached its natural end.
	MediaStopReasonFinished = "finished"
	// MediaStopReasonExited means the media stopped without Core asking it
	// to, such as a player quitting a game back to the menu.
	MediaStopReasonExited = "exited"
	// MediaStopReasonStopped means Core stopped the media on request.
	MediaStopReasonStopped = "stopped"
	// MediaStopReasonReplaced means other media took its place.
	MediaStopReasonReplaced = "replaced"
	// MediaStopReasonIdle means Core stopped the media because a locked
	// kiosk device was left untouched for its idle timeout.
	MediaStopReasonIdle = "idle"
)

type MediaHistoryParams struct {
	Systems       *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem   *bool     `json:"fuzzySystem,omitempty"`
	DistinctMedia *bool     `json:"distinctMedia,omitempty"`
	Limit         *int      `json:"limit,omitempty" validate:"omitempty,gt=0,max=100"`
	Cursor        *string   `json:"cursor,omitempty"`
}

type MediaHistoryTopParams struct {
	Systems     *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	Since       *string   `json:"since,omitempty"`
	Limit       *int      `json:"limit,omitempty" validate:"omitempty,gt=0,max=100"`
}

// MediaArtworkRandomParams asks for random media that have indexed artwork.
// The library filters mean the same as in SearchParams.
type MediaArtworkRandomParams struct {
	Systems     *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	PathPrefix  *string   `json:"pathPrefix,omitempty"`
	Limit       *int      `json:"limit,omitempty" validate:"omitempty,gt=0,max=50"`
	ImageTypes  []string  `json:"imageTypes" validate:"required,min=1,max=12,dive,min=1"`
	Tags        []string  `json:"tags,omitempty" validate:"omitempty,dive,min=1"`
	ExcludeIDs  []int64   `json:"excludeIds,omitempty" validate:"omitempty,max=500,dive,gt=0"`
	// IncludeHidden returns user-hidden media and media in hidden folders.
	IncludeHidden bool `json:"includeHidden,omitempty"`
}

type MediaMetaParams struct {
	MediaID *int64 `json:"mediaId,omitempty"`
	System  string `json:"system" validate:"omitempty,min=1"`
	Path    string `json:"path"   validate:"omitempty,min=1"`
}

// MediaVersionsParams names one media item, by mediaId or by system and path,
// whose other versions are wanted.
type MediaVersionsParams struct {
	MediaID       *int64  `json:"mediaId,omitempty"`
	MaxResults    *int    `json:"maxResults,omitempty" validate:"omitempty,gt=0,max=100"`
	Cursor        *string `json:"cursor,omitempty"`
	IncludeHidden *bool   `json:"includeHidden,omitempty"`
	System        string  `json:"system,omitempty" validate:"omitempty,min=1"`
	Path          string  `json:"path,omitempty" validate:"omitempty,min=1"`
}

// MediaSimilarParams names one media item, by mediaId or by system and path,
// to find media like.
type MediaSimilarParams struct {
	MediaID     *int64    `json:"mediaId,omitempty"`
	Systems     *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	MaxResults  *int      `json:"maxResults,omitempty" validate:"omitempty,gt=0,max=50"`
	System      string    `json:"system,omitempty" validate:"omitempty,min=1"`
	Path        string    `json:"path,omitempty" validate:"omitempty,min=1"`
}

// MediaRecommendedParams shapes the active profile's recommendations.
// MaxResults is the most items one section holds. Layout "queue" returns one
// ranked section of kind "queue" instead of sections, and ignores
// MaxSections.
type MediaRecommendedParams struct {
	Systems     *[]string `json:"systems,omitempty" validate:"omitempty,dive,min=1"`
	FuzzySystem *bool     `json:"fuzzySystem,omitempty"`
	MaxResults  *int      `json:"maxResults,omitempty" validate:"omitempty,gt=0,max=30"`
	MaxSections *int      `json:"maxSections,omitempty" validate:"omitempty,gt=0,max=12"`
	Layout      *string   `json:"layout,omitempty" validate:"omitempty,oneof=sections queue"`
}

// Layouts of media.recommended.
const (
	RecommendedLayoutSections = "sections"
	RecommendedLayoutQueue    = "queue"
)

type MediaTagsUpdateParams struct {
	MediaID *int64   `json:"mediaId,omitempty"`
	System  string   `json:"system" validate:"omitempty,min=1"`
	Path    string   `json:"path"   validate:"omitempty,min=1"`
	Add     []string `json:"add,omitempty" validate:"omitempty,dive,min=1"`
	Remove  []string `json:"remove,omitempty" validate:"omitempty,dive,min=1"`
}

type MediaMetaUpdateParams struct {
	MediaID *int64          `json:"mediaId,omitempty"`
	System  string          `json:"system" validate:"omitempty,min=1"`
	Path    string          `json:"path"   validate:"omitempty,min=1"`
	Media   json.RawMessage `json:"media,omitempty"`
}

// Image sources for a media.meta.update image.
const (
	MediaImageKindFile   = "file"
	MediaImageKindUpload = "upload"
	MediaImageKindBrowse = "browse"
)

// MediaImageInput names the image a media.meta.update image field takes: a
// file on the Core host by absolute path (path), a finished upload
// (uploadId), or an image picked with files.browse (root and path).
type MediaImageInput struct {
	Kind     string `json:"kind" validate:"required,oneof=file upload browse"`
	Path     string `json:"path,omitempty"`
	UploadID string `json:"uploadId,omitempty"`
	Root     string `json:"root,omitempty"`
}

// FilesBrowseParams lists the browse roots when Root is empty, and one
// folder under a root otherwise.
type FilesBrowseParams struct {
	Offset  *int   `json:"offset,omitempty" validate:"omitempty,gte=0"`
	Limit   *int   `json:"limit,omitempty" validate:"omitempty,gte=1,lte=500"`
	Purpose string `json:"purpose" validate:"required,oneof=image audio"`
	Root    string `json:"root,omitempty" validate:"omitempty,max=64"`
	Path    string `json:"path,omitempty" validate:"omitempty,max=4096"`
}

type FilesImageParams struct {
	MaxSize  *int32 `json:"maxSize,omitempty" validate:"omitempty,gt=0,max=8192"`
	Root     string `json:"root" validate:"required,min=1,max=64"`
	Path     string `json:"path" validate:"required,min=1,max=4096"`
	Delivery string `json:"delivery,omitempty" validate:"omitempty,oneof=inline localPath"`
}

type UploadsBeginParams struct {
	Purpose string `json:"purpose" validate:"required,min=1,max=64"`
	SHA256  string `json:"sha256" validate:"required,len=64,hexadecimal"`
	Size    int64  `json:"size" validate:"required,gt=0"`
}

type UploadsChunkParams struct {
	Offset   *int64 `json:"offset" validate:"required,gte=0"`
	UploadID string `json:"uploadId" validate:"required,min=1,max=64"`
	// Data is the chunk's bytes, base64 encoded.
	Data string `json:"data" validate:"required,min=1"`
}

type UploadsIDParams struct {
	UploadID string `json:"uploadId" validate:"required,min=1,max=64"`
}

type MediaAssetParams struct {
	MediaID   *int64 `json:"mediaId,omitempty"`
	Offset    *int64 `json:"offset,omitempty"`
	Length    *int64 `json:"length,omitempty"`
	System    string `json:"system" validate:"omitempty,min=1"`
	Path      string `json:"path" validate:"omitempty,min=1"`
	AssetType string `json:"assetType"`
	ETag      string `json:"etag,omitempty"`
}

type MediaImageParams struct {
	MediaID *int64 `json:"mediaId,omitempty"`
	// MaxSize is a hint for the longest edge (in pixels) of the returned image.
	// The server resizes down to fit a MaxSize×MaxSize box and caches the result;
	// omit it to receive the full-size image. Requests are snapped to a small set
	// of standard sizes server-side, so the returned image may be larger than
	// requested — clients should downscale to their final display size.
	MaxSize    *int32   `json:"maxSize,omitempty" validate:"omitempty,gt=0,max=8192"`
	System     string   `json:"system"            validate:"omitempty,min=1"`
	Path       string   `json:"path"              validate:"omitempty,min=1"`
	Delivery   string   `json:"delivery,omitempty" validate:"omitempty,oneof=inline localPath"`
	ImageTypes []string `json:"imageTypes"        validate:"omitempty,dive,min=1"`
}

type MediaScrapeParams struct {
	Scope     *MediaScrapeScope `json:"scope,omitempty"`
	ScraperID string            `json:"scraperId" validate:"required,min=1"`
	Systems   []string          `json:"systems"   validate:"omitempty,dive,min=1"`
	Force     bool              `json:"force"`
	// SkipImages imports metadata only, leaving out images, videos and
	// manuals. Only scrapers reporting supportsSkipImages accept it.
	SkipImages bool `json:"skipImages,omitempty"`
	// Queue runs the scrape after the media job that is running instead of
	// refusing it.
	Queue bool `json:"queue,omitempty"`
}

// MediaScrapeCancelParams names one scraper to stop. Without it every running
// and waiting scrape is cancelled.
type MediaScrapeCancelParams struct {
	ScraperID string `json:"scraperId,omitempty"`
}

type MediaLookupCandidatesParams struct {
	FuzzySystem *bool  `json:"fuzzySystem,omitempty"`
	MaxResults  *int   `json:"maxResults,omitempty" validate:"omitempty,min=1,max=5"`
	Name        string `json:"name" validate:"required,min=1,max=256"`
	System      string `json:"system" validate:"required,min=1,max=256"`
}

type MediaLookupParams struct {
	FuzzySystem *bool  `json:"fuzzySystem,omitempty"`
	Name        string `json:"name" validate:"required,min=1"`
	System      string `json:"system" validate:"required,min=1"`
}

// PlaylistsUpdateParams changes the shuffle and repeat of the playlist open
// in a slot. At least one of Shuffle and Repeat is required.
type PlaylistsUpdateParams struct {
	Shuffle *bool   `json:"shuffle,omitempty"`
	Repeat  *string `json:"repeat,omitempty"`
	Slot    string  `json:"slot,omitempty"`
}

// MediaActiveImageParams asks for the cover art of the audio track playing
// in a slot. MaxSize and Delivery work as they do for media.image.
type MediaActiveImageParams struct {
	MaxSize  *int32 `json:"maxSize,omitempty" validate:"omitempty,gt=0,max=8192"`
	Slot     string `json:"slot,omitempty"`
	Delivery string `json:"delivery,omitempty" validate:"omitempty,oneof=inline localPath"`
}

type MediaControlParams struct {
	Args   map[string]string `json:"args,omitempty"`
	Action string            `json:"action" validate:"required,min=1"`
	Slot   string            `json:"slot,omitempty"`
}

// MediaLevelsSubscribeParams turns the media.levels notification on or off
// for the calling connection.
type MediaLevelsSubscribeParams struct {
	Enabled *bool `json:"enabled" validate:"required"`
}

type DeleteInboxParams struct {
	ID int64 `json:"id" validate:"gt=0"`
}

type SettingsAuthClaimParams struct {
	ClaimURL string `json:"claimUrl" validate:"required,url"`
	Token    string `json:"token" validate:"required"`
}

type InputKeyboardParams struct {
	Keys string `json:"keys" validate:"required,min=1"`
}

type InputGamepadParams struct {
	// Player is the player the buttons are pressed as, a number from 1 or
	// "virtual" for the virtual gamepad. Empty presses as player 1 where the
	// platform can, and on the virtual gamepad otherwise.
	Player  GamepadPlayer `json:"player,omitempty"`
	Buttons string        `json:"buttons" validate:"required,min=1"`
}

// GamepadPlayer is a player argument given as a JSON number or string.
type GamepadPlayer string

func (p *GamepadPlayer) UnmarshalJSON(data []byte) error {
	var number json.Number
	if err := json.Unmarshal(data, &number); err == nil {
		*p = GamepadPlayer(number.String())
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("player must be a number or a string: %w", err)
	}
	*p = GamepadPlayer(text)
	return nil
}

type MediaTitleParseParams struct {
	SystemID string `json:"systemId" validate:"required,min=1"`
	Path     string `json:"path" validate:"required,min=1"`
}

// UpdateApplyParams are the optional arguments to update.apply. Force lets a
// person go ahead while something is playing that a restart will close; it does
// not get past anything that would risk their data.
type UpdateApplyParams struct {
	Force bool `json:"force"`
}

// DeviceBluetoothScanParams starts a Bluetooth scan. Unless All is set, only
// gamepads and joysticks are listed besides paired devices.
type DeviceBluetoothScanParams struct {
	TimeoutSeconds *int `json:"timeoutSeconds" validate:"omitempty,min=1,max=120"`
	All            bool `json:"all"`
}

// DeviceBluetoothDeviceParams names one Bluetooth device by its address.
type DeviceBluetoothDeviceParams struct {
	ID string `json:"id" validate:"required"`
}

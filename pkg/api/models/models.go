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

package models

import (
	"encoding/json"
	"strings"
)

const (
	NotificationReadersConnected     = "readers.added"
	NotificationReadersDisconnected  = "readers.removed"
	NotificationReadersTokens        = "readers.tokens" //nolint:gosec // not a credential
	NotificationRunning              = "running"
	NotificationTokensAdded          = "tokens.added"
	NotificationTokensRemoved        = "tokens.removed"
	NotificationTokensModifiers      = "tokens.modifiers" //nolint:gosec // not a credential
	NotificationStopped              = "media.stopped"
	NotificationStarted              = "media.started"
	NotificationMediaIndexing        = "media.indexing"
	NotificationMediaScraping        = "media.scraping"
	NotificationMediaVisibility      = "media.visibility"
	NotificationMediaHistoryChanged  = "media.history.changed"
	NotificationMediaTagsChanged     = "media.tags.changed"
	NotificationTokensStaged         = "tokens.staged"
	NotificationTokensStagedReady    = "tokens.staged.ready" //nolint:gosec // not a credential
	NotificationPlaytimeLimitReached = "playtime.limit.reached"
	NotificationPlaytimeLimitWarning = "playtime.limit.warning"
	NotificationPlaytimeExtended     = "playtime.extended"
	NotificationInboxAdded           = "inbox.added"
	NotificationClientsPaired        = "clients.paired"
	NotificationProfilesActive       = "profiles.active"
	NotificationProfilesData         = "profiles.data"
	NotificationDecksChanged         = "decks.changed"
	NotificationUIChanged            = "ui.changed"
	NotificationUIUpdated            = "ui.updated"
	NotificationAuthLinkStatus       = "auth.link.status"
	NotificationBackupState          = "backup.state"
	NotificationUpdateState          = "update.state"
	NotificationRunFailed            = "run.failed"
	NotificationDeviceChanged        = "device.changed"
	NotificationDeviceBluetooth      = "device.bluetooth.changed"
	NotificationPlaylistsChanged     = "playlists.changed"
	NotificationMediaPlayback        = "media.playback"
	NotificationMediaLevels          = "media.levels"
	NotificationCardsArcade          = "cards.arcade"
)

// Arcade card states reported by the cards.arcade notification.
const (
	// ArcadeCardPending is a saved arcade card waiting for its Zaparoo card
	// to be tapped so it can be written.
	ArcadeCardPending = "pending"
	// ArcadeCardSaved is an arcade card written to its Zaparoo card.
	ArcadeCardSaved = "saved"
	// ArcadeCardFailed is an arcade card that could not be loaded, inserted
	// or saved.
	ArcadeCardFailed = "failed"
)

// Profile data swap statuses reported by the profiles.data notification.
const (
	ProfilesDataApplied     = "applied"
	ProfilesDataDeferred    = "deferred"
	ProfilesDataFailed      = "failed"
	ProfilesDataUnavailable = "unavailable"
)

const (
	PlaytimeLimitReasonSession = "session"
	PlaytimeLimitReasonDaily   = "daily"
	// PlaytimeLimitReasonLaunches is the daily launch limit.
	PlaytimeLimitReasonLaunches = "launches"
	// PlaytimeLimitReasonBank is an empty time bank.
	PlaytimeLimitReasonBank = "bank"

	// PlaytimeExtendModeDuration adds time to every time limit that is set:
	// the current session, today's daily limit and the time bank.
	PlaytimeExtendModeDuration = "duration"
	// PlaytimeExtendModeToday lifts the session limit, the launch limit and
	// the time bank until midnight. The daily limit still applies.
	PlaytimeExtendModeToday = "today"
	// PlaytimeExtendModeLaunches adds launches for today and no time.
	PlaytimeExtendModeLaunches = "launches"
)

type UIEventKind string

const (
	UIEventKindNotice  UIEventKind = "notice"
	UIEventKindLoader  UIEventKind = "loader"
	UIEventKindPicker  UIEventKind = "picker"
	UIEventKindConfirm UIEventKind = "confirm"
)

// UI progress stages reported in a UI event's progress.
const (
	// UIProgressStageDownload is a file being fetched onto the device.
	UIProgressStageDownload = "download"
	// UIProgressStageExtract is a downloaded archive being unpacked.
	UIProgressStageExtract = "extract"
)

type UIResponseAction string

const (
	UIResponseActionDismiss UIResponseAction = "dismiss"
	UIResponseActionSelect  UIResponseAction = "select"
	UIResponseActionConfirm UIResponseAction = "confirm"
)

type UIOutcome string

const (
	UIOutcomeConfirmed  UIOutcome = "confirmed"
	UIOutcomeSelected   UIOutcome = "selected"
	UIOutcomeDismissed  UIOutcome = "dismissed"
	UIOutcomeTimedOut   UIOutcome = "timed_out"
	UIOutcomeCompleted  UIOutcome = "completed"
	UIOutcomeSuperseded UIOutcome = "superseded"
	UIOutcomeCancelled  UIOutcome = "cancelled"
)

const (
	MethodLaunch                      = "launch" // DEPRECATED
	MethodRun                         = "run"
	MethodConfirm                     = "confirm"
	MethodUI                          = "ui"
	MethodUIRespond                   = "ui.respond"
	MethodUIShown                     = "ui.shown"
	MethodRunScript                   = "run.script"
	MethodStop                        = "stop"
	MethodTokens                      = "tokens"
	MethodMedia                       = "media"
	MethodMediaGenerate               = "media.generate"
	MethodMediaGenerateCancel         = "media.generate.cancel"
	MethodMediaGenerateResume         = "media.generate.resume"
	MethodMediaIndex                  = "media.index" // DEPRECATED
	MethodMediaSearch                 = "media.search"
	MethodMediaVersions               = "media.versions"
	MethodMediaSimilar                = "media.similar"
	MethodMediaRecommended            = "media.recommended"
	MethodMediaTags                   = "media.tags"
	MethodMediaTagsUpdate             = "media.tags.update"
	MethodMediaMetaUpdate             = "media.meta.update"
	MethodMediaActive                 = "media.active"
	MethodMediaHistory                = "media.history"
	MethodMediaHistoryLatest          = "media.history.latest"
	MethodMediaHistoryTop             = "media.history.top"
	MethodMediaLookup                 = "media.lookup"
	MethodMediaLookupCandidates       = "media.lookup.candidates"
	MethodMediaMeta                   = "media.meta"
	MethodMediaImage                  = "media.image"
	MethodMediaArtworkRandom          = "media.artwork.random"
	MethodMediaAsset                  = "media.asset"
	MethodUploadsBegin                = "uploads.begin"
	MethodUploadsChunk                = "uploads.chunk"
	MethodUploadsStatus               = "uploads.status"
	MethodUploadsFinish               = "uploads.finish"
	MethodUploadsCancel               = "uploads.cancel"
	MethodFilesBrowse                 = "files.browse"
	MethodFilesImage                  = "files.image"
	MethodScrapers                    = "scrapers"
	MethodMediaScrape                 = "media.scrape"
	MethodMediaScrapeStatus           = "media.scrape.status"
	MethodMediaScrapeCancel           = "media.scrape.cancel"
	MethodMediaScrapeResume           = "media.scrape.resume"
	MethodMediaBrowse                 = "media.browse"
	MethodMediaBrowseIndex            = "media.browse.index"
	MethodMediaControl                = "media.control"
	MethodMediaLevelsSubscribe        = "media.levels.subscribe"
	MethodMediaActiveUpdate           = "media.active.update"
	MethodMediaActiveImage            = "media.active.image"
	MethodPlaylistsUpdate             = "playlists.update"
	MethodMediaCleanOrphans           = "media.clean.orphans"
	MethodSettings                    = "settings"
	MethodSettingsUpdate              = "settings.update"
	MethodSettingsZapScriptHold       = "settings.zapscript.hold"
	MethodSettingsReload              = "settings.reload"
	MethodSettingsLogsDownload        = "settings.logs.download"
	MethodSettingsBackup              = "settings.backup"
	MethodSettingsBackupList          = "settings.backup.list"
	MethodSettingsBackupInspect       = "settings.backup.inspect"
	MethodSettingsBackupDelete        = "settings.backup.delete"
	MethodSettingsBackupRestore       = "settings.backup.restore"
	MethodSettingsBackupStatus        = "settings.backup.status"
	MethodSettingsBackupRemoteRun     = "settings.backup.remote.run"
	MethodSettingsBackupRemoteList    = "settings.backup.remote.list"
	MethodSettingsBackupRemoteInspect = "settings.backup.remote.inspect"
	MethodSettingsBackupRemoteRestore = "settings.backup.remote.restore"
	MethodPlaytimeLimits              = "settings.playtime.limits"
	MethodPlaytimeLimitsUpdate        = "settings.playtime.limits.update"
	MethodPlaytime                    = "playtime"
	MethodPlaytimeExtend              = "playtime.extend"
	MethodPlaytimeBankSet             = "playtime.bank.set"
	MethodClients                     = "clients"
	MethodClientsCurrent              = "clients.current"
	MethodClientsDelete               = "clients.delete"
	MethodClientsPairStart            = "clients.pair.start"
	MethodClientsPairCancel           = "clients.pair.cancel"
	MethodProfiles                    = "profiles"
	MethodProfilesNew                 = "profiles.new"
	MethodProfilesUpdate              = "profiles.update"
	MethodProfilesDelete              = "profiles.delete"
	MethodProfilesActive              = "profiles.active"
	MethodProfilesSwitch              = "profiles.switch"
	MethodDecks                       = "decks"
	MethodDecksGet                    = "decks.get"
	MethodDecksNew                    = "decks.new"
	MethodDecksUpdate                 = "decks.update"
	MethodDecksDelete                 = "decks.delete"
	MethodDecksOpen                   = "decks.open"
	MethodDecksImage                  = "decks.image"
	MethodProfilesVerify              = "profiles.verify"
	MethodProfilesVerifyCancel        = "profiles.verify.cancel"
	MethodSystems                     = "systems"
	MethodLaunchers                   = "launchers"
	MethodLaunchersRefresh            = "launchers.refresh"
	MethodLaunchersCustom             = "launchers.custom"
	MethodHistory                     = "tokens.history"
	MethodMappings                    = "mappings"
	MethodMappingsNew                 = "mappings.new"
	MethodMappingsDelete              = "mappings.delete"
	MethodMappingsUpdate              = "mappings.update"
	MethodMappingsReload              = "mappings.reload"
	MethodReaders                     = "readers"
	MethodReadersWrite                = "readers.write"
	MethodReadersWriteCancel          = "readers.write.cancel"
	MethodReadersDrivers              = "readers.drivers"
	MethodReadersPorts                = "readers.ports"
	MethodTokensResolve               = "tokens.resolve"
	MethodVersion                     = "version"
	MethodHealthCheck                 = "health"
	MethodInbox                       = "inbox"
	MethodInboxDelete                 = "inbox.delete"
	MethodInboxClear                  = "inbox.clear"
	MethodSettingsAuthClaim           = "settings.auth.claim"
	MethodSettingsAuthStatus          = "settings.auth.status"
	MethodSettingsAuthUnlink          = "settings.auth.unlink"
	MethodSettingsAuthLink            = "settings.auth.link"
	MethodSettingsAuthLinkStatus      = "settings.auth.link.status"
	MethodSettingsAuthLinkCancel      = "settings.auth.link.cancel"
	MethodSettingsAuthLogin           = "settings.auth.login"
	MethodUpdateCheck                 = "update.check"
	MethodUpdateStatus                = "update.status"
	MethodUpdateApply                 = "update.apply"
	MethodInputKeyboard               = "input.keyboard"
	MethodInputGamepad                = "input.gamepad"
	MethodScreenshot                  = "screenshot"
	MethodMediaTitleParse             = "media.title.parse"
	MethodRemoteActivity              = "remote.activity"
	MethodOnlineStatus                = "online.status"
	MethodDeviceStatus                = "device.status"
	MethodDeviceEndpoints             = "device.endpoints"
	MethodDevicePowerReboot           = "device.power.reboot"
	MethodDevicePowerShutdown         = "device.power.shutdown"
	MethodDevicePowerSuspend          = "device.power.suspend"
	MethodDeviceBluetoothDevices      = "device.bluetooth.devices"
	MethodDeviceBluetoothScanStart    = "device.bluetooth.scan.start"
	MethodDeviceBluetoothScanStop     = "device.bluetooth.scan.stop"
	MethodDeviceBluetoothPair         = "device.bluetooth.pair"
	MethodDeviceBluetoothForget       = "device.bluetooth.forget"
)

// MethodHasUnboundedRuntime reports whether a method may run without a fixed
// whole-operation deadline. Full-device backup and restore work is bounded by
// caller cancellation, shutdown, and per-transfer timeouts instead; both the
// server request context and the local client wait consult this list so the
// two cannot disagree.
//
// update.apply belongs here for the same reason: it downloads an archive over
// whatever connection the device has, and the request context cancelling
// mid-install would abort the one operation that must either finish or unwind
// cleanly. Its own stall guard and probe timeouts bound the stages instead.
func MethodHasUnboundedRuntime(method string) bool {
	switch strings.ToLower(method) {
	case MethodSettingsBackup,
		MethodSettingsBackupRestore,
		MethodSettingsBackupRemoteRun,
		MethodSettingsBackupRemoteRestore,
		MethodUpdateApply:
		return true
	default:
		return false
	}
}

// ResponseWithCallback wraps a method result with a function that should be
// called after the response has been written to the client. This allows
// handlers to defer side effects (like triggering a restart) until the client
// has received the response, without relying on arbitrary sleep timers.
type ResponseWithCallback struct {
	Result     any
	AfterWrite func()
}

type Notification struct {
	Method string `json:"method"`
	// CoalesceKey separates notifications of one method that carry
	// independent state, such as one per media slot, so that merging a burst
	// for a slow client keeps the latest of each rather than only the latest
	// of the method. It is never sent.
	CoalesceKey string          `json:"-"`
	Params      json.RawMessage `json:"params"`
}

type NotificationObject struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RequestObject struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      RPCID           `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type ErrorObject struct {
	// Data is optional structured detail about the error. Per JSON-RPC 2.0
	// §5.1 it MUST be a member of the error object, not a sibling.
	Data    any    `json:"data,omitempty"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

// ResponseObject carries a method's successful result. Result has no
// omitempty because JSON-RPC 2.0 §5 requires the key on success, so a method
// with nothing to return sends "result": null. Void handlers express that with
// methods.NoContent, which marshals itself as null.
type ResponseObject struct {
	Result  any          `json:"result"`
	Error   *ErrorObject `json:"error,omitempty"`
	JSONRPC string       `json:"jsonrpc"`
	ID      RPCID        `json:"id"`
}

// ResponseErrorObject exists for sending errors, so we can omit result from
// the response, but so nil responses are still returned when using the main
// ResponseObject.
type ResponseErrorObject struct {
	Error   *ErrorObject `json:"error"`
	JSONRPC string       `json:"jsonrpc"`
	ID      RPCID        `json:"id"`
}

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
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/google/uuid"
)

// UIChoiceMedia names the local game a picker choice stands for, so a client
// can show the choice as that game.
type UIChoiceMedia struct {
	System string `json:"system"`
	Path   string `json:"path"`
	Name   string `json:"name"`
}

type UIChoice struct {
	Media *UIChoiceMedia `json:"media,omitempty"`
	ID    string         `json:"id"`
	Label string         `json:"label"`
	// Key is the translation key for Label, set only on choices Core writes
	// itself. Its placeholders come from the event's params.
	Key string `json:"key,omitempty"`
	// Current marks the choice standing for what is open now, such as the
	// playing item of a playlist. Host widgets mark it; API clients get the
	// initial selection from selectedChoiceId instead.
	Current bool `json:"-"`
}

// UIProgress is how far the work behind an event has got, such as a
// download behind a loader.
type UIProgress struct {
	// Percent is omitted when BytesTotal is unknown.
	Percent *int   `json:"percent,omitempty"`
	Stage   string `json:"stage"`
	// BytesTotal is omitted when the size is unknown.
	BytesTotal int64 `json:"bytesTotal,omitempty"`
	BytesDone  int64 `json:"bytesDone"`
}

// UIUpdatedParams is the payload of ui.updated: the active event after a
// progress update.
type UIUpdatedParams struct {
	Event UIEvent `json:"event"`
}

type UIEvent struct {
	CreatedAt        time.Time   `json:"createdAt"`
	ExpiresAt        *time.Time  `json:"expiresAt,omitempty"`
	Progress         *UIProgress `json:"progress,omitempty"`
	ID               string      `json:"id"`
	Kind             UIEventKind `json:"kind"`
	Title            string      `json:"title,omitempty"`
	Message          string      `json:"message,omitempty"`
	SelectedChoiceID string      `json:"selectedChoiceId,omitempty"`
	// TitleKey and MessageKey are translation keys for Title and Message,
	// set only on events Core raises itself. Params fills their {name}
	// placeholders and those of choice keys. Title and Message stay the
	// English text to show when a client has no translation.
	TitleKey    string            `json:"titleKey,omitempty"`
	MessageKey  string            `json:"messageKey,omitempty"`
	Params      map[string]string `json:"params,omitempty"`
	Choices     []UIChoice        `json:"choices,omitempty"`
	Dismissible bool              `json:"dismissible"`
}

type UIResolution struct {
	ID       string    `json:"id"`
	Outcome  UIOutcome `json:"outcome"`
	ChoiceID string    `json:"choiceId,omitempty"`
}

type UIStateResponse struct {
	Events   []UIEvent      `json:"events"`
	Resolved []UIResolution `json:"resolved"`
	Revision uint64         `json:"revision"`
}

type SearchResultMedia struct {
	RelPath *string `json:"relativePath,omitempty"`
	// VersionCount is set by a search grouped by title: how many versions of
	// the game matched, across the whole search rather than this page. It
	// counts the versions filed under other titles too, such as a regional
	// release with its own name.
	VersionCount *int   `json:"versionCount,omitempty"`
	System       System `json:"system"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	ZapScript    string `json:"zapScript"`
	// CoverColor is the cover thumbnail's average colour as "#rrggbb", for a
	// placeholder while the image loads. Omitted until a thumbnail was built.
	CoverColor         string             `json:"coverColor,omitempty"`
	Tags               []database.TagInfo `json:"tags"`
	DisambiguatingTags []database.TagInfo `json:"disambiguatingTags,omitempty"`
	MediaID            int64              `json:"mediaId,omitempty"`
	// TitleID identifies the media's title for a titleId search, which lists
	// its versions. Valid until the next media index.
	TitleID  int64 `json:"titleId,omitempty"`
	HasCover bool  `json:"hasCover"`
	// MultiDisc marks a result that stands for a multi-disc folder: it
	// launches one of the folder's discs and carries the user tags of all.
	MultiDisc bool `json:"multiDisc,omitempty"`
}

// Version link reasons: why a media.versions row is a version of the game
// asked about.
const (
	// VersionReasonTitle marks a row that shares the game's title.
	VersionReasonTitle = "title"
	// VersionReasonLink marks a row filed under another title that a source
	// declared to be the same game.
	VersionReasonLink = "link"
)

// MediaVersion is one version of a game: a search result with the reason it
// belongs to the game.
type MediaVersion struct {
	Reason string `json:"reason"`
	// Sources names the kinds of identity that tie the row's title to the
	// game, such as "mame-set". Set only when Reason is "link".
	Sources []string `json:"sources,omitempty"`
	SearchResultMedia
	// Current marks the media the request asked about.
	Current bool `json:"current,omitempty"`
}

type MediaVersionsResponse struct {
	Pagination *PaginationInfo `json:"pagination,omitempty"`
	Versions   []MediaVersion  `json:"versions"`
	// Total is the number of versions across every page, the same number
	// versionCount reports for the game.
	Total int `json:"total"`
}

// MediaReason is one thing a suggested item shares with the media it was
// suggested for. Code names the kind of thing, such as "series" or "genre",
// and Tags are the shared values.
type MediaReason struct {
	Code string             `json:"code"`
	Tags []database.TagInfo `json:"tags,omitempty"`
}

// SuggestedMedia is a search result with the reasons it was suggested. Seed
// and Signal are set on queue items only: the media the item is most like and
// the interest shown in it, or Signal "playLater" for media the profile
// marked to play.
type SuggestedMedia struct {
	Seed    *SearchResultMedia `json:"seed,omitempty"`
	Signal  string             `json:"signal,omitempty"`
	Reasons []MediaReason      `json:"reasons"`
	SearchResultMedia
}

type MediaSimilarResponse struct {
	Results []SuggestedMedia `json:"results"`
}

// RecommendedSection is one group of recommendations. Kind is "seed" for
// media like one the profile showed interest in, "playLater" for media it
// marked to play, "series" for more of a series it plays, and "queue" for
// the single ranked list of the queue layout.
type RecommendedSection struct {
	// Seed is the media a seed section is built around.
	Seed *SearchResultMedia `json:"seed,omitempty"`
	// Tag is the series a series section is about.
	Tag  *database.TagInfo `json:"tag,omitempty"`
	Kind string            `json:"kind"`
	// Signal is the interest shown in a seed section's seed: "played",
	// "favorite", "liked" or "deck".
	Signal string           `json:"signal,omitempty"`
	Items  []SuggestedMedia `json:"items"`
}

type MediaRecommendedResponse struct {
	Sections []RecommendedSection `json:"sections"`
}

type PaginationInfo struct {
	NextCursor *string `json:"nextCursor,omitempty"`
	// Offset and AnchorIndex are media.browse only: the absolute position of
	// the page's first row and of the requested anchor.
	Offset      *int `json:"offset,omitempty"`
	AnchorIndex *int `json:"anchorIndex,omitempty"`
	HasNextPage bool `json:"hasNextPage"`
	PageSize    int  `json:"pageSize"`
}

type SearchResults struct {
	Pagination *PaginationInfo     `json:"pagination,omitempty"`
	Results    []SearchResultMedia `json:"results"`
	Total      int                 `json:"total"`
}

type TagsResponse struct {
	// Untagged is set on a scoped request that names types: per type, how
	// many matching media carry no tag of it.
	Untagged map[string]int     `json:"untagged,omitempty"`
	Tags     []database.TagInfo `json:"tags"`
}

type BrowseEntry struct {
	SystemID  *string `json:"systemId,omitempty"`
	RelPath   *string `json:"relativePath,omitempty"`
	ZapScript *string `json:"zapScript,omitempty"`
	FileCount *int    `json:"fileCount,omitempty"`
	Group     *string `json:"group,omitempty"`
	// VersionCount is how many versions of a media entry's game the library
	// holds, the entry included. Omitted for directories and when unknown.
	VersionCount *int   `json:"versionCount,omitempty"`
	Path         string `json:"path"`
	Type         string `json:"type"`
	Name         string `json:"name"`
	// CoverColor is the cover thumbnail's average colour as "#rrggbb".
	// Omitted until a thumbnail was built.
	CoverColor         string             `json:"coverColor,omitempty"`
	SystemIDs          []string           `json:"systemIds,omitempty"`
	Tags               []database.TagInfo `json:"tags,omitempty"`
	DisambiguatingTags []database.TagInfo `json:"disambiguatingTags,omitempty"`
	MediaID            int64              `json:"mediaId,omitempty"`
	HasCover           bool               `json:"hasCover"`
	// MultiDisc marks a directory entry that stands for several disc images
	// of one game. Its launch fields point at the disc last played from it, or
	// the first disc; the others are listed by browsing the entry's path.
	// On a media entry of a recursive browse it marks the file as one disc of
	// a multi-disc folder, its direct parent.
	MultiDisc bool `json:"multiDisc,omitempty"`
}

type BrowseResults struct {
	Pagination *PaginationInfo `json:"pagination,omitempty"`
	// RelPath is the browsed directory's own launcher-relative path. Set
	// only for a single-system browse of a folder under that system's
	// launcher folders.
	RelPath    *string       `json:"relativePath,omitempty"`
	Path       string        `json:"path"`
	Entries    []BrowseEntry `json:"entries"`
	TotalFiles int           `json:"totalFiles"`
	TotalDirs  int           `json:"totalDirs"`
}

// Entry types a media.browse.index response can describe.
const (
	BrowseIndexEntryTypeMedia     = "media"
	BrowseIndexEntryTypeDirectory = "directory"
)

// BrowseIndexGroup is one first-character section of a browse list. Key is the
// stable bucket identifier and Label is what to display (equal for the Latin
// scheme; separated so a future locale scheme can show a glyph differing from
// the key). Cursor is an opaque media.browse cursor positioned just before the
// bucket's first row: passing it to media.browse with the same scope returns a
// continuous page that begins at the bucket. Clients must treat Key and Cursor
// as opaque. Offset is the 0-based position of the bucket's first item among
// the scope's media files (excluding any leading directories), for clients that
// jump to a position in the full list rather than reload from the cursor.
//
// When BrowseIndexResults.EntryType is "directory" the groups describe the
// scope's directory entries instead: Count is a number of directories and
// Offset is the position among the directory entries media.browse lists, so
// no leading-directory count is added to it.
type BrowseIndexGroup struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Cursor string `json:"cursor"`
	Count  int    `json:"count"`
	Offset int    `json:"offset"`
}

// BrowseIndexResults is the response for media.browse.index. Scheme reports the
// collation used to derive buckets ("latin"), or "none" when no letter rail
// applies to the scope (non-alphabetical sort, or a root listing); Groups is
// then empty. Groups is authoritative and already ordered for the active sort;
// clients render it as-is without assuming any alphabet.
//
// EntryType says what the groups count: "media" for the scope's media files,
// or "directory" when the scope has no media files of its own and the groups
// were computed over its directory entries. A Core that predates the field
// omits it, which a client reads as "media".
type BrowseIndexResults struct {
	Scheme     string             `json:"scheme"`
	EntryType  string             `json:"entryType"`
	Groups     []BrowseIndexGroup `json:"groups"`
	TotalFiles int                `json:"totalFiles"`
}

type SettingsResponse struct {
	// AdminSettings is set for a local or admin client only.
	*AdminSettings
	BackupRemoteEnabled     *bool              `json:"backupRemoteEnabled,omitempty"`
	BackupRemoteAutoBackup  *bool              `json:"backupRemoteAutoBackup,omitempty"`
	PlaytimeSyncEnabled     *bool              `json:"playtimeSyncEnabled,omitempty"`
	LibrarySyncEnabled      *bool              `json:"librarySyncEnabled,omitempty"`
	RemoteControlEnabled    *bool              `json:"remoteControlEnabled,omitempty"`
	BackupRemoteSchedule    *string            `json:"backupRemoteSchedule,omitempty"`
	OnlineBaseURL           *string            `json:"onlineBaseUrl,omitempty"`
	MediaImageDir           *string            `json:"mediaImageDir,omitempty"`
	UpdateChannel           string             `json:"updateChannel"`
	AudioMidiSoundFont      string             `json:"audioMidiSoundFont"`
	ReadersScanMode         string             `json:"readersScanMode"`
	ReadersScanIgnoreSystem []string           `json:"readersScanIgnoreSystems"`
	ReadersConnect          []ReaderConnection `json:"readersConnect"`
	SystemDefaults          []SystemDefault    `json:"systemDefaults"`
	LauncherPreference      []string           `json:"launcherPreference"`
	// RestartRequired names the fields whose value waits for Core to
	// restart. Empty after a restart.
	RestartRequired []string `json:"restartRequired"`
	// ScraperMedia is the effective [scraper] media list.
	ScraperMedia []string `json:"scraperMedia"`
	// ScraperMediaKinds lists every value scraperMedia accepts.
	ScraperMediaKinds    []string `json:"scraperMediaKinds"`
	AudioVolume          int      `json:"audioVolume"`
	AudioMusicVolume     int      `json:"audioMusicVolume"`
	MediaThumbCacheMaxMB int      `json:"mediaThumbCacheMaxMb"`
	// ScraperMaxImageSize is the effective [scraper] max_image_size.
	ScraperMaxImageSize       int     `json:"scraperMaxImageSize"`
	LaunchGuardTimeout        float32 `json:"launchGuardTimeout"`
	LaunchGuardDelay          float32 `json:"launchGuardDelay"`
	ReadersScanExitDelay      float32 `json:"readersScanExitDelay"`
	RunZapScript              bool    `json:"runZapScript"`
	DebugLogging              bool    `json:"debugLogging"`
	AudioScanFeedback         bool    `json:"audioScanFeedback"`
	AudioMusicAutoplay        bool    `json:"audioMusicAutoplay"`
	AudioNormalize            bool    `json:"audioNormalize"`
	AudioMusicPauseOnLaunch   bool    `json:"audioMusicPauseOnLaunch"`
	ReadersAutoDetect         bool    `json:"readersAutoDetect"`
	ErrorReporting            bool    `json:"errorReporting"`
	Encryption                bool    `json:"encryption"`
	BLEEnabled                bool    `json:"bleEnabled"`
	LaunchGuardEnabled        bool    `json:"launchGuardEnabled"`
	LaunchGuardRequireConfirm bool    `json:"launchGuardRequireConfirm"`
	ProfilesRequireForLaunch  bool    `json:"profilesRequireForLaunch"`
	ProfilesSwapData          bool    `json:"profilesSwapData"`
	UpdateCheck               bool    `json:"updateCheck"`
	UpdateInstall             bool    `json:"updateInstall"`
}

type PlaytimeLimitsResponse struct {
	Daily        *string  `json:"daily,omitempty"`
	Session      *string  `json:"session,omitempty"`
	SessionReset *string  `json:"sessionReset,omitempty"`
	Retention    *int     `json:"retention,omitempty"`
	BankDeposit  *string  `json:"bankDeposit,omitempty"`
	BankMax      *string  `json:"bankMax,omitempty"`
	Launches     *int     `json:"launches,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	Enabled      bool     `json:"enabled"`
	Bank         bool     `json:"bank"`
}

// PlaytimeBankResponse reports a time bank's balance.
type PlaytimeBankResponse struct {
	ProfileID string `json:"profileId,omitempty"`
	Balance   string `json:"balance"`
}

type PlaytimeStatusResponse struct {
	SessionStarted        *string `json:"sessionStarted,omitempty"`
	SessionDuration       *string `json:"sessionDuration,omitempty"`
	SessionCumulativeTime *string `json:"sessionCumulativeTime,omitempty"`
	SessionRemaining      *string `json:"sessionRemaining,omitempty"`
	CooldownRemaining     *string `json:"cooldownRemaining,omitempty"`
	DailyUsageToday       *string `json:"dailyUsageToday,omitempty"`
	DailyRemaining        *string `json:"dailyRemaining,omitempty"`
	// SessionExtension is the time granted on top of the configured session
	// limit for the current session. Omitted when nothing was granted.
	SessionExtension *string `json:"sessionExtension,omitempty"`
	// SessionExtendedUntil is when a day waiver lapses, RFC3339. While it
	// is set the session limit, the launch limit and the time bank are not
	// enforced and sessionRemaining is omitted; the daily limit still
	// applies.
	SessionExtendedUntil *string `json:"sessionExtendedUntil,omitempty"`
	// DailyExtension is the time granted on top of the daily limit for the
	// rest of today, already included in dailyRemaining. Omitted when
	// nothing was granted.
	DailyExtension *string `json:"dailyExtension,omitempty"`
	// BankBalance is what is left in the time bank. Omitted when the time
	// bank is off.
	BankBalance *string `json:"bankBalance,omitempty"`
	// BankMax is the most the time bank can hold. Omitted when it has no
	// cap or is off.
	BankMax *string `json:"bankMax,omitempty"`
	// LaunchLimit is how many games can be started today, launches granted
	// for today included. Omitted when there is no launch limit or a day
	// waiver lifts it.
	LaunchLimit *int `json:"launchLimit,omitempty"`
	// LaunchesToday is how many games were started today. Omitted when no
	// launch limit is set or the clock is unreliable.
	LaunchesToday *int `json:"launchesToday,omitempty"`
	// LaunchesRemaining is how many more games can be started today.
	// Omitted with launchLimit.
	LaunchesRemaining *int `json:"launchesRemaining,omitempty"`
	// LaunchExtension is the launches granted for today. Omitted when none
	// were granted.
	LaunchExtension *int   `json:"launchExtension,omitempty"`
	State           string `json:"state"`
	SessionActive   bool   `json:"sessionActive"`
	LimitsEnabled   bool   `json:"limitsEnabled"`
}

// System describes a system. Name, Category, Categories and Manufacturer are
// English display text; ID, CategoryID, CategoryIDs and ManufacturerID are
// the stable keys a client translates from.
type System struct {
	ReleaseDate    *string  `json:"releaseDate,omitempty"`
	Manufacturer   *string  `json:"manufacturer,omitempty"`
	ManufacturerID *string  `json:"manufacturerId,omitempty"`
	MediaCount     *int     `json:"mediaCount,omitempty"`
	CoverCount     *int     `json:"coverCount,omitempty"`
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name,omitempty"`
	Category       string   `json:"category,omitempty"`
	CategoryID     string   `json:"categoryId,omitempty"`
	ZapScript      string   `json:"zapScript,omitempty"`
	Categories     []string `json:"categories,omitempty"`
	// CategoryIDs parallels Categories: the built-in category key at the same
	// index, or "" for a user-configured category, which has no key.
	CategoryIDs []string `json:"categoryIds,omitempty"`
}

type SystemsResponse struct {
	Systems []System `json:"systems"`
}

// HistoryResponseEntry is one recorded token run. Source, ReaderID and the
// failure fields are absent on entries recorded before Core stored them.
type HistoryResponseEntry struct {
	Time            time.Time `json:"time"`
	Type            string    `json:"type"`
	UID             string    `json:"uid"`
	Text            string    `json:"text"`
	Data            string    `json:"data"`
	Source          string    `json:"source,omitempty"`
	ReaderID        string    `json:"readerId,omitempty"`
	FailureCategory string    `json:"failureCategory,omitempty"`
	FailureMessage  string    `json:"failureMessage,omitempty"`
	Success         bool      `json:"success"`
}

type HistoryResponse struct {
	Entries []HistoryResponseEntry `json:"entries"`
}

type AllMappingsResponse struct {
	Mappings []MappingResponse `json:"mappings"`
}

type MappingResponse struct {
	ID       string `json:"id"`
	Added    string `json:"added"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Match    string `json:"match"`
	Pattern  string `json:"pattern"`
	Override string `json:"override"`
	// Source identifies where the mapping came from: "database" or "file".
	Source string `json:"source"`
	// ReadOnly is true for mappings that can't be edited via the API (file mappings).
	ReadOnly bool `json:"readOnly"`
	Enabled  bool `json:"enabled"`
}

type TokenResponse struct {
	// Traits describe a recognised toy-to-life figure, as the reader read
	// them off it. Absent for every other token.
	Traits   map[string]any `json:"traits,omitempty"`
	ScanTime time.Time      `json:"scanTime"`
	Type     string         `json:"type"`
	UID      string         `json:"uid"`
	Text     string         `json:"text"`
	Data     string         `json:"data"`
	ReaderID string         `json:"readerId,omitempty"`
}

// ReaderTokenParams is the payload of the readers.tokens notification, sent
// when a card is placed on or lifted off a reader that reports removal, in
// any scan mode, and when such a reader disconnects with a card on it. Token
// is the card now on the reader, or absent when the reader is empty. Unlike
// tokens.added and tokens.removed, it says nothing about the active card.
type ReaderTokenParams struct {
	Token    *TokenResponse `json:"token,omitempty"`
	ReaderID string         `json:"readerId"`
}

type PlaytimeLimitReachedParams struct {
	Reason string `json:"reason"`
}

// RunFailedParams is the payload of the run.failed notification, sent once
// for every ZapScript run that ends in failure whatever started it. Script is
// the token's own text with credentials redacted, exactly as token history
// stores it, so it can hold a media path the way history does; Message is the
// same safe text the run method returns and never carries a path or token
// contents. PlaylistID and PlaylistIndex are set when the run was a playlist
// item.
type RunFailedParams struct {
	PlaylistIndex *int   `json:"playlistIndex,omitempty"`
	Source        string `json:"source"`
	ReaderID      string `json:"readerId,omitempty"`
	Script        string `json:"script,omitempty"`
	Command       string `json:"command,omitempty"`
	Category      string `json:"category"`
	Message       string `json:"message"`
	PlaylistID    string `json:"playlistId,omitempty"`
}

// ArcadeCardParams is the payload of the cards.arcade notification.
type ArcadeCardParams struct {
	// State is pending, saved or failed.
	State string `json:"state"`
	// Game names the games the card belongs to, such as "Initial D".
	Game string `json:"game,omitempty"`
	// ReaderID is the reader the Zaparoo card was scanned from.
	ReaderID string `json:"readerId,omitempty"`
	// Message says why a failed card failed.
	Message string `json:"message,omitempty"`
}

type PlaytimeLimitWarningParams struct {
	Interval  string `json:"interval"`
	Remaining string `json:"remaining"`
}

// PlaytimeExtendedParams is the payload of the playtime.extended
// notification. Profiles are identified by ID only: the switch ID that
// authorized a card grant is a bearer credential and is never published.
type PlaytimeExtendedParams struct {
	Mode string `json:"mode"`
	// Duration is what this grant added. Omitted for a day waiver.
	Duration string `json:"duration,omitempty"`
	// Expires is when a day waiver lapses, RFC3339. Omitted otherwise.
	Expires string `json:"expires,omitempty"`
	// SessionExtension is the session's accumulated duration grant.
	SessionExtension string `json:"sessionExtension,omitempty"`
	// DailyExtension is the time granted on top of today's daily limit.
	DailyExtension string `json:"dailyExtension,omitempty"`
	// BankBalance is the time bank's balance after the grant, when its
	// time went into the bank.
	BankBalance string `json:"bankBalance,omitempty"`
	// ProfileID is the recipient. Empty is the shared profile.
	ProfileID string `json:"profileId,omitempty"`
	// GrantedBy is the profile that authorized the grant.
	GrantedBy string `json:"grantedBy,omitempty"`
	// Launches is the launches this grant added for today.
	Launches int `json:"launches,omitempty"`
}

// ExtendPlaytimeResponse reports what a playtime.extend request granted.
type ExtendPlaytimeResponse struct {
	Mode             string `json:"mode"`
	Duration         string `json:"duration,omitempty"`
	Expires          string `json:"expires,omitempty"`
	SessionExtension string `json:"sessionExtension,omitempty"`
	DailyExtension   string `json:"dailyExtension,omitempty"`
	BankBalance      string `json:"bankBalance,omitempty"`
	ProfileID        string `json:"profileId,omitempty"`
	Launches         int    `json:"launches,omitempty"`
	// Replayed is true when a repeated requestId matched an earlier grant
	// and no additional time was added.
	Replayed bool `json:"replayed"`
}

type IndexingStatusResponse struct {
	TotalSteps         *int    `json:"totalSteps,omitempty"`
	CurrentStep        *int    `json:"currentStep,omitempty"`
	CurrentStepDisplay *string `json:"currentStepDisplay,omitempty"`
	TotalFiles         *int    `json:"totalFiles,omitempty"`
	TotalMedia         *int    `json:"totalMedia,omitempty"`
	// MissingMedia is the count of indexed media flagged missing on disk —
	// what media.clean.orphans would remove.
	MissingMedia *int `json:"missingMedia,omitempty"`
	// SystemsCompleted/SystemsTotal report per-system indexing coverage so
	// clients can serve partial results while a scan is still running.
	SystemsCompleted *int `json:"systemsCompleted,omitempty"`
	SystemsTotal     *int `json:"systemsTotal,omitempty"`
	// Scan reports a system's folder scan while it runs. A scan can take many
	// minutes on a large library, and without it nothing visibly moves.
	// Absent outside a scan.
	Scan *IndexingScanResponse `json:"scan,omitempty"`
	// Error is why indexing failed, on the final notification of a failed
	// run only.
	Error      string `json:"error,omitempty"`
	Exists     bool   `json:"exists"`
	Indexing   bool   `json:"indexing"`
	Optimizing bool   `json:"optimizing"`
	Paused     bool   `json:"paused"`
	// Throttled reports that indexing is running at reduced speed while
	// media plays.
	Throttled bool `json:"throttled,omitempty"`
	// Queued reports that another index is waiting to run.
	Queued bool `json:"queued,omitempty"`
}

// MediaQueuedResponse answers a media request made with queue: whether it
// waits for the running media job, or started.
type MediaQueuedResponse struct {
	Queued bool `json:"queued"`
}

// IndexingScanResponse is a running folder scan: the files and folders read so
// far and the folder being read.
type IndexingScanResponse struct {
	Path    string `json:"path"`
	Entries int    `json:"entries"`
}

type ReaderResponse struct {
	Driver    string `json:"driver"`
	Path      string `json:"path"`
	Connected bool   `json:"connected"`
}

type MediaHistoryResponseEntry struct {
	RelPath *string `json:"relativePath,omitempty"`
	EndedAt *string `json:"endedAt,omitempty"`
	// ZapScript is the title command that launches this media. Omitted when
	// the media is no longer indexed or enrichment failed.
	ZapScript  string `json:"zapScript,omitempty"`
	SystemID   string `json:"systemId"`
	SystemName string `json:"systemName"`
	MediaName  string `json:"mediaName"`
	MediaPath  string `json:"mediaPath"`
	LauncherID string `json:"launcherId"`
	StartedAt  string `json:"startedAt"`
	// SessionSource and SessionConfidence distinguish an externally-timed
	// session's evidence from an estimate; a session Core timed itself is
	// "active_media", and a row predating this distinction is "unspecified".
	SessionSource     string `json:"sessionSource"`
	SessionConfidence string `json:"sessionConfidence"`
	// CoverColor is the cover thumbnail's average colour as "#rrggbb".
	// Omitted until a thumbnail was built.
	CoverColor string `json:"coverColor,omitempty"`
	// Tags is nil when the media is unresolved or tag enrichment failed
	// (key omitted) and an empty slice when the media is indexed but
	// untagged (serialised as []). omitzero keeps that distinction;
	// omitempty would drop the empty array.
	Tags     []database.TagInfo `json:"tags,omitzero"`
	PlayTime int                `json:"playTime"`
	MediaID  int64              `json:"mediaId,omitempty"`
	HasCover bool               `json:"hasCover"`
	// MultiDisc marks the played file as one disc of a multi-disc folder,
	// its direct parent. Tags then carry the user flags of the whole set.
	MultiDisc bool `json:"multiDisc,omitempty"`
}

type MediaHistoryResponse struct {
	Pagination *PaginationInfo             `json:"pagination,omitempty"`
	Entries    []MediaHistoryResponseEntry `json:"entries"`
}

type MediaHistoryLatestEntry struct {
	RelPath    *string `json:"relativePath,omitempty"`
	SystemID   string  `json:"systemId"`
	SystemName string  `json:"systemName"`
	MediaName  string  `json:"mediaName"`
	MediaPath  string  `json:"mediaPath"`
	LauncherID string  `json:"launcherId"`
	StartedAt  string  `json:"startedAt"`
}

type MediaHistoryLatestResponse struct {
	Entry *MediaHistoryLatestEntry `json:"entry"`
}

type MediaHistoryTopEntry struct {
	RelPath *string `json:"relativePath,omitempty"`
	// ZapScript follows the same rule as MediaHistoryResponseEntry.ZapScript.
	ZapScript    string `json:"zapScript,omitempty"`
	SystemID     string `json:"systemId"`
	SystemName   string `json:"systemName"`
	MediaName    string `json:"mediaName"`
	MediaPath    string `json:"mediaPath"`
	LastPlayedAt string `json:"lastPlayedAt"`
	// Tags follows the same nil-omitted / empty-array rule as
	// MediaHistoryResponseEntry.Tags.
	Tags          []database.TagInfo `json:"tags,omitzero"`
	TotalPlayTime int                `json:"totalPlayTime"`
	SessionCount  int                `json:"sessionCount"`
	MediaID       int64              `json:"mediaId,omitempty"`
	// MultiDisc follows the same rule as MediaHistoryResponseEntry.MultiDisc.
	MultiDisc bool `json:"multiDisc,omitempty"`
}

type MediaHistoryTopResponse struct {
	Entries []MediaHistoryTopEntry `json:"entries"`
}

// MediaArtworkRandomItem is one media entry with indexed artwork. MediaID is
// valid until the next media index or rebuild; System.ID and Path survive both.
type MediaArtworkRandomItem struct {
	System System `json:"system"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	// ImageTypes are the requested image types this entry has, in request order.
	ImageTypes []string `json:"imageTypes"`
	MediaID    int64    `json:"mediaId"`
}

type MediaArtworkRandomResponse struct {
	Items []MediaArtworkRandomItem `json:"items"`
}

// MediaMetaPropertyItem represents a single property value in a media.meta response.
// Binary payloads are intentionally not included; use media.image to fetch image bytes.
type MediaMetaPropertyItem struct {
	Extension   *string `json:"extension,omitempty"`
	Text        string  `json:"text"`
	ContentType string  `json:"contentType"`
	BlobSize    int64   `json:"blobSize,omitempty"`
}

// MediaMetaSystemResponse is the System sub-object within a media.meta response.
// Contains only DB-stored fields (id, name) with no static asset enrichment.
type MediaMetaSystemResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MediaMetaTitleResponse is the MediaTitle sub-object within a media.meta response,
// with its own level-separated tags and properties.
type MediaMetaTitleResponse struct {
	SecondarySlug       *string                          `json:"secondarySlug,omitempty"`
	Properties          map[string]MediaMetaPropertyItem `json:"properties"`
	System              MediaMetaSystemResponse          `json:"system"`
	Slug                string                           `json:"slug"`
	Name                string                           `json:"name"`
	Tags                []database.TagInfo               `json:"tags"`
	AvailableImageTypes []string                         `json:"availableImageTypes,omitempty"`
	// UserEdited lists the title's fields that hold a value the user set by
	// hand: "name", "description" and "tags.<type>".
	UserEdited    []string `json:"userEdited,omitempty"`
	SlugLength    int      `json:"slugLength"`
	SlugWordCount int      `json:"slugWordCount"`
}

// MediaMetaLauncher is the launcher Core would start a media row with.
type MediaMetaLauncher struct {
	// Runs names the core or emulator it would run for this media. Nil when
	// Core does not know.
	Runs *LauncherRuns `json:"runs,omitempty"`
	ID   string        `json:"id"`
	// Name is what to show the launcher by. Never empty.
	Name string `json:"name"`
}

// MediaMetaMediaResponse is the top-level Media object in a media.meta response.
type MediaMetaMediaResponse struct {
	Properties       map[string]MediaMetaPropertyItem `json:"properties"`
	LauncherOverride *string                          `json:"launcherOverride,omitempty"`
	// Launcher is the launcher a launch of this media would use now. Only
	// set on a single request with includeLauncher, and omitted when no
	// launcher takes the media.
	Launcher *MediaMetaLauncher `json:"launcher,omitempty"`
	// DefaultLauncher is the launcher it would use without launcherOverride,
	// which is the same one when there is none. Set and omitted as Launcher.
	DefaultLauncher *MediaMetaLauncher `json:"defaultLauncher,omitempty"`
	// RelPath is the launcher-relative convenience path, when one can be
	// derived.
	RelPath *string `json:"relativePath,omitempty"`
	Path    string  `json:"path"`
	// ZapScript is the title command that launches this media. Omitted for
	// a missing media row.
	ZapScript           string             `json:"zapScript,omitempty"`
	ParentDir           string             `json:"parentDir"`
	Tags                []database.TagInfo `json:"tags"`
	AvailableImageTypes []string           `json:"availableImageTypes,omitempty"`
	// UserEdited lists the file's images the user set by hand, as
	// "images.<kind>".
	UserEdited []string               `json:"userEdited,omitempty"`
	Title      MediaMetaTitleResponse `json:"title"`
	IsMissing  bool                   `json:"isMissing"`
	// MultiDisc marks the file as one disc of a multi-disc folder, its
	// ParentDir. Tags then carry the user flags of the whole set.
	MultiDisc bool `json:"multiDisc,omitempty"`
}

// MediaMetaResponse is the response envelope for the media.meta method.
type MediaMetaResponse struct {
	Media MediaMetaMediaResponse `json:"media"`
}

// MediaMetaBatchItemResponse is one item of a batch media.meta response. A
// failed item has Error, the English message, and ErrorCategory, its stable
// key (one of the ErrorCategory constants).
type MediaMetaBatchItemResponse struct {
	Media         *MediaMetaMediaResponse `json:"media,omitempty"`
	Error         *string                 `json:"error,omitempty"`
	ErrorCategory *string                 `json:"errorCategory,omitempty"`
}

type MediaMetaBatchResponse struct {
	Items []MediaMetaBatchItemResponse `json:"items"`
}

// FilesRoot is one folder of the Core host a client may browse.
type FilesRoot struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FilesEntry is one folder or file in a files.browse listing.
type FilesEntry struct {
	// Modified is the entry's modification time, RFC 3339.
	Modified string `json:"modified"`
	Name     string `json:"name"`
	// Path is the entry's path under its root, with forward slashes.
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"isDir"`
}

// FilesBrowseResponse is the roots, or one page of a folder under a root.
type FilesBrowseResponse struct {
	Root string `json:"root,omitempty"`
	Path string `json:"path"`
	// Roots is set only when the request named no root.
	Roots   []FilesRoot  `json:"roots,omitempty"`
	Entries []FilesEntry `json:"entries"`
	// Total counts the folder's entries across every page.
	Total int `json:"total"`
	// Truncated is true for a folder too large to read whole.
	Truncated bool `json:"truncated"`
}

// UploadResponse describes an upload session.
type UploadResponse struct {
	UploadID string `json:"uploadId"`
	Purpose  string `json:"purpose"`
	Size     int64  `json:"size"`
	// Received is how many bytes the session holds: the offset of the next
	// chunk.
	Received  int64 `json:"received"`
	ChunkSize int   `json:"chunkSize"`
	Finished  bool  `json:"finished"`
}

// MediaAssetResponse is one bounded chunk from an indexed media asset.
type MediaAssetResponse struct {
	NextOffset  *int64 `json:"nextOffset,omitempty"`
	AssetType   string `json:"assetType"`
	TypeTag     string `json:"typeTag"`
	ContentType string `json:"contentType"`
	Extension   string `json:"extension"`
	ETag        string `json:"etag"`
	Data        string `json:"data"`
	Size        int64  `json:"size"`
	Offset      int64  `json:"offset"`
	Length      int64  `json:"length"`
	Complete    bool   `json:"complete"`
}

// MediaImageResponse is the response for the media.image method.
// Inline delivery contains Data; local-path delivery contains LocalPath.
type MediaImageResponse struct {
	Extension   *string `json:"extension,omitempty"`
	ContentType string  `json:"contentType"`
	Data        string  `json:"data,omitempty"`      // base64-encoded blob
	Delivery    string  `json:"delivery"`            // "inline" or "localPath"
	LocalPath   string  `json:"localPath,omitempty"` // transient Core-owned thumbnail path
	TypeTag     string  `json:"typeTag"`             // e.g. "property:image-boxart"
}

type ScrapeSystemProgressResponse struct {
	SystemID   string `json:"systemId"`
	SystemName string `json:"systemName,omitempty"`
	Processed  int    `json:"processed"`
	Total      int    `json:"total"`
	Matched    int    `json:"matched"`
	Skipped    int    `json:"skipped"`
}

// ScrapingStatusResponse is broadcast as a "media.scraping" notification for
// each ScrapeUpdate received from the scraper and on completion/cancellation.
type ScrapingStatusResponse struct {
	CurrentStep        *int                          `json:"currentStep,omitempty"`
	CurrentStepDisplay *string                       `json:"currentStepDisplay,omitempty"`
	TotalSteps         *int                          `json:"totalSteps,omitempty"`
	CurrentSystem      *ScrapeSystemProgressResponse `json:"currentSystem,omitempty"`
	ScraperID          string                        `json:"scraperId,omitempty"`
	SystemID           string                        `json:"systemId,omitempty"`
	State              string                        `json:"state,omitempty"`
	Error              string                        `json:"error,omitempty"`
	// ErrorCategory is "unavailable" when Error is that the source itself
	// could not be reached or had nothing to give.
	ErrorCategory string `json:"errorCategory,omitempty"`
	Processed     int    `json:"processed"`
	Total         int    `json:"total"`
	Matched       int    `json:"matched"`
	Skipped       int    `json:"skipped"`
	TotalScraped  int    `json:"totalScraped"`
	Scraping      bool   `json:"scraping"`
	Done          bool   `json:"done"`
	Paused        bool   `json:"paused"`
	// Throttled reports that scraping is running at reduced speed while
	// media plays.
	Throttled bool `json:"throttled,omitempty"`
	Force     bool `json:"force"`
	// SkipImages reports a run importing metadata without art.
	SkipImages bool `json:"skipImages,omitempty"`
	// Queued reports a scrape that waits for its turn: it has not started, or
	// it stepped aside for an index and carries on afterwards.
	Queued bool `json:"queued,omitempty"`
}

type MediaLookupMatch struct {
	RelPath            *string            `json:"relativePath,omitempty"`
	System             System             `json:"system"`
	Name               string             `json:"name"`
	Path               string             `json:"path"`
	ZapScript          string             `json:"zapScript"`
	Tags               []database.TagInfo `json:"tags"`
	DisambiguatingTags []database.TagInfo `json:"disambiguatingTags,omitempty"`
	MediaID            int64              `json:"mediaId,omitempty"`
	Confidence         float64            `json:"confidence"`
}

type MediaLookupCandidatesResponse struct {
	Candidates []database.TitleCandidate `json:"candidates"`
}

type MediaLookupResponse struct {
	Match *MediaLookupMatch `json:"match"`
}

type MediaCleanOrphansResponse struct {
	Deleted int64 `json:"deleted"`
}

// ScraperInfo is one entry in the ScrapersResponse list.
type ScraperInfo struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	SupportedSystems []string `json:"supportedSystems"`
	// SupportsSkipImages reports that media.scrape accepts skipImages for
	// this scraper.
	SupportsSkipImages bool `json:"supportsSkipImages"`
}

// ScrapersResponse is the result returned by the "scrapers" RPC method.
type ScrapersResponse struct {
	Scrapers []ScraperInfo `json:"scrapers"`
}

// MediaLevelsNotification is one level reading of what native audio plays
// in a slot, for a visualizer. Peak and every band are in 0..1; the bands
// are log-spaced from 40 Hz to 16 kHz.
type MediaLevelsNotification struct {
	Slot  string    `json:"slot"`
	Bands []float64 `json:"bands"`
	Peak  float64   `json:"peak"`
}

type MediaPlaybackState string

const (
	MediaPlaybackStatePlaying MediaPlaybackState = "playing"
	MediaPlaybackStatePaused  MediaPlaybackState = "paused"
	MediaPlaybackStateStopped MediaPlaybackState = "stopped"
)

type ActiveMedia struct {
	Started    time.Time `json:"started"`
	RelPath    *string   `json:"relativePath,omitempty"`
	PositionMs *int64    `json:"positionMs,omitempty"`
	DurationMs *int64    `json:"durationMs,omitempty"`
	// Track is what the tags of an audio track played in-process say about
	// it, omitted when it has none or they have not been read yet.
	Track         *TrackInfo         `json:"track,omitempty"`
	PlaybackState MediaPlaybackState `json:"playbackState,omitempty"`
	LauncherID    string             `json:"launcherId"`
	SystemID      string             `json:"systemId"`
	SystemName    string             `json:"systemName"`
	Path          string             `json:"mediaPath"`
	Name          string             `json:"mediaName"`
	// Description is the media's description from the token that launched
	// it, such as an external drive's zaparoo.json.
	Description string `json:"mediaDescription,omitempty"`
	// ImagePath is the cover the launching token declared for this media,
	// served by media.active.image. It is a local path and never sent.
	ImagePath string `json:"-"`
	// ImageRoot is the root of the drive ImagePath is on. The cover is opened
	// through it, so a folder swapped for a link cannot lead off the drive.
	ImageRoot string `json:"-"`
	// LaunchedName is the name the media launched with when the launching
	// token's metadata replaced Name. A title command must use it: the
	// token's label names no indexed title. It is never sent.
	LaunchedName     string   `json:"-"`
	Slot             string   `json:"slot,omitempty"`
	LauncherControls []string `json:"launcherControls,omitempty"`
	MediaID          int64    `json:"mediaId,omitempty"`
}

// TitleName is the name a title command for this media resolves: the name
// it launched with, not a label the launching token gave it.
func (a *ActiveMedia) TitleName() string {
	if a.LaunchedName != "" {
		return a.LaunchedName
	}
	return a.Name
}

// TrackInfo is the tag metadata of an audio track. Fields the track does not
// have are omitted.
type TrackInfo struct {
	Title       string `json:"title,omitempty"`
	Artist      string `json:"artist,omitempty"`
	Album       string `json:"album,omitempty"`
	AlbumArtist string `json:"albumArtist,omitempty"`
	Genre       string `json:"genre,omitempty"`
	Year        int    `json:"year,omitempty"`
	TrackNumber int    `json:"trackNumber,omitempty"`
	TrackTotal  int    `json:"trackTotal,omitempty"`
	DiscNumber  int    `json:"discNumber,omitempty"`
	DiscTotal   int    `json:"discTotal,omitempty"`
	// HasArt reports cover art that media.active.image can return.
	HasArt bool `json:"hasArt,omitempty"`
}

// NewActiveMedia creates a new ActiveMedia with the current timestamp.
func NewActiveMedia(systemID, systemName, path, name, launcherID string) *ActiveMedia {
	return &ActiveMedia{
		Started:    time.Now(),
		LauncherID: launcherID,
		SystemID:   systemID,
		SystemName: systemName,
		Path:       path,
		Name:       name,
		Slot:       "primary",
	}
}

// ActiveMediaResponse is the API response type for active media, including ZapScript.
type ActiveMediaResponse struct {
	ZapScript string `json:"zapScript"`
	ActiveMedia
}

func (a *ActiveMedia) Equal(with *ActiveMedia) bool {
	if with == nil {
		return false
	}
	if a.Slot != with.Slot {
		return false
	}
	if a.SystemID != with.SystemID {
		return false
	}
	if a.SystemName != with.SystemName {
		return false
	}

	// Get the MediaType from each system
	mediaTypeA := slugs.MediaTypeGame // Default
	if a.SystemID != "" {
		if system, err := systemdefs.GetSystem(a.SystemID); err == nil {
			mediaTypeA = system.GetMediaType()
		}
	}

	mediaTypeB := slugs.MediaTypeGame // Default
	if with.SystemID != "" {
		if system, err := systemdefs.GetSystem(with.SystemID); err == nil {
			mediaTypeB = system.GetMediaType()
		}
	}

	// Compare names by slugifying them to handle minor formatting differences
	// (e.g., "Game Name" vs "game-name", "S01E02" vs "1x02" are considered equal)
	// The launched title is compared, not a label the launching token gave
	// it: two games from one drive share the drive's label.
	slugA := slugs.Slugify(mediaTypeA, a.TitleName())
	slugB := slugs.Slugify(mediaTypeB, with.TitleName())

	// If names match (after slugification), consider them equal regardless of path
	// This handles cases where launcher uses virtual paths (kodi-episode://123)
	// but tracker detects real paths (smb://server/file.mkv)
	if slugA == slugB {
		return true
	}

	// If names don't match, require exact path match for equality
	// (different content that happens to have same system)
	if a.Path == with.Path {
		return true
	}

	return false
}

type VersionResponse struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

type HealthCheckResponse struct {
	// Status is kept for callers matching the historical `"status":"ok"`.
	Status string `json:"status"`
	// State is the coarse lifecycle state: starting, ready or failed. New
	// callers should read this rather than Status.
	State string `json:"state"`
}

// PlaylistItemInfo is one entry in a PlaylistState.
type PlaylistItemInfo struct {
	Name      string `json:"name"`
	ZapScript string `json:"zapScript"`
}

// PlaylistState describes the current state of a playlist slot as exposed by
// the media response. Repeat is one of "none", "all", or "one". Unsafe reports
// the playlist's effective trust: either its items came from a source this
// device does not trust, or the script that opened it was already untrusted
// and it inherited that. Either way, commands in its items that drive input
// or run programs will not run. It is read-only.
type PlaylistState struct {
	// AdvanceMs, IdleMs and CountdownMs are the playlist's rotation settings in
	// milliseconds, omitted when unset. A countdown of 0 is set: it switches
	// with no notice.
	AdvanceMs   *int64             `json:"advanceMs,omitempty"`
	IdleMs      *int64             `json:"idleMs,omitempty"`
	CountdownMs *int64             `json:"countdownMs,omitempty"`
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Slot        string             `json:"slot"`
	Repeat      string             `json:"repeat"`
	Items       []PlaylistItemInfo `json:"items"`
	Index       int                `json:"index"`
	Total       int                `json:"total"`
	Playing     bool               `json:"playing"`
	Unsafe      bool               `json:"unsafe"`
	// Shuffle reports that the items are in a random order. Items lists them
	// in the order they play.
	Shuffle bool `json:"shuffle"`
	// Armed reports an idle playlist that is loaded and waiting for the
	// device to go idle before it starts.
	Armed bool `json:"armed,omitempty"`
}

// PlaylistsChangedParams is the payload of the playlists.changed
// notification: every open playlist, in every slot, empty when none is open.
type PlaylistsChangedParams struct {
	Playlists []PlaylistState `json:"playlists"`
}

type MediaResponse struct {
	Database  IndexingStatusResponse `json:"database"`
	Active    []ActiveMediaResponse  `json:"active"`
	Playlists []PlaylistState        `json:"playlists,omitempty"`
}

type TokensResponse struct {
	Last   *TokenResponse  `json:"last,omitempty"`
	Active []TokenResponse `json:"active"`
	// Modifiers are the launch modifiers that will change the next launch
	// from a reader, oldest first. Empty when none are armed.
	Modifiers []LaunchModifierResponse `json:"modifiers"`
}

// LaunchModifierResponse is one armed launch modifier: a launch card with no
// path whose advanced arguments are applied to launches from readers. A
// sticky modifier stays in effect while its card rests on its reader; any
// other modifier applies to the next launch only.
type LaunchModifierResponse struct {
	CreatedAt time.Time         `json:"createdAt"`
	Args      map[string]string `json:"args"`
	ReaderID  string            `json:"readerId,omitempty"`
	UID       string            `json:"uid,omitempty"`
	Sticky    bool              `json:"sticky"`
}

// LaunchModifiersParams is the payload of the tokens.modifiers notification:
// every armed launch modifier, oldest first, empty when none are armed.
type LaunchModifiersParams struct {
	Modifiers []LaunchModifierResponse `json:"modifiers"`
}

type ClientResponse struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	Secret  string    `json:"secret"` //nolint:gosec // G117: pairing secret, not a credential
	ID      uuid.UUID `json:"id"`
}

type LogDownloadResponse struct {
	Filename string `json:"filename"`
	Content  string `json:"content"`
	Size     int    `json:"size"`
}

type MediaTitleParseResponse struct {
	SecondarySlug *string `json:"secondarySlug,omitempty"`
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	SlugLength    int     `json:"slugLength"`
	SlugWordCount int     `json:"slugWordCount"`
}

// Launcher backend identifiers. Reused by pkg/config for custom launcher
// definitions, so this is the one place the vocabulary is defined.
const (
	LauncherBackendCommand    = "command"
	LauncherBackendMisterCore = "mister_core"
)

// LauncherRuntime describes what a launcher actually runs, when the platform
// knows. It is embedded in Launcher so its fields flatten into the JSON
// response rather than nesting under a "runtime" key. A zero value (empty
// Backend) means the platform has nothing to say for this launcher.
type LauncherRuntime struct {
	MisterCore *MisterCoreInfo `json:"misterCore,omitempty"`
	// Runs names what the launcher runs, in the same form on every
	// platform. Nil when Core does not know.
	Runs    *LauncherRuns `json:"runs,omitempty"`
	Backend string        `json:"backend,omitempty"`
}

// LauncherRuns names the core or emulator a launcher runs. It is for showing
// to a person only, so it never holds a path, a command or an argument.
type LauncherRuns struct {
	// Name is the core or emulator, e.g. "SNES", "snes9x" or "PCSX2".
	Name string `json:"name"`
	// File is the core's filename, e.g. "SNES_20250605.rbf" or
	// "snes9x_libretro.so". Empty when what runs is not a core file.
	File string `json:"file,omitempty"`
}

// MisterCoreInfo describes the FPGA core a MiSTer launcher loads. Absent
// when the core is not installed on the SD card; Launcher's Available and
// AvailabilityReason fields say why.
type MisterCoreInfo struct {
	// Name is the RBF short name, e.g. "3DO".
	Name string `json:"name"`
	// File is the installed RBF's filename, e.g. "3DO_20250101.rbf". Encodes
	// the installed core version; absent from Name and MGLPath.
	File string `json:"file"`
	// MGLPath is the SD-relative core identity used to launch it, e.g.
	// "_Console (Dual SDRAM)/3DO". Never an absolute filesystem path.
	MGLPath string `json:"mglPath"`
}

type Launcher struct {
	LauncherRuntime
	Detected *bool  `json:"detected,omitempty"`
	ID       string `json:"id"`
	// Name is what to show the launcher by. Never empty.
	Name               string   `json:"name"`
	SystemID           string   `json:"systemId,omitempty"`
	SystemName         string   `json:"systemName,omitempty"`
	AvailabilityReason string   `json:"availabilityReason,omitempty"`
	AvailabilityCode   string   `json:"availabilityCode,omitempty"`
	DownloadURL        string   `json:"downloadUrl,omitempty"`
	Groups             []string `json:"groups,omitempty"`
	Available          bool     `json:"available"`
	Default            bool     `json:"default,omitempty"`
	// Preferred marks the launcher the global launcher preference picks for
	// its system, which its media starts with when the system has no default.
	Preferred bool `json:"preferred,omitempty"`
	// Custom marks a launcher defined in a custom launcher file or
	// config.toml, rather than built into Core.
	Custom bool `json:"custom,omitempty"`
}

type LaunchersResponse struct {
	Launchers []Launcher `json:"launchers"`
}

// CustomLauncher is one loaded custom launcher definition as written. Source
// is the file in the launchers folder it came from, empty for config.toml.
type CustomLauncher struct {
	Controls   map[string]string `json:"controls,omitempty"`
	ID         string            `json:"id"`
	Kind       string            `json:"kind,omitempty"`
	Backend    string            `json:"backend,omitempty"`
	System     string            `json:"system,omitempty"`
	Name       string            `json:"name,omitempty"`
	Category   string            `json:"category,omitempty"`
	Execute    string            `json:"execute,omitempty"`
	Lifecycle  string            `json:"lifecycle,omitempty"`
	LoadPath   string            `json:"loadPath,omitempty"`
	Base       string            `json:"base,omitempty"`
	Source     string            `json:"source,omitempty"`
	Categories []string          `json:"categories,omitempty"`
	MediaDirs  []string          `json:"mediaDirs,omitempty"`
	FileExts   []string          `json:"fileExts,omitempty"`
	Groups     []string          `json:"groups,omitempty"`
	Schemes    []string          `json:"schemes,omitempty"`
	Restricted bool              `json:"restricted,omitempty"`
}

type CustomLaunchersResponse struct {
	Launchers []CustomLauncher `json:"launchers"`
}

// RemoteActivityEntry is one owner-facing row of the remote operations
// ledger. OriginKind is "first_party" or "api_key"; OriginKeyName is set
// only for the latter. State reflects the ledger's lifecycle
// ("executing", "terminal", "void", "expired") for entries that never
// reached a result.
type RemoteActivityEntry struct {
	CreatedAt     string `json:"createdAt"`
	OperationType string `json:"operationType"`
	OriginKind    string `json:"originKind"`
	OriginKeyName string `json:"originKeyName,omitempty"`
	State         string `json:"state"`
	Status        string `json:"status,omitempty"`
	ErrorCode     string `json:"errorCode,omitempty"`
}

// RemoteStatusInfo is the remote operations poller's last observation:
// why the device is or isn't currently reachable for remote commands.
// State is one of unknown, disabled, unlinked, connecting, waiting,
// unavailable, credential_rejected, or error.
type RemoteStatusInfo struct {
	State         string `json:"state"`
	LastContactAt string `json:"lastContactAt,omitempty"`
	LastErrorCode string `json:"lastErrorCode,omitempty"`
}

type RemoteActivityResponse struct {
	Status  RemoteStatusInfo      `json:"status"`
	Entries []RemoteActivityEntry `json:"entries"`
}

// Where a reader in the readers list comes from.
const (
	ReaderSourceAuto    = "auto"
	ReaderSourceConnect = "connect"
)

type ReaderInfo struct {
	// Token is the card resting on the reader, for readers that report
	// removal. Absent when the reader is empty.
	Token    *TokenResponse `json:"token,omitempty"`
	ID       string         `json:"id"`
	ReaderID string         `json:"readerId"`
	Driver   string         `json:"driver"`
	Info     string         `json:"info"`
	ScanMode string         `json:"scanMode"`
	// Path is the port, device or address the reader is on.
	Path string `json:"path"`
	// Source is "connect" for a readers.connect entry and "auto" for a
	// reader auto-detect found.
	Source string `json:"source"`
	// Name is the name its readers.connect entry gives the reader.
	Name string `json:"name,omitempty"`
	// Error is why a readers.connect entry is not connected.
	Error        string   `json:"error,omitempty"`
	Capabilities []string `json:"capabilities"`
	Connected    bool     `json:"connected"`
}

// DriverInfo describes one reader driver Core supports on this platform.
type DriverInfo struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	// PathKind is what a readers.connect path names for the driver:
	// "serial", "device", "text" or "none".
	PathKind string `json:"pathKind"`
	// IDSources are the idSource values a connection may choose from.
	IDSources         []string `json:"idSources"`
	DefaultEnabled    bool     `json:"defaultEnabled"`
	DefaultAutoDetect bool     `json:"defaultAutoDetect"`
	// CanAutoDetect reports whether the driver can find its devices itself.
	CanAutoDetect bool `json:"canAutoDetect"`
	// Display is a device Core drives as a display, not a reader.
	Display bool `json:"display"`
}

type ReadersDriversResponse struct {
	Drivers []DriverInfo `json:"drivers"`
}

// PortInfo is a candidate path for a manual reader connection.
type PortInfo struct {
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

type ReadersPortsResponse struct {
	Ports []PortInfo `json:"ports"`
}

// ResolvedMapping is the mapping a token matched. ID is empty for a mapping
// that is not in the database.
type ResolvedMapping struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Label  string `json:"label"`
}

// ResolvedMedia is the indexed game a token's launch names.
type ResolvedMedia struct {
	System     string `json:"system"`
	SystemName string `json:"systemName"`
	Path       string `json:"path"`
	Name       string `json:"name"`
}

// TokensResolveResponse is what the last token read would do if scanned
// again, without running it. Token text and data, and the script, are
// redacted where they carry a credential.
type TokensResolveResponse struct {
	Mapping  *ResolvedMapping `json:"mapping,omitempty"`
	Media    *ResolvedMedia   `json:"media,omitempty"`
	Script   string           `json:"script"`
	Token    TokenResponse    `json:"token"`
	Redacted bool             `json:"redacted"`
}

type ReadersResponse struct {
	HoldOwnerReaderID string       `json:"holdOwnerReaderId,omitempty"`
	HoldScanMode      string       `json:"holdScanMode,omitempty"`
	Readers           []ReaderInfo `json:"readers"`
}

type InboxMessage struct {
	CreatedAt time.Time `json:"createdAt"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Category  string    `json:"category,omitempty"`
	ID        int64     `json:"id"`
	Severity  int       `json:"severity"`
	ProfileID int64     `json:"profileId,omitempty"`
}

type InboxResponse struct {
	Messages []InboxMessage `json:"messages"`
}

// PairedClient represents a client paired via the API encryption flow.
// PairingKey and AuthToken are intentionally omitted from the public API
// surface — only the metadata identifying the client is exposed.
type PairedClient struct {
	ClientID   string `json:"clientId"`
	ClientName string `json:"clientName"`
	Role       string `json:"role"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
}

// ClientsResponse is the response for the clients RPC method.
type ClientsResponse struct {
	Clients []PairedClient `json:"clients"`
}

// ClientsCurrentResponse describes the current connection's paired identity
// and effective role capabilities. Role is null when the connection has no
// paired identity; capabilities remain populated from its legacy grant.
//
//nolint:govet // Field order follows the established wire contract.
type ClientsCurrentResponse struct {
	Role         *string  `json:"role"`
	Capabilities []string `json:"capabilities"`
	Access       string   `json:"access"`
	Paired       bool     `json:"paired"`
}

// ClientsDeleteParams is the parameters object for the clients.delete RPC method.
type ClientsDeleteParams struct {
	ClientID string `json:"clientId"`
}

// ClientsPairStartResponse is the response for the clients.pair.start RPC method.
type ClientsPairStartResponse struct {
	PIN       string `json:"pin"`
	ExpiresAt int64  `json:"expiresAt"`
}

// ClientsPairedNotification is the payload for the clients.paired notification,
// broadcast when a client successfully completes the PAKE pairing flow.
type ClientsPairedNotification struct {
	ClientID   string `json:"clientId"`
	ClientName string `json:"clientName"`
}

// ProfileResponse represents a device profile in API responses. The PIN
// hash is never exposed — only whether a PIN is set. SwitchID is a bearer
// credential (presenting it authorizes a PIN-free switch on every path),
// so it is only included for privileged clients that need it for
// card-writing UX; for other clients it is omitted.
type ProfileResponse struct {
	LimitsEnabled *bool   `json:"limitsEnabled,omitempty"`
	DailyLimit    *string `json:"dailyLimit,omitempty"`
	SessionLimit  *string `json:"sessionLimit,omitempty"`
	BankEnabled   *bool   `json:"bankEnabled,omitempty"`
	BankDeposit   *string `json:"bankDeposit,omitempty"`
	BankMax       *string `json:"bankMax,omitempty"`
	LaunchLimit   *int    `json:"launchLimit,omitempty"`
	LastUsedAt    *int64  `json:"lastUsedAt,omitempty"`
	ProfileID     string  `json:"profileId"`
	Name          string  `json:"name"`
	Role          string  `json:"role"`
	SwitchID      string  `json:"switchId,omitempty"`
	CreatedAt     int64   `json:"createdAt"`
	LastUpdatedAt int64   `json:"lastUpdatedAt"`
	HasPIN        bool    `json:"hasPin"`
}

// ProfilesResponse is the response for the profiles RPC method.
type ProfilesResponse struct {
	Profiles []ProfileResponse `json:"profiles"`
}

// ProfileVerifyResponse is the response for the profiles.verify RPC
// method: the identity of the profile whose credential was verified.
// Verification grants nothing server-side — the client owns whatever it
// unlocks with it.
type ProfileVerifyResponse struct {
	ProfileID string `json:"profileId"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	HasPIN    bool   `json:"hasPin"`
}

// ActiveProfile is a snapshot of the device's active profile, held in
// service state and broadcast on the profiles.active notification. It
// carries the resolved limit overrides so the playtime hot path never
// touches the database. Nil limit fields mean "inherit global config".
type ActiveProfile struct {
	LimitsEnabled *bool   `json:"limitsEnabled,omitempty"`
	DailyLimit    *string `json:"dailyLimit,omitempty"`
	SessionLimit  *string `json:"sessionLimit,omitempty"`
	BankEnabled   *bool   `json:"bankEnabled,omitempty"`
	BankDeposit   *string `json:"bankDeposit,omitempty"`
	BankMax       *string `json:"bankMax,omitempty"`
	LaunchLimit   *int    `json:"launchLimit,omitempty"`
	ProfileID     string  `json:"profileId"`
	Name          string  `json:"name"`
	Role          string  `json:"role"`
	HasPIN        bool    `json:"hasPin"`
}

// ProfilesActiveNotification is the payload for the profiles.active
// notification. Profile is null when the device has no active profile.
type ProfilesActiveNotification struct {
	Profile *ActiveProfile `json:"profile"`
}

// ProfilesDataNotification is the payload for the profiles.data
// notification, reporting the state of profile data swapping (save files
// etc.) after a profile change. ProfileID is empty for the shared profile.
// Status is one of the ProfilesData* constants; Reason is a human-readable
// explanation for failed/unavailable statuses.
type ProfilesDataNotification struct {
	ProfileID string `json:"profileId"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
}

// DeckItemMedia is the local file a deck's game item is linked to on this
// device, and whether that file is currently indexed.
type DeckItemMedia struct {
	System string   `json:"system"`
	Path   string   `json:"path"`
	Name   string   `json:"name"`
	Tags   []string `json:"tags,omitempty"`
	// UserTags is the linked file's user utility tags, [] when none is set.
	UserTags  []database.TagInfo `json:"userTags"`
	Available bool               `json:"available"`
}

// DeckItemResponse is one member of a deck.
type DeckItemResponse struct {
	Media     *DeckItemMedia  `json:"media,omitempty"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	ZapScript string          `json:"zapscript,omitempty"`
	CardID    string          `json:"cardId,omitempty"`
	// SyncError is the code Zaparoo Online refused this item with on the
	// deck's last sync, omitted when it was not refused.
	SyncError string                `json:"syncError,omitempty"`
	Scripts   []DeckCardScriptInput `json:"scripts,omitempty"`
	ID        int64                 `json:"id"`
	Position  int                   `json:"position"`
	// HasImage reports card art decks.image can serve for a card item.
	HasImage bool `json:"hasImage"`
}

// DeckResponse is a deck. Items is present, as [] for an empty deck, on
// decks.get, decks.new and decks.update, and omitted by the decks list.
type DeckResponse struct {
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	DeckID      string          `json:"deckId"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	SourceURL   string          `json:"sourceUrl,omitempty"`
	OwnedBy     string          `json:"ownedBy,omitempty"`
	// SyncError is the code Zaparoo Online refused the deck with on its
	// last sync, omitted while the deck syncs. The refused items carry
	// their own code on decks.get.
	SyncError string             `json:"syncError,omitempty"`
	Items     []DeckItemResponse `json:"items,omitzero"`
	// ContainsItemIDs lists the items linked to the game the decks list was
	// asked about, and is omitted when it was asked about none.
	ContainsItemIDs []int64 `json:"containsItemIds,omitzero"`
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`
	ItemCount       int     `json:"itemCount"`
	Owned           bool    `json:"owned"`
	Locked          bool    `json:"locked"`
	Saved           bool    `json:"saved"`
	// HasImage reports a cover decks.image can serve.
	HasImage bool `json:"hasImage"`
}

// DecksResponse is the response for the decks RPC method.
type DecksResponse struct {
	Decks []DeckResponse `json:"decks"`
}

// Deck change actions carried by the decks.changed notification.
const (
	DecksChangedCreated   = "created"
	DecksChangedUpdated   = "updated"
	DecksChangedDeleted   = "deleted"
	DecksChangedRefreshed = "refreshed"
)

// MediaTagsChangedNotification is the payload for the media.tags.changed
// notification: an item's full set of user utility tags after a change.
type MediaTagsChangedNotification struct {
	System string             `json:"system"`
	Path   string             `json:"path"`
	Tags   []database.TagInfo `json:"tags"`
}

// DecksChangedNotification is the payload for the decks.changed
// notification.
type DecksChangedNotification struct {
	DeckID string `json:"deckId"`
	Action string `json:"action"`
}

type SettingsAuthClaimResponse struct {
	Domains []string `json:"domains"`
}

type SettingsAuthStatusResponse struct {
	// ScreenScraper is set when the request named that provider.
	ScreenScraper *ScreenScraperAuthStatus `json:"screenscraper,omitempty"`
	// RetroAchievements is set when the request named that provider.
	RetroAchievements *RetroAchievementsAuthStatus `json:"retroachievements,omitempty"`
	// SteamGridDB is set when the request named that provider.
	SteamGridDB *SteamGridDBAuthStatus `json:"steamgriddb,omitempty"`
	Linked      bool                   `json:"linked"`
}

// SteamGridDBAuthStatus reports whether a SteamGridDB API key is saved and
// what the server last said about it. It never carries the key.
type SteamGridDBAuthStatus struct {
	// CheckedAt is when the server last answered, RFC3339; omitted until a
	// login check or a scrape has run since Core started.
	CheckedAt *string `json:"checkedAt,omitempty"`
	// Error is why the last check failed, if it did.
	Error string `json:"error,omitempty"`
	// Set reports whether an API key is saved.
	Set bool `json:"set"`
}

// RetroAchievementsAuthStatus is the saved RetroAchievements username and
// what the server last said about it. It never carries the web API key.
type RetroAchievementsAuthStatus struct {
	// CheckedAt is when the server last answered, RFC3339; omitted until
	// a login check or a scrape has run since Core started.
	CheckedAt *string `json:"checkedAt,omitempty"`
	Username  string  `json:"username,omitempty"`
	// Error is why the last check failed, if it did.
	Error string `json:"error,omitempty"`
	// Set reports whether a username and web API key are saved.
	Set bool `json:"set"`
}

// ScreenScraperQuota is the request allowance ScreenScraper reported.
type ScreenScraperQuota struct {
	Level             int `json:"level"`
	MaxThreads        int `json:"maxThreads"`
	MaxRequestsPerMin int `json:"maxRequestsPerMin"`
	MaxRequestsPerDay int `json:"maxRequestsPerDay"`
	RequestsToday     int `json:"requestsToday"`
	MaxFailedPerDay   int `json:"maxFailedPerDay"`
	FailedToday       int `json:"failedToday"`
}

// ScreenScraperAuthStatus is the saved ScreenScraper login and what the
// server last said about it. It never carries the password.
type ScreenScraperAuthStatus struct {
	// CheckedAt is when the server last answered, RFC3339; omitted until
	// a login check or a scrape has run since Core started.
	CheckedAt *string             `json:"checkedAt,omitempty"`
	Quota     *ScreenScraperQuota `json:"quota,omitempty"`
	Username  string              `json:"username,omitempty"`
	// Error is why the last check failed, if it did.
	Error string `json:"error,omitempty"`
	// Set reports whether a login is saved.
	Set bool `json:"set"`
	// DevCredentials reports whether this build can reach ScreenScraper
	// at all.
	DevCredentials bool `json:"devCredentials"`
}

// SettingsAuthLoginResponse confirms a saved login.
type SettingsAuthLoginResponse struct {
	Quota    *ScreenScraperQuota `json:"quota,omitempty"`
	Provider string              `json:"provider"`
	Username string              `json:"username"`
}

// OnlineFeatureCloudBackup is the account feature that allows remote
// backups. Core reads it to decide whether remote backups are available.
const OnlineFeatureCloudBackup = "cloud_backup"

// OnlineStatusResponse reports the online account link, the name and link
// time the Online service knows this device by, and the account features it
// last listed. Features is never null; FeaturesCheckedAt is null until a
// check succeeds after linking.
type OnlineStatusResponse struct {
	FeaturesCheckedAt *string  `json:"featuresCheckedAt"`
	DeviceName        *string  `json:"deviceName,omitempty"`
	LinkedAt          *string  `json:"linkedAt,omitempty"`
	Features          []string `json:"features"`
	Linked            bool     `json:"linked"`
}

// SettingsAuthUnlinkResponse lists the domains whose credentials were
// removed by settings.auth.unlink.
type SettingsAuthUnlinkResponse struct {
	Domains []string `json:"domains"`
}

// Auth link providers (settings.auth.link).
const (
	AuthLinkProviderZaparoo  = "zaparoo"
	AuthLinkProviderRomM     = "romm"
	AuthLinkProviderPlex     = "plex"
	AuthLinkProviderJellyfin = "jellyfin"
	// AuthLinkProviderScreenScraper is a username and password login
	// (settings.auth.login), not a link flow.
	AuthLinkProviderScreenScraper = "screenscraper"
	// AuthLinkProviderRetroAchievements is a username and web API key
	// login (settings.auth.login); the key goes in the password field.
	AuthLinkProviderRetroAchievements = "retroachievements"
	// AuthLinkProviderSteamGridDB is an API key login (settings.auth.login);
	// the key goes in the password field and the username is unused.
	AuthLinkProviderSteamGridDB = "steamgriddb"
)

// Auth link session statuses (settings.auth.link).
const (
	AuthLinkStatusNone      = "none"
	AuthLinkStatusPending   = "pending"
	AuthLinkStatusApproved  = "approved"
	AuthLinkStatusFailed    = "failed"
	AuthLinkStatusCancelled = "cancelled"
)

// AuthLinkStatusResponse is the state of the reverse (QR / user code) device
// link flow. It is returned by settings.auth.link and
// settings.auth.link.status, and pushed as the auth.link.status notification
// on every transition. Notifications omit user codes and verification URLs.
type AuthLinkStatusResponse struct {
	ExpiresAt               *time.Time `json:"expiresAt,omitempty"`
	Status                  string     `json:"status"`
	UserCode                string     `json:"userCode,omitempty"`
	VerificationURL         string     `json:"verificationUrl,omitempty"`
	VerificationURLComplete string     `json:"verificationUrlComplete,omitempty"`
	Error                   string     `json:"error,omitempty"`
	// Provider is the service the flow links to: zaparoo, romm, plex or
	// jellyfin.
	Provider string `json:"provider,omitempty"`
}

type BackupCategoryStatus struct {
	Files   int64 `json:"files"`
	Bytes   int64 `json:"bytes"`
	Enabled bool  `json:"enabled"`
}

type BackupWarning struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	Reason   string `json:"reason"`
}

type BackupStatusEntry struct {
	LastRunAt             *string `json:"lastRunAt,omitempty"`
	LastSuccessAt         *string `json:"lastSuccessAt,omitempty"`
	LastSnapshotCreatedAt *string `json:"lastSnapshotCreatedAt,omitempty"`
	AvailabilityCheckedAt *string `json:"availabilityCheckedAt,omitempty"`
	DeviceName            *string `json:"deviceName,omitempty"`
	LinkedAt              *string `json:"linkedAt,omitempty"`
	// AutoBackup is the Auto Backup setting: back up after each game stops.
	// Remote entry only.
	AutoBackup *bool `json:"autoBackup,omitempty"`
	// Protection is the Online service's answer to whether this device's
	// backups protect it, and LastAttempt the last scheduled backup the
	// device reported as failed or skipped. Remote entry only; omitted when
	// the device is not linked or the service does not provide them.
	Protection     *BackupProtection               `json:"protection,omitempty"`
	LastAttempt    *BackupAttempt                  `json:"lastAttempt,omitempty"`
	Categories     map[string]BackupCategoryStatus `json:"categories,omitempty"`
	Schedule       string                          `json:"schedule,omitempty"`
	LastError      string                          `json:"lastError,omitempty"`
	Availability   string                          `json:"availability,omitempty"`
	LastStatus     string                          `json:"lastStatus"`
	Warnings       []BackupWarning                 `json:"warnings,omitempty"`
	LastBackupSize int64                           `json:"lastBackupSize"`
	SkippedFiles   int                             `json:"skippedFiles,omitempty"`
	Linked         bool                            `json:"linked,omitempty"`
	Enabled        bool                            `json:"enabled"`
	// LastRunNoChanges marks the most recent successful run as verified-
	// unchanged: the server already held an identical snapshot, so nothing
	// new was stored. LastSuccessAt still advances on such runs;
	// LastSnapshotCreatedAt is when the stored content last changed.
	LastRunNoChanges bool `json:"lastRunNoChanges,omitempty"`
}

// BackupProtection is the Online service's protection state for a device.
// State is never, removed, failed, stale or protected; clients must treat
// any other value as unknown.
type BackupProtection struct {
	LastSuccessAt  *string `json:"lastSuccessAt,omitempty"`
	LastVerifiedAt *string `json:"lastVerifiedAt,omitempty"`
	State          string  `json:"state"`
	RecoveryPoints int     `json:"recoveryPoints"`
}

// BackupAttempt is a scheduled backup that failed or was skipped. Reason is
// a short lowercase code such as quota_exceeded.
type BackupAttempt struct {
	At     string `json:"at"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type BackupStatusResponse struct {
	ActiveSince     *string           `json:"activeSince,omitempty"`
	ActiveOperation string            `json:"activeOperation,omitempty"`
	Local           BackupStatusEntry `json:"local"`
	Remote          BackupStatusEntry `json:"remote"`
}

// BackupStateNotification is the payload for the backup.state notification,
// sent while a backup operation is running whenever its pause/throttle state
// changes in response to a game starting or stopping, and once with Finished
// set when the operation ends (whatever its outcome). Operation is the
// active operation kind from settings.backup.status (e.g. "remote-upload").
type BackupStateNotification struct {
	Operation string `json:"operation,omitempty"`
	Paused    bool   `json:"paused"`
	Throttled bool   `json:"throttled"`
	Finished  bool   `json:"finished,omitempty"`
}

type UpdateCheckResponse struct {
	DeferredSince   *time.Time        `json:"deferredSince,omitempty"`
	LastResult      *UpdateLastResult `json:"lastResult,omitempty"`
	BlockedBy       *UpdateBlockedBy  `json:"blockedBy,omitempty"`
	CheckedAt       *time.Time        `json:"checkedAt,omitempty"`
	CurrentVersion  string            `json:"currentVersion"`
	ReleaseNotes    string            `json:"releaseNotes,omitempty"`
	Channel         string            `json:"channel,omitempty"`
	Eligibility     string            `json:"eligibility,omitempty"`
	DeferredReason  string            `json:"deferredReason,omitempty"`
	LatestVersion   string            `json:"latestVersion,omitempty"`
	UpdateAvailable bool              `json:"updateAvailable"`
	RolloutHeld     bool              `json:"rolloutHeld,omitempty"`
	AutoInstall     bool              `json:"autoInstall"`
}

// UpdateBlockedBy is what the device is busy with that stops an update being
// installed. Forceable means a person may go ahead anyway by passing force to
// update.apply, which is true for things that only cost them their session and
// false for anything that risks their data.
type UpdateBlockedBy struct {
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Forceable bool   `json:"forceable"`
}

// UpdateLastResult is how the previous update finished.
type UpdateLastResult struct {
	At          time.Time `json:"at"`
	Outcome     string    `json:"outcome"`
	FromVersion string    `json:"fromVersion,omitempty"`
	ToVersion   string    `json:"toVersion,omitempty"`
	Detail      string    `json:"detail,omitempty"`
}

// UpdateStateNotification is the payload for the update.state notification,
// sent while an update is being applied. The stages after the restart —
// confirming, succeeded and rolledBack — happen before any client is back, so
// they are reported by update.check's lastResult rather than here.
type UpdateStateNotification struct {
	Stage           string `json:"stage"`
	Version         string `json:"version,omitempty"`
	Trigger         string `json:"trigger,omitempty"`
	Error           string `json:"error,omitempty"`
	BytesDownloaded int64  `json:"bytesDownloaded,omitempty"`
	BytesTotal      int64  `json:"bytesTotal,omitempty"`
}

type UpdateApplyResponse struct {
	PreviousVersion string `json:"previousVersion"`
	NewVersion      string `json:"newVersion"`
}

type ScreenshotResponse struct {
	Path string `json:"path"`
	Data string `json:"data"` // base64 encoded
	Size int    `json:"size"` // original byte count
}

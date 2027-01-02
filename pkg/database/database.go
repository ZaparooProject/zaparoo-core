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

package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	mediatags "github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// This file contains shared database types and interfaces.
// Types are defined here to avoid circular imports between userdb and mediadb packages.

// Database is a portable interface for ENV bindings
type Database struct {
	UserDB  UserDBI
	MediaDB MediaDBI
	// DeckTags brings deck membership tags up to date in the background. It
	// is nil where nothing runs that work, such as in tools and most tests.
	DeckTags DeckTagQueue
	// MediaUserData rebuilds the MediaDB projection of media user data in the
	// background. It is nil wherever DeckTags is.
	MediaUserData MediaUserDataReconciler
	// OnMediaUserFlagsChanged is told a media path's user data after an edit
	// changed its flags, from any path that edits them. It is nil where
	// nothing listens. It must not block.
	OnMediaUserFlagsChanged func(systemID, path string, data *MediaUserData)
	// UserImages resolves the images the user set on games by hand. It is nil
	// where no image folder is attached, and user images are then left alone.
	UserImages MediaUserImageStore
	// UserDBRecovery is set when startup found the user database damaged and
	// replaced it, so the user can be told. It is nil after a normal open.
	UserDBRecovery *UserDBRecovery
}

// UserDBRecovery describes how startup replaced a damaged user database.
type UserDBRecovery struct {
	// RestoredFrom is the backup the database was restored from. It is nil when
	// no valid backup existed and a fresh, empty database was created instead.
	RestoredFrom *BackupInfo
}

// DeckTagQueue brings the deck membership tags in MediaDB in line with the
// decks in UserDB. Queueing returns at once; the work happens later.
type DeckTagQueue interface {
	// QueueDeckTags schedules the tags of the given decks, including decks
	// that were just deleted.
	QueueDeckTags(deckIDs ...string)
	// QueueAllDeckTags schedules every deck's tags, and the removal of tags
	// belonging to decks that no longer exist, as after a reindex.
	QueueAllDeckTags()
}

// QueueDeckTags schedules the given decks' tags when a queue is attached.
func (db *Database) QueueDeckTags(deckIDs ...string) {
	if db != nil && db.DeckTags != nil {
		db.DeckTags.QueueDeckTags(deckIDs...)
	}
}

// QueueAllDeckTags schedules every deck's tags when a queue is attached.
func (db *Database) QueueAllDeckTags() {
	if db != nil && db.DeckTags != nil {
		db.DeckTags.QueueAllDeckTags()
	}
}

// MediaUserDataReconciler brings the user flag tags and launcher overrides in
// MediaDB in line with UserDB after UserDB was replaced as a whole. Queueing
// returns at once; the work happens later.
type MediaUserDataReconciler interface {
	QueueMediaUserDataReconcile()
}

// QueueMediaUserDataReconcile schedules the reconcile when one is attached.
func (db *Database) QueueMediaUserDataReconcile() {
	if db != nil && db.MediaUserData != nil {
		db.MediaUserData.QueueMediaUserDataReconcile()
	}
}

// ScrapeJob is shared by explicit requests, index-triggered requests, and recovery.
// RunID scopes completed-row markers to this particular request.
type ScrapeJob struct {
	// Scope narrows the job the same way ScrapingOperation.Scope does, so a
	// scoped request that is queued behind another still runs scoped.
	Scope       *ScrapeScope `json:"scope,omitempty"`
	ScraperID   string       `json:"scraperId"`
	RunID       string       `json:"runId,omitempty"`
	Systems     []string     `json:"systems"`
	Force       bool         `json:"force"`
	FillMissing bool         `json:"fillMissing,omitempty"`
	// SkipImages imports metadata only: no images, videos or manuals.
	SkipImages bool `json:"skipImages,omitempty"`
}

// ScrapingOperation retains the legacy current-job fields while adding ordinary
// pending jobs. Version zero is the existing standalone record format.
type ScrapingOperation struct {
	// Status is authoritative for versioned jobs, so queue acceptance and
	// cancellation do not depend on a second config-key write.
	// Scope narrows the run to one indexed item, file or subtree. A queued job
	// carries its own, or resuming after an index would silently widen a
	// single-file request into a whole-system scrape.
	Scope       *ScrapeScope `json:"scope,omitempty"`
	Status      string       `json:"status,omitempty"`
	ScraperID   string       `json:"scraperId"`
	RunID       string       `json:"runId,omitempty"`
	Systems     []string     `json:"systems"`
	Pending     []ScrapeJob  `json:"pending,omitempty"`
	Version     int          `json:"version,omitempty"`
	Force       bool         `json:"force"`
	FillMissing bool         `json:"fillMissing,omitempty"`
	// SkipImages imports metadata only: no images, videos or manuals.
	SkipImages bool `json:"skipImages,omitempty"`
}

// Validate checks persisted job options before any scraper can execute them.
func (o *ScrapingOperation) Validate() error {
	if o == nil || o.Version < 0 || o.Version > 1 || o.ScraperID == "" || o.Force && o.FillMissing {
		return errors.New("invalid scraping operation")
	}
	switch o.Status {
	case "", "pending", "running", "completed", "failed", "cancelled":
	default:
		return errors.New("invalid scraping operation status")
	}
	// Bound accumulated post-index requests while preserving the existing
	// queue if a new submission would exceed the limit.
	if len(o.Pending) > 63 {
		return errors.New("scrape queue exceeds 64 jobs")
	}
	for _, job := range o.Pending {
		if job.ScraperID == "" || job.Force && job.FillMissing {
			return errors.New("invalid pending scraper job")
		}
		if job.Scope != nil {
			if err := job.Scope.Validate(); err != nil {
				return fmt.Errorf("invalid pending scraper job scope: %w", err)
			}
		}
	}
	if o.Scope != nil {
		if err := o.Scope.Validate(); err != nil {
			return fmt.Errorf("invalid scraping operation scope: %w", err)
		}
	}
	return nil
}

// IsResumable prefers the versioned job's atomic state over the legacy status key.
func (o *ScrapingOperation) IsResumable(legacyStatus string) bool {
	status := legacyStatus
	if o.Version == 1 && o.Status != "" {
		status = o.Status
	}
	return status == "pending" || status == "running"
}

// Structs for SQL records

type HistoryEntry struct {
	Time       time.Time  `json:"time"`
	CreatedAt  time.Time  `json:"createdAt,omitempty"`
	SyncedAt   *time.Time `json:"syncedAt,omitempty"`
	DeviceID   *string    `json:"deviceId,omitempty"`
	BootUUID   string     `json:"bootUuid,omitempty"`
	ID         string     `json:"uuid,omitempty"`
	TokenData  string     `json:"tokenData"`
	TokenValue string     `json:"tokenValue"`
	TokenID    string     `json:"tokenId"`
	Type       string     `json:"type"`
	// Source is the tokens.Token source that started the run, and ReaderID
	// the reader it was scanned on. Rows written before these were recorded
	// read back empty.
	Source   string `json:"source,omitempty"`
	ReaderID string `json:"readerId,omitempty"`
	// FailureCategory and FailureMessage are the run failure's client-safe
	// classification, empty when the run succeeded.
	FailureCategory string `json:"failureCategory,omitempty"`
	FailureMessage  string `json:"failureMessage,omitempty"`
	DBID            int64  `db:"DBID" json:"id"`
	MonotonicStart  int64  `json:"monotonicStart,omitempty"`
	Success         bool   `json:"success"`
	ClockReliable   bool   `json:"clockReliable"`
	IsDeleted       bool   `json:"isDeleted,omitempty"`
}

// LiveMediaSession is the session running now, as reported to history
// queries. Its row's stored PlayTime is only brought up to date when play
// sync uploads it or the session stops.
type LiveMediaSession struct {
	SystemID  string
	MediaPath string
	PlayTime  int
}

// MediaHistoryHeartbeat is the last play time recorded for a running
// session, read back at boot to close it after an unclean shutdown.
type MediaHistoryHeartbeat struct {
	// SessionID is the row's ID. DBIDs can be reused after a row is deleted.
	SessionID string
	DBID      int64
	PlayTime  int
}

type MediaHistoryEntry struct {
	StartTime     time.Time      `json:"startTime"`
	UpdatedAt     time.Time      `json:"updatedAt,omitempty"`
	CreatedAt     time.Time      `json:"createdAt,omitempty"`
	EndTime       *time.Time     `json:"endTime,omitempty"`
	SyncedAt      *time.Time     `json:"syncedAt,omitempty"`
	DeviceID      *string        `json:"deviceId,omitempty"`
	ProfileID     *string        `json:"profileId,omitempty"`
	MediaIdentity *MediaIdentity `json:"mediaIdentity,omitempty"`
	BootUUID      string         `json:"bootUuid,omitempty"`
	ClockSource   string         `json:"clockSource,omitempty"`
	// SessionSource and SessionConfidence distinguish an externally-timed
	// session's evidence from an estimate; every pre-existing row is
	// explicitly Core's own launch lifecycle, not silently reclassified.
	SessionSource     string   `json:"sessionSource,omitempty"`
	SessionConfidence string   `json:"sessionConfidence,omitempty"`
	SystemID          string   `json:"systemId"`
	ID                string   `json:"uuid,omitempty"`
	LauncherID        string   `json:"launcherId"`
	SystemName        string   `json:"systemName"`
	MediaPath         string   `json:"mediaPath"`
	MediaName         string   `json:"mediaName"`
	Tags              []string `json:"tags,omitempty"`
	DBID              int64    `db:"DBID" json:"id"`
	WallDuration      int      `json:"wallDuration"`
	DurationSec       int      `json:"durationSec"`
	MonotonicStart    int64    `json:"monotonicStart,omitempty"`
	PlayTime          int      `json:"playTime"`
	TimeSkewFlag      bool     `json:"timeSkewFlag"`
	ClockReliable     bool     `json:"clockReliable"`
	IsDeleted         bool     `json:"isDeleted,omitempty"`
}

// MediaHistorySyncRef identifies the exact local version acknowledged by a
// play-history upload. UpdatedAt is a monotonic per-row version watermark.
type MediaHistorySyncRef struct {
	UpdatedAt time.Time
	DBID      int64
}

type MediaHistoryTopEntry struct {
	LastPlayedAt  time.Time
	MediaIdentity *MediaIdentity
	SystemID      string
	SystemName    string
	MediaName     string
	MediaPath     string
	TotalPlayTime int
	SessionCount  int
}

// MediaPlayTotal is the play one media path has had from one profile: its
// sessions added up, and when the last one started.
type MediaPlayTotal struct {
	LastPlayedAt  time.Time
	MediaIdentity *MediaIdentity
	SystemID      string
	MediaPath     string
	PlayTime      int
	SessionCount  int
}

// TitleFacetTag is one tag a title carries, with the system the title is on.
type TitleFacetTag struct {
	SystemID string
	// Slug is the title's slug, which the same game carries on every system.
	Slug      string
	Type      string
	Tag       string
	TitleDBID int64
	TagDBID   int64
}

// WeightedTag is a tag and how much sharing it counts for.
type WeightedTag struct {
	TagDBID int64
	Weight  float64
}

// TagSharingTitle is a title that shares tags with a query, and the summed
// weight of the tags it shares.
type TagSharingTitle struct {
	TitleDBID int64
	Score     float64
}

// UserTagMedia is one user tag on one present media row: a flag such as
// favorite, or a deck membership.
type UserTagMedia struct {
	Tag       string
	MediaDBID int64
	TitleDBID int64
}

type Mapping struct {
	Label    string `json:"label"`
	Type     string `json:"type"`
	Match    string `json:"match"`
	Pattern  string `json:"pattern"`
	Override string `json:"override"`
	DBID     int64
	Added    int64 `json:"added"`
	Enabled  bool  `json:"enabled"`
}

// InboxMessageLimit is how many inbox messages are listed, and so how many
// are worth keeping: older ones can never be seen. GetInboxMessages applies
// the same limit.
const InboxMessageLimit = 100

type InboxMessage struct {
	CreatedAt time.Time `json:"createdAt"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Category  string    `json:"category,omitempty"`
	DBID      int64     `json:"id"`
	Severity  int       `json:"severity"`
	ProfileID int64     `json:"profileId"`
}

// Profile represents a device profile: a named bucket of preferences and
// limits with no credentials. PINHash is hidden from JSON
// (API uses models.ProfileResponse instead). Nil limit fields mean
// "inherit the global config value"; a "0" duration string means
// "explicitly unlimited".
type Profile struct {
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
	SwitchID      string  `json:"switchId"`
	PINHash       string  `json:"-"`
	DBID          int64   `json:"-"`
	CreatedAt     int64   `json:"createdAt"`
	UpdatedAt     int64   `json:"updatedAt"`
}

// PlaytimeBank is one profile's time bank. ProfileID "" is the shared
// profile. The balance is what was left when the play recorded up to
// CheckpointDBID was taken off; play recorded after it is still to come off.
type PlaytimeBank struct {
	ProfileID string
	// LastDepositDay is the local date (YYYY-MM-DD) of the last daily
	// deposit, or "" before the first.
	LastDepositDay string
	BalanceSec     int64
	// CheckpointDBID is the last MediaHistory row taken off the balance.
	CheckpointDBID int64
	// FreeFrom and FreeUntil are the latest day waiver, as unix seconds, or
	// 0 for none. Play inside it does not come off the balance.
	FreeFrom  int64
	FreeUntil int64
	UpdatedAt int64
}

// BankPlay is the play a time bank has yet to take off.
type BankPlay struct {
	// PlaySec is the play of finished rows after the checkpoint, less what
	// fell inside the free window.
	PlaySec int64
	// LastDBID is the last row covered, or the checkpoint when none was.
	LastDBID int64
	// Open reports that a row in scope is still being played. The sum stops
	// before it.
	Open bool
}

// DeviceStateKeyActiveProfile is the DeviceState key holding the
// ProfileID of the device's active profile.
const DeviceStateKeyActiveProfile = "active_profile_id"

// DeviceStateKeyQueuedMediaWork is the DeviceState key holding the media
// requests that wait for the running media job. They are kept here and not in
// the media database, where an index holds the write lock, rolls back with its
// transaction when it is cancelled, and may start from a new file.
const DeviceStateKeyQueuedMediaWork = "queued_media_work"

// DeviceStateKeyMediaPreferencesRevision invalidates browse cursor totals when
// durable media preferences change. The counter survives unhide and rebuild.
const DeviceStateKeyMediaPreferencesRevision = "media_preferences_revision"

// DeviceStateKeyMediaHistoryIdentitySweep is the DeviceState key recording
// the last completed media history identity backfill sweep, as
// "<policy version>:<media LastGeneratedAt unix>". A matching value means no
// history row below the current policy version can newly resolve, so sweeps
// skip the table walk entirely.
const DeviceStateKeyMediaHistoryIdentitySweep = "media_history_identity_sweep"

// DeviceStateKeyKiosk is the DeviceState key holding kiosk mode's lock state
// and settings, as versioned JSON.
const DeviceStateKeyKiosk = "kiosk"

// DeviceStateKeyPINAttempts is the DeviceState key holding recent failed
// profile PIN attempts, as JSON, so a restart does not hand out a fresh set
// of guesses.
const DeviceStateKeyPINAttempts = "pin_attempts"

// DeviceStateKeyPlaytimeExtensions is the DeviceState key holding granted
// playtime extensions: the current session's duration grant and any
// unexpired per-profile day waivers, as versioned JSON. It stores resolved
// profile IDs only, never the switch IDs used to authorize a grant.
const DeviceStateKeyPlaytimeExtensions = "playtime_extensions"

// DeviceStateKeyDeckTagsQueue is the DeviceState key holding the decks whose
// membership tags still have to be brought up to date, as JSON, so the work
// survives a restart.
const DeviceStateKeyDeckTagsQueue = "deck_tags_queue"

// DeviceStateKeyMediaUserDataReconcile is the DeviceState key marking that the
// MediaDB projection of media user data still has to be rebuilt from UserDB.
// It is kept in UserDB so a restore's restart carries it.
const DeviceStateKeyMediaUserDataReconcile = "media_user_data_reconcile"

// DeviceStateKeyMediaUserFlagWrite is the DeviceState key a media user flag
// write holds from before it changes UserDB until MediaDB has followed. One
// left behind by a process that was killed in between asks the next start for
// the same reconcile.
const DeviceStateKeyMediaUserFlagWrite = "media_user_flag_write"

// Client represents a paired API client. AuthToken and PairingKey are
// hidden from JSON (API uses models.PairedClient instead).
type Client struct {
	ClientID   string `json:"clientId"`
	ClientName string `json:"clientName"`
	AuthToken  string `json:"-"`
	// Role is the client's permission role ("admin" or "member"), chosen
	// at pairing approval. See pkg/api/permissions.
	Role       string `json:"role"`
	PairingKey []byte `json:"-"`
	DBID       int64  `json:"-"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
}

type System struct {
	SystemID string
	Name     string
	DBID     int64
}

type MediaTitle struct {
	Slug string
	Name string
	// DisambiguationTypes is the title's stored comma-separated set of tag types
	// whose values differ across its non-missing media (see RecomputeTitleDisambiguation).
	DisambiguationTypes string
	SecondarySlug       sql.NullString
	DBID                int64
	SystemDBID          int64
	SlugLength          int
	SlugWordCount       int
}

type Media struct {
	Path           string
	ParentDir      string
	SortName       string // write-once copy of MediaTitles.Name; titles never update so no propagation is needed
	DBID           int64
	MediaTitleDBID int64
	SystemDBID     int64
	IsMissing      bool
}

// MediaFullRow is the result of a joined query fetching a Media record together
// with its parent MediaTitle and System in a single round-trip.
type MediaFullRow struct {
	System System
	Media
	Title MediaTitle
}

// MediaSource is scanner-owned local metadata provenance for an indexed
// virtual Media row. Unique and SharedGame are computed across all present
// rows in the system before any scrape scope is applied. SharedGame reports
// that every row on this source carries the same non-empty group, so they are
// variants of one game rather than different games.
type MediaSource struct {
	MediaPath  string
	SourcePath string
	SourceKey  string
	SourceRoot string
	SourceKind string
	MediaDBID  int64
	SystemDBID int64
	Unique     bool
	SharedGame bool
}

// MediaUserFlag names one boolean preference a user can set on a media path.
type MediaUserFlag string

const (
	MediaUserFlagFavorite  MediaUserFlag = "favorite"
	MediaUserFlagHidden    MediaUserFlag = "hidden"
	MediaUserFlagLiked     MediaUserFlag = "liked"
	MediaUserFlagDisliked  MediaUserFlag = "disliked"
	MediaUserFlagPlayLater MediaUserFlag = "playlater"
)

// MediaUserFlags lists every flag in a stable order.
var MediaUserFlags = []MediaUserFlag{
	MediaUserFlagFavorite, MediaUserFlagHidden, MediaUserFlagLiked, MediaUserFlagDisliked, MediaUserFlagPlayLater,
}

// ErrMediaUserFlagConflict reports a user-data row that holds two flags the
// model forbids together: liked with disliked, or favorite with disliked.
var ErrMediaUserFlagConflict = errors.New("media user flags conflict")

// MediaUserFolderFlags is what the user's preferences say about one folder of
// disc images.
type MediaUserFolderFlags struct {
	// Files maps each disc image directly in the folder that is a favorite,
	// liked, disliked or play later to its user tags.
	Files map[string][]TagInfo
	// Hidden says the folder itself is hidden.
	Hidden bool
}

// MediaUserData is the source-of-truth record for user-authored data about a
// single media path: the favorite, hidden, liked, disliked and play later
// flags and any per-game launcher override. It lives in UserDB (durable,
// power-loss safe) and is materialized into media.db's MediaTags/
// MediaProperties projection both on edit and on reindex. Keyed by
// (SystemID, Path) because a Media row's DBID is not stable across a full
// media.db rebuild. A row with no flag set and an empty LauncherOverride
// should be deleted rather than kept.
type MediaUserData struct {
	SystemID         string
	Path             string
	LauncherOverride string
	// MediaName, Slug and Tags snapshot the scanner's identity for this path
	// at write time (display name, title slug and complete canonical
	// type:value tags), so the row stays matchable to a canonical game after
	// MediaDB is rebuilt or the file disappears. Empty when no scanner entry
	// existed.
	MediaName   string
	Slug        string
	Tags        []string
	DBID        int64
	CreatedAt   int64
	UpdatedAt   int64
	IsFavorite  bool
	IsHidden    bool
	IsLiked     bool
	IsDisliked  bool
	IsPlayLater bool
}

// HasIntent reports whether the row records any preference worth keeping.
func (d *MediaUserData) HasIntent() bool {
	return d.IsFavorite || d.IsHidden || d.IsLiked || d.IsDisliked || d.IsPlayLater || d.LauncherOverride != ""
}

// Flag reports the value of one flag.
func (d *MediaUserData) Flag(flag MediaUserFlag) bool {
	switch flag {
	case MediaUserFlagFavorite:
		return d.IsFavorite
	case MediaUserFlagHidden:
		return d.IsHidden
	case MediaUserFlagLiked:
		return d.IsLiked
	case MediaUserFlagDisliked:
		return d.IsDisliked
	case MediaUserFlagPlayLater:
		return d.IsPlayLater
	}
	return false
}

// ValidateFlags reports ErrMediaUserFlagConflict when the row holds a
// forbidden pair. A game cannot be liked and disliked, and a favorite cannot
// be disliked.
func (d *MediaUserData) ValidateFlags() error {
	if d.IsDisliked && (d.IsLiked || d.IsFavorite) {
		return ErrMediaUserFlagConflict
	}
	return nil
}

// MediaUserFlagWrite is one SetMediaUserFlag write in a batch.
type MediaUserFlagWrite struct {
	SystemID string
	Path     string
	Flag     MediaUserFlag
	Value    bool
}

// MediaUserRef names one media path in UserDB. Path is canonical.
type MediaUserRef struct {
	SystemID string
	Path     string
}

// MediaUserFlagTime is when one flag was last set on a media path, as a Unix
// time in seconds. SetAt is 0 when the time is unknown, as for a flag set
// before set times were recorded.
type MediaUserFlagTime struct {
	SystemID string
	Path     string
	SetAt    int64
}

// MediaTagUpdate is one file's tag edit in a batch: removals run before
// additions, as in MediaDBI.UpdateMediaTags.
type MediaTagUpdate struct {
	Remove    []MediaTagRef
	Add       []MediaTagRef
	MediaDBID int64
}

// MediaTagBatchUpdater is optional batch tag editing layered over MediaDBI
// without expanding that interface. It applies every edit in one transaction.
type MediaTagBatchUpdater interface {
	UpdateMediaTagsBatch(ctx context.Context, updates []MediaTagUpdate) error
}

// MediaPathID identifies a Media row and its title by system ID and path, used
// for batch API response enrichment.
type MediaPathID struct {
	SystemID       string
	Path           string
	DBID           int64
	MediaTitleDBID int64
}

// MediaRef identifies a Media row and its MediaTitle row for batch lookups
// such as cover status and tags.
type MediaRef struct {
	MediaDBID      int64
	MediaTitleDBID int64
}

type TagType struct {
	Type        string
	DBID        int64
	IsExclusive bool
}

// MaxMediaPropertyBinaryBytes caps decoded binary property payloads hydrated
// into memory. Larger blobs remain addressable via BlobDBID/BlobSize but Binary
// is left nil so API handlers can return a controlled error instead of OOMing.
const MaxMediaPropertyBinaryBytes = 16 * 1024 * 1024

// ErrMediaBlobTooLarge indicates a blob exists but exceeds a caller-provided read cap.
var ErrMediaBlobTooLarge = errors.New("media blob too large")

// MediaProperty is a static content property attached to a MediaTitle or Media
// record. Properties are fetched for display, not filtered by value.
//
// For writes: set TypeTag to the full "type:value" string (e.g. "property:description").
// The database layer resolves the TypeTagDBID from TypeTag automatically.
// To associate binary data with a property, call UpsertMediaBlob first to obtain
// a BlobDBID, then set that field before upserting the property.
// For reads: TypeTag is populated from the joined Tags row; TypeTagDBID is also
// set. ContentType, BlobSize, and Binary are hydrated from the MediaBlobs JOIN
// and are read-only — do not set them for writes.
type MediaProperty struct {
	BlobDBID    *int64
	TypeTag     string
	Text        string
	ContentType string
	Binary      []byte
	TypeTagDBID int64
	BlobSize    int64
}

// DirectoryProperty is one file-backed property attached to a stable
// (SystemDBID, Path) directory identity in MediaDB.
type DirectoryProperty struct {
	Path    string
	TypeTag string
	Text    string
}

// MediaBlob is a row from the MediaBlobs content-addressed store.
// Data is identified by the hex-encoded SHA-256 of its framed content type and bytes.
type MediaBlob struct {
	Hash        string
	ContentType string
	Data        []byte
	DBID        int64
}

type Tag struct {
	Tag         string
	DisplayName string
	DBID        int64
	TypeDBID    int64
}

type MediaTag struct {
	DBID      int64
	MediaDBID int64
	TagDBID   int64
}

type MediaTagLink struct {
	MediaDBID int64
	TagDBID   int64
}

// MediaTagRef identifies a tag by its stable type and value.
type MediaTagRef struct {
	Type string
	Tag  string
}

type SearchResult struct {
	SystemID string
	Name     string
	Path     string
	Slug     string
	MediaID  int64
}

type SystemMediaCount struct {
	SystemID string
	Count    int
}

type TagInfo struct {
	Tag   string `json:"tag"`
	Type  string `json:"type"`
	Label string `json:"label,omitempty"`
	Count int64  `json:"count,omitempty"`
}

// ScopedTagsQuery asks for the tags of the media a tag filter matches.
type ScopedTagsQuery struct {
	// Systems narrows the media to these systems; empty means every system.
	Systems []systemdefs.System
	// Tags selects the media, as in a search.
	Tags []zapscript.TagFilter
	// Types narrows the tags counted to these types; empty means every type.
	Types []string
	// ExcludeHidden leaves hidden media and hidden folders out.
	ExcludeHidden bool
	// Rollup counts each value under its first segment, so a game tagged
	// genre:action and genre:action:platformer counts once under
	// genre:action.
	Rollup bool
}

// ScopedTags is the answer to a ScopedTagsQuery: how many matching media
// carry each tag, and per requested type how many carry no tag of it.
type ScopedTags struct {
	Untagged map[string]int
	Tags     []TagInfo
}

type BackupInfo struct {
	CreatedAt  time.Time `json:"createdAt"`
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	QuickCheck string    `json:"quickCheck"`
	Reason     string    `json:"reason,omitempty"`
	Size       int64     `json:"size"`
	Valid      bool      `json:"valid"`
	Manual     bool      `json:"manual"`
}

type RestoreInfo struct {
	PreRestoreBackup *BackupInfo `json:"preRestoreBackup,omitempty"`
	RestoredFrom     BackupInfo  `json:"restoredFrom"`
}

type WALCheckpointMode int

const (
	WALCheckpointAuto WALCheckpointMode = iota
	WALCheckpointSkip
	WALCheckpointForce
)

type TransactionOptions struct {
	WALCheckpoint WALCheckpointMode
}

// GroupTagFiltersByOperator groups tag filters by operator type for consistent processing.
// Returns (andFilters, notFilters, orFilters) to enable both SQL generation and in-memory filtering
// to use the same grouping logic.
func GroupTagFiltersByOperator(filters []zapscript.TagFilter) (and, not, or []zapscript.TagFilter) {
	for _, f := range filters {
		switch f.Operator {
		case zapscript.TagOperatorNOT:
			not = append(not, f)
		case zapscript.TagOperatorOR:
			or = append(or, f)
		default: // AND is the default
			and = append(and, f)
		}
	}
	return and, not, or
}

// GroupORFiltersByType splits OR filters into one group per tag type, in the
// order each type first appears. A media matches the OR filters when it
// matches at least one filter of every group: "~genre:a ~genre:b ~region:us
// ~region:jp" reads as (genre a or b) and (region us or jp). Types are
// compared after deprecated-alias canonicalization, so an alias joins the group
// of the type it resolves to.
func GroupORFiltersByType(orFilters []zapscript.TagFilter) [][]zapscript.TagFilter {
	if len(orFilters) == 0 {
		return nil
	}
	groups := make([][]zapscript.TagFilter, 0, 1)
	index := make(map[string]int, 1)
	for _, f := range orFilters {
		key, _, _ := strings.Cut(mediatags.CanonicalizeTagAlias(f.Type+":"+f.Value), ":")
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], f)
	}
	return groups
}

// MediaCoverThumb is the recorded cover thumbnail resolution for one media
// row. TypeTag is the image property type the thumbnail was built from,
// SourceKey the thumbnail cache's key for that source image ("" when not
// recorded), and Color its average colour as 0xRRGGBB, or nil when unknown.
// SystemID, Path and ParentDir identify the row, and AvailableTypeTags lists
// the property TypeTags present on the media row and its title so a caller can
// confirm TypeTag is still the first match for its image preferences.
// SourcePath is the file the TypeTag property currently resolves to (media
// level before title level), or "" when it is blob-backed or absent, so a
// caller can confirm SourceKey still names that file.
// MediaCoverThumbRecord is one cover record to write: the image type and
// source a media row's thumbnail resolved to and its average colour.
type MediaCoverThumbRecord struct {
	Color     *uint32
	TypeTag   string
	SourceKey string
	MediaDBID int64
}

type MediaCoverThumb struct {
	Color             *uint32
	SystemID          string
	Path              string
	ParentDir         string
	TypeTag           string
	SourceKey         string
	SourcePath        string
	AvailableTypeTags []string
	MediaDBID         int64
}

// BrowseDirectoryResult represents a subdirectory found during browse navigation.
type BrowseDirectoryResult struct {
	Name      string
	Path      string
	SystemIDs []string
	FileCount int
	HasCover  bool
	// Hidden is set on a hidden folder when the listing includes hidden
	// entries. One that excludes them never returns the folder.
	Hidden bool
}

// HiddenDirectory is a folder hidden for one system. Path is canonical, with
// no trailing slash. The folder leaves its parent's listing and its media
// leave search and random selection, while the folder's own path still
// browses. UserDB records it as the hidden flag of a MediaUserData row whose
// path is the folder's; what makes that row a folder is the index, where the
// path names no file and holds media.
type HiddenDirectory struct {
	SystemID string
	Path     string
}

// SingletonContainerAlias is the resolved launch media for a child directory
// whose contents collapse to a single logical launch target.
type SingletonContainerAlias struct {
	ChildDir      string
	Tags          []TagInfo
	ZapScriptTags []TagInfo
	Row           MediaFullRow
	HasCover      bool
	// MultiDisc is set when Row is one of several disc images of one title,
	// so the directory holds other discs a user may want instead. Row is the
	// candidate's PreferredPath when that names one of them, and the first
	// disc otherwise.
	MultiDisc bool
}

// SingletonAliasCandidate identifies a child directory to consider for
// singleton-container alias resolution. ChildDir must end with a trailing
// slash. FileCount is the recursive per-system media count for the directory
// (from the browse cache) — when it exceeds the number of direct media rows,
// the directory contains nested subdirectories and is not a singleton
// container. PreferredPath optionally names the disc a multi-disc directory
// should resolve to, such as the one last played; it is ignored unless the
// directory is a disc set holding that exact path.
type SingletonAliasCandidate struct {
	ChildDir      string
	PreferredPath string
	FileCount     int
}

// BrowseDirectoriesOptions contains parameters for the BrowseDirectories query.
// AfterName is the keyset cursor for directory pagination: only directories
// whose Name sorts strictly after it are returned (directory names are unique
// within a parent, so Name alone is a stable keyset). Limit caps the number of
// directories returned; 0 means no limit (full listing). Offset skips that many
// listed directories before Limit applies, for a page requested by position.
type BrowseDirectoriesOptions struct {
	PathPrefix    string
	Overlay       *BrowseOverlay
	AfterName     string
	Systems       []systemdefs.System
	Limit         int
	Offset        int
	ExcludeHidden bool
}

// BrowseDirCountOptions contains parameters for the BrowseDirCount query.
type BrowseDirCountOptions struct {
	PathPrefix    string
	Overlay       *BrowseOverlay
	Systems       []systemdefs.System
	ExcludeHidden bool
}

// BrowseCursor holds the keyset pagination state for browse queries.
//
// media.browse pages directories first (ordered by Name), then files, under a
// single cursor. Phase selects which stream the cursor resumes: "dirs" uses
// DirName as the keyset, "files" (or empty, for legacy file-only cursors) uses
// SortValue/SortMode/LastID. TotalFiles and TotalDirs carry the first-page
// counts so cursor pages do not rerun the count queries.
type BrowseCursor struct {
	SortValue string
	SortMode  string
	Phase     string
	DirName   string
	RootView  string
	// Sources is the merged system root's resolved routes, carried forward from
	// the page that discovered them so later pages do not rediscover the scope.
	// Empty for an ordinary path browse, whose scope is the path itself.
	Sources    []BrowseSource
	LastID     int64
	TotalFiles int
	TotalDirs  int
	// Offset is the position after LastID's title in a recursive listing.
	Offset int
	// Recursive marks a cursor of a recursive listing, whose LastID is a title.
	Recursive bool
}

// BrowseSource is one ordered physical directory contributing to a pathless
// system-root contents view. Earlier sources have higher overlay priority.
// IncludeDirs is false for an ancestor route retained only for direct media.
type BrowseSource struct {
	PathPrefix  string
	IncludeDirs bool
}

type BrowseOverlay struct {
	Sources []BrowseSource
}

// BrowseFilesOptions contains parameters for the BrowseFiles query.
type BrowseFilesOptions struct {
	Cursor     *BrowseCursor
	Letter     *string
	PathPrefix string
	Overlay    *BrowseOverlay
	Sort       string
	Systems    []systemdefs.System
	Tags       []zapscript.TagFilter
	Limit      int
	// Offset skips that many listed files before Limit applies, in the same
	// order a cursor walk returns them. It is not combined with Cursor.
	Offset        int
	ExcludeHidden bool
}

// BrowseAnchorOptions locates one path in a browse listing. The scope fields
// mean what they mean in BrowseFilesOptions. ListDirectories says the listing
// pages directories ahead of files, which a flat virtual scheme does not.
type BrowseAnchorOptions struct {
	Overlay         *BrowseOverlay
	PathPrefix      string
	Path            string
	Sort            string
	Systems         []systemdefs.System
	Tags            []zapscript.TagFilter
	ListDirectories bool
	ExcludeHidden   bool
}

// BrowseAnchorResult is where a path sits in its listing. Position counts within
// the entry's own kind: listed directories before a directory, listed files
// before a file. A path the listing does not show reports Found false.
type BrowseAnchorResult struct {
	Position    int
	Found       bool
	IsDirectory bool
}

// BrowseFileCountOptions contains parameters for the BrowseFileCount query.
type BrowseFileCountOptions struct {
	Letter        *string
	PathPrefix    string
	Overlay       *BrowseOverlay
	Systems       []systemdefs.System
	Tags          []zapscript.TagFilter
	ExcludeHidden bool
}

// BrowseIndexOptions contains parameters for the BrowseIndex facet query. It
// mirrors the scoping fields of BrowseFilesOptions so the index describes the
// exact list a media.browse call would return.
//
// DirectoryFallback is set by a caller whose scope lists directories ahead of
// files (a filesystem or source path, or the root contents view). When that
// scope has no files to bucket, the facet is computed over its directory
// entries instead. A flat virtual scheme lists no directories and leaves it
// unset.
type BrowseIndexOptions struct {
	PathPrefix        string
	Overlay           *BrowseOverlay
	Sort              string
	Systems           []systemdefs.System
	Tags              []zapscript.TagFilter
	ExcludeHidden     bool
	DirectoryFallback bool
}

// BrowseIndexBucket is one first-character bucket of a browse scope. SortValue
// and LastID are the keyset of the row immediately before the bucket's first
// row, so a media.browse cursor built from them lands a page on the bucket's
// first item. Offset is the bucket's 0-based position among the scope's files
// (its row number in the ordered query, so it can't drift from the browse
// order); it excludes leading directories, which the caller adds. AtStart is
// true for the bucket that begins the list (no preceding row), in which case
// the caller should produce an empty cursor.
//
// In a directory facet (BrowseIndexResult.Directories) the bucket describes
// directories instead: Offset is the position among the scope's directories,
// and AfterDirName replaces SortValue/LastID as the keyset. It is the name of
// the directory immediately before the bucket's first, which is what a
// dirs-phase media.browse cursor resumes after.
type BrowseIndexBucket struct {
	Key          string
	SortValue    string
	AfterDirName string
	LastID       int64
	Count        int
	Offset       int
	AtStart      bool
}

// BrowseIndexResult is the ordered set of first-character buckets for a browse
// scope. Buckets are ordered to match the active sort. Scheme reports the
// collation used to derive the buckets ("latin"); it is "none" when the
// directory's effective sort is not alphabetical, in which case Buckets is
// empty and no rail applies. SortMode is the resolved browse sort mode the
// buckets were computed under and must be embedded into the seek cursors so the
// subsequent media.browse page continues in the same order.
//
// Directories reports that the scope had no files and the buckets were
// computed over its directory entries, in the order BrowseDirectories lists
// them. TotalDirs is then the number of directories bucketed, and TotalFiles
// is zero.
type BrowseIndexResult struct {
	Scheme      string
	SortMode    string
	Buckets     []BrowseIndexBucket
	TotalFiles  int
	TotalDirs   int
	Directories bool
}

// BrowseTitlesOptions scopes a recursive browse: every title with a present
// media row at or below PathPrefix (the whole library when it is empty) that
// matches Tags, in Systems.
type BrowseTitlesOptions struct {
	PathPrefix string
	// Sort is "name-asc" (the default) or "name-desc".
	Sort          string
	Systems       []systemdefs.System
	Tags          []zapscript.TagFilter
	ExcludeHidden bool
}

// BrowseTitleListing is a whole recursive listing: its titles in browse order
// and the letter buckets over them. Listings are cached and shared between
// requests, so no slice may be changed.
type BrowseTitleListing struct {
	TitleDBIDs []int64
	// MediaDBIDs holds the matching files of every title, title by title.
	MediaDBIDs []int64
	// MediaEnds holds where each title's files end in MediaDBIDs.
	MediaEnds []int32
	// Index holds the letter buckets. A bucket's LastID and SortValue are the
	// ID and name of the title listed just before it.
	Index BrowseIndexResult
}

// MediaStart is where the files of the title at position i begin in MediaDBIDs.
func (l *BrowseTitleListing) MediaStart(i int) int32 {
	if i == 0 {
		return 0
	}
	return l.MediaEnds[i-1]
}

// BrowseVirtualScheme represents a virtual URI scheme with indexed content.
type BrowseVirtualScheme struct {
	Scheme    string
	SystemIDs []string
	FileCount int
}

// BrowseVirtualSchemesOptions contains parameters for BrowseVirtualSchemes.
type BrowseVirtualSchemesOptions struct {
	Systems       []systemdefs.System
	ExcludeHidden bool
}

// BrowseRouteCountsOptions contains candidate route paths to resolve against
// indexed media for system-scoped browse root discovery.
type BrowseRouteCountsOptions struct {
	Systems       []systemdefs.System
	Routes        []string
	ExcludeHidden bool
}

// BrowseRouteCount represents a populated browse route and its media count.
// CountUnknown is set when the route is known to contain media but the exact
// FileCount could not be computed within the deadline (degraded fallback);
// callers should treat such routes as present with an unknown count rather than
// as empty.
type BrowseRouteCount struct {
	Path      string
	SystemIDs []string
	FileCount int
	// Hidden marks a route that is a hidden folder. Only a listing that
	// includes hidden entries returns one.
	Hidden       bool
	CountUnknown bool
}

// BrowseSystemRootCandidatesOptions parameterises the batched lookup used
// to build `media.browse({systems:[...], path:""})` candidates in two
// queries against the BrowseDirCounts cache.
type BrowseSystemRootCandidatesOptions struct {
	Roots         []string
	Systems       []systemdefs.System
	ExcludeHidden bool
}

// BrowseSystemRootCandidates is the cache-backed result of resolving a list of
// filesystem roots against system-scoped browse data. Children holds the
// immediate subdirectory names of each root that contain media for the
// requested systems; HasMedia is true when a root has any media in its
// subtree (even purely via descendants).
type BrowseSystemRootCandidates struct {
	Children map[string][]string
	HasMedia map[string]bool
}

// SlugResolution is a title resolution as the slug resolution cache keeps it:
// the media it landed on, the strategy that found it, and the confidence it
// scored, so a cache hit reports the same confidence as the first resolution.
type SlugResolution struct {
	Strategy   string
	MediaDBID  int64
	Confidence float64
}

type SearchResultWithCursor struct {
	SystemID string
	Name     string
	Path     string
	// DisambiguationTypes is the title's stored comma-separated set of tag types
	// that distinguish its variants (see RecomputeTitleDisambiguation). Empty for
	// titles with no variants, which lets the read path skip the tag lookup.
	DisambiguationTypes string
	SortValue           string
	SortMode            string
	Tags                []TagInfo
	ZapScriptTags       []TagInfo
	MediaID             int64
	MediaTitleID        int64 `json:"-"`
	HasCover            bool
}

// SlugSearchLimit is the most media rows a slug search returns, which bounds
// the candidates a title launch chooses from.
const SlugSearchLimit = 50

// TagTypeDisplayPriority orders the eligible disambiguation tag types from most to least
// important for display. Clients render the emitted disambiguating tags left-to-right and
// truncate when space runs out, so the most decisive distinctions come first: variant
// flags (beta/proto/hack) before region, then the specific-variant markers, then extra
// context. A tag type only appears on an entry when it actually differs across the title's
// siblings, so a sole differentiator always survives truncation regardless of its rank.
// Rank is the slice index.
var TagTypeDisplayPriority = []string{
	"unfinished", "unlicensed", "patch", "region", "video", "disc", "disctotal", "edition",
	"rev", "arcadeboard", "cabinet", "protection", "set", "input", "dump", "alt", "compatibility", "builddate",
	"lang", "distribution", "media", "addon", "release", "year",
	"players", "developer", "publisher", "copyright", "credit",
	"track",
}

// ZapScriptTagTypes is the allowlist of tag types eligible for sibling disambiguation:
// only these types are considered when deciding whether a title's media differ. It is the
// same set as TagTypeDisplayPriority (order is irrelevant here, used only for SQL
// membership), so it aliases the priority list to keep the two in sync. "unknown" is
// deliberately absent — unclassified tokens never disambiguate.
var ZapScriptTagTypes = TagTypeDisplayPriority

// TagTypeDisplayRank returns the display-importance rank of a tag type (lower is more
// important). Unknown types sort last. Used to order emitted disambiguating tags.
func TagTypeDisplayRank(tagType string) int {
	for i, t := range TagTypeDisplayPriority {
		if t == tagType {
			return i
		}
	}
	return len(TagTypeDisplayPriority)
}

// isFourDigitYear reports whether s is exactly four ASCII digits, the only form
// accepted for a year value in a ZapScript title command.
func isFourDigitYear(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// BuildTitleZapScript builds a ZapScript title command string from a system ID,
// media name, and disambiguating tags. Format: @SystemID/Name (year:YYYY) (type:value)
// Multiple values of the same type are grouped into one parens as a comma-separated
// shorthand: (region:eu, region:us). Types are emitted in the order they first appear in
// the input (callers pass tags pre-sorted by display priority). Only non-empty tags are
// included; year values must be exactly 4 digits.
func BuildTitleZapScript(systemID, name string, tags []TagInfo) string {
	var sb strings.Builder
	_, _ = sb.WriteString("@" + systemID + "/" + name)

	typeOrder := make([]string, 0, len(tags))
	valuesByType := make(map[string][]string, len(tags))
	for _, tag := range tags {
		if tag.Tag == "" {
			continue
		}
		if tag.Type == "year" && !isFourDigitYear(tag.Tag) {
			continue
		}
		if _, seen := valuesByType[tag.Type]; !seen {
			typeOrder = append(typeOrder, tag.Type)
		}
		valuesByType[tag.Type] = append(valuesByType[tag.Type], tag.Tag)
	}

	for _, tagType := range typeOrder {
		values := valuesByType[tagType]
		if len(values) == 0 {
			continue
		}
		_, _ = sb.WriteString(" (")
		for k, v := range values {
			if k > 0 {
				_, _ = sb.WriteString(", ")
			}
			_, _ = sb.WriteString(tagType + ":" + v)
		}
		_, _ = sb.WriteString(")")
	}
	return sb.String()
}

// ZapScript returns the ZapScript title command string for this search result.
// Uses ZapScriptTags (disambiguating tags only). If ZapScriptTags has not been
// populated (nil), no tags are emitted — callers that need disambiguation must
// run the result through attachZapScriptTags, which reads the title's stored
// DisambiguationTypes (see RecomputeTitleDisambiguation).
func (r *SearchResultWithCursor) ZapScript() string {
	return BuildTitleZapScript(r.SystemID, r.Name, r.ZapScriptTags)
}

// TitleWithSystem represents a MediaTitle with its associated System information
type TitleWithSystem struct {
	Slug       string
	Name       string
	SystemID   string
	DBID       int64
	SystemDBID int64
}

// MediaWithFullPath represents a Media item with its associated title and system information.
type MediaWithFullPath struct {
	Path           string
	ParentDir      string
	TitleSlug      string
	SystemID       string
	SortName       string
	DBID           int64
	MediaTitleDBID int64
	IsMissing      bool
}

// ScrapeWrite is the database-level write payload produced by a scraper for a
// matched Media row. Sentinel is written after all metadata so interrupted runs
// can safely retry the record. A zero Sentinel writes the metadata without
// marking the record done, so a run that only got part of what it wanted
// keeps what it found and is retried.
type ScrapeWrite struct {
	Sentinel TagInfo
	// VersionKeySource names the writer of VersionKeys. When set, VersionKeys
	// replace every key that source asserted for the media row, so an empty
	// list withdraws them.
	VersionKeySource string
	// TagSource names the writer of MediaTags and TitleTags. When set on a
	// write that is not FillMissing, the write claims its tags for that source
	// and withdraws the tags the source claimed for this media row before,
	// and for its title from this media row, that it no longer reports. Set
	// it only on a write that carries everything the source knows about the
	// record; a write that leaves tags out on purpose would withdraw them.
	TagSource string
	// KeepMediaTagTypes names media tag types this write did not look at.
	// The source's earlier claims of those types on the media row stay, so
	// a match that cannot see the file keeps what the file match found.
	KeepMediaTagTypes []string
	MediaTags         []TagInfo
	TitleTags         []TagInfo
	TitleProps        []MediaProperty
	MediaProps        []MediaProperty
	// DropMediaProps names property type tags this write withdraws from the
	// media row when it does not carry them in MediaProps, so a source that
	// stops reporting a value removes the one it wrote before. A FillMissing
	// write keeps them. Art properties cannot be dropped this way; see
	// DropOwnArt.
	DropMediaProps []string
	// DropOwnArt is the images:// folder of the writing source, such as
	// "images://steamgriddb/". The media row's art properties stored under
	// it, of a type in DropOwnArtTypes the write does not carry in
	// MediaProps, are dropped, so a source withdraws art it no longer finds
	// while art from other sources and the user stays. FillMissing and
	// SkipImages writes keep it.
	DropOwnArt string
	// DropOwnArtTypes are the art property type tags, such as
	// "property:image-poster", the source checked for the row: the kinds it
	// carries and the kinds it confirmed the row no longer has. Art of other
	// types stays, such as a kind the run did not ask for or whose download
	// failed.
	DropOwnArtTypes []string
	// DropStaleArt names art properties of the media row whose files the
	// source found gone, by type and stored text. Each is deleted only while
	// the row still stores that exact text, so art written since by another
	// source or the user stays, and in the same transaction as the rest of
	// the write. A type the write carries in MediaProps is kept. FillMissing
	// and SkipImages writes keep all of them.
	DropStaleArt []MediaProperty
	VersionKeys  []VersionKey
	// FillMissing preserves existing fields; zero retains manual scrape semantics.
	FillMissing bool
	// SkipImages drops image, video and manual properties and the Sentinel,
	// so the record keeps its metadata and a later run can still add art.
	SkipImages bool
}

// Version key types. A key is an identity a media row has beyond its title;
// titles of one system whose rows share a key of the same type are versions
// of one game.
const (
	// VersionKeyMAMESet is a MAME romset name: a set asserts its own name and
	// its parent's, so a clone meets its parent and its fellow clones.
	VersionKeyMAMESet = "mame-set"
	// VersionKeyGameDatabaseID is the game identity GameDataBase gives every
	// release of one game.
	VersionKeyGameDatabaseID = "gamedatabase-id"
	// VersionKeyAltFolder is the folder a platform files a game's alternates in.
	VersionKeyAltFolder = "alt-folder"
)

// VersionKeyMaxLen bounds a version key's stored value.
const VersionKeyMaxLen = 128

// TitleVersionRowCount is how many of a title's media rows a version count
// may include.
type TitleVersionRowCount struct {
	// Rows is how many present rows pass the count's filters.
	Rows int
	// Foldable is how many of those might not be versions of their own: a
	// file a container could launch in its place, or a linked alias.
	Foldable int
}

// StoredVersionCounts is what GetStoredVersionCounts returns: the stored
// count of each title it could answer for, and the titles whose count has to
// be worked out live because their game holds a hidden version.
type StoredVersionCounts struct {
	Counts  map[int64]int
	Recount []int64
}

// VersionKey is one identity a scraper asserts for a media row.
type VersionKey struct {
	Type string
	Key  string
}

// ValidVersionKey reports whether a key is of a known type and storable.
func ValidVersionKey(key VersionKey) bool {
	switch key.Type {
	case VersionKeyMAMESet, VersionKeyGameDatabaseID, VersionKeyAltFolder:
	default:
		return false
	}
	return key.Key != "" && len(key.Key) <= VersionKeyMaxLen
}

// ScrapeWriteTarget pairs a scraper write payload with the existing Media and
// MediaTitle rows it should enrich.
type ScrapeWriteTarget struct {
	Write          *ScrapeWrite
	MediaDBID      int64
	MediaTitleDBID int64
}

// ScrapeResultBatchApplier optionally batches scrape writes for DB
// implementations that can keep multiple targets in one transaction.
type ScrapeResultBatchApplier interface {
	ApplyScrapeResults(ctx context.Context, targets []ScrapeWriteTarget) error
}

type FileInfo struct {
	SystemID string
	Path     string
	Name     string
}

// MediaQuery represents parameters for querying media counts used in random selection
type MediaQuery struct {
	PathGlob   string                `json:"pathGlob,omitempty"`
	PathPrefix string                `json:"pathPrefix,omitempty"`
	Systems    []string              `json:"systems,omitempty"`
	Tags       []zapscript.TagFilter `json:"tags,omitempty"`
}

// ArtworkSampleQuery asks for random media that have indexed artwork. A row
// qualifies when it matches the embedded MediaQuery filters and holds at least
// one of ImageTypes on its media row or its title. Indexed artwork metadata
// counts as available; no file or URL is checked.
type ArtworkSampleQuery struct {
	// ImageTypes holds property type tags such as "property:image-boxart".
	ImageTypes []string
	// ExcludeDBIDs are Media DBIDs the caller has already seen.
	ExcludeDBIDs []int64
	MediaQuery
	Limit int
	// ExcludeHidden drops user-hidden media and media in hidden folders.
	ExcludeHidden bool
}

// ArtworkSample is one media row picked by SampleArtworkMedia. MediaID is
// valid only until the next index or rebuild; SystemID and Path survive both.
type ArtworkSample struct {
	SystemID string
	Name     string
	Path     string
	// ImageTypes are the requested property type tags this row has on its
	// media row or its title, in request order.
	ImageTypes []string
	MediaID    int64
}

type SearchCursor struct {
	SortValue string
	Sort      string
	LastID    int64
}

// SearchFilters represents parameters for filtered media search
type SearchFilters struct {
	Cursor     *int64                `json:"cursor,omitempty"`
	SortCursor *SearchCursor         `json:"-"`
	Letter     *string               `json:"letter,omitempty"`
	PathPrefix string                `json:"pathPrefix,omitempty"`
	Query      string                `json:"query"`
	Sort       string                `json:"sort,omitempty"`
	Systems    []systemdefs.System   `json:"systems,omitempty"`
	Tags       []zapscript.TagFilter `json:"tags,omitempty"`
	// TitleDBIDs limits the search to the media rows of these titles, as
	// TitleDBID does for one.
	TitleDBIDs []int64 `json:"-"`
	Limit      int     `json:"limit"`
	// TitleDBID limits the search to the media rows of one title. Query,
	// Systems and Letter are ignored when it is set.
	TitleDBID int64 `json:"-"`
	// ExcludeHidden is set only for discovery, never explicit launch resolution.
	ExcludeHidden bool `json:"-"`
	// SkipTags leaves Tags and ZapScriptTags unread, for a caller that only
	// orders or folds the matches and attaches tags to the few it returns
	// with AttachSearchTags.
	SkipTags bool `json:"-"`
}

// SearchTitleGroup is one title of a grouped media search: the title's sort
// position and every present media row of it that matched the filters.
type SearchTitleGroup struct {
	SortValue string
	Rows      []SearchResultWithCursor
	TitleDBID int64
}

// ScanStagedTag is one tag derived from a scanned file, staged for set-based
// reconcile. Value is the natural (unpadded) form; the DB layer applies
// tags.PadTagValue when writing the staging row.
type ScanStagedTag struct {
	Type  string
	Value string
}

// ScanStagedProperty is one property derived from a scanned file, staged for
// set-based reconcile after the corresponding Media row exists.
type ScanStagedProperty struct {
	Type string
	Name string
	Text string
}

// ScanStagedSource is optional local metadata provenance for a virtual media
// row, normalized before it reaches database staging.
type ScanStagedSource struct {
	Path  string
	Key   string
	Root  string
	Kind  string
	Group string
}

// ScanStagedMedia is one scanned file's parsed fragments, staged into the
// ScanStage/ScanStageTags tables for set-based reconcile against the media
// tables. SecondarySlug is empty when the title has none.
type ScanStagedMedia struct {
	Source        *ScanStagedSource
	Path          string
	ParentDir     string
	Slug          string
	TitleName     string
	SortName      string
	SecondarySlug string
	// LinkTarget is the canonical path of the media this row is a symlink
	// alias of. Reconcile links the two so the row follows its target's
	// scraped data.
	LinkTarget string
	// Producers names the scan sources that reported this path (the
	// filesystem walk, a launcher scanner, platform virtual media). Reconcile
	// records them so a later scan where one of them fails protects only the
	// rows it reported.
	Producers     []string
	Tags          []ScanStagedTag
	Properties    []ScanStagedProperty
	SlugLength    int
	SlugWordCount int
}

// ScanReconcileOpts adjusts how a staged-system reconcile treats the staged
// file set.
type ScanReconcileOpts struct {
	// Yield runs between set-based reconcile steps and chunked missing-media
	// updates. Background indexers use it for cooperative pacing; nil preserves
	// unpaced callers such as foreground maintenance and tests.
	Yield func() error
	// FailedProducers names scan sources that failed for this system. Media
	// absent from the stage keep their missing state when any of their
	// recorded producers failed, or when they have no recorded producers.
	// Media whose producers all succeeded are judged normally. Ignored when
	// IncompleteScan is set.
	FailedProducers []string
	// IncompleteScan means file collection for this system hit errors (an
	// unreadable path, a failed launcher scanner), so the staged set may be a
	// subset of what actually exists. Staged files are still upserted and
	// re-found rows still clear their missing flag, but media absent from the
	// stage keep their current missing state instead of being flagged missing.
	IncompleteScan bool
}

// ScanReconcileStats reports what a staged-system reconcile changed. Counts are
// per-statement sqlite changes() values, for logging and tests.
type ScanReconcileStats struct {
	SystemDBID      int64
	TitlesInserted  int64
	TitlesRenamed   int64
	MediaUpserted   int64
	MediaMissing    int64
	TagsInserted    int64
	TagLinksAdded   int64
	TagLinksDeleted int64
	// MediaLinksDeleted counts aliases unlinked from their target, which
	// purges the data copied from it and leaves the alias needing a scrape.
	MediaLinksDeleted int64
	TouchedTitles     int64
	// LibraryRowsChanged counts every row the reconcile wrote outside its own
	// scratch tables. Zero means the system's stored rows are exactly as they
	// were, so nothing derived from them needs rebuilding.
	LibraryRowsChanged int64
	// SystemKnown is false when the system has no DB row and nothing was staged,
	// meaning the reconcile was a no-op and no Systems row was created.
	SystemKnown bool
}

// JournalMode represents SQLite journal mode
// RemoteCommand is one durable typed-operation ledger entry. State changes
// are persisted before side effects so a crash can never cause re-execution.
//
//nolint:govet // Field grouping follows persisted lifecycle semantics.
type RemoteCommand struct {
	DeadlineAt         time.Time
	ExecutionExpiresAt *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
	Origin             json.RawMessage
	Result             json.RawMessage
	CommandID          string
	OperationID        string
	OperationType      string
	ParamsDigest       string
	State              string
	ResultStatus       string
	ErrorCode          string
	ProtocolVersion    int
	ResultReported     bool
}

type JournalMode string

// Journal mode constants
const (
	JournalModeWAL    JournalMode = "WAL"
	JournalModeDELETE JournalMode = "DELETE"
)

// Interfaces for external deps

type GenericDBI interface {
	Open() error
	UnsafeGetSQLDb() *sql.DB
	Truncate() error
	Allocate() error
	MigrateUp() error
	Vacuum() error
	Close() error
	GetDBPath() string
}

type UserDBI interface {
	GenericDBI
	AddHistory(entry *HistoryEntry) error
	GetHistory(lastID int64) ([]HistoryEntry, error)
	CleanupHistory(retentionDays int) (int64, error)
	AddMediaHistory(entry *MediaHistoryEntry) (int64, error)
	UpdateMediaHistoryTime(dbid int64, playTime int) error
	UpdateMediaHistoryIdentity(dbid int64, identity *MediaIdentity) (bool, error)
	// UpdateMediaHistoryIdentityAndPath is UpdateMediaHistoryIdentity plus a
	// MediaPath correction, for backfilling legacy rows recorded under a
	// non-path external identifier (e.g. a MiSTer arcade set name).
	UpdateMediaHistoryIdentityAndPath(dbid int64, path string, identity *MediaIdentity) (bool, error)
	CloseMediaHistory(dbid int64, endTime time.Time, playTime int) error
	GetMediaHistory(systemIDs []string, lastID int64, limit int) ([]MediaHistoryEntry, error)
	GetDistinctMediaHistory(
		ctx context.Context, systemIDs []string, lastID int64, limit int,
	) ([]MediaHistoryEntry, error)
	GetLatestMediaHistory() (MediaHistoryEntry, bool, error)
	// GetMediaHistoryTop ranks media by total play time. live, when set, is
	// the running session's play time so far, counted in place of its row's
	// stored PlayTime, which lags until the session stops.
	GetMediaHistoryTop(
		systemIDs []string, since *time.Time, limit int, live *LiveMediaSession,
	) ([]MediaHistoryTopEntry, error)
	// GetMediaPlayTotals adds up the play of each media path for one profile
	// since the given time, most recently played first. An empty profileID
	// selects play made with no profile active. Sessions shorter than
	// minSessionSecs are left out as launches that were not play.
	GetMediaPlayTotals(
		ctx context.Context, profileID string, since time.Time, minSessionSecs, limit int,
	) ([]MediaPlayTotal, error)
	// MediaHistoryVersion changes when a play session starts or ends. It does
	// not change as a running session's play time ticks.
	MediaHistoryVersion(ctx context.Context) (string, error)
	CloseHangingMediaHistory() error
	// CloseHangingMediaHistoryWithHeartbeat closes hanging sessions after
	// raising the heartbeat's session (matched by DBID and ID) to the play
	// time it recorded, in one transaction. It reports whether the heartbeat
	// changed that session.
	CloseHangingMediaHistoryWithHeartbeat(hb MediaHistoryHeartbeat) (bool, error)
	CleanupMediaHistory(retentionDays int, requireSynced bool) (int64, error)
	BackfillMediaHistoryUUIDs() (int64, error)
	GetMediaHistoryIdentityBackfillBatch(
		afterDBID int64, policyVersion int, limit int,
	) ([]MediaHistoryEntry, error)
	ResetMediaHistorySyncAfter(watermark *time.Time) error
	GetMediaHistorySyncBatch(after time.Time, afterDBID int64, limit int) ([]MediaHistoryEntry, error)
	MarkMediaHistorySynced(refs []MediaHistorySyncRef, syncedAt time.Time) error
	HealTimestamps(bootUUID string, trueBootTime time.Time) (int64, error)
	SumMediaPlayTimeForDay(dayStart time.Time) (int64, error)
	SumMediaPlayTimeForDayByProfile(dayStart time.Time, profileID string) (int64, error)
	// CountMediaLaunchesForDay counts the games started since dayStart: rows
	// of media Core launched, with a game restarted straight after itself
	// counted once. A nil profileID counts every row on the device.
	CountMediaLaunchesForDay(dayStart time.Time, profileID *string) (int, error)
	// SumBankPlayAfter sums the play of finished rows after afterDBID,
	// stopping at the first row still being played, less any play inside
	// the free window [freeFrom, freeUntil) (unix seconds, 0 for none). A
	// nil profileID covers every row on the device.
	SumBankPlayAfter(afterDBID int64, profileID *string, freeFrom, freeUntil int64) (BankPlay, error)
	// LastFinishedMediaHistoryDBID returns the newest finished MediaHistory
	// row, or 0 when there is none.
	LastFinishedMediaHistoryDBID() (int64, error)
	GetPlaytimeBank(profileID string) (PlaytimeBank, bool, error)
	ListPlaytimeBanks() ([]PlaytimeBank, error)
	// SavePlaytimeBank stores a time bank. A profile's bank is not stored
	// once the profile is gone; the shared profile's always is.
	SavePlaytimeBank(bank *PlaytimeBank) error
	// SavePlaytimeGrant stores a time bank and a DeviceState value in one
	// transaction, so a grant that touches both is never half stored. A nil
	// value deletes the key.
	SavePlaytimeGrant(bank *PlaytimeBank, key string, value *string) error
	AddMapping(m *Mapping) error
	GetMapping(id int64) (Mapping, error)
	DeleteMapping(id int64) error
	UpdateMapping(id int64, m *Mapping) error
	GetAllMappings() ([]Mapping, error)
	GetEnabledMappings() ([]Mapping, error)
	GetMediaUserData(systemID, path string) (MediaUserData, bool, error)
	SetMediaUserFavorite(systemID, path string, favorite bool) error
	SetMediaUserHidden(systemID, path string, hidden bool) error
	SetMediaUserFlag(systemID, path string, flag MediaUserFlag, value bool) error
	// SetMediaUserFlags applies several SetMediaUserFlag writes in one
	// transaction, so they are all kept or none is.
	SetMediaUserFlags(writes []MediaUserFlagWrite) error
	SetMediaUserLauncherOverride(systemID, path, launcherID string) error
	SetMediaUserSnapshot(systemID, path, mediaName, slug string, tags []string) error
	UpsertMediaUserData(data *MediaUserData) error
	DeleteMediaUserData(systemID, path string) error
	ListMediaUserData() ([]MediaUserData, error)
	// ListHiddenMediaUserData returns only the rows with IsHidden set.
	ListHiddenMediaUserData() ([]MediaUserData, error)
	// HasMediaUserData reports whether any row exists, without reading them.
	HasMediaUserData() (bool, error)
	ListMediaUserFlagTimes(flag MediaUserFlag) ([]MediaUserFlagTime, error)
	GetMediaUserDataForPaths(refs []MediaUserRef) (map[MediaUserRef]MediaUserData, error)
	// MediaUserFlagsInFolders returns what the user's preferences say about
	// each of folders; a folder they say nothing about is absent. It answers
	// from memory, so it is cheap enough for every search page. The result is
	// shared and must not be changed.
	MediaUserFlagsInFolders(folders []MediaUserRef) (map[MediaUserRef]MediaUserFolderFlags, error)

	// User-edited metadata fields. UserDB is their source of truth.
	ListMediaUserFields() ([]MediaUserField, error)
	GetMediaUserFieldsForTitle(systemID, slug string, paths []string) ([]MediaUserField, error)
	SetMediaUserField(field *MediaUserField, titlePaths []string) error
	DeleteMediaUserField(systemID, slug string, paths []string, field string) error

	// Library sync bookkeeping for personal state.
	//
	// LibraryStateGeneration changes whenever MediaUserData or
	// LibraryStateSync may have changed, so a state pass can keep what it
	// read while the value stays the same.
	LibraryStateGeneration() uint64
	ListLibraryStateSync() ([]LibraryStateSyncRow, error)
	UpsertLibraryStateSync(rows []LibraryStateSyncRow) error
	DeleteLibraryStateSync(identityKeys []string) error
	ClearLibraryStateSync() error

	// Decks
	CreateDeck(deck *Deck) error
	GetDeck(deckID string) (*Deck, error)
	ListDecks() ([]Deck, error)
	UpdateDeck(deckID string, edit func(deck *Deck) error) (*Deck, error)
	DeleteDeck(deckID string) (bool, error)
	UpsertRemoteDeck(deck *Deck) (bool, error)
	UpsertFetchedDeck(deck *Deck, maxCopies int) (FetchedDeckResult, error)
	SetDeckSaved(deckID string, saved bool, ownerName string) error
	SettleDeckCoverPush(deckID, pushedPending, pushedCoverFile, imageURL string) error
	DiscardDeckCover(deckID, imageURL string) error
	FindDeckItemsByAnchor(systemID, path string) (map[string][]int64, error)
	SetDeckItemAnchor(itemDBID int64, anchor *DeckItemAnchor) error
	CountOwnedDecks() (int, error)
	RenameDeck(oldID, newID string) error

	// Library sync bookkeeping for decks.
	ListDeckSync() ([]DeckSyncRow, error)
	GetDeckSync(deckID string) (DeckSyncRow, bool, error)
	UpsertDeckSync(rows []DeckSyncRow) error
	DeleteDeckSync(deckIDs []string) error
	ClearDeckSync() error
	// ReplaceLibrarySyncBookkeeping swaps every Library sync base row and
	// the DeviceState entries that go with them for the given set, in one
	// transaction.
	ReplaceLibrarySyncBookkeeping(bookkeeping *LibrarySyncBookkeeping) error
	UpdateZapLinkHost(host string, zapscript int) error
	GetZapLinkHost(host string) (supported, found bool, err error)
	GetSupportedZapLinkHosts() ([]string, error)
	PruneExpiredZapLinkHosts(olderThan time.Duration) (int64, error)
	UpdateZapLinkCache(url string, zapscript string) error
	GetZapLinkCache(url string) (string, error)
	AddInboxMessage(msg *InboxMessage) (*InboxMessage, error)
	GetInboxMessages() ([]InboxMessage, error)
	DeleteInboxMessage(id int64) error
	DeleteAllInboxMessages() (int64, error)
	PruneInboxMessages(olderThan time.Duration, keep int) (int64, error)
	CreateClient(c *Client) error
	GetClientByToken(authToken string) (*Client, error)
	ListClients() ([]Client, error)
	ReplaceAllClients(clients []Client) error
	DeleteClient(clientID string) error
	UpdateClientLastSeen(authToken string, lastSeenAt int64) error
	CountClients() (int, error)
	CreateProfile(p *Profile) error
	GetProfile(profileID string) (*Profile, error)
	GetProfileBySwitchID(switchID string) (*Profile, error)
	ListProfiles() ([]Profile, error)
	UpdateProfile(p *Profile) error
	ActivateProfile(profileID string, lastUsedAt int64) error
	DeleteProfile(profileID string) error
	SetDeviceState(key, value string) error
	GetDeviceState(key string) (string, bool, error)
	DeleteDeviceState(key string) error
	GetContentRule(profileID string) (ContentRule, error)
	ReplaceContentRule(profileID string, rule *ContentRule) error
	ClaimRemoteCommand(command *RemoteCommand) (*RemoteCommand, bool, error)
	TransitionRemoteCommand(commandID, fromState, toState string, executionExpiresAt *time.Time) (bool, error)
	StoreRemoteCommandResult(
		commandID, fromState, status string, result json.RawMessage, errorCode string,
	) (bool, error)
	MarkRemoteCommandResultReported(commandID string) error
	ListUnreportedRemoteCommands(limit int) ([]RemoteCommand, error)
	ListRecentRemoteCommands(limit int) ([]RemoteCommand, error)
	PruneRemoteCommands(before time.Time) (int64, error)

	// Arcade cards: the device copy of each card's latest data. Device
	// state, shared by every profile.
	GetArcadeCard(key string) (ArcadeCard, bool, error)
	SetArcadeCard(card *ArcadeCard) error
	ArcadeCardHashInUse(hash string) (bool, error)

	Backup(reason string, manual bool) (BackupInfo, error)
	BackupForUpdate(targetVersion string) (BackupInfo, func() error, error)
	BackupForTransfer(ctx context.Context, reason string) (BackupInfo, func() error, error)
	EnsureRecentBackup(maxAge time.Duration) (BackupInfo, bool, error)
	ListBackups() ([]BackupInfo, error)
	RestoreBackup(name string) (RestoreInfo, error)
	IntegrityReport() []string
	MarkCorrupt(reason string)
	IsMarkedCorrupt() bool
	ClearCorruptMarker() error
	NoteCorruption(err error) bool
	RecoverFromCorruption() (RestoreInfo, error)
}

type MediaDBI interface {
	GenericDBI
	BeginTransaction(batchEnabled bool) error
	CommitTransaction() error
	CommitTransactionWithOptions(options TransactionOptions) error
	FlushBatchInserters() error
	RollbackTransaction() error
	Exists() bool
	UpdateLastGenerated() error
	GetLastGenerated() (time.Time, error)

	SetOptimizationStatus(status string) error
	GetOptimizationStatus() (string, error)
	SetOptimizationStep(step string) error
	GetOptimizationStep() (string, error)
	IsOptimizing() bool
	BeginBrowseCacheRebuild()
	EndBrowseCacheRebuild()
	RunBackgroundOptimization(statusCallback func(optimizing bool), pauser *syncutil.Pauser)
	WaitForBackgroundOperations()
	BeginRecovery()
	EndRecovery()
	TrackBackgroundOperation()
	HasBackgroundOperations() bool
	SetIndexingConnBoost(active bool)
	BackgroundOperationDone()

	InvalidateCountCache() error
	RebuildSlugSearchCache() error
	RebuildTagCache() error
	WALCheckpoint() error
	QuickCheck() (bool, error)
	IntegrityReport() []string
	MarkCorrupt(reason string)
	IsMarkedCorrupt() bool
	ClearCorruptMarker() error
	NoteCorruption(err error) bool
	Recreate(keepBackup bool) error
	// StoragePageSizeOutdated reports whether the database file was created
	// with a page size this build no longer uses for new databases.
	StoragePageSizeOutdated() bool

	// On-disk persistence for rebuilt caches. Persist* writes the current
	// in-memory cache atomically; LoadCached* reads it back at startup and
	// returns (false, nil) when a SQL rebuild is still required. A valid
	// selective slug cache may be installed while returning false so covered
	// systems remain searchable during the complete rebuild.
	PersistTagCache() error
	LoadCachedTagCache() (bool, error)
	PersistSlugSearchCache() error
	LoadCachedSlugSearchCache() (bool, error)

	// IndexGeneration is bumped at the end of every successful indexing
	// run. Persisted cache files embed the value they were built against
	// so a stale cache from a previous run is rejected on next load.
	IndexGeneration() (int64, error)
	BumpIndexGeneration() (int64, error)

	// Library sync: a paged walk of present media, the cache of resolve
	// answers keyed by identity fingerprint, and the record of the last
	// committed inventory. All of it is disposable with this database.
	LibraryMediaPage(ctx context.Context, afterMediaDBID int64, limit int) ([]LibraryMediaRow, error)
	LibraryMediaIdentityTags(ctx context.Context, mediaDBIDs []int64) (map[int64][]TagInfo, error)
	GetLibraryOrdinals(ctx context.Context, fingerprints []string) (map[string]LibraryOrdinal, error)
	PutLibraryOrdinals(ctx context.Context, ordinals []LibraryOrdinal) error
	MarkLibraryOrdinalsSeen(ctx context.Context, fingerprints []string, generation int64) error
	PruneLibraryOrdinals(ctx context.Context, generation int64) (int64, error)
	ClearLibraryOrdinalCache(ctx context.Context) error
	GetLibraryInventoryState(ctx context.Context) (LibraryInventoryState, error)
	SetLibraryInventoryState(ctx context.Context, state *LibraryInventoryState) error

	// Slug resolution cache methods
	GetCachedSlugResolution(
		ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
	) (SlugResolution, bool)
	// GetCachedSlugResolutionMedia reads a cached slug resolution together
	// with the media it names, in one query and without the media's tags,
	// for a caller that only launches the answer. It reports false when
	// nothing is cached or the media is gone.
	GetCachedSlugResolutionMedia(
		ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter,
	) (SlugResolution, SearchResultWithCursor, bool)
	SetCachedSlugResolution(
		ctx context.Context, systemID, slug string, tagFilters []zapscript.TagFilter, resolution SlugResolution,
	) error
	InvalidateSlugCache(ctx context.Context) error
	InvalidateSlugCacheForSystems(ctx context.Context, systemIDs []string) error
	GetMediaByDBID(ctx context.Context, mediaDBID int64) (SearchResultWithCursor, error)
	GetZapScriptTagsBySystemAndPath(ctx context.Context, systemID, path string) ([]TagInfo, error)
	// GetTitleZapScriptsByMediaDBIDs returns the ZapScript title command for each
	// indexed, non-missing media row, keyed by MediaDBID. IDs with no such row
	// are absent from the result.
	GetTitleZapScriptsByMediaDBIDs(ctx context.Context, mediaDBIDs []int64) (map[int64]string, error)

	SetIndexingCacheSize(enable bool)
	SetWALAutoCheckpoint(pages int)
	DropSecondaryIndexes() error
	CreateSecondaryIndexes() error
	SetIndexingStatus(status string) error
	GetIndexingStatus() (string, error)
	GetIndexResumeAttempts() (int, error)
	IncrementIndexResumeAttempts() (int, error)
	ResetIndexResumeAttempts() error
	GetIndexResumeCheckpoint() (string, error)
	SetIndexResumeCheckpoint(checkpoint string) error
	// SetIndexingCurrentSystem and GetIndexingCurrentSystem track the system
	// an index run is working on, so a run that keeps being interrupted
	// inside the same system can be identified on the next boot.
	SetIndexingCurrentSystem(systemID string) error
	GetIndexingCurrentSystem() (string, error)
	// SetIndexingSkippedSystems and GetIndexingSkippedSystems hold the systems
	// a resumed index run leaves out because they repeatedly stopped it from
	// progressing.
	SetIndexingSkippedSystems(systemIDs []string) error
	GetIndexingSkippedSystems() ([]string, error)
	SetScrapingStatus(status string) error
	GetScrapingStatus() (string, error)
	SetScrapingOperation(operation ScrapingOperation) error
	GetScrapingOperation() (ScrapingOperation, bool, error)
	ClearScrapingOperation() error
	SetLastIndexedSystem(systemID string) error
	GetLastIndexedSystem() (string, error)
	SetIndexingSystems(systemIDs []string) error
	GetIndexingSystems() ([]string, error)
	TruncateSystems(systemIDs []string) error

	// Scanner staging: files are streamed into staging tables inside the open
	// batch transaction, then folded into the media tables with set-based SQL
	// so indexing memory does not scale with database size.
	StageScannedMedia(media *ScanStagedMedia) error
	ReconcileStagedSystem(ctx context.Context, systemID string, opts ScanReconcileOpts) (ScanReconcileStats, error)
	ClearScanStage() error
	SeedCanonicalTagDefinitions(ctx context.Context) error

	SearchMediaPathExact(ctx context.Context, systems []systemdefs.System, query string) ([]SearchResult, error)
	SearchMediaWithFilters(ctx context.Context, filters *SearchFilters) ([]SearchResultWithCursor, error)
	SearchMediaTitleGroups(ctx context.Context, filters *SearchFilters) ([]SearchTitleGroup, error)
	SearchMediaBySlug(
		ctx context.Context, systemID string, slug string, tags []zapscript.TagFilter,
	) ([]SearchResultWithCursor, error)
	SearchMediaBySecondarySlug(
		ctx context.Context, systemID string, secondarySlug string, tags []zapscript.TagFilter,
	) ([]SearchResultWithCursor, error)
	SearchMediaBySlugPrefix(
		ctx context.Context, systemID string, slugPrefix string, tags []zapscript.TagFilter,
	) ([]SearchResultWithCursor, error)
	SearchMediaBySlugIn(
		ctx context.Context, systemID string, slugs []string, tags []zapscript.TagFilter,
	) ([]SearchResultWithCursor, error)
	TitleCandidates(ctx context.Context, systemID, name string, limit int) ([]TitleCandidate, error)
	GetTitlesWithPreFilter(
		ctx context.Context, systemID string, minLength, maxLength, minWordCount, maxWordCount int,
	) ([]MediaTitle, error)
	GetLaunchCommandForMedia(ctx context.Context, systemID, path string) (string, error)
	// SearchMediaByProperty finds media by a stored property value. systemID is an optional scope.
	SearchMediaByProperty(ctx context.Context, systemID, property, value string) ([]SearchResult, error)
	// HasMediaPropertyForPath reports whether indexed media already has a stored property.
	HasMediaPropertyForPath(ctx context.Context, systemID, path, property string) (bool, error)
	// MediaPathsWithProperty returns the stored paths of every media in a
	// system carrying property: HasMediaPropertyForPath for a whole system.
	MediaPathsWithProperty(ctx context.Context, systemID, property string) (map[string]struct{}, error)
	// PropertyTextsWithPrefix returns every distinct media, title and
	// directory property text starting with prefix. It scans the property
	// tables, so call it once per run.
	PropertyTextsWithPrefix(ctx context.Context, prefix string) ([]string, error)
	GetTags(ctx context.Context, systems []systemdefs.System) ([]TagInfo, error)
	GetAllUsedTags(ctx context.Context) ([]TagInfo, error)
	PopulateSystemTagsCache(ctx context.Context) error
	PopulateSystemTagsCacheForSystems(ctx context.Context, systems []systemdefs.System) error
	AnalyzeApproximate() error
	RefreshSlugSearchCacheForSystems(ctx context.Context, systemIDs []string) error
	GetSystemTagsCached(ctx context.Context, systems []systemdefs.System) ([]TagInfo, error)
	InvalidateSystemTagsCache(ctx context.Context, systems []systemdefs.System) error

	// Browse methods for directory-style navigation of indexed content
	BrowseDirectories(ctx context.Context, opts BrowseDirectoriesOptions) ([]BrowseDirectoryResult, error)
	BrowseDirCount(ctx context.Context, opts BrowseDirCountOptions) (int, error)
	BrowseFiles(ctx context.Context, opts *BrowseFilesOptions) ([]SearchResultWithCursor, error)
	// GetMediaCoverStatus returns statuses keyed by MediaDBID. True means a media-
	// or title-level image exists; absent keys mean no cover.
	GetMediaCoverStatus(ctx context.Context, refs []MediaRef) (map[int64]bool, error)

	// Cover thumbnail records: the image type and source a media row's
	// thumbnail resolved to and its average colour. They are disposable: a
	// record is only trusted while its source key still matches, and a scrape
	// that changes a row's images drops its record.
	GetMediaCoverThumb(ctx context.Context, mediaDBID int64) (MediaCoverThumb, bool, error)
	PutMediaCoverThumb(ctx context.Context, mediaDBID int64, typeTag, sourceKey string, color *uint32) error
	// PutMediaCoverThumbs writes several records in one transaction, each as
	// PutMediaCoverThumb would.
	PutMediaCoverThumbs(ctx context.Context, records []MediaCoverThumbRecord) error
	// GetMediaCoverColors returns the known 0xRRGGBB cover colours keyed by
	// MediaDBID. Rows with no recorded colour are absent.
	GetMediaCoverColors(ctx context.Context, mediaDBIDs []int64) (map[int64]uint32, error)
	BrowseFileCount(ctx context.Context, opts BrowseFileCountOptions) (int, error)
	BrowseIndex(ctx context.Context, opts BrowseIndexOptions) (BrowseIndexResult, error)
	// BrowseAnchorPosition locates one path in a browse listing.
	BrowseAnchorPosition(ctx context.Context, opts *BrowseAnchorOptions) (BrowseAnchorResult, error)
	// BrowseTitles reads a whole recursive listing.
	BrowseTitles(ctx context.Context, opts *BrowseTitlesOptions) (*BrowseTitleListing, error)
	// BrowseTitleGroups returns the matching media rows of the titles of a
	// listing from position from up to, but not including, to: the first
	// SlugSearchLimit of each title, without their tags, which AttachSearchTags
	// reads. A title whose files are all gone since is left out.
	BrowseTitleGroups(ctx context.Context, listing *BrowseTitleListing, from, to int) ([]SearchTitleGroup, error)
	// BrowseTitlePosition returns how many titles of a listing come before or
	// at a title of this name and ID, which need not be listed or exist. found
	// is false when the listing is out of date, so that cannot be told.
	BrowseTitlePosition(
		ctx context.Context, listing *BrowseTitleListing, name string, titleDBID int64,
	) (position int, found bool, err error)
	// BrowseTitlesAtPath returns the titles of the media indexed at exactly
	// path, in the given systems.
	BrowseTitlesAtPath(ctx context.Context, systems []systemdefs.System, path string) ([]int64, error)
	// BrowseListingCache returns the per-listing cache of letter indexes and
	// totals. It lives as long as this database handle's rows stay unchanged.
	BrowseListingCache() *BrowseListingCache
	BrowseVirtualSchemes(ctx context.Context, opts BrowseVirtualSchemesOptions) ([]BrowseVirtualScheme, error)
	BrowseRootCounts(ctx context.Context, rootDirs []string, excludeHidden bool) (map[string]*int, error)
	BrowseRouteCounts(ctx context.Context, opts BrowseRouteCountsOptions) (map[string]BrowseRouteCount, error)
	BrowseSystemRootCandidates(
		ctx context.Context, opts BrowseSystemRootCandidatesOptions,
	) (result BrowseSystemRootCandidates, cacheReady bool, err error)
	PopulateBrowseCache(ctx context.Context) error
	PopulateBrowseCacheForSystems(ctx context.Context, systemIDs []string) error
	BrowseCacheNeedsRebuild(ctx context.Context) (bool, error)

	IndexedSystems() ([]string, error)
	// SystemCoverCounts counts each system's present media that has an image.
	SystemCoverCounts(ctx context.Context) ([]SystemMediaCount, error)
	SystemMediaCounts(
		ctx context.Context, tags []zapscript.TagFilter, excludeHidden bool,
	) ([]SystemMediaCount, error)
	// ScopedTagCounts counts the tags of the media a filter matches, each
	// media counted once per tag.
	ScopedTagCounts(ctx context.Context, query *ScopedTagsQuery) (ScopedTags, error)
	SystemIndexed(system *systemdefs.System) bool
	RandomGame(ctx context.Context, systems []systemdefs.System) (SearchResult, error)
	RandomGameWithQuery(ctx context.Context, query *MediaQuery) (SearchResult, error)
	SampleArtworkMedia(ctx context.Context, query *ArtworkSampleQuery) ([]ArtworkSample, error)
	GetTotalMediaCount() (int, error)
	HasAnyMedia() (bool, error)
	GetMissingMediaCount() (int, error)
	GetScrapedMediaCount(ctx context.Context, scraperID string) (int, error)
	GetTotalScrapedMediaCount(ctx context.Context) (int, error)
	GetStoredScrapedMediaCount(ctx context.Context, scraperID string) (count int, ok bool, err error)
	RefreshScrapedMediaCounts(ctx context.Context) error

	FindSystem(row System) (System, error)
	FindSystemBySystemID(systemID string) (System, error)
	InsertSystem(row System) (System, error)
	FindOrInsertSystem(row System) (System, error)

	FindMediaTitle(row *MediaTitle) (MediaTitle, error)
	InsertMediaTitle(row *MediaTitle) (MediaTitle, error)
	FindOrInsertMediaTitle(row *MediaTitle) (MediaTitle, error)

	FindMedia(row Media) (Media, error)
	InsertMedia(row Media) (Media, error)
	FindOrInsertMedia(row Media) (Media, error)
	DeleteMediaTag(mediaDBID, tagDBID int64) error
	UpdateMediaTags(
		ctx context.Context,
		mediaDBID int64,
		remove []MediaTagRef,
		add []MediaTagRef,
	) error
	SetMediaTagMembership(ctx context.Context, ref MediaTagRef, mediaDBIDs []int64) (bool, error)
	ListMediaTagValues(ctx context.Context, tagType, valuePrefix string) ([]string, error)
	TemporaryRepairJobsPending(ctx context.Context) (bool, error)

	FindTagType(row TagType) (TagType, error)
	InsertTagType(row TagType) (TagType, error)
	FindOrInsertTagType(row TagType) (TagType, error)

	FindTag(row Tag) (Tag, error)
	InsertTag(row Tag) (Tag, error)
	FindOrInsertTag(row Tag) (Tag, error)

	FindMediaTag(row MediaTag) (MediaTag, error)
	InsertMediaTag(row MediaTag) (MediaTag, error)
	FindOrInsertMediaTag(row MediaTag) (MediaTag, error)

	// CleanMediaOrphans removes Media rows where IsMissing=1 together with
	// their associated MediaTags and MediaProperties.  MediaTitles that are
	// no longer referenced by any Media row are also removed (including their
	// MediaTitleTags and MediaTitleProperties).  Tags unreferenced by any join
	// table are pruned.  A VACUUM is issued on success.
	//
	// Returns the count of Media rows deleted, or one of ErrIndexingInProgress,
	// ErrOptimizationInProgress, or ErrTransactionActive when the operation
	// cannot safely run.
	CleanMediaOrphans(ctx context.Context) (int64, error)

	GetAllSystems() ([]System, error)
	// GetExistingMediaUserData returns user-authored data (favourites, launcher
	// overrides) already stored in media.db, for the one-time UserDB backfill.
	GetExistingMediaUserData(ctx context.Context) ([]MediaUserData, error)
	MediaPreferencesRevision(ctx context.Context) (string, error)
	// ReplaceHiddenDirectories brings the projection of the hidden folders
	// UserDB records in line with dirs and advances the preferences revision
	// when it changed anything. It reports whether it did.
	ReplaceHiddenDirectories(ctx context.Context, dirs []HiddenDirectory) (bool, error)
	// HasMediaUnderDirectory reports whether a system has indexed, present
	// media anywhere under a directory path.
	HasMediaUnderDirectory(ctx context.Context, systemDBID int64, path string) (bool, error)

	// Per-system query methods for scrapers
	GetTitlesBySystemID(systemID string) ([]TitleWithSystem, error)
	GetMediaBySystemID(systemID string) ([]MediaWithFullPath, error)
	// ForEachTitleBySystemID and ForEachMediaBySystemID stream the rows the two
	// methods above return, in the same order, so a caller can keep only what
	// it needs from a large system. The row passed to fn is reused between
	// calls, and fn must not use the database: the read stays open while it
	// runs. Cancelling ctx stops the read with ctx's error.
	ForEachTitleBySystemID(ctx context.Context, systemID string, fn func(*TitleWithSystem) error) error
	ForEachMediaBySystemID(ctx context.Context, systemID string, fn func(*MediaWithFullPath) error) error
	// GetMediaPageBySystemID returns up to limit of GetMediaBySystemID's rows
	// whose Path sorts after afterPath, in the same order, for a caller that
	// must write between batches of a large system.
	GetMediaPageBySystemID(ctx context.Context, systemID, afterPath string, limit int) ([]MediaWithFullPath, error)
	// GetMediaSourceRoots returns distinct local metadata roots for present media in a system.
	GetMediaSourceRoots(ctx context.Context, systemID string) ([]string, error)
	// SyncLinkedMedia copies each linked row's target scraped data onto it,
	// for the given systems or every system when none are given. A linked row
	// is a symlink alias of other media, indexed by a launcher that opted into
	// scan_duplicates. The streams above never return one. A non-nil scope
	// limits it to links of the media that scope selects.
	SyncLinkedMedia(ctx context.Context, systemIDs []string, scope *ScrapeScope) error
	// GetMediaLinkTarget returns the media a linked row is an alias of.
	GetMediaLinkTarget(ctx context.Context, mediaDBID int64) (int64, bool, error)
	// GetMediaLinkTargets returns, for each of the given media rows that is a
	// linked alias, the media it is an alias of. Rows that are not aliases are
	// absent from the result.
	GetMediaLinkTargets(ctx context.Context, mediaDBIDs []int64) (map[int64]int64, error)
	// RecomputeVersionGroups rebuilds which titles are versions of one game
	// for the given systems, or every system when none are given.
	RecomputeVersionGroups(ctx context.Context, systemIDs []string) error
	// RecomputeVersionCounts counts again the given systems, or every system
	// when none are given, whose version counts are missing or stale, without
	// regrouping them.
	RecomputeVersionCounts(ctx context.Context, systemIDs []string) error
	// MetadataWrites counts the calls that may have written media tags,
	// properties or version keys. Two equal readings mean none ran between
	// them.
	MetadataWrites() uint64
	// GetTitleVersionGroups returns the version group of each given title. A
	// title linked to no other is its own group.
	GetTitleVersionGroups(ctx context.Context, titleDBIDs []int64) (map[int64]int64, error)
	// GetVersionGroupMembers returns, for each given title that shares its
	// version group with another title, every title of that group including
	// itself. A title that is its own group is absent from the result.
	GetVersionGroupMembers(ctx context.Context, titleDBIDs []int64) (map[int64][]int64, error)
	// GetStoredVersionCounts returns the version count the last regroup
	// stored for each given title whose system has been counted. With
	// excludeHidden, titles whose game holds a hidden version are listed in
	// Recount instead, for the caller to count live.
	GetStoredVersionCounts(ctx context.Context, titleDBIDs []int64, excludeHidden bool) (StoredVersionCounts, error)
	// GetVersionKeysByTitleDBIDs returns the version keys each given title
	// holds, stored or derived from its scraped identity.
	GetVersionKeysByTitleDBIDs(ctx context.Context, titleDBIDs []int64) (map[int64][]VersionKey, error)
	// CountTitleVersionRows counts, for each given title, the present media
	// rows that pass the filters' visibility, tag and path conditions, and how
	// many of those might fold into another row. Titles with none are absent.
	CountTitleVersionRows(
		ctx context.Context, titleDBIDs []int64, filters *SearchFilters,
	) (map[int64]TitleVersionRowCount, error)
	// GetTitleVersionRows returns the present media rows of the given titles
	// that pass the filters' visibility, tag and path conditions, without
	// their tags. It is the cheap read behind version counts.
	GetTitleVersionRows(
		ctx context.Context, titleDBIDs []int64, filters *SearchFilters,
	) ([]SearchResultWithCursor, error)
	// GetTitleFacetTags returns the tags of the given types each given title
	// carries. Titles with none are absent.
	GetTitleFacetTags(ctx context.Context, titleDBIDs []int64, tagTypes []string) ([]TitleFacetTag, error)
	// CountTitlesByTag returns how many titles carry each given tag, counting
	// no further than limit.
	CountTitlesByTag(ctx context.Context, tagDBIDs []int64, limit int) (map[int64]int, error)
	// FindTitlesSharingTags returns the titles carrying any of the given
	// tags, best summed weight first, leaving out the excluded titles. A
	// non-nil systemIDs keeps only titles on those systems.
	FindTitlesSharingTags(
		ctx context.Context, tags []WeightedTag, excludeTitleDBIDs []int64, systemIDs []string, limit int,
	) ([]TagSharingTitle, error)
	// GetUserTagMedia returns every user tag on a present media row.
	GetUserTagMedia(ctx context.Context) ([]UserTagMedia, error)
	// GetMediaUserTags returns the user tags of the given media rows, present
	// or missing, keyed by media DBID. Each call reads every user tag link, so
	// a caller asks once for all the rows it needs.
	GetMediaUserTags(ctx context.Context, mediaDBIDs []int64) (map[int64][]TagInfo, error)
	// GetMediaTagsOfType returns the tags of one type that the given media
	// rows carry, keyed by media DBID.
	GetMediaTagsOfType(ctx context.Context, mediaDBIDs []int64, tagType string) (map[int64][]TagInfo, error)
	// MediaTitleCountEstimate returns roughly how many titles the index
	// holds. It never undercounts.
	MediaTitleCountEstimate(ctx context.Context) (int64, error)
	// GetMediaSourcesForScrape returns source rows for a full system or optional scrape scope.
	// Unique is evaluated against the full system before scope filtering.
	GetMediaSourcesForScrape(ctx context.Context, systemID string, scope *ScrapeScope) ([]MediaSource, error)
	// GetScrapeMedia selects present indexed media and their titles within an exact resolved scope.
	GetScrapeMedia(ctx context.Context, scope ScrapeScope) ([]MediaFullRow, error)
	// GetScopedScrapeMediaIDs selects sentinel or force-run markers without loading an entire system.
	GetScopedScrapeMediaIDs(ctx context.Context, scope ScrapeScope, scraperID, runID string) (map[int64]struct{}, error)

	// Scraper support methods

	// FindMediaBySystemAndPath returns the Media row matching systemDBID and path,
	// or nil, nil when no row is found.
	FindMediaBySystemAndPath(ctx context.Context, systemDBID int64, path string) (*Media, error)
	FindMediaBySystemAndPaths(ctx context.Context, systemDBID int64, paths []string) (map[string]Media, error)
	// FindMediaPathIgnoringCase returns the indexed spelling of the one
	// present media path that equals path when case is ignored, within
	// systemDBID or in any system when it is zero. found is false when no
	// path or more than one matches.
	FindMediaPathIgnoringCase(
		ctx context.Context, systemDBID int64, path string,
	) (spelled string, found bool, err error)
	// FindMediaPathByPrefix returns the one present media path that starts
	// with prefix. found is false when no path or more than one does.
	FindMediaPathByPrefix(ctx context.Context, prefix string) (path string, found bool, err error)
	// FindMediaIDsByPaths returns the system ID, path, media DBID, and title DBID
	// of every Media row whose Path is in paths, in one query across all systems.
	FindMediaIDsByPaths(ctx context.Context, paths []string) ([]MediaPathID, error)
	// FindSingleContainerLaunchMedia returns the one logical launch target in the
	// direct contents of containerPath for systemDBID, or nil, nil when the
	// container is empty, nested-only, or ambiguous.
	FindSingleContainerLaunchMedia(ctx context.Context, systemDBID int64, containerPath string) (*Media, error)
	// FindSingleContainerLaunchMediaBySystemID is FindSingleContainerLaunchMedia
	// keyed by system ID, for callers that address a system by name rather than
	// by row.
	FindSingleContainerLaunchMediaBySystemID(ctx context.Context, systemID, containerPath string) (*Media, error)
	// ResolveSingletonContainerAliases resolves the given candidate child
	// directories for systemDBID in a single batch query, returning one
	// SingletonContainerAlias per candidate that collapses to a single launch
	// target. Candidates with nested subdirs (recursive FileCount exceeding
	// their direct media rows) or ambiguous contents are omitted.
	// ZapScriptTags are populated via in-memory disambiguation (same approach
	// as the search path) and will be empty for unambiguous titles.
	ResolveSingletonContainerAliases(
		ctx context.Context, systemDBID int64, candidates []SingletonAliasCandidate,
	) ([]SingletonContainerAlias, error)
	// FindDiscSets returns the disc images of each of dirs that is a
	// multi-disc folder for systemDBID: a folder whose direct media are all
	// disc images of one title, with no media in folders below it. The map is
	// keyed by the folder with a trailing slash and holds its discs in path
	// order. Folders that are not disc sets are absent.
	FindDiscSets(ctx context.Context, systemDBID int64, dirs []string) (map[string][]Media, error)
	// FindSystemDiscSets is FindDiscSets for a system named by its ID. It
	// remembers each folder's answer until the media database changes, for
	// callers that ask about every page they list.
	FindSystemDiscSets(ctx context.Context, systemID string, dirs []string) (map[string][]Media, error)
	// MatchMediaTagFilters returns which of mediaDBIDs satisfy filters, read
	// the way search and browse filter media.
	MatchMediaTagFilters(
		ctx context.Context, mediaDBIDs []int64, filters []zapscript.TagFilter,
	) (map[int64]struct{}, error)
	// AttachSearchTags reads the tags and disambiguating tags of results
	// read with SearchFilters.SkipTags, as a search would have attached them.
	AttachSearchTags(ctx context.Context, results []SearchResultWithCursor) error
	// AttachSearchTagsOfTypes reads only the given tag types into results
	// read with SearchFilters.SkipTags, for a caller that compares rows by a
	// few types and shows none of them. ZapScriptTags are left unset.
	AttachSearchTagsOfTypes(ctx context.Context, results []SearchResultWithCursor, types []string) error

	// FindMediaBySystemAndPathFold returns the Media row matching systemDBID and
	// path using a case-insensitive path comparison, or nil, nil when no row is
	// found. Intended for scrapers where the incoming path casing may differ from
	// what the indexer recorded (e.g. Windows filesystem with mixed-case system
	// directory names).
	FindMediaBySystemAndPathFold(ctx context.Context, systemDBID int64, path string) (*Media, error)

	// FindMediaBySystemAndPathSuffix returns all Media rows for the given system
	// whose Path ends with "/" + filename. Used when companion XML child paths are
	// root-relative (./file.rom) and the indexed path may be in any subdirectory.
	FindMediaBySystemAndPathSuffix(ctx context.Context, systemDBID int64, filename string) ([]Media, error)

	// MediaHasTag returns true when the Media row has a tag whose full string
	// (type:value) equals tagValue.
	MediaHasTag(ctx context.Context, mediaDBID int64, tagValue string) (bool, error)

	// GetTitlesByDBIDs returns the given MediaTitles rows, for a scraper that
	// has streamed a system's media and needs only the titles it kept.
	GetTitlesByDBIDs(ctx context.Context, titleDBIDs []int64) ([]TitleWithSystem, error)

	// LibraryRevision returns a counter that moves whenever indexing changes
	// one system's titles, media rows or their tags, and never otherwise. A
	// scraper compares it to tell whether a system holds anything it has not
	// already considered. It is one keyed read, whatever the system's size.
	LibraryRevision(ctx context.Context, systemID string) (int64, error)
	// GetScrapeFingerprint returns the fingerprint a scraper stored for a
	// system when it last completed it, or "" when it has stored none.
	GetScrapeFingerprint(ctx context.Context, scraperID, systemID string) (string, error)
	// SetScrapeFingerprint records the state a scraper completed a system in.
	SetScrapeFingerprint(ctx context.Context, scraperID, systemID, fingerprint string) error
	// TouchLastGenerated records that an index completed without changing
	// the library, moving only the timestamp.
	TouchLastGenerated() error
	// IndexCachesMissing names the first thing an index that changed nothing
	// would still have to rebuild at its end, or "" when there is nothing.
	IndexCachesMissing(ctx context.Context) string
	// ScanMarker returns the record the scanner stored for a system when it
	// last reconciled it, or "" when it has stored none.
	ScanMarker(ctx context.Context, systemID string) (string, error)
	// SetScanMarker records what the scanner reconciled a system from, inside
	// the open indexing transaction. An empty marker forgets the record.
	SetScanMarker(ctx context.Context, systemID, marker string) error
	// ScanGameIDMisses returns the scanner's record of a system's disc images
	// that carry no game ID, or "" when it has stored none.
	ScanGameIDMisses(ctx context.Context, systemID string) (string, error)
	// SetScanGameIDMisses stores that record inside the open indexing
	// transaction. An empty record forgets it.
	SetScanGameIDMisses(ctx context.Context, systemID, record string) error

	// GetScrapedMediaIDs returns media DBIDs in a system already marked as scraped
	// by scraperID.
	GetScrapedMediaIDs(ctx context.Context, scraperID string, systemDBID int64) (map[int64]struct{}, error)

	// GetScrapeRunMediaIDs returns media DBIDs in a system completed during a
	// specific scraper run.
	GetScrapeRunMediaIDs(ctx context.Context, scraperID, runID string, systemDBID int64) (map[int64]struct{}, error)

	// ClearScrapeRunMarkers removes per-run completion markers after a scraper
	// operation reaches a terminal state.
	ClearScrapeRunMarkers(ctx context.Context, scraperID, runID string) error

	// UpsertMediaTags writes tags to MediaTags for a specific Media row.
	// Exclusive types (TagTypes.IsExclusive=1) delete existing tags of that type
	// for the entity before inserting; additive types use INSERT OR IGNORE.
	UpsertMediaTags(ctx context.Context, mediaDBID int64, tags []TagInfo) error

	// UpsertMediaTitleTags writes tags to MediaTitleTags for a specific MediaTitle row.
	// Exclusive/additive behaviour is identical to UpsertMediaTags.
	UpsertMediaTitleTags(ctx context.Context, mediaTitleDBID int64, tags []TagInfo) error

	// RecomputeTitleDisambiguation recomputes the stored disambiguating tag types
	// for the given MediaTitle DBIDs. Called after writes that change a title's
	// media or tags so reads can rely on the stored, title-global value.
	RecomputeTitleDisambiguation(ctx context.Context, titleDBIDs []int64) error

	// RecomputeSystemDisambiguation recomputes the stored disambiguating tag types
	// for every MediaTitle belonging to the given system DBIDs. Used at index time.
	RecomputeSystemDisambiguation(ctx context.Context, systemDBIDs []int64) error

	// UpsertMediaTitleProperties upserts properties into MediaTitleProperties.
	// Conflicts on (MediaTitleDBID, TypeTagDBID) update data columns; DBID is preserved.
	UpsertMediaTitleProperties(ctx context.Context, mediaTitleDBID int64, props []MediaProperty) error

	// UpsertMediaProperties upserts properties into MediaProperties.
	// Conflicts on (MediaDBID, TypeTagDBID) update data columns; DBID is preserved.
	UpsertMediaProperties(ctx context.Context, mediaDBID int64, props []MediaProperty) error

	// ReplaceDirectoryProperties atomically replaces the complete file-backed
	// property snapshot for one system. It reports whether stored rows changed.
	ReplaceDirectoryProperties(ctx context.Context, systemDBID int64, props []DirectoryProperty) (bool, error)
	// GetDirectoryProperties returns properties for one canonical directory path.
	GetDirectoryProperties(ctx context.Context, systemDBID int64, path string) ([]MediaProperty, error)

	// ApplyScrapeResult atomically writes all scraper metadata for a Media row and
	// writes the sentinel tag last.
	ApplyScrapeResult(ctx context.Context, mediaDBID, mediaTitleDBID int64, write *ScrapeWrite) error

	// ConsumeScrapeImageChanges returns and clears systems with materially changed
	// image properties. all is true when tracking could not resolve a safe targeted
	// set and callers must conservatively invalidate the full cache.
	ConsumeScrapeImageChanges() (systems []string, all bool)

	// RefreshScrapeTagCache rebuilds the tag caches for systems whose tags
	// changed in committed scrape writes. It is a no-op when nothing changed.
	RefreshScrapeTagCache(ctx context.Context) error

	// MarkScrapeTagCacheStale records systems whose tags changed in scrape
	// writes that were not tracked, so the next RefreshScrapeTagCache rebuilds
	// them. An empty list marks every system.
	MarkScrapeTagCacheStale(systemIDs []string)

	// FindMediaTitlesWithoutSentinel returns MediaTitle rows for the given system
	// that have no Media row with the given sentinel tag value.
	FindMediaTitlesWithoutSentinel(ctx context.Context, systemDBID int64, sentinelTag string) ([]MediaTitle, error)
	// ForEachMediaTitleWithoutSentinel streams FindMediaTitlesWithoutSentinel's
	// rows under the same rules as ForEachMediaBySystemID.
	ForEachMediaTitleWithoutSentinel(
		ctx context.Context, systemDBID int64, sentinelTag string, fn func(*MediaTitle) error,
	) error

	// FindMediaTitleByDBID returns the MediaTitle with the given DBID,
	// or nil, nil when no row is found.
	FindMediaTitleByDBID(ctx context.Context, dbid int64) (*MediaTitle, error)

	// FindMediaTitleBySystemAndSlug returns the MediaTitle matching systemDBID and
	// slug, or nil, nil when no row is found.
	FindMediaTitleBySystemAndSlug(ctx context.Context, systemDBID int64, slug string) (*MediaTitle, error)

	// GetMediaTitleProperties returns all properties for a MediaTitle row,
	// with TypeTagDBID resolved to the tag value string. Binary blobs are capped
	// at MaxMediaPropertyBinaryBytes; larger blobs populate BlobSize but not Binary.
	GetMediaTitleProperties(ctx context.Context, mediaTitleDBID int64) ([]MediaProperty, error)
	GetMediaTitlePropertiesByMediaTitleDBIDs(
		ctx context.Context, mediaTitleDBIDs []int64,
	) (map[int64][]MediaProperty, error)
	GetMediaTitlePropertyMetadata(ctx context.Context, mediaTitleDBID int64) ([]MediaProperty, error)
	GetMediaTitlePropertyMetadataByMediaTitleDBIDs(
		ctx context.Context, mediaTitleDBIDs []int64,
	) (map[int64][]MediaProperty, error)

	// GetMediaProperties returns all properties for a Media row,
	// with TypeTagDBID resolved to the tag value string. Binary blobs are capped
	// at MaxMediaPropertyBinaryBytes; larger blobs populate BlobSize but not Binary.
	GetMediaProperties(ctx context.Context, mediaDBID int64) ([]MediaProperty, error)
	GetMediaPropertiesByMediaDBIDs(ctx context.Context, mediaDBIDs []int64) (map[int64][]MediaProperty, error)
	GetMediaPropertyMetadata(ctx context.Context, mediaDBID int64) ([]MediaProperty, error)
	GetMediaPropertyMetadataByMediaDBIDs(ctx context.Context, mediaDBIDs []int64) (map[int64][]MediaProperty, error)

	// DeleteMediaTitleProperty removes a single property row from MediaTitleProperties
	// identified by (mediaTitleDBID, typeTagDBID). A no-op if the row does not exist.
	DeleteMediaTitleProperty(ctx context.Context, mediaTitleDBID int64, typeTagDBID int64) error

	// DeleteMediaProperty removes a single property row from MediaProperties
	// identified by (mediaDBID, typeTagDBID). A no-op if the row does not exist.
	DeleteMediaProperty(ctx context.Context, mediaDBID int64, typeTagDBID int64) error

	// GetMediaWithTitleAndSystem fetches a Media record together with its parent
	// MediaTitle and System via a single JOIN query. Returns nil, nil when no
	// Media row with the given DBID exists. IsMissing is NOT filtered — metadata
	// remains accessible for missing files.
	GetMediaWithTitleAndSystem(ctx context.Context, mediaDBID int64) (*MediaFullRow, error)
	GetMediaWithTitleAndSystemByIDs(ctx context.Context, mediaDBIDs []int64) (map[int64]MediaFullRow, error)

	// GetMediaTagsByMediaDBID returns the file-level tags (MediaTags) for a
	// single Media row. Does not include title-level tags.
	GetMediaTagsByMediaDBID(ctx context.Context, mediaDBID int64) ([]TagInfo, error)
	GetMediaTagsByMediaDBIDs(ctx context.Context, mediaDBIDs []int64) (map[int64][]TagInfo, error)

	// GetMediaTitleTagsByMediaTitleDBID returns the title-level tags
	// (MediaTitleTags) for a single MediaTitle row.
	GetMediaTitleTagsByMediaTitleDBID(ctx context.Context, mediaTitleDBID int64) ([]TagInfo, error)
	GetMediaTitleTagsByMediaTitleDBIDs(ctx context.Context, mediaTitleDBIDs []int64) (map[int64][]TagInfo, error)

	// GetMediaTagsByMediaRefs returns the merged file-level (MediaTags) and
	// title-level (MediaTitleTags) tags for each referenced media row, keyed
	// by MediaDBID. This is the same tag view media.search attaches to
	// results, unlike GetMediaTagsByMediaDBIDs which is file-level only.
	// Tags are deduplicated by (type, tag) and sorted by type then tag.
	// Untagged media have no map entry. Refs with MediaDBID <= 0 are ignored.
	// The lookup is batched internally under the SQLite parameter limit.
	GetMediaTagsByMediaRefs(ctx context.Context, refs []MediaRef) (map[int64][]TagInfo, error)

	// UpsertMediaBlob inserts a blob into MediaBlobs when no row with the same
	// SHA-256 hash of framed content type and bytes already exists, then returns its DBID.
	// Hash computation is performed internally; callers supply only contentType and raw data.
	UpsertMediaBlob(ctx context.Context, contentType string, data []byte) (int64, error)

	// GetMediaBlob returns the MediaBlob row for the given DBID,
	// or nil, nil when not found.
	GetMediaBlob(ctx context.Context, blobDBID int64) (*MediaBlob, error)
	GetMediaBlobDataCapped(ctx context.Context, blobDBID int64, maxBytes int64) ([]byte, string, error)

	// PruneOrphanedBlobs deletes MediaBlobs rows that are not referenced by
	// any MediaTitleProperties or MediaProperties row. Returns the count of
	// rows deleted. Safe to call from CleanMediaOrphans.
	PruneOrphanedBlobs(ctx context.Context) (int64, error)
}

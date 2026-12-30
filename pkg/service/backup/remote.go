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

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/httpretry"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	inboxservice "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Remote snapshot types accepted by the server for Core-initiated commits.
const (
	RemoteBackupTypeManual    = "manual"
	RemoteBackupTypeScheduled = "scheduled"
)

const (
	// remoteSchemaVersion is the newest manifest compatibility version Core
	// can restore. Bump it whenever a change makes older Cores unable to
	// apply a restored backup (e.g. a breaking user.db schema change):
	// restore refuses snapshots with a newer version. Commits use the oldest
	// version that describes the snapshot, see remoteCommitSchemaVersion.
	remoteSchemaVersion = remoteSchemaVersionParts
	// remoteSchemaVersionWhole is a snapshot of whole-file entries only.
	remoteSchemaVersionWhole = 1
	// remoteSchemaVersionParts is a snapshot with at least one chunked
	// entry, which a Core older than chunked uploads cannot assemble.
	remoteSchemaVersionParts    = 2
	remoteCheckBatchSize        = 10000
	remotePackTargetBytes       = 8 << 20
	remoteMaxPackBytes          = 64 << 20
	remotePackFooterTrailerSize = 4

	// remoteEmptyContentSHA256 is the sha256 of zero bytes. Empty files stay
	// in the manifest but are never packed or downloaded: the server treats
	// the empty object as always-present and Core synthesizes it on restore.
	remoteEmptyContentSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

	// remoteRequestTimeout bounds JSON API calls. Byte transfers (pack
	// uploads, object downloads) scale on top of it via remoteTransferTimeout
	// so a 64 MiB pack on a slow uplink is not killed at the base timeout.
	remoteRequestTimeout        = 60 * time.Second
	remoteTransferBytesPerSec   = 128 << 10
	remoteManifestResponseLimit = 64 << 20
	// remoteAvailabilityTTL caches a confirmed-available subscription check.
	// Any other result (unavailable, unknown) is rechecked on the shorter
	// retry TTL so a user who just subscribed or fixed connectivity is not
	// stuck behind a stale negative result.
	remoteAvailabilityTTL      = 1 * time.Hour
	remoteAvailabilityRetryTTL = 5 * time.Minute
	// remoteProtectionRefreshTimeout bounds the device check after a
	// successful backup; the backup has already succeeded either way.
	remoteProtectionRefreshTimeout = 15 * time.Second

	// Rate-limited (429) responses are waited out and retried instead of
	// failing the whole operation. The wait honors the server's Retry-After
	// clamped to [min, max]; the default applies when no header is sent.
	remoteRateLimitMaxAttempts = 10
	remoteRateLimitMinWait     = 5 * time.Second
	remoteRateLimitDefaultWait = 15 * time.Second
	remoteRateLimitMaxWait     = 2 * time.Minute
)

// Remote backup conditions that come from the account, the server or the
// backup itself rather than from a fault in Core.
var (
	// ErrRemoteNotAvailable reports that the account has no remote backup.
	ErrRemoteNotAvailable = errors.New("remote backup is not available for this account")
	// ErrRemoteQuotaExceeded reports that the account's storage is full.
	ErrRemoteQuotaExceeded = errors.New("remote backup quota exceeded")
	// ErrRemoteUnlinked reports that the device holds no usable online
	// credential.
	ErrRemoteUnlinked = errors.New("remote backup is unlinked")
	// ErrRemoteRateLimited reports that the server kept refusing for rate.
	ErrRemoteRateLimited = errors.New("remote backup rate limited")
	// ErrRemoteNewerSchema reports a backup written by a newer Core than
	// this one.
	ErrRemoteNewerSchema = errors.New("backup requires a newer Core version")
)

var (
	errRemoteIntegrityRetry = errors.New("remote backup integrity mismatch")
	errRemoteMissingObjects = errors.New("remote backup snapshot references missing objects")
	// errRemotePayloadTooLarge and errRemoteBackupTooLarge keep the text these
	// codes have always logged with.
	errRemotePayloadTooLarge = errors.New("remote backup payload too large")
	errRemoteBackupTooLarge  = errors.New("remote backup has too many files")

	// ErrRemoteObjectNotFound reports that the server holds no live copy of a
	// requested content hash, for example because no uploaded snapshot
	// references it and it was garbage-collected.
	ErrRemoteObjectNotFound = errors.New("remote backup object not found")
)

// IsRemoteUnlinkedError reports expected inactivity when no usable online
// credential exists. Background schedulers use this to avoid warning on
// devices that have intentionally never linked or have since unlinked.
func IsRemoteUnlinkedError(err error) bool {
	return errors.Is(err, ErrRemoteUnlinked)
}

// RemoteRunInfo describes one completed remote backup run.
//
//nolint:govet // JSON response shape is grouped for API readability.
type RemoteRunInfo struct {
	Backup            RemoteBackupInfo                 `json:"backup"`
	Categories        map[string]remoteCategorySummary `json:"categories"`
	Warnings          []models.BackupWarning           `json:"warnings,omitempty"`
	UploadedFiles     int                              `json:"uploadedFiles"`
	DedupedFiles      int                              `json:"dedupedFiles"`
	SkippedFiles      int                              `json:"skippedFiles,omitempty"`
	UploadedPacks     int                              `json:"uploadedPacks"`
	UploadedBytes     int64                            `json:"uploadedBytes"`
	StorageUsedBytes  int64                            `json:"storageUsedBytes,omitempty"`
	StorageQuotaBytes int64                            `json:"storageQuotaBytes,omitempty"`
	// NoChanges marks a run whose manifest matched the server's existing
	// snapshot: the run succeeded and the content is verified stored, but
	// nothing new was uploaded and no new snapshot record was created.
	NoChanges bool `json:"noChanges,omitempty"`
}

// RemoteRestoreInfo describes one completed remote restore.
//
//nolint:govet // JSON response shape is grouped for API readability.
type RemoteRestoreInfo struct {
	PreRestoreBackup *Info `json:"preRestoreBackup,omitempty"`
	// LibrarySync is the side account-owned library data settles in favor
	// of, so a client can tell its choice was understood.
	LibrarySync  string           `json:"librarySync"`
	RestoredFrom RemoteBackupInfo `json:"restoredFrom"`
}

// RemoteListInfo contains remote backups and quota usage.
//
//nolint:govet // JSON response shape is grouped for API readability.
type RemoteListInfo struct {
	Items             []RemoteBackupInfo `json:"items"`
	StorageUsedBytes  int64              `json:"storageUsedBytes"`
	StorageQuotaBytes int64              `json:"storageQuotaBytes"`
}

// RemoteBackupInfo is remote snapshot metadata returned to Core clients.
//
//nolint:govet // JSON response shape is grouped for API readability.
type RemoteBackupInfo struct {
	CoreVersion   *string                          `json:"coreVersion,omitempty"`
	Platform      *string                          `json:"platform,omitempty"`
	VerifiedAt    *time.Time                       `json:"verifiedAt,omitempty"`
	RestoredAt    *time.Time                       `json:"restoredAt,omitempty"`
	SourceDevice  *RemoteBackupSourceDevice        `json:"sourceDevice,omitempty"`
	Categories    map[string]remoteCategorySummary `json:"categories"`
	ManifestHash  string                           `json:"manifestHash"`
	BackupType    string                           `json:"backupType"`
	CreatedAt     time.Time                        `json:"createdAt"`
	Manifest      json.RawMessage                  `json:"manifest,omitempty"`
	ID            string                           `json:"id"`
	SchemaVersion int                              `json:"schemaVersion"`
	SizeBytes     int64                            `json:"sizeBytes"`
	// Incompatible marks snapshots committed with a newer schema version
	// than this Core supports: they list fine but refuse to restore.
	Incompatible bool `json:"incompatible,omitempty"`
	// LibrarySync is how much the account's library changed since the
	// snapshot was taken. Set only when a snapshot is inspected.
	LibrarySync *LibrarySyncPreview `json:"librarySync,omitempty"`
	// syncedState and syncedDecks are the library position recorded with
	// the snapshot, kept for previewing a restore of it.
	syncedState *int64
	syncedDecks *int64
}

// RemoteBackupSourceDevice identifies the account device that created a
// snapshot. Current is relative to the device requesting the catalog.
type RemoteBackupSourceDevice struct {
	Platform *string `json:"platform,omitempty"`
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Linked   bool    `json:"linked"`
	Current  bool    `json:"current"`
}

type remoteCategorySummary struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// remoteManifestFormat is the canonical manifest format identifier shared
// with the server.
const remoteManifestFormat = "cas-v1"

// remoteManifestEntry is one file of a snapshot. SHA256 and Size always
// describe the whole file; Parts, when present, are the objects the file is
// stored as, in order. The field order is the wire order the server hashes
// the canonical manifest in.
//
//nolint:govet // JSON field order is part of the manifest hash contract.
type remoteManifestEntry struct {
	Path   string               `json:"path"`
	SHA256 string               `json:"sha256"`
	Size   int64                `json:"size"`
	Parts  []remoteManifestPart `json:"parts,omitempty"`
}

//nolint:govet // JSON wire shape is grouped for readability.
type remoteManifest struct {
	Format     string                           `json:"format"`
	Categories map[string][]remoteManifestEntry `json:"categories"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remoteSnapshotRequest struct {
	CoreVersion *string `json:"core_version,omitempty"`
	// LibraryStateSince and LibraryDecksSince record how far this device
	// had read the account's library. An endpoint that does not keep them
	// ignores them.
	LibraryStateSince *int64                           `json:"library_state_since,omitempty"`
	LibraryDecksSince *int64                           `json:"library_decks_since,omitempty"`
	Categories        map[string][]remoteManifestEntry `json:"categories"`
	BackupType        string                           `json:"backup_type"`
	SchemaVersion     int                              `json:"schema_version"`
}

type remoteCheckRequest struct {
	Hashes []string `json:"hashes"`
}

type remoteCheckResponse struct {
	Missing []string `json:"missing"`
}

type remoteLocateRequest struct {
	Hashes []string `json:"hashes"`
}

//nolint:tagliatelle // Remote API contract uses snake_case JSON fields.
type remotePackObjectRef struct {
	Hash   string `json:"hash"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remotePackObjects struct {
	PackHash  string                `json:"pack_hash"`
	SizeBytes int64                 `json:"size_bytes"`
	Objects   []remotePackObjectRef `json:"objects"`
}

// remoteLocateResponse maps requested content hashes to the live packs
// holding their bytes; Missing lists hashes with no live object.
type remoteLocateResponse struct {
	Packs   []remotePackObjects `json:"packs"`
	Missing []string            `json:"missing"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remoteListResponse struct {
	Items             []remoteBackupResponse `json:"items"`
	StorageUsedBytes  int64                  `json:"storage_used_bytes"`
	StorageQuotaBytes int64                  `json:"storage_quota_bytes"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remoteBackupResponse struct {
	CoreVersion  *string                          `json:"core_version,omitempty"`
	Platform     *string                          `json:"platform,omitempty"`
	VerifiedAt   *time.Time                       `json:"verified_at,omitempty"`
	RestoredAt   *time.Time                       `json:"restored_at,omitempty"`
	SourceDevice *remoteBackupSourceDevice        `json:"source_device,omitempty"`
	Categories   map[string]remoteCategorySummary `json:"categories"`
	Manifest     json.RawMessage                  `json:"manifest,omitempty"`
	ManifestHash string                           `json:"manifest_hash"`
	// ManifestRootHash identifies the committed file set as the base of a
	// later delta commit. Servers without delta commits omit it.
	ManifestRootHash string `json:"manifest_root_hash,omitempty"`
	// LibraryStateSince and LibraryDecksSince are the library position the
	// committing device recorded. Absent from endpoints that do not keep it.
	LibraryStateSince *int64    `json:"library_state_since,omitempty"`
	LibraryDecksSince *int64    `json:"library_decks_since,omitempty"`
	BackupType        string    `json:"backup_type"`
	CreatedAt         time.Time `json:"created_at"`
	ID                string    `json:"id"`
	SchemaVersion     int       `json:"schema_version"`
	SizeBytes         int64     `json:"size_bytes"`
	// Deduplicated is set on commit responses whose manifest matched this
	// existing snapshot: the run succeeded with no changes to store.
	Deduplicated bool `json:"deduplicated,omitempty"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remoteBackupSourceDevice struct {
	Platform *string `json:"platform,omitempty"`
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Linked   bool    `json:"linked"`
	Current  bool    `json:"current"`
}

//nolint:tagliatelle // Remote API contract uses snake_case JSON fields.
type remoteRestoreCompleteRequest struct {
	RestoreID string `json:"restore_id"`
}

//nolint:tagliatelle // Remote API contract uses snake_case JSON fields.
type remotePackResponse struct {
	CreatedAt   time.Time `json:"created_at"`
	PackHash    string    `json:"pack_hash"`
	SizeBytes   int64     `json:"size_bytes"`
	ObjectCount int       `json:"object_count"`
}

//nolint:tagliatelle,govet // Remote API contract uses snake_case JSON fields.
type remoteDeviceMeResponse struct {
	Name     string    `json:"name"`
	LinkedAt time.Time `json:"linked_at"`
	ID       string    `json:"id"`
	// Features lists the account features the Online service reports for
	// this device. Names are opaque to Core; older servers omit the field.
	Features []string `json:"features"`
	// BackupProtection and LastBackupAttempt are the service's view of this
	// device's backups. Older servers omit them.
	BackupProtection  *protectionStatus `json:"backup_protection"`
	LastBackupAttempt *attemptReport    `json:"last_backup_attempt"`
	// BackupCapabilities lists optional backup protocol features the server
	// accepts from this device. Older servers omit it.
	BackupCapabilities []string `json:"backup_capabilities"`
	BackupActive       bool     `json:"backup_active"`
}

// remoteBackupCapabilityObjectParts is the server capability for manifest
// entries stored as parts.
const remoteBackupCapabilityObjectParts = "object_parts"

func (r *remoteDeviceMeResponse) supportsObjectParts() bool {
	return slices.Contains(r.BackupCapabilities, remoteBackupCapabilityObjectParts)
}

// allowsCloudBackup reports whether the account may upload remote backups:
// the cloud_backup feature, or backup_active from a server that does not
// list features.
func (r *remoteDeviceMeResponse) allowsCloudBackup() bool {
	if r.Features == nil {
		return r.BackupActive
	}
	return slices.Contains(r.Features, models.OnlineFeatureCloudBackup)
}

// reportedFeatures returns the features to record for the account. A server
// that does not list features still grants cloud backup through
// backup_active, so online.status agrees with allowsCloudBackup.
func (r *remoteDeviceMeResponse) reportedFeatures() []string {
	if r.Features == nil && r.BackupActive {
		return []string{models.OnlineFeatureCloudBackup}
	}
	return r.Features
}

// normalizeFeatures returns a sorted, deduplicated copy of names without
// empty entries. It never returns nil.
func normalizeFeatures(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type remoteAPIErrorBody struct {
	// Fields names the request fields a validation error refused, keyed as
	// the server renders them (e.g. "Sessions[3].MediaName"). Without it a
	// rejected batch reports only "Request validation failed", which cannot
	// be acted on.
	Fields  map[string]string `json:"fields,omitempty"`
	Code    string            `json:"code"`
	Message string            `json:"message"`
}

type remoteAPIError struct {
	Error remoteAPIErrorBody `json:"error"`
}

type packFooterEntry struct {
	Hash   string `json:"hash"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
}

// uploadResult summarizes one upload pass: how many packs and bytes went
// over the wire, and which files were skipped as unstorable.
type uploadResult struct {
	// skipped could not be stored at all: a single file too large for one
	// pack. quotaSkipped could have been stored but did not fit in what is
	// left of the account's quota, so it is worth retrying on a later run.
	skipped       []FileRef
	quotaSkipped  []FileRef
	quotaRemains  int64
	packs         int
	bytesUploaded int64
}

type plannedRemotePack struct {
	objects []remoteObject
	size    int64
}

// remoteObject is one stored object of a file: the whole file, or one of its
// parts. offset is where the object starts in the file.
type remoteObject struct {
	hash   string
	file   FileRef
	size   int64
	offset int64
}

// remoteFileObjects returns the objects file is stored as, in file order.
func remoteFileObjects(file *FileRef) []remoteObject {
	if len(file.Parts) == 0 {
		return []remoteObject{{file: *file, hash: file.SHA256, size: file.Size}}
	}
	objects := make([]remoteObject, 0, len(file.Parts))
	var offset int64
	for _, part := range file.Parts {
		objects = append(objects, remoteObject{file: *file, hash: part.SHA256, size: part.Size, offset: offset})
		offset += part.Size
	}
	return objects
}

// remoteObjectHashes returns the sorted, unique hashes of every object files
// are stored as. These, not the whole-file hashes of chunked files, are what
// the server checks, packs and serves.
func remoteObjectHashes(files []FileRef) []string {
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	add := func(hash string) {
		if _, ok := seen[hash]; ok {
			return
		}
		seen[hash] = struct{}{}
		out = append(out, hash)
	}
	for i := range files {
		if len(files[i].Parts) == 0 {
			add(files[i].SHA256)
			continue
		}
		for _, part := range files[i].Parts {
			add(part.SHA256)
		}
	}
	sort.Strings(out)
	return out
}

// remoteFilesWithObjects returns the files that are stored as at least one
// of objects.
func remoteFilesWithObjects(files []FileRef, objects []remoteObject) []FileRef {
	hashes := make(map[string]struct{}, len(objects))
	for i := range objects {
		hashes[objects[i].hash] = struct{}{}
	}
	var out []FileRef
	for i := range files {
		objects := remoteFileObjects(&files[i])
		for j := range objects {
			if _, ok := hashes[objects[j].hash]; ok {
				out = append(out, files[i])
				break
			}
		}
	}
	return out
}

// remoteFileHasMissingObject reports whether any object of file is in
// missing.
func remoteFileHasMissingObject(file *FileRef, missing map[string]struct{}) bool {
	if len(file.Parts) == 0 {
		_, ok := missing[file.SHA256]
		return ok
	}
	for _, part := range file.Parts {
		if _, ok := missing[part.SHA256]; ok {
			return true
		}
	}
	return false
}

type remotePackPlan struct {
	packs       []plannedRemotePack
	skipped     []FileRef
	uploadBytes int64
}

// remoteRateLimitedError is a 429 from the backup server. retryAfter is the
// server-requested wait (zero when the header is absent). errors.Is matches
// the ErrRemoteRateLimited sentinel.
type remoteRateLimitedError struct {
	retryAfter time.Duration
}

// rateLimitWaits bounds how long a rate-limited request waits before a
// retry. Carried per client so tests can shrink the waits.
type rateLimitWaits struct {
	minWait     time.Duration
	defaultWait time.Duration
	maxWait     time.Duration
}

type remoteClient struct {
	httpClient     *http.Client
	onUnauthorized func()
	baseURL        string
	bearer         string
	platform       string
	retryWaits     rateLimitWaits
}

func (m *Manager) RunRemote(ctx context.Context, backupType string) (RemoteRunInfo, error) {
	if backupType != RemoteBackupTypeManual && backupType != RemoteBackupTypeScheduled {
		return RemoteRunInfo{}, fmt.Errorf("invalid remote backup type: %s", backupType)
	}
	lease, err := m.begin(ctx, OperationRemoteUpload, OperationWrite)
	if err != nil {
		return RemoteRunInfo{}, err
	}
	defer lease.Release()
	ctx = lease.Context()

	started := time.Now().UTC()
	if statusErr := m.writeRemoteStatus(&statusEntry{
		LastRunAt: formatTime(started), LastStatus: StatusRunning, RunType: backupType,
	}); statusErr != nil {
		log.Warn().Err(statusErr).Msg("failed to persist running remote backup status")
	}

	info, err := m.createRemoteSnapshot(ctx, backupType)
	if errors.Is(err, errRemoteIntegrityRetry) {
		// A file changed between hashing and packing (e.g. a save written
		// mid-run). Re-collect and re-hash everything once; the second pass
		// sees the settled bytes.
		log.Warn().Msg("remote backup integrity mismatch, re-reading files and retrying once")
		info, err = m.createRemoteSnapshot(ctx, backupType)
	}
	if err != nil {
		failed := &statusEntry{
			LastRunAt:  formatTime(started),
			LastStatus: StatusFailed,
			LastError:  safeStatusError(err),
		}
		if errors.Is(err, ErrRemoteUnlinked) {
			failed.Unlinked = true
		}
		if statusErr := m.writeRemoteStatus(failed); statusErr != nil {
			log.Warn().Err(statusErr).Msg("failed to persist failed remote backup status")
		}
		// The status keeps only a safe summary; the cause is only ever here.
		level := zerolog.WarnLevel
		if errors.Is(err, context.Canceled) {
			level = zerolog.DebugLevel
		}
		log.WithLevel(level).Err(err).Msg("remote backup run failed")
		m.notifyRemoteFailure(err)
		return RemoteRunInfo{}, err
	}
	lastStatus := StatusSuccess
	if len(info.Warnings) > 0 || info.SkippedFiles > 0 {
		lastStatus = StatusPartial
	}
	// LastSuccessAt is the run's own completion time, never the snapshot
	// record's CreatedAt: a deduplicated run returns the existing snapshot
	// with its original timestamp, and stamping that here would make a
	// healthy daily schedule look like it stopped on the last content
	// change (and eventually trip the false stale-backup notice).
	if statusErr := m.writeRemoteStatus(&statusEntry{
		LastRunAt:             formatTime(started),
		LastSuccessAt:         formatTime(time.Now().UTC()),
		LastSnapshotCreatedAt: formatTime(info.Backup.CreatedAt),
		LastRunNoChanges:      info.NoChanges,
		LastStatus:            lastStatus,
		LastBackupSize:        info.Backup.SizeBytes,
		Categories:            remoteCategoriesToStatus(info.Categories),
		Warnings:              info.Warnings,
		SkippedFiles:          len(info.Warnings) + info.SkippedFiles,
	}); statusErr != nil {
		log.Warn().Err(statusErr).Msg("failed to persist successful remote backup status")
	}
	// The service now holds a newer snapshot than any queued failure, so the
	// report is moot, and its protection answer has changed: refresh it so a
	// cleared failure does not keep showing.
	m.clearPendingAttempt(nil)
	refreshCtx, cancel := context.WithTimeout(ctx, remoteProtectionRefreshTimeout)
	defer cancel()
	if _, refreshErr := m.RefreshRemoteAvailability(refreshCtx); refreshErr != nil {
		log.Debug().Err(refreshErr).Msg("failed to refresh remote backup protection after backup")
	}
	return info, nil
}

func (m *Manager) ListRemote(ctx context.Context) (RemoteListInfo, error) {
	client, err := m.newRemoteClient()
	if err != nil {
		return RemoteListInfo{}, err
	}
	var resp remoteListResponse
	if err := client.retryRateLimited(ctx, func() error {
		resp = remoteListResponse{}
		return client.doJSON(ctx, http.MethodGet, "/v1/device/backups", nil, &resp)
	}); err != nil {
		return RemoteListInfo{}, err
	}
	items := make([]RemoteBackupInfo, 0, len(resp.Items))
	for i := range resp.Items {
		items = append(items, remoteBackupToInfo(&resp.Items[i]))
	}
	return RemoteListInfo{
		Items: items, StorageUsedBytes: resp.StorageUsedBytes, StorageQuotaBytes: resp.StorageQuotaBytes,
	}, nil
}

// RevokeRemoteLink invalidates the current device on the backup server before
// Core removes its local bearer. An already-missing or revoked credential is
// treated as success so local cleanup can finish.
func (m *Manager) RevokeRemoteLink(ctx context.Context) error {
	client, err := m.newRemoteClient()
	if errors.Is(err, ErrRemoteUnlinked) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := client.doJSON(ctx, http.MethodDelete, "/v1/device/me", nil, nil); err != nil &&
		!errors.Is(err, ErrRemoteUnlinked) {
		return err
	}
	return nil
}

func (m *Manager) RestoreRemote(ctx context.Context, id string) (RemoteRestoreInfo, error) {
	if id == "" {
		return RemoteRestoreInfo{}, errors.New("invalid remote backup id")
	}
	restoreID := uuid.NewString()
	lease, err := m.begin(ctx, OperationRemoteRestore, OperationWrite)
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	defer lease.Release()
	// See Restore: the lease context deliberately survives the caller.
	requestCtx := ctx
	ctx = lease.Context()
	finishRestore, err := m.beginRestoreGate(ctx)
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	restoreSucceeded := false
	defer func() { finishRestore(restoreSucceeded) }()
	if idleErr := m.requireRestoreIdle(); idleErr != nil {
		return RemoteRestoreInfo{}, idleErr
	}
	if recoveryErr := m.recoverRestoreLocked(ctx); recoveryErr != nil {
		return RemoteRestoreInfo{}, recoveryErr
	}
	client, err := m.newRemoteClient()
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	var resp remoteBackupResponse
	backupPath := remoteBackupPath(id)
	getErr := client.retryRateLimited(ctx, func() error {
		resp = remoteBackupResponse{}
		return client.doJSONLimit(ctx, http.MethodGet, backupPath, nil, &resp, remoteManifestResponseLimit)
	})
	if getErr != nil {
		return RemoteRestoreInfo{}, getErr
	}
	if resp.ID == "" || resp.ID != id {
		return RemoteRestoreInfo{}, fmt.Errorf(
			"remote backup response ID %q does not match requested ID %q", resp.ID, id,
		)
	}
	if resp.SchemaVersion > remoteSchemaVersion {
		return RemoteRestoreInfo{}, fmt.Errorf(
			"%w: backup schema version %d is newer than supported version %d",
			ErrRemoteNewerSchema, resp.SchemaVersion, remoteSchemaVersion,
		)
	}
	manifest, err := validateRemoteManifestResponse(&resp, m.pl.ID())
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	files := remoteManifestFiles(manifest)
	if validateErr := validateFiles(files); validateErr != nil {
		return RemoteRestoreInfo{}, validateErr
	}
	if len(files) > maxArchiveEntries-1 {
		return RemoteRestoreInfo{}, fmt.Errorf("remote backup has too many files: %d", len(files))
	}
	if _, validateErr := sumLogicalSize(files); validateErr != nil {
		return RemoteRestoreInfo{}, validateErr
	}
	for i := range files {
		file := &files[i]
		hash, decodeErr := hex.DecodeString(file.SHA256)
		if decodeErr != nil || len(hash) != sha256.Size {
			return RemoteRestoreInfo{}, fmt.Errorf("invalid remote backup SHA-256 for %s", file.RestorePath)
		}
	}
	if policyErr := m.validateManifestPolicy(&Manifest{Platform: *resp.Platform, Files: files}); policyErr != nil {
		return RemoteRestoreInfo{}, policyErr
	}

	// Download and verify every payload before touching the device: a
	// mid-restore network failure or hash mismatch must leave it unchanged.
	staged, cleanup, err := m.stageRemotePayloads(ctx, client, files)
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	defer cleanup()

	pre, err := m.createBackup(ctx, true)
	if err != nil {
		return RemoteRestoreInfo{}, fmt.Errorf("creating pre-restore backup: %w", err)
	}
	if idleErr := m.requireRestoreIdle(); idleErr != nil {
		return RemoteRestoreInfo{}, idleErr
	}
	finishPlatformRestore, err := m.preparePlatformRestore()
	if err != nil {
		return RemoteRestoreInfo{}, err
	}
	if err = m.applyRestore(ctx, &Manifest{Files: files}, func(file FileRef) (io.ReadCloser, error) {
		return staged.open(file.SHA256, file.Size)
	}); err != nil {
		return RemoteRestoreInfo{}, errors.Join(err, finishPlatformRestore(false))
	}
	if finishErr := finishPlatformRestore(true); finishErr != nil {
		log.Warn().Err(finishErr).Msg("committed remote restore profile cleanup deferred until restart")
	}
	restoreCompletePath := remoteBackupPath(id) + "/restore-complete"
	complete := remoteRestoreCompleteRequest{RestoreID: restoreID}
	if err := client.doJSON(ctx, http.MethodPost, restoreCompletePath, &complete, nil); err != nil {
		log.Warn().Err(err).Str("backup_id", id).Str("restore_id", restoreID).
			Msg("failed to mark remote backup restored")
	} else {
		completed := log.Info().Str("backup_id", id).Str("restore_id", restoreID).
			Str("target_device_hint", m.cfg.DeviceID())
		if resp.SourceDevice != nil {
			completed = completed.Str("source_device_id", resp.SourceDevice.ID)
		}
		completed.Msg("remote backup restore recorded")
	}
	preInfo := pre
	restoreSucceeded = true
	m.notifyRestoreCompletedDetached(requestCtx)
	return RemoteRestoreInfo{
		PreRestoreBackup: &preInfo, RestoredFrom: remoteBackupToInfo(&resp), LibrarySync: m.LibraryRestoreMode(),
	}, nil
}

// restoreStaging holds hash-verified payloads on disk, keyed by content hash,
// so restore application never depends on an archive or network stream.
type restoreStaging struct {
	dir string
}

func (s *restoreStaging) path(hash string) string { return filepath.Join(s.dir, hash) }

func (s *restoreStaging) open(hash string, wantSize int64) (io.ReadCloser, error) {
	if hash == remoteEmptyContentSHA256 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	file, err := os.Open(s.path(hash))
	if err != nil {
		return nil, fmt.Errorf("opening staged restore payload %s: %w", hash, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("stating staged restore payload %s: %w", hash, err)
	}
	if info.Size() != wantSize {
		_ = file.Close()
		return nil, fmt.Errorf("staged restore payload size mismatch: %s", hash)
	}
	return file, nil
}

// stageRemotePayloads stages every unique non-empty object referenced by
// files into a temporary directory under the backup dir, downloading whole
// packs and slicing objects out by the server-reported offsets — one GET
// per pack rather than one per object. The returned cleanup removes the
// staging directory; it is safe to call after a partial failure.
func (m *Manager) stageRemotePayloads(
	ctx context.Context,
	client *remoteClient,
	files []FileRef,
) (*restoreStaging, func(), error) {
	if err := os.MkdirAll(m.backupDir(), 0o750); err != nil {
		return nil, nil, fmt.Errorf("creating backup directory: %w", err)
	}
	sizes, required, err := uniqueRemotePayloadSizes(files)
	if err != nil {
		return nil, nil, err
	}
	packs, err := locateRemotePacks(ctx, client, sizes)
	if err != nil {
		return nil, nil, err
	}
	// One pack sits on disk while its objects are sliced out, so downloading
	// needs headroom for the largest pack on top of the payload bytes.
	// Assembling chunked files then adds each file while the parts a later
	// file shares are still kept, so its peak is worked out step by step.
	var largestPack int64
	for i := range packs {
		largestPack = max(largestPack, packs[i].SizeBytes)
	}
	if required > math.MaxInt64-largestPack {
		return nil, nil, errors.New("remote restore staging size overflow")
	}
	assemblyPeak, err := remoteAssemblyPeakBytes(planRemoteAssembly(files), required)
	if err != nil {
		return nil, nil, err
	}
	required = max(required+largestPack, assemblyPeak)
	free, err := helpers.FreeDiskSpace(m.backupDir())
	if err != nil {
		return nil, nil, fmt.Errorf("checking remote restore staging space: %w", err)
	}
	//nolint:gosec // required is non-negative: summed from validated sizes with overflow checks.
	if uint64(required) > free {
		return nil, nil, fmt.Errorf("insufficient disk space to stage remote restore: need %d bytes", required)
	}
	dir, err := os.MkdirTemp(m.backupDir(), remoteRestoreStagingPrefix)
	if err != nil {
		return nil, nil, fmt.Errorf("creating restore staging directory: %w", err)
	}
	staging := &restoreStaging{dir: dir}
	cleanup := func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			log.Warn().Err(removeErr).Str("dir", dir).Msg("failed to remove restore staging directory")
		}
	}

	for i := range packs {
		if stageErr := client.stagePackObjects(ctx, &packs[i], staging); stageErr != nil {
			cleanup()
			return nil, nil, stageErr
		}
	}
	if assembleErr := assembleStagedParts(ctx, staging, files); assembleErr != nil {
		cleanup()
		return nil, nil, assembleErr
	}
	return staging, cleanup, nil
}

// uniqueRemotePayloadSizes maps each unique non-empty object hash to its
// size and totals the bytes restore staging needs on disk. A chunked file
// contributes its parts, not its whole hash, which is not an object.
func uniqueRemotePayloadSizes(files []FileRef) (sizes map[string]int64, required int64, err error) {
	sizes = make(map[string]int64, len(files))
	for i := range files {
		objects := remoteFileObjects(&files[i])
		for j := range objects {
			object := &objects[j]
			if object.hash == remoteEmptyContentSHA256 {
				continue
			}
			if size, ok := sizes[object.hash]; ok {
				if size != object.size {
					return nil, 0, fmt.Errorf("remote manifest has conflicting sizes for %s", object.hash)
				}
				continue
			}
			if object.size < 0 {
				return nil, 0, errors.New("remote restore payload has negative size")
			}
			if object.size > math.MaxInt64-required {
				return nil, 0, errors.New("remote restore staging size overflow")
			}
			sizes[object.hash] = object.size
			required += object.size
		}
	}
	return sizes, required, nil
}

// remoteAssemblyStep is one chunked file to assemble from staged parts and
// the parts no later step needs, removed once the file is written.
type remoteAssemblyStep struct {
	file    *FileRef
	release []remoteManifestPart
}

// planRemoteAssembly orders the chunked files of files for assembly. Each
// content is assembled once, and a part is released after the last file that
// needs it unless some entry restores that hash directly.
func planRemoteAssembly(files []FileRef) []remoteAssemblyStep {
	keep := make(map[string]struct{}, len(files))
	staged := make(map[string]struct{}, len(files))
	for i := range files {
		keep[files[i].SHA256] = struct{}{}
		objects := remoteFileObjects(&files[i])
		for j := range objects {
			staged[objects[j].hash] = struct{}{}
		}
	}
	var chunked []*FileRef
	for i := range files {
		if len(files[i].Parts) == 0 {
			continue
		}
		if _, ok := staged[files[i].SHA256]; ok {
			// Already staged, as an object or by an earlier entry with the
			// same content.
			continue
		}
		staged[files[i].SHA256] = struct{}{}
		chunked = append(chunked, &files[i])
	}
	last := make(map[string]int)
	for step, file := range chunked {
		for _, part := range file.Parts {
			last[part.SHA256] = step
		}
	}
	steps := make([]remoteAssemblyStep, len(chunked))
	for step, file := range chunked {
		steps[step].file = file
		for _, part := range file.Parts {
			if last[part.SHA256] != step {
				continue
			}
			if _, needed := keep[part.SHA256]; needed {
				continue
			}
			// Mark it released so a part repeated in this file is listed once.
			last[part.SHA256] = -1
			steps[step].release = append(steps[step].release, part)
		}
	}
	return steps
}

// remoteAssemblyPeakBytes is the most staging holds while steps run, starting
// from staged bytes of downloaded objects.
func remoteAssemblyPeakBytes(steps []remoteAssemblyStep, staged int64) (int64, error) {
	current, peak := staged, staged
	for i := range steps {
		if steps[i].file.Size > math.MaxInt64-current {
			return 0, errors.New("remote restore staging size overflow")
		}
		current += steps[i].file.Size
		peak = max(peak, current)
		for _, part := range steps[i].release {
			current -= part.Size
		}
	}
	return peak, nil
}

// assembleStagedParts writes every chunked file into staging under its whole
// hash from its staged parts, verifying the whole hash, so restore reads it
// like any other staged payload. A part is removed once no file left to
// assemble needs it, which keeps staging near the size of the restored
// files; a staged hash that some entry restores directly is always kept.
func assembleStagedParts(ctx context.Context, staging *restoreStaging, files []FileRef) error {
	for _, step := range planRemoteAssembly(files) {
		if err := assembleStagedFile(ctx, staging, step.file); err != nil {
			return err
		}
		for _, part := range step.release {
			if err := os.Remove(staging.path(part.SHA256)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("removing staged restore part: %w", err)
			}
		}
	}
	return nil
}

func assembleStagedFile(ctx context.Context, staging *restoreStaging, file *FileRef) (err error) {
	destination := staging.path(file.SHA256)
	// #nosec G304 -- destination is a validated hash inside a private staging directory.
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating remote restore staging file: %w", err)
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing remote restore staging file: %w", closeErr))
		}
		if err != nil {
			if removeErr := os.Remove(destination); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("removing remote restore staging file: %w", removeErr))
			}
		}
	}()
	hasher := sha256.New()
	writer := io.MultiWriter(out, hasher)
	var written int64
	for _, part := range file.Parts {
		n, copyErr := copyStagedPart(ctx, staging, part, writer)
		written += n
		if copyErr != nil {
			return copyErr
		}
	}
	if written != file.Size || hex.EncodeToString(hasher.Sum(nil)) != file.SHA256 {
		return fmt.Errorf("assembled restore payload hash mismatch: %s", file.RestorePath)
	}
	if syncErr := out.Sync(); syncErr != nil {
		return fmt.Errorf("syncing remote restore staging file: %w", syncErr)
	}
	return nil
}

func copyStagedPart(
	ctx context.Context, staging *restoreStaging, part remoteManifestPart, out io.Writer,
) (int64, error) {
	source, err := staging.open(part.SHA256, part.Size)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(out, &contextReader{ctx: ctx, reader: source})
	closeErr := source.Close()
	if copyErr != nil {
		return written, fmt.Errorf("assembling restore payload: %w", copyErr)
	}
	if closeErr != nil {
		return written, fmt.Errorf("closing staged restore part: %w", closeErr)
	}
	return written, nil
}

// locateRemotePacks resolves the needed content hashes to the live packs
// holding their bytes and validates the response against the manifest:
// every hash located exactly once, sizes matching, ranges inside the pack.
// A live snapshot's packs are GC-protected, so any missing hash is a hard
// error rather than something to work around.
func locateRemotePacks(
	ctx context.Context,
	client *remoteClient,
	sizes map[string]int64,
) ([]remotePackObjects, error) {
	if len(sizes) == 0 {
		return nil, nil
	}
	hashes := make([]string, 0, len(sizes))
	for hash := range sizes {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)

	groups := make(map[string]*remotePackObjects)
	missing := 0
	for start := 0; start < len(hashes); start += remoteCheckBatchSize {
		end := min(start+remoteCheckBatchSize, len(hashes))
		var resp remoteLocateResponse
		req := remoteLocateRequest{Hashes: hashes[start:end]}
		if err := client.retryRateLimited(ctx, func() error {
			resp = remoteLocateResponse{}
			return client.doJSON(
				httpretry.Idempotent(ctx), http.MethodPost, "/v1/device/backup-objects/locate", &req, &resp,
			)
		}); err != nil {
			return nil, err
		}
		missing += len(resp.Missing)
		for i := range resp.Packs {
			pack := resp.Packs[i]
			group, ok := groups[pack.PackHash]
			if !ok {
				groups[pack.PackHash] = &pack
				continue
			}
			if group.SizeBytes != pack.SizeBytes {
				return nil, fmt.Errorf("remote pack %s reported with conflicting sizes", pack.PackHash)
			}
			group.Objects = append(group.Objects, pack.Objects...)
		}
	}
	if missing > 0 {
		return nil, fmt.Errorf(
			"%w: remote backup objects are no longer available on the server: %d missing",
			ErrRemoteObjectNotFound, missing,
		)
	}

	located := make(map[string]struct{}, len(sizes))
	packs := make([]remotePackObjects, 0, len(groups))
	for _, group := range groups {
		if group.SizeBytes <= 0 || group.SizeBytes > remoteMaxPackBytes {
			return nil, fmt.Errorf("remote pack %s has invalid size %d", group.PackHash, group.SizeBytes)
		}
		for _, ref := range group.Objects {
			want, needed := sizes[ref.Hash]
			if !needed {
				return nil, fmt.Errorf("remote locate returned unrequested object %s", ref.Hash)
			}
			if _, dup := located[ref.Hash]; dup {
				return nil, fmt.Errorf("remote object %s located more than once", ref.Hash)
			}
			located[ref.Hash] = struct{}{}
			if ref.Length != want || ref.Offset < 0 || ref.Offset > group.SizeBytes-ref.Length {
				return nil, fmt.Errorf("remote object %s has an inconsistent pack range", ref.Hash)
			}
		}
		packs = append(packs, *group)
	}
	if len(located) != len(sizes) {
		return nil, fmt.Errorf("remote locate response is missing %d objects", len(sizes)-len(located))
	}
	sort.Slice(packs, func(i, j int) bool { return packs[i].PackHash < packs[j].PackHash })
	return packs, nil
}

// stagePackObjects downloads one pack and slices its objects into the
// staging directory, verifying the whole-pack hash and every slice's hash.
// The transient pack file is removed once its objects are staged.
func (c *remoteClient) stagePackObjects(
	ctx context.Context,
	pack *remotePackObjects,
	staging *restoreStaging,
) error {
	return c.withDownloadedPack(ctx, pack, staging.dir, func(packFile *os.File) error {
		return extractPackObjects(packFile, pack, staging)
	})
}

// withDownloadedPack downloads one hash-verified pack into a temporary file
// inside dir, passes the open file to use, then closes and removes it.
func (c *remoteClient) withDownloadedPack(
	ctx context.Context,
	pack *remotePackObjects,
	dir string,
	use func(packFile *os.File) error,
) error {
	packPath, err := c.downloadPack(ctx, pack, dir)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(packPath); removeErr != nil {
			log.Warn().Err(removeErr).Str("path", packPath).Msg("failed to remove staged pack file")
		}
	}()
	// #nosec G304 -- packPath is a temp file created inside a private staging directory.
	packFile, err := os.Open(packPath)
	if err != nil {
		return fmt.Errorf("opening staged pack file: %w", err)
	}
	defer func() {
		if closeErr := packFile.Close(); closeErr != nil {
			log.Warn().Err(closeErr).Str("path", packPath).Msg("failed to close staged pack file")
		}
	}()
	return use(packFile)
}

// downloadPack fetches a whole pack blob into a temporary file inside dir,
// verifying its size and sha256 against the locate response. Rate-limited
// responses are waited out; each attempt uses a fresh temporary file.
func (c *remoteClient) downloadPack(
	ctx context.Context,
	pack *remotePackObjects,
	dir string,
) (string, error) {
	var packPath string
	err := c.retryRateLimited(ctx, func() error {
		path, attemptErr := c.downloadPackAttempt(ctx, pack, dir)
		if attemptErr != nil {
			return attemptErr
		}
		packPath = path
		return nil
	})
	if err != nil {
		return "", err
	}
	return packPath, nil
}

func (c *remoteClient) downloadPackAttempt(
	ctx context.Context,
	pack *remotePackObjects,
	dir string,
) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteTransferTimeout(pack.SizeBytes))
	defer cancel()
	out, err := os.CreateTemp(dir, ".pack-*")
	if err != nil {
		return "", fmt.Errorf("creating pack staging file: %w", err)
	}
	path := out.Name()

	downloadPath := "/v1/device/backup-packs/" + pack.PackHash
	rawErr := c.doRaw(ctx, http.MethodGet, downloadPath, nil, "", func(resp *http.Response) error {
		hasher := sha256.New()
		limited := &io.LimitedReader{R: resp.Body, N: pack.SizeBytes}
		written, copyErr := io.Copy(io.MultiWriter(out, hasher), limited)
		if copyErr != nil {
			return fmt.Errorf("reading remote backup pack: %w", copyErr)
		}
		if written != pack.SizeBytes {
			return fmt.Errorf("remote backup pack size mismatch: %s", pack.PackHash)
		}
		var extra [1]byte
		extraSize, readErr := resp.Body.Read(extra[:])
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("checking remote backup pack size: %w", readErr)
		}
		if extraSize != 0 {
			return fmt.Errorf("remote backup pack size mismatch: %s", pack.PackHash)
		}
		if hex.EncodeToString(hasher.Sum(nil)) != pack.PackHash {
			return fmt.Errorf("remote backup pack hash mismatch: %s", pack.PackHash)
		}
		if syncErr := out.Sync(); syncErr != nil {
			return fmt.Errorf("syncing pack staging file: %w", syncErr)
		}
		return nil
	})
	closeErr := out.Close()
	if rawErr == nil && closeErr != nil {
		rawErr = fmt.Errorf("closing pack staging file: %w", closeErr)
	}
	if rawErr != nil {
		if removeErr := os.Remove(path); removeErr != nil {
			log.Warn().Err(removeErr).Str("path", path).Msg("failed to remove failed pack download")
		}
		return "", rawErr
	}
	return path, nil
}

// extractPackObjects slices each located object out of a downloaded,
// hash-verified pack file into its content-addressed staging file,
// re-verifying every slice's sha256.
func extractPackObjects(packFile *os.File, pack *remotePackObjects, staging *restoreStaging) error {
	for i := range pack.Objects {
		if err := extractPackObject(packFile, &pack.Objects[i], staging.path(pack.Objects[i].Hash)); err != nil {
			return err
		}
	}
	return nil
}

func extractPackObject(packFile *os.File, ref *remotePackObjectRef, destination string) (err error) {
	// #nosec G304 -- destination is a validated hash inside a private staging directory.
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating remote restore staging file: %w", err)
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing remote restore staging file: %w", closeErr))
		}
	}()
	return writePackObject(packFile, ref, out)
}

// writePackObject copies one located object out of a downloaded pack into
// out, verifying its length and sha256 against ref, and syncs out.
func writePackObject(packFile *os.File, ref *remotePackObjectRef, out *os.File) error {
	hasher := sha256.New()
	section := io.NewSectionReader(packFile, ref.Offset, ref.Length)
	written, copyErr := io.Copy(io.MultiWriter(out, hasher), section)
	if copyErr != nil {
		return fmt.Errorf("reading staged pack object: %w", copyErr)
	}
	if written != ref.Length {
		return fmt.Errorf("staged pack object size mismatch: %s", ref.Hash)
	}
	if hex.EncodeToString(hasher.Sum(nil)) != ref.Hash {
		return fmt.Errorf("staged pack object hash mismatch: %s", ref.Hash)
	}
	if syncErr := out.Sync(); syncErr != nil {
		return fmt.Errorf("syncing remote restore staging file: %w", syncErr)
	}
	return nil
}

func (m *Manager) createRemoteSnapshot(ctx context.Context, backupType string) (result RemoteRunInfo, err error) {
	client, err := m.newRemoteClient()
	if err != nil {
		return RemoteRunInfo{}, err
	}
	if waitErr := m.pauser.Wait(ctx); waitErr != nil {
		return RemoteRunInfo{}, fmt.Errorf("creating remote backup snapshot: %w", waitErr)
	}
	heartbeatErr := m.heartbeatWithAttempt(ctx, client)
	if heartbeatErr != nil {
		return RemoteRunInfo{}, heartbeatErr
	}
	availability, me, err := m.updateRemoteDeviceAvailability(ctx, client)
	if err != nil {
		return RemoteRunInfo{}, err
	}
	if availability != RemoteAvailabilityAvailable {
		return RemoteRunInfo{}, ErrRemoteNotAvailable
	}
	deviceID := me.ID
	collection, err := m.collectFiles(ctx, "remote-"+backupType, m.cfg.BackupScope())
	if err != nil {
		return RemoteRunInfo{}, err
	}
	defer func() {
		if cleanupErr := collection.Cleanup(); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()
	files := collection.Files
	validateErr := validateFiles(files)
	if validateErr != nil {
		return RemoteRunInfo{}, validateErr
	}
	if len(files) > maxArchiveEntries-1 {
		return RemoteRunInfo{}, fmt.Errorf(
			"backup has too many entries: %d exceeds %d", len(files), maxArchiveEntries-1,
		)
	}
	if _, sizeErr := sumLogicalSize(files); sizeErr != nil {
		return RemoteRunInfo{}, sizeErr
	}
	files, unreadableWarnings, err := prepareSourceFiles(ctx, files, m.sourceOpener, m.pauser)
	if err != nil {
		if errors.Is(err, errSourceIdentityChanged) {
			return RemoteRunInfo{}, fmt.Errorf("%w: %w", errRemoteIntegrityRetry, err)
		}
		return RemoteRunInfo{}, err
	}
	collection.Warnings, err = appendBackupWarnings(collection.Warnings, unreadableWarnings)
	if err != nil {
		return RemoteRunInfo{}, err
	}
	index := m.boundRemoteDeltaState(m.readRemoteDeltaState(), client, deviceID)
	partsSupported := me.supportsObjectParts() &&
		(m.coordinator == nil || !m.coordinator.RemotePartsUnsupported())
	files, err = m.attachRemoteParts(ctx, client, files, index, partsSupported)
	if err != nil {
		return RemoteRunInfo{}, err
	}
	if base := m.remoteDeltaBaseFromState(index, deviceID); base != nil {
		delta, done, deltaErr := m.commitRemoteDelta(
			ctx, client, backupType, files, base, collection.Warnings, collection.LibrarySync)
		if deltaErr != nil {
			return RemoteRunInfo{}, deltaErr
		}
		if done {
			return delta, nil
		}
	}
	missing, err := client.checkMissing(ctx, remoteObjectHashes(files))
	if err != nil {
		return RemoteRunInfo{}, err
	}
	missingSet := stringSet(missing)
	uploaded, err := m.uploadMissingWithQuotaPreflight(ctx, client, files, missingSet)
	if err != nil {
		return RemoteRunInfo{}, err
	}
	if len(uploaded.skipped) > 0 {
		// Files too large to fit in a single pack cannot be stored under
		// this protocol: surface them and back up everything else.
		files = withoutSkippedFiles(files, uploaded.skipped)
		m.notifyRemoteSkipped(uploaded.skipped)
	}
	if len(uploaded.quotaSkipped) > 0 {
		// Left out for space, not because they cannot be stored. They leave
		// the manifest for the same reason: a snapshot must describe exactly
		// what was uploaded, so a restore never looks for a file the server
		// does not hold.
		files = withoutSkippedFiles(files, uploaded.quotaSkipped)
		m.notifyRemoteQuotaSkipped(uploaded.quotaSkipped, uploaded.quotaRemains)
	}
	schemaVersion := remoteCommitSchemaVersion(files)
	request := remoteSnapshotRequest{
		BackupType:    backupType,
		SchemaVersion: schemaVersion,
		CoreVersion:   &config.AppVersion,
		Categories:    remoteCategories(files),
	}
	request.LibraryStateSince, request.LibraryDecksSince = remoteLibrarySyncPosition(client, collection.LibrarySync)
	if verifyErr := verifyRemoteSources(ctx, files, m.pauser); verifyErr != nil {
		return RemoteRunInfo{}, verifyErr
	}
	var backup remoteBackupResponse
	commit := func() error {
		backup = remoteBackupResponse{}
		return client.doJSONLimit(
			ctx, http.MethodPost, "/v1/device/backups", &request, &backup, remoteManifestResponseLimit,
		)
	}
	commitErr := commit()
	if errors.Is(commitErr, errRemoteMissingObjects) {
		if verifyErr := verifyRemoteSources(ctx, files, m.pauser); verifyErr != nil {
			return RemoteRunInfo{}, verifyErr
		}
		repairMissing, checkErr := client.checkMissing(ctx, remoteObjectHashes(files))
		if checkErr != nil {
			return RemoteRunInfo{}, checkErr
		}
		repairSet := stringSet(repairMissing)
		repair, repairErr := m.uploadMissingWithQuotaPreflight(ctx, client, files, repairSet)
		if repairErr != nil {
			return RemoteRunInfo{}, repairErr
		}
		if len(repair.skipped) > 0 {
			return RemoteRunInfo{}, errors.New("remote backup could not repair missing oversized objects")
		}
		uploaded.packs += repair.packs
		uploaded.bytesUploaded += repair.bytesUploaded
		for hash := range repairSet {
			missingSet[hash] = struct{}{}
		}
		if verifyErr := verifyRemoteSources(ctx, files, m.pauser); verifyErr != nil {
			return RemoteRunInfo{}, verifyErr
		}
		commitErr = commit()
		if errors.Is(commitErr, errRemoteMissingObjects) && len(repairMissing) == 0 &&
			schemaVersion == remoteSchemaVersionParts {
			// The server reported every part present, then refused the
			// snapshot that names them: it does not resolve parts as it
			// claims. Send whole files from the next run on.
			log.Warn().Msg("remote backup server refused chunked files; sending whole files from the next run")
			m.setRemotePartsUnsupported()
		}
	}
	if commitErr != nil {
		return RemoteRunInfo{}, commitErr
	}
	if validateErr := validateCommittedRemoteBackup(
		&backup, files, m.pl.ID(), backupType, schemaVersion,
	); validateErr != nil {
		return RemoteRunInfo{}, validateErr
	}
	list, listErr := m.ListRemote(ctx)
	if listErr != nil {
		log.Warn().Err(listErr).Msg("failed to refresh remote backup quota after upload")
	}
	m.recordRemoteFullCommit(client, deviceID, &backup, files, &list)
	m.notifyRemoteWarnings(collection.Warnings)
	return newRemoteRunInfo(&backup, files, collection.Warnings, &uploaded, missingSet, &list), nil
}

// newRemoteRunInfo summarizes one committed run. missing holds the object
// hashes the server lacked before this run uploaded them.
func newRemoteRunInfo(
	backup *remoteBackupResponse,
	files []FileRef,
	warnings []models.BackupWarning,
	uploaded *uploadResult,
	missing map[string]struct{},
	list *RemoteListInfo,
) RemoteRunInfo {
	// Files are counted once per content. The same content can be stored
	// whole under one path and as parts under another, so it counts as
	// uploaded when any of its representations had a missing object.
	seen := make(map[string]bool, len(files))
	for i := range files {
		file := &files[i]
		sent := file.SHA256 != remoteEmptyContentSHA256 && remoteFileHasMissingObject(file, missing)
		seen[file.SHA256] = seen[file.SHA256] || sent
	}
	uploadedFiles := 0
	for _, sent := range seen {
		if sent {
			uploadedFiles++
		}
	}
	return RemoteRunInfo{
		Backup:            remoteBackupToInfo(backup),
		Categories:        remoteCategorySummaries(files),
		Warnings:          warnings,
		UploadedFiles:     uploadedFiles,
		DedupedFiles:      len(seen) - uploadedFiles,
		SkippedFiles:      len(uploaded.skipped) + len(uploaded.quotaSkipped),
		UploadedPacks:     uploaded.packs,
		UploadedBytes:     uploaded.bytesUploaded,
		StorageUsedBytes:  list.StorageUsedBytes,
		StorageQuotaBytes: list.StorageQuotaBytes,
		NoChanges:         backup.Deduplicated,
	}
}

// expandSkippedFiles widens a skipped set to every file sharing a skipped
// content hash, so warnings and manifest filtering cover deduplicated
// duplicates of an unstorable file too.
func expandSkippedFiles(files, skipped []FileRef) []FileRef {
	skippedHashes := make(map[string]struct{}, len(skipped))
	for i := range skipped {
		skippedHashes[skipped[i].SHA256] = struct{}{}
	}
	expanded := make([]FileRef, 0, len(skipped))
	for i := range files {
		file := &files[i]
		if _, ok := skippedHashes[file.SHA256]; ok {
			expanded = append(expanded, *file)
		}
	}
	return expanded
}

// withoutSkippedFiles drops every skipped file, so the committed manifest
// never references bytes the server does not have. skipped already holds
// every file that shares an unstored object (see expandSkippedFiles and
// remoteFilesWithObjects), so files are matched by path.
func withoutSkippedFiles(files, skipped []FileRef) []FileRef {
	skippedPaths := make(map[string]struct{}, len(skipped))
	for i := range skipped {
		skippedPaths[remoteDeltaKey(skipped[i].Category, skipped[i].RestorePath)] = struct{}{}
	}
	kept := make([]FileRef, 0, len(files))
	for i := range files {
		file := &files[i]
		if _, ok := skippedPaths[remoteDeltaKey(file.Category, file.RestorePath)]; ok {
			continue
		}
		kept = append(kept, *file)
	}
	return kept
}

// remoteCommitSchemaVersion is the schema version a full commit of files
// declares: the parts schema when any file is chunked, otherwise the whole
// file schema, so a snapshot without parts stays restorable by Cores that
// predate chunked uploads.
func remoteCommitSchemaVersion(files []FileRef) int {
	for i := range files {
		if len(files[i].Parts) > 0 {
			return remoteSchemaVersionParts
		}
	}
	return remoteSchemaVersionWhole
}

func (m *Manager) setRemotePartsUnsupported() {
	if m.coordinator != nil {
		m.coordinator.SetRemotePartsUnsupported(true)
	}
}

// isArcadeCardFile reports whether file is a device copy of an arcade card.
// Those are fetched with FetchRemoteObject, which reads one whole object, so
// they are never chunked.
func isArcadeCardFile(file *FileRef) bool {
	return file.Category == CategoryZaparoo &&
		strings.HasPrefix(file.RestorePath, config.ArcadeCardsDir+"/")
}

// remoteChunkable reports whether file is large enough to chunk and may be.
// Files over the single-pack limit stay whole and are skipped at upload as
// before.
func remoteChunkable(file *FileRef) bool {
	return file.Size >= remoteChunkThreshold && !isArcadeCardFile(file) &&
		!remoteSingleFilePackExceedsMax(file)
}

// attachRemoteParts decides how each file is stored on the server and sets
// Parts on the chunked ones. When the server does not take parts every file
// stays whole.
//
// A file keeps the representation the index recorded for the same path,
// content and size, so an unchanged file is never re-chunked or re-sent. A
// file the index does not know stays whole when the server already holds it
// whole, so the first run after an upgrade does not upload every large file
// again. Any other large file is chunked.
//
// files is the whole snapshot, so the part limits count every file the
// commit will hold, not only the changed ones. A file over the per-file
// limit, or one that would take its category past remoteMaxFileParts parts
// or the commit past remoteMaxCommitParts, stays whole. Files claim the
// budget in category and path order, so a file that grows only changes how
// the files after it are stored.
func (m *Manager) attachRemoteParts(
	ctx context.Context,
	client *remoteClient,
	files []FileRef,
	index *remoteDeltaState,
	partsSupported bool,
) ([]FileRef, error) {
	if !partsSupported {
		return files, nil
	}
	indexed := make(map[string]remoteManifestEntry)
	if index != nil {
		for category, entries := range index.Files {
			for _, entry := range entries {
				indexed[remoteDeltaKey(category, entry.Path)] = entry
			}
		}
	}
	out := make([]FileRef, len(files))
	copy(out, files)
	// reuse holds the indexed parts of files that are unchanged, and chunk
	// marks files to read and chunk now.
	reuse := make(map[int][]remoteManifestPart)
	chunk := make(map[int]bool)
	var candidates []int
	var unknown []int
	for i := range out {
		file := &out[i]
		file.Parts = nil
		if !remoteChunkable(file) {
			continue
		}
		entry, known := indexed[remoteDeltaKey(file.Category, file.RestorePath)]
		switch {
		case !known:
			unknown = append(unknown, i)
		case entry.SHA256 != file.SHA256 || entry.Size != file.Size:
			chunk[i] = true
			candidates = append(candidates, i)
		case entry.Parts == nil:
			// Indexed as whole: keep it whole.
		case validRemoteFileParts(file, entry.Parts):
			reuse[i] = entry.Parts
			candidates = append(candidates, i)
		default:
			chunk[i] = true
			candidates = append(candidates, i)
		}
	}
	if len(unknown) > 0 {
		hashes := make([]string, 0, len(unknown))
		for _, i := range unknown {
			hashes = append(hashes, out[i].SHA256)
		}
		missing, err := client.checkMissing(ctx, hashes)
		if err != nil {
			return nil, err
		}
		missingSet := stringSet(missing)
		for _, i := range unknown {
			if _, ok := missingSet[out[i].SHA256]; ok {
				chunk[i] = true
				candidates = append(candidates, i)
			}
		}
	}
	sort.Slice(candidates, func(a, b int) bool {
		left, right := &out[candidates[a]], &out[candidates[b]]
		if left.Category != right.Category {
			return left.Category < right.Category
		}
		return left.RestorePath < right.RestorePath
	})
	categoryParts := make(map[string]int)
	totalParts := 0
	for _, i := range candidates {
		file := &out[i]
		budget := min(remoteMaxFileParts-categoryParts[file.Category], remoteMaxCommitParts-totalParts)
		if budget < 2 {
			continue
		}
		parts := reuse[i]
		if chunk[i] {
			chunked, err := m.chunkSourceFile(ctx, file)
			if err != nil {
				return nil, err
			}
			parts = chunked
		}
		if !remotePartsFit(len(parts), budget) {
			continue
		}
		file.Parts = append([]remoteManifestPart(nil), parts...)
		categoryParts[file.Category] += len(parts)
		totalParts += len(parts)
	}
	return out, nil
}

// remotePartsFit reports whether a file of count parts may be stored as parts
// when budget parts are left for its category and commit.
func remotePartsFit(count, budget int) bool {
	return count >= 2 && count <= remoteMaxFileParts && count <= budget
}

// validRemoteFileParts reports whether parts is a part list the server
// accepts for file.
func validRemoteFileParts(file *FileRef, parts []remoteManifestPart) bool {
	candidate := *file
	candidate.Parts = parts
	return validateRemoteManifestParts([]FileRef{candidate}, remoteSchemaVersionParts) == nil
}

// chunkSourceFile reads file once more and returns its parts. A source whose
// content no longer matches the hash taken earlier in the run fails with
// errRemoteIntegrityRetry, like any other source that changes mid-run.
func (m *Manager) chunkSourceFile(ctx context.Context, file *FileRef) ([]remoteManifestPart, error) {
	opener := m.sourceOpener
	if opener == nil {
		opener = openSourceContext
	}
	source, err := opener(ctx, file)
	if err != nil {
		if errors.Is(err, errSourceIdentityChanged) || isSkippableSourceError(err) {
			return nil, fmt.Errorf("%w: %w", errRemoteIntegrityRetry, err)
		}
		return nil, err
	}
	whole, parts, chunkErr := chunkRemoteFile(ctx, source, file.Size, m.pauser)
	closeErr := source.Close()
	if chunkErr != nil {
		if errors.Is(chunkErr, errChunkSourceSize) {
			return nil, fmt.Errorf("%w: %w: %s", errRemoteIntegrityRetry, chunkErr, file.RestorePath)
		}
		return nil, fmt.Errorf("chunking %s: %w", file.RestorePath, chunkErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("closing %s: %w", file.RestorePath, closeErr)
	}
	if whole != file.SHA256 {
		return nil, fmt.Errorf("%w: source changed for %s", errRemoteIntegrityRetry, file.RestorePath)
	}
	return parts, nil
}

func (m *Manager) newRemoteClient() (*remoteClient, error) {
	if m.coordinator != nil && m.coordinator.RemoteUnlinked() {
		return nil, ErrRemoteUnlinked
	}
	if m.readStatus().Remote.Unlinked {
		if m.coordinator != nil {
			m.coordinator.SetRemoteUnlinked(true)
		}
		return nil, ErrRemoteUnlinked
	}
	return m.newAuthenticatedRemoteClient(m.cfg.OnlineBaseURL(), m.markRemoteUnlinkedIfCurrent)
}

func (m *Manager) newPlaytimeRemoteClient() (*remoteClient, error) {
	return m.newAuthenticatedRemoteClient(m.cfg.OnlineBaseURL(), nil)
}

func (m *Manager) newAuthenticatedRemoteClient(
	rawBaseURL string,
	onUnauthorized func(string),
) (*remoteClient, error) {
	baseURL := strings.TrimRight(rawBaseURL, "/")
	lookupURL := config.RemoteAuthLookupURL(baseURL)
	entry := config.LookupAuth(config.GetAuthCfg(), lookupURL)
	if entry == nil || entry.Bearer == "" {
		return nil, ErrRemoteUnlinked
	}
	bearer := entry.Bearer
	retryWaits := defaultRateLimitWaits
	if m.rateLimitWaits != nil {
		retryWaits = *m.rateLimitWaits
	}
	var unauthorizedCallback func()
	if onUnauthorized != nil {
		unauthorizedCallback = func() {
			onUnauthorized(bearer)
		}
	}
	return &remoteClient{
		// Timeouts are applied per request (scaled to transfer size for
		// uploads/downloads), not on the client, so a large pack on a slow
		// uplink is not killed at the base timeout.
		httpClient:     &http.Client{Transport: useragent.Transport(httpretry.Transport(nil))},
		onUnauthorized: unauthorizedCallback,
		baseURL:        baseURL,
		bearer:         bearer,
		platform:       m.pl.ID(),
		retryWaits:     retryWaits,
	}, nil
}

// remoteTransferTimeout returns the request timeout for a transfer of the
// given size: the base request timeout plus time for the bytes at a
// deliberately pessimistic throughput floor.
func remoteTransferTimeout(sizeBytes int64) time.Duration {
	if sizeBytes <= 0 {
		return remoteRequestTimeout
	}
	transferSeconds := sizeBytes / remoteTransferBytesPerSec
	maxTransferSeconds := int64((time.Duration(math.MaxInt64) - remoteRequestTimeout) / time.Second)
	if transferSeconds > maxTransferSeconds {
		return time.Duration(math.MaxInt64)
	}
	return remoteRequestTimeout + time.Duration(transferSeconds)*time.Second
}

func (m *Manager) notifyRemoteFailure(err error) {
	// A run cut short by shutdown did not fail, and the next run retries it.
	if m.inbox == nil || errors.Is(err, context.Canceled) {
		return
	}

	var busy *BusyError
	var title, body, category string
	switch {
	case errors.Is(err, ErrRemoteNotAvailable):
		title = "Remote backup not available"
		body = "Remote backup is not available for this account. Local backups still work."
		category = inboxservice.CategoryBackupRemoteNotAvailable
	case errors.Is(err, ErrRemoteQuotaExceeded):
		title, body = remoteQuotaMessage(err)
		category = inboxservice.CategoryBackupRemoteQuotaExceeded
	case errors.Is(err, ErrRemoteUnlinked):
		title = "Remote backup needs relinking"
		body = "Remote backup could not run because this device is not linked. " +
			"Relink your online account to resume remote backups."
		category = inboxservice.CategoryBackupRemoteUnlinked
	case errors.As(err, &busy):
		// Not a failure worth an inbox message: another run is in flight.
		return
	default:
		title = "Remote backup failed"
		body = "Remote backup did not complete. It will be retried automatically; " +
			"check the backup status screen for details."
		category = inboxservice.CategoryBackupRemoteFailed
	}

	if addErr := m.inbox.Add(
		title,
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityError),
		inboxservice.WithCategory(category),
	); addErr != nil {
		log.Warn().Err(addErr).Str("category", category).Msg("failed to add remote backup inbox message")
	}
}

// notifyRemoteSkipped surfaces files dropped from a remote backup because
// they cannot fit inside a single pack.
// remoteQuotaMessage explains a quota refusal in terms the user can act on.
// The old wording said storage was full whatever the numbers were, which sent
// someone with plenty of space free hunting for backups to delete because one
// oversized device could not fit. It also never said which storage it meant.
func remoteQuotaMessage(err error) (title, body string) {
	var quotaErr *remoteQuotaError
	if !errors.As(err, &quotaErr) {
		return "Online backup storage is full",
			"This device's cloud backup could not run because your Zaparoo account's backup " +
				"storage is full. Delete an older cloud backup to free space."
	}
	if quotaErr.storageFull() {
		return "Online backup storage is full", fmt.Sprintf(
			"This device's cloud backup could not run: your Zaparoo account's backup storage is "+
				"full (%s of %s used). Delete an older cloud backup to free space.",
			formatBackupBytes(quotaErr.Used), formatBackupBytes(quotaErr.Quota),
		)
	}
	return "Online backup did not fit", fmt.Sprintf(
		"This device's cloud backup needs %s but only %s is free in your Zaparoo account's backup "+
			"storage (%s of %s used). Turn off a backup category or delete an older cloud backup, "+
			"then try again.",
		formatBackupBytes(quotaErr.Required), formatBackupBytes(quotaErr.remaining()),
		formatBackupBytes(quotaErr.Used), formatBackupBytes(quotaErr.Quota),
	)
}

// notifyRemoteQuotaSkipped reports a backup that ran but could not take
// everything. It never claims the backup is complete: what reached the account
// is whole and restorable, and what did not is named.
func (m *Manager) notifyRemoteQuotaSkipped(skipped []FileRef, remaining int64) {
	if m.inbox == nil || len(skipped) == 0 {
		return
	}
	categories := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	for i := range skipped {
		if _, ok := seen[skipped[i].Category]; ok {
			continue
		}
		seen[skipped[i].Category] = struct{}{}
		categories = append(categories, skipped[i].Category)
	}
	sort.Strings(categories)
	body := fmt.Sprintf(
		"Your Zaparoo account's backup storage only had %s free, so %d file(s) were left out of "+
			"this device's cloud backup (%s). What was uploaded is complete and can be restored; "+
			"the rest will be included once there is room. Delete an older cloud backup to free "+
			"space.",
		formatBackupBytes(remaining), len(skipped), strings.Join(categories, ", "),
	)
	if addErr := m.inbox.Add(
		"Online backup could not include everything",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryBackupRemoteQuotaPartial),
	); addErr != nil {
		log.Warn().Err(addErr).Msg("failed to add remote backup quota partial inbox message")
	}
}

func (m *Manager) notifyRemoteSkipped(skipped []FileRef) {
	if m.inbox == nil || len(skipped) == 0 {
		return
	}
	names := make([]string, 0, len(skipped))
	for i := range skipped {
		names = append(names, skipped[i].RestorePath)
	}
	body := fmt.Sprintf(
		"%d file(s) were too large for remote backup and were not uploaded: %s",
		len(skipped), strings.Join(names, ", "),
	)
	if len(body) > 500 {
		body = body[:500] + "…"
	}
	if addErr := m.inbox.Add(
		"Some files were not backed up remotely",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryBackupRemoteFilesSkipped),
	); addErr != nil {
		log.Warn().Err(addErr).Msg("failed to add remote backup skipped-files inbox message")
	}
}

func (m *Manager) notifyRemoteWarnings(warnings []models.BackupWarning) {
	if m.inbox == nil || len(warnings) == 0 {
		return
	}
	details := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		details = append(details, warning.Path+" ("+warning.Reason+")")
	}
	body := fmt.Sprintf(
		"%d path(s) could not be backed up: %s", len(warnings), strings.Join(details, ", "),
	)
	if len(body) > 500 {
		body = body[:500] + "…"
	}
	if addErr := m.inbox.Add(
		"Remote backup completed with warnings",
		inboxservice.WithBody(body),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryBackupRemoteFilesSkipped),
	); addErr != nil {
		log.Warn().Err(addErr).Msg("failed to add remote backup warning inbox message")
	}
}

// SendCapabilityHeartbeat reports liveness and the complete capability
// document without coupling callers to backup entitlement checks.
func (m *Manager) SendCapabilityHeartbeat(ctx context.Context) error {
	client, err := m.newRemoteClient()
	if err != nil {
		return err
	}
	return m.heartbeatWithAttempt(ctx, client)
}

// SendHeartbeat reports liveness (Core version + capabilities) when the
// device is linked. Callers use it independently of backup runs so "last
// seen" stays fresh even with remote backup disabled.
func (m *Manager) SendHeartbeat(ctx context.Context) error {
	client, err := m.newRemoteClient()
	if err != nil {
		return err
	}
	if heartbeatErr := m.heartbeatWithAttempt(ctx, client); heartbeatErr != nil {
		return heartbeatErr
	}
	_, err = m.updateRemoteAvailability(ctx, client)
	return err
}

func (m *Manager) RefreshRemoteAvailability(ctx context.Context) (string, error) {
	client, err := m.newRemoteClient()
	if err != nil {
		return RemoteAvailabilityUnknown, err
	}
	return m.updateRemoteAvailability(ctx, client)
}

func RemoteAvailabilityNeedsRefresh(now time.Time, status *models.BackupStatusEntry) bool {
	if status == nil || status.AvailabilityCheckedAt == nil {
		return true
	}
	checkedAt, err := time.Parse(time.RFC3339Nano, *status.AvailabilityCheckedAt)
	if err != nil || now.Before(checkedAt) {
		return true
	}
	ttl := remoteAvailabilityTTL
	if status.Availability != RemoteAvailabilityAvailable {
		ttl = remoteAvailabilityRetryTTL
	}
	return now.Sub(checkedAt) >= ttl
}

// cachedRemoteAvailability returns the stored availability and whether it is
// still within its TTL.
func cachedRemoteAvailability(remote *statusEntry) (string, bool) {
	availability := remote.Availability
	if availability == "" {
		availability = RemoteAvailabilityUnknown
	}
	checkedAt, err := time.Parse(time.RFC3339Nano, remote.AvailabilityCheckedAt)
	if err != nil {
		return availability, false
	}
	ttl := remoteAvailabilityTTL
	if availability != RemoteAvailabilityAvailable {
		ttl = remoteAvailabilityRetryTTL
	}
	age := time.Since(checkedAt)
	return availability, age >= 0 && age < ttl
}

func (m *Manager) RefreshRemoteAvailabilityIfStale(ctx context.Context) (string, error) {
	remote := m.readStatus().Remote
	if availability, fresh := cachedRemoteAvailability(&remote); fresh {
		return availability, nil
	}
	return m.RefreshRemoteAvailability(ctx)
}

// availabilityRefreshInFlight dedupes background availability refreshes.
// Managers are constructed per request, so the flag is package-level like
// the status file lock.
var availabilityRefreshInFlight atomic.Bool

// RefreshRemoteAvailabilityIfStaleAsync refreshes remote availability in the
// background when the cached value is past its TTL, so status requests
// return immediately instead of blocking on a network round trip.
func (m *Manager) RefreshRemoteAvailabilityIfStaleAsync() {
	if !m.Status().Remote.Linked {
		return
	}
	remote := m.readStatus().Remote
	if _, fresh := cachedRemoteAvailability(&remote); fresh {
		return
	}
	if !availabilityRefreshInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer availabilityRefreshInFlight.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), remoteRequestTimeout)
		defer cancel()
		if _, err := m.RefreshRemoteAvailability(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				log.Debug().Err(err).Msg("background remote availability refresh stopped")
			} else {
				log.Warn().Err(err).Msg("background remote availability refresh failed")
			}
		}
	}()
}

// deviceCheckSeq numbers device checks in the order they start, and
// deviceCheckApplied holds, per status file, the newest one whose result was
// stored, guarded by statusMu. A slow check that started before a newer one
// finished would otherwise restore what the service said before, such as a
// failure a backup has since cleared. Package-level like the status file
// lock, since managers are constructed per request.
var (
	deviceCheckSeq     atomic.Uint64
	deviceCheckApplied = map[string]uint64{}
)

func (m *Manager) updateRemoteAvailability(
	ctx context.Context, client *remoteClient,
) (string, error) {
	availability, _, err := m.updateRemoteDeviceAvailability(ctx, client)
	return availability, err
}

// updateRemoteDeviceAvailability is updateRemoteAvailability that also
// returns what the server reported for the credential: the device ID and
// the optional backup features it accepts. me is nil when the check failed.
func (m *Manager) updateRemoteDeviceAvailability(
	ctx context.Context, client *remoteClient,
) (availability string, me *remoteDeviceMeResponse, err error) {
	seq := deviceCheckSeq.Add(1)
	me, err = client.deviceMe(ctx)
	if err != nil {
		if !errors.Is(err, ErrRemoteUnlinked) {
			m.setRemoteAvailability(client, seq, RemoteAvailabilityUnknown, time.Now().UTC(), nil)
		}
		return RemoteAvailabilityUnknown, nil, err
	}
	availability = RemoteAvailabilityUnavailable
	if me.allowsCloudBackup() {
		availability = RemoteAvailabilityAvailable
	}
	m.setRemoteAvailability(client, seq, availability, time.Now().UTC(), me)
	return availability, me, nil
}

// setRemoteAvailability persists the availability check result. When the
// check reached the server, the device identity it reported (name, link
// time) is recorded alongside so the UI can show what this device is
// linked as, together with the account features it listed. A failed check
// leaves the last reported features in place. A result for a credential
// that was replaced while the check ran belongs to the earlier link and is
// dropped: linking writes the new credential before clearing the status
// under statusMu, so the comparison here cannot miss a relink. So is the
// result of a check that started before one already stored.
func (m *Manager) setRemoteAvailability(
	client *remoteClient, seq uint64, availability string, checkedAt time.Time, me *remoteDeviceMeResponse,
) {
	statusMu.Lock()
	defer statusMu.Unlock()
	current := config.LookupAuth(config.GetAuthCfg(), config.RemoteAuthLookupURL(client.baseURL))
	if current == nil || current.Bearer != client.bearer {
		log.Debug().Msg("ignoring remote availability result for superseded credential")
		return
	}
	statusPath := m.statusPath()
	if seq < deviceCheckApplied[statusPath] {
		log.Debug().Msg("ignoring remote availability result older than a stored one")
		return
	}
	deviceCheckApplied[statusPath] = seq
	st := m.readStatusLocked()
	st.Remote.Availability = availability
	st.Remote.AvailabilityCheckedAt = formatTime(checkedAt)
	if me != nil {
		st.Remote.DeviceName = me.Name
		st.Remote.LinkedAt = ""
		if !me.LinkedAt.IsZero() {
			st.Remote.LinkedAt = formatTime(me.LinkedAt)
		}
		st.Remote.Features = normalizeFeatures(me.reportedFeatures())
		st.RemoteProtection = me.BackupProtection
		st.RemoteLastAttempt = me.LastBackupAttempt
		st.Remote.FeaturesCheckedAt = formatTime(checkedAt)
	}
	if err := m.writeStatusLocked(&st); err != nil {
		log.Warn().Err(err).Msg("failed to persist remote backup availability")
	}
}

func (m *Manager) markRemoteUnlinkedIfCurrent(rejectedBearer string) {
	baseURL := strings.TrimRight(m.cfg.OnlineBaseURL(), "/")
	lookupURL := config.RemoteAuthLookupURL(baseURL)
	current := config.LookupAuth(config.GetAuthCfg(), lookupURL)
	if current == nil || current.Bearer == "" || current.Bearer != rejectedBearer {
		log.Debug().Msg("ignoring unauthorized response for superseded remote backup credential")
		return
	}
	m.MarkRemoteUnlinked()
}

// MarkRemoteUnlinked records that no valid remote credential exists (the
// token was revoked server-side or removed by logout), so the status UI
// prompts a re-link and the scheduler stops attempting remote backups.
func (m *Manager) MarkRemoteUnlinked() {
	if m.coordinator != nil {
		m.coordinator.SetRemoteUnlinked(true)
	}
	statusMu.Lock()
	defer statusMu.Unlock()

	m.clearRemoteDeltaStateLocked()
	st := m.readStatusLocked()
	st.Remote.Unlinked = true
	st.Remote.Availability = RemoteAvailabilityUnknown
	st.Remote.AvailabilityCheckedAt = ""
	st.Remote.DeviceName = ""
	st.Remote.LinkedAt = ""
	st.Remote.Features = nil
	st.Remote.FeaturesCheckedAt = ""
	st.PendingAttempt = nil
	st.PendingFailure = nil
	st.RemoteProtection = nil
	st.RemoteLastAttempt = nil
	if err := m.writeStatusLocked(&st); err != nil {
		log.Warn().Err(err).Msg("failed to persist remote backup revocation")
	}
}

// MarkRemoteLinked clears a persisted unlinked marker after a successful
// claim/link, so the status UI reflects the fresh credential immediately.
func (m *Manager) MarkRemoteLinked() {
	if m.coordinator != nil {
		m.coordinator.SetRemoteUnlinked(false)
	}
	statusMu.Lock()
	defer statusMu.Unlock()

	m.clearRemoteDeltaStateLocked()
	st := m.readStatusLocked()
	st.Remote.Unlinked = false
	st.Remote.Availability = RemoteAvailabilityUnknown
	st.Remote.AvailabilityCheckedAt = ""
	st.Remote.DeviceName = ""
	st.Remote.LinkedAt = ""
	st.Remote.Features = nil
	st.Remote.FeaturesCheckedAt = ""
	st.PendingAttempt = nil
	st.PendingFailure = nil
	st.RemoteProtection = nil
	st.RemoteLastAttempt = nil
	if err := m.writeStatusLocked(&st); err != nil {
		log.Warn().Err(err).Msg("failed to clear remote backup unlinked marker")
	}
}

func (m *Manager) writeRemoteStatus(remote *statusEntry) error {
	statusMu.Lock()
	defer statusMu.Unlock()

	st := m.readStatusLocked()
	if remote.Categories == nil && st.Remote.Categories != nil {
		remote.Categories = st.Remote.Categories
	}
	if remote.LastSuccessAt == "" {
		remote.LastSuccessAt = st.Remote.LastSuccessAt
	}
	if remote.LastSnapshotCreatedAt == "" {
		remote.LastSnapshotCreatedAt = st.Remote.LastSnapshotCreatedAt
	}
	if remote.Availability == "" {
		remote.Availability = st.Remote.Availability
	}
	if remote.AvailabilityCheckedAt == "" {
		remote.AvailabilityCheckedAt = st.Remote.AvailabilityCheckedAt
	}
	if remote.ScheduleEnabledSince == "" {
		remote.ScheduleEnabledSince = st.Remote.ScheduleEnabledSince
	}
	if remote.DeviceName == "" {
		remote.DeviceName = st.Remote.DeviceName
	}
	if remote.LinkedAt == "" {
		remote.LinkedAt = st.Remote.LinkedAt
	}
	if remote.FeaturesCheckedAt == "" {
		remote.FeaturesCheckedAt = st.Remote.FeaturesCheckedAt
		remote.Features = st.Remote.Features
	}
	remote.Unlinked = remote.Unlinked || st.Remote.Unlinked
	st.Remote = *remote
	return m.writeStatusLocked(&st)
}

// parseReliableTime parses a persisted RFC 3339 timestamp, rejecting
// values recorded against an unreliable (pre-2024) clock.
func parseReliableTime(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || !helpers.IsClockReliable(parsed) {
		return time.Time{}, false
	}
	return parsed, true
}

// TrackScheduleStale maintains the persisted record of when remote backup
// scheduling became active and reports whether scheduled backups are
// stale: scheduling active for at least staleAfter with no successful run
// inside that window. Staleness is only judged against a reliable clock.
func (m *Manager) TrackScheduleStale(now time.Time, active bool, staleAfter time.Duration) bool {
	if !helpers.IsClockReliable(now) {
		return false
	}
	statusMu.Lock()
	st := m.readStatusLocked()
	if !active {
		if st.Remote.ScheduleEnabledSince != "" {
			st.Remote.ScheduleEnabledSince = ""
			if err := m.writeStatusLocked(&st); err != nil {
				log.Warn().Err(err).Msg("failed to clear backup schedule activity marker")
			}
		}
		statusMu.Unlock()
		return false
	}
	if _, ok := parseReliableTime(st.Remote.ScheduleEnabledSince); !ok {
		st.Remote.ScheduleEnabledSince = formatTime(now)
		if err := m.writeStatusLocked(&st); err != nil {
			log.Warn().Err(err).Msg("failed to persist backup schedule activity marker")
		}
	}
	remote := st.Remote
	statusMu.Unlock()

	anchor, ok := parseReliableTime(remote.ScheduleEnabledSince)
	if !ok {
		return false
	}
	if lastSuccess, ok := parseReliableTime(remote.LastSuccessAt); ok && lastSuccess.After(anchor) {
		anchor = lastSuccess
	}
	return now.Sub(anchor) >= staleAfter
}

// NotifyScheduleStale posts the deduplicated overdue-backup inbox notice.
func (m *Manager) NotifyScheduleStale() {
	if m.inbox == nil {
		return
	}
	if addErr := m.inbox.Add(
		"Remote backup is overdue",
		inboxservice.WithBody(
			"Scheduled remote backup has not completed in over a week. "+
				"Check the backup status screen for connectivity or linking problems.",
		),
		inboxservice.WithSeverity(inboxservice.SeverityWarning),
		inboxservice.WithCategory(inboxservice.CategoryBackupRemoteStale),
	); addErr != nil {
		log.Warn().Err(addErr).Msg("failed to add stale remote backup inbox message")
	}
}

// HeartbeatCapabilities is the capability document every heartbeat carries:
// what this Core can do for the linked account, and which optional features
// the user has turned on.
func HeartbeatCapabilities(cfg *config.Instance) map[string]any {
	capabilities := map[string]any{
		"backup":              1,
		"backup_object_parts": 1,
		"library_sync":        LibrarySyncCapability(cfg),
		"play_history_sync":   PlayHistorySyncCapability(cfg),
	}
	if cfg.RemoteControlEnabled() {
		capabilities["remote_operations"] = map[string]any{"version": 1, "enabled": true}
	}
	return capabilities
}

// LibrarySyncCapability is the library_sync entry of the heartbeat
// capability document. It is always reported, with enabled false while the
// user has not opted in, so the account can tell a device that turned Library
// sync off from one whose Core does not support it.
func LibrarySyncCapability(cfg *config.Instance) map[string]any {
	return map[string]any{"version": 1, "enabled": cfg.LibrarySyncEnabled()}
}

// PlayHistorySyncCapability is the play_history_sync entry of the heartbeat
// capability document. It is always reported, like library_sync, so the
// account can tell a device that turned Play history sync off from one that
// has nothing new to send.
func PlayHistorySyncCapability(cfg *config.Instance) map[string]any {
	return map[string]any{"version": 1, "enabled": cfg.PlaytimeSyncEnabled()}
}

func (c *remoteClient) heartbeat(
	ctx context.Context, capabilities map[string]any, attempt *attemptReport,
) error {
	body := map[string]any{
		"core_version": config.AppVersion,
		"capabilities": capabilities,
	}
	if attempt != nil {
		body["last_backup_attempt"] = attempt
	}
	return c.doJSON(httpretry.Idempotent(ctx), http.MethodPost, "/v1/device/heartbeat", body, nil)
}

func (c *remoteClient) deviceMe(ctx context.Context) (*remoteDeviceMeResponse, error) {
	var resp remoteDeviceMeResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/device/me", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *remoteClient) checkMissing(ctx context.Context, hashes []string) ([]string, error) {
	missing := make([]string, 0, len(hashes))
	for start := 0; start < len(hashes); start += remoteCheckBatchSize {
		end := start + remoteCheckBatchSize
		if end > len(hashes) {
			end = len(hashes)
		}
		var resp remoteCheckResponse
		req := remoteCheckRequest{Hashes: hashes[start:end]}
		if err := c.retryRateLimited(ctx, func() error {
			resp = remoteCheckResponse{}
			return c.doJSON(httpretry.Idempotent(ctx), http.MethodPost, "/v1/device/backup-objects/check", &req, &resp)
		}); err != nil {
			return nil, err
		}
		missing = append(missing, resp.Missing...)
	}
	return missing, nil
}

func (c *remoteClient) backupStorageUsage(ctx context.Context) (used, quota int64, err error) {
	var resp remoteListResponse
	if err := c.retryRateLimited(ctx, func() error {
		resp = remoteListResponse{}
		return c.doJSONLimit(
			ctx, http.MethodGet, "/v1/device/backups", nil, &resp, remoteManifestResponseLimit,
		)
	}); err != nil {
		return 0, 0, err
	}
	if resp.StorageUsedBytes < 0 || resp.StorageQuotaBytes < 0 {
		return 0, 0, errors.New("remote backup storage response contains negative bytes")
	}
	return resp.StorageUsedBytes, resp.StorageQuotaBytes, nil
}

func ensureRemoteUploadCapacity(used, quota, required int64) error {
	if used < 0 || quota < 0 || required < 0 {
		return errors.New("remote backup capacity values must be nonnegative")
	}
	if used > quota || required > quota-used {
		return &remoteQuotaError{Used: used, Quota: quota, Required: required}
	}
	return nil
}

// remoteQuotaError carries the numbers behind a refusal. Without them every
// quota failure read as "your storage is full", which is a different problem
// from "this one backup is larger than the space left" and points the user at
// a different fix. Neither has anything to do with disk space on the device.
type remoteQuotaError struct {
	Used     int64
	Quota    int64
	Required int64
}

func (e *remoteQuotaError) Error() string {
	return fmt.Sprintf(
		"%s: needs %s, %s free of %s",
		ErrRemoteQuotaExceeded.Error(),
		formatBackupBytes(e.Required), formatBackupBytes(e.remaining()), formatBackupBytes(e.Quota),
	)
}

// Is keeps errors.Is(err, ErrRemoteQuotaExceeded) true for every caller that
// only needs to know the run hit the quota.
func (*remoteQuotaError) Is(target error) bool {
	return errors.Is(target, ErrRemoteQuotaExceeded)
}

func (e *remoteQuotaError) remaining() int64 {
	if e.Quota <= e.Used {
		return 0
	}
	return e.Quota - e.Used
}

// storageFull separates "there is no room at all" from "there is room, but
// not enough for this backup". The first needs old snapshots deleted; the
// second can be helped by backing up less.
func (e *remoteQuotaError) storageFull() bool {
	return e.remaining() == 0
}

// remoteQuotaPriority orders categories by how much of the user's own state
// is lost if they are missing, for deciding what to leave out when a backup
// does not fit. It is deliberately not remoteCategoryRank, which orders packs
// for transfer and puts settings early because grouping them packs better.
func remoteQuotaPriority(category string) int {
	switch category {
	case CategoryZaparoo:
		return 0
	case CategorySaves:
		return 1
	case CategorySavestates:
		return 2
	case CategoryInputs:
		return 3
	case CategorySettings:
		return 4
	default:
		return 100
	}
}

// trimRemotePlanToQuota keeps as much of the plan as the remaining quota
// allows, most valuable file first, and returns the objects it had to leave
// out.
//
// Files, not packs, are chosen: a file is kept only when every pack holding
// one of its missing objects fits, so no quota is spent on a pack that leaves
// every file it serves incomplete. A pack shared by several files counts once
// and is attributed to the most valuable file that needs it, whatever
// category the pack was planned under. Whole packs are kept or dropped
// because a pack is the unit the server stores, so the kept bytes stay exact
// rather than estimated. Zaparoo is mandatory: a snapshot without its user.db
// payload fails manifest validation on restore, so if that will not fit there
// is no useful backup to make and the caller is told the run cannot proceed.
func trimRemotePlanToQuota(
	plan *remotePackPlan, files []FileRef, remaining int64,
) (dropped []remoteObject, ok bool) {
	packOf := make(map[string]int)
	for i := range plan.packs {
		for j := range plan.packs[i].objects {
			packOf[plan.packs[i].objects[j].hash] = i
		}
	}
	type fileNeed struct {
		packs    []int
		bytes    int64
		priority int
	}
	needs := make([]fileNeed, 0, len(files))
	for i := range files {
		need := fileNeed{priority: remoteQuotaPriority(files[i].Category)}
		objects := remoteFileObjects(&files[i])
		for j := range objects {
			idx, planned := packOf[objects[j].hash]
			if !planned || slices.Contains(need.packs, idx) {
				continue
			}
			need.packs = append(need.packs, idx)
			need.bytes += plan.packs[idx].size
		}
		if len(need.packs) > 0 {
			needs = append(needs, need)
		}
	}
	sort.SliceStable(needs, func(a, b int) bool {
		if needs[a].priority != needs[b].priority {
			return needs[a].priority < needs[b].priority
		}
		// Smaller files first inside a category: more of the user's files
		// survive the same number of bytes.
		return needs[a].bytes < needs[b].bytes
	})

	keep := make(map[int]struct{}, len(plan.packs))
	var kept int64
	for i := range needs {
		var extra int64
		for _, idx := range needs[i].packs {
			if _, held := keep[idx]; !held {
				extra += plan.packs[idx].size
			}
		}
		if kept+extra > remaining {
			if needs[i].priority == 0 {
				return nil, false
			}
			continue
		}
		for _, idx := range needs[i].packs {
			keep[idx] = struct{}{}
		}
		kept += extra
	}

	packs := make([]plannedRemotePack, 0, len(keep))
	for i := range plan.packs {
		if _, held := keep[i]; held {
			packs = append(packs, plan.packs[i])
			continue
		}
		dropped = append(dropped, plan.packs[i].objects...)
	}
	plan.packs = packs
	plan.uploadBytes = kept
	return dropped, true
}

func formatBackupBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 3; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGT"[exp])
}

func (m *Manager) uploadMissingWithQuotaPreflight(
	ctx context.Context,
	client *remoteClient,
	files []FileRef,
	missing map[string]struct{},
) (uploadResult, error) {
	plan, err := planRemotePacks(files, missing)
	if err != nil {
		return uploadResult{}, err
	}
	var quotaSkipped []FileRef
	var quotaRemaining int64
	if plan.uploadBytes > 0 {
		used, quota, usageErr := client.backupStorageUsage(ctx)
		if usageErr != nil {
			return uploadResult{}, usageErr
		}
		quotaErr := &remoteQuotaError{Used: used, Quota: quota, Required: plan.uploadBytes}
		quotaRemaining = quotaErr.remaining()
		if capacityErr := ensureRemoteUploadCapacity(used, quota, plan.uploadBytes); capacityErr != nil {
			// A backup that does not fit is not a backup that cannot be made.
			// Keep what the quota allows, most valuable first, and report the
			// rest as skipped rather than losing the run entirely.
			droppedObjects, ok := trimRemotePlanToQuota(&plan, files, quotaRemaining)
			if !ok || len(plan.packs) == 0 {
				return uploadResult{}, capacityErr
			}
			// A file is left out when any of its objects is: the snapshot
			// cannot describe a file the server holds only part of. An object
			// shared with a Zaparoo file takes that file with it, and a backup
			// without its Zaparoo files is not worth making.
			dropped := remoteFilesWithObjects(files, droppedObjects)
			for i := range dropped {
				if remoteQuotaPriority(dropped[i].Category) == 0 {
					return uploadResult{}, capacityErr
				}
			}
			quotaSkipped = dropped
			log.Warn().
				Int("skipped_files", len(dropped)).
				Int64("upload_bytes", plan.uploadBytes).
				Int64("quota_remaining", quotaRemaining).
				Msg("remote backup trimmed to fit remaining quota")
		}
	}
	result, err := client.uploadPackPlan(ctx, &plan, m.pauser)
	if err != nil {
		return result, err
	}
	result.quotaSkipped = quotaSkipped
	result.quotaRemains = quotaRemaining
	return result, nil
}

// planRemotePacks groups the missing objects of files into packs. Objects
// are ordered by category, path and offset, so the parts of one file stay in
// file order and are read sequentially when a pack is built.
func planRemotePacks(files []FileRef, missing map[string]struct{}) (remotePackPlan, error) {
	var plan remotePackPlan
	if len(missing) == 0 {
		return plan, nil
	}
	candidates := make([]remoteObject, 0, len(missing))
	for i := range files {
		objects := remoteFileObjects(&files[i])
		for j := range objects {
			object := &objects[j]
			if _, ok := missing[object.hash]; !ok {
				continue
			}
			// Empty files are never packed: a zero-length range cannot live
			// in a pack, and the server treats the empty object as
			// always-present.
			if object.size == 0 || object.hash == remoteEmptyContentSHA256 {
				continue
			}
			candidates = append(candidates, *object)
		}
	}
	sortRemoteObjects(candidates)

	unique := make([]remoteObject, 0, len(missing))
	seenHashes := make(map[string]struct{}, len(missing))
	for i := range candidates {
		if _, seen := seenHashes[candidates[i].hash]; seen {
			continue
		}
		seenHashes[candidates[i].hash] = struct{}{}
		unique = append(unique, candidates[i])
	}

	var current []remoteObject
	var currentBytes int64
	flush := func() error {
		if len(current) == 0 {
			return nil
		}
		size, err := remotePackEncodedSize(current)
		if err != nil {
			return err
		}
		if size > remoteMaxPackBytes {
			return fmt.Errorf("remote backup pack exceeds maximum size: %d bytes", size)
		}
		if size > math.MaxInt64-plan.uploadBytes {
			return errors.New("remote backup upload size overflow")
		}
		plan.packs = append(plan.packs, plannedRemotePack{objects: current, size: size})
		plan.uploadBytes += size
		current = nil
		currentBytes = 0
		return nil
	}

	for i := range unique {
		object := &unique[i]
		if len(object.file.Parts) == 0 && remoteSingleFilePackExceedsMax(&object.file) {
			log.Warn().Str("path", object.file.RestorePath).Int64("size", object.file.Size).
				Msg("skipping file too large for remote backup")
			plan.skipped = append(plan.skipped, object.file)
			continue
		}
		categoryChanged := len(current) > 0 && current[0].file.Category != object.file.Category
		packFull := len(current) > 0 && currentBytes+object.size > remotePackTargetBytes
		if categoryChanged || packFull {
			if err := flush(); err != nil {
				return plan, err
			}
		}
		current = append(current, *object)
		currentBytes += object.size
	}
	if err := flush(); err != nil {
		return plan, err
	}
	plan.skipped = expandSkippedFiles(files, plan.skipped)
	return plan, nil
}

func (c *remoteClient) uploadPackPlan(
	ctx context.Context,
	plan *remotePackPlan,
	pauser *syncutil.Pauser,
) (uploadResult, error) {
	result := uploadResult{skipped: plan.skipped}
	for i := range plan.packs {
		if waitErr := pauser.Wait(ctx); waitErr != nil {
			return result, fmt.Errorf("uploading remote backup pack: %w", waitErr)
		}
		pack := &plan.packs[i]
		body, packHash, buildErr := buildRemotePack(ctx, pack.objects, pauser)
		if buildErr != nil {
			return result, buildErr
		}
		if int64(len(body)) != pack.size {
			return result, errors.New("remote backup pack size changed after planning")
		}
		var resp remotePackResponse
		uploadPath := "/v1/device/backup-packs/" + packHash
		// PUT-by-content-hash is idempotent, so a rate-limited upload is
		// safe to wait out and retry.
		if uploadErr := c.retryRateLimited(ctx, func() error {
			resp = remotePackResponse{}
			return c.doBytes(ctx, http.MethodPut, uploadPath, body, nil, &resp)
		}); uploadErr != nil {
			return result, uploadErr
		}
		result.packs++
		result.bytesUploaded += int64(len(body))
	}
	return result, nil
}

func (c *remoteClient) uploadMissing(
	ctx context.Context,
	files []FileRef,
	missing map[string]struct{},
	pauser *syncutil.Pauser,
) (uploadResult, error) {
	plan, err := planRemotePacks(files, missing)
	if err != nil {
		return uploadResult{}, err
	}
	return c.uploadPackPlan(ctx, &plan, pauser)
}

func (*remoteRateLimitedError) Error() string { return ErrRemoteRateLimited.Error() }

func (*remoteRateLimitedError) Is(target error) bool { return errors.Is(ErrRemoteRateLimited, target) }

var defaultRateLimitWaits = rateLimitWaits{
	minWait:     remoteRateLimitMinWait,
	defaultWait: remoteRateLimitDefaultWait,
	maxWait:     remoteRateLimitMaxWait,
}

// retryRateLimited runs op, waiting out and retrying rate-limited (429)
// responses instead of failing the operation. The wait honors the server's
// Retry-After when sent, clamped to the client's wait bounds; other errors
// and context cancellation return immediately.
func (c *remoteClient) retryRateLimited(ctx context.Context, op func() error) error {
	for attempt := 1; ; attempt++ {
		err := op()
		var rateLimited *remoteRateLimitedError
		if err == nil || !errors.As(err, &rateLimited) || attempt >= remoteRateLimitMaxAttempts {
			return err
		}
		wait := rateLimited.retryAfter
		if wait <= 0 {
			wait = c.retryWaits.defaultWait
		}
		wait = min(max(wait, c.retryWaits.minWait), c.retryWaits.maxWait)
		log.Info().Dur("wait", wait).Int("attempt", attempt).
			Msg("remote backup server rate limited request, waiting to retry")
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("waiting out remote backup rate limit: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *remoteClient) doJSON(ctx context.Context, method, path string, body, out any) error {
	return c.doJSONLimit(ctx, method, path, body, out, helpers.MaxResponseBodySize)
}

// doJSONLimit is doJSON with an explicit response-size limit, for the calls
// whose responses carry a full snapshot manifest (commit and snapshot GET) —
// those can far exceed the default cap on file-heavy devices.
func (c *remoteClient) doJSONLimit(
	ctx context.Context,
	method, path string,
	body, out any,
	responseLimit int64,
) error {
	var reader io.Reader
	var requestBytes int64
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding remote backup request: %w", err)
		}
		requestBytes = int64(len(data))
		reader = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, remoteTransferTimeout(requestBytes))
	defer cancel()
	return c.doRaw(ctx, method, path, reader, "application/json", func(resp *http.Response) error {
		if out == nil {
			return nil
		}
		limitedBody := io.LimitReader(resp.Body, responseLimit)
		if err := json.NewDecoder(limitedBody).Decode(out); err != nil {
			return fmt.Errorf("decoding remote backup response: %w", err)
		}
		return nil
	})
}

func (c *remoteClient) doBytes(
	ctx context.Context,
	method, path string,
	body []byte,
	headers http.Header,
	out any,
) error {
	ctx, cancel := context.WithTimeout(ctx, remoteTransferTimeout(int64(len(body))))
	defer cancel()
	reader := bytes.NewReader(body)
	contentType := "application/octet-stream"
	return c.doRawHeaders(ctx, method, path, reader, contentType, headers, func(resp *http.Response) error {
		if out == nil {
			return nil
		}
		limitedBody := io.LimitReader(resp.Body, helpers.MaxResponseBodySize)
		if err := json.NewDecoder(limitedBody).Decode(out); err != nil {
			return fmt.Errorf("decoding remote backup response: %w", err)
		}
		return nil
	})
}

func (c *remoteClient) doRaw(
	ctx context.Context,
	method, requestPath string,
	body io.Reader,
	contentType string,
	onOK func(*http.Response) error,
) error {
	return c.doRawHeaders(ctx, method, requestPath, body, contentType, nil, onOK)
}

// doRawHeaders is doRaw with extra request headers. The headers cannot
// replace the credential, device or content type headers.
func (c *remoteClient) doRawHeaders(
	ctx context.Context,
	method, requestPath string,
	body io.Reader,
	contentType string,
	headers http.Header,
	onOK func(*http.Response) error,
) error {
	endpoint, err := remoteEndpoint(c.baseURL, requestPath)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("creating remote backup request: %w", err)
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	req.Header.Set(zapscript.HeaderZaparooOS, runtime.GOOS)
	req.Header.Set(zapscript.HeaderZaparooArch, runtime.GOARCH)
	req.Header.Set(zapscript.HeaderZaparooPlatform, c.platform)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	//nolint:gosec // URL is the validated online base URL or the HTTPS default.
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("contacting remote backup server: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("failed to close remote backup response")
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusUnauthorized && c.onUnauthorized != nil {
			c.onUnauthorized()
		}
		return remoteStatusError(resp)
	}
	return onOK(resp)
}

func remoteBackupPath(id string) string {
	escapedID := url.PathEscape(id)
	if id == "." || id == ".." {
		escapedID = strings.ReplaceAll(escapedID, ".", "%2E")
	}
	return "/v1/device/backups/" + escapedID
}

// remoteEndpoint joins a request path, with an optional query after "?", onto
// the base URL. Callers escape path segments themselves, so a literal "?" only
// ever starts the query.
func remoteEndpoint(baseURL, requestPathAndQuery string) (string, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid remote backup base URL: %w", err)
	}
	requestPath, rawQuery, _ := strings.Cut(requestPathAndQuery, "?")
	base.RawQuery = rawQuery
	decodedRequestPath, err := url.PathUnescape(requestPath)
	if err != nil {
		return "", fmt.Errorf("invalid remote backup request path: %w", err)
	}
	basePath := strings.TrimRight(base.Path, "/")
	baseEscapedPath := strings.TrimRight(base.EscapedPath(), "/")
	base.Path = basePath + decodedRequestPath
	base.RawPath = baseEscapedPath + requestPath
	return base.String(), nil
}

func remoteStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, helpers.MaxResponseBodySize))
	var apiErr remoteAPIError
	_ = json.Unmarshal(body, &apiErr)
	// Route-level 429s carry a plain-text body with a Retry-After header;
	// handler-level ones carry the JSON rate_limited code. Both surface as
	// a typed error so callers can wait the request out and retry.
	if resp.StatusCode == http.StatusTooManyRequests || apiErr.Error.Code == "rate_limited" {
		return &remoteRateLimitedError{retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	result := &APIError{
		Status:  resp.StatusCode,
		Code:    apiErr.Error.Code,
		Message: apiErr.Error.Message,
		Fields:  apiErr.Error.Fields,
	}
	switch apiErr.Error.Code {
	case "not_available":
		result.sentinel = ErrRemoteNotAvailable
	case "quota_exceeded":
		result.sentinel = ErrRemoteQuotaExceeded
	case "payload_too_large":
		result.sentinel = errRemotePayloadTooLarge
	case "missing_objects":
		result.sentinel = errRemoteMissingObjects
	case "backup_too_large":
		result.sentinel = errRemoteBackupTooLarge
	case "integrity_mismatch":
		result.sentinel = errRemoteIntegrityRetry
	}
	if result.sentinel == nil && resp.StatusCode == http.StatusUnauthorized {
		result.sentinel = ErrRemoteUnlinked
	}
	if result.Message == "" {
		result.Message = strings.TrimSpace(string(body))
	}
	if result.Message == "" {
		result.Message = resp.Status
	}
	return result
}

// parseRetryAfter reads a Retry-After header's delay-seconds form; absent
// or malformed values yield zero and the caller applies its default wait.
func parseRetryAfter(raw string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds < 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func hashRemoteFiles(ctx context.Context, files []FileRef, pauser *syncutil.Pauser) ([]FileRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("hashing remote backup sources: %w", err)
	}
	out := make([]FileRef, len(files))
	copy(out, files)
	for i := range out {
		if err := pauser.Wait(ctx); err != nil {
			return nil, fmt.Errorf("hashing remote backup sources: %w", err)
		}
		f, err := openSourceContext(ctx, &out[i])
		if err != nil {
			if errors.Is(err, errSourceIdentityChanged) {
				return nil, fmt.Errorf("%w: %w", errRemoteIntegrityRetry, err)
			}
			return nil, err
		}
		hash := sha256.New()
		limited := &io.LimitedReader{R: &contextReader{ctx: ctx, reader: f}, N: out[i].Size + 1}
		size, copyErr := io.Copy(hash, limited)
		closeErr := f.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("hashing %s: %w", out[i].RestorePath, copyErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("closing %s: %w", out[i].RestorePath, closeErr)
		}
		if size != out[i].Size {
			return nil, fmt.Errorf("%w: source size changed for %s", errRemoteIntegrityRetry, out[i].RestorePath)
		}
		out[i].SHA256 = hex.EncodeToString(hash.Sum(nil))
	}
	return out, nil
}

func verifyRemoteSources(ctx context.Context, files []FileRef, pauser *syncutil.Pauser) error {
	verified, err := hashRemoteFiles(ctx, files, pauser)
	if err != nil {
		return err
	}
	for i := range files {
		if verified[i].Size != files[i].Size || verified[i].SHA256 != files[i].SHA256 {
			return fmt.Errorf("%w: source changed for %s", errRemoteIntegrityRetry, files[i].RestorePath)
		}
	}
	return nil
}

func sortRemoteObjects(objects []remoteObject) {
	sort.Slice(objects, func(i, j int) bool {
		left, right := &objects[i], &objects[j]
		leftRank := remoteCategoryRank(left.file.Category)
		rightRank := remoteCategoryRank(right.file.Category)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if left.file.RestorePath != right.file.RestorePath {
			return left.file.RestorePath < right.file.RestorePath
		}
		if left.offset != right.offset {
			return left.offset < right.offset
		}
		return left.hash < right.hash
	})
}

func remoteCategoryRank(category string) int {
	switch category {
	case CategoryZaparoo:
		return 0
	case CategorySettings:
		return 1
	case CategoryInputs:
		return 2
	case CategorySaves:
		return 3
	case CategorySavestates:
		return 4
	default:
		return 100
	}
}

func remoteSingleFilePackExceedsMax(file *FileRef) bool {
	size, err := remotePackEncodedSize([]remoteObject{{hash: file.SHA256, size: file.Size}})
	return err != nil || size > remoteMaxPackBytes
}

func remotePackEncodedSize(objects []remoteObject) (int64, error) {
	footer := make([]packFooterEntry, 0, len(objects))
	var payloadBytes int64
	for i := range objects {
		object := &objects[i]
		if object.size < 0 || object.size > math.MaxInt64-payloadBytes {
			return 0, errors.New("remote backup pack size overflow")
		}
		footer = append(footer, packFooterEntry{
			Hash: object.hash, Offset: payloadBytes, Length: object.size,
		})
		payloadBytes += object.size
	}
	footerData, err := json.Marshal(footer)
	if err != nil {
		return 0, fmt.Errorf("encoding remote backup pack footer: %w", err)
	}
	overhead := int64(len(footerData)) + remotePackFooterTrailerSize
	if overhead > math.MaxInt64-payloadBytes {
		return 0, errors.New("remote backup pack size overflow")
	}
	return payloadBytes + overhead, nil
}

// packSource is the source file a pack is being read from. Consecutive
// objects of one file in file order are read from the same open source, so
// the parts of a chunked file cost one sequential read.
type packSource struct {
	reader   io.Reader
	closer   io.Closer
	file     *FileRef
	position int64
}

func (s *packSource) close() error {
	if s.closer == nil {
		return nil
	}
	path := s.file.RestorePath
	err := s.closer.Close()
	*s = packSource{}
	if err != nil {
		return fmt.Errorf("closing %s: %w", path, err)
	}
	return nil
}

// reaches reports whether the open source is object's file at or before
// object's offset, so reading on from it gets to the object without opening
// the file again.
func (s *packSource) reaches(object *remoteObject) bool {
	return s.closer != nil && s.file.Category == object.file.Category &&
		s.file.RestorePath == object.file.RestorePath && s.position <= object.offset
}

// open opens object's file and skips to its offset.
func (s *packSource) open(ctx context.Context, object *remoteObject) error {
	file := object.file
	opened, err := openSourceContext(ctx, &file)
	if err != nil {
		if errors.Is(err, errSourceIdentityChanged) {
			return fmt.Errorf("%w: %w", errRemoteIntegrityRetry, err)
		}
		return err
	}
	*s = packSource{reader: &contextReader{ctx: ctx, reader: opened}, closer: opened, file: &file}
	return s.skipTo(object.offset)
}

// skipTo moves the source forward to offset. The sources do not seek, so the
// bytes in between, such as parts the server already holds, are read and
// discarded.
func (s *packSource) skipTo(offset int64) error {
	if offset == s.position {
		return nil
	}
	skipped, err := io.CopyN(io.Discard, s.reader, offset-s.position)
	s.position += skipped
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("reading %s: %w", s.file.RestorePath, err)
	}
	if s.position != offset {
		return fmt.Errorf("%w: source changed for %s", errRemoteIntegrityRetry, s.file.RestorePath)
	}
	return nil
}

func buildRemotePack(
	ctx context.Context, objects []remoteObject, pauser *syncutil.Pauser,
) (body []byte, packHash string, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", fmt.Errorf("building remote backup pack: %w", ctxErr)
	}
	uniqueObjects := make([]remoteObject, 0, len(objects))
	seen := make(map[string]struct{}, len(objects))
	for i := range objects {
		if _, ok := seen[objects[i].hash]; ok {
			continue
		}
		seen[objects[i].hash] = struct{}{}
		uniqueObjects = append(uniqueObjects, objects[i])
	}
	encodedSize, sizeErr := remotePackEncodedSize(uniqueObjects)
	if sizeErr != nil {
		return nil, "", sizeErr
	}
	if encodedSize > remoteMaxPackBytes {
		return nil, "", fmt.Errorf("remote backup pack exceeds maximum size: %d bytes", encodedSize)
	}
	// Preallocate the final pack and stream sources into it so a large
	// pack-of-one never creates a second full-file copy in memory.
	var buf bytes.Buffer
	buf.Grow(int(encodedSize))
	footer := make([]packFooterEntry, 0, len(uniqueObjects))
	var source packSource
	defer func() {
		if closeErr := source.close(); closeErr != nil && err == nil {
			body, packHash, err = nil, "", closeErr
		}
	}()
	for i := range uniqueObjects {
		object := &uniqueObjects[i]
		if waitErr := pauser.Wait(ctx); waitErr != nil {
			return nil, "", fmt.Errorf("building remote backup pack: %w", waitErr)
		}
		if source.reaches(object) {
			if skipErr := source.skipTo(object.offset); skipErr != nil {
				return nil, "", skipErr
			}
		} else {
			if closeErr := source.close(); closeErr != nil {
				return nil, "", closeErr
			}
			if openErr := source.open(ctx, object); openErr != nil {
				return nil, "", openErr
			}
		}
		offset, copyErr := appendPackObject(&buf, &source, object)
		if copyErr != nil {
			return nil, "", copyErr
		}
		footer = append(footer, packFooterEntry{
			Hash: object.hash, Offset: offset, Length: object.size,
		})
	}
	if closeErr := source.close(); closeErr != nil {
		return nil, "", closeErr
	}
	footerData, err := json.Marshal(footer)
	if err != nil {
		return nil, "", fmt.Errorf("encoding remote backup pack footer: %w", err)
	}
	_, _ = buf.Write(footerData)
	if len(footerData) > remoteMaxPackBytes {
		return nil, "", errors.New("remote backup pack footer exceeds maximum size")
	}
	var trailer [4]byte
	//nolint:gosec // len(footerData) is capped by remoteMaxPackBytes above.
	binary.BigEndian.PutUint32(trailer[:], uint32(len(footerData)))
	_, _ = buf.Write(trailer[:])
	body = buf.Bytes()
	if int64(len(body)) != encodedSize {
		return nil, "", errors.New("remote backup pack size changed while building")
	}
	sum := sha256.Sum256(body)
	return body, hex.EncodeToString(sum[:]), nil
}

// appendPackObject copies object from source into buf, verifies its hash,
// and returns the offset it starts at in buf. Reading the last object of a
// file also checks the file has not grown, and closes it.
func appendPackObject(buf *bytes.Buffer, source *packSource, object *remoteObject) (int64, error) {
	path := object.file.RestorePath
	offset := int64(buf.Len())
	hasher := sha256.New()
	limited := &io.LimitedReader{R: source.reader, N: object.size}
	written, err := io.Copy(io.MultiWriter(buf, hasher), limited)
	source.position += written
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", path, err)
	}
	if written != object.size || hex.EncodeToString(hasher.Sum(nil)) != object.hash {
		return 0, fmt.Errorf("%w: source changed for %s", errRemoteIntegrityRetry, path)
	}
	if source.position != object.file.Size {
		return offset, nil
	}
	var extra [1]byte
	extraSize, extraErr := source.reader.Read(extra[:])
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		return 0, fmt.Errorf("checking %s size: %w", path, extraErr)
	}
	if extraSize != 0 {
		return 0, fmt.Errorf("%w: source changed for %s", errRemoteIntegrityRetry, path)
	}
	if err := source.close(); err != nil {
		return 0, err
	}
	return offset, nil
}

func remoteCategories(files []FileRef) map[string][]remoteManifestEntry {
	categories := make(map[string][]remoteManifestEntry)
	for i := range files {
		file := &files[i]
		categories[file.Category] = append(categories[file.Category], remoteManifestEntry{
			Path:   file.RestorePath,
			SHA256: file.SHA256,
			Size:   file.Size,
			Parts:  file.Parts,
		})
	}
	for category := range categories {
		entries := categories[category]
		sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
		categories[category] = entries
	}
	return categories
}

func remoteCategorySummaries(files []FileRef) map[string]remoteCategorySummary {
	out := make(map[string]remoteCategorySummary)
	for i := range files {
		file := &files[i]
		entry := out[file.Category]
		entry.Files++
		entry.Bytes += file.Size
		out[file.Category] = entry
	}
	return out
}

func remoteCategoriesToStatus(
	in map[string]remoteCategorySummary,
) map[string]models.BackupCategoryStatus {
	out := map[string]models.BackupCategoryStatus{
		CategoryZaparoo:    {Enabled: true},
		CategorySettings:   {Enabled: true},
		CategoryInputs:     {Enabled: true},
		CategorySaves:      {Enabled: true},
		CategorySavestates: {Enabled: true},
	}
	for category, summary := range in {
		out[category] = models.BackupCategoryStatus{
			Files: summary.Files, Bytes: summary.Bytes, Enabled: true,
		}
	}
	return out
}

func stringSet(items []string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		out[item] = struct{}{}
	}
	return out
}

func remoteBackupToInfo(resp *remoteBackupResponse) RemoteBackupInfo {
	info := RemoteBackupInfo{
		ID:            resp.ID,
		BackupType:    resp.BackupType,
		SchemaVersion: resp.SchemaVersion,
		Incompatible:  resp.SchemaVersion > remoteSchemaVersion,
		CoreVersion:   resp.CoreVersion,
		Platform:      resp.Platform,
		ManifestHash:  resp.ManifestHash,
		SizeBytes:     resp.SizeBytes,
		Categories:    resp.Categories,
		Manifest:      resp.Manifest,
		CreatedAt:     resp.CreatedAt,
		VerifiedAt:    resp.VerifiedAt,
		RestoredAt:    resp.RestoredAt,
		syncedState:   resp.LibraryStateSince,
		syncedDecks:   resp.LibraryDecksSince,
	}
	if info.Categories == nil {
		info.Categories = map[string]remoteCategorySummary{}
	}
	if resp.SourceDevice != nil {
		info.SourceDevice = &RemoteBackupSourceDevice{
			ID:       resp.SourceDevice.ID,
			Name:     resp.SourceDevice.Name,
			Platform: resp.SourceDevice.Platform,
			Linked:   resp.SourceDevice.Linked,
			Current:  resp.SourceDevice.Current,
		}
	}
	return info
}

func validateCommittedRemoteBackup(
	resp *remoteBackupResponse,
	expectedFiles []FileRef,
	expectedPlatform, expectedType string,
	expectedSchema int,
) error {
	manifest, err := validateRemoteManifestResponse(resp, expectedPlatform)
	if err != nil {
		return err
	}
	if resp.ID == "" || resp.SchemaVersion != expectedSchema {
		return errors.New("remote backup commit response metadata mismatch")
	}
	// A deduplicated commit returns the existing snapshot, which may have
	// been created by a run of a different type (e.g. a manual run whose
	// content matches the scheduled snapshot). Manifest equality is what
	// matters; only fresh commits must echo the requested type.
	if !resp.Deduplicated && resp.BackupType != expectedType {
		return errors.New("remote backup commit response metadata mismatch")
	}
	actualFiles := remoteManifestFiles(manifest)
	if !remoteFilesEqual(actualFiles, expectedFiles) {
		return errors.New("remote backup commit manifest does not match verified snapshot")
	}
	return nil
}

// canonicalRemoteManifest rebuilds the canonical manifest bytes and their
// sha256 hex exactly as the server does when computing manifest_hash: empty
// categories dropped, entries sorted by path, and the format/categories
// shape marshaled compactly (json.Marshal sorts map keys, so the result is
// deterministic).
func canonicalRemoteManifest(
	categories map[string][]remoteManifestEntry,
) (manifest []byte, manifestHash string, err error) {
	sorted := make(map[string][]remoteManifestEntry, len(categories))
	for category, entries := range categories {
		if len(entries) == 0 {
			continue
		}
		copied := make([]remoteManifestEntry, len(entries))
		copy(copied, entries)
		sort.Slice(copied, func(i, j int) bool { return copied[i].Path < copied[j].Path })
		sorted[category] = copied
	}
	data, err := json.Marshal(remoteManifest{Format: remoteManifestFormat, Categories: sorted})
	if err != nil {
		return nil, "", fmt.Errorf("marshaling canonical remote manifest: %w", err)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func validateRemoteManifestResponse(
	resp *remoteBackupResponse, expectedPlatform string,
) (*remoteManifest, error) {
	if resp.Platform == nil || *resp.Platform != expectedPlatform {
		return nil, fmt.Errorf("remote backup platform does not match %q", expectedPlatform)
	}
	manifest, err := remoteManifestFromResponse(resp)
	if err != nil {
		return nil, err
	}
	// The server stores manifests in a JSONB column, which does not
	// preserve the committed bytes (key order and whitespace change on the
	// way back out), so the hash must be recomputed over the canonical
	// form rather than the wire bytes.
	_, canonicalHash, err := canonicalRemoteManifest(manifest.Categories)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(canonicalHash, resp.ManifestHash) {
		return nil, errors.New("remote backup manifest hash mismatch")
	}
	files := remoteManifestFiles(manifest)
	if len(files) > maxArchiveEntries-1 {
		return nil, fmt.Errorf("remote backup has too many files: %d", len(files))
	}
	var total int64
	seen := make(map[string]struct{}, len(files))
	for i := range files {
		file := &files[i]
		if !knownCategory(file.Category) {
			return nil, fmt.Errorf("unknown remote backup category: %s", file.Category)
		}
		key := file.Category + "\x00" + file.RestorePath
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate remote backup path: %s", file.RestorePath)
		}
		seen[key] = struct{}{}
		if file.Size < 0 || file.Size > math.MaxInt64-total {
			return nil, errors.New("remote backup manifest size overflow")
		}
		if file.Size > 0 && len(file.Parts) == 0 && remoteSingleFilePackExceedsMax(file) {
			return nil, fmt.Errorf("remote backup object exceeds supported pack size: %s", file.RestorePath)
		}
		total += file.Size
	}
	if err := validateRemoteManifestParts(files, resp.SchemaVersion); err != nil {
		return nil, err
	}
	if total != resp.SizeBytes || !remoteSummariesEqual(resp.Categories, remoteCategorySummaries(files)) {
		return nil, errors.New("remote backup manifest summary mismatch")
	}
	return manifest, nil
}

// validateRemoteManifestParts checks chunked entries against the limits the
// server enforces on commit, so a restore never trusts a part list that
// could not have been committed: parts only under a schema that has them,
// 2..remoteMaxFileParts parts on an entry of at least remoteChunkThreshold
// bytes, each a non-empty content hash of 1..remoteMaxPartSize bytes, part
// sizes summing to the entry size, and at most remoteMaxCommitParts in all.
func validateRemoteManifestParts(files []FileRef, schemaVersion int) error {
	totalParts := 0
	for i := range files {
		file := &files[i]
		if file.Parts == nil {
			continue
		}
		if schemaVersion < remoteSchemaVersionParts {
			return fmt.Errorf("remote backup schema %d cannot have parts: %s", schemaVersion, file.RestorePath)
		}
		if file.Size < remoteChunkThreshold || len(file.Parts) < 2 || len(file.Parts) > remoteMaxFileParts {
			return fmt.Errorf("remote backup entry has invalid parts: %s", file.RestorePath)
		}
		totalParts += len(file.Parts)
		if totalParts > remoteMaxCommitParts {
			return fmt.Errorf("remote backup has too many parts: exceeds %d", remoteMaxCommitParts)
		}
		var sum int64
		for _, part := range file.Parts {
			if !isContentHash(part.SHA256) || part.SHA256 == remoteEmptyContentSHA256 ||
				part.Size <= 0 || part.Size > remoteMaxPartSize {
				return fmt.Errorf("remote backup entry has invalid parts: %s", file.RestorePath)
			}
			if part.Size > math.MaxInt64-sum {
				return errors.New("remote backup manifest size overflow")
			}
			sum += part.Size
		}
		if sum != file.Size {
			return fmt.Errorf("remote backup entry parts do not match its size: %s", file.RestorePath)
		}
	}
	return nil
}

func remoteFilesEqual(actual, expected []FileRef) bool {
	if len(actual) != len(expected) {
		return false
	}
	expectedByPath := make(map[string]*FileRef, len(expected))
	for i := range expected {
		expectedByPath[expected[i].Category+"\x00"+expected[i].RestorePath] = &expected[i]
	}
	for i := range actual {
		want, ok := expectedByPath[actual[i].Category+"\x00"+actual[i].RestorePath]
		if !ok || want.SHA256 != actual[i].SHA256 || want.Size != actual[i].Size ||
			!slices.Equal(want.Parts, actual[i].Parts) {
			return false
		}
	}
	return true
}

func remoteSummariesEqual(
	actual, expected map[string]remoteCategorySummary,
) bool {
	if len(actual) != len(expected) {
		return false
	}
	for category, want := range expected {
		if got, ok := actual[category]; !ok || got != want {
			return false
		}
	}
	return true
}

func remoteManifestFromResponse(resp *remoteBackupResponse) (*remoteManifest, error) {
	if len(resp.Manifest) == 0 {
		return nil, errors.New("remote backup response missing manifest")
	}
	var manifest remoteManifest
	if err := json.Unmarshal(resp.Manifest, &manifest); err != nil {
		return nil, fmt.Errorf("decoding remote backup manifest: %w", err)
	}
	if manifest.Format != remoteManifestFormat {
		return nil, fmt.Errorf("unsupported remote backup manifest format: %s", manifest.Format)
	}
	return &manifest, nil
}

func remoteManifestFiles(manifest *remoteManifest) []FileRef {
	var files []FileRef
	for category, entries := range manifest.Categories {
		for _, entry := range entries {
			archivePath := platformArchive(entry.Path)
			if category == CategoryZaparoo {
				archivePath = zaparooArchive(entry.Path)
			}
			files = append(files, FileRef{
				Category:    category,
				ArchivePath: archivePath,
				RestorePath: entry.Path,
				SHA256:      entry.SHA256,
				Size:        entry.Size,
				Parts:       entry.Parts,
			})
		}
	}
	return files
}

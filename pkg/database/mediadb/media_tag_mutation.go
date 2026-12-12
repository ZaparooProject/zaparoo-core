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

package mediadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
)

type resolvedMediaTag struct {
	tagDBID     int64
	tagTypeDBID int64
	isExclusive bool
}

const refreshMediaTagCacheSQL = `
	WITH tag_count AS (
		SELECT
			(SELECT COUNT(*)
			 FROM MediaTags mt
			 JOIN Media m ON m.DBID = mt.MediaDBID
			 WHERE mt.TagDBID = ? AND m.SystemDBID = ? AND m.IsMissing = 0)
			+
			(SELECT COUNT(*)
			 FROM MediaTitleTags mtt
			 JOIN MediaTitles mtl ON mtl.DBID = mtt.MediaTitleDBID
			 WHERE mtt.TagDBID = ? AND mtl.SystemDBID = ?
			   AND EXISTS (
				   SELECT 1 FROM Media m
				   WHERE m.MediaTitleDBID = mtl.DBID AND m.IsMissing = 0
			   )) AS Count
	)
	INSERT INTO SystemTagsCache (SystemDBID, TagDBID, TagType, Tag, Count)
	SELECT ?, t.DBID, tt.Type, t.Tag, tag_count.Count
	FROM Tags t
	JOIN TagTypes tt ON tt.DBID = t.TypeDBID
	CROSS JOIN tag_count
	WHERE t.DBID = ? AND tag_count.Count > 0`

// UpdateMediaTags mutates file-level tags and refreshes only affected cache
// aggregates. Removals run before additions, so an addition wins when the same
// tag appears in both lists.
func (db *MediaDB) UpdateMediaTags(
	ctx context.Context,
	mediaDBID int64,
	remove []database.MediaTagRef,
	add []database.MediaTagRef,
) error {
	return db.UpdateMediaTagsBatch(ctx, []database.MediaTagUpdate{
		{MediaDBID: mediaDBID, Remove: remove, Add: add},
	})
}

// UpdateMediaTagsBatch applies several files' tag edits in one transaction,
// with the cache invalidation UpdateMediaTags does run once for the batch.
func (db *MediaDB) UpdateMediaTagsBatch(ctx context.Context, updates []database.MediaTagUpdate) error {
	pending := make([]database.MediaTagUpdate, 0, len(updates))
	versionInput := false
	for i := range updates {
		if len(updates[i].Remove) > 0 || len(updates[i].Add) > 0 {
			pending = append(pending, updates[i])
		}
		versionInput = versionInput || versionInputTagRefs(updates[i].Remove) || versionInputTagRefs(updates[i].Add)
	}
	if versionInput {
		defer db.noteMetadataWrite()
	}
	if len(pending) == 0 {
		return nil
	}

	systemIDs, cacheChanged, err := db.applyMediaTagMutations(ctx, pending)
	if err != nil {
		return err
	}
	if !cacheChanged {
		return nil
	}
	db.browseListings.Clear()

	// SQL cache rows were updated transactionally. Drop process and persisted
	// snapshots so no pre-mutation aggregate survives this generation.
	db.inMemoryTagCache.Store(nil)
	clearUtilityTagCache()
	if persistErr := db.PersistTagCache(); persistErr != nil {
		log.Warn().Err(persistErr).Strs("systems", systemIDs).
			Msg("failed to remove stale persisted tag cache after media tag update")
	}
	return nil
}

func (db *MediaDB) applyMediaTagMutations(
	ctx context.Context,
	updates []database.MediaTagUpdate,
) (systemIDs []string, cacheChanged bool, err error) {
	db.sqlMu.Lock()
	defer db.sqlMu.Unlock()

	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return nil, false, ErrNullSQL
	}
	if db.inTransaction {
		return nil, false, ErrTransactionActive
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("begin media tag transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Affected tags per system, and each system's ID for the slug cache.
	affected := make(map[int64]map[int64]struct{})
	systemIDByDBID := make(map[int64]string)
	for i := range updates {
		update := &updates[i]
		var systemDBID int64
		var systemID string
		if err = tx.QueryRowContext(ctx, `
			SELECT m.SystemDBID, s.SystemID
			FROM Media m
			JOIN Systems s ON s.DBID = m.SystemDBID
			WHERE m.DBID = ?`, update.MediaDBID).Scan(&systemDBID, &systemID); err != nil {
			return nil, false, fmt.Errorf("resolve media tag system: %w", err)
		}
		tagDBIDs, ok := affected[systemDBID]
		if !ok {
			tagDBIDs = make(map[int64]struct{}, len(update.Remove)+len(update.Add))
			affected[systemDBID] = tagDBIDs
			systemIDByDBID[systemDBID] = systemID
		}
		if removeErr := removeMediaTags(ctx, tx, update.MediaDBID, update.Remove, tagDBIDs); removeErr != nil {
			return nil, false, removeErr
		}
		if addErr := addMediaTags(ctx, tx, update.MediaDBID, update.Add, tagDBIDs); addErr != nil {
			return nil, false, addErr
		}
	}

	for systemDBID, tagDBIDs := range affected {
		if len(tagDBIDs) == 0 {
			continue
		}
		cacheReady, cacheErr := systemTagCacheReady(ctx, tx, systemDBID)
		if cacheErr != nil {
			return nil, false, cacheErr
		}
		if cacheReady {
			for tagDBID := range tagDBIDs {
				if refreshErr := refreshMediaTagCache(ctx, tx, systemDBID, tagDBID); refreshErr != nil {
					return nil, false, refreshErr
				}
			}
		}
		systemIDs = append(systemIDs, systemIDByDBID[systemDBID])
	}
	if len(systemIDs) == 0 {
		return nil, false, nil
	}

	if _, err = tx.ExecContext(ctx, "DELETE FROM MediaCountCache"); err != nil {
		return nil, false, fmt.Errorf("invalidate media count cache after tag update: %w", err)
	}
	for _, systemID := range systemIDs {
		if _, err = tx.ExecContext(ctx,
			"DELETE FROM SlugResolutionCache WHERE SystemID = ?", systemID,
		); err != nil {
			return nil, false, fmt.Errorf("invalidate slug cache after tag update: %w", err)
		}
	}

	if _, err = tx.ExecContext(ctx, `
		INSERT INTO DBConfig(Name, Value) VALUES (?, '1')
		ON CONFLICT(Name) DO UPDATE SET Value = CAST(DBConfig.Value AS INTEGER) + 1
	`, database.DeviceStateKeyMediaPreferencesRevision); err != nil {
		return nil, false, fmt.Errorf("advance media projection revision: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit media tag transaction: %w", err)
	}
	committed = true
	return systemIDs, true, nil
}

func removeMediaTags(
	ctx context.Context,
	tx *sql.Tx,
	mediaDBID int64,
	refs []database.MediaTagRef,
	affectedTagDBIDs map[int64]struct{},
) error {
	for _, ref := range refs {
		resolved, found, err := findOrCreateMediaTag(ctx, tx, ref, false)
		if err != nil {
			return fmt.Errorf("resolve media tag %s:%s for removal: %w", ref.Type, ref.Tag, err)
		}
		if !found {
			continue
		}
		if _, err = tx.ExecContext(ctx,
			"DELETE FROM MediaTags WHERE MediaDBID = ? AND TagDBID = ?", mediaDBID, resolved.tagDBID,
		); err != nil {
			return fmt.Errorf("remove media tag %s:%s: %w", ref.Type, ref.Tag, err)
		}
		affectedTagDBIDs[resolved.tagDBID] = struct{}{}
	}
	return nil
}

func addMediaTags(
	ctx context.Context,
	tx *sql.Tx,
	mediaDBID int64,
	refs []database.MediaTagRef,
	affectedTagDBIDs map[int64]struct{},
) error {
	for _, ref := range refs {
		resolved, _, err := findOrCreateMediaTag(ctx, tx, ref, true)
		if err != nil {
			return fmt.Errorf("resolve media tag %s:%s for addition: %w", ref.Type, ref.Tag, err)
		}
		if resolved.isExclusive {
			if err = removeExclusiveMediaTags(
				ctx, tx, mediaDBID, resolved.tagTypeDBID, affectedTagDBIDs,
			); err != nil {
				return fmt.Errorf("replace media tag type %s: %w", ref.Type, err)
			}
		}
		if _, err = tx.ExecContext(ctx, insertMediaTagSQL, mediaDBID, resolved.tagDBID); err != nil {
			return fmt.Errorf("add media tag %s:%s: %w", ref.Type, ref.Tag, err)
		}
		if _, err = releaseMediaTagClaims(ctx, tx, mediaDBID, resolved.tagDBID); err != nil {
			return err
		}
		affectedTagDBIDs[resolved.tagDBID] = struct{}{}
	}
	return nil
}

func removeExclusiveMediaTags(
	ctx context.Context,
	tx *sql.Tx,
	mediaDBID int64,
	tagTypeDBID int64,
	affectedTagDBIDs map[int64]struct{},
) error {
	rows, err := tx.QueryContext(ctx, `
		DELETE FROM MediaTags
		WHERE MediaDBID = ?
		  AND TagDBID IN (SELECT DBID FROM Tags WHERE TypeDBID = ?)
		RETURNING TagDBID`, mediaDBID, tagTypeDBID)
	if err != nil {
		return fmt.Errorf("delete existing exclusive media tags: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var tagDBID int64
		if err = rows.Scan(&tagDBID); err != nil {
			return fmt.Errorf("scan replaced exclusive media tag: %w", err)
		}
		affectedTagDBIDs[tagDBID] = struct{}{}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("iterate replaced exclusive media tags: %w", err)
	}
	return nil
}

func findOrCreateMediaTag(
	ctx context.Context,
	tx *sql.Tx,
	ref database.MediaTagRef,
	create bool,
) (resolvedMediaTag, bool, error) {
	if ref.Type == "" || ref.Tag == "" {
		return resolvedMediaTag{}, false, errors.New("media tag type and value are required")
	}
	if create {
		if err := tags.ValidateTagValue(tags.TagType(ref.Type), ref.Tag); err != nil {
			return resolvedMediaTag{}, false, fmt.Errorf("resolve media tag: %w", err)
		}
	}

	var resolved resolvedMediaTag
	err := tx.QueryRowContext(ctx,
		"SELECT DBID, IsExclusive FROM TagTypes WHERE Type = ?", ref.Type,
	).Scan(&resolved.tagTypeDBID, &resolved.isExclusive)
	if errors.Is(err, sql.ErrNoRows) {
		if !create {
			return resolvedMediaTag{}, false, nil
		}
		resolved.isExclusive = tags.IsExclusiveType(tags.TagType(ref.Type))
		result, insertErr := tx.ExecContext(ctx,
			"INSERT INTO TagTypes (Type, IsExclusive) VALUES (?, ?)",
			ref.Type, resolved.isExclusive,
		)
		if insertErr != nil {
			return resolvedMediaTag{}, false, fmt.Errorf("insert tag type %q: %w", ref.Type, insertErr)
		}
		resolved.tagTypeDBID, err = result.LastInsertId()
	}
	if err != nil {
		return resolvedMediaTag{}, false, fmt.Errorf("find tag type %q: %w", ref.Type, err)
	}

	paddedTag := tags.PadTagValue(ref.Tag)
	err = tx.QueryRowContext(ctx, `
		SELECT DBID
		FROM Tags
		WHERE TypeDBID = ? AND (Tag = ? OR Tag = ?)
		ORDER BY DBID
		LIMIT 1`, resolved.tagTypeDBID, ref.Tag, paddedTag).Scan(&resolved.tagDBID)
	if errors.Is(err, sql.ErrNoRows) {
		if !create {
			return resolvedMediaTag{}, false, nil
		}
		result, insertErr := tx.ExecContext(ctx,
			"INSERT INTO Tags (TypeDBID, Tag, DisplayName) VALUES (?, ?, '')",
			resolved.tagTypeDBID, paddedTag,
		)
		if insertErr != nil {
			return resolvedMediaTag{}, false, fmt.Errorf("insert tag %q: %w", ref.Tag, insertErr)
		}
		resolved.tagDBID, err = result.LastInsertId()
	}
	if err != nil {
		return resolvedMediaTag{}, false, fmt.Errorf("find tag %q: %w", ref.Tag, err)
	}
	return resolved, true, nil
}

func systemTagCacheReady(ctx context.Context, tx *sql.Tx, systemDBID int64) (bool, error) {
	var ready bool
	if err := tx.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM SystemTagsCache WHERE SystemDBID = ?)", systemDBID,
	).Scan(&ready); err != nil {
		return false, fmt.Errorf("check system tag cache before media tag update: %w", err)
	}
	return ready, nil
}

func refreshMediaTagCache(ctx context.Context, tx *sql.Tx, systemDBID, tagDBID int64) error {
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM SystemTagsCache WHERE SystemDBID = ? AND TagDBID = ?", systemDBID, tagDBID,
	); err != nil {
		return fmt.Errorf("clear media tag cache entry: %w", err)
	}
	if _, err := tx.ExecContext(ctx, refreshMediaTagCacheSQL,
		tagDBID, systemDBID,
		tagDBID, systemDBID,
		systemDBID, tagDBID,
	); err != nil {
		return fmt.Errorf("refresh media tag cache entry: %w", err)
	}
	return nil
}

// SetMediaTagMembership makes exactly the given media carry one file-level
// tag: rows holding it that are not listed lose it, listed rows without it
// gain it. It runs as one transaction and refreshes the tag cache, count cache
// and slug cache of every system whose membership changed. An empty list
// removes the tag everywhere. It reports whether anything changed.
func (db *MediaDB) SetMediaTagMembership(
	ctx context.Context,
	ref database.MediaTagRef,
	mediaDBIDs []int64,
) (bool, error) {
	changed, err := db.applyMediaTagMembership(ctx, ref, mediaDBIDs)
	// Deck tags are written this way after every index, while the scrapers
	// queued behind it run; they are not a type a regroup reads.
	if versionInputTagType(ref.Type) {
		db.noteMetadataWrite()
	}
	if err != nil || !changed {
		return changed, err
	}
	db.browseListings.Clear()
	db.inMemoryTagCache.Store(nil)
	clearUtilityTagCache()
	if persistErr := db.PersistTagCache(); persistErr != nil {
		log.Warn().Err(persistErr).Str("tag", ref.Type+":"+ref.Tag).
			Msg("failed to remove stale persisted tag cache after media tag membership update")
	}
	return true, nil
}

func (db *MediaDB) applyMediaTagMembership(
	ctx context.Context,
	ref database.MediaTagRef,
	mediaDBIDs []int64,
) (changed bool, err error) {
	db.sqlMu.Lock()
	defer db.sqlMu.Unlock()

	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return false, ErrNullSQL
	}
	if db.inTransaction {
		return false, ErrTransactionActive
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin media tag membership transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	resolved, found, err := findOrCreateMediaTag(ctx, tx, ref, len(mediaDBIDs) > 0)
	if err != nil {
		return false, fmt.Errorf("resolve media tag %s:%s: %w", ref.Type, ref.Tag, err)
	}
	if !found && len(mediaDBIDs) == 0 {
		return false, nil
	}

	current, err := mediaDBIDsWithTag(ctx, tx, resolved.tagDBID)
	if err != nil {
		return false, err
	}
	want := make(map[int64]struct{}, len(mediaDBIDs))
	for _, id := range mediaDBIDs {
		want[id] = struct{}{}
	}
	touched := make([]int64, 0)
	released := false
	for id := range current {
		if _, keep := want[id]; keep {
			continue
		}
		if _, err = tx.ExecContext(ctx,
			"DELETE FROM MediaTags WHERE MediaDBID = ? AND TagDBID = ?", id, resolved.tagDBID,
		); err != nil {
			return false, fmt.Errorf("remove media tag %s:%s: %w", ref.Type, ref.Tag, err)
		}
		touched = append(touched, id)
	}
	for id := range want {
		var claimed bool
		if claimed, err = releaseMediaTagClaims(ctx, tx, id, resolved.tagDBID); err != nil {
			return false, err
		}
		released = released || claimed
		if _, has := current[id]; has {
			continue
		}
		if _, err = tx.ExecContext(ctx, insertMediaTagSQL, id, resolved.tagDBID); err != nil {
			return false, fmt.Errorf("add media tag %s:%s: %w", ref.Type, ref.Tag, err)
		}
		touched = append(touched, id)
	}
	if len(touched) == 0 {
		// Taking over links the user already had changes no listing, but
		// the handover still has to be kept.
		if released {
			if err = tx.Commit(); err != nil {
				return false, fmt.Errorf("commit media tag membership transaction: %w", err)
			}
			committed = true
		}
		return false, nil
	}

	systems, err := systemsOfMedia(ctx, tx, touched)
	if err != nil {
		return false, err
	}
	for systemDBID, systemID := range systems {
		cacheReady, cacheErr := systemTagCacheReady(ctx, tx, systemDBID)
		if cacheErr != nil {
			return false, cacheErr
		}
		if cacheReady {
			if refreshErr := refreshMediaTagCache(ctx, tx, systemDBID, resolved.tagDBID); refreshErr != nil {
				return false, refreshErr
			}
		}
		if _, err = tx.ExecContext(ctx,
			"DELETE FROM SlugResolutionCache WHERE SystemID = ?", systemID,
		); err != nil {
			return false, fmt.Errorf("invalidate slug cache after tag membership update: %w", err)
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM MediaCountCache"); err != nil {
		return false, fmt.Errorf("invalidate media count cache after tag membership update: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO DBConfig(Name, Value) VALUES (?, '1')
		ON CONFLICT(Name) DO UPDATE SET Value = CAST(DBConfig.Value AS INTEGER) + 1
	`, database.DeviceStateKeyMediaPreferencesRevision); err != nil {
		return false, fmt.Errorf("advance media projection revision: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit media tag membership transaction: %w", err)
	}
	committed = true
	return true, nil
}

// ListMediaTagValues returns the values of the file-level tags of one type
// that start with valuePrefix and that at least one media row carries,
// missing rows included.
func (db *MediaDB) ListMediaTagValues(ctx context.Context, tagType, valuePrefix string) ([]string, error) {
	sqlDB := db.sql.Load()
	if sqlDB == nil {
		return nil, ErrNullSQL
	}
	// A half-open range on the (TypeDBID, Tag) index stands in for a prefix
	// match; LIKE is case-insensitive and could not use the index.
	upper := valuePrefix + string(rune(0x10FFFF))
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT t.Tag
		FROM TagTypes tt
		JOIN Tags t ON t.TypeDBID = tt.DBID
		WHERE tt.Type = ? AND t.Tag >= ? AND t.Tag < ?
		  AND EXISTS (SELECT 1 FROM MediaTags mt WHERE mt.TagDBID = t.DBID)
		ORDER BY t.Tag`, tagType, valuePrefix, upper)
	if err != nil {
		return nil, fmt.Errorf("list media tag values: %w", err)
	}
	defer func() { _ = rows.Close() }()
	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("scan media tag value: %w", err)
		}
		values = append(values, value)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media tag values: %w", err)
	}
	return values, nil
}

func mediaDBIDsWithTag(ctx context.Context, tx *sql.Tx, tagDBID int64) (map[int64]struct{}, error) {
	rows, err := tx.QueryContext(ctx, "SELECT MediaDBID FROM MediaTags WHERE TagDBID = ?", tagDBID)
	if err != nil {
		return nil, fmt.Errorf("list media carrying tag: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]struct{})
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan media carrying tag: %w", err)
		}
		out[id] = struct{}{}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media carrying tag: %w", err)
	}
	return out, nil
}

// systemsOfMedia maps the system DBIDs of the given media to their system IDs.
func systemsOfMedia(ctx context.Context, tx *sql.Tx, mediaDBIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string)
	for start := 0; start < len(mediaDBIDs); start += sqliteMaxParams {
		chunk := mediaDBIDs[start:min(start+sqliteMaxParams, len(mediaDBIDs))]
		if err := collectSystemsOfMedia(ctx, tx, chunk, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func collectSystemsOfMedia(ctx context.Context, tx *sql.Tx, mediaDBIDs []int64, out map[int64]string) error {
	args := make([]any, len(mediaDBIDs))
	for i, id := range mediaDBIDs {
		args[i] = id
	}
	//nolint:gosec // prepareVariadic only emits placeholders.
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT s.DBID, s.SystemID FROM Media m JOIN Systems s ON s.DBID = m.SystemDBID
		WHERE m.DBID IN (`+prepareVariadic("?", ",", len(mediaDBIDs))+`)`, args...)
	if err != nil {
		return fmt.Errorf("resolve systems of media: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var dbid int64
		var systemID string
		if err = rows.Scan(&dbid, &systemID); err != nil {
			return fmt.Errorf("scan system of media: %w", err)
		}
		out[dbid] = systemID
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("iterate systems of media: %w", err)
	}
	return nil
}

// releaseMediaTagClaims hands a link the user set to the user: no scraper
// that wrote the same tag may withdraw it later. It reports whether any
// claim was released.
func releaseMediaTagClaims(ctx context.Context, tx *sql.Tx, mediaDBID, tagDBID int64) (bool, error) {
	res, err := tx.ExecContext(ctx,
		"DELETE FROM MediaTagWriters WHERE MediaDBID = ? AND TagDBID = ?", mediaDBID, tagDBID,
	)
	if err != nil {
		return false, fmt.Errorf("release scraper claims on media tag: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count released scraper claims: %w", err)
	}
	return n > 0, nil
}

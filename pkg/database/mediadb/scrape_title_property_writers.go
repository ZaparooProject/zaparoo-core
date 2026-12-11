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
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// titleProp is one title property: a title and a property type.
type titleProp struct {
	title   int64
	typeTag int64
}

// titlePropClaim is one writer's claim on a title property.
type titlePropClaim struct {
	titleProp
	source int64
	media  int64
}

// titlePropValue is a title property's stored value.
type titlePropValue struct {
	blob *int64
	text string
}

// titlePropWant is a claim a batch's write makes, with the value it wrote.
type titlePropWant struct {
	value titlePropValue
	claim titlePropClaim
}

// titlePropClaims carries a batch's title property ownership from before its
// writes to after them, the way scrapeTagClaims does for tags. Art is left
// out: a source's art is withdrawn by DropOwnArt.
type titlePropClaims struct {
	tags     *scrapeTagClaims
	prev     map[titlePropClaim]struct{}
	owned    map[titleProp]struct{}
	before   map[titleProp]titlePropValue
	want     []titlePropWant
	claimers []database.ScrapeWriteTarget
}

func newTitlePropClaims(tagClaims *scrapeTagClaims) *titlePropClaims {
	return &titlePropClaims{
		tags:     tagClaims,
		prev:     make(map[titlePropClaim]struct{}),
		owned:    make(map[titleProp]struct{}),
		before:   make(map[titleProp]titlePropValue),
		claimers: tagClaims.claimers,
	}
}

// read works out the claims the batch makes and reads every claim its
// sources hold from its media rows. For a claim the source does not hold
// yet, it reads the property's value and whether any source claims it,
// before the batch writes it.
func (c *titlePropClaims) read(ctx context.Context, writeCtx *scrapeWriteTxContext) error {
	tx := writeCtx.tx
	types := make(map[string]struct{})
	for i := range c.claimers {
		for j := range c.claimers[i].Write.TitleProps {
			if typeTag := c.claimers[i].Write.TitleProps[j].TypeTag; !tags.IsArtPropertyTypeTag(typeTag) {
				types[typeTag] = struct{}{}
			}
		}
	}
	// The write preloads these the same way; loading them here first only
	// moves that one query earlier.
	if err := preloadPropertyTypeTags(ctx, writeCtx, types); err != nil {
		return err
	}
	bySource := make(map[int64][]int64)
	var order []int64
	for i := range c.claimers {
		target := &c.claimers[i]
		sourceID, err := c.tags.sourceDBID(ctx, tx, target.Write.TagSource)
		if err != nil {
			return err
		}
		if _, ok := bySource[sourceID]; !ok {
			order = append(order, sourceID)
		}
		bySource[sourceID] = append(bySource[sourceID], target.MediaDBID)
		for j := range target.Write.TitleProps {
			p := &target.Write.TitleProps[j]
			if tags.IsArtPropertyTypeTag(p.TypeTag) {
				continue
			}
			typeDBID, err := writeCtx.resolvePropertyTypeTag(ctx, p.TypeTag)
			if err != nil {
				return err
			}
			c.want = append(c.want, titlePropWant{
				claim: titlePropClaim{
					titleProp: titleProp{title: target.MediaTitleDBID, typeTag: typeDBID},
					source:    sourceID, media: target.MediaDBID,
				},
				value: titlePropValue{text: p.Text, blob: p.BlobDBID},
			})
		}
	}
	for _, sourceID := range order {
		err := forEachTitleChunk(dedupeInt64s(bySource[sourceID]), func(chunk []int64) error {
			//nolint:gosec // prepareVariadic only emits placeholders.
			rows, err := tx.QueryContext(ctx, `
				SELECT MediaTitleDBID, TypeTagDBID, SourceDBID, MediaDBID FROM MediaTitlePropertyWriters
				WHERE SourceDBID = ? AND MediaDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)`,
				append([]any{sourceID}, int64Args(chunk)...)...)
			if err != nil {
				return fmt.Errorf("read title property claims: %w", err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var claim titlePropClaim
				if err := rows.Scan(&claim.title, &claim.typeTag, &claim.source, &claim.media); err != nil {
					return fmt.Errorf("scan title property claim: %w", err)
				}
				c.prev[claim] = struct{}{}
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate title property claims: %w", err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	var titles []int64
	for i := range c.want {
		if _, held := c.prev[c.want[i].claim]; !held {
			titles = append(titles, c.want[i].claim.title)
		}
	}
	return forEachTitleChunk(dedupeInt64s(titles), func(chunk []int64) error {
		//nolint:gosec // prepareVariadic only emits placeholders.
		rows, err := tx.QueryContext(ctx, `
			SELECT p.MediaTitleDBID, p.TypeTagDBID, p.Text, p.BlobDBID,
				EXISTS (SELECT 1 FROM MediaTitlePropertyWriters w
					WHERE w.MediaTitleDBID = p.MediaTitleDBID AND w.TypeTagDBID = p.TypeTagDBID)
			FROM MediaTitleProperties p
			WHERE p.MediaTitleDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)`, int64Args(chunk)...)
		if err != nil {
			return fmt.Errorf("read title properties: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key titleProp
			var value titlePropValue
			var blob sql.NullInt64
			var owned bool
			if err := rows.Scan(&key.title, &key.typeTag, &value.text, &blob, &owned); err != nil {
				return fmt.Errorf("scan title property: %w", err)
			}
			if blob.Valid {
				value.blob = &blob.Int64
			}
			c.before[key] = value
			if owned {
				c.owned[key] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate title properties: %w", err)
		}
		return nil
	})
}

// claim records the batch's claims and releases the claims its sources held
// before that the batch no longer makes. A property nobody claimed stays
// unclaimed when the write leaves its value as it was: it came from a scrape
// before ownership was recorded, and nothing says the source alone put it
// there. It returns the properties that lost a claim.
func (c *titlePropClaims) claim(ctx context.Context, tx *sql.Tx) ([]titleProp, error) {
	insert := lazyStmt{tx: tx, query: `
		INSERT OR IGNORE INTO MediaTitlePropertyWriters (MediaTitleDBID, TypeTagDBID, SourceDBID, MediaDBID)
		SELECT ?, ?, ?, ? WHERE EXISTS (
			SELECT 1 FROM MediaTitleProperties WHERE MediaTitleDBID = ? AND TypeTagDBID = ?)`}
	defer insert.close()
	after, err := c.storedUnowned(ctx, tx)
	if err != nil {
		return nil, err
	}
	kept := make(map[titlePropClaim]struct{}, len(c.prev))
	for i := range c.want {
		claim, value := c.want[i].claim, c.want[i].value
		if _, held := c.prev[claim]; held {
			kept[claim] = struct{}{}
			continue
		}
		if old, unowned := c.unownedBefore(claim.titleProp); unowned {
			// The batch's last write to the property decides its value, so
			// the stored value says whether the batch changed it, and a write
			// it overrode put nothing there.
			stored, ok := after[claim.titleProp]
			if !ok || sameValue(stored, old) || !sameValue(stored, value) {
				continue
			}
		}
		if _, err := insert.exec(ctx, claim.title, claim.typeTag, claim.source, claim.media,
			claim.title, claim.typeTag); err != nil {
			return nil, fmt.Errorf("claim title property: %w", err)
		}
	}
	release := lazyStmt{tx: tx, query: `
		DELETE FROM MediaTitlePropertyWriters
		WHERE MediaTitleDBID = ? AND TypeTagDBID = ? AND SourceDBID = ? AND MediaDBID = ?`}
	defer release.close()
	var lost []titleProp
	for _, claim := range sortedTitlePropClaims(c.prev) {
		if _, ok := kept[claim]; ok {
			continue
		}
		if _, err := release.exec(ctx, claim.title, claim.typeTag, claim.source, claim.media); err != nil {
			return nil, fmt.Errorf("release title property claim: %w", err)
		}
		if !slices.Contains(lost, claim.titleProp) {
			lost = append(lost, claim.titleProp)
		}
	}
	return lost, nil
}

// withdrawTitleProps deletes the title properties that lost a claim and that
// no source claims now. A value the user set for the field stays.
func withdrawTitleProps(ctx context.Context, tx *sql.Tx, lost []titleProp) error {
	if len(lost) == 0 {
		return nil
	}
	userFields, err := resolvePropertyTypeTag(ctx, tx, tags.PropertyTypeTag(tags.TagPropertyUserFields))
	if err != nil && !errors.Is(err, errPropertyTypeTagNotFound) {
		return fmt.Errorf("resolve user fields marker: %w", err)
	}
	stmt := lazyStmt{tx: tx, query: `
		DELETE FROM MediaTitleProperties
		WHERE MediaTitleDBID = ? AND TypeTagDBID = ?
		  AND NOT EXISTS (
			SELECT 1 FROM MediaTitlePropertyWriters WHERE MediaTitleDBID = ? AND TypeTagDBID = ?)
		  AND NOT EXISTS (
			SELECT 1 FROM MediaTitleProperties um, Tags t
			WHERE um.MediaTitleDBID = ? AND um.TypeTagDBID = ? AND t.DBID = ?
			  AND EXISTS (
				SELECT 1 FROM json_each(
					CASE WHEN json_valid(um.Text) THEN um.Text ELSE '{}' END, '$.fields') f
				WHERE f.value = t.Tag))`}
	defer stmt.close()
	for _, key := range lost {
		if _, err := stmt.exec(ctx, key.title, key.typeTag, key.title, key.typeTag,
			key.title, userFields, key.typeTag); err != nil {
			return fmt.Errorf("withdraw title property: %w", err)
		}
	}
	return nil
}

// unownedBefore returns the value a property held before the batch when no
// source claimed it.
func (c *titlePropClaims) unownedBefore(key titleProp) (titlePropValue, bool) {
	old, existed := c.before[key]
	if !existed {
		return titlePropValue{}, false
	}
	if _, owned := c.owned[key]; owned {
		return titlePropValue{}, false
	}
	return old, true
}

// storedUnowned reads, after the batch's writes, the values of the
// properties the batch wants to claim that no source claimed before it.
func (c *titlePropClaims) storedUnowned(ctx context.Context, tx *sql.Tx) (map[titleProp]titlePropValue, error) {
	stmt := lazyStmt{tx: tx, query: `
		SELECT Text, BlobDBID FROM MediaTitleProperties WHERE MediaTitleDBID = ? AND TypeTagDBID = ?`}
	defer stmt.close()
	after := make(map[titleProp]titlePropValue)
	for i := range c.want {
		key := c.want[i].claim.titleProp
		if _, held := c.prev[c.want[i].claim]; held {
			continue
		}
		if _, done := after[key]; done {
			continue
		}
		if _, unowned := c.unownedBefore(key); !unowned {
			continue
		}
		if stmt.stmt == nil {
			prepared, err := tx.PrepareContext(ctx, stmt.query)
			if err != nil {
				return nil, fmt.Errorf("prepare: %w", err)
			}
			stmt.stmt = prepared
		}
		var value titlePropValue
		var blob sql.NullInt64
		err := stmt.stmt.QueryRowContext(ctx, key.title, key.typeTag).Scan(&value.text, &blob)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read stored title property: %w", err)
		}
		if blob.Valid {
			value.blob = &blob.Int64
		}
		after[key] = value
	}
	return after, nil
}

func sameValue(a, b titlePropValue) bool {
	return a.text == b.text && sameBlob(a.blob, b.blob)
}

func sameBlob(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sortedTitlePropClaims(claims map[titlePropClaim]struct{}) []titlePropClaim {
	out := make([]titlePropClaim, 0, len(claims))
	for claim := range claims {
		out = append(out, claim)
	}
	slices.SortFunc(out, func(a, b titlePropClaim) int {
		return cmp.Or(cmp.Compare(a.title, b.title), cmp.Compare(a.typeTag, b.typeTag),
			cmp.Compare(a.source, b.source), cmp.Compare(a.media, b.media))
	})
	return out
}

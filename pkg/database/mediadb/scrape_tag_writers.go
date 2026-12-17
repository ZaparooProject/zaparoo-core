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
	"maps"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// tagLink is one tag link: a media row's in MediaTags or a title's in
// MediaTitleTags.
type tagLink struct {
	owner int64
	tag   int64
}

// scrapeTagClaims carries a batch's tag ownership from before its tag writes
// to after them. prev holds the links the batch's sources claimed before,
// unowned the links no source claimed that the batch must not claim now.
type scrapeTagClaims struct {
	sources      map[string]int64
	prevMedia    map[tagLink]struct{}
	prevTitle    map[tagLink]struct{}
	unownedMedia map[tagLink]struct{}
	unownedTitle map[tagLink]struct{}
	mediaTitle   map[int64]int64
	claimers     []database.ScrapeWriteTarget
}

// applyWithScrapeTagClaims runs apply, the batch's tag writes, between taking
// back what each claiming source asserted before and recording what it
// asserts now. A link a source no longer asserts is deleted once no source
// claims it, and so is a title property (see titlePropClaims). It returns
// the titles that lost a media tag, whose disambiguation has to be worked
// out again.
//
// A link nobody claims stays unclaimed when a source writes it again: it came
// from the scanner, a manual edit or a scrape before ownership was recorded,
// and nothing says the source alone put it there.
func applyWithScrapeTagClaims(
	ctx context.Context,
	writeCtx *scrapeWriteTxContext,
	targets []database.ScrapeWriteTarget,
	apply func() error,
) ([]int64, error) {
	claims := &scrapeTagClaims{
		sources:      make(map[string]int64),
		prevMedia:    make(map[tagLink]struct{}),
		prevTitle:    make(map[tagLink]struct{}),
		unownedMedia: make(map[tagLink]struct{}),
		unownedTitle: make(map[tagLink]struct{}),
		mediaTitle:   make(map[int64]int64),
	}
	for i := range targets {
		write := targets[i].Write
		if write == nil || write.TagSource == "" || write.FillMissing {
			continue
		}
		claims.claimers = append(claims.claimers, targets[i])
		claims.mediaTitle[targets[i].MediaDBID] = targets[i].MediaTitleDBID
	}
	var props *titlePropClaims
	if len(claims.claimers) > 0 {
		props = newTitlePropClaims(claims)
		if err := claims.release(ctx, writeCtx.tx); err != nil {
			return nil, err
		}
		if err := claims.findUnowned(ctx, writeCtx.tx); err != nil {
			return nil, err
		}
		if err := props.read(ctx, writeCtx); err != nil {
			return nil, err
		}
	}
	held, err := readExclusiveClaims(ctx, writeCtx.tx, targets)
	if err != nil {
		return nil, err
	}
	if err := apply(); err != nil {
		return nil, err
	}
	if err := held.restore(ctx, writeCtx.tx); err != nil {
		return nil, err
	}
	if len(claims.claimers) == 0 {
		return nil, nil
	}
	if err := claims.claim(ctx, writeCtx); err != nil {
		return nil, err
	}
	lost, claimErr := props.claim(ctx, writeCtx.tx)
	if claimErr != nil {
		return nil, claimErr
	}
	if err := withdrawTitleProps(ctx, writeCtx.tx, lost); err != nil {
		return nil, err
	}
	return claims.withdraw(ctx, writeCtx.tx)
}

func (c *scrapeTagClaims) sourceDBID(ctx context.Context, tx *sql.Tx, source string) (int64, error) {
	if id, ok := c.sources[source]; ok {
		return id, nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO ScrapeSources (SourceID) VALUES (?)`, source); err != nil {
		return 0, fmt.Errorf("insert scrape source %q: %w", source, err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx,
		`SELECT DBID FROM ScrapeSources WHERE SourceID = ?`, source).Scan(&id); err != nil {
		return 0, fmt.Errorf("look up scrape source %q: %w", source, err)
	}
	c.sources[source] = id
	return id, nil
}

// release reads and deletes every claim the batch's sources hold on its
// media rows, and on titles from those media rows.
func (c *scrapeTagClaims) release(ctx context.Context, tx *sql.Tx) error {
	kept, err := c.readKept(ctx, tx)
	if err != nil {
		return err
	}
	bySource := make(map[string][]int64)
	var order []string
	for i := range c.claimers {
		source := c.claimers[i].Write.TagSource
		if _, ok := bySource[source]; !ok {
			order = append(order, source)
		}
		bySource[source] = append(bySource[source], c.claimers[i].MediaDBID)
	}
	for _, source := range order {
		sourceID, err := c.sourceDBID(ctx, tx, source)
		if err != nil {
			return err
		}
		err = forEachTitleChunk(dedupeInt64s(bySource[source]), func(chunk []int64) error {
			in := prepareVariadic("?", ",", len(chunk))
			args := append([]any{sourceID}, int64Args(chunk)...)
			where := ` WHERE SourceDBID = ? AND MediaDBID IN (` + in + `)`
			//nolint:gosec // prepareVariadic only emits placeholders.
			if readErr := collectTagLinks(ctx, tx, c.prevMedia,
				`SELECT MediaDBID, TagDBID FROM MediaTagWriters`+where, args...); readErr != nil {
				return fmt.Errorf("read media tag claims: %w", readErr)
			}
			//nolint:gosec // prepareVariadic only emits placeholders.
			if readErr := collectTagLinks(ctx, tx, c.prevTitle,
				`SELECT MediaTitleDBID, TagDBID FROM MediaTitleTagWriters`+where, args...); readErr != nil {
				return fmt.Errorf("read title tag claims: %w", readErr)
			}
			//nolint:gosec // prepareVariadic only emits placeholders.
			if _, execErr := tx.ExecContext(ctx, `DELETE FROM MediaTagWriters`+where, args...); execErr != nil {
				return fmt.Errorf("release media tag claims: %w", execErr)
			}
			//nolint:gosec // prepareVariadic only emits placeholders.
			if _, execErr := tx.ExecContext(ctx, `DELETE FROM MediaTitleTagWriters`+where, args...); execErr != nil {
				return fmt.Errorf("release title tag claims: %w", execErr)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return restoreKept(ctx, tx, kept)
}

// heldClaims are claims on links of exclusive tag types. A write of an
// exclusive type deletes the old link and inserts the new one, which drops
// the link's claims with it even when the value is unchanged.
type heldClaims struct {
	media [][3]int64 // MediaDBID, TagDBID, SourceDBID
	title [][4]int64 // MediaTitleDBID, TagDBID, SourceDBID, MediaDBID
}

// readExclusiveClaims reads every source's claims on the exclusive tag types
// of the batch's media rows and titles.
func readExclusiveClaims(
	ctx context.Context, tx *sql.Tx, targets []database.ScrapeWriteTarget,
) (*heldClaims, error) {
	media := make([]int64, 0, len(targets))
	titles := make([]int64, 0, len(targets))
	for i := range targets {
		if targets[i].Write == nil {
			continue
		}
		media = append(media, targets[i].MediaDBID)
		titles = append(titles, targets[i].MediaTitleDBID)
	}
	held := &heldClaims{}
	if err := forEachTitleChunk(dedupeInt64s(media), func(chunk []int64) error {
		//nolint:gosec // prepareVariadic only emits placeholders.
		rows, err := tx.QueryContext(ctx, `
			SELECT w.MediaDBID, w.TagDBID, w.SourceDBID FROM MediaTagWriters w
			JOIN Tags t ON t.DBID = w.TagDBID
			JOIN TagTypes tt ON tt.DBID = t.TypeDBID
			WHERE tt.IsExclusive = 1 AND w.MediaDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)`,
			int64Args(chunk)...)
		if err != nil {
			return fmt.Errorf("read exclusive media tag claims: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c [3]int64
			if err := rows.Scan(&c[0], &c[1], &c[2]); err != nil {
				return fmt.Errorf("scan exclusive media tag claim: %w", err)
			}
			held.media = append(held.media, c)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read exclusive media tag claims: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	err := forEachTitleChunk(dedupeInt64s(titles), func(chunk []int64) error {
		//nolint:gosec // prepareVariadic only emits placeholders.
		rows, err := tx.QueryContext(ctx, `
			SELECT w.MediaTitleDBID, w.TagDBID, w.SourceDBID, w.MediaDBID FROM MediaTitleTagWriters w
			JOIN Tags t ON t.DBID = w.TagDBID
			JOIN TagTypes tt ON tt.DBID = t.TypeDBID
			WHERE tt.IsExclusive = 1 AND w.MediaTitleDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)`,
			int64Args(chunk)...)
		if err != nil {
			return fmt.Errorf("read exclusive title tag claims: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c [4]int64
			if err := rows.Scan(&c[0], &c[1], &c[2], &c[3]); err != nil {
				return fmt.Errorf("scan exclusive title tag claim: %w", err)
			}
			held.title = append(held.title, c)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read exclusive title tag claims: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return held, nil
}

// restore puts back each held claim whose link the batch wrote again.
func (h *heldClaims) restore(ctx context.Context, tx *sql.Tx) error {
	media := lazyStmt{tx: tx, query: `
		INSERT OR IGNORE INTO MediaTagWriters (MediaDBID, TagDBID, SourceDBID)
		SELECT MediaDBID, TagDBID, ? FROM MediaTags WHERE MediaDBID = ? AND TagDBID = ?`}
	defer media.close()
	for _, c := range h.media {
		if _, err := media.exec(ctx, c[2], c[0], c[1]); err != nil {
			return fmt.Errorf("restore media tag claim: %w", err)
		}
	}
	title := lazyStmt{tx: tx, query: `
		INSERT OR IGNORE INTO MediaTitleTagWriters (MediaTitleDBID, TagDBID, SourceDBID, MediaDBID)
		SELECT MediaTitleDBID, TagDBID, ?, ? FROM MediaTitleTags WHERE MediaTitleDBID = ? AND TagDBID = ?`}
	defer title.close()
	for _, c := range h.title {
		if _, err := title.exec(ctx, c[2], c[3], c[0], c[1]); err != nil {
			return fmt.Errorf("restore title tag claim: %w", err)
		}
	}
	return nil
}

// lazyStmt prepares its statement on first use and reuses it for the rest of
// a loop. A batch runs the same statement once per tag link, hundreds of
// times, and SQLite compiling it afresh each time was most of the cost.
type lazyStmt struct {
	tx    *sql.Tx
	stmt  *sql.Stmt
	query string
}

func (l *lazyStmt) exec(ctx context.Context, args ...any) (sql.Result, error) {
	if l.stmt == nil {
		stmt, err := l.tx.PrepareContext(ctx, l.query)
		if err != nil {
			return nil, fmt.Errorf("prepare: %w", err)
		}
		l.stmt = stmt
	}
	res, err := l.stmt.ExecContext(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("exec: %w", err)
	}
	return res, nil
}

func (l *lazyStmt) close() {
	if l.stmt != nil {
		_ = l.stmt.Close()
	}
}

// readKept reads the media claims each claimer's source holds on the types
// its write did not look at, for release to put back.
func (c *scrapeTagClaims) readKept(ctx context.Context, tx *sql.Tx) (map[int64]map[tagLink]struct{}, error) {
	kept := make(map[int64]map[tagLink]struct{})
	for i := range c.claimers {
		target := c.claimers[i]
		types := target.Write.KeepMediaTagTypes
		if len(types) == 0 {
			continue
		}
		sourceID, err := c.sourceDBID(ctx, tx, target.Write.TagSource)
		if err != nil {
			return nil, err
		}
		args := make([]any, 0, len(types)+2)
		args = append(args, sourceID, target.MediaDBID)
		for _, typ := range types {
			args = append(args, typ)
		}
		if kept[sourceID] == nil {
			kept[sourceID] = make(map[tagLink]struct{})
		}
		//nolint:gosec // prepareVariadic only emits placeholders.
		if err := collectTagLinks(ctx, tx, kept[sourceID], `
			SELECT w.MediaDBID, w.TagDBID FROM MediaTagWriters w
			JOIN Tags t ON t.DBID = w.TagDBID
			JOIN TagTypes tt ON tt.DBID = t.TypeDBID
			WHERE w.SourceDBID = ? AND w.MediaDBID = ?
			  AND tt.Type IN (`+prepareVariadic("?", ",", len(types))+`)`,
			args...); err != nil {
			return nil, fmt.Errorf("read kept media tag claims: %w", err)
		}
	}
	return kept, nil
}

// restoreKept puts back the claims readKept found, so withdraw leaves them.
func restoreKept(ctx context.Context, tx *sql.Tx, kept map[int64]map[tagLink]struct{}) error {
	insert := lazyStmt{tx: tx, query: `
		INSERT OR IGNORE INTO MediaTagWriters (MediaDBID, TagDBID, SourceDBID)
		VALUES (?, ?, ?)`}
	defer insert.close()
	for _, sourceID := range slices.Sorted(maps.Keys(kept)) {
		for _, link := range sortedTagLinks(kept[sourceID]) {
			if _, err := insert.exec(ctx, link.owner, link.tag, sourceID); err != nil {
				return fmt.Errorf("keep media tag claim: %w", err)
			}
		}
	}
	return nil
}

// findUnowned records the links on the batch's rows that no source claims
// and that the batch's sources did not claim before.
func (c *scrapeTagClaims) findUnowned(ctx context.Context, tx *sql.Tx) error {
	media := make([]int64, 0, len(c.claimers))
	titles := make([]int64, 0, len(c.claimers))
	for i := range c.claimers {
		media = append(media, c.claimers[i].MediaDBID)
		titles = append(titles, c.claimers[i].MediaTitleDBID)
	}
	err := forEachTitleChunk(dedupeInt64s(media), func(chunk []int64) error {
		return collectTagLinks(ctx, tx, c.unownedMedia, `
			SELECT mt.MediaDBID, mt.TagDBID FROM MediaTags mt
			WHERE mt.MediaDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)
			  AND NOT EXISTS (SELECT 1 FROM MediaTagWriters w
			                  WHERE w.MediaDBID = mt.MediaDBID AND w.TagDBID = mt.TagDBID)`,
			int64Args(chunk)...)
	})
	if err != nil {
		return fmt.Errorf("read unclaimed media tags: %w", err)
	}
	err = forEachTitleChunk(dedupeInt64s(titles), func(chunk []int64) error {
		return collectTagLinks(ctx, tx, c.unownedTitle, `
			SELECT tt.MediaTitleDBID, tt.TagDBID FROM MediaTitleTags tt
			WHERE tt.MediaTitleDBID IN (`+prepareVariadic("?", ",", len(chunk))+`)
			  AND NOT EXISTS (SELECT 1 FROM MediaTitleTagWriters w
			                  WHERE w.MediaTitleDBID = tt.MediaTitleDBID AND w.TagDBID = tt.TagDBID)`,
			int64Args(chunk)...)
	})
	if err != nil {
		return fmt.Errorf("read unclaimed title tags: %w", err)
	}
	for link := range c.prevMedia {
		delete(c.unownedMedia, link)
	}
	for link := range c.prevTitle {
		delete(c.unownedTitle, link)
	}
	return nil
}

// claim records each claimer's tags for its source. A claim is made only
// where the link exists, so a value an exclusive type later in the batch
// replaced, or one the vocabulary refused, is not claimed.
func (c *scrapeTagClaims) claim(ctx context.Context, writeCtx *scrapeWriteTxContext) error {
	tx := writeCtx.tx
	mediaStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO MediaTagWriters (MediaDBID, TagDBID, SourceDBID)
		SELECT MediaDBID, TagDBID, ? FROM MediaTags WHERE MediaDBID = ? AND TagDBID = ?`)
	if err != nil {
		return fmt.Errorf("prepare media tag claim: %w", err)
	}
	defer func() { _ = mediaStmt.Close() }()
	titleStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO MediaTitleTagWriters (MediaTitleDBID, TagDBID, SourceDBID, MediaDBID)
		SELECT MediaTitleDBID, TagDBID, ?, ? FROM MediaTitleTags WHERE MediaTitleDBID = ? AND TagDBID = ?`)
	if err != nil {
		return fmt.Errorf("prepare title tag claim: %w", err)
	}
	defer func() { _ = titleStmt.Close() }()

	for i := range c.claimers {
		target := c.claimers[i]
		sourceID := c.sources[target.Write.TagSource]
		for _, ti := range target.Write.MediaTags {
			tagID, ok, err := lookupClaimableTag(ctx, writeCtx, ti)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if _, skip := c.unownedMedia[tagLink{owner: target.MediaDBID, tag: tagID}]; skip {
				continue
			}
			if _, err := mediaStmt.ExecContext(ctx, sourceID, target.MediaDBID, tagID); err != nil {
				return fmt.Errorf("claim media tag: %w", err)
			}
		}
		for _, ti := range target.Write.TitleTags {
			tagID, ok, err := lookupClaimableTag(ctx, writeCtx, ti)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if _, skip := c.unownedTitle[tagLink{owner: target.MediaTitleDBID, tag: tagID}]; skip {
				continue
			}
			if _, err := titleStmt.ExecContext(ctx,
				sourceID, target.MediaDBID, target.MediaTitleDBID, tagID); err != nil {
				return fmt.Errorf("claim title tag: %w", err)
			}
		}
	}
	return nil
}

// withdraw deletes the links the batch's sources claimed before and no
// source claims now. Only scraped media links are withdrawn: a scanner link
// of the same tag is the file's own.
func (c *scrapeTagClaims) withdraw(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	var dropped []int64
	media := lazyStmt{tx: tx, query: `
		DELETE FROM MediaTags
		WHERE MediaDBID = ? AND TagDBID = ? AND Scraped = 1
		  AND NOT EXISTS (SELECT 1 FROM MediaTagWriters WHERE MediaDBID = ? AND TagDBID = ?)`}
	defer media.close()
	for _, link := range sortedTagLinks(c.prevMedia) {
		res, err := media.exec(ctx, link.owner, link.tag, link.owner, link.tag)
		if err != nil {
			return nil, fmt.Errorf("withdraw media tag: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("withdraw media tag: %w", err)
		}
		if title, ok := c.mediaTitle[link.owner]; ok && n > 0 && !slices.Contains(dropped, title) {
			dropped = append(dropped, title)
		}
	}
	title := lazyStmt{tx: tx, query: `
		DELETE FROM MediaTitleTags
		WHERE MediaTitleDBID = ? AND TagDBID = ?
		  AND NOT EXISTS (SELECT 1 FROM MediaTitleTagWriters WHERE MediaTitleDBID = ? AND TagDBID = ?)`}
	defer title.close()
	for _, link := range sortedTagLinks(c.prevTitle) {
		if _, err := title.exec(ctx, link.owner, link.tag, link.owner, link.tag); err != nil {
			return nil, fmt.Errorf("withdraw title tag: %w", err)
		}
	}
	return dropped, nil
}

// lookupClaimableTag returns the DBID of a tag the batch wrote. Core's own
// bookkeeping tags, the sentinel and the run marker, are never claimed, and
// neither is a tag the write could not have stored.
func lookupClaimableTag(
	ctx context.Context, writeCtx *scrapeWriteTxContext, ti database.TagInfo,
) (tagDBID int64, ok bool, err error) {
	if strings.HasPrefix(ti.Type, tags.ScraperTypePrefix) || strings.HasPrefix(ti.Type, tags.ScraperRunTypePrefix) {
		return 0, false, nil
	}
	if !tags.IsKnownType(tags.TagType(ti.Type)) {
		return 0, false, nil
	}
	value := tags.PadTagValue(ti.Tag)
	if !tags.IsValidTagValue(tags.TagType(ti.Type), value) {
		return 0, false, nil
	}
	typeDBID, _, err := writeCtx.resolveTagType(ctx, ti.Type)
	if err != nil {
		return 0, false, err
	}
	key := tagCacheKey{typeDBID: typeDBID, tag: value}
	if cached, hit := writeCtx.tags[key]; hit {
		return cached, true, nil
	}
	var id int64
	err = writeCtx.tx.QueryRowContext(ctx,
		`SELECT DBID FROM Tags WHERE TypeDBID = ? AND Tag = ? LIMIT 1`, typeDBID, value).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("look up claimed tag %q:%q: %w", ti.Type, value, err)
	}
	writeCtx.tags[key] = id
	return id, true, nil
}

func collectTagLinks(ctx context.Context, tx *sql.Tx, into map[tagLink]struct{}, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query tag links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var link tagLink
		if err := rows.Scan(&link.owner, &link.tag); err != nil {
			return fmt.Errorf("scan tag link: %w", err)
		}
		into[link] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate tag links: %w", err)
	}
	return nil
}

func sortedTagLinks(links map[tagLink]struct{}) []tagLink {
	out := make([]tagLink, 0, len(links))
	for link := range links {
		out = append(out, link)
	}
	slices.SortFunc(out, func(a, b tagLink) int {
		return cmp.Or(cmp.Compare(a.owner, b.owner), cmp.Compare(a.tag, b.tag))
	})
	return out
}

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
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// A recursive listing is worked out in Go over sets of IDs, and every set
// crosses from SQLite as one aggregated value. On a MiSTer a row handed to Go
// costs over 0.1 ms and a probe per title or file costs more than that, so the
// same filters in one SQL statement took seconds over a large system.

const (
	// browseTitleRowsLimit bounds the bytes kept over every system together.
	browseTitleRowsLimit = 2 * 1024 * 1024
	// browseFewTitles is how many titles, or files, may carry a tag for a
	// listing to start from them instead of from everything in the system.
	browseFewTitles = 2000
	// browseNamesPerQuery is the most titles one statement names.
	browseNamesPerQuery = 32768
	// browseNamesRangeShare is how many titles of an ID range there may be for
	// each wanted one before looking the wanted ones up beats reading the range.
	browseNamesRangeShare = 3
)

// browseTitleRows pairs the present files of a scope with their titles, in
// title and then file order.
type browseTitleRows struct {
	// ranks is set by the first listing that needs most of the titles.
	ranks  atomic.Pointer[browseTitleRanks]
	titles []int64
	media  []int64
	// whole says the rows are every present file of a system, which are kept
	// and ranked, and not only what one filter needs.
	whole bool
}

// browseTitleRanks holds the place of every distinct title of a system in
// browse order, and its letter as browseTitleKey holds it. With them a listing
// of any of the titles reads no names.
type browseTitleRanks struct {
	ranks   []int32
	letters []byte
}

// browseTitleRowsCache keeps the pairs of the systems listed last. Only a
// change to the media rows alters them, so they outlive a tag edit, which
// drops the listings. gen keeps a read that raced a clear out of it.
type browseTitleRowsCache struct {
	systems map[int64]*browseTitleRows
	bytes   int
	gen     uint64
	mu      syncutil.Mutex
}

// size is the most bytes the rows take, with the ranks they may get later.
func (r *browseTitleRows) size() int {
	return 8*len(r.media) + (8+4+1)*len(r.titles)
}

// generation is taken before a listing starts to read. Passed to get and put,
// it keeps rows from before and after a change out of the same listing.
func (c *browseTitleRowsCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

func (c *browseTitleRowsCache) get(systemDBID int64, gen uint64) *browseTitleRows {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return nil
	}
	return c.systems[systemDBID]
}

func (c *browseTitleRowsCache) put(systemDBID int64, rows *browseTitleRows, gen uint64) {
	size := rows.size()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen || size > browseTitleRowsLimit || c.systems[systemDBID] != nil {
		return
	}
	if c.systems == nil || c.bytes+size > browseTitleRowsLimit {
		c.systems = make(map[int64]*browseTitleRows)
		c.bytes = 0
	}
	c.systems[systemDBID] = rows
	c.bytes += size
}

func (c *browseTitleRowsCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.systems = nil
	c.bytes = 0
}

// BrowseTitles implements MediaDBI.
func (db *MediaDB) BrowseTitles(
	ctx context.Context, opts *database.BrowseTitlesOptions,
) (*database.BrowseTitleListing, error) {
	descending, err := browseTitlesDescending(opts.Sort)
	if err != nil {
		return nil, err
	}
	if opts.PathPrefix == "" && len(opts.Systems) == 0 {
		return nil, errors.New("recursive browse needs a path or a system")
	}
	call, err := db.beginBrowse(ctx, "browse titles", 0)
	if err != nil {
		return nil, err
	}
	defer call.finish(db)

	// Remembered per database, so it is not read from a snapshot that may be
	// older than the last time it was forgotten.
	tags, err := discoveryTags(ctx, call.conn, opts.Tags, opts.ExcludeHidden, recursiveScope(opts.PathPrefix))
	if err != nil {
		db.NoteCorruption(err)
		return nil, err
	}
	gen := db.browseTitleRows.generation()
	var listing *database.BrowseTitleListing
	err = inReadSnapshot(ctx, call.conn.Conn, func() error {
		var readErr error
		listing, readErr = db.readBrowseTitles(ctx, call.conn, opts, tags, descending, gen)
		return readErr
	})
	if err != nil {
		db.NoteCorruption(err)
		return nil, err
	}
	return listing, nil
}

// inReadSnapshot runs read with every statement on conn seeing the database as
// it is at the first one, so an edit made in between cannot show up in part.
func inReadSnapshot(ctx context.Context, conn *sql.Conn, read func() error) error {
	// The pool begins every transaction IMMEDIATE, which would make this read
	// wait for writers.
	if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		return fmt.Errorf("failed to begin read snapshot: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); err != nil {
			log.Warn().Err(err).Msg("failed to end read snapshot")
			// A connection still inside a transaction must not go back to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return read()
}

func browseTitlesDescending(sortOrder string) (bool, error) {
	switch sortOrder {
	case "", "name-asc":
		return false, nil
	case "name-desc":
		return true, nil
	default:
		return false, fmt.Errorf("recursive browse does not support sort %q", sortOrder)
	}
}

func (db *MediaDB) readBrowseTitles(
	ctx context.Context, conn sqlQueryable, opts *database.BrowseTitlesOptions,
	tags []zapscript.TagFilter, descending bool, gen uint64,
) (*database.BrowseTitleListing, error) {
	conditions, possible, err := browseTitleConditions(ctx, conn, tags)
	if err != nil {
		return nil, err
	}
	list := browseTitleList{}
	if !possible {
		return list.listing(descending), nil
	}

	add := func(rows *browseTitleRows, keep []bool) error {
		for i := range conditions {
			if keepErr := conditions[i].apply(ctx, conn, rows, keep); keepErr != nil {
				return keepErr
			}
		}
		return list.add(ctx, conn, rows, keep, rows.whole && len(opts.Systems) == 1)
	}
	if len(opts.Systems) == 0 || requestedAllSystems(opts.Systems) {
		rows, rowsErr := sqlBrowseTitleRows(ctx, conn, opts.PathPrefix)
		if rowsErr != nil {
			return nil, rowsErr
		}
		if addErr := add(rows, rows.all()); addErr != nil {
			return nil, addErr
		}
		return namedListing(ctx, conn, &list, descending)
	}
	seen := make(map[string]struct{}, len(opts.Systems))
	for i := range opts.Systems {
		if _, ok := seen[opts.Systems[i].ID]; ok {
			continue
		}
		seen[opts.Systems[i].ID] = struct{}{}
		rows, keep, rowsErr := db.browseSystemTitleRows(
			ctx, conn, opts.Systems[i].ID, opts.PathPrefix, conditions, gen)
		if rowsErr != nil {
			return nil, rowsErr
		}
		if addErr := add(rows, keep); addErr != nil {
			return nil, addErr
		}
	}
	return namedListing(ctx, conn, &list, descending)
}

// namedListing is the listing of list with the title before each letter named,
// for the cursor of that letter.
func namedListing(
	ctx context.Context, db sqlQueryable, list *browseTitleList, descending bool,
) (*database.BrowseTitleListing, error) {
	listing := list.listing(descending)
	buckets := listing.Index.Buckets
	if len(buckets) < 2 {
		return listing, nil
	}
	ids := make([]int64, 0, len(buckets)-1)
	for i := range buckets[1:] {
		ids = append(ids, buckets[1+i].LastID)
	}
	names, err := queryIDTexts(ctx, db, "MediaTitles", "Name", "DBID IN ("+joinIDs(ids)+")")
	if err != nil {
		return nil, fmt.Errorf("browse titles letter names: %w", err)
	}
	for names.next() {
		// A copy, so a cached listing does not hold on to the whole answer.
		buckets[1+slices.Index(ids, names.id)].SortValue = strings.Clone(names.text)
	}
	if names.err != nil {
		return nil, fmt.Errorf("browse titles letter names: %w", names.err)
	}
	return listing, nil
}

func (r *browseTitleRows) all() []bool {
	keep := make([]bool, len(r.media))
	for i := range keep {
		keep[i] = true
	}
	return keep
}

// browseSystemTitleRows returns a system's pairs, or at least those that can
// pass conditions, and which of them are at or below pathPrefix.
func (db *MediaDB) browseSystemTitleRows(
	ctx context.Context, conn sqlQueryable, systemID, pathPrefix string,
	conditions []browseTitleCondition, gen uint64,
) (rows *browseTitleRows, keep []bool, err error) {
	var systemDBID int64
	err = conn.QueryRowContext(ctx, `SELECT DBID FROM Systems WHERE SystemID = ?`, systemID).Scan(&systemDBID)
	if errors.Is(err, sql.ErrNoRows) {
		return &browseTitleRows{}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("browse titles system: %w", err)
	}

	rows = db.browseTitleRows.get(systemDBID, gen)
	if rows == nil {
		rows, err = sqlBrowseFewTitleRows(ctx, conn, systemDBID, conditions)
		if err != nil {
			return nil, nil, err
		}
	}
	if rows == nil {
		rows, err = sqlBrowseSystemTitleRows(ctx, conn, systemDBID)
		if err != nil {
			return nil, nil, err
		}
		rows.whole = true
		db.browseTitleRows.put(systemDBID, rows, gen)
	}
	keep = rows.all()
	if pathPrefix == "" || len(keep) == 0 {
		return rows, keep, nil
	}
	below, err := sqlMediaBelowPath(ctx, conn, systemDBID, mediaRecursivePathPrefix(pathPrefix), rows)
	if err != nil {
		return nil, nil, err
	}
	for i := range keep {
		keep[i] = below.has(rows.media[i])
	}
	return rows, keep, nil
}

// sqlBrowseFewTitleRows reads only the pairs that carry a required tag, when a
// system has few of them: reading all of a large system's first takes longer
// than the whole listing. It returns nil when no condition narrows that far.
func sqlBrowseFewTitleRows(
	ctx context.Context, db sqlQueryable, systemDBID int64, conditions []browseTitleCondition,
) (*browseTitleRows, error) {
	first, last := int64(-1), int64(0)
	for i := range conditions {
		if conditions[i].excluded {
			continue
		}
		if first < 0 {
			if err := db.QueryRowContext(ctx, `SELECT
				COALESCE((SELECT DBID FROM MediaTitles WHERE SystemDBID = ? ORDER BY DBID LIMIT 1), 0),
				COALESCE((SELECT DBID FROM MediaTitles WHERE SystemDBID = ? ORDER BY DBID DESC LIMIT 1), 0)`,
				systemDBID, systemDBID).Scan(&first, &last); err != nil {
				return nil, fmt.Errorf("browse titles range: %w", err)
			}
		}
		rows, err := sqlBrowseTaggedTitleRows(ctx, db, systemDBID, first, last, conditions[i].tagDBIDs)
		if err != nil || rows != nil {
			return rows, err
		}
	}
	return nil, nil //nolint:nilnil // No condition is narrow enough, which the caller checks for.
}

// sqlBrowseTaggedTitleRows reads the pairs of a system, whose titles lie between
// first and last, that carry one of tagDBIDs, or nil when there are too many.
func sqlBrowseTaggedTitleRows(
	ctx context.Context, db sqlQueryable, systemDBID, first, last int64, tagDBIDs []int64,
) (*browseTitleRows, error) {
	tags := joinIDs(tagDBIDs)
	titles, err := queryIDs(ctx, db, `SELECT group_concat(ID) FROM (SELECT MediaTitleDBID AS ID FROM MediaTitleTags
		WHERE TagDBID IN (`+tags+`) AND MediaTitleDBID BETWEEN ? AND ? LIMIT ?)`, first, last, browseFewTitles+1)
	if err != nil {
		return nil, fmt.Errorf("browse titles tagged titles: %w", err)
	}
	if len(titles) > browseFewTitles {
		return nil, nil //nolint:nilnil // Too many, as documented.
	}
	// Files are numbered apart from titles, so this counts every system's.
	media, err := queryIDs(ctx, db, `SELECT group_concat(ID) FROM (SELECT MediaDBID AS ID FROM MediaTags
		WHERE TagDBID IN (`+tags+`) LIMIT ?)`, browseFewTitles+1)
	if err != nil {
		return nil, fmt.Errorf("browse titles tagged files: %w", err)
	}
	if len(media) > browseFewTitles {
		return nil, nil //nolint:nilnil // Too many, as documented.
	}
	// A title and its file can both carry the tag, so the pairs may repeat.
	// Another system's titles can lie between first and last; the plus keeps
	// SQLite looking the few titles up instead of reading the system's.
	return queryBrowseTitleRows(ctx, db, `SELECT group_concat(Pair) FROM (
		SELECT MediaTitleDBID || ':' || DBID AS Pair FROM Media
			WHERE MediaTitleDBID IN (
				SELECT DBID FROM MediaTitles WHERE DBID IN (`+joinIDs(titles)+`) AND +SystemDBID = ?
			) AND IsMissing = 0
		UNION ALL
		SELECT MediaTitleDBID || ':' || DBID FROM Media
			WHERE DBID IN (`+joinIDs(media)+`) AND SystemDBID = ? AND IsMissing = 0)`, systemDBID, systemDBID)
}

// sqlBrowseSystemTitleRows reads a system's pairs from media_title_present_idx.
// A scan of the whole library leaves a system's titles one after the other,
// which makes them one range of that index.
func sqlBrowseSystemTitleRows(ctx context.Context, db sqlQueryable, systemDBID int64) (*browseTitleRows, error) {
	var titles, first, last int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MIN(DBID), 0), COALESCE(MAX(DBID), 0)
		FROM MediaTitles WHERE SystemDBID = ?`, systemDBID).Scan(&titles, &first, &last); err != nil {
		return nil, fmt.Errorf("browse titles range: %w", err)
	}
	if titles == 0 {
		return &browseTitleRows{}, nil
	}
	if last-first+1 == titles {
		return queryBrowseTitleRows(ctx, db, `
			SELECT group_concat(MediaTitleDBID || ':' || DBID) FROM Media
			WHERE MediaTitleDBID BETWEEN ? AND ? AND IsMissing = 0`, first, last)
	}
	return queryBrowseTitleRows(ctx, db, `
		SELECT group_concat(Media.MediaTitleDBID || ':' || Media.DBID)
		FROM MediaTitles CROSS JOIN Media ON Media.MediaTitleDBID = MediaTitles.DBID
		WHERE MediaTitles.SystemDBID = ? AND Media.IsMissing = 0`, systemDBID)
}

// sqlBrowseTitleRows reads the pairs at or below pathPrefix on every system,
// or of the whole library when it is empty.
func sqlBrowseTitleRows(ctx context.Context, db sqlQueryable, pathPrefix string) (*browseTitleRows, error) {
	query := `SELECT group_concat(MediaTitleDBID || ':' || DBID) FROM Media WHERE IsMissing = 0`
	if pathPrefix == "" {
		return queryBrowseTitleRows(ctx, db, query)
	}
	condition, args := browsePathPrefixCondition("Path", mediaRecursivePathPrefix(pathPrefix))
	return queryBrowseTitleRows(ctx, db, query+" AND "+condition, args...)
}

func queryBrowseTitleRows(
	ctx context.Context, db sqlQueryable, query string, args ...any,
) (*browseTitleRows, error) {
	pairs, err := queryIDPairs(ctx, db, query, args...)
	if err != nil {
		return nil, fmt.Errorf("browse titles files: %w", err)
	}
	if !slices.IsSortedFunc(pairs, compareIDPairs) {
		slices.SortFunc(pairs, compareIDPairs)
		pairs = slices.Compact(pairs)
	}
	rows := &browseTitleRows{titles: make([]int64, len(pairs)), media: make([]int64, len(pairs))}
	for i := range pairs {
		rows.titles[i], rows.media[i] = pairs[i].left, pairs[i].right
	}
	return rows, nil
}

// sqlMediaBelowPath returns the files of rows, which are a system's, whose path
// starts with prefix.
func sqlMediaBelowPath(
	ctx context.Context, db sqlQueryable, systemDBID int64, prefix string, rows *browseTitleRows,
) (idSet, error) {
	condition, args := browsePathPrefixCondition("Path", prefix)
	set, err := queryIDSet(ctx, db, slices.Min(rows.media), slices.Max(rows.media),
		"SELECT group_concat(DBID) FROM Media WHERE SystemDBID = ? AND IsMissing = 0 AND "+condition,
		append([]any{systemDBID}, args...)...)
	if err != nil {
		return idSet{}, fmt.Errorf("browse titles folder: %w", err)
	}
	return set, nil
}

// browseTitleCondition is one filter of a listing: the files carrying any of
// tagDBIDs themselves or through their title, or for a hidden folder the files
// below it. excluded keeps the others instead.
type browseTitleCondition struct {
	hiddenSystem string
	hiddenPrefix string
	tagDBIDs     []int64
	excluded     bool
}

// browseTitleConditions resolves tags to conditions that all have to hold.
// possible is false when the library lacks a required tag, so nothing matches.
func browseTitleConditions(
	ctx context.Context, db sqlQueryable, tags []zapscript.TagFilter,
) (conditions []browseTitleCondition, possible bool, err error) {
	andFilters, notFilters, orGroups := splitTagFilters(tags)
	required := make([][]zapscript.TagFilter, 0, len(andFilters)+len(orGroups))
	for _, filter := range andFilters {
		// Any of a credit's three types satisfies it, which is how
		// expandCreditFilters reads one given as an OR.
		filter.Operator = zapscript.TagOperatorOR
		required = append(required, expandCreditFilters([]zapscript.TagFilter{filter}))
	}
	required = append(required, orGroups...)

	for _, group := range required {
		condition, args := orGroupCondition(group)
		ids, resolveErr := sqlTagDBIDs(ctx, db, condition, args)
		if resolveErr != nil {
			return nil, false, resolveErr
		}
		if len(ids) == 0 {
			return nil, false, nil
		}
		conditions = append(conditions, browseTitleCondition{tagDBIDs: ids})
	}
	for _, filter := range notFilters {
		if filter.Type == hiddenDirFilterType {
			systemID, prefix, _ := strings.Cut(filter.Value, "\x00")
			conditions = append(conditions, browseTitleCondition{
				hiddenSystem: systemID, hiddenPrefix: prefix, excluded: true,
			})
			continue
		}
		condition, args := orGroupCondition([]zapscript.TagFilter{filter})
		if filter.Type == filters.UntaggedFilterType {
			// No value of the type, rather than not this one value.
			condition, args = "TagTypes.Type = ?", []any{filter.Value}
		}
		ids, resolveErr := sqlTagDBIDs(ctx, db, condition, args)
		if resolveErr != nil {
			return nil, false, resolveErr
		}
		if len(ids) > 0 {
			conditions = append(conditions, browseTitleCondition{tagDBIDs: ids, excluded: true})
		}
	}
	return conditions, true, nil
}

func sqlTagDBIDs(ctx context.Context, db sqlQueryable, condition string, args []any) ([]int64, error) {
	ids, err := queryIDs(ctx, db, `SELECT group_concat(Tags.DBID) FROM Tags
		INNER JOIN TagTypes ON Tags.TypeDBID = TagTypes.DBID
		WHERE `+condition, args...)
	if err != nil {
		return nil, fmt.Errorf("browse titles tag lookup: %w", err)
	}
	return ids, nil
}

// apply clears keep for the rows that do not pass the condition.
func (c *browseTitleCondition) apply(
	ctx context.Context, db sqlQueryable, rows *browseTitleRows, keep []bool,
) error {
	if len(rows.media) == 0 {
		return nil
	}
	firstMedia, lastMedia := slices.Min(rows.media), slices.Max(rows.media)
	if c.hiddenSystem != "" {
		path, args := browsePathPrefixCondition("Path", c.hiddenPrefix)
		hidden, err := queryIDSet(ctx, db, firstMedia, lastMedia, `SELECT group_concat(DBID) FROM Media
			WHERE SystemDBID = (SELECT DBID FROM Systems WHERE SystemID = ?) AND IsMissing = 0 AND `+path,
			append([]any{c.hiddenSystem}, args...)...)
		if err != nil {
			return fmt.Errorf("browse titles hidden folder: %w", err)
		}
		for i := range keep {
			keep[i] = keep[i] && !hidden.has(rows.media[i])
		}
		return nil
	}

	// The range keeps a tag the whole library carries from being read whole.
	firstTitle, lastTitle := rows.titles[0], rows.titles[len(rows.titles)-1]
	tagDBIDs := joinIDs(c.tagDBIDs)
	media, err := queryIDSet(ctx, db, firstMedia, lastMedia, `SELECT group_concat(MediaDBID) FROM MediaTags
		WHERE TagDBID IN (`+tagDBIDs+`) AND MediaDBID BETWEEN ? AND ?`, firstMedia, lastMedia)
	if err != nil {
		return fmt.Errorf("browse titles file tags: %w", err)
	}
	titles, err := queryIDSet(ctx, db, firstTitle, lastTitle, `SELECT group_concat(MediaTitleDBID) FROM MediaTitleTags
		WHERE TagDBID IN (`+tagDBIDs+`) AND MediaTitleDBID BETWEEN ? AND ?`, firstTitle, lastTitle)
	if err != nil {
		return fmt.Errorf("browse titles title tags: %w", err)
	}
	for i := range keep {
		tagged := media.has(rows.media[i]) || titles.has(rows.titles[i])
		keep[i] = keep[i] && tagged != c.excluded
	}
	return nil
}

// browseTitleList collects the titles of a listing before they are ordered.
type browseTitleList struct {
	media  []int64
	titles []browseTitleKey
}

// browseTitleKey is one title and the run of its files in browseTitleList.media.
type browseTitleKey struct {
	// order is the title's order key. A title with a known rank needs none.
	order     []byte
	titleDBID int64
	// prefix is the start of order, which settles most comparisons, or the rank.
	prefix     uint64
	index      int32 // among the distinct titles of its browseTitleRows
	firstMedia int32
	endMedia   int32
	// letter is one more than the title's browseTitleBucketRank, or 0 for a
	// title without a name: it was removed since its files were read.
	letter byte
}

// add appends the titles with a kept row, with those rows as their files. alone
// says rows is the whole scope of the listing and comes from the cache, so the
// ranks of its titles can be used and are worth working out.
//
//nolint:gosec // Every count here is bounded by the library size.
func (l *browseTitleList) add(
	ctx context.Context, db sqlQueryable, rows *browseTitleRows, keep []bool, alone bool,
) error {
	files, titles := 0, 0
	for i, last := 0, int64(0); i < len(keep); i++ {
		if keep[i] {
			files++
			if files == 1 || rows.titles[i] != last {
				titles++
				last = rows.titles[i]
			}
		}
	}
	l.media = slices.Grow(l.media, files)
	l.titles = slices.Grow(l.titles, titles)
	first, index := len(l.titles), int32(-1)
	for i, kept := range keep {
		if i == 0 || rows.titles[i] != rows.titles[i-1] {
			index++
		}
		if !kept {
			continue
		}
		if last := len(l.titles) - 1; last < first || l.titles[last].index != index {
			l.titles = append(l.titles, browseTitleKey{
				titleDBID: rows.titles[i], index: index, firstMedia: int32(len(l.media)),
			})
		}
		l.media = append(l.media, rows.media[i])
		l.titles[len(l.titles)-1].endMedia = int32(len(l.media))
	}
	added := l.titles[first:]
	var ranks *browseTitleRanks
	if alone {
		var err error
		if ranks, err = rows.ranksFor(ctx, db, len(added), int(index)+1); err != nil {
			return err
		}
	}
	if ranks != nil {
		for i := range added {
			added[i].prefix = uint64(ranks.ranks[added[i].index])
			added[i].letter = ranks.letters[added[i].index]
		}
	} else if err := sqlNameBrowseTitles(ctx, db, added); err != nil {
		return err
	}
	l.titles = append(l.titles[:first], slices.DeleteFunc(added, func(title browseTitleKey) bool {
		return title.letter == 0
	})...)
	return nil
}

// ranksFor returns the ranks of the rows' titles for a listing of wanted of
// them. It works them out once a listing needs at least half, since naming and
// ordering the rest as well then costs little. nil means to name the wanted.
func (r *browseTitleRows) ranksFor(
	ctx context.Context, db sqlQueryable, wanted, distinct int,
) (*browseTitleRanks, error) {
	if ranks := r.ranks.Load(); ranks != nil || wanted*2 < distinct || wanted == 0 {
		return ranks, nil
	}
	titles := make([]browseTitleKey, 0, distinct)
	for i, id := range r.titles {
		if i == 0 || id != r.titles[i-1] {
			titles = append(titles, browseTitleKey{titleDBID: id})
		}
	}
	if err := sqlNameBrowseTitles(ctx, db, titles); err != nil {
		return nil, err
	}
	ranks := &browseTitleRanks{ranks: make([]int32, distinct), letters: make([]byte, distinct)}
	for rank, title := range orderBrowseTitles(titles, false) {
		ranks.ranks[title.at] = int32(rank) //nolint:gosec // Bounded by the library size.
		ranks.letters[title.at] = titles[title.at].letter
	}
	r.ranks.Store(ranks)
	return ranks, nil
}

// sqlNameBrowseTitles works out the order key and letter of titles, which are
// in DBID order, from their names.
func sqlNameBrowseTitles(ctx context.Context, db sqlQueryable, titles []browseTitleKey) error {
	for chunk := range slices.Chunk(titles, browseNamesPerQuery) {
		if err := sqlNameBrowseTitleChunk(ctx, db, chunk); err != nil {
			return err
		}
	}
	return nil
}

func sqlNameBrowseTitleChunk(ctx context.Context, db sqlQueryable, titles []browseTitleKey) error {
	first, last := titles[0].titleDBID, titles[len(titles)-1].titleDBID
	where, args := "DBID BETWEEN ? AND ?", []any{first, last}
	if last-first >= int64(len(titles)*browseNamesRangeShare) {
		ids := make([]int64, len(titles))
		for i := range titles {
			ids[i] = titles[i].titleDBID
		}
		where, args = "DBID IN ("+joinIDs(ids)+")", nil
	}
	names, err := queryIDTexts(ctx, db, "MediaTitles", "Name", where, args...)
	if err != nil {
		return fmt.Errorf("browse titles names: %w", err)
	}

	// One allocation holds every key: a large system has tens of thousands.
	arena := make([]byte, 0, names.textBytes()*2)
	at := 0
	for names.next() {
		// SQLite reads in DBID order as well, though it does not promise to.
		if at > 0 && names.id < titles[at-1].titleDBID {
			at = 0
		}
		for at < len(titles) && titles[at].titleDBID < names.id {
			at++
		}
		if at == len(titles) || titles[at].titleDBID != names.id {
			continue
		}
		start := len(arena)
		arena = appendBrowseTitleOrderKey(arena, names.text)
		key := arena[start:len(arena):len(arena)]
		var prefix [8]byte
		copy(prefix[:], key)
		titles[at].order = key
		titles[at].prefix = binary.BigEndian.Uint64(prefix[:])
		titles[at].letter = key[0] + 1
	}
	return names.err
}

// listing orders the titles and cuts them into letter buckets. The title order
// keeps each first character together, so a bucket is one run. The names were
// turned into keys that compare as bytes, because SQLite would call the title
// collation back through cgo for every comparison.
func (l *browseTitleList) listing(descending bool) *database.BrowseTitleListing {
	order := orderBrowseTitles(l.titles, descending)
	sortMode := "name-asc"
	if descending {
		sortMode = "name-desc"
	}
	listing := &database.BrowseTitleListing{
		TitleDBIDs: make([]int64, len(l.titles)),
		MediaEnds:  make([]int32, len(l.titles)),
		MediaDBIDs: make([]int64, 0, len(l.media)),
		Index: database.BrowseIndexResult{
			Scheme:     browseIndexSchemeLatin,
			SortMode:   sortMode,
			TotalFiles: len(l.titles),
			Buckets:    make([]database.BrowseIndexBucket, 0, browseIndexBucketHint),
		},
	}
	for i := range order {
		title := &l.titles[order[i].at]
		listing.TitleDBIDs[i] = title.titleDBID
		listing.MediaDBIDs = append(listing.MediaDBIDs, l.media[title.firstMedia:title.endMedia]...)
		listing.MediaEnds[i] = int32(len(listing.MediaDBIDs)) //nolint:gosec // Bounded by the library size.
		if last := len(listing.Index.Buckets) - 1; last >= 0 && title.letter == l.titles[order[i-1].at].letter {
			listing.Index.Buckets[last].Count++
			continue
		}
		bucket := database.BrowseIndexBucket{
			Key: browseTitleLetterKey(title.letter), Count: 1, Offset: i, AtStart: i == 0,
		}
		if i > 0 {
			bucket.LastID = listing.TitleDBIDs[i-1]
		}
		listing.Index.Buckets = append(listing.Index.Buckets, bucket)
	}
	return listing
}

// browseTitleLetterKey is the letter bucket a browseTitleKey letter stands for.
func browseTitleLetterKey(letter byte) string {
	switch letter {
	case 1:
		return browseNameSymbolBucket
	case 2:
		return "0-9"
	default:
		return string(rune('A' + letter - 3))
	}
}

// browseTitleOrder stands for the title at a position while sorting, so that
// less has to move.
type browseTitleOrder struct {
	prefix uint64
	at     int32
}

func orderBrowseTitles(titles []browseTitleKey, descending bool) []browseTitleOrder {
	order := make([]browseTitleOrder, len(titles))
	for i := range titles {
		//nolint:gosec // Bounded by the library size.
		order[i] = browseTitleOrder{prefix: titles[i].prefix, at: int32(i)}
	}
	slices.SortFunc(order, func(a, b browseTitleOrder) int {
		result := cmp.Compare(a.prefix, b.prefix)
		if result == 0 {
			left, right := &titles[a.at], &titles[b.at]
			result = cmp.Or(bytes.Compare(left.order, right.order), cmp.Compare(left.titleDBID, right.titleDBID))
		}
		if descending {
			return -result
		}
		return result
	})
	return order
}

// BrowseTitleGroups implements MediaDBI.
func (db *MediaDB) BrowseTitleGroups(
	ctx context.Context, listing *database.BrowseTitleListing, from, to int,
) ([]database.SearchTitleGroup, error) {
	if from >= to {
		return []database.SearchTitleGroup{}, nil
	}
	call, err := db.beginBrowse(ctx, "browse title groups", 0)
	if err != nil {
		return nil, err
	}
	defer call.finish(db)

	rows, err := sqlBrowseTitleGroupRows(ctx, call.conn, listing, from, to)
	if err != nil {
		db.NoteCorruption(err)
		return nil, err
	}
	return titleGroups(listing.TitleDBIDs[from:to], rows), nil
}

func sqlBrowseTitleGroupRows(
	ctx context.Context, db sqlQueryable, listing *database.BrowseTitleListing, from, to int,
) ([]database.SearchResultWithCursor, error) {
	titles, err := sqlBrowseTitleHeads(ctx, db, listing.TitleDBIDs[from:to])
	if err != nil {
		return nil, err
	}
	// A title launch chooses among as many files, and a few titles have
	// hundreds, which would hold up the page for one row each.
	filesOf := func(i int) []int64 {
		files := listing.MediaDBIDs[listing.MediaStart(i):listing.MediaEnds[i]]
		return files[:min(len(files), database.SlugSearchLimit)]
	}
	media := make([]int64, 0, 2*(to-from))
	for i := from; i < to; i++ {
		media = append(media, filesOf(i)...)
	}
	files, err := queryIDTexts(ctx, db, "Media", "Path", "IsMissing = 0 AND DBID IN ("+joinIDs(media)+")")
	if err != nil {
		return nil, fmt.Errorf("browse title files: %w", err)
	}
	paths := make(map[int64]string, len(media))
	for files.next() {
		paths[files.id] = files.text
	}
	if files.err != nil {
		return nil, fmt.Errorf("browse title files: %w", files.err)
	}

	rows := make([]database.SearchResultWithCursor, 0, len(media))
	for i := from; i < to; i++ {
		head, ok := titles[listing.TitleDBIDs[i]]
		if !ok {
			continue
		}
		for _, id := range filesOf(i) {
			if path, present := paths[id]; present {
				head.MediaID, head.Path = id, path
				rows = append(rows, head)
			}
		}
	}
	return rows, nil
}

// sqlBrowseTitleHeads reads what every file of a title shares, by title.
func sqlBrowseTitleHeads(
	ctx context.Context, db sqlQueryable, titleDBIDs []int64,
) (map[int64]database.SearchResultWithCursor, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT MediaTitles.DBID, Systems.SystemID, MediaTitles.Name, MediaTitles.DisambiguationTypes
		FROM MediaTitles INNER JOIN Systems ON Systems.DBID = MediaTitles.SystemDBID
		WHERE MediaTitles.DBID IN (`+joinIDs(titleDBIDs)+`)`)
	if err != nil {
		return nil, fmt.Errorf("browse title heads query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	heads := make(map[int64]database.SearchResultWithCursor, len(titleDBIDs))
	for rows.Next() {
		var head database.SearchResultWithCursor
		if scanErr := rows.Scan(
			&head.MediaTitleID, &head.SystemID, &head.Name, &head.DisambiguationTypes); scanErr != nil {
			return nil, fmt.Errorf("browse title heads scan: %w", scanErr)
		}
		heads[head.MediaTitleID] = head
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("browse title heads rows: %w", err)
	}
	return heads, nil
}

// BrowseTitlePosition implements MediaDBI.
func (db *MediaDB) BrowseTitlePosition(
	ctx context.Context, listing *database.BrowseTitleListing, name string, titleDBID int64,
) (position int, found bool, err error) {
	call, err := db.beginBrowse(ctx, "browse title position", 0)
	if err != nil {
		return 0, false, err
	}
	defer call.finish(db)

	key := appendBrowseTitleOrderKey(nil, name)
	descending := listing.Index.SortMode == "name-desc"
	first, end := 0, len(listing.TitleDBIDs)
	for first < end {
		middle := first + (end-first)/2
		id := listing.TitleDBIDs[middle]
		var other string
		err = call.conn.QueryRowContext(ctx, `SELECT Name FROM MediaTitles WHERE DBID = ?`, id).Scan(&other)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		if err != nil {
			db.NoteCorruption(err)
			return 0, false, fmt.Errorf("browse title position: %w", err)
		}
		order := cmp.Or(bytes.Compare(appendBrowseTitleOrderKey(nil, other), key), cmp.Compare(id, titleDBID))
		if descending {
			order = -order
		}
		if order <= 0 {
			first = middle + 1
		} else {
			end = middle
		}
	}
	return first, true, nil
}

// BrowseTitlesAtPath implements MediaDBI.
func (db *MediaDB) BrowseTitlesAtPath(
	ctx context.Context, systems []systemdefs.System, path string,
) ([]int64, error) {
	call, err := db.beginBrowse(ctx, "browse titles at path", 0)
	if err != nil {
		return nil, err
	}
	defer call.finish(db)

	query := `SELECT DISTINCT Media.MediaTitleDBID FROM Media
		INNER JOIN Systems ON Systems.DBID = Media.SystemDBID
		WHERE Media.Path = ? AND Media.IsMissing = 0`
	args := []any{pathutil.CanonicalMediaPath(path)}
	if len(systems) > 0 && !requestedAllSystems(systems) {
		query += ` AND Systems.SystemID IN (` + prepareVariadic("?", ",", len(systems)) + `)`
		for i := range systems {
			args = append(args, systems[i].ID)
		}
	}
	rows, err := call.conn.QueryContext(ctx, query, args...)
	if err != nil {
		db.NoteCorruption(err)
		return nil, fmt.Errorf("browse titles at path query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("browse titles at path scan: %w", scanErr)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		db.NoteCorruption(err)
		return nil, fmt.Errorf("browse titles at path rows: %w", err)
	}
	return ids, nil
}

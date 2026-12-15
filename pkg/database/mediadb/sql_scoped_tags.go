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
	"fmt"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// ScopedTagCounts counts the tags of the media a filter matches. A media
// counts once per tag whether it carries the tag itself, through its title,
// or both.
func (db *MediaDB) ScopedTagCounts(
	ctx context.Context,
	query *database.ScopedTagsQuery,
) (database.ScopedTags, error) {
	conn := db.sql.Load()
	if conn == nil {
		return database.ScopedTags{}, ErrNullSQL
	}
	result, err := scopedTagCountsTx(ctx, conn, query)
	if database.IsCorruptionError(err) {
		db.NoteCorruption(err)
	}
	return result, err
}

// scopedTagCountsTx reads the tag counts and the untagged counts from one
// snapshot, so a tag removed between the two cannot count a media both
// under a tag and as untagged.
func scopedTagCountsTx(
	ctx context.Context,
	conn *sql.DB,
	query *database.ScopedTagsQuery,
) (database.ScopedTags, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return database.ScopedTags{}, fmt.Errorf("begin scoped tags read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	filters, err := discoveryTags(ctx, tx, query.Tags, query.ExcludeHidden, recursiveScope(""))
	if err != nil {
		return database.ScopedTags{}, err
	}
	scoped := *query
	scoped.Tags = filters
	result, err := sqlScopedTagCounts(ctx, tx, &scoped)
	if err != nil {
		return database.ScopedTags{}, err
	}
	if len(scoped.Types) == 0 {
		return result, nil
	}
	cte, cteArgs := scopedMatchCTE(&scoped)
	untagged, err := sqlScopedUntaggedCounts(ctx, tx, cte, cteArgs, scoped.Types)
	if err != nil {
		return database.ScopedTags{}, err
	}
	result.Untagged = untagged
	return result, nil
}

// scopedMatchCTE is the "Matched" table of present media the query selects,
// and its arguments.
func scopedMatchCTE(query *database.ScopedTagsQuery) (cte string, args []any) {
	conditions := []string{"Media.IsMissing = 0"}
	if len(query.Systems) > 0 {
		conditions = append(conditions, "Media.SystemDBID IN (SELECT DBID FROM Systems WHERE SystemID IN ("+
			prepareVariadic("?", ",", len(query.Systems))+"))")
		for i := range query.Systems {
			args = append(args, query.Systems[i].ID)
		}
	}
	tagClauses, tagArgs := BuildTagFilterSQL(query.Tags)
	conditions = append(conditions, tagClauses...)
	args = append(args, tagArgs...)
	cte = `Matched AS (
		SELECT Media.DBID, Media.MediaTitleDBID FROM Media
		WHERE ` + strings.Join(conditions, " AND ") + `
	)`
	return cte, args
}

// typeCondition is "AND TagTypes.Type IN (...)" for a non-empty type list.
func typeCondition(types []string) (condition string, args []any) {
	if len(types) == 0 {
		return "", nil
	}
	args = make([]any, 0, len(types))
	for _, t := range types {
		args = append(args, t)
	}
	return " AND TagTypes.Type IN (" + prepareVariadic("?", ",", len(types)) + ")", args
}

func sqlScopedTagCounts(
	ctx context.Context,
	db sqlQueryable,
	query *database.ScopedTagsQuery,
) (database.ScopedTags, error) {
	cte, cteArgs := scopedMatchCTE(query)
	typeClause, typeArgs := typeCondition(query.Types)

	// Pairs holds each matching media once per tag it carries at either
	// level; UNION drops the pair a media and its title both carry.
	pairs := `Pairs AS (
		SELECT Matched.DBID AS MediaDBID, MediaTags.TagDBID AS TagDBID
		FROM Matched JOIN MediaTags ON MediaTags.MediaDBID = Matched.DBID
		UNION
		SELECT Matched.DBID, MediaTitleTags.TagDBID
		FROM Matched JOIN MediaTitleTags ON MediaTitleTags.MediaTitleDBID = Matched.MediaTitleDBID
	)`
	var sqlQuery string
	if query.Rollup {
		// A value's first segment names its parent. A parent no media carries
		// itself has no row in Tags, so its label is left empty.
		sqlQuery = `WITH ` + cte + `, ` + pairs + `,
		Rolled AS (
			SELECT DISTINCT Pairs.MediaDBID, TagTypes.DBID AS TypeDBID, TagTypes.Type AS Type,
				CASE WHEN instr(Tags.Tag, ':') > 0
					THEN substr(Tags.Tag, 1, instr(Tags.Tag, ':') - 1)
					ELSE Tags.Tag END AS Parent
			FROM Pairs
			JOIN Tags ON Tags.DBID = Pairs.TagDBID
			JOIN TagTypes ON TagTypes.DBID = Tags.TypeDBID
			WHERE 1` + typeClause + `
		)
		SELECT Rolled.Type, Rolled.Parent,
			COALESCE((SELECT Tags.DisplayName FROM Tags
				WHERE Tags.TypeDBID = Rolled.TypeDBID AND Tags.Tag = Rolled.Parent LIMIT 1), ''),
			COUNT(*)
		FROM Rolled
		GROUP BY Rolled.TypeDBID, Rolled.Type, Rolled.Parent
		ORDER BY Rolled.Type, Rolled.Parent`
	} else {
		sqlQuery = `WITH ` + cte + `, ` + pairs + `
		SELECT TagTypes.Type, Tags.Tag, Tags.DisplayName, COUNT(*)
		FROM Pairs
		JOIN Tags ON Tags.DBID = Pairs.TagDBID
		JOIN TagTypes ON TagTypes.DBID = Tags.TypeDBID
		WHERE 1` + typeClause + `
		GROUP BY Tags.DBID, TagTypes.Type, Tags.Tag, Tags.DisplayName
		ORDER BY TagTypes.Type, Tags.Tag`
	}
	args := make([]any, 0, len(cteArgs)+len(typeArgs))
	args = append(args, cteArgs...)
	args = append(args, typeArgs...)

	rows, err := db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return database.ScopedTags{}, fmt.Errorf("failed to query scoped tags: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := database.ScopedTags{Tags: make([]database.TagInfo, 0)}
	for rows.Next() {
		var tagType, tag, label string
		var count int64
		if scanErr := rows.Scan(&tagType, &tag, &label, &count); scanErr != nil {
			return database.ScopedTags{}, fmt.Errorf("failed to scan scoped tag: %w", scanErr)
		}
		result.Tags = append(result.Tags, database.TagInfo{
			Type:  tagType,
			Tag:   tags.UnpadTagValue(tag),
			Label: label,
			Count: count,
		})
	}
	if err = rows.Err(); err != nil {
		return database.ScopedTags{}, fmt.Errorf("failed to read scoped tags: %w", err)
	}
	return result, nil
}

// sqlScopedUntaggedCounts counts, per type, the matching media that carry no
// tag of the type at either level.
func sqlScopedUntaggedCounts(
	ctx context.Context,
	db sqlQueryable,
	cte string,
	cteArgs []any,
	types []string,
) (map[string]int, error) {
	sums := make([]string, 0, len(types))
	args := make([]any, 0, len(cteArgs)+2*len(types))
	args = append(args, cteArgs...)
	for _, t := range types {
		sums = append(sums, "COALESCE(SUM(NOT "+candidateTagExistsSQL("TagTypes.Type = ?", "Matched")+"), 0)")
		args = append(args, t, t)
	}
	sqlQuery := `WITH ` + cte + ` SELECT ` + strings.Join(sums, ", ") + ` FROM Matched`
	counts := make([]int, len(types))
	dest := make([]any, len(types))
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := db.QueryRowContext(ctx, sqlQuery, args...).Scan(dest...); err != nil {
		return nil, fmt.Errorf("failed to count untagged media: %w", err)
	}
	untagged := make(map[string]int, len(types))
	for i, t := range types {
		untagged[t] = counts[i]
	}
	return untagged, nil
}

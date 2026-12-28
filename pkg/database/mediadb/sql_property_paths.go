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
	"errors"
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// MediaPathsWithProperty returns the stored path of every media in systemID
// that carries property, whether or not it is currently missing: the same set
// HasMediaPropertyForPath answers one path at a time. The indexer loads it
// once per system instead of asking per file, which on a disc system cost two
// queries for every image it staged.
func (db *MediaDB) MediaPathsWithProperty(
	ctx context.Context, systemID, property string,
) (map[string]struct{}, error) {
	if db.sql.Load() == nil {
		return nil, ErrNullSQL
	}
	typeTagDBID, err := resolvePropertyTypeTag(ctx, db.conn(), tags.PropertyTypeTag(tags.TagValue(property)))
	if errors.Is(err, errPropertyTypeTagNotFound) {
		return map[string]struct{}{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to resolve property %q: %w", property, err)
	}
	rows, err := db.conn().QueryContext(ctx, `
SELECT m.Path
FROM MediaProperties mp
JOIN Media m ON m.DBID = mp.MediaDBID
JOIN Systems s ON s.DBID = m.SystemDBID
WHERE mp.TypeTagDBID = ? AND s.SystemID = ?`, typeTagDBID, systemID)
	if err != nil {
		return nil, fmt.Errorf("failed to list media with property %q: %w", property, err)
	}
	defer func() { _ = rows.Close() }()
	paths := make(map[string]struct{})
	for rows.Next() {
		var path string
		if scanErr := rows.Scan(&path); scanErr != nil {
			return nil, fmt.Errorf("failed to scan media path with property %q: %w", property, scanErr)
		}
		paths[path] = struct{}{}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("failed to iterate media with property %q: %w", property, rowsErr)
	}
	return paths, nil
}

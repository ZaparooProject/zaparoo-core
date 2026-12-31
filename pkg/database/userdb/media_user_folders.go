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

package userdb

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/container"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
)

// folderFlagsIndex holds what the user's preferences say about the folders
// disc images live in: the flagged ones by their folder, and every hidden
// path, since a folder is hidden by its own path. Search asks about each
// page's folders, so this stays in memory rather than costing it a query. It
// is small: only disc images and hidden paths are in it.
type folderFlagsIndex struct {
	folders map[database.MediaUserRef]database.MediaUserFolderFlags
	gen     uint64
}

type folderFlagsCache = atomic.Pointer[folderFlagsIndex]

// MediaUserFlagsInFolders implements UserDBI.
func (db *UserDB) MediaUserFlagsInFolders(
	folders []database.MediaUserRef,
) (map[database.MediaUserRef]database.MediaUserFolderFlags, error) {
	out := make(map[database.MediaUserRef]database.MediaUserFolderFlags)
	if len(folders) == 0 {
		return out, nil
	}
	index, err := db.folderFlagsIndex()
	if err != nil {
		return nil, err
	}
	for _, folder := range folders {
		key := database.MediaUserRef{
			SystemID: folder.SystemID,
			Path:     strings.TrimSuffix(pathutil.CanonicalMediaPath(folder.Path), "/"),
		}
		if flags, ok := index.folders[key]; ok {
			out[folder] = flags
		}
	}
	return out, nil
}

// folderFlagsIndex returns the index, read again after any write to
// MediaUserData or swap of the database handle. A write advances the
// generation once it has finished, so an index read across one is stored
// under the older generation and read again.
func (db *UserDB) folderFlagsIndex() (*folderFlagsIndex, error) {
	gen := db.LibraryStateGeneration()
	if index := db.folderFlags.Load(); index != nil && index.gen == gen {
		return index, nil
	}
	conn := db.sql.Load()
	if conn == nil {
		return nil, ErrNullSQL
	}
	rows, err := conn.QueryContext(db.ctx, `
		select SystemID, Path, IsFavorite, IsLiked, IsDisliked, IsPlayLater, IsHidden
		from MediaUserData
		where IsFavorite or IsLiked or IsDisliked or IsPlayLater or IsHidden;`)
	if err != nil {
		return nil, fmt.Errorf("failed to query media user flags by folder: %w", err)
	}
	defer func() { _ = rows.Close() }()
	index := &folderFlagsIndex{
		folders: make(map[database.MediaUserRef]database.MediaUserFolderFlags),
		gen:     gen,
	}
	for rows.Next() {
		var data database.MediaUserData
		var hidden bool
		if scanErr := rows.Scan(
			&data.SystemID, &data.Path,
			&data.IsFavorite, &data.IsLiked, &data.IsDisliked, &data.IsPlayLater, &hidden,
		); scanErr != nil {
			return nil, fmt.Errorf("failed to scan media user flags by folder: %w", scanErr)
		}
		if hidden {
			key := database.MediaUserRef{SystemID: data.SystemID, Path: strings.TrimSuffix(data.Path, "/")}
			flags := index.folders[key]
			flags.Hidden = true
			index.folders[key] = flags
		}
		tags := data.UserTags()
		if len(tags) == 0 || !container.MayBeDisc(data.Path) {
			continue
		}
		// Not path.Dir, which would break the scheme of a source:// path.
		key := database.MediaUserRef{
			SystemID: data.SystemID, Path: strings.TrimSuffix(container.ParentDir(data.Path), "/"),
		}
		flags := index.folders[key]
		if flags.Files == nil {
			flags.Files = make(map[string][]database.TagInfo)
		}
		flags.Files[data.Path] = tags
		index.folders[key] = flags
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate media user flags by folder: %w", err)
	}
	db.folderFlags.Store(index)
	return index, nil
}

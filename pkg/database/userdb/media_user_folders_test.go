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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaUserFlagsInFolders(t *testing.T) {
	t.Parallel()
	db, cleanup := setupTempUserDB(t)
	defer cleanup()

	flag := func(system, path string, flag database.MediaUserFlag, value bool) {
		t.Helper()
		require.NoError(t, db.SetMediaUserFlag(system, path, flag, value))
	}
	flag("PSX", "roms/PSX/Fav/Disc 1.chd", database.MediaUserFlagFavorite, true)
	flag("PSX", "roms/PSX/Fav/Extra/Disc 1.chd", database.MediaUserFlagLiked, true)
	flag("PSX", "roms/PSX/Later/Disc 2.chd", database.MediaUserFlagPlayLater, true)
	flag("PSX", "roms/PSX/Hidden", database.MediaUserFlagHidden, true)
	flag("PSX", "roms/PSX/Hidden disc/Disc 1.chd", database.MediaUserFlagHidden, true)
	flag("PSX", "roms/PSX/Cartridge/Game.bin.nes", database.MediaUserFlagFavorite, true)
	flag("Saturn", "roms/PSX/Saturn/Disc 1.chd", database.MediaUserFlagFavorite, true)
	flag("PSX", "source://sd/PSX/Game/Disc 1.chd", database.MediaUserFlagFavorite, true)
	source := database.MediaUserRef{SystemID: "PSX", Path: "source://sd/PSX/Game"}

	ref := func(dir string) database.MediaUserRef {
		return database.MediaUserRef{SystemID: "PSX", Path: "roms/PSX/" + dir}
	}
	user := func(tag string) []database.TagInfo { return []database.TagInfo{{Type: "user", Tag: tag}} }
	folders := []database.MediaUserRef{
		ref("Fav"), ref("Later"), ref("Hidden"), ref("Hidden disc"), ref("Cartridge"), ref("Saturn"), ref("None"),
		source,
	}
	found, err := db.MediaUserFlagsInFolders(folders)
	require.NoError(t, err)
	assert.Equal(t, map[database.MediaUserRef]database.MediaUserFolderFlags{
		ref("Fav"):    {Files: map[string][]database.TagInfo{"roms/PSX/Fav/Disc 1.chd": user("favorite")}},
		ref("Later"):  {Files: map[string][]database.TagInfo{"roms/PSX/Later/Disc 2.chd": user("playlater")}},
		ref("Hidden"): {Hidden: true},
		source:        {Files: map[string][]database.TagInfo{"source://sd/PSX/Game/Disc 1.chd": user("favorite")}},
	}, found)

	none, err := db.MediaUserFlagsInFolders(nil)
	require.NoError(t, err)
	assert.Empty(t, none)

	// Every kind of write is seen by the next read.
	flag("PSX", "roms/PSX/Fav/Disc 1.chd", database.MediaUserFlagFavorite, false)
	flag("PSX", "roms/PSX/None/Disc 1.chd", database.MediaUserFlagDisliked, true)
	require.NoError(t, db.DeleteMediaUserData("PSX", "roms/PSX/Later/Disc 2.chd"))
	require.NoError(t, db.DeleteMediaUserData("PSX", "source://sd/PSX/Game/Disc 1.chd"))
	flag("PSX", "roms/PSX/Hidden", database.MediaUserFlagHidden, false)
	found, err = db.MediaUserFlagsInFolders(folders)
	require.NoError(t, err)
	assert.Equal(t, map[database.MediaUserRef]database.MediaUserFolderFlags{
		ref("None"): {Files: map[string][]database.TagInfo{"roms/PSX/None/Disc 1.chd": user("disliked")}},
	}, found)
}

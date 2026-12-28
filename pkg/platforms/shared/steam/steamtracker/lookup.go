//go:build (linux && !android) || windows

/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package steamtracker

import (
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/steam"
)

// lookupGame resolves a running app to the name and media path the library
// scan indexes it under, for official apps and non-Steam shortcuts alike.
// Steam reports a running shortcut by its 32-bit shortcut App ID.
func lookupGame(steamRoot string, shortcuts *steam.ShortcutLookup, appID int) (name, path string) {
	if name, found := steam.LookupAppNameInSteamDir(steamRoot, appID); found {
		return name, steam.MediaPath(appID, name)
	}
	if shortcuts != nil {
		if name, path, found := shortcuts.Lookup(steamRoot, appID); found {
			return name, path
		}
	}
	if name, found := steam.FindAppNameByAppID(appID); found {
		return name, steam.MediaPath(appID, name)
	}
	return steam.FormatGameName(appID, ""), fmt.Sprintf("steam://%d", appID)
}

func mediaIsApp(media *models.ActiveMedia, appID int) bool {
	if media == nil {
		return false
	}
	existingAppID, ok := steam.ExtractAppIDFromPath(media.Path)
	return ok && existingAppID == appID
}

// mediaChangedSince reports whether other media started after seen was read.
// Media that ended in the meantime does not count: a game starting then is
// still the newest thing running.
func mediaChangedSince(seen, now *models.ActiveMedia) bool {
	return now != nil && (seen == nil || now.Path != seen.Path)
}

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

package shared

// Kodi launcher IDs
const (
	LauncherKodiLocalVideo = "KodiLocalVideo"
	LauncherKodiLocalAudio = "KodiLocalAudio"
	LauncherKodiMovie      = "KodiMovie"
	LauncherKodiTVEpisode  = "KodiTVEpisode"
	LauncherKodiTVShow     = "KodiTVShow"
	LauncherKodiSong       = "KodiSong"
	LauncherKodiAlbum      = "KodiAlbum"
	LauncherKodiArtist     = "KodiArtist"
)

// Jellyfin launcher IDs
const (
	LauncherJellyfinMovie     = "JellyfinMovie"
	LauncherJellyfinTVEpisode = "JellyfinTVEpisode"
	LauncherJellyfinTVShow    = "JellyfinTVShow"
	LauncherJellyfinSong      = "JellyfinSong"
	LauncherJellyfinAlbum     = "JellyfinAlbum"
	LauncherJellyfinArtist    = "JellyfinArtist"
)

// Plex launcher IDs
const (
	LauncherPlexMovie     = "PlexMovie"
	LauncherPlexTVEpisode = "PlexTVEpisode"
	LauncherPlexTVShow    = "PlexTVShow"
	LauncherPlexSong      = "PlexSong"
	LauncherPlexAlbum     = "PlexAlbum"
	LauncherPlexArtist    = "PlexArtist"
)

// IsMediaServerLauncher reports whether id is a Jellyfin or Plex launcher.
// Their media plays on a remote player, so a local game ending does not end
// it.
func IsMediaServerLauncher(id string) bool {
	switch id {
	case LauncherJellyfinMovie, LauncherJellyfinTVEpisode, LauncherJellyfinTVShow,
		LauncherJellyfinSong, LauncherJellyfinAlbum, LauncherJellyfinArtist,
		LauncherPlexMovie, LauncherPlexTVEpisode, LauncherPlexTVShow,
		LauncherPlexSong, LauncherPlexAlbum, LauncherPlexArtist:
		return true
	default:
		return false
	}
}

// Launcher groups used as stable configuration references.
const (
	LauncherGroupNative            = "Native"
	LauncherGroupEmuDeck           = "EmuDeck"
	LauncherGroupRetroDECK         = "RetroDECK"
	LauncherGroupRetroAchievements = "RetroAchievements"
	LauncherGroupKodi              = "Kodi"
	LauncherGroupKodiTV            = "KodiTV"
	LauncherGroupKodiMusic         = "KodiMusic"
	LauncherGroupJellyfin          = "Jellyfin"
	LauncherGroupPlex              = "Plex"
)

// MiSTer alt-core launcher groups. Each name matches a family of cores
// published by a distinct MiSTer downloader database, so a user can prefer a
// whole family at once with a single [launchers] preference entry.
const (
	LauncherGroupDB9      = "DB9"
	LauncherGroupLLAPI    = "LLAPI"
	LauncherGroupDualRAM  = "DualRAM"
	LauncherGroupSinden   = "Sinden"
	LauncherGroupPWM      = "PWM"
	LauncherGroupUnstable = "Unstable"
)

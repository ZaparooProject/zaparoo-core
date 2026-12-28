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

package models

// Translation keys Core sets on the UI events it raises itself. Clients
// translate from these and fall back to the English text beside them. A key
// is a contract once published: add new keys rather than renaming these.
// Placeholders in braces name entries in the event's params.
const (
	// UIKeyChangeGameTitle titles the launch guard's confirm: "Change game?".
	UIKeyChangeGameTitle = "launch_guard.change_game.title"

	// UIKeyDownloadingMessage is a loader's "Downloading {name}...".
	UIKeyDownloadingMessage = "installer.downloading.message"
	// UIKeyDownloadProgressMessage is "Downloading {name}... {percent}%
	// ({done} / {total} MB)", a loader's text once the size is known.
	UIKeyDownloadProgressMessage = "installer.downloading.progress"
	// UIKeyDownloadProgressUnknownMessage is "Downloading {name}... {done}
	// MB", a loader's text when the size is unknown.
	UIKeyDownloadProgressUnknownMessage = "installer.downloading.progress_unknown"
	// UIKeyExtractingMessage is "Extracting {name}... {percent}%".
	UIKeyExtractingMessage = "installer.extracting.progress"

	// UIKeyPlaylistUpNextTitle is "Up next: {item}".
	UIKeyPlaylistUpNextTitle = "playlist.up_next.title"
	// UIKeyPlaylistSwitchingTitle is "Switching to {item}".
	UIKeyPlaylistSwitchingTitle = "playlist.switching_to.title"
	// UIKeyPlaylistPausedTitle is "Playlist paused".
	UIKeyPlaylistPausedTitle = "playlist.paused.title"
	// UIKeyPlaylistStartFailedTitle is "Couldn't start {item}".
	UIKeyPlaylistStartFailedTitle = "playlist.start_failed.title"
	// UIKeyPlaylistUpNextNotice is "Up next: {item} in {seconds}s", shown
	// where a picker cannot be.
	UIKeyPlaylistUpNextNotice = "playlist.up_next.notice"
	// UIKeyPlaylistPausedNotice is "Playlist paused. Scan the card again to
	// continue", shown where a picker cannot be.
	UIKeyPlaylistPausedNotice = "playlist.paused.notice"

	// UIKeyPlaylistStopChoice is "Stop playlist".
	UIKeyPlaylistStopChoice = "playlist.stop.choice"
	// UIKeyPlaylistPlayNowChoice is "Play now".
	UIKeyPlaylistPlayNowChoice = "playlist.play_now.choice"
	// UIKeyPlaylistPlayNextChoice is "Play next: {next}".
	UIKeyPlaylistPlayNextChoice = "playlist.play_next.choice"
	// UIKeyPlaylistTryAgainChoice is "Try again".
	UIKeyPlaylistTryAgainChoice = "playlist.try_again.choice"
	// UIKeyPlaylistSkipChoice is "Skip".
	UIKeyPlaylistSkipChoice = "playlist.skip.choice"
	// UIKeyPlaylistStayChoice is "Stay on this".
	UIKeyPlaylistStayChoice = "playlist.stay.choice"
	// UIKeyPlaylistStopRotatingChoice is "Stop rotating".
	UIKeyPlaylistStopRotatingChoice = "playlist.stop_rotating.choice"
)

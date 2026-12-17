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

package kodi

import (
	"encoding/json"
)

// Player represents an active Kodi player
type Player struct {
	Type string `json:"type"`
	ID   int    `json:"playerid"`
}

// Movie represents a movie in Kodi's library
type Movie struct {
	UniqueIDs map[string]string `json:"uniqueid,omitempty"`
	Label     string            `json:"label"`
	File      string            `json:"file,omitempty"`
	ID        int               `json:"movieid"`
}

// TVShow represents a TV show in Kodi's library
type TVShow struct {
	UniqueIDs map[string]string `json:"uniqueid,omitempty"`
	Label     string            `json:"label"`
	ID        int               `json:"tvshowid"`
}

// Episode represents a TV episode in Kodi's library
type Episode struct {
	UniqueIDs map[string]string `json:"uniqueid,omitempty"`
	Label     string            `json:"label"`
	ShowTitle string            `json:"showtitle,omitempty"`
	File      string            `json:"file,omitempty"`
	ID        int               `json:"episodeid"`
	TVShowID  int               `json:"tvshowid"`
	Season    int               `json:"season"`
	Episode   int               `json:"episode"`
}

// Song represents a song in Kodi's library
type Song struct {
	Label    string `json:"label"`
	File     string `json:"file,omitempty"`
	Artist   string `json:"displayartist"` // Use displayartist (string) instead of artist (array)
	Album    string `json:"album"`
	ID       int    `json:"songid"`
	AlbumID  int    `json:"albumid"`
	Duration int    `json:"duration"`
	Track    int    `json:"track"`
	Disc     int    `json:"disc"`
}

// Album represents an album in Kodi's library
type Album struct {
	Label  string `json:"label"`
	Artist string `json:"displayartist"` // Use displayartist (string) instead of artist (array)
	ID     int    `json:"albumid"`
	Year   int    `json:"year"`
}

// Artist represents an artist in Kodi's library
type Artist struct {
	Label string `json:"label"`
	ID    int    `json:"artistid"`
}

// APIMethod represents Kodi JSON-RPC API methods
type APIMethod string

// Kodi API methods
const (
	APIMethodPlayerOpen              APIMethod = "Player.Open"
	APIMethodPlayerGetActivePlayers  APIMethod = "Player.GetActivePlayers"
	APIMethodPlayerGetItem           APIMethod = "Player.GetItem"
	APIMethodPlayerStop              APIMethod = "Player.Stop"
	APIMethodVideoLibraryGetMovies   APIMethod = "VideoLibrary.GetMovies"
	APIMethodVideoLibraryGetTVShows  APIMethod = "VideoLibrary.GetTVShows"
	APIMethodJSONRPCVersion          APIMethod = "JSONRPC.Version"
	APIMethodVideoLibraryGetEpisodes APIMethod = "VideoLibrary.GetEpisodes"

	APIMethodVideoLibraryGetMovieDetails   APIMethod = "VideoLibrary.GetMovieDetails"
	APIMethodVideoLibraryGetEpisodeDetails APIMethod = "VideoLibrary.GetEpisodeDetails"

	// Audio Library
	APIMethodAudioLibraryGetSongs   APIMethod = "AudioLibrary.GetSongs"
	APIMethodAudioLibraryGetAlbums  APIMethod = "AudioLibrary.GetAlbums"
	APIMethodAudioLibraryGetArtists APIMethod = "AudioLibrary.GetArtists"

	// Playlist Management (for collections)
	APIMethodPlaylistClear APIMethod = "Playlist.Clear"
	APIMethodPlaylistAdd   APIMethod = "Playlist.Add"

	// Player Controls
	APIMethodPlayerPlayPause APIMethod = "Player.PlayPause"
	APIMethodPlayerSetSpeed  APIMethod = "Player.SetSpeed"
	APIMethodPlayerGoTo      APIMethod = "Player.GoTo"
	APIMethodPlayerSetRepeat APIMethod = "Player.SetRepeat"

	// Application Control
	APIMethodApplicationQuit APIMethod = "Application.Quit"
)

// APIPayload represents a Kodi JSON-RPC request
type APIPayload struct {
	Params  any       `json:"params,omitempty"`
	JSONRPC string    `json:"jsonrpc"`
	ID      string    `json:"id"`
	Method  APIMethod `json:"method"`
}

// APIError represents a Kodi JSON-RPC error
type APIError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

// Kodi answers a details request for a library ID that names no item with
// InvalidParams up to Kodi 21 and with its own NotFound code from Kodi 22.
const (
	apiErrorInvalidParams = -32602
	apiErrorNotFound      = -32098
)

func (e *APIError) Error() string { return e.Message }

// VideoLibraryGetMovieDetailsParams represents parameters for
// VideoLibrary.GetMovieDetails.
type VideoLibraryGetMovieDetailsParams struct {
	Properties []string `json:"properties,omitempty"`
	MovieID    int      `json:"movieid"`
}

// VideoLibraryGetMovieDetailsResponse represents the response from
// VideoLibrary.GetMovieDetails.
type VideoLibraryGetMovieDetailsResponse struct {
	Movie Movie `json:"moviedetails"`
}

// VideoLibraryGetEpisodeDetailsParams represents parameters for
// VideoLibrary.GetEpisodeDetails.
type VideoLibraryGetEpisodeDetailsParams struct {
	Properties []string `json:"properties,omitempty"`
	EpisodeID  int      `json:"episodeid"`
}

// VideoLibraryGetEpisodeDetailsResponse represents the response from
// VideoLibrary.GetEpisodeDetails.
type VideoLibraryGetEpisodeDetailsResponse struct {
	Episode Episode `json:"episodedetails"`
}

// APIResponse represents a Kodi JSON-RPC response
type APIResponse struct {
	Error   *APIError       `json:"error,omitempty"`
	ID      string          `json:"id"`
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result"`
}

// Item represents a media item that can be played
type Item struct {
	Label      string `json:"label,omitempty"`
	File       string `json:"file,omitempty"`
	MovieID    int    `json:"movieid,omitempty"`
	TVShowID   int    `json:"tvshowid,omitempty"`
	EpisodeID  int    `json:"episodeid,omitempty"`
	SongID     int    `json:"songid,omitempty"`
	AlbumID    int    `json:"albumid,omitempty"`
	ArtistID   int    `json:"artistid,omitempty"`
	PlaylistID int    `json:"playlistid,omitempty"`
}

// ItemOptions represents options for playing a media item
type ItemOptions struct {
	// Repeat is sent as "off" only when Core is tracking natural completion,
	// so a repeating Kodi cannot loop the item forever.
	Repeat string `json:"repeat,omitempty"`
	Resume bool   `json:"resume"`
}

// PlayerOpenParams represents parameters for Player.Open API method
//
//nolint:govet // field order is the JSON key order sent to Kodi
type PlayerOpenParams struct {
	Item    Item        `json:"item"`
	Options ItemOptions `json:"options,omitempty"`
}

// PlayerStopParams represents parameters for Player.Stop API method
type PlayerStopParams struct {
	PlayerID int `json:"playerid"`
}

// PlayerPlayPauseParams represents parameters for Player.PlayPause API method
type PlayerPlayPauseParams struct {
	PlayerID int `json:"playerid"`
}

// PlayerSetPlayingParams represents parameters for Player.PlayPause with an
// explicit play state: true resumes playback, false pauses it.
type PlayerSetPlayingParams struct {
	PlayerID int  `json:"playerid"`
	Play     bool `json:"play"`
}

// PlayerSetRepeatParams represents parameters for Player.SetRepeat API method
type PlayerSetRepeatParams struct {
	Repeat   string `json:"repeat"`
	PlayerID int    `json:"playerid"`
}

// PlayerSetSpeedParams represents parameters for Player.SetSpeed API method
type PlayerSetSpeedParams struct {
	Speed    string `json:"speed"`
	PlayerID int    `json:"playerid"`
}

// PlayerGoToParams represents parameters for Player.GoTo API method
type PlayerGoToParams struct {
	To       string `json:"to"`
	PlayerID int    `json:"playerid"`
}

// VideoLibraryGetMoviesResponse represents the response from VideoLibrary.GetMovies
type VideoLibraryGetMoviesResponse struct {
	Movies []Movie `json:"movies"`
}

// VideoLibraryGetTVShowsResponse represents the response from VideoLibrary.GetTVShows
type VideoLibraryGetTVShowsResponse struct {
	TVShows []TVShow `json:"tvshows"`
}

// VideoLibraryGetEpisodesParams represents parameters for VideoLibrary.GetEpisodes API method
type VideoLibraryGetEpisodesParams struct {
	Properties []string `json:"properties,omitempty"`
	TVShowID   int      `json:"tvshowid"`
}

// VideoLibraryGetEpisodesResponse represents the response from VideoLibrary.GetEpisodes
type VideoLibraryGetEpisodesResponse struct {
	Episodes []Episode `json:"episodes"`
}

// AudioLibraryGetSongsResponse represents the response from AudioLibrary.GetSongs
type AudioLibraryGetSongsResponse struct {
	Songs []Song `json:"songs"`
}

// AudioLibraryGetAlbumsResponse represents the response from AudioLibrary.GetAlbums
type AudioLibraryGetAlbumsResponse struct {
	Albums []Album `json:"albums"`
}

// AudioLibraryGetArtistsResponse represents the response from AudioLibrary.GetArtists
type AudioLibraryGetArtistsResponse struct {
	Artists []Artist `json:"artists"`
}

// VideoLibraryGetMoviesParams represents parameters for VideoLibrary.GetMovies API method
type VideoLibraryGetMoviesParams struct {
	Properties []string `json:"properties,omitempty"`
}

// VideoLibraryGetTVShowsParams represents parameters for VideoLibrary.GetTVShows API method
type VideoLibraryGetTVShowsParams struct {
	Properties []string `json:"properties,omitempty"`
}

// AudioLibraryGetAlbumsParams represents parameters for AudioLibrary.GetAlbums API method
type AudioLibraryGetAlbumsParams struct {
	Properties []string `json:"properties,omitempty"`
}

// AudioLibraryGetArtistsParams represents parameters for AudioLibrary.GetArtists API method
type AudioLibraryGetArtistsParams struct {
	Properties []string `json:"properties,omitempty"`
}

// PlaylistClearParams represents parameters for Playlist.Clear API method
type PlaylistClearParams struct {
	PlaylistID int `json:"playlistid"`
}

// PlaylistAddParams represents parameters for Playlist.Add API method
type PlaylistAddParams struct {
	Item       []PlaylistItemSongID `json:"item"`
	PlaylistID int                  `json:"playlistid"`
}

// PlaylistAddEpisodesParams represents parameters for Playlist.Add API method with episodes
type PlaylistAddEpisodesParams struct {
	Item       []PlaylistItemEpisodeID `json:"item"`
	PlaylistID int                     `json:"playlistid"`
}

// PlaylistItemSongID represents a song item for playlist operations
type PlaylistItemSongID struct {
	SongID int `json:"songid"`
}

// PlaylistItemEpisodeID represents an episode item for playlist operations
type PlaylistItemEpisodeID struct {
	EpisodeID int `json:"episodeid"`
}

// SongFilter narrows AudioLibrary.GetSongs to the songs of one album or artist.
type SongFilter struct {
	AlbumID  int `json:"albumid,omitempty"`
	ArtistID int `json:"artistid,omitempty"`
}

// AudioLibraryGetSongsParams represents parameters for AudioLibrary.GetSongs API method
type AudioLibraryGetSongsParams struct {
	Filter     *SongFilter `json:"filter,omitempty"`
	Properties []string    `json:"properties,omitempty"`
}

// PlayerGetItemParams represents parameters for Player.GetItem API method
type PlayerGetItemParams struct {
	Properties []string `json:"properties"`
	PlayerID   int      `json:"playerid"`
}

// PlayerItem represents the currently playing item
type PlayerItem struct {
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	File      string   `json:"file,omitempty"`
	Title     string   `json:"title,omitempty"`
	Album     string   `json:"album,omitempty"`
	ShowTitle string   `json:"showtitle,omitempty"`
	Artist    []string `json:"artist,omitempty"`
	Season    int      `json:"season,omitempty"`
	Episode   int      `json:"episode,omitempty"`
	Year      int      `json:"year,omitempty"`
}

// PlayerGetItemResponse represents the response from Player.GetItem
type PlayerGetItemResponse struct {
	Item PlayerItem `json:"item"`
}

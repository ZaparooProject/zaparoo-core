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

// Package plexlib imports film, TV and music metadata and artwork from a
// Plex server's library into the media database. Items indexed from Plex
// carry their rating key in their path, so every match is exact.
package plexlib

import (
	"context"
	"errors"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/plex"
	"github.com/jonboulle/clockwork"
)

const (
	// ScraperID names this scraper in media.scrape and its status.
	ScraperID = "plex"
	// ImageDir is the folder, under the configured image folder, artwork is
	// stored in.
	ImageDir = "plex"
)

// definition is the Plex scraper: its library sections in scrape order.
//
//nolint:gochecknoglobals // A fixed table.
var definition = &libraryserver.Definition[*plex.Client]{
	ID:       ScraperID,
	Name:     "Plex",
	ImageDir: ImageDir,
	Kinds: []libraryserver.Kind[*plex.Client]{
		{
			Launcher: plex.NewPlexMovieLauncher, Load: loadMovies,
			System: systemdefs.SystemMovie, Scheme: shared.SchemePlexMovie,
		},
		{
			Launcher: plex.NewPlexTVShowLauncher, Load: loadShows,
			System: systemdefs.SystemTVShow, Scheme: shared.SchemePlexShow,
		},
		{
			Launcher: plex.NewPlexTVLauncher, Load: loadEpisodes,
			System: systemdefs.SystemTVEpisode, Scheme: shared.SchemePlexEpisode,
		},
		{
			Launcher: plex.NewPlexAlbumLauncher, Load: loadAlbums,
			System: systemdefs.SystemMusicAlbum, Scheme: shared.SchemePlexAlbum,
		},
		{
			Launcher: plex.NewPlexArtistLauncher, Load: loadArtists,
			System: systemdefs.SystemMusicArtist, Scheme: shared.SchemePlexArtist,
		},
		{
			Launcher: plex.NewPlexSongLauncher, Load: loadTracks,
			System: systemdefs.SystemMusicTrack, Scheme: shared.SchemePlexSong,
		},
	},
	ImageNotFound: plex.ErrImageNotFound,
	// Plex scales artwork to max_image_size before sending it; the cap
	// covers an original Plex will not scale.
	ImageMaxBytes:      16 << 20,
	FingerprintVersion: 1,
}

// SupportedSystems are the systems Plex library items are indexed in.
func SupportedSystems() []string {
	return definition.SupportedSystems()
}

// NewPlatformScraper returns the Plex scraper. It runs after an index that
// read the Plex library, and can be run by hand.
func NewPlatformScraper() platforms.Scraper {
	return libraryserver.NewScraper(definition, &libraryserver.Deps[*plex.Client]{
		Clock: clockwork.NewRealClock(), FreeSpace: helpers.FreeDiskSpace, Client: newClient,
	})
}

// newClient connects to the launcher's server, the one its scanner reads.
func newClient(cfg *config.Instance, l *platforms.Launcher) (*plex.Client, error) {
	return plex.NewLauncherClient(cfg, l.ID, l.Groups), nil
}

// Dir is the folder artwork is stored in: the plex folder of the configured
// image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	return libraryserver.ImageRoot(cfg, pl, ImageDir)
}

func itemID(item *plex.LibraryItem) string { return item.RatingKey }

// libraryErr labels a failed library read. A server that refuses the token
// Core holds for it is a fault the user has to fix by linking Plex again,
// not a server that is away. With no token there is nothing to fix here:
// the server is passed over as the launcher's scanner passes it over.
func libraryErr(c *plex.Client, err error) error {
	if errors.Is(err, plex.ErrUnauthorized) && c.ServerToken() != "" {
		return plex.ErrUnauthorized
	}
	return err
}

type loader func(*plex.Client, context.Context) ([]plex.LibraryItem, error)

type mapper func(*plex.LibraryItem, *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art)

type sourceLoader func(context.Context, *plex.Client, string) (*libraryserver.Source, error)

func load(list loader, write mapper) sourceLoader {
	return func(ctx context.Context, c *plex.Client, server string) (*libraryserver.Source, error) {
		items, err := list(c, ctx)
		if err != nil {
			return nil, libraryErr(c, err)
		}
		return libraryserver.NewSource(server, items, itemID, write, 0), nil
	}
}

//nolint:gochecknoglobals // Fixed loaders.
var (
	loadMovies  = load((*plex.Client).LibraryMovies, movieWrite)
	loadShows   = load((*plex.Client).LibraryShows, showWrite)
	loadAlbums  = load((*plex.Client).LibraryAlbums, albumWrite)
	loadArtists = load((*plex.Client).LibraryArtists, artistWrite)
)

// parents reads the shows or albums leaf items belong to, keyed by rating
// key, with a digest of them all, so an edit to a show or album is seen as
// a changed library.
func parents(
	ctx context.Context, c *plex.Client, list loader, prefix string,
) (byKey map[string]*plex.LibraryItem, sum uint64, err error) {
	items, err := list(c, ctx)
	if err != nil {
		return nil, 0, libraryErr(c, err)
	}
	byKey = make(map[string]*plex.LibraryItem, len(items))
	for i := range items {
		byKey[items[i].RatingKey] = &items[i]
		sum += libraryserver.ItemDigest(prefix+items[i].RatingKey, &items[i])
	}
	return byKey, sum, nil
}

// loadEpisodes reads every episode and the shows they belong to, whose
// genres, studio, content rating and countries every episode shares.
func loadEpisodes(ctx context.Context, c *plex.Client, server string) (*libraryserver.Source, error) {
	shows, sum, err := parents(ctx, c, (*plex.Client).LibraryShows, "show")
	if err != nil {
		return nil, err
	}
	items, err := c.LibraryEpisodes(ctx)
	if err != nil {
		return nil, libraryErr(c, err)
	}
	return libraryserver.NewSource(server, items, itemID,
		func(e *plex.LibraryItem, u *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
			return episodeWrite(e, shows[e.GrandparentRatingKey], u)
		}, sum), nil
}

// loadTracks reads every track and the albums they belong to, whose genres,
// styles, moods, year and label every track shares. Plex lists tracks
// without these.
func loadTracks(ctx context.Context, c *plex.Client, server string) (*libraryserver.Source, error) {
	albums, sum, err := parents(ctx, c, (*plex.Client).LibraryAlbums, "album")
	if err != nil {
		return nil, err
	}
	items, err := c.LibraryTracks(ctx)
	if err != nil {
		return nil, libraryErr(c, err)
	}
	return libraryserver.NewSource(server, items, itemID,
		func(t *plex.LibraryItem, u *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
			return trackWrite(t, albums[t.ParentRatingKey], u)
		}, sum), nil
}

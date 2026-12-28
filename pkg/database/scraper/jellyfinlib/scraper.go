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

// Package jellyfinlib imports film, TV and music metadata and artwork from a
// Jellyfin server's library into the media database. Items indexed from
// Jellyfin carry their item ID in their path, so every match is exact.
package jellyfinlib

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/jellyfin"
	"github.com/jonboulle/clockwork"
)

const (
	// ScraperID names this scraper in media.scrape and its status.
	ScraperID = "jellyfin"
	// ImageDir is the folder, under the configured image folder, artwork is
	// stored in.
	ImageDir = "jellyfin"
)

// definition is the Jellyfin scraper: its library sections in scrape order.
//
//nolint:gochecknoglobals // A fixed table.
var definition = &libraryserver.Definition[*jellyfin.HTTPClient]{
	ID:       ScraperID,
	Name:     "Jellyfin",
	ImageDir: ImageDir,
	ItemKey:  itemKey,
	Kinds: []libraryserver.Kind[*jellyfin.HTTPClient]{
		{
			Launcher: jellyfin.NewJellyfinMovieLauncher, Load: loadMovies,
			System: systemdefs.SystemMovie, Scheme: shared.SchemeJellyfinMovie,
		},
		{
			Launcher: jellyfin.NewJellyfinTVShowLauncher, Load: loadShows,
			System: systemdefs.SystemTVShow, Scheme: shared.SchemeJellyfinShow,
		},
		{
			Launcher: jellyfin.NewJellyfinTVEpisodeLauncher, Load: loadEpisodes,
			System: systemdefs.SystemTVEpisode, Scheme: shared.SchemeJellyfinEpisode,
		},
		{
			Launcher: jellyfin.NewJellyfinAlbumLauncher, Load: loadAlbums,
			System: systemdefs.SystemMusicAlbum, Scheme: shared.SchemeJellyfinAlbum,
		},
		{
			Launcher: jellyfin.NewJellyfinArtistLauncher, Load: loadArtists,
			System: systemdefs.SystemMusicArtist, Scheme: shared.SchemeJellyfinArtist,
		},
		{
			Launcher: jellyfin.NewJellyfinSongLauncher, Load: loadSongs,
			System: systemdefs.SystemMusicTrack, Scheme: shared.SchemeJellyfinSong,
		},
	},
	ImageNotFound: jellyfin.ErrImageNotFound,
	// Jellyfin scales artwork to max_image_size before sending it; the cap
	// covers an original Jellyfin will not scale.
	ImageMaxBytes:      16 << 20,
	FingerprintVersion: 1,
}

// SupportedSystems are the systems Jellyfin library items are indexed in.
func SupportedSystems() []string {
	return definition.SupportedSystems()
}

// NewPlatformScraper returns the Jellyfin scraper. It runs after an index
// that read the Jellyfin library, and can be run by hand.
func NewPlatformScraper() platforms.Scraper {
	return libraryserver.NewScraper(definition, &libraryserver.Deps[*jellyfin.HTTPClient]{
		Clock: clockwork.NewRealClock(), FreeSpace: helpers.FreeDiskSpace, Client: newClient,
	})
}

// newClient connects to the launcher's server. A server that is no longer
// set or linked is passed over like one that cannot be reached, as the
// launcher's scanner does; a bad address is a fault.
func newClient(cfg *config.Instance, l *platforms.Launcher) (*jellyfin.HTTPClient, error) {
	c, err := jellyfin.NewClientWithLauncherID(cfg, l.ID, l.Groups)
	switch {
	case errors.Is(err, jellyfin.ErrNotConfigured) || errors.Is(err, jellyfin.ErrNotLinked):
		return nil, fmt.Errorf("connect: %w: %w", platforms.ErrScannerSourceUnreachable, err)
	case err != nil:
		return nil, fmt.Errorf("connect: %w", err)
	}
	return c, nil
}

// Dir is the folder artwork is stored in: the jellyfin folder of the
// configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	return libraryserver.ImageRoot(cfg, pl, ImageDir)
}

// itemKey is the form of a Jellyfin item ID matching compares: Jellyfin
// writes the same GUID with or without dashes and in either case.
func itemKey(id string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", ""))
}

func itemID(item *jellyfin.LibraryItem) string { return itemKey(item.ID) }

type loader func(*jellyfin.HTTPClient, context.Context) ([]jellyfin.LibraryItem, error)

type mapper func(*jellyfin.LibraryItem, *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art)

type sourceLoader func(context.Context, *jellyfin.HTTPClient, string) (*libraryserver.Source, error)

func load(list loader, write mapper) sourceLoader {
	return func(ctx context.Context, c *jellyfin.HTTPClient, server string) (*libraryserver.Source, error) {
		items, err := list(c, ctx)
		if err != nil {
			return nil, err //nolint:wrapcheck // the client labels its errors
		}
		return libraryserver.NewSource(server, items, itemID, write, 0), nil
	}
}

//nolint:gochecknoglobals // Fixed loaders.
var (
	loadShows   = load((*jellyfin.HTTPClient).LibraryShows, showWrite)
	loadSongs   = load((*jellyfin.HTTPClient).LibrarySongs, songWrite)
	loadAlbums  = load((*jellyfin.HTTPClient).LibraryAlbums, albumWrite)
	loadArtists = load((*jellyfin.HTTPClient).LibraryArtists, artistWrite)
)

// loadMovies reads every movie and the library's TMDb collections, which
// name the collection a film carries only by ID. A failed collection list
// fails the load: writing the films without it would withdraw their
// collections.
func loadMovies(ctx context.Context, c *jellyfin.HTTPClient, server string) (*libraryserver.Source, error) {
	items, err := c.LibraryMovies(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the client labels its errors
	}
	collections, err := c.LibraryCollections(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the client labels its errors
	}
	var sum uint64
	for id, name := range collections {
		sum += libraryserver.ItemDigest("collection"+id, name)
	}
	return libraryserver.NewSource(server, items, itemID,
		func(m *jellyfin.LibraryItem, u *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
			return movieWriteIn(m, collections, u)
		}, sum), nil
}

// loadEpisodes reads every episode and the series they belong to, whose
// genres, studios, rating and art every episode shares.
func loadEpisodes(ctx context.Context, c *jellyfin.HTTPClient, server string) (*libraryserver.Source, error) {
	shows, err := c.LibraryShows(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the client labels its errors
	}
	items, err := c.LibraryEpisodes(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the client labels its errors
	}
	byID := make(map[string]*jellyfin.LibraryItem, len(shows))
	var showSum uint64
	for i := range shows {
		id := itemKey(shows[i].ID)
		byID[id] = &shows[i]
		showSum += libraryserver.ItemDigest("show"+id, &shows[i])
	}
	return libraryserver.NewSource(server, items, itemID,
		func(e *jellyfin.LibraryItem, u *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
			return episodeWrite(e, byID[itemKey(e.SeriesID)], u)
		}, showSum), nil
}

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

// Package kodilib imports film, TV and music metadata and artwork from the
// Kodi library into the media database. Items indexed from Kodi carry their
// library ID in their path, so every match is exact.
package kodilib

import (
	"context"
	"fmt"
	"strconv"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libraryserver"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/jonboulle/clockwork"
)

const (
	// ScraperID names this scraper in media.scrape and its status.
	ScraperID = "kodi"
	// ImageDir is the folder, under the configured image folder, artwork is
	// stored in.
	ImageDir = "kodi"
)

// definition is the Kodi scraper: its library sections in scrape order.
//
//nolint:gochecknoglobals // A fixed table.
var definition = &libraryserver.Definition[*kodi.Client]{
	ID:       ScraperID,
	Name:     "Kodi",
	ImageDir: ImageDir,
	Kinds: []libraryserver.Kind[*kodi.Client]{
		{
			Launcher: kodi.NewKodiMovieLauncher, Load: loadMovies,
			System: systemdefs.SystemMovie, Scheme: shared.SchemeKodiMovie,
		},
		{
			Launcher: kodi.NewKodiTVShowLauncher, Load: loadShows,
			System: systemdefs.SystemTVShow, Scheme: shared.SchemeKodiShow,
		},
		{
			Launcher: kodi.NewKodiTVLauncher, Load: loadEpisodes,
			System: systemdefs.SystemTVEpisode, Scheme: shared.SchemeKodiEpisode,
		},
		{
			Launcher: kodi.NewKodiAlbumLauncher, Load: loadAlbums,
			System: systemdefs.SystemMusicAlbum, Scheme: shared.SchemeKodiAlbum,
		},
		{
			Launcher: kodi.NewKodiArtistLauncher, Load: loadArtists,
			System: systemdefs.SystemMusicArtist, Scheme: shared.SchemeKodiArtist,
		},
		{
			Launcher: kodi.NewKodiSongLauncher, Load: loadSongs,
			System: systemdefs.SystemMusicTrack, Scheme: shared.SchemeKodiSong,
		},
	},
	ImageNotFound: kodi.ErrImageNotFound,
	// Kodi sends artwork at its original size; it is scaled down after
	// download.
	ImageMaxBytes:      16 << 20,
	FingerprintVersion: 1,
}

// SupportedSystems are the systems Kodi library items are indexed in.
func SupportedSystems() []string {
	return definition.SupportedSystems()
}

// NewPlatformScraper returns the Kodi scraper. It runs after an index that
// read Kodi's library, and can be run by hand.
func NewPlatformScraper() platforms.Scraper {
	return libraryserver.NewScraper(definition, &libraryserver.Deps[*kodi.Client]{
		Clock: clockwork.NewRealClock(), FreeSpace: helpers.FreeDiskSpace, Client: newClient,
	})
}

func newClient(cfg *config.Instance, l *platforms.Launcher) (*kodi.Client, error) {
	c := kodi.NewLibraryClient(cfg, l.ID, l.Groups)
	if c == nil {
		return nil, fmt.Errorf("%w: no client", platforms.ErrScannerSourceUnreachable)
	}
	return c, nil
}

// Dir is the folder artwork is stored in: the kodi folder of the configured
// image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	return libraryserver.ImageRoot(cfg, pl, ImageDir)
}

func intKey[T any](id func(*T) int) func(*T) string {
	return func(item *T) string { return strconv.Itoa(id(item)) }
}

func loadMovies(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	items, err := c.LibraryMovies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list movies: %w", err)
	}
	return libraryserver.NewSource(server, items,
		intKey(func(m *kodi.MovieDetails) int { return m.ID }), movieWrite, 0), nil
}

func loadShows(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	items, err := c.LibraryTVShows(ctx)
	if err != nil {
		return nil, fmt.Errorf("list shows: %w", err)
	}
	return libraryserver.NewSource(server, items,
		intKey(func(s *kodi.TVShowDetails) int { return s.ID }), tvShowWrite, 0), nil
}

// loadEpisodes reads every episode and the shows they belong to, whose
// genres, studios, rating and art every episode shares.
func loadEpisodes(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	shows, err := c.LibraryTVShows(ctx)
	if err != nil {
		return nil, fmt.Errorf("list shows: %w", err)
	}
	items, err := c.LibraryEpisodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list episodes: %w", err)
	}
	byID := make(map[int]*kodi.TVShowDetails, len(shows))
	var showSum uint64
	for i := range shows {
		byID[shows[i].ID] = &shows[i]
		showSum += libraryserver.ItemDigest("show"+strconv.Itoa(shows[i].ID), &shows[i])
	}
	return libraryserver.NewSource(server, items, intKey(func(e *kodi.EpisodeDetails) int { return e.ID }),
		func(e *kodi.EpisodeDetails, u *scraper.UnmappedValues) (*database.ScrapeWrite, []libraryserver.Art) {
			return episodeWrite(e, byID[e.TVShowID], u)
		}, showSum), nil
}

func loadSongs(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	items, err := c.LibrarySongs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list songs: %w", err)
	}
	return libraryserver.NewSource(server, items,
		intKey(func(s *kodi.SongDetails) int { return s.ID }), songWrite, 0), nil
}

func loadAlbums(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	items, err := c.LibraryAlbums(ctx)
	if err != nil {
		return nil, fmt.Errorf("list albums: %w", err)
	}
	return libraryserver.NewSource(server, items,
		intKey(func(a *kodi.AlbumDetails) int { return a.ID }), albumWrite, 0), nil
}

func loadArtists(ctx context.Context, c *kodi.Client, server string) (*libraryserver.Source, error) {
	items, err := c.LibraryArtists(ctx)
	if err != nil {
		return nil, fmt.Errorf("list artists: %w", err)
	}
	return libraryserver.NewSource(server, items,
		intKey(func(a *kodi.ArtistDetails) int { return a.ID }), artistWrite, 0), nil
}

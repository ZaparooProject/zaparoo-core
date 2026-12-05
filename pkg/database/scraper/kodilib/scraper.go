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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/kodi"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// ScraperID names this scraper in media.scrape and its status.
	ScraperID   = "kodi"
	scraperName = "Kodi"
	// fingerprintVersion is bumped when a change to matching or writes means
	// an unchanged system has to be scraped again.
	fingerprintVersion = 1
)

// kind is one Kodi library section: the system its items are indexed in,
// the path scheme that carries their library ID and the launcher whose
// settings name the server.
type kind struct {
	launcher func() platforms.Launcher
	load     func(ctx context.Context, c *kodi.Client, server string) (*source, error)
	system   string
	scheme   string
}

// kinds are the library sections in scrape order.
//
//nolint:gochecknoglobals // A fixed table.
var kinds = []kind{
	{kodi.NewKodiMovieLauncher, loadMovies, systemdefs.SystemMovie, shared.SchemeKodiMovie},
	{kodi.NewKodiTVShowLauncher, loadShows, systemdefs.SystemTVShow, shared.SchemeKodiShow},
	{kodi.NewKodiTVLauncher, loadEpisodes, systemdefs.SystemTVEpisode, shared.SchemeKodiEpisode},
	{kodi.NewKodiAlbumLauncher, loadAlbums, systemdefs.SystemMusicAlbum, shared.SchemeKodiAlbum},
	{kodi.NewKodiArtistLauncher, loadArtists, systemdefs.SystemMusicArtist, shared.SchemeKodiArtist},
	{kodi.NewKodiSongLauncher, loadSongs, systemdefs.SystemMusicTrack, shared.SchemeKodiSong},
}

func kindFor(systemID string) (kind, bool) {
	for _, k := range kinds {
		if k.system == systemID {
			return k, true
		}
	}
	return kind{}, false
}

// SupportedSystems are the systems Kodi library items are indexed in.
func SupportedSystems() []string {
	ids := make([]string, 0, len(kinds))
	for _, k := range kinds {
		ids = append(ids, k.system)
	}
	return ids
}

// launcherIDs are the launchers whose indexed items this scraper reads.
func launcherIDs() []string {
	ids := make([]string, 0, len(kinds))
	for _, k := range kinds {
		ids = append(ids, k.launcher().ID)
	}
	return ids
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	// client returns the client for a launcher's server.
	client func(cfg *config.Instance, l *platforms.Launcher) *kodi.Client
	// dir overrides Dir when set.
	dir string
}

// NewPlatformScraper returns the Kodi scraper. It runs after an index that
// read Kodi's library, and can be run by hand.
func NewPlatformScraper() platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace,
		client: func(cfg *config.Instance, l *platforms.Launcher) *kodi.Client {
			return kodi.NewLibraryClient(cfg, l.ID, l.Groups)
		},
	})
}

// Dir is the folder artwork is stored in: the kodi folder of the configured
// image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                scraperName,
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		AutoScrapeLaunchers: launcherIDs(),
		AutoScrapeOrder:     scraper.AutoOrderLibraryServer,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("kodi: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("kodi: media database is required")
			}
			if cfg == nil {
				return errors.New("kodi: config is required")
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root := d.dir
			if root == "" {
				root = Dir(cfg, pl)
			}
			wanted := make(map[string]bool)
			if !opts.SkipImages {
				for _, k := range cfg.ScraperMedia(ScraperID) {
					wanted[k] = true
				}
			}
			r := &run{
				db:           db.MediaDB,
				cfg:          cfg,
				clock:        d.clock,
				newClient:    d.client,
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				mediaWanted:  wanted,
				images:       make(map[string]string),
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
			}
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db database.MediaDBI
	// imageErr stops artwork downloads: for the rest of the run when the
	// image folder is short of space, until the next section is read when
	// the server stopped answering. Text metadata still lands.
	imageErr error
	clock    clockwork.Clock
	// images maps a server's art reference to its stored file for the run;
	// "" is art the server does not have.
	images map[string]string
	store  *mediastore.Store
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	newClient   func(cfg *config.Instance, l *platforms.Launcher) *kodi.Client
	cfg         *config.Instance
	unmapped    scraper.UnmappedValues
	// server names the current server's artwork folder.
	server       string
	opts         scraper.ScrapeOptions
	maxImageSize int
	// artworkPending is set when an image this system needed could not be
	// stored but may be on a later run, so the system is not fingerprinted
	// as done.
	artworkPending bool
}

type counts struct {
	processed, matched, skipped int
}

func (c *counts) add(o counts) {
	c.processed += o.processed
	c.matched += o.matched
	c.skipped += o.skipped
}

// systems are the requested, or all indexed, Kodi systems.
func (r *run) systems() ([]string, error) {
	indexed, err := r.db.IndexedSystems()
	if err != nil {
		return nil, fmt.Errorf("list indexed systems: %w", err)
	}
	wanted := r.opts.SystemIDs()
	var ids []string
	for _, id := range SupportedSystems() {
		if !slices.Contains(indexed, id) {
			continue
		}
		if len(wanted) > 0 && !slices.ContainsFunc(wanted, func(w string) bool { return strings.EqualFold(w, id) }) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (r *run) loop(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	defer close(ch)
	defer r.unmapped.LogSummary(ScraperID)
	bgpriority.Apply()

	if r.opts.Scope != nil {
		r.scrapeScope(ctx, ch)
		return
	}
	systems, err := r.systems()
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: fmt.Errorf("kodi: %w", err), Done: true}
		return
	}
	var total counts
	for i, systemID := range systems {
		if err := scraper.Wait(ctx, r.opts, ScraperID); err != nil {
			break
		}
		got, sysErr := r.scrapeSystem(ctx, systemID, i+1, len(systems), ch)
		total.add(got)
		if sysErr != nil {
			r.finishWithError(ctx, sysErr, systemID, total, len(systems), i+1, ch)
			return
		}
	}
	steps := max(len(systems), 1)
	ch <- scraper.ScrapeUpdate{
		Done: true, Processed: total.processed, Total: total.processed,
		Matched: total.matched, Skipped: total.skipped, TotalSteps: steps, CurrentStep: steps,
	}
}

// finishWithError ends a run. A server that cannot be reached ends it with
// only a log line: indexing queues this scraper after every index that read
// Kodi, and a Kodi that has since closed is not a fault in Core.
func (*run) finishWithError(
	ctx context.Context, err error, systemID string, total counts, steps, step int,
	ch chan<- scraper.ScrapeUpdate,
) {
	update := scraper.ScrapeUpdate{
		Done: true, SystemID: systemID, Processed: total.processed, Total: total.processed,
		Matched: total.matched, Skipped: total.skipped, TotalSteps: steps, CurrentStep: step,
	}
	switch {
	case ctx.Err() != nil:
	case sourceUnavailable(err):
		log.Warn().Err(err).Str("system", systemID).Msg("kodi: server unavailable, scrape stopped")
	default:
		update.FatalErr = fmt.Errorf("kodi: %w", err)
	}
	ch <- update
}

func sourceUnavailable(err error) bool {
	return errors.Is(err, platforms.ErrScannerSourceUnreachable) || errors.Is(err, context.DeadlineExceeded)
}

// connect reads one section of the library a system's launcher names.
func (r *run) connect(ctx context.Context, k kind) (*source, error) {
	l := k.launcher()
	c := r.newClient(r.cfg, &l)
	if c == nil {
		return nil, fmt.Errorf("%w: no client", platforms.ErrScannerSourceUnreachable)
	}
	server := c.ServerURL()
	r.server = strconv.FormatUint(scraper.NameDigest(server), 16)
	src, err := k.load(ctx, c, server)
	if err != nil {
		return nil, fmt.Errorf("read the library for %s: %w", k.system, err)
	}
	src.client = c
	// A server that stopped answering for one section's artwork may answer
	// for the next; a full image folder stays full.
	if r.imageErr != nil && !errors.Is(r.imageErr, mediastore.ErrLowSpace) {
		r.imageErr = nil
	}
	return src, nil
}

func (r *run) scrapeSystem(
	ctx context.Context, systemID string, step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	k, ok := kindFor(systemID)
	if !ok {
		return counts{}, nil
	}
	rows, err := r.db.GetMediaBySystemID(systemID)
	if err != nil {
		return counts{}, fmt.Errorf("load media for %s: %w", systemID, err)
	}
	rows = slices.DeleteFunc(rows, func(row database.MediaWithFullPath) bool {
		return row.IsMissing || !isScheme(row.Path, k.scheme)
	})
	if len(rows) == 0 {
		// Nothing indexed from Kodi, so the server is not asked.
		return counts{}, nil
	}
	src, err := r.connect(ctx, k)
	if err != nil {
		return counts{}, err
	}
	state := src.state + " " + r.imageState()
	if r.opts.FillMissing &&
		scraper.SystemUnchanged(ctx, r.db, ScraperID, systemID, fingerprintVersion, state) {
		log.Debug().Str("system", systemID).Msg("kodi: library unchanged, system skipped")
		ch <- scraper.ScrapeUpdate{SystemID: systemID, TotalSteps: steps, CurrentStep: step}
		return counts{}, nil
	}
	system, err := r.db.FindSystemBySystemID(systemID)
	if err != nil {
		return counts{}, fmt.Errorf("find system %s: %w", systemID, err)
	}
	done, err := r.completed(ctx, system.DBID)
	if err != nil {
		return counts{}, err
	}
	// leftAlone is set when rows are passed over: rows an ordinary run
	// scraped before, or rows an earlier attempt of a resumed run wrote.
	// Either way they have not seen this state.
	leftAlone := len(done) > 0
	rows = slices.DeleteFunc(rows, func(row database.MediaWithFullPath) bool {
		_, finished := done[row.DBID]
		return finished
	})
	r.artworkPending = false
	c, err := r.apply(ctx, systemID, k, src, rows, step, steps, ch)
	if err != nil {
		return c, err
	}
	// The state is recorded only when every row has seen it, so a later
	// fill-missing run still looks at rows this run left alone, and at
	// artwork that may download next time.
	if !leftAlone && !r.artworkPending {
		if rememberErr := scraper.RememberSystem(
			ctx, r.db, ScraperID, systemID, fingerprintVersion, state,
		); rememberErr != nil {
			log.Debug().Err(rememberErr).Msg("kodi: system fingerprint not stored")
		}
	}
	return c, nil
}

// imageState describes the artwork a run asks for, so a fill-missing run
// after one that skipped images, or with other media kinds or another size,
// is not passed over as unchanged.
func (r *run) imageState() string {
	if r.opts.SkipImages || len(r.mediaWanted) == 0 {
		return "images=none"
	}
	kinds := slices.Sorted(maps.Keys(r.mediaWanted))
	return fmt.Sprintf("images=%s size=%d", strings.Join(kinds, ","), r.maxImageSize)
}

// completed lists the media rows this run leaves alone.
func (r *run) completed(ctx context.Context, systemDBID int64) (map[int64]struct{}, error) {
	var (
		done map[int64]struct{}
		err  error
	)
	switch {
	case r.opts.RunID != "" && (r.opts.Force || r.opts.FillMissing):
		done, err = r.db.GetScrapeRunMediaIDs(ctx, ScraperID, r.opts.RunID, systemDBID)
	case !r.opts.Force && !r.opts.FillMissing:
		done, err = r.db.GetScrapedMediaIDs(ctx, ScraperID, systemDBID)
	}
	if err != nil {
		return nil, fmt.Errorf("load scraped media: %w", err)
	}
	return done, nil
}

// apply builds and writes each row's metadata a batch at a time, so artwork
// downloads and progress interleave with the writes.
func (r *run) apply(
	ctx context.Context, systemID string, k kind, src *source, rows []database.MediaWithFullPath,
	step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	var c counts
	total := len(rows)
	progress := func(err error) {
		ch <- scraper.ScrapeUpdate{
			Err: err, SystemID: systemID, Processed: c.processed, Total: total,
			Matched: c.matched, Skipped: c.skipped, TotalSteps: steps, CurrentStep: step,
		}
	}
	progress(nil)
	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
	for i := range rows {
		if err := scraper.Wait(ctx, r.opts, ScraperID); err != nil {
			stopErr = err
			break
		}
		row := &rows[i]
		write, err := r.buildRow(ctx, k, src, row)
		if ctx.Err() != nil {
			// Cancelled mid-row: not processed.
			stopErr = ctx.Err()
			break
		}
		c.processed++
		if write == nil {
			// An item the server no longer has is left for the index to drop.
			c.skipped++
			progress(nil)
			continue
		}
		c.matched++
		batch.Queue(database.ScrapeWriteTarget{MediaDBID: row.DBID, MediaTitleDBID: row.MediaTitleDBID, Write: write})
		if batch.Due() {
			if flushErr := batch.Flush(ctx); flushErr != nil {
				r.store.Forget()
				return c, fmt.Errorf("save scraped rows: %w", flushErr)
			}
		}
		if err != nil {
			progress(&scraper.SourceError{Path: row.Path, Err: err})
			continue
		}
		progress(nil)
	}
	// Work that finished is kept even when the run was cancelled.
	if err := batch.Flush(context.WithoutCancel(ctx)); err != nil {
		// Rows may not be saved, so no file is cleaned up.
		r.store.Forget()
		return c, fmt.Errorf("save scraped rows: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	// Cleaning can delete files the cache names.
	clear(r.images)
	return c, stopErr
}

// buildRow returns a row's write, or nil when its item is not on the server.
// A row that lost some artwork keeps what it got but is not marked done, so
// the next run fetches the rest; the error says why.
func (r *run) buildRow(
	ctx context.Context, k kind, src *source, row *database.MediaWithFullPath,
) (*database.ScrapeWrite, error) {
	id, err := virtualpath.ExtractSchemeID(row.Path, k.scheme)
	if err != nil {
		return nil, nil //nolint:nilnil,nilerr // a row with no library ID has no item
	}
	build, ok := src.items[id]
	if !ok {
		return nil, nil //nolint:nilnil // an item the server no longer has
	}
	write, art := build(&r.unmapped)
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	var mediaErr error
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 {
		var props []database.MediaProperty
		props, mediaErr = r.downloadArt(ctx, src.client, art)
		write.MediaProps = append(write.MediaProps, props...)
	}
	if mediaErr == nil {
		r.markDone(write)
	}
	return write, mediaErr
}

func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

func (r *run) scrapeScope(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	selection, err := scraper.LoadScopedSelection(ctx, r.db, r.opts, ScraperID)
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: fmt.Errorf("kodi: %w", err), Done: true}
		return
	}
	media, _ := selection.Pending()
	k, ok := kindFor(r.opts.Scope.SystemID)
	if len(media) == 0 || !ok {
		scraper.ApplyScopedTargets(ctx, r.db, r.opts, selection, nil, ch)
		return
	}
	src, err := r.connect(ctx, k)
	if err != nil {
		r.finishWithError(ctx, err, r.opts.Scope.SystemID, counts{}, 1, 1, ch)
		return
	}
	targets := make([]database.ScrapeWriteTarget, 0, len(media))
	for i := range media {
		if err := ctx.Err(); err != nil {
			break
		}
		write, buildErr := r.buildRow(ctx, k, src, &media[i])
		if buildErr != nil {
			// Carry the run's totals: a status published with them zeroed
			// resets the progress the caller is already showing.
			ch <- scraper.ScrapeUpdate{
				SystemID: r.opts.Scope.SystemID, Total: len(selection.Media), TotalSteps: 1, CurrentStep: 1,
				Err: &scraper.SourceError{Path: media[i].Path, Err: buildErr},
			}
		}
		if write == nil {
			continue
		}
		targets = append(targets, database.ScrapeWriteTarget{
			MediaDBID: media[i].DBID, MediaTitleDBID: media[i].MediaTitleDBID, Write: write,
		})
	}
	scraper.ApplyScopedTargets(ctx, r.db, r.opts, selection, targets, ch)
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	clear(r.images)
}

func isScheme(path, scheme string) bool {
	_, err := virtualpath.ExtractSchemeID(path, scheme)
	return err == nil
}

// source is one library section as the server reports it: a digest of its
// items, to tell whether it changed since the last run, and each item's
// write by library ID.
type source struct {
	client *kodi.Client
	items  map[string]func(*scraper.UnmappedValues) (*database.ScrapeWrite, []artRef)
	state  string
}

// newSource keys items by library ID and digests each item's reply.
func newSource[T any](
	server string, items []T, id func(*T) int,
	build func(*T, *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef),
	extra uint64,
) *source {
	src := &source{items: make(map[string]func(*scraper.UnmappedValues) (*database.ScrapeWrite, []artRef), len(items))}
	sum := extra
	for i := range items {
		item := &items[i]
		key := strconv.Itoa(id(item))
		sum += itemDigest(key, item)
		src.items[key] = func(u *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
			return build(item, u)
		}
	}
	src.state = fmt.Sprintf("server=%s items=%d digest=%x", server, len(items), sum)
	return src
}

// itemDigest fingerprints one item's metadata, so an edit on the server
// shows up as a changed library.
func itemDigest(key string, item any) uint64 {
	data, err := json.Marshal(item)
	if err != nil {
		return scraper.NameDigest(key)
	}
	return scraper.NameDigest(key + "\x00" + string(data))
}

func loadMovies(ctx context.Context, c *kodi.Client, server string) (*source, error) {
	items, err := c.LibraryMovies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list movies: %w", err)
	}
	return newSource(server, items, func(m *kodi.MovieDetails) int { return m.ID }, movieWrite, 0), nil
}

func loadShows(ctx context.Context, c *kodi.Client, server string) (*source, error) {
	items, err := c.LibraryTVShows(ctx)
	if err != nil {
		return nil, fmt.Errorf("list shows: %w", err)
	}
	return newSource(server, items, func(s *kodi.TVShowDetails) int { return s.ID }, tvShowWrite, 0), nil
}

// loadEpisodes reads every episode and the shows they belong to, whose
// genres, studios, rating and art every episode shares.
func loadEpisodes(ctx context.Context, c *kodi.Client, server string) (*source, error) {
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
		showSum += itemDigest("show"+strconv.Itoa(shows[i].ID), &shows[i])
	}
	return newSource(server, items, func(e *kodi.EpisodeDetails) int { return e.ID },
		func(e *kodi.EpisodeDetails, u *scraper.UnmappedValues) (*database.ScrapeWrite, []artRef) {
			return episodeWrite(e, byID[e.TVShowID], u)
		}, showSum), nil
}

func loadSongs(ctx context.Context, c *kodi.Client, server string) (*source, error) {
	items, err := c.LibrarySongs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list songs: %w", err)
	}
	return newSource(server, items, func(s *kodi.SongDetails) int { return s.ID }, songWrite, 0), nil
}

func loadAlbums(ctx context.Context, c *kodi.Client, server string) (*source, error) {
	items, err := c.LibraryAlbums(ctx)
	if err != nil {
		return nil, fmt.Errorf("list albums: %w", err)
	}
	return newSource(server, items, func(a *kodi.AlbumDetails) int { return a.ID }, albumWrite, 0), nil
}

func loadArtists(ctx context.Context, c *kodi.Client, server string) (*source, error) {
	items, err := c.LibraryArtists(ctx)
	if err != nil {
		return nil, fmt.Errorf("list artists: %w", err)
	}
	return newSource(server, items, func(a *kodi.ArtistDetails) int { return a.ID }, artistWrite, 0), nil
}

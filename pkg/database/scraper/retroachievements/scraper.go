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

package retroachievements

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// propsChunk is how many rows' properties are read at once.
const propsChunk = 256

// NewPlatformScraper returns the RetroAchievements scraper. It needs the
// user's own web API key and talks to a public server, so it only runs when
// asked and is never an automatic scraper.
func NewPlatformScraper(cache SetNameCache) platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace, gap: defaultGap,
		cache: cache,
	})
}

// SetNameCache is the MiSTer platforms' fast path from an indexed descriptor
// to its MAME set name. A nil cache is valid.
type SetNameCache = mame.SetNameCache

// Dir is the folder downloads are stored in: the retroachievements folder
// of the configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	hc        *http.Client
	login     *Login
	cache     SetNameCache
	hashing   *bool
	baseURL   string
	imagesURL string
	dir       string
	cacheDir  string
	gap       time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "RetroAchievements",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("retroachievements: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("retroachievements: media database is required")
			}
			if cfg == nil {
				return errors.New("retroachievements: config is required")
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperRetroAchievementsBaseURL()
			}
			images := d.imagesURL
			if images == "" {
				images = cfg.ScraperRetroAchievementsImagesURL()
			}
			key := ""
			if d.login != nil {
				key = d.login.Key
			} else if entry := config.LookupAuth(config.GetAuthCfg(), base); entry != nil &&
				entry.Bearer == "" && entry.LinkedVia == "" {
				key = entry.Password
			}
			gen := statusGeneration()
			if key == "" {
				return ErrNoLogin
			}
			if !keyTransportSafe(base) {
				return ErrInsecureServer
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root := d.dir
			if root == "" {
				root = Dir(cfg, pl)
			}
			cacheDir := d.cacheDir
			if cacheDir == "" {
				cacheDir = filepath.Join(helpers.DataDir(pl), "retroachievements")
			}
			hashing := pl == nil || !pl.Settings().ResourceConstrained
			if d.hashing != nil {
				hashing = *d.hashing
			}
			wanted := make(map[string]bool)
			if !opts.SkipImages {
				for _, kind := range cfg.ScraperMedia(ScraperID) {
					wanted[kind] = true
				}
			}
			r := &run{
				db:           db.MediaDB,
				fs:           fs,
				clock:        d.clock,
				client:       newClient(d.hc, d.clock, base, images, key, d.gap),
				unmapped:     &scraper.UnmappedValues{},
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				mediaWanted:  wanted,
				lists:        make(map[int][]listEntry),
				games:        make(map[int64]*gameDetails),
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
				hashing:      hashing,
				files:        filehash.NewLocator(fs, pl),
				cacheDir:     cacheDir,
				statusGen:    gen,
				setNames:     d.cache,
			}
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db       database.MediaDBI
	fs       afero.Fs
	clock    clockwork.Clock
	client   *client
	unmapped *scraper.UnmappedValues
	store    *mediastore.Store
	// setNames resolves a MiSTer descriptor's set name; nil reads the file.
	setNames SetNameCache
	// files finds the files rows name, in zips and served by source path
	// too.
	files *filehash.Locator
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	// lists holds each console's game list for the run.
	lists map[int][]listEntry
	// games caches game details by ID for the run; nil is a game the server
	// does not know.
	games    map[int64]*gameDetails
	cacheDir string
	// index is the current system's game list, by hash and by title.
	index        *listIndex
	mediaType    slugs.MediaType
	opts         scraper.ScrapeOptions
	maxImageSize int
	statusGen    uint64
	// hashing is off on resource-constrained platforms; arcade sets, which
	// are hashed by name, are hashed anyway.
	hashing bool
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("retroachievements: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("retroachievements: wait while paused: %w", err)
		}
	}
	return nil
}

// systems are the requested (or all indexed) systems RetroAchievements
// covers.
func (r *run) systems() ([]string, error) {
	if r.opts.Scope != nil {
		if _, ok := consoleFor(r.opts.Scope.SystemID); ok {
			return []string{r.opts.Scope.SystemID}, nil
		}
		return nil, nil
	}
	indexed, err := r.db.IndexedSystems()
	if err != nil {
		return nil, fmt.Errorf("list indexed systems: %w", err)
	}
	var ids []string
	for _, id := range indexed {
		if _, ok := consoleFor(id); !ok {
			continue
		}
		if len(r.opts.Systems) > 0 && !slices.Contains(r.opts.Systems, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// load returns a system's rows still to scrape, with their title slugs.
func (r *run) load(ctx context.Context, systemID string) ([]database.MediaWithFullPath, error) {
	if r.opts.Scope != nil {
		selection, err := scraper.LoadScopedSelection(ctx, r.db, r.opts, ScraperID)
		if err != nil {
			return nil, fmt.Errorf("load scoped selection: %w", err)
		}
		rows, titles := selection.Pending()
		slugByTitle := make(map[int64]string, len(titles))
		for _, title := range titles {
			slugByTitle[title.DBID] = title.Slug
		}
		for i := range rows {
			rows[i].TitleSlug = slugByTitle[rows[i].MediaTitleDBID]
		}
		return rows, nil
	}
	rows, err := r.db.GetMediaBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("load media for %s: %w", systemID, err)
	}
	var completed map[int64]struct{}
	if r.opts.RunID != "" && (r.opts.Force || r.opts.FillMissing) || !r.opts.Force && !r.opts.FillMissing {
		system, sysErr := r.db.FindSystemBySystemID(systemID)
		if sysErr != nil {
			return nil, fmt.Errorf("look up system %s: %w", systemID, sysErr)
		}
		var markErr error
		if r.opts.Force || r.opts.FillMissing {
			completed, markErr = r.db.GetScrapeRunMediaIDs(ctx, ScraperID, r.opts.RunID, system.DBID)
		} else {
			completed, markErr = r.db.GetScrapedMediaIDs(ctx, ScraperID, system.DBID)
		}
		if markErr != nil {
			return nil, fmt.Errorf("load scrape markers for %s: %w", systemID, markErr)
		}
	}
	pending := rows[:0]
	for _, row := range rows {
		if _, done := completed[row.DBID]; !done && !row.IsMissing {
			pending = append(pending, row)
		}
	}
	if len(pending) == 0 {
		return pending, nil
	}
	// GetMediaBySystemID leaves TitleSlug empty; the title match needs it.
	titles, err := r.db.GetTitlesBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("load titles for %s: %w", systemID, err)
	}
	slugByTitle := make(map[int64]string, len(titles))
	for i := range titles {
		slugByTitle[titles[i].DBID] = titles[i].Slug
	}
	for i := range pending {
		pending[i].TitleSlug = slugByTitle[pending[i].MediaTitleDBID]
	}
	return pending, nil
}

type counts struct {
	processed, matched, skipped int
}

func (r *run) loop(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	defer close(ch)
	defer r.files.Close()
	defer r.unmapped.LogSummary(ScraperID)
	bgpriority.Apply()
	stop := func(err error, all counts, steps, step int) {
		r.record(err)
		ch <- scraper.ScrapeUpdate{
			FatalErr: err, Processed: all.processed, Total: all.processed, Matched: all.matched,
			Skipped: all.skipped, TotalSteps: steps, CurrentStep: step, Done: true,
		}
	}
	systems, err := r.systems()
	if err != nil {
		stop(fmt.Errorf("retroachievements: %w", err), counts{}, 0, 0)
		return
	}
	var all counts
	for step, systemID := range systems {
		if err := r.wait(ctx); err != nil {
			stop(err, all, len(systems), step)
			return
		}
		got, err := r.scrapeSystem(ctx, systemID, step+1, len(systems), ch)
		all.processed += got.processed
		all.matched += got.matched
		all.skipped += got.skipped
		if err != nil {
			stop(err, all, len(systems), step+1)
			return
		}
	}
	r.record(nil)
	ch <- scraper.ScrapeUpdate{
		Processed: all.processed, Total: all.processed, Matched: all.matched, Skipped: all.skipped,
		TotalSteps: len(systems), CurrentStep: len(systems), Done: true,
	}
}

// record keeps what the run learned about the login for
// settings.auth.status: a refused key, or that the key worked. Other
// failures say nothing about the login.
func (r *run) record(err error) {
	switch {
	case errors.Is(err, ErrBadLogin):
		recordStatus(r.clock.Now(), r.statusGen, r.client.base, ErrBadLogin)
	case err == nil && r.client.used():
		recordStatus(r.clock.Now(), r.statusGen, r.client.base, nil)
	}
}

// result is what one row produced. write is nil when there is nothing to
// store.
type result struct {
	err     error
	write   *database.ScrapeWrite
	matched bool
}

// scrapeSystem returns its counts and an error that ends the run.
func (r *run) scrapeSystem(
	ctx context.Context, systemID string, step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	var c counts
	rows, err := r.load(ctx, systemID)
	if err != nil {
		return c, fmt.Errorf("retroachievements: %w", err)
	}
	total := len(rows)
	progress := func(err error) {
		ch <- scraper.ScrapeUpdate{
			Err: err, SystemID: systemID, Processed: c.processed, Total: total,
			Matched: c.matched, Skipped: c.skipped, TotalSteps: steps, CurrentStep: step,
		}
	}
	progress(nil)
	if total == 0 {
		return c, nil
	}
	r.mediaType = slugs.MediaTypeGame
	if system, sysErr := systemdefs.GetSystem(systemID); sysErr == nil {
		r.mediaType = system.GetMediaType()
	}
	con, _ := consoleFor(systemID)
	list, ok := r.lists[con.id]
	if !ok {
		list, err = r.gameList(ctx, con.id)
		if err != nil {
			return c, err
		}
		r.lists[con.id] = list
	}
	r.index = newListIndex(list, r.mediaType)

	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
rows:
	for start := 0; start < len(rows) && stopErr == nil; start += propsChunk {
		chunk := rows[start:min(start+propsChunk, len(rows))]
		ids := make([]int64, len(chunk))
		for i := range chunk {
			ids[i] = chunk[i].DBID
		}
		props, err := r.db.GetMediaPropertiesByMediaDBIDs(ctx, ids)
		if err != nil {
			stopErr = fmt.Errorf("retroachievements: load media properties: %w", err)
			break
		}
		for i := range chunk {
			if err := r.wait(ctx); err != nil {
				stopErr = err
				break rows
			}
			row := &chunk[i]
			res := r.scrapeRow(ctx, systemID, con, row, props[row.DBID])
			if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
				// Cancelled mid-row: not processed.
				stopErr = fmt.Errorf("retroachievements: %w", ctx.Err())
				break rows
			}
			c.processed++
			if fatal(res.err) || errors.Is(res.err, mediastore.ErrLowSpace) {
				// Store this row with what it got, then stop the run.
				stopErr = res.err
			}
			if res.write != nil {
				batch.Queue(database.ScrapeWriteTarget{
					MediaDBID: row.DBID, MediaTitleDBID: row.MediaTitleDBID, Write: res.write,
				})
			}
			if batch.Due() {
				if err := batch.Flush(ctx); err != nil {
					r.store.Forget()
					return c, fmt.Errorf("retroachievements: %w", err)
				}
			}
			if res.matched {
				c.matched++
			} else {
				c.skipped++
			}
			if res.err != nil && stopErr == nil {
				log.Debug().Err(res.err).Str("path", row.Path).Msg("retroachievements: row not finished")
				progress(&scraper.RowError{Path: row.Path, Err: res.err})
				continue
			}
			if stopErr != nil {
				break rows
			}
			progress(nil)
		}
	}
	// Work that finished is kept even when the run was cancelled.
	if err := batch.Flush(context.WithoutCancel(ctx)); err != nil {
		// Rows may not be saved, so no file is cleaned up.
		r.store.Forget()
		return c, fmt.Errorf("retroachievements: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// listIndex finds a console's games by hash and by title.
type listIndex struct {
	byHash map[string]*listEntry
	// plain holds titles without a tilde label, labelled those with one,
	// such as "~Hack~"; a plain title is preferred.
	plain, labelled map[string][]*listEntry
}

func newListIndex(list []listEntry, mediaType slugs.MediaType) *listIndex {
	idx := &listIndex{
		byHash:   make(map[string]*listEntry),
		plain:    make(map[string][]*listEntry),
		labelled: make(map[string][]*listEntry),
	}
	for i := range list {
		e := &list[i]
		for _, h := range e.Hashes {
			if _, dup := idx.byHash[h]; !dup {
				idx.byHash[h] = e
			}
		}
		// A subset is an extra achievement set listed as its own game, and a
		// "~Z~" page is a retired one; both are only matched by hash.
		if isSubset(string(e.Title)) {
			continue
		}
		title, labels := splitTitle(string(e.Title))
		if slices.Contains(labels, retiredLabel) {
			continue
		}
		slug := slugs.Slugify(mediaType, filetitle.Parse(title, false, mediaType))
		if slug == "" {
			continue
		}
		if len(labels) == 0 {
			idx.plain[slug] = append(idx.plain[slug], e)
		} else {
			idx.labelled[slug] = append(idx.labelled[slug], e)
		}
	}
	return idx
}

// byTitle returns the only game with exactly this title, nil when none or
// several have it.
func (idx *listIndex) byTitle(slug string) *listEntry {
	if slug == "" {
		return nil
	}
	if plain := idx.plain[slug]; len(plain) > 0 {
		if len(plain) == 1 {
			return plain[0]
		}
		return nil
	}
	if labelled := idx.labelled[slug]; len(labelled) == 1 {
		return labelled[0]
	}
	return nil
}

// match finds a row's game: by hash, else by exact title. A title match for
// a file whose hash is known but not listed is a dump the set does not
// support, so it carries no achievements.
func (r *run) match(row *database.MediaWithFullPath, h *rowHash) (*listEntry, bool) {
	if h.md5 != "" {
		if e := r.index.byHash[h.md5]; e != nil {
			return e, true
		}
	}
	slug := row.TitleSlug
	if slug == "" {
		base := path.Base(row.Path)
		slug = slugs.Slugify(r.mediaType, filetitle.Parse(strings.TrimSuffix(base, path.Ext(base)), false, r.mediaType))
	}
	e := r.index.byTitle(slug)
	if e == nil {
		return nil, false
	}
	return e, h.md5 == ""
}

// details returns a game's details, cached for the run. nil is a game the
// server does not know.
func (r *run) details(ctx context.Context, id int64) (*gameDetails, error) {
	if g, ok := r.games[id]; ok {
		return g, nil
	}
	g, err := r.client.game(ctx, id)
	if errors.Is(err, ErrNotFound) {
		g, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.games[id] = g
	return g, nil
}

// scrapeRow matches one row and builds its write. A miss is marked done so
// it is not looked at again; only a forced run retries it.
func (r *run) scrapeRow(
	ctx context.Context, systemID string, con console, row *database.MediaWithFullPath,
	props []database.MediaProperty,
) result {
	h := r.hashRow(ctx, row.Path, props, con)
	entry, supported := r.match(row, &h)
	if entry == nil {
		// A row that matched before withdraws what that match stored, art
		// included. A FillMissing write withdraws nothing.
		write := &database.ScrapeWrite{
			FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages,
			TagSource: ScraperID, DropMediaProps: matchProps,
		}
		r.dropOwnArt(write, props, allArtTypes())
		h.addTo(write)
		r.markDone(write)
		return result{write: write}
	}
	game, err := r.details(ctx, int64(entry.ID))
	if err != nil {
		out := result{err: err}
		write := &database.ScrapeWrite{FillMissing: r.opts.FillMissing}
		h.addTo(write)
		if len(write.MediaProps) > 0 {
			out.write = write
		}
		return out
	}
	listed := *entry
	if !supported {
		listed.NumAchievements, listed.Points = 0, 0
	}
	write := r.buildMetadata(&listed, game)
	if game != nil {
		// Only a write that read the game's details carries every tag the
		// source has, so only that one may withdraw tags it no longer lists.
		write.TagSource = ScraperID
	}
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	h.addTo(write)
	out := result{matched: true}
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 && game != nil {
		media := r.downloadMedia(ctx, systemID, int64(entry.ID), game)
		write.MediaProps = append(write.MediaProps, media.props...)
		out.err = media.err
		// Art of the kinds checked that the game no longer has, or of the
		// game the row matched before, goes.
		r.dropOwnArt(write, props, media.checked)
	}
	// A row that lost some media keeps what it got but is not marked done,
	// so the next run fetches the rest.
	if out.err == nil {
		r.markDone(write)
	}
	out.write = write
	return out
}

// dropOwnArt has write withdraw the row's earlier RetroAchievements art of
// the types given that it does not carry, and the files of that art cleaned
// up after the run saves it.
func (r *run) dropOwnArt(write *database.ScrapeWrite, stored []database.MediaProperty, types []string) {
	if write.FillMissing || write.SkipImages || len(types) == 0 {
		return
	}
	write.DropOwnArt = r.store.Folder()
	write.DropOwnArtTypes = types
	r.store.Dropping(stored)
}

func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

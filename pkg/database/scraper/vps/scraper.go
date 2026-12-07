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

package vps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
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

// dataDirName is the folder, under Core's data folder, the database file is
// kept in.
const dataDirName = "vps"

// NewPlatformScraper returns the VPS scraper. It talks to a public server,
// so it only runs when asked and is never an automatic scraper.
func NewPlatformScraper() platforms.Scraper {
	return newScraper(&deps{clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace, gap: defaultGap})
}

// Dir is the folder downloads are stored in: the vps folder of the
// configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

// SupportedSystems is the pinball system.
func SupportedSystems() []string {
	return []string{systemdefs.SystemPinball}
}

func supported(systemID string) bool {
	return systemID == systemdefs.SystemPinball
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	hc        *http.Client
	baseURL   string
	imagesURL string
	dir       string
	dataDir   string
	gap       time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "Virtual Pinball Spreadsheet",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("vps: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("vps: media database is required")
			}
			if cfg == nil {
				return errors.New("vps: config is required")
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperVPSBaseURL()
			}
			images := d.imagesURL
			if images == "" {
				images = cfg.ScraperVPSImagesURL()
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root := d.dir
			if root == "" {
				root = Dir(cfg, pl)
			}
			dataDir := d.dataDir
			if dataDir == "" {
				dataDir = filepath.Join(helpers.DataDir(pl), dataDirName)
			}
			wanted := make(map[string]bool)
			for _, kind := range cfg.ScraperMedia(ScraperID) {
				wanted[kind] = true
			}
			c := newClient(d.hc, d.clock, d.gap)
			r := &run{
				db:     db.MediaDB,
				clock:  d.clock,
				client: c,
				data: &dataStore{
					fs: fs, client: c, freeSpace: d.freeSpace, dir: dataDir, base: strings.TrimRight(base, "/"),
				},
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				imagesURL:    strings.TrimRight(images, "/"),
				mediaWanted:  wanted,
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
				unmapped:     &scraper.UnmappedValues{},
			}
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db       database.MediaDBI
	clock    clockwork.Clock
	client   *client
	data     *dataStore
	store    *mediastore.Store
	unmapped *scraper.UnmappedValues
	// index is the database, read when the first row needs it.
	index     *index
	imagesURL string
	// mediaWanted is the set of media kinds to download.
	mediaWanted  map[string]bool
	opts         scraper.ScrapeOptions
	maxImageSize int
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("vps: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("vps: wait while paused: %w", err)
		}
	}
	return nil
}

// systems are the requested (or all indexed) supported systems.
func (r *run) systems() ([]string, error) {
	if r.opts.Scope != nil {
		if supported(r.opts.Scope.SystemID) {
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
		if !supported(id) {
			continue
		}
		if len(r.opts.Systems) > 0 && !slices.Contains(r.opts.Systems, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// pendingRow is a row to scrape with its title's name.
type pendingRow struct {
	name string
	database.MediaWithFullPath
}

// load returns a system's rows still to scrape, with their title slugs and
// names.
func (r *run) load(ctx context.Context, systemID string) ([]pendingRow, error) {
	if r.opts.Scope != nil {
		selection, err := scraper.LoadScopedSelection(ctx, r.db, r.opts, ScraperID)
		if err != nil {
			return nil, fmt.Errorf("load scoped selection: %w", err)
		}
		rows, titles := selection.Pending()
		byTitle := make(map[int64]database.TitleWithSystem, len(titles))
		for _, title := range titles {
			byTitle[title.DBID] = title
		}
		out := make([]pendingRow, len(rows))
		for i := range rows {
			title := byTitle[rows[i].MediaTitleDBID]
			rows[i].TitleSlug = title.Slug
			out[i] = pendingRow{MediaWithFullPath: rows[i], name: title.Name}
		}
		return out, nil
	}
	rows, err := r.db.GetMediaBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("load media for %s: %w", systemID, err)
	}
	system, err := r.db.FindSystemBySystemID(systemID)
	if err != nil {
		return nil, fmt.Errorf("look up system %s: %w", systemID, err)
	}
	var completed map[int64]struct{}
	switch {
	case !r.opts.Force && !r.opts.FillMissing:
		completed, err = r.db.GetScrapedMediaIDs(ctx, ScraperID, system.DBID)
	case r.opts.RunID != "":
		completed, err = r.db.GetScrapeRunMediaIDs(ctx, ScraperID, r.opts.RunID, system.DBID)
	}
	if err != nil {
		return nil, fmt.Errorf("load scrape markers for %s: %w", systemID, err)
	}
	var pending []pendingRow
	for i := range rows {
		if _, done := completed[rows[i].DBID]; !done && !rows[i].IsMissing {
			pending = append(pending, pendingRow{MediaWithFullPath: rows[i]})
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
	byTitle := make(map[int64]*database.TitleWithSystem, len(titles))
	for i := range titles {
		byTitle[titles[i].DBID] = &titles[i]
	}
	for i := range pending {
		if title := byTitle[pending[i].MediaTitleDBID]; title != nil {
			pending[i].TitleSlug = title.Slug
			pending[i].name = title.Name
		}
	}
	return pending, nil
}

type counts struct {
	processed, matched, skipped int
}

func (r *run) loop(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	defer close(ch)
	defer r.unmapped.LogSummary(ScraperID)
	bgpriority.Apply()
	stop := func(err error, all counts, steps, step int) {
		ch <- scraper.ScrapeUpdate{
			FatalErr: err, Processed: all.processed, Total: all.processed, Matched: all.matched,
			Skipped: all.skipped, TotalSteps: steps, CurrentStep: step, Done: true,
		}
	}
	systems, err := r.systems()
	if err != nil {
		stop(fmt.Errorf("vps: %w", err), counts{}, 0, 0)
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
	ch <- scraper.ScrapeUpdate{
		Processed: all.processed, Total: all.processed, Matched: all.matched, Skipped: all.skipped,
		TotalSteps: len(systems), CurrentStep: len(systems), Done: true,
	}
}

// loadIndex reads the database once per run.
func (r *run) loadIndex(ctx context.Context) error {
	if r.index != nil {
		return nil
	}
	games, err := r.data.load(ctx, r.opts.Force)
	if err != nil {
		return err
	}
	r.index = newIndex(games)
	return nil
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
		return c, fmt.Errorf("vps: %w", err)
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
	if err := r.loadIndex(ctx); err != nil {
		return c, err
	}

	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
rows:
	for start := 0; start < len(rows) && stopErr == nil; start += propsChunk {
		chunk := rows[start:min(start+propsChunk, len(rows))]
		facts, err := r.chunkFacts(ctx, chunk)
		if err != nil {
			stopErr = fmt.Errorf("vps: %w", err)
			break
		}
		for i := range chunk {
			if err := r.wait(ctx); err != nil {
				stopErr = err
				break rows
			}
			row := &chunk[i]
			f := facts[row.DBID]
			res := r.scrapeRow(ctx, systemID, row, &f)
			if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
				// Cancelled mid-row: not processed.
				stopErr = fmt.Errorf("vps: %w", ctx.Err())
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
					return c, fmt.Errorf("vps: %w", err)
				}
			}
			if res.matched {
				c.matched++
			} else {
				c.skipped++
			}
			if res.err != nil && stopErr == nil {
				log.Debug().Err(res.err).Str("path", row.Path).Msg("vps: row not finished")
				progress(&scraper.SourceError{Path: row.Path, Err: res.err})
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
		return c, fmt.Errorf("vps: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// chunkFacts reads what a chunk of rows' properties and tags say about
// their games.
func (r *run) chunkFacts(ctx context.Context, chunk []pendingRow) (map[int64]rowFacts, error) {
	mediaIDs := make([]int64, len(chunk))
	titleIDs := make([]int64, len(chunk))
	refs := make([]database.MediaRef, len(chunk))
	for i := range chunk {
		mediaIDs[i] = chunk[i].DBID
		titleIDs[i] = chunk[i].MediaTitleDBID
		refs[i] = database.MediaRef{MediaDBID: chunk[i].DBID, MediaTitleDBID: chunk[i].MediaTitleDBID}
	}
	mediaProps, err := r.db.GetMediaPropertiesByMediaDBIDs(ctx, mediaIDs)
	if err != nil {
		return nil, fmt.Errorf("load media properties: %w", err)
	}
	titleProps, err := r.db.GetMediaTitlePropertiesByMediaTitleDBIDs(ctx, titleIDs)
	if err != nil {
		return nil, fmt.Errorf("load title properties: %w", err)
	}
	rowTags, err := r.db.GetMediaTagsByMediaRefs(ctx, refs)
	if err != nil {
		return nil, fmt.Errorf("load tags: %w", err)
	}
	out := make(map[int64]rowFacts, len(chunk))
	for i := range chunk {
		row := &chunk[i]
		out[row.DBID] = readFacts(mediaProps[row.DBID], titleProps[row.MediaTitleDBID], rowTags[row.DBID])
	}
	return out, nil
}

// scrapeRow matches one row and builds its write. A miss is marked done so
// it is not looked at again; only a forced run retries it.
func (r *run) scrapeRow(ctx context.Context, systemID string, row *pendingRow, facts *rowFacts) result {
	g := r.index.match(row, facts)
	if g == nil {
		// A row that matched before withdraws what that match stored.
		write := &database.ScrapeWrite{
			FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages, TagSource: ScraperID,
			DropMediaProps: idProps,
		}
		r.dropOwnArt(write, facts.stored, allArtTypes())
		r.markDone(write)
		return result{write: write}
	}
	write := r.buildMetadata(g)
	out := result{matched: true, write: write}
	if r.opts.SkipImages {
		r.markDone(write)
		return out
	}
	media := r.downloadMedia(ctx, systemID, g, r.choose(g, row.Path))
	write.MediaProps = append(write.MediaProps, media.props...)
	out.err = media.err
	// Art of the kinds checked that the game no longer has goes. A row that
	// lost some media keeps what it got but is not marked done, so the next
	// run fetches the rest.
	r.dropOwnArt(write, facts.stored, media.checked)
	if out.err == nil {
		r.markDone(write)
	}
	return out
}

// dropOwnArt has write withdraw the row's earlier VPS art of the types given
// that it does not carry, and the files of that art cleaned up after the run
// saves it.
func (r *run) dropOwnArt(write *database.ScrapeWrite, stored []database.MediaProperty, types []string) {
	if write.FillMissing || write.SkipImages || len(types) == 0 {
		return
	}
	write.DropOwnArt = r.store.Folder()
	write.DropOwnArtTypes = types
	r.store.Dropping(stored)
}

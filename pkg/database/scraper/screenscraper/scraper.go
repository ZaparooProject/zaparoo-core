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

package screenscraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// batchSize is how many rows are written in one transaction.
	batchSize = 32
	// propsChunk is how many rows' properties are read at once.
	propsChunk = 256
)

// batchInterval bounds how long a row waits for its batch, so a slow run
// still commits its progress regularly. A variable so tests can shorten it.
var batchInterval = time.Second

// NewPlatformScraper returns the ScreenScraper scraper. It talks to a public
// server, so it only runs when asked and is never an automatic scraper.
func NewPlatformScraper() platforms.Scraper {
	return newScraper(&deps{clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace})
}

// Dir is the folder downloads are stored in: the screenscraper folder of the
// configured image folder.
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
	// baseURL overrides the configured server when set.
	baseURL string
	// dir overrides Dir when set.
	dir string
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "ScreenScraper",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("screenscraper: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("screenscraper: media database is required")
			}
			if cfg == nil {
				return errors.New("screenscraper: config is required")
			}
			if !HasDevCredentials() {
				return ErrNoDevCredentials
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperScreenScraperBaseURL()
			}
			var login Login
			if entry := config.LookupAuth(config.GetAuthCfg(), base); entry != nil {
				login = Login{Username: entry.Username, Password: entry.Password}
			}
			root := d.dir
			if root == "" {
				root = Dir(cfg, pl)
			}
			wanted := make(map[string]bool)
			for _, kind := range cfg.ScraperMedia(ScraperID) {
				wanted[kind] = true
			}
			r := &run{
				db:             db.MediaDB,
				fs:             fs,
				client:         newClient(d.hc, base, login),
				clock:          d.clock,
				gate:           &quotaGate{clock: d.clock, gen: statusGeneration()},
				unmapped:       &scraper.UnmappedValues{},
				freeSpace:      d.freeSpace,
				mediaWanted:    wanted,
				root:           root,
				defaultRegions: cfg.DefaultRegions(),
				defaultLangs:   cfg.DefaultLangs(),
				opts:           opts,
				maxImageSize:   cfg.ScraperMaxImageSize(),
				hashing:        pl == nil || !pl.Settings().ResourceConstrained,
			}
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db        database.MediaDBI
	fs        afero.Fs
	clock     clockwork.Clock
	client    *client
	pace      *pacer
	gate      *quotaGate
	unmapped  *scraper.UnmappedValues
	freeSpace func(string) (uint64, error)
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	// touched holds the slash folders, under root, this run downloaded
	// into, for cleanDirs.
	touched        map[string]struct{}
	root           string
	mediaType      slugs.MediaType
	defaultRegions []string
	defaultLangs   []string
	opts           scraper.ScrapeOptions
	workers        int
	maxImageSize   int
	touchedMu      syncutil.Mutex
	// hashing is off on resource-constrained platforms.
	hashing bool
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("screenscraper: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("screenscraper: wait while paused: %w", err)
		}
	}
	return nil
}

// start reads the account's limits. A run without a login gets one thread
// at the default pace.
func (r *run) start(ctx context.Context) error {
	r.workers = 1
	perMinute := 0
	if r.client.login.Username != "" {
		quota, err := r.client.userInfo(ctx)
		if err != nil {
			return err
		}
		r.gate.set(&quota)
		if err := r.gate.check(); err != nil {
			return err
		}
		r.workers = min(max(quota.MaxThreads, 1), maxWorkers)
		perMinute = quota.MaxRequestsPerMin
	}
	r.pace = newPacer(r.clock, perMinute)
	return nil
}

// systems are the requested (or all indexed) systems ScreenScraper covers.
func (r *run) systems() ([]string, error) {
	if r.opts.Scope != nil {
		if _, ok := systemIDs[r.opts.Scope.SystemID]; ok {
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
		if _, ok := systemIDs[id]; !ok {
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
		system, err := r.db.FindSystemBySystemID(systemID)
		if err != nil {
			return nil, fmt.Errorf("look up system %s: %w", systemID, err)
		}
		if r.opts.Force || r.opts.FillMissing {
			completed, err = r.db.GetScrapeRunMediaIDs(ctx, ScraperID, r.opts.RunID, system.DBID)
		} else {
			completed, err = r.db.GetScrapedMediaIDs(ctx, ScraperID, system.DBID)
		}
		if err != nil {
			return nil, fmt.Errorf("load scrape markers for %s: %w", systemID, err)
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
	// GetMediaBySystemID leaves TitleSlug empty; the title search needs it.
	titles, titlesErr := r.db.GetTitlesBySystemID(systemID)
	if titlesErr != nil {
		return nil, fmt.Errorf("load titles for %s: %w", systemID, titlesErr)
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

func (r *run) loop(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	defer close(ch)
	defer r.unmapped.LogSummary(ScraperID)
	bgpriority.Apply()
	stop := func(err error, all counts, steps, step int) {
		if fatal(err) || errors.Is(err, errLowSpace) {
			recordError(r.clock.Now(), r.gate.gen, err)
		}
		ch <- scraper.ScrapeUpdate{
			FatalErr: err, Processed: all.processed, Total: all.processed, Matched: all.matched,
			Skipped: all.skipped, TotalSteps: steps, CurrentStep: step, Done: true,
		}
	}
	if err := r.start(ctx); err != nil {
		stop(err, counts{}, 0, 0)
		return
	}
	systems, err := r.systems()
	if err != nil {
		stop(fmt.Errorf("screenscraper: %w", err), counts{}, 0, 0)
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

type counts struct {
	processed, matched, skipped int
}

// job is one row and its stored properties.
type job struct {
	props []database.MediaProperty
	row   database.MediaWithFullPath
}

// result is what one row produced. write is nil when there is nothing to
// store.
type result struct {
	err     error
	write   *database.ScrapeWrite
	row     database.MediaWithFullPath
	matched bool
}

// scrapeRow matches one row and builds its write. A miss is marked done so
// the server is not asked again; only a forced run retries it.
func (r *run) scrapeRow(ctx context.Context, ssSystem int, j *job) result {
	out := result{row: j.row}
	info := r.inspect(&j.row, j.props)
	m, err := r.match(ctx, ssSystem, &j.row, j.props, &info)
	if errors.Is(err, ErrNotFound) {
		// A metadata-only miss keeps no sentinel, so a later run that
		// downloads art still asks again.
		out.write = &database.ScrapeWrite{
			FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages, MediaProps: info.hashProps(),
		}
		r.markDone(out.write)
		return out
	}
	if err != nil {
		out.err = err
		if hashes := info.hashProps(); len(hashes) > 0 {
			// Keep the hashing work; the row stays pending.
			out.write = &database.ScrapeWrite{FillMissing: r.opts.FillMissing, MediaProps: hashes}
		}
		return out
	}
	out.matched = true
	p := r.prefsFor(&j.row)
	write := r.buildMetadata(m, &p)
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	write.MediaProps = append(write.MediaProps, info.hashProps()...)
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 {
		media := r.downloadMedia(ctx, ssSystem, m.game, &p)
		write.MediaProps = append(write.MediaProps, media.props...)
		out.err = media.err
	}
	// A row that lost some media keeps what it got but is not marked done,
	// so the next run fetches the rest.
	if out.err == nil {
		r.markDone(write)
	}
	out.write = write
	return out
}

func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

// feed sends rows with their properties, read a chunk at a time.
func (r *run) feed(ctx context.Context, rows []database.MediaWithFullPath, jobs chan<- *job) error {
	for start := 0; start < len(rows); start += propsChunk {
		chunk := rows[start:min(start+propsChunk, len(rows))]
		ids := make([]int64, len(chunk))
		for i := range chunk {
			ids[i] = chunk[i].DBID
		}
		props, err := r.db.GetMediaPropertiesByMediaDBIDs(ctx, ids)
		if err != nil {
			return fmt.Errorf("screenscraper: load media properties: %w", err)
		}
		for i := range chunk {
			if err := r.wait(ctx); err != nil {
				return err
			}
			select {
			case jobs <- &job{row: chunk[i], props: props[chunk[i].DBID]}:
			case <-ctx.Done():
				return nil
			}
		}
	}
	return nil
}

// scrapeSystem returns its counts and an error that ends the run.
func (r *run) scrapeSystem(
	ctx context.Context, systemID string, step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	var c counts
	rows, err := r.load(ctx, systemID)
	if err != nil {
		return c, fmt.Errorf("screenscraper: %w", err)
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
	ssSystem := systemIDs[systemID]
	r.mediaType = slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		r.mediaType = system.GetMediaType()
	}

	jobs := make(chan *job)
	results := make(chan result)
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for range r.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The collector reads every result until results closes, so a
			// row that finished, with any file it wrote, is always delivered.
			for j := range jobs {
				if workCtx.Err() != nil {
					return
				}
				results <- r.scrapeRow(workCtx, ssSystem, j)
			}
		}()
	}
	var feedErr error
	go func() {
		defer close(jobs)
		feedErr = r.feed(workCtx, rows, jobs)
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	batch := &writeBatch{db: r.db, clock: r.clock}
	drain := func() {
		cancel()
		for range results { //nolint:revive // drain so the workers exit
		}
	}
	ticker := r.clock.NewTicker(batchInterval)
	defer ticker.Stop()
	var stopErr error
loop:
	for stopErr == nil {
		var res result
		select {
		case got, ok := <-results:
			if !ok {
				break loop
			}
			res = got
		case <-ticker.Chan():
			// A slow run still commits what it has.
			if batch.due() {
				if err := batch.flush(ctx); err != nil {
					drain()
					return c, fmt.Errorf("screenscraper: %w", err)
				}
			}
			continue
		}
		if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
			// Cancelled mid-row: not processed.
			continue
		}
		c.processed++
		if fatal(res.err) || errors.Is(res.err, errLowSpace) {
			// Store this row with what it got, then stop the run.
			stopErr = res.err
		}
		if res.write != nil {
			if err := batch.add(ctx, database.ScrapeWriteTarget{
				MediaDBID: res.row.DBID, MediaTitleDBID: res.row.MediaTitleDBID, Write: res.write,
			}); err != nil {
				drain()
				return c, fmt.Errorf("screenscraper: %w", err)
			}
		}
		if res.matched {
			c.matched++
		} else {
			c.skipped++
		}
		if res.err != nil && stopErr == nil {
			log.Debug().Err(res.err).Str("path", res.row.Path).Msg("screenscraper: row not finished")
			progress(&scraper.SourceError{Path: res.row.Path, Err: res.err})
			continue
		}
		progress(nil)
	}
	if stopErr != nil {
		// Stop starting rows, but keep what the workers already finished.
		cancel()
		for res := range results {
			if res.write == nil {
				continue
			}
			batch.pending = append(batch.pending, database.ScrapeWriteTarget{
				MediaDBID: res.row.DBID, MediaTitleDBID: res.row.MediaTitleDBID, Write: res.write,
			})
		}
	}
	// Work that finished is kept even when the run was cancelled.
	if err := batch.flush(ctx); err != nil {
		// Rows may not be saved, so no file is cleaned up.
		_ = r.takeDirs()
		return c, fmt.Errorf("screenscraper: %w", err)
	}
	r.cleanDirs(context.WithoutCancel(ctx))
	if stopErr != nil {
		return c, stopErr
	}
	if err := ctx.Err(); err != nil {
		return c, fmt.Errorf("screenscraper: %w", err)
	}
	return c, feedErr
}

// writeBatch collects rows and writes them together, so one transaction and
// one title disambiguation pass cover many rows. It flushes at batchSize rows
// or once its oldest row has waited batchInterval.
type writeBatch struct {
	started time.Time
	db      database.MediaDBI
	clock   clockwork.Clock
	pending []database.ScrapeWriteTarget
}

func (b *writeBatch) add(ctx context.Context, target database.ScrapeWriteTarget) error {
	if len(b.pending) == 0 {
		b.started = b.clock.Now()
	}
	b.pending = append(b.pending, target)
	if b.due() {
		return b.flush(ctx)
	}
	return nil
}

func (b *writeBatch) due() bool {
	return len(b.pending) >= batchSize ||
		(len(b.pending) > 0 && b.clock.Since(b.started) >= batchInterval)
}

// flush writes the pending rows. They are finished work, so the write does
// not inherit a cancellation: a cancelled run still keeps them.
func (b *writeBatch) flush(parent context.Context) error {
	if len(b.pending) == 0 {
		return nil
	}
	ctx := context.WithoutCancel(parent)
	targets := b.pending
	b.pending = nil
	if batcher, ok := b.db.(database.ScrapeResultBatchApplier); ok {
		batchErr := batcher.ApplyScrapeResults(ctx, targets)
		if batchErr == nil {
			return nil
		}
		log.Warn().Err(batchErr).Int("targets", len(targets)).
			Msg("screenscraper: batch write failed, falling back to per-record writes")
	}
	for _, target := range targets {
		if err := b.db.ApplyScrapeResult(ctx, target.MediaDBID, target.MediaTitleDBID, target.Write); err != nil {
			return fmt.Errorf("write media %d: %w", target.MediaDBID, err)
		}
	}
	return nil
}

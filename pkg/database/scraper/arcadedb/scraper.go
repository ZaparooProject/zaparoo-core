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

package arcadedb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mra"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// SetNameCache is the MiSTer platforms' fast path from an indexed descriptor
// to its MAME set name. A nil cache is valid.
type SetNameCache = mame.SetNameCache

// setNamePattern is a MAME set name as the service accepts it.
//
//nolint:gochecknoglobals // Compiled once.
var setNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
})

// NewPlatformScraper returns the ArcadeDB scraper. cache may be nil. It talks
// to a public server, so it only runs when asked and is never an automatic
// scraper.
func NewPlatformScraper(cache SetNameCache) platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace,
		gap: defaultGap, cache: cache,
	})
}

// Dir is the folder downloads are stored in: the arcadedb folder of the
// configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

// SupportedSystems are the arcade systems, whose rows are named after MAME
// sets.
func SupportedSystems() []string {
	return mame.SupportedSystems()
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	hc        *http.Client
	cache     SetNameCache
	// baseURL overrides the configured server when set.
	baseURL string
	// dir overrides Dir when set.
	dir string
	gap time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "ArcadeDB",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("arcadedb: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("arcadedb: media database is required")
			}
			if cfg == nil {
				return errors.New("arcadedb: config is required")
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperArcadeDBBaseURL()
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
				for _, kind := range cfg.ScraperMedia(ScraperID) {
					wanted[kind] = true
				}
			}
			r := &run{
				db:           db.MediaDB,
				fs:           fs,
				clock:        d.clock,
				client:       newClient(d.hc, d.clock, base, d.gap),
				cache:        d.cache,
				unmapped:     &scraper.UnmappedValues{},
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				mediaWanted:  wanted,
				replies:      make(map[string]*game),
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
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
	cache    SetNameCache
	unmapped *scraper.UnmappedValues
	store    *mediastore.Store
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	// replies caches the service's answer by set name for the run; nil is a
	// set it does not know.
	replies      map[string]*game
	opts         scraper.ScrapeOptions
	maxImageSize int
	// unreachable counts rows in a row whose requests got no reply.
	unreachable int
}

// maxUnreachableRows is how many rows in a row may get no reply before the
// run stops: a server that is down would otherwise fail every row in turn.
const maxUnreachableRows = 3

// serverDown records one row's error and reports whether the server has
// stopped answering.
func (r *run) serverDown(err error) bool {
	if !errors.Is(err, ErrUnreachable) {
		r.unreachable = 0
		return false
	}
	r.unreachable++
	return r.unreachable >= maxUnreachableRows
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("arcadedb: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("arcadedb: wait while paused: %w", err)
		}
	}
	return nil
}

// systems are the requested (or all indexed) arcade systems.
func (r *run) systems() ([]string, error) {
	supported := SupportedSystems()
	if r.opts.Scope != nil {
		if slices.Contains(supported, r.opts.Scope.SystemID) {
			return []string{r.opts.Scope.SystemID}, nil
		}
		return nil, nil
	}
	indexed, err := r.db.IndexedSystems()
	if err != nil {
		return nil, fmt.Errorf("list indexed systems: %w", err)
	}
	var ids []string
	for _, id := range supported {
		if !slices.Contains(indexed, id) {
			continue
		}
		if len(r.opts.Systems) > 0 && !slices.Contains(r.opts.Systems, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// load returns a system's rows still to scrape.
func (r *run) load(ctx context.Context, systemID string) ([]database.MediaWithFullPath, error) {
	if r.opts.Scope != nil {
		selection, err := scraper.LoadScopedSelection(ctx, r.db, r.opts, ScraperID)
		if err != nil {
			return nil, fmt.Errorf("load scoped selection: %w", err)
		}
		rows, _ := selection.Pending()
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
		stop(fmt.Errorf("arcadedb: %w", err), counts{}, 0, 0)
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
		return c, fmt.Errorf("arcadedb: %w", err)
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
	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
	for i := range rows {
		if err := r.wait(ctx); err != nil {
			stopErr = err
			break
		}
		row := &rows[i]
		res := r.scrapeRow(ctx, systemID, row)
		if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
			// Cancelled mid-row: not processed.
			stopErr = fmt.Errorf("arcadedb: %w", ctx.Err())
			break
		}
		c.processed++
		// A row that got no reply is still one of the failed rows, even when
		// it is the one that shows the server is down.
		reportRow := res.err != nil
		switch {
		case fatal(res.err) || errors.Is(res.err, mediastore.ErrLowSpace):
			// Store this row with what it got, then stop the run.
			stopErr = res.err
			reportRow = false
		case r.serverDown(res.err):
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
				return c, fmt.Errorf("arcadedb: %w", err)
			}
		}
		if res.matched {
			c.matched++
		} else {
			c.skipped++
		}
		if reportRow {
			log.Debug().Err(res.err).Str("path", row.Path).Msg("arcadedb: row not finished")
			progress(&scraper.RowError{Path: row.Path, Err: res.err})
		}
		if stopErr != nil {
			break
		}
		if !reportRow {
			progress(nil)
		}
	}
	// Work that finished is kept even when the run was cancelled.
	if err := batch.Flush(context.WithoutCancel(ctx)); err != nil {
		// Rows may not be saved, so no file is cleaned up.
		r.store.Forget()
		return c, fmt.Errorf("arcadedb: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// scrapeRow looks one row's set up and builds its write. A row with no set
// name, or one the service does not know, is marked done so the server is
// not asked again; only a forced run retries it.
func (r *run) scrapeRow(ctx context.Context, systemID string, row *database.MediaWithFullPath) result {
	var out result
	setName, archive := r.setName(row.Path)
	var g *game
	if setName != "" {
		var err error
		g, err = r.lookup(ctx, setName)
		if err != nil {
			return result{err: err}
		}
	}
	if g == nil {
		// A metadata-only miss keeps no sentinel, so a later run that
		// downloads art still asks again.
		out.write = &database.ScrapeWrite{FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages}
		r.markDone(out.write)
		return out
	}
	out.matched = true
	write := buildMetadata(g, setName, archive, r.unmapped)
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 {
		media := r.downloadMedia(ctx, systemID, setName, g)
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

// lookup asks the service about a set once per run. A set it does not know
// is nil with no error.
func (r *run) lookup(ctx context.Context, setName string) (*game, error) {
	if g, ok := r.replies[setName]; ok {
		return g, nil
	}
	g, err := r.client.query(ctx, setName)
	if errors.Is(err, ErrNotFound) {
		r.replies[setName] = nil
		return nil, nil //nolint:nilnil // an unknown set is not an error
	}
	if err != nil {
		return nil, err
	}
	r.replies[setName] = g
	return g, nil
}

func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

// setName resolves a row's MAME set name: a MiSTer descriptor states it
// inside the file, which the platform's cache usually already holds, and an
// archive is named after it. archive is true for an archive. A row that names
// no valid set returns "".
func (r *run) setName(path string) (name string, archive bool) {
	ext := filepath.Ext(path)
	switch {
	case arcadenames.SetArchive(ext):
		name, archive = strings.ToLower(mra.SetStem(path)), true
	case strings.EqualFold(ext, mra.Ext):
		if r.cache != nil {
			if cached, ok := r.cache(path); ok {
				name = strings.ToLower(strings.TrimSpace(cached))
			}
		}
		if name == "" {
			name = mra.ReadSetName(r.fs, path)
		}
	default:
		return "", false
	}
	if !setNamePattern().MatchString(name) {
		return "", false
	}
	return name, archive
}

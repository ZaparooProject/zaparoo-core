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

// Package launchbox scrapes metadata and images from the LaunchBox Games
// Database. The whole database is one archive, downloaded once and kept
// between runs; images come one at a time from a separate server.
package launchbox

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mra"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// ScraperID identifies the scraper.
const ScraperID = "launchbox"

// SetNameCache is the MiSTer platforms' fast path from an indexed descriptor
// to its MAME set name. A nil cache is valid.
type SetNameCache = mame.SetNameCache

// setNamePattern is a MAME set name.
//
//nolint:gochecknoglobals // Compiled once.
var setNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
})

// NewPlatformScraper returns the LaunchBox scraper. cache may be nil. It
// downloads from a public server, so it only runs when asked and is never an
// automatic scraper.
func NewPlatformScraper(cache SetNameCache) platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace,
		gap: imageGap, cache: cache,
	})
}

// Dir is the folder images are stored in: the launchbox folder of the
// configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

// ArchiveDir is the folder the downloaded database archive is kept in.
func ArchiveDir(pl platforms.Platform) string {
	return filepath.Join(helpers.DataDir(pl), "launchbox")
}

// SupportedSystems are the systems a LaunchBox platform covers.
func SupportedSystems() []string {
	ids := make([]string, 0, len(systemPlatforms())+len(extraPlatforms()))
	for id := range systemPlatforms() {
		ids = append(ids, id)
	}
	for id := range extraPlatforms() {
		ids = append(ids, id)
	}
	for _, id := range mame.SupportedSystems() {
		if arcadenames.IsArcadeSystem(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	hc        *http.Client
	cache     SetNameCache
	// baseURL and imagesURL override the configured servers when set.
	baseURL   string
	imagesURL string
	// dir and archiveDir override Dir and ArchiveDir when set.
	dir        string
	archiveDir string
	gap        time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "LaunchBox",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("launchbox: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("launchbox: media database is required")
			}
			if cfg == nil {
				return errors.New("launchbox: config is required")
			}
			base, imagesBase := d.baseURL, d.imagesURL
			if base == "" {
				base = cfg.ScraperLaunchBoxBaseURL()
			}
			if imagesBase == "" {
				imagesBase = cfg.ScraperLaunchBoxImagesURL()
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root, archiveDir := d.dir, d.archiveDir
			if root == "" {
				root = Dir(cfg, pl)
			}
			if archiveDir == "" {
				archiveDir = ArchiveDir(pl)
			}
			wanted := make(map[string]bool)
			if !opts.SkipImages {
				for _, kind := range cfg.ScraperMedia(ScraperID) {
					wanted[kind] = true
				}
			}
			var defaults []tags.TagValue
			for _, region := range cfg.DefaultRegions() {
				defaults = appendUnique(defaults, tags.TagValue(strings.ToLower(strings.TrimSpace(region))))
			}
			constrained := pl != nil && pl.Settings().ResourceConstrained
			r := &run{
				db:             db.MediaDB,
				fs:             fs,
				clock:          d.clock,
				meta:           newClient(d.hc, d.clock, base, 0),
				images:         newClient(d.hc, d.clock, imagesBase, d.gap),
				cache:          d.cache,
				unmapped:       &scraper.UnmappedValues{},
				store:          mediastore.New(fs, root, ImageDir, d.freeSpace),
				freeSpace:      d.freeSpace,
				archiveDir:     archiveDir,
				dropArchive:    constrained,
				mediaWanted:    wanted,
				defaultRegions: defaults,
				opts:           opts,
				maxImageSize:   cfg.ScraperMaxImageSize(),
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
	meta      *client
	images    *client
	cache     SetNameCache
	unmapped  *scraper.UnmappedValues
	store     *mediastore.Store
	freeSpace func(string) (uint64, error)
	cat       *catalog
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted    map[string]bool
	archiveDir     string
	defaultRegions []tags.TagValue
	opts           scraper.ScrapeOptions
	maxImageSize   int
	// dropArchive deletes the archive after the run, on a platform with
	// little storage to spare.
	dropArchive bool
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("launchbox: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("launchbox: wait while paused: %w", err)
		}
	}
	return nil
}

// systems are the requested (or all indexed) supported systems.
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
	// GetMediaBySystemID leaves TitleSlug empty; the match needs it.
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

// work is one system's pending rows.
type work struct {
	systemID  string
	mediaType slugs.MediaType
	rows      []database.MediaWithFullPath
	targets   []target
	sets      []string
	archives  []bool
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
		stop(fmt.Errorf("launchbox: %w", err), counts{}, 0, 0)
		return
	}
	jobs := make([]*work, 0, len(systems))
	total := 0
	for _, systemID := range systems {
		if err := r.wait(ctx); err != nil {
			stop(err, counts{}, len(systems), 0)
			return
		}
		rows, err := r.load(ctx, systemID)
		if err != nil {
			stop(fmt.Errorf("launchbox: %w", err), counts{}, len(systems), 0)
			return
		}
		jobs = append(jobs, r.prepare(systemID, rows))
		total += len(rows)
	}
	defer r.cleanArchive()
	if total > 0 {
		if err := r.readCatalog(ctx, jobs); err != nil {
			stop(err, counts{}, len(systems), 0)
			return
		}
	}
	var all counts
	for step, job := range jobs {
		if err := r.wait(ctx); err != nil {
			stop(err, all, len(systems), step)
			return
		}
		got, err := r.scrapeSystem(ctx, job, step+1, len(systems), ch)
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

// prepare works out what each row is matched by.
func (r *run) prepare(systemID string, rows []database.MediaWithFullPath) *work {
	mediaType := slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		mediaType = system.GetMediaType()
	}
	w := &work{
		systemID: systemID, rows: rows, mediaType: mediaType,
		targets:  make([]target, len(rows)),
		sets:     make([]string, len(rows)),
		archives: make([]bool, len(rows)),
	}
	lbPlatforms := platformsFor(systemID)
	arcade := arcadenames.IsArcadeSystem(systemID)
	for i := range rows {
		t := target{slug: rows[i].TitleSlug, platforms: lbPlatforms, mediaType: mediaType}
		if arcade {
			w.sets[i], w.archives[i] = r.setName(rows[i].Path)
			if w.sets[i] != "" {
				t.stems = append(t.stems, w.sets[i])
			}
		}
		if stem := fileStem(rows[i].Path); stem != "" {
			t.stems = appendUnique(t.stems, stem)
		}
		w.targets[i] = t
	}
	return w
}

// fileStem is a path's lowercased filename without its extension.
func fileStem(p string) string {
	base := rowFileName(p)
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(base, path.Ext(base))))
}

// rowFileName is a row's filename: the decoded last segment of a source
// path, whose segments are escaped ("%28Japan%29"), or the path's base.
func rowFileName(p string) string {
	prefix := platforms.SourceScheme + "://"
	if len(p) > len(prefix) && strings.EqualFold(p[:len(prefix)], prefix) {
		parsed, err := virtualpath.ParseVirtualPathSegments(p)
		if err != nil || len(parsed.Segments) == 0 {
			return ""
		}
		return parsed.Segments[len(parsed.Segments)-1]
	}
	return path.Base(filepath.ToSlash(p))
}

// readCatalog downloads the archive and reads what the rows need from it.
func (r *run) readCatalog(ctx context.Context, jobs []*work) error {
	w := &wants{
		keys:      make(map[string]struct{}),
		slugger:   newSlugger(),
		stems:     make(map[string]struct{}),
		sets:      make(map[string]struct{}),
		platforms: make(map[string]struct{}),
	}
	for _, job := range jobs {
		for i := range job.targets {
			t := &job.targets[i]
			for _, platform := range t.platforms {
				w.platforms[platform] = struct{}{}
				w.slugger.add(platform, t.mediaType)
				if t.slug != "" {
					w.keys[key(platform, t.slug)] = struct{}{}
				}
			}
			for _, stem := range t.stems {
				w.stems[stem] = struct{}{}
			}
			if set := job.sets[i]; set != "" {
				w.sets[set] = struct{}{}
			}
		}
	}
	archive, err := r.fetchArchive(ctx)
	if err != nil {
		return err
	}
	if err := r.readArchive(ctx, archive, w); err != nil {
		if ctx.Err() == nil {
			// An archive that cannot be read is downloaded again next run,
			// rather than kept for as long as the server's copy is unchanged.
			r.forgetETag()
		}
		return err
	}
	return nil
}

// readArchive reads what the rows want from the archive into r.cat.
func (r *run) readArchive(ctx context.Context, archive string, w *wants) error {
	f, err := r.fs.Open(archive)
	if err != nil {
		return fmt.Errorf("launchbox: open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("launchbox: open archive: %w", err)
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("launchbox: open archive: %w", err)
	}
	cat := newCatalog()
	started := r.clock.Now()
	if cat.files, err = readFiles(ctx, zr, w); err != nil {
		return err
	}
	err = readMetadata(ctx, zr, w, cat)
	if err != nil {
		return err
	}
	if cat.mame, err = readMame(ctx, zr, w.sets); err != nil {
		return err
	}
	log.Info().
		Int("games", len(cat.games)).
		Int("sets", len(cat.mame)).
		Dur("took", r.clock.Since(started)).
		Msg("launchbox: database read")
	r.cat = cat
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
	ctx context.Context, job *work, step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	var c counts
	total := len(job.rows)
	progress := func(err error) {
		ch <- scraper.ScrapeUpdate{
			Err: err, SystemID: job.systemID, Processed: c.processed, Total: total,
			Matched: c.matched, Skipped: c.skipped, TotalSteps: steps, CurrentStep: step,
		}
	}
	progress(nil)
	if total == 0 {
		return c, nil
	}
	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
	for i := range job.rows {
		if err := r.wait(ctx); err != nil {
			stopErr = err
			break
		}
		row := &job.rows[i]
		res := r.scrapeRow(ctx, job, i)
		if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
			// Cancelled mid-row: not processed.
			stopErr = fmt.Errorf("launchbox: %w", ctx.Err())
			break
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
				return c, fmt.Errorf("launchbox: %w", err)
			}
		}
		if res.matched {
			c.matched++
		} else {
			c.skipped++
		}
		if res.err != nil && stopErr == nil {
			log.Debug().Err(res.err).Str("path", row.Path).Msg("launchbox: row not finished")
			progress(&scraper.RowError{Path: row.Path, Err: res.err})
			continue
		}
		if stopErr != nil {
			break
		}
		progress(nil)
	}
	// Work that finished is kept even when the run was cancelled.
	if err := batch.Flush(context.WithoutCancel(ctx)); err != nil {
		// Rows may not be saved, so no file is cleaned up.
		r.store.Forget()
		return c, fmt.Errorf("launchbox: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// scrapeRow matches one row and builds its write. A row nothing matches is
// marked done so it is not looked at again; only a forced run retries it.
func (r *run) scrapeRow(ctx context.Context, job *work, i int) result {
	var out result
	row := &job.rows[i]
	g, ok := r.cat.match(&job.targets[i])
	if !ok {
		// A metadata-only miss keeps no sentinel, so a later run that
		// downloads art still looks again.
		out.write = &database.ScrapeWrite{FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages}
		r.markDone(out.write)
		return out
	}
	out.matched = true
	set := job.sets[i]
	write := buildMetadata(g, set, r.cat.mame[set], job.archives[i], r.unmapped)
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 {
		relDir := job.systemID + "/" + strconv.FormatInt(g.id, 10)
		media := r.downloadMedia(ctx, relDir, r.cat.images[g.id], rowRegions(rowFileName(row.Path)))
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

// setName resolves an arcade row's MAME set name: a MiSTer descriptor states
// it inside the file, which the platform's cache usually already holds, and
// an archive is named after it. archive is true for an archive. A row that
// names no valid set returns "".
func (r *run) setName(p string) (name string, archive bool) {
	ext := filepath.Ext(p)
	switch {
	case arcadenames.SetArchive(ext):
		// A source path is reduced to its decoded filename first: SetStem
		// refuses anything with a scheme.
		name, archive = strings.ToLower(mra.SetStem(rowFileName(p))), true
	case strings.EqualFold(ext, mra.Ext):
		if r.cache != nil {
			if cached, ok := r.cache(p); ok {
				name = strings.ToLower(strings.TrimSpace(cached))
			}
		}
		if name == "" {
			name = mra.ReadSetName(r.fs, p)
		}
	default:
		return "", false
	}
	if !setNamePattern().MatchString(name) {
		return "", false
	}
	return name, archive
}

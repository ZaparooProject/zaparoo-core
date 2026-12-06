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

// Package libraryserver runs scrapers that import metadata and artwork from a
// media server's library: Kodi, Jellyfin and the like. Items indexed from a
// server carry its library ID in their path, so every match is exact.
package libraryserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// Client is what a scraper needs from a server beyond reading its library.
type Client interface {
	// ServerURL names the server, without credentials.
	ServerURL() string
	// DownloadImage writes one art reference's file to w, reading at most
	// limit bytes. A server that can scale images sends them no larger than
	// maxSize on either side; 0 asks for the original. It returns the first
	// bytes and the size written.
	DownloadImage(
		ctx context.Context, ref string, maxSize int, limit int64, w io.Writer,
	) (head []byte, n int64, err error)
}

// Kind is one library section: the system its items are indexed in, the
// path scheme that carries their library ID, the launcher whose settings
// name the server and how to read the section.
type Kind[C Client] struct {
	Launcher func() platforms.Launcher
	Load     func(ctx context.Context, c C, server string) (*Source, error)
	System   string
	Scheme   string
}

// Definition describes one server's scraper.
type Definition[C Client] struct {
	// ImageNotFound is the client's error for art the server does not have.
	ImageNotFound error
	// ItemKey turns a path's library ID into a Source key; nil keeps it.
	ItemKey  func(string) string
	ID       string
	Name     string
	ImageDir string
	// Kinds are the library sections in scrape order.
	Kinds []Kind[C]
	// ImageMaxBytes bounds one downloaded image.
	ImageMaxBytes int64
	// FingerprintVersion is bumped when a change to matching or writes means
	// an unchanged system has to be scraped again.
	FingerprintVersion int
}

// Deps are what tests replace.
type Deps[C Client] struct {
	Clock     clockwork.Clock
	FreeSpace func(string) (uint64, error)
	// Client returns the client for a launcher's server. An error that is
	// not ErrScannerSourceUnreachable ends the run as a fault.
	Client func(cfg *config.Instance, l *platforms.Launcher) (C, error)
	// Dir overrides ImageRoot when set.
	Dir string
}

// SupportedSystems are the systems a definition's items are indexed in.
func (d *Definition[C]) SupportedSystems() []string {
	ids := make([]string, 0, len(d.Kinds))
	for _, k := range d.Kinds {
		ids = append(ids, k.System)
	}
	return ids
}

// LauncherIDs are the launchers whose indexed items a definition reads.
func (d *Definition[C]) LauncherIDs() []string {
	ids := make([]string, 0, len(d.Kinds))
	for _, k := range d.Kinds {
		ids = append(ids, k.Launcher().ID)
	}
	return ids
}

func (d *Definition[C]) kindFor(systemID string) (Kind[C], bool) {
	for _, k := range d.Kinds {
		if k.System == systemID {
			return k, true
		}
	}
	return Kind[C]{}, false
}

// ImageRoot is the folder a scraper's artwork is stored in: dir under the
// configured image folder.
func ImageRoot(cfg *config.Instance, pl platforms.Platform, dir string) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), dir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), dir)
}

// NewScraper returns def's scraper. It runs after an index that read the
// server's library, and can be run by hand.
func NewScraper[C Client](def *Definition[C], d *Deps[C]) platforms.Scraper {
	return platforms.Scraper{
		ID:                  def.ID,
		Name:                def.Name,
		SupportedSystemIDs:  def.SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		AutoScrapeLaunchers: def.LauncherIDs(),
		AutoScrapeOrder:     scraper.AutoOrderLibraryServer,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return fmt.Errorf("%s: fill-missing and force are mutually exclusive", def.ID)
			}
			if db == nil || db.MediaDB == nil {
				return fmt.Errorf("%s: media database is required", def.ID)
			}
			if cfg == nil {
				return fmt.Errorf("%s: config is required", def.ID)
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root := d.Dir
			if root == "" {
				root = ImageRoot(cfg, pl, def.ImageDir)
			}
			wanted := make(map[string]bool)
			if !opts.SkipImages {
				for _, k := range cfg.ScraperMedia(def.ID) {
					wanted[k] = true
				}
			}
			r := &run[C]{
				def:          def,
				db:           db.MediaDB,
				cfg:          cfg,
				clock:        d.Clock,
				newClient:    d.Client,
				store:        mediastore.New(fs, root, def.ImageDir, d.FreeSpace),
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

type run[C Client] struct {
	db database.MediaDBI
	// imageErr stops artwork downloads: for the rest of the run when the
	// image folder is short of space, until the next section is read when
	// the server stopped answering. Text metadata still lands.
	imageErr error
	clock    clockwork.Clock
	def      *Definition[C]
	// images maps a server's art reference to its stored file for the run;
	// "" is art the server does not have.
	images map[string]string
	store  *mediastore.Store
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	newClient   func(cfg *config.Instance, l *platforms.Launcher) (C, error)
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

// systems are the requested, or all indexed, systems the server fills.
func (r *run[C]) systems() ([]string, error) {
	indexed, err := r.db.IndexedSystems()
	if err != nil {
		return nil, fmt.Errorf("list indexed systems: %w", err)
	}
	wanted := r.opts.SystemIDs()
	var ids []string
	for _, id := range r.def.SupportedSystems() {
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

func (r *run[C]) loop(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	defer close(ch)
	defer r.unmapped.LogSummary(r.def.ID)
	bgpriority.Apply()

	if r.opts.Scope != nil {
		r.scrapeScope(ctx, ch)
		return
	}
	systems, err := r.systems()
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: fmt.Errorf("%s: %w", r.def.ID, err), Done: true}
		return
	}
	var total counts
	for i, systemID := range systems {
		if err := scraper.Wait(ctx, r.opts, r.def.ID); err != nil {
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
// only a log line: indexing queues the scraper after every index that read
// the server, and a server that has since gone away is not a fault in Core.
func (r *run[C]) finishWithError(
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
		log.Warn().Err(err).Str("system", systemID).Msgf("%s: server unavailable, scrape stopped", r.def.ID)
	default:
		update.FatalErr = fmt.Errorf("%s: %w", r.def.ID, err)
	}
	ch <- update
}

func sourceUnavailable(err error) bool {
	return errors.Is(err, platforms.ErrScannerSourceUnreachable) || errors.Is(err, context.DeadlineExceeded)
}

// connect reads one section of the library a system's launcher names.
func (r *run[C]) connect(ctx context.Context, k Kind[C]) (*Source, error) {
	l := k.Launcher()
	c, err := r.newClient(r.cfg, &l)
	if err != nil {
		return nil, err
	}
	server := c.ServerURL()
	r.server = strconv.FormatUint(scraper.NameDigest(server), 16)
	src, err := k.Load(ctx, c, server)
	if err != nil {
		return nil, fmt.Errorf("read the library for %s: %w", k.System, err)
	}
	src.client = c
	// A server that stopped answering for one section's artwork may answer
	// for the next; a full image folder stays full.
	if r.imageErr != nil && !errors.Is(r.imageErr, mediastore.ErrLowSpace) {
		r.imageErr = nil
	}
	return src, nil
}

func (r *run[C]) scrapeSystem(
	ctx context.Context, systemID string, step, steps int, ch chan<- scraper.ScrapeUpdate,
) (counts, error) {
	k, ok := r.def.kindFor(systemID)
	if !ok {
		return counts{}, nil
	}
	rows, err := r.db.GetMediaBySystemID(systemID)
	if err != nil {
		return counts{}, fmt.Errorf("load media for %s: %w", systemID, err)
	}
	rows = slices.DeleteFunc(rows, func(row database.MediaWithFullPath) bool {
		return row.IsMissing || !isScheme(row.Path, k.Scheme)
	})
	if len(rows) == 0 {
		// Nothing indexed from the server, so it is not asked.
		return counts{}, nil
	}
	src, err := r.connect(ctx, k)
	if err != nil {
		return counts{}, err
	}
	state := src.state + " " + r.imageState()
	if r.opts.FillMissing &&
		scraper.SystemUnchanged(ctx, r.db, r.def.ID, systemID, r.def.FingerprintVersion, state) {
		log.Debug().Str("system", systemID).Msgf("%s: library unchanged, system skipped", r.def.ID)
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
			ctx, r.db, r.def.ID, systemID, r.def.FingerprintVersion, state,
		); rememberErr != nil {
			log.Debug().Err(rememberErr).Msgf("%s: system fingerprint not stored", r.def.ID)
		}
	}
	return c, nil
}

// imageState describes the artwork a run asks for, so a fill-missing run
// after one that skipped images, or with other media kinds or another size,
// is not passed over as unchanged.
func (r *run[C]) imageState() string {
	if r.opts.SkipImages || len(r.mediaWanted) == 0 {
		return "images=none"
	}
	kinds := slices.Sorted(maps.Keys(r.mediaWanted))
	return fmt.Sprintf("images=%s size=%d", strings.Join(kinds, ","), r.maxImageSize)
}

// completed lists the media rows this run leaves alone.
func (r *run[C]) completed(ctx context.Context, systemDBID int64) (map[int64]struct{}, error) {
	var (
		done map[int64]struct{}
		err  error
	)
	switch {
	case r.opts.RunID != "" && (r.opts.Force || r.opts.FillMissing):
		done, err = r.db.GetScrapeRunMediaIDs(ctx, r.def.ID, r.opts.RunID, systemDBID)
	case !r.opts.Force && !r.opts.FillMissing:
		done, err = r.db.GetScrapedMediaIDs(ctx, r.def.ID, systemDBID)
	}
	if err != nil {
		return nil, fmt.Errorf("load scraped media: %w", err)
	}
	return done, nil
}

// apply builds and writes each row's metadata a batch at a time, so artwork
// downloads and progress interleave with the writes.
func (r *run[C]) apply(
	ctx context.Context, systemID string, k Kind[C], src *Source, rows []database.MediaWithFullPath,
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
		if err := scraper.Wait(ctx, r.opts, r.def.ID); err != nil {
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
func (r *run[C]) buildRow(
	ctx context.Context, k Kind[C], src *Source, row *database.MediaWithFullPath,
) (*database.ScrapeWrite, error) {
	id, err := virtualpath.ExtractSchemeID(row.Path, k.Scheme)
	if err != nil {
		return nil, nil //nolint:nilnil,nilerr // a row with no library ID has no item
	}
	if r.def.ItemKey != nil {
		id = r.def.ItemKey(id)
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

func (r *run[C]) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(r.def.ID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(r.def.ID, r.opts.RunID))
	}
}

func (r *run[C]) scrapeScope(ctx context.Context, ch chan<- scraper.ScrapeUpdate) {
	selection, err := scraper.LoadScopedSelection(ctx, r.db, r.opts, r.def.ID)
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: fmt.Errorf("%s: %w", r.def.ID, err), Done: true}
		return
	}
	media, _ := selection.Pending()
	k, ok := r.def.kindFor(r.opts.Scope.SystemID)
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

// Item builds one library item's write and lists its artwork.
type Item func(*scraper.UnmappedValues) (*database.ScrapeWrite, []Art)

// Source is one library section as the server reports it: a digest of its
// items, to tell whether it changed since the last run, and each item's
// write by library ID.
type Source struct {
	client Client
	items  map[string]Item
	state  string
}

// NewSource keys items by library ID and digests each item's reply. extra is
// added to the digest, for data items share, such as an episode's show.
func NewSource[T any](
	server string, items []T, id func(*T) string,
	build func(*T, *scraper.UnmappedValues) (*database.ScrapeWrite, []Art),
	extra uint64,
) *Source {
	src := &Source{items: make(map[string]Item, len(items))}
	sum := extra
	for i := range items {
		item := &items[i]
		key := id(item)
		sum += ItemDigest(key, item)
		src.items[key] = func(u *scraper.UnmappedValues) (*database.ScrapeWrite, []Art) {
			return build(item, u)
		}
	}
	src.state = fmt.Sprintf("server=%s items=%d digest=%x", server, len(items), sum)
	return src
}

// ItemDigest fingerprints one item's metadata, so an edit on the server shows
// up as a changed library.
func ItemDigest(key string, item any) uint64 {
	data, err := json.Marshal(item)
	if err != nil {
		return scraper.NameDigest(key)
	}
	return scraper.NameDigest(key + "\x00" + string(data))
}

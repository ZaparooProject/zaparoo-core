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

package hasheous

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// propsChunk is how many rows' properties are read at once.
	propsChunk = 256
	// maxRefs caps how many of a game's companies, age ratings and
	// franchises are looked up, since each may cost a request.
	maxRefs = 10
	// gameExpand are the game fields the proxy returns as objects.
	gameExpand = "age_ratings,involved_companies,screenshots,artworks,franchises,cover,collections,release_dates"
)

// ErrNothingToDo means this build cannot look anything up here: it has no
// client key for title searches and the platform does not hash files.
var ErrNothingToDo = errors.New(
	"hasheous: this platform does not hash files and this build has no client key for title searches",
)

// NewPlatformScraper returns the Hasheous scraper. It talks to a public
// server, so it only runs when asked and is never an automatic scraper.
func NewPlatformScraper() platforms.Scraper {
	return newScraper(&deps{
		clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace,
		gap: defaultGap, key: func() string { return clientKey },
	})
}

// Dir is the folder downloads are stored in: the hasheous folder of the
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
	key       func() string
	// baseURL overrides the configured server when set.
	baseURL string
	// dir overrides Dir when set.
	dir string
	gap time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "Hasheous",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		SupportsSkipImages:  true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("hasheous: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("hasheous: media database is required")
			}
			if cfg == nil {
				return errors.New("hasheous: config is required")
			}
			key := ""
			if d.key != nil {
				key = d.key()
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperHasheousBaseURL()
			}
			if key != "" && !keyTransportSafe(base) {
				log.Warn().Msg("hasheous: base_url is plain http to a public host; " +
					"IGDB data is off so the client key is not sent")
				key = ""
			}
			hashing := pl == nil || !pl.Settings().ResourceConstrained
			if !hashing && key == "" {
				return ErrNothingToDo
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			root := d.dir
			if root == "" {
				root = Dir(cfg, pl)
			}
			// A metadata-only run wants no media, so it resolves no image
			// references either.
			wanted := make(map[string]bool)
			if !opts.SkipImages {
				for _, kind := range cfg.ScraperMedia(ScraperID) {
					wanted[kind] = true
				}
			}
			r := &run{
				db:           db.MediaDB,
				fs:           fs,
				files:        filehash.NewLocator(fs, pl),
				clock:        d.clock,
				client:       newClient(d.hc, d.clock, base, key, d.gap),
				unmapped:     &scraper.UnmappedValues{},
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				mediaWanted:  wanted,
				names:        make(map[string]string),
				ageRatings:   make(map[int64]igdbAgeRatingCategory),
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
				hashing:      hashing,
			}
			r.igdbOff.Store(key == "")
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db database.MediaDBI
	fs afero.Fs
	// files finds the files rows name, in zips and served by source path
	// too.
	files    *filehash.Locator
	clock    clockwork.Clock
	client   *client
	unmapped *scraper.UnmappedValues
	store    *mediastore.Store
	// mediaWanted is the set of [scraper] media kinds to download.
	mediaWanted map[string]bool
	// names caches IGDB company and franchise names by "Type:ID" for the
	// run; ageRatings caches age rating categories by ID.
	names        map[string]string
	ageRatings   map[int64]igdbAgeRatingCategory
	mediaType    slugs.MediaType
	opts         scraper.ScrapeOptions
	maxImageSize int
	// igdbOff is set when the build has no key or the server refused it.
	igdbOff atomic.Bool
	// hashing is off on resource-constrained platforms.
	hashing bool
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("hasheous: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("hasheous: wait while paused: %w", err)
		}
	}
	return nil
}

// systems are the requested (or all indexed) systems Hasheous covers.
func (r *run) systems() ([]string, error) {
	if r.opts.Scope != nil {
		if _, ok := platformIDs()[r.opts.Scope.SystemID]; ok {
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
		if _, ok := platformIDs()[id]; !ok {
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
	// GetMediaBySystemID leaves TitleSlug empty; the title search needs it.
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
	defer r.unmapped.LogSummary(ScraperID)
	defer r.files.Close()
	bgpriority.Apply()
	stop := func(err error, all counts, steps, step int) {
		ch <- scraper.ScrapeUpdate{
			FatalErr: err, Processed: all.processed, Total: all.processed, Matched: all.matched,
			Skipped: all.skipped, TotalSteps: steps, CurrentStep: step, Done: true,
		}
	}
	systems, err := r.systems()
	if err != nil {
		stop(fmt.Errorf("hasheous: %w", err), counts{}, 0, 0)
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
		return c, fmt.Errorf("hasheous: %w", err)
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
	if system, err := systemdefs.GetSystem(systemID); err == nil {
		r.mediaType = system.GetMediaType()
	}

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
			stopErr = fmt.Errorf("hasheous: load media properties: %w", err)
			break
		}
		for i := range chunk {
			if err := r.wait(ctx); err != nil {
				stopErr = err
				break rows
			}
			row := &chunk[i]
			res := r.scrapeRow(ctx, systemID, row, props[row.DBID])
			if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
				// Cancelled mid-row: not processed.
				stopErr = fmt.Errorf("hasheous: %w", ctx.Err())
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
					return c, fmt.Errorf("hasheous: %w", err)
				}
			}
			if res.matched {
				c.matched++
			} else {
				c.skipped++
			}
			if res.err != nil && stopErr == nil {
				log.Debug().Err(res.err).Str("path", row.Path).Msg("hasheous: row not finished")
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
		return c, fmt.Errorf("hasheous: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// hashMissed reports whether a file that is normally hashed could not be
// this time, so the hash lookup's regions and languages are absent from the
// write without the file having lost them.
func (r *run) hashMissed(info *filehash.Info) bool {
	if !r.hashing || info.Dir || info.HasHashes() {
		return false
	}
	return !info.Found || (info.Size > 0 && info.Size <= filehash.MaxBytes)
}

// scrapeRow looks one row up and builds its write. A miss is marked done so
// the server is not asked again; only a forced run retries it.
func (r *run) scrapeRow(
	ctx context.Context, systemID string, row *database.MediaWithFullPath, props []database.MediaProperty,
) result {
	var out result
	info := filehash.Inspect(ctx, r.files, row.Path, props, r.hashing)
	var reply *lookupReply
	if !info.Dir && info.HasHashes() {
		got, err := r.client.lookupHash(ctx, hashQuery{MD5: info.MD5, SHA1: info.SHA1, CRC: info.CRC})
		switch {
		case err == nil:
			reply = got
		case !errors.Is(err, ErrNotFound):
			return r.unfinished(err, &info)
		}
	}
	game, err := r.igdbGame(ctx, systemID, row, props, reply)
	if err != nil {
		return r.unfinished(err, &info)
	}
	if reply == nil && game == nil {
		// A metadata-only miss keeps no sentinel, so a later run that
		// downloads art still asks again.
		out.write = &database.ScrapeWrite{
			FillMissing: r.opts.FillMissing, SkipImages: r.opts.SkipImages, MediaProps: info.Props(),
		}
		r.markDone(out.write)
		return out
	}
	out.matched = true
	if game != nil {
		game.platform, _ = platformID(systemID)
	}
	write := r.buildMetadata(reply, game)
	if game != nil && !r.igdbOff.Load() && !r.hashMissed(&info) {
		// Only a write that read IGDB data and, where the file is hashed,
		// the hash lookup carries every tag the source has, so only that
		// one may withdraw the tags it no longer reports.
		write.TagSource = ScraperID
	}
	write.FillMissing = r.opts.FillMissing
	write.SkipImages = r.opts.SkipImages
	write.MediaProps = append(write.MediaProps, info.Props()...)
	if !r.opts.SkipImages && len(r.mediaWanted) > 0 {
		relID := ""
		switch {
		case reply != nil && reply.ID > 0:
			relID = strconv.FormatInt(int64(reply.ID), 10)
		case game != nil:
			relID = "igdb-" + strconv.FormatInt(int64(game.game.ID), 10)
		}
		if relID != "" {
			media := r.downloadMedia(ctx, systemID, relID, reply, game)
			write.MediaProps = append(write.MediaProps, media.props...)
			out.err = media.err
		}
	}
	// A row that lost some media keeps what it got but is not marked done,
	// so the next run fetches the rest.
	if out.err == nil {
		r.markDone(write)
	}
	out.write = write
	return out
}

// unfinished is a row that failed: it keeps any hashes just computed and
// stays pending.
func (r *run) unfinished(err error, info *filehash.Info) result {
	out := result{err: err}
	if hashes := info.Props(); len(hashes) > 0 {
		out.write = &database.ScrapeWrite{FillMissing: r.opts.FillMissing, MediaProps: hashes}
	}
	return out
}

func (r *run) markDone(write *database.ScrapeWrite) {
	write.Sentinel = scraper.SentinelTagInfo(ScraperID)
	if r.opts.RunID != "" {
		write.MediaTags = append(write.MediaTags, scraper.RunTagInfo(ScraperID, r.opts.RunID))
	}
}

// igdbGame finds and reads the row's IGDB game: the one the hash match names,
// else one stored by an earlier run, else the only game on the system with
// exactly the row's title. It returns nil
// when IGDB is off or knows no game. A refused key turns IGDB off for the
// rest of the run and keeps the free data.
func (r *run) igdbGame(
	ctx context.Context, systemID string, row *database.MediaWithFullPath,
	props []database.MediaProperty, reply *lookupReply,
) (*igdbDetails, error) {
	if r.igdbOff.Load() {
		return nil, nil //nolint:nilnil // no game is not an error
	}
	id := replyIGDBID(reply)
	if id == 0 {
		id = positiveID(filehash.PropText(props, tags.TagPropertyIGDBID))
	}
	var err error
	if id == 0 {
		id, err = r.searchExact(ctx, systemID, row)
	}
	var game *igdbDetails
	if err == nil && id > 0 {
		game, err = r.details(ctx, id)
	}
	switch {
	case errors.Is(err, ErrBadClientKey):
		if r.igdbOff.CompareAndSwap(false, true) {
			log.Warn().Msg("hasheous: the server refused this build's client key; IGDB data is off for this run")
		}
		return nil, nil //nolint:nilnil // no game is not an error
	case errors.Is(err, ErrNotFound):
		return nil, nil //nolint:nilnil // no game is not an error
	case err != nil:
		return nil, err
	}
	return game, nil
}

// replyIGDBID is the IGDB game ID a hash match names, 0 when none.
func replyIGDBID(reply *lookupReply) int64 {
	if reply == nil {
		return 0
	}
	for i := range reply.Metadata {
		m := &reply.Metadata[i]
		if m.Source == "IGDB" && strings.EqualFold(m.ObjectType, "Game") && m.mapped() {
			if id := positiveID(string(m.ID)); id > 0 {
				return id
			}
		}
	}
	return 0
}

// positiveID reads a stored decimal ID, 0 when it is not one.
func positiveID(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 18 {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// searchExact searches IGDB by the row's title and returns a game only when
// exactly one on the system's platform has the row's title. Mods sharing a
// game's title are ignored, since ROM hacks often reuse it; a mod is
// returned only when no other game has the title. No match is 0.
func (r *run) searchExact(ctx context.Context, systemID string, row *database.MediaWithFullPath) (int64, error) {
	platform, ok := platformID(systemID)
	if !ok || row.TitleSlug == "" {
		return 0, nil
	}
	base := path.Base(row.Path)
	title := filetitle.Parse(strings.TrimSuffix(base, path.Ext(base)), false, r.mediaType)
	if title == "" {
		return 0, nil
	}
	games, err := r.client.searchGames(ctx, platform, title)
	if err != nil {
		return 0, err
	}
	var matches, mods []int64
	for i := range games {
		g := &games[i]
		if g.ID <= 0 {
			continue
		}
		if ids := g.Platforms.ids(); len(ids) > 0 && !slices.Contains(ids, int64(platform)) {
			continue
		}
		if slugs.Slugify(r.mediaType, filetitle.Parse(g.Name, false, r.mediaType)) != row.TitleSlug {
			continue
		}
		if g.GameType == gameTypeMod {
			mods = appendUnique(mods, int64(g.ID))
		} else {
			matches = appendUnique(matches, int64(g.ID))
		}
	}
	if len(matches) == 0 {
		matches = mods
	}
	if len(matches) != 1 {
		return 0, nil // no game, or two share the title
	}
	return matches[0], nil
}

func appendUnique(ids []int64, id int64) []int64 {
	if slices.Contains(ids, id) {
		return ids
	}
	return append(ids, id)
}

// details reads an IGDB game and resolves the references the mapping uses.
func (r *run) details(ctx context.Context, id int64) (*igdbDetails, error) {
	var g igdbGame
	if err := r.client.igdb(ctx, "Game", id, gameExpand, &g); err != nil {
		return nil, err
	}
	g.ID = flexInt(id)
	d := &igdbDetails{game: g}
	if err := r.companies(ctx, d); err != nil {
		return nil, err
	}
	if err := r.ratings(ctx, d); err != nil {
		return nil, err
	}
	if err := r.franchises(ctx, d); err != nil {
		return nil, err
	}
	addExpanded(d)
	var err error
	if r.mediaWanted[config.ScraperMediaBoxart] {
		if d.coverID, err = r.imageID(ctx, "Cover", &g.Cover); err != nil {
			return nil, err
		}
	}
	if r.mediaWanted[config.ScraperMediaScreenshot] && len(g.Screenshots) > 0 {
		if d.screenshotID, err = r.imageID(ctx, "Screenshot", &g.Screenshots[0]); err != nil {
			return nil, err
		}
	}
	if r.mediaWanted[config.ScraperMediaFanart] && len(g.Artworks) > 0 {
		if d.artworkID, err = r.imageID(ctx, "Artwork", &g.Artworks[0]); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// object reads a reference, from the reply when it was expanded and from
// the server otherwise. A missing object reports false.
func (r *run) object(ctx context.Context, typ string, ref *ref, out any) (bool, error) {
	if ref.decode(out) {
		return true, nil
	}
	if ref.id <= 0 {
		return false, nil
	}
	err := r.client.igdb(ctx, typ, ref.id, "", out)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// name reads a company or franchise name, once per run.
func (r *run) name(ctx context.Context, typ string, ref *ref) (string, error) {
	key := typ + ":" + strconv.FormatInt(ref.id, 10)
	if ref.id > 0 {
		if name, ok := r.names[key]; ok {
			return name, nil
		}
	}
	var n igdbNamed
	if _, err := r.object(ctx, typ, ref, &n); err != nil {
		return "", err
	}
	if ref.id > 0 {
		r.names[key] = n.Name
	}
	return n.Name, nil
}

func (r *run) companies(ctx context.Context, d *igdbDetails) error {
	for i := range d.game.InvolvedCompanies[:min(len(d.game.InvolvedCompanies), maxRefs)] {
		var ic igdbInvolvedCompany
		ok, err := r.object(ctx, "InvolvedCompany", &d.game.InvolvedCompanies[i], &ic)
		if err != nil {
			return err
		}
		dev := ic.Developer != nil && *ic.Developer
		pub := ic.Publisher != nil && *ic.Publisher
		if !ok || !dev && !pub || !ic.Company.set() {
			continue
		}
		name, err := r.name(ctx, "Company", &ic.Company)
		if err != nil {
			return err
		}
		if dev {
			d.developers = append(d.developers, name)
		}
		if pub {
			d.publishers = append(d.publishers, name)
		}
	}
	return nil
}

func (r *run) ratings(ctx context.Context, d *igdbDetails) error {
	for i := range d.game.AgeRatings[:min(len(d.game.AgeRatings), maxRefs)] {
		var a igdbAgeRating
		ok, err := r.object(ctx, "AgeRating", &d.game.AgeRatings[i], &a)
		if err != nil {
			return err
		}
		if !ok || !a.RatingCategory.set() {
			continue
		}
		cat, cached := r.ageRatings[a.RatingCategory.id]
		if !cached {
			if _, catErr := r.object(ctx, "AgeRatingCategory", &a.RatingCategory, &cat); catErr != nil {
				return catErr
			}
			if a.RatingCategory.id > 0 {
				r.ageRatings[a.RatingCategory.id] = cat
			}
		}
		org := a.Organization
		if !org.set() {
			org = cat.Organization
		}
		if cat.Rating == "" || !org.set() {
			continue
		}
		orgName, err := r.name(ctx, "AgeRatingOrganization", &org)
		if err != nil {
			return err
		}
		d.ageRatings = append(d.ageRatings, ageRating{org: orgName, rating: cat.Rating})
	}
	return nil
}

func (r *run) franchises(ctx context.Context, d *igdbDetails) error {
	refs := d.game.Franchises[:min(len(d.game.Franchises), maxRefs)]
	if d.game.Franchise.set() {
		refs = append([]ref{d.game.Franchise}, refs...)
	}
	seen := make(map[string]bool)
	for i := range refs {
		name, err := r.name(ctx, "Franchise", &refs[i])
		if err != nil {
			return err
		}
		if name != "" && !seen[name] {
			seen[name] = true
			d.franchises = append(d.franchises, name)
		}
	}
	return nil
}

// addExpanded reads a game's collections, which name its series as
// franchises do, and its release dates. Both come expanded in the game
// reply; one that did not is skipped rather than asked for.
func addExpanded(d *igdbDetails) {
	for i := range d.game.Collections[:min(len(d.game.Collections), maxRefs)] {
		var n igdbNamed
		if d.game.Collections[i].decode(&n) && n.Name != "" && !slices.Contains(d.franchises, n.Name) {
			d.franchises = append(d.franchises, n.Name)
		}
	}
	for i := range d.game.ReleaseDates {
		var rd igdbRelease
		if d.game.ReleaseDates[i].decode(&rd) {
			d.releases = append(d.releases, rd)
		}
	}
}

// imageID reads a cover, screenshot or artwork's image ID.
func (r *run) imageID(ctx context.Context, typ string, ref *ref) (string, error) {
	if !ref.set() {
		return "", nil
	}
	var img igdbImage
	if _, err := r.object(ctx, typ, ref, &img); err != nil {
		return "", err
	}
	return img.ImageID, nil
}

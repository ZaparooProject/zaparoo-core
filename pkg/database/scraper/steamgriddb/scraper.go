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

package steamgriddb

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
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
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

// propsChunk is how many rows' properties are read at once.
const propsChunk = 256

// maxIDLen bounds a stored ID read back for a lookup.
const maxIDLen = 20

var (
	steamIDProperty       = tags.PropertyTypeTag(tags.TagPropertySteamID)
	steamGridDBIDProperty = tags.PropertyTypeTag(tags.TagPropertySteamGridDBID)
)

// NewPlatformScraper returns the SteamGridDB scraper. It needs the user's
// own API key and talks to a public server, so it only runs when asked and
// is never an automatic scraper.
func NewPlatformScraper() platforms.Scraper {
	return newScraper(&deps{clock: clockwork.NewRealClock(), freeSpace: helpers.FreeDiskSpace, gap: defaultGap})
}

// Dir is the folder downloads are stored in: the steamgriddb folder of the
// configured image folder.
func Dir(cfg *config.Instance, pl platforms.Platform) string {
	dataDir := helpers.DataDir(pl)
	if cfg == nil {
		return filepath.Join(config.ResolveImageDir("", dataDir), ImageDir)
	}
	return filepath.Join(cfg.ImageDir(dataDir), ImageDir)
}

// SupportedSystems is every game system. SteamGridDB holds art for games on
// any platform, found by Steam app ID, SteamGridDB ID or exact title.
func SupportedSystems() []string {
	var ids []string
	all := systemdefs.AllSystems()
	for i := range all {
		s := all[i]
		if s.GetMediaType() == slugs.MediaTypeGame {
			ids = append(ids, s.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func supported(systemID string) bool {
	s, err := systemdefs.GetSystem(systemID)
	return err == nil && s.GetMediaType() == slugs.MediaTypeGame
}

// deps are what tests replace.
type deps struct {
	clock     clockwork.Clock
	freeSpace func(string) (uint64, error)
	hc        *http.Client
	key       *string
	baseURL   string
	imagesURL string
	dir       string
	gap       time.Duration
}

func newScraper(d *deps) platforms.Scraper {
	return platforms.Scraper{
		ID:                  ScraperID,
		Name:                "SteamGridDB",
		SupportedSystemIDs:  SupportedSystems(),
		SupportsFillMissing: true,
		Scrape: func(
			ctx context.Context, cfg *config.Instance, pl platforms.Platform, fs afero.Fs,
			db *database.Database, opts scraper.ScrapeOptions, _ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("steamgriddb: fill-missing and force are mutually exclusive")
			}
			if opts.SkipImages {
				return errors.New("steamgriddb: only downloads images, so it cannot skip them")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("steamgriddb: media database is required")
			}
			if cfg == nil {
				return errors.New("steamgriddb: config is required")
			}
			base := d.baseURL
			if base == "" {
				base = cfg.ScraperSteamGridDBBaseURL()
			}
			images := d.imagesURL
			if images == "" {
				images = cfg.ScraperSteamGridDBImagesURL()
			}
			// The generation is read first: a key saved after it makes the
			// run's status stale rather than recorded against the new key.
			gen := statusGeneration()
			key := ""
			if d.key != nil {
				key = *d.key
			} else {
				key = SavedKey(config.GetAuthCfg(), base)
			}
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
			wanted := make(map[string]bool)
			for _, kind := range cfg.ScraperMedia(ScraperID) {
				wanted[kind] = true
			}
			r := &run{
				db:           db.MediaDB,
				clock:        d.clock,
				client:       newClient(d.hc, d.clock, base, images, key, d.gap),
				store:        mediastore.New(fs, root, ImageDir, d.freeSpace),
				mediaWanted:  wanted,
				bySteam:      make(map[int64]*game),
				byID:         make(map[int64]*game),
				searches:     make(map[string][]game),
				arts:         make(map[int64]*art),
				opts:         opts,
				maxImageSize: cfg.ScraperMaxImageSize(),
				statusGen:    gen,
			}
			go r.loop(ctx, ch)
			return nil
		},
	}
}

type run struct {
	db     database.MediaDBI
	clock  clockwork.Clock
	client *client
	store  *mediastore.Store
	// mediaWanted is the set of media kinds to download.
	mediaWanted map[string]bool
	// bySteam and byID cache game lookups for the run; nil is a game the
	// server does not know.
	bySteam map[int64]*game
	byID    map[int64]*game
	// searches caches search results by the term sent.
	searches map[string][]game
	// arts caches the images chosen for each game.
	arts         map[int64]*art
	mediaType    slugs.MediaType
	opts         scraper.ScrapeOptions
	maxImageSize int
	statusGen    uint64
}

func (r *run) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("steamgriddb: %w", err)
	}
	if r.opts.Pauser != nil {
		if err := r.opts.Pauser.Wait(ctx); err != nil {
			return fmt.Errorf("steamgriddb: wait while paused: %w", err)
		}
	}
	return nil
}

// wantsAny reports whether any kind this scraper fetches is wanted.
func (r *run) wantsAny() bool {
	for i := range kinds {
		if r.mediaWanted[kinds[i].kind] {
			return true
		}
	}
	return false
}

// systems are the requested (or all indexed) game systems.
func (r *run) systems() ([]string, error) {
	if !r.wantsAny() {
		log.Info().Msg("steamgriddb: no poster, banner, fanart or wheel in the media list, nothing to fetch")
		return nil, nil
	}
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
		stop(fmt.Errorf("steamgriddb: %w", err), counts{}, 0, 0)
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

// record keeps what the run learned about the key for settings.auth.status:
// a refused key, or that the key worked. Other failures say nothing about
// the key.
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
		return c, fmt.Errorf("steamgriddb: %w", err)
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

	batch := scraper.NewWriteBatch(r.db, r.clock)
	var stopErr error
rows:
	for start := 0; start < len(rows) && stopErr == nil; start += propsChunk {
		chunk := rows[start:min(start+propsChunk, len(rows))]
		ids, err := r.chunkIDs(ctx, chunk)
		if err != nil {
			stopErr = fmt.Errorf("steamgriddb: %w", err)
			break
		}
		for i := range chunk {
			if err := r.wait(ctx); err != nil {
				stopErr = err
				break rows
			}
			row := &chunk[i]
			res := r.scrapeRow(ctx, systemID, row, ids[row.DBID])
			if ctx.Err() != nil && res.err != nil && errors.Is(res.err, ctx.Err()) {
				// Cancelled mid-row: not processed.
				stopErr = fmt.Errorf("steamgriddb: %w", ctx.Err())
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
					return c, fmt.Errorf("steamgriddb: %w", err)
				}
			}
			if res.matched {
				c.matched++
			} else {
				c.skipped++
			}
			if res.err != nil && stopErr == nil {
				log.Debug().Err(res.err).Str("path", row.Path).Msg("steamgriddb: row not finished")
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
		return c, fmt.Errorf("steamgriddb: %w", err)
	}
	r.store.CleanDirs(context.WithoutCancel(ctx), r.db)
	return c, stopErr
}

// knownIDs are what other sources stored for a row: the IDs it can be
// looked up by, and the tags its title search needs.
type knownIDs struct {
	// stored is the file's properties, so a write that drops its art can
	// have the dropped files cleaned up.
	stored      []database.MediaProperty
	steam       int64
	steamGridDB int64
	// year is the row's year tag, 0 when there is none or more than one.
	year int
	// bios marks a BIOS dump, which is never matched by title.
	bios bool
}

// chunkIDs reads the Steam app IDs and SteamGridDB IDs stored for a chunk of
// rows, on the file or on its title, and the rows' tags. A file's own ID
// wins over its title's.
func (r *run) chunkIDs(ctx context.Context, chunk []pendingRow) (map[int64]knownIDs, error) {
	mediaIDs := make([]int64, len(chunk))
	titleIDs := make([]int64, 0, len(chunk))
	refs := make([]database.MediaRef, len(chunk))
	for i := range chunk {
		mediaIDs[i] = chunk[i].DBID
		titleIDs = append(titleIDs, chunk[i].MediaTitleDBID)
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
	out := make(map[int64]knownIDs, len(chunk))
	for i := range chunk {
		row := &chunk[i]
		var ids knownIDs
		for _, props := range [][]database.MediaProperty{mediaProps[row.DBID], titleProps[row.MediaTitleDBID]} {
			if ids.steam == 0 {
				ids.steam = propertyID(props, steamIDProperty)
			}
			if ids.steamGridDB == 0 {
				ids.steamGridDB = propertyID(props, steamGridDBIDProperty)
			}
		}
		ids.year, ids.bios = readTags(rowTags[row.DBID])
		ids.stored = mediaProps[row.DBID]
		out[row.DBID] = ids
	}
	return out, nil
}

// propertyID is the first positive number stored under typeTag.
func propertyID(props []database.MediaProperty, typeTag string) int64 {
	for i := range props {
		if props[i].TypeTag != typeTag {
			continue
		}
		if id := parseID(props[i].Text); id > 0 {
			return id
		}
	}
	return 0
}

// parseID reads a positive decimal ID, or 0.
func parseID(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxIDLen {
		return 0
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// steamAppID is the app ID of a Steam launcher row, such as
// "steam://620/Portal 2", or 0.
func steamAppID(p string) int64 {
	if !strings.HasPrefix(strings.ToLower(p), "steam://") {
		return 0
	}
	id, err := virtualpath.ExtractSchemeID(p, "steam")
	if err != nil {
		return 0
	}
	return parseID(id)
}

// match finds a row's game: by Steam app ID, by a stored SteamGridDB ID,
// then by exact title. nil is no match.
func (r *run) match(ctx context.Context, row *pendingRow, ids knownIDs) (*game, error) {
	// The launcher's app ID goes first, then a stored one. A repeated or
	// unknown ID is answered from the run's cache.
	for _, steam := range []int64{steamAppID(row.Path), ids.steam} {
		if steam <= 0 {
			continue
		}
		g, err := lookup(ctx, r.bySteam, steam, r.client.gameBySteamID)
		if err != nil || g != nil {
			return g, err
		}
	}
	if ids.steamGridDB > 0 {
		g, err := lookup(ctx, r.byID, ids.steamGridDB, r.client.gameByID)
		if err != nil || g != nil {
			return g, err
		}
	}
	if ids.bios {
		return nil, nil //nolint:nilnil // a BIOS is not a game, whatever it is named
	}
	return r.matchTitle(ctx, row, ids.year)
}

// lookup returns a cached game lookup, asking the server once per run. A
// game the server does not know is nil.
func lookup(
	ctx context.Context, cache map[int64]*game, id int64,
	get func(context.Context, int64) (*game, error),
) (*game, error) {
	if g, ok := cache[id]; ok {
		return g, nil
	}
	g, err := get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		g, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	cache[id] = g
	return g, nil
}

// matchTitle finds the only game whose name is exactly the row's title.
// When several share it, the row's year must pick one. SteamGridDB holds one
// entry per title across every platform, so a lone match from another year
// than the row's is a different game with the same name.
func (r *run) matchTitle(ctx context.Context, row *pendingRow, year int) (*game, error) {
	slug := row.TitleSlug
	name := strings.TrimSpace(row.name)
	if slug == "" || name == "" {
		base := path.Base(row.Path)
		parsed := filetitle.Parse(strings.TrimSuffix(base, path.Ext(base)), false, r.mediaType)
		if slug == "" {
			slug = slugs.Slugify(r.mediaType, parsed)
		}
		if name == "" {
			name = parsed
		}
	}
	if slug == "" || name == "" {
		return nil, nil //nolint:nilnil // a row with no title has no match
	}
	found, ok := r.searches[name]
	if !ok {
		var err error
		found, err = r.client.search(ctx, name)
		if err != nil {
			return nil, err
		}
		r.searches[name] = found
	}
	var exact []*game
	for i := range found {
		if slugs.Slugify(r.mediaType, filetitle.Parse(found[i].Name, false, r.mediaType)) == slug {
			exact = append(exact, &found[i])
		}
	}
	switch len(exact) {
	case 0:
		return nil, nil //nolint:nilnil // no game has the title
	case 1:
		if got := exact[0].year(); year != 0 && got != 0 && got != year {
			return nil, nil //nolint:nilnil // the only game with the title is from another year
		}
		return exact[0], nil
	}
	if year == 0 {
		return nil, nil //nolint:nilnil // no year to pick one by
	}
	var pick *game
	for _, g := range exact {
		if g.year() != year {
			continue
		}
		if pick != nil {
			return nil, nil //nolint:nilnil // the year picks no single game
		}
		pick = g
	}
	return pick, nil
}

// readTags reads, from a row's file and title tags, its year (0 when there
// is none or more than one) and whether it is a BIOS dump.
func readTags(found []database.TagInfo) (year int, bios bool) {
	conflict := false
	for _, t := range found {
		switch {
		case t.Type == string(tags.TagTypeDump) && t.Tag == string(tags.TagDumpBIOS):
			bios = true
		case t.Type == string(tags.TagTypeYear) && !conflict:
			y, err := strconv.Atoi(t.Tag)
			if err != nil || y <= 0 {
				continue
			}
			if year != 0 && year != y {
				year, conflict = 0, true
				continue
			}
			year = y
		}
	}
	return year, bios
}

// scrapeRow matches one row and builds its write. A miss is marked done so
// it is not looked at again; only a forced run retries it.
func (r *run) scrapeRow(ctx context.Context, systemID string, row *pendingRow, ids knownIDs) result {
	g, err := r.match(ctx, row, ids)
	if err != nil {
		return result{err: err}
	}
	write := &database.ScrapeWrite{FillMissing: r.opts.FillMissing}
	if g == nil {
		// A row that matched before withdraws all the art that match stored.
		r.dropOwnArt(write, ids.stored, allArtTypes())
		r.markDone(write)
		return result{write: write}
	}
	a, err := r.art(ctx, int64(g.ID))
	if err != nil {
		return result{err: err, matched: true}
	}
	out := result{matched: true, write: write}
	media := r.downloadMedia(ctx, systemID, int64(g.ID), a)
	write.MediaProps = media.props
	out.err = media.err
	// Art of the kinds checked that the game no longer has goes. A row that
	// lost some media keeps what it got but is not marked done, so the next
	// run fetches the rest.
	r.dropOwnArt(write, ids.stored, media.checked)
	if out.err == nil {
		r.markDone(write)
	}
	return out
}

// dropOwnArt has write withdraw the row's earlier SteamGridDB art of the
// types given that it does not carry, and the files of that art cleaned up
// after the run saves it.
func (r *run) dropOwnArt(write *database.ScrapeWrite, stored []database.MediaProperty, types []string) {
	if write.FillMissing || len(types) == 0 {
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

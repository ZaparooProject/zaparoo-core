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

// Package mame fills in arcade metadata from MAME's own machine list, embedded
// in Core with the arcade set names: the players a set seats, its controls and
// button count, whether its screen is vertical, the set it is a clone of and
// MAME's driver status. Rows are matched by MAME set name only, so a file the
// set names do not describe is left alone.
package mame

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mra"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// ID is the scraper's registered ID.
	ID          = "mame"
	scraperID   = ID
	scraperName = "MAME"
)

// fingerprintVersion is bumped when a change to matching or to what is
// written means an unchanged system has to be scraped again.
const fingerprintVersion = 1

// SetNameCache is an optional fast path from an indexed MiSTer descriptor to
// its MAME set name, as the MiSTer platforms keep one. ok=false falls back to
// reading the descriptor. A nil cache is valid.
type SetNameCache func(path string) (setName string, ok bool)

// loadDetails reads the embedded catalog; tests replace it.
type loadDetails func() (map[string]arcadenames.Details, string, error)

// NewPlatformScraper returns the MAME scraper. cache may be nil.
func NewPlatformScraper(cache SetNameCache) platforms.Scraper {
	return newScraper(cache, arcadenames.LoadDetails)
}

func newScraper(cache SetNameCache, load loadDetails) platforms.Scraper {
	return platforms.Scraper{
		ID: scraperID, Name: scraperName, SupportedSystemIDs: SupportedSystems(),
		SupportsFillMissing: true,
		// The data is keyed by set name, whichever launcher found the file.
		AutoScrapeAllLaunchers: true,
		AutoScrapeOrder:        scraper.AutoOrderReference,
		Scrape: func(
			ctx context.Context,
			_ *config.Instance,
			_ platforms.Platform,
			fs afero.Fs,
			db *database.Database,
			opts scraper.ScrapeOptions,
			_ platforms.ScraperCustomOptions,
			ch chan<- scraper.ScrapeUpdate,
		) error {
			if opts.FillMissing && opts.Force {
				return errors.New("mame: fill-missing and force are mutually exclusive")
			}
			if db == nil || db.MediaDB == nil {
				return errors.New("mame: media database is required")
			}
			if fs == nil {
				fs = afero.NewOsFs()
			}
			indexed, err := db.MediaDB.IndexedSystems()
			if err != nil {
				return fmt.Errorf("mame: list indexed systems: %w", err)
			}
			impl := &scraperImpl{
				fs: fs, db: db.MediaDB, cache: cache, load: load, unmapped: &scraper.UnmappedValues{},
			}
			go impl.scrapeLoop(ctx, opts, targetSystems(indexed, opts.SystemIDs()), ch)
			return nil
		},
	}
}

// SupportedSystems lists every system whose files are named after MAME sets,
// sorted.
func SupportedSystems() []string {
	var ids []string
	for _, system := range systemdefs.AllSystems() {
		if arcadenames.IsArcadeSystem(system.ID) {
			ids = append(ids, system.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// targetSystems intersects the supported systems with the systems indexed and
// the systems the request asked for, in sorted order so progress steps are
// stable across runs.
func targetSystems(indexed, requested []string) []string {
	has := func(list []string, id string) bool {
		return slices.ContainsFunc(list, func(candidate string) bool {
			return strings.EqualFold(candidate, id)
		})
	}
	var targets []string
	for _, id := range SupportedSystems() {
		if !has(indexed, id) {
			continue
		}
		if len(requested) > 0 && !has(requested, id) {
			continue
		}
		targets = append(targets, id)
	}
	return targets
}

type scraperImpl struct {
	fs       afero.Fs
	db       database.MediaDBI
	cache    SetNameCache
	load     loadDetails
	unmapped *scraper.UnmappedValues
	// details is the catalog, read on first use and kept for the run.
	details map[string]arcadenames.Details
}

type matchStats struct {
	Processed int
	Matched   int
	Skipped   int
}

func (s *scraperImpl) scrapeLoop(
	ctx context.Context, opts scraper.ScrapeOptions, targets []string, ch chan<- scraper.ScrapeUpdate,
) {
	defer close(ch)
	defer s.unmapped.LogSummary(scraperID)
	defer debug.FreeOSMemory()
	bgpriority.Apply()

	if opts.Scope != nil {
		s.scrapeScope(ctx, opts, targets, ch)
		return
	}

	started := time.Now()
	var total matchStats
	for step, systemID := range targets {
		stats, err := s.scrapeSystem(ctx, opts, systemID, step, len(targets), ch)
		total.Processed += stats.Processed
		total.Matched += stats.Matched
		total.Skipped += stats.Skipped
		if err != nil {
			ch <- scraper.ScrapeUpdate{
				FatalErr: err, Done: true, SystemID: systemID,
				Processed: total.Processed, Total: total.Processed,
				Matched: total.Matched, Skipped: total.Skipped,
				TotalSteps: len(targets), CurrentStep: step + 1,
			}
			return
		}
	}
	log.Debug().
		Int("systems", len(targets)).
		Int("matched", total.Matched).
		Int("skipped", total.Skipped).
		Dur("total", time.Since(started)).
		Msg("mame: scrape complete")
	ch <- scraper.ScrapeUpdate{
		Done: true, Processed: total.Processed, Total: total.Processed,
		Matched: total.Matched, Skipped: total.Skipped,
		TotalSteps: len(targets), CurrentStep: len(targets),
	}
}

// sourceState identifies the data a system is matched against: the MAME
// release the embedded catalog was built from. It is constant for one build
// of Core.
func sourceState() string {
	return "mame " + arcadenames.Version()
}

// catalog returns the set details, reading them on first use.
func (s *scraperImpl) catalog() (map[string]arcadenames.Details, error) {
	if s.details != nil {
		return s.details, nil
	}
	details, _, err := s.load()
	if err != nil {
		return nil, fmt.Errorf("mame: %w", err)
	}
	s.details = details
	return details, nil
}

// mediaRow is the part of an indexed media row the scrape reads.
type mediaRow struct {
	path      string
	dbid      int64
	titleDBID int64
}

func (s *scraperImpl) scrapeSystem(
	ctx context.Context,
	opts scraper.ScrapeOptions,
	systemID string,
	step, steps int,
	ch chan<- scraper.ScrapeUpdate,
) (stats matchStats, err error) {
	if waitErr := waitForScrape(ctx, opts); waitErr != nil {
		return matchStats{}, waitErr
	}
	state := sourceState()
	// An index-triggered run ends here when the system's rows are as its last
	// completed run left them; every fill-missing or forced run over whole
	// systems records the state it finishes in.
	if opts.FillMissing && scraper.SystemUnchanged(ctx, s.db, scraperID, systemID, fingerprintVersion, state) {
		log.Debug().Str("system", systemID).Msg("mame: data and library unchanged, system skipped")
		ch <- scraper.ScrapeUpdate{SystemID: systemID, TotalSteps: steps, CurrentStep: step + 1}
		return matchStats{}, nil
	}
	defer func() {
		if err != nil || !scraper.ReadsEveryRow(opts) {
			return
		}
		if rememberErr := scraper.RememberSystem(
			ctx, s.db, scraperID, systemID, fingerprintVersion, state,
		); rememberErr != nil {
			log.Debug().Err(rememberErr).Msg("mame: system fingerprint not stored")
		}
	}()

	started := time.Now()
	system, err := s.db.FindSystemBySystemID(systemID)
	if errors.Is(err, sql.ErrNoRows) {
		return matchStats{}, nil
	}
	if err != nil {
		return matchStats{}, fmt.Errorf("mame: look up system %s: %w", systemID, err)
	}
	completed, err := s.completedMedia(ctx, opts, system.DBID)
	if err != nil {
		return matchStats{}, err
	}

	var rows []mediaRow
	err = s.db.ForEachMediaBySystemID(ctx, systemID, func(row *database.MediaWithFullPath) error {
		if row.IsMissing {
			return nil
		}
		if _, done := completed[row.DBID]; done {
			return nil
		}
		stats.Processed++
		if !hasSetName(row.Path) {
			stats.Skipped++
			return nil
		}
		rows = append(rows, mediaRow{path: row.Path, dbid: row.DBID, titleDBID: row.MediaTitleDBID})
		return nil
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return matchStats{}, ctxErr
		}
		return matchStats{}, fmt.Errorf("mame: load media for %s: %w", systemID, err)
	}
	loaded := time.Now()

	var targets []database.ScrapeWriteTarget
	if len(rows) > 0 {
		var unmatched int
		targets, unmatched, err = s.buildTargets(ctx, opts, rows)
		if err != nil {
			return matchStats{}, err
		}
		stats.Skipped += unmatched
	}
	for i := range targets {
		targets[i].Write.FillMissing = opts.FillMissing
	}
	matched := time.Now()

	report := func(processed, written int) {
		select {
		case ch <- scraper.ScrapeUpdate{
			SystemID: systemID, Processed: processed, Total: stats.Processed,
			Matched: written, Skipped: stats.Skipped,
			TotalSteps: steps, CurrentStep: step + 1,
		}:
		case <-ctx.Done():
		}
	}
	if stats.Processed > 0 {
		report(stats.Skipped, 0)
	}
	written := 0
	if err := scraper.ApplyTargets(ctx, s.db, opts, scraperID, targets, func(from, to int) {
		written += to - from
		if to < len(targets) {
			report(stats.Skipped+written, written)
		}
	}); err != nil {
		//nolint:wrapcheck // scraper.ApplyTargets names the scraper in its errors
		return matchStats{Processed: stats.Processed, Matched: written, Skipped: stats.Skipped}, err
	}
	report(stats.Processed, written)
	log.Debug().Str("system", systemID).
		Int("media", stats.Processed).Int("matched", written).Int("skipped", stats.Skipped).
		Dur("load", loaded.Sub(started)).Dur("match", matched.Sub(loaded)).Dur("write", time.Since(matched)).
		Msg("mame: system complete")
	return matchStats{Processed: stats.Processed, Matched: written, Skipped: stats.Skipped}, nil
}

// scrapeScope scrapes the media one scoped request selected. A scope names a
// single system.
func (s *scraperImpl) scrapeScope(
	ctx context.Context, opts scraper.ScrapeOptions, targets []string, ch chan<- scraper.ScrapeUpdate,
) {
	selection, err := scraper.LoadScopedSelection(ctx, s.db, opts, scraperID)
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: fmt.Errorf("mame: %w", err), Done: true}
		return
	}
	media, _ := selection.Pending()
	rows := make([]mediaRow, 0, len(media))
	for i := range media {
		if hasSetName(media[i].Path) {
			rows = append(rows, mediaRow{path: media[i].Path, dbid: media[i].DBID, titleDBID: media[i].MediaTitleDBID})
		}
	}
	if len(targets) == 0 || len(rows) == 0 {
		scraper.ApplyScopedTargets(ctx, s.db, opts, selection, nil, ch)
		return
	}
	writeTargets, _, err := s.buildTargets(ctx, opts, rows)
	if err != nil {
		ch <- scraper.ScrapeUpdate{FatalErr: err, Done: true}
		return
	}
	for i := range writeTargets {
		writeTargets[i].Write.FillMissing = opts.FillMissing
	}
	scraper.ApplyScopedTargets(ctx, s.db, opts, selection, writeTargets, ch)
}

// completedMedia lists the media rows this run must leave alone. A forced or
// fill-missing run skips only rows its own run already committed, so a restart
// resumes; an ordinary run skips every row the scraper has ever written.
func (s *scraperImpl) completedMedia(
	ctx context.Context, opts scraper.ScrapeOptions, systemDBID int64,
) (map[int64]struct{}, error) {
	switch {
	case opts.RunID != "" && (opts.Force || opts.FillMissing):
		ids, err := s.db.GetScrapeRunMediaIDs(ctx, scraperID, opts.RunID, systemDBID)
		if err != nil {
			return nil, fmt.Errorf("mame: load run markers: %w", err)
		}
		return ids, nil
	case !opts.Force && !opts.FillMissing:
		ids, err := s.db.GetScrapedMediaIDs(ctx, scraperID, systemDBID)
		if err != nil {
			return nil, fmt.Errorf("mame: load scraped media: %w", err)
		}
		return ids, nil
	default:
		return map[int64]struct{}{}, nil
	}
}

// hasSetName reports whether an arcade media path can carry a MAME set name:
// a MiSTer descriptor, or an archive named after its set.
func hasSetName(path string) bool {
	ext := filepath.Ext(path)
	return strings.EqualFold(ext, mra.Ext) || arcadenames.SetArchive(ext)
}

// setName resolves an arcade media row's MAME set name. A descriptor states
// it inside the file, which the platform's cache usually already holds; an
// archive is named after it.
func (s *scraperImpl) setName(path string) string {
	if !strings.EqualFold(filepath.Ext(path), mra.Ext) {
		return strings.ToLower(mra.SetStem(path))
	}
	if s.cache != nil {
		if cached, ok := s.cache(path); ok {
			return strings.ToLower(strings.TrimSpace(cached))
		}
	}
	return mra.ReadSetName(s.fs, path)
}

// matchedRow is a media row with the set that describes it.
type matchedRow struct {
	details *arcadenames.Details
	setName string
	mediaRow
}

// buildTargets resolves media rows to their writes. unmatched counts the rows
// whose set the catalog does not hold.
func (s *scraperImpl) buildTargets(
	ctx context.Context, opts scraper.ScrapeOptions, rows []mediaRow,
) (targets []database.ScrapeWriteTarget, unmatched int, err error) {
	details, err := s.catalog()
	if err != nil {
		return nil, 0, err
	}
	// First fill of a shared title is deterministic, independent of query order.
	slices.SortFunc(rows, func(a, b mediaRow) int { return strings.Compare(a.path, b.path) })

	matched := make([]matchedRow, 0, len(rows))
	// A title's tags come from one set, so every file of the title claims the
	// same tags. The parent set describes the game as released, so it wins
	// over a clone; otherwise the first file by path does.
	titleSet := make(map[int64]*arcadenames.Details)
	titleFromParent := make(map[int64]bool)
	for i := range rows {
		if waitErr := waitForScrape(ctx, opts); waitErr != nil {
			return nil, 0, waitErr
		}
		set := s.setName(rows[i].path)
		entry, ok := details[set]
		if set == "" || !ok {
			unmatched++
			continue
		}
		matched = append(matched, matchedRow{mediaRow: rows[i], setName: set, details: &entry})
		isParent := entry.Parent == ""
		if _, chosen := titleSet[rows[i].titleDBID]; !chosen || (isParent && !titleFromParent[rows[i].titleDBID]) {
			titleSet[rows[i].titleDBID] = &entry
			titleFromParent[rows[i].titleDBID] = isParent
		}
	}

	titleTags := make(map[int64][]database.TagInfo)
	for i := range matched {
		row := &matched[i]
		b := newWriteBuilder(opts.RunID, s.unmapped)
		// The title's tags are worked out once, but every row carries them:
		// each row's write claims them, and a row that left them out would
		// withdraw what it claimed before.
		if written, ok := titleTags[row.titleDBID]; ok {
			b.write.TitleTags = slices.Clone(written)
		} else {
			b.addTitle(titleSet[row.titleDBID])
			titleTags[row.titleDBID] = b.write.TitleTags
		}
		b.addSet(row.setName, row.details, arcadenames.SetArchive(filepath.Ext(row.path)))
		targets = append(targets, database.ScrapeWriteTarget{
			MediaDBID: row.dbid, MediaTitleDBID: row.titleDBID, Write: b.write,
		})
	}
	return targets, unmatched, nil
}

func waitForScrape(ctx context.Context, opts scraper.ScrapeOptions) error {
	//nolint:wrapcheck // scraper.Wait names the scraper in its error
	return scraper.Wait(ctx, opts, scraperID)
}

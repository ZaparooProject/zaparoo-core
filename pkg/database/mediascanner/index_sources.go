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

package mediascanner

import (
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// IndexedSource identifies an applicable contribution, not a durable media row.
type IndexedSource struct {
	LauncherID string
	SystemID   string
	// HasFiles reports that the launcher accepts at least one of the
	// system's indexed files. It is all a scrape queue needs to know, and
	// counting the rest matched every file against every launcher on each
	// index: 75 s of an unchanged update of 252,000 files on MiSTer.
	HasFiles bool
	// Unavailable marks files indexed for a launcher that cannot run here,
	// such as one whose emulator is not installed. A scraper keyed on the
	// files themselves still applies to them; one that reads the launcher's
	// own data does not.
	Unavailable bool
}

// IndexSourceOptions requests a bounded summary for selected launchers, or for
// every launcher when AllLaunchers is set. Completed runs only after successful
// finalization; existing index callers need no hook.
type IndexSourceOptions struct {
	Completed    func([]IndexedSource)
	LauncherIDs  []string
	AllLaunchers bool
}

type indexSourceCollector struct {
	cfg     *config.Instance
	wanted  map[string]bool
	matcher *helpers.LauncherMatcher
	sources []IndexedSource
	all     bool
}

func newIndexSourceCollector(
	cfg *config.Instance, pl platforms.Platform, opts *IndexSourceOptions,
) *indexSourceCollector {
	if opts == nil || opts.Completed == nil || len(opts.LauncherIDs) == 0 && !opts.AllLaunchers {
		return nil
	}
	wanted := make(map[string]bool, len(opts.LauncherIDs))
	for _, id := range opts.LauncherIDs {
		wanted[id] = true
	}
	return &indexSourceCollector{
		cfg: cfg, wanted: wanted, all: opts.AllLaunchers, matcher: helpers.NewLauncherMatcher(cfg, pl),
	}
}

// record notes which of a system's launchers accept at least one of its
// indexed files, in launcher order. Each file is prepared for matching once
// and tried against every launcher still unmatched, rather than walking the
// file list once per launcher: a launcher that accepts none of a large
// system's files would otherwise normalize every path again.
func (c *indexSourceCollector) record(
	systemID string, files []platforms.ScanResult, launchers []*platforms.Launcher,
	succeeded map[string]bool, incomplete bool,
) {
	if c == nil {
		return
	}
	type candidate struct {
		launcher    *platforms.Launcher
		unavailable bool
		found       bool
	}
	candidates := make([]candidate, 0, len(launchers))
	for _, launcher := range launchers {
		if !c.all && !c.wanted[launcher.ID] {
			continue
		}
		// The index-local cache intentionally does not evaluate launch availability.
		// Check only opted-in sources, without changing ordinary indexing behavior.
		unavailable := launcher.AvailabilityReason != "" ||
			launcher.Availability != nil && launcher.Availability(c.cfg) != nil
		if unavailable && !c.all {
			continue
		}
		if launcher.Scanner != nil && !succeeded[launcher.ID] {
			continue
		}
		if incomplete && !launcher.SkipFilesystemScan {
			continue
		}
		candidates = append(candidates, candidate{launcher: launcher, unavailable: unavailable})
	}
	pending := len(candidates)
	for i := 0; i < len(files) && pending > 0; i++ {
		path := helpers.NewScanPath(files[i].Path)
		for j := range candidates {
			if candidates[j].found || !c.matcher.MatchLauncherScanPath(candidates[j].launcher, &path) {
				continue
			}
			candidates[j].found = true
			pending--
		}
	}
	for i := range candidates {
		if !candidates[i].found {
			continue
		}
		c.sources = append(c.sources, IndexedSource{
			LauncherID: candidates[i].launcher.ID, SystemID: systemID,
			HasFiles: true, Unavailable: candidates[i].unavailable,
		})
	}
}

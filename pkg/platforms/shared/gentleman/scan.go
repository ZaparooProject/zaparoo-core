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

package gentleman

import (
	"fmt"
	"path"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// maxResultsPerSystem caps one system's results so a broken or unusually large
// Gentleman menu cannot exhaust the index.
const maxResultsPerSystem = 200_000

// GamesFetcher returns the items Gentleman lists for one of its own system
// strings. The integration supplies the client method; tests supply a stub.
type GamesFetcher func(gentlemanSystem string) ([]GameEntry, error)

// ScanResults indexes the Gentleman launchers and items that belong to one
// Zaparoo system. Every game, application and shortcut becomes a gentleman:// virtual
// path; a game reached through two launchers yields two results, one per
// launcher. Gentleman never exposes absolute ROM paths, so no Source is set.
func ScanResults(systemID string, launchers []LauncherInfo, fetch GamesFetcher) ([]platforms.ScanResult, error) {
	allowed := make(map[string]string)
	var systems []string
	seenSystem := make(map[string]struct{})

	for _, l := range launchers {
		if !ValidLauncherPath(l.Path) {
			continue
		}
		id, ok := MapSystem(l.System)
		if !ok || id != systemID {
			continue
		}
		lower := strings.ToLower(l.Path)
		if _, exists := allowed[lower]; !exists {
			allowed[lower] = l.Path
		}
		key := strings.ToLower(l.System)
		if _, dup := seenSystem[key]; !dup {
			seenSystem[key] = struct{}{}
			systems = append(systems, l.System)
		}
	}

	if len(systems) == 0 {
		return nil, nil
	}

	var (
		results   []platforms.ScanResult
		seen      = make(map[string]struct{})
		truncated bool
	)

	for _, sys := range systems {
		items, err := fetch(sys)
		if err != nil {
			return nil, fmt.Errorf("list Gentleman games for %q: %w", sys, err)
		}
		for _, item := range items {
			if len(results) >= maxResultsPerSystem {
				if !truncated {
					log.Warn().Str("system", systemID).
						Msg("Gentleman results exceeded the per-system cap; further items are ignored")
					truncated = true
				}
				continue
			}

			canon, ok := allowed[strings.ToLower(item.Launcher)]
			if !ok {
				continue
			}
			name := strings.TrimSpace(item.Name)
			if name == "" || virtualpath.ContainsControlChar(name) || len(name) > 1024 {
				continue
			}

			var segments []string
			switch item.Type {
			case "game":
				if item.Path == "" {
					continue
				}
				segments = strings.Split(item.Path, "/")
			case "application", "shortcut":
				segments = []string{name}
			default:
				continue
			}

			p, err := GamePath(canon, segments)
			if err != nil {
				log.Debug().Str("launcher", canon).Msg("skipping unbuildable Gentleman path")
				continue
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}

			displayName := name
			if item.Type == "game" && strings.EqualFold(name, segments[len(segments)-1]) {
				displayName = strings.TrimSuffix(name, path.Ext(name))
			}
			results = append(results, platforms.ScanResult{Path: p, Name: displayName})
		}
	}
	return results, nil
}

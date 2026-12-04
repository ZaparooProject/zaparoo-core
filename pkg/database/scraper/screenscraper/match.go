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
	"path"
	"strings"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// matched is a game the ladder found, and whether it was found from the
// file itself, which makes the reply's file regions and languages apply.
type matched struct {
	game   *apiGame
	byFile bool
}

// isDigits reports whether s is a positive decimal ID.
func isDigits(s string) bool {
	if s == "" || len(s) > 12 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// match walks the ladder: a stored ScreenScraper ID, a gamelist game ID,
// the file's hashes with its name and size, its name and size alone, a disc
// serial, and last a title search that only takes an exact title on the
// same system. A miss is ErrNotFound; any other error stops the ladder.
func (r *run) match(
	ctx context.Context, ssSystem int, row *database.MediaWithFullPath,
	props []database.MediaProperty, info *filehash.Info,
) (matched, error) {
	lookup := func(q *gameQuery) (*apiGame, error) {
		var game *apiGame
		err := r.request(ctx, func() error {
			got, quota, err := r.client.gameInfo(ctx, q)
			r.gate.set(quota)
			game = got
			return err
		})
		return game, err
	}
	for _, v := range []tags.TagValue{tags.TagPropertyScreenScraperID, tags.TagPropertyXMLGameID} {
		id := filehash.PropText(props, v)
		if !isDigits(id) {
			continue
		}
		game, err := lookup(&gameQuery{GameID: id, SystemID: ssSystem})
		if err == nil {
			return matched{game: game}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return matched{}, err
		}
	}
	if info.Found {
		q := &gameQuery{
			RomName: info.Name, RomType: "rom", SystemID: ssSystem, Size: info.Size,
			CRC: info.CRC, MD5: info.MD5, SHA1: info.SHA1,
		}
		if info.Dir {
			q.RomType = "dossier"
		}
		game, err := lookup(q)
		if err == nil {
			return matched{game: game, byFile: true}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return matched{}, err
		}
		if serial := filehash.PropText(props, tags.TagPropertyGameID); serial != "" {
			game, err := lookup(&gameQuery{
				Serial: serial, RomName: info.Name, RomType: q.RomType, SystemID: ssSystem, Size: max(info.Size, 1),
			})
			if err == nil {
				return matched{game: game}, nil
			}
			if !errors.Is(err, ErrNotFound) {
				return matched{}, err
			}
		}
	}
	game, err := r.searchExact(ctx, ssSystem, row)
	if err != nil {
		return matched{}, err
	}
	return matched{game: game}, nil
}

// searchExact searches by the row's title and takes a result only when one
// game on the same system has exactly the row's title.
func (r *run) searchExact(ctx context.Context, ssSystem int, row *database.MediaWithFullPath) (*apiGame, error) {
	if row.TitleSlug == "" {
		return nil, ErrNotFound
	}
	base := path.Base(row.Path)
	title := filetitle.Parse(strings.TrimSuffix(base, path.Ext(base)), false, r.mediaType)
	if title == "" {
		return nil, ErrNotFound
	}
	var games []apiGame
	err := r.request(ctx, func() error {
		got, err := r.client.search(ctx, ssSystem, title)
		games = got
		return err
	})
	if err != nil {
		return nil, err
	}
	var found *apiGame
	for i := range games {
		g := &games[i]
		if num(g.Systeme.ID) != ssSystem || !r.titleMatches(g, row.TitleSlug) {
			continue
		}
		if found != nil && found.ID != g.ID {
			return nil, ErrNotFound // two games share the title
		}
		found = g
	}
	if found == nil {
		return nil, ErrNotFound
	}
	return found, nil
}

func (r *run) titleMatches(g *apiGame, slug string) bool {
	for _, n := range g.Noms {
		if slugs.Slugify(r.mediaType, filetitle.Parse(n.Text, false, r.mediaType)) == slug {
			return true
		}
	}
	return false
}
